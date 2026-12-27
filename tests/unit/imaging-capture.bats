#!/usr/bin/env bats

setup() {
  capture_script="$(cd "$BATS_TEST_DIRNAME/../../baremetal/imaging" && pwd)/capture.sh"
  work_dir="$BATS_TEST_TMPDIR/work"
  mock_bin="$work_dir/bin"
  out_dir="$work_dir/output"
  ext_dir="$work_dir/external"
  state_dir="$work_dir/state"
  stderr_file="$work_dir/stderr.log"

  mkdir -p "$mock_bin" "$out_dir" "$ext_dir" "$state_dir"

  REAL_STAT="$(command -v stat)"
  REAL_READLINK="$(command -v readlink)"
  REAL_DD="$(command -v dd)"
  export REAL_STAT REAL_READLINK REAL_DD
  export MOCK_STATE_DIR="$state_dir"

  DISK_STABLE="/dev/disk/by-id/nvme-EXAMPLE_SSD_0001"
  EFI_STABLE="/dev/disk/by-partuuid/11111111-1111-4111-8111-111111111111"
  ROOT_STABLE="/dev/disk/by-partuuid/22222222-2222-4222-8222-222222222222"
  PERS_STABLE="/dev/disk/by-partuuid/33333333-3333-4333-8333-333333333333"
  OTHER_PART_STABLE="/dev/disk/by-partuuid/44444444-4444-4444-8444-444444444444"

  SHA256_HW_COMMIT="0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
  SHA256_DEP_COMMIT="fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

  printf 'package\tarchitecture\tversion\tstatus\tsource\nbash\tamd64\t5.2.37-1\tinstall ok installed\t\n' \
    >"$ext_dir/packages.tsv"
  printf '{"hostname":"host01","status":"complete"}\n' >"$ext_dir/metadata.json"

  create_mock_bin "$mock_bin"
}

link_host_cmd() {
  local cmd="$1"
  local target
  target="$(command -v "$cmd")"
  ln -s "$target" "$mock_bin/$cmd"
}

create_mock_bin() {
  local bin="$1"
  local cmd
  for cmd in bash cat chmod cp date dirname mkdir mktemp mv rm sha256sum tr uname wc zstd; do
    link_host_cmd "$cmd"
  done
  if command -v jq >/dev/null 2>&1; then
    link_host_cmd jq
  fi
  if command -v python3 >/dev/null 2>&1; then
    link_host_cmd python3
  fi

  cat >"$bin/readlink" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
target="${*: -1}"
case "$target" in
  /dev/disk/by-id/nvme-EXAMPLE_SSD_0001) printf '/dev/nvme0n1\n' ;;
  /dev/disk/by-partuuid/11111111-1111-4111-8111-111111111111) printf '/dev/nvme0n1p1\n' ;;
  /dev/disk/by-partuuid/22222222-2222-4222-8222-222222222222) printf '/dev/nvme0n1p2\n' ;;
  /dev/disk/by-partuuid/33333333-3333-4333-8333-333333333333) printf '/dev/nvme0n1p3\n' ;;
  /dev/disk/by-partuuid/44444444-4444-4444-8444-444444444444) printf '/dev/sdb1\n' ;;
  /dev/disk/by-id/nvme-EXAMPLE_SSD_0001-alias-root) printf '/dev/nvme0n1\n' ;;
  /dev/nvme0n1 | /dev/nvme0n1p1 | /dev/nvme0n1p2 | /dev/nvme0n1p3 | /dev/sdb | /dev/sdb1 | /dev/sdc1 | /dev/mapper/vg-backup)
    printf '%s\n' "$target"
    ;;
  *)
    exec "$REAL_READLINK" "$@"
    ;;
esac
EOF

  cat >"$bin/stat" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
target="${*: -1}"
if [[ "${1:-}" == "-c" && "${2:-}" == "%F" ]]; then
  case "$target" in
    /dev/nvme0n1 | /dev/nvme0n1p1 | /dev/nvme0n1p2 | /dev/nvme0n1p3 | /dev/sdb | /dev/sdb1 | /dev/sdc1)
      printf 'block special file\n'
      exit 0
      ;;
  esac
fi
exec "$REAL_STAT" "$@"
EOF

  cat >"$bin/lsblk" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
if [[ "${1:-}" == "--version" ]]; then
  printf 'lsblk from util-linux 2.40.2\n'
  exit 0
fi

dev="${*: -1}"
if [[ " $* " == *" --json "* ]]; then
  printf '{"blockdevices":[{"name":"/dev/nvme0n1","size":512110190592}]}\n'
  exit 0
fi

if [[ " $* " == *" --inverse "* ]]; then
  if [[ -n "${MOCK_DEST_ANCESTRY:-}" ]]; then
    printf '%b' "$MOCK_DEST_ANCESTRY"
  else
    printf '/dev/sdc1\n/dev/sdc\n'
  fi
  exit 0
fi

if [[ " $* " == *" --output PATH,MOUNTPOINTS "* ]]; then
  if [[ -n "${MOCK_DISK_MOUNTS:-}" ]]; then
    printf '%b' "$MOCK_DISK_MOUNTS"
  else
    printf '/dev/nvme0n1\n/dev/nvme0n1p1\n/dev/nvme0n1p2\n/dev/nvme0n1p3\n'
  fi
  exit 0
fi

if [[ " $* " == *" --output TYPE,PATH "* ]]; then
  if [[ "$dev" == "${MOCK_HOLDER_DEV:-}" ]]; then
    printf 'part %s\ncrypt /dev/mapper/luks-root\n' "$dev"
  else
    printf 'part %s\n' "$dev"
  fi
  exit 0
fi

if [[ " $* " == *" --pairs "* ]]; then
  root_fstype="${MOCK_ROOT_FSTYPE:-ext4}"
  efi_fstype="${MOCK_EFI_FSTYPE:-vfat}"
  efi_parttype="${MOCK_EFI_PARTTYPE-c12a7328-f81f-11d2-ba4b-00a0c93ec93b}"
  disk_pttype="${MOCK_DISK_PTTYPE:-gpt}"
  case "$dev" in
    /dev/nvme0n1)
      printf 'PATH="/dev/nvme0n1" KNAME="nvme0n1" PKNAME="" TYPE="disk" SIZE="512110190592" MODEL="EXAMPLE SSD" SERIAL="EX0001" WWN="eui.0001" PTTYPE="%s" PTUUID="00000000-0000-4000-8000-000000000000" PARTTYPE="" PARTUUID="" PARTLABEL="" START="" LOG-SEC="512" PHY-SEC="4096" FSTYPE="" UUID="" LABEL="" RO="0"\n' "$disk_pttype"
      ;;
    /dev/nvme0n1p1)
      printf 'PATH="/dev/nvme0n1p1" KNAME="nvme0n1p1" PKNAME="nvme0n1" TYPE="part" SIZE="4096" MODEL="" SERIAL="" WWN="" PTTYPE="" PTUUID="" PARTTYPE="%s" PARTUUID="11111111-1111-4111-8111-111111111111" PARTLABEL="EFI" START="2048" LOG-SEC="512" PHY-SEC="4096" FSTYPE="%s" UUID="ABCD-1234" LABEL="EFI" RO="0"\n' "$efi_parttype" "$efi_fstype"
      ;;
    /dev/nvme0n1p2)
      printf 'PATH="/dev/nvme0n1p2" KNAME="nvme0n1p2" PKNAME="nvme0n1" TYPE="part" SIZE="68719476736" MODEL="" SERIAL="" WWN="" PTTYPE="" PTUUID="" PARTTYPE="0fc63daf-8483-4772-8e79-3d69d8477de4" PARTUUID="22222222-2222-4222-8222-222222222222" PARTLABEL="root" START="2099200" LOG-SEC="512" PHY-SEC="4096" FSTYPE="%s" UUID="aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa" LABEL="root" RO="0"\n' "$root_fstype"
      ;;
    /dev/nvme0n1p3)
      printf 'PATH="/dev/nvme0n1p3" KNAME="nvme0n1p3" PKNAME="nvme0n1" TYPE="part" SIZE="442316972032" MODEL="" SERIAL="" WWN="" PTTYPE="" PTUUID="" PARTTYPE="6a898cc3-1dd2-11b2-99a6-080020736631" PARTUUID="33333333-3333-4333-8333-333333333333" PARTLABEL="persistent" START="136316928" LOG-SEC="512" PHY-SEC="4096" FSTYPE="" UUID="" LABEL="" RO="0"\n'
      ;;
    /dev/sdb1)
      printf 'PATH="/dev/sdb1" KNAME="sdb1" PKNAME="sdb" TYPE="part" SIZE="68719476736" MODEL="" SERIAL="" WWN="" PTTYPE="" PTUUID="" PARTTYPE="0fc63daf-8483-4772-8e79-3d69d8477de4" PARTUUID="44444444-4444-4444-8444-444444444444" PARTLABEL="other" START="2048" LOG-SEC="512" PHY-SEC="4096" FSTYPE="ext4" UUID="bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb" LABEL="other" RO="0"\n'
      ;;
    *)
      printf 'lsblk: %s: not a block device\n' "$dev" >&2
      exit 32
      ;;
  esac
  exit 0
fi
exit 1
EOF

  cat >"$bin/findmnt" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
if [[ " $* " == *" --source "* ]]; then
  src="${*: -1}"
  if [[ "$src" == "${MOCK_MOUNTED_SOURCE:-}" ]]; then
    printf '/mnt/mounted %s ext4 rw\n' "$src"
  fi
  exit 0
fi
if [[ " $* " == *" --target "* ]]; then
  printf '%s ext4 /mnt/recovery\n' "${MOCK_DEST_SOURCE:-/dev/sdc1}"
  exit 0
fi
exit 0
EOF

  cat >"$bin/blkid" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
if [[ -n "${MOCK_FAIL_BLKID:-}" ]]; then
  exit 2
fi
if [[ "${1:-}" == "-o" ]]; then
  dev="${*: -1}"
  case "$dev" in
    /dev/nvme0n1p2) printf '%s\n' "${MOCK_BLKID_ROOT_TYPE-ext4}" ;;
    /dev/nvme0n1p1) printf '%s\n' "${MOCK_BLKID_EFI_TYPE-vfat}" ;;
  esac
  exit 0
fi
printf '/dev/nvme0n1p1: TYPE="vfat"\n/dev/nvme0n1p2: TYPE="ext4"\n'
EOF

  cat >"$bin/swapon" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
if [[ -n "${MOCK_FAIL_SWAPON:-}" ]]; then
  exit 1
fi
if [[ -n "${MOCK_ACTIVE_SWAP:-}" ]]; then
  printf '%s\n' "$MOCK_ACTIVE_SWAP"
fi
EOF

  cat >"$bin/sgdisk" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
if [[ "${1:-}" == "--version" ]]; then
  printf 'GPT fdisk (sgdisk) version 1.0.10\n'
  exit 0
fi
if [[ -n "${MOCK_FAIL_SGDISK:-}" ]]; then
  printf 'sgdisk: simulated failure\n' >&2
  exit 1
fi
for arg in "$@"; do
  if [[ "$arg" == --backup=* ]]; then
    out="${arg#--backup=}"
    printf 'MOCK_GPT_BACKUP_HEADER_AND_TABLE_DATA\n' >"$out"
    exit 0
  fi
done
printf 'Disk /dev/nvme0n1: 1000215216 sectors\n'
EOF

  cat >"$bin/sfdisk" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
if [[ "${1:-}" == "--version" ]]; then
  printf 'sfdisk from util-linux 2.40.2\n'
  exit 0
fi
if [[ "${1:-}" == "--json" ]]; then
  printf '{"partitiontable":{"label":"gpt","device":"/dev/nvme0n1"}}\n'
else
  printf 'label: gpt\ndevice: /dev/nvme0n1\n'
fi
EOF

  cat >"$bin/partclone.ext4" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
if [[ "${1:-}" == "--version" ]]; then
  printf 'Partclone v0.3.27\n'
  exit 0
fi
printf '%s\n' "$*" >"${MOCK_STATE_DIR}/partclone.ext4.args"
if [[ -n "${MOCK_FAIL_PARTCLONE:-}" ]]; then
  printf 'partclone.ext4: simulated dirty filesystem failure\n' >&2
  exit 1
fi
log_file=""
while (($# > 0)); do
  case "$1" in
    -L)
      log_file="$2"
      shift 2
      ;;
    *)
      shift
      ;;
  esac
done
if [[ -n "$log_file" ]]; then
  printf 'Partclone ext4 clone completed\n' >"$log_file"
fi
printf 'PARTCLONE_MOCK_MAGIC_V1\next4-allocated-blocks-payload\n'
EOF

  cat >"$bin/partclone.chkimg" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
if [[ "${1:-}" == "--version" ]]; then
  printf 'Partclone v0.3.27\n'
  exit 0
fi
if [[ -n "${MOCK_FAIL_CHKIMG:-}" ]]; then
  printf 'partclone.chkimg: simulated corrupt image\n' >&2
  exit 1
fi
src=""
while (($# > 0)); do
  case "$1" in
    -s)
      src="$2"
      shift 2
      ;;
    -L)
      shift 2
      ;;
    *)
      shift
      ;;
  esac
done
if [[ "$src" == "-" ]]; then
  data="$(cat)"
else
  data="$(cat -- "$src")"
fi
if [[ "$data" != PARTCLONE_MOCK_MAGIC_V1* ]]; then
  printf 'partclone.chkimg: invalid magic header\n' >&2
  exit 1
fi
printf 'Checked successfully.\n'
EOF

  cat >"$bin/dd" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
if [[ "$*" == *"if=/dev/nvme0n1p1"* ]]; then
  # Emit exactly 4096 bytes matching mock EFI partition size.
  printf '%4096s' '' | tr ' ' 'E'
  exit 0
fi
exec "$REAL_DD" "$@"
EOF

  chmod +x \
    "$bin/readlink" "$bin/stat" "$bin/lsblk" "$bin/findmnt" \
    "$bin/blkid" "$bin/swapon" "$bin/sgdisk" "$bin/sfdisk" \
    "$bin/partclone.ext4" "$bin/partclone.chkimg" "$bin/dd"
}

@test "dry-run validates preflight without creating staging directories or writing artifacts" {
  local rc=0
  PATH="$mock_bin" "$capture_script" \
    --dry-run \
    --disk "$DISK_STABLE" \
    --root-part "$ROOT_STABLE" \
    --efi-part "$EFI_STABLE" \
    --persistent-part "$PERS_STABLE" \
    --output-dir "$out_dir" \
    --stage stage0 \
    --host-label host01 \
    --hearthworks-commit "$SHA256_HW_COMMIT" \
    --deployment-commit "$SHA256_DEP_COMMIT" \
    2>"$stderr_file" || rc=$?

  [ "$rc" -eq 0 ]
  grep -q 'Preflight passed:' "$stderr_file"
  grep -q '\[PROTECTED: NOT IMAGED\]' "$stderr_file"
  grep -q 'Dry-run complete:' "$stderr_file"
  [ -z "$(ls -A "$out_dir")" ]
}

@test "successful stage0 capture writes verified artifacts, 64-char SHA-256 commits, external metadata, and restrictive permissions" {
  local rc=0
  PATH="$mock_bin" "$capture_script" \
    --disk "$DISK_STABLE" \
    --root-part "$ROOT_STABLE" \
    --efi-part "$EFI_STABLE" \
    --persistent-part "$PERS_STABLE" \
    --output-dir "$out_dir" \
    --stage stage0 \
    --artifact-name "host01-stage0-test" \
    --host-label host01 \
    --package-manifest "$ext_dir/packages.tsv" \
    --inventory-metadata "$ext_dir/metadata.json" \
    --installer-id "debian-13.0.0-amd64-netinst.iso" \
    --hearthworks-commit "$SHA256_HW_COMMIT" \
    --deployment-commit "$SHA256_DEP_COMMIT" \
    2>"$stderr_file" || rc=$?

  [ "$rc" -eq 0 ]
  local art="$out_dir/host01-stage0-test"
  [ -d "$art" ]
  [ -f "$art/manifest.json" ]
  [ -f "$art/SHA256SUMS" ]
  [ -f "$art/root.ext4.partclone.zst" ]
  [ -f "$art/efi.raw.zst" ]
  [ -f "$art/gpt-backup.bin" ]
  [ -f "$art/metadata/lsblk-disk.json" ]
  [ -f "$art/metadata/sfdisk-dump.txt" ]
  [ -f "$art/metadata/sfdisk.json" ]
  [ -f "$art/metadata/sgdisk-print.txt" ]
  [ -f "$art/external/packages.tsv" ]
  [ -f "$art/external/inventory-metadata.json" ]

  # Verify restrictive permissions (0700 directory, 0600 files).
  [ "$(stat -c %a "$art")" = "700" ]
  [ "$(stat -c %a "$art/manifest.json")" = "600" ]
  [ "$(stat -c %a "$art/root.ext4.partclone.zst")" = "600" ]

  # Verify 64-character SHA-256 commit hashes and protected persistent flag.
  grep -q "\"hearthworks_commit\": \"${SHA256_HW_COMMIT}\"" "$art/manifest.json"
  grep -q "\"deployment_commit\": \"${SHA256_DEP_COMMIT}\"" "$art/manifest.json"
  grep -q '"imaged": false' "$art/manifest.json"

  # Ensure partclone.ext4 was invoked cleanly without force or ignore flags and never on persistent partition.
  ! grep -qE '(^| )(-F|--force|-I|--ignore_fschk|--ignore_crc)( |$)' "$state_dir/partclone.ext4.args"
  ! grep -q '/dev/nvme0n1p3' "$state_dir/partclone.ext4.args"

  # Ensure no leftover staging directories remain.
  [ -z "$(find "$out_dir" -maxdepth 1 -name '.capture-staging-*')" ]
}

@test "rejects transient device names and invalid CLI arguments" {
  local rc=0
  PATH="$mock_bin" "$capture_script" \
    --disk /dev/nvme0n1 \
    --root-part "$ROOT_STABLE" \
    --efi-part "$EFI_STABLE" \
    --persistent-part "$PERS_STABLE" \
    --output-dir "$out_dir" \
    --stage stage0 2>"$stderr_file" || rc=$?
  [ "$rc" -eq 2 ]
  grep -q 'must use a stable /dev/disk/by-\*' "$stderr_file"

  rc=0
  PATH="$mock_bin" "$capture_script" \
    --disk "$DISK_STABLE" \
    --root-part "$ROOT_STABLE" \
    --efi-part "$EFI_STABLE" \
    --persistent-part "$PERS_STABLE" \
    --output-dir "$out_dir" \
    --stage stage9 2>"$stderr_file" || rc=$?
  [ "$rc" -eq 2 ]

  rc=0
  PATH="$mock_bin" "$capture_script" \
    --disk "$DISK_STABLE" \
    --root-part "$ROOT_STABLE" \
    --efi-part "$EFI_STABLE" \
    --persistent-part "$PERS_STABLE" \
    --output-dir "$out_dir" \
    --stage stage0 \
    --hearthworks-commit "short123" 2>"$stderr_file" || rc=$?
  [ "$rc" -eq 2 ]
}

@test "rejects invalid device relationships, wrong parent disk, and wrong filesystem types" {
  # Whole disk passed as root partition.
  local rc=0
  PATH="$mock_bin" "$capture_script" --dry-run \
    --disk "$DISK_STABLE" \
    --root-part "/dev/disk/by-id/nvme-EXAMPLE_SSD_0001-alias-root" \
    --efi-part "$EFI_STABLE" \
    --persistent-part "$PERS_STABLE" \
    --output-dir "$out_dir" \
    --stage stage0 2>"$stderr_file" || rc=$?
  [ "$rc" -ne 0 ]
  grep -q 'whole physical disk' "$stderr_file"

  # Duplicate partition paths.
  rc=0
  PATH="$mock_bin" "$capture_script" --dry-run \
    --disk "$DISK_STABLE" \
    --root-part "$ROOT_STABLE" \
    --efi-part "$EFI_STABLE" \
    --persistent-part "$ROOT_STABLE" \
    --output-dir "$out_dir" \
    --stage stage0 2>"$stderr_file" || rc=$?
  [ "$rc" -ne 0 ]
  grep -q 'distinct partitions' "$stderr_file"

  # Partition from a different physical disk.
  rc=0
  PATH="$mock_bin" "$capture_script" --dry-run \
    --disk "$DISK_STABLE" \
    --root-part "$OTHER_PART_STABLE" \
    --efi-part "$EFI_STABLE" \
    --persistent-part "$PERS_STABLE" \
    --output-dir "$out_dir" \
    --stage stage0 2>"$stderr_file" || rc=$?
  [ "$rc" -ne 0 ]
  grep -q 'does not belong to --disk' "$stderr_file"

  # Wrong filesystem type on root partition.
  rc=0
  PATH="$mock_bin" MOCK_ROOT_FSTYPE="xfs" "$capture_script" --dry-run \
    --disk "$DISK_STABLE" \
    --root-part "$ROOT_STABLE" \
    --efi-part "$EFI_STABLE" \
    --persistent-part "$PERS_STABLE" \
    --output-dir "$out_dir" \
    --stage stage0 2>"$stderr_file" || rc=$?
  [ "$rc" -ne 0 ]
  grep -q "expected 'ext4'" "$stderr_file"

  # Wrong or missing EFI partition type GUID.
  rc=0
  PATH="$mock_bin" MOCK_EFI_PARTTYPE="0fc63daf-8483-4772-8e79-3d69d8477de4" "$capture_script" --dry-run \
    --disk "$DISK_STABLE" \
    --root-part "$ROOT_STABLE" \
    --efi-part "$EFI_STABLE" \
    --persistent-part "$PERS_STABLE" \
    --output-dir "$out_dir" \
    --stage stage0 2>"$stderr_file" || rc=$?
  [ "$rc" -ne 0 ]
  grep -q 'EFI System Partition GUID' "$stderr_file"

  rc=0
  PATH="$mock_bin" MOCK_EFI_PARTTYPE="" "$capture_script" --dry-run \
    --disk "$DISK_STABLE" \
    --root-part "$ROOT_STABLE" \
    --efi-part "$EFI_STABLE" \
    --persistent-part "$PERS_STABLE" \
    --output-dir "$out_dir" \
    --stage stage0 2>"$stderr_file" || rc=$?
  [ "$rc" -ne 0 ]
  grep -q "PARTTYPE='missing'" "$stderr_file"

  # blkid failure, empty output, or disagreement must fail closed.
  rc=0
  PATH="$mock_bin" MOCK_FAIL_BLKID=1 "$capture_script" --dry-run \
    --disk "$DISK_STABLE" \
    --root-part "$ROOT_STABLE" \
    --efi-part "$EFI_STABLE" \
    --persistent-part "$PERS_STABLE" \
    --output-dir "$out_dir" \
    --stage stage0 2>"$stderr_file" || rc=$?
  [ "$rc" -ne 0 ]
  grep -q 'blkid failed probing' "$stderr_file"

  rc=0
  PATH="$mock_bin" MOCK_BLKID_ROOT_TYPE="" "$capture_script" --dry-run \
    --disk "$DISK_STABLE" \
    --root-part "$ROOT_STABLE" \
    --efi-part "$EFI_STABLE" \
    --persistent-part "$PERS_STABLE" \
    --output-dir "$out_dir" \
    --stage stage0 2>"$stderr_file" || rc=$?
  [ "$rc" -ne 0 ]
  grep -q 'blkid returned empty filesystem type' "$stderr_file"

  rc=0
  PATH="$mock_bin" MOCK_BLKID_ROOT_TYPE="xfs" "$capture_script" --dry-run \
    --disk "$DISK_STABLE" \
    --root-part "$ROOT_STABLE" \
    --efi-part "$EFI_STABLE" \
    --persistent-part "$PERS_STABLE" \
    --output-dir "$out_dir" \
    --stage stage0 2>"$stderr_file" || rc=$?
  [ "$rc" -ne 0 ]
  grep -q 'filesystem mismatch between lsblk' "$stderr_file"
}

@test "refuses mounted source partitions, active holders, and active swap" {
  local rc=0
  PATH="$mock_bin" MOCK_MOUNTED_SOURCE="/dev/nvme0n1p2" "$capture_script" --dry-run \
    --disk "$DISK_STABLE" \
    --root-part "$ROOT_STABLE" \
    --efi-part "$EFI_STABLE" \
    --persistent-part "$PERS_STABLE" \
    --output-dir "$out_dir" \
    --stage stage0 2>"$stderr_file" || rc=$?
  [ "$rc" -ne 0 ]
  grep -q 'currently mounted' "$stderr_file"

  rc=0
  PATH="$mock_bin" MOCK_DISK_MOUNTS="/dev/nvme0n1\n/dev/nvme0n1p1 /boot/efi\n" "$capture_script" --dry-run \
    --disk "$DISK_STABLE" \
    --root-part "$ROOT_STABLE" \
    --efi-part "$EFI_STABLE" \
    --persistent-part "$PERS_STABLE" \
    --output-dir "$out_dir" \
    --stage stage0 2>"$stderr_file" || rc=$?
  [ "$rc" -ne 0 ]
  grep -q 'mounted/in-use' "$stderr_file"

  rc=0
  PATH="$mock_bin" MOCK_HOLDER_DEV="/dev/nvme0n1p2" "$capture_script" --dry-run \
    --disk "$DISK_STABLE" \
    --root-part "$ROOT_STABLE" \
    --efi-part "$EFI_STABLE" \
    --persistent-part "$PERS_STABLE" \
    --output-dir "$out_dir" \
    --stage stage0 2>"$stderr_file" || rc=$?
  [ "$rc" -ne 0 ]
  grep -q 'active holder' "$stderr_file"

  rc=0
  PATH="$mock_bin" MOCK_ACTIVE_SWAP="/dev/nvme0n1p3" "$capture_script" --dry-run \
    --disk "$DISK_STABLE" \
    --root-part "$ROOT_STABLE" \
    --efi-part "$EFI_STABLE" \
    --persistent-part "$PERS_STABLE" \
    --output-dir "$out_dir" \
    --stage stage0 2>"$stderr_file" || rc=$?
  [ "$rc" -ne 0 ]
  grep -q 'active swap' "$stderr_file"

  rc=0
  PATH="$mock_bin" MOCK_FAIL_SWAPON=1 "$capture_script" --dry-run \
    --disk "$DISK_STABLE" \
    --root-part "$ROOT_STABLE" \
    --efi-part "$EFI_STABLE" \
    --persistent-part "$PERS_STABLE" \
    --output-dir "$out_dir" \
    --stage stage0 2>"$stderr_file" || rc=$?
  [ "$rc" -ne 0 ]
  grep -q 'failed checking active swap devices via swapon' "$stderr_file"

  rm -f "$mock_bin/blkid"
  rc=0
  PATH="$mock_bin" "$capture_script" --dry-run \
    --disk "$DISK_STABLE" \
    --root-part "$ROOT_STABLE" \
    --efi-part "$EFI_STABLE" \
    --persistent-part "$PERS_STABLE" \
    --output-dir "$out_dir" \
    --stage stage0 2>"$stderr_file" || rc=$?
  [ "$rc" -ne 0 ]
  grep -q 'Required command not found: blkid' "$stderr_file"
}

@test "refuses output directory backed by the source physical disk" {
  local rc=0
  PATH="$mock_bin" MOCK_DEST_SOURCE="/dev/mapper/vg-backup" \
    MOCK_DEST_ANCESTRY="/dev/mapper/vg-backup\n/dev/nvme0n1p3\n/dev/nvme0n1\n" \
    "$capture_script" --dry-run \
    --disk "$DISK_STABLE" \
    --root-part "$ROOT_STABLE" \
    --efi-part "$EFI_STABLE" \
    --persistent-part "$PERS_STABLE" \
    --output-dir "$out_dir" \
    --stage stage0 2>"$stderr_file" || rc=$?

  [ "$rc" -ne 0 ]
  grep -q 'backed by source disk' "$stderr_file"
}

@test "refuses output collision without overwriting existing recovery artifact" {
  mkdir -p "$out_dir/existing-stage0"
  printf 'keep-me\n' >"$out_dir/existing-stage0/sentinel.txt"

  local rc=0
  PATH="$mock_bin" "$capture_script" \
    --disk "$DISK_STABLE" \
    --root-part "$ROOT_STABLE" \
    --efi-part "$EFI_STABLE" \
    --persistent-part "$PERS_STABLE" \
    --output-dir "$out_dir" \
    --stage stage0 \
    --artifact-name "existing-stage0" 2>"$stderr_file" || rc=$?

  [ "$rc" -ne 0 ]
  grep -q 'already exists' "$stderr_file"
  [ "$(cat "$out_dir/existing-stage0/sentinel.txt")" = "keep-me" ]
}

@test "command failure during capture cleans up staging and never publishes false success" {
  local rc=0
  PATH="$mock_bin" MOCK_FAIL_PARTCLONE=1 "$capture_script" \
    --disk "$DISK_STABLE" \
    --root-part "$ROOT_STABLE" \
    --efi-part "$EFI_STABLE" \
    --persistent-part "$PERS_STABLE" \
    --output-dir "$out_dir" \
    --stage stage0 \
    --artifact-name "failed-partclone" 2>"$stderr_file" || rc=$?

  [ "$rc" -ne 0 ]
  grep -q 'Root partition capture failed' "$stderr_file"
  [ ! -e "$out_dir/failed-partclone" ]
  [ -z "$(ls -A "$out_dir")" ]
}

@test "post-capture verification failure cleans up staging and never publishes" {
  local rc=0
  PATH="$mock_bin" MOCK_FAIL_CHKIMG=1 "$capture_script" \
    --disk "$DISK_STABLE" \
    --root-part "$ROOT_STABLE" \
    --efi-part "$EFI_STABLE" \
    --persistent-part "$PERS_STABLE" \
    --output-dir "$out_dir" \
    --stage stage1 \
    --artifact-name "failed-verify" 2>"$stderr_file" || rc=$?

  [ "$rc" -ne 0 ]
  grep -q 'Post-capture verification failed' "$stderr_file"
  [ ! -e "$out_dir/failed-verify" ]
  [ -z "$(ls -A "$out_dir")" ]
}
