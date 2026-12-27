#!/usr/bin/env bash
set -euo pipefail

TOOL_NAME="hearthworks-imaging-capture"
TOOL_VERSION="0.1.0"

EFI_PARTTYPE_GUID="c12a7328-f81f-11d2-ba4b-00a0c93ec93b"

OPT_DISK=""
OPT_ROOT_PART=""
OPT_EFI_PART=""
OPT_PERSISTENT_PART=""
OPT_OUTPUT_DIR=""
OPT_STAGE=""
OPT_ARTIFACT_NAME=""
OPT_HOST_LABEL=""
OPT_PACKAGE_MANIFEST=""
OPT_INVENTORY_METADATA=""
OPT_INSTALLER_ID=""
OPT_HEARTHWORKS_COMMIT=""
OPT_DEPLOYMENT_COMMIT=""
OPT_ZSTD_LEVEL="3"
OPT_CHKIMG_MODE="stream"
OPT_VERIFY_TMP_DIR=""
OPT_DRY_RUN=0

STAGE_DIR=""

declare -A DISK_INFO=()
declare -A ROOT_INFO=()
declare -A EFI_INFO=()
declare -A PERSISTENT_INFO=()

log_info() {
  printf '[imaging-capture] %s\n' "$*" >&2
}

log_warn() {
  printf '[imaging-capture] WARN: %s\n' "$*" >&2
}

log_error() {
  printf '[imaging-capture] ERROR: %s\n' "$*" >&2
}

usage() {
  cat <<'EOF'
Usage: capture.sh --disk PATH --root-part PATH --efi-part PATH \
                  --persistent-part PATH --output-dir DIR \
                  --stage stage0|stage1 [OPTIONS]

Capture a verified, compressed offline recovery artifact set from an unmounted
Linux installation (intended for execution from a SystemRescue live USB).

Captures:
  1. ext4 root partition via partclone.ext4 + zstd (allocated blocks only)
  2. FAT32 EFI System Partition via raw dd + zstd
  3. GPT partition table binary backup via sgdisk (disaster recovery only)
  4. Structured disk/partition metadata (lsblk, sfdisk, sgdisk, blkid)
  5. manifest.json with capture time, stage, tool versions, and provenance
  6. SHA256SUMS over all recovery artifacts and metadata

The protected persistent partition is validated and recorded in metadata only;
it is never mounted, modified, or imaged.

Required options:
  --disk PATH                 Source physical disk (/dev/disk/by-id/... or
                              /dev/disk/by-path/...)
  --root-part PATH            Source ext4 root partition (/dev/disk/by-*)
  --efi-part PATH             Source FAT32 EFI partition (/dev/disk/by-*)
  --persistent-part PATH      Protected persistent partition (/dev/disk/by-*);
                              validated as distinct and never imaged
  --output-dir DIR            Existing writable directory on independent storage
  --stage STAGE               Recovery stage: 'stage0' or 'stage1'

Optional options:
  --dry-run                   Run read-only preflight and print planned actions
                              without creating directories or writing images
  --artifact-name NAME        Explicit final artifact directory name
                              (alias: --name)
  --host-label LABEL          Short host label prefix for default artifact name
  --package-manifest PATH     Externally collected installed-package manifest
                              (copied read-only; target OS is never booted)
  --inventory-metadata PATH   Externally collected host metadata file
  --installer-id TEXT         Installer image identity or checksum note
  --hearthworks-commit HASH   Hearthworks Git commit hash (SHA-1 or SHA-256,
                              optional -dirty; auto-detected from Git if unset)
  --deployment-commit HASH    Private deployment (The Coven) Git commit hash
                              (SHA-1 or SHA-256, optional -dirty)
  --zstd-level N              Zstandard compression level 1-19 (default: 3)
  --chkimg-mode MODE          Post-capture verify.sh Partclone mode:
                              'stream' (default) or 'temp-file'
  --verify-tmp-dir DIR        Temporary directory passed to verify.sh
  --version                   Print tool name and version
  -h, --help                  Show this help message
EOF
}

cleanup() {
  if [[ -n "${STAGE_DIR:-}" && -d "$STAGE_DIR" ]]; then
    rm -rf -- "$STAGE_DIR"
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

json_escape() {
  local s="$1"
  s="${s//\\/\\\\}"
  s="${s//\"/\\\"}"
  s="${s//$'\b'/\\b}"
  s="${s//$'\f'/\\f}"
  s="${s//$'\n'/\\n}"
  s="${s//$'\r'/\\r}"
  s="${s//$'\t'/\\t}"
  printf '%s' "$s"
}

json_string_or_null() {
  local val="$1"
  if [[ -z "$val" ]]; then
    printf 'null'
  else
    printf '"%s"' "$(json_escape "$val")"
  fi
}

json_int_or_null() {
  local val="$1"
  if [[ "$val" =~ ^[0-9]+$ ]]; then
    printf '%s' "$val"
  else
    printf 'null'
  fi
}

trim_whitespace() {
  local s="$1"
  s="${s//$'\r'/}"
  s="${s//$'\n'/}"
  s="${s#"${s%%[![:space:]]*}"}"
  s="${s%"${s##*[![:space:]]}"}"
  printf '%s' "$s"
}

is_valid_git_commit() {
  local val="$1"
  [[ "$val" =~ ^([0-9a-fA-F]{40}|[0-9a-fA-F]{64})(-dirty)?$ ]]
}

validate_safe_name() {
  local label="$1"
  local val="$2"
  if [[ ! "$val" =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ ]]; then
    log_error "Invalid ${label} '${val}'; use letters, digits, '.', '_', '-' starting with alphanumeric"
    exit 2
  fi
}

validate_stable_device_path() {
  local label="$1"
  local path="$2"
  if [[ ! "$path" =~ ^/dev/disk/by-(id|partuuid|partlabel|uuid|path|diskseq)/[^/]+$ ]]; then
    log_error "${label} must use a stable /dev/disk/by-* identifier (got: ${path})"
    exit 2
  fi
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
      --disk)
        if (($# < 2)) || [[ -z "$2" ]]; then
          log_error "--disk requires a stable device path"
          exit 2
        fi
        OPT_DISK="$2"
        shift 2
        ;;
      --root-part)
        if (($# < 2)) || [[ -z "$2" ]]; then
          log_error "--root-part requires a stable partition path"
          exit 2
        fi
        OPT_ROOT_PART="$2"
        shift 2
        ;;
      --efi-part)
        if (($# < 2)) || [[ -z "$2" ]]; then
          log_error "--efi-part requires a stable partition path"
          exit 2
        fi
        OPT_EFI_PART="$2"
        shift 2
        ;;
      --persistent-part)
        if (($# < 2)) || [[ -z "$2" ]]; then
          log_error "--persistent-part requires a stable partition path"
          exit 2
        fi
        OPT_PERSISTENT_PART="$2"
        shift 2
        ;;
      --output-dir)
        if (($# < 2)) || [[ -z "$2" ]]; then
          log_error "--output-dir requires a directory path"
          exit 2
        fi
        OPT_OUTPUT_DIR="$2"
        shift 2
        ;;
      --stage)
        if (($# < 2)) || [[ -z "$2" ]]; then
          log_error "--stage requires 'stage0' or 'stage1'"
          exit 2
        fi
        OPT_STAGE="${2,,}"
        shift 2
        ;;
      --artifact-name | --name)
        if (($# < 2)) || [[ -z "$2" ]]; then
          log_error "$1 requires a non-empty name"
          exit 2
        fi
        OPT_ARTIFACT_NAME="$2"
        shift 2
        ;;
      --host-label)
        if (($# < 2)) || [[ -z "$2" ]]; then
          log_error "--host-label requires a non-empty label"
          exit 2
        fi
        OPT_HOST_LABEL="$2"
        shift 2
        ;;
      --package-manifest)
        if (($# < 2)) || [[ -z "$2" ]]; then
          log_error "--package-manifest requires a file path"
          exit 2
        fi
        OPT_PACKAGE_MANIFEST="$2"
        shift 2
        ;;
      --inventory-metadata)
        if (($# < 2)) || [[ -z "$2" ]]; then
          log_error "--inventory-metadata requires a file path"
          exit 2
        fi
        OPT_INVENTORY_METADATA="$2"
        shift 2
        ;;
      --installer-id)
        if (($# < 2)) || [[ -z "$2" ]]; then
          log_error "--installer-id requires a non-empty string"
          exit 2
        fi
        OPT_INSTALLER_ID="$2"
        shift 2
        ;;
      --hearthworks-commit)
        if (($# < 2)) || [[ -z "$2" ]]; then
          log_error "--hearthworks-commit requires a commit hash"
          exit 2
        fi
        OPT_HEARTHWORKS_COMMIT="$2"
        shift 2
        ;;
      --deployment-commit)
        if (($# < 2)) || [[ -z "$2" ]]; then
          log_error "--deployment-commit requires a commit hash"
          exit 2
        fi
        OPT_DEPLOYMENT_COMMIT="$2"
        shift 2
        ;;
      --zstd-level)
        if (($# < 2)) || [[ -z "$2" ]]; then
          log_error "--zstd-level requires an integer 1-19"
          exit 2
        fi
        OPT_ZSTD_LEVEL="$2"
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
      --verify-tmp-dir)
        if (($# < 2)) || [[ -z "$2" ]]; then
          log_error "--verify-tmp-dir requires a directory path"
          exit 2
        fi
        OPT_VERIFY_TMP_DIR="$2"
        shift 2
        ;;
      --dry-run)
        OPT_DRY_RUN=1
        shift
        ;;
      --)
        shift
        if (($# > 0)); then
          log_error "Unexpected positional argument: $1"
          exit 2
        fi
        ;;
      -*)
        log_error "Unknown option: $1 (see --help)"
        exit 2
        ;;
      *)
        log_error "Unexpected positional argument: $1 (see --help)"
        exit 2
        ;;
    esac
  done

  if [[ -z "$OPT_DISK" ]]; then
    log_error "Missing required --disk PATH"
    exit 2
  fi
  if [[ -z "$OPT_ROOT_PART" ]]; then
    log_error "Missing required --root-part PATH"
    exit 2
  fi
  if [[ -z "$OPT_EFI_PART" ]]; then
    log_error "Missing required --efi-part PATH"
    exit 2
  fi
  if [[ -z "$OPT_PERSISTENT_PART" ]]; then
    log_error "Missing required --persistent-part PATH"
    exit 2
  fi
  if [[ -z "$OPT_OUTPUT_DIR" ]]; then
    log_error "Missing required --output-dir DIR"
    exit 2
  fi
  if [[ -z "$OPT_STAGE" ]]; then
    log_error "Missing required --stage stage0|stage1"
    exit 2
  fi

  case "$OPT_STAGE" in
    stage0 | stage1) ;;
    *)
      log_error "Invalid --stage '${OPT_STAGE}'; expected 'stage0' or 'stage1'"
      exit 2
      ;;
  esac

  validate_stable_device_path "--disk" "$OPT_DISK"
  validate_stable_device_path "--root-part" "$OPT_ROOT_PART"
  validate_stable_device_path "--efi-part" "$OPT_EFI_PART"
  validate_stable_device_path "--persistent-part" "$OPT_PERSISTENT_PART"

  if [[ -n "$OPT_ARTIFACT_NAME" ]]; then
    validate_safe_name "--artifact-name" "$OPT_ARTIFACT_NAME"
  fi
  if [[ -n "$OPT_HOST_LABEL" ]]; then
    validate_safe_name "--host-label" "$OPT_HOST_LABEL"
  fi

  if [[ ! "$OPT_ZSTD_LEVEL" =~ ^[1-9][0-9]*$ ]] || ((OPT_ZSTD_LEVEL < 1 || OPT_ZSTD_LEVEL > 19)); then
    log_error "Invalid --zstd-level '${OPT_ZSTD_LEVEL}'; expected integer 1-19"
    exit 2
  fi

  case "$OPT_CHKIMG_MODE" in
    stream | temp-file) ;;
    *)
      log_error "Invalid --chkimg-mode '${OPT_CHKIMG_MODE}'; expected 'stream' or 'temp-file'"
      exit 2
      ;;
  esac

  if [[ -n "$OPT_HEARTHWORKS_COMMIT" ]] && ! is_valid_git_commit "$OPT_HEARTHWORKS_COMMIT"; then
    log_error "Invalid --hearthworks-commit '${OPT_HEARTHWORKS_COMMIT}'; expected 40-char SHA-1 or 64-char SHA-256 hex (optional -dirty)"
    exit 2
  fi
  if [[ -n "$OPT_DEPLOYMENT_COMMIT" ]] && ! is_valid_git_commit "$OPT_DEPLOYMENT_COMMIT"; then
    log_error "Invalid --deployment-commit '${OPT_DEPLOYMENT_COMMIT}'; expected 40-char SHA-1 or 64-char SHA-256 hex (optional -dirty)"
    exit 2
  fi

  if [[ -n "$OPT_PACKAGE_MANIFEST" ]]; then
    if [[ ! -f "$OPT_PACKAGE_MANIFEST" || ! -r "$OPT_PACKAGE_MANIFEST" || ! -s "$OPT_PACKAGE_MANIFEST" ]]; then
      log_error "Package manifest must be an existing readable non-empty file: $OPT_PACKAGE_MANIFEST"
      exit 2
    fi
  fi
  if [[ -n "$OPT_INVENTORY_METADATA" ]]; then
    if [[ ! -f "$OPT_INVENTORY_METADATA" || ! -r "$OPT_INVENTORY_METADATA" || ! -s "$OPT_INVENTORY_METADATA" ]]; then
      log_error "Inventory metadata must be an existing readable non-empty file: $OPT_INVENTORY_METADATA"
      exit 2
    fi
  fi
}

check_required_commands() {
  local -a cmds=(
    chmod cp date dd dirname findmnt lsblk mkdir mktemp mv
    partclone.chkimg partclone.ext4 readlink rm
    sfdisk sgdisk sha256sum stat wc zstd
  )
  local cmd
  for cmd in "${cmds[@]}"; do
    if ! command -v "$cmd" >/dev/null 2>&1; then
      log_error "Required command not found: $cmd"
      exit 1
    fi
  done
}

resolve_verify_script() {
  local script_dir
  script_dir="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
  local verify_script="${script_dir}/verify.sh"
  if [[ ! -f "$verify_script" || ! -r "$verify_script" ]]; then
    log_error "Verification helper not found or unreadable: $verify_script"
    exit 1
  fi
  printf '%s' "$verify_script"
}

detect_git_commit() {
  local script_dir="$1"
  if ! command -v git >/dev/null 2>&1; then
    return 0
  fi
  if ! git -C "$script_dir" rev-parse --is-inside-work-tree >/dev/null 2>&1; then
    return 0
  fi
  local rev
  rev="$(git -C "$script_dir" rev-parse HEAD 2>/dev/null || true)"
  if [[ -z "$rev" ]]; then
    return 0
  fi
  local dirty_status
  dirty_status="$(git -C "$script_dir" status --porcelain --untracked-files=no 2>/dev/null || true)"
  if [[ -n "$dirty_status" ]]; then
    rev="${rev}-dirty"
  fi
  printf '%s' "$rev"
}

capture_tool_version() {
  local cmd="$1"
  shift
  local raw=""
  if command -v "$cmd" >/dev/null 2>&1; then
    raw="$("$cmd" "$@" 2>&1 || true)"
    local first_line=""
    IFS= read -r first_line <<<"$raw" || true
    trim_whitespace "$first_line"
  fi
}

resolve_block_device() {
  local label="$1"
  local stable_path="$2"
  local resolved=""
  if ! resolved="$(readlink -e -- "$stable_path" 2>/dev/null)" || [[ -z "$resolved" ]]; then
    log_error "${label} could not be resolved (path does not exist): ${stable_path}"
    exit 1
  fi
  local ftype=""
  ftype="$(stat -c %F -- "$resolved" 2>/dev/null || true)"
  if [[ "$ftype" != "block special file" ]]; then
    log_error "${label} does not resolve to a block device (resolved=${resolved}, type=${ftype:-unknown})"
    exit 1
  fi
  printf '%s' "$resolved"
}

parse_lsblk_pairs_into() {
  local target_array="$1"
  local dev_path="$2"
  local raw=""
  if ! raw="$(lsblk --bytes --paths --nodeps --pairs --output PATH,KNAME,PKNAME,TYPE,SIZE,MODEL,SERIAL,WWN,PTTYPE,PTUUID,PARTTYPE,PARTUUID,PARTLABEL,START,LOG-SEC,PHY-SEC,FSTYPE,UUID,LABEL,RO -- "$dev_path" 2>/dev/null)"; then
    log_error "lsblk failed inspecting device: ${dev_path}"
    exit 1
  fi

  local line_count=0
  local first_line=""
  local line=""
  while IFS= read -r line; do
    [[ -n "$line" ]] || continue
    ((line_count += 1))
    if ((line_count == 1)); then
      first_line="$line"
    fi
  done <<<"$raw"

  if ((line_count != 1)); then
    log_error "Ambiguous or empty lsblk response for ${dev_path} (expected 1 line, got ${line_count})"
    exit 1
  fi

  local -n out_map="$target_array"
  local rem="$first_line"
  local re='^([A-Z0-9_-]+)="([^"]*)"[[:space:]]*(.*)$'
  while [[ -n "$rem" ]]; do
    if [[ "$rem" =~ $re ]]; then
      out_map["${BASH_REMATCH[1]}"]="${BASH_REMATCH[2]}"
      rem="${BASH_REMATCH[3]}"
    else
      log_error "Failed parsing lsblk --pairs output for ${dev_path}: ${rem}"
      exit 1
    fi
  done
}

check_not_mounted_or_in_use() {
  local disk_dev="$1"
  local root_dev="$2"
  local efi_dev="$3"
  local persistent_dev="$4"

  local dev mnt_out
  for dev in "$disk_dev" "$root_dev" "$efi_dev" "$persistent_dev"; do
    mnt_out="$(findmnt --noheadings --source "$dev" 2>/dev/null || true)"
    if [[ -n "$mnt_out" ]]; then
      log_error "Refusing capture: source device is currently mounted (${dev}): ${mnt_out}"
      exit 1
    fi
  done

  local disk_mounts=""
  if ! disk_mounts="$(lsblk --paths --noheadings --raw --output PATH,MOUNTPOINTS -- "$disk_dev" 2>/dev/null)"; then
    log_error "Failed checking mount status for source disk: ${disk_dev}"
    exit 1
  fi
  local dev_col mnt_col
  while IFS=' ' read -r dev_col mnt_col; do
    [[ -n "$dev_col" ]] || continue
    if [[ -n "$mnt_col" ]]; then
      log_error "Refusing capture: source disk or child partition is mounted/in-use (${dev_col} -> ${mnt_col})"
      exit 1
    fi
  done <<<"$disk_mounts"

  # Refuse if any source partition has active holders (LVM/dm-crypt/RAID).
  local part holders count
  for part in "$root_dev" "$efi_dev" "$persistent_dev"; do
    holders="$(lsblk --paths --noheadings --raw --output TYPE,PATH -- "$part" 2>/dev/null || true)"
    count=0
    local hline=""
    while IFS= read -r hline; do
      [[ -n "$hline" ]] || continue
      ((count += 1))
    done <<<"$holders"
    if ((count > 1)); then
      log_error "Refusing capture: source partition has active holder/device-mapper layers (${part})"
      exit 1
    fi
  done

  # Refuse if any source device is active swap.
  if command -v swapon >/dev/null 2>&1; then
    local swap_devs=""
    swap_devs="$(swapon --show=NAME --noheadings 2>/dev/null || true)"
    local swap_entry=""
    while IFS= read -r swap_entry; do
      [[ -n "$swap_entry" ]] || continue
      local swap_resolved=""
      swap_resolved="$(readlink -e -- "$swap_entry" 2>/dev/null || printf '%s' "$swap_entry")"
      if [[ "$swap_resolved" == "$root_dev" || "$swap_resolved" == "$efi_dev" || "$swap_resolved" == "$persistent_dev" || "$swap_resolved" == "$disk_dev" ]]; then
        log_error "Refusing capture: source device is active swap (${swap_entry})"
        exit 1
      fi
    done <<<"$swap_devs"
  fi
}

check_destination_storage() {
  local output_dir="$1"
  local disk_dev="$2"
  local root_dev="$3"
  local efi_dev="$4"
  local persistent_dev="$5"

  if [[ ! -d "$output_dir" || ! -w "$output_dir" ]]; then
    log_error "Output directory must already exist and be writable: ${output_dir}"
    exit 1
  fi

  local mnt_line=""
  if ! mnt_line="$(findmnt --noheadings --raw --target "$output_dir" --output SOURCE,FSTYPE,TARGET 2>/dev/null)" || [[ -z "$mnt_line" ]]; then
    log_error "Failed determining backing mount for --output-dir: ${output_dir}"
    exit 1
  fi

  local dest_source dest_fstype dest_target
  IFS=' ' read -r dest_source dest_fstype dest_target <<<"$mnt_line"
  log_info "Destination mount: target=${dest_target:-unknown}, source=${dest_source:-unknown}, fstype=${dest_fstype:-unknown}"

  local dest_dev="${dest_source%%\[*}"
  if [[ "$dest_dev" == /dev/* ]]; then
    local dest_resolved=""
    dest_resolved="$(readlink -e -- "$dest_dev" 2>/dev/null || printf '%s' "$dest_dev")"
    local ancestry=""
    if ! ancestry="$(lsblk --inverse --noheadings --raw --paths --output PATH -- "$dest_resolved" 2>/dev/null)"; then
      log_error "Failed inspecting backing block devices for destination ${dest_resolved}"
      exit 1
    fi
    local ancestor=""
    while IFS= read -r ancestor; do
      [[ -n "$ancestor" ]] || continue
      if [[ "$ancestor" == "$disk_dev" || "$ancestor" == "$root_dev" || "$ancestor" == "$efi_dev" || "$ancestor" == "$persistent_dev" ]]; then
        log_error "Refusing capture: --output-dir (${output_dir}) is backed by source disk (${ancestor})"
        exit 1
      fi
    done <<<"$ancestry"
  fi
}

cross_check_blkid_fstype() {
  local label="$1"
  local dev="$2"
  local expected="$3"
  if ! command -v blkid >/dev/null 2>&1; then
    return 0
  fi
  local blkid_type=""
  blkid_type="$(blkid -o value -s TYPE -- "$dev" 2>/dev/null || true)"
  blkid_type="$(trim_whitespace "$blkid_type")"
  if [[ -n "$blkid_type" && "$blkid_type" != "$expected" ]]; then
    log_error "${label} filesystem mismatch between lsblk (${expected}) and blkid (${blkid_type}) on ${dev}"
    exit 1
  fi
}

detect_recovery_os_pretty_name() {
  local os_file="/etc/os-release"
  if [[ ! -r "$os_file" ]]; then
    return 0
  fi
  local line=""
  while IFS= read -r line || [[ -n "$line" ]]; do
    if [[ "$line" == PRETTY_NAME=* ]]; then
      local val="${line#PRETTY_NAME=}"
      val="${val#\"}"
      val="${val%\"}"
      printf '%s' "$val"
      return 0
    fi
  done <"$os_file"
}

write_manifest() {
  local manifest_path="$1"
  local captured_at_utc="$2"
  local artifact_name="$3"
  local hw_commit="$4"
  local root_compressed_size="$5"
  local efi_compressed_size="$6"
  local gpt_backup_size="$7"
  local pkg_manifest_rel="$8"
  local inv_meta_rel="$9"
  shift 9
  local -a metadata_files=("$@")

  local v_partclone v_chkimg v_zstd v_sgdisk v_sfdisk v_lsblk v_sha256
  v_partclone="$(capture_tool_version partclone.ext4 --version)"
  v_chkimg="$(capture_tool_version partclone.chkimg --version)"
  v_zstd="$(capture_tool_version zstd --version)"
  v_sgdisk="$(capture_tool_version sgdisk --version)"
  v_sfdisk="$(capture_tool_version sfdisk --version)"
  v_lsblk="$(capture_tool_version lsblk --version)"
  v_sha256="$(capture_tool_version sha256sum --version)"

  local rec_os rec_kernel=""
  rec_os="$(detect_recovery_os_pretty_name)"
  if command -v uname >/dev/null 2>&1; then
    rec_kernel="$(uname -r 2>/dev/null || true)"
  fi

  {
    printf '{\n'
    printf '  "schema_version": 1,\n'
    printf '  "captured_at_utc": %s,\n' "$(json_string_or_null "$captured_at_utc")"
    printf '  "stage": %s,\n' "$(json_string_or_null "$OPT_STAGE")"
    printf '  "artifact_name": %s,\n' "$(json_string_or_null "$artifact_name")"
    printf '  "host_label": %s,\n' "$(json_string_or_null "$OPT_HOST_LABEL")"
    printf '  "collector": {\n'
    printf '    "name": %s,\n' "$(json_string_or_null "$TOOL_NAME")"
    printf '    "version": %s\n' "$(json_string_or_null "$TOOL_VERSION")"
    printf '  },\n'
    printf '  "provenance": {\n'
    printf '    "hearthworks_commit": %s,\n' "$(json_string_or_null "$hw_commit")"
    printf '    "deployment_commit": %s,\n' "$(json_string_or_null "$OPT_DEPLOYMENT_COMMIT")"
    printf '    "installer_id": %s,\n' "$(json_string_or_null "$OPT_INSTALLER_ID")"
    printf '    "recovery_environment": {\n'
    printf '      "os_pretty_name": %s,\n' "$(json_string_or_null "$rec_os")"
    printf '      "kernel_release": %s\n' "$(json_string_or_null "$rec_kernel")"
    printf '    }\n'
    printf '  },\n'
    printf '  "tools": {\n'
    printf '    "partclone_ext4": %s,\n' "$(json_string_or_null "$v_partclone")"
    printf '    "partclone_chkimg": %s,\n' "$(json_string_or_null "$v_chkimg")"
    printf '    "zstd": %s,\n' "$(json_string_or_null "$v_zstd")"
    printf '    "sgdisk": %s,\n' "$(json_string_or_null "$v_sgdisk")"
    printf '    "sfdisk": %s,\n' "$(json_string_or_null "$v_sfdisk")"
    printf '    "lsblk": %s,\n' "$(json_string_or_null "$v_lsblk")"
    printf '    "sha256sum": %s\n' "$(json_string_or_null "$v_sha256")"
    printf '  },\n'
    printf '  "source": {\n'
    printf '    "disk": {\n'
    printf '      "stable_path": %s,\n' "$(json_string_or_null "$OPT_DISK")"
    printf '      "resolved_path": %s,\n' "$(json_string_or_null "${DISK_INFO[PATH]:-}")"
    printf '      "kname": %s,\n' "$(json_string_or_null "${DISK_INFO[KNAME]:-}")"
    printf '      "size_bytes": %s,\n' "$(json_int_or_null "${DISK_INFO[SIZE]:-}")"
    printf '      "logical_sector_size": %s,\n' "$(json_int_or_null "${DISK_INFO[LOG-SEC]:-}")"
    printf '      "physical_sector_size": %s,\n' "$(json_int_or_null "${DISK_INFO[PHY-SEC]:-}")"
    printf '      "model": %s,\n' "$(json_string_or_null "${DISK_INFO[MODEL]:-}")"
    printf '      "serial": %s,\n' "$(json_string_or_null "${DISK_INFO[SERIAL]:-}")"
    printf '      "wwn": %s,\n' "$(json_string_or_null "${DISK_INFO[WWN]:-}")"
    printf '      "pttype": %s,\n' "$(json_string_or_null "${DISK_INFO[PTTYPE]:-}")"
    printf '      "ptuuid": %s\n' "$(json_string_or_null "${DISK_INFO[PTUUID]:-}")"
    printf '    },\n'
    printf '    "root_partition": {\n'
    printf '      "stable_path": %s,\n' "$(json_string_or_null "$OPT_ROOT_PART")"
    printf '      "resolved_path": %s,\n' "$(json_string_or_null "${ROOT_INFO[PATH]:-}")"
    printf '      "kname": %s,\n' "$(json_string_or_null "${ROOT_INFO[KNAME]:-}")"
    printf '      "size_bytes": %s,\n' "$(json_int_or_null "${ROOT_INFO[SIZE]:-}")"
    printf '      "start_sector": %s,\n' "$(json_int_or_null "${ROOT_INFO[START]:-}")"
    printf '      "fstype": %s,\n' "$(json_string_or_null "${ROOT_INFO[FSTYPE]:-}")"
    printf '      "uuid": %s,\n' "$(json_string_or_null "${ROOT_INFO[UUID]:-}")"
    printf '      "label": %s,\n' "$(json_string_or_null "${ROOT_INFO[LABEL]:-}")"
    printf '      "partuuid": %s,\n' "$(json_string_or_null "${ROOT_INFO[PARTUUID]:-}")"
    printf '      "partlabel": %s,\n' "$(json_string_or_null "${ROOT_INFO[PARTLABEL]:-}")"
    printf '      "parttype": %s\n' "$(json_string_or_null "${ROOT_INFO[PARTTYPE]:-}")"
    printf '    },\n'
    printf '    "efi_partition": {\n'
    printf '      "stable_path": %s,\n' "$(json_string_or_null "$OPT_EFI_PART")"
    printf '      "resolved_path": %s,\n' "$(json_string_or_null "${EFI_INFO[PATH]:-}")"
    printf '      "kname": %s,\n' "$(json_string_or_null "${EFI_INFO[KNAME]:-}")"
    printf '      "size_bytes": %s,\n' "$(json_int_or_null "${EFI_INFO[SIZE]:-}")"
    printf '      "start_sector": %s,\n' "$(json_int_or_null "${EFI_INFO[START]:-}")"
    printf '      "fstype": %s,\n' "$(json_string_or_null "${EFI_INFO[FSTYPE]:-}")"
    printf '      "uuid": %s,\n' "$(json_string_or_null "${EFI_INFO[UUID]:-}")"
    printf '      "label": %s,\n' "$(json_string_or_null "${EFI_INFO[LABEL]:-}")"
    printf '      "partuuid": %s,\n' "$(json_string_or_null "${EFI_INFO[PARTUUID]:-}")"
    printf '      "partlabel": %s,\n' "$(json_string_or_null "${EFI_INFO[PARTLABEL]:-}")"
    printf '      "parttype": %s\n' "$(json_string_or_null "${EFI_INFO[PARTTYPE]:-}")"
    printf '    },\n'
    printf '    "protected_persistent_partition": {\n'
    printf '      "stable_path": %s,\n' "$(json_string_or_null "$OPT_PERSISTENT_PART")"
    printf '      "resolved_path": %s,\n' "$(json_string_or_null "${PERSISTENT_INFO[PATH]:-}")"
    printf '      "kname": %s,\n' "$(json_string_or_null "${PERSISTENT_INFO[KNAME]:-}")"
    printf '      "size_bytes": %s,\n' "$(json_int_or_null "${PERSISTENT_INFO[SIZE]:-}")"
    printf '      "start_sector": %s,\n' "$(json_int_or_null "${PERSISTENT_INFO[START]:-}")"
    printf '      "fstype": %s,\n' "$(json_string_or_null "${PERSISTENT_INFO[FSTYPE]:-}")"
    printf '      "uuid": %s,\n' "$(json_string_or_null "${PERSISTENT_INFO[UUID]:-}")"
    printf '      "label": %s,\n' "$(json_string_or_null "${PERSISTENT_INFO[LABEL]:-}")"
    printf '      "partuuid": %s,\n' "$(json_string_or_null "${PERSISTENT_INFO[PARTUUID]:-}")"
    printf '      "partlabel": %s,\n' "$(json_string_or_null "${PERSISTENT_INFO[PARTLABEL]:-}")"
    printf '      "parttype": %s,\n' "$(json_string_or_null "${PERSISTENT_INFO[PARTTYPE]:-}")"
    printf '      "imaged": false\n'
    printf '    }\n'
    printf '  },\n'
    printf '  "artifacts": {\n'
    printf '    "root_image": {\n'
    printf '      "path": "root.ext4.partclone.zst",\n'
    printf '      "format": "partclone.ext4+zstd",\n'
    printf '      "zstd_level": %s,\n' "$(json_int_or_null "$OPT_ZSTD_LEVEL")"
    printf '      "compressed_size_bytes": %s\n' "$(json_int_or_null "$root_compressed_size")"
    printf '    },\n'
    printf '    "efi_image": {\n'
    printf '      "path": "efi.raw.zst",\n'
    printf '      "format": "raw+zstd",\n'
    printf '      "zstd_level": %s,\n' "$(json_int_or_null "$OPT_ZSTD_LEVEL")"
    printf '      "compressed_size_bytes": %s,\n' "$(json_int_or_null "$efi_compressed_size")"
    printf '      "expected_uncompressed_size_bytes": %s\n' "$(json_int_or_null "${EFI_INFO[SIZE]:-}")"
    printf '    },\n'
    printf '    "gpt_backup": {\n'
    printf '      "path": "gpt-backup.bin",\n'
    printf '      "size_bytes": %s,\n' "$(json_int_or_null "$gpt_backup_size")"
    printf '      "disaster_recovery_only": true\n'
    printf '    },\n'
    printf '    "metadata_files": [\n'
    local i
    local total_meta="${#metadata_files[@]}"
    for ((i = 0; i < total_meta; i++)); do
      local comma=","
      if ((i + 1 == total_meta)); then
        comma=""
      fi
      printf '      %s%s\n' "$(json_string_or_null "${metadata_files[i]}")" "$comma"
    done
    printf '    ],\n'
    printf '    "external_files": {\n'
    printf '      "package_manifest": %s,\n' "$(json_string_or_null "$pkg_manifest_rel")"
    printf '      "inventory_metadata": %s\n' "$(json_string_or_null "$inv_meta_rel")"
    printf '    }\n'
    printf '  },\n'
    printf '  "checksums_file": "SHA256SUMS"\n'
    printf '}\n'
  } >"$manifest_path"
}

main() {
  augment_system_path
  parse_args "$@"
  check_required_commands

  local verify_script script_dir
  verify_script="$(resolve_verify_script)"
  script_dir="$(dirname -- "$verify_script")"

  local hw_commit="$OPT_HEARTHWORKS_COMMIT"
  if [[ -z "$hw_commit" ]]; then
    hw_commit="$(detect_git_commit "$script_dir")"
    if [[ -n "$hw_commit" ]] && ! is_valid_git_commit "$hw_commit"; then
      log_warn "Ignoring unexpected Git revision string: ${hw_commit}"
      hw_commit=""
    fi
  fi

  local date_raw=""
  if ! date_raw="$(date -u '+%Y-%m-%dT%H:%M:%SZ %Y%m%dT%H%M%SZ')" || [[ -z "$date_raw" ]]; then
    log_error "Failed determining UTC timestamp via date"
    exit 1
  fi
  local captured_at_utc="${date_raw%% *}"
  local timestamp_compact="${date_raw#* }"

  local artifact_name="$OPT_ARTIFACT_NAME"
  if [[ -z "$artifact_name" ]]; then
    if [[ -n "$OPT_HOST_LABEL" ]]; then
      artifact_name="${OPT_HOST_LABEL}-${OPT_STAGE}-${timestamp_compact}"
    else
      artifact_name="${OPT_STAGE}-${timestamp_compact}"
    fi
  fi

  # --- Read-only preflight ---
  log_info "Running read-only preflight checks (stage=${OPT_STAGE}, dry_run=${OPT_DRY_RUN})"

  local disk_dev root_dev efi_dev persistent_dev
  disk_dev="$(resolve_block_device "--disk" "$OPT_DISK")"
  root_dev="$(resolve_block_device "--root-part" "$OPT_ROOT_PART")"
  efi_dev="$(resolve_block_device "--efi-part" "$OPT_EFI_PART")"
  persistent_dev="$(resolve_block_device "--persistent-part" "$OPT_PERSISTENT_PART")"

  if [[ "$disk_dev" == "$root_dev" || "$disk_dev" == "$efi_dev" || "$disk_dev" == "$persistent_dev" ]]; then
    log_error "Refusing capture: partition argument resolves to the whole physical disk (${disk_dev})"
    exit 1
  fi
  if [[ "$root_dev" == "$efi_dev" || "$root_dev" == "$persistent_dev" || "$efi_dev" == "$persistent_dev" ]]; then
    log_error "Refusing capture: --root-part, --efi-part, and --persistent-part must resolve to distinct partitions"
    exit 1
  fi

  parse_lsblk_pairs_into DISK_INFO "$disk_dev"
  parse_lsblk_pairs_into ROOT_INFO "$root_dev"
  parse_lsblk_pairs_into EFI_INFO "$efi_dev"
  parse_lsblk_pairs_into PERSISTENT_INFO "$persistent_dev"

  if [[ "${DISK_INFO[TYPE]:-}" != "disk" ]]; then
    log_error "Refusing capture: --disk (${disk_dev}) has TYPE='${DISK_INFO[TYPE]:-unknown}', expected 'disk'"
    exit 1
  fi
  if [[ "${DISK_INFO[PTTYPE]:-}" != "gpt" ]]; then
    log_error "Refusing capture: --disk (${disk_dev}) has partition table type '${DISK_INFO[PTTYPE]:-unknown}', expected 'gpt'"
    exit 1
  fi
  if [[ ! "${DISK_INFO[SIZE]:-}" =~ ^[1-9][0-9]*$ ]]; then
    log_error "Refusing capture: --disk (${disk_dev}) reported invalid size '${DISK_INFO[SIZE]:-}'"
    exit 1
  fi

  local disk_kname="${DISK_INFO[KNAME]:-}"
  if [[ -z "$disk_kname" ]]; then
    log_error "Refusing capture: could not determine kernel name for --disk (${disk_dev})"
    exit 1
  fi

  # Validate root partition.
  if [[ "${ROOT_INFO[TYPE]:-}" != "part" ]]; then
    log_error "Refusing capture: --root-part (${root_dev}) has TYPE='${ROOT_INFO[TYPE]:-unknown}', expected 'part'"
    exit 1
  fi
  if [[ "${ROOT_INFO[PKNAME]:-}" != "$disk_kname" ]]; then
    log_error "Refusing capture: --root-part (${root_dev}, parent=${ROOT_INFO[PKNAME]:-unknown}) does not belong to --disk (${disk_kname})"
    exit 1
  fi
  if [[ "${ROOT_INFO[FSTYPE]:-}" != "ext4" ]]; then
    log_error "Refusing capture: --root-part (${root_dev}) has FSTYPE='${ROOT_INFO[FSTYPE]:-unknown}', expected 'ext4'"
    exit 1
  fi
  if [[ ! "${ROOT_INFO[SIZE]:-}" =~ ^[1-9][0-9]*$ || -z "${ROOT_INFO[PARTUUID]:-}" ]]; then
    log_error "Refusing capture: --root-part (${root_dev}) is missing valid size or PARTUUID"
    exit 1
  fi
  cross_check_blkid_fstype "--root-part" "$root_dev" "ext4"

  # Validate EFI partition.
  if [[ "${EFI_INFO[TYPE]:-}" != "part" ]]; then
    log_error "Refusing capture: --efi-part (${efi_dev}) has TYPE='${EFI_INFO[TYPE]:-unknown}', expected 'part'"
    exit 1
  fi
  if [[ "${EFI_INFO[PKNAME]:-}" != "$disk_kname" ]]; then
    log_error "Refusing capture: --efi-part (${efi_dev}, parent=${EFI_INFO[PKNAME]:-unknown}) does not belong to --disk (${disk_kname})"
    exit 1
  fi
  if [[ "${EFI_INFO[FSTYPE]:-}" != "vfat" ]]; then
    log_error "Refusing capture: --efi-part (${efi_dev}) has FSTYPE='${EFI_INFO[FSTYPE]:-unknown}', expected 'vfat'"
    exit 1
  fi
  if [[ -n "${EFI_INFO[PARTTYPE]:-}" && "${EFI_INFO[PARTTYPE],,}" != "$EFI_PARTTYPE_GUID" ]]; then
    log_error "Refusing capture: --efi-part (${efi_dev}) has PARTTYPE='${EFI_INFO[PARTTYPE]}', expected EFI System Partition GUID ${EFI_PARTTYPE_GUID}"
    exit 1
  fi
  if [[ ! "${EFI_INFO[SIZE]:-}" =~ ^[1-9][0-9]*$ || -z "${EFI_INFO[PARTUUID]:-}" ]]; then
    log_error "Refusing capture: --efi-part (${efi_dev}) is missing valid size or PARTUUID"
    exit 1
  fi
  cross_check_blkid_fstype "--efi-part" "$efi_dev" "vfat"

  # Validate protected persistent partition (never imaged).
  if [[ "${PERSISTENT_INFO[TYPE]:-}" != "part" ]]; then
    log_error "Refusing capture: --persistent-part (${persistent_dev}) has TYPE='${PERSISTENT_INFO[TYPE]:-unknown}', expected 'part'"
    exit 1
  fi
  if [[ "${PERSISTENT_INFO[PKNAME]:-}" != "$disk_kname" ]]; then
    log_error "Refusing capture: --persistent-part (${persistent_dev}, parent=${PERSISTENT_INFO[PKNAME]:-unknown}) does not belong to --disk (${disk_kname})"
    exit 1
  fi
  if [[ ! "${PERSISTENT_INFO[SIZE]:-}" =~ ^[1-9][0-9]*$ || -z "${PERSISTENT_INFO[PARTUUID]:-}" ]]; then
    log_error "Refusing capture: --persistent-part (${persistent_dev}) is missing valid size or PARTUUID"
    exit 1
  fi
  if [[ "${ROOT_INFO[PARTUUID]}" == "${EFI_INFO[PARTUUID]}" || "${ROOT_INFO[PARTUUID]}" == "${PERSISTENT_INFO[PARTUUID]}" || "${EFI_INFO[PARTUUID]}" == "${PERSISTENT_INFO[PARTUUID]}" ]]; then
    log_error "Refusing capture: source partitions do not have distinct PARTUUIDs"
    exit 1
  fi

  check_not_mounted_or_in_use "$disk_dev" "$root_dev" "$efi_dev" "$persistent_dev"
  check_destination_storage "$OPT_OUTPUT_DIR" "$disk_dev" "$root_dev" "$efi_dev" "$persistent_dev"

  local final_dir="${OPT_OUTPUT_DIR%/}/${artifact_name}"
  if [[ -e "$final_dir" ]]; then
    log_error "Refusing capture: destination artifact path already exists: ${final_dir}"
    exit 1
  fi

  log_info "Preflight passed:"
  log_info "  stage:                ${OPT_STAGE}"
  log_info "  source disk:          ${OPT_DISK} -> ${disk_dev} (${DISK_INFO[SIZE]} bytes, model=${DISK_INFO[MODEL]:-unknown}, pttype=${DISK_INFO[PTTYPE]})"
  log_info "  root partition:       ${OPT_ROOT_PART} -> ${root_dev} (${ROOT_INFO[SIZE]} bytes, ext4, partuuid=${ROOT_INFO[PARTUUID]}) [IMAGED: partclone.ext4+zstd]"
  log_info "  efi partition:        ${OPT_EFI_PART} -> ${efi_dev} (${EFI_INFO[SIZE]} bytes, vfat, partuuid=${EFI_INFO[PARTUUID]}) [IMAGED: raw+zstd]"
  log_info "  persistent partition: ${OPT_PERSISTENT_PART} -> ${persistent_dev} (${PERSISTENT_INFO[SIZE]} bytes, fstype=${PERSISTENT_INFO[FSTYPE]:-unformatted}, partuuid=${PERSISTENT_INFO[PARTUUID]}) [PROTECTED: NOT IMAGED]"
  log_info "  destination artifact: ${final_dir}"

  if ((OPT_DRY_RUN == 1)); then
    log_info "Dry-run complete: no staging directories created and no data written."
    exit 0
  fi

  # --- Staged capture ---
  umask 077
  trap cleanup EXIT
  trap 'on_signal INT' INT
  trap 'on_signal TERM' TERM
  trap 'on_signal HUP' HUP

  if ! STAGE_DIR="$(mktemp -d "${OPT_OUTPUT_DIR%/}/.capture-staging-${artifact_name}.XXXXXX")"; then
    log_error "Failed creating staging directory under ${OPT_OUTPUT_DIR}"
    exit 1
  fi
  chmod 0700 "$STAGE_DIR"
  mkdir -p -- "${STAGE_DIR}/metadata"

  local -a metadata_files=(
    "metadata/lsblk-disk.json"
    "metadata/sfdisk-dump.txt"
    "metadata/sfdisk.json"
    "metadata/sgdisk-print.txt"
  )

  log_info "Capturing disk and partition metadata"
  lsblk --json --bytes --paths --output-all -- "$disk_dev" >"${STAGE_DIR}/metadata/lsblk-disk.json"
  sfdisk --dump -- "$disk_dev" >"${STAGE_DIR}/metadata/sfdisk-dump.txt"
  sfdisk --json -- "$disk_dev" >"${STAGE_DIR}/metadata/sfdisk.json"
  sgdisk --print -- "$disk_dev" >"${STAGE_DIR}/metadata/sgdisk-print.txt"

  if command -v blkid >/dev/null 2>&1; then
    if blkid -- "$disk_dev" "$root_dev" "$efi_dev" "$persistent_dev" >"${STAGE_DIR}/metadata/blkid.txt" 2>/dev/null && [[ -s "${STAGE_DIR}/metadata/blkid.txt" ]]; then
      metadata_files+=("metadata/blkid.txt")
    else
      rm -f -- "${STAGE_DIR}/metadata/blkid.txt"
    fi
  fi

  log_info "Capturing GPT partition table backup (disaster recovery artifact only)"
  sgdisk --backup="${STAGE_DIR}/gpt-backup.bin" -- "$disk_dev" >/dev/null

  local partclone_log="${STAGE_DIR}/metadata/partclone-capture.log"
  local root_img="${STAGE_DIR}/root.ext4.partclone.zst"
  log_info "Capturing ext4 root filesystem (${root_dev}) with partclone.ext4 + zstd -${OPT_ZSTD_LEVEL}"
  local rc_partclone=0
  local rc_zstd=0
  local -a root_pipe_rc=()
  set +e
  partclone.ext4 -c -q -s "$root_dev" -o - -L "$partclone_log" | zstd -c "-${OPT_ZSTD_LEVEL}" -T0 >"$root_img"
  root_pipe_rc=("${PIPESTATUS[@]}")
  set -e
  rc_partclone="${root_pipe_rc[0]}"
  rc_zstd="${root_pipe_rc[1]}"
  if ((rc_partclone != 0 || rc_zstd != 0)); then
    log_error "Root partition capture failed (partclone.ext4 exit=${rc_partclone}, zstd exit=${rc_zstd})"
    exit 1
  fi
  if [[ -s "$partclone_log" ]]; then
    metadata_files+=("metadata/partclone-capture.log")
  else
    rm -f -- "$partclone_log"
  fi

  local efi_img="${STAGE_DIR}/efi.raw.zst"
  log_info "Capturing FAT32 EFI partition (${efi_dev}) with dd + zstd -${OPT_ZSTD_LEVEL}"
  local rc_dd=0
  local rc_efi_zstd=0
  local -a efi_pipe_rc=()
  set +e
  dd if="$efi_dev" bs=4M status=none | zstd -c "-${OPT_ZSTD_LEVEL}" -T0 >"$efi_img"
  efi_pipe_rc=("${PIPESTATUS[@]}")
  set -e
  rc_dd="${efi_pipe_rc[0]}"
  rc_efi_zstd="${efi_pipe_rc[1]}"
  if ((rc_dd != 0 || rc_efi_zstd != 0)); then
    log_error "EFI partition capture failed (dd exit=${rc_dd}, zstd exit=${rc_efi_zstd})"
    exit 1
  fi

  local pkg_manifest_rel=""
  local inv_meta_rel=""
  if [[ -n "$OPT_PACKAGE_MANIFEST" || -n "$OPT_INVENTORY_METADATA" ]]; then
    mkdir -p -- "${STAGE_DIR}/external"
  fi
  if [[ -n "$OPT_PACKAGE_MANIFEST" ]]; then
    if [[ "$OPT_PACKAGE_MANIFEST" == *.tsv ]]; then
      pkg_manifest_rel="external/packages.tsv"
    else
      pkg_manifest_rel="external/package-manifest.txt"
    fi
    cp -- "$OPT_PACKAGE_MANIFEST" "${STAGE_DIR}/${pkg_manifest_rel}"
    chmod 0600 "${STAGE_DIR}/${pkg_manifest_rel}"
  fi
  if [[ -n "$OPT_INVENTORY_METADATA" ]]; then
    if [[ "$OPT_INVENTORY_METADATA" == *.json ]]; then
      inv_meta_rel="external/inventory-metadata.json"
    else
      inv_meta_rel="external/inventory-metadata.txt"
    fi
    cp -- "$OPT_INVENTORY_METADATA" "${STAGE_DIR}/${inv_meta_rel}"
    chmod 0600 "${STAGE_DIR}/${inv_meta_rel}"
  fi

  local root_compressed_size efi_compressed_size gpt_backup_size
  root_compressed_size="$(stat -c %s -- "$root_img")"
  efi_compressed_size="$(stat -c %s -- "$efi_img")"
  gpt_backup_size="$(stat -c %s -- "${STAGE_DIR}/gpt-backup.bin")"

  log_info "Writing manifest.json"
  write_manifest \
    "${STAGE_DIR}/manifest.json" \
    "$captured_at_utc" \
    "$artifact_name" \
    "$hw_commit" \
    "$root_compressed_size" \
    "$efi_compressed_size" \
    "$gpt_backup_size" \
    "$pkg_manifest_rel" \
    "$inv_meta_rel" \
    "${metadata_files[@]}"

  log_info "Generating SHA256SUMS"
  local -a hash_targets=(
    "manifest.json"
    "root.ext4.partclone.zst"
    "efi.raw.zst"
    "gpt-backup.bin"
    "${metadata_files[@]}"
  )
  if [[ -n "$pkg_manifest_rel" ]]; then
    hash_targets+=("$pkg_manifest_rel")
  fi
  if [[ -n "$inv_meta_rel" ]]; then
    hash_targets+=("$inv_meta_rel")
  fi
  (cd -- "$STAGE_DIR" && sha256sum -- "${hash_targets[@]}" >SHA256SUMS)

  log_info "Verifying staged artifact set before publishing"
  local -a verify_args=(--artifact-dir "$STAGE_DIR" --chkimg-mode "$OPT_CHKIMG_MODE")
  if [[ -n "$OPT_VERIFY_TMP_DIR" ]]; then
    verify_args+=(--tmp-dir "$OPT_VERIFY_TMP_DIR")
  fi
  if ! bash "$verify_script" "${verify_args[@]}"; then
    log_error "Post-capture verification failed; staged artifacts will be removed and not published"
    exit 1
  fi

  if [[ -e "$final_dir" ]]; then
    log_error "Refusing publish: destination artifact path appeared during capture: ${final_dir}"
    exit 1
  fi

  chmod 0700 "$STAGE_DIR"
  mv -- "$STAGE_DIR" "$final_dir"
  STAGE_DIR=""

  log_info "Recovery artifact set captured, verified, and published: ${final_dir}"
}

main "$@"
