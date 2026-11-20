package job

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"time"

	exprctx "github.com/LucasAVAsco/actqemu/internal/expression/context"
	"github.com/LucasAVAsco/actqemu/internal/expression/evaluator"
	guestclient "github.com/LucasAVAsco/actqemu/internal/guest/client"
	"github.com/LucasAVAsco/actqemu/internal/runner/commands"
	"github.com/LucasAVAsco/actqemu/internal/runner/environment"
	stepexec "github.com/LucasAVAsco/actqemu/internal/runner/step"
	"github.com/LucasAVAsco/actqemu/internal/virtualization"
	"github.com/LucasAVAsco/actqemu/internal/workflow/model"
	"github.com/LucasAVAsco/actqemu/internal/workspace"
	guestv1 "github.com/LucasAVAsco/actqemu/proto/guest/v1"
)

// ClientFactory opens a GuestAgent client for a running VM.
type ClientFactory func(info virtualization.VMInfo) (guestclient.Client, error)

// Options configures a single job execution.
type Options struct {
	Workflow       *model.Workflow
	Job            *model.Job
	WorkDir        string
	EventName      string
	EventPayload   map[string]any
	Secrets        map[string]string
	Vars           map[string]string
	CPUs           int
	MemoryMB       int
	RetainVM       bool
	Verbose        bool
	GuestAgentPath string
	BootTimeout    time.Duration
	IncludeGitDir  bool
	Output         io.Writer
}

// Result captures the overall outcome of a job execution.
type Result struct {
	JobID       string
	Status      stepexec.Status
	Outputs     map[string]string
	VMInfo      virtualization.VMInfo
	StepResults []*stepexec.Result
	Duration    time.Duration
	Err         error
}

// Executor orchestrates the full VM-per-job execution lifecycle.
type Executor struct {
	backend       virtualization.Backend
	clientFactory ClientFactory
	logger        *slog.Logger
}

// NewExecutor creates a new job Executor decoupled from any specific VM backend.
func NewExecutor(backend virtualization.Backend, factory ClientFactory, logger *slog.Logger) *Executor {
	if factory == nil {
		factory = func(info virtualization.VMInfo) (guestclient.Client, error) {
			return guestclient.DialVsock(info.VsockCID, info.VsockPort)
		}
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Executor{
		backend:       backend,
		clientFactory: factory,
		logger:        logger,
	}
}

// Run executes a single job inside a dedicated virtual machine.
func (e *Executor) Run(ctx context.Context, opts Options) (*Result, error) {
	start := time.Now()
	out := opts.Output
	if out == nil {
		out = io.Discard
	}

	if opts.Job.TimeoutMinutes > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(opts.Job.TimeoutMinutes)*time.Minute)
		defer cancel()
	}

	res := &Result{
		JobID:   opts.Job.ID,
		Status:  stepexec.StatusFailure,
		Outputs: make(map[string]string),
	}

	runnerLabel := opts.Job.PrimaryRunner()
	fmt.Fprintf(out, "==> Job %q (%s)\n", opts.Job.DisplayName(), runnerLabel)

	vm, err := e.backend.CreateVM(ctx, virtualization.VMConfig{
		RunnerLabel:    runnerLabel,
		CPUs:           opts.CPUs,
		MemoryMB:       opts.MemoryMB,
		Retain:         opts.RetainVM,
		GuestAgentPath: opts.GuestAgentPath,
		VsockPort:      guestclient.DefaultVsockPort,
	})
	if err != nil {
		res.Err = fmt.Errorf("provisioning VM: %w", err)
		res.Duration = time.Since(start)
		return res, res.Err
	}

	// Ensure VM is stopped and cleaned up unless retained.
	defer func() {
		res.VMInfo = vm.Info()
		if opts.RetainVM {
			fmt.Fprintf(out, "\n[retained VM] id=%s image=%s pid=%d cid=%d disk=%s console=%s\n",
				res.VMInfo.ID, res.VMInfo.Image, res.VMInfo.PID, res.VMInfo.VsockCID, res.VMInfo.DiskPath, res.VMInfo.ConsoleLog)
			return
		}
		stopCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if sErr := vm.Stop(stopCtx); sErr != nil {
			e.logger.Warn("failed stopping VM", "id", vm.ID(), "error", sErr)
		}
		if cErr := vm.Cleanup(); cErr != nil {
			e.logger.Warn("failed cleaning up VM", "id", vm.ID(), "error", cErr)
		}
	}()

	e.logger.Info("booting VM", "id", vm.ID(), "runner", runnerLabel, "cid", vm.Info().VsockCID)
	if err := vm.Start(ctx); err != nil {
		res.Err = fmt.Errorf("starting VM: %w", err)
		res.Duration = time.Since(start)
		return res, res.Err
	}

	gClient, err := e.clientFactory(vm.Info())
	if err != nil {
		res.Err = fmt.Errorf("connecting to guest agent: %w", err)
		res.Duration = time.Since(start)
		return res, res.Err
	}
	defer gClient.Close()

	bootTimeout := opts.BootTimeout
	if bootTimeout <= 0 {
		bootTimeout = 3 * time.Minute
	}
	readyCtx, readyCancel := context.WithTimeout(ctx, bootTimeout)
	sysInfo, err := gClient.WaitReady(readyCtx)
	readyCancel()
	if err != nil {
		res.Err = fmt.Errorf("waiting for guest agent readiness (console log: %s): %w", vm.Info().ConsoleLog, err)
		res.Duration = time.Since(start)
		return res, res.Err
	}
	e.logger.Info("guest agent ready",
		"vm_id", vm.ID(),
		"os", sysInfo.GetOs(),
		"arch", sysInfo.GetArch(),
		"kernel", sysInfo.GetKernelVersion(),
		"agent_version", sysInfo.GetAgentVersion(),
	)

	repoName := filepath.Base(opts.WorkDir)
	guestWorkspace := "/home/runner/work/" + repoName
	e.logger.Info("transferring workspace", "host", opts.WorkDir, "guest", guestWorkspace)
	wsRes, err := workspace.Transfer(ctx, gClient, workspace.Options{
		HostDir:       opts.WorkDir,
		GuestDir:      guestWorkspace,
		IncludeGitDir: opts.IncludeGitDir,
	})
	if err != nil {
		res.Err = fmt.Errorf("preparing workspace: %w", err)
		res.Duration = time.Since(start)
		return res, res.Err
	}
	e.logger.Debug("workspace transferred", "files", wsRes.FilesTransferred, "bytes", wsRes.BytesTransferred)

	// Upload event payload JSON to GITHUB_EVENT_PATH inside the guest.
	eventPathGuest := "/tmp/actqemu/event.json"
	eventPayload := opts.EventPayload
	if eventPayload == nil {
		eventPayload = map[string]any{}
	}
	eventBytes, err := json.MarshalIndent(eventPayload, "", "  ")
	if err != nil {
		res.Err = fmt.Errorf("marshaling event payload: %w", err)
		res.Duration = time.Since(start)
		return res, res.Err
	}
	if _, err := gClient.Upload(ctx, func(send func(*guestv1.FileChunk) error) error {
		return send(&guestv1.FileChunk{
			Path: eventPathGuest,
			Mode: 0o644,
			Data: eventBytes,
			Eof:  true,
		})
	}); err != nil {
		res.Err = fmt.Errorf("uploading event payload: %w", err)
		res.Duration = time.Since(start)
		return res, res.Err
	}

	wfName := ""
	if opts.Workflow != nil {
		wfName = opts.Workflow.Name
	}
	evalCtx, baseEnv := environment.Build(environment.BuildOptions{
		HostWorkDir:    opts.WorkDir,
		GuestWorkspace: guestWorkspace,
		WorkflowName:   wfName,
		EventName:      opts.EventName,
		EventPayload:   eventPayload,
		EventPathGuest: eventPathGuest,
		Secrets:        opts.Secrets,
		Vars:           opts.Vars,
	})

	// Merge workflow-level and job-level env into both runtime env and expression env context.
	if opts.Workflow != nil {
		for k, v := range opts.Workflow.Env {
			iv, err := evaluator.Interpolate(v, evalCtx)
			if err != nil {
				res.Err = fmt.Errorf("evaluating workflow env %q: %w", k, err)
				res.Duration = time.Since(start)
				return res, res.Err
			}
			baseEnv[k] = iv
			evalCtx.Env[k] = iv
		}
	}
	for k, v := range opts.Job.Env {
		iv, err := evaluator.Interpolate(v, evalCtx)
		if err != nil {
			res.Err = fmt.Errorf("evaluating job env %q: %w", k, err)
			res.Duration = time.Since(start)
			return res, res.Err
		}
		baseEnv[k] = iv
		evalCtx.Env[k] = iv
	}

	// Initialize secret masker with all provided secret values.
	masker := commands.NewMasker()
	for _, secretVal := range opts.Secrets {
		masker.Add(secretVal)
	}

	var pathPrepend []string
	var firstFailureErr error
	stepRunner := stepexec.NewExecutor(gClient)

	for i, st := range opts.Job.Steps {
		if ctx.Err() != nil {
			evalCtx.Cancelled = true
			evalCtx.JobStatus = "cancelled"
		}

		shouldRun, err := evaluator.EvalCondition(st.If, evalCtx)
		if err != nil {
			res.Err = fmt.Errorf("evaluating condition for step %q: %w", st.DisplayName(i), err)
			res.Duration = time.Since(start)
			return res, res.Err
		}

		stepName, _ := evaluator.Interpolate(st.DisplayName(i), evalCtx)
		if !shouldRun {
			fmt.Fprintf(out, "\n--- Step %d/%d: %s [skipped] ---\n", i+1, len(opts.Job.Steps), masker.Mask(stepName))
			skippedRes := &stepexec.Result{
				ExecutionID: fmt.Sprintf("%s-step-%d", vm.ID(), i+1),
				Status:      stepexec.StatusSkipped,
				Outcome:     stepexec.StatusSkipped,
				Conclusion:  stepexec.StatusSkipped,
			}
			res.StepResults = append(res.StepResults, skippedRes)
			if st.ID != "" {
				evalCtx.Steps[st.ID] = &exprctx.StepContext{
					Outputs:    map[string]string{},
					Outcome:    string(stepexec.StatusSkipped),
					Conclusion: string(stepexec.StatusSkipped),
				}
			}
			continue
		}

		// Resolve step-level env (for this step only) and interpolate step fields.
		stepEnv := make(map[string]string, len(baseEnv)+len(st.Env))
		for k, v := range baseEnv {
			stepEnv[k] = v
		}
		stepEvalEnv := make(map[string]string, len(evalCtx.Env)+len(st.Env))
		for k, v := range evalCtx.Env {
			stepEvalEnv[k] = v
		}
		for k, v := range st.Env {
			iv, err := evaluator.Interpolate(v, evalCtx)
			if err != nil {
				res.Err = fmt.Errorf("evaluating step %q env %q: %w", stepName, k, err)
				res.Duration = time.Since(start)
				return res, res.Err
			}
			stepEnv[k] = iv
			stepEvalEnv[k] = iv
		}

		// Temporarily expose step env inside evalCtx for interpolating run/shell/working-directory.
		savedEnv := evalCtx.Env
		evalCtx.Env = stepEvalEnv

		resolvedStep := *st
		resolvedStep.Env = nil // already merged into stepEnv
		if resolvedStep.Shell == "" {
			resolvedStep.Shell = resolveDefaultShell(opts.Workflow, opts.Job)
		}
		if resolvedStep.WorkingDirectory == "" {
			resolvedStep.WorkingDirectory = resolveDefaultWorkDir(opts.Workflow, opts.Job)
		}

		if resolvedStep.Run != "" {
			resolvedStep.Run, err = evaluator.Interpolate(resolvedStep.Run, evalCtx)
			if err != nil {
				evalCtx.Env = savedEnv
				res.Err = fmt.Errorf("interpolating step %q run: %w", stepName, err)
				res.Duration = time.Since(start)
				return res, res.Err
			}
		}
		if resolvedStep.WorkingDirectory != "" {
			resolvedStep.WorkingDirectory, err = evaluator.Interpolate(resolvedStep.WorkingDirectory, evalCtx)
			if err != nil {
				evalCtx.Env = savedEnv
				res.Err = fmt.Errorf("interpolating step %q working-directory: %w", stepName, err)
				res.Duration = time.Since(start)
				return res, res.Err
			}
		}
		evalCtx.Env = savedEnv

		fmt.Fprintf(out, "\n--- Step %d/%d: %s ---\n", i+1, len(opts.Job.Steps), masker.Mask(stepName))

		stdoutWriter := commands.NewStreamWriter(out, masker, true, opts.Verbose)
		stderrWriter := commands.NewStreamWriter(out, masker, false, opts.Verbose)

		sRes, runErr := stepRunner.Run(ctx, &resolvedStep, stepexec.Context{
			StepIndex:    i,
			ExecutionID:  fmt.Sprintf("%s-step-%d", vm.ID(), i+1),
			WorkspaceDir: guestWorkspace,
			Env:          stepEnv,
			PathPrepend:  pathPrepend,
			Stdout:       stdoutWriter,
			Stderr:       stderrWriter,
		})
		_ = stdoutWriter.Flush()
		_ = stderrWriter.Flush()

		res.StepResults = append(res.StepResults, sRes)

		// Apply GITHUB_ENV and GITHUB_PATH mutations strictly for subsequent steps.
		for k, v := range sRes.EnvUpdates {
			baseEnv[k] = v
			evalCtx.Env[k] = v
		}
		if len(sRes.PathPrepend) > 0 {
			// Prepend newly added paths ahead of earlier ones, matching GitHub Actions behavior.
			pathPrepend = append(sRes.PathPrepend, pathPrepend...)
		}

		if st.ID != "" {
			evalCtx.Steps[st.ID] = &exprctx.StepContext{
				Outputs:    sRes.Outputs,
				Outcome:    string(sRes.Outcome),
				Conclusion: string(sRes.Conclusion),
			}
		}

		if runErr != nil {
			fmt.Fprintf(out, "\n[FAILED] Step %q: %v\n", masker.Mask(stepName), runErr)
			if firstFailureErr == nil {
				firstFailureErr = fmt.Errorf("step %q failed: %w", stepName, runErr)
			}
			evalCtx.JobStatus = "failure"
		}
	}

	// Evaluate job outputs.
	for k, v := range opts.Job.Outputs {
		val, err := evaluator.Interpolate(v, evalCtx)
		if err != nil {
			e.logger.Warn("failed evaluating job output", "output", k, "error", err)
			continue
		}
		res.Outputs[k] = val
	}

	res.Duration = time.Since(start)
	if firstFailureErr != nil {
		res.Status = stepexec.StatusFailure
		res.Err = firstFailureErr
		return res, firstFailureErr
	}

	res.Status = stepexec.StatusSuccess
	fmt.Fprintf(out, "\n==> Job %q succeeded (%s)\n", opts.Job.DisplayName(), res.Duration.Round(time.Millisecond))
	return res, nil
}

func resolveDefaultShell(wf *model.Workflow, j *model.Job) string {
	if j != nil && j.Defaults.Run.Shell != "" {
		return j.Defaults.Run.Shell
	}
	if wf != nil && wf.Defaults.Run.Shell != "" {
		return wf.Defaults.Run.Shell
	}
	return ""
}

func resolveDefaultWorkDir(wf *model.Workflow, j *model.Job) string {
	if j != nil && j.Defaults.Run.WorkingDirectory != "" {
		return j.Defaults.Run.WorkingDirectory
	}
	if wf != nil && wf.Defaults.Run.WorkingDirectory != "" {
		return wf.Defaults.Run.WorkingDirectory
	}
	return ""
}
