package javascript

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	guestclient "github.com/LucasAVAsco/actqemu/internal/guest/client"
	guestv1 "github.com/LucasAVAsco/actqemu/proto/guest/v1"
)

// RuntimeProvisioner ensures a Node.js binary is available inside a guest VM.
type RuntimeProvisioner interface {
	EnsureInGuest(ctx context.Context, client guestclient.Client, majorVersion int) (string, error)
}

// RuntimeManager downloads, verifies, caches, and uploads official Node.js Linux x64 runtimes.
type RuntimeManager struct {
	CacheDir   string
	BaseURL    string
	Versions   map[int]string
	HTTPClient *http.Client
	Logger     *slog.Logger

	mu           sync.Mutex
	uploadedInVM map[int]string
}

// NewRuntimeManager creates a RuntimeManager backed by cacheDir.
func NewRuntimeManager(cacheDir string, logger *slog.Logger) *RuntimeManager {
	if logger == nil {
		logger = slog.Default()
	}
	return &RuntimeManager{
		CacheDir: cacheDir,
		BaseURL:  "https://nodejs.org/dist",
		Versions: map[int]string{
			20: "v20.19.0",
			24: "v24.0.0",
		},
		HTTPClient: &http.Client{
			Timeout: 15 * time.Minute,
		},
		Logger:       logger,
		uploadedInVM: make(map[int]string),
	}
}

// EnsureHostBinary ensures the Node.js binary for majorVersion exists in CacheDir.
func (m *RuntimeManager) EnsureHostBinary(ctx context.Context, majorVersion int) (string, error) {
	version, ok := m.Versions[majorVersion]
	if !ok {
		version = m.Versions[20]
		majorVersion = 20
	}

	destDir := filepath.Join(m.CacheDir, fmt.Sprintf("node-%s-linux-x64", version))
	destBin := filepath.Join(destDir, "node")
	if info, err := os.Stat(destBin); err == nil && info.Size() > 0 {
		m.Logger.Debug("using cached node runtime", "version", version, "path", destBin)
		return destBin, nil
	}

	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return "", fmt.Errorf("creating runtime cache dir: %w", err)
	}

	tarballName := fmt.Sprintf("node-%s-linux-x64.tar.gz", version)
	base := strings.TrimRight(m.BaseURL, "/")
	tarballURL := fmt.Sprintf("%s/%s/%s", base, version, tarballName)
	sumsURL := fmt.Sprintf("%s/%s/SHASUMS256.txt", base, version)

	m.Logger.Info("downloading Node.js runtime", "version", version, "url", tarballURL)

	expectedHash, err := m.fetchSHA256(ctx, sumsURL, tarballName)
	if err != nil {
		return "", fmt.Errorf("fetching Node.js checksums: %w", err)
	}

	tmpTar, err := os.CreateTemp(destDir, ".node-*.tar.gz")
	if err != nil {
		return "", err
	}
	tmpTarPath := tmpTar.Name()
	defer os.Remove(tmpTarPath)

	actualHash, err := m.downloadToFile(ctx, tarballURL, tmpTar)
	_ = tmpTar.Close()
	if err != nil {
		return "", fmt.Errorf("downloading Node.js tarball: %w", err)
	}
	if !strings.EqualFold(actualHash, expectedHash) {
		return "", fmt.Errorf("Node.js checksum mismatch for %s: expected %s, got %s", tarballName, expectedHash, actualHash)
	}

	if err := extractNodeBinary(tmpTarPath, destBin); err != nil {
		return "", fmt.Errorf("extracting node binary: %w", err)
	}

	m.Logger.Info("Node.js runtime ready", "version", version, "path", destBin)
	return destBin, nil
}

// EnsureInGuest uploads the cached Node.js binary into the VM once and returns its guest path.
func (m *RuntimeManager) EnsureInGuest(ctx context.Context, client guestclient.Client, majorVersion int) (string, error) {
	m.mu.Lock()
	if guestPath, ok := m.uploadedInVM[majorVersion]; ok {
		m.mu.Unlock()
		return guestPath, nil
	}
	m.mu.Unlock()

	hostBin, err := m.EnsureHostBinary(ctx, majorVersion)
	if err != nil {
		return "", err
	}

	guestBin := fmt.Sprintf("/tmp/actqemu/runtimes/node%d/bin/node", majorVersion)
	m.Logger.Info("uploading Node.js runtime into guest VM", "major", majorVersion, "guest_path", guestBin)

	f, err := os.Open(hostBin)
	if err != nil {
		return "", fmt.Errorf("opening cached node binary: %w", err)
	}
	defer f.Close()

	_, err = client.Upload(ctx, func(send func(*guestv1.FileChunk) error) error {
		buf := make([]byte, 256*1024)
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
					Path:   guestBin,
					Mode:   0o755,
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
		return "", fmt.Errorf("uploading node runtime to guest: %w", err)
	}

	m.mu.Lock()
	m.uploadedInVM[majorVersion] = guestBin
	m.mu.Unlock()
	return guestBin, nil
}

func (m *RuntimeManager) fetchSHA256(ctx context.Context, sumsURL, filename string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, sumsURL, nil)
	if err != nil {
		return "", err
	}
	resp, err := m.HTTPClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d fetching %s", resp.StatusCode, sumsURL)
	}
	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) >= 2 && fields[1] == filename {
			return fields[0], nil
		}
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	return "", fmt.Errorf("checksum entry %q not found in %s", filename, sumsURL)
}

func (m *RuntimeManager) downloadToFile(ctx context.Context, url string, dst *os.File) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := m.HTTPClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d fetching %s", resp.StatusCode, url)
	}
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(dst, h), resp.Body); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func extractNodeBinary(tarGzPath, destBin string) error {
	f, err := os.Open(tarGzPath)
	if err != nil {
		return err
	}
	defer f.Close()

	gzr, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gzr.Close()

	tr := tar.NewReader(gzr)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("bin/node not found inside tarball")
		}
		if err != nil {
			return err
		}
		if hdr.Typeflag == tar.TypeReg && strings.HasSuffix(filepath.ToSlash(hdr.Name), "/bin/node") {
			tmpOut, err := os.CreateTemp(filepath.Dir(destBin), ".node-bin-*")
			if err != nil {
				return err
			}
			tmpPath := tmpOut.Name()
			if _, err := io.Copy(tmpOut, tr); err != nil {
				_ = tmpOut.Close()
				_ = os.Remove(tmpPath)
				return err
			}
			if err := tmpOut.Close(); err != nil {
				_ = os.Remove(tmpPath)
				return err
			}
			if err := os.Chmod(tmpPath, 0o755); err != nil {
				_ = os.Remove(tmpPath)
				return err
			}
			return os.Rename(tmpPath, destBin)
		}
	}
}
