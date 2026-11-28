package step

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	guestclient "github.com/LucasAVAsco/actqemu/internal/guest/client"
	"github.com/LucasAVAsco/actqemu/internal/metrics"
	"github.com/LucasAVAsco/actqemu/internal/runner/environment"
	"github.com/LucasAVAsco/actqemu/internal/runner/shell"
	"github.com/LucasAVAsco/actqemu/internal/workflow/model"
	guestv1 "github.com/LucasAVAsco/actqemu/proto/guest/v1"
)

// Status represents the outcome or conclusion of a step or job execution.
type Status string

const (
	StatusSuccess   Status = "success"
	StatusFailure   Status = "failure"
	StatusAborted   Status = "aborted"
	StatusSkipped   Status = "skipped"
	StatusCancelled Status = "cancelled"
)

// Context holds the execution context for a step inside a job VM.
type Context struct {
	StepIndex    int
	ExecutionID  string
	WorkspaceDir string
	Env          map[string]string
	PathPrepend  []string
	Timeout      time.Duration
	Stdout       io.Writer
	Stderr       io.Writer
}

// Result captures the result and side-effects of running a step.
type Result struct {
	ExecutionID  string
	Name         string
	Status       Status
	Outcome      Status
	Conclusion   Status
	ExitCode     int32
	Duration     time.Duration
	EnvUpdates   map[string]string
	Outputs      map[string]string
	StateUpdates map[string]string
	PathPrepend  []string
	Metrics      *metrics.Summary
	Err          error
}

// Executor executes individual workflow steps using a GuestAgent client.
type Executor struct {
	client guestclient.Client
}

// NewExecutor creates a step Executor bound to client.
func NewExecutor(client guestclient.Client) *Executor {
	return &Executor{client: client}
}

// Run executes a single workflow step inside the guest VM.
func (e *Executor) Run(ctx context.Context, st *model.Step, sctx Context) (*Result, error) {
	start := time.Now()
	res := &Result{
		ExecutionID:  sctx.ExecutionID,
		Status:       StatusFailure,
		Outcome:      StatusFailure,
		Conclusion:   StatusFailure,
		EnvUpdates:   make(map[string]string),
		Outputs:      make(map[string]string),
		StateUpdates: make(map[string]string),
	}

	if st.Uses != "" {
		res.Err = fmt.Errorf("action step %q is not yet supported (scheduled for Milestone 3)", st.Uses)
		res.Duration = time.Since(start)
		return res, res.Err
	}

	runnerDir := fmt.Sprintf("/tmp/actqemu/runner-files/%s", sctx.ExecutionID)
	envFile := runnerDir + "/env"
	outputFile := runnerDir + "/output"
	pathFile := runnerDir + "/path"
	stateFile := runnerDir + "/state"
	summaryFile := runnerDir + "/summary"

	scriptPath := fmt.Sprintf("/tmp/actqemu/%s.sh", sctx.ExecutionID)
	spec, err := shell.Resolve(st.Shell, scriptPath)
	if err != nil {
		res.Err = err
		res.Duration = time.Since(start)
		return res, err
	}

	scriptContent := st.Run
	if len(sctx.PathPrepend) > 0 && (spec.Executable == "bash" || spec.Executable == "sh") {
		quoted := make([]string, len(sctx.PathPrepend))
		for i, p := range sctx.PathPrepend {
			quoted[i] = strings.ReplaceAll(p, `"`, `\"`)
		}
		scriptContent = fmt.Sprintf("export PATH=\"%s:$PATH\"\n%s", strings.Join(quoted, ":"), scriptContent)
	}

	// Upload step script and initialize empty runner command files in a single Upload stream.
	if _, err := e.client.Upload(ctx, func(send func(*guestv1.FileChunk) error) error {
		entries := []*guestv1.FileChunk{
			{Path: runnerDir, Mode: 0o755, IsDir: true, Eof: true},
			{Path: envFile, Mode: 0o644, Data: nil, Eof: true},
			{Path: outputFile, Mode: 0o644, Data: nil, Eof: true},
			{Path: pathFile, Mode: 0o644, Data: nil, Eof: true},
			{Path: stateFile, Mode: 0o644, Data: nil, Eof: true},
			{Path: summaryFile, Mode: 0o644, Data: nil, Eof: true},
			{Path: scriptPath, Mode: 0o755, Data: []byte(scriptContent), Eof: true},
		}
		for _, c := range entries {
			if err := send(c); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		res.Err = fmt.Errorf("uploading step script and runner files: %w", err)
		res.Duration = time.Since(start)
		return res, res.Err
	}

	workDir := sctx.WorkspaceDir
	if st.WorkingDirectory != "" {
		if filepath.IsAbs(st.WorkingDirectory) {
			workDir = st.WorkingDirectory
		} else {
			workDir = filepath.ToSlash(filepath.Join(sctx.WorkspaceDir, st.WorkingDirectory))
		}
	}

	env := make(map[string]string, len(sctx.Env)+len(st.Env)+5)
	for k, v := range sctx.Env {
		env[k] = v
	}
	for k, v := range st.Env {
		env[k] = v
	}
	env["ACTQEMU"] = "true"
	env["GITHUB_ENV"] = envFile
	env["GITHUB_OUTPUT"] = outputFile
	env["GITHUB_PATH"] = pathFile
	env["GITHUB_STATE"] = stateFile
	env["GITHUB_STEP_SUMMARY"] = summaryFile

	timeout := sctx.Timeout
	if st.TimeoutMinutes > 0 {
		timeout = time.Duration(st.TimeoutMinutes) * time.Minute
	}

	execRes, err := e.client.Execute(ctx, guestclient.ExecOptions{
		ExecutionID: sctx.ExecutionID,
		Executable:  spec.Executable,
		Args:        spec.Args,
		Env:         env,
		WorkingDir:  workDir,
		Timeout:     timeout,
		Stdout:      sctx.Stdout,
		Stderr:      sctx.Stderr,
	})
	res.Duration = time.Since(start)

	// Always collect runner file mutations even if the step exited non-zero.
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
		if ctx.Err() != nil {
			res.Status = StatusAborted
			res.Outcome = StatusAborted
			res.Conclusion = StatusAborted
			res.Err = ctx.Err()
			return res, ctx.Err()
		}
		res.Err = err
		if st.ContinueOnError {
			res.Conclusion = StatusSuccess
			res.Status = StatusSuccess
			return res, nil
		}
		return res, err
	}

	res.ExitCode = execRes.ExitCode
	if execRes.ExitCode != 0 {
		msg := fmt.Sprintf("step exited with code %d", execRes.ExitCode)
		if execRes.Error != "" {
			msg += ": " + execRes.Error
		}
		res.Err = fmt.Errorf("%s", msg)
		if st.ContinueOnError {
			res.Outcome = StatusFailure
			res.Conclusion = StatusSuccess
			res.Status = StatusSuccess
			return res, nil
		}
		return res, res.Err
	}

	res.Outcome = StatusSuccess
	res.Conclusion = StatusSuccess
	res.Status = StatusSuccess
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
