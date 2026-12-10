---
title: "Automatic evacuation of failed nodes (fencing)"
permalink: en/admin/configuration/high-reliability-and-availability/fencing.html
description: "How fencing stops a node that lost the control plane and moves workloads off it, the fencing modes, how to enable fencing for a node group and the limitations."
search: fencing, watchdog, softdog, node failure, out-of-service taint, FencingSLAProfile, FencingFailedNodeState
relatedLinks:
  - title: "How ColdStandby works"
    url: vm-reliability.html#coldstandby
---

The [fencing](../../../glossary.html#fencing) mechanism protects the cluster from the effects of a lost connection between a node and the control plane. Fencing stops the unavailable node, and then Deckhouse Platform moves workloads off it. This prevents a simultaneous operation of multiple instances of a workload on several nodes, particularly StatefulSet pods or pods with ReadWriteOnce volumes.

## How fencing works

Fencing consists of two components:

- **fencing-agent**: Works on the cluster nodes, checks the control plane availability and manages the [watchdog timer](../../../glossary.html#watchdog).
- **fencing-controller**: Works on [master nodes](../../../glossary.html#master-node) and manages the workload migration from failed nodes.

The [`node-manager`](/modules/node-manager/) module deploys both of them when fencing is enabled for at least one [node group](../../../glossary.html#node-group).

When a node fails, fencing works in the following order:

1. The fencing-agent activates the watchdog timer (`/dev/watchdog`) on the node and resets it continuously while the node is connected to the control plane.
1. If the control plane connection is interrupted for longer than the threshold set by the fencing mode, the agent stops resetting the timer. Once the timer expires, there is a kernel panic and the node stops. If the control plane connection is restored before the timer expires, the agent resumes resetting the timer, and the node continues to work.
1. The agents of the other nodes detect the failure. One of nodes that keeps the connection to the control plane confirms that the failed node stopped.
1. After the confirmation, or when the failed node is silent for the time set by the fencing mode, the fencing-controller sets the `node.kubernetes.io/out-of-service` taint on the node.
1. The fencing-controller deletes the pods of the failed node, except the pods of DaemonSets and the [static pods](../../../glossary.html#static-pod), and waits until the volumes of the node are detached. After that, the workload including the StatefulSet pods and pods with ReadWriteOnce volumes can be started on other nodes.
1. After the workload is migrated, the fencing-controller works depending on the node type:
   - [`CloudEphemeral`](/modules/node-manager/cr.html#nodegroup-v1-spec-nodetype): It deletes the Node or Machine object, and the [cloud provider](../../../glossary.html#cloud-provider) creates a new machine.
   - Other node types, including the master nodes: It keeps the node stopped with the taint until it is restarted. When a node returns to the cluster, the fencing-controller removes the taint automatically.

Additional details available in the FAQ of the `node-manager` module:

- [Conditions in which the controller sets the taint, the incident phases and the alerts](/modules/node-manager/faq.html#how-the-fencing-mechanism-handles-different-node-types)
- [Setting up fencing for a node group](/modules/node-manager/faq.html#how-do-i-set-up-fencing-for-a-node-group)
- [Fencing on master nodes](/modules/node-manager/faq.html#how-does-fencing-work-on-master-nodes)

## Fencing modes

A fencing mode defines a timeout when the connection to the control plane is lost, as well as the rate of response to a node failure. Each mode corresponds to a built-in FencingSLAProfile:

| Mode | Control plane lost connection threshold | Failure response | Availability in Deckhouse Platform |
| --- | --- | --- | --- |
| `Critical` | 4.15 s | About 12 s | Commercial [editions](../../../glossary.html#edition) |
| `Normal` | 9.1 s | About 30 s | All editions |
| `Slow` | 20.2 s | About 60 s | All editions |
| `Disabled` | — | — | All editions |

Fencing is `Disabled` by default. In Open/Community Edition, a group with the `Critical` mode works as `Normal`.

The faster fencing reacts to the lost connection, the higher is a risk of a false node stop when the cluster operates slowly. For node groups with an unstable network or a heavy load, use the `Slow` mode.

The `Watchdog` mode is deprecated and works as `Slow`. The `spec.fencing.watchdog.timeout` parameter is deprecated and ignored.

## Enabling fencing

Before you enable fencing, make sure that the following conditions are met:

- The cluster has more than one master node. Deckhouse Platform does not let you turn on fencing in a cluster with one master node.
- The `8500` port for TCP and UDP is open between the InternalIP addresses of all cluster nodes. The fencing agents use it to detect failures. For the other required ports, refer to the ["Network interaction of the platform components"](../../../reference/network_interaction.html).

To enable fencing, set the mode in the [`spec.fencing.mode`](/modules/node-manager/cr.html#nodegroup-v1-spec-fencing-mode) parameter of a NodeGroup.

The following example enables the `Normal` mode for the `worker` node group:

```yaml
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: worker
spec:
  nodeType: Static
  fencing:
    mode: Normal
```

The fencing-agent runs on all nodes of the cluster, but enables the watchdog timer only on the nodes of the groups with a mode other than `Disabled`. On the nodes of the other groups, the agent only takes part in failure detection.

### Verifying fencing

To check that [fencing](../../../glossary.html#fencing) works, list the nodes with the state of the `Fencing` condition. The command and the description of its output are available in the [FAQ of the `node-manager` module](/modules/node-manager/faq.html#how-do-i-check-the-fencing-state-of-the-nodes).

To view the nodes that have the fencing incidents registered for, run the following command:

```shell
d8 k get fencingfailednodestates
```

If the command returns no objects, it means there are no registered fencing incidents.

## Limitations

Take the following limitations into account before you enable fencing:

| Limitation | Details |
| --- | --- |
| A temporary unavailability of the control plane | When the control plane connection is interrupted, the nodes may remain operational for up to 7.35 s in the `Critical` mode, 21.6 s in `Normal` and 45.7 s in `Slow`. If the connection is lost for longer than that, nodes with an activated [watchdog timer](../../../glossary.html#watchdog) can stop |
| A stopped node does not restart | Deckhouse Platform sets `kernel.panic=0` on the nodes of the groups with enabled fencing. Start a stopped node manually. If etcd runs on the node, return the node to the etcd cluster manually as well |
| Changing the mode | Deckhouse Platform does not let you change the mode of a [node group](../../../glossary.html#node-group) while at least one node of the group has a FencingFailedNodeState object. Wait until the incident ends |
| Hard lockup of the kernel | The `softdog` module is a timer of the kernel that it protects. If the kernel has a hard lockup, the node does not stop. For details, refer to the [FAQ of the `node-manager` module](/modules/node-manager/faq.html#what-are-the-limits-of-softdog) |
| Delay on [master node](../../../glossary.html#master-node) failure processing | When a master node fails, the taint is set later than on a [worker node](../../../glossary.html#worker-node). Usually after an additional delay of 10–20 seconds |
