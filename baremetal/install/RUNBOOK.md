# Initial bare-metal Debian installation

Status: manual procedure for the first host. This is not an automated
installer and is not the future OS-only rebuild procedure.

## Purpose and prerequisites

Install a clean, bootable, headless Debian 13 OS in its own partition.
The remaining space will subsequently be assigned to persistent ZFS storage.
This runbook assumes UEFI and an approved target disk; revise the plan
if inventory reveals a second disk or a different boot mode.

- Confirm stable power and that the machine can reliably boot.
- Inventory installed disks and back up anything needed from the existing OS.
- Verify the Debian installer ISO against official Debian checksums
  (and the signed checksum file).
- Have wired Ethernet and physical console access.
- Have an independent storage destination for the recovery artifacts.

## Safety guarantees and boundaries

This initial installation is destructive to the selected disk's existing
OS and partition layout. It is not safe for a disk containing a pool
that must be preserved. Do not proceed if the disk identity or retained
data is uncertain. Disconnect unrelated disks where practical.

Do not create a ZFS pool in this operation. Verify the installer summary
before committing changes; only authorize the intended disk/partitions.

## Procedure

1. Boot the Debian installer USB in UEFI mode.
2. Configure the deployment-specific locale, hostname, network,
   administrative user, and authentication. Use DHCP unless the private
   deployment plan requires other settings.
3. Select manual partitioning. On the approved single target disk,
   plan approximately 1 GiB EFI (FAT32, mounted at `/boot/efi`) and
   64 GiB ext4 for root (`/`). Use approximately 68.7 decimal GB for
   64 GiB if the installer expresses sizes in decimal units. Do not
   create a separate swap partition by default.
4. Leave the remaining capacity unused/unformatted for ZFS. If the
   installer allows it, reserve it as an unused partition. Otherwise
   leave free space and make the persistent partition later in a
   separate authorized operation.
5. Check the proposed write operations, then install the base system.
6. In the task selection screen, select SSH server and standard
   system utilities; deselect desktop environments.
7. Complete bootloader installation and reboot off the installed disk.
8. Validate the installed system and SSH access. Avoid adding normal
   provisioning packages before the Stage 0 capture. If sudo or Python
   is missing, document any minimal bootstrap needed to run Ansible.

## Verify

On the installed machine, use non-mutating commands:

```bash
cat /etc/os-release
lsblk -o NAME,PATH,SIZE,TYPE,FSTYPE,PARTLABEL,PARTUUID,MOUNTPOINTS,MODEL,SERIAL
findmnt /
findmnt /boot/efi
ip -br address
systemctl is-active ssh
command -v python3
```

Confirm SSH from your management workstation and establish an
administrative login path. Record hardware and partition facts in the
private deployment repository, not this public repository.

Check the actual EFI/root sizes and confirm the reserved region has not
been formatted for an unintended filesystem.

## Next step

Shut down cleanly and boot a trusted live/recovery environment for
Stage 0 imaging. The installed root filesystem must be offline.
Do not install the imaging tools into the new root just to capture it.

See [recovery imaging](../imaging/RUNBOOK.md). Its tooling is the next
implementation milestone. Do not initialize the persistent pool or
proceed with ordinary provisioning until the baseline image has been
captured and verified, unless the operator consciously elects to skip it.

## Failure handling

If power is unreliable, stop rather than attempting repeated installs.
If partitioning is uncertain, cancel before committing changes.
If the machine fails to boot or SSH is unavailable, use the local
console/recovery media to diagnose before proceeding.
