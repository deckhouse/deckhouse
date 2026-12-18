---
title: "Virtualization"
permalink: en/admin/configuration/virtualization/
description: "Virtualization in Deckhouse Platform: preparing a cluster for running virtual machines, image storage, virtual machine classes, and device passthrough."
search: virtualization, virtual machines, virtual machine classes, device passthrough
---

Deckhouse Platform runs virtual machines (VMs) in the same cluster as container workloads and manages them declaratively, through Kubernetes resources. Machines run on the same nodes, networks, and storage as the other workloads, so an administrator configures them with the usual Deckhouse Platform tools.

Deckhouse Platform lets you do the following:

- Prepare cluster nodes for running virtual machines.
- Store cluster-wide images and provide [projects](../../../glossary.html#project) with storage for disks.
- Define the machine parameters that project owners can use.
- Pass node devices through to machines.

## Installation and configuration

Virtualization has its own node requirements: hardware virtualization support, the same kernel version everywhere, storage for disks and images, and dedicated subnets for machines. They are listed in [Requirements for running virtual machines](../../../requirements/#requirements-for-running-virtual-machines), while enabling virtualization and placing its components across nodes is covered in [Installing virtualization](../../../installing/#installing-virtualization).

The parameters set in the ModuleConfig resource are covered in the [module settings reference](/modules/virtualization/configuration.html), and the specifics of updating the components are covered in [Updating virtualization](../update/configuration.html#updating-virtualization).

As guest systems, Deckhouse Platform supports operating systems running on the `x86` and `x86-64` architectures. For paravirtualization mode, install the `VirtIO` drivers in the guest system. Linux machines are easier to prepare from images with cloud-init support, and Windows machines with an [autounattend](https://learn.microsoft.com/en-us/windows-hardware/manufacture/desktop/windows-setup-automation-overview) answer file.

## Storing images and disks

Machine images and disks take up space in the cluster, and an administrator configures how they are stored.

Deckhouse Platform keeps uploaded images in its own [DVCR](../../../glossary.html#dvcr) storage. Its size, storage class, and the schedule for cleaning up stale data are covered in [Virtual machine image storage](image-storage.html). The storage classes that projects create disks and images from are listed in [Storage for virtual machine disks and images](storage-classes.html).

Cluster-wide images are prepared by an administrator: project owners create disks from them without uploading the same data again. How to create such images and in what form to store them is covered in [Cluster images of virtual machines](cluster-images.html).

## Virtual machine classes

A class defines which processor the guest system sees, which nodes a machine runs on, and which combinations of cores and memory are available to it. A project owner picks a class out of the ones prepared by an administrator, so classes are how Deckhouse Platform limits machine parameters in the cluster.

The VirtualMachineClass resource and the purpose of the default class are covered in [Virtual machine classes](vm-classes.html). Each group of settings then has a section of its own: [Virtual processor of virtual machines](vm-classes-cpu.html), [Placement of virtual machines across nodes](vm-classes-placement.html), and [Virtual machine sizing policy](vm-classes-sizing.html). [CPU oversubscription for virtual machines](cpu-oversubscription.html), the share of a physical core that a machine gets guaranteed, is covered separately.

## Device passthrough

A machine can be given a node device: a [USB device](usb-devices.html), a [GPU](gpu-devices.html), or a [PCI device](pci-devices.html). Each type has its own node requirements and its own preparation order, so each has a section of its own.

## Operating a cluster with virtual machines

Running machines also affect other areas of Deckhouse Platform configuration:

- [Virtual machine networking](../network/vm-network.html): Subnets that machines get addresses from.
- [Maintenance of nodes running virtual machines](../platform-scaling/node/vm-node-maintenance.html): Taking a node out for maintenance without losing machines.
- [Virtual machine fault tolerance and balancing](../high-reliability-and-availability/vm-reliability.html): Rebalancing and [ColdStandby](../../../glossary.html#coldstandby).
- [Virtualization event audit](../security/events/virtualization-audit.html): The log of actions on virtualization resources.

For how virtualization works internally, refer to the [Virtualization subsystem](../../../architecture/virtualization/) section; for the full list of resources and their parameters, refer to the [reference](/modules/virtualization/cr.html). The [Virtual machines](../../../user/virtualization/) section is addressed to a project owner.
