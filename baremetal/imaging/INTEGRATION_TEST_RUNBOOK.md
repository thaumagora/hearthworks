# Disposable SystemRescue VM integration test runbook

Status: manual operator integration procedure for validating
`hearthworks-image` against real `partclone.ext4`, `partclone.chkimg`,
`sgdisk`, `sfdisk`, `blkid`, `lsblk`, `findmnt`, `swapon`, `zstd`, and
Linux `renameat2(RENAME_NOREPLACE)` before trusting a build on physical
hardware.

Never attach real host disks or private credentials to the test VM.

## Purpose and prerequisites

- A Linux workstation with QEMU/KVM (`qemu-system-x86_64`, `qemu-img`,
  OVMF UEFI firmware) and a verified SystemRescue ISO image.
- A release build of `hearthworks-image` and its `SHA256SUMS` produced
  by `./baremetal/imaging/build.sh --release`.
- Two disposable virtual disks (QCOW2 or raw sparse files in `/tmp`):
  - `source.qcow2` (4 GiB, simulating the target bare-metal disk)
  - `recovery.qcow2` (12 GiB, simulating independent external recovery
    storage)

## 1. Create disposable disks and boot SystemRescue VM

On the workstation (never touching real host block devices):

```bash
TEST_DIR="$(mktemp -d /tmp/hearthworks-vm-test.XXXXXX)"
qemu-img create -f qcow2 "${TEST_DIR}/source.qcow2" 4G
qemu-img create -f qcow2 "${TEST_DIR}/recovery.qcow2" 12G
```

Copy `hearthworks-image`, `SHA256SUMS`, and fictional pre-shutdown
fixtures (`packages.tsv`, `metadata.json`) into a small transfer ISO or
attach a virtual FAT drive (`-drive file=fat:ro:${TEST_DIR}/tools,...`),
then boot the SystemRescue ISO in UEFI mode with both disposable virtio
disks attached (giving distinct serials such as `SRC_TEST_0001` and
`REC_TEST_0001` so `/dev/disk/by-id/virtio-*` symlinks exist).

## 2. Prepare GPT source storage with canaries

Inside the SystemRescue VM, confirm you are targeting ONLY the 4 GiB
`SRC_TEST_0001` virtual disk:

```bash
SRC_DISK="/dev/disk/by-id/virtio-SRC_TEST_0001"
REC_DISK="/dev/disk/by-id/virtio-REC_TEST_0001"
lsblk -o NAME,PATH,SIZE,MODEL,SERIAL,TYPE,MOUNTPOINTS
```

Create a GPT layout with EFI (256 MiB, `ef00`), ext4 root (1.5 GiB,
`8300`), and protected persistent partition (remaining space, `bf01`):

```bash
sgdisk --zap-all "$SRC_DISK"
sgdisk -n 1:0:+256M -t 1:ef00 -c 1:EFI "$SRC_DISK"
sgdisk -n 2:0:+1536M -t 2:8300 -c 2:root "$SRC_DISK"
sgdisk -n 3:0:0 -t 3:bf01 -c 3:persistent "$SRC_DISK"
partprobe "$SRC_DISK"
udevadm settle
```

Resolve stable `PARTUUID` paths:

```bash
EFI_PART="/dev/disk/by-partuuid/$(blkid -s PARTUUID -o value "${SRC_DISK}-part1")"
ROOT_PART="/dev/disk/by-partuuid/$(blkid -s PARTUUID -o value "${SRC_DISK}-part2")"
PERS_PART="/dev/disk/by-partuuid/$(blkid -s PARTUUID -o value "${SRC_DISK}-part3")"
```

Format EFI and root, populate canary files, write a distinct canary
pattern to the persistent partition (without formatting it as ext4), and
unmount everything on `SRC_DISK`:

```bash
mkfs.vfat -F 32 -n EFI "$EFI_PART"
mkfs.ext4 -L root "$ROOT_PART"

mkdir -p /mnt/tmp-efi /mnt/tmp-root
mount "$EFI_PART" /mnt/tmp-efi
printf 'efi-canary-stage0\n' > /mnt/tmp-efi/EFI_CANARY.txt
umount /mnt/tmp-efi

mount "$ROOT_PART" /mnt/tmp-root
printf 'root-canary-stage0\n' > /mnt/tmp-root/ROOT_CANARY.txt
umount /mnt/tmp-root

# Write a 16 MiB deterministic canary pattern into the persistent partition.
dd if=/dev/urandom of="$PERS_PART" bs=1M count=16 status=none
sync
```

Record **before-capture SHA-256 hashes** of all three source partitions
and the GPT header:

```bash
sha256sum "$EFI_PART" "$ROOT_PART" "$PERS_PART" > /tmp/source-before.sha256
sgdisk --backup=/tmp/source-gpt-before.bin "$SRC_DISK"
sha256sum /tmp/source-gpt-before.bin >> /tmp/source-before.sha256
cat /tmp/source-before.sha256
```

## 3. Prepare independent destination storage and verify build provenance

Format and mount the 12 GiB `REC_DISK` independently:

```bash
mkfs.ext4 -L recovery "$REC_DISK"
mkdir -p /mnt/recovery
mount "$REC_DISK" /mnt/recovery
mkdir -p /mnt/recovery/images /mnt/recovery/tmp
```

Verify the `hearthworks-image` binary checksum and embedded provenance:

```bash
cd /mnt/tools
sha256sum -c SHA256SUMS
./hearthworks-image version
```

Confirm `trusted_build: true`, `dirty: false`, `platform: linux/amd64`,
and the expected 64-character SHA-256 Git commit hash.

## 4. Dry run and mount/destination safety checks

1. Verify missing mountpoint check fails when `--output-mount` is
   omitted for a subdirectory:

   ```bash
   ! /mnt/tools/hearthworks-image capture --dry-run \
     --disk "$SRC_DISK" --root-part "$ROOT_PART" \
     --efi-part "$EFI_PART" --persistent-part "$PERS_PART" \
     --output-dir /mnt/recovery/images --stage stage0
   ```

2. Verify RAM-backed `tmpfs` destination is refused:

   ```bash
   mkdir -p /dev/shm/bad-dest
   ! /mnt/tools/hearthworks-image capture --dry-run \
     --disk "$SRC_DISK" --root-part "$ROOT_PART" \
     --efi-part "$EFI_PART" --persistent-part "$PERS_PART" \
     --output-dir /dev/shm/bad-dest --output-mount /dev/shm --stage stage0
   rmdir /dev/shm/bad-dest
   ```

3. Run a valid `--dry-run` with explicit `--output-mount /mnt/recovery`:

   ```bash
   /mnt/tools/hearthworks-image capture \
     --dry-run \
     --disk "$SRC_DISK" \
     --root-part "$ROOT_PART" \
     --efi-part "$EFI_PART" \
     --persistent-part "$PERS_PART" \
     --output-dir /mnt/recovery/images \
     --output-mount /mnt/recovery \
     --stage stage0 \
     --host-label vmtest01 \
     --artifact-name vmtest01-stage0-int
   ```

   Confirm exit `0`, accurate geometry/capacity output,
   `[PROTECTED: NOT IMAGED]` on `PERS_PART`, and that
   `/mnt/recovery/images` remains empty.

## 5. Full capture, source immutability check, and both verify modes

1. Run capture (default `stream` Partclone verification mode):

   ```bash
   /mnt/tools/hearthworks-image capture \
     --disk "$SRC_DISK" \
     --root-part "$ROOT_PART" \
     --efi-part "$EFI_PART" \
     --persistent-part "$PERS_PART" \
     --output-dir /mnt/recovery/images \
     --output-mount /mnt/recovery \
     --stage stage0 \
     --host-label vmtest01 \
     --artifact-name vmtest01-stage0-int \
     --installer-id debian-13.0.0-amd64-netinst.iso \
     --deployment-commit fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210
   ```

2. Verify source partitions and GPT are **bit-for-bit unchanged**:

   ```bash
   sha256sum "$EFI_PART" "$ROOT_PART" "$PERS_PART" > /tmp/source-after.sha256
   sgdisk --backup=/tmp/source-gpt-after.bin "$SRC_DISK"
   sha256sum /tmp/source-gpt-after.bin | sed 's/after/before/' >> /tmp/source-after.sha256
   diff -u /tmp/source-before.sha256 /tmp/source-after.sha256
   ```

3. Verify the published artifact in **both** `stream` and `temp-file`
   Partclone verification modes, and verify permissions (`0700`/`0600`):

   ```bash
   stat -c '%a %n' /mnt/recovery/images/vmtest01-stage0-int \
     /mnt/recovery/images/vmtest01-stage0-int/manifest.json

   /mnt/tools/hearthworks-image verify \
     --artifact-dir /mnt/recovery/images/vmtest01-stage0-int \
     --chkimg-mode stream

   /mnt/tools/hearthworks-image verify \
     --artifact-dir /mnt/recovery/images/vmtest01-stage0-int \
     --chkimg-mode temp-file \
     --tmp-dir /mnt/recovery/tmp
   ```

   Confirm `/mnt/recovery/tmp` is empty after `temp-file` verification.

## 6. Independent verification without root or source disk

Copy `/mnt/recovery/images/vmtest01-stage0-int` to a workstation (or
switch to an unprivileged user after detaching `source.qcow2`) and run:

```bash
./hearthworks-image verify --artifact-dir ./vmtest01-stage0-int
```

Confirm it exits `0` without root privileges or access to `SRC_DISK`.

## 7. Failure, corruption, collision, and interruption tests

1. **Publication collision:** re-run capture with the same
   `--artifact-name vmtest01-stage0-int`. Confirm it exits nonzero,
   leaves zero `.capture-staging-*` directories behind, and preserves
   the original artifact untouched.
2. **Corrupt artifact rejection:** copy `vmtest01-stage0-int` to
   `/mnt/recovery/tmp/corrupt-copy`, flip a byte in
   `root.ext4.partclone.zst` (and separately test adding a stray file or
   symlink inside the directory), and confirm `hearthworks-image verify`
   exits nonzero in every case.
3. **Interrupted capture / destination access loss:** start a capture
   with a new `--artifact-name vmtest01-stage0-cancel` and send
   `SIGINT` (`Ctrl-C`) or `SIGTERM` mid-stream (or test writing to a
   mounted loop image with insufficient space / read-only remount).
   Confirm exit is nonzero, `vmtest01-stage0-cancel` is never published,
   and no `.capture-staging-*` directory remains after clean signal
   cancellation.

## 8. Cleanup

Shut down the test VM and delete `"$TEST_DIR"` on the workstation.
