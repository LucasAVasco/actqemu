package resolver

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/LucasAVAsco/actqemu/internal/actions/metadata"
)

// ResolvedAction pairs a parsed ActionRef with its local directory and parsed metadata.
type ResolvedAction struct {
	Ref      *ActionRef
	LocalDir string
	Metadata *metadata.Action
}

// Resolver resolves local and remote GitHub Actions references and caches remote archives.
type Resolver struct {
	CacheDir    string
	BaseURL     string
	GitHubToken string
	HTTPClient  *http.Client
	Logger      *slog.Logger
}

// New creates a Resolver storing cached remote actions under cacheDir.
func New(cacheDir string, logger *slog.Logger) *Resolver {
	if logger == nil {
		logger = slog.Default()
	}
	return &Resolver{
		CacheDir:    cacheDir,
		BaseURL:     "https://api.github.com",
		GitHubToken: os.Getenv("GITHUB_TOKEN"),
		HTTPClient: &http.Client{
			Timeout: 5 * time.Minute,
		},
		Logger: logger,
	}
}

// Resolve resolves a `uses:` reference to a local directory containing action.yml/action.yaml.
func (r *Resolver) Resolve(ctx context.Context, hostWorkDir, uses string) (*ResolvedAction, error) {
	ref, err := ParseRef(uses)
	if err != nil {
		return nil, err
	}

	switch ref.Kind {
	case KindDocker:
		return &ResolvedAction{Ref: ref}, nil

	case KindLocal:
		return r.resolveLocal(hostWorkDir, ref)

	case KindRemote:
		return r.resolveRemote(ctx, ref)

	default:
		return nil, fmt.Errorf("unsupported action reference kind %q", ref.Kind)
	}
}

func (r *Resolver) resolveLocal(hostWorkDir string, ref *ActionRef) (*ResolvedAction, error) {
	workAbs, err := filepath.Abs(hostWorkDir)
	if err != nil {
		return nil, err
	}
	actionDir := filepath.Clean(filepath.Join(workAbs, ref.LocalPath))
	if !isWithinDir(workAbs, actionDir) {
		return nil, fmt.Errorf("local action %q escapes workspace %q", ref.Raw, workAbs)
	}
	info, err := os.Stat(actionDir)
	if err != nil {
		return nil, fmt.Errorf("local action %q not found: %w", ref.Raw, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("local action %q is not a directory", ref.Raw)
	}

	meta, err := metadata.LoadDir(actionDir)
	if err != nil {
		return nil, fmt.Errorf("loading local action %q: %w", ref.Raw, err)
	}

	return &ResolvedAction{
		Ref:      ref,
		LocalDir: actionDir,
		Metadata: meta,
	}, nil
}

func (r *Resolver) resolveRemote(ctx context.Context, ref *ActionRef) (*ResolvedAction, error) {
	if r.CacheDir == "" {
		return nil, fmt.Errorf("action cache directory is not configured")
	}

	safeRef := sanitizeRefForPath(ref.Ref)
	repoDir := filepath.Join(r.CacheDir, ref.Owner, ref.Repo, safeRef)

	if _, err := os.Stat(repoDir); os.IsNotExist(err) {
		if err := r.downloadAndExtract(ctx, ref, repoDir); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	} else {
		r.Logger.Debug("using cached remote action", "uses", ref.Raw, "dir", repoDir)
	}

	actionDir := repoDir
	if ref.Subpath != "" {
		actionDir = filepath.Join(repoDir, filepath.FromSlash(ref.Subpath))
		if !isWithinDir(repoDir, actionDir) {
			return nil, fmt.Errorf("action subpath %q escapes repository cache", ref.Subpath)
		}
	}

	meta, err := metadata.LoadDir(actionDir)
	if err != nil {
		return nil, fmt.Errorf("loading remote action %q: %w", ref.Raw, err)
	}

	return &ResolvedAction{
		Ref:      ref,
		LocalDir: actionDir,
		Metadata: meta,
	}, nil
}

func (r *Resolver) downloadAndExtract(ctx context.Context, ref *ActionRef, destDir string) error {
	parentDir := filepath.Dir(destDir)
	if err := os.MkdirAll(parentDir, 0o755); err != nil {
		return fmt.Errorf("creating action cache directory: %w", err)
	}

	base := strings.TrimRight(r.BaseURL, "/")
	url := fmt.Sprintf("%s/repos/%s/%s/tarball/%s", base, ref.Owner, ref.Repo, ref.Ref)
	r.Logger.Info("downloading remote action", "uses", ref.Raw, "url", url)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "actqemu")
	if r.GitHubToken != "" {
		req.Header.Set("Authorization", "Bearer "+r.GitHubToken)
	}

	resp, err := r.HTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("downloading action %q: %w", ref.Raw, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("downloading action %q failed with HTTP %d", ref.Raw, resp.StatusCode)
	}

	tmpDir, err := os.MkdirTemp(parentDir, ".action-extract-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	if err := ExtractTarGz(resp.Body, tmpDir); err != nil {
		return fmt.Errorf("extracting action %q: %w", ref.Raw, err)
	}

	if err := os.Rename(tmpDir, destDir); err != nil {
		// Handle benign race where another goroutine populated destDir concurrently.
		if _, statErr := os.Stat(destDir); statErr == nil {
			return nil
		}
		return fmt.Errorf("committing action cache %q: %w", destDir, err)
	}
	return nil
}

func sanitizeRefForPath(ref string) string {
	return strings.NewReplacer("/", "_", "\\", "_", ":", "_").Replace(ref)
}
