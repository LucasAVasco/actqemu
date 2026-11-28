package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/LucasAVAsco/actqemu/internal/artifacts"
	"github.com/LucasAVAsco/actqemu/internal/cache"
	"github.com/LucasAVAsco/actqemu/internal/config"
	"github.com/LucasAVAsco/actqemu/internal/events"
	exprctx "github.com/LucasAVAsco/actqemu/internal/expression/context"
	"github.com/LucasAVAsco/actqemu/internal/expression/evaluator"
	"github.com/LucasAVAsco/actqemu/internal/logging"
	"github.com/LucasAVAsco/actqemu/internal/runner/commands"
	"github.com/LucasAVAsco/actqemu/internal/runner/environment"
	jobexec "github.com/LucasAVAsco/actqemu/internal/runner/job"
	"github.com/LucasAVAsco/actqemu/internal/virtualization/qemu"
	qemuimage "github.com/LucasAVAsco/actqemu/internal/virtualization/qemu/image"
	"github.com/LucasAVAsco/actqemu/internal/workflow/discovery"
	"github.com/LucasAVAsco/actqemu/internal/workflow/model"
	"github.com/LucasAVAsco/actqemu/internal/workflow/planner"
	"github.com/LucasAVAsco/actqemu/internal/workflow/scheduler"
)

// version is set at build time from the SemVer git tag via -ldflags.
var version = "v0.0.0-dev"

func main() {
	if err := execute(); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

func execute() error {
	cfg, err := config.Default()
	if err != nil {
		return err
	}
	var (
		configPath  string
		memoryStr   string
		diskStr     string
		swapStr     string
		cacheMaxStr string
		cpusFlag    int
		maxParFlag  int
		abortFlag   bool
		perStepFlag bool
		noMetrFlag  bool
		retainFlag  bool
		noColorFlag bool
		verboseFlag bool
		incGitFlag  bool
		wfFlag      string
		jobFlag     string
		eventFlag   string
		agentFlag   string
		secretFlags []string
		secretFile  string
		sopsFiles   []string
		varFlags    []string
	)

	rootCmd := &cobra.Command{
		Use:           "actqemu [event]",
		Short:         "Run GitHub Actions workflows locally inside QEMU/KVM virtual machines",
		Version:       version,
		Args:          cobra.MaximumNArgs(1),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			// 1. Load actqemu.yaml and optional actqemu-local.yaml over defaults.
			if err := config.LoadAndApplyFiles(cfg, cfg.WorkDir, configPath); err != nil {
				return err
			}

			// 2. Apply explicitly provided CLI flags (highest precedence).
			f := cmd.Flags()
			if len(args) == 1 {
				cfg.EventName = args[0]
			}
			if f.Changed("workflows") {
				cfg.WorkflowPath = wfFlag
			}
			if f.Changed("job") {
				cfg.JobID = jobFlag
			}
			if f.Changed("eventpath") {
				cfg.EventPath = eventFlag
			}
			if f.Changed("cpus") {
				cfg.CPUs = cpusFlag
			}
			if f.Changed("memory") {
				mem, err := config.ParseMemoryMB(memoryStr)
				if err != nil {
					return err
				}
				cfg.MemoryMB = mem
			}
			if f.Changed("disk-size") {
				norm, _, err := config.ParseSizeMB(diskStr, false)
				if err != nil {
					return fmt.Errorf("invalid --disk-size: %w", err)
				}
				cfg.DiskSize = norm
			}
			if f.Changed("swap-size") {
				norm, _, err := config.ParseSizeMB(swapStr, true)
				if err != nil {
					return fmt.Errorf("invalid --swap-size: %w", err)
				}
				cfg.SwapSize = norm
			}
			if f.Changed("cache-max-size") {
				norm, _, err := config.ParseSizeMB(cacheMaxStr, true)
				if err != nil {
					return fmt.Errorf("invalid --cache-max-size: %w", err)
				}
				cfg.CacheMaxSize = norm
			}
			if f.Changed("max-parallel") {
				cfg.MaxParallel = maxParFlag
			}
			if f.Changed("abort-on-failure") {
				cfg.AbortOnFailure = abortFlag
			}
			if f.Changed("metrics-per-step") {
				cfg.MetricsPerStep = perStepFlag
			}
			if f.Changed("no-metrics") {
				cfg.NoMetrics = noMetrFlag
			}
			if f.Changed("retain-vms") {
				cfg.RetainVMs = retainFlag
			}
			if f.Changed("no-color") {
				cfg.NoColor = noColorFlag
			}
			if f.Changed("verbose") {
				cfg.Verbose = verboseFlag
			}
			if f.Changed("guest-agent") {
				cfg.GuestAgentPath = agentFlag
			}
			if f.Changed("include-git") {
				cfg.IncludeGitDir = incGitFlag
			}

			if secretFile != "" {
				fileSecrets, err := config.LoadKeyValueFile(secretFile)
				if err != nil {
					return err
				}
				for k, v := range fileSecrets {
					cfg.Secrets[k] = v
				}
			}
			allSOPSFiles := append(append([]string(nil), cfg.SOPSFiles...), sopsFiles...)
			for _, sf := range allSOPSFiles {
				sopsPath := sf
				if !filepath.IsAbs(sopsPath) {
					sopsPath = filepath.Join(cfg.WorkDir, sopsPath)
				}
				sopsSecrets, err := config.LoadSOPSFile(cmd.Context(), sopsPath)
				if err != nil {
					return err
				}
				for k, v := range sopsSecrets {
					cfg.Secrets[k] = v
				}
			}
			if len(secretFlags) > 0 {
				cliSecrets, err := config.ResolveSecretFlags(secretFlags, cfg.Secrets, func(key string) (string, error) {
					return config.PromptSecretTTY(key, os.Stdin, os.Stderr)
				})
				if err != nil {
					return err
				}
				for k, v := range cliSecrets {
					cfg.Secrets[k] = v
				}
			}
			if len(varFlags) > 0 {
				cliVars, err := config.ParseKeyValuePairs(varFlags)
				if err != nil {
					return err
				}
				for k, v := range cliVars {
					cfg.Vars[k] = v
				}
			}
			if err := runWorkflows(cmd.Context(), cfg); err != nil {
				masker := commands.NewMasker()
				for _, v := range cfg.Secrets {
					masker.Add(v)
				}
				return fmt.Errorf("%s", masker.Mask(err.Error()))
			}
			return nil
		},
	}

	rootCmd.Flags().StringVarP(&configPath, "config", "c", "", "Path to actqemu.yaml configuration file (default ./actqemu.yaml)")
	rootCmd.Flags().StringVarP(&wfFlag, "workflows", "W", "", "Path to workflow file or directory (default .github/workflows)")
	rootCmd.Flags().StringVarP(&jobFlag, "job", "j", "", "Run only the specified job ID (and its dependencies)")
	rootCmd.Flags().StringVarP(&eventFlag, "eventpath", "e", "", "Path to JSON event payload file")
	rootCmd.Flags().StringArrayVarP(&secretFlags, "secret", "s", nil, "Provide secret as KEY=VALUE (or KEY to read from env, SOPS/secret files, or interactive prompt)")
	rootCmd.Flags().StringVar(&secretFile, "secret-file", "", "Load secrets from a dotenv-style file")
	rootCmd.Flags().StringArrayVar(&sopsFiles, "sops-file", nil, "Decrypt secrets in-memory from a SOPS-encrypted YAML/JSON/dotenv file (repeatable)")
	rootCmd.Flags().StringArrayVar(&varFlags, "var", nil, "Provide workflow variable as KEY=VALUE")
	rootCmd.Flags().BoolVar(&cfg.ListOnly, "list", false, "List discovered workflows and jobs without running")
	rootCmd.Flags().IntVar(&cpusFlag, "cpus", cfg.CPUs, "Number of vCPUs allocated per VM")
	rootCmd.Flags().StringVar(&memoryStr, "memory", "4G", "Memory allocated per VM (e.g. 2G, 4096M)")
	rootCmd.Flags().StringVar(&diskStr, "disk-size", cfg.DiskSize, "Disk size allocated per VM (e.g. 20G, 40G)")
	rootCmd.Flags().StringVar(&swapStr, "swap-size", cfg.SwapSize, "Swap size allocated per VM (e.g. 2G, 4G, or 0 to disable)")
	rootCmd.Flags().StringVar(&cacheMaxStr, "cache-max-size", cfg.CacheMaxSize, "Maximum size per HTTP cache entry (e.g. 2G, 512M, or 0 for unlimited)")
	rootCmd.Flags().IntVar(&maxParFlag, "max-parallel", cfg.MaxParallel, "Maximum number of concurrent job VMs")
	rootCmd.Flags().BoolVar(&abortFlag, "abort-on-failure", cfg.AbortOnFailure, "Abort all running jobs and skip queued jobs on the first failure")
	rootCmd.Flags().BoolVar(&perStepFlag, "metrics-per-step", cfg.MetricsPerStep, "Show VM resource usage metrics per step in addition to per job")
	rootCmd.Flags().BoolVar(&noMetrFlag, "no-metrics", cfg.NoMetrics, "Disable VM resource usage collection and display in the summary")
	rootCmd.Flags().BoolVar(&retainFlag, "retain-vms", false, "Keep VMs running and preserve disks after execution for debugging")
	rootCmd.Flags().BoolVar(&noColorFlag, "no-color", cfg.NoColor, "Disable ANSI color output in job logs and execution summary")
	rootCmd.Flags().BoolVarP(&verboseFlag, "verbose", "v", false, "Enable verbose debug logging")
	rootCmd.Flags().StringVar(&agentFlag, "guest-agent", "", "Path to compiled actqemu-guest-agent binary")
	rootCmd.Flags().BoolVar(&incGitFlag, "include-git", false, "Include .git directory when transferring workspace")

	vmCmd := &cobra.Command{
		Use:   "vm",
		Short: "Inspect and manage retained QEMU virtual machines",
	}

	vmListCmd := &cobra.Command{
		Use:   "list",
		Short: "List retained or active VMs",
		RunE: func(cmd *cobra.Command, _ []string) error {
			logger := logging.New(os.Stderr, cfg.Verbose)
			backend := qemu.NewBackend(cfg.ImageCacheDir, cfg.VMStateDir, logger)
			vms, err := backend.ListVMs(cmd.Context())
			if err != nil {
				return err
			}
			if len(vms) == 0 {
				fmt.Println("No VMs found.")
				return nil
			}
			tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "ID\tIMAGE\tSTATUS\tPID\tCID\tDISK")
			for _, vm := range vms {
				fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%d\t%s\n",
					vm.ID, vm.Image, vm.Status, vm.PID, vm.VsockCID, vm.DiskPath)
			}
			return tw.Flush()
		},
	}

	vmPruneCmd := &cobra.Command{
		Use:   "prune",
		Short: "Stop and remove all retained or orphaned VMs",
		RunE: func(cmd *cobra.Command, _ []string) error {
			logger := logging.New(os.Stderr, cfg.Verbose)
			backend := qemu.NewBackend(cfg.ImageCacheDir, cfg.VMStateDir, logger)
			count, err := backend.PruneVMs(cmd.Context())
			if err != nil {
				return err
			}
			fmt.Printf("Removed %d VM(s).\n", count)
			return nil
		},
	}

	vmCmd.AddCommand(vmListCmd, vmPruneCmd)
	rootCmd.AddCommand(vmCmd)

	cacheCmd := &cobra.Command{
		Use:   "cache",
		Short: "Inspect and manage local workflow caches",
	}

	cacheListCmd := &cobra.Command{
		Use:   "list",
		Short: "List cached entries",
		RunE: func(_ *cobra.Command, _ []string) error {
			store := cache.NewStore(cfg.CacheDir)
			entries, err := store.List()
			if err != nil {
				return err
			}
			if len(entries) == 0 {
				fmt.Println("No cache entries found.")
				return nil
			}
			tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "KEY\tSIZE\tCREATED")
			for _, e := range entries {
				fmt.Fprintf(tw, "%s\t%d\t%s\n", e.Key, e.Size, e.CreatedAt.Format(time.RFC3339))
			}
			return tw.Flush()
		},
	}

	cachePruneCmd := &cobra.Command{
		Use:   "prune",
		Short: "Remove all local cache entries",
		RunE: func(_ *cobra.Command, _ []string) error {
			store := cache.NewStore(cfg.CacheDir)
			n, err := store.Prune()
			if err != nil {
				return err
			}
			fmt.Printf("Removed %d cache entry(ies).\n", n)
			return nil
		},
	}

	cacheCmd.AddCommand(cacheListCmd, cachePruneCmd)
	rootCmd.AddCommand(cacheCmd)

	imageCmd := &cobra.Command{
		Use:   "image",
		Short: "Manage cached and pre-baked runner VM images",
	}

	imageListCmd := &cobra.Command{
		Use:   "list",
		Short: "List cached stock and prepared runner images",
		RunE: func(_ *cobra.Command, _ []string) error {
			logger := logging.New(os.Stderr, cfg.Verbose)
			backend := qemu.NewBackend(cfg.ImageCacheDir, cfg.VMStateDir, logger)
			images, err := backend.ImageManager().List()
			if err != nil {
				return err
			}
			if len(images) == 0 {
				fmt.Println("No cached images found.")
				return nil
			}
			tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "IMAGE\tKIND\tSIZE (MB)\tPATH")
			for _, img := range images {
				fmt.Fprintf(tw, "%s\t%s\t%.1f\t%s\n", img.Name, img.Kind, float64(img.Size)/(1024*1024), img.Path)
			}
			return tw.Flush()
		},
	}

	var (
		prepareForce     bool
		prepareCPUs      int
		prepareMemory    string
		prepareSwap      string
		prepareAgent     string
		prepareWorkflows string
	)
	imagePrepareCmd := &cobra.Command{
		Use:   "prepare [runner...]",
		Short: "Pre-bake one or more runner images (or all images used by the current repository's workflows if omitted)",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			res := config.DetectPrepareResources()
			f := cmd.Flags()
			if f.Changed("cpus") {
				if prepareCPUs <= 0 {
					return fmt.Errorf("invalid --cpus %d: must be positive", prepareCPUs)
				}
				res.CPUs = prepareCPUs
			}
			if f.Changed("memory") {
				mem, err := config.ParseMemoryMB(prepareMemory)
				if err != nil {
					return fmt.Errorf("invalid --memory: %w", err)
				}
				res.MemoryMB = mem
			}
			if f.Changed("swap-size") {
				norm, _, err := config.ParseSizeMB(prepareSwap, true)
				if err != nil {
					return fmt.Errorf("invalid --swap-size: %w", err)
				}
				res.SwapSize = norm
			}
			agentPath, err := resolveGuestAgentPath(prepareAgent)
			if err != nil {
				return err
			}
			logger := logging.New(os.Stderr, cfg.Verbose)
			backend := qemu.NewBackend(cfg.ImageCacheDir, cfg.VMStateDir, logger)

			targets, err := resolvePrepareTargets(args, cfg.WorkDir, prepareWorkflows, backend.ImageManager(), os.Stderr)
			if err != nil {
				return err
			}
			if len(args) == 0 {
				fmt.Fprintf(os.Stdout, "==> Discovered %d runner image(s) from workflows: %s\n", len(targets), strings.Join(targets, ", "))
			}

			for i, runnerLabel := range targets {
				if len(targets) > 1 {
					fmt.Fprintf(os.Stdout, "\n==> Preparing image %d/%d: %s\n", i+1, len(targets), runnerLabel)
				}
				if _, err := backend.PrepareImage(cmd.Context(), qemu.PrepareOptions{
					RunnerLabel:    runnerLabel,
					CPUs:           res.CPUs,
					MemoryMB:       res.MemoryMB,
					SwapSize:       res.SwapSize,
					GuestAgentPath: agentPath,
					Force:          prepareForce,
					Output:         os.Stdout,
				}); err != nil {
					return err
				}
			}
			return nil
		},
	}
	imagePrepareCmd.Flags().BoolVar(&prepareForce, "force", false, "Rebuild the prepared image even if it already exists")
	imagePrepareCmd.Flags().StringVarP(&prepareWorkflows, "workflows", "W", "", "Path to workflow file or directory when auto-discovering images (default .github/workflows)")
	imagePrepareCmd.Flags().IntVar(&prepareCPUs, "cpus", 0, "Number of vCPUs allocated during preparation (default: 50% of host CPUs, min 2, max 16)")
	imagePrepareCmd.Flags().StringVar(&prepareMemory, "memory", "", "Memory allocated during preparation (default: 50% of available host RAM, min 2G, max 16G)")
	imagePrepareCmd.Flags().StringVar(&prepareSwap, "swap-size", "", "Swap size allocated during preparation (default: 25% of available host RAM, min 2G, max 4G, or 0 to disable)")
	imagePrepareCmd.Flags().StringVar(&prepareAgent, "guest-agent", "", "Path to compiled actqemu-guest-agent binary")

	imageRemoveCmd := &cobra.Command{
		Use:   "remove <runner>",
		Short: "Remove a pre-baked prepared image (reverts to stock cloud image)",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			logger := logging.New(os.Stderr, cfg.Verbose)
			backend := qemu.NewBackend(cfg.ImageCacheDir, cfg.VMStateDir, logger)
			if err := backend.ImageManager().RemovePrepared(args[0]); err != nil {
				return err
			}
			fmt.Printf("Removed prepared image for %s.\n", args[0])
			return nil
		},
	}

	imageCmd.AddCommand(imageListCmd, imagePrepareCmd, imageRemoveCmd)
	rootCmd.AddCommand(imageCmd)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	return rootCmd.ExecuteContext(ctx)
}

func runWorkflows(ctx context.Context, cfg *config.Config) error {
	logger := logging.New(os.Stderr, cfg.Verbose)

	workflows, err := discovery.Discover(cfg.WorkDir, cfg.WorkflowPath)
	if err != nil {
		return err
	}

	if cfg.ListOnly {
		return printWorkflowList(workflows)
	}

	var customEvent map[string]any
	if cfg.EventPath != "" {
		customEvent, err = config.LoadEventPayload(cfg.EventPath)
		if err != nil {
			return err
		}
	}

	agentPath, err := resolveGuestAgentPath(cfg.GuestAgentPath)
	if err != nil {
		return err
	}
	cfg.GuestAgentPath = agentPath
	logger.Debug("resolved guest agent binary", "path", agentPath)

	backend := qemu.NewBackend(cfg.ImageCacheDir, cfg.VMStateDir, logger)
	if err := backend.Preflight(ctx); err != nil {
		return err
	}

	executor := jobexec.NewExecutor(backend, nil, logger)
	outWriter := &syncWriter{w: os.Stdout}
	gitInfo := environment.DetectGitInfo(cfg.WorkDir)
	ranAny := false

	localCacheStore := cache.NewScopedStore(cfg.CacheDir, cfg.WorkDir)
	var maxCacheBytes int64 = cache.DefaultMaxEntryBytes
	if cfg.CacheMaxSize != "" {
		if _, mb, pErr := config.ParseSizeMB(cfg.CacheMaxSize, true); pErr == nil {
			maxCacheBytes = int64(mb) * 1024 * 1024
		}
	}
	var cacheServerURL, cacheServerToken string
	if cacheSrv, cErr := cache.NewServerWithOptions(localCacheStore, cache.ServerOptions{MaxEntryBytes: maxCacheBytes}); cErr != nil {
		logger.Warn("failed starting local cache HTTP server; JS action caching will be unavailable", "error", cErr)
	} else {
		defer cacheSrv.Close()
		cacheServerURL = cacheSrv.GuestURL()
		cacheServerToken = cacheSrv.Token()
		logger.Debug("local cache HTTP server started", "guest_url", cacheServerURL)
	}

	type workflowSummaryEntry struct {
		workflowName string
		plan         *planner.Plan
		summary      *scheduler.Summary
	}
	var (
		summaries   []workflowSummaryEntry
		firstRunErr error
	)

	for _, wf := range workflows {
		if !matchesEvent(wf, cfg.EventName) && cfg.WorkflowPath == "" {
			continue
		}
		if cfg.JobID != "" {
			if _, ok := wf.Jobs[cfg.JobID]; !ok {
				continue
			}
		}

		plan, err := planner.BuildPlan(wf, cfg.JobID)
		if err != nil {
			return err
		}

		ranAny = true

		if (firstRunErr != nil && cfg.AbortOnFailure) || ctx.Err() != nil {
			summaries = append(summaries, workflowSummaryEntry{
				workflowName: wf.Name,
				plan:         plan,
				summary:      &scheduler.Summary{Results: make(map[string]*jobexec.Result)},
			})
			continue
		}

		eventPayload := events.BuildPayload(cfg.EventName, gitInfo, customEvent)
		baseCtx, _ := environment.Build(environment.BuildOptions{
			HostWorkDir:  cfg.WorkDir,
			WorkflowName: wf.Name,
			EventName:    cfg.EventName,
			EventPayload: eventPayload,
			Secrets:      cfg.Secrets,
			Vars:         cfg.Vars,
		})

		warnUnpreparedImages(os.Stderr, backend.ImageManager(), plan)
		runArtStore := artifacts.NewStore(filepath.Join(cfg.ArtifactDir, fmt.Sprintf("run-%d", time.Now().UnixNano())))

		summary, runErr := scheduler.Run(ctx, plan, func(runCtx context.Context, pj *planner.PlannedJob, needs map[string]*exprctx.NeedContext) (*jobexec.Result, error) {
			return executor.Run(runCtx, jobexec.Options{
				Workflow:         wf,
				Job:              pj.Job,
				InstanceName:     pj.InstanceID,
				Matrix:           pj.Matrix,
				Needs:            needs,
				WorkDir:          cfg.WorkDir,
				EventName:        cfg.EventName,
				EventPayload:     eventPayload,
				Secrets:          cfg.Secrets,
				Vars:             cfg.Vars,
				CPUs:             cfg.CPUs,
				MemoryMB:         cfg.MemoryMB,
				DiskSize:         cfg.DiskSize,
				SwapSize:         cfg.SwapSize,
				RetainVM:         cfg.RetainVMs,
				NoColor:          cfg.NoColor,
				NoMetrics:        cfg.NoMetrics,
				Verbose:          cfg.Verbose,
				GuestAgentPath:   cfg.GuestAgentPath,
				ActionCacheDir:   cfg.ActionCacheDir,
				RuntimeCacheDir:  cfg.RuntimeCacheDir,
				ArtifactStore:    runArtStore,
				CacheStore:       localCacheStore,
				CacheServerURL:   cacheServerURL,
				CacheServerToken: cacheServerToken,
				BootTimeout:      cfg.BootTimeout,
				IncludeGitDir:    cfg.IncludeGitDir,
				Output:           outWriter,
			})
		}, scheduler.Options{
			MaxConcurrent:  cfg.MaxParallel,
			AbortOnFailure: cfg.AbortOnFailure,
			BaseContext:    baseCtx,
		})
		summaries = append(summaries, workflowSummaryEntry{
			workflowName: wf.Name,
			plan:         plan,
			summary:      summary,
		})
		if runErr != nil && firstRunErr == nil {
			firstRunErr = runErr
		}
	}

	// Render all workflow summaries together after every step, job, and workflow has finished.
	for _, entry := range summaries {
		scheduler.FormatSummaryWithOptions(os.Stdout, entry.workflowName, entry.plan, entry.summary, scheduler.SummaryOptions{
			ShowMetrics:    !cfg.NoMetrics,
			MetricsPerStep: cfg.MetricsPerStep,
			Color:          !cfg.NoColor,
		})
	}
	if firstRunErr != nil {
		return firstRunErr
	}

	if !ranAny {
		if cfg.JobID != "" {
			return fmt.Errorf("job %q not found in discovered workflows", cfg.JobID)
		}
		return fmt.Errorf("no matching workflows found for event %q", cfg.EventName)
	}
	return nil
}

func printWorkflowList(workflows []*model.Workflow) error {
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "WORKFLOW\tJOB ID\tRUNNER\tEVENTS\tFILE")
	for _, wf := range workflows {
		eventsStr := strings.Join(wf.On, ",")
		for _, id := range wf.JobOrder {
			j := wf.Jobs[id]
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n",
				wf.Name, j.ID, j.PrimaryRunner(), eventsStr, wf.FilePath)
		}
	}
	return tw.Flush()
}

func warnUnpreparedImages(w io.Writer, imgMgr *qemuimage.Manager, plan *planner.Plan) {
	if imgMgr == nil || plan == nil {
		return
	}
	seen := make(map[string]bool)
	for _, pj := range plan.Jobs {
		label := pj.Job.PrimaryRunner()
		if len(pj.Matrix) > 0 {
			mCtx := exprctx.New()
			mCtx.Matrix = pj.Matrix
			if interp, err := evaluator.Interpolate(label, mCtx); err == nil && interp != "" {
				label = interp
			}
		}
		prepared, spec, err := imgMgr.IsPrepared(label)
		if err != nil || prepared {
			continue
		}
		if seen[spec.Name] {
			continue
		}
		seen[spec.Name] = true
		fmt.Fprintf(w, "[WARNING] Runner %q (%s) is using a stock cloud image (no prepared image found).\n", label, spec.Name)
		fmt.Fprintf(w, "          Stock images boot slower and do not include Docker, Node.js, make, or build-essential.\n")
		fmt.Fprintf(w, "          Prepare it once with:\n")
		fmt.Fprintf(w, "            actqemu image prepare %s\n\n", spec.Name)
	}
}

func matchesEvent(wf *model.Workflow, event string) bool {
	if event == "" || len(wf.On) == 0 {
		return true
	}
	for _, ev := range wf.On {
		if ev == event {
			return true
		}
	}
	return false
}

func resolveGuestAgentPath(explicit string) (string, error) {
	if explicit != "" {
		abs, err := filepath.Abs(explicit)
		if err != nil {
			return "", err
		}
		if _, err := os.Stat(abs); err != nil {
			return "", fmt.Errorf("guest agent binary not found at %q: %w", abs, err)
		}
		return abs, nil
	}

	if envPath := os.Getenv("ACTQEMU_GUEST_AGENT"); envPath != "" {
		if _, err := os.Stat(envPath); err == nil {
			return filepath.Abs(envPath)
		}
	}

	candidates := []string{}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), "actqemu-guest-agent"))
	}
	candidates = append(candidates,
		filepath.Join("bin", "actqemu-guest-agent"),
		"actqemu-guest-agent",
	)

	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return filepath.Abs(c)
		}
	}

	if found, err := exec.LookPath("actqemu-guest-agent"); err == nil {
		return found, nil
	}

	return "", fmt.Errorf("actqemu-guest-agent binary not found; build it with 'make build-agent' or pass --guest-agent")
}
