# Virtual machine lifecycle

Status: planned. The initial scaffold does not create VMs.

Implement a working KVM/QEMU/libvirt flow before abstracting additional
providers. The first lifecycle operations will be:

- Build/retrieve a reusable base image.
- Create a VM (virtual hardware, disk, network and domain).
- Provision identity, access and common configuration.
- Configure workload roles with Ansible.
- Start, stop, verify, reconcile, export, recover and retire.

Support NAT and LAN bridge networking as first-class choices. A bridge
requires a suitable physical uplink and a tested management-network
recovery plan. NAT does not isolate untrusted workloads from outbound
networks. Document actual helper commands and manifest inputs when
the first VM workflow is implemented.

Keep persistent state and machine-specific inputs outside the public
repository. See the [design](../docs/design.md).
