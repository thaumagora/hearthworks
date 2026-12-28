#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd -- "${SCRIPT_DIR}/../.." && pwd)"

OPT_MODE="release"
OPT_OUTPUT_DIR="${SCRIPT_DIR}/dist"

log_info() {
  printf '[build] %s\n' "$*" >&2
}

log_error() {
  printf '[build] ERROR: %s\n' "$*" >&2
}

usage() {
  cat <<'EOF'
Usage: build.sh [--release | --dev] [--output-dir DIR]

Build a repeatable Linux AMD64 static binary of hearthworks-image with
CGO disabled, trimmed paths, embedded VCS provenance, and SHA256SUMS.

Options:
  --release         Build a trusted operational binary (default; requires a
                    clean Git working tree and valid 40- or 64-char HEAD hash)
  --dev             Allow dirty or unstamped local development builds
                    (explicitly marked trusted_build=false)
  --output-dir DIR  Output directory for binary and SHA256SUMS
                    (default: baremetal/imaging/dist)
  -h, --help        Show this help message
EOF
}

is_valid_commit_hash() {
  local val="$1"
  [[ "$val" =~ ^([0-9a-fA-F]{40}|[0-9a-fA-F]{64})$ ]]
}

parse_args() {
  local mode_set=0
  while (($# > 0)); do
    case "$1" in
      -h | --help)
        usage
        exit 0
        ;;
      --release)
        if ((mode_set == 1)); then
          log_error "Specify only one of --release or --dev"
          exit 2
        fi
        OPT_MODE="release"
        mode_set=1
        shift
        ;;
      --dev)
        if ((mode_set == 1)); then
          log_error "Specify only one of --release or --dev"
          exit 2
        fi
        OPT_MODE="dev"
        mode_set=1
        shift
        ;;
      --output-dir)
        if (($# < 2)) || [[ -z "$2" || "$2" == -* ]]; then
          log_error "--output-dir requires a directory path"
          exit 2
        fi
        OPT_OUTPUT_DIR="$2"
        shift 2
        ;;
      *)
        log_error "Unknown argument: $1 (see --help)"
        exit 2
        ;;
    esac
  done
}

main() {
  parse_args "$@"

  local cmd
  for cmd in go sha256sum; do
    if ! command -v "$cmd" >/dev/null 2>&1; then
      log_error "Required command not found: $cmd"
      exit 1
    fi
  done

  local rev=""
  local dirty="true"
  if command -v git >/dev/null 2>&1 && git -C "$REPO_ROOT" rev-parse --is-inside-work-tree >/dev/null 2>&1; then
    rev="$(git -C "$REPO_ROOT" rev-parse HEAD 2>/dev/null || true)"
    local status_out=""
    status_out="$(git -C "$REPO_ROOT" status --porcelain 2>/dev/null || true)"
    if [[ -z "$status_out" ]]; then
      dirty="false"
    else
      dirty="true"
    fi
  fi

  if [[ "$OPT_MODE" == "release" ]]; then
    if ! is_valid_commit_hash "$rev"; then
      log_error "Release build requires a valid 40- or 64-character Git HEAD revision (got: '${rev:-none}')"
      exit 1
    fi
    if [[ "$dirty" != "false" ]]; then
      log_error "Release build requires a clean Git working tree (uncommitted changes detected); commit changes or use --dev"
      exit 1
    fi
  else
    if ! is_valid_commit_hash "$rev"; then
      rev=""
    fi
  fi

  mkdir -p -- "$OPT_OUTPUT_DIR"
  local bin_path="${OPT_OUTPUT_DIR%/}/hearthworks-image"
  local pkg="hearthworks/baremetal/imaging/internal/buildinfo"
  local ldflags="-s -w -buildid= -X ${pkg}.vcsRevision=${rev} -X ${pkg}.vcsDirty=${dirty} -X ${pkg}.buildMode=${OPT_MODE}"

  log_info "Building Linux AMD64 binary (mode=${OPT_MODE}, revision=${rev:-unstamped}, dirty=${dirty})"
  (
    cd -- "$SCRIPT_DIR"
    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
      go build -trimpath -buildvcs=false -ldflags "$ldflags" \
      -o "$bin_path" ./cmd/hearthworks-image
  )

  (
    cd -- "$OPT_OUTPUT_DIR"
    sha256sum -- hearthworks-image >SHA256SUMS
  )

  log_info "Built binary: ${bin_path}"
  log_info "Checksums:    ${OPT_OUTPUT_DIR%/}/SHA256SUMS"
}

main "$@"
