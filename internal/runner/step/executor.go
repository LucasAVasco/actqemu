package step

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"time"

	guestclient "github.com/LucasAVAsco/actqemu/internal/guest/client"
	"github.com/LucasAVAsco/actqemu/internal/runner/shell"
	"github.com/LucasAVAsco/actqemu/internal/workflow/model"
	guestv1 "github.com/LucasAVAsco/actqemu/proto/guest/v1"
)

// Status represents the outcome of a single step execution.
type Status string

const (
	StatusSuccess Status = "success"
	StatusFailure Status = "failure"
)

// Context holds the execution context for a step inside a job VM.
type Context struct {
	StepIndex    int
	ExecutionID  string
	WorkspaceDir string
	Env          map[string]string
	Timeout      time.Duration
	Stdout       io.Writer
	Stderr       io.Writer
}

// Result captures the result of running a step.
type Result struct {
	ExecutionID string
	Status      Status
	ExitCode    int32
	Duration    time.Duration
	Err         error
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
		ExecutionID: sctx.ExecutionID,
		Status:      StatusFailure,
	}

	if st.Uses != "" {
		res.Err = fmt.Errorf("action step %q is not yet supported in Milestone 1", st.Uses)
		res.Duration = time.Since(start)
		return res, res.Err
	}

	scriptPath := fmt.Sprintf("/tmp/actqemu/%s.sh", sctx.ExecutionID)
	spec, err := shell.Resolve(st.Shell, scriptPath)
	if err != nil {
		res.Err = err
		res.Duration = time.Since(start)
		return res, err
	}

	if _, err := e.client.Upload(ctx, func(send func(*guestv1.FileChunk) error) error {
		return send(&guestv1.FileChunk{
			Path: scriptPath,
			Mode: 0o755,
			Data: []byte(st.Run),
			Eof:  true,
		})
	}); err != nil {
		res.Err = fmt.Errorf("uploading step script: %w", err)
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

	env := make(map[string]string, len(sctx.Env)+len(st.Env))
	for k, v := range sctx.Env {
		env[k] = v
	}
	for k, v := range st.Env {
		env[k] = v
	}

	execRes, err := e.client.Execute(ctx, guestclient.ExecOptions{
		ExecutionID: sctx.ExecutionID,
		Executable:  spec.Executable,
		Args:        spec.Args,
		Env:         env,
		WorkingDir:  workDir,
		Timeout:     sctx.Timeout,
		Stdout:      sctx.Stdout,
		Stderr:      sctx.Stderr,
	})
	res.Duration = time.Since(start)

	if err != nil {
		res.Err = err
		return res, err
	}

	res.ExitCode = execRes.ExitCode
	if execRes.ExitCode != 0 {
		msg := fmt.Sprintf("step exited with code %d", execRes.ExitCode)
		if execRes.Error != "" {
			msg += ": " + execRes.Error
		}
		res.Err = fmt.Errorf("%s", msg)
		return res, res.Err
	}

	res.Status = StatusSuccess
	return res, nil
}
