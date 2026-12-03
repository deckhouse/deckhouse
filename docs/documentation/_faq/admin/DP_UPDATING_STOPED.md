---
title: |
  Why can a Deckhouse Platform update stop if a deckhouse pod is Terminating?
lang: en
---

The `deckhouse` Deployment uses the `Recreate` update strategy: old replicas are deleted first, and new ones are created afterwards.
If an old replica is on an unavailable or cordoned node and remains in the `Terminating` state, Kubernetes cannot confirm its deletion because the kubelet is unavailable.
As a result, the update stops even when other master nodes are available and their replicas are running.

To continue the update:

1. Check the node status:

   ```shell
   d8 k get nodes
   ```

   Example output (one master node is unavailable):

   <!-- markdownlint-disable MD031 -->
   ```console
   NAME                  STATUS                      ROLES                  AGE  VERSION
   kube-stage-master-1   Ready                       control-plane,master   245d v1.31.6
   kube-stage-master-2   Ready                       control-plane,master   245d v1.31.6
   kube-stage-master-3   NotReady,SchedulingDisabled control-plane,master   245d v1.31.6
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

1. Check the pod status:

   ```shell
   d8 k -n d8-system get pods -l app=deckhouse -o wide
   ```

   Example output (one pod is stuck in the `Terminating` state on the unavailable node):

   <!-- markdownlint-disable MD031 -->
   ```console
   NAME                         READY   STATUS      RESTARTS   AGE   IP          NODE                  NOMINATED NODE   READINESS GATES
   deckhouse-6f645f95c5-mnj2g   0/2     Terminating 0          2h    10.7.1.13   kube-stage-master-3   <none>           <none>
   deckhouse-6f645f95c5-qwh4b   2/2     Running     0          2h    10.7.1.11   kube-stage-master-1   <none>           <none>
   deckhouse-6f645f95c5-zdz2s   2/2     Running     0          2h    10.7.1.12   kube-stage-master-2   <none>           <none>
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

1. Force-delete the pod stuck in the `Terminating` state:

   ```shell
   d8 k -n d8-system delete pod <POD_NAME> --grace-period=0 --force
   ```
