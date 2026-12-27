# Offline OS imaging and verification

Status: capture and verification implemented (`baremetal/imaging/capture.sh`,
`baremetal/imaging/verify.sh`). Restoration (`restore.sh`) is **planned**
and not yet implemented.

## Purpose and scope

Capture and verify compressed, filesystem-aware offline recovery
artifacts for Stage 0 (clean minimal Debian installation) and Stage 1
(freshly provisioned host) from a trusted live recovery environment
(SystemRescue live USB), without modifying source partitions or imaging
the protected persistent storage partition.

- **Hearthworks** (this public repository) provides the generic,
  hardware-independent imaging and verification tooling.
- **The Coven** (the separate private, local-only deployment repository)
  holds host-specific device manifests, pre-shutdown inventory outputs,
  and private operating notes. Both repositories use Git SHA-256 object
  format (64-character commit hashes); `capture.sh` and `verify.sh`
  accept both 40-character SHA-1 and 64-character SHA-256 commit IDs.

Captured recovery artifacts belong on protected external storage, never
inside the public Hearthworks repository.

## Dependencies

Run from a SystemRescue live USB (or an equivalent trusted offline Linux
recovery environment) with root privileges to read offline block devices.

Required commands:

- `bash` (4.4+), `chmod`, `cp`, `date`, `dd`, `mkdir`, `mktemp`, `mv`,
  `readlink`, `rm`, `sha256sum`, `stat`, `wc`
- `partclone.ext4` and `partclone.chkimg` (`partclone`)
- `zstd` (`zstd`)
- `sgdisk` (`gdisk` / GPT fdisk)
- `sfdisk`, `lsblk`, `findmnt`, `blkid`, `swapon` (`util-linux`)

Optional commands used when present:

- `git` (auto-detects the Hearthworks commit hash when run from a Git checkout)
- `jq` or `python3` (strict JSON syntax check in `verify.sh`)

## Recovery environment preparation

1. Collect the pre-shutdown host inventory (including the installed
   package manifest TSV) while the target OS is running, using
   [inventory collection](../../inventory/RUNBOOK.md), and store it in
   The Coven / external storage. Do not boot or chroot into the
   installed OS from the recovery USB just to read metadata.
2. Shut down the target host cleanly so the ext4 root filesystem is
   cleanly unmounted.
3. Boot the machine from a verified SystemRescue live USB in UEFI mode.
4. Confirm required utilities and `partclone.chkimg` version:

   ```bash
   for cmd in partclone.ext4 partclone.chkimg zstd sgdisk sfdisk lsblk findmnt blkid swapon sha256sum; do
     command -v "$cmd" || echo "MISSING: $cmd"
   done
   partclone.ext4 --version
   partclone.chkimg --version
   zstd --version
   ```

5. Mount an independent external storage destination (for example, a
   separate USB drive or network share — never a partition on the source
   physical disk) and create a destination directory:

   ```bash
   mkdir -p /mnt/recovery/images
   findmnt /mnt/recovery/images
   ```

6. Inspect the target disk and resolve its stable `/dev/disk/by-*`
   identifiers read-only, confirming that nothing on the source disk is
   mounted or active swap:

   ```bash
   lsblk -o NAME,PATH,SIZE,TYPE,FSTYPE,PTTYPE,PARTLABEL,PARTUUID,MOUNTPOINTS,MODEL,SERIAL
   ls -l /dev/disk/by-id /dev/disk/by-partuuid
   ```

## Implemented CLI interface

### `baremetal/imaging/capture.sh`

```text
baremetal/imaging/capture.sh \
  --disk PATH --root-part PATH --efi-part PATH \
  --persistent-part PATH --output-dir DIR \
  --stage stage0|stage1 [OPTIONS]
```

| Option | Required | Purpose |
| --- | --- | --- |
| `--disk PATH` | Yes | Source physical disk via stable `/dev/disk/by-*` path |
| `--root-part PATH` | Yes | Source ext4 root partition via stable `/dev/disk/by-*` path |
| `--efi-part PATH` | Yes | Source FAT32 EFI System Partition via stable `/dev/disk/by-*` path |
| `--persistent-part PATH` | Yes | Protected persistent partition via stable `/dev/disk/by-*` path (validated and recorded in metadata, never imaged) |
| `--output-dir DIR` | Yes | Existing writable directory on independent storage |
| `--stage stage0\|stage1` | Yes | Recovery stage (`stage0` or `stage1`) |
| `--dry-run` | No | Run read-only preflight and print planned actions without writing files |
| `--artifact-name NAME` (`--name`) | No | Explicit final artifact directory name |
| `--host-label LABEL` | No | Host label prefix for default directory name (`<label>-<stage>-<UTC>`) |
| `--package-manifest PATH` | No | Pre-shutdown installed-package manifest copied read-only into `external/` |
| `--inventory-metadata PATH` | No | Pre-shutdown host metadata file copied read-only into `external/` |
| `--installer-id TEXT` | No | Debian installer ISO identity / checksum note |
| `--hearthworks-commit HASH` | No | Hearthworks Git commit hash (40-char SHA-1 or 64-char SHA-256, optional `-dirty`; auto-detected when run from Git) |
| `--deployment-commit HASH` | No | Private deployment (The Coven) Git commit hash (40-char SHA-1 or 64-char SHA-256, optional `-dirty`) |
| `--zstd-level N` | No | Zstandard compression level `1`-`19` (default `3`) |
| `--chkimg-mode MODE` | No | Partclone verification mode passed to `verify.sh`: `stream` (default) or `temp-file` |
| `--verify-tmp-dir DIR` | No | Temporary directory passed to `verify.sh` |
| `--version` / `-h`, `--help` | No | Print version or usage and exit |

### `baremetal/imaging/verify.sh`

```text
baremetal/imaging/verify.sh --artifact-dir DIR [OPTIONS]
```

| Option | Required | Purpose |
| --- | --- | --- |
| `--artifact-dir DIR` (or positional `DIR`) | Yes | Recovery artifact directory to verify |
| `--chkimg-mode stream\|temp-file` | No | Feed `root.ext4.partclone.zst` to `partclone.chkimg` via stdin stream (`stream`, default) or safe temporary decompression (`temp-file`) |
| `--tmp-dir DIR` | No | Parent directory for temporary logs and `temp-file` decompression |
| `--version` / `-h`, `--help` | No | Print version or usage and exit |

### Planned (not yet implemented)

- `baremetal/imaging/restore.sh`: planned for a subsequent milestone
  after capture and verification have been exercised and targeting
  invariants are validated on disposable disks.

## Preflight and dry-run procedure

Always run `--dry-run` first with the exact stable device paths and
destination directory. All examples below use fictional identifiers.

```bash
./baremetal/imaging/capture.sh \
  --dry-run \
  --disk /dev/disk/by-id/nvme-EXAMPLE_SSD_0001 \
  --root-part /dev/disk/by-partuuid/22222222-2222-4222-8222-222222222222 \
  --efi-part /dev/disk/by-partuuid/11111111-1111-4111-8111-111111111111 \
  --persistent-part /dev/disk/by-partuuid/33333333-3333-4333-8333-333333333333 \
  --output-dir /mnt/recovery/images \
  --stage stage0 \
  --host-label host01 \
  --package-manifest /mnt/recovery/pre-shutdown/packages.tsv \
  --inventory-metadata /mnt/recovery/pre-shutdown/metadata.json \
  --installer-id debian-13.0.0-amd64-netinst.iso \
  --hearthworks-commit 0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef \
  --deployment-commit fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210
```

Verify from the preflight output that:

- Every stable symlink resolves to the intended physical disk and
  partitions.
- Root (`ext4`), EFI (`vfat`, EFI System Partition GUID), and
  persistent partitions are all distinct children of `--disk`.
- The persistent partition is explicitly marked `[PROTECTED: NOT IMAGED]`.
- The destination mount is on independent external storage.
- The command exits `0` with `Dry-run complete: no staging directories created and no data written.`

## Capture procedure

Remove `--dry-run` and run the capture:

```bash
./baremetal/imaging/capture.sh \
  --disk /dev/disk/by-id/nvme-EXAMPLE_SSD_0001 \
  --root-part /dev/disk/by-partuuid/22222222-2222-4222-8222-222222222222 \
  --efi-part /dev/disk/by-partuuid/11111111-1111-4111-8111-111111111111 \
  --persistent-part /dev/disk/by-partuuid/33333333-3333-4333-8333-333333333333 \
  --output-dir /mnt/recovery/images \
  --stage stage0 \
  --host-label host01 \
  --package-manifest /mnt/recovery/pre-shutdown/packages.tsv \
  --inventory-metadata /mnt/recovery/pre-shutdown/metadata.json \
  --installer-id debian-13.0.0-amd64-netinst.iso \
  --hearthworks-commit 0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef \
  --deployment-commit fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210
```

During execution, `capture.sh` writes into a `0700` staging directory
(`.capture-staging-<name>.XXXXXX`), generates `manifest.json` and
`SHA256SUMS`, automatically runs `verify.sh` against the staged set,
and publishes `<output-dir>/<artifact-name>` atomically only after
verification succeeds.

## Verification procedure

Run `verify.sh` independently after capture (and whenever auditing
stored recovery media on another workstation):

```bash
./baremetal/imaging/verify.sh \
  --artifact-dir /mnt/recovery/images/host01-stage0-20261225T083000Z
```

### Confirming `partclone.chkimg` stream input vs temporary decompression

By default (`--chkimg-mode stream`), `verify.sh` pipes decompressed
bytes directly to `partclone.chkimg -s -`:

```bash
zstd -dc root.ext4.partclone.zst | partclone.chkimg -s -
```

Verify stream-input support against the actual `partclone.chkimg` build
on your SystemRescue USB during the first capture or disposable test.
If a Partclone build rejects non-seekable stdin (`-s -`), use safe
temporary decompression on a filesystem with enough free space for the
uncompressed Partclone image (created `0700`, removed automatically on
exit or signal):

```bash
./baremetal/imaging/verify.sh \
  --artifact-dir /mnt/recovery/images/host01-stage0-20261225T083000Z \
  --chkimg-mode temp-file \
  --tmp-dir /mnt/recovery/tmp
```

Do not point `--tmp-dir` at a small RAM-backed `/tmp` if the
uncompressed root image could exceed available RAM.

## Expected artifacts

Published with restrictive permissions (`0700` directory, `0600` files):

```text
<artifact-name>/
├── manifest.json                   # Stage, UTC timestamp, tool versions, provenance, device geometry/IDs, artifact sizes
├── SHA256SUMS                      # SHA-256 checksums covering manifest.json, images, GPT backup, metadata/*, external/*
├── root.ext4.partclone.zst         # Allocated ext4 blocks via partclone.ext4 + zstd
├── efi.raw.zst                     # Raw FAT32 EFI partition via dd + zstd
├── gpt-backup.bin                  # Binary GPT header/table backup via sgdisk (disaster recovery only)
├── metadata/
│   ├── lsblk-disk.json             # Structured JSON block device and partition metadata in bytes
│   ├── sfdisk-dump.txt             # Text GPT layout dump
│   ├── sfdisk.json                 # Structured JSON partition table
│   ├── sgdisk-print.txt            # Human-readable GPT summary
│   ├── blkid.txt                   # blkid summary (when available)
│   └── partclone-capture.log       # Partclone operational log (when non-empty)
└── external/                       # Present only when optional pre-shutdown files are provided
    ├── packages.tsv                # Copy of --package-manifest
    └── inventory-metadata.json     # Copy of --inventory-metadata
```

## Safety guarantees and limitations

- **Read-only on source storage:** `capture.sh` never mounts, repairs,
  initializes, formats, or writes to any source disk or partition, and
  never uses `partclone` force (`-F`) or ignore-filesystem-check (`-I`)
  flags.
- **Persistent partition protection:** `--persistent-part` is verified
  as distinct from root and EFI, recorded in `manifest.json` with
  `"imaged": false`, and never imaged.
- **Fail-closed preflight:** rejects transient device paths (`/dev/sda`,
  `/dev/nvme0n1`), whole-disk arguments as partitions, parent-disk
  mismatches, wrong filesystem types, mounted or swap-active source
  devices, active holder layers (LVM/dm-crypt/RAID), destinations backed
  by the source disk, and existing final artifact paths.
- **Atomic publishing:** failed, interrupted, or unverified captures
  clean up their staging directory and never publish a partial artifact
  under the final name.
- **Verification boundary (important limitation):** passing `verify.sh`
  proves that all expected files exist, match `SHA256SUMS`, decompress
  cleanly with `zstd`, pass `partclone.chkimg`, and match `manifest.json`.
  **It does not prove a successful restoration or boot.** Full recovery
  confidence requires a restoration test on disposable virtual storage
  once `restore.sh` is implemented.

## Disposable integration test (local VM or loop disk)

Never run privileged or destructive imaging tests against real host
disks. To exercise `capture.sh` and `verify.sh` end-to-end with real
`partclone.ext4`, `partclone.chkimg`, `sgdisk`, `sfdisk`, and `zstd`,
use an isolated QEMU/KVM guest (for example, booting the SystemRescue
ISO with two disposable virtual disks: a small test target disk and a
separate output disk):

1. Inside the disposable guest (never on the host's real disks), create
   a GPT layout on the disposable test disk (for example, 128 MiB FAT32
   EFI with type GUID `ef00`, 512 MiB ext4 root, and 256 MiB unformatted
   persistent partition).
2. Populate a canary file on the disposable ext4 root and EFI
   partitions, and write a distinct canary pattern to the persistent
   partition (or leave it unformatted), then unmount all partitions on
   the test disk.
3. Mount the second disposable virtual disk at `/mnt/recovery` and run
   `capture.sh --dry-run`, then `capture.sh` using the guest's
   `/dev/disk/by-id/...` and `/dev/disk/by-partuuid/...` paths.
4. Confirm `capture.sh` succeeds, confirm `verify.sh` passes in both
   `stream` and `temp-file` modes, and verify the persistent partition
   hash is unchanged before and after capture.
5. Deliberately corrupt a copy of `root.ext4.partclone.zst`, `efi.raw.zst`,
   or `manifest.json` in a temporary copy and confirm `verify.sh` exits
   non-zero.

## Failure handling

- **Mounted or in-use source refusal:** check `findmnt`, `lsblk`, and
  `swapon --show`. Unmount source filesystems cleanly or swapoff from
  the live environment before retrying; never force-capture a mounted
  ext4 filesystem.
- **Partclone refuses a dirty ext4 filesystem:** do not pass force or
  ignore-check flags. Inspect the filesystem read-only with
  `e2fsck -n <root_dev>`, or boot the installed OS and shut it down
  cleanly before re-capturing.
- **Capture or post-verification fails:** the staging directory is
  removed automatically. If killed with `SIGKILL` or power loss, remove
  any leftover `.capture-staging-*` directory in `--output-dir` before
  retrying; never rename a staging directory into a published artifact.
- **Independent `verify.sh` fails on stored media:** treat the stored
  artifact as untrusted. Inspect stderr to identify whether the failure
  was checksum mismatch, corrupt `zstd` stream, `partclone.chkimg`
  failure (or unsupported `-s -` stream mode), or manifest mismatch.
- **GPT backup warning:** `gpt-backup.bin` is for disaster recovery
  only. Do not restore a GPT backup onto a live disk to fix an ordinary
  root-image issue.
