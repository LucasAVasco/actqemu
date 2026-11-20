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
	uploadedPaths []string
	executed      []guestclient.ExecOptions
	failOnStep    int
}

func (c *mockGuestClient) WaitReady(_ context.Context) (*guestv1.SystemInfoResponse, error) {
	return &guestv1.SystemInfoResponse{Os: "linux", Arch: "amd64", AgentVersion: "test"}, nil
}
func (c *mockGuestClient) GetSystemInfo(ctx context.Context) (*guestv1.SystemInfoResponse, error) {
	return c.WaitReady(ctx)
}
func (c *mockGuestClient) Upload(_ context.Context, producer func(send func(*guestv1.FileChunk) error) error) (*guestv1.UploadResponse, error) {
	err := producer(func(chunk *guestv1.FileChunk) error {
		c.uploadedPaths = append(c.uploadedPaths, chunk.GetPath())
		return nil
	})
	return &guestv1.UploadResponse{FilesWritten: int64(len(c.uploadedPaths))}, err
}
func (c *mockGuestClient) Download(_ context.Context, _ string, _ func(*guestv1.FileChunk) error) error {
	return nil
}
func (c *mockGuestClient) Terminate(_ context.Context, _ string, _ bool) (*guestv1.TerminateResponse, error) {
	return &guestv1.TerminateResponse{Terminated: true}, nil
}
func (c *mockGuestClient) Close() error { return nil }
func (c *mockGuestClient) Execute(_ context.Context, opts guestclient.ExecOptions) (*guestclient.ExecResult, error) {
	c.executed = append(c.executed, opts)
	stepNum := len(c.executed)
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
	client := &mockGuestClient{}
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
	if !strings.Contains(out.String(), "output-step") {
		t.Errorf("expected streamed output in buffer, got %q", out.String())
	}
}

func TestJobExecutorStopsOnFailureAndCleansUp(t *testing.T) {
	wsDir := t.TempDir()
	backend := &mockBackend{}
	client := &mockGuestClient{failOnStep: 1}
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
				{Name: "Should not run", Run: "echo skipped"},
			},
		},
		WorkDir: wsDir,
	})
	if err == nil {
		t.Fatal("expected error from failing step")
	}
	if res.Status != stepexec.StatusFailure {
		t.Errorf("status = %s, want failure", res.Status)
	}
	if len(client.executed) != 1 {
		t.Errorf("executed %d steps, want 1", len(client.executed))
	}
	if !backend.vm.stopped || !backend.vm.cleaned {
		t.Errorf("expected VM stopped and cleaned even after failure")
	}
}
