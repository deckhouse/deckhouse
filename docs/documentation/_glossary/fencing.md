---
title: Fencing
description: A mechanism that isolates a node that has lost connectivity with the cluster. The node is shut down and, if needed, its Node object is deleted, so that no workload keeps running on it in an undefined state.
lang: en
---

Fencing stops a node that has lost connection to the control plane using the watchdog timer. The fencing controller then sets the `node.kubernetes.io/out-of-service` taint on the stopped node, deletes its pods and, for a node that the cloud replaces, deletes the Node or the Machine object. Fencing is enabled per [node group](glossary.html#node-group) with the [`spec.fencing.mode`](/modules/node-manager/cr.html#nodegroup-v1-spec-fencing-mode) parameter of the NodeGroup. Fencing is required for the [ColdStandby](glossary.html#coldstandby) mechanism: without it an unavailable virtual machine stays on the failed node and resumes together with it.

For details, see ["Automatic evacuation of failed nodes (fencing)"](admin/configuration/high-reliability-and-availability/fencing.html).
