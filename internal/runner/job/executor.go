package job

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"time"

	guestclient "github.com/LucasAVAsco/actqemu/internal/guest/client"
	stepexec "github.com/LucasAVAsco/actqemu/internal/runner/step"
	"github.com/LucasAVAsco/actqemu/internal/virtualization"
	"github.com/LucasAVAsco/actqemu/internal/workflow/model"
	"github.com/LucasAVAsco/actqemu/internal/workspace"
)

// ClientFactory opens a GuestAgent client for a running VM.
type ClientFactory func(info virtualization.VMInfo) (guestclient.Client, error)

// Options configures a single job execution.
type Options struct {
	Workflow       *model.Workflow
	Job            *model.Job
	WorkDir        string
	CPUs           int
	MemoryMB       int
	RetainVM       bool
	GuestAgentPath string
	BootTimeout    time.Duration
	IncludeGitDir  bool
	Output         io.Writer
}

// Result captures the overall outcome of a job execution.
type Result struct {
	JobID       string
	Status      stepexec.Status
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

	res := &Result{
		JobID:  opts.Job.ID,
		Status: stepexec.StatusFailure,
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

	// Merge base workflow + job environment variables.
	baseEnv := make(map[string]string)
	baseEnv["GITHUB_WORKSPACE"] = guestWorkspace
	baseEnv["RUNNER_OS"] = "Linux"
	baseEnv["RUNNER_ARCH"] = "X64"
	baseEnv["RUNNER_TEMP"] = "/tmp/actqemu"
	baseEnv["CI"] = "true"
	if opts.Workflow != nil {
		for k, v := range opts.Workflow.Env {
			baseEnv[k] = v
		}
	}
	for k, v := range opts.Job.Env {
		baseEnv[k] = v
	}

	stepRunner := stepexec.NewExecutor(gClient)
	for i, st := range opts.Job.Steps {
		stepName := st.DisplayName(i)
		fmt.Fprintf(out, "\n--- Step %d/%d: %s ---\n", i+1, len(opts.Job.Steps), stepName)

		sRes, err := stepRunner.Run(ctx, st, stepexec.Context{
			StepIndex:    i,
			ExecutionID:  fmt.Sprintf("%s-step-%d", vm.ID(), i+1),
			WorkspaceDir: guestWorkspace,
			Env:          baseEnv,
			Stdout:       out,
			Stderr:       out,
		})
		res.StepResults = append(res.StepResults, sRes)
		if err != nil {
			fmt.Fprintf(out, "\n[FAILED] Step %q: %v\n", stepName, err)
			res.Err = fmt.Errorf("step %q failed: %w", stepName, err)
			res.Duration = time.Since(start)
			return res, res.Err
		}
	}

	res.Status = stepexec.StatusSuccess
	res.Duration = time.Since(start)
	fmt.Fprintf(out, "\n==> Job %q succeeded (%s)\n", opts.Job.DisplayName(), res.Duration.Round(time.Millisecond))
	return res, nil
}
