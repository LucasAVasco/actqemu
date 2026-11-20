package resolver

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestParseRef(t *testing.T) {
	local, err := ParseRef("./.github/actions/build")
	if err != nil || local.Kind != KindLocal || local.LocalPath != ".github/actions/build" {
		t.Fatalf("ParseRef local = (%+v, %v)", local, err)
	}

	remote, err := ParseRef("actions/checkout@v4")
	if err != nil || remote.Kind != KindRemote || remote.Owner != "actions" || remote.Repo != "checkout" || remote.Ref != "v4" || remote.Repository() != "actions/checkout" {
		t.Fatalf("ParseRef remote = (%+v, %v)", remote, err)
	}

	sub, err := ParseRef("owner/repo/sub/dir@deadbeef")
	if err != nil || sub.Subpath != "sub/dir" || sub.Ref != "deadbeef" {
		t.Fatalf("ParseRef subpath = (%+v, %v)", sub, err)
	}

	dk, err := ParseRef("docker://alpine:3.20")
	if err != nil || dk.Kind != KindDocker || dk.Image != "alpine:3.20" {
		t.Fatalf("ParseRef docker = (%+v, %v)", dk, err)
	}

	badRefs := []string{
		"",
		"./../escape",
		"actions/checkout",
		"actions/checkout@",
		"onlyone@v1",
		"owner/repo/../bad@v1",
		"docker://",
	}
	for _, r := range badRefs {
		if _, err := ParseRef(r); err == nil {
			t.Errorf("ParseRef(%q) succeeded, expected error", r)
		}
	}
}

func TestResolveLocalAndRemoteWithCache(t *testing.T) {
	// 1. Local action resolution
	ws := t.TempDir()
	actDir := filepath.Join(ws, "my-act")
	if err := os.MkdirAll(actDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(actDir, "action.yml"), []byte("runs:\n  using: node20\n  main: index.js\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cacheDir := t.TempDir()
	res := New(cacheDir, nil)
	resolved, err := res.Resolve(context.Background(), ws, "./my-act")
	if err != nil {
		t.Fatalf("Resolve local failed: %v", err)
	}
	if resolved.Metadata.Runs.Main != "index.js" {
		t.Errorf("unexpected metadata: %+v", resolved.Metadata)
	}

	// 2. Remote action download + cache hit on second call
	tarBytes := buildTestTarGz(t, map[string]string{
		"owner-repo-abc123/sub/action.yml": "runs:\n  using: node20\n  main: main.js\n",
		"owner-repo-abc123/sub/main.js":    "console.log('ok');\n",
	})

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path != "/repos/owner/repo/tarball/v1" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(tarBytes)
	}))
	defer srv.Close()

	res.BaseURL = srv.URL
	r1, err := res.Resolve(context.Background(), ws, "owner/repo/sub@v1")
	if err != nil {
		t.Fatalf("Resolve remote 1 failed: %v", err)
	}
	if r1.Metadata.Runs.Main != "main.js" {
		t.Errorf("unexpected remote metadata: %+v", r1.Metadata)
	}

	// Second call must use cache without hitting HTTP server again.
	r2, err := res.Resolve(context.Background(), ws, "owner/repo/sub@v1")
	if err != nil {
		t.Fatalf("Resolve remote 2 failed: %v", err)
	}
	if r2.LocalDir != r1.LocalDir {
		t.Errorf("expected same cached dir")
	}
	if hits.Load() != 1 {
		t.Errorf("expected 1 HTTP download (cache hit on second resolve), got %d", hits.Load())
	}
}

func TestExtractTarGzSecurity(t *testing.T) {
	// Reject path traversal
	traversalTar := buildTestTarGz(t, map[string]string{
		"top/../../evil.txt": "pwned",
	})
	if err := ExtractTarGz(bytes.NewReader(traversalTar), t.TempDir()); err == nil {
		t.Error("expected path traversal tar to be rejected")
	}

	// Reject absolute path
	absTar := buildTestTarGz(t, map[string]string{
		"/etc/passwd": "pwned",
	})
	if err := ExtractTarGz(bytes.NewReader(absTar), t.TempDir()); err == nil {
		t.Error("expected absolute path tar to be rejected")
	}

	// Reject escaping symlink
	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gzw)
	_ = tw.WriteHeader(&tar.Header{
		Name:     "top/badlink",
		Typeflag: tar.TypeSymlink,
		Linkname: "../../../etc/passwd",
	})
	_ = tw.Close()
	_ = gzw.Close()
	if err := ExtractTarGz(bytes.NewReader(buf.Bytes()), t.TempDir()); err == nil {
		t.Error("expected escaping symlink tar to be rejected")
	}
}

func buildTestTarGz(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gzw)
	for name, content := range files {
		if err := tw.WriteHeader(&tar.Header{
			Name:     name,
			Mode:     0o644,
			Size:     int64(len(content)),
			Typeflag: tar.TypeReg,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gzw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
