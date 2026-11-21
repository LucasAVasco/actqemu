# GitHub Actions Compatibility

## Implemented Features

- **Workflows & Jobs**:
  - `name`, `on` (string, list, mapping), `env`, `defaults.run`, `concurrency`, `jobs`, `runs-on`, `needs`, `if`, `outputs`, `timeout-minutes`, `continue-on-error`.
  - `strategy.matrix` (dimensions, `include`, `exclude`, `fail-fast`, `max-parallel`).
  - Independent jobs and matrix instances execute concurrently in isolated QEMU/KVM VMs.
- **Expression Engine (`${{ ... }}`)**:
  - Contexts: `github`, `runner`, `env`, `vars`, `secrets`, `steps`, `needs`, `matrix`, `inputs`, `job`.
  - Operators: `==`, `!=`, `<`, `<=`, `>`, `>=`, `&&`, `||`, `!`, `.`, `[]`, `.*`.
  - Functions: `success()`, `failure()`, `always()`, `cancelled()`, `contains()`, `startsWith()`, `endsWith()`, `format()`, `join()`, `toJSON()`, `fromJSON()`, `hashFiles()`.
- **Runner Environment & Commands**:
  - `GITHUB_*` and `RUNNER_*` environment variables (populated locally without fabricating GitHub tokens).
  - Built-in environment identification: `vars.ACTQEMU` (`"true"` in job and step expressions), `env.ACTQEMU` (`"true"` in step expressions), and `ACTQEMU=true` in every step's process environment (shell, JavaScript, composite, and Docker actions).
  - Runner files: `GITHUB_ENV`, `GITHUB_OUTPUT`, `GITHUB_PATH`, `GITHUB_STATE`, `GITHUB_STEP_SUMMARY`, `GITHUB_EVENT_PATH` (single-line and heredoc).
  - Workflow commands: `::debug::`, `::notice::`, `::warning::`, `::error::`, `::group::`, `::endgroup::`, `::add-mask::`, `::add-matcher::`, `::remove-matcher::`.
  - Automatic secret masking (`***`) in host logs.
- **Actions (`uses:`)**:
  - Local (`./path`) and remote (`owner/repo@ref`, `owner/repo/subpath@ref`) JavaScript actions (`node16`/`node20`/`node24`) with `pre` → `main` → `post` (LIFO) lifecycle.
  - Composite actions (`runs.using: composite`) executing recursively inside the current job VM.
  - Built-in local compatibility for `actions/upload-artifact`, `actions/download-artifact`, `actions/cache`, `actions/cache/restore`, and `actions/cache/save`.
  - Isolated Docker actions (`uses: docker://...`, `runs.using: docker`) using a container runtime installed inside the guest VM.
- **Events**:
  - Local default payloads for `push`, `pull_request`, `pull_request_target`, `workflow_dispatch`, `schedule`, `release`, `workflow_call`, and `repository_dispatch`, plus `-e event.json` overrides.

## Unsupported / Out-of-Scope Features

- **GitHub Cloud APIs**: `actqemu` does not emulate GitHub REST/GraphQL APIs, OIDC token minting, deployment environments, or GitHub-hosted runner registration.
- **Job `container:` and `services:` blocks**: Not yet implemented.
- **Reusable workflows (`uses: owner/repo/.github/workflows/file.yml@ref`)**: Not yet implemented.
- **macOS and Windows runner images**: Currently Linux `x86_64` (Ubuntu 24.04 & 22.04) only.
- **VirtioFS workspace sharing**: Workspaces are currently transferred via the guest agent; VirtioFS is planned as a future optional optimization.
