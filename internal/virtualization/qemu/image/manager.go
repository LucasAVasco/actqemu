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

// Ensure resolves runnerLabel and ensures the verified base image exists locally,
// returning the absolute path to the base QCOW2 image.
func (m *Manager) Ensure(ctx context.Context, runnerLabel string) (string, Spec, error) {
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
