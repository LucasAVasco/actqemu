# Security Considerations

`actqemu` treats all workflow definitions, repository contents, event payloads, and downloaded actions as potentially untrusted.

## Implemented Safeguards

- **Unprivileged Virtualization**: `qemu-system-x86_64` runs as the invoking user—no root privileges required.
- **VM-per-Job Isolation**: Every job runs in its own KVM virtual machine with an ephemeral copy-on-write QCOW2 disk overlay backed by a read-only base cloud image.
- **No Automatic Host Mounts**: `actqemu` does not mount host directories into runner VMs and never exposes the host Docker/Podman socket.
- **Restricted Guest Agent**: `actqemu-guest-agent` runs inside the guest as the unprivileged `runner` user, communicates over `AF_VSOCK` (not exposed on host TCP interfaces), and validates all file transfer paths against `/home/runner` and `/tmp/actqemu` (rejecting `..` traversal and escaping symlinks).
- **Safe Archive Extraction**: Remote action `.tar.gz` archives are extracted with strict path containment, symlink target validation, special-file rejection, and size/file-count caps (256 MiB / 20,000 files).
- **Verified Downloads**: Ubuntu base cloud images and Node.js runtimes are verified against official SHA256 checksums before use.
- **Secret Masking**: Secrets passed via `-s` / `--secret-file` / `--sops-file` or `::add-mask::` (including multiline secrets and error messages) are masked as `***` in host log output.
- **In-Memory SOPS Decryption & Hidden Prompts**: `--sops-file` decrypts secrets directly in memory via `sops --decrypt` without writing plaintext to disk, and `-s KEY` falls back to a hidden-echo TTY prompt when not found in environment or secret files.
- **Workspace Secret Exclusion**: Workspace transfer automatically skips `.git` (by default), `.actqemu`, and `actqemu-local.yaml` so local secret overrides are not copied into guest VMs.
- **Hardened Local Cache Service**: The HTTP cache server binds strictly to `127.0.0.1`, authenticates with a constant-time per-run bearer token, isolates caches per repository, enforces `--cache-max-size` (default `2G`) against upload/sparse-file exhaustion, and stores host files with `0700`/`0600` permissions.
- **Process Cleanup**: Non-retained VMs use Linux `Pdeathsig: SIGKILL`, handle `SIGINT`/`SIGTERM`, and delete their temporary overlay directories on exit or failure.

## Known Limitations

- **Outbound Guest Networking**: QEMU user-mode networking (`-netdev user`) allows guest workloads to initiate outbound TCP/UDP connections (including to local network endpoints reachable by the host).
- **Not a Hardened Multi-Tenant Sandbox**: While KVM provides strong kernel-level isolation compared to containers, `actqemu` is designed for local developer workflows and should not be treated as a formally audited multi-tenant security boundary.
- **Sensitive Repository Files**: Workspace transfer skips `.git` by default and ignores escaping symlinks, but any secrets stored in ordinary tracked/untracked workspace files will be copied into the guest VM.
