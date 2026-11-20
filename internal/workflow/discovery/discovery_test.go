package discovery

import (
	"os"
	"path/filepath"
	"testing"
)

const minimalWorkflow = `
name: Sample
on: push
jobs:
  build:
    runs-on: ubuntu-24.04
    steps:
      - run: echo ok
`

func TestDiscoverDefaultDirectory(t *testing.T) {
	root := t.TempDir()
	wfDir := filepath.Join(root, ".github", "workflows")
	if err := os.MkdirAll(wfDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wfDir, "a.yml"), []byte(minimalWorkflow), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wfDir, "b.yaml"), []byte(minimalWorkflow), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wfDir, "notes.txt"), []byte("ignore me"), 0o644); err != nil {
		t.Fatal(err)
	}

	wfs, err := Discover(root, "")
	if err != nil {
		t.Fatalf("Discover failed: %v", err)
	}
	if len(wfs) != 2 {
		t.Fatalf("got %d workflows, want 2", len(wfs))
	}
}

func TestDiscoverExplicitFileAndDir(t *testing.T) {
	root := t.TempDir()
	customDir := filepath.Join(root, "custom")
	if err := os.MkdirAll(customDir, 0o755); err != nil {
		t.Fatal(err)
	}
	wfFile := filepath.Join(customDir, "ci.yml")
	if err := os.WriteFile(wfFile, []byte(minimalWorkflow), 0o644); err != nil {
		t.Fatal(err)
	}

	wfs, err := Discover(root, "custom/ci.yml")
	if err != nil || len(wfs) != 1 {
		t.Fatalf("Discover explicit file = (%d, %v), want (1, nil)", len(wfs), err)
	}

	wfs, err = Discover(root, "custom")
	if err != nil || len(wfs) != 1 {
		t.Fatalf("Discover explicit dir = (%d, %v), want (1, nil)", len(wfs), err)
	}
}

func TestDiscoverErrors(t *testing.T) {
	empty := t.TempDir()
	if _, err := Discover(empty, ""); err == nil {
		t.Error("expected error when .github/workflows does not exist")
	}

	emptyWfDir := filepath.Join(empty, ".github", "workflows")
	if err := os.MkdirAll(emptyWfDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Discover(empty, ""); err == nil {
		t.Error("expected error when .github/workflows is empty")
	}
	if _, err := Discover(empty, "does-not-exist.yml"); err == nil {
		t.Error("expected error for nonexistent explicit path")
	}
}
