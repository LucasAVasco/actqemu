package job

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"time"

	"github.com/LucasAVAsco/actqemu/internal/actions/composite"
	dockeraction "github.com/LucasAVAsco/actqemu/internal/actions/docker"
	jsaction "github.com/LucasAVAsco/actqemu/internal/actions/javascript"
	"github.com/LucasAVAsco/actqemu/internal/actions/resolver"
	"github.com/LucasAVAsco/actqemu/internal/artifacts"
	"github.com/LucasAVAsco/actqemu/internal/cache"
	"github.com/LucasAVAsco/actqemu/internal/events"
	exprctx "github.com/LucasAVAsco/actqemu/internal/expression/context"
	"github.com/LucasAVAsco/actqemu/internal/expression/evaluator"
	guestclient "github.com/LucasAVAsco/actqemu/internal/guest/client"
	"github.com/LucasAVAsco/actqemu/internal/logging"
	"github.com/LucasAVAsco/actqemu/internal/metrics"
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
	Workflow         *model.Workflow
	Job              *model.Job
	InstanceName     string
	Matrix           map[string]any
	Needs            map[string]*exprctx.NeedContext
	WorkDir          string
	EventName        string
	EventPayload     map[string]any
	Secrets          map[string]string
	Vars             map[string]string
	CPUs             int
	MemoryMB         int
	DiskSize         string
	SwapSize         string
	RetainVM         bool
	NoColor          bool
	NoMetrics        bool
	Verbose          bool
	GuestAgentPath   string
	ActionCacheDir   string
	RuntimeCacheDir  string
	ActionResolver   *resolver.Resolver
	NodeRuntime      jsaction.RuntimeProvisioner
	ArtifactStore    *artifacts.Store
	CacheStore       *cache.Store
	CacheServerURL   string
	CacheServerToken string
	BootTimeout      time.Duration
	IncludeGitDir    bool
	Output           io.Writer
}

// Result captures the overall outcome of a job execution.
type Result struct {
	JobID       string
	Status      stepexec.Status
	Outputs     map[string]string
	VMInfo      virtualization.VMInfo
	StepResults []*stepexec.Result
	Metrics     *metrics.Summary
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

type preparedAction struct {
	stepIndex      int
	step           *model.Step
	actionID       string
	resolved       *resolver.ResolvedAction
	guestActionDir string
	guestNodeBin   string
	state          map[string]string
	interpolatedW  map[string]string
}

// Run executes a single job inside a dedicated virtual machine.
func (e *Executor) Run(ctx context.Context, opts Options) (*Result, error) {
	start := time.Now()
	rawOut := opts.Output
	if rawOut == nil {
		rawOut = io.Discard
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
	if len(opts.Matrix) > 0 {
		mCtx := exprctx.New()
		mCtx.Matrix = opts.Matrix
		if interp, iErr := evaluator.Interpolate(runnerLabel, mCtx); iErr == nil && interp != "" {
			runnerLabel = interp
		}
	}
	displayJob := opts.InstanceName
	if displayJob == "" {
		displayJob = opts.Job.DisplayName()
	}
	jobOut := logging.NewPrefixedWriterWithColor(rawOut, displayJob, !opts.NoColor)
	defer jobOut.Flush()
	out := io.Writer(jobOut)

	fmt.Fprintf(out, "==> Job %q (%s)\n", displayJob, runnerLabel)

	// Resolve all `uses:` action references upfront before booting the VM.
	actResolver := opts.ActionResolver
	if actResolver == nil {
		actResolver = resolver.New(opts.ActionCacheDir, e.logger)
	}
	resolvedActions := make(map[int]*preparedAction)
	builtinActions := make(map[int]builtinKind)
	for i, st := range opts.Job.Steps {
		if st.Uses == "" {
			continue
		}
		if bk := detectBuiltinAction(st.Uses); bk != builtinNone {
			builtinActions[i] = bk
			continue
		}
		ra, err := actResolver.Resolve(ctx, opts.WorkDir, st.Uses)
		if err != nil {
			res.Err = fmt.Errorf("resolving action for step %q: %w", st.DisplayName(i), err)
			res.Duration = time.Since(start)
			return res, res.Err
		}
		actionID := st.ID
		if actionID == "" {
			actionID = fmt.Sprintf("step-%d", i+1)
		}
		resolvedActions[i] = &preparedAction{
			stepIndex: i,
			step:      st,
			actionID:  actionID,
			resolved:  ra,
			state:     make(map[string]string),
		}
	}

	vm, err := e.backend.CreateVM(ctx, virtualization.VMConfig{
		RunnerLabel:    runnerLabel,
		CPUs:           opts.CPUs,
		MemoryMB:       opts.MemoryMB,
		DiskSize:       opts.DiskSize,
		SwapSize:       opts.SwapSize,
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

	if opts.SwapSize != "" {
		if err := configureGuestSwap(ctx, gClient, opts.SwapSize); err != nil {
			e.logger.Warn("failed configuring guest swap", "swap_size", opts.SwapSize, "error", err)
		}
	}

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
	gitInfo := environment.DetectGitInfo(opts.WorkDir)
	eventPayload := events.BuildPayload(opts.EventName, gitInfo, opts.EventPayload)
	eventBytes, err := json.MarshalIndent(eventPayload, "", "  ")
	if err != nil {
		res.Err = fmt.Errorf("marshaling event payload: %w", err)
		res.Duration = time.Since(start)
		return res, res.Err
	}
	uploadEvent := func() error {
		_, uErr := gClient.Upload(ctx, func(send func(*guestv1.FileChunk) error) error {
			return send(&guestv1.FileChunk{
				Path: eventPathGuest,
				Mode: 0o600,
				Data: eventBytes,
				Eof:  true,
			})
		})
		return uErr
	}
	if err := uploadEvent(); err != nil {
		// Older prepared images may start a baked guest agent before cloud-init creates /tmp/actqemu.
		_, _ = gClient.Execute(ctx, guestclient.ExecOptions{
			ExecutionID: "ensure-tmp-actqemu",
			Executable:  "mkdir",
			Args:        []string{"-p", "/tmp/actqemu"},
		})
		if retryErr := uploadEvent(); retryErr != nil {
			res.Err = fmt.Errorf("uploading event payload: %w", retryErr)
			res.Duration = time.Since(start)
			return res, res.Err
		}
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
	for k, v := range opts.Matrix {
		evalCtx.Matrix[k] = v
	}
	for k, v := range opts.Needs {
		evalCtx.Needs[k] = v
	}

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
	baseEnv["ACTQEMU"] = "true"
	evalCtx.Env["ACTQEMU"] = "true"
	evalCtx.Vars["ACTQEMU"] = "true"
	if opts.CacheServerURL != "" && opts.CacheServerToken != "" {
		baseEnv["ACTIONS_CACHE_URL"] = opts.CacheServerURL
		baseEnv["ACTIONS_RESULTS_URL"] = opts.CacheServerURL
		baseEnv["ACTIONS_CACHE_SERVICE_V2"] = "true"
		baseEnv["ACTIONS_RUNTIME_TOKEN"] = opts.CacheServerToken
	}

	masker := commands.NewMasker()
	for _, secretVal := range opts.Secrets {
		masker.Add(secretVal)
	}
	if opts.CacheServerToken != "" {
		masker.Add(opts.CacheServerToken)
	}

	nodeProvisioner := opts.NodeRuntime
	if nodeProvisioner == nil {
		nodeProvisioner = jsaction.NewRuntimeManager(opts.RuntimeCacheDir, e.logger)
	}
	jsRunner := jsaction.NewExecutor(gClient)
	compRunner := composite.NewExecutor(gClient, actResolver, nodeProvisioner)
	dockerRunner := dockeraction.NewExecutor(gClient)

	// Upload JavaScript actions and ensure Node.js runtimes inside the guest.
	for i := range opts.Job.Steps {
		pa, ok := resolvedActions[i]
		if !ok || pa.resolved.Metadata == nil || !pa.resolved.Metadata.IsJavaScript() {
			continue
		}
		nodeBin, err := nodeProvisioner.EnsureInGuest(ctx, gClient, pa.resolved.Metadata.NodeMajorVersion())
		if err != nil {
			res.Err = fmt.Errorf("provisioning Node.js runtime for %q: %w", pa.resolved.Ref.Raw, err)
			res.Duration = time.Since(start)
			return res, res.Err
		}
		guestDir, err := jsRunner.UploadAction(ctx, fmt.Sprintf("%s-%d", pa.actionID, i+1), pa.resolved.LocalDir)
		if err != nil {
			res.Err = err
			res.Duration = time.Since(start)
			return res, res.Err
		}
		pa.guestNodeBin = nodeBin
		pa.guestActionDir = guestDir
	}

	var (
		pathPrepend     []string
		firstFailureErr error
		postStack       []*preparedAction
		postCacheSaves  []*pendingCacheSave
		metricsCol      *metrics.Collector
	)

	// Start collecting VM resource metrics from job start (not from VM boot or workspace/action prep).
	if !opts.NoMetrics {
		metricsCol = metrics.NewCollector(gClient, 500*time.Millisecond)
		metricsCol.Start(ctx)
		defer func() {
			if metricsCol != nil && res.Metrics == nil {
				stopCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				res.Metrics = metricsCol.Stop(stopCtx)
				cancel()
			}
		}()
	}

	// PRE PHASE: run pre hooks of JavaScript actions in forward order.
	for i, st := range opts.Job.Steps {
		pa, ok := resolvedActions[i]
		if !ok || pa.resolved.Metadata == nil || !pa.resolved.Metadata.IsJavaScript() || pa.resolved.Metadata.Runs.Pre == "" {
			continue
		}
		preCond := pa.resolved.Metadata.Runs.PreIf
		if preCond == "" {
			preCond = "always()"
		}
		runPre, err := evaluator.EvalCondition(preCond, evalCtx)
		if err != nil {
			res.Err = fmt.Errorf("evaluating pre-if for %q: %w", st.DisplayName(i), err)
			res.Duration = time.Since(start)
			return res, res.Err
		}
		if !runPre {
			continue
		}

		withMap, err := interpolateMap(st.With, evalCtx)
		if err != nil {
			res.Err = fmt.Errorf("interpolating inputs for pre %q: %w", st.DisplayName(i), err)
			res.Duration = time.Since(start)
			return res, res.Err
		}
		pa.interpolatedW = withMap

		stepEnv, err := mergeStepEnv(baseEnv, st.Env, evalCtx)
		if err != nil {
			res.Err = err
			res.Duration = time.Since(start)
			return res, res.Err
		}

		fmt.Fprintf(out, "\n--- Pre: %s ---\n", masker.Mask(st.DisplayName(i)))
		stdoutWriter := commands.NewStreamWriter(out, masker, true, opts.Verbose)
		stderrWriter := commands.NewStreamWriter(out, masker, false, opts.Verbose)

		pRes, runErr := jsRunner.RunPhase(ctx, jsaction.PhaseOptions{
			ExecutionID:     fmt.Sprintf("%s-pre-%d", vm.ID(), i+1),
			ActionID:        pa.actionID,
			Phase:           jsaction.PhasePre,
			Entrypoint:      pa.resolved.Metadata.Runs.Pre,
			Action:          pa.resolved,
			GuestActionDir:  pa.guestActionDir,
			GuestNodeBin:    pa.guestNodeBin,
			WorkspaceDir:    guestWorkspace,
			Env:             stepEnv,
			PathPrepend:     pathPrepend,
			With:            withMap,
			State:           pa.state,
			ContinueOnError: st.ContinueOnError,
			Stdout:          stdoutWriter,
			Stderr:          stderrWriter,
		})
		_ = stdoutWriter.Flush()
		_ = stderrWriter.Flush()
		mergeStreamCommands(pRes, stdoutWriter)

		applyEnvAndPath(baseEnv, evalCtx, &pathPrepend, pRes)
		for k, v := range pRes.StateUpdates {
			pa.state[k] = v
		}
		if pa.resolved.Metadata.Runs.Post != "" {
			postStack = append(postStack, pa)
		}
		if runErr != nil {
			maskedErr := fmt.Errorf("%s", masker.Mask(runErr.Error()))
			fmt.Fprintf(out, "\n[FAILED] Pre %q: %v\n", masker.Mask(st.DisplayName(i)), maskedErr)
			if firstFailureErr == nil {
				firstFailureErr = fmt.Errorf("pre %q failed: %w", masker.Mask(st.DisplayName(i)), maskedErr)
			}
			evalCtx.JobStatus = "failure"
		}
	}

	// MAIN PHASE: execute job steps sequentially.
	stepRunner := stepexec.NewExecutor(gClient)

	for i, st := range opts.Job.Steps {
		if ctx.Err() != nil {
			evalCtx.Cancelled = true
			evalCtx.JobStatus = "cancelled"
			stepName, _ := evaluator.Interpolate(st.DisplayName(i), evalCtx)
			fmt.Fprintf(out, "\n--- Step %d/%d: %s [skipped] ---\n", i+1, len(opts.Job.Steps), masker.Mask(stepName))
			skippedRes := &stepexec.Result{
				ExecutionID: fmt.Sprintf("%s-step-%d", vm.ID(), i+1),
				Name:        stepName,
				Status:      stepexec.StatusSkipped,
				Outcome:     stepexec.StatusSkipped,
				Conclusion:  stepexec.StatusSkipped,
			}
			res.StepResults = append(res.StepResults, skippedRes)
			continue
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
				Name:        stepName,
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

		stepEnv, err := mergeStepEnv(baseEnv, st.Env, evalCtx)
		if err != nil {
			res.Err = fmt.Errorf("evaluating step %q env: %w", stepName, err)
			res.Duration = time.Since(start)
			return res, res.Err
		}

		fmt.Fprintf(out, "\n--- Step %d/%d: %s ---\n", i+1, len(opts.Job.Steps), masker.Mask(stepName))
		stdoutWriter := commands.NewStreamWriter(out, masker, true, opts.Verbose)
		stderrWriter := commands.NewStreamWriter(out, masker, false, opts.Verbose)

		if metricsCol != nil {
			metricsCol.BeginStep(ctx)
		}

		var (
			sRes   *stepexec.Result
			runErr error
		)

		if bk, isBuiltin := builtinActions[i]; isBuiltin {
			withMap, wErr := interpolateMap(st.With, evalCtx)
			if wErr != nil {
				runErr = fmt.Errorf("interpolating inputs for %q: %w", stepName, wErr)
				sRes = &stepexec.Result{Status: stepexec.StatusFailure, Outcome: stepexec.StatusFailure, Conclusion: stepexec.StatusFailure, Err: runErr}
			} else {
				var pSave *pendingCacheSave
				sRes, pSave, runErr = runBuiltinAction(ctx, bk, gClient, opts.ArtifactStore, opts.CacheStore, guestWorkspace, withMap, stdoutWriter)
				if pSave != nil {
					postCacheSaves = append(postCacheSaves, pSave)
				}
			}
		} else if pa, isAction := resolvedActions[i]; isAction {
			if pa.resolved.Ref.Kind == resolver.KindDocker || (pa.resolved.Metadata != nil && pa.resolved.Metadata.IsDocker()) {
				withMap, wErr := interpolateMap(st.With, evalCtx)
				if wErr != nil {
					runErr = fmt.Errorf("interpolating inputs for %q: %w", stepName, wErr)
					sRes = &stepexec.Result{Status: stepexec.StatusFailure, Outcome: stepexec.StatusFailure, Conclusion: stepexec.StatusFailure, Err: runErr}
				} else {
					var timeout time.Duration
					if st.TimeoutMinutes > 0 {
						timeout = time.Duration(st.TimeoutMinutes) * time.Minute
					}
					sRes, runErr = dockerRunner.Run(ctx, dockeraction.RunOptions{
						ExecutionID:     fmt.Sprintf("%s-step-%d", vm.ID(), i+1),
						ActionID:        pa.actionID,
						Action:          pa.resolved,
						WorkspaceDir:    guestWorkspace,
						Env:             stepEnv,
						With:            withMap,
						ContinueOnError: st.ContinueOnError,
						Timeout:         timeout,
						Stdout:          stdoutWriter,
						Stderr:          stderrWriter,
					})
				}
			} else if pa.resolved.Metadata != nil && pa.resolved.Metadata.IsComposite() {
				withMap, wErr := interpolateMap(st.With, evalCtx)
				if wErr != nil {
					runErr = fmt.Errorf("interpolating inputs for %q: %w", stepName, wErr)
					sRes = &stepexec.Result{Status: stepexec.StatusFailure, Outcome: stepexec.StatusFailure, Conclusion: stepexec.StatusFailure, Err: runErr}
				} else {
					sRes, runErr = compRunner.Run(ctx, composite.RunOptions{
						ExecutionID:     fmt.Sprintf("%s-step-%d", vm.ID(), i+1),
						ActionID:        pa.actionID,
						Action:          pa.resolved,
						HostWorkDir:     opts.WorkDir,
						WorkspaceDir:    guestWorkspace,
						ParentEnv:       stepEnv,
						ParentEvalCtx:   evalCtx,
						PathPrepend:     pathPrepend,
						With:            withMap,
						Masker:          masker,
						Verbose:         opts.Verbose,
						ContinueOnError: st.ContinueOnError,
						Stdout:          out,
						Stderr:          out,
					})
				}
			} else if pa.resolved.Metadata == nil || !pa.resolved.Metadata.IsJavaScript() {
				runErr = fmt.Errorf("unsupported action type for %q", pa.resolved.Ref.Raw)
				sRes = &stepexec.Result{Status: stepexec.StatusFailure, Outcome: stepexec.StatusFailure, Conclusion: stepexec.StatusFailure, Err: runErr}
			} else {
				withMap, wErr := interpolateMap(st.With, evalCtx)
				if wErr != nil {
					runErr = fmt.Errorf("interpolating inputs for %q: %w", stepName, wErr)
					sRes = &stepexec.Result{Status: stepexec.StatusFailure, Outcome: stepexec.StatusFailure, Conclusion: stepexec.StatusFailure, Err: runErr}
				} else {
					pa.interpolatedW = withMap
					var timeout time.Duration
					if st.TimeoutMinutes > 0 {
						timeout = time.Duration(st.TimeoutMinutes) * time.Minute
					}
					sRes, runErr = jsRunner.RunPhase(ctx, jsaction.PhaseOptions{
						ExecutionID:     fmt.Sprintf("%s-step-%d", vm.ID(), i+1),
						ActionID:        pa.actionID,
						Phase:           jsaction.PhaseMain,
						Entrypoint:      pa.resolved.Metadata.Runs.Main,
						Action:          pa.resolved,
						GuestActionDir:  pa.guestActionDir,
						GuestNodeBin:    pa.guestNodeBin,
						WorkspaceDir:    guestWorkspace,
						Env:             stepEnv,
						PathPrepend:     pathPrepend,
						With:            withMap,
						State:           pa.state,
						ContinueOnError: st.ContinueOnError,
						Timeout:         timeout,
						Stdout:          stdoutWriter,
						Stderr:          stderrWriter,
					})
					_ = stdoutWriter.Flush()
					_ = stderrWriter.Flush()
					mergeStreamCommands(sRes, stdoutWriter)
					for k, v := range sRes.StateUpdates {
						pa.state[k] = v
					}
					if pa.resolved.Metadata.Runs.Post != "" && !inPostStack(postStack, pa) {
						postStack = append(postStack, pa)
					}
				}
			}
		} else {
			// Shell `run:` step
			stepEvalEnv := make(map[string]string, len(evalCtx.Env)+len(st.Env))
			for k, v := range evalCtx.Env {
				stepEvalEnv[k] = v
			}
			for k := range st.Env {
				stepEvalEnv[k] = stepEnv[k]
			}
			stepEvalEnv["ACTQEMU"] = "true"

			savedEnv := evalCtx.Env
			evalCtx.Env = stepEvalEnv

			resolvedStep := *st
			resolvedStep.Env = nil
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

			sRes, runErr = stepRunner.Run(ctx, &resolvedStep, stepexec.Context{
				StepIndex:    i,
				ExecutionID:  fmt.Sprintf("%s-step-%d", vm.ID(), i+1),
				WorkspaceDir: guestWorkspace,
				Env:          stepEnv,
				PathPrepend:  pathPrepend,
				Stdout:       stdoutWriter,
				Stderr:       stderrWriter,
			})
		}

		_ = stdoutWriter.Flush()
		_ = stderrWriter.Flush()
		mergeStreamCommands(sRes, stdoutWriter)
		if metricsCol != nil {
			stepM := metricsCol.EndStep(context.Background())
			if sRes != nil {
				sRes.Metrics = stepM
			}
		}
		if sRes != nil && sRes.Name == "" {
			sRes.Name = stepName
		}

		res.StepResults = append(res.StepResults, sRes)
		applyEnvAndPath(baseEnv, evalCtx, &pathPrepend, sRes)

		if st.ID != "" {
			evalCtx.Steps[st.ID] = &exprctx.StepContext{
				Outputs:    sRes.Outputs,
				Outcome:    string(sRes.Outcome),
				Conclusion: string(sRes.Conclusion),
			}
		}

		if runErr != nil {
			if ctx.Err() != nil {
				if sRes != nil {
					sRes.Status = stepexec.StatusAborted
					sRes.Outcome = stepexec.StatusAborted
					sRes.Conclusion = stepexec.StatusAborted
				}
				fmt.Fprintf(out, "\n[ABORTED] Step %q\n", masker.Mask(stepName))
				evalCtx.Cancelled = true
				evalCtx.JobStatus = "cancelled"
				continue
			}
			maskedErr := fmt.Errorf("%s", masker.Mask(runErr.Error()))
			if sRes != nil {
				sRes.Err = maskedErr
			}
			fmt.Fprintf(out, "\n[FAILED] Step %q: %v\n", masker.Mask(stepName), maskedErr)
			if firstFailureErr == nil {
				firstFailureErr = fmt.Errorf("step %q failed: %w", masker.Mask(stepName), maskedErr)
			}
			evalCtx.JobStatus = "failure"
		}
	}

	// POST PHASE: run post hooks in reverse (LIFO) order, even after step failures.
	for idx := len(postStack) - 1; idx >= 0; idx-- {
		pa := postStack[idx]
		postCond := pa.resolved.Metadata.Runs.PostIf
		if postCond == "" {
			postCond = "always()"
		}
		runPost, err := evaluator.EvalCondition(postCond, evalCtx)
		if err != nil || !runPost {
			continue
		}

		stepEnv, err := mergeStepEnv(baseEnv, pa.step.Env, evalCtx)
		if err != nil {
			continue
		}

		fmt.Fprintf(out, "\n--- Post: %s ---\n", masker.Mask(pa.step.DisplayName(pa.stepIndex)))
		stdoutWriter := commands.NewStreamWriter(out, masker, true, opts.Verbose)
		stderrWriter := commands.NewStreamWriter(out, masker, false, opts.Verbose)

		pRes, pErr := jsRunner.RunPhase(ctx, jsaction.PhaseOptions{
			ExecutionID:     fmt.Sprintf("%s-post-%d", vm.ID(), pa.stepIndex+1),
			ActionID:        pa.actionID,
			Phase:           jsaction.PhasePost,
			Entrypoint:      pa.resolved.Metadata.Runs.Post,
			Action:          pa.resolved,
			GuestActionDir:  pa.guestActionDir,
			GuestNodeBin:    pa.guestNodeBin,
			WorkspaceDir:    guestWorkspace,
			Env:             stepEnv,
			PathPrepend:     pathPrepend,
			With:            pa.interpolatedW,
			State:           pa.state,
			ContinueOnError: pa.step.ContinueOnError,
			Stdout:          stdoutWriter,
			Stderr:          stderrWriter,
		})
		_ = stdoutWriter.Flush()
		_ = stderrWriter.Flush()
		mergeStreamCommands(pRes, stdoutWriter)
		applyEnvAndPath(baseEnv, evalCtx, &pathPrepend, pRes)
		if pErr != nil {
			maskedErr := fmt.Errorf("%s", masker.Mask(pErr.Error()))
			fmt.Fprintf(out, "\n[FAILED] Post %q: %v\n", masker.Mask(pa.step.DisplayName(pa.stepIndex)), maskedErr)
			if firstFailureErr == nil {
				firstFailureErr = fmt.Errorf("post %q failed: %w", masker.Mask(pa.step.DisplayName(pa.stepIndex)), maskedErr)
			}
		}
	}

	// Post-job cache saves for actions/cache misses (only when job succeeded).
	if firstFailureErr == nil && opts.CacheStore != nil {
		for _, cs := range postCacheSaves {
			entry, cErr := opts.CacheStore.Save(ctx, gClient, guestWorkspace, cs.key, cs.paths)
			if cErr != nil {
				e.logger.Warn("post-job cache save failed", "key", cs.key, "error", cErr)
				continue
			}
			fmt.Fprintf(out, "\n[local cache] post-saved key=%q (%d bytes)\n", entry.Key, entry.Size)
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
	if ctx.Err() != nil {
		res.Status = stepexec.StatusAborted
		return res, nil
	}

	res.Status = stepexec.StatusSuccess
	fmt.Fprintf(out, "\n==> Job %q succeeded (%s)\n", displayJob, res.Duration.Round(time.Millisecond))
	return res, nil
}

func mergeStepEnv(baseEnv, stepOverrides map[string]string, evalCtx *exprctx.EvalContext) (map[string]string, error) {
	merged := make(map[string]string, len(baseEnv)+len(stepOverrides))
	for k, v := range baseEnv {
		merged[k] = v
	}
	for k, v := range stepOverrides {
		iv, err := evaluator.Interpolate(v, evalCtx)
		if err != nil {
			return nil, fmt.Errorf("env %q: %w", k, err)
		}
		merged[k] = iv
	}
	merged["ACTQEMU"] = "true"
	return merged, nil
}

func interpolateMap(m map[string]string, evalCtx *exprctx.EvalContext) (map[string]string, error) {
	out := make(map[string]string, len(m))
	for k, v := range m {
		iv, err := evaluator.Interpolate(v, evalCtx)
		if err != nil {
			return nil, fmt.Errorf("input %q: %w", k, err)
		}
		out[k] = iv
	}
	return out, nil
}

func applyEnvAndPath(baseEnv map[string]string, evalCtx *exprctx.EvalContext, pathPrepend *[]string, sRes *stepexec.Result) {
	if sRes == nil {
		return
	}
	for k, v := range sRes.EnvUpdates {
		baseEnv[k] = v
		evalCtx.Env[k] = v
	}
	if len(sRes.PathPrepend) > 0 {
		*pathPrepend = append(sRes.PathPrepend, *pathPrepend...)
	}
}

func mergeStreamCommands(res *stepexec.Result, sw *commands.StreamWriter) {
	if res == nil || sw == nil {
		return
	}
	if res.StateUpdates == nil {
		res.StateUpdates = make(map[string]string)
	}
	if res.Outputs == nil {
		res.Outputs = make(map[string]string)
	}
	if res.EnvUpdates == nil {
		res.EnvUpdates = make(map[string]string)
	}
	for k, v := range sw.StateUpdates {
		res.StateUpdates[k] = v
	}
	for k, v := range sw.Outputs {
		res.Outputs[k] = v
	}
	for k, v := range sw.EnvUpdates {
		res.EnvUpdates[k] = v
	}
	if len(sw.PathPrepend) > 0 {
		res.PathPrepend = append(sw.PathPrepend, res.PathPrepend...)
	}
}

func inPostStack(stack []*preparedAction, target *preparedAction) bool {
	for _, item := range stack {
		if item == target {
			return true
		}
	}
	return false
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

func configureGuestSwap(ctx context.Context, client guestclient.Client, swapSize string) error {
	var script string
	if swapSize == "0" {
		script = "sudo swapoff -a 2>/dev/null || true; sudo rm -f /swapfile"
	} else {
		script = fmt.Sprintf(`set -e
TARGET_BYTES=$(numfmt --from=iec %q 2>/dev/null || echo 0)
CUR_BYTES=$(stat -c %%s /swapfile 2>/dev/null || echo 0)
if [ "$TARGET_BYTES" != "0" ] && [ "$CUR_BYTES" = "$TARGET_BYTES" ] && swapon --show | grep -q /swapfile; then
  exit 0
fi
sudo swapoff -a 2>/dev/null || true
sudo rm -f /swapfile
sudo fallocate -l %q /swapfile
sudo chmod 600 /swapfile
sudo mkswap /swapfile >/dev/null
sudo swapon /swapfile`, swapSize, swapSize)
	}
	res, err := client.Execute(ctx, guestclient.ExecOptions{
		ExecutionID: "configure-swap",
		Executable:  "bash",
		Args:        []string{"-c", script},
	})
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("swap configuration exited with code %d", res.ExitCode)
	}
	return nil
}
