#!/usr/bin/env bash
set -euo pipefail

COLLECTOR_NAME="hearthworks-collect-host"
COLLECTOR_VERSION="0.1.0"

OPT_REVISION=""
OPT_TMP_DIR=""
OPT_SYSROOT=""

SYSROOT=""
STAGING_PARENT=""
STAGING_DIR=""
STAGING_BACKEND=""
BUNDLE_NAME=""
BUNDLE_DIR=""
COLLECTOR_REVISION=""

COUNT_TOTAL=0
COUNT_OK=0
COUNT_MISSING=0
COUNT_PERMISSION_DENIED=0
COUNT_FAILED=0

declare -a ITEM_IDS=()
declare -a ITEM_CATEGORIES=()
declare -a ITEM_STATUSES=()
declare -a ITEM_FORMATS=()
declare -a ITEM_ARTIFACTS=()
declare -a ITEM_COMMANDS=()
declare -a ITEM_EXIT_CODES=()
declare -a ITEM_STDERR_ARTIFACTS=()
declare -a ITEM_NOTES=()

log_info() {
  printf '[collect-host] %s\n' "$*" >&2
}

log_warn() {
  printf '[collect-host] WARN: %s\n' "$*" >&2
}

log_error() {
  printf '[collect-host] ERROR: %s\n' "$*" >&2
}

usage() {
  cat <<'EOF'
Usage: collect-host.sh [OPTIONS]

Collect a read-only Linux host inventory and emit a tar archive on stdout.
Progress messages and diagnostics are written to stderr.

Options:
  --revision REV   Record an explicit collector revision (useful over ssh bash -s)
  --tmp-dir DIR    Override the parent directory for temporary staging
  --sysroot DIR    Read host files relative to DIR instead of / (for testing)
  --version        Print collector name, version, and revision (if available)
  -h, --help       Show this help message

Examples:
  ./inventory/collect-host.sh > host-inventory.tar
  ssh -T user@host 'bash -s' < ./inventory/collect-host.sh > host-inventory.tar
EOF
}

cleanup() {
  local dir="${STAGING_DIR:-}"
  if [[ -n "$dir" && -d "$dir" ]]; then
    rm -rf -- "$dir"
  fi
}

on_signal() {
  local sig="$1"
  cleanup
  trap - "$sig" EXIT
  kill -s "$sig" "$$"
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
  if [[ "$val" =~ ^-?[0-9]+$ ]]; then
    printf '%s' "$val"
  else
    printf 'null'
  fi
}

tsv_sanitize() {
  local s="$1"
  s="${s//$'\t'/ }"
  s="${s//$'\r'/ }"
  s="${s//$'\n'/ }"
  printf '%s' "$s"
}

trim_whitespace() {
  local s="$1"
  s="${s//$'\r'/}"
  s="${s//$'\n'/}"
  s="${s#"${s%%[![:space:]]*}"}"
  s="${s%"${s##*[![:space:]]}"}"
  printf '%s' "$s"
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

detect_revision() {
  if [[ -n "$OPT_REVISION" ]]; then
    COLLECTOR_REVISION="$OPT_REVISION"
    return 0
  fi

  local script_path="${BASH_SOURCE[0]:-}"
  if [[ -n "$script_path" && -f "$script_path" ]] && command -v git >/dev/null 2>&1; then
    local script_dir
    script_dir="$(cd -- "$(dirname -- "$script_path")" && pwd)"
    if git -C "$script_dir" rev-parse --is-inside-work-tree </dev/null >/dev/null 2>&1; then
      local rev
      rev="$(git -C "$script_dir" rev-parse HEAD </dev/null 2>/dev/null || true)"
      if [[ -n "$rev" ]]; then
        local dirty_status
        dirty_status="$(git -C "$script_dir" status --porcelain --untracked-files=no </dev/null 2>/dev/null || true)"
        if [[ -n "$dirty_status" ]]; then
          rev="${rev}-dirty"
        fi
        COLLECTOR_REVISION="$rev"
      fi
    fi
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
        detect_revision
        if [[ -n "$COLLECTOR_REVISION" ]]; then
          printf '%s %s (%s)\n' "$COLLECTOR_NAME" "$COLLECTOR_VERSION" "$COLLECTOR_REVISION"
        else
          printf '%s %s\n' "$COLLECTOR_NAME" "$COLLECTOR_VERSION"
        fi
        exit 0
        ;;
      --revision)
        if (($# < 2)) || [[ -z "$2" ]]; then
          log_error "--revision requires a non-empty value"
          exit 2
        fi
        OPT_REVISION="$2"
        shift 2
        ;;
      --tmp-dir)
        if (($# < 2)) || [[ -z "$2" ]]; then
          log_error "--tmp-dir requires a non-empty directory path"
          exit 2
        fi
        OPT_TMP_DIR="$2"
        shift 2
        ;;
      --sysroot)
        if (($# < 2)) || [[ -z "$2" ]]; then
          log_error "--sysroot requires a non-empty directory path"
          exit 2
        fi
        OPT_SYSROOT="$2"
        shift 2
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

  if [[ -n "$OPT_SYSROOT" ]]; then
    if [[ ! -d "$OPT_SYSROOT" ]]; then
      log_error "Sysroot directory does not exist: $OPT_SYSROOT"
      exit 2
    fi
    if [[ "$OPT_SYSROOT" == "/" ]]; then
      SYSROOT=""
    else
      SYSROOT="${OPT_SYSROOT%/}"
    fi
  fi
}

check_required_commands() {
  local cmd
  for cmd in date mkdir mktemp rm tar; do
    if ! command -v "$cmd" >/dev/null 2>&1; then
      log_error "Required command not found: $cmd"
      exit 1
    fi
  done
}

is_ram_backed_dir() {
  local dir="$1"
  if [[ ! -d "$dir" || ! -w "$dir" ]]; then
    return 1
  fi
  if command -v stat >/dev/null 2>&1; then
    local fs_type
    fs_type="$(stat -f -c %T -- "$dir" </dev/null 2>/dev/null || true)"
    case "$fs_type" in
      tmpfs | ramfs)
        return 0
        ;;
      *)
        return 1
        ;;
    esac
  fi
  [[ "$dir" == "/dev/shm" ]]
}

select_staging_parent() {
  if [[ -n "$OPT_TMP_DIR" ]]; then
    if [[ ! -d "$OPT_TMP_DIR" || ! -w "$OPT_TMP_DIR" ]]; then
      log_error "Specified --tmp-dir is not a writable directory: $OPT_TMP_DIR"
      exit 1
    fi
    if is_ram_backed_dir "$OPT_TMP_DIR"; then
      STAGING_BACKEND="ram"
    else
      STAGING_BACKEND="custom-disk"
    fi
    STAGING_PARENT="$OPT_TMP_DIR"
    return 0
  fi

  if [[ -n "${XDG_RUNTIME_DIR:-}" ]] && is_ram_backed_dir "$XDG_RUNTIME_DIR"; then
    STAGING_BACKEND="ram"
    STAGING_PARENT="$XDG_RUNTIME_DIR"
    return 0
  fi

  if is_ram_backed_dir "/dev/shm"; then
    STAGING_BACKEND="ram"
    STAGING_PARENT="/dev/shm"
    return 0
  fi

  if [[ -n "${TMPDIR:-}" ]] && is_ram_backed_dir "$TMPDIR"; then
    STAGING_BACKEND="ram"
    STAGING_PARENT="$TMPDIR"
    return 0
  fi

  if is_ram_backed_dir "/tmp"; then
    STAGING_BACKEND="ram"
    STAGING_PARENT="/tmp"
    return 0
  fi

  local fallback="${TMPDIR:-/tmp}"
  if [[ -d "$fallback" && -w "$fallback" ]]; then
    STAGING_BACKEND="disk-fallback"
    log_warn "No writable RAM-backed tmpfs directory found; falling back to $fallback"
    STAGING_PARENT="$fallback"
    return 0
  fi

  log_error "No writable temporary directory available for staging"
  exit 1
}

read_first_line() {
  local path="$1"
  local line=""
  if [[ -r "$path" ]]; then
    IFS= read -r line <"$path" || true
  fi
  trim_whitespace "$line"
}

detect_hostname() {
  local host=""
  if command -v hostname >/dev/null 2>&1; then
    host="$(hostname </dev/null 2>/dev/null || true)"
    host="$(trim_whitespace "$host")"
  fi
  if [[ -z "$host" ]] && command -v uname >/dev/null 2>&1; then
    host="$(uname -n </dev/null 2>/dev/null || true)"
    host="$(trim_whitespace "$host")"
  fi
  if [[ -z "$host" && -r "${SYSROOT}/proc/sys/kernel/hostname" ]]; then
    host="$(read_first_line "${SYSROOT}/proc/sys/kernel/hostname")"
  fi
  if [[ -z "$host" && -r "${SYSROOT}/etc/hostname" ]]; then
    host="$(read_first_line "${SYSROOT}/etc/hostname")"
  fi
  if [[ -z "$host" ]]; then
    host="unknown-host"
  fi
  printf '%s' "$host"
}

detect_hostname_fqdn() {
  local fqdn=""
  if command -v hostname >/dev/null 2>&1; then
    fqdn="$(hostname -f </dev/null 2>/dev/null || true)"
    fqdn="$(trim_whitespace "$fqdn")"
  fi
  printf '%s' "$fqdn"
}

sanitize_bundle_segment() {
  local raw="$1"
  local clean="${raw//[^A-Za-z0-9._-]/_}"
  while [[ "$clean" == .* || "$clean" == -* ]]; do
    clean="${clean#?}"
  done
  if [[ -z "$clean" ]]; then
    clean="unknown-host"
  fi
  printf '%s' "$clean"
}

is_permission_denied_text() {
  local lower="${1,,}"
  case "$lower" in
    *"permission denied"* | *"operation not permitted"* | *"access denied"* | *"must be superuser"* | *"must be root"* | *"not permitted"* | *"eacces"* | *"eperm"* | *"insufficient permission"*)
      return 0
      ;;
    *)
      return 1
      ;;
  esac
}

record_item() {
  local id="$1"
  local category="$2"
  local status="$3"
  local format="$4"
  local artifact="$5"
  local command_desc="$6"
  local exit_code="$7"
  local stderr_artifact="$8"
  local note="$9"

  ITEM_IDS+=("$id")
  ITEM_CATEGORIES+=("$category")
  ITEM_STATUSES+=("$status")
  ITEM_FORMATS+=("$format")
  ITEM_ARTIFACTS+=("$artifact")
  ITEM_COMMANDS+=("$command_desc")
  ITEM_EXIT_CODES+=("$exit_code")
  ITEM_STDERR_ARTIFACTS+=("$stderr_artifact")
  ITEM_NOTES+=("$note")

  ((COUNT_TOTAL += 1))
  case "$status" in
    ok)
      ((COUNT_OK += 1))
      ;;
    missing)
      ((COUNT_MISSING += 1))
      ;;
    permission_denied)
      ((COUNT_PERMISSION_DENIED += 1))
      ;;
    *)
      ((COUNT_FAILED += 1))
      ;;
  esac
}

save_stderr_if_nonempty() {
  local id="$1"
  local err_tmp="$2"
  if [[ -s "$err_tmp" ]]; then
    local rel="diagnostics/stderr/${id}.err"
    mkdir -p -- "${BUNDLE_DIR}/diagnostics/stderr"
    mv -- "$err_tmp" "${BUNDLE_DIR}/${rel}"
    printf '%s' "$rel"
  else
    rm -f -- "$err_tmp"
    printf ''
  fi
}

first_line_of_file() {
  local path="$1"
  local line=""
  if [[ -s "$path" ]]; then
    IFS= read -r line <"$path" || true
  fi
  trim_whitespace "$line"
}

collect_command() {
  local id="$1"
  local category="$2"
  local rel_artifact="$3"
  local format="$4"
  local cmd="$5"
  shift 5

  local cmd_desc="$cmd"
  if (($# > 0)); then
    cmd_desc="${cmd} $*"
  fi

  if ! command -v "$cmd" >/dev/null 2>&1; then
    log_warn "${id}: command not found (${cmd})"
    record_item "$id" "$category" "missing" "$format" "" "$cmd_desc" "" "" "command not found: ${cmd}"
    return 0
  fi

  local out_path="${BUNDLE_DIR}/${rel_artifact}"
  local err_tmp="${STAGING_DIR}/err-${id}.tmp"
  mkdir -p -- "$(dirname -- "$out_path")"

  local rc=0
  "$cmd" "$@" </dev/null >"$out_path" 2>"$err_tmp" || rc=$?

  local err_first
  err_first="$(first_line_of_file "$err_tmp")"
  local stderr_rel
  stderr_rel="$(save_stderr_if_nonempty "$id" "$err_tmp")"

  if ((rc == 0)); then
    record_item "$id" "$category" "ok" "$format" "$rel_artifact" "$cmd_desc" "0" "$stderr_rel" ""
    return 0
  fi

  local status="failed"
  local note="command exited with status ${rc}"
  if ((rc == 126)) || is_permission_denied_text "$err_first"; then
    status="permission_denied"
    note="insufficient permissions (exit ${rc})"
  elif ((rc == 127)); then
    status="missing"
    note="command not found (exit ${rc})"
  fi
  if [[ -n "$err_first" ]]; then
    note="${note}: ${err_first}"
  fi

  local kept_artifact="$rel_artifact"
  if [[ ! -s "$out_path" ]]; then
    rm -f -- "$out_path"
    kept_artifact=""
  fi

  log_warn "${id}: ${status} (${note})"
  record_item "$id" "$category" "$status" "$format" "$kept_artifact" "$cmd_desc" "$rc" "$stderr_rel" "$note"
}

collect_file() {
  local id="$1"
  local category="$2"
  local rel_artifact="$3"
  local primary_path="$4"
  local fallback_path="${5:-}"

  local target_path="${SYSROOT}${primary_path}"
  local display_path="$primary_path"
  if [[ ! -e "$target_path" && ! -L "$target_path" && -n "$fallback_path" ]]; then
    local fb_target="${SYSROOT}${fallback_path}"
    if [[ -e "$fb_target" || -L "$fb_target" ]]; then
      target_path="$fb_target"
      display_path="$fallback_path"
    fi
  fi

  if [[ ! -e "$target_path" && ! -L "$target_path" ]]; then
    log_warn "${id}: path not found (${display_path})"
    record_item "$id" "$category" "missing" "text" "" "read ${display_path}" "" "" "path not found: ${display_path}"
    return 0
  fi

  if [[ ! -r "$target_path" ]]; then
    log_warn "${id}: permission denied (${display_path})"
    record_item "$id" "$category" "permission_denied" "text" "" "read ${display_path}" "" "" "permission denied reading: ${display_path}"
    return 0
  fi

  local out_path="${BUNDLE_DIR}/${rel_artifact}"
  local err_tmp="${STAGING_DIR}/err-${id}.tmp"
  mkdir -p -- "$(dirname -- "$out_path")"

  local rc=0
  if command -v cat >/dev/null 2>&1; then
    cat -- "$target_path" </dev/null >"$out_path" 2>"$err_tmp" || rc=$?
  else
    {
      local line=""
      while IFS= read -r line; do
        printf '%s\n' "$line"
      done
      if [[ -n "$line" ]]; then
        printf '%s' "$line"
      fi
    } <"$target_path" >"$out_path" 2>"$err_tmp" || rc=$?
  fi

  local err_first
  err_first="$(first_line_of_file "$err_tmp")"
  local stderr_rel
  stderr_rel="$(save_stderr_if_nonempty "$id" "$err_tmp")"

  if ((rc == 0)); then
    record_item "$id" "$category" "ok" "text" "$rel_artifact" "read ${display_path}" "0" "$stderr_rel" ""
    return 0
  fi

  local status="failed"
  local note="failed reading ${display_path} (exit ${rc})"
  if is_permission_denied_text "$err_first"; then
    status="permission_denied"
    note="permission denied reading: ${display_path}"
  fi
  if [[ -n "$err_first" ]]; then
    note="${note}: ${err_first}"
  fi

  local kept_artifact="$rel_artifact"
  if [[ ! -s "$out_path" ]]; then
    rm -f -- "$out_path"
    kept_artifact=""
  fi

  log_warn "${id}: ${status} (${note})"
  record_item "$id" "$category" "$status" "text" "$kept_artifact" "read ${display_path}" "$rc" "$stderr_rel" "$note"
}

collect_boot_mode() {
  local id="os.boot-mode"
  local rel_artifact="os/boot-mode.txt"
  local out_path="${BUNDLE_DIR}/${rel_artifact}"
  local efi_dir="${SYSROOT}/sys/firmware/efi"

  mkdir -p -- "$(dirname -- "$out_path")"
  if [[ -d "$efi_dir" ]]; then
    {
      printf 'boot_mode=uefi\n'
      if [[ -r "${efi_dir}/fw_platform_size" ]]; then
        printf 'fw_platform_size=%s\n' "$(read_first_line "${efi_dir}/fw_platform_size")"
      fi
    } >"$out_path"
  else
    printf 'boot_mode=non-efi\n' >"$out_path"
  fi
  record_item "$id" "os" "ok" "text" "$rel_artifact" "inspect /sys/firmware/efi" "0" "" ""
}

collect_dev_disk_links() {
  local id="storage.dev-disk-links"
  local rel_artifact="storage/dev-disk-links.tsv"
  local disk_dir="${SYSROOT}/dev/disk"

  if [[ ! -d "$disk_dir" ]]; then
    log_warn "${id}: directory not found (/dev/disk)"
    record_item "$id" "storage" "missing" "tsv" "" "inspect /dev/disk/by-*" "" "" "directory not found: /dev/disk"
    return 0
  fi

  if [[ ! -r "$disk_dir" || ! -x "$disk_dir" ]]; then
    log_warn "${id}: permission denied (/dev/disk)"
    record_item "$id" "storage" "permission_denied" "tsv" "" "inspect /dev/disk/by-*" "" "" "permission denied accessing: /dev/disk"
    return 0
  fi

  local out_path="${BUNDLE_DIR}/${rel_artifact}"
  local err_tmp="${STAGING_DIR}/err-${id}.tmp"
  mkdir -p -- "$(dirname -- "$out_path")"
  : >"$err_tmp"

  local has_readlink=0
  if command -v readlink >/dev/null 2>&1; then
    has_readlink=1
  fi

  local denied_count=0
  {
    printf 'category\tlink_path\traw_target\tresolved_path\n'
    local subdir
    for subdir in "${disk_dir}"/by-*; do
      [[ -d "$subdir" ]] || continue
      local category_name="${subdir##*/}"
      if [[ ! -r "$subdir" || ! -x "$subdir" ]]; then
        printf 'permission denied accessing /dev/disk/%s\n' "$category_name" >>"$err_tmp"
        ((denied_count += 1))
        continue
      fi
      local entry
      for entry in "${subdir}"/*; do
        [[ -e "$entry" || -L "$entry" ]] || continue
        local entry_name="${entry##*/}"
        local display_link="/dev/disk/${category_name}/${entry_name}"
        local raw_target=""
        local resolved_path=""
        if ((has_readlink == 1)); then
          raw_target="$(readlink -- "$entry" </dev/null 2>/dev/null || true)"
          resolved_path="$(readlink -f -- "$entry" </dev/null 2>/dev/null || true)"
          if [[ -n "$SYSROOT" && "$resolved_path" == "${SYSROOT}"/* ]]; then
            resolved_path="${resolved_path#"$SYSROOT"}"
          fi
        fi
        printf '%s\t%s\t%s\t%s\n' \
          "$(tsv_sanitize "$category_name")" \
          "$(tsv_sanitize "$display_link")" \
          "$(tsv_sanitize "$raw_target")" \
          "$(tsv_sanitize "$resolved_path")"
      done
    done
  } >"$out_path"

  local stderr_rel
  stderr_rel="$(save_stderr_if_nonempty "$id" "$err_tmp")"

  if ((denied_count > 0)); then
    log_warn "${id}: permission denied on ${denied_count} /dev/disk/by-* subdirectory(ies)"
    record_item "$id" "storage" "permission_denied" "tsv" "$rel_artifact" "inspect /dev/disk/by-*" "" "$stderr_rel" "permission denied on ${denied_count} /dev/disk/by-* subdirectory(ies)"
  else
    record_item "$id" "storage" "ok" "tsv" "$rel_artifact" "inspect /dev/disk/by-*" "0" "$stderr_rel" ""
  fi
}

collect_sys_block() {
  local id="storage.sys-block"
  local rel_artifact="storage/sys-block.tsv"
  local sys_block="${SYSROOT}/sys/block"

  if [[ ! -d "$sys_block" ]]; then
    log_warn "${id}: directory not found (/sys/block)"
    record_item "$id" "storage" "missing" "tsv" "" "inspect /sys/block" "" "" "directory not found: /sys/block"
    return 0
  fi

  if [[ ! -r "$sys_block" || ! -x "$sys_block" ]]; then
    log_warn "${id}: permission denied (/sys/block)"
    record_item "$id" "storage" "permission_denied" "tsv" "" "inspect /sys/block" "" "" "permission denied accessing: /sys/block"
    return 0
  fi

  local out_path="${BUNDLE_DIR}/${rel_artifact}"
  mkdir -p -- "$(dirname -- "$out_path")"

  {
    printf 'name\tparent\ttype\tsize_bytes\tstart_sector\tlogical_block_size\tphysical_block_size\tro\tremovable\tvendor\tmodel\n'
    local dev_dir
    for dev_dir in "${sys_block}"/*; do
      [[ -d "$dev_dir" ]] || continue
      local dev_name="${dev_dir##*/}"
      local sectors size_bytes log_sec phy_sec ro removable vendor model
      sectors="$(read_first_line "${dev_dir}/size")"
      size_bytes=""
      if [[ "$sectors" =~ ^[0-9]+$ ]]; then
        size_bytes="$((sectors * 512))"
      fi
      log_sec="$(read_first_line "${dev_dir}/queue/logical_block_size")"
      phy_sec="$(read_first_line "${dev_dir}/queue/physical_block_size")"
      ro="$(read_first_line "${dev_dir}/ro")"
      removable="$(read_first_line "${dev_dir}/removable")"
      vendor="$(read_first_line "${dev_dir}/device/vendor")"
      model="$(read_first_line "${dev_dir}/device/model")"

      printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n' \
        "$(tsv_sanitize "$dev_name")" \
        "" \
        "disk" \
        "$(tsv_sanitize "$size_bytes")" \
        "0" \
        "$(tsv_sanitize "$log_sec")" \
        "$(tsv_sanitize "$phy_sec")" \
        "$(tsv_sanitize "$ro")" \
        "$(tsv_sanitize "$removable")" \
        "$(tsv_sanitize "$vendor")" \
        "$(tsv_sanitize "$model")"

      local part_dir
      for part_dir in "${dev_dir}"/*; do
        [[ -d "$part_dir" && -e "${part_dir}/partition" ]] || continue
        local part_name="${part_dir##*/}"
        local p_sectors p_bytes p_start p_ro
        p_sectors="$(read_first_line "${part_dir}/size")"
        p_bytes=""
        if [[ "$p_sectors" =~ ^[0-9]+$ ]]; then
          p_bytes="$((p_sectors * 512))"
        fi
        p_start="$(read_first_line "${part_dir}/start")"
        p_ro="$(read_first_line "${part_dir}/ro")"

        printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n' \
          "$(tsv_sanitize "$part_name")" \
          "$(tsv_sanitize "$dev_name")" \
          "part" \
          "$(tsv_sanitize "$p_bytes")" \
          "$(tsv_sanitize "$p_start")" \
          "$(tsv_sanitize "$log_sec")" \
          "$(tsv_sanitize "$phy_sec")" \
          "$(tsv_sanitize "$p_ro")" \
          "$(tsv_sanitize "$removable")" \
          "" \
          ""
      done
    done
  } >"$out_path"

  record_item "$id" "storage" "ok" "tsv" "$rel_artifact" "inspect /sys/block" "0" "" ""
}

collect_sys_pci() {
  local id="pci.sys-pci"
  local rel_artifact="pci/sys-pci.tsv"
  local pci_dir="${SYSROOT}/sys/bus/pci/devices"

  if [[ ! -d "$pci_dir" ]]; then
    log_warn "${id}: directory not found (/sys/bus/pci/devices)"
    record_item "$id" "pci" "missing" "tsv" "" "inspect /sys/bus/pci/devices" "" "" "directory not found: /sys/bus/pci/devices"
    return 0
  fi

  if [[ ! -r "$pci_dir" || ! -x "$pci_dir" ]]; then
    log_warn "${id}: permission denied (/sys/bus/pci/devices)"
    record_item "$id" "pci" "permission_denied" "tsv" "" "inspect /sys/bus/pci/devices" "" "" "permission denied accessing: /sys/bus/pci/devices"
    return 0
  fi

  local has_readlink=0
  if command -v readlink >/dev/null 2>&1; then
    has_readlink=1
  fi

  local out_path="${BUNDLE_DIR}/${rel_artifact}"
  mkdir -p -- "$(dirname -- "$out_path")"

  {
    printf 'slot\tvendor\tdevice\tclass\tsubsystem_vendor\tsubsystem_device\tdriver\n'
    local dev_dir
    for dev_dir in "${pci_dir}"/*; do
      [[ -d "$dev_dir" ]] || continue
      local slot="${dev_dir##*/}"
      local vendor device pci_class sub_vendor sub_device driver_link driver_name
      vendor="$(read_first_line "${dev_dir}/vendor")"
      device="$(read_first_line "${dev_dir}/device")"
      pci_class="$(read_first_line "${dev_dir}/class")"
      sub_vendor="$(read_first_line "${dev_dir}/subsystem_vendor")"
      sub_device="$(read_first_line "${dev_dir}/subsystem_device")"
      driver_name=""
      if [[ -L "${dev_dir}/driver" ]] && ((has_readlink == 1)); then
        driver_link="$(readlink -- "${dev_dir}/driver" </dev/null 2>/dev/null || true)"
        driver_name="${driver_link##*/}"
      fi
      printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\n' \
        "$(tsv_sanitize "$slot")" \
        "$(tsv_sanitize "$vendor")" \
        "$(tsv_sanitize "$device")" \
        "$(tsv_sanitize "$pci_class")" \
        "$(tsv_sanitize "$sub_vendor")" \
        "$(tsv_sanitize "$sub_device")" \
        "$(tsv_sanitize "$driver_name")"
    done
  } >"$out_path"

  record_item "$id" "pci" "ok" "tsv" "$rel_artifact" "inspect /sys/bus/pci/devices" "0" "" ""
}

collect_packages_dpkg() {
  local id="packages.dpkg"
  local rel_artifact="packages/dpkg-installed.tsv"
  local cmd_desc="dpkg-query -W -f='\${Package}\\t\${Architecture}\\t\${Version}\\t\${Status}\\t\${Source}\\n'"

  if ! command -v dpkg-query >/dev/null 2>&1; then
    log_warn "${id}: command not found (dpkg-query)"
    record_item "$id" "packages" "missing" "tsv" "" "$cmd_desc" "" "" "command not found: dpkg-query"
    return 0
  fi

  local out_path="${BUNDLE_DIR}/${rel_artifact}"
  local body_tmp="${STAGING_DIR}/dpkg-body.tmp"
  local err_tmp="${STAGING_DIR}/err-${id}.tmp"
  mkdir -p -- "$(dirname -- "$out_path")"

  local rc=0
  local dpkg_fmt="\${Package}\t\${Architecture}\t\${Version}\t\${Status}\t\${Source}\n"
  dpkg-query -W -f="$dpkg_fmt" </dev/null >"$body_tmp" 2>"$err_tmp" || rc=$?

  local err_first
  err_first="$(first_line_of_file "$err_tmp")"
  local stderr_rel
  stderr_rel="$(save_stderr_if_nonempty "$id" "$err_tmp")"

  if ((rc == 0)); then
    {
      printf 'package\tarchitecture\tversion\tstatus\tsource\n'
      if [[ -s "$body_tmp" ]]; then
        if command -v cat >/dev/null 2>&1; then
          cat -- "$body_tmp"
        else
          local line=""
          while IFS= read -r line || [[ -n "$line" ]]; do
            printf '%s\n' "$line"
          done <"$body_tmp"
        fi
      fi
    } >"$out_path"
    rm -f -- "$body_tmp"
    record_item "$id" "packages" "ok" "tsv" "$rel_artifact" "$cmd_desc" "0" "$stderr_rel" ""
    return 0
  fi

  local status="failed"
  local note="dpkg-query exited with status ${rc}"
  if ((rc == 126)) || is_permission_denied_text "$err_first"; then
    status="permission_denied"
    note="insufficient permissions (exit ${rc})"
  elif ((rc == 127)); then
    status="missing"
    note="command not found (exit ${rc})"
  fi
  if [[ -n "$err_first" ]]; then
    note="${note}: ${err_first}"
  fi

  local kept_artifact=""
  if [[ -s "$body_tmp" ]]; then
    {
      printf 'package\tarchitecture\tversion\tstatus\tsource\n'
      if command -v cat >/dev/null 2>&1; then
        cat -- "$body_tmp"
      else
        local line=""
        while IFS= read -r line || [[ -n "$line" ]]; do
          printf '%s\n' "$line"
        done <"$body_tmp"
      fi
    } >"$out_path"
    kept_artifact="$rel_artifact"
  fi
  rm -f -- "$body_tmp"

  log_warn "${id}: ${status} (${note})"
  record_item "$id" "packages" "$status" "tsv" "$kept_artifact" "$cmd_desc" "$rc" "$stderr_rel" "$note"
}

write_manifests() {
  local collected_at_utc="$1"
  local host_name="$2"
  local host_fqdn="$3"
  local overall_status="$4"

  local current_user=""
  local current_uid=""
  if command -v id >/dev/null 2>&1; then
    current_user="$(id -un </dev/null 2>/dev/null || true)"
    current_uid="$(id -u </dev/null 2>/dev/null || true)"
  fi

  local tsv_path="${BUNDLE_DIR}/collection-status.tsv"
  {
    printf 'id\tcategory\tstatus\tformat\tartifact\texit_code\tstderr_artifact\tnote\n'
    local i
    for ((i = 0; i < ${#ITEM_IDS[@]}; i++)); do
      printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n' \
        "$(tsv_sanitize "${ITEM_IDS[i]}")" \
        "$(tsv_sanitize "${ITEM_CATEGORIES[i]}")" \
        "$(tsv_sanitize "${ITEM_STATUSES[i]}")" \
        "$(tsv_sanitize "${ITEM_FORMATS[i]}")" \
        "$(tsv_sanitize "${ITEM_ARTIFACTS[i]}")" \
        "$(tsv_sanitize "${ITEM_EXIT_CODES[i]}")" \
        "$(tsv_sanitize "${ITEM_STDERR_ARTIFACTS[i]}")" \
        "$(tsv_sanitize "${ITEM_NOTES[i]}")"
    done
  } >"$tsv_path"

  local json_path="${BUNDLE_DIR}/metadata.json"
  {
    printf '{\n'
    printf '  "schema_version": 1,\n'
    printf '  "collector": {\n'
    printf '    "name": %s,\n' "$(json_string_or_null "$COLLECTOR_NAME")"
    printf '    "version": %s,\n' "$(json_string_or_null "$COLLECTOR_VERSION")"
    printf '    "revision": %s\n' "$(json_string_or_null "$COLLECTOR_REVISION")"
    printf '  },\n'
    printf '  "collected_at_utc": %s,\n' "$(json_string_or_null "$collected_at_utc")"
    printf '  "hostname": %s,\n' "$(json_string_or_null "$host_name")"
    printf '  "hostname_fqdn": %s,\n' "$(json_string_or_null "$host_fqdn")"
    printf '  "bundle_name": %s,\n' "$(json_string_or_null "$BUNDLE_NAME")"
    printf '  "collector_user": %s,\n' "$(json_string_or_null "$current_user")"
    printf '  "collector_uid": %s,\n' "$(json_int_or_null "$current_uid")"
    printf '  "staging_backend": %s,\n' "$(json_string_or_null "$STAGING_BACKEND")"
    printf '  "status": %s,\n' "$(json_string_or_null "$overall_status")"
    printf '  "summary": {\n'
    printf '    "total": %d,\n' "$COUNT_TOTAL"
    printf '    "ok": %d,\n' "$COUNT_OK"
    printf '    "missing": %d,\n' "$COUNT_MISSING"
    printf '    "permission_denied": %d,\n' "$COUNT_PERMISSION_DENIED"
    printf '    "failed": %d\n' "$COUNT_FAILED"
    printf '  },\n'
    printf '  "items": [\n'
    local total="${#ITEM_IDS[@]}"
    for ((i = 0; i < total; i++)); do
      local comma=","
      if ((i + 1 == total)); then
        comma=""
      fi
      printf '    {\n'
      printf '      "id": %s,\n' "$(json_string_or_null "${ITEM_IDS[i]}")"
      printf '      "category": %s,\n' "$(json_string_or_null "${ITEM_CATEGORIES[i]}")"
      printf '      "status": %s,\n' "$(json_string_or_null "${ITEM_STATUSES[i]}")"
      printf '      "format": %s,\n' "$(json_string_or_null "${ITEM_FORMATS[i]}")"
      printf '      "artifact": %s,\n' "$(json_string_or_null "${ITEM_ARTIFACTS[i]}")"
      printf '      "command": %s,\n' "$(json_string_or_null "${ITEM_COMMANDS[i]}")"
      printf '      "exit_code": %s,\n' "$(json_int_or_null "${ITEM_EXIT_CODES[i]}")"
      printf '      "stderr_artifact": %s,\n' "$(json_string_or_null "${ITEM_STDERR_ARTIFACTS[i]}")"
      printf '      "note": %s\n' "$(json_string_or_null "${ITEM_NOTES[i]}")"
      printf '    }%s\n' "$comma"
    done
    printf '  ]\n'
    printf '}\n'
  } >"$json_path"
}

write_checksums() {
  if ! command -v sha256sum >/dev/null 2>&1; then
    log_warn "sha256sum not found; skipping SHA256SUMS generation"
    return 0
  fi

  local -a files=("metadata.json" "collection-status.tsv")
  local i
  for ((i = 0; i < ${#ITEM_IDS[@]}; i++)); do
    if [[ -n "${ITEM_ARTIFACTS[i]}" && -f "${BUNDLE_DIR}/${ITEM_ARTIFACTS[i]}" ]]; then
      files+=("${ITEM_ARTIFACTS[i]}")
    fi
    if [[ -n "${ITEM_STDERR_ARTIFACTS[i]}" && -f "${BUNDLE_DIR}/${ITEM_STDERR_ARTIFACTS[i]}" ]]; then
      files+=("${ITEM_STDERR_ARTIFACTS[i]}")
    fi
  done

  if ! (cd -- "$BUNDLE_DIR" && sha256sum -- "${files[@]}" </dev/null >SHA256SUMS 2>/dev/null); then
    rm -f -- "${BUNDLE_DIR}/SHA256SUMS"
    log_warn "Failed to generate SHA256SUMS; continuing without checksum file"
  fi
}

main() {
  augment_system_path
  parse_args "$@"

  if [[ -t 1 ]]; then
    log_error "Refusing to write tar archive to a terminal. Redirect stdout to a file or pipe (for example: > host-inventory.tar)."
    exit 1
  fi

  check_required_commands
  detect_revision

  umask 077
  trap cleanup EXIT
  trap 'on_signal INT' INT
  trap 'on_signal TERM' TERM
  trap 'on_signal HUP' HUP

  select_staging_parent

  if ! STAGING_DIR="$(mktemp -d "${STAGING_PARENT%/}/hearthworks-inventory.XXXXXX" </dev/null)"; then
    log_error "Failed to create temporary staging directory under $STAGING_PARENT"
    exit 1
  fi

  local date_raw
  if ! date_raw="$(date -u '+%Y-%m-%dT%H:%M:%SZ %Y%m%dT%H%M%SZ' </dev/null)" || [[ -z "$date_raw" ]]; then
    log_error "Failed to determine UTC collection timestamp via date"
    exit 1
  fi
  local collected_at_utc="${date_raw%% *}"
  local timestamp_compact="${date_raw#* }"

  local host_name host_fqdn safe_host
  host_name="$(detect_hostname)"
  host_fqdn="$(detect_hostname_fqdn)"
  safe_host="$(sanitize_bundle_segment "$host_name")"
  BUNDLE_NAME="${safe_host}-${timestamp_compact}"
  BUNDLE_DIR="${STAGING_DIR}/${BUNDLE_NAME}"
  mkdir -p -- "$BUNDLE_DIR"

  log_info "Starting read-only host inventory collection for ${host_name} (collector ${COLLECTOR_VERSION}, revision ${COLLECTOR_REVISION:-unavailable}, staging=${STAGING_BACKEND})"

  # Operating system
  collect_file "os.os-release" "os" "os/os-release.txt" "/etc/os-release" "/usr/lib/os-release"
  collect_file "os.debian-version" "os" "os/debian_version.txt" "/etc/debian_version"
  collect_boot_mode
  collect_file "os.uptime" "os" "os/uptime.txt" "/proc/uptime"

  # Kernel
  collect_command "kernel.uname" "kernel" "kernel/uname.txt" "text" uname -a
  collect_file "kernel.version" "kernel" "kernel/version.txt" "/proc/version"
  collect_file "kernel.modules" "kernel" "kernel/modules.txt" "/proc/modules"

  # CPU
  collect_command "cpu.lscpu" "cpu" "cpu/lscpu.json" "json" lscpu --json
  collect_file "cpu.proc-cpuinfo" "cpu" "cpu/proc-cpuinfo.txt" "/proc/cpuinfo"

  # Memory
  collect_command "memory.free" "memory" "memory/free-bytes.txt" "text" free --bytes
  collect_file "memory.proc-meminfo" "memory" "memory/proc-meminfo.txt" "/proc/meminfo"

  # Block devices, partitions, filesystems, and mounts
  collect_command "storage.lsblk" "storage" "storage/lsblk.json" "json" lsblk --json --bytes --paths --output-all
  collect_dev_disk_links
  collect_sys_block
  collect_file "storage.proc-partitions" "storage" "storage/proc-partitions.txt" "/proc/partitions"
  collect_command "storage.findmnt" "storage" "storage/findmnt.json" "json" findmnt --json --bytes --output TARGET,SOURCE,FSTYPE,OPTIONS,SIZE,USED,AVAIL,USE%,UUID,PARTUUID,LABEL,PARTLABEL,MAJ:MIN,FSROOT
  collect_command "storage.df" "storage" "storage/df-bytes.txt" "text" df -B1 -P -T
  collect_file "storage.proc-mountinfo" "storage" "storage/proc-mountinfo.txt" "/proc/self/mountinfo"
  collect_file "storage.proc-swaps" "storage" "storage/proc-swaps.txt" "/proc/swaps"

  # PCI devices
  collect_command "pci.lspci" "pci" "pci/lspci-nnk.txt" "text" lspci -nnk
  collect_sys_pci

  # Network
  collect_command "network.ip-link" "network" "network/ip-link.json" "json" ip -j -d link show
  collect_command "network.ip-addr" "network" "network/ip-addr.json" "json" ip -j -d addr show
  collect_command "network.ip-route-v4" "network" "network/ip-route-v4.json" "json" ip -j -4 route show
  collect_command "network.ip-route-v6" "network" "network/ip-route-v6.json" "json" ip -j -6 route show
  collect_file "network.resolv-conf" "network" "network/resolv.conf.txt" "/etc/resolv.conf"

  # Installed packages
  collect_packages_dpkg

  local overall_status="complete"
  if ((COUNT_MISSING > 0 || COUNT_PERMISSION_DENIED > 0 || COUNT_FAILED > 0)); then
    overall_status="partial"
  fi

  write_manifests "$collected_at_utc" "$host_name" "$host_fqdn" "$overall_status"
  write_checksums

  log_info "Collection finished: status=${overall_status} (ok=${COUNT_OK}, missing=${COUNT_MISSING}, permission_denied=${COUNT_PERMISSION_DENIED}, failed=${COUNT_FAILED}, total=${COUNT_TOTAL})"
  log_info "Writing tar archive (${BUNDLE_NAME}) to stdout"

  if ! tar -C "$STAGING_DIR" -cf - -- "$BUNDLE_NAME" </dev/null; then
    log_error "Failed to write tar archive to stdout"
    exit 1
  fi
}

main "$@"
