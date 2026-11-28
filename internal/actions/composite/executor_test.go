package composite_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LucasAVAsco/actqemu/internal/actions/composite"
	"github.com/LucasAVAsco/actqemu/internal/actions/metadata"
	"github.com/LucasAVAsco/actqemu/internal/actions/resolver"
	exprctx "github.com/LucasAVAsco/actqemu/internal/expression/context"
	guestclient "github.com/LucasAVAsco/actqemu/internal/guest/client"
	"github.com/LucasAVAsco/actqemu/internal/runner/commands"
	stepexec "github.com/LucasAVAsco/actqemu/internal/runner/step"
	guestv1 "github.com/LucasAVAsco/actqemu/proto/guest/v1"
)

type fakeGuest struct {
	files    map[string][]byte
	executed []string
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
		if !c.GetIsDir() {
			f.files[c.GetPath()] = append([]byte(nil), c.GetData()...)
		}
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
	script := string(f.files[opts.Args[len(opts.Args)-1]])
	f.executed = append(f.executed, script)
	if len(f.executed) == 1 {
		f.files[opts.Env["GITHUB_OUTPUT"]] = []byte("tag=build-alpha\n")
		f.files[opts.Env["GITHUB_ENV"]] = []byte("COMP_VAR=from-comp\n")
	}
	return &guestclient.ExecResult{PID: 1, ExitCode: 0}, nil
}

func TestCompositeExecutorRunAndDepthLimit(t *testing.T) {
	actDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(actDir, "action.yml"), []byte("runs:\n  using: composite\n  steps:\n    - run: echo ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	fg := &fakeGuest{files: make(map[string][]byte)}
	ex := composite.NewExecutor(fg, nil, nil)

	resolved := &resolver.ResolvedAction{
		Ref:      &resolver.ActionRef{Raw: "./comp", Kind: resolver.KindLocal, LocalPath: "comp"},
		LocalDir: actDir,
		Metadata: &metadata.Action{
			Inputs: map[string]metadata.Input{
				"prefix":  {Default: "build"},
				"variant": {Required: true},
			},
			Outputs: map[string]metadata.Output{
				"tag": {Value: "${{ steps.s1.outputs.tag }}"},
			},
			Runs: metadata.Runs{
				Using: "composite",
				Steps: []metadata.CompositeStep{
					{ID: "s1", Shell: "bash", Run: "echo ${{ inputs.prefix }}-${{ inputs.variant }}"},
					{ID: "s2", If: "false", Shell: "bash", Run: "echo skipped"},
					{ID: "s3", If: "vars.ACTQEMU == 'true' && env.ACTQEMU == 'true'", Shell: "bash", Run: "echo ${{ env.COMP_VAR }}"},
				},
			},
		},
	}

	var out bytes.Buffer
	res, err := ex.Run(context.Background(), composite.RunOptions{
		ExecutionID:   "comp-1",
		ActionID:      "comp",
		Action:        resolved,
		HostWorkDir:   actDir,
		WorkspaceDir:  "/home/runner/work/repo",
		ParentEnv:     map[string]string{},
		ParentEvalCtx: exprctx.New(),
		With:          map[string]string{"variant": "alpha"},
		Masker:        commands.NewMasker(),
		Stdout:        &out,
		Stderr:        &out,
	})
	if err != nil {
		t.Fatalf("composite.Run failed: %v", err)
	}
	if res.Status != stepexec.StatusSuccess {
		t.Errorf("status = %s, want success", res.Status)
	}
	if res.Outputs["tag"] != "build-alpha" || res.EnvUpdates["COMP_VAR"] != "from-comp" {
		t.Errorf("unexpected outputs/env: outputs=%v env=%v", res.Outputs, res.EnvUpdates)
	}
	if len(fg.executed) != 2 {
		t.Fatalf("executed %d inner steps, want 2", len(fg.executed))
	}
	if !strings.Contains(fg.executed[0], "echo build-alpha") || !strings.Contains(fg.executed[1], "echo from-comp") {
		t.Errorf("unexpected interpolated scripts: %v", fg.executed)
	}

	// Depth guard
	if _, err := ex.Run(context.Background(), composite.RunOptions{
		ExecutionID: "deep",
		Action:      resolved,
		Depth:       10,
	}); err == nil {
		t.Error("expected max recursion depth error")
	}
}
