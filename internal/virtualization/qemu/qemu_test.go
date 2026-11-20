package qemu_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/LucasAVAsco/actqemu/internal/virtualization/qemu/cloudinit"
	"github.com/LucasAVAsco/actqemu/internal/virtualization/qemu/disk"
	"github.com/LucasAVAsco/actqemu/internal/virtualization/qemu/image"
	"github.com/LucasAVAsco/actqemu/internal/virtualization/qemu/machine"
)

func TestBuildCreateOverlayArgs(t *testing.T) {
	args := disk.BuildCreateOverlayArgs("/base/ubuntu.qcow2", "/tmp/overlay.qcow2", "20G")
	want := []string{"create", "-f", "qcow2", "-F", "qcow2", "-b", "/base/ubuntu.qcow2", "/tmp/overlay.qcow2", "20G"}
	if !slices.Equal(args, want) {
		t.Fatalf("got args %v, want %v", args, want)
	}
}

func TestBuildQEMUArgs(t *testing.T) {
	args := machine.BuildQEMUArgs(machine.LaunchParams{
		CPUs:       4,
		MemoryMB:   4096,
		DiskPath:   "/vms/1/disk.qcow2",
		SeedISO:    "/vms/1/seed.iso",
		ConsoleLog: "/vms/1/console.log",
		VsockCID:   105,
		EnableKVM:  true,
	})
	joined := strings.Join(args, " ")
	for _, needle := range []string{
		"-smp 4",
		"-m 4096",
		"-enable-kvm",
		"vhost-vsock-pci,guest-cid=105",
		"file=/vms/1/disk.qcow2,format=qcow2,if=virtio",
		"file=/vms/1/seed.iso,format=raw,media=cdrom,readonly=on",
		"-netdev user,id=net0",
	} {
		if !strings.Contains(joined, needle) {
			t.Errorf("expected QEMU args to contain %q; full args: %s", needle, joined)
		}
	}
}

func TestCreateSeedISO(t *testing.T) {
	tmp := t.TempDir()
	fakeAgent := filepath.Join(tmp, "actqemu-guest-agent")
	if err := os.WriteFile(fakeAgent, []byte("#!/bin/sh\necho fake-agent\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	isoPath := filepath.Join(tmp, "seed.iso")
	err := cloudinit.CreateSeedISO(isoPath, cloudinit.SeedConfig{
		InstanceID:     "vm-test-1",
		Hostname:       "actqemu-test",
		GuestAgentPath: fakeAgent,
		VsockPort:      50051,
	})
	if err != nil {
		t.Fatalf("CreateSeedISO failed: %v", err)
	}
	info, err := os.Stat(isoPath)
	if err != nil {
		t.Fatalf("stat seed.iso: %v", err)
	}
	if info.Size() == 0 {
		t.Fatalf("seed.iso is empty")
	}
}

func TestImageRegistryResolve(t *testing.T) {
	reg := image.DefaultRegistry()
	spec, err := reg.Resolve("ubuntu-24.04")
	if err != nil || spec.Name != "ubuntu-24.04" {
		t.Fatalf("Resolve(ubuntu-24.04) = %+v, %v", spec, err)
	}
	alias, err := reg.Resolve("ubuntu-latest")
	if err != nil || alias.Name != "ubuntu-24.04" {
		t.Fatalf("Resolve(ubuntu-latest) = %+v, %v", alias, err)
	}
	if _, err := reg.Resolve("windows-2022"); err == nil {
		t.Fatalf("expected error for unsupported runner image")
	}
}

func TestAllocateCID(t *testing.T) {
	stateDir := t.TempDir()
	l1, err := machine.AllocateCID(stateDir)
	if err != nil {
		t.Fatalf("AllocateCID 1 failed: %v", err)
	}
	defer l1.Release()

	l2, err := machine.AllocateCID(stateDir)
	if err != nil {
		t.Fatalf("AllocateCID 2 failed: %v", err)
	}
	defer l2.Release()

	if l1.CID == l2.CID {
		t.Fatalf("expected distinct CIDs, both got %d", l1.CID)
	}
}
