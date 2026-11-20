# actqemu

`actqemu` is a standalone, local GitHub Actions workflow runner written in Go that executes each job inside an isolated **QEMU/KVM** virtual machine—without requiring Docker or Podman on the host.

## Current Status (Milestone 3)

### Implemented
- **Workflow Engine**:
  - Workflow discovery (`.github/workflows/*.yml`, `*.yaml`, or `-W <path>`) and YAML parsing (`name`, `on`, `env`, `defaults`, `jobs`, `runs-on`, `if`, `outputs`, `steps`, `run`, `uses`, `with`, `shell`, `working-directory`, `continue-on-error`, `timeout-minutes`).
  - Spec-compliant expression lexer, AST parser, and evaluator (`${{ ... }}`) with contexts (`github`, `runner`, `env`, `vars`, `secrets`, `steps`, `needs`, `matrix`, `inputs`, `job`) and built-in functions (`success()`, `failure()`, `always()`, `cancelled()`, `contains()`, `startsWith()`, `endsWith()`, `format()`, `join()`, `toJSON()`, `fromJSON()`, `hashFiles()`).
- **JavaScript Actions (`uses:`)**:
  - Local (`./path`) and remote (`owner/repo@ref`, `owner/repo/subpath@ref`) action resolution with safe `.tar.gz` extraction and local caching (`~/.cache/actqemu/actions`).
  - `action.yml` / `action.yaml` validation, input defaults (`INPUT_*`), action state (`STATE_*`), and full **`pre` → `main` → `post` (LIFO)** lifecycle execution inside the guest VM.
  - Host-cached, SHA256-verified official Node.js Linux x64 runtimes (`node20`, `node24`) streamed on-demand into the guest VM over `virtio-vsock`.
- **GitHub Runner Compatibility Layer**:
  - Standard `GITHUB_*` and `RUNNER_*` environment variables populated from local git metadata (without fabricating GitHub server tokens).
  - Runner special files (`GITHUB_ENV`, `GITHUB_OUTPUT`, `GITHUB_PATH`, `GITHUB_STATE`, `GITHUB_STEP_SUMMARY`, `GITHUB_EVENT_PATH`) with single-line and heredoc syntax, applied strictly at step boundaries.
  - Workflow commands (`::debug::`, `::notice::`, `::warning::`, `::error::`, `::group::`, `::endgroup::`, `::add-mask::`, `::add-matcher::`, `::remove-matcher::`) and automatic secret masking in host logs.
  - Conditional step execution (`if:`), `continue-on-error` (`outcome` vs. `conclusion`), and step/job timeouts.
- **QEMU/KVM Virtualization & Guest Agent**:
  - Automatic Ubuntu 24.04 / 22.04 cloud image download, caching (`~/.cache/actqemu/images`), and SHA256 verification.
  - Per-job copy-on-write QCOW2 overlays, pure-Go NoCloud seed ISO generation, user-mode networking, and VM retention (`--retain-vms`, `actqemu vm list`, `actqemu vm prune`).
  - Standalone `actqemu-guest-agent` communicating over **virtio-vsock** with a versioned **gRPC / Protocol Buffers** API (`actqemu.guest.v1`).
  - Host-to-guest workspace transfer preserving executable permissions and safe relative symlinks.

### Planned (Upcoming Milestones)
- Composite actions, job dependency DAGs (`needs`), concurrent job scheduling, `strategy.matrix`, and rich event simulation (Milestone 4).
- Local artifact and cache services (`actions/upload-artifact`, `actions/download-artifact`, `actions/cache`), isolated Docker actions, and pre-baked base image caching (Milestone 5).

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

# Execute a workflow with secrets, variables, and custom event payload
./bin/actqemu -W testdata/workflows/milestone2.yml -s MY_SECRET=supersecret --var DEPLOY_TARGET=staging

# Retain the VM after execution for debugging
./bin/actqemu -W testdata/workflows/milestone1.yml --retain-vms
./bin/actqemu vm list
./bin/actqemu vm prune
```

## Security Notes
- QEMU runs unprivileged without mounting host filesystems or exposing a host Docker socket.
- Each job runs in a fresh ephemeral QCOW2 overlay backed by a read-only base cloud image.
- `actqemu-guest-agent` runs inside the guest as the unprivileged `runner` user and restricts file transfers to `/home/runner` and `/tmp/actqemu`.
- Secrets supplied via `-s` / `--secret-file` or `::add-mask::` are masked as `***` in host logs.
- QEMU user-mode networking allows outbound guest internet access; treat untrusted workflows accordingly and do not rely on `actqemu` as a hardened multi-tenant sandbox.
