#!/usr/bin/env bats

setup() {
  wrapper="$(cd "$BATS_TEST_DIRNAME/../../inventory" && pwd)/capture-inventory.sh"
  work_dir="$BATS_TEST_TMPDIR/work"
  fixture_root="$work_dir/sysroot"
  mock_bin="$work_dir/bin"
  stage_parent="$work_dir/tmp"
  out_dir="$work_dir/out"
  ssh_log="$work_dir/ssh.log"
  stderr_file="$work_dir/stderr.log"

  mkdir -p "$fixture_root" "$mock_bin" "$stage_parent" "$out_dir"
  create_minimal_sysroot "$fixture_root"
  create_mock_bin "$mock_bin"

  # Clear ambient INVENTORY_* variables for test isolation.
  unset INVENTORY_MODE INVENTORY_SSH_TARGET INVENTORY_SSH_HOST INVENTORY_SSH_USER \
    INVENTORY_SSH_PORT INVENTORY_SSH_IDENTITY INVENTORY_SSH_CONFIG \
    INVENTORY_OUTPUT INVENTORY_OUTPUT_DIR INVENTORY_EXTRACT \
    INVENTORY_REVISION INVENTORY_TMP_DIR
}

link_host_cmd() {
  local cmd="$1"
  local target
  target="$(command -v "$cmd")"
  ln -s "$target" "$mock_bin/$cmd"
}

create_minimal_sysroot() {
  local root="$1"
  mkdir -p "$root/etc" "$root/proc/self" "$root/sys/firmware/efi" "$root/sys/block" "$root/sys/bus/pci/devices" "$root/dev/disk/by-id"
  printf 'PRETTY_NAME="Debian GNU/Linux 13 (trixie)"\n' >"$root/etc/os-release"
  printf '13.0\n' >"$root/etc/debian_version"
  printf 'nameserver 192.0.2.53\n' >"$root/etc/resolv.conf"
  printf '64\n' >"$root/sys/firmware/efi/fw_platform_size"
  printf '100.00 200.00\n' >"$root/proc/uptime"
  printf 'Linux version 6.12.0-test\n' >"$root/proc/version"
  printf 'ext4 100 1 - Live 0x0\n' >"$root/proc/modules"
  printf 'processor\t: 0\n' >"$root/proc/cpuinfo"
  printf 'MemTotal: 1024 kB\n' >"$root/proc/meminfo"
  printf 'major minor #blocks name\n' >"$root/proc/partitions"
  printf '1 1 1:1 / / rw - ext4 /dev/vda1 rw\n' >"$root/proc/self/mountinfo"
  printf 'Filename\tType\tSize\tUsed\tPriority\n' >"$root/proc/swaps"
}

create_mock_bin() {
  local bin="$1"
  local cmd
  for cmd in bash date mkdir mktemp mv rm rmdir tar cat dirname basename readlink stat sha256sum id git; do
    link_host_cmd "$cmd"
  done

  cat >"$bin/hostname" <<'EOF'
#!/usr/bin/env bash
printf 'testhost\n'
EOF
  cat >"$bin/uname" <<'EOF'
#!/usr/bin/env bash
printf 'Linux testhost 6.12.0-test x86_64 GNU/Linux\n'
EOF
  cat >"$bin/lscpu" <<'EOF'
#!/usr/bin/env bash
printf '{"lscpu":[]}\n'
EOF
  cat >"$bin/free" <<'EOF'
#!/usr/bin/env bash
printf 'Mem: 1048576\n'
EOF
  cat >"$bin/lsblk" <<'EOF'
#!/usr/bin/env bash
printf '{"blockdevices":[]}\n'
EOF
  cat >"$bin/findmnt" <<'EOF'
#!/usr/bin/env bash
printf '{"filesystems":[]}\n'
EOF
  cat >"$bin/df" <<'EOF'
#!/usr/bin/env bash
printf 'Filesystem Type 1B-blocks Used Available Capacity Mounted on\n'
EOF
  cat >"$bin/lspci" <<'EOF'
#!/usr/bin/env bash
printf '00:00.0 Host bridge [0600]: Example [8086:0000]\n'
EOF
  cat >"$bin/ip" <<'EOF'
#!/usr/bin/env bash
printf '[]\n'
EOF
  cat >"$bin/dpkg-query" <<'EOF'
#!/usr/bin/env bash
printf 'bash\tamd64\t5.2.37-1\tinstall ok installed\t\n'
EOF

  # Mock ssh: logs all arguments to MOCK_SSH_LOG, verifies bash -s remote
  # command, and executes the streamed collector script on stdin against
  # MOCK_FIXTURE_ROOT.
  cat >"$bin/ssh" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
if [[ -n "${MOCK_SSH_LOG:-}" ]]; then
  printf '%s\n' "$@" >"$MOCK_SSH_LOG"
fi
if [[ -n "${MOCK_SSH_FAIL_CODE:-}" ]]; then
  printf 'ssh: simulated connection failure\n' >&2
  exit "$MOCK_SSH_FAIL_CODE"
fi
if [[ -n "${MOCK_SSH_RAW_OUTPUT:-}" ]]; then
  cat -- "$MOCK_SSH_RAW_OUTPUT"
  exit 0
fi

# Extract the final remote command argument.
remote_cmd="${*: -1}"
if [[ "$remote_cmd" != bash\ -s* ]]; then
  printf 'mock ssh expected bash -s command, got: %s\n' "$remote_cmd" >&2
  exit 99
fi

# Parse --revision value if passed in remote_cmd.
rev_arg=()
if [[ "$remote_cmd" =~ --revision[[:space:]]+([^[:space:]]+) ]]; then
  rev_val="${BASH_REMATCH[1]}"
  rev_arg=(--revision "$rev_val")
fi

exec bash -s -- "${rev_arg[@]}" --sysroot "$MOCK_FIXTURE_ROOT" --tmp-dir "$MOCK_STAGE_PARENT"
EOF

  chmod +x \
    "$bin/hostname" \
    "$bin/uname" \
    "$bin/lscpu" \
    "$bin/free" \
    "$bin/lsblk" \
    "$bin/findmnt" \
    "$bin/df" \
    "$bin/lspci" \
    "$bin/ip" \
    "$bin/dpkg-query" \
    "$bin/ssh"
}

@test "local capture validates archive, saves tar, extracts bundle, verifies SHA256SUMS, and leaves no temp files" {
  local rc=0
  PATH="$mock_bin" \
    "$wrapper" --local --output "$out_dir" --sysroot "$fixture_root" --tmp-dir "$stage_parent" \
    --revision "rev12345" 2>"$stderr_file" || rc=$?

  [ "$rc" -eq 0 ]
  grep -q 'Validated archive saved:' "$stderr_file"
  grep -q 'Verified SHA256SUMS checksums' "$stderr_file"
  grep -q 'Extracted inventory bundle:' "$stderr_file"

  local tars=("$out_dir"/*.tar)
  [ "${#tars[@]}" -eq 1 ]
  local bundle_name
  bundle_name="$(basename "${tars[0]}" .tar)"
  [[ "$bundle_name" == testhost-* ]]

  [ -d "$out_dir/$bundle_name" ]
  [ -f "$out_dir/$bundle_name/metadata.json" ]
  [ -f "$out_dir/$bundle_name/SHA256SUMS" ]
  grep -q '"revision": "rev12345"' "$out_dir/$bundle_name/metadata.json"
  grep -q '"status": "complete"' "$out_dir/$bundle_name/metadata.json"

  # Ensure no leftover hidden .part, .list, or .inventory-extract dirs.
  [ -z "$(find "$out_dir" -maxdepth 1 -name '.inventory-*')" ]
  [ -z "$(ls -A "$stage_parent")" ]
}

@test "local capture with --no-extract saves validated tar without extracting" {
  local rc=0
  PATH="$mock_bin" \
    "$wrapper" --local --output "$out_dir" --no-extract --sysroot "$fixture_root" --tmp-dir "$stage_parent" \
    2>"$stderr_file" || rc=$?

  [ "$rc" -eq 0 ]
  local tars=("$out_dir"/*.tar)
  [ "${#tars[@]}" -eq 1 ]
  local bundle_name
  bundle_name="$(basename "${tars[0]}" .tar)"
  [ ! -e "$out_dir/$bundle_name" ]
  tar -tf "${tars[0]}" >/dev/null
}

@test "local capture with --stdout or --output - streams valid tar to stdout" {
  local archive="$work_dir/streamed.tar"
  local rc=0
  PATH="$mock_bin" \
    "$wrapper" --local --stdout --sysroot "$fixture_root" --tmp-dir "$stage_parent" \
    >"$archive" 2>"$stderr_file" || rc=$?

  [ "$rc" -eq 0 ]
  [ -s "$archive" ]
  tar -tf "$archive" | grep -q '/metadata.json$'

  local archive2="$work_dir/streamed2.tar"
  rc=0
  PATH="$mock_bin" \
    "$wrapper" --local --output - --sysroot "$fixture_root" --tmp-dir "$stage_parent" \
    >"$archive2" 2>"$stderr_file" || rc=$?

  [ "$rc" -eq 0 ]
  [ -s "$archive2" ]
  tar -tf "$archive2" | grep -q '/metadata.json$'
}

@test "remote capture via --remote user@host streams collector in one SSH session and extracts into --output" {
  local rc=0
  PATH="$mock_bin" \
    MOCK_SSH_LOG="$ssh_log" \
    MOCK_FIXTURE_ROOT="$fixture_root" \
    MOCK_STAGE_PARENT="$stage_parent" \
    "$wrapper" --remote admin@192.0.2.10 --output "$out_dir" --revision "deadbeef" \
    2>"$stderr_file" || rc=$?

  [ "$rc" -eq 0 ]
  grep -qx -- '-T' "$ssh_log"
  grep -qx -- 'admin@192.0.2.10' "$ssh_log"
  grep -q -- 'bash -s -- --revision deadbeef' "$ssh_log"

  local tars=("$out_dir"/*.tar)
  [ "${#tars[@]}" -eq 1 ]
  local bundle_name
  bundle_name="$(basename "${tars[0]}" .tar)"
  [ -f "$out_dir/$bundle_name/metadata.json" ]
  grep -q '"revision": "deadbeef"' "$out_dir/$bundle_name/metadata.json"
  grep -q '"status": "complete"' "$out_dir/$bundle_name/metadata.json"
}

@test "remote capture accepts all SSH identifiers and output path via environment variables" {
  local fake_key="$work_dir/id_ed25519"
  local fake_cfg="$work_dir/ssh_config"
  : >"$fake_key"
  : >"$fake_cfg"

  local rc=0
  PATH="$mock_bin" \
    MOCK_SSH_LOG="$ssh_log" \
    MOCK_FIXTURE_ROOT="$fixture_root" \
    MOCK_STAGE_PARENT="$stage_parent" \
    INVENTORY_MODE="remote" \
    INVENTORY_SSH_HOST="192.0.2.25" \
    INVENTORY_SSH_USER="ops" \
    INVENTORY_SSH_PORT="2222" \
    INVENTORY_SSH_IDENTITY="$fake_key" \
    INVENTORY_SSH_CONFIG="$fake_cfg" \
    INVENTORY_OUTPUT="$out_dir" \
    INVENTORY_REVISION="envrev999" \
    "$wrapper" 2>"$stderr_file" || rc=$?

  [ "$rc" -eq 0 ]
  grep -qx -- '-T' "$ssh_log"
  grep -qx -- '-F' "$ssh_log"
  grep -qx -- "$fake_cfg" "$ssh_log"
  grep -qx -- '-p' "$ssh_log"
  grep -qx -- '2222' "$ssh_log"
  grep -qx -- '-i' "$ssh_log"
  grep -qx -- "$fake_key" "$ssh_log"
  grep -qx -- 'ops@192.0.2.25' "$ssh_log"

  local tars=("$out_dir"/*.tar)
  [ "${#tars[@]}" -eq 1 ]
  local bundle_name
  bundle_name="$(basename "${tars[0]}" .tar)"
  grep -q '"revision": "envrev999"' "$out_dir/$bundle_name/metadata.json"
}

@test "CLI SSH arguments take precedence over environment variables" {
  local rc=0
  PATH="$mock_bin" \
    MOCK_SSH_LOG="$ssh_log" \
    MOCK_FIXTURE_ROOT="$fixture_root" \
    MOCK_STAGE_PARENT="$stage_parent" \
    INVENTORY_MODE="local" \
    INVENTORY_SSH_HOST="192.0.2.10" \
    INVENTORY_SSH_USER="envuser" \
    INVENTORY_SSH_PORT="2222" \
    INVENTORY_EXTRACT="false" \
    "$wrapper" --remote cliuser@192.0.2.99 --ssh-port 2200 --ssh-option ConnectTimeout=5 --output "$out_dir" \
    2>"$stderr_file" || rc=$?

  [ "$rc" -eq 0 ]
  grep -qx -- 'cliuser@192.0.2.99' "$ssh_log"
  grep -qx -- '2200' "$ssh_log"
  grep -qx -- '-o' "$ssh_log"
  grep -qx -- 'ConnectTimeout=5' "$ssh_log"
  ! grep -qx -- 'envuser@192.0.2.10' "$ssh_log"

  # INVENTORY_EXTRACT=false was not overridden on CLI, so tar was not extracted.
  local tars=("$out_dir"/*.tar)
  [ "${#tars[@]}" -eq 1 ]
  local bundle_name
  bundle_name="$(basename "${tars[0]}" .tar)"
  [ ! -e "$out_dir/$bundle_name" ]
}

@test "remote mode supports --remote without argument when INVENTORY_SSH_TARGET is set" {
  local rc=0
  PATH="$mock_bin" \
    MOCK_SSH_LOG="$ssh_log" \
    MOCK_FIXTURE_ROOT="$fixture_root" \
    MOCK_STAGE_PARENT="$stage_parent" \
    INVENTORY_SSH_TARGET="deploy@192.0.2.44" \
    "$wrapper" --remote --output "$out_dir" 2>"$stderr_file" || rc=$?

  [ "$rc" -eq 0 ]
  grep -qx -- 'deploy@192.0.2.44' "$ssh_log"
}

@test "refuses to overwrite existing archive or extracted bundle directory" {
  # Build a deterministic fake tar archive with fixed bundle name.
  local fake_src="$work_dir/fake_src"
  local fake_tar="$work_dir/fixed.tar"
  mkdir -p "$fake_src/fixedhost-20261225T000000Z"
  printf '{"status":"complete"}\n' >"$fake_src/fixedhost-20261225T000000Z/metadata.json"
  tar -C "$fake_src" -cf "$fake_tar" fixedhost-20261225T000000Z

  # First capture succeeds.
  local rc=0
  PATH="$mock_bin" MOCK_SSH_RAW_OUTPUT="$fake_tar" \
    "$wrapper" --remote admin@192.0.2.10 --output "$out_dir" 2>"$stderr_file" || rc=$?
  [ "$rc" -eq 0 ]
  [ -f "$out_dir/fixedhost-20261225T000000Z.tar" ]
  [ -d "$out_dir/fixedhost-20261225T000000Z" ]

  # Second capture with same bundle name must refuse and clean up .part.
  rc=0
  PATH="$mock_bin" MOCK_SSH_RAW_OUTPUT="$fake_tar" \
    "$wrapper" --remote admin@192.0.2.10 --output "$out_dir" 2>"$stderr_file" || rc=$?
  [ "$rc" -ne 0 ]
  grep -q 'Refusing to overwrite existing archive' "$stderr_file"
  [ -z "$(find "$out_dir" -maxdepth 1 -name '.inventory-*')" ]
}

@test "rejects corrupt tar stream, path traversal archive, and bad SHA256SUMS without publishing" {
  # 1. Corrupt tar stream.
  local bad_tar="$work_dir/corrupt.tar"
  printf 'not a valid tar archive\n' >"$bad_tar"
  local rc=0
  PATH="$mock_bin" MOCK_SSH_RAW_OUTPUT="$bad_tar" \
    "$wrapper" --remote admin@192.0.2.10 --output "$out_dir" 2>"$stderr_file" || rc=$?
  [ "$rc" -ne 0 ]
  grep -q 'Archive integrity check failed' "$stderr_file"
  [ -z "$(ls -A "$out_dir")" ]

  # 2. Archive with parent-directory traversal entry.
  local evil_tar="$work_dir/evil.tar"
  python3 - "$evil_tar" <<'PY'
import io, sys, tarfile
with tarfile.open(sys.argv[1], "w") as tf:
    info = tarfile.TarInfo("../escape.txt")
    data = b"nope\n"
    info.size = len(data)
    tf.addfile(info, io.BytesIO(data))
PY
  rc=0
  PATH="$mock_bin" MOCK_SSH_RAW_OUTPUT="$evil_tar" \
    "$wrapper" --remote admin@192.0.2.10 --output "$out_dir" 2>"$stderr_file" || rc=$?
  [ "$rc" -ne 0 ]
  grep -q 'parent-directory traversal' "$stderr_file"
  [ -z "$(ls -A "$out_dir")" ]

  # 3. Archive with mismatched SHA256SUMS.
  local badsum_src="$work_dir/badsum_src"
  local badsum_tar="$work_dir/badsum.tar"
  mkdir -p "$badsum_src/badsum-20261225T000000Z"
  printf '{"status":"complete"}\n' >"$badsum_src/badsum-20261225T000000Z/metadata.json"
  printf '0000000000000000000000000000000000000000000000000000000000000000  metadata.json\n' \
    >"$badsum_src/badsum-20261225T000000Z/SHA256SUMS"
  tar -C "$badsum_src" -cf "$badsum_tar" badsum-20261225T000000Z

  rc=0
  PATH="$mock_bin" MOCK_SSH_RAW_OUTPUT="$badsum_tar" \
    "$wrapper" --remote admin@192.0.2.10 --output "$out_dir" 2>"$stderr_file" || rc=$?
  [ "$rc" -ne 0 ]
  grep -q 'SHA256SUMS verification failed' "$stderr_file"
  [ ! -e "$out_dir/badsum-20261225T000000Z" ]
  [ -z "$(find "$out_dir" -maxdepth 1 -name '.inventory-*')" ]
}

@test "failing ssh command removes partial archive and exits non-zero" {
  local rc=0
  PATH="$mock_bin" MOCK_SSH_FAIL_CODE=255 \
    "$wrapper" --remote admin@192.0.2.10 --output "$out_dir" 2>"$stderr_file" || rc=$?

  [ "$rc" -ne 0 ]
  grep -q 'Inventory capture failed' "$stderr_file"
  [ -z "$(ls -A "$out_dir")" ]
}

@test "refuses invalid flags, contradictory modes, bad ports, and SSH option injection" {
  local rc=0
  PATH="$mock_bin" "$wrapper" --output "$out_dir" 2>"$stderr_file" || rc=$?
  [ "$rc" -eq 2 ]
  grep -q 'Specify --local or --remote' "$stderr_file"

  rc=0
  PATH="$mock_bin" "$wrapper" --local --remote admin@192.0.2.10 --output "$out_dir" 2>"$stderr_file" || rc=$?
  [ "$rc" -eq 2 ]

  rc=0
  PATH="$mock_bin" "$wrapper" --local --ssh-host 192.0.2.10 --output "$out_dir" 2>"$stderr_file" || rc=$?
  [ "$rc" -eq 2 ]

  rc=0
  PATH="$mock_bin" "$wrapper" --remote --output "$out_dir" 2>"$stderr_file" || rc=$?
  [ "$rc" -eq 2 ]

  rc=0
  PATH="$mock_bin" "$wrapper" --remote --ssh-host -oProxyCommand=evil --output "$out_dir" 2>"$stderr_file" || rc=$?
  [ "$rc" -eq 2 ]

  rc=0
  PATH="$mock_bin" "$wrapper" --remote '@192.0.2.10' --output "$out_dir" 2>"$stderr_file" || rc=$?
  [ "$rc" -eq 2 ]

  rc=0
  PATH="$mock_bin" "$wrapper" --remote admin@192.0.2.10 --ssh-port 70000 --output "$out_dir" 2>"$stderr_file" || rc=$?
  [ "$rc" -eq 2 ]

  rc=0
  PATH="$mock_bin" "$wrapper" --remote admin@192.0.2.10 --ssh-identity "$work_dir/missing_key" --output "$out_dir" 2>"$stderr_file" || rc=$?
  [ "$rc" -eq 2 ]

  local not_a_dir="$work_dir/regular_file"
  : >"$not_a_dir"
  rc=0
  PATH="$mock_bin" "$wrapper" --local --output "$not_a_dir" 2>"$stderr_file" || rc=$?
  [ "$rc" -eq 2 ]
}

@test "help and version flags exit zero" {
  run "$wrapper" --help
  [ "$status" -eq 0 ]
  [[ "$output" == *"Usage: capture-inventory.sh"* ]]

  run "$wrapper" --version
  [ "$status" -eq 0 ]
  [[ "$output" == *"hearthworks-capture-inventory 0.1.0"* ]]
}
