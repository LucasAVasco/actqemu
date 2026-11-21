package javascript

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/LucasAVAsco/actqemu/internal/actions/metadata"
	"github.com/LucasAVAsco/actqemu/internal/actions/resolver"
	guestclient "github.com/LucasAVAsco/actqemu/internal/guest/client"
	"github.com/LucasAVAsco/actqemu/internal/runner/environment"
	stepexec "github.com/LucasAVAsco/actqemu/internal/runner/step"
	"github.com/LucasAVAsco/actqemu/internal/workspace"
	guestv1 "github.com/LucasAVAsco/actqemu/proto/guest/v1"
)

// Phase identifies the JavaScript action lifecycle phase.
type Phase string

const (
	PhasePre  Phase = "pre"
	PhaseMain Phase = "main"
	PhasePost Phase = "post"
)

// PhaseOptions configures a single pre, main, or post execution of a JS action.
type PhaseOptions struct {
	ExecutionID     string
	ActionID        string
	Phase           Phase
	Entrypoint      string
	Action          *resolver.ResolvedAction
	GuestActionDir  string
	GuestNodeBin    string
	WorkspaceDir    string
	Env             map[string]string
	PathPrepend     []string
	With            map[string]string
	State           map[string]string
	ContinueOnError bool
	Timeout         time.Duration
	Stdout          io.Writer
	Stderr          io.Writer
}

// Executor runs JavaScript actions inside the guest VM via GuestAgent.
type Executor struct {
	client guestclient.Client
}

// NewExecutor creates a JavaScript action Executor bound to client.
func NewExecutor(client guestclient.Client) *Executor {
	return &Executor{client: client}
}

// BuildInputEnv converts action.yml defaults and step `with:` overrides into INPUT_* env vars,
// matching @actions/core.getInput() formatting rules (uppercase, spaces -> underscores, hyphens preserved).
func BuildInputEnv(meta *metadata.Action, with map[string]string) map[string]string {
	merged := make(map[string]string)
	if meta != nil {
		for k, inp := range meta.Inputs {
			if inp.Default != "" {
				merged[k] = inp.Default
			}
		}
	}
	for k, v := range with {
		merged[k] = v
	}

	env := make(map[string]string, len(merged))
	for k, v := range merged {
		envKey := "INPUT_" + strings.ToUpper(strings.ReplaceAll(k, " ", "_"))
		env[envKey] = v
	}
	return env
}

// UploadAction uploads the resolved action directory into the guest VM under /tmp/actqemu/actions/<actionID>.
func (e *Executor) UploadAction(ctx context.Context, actionID, localDir string) (string, error) {
	guestDir := "/tmp/actqemu/actions/" + actionID
	if _, err := workspace.Transfer(ctx, e.client, workspace.Options{
		HostDir:       localDir,
		GuestDir:      guestDir,
		IncludeGitDir: false,
	}); err != nil {
		return "", fmt.Errorf("uploading action %q to guest: %w", actionID, err)
	}
	return guestDir, nil
}

// RunPhase executes a pre, main, or post entrypoint inside the guest VM using Node.js.
func (e *Executor) RunPhase(ctx context.Context, opts PhaseOptions) (*stepexec.Result, error) {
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

	runnerDir := fmt.Sprintf("/tmp/actqemu/runner-files/%s", opts.ExecutionID)
	envFile := runnerDir + "/env"
	outputFile := runnerDir + "/output"
	pathFile := runnerDir + "/path"
	stateFile := runnerDir + "/state"
	summaryFile := runnerDir + "/summary"

	if _, err := e.client.Upload(ctx, func(send func(*guestv1.FileChunk) error) error {
		entries := []*guestv1.FileChunk{
			{Path: runnerDir, Mode: 0o755, IsDir: true, Eof: true},
			{Path: envFile, Mode: 0o644, Data: nil, Eof: true},
			{Path: outputFile, Mode: 0o644, Data: nil, Eof: true},
			{Path: pathFile, Mode: 0o644, Data: nil, Eof: true},
			{Path: stateFile, Mode: 0o644, Data: nil, Eof: true},
			{Path: summaryFile, Mode: 0o644, Data: nil, Eof: true},
		}
		for _, c := range entries {
			if err := send(c); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		res.Err = fmt.Errorf("initializing runner files for JS action: %w", err)
		res.Duration = time.Since(start)
		return res, res.Err
	}

	env := make(map[string]string, len(opts.Env)+len(opts.With)+len(opts.State)+10)
	for k, v := range opts.Env {
		env[k] = v
	}
	if len(opts.PathPrepend) > 0 {
		env["ACTQEMU_PATH_PREPEND"] = strings.Join(opts.PathPrepend, ":")
	}
	for k, v := range BuildInputEnv(opts.Action.Metadata, opts.With) {
		env[k] = v
	}
	for k, v := range opts.State {
		env["STATE_"+k] = v
	}

	env["ACTQEMU"] = "true"
	env["GITHUB_ACTION"] = opts.ActionID
	env["GITHUB_ACTION_PATH"] = opts.GuestActionDir
	env["GITHUB_ACTION_REPOSITORY"] = opts.Action.Ref.Repository()
	env["GITHUB_ACTION_REF"] = opts.Action.Ref.Ref
	env["GITHUB_ENV"] = envFile
	env["GITHUB_OUTPUT"] = outputFile
	env["GITHUB_PATH"] = pathFile
	env["GITHUB_STATE"] = stateFile
	env["GITHUB_STEP_SUMMARY"] = summaryFile

	entrypointPath := filepath.ToSlash(filepath.Join(opts.GuestActionDir, filepath.FromSlash(opts.Entrypoint)))

	execRes, err := e.client.Execute(ctx, guestclient.ExecOptions{
		ExecutionID: opts.ExecutionID,
		Executable:  opts.GuestNodeBin,
		Args:        []string{entrypointPath},
		Env:         env,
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
		msg := fmt.Sprintf("action %s (%s) exited with code %d", opts.Action.Ref.Raw, opts.Phase, execRes.ExitCode)
		if execRes.Error != "" {
			msg += ": " + execRes.Error
		}
		res.Err = fmt.Errorf("%s", msg)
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
