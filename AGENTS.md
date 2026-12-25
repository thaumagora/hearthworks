# Agent instructions

## Mission and source of truth

Build pragmatic, reproducible home-lab infrastructure. Read
[the design](docs/design.md) and the adjacent runbook before changing an
operation. The design is the current architectural contract, not a request to
implement every future feature.

The human and their design collaborator make architectural decisions outside
this repository as well. If instructions supplied for a task conflict with
the design, surface the discrepancy and update the relevant documentation
when the human confirms the change. Do not silently invent requirements.

## Work in small increments

- Identify the specific operation and its acceptance criteria.
- Inspect the repository and reuse existing conventions before adding code.
- Prefer a small working vertical slice over generic frameworks, speculative
  providers, empty modules, and abstraction layers.
- Change only what the task requires. Preserve unrelated edits.
- Implement, test, and update the adjacent runbook in the same change.
- Report what was implemented, tests actually run, limitations, and what still
  requires real hardware or operator verification.
- Never claim that a placeholder, dry run, or simulated test proves hardware
  behavior. Never claim CI passed without seeing a completed run.

## Safety is an implementation requirement

Treat the repository and its automation as capable of operating on real
machines. Never run destructive, privileged, remotely mutating, or
infrastructure-changing commands as a development test without explicit
operator approval for the particular target and action.

- Never initialize, format, destroy, import forcibly, repartition, overwrite,
  or replace real storage implicitly. Routine Ansible convergence must not
  perform destructive storage initialization.
- Destructive helper commands must have a read-only preflight, an explicit
  target, validated stable device identifiers and expected hardware identity,
  a dry-run mode, and explicit execution authorization.
- For disk operations, resolve the device, verify its parent disk, partition
  identifiers, type, geometry, and mount/use status. Refuse ambiguous targets,
  whole-disk destinations for partition restore, and any collision with
  persistent storage. Do not trust a transient name such as `/dev/sda`.
- Validate all inputs and artifacts before mutation; fail closed on unexpected
  conditions. Do not use force flags to bypass unexplained errors.
- Use disposable files, loop devices, and test VMs for integration tests.
  Never attach real host disks to a test guest.
- Preserve SSH access during remote network changes; a bridge migration needs
  an explicit recovery path. Do not alter the live management NIC during CI.
- Workloads must not start or write into fallback directories when their
  required persistent datasets are absent or incorrect.

## Tooling

- Bash is the default for small operational wrappers. Use
  `#!/usr/bin/env bash`, `set -euo pipefail` where appropriate, quoted
  expansions, arrays for constructed commands, and checked exit statuses.
  Avoid `eval`, unquoted interpolation, implicit destructive defaults, and
  parsing human-readable command output when structured output is available.
  Keep the operator-facing CLI explicit. Format with shfmt (2-space indent,
  indented case bodies) and lint with ShellCheck.
- Ansible is the authority for lasting host and guest configuration. Use
  idempotent modules where possible, handlers for controlled restarts, and
  inventory/group variables rather than hard-coded machine facts.
  Separate normal provisioning from initialization and recovery.
- Packer builds guest base images; Ansible also provisions and configures
  guests. Cloud-init may establish instance-specific bootstrap state.
- Use pnpm if Node.js/TypeScript scripting becomes useful. Commit the lockfile,
  pin the package-manager version, and use frozen-lockfile CI installs.
  Do not introduce Node just to wrap a few shell commands.
- Go is preferred for justified standalone, high-performance or concurrent
  tooling where Bash is no longer a good fit. Introduce a Go module only
  when a real implementation needs one.
- Terraform/OpenTofu may manage cloud resources later. No real state or
  deployment credentials belong in this repository.

## Data and security boundaries

This repository is intended to be public. Use obviously illustrative values
and reserved documentation domains/IP ranges in examples.

Never commit real host inventories, serial numbers, partition/pool
identifiers, IP addresses, private topology, credentials, encryption keys,
SSH private keys, backup images, Terraform state, or work logs containing
these values. Do not copy private deployment files into the public working
tree even if ignored. Use a separate local-only repository for deployment
inputs and a secure external mechanism for secrets and recovery material.

Review diffs for data leakage before staging. Do not weaken secret scanning
to silence a legitimate finding. Do not push, rewrite Git history, change
remotes, or execute public-repository workflows against live infrastructure
unless the operator explicitly asks.

## Documentation and tests

Put a `RUNBOOK.md` next to its operational tooling. Cover purpose,
prerequisites, inputs/targets, safety guarantees, steps, expected results,
verification, failure handling, and recovery. Mark unimplemented steps
as planned; never present hypothetical CLI commands as working interfaces.

For every new operational capability, add applicable tests. Include invalid
inputs and refusal paths, not merely the happy path. Image recovery tests
must demonstrate persistence preservation, not just successful boot.

Run the applicable checks in [development and CI](docs/development.md).
Do not add language/tool dependencies, placeholder tests, or inactive CI
jobs merely to fill the roadmap. When introducing a new technology, add its
relevant validation to CI in the same implementation change.

## Git and commit conventions

Always use [Conventional Commits](https://www.conventionalcommits.org/)
for commit messages (`<type>[optional scope]: <description>`), using
imperative mood and standard types such as `feat`, `fix`, `docs`, `test`,
`refactor`, `ci`, and `chore`. Keep the subject line concise (72 characters
or fewer) with no trailing period.
