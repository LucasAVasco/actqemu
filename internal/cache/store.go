package cache

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	guestclient "github.com/LucasAVAsco/actqemu/internal/guest/client"
	guestv1 "github.com/LucasAVAsco/actqemu/proto/guest/v1"
)

const transferChunkSize = 256 * 1024

// Entry represents a single cached archive stored on the host.
type Entry struct {
	Key         string    `json:"key"`
	Version     string    `json:"version,omitempty"`
	Hash        string    `json:"hash"`
	ArchivePath string    `json:"archive_path"`
	Size        int64     `json:"size"`
	CreatedAt   time.Time `json:"created_at"`
}

// Store manages persistent local workflow caches compatible with actions/cache semantics.
type Store struct {
	RootDir string
}

// NewStore creates a persistent Cache Store backed by rootDir.
func NewStore(rootDir string) *Store {
	return &Store{RootDir: rootDir}
}

// Lookup searches for an exact match on key, then falls back to prefix matching
// each prefix in restoreKeys in order (selecting the most recently created entry).
// Returns (entry, exactHit, found).
func (s *Store) Lookup(key string, restoreKeys []string) (*Entry, bool, bool) {
	return s.LookupWithVersion(key, restoreKeys, "")
}

// LookupWithVersion behaves like Lookup, additionally filtering by cache version when non-empty.
func (s *Store) LookupWithVersion(key string, restoreKeys []string, version string) (*Entry, bool, bool) {
	entries, err := s.List()
	if err != nil || len(entries) == 0 {
		return nil, false, false
	}

	versionMatches := func(entryVersion string) bool {
		return version == "" || entryVersion == version
	}

	// Exact match first.
	for i := range entries {
		if entries[i].Key == key && versionMatches(entries[i].Version) {
			cp := entries[i]
			return &cp, true, true
		}
	}

	// Prefix fallback across restore-keys in order (entries are sorted newest-first).
	for _, rawPrefix := range restoreKeys {
		prefix := strings.TrimSpace(rawPrefix)
		if prefix == "" {
			continue
		}
		for i := range entries {
			if strings.HasPrefix(entries[i].Key, prefix) && versionMatches(entries[i].Version) {
				cp := entries[i]
				return &cp, false, true
			}
		}
	}

	return nil, false, false
}

// PutFile stores an already-created archive file on the host under (key, version).
func (s *Store) PutFile(key, version, srcPath string) (*Entry, error) {
	if strings.TrimSpace(key) == "" {
		return nil, fmt.Errorf("cache key must not be empty")
	}
	if err := os.MkdirAll(s.RootDir, 0o755); err != nil {
		return nil, fmt.Errorf("creating cache store dir: %w", err)
	}

	h := hashKeyVersion(key, version)
	destPath := filepath.Join(s.RootDir, h+".cache")

	tmpFile, err := os.CreateTemp(s.RootDir, ".cache-*.bin")
	if err != nil {
		return nil, err
	}
	tmpPath := tmpFile.Name()

	src, err := os.Open(srcPath)
	if err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return nil, err
	}
	totalBytes, copyErr := io.Copy(tmpFile, src)
	_ = src.Close()
	closeErr := tmpFile.Close()
	if copyErr != nil {
		_ = os.Remove(tmpPath)
		return nil, copyErr
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return nil, closeErr
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		_ = os.Remove(tmpPath)
		return nil, err
	}

	entry := &Entry{
		Key:         key,
		Version:     version,
		Hash:        h,
		ArchivePath: destPath,
		Size:        totalBytes,
		CreatedAt:   time.Now().UTC(),
	}
	metaBytes, err := json.MarshalIndent(entry, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(s.RootDir, h+".meta.json"), metaBytes, 0o644); err != nil {
		return nil, err
	}
	return entry, nil
}

// GetByHash loads a cached entry by its hash identifier.
func (s *Store) GetByHash(hash string) (*Entry, bool) {
	if hash == "" || filepath.Base(hash) != hash || strings.ContainsAny(hash, "/\\") {
		return nil, false
	}
	data, err := os.ReadFile(filepath.Join(s.RootDir, hash+".meta.json"))
	if err != nil {
		return nil, false
	}
	var entry Entry
	if err := json.Unmarshal(data, &entry); err != nil {
		return nil, false
	}
	if entry.ArchivePath == "" {
		return nil, false
	}
	if _, err := os.Stat(entry.ArchivePath); err != nil {
		return nil, false
	}
	return &entry, true
}

// Save archives the specified paths from guestWorkspace inside the VM and saves them under key.
func (s *Store) Save(ctx context.Context, client guestclient.Client, guestWorkspace, key string, paths []string) (*Entry, error) {
	if strings.TrimSpace(key) == "" {
		return nil, fmt.Errorf("cache key must not be empty")
	}
	if len(paths) == 0 {
		return nil, fmt.Errorf("at least one cache path is required")
	}
	if err := os.MkdirAll(s.RootDir, 0o755); err != nil {
		return nil, fmt.Errorf("creating cache store dir: %w", err)
	}

	h := hashKey(key)
	guestTar := fmt.Sprintf("/tmp/actqemu/cache-save-%s.tar.gz", h)

	var script bytes.Buffer
	script.WriteString("set -e\nMATCHES=()\n")
	for _, raw := range paths {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		// Expand leading ~ inside guest shell.
		if strings.HasPrefix(p, "~/") {
			p = "$HOME/" + strings.TrimPrefix(p, "~/")
		}
		script.WriteString(fmt.Sprintf("if [ -e \"%s\" ]; then MATCHES+=(\"%s\"); fi\n", p, p))
	}
	script.WriteString("if [ ${#MATCHES[@]} -eq 0 ]; then\n  echo 'no cache paths exist to save' >&2\n  exit 1\nfi\n")
	script.WriteString(fmt.Sprintf("tar -czf %q \"${MATCHES[@]}\"\n", guestTar))

	var stderr bytes.Buffer
	res, err := client.Execute(ctx, guestclient.ExecOptions{
		ExecutionID: "cache-save-" + h,
		Executable:  "bash",
		Args:        []string{"-c", script.String()},
		WorkingDir:  guestWorkspace,
		Stderr:      &stderr,
	})
	if err != nil {
		return nil, fmt.Errorf("packing cache %q in guest: %w", key, err)
	}
	if res.ExitCode != 0 {
		return nil, fmt.Errorf("packing cache %q failed (exit %d): %s", key, res.ExitCode, strings.TrimSpace(stderr.String()))
	}

	destTar := filepath.Join(s.RootDir, h+".tar.gz")
	tmpFile, err := os.CreateTemp(s.RootDir, ".cache-*.tar.gz")
	if err != nil {
		return nil, err
	}
	tmpPath := tmpFile.Name()
	var totalBytes int64
	dlErr := client.Download(ctx, guestTar, func(chunk *guestv1.FileChunk) error {
		if len(chunk.GetData()) > 0 {
			n, wErr := tmpFile.Write(chunk.GetData())
			totalBytes += int64(n)
			return wErr
		}
		return nil
	})
	closeErr := tmpFile.Close()
	if dlErr != nil {
		_ = os.Remove(tmpPath)
		return nil, fmt.Errorf("downloading cache %q from guest: %w", key, dlErr)
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return nil, closeErr
	}
	if err := os.Rename(tmpPath, destTar); err != nil {
		_ = os.Remove(tmpPath)
		return nil, err
	}

	entry := &Entry{
		Key:         key,
		Hash:        h,
		ArchivePath: destTar,
		Size:        totalBytes,
		CreatedAt:   time.Now().UTC(),
	}
	metaBytes, err := json.MarshalIndent(entry, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(s.RootDir, h+".meta.json"), metaBytes, 0o644); err != nil {
		return nil, err
	}
	return entry, nil
}

// Restore uploads a cached entry into the guest VM and extracts it relative to guestWorkspace.
func (s *Store) Restore(ctx context.Context, client guestclient.Client, guestWorkspace string, entry *Entry) error {
	guestTar := fmt.Sprintf("/tmp/actqemu/cache-restore-%s.tar.gz", entry.Hash)

	f, err := os.Open(entry.ArchivePath)
	if err != nil {
		return fmt.Errorf("opening cache archive %q: %w", entry.ArchivePath, err)
	}
	defer f.Close()

	_, err = client.Upload(ctx, func(send func(*guestv1.FileChunk) error) error {
		buf := make([]byte, transferChunkSize)
		var offset int64
		for {
			n, rErr := f.Read(buf)
			isEOF := errors.Is(rErr, io.EOF)
			if rErr != nil && !isEOF {
				return rErr
			}
			if n > 0 || isEOF {
				chunk := make([]byte, n)
				copy(chunk, buf[:n])
				if err := send(&guestv1.FileChunk{
					Path:   guestTar,
					Mode:   0o644,
					Offset: offset,
					Data:   chunk,
					Eof:    isEOF,
				}); err != nil {
					return err
				}
				offset += int64(n)
			}
			if isEOF {
				return nil
			}
		}
	})
	if err != nil {
		return fmt.Errorf("uploading cache archive to guest: %w", err)
	}

	cmd := fmt.Sprintf("tar --no-same-owner -xzf %q -C %q && rm -f %q", guestTar, guestWorkspace, guestTar)
	var stderr bytes.Buffer
	res, err := client.Execute(ctx, guestclient.ExecOptions{
		ExecutionID: "cache-restore-" + entry.Hash,
		Executable:  "bash",
		Args:        []string{"-ec", cmd},
		WorkingDir:  guestWorkspace,
		Stderr:      &stderr,
	})
	if err != nil {
		return fmt.Errorf("extracting cache %q in guest: %w", entry.Key, err)
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("extracting cache %q failed (exit %d): %s", entry.Key, res.ExitCode, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// List returns all cached entries sorted newest-first.
func (s *Store) List() ([]Entry, error) {
	entries, err := os.ReadDir(s.RootDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out []Entry
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".meta.json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(s.RootDir, e.Name()))
		if err != nil {
			continue
		}
		var entry Entry
		if err := json.Unmarshal(data, &entry); err == nil {
			out = append(out, entry)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out, nil
}

// Invalidate removes a cached entry by exact key.
func (s *Store) Invalidate(key string) error {
	h := hashKey(key)
	_ = os.Remove(filepath.Join(s.RootDir, h+".tar.gz"))
	_ = os.Remove(filepath.Join(s.RootDir, h+".cache"))
	err := os.Remove(filepath.Join(s.RootDir, h+".meta.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// Prune removes all cached entries from RootDir and returns the number removed.
func (s *Store) Prune() (int, error) {
	all, err := s.List()
	if err != nil {
		return 0, err
	}
	for _, e := range all {
		if e.ArchivePath != "" {
			_ = os.Remove(e.ArchivePath)
		}
		_ = os.Remove(filepath.Join(s.RootDir, e.Hash+".tar.gz"))
		_ = os.Remove(filepath.Join(s.RootDir, e.Hash+".cache"))
		_ = os.Remove(filepath.Join(s.RootDir, e.Hash+".meta.json"))
	}
	return len(all), nil
}

func hashKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:12])
}

func hashKeyVersion(key, version string) string {
	if version == "" {
		return hashKey(key)
	}
	sum := sha256.Sum256([]byte(key + "\x00" + version))
	return hex.EncodeToString(sum[:12])
}
