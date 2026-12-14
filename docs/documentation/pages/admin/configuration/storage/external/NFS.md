---
title: "NFS storage"
permalink: en/admin/configuration/storage/external/nfs.html
description: "Configure NFS storage integration in Deckhouse Platform. CSI driver setup, StorageClass configuration, RPC-with-TLS security, and NFS server connection guide."
---

Deckhouse Platform supports Network File System (NFS) using the [`csi-nfs`](/modules/csi-nfs/) module.
The module installs a [CSI driver](../../../../glossary.html#csi-driver) that creates PersistentVolumes on an NFS server,
and creates StorageClass objects from the [NFSStorageClass](/modules/csi-nfs/cr.html#nfsstorageclass) objects.

The [`csi-nfs` module documentation](/modules/csi-nfs/) is the reference for the requirements, the step-by-step setup, the resource fields and troubleshooting.

## Capabilities

The module provides the following NFS volume features:

- The ReadWriteOnce (RWO) and ReadWriteMany (RWX) access modes, including RWX in Deckhouse Platform virtualization.
- Restricting the nodes that mount the volumes of a class.
- RPC-with-TLS (`tls` and `mtls` modes) for connections to the NFS server (in commercial [editions](../../../../glossary.html#edition) of Deckhouse Platform).
- Cleaning volume data before a PersistentVolume is deleted (in commercial editions of Deckhouse Platform).
- Volume snapshots, if the [`storage-foundation`](/modules/storage-foundation/) module is enabled.
  A snapshot is a `tar` archive of the volume directory: stop the workload before taking a snapshot.
  Avoid snapshots where possible; their limitations are described in the [module documentation](/modules/csi-nfs/#creating-volume-snapshots).

## Requirements

Before connecting an NFS server, check the following prerequisites:

- Nodes with the stock kernels of the [supported distributions](/products/kubernetes-platform/documentation/v1/reference/supported_versions.html#linux).
- A configured and accessible NFS server.
  Some Deckhouse Platform modules may require root access for the clients (the `no_root_squash` option in Linux); for virtual disks in Deckhouse Platform virtualization it is mandatory.
- For RPC-with-TLS: node kernels built with the `CONFIG_TLS` and `CONFIG_NET_HANDSHAKE` options.
  The verified operating systems and kernels are listed in the [module FAQ](/modules/csi-nfs/faq.html#which-operating-systems-and-kernels-support-rpc-with-tls).

## Limitations

The following points describe NFS limitations and indicate where to find the full list:

- The NFS server and the share of an NFSStorageClass cannot be changed for PersistentVolumes that already exist: the connection data is stored in each PersistentVolume.
- An NFS server cannot work in different security modes (`tls`, `mtls` and without TLS) at the same time.
- The full list of limitations, including the limitations of inline volumes and snapshots, is given in the [module documentation](/modules/csi-nfs/#limitations).

## Module resources

The NFS storage class and RPC-with-TLS settings are defined separately:

- [NFSStorageClass](/modules/csi-nfs/cr.html#nfsstorageclass) describes a storage class: the NFS server, the share, the NFS version and the nodes for the volumes.
  The module creates a StorageClass with the same name.
  The module has no separate connection resource: each NFSStorageClass carries its own server and share.
- The RPC-with-TLS parameters are set in the [module settings](/modules/csi-nfs/configuration.html#parameters-tlsparameters).

{% alert level="warning" %}
User-created StorageClass objects for the `nfs.csi.k8s.io` CSI driver are not allowed. Use an NFSStorageClass.
{% endalert %}

## Setting up

Run all commands on a machine with administrative access to the Kubernetes API.

To configure the NFS integration and use its volumes, follow these steps:

1. Enable the `csi-nfs` module:

   ```shell
   d8 k apply -f - <<EOF
   apiVersion: deckhouse.io/v1alpha1
   kind: ModuleConfig
   metadata:
     name: csi-nfs
   spec:
     enabled: true
     version: 1
   EOF
   ```

   Wait until the module is `Ready`:

   ```shell
   d8 k get module csi-nfs -w
   ```

1. Create an NFSStorageClass and wait until its `READY` column is `True`.
1. Use the created StorageClass in PersistentVolumeClaims.

If an object is not ready, the `REASON` column and the message of the `Ready` condition describe the cause.
The reasons and the actions to take are listed in the [module FAQ](/modules/csi-nfs/faq.html#what-do-the-status-conditions-and-reasons-mean).

Complete resource examples, including RPC-with-TLS, are given in the [module documentation](/modules/csi-nfs/#creating-a-storageclass) and on the ["Examples"](/modules/csi-nfs/examples.html#creating-a-storageclass-with-rpc-with-tls-support) page.
