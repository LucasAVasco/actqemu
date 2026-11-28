package image

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Metadata is persisted alongside each cached base image.
type Metadata struct {
	Name         string    `json:"name"`
	URL          string    `json:"url"`
	SHA256       string    `json:"sha256"`
	DownloadedAt time.Time `json:"downloaded_at"`
}

// Manager downloads, verifies, and caches base VM images.
type Manager struct {
	cacheDir   string
	registry   *Registry
	httpClient *http.Client
	logger     *slog.Logger
}

// NewManager creates an image Manager backed by cacheDir.
func NewManager(cacheDir string, registry *Registry, logger *slog.Logger) *Manager {
	if registry == nil {
		registry = DefaultRegistry()
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Manager{
		cacheDir: cacheDir,
		registry: registry,
		httpClient: &http.Client{
			Timeout: 30 * time.Minute,
		},
		logger: logger,
	}
}

// CachedImage describes a locally cached stock or prepared VM image.
type CachedImage struct {
	Name     string
	Kind     string // "stock" or "prepared"
	Path     string
	Size     int64
	Modified time.Time
}

// PreparedFilename returns the filename for a pre-baked runner image.
func PreparedFilename(spec Spec) string {
	return strings.TrimSuffix(spec.Filename, ".qcow2") + ".prepared.qcow2"
}

// PreparedPath returns the absolute path where the prepared image for runnerLabel is stored.
func (m *Manager) PreparedPath(runnerLabel string) (string, Spec, error) {
	spec, err := m.registry.Resolve(runnerLabel)
	if err != nil {
		return "", Spec{}, err
	}
	return filepath.Join(m.cacheDir, PreparedFilename(spec)), spec, nil
}

// IsPrepared reports whether a pre-baked prepared image exists locally for runnerLabel.
func (m *Manager) IsPrepared(runnerLabel string) (bool, Spec, error) {
	p, spec, err := m.PreparedPath(runnerLabel)
	if err != nil {
		return false, Spec{}, err
	}
	info, err := os.Stat(p)
	if err != nil || info.Size() == 0 {
		return false, spec, nil
	}
	return true, spec, nil
}

// Ensure resolves runnerLabel and returns the prepared image if available,
// otherwise downloads and verifies the stock cloud image.
func (m *Manager) Ensure(ctx context.Context, runnerLabel string) (string, Spec, error) {
	preparedPath, spec, err := m.PreparedPath(runnerLabel)
	if err != nil {
		return "", Spec{}, err
	}
	if info, err := os.Stat(preparedPath); err == nil && info.Size() > 0 {
		m.logger.Debug("using prepared runner image", "runner", spec.Name, "path", preparedPath)
		return preparedPath, spec, nil
	}
	return m.EnsureBase(ctx, runnerLabel)
}

// EnsureBase resolves runnerLabel and ensures the verified stock cloud image exists locally.
func (m *Manager) EnsureBase(ctx context.Context, runnerLabel string) (string, Spec, error) {
	spec, err := m.registry.Resolve(runnerLabel)
	if err != nil {
		return "", Spec{}, err
	}

	if err := os.MkdirAll(m.cacheDir, 0o755); err != nil {
		return "", spec, fmt.Errorf("creating image cache dir %q: %w", m.cacheDir, err)
	}

	destPath := filepath.Join(m.cacheDir, spec.Filename)
	if info, err := os.Stat(destPath); err == nil && info.Size() > 0 {
		m.logger.Debug("using cached base image", "runner", spec.Name, "path", destPath)
		return destPath, spec, nil
	}

	m.logger.Info("downloading runner base image", "runner", spec.Name, "url", spec.URL)

	var expectedHash string
	if spec.ChecksumURL != "" {
		hash, err := m.fetchExpectedSHA256(ctx, spec.ChecksumURL, spec.ChecksumFile)
		if err != nil {
			return "", spec, fmt.Errorf("fetching image checksum for %s: %w", spec.Name, err)
		}
		expectedHash = hash
		m.logger.Debug("fetched expected image sha256", "runner", spec.Name, "sha256", expectedHash)
	}

	actualHash, err := m.downloadAtomic(ctx, spec.URL, destPath)
	if err != nil {
		return "", spec, fmt.Errorf("downloading image %s: %w", spec.Name, err)
	}

	if expectedHash != "" && !strings.EqualFold(actualHash, expectedHash) {
		_ = os.Remove(destPath)
		return "", spec, fmt.Errorf("checksum mismatch for %s: expected %s, got %s", spec.Name, expectedHash, actualHash)
	}

	meta := Metadata{
		Name:         spec.Name,
		URL:          spec.URL,
		SHA256:       actualHash,
		DownloadedAt: time.Now().UTC(),
	}
	if metaBytes, err := json.MarshalIndent(meta, "", "  "); err == nil {
		_ = os.WriteFile(destPath+".meta.json", metaBytes, 0o644)
	}

	m.logger.Info("base image ready", "runner", spec.Name, "path", destPath)
	return destPath, spec, nil
}

func (m *Manager) fetchExpectedSHA256(ctx context.Context, checksumURL, filename string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, checksumURL, nil)
	if err != nil {
		return "", err
	}
	resp, err := m.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("unexpected HTTP status %d fetching %s", resp.StatusCode, checksumURL)
	}

	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*")
		if name == filename {
			return fields[0], nil
		}
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	return "", fmt.Errorf("entry %q not found in %s", filename, checksumURL)
}

func (m *Manager) downloadAtomic(ctx context.Context, url, destPath string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := m.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("unexpected HTTP status %d fetching %s", resp.StatusCode, url)
	}

	tmpFile, err := os.CreateTemp(m.cacheDir, ".download-*.tmp")
	if err != nil {
		return "", err
	}
	tmpPath := tmpFile.Name()
	defer func() {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
	}()

	hasher := sha256.New()
	mw := io.MultiWriter(tmpFile, hasher)
	if _, err := io.Copy(mw, resp.Body); err != nil {
		return "", err
	}
	if err := tmpFile.Sync(); err != nil {
		return "", err
	}
	if err := tmpFile.Close(); err != nil {
		return "", err
	}
	if err := os.Chmod(tmpPath, 0o644); err != nil {
		return "", err
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		return "", err
	}

	return hex.EncodeToString(hasher.Sum(nil)), nil
}

// List returns all cached stock and prepared QCOW2 images in cacheDir.
func (m *Manager) List() ([]CachedImage, error) {
	entries, err := os.ReadDir(m.cacheDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []CachedImage
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".qcow2") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		kind := "stock"
		if strings.HasSuffix(e.Name(), ".prepared.qcow2") {
			kind = "prepared"
		}
		out = append(out, CachedImage{
			Name:     e.Name(),
			Kind:     kind,
			Path:     filepath.Join(m.cacheDir, e.Name()),
			Size:     info.Size(),
			Modified: info.ModTime(),
		})
	}
	return out, nil
}

// RemovePrepared deletes the prepared image for runnerLabel if present.
func (m *Manager) RemovePrepared(runnerLabel string) error {
	p, _, err := m.PreparedPath(runnerLabel)
	if err != nil {
		return err
	}
	err = os.Remove(p)
	if os.IsNotExist(err) {
		return fmt.Errorf("no prepared image found for %q", runnerLabel)
	}
	return err
}
