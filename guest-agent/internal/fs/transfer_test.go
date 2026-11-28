package fs

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	guestv1 "github.com/LucasAVAsco/actqemu/proto/guest/v1"
)

func TestResolvePathSecurity(t *testing.T) {
	root := t.TempDir()
	tr := NewTransfer([]string{root}, root)

	if _, err := tr.ResolvePath("subdir/file.txt"); err != nil {
		t.Fatalf("expected valid relative path, got %v", err)
	}
	if _, err := tr.ResolvePath(filepath.Join(root, "ok.txt")); err != nil {
		t.Fatalf("expected valid absolute path inside root, got %v", err)
	}

	badPaths := []string{
		"",
		"../escape.txt",
		"sub/../../escape.txt",
		"/etc/passwd",
		"bad\x00name",
	}
	for _, p := range badPaths {
		if _, err := tr.ResolvePath(p); err == nil {
			t.Errorf("expected path %q to be rejected", p)
		}
	}
}

func TestUploadAndDownloadRoundTrip(t *testing.T) {
	root := t.TempDir()
	tr := NewTransfer([]string{root}, root)

	chunks := []*guestv1.FileChunk{
		{Path: filepath.Join(root, "scripts"), Mode: 0o755, IsDir: true, Eof: true},
		{Path: filepath.Join(root, "scripts/run.sh"), Mode: 0o755, Data: []byte("#!/bin/sh\necho hi\n"), Eof: true},
		{Path: filepath.Join(root, "scripts/link.sh"), SymlinkTarget: "run.sh", Eof: true},
	}

	idx := 0
	resp, err := tr.Upload(func() (*guestv1.FileChunk, error) {
		if idx >= len(chunks) {
			return nil, io.EOF
		}
		c := chunks[idx]
		idx++
		return c, nil
	})
	if err != nil {
		t.Fatalf("Upload failed: %v", err)
	}
	if resp.GetFilesWritten() != 2 {
		t.Errorf("FilesWritten = %d, want 2", resp.GetFilesWritten())
	}

	info, err := os.Stat(filepath.Join(root, "scripts/run.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Errorf("mode = %o, want 0755", info.Mode().Perm())
	}

	var downloaded []byte
	err = tr.Download(filepath.Join(root, "scripts/run.sh"), func(c *guestv1.FileChunk) error {
		downloaded = append(downloaded, c.GetData()...)
		return nil
	})
	if err != nil {
		t.Fatalf("Download failed: %v", err)
	}
	if string(downloaded) != "#!/bin/sh\necho hi\n" {
		t.Errorf("downloaded = %q, want script content", string(downloaded))
	}
}

func TestRejectSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	tr := NewTransfer([]string{root}, root)

	chunks := []*guestv1.FileChunk{
		{Path: filepath.Join(root, "evil"), SymlinkTarget: "/etc/passwd", Eof: true},
	}
	idx := 0
	_, err := tr.Upload(func() (*guestv1.FileChunk, error) {
		if idx >= len(chunks) {
			return nil, io.EOF
		}
		c := chunks[idx]
		idx++
		return c, nil
	})
	if err == nil {
		t.Fatalf("expected symlink escape to be rejected")
	}
}

func TestResolvePathNonExistentAllowedRoot(t *testing.T) {
	base := t.TempDir()
	allowed := filepath.Join(base, "actqemu")
	tr := NewTransfer([]string{allowed}, allowed)

	// Allowed root does not exist yet on disk (e.g. /tmp/actqemu on fresh VM boot).
	target := filepath.Join(allowed, "event.json")
	got, err := tr.ResolvePath(target)
	if err != nil {
		t.Fatalf("expected ResolvePath to allow non-existent allowed root, got %v", err)
	}
	if got != target {
		t.Fatalf("got %q, want %q", got, target)
	}

	// Upload should create the missing allowed root and write the file.
	chunks := []*guestv1.FileChunk{
		{Path: target, Mode: 0o600, Data: []byte(`{"ok":true}`), Eof: true},
	}
	idx := 0
	if _, err := tr.Upload(func() (*guestv1.FileChunk, error) {
		if idx >= len(chunks) {
			return nil, io.EOF
		}
		c := chunks[idx]
		idx++
		return c, nil
	}); err != nil {
		t.Fatalf("Upload into non-existent allowed root failed: %v", err)
	}

	// If the allowed root itself is a symlink pointing outside allowed roots, it must still be rejected.
	outside := t.TempDir()
	evilRoot := filepath.Join(base, "evil-root")
	if err := os.Symlink(outside, evilRoot); err != nil {
		t.Fatal(err)
	}
	evilTr := NewTransfer([]string{evilRoot}, evilRoot)
	if _, err := evilTr.ResolvePath(filepath.Join(evilRoot, "secret.txt")); err == nil {
		t.Fatalf("expected symlinked allowed root escaping jail to be rejected")
	}
}
