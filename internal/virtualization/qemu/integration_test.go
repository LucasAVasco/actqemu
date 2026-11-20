//go:build integration

package qemu_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LucasAVAsco/actqemu/internal/config"
	"github.com/LucasAVAsco/actqemu/internal/logging"
	jobexec "github.com/LucasAVAsco/actqemu/internal/runner/job"
	stepexec "github.com/LucasAVAsco/actqemu/internal/runner/step"
	"github.com/LucasAVAsco/actqemu/internal/virtualization/qemu"
	"github.com/LucasAVAsco/actqemu/internal/workflow/parser"
)

func TestMilestone1EndToEndKVM(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	cfg, err := config.Default()
	if err != nil {
		t.Fatalf("config.Default: %v", err)
	}

	// Locate repository root and compiled guest agent binary.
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
	executor := jobexec.NewExecutor(backend, nil, logger)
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

	// Verify VM overlay directory was cleaned up after completion.
	vmDir := filepath.Join(stateDir, res.VMInfo.ID)
	if _, err := os.Stat(vmDir); !os.IsNotExist(err) {
		t.Errorf("expected VM directory %q to be removed after cleanup", vmDir)
	}
}
