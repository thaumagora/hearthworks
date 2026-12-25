# Persistent storage lifecycle

Status: planned. No storage mutation scripts exist yet.

Keep workload persistence in an explicitly identified ZFS pool, initially
on a dedicated partition or separate disk if available. Normal host
provisioning installs the tooling but does not create or destroy pools.

Implement separate initialize, import/recover, and export operations.
Initialization is destructive and must require validated device identity
and explicit operator authorization. Recovery must validate the expected
pool and datasets, and workload services must remain stopped when the
correct storage is unavailable.

Keep stable mount paths (proposed `/srv/lab`) independent of physical
storage. Important data and keys have protected off-host copies.
See the [design](../docs/design.md) for constraints.
