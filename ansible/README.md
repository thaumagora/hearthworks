# Ansible

Status: planned. Add the first working host playbook and roles after
capturing the clean base OS.

Use shared roles for host and guest baseline configuration, with
purpose-specific roles composed explicitly. Install permanent packages
and configure services through Ansible, including Debian security
updates. Ordinary provisioning must not initialize or destroy storage.

Keep actual inventory in the private deployment repository. The
[inventory example](inventories/example/hosts.yml) demonstrates a
starting grouping convention, not executable infrastructure.

Add ansible-lint, syntax checks, pinned collections/tool dependencies
and relevant role tests when the first playbook is implemented.
