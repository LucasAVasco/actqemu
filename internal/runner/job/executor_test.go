package job_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	guestclient "github.com/LucasAVAsco/actqemu/internal/guest/client"
	jobexec "github.com/LucasAVAsco/actqemu/internal/runner/job"
	stepexec "github.com/LucasAVAsco/actqemu/internal/runner/step"
	"github.com/LucasAVAsco/actqemu/internal/virtualization"
	"github.com/LucasAVAsco/actqemu/internal/workflow/model"
	guestv1 "github.com/LucasAVAsco/actqemu/proto/guest/v1"
)

type mockVM struct {
	info    virtualization.VMInfo
	started bool
	stopped bool
	cleaned bool
}

func (m *mockVM) ID() string                    { return m.info.ID }
func (m *mockVM) Start(_ context.Context) error { m.started = true; return nil }
func (m *mockVM) Stop(_ context.Context) error  { m.stopped = true; return nil }
func (m *mockVM) Cleanup() error                { m.cleaned = true; return nil }
func (m *mockVM) Info() virtualization.VMInfo   { return m.info }

type mockBackend struct {
	vm *mockVM
}

func (b *mockBackend) Preflight(_ context.Context) error { return nil }
func (b *mockBackend) CreateVM(_ context.Context, cfg virtualization.VMConfig) (virtualization.VM, error) {
	b.vm = &mockVM{
		info: virtualization.VMInfo{
			ID:        "vm-mock-1",
			Image:     cfg.RunnerLabel,
			VsockCID:  100,
			VsockPort: 50051,
			Retained:  cfg.Retain,
		},
	}
	return b.vm, nil
}
func (b *mockBackend) ListVMs(_ context.Context) ([]virtualization.VMInfo, error) { return nil, nil }
func (b *mockBackend) PruneVMs(_ context.Context) (int, error)                    { return 0, nil }

type mockGuestClient struct {
	files      map[string][]byte
	executed   []guestclient.ExecOptions
	onExecute  func(stepNum int, opts guestclient.ExecOptions, files map[string][]byte) *guestclient.ExecResult
	failOnStep int
}

func newMockGuestClient() *mockGuestClient {
	return &mockGuestClient{
		files: make(map[string][]byte),
	}
}

func (c *mockGuestClient) WaitReady(_ context.Context) (*guestv1.SystemInfoResponse, error) {
	return &guestv1.SystemInfoResponse{Os: "linux", Arch: "amd64", AgentVersion: "test"}, nil
}
func (c *mockGuestClient) GetSystemInfo(ctx context.Context) (*guestv1.SystemInfoResponse, error) {
	return c.WaitReady(ctx)
}
func (c *mockGuestClient) GetResourceUsage(context.Context) (*guestv1.ResourceUsageResponse, error) {
	return nil, nil
}
func (c *mockGuestClient) Upload(_ context.Context, producer func(send func(*guestv1.FileChunk) error) error) (*guestv1.UploadResponse, error) {
	var count int64
	err := producer(func(chunk *guestv1.FileChunk) error {
		if !chunk.GetIsDir() {
			c.files[chunk.GetPath()] = append([]byte(nil), chunk.GetData()...)
			count++
		}
		return nil
	})
	return &guestv1.UploadResponse{FilesWritten: count}, err
}
func (c *mockGuestClient) Download(_ context.Context, path string, consumer func(*guestv1.FileChunk) error) error {
	data, ok := c.files[path]
	if !ok {
		return nil
	}
	return consumer(&guestv1.FileChunk{Path: path, Data: data, Eof: true})
}
func (c *mockGuestClient) Terminate(_ context.Context, _ string, _ bool) (*guestv1.TerminateResponse, error) {
	return &guestv1.TerminateResponse{Terminated: true}, nil
}
func (c *mockGuestClient) Close() error { return nil }
func (c *mockGuestClient) Execute(_ context.Context, opts guestclient.ExecOptions) (*guestclient.ExecResult, error) {
	c.executed = append(c.executed, opts)
	stepNum := len(c.executed)
	if c.onExecute != nil {
		return c.onExecute(stepNum, opts, c.files), nil
	}
	if opts.Stdout != nil {
		_, _ = opts.Stdout.Write([]byte("output-step\n"))
	}
	if c.failOnStep == stepNum {
		return &guestclient.ExecResult{PID: 100, ExitCode: 1}, nil
	}
	return &guestclient.ExecResult{PID: 100, ExitCode: 0}, nil
}

func TestJobExecutorSuccessAndCleanup(t *testing.T) {
	wsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(wsDir, "README.md"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}

	backend := &mockBackend{}
	client := newMockGuestClient()
	exec := jobexec.NewExecutor(backend, func(_ virtualization.VMInfo) (guestclient.Client, error) {
		return client, nil
	}, nil)

	var out bytes.Buffer
	res, err := exec.Run(context.Background(), jobexec.Options{
		Workflow: &model.Workflow{Name: "CI"},
		Job: &model.Job{
			ID:     "test",
			RunsOn: []string{"ubuntu-24.04"},
			Steps: []*model.Step{
				{Name: "Step 1", Run: "echo one"},
				{Name: "Step 2", Run: "echo two"},
			},
		},
		WorkDir: wsDir,
		Output:  &out,
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if res.Status != stepexec.StatusSuccess {
		t.Errorf("status = %s, want success", res.Status)
	}
	if len(client.executed) != 2 {
		t.Errorf("executed %d steps, want 2", len(client.executed))
	}
	if !backend.vm.started || !backend.vm.stopped || !backend.vm.cleaned {
		t.Errorf("expected VM started/stopped/cleaned, got %+v", backend.vm)
	}
	if !strings.Contains(out.String(), "[test] output-step") || !strings.Contains(out.String(), "[test] --- Step 1/2: Step 1 ---") {
		t.Errorf("expected job-prefixed streamed output in buffer, got %q", out.String())
	}
}

func TestJobExecutorConditionalsEnvOutputsAndMasking(t *testing.T) {
	wsDir := t.TempDir()
	backend := &mockBackend{}
	client := newMockGuestClient()

	client.onExecute = func(stepNum int, opts guestclient.ExecOptions, files map[string][]byte) *guestclient.ExecResult {
		switch stepNum {
		case 1:
			// Step 1 writes GITHUB_ENV and GITHUB_OUTPUT and echoes a secret
			files[opts.Env["GITHUB_ENV"]] = []byte("PROPAGATED=from-step-1\n")
			files[opts.Env["GITHUB_OUTPUT"]] = []byte("ver=9.9.9\n")
			_, _ = opts.Stdout.Write([]byte("secret value is top-secret-val\n"))
			return &guestclient.ExecResult{PID: 1, ExitCode: 0}
		case 2:
			// Step 2 has continue-on-error: true and fails
			return &guestclient.ExecResult{PID: 2, ExitCode: 1}
		case 3:
			// Step 3 checks propagated env and step 1 output (interpolated into script)
			script := string(files[opts.Args[len(opts.Args)-1]])
			_, _ = opts.Stdout.Write([]byte("script=" + script + " env=" + opts.Env["PROPAGATED"] + "\n"))
			return &guestclient.ExecResult{PID: 3, ExitCode: 0}
		}
		return &guestclient.ExecResult{PID: 99, ExitCode: 0}
	}

	exec := jobexec.NewExecutor(backend, func(_ virtualization.VMInfo) (guestclient.Client, error) {
		return client, nil
	}, nil)

	var out bytes.Buffer
	res, err := exec.Run(context.Background(), jobexec.Options{
		Workflow: &model.Workflow{Name: "Compat"},
		Job: &model.Job{
			ID:      "compat",
			RunsOn:  []string{"ubuntu-24.04"},
			Outputs: map[string]string{"released": "${{ steps.s1.outputs.ver }}"},
			Steps: []*model.Step{
				{ID: "s1", Name: "Produce env & output", Run: "echo step1"},
				{ID: "s2", Name: "Soft fail", Run: "exit 1", ContinueOnError: true},
				{ID: "s3", Name: "Skipped step", If: "false", Run: "echo never"},
				{ID: "s4", Name: "Consume", If: "steps.s2.outcome == 'failure' && steps.s2.conclusion == 'success'", Run: "echo ${{ steps.s1.outputs.ver }}"},
			},
		},
		WorkDir: wsDir,
		Secrets: map[string]string{"TOKEN": "top-secret-val"},
		Output:  &out,
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if res.Status != stepexec.StatusSuccess {
		t.Errorf("status = %s, want success", res.Status)
	}
	if res.Outputs["released"] != "9.9.9" {
		t.Errorf("job output released = %q, want 9.9.9", res.Outputs["released"])
	}
	if len(client.executed) != 3 {
		t.Fatalf("executed %d steps, want 3 (step 3 should be skipped)", len(client.executed))
	}
	outStr := out.String()
	if strings.Contains(outStr, "top-secret-val") {
		t.Errorf("secret leaked in output:\n%s", outStr)
	}
	if !strings.Contains(outStr, "secret value is ***") {
		t.Errorf("expected masked secret in output:\n%s", outStr)
	}
	if !strings.Contains(outStr, "script=echo 9.9.9 env=from-step-1") {
		t.Errorf("expected interpolated output and propagated env in output:\n%s", outStr)
	}
}

func TestJobExecutorFailureRunsAlwaysAndFailureSteps(t *testing.T) {
	wsDir := t.TempDir()
	backend := &mockBackend{}
	client := newMockGuestClient()
	client.failOnStep = 1

	exec := jobexec.NewExecutor(backend, func(_ virtualization.VMInfo) (guestclient.Client, error) {
		return client, nil
	}, nil)

	res, err := exec.Run(context.Background(), jobexec.Options{
		Workflow: &model.Workflow{Name: "CI"},
		Job: &model.Job{
			ID:     "test",
			RunsOn: []string{"ubuntu-24.04"},
			Steps: []*model.Step{
				{Name: "Failing step", Run: "exit 1"},
				{Name: "Default skipped", Run: "echo skipped"},
				{Name: "On failure", If: "failure()", Run: "echo cleanup"},
				{Name: "Always", If: "always()", Run: "echo always"},
			},
		},
		WorkDir: wsDir,
	})
	if err == nil {
		t.Fatal("expected error from failing job")
	}
	if res.Status != stepexec.StatusFailure {
		t.Errorf("status = %s, want failure", res.Status)
	}
	// Steps 1, 3, and 4 should run; step 2 should be skipped.
	if len(client.executed) != 3 {
		t.Errorf("executed %d steps, want 3", len(client.executed))
	}
	if !backend.vm.stopped || !backend.vm.cleaned {
		t.Errorf("expected VM stopped and cleaned even after failure")
	}
}

type fakeRuntimeProvisioner struct{}

func (fakeRuntimeProvisioner) EnsureInGuest(_ context.Context, _ guestclient.Client, _ int) (string, error) {
	return "/usr/bin/node", nil
}

func TestJobExecutorJSActionLifecycleLIFO(t *testing.T) {
	wsDir := t.TempDir()
	for _, name := range []string{"act-a", "act-b"} {
		dir := filepath.Join(wsDir, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		yml := "runs:\n  using: node20\n  pre: pre.js\n  main: main.js\n  post: post.js\n"
		if err := os.WriteFile(filepath.Join(dir, "action.yml"), []byte(yml), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, f := range []string{"pre.js", "main.js", "post.js"} {
			if err := os.WriteFile(filepath.Join(dir, f), []byte("// "+f), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}

	backend := &mockBackend{}
	client := newMockGuestClient()
	var order []string

	client.onExecute = func(_ int, opts guestclient.ExecOptions, files map[string][]byte) *guestclient.ExecResult {
		order = append(order, opts.ExecutionID)
		if strings.Contains(opts.ExecutionID, "-pre-") {
			files[opts.Env["GITHUB_STATE"]] = []byte("FROM_PRE=yes\n")
		}
		if strings.Contains(opts.ExecutionID, "-post-") && opts.Env["STATE_FROM_PRE"] != "yes" {
			t.Errorf("expected STATE_FROM_PRE=yes in post %s, got %q", opts.ExecutionID, opts.Env["STATE_FROM_PRE"])
		}
		return &guestclient.ExecResult{PID: 1, ExitCode: 0}
	}

	exec := jobexec.NewExecutor(backend, func(_ virtualization.VMInfo) (guestclient.Client, error) {
		return client, nil
	}, nil)

	res, err := exec.Run(context.Background(), jobexec.Options{
		Workflow: &model.Workflow{Name: "JS Lifecycle"},
		Job: &model.Job{
			ID:     "js",
			RunsOn: []string{"ubuntu-24.04"},
			Steps: []*model.Step{
				{ID: "a", Uses: "./act-a"},
				{ID: "b", Uses: "./act-b"},
			},
		},
		WorkDir:     wsDir,
		NodeRuntime: fakeRuntimeProvisioner{},
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if res.Status != stepexec.StatusSuccess {
		t.Fatalf("status = %s, want success", res.Status)
	}

	wantOrder := []string{
		"vm-mock-1-pre-1",
		"vm-mock-1-pre-2",
		"vm-mock-1-step-1",
		"vm-mock-1-step-2",
		"vm-mock-1-post-2", // LIFO!
		"vm-mock-1-post-1",
	}
	if len(order) != len(wantOrder) {
		t.Fatalf("order = %v, want %v", order, wantOrder)
	}
	for i := range wantOrder {
		if order[i] != wantOrder[i] {
			t.Errorf("order[%d] = %q, want %q (full: %v)", i, order[i], wantOrder[i], order)
		}
	}
}

func TestJobExecutorCheckoutAndLegacySaveState(t *testing.T) {
	wsDir := t.TempDir()
	actDir := filepath.Join(wsDir, "legacy-act")
	if err := os.MkdirAll(actDir, 0o755); err != nil {
		t.Fatal(err)
	}
	yml := "runs:\n  using: node20\n  main: main.js\n  post: post.js\n"
	if err := os.WriteFile(filepath.Join(actDir, "action.yml"), []byte(yml), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"main.js", "post.js"} {
		if err := os.WriteFile(filepath.Join(actDir, f), []byte("// "+f), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	backend := &mockBackend{}
	client := newMockGuestClient()
	var postSawState bool

	client.onExecute = func(_ int, opts guestclient.ExecOptions, _ map[string][]byte) *guestclient.ExecResult {
		if strings.Contains(opts.ExecutionID, "-step-") {
			_, _ = opts.Stdout.Write([]byte("::save-state name=isPost::true\n"))
		}
		if strings.Contains(opts.ExecutionID, "-post-") && opts.Env["STATE_isPost"] == "true" {
			postSawState = true
		}
		return &guestclient.ExecResult{PID: 1, ExitCode: 0}
	}

	exec := jobexec.NewExecutor(backend, func(_ virtualization.VMInfo) (guestclient.Client, error) {
		return client, nil
	}, nil)

	res, err := exec.Run(context.Background(), jobexec.Options{
		Workflow: &model.Workflow{Name: "Legacy & Checkout"},
		Job: &model.Job{
			ID:     "test",
			RunsOn: []string{"ubuntu-24.04"},
			Steps: []*model.Step{
				{Uses: "actions/checkout@v3"},
				{ID: "leg", Uses: "./legacy-act"},
			},
		},
		WorkDir:     wsDir,
		NodeRuntime: fakeRuntimeProvisioner{},
	})
	if err != nil || res.Status != stepexec.StatusSuccess {
		t.Fatalf("Run failed: res=%+v err=%v", res, err)
	}
	if !postSawState {
		t.Error("expected post hook to receive STATE_isPost=true from ::save-state command")
	}
}

func TestJobExecutorActqemuEnvIdentification(t *testing.T) {
	wsDir := t.TempDir()
	actDir := filepath.Join(wsDir, "js-env-check")
	if err := os.MkdirAll(actDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(actDir, "action.yml"), []byte("runs:\n  using: node20\n  main: index.js\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(actDir, "index.js"), []byte("// js"), 0o644); err != nil {
		t.Fatal(err)
	}

	backend := &mockBackend{}
	client := newMockGuestClient()
	var seenExecs []guestclient.ExecOptions
	client.onExecute = func(_ int, opts guestclient.ExecOptions, _ map[string][]byte) *guestclient.ExecResult {
		seenExecs = append(seenExecs, opts)
		return &guestclient.ExecResult{PID: 1, ExitCode: 0}
	}

	exec := jobexec.NewExecutor(backend, func(_ virtualization.VMInfo) (guestclient.Client, error) {
		return client, nil
	}, nil)

	res, err := exec.Run(context.Background(), jobexec.Options{
		Workflow: &model.Workflow{
			Name: "EnvID",
			Env:  map[string]string{"USER_WF": "1", "ACTQEMU": "override-attempt"},
		},
		Job: &model.Job{
			ID:     "actqemu-only",
			RunsOn: []string{"ubuntu-24.04"},
			Env:    map[string]string{"USER_JOB": "2"},
			Steps: []*model.Step{
				{
					Name: "GitHub-only step",
					If:   "${{ vars.ACTQEMU != 'true' && env.ACTQEMU != 'true' }}",
					Run:  "echo github",
				},
				{
					Name: "actqemu-only shell step",
					If:   "${{ vars.ACTQEMU == 'true' && env.ACTQEMU == 'true' }}",
					Env:  map[string]string{"USER_STEP": "3"},
					Run:  "echo ${{ vars.ACTQEMU }}-${{ env.ACTQEMU }}",
				},
				{
					Name: "actqemu JS action",
					If:   "${{ vars.ACTQEMU == 'true' && env.ACTQEMU == 'true' }}",
					Uses: "./js-env-check",
				},
			},
		},
		WorkDir:     wsDir,
		NodeRuntime: fakeRuntimeProvisioner{},
	})
	if err != nil || res.Status != stepexec.StatusSuccess {
		t.Fatalf("Run failed: res=%+v err=%v", res, err)
	}
	if len(seenExecs) != 2 {
		t.Fatalf("expected 2 executed steps (github-only skipped), got %d", len(seenExecs))
	}
	for idx, ex := range seenExecs {
		if ex.Env["ACTQEMU"] != "true" {
			t.Errorf("exec[%d] Env[ACTQEMU] = %q, want true", idx, ex.Env["ACTQEMU"])
		}
	}
}
