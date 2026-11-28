package qemu

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	guestclient "github.com/LucasAVAsco/actqemu/internal/guest/client"
	"github.com/LucasAVAsco/actqemu/internal/virtualization"
	"github.com/LucasAVAsco/actqemu/internal/virtualization/qemu/cloudinit"
	"github.com/LucasAVAsco/actqemu/internal/virtualization/qemu/disk"
	"github.com/LucasAVAsco/actqemu/internal/virtualization/qemu/image"
	"github.com/LucasAVAsco/actqemu/internal/virtualization/qemu/machine"
)

// PrepareOptions configures baking a reusable prepared runner image.
type PrepareOptions struct {
	RunnerLabel    string
	CPUs           int
	MemoryMB       int
	SwapSize       string
	GuestAgentPath string
	Force          bool
	Output         io.Writer
}

// ImageManager exposes the underlying image manager for listing and cleanup.
func (b *Backend) ImageManager() *image.Manager {
	return b.imageManager
}

// ProvisionScript returns the shell script executed inside the temporary VM during image preparation.
func ProvisionScript() string {
	return `set -euo pipefail
export DEBIAN_FRONTEND=noninteractive

echo "==> Updating apt package index..."
sudo apt-get update -y

echo "==> Installing GitHub runner essentials and Docker..."
sudo apt-get install -y --no-install-recommends \
  git curl wget jq make build-essential ca-certificates gnupg \
  unzip zip tar xz-utils pkg-config \
  docker.io docker-compose

# Install docker-compose-v2 plugin if available in this Ubuntu release.
sudo apt-get install -y --no-install-recommends docker-compose-v2 2>/dev/null || true

echo "==> Configuring runner user for Docker..."
sudo usermod -aG docker runner
sudo systemctl enable docker

echo "==> Installing Node.js 20 LTS (with npm and latest corepack)..."
NODE_VER="v20.19.0"
curl -fsSL "https://nodejs.org/dist/${NODE_VER}/node-${NODE_VER}-linux-x64.tar.gz" -o /tmp/node.tar.gz
sudo tar -C /usr/local --strip-components=1 -xzf /tmp/node.tar.gz
rm -f /tmp/node.tar.gz
sudo npm install -g corepack@latest
sudo corepack enable
sudo chgrp -R runner /usr/local/bin /usr/local/lib/node_modules
sudo chmod -R g+w /usr/local/bin /usr/local/lib/node_modules
node --version
npm --version
corepack --version

echo "==> Preparing runner directories..."
sudo mkdir -p /home/runner/work /tmp/actqemu /opt/hostedtoolcache
sudo chown -R runner:runner /home/runner/work /tmp/actqemu /opt/hostedtoolcache

echo "==> Cleaning apt caches..."
sudo apt-get clean
sudo rm -rf /var/lib/apt/lists/*
echo "==> Cleaning temporary prepare swapfile..."
sudo swapoff /swapfile 2>/dev/null || true
sudo rm -f /swapfile
sudo systemctl disable actqemu-guest-agent.service 2>/dev/null || true
sudo sync
echo "==> Provisioning complete."
`
}

// PrepareImage boots a temporary VM from the stock Ubuntu cloud image, installs common
// GitHub Actions runner tools (Docker, Node.js/corepack, git, make, build-essential, guest agent),
// shuts down cleanly, and saves a standalone prepared QCOW2 base image.
func (b *Backend) PrepareImage(ctx context.Context, opts PrepareOptions) (string, error) {
	out := opts.Output
	if out == nil {
		out = io.Discard
	}
	if err := b.Preflight(ctx); err != nil {
		return "", err
	}

	preparedPath, spec, err := b.imageManager.PreparedPath(opts.RunnerLabel)
	if err != nil {
		return "", err
	}
	if !opts.Force {
		if info, err := os.Stat(preparedPath); err == nil && info.Size() > 0 {
			fmt.Fprintf(out, "Prepared image for %s already exists at %s (use --force to rebuild).\n", spec.Name, preparedPath)
			return preparedPath, nil
		}
	}

	baseImagePath, _, err := b.imageManager.EnsureBase(ctx, opts.RunnerLabel)
	if err != nil {
		return "", err
	}

	vmID := "prepare-" + generateVMID()
	vmDir := filepath.Join(b.stateDir, vmID)
	if err := os.MkdirAll(vmDir, 0o755); err != nil {
		return "", fmt.Errorf("creating prepare vm dir: %w", err)
	}
	defer os.RemoveAll(vmDir)

	overlayPath := filepath.Join(vmDir, "disk.qcow2")
	if err := disk.CreateOverlay(ctx, b.caps.QEMUImgBinary, baseImagePath, overlayPath, "20G"); err != nil {
		return "", err
	}

	swapSize := opts.SwapSize
	if swapSize == "" {
		swapSize = "2G"
	}

	seedISOPath := filepath.Join(vmDir, "seed.iso")
	if err := cloudinit.CreateSeedISO(seedISOPath, cloudinit.SeedConfig{
		InstanceID:     vmID,
		Hostname:       "actqemu-prepare",
		GuestAgentPath: opts.GuestAgentPath,
		VsockPort:      guestclient.DefaultVsockPort,
		SwapSize:       swapSize,
	}); err != nil {
		return "", err
	}

	cidLease, err := machine.AllocateCID(b.stateDir)
	if err != nil {
		return "", err
	}
	defer cidLease.Release()

	cpus := opts.CPUs
	if cpus <= 0 {
		cpus = 2
	}
	mem := opts.MemoryMB
	if mem <= 0 {
		mem = 2048
	}

	consoleLog := filepath.Join(vmDir, "console.log")
	vm := machine.NewVM(virtualization.VMInfo{
		ID:         vmID,
		Image:      spec.Name,
		Runner:     opts.RunnerLabel,
		DiskPath:   overlayPath,
		SeedISO:    seedISOPath,
		ConsoleLog: consoleLog,
		VsockCID:   cidLease.CID,
		VsockPort:  guestclient.DefaultVsockPort,
		Status:     virtualization.VMStatusCreated,
		CreatedAt:  time.Now().UTC(),
	}, machine.LaunchParams{
		QEMUBinary: b.caps.QEMUBinary,
		CPUs:       cpus,
		MemoryMB:   mem,
		DiskPath:   overlayPath,
		SeedISO:    seedISOPath,
		ConsoleLog: consoleLog,
		VsockCID:   cidLease.CID,
		EnableKVM:  b.caps.KVMAvailable,
	}, vmDir, cidLease, b.logger)

	fmt.Fprintf(out, "==> Booting temporary VM to prepare %s (cpus=%d, memory=%dM, swap=%s)...\n", spec.Name, cpus, mem, swapSize)
	if err := vm.Start(ctx); err != nil {
		return "", err
	}
	defer func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = vm.Stop(stopCtx)
	}()

	gClient, err := guestclient.DialVsock(cidLease.CID, guestclient.DefaultVsockPort)
	if err != nil {
		return "", err
	}
	defer gClient.Close()

	readyCtx, readyCancel := context.WithTimeout(ctx, 3*time.Minute)
	if _, err := gClient.WaitReady(readyCtx); err != nil {
		readyCancel()
		return "", fmt.Errorf("guest agent did not become ready (console: %s): %w", consoleLog, err)
	}
	readyCancel()

	execRes, err := gClient.Execute(ctx, guestclient.ExecOptions{
		ExecutionID: "prepare-provision",
		Executable:  "bash",
		Args:        []string{"-c", ProvisionScript()},
		Stdout:      out,
		Stderr:      out,
	})
	if err != nil {
		return "", fmt.Errorf("running provisioning script: %w", err)
	}
	if execRes.ExitCode != 0 {
		return "", fmt.Errorf("provisioning script exited with code %d", execRes.ExitCode)
	}

	fmt.Fprintf(out, "==> Powering off temporary VM cleanly...\n")
	// Power off the guest cleanly so the filesystem is flushed before converting the disk.
	powCtx, powCancel := context.WithTimeout(context.Background(), 5*time.Second)
	_, _ = gClient.Execute(powCtx, guestclient.ExecOptions{
		ExecutionID: "prepare-poweroff",
		Executable:  "sudo",
		Args:        []string{"poweroff"},
	})
	powCancel()

	waitCtx, waitCancel := context.WithTimeout(ctx, 30*time.Second)
	_ = vm.Wait(waitCtx)
	waitCancel()
	_ = vm.Stop(ctx)

	fmt.Fprintf(out, "==> Converting prepared disk to standalone QCOW2 (%s)...\n", preparedPath)
	if err := os.MkdirAll(filepath.Dir(preparedPath), 0o755); err != nil {
		return "", err
	}
	tmpPrepared := preparedPath + ".tmp"
	_ = os.Remove(tmpPrepared)
	if err := disk.ConvertToStandalone(ctx, b.caps.QEMUImgBinary, overlayPath, tmpPrepared); err != nil {
		_ = os.Remove(tmpPrepared)
		return "", err
	}
	if err := os.Rename(tmpPrepared, preparedPath); err != nil {
		_ = os.Remove(tmpPrepared)
		return "", err
	}

	fmt.Fprintf(out, "==> Prepared image ready: %s\n", preparedPath)
	return preparedPath, nil
}
