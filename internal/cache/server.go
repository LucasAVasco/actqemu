package cache

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// qemuUserHostIP is the host loopback address exposed to QEMU guests under `-netdev user`.
const qemuUserHostIP = "10.0.2.2"

// DefaultMaxEntryBytes is the default maximum size of a single cached archive (2 GiB).
const DefaultMaxEntryBytes int64 = 2 * 1024 * 1024 * 1024

// ServerOptions configures the local HTTP cache server.
type ServerOptions struct {
	// MaxEntryBytes limits the maximum size of any single cache entry upload.
	// A negative value uses DefaultMaxEntryBytes; 0 disables the limit.
	MaxEntryBytes int64
}

type uploadSession struct {
	id         string
	key        string
	version    string
	filePath   string
	blocks     map[string]string
	blockBytes int64
	totalBytes int64
}

// Server exposes a local GitHub Actions Cache HTTP service (supporting both legacy REST v1
// and Twirp v2 + Azure Blob block uploads) backed by Store. It binds strictly to 127.0.0.1.
type Server struct {
	store         *Store
	token         string
	maxEntryBytes int64
	listener      net.Listener
	httpSrv       *http.Server
	tempDir       string

	mu         sync.Mutex
	nextID     int64
	sessions   map[string]*uploadSession
	v2ByKeyVer map[string]string
}

// NewServer starts a local HTTP cache server on an ephemeral loopback port with DefaultMaxEntryBytes.
func NewServer(store *Store) (*Server, error) {
	return NewServerWithOptions(store, ServerOptions{MaxEntryBytes: DefaultMaxEntryBytes})
}

// NewServerWithOptions starts a local HTTP cache server with custom options.
func NewServerWithOptions(store *Store, opts ServerOptions) (*Server, error) {
	if store == nil {
		return nil, fmt.Errorf("cache store must not be nil")
	}
	maxBytes := opts.MaxEntryBytes
	if maxBytes < 0 {
		maxBytes = DefaultMaxEntryBytes
	}

	var tokBytes [16]byte
	if _, err := rand.Read(tokBytes[:]); err != nil {
		return nil, fmt.Errorf("generating cache server token: %w", err)
	}
	token := hex.EncodeToString(tokBytes[:])

	tempDir, err := os.MkdirTemp("", "actqemu-cache-srv-*")
	if err != nil {
		return nil, fmt.Errorf("creating cache server temp dir: %w", err)
	}
	_ = os.Chmod(tempDir, 0o700)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = os.RemoveAll(tempDir)
		return nil, fmt.Errorf("listening on loopback: %w", err)
	}

	s := &Server{
		store:         store,
		token:         token,
		maxEntryBytes: maxBytes,
		listener:      ln,
		tempDir:       tempDir,
		sessions:      make(map[string]*uploadSession),
		v2ByKeyVer:    make(map[string]string),
	}

	mux := http.NewServeMux()
	// Legacy REST v1 endpoints (@actions/cache v2/v3)
	mux.HandleFunc("/_apis/artifactcache/cache", s.handleV1Lookup)
	mux.HandleFunc("/_apis/artifactcache/caches", s.handleV1Reserve)
	mux.HandleFunc("/_apis/artifactcache/caches/", s.handleV1UploadOrCommit)
	// Twirp v2 endpoints (@actions/cache v4+)
	mux.HandleFunc("/twirp/github.actions.results.api.v1.CacheService/GetCacheEntryDownloadURL", s.handleV2GetDownloadURL)
	mux.HandleFunc("/twirp/github.actions.results.api.v1.CacheService/CreateCacheEntry", s.handleV2CreateEntry)
	mux.HandleFunc("/twirp/github.actions.results.api.v1.CacheService/FinalizeCacheEntryUpload", s.handleV2FinalizeEntry)
	// Signed blob upload & download endpoints
	mux.HandleFunc("/cache/upload/", s.handleBlobUpload)
	mux.HandleFunc("/cache/download/", s.handleDownload)

	s.httpSrv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 30 * time.Second,
	}

	go func() {
		_ = s.httpSrv.Serve(ln)
	}()

	return s, nil
}

// Port returns the ephemeral TCP port the server is listening on.
func (s *Server) Port() int {
	return s.listener.Addr().(*net.TCPAddr).Port
}

// LocalURL returns the loopback base URL (with trailing slash) for host access and tests.
func (s *Server) LocalURL() string {
	return fmt.Sprintf("http://127.0.0.1:%d/", s.Port())
}

// GuestURL returns the base URL (with trailing slash) reachable from inside QEMU user-mode VMs.
func (s *Server) GuestURL() string {
	return fmt.Sprintf("http://%s:%d/", qemuUserHostIP, s.Port())
}

// Token returns the per-run bearer token expected in ACTIONS_RUNTIME_TOKEN.
func (s *Server) Token() string {
	return s.token
}

// Close shuts down the HTTP server and cleans up any uncommitted temporary uploads.
func (s *Server) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := s.httpSrv.Shutdown(ctx)
	_ = os.RemoveAll(s.tempDir)
	return err
}

func (s *Server) checkBearer(r *http.Request) bool {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if !strings.HasPrefix(auth, "Bearer ") {
		return false
	}
	got := strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
	return subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) == 1
}

func (s *Server) checkSigned(r *http.Request) bool {
	if s.checkBearer(r) {
		return true
	}
	got := r.URL.Query().Get("sig")
	return subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) == 1
}

func (s *Server) newSessionLocked(key, version string) *uploadSession {
	s.nextID++
	id := strconv.FormatInt(s.nextID, 10)
	sess := &uploadSession{
		id:       id,
		key:      key,
		version:  version,
		filePath: filepath.Join(s.tempDir, "upload-"+id+".bin"),
		blocks:   make(map[string]string),
	}
	s.sessions[id] = sess
	return sess
}

func (s *Server) cleanupSessionLocked(sess *uploadSession) {
	if sess == nil {
		return
	}
	_ = os.Remove(sess.filePath)
	for _, bp := range sess.blocks {
		_ = os.Remove(bp)
	}
	delete(s.sessions, sess.id)
}

func (s *Server) downloadURL(r *http.Request, hash string) string {
	return fmt.Sprintf("http://%s/cache/download/%s?sig=%s", r.Host, url.PathEscape(hash), url.QueryEscape(s.token))
}

func (s *Server) uploadURL(r *http.Request, id string) string {
	return fmt.Sprintf("http://%s/cache/upload/%s?sig=%s", r.Host, url.PathEscape(id), url.QueryEscape(s.token))
}

// --- Legacy REST v1 handlers ---

func (s *Server) handleV1Lookup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.checkBearer(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	rawKeys := r.URL.Query().Get("keys")
	version := r.URL.Query().Get("version")
	parts := strings.Split(rawKeys, ",")
	var keys []string
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			keys = append(keys, trimmed)
		}
	}
	if len(keys) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	entry, _, found := s.store.LookupWithVersion(keys[0], keys[1:], version)
	if !found {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"cacheKey":        entry.Key,
		"scope":           "local",
		"archiveLocation": s.downloadURL(r, entry.Hash),
	})
}

func (s *Server) handleV1Reserve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.checkBearer(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	var req struct {
		Key     string `json:"key"`
		Version string `json:"version"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}

	s.mu.Lock()
	sess := s.newSessionLocked(req.Key, req.Version)
	idNum, _ := strconv.ParseInt(sess.id, 10, 64)
	s.mu.Unlock()

	writeJSON(w, http.StatusCreated, map[string]any{
		"cacheId": idNum,
	})
}

func (s *Server) handleV1UploadOrCommit(w http.ResponseWriter, r *http.Request) {
	if !s.checkBearer(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/_apis/artifactcache/caches/")
	if id == "" || strings.Contains(id, "/") {
		http.NotFound(w, r)
		return
	}

	switch r.Method {
	case http.MethodPatch:
		s.mu.Lock()
		sess, ok := s.sessions[id]
		s.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}

		offset, hasRange := parseContentRangeStart(r.Header.Get("Content-Range"))
		if s.maxEntryBytes > 0 && hasRange && offset >= s.maxEntryBytes {
			http.Error(w, "cache entry exceeds maximum allowed size", http.StatusRequestEntityTooLarge)
			return
		}
		f, err := os.OpenFile(sess.filePath, os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		var startPos int64
		if hasRange {
			startPos = offset
			if _, err := f.Seek(offset, io.SeekStart); err != nil {
				_ = f.Close()
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		} else {
			pos, err := f.Seek(0, io.SeekEnd)
			if err != nil {
				_ = f.Close()
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			startPos = pos
		}
		var reader io.Reader = r.Body
		var allowed int64
		if s.maxEntryBytes > 0 {
			allowed = s.maxEntryBytes - startPos
			if allowed <= 0 {
				_ = f.Close()
				http.Error(w, "cache entry exceeds maximum allowed size", http.StatusRequestEntityTooLarge)
				return
			}
			reader = io.LimitReader(r.Body, allowed+1)
		}
		n, copyErr := io.Copy(f, reader)
		closeErr := f.Close()
		if copyErr != nil || closeErr != nil {
			http.Error(w, "writing chunk failed", http.StatusInternalServerError)
			return
		}
		if s.maxEntryBytes > 0 && n > allowed {
			http.Error(w, "cache entry exceeds maximum allowed size", http.StatusRequestEntityTooLarge)
			return
		}
		s.mu.Lock()
		if startPos+n > sess.totalBytes {
			sess.totalBytes = startPos + n
		}
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)

	case http.MethodPost:
		s.mu.Lock()
		sess, ok := s.sessions[id]
		s.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		if _, err := s.store.PutFile(sess.key, sess.version, sess.filePath); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		s.mu.Lock()
		s.cleanupSessionLocked(sess)
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)

	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// --- Twirp v2 handlers (@actions/cache v4+) ---

func (s *Server) handleV2GetDownloadURL(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.checkBearer(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	var req struct {
		Key         string   `json:"key"`
		RestoreKeys []string `json:"restore_keys"`
		Version     string   `json:"version"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}

	entry, _, found := s.store.LookupWithVersion(req.Key, req.RestoreKeys, req.Version)
	if !found {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok": false,
		})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                  true,
		"signed_download_url": s.downloadURL(r, entry.Hash),
		"matched_key":         entry.Key,
	})
}

func (s *Server) handleV2CreateEntry(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.checkBearer(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	var req struct {
		Key     string `json:"key"`
		Version string `json:"version"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}

	s.mu.Lock()
	sess := s.newSessionLocked(req.Key, req.Version)
	s.v2ByKeyVer[req.Key+"\x00"+req.Version] = sess.id
	s.mu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                true,
		"signed_upload_url": s.uploadURL(r, sess.id),
	})
}

func (s *Server) handleV2FinalizeEntry(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.checkBearer(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	var req struct {
		Key       string          `json:"key"`
		Version   string          `json:"version"`
		SizeBytes json.RawMessage `json:"size_bytes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}

	kv := req.Key + "\x00" + req.Version
	s.mu.Lock()
	id, ok := s.v2ByKeyVer[kv]
	var sess *uploadSession
	if ok {
		sess = s.sessions[id]
		delete(s.v2ByKeyVer, kv)
	}
	s.mu.Unlock()

	if sess == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok": false,
		})
		return
	}

	if _, err := s.store.PutFile(sess.key, sess.version, sess.filePath); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	entryID := sess.id
	s.mu.Lock()
	s.cleanupSessionLocked(sess)
	s.mu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"entry_id": entryID,
	})
}

// --- Azure Blob-compatible signed upload handler ---

func (s *Server) handleBlobUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.checkSigned(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	id := strings.TrimPrefix(r.URL.Path, "/cache/upload/")
	s.mu.Lock()
	sess, ok := s.sessions[id]
	s.mu.Unlock()
	if !ok {
		http.NotFound(w, r)
		return
	}

	comp := strings.ToLower(r.URL.Query().Get("comp"))
	switch comp {
	case "":
		// Single-shot PUT upload.
		f, err := os.OpenFile(sess.filePath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		var reader io.Reader = r.Body
		if s.maxEntryBytes > 0 {
			reader = io.LimitReader(r.Body, s.maxEntryBytes+1)
		}
		n, copyErr := io.Copy(f, reader)
		closeErr := f.Close()
		if copyErr != nil || closeErr != nil {
			http.Error(w, "upload failed", http.StatusInternalServerError)
			return
		}
		if s.maxEntryBytes > 0 && n > s.maxEntryBytes {
			_ = os.Remove(sess.filePath)
			http.Error(w, "cache entry exceeds maximum allowed size", http.StatusRequestEntityTooLarge)
			return
		}
		writeAzureCreated(w, id)

	case "block":
		blockID := r.URL.Query().Get("blockid")
		if blockID == "" {
			http.Error(w, "missing blockid", http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		curBlockBytes := sess.blockBytes
		s.mu.Unlock()
		if s.maxEntryBytes > 0 && curBlockBytes >= s.maxEntryBytes {
			http.Error(w, "cache entry exceeds maximum allowed size", http.StatusRequestEntityTooLarge)
			return
		}
		blockPath := filepath.Join(s.tempDir, fmt.Sprintf("block-%s-%s.bin", id, hashKey(blockID)))
		f, err := os.OpenFile(blockPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		var reader io.Reader = r.Body
		var allowed int64
		if s.maxEntryBytes > 0 {
			allowed = s.maxEntryBytes - curBlockBytes
			reader = io.LimitReader(r.Body, allowed+1)
		}
		n, copyErr := io.Copy(f, reader)
		closeErr := f.Close()
		if copyErr != nil || closeErr != nil {
			_ = os.Remove(blockPath)
			http.Error(w, "block upload failed", http.StatusInternalServerError)
			return
		}
		if s.maxEntryBytes > 0 && n > allowed {
			_ = os.Remove(blockPath)
			http.Error(w, "cache entry exceeds maximum allowed size", http.StatusRequestEntityTooLarge)
			return
		}
		s.mu.Lock()
		sess.blocks[blockID] = blockPath
		sess.blockBytes += n
		s.mu.Unlock()
		writeAzureCreated(w, id)

	case "blocklist":
		blockIDs, err := parseBlockListXML(r.Body)
		if err != nil {
			http.Error(w, fmt.Sprintf("invalid blocklist XML: %v", err), http.StatusBadRequest)
			return
		}
		out, err := os.OpenFile(sess.filePath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		s.mu.Lock()
		paths := make([]string, 0, len(blockIDs))
		for _, bid := range blockIDs {
			bp, exists := sess.blocks[bid]
			if !exists {
				s.mu.Unlock()
				_ = out.Close()
				http.Error(w, fmt.Sprintf("unknown blockid %q", bid), http.StatusBadRequest)
				return
			}
			paths = append(paths, bp)
		}
		s.mu.Unlock()

		var written int64
		for _, bp := range paths {
			bf, err := os.Open(bp)
			if err != nil {
				_ = out.Close()
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			n, copyErr := io.Copy(out, bf)
			_ = bf.Close()
			if copyErr != nil {
				_ = out.Close()
				http.Error(w, copyErr.Error(), http.StatusInternalServerError)
				return
			}
			written += n
			if s.maxEntryBytes > 0 && written > s.maxEntryBytes {
				_ = out.Close()
				_ = os.Remove(sess.filePath)
				http.Error(w, "cache entry exceeds maximum allowed size", http.StatusRequestEntityTooLarge)
				return
			}
		}
		if err := out.Close(); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeAzureCreated(w, id)

	default:
		http.Error(w, "unsupported comp parameter", http.StatusBadRequest)
	}
}

func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.checkSigned(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	hash := strings.TrimPrefix(r.URL.Path, "/cache/download/")
	entry, ok := s.store.GetByHash(hash)
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeFile(w, r, entry.ArchivePath)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeAzureCreated(w http.ResponseWriter, reqID string) {
	w.Header().Set("x-ms-request-id", reqID)
	w.Header().Set("x-ms-version", "2020-04-08")
	w.Header().Set("ETag", fmt.Sprintf("%q", reqID))
	w.WriteHeader(http.StatusCreated)
}

func parseContentRangeStart(header string) (int64, bool) {
	// Format: "bytes <start>-<end>/*"
	h := strings.TrimSpace(header)
	if !strings.HasPrefix(strings.ToLower(h), "bytes ") {
		return 0, false
	}
	rest := strings.TrimSpace(h[6:])
	dash := strings.IndexByte(rest, '-')
	if dash <= 0 {
		return 0, false
	}
	start, err := strconv.ParseInt(strings.TrimSpace(rest[:dash]), 10, 64)
	if err != nil || start < 0 {
		return 0, false
	}
	return start, true
}

func parseBlockListXML(r io.Reader) ([]string, error) {
	dec := xml.NewDecoder(r)
	var ids []string
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch se.Name.Local {
		case "Latest", "Uncommitted", "Committed":
			var val string
			if err := dec.DecodeElement(&val, &se); err != nil {
				return nil, err
			}
			ids = append(ids, strings.TrimSpace(val))
		}
	}
	return ids, nil
}
