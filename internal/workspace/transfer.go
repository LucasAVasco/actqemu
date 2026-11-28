package workspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	guestclient "github.com/LucasAVAsco/actqemu/internal/guest/client"
	guestv1 "github.com/LucasAVAsco/actqemu/proto/guest/v1"
)

const uploadChunkSize = 64 * 1024

// Options configures workspace transfer from host to guest.
type Options struct {
	HostDir       string
	GuestDir      string
	IncludeGitDir bool
	Excludes      []string
}

// TransferResult summarizes a completed workspace transfer.
type TransferResult struct {
	FilesTransferred int64
	BytesTransferred int64
	SkippedSymlinks  int
}

// Transfer streams the host workspace directory to the guest via the guest agent.
func Transfer(ctx context.Context, client guestclient.Client, opts Options) (*TransferResult, error) {
	hostAbs, err := filepath.Abs(opts.HostDir)
	if err != nil {
		return nil, fmt.Errorf("resolving host workspace %q: %w", opts.HostDir, err)
	}
	info, err := os.Stat(hostAbs)
	if err != nil {
		return nil, fmt.Errorf("stat host workspace %q: %w", hostAbs, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("workspace path %q is not a directory", hostAbs)
	}

	guestRoot := opts.GuestDir
	if guestRoot == "" {
		guestRoot = "/home/runner/work/" + filepath.Base(hostAbs)
	}

	result := &TransferResult{}

	resp, err := client.Upload(ctx, func(send func(*guestv1.FileChunk) error) error {
		// Ensure root workspace directory exists in guest.
		if err := send(&guestv1.FileChunk{
			Path:  guestRoot,
			Mode:  0o755,
			IsDir: true,
			Eof:   true,
		}); err != nil {
			return err
		}

		return filepath.WalkDir(hostAbs, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if err := ctx.Err(); err != nil {
				return err
			}

			rel, err := filepath.Rel(hostAbs, path)
			if err != nil {
				return err
			}
			if rel == "." {
				return nil
			}

			if shouldExclude(rel, d.IsDir(), opts) {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}

			entryInfo, err := os.Lstat(path)
			if err != nil {
				return err
			}

			guestPath := filepath.ToSlash(filepath.Join(guestRoot, rel))

			if entryInfo.IsDir() {
				return send(&guestv1.FileChunk{
					Path:  guestPath,
					Mode:  uint32(entryInfo.Mode().Perm()),
					IsDir: true,
					Eof:   true,
				})
			}

			if entryInfo.Mode()&os.ModeSymlink != 0 {
				target, err := os.Readlink(path)
				if err != nil {
					return fmt.Errorf("reading symlink %q: %w", path, err)
				}
				if !isSafeRelativeSymlink(hostAbs, path, target) {
					result.SkippedSymlinks++
					return nil
				}
				return send(&guestv1.FileChunk{
					Path:          guestPath,
					SymlinkTarget: target,
					Eof:           true,
				})
			}

			if !entryInfo.Mode().IsRegular() {
				// Skip sockets, named pipes, device nodes.
				return nil
			}

			return streamFile(path, guestPath, entryInfo.Mode().Perm(), send)
		})
	})
	if err != nil {
		return nil, fmt.Errorf("uploading workspace to guest: %w", err)
	}

	result.BytesTransferred = resp.GetBytesWritten()
	result.FilesTransferred = resp.GetFilesWritten()
	return result, nil
}

func streamFile(hostPath, guestPath string, perm fs.FileMode, send func(*guestv1.FileChunk) error) error {
	f, err := os.Open(hostPath)
	if err != nil {
		return fmt.Errorf("opening %q: %w", hostPath, err)
	}
	defer f.Close()

	buf := make([]byte, uploadChunkSize)
	var offset int64
	mode := uint32(perm)

	for {
		n, readErr := f.Read(buf)
		isEOF := errors.Is(readErr, io.EOF)
		if readErr != nil && !isEOF {
			return fmt.Errorf("reading %q: %w", hostPath, readErr)
		}
		if n > 0 || isEOF {
			data := make([]byte, n)
			copy(data, buf[:n])
			if err := send(&guestv1.FileChunk{
				Path:   guestPath,
				Mode:   mode,
				Offset: offset,
				Data:   data,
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
}

func shouldExclude(rel string, isDir bool, opts Options) bool {
	slash := filepath.ToSlash(rel)
	parts := strings.Split(slash, "/")

	if !opts.IncludeGitDir && parts[0] == ".git" {
		return true
	}
	if parts[0] == ".actqemu" {
		return true
	}
	if !isDir && filepath.Base(slash) == "actqemu-local.yaml" {
		return true
	}
	for _, pattern := range opts.Excludes {
		if pattern == "" {
			continue
		}
		if slash == pattern || parts[0] == pattern {
			return true
		}
		if matched, _ := filepath.Match(pattern, filepath.Base(slash)); matched {
			return true
		}
		if isDir && strings.TrimSuffix(pattern, "/") == parts[0] {
			return true
		}
	}
	return false
}

func isSafeRelativeSymlink(workspaceRoot, linkPath, target string) bool {
	if filepath.IsAbs(target) {
		return false
	}
	resolved := filepath.Clean(filepath.Join(filepath.Dir(linkPath), target))
	rel, err := filepath.Rel(workspaceRoot, resolved)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
