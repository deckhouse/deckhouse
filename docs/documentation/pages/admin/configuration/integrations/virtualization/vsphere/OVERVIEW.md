---
title: Integration with VMware vSphere
permalink: en/admin/integrations/virtualization/vsphere/overview.html
lang: en
---

Deckhouse Platform integrates with VMware vSphere infrastructure. The specifications of virtual machines created as part of the cluster are described in the [VsphereInstanceClass](/modules/cloud-provider-vsphere/cr.html#vsphereinstanceclass) resource, and the cloud infrastructure parameters of the cluster are set in the [VsphereClusterConfiguration](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration) resource.

Key features:

- Provisioning and removal of virtual machines via the vCenter API. How this works for different node types is covered in the [vSphere resource management](node-management.html#vsphere-resource-management) section.
- Node placement across multiple Cluster objects ([`zones`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-zones)) of a single Datacenter ([`region`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-region)).
- Use of virtual machine templates with `cloud-init`. The image requirements and template preparation are covered in the [Connecting to and authorizing in VMware vSphere](authorization.html#preparing-the-virtual-machine-image) section.
- Support for networks with DHCP, static addressing, and additional interfaces. The resource layout is shown in the [Standard](layout.html#standard) section.
- Storage management. Provisioning root disks and PersistentVolume volumes on Datastores and CNS disks is described on the [Storage and load balancing](load-balancing-and-storage.html) page.
- Support for incoming traffic load balancing. The available options are described on the [Storage and load balancing](load-balancing-and-storage.html) page:
  - Via external load balancers.
  - Via MetalLB in the L2 and BGP modes.
  - Via NSX-T.
