#!/usr/bin/env bats

setup() {
  collector="$(cd "$BATS_TEST_DIRNAME/../../inventory" && pwd)/collect-host.sh"
  work_dir="$BATS_TEST_TMPDIR/work"
  fixture_root="$work_dir/sysroot"
  mock_bin="$work_dir/bin"
  stage_parent="$work_dir/tmp"
  extract_dir="$work_dir/extracted"
  archive_file="$work_dir/inventory.tar"
  stderr_file="$work_dir/stderr.log"

  mkdir -p "$fixture_root" "$mock_bin" "$stage_parent" "$extract_dir"
  create_fixture_sysroot "$fixture_root"
  create_mock_bin "$mock_bin"
}

teardown() {
  if [[ -e "$fixture_root/proc/modules" ]]; then
    chmod 644 "$fixture_root/proc/modules" || true
  fi
  if [[ -d "$fixture_root/dev/disk/by-id" ]]; then
    chmod 755 "$fixture_root/dev/disk/by-id" || true
  fi
}

link_host_cmd() {
  local cmd="$1"
  local target
  target="$(command -v "$cmd")"
  ln -s "$target" "$mock_bin/$cmd"
}

create_fixture_sysroot() {
  local root="$1"

  mkdir -p \
    "$root/etc/ssh" \
    "$root/proc/self" \
    "$root/sys/firmware/efi" \
    "$root/sys/block/nvme0n1/queue" \
    "$root/sys/block/nvme0n1/device" \
    "$root/sys/block/nvme0n1/nvme0n1p1" \
    "$root/sys/bus/pci/devices/0000:00:1f.6" \
    "$root/sys/bus/pci/drivers/e1000e" \
    "$root/dev/disk/by-id" \
    "$root/dev/disk/by-partuuid" \
    "$root/dev/disk/by-uuid"

  cat >"$root/etc/os-release" <<'EOF'
PRETTY_NAME="Debian GNU/Linux 13 (trixie)"
NAME="Debian GNU/Linux"
VERSION_ID="13"
ID=debian
EOF
  printf '13.0\n' >"$root/etc/debian_version"
  printf 'nameserver 192.0.2.53\n' >"$root/etc/resolv.conf"

  # Canary files containing secrets that must never be collected.
  printf 'root:FAKE_SHADOW_HASH_DO_NOT_COLLECT:19900:0:99999:7:::\n' >"$root/etc/shadow"
  printf '//192.0.2.20/share /mnt/share cifs username=u,password=FAKE_CIFS_SECRET_DO_NOT_COLLECT 0 0\n' >"$root/etc/fstab"
  printf 'FAKE_SSH_PRIVATE_KEY_DO_NOT_COLLECT\n' >"$root/etc/ssh/ssh_host_ed25519_key"

  printf '64\n' >"$root/sys/firmware/efi/fw_platform_size"
  printf '12345.67 45678.90\n' >"$root/proc/uptime"
  printf 'Linux version 6.12.0-test (debian-kernel@example.invalid)\n' >"$root/proc/version"
  printf 'ext4 100000 1 - Live 0x0000000000000000\n' >"$root/proc/modules"
  printf 'processor\t: 0\nmodel name\t: Example CPU @ 2.40GHz\n' >"$root/proc/cpuinfo"
  printf 'MemTotal:       16384000 kB\nMemAvailable:   12000000 kB\n' >"$root/proc/meminfo"
  printf 'major minor  #blocks  name\n\n 259        0  500107608 nvme0n1\n 259        1    1048576 nvme0n1p1\n' >"$root/proc/partitions"
  printf '29 1 259:2 / / rw,relatime - ext4 /dev/nvme0n1p2 rw\n' >"$root/proc/self/mountinfo"
  printf 'Filename\tType\tSize\tUsed\tPriority\n' >"$root/proc/swaps"

  # Fake block device nodes and stable udev symlinks.
  : >"$root/dev/nvme0n1"
  : >"$root/dev/nvme0n1p1"
  ln -s "../../nvme0n1" "$root/dev/disk/by-id/nvme-EXAMPLE_SSD_0001"
  ln -s "../../nvme0n1p1" "$root/dev/disk/by-partuuid/11111111-2222-3333-4444-555555555555"
  ln -s "../../nvme0n1p1" "$root/dev/disk/by-uuid/ABCD-1234"

  # Sysfs block device metadata (sizes in 512-byte sectors).
  printf '1000215216\n' >"$root/sys/block/nvme0n1/size"
  printf '0\n' >"$root/sys/block/nvme0n1/ro"
  printf '0\n' >"$root/sys/block/nvme0n1/removable"
  printf '512\n' >"$root/sys/block/nvme0n1/queue/logical_block_size"
  printf '4096\n' >"$root/sys/block/nvme0n1/queue/physical_block_size"
  printf 'EXAMPLE\n' >"$root/sys/block/nvme0n1/device/vendor"
  printf 'EXAMPLE_SSD\n' >"$root/sys/block/nvme0n1/device/model"

  printf '1\n' >"$root/sys/block/nvme0n1/nvme0n1p1/partition"
  printf '2048\n' >"$root/sys/block/nvme0n1/nvme0n1p1/start"
  printf '2097152\n' >"$root/sys/block/nvme0n1/nvme0n1p1/size"
  printf '0\n' >"$root/sys/block/nvme0n1/nvme0n1p1/ro"

  # Sysfs PCI device metadata.
  printf '0x8086\n' >"$root/sys/bus/pci/devices/0000:00:1f.6/vendor"
  printf '0x15b8\n' >"$root/sys/bus/pci/devices/0000:00:1f.6/device"
  printf '0x020000\n' >"$root/sys/bus/pci/devices/0000:00:1f.6/class"
  printf '0x17aa\n' >"$root/sys/bus/pci/devices/0000:00:1f.6/subsystem_vendor"
  printf '0x224f\n' >"$root/sys/bus/pci/devices/0000:00:1f.6/subsystem_device"
  ln -s "../../../bus/pci/drivers/e1000e" "$root/sys/bus/pci/devices/0000:00:1f.6/driver"
}

create_mock_bin() {
  local bin="$1"
  local cmd
  for cmd in bash date mkdir mktemp rm tar cat mv dirname readlink stat sha256sum id git; do
    link_host_cmd "$cmd"
  done

  cat >"$bin/hostname" <<'EOF'
#!/usr/bin/env bash
if [[ "${1:-}" == "-f" ]]; then
  printf 'lab01.example.invalid\n'
else
  printf 'lab01\n'
fi
EOF

  cat >"$bin/uname" <<'EOF'
#!/usr/bin/env bash
if [[ "${1:-}" == "-n" ]]; then
  printf 'lab01\n'
else
  printf 'Linux lab01 6.12.0-test #1 SMP x86_64 GNU/Linux\n'
fi
EOF

  cat >"$bin/lscpu" <<'EOF'
#!/usr/bin/env bash
if [[ "${1:-}" != "--json" ]]; then
  printf 'expected --json\n' >&2
  exit 2
fi
printf '{"lscpu":[{"field":"Architecture:","data":"x86_64"},{"field":"CPU(s):","data":"4"}]}\n'
EOF

  cat >"$bin/free" <<'EOF'
#!/usr/bin/env bash
if [[ "${1:-}" != "--bytes" ]]; then
  printf 'expected --bytes\n' >&2
  exit 2
fi
printf '               total        used        free\nMem:     16777216000  2147483648 14629732352\n'
EOF

  cat >"$bin/lsblk" <<'EOF'
#!/usr/bin/env bash
case " $* " in
  *" --json "* | *" -J "*) ;;
  *)
    printf 'expected --json\n' >&2
    exit 2
    ;;
esac
case " $* " in
  *" --bytes "* | *" -b "*) ;;
  *)
    printf 'expected --bytes\n' >&2
    exit 2
    ;;
esac
cat <<'JSON'
{
  "blockdevices": [
    {
      "name": "/dev/nvme0n1",
      "path": "/dev/nvme0n1",
      "type": "disk",
      "size": 512110190592,
      "model": "EXAMPLE_SSD",
      "serial": "EX0001",
      "wwn": "eui.0000000000000001",
      "pttype": "gpt",
      "ptuuid": "00000000-1111-2222-3333-444444444444",
      "children": [
        {
          "name": "/dev/nvme0n1p1",
          "path": "/dev/nvme0n1p1",
          "type": "part",
          "size": 1073741824,
          "fstype": "vfat",
          "uuid": "ABCD-1234",
          "partuuid": "11111111-2222-3333-4444-555555555555",
          "mountpoints": ["/boot/efi"]
        }
      ]
    }
  ]
}
JSON
EOF

  cat >"$bin/findmnt" <<'EOF'
#!/usr/bin/env bash
case " $* " in
  *" --json "*) ;;
  *)
    printf 'expected --json\n' >&2
    exit 2
    ;;
esac
case " $* " in
  *" --bytes "*) ;;
  *)
    printf 'expected --bytes\n' >&2
    exit 2
    ;;
esac
printf '{"filesystems":[{"target":"/","source":"/dev/nvme0n1p2","fstype":"ext4","size":68719476736,"used":4294967296,"avail":60129542144}]}\n'
EOF

  cat >"$bin/df" <<'EOF'
#!/usr/bin/env bash
printf 'Filesystem     Type 1B-blocks       Used  Available Capacity Mounted on\n'
printf '/dev/nvme0n1p2 ext4 68719476736 4294967296 60129542144       7%% /\n'
EOF

  cat >"$bin/lspci" <<'EOF'
#!/usr/bin/env bash
printf '00:1f.6 Ethernet controller [0200]: Intel Corporation Example NIC [8086:15b8]\n'
printf '\tKernel driver in use: e1000e\n'
EOF

  cat >"$bin/ip" <<'EOF'
#!/usr/bin/env bash
if [[ "${1:-}" != "-j" ]]; then
  printf 'expected -j\n' >&2
  exit 2
fi
case "$*" in
  *" link show"*)
    printf '[{"ifname":"eth0","operstate":"UP","address":"02:00:00:00:00:01"}]\n'
    ;;
  *" addr show"*)
    printf '[{"ifname":"eth0","addr_info":[{"family":"inet","local":"192.0.2.10","prefixlen":24}]}]\n'
    ;;
  *" -4 route show"*)
    printf '[{"dst":"default","gateway":"192.0.2.1","dev":"eth0"}]\n'
    ;;
  *" -6 route show"*)
    printf '[]\n'
    ;;
  *)
    printf 'unexpected ip args: %s\n' "$*" >&2
    exit 2
    ;;
esac
EOF

  cat >"$bin/dpkg-query" <<'EOF'
#!/usr/bin/env bash
printf 'bash\tamd64\t5.2.37-1\tinstall ok installed\t\n'
printf 'openssh-server\tamd64\t1:9.9p1-1\tinstall ok installed\topenssh\n'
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
    "$bin/dpkg-query"
}

validate_json_file() {
  local file="$1"
  if command -v python3 >/dev/null 2>&1; then
    python3 -m json.tool "$file" >/dev/null
  elif command -v jq >/dev/null 2>&1; then
    jq . "$file" >/dev/null
  fi
}

@test "successful collection produces valid archive, metadata, exact byte sizes, stable IDs, TSV packages, and cleans up" {
  local rc=0
  PATH="$mock_bin" ENV_SECRET_CANARY="FAKE_ENV_SECRET_DO_NOT_COLLECT" \
    "$collector" --sysroot "$fixture_root" --tmp-dir "$stage_parent" \
    >"$archive_file" 2>"$stderr_file" || rc=$?

  [ "$rc" -eq 0 ]
  [ -s "$archive_file" ]
  grep -q 'Collection finished: status=complete' "$stderr_file"

  # Archive validity and single top-level directory.
  tar -tf "$archive_file" >/dev/null
  tar -xf "$archive_file" -C "$extract_dir"

  local bundles=("$extract_dir"/*)
  [ "${#bundles[@]}" -eq 1 ]
  local bundle="${bundles[0]}"
  [[ "$(basename "$bundle")" == lab01-* ]]

  # Verify SHA256SUMS checksums.
  (cd "$bundle" && sha256sum -c SHA256SUMS >/dev/null)

  # Validate JSON outputs.
  validate_json_file "$bundle/metadata.json"
  validate_json_file "$bundle/cpu/lscpu.json"
  validate_json_file "$bundle/storage/lsblk.json"
  validate_json_file "$bundle/storage/findmnt.json"
  validate_json_file "$bundle/network/ip-link.json"
  validate_json_file "$bundle/network/ip-addr.json"
  validate_json_file "$bundle/network/ip-route-v4.json"
  validate_json_file "$bundle/network/ip-route-v6.json"

  # Verify required metadata fields.
  grep -q '"status": "complete"' "$bundle/metadata.json"
  grep -q '"hostname": "lab01"' "$bundle/metadata.json"
  grep -q '"version": "0.1.0"' "$bundle/metadata.json"
  grep -q '"collected_at_utc": "[0-9]\{4\}-[0-9]\{2\}-[0-9]\{2\}T[0-9]\{2\}:[0-9]\{2\}:[0-9]\{2\}Z"' "$bundle/metadata.json"

  # Verify exact storage sizes in bytes and stable IDs.
  grep -q '512110190592' "$bundle/storage/lsblk.json"
  grep -q '11111111-2222-3333-4444-555555555555' "$bundle/storage/lsblk.json"
  grep -q $'by-id\t/dev/disk/by-id/nvme-EXAMPLE_SSD_0001\t../../nvme0n1\t/dev/nvme0n1' "$bundle/storage/dev-disk-links.tsv"
  grep -q $'by-partuuid\t/dev/disk/by-partuuid/11111111-2222-3333-4444-555555555555\t../../nvme0n1p1\t/dev/nvme0n1p1' "$bundle/storage/dev-disk-links.tsv"
  grep -q $'nvme0n1\t\tdisk\t512110190592\t0\t512\t4096' "$bundle/storage/sys-block.tsv"
  grep -q $'nvme0n1p1\tnvme0n1\tpart\t1073741824\t2048' "$bundle/storage/sys-block.tsv"
  grep -q '68719476736' "$bundle/storage/findmnt.json"
  grep -q '68719476736' "$bundle/storage/df-bytes.txt"

  # Verify TSV package manifest.
  head -n 1 "$bundle/packages/dpkg-installed.tsv" | grep -q $'^package\tarchitecture\tversion\tstatus\tsource$'
  grep -q $'^openssh-server\tamd64\t1:9.9p1-1\tinstall ok installed\topenssh$' "$bundle/packages/dpkg-installed.tsv"

  # Verify preserved original diagnostics.
  grep -q 'boot_mode=uefi' "$bundle/os/boot-mode.txt"
  grep -q 'fw_platform_size=64' "$bundle/os/boot-mode.txt"
  grep -q 'Kernel driver in use: e1000e' "$bundle/pci/lspci-nnk.txt"
  grep -q $'0000:00:1f.6\t0x8086\t0x15b8\t0x020000\t0x17aa\t0x224f\te1000e' "$bundle/pci/sys-pci.tsv"

  # Verify secrets/credentials are never collected.
  ! grep -rq 'FAKE_SHADOW_HASH_DO_NOT_COLLECT' "$bundle"
  ! grep -rq 'FAKE_CIFS_SECRET_DO_NOT_COLLECT' "$bundle"
  ! grep -rq 'FAKE_SSH_PRIVATE_KEY_DO_NOT_COLLECT' "$bundle"
  ! grep -rq 'FAKE_ENV_SECRET_DO_NOT_COLLECT' "$bundle"

  # Verify staging directory was cleaned up.
  [ -z "$(ls -A "$stage_parent")" ]
}

@test "streaming collector to bash -s works over stdin with explicit revision" {
  local rc=0
  PATH="$mock_bin" \
    bash -s -- --revision "abc123def456" --sysroot "$fixture_root" --tmp-dir "$stage_parent" \
    <"$collector" >"$archive_file" 2>"$stderr_file" || rc=$?

  [ "$rc" -eq 0 ]
  [ -s "$archive_file" ]
  tar -xf "$archive_file" -C "$extract_dir"

  local bundles=("$extract_dir"/*)
  [ "${#bundles[@]}" -eq 1 ]
  local bundle="${bundles[0]}"

  validate_json_file "$bundle/metadata.json"
  grep -q '"revision": "abc123def456"' "$bundle/metadata.json"
  grep -q '"status": "complete"' "$bundle/metadata.json"
  [ -z "$(ls -A "$stage_parent")" ]
}

@test "streaming collector to bash -s without revision records null revision and valid JSON" {
  local rc=0
  PATH="$mock_bin" \
    bash -s -- --sysroot "$fixture_root" --tmp-dir "$stage_parent" \
    <"$collector" >"$archive_file" 2>"$stderr_file" || rc=$?

  [ "$rc" -eq 0 ]
  [ -s "$archive_file" ]
  tar -xf "$archive_file" -C "$extract_dir"

  local bundles=("$extract_dir"/*)
  [ "${#bundles[@]}" -eq 1 ]
  local bundle="${bundles[0]}"

  validate_json_file "$bundle/metadata.json"
  grep -q '"revision": null' "$bundle/metadata.json"
  grep -q '"version": "0.1.0"' "$bundle/metadata.json"
  [ -z "$(ls -A "$stage_parent")" ]
}

@test "special characters in failing command diagnostics produce valid JSON metadata" {
  cat >"$mock_bin/df" <<'EOF'
#!/usr/bin/env bash
printf 'Filesystem     Type 1B-blocks Used Available Capacity Mounted on\n'
printf 'df: "quoted\\path"\tfailure\n' >&2
exit 1
EOF
  chmod +x "$mock_bin/df"

  local rc=0
  PATH="$mock_bin" \
    "$collector" --sysroot "$fixture_root" --tmp-dir "$stage_parent" \
    >"$archive_file" 2>"$stderr_file" || rc=$?

  [ "$rc" -eq 0 ]
  tar -xf "$archive_file" -C "$extract_dir"
  local bundles=("$extract_dir"/*)
  local bundle="${bundles[0]}"

  validate_json_file "$bundle/metadata.json"
  grep -q '"status": "partial"' "$bundle/metadata.json"
  grep -q $'^storage.df\tstorage\tfailed\t' "$bundle/collection-status.tsv"
  [ -f "$bundle/storage/df-bytes.txt" ]
  [ -f "$bundle/diagnostics/stderr/storage.df.err" ]
  (cd "$bundle" && sha256sum -c SHA256SUMS >/dev/null)
  [ -z "$(ls -A "$stage_parent")" ]
}

@test "missing optional utilities are recorded gracefully without failing collection" {
  rm -f "$mock_bin/lspci" "$mock_bin/lscpu" "$mock_bin/dpkg-query"

  local rc=0
  PATH="$mock_bin" \
    "$collector" --sysroot "$fixture_root" --tmp-dir "$stage_parent" \
    >"$archive_file" 2>"$stderr_file" || rc=$?

  [ "$rc" -eq 0 ]
  [ -s "$archive_file" ]
  grep -q 'Collection finished: status=partial' "$stderr_file"

  tar -xf "$archive_file" -C "$extract_dir"
  local bundles=("$extract_dir"/*)
  local bundle="${bundles[0]}"

  validate_json_file "$bundle/metadata.json"
  grep -q '"status": "partial"' "$bundle/metadata.json"
  grep -q '"missing": 3' "$bundle/metadata.json"

  grep -q $'^pci.lspci\tpci\tmissing\t' "$bundle/collection-status.tsv"
  grep -q $'^cpu.lscpu\tcpu\tmissing\t' "$bundle/collection-status.tsv"
  grep -q $'^packages.dpkg\tpackages\tmissing\t' "$bundle/collection-status.tsv"

  # Fallbacks still succeeded.
  grep -q $'^pci.sys-pci\tpci\tok\t' "$bundle/collection-status.tsv"
  grep -q $'^cpu.proc-cpuinfo\tcpu\tok\t' "$bundle/collection-status.tsv"
  [ -f "$bundle/pci/sys-pci.tsv" ]
  [ -f "$bundle/cpu/proc-cpuinfo.txt" ]
  [ ! -e "$bundle/pci/lspci-nnk.txt" ]
  [ ! -e "$bundle/packages/dpkg-installed.tsv" ]

  (cd "$bundle" && sha256sum -c SHA256SUMS >/dev/null)
  [ -z "$(ls -A "$stage_parent")" ]
}

@test "insufficient permissions on commands and files are recorded gracefully" {
  cat >"$mock_bin/lsblk" <<'EOF'
#!/usr/bin/env bash
printf 'lsblk: /dev/nvme0n1: Permission denied\n' >&2
exit 1
EOF
  cat >"$mock_bin/lspci" <<'EOF'
#!/usr/bin/env bash
printf 'lspci: Operation not permitted\n' >&2
exit 1
EOF
  chmod +x "$mock_bin/lsblk" "$mock_bin/lspci"

  local check_unreadable_file=0
  if [[ "$(id -u)" -ne 0 ]]; then
    chmod 000 "$fixture_root/proc/modules"
    check_unreadable_file=1
  fi

  local rc=0
  PATH="$mock_bin" \
    "$collector" --sysroot "$fixture_root" --tmp-dir "$stage_parent" \
    >"$archive_file" 2>"$stderr_file" || rc=$?

  [ "$rc" -eq 0 ]
  [ -s "$archive_file" ]
  grep -q 'Collection finished: status=partial' "$stderr_file"

  tar -xf "$archive_file" -C "$extract_dir"
  local bundles=("$extract_dir"/*)
  local bundle="${bundles[0]}"

  validate_json_file "$bundle/metadata.json"
  grep -q '"status": "partial"' "$bundle/metadata.json"

  grep -q $'^storage.lsblk\tstorage\tpermission_denied\t' "$bundle/collection-status.tsv"
  grep -q $'^pci.lspci\tpci\tpermission_denied\t' "$bundle/collection-status.tsv"
  [ -f "$bundle/diagnostics/stderr/storage.lsblk.err" ]
  grep -q 'Permission denied' "$bundle/diagnostics/stderr/storage.lsblk.err"
  [ -f "$bundle/diagnostics/stderr/pci.lspci.err" ]

  if ((check_unreadable_file == 1)); then
    grep -q $'^kernel.modules\tkernel\tpermission_denied\t' "$bundle/collection-status.tsv"
    [ ! -e "$bundle/kernel/modules.txt" ]
  fi

  (cd "$bundle" && sha256sum -c SHA256SUMS >/dev/null)
  [ -z "$(ls -A "$stage_parent")" ]
}

@test "missing required command (tar) fails cleanly without corrupting stdout" {
  rm -f "$mock_bin/tar"

  local rc=0
  PATH="$mock_bin" \
    "$collector" --sysroot "$fixture_root" --tmp-dir "$stage_parent" \
    >"$archive_file" 2>"$stderr_file" || rc=$?

  [ "$rc" -ne 0 ]
  [ ! -s "$archive_file" ]
  grep -q 'Required command not found: tar' "$stderr_file"
  [ -z "$(ls -A "$stage_parent")" ]
}

@test "failing required command (tar exits non-zero) fails and cleans up staging directory" {
  rm -f "$mock_bin/tar"
  cat >"$mock_bin/tar" <<'EOF'
#!/usr/bin/env bash
printf 'tar: simulated archive failure\n' >&2
exit 2
EOF
  chmod +x "$mock_bin/tar"

  local rc=0
  PATH="$mock_bin" \
    "$collector" --sysroot "$fixture_root" --tmp-dir "$stage_parent" \
    >"$archive_file" 2>"$stderr_file" || rc=$?

  [ "$rc" -ne 0 ]
  grep -q 'Failed to write tar archive to stdout' "$stderr_file"
  [ -z "$(ls -A "$stage_parent")" ]
}

@test "failing mktemp aborts cleanly without writing to stdout" {
  rm -f "$mock_bin/mktemp"
  cat >"$mock_bin/mktemp" <<'EOF'
#!/usr/bin/env bash
printf 'mktemp: simulated failure\n' >&2
exit 1
EOF
  chmod +x "$mock_bin/mktemp"

  local rc=0
  PATH="$mock_bin" \
    "$collector" --sysroot "$fixture_root" --tmp-dir "$stage_parent" \
    >"$archive_file" 2>"$stderr_file" || rc=$?

  [ "$rc" -ne 0 ]
  [ ! -s "$archive_file" ]
  grep -q 'Failed to create temporary staging directory' "$stderr_file"
}

@test "invalid CLI arguments and bad paths are refused cleanly" {
  local rc=0
  PATH="$mock_bin" "$collector" --unknown-flag >"$archive_file" 2>"$stderr_file" || rc=$?
  [ "$rc" -eq 2 ]
  [ ! -s "$archive_file" ]
  grep -q 'Unknown option' "$stderr_file"

  rc=0
  PATH="$mock_bin" "$collector" --revision >"$archive_file" 2>"$stderr_file" || rc=$?
  [ "$rc" -eq 2 ]
  [ ! -s "$archive_file" ]

  rc=0
  PATH="$mock_bin" "$collector" --sysroot "$work_dir/does-not-exist" >"$archive_file" 2>"$stderr_file" || rc=$?
  [ "$rc" -eq 2 ]
  [ ! -s "$archive_file" ]

  rc=0
  PATH="$mock_bin" "$collector" --tmp-dir "$work_dir/does-not-exist" >"$archive_file" 2>"$stderr_file" || rc=$?
  [ "$rc" -ne 0 ]
  [ ! -s "$archive_file" ]
}

@test "help and version flags exit zero" {
  run "$collector" --help
  [ "$status" -eq 0 ]
  [[ "$output" == *"Usage: collect-host.sh"* ]]

  run "$collector" --version
  [ "$status" -eq 0 ]
  [[ "$output" == *"hearthworks-collect-host 0.1.0"* ]]
}

@test "default staging uses RAM-backed directory when available and cleans up" {
  local rc=0
  PATH="$mock_bin" XDG_RUNTIME_DIR="" TMPDIR="$stage_parent" \
    "$collector" --sysroot "$fixture_root" \
    >"$archive_file" 2>"$stderr_file" || rc=$?

  [ "$rc" -eq 0 ]
  [ -s "$archive_file" ]
  tar -xf "$archive_file" -C "$extract_dir"

  local bundles=("$extract_dir"/*)
  [ "${#bundles[@]}" -eq 1 ]
  local bundle="${bundles[0]}"
  validate_json_file "$bundle/metadata.json"

  if [[ -d /dev/shm && -w /dev/shm ]] && [[ "$(stat -f -c %T /dev/shm 2>/dev/null || true)" == "tmpfs" ]]; then
    grep -q '"staging_backend": "ram"' "$bundle/metadata.json"
  fi

  [ -z "$(ls -A "$stage_parent")" ]
}

