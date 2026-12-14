---
title: Cloud-provider-vsphere module
permalink: en/architecture/cluster-and-infrastructure/cloud-providers/cloud-provider-vsphere.html
lang: en
search: cloud-provider-vsphere, cloud provider vsphere, vmware vsphere
description: Architecture of the cloud-provider-vsphere module in Deckhouse Platform.
---

The `cloud-provider-vsphere` module is responsible for interacting with the [VMware vSphere](https://www.vmware.com/products/cloud-infrastructure/vsphere) cloud resources. It allows the [`node-manager`](/modules/node-manager/) module to use VMware vSphere resources for provisioning nodes for the specified [node group](/modules/node-manager/cr.html#nodegroup).

For more details about the module configuration, refer to [the corresponding documentation](/modules/cloud-provider-vsphere/) section.

## Module architecture

{% alert level="info" %}
The following simplifications are made in the diagram:

* The diagram shows containers of different system components interacting directly with each other. In reality, they communicate via the corresponding Kubernetes Services (internal load balancers). Service names are omitted if they are obvious from the diagram context. Otherwise, the Service name is shown above the arrow.
* System components may run in multiple replicas. However, each component is shown as a single replica in the diagram.
{% endalert %}

The Level 2 C4 architecture of the [`cloud-provider-vsphere`](/modules/cloud-provider-vsphere/) module and its interactions with other components of Deckhouse Platform are shown in the following diagram:

![Cloud-provider-vsphere architecture](../../../images/architecture/cluster-and-infrastructure/c4-l2-cloud-provider-vsphere.svg)

## Module components

The module consists of the following components:

1. The `cloud-controller-manager` component uses [Kubernetes vSphere Cloud Provider](https://github.com/kubernetes/cloud-provider-vsphere). It is an implementation of [cloud controller manager](https://kubernetes.io/ru/docs/concepts/architecture/cloud-controller/) for VMware vSphere. It provides interaction with the VMware vSphere cloud and performs the following functions:

   * Implements a 1:1 relationship between a Node resource in Kubernetes and a virtual machine in a [cloud provider](../../../glossary.html#cloud-provider). To do this:

     * It fills the `spec.providerID` field and node addresses in the Node resource.
     * It checks for a virtual machine in the cloud and deletes the Node resource in the cluster if it is missing.

   * When creating a `LoadBalancer` Service resource in Kubernetes, it creates a load balancer in the cloud that routes traffic from outside into the cluster nodes.

   For more details about cloud-controller-manager, refer to [the Kubernetes documentation](https://kubernetes.io/docs/concepts/architecture/cloud-controller/).

   It consists of a single container:

   * **vsphere-cloud-controller-manager**.

1. The `cloud-data-discoverer` component is responsible for collecting data from the cloud provider's API and providing it as a `kube-system/d8-cloud-provider-discovery-data` Secret. This secret contains the parameters of a specific cloud used by other components of the `cloud-provider-vsphere` module.

   It consists of the following containers:

   * The `cloud-data-discoverer` container is the main container.
   * The `kube-rbac-proxy` container is a sidecar container providing an RBAC-based authorization proxy for secure access to the cloud-data-discoverer metrics.

1. **[CSI driver](../../../glossary.html#csi-driver) (vsphere)** is an implementation of the CSI driver for VMware vSphere. To study the `cloud-provider-vsphere` CSI driver architecture, refer to [the corresponding documentation](../../storage/csi-drivers/csi-driver-vsphere.html) section.

   In the default mode, the CSI driver (vsphere) supports volume snapshots, so the `csi-controller` system component includes the `snapshotter` ([external-snapshotter](https://github.com/kubernetes-csi/external-snapshotter)) sidecar container. To create snapshots, enable the [`snapshot-controller`](/modules/snapshot-controller/) module. It adds VolumeSnapshot resources to the cluster, and the `cloud-provider-vsphere` module creates a VolumeSnapshotClass named `vsphere` for them. Volume snapshots are not supported in the legacy CSI driver mode.

## Module interactions

The module interacts with the following components:

1. **Kube-apiserver**:

    * Watches for PersistentVolumeClaim and VolumeAttachment custom resources.
    * Creates the `kube-system/d8-cloud-provider-discovery-data` Secret.
    * Synchronizes Kubernetes nodes with cloud virtual machines.
    * Watches for `LoadBalancer` services.
    * Authorizes the requests for metrics.

1. **VMware vSphere**:

    * Collects cloud parameters.
    * Gets `providerID` and other information about the virtual machines that are cluster nodes.
    * Manages load balancers.
    * Manages disks.

The following external components interact with the module:

* The `prometheus-main` component collects `cloud-data-discoverer` metrics.

Indirect interactions:

1. The `cloud-provider-vsphere` module provides [`node-manager`](/modules/node-manager/) with following artifacts:

   * Provider-specific custom resource templates to be used by `cloud-provider-vsphere` to create virtual machines in the cloud.
   * The `kube-system/d8-node-manager-cloud-provider` Secret, which contains all the necessary settings to connect to the cloud and to create [CloudEphemeral nodes](../../../glossary.html#cloud-ephemeral-node). These settings are registered in the provider-specific custom resources created based on the templates mentioned above.

1. The `cloud-provider-vsphere` module provides Terraform/OpenTofu components for VMware vSphere cloud used when building the [`dhctl`](https://github.com/deckhouse/deckhouse/tree/main/dhctl) executable file for the [`terraform-manager`](/modules/terraform-manager/) module, such as:

   * Terraform/OpenTofu provider.
   * Terraform modules.
   * Layouts define how the basic infrastructure is created and which characteristics the nodes receive. Depending on the layout, nodes may have public IP addresses or use only internal addresses. Each layout should have three modules:

     * `base-infrastructure` creates the basic infrastructure (for example, networks) and can also be empty
     * `master-node`
     * `static-node`.
