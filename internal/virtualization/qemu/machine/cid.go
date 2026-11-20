package machine

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

const (
	minVsockCID uint32 = 100
	maxVsockCID uint32 = 60000
)

// CIDLease represents a locked AF_VSOCK guest CID held by a running VM.
type CIDLease struct {
	CID      uint32
	lockFile *os.File
	lockPath string
}

// Release unlocks and removes the CID lease file.
func (l *CIDLease) Release() {
	if l == nil {
		return
	}
	if l.lockFile != nil {
		_ = syscall.Flock(int(l.lockFile.Fd()), syscall.LOCK_UN)
		_ = l.lockFile.Close()
		l.lockFile = nil
	}
	if l.lockPath != "" {
		_ = os.Remove(l.lockPath)
	}
}

// AllocateCID acquires an unused vsock CID using non-blocking advisory file locks.
func AllocateCID(stateDir string) (*CIDLease, error) {
	cidDir := filepath.Join(stateDir, "cids")
	if err := os.MkdirAll(cidDir, 0o755); err != nil {
		return nil, fmt.Errorf("creating cid lock dir: %w", err)
	}

	for cid := minVsockCID; cid <= maxVsockCID; cid++ {
		lockPath := filepath.Join(cidDir, fmt.Sprintf("%d.lock", cid))
		f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o644)
		if err != nil {
			continue
		}
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			_ = f.Close()
			continue
		}
		return &CIDLease{
			CID:      cid,
			lockFile: f,
			lockPath: lockPath,
		}, nil
	}
	return nil, fmt.Errorf("no available vsock CIDs in range [%d, %d]", minVsockCID, maxVsockCID)
}
