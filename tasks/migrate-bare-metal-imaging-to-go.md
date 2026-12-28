# Migrate bare-metal imaging tooling to Go

## Objective

Replace the Bash capture and verification tooling in `baremetal/imaging/`
with a Linux Go executable named `hearthworks-image`. Preserve existing
functionality while implementing the requirements below.

Read `AGENTS.md`, the repository design documentation, the existing imaging
scripts, tests and runbook, and
`tasks/implement-offline-bare-metal-image-capture-and-verification.md`.

## 1. Runtime and CLI

The executable runs in a Linux recovery environment (SystemRescue) with the
source disk offline and the destination storage already mounted. Use the
existing Linux storage and compression utilities.

Provide three commands:

```text
hearthworks-image version
hearthworks-image capture \
  --disk PATH --root-part PATH --efi-part PATH --persistent-part PATH \
  --output-dir DIR --stage stage0|stage1 [OPTIONS]
hearthworks-image verify --artifact-dir DIR [OPTIONS]
```

Stages are operator-supplied labels:

- `stage0`: Fresh minimal Debian installation.
- `stage1`: After host provisioning, before initial persistent storage
  creation or workload deployment.

Preserve the existing options for dry run, host label, artifact name,
installer identity, deployment commit, package manifest, inventory metadata,
compression level and Partclone verification mode. Support an explicit
expected destination mountpoint (e.g. `--output-mount DIR`).

Use standard CLI parsing with separate semantic validation. Reject missing,
invalid, duplicate or conflicting options, unknown flags, unexpected
positional arguments and flag-like tokens supplied in place of values.
Provide help, progress, actionable errors and nonzero exit status on failure.

Independent verification operates on the artifact directory without access
to the source disk or a requirement for root privileges.

## 2. Storage preflight

Perform read-only preflight for both dry run and capture. Treat failed,
malformed, incomplete or ambiguous essential inspections as errors.

### Source

- Require explicit stable disk and partition identifiers (prefer
  `/dev/disk/by-id/` and `/dev/disk/by-partuuid/`). Resolve actual block
  devices and their major/minor identities; reject transient identifiers.
- Require a GPT disk and three distinct partitions belonging to that disk:
  ext4 root, FAT32 EFI with the EFI System Partition type, and protected
  persistent storage. Cross-check filesystem signatures with read-only probes.
  The persistent partition's contents may be unformatted.
- Record disk and partition identities, geometry, logical and physical
  sector sizes, and explicit size/offset units.
- Verify the entire source disk and its descendants are inactive, including
  mount, swap, holder, device-mapper, RAID and active storage-pool state.
  Account for device aliases and reject indeterminate activity.
- Access source devices strictly read-only. Preserve every source partition,
  including persistent storage. Use Partclone's normal filesystem safety
  checks.

### Destination

The operator supplies an existing output directory. Require it to be an
active mountpoint or to reside on the filesystem mounted at an explicitly
supplied expected mountpoint.

- Validate the resolved mount identity and destination writability using
  read-only checks during dry run.
- Require independent persistent storage. Reject absent or mismatched mounts,
  RAM-backed filesystems, live overlays and indeterminate mount information.
- For block-backed destinations, resolve device ancestry and reject storage
  backed by the source disk. For destinations without locally inspectable
  block-device ancestry, physical independence is an operator prerequisite.
- During preflight, report available destination space and conservative
  estimated space requirements for capture and any temporary verification
  files, without assuming compression savings. Reject insufficient capacity.
  Use independent storage for temporary decompression.

Dry run displays resolved device identities, roles, geometry, destination
mount, artifact name and planned commands without creating output files or
changing source state. Capture repeats essential safety checks immediately
before reading source contents.

## 3. Capture and publication

Produce the following artifact layout:

```text
<host-label>-<stage>-<utc-timestamp>/
  manifest.json
  SHA256SUMS
  root.ext4.partclone.zst
  efi.raw.zst
  gpt-backup.bin
  metadata/
    lsblk-disk.json
    sfdisk-dump.txt
    sfdisk.json
    sgdisk-print.txt
    blkid.txt                     # when collected
    partclone-capture.log         # when present
  external/                      # when supplied
    packages.tsv
    inventory-metadata.json
```

- Stream an ext4 clone from `partclone.ext4` into Zstandard compression.
- Stream a read-only raw copy of the EFI partition into Zstandard.
- Save the GPT backup using `sgdisk --backup` and collect disk metadata.
- Record the persistent partition as `imaged: false`. Its contents are
  excluded from image capture.
- Copy supplied external metadata into the artifact.
- Write into a unique staging directory on the destination filesystem with
  restrictive permissions (0700 directories, 0600 files where supported).
  Validate the final artifact name as a safe single path component.
- Generate the manifest and checksums for the complete artifact set, check
  write/close/sync results, then run the shared verifier on staging.
- Publish only after successful verification using atomic no-replace rename
  (e.g. `renameat2(RENAME_NOREPLACE)`). Fail if publication is unsupported or
  unsuccessful. Preserve any existing final artifact.
- On error or cancellation, clean up only files and staging directories
  owned by the current invocation.

## 4. Verification

Use the same verifier for post-capture and independent verification.

- Define a versioned manifest schema with required fields for stage,
  timestamps, build provenance, device identities, geometry, partition
  roles, image formats, compressed sizes and relevant uncompressed sizes.
  Validate consistency against recorded device metadata where possible.
- Derive the mandatory artifact set independently of the supplied manifest.
  Require exact SHA-256 checksum coverage of all required and declared
  optional files, including the manifest itself, excluding SHA256SUMS.
  Reject missing, unexpected, duplicate, malformed or unsafe entries.
- Require regular artifact files. Confine manifest and checksum paths to
  the artifact directory; reject absolute paths, traversal and symlinked
  files or directory components before accessing them.
- Validate content hashes, compressed lengths, Zstandard integrity and
  Partclone image integrity using `partclone.chkimg`. Support streaming
  verification by default and the temporary-file verification mode.
- Require the expected EFI uncompressed size and check the actual
  decompressed length against it and the recorded EFI partition size.
- Validate distinct source partition identities and the protected
  partition's non-imaged status. Reject unsupported schema versions and
  propagate any failed integrity check.

## 5. Go implementation and build

Keep the Go module under `baremetal/imaging/`, with an idiomatic package
layout and entry point at `cmd/hearthworks-image`. Prefer the standard
library; justify and pin additional dependencies. Select and pin a supported
Go toolchain.

Use typed CLI options, device records and shared manifest structures.
Serialize with `encoding/json`. Validate required fields, semantic values
and duplicate JSON keys in safety-critical data.

Run utilities through `os/exec` with explicit argument vectors. Check every
process in a pipeline, propagate cancellation, close streams and wait for
child processes. Isolate storage discovery and command execution for testing.

Provide a repeatable Linux AMD64 build using CGO disabled and trimmed paths.
Embed VCS provenance at build time using Go build metadata or equivalent
build-time stamping. Support full 40- and 64-character hexadecimal commit IDs.
Keep application version separate from the commit; distinguish clean trusted
builds from dirty or unstamped development builds. Require a verified clean
revision for operational/release builds.

The `version` command and capture manifest report application version,
embedded revision, dirty status, toolchain and build identity. Capture also
records utility versions and supplied deployment provenance separately.
The executable runs without Go, Git or a repository checkout.

Generate SHA256SUMS for distributed binaries. Keep build metadata reproducible
by using revision-derived provenance. Keep generated build output
out of Git.

## 6. Tests and CI

Implement and execute unit and regression tests using fixtures, injected
command execution, stub utilities and temporary directories. Cover:

- CLI and manifest validation, including missing values and duplicate keys.
- Source identity, partition roles, active storage and failed inspections.
- Destination mount validation, unsafe backing storage and dry-run behavior.
- Mandatory metadata and exact checksum coverage, path containment,
  corrupted images and missing or incorrect EFI lengths.
- Pipeline and I/O failures, cancellation, failed verification, staging
  cleanup, publication collisions and unsupported no-replace publication.
- Build provenance, clean/dirty/unstamped builds and SHA-256 Git revisions.

Update GitHub Actions to check formatting, run `go vet` and `go test ./...`,
build Linux AMD64, validate build provenance and generate binary checksums.
Retain existing checks for unrelated tooling.

## 7. Documentation and deliverables

- Update `baremetal/imaging/RUNBOOK.md` with dependencies, build commands,
  executable verification against a trusted build checksum, dry run, capture, independent
  verification, troubleshooting and cleanup. Document required source
  inactivity, supported safety inspections, destination capacity estimates,
  durability limits, manifest/CLI changes and verification limitations
  (integrity, not authenticity or proof of restorability).
- Write an operator integration-test runbook for a disposable SystemRescue VM
  with GPT source storage (EFI, ext4 root and protected partition) and an
  independent destination. Include source canaries and before/after hashes,
  dry run, capture, both Partclone verification modes, independent
  verification, corrupt artifact rejection, missing mounts, publication
  collisions, interrupted destination access and build provenance.
- Delete the superseded Bash capture and verification scripts
  (`capture.sh` and `verify.sh`) and migrate their tests to the Go
  implementation.
- Report the implementation changes, unit/regression test results and any
  unresolved requirements.

Use fictional host details in public examples. Include this task document
with the corresponding implementation commit.
