# actqemu Architecture

`actqemu` is structured around strict separation of concerns so workflow interpretation, job execution, virtualization, and guest communication evolve independently.

## Component Layers

1. **CLI (`cmd/actqemu`, `internal/config`, `internal/logging`)**
   - Parses flags and subcommands (`actqemu`, `actqemu vm list`, `actqemu vm prune`).
   - Resolves XDG cache/state paths (`~/.cache/actqemu/images`, `~/.local/share/actqemu/vms`).
2. **Workflow Engine (`internal/workflow/...`)**
   - `model`: Typed workflow, job, and step structures.
   - `parser`: YAML parser handling GitHub Actions' polymorphic fields (`on`, `runs-on`, `needs`).
   - `discovery`: Discovers `.github/workflows/*.{yml,yaml}` or explicit `-W` paths.
3. **Runner (`internal/runner/...`, `internal/workspace`)**
   - `job`: Orchestrates VM creation, boot, guest readiness, workspace upload, sequential step execution, and VM teardown.
   - `step` & `shell`: Resolves Linux shells (`bash`, `sh`, `python`, or custom `{0}` templates), uploads step scripts, and streams output.
   - `workspace`: Streams host repository files to `/home/runner/work/<repo>` while enforcing exclusions and symlink safety.
4. **Virtualization (`internal/virtualization`)**
   - Defines backend-independent `Backend` and `VM` interfaces.
   - `qemu`: Implements `Backend` using `qemu-system-x86_64`, `qemu-img` QCOW2 overlays, an Ubuntu cloud image registry with SHA256 verification, pure-Go NoCloud `cidata` ISO generation, and flock-backed vsock CID allocation.
5. **Guest Communication (`proto/guest/v1`, `internal/guest/client`, `guest-agent/`)**
   - Versioned gRPC/Protobuf API (`actqemu.guest.v1.GuestAgent`) transported over `AF_VSOCK`.
   - `guest-agent` is an independently buildable Go module (`CGO_ENABLED=0`) injected into the VM via the NoCloud seed ISO and started by `systemd` as the `runner` user.
