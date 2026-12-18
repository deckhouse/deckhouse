---
title: Storage and load balancing in Basis Dynamix
permalink: en/admin/integrations/private/dynamix/load-balancing-and-storage.html
---

## Storage

Make sure the selected storage policy is available to the account and has the `ENABLED` status.

A storage policy defines node disk placement in Basis Dynamix by specifying the available storage endpoints (SEPs), pools, and input/output operations per second (IOPS) limit.
Set the [`storagePolicy`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storagepolicy) parameter in DynamixClusterConfiguration at the same level as [`masterNodeGroup`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-masternodegroup).
To select a specific SEP and pool, set the [`storageEndpoint`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storageendpoint) and [`storagePool`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storagepool) parameters at that level.
To use [`storagePool`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storagepool), you must set [`storageEndpoint`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storageendpoint). Use the names from Basis Dynamix:

| Parameter | Placement |
| --- | --- |
| [`storagePolicy`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storagepolicy) | Basis Dynamix chooses a SEP and pool within the policy |
| [`storagePolicy`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storagepolicy), [`storageEndpoint`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storageendpoint) | Basis Dynamix chooses a pool within the specified SEP |
| [`storagePolicy`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storagepolicy), [`storageEndpoint`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storageendpoint), [`storagePool`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storagepool) | The disk is placed in the specified SEP and pool |

To override placement for a [node group](../../../../glossary.html#node-group), set [`storagePolicy`](/modules/cloud-provider-dynamix/cr.html#dynamixinstanceclass-v1-spec-storagepolicy) in [`masterNodeGroup.instanceClass`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-masternodegroup-instanceclass-storagepolicy), [`nodeGroups[].instanceClass`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-nodegroups-instanceclass-storagepolicy), or [DynamixInstanceClass](/modules/cloud-provider-dynamix/cr.html#dynamixinstanceclass-v1-spec-storagepolicy).
To select a SEP or pool in an instance class, you must set the [`storagePolicy`](/modules/cloud-provider-dynamix/cr.html#dynamixinstanceclass-v1-spec-storagepolicy) parameter.
If the instance class specifies only [`storagePolicy`](/modules/cloud-provider-dynamix/cr.html#dynamixinstanceclass-v1-spec-storagepolicy), Basis Dynamix chooses a SEP and pool within that policy.
If the instance class has no [`storagePolicy`](/modules/cloud-provider-dynamix/cr.html#dynamixinstanceclass-v1-spec-storagepolicy), the group inherits all three cluster parameters.

These settings apply to boot disks and master etcd disks.
Application volume placement is determined by the StorageClass when the volume is created.
The [`rootDiskSizeGb`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-masternodegroup-instanceclass-rootdisksizegb) parameter sets the root disk size of each node in GiB.

Example node disk placement settings in DynamixClusterConfiguration:

```yaml
storagePolicy: storage_policy01
storageEndpoint: tnas_de_shared
storagePool: pool_bwp_sdn
masterNodeGroup:
  replicas: 1
  instanceClass:
    rootDiskSizeGb: 50
```

For every `ENABLED` storage policy available to the account, Deckhouse Platform creates StorageClasses for the policy, its SEPs, and pools.
The StorageClass naming rules, limitations, and exclusions from automatic creation are described in the [module FAQ](/modules/cloud-provider-dynamix/faq.html#which-storageclasses-does-deckhouse-platform-create).
For a custom StorageClass example, see [Creating a StorageClass with specific placement](/modules/cloud-provider-dynamix/faq.html#how-do-i-create-a-storageclass-with-specific-placement).

{% alert level="info" %}
Disable a storage policy in Basis Dynamix only when the cluster nodes and volumes no longer use it. When a policy is disabled, Deckhouse Platform detaches it from the [cluster resource group](/modules/cloud-provider-dynamix/environment.html#storage-policies-in-the-cluster-resource-group) and deletes the StorageClasses created for it.
{% endalert %}

### Changing disk placement

Changing [`storagePolicy`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storagepolicy), [`storageEndpoint`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storageendpoint), or [`storagePool`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storagepool) triggers recreation of nodes of the [`CloudEphemeral`](/modules/node-manager/cr.html#nodegroup-v1-spec-nodetype) type.
Changing these parameters in a DynamixInstanceClass recreates the nodes of groups using that resource.
Changing the shared DynamixClusterConfiguration parameters recreates the nodes of all groups, including groups with placement settings in their instance class.

Recreation also occurs when an instance class parameter is removed even if its value matched the inherited cluster value.
Deckhouse Platform does not recreate [master nodes](../../../../glossary.html#master-node) or nodes of the [`nodeGroups`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-nodegroups) groups. New values apply to them only on creation.
Changing a StorageClass does not move existing volumes.

## Load balancing

The Basis Dynamix platform doesn't provide a built-in load balancer. To handle inbound traffic to a Deckhouse Platform cluster, the following approaches are recommended:

1. An external load balancer. If your infrastructure has an external load balancer (hardware or software), configure it to forward ports 80 and 443 to the cluster's [frontend nodes](../../../../glossary.html#frontend-node).

1. Using MetalLB. You can use MetalLB in L2 mode to provide fault-tolerant load balancing.

Recommendations:

- Allocate a separate L2 network with DHCP and internet access.
- Configure the IP address range MetalLB will announce addresses from.
- Make sure this network is connected to the cluster's frontend nodes.
- Leave the network interfaces empty in the VirtualMachine Template configuration. Deckhouse Platform creates them automatically.

{% alert level="info" %}
Support for BGP mode depends on the network infrastructure and isn't guaranteed on Basis Dynamix.
{% endalert %}

### Configuring a Service of the LoadBalancer type

To configure a Service of the LoadBalancer type, add the following annotations to the Service manifest:

```yaml
metadata:
  annotations:
    dynamix.cpi.flant.com/internal-network-name: <internal_name>
    dynamix.cpi.flant.com/external-network-name: <external_name>
```

Both annotations are required:

- `dynamix.cpi.flant.com/internal-network-name`: The name of the internal network in Basis Dynamix
- `dynamix.cpi.flant.com/external-network-name`: The name of the external network in Basis Dynamix

The terms "internal network" and "external network" are used in the context of Basis Dynamix. The external network doesn't have to be public and may use private IP addresses.

If one of the annotations isn't specified, `cloud-controller-manager` fails to process the Service with an error.
