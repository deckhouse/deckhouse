---
title: "Node management basics in Deckhouse"
permalink: en/admin/configuration/platform-scaling/node/node-management.html
description: "Manage Kubernetes nodes in Deckhouse Platform with automatic scaling, updates, and maintenance. NodeGroup CRD configuration and node lifecycle management."
---

Deckhouse Platform supports the full lifecycle of node management:

- Automatic node scaling based on workload.
- Node updates and maintenance to keep them up to date.
- Centralized configuration management for [node groups](../../../../glossary.html#node-group) using the NodeGroup CRD.
- Support for various types of nodes: permanent, ephemeral, cloud-based, or bare-metal.

{% alert level="info" %}
Deckhouse Platform can operate on both bare-metal and cloud-based clusters, providing flexibility and scalability.
{% endalert %}

Node groups allow logical segmentation of the cluster infrastructure. In Deckhouse Platform, the following [NodeGroup](/modules/node-manager/cr.html#nodegroup) roles are commonly used:

- `master`: Control plane nodes.
- `front`: Nodes for routing HTTP(S) traffic.
- `monitoring`: Nodes for hosting monitoring components.
- `worker`: Nodes for user applications.
- `system`: Dedicated nodes for [system components](../../../../glossary.html#system-component).

Each group can have centralized configuration settings, including the Kubernetes version, resources, taints, labels, kubelet parameters, and more.

{% alert level="info" %}
Node management is only available for [clusters fully managed by Deckhouse Platform](../../../../glossary.html#dp-managed-cluster). This feature is not supported for Managed Kubernetes clusters.
{% endalert %}

## Automatic deployment and updates

Deckhouse Platform provides an automated mechanism for managing the lifecycle of nodes based on [NodeGroup](/modules/node-manager/cr.html#nodegroup) resources. Deckhouse Platform supports both initial node provisioning and updates when configuration changes, for both cloud and bare-metal clusters (if the `node-manager` module is enabled).

How it works:

1. A NodeGroup is the primary resource for managing groups of nodes. It defines the node type, number of nodes, resource templates, and key parameters (e.g., kubelet settings, taints, etc.).
1. When a NodeGroup is created or modified, the `node-manager` module automatically reconciles the node state with the specified configuration.
1. Updates occur without user intervention — outdated nodes are removed, and new ones are created automatically.

Let's take a look at automatic updates using the example of a kubelet version upgrade.

1. The user updates the `kubelet` section in the NodeGroup specification.
1. Deckhouse Platform detects that current nodes do not match the new configuration.
1. New nodes with the updated settings are created sequentially.
1. Old nodes are gradually removed from the cluster.

   ```yaml
   apiVersion: deckhouse.io/v1
   kind: NodeGroup
   metadata:
     name: worker-cloud
   spec:
     nodeType: CloudEphemeral
     cloudInstances:
       classReference:
         kind: AnotherCloudInstanceClass
         name: my-class
    ```

## Basic node and OS configuration

When nodes are created and joined to the cluster, Deckhouse Platform automatically performs a series of actions required for proper cluster operation:

- Installing and configuring a supported operating system.
- Disabling automatic package updates.
- Setting up logging and system parameters.
- Installing necessary packages and utilities.
- Configuring the `kubernetes-api-proxy` component to balance traffic between `kubelet` and API servers.
- Installing and configuring the container runtime (`containerd`) and `kubelet`.
- Registering the node with the Kubernetes cluster.

These actions are performed automatically when using `bootstrap.sh` or when connecting nodes via [StaticInstance](/modules/node-manager/cr.html#staticinstance) and [SSHCredentials](/modules/node-manager/cr.html#sshcredentials) resources.

### Disruptive updates

Some updates — for example, upgrading `containerd` or kubelet across multiple versions — require node downtime and may cause short-term disruption of system components (*[disruptive updates](../../../../glossary.html#disruptive-update)*).  
The application mode for such updates is configured via the [`disruptions.approvalMode`](/modules/node-manager/cr.html#nodegroup-v1-spec-disruptions-approvalmode) parameter:

- `Manual`: Manual approval mode for disruptive updates.  
  When a disruptive update is available, the [`NodeRequiresDisruptionApprovalForUpdate`](../../../../reference/alerts.html#node-manager-noderequiresdisruptionapprovalforupdate) alert is triggered.

  To approve the update, add the annotation `update.node.deckhouse.io/disruption-approved=` to each node in the group. Example:

  ```shell
  d8 k annotate node <NODE-NAME> update.node.deckhouse.io/disruption-approved=
  ```

  > **Important**: In this mode, the node is not drained automatically.  
  > If needed, perform the drain manually before applying the annotation.  
  >
  > To avoid issues during draining,
  > always use the `Manual` mode for [master node](../../../../glossary.html#master-node) groups.

- `Automatic`: Automatic approval mode for disruptive updates.  

  In this mode, the node is drained automatically before applying the update by default.  
  This behavior can be changed using the [`disruptions.automatic.drainBeforeApproval`](/modules/node-manager/cr.html#nodegroup-v1-spec-disruptions-automatic-drainbeforeapproval) parameter in the [node group](../../../../glossary.html#node-group) settings.

- `RollingUpdate`: A mode in which a new node with updated settings is created and the old one is removed.  
  Applicable only to cloud nodes.

  In this mode, an additional node is created in the cluster during the update.  
  This can be useful if the cluster lacks sufficient resources to temporarily relocate workloads from the updating node.

## Deckhouse Engine nodes

Deckhouse Engine nodes are combined into groups in the same way as other cluster nodes. A group is marked by the
[`spec.systemType: DeckhouseEngine`](/modules/node-manager/cr.html#nodegroup-v1-spec-systemtype)
parameter of the NodeGroup resource. Groups with `systemType: GenericOS` or without this parameter consist of
nodes configured by [bashible](../../../../architecture/cluster-and-infrastructure/node-management/bashible.html).

See the [Deckhouse Engine node architecture](../../../../architecture/cluster-and-infrastructure/node-management/deckhouse-engine.html) and the [Deckhouse Engine installation guide](../../../../installing/deckhouse-engine.html).

### Diagnostics without logging in to the node

You cannot log in to a Deckhouse Engine node over SSH. The node state is visible:

- In the status of the NodeConfig resource: conditions for each subsystem (disk mounts, containerd,
  kubelet, the image, and others) and the node phase.
- On the machine console: the `nodelet` screen with information about the node state,
  the maintenance portal address and network interfaces, and the full log on the serial
  console.
- In the node logs and files via a debug pod: run `d8 k debug node/<NODE_NAME> -it --image=<IMAGE>`.

If the node has lost connection to the cluster, you can use a maintenance portal at
`https://<NODE_ADDRESS>:50000` for troubleshooting and recovery. Log in with the one-time token from [`status.maintenanceToken`](/modules/node-manager/cr.html#nodeconfig-v1alpha1-status-maintenancetoken)
of the NodeConfig resource (the `nodeconfigs/sensitive` permission is required). You can change anything through the portal
only if the node has not received a response from the cluster API for more than a minute: for example, temporarily
fix the network or upload a corrected NodeConfig.

### Limitations

Consider the following limitations when configuring nodes:

- A Deckhouse Engine node cannot be configured with the NodeGroupConfiguration resource: everything the node needs
  is set via NodeConfig.
- The `systemType: DeckhouseEngine` parameter cannot be removed from a group or replaced with `GenericOS`. A group
  can become `DeckhouseEngine` only while it has no nodes configured by [bashible](../../../../glossary.html#bashible).

## Example of a system NodeGroup

[System nodes](../../../../glossary.html#system-node) are dedicated to running [system components](../../../../glossary.html#system-component).  
They are typically isolated using labels and taints to prevent user pods from being scheduled on them.  
System nodes can be either static or cloud-based.

Example:

```yaml
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: system
spec:
  nodeTemplate:
    labels:
      node-role.deckhouse.io/system: ""
    taints:
      - effect: NoExecute
        key: dedicated.deckhouse.io
        value: system
  nodeType: Static
```

## Example NodeGroupConfiguration descriptions

### Installing the cert-manager plugin for kubectl on master nodes

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: NodeGroupConfiguration
metadata:
  name: add-cert-manager-plugin.sh
spec:
  weight: 100
  bundles:
  - "*"
  nodeGroups:
  - "master"
  content: |
    if [ -x /usr/local/bin/kubectl-cert_manager ]; then
      exit 0
    fi
    curl -L https://github.com/cert-manager/cert-manager/releases/download/v1.7.1/kubectl-cert_manager-linux-amd64.tar.gz -o - | tar -zxvf - kubectl-cert_manager
    mv kubectl-cert_manager /usr/local/bin
```

## Werf configuration for ignoring the Ready status of a node group

[Werf](https://werf.io) checks the `Ready` status of resources and, if available, waits for the value to become `True`.

Creating (or updating) a NodeGroup resource in the cluster may take a significant amount of time (until all nodes become ready). When using werf (e.g., in CI/CD), this can lead to a build timeout.

To make werf ignore the NodeGroup status, add the following annotations to the [NodeGroup](/modules/node-manager/cr.html#nodegroup) resource:

```yaml
metadata:
  annotations:
    werf.io/fail-mode: IgnoreAndContinueDeployProcess
    werf.io/track-termination-mode: NonBlocking
```

## Settings for Static and CloudStatic NodeGroups

[Node groups](../../../../glossary.html#node-group) with types Static and [CloudStatic](../../../../glossary.html#cloud-static-node) are intended for managing manually created nodes — either physical (bare-metal) or virtual (in the cloud, but outside Deckhouse Platform automation). These nodes are connected manually or via [StaticInstance](/modules/node-manager/cr.html#staticinstance) and do not support automatic updates or scaling.

Configuration specifics:

- All update operations (e.g., kubelet updates, node restarts, replacements) must be performed manually or through external automation tools outside of Deckhouse Platform.

- It is recommended to explicitly set the desired kubelet version to ensure consistency across nodes, especially if they are added with different versions manually:

  ```yaml
  nodeTemplate:
     kubelet:
       version: "1.28"
  ```

- Node registration to the cluster can be performed either manually or automatically, depending on the configuration:
  - **Manual**: The user downloads the [bootstrap script](../../../../glossary.html#bootstrap-script), configures the server, and runs the script manually.
  - **Automatic ([CAPS](../../../../glossary.html#caps))**: When using [StaticInstance](/modules/node-manager/cr.html#staticinstance) and [SSHCredentials](/modules/node-manager/cr.html#sshcredentials), Deckhouse Platform automatically connects and configures the nodes.
  - **Hybrid approach**: A manually added node can be handed over to CAPS by using the annotation `static.node.deckhouse.io/skip-bootstrap-phase: ""`.

If the Cluster API Provider Static (CAPS) is enabled, the NodeGroup resource can use the `staticInstances` section. This allows Deckhouse Platform to automatically connect, configure, and, if necessary, clean up [static nodes](../../../../glossary.html#static-node) based on StaticInstance and SSHCredentials resources.

> In a [NodeGroup](/modules/node-manager/cr.html#nodegroup) of type Static or CloudStatic, you can explicitly specify the number of nodes using the `spec.staticInstances.count` parameter. This allows you to define the expected number of nodes — Deckhouse Platform uses this value for state monitoring and automation.

## Running Deckhouse Platform on an arbitrary node

To run Deckhouse Platform on an arbitrary node, configure the `deckhouse` module with the appropriate [`nodeSelector`](/modules/deckhouse/configuration.html) parameter and **do not** specify `tolerations`. The required `tolerations` will be set automatically in this case.

{% alert level="warning" %}
Only use nodes of type **CloudStatic** or **Static** to run Deckhouse Platform. Avoid using a `NodeGroup` that contains only a single node for running Deckhouse Platform.
{% endalert %}

Example module configuration:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: deckhouse
spec:
  version: 1
  settings:
    nodeSelector:
      node-role.deckhouse.io/deckhouse: ""
```
