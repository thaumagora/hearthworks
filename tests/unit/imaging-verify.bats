#!/usr/bin/env bats

setup() {
  verify_script="$(cd "$BATS_TEST_DIRNAME/../../baremetal/imaging" && pwd)/verify.sh"
  work_dir="$BATS_TEST_TMPDIR/work"
  mock_bin="$work_dir/bin"
  art_dir="$work_dir/artifact"
  tmp_dir="$work_dir/tmp"
  stderr_file="$work_dir/stderr.log"

  mkdir -p "$mock_bin" "$art_dir/metadata" "$art_dir/external" "$tmp_dir"
  create_mock_bin "$mock_bin"
  create_valid_artifact "$art_dir"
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
  for cmd in bash cat mktemp rm sha256sum stat wc zstd; do
    link_host_cmd "$cmd"
  done
  if command -v jq >/dev/null 2>&1; then
    link_host_cmd jq
  fi
  if command -v python3 >/dev/null 2>&1; then
    link_host_cmd python3
  fi

  cat >"$bin/partclone.chkimg" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
if [[ -n "${MOCK_CHKIMG_LOG:-}" ]]; then
  printf '%s\n' "$*" >"$MOCK_CHKIMG_LOG"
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
  printf 'partclone.chkimg: corrupt image payload\n' >&2
  exit 1
fi
EOF
  chmod +x "$bin/partclone.chkimg"
}

rehash_artifact() {
  local dir="$1"
  (
    cd "$dir"
    sha256sum \
      manifest.json \
      root.ext4.partclone.zst \
      efi.raw.zst \
      gpt-backup.bin \
      metadata/lsblk-disk.json \
      metadata/sfdisk-dump.txt \
      metadata/sfdisk.json \
      metadata/sgdisk-print.txt \
      external/packages.tsv >SHA256SUMS
  )
}

create_valid_artifact() {
  local dir="$1"
  printf 'PARTCLONE_MOCK_MAGIC_V1\next4-blocks\n' | zstd -c -q >"$dir/root.ext4.partclone.zst"
  printf '%4096s' '' | tr ' ' 'E' | zstd -c -q >"$dir/efi.raw.zst"
  printf 'MOCK_GPT_BACKUP_BYTES\n' >"$dir/gpt-backup.bin"
  printf '{"blockdevices":[]}\n' >"$dir/metadata/lsblk-disk.json"
  printf 'label: gpt\n' >"$dir/metadata/sfdisk-dump.txt"
  printf '{"partitiontable":{"label":"gpt"}}\n' >"$dir/metadata/sfdisk.json"
  printf 'Disk /dev/nvme0n1\n' >"$dir/metadata/sgdisk-print.txt"
  printf 'package\tarchitecture\tversion\tstatus\tsource\nbash\tamd64\t5.2.37-1\tinstall ok installed\t\n' >"$dir/external/packages.tsv"

  local root_sz efi_sz gpt_sz
  root_sz="$(stat -c %s "$dir/root.ext4.partclone.zst")"
  efi_sz="$(stat -c %s "$dir/efi.raw.zst")"
  gpt_sz="$(stat -c %s "$dir/gpt-backup.bin")"

  cat >"$dir/manifest.json" <<EOF
{
  "schema_version": 1,
  "captured_at_utc": "2026-12-25T10:00:00Z",
  "stage": "stage0",
  "artifact_name": "host01-stage0-20261225T100000Z",
  "host_label": "host01",
  "collector": {
    "name": "hearthworks-imaging-capture",
    "version": "0.1.0"
  },
  "provenance": {
    "hearthworks_commit": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
    "deployment_commit": "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210",
    "installer_id": "debian-13.0.0-amd64-netinst.iso",
    "recovery_environment": {
      "os_pretty_name": "SystemRescue",
      "kernel_release": "6.12.0"
    }
  },
  "tools": {
    "partclone_ext4": "Partclone v0.3.27",
    "partclone_chkimg": "Partclone v0.3.27",
    "zstd": "zstd 1.5.5",
    "sgdisk": "sgdisk 1.0.10",
    "sfdisk": "sfdisk 2.40.2",
    "lsblk": "lsblk 2.40.2",
    "sha256sum": "sha256sum 9.5"
  },
  "source": {
    "disk": {
      "stable_path": "/dev/disk/by-id/nvme-EXAMPLE_SSD_0001",
      "resolved_path": "/dev/nvme0n1",
      "kname": "nvme0n1",
      "size_bytes": 512110190592,
      "logical_sector_size": 512,
      "physical_sector_size": 4096,
      "model": "EXAMPLE SSD",
      "serial": "EX0001",
      "wwn": "eui.0001",
      "pttype": "gpt",
      "ptuuid": "00000000-0000-4000-8000-000000000000"
    },
    "root_partition": {
      "stable_path": "/dev/disk/by-partuuid/22222222-2222-4222-8222-222222222222",
      "resolved_path": "/dev/nvme0n1p2",
      "kname": "nvme0n1p2",
      "size_bytes": 68719476736,
      "start_sector": 2099200,
      "fstype": "ext4",
      "uuid": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
      "label": "root",
      "partuuid": "22222222-2222-4222-8222-222222222222",
      "partlabel": "root",
      "parttype": "0fc63daf-8483-4772-8e79-3d69d8477de4"
    },
    "efi_partition": {
      "stable_path": "/dev/disk/by-partuuid/11111111-1111-4111-8111-111111111111",
      "resolved_path": "/dev/nvme0n1p1",
      "kname": "nvme0n1p1",
      "size_bytes": 4096,
      "start_sector": 2048,
      "fstype": "vfat",
      "uuid": "ABCD-1234",
      "label": "EFI",
      "partuuid": "11111111-1111-4111-8111-111111111111",
      "partlabel": "EFI",
      "parttype": "c12a7328-f81f-11d2-ba4b-00a0c93ec93b"
    },
    "protected_persistent_partition": {
      "stable_path": "/dev/disk/by-partuuid/33333333-3333-4333-8333-333333333333",
      "resolved_path": "/dev/nvme0n1p3",
      "kname": "nvme0n1p3",
      "size_bytes": 442316972032,
      "start_sector": 136316928,
      "fstype": null,
      "uuid": null,
      "label": null,
      "partuuid": "33333333-3333-4333-8333-333333333333",
      "partlabel": "persistent",
      "parttype": "6a898cc3-1dd2-11b2-99a6-080020736631",
      "imaged": false
    }
  },
  "artifacts": {
    "root_image": {
      "path": "root.ext4.partclone.zst",
      "format": "partclone.ext4+zstd",
      "zstd_level": 3,
      "compressed_size_bytes": ${root_sz}
    },
    "efi_image": {
      "path": "efi.raw.zst",
      "format": "raw+zstd",
      "zstd_level": 3,
      "compressed_size_bytes": ${efi_sz},
      "expected_uncompressed_size_bytes": 4096
    },
    "gpt_backup": {
      "path": "gpt-backup.bin",
      "size_bytes": ${gpt_sz},
      "disaster_recovery_only": true
    },
    "metadata_files": [
      "metadata/lsblk-disk.json",
      "metadata/sfdisk-dump.txt",
      "metadata/sfdisk.json",
      "metadata/sgdisk-print.txt"
    ],
    "external_files": {
      "package_manifest": "external/packages.tsv",
      "inventory_metadata": null
    }
  },
  "checksums_file": "SHA256SUMS"
}
EOF

  rehash_artifact "$dir"
}

@test "verifies a valid artifact set in stream mode and temp-file mode and cleans up temp dir" {
  local chklog="$work_dir/chkimg.log"
  local rc=0
  PATH="$mock_bin" MOCK_CHKIMG_LOG="$chklog" \
    "$verify_script" --artifact-dir "$art_dir" --chkimg-mode stream --tmp-dir "$tmp_dir" \
    2>"$stderr_file" || rc=$?

  [ "$rc" -eq 0 ]
  grep -q -- '-s -' "$chklog"
  grep -q 'Artifact integrity verification passed' "$stderr_file"
  grep -q 'does not prove a successful restoration or boot' "$stderr_file"
  [ -z "$(ls -A "$tmp_dir")" ]

  rc=0
  PATH="$mock_bin" MOCK_CHKIMG_LOG="$chklog" \
    "$verify_script" --artifact-dir "$art_dir" --chkimg-mode temp-file --tmp-dir "$tmp_dir" \
    2>"$stderr_file" || rc=$?

  [ "$rc" -eq 0 ]
  grep -q 'root.ext4.partclone' "$chklog"
  [ -z "$(ls -A "$tmp_dir")" ]
}

@test "fails when a required artifact file is missing" {
  rm -f "$art_dir/gpt-backup.bin"

  local rc=0
  PATH="$mock_bin" "$verify_script" --artifact-dir "$art_dir" --tmp-dir "$tmp_dir" 2>"$stderr_file" || rc=$?
  [ "$rc" -ne 0 ]
  grep -q 'Missing or unreadable required artifact file: gpt-backup.bin' "$stderr_file"
}

@test "fails on SHA256SUMS mismatch or omitted core file" {
  printf 'tampered\n' >>"$art_dir/metadata/sfdisk-dump.txt"

  local rc=0
  PATH="$mock_bin" "$verify_script" --artifact-dir "$art_dir" --tmp-dir "$tmp_dir" 2>"$stderr_file" || rc=$?
  [ "$rc" -ne 0 ]
  grep -q 'SHA256SUMS checksum verification failed' "$stderr_file"

  # Restore valid artifact, then remove gpt-backup.bin from SHA256SUMS.
  create_valid_artifact "$art_dir"
  grep -v 'gpt-backup.bin' "$art_dir/SHA256SUMS" >"$art_dir/SHA256SUMS.new"
  mv "$art_dir/SHA256SUMS.new" "$art_dir/SHA256SUMS"

  rc=0
  PATH="$mock_bin" "$verify_script" --artifact-dir "$art_dir" --tmp-dir "$tmp_dir" 2>"$stderr_file" || rc=$?
  [ "$rc" -ne 0 ]
  grep -q 'SHA256SUMS does not cover required artifact file: gpt-backup.bin' "$stderr_file"
}

@test "fails on corrupt Zstandard stream even when SHA256SUMS and manifest sizes are updated" {
  printf 'not-a-valid-zstd-frame\n' >"$art_dir/efi.raw.zst"
  local new_efi_sz
  new_efi_sz="$(stat -c %s "$art_dir/efi.raw.zst")"
  sed -i "/\"efi_image\":/,/}/ s/\"compressed_size_bytes\": [0-9]*/\"compressed_size_bytes\": ${new_efi_sz}/" "$art_dir/manifest.json"
  rehash_artifact "$art_dir"

  local rc=0
  PATH="$mock_bin" "$verify_script" --artifact-dir "$art_dir" --tmp-dir "$tmp_dir" 2>"$stderr_file" || rc=$?
  [ "$rc" -ne 0 ]
  grep -q 'Zstandard integrity check failed for efi.raw.zst' "$stderr_file"
}

@test "fails when EFI decompressed byte size disagrees with manifest" {
  printf 'too-short' | zstd -c -q >"$art_dir/efi.raw.zst"
  local new_efi_sz
  new_efi_sz="$(stat -c %s "$art_dir/efi.raw.zst")"
  sed -i "/\"efi_image\":/,/}/ s/\"compressed_size_bytes\": [0-9]*/\"compressed_size_bytes\": ${new_efi_sz}/" "$art_dir/manifest.json"
  rehash_artifact "$art_dir"

  local rc=0
  PATH="$mock_bin" "$verify_script" --artifact-dir "$art_dir" --tmp-dir "$tmp_dir" 2>"$stderr_file" || rc=$?
  [ "$rc" -ne 0 ]
  grep -q 'EFI uncompressed size mismatch' "$stderr_file"
}

@test "fails when partclone.chkimg rejects corrupt Partclone payload" {
  printf 'CORRUPT_PAYLOAD_NO_MAGIC\n' | zstd -c -q >"$art_dir/root.ext4.partclone.zst"
  local new_root_sz
  new_root_sz="$(stat -c %s "$art_dir/root.ext4.partclone.zst")"
  sed -i "/\"root_image\":/,/}/ s/\"compressed_size_bytes\": [0-9]*/\"compressed_size_bytes\": ${new_root_sz}/" "$art_dir/manifest.json"
  rehash_artifact "$art_dir"

  local rc=0
  PATH="$mock_bin" "$verify_script" --artifact-dir "$art_dir" --chkimg-mode stream --tmp-dir "$tmp_dir" 2>"$stderr_file" || rc=$?
  [ "$rc" -ne 0 ]
  grep -q 'Partclone image verification failed' "$stderr_file"

  rc=0
  PATH="$mock_bin" "$verify_script" --artifact-dir "$art_dir" --chkimg-mode temp-file --tmp-dir "$tmp_dir" 2>"$stderr_file" || rc=$?
  [ "$rc" -ne 0 ]
  grep -q 'Partclone image verification failed' "$stderr_file"
  [ -z "$(ls -A "$tmp_dir")" ]
}

@test "fails on manifest inconsistencies (imaged persistent partition, bad commit hash, malformed JSON)" {
  sed -i 's/"imaged": false/"imaged": true/' "$art_dir/manifest.json"
  rehash_artifact "$art_dir"
  local rc=0
  PATH="$mock_bin" "$verify_script" --artifact-dir "$art_dir" --tmp-dir "$tmp_dir" 2>"$stderr_file" || rc=$?
  [ "$rc" -ne 0 ]
  grep -q 'protected_persistent_partition.imaged=false' "$stderr_file"

  create_valid_artifact "$art_dir"
  sed -i 's/"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"/"not-a-commit"/' "$art_dir/manifest.json"
  rehash_artifact "$art_dir"
  rc=0
  PATH="$mock_bin" "$verify_script" --artifact-dir "$art_dir" --tmp-dir "$tmp_dir" 2>"$stderr_file" || rc=$?
  [ "$rc" -ne 0 ]
  grep -q 'Invalid hearthworks_commit hash' "$stderr_file"

  create_valid_artifact "$art_dir"
  printf '{broken json\n' >"$art_dir/manifest.json"
  rehash_artifact "$art_dir"
  rc=0
  PATH="$mock_bin" "$verify_script" --artifact-dir "$art_dir" --tmp-dir "$tmp_dir" 2>"$stderr_file" || rc=$?
  [ "$rc" -ne 0 ]
}

@test "refuses invalid CLI options and missing required verification command" {
  local rc=0
  PATH="$mock_bin" "$verify_script" 2>"$stderr_file" || rc=$?
  [ "$rc" -eq 2 ]

  rc=0
  PATH="$mock_bin" "$verify_script" --artifact-dir "$art_dir" --chkimg-mode invalid 2>"$stderr_file" || rc=$?
  [ "$rc" -eq 2 ]

  rm -f "$mock_bin/partclone.chkimg"
  rc=0
  PATH="$mock_bin" "$verify_script" --artifact-dir "$art_dir" --tmp-dir "$tmp_dir" 2>"$stderr_file" || rc=$?
  [ "$rc" -ne 0 ]
  grep -q 'Required command not found: partclone.chkimg' "$stderr_file"
}
