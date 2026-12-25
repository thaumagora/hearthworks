# Homelab Infrastructure

A small, hardware-independent infrastructure platform for building, operating,
and recovering Linux hosts and virtual machines across local and cloud
environments.

The goal is reproducibility and recoverability rather than high availability:
compute is replaceable, persistent state is explicit, and operations are
documented and tested.

## Start here

- [Project design](docs/design.md): architecture, decisions, scope, and roadmap.
- [Agent instructions](AGENTS.md): rules for implementing changes.
- [Private deployment setup](docs/private-deployment.md): keep real inventory
  and configuration outside this public repository.
- [Initial Debian installation](baremetal/install/RUNBOOK.md): first physical
  host.
- [Recovery imaging](baremetal/imaging/RUNBOOK.md): next implementation
  milestone; not yet automated.

## Repository map

| Path | Responsibility |
| --- | --- |
| `baremetal/` | Bootstrap, installation, and OS recovery |
| `inventory/` | Read-only Linux host discovery and inventory collection |
| `ansible/` | Shared host and guest configuration |
| `storage/` | Persistent storage lifecycle |
| `virtualization/` | VM lifecycle and virtual networking |
| `packer/` | Reusable guest base images |
| `terraform/` | Cloud infrastructure lifecycle |
| `scripts/ci/` | Local and CI validation helpers |
| `tests/` | Automated verification and recovery tests |
| `docs/` | Cross-cutting design and operating conventions |

This is the initial scaffold. Planned operations are explicitly identified as
such in their runbooks; the directories are not a claim that implementations
already exist.

## Development

Use a separate private deployment repository, with this repository pinned
as a Git submodule. Do not place real infrastructure configuration, secrets,
recovery images, or state files here.

Make focused changes, update adjacent runbooks, and test before merging.
See [development and CI](docs/development.md) for local checks and the hosted
workflow.

The project is intentionally not tied to any individual machine or provider.
