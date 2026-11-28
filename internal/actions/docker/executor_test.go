package docker

import (
	"context"
	"strings"
	"testing"

	"github.com/LucasAVAsco/actqemu/internal/actions/resolver"
	guestclient "github.com/LucasAVAsco/actqemu/internal/guest/client"
	stepexec "github.com/LucasAVAsco/actqemu/internal/runner/step"
	guestv1 "github.com/LucasAVAsco/actqemu/proto/guest/v1"
)

type fakeGuest struct {
	runtimeBin string
	files      map[string][]byte
	lastExec   guestclient.ExecOptions
}

func (f *fakeGuest) WaitReady(context.Context) (*guestv1.SystemInfoResponse, error) { return nil, nil }
func (f *fakeGuest) GetSystemInfo(context.Context) (*guestv1.SystemInfoResponse, error) {
	return nil, nil
}
func (f *fakeGuest) GetResourceUsage(context.Context) (*guestv1.ResourceUsageResponse, error) {
	return nil, nil
}
func (f *fakeGuest) Terminate(context.Context, string, bool) (*guestv1.TerminateResponse, error) {
	return nil, nil
}
func (f *fakeGuest) Close() error { return nil }
func (f *fakeGuest) Upload(_ context.Context, producer func(send func(*guestv1.FileChunk) error) error) (*guestv1.UploadResponse, error) {
	err := producer(func(c *guestv1.FileChunk) error {
		f.files[c.GetPath()] = append([]byte(nil), c.GetData()...)
		return nil
	})
	return &guestv1.UploadResponse{}, err
}
func (f *fakeGuest) Download(_ context.Context, path string, consumer func(*guestv1.FileChunk) error) error {
	if d, ok := f.files[path]; ok {
		return consumer(&guestv1.FileChunk{Path: path, Data: d, Eof: true})
	}
	return nil
}
func (f *fakeGuest) Execute(_ context.Context, opts guestclient.ExecOptions) (*guestclient.ExecResult, error) {
	f.lastExec = opts
	if opts.ExecutionID == "detect-container-runtime" {
		if f.runtimeBin == "" {
			return &guestclient.ExecResult{ExitCode: 1}, nil
		}
		_, _ = opts.Stdout.Write([]byte(f.runtimeBin + "\n"))
		return &guestclient.ExecResult{ExitCode: 0}, nil
	}
	return &guestclient.ExecResult{PID: 5, ExitCode: 0}, nil
}

func TestBuildRunArgs(t *testing.T) {
	args := BuildRunArgs(RunArgsOptions{
		Image:          "alpine:3.20",
		WorkspaceDir:   "/home/runner/work/repo",
		RunnerFilesDir: "/tmp/actqemu/runner-files/s1",
		Env:            map[string]string{"A": "1", "B": "2"},
		Entrypoint:     "/bin/sh",
		Args:           []string{"-c", "echo hi"},
	})
	joined := strings.Join(args, " ")
	for _, needle := range []string{
		"run --rm",
		"-w /github/workspace",
		"-v /home/runner/work/repo:/github/workspace",
		"-v /tmp/actqemu/runner-files/s1:/github/file_commands",
		"-e A=1",
		"-e B=2",
		"--entrypoint /bin/sh",
		"alpine:3.20 -c echo hi",
	} {
		if !strings.Contains(joined, needle) {
			t.Errorf("BuildRunArgs missing %q in: %s", needle, joined)
		}
	}
}

func TestExecutorMissingRuntimeAndSuccess(t *testing.T) {
	// Missing runtime inside guest must fail with clear actionable error.
	fgMissing := &fakeGuest{files: make(map[string][]byte)}
	exMissing := NewExecutor(fgMissing)
	_, err := exMissing.Run(context.Background(), RunOptions{
		ExecutionID: "d1",
		Action:      &resolver.ResolvedAction{Ref: &resolver.ActionRef{Raw: "docker://alpine:3.20", Kind: resolver.KindDocker, Image: "alpine:3.20"}},
	})
	if err == nil || !strings.Contains(err.Error(), "docker") {
		t.Fatalf("expected missing runtime error, got %v", err)
	}

	// Runtime present inside guest executes container cleanly.
	fgOK := &fakeGuest{runtimeBin: "/usr/bin/podman", files: make(map[string][]byte)}
	exOK := NewExecutor(fgOK)
	res, err := exOK.Run(context.Background(), RunOptions{
		ExecutionID:  "d2",
		WorkspaceDir: "/home/runner/work/repo",
		Action:       &resolver.ResolvedAction{Ref: &resolver.ActionRef{Raw: "docker://alpine:3.20", Kind: resolver.KindDocker, Image: "alpine:3.20"}},
	})
	if err != nil || res.Status != stepexec.StatusSuccess {
		t.Fatalf("Run failed: res=%+v err=%v", res, err)
	}
	if fgOK.lastExec.Executable != "/usr/bin/podman" {
		t.Errorf("Executable = %q, want /usr/bin/podman", fgOK.lastExec.Executable)
	}
	if !strings.Contains(strings.Join(fgOK.lastExec.Args, " "), "-e ACTQEMU=true") {
		t.Errorf("expected -e ACTQEMU=true in docker run args: %v", fgOK.lastExec.Args)
	}
}
