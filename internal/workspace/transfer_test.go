package workspace

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	guestclient "github.com/LucasAVAsco/actqemu/internal/guest/client"
	guestv1 "github.com/LucasAVAsco/actqemu/proto/guest/v1"
)

type recordingClient struct {
	chunks []*guestv1.FileChunk
}

func (r *recordingClient) WaitReady(context.Context) (*guestv1.SystemInfoResponse, error) {
	return nil, nil
}
func (r *recordingClient) GetSystemInfo(context.Context) (*guestv1.SystemInfoResponse, error) {
	return nil, nil
}
func (r *recordingClient) GetResourceUsage(context.Context) (*guestv1.ResourceUsageResponse, error) {
	return nil, nil
}
func (r *recordingClient) Execute(context.Context, guestclient.ExecOptions) (*guestclient.ExecResult, error) {
	return nil, nil
}
func (r *recordingClient) Download(context.Context, string, func(*guestv1.FileChunk) error) error {
	return nil
}
func (r *recordingClient) Terminate(context.Context, string, bool) (*guestv1.TerminateResponse, error) {
	return nil, nil
}
func (r *recordingClient) Close() error { return nil }
func (r *recordingClient) Upload(_ context.Context, producer func(send func(*guestv1.FileChunk) error) error) (*guestv1.UploadResponse, error) {
	var files, bytes int64
	err := producer(func(c *guestv1.FileChunk) error {
		r.chunks = append(r.chunks, c)
		if !c.GetIsDir() {
			bytes += int64(len(c.GetData()))
			if c.GetEof() {
				files++
			}
		}
		return nil
	})
	return &guestv1.UploadResponse{FilesWritten: files, BytesWritten: bytes}, err
}

func TestTransferExclusionsPermissionsAndSymlinks(t *testing.T) {
	hostDir := t.TempDir()

	// Create regular file, executable script, .git dir, excluded file, safe symlink, and unsafe symlink.
	if err := os.WriteFile(filepath.Join(hostDir, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostDir, "run.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(hostDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostDir, ".git", "HEAD"), []byte("ref: main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostDir, "ignore.log"), []byte("noise"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("run.sh", filepath.Join(hostDir, "safe-link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/passwd", filepath.Join(hostDir, "evil-abs-link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../outside", filepath.Join(hostDir, "evil-rel-link")); err != nil {
		t.Fatal(err)
	}

	rec := &recordingClient{}
	res, err := Transfer(context.Background(), rec, Options{
		HostDir:       hostDir,
		GuestDir:      "/home/runner/work/repo",
		IncludeGitDir: false,
		Excludes:      []string{"*.log"},
	})
	if err != nil {
		t.Fatalf("Transfer failed: %v", err)
	}
	if res.SkippedSymlinks != 2 {
		t.Errorf("SkippedSymlinks = %d, want 2", res.SkippedSymlinks)
	}

	seen := make(map[string]*guestv1.FileChunk)
	for _, c := range rec.chunks {
		seen[c.GetPath()] = c
	}

	if _, ok := seen["/home/runner/work/repo/.git/HEAD"]; ok {
		t.Error(".git/HEAD should be excluded by default")
	}
	if _, ok := seen["/home/runner/work/repo/ignore.log"]; ok {
		t.Error("ignore.log should be excluded by pattern")
	}
	if _, ok := seen["/home/runner/work/repo/evil-abs-link"]; ok {
		t.Error("absolute symlink should be skipped")
	}
	if _, ok := seen["/home/runner/work/repo/evil-rel-link"]; ok {
		t.Error("escaping relative symlink should be skipped")
	}

	runChunk, ok := seen["/home/runner/work/repo/run.sh"]
	if !ok {
		t.Fatal("expected run.sh to be uploaded")
	}
	if runChunk.GetMode() != 0o755 {
		t.Errorf("run.sh mode = %o, want 0755", runChunk.GetMode())
	}

	linkChunk, ok := seen["/home/runner/work/repo/safe-link"]
	if !ok || linkChunk.GetSymlinkTarget() != "run.sh" {
		t.Errorf("expected safe-link -> run.sh, got %+v", linkChunk)
	}
}
