//go:build integration

package qemu_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LucasAVAsco/actqemu/internal/artifacts"
	"github.com/LucasAVAsco/actqemu/internal/cache"
	"github.com/LucasAVAsco/actqemu/internal/config"
	exprctx "github.com/LucasAVAsco/actqemu/internal/expression/context"
	"github.com/LucasAVAsco/actqemu/internal/logging"
	jobexec "github.com/LucasAVAsco/actqemu/internal/runner/job"
	stepexec "github.com/LucasAVAsco/actqemu/internal/runner/step"
	"github.com/LucasAVAsco/actqemu/internal/virtualization/qemu"
	"github.com/LucasAVAsco/actqemu/internal/workflow/parser"
	"github.com/LucasAVAsco/actqemu/internal/workflow/planner"
	"github.com/LucasAVAsco/actqemu/internal/workflow/scheduler"
)

func setupIntegrationBackend(t *testing.T, ctx context.Context) (string, string, string, *qemu.Backend) {
	t.Helper()
	cfg, err := config.Default()
	if err != nil {
		t.Fatalf("config.Default: %v", err)
	}
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("resolving repo root: %v", err)
	}
	agentBin := filepath.Join(repoRoot, "bin", "actqemu-guest-agent")
	if _, err := os.Stat(agentBin); err != nil {
		t.Fatalf("guest agent binary missing at %q (run 'make build-agent' first): %v", agentBin, err)
	}
	logger := logging.New(os.Stderr, true)
	stateDir := t.TempDir()
	backend := qemu.NewBackend(cfg.ImageCacheDir, stateDir, logger)
	if err := backend.Preflight(ctx); err != nil {
		t.Skipf("skipping KVM integration test: %v", err)
	}
	return repoRoot, agentBin, stateDir, backend
}

func TestMilestone1EndToEndKVM(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	repoRoot, agentBin, stateDir, backend := setupIntegrationBackend(t, ctx)

	wfPath := filepath.Join(repoRoot, "testdata", "workflows", "milestone1.yml")
	wf, err := parser.ParseFile(wfPath)
	if err != nil {
		t.Fatalf("parsing milestone1 workflow: %v", err)
	}

	wsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(wsDir, "hello.txt"), []byte("workspace-file\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var output bytes.Buffer
	executor := jobexec.NewExecutor(backend, nil, logging.New(os.Stderr, true))
	res, err := executor.Run(ctx, jobexec.Options{
		Workflow:       wf,
		Job:            wf.Jobs["test"],
		WorkDir:        wsDir,
		CPUs:           2,
		MemoryMB:       2048,
		RetainVM:       false,
		GuestAgentPath: agentBin,
		BootTimeout:    3 * time.Minute,
		Output:         &output,
	})
	t.Logf("Job output:\n%s", output.String())
	if err != nil {
		t.Fatalf("job execution failed: %v", err)
	}
	if res.Status != stepexec.StatusSuccess {
		t.Fatalf("job status = %s, want success", res.Status)
	}

	outStr := output.String()
	for _, expected := range []string{
		"Hello from QEMU!",
		"Linux",
		"Ubuntu 24.04",
		"persistent",
	} {
		if !strings.Contains(outStr, expected) {
			t.Errorf("expected output to contain %q", expected)
		}
	}

	vmDir := filepath.Join(stateDir, res.VMInfo.ID)
	if _, err := os.Stat(vmDir); !os.IsNotExist(err) {
		t.Errorf("expected VM directory %q to be removed after cleanup", vmDir)
	}
}

func TestMilestone2EndToEndKVM(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	repoRoot, agentBin, _, backend := setupIntegrationBackend(t, ctx)

	wfPath := filepath.Join(repoRoot, "testdata", "workflows", "milestone2.yml")
	wf, err := parser.ParseFile(wfPath)
	if err != nil {
		t.Fatalf("parsing milestone2 workflow: %v", err)
	}

	wsDir := t.TempDir()
	var output bytes.Buffer
	executor := jobexec.NewExecutor(backend, nil, logging.New(os.Stderr, true))
	res, err := executor.Run(ctx, jobexec.Options{
		Workflow:       wf,
		Job:            wf.Jobs["compat"],
		WorkDir:        wsDir,
		EventName:      "push",
		Secrets:        map[string]string{"MY_SECRET": "ultra-secret-token-42"},
		Vars:           map[string]string{"DEPLOY_TARGET": "production"},
		CPUs:           2,
		MemoryMB:       2048,
		RetainVM:       false,
		GuestAgentPath: agentBin,
		BootTimeout:    3 * time.Minute,
		Output:         &output,
	})
	t.Logf("Job output:\n%s", output.String())
	if err != nil {
		t.Fatalf("job execution failed: %v", err)
	}
	if res.Status != stepexec.StatusSuccess {
		t.Fatalf("job status = %s, want success", res.Status)
	}
	if res.Outputs["build_version"] != "2.4.0" {
		t.Errorf("job output build_version = %q, want 2.4.0", res.Outputs["build_version"])
	}

	outStr := output.String()
	for _, expected := range []string{
		"Event=push OS=Linux Var=production",
		"Secret=***",
		"Dynamic=***",
		"[notice] Producer step running",
		"CURRENT_CHECK=unset",
		"Propagated=propagated_value",
		"ExprEnv=propagated_value",
		"OutputVersion=2.4.0",
		"custom-tool-ok",
		"SOFT_FAIL_VERIFIED",
	} {
		if !strings.Contains(outStr, expected) {
			t.Errorf("expected output to contain %q", expected)
		}
	}
	for _, forbidden := range []string{
		"ultra-secret-token-42",
		"ephemeral-secret-99",
		"MUST_NOT_APPEAR",
	} {
		if strings.Contains(outStr, forbidden) {
			t.Errorf("output must NOT contain %q", forbidden)
		}
	}
}

func TestMilestone3EndToEndKVM(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	cfg, err := config.Default()
	if err != nil {
		t.Fatalf("config.Default: %v", err)
	}
	repoRoot, agentBin, _, backend := setupIntegrationBackend(t, ctx)

	wfPath := filepath.Join(repoRoot, "testdata", "workflows", "milestone3.yml")
	wf, err := parser.ParseFile(wfPath)
	if err != nil {
		t.Fatalf("parsing milestone3 workflow: %v", err)
	}

	var output bytes.Buffer
	executor := jobexec.NewExecutor(backend, nil, logging.New(os.Stderr, true))
	res, err := executor.Run(ctx, jobexec.Options{
		Workflow:        wf,
		Job:             wf.Jobs["js_test"],
		WorkDir:         repoRoot,
		EventName:       "push",
		CPUs:            2,
		MemoryMB:        2048,
		RetainVM:        false,
		GuestAgentPath:  agentBin,
		ActionCacheDir:  cfg.ActionCacheDir,
		RuntimeCacheDir: cfg.RuntimeCacheDir,
		BootTimeout:     3 * time.Minute,
		Output:          &output,
	})
	t.Logf("Job output:\n%s", output.String())
	if err != nil {
		t.Fatalf("job execution failed: %v", err)
	}
	if res.Status != stepexec.StatusSuccess {
		t.Fatalf("job status = %s, want success", res.Status)
	}
	if res.Outputs["final_greeting"] != "Hello, QEMU!" {
		t.Errorf("job output final_greeting = %q, want 'Hello, QEMU!'", res.Outputs["final_greeting"])
	}

	outStr := output.String()
	for _, expected := range []string{
		"PRE_HOOK_RUNNING",
		"MAIN_HOOK_RUNNING pre_token=ready-from-pre",
		"[notice] Greeting generated: Hello, QEMU!",
		"Leaked ***",
		"SHELL_STEP_RUNNING",
		"Greeting=Hello, QEMU!",
		"EnvFromJS=set-by-js",
		"POST_HOOK_RUNNING cleanup_flag=verified-cleanup",
	} {
		if !strings.Contains(outStr, expected) {
			t.Errorf("expected output to contain %q", expected)
		}
	}
	if strings.Contains(outStr, "js-action-secret-77") {
		t.Errorf("secret js-action-secret-77 leaked in output")
	}

	// Verify lifecycle ordering: PRE -> MAIN -> SHELL -> POST
	preIdx := strings.Index(outStr, "PRE_HOOK_RUNNING")
	mainIdx := strings.Index(outStr, "MAIN_HOOK_RUNNING")
	shellIdx := strings.Index(outStr, "SHELL_STEP_RUNNING")
	postIdx := strings.Index(outStr, "POST_HOOK_RUNNING")
	if !(preIdx < mainIdx && mainIdx < shellIdx && shellIdx < postIdx) {
		t.Errorf("invalid lifecycle order: pre=%d main=%d shell=%d post=%d", preIdx, mainIdx, shellIdx, postIdx)
	}
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

func TestMilestone4EndToEndKVM(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	cfg, err := config.Default()
	if err != nil {
		t.Fatalf("config.Default: %v", err)
	}
	repoRoot, agentBin, _, backend := setupIntegrationBackend(t, ctx)

	wfPath := filepath.Join(repoRoot, "testdata", "workflows", "milestone4.yml")
	wf, err := parser.ParseFile(wfPath)
	if err != nil {
		t.Fatalf("parsing milestone4 workflow: %v", err)
	}

	plan, err := planner.BuildPlan(wf, "")
	if err != nil {
		t.Fatalf("BuildPlan: %v", err)
	}

	var output syncBuffer
	executor := jobexec.NewExecutor(backend, nil, logging.New(os.Stderr, true))

	summary, err := scheduler.Run(ctx, plan, func(runCtx context.Context, pj *planner.PlannedJob, needs map[string]*exprctx.NeedContext) (*jobexec.Result, error) {
		return executor.Run(runCtx, jobexec.Options{
			Workflow:        wf,
			Job:             pj.Job,
			InstanceName:    pj.InstanceID,
			Matrix:          pj.Matrix,
			Needs:           needs,
			WorkDir:         repoRoot,
			EventName:       "push",
			CPUs:            2,
			MemoryMB:        1536,
			RetainVM:        false,
			GuestAgentPath:  agentBin,
			ActionCacheDir:  cfg.ActionCacheDir,
			RuntimeCacheDir: cfg.RuntimeCacheDir,
			BootTimeout:     3 * time.Minute,
			Output:          &output,
		})
	}, scheduler.Options{
		MaxConcurrent: 2,
		BaseContext:   exprctx.New(),
	})

	outStr := output.String()
	t.Logf("Workflow output:\n%s", outStr)
	if err != nil {
		t.Fatalf("scheduler.Run failed: %v", err)
	}
	if summary.Results["skipped_job"].Status != stepexec.StatusSkipped {
		t.Errorf("skipped_job status = %s, want skipped", summary.Results["skipped_job"].Status)
	}

	for _, expected := range []string{
		"COMPOSITE_TAG=build-alpha",
		"COMPOSITE_TAG=build-beta",
		"INNER_ENV=build-alpha",
		"INNER_ENV=build-beta",
		"MATRIX_DONE variant=alpha env=build-alpha out=build-alpha",
		"MATRIX_DONE variant=beta env=build-beta out=build-beta",
		"VERIFY_OK needs_result=success tag=build-",
	} {
		if !strings.Contains(outStr, expected) {
			t.Errorf("expected output to contain %q", expected)
		}
	}
	if strings.Contains(outStr, "MUST_NOT_RUN") {
		t.Errorf("skipped_job output appeared")
	}
}

func TestMilestone5EndToEndKVM(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	cfg, err := config.Default()
	if err != nil {
		t.Fatalf("config.Default: %v", err)
	}
	repoRoot, agentBin, _, backend := setupIntegrationBackend(t, ctx)

	wfPath := filepath.Join(repoRoot, "testdata", "workflows", "milestone5.yml")
	wf, err := parser.ParseFile(wfPath)
	if err != nil {
		t.Fatalf("parsing milestone5 workflow: %v", err)
	}

	plan, err := planner.BuildPlan(wf, "")
	if err != nil {
		t.Fatalf("BuildPlan: %v", err)
	}

	artStore := artifacts.NewStore(t.TempDir())
	cacheStore := cache.NewStore(t.TempDir())
	wsDir := t.TempDir()

	var output syncBuffer
	executor := jobexec.NewExecutor(backend, nil, logging.New(os.Stderr, true))

	_, err = scheduler.Run(ctx, plan, func(runCtx context.Context, pj *planner.PlannedJob, needs map[string]*exprctx.NeedContext) (*jobexec.Result, error) {
		return executor.Run(runCtx, jobexec.Options{
			Workflow:        wf,
			Job:             pj.Job,
			InstanceName:    pj.InstanceID,
			Matrix:          pj.Matrix,
			Needs:           needs,
			WorkDir:         wsDir,
			EventName:       "push",
			CPUs:            2,
			MemoryMB:        1536,
			RetainVM:        false,
			GuestAgentPath:  agentBin,
			ActionCacheDir:  cfg.ActionCacheDir,
			RuntimeCacheDir: cfg.RuntimeCacheDir,
			ArtifactStore:   artStore,
			CacheStore:      cacheStore,
			BootTimeout:     3 * time.Minute,
			Output:          &output,
		})
	}, scheduler.Options{
		MaxConcurrent: 2,
		BaseContext:   exprctx.New(),
	})

	outStr := output.String()
	t.Logf("Workflow output:\n%s", outStr)
	if err != nil {
		t.Fatalf("scheduler.Run failed: %v", err)
	}

	for _, expected := range []string{
		"PRODUCE_CACHE_HIT=false",
		"CONSUME_CACHE_HIT=true",
		"CACHED_CONTENT=cached-payload-ok",
		"ART1=artifact-one",
		"ART2=artifact-two",
	} {
		if !strings.Contains(outStr, expected) {
			t.Errorf("expected output to contain %q", expected)
		}
	}
}
