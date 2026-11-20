# Docker Actions

`actqemu` supports Docker actions (`uses: docker://<image>` and `action.yml` with `runs.using: docker`) through an isolated executor in `internal/actions/docker/`.

## Design & Requirements

- **No Host Docker Dependency**: `actqemu` never requires Docker or Podman on the host and never mounts `/var/run/docker.sock` into guest VMs.
- **Guest Container Runtime**: Docker actions execute using `docker` or `podman` installed *inside* the job's QEMU virtual machine.
- If a workflow invokes a Docker action on a base Ubuntu cloud image that does not have `docker` or `podman` preinstalled, `actqemu` fails with a clear error message rather than falling back to the host.

## Supported Features

- Direct image references (`uses: docker://alpine:3.20`).
- Local or remote `action.yml` with `runs.using: docker` (`image: docker://...` or local `Dockerfile` built inside the guest VM).
- Automatic mapping of `/github/workspace`, `/github/file_commands` (`GITHUB_ENV`, `GITHUB_OUTPUT`, `GITHUB_PATH`, `GITHUB_STATE`, `GITHUB_STEP_SUMMARY`), and `INPUT_*` environment variables.

## Limitations

- Building images inside an ephemeral VM requires outbound internet access (via QEMU user-mode networking) and takes longer than native shell or JavaScript actions.
- Job-level `container:` and `services:` blocks are not yet implemented.
