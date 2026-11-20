# actqemu

`actqemu` is a standalone, local GitHub Actions workflow runner written in Go that executes each job inside an isolated **QEMU/KVM** virtual machine—without requiring Docker or Podman on the host.

## Current Status (Milestone 1)

### Implemented
- Workflow discovery (`.github/workflows/*.yml`, `*.yaml`, or `-W <path>`) and YAML parsing (`name`, `on`, `env`, `jobs`, `runs-on`, `steps`, `run`, `shell`, `working-directory`).
- QEMU/KVM virtualization backend with:
  - Automatic Ubuntu 24.04 / 22.04 cloud image download, caching (`~/.cache/actqemu/images`), and SHA256 verification.
  - Per-job copy-on-write QCOW2 disk overlays (`qemu-img`).
  - Pure-Go NoCloud (`cidata`) seed ISO generation that provisions an unprivileged `runner` user and starts `actqemu-guest-agent`.
  - User-mode networking (`-netdev user`) and unprivileged QEMU execution.
  - VM retention (`--retain-vms`) and inspection/cleanup (`actqemu vm list`, `actqemu vm prune`).
- Standalone `actqemu-guest-agent` communicating over **virtio-vsock** with a versioned **gRPC / Protocol Buffers** API (`actqemu.guest.v1`).
- Live stdout/stderr streaming, process-group termination, and path-validated file upload/download.
- Host-to-guest workspace transfer preserving executable permissions and safe relative symlinks.
- Sequential shell step execution within a shared job VM.

### Planned (Upcoming Milestones)
- Expression evaluation (`${{ ... }}`) and built-in functions (`success()`, `failure()`, `contains()`, `hashFiles()`, etc.).
- Full GitHub runner compatibility layer (`GITHUB_ENV`, `GITHUB_OUTPUT`, `GITHUB_PATH`, `GITHUB_STATE`, workflow commands, secret masking).
- Local & remote JavaScript actions (`uses:`), composite actions, and isolated Docker actions.
- Job dependency DAGs (`needs`), concurrent job scheduling, `strategy.matrix`, and GitHub event simulation (`-e event.json`).
- Local artifact and cache services (`actions/upload-artifact`, `actions/download-artifact`, `actions/cache`).

## Prerequisites (Linux Host)
- Go 1.24+
- `qemu-system-x86_64` and `qemu-img`
- `/dev/kvm` (KVM hardware virtualization) accessible by your user
- `/dev/vhost-vsock` (`vhost_vsock` kernel module loaded and accessible by your user)

## Build & Run

```bash
# Build both the static Linux guest agent and the actqemu host CLI
make build

# List discovered workflows and jobs
./bin/actqemu --list -W testdata/workflows/milestone1.yml

# Execute a workflow inside a QEMU/KVM VM
./bin/actqemu -W testdata/workflows/milestone1.yml

# Retain the VM after execution for debugging
./bin/actqemu -W testdata/workflows/milestone1.yml --retain-vms
./bin/actqemu vm list
./bin/actqemu vm prune
```

## Security Notes
- QEMU runs unprivileged without mounting host filesystems or exposing a host Docker socket.
- Each job runs in a fresh ephemeral QCOW2 overlay backed by a read-only base cloud image.
- `actqemu-guest-agent` runs inside the guest as the unprivileged `runner` user and restricts file transfers to `/home/runner` and `/tmp/actqemu`.
- QEMU user-mode networking allows outbound guest internet access; treat untrusted workflows accordingly and do not rely on `actqemu` as a hardened multi-tenant sandbox.
