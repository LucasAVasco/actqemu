package cache

import (
	"context"
	"testing"
	"time"

	guestclient "github.com/LucasAVAsco/actqemu/internal/guest/client"
	guestv1 "github.com/LucasAVAsco/actqemu/proto/guest/v1"
)

type fakeGuest struct {
	files map[string][]byte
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
	if len(opts.ExecutionID) > 11 && opts.ExecutionID[:11] == "cache-save-" {
		h := opts.ExecutionID[11:]
		f.files["/tmp/actqemu/cache-save-"+h+".tar.gz"] = []byte("cached-archive-data")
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

func TestCacheSaveLookupRestoreInvalidatePrune(t *testing.T) {
	store := NewStore(t.TempDir())
	fg := &fakeGuest{files: make(map[string][]byte)}

	// Miss initially
	if _, _, found := store.Lookup("go-linux-v1", nil); found {
		t.Fatal("expected cache miss on empty store")
	}

	// Save two keys with same prefix
	if _, err := store.Save(context.Background(), fg, "/home/runner/work/repo", "go-linux-aaa", []string{".cache"}); err != nil {
		t.Fatalf("Save 1 failed: %v", err)
	}
	time.Sleep(15 * time.Millisecond)
	if _, err := store.Save(context.Background(), fg, "/home/runner/work/repo", "go-linux-bbb", []string{".cache"}); err != nil {
		t.Fatalf("Save 2 failed: %v", err)
	}

	// Exact hit
	entry, exact, found := store.Lookup("go-linux-aaa", []string{"go-linux-"})
	if !found || !exact || entry.Key != "go-linux-aaa" {
		t.Fatalf("exact Lookup = (%+v, exact=%v, found=%v)", entry, exact, found)
	}

	// Restore-keys prefix fallback picks newest ("go-linux-bbb")
	entry, exact, found = store.Lookup("go-linux-ccc", []string{"go-linux-"})
	if !found || exact || entry.Key != "go-linux-bbb" {
		t.Fatalf("prefix Lookup = (%+v, exact=%v, found=%v), want go-linux-bbb", entry, exact, found)
	}

	// Restore into guest
	if err := store.Restore(context.Background(), fg, "/home/runner/work/repo", entry); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	// Invalidate & Prune
	if err := store.Invalidate("go-linux-aaa"); err != nil {
		t.Fatalf("Invalidate failed: %v", err)
	}
	pruned, err := store.Prune()
	if err != nil || pruned != 1 {
		t.Fatalf("Prune = (%d, %v), want (1, nil)", pruned, err)
	}
}
