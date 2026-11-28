package javascript

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/LucasAVAsco/actqemu/internal/actions/metadata"
	"github.com/LucasAVAsco/actqemu/internal/actions/resolver"
	guestclient "github.com/LucasAVAsco/actqemu/internal/guest/client"
	stepexec "github.com/LucasAVAsco/actqemu/internal/runner/step"
	guestv1 "github.com/LucasAVAsco/actqemu/proto/guest/v1"
)

func TestBuildInputEnv(t *testing.T) {
	meta := &metadata.Action{
		Inputs: map[string]metadata.Input{
			"who-to-greet":    {Default: "World"},
			"greeting prefix": {Default: "Hello"},
			"optional":        {Default: ""},
		},
	}
	env := BuildInputEnv(meta, map[string]string{
		"who-to-greet": "QEMU",
	})

	if env["INPUT_WHO-TO-GREET"] != "QEMU" {
		t.Errorf("INPUT_WHO-TO-GREET = %q, want QEMU", env["INPUT_WHO-TO-GREET"])
	}
	if env["INPUT_GREETING_PREFIX"] != "Hello" {
		t.Errorf("INPUT_GREETING_PREFIX = %q, want Hello", env["INPUT_GREETING_PREFIX"])
	}
	if _, ok := env["INPUT_OPTIONAL"]; ok {
		t.Errorf("empty default should not set INPUT_OPTIONAL")
	}
}

type mockGuest struct {
	files    map[string][]byte
	lastExec guestclient.ExecOptions
}

func (m *mockGuest) WaitReady(context.Context) (*guestv1.SystemInfoResponse, error) { return nil, nil }
func (m *mockGuest) GetSystemInfo(context.Context) (*guestv1.SystemInfoResponse, error) {
	return nil, nil
}
func (m *mockGuest) GetResourceUsage(context.Context) (*guestv1.ResourceUsageResponse, error) {
	return nil, nil
}
func (m *mockGuest) Terminate(context.Context, string, bool) (*guestv1.TerminateResponse, error) {
	return nil, nil
}
func (m *mockGuest) Close() error { return nil }
func (m *mockGuest) Upload(_ context.Context, producer func(send func(*guestv1.FileChunk) error) error) (*guestv1.UploadResponse, error) {
	err := producer(func(c *guestv1.FileChunk) error {
		if !c.GetIsDir() {
			m.files[c.GetPath()] = append(m.files[c.GetPath()], c.GetData()...)
		}
		return nil
	})
	return &guestv1.UploadResponse{}, err
}
func (m *mockGuest) Download(_ context.Context, path string, consumer func(*guestv1.FileChunk) error) error {
	if data, ok := m.files[path]; ok {
		return consumer(&guestv1.FileChunk{Path: path, Data: data, Eof: true})
	}
	return nil
}
func (m *mockGuest) Execute(_ context.Context, opts guestclient.ExecOptions) (*guestclient.ExecResult, error) {
	m.lastExec = opts
	m.files[opts.Env["GITHUB_OUTPUT"]] = []byte("out=done\n")
	m.files[opts.Env["GITHUB_STATE"]] = []byte("saved=yes\n")
	return &guestclient.ExecResult{PID: 10, ExitCode: 0}, nil
}

func TestRuntimeManagerDownloadVerifyAndUpload(t *testing.T) {
	// Build a fake node tarball containing node-v20.19.0-linux-x64/bin/node.
	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gzw)
	fakeBin := []byte("#!/bin/sh\necho fake-node\n")
	_ = tw.WriteHeader(&tar.Header{
		Name:     "node-v20.19.0-linux-x64/bin/node",
		Mode:     0o755,
		Size:     int64(len(fakeBin)),
		Typeflag: tar.TypeReg,
	})
	_, _ = tw.Write(fakeBin)
	_ = tw.Close()
	_ = gzw.Close()

	tarBytes := buf.Bytes()
	sum := sha256.Sum256(tarBytes)
	sumHex := hex.EncodeToString(sum[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v20.19.0/SHASUMS256.txt":
			fmt.Fprintf(w, "%s  node-v20.19.0-linux-x64.tar.gz\n", sumHex)
		case "/v20.19.0/node-v20.19.0-linux-x64.tar.gz":
			_, _ = w.Write(tarBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	rm := NewRuntimeManager(t.TempDir(), nil)
	rm.BaseURL = srv.URL

	mg := &mockGuest{files: make(map[string][]byte)}
	guestPath, err := rm.EnsureInGuest(context.Background(), mg, 20)
	if err != nil {
		t.Fatalf("EnsureInGuest failed: %v", err)
	}
	if guestPath != "/tmp/actqemu/runtimes/node20/bin/node" {
		t.Errorf("unexpected guestPath: %q", guestPath)
	}
	if string(mg.files[guestPath]) != string(fakeBin) {
		t.Errorf("uploaded binary mismatch")
	}

	// Second call is memoized.
	if p2, err := rm.EnsureInGuest(context.Background(), mg, 20); err != nil || p2 != guestPath {
		t.Fatalf("second EnsureInGuest = (%q, %v)", p2, err)
	}
}

func TestExecutorRunPhase(t *testing.T) {
	mg := &mockGuest{files: make(map[string][]byte)}
	ex := NewExecutor(mg)

	act := &resolver.ResolvedAction{
		Ref: &resolver.ActionRef{Raw: "owner/repo@v1", Kind: resolver.KindRemote, Owner: "owner", Repo: "repo", Ref: "v1"},
		Metadata: &metadata.Action{
			Inputs: map[string]metadata.Input{"msg": {Default: "hi"}},
			Runs:   metadata.Runs{Using: "node20", Main: "dist/index.js"},
		},
	}

	res, err := ex.RunPhase(context.Background(), PhaseOptions{
		ExecutionID:    "exec-js-1",
		ActionID:       "my_act",
		Phase:          PhaseMain,
		Entrypoint:     "dist/index.js",
		Action:         act,
		GuestActionDir: "/tmp/actqemu/actions/my_act",
		GuestNodeBin:   "/tmp/actqemu/runtimes/node20/bin/node",
		WorkspaceDir:   "/home/runner/work/repo",
		State:          map[string]string{"PRE": "1"},
	})
	if err != nil {
		t.Fatalf("RunPhase failed: %v", err)
	}
	if res.Status != stepexec.StatusSuccess || res.Outputs["out"] != "done" || res.StateUpdates["saved"] != "yes" {
		t.Errorf("unexpected result: %+v", res)
	}
	if mg.lastExec.Env["INPUT_MSG"] != "hi" || mg.lastExec.Env["STATE_PRE"] != "1" || mg.lastExec.Env["GITHUB_ACTION_REPOSITORY"] != "owner/repo" {
		t.Errorf("unexpected env: %+v", mg.lastExec.Env)
	}
}
