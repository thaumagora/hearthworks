# Offline OS imaging and restoration

Status: planned; no image capture, restore or verify helper is shipped
in the initial scaffold. Implement and test capture first.

## Scope

Capture Stage 0 (clean installation) and Stage 1 (freshly provisioned
host) as compressed, filesystem-aware images, and restore a known root
image without modifying the persistent storage partition.

Use Partclone for ext4 allocated blocks and Zstandard compression.
Capture the EFI partition separately. Keep artifacts off-host.

## First implementation milestone

Implement `capture.sh` and `verify.sh` with an explicitly documented CLI.
Implement `restore.sh` only after targeting and integrity invariants
have been specified and exercised on disposable disks.

A trusted live environment must provide the tools independently of the
installed OS. Determine how the chosen recovery environment obtains
Partclone, Zstandard, GPT and filesystem utilities before the first
capture. The root target must not be mounted, and the output must be a
different verified storage destination.

A recovery artifact set should include:

- Compressed root partition image and separate EFI artifact.
- GPT backup and partition metadata, for disaster recovery only.
- Disk identity/geometry, filesystem and partition identifiers.
- Package inventory, installer identity, stage and applicable commit IDs.
- Integrity checksums and capture-tool versions.

The exact manifest format is deferred to the first implementation.

## Safety requirements

Read-only discovery and validation precede any operation. Reject
mounted/in-use targets, unknown disk identities, mismatched partition
geometry or filesystem types, and conflicting paths. Capture must not
write to the source partition. A normal restore must not modify the
partition table, EFI, or persistent storage; EFI repair is separate.

A restore preflight must check the artifact integrity, resolved target
partition and parent disk identity, installed layout, size, and
disposable designation against the operator-approved private manifest.
Never infer the target from the first disk or use raw transient disk
names as the sole identity. Refuse a whole-disk restore here.
Require explicit authorization after a read-only preview.

Stage capture outputs privately until all commands and validations
succeed. Prevent overwriting an existing complete artifact. Check
pipeline failures. Verify artifacts before marking capture successful.

## Acceptance tests

- Capture a mounted-source refusal and a valid offline test filesystem.
- Detect corrupt or truncated artifacts.
- Refuse mismatched target identity, whole disks, in-use partitions
  and protected persistent storage.
- Restore a representative OS partition on a disposable test disk,
  verify the filesystem and boot, and demonstrate the persistent
  partition's geometry and content are unchanged.
- Confirm interrupted or failed operations do not publish a false
  successful artifact.

Use fixture files, disposable loop devices or QEMU/KVM test guests,
not real host disks, for automated tests.

## Failure and recovery

If capture fails, retain the installed OS and diagnose from the
recovery environment. Never publish partial artifacts as complete.
If restore fails, keep workloads stopped and revalidate the intended
target before attempting recovery. Do not restore the GPT backup to
fix an ordinary root-image failure.

Exact executable commands, dependencies, verification output and
rollback steps will be added with implementation.
