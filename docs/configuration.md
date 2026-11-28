# Configuration Reference

## Configuration Files (`actqemu.yaml` & `actqemu-local.yaml`)

`actqemu` automatically loads `actqemu.yaml` from the current working directory (or a custom path via `--config` / `-c`) followed by an optional sibling `actqemu-local.yaml`.

**Precedence (lowest to highest):**
1. Built-in defaults
2. `actqemu.yaml` (committed project defaults)
3. `actqemu-local.yaml` (developer-local overrides; typically gitignored)
4. Explicitly passed CLI flags

### Example `actqemu.yaml`

```yaml
# yaml-language-server: $schema=https://raw.githubusercontent.com/LucasAVAsco/actqemu/main/json-schemas/actqemu.schema.json
cpus: 4
memory: 4G
disk-size: 30G
swap-size: 2G
max-parallel: 2
abort-on-failure: false
metrics-per-step: false
no-metrics: false
no-color: false
retain-vms: false
include-git: false
verbose: false
workflows: .github/workflows/ci.yml
event: push
vars:
  DEPLOY_ENV: local
```

A JSON Schema for `actqemu.yaml` and `actqemu-local.yaml` is available at [`json-schemas/actqemu.schema.json`](../json-schemas/actqemu.schema.json) for editor validation and autocompletion (e.g. via `yaml-language-server`).

## XDG Cache & State Directories

`actqemu` follows the XDG Base Directory Specification:

| Purpose | Default Path |
| :--- | :--- |
| Base cloud images (`ubuntu-24.04`, `ubuntu-22.04`) | `~/.cache/actqemu/images` |
| Cached remote GitHub Actions | `~/.cache/actqemu/actions` |
| Cached Node.js runtimes (`node20`, `node24`) | `~/.cache/actqemu/runtimes` |
| Persistent `actions/cache` store | `~/.cache/actqemu/cache` |
| Per-job QCOW2 overlays, seed ISOs, VM state | `~/.local/share/actqemu/vms` |
| Per-run `actions/upload-artifact` storage | `~/.local/share/actqemu/artifacts` |

Override the data directory with `XDG_DATA_HOME` and cache directory with `XDG_CACHE_HOME`.

## Environment Variables

- `ACTQEMU_GUEST_AGENT`: Explicit path to the static `actqemu-guest-agent` binary.
- `GITHUB_TOKEN`: Optional personal access token sent when downloading remote actions from GitHub (helps avoid unauthenticated API rate limits).

## Built-in Runner Image Registry

| Runner Label | Base Image |
| :--- | :--- |
| `ubuntu-24.04`, `ubuntu-latest` | Ubuntu 24.04 LTS (Noble) Cloud Image (`amd64`), SHA256-verified |
| `ubuntu-22.04` | Ubuntu 22.04 LTS (Jammy) Cloud Image (`amd64`), SHA256-verified |
