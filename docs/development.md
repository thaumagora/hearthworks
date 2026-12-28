# Development and CI

## First commit

Extract the scaffold into a new directory. Review the files and pick a
repository name. Initialize Git, inspect the staged diff, and push to
an empty GitHub repository:

```bash
git init -b main
git add .
git diff --cached --stat
git diff --cached
git commit -m "Seed infrastructure platform design and CI"
git remote add origin PUBLIC_REPOSITORY_URL
git push -u origin main
```

Replace the placeholder URL. Before publishing, choose a license if you
intend to grant others reuse rights; no license is selected by the
scaffold. Keep real deployment data in the separate private repository.

## Current hosted checks

The validation workflow runs on GitHub-hosted Ubuntu runners for pushes,
pull requests, and manual dispatch. It uses no deployment credentials,
privileged infrastructure access, or self-hosted runners.

- Bash syntax, ShellCheck and shfmt for tracked shell scripts.
- Bats for tests when they are present.
- Go formatting (`gofmt`), `go vet`, `go test -race`, Linux AMD64 static
  build, embedded VCS provenance validation, and binary `SHA256SUMS`
  verification for `baremetal/imaging/`.
- Markdownlint for project documentation.
- Gitleaks for committed Git history (redacted findings).

The Bash helper can also run on a clean local Git checkout with Bash,
Git, ShellCheck, shfmt, and Bats installed:

```bash
./scripts/ci/check-shell.sh
```

After adding a new script or test, stage it before checking so the tracked
file discovery includes it.

For equivalent local Go imaging checks:

```bash
(cd baremetal/imaging && test -z "$(gofmt -l .)" && go vet ./... && go test -race -count=1 ./...)
./baremetal/imaging/build.sh --dev --output-dir /tmp/hearthworks-image-dist
```

For equivalent local documentation and secret checks with Docker:

```bash
docker run --rm --network none -v "$PWD:/workdir:ro" \
  davidanson/markdownlint-cli2:v0.24.0 "**/*.md"

docker run --rm --network none --user "$(id -u):$(id -g)" \
  -v "$PWD:/repo:ro" ghcr.io/gitleaks/gitleaks:v8.30.1 \
  git --redact --log-opts=--all /repo
```

The history scan requires at least one Git commit. You can also run
Gitleaks in directory mode against the public working tree before the
initial commit. Never scan sensitive deployment data in public CI.

CI checks are validation only, not automatic deployment. Enable required
status checks/branch protection in GitHub if available for your chosen
repository settings. Dependabot is configured for GitHub Actions updates;
review changes before merging.

## Add gates as implementations arrive

- Ansible: pinned tool dependencies, ansible-lint, syntax checks with
  non-secret example inventory, then appropriate role/integration tests.
- Packer: format/validate templates with pinned required plugins.
- Terraform/OpenTofu: formatting and validation without applying plans,
  state, real inventory or provider credentials.
- Node/TypeScript: pnpm frozen-lockfile installs, lint, typecheck, tests.
- Go: formatting, vet, tests, and dependency review.
- KVM/ZFS: automated tests against disposable virtual disks and guests.
  Run real hypervisor/storage integration tests in a deliberately isolated
  local test environment until a suitable isolated CI runner is available.

Do not report unimplemented validations as passing checks.

## Runbook conventions

Each operation should have an adjacent `RUNBOOK.md` covering:

- Purpose and scope.
- Prerequisites and dependencies.
- Inputs, expected targets and safety guarantees.
- Procedure and exact implemented commands.
- Expected output and verification.
- Failure handling, rollback or recovery.

Keep the runbook and tooling synchronized. Mark planned interfaces and
unimplemented recovery commands explicitly. A runbook must not advertise
an operation that cannot actually be executed.
