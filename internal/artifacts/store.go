package artifacts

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

// ErrNoFilesMatched is returned by Upload when no files match the provided patterns.
var ErrNoFilesMatched = errors.New("no files matched artifact path patterns")

// ArtifactInfo holds metadata for a locally stored workflow artifact.
type ArtifactInfo struct {
	Name          string    `json:"name"`
	ArchivePath   string    `json:"archive_path"`
	Size          int64     `json:"size"`
	RetentionDays int       `json:"retention_days"`
	CreatedAt     time.Time `json:"created_at"`
}

// Store manages workflow artifacts on the local filesystem for a single workflow run.
type Store struct {
	RootDir string
}

// NewStore creates a local Artifact Store rooted at rootDir.
func NewStore(rootDir string) *Store {
	return &Store{RootDir: rootDir}
}

// ValidateName ensures an artifact name is safe and non-empty.
func ValidateName(name string) error {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return fmt.Errorf("artifact name must not be empty")
	}
	if strings.ContainsAny(trimmed, "/\\\x00") || trimmed == "." || trimmed == ".." {
		return fmt.Errorf("invalid artifact name %q", name)
	}
	return nil
}

// Upload archives matching paths/globs from guestWorkspace inside the VM and stores
// the resulting artifact archive in RootDir.
func (s *Store) Upload(ctx context.Context, client guestclient.Client, guestWorkspace, name string, patterns []string, retentionDays int) (*ArtifactInfo, error) {
	if err := ValidateName(name); err != nil {
		return nil, err
	}
	if len(patterns) == 0 {
		return nil, fmt.Errorf("at least one artifact path pattern is required")
	}
	if err := os.MkdirAll(s.RootDir, 0o755); err != nil {
		return nil, fmt.Errorf("creating artifact store dir: %w", err)
	}

	safeID := hashName(name)
	guestTar := fmt.Sprintf("/tmp/actqemu/artifact-up-%s.tar.gz", safeID)

	// Build a bash script that resolves files, directories, and globs (with globstar) relative to workspace.
	var script bytes.Buffer
	script.WriteString("set -e\nshopt -s globstar nullglob dotglob\nMATCHES=()\n")
	for _, raw := range patterns {
		p := strings.TrimSpace(raw)
		if p == "" || strings.HasPrefix(p, "!") {
			continue
		}
		script.WriteString(fmt.Sprintf("for f in %s; do\n  if [ -e \"$f\" ]; then MATCHES+=(\"$f\"); fi\ndone\n", p))
	}
	script.WriteString("if [ ${#MATCHES[@]} -eq 0 ]; then\n  echo 'no files matched artifact path patterns' >&2\n  exit 3\nfi\n")
	script.WriteString(fmt.Sprintf("tar -czf %q \"${MATCHES[@]}\"\n", guestTar))

	var stderr bytes.Buffer
	res, err := client.Execute(ctx, guestclient.ExecOptions{
		ExecutionID: "artifact-pack-" + safeID,
		Executable:  "bash",
		Args:        []string{"-c", script.String()},
		WorkingDir:  guestWorkspace,
		Stderr:      &stderr,
	})
	if err != nil {
		return nil, fmt.Errorf("packing artifact %q in guest: %w", name, err)
	}
	if res.ExitCode == 3 {
		return nil, ErrNoFilesMatched
	}
	if res.ExitCode != 0 {
		return nil, fmt.Errorf("packing artifact %q failed (exit %d): %s", name, res.ExitCode, strings.TrimSpace(stderr.String()))
	}

	destTar := filepath.Join(s.RootDir, safeID+".tar.gz")
	tmpFile, err := os.CreateTemp(s.RootDir, ".artifact-*.tar.gz")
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
		return nil, fmt.Errorf("downloading artifact %q from guest: %w", name, dlErr)
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return nil, closeErr
	}
	if err := os.Rename(tmpPath, destTar); err != nil {
		_ = os.Remove(tmpPath)
		return nil, err
	}

	info := &ArtifactInfo{
		Name:          name,
		ArchivePath:   destTar,
		Size:          totalBytes,
		RetentionDays: retentionDays,
		CreatedAt:     time.Now().UTC(),
	}
	metaBytes, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(s.RootDir, safeID+".meta.json"), metaBytes, 0o644); err != nil {
		return nil, err
	}
	return info, nil
}

// Download uploads one named artifact (or all artifacts in RootDir when name == "") into guestTargetDir.
func (s *Store) Download(ctx context.Context, client guestclient.Client, guestTargetDir, name string) (int, error) {
	if name != "" {
		if err := ValidateName(name); err != nil {
			return 0, err
		}
		info, err := s.Get(name)
		if err != nil {
			return 0, err
		}
		if err := s.extractIntoGuest(ctx, client, info, guestTargetDir); err != nil {
			return 0, err
		}
		return 1, nil
	}

	all, err := s.List()
	if err != nil {
		return 0, err
	}
	for _, info := range all {
		target := filepath.ToSlash(filepath.Join(guestTargetDir, info.Name))
		if err := s.extractIntoGuest(ctx, client, &info, target); err != nil {
			return 0, err
		}
	}
	return len(all), nil
}

func (s *Store) extractIntoGuest(ctx context.Context, client guestclient.Client, info *ArtifactInfo, guestTargetDir string) error {
	safeID := hashName(info.Name)
	guestTar := fmt.Sprintf("/tmp/actqemu/artifact-dl-%s.tar.gz", safeID)

	if err := uploadHostFile(ctx, client, info.ArchivePath, guestTar); err != nil {
		return fmt.Errorf("uploading artifact %q to guest: %w", info.Name, err)
	}

	cmd := fmt.Sprintf("mkdir -p %q && tar --no-same-owner -xzf %q -C %q && rm -f %q", guestTargetDir, guestTar, guestTargetDir, guestTar)
	var stderr bytes.Buffer
	res, err := client.Execute(ctx, guestclient.ExecOptions{
		ExecutionID: "artifact-unpack-" + safeID,
		Executable:  "bash",
		Args:        []string{"-ec", cmd},
		Stderr:      &stderr,
	})
	if err != nil {
		return fmt.Errorf("extracting artifact %q in guest: %w", info.Name, err)
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("extracting artifact %q failed (exit %d): %s", info.Name, res.ExitCode, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// Get retrieves metadata for a single artifact by name.
func (s *Store) Get(name string) (*ArtifactInfo, error) {
	safeID := hashName(name)
	data, err := os.ReadFile(filepath.Join(s.RootDir, safeID+".meta.json"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("artifact %q not found", name)
		}
		return nil, err
	}
	var info ArtifactInfo
	if err := json.Unmarshal(data, &info); err != nil {
		return nil, err
	}
	return &info, nil
}

// List returns all artifacts stored in RootDir sorted by creation time.
func (s *Store) List() ([]ArtifactInfo, error) {
	entries, err := os.ReadDir(s.RootDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out []ArtifactInfo
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".meta.json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(s.RootDir, e.Name()))
		if err != nil {
			continue
		}
		var info ArtifactInfo
		if err := json.Unmarshal(data, &info); err == nil {
			out = append(out, info)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out, nil
}

// Delete removes an artifact and its metadata from RootDir.
func (s *Store) Delete(name string) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	safeID := hashName(name)
	_ = os.Remove(filepath.Join(s.RootDir, safeID+".tar.gz"))
	err := os.Remove(filepath.Join(s.RootDir, safeID+".meta.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func hashName(name string) string {
	sum := sha256.Sum256([]byte(name))
	return hex.EncodeToString(sum[:8])
}

func uploadHostFile(ctx context.Context, client guestclient.Client, hostPath, guestPath string) error {
	f, err := os.Open(hostPath)
	if err != nil {
		return err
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
					Path:   guestPath,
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
	return err
}
