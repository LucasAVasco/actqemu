package qemu

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"syscall"
	"time"

	"github.com/LucasAVAsco/actqemu/internal/virtualization"
	"github.com/LucasAVAsco/actqemu/internal/virtualization/qemu/cloudinit"
	"github.com/LucasAVAsco/actqemu/internal/virtualization/qemu/disk"
	"github.com/LucasAVAsco/actqemu/internal/virtualization/qemu/image"
	"github.com/LucasAVAsco/actqemu/internal/virtualization/qemu/machine"
)

// Backend implements virtualization.Backend using QEMU/KVM, QCOW2 overlays, and cloud-init.
type Backend struct {
	imageManager *image.Manager
	stateDir     string
	logger       *slog.Logger
	caps         *Capabilities
}

// NewBackend creates a new QEMU virtualization backend.
func NewBackend(imageCacheDir, vmStateDir string, logger *slog.Logger) *Backend {
	if logger == nil {
		logger = slog.Default()
	}
	return &Backend{
		imageManager: image.NewManager(imageCacheDir, image.DefaultRegistry(), logger),
		stateDir:     vmStateDir,
		logger:       logger,
	}
}

// Preflight checks host QEMU, KVM, and vsock prerequisites.
func (b *Backend) Preflight(ctx context.Context) error {
	caps, err := CheckPreflight(ctx)
	if err != nil {
		return err
	}
	b.caps = caps
	return nil
}

// CreateVM provisions a new QCOW2 overlay, NoCloud seed ISO, and VM instance.
func (b *Backend) CreateVM(ctx context.Context, cfg virtualization.VMConfig) (virtualization.VM, error) {
	if b.caps == nil {
		if err := b.Preflight(ctx); err != nil {
			return nil, err
		}
	}

	baseImagePath, spec, err := b.imageManager.Ensure(ctx, cfg.RunnerLabel)
	if err != nil {
		return nil, err
	}

	vmID := cfg.ID
	if vmID == "" {
		vmID = generateVMID()
	}

	vmDir := filepath.Join(b.stateDir, vmID)
	if err := os.MkdirAll(vmDir, 0o700); err != nil {
		return nil, fmt.Errorf("creating vm directory %q: %w", vmDir, err)
	}

	cleanupOnErr := func() {
		_ = os.RemoveAll(vmDir)
	}

	overlayPath := filepath.Join(vmDir, "disk.qcow2")
	diskSize := cfg.DiskSize
	if diskSize == "" {
		diskSize = "20G"
	}
	if err := disk.CreateOverlay(ctx, b.caps.QEMUImgBinary, baseImagePath, overlayPath, diskSize); err != nil {
		cleanupOnErr()
		return nil, err
	}

	vsockPort := cfg.VsockPort
	if vsockPort == 0 {
		vsockPort = 50051
	}

	seedISOPath := filepath.Join(vmDir, "seed.iso")
	if err := cloudinit.CreateSeedISO(seedISOPath, cloudinit.SeedConfig{
		InstanceID:     vmID,
		Hostname:       "actqemu-" + vmID[:min(8, len(vmID))],
		GuestAgentPath: cfg.GuestAgentPath,
		VsockPort:      vsockPort,
		SwapSize:       cfg.SwapSize,
	}); err != nil {
		cleanupOnErr()
		return nil, err
	}

	cidLease, err := machine.AllocateCID(b.stateDir)
	if err != nil {
		cleanupOnErr()
		return nil, err
	}

	consoleLog := filepath.Join(vmDir, "console.log")
	info := virtualization.VMInfo{
		ID:         vmID,
		Image:      spec.Name,
		Runner:     cfg.RunnerLabel,
		DiskPath:   overlayPath,
		SeedISO:    seedISOPath,
		ConsoleLog: consoleLog,
		VsockCID:   cidLease.CID,
		VsockPort:  vsockPort,
		Status:     virtualization.VMStatusCreated,
		Retained:   cfg.Retain,
		CreatedAt:  time.Now().UTC(),
	}

	params := machine.LaunchParams{
		QEMUBinary: b.caps.QEMUBinary,
		CPUs:       cfg.CPUs,
		MemoryMB:   cfg.MemoryMB,
		DiskPath:   overlayPath,
		SeedISO:    seedISOPath,
		ConsoleLog: consoleLog,
		VsockCID:   cidLease.CID,
		EnableKVM:  b.caps.KVMAvailable,
	}

	return machine.NewVM(info, params, vmDir, cidLease, b.logger), nil
}

// ListVMs reads persisted VM state files from stateDir and updates liveness status.
func (b *Backend) ListVMs(_ context.Context) ([]virtualization.VMInfo, error) {
	entries, err := os.ReadDir(b.stateDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}

	var result []virtualization.VMInfo
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == "cids" {
			continue
		}
		statePath := filepath.Join(b.stateDir, entry.Name(), "state.json")
		data, err := os.ReadFile(statePath)
		if err != nil {
			continue
		}
		var info virtualization.VMInfo
		if err := json.Unmarshal(data, &info); err != nil {
			continue
		}
		if info.Status == virtualization.VMStatusRunning && info.PID > 0 && !processAlive(info.PID) {
			info.Status = virtualization.VMStatusStopped
		}
		result = append(result, info)
	}

	sort.Slice(result, func(i, j int) bool {
		return result[i].CreatedAt.Before(result[j].CreatedAt)
	})
	return result, nil
}

// PruneVMs stops any retained/orphaned VMs and deletes their state directories.
func (b *Backend) PruneVMs(ctx context.Context) (int, error) {
	vms, err := b.ListVMs(ctx)
	if err != nil {
		return 0, err
	}

	removed := 0
	for _, info := range vms {
		if info.PID > 0 && processAlive(info.PID) {
			_ = syscall.Kill(info.PID, syscall.SIGTERM)
			time.Sleep(500 * time.Millisecond)
			if processAlive(info.PID) {
				_ = syscall.Kill(info.PID, syscall.SIGKILL)
			}
		}
		vmDir := filepath.Join(b.stateDir, info.ID)
		if err := os.RemoveAll(vmDir); err != nil {
			return removed, fmt.Errorf("removing vm dir %q: %w", vmDir, err)
		}
		removed++
	}
	return removed, nil
}

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func generateVMID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("vm-%s", hex.EncodeToString(b[:]))
}
