package step_test

import (
	"bytes"
	"context"
	"strings"
	"testing"

	guestclient "github.com/LucasAVAsco/actqemu/internal/guest/client"
	stepexec "github.com/LucasAVAsco/actqemu/internal/runner/step"
	"github.com/LucasAVAsco/actqemu/internal/workflow/model"
	guestv1 "github.com/LucasAVAsco/actqemu/proto/guest/v1"
)

type fakeGuestClient struct {
	files    map[string][]byte
	lastExec guestclient.ExecOptions
	exitCode int32
}

func newFakeGuestClient() *fakeGuestClient {
	return &fakeGuestClient{files: make(map[string][]byte)}
}

func (f *fakeGuestClient) WaitReady(context.Context) (*guestv1.SystemInfoResponse, error) {
	return nil, nil
}
func (f *fakeGuestClient) GetSystemInfo(context.Context) (*guestv1.SystemInfoResponse, error) {
	return nil, nil
}
func (f *fakeGuestClient) GetResourceUsage(context.Context) (*guestv1.ResourceUsageResponse, error) {
	return nil, nil
}
func (f *fakeGuestClient) Terminate(context.Context, string, bool) (*guestv1.TerminateResponse, error) {
	return nil, nil
}
func (f *fakeGuestClient) Close() error { return nil }
func (f *fakeGuestClient) Upload(_ context.Context, producer func(send func(*guestv1.FileChunk) error) error) (*guestv1.UploadResponse, error) {
	err := producer(func(c *guestv1.FileChunk) error {
		if !c.GetIsDir() {
			f.files[c.GetPath()] = append([]byte(nil), c.GetData()...)
		}
		return nil
	})
	return &guestv1.UploadResponse{}, err
}
func (f *fakeGuestClient) Download(_ context.Context, path string, consumer func(*guestv1.FileChunk) error) error {
	data, ok := f.files[path]
	if !ok {
		return nil
	}
	return consumer(&guestv1.FileChunk{Path: path, Data: data, Eof: true})
}
func (f *fakeGuestClient) Execute(_ context.Context, opts guestclient.ExecOptions) (*guestclient.ExecResult, error) {
	f.lastExec = opts
	f.files[opts.Env["GITHUB_ENV"]] = []byte("NEW_VAR=hello\n")
	f.files[opts.Env["GITHUB_OUTPUT"]] = []byte("out_key=out_val\n")
	f.files[opts.Env["GITHUB_STATE"]] = []byte("state_key=state_val\n")
	f.files[opts.Env["GITHUB_PATH"]] = []byte("/opt/bin\n")
	if opts.Stdout != nil {
		_, _ = opts.Stdout.Write([]byte("step-ran\n"))
	}
	return &guestclient.ExecResult{PID: 42, ExitCode: f.exitCode}, nil
}

func TestStepExecutorRunAndRunnerFiles(t *testing.T) {
	fc := newFakeGuestClient()
	ex := stepexec.NewExecutor(fc)

	var out bytes.Buffer
	res, err := ex.Run(context.Background(), &model.Step{
		Name:             "Run script",
		Run:              "echo ok",
		WorkingDirectory: "sub",
		Env:              map[string]string{"STEP_V": "1"},
		TimeoutMinutes:   2,
	}, stepexec.Context{
		StepIndex:    0,
		ExecutionID:  "exec-1",
		WorkspaceDir: "/home/runner/work/repo",
		Env:          map[string]string{"BASE_V": "0"},
		PathPrepend:  []string{"/custom/bin"},
		Stdout:       &out,
		Stderr:       &out,
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if res.Status != stepexec.StatusSuccess || res.Outcome != stepexec.StatusSuccess || res.Conclusion != stepexec.StatusSuccess {
		t.Errorf("unexpected status: %+v", res)
	}
	if fc.lastExec.WorkingDir != "/home/runner/work/repo/sub" {
		t.Errorf("WorkingDir = %q, want /home/runner/work/repo/sub", fc.lastExec.WorkingDir)
	}
	script := string(fc.files["/tmp/actqemu/exec-1.sh"])
	if !strings.Contains(script, `export PATH="/custom/bin:$PATH"`) {
		t.Errorf("expected PATH prepend in script, got %q", script)
	}
	if res.EnvUpdates["NEW_VAR"] != "hello" || res.Outputs["out_key"] != "out_val" || res.StateUpdates["state_key"] != "state_val" {
		t.Errorf("unexpected runner file updates: env=%v out=%v state=%v", res.EnvUpdates, res.Outputs, res.StateUpdates)
	}
	if len(res.PathPrepend) != 1 || res.PathPrepend[0] != "/opt/bin" {
		t.Errorf("unexpected PathPrepend: %v", res.PathPrepend)
	}
}

func TestStepExecutorContinueOnErrorAndUnsupportedUses(t *testing.T) {
	fc := newFakeGuestClient()
	fc.exitCode = 5
	ex := stepexec.NewExecutor(fc)

	res, err := ex.Run(context.Background(), &model.Step{
		Run:             "exit 5",
		ContinueOnError: true,
	}, stepexec.Context{
		ExecutionID:  "exec-coe",
		WorkspaceDir: "/home/runner/work/repo",
	})
	if err != nil {
		t.Fatalf("expected nil error with ContinueOnError=true, got %v", err)
	}
	if res.Outcome != stepexec.StatusFailure || res.Conclusion != stepexec.StatusSuccess {
		t.Errorf("got outcome=%s conclusion=%s, want failure/success", res.Outcome, res.Conclusion)
	}

	if _, err := ex.Run(context.Background(), &model.Step{Uses: "actions/checkout@v4"}, stepexec.Context{ExecutionID: "exec-uses"}); err == nil {
		t.Error("expected error for unsupported uses step")
	}
}
