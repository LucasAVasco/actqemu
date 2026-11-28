package main

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	qemuimage "github.com/LucasAVAsco/actqemu/internal/virtualization/qemu/image"
)

func TestResolvePrepareTargetsExplicit(t *testing.T) {
	imgMgr := qemuimage.NewManager(t.TempDir(), qemuimage.DefaultRegistry(), nil)

	t.Run("single runner", func(t *testing.T) {
		got, err := resolvePrepareTargets([]string{"ubuntu-22.04"}, t.TempDir(), "", imgMgr, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := []string{"ubuntu-22.04"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})

	t.Run("multiple runners deduplicated by canonical image", func(t *testing.T) {
		got, err := resolvePrepareTargets([]string{"ubuntu-latest", "ubuntu-24.04", "ubuntu-22.04"}, t.TempDir(), "", imgMgr, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := []string{"ubuntu-24.04", "ubuntu-22.04"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})

	t.Run("unsupported explicit runner errors", func(t *testing.T) {
		if _, err := resolvePrepareTargets([]string{"macos-latest"}, t.TempDir(), "", imgMgr, nil); err == nil {
			t.Fatal("expected error for unsupported explicit runner")
		}
	})
}

func TestResolvePrepareTargetsAutoDiscover(t *testing.T) {
	repoDir := t.TempDir()
	wfDir := filepath.Join(repoDir, ".github", "workflows")
	if err := os.MkdirAll(wfDir, 0o755); err != nil {
		t.Fatal(err)
	}

	wf1 := `name: CI
on: push
jobs:
  lint:
    runs-on: ubuntu-latest
    steps:
      - run: echo lint
  matrix_test:
    strategy:
      matrix:
        os: [ubuntu-24.04, ubuntu-22.04, macos-latest]
    runs-on: ${{ matrix.os }}
    steps:
      - run: echo test
`
	if err := os.WriteFile(filepath.Join(wfDir, "ci.yml"), []byte(wf1), 0o644); err != nil {
		t.Fatal(err)
	}

	imgMgr := qemuimage.NewManager(t.TempDir(), qemuimage.DefaultRegistry(), nil)
	var warnBuf bytes.Buffer
	got, err := resolvePrepareTargets(nil, repoDir, "", imgMgr, &warnBuf)
	if err != nil {
		t.Fatalf("resolvePrepareTargets auto-discover failed: %v", err)
	}
	want := []string{"ubuntu-24.04", "ubuntu-22.04"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if !strings.Contains(warnBuf.String(), "macos-latest") {
		t.Errorf("expected warning for unsupported macos-latest, got %q", warnBuf.String())
	}

	t.Run("no supported runners returns error", func(t *testing.T) {
		emptyRepo := t.TempDir()
		emptyWF := filepath.Join(emptyRepo, ".github", "workflows")
		_ = os.MkdirAll(emptyWF, 0o755)
		_ = os.WriteFile(filepath.Join(emptyWF, "mac.yml"), []byte("name: Mac\non: push\njobs:\n  mac:\n    runs-on: macos-latest\n    steps:\n      - run: echo hi\n"), 0o644)
		if _, err := resolvePrepareTargets(nil, emptyRepo, "", imgMgr, nil); err == nil {
			t.Fatal("expected error when no supported runners exist")
		}
	})
}
