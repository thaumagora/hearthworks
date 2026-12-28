# Recovery integration tests

Status: disposable VM integration test runbook documented for offline
capture and verification; restoration tests remain planned until
`restore` is implemented.

- [Disposable SystemRescue VM imaging integration test runbook](../../baremetal/imaging/INTEGRATION_TEST_RUNBOOK.md)

Use disposable virtual disks and guests to exercise first installation,
OS-only rebuild, bootability, partition preservation, ZFS data integrity,
missing-pool behavior and off-host restore. Verify bytes/hashes and
geometry before and after relevant destructive operations.

Never use the real infrastructure disk or credentials as test inputs.
Add executable tests alongside each implemented recovery capability.
