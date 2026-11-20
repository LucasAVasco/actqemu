# Security Considerations

`actqemu` treats all workflow definitions, repository contents, event payloads, and downloaded actions as potentially untrusted.

## Implemented Safeguards

- **Unprivileged Virtualization**: `qemu-system-x86_64` runs as the invoking user—no root privileges required.
- **VM-per-Job Isolation**: Every job runs in its own KVM virtual machine with an ephemeral copy-on-write QCOW2 disk overlay backed by a read-only base cloud image.
- **No Automatic Host Mounts**: `actqemu` does not mount host directories into runner VMs and never exposes the host Docker/Podman socket.
- **Restricted Guest Agent**: `actqemu-guest-agent` runs inside the guest as the unprivileged `runner` user, communicates over `AF_VSOCK` (not exposed on host TCP interfaces), and validates all file transfer paths against `/home/runner` and `/tmp/actqemu` (rejecting `..` traversal and escaping symlinks).
- **Safe Archive Extraction**: Remote action `.tar.gz` archives are extracted with strict path containment, symlink target validation, special-file rejection, and size/file-count caps (256 MiB / 20,000 files).
- **Verified Downloads**: Ubuntu base cloud images and Node.js runtimes are verified against official SHA256 checksums before use.
- **Secret Masking**: Secrets passed via `-s` / `--secret-file` or `::add-mask::` are masked as `***` in host log output.
- **Process Cleanup**: Non-retained VMs use Linux `Pdeathsig: SIGKILL`, handle `SIGINT`/`SIGTERM`, and delete their temporary overlay directories on exit or failure.

## Known Limitations

- **Outbound Guest Networking**: QEMU user-mode networking (`-netdev user`) allows guest workloads to initiate outbound TCP/UDP connections (including to local network endpoints reachable by the host).
- **Not a Hardened Multi-Tenant Sandbox**: While KVM provides strong kernel-level isolation compared to containers, `actqemu` is designed for local developer workflows and should not be treated as a formally audited multi-tenant security boundary.
- **Sensitive Repository Files**: Workspace transfer skips `.git` by default and ignores escaping symlinks, but any secrets stored in ordinary tracked/untracked workspace files will be copied into the guest VM.
