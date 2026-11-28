package cache

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"testing"
)

func TestServerRESTv1Lifecycle(t *testing.T) {
	store := NewStore(t.TempDir())
	srv, err := NewServer(store)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()

	client := &http.Client{}
	authReq := func(method, rawURL string, body io.Reader) *http.Request {
		t.Helper()
		req, err := http.NewRequest(method, rawURL, body)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+srv.Token())
		return req
	}

	// 1. Unauthorized request must fail with 401.
	resp, err := client.Get(srv.LocalURL() + "_apis/artifactcache/cache?keys=go-v1&version=abc")
	if err != nil {
		t.Fatalf("unauthorized GET: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("got status %d, want 401", resp.StatusCode)
	}

	// 2. Miss returns 204.
	resp, err = client.Do(authReq(http.MethodGet, srv.LocalURL()+"_apis/artifactcache/cache?keys=go-v1&version=abc", nil))
	if err != nil {
		t.Fatalf("miss GET: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("miss status = %d, want 204", resp.StatusCode)
	}

	// 3. Reserve cache entry.
	reserveBody := bytes.NewBufferString(`{"key":"go-linux-abc","version":"v1hash","cacheSize":11}`)
	resp, err = client.Do(authReq(http.MethodPost, srv.LocalURL()+"_apis/artifactcache/caches", reserveBody))
	if err != nil {
		t.Fatalf("reserve POST: %v", err)
	}
	var reserveOut struct {
		CacheID int64 `json:"cacheId"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&reserveOut); err != nil {
		t.Fatalf("decode reserve: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated || reserveOut.CacheID <= 0 {
		t.Fatalf("reserve status=%d id=%d", resp.StatusCode, reserveOut.CacheID)
	}

	// 4. Upload two chunks via PATCH with Content-Range.
	chunk1 := authReq(http.MethodPatch, fmt.Sprintf("%s_apis/artifactcache/caches/%d", srv.LocalURL(), reserveOut.CacheID), bytes.NewBufferString("hello "))
	chunk1.Header.Set("Content-Range", "bytes 0-5/*")
	resp, err = client.Do(chunk1)
	if err != nil || resp.StatusCode != http.StatusNoContent {
		t.Fatalf("patch chunk1 err=%v status=%v", err, resp)
	}
	resp.Body.Close()

	chunk2 := authReq(http.MethodPatch, fmt.Sprintf("%s_apis/artifactcache/caches/%d", srv.LocalURL(), reserveOut.CacheID), bytes.NewBufferString("world"))
	chunk2.Header.Set("Content-Range", "bytes 6-10/*")
	resp, err = client.Do(chunk2)
	if err != nil || resp.StatusCode != http.StatusNoContent {
		t.Fatalf("patch chunk2 err=%v status=%v", err, resp)
	}
	resp.Body.Close()

	// 5. Commit cache entry.
	resp, err = client.Do(authReq(http.MethodPost, fmt.Sprintf("%s_apis/artifactcache/caches/%d", srv.LocalURL(), reserveOut.CacheID), bytes.NewBufferString(`{"size":11}`)))
	if err != nil || resp.StatusCode != http.StatusNoContent {
		t.Fatalf("commit err=%v status=%v", err, resp)
	}
	resp.Body.Close()

	// 6. Lookup with prefix fallback returns 200 and downloadable archive.
	resp, err = client.Do(authReq(http.MethodGet, srv.LocalURL()+"_apis/artifactcache/cache?keys=go-linux-miss,go-linux-&version=v1hash", nil))
	if err != nil {
		t.Fatalf("hit GET: %v", err)
	}
	var hitOut struct {
		CacheKey        string `json:"cacheKey"`
		ArchiveLocation string `json:"archiveLocation"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&hitOut); err != nil {
		t.Fatalf("decode hit: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || hitOut.CacheKey != "go-linux-abc" {
		t.Fatalf("unexpected hit: status=%d out=%+v", resp.StatusCode, hitOut)
	}

	dlResp, err := client.Get(hitOut.ArchiveLocation)
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	gotBytes, _ := io.ReadAll(dlResp.Body)
	dlResp.Body.Close()
	if string(gotBytes) != "hello world" {
		t.Fatalf("downloaded %q, want %q", string(gotBytes), "hello world")
	}
}

func TestServerTwirpV2LifecycleAndBlockUpload(t *testing.T) {
	store := NewStore(t.TempDir())
	srv, err := NewServer(store)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	defer srv.Close()

	client := &http.Client{}
	twirpPost := func(method string, payload any, out any) {
		t.Helper()
		b, _ := json.Marshal(payload)
		req, err := http.NewRequest(http.MethodPost, srv.LocalURL()+"twirp/github.actions.results.api.v1.CacheService/"+method, bytes.NewReader(b))
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+srv.Token())
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("twirp %s: %v", method, err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(resp.Body)
			t.Fatalf("twirp %s status=%d body=%s", method, resp.StatusCode, string(body))
		}
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatalf("decode %s: %v", method, err)
		}
	}

	// 1. Miss.
	var missResp struct {
		OK bool `json:"ok"`
	}
	twirpPost("GetCacheEntryDownloadURL", map[string]any{
		"key":     "setup-go-linux-123",
		"version": "ver-zst",
	}, &missResp)
	if missResp.OK {
		t.Fatal("expected cache miss")
	}

	// 2. CreateCacheEntry.
	var createResp struct {
		OK              bool   `json:"ok"`
		SignedUploadURL string `json:"signed_upload_url"`
	}
	twirpPost("CreateCacheEntry", map[string]any{
		"key":     "setup-go-linux-123",
		"version": "ver-zst",
	}, &createResp)
	if !createResp.OK || createResp.SignedUploadURL == "" {
		t.Fatalf("unexpected CreateCacheEntry: %+v", createResp)
	}

	// 3. Azure staged block upload (?comp=block + ?comp=blocklist).
	bid1 := base64.StdEncoding.EncodeToString([]byte("0001"))
	bid2 := base64.StdEncoding.EncodeToString([]byte("0002"))

	putBlock := func(bid, data string) {
		t.Helper()
		u := createResp.SignedUploadURL + "&comp=block&blockid=" + url.QueryEscape(bid)
		req, _ := http.NewRequest(http.MethodPut, u, bytes.NewBufferString(data))
		resp, err := client.Do(req)
		if err != nil || resp.StatusCode != http.StatusCreated {
			t.Fatalf("put block %s err=%v resp=%v", bid, err, resp)
		}
		resp.Body.Close()
	}
	putBlock(bid1, "go-mod-cache-")
	putBlock(bid2, "payload-data")

	blockListXML := fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?><BlockList><Latest>%s</Latest><Latest>%s</Latest></BlockList>`, bid1, bid2)
	req, _ := http.NewRequest(http.MethodPut, createResp.SignedUploadURL+"&comp=blocklist", bytes.NewBufferString(blockListXML))
	resp, err := client.Do(req)
	if err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("put blocklist err=%v resp=%v", err, resp)
	}
	resp.Body.Close()

	// 4. FinalizeCacheEntryUpload (with string size_bytes as protobuf JSON emits for int64).
	var finResp struct {
		OK      bool   `json:"ok"`
		EntryID string `json:"entry_id"`
	}
	twirpPost("FinalizeCacheEntryUpload", map[string]any{
		"key":        "setup-go-linux-123",
		"version":    "ver-zst",
		"size_bytes": "25",
	}, &finResp)
	if !finResp.OK || finResp.EntryID == "" {
		t.Fatalf("unexpected FinalizeCacheEntryUpload: %+v", finResp)
	}

	// 5. GetCacheEntryDownloadURL hit + download.
	var hitResp struct {
		OK                bool   `json:"ok"`
		SignedDownloadURL string `json:"signed_download_url"`
		MatchedKey        string `json:"matched_key"`
	}
	twirpPost("GetCacheEntryDownloadURL", map[string]any{
		"key":          "setup-go-linux-123",
		"restore_keys": []string{"setup-go-linux-"},
		"version":      "ver-zst",
	}, &hitResp)
	if !hitResp.OK || hitResp.MatchedKey != "setup-go-linux-123" || hitResp.SignedDownloadURL == "" {
		t.Fatalf("unexpected hit: %+v", hitResp)
	}

	dlResp, err := client.Get(hitResp.SignedDownloadURL)
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	got, _ := io.ReadAll(dlResp.Body)
	dlResp.Body.Close()
	if string(got) != "go-mod-cache-payload-data" {
		t.Fatalf("got %q, want %q", string(got), "go-mod-cache-payload-data")
	}

	// 6. Store List and Prune integrate cleanly with HTTP-saved entries.
	entries, err := store.List()
	if err != nil || len(entries) != 1 {
		t.Fatalf("store.List() = (%d, %v), want 1 entry", len(entries), err)
	}
	pruned, err := store.Prune()
	if err != nil || pruned != 1 {
		t.Fatalf("store.Prune() = (%d, %v), want 1", pruned, err)
	}
}

func TestServerMaxEntryBytesEnforcement(t *testing.T) {
	store := NewStore(t.TempDir())
	srv, err := NewServerWithOptions(store, ServerOptions{MaxEntryBytes: 10})
	if err != nil {
		t.Fatalf("NewServerWithOptions: %v", err)
	}
	defer srv.Close()

	client := &http.Client{}
	authReq := func(method, rawURL string, body io.Reader) *http.Request {
		req, _ := http.NewRequest(method, rawURL, body)
		req.Header.Set("Authorization", "Bearer "+srv.Token())
		return req
	}

	// REST v1: reject sparse Content-Range offset >= limit.
	resp, err := client.Do(authReq(http.MethodPost, srv.LocalURL()+"_apis/artifactcache/caches", bytes.NewBufferString(`{"key":"k1","version":"v1"}`)))
	if err != nil {
		t.Fatal(err)
	}
	var resv struct {
		CacheID int64 `json:"cacheId"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&resv)
	resp.Body.Close()

	sparseReq := authReq(http.MethodPatch, fmt.Sprintf("%s_apis/artifactcache/caches/%d", srv.LocalURL(), resv.CacheID), bytes.NewBufferString("x"))
	sparseReq.Header.Set("Content-Range", "bytes 100-100/*")
	resp, err = client.Do(sparseReq)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("sparse offset status = %d, want 413", resp.StatusCode)
	}

	// REST v1: reject oversize body (> 10 bytes).
	bigReq := authReq(http.MethodPatch, fmt.Sprintf("%s_apis/artifactcache/caches/%d", srv.LocalURL(), resv.CacheID), bytes.NewBufferString("0123456789EXTRA"))
	bigReq.Header.Set("Content-Range", "bytes 0-14/*")
	resp, err = client.Do(bigReq)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize patch status = %d, want 413", resp.StatusCode)
	}

	// Twirp v2: reject oversize single-shot PUT (> 10 bytes).
	createReq := authReq(http.MethodPost, srv.LocalURL()+"twirp/github.actions.results.api.v1.CacheService/CreateCacheEntry", bytes.NewBufferString(`{"key":"k2","version":"v2"}`))
	resp, err = client.Do(createReq)
	if err != nil {
		t.Fatal(err)
	}
	var cResp struct {
		SignedUploadURL string `json:"signed_upload_url"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&cResp)
	resp.Body.Close()

	putReq, _ := http.NewRequest(http.MethodPut, cResp.SignedUploadURL, bytes.NewBufferString("0123456789EXTRA"))
	resp, err = client.Do(putReq)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversize put status = %d, want 413", resp.StatusCode)
	}
}

func TestScopedStoreIsolation(t *testing.T) {
	root := t.TempDir()
	storeA := NewScopedStore(root, "/repos/project-a")
	storeB := NewScopedStore(root, "/repos/project-b")

	tmp := t.TempDir() + "/payload.bin"
	if err := os.WriteFile(tmp, []byte("secret-cache-a"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := storeA.PutFile("shared-key", "v1", tmp); err != nil {
		t.Fatalf("PutFile: %v", err)
	}

	if _, _, found := storeB.LookupWithVersion("shared-key", nil, "v1"); found {
		t.Fatal("storeB must not see cache entries belonging to storeA")
	}

	rootStore := NewStore(root)
	all, err := rootStore.List()
	if err != nil || len(all) != 1 {
		t.Fatalf("rootStore.List() = (%d, %v), want 1", len(all), err)
	}
	pruned, err := rootStore.Prune()
	if err != nil || pruned != 1 {
		t.Fatalf("rootStore.Prune() = (%d, %v), want 1", pruned, err)
	}
}
