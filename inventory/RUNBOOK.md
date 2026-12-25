# Read-only host inventory collection

Status: implemented (`inventory/capture-inventory.sh` and `inventory/collect-host.sh`).

## Purpose and scope

Collect a reproducible, read-only hardware, storage, network, operating
system, and installed-package inventory from a Linux host (typically a
minimal Debian installation) before bare-metal imaging or provisioning.

- `inventory/capture-inventory.sh` is the reusable operator entrypoint.
  It runs in `--local` or `--remote` mode, accepts SSH target details
  and output paths via CLI arguments or environment variables, streams
  `inventory/collect-host.sh` over a single SSH session when remote,
  validates the resulting tar archive (`tar -tf` and safe member paths),
  extracts the bundle into `--output`, and verifies `SHA256SUMS`.
- `inventory/collect-host.sh` is the standalone target-side collector.
  It emits a single tar archive to stdout and writes progress and
  diagnostic messages to stderr, so it can also be run directly or
  streamed manually to `bash -s` over SSH.

These tools are strictly for read-only discovery. They do not generate
Ansible inventories, populate databases, install packages, or modify
host configuration.

## Prerequisites and dependencies

### Target host

- Bash and standard core utilities (`date`, `mkdir`, `mktemp`, `rm`,
  `tar`) — required.
- Standard minimal Debian utilities used opportunistically when present:
  `uname`, `hostname`, `id`, `cat`, `stat`, `readlink`, `sha256sum`,
  `lscpu`, `free`, `lsblk`, `findmnt`, `df`, `lspci`, `ip`,
  `dpkg-query`.
- No `sudo`, root privileges, SSH key deployment, or package
  installation is required. Missing optional utilities or unprivileged
  permission denials are recorded in `metadata.json` and
  `collection-status.tsv` instead of aborting collection.

### Management workstation (for remote capture)

- OpenSSH client (`ssh`) and `tar`.
- Optional: `sha256sum` and `jq` (or `python3`) for archive checksum and
  metadata verification.
- A private local storage location outside the public Hearthworks
  repository (see [private deployment setup](../docs/private-deployment.md)).

## Inputs, targets, and safety guarantees

### CLI interface

#### Reusable capture wrapper (`inventory/capture-inventory.sh`)

```text
inventory/capture-inventory.sh (--local | --remote [USER@HOST]) [OPTIONS]
```

| Option | Environment variable | Purpose |
| --- | --- | --- |
| `--local` / `--remote [USER@HOST]` | `INVENTORY_MODE` (`local` or `remote`), `INVENTORY_SSH_TARGET` | Select local or remote SSH capture; `--remote` accepts `user@host` or `host` |
| `--ssh-host HOST` | `INVENTORY_SSH_HOST` | Remote hostname or IP (overrides host from target) |
| `--ssh-user USER` | `INVENTORY_SSH_USER` | Remote SSH username (overrides user from target) |
| `--ssh-port PORT` | `INVENTORY_SSH_PORT` | Remote SSH port (`1`-`65535`) |
| `--ssh-identity PATH` | `INVENTORY_SSH_IDENTITY` | Path to SSH identity file |
| `--ssh-config PATH` | `INVENTORY_SSH_CONFIG` | Path to SSH config file |
| `--ssh-option OPT` | — | Repeatable `ssh -o OPT` option |
| `--output PATH` (`--output-dir PATH`) | `INVENTORY_OUTPUT` (fallback `INVENTORY_OUTPUT_DIR`) | Destination directory for validated `.tar` and extracted bundle, or `-` for stdout |
| `--stdout` | — | Stream raw tar archive to stdout instead of saving to a directory |
| `--no-extract` | `INVENTORY_EXTRACT=false` | Validate and save `<bundle>.tar` without extracting |
| `--revision REV` | `INVENTORY_REVISION` | Explicit collector revision (auto-detected from Git by default) |
| `--tmp-dir DIR` | `INVENTORY_TMP_DIR` | Override target-host temporary staging parent directory |
| `--sysroot DIR` | — | Local-only passthrough to `collect-host.sh` (for testing) |
| `--version` / `-h`, `--help` | — | Print version or usage and exit |

CLI arguments always take precedence over environment variables.

#### Target-side collector (`inventory/collect-host.sh`)

```text
inventory/collect-host.sh [OPTIONS]
```

| Option | Purpose |
| --- | --- |
| `--revision REV` | Record an explicit collector revision (recommended when streaming over SSH via `bash -s`) |
| `--tmp-dir DIR` | Override the temporary staging parent directory |
| `--sysroot DIR` | Read host files (`/etc`, `/proc`, `/sys`, `/dev`) relative to `DIR` instead of `/` (for testing) |
| `--version` | Print collector name, version, and revision (when available) |
| `-h`, `--help` | Print usage and exit |

### Safety and privacy guarantees

- **Read-only on target host:** makes no lasting configuration changes,
  does not mount or modify block devices, and does not install packages.
- **RAM-backed staging with guaranteed cleanup:** stages files under a
  `0700` temporary directory inside a writable `tmpfs`/`ramfs` location
  (`$XDG_RUNTIME_DIR`, `/dev/shm`, or a RAM-backed `$TMPDIR`/`/tmp`),
  falling back to `${TMPDIR:-/tmp}` only if no RAM-backed directory is
  writable. The staging directory is removed on normal exit, error, or
  signal (`INT`, `TERM`, `HUP`).
- **Stream integrity:** refuses to write a raw tar archive to a terminal
  (`stdout` TTY) and sends all logs and warnings exclusively to `stderr`.
- **Credential exclusion:** never reads passwords, `/etc/shadow`, SSH
  private keys, environment variables, `/etc/fstab` (which may contain
  inline mount passwords), `/proc/cmdline`, Wi-Fi/VPN secrets, or user
  home directories.
- **Private deployment boundary:** collected archives still contain
  deployment-specific host data (hostnames, serial numbers, disk WWNs,
  partition UUIDs, IP/MAC addresses, and package manifests). Store
  captured archives and extracted files only in private storage outside
  the public Hearthworks repository.

## Procedure

### Remote capture with `capture-inventory.sh` (CLI arguments)

From the public Hearthworks checkout (or pinned submodule) on the
management workstation, point `--output` at a private host directory
outside the public repository:

```bash
./inventory/capture-inventory.sh \
  --remote admin@192.0.2.10 \
  --output /path/to/homelab-deployment/hosts/host01
```

Replace `admin@192.0.2.10`, `host01`, and `/path/to/homelab-deployment`
with your deployment-specific values. The wrapper automatically:

1. Detects the current Git commit SHA of Hearthworks and passes it via
   `--revision`.
2. Opens a single `ssh -T` session streaming `inventory/collect-host.sh`
   to `bash -s` (password authentication still prompts on `/dev/tty`; no
   prior SSH key deployment or `sudo` access is needed).
3. Captures into a temporary `.tar.part` file, validates the archive
   with `tar -tf` and safe-path checks, and atomically publishes
   `<output>/<bundle>.tar` without overwriting any existing archive.
4. Extracts into a temporary directory, verifies `SHA256SUMS` when
   `sha256sum` is available, and atomically publishes
   `<output>/<bundle>/`.

### Remote capture with environment variables

You can supply SSH identifiers and output paths from environment
variables (for example, sourced from a private deployment file outside
this repository):

```bash
INVENTORY_SSH_HOST=192.0.2.10 \
INVENTORY_SSH_USER=admin \
INVENTORY_SSH_PORT=22 \
INVENTORY_OUTPUT=/path/to/homelab-deployment/hosts/host01 \
  ./inventory/capture-inventory.sh --remote
```

Setting `INVENTORY_MODE=remote` also allows running
`./inventory/capture-inventory.sh` with no CLI flags. Pass
`--no-extract` (or `INVENTORY_EXTRACT=false`) to save and validate the
`.tar` archive without extracting, or `--stdout` / `--output -` to
stream the archive directly to stdout:

```bash
./inventory/capture-inventory.sh --remote admin@192.0.2.10 --stdout \
  > /path/to/host01-inventory.tar
```

### Local capture

To collect inventory from the local host into a private directory:

```bash
./inventory/capture-inventory.sh \
  --local \
  --output /path/to/homelab-deployment/hosts/local-host
```

Or invoke `inventory/collect-host.sh` directly to stream a tar archive
to stdout:

```bash
./inventory/collect-host.sh > /tmp/host01-inventory.tar
```

### Manual SSH capture without the wrapper

If you want to invoke `ssh` directly without `capture-inventory.sh`:

```bash
PRIVATE_OUT="/path/to/homelab-deployment/hosts/host01"
mkdir -p "$PRIVATE_OUT"

REV="$(git rev-parse HEAD)"
ARCHIVE="${PRIVATE_OUT}/host01-inventory-$(date -u +%Y%m%dT%H%M%SZ).tar"

ssh -T admin@192.0.2.10 "bash -s -- --revision '${REV}'" \
  < ./inventory/collect-host.sh \
  > "${ARCHIVE}.part"
```

Validate `${ARCHIVE}.part` with `tar -tf` before renaming it to
`$ARCHIVE` and extracting.

## Expected archive layout

The tar archive contains a single top-level directory named
`<hostname>-<YYYYMMDDTHHMMSSZ>/`:

| Path | Format | Contents |
| --- | --- | --- |
| `metadata.json` | JSON | Collector version/revision, UTC timestamp, hostname, staging backend, overall status (`complete` or `partial`), and per-item status/command records |
| `collection-status.tsv` | TSV | Tabular summary of every probe's status, artifact path, exit code, and notes |
| `SHA256SUMS` | Text | SHA-256 checksums of all collected files in the bundle (when `sha256sum` is available) |
| `os/os-release.txt` | Text | `/etc/os-release` (fallback `/usr/lib/os-release`) |
| `os/debian_version.txt` | Text | `/etc/debian_version` |
| `os/boot-mode.txt` | Text | UEFI vs non-EFI boot mode and firmware platform bit width |
| `os/uptime.txt` | Text | `/proc/uptime` |
| `kernel/uname.txt` | Text | `uname -a` |
| `kernel/version.txt` | Text | `/proc/version` |
| `kernel/modules.txt` | Text | `/proc/modules` |
| `cpu/lscpu.json` | JSON | `lscpu --json` |
| `cpu/proc-cpuinfo.txt` | Text | `/proc/cpuinfo` |
| `memory/free-bytes.txt` | Text | `free --bytes` |
| `memory/proc-meminfo.txt` | Text | `/proc/meminfo` |
| `storage/lsblk.json` | JSON | `lsblk --json --bytes --paths --output-all` (exact sizes in bytes, partitions, filesystems, stable IDs) |
| `storage/dev-disk-links.tsv` | TSV | Stable symlink mappings under `/dev/disk/by-*` |
| `storage/sys-block.tsv` | TSV | Block device and partition sizes in bytes and geometry from `/sys/block` |
| `storage/proc-partitions.txt` | Text | `/proc/partitions` |
| `storage/findmnt.json` | JSON | `findmnt --json --bytes` with mount hierarchy, byte sizes, and stable IDs |
| `storage/df-bytes.txt` | Text | `df -B1 -P -T` (exact filesystem sizes in bytes) |
| `storage/proc-mountinfo.txt` | Text | `/proc/self/mountinfo` |
| `storage/proc-swaps.txt` | Text | `/proc/swaps` |
| `pci/lspci-nnk.txt` | Text | `lspci -nnk` (PCI IDs, drivers, and modules) |
| `pci/sys-pci.tsv` | TSV | PCI device IDs and bound drivers from `/sys/bus/pci/devices` |
| `network/ip-link.json` | JSON | `ip -j -d link show` |
| `network/ip-addr.json` | JSON | `ip -j -d addr show` |
| `network/ip-route-v4.json` | JSON | `ip -j -4 route show` |
| `network/ip-route-v6.json` | JSON | `ip -j -6 route show` |
| `network/resolv.conf.txt` | Text | `/etc/resolv.conf` |
| `packages/dpkg-installed.tsv` | TSV | Installed-package manifest from `dpkg-query` (`package`, `architecture`, `version`, `status`, `source`) |
| `diagnostics/stderr/*.err` | Text | Captured stderr for any probe that emitted warnings or errors |

## Verify

Validate the captured archive before deleting `.part` or relying on its
contents:

```bash
# 1. Verify the tar stream is structurally intact and inspect its members
tar -tf "${ARCHIVE}.part"

# 2. Rename after tar validation succeeds
mv -- "${ARCHIVE}.part" "$ARCHIVE"

# 3. Extract into the private host directory
tar -xf "$ARCHIVE" -C "$PRIVATE_OUT"
```

Identify the extracted bundle directory and verify checksums and
collection status:

```bash
BUNDLE_DIR="$(tar -tf "$ARCHIVE" | head -n 1 | cut -d/ -f1)"

# 4. Verify SHA-256 checksums of all extracted files (if SHA256SUMS is present)
(cd "${PRIVATE_OUT}/${BUNDLE_DIR}" && sha256sum -c SHA256SUMS)

# 5. Inspect collection status and unavailable items
cat "${PRIVATE_OUT}/${BUNDLE_DIR}/collection-status.tsv"
```

If `jq` is installed on the management workstation, inspect the
structured metadata summary:

```bash
jq '{collector, collected_at_utc, hostname, staging_backend, status, summary}' \
  "${PRIVATE_OUT}/${BUNDLE_DIR}/metadata.json"
```

Confirm that:

- `status` is `complete`, or if `partial`, every `missing` or
  `permission_denied` entry is understood and acceptable for the host
  (for example, `pci.lspci` missing on a minimal Debian install where
  `pci.sys-pci` still captured PCI device IDs).
- `storage/lsblk.json` and `storage/dev-disk-links.tsv` contain the
  expected disks, exact byte sizes, and stable `PARTUUID`/`UUID`/`WWN`
  or `/dev/disk/by-id/*` identifiers needed before offline imaging.

## Store privately

Keep the extracted bundle (and optionally the raw `.tar` archive) inside
your private local-only deployment repository or encrypted private
backup location — never inside the public Hearthworks working tree.

Following [private deployment setup](../docs/private-deployment.md), a
typical destination in the private repository is:

```text
homelab-deployment/
└── hosts/
    └── host01/
        └── host01-20261225T083000Z/
            ├── metadata.json
            ├── collection-status.tsv
            ├── SHA256SUMS
            ├── os/
            ├── kernel/
            ├── cpu/
            ├── memory/
            ├── storage/
            ├── pci/
            ├── network/
            └── packages/
```

Remove the `.tar` file after extracting and verifying if you only commit
the extracted text/JSON/TSV files to the private repository, or keep the
archive in protected external storage. Back up the private repository
independently.

## Failure handling and recovery

- **Non-zero exit or truncated `.part` file:** do not treat the archive
  as valid. Check stderr messages for missing required commands (`date`,
  `mkdir`, `mktemp`, `rm`, `tar`), SSH connection drops, or unwritable
  staging directories. Delete the incomplete `.part` file and re-run
  once resolved.
- **Corrupted tar output over SSH:** ensure `ssh -T` is used (no PTY)
  and that shell startup files on the remote account do not print
  banners to stdout for non-interactive shells.
- **Status is `partial`:** inspect `collection-status.tsv`,
  `metadata.json`, and any files under `diagnostics/stderr/`. Missing
  optional utilities (such as `lspci` on minimal Debian) or restricted
  reads do not invalidate the rest of the archive; decide whether the
  captured fallback data (such as `pci/sys-pci.tsv` or
  `storage/sys-block.tsv`) is sufficient before proceeding.
- **Disk-backed fallback warning:** if stderr warns that no RAM-backed
  tmpfs directory was writable, the collector still removes its staging
  directory on exit, or you can point `--tmp-dir` at a known writable
  RAM-backed directory.
- **Interrupted run:** the collector installs `EXIT`, `INT`, `TERM`, and
  `HUP` traps to remove its temporary staging directory. If a hard
  `SIGKILL` or power loss interrupts a run, verify that no leftover
  `hearthworks-inventory.*` directory remains in `/dev/shm` or
  `$XDG_RUNTIME_DIR`.
