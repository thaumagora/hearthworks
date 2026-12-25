# Recovery integration tests

Status: planned.

Use disposable virtual disks and guests to exercise first installation,
OS-only rebuild, bootability, partition preservation, ZFS data integrity,
missing-pool behavior and off-host restore. Verify bytes/hashes and
geometry before and after relevant destructive operations.

Never use the real infrastructure disk or credentials as test inputs.
Add executable tests alongside each implemented recovery capability.
