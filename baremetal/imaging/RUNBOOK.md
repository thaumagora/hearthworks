# Offline OS imaging and verification (`hearthworks-image`)

Status: capture and verification implemented as the Linux Go executable
`hearthworks-image` (`baremetal/imaging/cmd/hearthworks-image`), replacing
the earlier Bash prototypes (`capture.sh` and `verify.sh`). Restoration
(`restore`) is **planned** and not yet implemented.

## Purpose and scope

Capture and verify compressed, filesystem-aware offline recovery
artifacts for Stage 0 (fresh minimal Debian installation) and Stage 1
(after host provisioning, before initial persistent storage creation or
workload deployment) from a trusted SystemRescue live USB environment.

- **Hearthworks** (this public repository) contains the generic Go
  implementation, build script, unit tests, and runbooks.
- **The Coven** (the separate local-only private deployment repository)
  holds real host manifests, pre-shutdown inventory bundles, and private
  operating notes. Both repositories use Git SHA-256 object format
  (64-character commit IDs); `hearthworks-image` accepts full 40-character
  SHA-1 and 64-character SHA-256 hexadecimal commit hashes.

Captured recovery artifacts belong on protected external storage, never
inside the public Hearthworks repository.

## Dependencies

### Build workstation

- Go toolchain pinned in [go.mod](go.mod) (`go 1.26.1`), `git`, and
  `sha256sum`.
- Standard library only — no external Go module downloads are required.

### Recovery environment (SystemRescue live USB)

The built `hearthworks-image` binary is statically linked (`CGO_ENABLED=0`,
`linux/amd64`) and requires **no Go, Git, or repository checkout** on the
recovery machine. Capture runs as `root` to read offline block devices;
independent verification (`hearthworks-image verify`) requires **neither
source disk access nor root privileges**.

Required runtime utilities for `capture`:

- `partclone.ext4` and `partclone.chkimg` (`partclone`)
- `zstd` (`zstd`)
- `sgdisk` (`gdisk` / GPT fdisk)
- `sfdisk`, `lsblk`, `findmnt`, `blkid`, `swapon` (`util-linux`)
- `dd` (`coreutils`)
- Optional (queried automatically if installed): `zpool` (`zfsutils-linux`).
  If the ZFS kernel module is loaded while `zpool` is unavailable,
  preflight fails closed because pool inactivity cannot be verified.

Required runtime utilities for independent `verify`:

- `zstd` and `partclone.chkimg` (SHA-256 hashing and strict JSON
  validation are built into `hearthworks-image`).

## Build and binary verification

### Build a trusted operational binary (release build)

From a clean Git checkout of Hearthworks on the workstation:

```bash
./baremetal/imaging/build.sh --release
```

This builds `baremetal/imaging/dist/hearthworks-image` (`CGO_ENABLED=0`,
`GOOS=linux`, `GOARCH=amd64`, `-trimpath`, `-buildvcs=false`, reproducible
`-ldflags`), stamps the exact 64-character Git HEAD revision and clean
status, and writes `baremetal/imaging/dist/SHA256SUMS`. Release builds
fail closed if the working tree is dirty or outside Git.

For local testing from an uncommitted tree, pass `--dev` explicitly (the
binary is clearly marked `trusted_build: false`):

```bash
./baremetal/imaging/build.sh --dev --output-dir /tmp/hearthworks-dev-build
```

Generated build outputs (`dist/`) are ignored by Git and must not be
committed.

### Verify the executable against a trusted checksum before use

Copy `hearthworks-image` and `SHA256SUMS` onto your trusted recovery USB
or staging drive, then verify both the binary hash and embedded build
provenance on the SystemRescue environment before running capture:

```bash
cd /mnt/tools/hearthworks-image
sha256sum -c SHA256SUMS
./hearthworks-image version
```

Confirm from `hearthworks-image version` that:

- `trusted_build: true`
- `dirty: false`
- `revision:` matches the reviewed Hearthworks commit hash
- `platform: linux/amd64`

Use `./hearthworks-image version --json` if you want machine-readable
provenance output.

## Implemented CLI interface

```text
hearthworks-image version [--json]
hearthworks-image capture \
  --disk PATH --root-part PATH --efi-part PATH --persistent-part PATH \
  --output-dir DIR --stage stage0|stage1 [OPTIONS]
hearthworks-image verify --artifact-dir DIR [OPTIONS]
```

### `capture` options

| Option | Required | Purpose |
| --- | --- | --- |
| `--disk PATH` | Yes | Source physical disk via stable `/dev/disk/by-*` path (prefer `/dev/disk/by-id/`) |
| `--root-part PATH` | Yes | Source ext4 root partition via stable `/dev/disk/by-*` path (prefer `/dev/disk/by-partuuid/`) |
| `--efi-part PATH` | Yes | Source FAT32 EFI System Partition via stable `/dev/disk/by-*` path |
| `--persistent-part PATH` | Yes | Protected persistent partition via stable `/dev/disk/by-*` path (validated and recorded with `imaged: false`; never imaged) |
| `--output-dir DIR` | Yes | Existing writable directory on independent persistent storage; must be an active mountpoint unless `--output-mount` is also supplied |
| `--stage stage0\|stage1` | Yes | Operator stage label (`stage0`: fresh minimal Debian install; `stage1`: provisioned before persistent storage/workloads) |
| `--output-mount DIR` | No | Expected active mountpoint containing `--output-dir` (required when `--output-dir` is a subdirectory of a mount) |
| `--dry-run` | No | Run read-only preflight and print devices, geometry, capacity, and planned commands without writing files |
| `--host-label LABEL` | No | Safe single-component host label prefix for default artifact directory name (`<host-label>-<stage>-<UTC>`) |
| `--artifact-name NAME` (`--name`) | No | Explicit single-component artifact directory name (mutually exclusive with `--name`) |
| `--installer-id TEXT` | No | Installer media identity or checksum note |
| `--deployment-commit HASH` | No | Private deployment (The Coven) Git commit hash (40- or 64-char hex, optional `-dirty`) |
| `--package-manifest PATH` | No | Pre-shutdown installed-package manifest copied read-only to `external/packages.tsv` |
| `--inventory-metadata PATH` | No | Pre-shutdown host metadata JSON copied read-only to `external/inventory-metadata.json` |
| `--zstd-level N` | No | Zstandard compression level `1`-`19` (default `3`) |
| `--chkimg-mode stream\|temp-file` | No | Post-capture Partclone verification mode (default `stream`) |
| `--verify-tmp-dir DIR` | No | Independent persistent temp directory for `--chkimg-mode temp-file` (requires `--chkimg-mode temp-file`; defaults to `--output-dir`) |

### `verify` options

| Option | Required | Purpose |
| --- | --- | --- |
| `--artifact-dir DIR` | Yes | Recovery artifact directory to verify |
| `--chkimg-mode stream\|temp-file` | No | Feed `root.ext4.partclone.zst` to `partclone.chkimg` via stdin (`stream`, default) or temporary decompression (`temp-file`) |
| `--tmp-dir DIR` | No | Parent directory for temporary logs and `temp-file` decompression |

CLI parsing rejects missing values, flag-like tokens passed as values,
duplicate or conflicting options, unknown flags, and unexpected
positional arguments with exit status `2`.

### Changes from the earlier Bash scripts

- Replaced `baremetal/imaging/capture.sh` and `baremetal/imaging/verify.sh`
  with the single compiled executable `hearthworks-image` (`version`,
  `capture`, `verify`).
- Bumped manifest schema from `schema_version: 1` to `schema_version: 2`,
  replacing `--hearthworks-commit` with embedded build provenance
  (`build`), adding `major`/`minor` device IDs, explicit sector-size
  fields, `destination` mount facts, and strict duplicate-JSON-key
  rejection.
- Added `--output-mount DIR` and required `--output-dir` to either be an
  active mountpoint or reside under an explicitly verified mountpoint.
- Replaced `mv` publication with Linux `renameat2(RENAME_NOREPLACE)`,
  failing closed if no-replace publication is unsupported or collides.

## Required source inactivity and safety inspections

Before reading any source partition, `hearthworks-image capture` runs a
read-only fail-closed preflight (and repeats essential source checks
immediately before streaming source data):

- **Stable identities and roles:** rejects transient names (`/dev/sda`,
  `/dev/nvme0n1p1`), resolves real block devices and kernel `major:minor`
  numbers, rejects aliases resolving to the same device, requires a GPT
  disk, and requires three distinct child partitions (`ext4` root,
  `vfat` EFI with UEFI ESP GUID `c12a7328-f81f-11d2-ba4b-00a0c93ec93b`,
  and protected persistent partition which may be unformatted).
  Cross-checks `ext4`/`vfat` signatures with read-only `blkid -p`.
- **Whole-disk inactivity:** verifies the source disk and every child
  partition are completely inactive across `lsblk` mounts/children,
  `findmnt --list` (checking `major:minor` and resolved alias paths),
  `swapon --show=NAME`, `/sys/class/block/<kname>/holders`,
  `/proc/mdstat` active RAID arrays, and active ZFS pools (`zpool status
  -P`, or failing closed if the ZFS module is loaded without `zpool`).
- **Source protection:** opens source devices strictly read-only, never
  passes Partclone force (`-F`) or ignore-check (`-I`) flags, and never
  images the protected persistent partition.

## Destination requirements, capacity estimates, and durability limits

- **Mount and filesystem checks:** requires `--output-dir` to exist, be
  writable (checked read-only via `access(..., W_OK)` during dry run),
  not be mounted `ro`, and reside on persistent non-RAM storage. Rejects
  `tmpfs`, `ramfs`, `rootfs`, `overlay`/`overlayfs`, `squashfs`, `aufs`,
  and virtual filesystems by both `findmnt` fstype and `statfs` magic.
- **Physical independence:** for block-backed destinations, traces
  inverse ancestry via `lsblk --json --inverse` and rejects any storage
  backed by the source disk. For network mounts without locally
  inspectable block ancestry (for example, NFS or CIFS), physical
  independence from the source host is an operator prerequisite and is
  recorded as `block_ancestry_inspectable: false`.
- **Conservative capacity estimate:** assumes **zero compression
  savings**:
  - `stream` mode requires at least
    `root_partition_bytes + efi_partition_bytes + 64 MiB`.
  - `temp-file` mode requires an additional `root_partition_bytes` on
    `--verify-tmp-dir` (or on `--output-dir` when `--verify-tmp-dir` is
    omitted, avoiding RAM-backed `/tmp`).
  - Preflight reports both available bytes and conservative required
    bytes and rejects insufficient free space.
- **Durability and publication:** every staged file and staging
  directory is `fsync`ed, checked on close, verified by the shared
  verifier, and published with `renameat2(RENAME_NOREPLACE)` followed by
  `fsync` of the parent output directory. Note that `fsync` still relies
  on honest storage/controller flush semantics and an uninterruptible
  power path; power loss on storage with volatile write-back caching or
  an unsupported network filesystem can still lose buffered writes. If
  `renameat2(RENAME_NOREPLACE)` is unsupported by the destination
  filesystem (for example, certain FUSE/legacy network mounts), capture
  fails closed rather than falling back to a racy rename.

## Procedure

### 1. Dry run (read-only preflight)

All examples below use fictional host identifiers and fictional 64-char
SHA-256 commit hashes. When writing into a subdirectory (`images`) of a
mounted recovery drive (`/mnt/recovery`), pass `--output-mount`:

```bash
./hearthworks-image capture \
  --dry-run \
  --disk /dev/disk/by-id/nvme-EXAMPLE_SSD_0001 \
  --root-part /dev/disk/by-partuuid/22222222-2222-4222-8222-222222222222 \
  --efi-part /dev/disk/by-partuuid/11111111-1111-4111-8111-111111111111 \
  --persistent-part /dev/disk/by-partuuid/33333333-3333-4333-8333-333333333333 \
  --output-dir /mnt/recovery/images \
  --output-mount /mnt/recovery \
  --stage stage0 \
  --host-label host01 \
  --installer-id debian-13.0.0-amd64-netinst.iso \
  --deployment-commit fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210 \
  --package-manifest /mnt/recovery/pre-shutdown/packages.tsv \
  --inventory-metadata /mnt/recovery/pre-shutdown/metadata.json
```

Confirm from stdout/stderr that resolved block devices, `major:minor`
pairs, geometry, destination mount, conservative capacity estimate, and
planned commands match expectations, and that the persistent partition is
marked `[PROTECTED: NOT IMAGED]`.

### 2. Capture

Remove `--dry-run` to execute staged capture, post-capture verification,
and atomic publication:

```bash
./hearthworks-image capture \
  --disk /dev/disk/by-id/nvme-EXAMPLE_SSD_0001 \
  --root-part /dev/disk/by-partuuid/22222222-2222-4222-8222-222222222222 \
  --efi-part /dev/disk/by-partuuid/11111111-1111-4111-8111-111111111111 \
  --persistent-part /dev/disk/by-partuuid/33333333-3333-4333-8333-333333333333 \
  --output-dir /mnt/recovery/images \
  --output-mount /mnt/recovery \
  --stage stage0 \
  --host-label host01 \
  --installer-id debian-13.0.0-amd64-netinst.iso \
  --deployment-commit fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210 \
  --package-manifest /mnt/recovery/pre-shutdown/packages.tsv \
  --inventory-metadata /mnt/recovery/pre-shutdown/metadata.json
```

### 3. Independent verification

Run `hearthworks-image verify` on the published artifact directory (can
run as an unprivileged user on another Linux workstation without source
disk access):

```bash
./hearthworks-image verify \
  --artifact-dir /mnt/recovery/images/host01-stage0-20261227T120000Z
```

If a specific `partclone.chkimg` build does not support non-seekable
stream input (`-s -`), use `--chkimg-mode temp-file` with `--tmp-dir` on
independent storage with enough free space for the uncompressed root
image:

```bash
./hearthworks-image verify \
  --artifact-dir /mnt/recovery/images/host01-stage0-20261227T120000Z \
  --chkimg-mode temp-file \
  --tmp-dir /mnt/recovery/tmp
```

## Expected artifacts

Published with restrictive permissions (`0700` directories, `0600` files
where supported by the destination filesystem):

```text
<host-label>-<stage>-<YYYYMMDDTHHMMSSZ>/
├── manifest.json                 # Schema v2 manifest (stage, UTC time, build provenance, geometry, IDs, sizes)
├── SHA256SUMS                    # Exact SHA-256 coverage of all required & optional files (including manifest.json)
├── root.ext4.partclone.zst       # Allocated ext4 blocks via partclone.ext4 + zstd
├── efi.raw.zst                   # Read-only raw FAT32 EFI partition via dd + zstd
├── gpt-backup.bin                # Binary GPT backup via sgdisk (disaster recovery only)
├── metadata/
│   ├── lsblk-disk.json           # Structured JSON source disk and partition metadata
│   ├── sfdisk-dump.txt           # Text GPT partition dump
│   ├── sfdisk.json               # Structured JSON partition table
│   ├── sgdisk-print.txt          # Human-readable GPT layout summary
│   ├── blkid.txt                 # Present when blkid emitted output
│   └── partclone-capture.log     # Present when non-empty
└── external/                     # Present when external pre-shutdown files are supplied
    ├── packages.tsv
    └── inventory-metadata.json
```

## Verification limitations

Passing `hearthworks-image verify` confirms **artifact integrity only**:
all independently mandatory files and declared optional files exist as
confined regular non-symlink files, `SHA256SUMS` has exact 1:1 coverage
and valid SHA-256 digests, `manifest.json` has no duplicate JSON keys
and agrees with recorded metadata, both Zstandard streams decompress
cleanly, the decompressed EFI byte length matches both the manifest and
recorded partition size, and `partclone.chkimg` validates the ext4
Partclone stream.

Verification does **not** prove:

- **Cryptographic authenticity:** `SHA256SUMS` detects accidental
  corruption, not a malicious attacker who can rewrite both files and
  `SHA256SUMS` (protect storage access and record trusted hashes in The
  Coven).
- **Restorability or bootability:** proving a host can actually restore
  and boot requires end-to-end restoration testing on disposable virtual
  storage once `restore` is implemented.

## Operator integration testing

Before trusting a build on physical hardware, execute the disposable
SystemRescue VM test procedure in
[INTEGRATION_TEST_RUNBOOK.md](INTEGRATION_TEST_RUNBOOK.md).

## Troubleshooting and cleanup

- **Source reported active (`mounted`, `swap`, `holders`, `MD RAID`, or
  `ZFS pool`):** unmount filesystems cleanly, run `swapoff`, close any
  LUKS/LVM/MD layers, or export any imported ZFS pool (`zpool export`)
  before retrying. Never bypass inactivity checks.
- **Destination mount error:** ensure the external drive is mounted and
  not RAM-backed (`tmpfs`/`overlay`). Pass `--output-mount <mountpoint>`
  when `--output-dir` is a subdirectory on that mount.
- **Partclone refuses dirty ext4 filesystem:** do not bypass filesystem
  checks. Inspect read-only with `e2fsck -n <root_dev>` or cleanly boot
  and shut down the installed OS before re-capturing.
- **Unsupported `renameat2(RENAME_NOREPLACE)`:** move `--output-dir` to
  a local Linux filesystem (such as ext4, XFS, or btrfs) that supports
  atomic no-replace renames.
- **Interrupted capture cleanup:** `hearthworks-image` catches `SIGINT`
  and `SIGTERM`, kills child process groups, and removes only its own
  `.capture-staging-<name>.*` directory. After hard power loss or
  `SIGKILL`, inspect `--output-dir` and manually remove any leftover
  `.capture-staging-*` directory; never rename a staging directory into
  a published artifact.
