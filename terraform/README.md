# Cloud infrastructure

Status: planned. Use provider-specific infrastructure definitions when
cloud lifecycle management becomes an active requirement. Existing
DigitalOcean instances can be managed by Ansible without first
recreating them.

Do not commit actual state, cloud credentials or real deployment
variables. Add Terraform/OpenTofu validation and a runbook with the
first implemented module.
