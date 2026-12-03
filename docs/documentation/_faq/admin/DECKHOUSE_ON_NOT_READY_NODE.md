---
title: Why is a deckhouse pod assigned to an unavailable or cordoned node?
subsystems:
  - deckhouse
lang: en
---

A `deckhouse` pod can be assigned to a node with `NotReady` or `SchedulingDisabled` and remain in the `Pending` state. This is expected behavior.

To examine this situation, use the following commands:

1. List the master nodes:

   ```shell
   d8 k get no | grep master
   ```

   Example output (one node is `NotReady` and scheduling onto it is disabled):

   <!-- markdownlint-disable MD031 -->
   ```console
   kube-stage-master-1    Ready                         control-plane,master   245d   v1.31.6
   kube-stage-master-2    Ready                         control-plane,master   245d   v1.31.6
   kube-stage-master-3    NotReady,SchedulingDisabled   control-plane,master   245d   v1.31.6
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

1. List the system pods:

   ```shell
   d8 k get po -n d8-system -owide
   ```

   Example output (one pod is assigned to the unavailable node and is `Pending`):

   <!-- markdownlint-disable MD031 -->
   ```console
   NAME                                                 READY   STATUS    RESTARTS      AGE     IP             NODE                  NOMINATED NODE   READINESS GATES
   deckhouse-6f645f95c5-mnj2g                           0/2     Pending   0             9m22s   <none>         kube-stage-master-3   <none>           <none>
   deckhouse-6f645f95c5-qwh4b                           2/2     Running   0             10m     10.7.1.11      kube-stage-master-1   <none>           <none>
   deckhouse-6f645f95c5-zdz2s                           2/2     Running   0             9m22s   10.7.1.12      kube-stage-master-2   <none>           <none>
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

No additional action is required in this situation.

In a cluster with several master nodes, deckhouse pods include a leader and standby replicas. The leader on an available node performs the work.
Replicas can be scheduled onto unavailable nodes. This placement is needed, in particular, during the early stages of Deckhouse Platform bootstrap, when a node is not fully ready yet.
It is enabled by the `operator: Exists` toleration on deckhouse pods.

To identify the leader, run:

```shell
d8 k -n d8-system get pods -l app=deckhouse,leader=true -o wide
```

Example output:

<!-- markdownlint-disable MD031 -->
```console
NAME                         READY   STATUS    RESTARTS   AGE   IP          NODE                  NOMINATED NODE   READINESS GATES
deckhouse-6f645f95c5-qwh4b   2/2     Running   0          55m   10.7.1.11   kube-stage-master-1   <none>           <none>
```
{: .nowrap-default }
<!-- markdownlint-enable MD031 -->

The following alerts can indicate problems in this situation:

- [`D8DeckhouseSelfTargetDown`](reference/alerts.html#deckhouse-d8deckhouseselftargetdown): Prometheus cannot scrape the Deckhouse metrics endpoint.
  This alert does not identify the exact cause. It can be caused by missing running pods, an unavailable endpoint, a network error, or a scrape error.
  During troubleshooting, check the pods, nodes, and Kubernetes events.
- [`D8DeckhouseSelfTargetAbsent`](reference/alerts.html#deckhouse-d8deckhouseselftargetabsent): The Deckhouse target is absent from Prometheus.

These alerts are suppressed during a regular Deckhouse Platform update so that temporary pod unavailability does not cause false positives.
