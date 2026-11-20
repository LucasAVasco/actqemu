# Development Guide

## Layout

- `cmd/actqemu`: Host CLI entrypoint.
- `internal/`: Host-side packages (workflow engine, runner, virtualization, workspace, guest client).
- `proto/guest/v1/`: Versioned Protocol Buffers schema and generated Go bindings.
- `guest-agent/`: Independently buildable Go module for the guest agent binary.
- `testdata/workflows/`: Workflow fixtures for unit and integration tests.

## Common Commands

```bash
# Regenerate protobuf Go code (requires protoc, protoc-gen-go, protoc-gen-go-grpc)
make proto

# Build static linux/amd64 guest agent and host CLI
make build

# Run formatting check and go vet
make lint

# Run unit tests (no KVM required)
make test-unit

# Run real QEMU/KVM integration tests (requires /dev/kvm and /dev/vhost-vsock)
make test-integration
```

## Notes on Integration Tests

The first run of `make test-integration` downloads the Ubuntu 24.04 cloud image (~600 MB) into `~/.cache/actqemu/images` and verifies its SHA256 checksum. Subsequent runs reuse the cached base image via copy-on-write QCOW2 overlays.
