---
title: "uStor data storage"
permalink: en/admin/configuration/storage/external/mind-ustor.html
description: "Connect uStor storage to Deckhouse Platform using the csi-mind-ustor module and configure storage classes for NBD volumes."
---

Deckhouse Platform supports uStor storage using the [`csi-mind-ustor`](/modules/csi-mind-ustor/) module.
The module installs a [CSI driver](../../../../glossary.html#csi-driver) that creates volumes in uStor and attaches them to the nodes over Network Block Device (NBD),
and creates StorageClass objects from the [MindUstorStorageClass](/modules/csi-mind-ustor/cr.html#mindustorstorageclass) objects.

The [`csi-mind-ustor` module documentation](/modules/csi-mind-ustor/) is the reference for the requirements, the step-by-step setup, the resource fields and troubleshooting.

## Capabilities

The module provides the following volume management features:

- Volumes with the ext4 or xfs file system, and raw block volumes
- Online volume expansion without restarting the pod
- Volume snapshots and restoring volumes from them, if the [`storage-foundation`](/modules/storage-foundation/) module is enabled
- ReadWriteMany (RWX) block volumes for the [live migration](../../../../glossary.html#live-migration) of virtual machines of the `virtualization` module
- Automatic installation and configuration of the uStor client on the nodes

## Requirements

Before connecting uStor storage, check the following prerequisites:

- A uStor 1.6 cluster whose management API is reachable from the Kubernetes cluster
- Access from the nodes that mount uStor volumes to the uStor etcd and OSDs over the uStor data network
- The `nbd` kernel module available on these nodes
- The supported node operating systems: Astra Linux 1.8, RED OS 8, Ubuntu 22.04 or 24.04, Debian 12
- A dedicated uStor user for the CSI controller, prepared as described in the [module documentation](/modules/csi-mind-ustor/usage.html#preparing-the-ustor-user)

{% alert level="warning" %}
On the nodes selected by the connection, the module replaces the uStor client configuration in `/etc/ustor`.
If a node has its own uStor configuration, for example a uStor server node, exclude it from the connection's node selector.
{% endalert %}

## Limitations

When using uStor volumes, keep the following limitations in mind:

- The module serves one uStor cluster: only the oldest MindUstorStorageConnection is used.
- Filesystem volumes support only the ReadWriteOnce and ReadWriteOncePod access modes.
- Cloning a volume directly from another PersistentVolumeClaim is not supported: take a snapshot and restore it.
- The parameters of a MindUstorStorageClass cannot be changed after it is created.

The full list of limitations is given in the [module documentation](/modules/csi-mind-ustor/#limitations).

## Module resources

The module uses the following custom resources to define connections and storage classes:

- [MindUstorStorageConnection](/modules/csi-mind-ustor/cr.html#mindustorstorageconnection) describes the connection to a uStor cluster: the management API address, the uStor etcd and OSD network, the Secrets with the user credentials and the client certificates, and the nodes that use uStor.
- [MindUstorStorageClass](/modules/csi-mind-ustor/cr.html#mindustorstorageclass) describes a storage class: the connection, the uStor pool and the file system.
  The module creates a StorageClass with the same name.

{% alert level="warning" %}
StorageClass objects for the `ustor-nbd.csi.mindsw.io` CSI driver are created, changed and deleted only through the MindUstorStorageClass resource.
Only their annotations can be changed directly.
{% endalert %}

## Setting up

Run all commands on a machine with administrative access to the Kubernetes API.

To configure the uStor integration and use its volumes, follow these steps:

1. The module is at the `Experimental` [lifecycle stage](../../../../glossary.html#module-lifecycle-stage).
   Allow experimental modules with the [`allowExperimentalModules`](/modules/deckhouse/configuration.html#parameters-allowexperimentalmodules) parameter, then enable the `csi-mind-ustor` module:

   ```shell
   d8 k apply -f - <<EOF
   apiVersion: deckhouse.io/v1alpha1
   kind: ModuleConfig
   metadata:
     name: csi-mind-ustor
   spec:
     enabled: true
     version: 1
   EOF
   ```

   Wait until the module is `Ready`:

   ```shell
   d8 k get module csi-mind-ustor -w
   ```

1. Create the Secrets with the credentials of the uStor user and with the uStor client certificates.
1. Create a MindUstorStorageConnection and wait until its `READY` column is `True`.
1. Create a MindUstorStorageClass and wait until its `READY` column is `True`.
1. Use the created StorageClass in PersistentVolumeClaims.

If an object is not ready, the `REASON` column and the message of the `Ready` condition describe the cause.
The reasons and the actions to take are listed in the [module FAQ](/modules/csi-mind-ustor/faq.html#what-do-the-status-conditions-and-reasons-mean).

Complete commands and resource examples are given on the ["Usage"](/modules/csi-mind-ustor/usage.html) page of the module.
