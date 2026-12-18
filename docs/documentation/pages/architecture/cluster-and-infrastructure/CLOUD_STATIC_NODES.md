---
title: CloudStatic node management
permalink: en/architecture/cluster-and-infrastructure/node-management/cloud-static-nodes.html
search: cloudstatic nodes
description: Architecture of the node-manager module for CloudStatic nodes.
---

This page describes the architecture of the [`node-manager`](/modules/node-manager/) module for [CloudStatic nodes](../../../glossary.html#cloud-static-node).

## Module architecture

{% alert level="info" %}
The following simplifications are made in the diagram:

* The diagram shows containers in different pods interacting directly with each other. In reality, they communicate via the corresponding Kubernetes Services (internal load balancers). Service names are omitted if they are obvious from the diagram context. Otherwise, the Service name is shown above the arrow.
* Pods may run multiple replicas. However, each pod is shown as a single replica in the diagram.
{% endalert %}

The Level 2 C4 architecture of the [`node-manager`](/modules/node-manager/) module and its interactions with other Deckhouse Platform components are shown in the following diagram:

![Node-manager architecture for CloudStatic nodes](../../../images/architecture/cluster-and-infrastructure/c4-l2-cloud-static-nodes.svg)

## Module components

{% alert level="info" %}
[Bashible](../../../glossary.html#bashible) is a key component of the Cluster & Infrastructure subsystem that enables the operation of the `node-manager` module. However, it is not part of the module itself, as it runs at the OS level as a system service. For Bashible details, refer to the [corresponding documentation section](bashible.html).
{% endalert %}

The module managing CloudStatic nodes consists of the following components:

1. **[Bashible-api-server](../../../glossary.html#bashible-api-server)**: A [Kubernetes Extension API Server](https://kubernetes.io/docs/tasks/extend-kubernetes/setup-extension-api-server/) deployed on [master nodes](../../../glossary.html#master-node). It generates bashible scripts from templates stored in custom resources. When kube-apiserver receives a request for resources containing [bashible bundles](../../../glossary.html#bashible-bundle), it forwards the request to bashible-api-server and returns the generated result. For more details about bashible and bashible-api-server, refer to the [corresponding documentation section](bashible.html).

1. **Node-controller** (Deployment): A controller that manages [NodeGroup](/modules/node-manager/cr.html#nodegroup) custom resources lifecycle. Node-controller performs the following operations:

   * Manages [NodeGroup](/modules/node-manager/cr.html#nodegroup) custom resources lifecycle.
   * Implements [NodeGroup](/modules/node-manager/cr.html#nodegroup) custom resources validating webhooks using the [Validating Admission Controllers](https://kubernetes.io/docs/reference/access-authn-authz/admission-controllers/) mechanism.
   * Implements [NodeGroup](/modules/node-manager/cr.html#nodegroup) and [Instance](/modules/node-manager/cr.html#instance) custom resources conversion webhooks.
   * Cleans up Node resource labels and taints that remain after the [bashible](bashible.html) first run to initialize the node.
   * Ensures [draining a node](https://kubernetes.io/docs/tasks/administer-cluster/safely-drain-node/).
   * Applies labels, taints and annotations from the [`spec.nodeTemplate`](/modules/node-manager/cr.html#nodegroup-v1-spec-nodetemplate) section of a NodeGroup custom resource to all Node resources belonging to it.
   * Calculates and updates a NodeGroup custom resource `status` subresource based on aggregated information obtained from the corresponding Node resources and infrastructure custom resources.
   * Sets the `spec.providerId = "static://"` attribute for Static type Node resources if it is missing.
   * Manages the node update lifecycle: approving updates, handling node disruptions, [draining a node](https://kubernetes.io/docs/tasks/administer-cluster/safely-drain-node/) and cleanup after a successful update.

   The component includes:

   * **node-controller**: Main container.
   * **kube-rbac-proxy**: Sidecar container providing an RBAC-based authorization proxy for secure access to controller metrics.

1. **Node-group-exporter** (Deployment): A component that exports NodeGroup resource metrics in Prometheus format, containing information about the number of nodes in each [node group](../../../glossary.html#node-group): the total number, the number of nodes in the `Ready` status, the number of nodes in error, the minimum and maximum number of nodes in the group, etc.

   The component includes:

   * **node-group-exporter**: Main container.
   * **kube-rbac-proxy** Sidecar container providing an RBAC-based authorization proxy for secure access to exporter metrics.

1. **Capi-controller-manager** (Deployment): Core controllers from the [Kubernetes Cluster API](https://github.com/kubernetes-sigs/cluster-api) project. Cluster API extends Kubernetes to manage clusters as custom resources within another Kubernetes cluster.

   The component includes:

   * **control-plane-manager**: Main container.
   * **kube-rbac-proxy**: Sidecar container providing an RBAC-based authorization proxy for secure access to controller metrics.

1. **Caps-controller-manager** (Deployment): CAPI Provider Static ([CAPS](../../../glossary.html#caps)), an implementation of a provider for declarative management of [static nodes](../../../glossary.html#static-node) (bare-metal servers or virtual machines) in the [Kubernetes Cluster API](https://github.com/kubernetes-sigs/cluster-api) project. It operates as an extension to capi-controller-manager.

   CAPS provides an additional abstraction layer over the existing Deckhouse Platform mechanism for automatic configuration and cleanup of static nodes using scripts generated for each node group. The component is not tied to a specific [cloud provider](../../../glossary.html#cloud-provider). For more details, refer to the [`node-manager` documentation](/modules/node-manager/#working-with-static-nodes).

1. **Fencing-agent** (DaemonSet) and **fencing-controller**: Components that implement the [fencing](../../../glossary.html#fencing) mechanism. The operation principles of both components are described in detail in the [`spec.fencing.mode`](/modules/node-manager/cr.html#nodegroup-v1-spec-fencing-mode) parameter description of the NodeGroup resource. For details on how the fencing mechanism handles different node types, refer to [FAQ](/modules/node-manager/faq.html#how-the-fencing-mechanism-handles-different-node-types) in the `node-manager` module documentation.

## Module interactions

The module interacts with the following components:

1. **Kube-apiserver**:

   * Works with Cluster API custom resources.
   * Manages Node and NodeGroup resources.
   * Authorizes metric requests.

1. Node filesystem:

   * `/dev/watchdog`: Sends signals to reset the [Watchdog timer](../../../glossary.html#watchdog).

1. Infrastructure:

    * Manages static nodes (partially, without provisioning).

The following external components interact with the module:

1. **Kube-apiserver**:

   * Executes validating and conversion webhooks of node-controller.
   * Executes mutating and validating webhooks of capi-controller-manager.
   * Forwards requests for bashible resources to bashible-api-server.

1. **Prometheus-main**:

   * Collects metrics from `node-manager` module components.

## Architecture features specific to CloudStatic nodes

1. Users create and configure nodes in the following ways:

   * Manually, using [bashible](../../../glossary.html#bashible) scripts preconfigured in Deckhouse Platform.
   * Manually, with the following node handover to CAPS for automated management.
   * Automatically, using CAPS.

1. **Capi-controller-manager** manages the lifecycle of the cluster and its nodes through higher-level custom resources, without directly provisioning infrastructure. It generates infrastructure-specific custom resources, leaving provisioning to the infrastructure provider (CAPS).
1. **Caps-controller-manager**: Component managing static nodes (partially, without provisioning).
1. **Csi-driver** is used to provision disks in the cloud infrastructure.
1. **Cloud-controller-manager** is used to provision load balancers and other infrastructure resources according to its specification.
1. **Infrastructure-provider** of a specific cloud is not required, as CAPS acts on its behalf.
1. Automatic node scaling is not supported.
