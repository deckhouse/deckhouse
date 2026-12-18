---
title: Node management in VMware Cloud Director
permalink: en/admin/integrations/virtualization/vcd/node-management.html
lang: en
---

The number of nodes to be provisioned and their parameters are defined in the [NodeGroup](/modules/node-manager/cr.html#nodegroup) custom resource, where you also specify the name of the [instance class](../../../../glossary.html#instance-class) used for that group (the `cloudInstances.classReference` parameter). For the VCD [cloud provider](../../../../glossary.html#cloud-provider), the instance class is a custom resource called [VCDInstanceClass](/modules/cloud-provider-vcd/cr.html#vcdinstanceclass), which contains the specific configuration of the VMs.

The following is the example configuration of VCDInstanceClass for ephemeral nodes of the VMware Cloud Director cloud provider.

## Example configuration of VCDInstanceClass

```yaml
apiVersion: deckhouse.io/v1
kind: VCDInstanceClass
metadata:
  name: test
spec:
  rootDiskSizeGb: 90
  sizingPolicy: payg-4-8
  storageProfile: SSD-dc1-pub1-cl1
  template: MyOrg/Linux/ubuntu2204-cloud-ova
```

## Connecting nodes to additional networks

To connect nodes in a `CloudEphemeral` node group to additional networks, set the [`spec.additionalNetworks`](/modules/cloud-provider-vcd/cr.html#vcdinstanceclass-v1-spec-additionalnetworks) parameter in the [VCDInstanceClass](/modules/cloud-provider-vcd/cr.html#vcdinstanceclass) referenced by the group's [`cloudInstances.classReference`](/modules/node-manager/cr.html#nodegroup-v1-spec-cloudinstances-classreference) parameter.

For example, you can connect a separate network for [MetalLB](/modules/metallb/) IP address pools to [frontend nodes](/products/kubernetes-platform/documentation/v1/glossary.html#frontend-node).

The networks must already exist in the organization's virtual data center. Deckhouse Platform uses DHCP to obtain IP addresses for new network interfaces, so DHCP must be available on the additional networks. If the [`additionalNetworks`](/modules/cloud-provider-vcd/cr.html#vcdinstanceclass-v1-spec-additionalnetworks) parameter is omitted, Deckhouse Platform connects node virtual machines (VMs) only to the primary network.

Example [VCDInstanceClass](/modules/cloud-provider-vcd/cr.html#vcdinstanceclass) for connecting node VMs to the `additional-network` network in addition to the primary network:

{% offtopic title="Example VCDInstanceClass with an additional network" %}

```yaml
apiVersion: deckhouse.io/v1
kind: VCDInstanceClass
metadata:
  name: additional-networks
spec:
  storageProfile: SSD-dc1-pub1-cl1
  template: MyOrg/Linux/ubuntu2204-cloud-ova
  additionalNetworks:
    - additional-network
```

{% endofftopic %}

{% alert level="warning" %}
Changing the [`additionalNetworks`](/modules/cloud-provider-vcd/cr.html#vcdinstanceclass-v1-spec-additionalnetworks) parameter causes nodes to be recreated in all `CloudEphemeral` [node groups](/modules/node-manager/cr.html#nodegroup) that use this [VCDInstanceClass](/modules/cloud-provider-vcd/cr.html#vcdinstanceclass).
{% endalert %}
