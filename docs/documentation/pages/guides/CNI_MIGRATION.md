---
title: Switching CNI in the cluster
permalink: en/guides/cni-migration.html
description: Guide on switching (migrating) CNI in a Deckhouse Platform cluster.
lang: en
---

This document describes the procedure for changing the network plugin (CNI) in a Deckhouse Platform cluster. The tool used in Deckhouse Platform allows performing the automated migration (e.g., from Flannel to Cilium) with minimal application downtime and without a full restart of the cluster nodes.

{% alert level="danger" %}
* This guide is applicable for Deckhouse Platform version 1.76 and above. For Deckhouse Platform version 1.75 and earlier, use the [Switching CNI from Flannel or Simple bridge to Cilium](../admin/configuration/network/internal/flannel-simple-to-cilium.html) guide.
* The tool is not intended for switching to any (third-party) CNI.
* During the migration process, the target CNI module (`ModuleConfig.spec.enabled: true`) will be automatically enabled, which must be pre-configured by the cluster administrator.
{% endalert %}

{% alert level="warning" %}
* During the migration process, all pods in the cluster using the network (in PodNetwork) created by the current CNI will be restarted. This will cause an interruption in service availability. To minimize the risks of losing critical data, it is highly recommended to stop the operation of the most critical application services yourself before carrying out the work.
* It is recommended to carry out work during an agreed maintenance window.
* Before carrying out work, it is necessary to disable external cluster management systems (CI/CD, GitOps, ArgoCD, etc.) that may conflict with the process (e.g., trying to restore deleted pods prematurely or rolling back settings). Also, ensure that the cluster management system does not enable the old CNI module.
* The `vertical-pod-autoscaler` module is disabled for the duration of the migration. Its original configuration is restored in the `RestoringCluster` phase. Do not change the `vertical-pod-autoscaler` ModuleConfig until the migration is complete.
{% endalert %}

Supported CNI switching modes (rows are the current CNI, columns are the target CNI):

| Current CNI      | simple-bridge | flannel (hostgw) | flannel (vxlan) | cilium (native) | cilium (vxlan) |
| ---------------- | :-----------: | :--------------: | :-------------: | :-------------: | :------------: |
| simple-bridge    |      🟫       |        🟩        |       🟩        |       🟩        |       🟩       |
| flannel (hostgw) |      🟩       |        🟫        |       🟨        |       🟩        |       🟩       |
| flannel (vxlan)  |      🟩       |        🟨        |       🟫        |       🟩        |       🟩       |
| cilium (native)  |      🟩       |        🟩        |       🟩        |       🟫        |       🟨       |
| cilium (vxlan)   |      🟩       |        🟩        |       🟩        |       🟨        |       🟫       |

There are several methods to switch CNI in a Deckhouse Platform cluster, described below. Regardless of the method, prepare the [target CNI configuration](#preparing-cilium-with-native-routing) before starting the migration.

## Checking compatibility before switching to Cilium

{% alert level="warning" %}
**Custom networking applications may lose connectivity after the migration.** Test them in a cluster with the intended Cilium configuration before switching production traffic.

* If the [`keepalived`](/modules/keepalived/) module manages your virtual IP addresses (VIPs), arrange another way to serve those addresses before migration. The module is incompatible with [`cni-cilium`](/modules/cni-cilium/). For a custom Keepalived installation, verify that VRRP peers can communicate and that clients can reach the VIP after failover to a different node.
* Cilium replaces [`kube-proxy`](/modules/kube-proxy/) for Service traffic and [`network-policy-engine`](/modules/network-policy-engine/) for Kubernetes network policies. Check custom firewall rules, monitoring agents, and scripts that rely on the iptables chains created by either module. For example, Cilium does not create `KUBE-SVC-*` chains for Services.
* If a `NodePort` or `LoadBalancer` Service forwards traffic to pods with `hostNetwork: true`, use `bpfLBMode: SNAT`. The `DSR` mode does not support these endpoints. See the [module limitations](/modules/cni-cilium/#limitations) and the [Cilium documentation on replacing kube-proxy](https://docs.cilium.io/en/stable/network/kubernetes/kubeproxy-free/).
{% endalert %}

## Preparing Cilium with native routing

Use this configuration when switching from `simple-bridge` or Flannel in `HostGW` mode if all nodes share an L2 domain.

Keep the `cni-cilium` module disabled while the current CNI is running. The migration tool enables it. Before starting the migration, set the parameters in the `cni-cilium` ModuleConfig:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: cni-cilium
spec:
  enabled: false
  version: 1
  settings:
    tunnelMode: Disabled
    bpfLBMode: SNAT
    createNodeRoutes: true
    masqueradeMode: Netfilter
```

Parameters in the example:

* `tunnelMode: Disabled`: Traffic between pods is sent without tunneling.
* `createNodeRoutes: true`: Cilium creates routes to pods on other nodes.
* `bpfLBMode: SNAT`: Traffic from the client to the pod and back passes through NAT, and the sender's address is not preserved.
* `masqueradeMode: Netfilter`: Netfilter masquerades pod traffic that leaves the cluster. [EgressGateway](/modules/cni-cilium/cr.html#egressgateway) does not work in this mode: it requires the `BPF` mode.

## Method 1: Using the d8 network cni-migration command group of the d8 utility (automated switching)

The [d8](../cli/d8/reference/) utility provides a command group for managing the migration process.

### Starting the migration

To start the process, execute the `switch` command, specifying the target CNI (e.g., `cilium`, `flannel`, or `simple-bridge`):

```bash
d8 network cni-migration switch --to-cni cilium
```

This command will create the necessary resource in the cluster and start the migration controller. Deckhouse Platform will automatically deploy the necessary components: Manager and Agents in the `d8-system` namespace.

### Monitoring progress

To monitor the progress in real-time, use the command:

```bash
d8 network cni-migration watch
```

You will see a dynamic interface with the following information:

* **Current phase**: What exactly is happening at the moment (e.g., `CleaningNodes` or `RestartingPods`).
* **Progress**: List of successfully completed stages and current status of pending cluster actions.
* **Errors**: If a problem occurs on any node, it will be displayed in the `Failed Nodes` list.

Main phases of the process:

1. **Preparing**: Validating the request, temporarily disabling the `vertical-pod-autoscaler` module, and waiting for the environment to be ready (e.g., webhooks disabled).
1. **WaitingForAgents**: Waiting for migration agents to start on all nodes.
1. **EnablingTargetCNI**: Enabling the target CNI module in the Deckhouse Platform configuration.
1. **DisablingCurrentCNI**: Disabling the current CNI module.
1. **CleaningNodes**: Agents clean up the network settings of the current CNI on the nodes.
1. **WaitingTargetCNI**: Waiting for the new CNI pods (DaemonSet) to be ready.
1. **RestartingPods**: Restarting application pods to switch them to the new network.
1. **RestoringCluster**: Waiting for webhook pods to be ready and for admission webhooks to be re-enabled on all control-plane nodes, then restoring the original VPA configuration.
1. **Completed**: Migration successfully completed.

### Completion and cleanup

After the migration status changes to `Succeeded`, you must remove the migration resources (controllers and agents) so that they do not consume cluster resources. To do this, use the command:

```bash
d8 network cni-migration cleanup
```

## Method 2: Using the d8 k commands (manual switching)

The user has the option to manage the migration directly via the Kubernetes API.

### Starting the migration

Create a [CNIMigration](../reference/api/cr.html#cnimigration) resource (the example uses the `cni-migration.yaml` manifest) specifying the target CNI:

```yaml
---
apiVersion: network.deckhouse.io/v1alpha1
kind: CNIMigration
metadata:
  name: migration-to-cilium
spec:
  targetCNI: cilium
```

Apply the manifest in the cluster:

```bash
d8 k create -f cni-migration.yaml
```

### Monitoring progress

Monitor the status of the CNIMigration resource:

```bash
d8 k get cnimigration migration-to-cilium -o yaml -w
# OR
watch -n 1 "d8 k get cnimigration migration-to-cilium -o yaml"
```

Pay attention to the fields:

* `status.phase`: Current stage.
* `status.conditions`: Detailed history of transitions.
* `status.failedSummary`: List of nodes with errors.

For detailed diagnostics of a specific node, you can check its local resource:

```bash
d8 k get cninodemigrations
d8 k get cninodemigration NODE_NAME -o yaml
```

To view the logs of migration controllers in the cluster, execute the following commands:

```bash
d8 k -n d8-system get pods -o wide | grep cni-migration
d8 k -n d8-system logs cni-migration-manager-HASH
d8 k -n d8-system logs cni-migration-agent-HASH
```

### Completion and cleanup

After successful completion (the `CNIMigration` status shows condition `Type: Succeeded, Status: True`), delete the resource:

```bash
d8 k delete cnimigration migration-to-cilium
```

This action signals Deckhouse Platform to remove all previously created resources in the cluster.

## Troubleshooting

{% alert %}

The CNI switching tool does not evaluate the network connectivity of pods and cluster components after the CNI migration in the cluster.

{% endalert %}

### Agent does not start on a node

Check the status of the `cni-migration-agent` DaemonSet in the `d8-system` namespace. There may be taints on the node that are not covered by the agent's tolerations.

### Node stuck in CleaningNodes phase

Check the logs of the agent pod on the corresponding node:

```bash
d8 k -n d8-system logs cni-migration-agent-HASH
```

Possible reason: inability to delete CNI configuration files due to permissions, stuck processes, or failure to pass Webhooks verification.

### Target CNI pods do not start

If the target CNI (e.g., Cilium) is in `Init:0/1` status, check the logs of its init container `cni-migration-init-checker`. It waits for the node cleanup to complete. If cleanup is not finished (see the previous section), the new CNI will not start. In a critical situation, you can edit the Daemonset to remove the `cni-migration-init-checker` init container.

### Migration stuck

If the process has stopped and hasn't moved for a long time:

1. Check `failedSummary` in the `CNIMigration` status.
1. If there are problematic nodes that cannot be fixed (e.g., a node in NotReady status), you can temporarily remove this node from the cluster or try to reboot it.
