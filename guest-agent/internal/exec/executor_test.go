package exec

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	guestv1 "github.com/LucasAVAsco/actqemu/proto/guest/v1"
)

func TestExecuteStreamsOutputAndExitCode(t *testing.T) {
	ex := NewExecutor()
	var stdout, stderr bytes.Buffer
	var exitCode int32 = -99
	var pid int32

	err := ex.Execute(context.Background(), &guestv1.ExecuteRequest{
		ExecutionId: "test-1",
		Executable:  "sh",
		Args:        []string{"-c", "echo hello-out; echo hello-err >&2; echo VAR=$MY_VAR"},
		Env:         map[string]string{"MY_VAR": "42"},
	}, func(resp *guestv1.ExecuteResponse) error {
		switch ev := resp.GetEvent().(type) {
		case *guestv1.ExecuteResponse_Started:
			pid = ev.Started.GetPid()
		case *guestv1.ExecuteResponse_Stdout:
			stdout.Write(ev.Stdout)
		case *guestv1.ExecuteResponse_Stderr:
			stderr.Write(ev.Stderr)
		case *guestv1.ExecuteResponse_Exited:
			exitCode = ev.Exited.GetExitCode()
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if pid <= 0 {
		t.Errorf("expected positive pid, got %d", pid)
	}
	if exitCode != 0 {
		t.Errorf("exitCode = %d, want 0", exitCode)
	}
	if !strings.Contains(stdout.String(), "hello-out") || !strings.Contains(stdout.String(), "VAR=42") {
		t.Errorf("unexpected stdout: %q", stdout.String())
	}
	if !strings.Contains(stderr.String(), "hello-err") {
		t.Errorf("unexpected stderr: %q", stderr.String())
	}
}

func TestExecuteTerminate(t *testing.T) {
	ex := NewExecutor()
	started := make(chan struct{})
	done := make(chan int32, 1)

	go func() {
		var code int32
		_ = ex.Execute(context.Background(), &guestv1.ExecuteRequest{
			ExecutionId: "sleep-1",
			Executable:  "sleep",
			Args:        []string{"30"},
		}, func(resp *guestv1.ExecuteResponse) error {
			switch ev := resp.GetEvent().(type) {
			case *guestv1.ExecuteResponse_Started:
				close(started)
			case *guestv1.ExecuteResponse_Exited:
				code = ev.Exited.GetExitCode()
			}
			return nil
		})
		done <- code
	}()

	<-started
	ok, msg := ex.Terminate("sleep-1", true)
	if !ok {
		t.Fatalf("Terminate returned false: %s", msg)
	}

	select {
	case code := <-done:
		if code == 0 {
			t.Errorf("expected non-zero exit code after kill, got 0")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for terminated process to exit")
	}
}

func TestMergeEnvPathPrepend(t *testing.T) {
	env := mergeEnv([]string{"PATH=/usr/bin:/bin", "FOO=1"}, map[string]string{
		"ACTQEMU_PATH_PREPEND": "/opt/go/bin",
		"BAR":                  "2",
	})
	foundPath := false
	for _, entry := range env {
		if strings.HasPrefix(entry, "ACTQEMU_PATH_PREPEND=") {
			t.Errorf("ACTQEMU_PATH_PREPEND should be stripped from child env")
		}
		if entry == "PATH=/opt/go/bin:/usr/bin:/bin" {
			foundPath = true
		}
	}
	if !foundPath {
		t.Errorf("expected prepended PATH in %v", env)
	}
}
