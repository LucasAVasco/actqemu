package qemu

import (
	"context"
	"fmt"
	"os"
	"os/exec"
)

// Capabilities reports detected virtualization features on the host.
type Capabilities struct {
	QEMUBinary    string
	QEMUImgBinary string
	KVMAvailable  bool
	VsockHost     bool
}

// CheckPreflight verifies that the host meets requirements to run QEMU/KVM with virtio-vsock.
func CheckPreflight(_ context.Context) (*Capabilities, error) {
	caps := &Capabilities{}

	qemuBin, err := exec.LookPath("qemu-system-x86_64")
	if err != nil {
		return nil, fmt.Errorf("qemu-system-x86_64 not found in PATH: install QEMU (e.g. qemu-full / qemu-system-x86)")
	}
	caps.QEMUBinary = qemuBin

	imgBin, err := exec.LookPath("qemu-img")
	if err != nil {
		return nil, fmt.Errorf("qemu-img not found in PATH: install qemu-img")
	}
	caps.QEMUImgBinary = imgBin

	if f, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0); err != nil {
		return caps, fmt.Errorf("KVM acceleration unavailable (/dev/kvm: %w); ensure KVM is enabled and your user has access to /dev/kvm", err)
	} else {
		_ = f.Close()
		caps.KVMAvailable = true
	}

	if f, err := os.OpenFile("/dev/vhost-vsock", os.O_RDWR, 0); err != nil {
		return caps, fmt.Errorf("virtio-vsock unavailable (/dev/vhost-vsock: %w); load the vhost_vsock kernel module and ensure your user has access", err)
	} else {
		_ = f.Close()
		caps.VsockHost = true
	}

	return caps, nil
}
