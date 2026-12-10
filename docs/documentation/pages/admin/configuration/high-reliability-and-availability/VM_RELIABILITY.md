---
title: "Virtual machine fault tolerance and balancing"
permalink: en/admin/configuration/high-reliability-and-availability/vm-reliability.html
description: "Rebalancing virtual machines across nodes, diagnosing slow VMs, and the ColdStandby mechanism that restarts machines from a failed node."
search: VM rebalancing, ColdStandby, fault tolerance, slow VM
---

Node load changes over time, and nodes sometimes fail. Deckhouse Platform balances the placement of virtual machines (VMs) across nodes and restarts machines from a failed node, while metrics help you find out why a machine runs slowly.

## VM rebalancing

Over time, the distribution of virtual machines across nodes stops being even. The [`descheduler`](/modules/descheduler/) module restores the balance by moving VMs with [live migration](../../../glossary.html#live-migration), without interrupting them. Enable this module, and the distribution is maintained without your involvement.

Rebalancing solves two tasks:

- It evens out the load. The platform tracks the CPU utilization of each node and, when it exceeds 80%, moves some VMs to the nodes with a utilization at or below 50%. If the `metrics.k8s.io` API group is registered in the cluster, the utilization is calculated from actual consumption, otherwise from the sum of pod requests.
- It restores correct placement. The platform checks whether the current node meets the VM requirements and the rules of mutual [VM placement](../../../glossary.html#vm-placement). For example, if the rules forbid keeping certain VMs on the same node, the extra ones are moved.

The platform sets the rebalancing parameters itself: with the `descheduler` module enabled, it creates a [Descheduler](/modules/descheduler/cr.html#descheduler) named `virtualization` and selects in it only the machines that can be moved by live migration. How the eviction strategies work is covered in [Pod redistribution](../app-scaling/pod-eviction/scheduler.html#pod-redistribution).

You can view the rebalancing settings in the web interface or with the CLI:

{% tabs descheduler %}
{% tab "Web UI" %}

1. Go to **System** → **System Management** → **Cluster** → **Scheduling** → **Deschedulers**.
1. Open the `virtualization` object. The enabled strategies and their parameters are on the **Configuration** tab, the full manifest is on the **YAML** tab.

{% endtab %}
{% tab "CLI" %}

To view the rebalancing settings, run the following command:

```shell
d8 k get descheduler virtualization -o yaml
```

{% endtab %}
{% endtabs %}

To add your own rebalancing rules, create a separate Descheduler object as described in [Creating a Descheduler](../app-scaling/pod-eviction/scheduler.html#creating-a-descheduler). For the Descheduler to process virtual machines, set the following parameters in it:

- [`evictLocalStoragePods: true`](/modules/descheduler/cr.html#descheduler-v1alpha2-spec-evictlocalstoragepods): Without this parameter, VM pods are protected from eviction as pods with [local storage](../../../glossary.html#local-storage).
- [`podLabelSelector`](/modules/descheduler/cr.html#descheduler-v1alpha2-spec-podlabelselector) with the `vm.virtualization.deckhouse.io/live-migratable: "true"` label: Selects only the VMs that can be moved by live migration.

An example of a Descheduler that moves the VMs violating node affinity rules:

```yaml
apiVersion: deckhouse.io/v1alpha2
kind: Descheduler
metadata:
  name: vm-node-affinity
spec:
  evictLocalStoragePods: true
  podLabelSelector:
    matchLabels:
      vm.virtualization.deckhouse.io/live-migratable: "true"
  strategies:
    removePodsViolatingNodeAffinity:
      enabled: true
```

Rebalancing covers only the VMs that can leave their node by live migration. A VM that can't be live migrated, for example one with a passed-through device, is never moved by rebalancing, because the only other way off the node is a restart. Such a VM is restarted only during [node maintenance](../platform-scaling/node/vm-node-maintenance.html#restarting-virtual-machines-during-node-maintenance) and only with the permission of an administrator.

Each move of a VM during rebalancing runs as a [VirtualMachineOperation](/modules/virtualization/cr.html#virtualmachineoperation) object with the `evacuation-` name prefix. The events of the `descheduler` module and the "Descheduler / Workload Happiness" [dashboard](../../../glossary.html#dashboard) do not show such moves.

In your own Descheduler with the `lowNodeUtilization` strategy, the [`evictionLimits.node`](/modules/descheduler/cr.html#descheduler-v1alpha2-spec-strategies-lownodeutilization-evictionlimits-node) parameter limits the number of VMs that the strategy moves from one node at the same time.

## Diagnosing a slow VM

A slowdown of a virtual machine has two different causes. The guest OS is either busy with its own computations, or waiting for the node to give it processor time. From the outside both cases look the same, as a loaded processor of the machine.

The platform's metrics tell them apart, so you don't have to log in to the guest system. The "Virtualization VM Happiness" Grafana [dashboard](../../../glossary.html#dashboard) shows how long each machine waits for a processor and what it lacks, as well as which nodes are loaded more than the rest.

What to do next depends on which of the causes is confirmed.

- **The machine consumes its entire guaranteed processor share.** Moving it to another node doesn't help, because the same share is guaranteed there. Raise the [core fraction](../../../glossary.html#vm-core-fraction) [`.spec.cpu.coreFraction`](/modules/virtualization/cr.html#virtualmachine-v1alpha2-spec-cpu-corefraction) or reduce the number of virtual cores, so that the guest OS doesn't spread the load across the cores that get no processor time. With the `Auto` value, the platform picks the share from actual consumption, so you can't change it manually and have to change the number of cores or set an explicit percentage.
- **The machine waits for processor time without consuming its guaranteed share.** The node doesn't deliver the declared guarantee, and moving the machine to a less loaded node eliminates the delays.

The guarantee isn't absolute under [CPU oversubscription](../virtualization/cpu-oversubscription.html). Processor time is distributed between machines in proportion to their shares, so a machine with a few loaded cores among many competing ones can get less than it's guaranteed.

When freeing up a node, move the machine with the highest consumption rather than the one that has slowed down. Moving the main consumer frees the node resources, while moving the other machines has little effect.

Before a move, [check whether migration is possible](../platform-scaling/node/vm-node-maintenance.html#checking-vms-before-node-maintenance), so that freeing up a node doesn't turn into a restart of a machine. A machine held by its storage is in many cases moved along with its disks, while a machine with a passed-through device can't be moved by [live migration](../../../glossary.html#live-migration) at all.

Make sure as well that the cluster has a suitable node. The [VirtualMachineClass](/modules/virtualization/cr.html#virtualmachineclass) limits the choice to the nodes whose processors match the class. If only the current node is left on that list, migration is impossible under any resource shortage, and what's left is freeing up the node itself by moving the other machines off it, or assigning the machine a class with a wider choice of nodes.

The platform measures storage and network latency by comparison with the rest of the cluster rather than against a fixed threshold, because the same disk latency is normal for a replicated volume and indicates a problem for a local one. If the storage is equally slow across the cluster, moving a machine doesn't eliminate the delays.

## ColdStandby

The [ColdStandby](../../../glossary.html#coldstandby) mechanism returns a virtual machine to service after the failure of the node it was running on.

For the mechanism to work, meet two requirements:

- The [`.spec.runPolicy`](/modules/virtualization/cr.html#virtualmachine-v1alpha2-spec-runpolicy) [run policy](../../../glossary.html#vm-run-policy) of the virtual machine must be set to `AlwaysOnUnlessStoppedManually` or `AlwaysOn`.
- The [Fencing](/modules/node-manager/cr.html#nodegroup-v1-spec-fencing-mode) mechanism must be enabled on the nodes that run virtual machines.

Without [Fencing](../../../glossary.html#fencing), the mechanism doesn't work. An unavailable VM doesn't move in that case, but stays on the failed node and resumes together with it.

Here's the recovery sequence, using a cluster of three nodes, `master`, `workerA`, and `workerB`, where Fencing is enabled on both [worker nodes](../../../glossary.html#worker-node) and the `linux-vm` VM runs on `workerA`:

1. The `workerA` node fails, for example because of a power or network loss.
1. [Fencing](fencing.html) stops `workerA` and sets the `node.kubernetes.io/out-of-service` taint on it. The time depends on the fencing mode of the [node group](../../../glossary.html#node-group).
1. The fencing controller deletes the pods of `workerA`, including the pod of the `linux-vm` VM, and waits until the volumes of the node are detached.
1. The `linux-vm` VM starts on another suitable node, `workerB` in this example.

![ColdStandby mechanism diagram](../../../images/virtualization/coldstandby.png)
