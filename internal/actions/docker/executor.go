package docker

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	jsaction "github.com/LucasAVAsco/actqemu/internal/actions/javascript"
	"github.com/LucasAVAsco/actqemu/internal/actions/resolver"
	guestclient "github.com/LucasAVAsco/actqemu/internal/guest/client"
	"github.com/LucasAVAsco/actqemu/internal/runner/environment"
	stepexec "github.com/LucasAVAsco/actqemu/internal/runner/step"
	"github.com/LucasAVAsco/actqemu/internal/workspace"
	guestv1 "github.com/LucasAVAsco/actqemu/proto/guest/v1"
)

// RunOptions configures executing a Docker action inside the job's guest VM.
type RunOptions struct {
	ExecutionID     string
	ActionID        string
	Action          *resolver.ResolvedAction
	WorkspaceDir    string
	Env             map[string]string
	With            map[string]string
	ContinueOnError bool
	Timeout         time.Duration
	Stdout          io.Writer
	Stderr          io.Writer
}

// RunArgsOptions defines parameters for constructing `docker/podman run` arguments.
type RunArgsOptions struct {
	Image          string
	WorkspaceDir   string
	RunnerFilesDir string
	Env            map[string]string
	Entrypoint     string
	Args           []string
}

// Executor runs Docker actions exclusively via a container runtime installed inside the guest VM.
// It never accesses or requires Docker/Podman on the host.
type Executor struct {
	client guestclient.Client
}

// NewExecutor creates an isolated guest-side Docker action Executor.
func NewExecutor(client guestclient.Client) *Executor {
	return &Executor{client: client}
}

// DetectRuntime checks whether docker or podman is available inside the guest VM.
func DetectRuntime(ctx context.Context, client guestclient.Client) (string, error) {
	var stdout bytes.Buffer
	res, err := client.Execute(ctx, guestclient.ExecOptions{
		ExecutionID: "detect-container-runtime",
		Executable:  "sh",
		Args:        []string{"-c", "command -v docker || command -v podman"},
		Stdout:      &stdout,
	})
	if err != nil {
		return "", fmt.Errorf("checking container runtime inside guest VM: %w", err)
	}
	bin := strings.TrimSpace(stdout.String())
	if res.ExitCode != 0 || bin == "" {
		return "", fmt.Errorf("Docker action requires 'docker' or 'podman' installed inside the guest VM (actqemu never exposes the host Docker socket; see docs/docker-actions.md)")
	}
	return bin, nil
}

// BuildRunArgs constructs deterministic arguments for `<runtime> run --rm ...`.
func BuildRunArgs(opts RunArgsOptions) []string {
	args := []string{
		"run", "--rm",
		"-w", "/github/workspace",
		"-v", opts.WorkspaceDir + ":/github/workspace",
		"-v", opts.RunnerFilesDir + ":/github/file_commands",
	}

	keys := make([]string, 0, len(opts.Env))
	for k := range opts.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		args = append(args, "-e", k+"="+opts.Env[k])
	}

	if opts.Entrypoint != "" {
		args = append(args, "--entrypoint", opts.Entrypoint)
	}
	args = append(args, opts.Image)
	args = append(args, opts.Args...)
	return args
}

// Run executes a Docker action (`uses: docker://...` or `runs.using: docker`) inside the guest VM.
func (e *Executor) Run(ctx context.Context, opts RunOptions) (*stepexec.Result, error) {
	start := time.Now()
	res := &stepexec.Result{
		ExecutionID:  opts.ExecutionID,
		Status:       stepexec.StatusFailure,
		Outcome:      stepexec.StatusFailure,
		Conclusion:   stepexec.StatusFailure,
		EnvUpdates:   make(map[string]string),
		Outputs:      make(map[string]string),
		StateUpdates: make(map[string]string),
	}

	runtimeBin, err := DetectRuntime(ctx, e.client)
	if err != nil {
		res.Err = err
		res.Duration = time.Since(start)
		return res, err
	}

	runnerDir := fmt.Sprintf("/tmp/actqemu/runner-files/%s", opts.ExecutionID)
	envFile := runnerDir + "/env"
	outputFile := runnerDir + "/output"
	pathFile := runnerDir + "/path"
	stateFile := runnerDir + "/state"
	summaryFile := runnerDir + "/summary"

	if _, err := e.client.Upload(ctx, func(send func(*guestv1.FileChunk) error) error {
		entries := []*guestv1.FileChunk{
			{Path: runnerDir, Mode: 0o700, IsDir: true, Eof: true},
			{Path: envFile, Mode: 0o600, Eof: true},
			{Path: outputFile, Mode: 0o600, Eof: true},
			{Path: pathFile, Mode: 0o600, Eof: true},
			{Path: stateFile, Mode: 0o600, Eof: true},
			{Path: summaryFile, Mode: 0o600, Eof: true},
		}
		for _, c := range entries {
			if err := send(c); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		res.Err = fmt.Errorf("initializing runner files for docker action: %w", err)
		res.Duration = time.Since(start)
		return res, res.Err
	}

	imageRef := ""
	var (
		entrypoint string
		extraArgs  []string
		actionEnv  map[string]string
	)

	if opts.Action.Ref.Kind == resolver.KindDocker {
		imageRef = opts.Action.Ref.Image
	} else if opts.Action.Metadata != nil {
		rawImg := strings.TrimSpace(opts.Action.Metadata.Runs.Image)
		entrypoint = opts.Action.Metadata.Runs.Entrypoint
		extraArgs = opts.Action.Metadata.Runs.Args
		actionEnv = opts.Action.Metadata.Runs.Env

		if strings.HasPrefix(rawImg, "docker://") {
			imageRef = strings.TrimPrefix(rawImg, "docker://")
		} else {
			// Build Dockerfile inside guest VM.
			guestActionDir := "/tmp/actqemu/actions/" + opts.ExecutionID
			if _, err := workspace.Transfer(ctx, e.client, workspace.Options{
				HostDir:       opts.Action.LocalDir,
				GuestDir:      guestActionDir,
				IncludeGitDir: false,
			}); err != nil {
				res.Err = fmt.Errorf("uploading docker action context: %w", err)
				res.Duration = time.Since(start)
				return res, res.Err
			}
			imageRef = "actqemu-action-" + strings.ToLower(opts.ExecutionID)
			buildRes, bErr := e.client.Execute(ctx, guestclient.ExecOptions{
				ExecutionID: opts.ExecutionID + "-build",
				Executable:  runtimeBin,
				Args:        []string{"build", "-t", imageRef, "-f", guestActionDir + "/" + rawImg, guestActionDir},
				Stdout:      opts.Stdout,
				Stderr:      opts.Stderr,
			})
			if bErr != nil || buildRes.ExitCode != 0 {
				res.Err = fmt.Errorf("building docker action image %q inside guest failed: %v (exit %d)", imageRef, bErr, buildRes.ExitCode)
				res.Duration = time.Since(start)
				return res, res.Err
			}
		}
	}

	env := make(map[string]string, len(opts.Env)+len(actionEnv)+len(opts.With)+8)
	for k, v := range opts.Env {
		env[k] = v
	}
	for k, v := range actionEnv {
		env[k] = v
	}
	if opts.Action.Metadata != nil {
		for k, v := range jsaction.BuildInputEnv(opts.Action.Metadata, opts.With) {
			env[k] = v
		}
	}
	env["ACTQEMU"] = "true"
	env["GITHUB_WORKSPACE"] = "/github/workspace"
	env["GITHUB_ENV"] = "/github/file_commands/env"
	env["GITHUB_OUTPUT"] = "/github/file_commands/output"
	env["GITHUB_PATH"] = "/github/file_commands/path"
	env["GITHUB_STATE"] = "/github/file_commands/state"
	env["GITHUB_STEP_SUMMARY"] = "/github/file_commands/summary"

	runArgs := BuildRunArgs(RunArgsOptions{
		Image:          imageRef,
		WorkspaceDir:   opts.WorkspaceDir,
		RunnerFilesDir: runnerDir,
		Env:            env,
		Entrypoint:     entrypoint,
		Args:           extraArgs,
	})

	execRes, err := e.client.Execute(ctx, guestclient.ExecOptions{
		ExecutionID: opts.ExecutionID,
		Executable:  runtimeBin,
		Args:        runArgs,
		WorkingDir:  opts.WorkspaceDir,
		Timeout:     opts.Timeout,
		Stdout:      opts.Stdout,
		Stderr:      opts.Stderr,
	})
	res.Duration = time.Since(start)

	if envText, dErr := e.downloadString(ctx, envFile); dErr == nil && envText != "" {
		if parsed, pErr := environment.ParseKeyValueFile(envText); pErr == nil {
			res.EnvUpdates = parsed
		}
	}
	if outText, dErr := e.downloadString(ctx, outputFile); dErr == nil && outText != "" {
		if parsed, pErr := environment.ParseKeyValueFile(outText); pErr == nil {
			res.Outputs = parsed
		}
	}
	if stateText, dErr := e.downloadString(ctx, stateFile); dErr == nil && stateText != "" {
		if parsed, pErr := environment.ParseKeyValueFile(stateText); pErr == nil {
			res.StateUpdates = parsed
		}
	}
	if pathText, dErr := e.downloadString(ctx, pathFile); dErr == nil && pathText != "" {
		res.PathPrepend = environment.ParsePathFile(pathText)
	}

	if err != nil {
		res.Err = err
		if opts.ContinueOnError {
			res.Conclusion = stepexec.StatusSuccess
			res.Status = stepexec.StatusSuccess
			return res, nil
		}
		return res, err
	}

	res.ExitCode = execRes.ExitCode
	if execRes.ExitCode != 0 {
		res.Err = fmt.Errorf("docker action %q exited with code %d", opts.Action.Ref.Raw, execRes.ExitCode)
		if opts.ContinueOnError {
			res.Outcome = stepexec.StatusFailure
			res.Conclusion = stepexec.StatusSuccess
			res.Status = stepexec.StatusSuccess
			return res, nil
		}
		return res, res.Err
	}

	res.Outcome = stepexec.StatusSuccess
	res.Conclusion = stepexec.StatusSuccess
	res.Status = stepexec.StatusSuccess
	return res, nil
}

func (e *Executor) downloadString(ctx context.Context, path string) (string, error) {
	var buf bytes.Buffer
	err := e.client.Download(ctx, path, func(chunk *guestv1.FileChunk) error {
		if len(chunk.GetData()) > 0 {
			buf.Write(chunk.GetData())
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return buf.String(), nil
}
