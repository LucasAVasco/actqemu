package disk

import (
	"context"
	"fmt"
	"os/exec"
)

// BuildCreateOverlayArgs constructs the qemu-img arguments to create a QCOW2 overlay
// backed by baseImagePath.
func BuildCreateOverlayArgs(baseImagePath, overlayPath, size string) []string {
	args := []string{
		"create",
		"-f", "qcow2",
		"-F", "qcow2",
		"-b", baseImagePath,
		overlayPath,
	}
	if size != "" {
		args = append(args, size)
	}
	return args
}

// CreateOverlay creates a copy-on-write QCOW2 disk image backed by baseImagePath.
func CreateOverlay(ctx context.Context, qemuImgBin, baseImagePath, overlayPath, size string) error {
	if qemuImgBin == "" {
		qemuImgBin = "qemu-img"
	}
	args := BuildCreateOverlayArgs(baseImagePath, overlayPath, size)
	cmd := exec.CommandContext(ctx, qemuImgBin, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("qemu-img create overlay failed: %w: %s", err, string(out))
	}
	return nil
}
