---
title: "TATLIN.UNIFIED (Yadro) unified storage"
permalink: en/admin/configuration/storage/external/yadro.html
d8Revision: ee
---

Deckhouse Platform supports the TATLIN.UNIFIED (Yadro) storage system using the [`csi-yadro-tatlin-unified`](/modules/csi-yadro-tatlin-unified/) module.
The module installs a [CSI driver](../../../../glossary.html#csi-driver) for TATLIN.UNIFIED and creates StorageClass objects from the [YadroTatlinUnifiedStorageClass](/modules/csi-yadro-tatlin-unified/cr.html#yadrotatlinunifiedstorageclass) objects.

The [`csi-yadro-tatlin-unified` module documentation](/modules/csi-yadro-tatlin-unified/) is the reference for the requirements, the step-by-step setup, the resource fields and troubleshooting.

## Capabilities

The module provides the following volume management features:

- The iSCSI and NVMe over TCP data protocols.
- The ReadWriteOnce (RWO) access mode; ReadWriteMany (RWX) is available only in Deckhouse Platform virtualization.
- Input/output operations per second (IOPS) and throughput limits for the volumes of a class.
- Volume snapshots, if the [`storage-foundation`](/modules/storage-foundation/) module is enabled.

## Requirements

Before connecting TATLIN.UNIFIED storage, check the following prerequisites:

- A deployed and configured TATLIN.UNIFIED storage system
- A unique IQN in `/etc/iscsi/initiatorname.iscsi` on each cluster node
- For NVMe over TCP: TATLIN.UNIFIED Gen2 firmware 3.2.0 or later, an access group of the `nvme` type on the storage system,
  and the `nvme-tcp` kernel module in the node kernels
- If another cluster already works with the same storage system, a host name prefix of its own for this cluster in the module settings, set before the first volume is created

## Module resources

The module uses the following custom resources to define connections and storage classes:

- [YadroTatlinUnifiedStorageConnection](/modules/csi-yadro-tatlin-unified/cr.html#yadrotatlinunifiedstorageconnection) describes the connection to a storage system: the API address, the credentials and the data protocol with its ports.
  The password is stored Base64-encoded; how to encode it is described in the [module FAQ](/modules/csi-yadro-tatlin-unified/faq.html#how-to-write-the-password-of-the-storage-system-user).
- [YadroTatlinUnifiedStorageClass](/modules/csi-yadro-tatlin-unified/cr.html#yadrotatlinunifiedstorageclass) describes a storage class: the connection, the pool, the file system and the volume limits.
  The module creates a StorageClass with the same name.

{% alert level="warning" %}
User-created StorageClass objects for the `csi-tatlinunified.yadro.com` CSI driver are not allowed.
Use a YadroTatlinUnifiedStorageClass.
{% endalert %}

## Setting up

Run all commands on a machine with administrative access to the Kubernetes API.

To configure the TATLIN.UNIFIED integration and use its volumes, follow these steps:

1. Enable the `csi-yadro-tatlin-unified` module:

   ```shell
   d8 k apply -f - <<EOF
   apiVersion: deckhouse.io/v1alpha1
   kind: ModuleConfig
   metadata:
     name: csi-yadro-tatlin-unified
   spec:
     enabled: true
     version: 1
   EOF
   ```

   Wait until the module is `Ready`:

   ```shell
   d8 k get module csi-yadro-tatlin-unified -w
   ```

1. Create a YadroTatlinUnifiedStorageConnection and wait until its `READY` column is `True`.
1. Create a YadroTatlinUnifiedStorageClass and wait until its `READY` column is `True`.
1. Use the created StorageClass in PersistentVolumeClaims.

If an object is not ready, the `REASON` column and the message of the `Ready` condition describe the cause.
The reasons and the actions to take are listed in the [module FAQ](/modules/csi-yadro-tatlin-unified/faq.html#what-do-the-status-conditions-and-reasons-mean).

Complete resource examples for iSCSI and NVMe over TCP are given in the [module documentation](/modules/csi-yadro-tatlin-unified/#creating-a-storageclass).
