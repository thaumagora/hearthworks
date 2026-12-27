# Private deployment repository

Use two separate Git repositories. **Hearthworks** (this public
repository) is the reusable implementation. The private deployment
repository (for example, **The Coven**) is local-only and contains real
deployment inputs while pinning a specific Hearthworks commit. Both
repositories use Git SHA-256 object format (64-character commit hashes;
do not assume 40-character SHA-1 commit IDs).

## Initial setup

First create and push the public repository using your GitHub account.
From a separate parent directory, create the local deployment repository:

```bash
mkdir the-coven
cd the-coven
git init --object-format=sha256 -b main
git submodule add PUBLIC_REPOSITORY_URL platform
git -C platform checkout --detach REVIEWED_COMMIT_SHA
git add .gitmodules platform
git commit -m "Pin Hearthworks platform"
```

Replace the uppercase placeholders with your actual public remote URL and
reviewed commit SHA. Do not configure a remote for the private repository
unless you later deliberately choose a secure backup/hosting arrangement.

The submodule gitlink is the exact commit used, not a floating branch.
Git records its URL in `.gitmodules` and its commit in the parent tree.
The private working directory owns deployment inputs; the submodule
working tree should remain clean.

## Suggested private layout

```text
the-coven/
├── .gitmodules
├── .gitignore
├── platform/             # public Hearthworks submodule
├── inventory/            # real Ansible inventory
├── hosts/                # hardware-specific manifests
├── workloads/            # actual VM/service inputs
└── README.md             # private operating notes
```

Add directories as actual implementations need them. The public tooling
will accept external input paths; it must not require copying deployment
files into its own working tree.

Secrets, recovery images, and Terraform state require protected external
storage and are not ordinary private Git files. Use encrypted secrets or
references to a secret store, not plaintext credentials. Back up the
private repository, too; the submodule is not a copy of private inputs.

Suggested private ignore patterns include `.env*`, `*.tfstate*`,
`*.img*`, `*.partclone*`, `*.qcow2`, local secret/key directories, and
unmanaged artifact outputs. Adapt them to the actual deployment. Ignore
rules are defense in depth, not a confidentiality boundary.

## Reproduce the pinned tooling

After restoring or copying the private repository:

```bash
git submodule update --init --recursive
git submodule status
git -C platform rev-parse HEAD
```

Do not use `git submodule update --remote` for reproducible operations.

## Upgrade the platform deliberately

Review the public change, then in the private repository:

```bash
git -C platform fetch origin
git -C platform checkout --detach NEW_REVIEWED_COMMIT_SHA
git diff --submodule=log
git add platform
git commit -m "Update infrastructure platform pin"
```

Test compatible private inputs before applying changes to real machines.
To return to an earlier version, check out the relevant private commit
and run `git submodule update --init --recursive` again.

## Public repository guardrails

Keep the original public development checkout separate from the
submodule. Implement changes there, review and push them, and only
then update the private deployment pin. Use no actual inventory or
secret-bearing logs in public issues, pull requests or CI runs.
