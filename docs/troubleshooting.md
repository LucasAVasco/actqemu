# Troubleshooting

## `/dev/kvm` Permission Denied or Missing
- Ensure hardware virtualization (Intel VT-x / AMD-V) is enabled in BIOS/UEFI.
- Verify the KVM module is loaded (`lsmod | grep kvm`) and your user has read/write access to `/dev/kvm` (typically by belonging to the `kvm` group).

## `/dev/vhost-vsock` Unavailable
- Load the kernel module: `sudo modprobe vhost_vsock`.
- Ensure your user has read/write permissions on `/dev/vhost-vsock`.

## Guest Agent Timeout During Boot
- Run with `--verbose --retain-vms` so the VM's serial console log is preserved on disk.
- Inspect the printed `console=<path>/console.log` file to view cloud-init progress and `actqemu-guest-agent.service` startup messages.
- Clean up retained VMs afterwards with `actqemu vm prune`.

## Slow First Run
- The first run downloads the Ubuntu 24.04 cloud image (~600 MB) into `~/.cache/actqemu/images` and (if using JavaScript actions) Node.js into `~/.cache/actqemu/runtimes`.
- Subsequent runs reuse these cached artifacts via copy-on-write QCOW2 overlays (~15–20s per VM boot).

## GitHub API Rate Limits When Downloading Remote Actions
- Export `GITHUB_TOKEN` in your shell before running `actqemu` to authenticate remote action tarball downloads.
