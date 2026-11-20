package resolver

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	maxExtractBytes int64 = 256 * 1024 * 1024 // 256 MiB
	maxExtractFiles       = 20000
)

// ExtractTarGz safely extracts a GitHub repository .tar.gz archive into destDir,
// stripping the single top-level directory prefix and rejecting path traversal,
// unsafe symlinks, device nodes, and archive bombs.
func ExtractTarGz(r io.Reader, destDir string) error {
	destAbs, err := filepath.Abs(destDir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(destAbs, 0o755); err != nil {
		return err
	}

	gzr, err := gzip.NewReader(r)
	if err != nil {
		return fmt.Errorf("opening gzip stream: %w", err)
	}
	defer gzr.Close()

	tr := tar.NewReader(gzr)
	var (
		totalBytes int64
		totalFiles int
	)

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("reading tar header: %w", err)
		}

		// Ignore PAX global extended headers.
		if hdr.Typeflag == tar.TypeXGlobalHeader || hdr.Typeflag == tar.TypeXHeader {
			continue
		}

		rel, ok, err := stripTopLevelAndValidate(hdr.Name)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}

		totalFiles++
		if totalFiles > maxExtractFiles {
			return fmt.Errorf("archive exceeds maximum file count (%d)", maxExtractFiles)
		}

		targetPath := filepath.Join(destAbs, filepath.FromSlash(rel))
		if !isWithinDir(destAbs, targetPath) {
			return fmt.Errorf("archive entry %q escapes destination directory", hdr.Name)
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(targetPath, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
				return err
			}
			mode := os.FileMode(hdr.Mode) & 0o777
			if mode == 0 {
				mode = 0o644
			}
			out, err := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
			if err != nil {
				return err
			}
			remaining := maxExtractBytes - totalBytes
			n, copyErr := io.Copy(out, io.LimitReader(tr, remaining+1))
			closeErr := out.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
			totalBytes += n
			if totalBytes > maxExtractBytes {
				return fmt.Errorf("archive exceeds maximum extracted size (%d bytes)", maxExtractBytes)
			}
		case tar.TypeSymlink:
			linkTarget := hdr.Linkname
			if filepath.IsAbs(linkTarget) {
				return fmt.Errorf("archive symlink %q has absolute target %q", hdr.Name, linkTarget)
			}
			resolved := filepath.Clean(filepath.Join(filepath.Dir(targetPath), linkTarget))
			if !isWithinDir(destAbs, resolved) {
				return fmt.Errorf("archive symlink %q -> %q escapes destination", hdr.Name, linkTarget)
			}
			if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
				return err
			}
			_ = os.Remove(targetPath)
			if err := os.Symlink(linkTarget, targetPath); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unsupported tar entry type %q for %q", hdr.Typeflag, hdr.Name)
		}
	}
}

func stripTopLevelAndValidate(name string) (string, bool, error) {
	if strings.ContainsRune(name, '\x00') {
		return "", false, fmt.Errorf("archive entry contains null byte")
	}
	if strings.HasPrefix(name, "/") || strings.HasPrefix(name, "\\") {
		return "", false, fmt.Errorf("archive entry %q has absolute path", name)
	}
	slash := filepath.ToSlash(name)
	slash = strings.TrimPrefix(slash, "./")
	parts := strings.Split(slash, "/")
	for _, p := range parts {
		if p == ".." {
			return "", false, fmt.Errorf("archive entry %q contains path traversal", name)
		}
	}
	if len(parts) <= 1 {
		// Top-level directory entry itself.
		return "", false, nil
	}
	stripped := strings.Join(parts[1:], "/")
	if stripped == "" || stripped == "." {
		return "", false, nil
	}
	return stripped, true, nil
}

func isWithinDir(baseAbs, targetAbs string) bool {
	rel, err := filepath.Rel(baseAbs, filepath.Clean(targetAbs))
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}
