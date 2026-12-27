#!/usr/bin/env bash
set -euo pipefail

TOOL_NAME="hearthworks-imaging-verify"
TOOL_VERSION="0.1.0"

OPT_ARTIFACT_DIR=""
OPT_CHKIMG_MODE="stream"
OPT_TMP_DIR=""

TEMP_WORK_DIR=""

log_info() {
  printf '[imaging-verify] %s\n' "$*" >&2
}

log_warn() {
  printf '[imaging-verify] WARN: %s\n' "$*" >&2
}

log_error() {
  printf '[imaging-verify] ERROR: %s\n' "$*" >&2
}

usage() {
  cat <<'EOF'
Usage: verify.sh --artifact-dir DIR [OPTIONS]
       verify.sh DIR [OPTIONS]

Independently verify the integrity of an offline bare-metal recovery artifact
directory produced by baremetal/imaging/capture.sh.

Verification is strictly read-only on block devices and never writes to real
storage devices. Passing verification confirms artifact completeness,
checksums, compressed stream integrity, Partclone image integrity, and
manifest consistency; it does NOT prove a successful restoration or boot.

Options:
  --artifact-dir DIR          Recovery artifact directory to verify
  --chkimg-mode MODE          How to feed root.ext4.partclone.zst to
                              partclone.chkimg: 'stream' (default) or
                              'temp-file' (decompresses to a 0700 temp dir)
  --tmp-dir DIR               Parent directory for temporary files (used for
                              partclone.chkimg logs and temp-file mode)
  --version                   Print tool name and version
  -h, --help                  Show this help message

Examples:
  ./baremetal/imaging/verify.sh --artifact-dir /mnt/recovery/images/host01-stage0-20261225T083000Z
  ./baremetal/imaging/verify.sh --artifact-dir /mnt/recovery/images/host01-stage0-20261225T083000Z \
    --chkimg-mode temp-file --tmp-dir /mnt/recovery/tmp
EOF
}

cleanup() {
  if [[ -n "${TEMP_WORK_DIR:-}" && -d "$TEMP_WORK_DIR" ]]; then
    rm -rf -- "$TEMP_WORK_DIR"
  fi
}

on_signal() {
  local sig="$1"
  cleanup
  trap - "$sig" EXIT
  kill -s "$sig" "$$"
}

augment_system_path() {
  case ":${PATH:-}:" in
    *:/usr/bin:* | *:/bin:*)
      if [[ ":${PATH}:" != *":/usr/sbin:"* && -d /usr/sbin ]]; then
        PATH="${PATH}:/usr/sbin"
      fi
      if [[ ":${PATH}:" != *":/sbin:"* && -d /sbin ]]; then
        PATH="${PATH}:/sbin"
      fi
      export PATH
      ;;
  esac
}

parse_args() {
  while (($# > 0)); do
    case "$1" in
      -h | --help)
        usage
        exit 0
        ;;
      --version)
        printf '%s %s\n' "$TOOL_NAME" "$TOOL_VERSION"
        exit 0
        ;;
      --artifact-dir)
        if (($# < 2)) || [[ -z "$2" ]]; then
          log_error "--artifact-dir requires a directory path"
          exit 2
        fi
        if [[ -n "$OPT_ARTIFACT_DIR" ]]; then
          log_error "Artifact directory specified more than once"
          exit 2
        fi
        OPT_ARTIFACT_DIR="$2"
        shift 2
        ;;
      --chkimg-mode)
        if (($# < 2)) || [[ -z "$2" ]]; then
          log_error "--chkimg-mode requires 'stream' or 'temp-file'"
          exit 2
        fi
        OPT_CHKIMG_MODE="$2"
        shift 2
        ;;
      --tmp-dir)
        if (($# < 2)) || [[ -z "$2" ]]; then
          log_error "--tmp-dir requires a directory path"
          exit 2
        fi
        OPT_TMP_DIR="$2"
        shift 2
        ;;
      --)
        shift
        if (($# == 1)) && [[ -z "$OPT_ARTIFACT_DIR" ]]; then
          OPT_ARTIFACT_DIR="$1"
          shift
        elif (($# > 0)); then
          log_error "Unexpected positional argument: $1"
          exit 2
        fi
        ;;
      -*)
        log_error "Unknown option: $1 (see --help)"
        exit 2
        ;;
      *)
        if [[ -z "$OPT_ARTIFACT_DIR" ]]; then
          OPT_ARTIFACT_DIR="$1"
          shift
        else
          log_error "Unexpected positional argument: $1 (see --help)"
          exit 2
        fi
        ;;
    esac
  done

  if [[ -z "$OPT_ARTIFACT_DIR" ]]; then
    log_error "Missing required --artifact-dir DIR (see --help)"
    exit 2
  fi

  case "$OPT_CHKIMG_MODE" in
    stream | temp-file) ;;
    *)
      log_error "Invalid --chkimg-mode '${OPT_CHKIMG_MODE}'; expected 'stream' or 'temp-file'"
      exit 2
      ;;
  esac
}

check_required_commands() {
  local cmd
  for cmd in mktemp partclone.chkimg rm sha256sum stat wc zstd; do
    if ! command -v "$cmd" >/dev/null 2>&1; then
      log_error "Required command not found: $cmd"
      exit 1
    fi
  done
}

is_valid_git_commit() {
  local val="$1"
  [[ "$val" =~ ^([0-9a-fA-F]{40}|[0-9a-fA-F]{64})(-dirty)?$ ]]
}

require_regular_nonempty_file() {
  local dir="$1"
  local rel="$2"
  local full="${dir}/${rel}"
  if [[ -L "$full" ]]; then
    log_error "Refusing symlink where regular file is required: ${rel}"
    return 1
  fi
  if [[ ! -f "$full" || ! -r "$full" ]]; then
    log_error "Missing or unreadable required artifact file: ${rel}"
    return 1
  fi
  if [[ ! -s "$full" ]]; then
    log_error "Required artifact file is empty: ${rel}"
    return 1
  fi
}

validate_relative_path() {
  local rel="$1"
  if [[ -z "$rel" || "$rel" == /* || "$rel" == ".." || "$rel" == ../* || "$rel" == */.. || "$rel" == */../* ]]; then
    log_error "Unsafe relative artifact path in manifest: ${rel}"
    return 1
  fi
}

extract_json_string_field() {
  local file="$1"
  local key="$2"
  local line=""
  local re="^[[:space:]]*\"${key}\":[[:space:]]*\"([^\"]*)\",?[[:space:]]*$"
  while IFS= read -r line || [[ -n "$line" ]]; do
    if [[ "$line" =~ $re ]]; then
      printf '%s' "${BASH_REMATCH[1]}"
      return 0
    fi
  done <"$file"
  return 1
}

extract_json_string_or_null_field() {
  local file="$1"
  local key="$2"
  local line=""
  local re_str="^[[:space:]]*\"${key}\":[[:space:]]*\"([^\"]*)\",?[[:space:]]*$"
  local re_null="^[[:space:]]*\"${key}\":[[:space:]]*null,?[[:space:]]*$"
  while IFS= read -r line || [[ -n "$line" ]]; do
    if [[ "$line" =~ $re_str ]]; then
      printf '%s' "${BASH_REMATCH[1]}"
      return 0
    fi
    if [[ "$line" =~ $re_null ]]; then
      printf ''
      return 0
    fi
  done <"$file"
  return 1
}

extract_json_int_field() {
  local file="$1"
  local key="$2"
  local line=""
  local re="^[[:space:]]*\"${key}\":[[:space:]]*([0-9]+),?[[:space:]]*$"
  while IFS= read -r line || [[ -n "$line" ]]; do
    if [[ "$line" =~ $re ]]; then
      printf '%s' "${BASH_REMATCH[1]}"
      return 0
    fi
  done <"$file"
  return 1
}

extract_section_string_field() {
  local file="$1"
  local section="$2"
  local key="$3"
  local in_section=0
  local line=""
  local re_start="^[[:space:]]*\"${section}\":[[:space:]]*\\{[[:space:]]*$"
  local re_end="^[[:space:]]*\\},?[[:space:]]*$"
  local re_str="^[[:space:]]*\"${key}\":[[:space:]]*\"([^\"]*)\",?[[:space:]]*$"
  while IFS= read -r line || [[ -n "$line" ]]; do
    if ((in_section == 0)); then
      if [[ "$line" =~ $re_start ]]; then
        in_section=1
      fi
      continue
    fi
    if [[ "$line" =~ $re_end ]]; then
      break
    fi
    if [[ "$line" =~ $re_str ]]; then
      printf '%s' "${BASH_REMATCH[1]}"
      return 0
    fi
  done <"$file"
  return 1
}

extract_section_int_field() {
  local file="$1"
  local section="$2"
  local key="$3"
  local in_section=0
  local line=""
  local re_start="^[[:space:]]*\"${section}\":[[:space:]]*\\{[[:space:]]*$"
  local re_end="^[[:space:]]*\\},?[[:space:]]*$"
  local re_int="^[[:space:]]*\"${key}\":[[:space:]]*([0-9]+),?[[:space:]]*$"
  while IFS= read -r line || [[ -n "$line" ]]; do
    if ((in_section == 0)); then
      if [[ "$line" =~ $re_start ]]; then
        in_section=1
      fi
      continue
    fi
    if [[ "$line" =~ $re_end ]]; then
      break
    fi
    if [[ "$line" =~ $re_int ]]; then
      printf '%s' "${BASH_REMATCH[1]}"
      return 0
    fi
  done <"$file"
  return 1
}

extract_section_bool_field() {
  local file="$1"
  local section="$2"
  local key="$3"
  local in_section=0
  local line=""
  local re_start="^[[:space:]]*\"${section}\":[[:space:]]*\\{[[:space:]]*$"
  local re_end="^[[:space:]]*\\},?[[:space:]]*$"
  local re_bool="^[[:space:]]*\"${key}\":[[:space:]]*(true|false),?[[:space:]]*$"
  while IFS= read -r line || [[ -n "$line" ]]; do
    if ((in_section == 0)); then
      if [[ "$line" =~ $re_start ]]; then
        in_section=1
      fi
      continue
    fi
    if [[ "$line" =~ $re_end ]]; then
      break
    fi
    if [[ "$line" =~ $re_bool ]]; then
      printf '%s' "${BASH_REMATCH[1]}"
      return 0
    fi
  done <"$file"
  return 1
}

extract_metadata_files_array() {
  local file="$1"
  local in_arr=0
  local line=""
  local re_start='^[[:space:]]*"metadata_files":[[:space:]]*\[[[:space:]]*$'
  local re_end='^[[:space:]]*\],?[[:space:]]*$'
  local re_item='^[[:space:]]*"([^"]+)",?[[:space:]]*$'
  while IFS= read -r line || [[ -n "$line" ]]; do
    if ((in_arr == 0)); then
      if [[ "$line" =~ $re_start ]]; then
        in_arr=1
      fi
      continue
    fi
    if [[ "$line" =~ $re_end ]]; then
      return 0
    fi
    if [[ "$line" =~ $re_item ]]; then
      printf '%s\n' "${BASH_REMATCH[1]}"
    fi
  done <"$file"
  return 1
}

sha256sums_covers_file() {
  local sums_file="$1"
  local target_rel="$2"
  local line=""
  local re='^[0-9a-fA-F]{64}[[:space:]][[:space:]\*](.+)$'
  while IFS= read -r line || [[ -n "$line" ]]; do
    if [[ "$line" =~ $re ]]; then
      if [[ "${BASH_REMATCH[1]}" == "$target_rel" ]]; then
        return 0
      fi
    fi
  done <"$sums_file"
  return 1
}

validate_json_syntax() {
  local json_file="$1"
  if command -v jq >/dev/null 2>&1; then
    if ! jq -e . "$json_file" >/dev/null 2>&1; then
      log_error "Invalid JSON syntax in ${json_file} (jq check failed)"
      return 1
    fi
  elif command -v python3 >/dev/null 2>&1; then
    if ! python3 -m json.tool "$json_file" >/dev/null 2>&1; then
      log_error "Invalid JSON syntax in ${json_file} (python3 json check failed)"
      return 1
    fi
  else
    log_warn "Neither jq nor python3 found; skipping strict JSON parser check"
  fi
}

main() {
  augment_system_path
  parse_args "$@"
  check_required_commands

  local artifact_dir="${OPT_ARTIFACT_DIR%/}"
  if [[ ! -d "$artifact_dir" || ! -r "$artifact_dir" ]]; then
    log_error "Artifact directory does not exist or is not readable: $OPT_ARTIFACT_DIR"
    exit 1
  fi

  local tmp_parent="${OPT_TMP_DIR:-${TMPDIR:-/tmp}}"
  if [[ ! -d "$tmp_parent" || ! -w "$tmp_parent" ]]; then
    log_error "Temporary directory is not a writable directory: $tmp_parent"
    exit 1
  fi

  umask 077
  trap cleanup EXIT
  trap 'on_signal INT' INT
  trap 'on_signal TERM' TERM
  trap 'on_signal HUP' HUP

  if ! TEMP_WORK_DIR="$(mktemp -d "${tmp_parent%/}/hearthworks-verify.XXXXXX")"; then
    log_error "Failed to create temporary working directory under ${tmp_parent}"
    exit 1
  fi

  log_info "Starting read-only artifact verification for ${artifact_dir}"

  # 1. Presence of core artifact set.
  local -a required_files=(
    "manifest.json"
    "SHA256SUMS"
    "root.ext4.partclone.zst"
    "efi.raw.zst"
    "gpt-backup.bin"
    "metadata/lsblk-disk.json"
    "metadata/sfdisk-dump.txt"
    "metadata/sfdisk.json"
    "metadata/sgdisk-print.txt"
  )
  local rel
  for rel in "${required_files[@]}"; do
    require_regular_nonempty_file "$artifact_dir" "$rel" || exit 1
  done

  local manifest_file="${artifact_dir}/manifest.json"
  local sums_file="${artifact_dir}/SHA256SUMS"

  # 2. Manifest syntax and consistency validation.
  validate_json_syntax "$manifest_file" || exit 1

  local schema_version=""
  if ! schema_version="$(extract_json_int_field "$manifest_file" "schema_version")" || [[ "$schema_version" != "1" ]]; then
    log_error "Unsupported or missing manifest schema_version (expected 1)"
    exit 1
  fi

  local stage=""
  if ! stage="$(extract_json_string_field "$manifest_file" "stage")"; then
    log_error "Missing stage field in manifest.json"
    exit 1
  fi
  case "$stage" in
    stage0 | stage1) ;;
    *)
      log_error "Invalid stage '${stage}' in manifest.json (expected stage0 or stage1)"
      exit 1
      ;;
  esac

  local captured_at=""
  if ! captured_at="$(extract_json_string_field "$manifest_file" "captured_at_utc")"; then
    log_error "Missing captured_at_utc in manifest.json"
    exit 1
  fi
  if [[ ! "$captured_at" =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$ ]]; then
    log_error "Invalid captured_at_utc format in manifest.json: ${captured_at}"
    exit 1
  fi

  local hw_commit="" dep_commit=""
  if ! hw_commit="$(extract_json_string_or_null_field "$manifest_file" "hearthworks_commit")"; then
    log_error "Missing hearthworks_commit field in manifest.json"
    exit 1
  fi
  if [[ -n "$hw_commit" ]] && ! is_valid_git_commit "$hw_commit"; then
    log_error "Invalid hearthworks_commit hash in manifest.json: ${hw_commit}"
    exit 1
  fi

  if ! dep_commit="$(extract_json_string_or_null_field "$manifest_file" "deployment_commit")"; then
    log_error "Missing deployment_commit field in manifest.json"
    exit 1
  fi
  if [[ -n "$dep_commit" ]] && ! is_valid_git_commit "$dep_commit"; then
    log_error "Invalid deployment_commit hash in manifest.json: ${dep_commit}"
    exit 1
  fi

  local persistent_imaged=""
  if ! persistent_imaged="$(extract_section_bool_field "$manifest_file" "protected_persistent_partition" "imaged")" || [[ "$persistent_imaged" != "false" ]]; then
    log_error "Manifest must record protected_persistent_partition.imaged=false"
    exit 1
  fi

  local root_partuuid="" efi_partuuid="" pers_partuuid=""
  root_partuuid="$(extract_section_string_field "$manifest_file" "root_partition" "partuuid" || true)"
  efi_partuuid="$(extract_section_string_field "$manifest_file" "efi_partition" "partuuid" || true)"
  pers_partuuid="$(extract_section_string_field "$manifest_file" "protected_persistent_partition" "partuuid" || true)"
  if [[ -z "$root_partuuid" || -z "$efi_partuuid" || -z "$pers_partuuid" ]]; then
    log_error "Manifest is missing partition PARTUUID values for source partitions"
    exit 1
  fi
  if [[ "$root_partuuid" == "$efi_partuuid" || "$root_partuuid" == "$pers_partuuid" || "$efi_partuuid" == "$pers_partuuid" ]]; then
    log_error "Manifest source partitions do not have distinct PARTUUIDs"
    exit 1
  fi

  local root_img_rel="" efi_img_rel="" gpt_rel=""
  root_img_rel="$(extract_section_string_field "$manifest_file" "root_image" "path" || true)"
  efi_img_rel="$(extract_section_string_field "$manifest_file" "efi_image" "path" || true)"
  gpt_rel="$(extract_section_string_field "$manifest_file" "gpt_backup" "path" || true)"
  if [[ "$root_img_rel" != "root.ext4.partclone.zst" || "$efi_img_rel" != "efi.raw.zst" || "$gpt_rel" != "gpt-backup.bin" ]]; then
    log_error "Manifest core artifact paths do not match expected filenames"
    exit 1
  fi

  local manifest_root_size="" manifest_efi_size="" manifest_efi_uncompressed="" manifest_gpt_size=""
  manifest_root_size="$(extract_section_int_field "$manifest_file" "root_image" "compressed_size_bytes" || true)"
  manifest_efi_size="$(extract_section_int_field "$manifest_file" "efi_image" "compressed_size_bytes" || true)"
  manifest_efi_uncompressed="$(extract_section_int_field "$manifest_file" "efi_image" "expected_uncompressed_size_bytes" || true)"
  manifest_gpt_size="$(extract_section_int_field "$manifest_file" "gpt_backup" "size_bytes" || true)"

  local actual_root_size actual_efi_size actual_gpt_size
  actual_root_size="$(stat -c %s -- "${artifact_dir}/${root_img_rel}")"
  actual_efi_size="$(stat -c %s -- "${artifact_dir}/${efi_img_rel}")"
  actual_gpt_size="$(stat -c %s -- "${artifact_dir}/${gpt_rel}")"

  if [[ -z "$manifest_root_size" || "$manifest_root_size" != "$actual_root_size" ]]; then
    log_error "Root image size mismatch: manifest=${manifest_root_size:-missing}, actual=${actual_root_size}"
    exit 1
  fi
  if [[ -z "$manifest_efi_size" || "$manifest_efi_size" != "$actual_efi_size" ]]; then
    log_error "EFI image size mismatch: manifest=${manifest_efi_size:-missing}, actual=${actual_efi_size}"
    exit 1
  fi
  if [[ -z "$manifest_gpt_size" || "$manifest_gpt_size" != "$actual_gpt_size" ]]; then
    log_error "GPT backup size mismatch: manifest=${manifest_gpt_size:-missing}, actual=${actual_gpt_size}"
    exit 1
  fi

  # Collect all files declared by the manifest to ensure presence and SHA256SUMS coverage.
  local -a expected_hashed=(
    "manifest.json"
    "$root_img_rel"
    "$efi_img_rel"
    "$gpt_rel"
  )

  local meta_entry=""
  local meta_list_file="${TEMP_WORK_DIR}/metadata_files.list"
  if ! extract_metadata_files_array "$manifest_file" >"$meta_list_file"; then
    log_error "Manifest is missing metadata_files array"
    exit 1
  fi
  while IFS= read -r meta_entry || [[ -n "$meta_entry" ]]; do
    [[ -n "$meta_entry" ]] || continue
    validate_relative_path "$meta_entry" || exit 1
    require_regular_nonempty_file "$artifact_dir" "$meta_entry" || exit 1
    expected_hashed+=("$meta_entry")
  done <"$meta_list_file"

  local pkg_manifest_rel="" inv_meta_rel=""
  pkg_manifest_rel="$(extract_json_string_or_null_field "$manifest_file" "package_manifest" || true)"
  if [[ -n "$pkg_manifest_rel" ]]; then
    validate_relative_path "$pkg_manifest_rel" || exit 1
    require_regular_nonempty_file "$artifact_dir" "$pkg_manifest_rel" || exit 1
    expected_hashed+=("$pkg_manifest_rel")
  fi
  inv_meta_rel="$(extract_json_string_or_null_field "$manifest_file" "inventory_metadata" || true)"
  if [[ -n "$inv_meta_rel" ]]; then
    validate_relative_path "$inv_meta_rel" || exit 1
    require_regular_nonempty_file "$artifact_dir" "$inv_meta_rel" || exit 1
    expected_hashed+=("$inv_meta_rel")
  fi

  # Validate embedded JSON metadata files if jq or python3 is available.
  validate_json_syntax "${artifact_dir}/metadata/lsblk-disk.json" || exit 1
  validate_json_syntax "${artifact_dir}/metadata/sfdisk.json" || exit 1

  # 3. SHA-256 checksum coverage and verification.
  local hfile
  for hfile in "${expected_hashed[@]}"; do
    if ! sha256sums_covers_file "$sums_file" "$hfile"; then
      log_error "SHA256SUMS does not cover required artifact file: ${hfile}"
      exit 1
    fi
  done

  log_info "Verifying SHA256SUMS checksums"
  if ! (cd -- "$artifact_dir" && sha256sum -c --strict SHA256SUMS >/dev/null); then
    log_error "SHA256SUMS checksum verification failed"
    exit 1
  fi

  # 4. Zstandard stream integrity checks.
  log_info "Verifying Zstandard streams"
  if ! zstd -t -- "${artifact_dir}/${root_img_rel}" >/dev/null 2>&1; then
    log_error "Zstandard integrity check failed for ${root_img_rel}"
    exit 1
  fi
  if ! zstd -t -- "${artifact_dir}/${efi_img_rel}" >/dev/null 2>&1; then
    log_error "Zstandard integrity check failed for ${efi_img_rel}"
    exit 1
  fi

  if [[ -n "$manifest_efi_uncompressed" ]]; then
    local rc_efi_zstd=0
    local rc_efi_wc=0
    local -a efi_pipe_rc=()
    local efi_bytes_file="${TEMP_WORK_DIR}/efi.bytes"
    set +e
    zstd -dc -- "${artifact_dir}/${efi_img_rel}" | wc -c >"$efi_bytes_file"
    efi_pipe_rc=("${PIPESTATUS[@]}")
    set -e
    rc_efi_zstd="${efi_pipe_rc[0]}"
    rc_efi_wc="${efi_pipe_rc[1]}"
    if ((rc_efi_zstd != 0 || rc_efi_wc != 0)); then
      log_error "Failed decompressing ${efi_img_rel} to verify uncompressed size (zstd=${rc_efi_zstd}, wc=${rc_efi_wc})"
      exit 1
    fi
    local actual_efi_uncompressed=""
    IFS= read -r actual_efi_uncompressed <"$efi_bytes_file" || true
    actual_efi_uncompressed="${actual_efi_uncompressed//[[:space:]]/}"
    if [[ "$actual_efi_uncompressed" != "$manifest_efi_uncompressed" ]]; then
      log_error "EFI uncompressed size mismatch: manifest=${manifest_efi_uncompressed}, actual=${actual_efi_uncompressed}"
      exit 1
    fi
  fi

  # 5. Partclone image integrity verification (never writes to any block device).
  local chkimg_log="${TEMP_WORK_DIR}/partclone-chkimg.log"
  if [[ "$OPT_CHKIMG_MODE" == "stream" ]]; then
    log_info "Verifying Partclone root image via stream input (partclone.chkimg -s -)"
    local rc_zstd=0
    local rc_chkimg=0
    local -a chkimg_pipe_rc=()
    set +e
    zstd -dc -- "${artifact_dir}/${root_img_rel}" | partclone.chkimg -s - -L "$chkimg_log" >/dev/null
    chkimg_pipe_rc=("${PIPESTATUS[@]}")
    set -e
    rc_zstd="${chkimg_pipe_rc[0]}"
    rc_chkimg="${chkimg_pipe_rc[1]}"
    if ((rc_zstd != 0 || rc_chkimg != 0)); then
      log_error "Partclone image verification failed in stream mode (zstd=${rc_zstd}, partclone.chkimg=${rc_chkimg})"
      log_error "If this Partclone version does not support stream input (-s -), re-run with --chkimg-mode temp-file --tmp-dir DIR"
      exit 1
    fi
  else
    log_info "Verifying Partclone root image via temporary decompressed file"
    local decompressed_img="${TEMP_WORK_DIR}/root.ext4.partclone"
    if ! zstd -dc -- "${artifact_dir}/${root_img_rel}" >"$decompressed_img"; then
      log_error "Failed decompressing ${root_img_rel} to temporary file"
      exit 1
    fi
    if ! partclone.chkimg -s "$decompressed_img" -L "$chkimg_log" >/dev/null; then
      log_error "Partclone image verification failed for ${root_img_rel}"
      exit 1
    fi
    rm -f -- "$decompressed_img"
  fi

  log_info "Artifact integrity verification passed (${stage}, captured ${captured_at})."
  log_info "Note: this verifies archive completeness, checksums, compressed streams, Partclone structure, and manifest consistency; it does not prove a successful restoration or boot."
}

main "$@"
