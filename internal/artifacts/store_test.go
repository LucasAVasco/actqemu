package artifacts

import (
	"context"
	"errors"
	"testing"

	guestclient "github.com/LucasAVAsco/actqemu/internal/guest/client"
	guestv1 "github.com/LucasAVAsco/actqemu/proto/guest/v1"
)

type fakeGuest struct {
	files    map[string][]byte
	exitCode int32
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
func (f *fakeGuest) Execute(_ context.Context, opts guestclient.ExecOptions) (*guestclient.ExecResult, error) {
	if f.exitCode != 0 {
		return &guestclient.ExecResult{PID: 1, ExitCode: f.exitCode}, nil
	}
	// Simulate tar creation on pack.
	if opts.ExecutionID != "" && len(opts.ExecutionID) > 14 && opts.ExecutionID[:14] == "artifact-pack-" {
		safeID := opts.ExecutionID[14:]
		f.files["/tmp/actqemu/artifact-up-"+safeID+".tar.gz"] = []byte("fake-tar-gz-bytes")
	}
	return &guestclient.ExecResult{PID: 1, ExitCode: 0}, nil
}
func (f *fakeGuest) Upload(_ context.Context, producer func(send func(*guestv1.FileChunk) error) error) (*guestv1.UploadResponse, error) {
	err := producer(func(c *guestv1.FileChunk) error {
		f.files[c.GetPath()] = append(f.files[c.GetPath()], c.GetData()...)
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

func TestValidateName(t *testing.T) {
	if err := ValidateName("build-output"); err != nil {
		t.Errorf("valid name rejected: %v", err)
	}
	for _, bad := range []string{"", "..", ".", "a/b", "a\\b", "bad\x00"} {
		if err := ValidateName(bad); err == nil {
			t.Errorf("expected error for invalid artifact name %q", bad)
		}
	}
}

func TestStoreUploadDownloadListDelete(t *testing.T) {
	store := NewStore(t.TempDir())
	fg := &fakeGuest{files: make(map[string][]byte)}

	info, err := store.Upload(context.Background(), fg, "/home/runner/work/repo", "dist-bin", []string{"dist/*.bin"}, 5)
	if err != nil {
		t.Fatalf("Upload failed: %v", err)
	}
	if info.Name != "dist-bin" || info.Size != int64(len("fake-tar-gz-bytes")) || info.RetentionDays != 5 {
		t.Errorf("unexpected artifact info: %+v", info)
	}

	list, err := store.List()
	if err != nil || len(list) != 1 || list[0].Name != "dist-bin" {
		t.Fatalf("List = (%+v, %v)", list, err)
	}

	n, err := store.Download(context.Background(), fg, "/home/runner/work/repo/dl", "dist-bin")
	if err != nil || n != 1 {
		t.Fatalf("Download single = (%d, %v)", n, err)
	}
	nAll, err := store.Download(context.Background(), fg, "/home/runner/work/repo/all", "")
	if err != nil || nAll != 1 {
		t.Fatalf("Download all = (%d, %v)", nAll, err)
	}

	if err := store.Delete("dist-bin"); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if _, err := store.Get("dist-bin"); err == nil {
		t.Error("expected Get after Delete to fail")
	}

	// Verify ErrNoFilesMatched when guest pack returns exit code 3.
	fgEmpty := &fakeGuest{files: make(map[string][]byte), exitCode: 3}
	if _, err := store.Upload(context.Background(), fgEmpty, "/home/runner/work/repo", "empty", []string{"missing/*"}, 0); !errors.Is(err, ErrNoFilesMatched) {
		t.Errorf("expected ErrNoFilesMatched, got %v", err)
	}
}
