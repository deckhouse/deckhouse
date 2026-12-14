---
title: Layouts in VMware vSphere
permalink: en/admin/integrations/virtualization/vsphere/layout.html
lang: en
---

## Standard

The Standard [layout](../../../../glossary.html#layout) is intended for deploying a cluster within the vSphere infrastructure with full control over resources, networking, and storage.

Key features:

- Uses a vSphere Datacenter as a [`region`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-region).
- Uses a vSphere Cluster as a [`zones`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-zones).
- Supports multiple zones and node placements across zones.
- Supports using different datastores for disks and volumes.
- Supports network connectivity including additional network isolation (for example, MetalLB + BGP).

![Standard layout in vSphere](../../../../images/cloud-provider-vsphere/vsphere-standard.png)
<!--- Source: https://www.figma.com/design/T3ycFB7P6vZIL359UJAm7g/%D0%98%D0%BA%D0%BE%D0%BD%D0%BA%D0%B8-%D0%B8-%D1%81%D1%85%D0%B5%D0%BC%D1%8B?node-id=995-11345&t=Qb5yyWumzPiTBtfL-0 --->

Example configuration:

```yaml
apiVersion: deckhouse.io/v1
kind: VsphereClusterConfiguration
layout: Standard
provider:
  server: '<SERVER>'
  username: '<USERNAME>@<DOMAIN>'
  password: '<PASSWORD>'
vmFolderPath: dev
internalNetworkCIDR: 192.168.199.0/24
regionTagCategory: k8s-region
zoneTagCategory: k8s-zone
region: X1
masterNodeGroup:
  replicas: 1
  zones:
    - ru-central1-a
    - ru-central1-b
  instanceClass:
    numCPUs: 4
    memory: 8192
    template: dev/golden_image
    datastore: dev/lun_1
    mainNetwork: net3-k8s
nodeGroups:
  - name: khm
    replicas: 1
    zones:
      - ru-central1-a
    instanceClass:
      numCPUs: 4
      memory: 8192
      template: dev/golden_image
      datastore: dev/lun_1
      mainNetwork: net3-k8s
sshPublicKey: "<SSH_PUBLIC_KEY>"
zones:
  - ru-central1-a
  - ru-central1-b
```

Required parameters for the [VsphereClusterConfiguration](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration) resource:

- `layout` specifies the placement layout name. Only `Standard` is supported.
- `provider` specifies vCenter connection parameters.
- `region` specifies the tag assigned to the Datacenter object.
- `zoneTagCategory` and `regionTagCategory` specify the tag categories used to identify regions and zones.
- `zones` specifies the list of zones available for node placement.
- `masterNodeGroup` specifies the parameters of the master node group.
- `vmFolderPath` specifies the path to the folder where cluster virtual machines will be placed.
- `sshPublicKey` specifies the public SSH key used to access the nodes.

The [`internalNetworkCIDR`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-internalnetworkcidr) parameter is required for `CloudPermanent` node groups defined in [`nodeGroups`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nodegroups) and when configuring additional networks for master nodes through [`masterNodeGroup.instanceClass.additionalNetworks`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-masternodegroup-instanceclass-additionalnetworks).
Specify a subnet address, for example `192.168.199.0/24`.

{% alert level="info" %}
A Datastore with a zone tag must be connected to every ESXi host of that zone. If a Datastore is available from several zones, assign it the tags of all these zones.
{% endalert %}
