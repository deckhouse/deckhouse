---
title: Node management in VMware vSphere
permalink: en/admin/integrations/virtualization/vsphere/node-management.html
lang: en
---

Deckhouse Platform integrates with VMware vSphere infrastructure and uses [VsphereInstanceClass](/modules/cloud-provider-vsphere/cr.html#vsphereinstanceclass) resources
to describe the specifications of virtual machines created as part of the Kubernetes cluster.

Key features:

- Provisioning and removal of virtual machines via the vCenter API.
- Node placement across multiple clusters ([`zones`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-zones)) and datacenters ([`region`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-region)).
- Use of VM templates with `cloud-init`.
- Support for networks with DHCP, static addressing, and additional interfaces.
- Storage management: provisioning root disks and PVCs based on Datastore or CNS disks.
- Support for incoming traffic load balancing:
  - Via external load balancers.
  - Via MetalLB (in BGP mode).

{% alert level="info" %}
DP supports hybrid integration with VMware vSphere. For configuration details, see [Hybrid cluster with vSphere](../../hybrid/vsphere-hybrid.html) section.
{% endalert %}

## vSphere resource management

A cluster on vSphere uses nodes of four types:

- The platform automatically provisions, creates, and deletes nodes of the [`CloudEphemeral`](../../../../architecture/cluster-and-infrastructure/node-management/cloud-ephemeral-nodes.html) type. Their number is set in the [NodeGroup](/modules/node-manager/cr.html#nodegroup) resource, and the virtual machine parameters are described in the [VsphereInstanceClass](/modules/cloud-provider-vsphere/cr.html#vsphereinstanceclass) resource.
- Permanent nodes of the [`CloudPermanent`](../../../../architecture/cluster-and-infrastructure/node-management/cloud-permanent-nodes.html) type get their configuration from the VsphereClusterConfiguration resource. Changes are applied with the `dhctl converge` command. This type includes the cluster master nodes described in the [`masterNodeGroup`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-masternodegroup) section and the nodes of the groups from the [`nodeGroups`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nodegroups) section.
- Nodes of the [`CloudStatic`](../../../../architecture/cluster-and-infrastructure/node-management/cloud-static-nodes.html) type are vSphere virtual machines created manually or by third-party tools and connected to the cluster. They are managed by `cloud-controller-manager`, so such nodes get region and zone metadata, and when a virtual machine is deleted from vSphere, the Node object of this machine is deleted from the cluster.
- Nodes of the [`Static`](../../../../architecture/cluster-and-infrastructure/node-management/static-nodes.html) type run on bare metal servers or on virtual machines that are not managed by the cloud provider.

Adding nodes, changing their number, and deleting them are covered in the [Node management basics in Deckhouse Platform](/products/kubernetes-platform/documentation/v1/admin/configuration/platform-scaling/node/node-management.html) and [Adding and managing cloud nodes](/products/kubernetes-platform/documentation/v1/admin/configuration/platform-scaling/node/cloud-node.html) sections.

Examples of creating a node group and configuring virtual machine placement in vSphere are provided below.

## Nodes managed by CAPI

New `CloudEphemeral` node groups are managed by Cluster API (CAPI) by default. To create a group, define the virtual machine parameters in an instance class and reference it in the node group.

Before creating nodes, enable Distributed Resource Scheduler (DRS) in every Cluster assigned a zone tag. For setup instructions, refer to [Enabling DRS in vSphere Client](authorization.html#enabling-drs-in-vsphere-client).

### Creating a node group

The [VsphereInstanceClass](/modules/cloud-provider-vsphere/cr.html#vsphereinstanceclass) instance class defines virtual machine parameters, while the [NodeGroup](/modules/node-manager/cr.html#nodegroup) resource defines their number and placement zones.
The example creates a `worker` group of two nodes in one zone. Each node has two vCPUs, 4096 MiB of memory, and a 40 GiB root disk.

Example VsphereInstanceClass manifest:

```yaml
apiVersion: deckhouse.io/v1
kind: VsphereInstanceClass
metadata:
  name: worker
spec:
  numCPUs: 2
  memory: 4096
  rootDiskSize: 40
  template: <TEMPLATE_PATH>
  mainNetwork: <NETWORK_PATH>
  datastore: <DATASTORE_PATH>
```

Replace `<TEMPLATE_PATH>`, `<NETWORK_PATH>`, and `<DATASTORE_PATH>` with the virtual machine template, primary network, and Datastore paths relative to the Datacenter.
For example, the template path can be `dev/golden_image`, and the Datastore path can be `dev/lun_1`.
The [`rootDiskSize`](/modules/cloud-provider-vsphere/cr.html#vsphereinstanceclass-v1-spec-rootdisksize) value must not be smaller than the root disk size in the template.
To connect additional network interfaces, add their network paths to the [`additionalNetworks`](/modules/cloud-provider-vsphere/cr.html#vsphereinstanceclass-v1-spec-additionalnetworks) parameter.

Example NodeGroup manifest:

```yaml
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: worker
spec:
  nodeType: CloudEphemeral
  cloudInstances:
    classReference:
      kind: VsphereInstanceClass
      name: worker
    minPerZone: 2
    maxPerZone: 2
    zones:
      - <ZONE_TAG_NAME>
```

The [`cloudInstances.classReference`](/modules/node-manager/cr.html#nodegroup-v1-spec-cloudinstances-classreference) parameter references the `worker` instance class from the previous example.
Replace `<ZONE_TAG_NAME>` with the name of the zone tag assigned to the Cluster object.
The [`minPerZone`](/modules/node-manager/cr.html#nodegroup-v1-spec-cloudinstances-minperzone) and [`maxPerZone`](/modules/node-manager/cr.html#nodegroup-v1-spec-cloudinstances-maxperzone) parameters set the minimum and maximum number of nodes in each zone from the [`zones`](/modules/node-manager/cr.html#nodegroup-v1-spec-cloudinstances-zones) list.
When the values are equal, the platform maintains the specified number of nodes. To allow the group to scale automatically, increase `maxPerZone`.

1. Save the manifests to `vsphere-instance-class.yaml` and `node-group.yaml` and apply them:

   ```shell
   d8 k apply -f vsphere-instance-class.yaml -f node-group.yaml
   ```

1. Check that the group uses CAPI:

   ```shell
   d8 k get nodegroup worker -o jsonpath='{.status.engine}{"\n"}'
   ```

   The [`status.engine`](/modules/node-manager/cr.html#nodegroup-v1-status-engine) parameter must show `CAPI`:

   ```console
   CAPI
   ```

1. Wait for the group nodes to become ready:

   ```shell
   d8 k get nodes -l node.deckhouse.io/group=worker
   ```

   The group must contain two nodes with the `Ready` status.

### Virtual machine placement

To select a Datastore and Resource Pool for the group virtual machines, set the [`datastore`](/modules/cloud-provider-vsphere/cr.html#vsphereinstanceclass-v1-spec-datastore) and [`resourcePool`](/modules/cloud-provider-vsphere/cr.html#vsphereinstanceclass-v1-spec-resourcepool) parameters in its instance class.
The Datastore path is relative to the Datacenter and can include parent folders. The Resource Pool path is relative to the zone represented by a vSphere Cluster object.

1. Open the `worker` group instance class for editing:

   ```shell
   d8 k edit vsphereinstanceclass worker
   ```

1. Set the selected Datastore and Resource Pool in the `spec` section, keeping the other instance class parameters:

   ```yaml
   spec:
     datastore: <DATASTORE_PATH>
     resourcePool: <RESOURCE_POOL_PATH>
   ```

   Replace `<DATASTORE_PATH>` and `<RESOURCE_POOL_PATH>` with the selected Datastore and Resource Pool paths.
   Save the changes.

If `datastore` is omitted, the module uses the Datastore from the master node instance class. If `resourcePool` is omitted, the module uses the value from vSphere discovery data.

{% alert level="warning" %}
Changing these parameters causes the platform to recreate nodes in CAPI-managed groups that use this instance class.
{% endalert %}

### Nodes with multiple networks and resource limits

Virtual machines can connect to additional networks and have their resource consumption limited on the vSphere side.
In the example, the node connects to a storage network, and its CPU consumption is limited to 4000 MHz.

```yaml
apiVersion: deckhouse.io/v1
kind: VsphereInstanceClass
metadata:
  name: storage-worker
spec:
  numCPUs: 8
  memory: 16384
  rootDiskSize: 60
  template: <TEMPLATE_PATH>
  mainNetwork: <NETWORK_PATH>
  additionalNetworks:
    - <STORAGE_NETWORK_PATH>
  datastore: <DATASTORE_PATH>
  runtimeOptions:
    cpuLimit: 4000
    memoryReservation: 100
```

Replace `<STORAGE_NETWORK_PATH>` with the path to the additional network relative to the Datacenter.
The `<TEMPLATE_PATH>`, `<NETWORK_PATH>`, and `<DATASTORE_PATH>` placeholders specify the template, primary network, and Datastore paths relative to the Datacenter.

The [`cpuLimit`](/modules/cloud-provider-vsphere/cr.html#vsphereinstanceclass-v1-spec-runtimeoptions-cpulimit) parameter sets the CPU consumption limit in MHz.
The [`memoryReservation`](/modules/cloud-provider-vsphere/cr.html#vsphereinstanceclass-v1-spec-runtimeoptions-memoryreservation) parameter reserves memory as a percentage of the [`memory`](/modules/cloud-provider-vsphere/cr.html#vsphereinstanceclass-v1-spec-memory) value, and defaults to 80.

{% alert level="warning" %}
Setting `cpuLimit` too low slows the node down.
{% endalert %}

### vCenter tags

To find the cluster virtual machines in vSphere Client, open the `deckhouse-cluster-name` category and select the tag with the cluster UUID. Deckhouse Platform creates this tag and uses it for the virtual machines of nodes managed by CAPI.

For nodes managed by CAPI, the platform does not create the `deckhouse-node-role/<NODE_GROUP>-<ZONE>` tag. To get the nodes of an individual group in Kubernetes, run:

```shell
d8 k get nodes -l node.deckhouse.io/group=<NODE_GROUP_NAME>
```

Replace `<NODE_GROUP_NAME>` with the node group name.

## Removing CloudPermanent nodes in vSphere

Nodes of the [`CloudPermanent`](../../../../architecture/cluster-and-infrastructure/node-management/cloud-permanent-nodes.html) type are created based on the [node group](../../../../glossary.html#node-group) configuration specified in the [`nodeGroups`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nodegroups) section of the VsphereClusterConfiguration resource.

The [`replicas`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nodegroups-replicas) parameter defines the required number of virtual machines in the group. After the configuration is changed, run the `dhctl converge` command to start Terraform and bring the state of virtual machines in VMware vSphere in line with the specified number of replicas.

To reduce the number of nodes in a group, decrease the `replicas` value and run `dhctl converge`.

{% alert level="warning" %}
Do not remove the group definition from the [`nodeGroups`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nodegroups) section while the value of the [`replicas`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nodegroups-replicas) parameter is greater than zero.

If the group definition is removed before the number of replicas is reduced to zero, the Terraform state may become inconsistent with the state of virtual machines and disks in VMware vSphere. As a result, a subsequent `dhctl converge` run may fail and require manual state recovery.
{% endalert %}

### Reducing the number of nodes

To reduce the number of nodes in a `CloudPermanent` group:

1. Open the vSphere configuration for editing:

   ```shell
   d8 system edit provider-cluster-configuration
   ```

1. In the [`nodeGroups`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nodegroups) section, find the required group and decrease the value of the [`replicas`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nodegroups-replicas) parameter to the required number of nodes.

   For example, to reduce the number of nodes in the `worker` group from three to two, set `replicas: 2`:

   ```yaml
   nodeGroups:
   - name: worker
     replicas: 2
     zones:
     - zone-a
     instanceClass:
       numCPUs: 4
       memory: 8192
       template: Templates/ubuntu-24.04
       datastore: datastore-1
       mainNetwork: network-1
   ```

   Save the changes.

1. In the [DP installer container](/products/kubernetes-platform/documentation/v1/installing/#installing), apply the updated configuration:

   ```shell
   dhctl converge \
     --ssh-host <MASTER_NODE_IP> \
     --ssh-user <USERNAME> \
     --ssh-agent-private-keys /tmp/.ssh/<SSH_PRIVATE_KEY_NAME>
   ```

   {% alert level="info" %}
   Use an [installer](../../../../glossary.html#installer) container of the same [edition](../../../../glossary.html#edition) and version as the cluster.
   {% endalert %}

1. Wait for `dhctl converge` to complete and check the number of nodes in the group:

   ```shell
   d8 k get nodes -l node.deckhouse.io/group=<NODE_GROUP_NAME>
   ```

### Completely removing a node group

A `CloudPermanent` group must be removed in two stages. First, reduce the number of replicas to zero and wait for the nodes and virtual machines to be removed. You can then remove the group definition from the vSphere configuration.

To completely remove a `CloudPermanent` group:

1. Open the vSphere configuration for editing:

   ```shell
   d8 system edit provider-cluster-configuration
   ```

1. In the [`nodeGroups`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nodegroups) section, find the group to be removed and set `replicas: 0`. Do not remove the group definition at this stage. For example:

   ```yaml
   nodeGroups:
   - name: worker
     replicas: 0
     zones:
     - zone-a
     instanceClass:
       numCPUs: 4
       memory: 8192
       template: Templates/ubuntu-24.04
       datastore: datastore-1
       mainNetwork: network-1
   ```

   Save the changes.

1. In the [DP installer container](/products/kubernetes-platform/documentation/v1/installing/#installing), apply the updated configuration:

   ```shell
   dhctl converge \
     --ssh-host <MASTER_NODE_IP> \
     --ssh-user <USERNAME> \
     --ssh-agent-private-keys /tmp/.ssh/<SSH_PRIVATE_KEY_NAME>
   ```

1. Wait for `dhctl converge` to complete successfully and make sure that no nodes remain in the group:

   ```shell
   d8 k get nodes -l node.deckhouse.io/group=<NODE_GROUP_NAME>
   ```

   The command must not return any nodes from the group being removed.

   Also use vSphere Client to make sure that the virtual machines associated with the group have been removed.

1. Open the [cloud provider](../../../../glossary.html#cloud-provider) configuration again:

   ```shell
   d8 system edit provider-cluster-configuration
   ```

1. Remove the group definition from the `nodeGroups` section and save the changes.

1. Apply the configuration again:

   ```shell
   dhctl converge \
     --ssh-host <MASTER_NODE_IP> \
     --ssh-user <USERNAME> \
     --ssh-agent-private-keys /tmp/.ssh/<SSH_PRIVATE_KEY_NAME>
   ```

1. Make sure that the NodeGroup object has been removed:

   ```shell
   d8 k get nodegroup <NODE_GROUP_NAME>
   ```

   The command must return a message stating that the requested resource was not found.
