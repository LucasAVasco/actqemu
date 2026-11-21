package machine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/LucasAVAsco/actqemu/internal/virtualization"
)

// LaunchParams holds the concrete parameters used to invoke qemu-system-x86_64.
type LaunchParams struct {
	QEMUBinary string
	CPUs       int
	MemoryMB   int
	DiskPath   string
	SeedISO    string
	ConsoleLog string
	VsockCID   uint32
	EnableKVM  bool
}

// BuildQEMUArgs constructs the QEMU command-line arguments for a VM instance.
func BuildQEMUArgs(p LaunchParams) []string {
	cpus := p.CPUs
	if cpus <= 0 {
		cpus = 2
	}
	mem := p.MemoryMB
	if mem <= 0 {
		mem = 2048
	}

	args := []string{
		"-name", fmt.Sprintf("actqemu-cid-%d", p.VsockCID),
		"-machine", "q35",
		"-smp", strconv.Itoa(cpus),
		"-m", strconv.Itoa(mem),
		"-nographic",
		"-display", "none",
		"-no-reboot",
		"-drive", fmt.Sprintf("file=%s,format=qcow2,if=virtio,cache=writeback", p.DiskPath),
		"-drive", fmt.Sprintf("file=%s,format=raw,media=cdrom,readonly=on", p.SeedISO),
		"-netdev", "user,id=net0",
		"-device", "virtio-net-pci,netdev=net0",
		"-device", fmt.Sprintf("vhost-vsock-pci,guest-cid=%d", p.VsockCID),
	}

	if p.EnableKVM {
		args = append(args, "-enable-kvm", "-cpu", "host")
	} else {
		args = append(args, "-cpu", "max")
	}

	if p.ConsoleLog != "" {
		args = append(args, "-serial", fmt.Sprintf("file:%s", p.ConsoleLog))
	} else {
		args = append(args, "-serial", "none")
	}

	return args
}

// VM manages a single QEMU virtual machine process and its on-disk directory.
type VM struct {
	mu         sync.Mutex
	info       virtualization.VMInfo
	params     LaunchParams
	vmDir      string
	cidLease   *CIDLease
	cmd        *exec.Cmd
	waitDone   chan struct{}
	waitErr    error
	logger     *slog.Logger
	stderrFile *os.File
}

// NewVM constructs a VM handle ready to be started.
func NewVM(info virtualization.VMInfo, params LaunchParams, vmDir string, lease *CIDLease, logger *slog.Logger) *VM {
	if logger == nil {
		logger = slog.Default()
	}
	return &VM{
		info:     info,
		params:   params,
		vmDir:    vmDir,
		cidLease: lease,
		logger:   logger,
	}
}

func (v *VM) ID() string {
	return v.info.ID
}

func (v *VM) Info() virtualization.VMInfo {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.info
}

// Start launches the QEMU process and persists VM state metadata.
func (v *VM) Start(_ context.Context) error {
	v.mu.Lock()
	defer v.mu.Unlock()

	qemuBin := v.params.QEMUBinary
	if qemuBin == "" {
		qemuBin = "qemu-system-x86_64"
	}

	args := BuildQEMUArgs(v.params)
	v.logger.Debug("launching qemu", "id", v.info.ID, "bin", qemuBin, "args", args)

	cmd := exec.Command(qemuBin, args...)
	if !v.info.Retained {
		// Ensure non-retained VMs are killed if the parent actqemu process dies unexpectedly.
		cmd.SysProcAttr = &syscall.SysProcAttr{
			Pdeathsig: syscall.SIGKILL,
		}
	} else {
		// Retained VMs run in their own session so they survive after actqemu exits.
		cmd.SysProcAttr = &syscall.SysProcAttr{
			Setsid: true,
		}
	}

	stderrLogPath := filepath.Join(v.vmDir, "qemu-stderr.log")
	stderrFile, err := os.OpenFile(stderrLogPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return fmt.Errorf("creating qemu stderr log: %w", err)
	}
	cmd.Stderr = stderrFile
	v.stderrFile = stderrFile

	if err := cmd.Start(); err != nil {
		_ = stderrFile.Close()
		v.info.Status = virtualization.VMStatusFailed
		_ = v.saveStateLocked()
		return fmt.Errorf("starting qemu: %w", err)
	}

	v.cmd = cmd
	v.info.PID = cmd.Process.Pid
	v.info.Status = virtualization.VMStatusRunning
	v.waitDone = make(chan struct{})

	if err := v.saveStateLocked(); err != nil {
		v.logger.Warn("failed to persist vm state", "id", v.info.ID, "error", err)
	}

	go func() {
		err := cmd.Wait()
		v.mu.Lock()
		v.waitErr = err
		if v.info.Status == virtualization.VMStatusRunning {
			if err != nil {
				v.info.Status = virtualization.VMStatusFailed
			} else {
				v.info.Status = virtualization.VMStatusStopped
			}
			_ = v.saveStateLocked()
		}
		if v.stderrFile != nil {
			_ = v.stderrFile.Close()
			v.stderrFile = nil
		}
		v.mu.Unlock()
		close(v.waitDone)
	}()

	return nil
}

// Wait blocks until the QEMU process exits or ctx is cancelled.
func (v *VM) Wait(ctx context.Context) error {
	v.mu.Lock()
	waitDone := v.waitDone
	v.mu.Unlock()
	if waitDone == nil {
		return nil
	}
	select {
	case <-waitDone:
		v.mu.Lock()
		defer v.mu.Unlock()
		return v.waitErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Stop terminates the QEMU process gracefully (SIGTERM) with a SIGKILL fallback.
func (v *VM) Stop(ctx context.Context) error {
	v.mu.Lock()
	cmd := v.cmd
	waitDone := v.waitDone
	v.mu.Unlock()

	if cmd == nil || cmd.Process == nil {
		return nil
	}

	// Check if already exited.
	select {
	case <-waitDone:
		return nil
	default:
	}

	v.logger.Debug("stopping qemu vm", "id", v.info.ID, "pid", cmd.Process.Pid)
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil && !errors.Is(err, os.ErrProcessDone) {
		v.logger.Warn("failed sending SIGTERM to qemu", "id", v.info.ID, "error", err)
	}

	stopTimer := time.NewTimer(10 * time.Second)
	defer stopTimer.Stop()

	select {
	case <-waitDone:
	case <-stopTimer.C:
		v.logger.Warn("qemu did not stop in time, sending SIGKILL", "id", v.info.ID, "pid", cmd.Process.Pid)
		_ = cmd.Process.Kill()
		<-waitDone
	case <-ctx.Done():
		_ = cmd.Process.Kill()
		<-waitDone
	}

	v.mu.Lock()
	v.info.Status = virtualization.VMStatusStopped
	_ = v.saveStateLocked()
	v.mu.Unlock()
	return nil
}

// Cleanup releases the CID lease and deletes the VM overlay directory unless retained.
func (v *VM) Cleanup() error {
	v.mu.Lock()
	retained := v.info.Retained
	vmDir := v.vmDir
	lease := v.cidLease
	v.mu.Unlock()

	if retained {
		// Keep CID lease file removed only when stopped; keep VM files on disk for inspection.
		return nil
	}

	if lease != nil {
		lease.Release()
	}
	if vmDir != "" {
		return os.RemoveAll(vmDir)
	}
	return nil
}

func (v *VM) saveStateLocked() error {
	data, err := json.MarshalIndent(v.info, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(v.vmDir, "state.json"), data, 0o644)
}
