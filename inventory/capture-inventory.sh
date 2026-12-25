#!/usr/bin/env bash
set -euo pipefail

WRAPPER_NAME="hearthworks-capture-inventory"
WRAPPER_VERSION="0.1.0"

OPT_MODE=""
OPT_SSH_TARGET=""
OPT_SSH_HOST=""
OPT_SSH_USER=""
OPT_SSH_PORT=""
OPT_SSH_IDENTITY=""
OPT_SSH_CONFIG=""
OPT_OUTPUT=""
OPT_STDOUT=0
OPT_EXTRACT=""
OPT_REVISION=""
OPT_TMP_DIR=""
OPT_SYSROOT=""

declare -a OPT_SSH_OPTIONS=()

PART_ARCHIVE=""
LIST_FILE=""
EXTRACT_TMP=""

log_info() {
  printf '[capture-inventory] %s\n' "$*" >&2
}

log_warn() {
  printf '[capture-inventory] WARN: %s\n' "$*" >&2
}

log_error() {
  printf '[capture-inventory] ERROR: %s\n' "$*" >&2
}

usage() {
  cat <<'EOF'
Usage: capture-inventory.sh (--local | --remote [USER@HOST]) [OPTIONS]

Capture a read-only Linux host inventory locally or over a single SSH session
by streaming inventory/collect-host.sh to bash -s.

By default, when --output DIR is given, the tar archive is validated with
tar -tf, saved into DIR/<bundle>.tar, extracted into DIR/<bundle>/, and
verified against SHA256SUMS.

Mode selection (required, mutually exclusive):
  --local                 Collect inventory from the local machine
  --remote [USER@HOST]    Collect inventory over SSH (accepts USER@HOST or HOST;
                          target may also come from --ssh-host / env vars)

SSH options (remote mode only):
  --ssh-host HOST         Target hostname or IP (env: INVENTORY_SSH_HOST)
  --ssh-user USER         Target SSH username (env: INVENTORY_SSH_USER)
  --ssh-port PORT         Target SSH port, 1-65535 (env: INVENTORY_SSH_PORT)
  --ssh-identity PATH     SSH private key file (env: INVENTORY_SSH_IDENTITY)
  --ssh-config PATH       SSH config file (env: INVENTORY_SSH_CONFIG)
  --ssh-option OPT        Pass -o OPT to ssh (repeatable)

Output options:
  --output PATH           Output directory for archive and extracted bundle,
                          or '-' to stream tar to stdout
                          (alias: --output-dir; env: INVENTORY_OUTPUT,
                          INVENTORY_OUTPUT_DIR)
  --output-dir PATH       Alias for --output PATH
  --stdout                Stream the tar archive directly to stdout
  --no-extract            Save and validate the tar archive without extracting
                          (env: INVENTORY_EXTRACT=false)

Collector options:
  --revision REV          Override collector revision recorded in metadata
                          (env: INVENTORY_REVISION; auto-detected from Git)
  --tmp-dir DIR           Override temporary staging parent on target host
                          (env: INVENTORY_TMP_DIR)
  --sysroot DIR           Pass --sysroot DIR to collect-host.sh (local testing)
  --version               Print wrapper name and version
  -h, --help              Show this help message

Environment variables (CLI arguments take precedence):
  INVENTORY_MODE          'local' or 'remote'
  INVENTORY_SSH_TARGET    'user@host' or 'host' for remote mode
  INVENTORY_SSH_HOST      Remote hostname or IP
  INVENTORY_SSH_USER      Remote SSH username
  INVENTORY_SSH_PORT      Remote SSH port
  INVENTORY_SSH_IDENTITY  Path to SSH identity file
  INVENTORY_SSH_CONFIG    Path to SSH config file
  INVENTORY_OUTPUT        Output directory path (or '-')
  INVENTORY_OUTPUT_DIR    Fallback alias for INVENTORY_OUTPUT
  INVENTORY_EXTRACT       'true' (default) or 'false'
  INVENTORY_REVISION      Explicit collector revision
  INVENTORY_TMP_DIR       Target staging temporary directory override

Examples:
  ./inventory/capture-inventory.sh --remote admin@192.0.2.10 \
    --output /path/to/homelab-deployment/hosts/host01

  INVENTORY_SSH_HOST=192.0.2.10 INVENTORY_SSH_USER=admin \
    INVENTORY_OUTPUT=/path/to/homelab-deployment/hosts/host01 \
    ./inventory/capture-inventory.sh --remote

  ./inventory/capture-inventory.sh --local \
    --output /path/to/homelab-deployment/hosts/local-host

  ./inventory/capture-inventory.sh --remote admin@192.0.2.10 --stdout \
    > /path/to/host01-inventory.tar
EOF
}

cleanup() {
  if [[ -n "${PART_ARCHIVE:-}" && -e "$PART_ARCHIVE" ]]; then
    rm -f -- "$PART_ARCHIVE"
  fi
  if [[ -n "${LIST_FILE:-}" && -e "$LIST_FILE" ]]; then
    rm -f -- "$LIST_FILE"
  fi
  if [[ -n "${EXTRACT_TMP:-}" && -d "$EXTRACT_TMP" ]]; then
    rm -rf -- "$EXTRACT_TMP"
  fi
}

on_signal() {
  local sig="$1"
  cleanup
  trap - "$sig" EXIT
  kill -s "$sig" "$$"
}

resolve_collector_script() {
  local script_dir
  script_dir="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
  local collector="${script_dir}/collect-host.sh"
  if [[ ! -f "$collector" || ! -r "$collector" ]]; then
    log_error "Collector script not found or unreadable: $collector"
    exit 1
  fi
  printf '%s' "$collector"
}

detect_git_revision() {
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

is_inside_git_repo() {
  local script_dir="$1"
  local target_dir="$2"
  if ! command -v git >/dev/null 2>&1; then
    return 1
  fi
  local repo_root target_real
  repo_root="$(git -C "$script_dir" rev-parse --show-toplevel 2>/dev/null || true)"
  if [[ -z "$repo_root" ]]; then
    return 1
  fi
  local probe="$target_dir"
  while [[ ! -d "$probe" && "$probe" != "/" && "$probe" != "." ]]; do
    probe="$(dirname -- "$probe")"
  done
  if [[ ! -d "$probe" ]]; then
    return 1
  fi
  target_real="$(cd -- "$probe" && pwd -P)"
  local repo_real
  repo_real="$(cd -- "$repo_root" && pwd -P)"
  [[ "$target_real" == "$repo_real" || "$target_real" == "${repo_real}/"* ]]
}

parse_bool() {
  local raw="${1,,}"
  case "$raw" in
    1 | true | yes)
      printf 'true'
      return 0
      ;;
    0 | false | no)
      printf 'false'
      return 0
      ;;
    *)
      return 1
      ;;
  esac
}

validate_ssh_token() {
  local label="$1"
  local value="$2"
  if [[ -z "$value" ]]; then
    log_error "${label} cannot be empty"
    exit 2
  fi
  if [[ "$value" == -* ]]; then
    log_error "${label} must not start with '-': ${value}"
    exit 2
  fi
  if [[ "$value" =~ [[:space:]] ]]; then
    log_error "${label} must not contain whitespace: ${value}"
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
        printf '%s %s\n' "$WRAPPER_NAME" "$WRAPPER_VERSION"
        exit 0
        ;;
      --local)
        if [[ "$OPT_MODE" == "remote" ]]; then
          log_error "Specify only one of --local or --remote"
          exit 2
        fi
        OPT_MODE="local"
        shift
        ;;
      --remote)
        if [[ "$OPT_MODE" == "local" ]]; then
          log_error "Specify only one of --local or --remote"
          exit 2
        fi
        OPT_MODE="remote"
        if (($# >= 2)) && [[ "$2" != -* ]]; then
          OPT_SSH_TARGET="$2"
          shift 2
        else
          shift
        fi
        ;;
      --ssh-host)
        if (($# < 2)) || [[ -z "$2" ]]; then
          log_error "--ssh-host requires a non-empty value"
          exit 2
        fi
        OPT_SSH_HOST="$2"
        shift 2
        ;;
      --ssh-user)
        if (($# < 2)) || [[ -z "$2" ]]; then
          log_error "--ssh-user requires a non-empty value"
          exit 2
        fi
        OPT_SSH_USER="$2"
        shift 2
        ;;
      --ssh-port)
        if (($# < 2)) || [[ -z "$2" ]]; then
          log_error "--ssh-port requires a port number"
          exit 2
        fi
        OPT_SSH_PORT="$2"
        shift 2
        ;;
      --ssh-identity)
        if (($# < 2)) || [[ -z "$2" ]]; then
          log_error "--ssh-identity requires a file path"
          exit 2
        fi
        OPT_SSH_IDENTITY="$2"
        shift 2
        ;;
      --ssh-config)
        if (($# < 2)) || [[ -z "$2" ]]; then
          log_error "--ssh-config requires a file path"
          exit 2
        fi
        OPT_SSH_CONFIG="$2"
        shift 2
        ;;
      --ssh-option)
        if (($# < 2)) || [[ -z "$2" ]]; then
          log_error "--ssh-option requires an option string (for example: ConnectTimeout=10)"
          exit 2
        fi
        OPT_SSH_OPTIONS+=("$2")
        shift 2
        ;;
      --output | --output-dir)
        if (($# < 2)) || [[ -z "$2" ]]; then
          log_error "$1 requires a directory path or '-'"
          exit 2
        fi
        OPT_OUTPUT="$2"
        shift 2
        ;;
      --stdout)
        OPT_STDOUT=1
        shift
        ;;
      --no-extract)
        OPT_EXTRACT="false"
        shift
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
}

validate_tar_and_get_bundle_name() {
  local archive="$1"
  local list_file="$2"

  if ! tar -tf "$archive" >"$list_file"; then
    log_error "Archive integrity check failed (tar -tf returned non-zero)"
    return 1
  fi

  if [[ ! -s "$list_file" ]]; then
    log_error "Archive is empty"
    return 1
  fi

  local bundle_name=""
  local has_metadata=0
  local member=""
  while IFS= read -r member || [[ -n "$member" ]]; do
    if [[ -z "$member" ]]; then
      continue
    fi
    if [[ "$member" == /* ]]; then
      log_error "Refusing archive with absolute path entry: $member"
      return 1
    fi
    if [[ "$member" == ".." || "$member" == ../* || "$member" == */.. || "$member" == */../* ]]; then
      log_error "Refusing archive with parent-directory traversal entry: $member"
      return 1
    fi
    local top="${member%%/*}"
    if [[ -z "$top" || "$top" == "." || "$top" == ".." ]]; then
      log_error "Refusing archive with unsafe top-level entry: $member"
      return 1
    fi
    if [[ -z "$bundle_name" ]]; then
      bundle_name="$top"
    elif [[ "$top" != "$bundle_name" ]]; then
      log_error "Refusing archive with multiple top-level entries: '$bundle_name' and '$top'"
      return 1
    fi
    if [[ "$member" == "${bundle_name}/metadata.json" ]]; then
      has_metadata=1
    fi
  done <"$list_file"

  if [[ -z "$bundle_name" ]]; then
    log_error "Could not determine top-level bundle directory from archive"
    return 1
  fi
  if ((has_metadata == 0)); then
    log_error "Archive is missing expected ${bundle_name}/metadata.json"
    return 1
  fi

  printf '%s' "$bundle_name"
}

run_collector_stream() {
  local mode="$1"
  local collector_script="$2"
  local ssh_dest="$3"
  local ssh_port="$4"
  local ssh_identity="$5"
  local ssh_config="$6"
  shift 6
  local -a collector_args=("$@")

  if [[ "$mode" == "local" ]]; then
    bash "$collector_script" "${collector_args[@]}"
    return $?
  fi

  local remote_cmd="bash -s"
  if ((${#collector_args[@]} > 0)); then
    remote_cmd+=" --"
    local arg quoted_arg
    for arg in "${collector_args[@]}"; do
      printf -v quoted_arg '%q' "$arg"
      remote_cmd+=" ${quoted_arg}"
    done
  fi

  local -a ssh_cmd=(ssh -T)
  if [[ -n "$ssh_config" ]]; then
    ssh_cmd+=(-F "$ssh_config")
  fi
  if [[ -n "$ssh_port" ]]; then
    ssh_cmd+=(-p "$ssh_port")
  fi
  if [[ -n "$ssh_identity" ]]; then
    ssh_cmd+=(-i "$ssh_identity")
  fi
  local opt
  if ((${#OPT_SSH_OPTIONS[@]} > 0)); then
    for opt in "${OPT_SSH_OPTIONS[@]}"; do
      ssh_cmd+=(-o "$opt")
    done
  fi
  ssh_cmd+=(-- "$ssh_dest" "$remote_cmd")

  "${ssh_cmd[@]}" <"$collector_script"
}

main() {
  parse_args "$@"

  local mode="$OPT_MODE"
  if [[ -z "$mode" && -n "${INVENTORY_MODE:-}" ]]; then
    mode="${INVENTORY_MODE,,}"
  fi
  case "$mode" in
    local | remote) ;;
    "")
      log_error "Specify --local or --remote (or set INVENTORY_MODE=local|remote)"
      exit 2
      ;;
    *)
      log_error "Invalid mode '${mode}'; expected 'local' or 'remote'"
      exit 2
      ;;
  esac

  local ssh_target=""
  local ssh_host=""
  local ssh_user=""
  local ssh_port=""
  local ssh_identity=""
  local ssh_config=""
  local ssh_dest=""

  if [[ "$mode" == "local" ]]; then
    if [[ -n "$OPT_SSH_TARGET" || -n "$OPT_SSH_HOST" || -n "$OPT_SSH_USER" || -n "$OPT_SSH_PORT" || -n "$OPT_SSH_IDENTITY" || -n "$OPT_SSH_CONFIG" || ${#OPT_SSH_OPTIONS[@]} -gt 0 ]]; then
      log_error "SSH options cannot be used with --local"
      exit 2
    fi
  else
    if [[ -n "$OPT_SYSROOT" ]]; then
      log_error "--sysroot is only supported in --local mode"
      exit 2
    fi

    ssh_target="${OPT_SSH_TARGET:-${INVENTORY_SSH_TARGET:-}}"
    if [[ -n "$ssh_target" ]]; then
      if [[ "$ssh_target" == *"@"* ]]; then
        ssh_user="${ssh_target%@*}"
        ssh_host="${ssh_target#*@}"
        if [[ -z "$ssh_user" || -z "$ssh_host" ]]; then
          log_error "Invalid SSH target '${ssh_target}'; expected USER@HOST or HOST"
          exit 2
        fi
      else
        ssh_host="$ssh_target"
      fi
    fi

    if [[ -n "$OPT_SSH_HOST" ]]; then
      ssh_host="$OPT_SSH_HOST"
    elif [[ -z "$ssh_host" && -n "${INVENTORY_SSH_HOST:-}" ]]; then
      ssh_host="$INVENTORY_SSH_HOST"
    fi

    if [[ -n "$OPT_SSH_USER" ]]; then
      ssh_user="$OPT_SSH_USER"
    elif [[ -z "$ssh_user" && -n "${INVENTORY_SSH_USER:-}" ]]; then
      ssh_user="$INVENTORY_SSH_USER"
    fi

    ssh_port="${OPT_SSH_PORT:-${INVENTORY_SSH_PORT:-}}"
    ssh_identity="${OPT_SSH_IDENTITY:-${INVENTORY_SSH_IDENTITY:-}}"
    ssh_config="${OPT_SSH_CONFIG:-${INVENTORY_SSH_CONFIG:-}}"

    if [[ -z "$ssh_host" ]]; then
      log_error "Remote mode requires a target via --remote USER@HOST, --ssh-host, INVENTORY_SSH_TARGET, or INVENTORY_SSH_HOST"
      exit 2
    fi
    validate_ssh_token "SSH host" "$ssh_host"
    if [[ -n "$ssh_user" ]]; then
      validate_ssh_token "SSH user" "$ssh_user"
      ssh_dest="${ssh_user}@${ssh_host}"
    else
      ssh_dest="$ssh_host"
    fi

    if [[ -n "$ssh_port" ]]; then
      if [[ ! "$ssh_port" =~ ^[1-9][0-9]*$ ]] || ((ssh_port < 1 || ssh_port > 65535)); then
        log_error "Invalid SSH port '${ssh_port}'; expected integer 1-65535"
        exit 2
      fi
    fi
    if [[ -n "$ssh_identity" ]]; then
      if [[ ! -f "$ssh_identity" || ! -r "$ssh_identity" ]]; then
        log_error "SSH identity file not found or unreadable: $ssh_identity"
        exit 2
      fi
    fi
    if [[ -n "$ssh_config" ]]; then
      if [[ ! -f "$ssh_config" || ! -r "$ssh_config" ]]; then
        log_error "SSH config file not found or unreadable: $ssh_config"
        exit 2
      fi
    fi
    if ! command -v ssh >/dev/null 2>&1; then
      log_error "Required command not found for remote mode: ssh"
      exit 1
    fi
  fi

  local output_dest="$OPT_OUTPUT"
  if [[ -z "$output_dest" ]]; then
    if [[ -n "${INVENTORY_OUTPUT:-}" ]]; then
      output_dest="$INVENTORY_OUTPUT"
    elif [[ -n "${INVENTORY_OUTPUT_DIR:-}" ]]; then
      output_dest="$INVENTORY_OUTPUT_DIR"
    fi
  fi

  local stream_to_stdout=0
  if ((OPT_STDOUT == 1)) || [[ "$output_dest" == "-" ]]; then
    if ((OPT_STDOUT == 1)) && [[ -n "$OPT_OUTPUT" && "$OPT_OUTPUT" != "-" ]]; then
      log_error "Specify either --stdout or --output DIR, not both"
      exit 2
    fi
    stream_to_stdout=1
  elif [[ -z "$output_dest" ]]; then
    if [[ -t 1 ]]; then
      log_error "Specify --output DIR (or set INVENTORY_OUTPUT), or redirect stdout / pass --stdout"
      exit 2
    fi
    stream_to_stdout=1
  fi

  local extract_enabled="true"
  if [[ -n "$OPT_EXTRACT" ]]; then
    extract_enabled="$OPT_EXTRACT"
  elif [[ -n "${INVENTORY_EXTRACT:-}" ]]; then
    if ! extract_enabled="$(parse_bool "$INVENTORY_EXTRACT")"; then
      log_error "Invalid INVENTORY_EXTRACT value '${INVENTORY_EXTRACT}'; expected true or false"
      exit 2
    fi
  fi

  local collector_script script_dir
  collector_script="$(resolve_collector_script)"
  script_dir="$(dirname -- "$collector_script")"

  local revision="${OPT_REVISION:-${INVENTORY_REVISION:-}}"
  if [[ -z "$revision" ]]; then
    revision="$(detect_git_revision "$script_dir")"
  fi

  local tmp_dir="${OPT_TMP_DIR:-${INVENTORY_TMP_DIR:-}}"

  local -a collector_args=()
  if [[ -n "$revision" ]]; then
    collector_args+=(--revision "$revision")
  fi
  if [[ -n "$tmp_dir" ]]; then
    collector_args+=(--tmp-dir "$tmp_dir")
  fi
  if [[ -n "$OPT_SYSROOT" ]]; then
    collector_args+=(--sysroot "$OPT_SYSROOT")
  fi

  if ((stream_to_stdout == 1)); then
    if [[ -t 1 ]]; then
      log_error "Refusing to write tar archive to a terminal. Redirect stdout to a file or pipe, or use --output DIR."
      exit 1
    fi
    if [[ "$mode" == "remote" ]]; then
      log_info "Streaming remote inventory capture from ${ssh_dest} to stdout"
    else
      log_info "Streaming local inventory capture to stdout"
    fi
    run_collector_stream "$mode" "$collector_script" "$ssh_dest" "$ssh_port" "$ssh_identity" "$ssh_config" "${collector_args[@]}"
    return $?
  fi

  local cmd
  for cmd in mkdir mktemp mv rm tar; do
    if ! command -v "$cmd" >/dev/null 2>&1; then
      log_error "Required command not found: $cmd"
      exit 1
    fi
  done

  if [[ -e "$output_dest" && ! -d "$output_dest" ]]; then
    log_error "Output path exists and is not a directory: $output_dest"
    exit 2
  fi

  if is_inside_git_repo "$script_dir" "$output_dest"; then
    log_warn "Output directory appears to be inside the public Hearthworks repository (${output_dest}); store real host inventories in a separate private location"
  fi

  umask 077
  trap cleanup EXIT
  trap 'on_signal INT' INT
  trap 'on_signal TERM' TERM
  trap 'on_signal HUP' HUP

  mkdir -p -- "$output_dest"
  if [[ ! -w "$output_dest" ]]; then
    log_error "Output directory is not writable: $output_dest"
    exit 1
  fi

  if ! PART_ARCHIVE="$(mktemp "${output_dest%/}/.inventory-capture.XXXXXX.tar.part")"; then
    log_error "Failed to create partial archive file in ${output_dest}"
    exit 1
  fi

  if [[ "$mode" == "remote" ]]; then
    log_info "Capturing remote inventory from ${ssh_dest} into ${output_dest}"
  else
    log_info "Capturing local inventory into ${output_dest}"
  fi

  if ! run_collector_stream "$mode" "$collector_script" "$ssh_dest" "$ssh_port" "$ssh_identity" "$ssh_config" "${collector_args[@]}" >"$PART_ARCHIVE"; then
    log_error "Inventory capture failed; removing incomplete archive"
    exit 1
  fi

  if [[ ! -s "$PART_ARCHIVE" ]]; then
    log_error "Captured archive is empty; removing incomplete archive"
    exit 1
  fi

  LIST_FILE="${PART_ARCHIVE}.list"
  local bundle_name=""
  if ! bundle_name="$(validate_tar_and_get_bundle_name "$PART_ARCHIVE" "$LIST_FILE")"; then
    exit 1
  fi
  rm -f -- "$LIST_FILE"
  LIST_FILE=""

  local final_archive="${output_dest%/}/${bundle_name}.tar"
  local final_bundle_dir="${output_dest%/}/${bundle_name}"

  if [[ -e "$final_archive" ]]; then
    log_error "Refusing to overwrite existing archive: $final_archive"
    exit 1
  fi
  if [[ "$extract_enabled" == "true" && -e "$final_bundle_dir" ]]; then
    log_error "Refusing to overwrite existing extracted directory: $final_bundle_dir"
    exit 1
  fi

  mv -- "$PART_ARCHIVE" "$final_archive"
  PART_ARCHIVE=""
  log_info "Validated archive saved: ${final_archive}"

  if [[ "$extract_enabled" == "true" ]]; then
    if ! EXTRACT_TMP="$(mktemp -d "${output_dest%/}/.inventory-extract.XXXXXX")"; then
      log_error "Failed to create temporary extraction directory in ${output_dest}"
      exit 1
    fi

    if ! tar -xf "$final_archive" -C "$EXTRACT_TMP"; then
      log_error "Failed to extract archive: $final_archive"
      exit 1
    fi

    local staged_bundle="${EXTRACT_TMP}/${bundle_name}"
    if [[ ! -d "$staged_bundle" || ! -f "${staged_bundle}/metadata.json" ]]; then
      log_error "Extracted archive is missing expected bundle directory: ${bundle_name}"
      exit 1
    fi

    if [[ -f "${staged_bundle}/SHA256SUMS" ]]; then
      if command -v sha256sum >/dev/null 2>&1; then
        if ! (cd -- "$staged_bundle" && sha256sum -c SHA256SUMS >/dev/null); then
          log_error "SHA256SUMS verification failed for extracted bundle"
          exit 1
        fi
        log_info "Verified SHA256SUMS checksums"
      else
        log_warn "sha256sum not found; skipped SHA256SUMS verification"
      fi
    fi

    mv -- "$staged_bundle" "$final_bundle_dir"
    rmdir -- "$EXTRACT_TMP" 2>/dev/null || rm -rf -- "$EXTRACT_TMP"
    EXTRACT_TMP=""
    log_info "Extracted inventory bundle: ${final_bundle_dir}"
  fi
}

main "$@"
