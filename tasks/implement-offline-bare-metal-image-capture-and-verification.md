# Implement offline bare-metal image capture and verification

Read `AGENTS.md`, `docs/design.md`, and `baremetal/imaging/RUNBOOK.md` before implementing this task.

## Objective

Implement the first working bare-metal recovery capability in Hearthworks: capturing and verifying compressed recovery artifacts from an offline Linux installation.

The initial use case is a minimal Debian 13 installation with an ext4 root partition, a FAT32 EFI System Partition, and a separate partition reserved for persistent ZFS storage.

Keep the implementation generic and independent of any specific host.

## Scope

Implement:

- `baremetal/imaging/capture.sh`
- `baremetal/imaging/verify.sh`
- Applicable Bats tests
- Updated adjacent runbook documentation

Do not implement restoration, storage initialization, Ansible provisioning, or an automated installer in this task.

## Execution environment

The scripts will initially run from a SystemRescue live USB environment.

Use Bash and existing command-line utilities. Avoid introducing additional language runtimes or unnecessary abstractions.

## Capture requirements

Accept explicit operator-supplied inputs identifying:

- Source physical disk.
- Root partition.
- EFI partition.
- Protected persistent partition.
- Output directory on independent storage.
- Recovery stage (Stage 0 or Stage 1).
- Optional externally collected installation metadata.

Use stable disk and partition identifiers, such as `/dev/disk/by-id/` and `/dev/disk/by-partuuid/`.

Perform a read-only preflight that verifies device identities, parent disk relationships, filesystem types, partition geometry, mount status, and destination storage.

Reject ambiguous devices, mounted or actively used source partitions, conflicting output paths, and destinations backed by the source disk.

Provide a non-mutating dry-run mode.

Capture:

1. The ext4 root filesystem using Partclone, compressed with Zstandard.
2. The EFI partition as a compressed raw partition image.
3. A GPT partition table backup for disaster recovery.
4. Structured partition and device metadata.
5. A manifest containing capture time, stage, tool versions, and relevant provenance.
6. SHA-256 checksums for the recovery artifacts.

Support inclusion of an installed-package manifest collected before shutdown. Do not boot, chroot into, or modify the installed operating system to obtain metadata.

Do not image the protected persistent partition.

## Safety and reliability

The capture operation must not modify source partitions or the partition table.

Do not automatically mount, repair, initialize, or format source storage. Do not bypass filesystem consistency checks using force or ignore-error options.

Use strict Bash error handling and pipeline failure detection.

Write artifacts into a uniquely named staging directory. Validate the complete artifact set before publishing it under its final name. Never overwrite an existing completed recovery artifact.

Failed or interrupted captures must not be mistaken for successful captures.

Keep artifact permissions restrictive.

## Verification requirements

Implement an independent verification command that:

- Checks that the expected artifact set is present.
- Validates the SHA-256 checksums.
- Validates compressed streams using Zstandard.
- Validates the Partclone image using `partclone.chkimg`.
- Validates manifest consistency.
- Returns a nonzero exit status when validation fails.

Confirm stream-input support with the actual Partclone version. If necessary, document a safe temporary decompression procedure.

Verification must not write to real block devices.

Clearly distinguish artifact integrity verification from a proven successful restoration.

## Testing

Add automated tests for input validation, command failures, corrupt artifacts, invalid device relationships, mounted-source refusal, output collisions, and prevention of false successful captures.

Use mocked commands and disposable fixtures for ordinary CI tests.

Document an additional integration test using disposable virtual disks or a KVM guest. Never execute privileged or destructive tests against actual host storage.

Ensure the existing GitHub Actions validation workflow passes.

## Documentation

Update `baremetal/imaging/RUNBOOK.md` with:

- Dependencies.
- Implemented CLI arguments.
- Recovery environment preparation.
- Example commands using fictional device identifiers.
- Preflight and dry-run procedures.
- Capture and verification procedures.
- Expected artifacts.
- Safety guarantees and limitations.
- Failure handling.

Update project references to distinguish Hearthworks, the reusable implementation, from The Coven, the private deployment.

Both repositories use Git SHA-256 object format. Do not assume commit identifiers are 40 characters long.

Keep the implementation narrowly focused on this milestone. Report tests actually executed, unresolved issues, and any remaining requirements before the tooling can be trusted on physical hardware.
