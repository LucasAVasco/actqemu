# CLI Reference

## Root Command

```bash
actqemu [event] [flags]
```

If `[event]` is omitted, `push` is used by default.

### Flags

| Flag | Short | Default | Description |
| :--- | :--- | :--- | :--- |
| `--workflows <path>` | `-W` | `.github/workflows` | Workflow file or directory to execute |
| `--job <id>` | `-j` | `""` | Run only the specified job ID and its transitive `needs` dependencies |
| `--eventpath <file>` | `-e` | `""` | JSON file merged over default local event payload |
| `--secret <KEY=VAL>` | `-s` | `[]` | Provide secret value (repeatable; `KEY` without `=` reads host env) |
| `--secret-file <path>` | | `""` | Load secrets from a dotenv-style file |
| `--var <KEY=VAL>` | | `[]` | Provide workflow variable (`${{ vars.* }}`, repeatable) |
| `--list` | | `false` | List discovered workflows, jobs, runners, and triggers |
| `--cpus <n>` | | `2` | Number of vCPUs allocated per job VM |
| `--memory <size>` | | `4G` | Memory allocated per job VM (e.g. `2G`, `4G`, `8192M`) |
| `--max-parallel <n>` | | `2` | Maximum number of concurrent job VMs |
| `--retain-vms` | | `false` | Keep VMs running and preserve disks after execution for debugging |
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
actqemu image list                     # List cached stock and prepared runner images
actqemu image prepare ubuntu-22.04     # Pre-bake runner image with Docker, Node.js/corepack, git, make, build-essential
actqemu image remove ubuntu-22.04      # Remove prepared image and revert to stock cloud image
```
