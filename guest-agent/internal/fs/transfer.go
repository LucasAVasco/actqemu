package fs

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	guestv1 "github.com/LucasAVAsco/actqemu/proto/guest/v1"
)

const chunkSize = 64 * 1024

// Transfer handles validated file uploads and downloads within allowed root directories.
type Transfer struct {
	AllowedRoots []string
	DefaultRoot  string
}

// NewTransfer creates a Transfer service restricted to the given root directories.
func NewTransfer(allowedRoots []string, defaultRoot string) *Transfer {
	cleaned := make([]string, 0, len(allowedRoots))
	for _, r := range allowedRoots {
		if r == "" {
			continue
		}
		cleaned = append(cleaned, filepath.Clean(r))
	}
	if defaultRoot == "" && len(cleaned) > 0 {
		defaultRoot = cleaned[0]
	}
	return &Transfer{
		AllowedRoots: cleaned,
		DefaultRoot:  filepath.Clean(defaultRoot),
	}
}

// ResolvePath cleans and validates that target falls within one of AllowedRoots.
func (t *Transfer) ResolvePath(target string) (string, error) {
	if strings.TrimSpace(target) == "" {
		return "", errors.New("path must not be empty")
	}
	if strings.ContainsRune(target, '\x00') {
		return "", errors.New("path contains null byte")
	}

	var candidate string
	if filepath.IsAbs(target) {
		candidate = filepath.Clean(target)
	} else {
		candidate = filepath.Clean(filepath.Join(t.DefaultRoot, target))
	}

	if !t.isAllowed(candidate) {
		return "", fmt.Errorf("path %q escapes allowed roots", target)
	}

	// Ensure existing ancestor symlinks do not escape allowed roots.
	if err := t.checkAncestors(candidate); err != nil {
		return "", err
	}

	return candidate, nil
}

// ValidateSymlink ensures that a symlink at linkPath pointing to target stays within AllowedRoots.
func (t *Transfer) ValidateSymlink(linkPath, target string) error {
	if target == "" {
		return errors.New("symlink target must not be empty")
	}
	if strings.ContainsRune(target, '\x00') {
		return errors.New("symlink target contains null byte")
	}

	var resolved string
	if filepath.IsAbs(target) {
		resolved = filepath.Clean(target)
	} else {
		resolved = filepath.Clean(filepath.Join(filepath.Dir(linkPath), target))
	}

	if !t.isAllowed(resolved) {
		return fmt.Errorf("symlink %q -> %q escapes allowed roots", linkPath, target)
	}
	return nil
}

func (t *Transfer) isAllowed(cleanPath string) bool {
	for _, root := range t.AllowedRoots {
		rel, err := filepath.Rel(root, cleanPath)
		if err != nil {
			continue
		}
		if rel == "." || (!strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != "..") {
			return true
		}
	}
	return false
}

func (t *Transfer) checkAncestors(cleanPath string) error {
	cur := cleanPath
	for {
		info, err := os.Lstat(cur)
		if err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				realPath, err := filepath.EvalSymlinks(cur)
				if err != nil {
					return fmt.Errorf("resolving symlink ancestor %q: %w", cur, err)
				}
				if !t.isAllowed(filepath.Clean(realPath)) {
					return fmt.Errorf("symlink ancestor %q resolves outside allowed roots", cur)
				}
			}
			// Also check realpath of existing directory.
			if realPath, err := filepath.EvalSymlinks(cur); err == nil {
				if !t.isAllowed(filepath.Clean(realPath)) {
					return fmt.Errorf("path %q resolves outside allowed roots", cur)
				}
			}
			return nil
		}
		if !os.IsNotExist(err) {
			return err
		}
		parent := filepath.Dir(cur)
		if parent == cur || !t.isAllowed(parent) {
			return nil
		}
		cur = parent
	}
}

// Upload receives streamed FileChunk messages and writes them safely under AllowedRoots.
func (t *Transfer) Upload(recv func() (*guestv1.FileChunk, error)) (*guestv1.UploadResponse, error) {
	var (
		currentFile *os.File
		currentPath string
		currentMode os.FileMode
		bytesTotal  int64
		filesTotal  int64
	)

	closeCurrent := func() error {
		if currentFile == nil {
			return nil
		}
		f := currentFile
		p := currentPath
		m := currentMode
		currentFile = nil
		currentPath = ""
		if err := f.Close(); err != nil {
			return err
		}
		if m != 0 {
			if err := os.Chmod(p, m); err != nil {
				return err
			}
		}
		filesTotal++
		return nil
	}
	defer func() {
		if currentFile != nil {
			_ = currentFile.Close()
		}
	}()

	for {
		chunk, err := recv()
		if errors.Is(err, io.EOF) {
			if err := closeCurrent(); err != nil {
				return nil, err
			}
			return &guestv1.UploadResponse{
				BytesWritten: bytesTotal,
				FilesWritten: filesTotal,
			}, nil
		}
		if err != nil {
			return nil, err
		}

		dest, err := t.ResolvePath(chunk.GetPath())
		if err != nil {
			return nil, err
		}

		if chunk.GetIsDir() {
			if err := closeCurrent(); err != nil {
				return nil, err
			}
			mode := os.FileMode(chunk.GetMode()) & os.ModePerm
			if mode == 0 {
				mode = 0o755
			}
			if err := os.MkdirAll(dest, mode); err != nil {
				return nil, fmt.Errorf("creating directory %q: %w", dest, err)
			}
			if err := os.Chmod(dest, mode); err != nil {
				return nil, fmt.Errorf("chmod directory %q: %w", dest, err)
			}
			continue
		}

		if target := chunk.GetSymlinkTarget(); target != "" {
			if err := closeCurrent(); err != nil {
				return nil, err
			}
			if err := t.ValidateSymlink(dest, target); err != nil {
				return nil, err
			}
			if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
				return nil, fmt.Errorf("creating parent dir for symlink %q: %w", dest, err)
			}
			_ = os.Remove(dest)
			if err := os.Symlink(target, dest); err != nil {
				return nil, fmt.Errorf("creating symlink %q -> %q: %w", dest, target, err)
			}
			filesTotal++
			continue
		}

		if currentFile == nil || currentPath != dest {
			if err := closeCurrent(); err != nil {
				return nil, err
			}
			if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
				return nil, fmt.Errorf("creating parent directory for %q: %w", dest, err)
			}
			// Remove any pre-existing symlink at destination before creating file.
			if info, err := os.Lstat(dest); err == nil && info.Mode()&os.ModeSymlink != 0 {
				if err := os.Remove(dest); err != nil {
					return nil, fmt.Errorf("removing existing symlink %q: %w", dest, err)
				}
			}
			mode := os.FileMode(chunk.GetMode()) & os.ModePerm
			if mode == 0 {
				mode = 0o644
			}
			f, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
			if err != nil {
				return nil, fmt.Errorf("opening %q for write: %w", dest, err)
			}
			currentFile = f
			currentPath = dest
			currentMode = mode
		}

		if len(chunk.GetData()) > 0 {
			n, err := currentFile.Write(chunk.GetData())
			if err != nil {
				return nil, fmt.Errorf("writing %q: %w", dest, err)
			}
			bytesTotal += int64(n)
		}

		if chunk.GetEof() {
			if err := closeCurrent(); err != nil {
				return nil, err
			}
		}
	}
}

// Download streams a file or directory tree under AllowedRoots.
func (t *Transfer) Download(reqPath string, send func(*guestv1.FileChunk) error) error {
	src, err := t.ResolvePath(reqPath)
	if err != nil {
		return err
	}

	info, err := os.Lstat(src)
	if err != nil {
		return fmt.Errorf("stat %q: %w", src, err)
	}

	if !info.IsDir() {
		return t.sendFile(src, filepath.Base(src), info, send)
	}

	return filepath.WalkDir(src, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		entryInfo, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if entryInfo.IsDir() {
			return send(&guestv1.FileChunk{
				Path:  rel,
				Mode:  uint32(entryInfo.Mode().Perm()),
				IsDir: true,
				Eof:   true,
			})
		}
		return t.sendFile(path, rel, entryInfo, send)
	})
}

func (t *Transfer) sendFile(absPath, relPath string, info os.FileInfo, send func(*guestv1.FileChunk) error) error {
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(absPath)
		if err != nil {
			return fmt.Errorf("readlink %q: %w", absPath, err)
		}
		return send(&guestv1.FileChunk{
			Path:          relPath,
			SymlinkTarget: target,
			Eof:           true,
		})
	}

	f, err := os.Open(absPath)
	if err != nil {
		return fmt.Errorf("open %q: %w", absPath, err)
	}
	defer f.Close()

	buf := make([]byte, chunkSize)
	var offset int64
	mode := uint32(info.Mode().Perm())

	for {
		n, readErr := f.Read(buf)
		isEOF := errors.Is(readErr, io.EOF)
		if readErr != nil && !isEOF {
			return fmt.Errorf("read %q: %w", absPath, readErr)
		}

		if n > 0 || isEOF {
			data := make([]byte, n)
			copy(data, buf[:n])
			if err := send(&guestv1.FileChunk{
				Path:   relPath,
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
