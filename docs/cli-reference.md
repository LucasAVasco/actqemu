# CLI Reference

## Root Command

```bash
actqemu [event] [flags]
```

If `[event]` is omitted, `push` is used by default.

### Flags

| Flag | Short | Default | Description |
| :--- | :--- | :--- | :--- |
| `--config <path>` | `-c` | `./actqemu.yaml` | Path to `actqemu.yaml` config file (sibling `actqemu-local.yaml` overrides it) |
| `--workflows <path>` | `-W` | `.github/workflows` | Workflow file or directory to execute |
| `--job <id>` | `-j` | `""` | Run only the specified job ID and its transitive `needs` dependencies |
| `--eventpath <file>` | `-e` | `""` | JSON file merged over default local event payload |
| `--secret <KEY[=VAL]>` | `-s` | `[]` | Provide secret (`KEY=VALUE`, or `KEY` to read from env, SOPS/secret files, or hidden TTY prompt) |
| `--secret-file <path>` | | `""` | Load secrets from a dotenv-style file |
| `--sops-file <path>` | | `[]` | Decrypt secrets in-memory from a SOPS-encrypted YAML/JSON/dotenv file (repeatable) |
| `--var <KEY=VAL>` | | `[]` | Provide workflow variable (`${{ vars.* }}`, repeatable) |
| `--list` | | `false` | List discovered workflows, jobs, runners, and triggers |
| `--cpus <n>` | | `2` | Number of vCPUs allocated per job VM |
| `--memory <size>` | | `4G` | Memory allocated per job VM (e.g. `2G`, `4G`, `8192M`) |
| `--disk-size <size>` | | `20G` | Disk size allocated per job VM (e.g. `20G`, `40G`) |
| `--swap-size <size>` | | `2G` | Swap size allocated per job VM (e.g. `2G`, `4G`, or `0` to disable) |
| `--cache-max-size <size>` | | `2G` | Maximum size per HTTP cache entry (e.g. `2G`, `512M`, or `0` for unlimited) |
| `--max-parallel <n>` | | `2` | Maximum number of concurrent job VMs |
| `--abort-on-failure` | | `false` | Abort all running jobs and skip queued jobs on the first failure |
| `--metrics-per-step` | | `false` | Show VM resource usage metrics per step in addition to per job |
| `--no-metrics` | | `false` | Disable VM resource usage collection and display in the summary |
| `--retain-vms` | | `false` | Keep VMs running and preserve disks after execution for debugging |
| `--no-color` | | `false` | Disable ANSI color output in job logs and execution summary |
| `--verbose` | `-v` | `false` | Enable debug logging and `::debug::` workflow commands |
| `--guest-agent <path>` | | auto | Path to compiled `actqemu-guest-agent` binary |
| `--include-git` | | `false` | Include `.git` directory during workspace transfer |

## Subcommands

### VM Management
```bash
actqemu vm list   # Show retained or running VMs (ID, image, status, PID, CID, disk)
actqemu vm prune  # Stop and remove all retained or orphaned VMs
```

### Cache Management
```bash
actqemu cache list   # List persistent local cache entries
actqemu cache prune  # Delete all local cache entries
```

### Runner Image Management
```bash
actqemu image list                               # List cached stock and prepared runner images
actqemu image prepare                            # Auto-discover and pre-bake all runner images used in .github/workflows
actqemu image prepare ubuntu-22.04 ubuntu-24.04  # Pre-bake one or more specific runner images
actqemu image remove ubuntu-22.04                # Remove prepared image and revert to stock cloud image
```

#### `actqemu image prepare [runner...]` Flags

Unlike the main `actqemu` command (which uses fixed, reproducible defaults), `image prepare` automatically sizes its temporary provisioning VM based on the host machine's available resources unless explicitly overridden. When no `[runner...]` arguments are given, all supported runner images referenced in the repository's workflows are discovered and deduplicated automatically.

| Flag | Default | Description |
| :--- | :--- | :--- |
| `--force` | `false` | Rebuild the prepared image even if it already exists |
| `-W`, `--workflows <path>` | `.github/workflows` | Workflow file or directory to scan when no runner arguments are provided |
| `--cpus <n>` | auto (`50%` of host CPUs, min `2`, max `16`) | Override vCPUs allocated during preparation |
| `--memory <size>` | auto (`50%` of available host RAM, min `2G`, max `16G`) | Override memory allocated during preparation (e.g. `4G`, `4096M`) |
| `--swap-size <size>` | auto (`25%` of available host RAM, min `2G`, max `4G`) | Override swap allocated during preparation (or `0` to disable) |
| `--guest-agent <path>` | auto | Path to compiled `actqemu-guest-agent` binary |
