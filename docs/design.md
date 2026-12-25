# Project design

Status: initial design, subject to deliberate iteration. This document
expresses the agreed direction and near-term scope; it is not a claim of
implemented functionality.

## Purpose

Build a reusable, publicly demonstrable infrastructure platform from
available commodity hardware, virtual machines, and cloud hosts. The lab
is both a workhorse and a learning environment. An old laptop is the first
candidate physical host, but the project is independent of its survival.

Local Linux machines, ARM single-board computers, and cloud instances
should converge on common provisioning practices. DigitalOcean and
Raspberry Pis are future targets, not prerequisites for the first release.

## Principles

1. **Disposable compute.** Rebuild hosts and guests from known inputs.
2. **Explicit persistence.** Separate irreplaceable state from disposable
   OS partitions, VM definitions, and deployable software.
3. **External source of truth.** Keep configuration code, recovery
   artifacts, important exports, and secrets outside the machine being
   recovered.
4. **Recoverability before availability.** A single node may fail. Critical
   data must have an independently recoverable copy; local snapshots alone
   do not constitute backups.
5. **Safe convergence.** Repeatable routine configuration is distinct from
   destructive initialization, recovery, and retirement.
6. **Portability.** Workloads consume stable storage and network interfaces
   instead of depending on physical disk placement or a particular host.
7. **Operational clarity.** Document the actual procedure alongside the
   executable interface; verify the promises with tests.
8. **Incremental engineering.** Build the next useful operation before
   generalizing it. Evolve designs with evidence.

## Immediate priorities

- Bring the first laptop host online with minimal headless Debian 13.
- Seed a public, reusable infrastructure implementation repository and
  a private, local-only deployment repository.
- Begin safe hosted CI without infrastructure credentials or self-hosted
  runners.
- Capture the clean host installation offline before normal provisioning.
- Implement host configuration and recovery workflows before expanding
  into workload orchestration.

The laptop has an intermittent power connection. Verify stable operation
before installation or imaging. A battery is useful only while healthy;
design for loss of the node. If the laptop fails, development continues
using disposable test VMs on another machine.

## Repositories and identities

The public implementation repository contains generic scripts, Ansible
roles and playbooks, Packer/Terraform modules, sample inputs, tests, and
runbooks. The private local-only repository contains actual machine and
deployment inputs and pins a reviewed public commit via a Git submodule.

Actual inventory, device identifiers, addresses, infrastructure topology,
backup contents, and secrets never enter the public repository. Keep
secrets encrypted or outside Git, including in the private repository.
Back up private configuration independently so a workstation failure
does not destroy the means of reconstruction.

## Base host lifecycle

1. Interactively install a minimal Debian 13 system with SSH, an
   administrative account, and no desktop. Verify Python is available
   before running Ansible; if necessary, bootstrap it explicitly.
2. Confirm successful boot, network access, hardware identity and
   partition layout; capture the immutable Stage 0 image offline.
3. Run Ansible from the management workstation to provision the host.
4. Verify configuration, storage tooling and virtualization readiness;
   capture a Stage 1 recovery image offline **before** first-time pool
   initialization or workload deployment.
5. Initialize persistent storage through a separate operator-authorized
   procedure; never as a side effect of normal provisioning.
6. Run workloads; reconcile lasting changes using Ansible.
7. Rebuild by validating and restoring the OS partition, booting,
   updating and reconciling it, importing existing persistent storage,
   and restoring/reconciling workload definitions.

The interactive installer is sufficient for the first iteration.
A safer scripted bootstrap (for example, debootstrap) may later replace
the installer, but is not required now.

## Disk and recovery model

For the initial UEFI single-disk host, subject to the actual hardware
inventory and operator confirmation:

| Region | Intended layout |
| --- | --- |
| EFI system partition | Approximately 1 GiB, FAT32 |
| OS root | 64 GiB (binary), ext4, disposable |
| Persistent region | Remaining space, dedicated ZFS member partition; initially unformatted |

If a separate suitable disk is already present, revisit the exact layout
before installation. Use a swap file if needed rather than a dedicated
swap partition by default. A second disk can later separate OS and
persistent storage without changing workload mount paths.

Stage 0 is a clean baseline. Stage 1 is a known-good provisioned image
associated with the exact public provisioning commit and appropriate
private configuration revision. Additional Stage 1 generations are
optional following meaningful changes. Do not expose private revisions
or manifest details publicly.

Use Partclone for allocated ext4 blocks, Zstandard compression, and
offline capture from a trusted recovery environment. Capture EFI
separately, record disk/partition geometry, identities, package versions,
installer identity and checksums. Store artifacts externally and protect
them because images can contain machine identities and credentials.

Normal OS restoration writes only to the approved OS partition, with
EFI/boot repair or restoration as a separate explicit operation if
required. A saved GPT is a disaster-recovery artifact, not something
to restore in the normal workflow. Restoring an old image requires
security updates and Ansible convergence before workload startup.

Persistent ZFS storage uses stable mount points (proposed prefix
`/srv/lab`). Preserve or regenerate VM definitions and virtual networks,
and preserve stateful elements such as virtual disks, NVRAM, vTPM data
and encryption keys when applicable. Use ZFS send/receive or other
appropriate off-host, workload-aware exports. Never rely on the same
physical disk as the sole copy of important data.

Storage recovery must validate the intended pool and expected datasets.
Services that depend on ZFS must fail closed rather than silently write
onto the root filesystem. SSH and the management plane should remain
usable when workload storage is unavailable.

## Configuration and version policy

Ansible owns lasting configuration on both hosts and guests. Prefer
adding packages to a role over permanent one-off `apt install`
commands. Emergency or bootstrap exceptions must be explicit and any
lasting changes reconciled afterward.

The physical host stays small: SSH, management/network diagnostics,
networking, ZFS, KVM/QEMU/libvirt, power and hardware management,
monitoring and recovery. Docker belongs inside guests by default; add
a host runtime or GPU stack only for a justified workload.

Track the Debian 13 release and its security updates. Use package names
and appropriate release channels for standard Debian utilities rather than
locking every package revision. Pin external runtimes, collections,
container images, and other version-sensitive dependencies where needed.
Capture exact installed package manifests for recovery.

Configure unattended Debian security upgrades through Ansible. Do not
unattended-reboot the first host. Define a controlled maintenance/reboot
procedure and periodically review pinned components for CVEs and updates.
Kernel and ZFS module compatibility must be verified before reboot.

Provisioning, storage initialization, storage recovery, workload
deployment, maintenance, and verification are different operations.
Normal provisioning must be idempotent and must not create or destroy
persistent storage.

## VM lifecycle

Use Packer for reusable guest OS images, potentially running Ansible
during image creation. A VM is not complete merely because Packer
created a disk.

| Operation | Meaning |
| --- | --- |
| Build image | Produce a reusable OS artifact |
| Create | Allocate virtual hardware, disk and domain definition |
| Provision | Establish instance identity, network, access and common configuration |
| Configure | Apply its assigned workload/role configuration |
| Reconcile | Apply later desired-state changes safely |
| Operate | Start, stop, inspect and maintain |
| Export/recover | Protect/restore state and rebuild the machine |
| Retire | Intentionally remove disposable resources after state handling |

Use Ansible for both provisioning and configuration. Cloud-init may
bootstrap per-instance identity and access. Reused images must not
share machine IDs or SSH host keys.

Helper scripts and adjacent runbooks will expose consistent lifecycle
operations. Introduce declarative VM inputs when implementing the
first real create/provision/configure flow; avoid naming or schema
frameworks ahead of that work.

### Networking

NAT and LAN bridging are first-class requirements:

- NAT: a libvirt-managed private network, guest outbound connectivity,
  host-to-guest access, no default inbound LAN access.
- Bridged: a guest virtual NIC attached to an appropriate host bridge,
  with its own MAC and address on the home LAN; DHCP or explicit
  addressing governed by deployment configuration.

Use wired Ethernet for conventional bridging. Wi-Fi client adapters
commonly cannot support transparent guest MAC forwarding; document
limitations and fall back to NAT or a deliberately designed alternative.
NAT is not a sandbox or a guarantee of egress isolation. Isolated
networks and multiple NICs are future enhancements as needed.

Changing the physical management network can disconnect SSH. Test and
plan a rollback path before applying bridge configuration.

## Interfaces and implementation standards

An operational helper is an interface, not just a convenient command
list. Define documented inputs, explicit targets, preflight checks,
failure behavior and exit status. Destructive actions require validated
stable identities, non-mutating dry runs and explicit authorization.
Do not equate a successful dry run with proof of real-world safety.

For imaging, write into a temporary staging location, check exit
statuses, validate compressed artifacts and checksums, and publish the
completed set only after verification. Never silently overwrite a known
recovery artifact. Never mount or modify the protected pool as a
side effect of a normal OS restore.

Use Bash for small wrappers. Use pnpm for Node/TypeScript projects if
needed; favor Go for justified high-performance or standalone tools.
Avoid introducing either runtime before a concrete use case calls for it.

Every operation receives adjacent runbook documentation. Tests should
verify repeatability, refusal cases, data integrity and recovery.
Use disposable VMs and test disks for destructive testing. Never use
production hosts as CI test fixtures.

## Implementation roadmap

| Phase | Deliverable |
| --- | --- |
| 1. Foundation | Public/private repos, design, agent guidance, hosted CI |
| 2. Bare-metal bootstrap | Interactive minimal Debian install, verified layout |
| 3. Recovery tooling | Capture, verify and restore helper scripts; Stage 0 |
| 4. Host provisioning | Shared Ansible roles, provision/verify host; Stage 1 |
| 5. Persistent storage | Explicit initialize/import/export, fail-closed dependencies |
| 6. Virtual networking | NAT and LAN bridge, independently tested |
| 7. Guest image factory | Packer and common Ansible roles |
| 8. VM lifecycle | Create, provision, configure, manage and recover |
| 9. Expansion | Raspberry Pis and DigitalOcean via suitable bootstrap |
| 10. Recovery testing | Automated rebuild and preservation exercises |
| 11. Workloads | Containers, services and heterogeneous inference |

Test safety as each phase is implemented; phase 10 is a broader recovery
exercise, not permission to postpone testing. Exact naming, tooling
versions, hardware-specific manifests, encryption policy, monitoring
implementation, and cloud networking remain open until needed.
