# Implement read-only host inventory collection

Before implementing the bare-metal imaging tooling, implement a reusable Linux host inventory collector.

Read `AGENTS.md` and `docs/design.md`.

## Deliverables

- `inventory/collect-host.sh`
- `inventory/RUNBOOK.md`
- Applicable automated tests

## Requirements

- Use Bash and utilities commonly available on a minimal Debian installation.
- Support execution locally or remotely by streaming the script to `bash -s` over SSH.
- Require only one SSH session for remote collection.
- Do not require sudo, SSH key deployment, or package installation.
- Collect operating system, kernel, CPU, memory, block device, partition, filesystem, mount, PCI, network, and installed-package information.
- Capture exact storage sizes in bytes.
- Capture stable disk and partition identifiers.
- Prefer native structured JSON output where available.
- Use TSV for the installed-package manifest.
- Preserve original command output for other diagnostics.
- Include collection timestamp, hostname, collector version or revision when available, and collection status.
- Handle missing diagnostic utilities and insufficient permissions gracefully, recording unavailable information.
- Never collect passwords, private keys, environment secrets, or other credential contents.

## Output

Produce a tar archive containing the collected inventory files on stdout.

Send progress messages and diagnostics to stderr so they do not corrupt the archive stream.

Use a temporary RAM-backed directory where available for staging the collected files, and clean it up on exit.

Do not make lasting configuration changes on the target host.

Document how to capture the archive remotely, validate successful completion, extract it on the management workstation, and store the result privately.

## Testing and safety

Test successful collection, missing optional utilities, insufficient permissions, required command failures, archive validity, and cleanup.

Use disposable fixtures and mocked commands where appropriate.

Do not execute tests against actual infrastructure without authorization.

The collected data is deployment-specific and must be stored outside the public Hearthworks repository.

Keep this implementation focused on discovery. Do not introduce inventory databases, automatic Ansible inventory generation, or additional services.
