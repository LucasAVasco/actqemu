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
	type exitInfo struct {
		code int32
		err  string
	}
	done := make(chan exitInfo, 1)

	go func() {
		var info exitInfo
		_ = ex.Execute(context.Background(), &guestv1.ExecuteRequest{
			ExecutionId: "sleep-1",
			Executable:  "sleep",
			Args:        []string{"30"},
		}, func(resp *guestv1.ExecuteResponse) error {
			switch ev := resp.GetEvent().(type) {
			case *guestv1.ExecuteResponse_Started:
				close(started)
			case *guestv1.ExecuteResponse_Exited:
				info.code = ev.Exited.GetExitCode()
				info.err = ev.Exited.GetError()
			}
			return nil
		})
		done <- info
	}()

	<-started
	ok, msg := ex.Terminate("sleep-1", true)
	if !ok {
		t.Fatalf("Terminate returned false: %s", msg)
	}

	select {
	case info := <-done:
		if info.code != 137 {
			t.Errorf("expected exit code 137 (128+SIGKILL), got %d", info.code)
		}
		if !strings.Contains(info.err, "terminated by signal") {
			t.Errorf("expected signal error message, got %q", info.err)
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
