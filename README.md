# actqemu

`actqemu` is a standalone, local GitHub Actions workflow runner written in Go that executes each job inside an isolated **QEMU/KVM** virtual machine—without requiring Docker or Podman on the host.

## Features

- **VM-per-Job Isolation**: Each job runs in a fresh QEMU/KVM VM with an ephemeral QCOW2 copy-on-write overlay backed by SHA256-verified Ubuntu 24.04 / 22.04 cloud images.
- **Custom Guest Agent over `virtio-vsock`**: Independently buildable Go guest agent communicating over versioned gRPC/Protocol Buffers (`actqemu.guest.v1`) with streaming stdout/stderr, process-group termination, and root-jailed file transfers.
- **Spec-Compliant Expression Engine**: Hand-written lexer, AST parser, and evaluator (`${{ ... }}`) supporting all standard contexts and 12 built-in functions (`success()`, `failure()`, `always()`, `cancelled()`, `contains()`, `startsWith()`, `endsWith()`, `format()`, `join()`, `toJSON()`, `fromJSON()`, `hashFiles()`).
- **GitHub Runner Compatibility**: `GITHUB_*`/`RUNNER_*` environment variables, runner files (`GITHUB_ENV`, `GITHUB_OUTPUT`, `GITHUB_PATH`, `GITHUB_STATE`, `GITHUB_STEP_SUMMARY`, `GITHUB_EVENT_PATH`), workflow commands (`::notice::`, `::warning::`, `::error::`, `::group::`, `::add-mask::`, etc.), secret masking (`***`), `if:` conditionals, `continue-on-error`, and timeouts.
- **Actions (`uses:`)**:
  - Local & remote JavaScript actions (`node16`/`node20`/`node24`) with host-cached Node.js runtimes and `pre` → `main` → `post` (LIFO) lifecycle.
  - Composite actions executing recursively inside the current job VM.
  - Built-in local artifact & persistent cache services compatible with `actions/upload-artifact`, `actions/download-artifact`, and `actions/cache`.
  - Isolated guest-side Docker actions (`uses: docker://...` and `runs.using: docker`).
- **Multi-Job Scheduling & Events**: `strategy.matrix` (`include`, `exclude`, `fail-fast`, `max-parallel`), DAG planning with cycle detection, concurrent multi-VM scheduling (`--max-parallel`), and local event simulation (`push`, `pull_request`, `workflow_dispatch`, etc., plus `-e event.json`).

## Prerequisites (Linux Host)

- Go 1.24+
- `qemu-system-x86_64` and `qemu-img`
- `/dev/kvm` and `/dev/vhost-vsock` accessible by your user

## Installation (Non-Root User)

Install `actqemu` and `actqemu-guest-agent` side-by-side into `~/.local/bin` (no `sudo` required):

```bash
# Build and install to ~/.local/bin (override with PREFIX=/custom/dir)
make install

# Verify installation (ensure ~/.local/bin is in your PATH)
actqemu --version

# Uninstall
make uninstall
```

You can also download a prebuilt release tarball from GitHub Releases and extract both `actqemu` and `actqemu-guest-agent` into `~/.local/bin`.

### Creating a Release

Releases are built and published automatically by `.github/workflows/release.yml` when pushing a SemVer git tag:

```bash
git tag v0.1.0
git push origin v0.1.0
```

## Quick Start

```bash
# Build both the static Linux guest agent and the actqemu host CLI
make build

# List discovered workflows and jobs
./bin/actqemu --list -W testdata/workflows/milestone1.yml

# Run a workflow inside QEMU/KVM
./bin/actqemu -W testdata/workflows/milestone1.yml

# Run with secrets, variables, and custom event payload
./bin/actqemu -W testdata/workflows/milestone2.yml -s MY_SECRET=supersecret --var DEPLOY_TARGET=staging

# Inspect & clean up retained VMs, local caches, or pre-baked runner images
./bin/actqemu image prepare ubuntu-22.04
./bin/actqemu image list
./bin/actqemu vm list
./bin/actqemu vm prune
./bin/actqemu cache list
./bin/actqemu cache prune
```

## Documentation

- [Architecture](docs/architecture.md)
- [Development Guide](docs/development.md)
- [CLI Reference](docs/cli-reference.md)
- [Configuration Reference](docs/configuration.md)
- [GitHub Actions Compatibility](docs/compatibility.md)
- [Docker Actions](docs/docker-actions.md)
- [Security Considerations](docs/security.md)
- [Troubleshooting](docs/troubleshooting.md)

## License

Licensed under the [MIT License](LICENSE).

> **Disclaimer:** `actqemu` is an independent open-source project and is not affiliated with, endorsed by, or sponsored by GitHub, Inc. or Canonical Ltd. GitHub, GitHub Actions, Ubuntu, Docker, and QEMU are trademarks of their respective owners.
