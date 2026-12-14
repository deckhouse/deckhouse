---
title: "Huawei data storage"
permalink: en/admin/configuration/storage/external/huawei.html
---

Deckhouse Platform supports Huawei storage systems using the [`csi-huawei`](/modules/csi-huawei/) module.
The module installs a [CSI driver](../../../../glossary.html#csi-driver) for Huawei storage systems and creates StorageClass objects from the [HuaweiStorageClass](/modules/csi-huawei/cr.html#huaweistorageclass) objects.

The [`csi-huawei` module documentation](/modules/csi-huawei/) is the reference for the requirements, the step-by-step setup, the resource fields and troubleshooting.

## Capabilities

The module supports the following storage types, access modes and operations:

- Storage types and protocols:

  - `OceanStorSAN`: iSCSI and Fibre Channel
  - `FusionStorageSAN`: iSCSI
  - `OceanStorNAS` and `OceanStorDtree`: Network File System (NFS)
  - `FusionStorageNAS`: NFS and DPC

  The supported storage system families and versions are listed in the [module FAQ](/modules/csi-huawei/faq.html#which-storage-systems-are-supported).
  NVMe over RoCE, NVMe over Fibre Channel and SCSI are not supported.
- The ReadWriteOnce (RWO) access mode.
  ReadWriteMany (RWX) is available for NFS volumes,
  and for SAN volumes only in Deckhouse Platform virtualization.
- Volume snapshots, if the [`storage-foundation`](/modules/storage-foundation/) module is enabled.

{% alert level="warning" %}
NFS support has not been verified on hardware by the module team.
Check it on your storage system before using it in production.
{% endalert %}

## Requirements

Before connecting Huawei storage, check the following prerequisites:

- A deployed and configured Huawei storage system
- For iSCSI: a unique IQN in `/etc/iscsi/initiatorname.iscsi` on each cluster node
- For Fibre Channel: zoning on the fabric and, on the storage system, a host (or a host group) with the WWPNs of the node HBAs, configured in advance

## Module resources

The module uses the following custom resources to define connections and storage classes:

- [HuaweiStorageConnection](/modules/csi-huawei/cr.html#huaweistorageconnection) describes the connection to a storage system: the storage type, the management addresses, the credentials, the protocol and the pools.
- [HuaweiStorageClass](/modules/csi-huawei/cr.html#huaweistorageclass) describes a storage class: the connection, the pool and the file system.
  The module creates a StorageClass with the same name.

{% alert level="warning" %}
User-created StorageClass objects for the `csi.huawei.com` CSI driver are not allowed. Use a HuaweiStorageClass.
{% endalert %}

## Setting up

Run all commands on a machine with administrative access to the Kubernetes API.

To configure the Huawei integration and use its volumes, follow these steps:

1. Enable the `csi-huawei` module:

   ```shell
   d8 k apply -f - <<EOF
   apiVersion: deckhouse.io/v1alpha1
   kind: ModuleConfig
   metadata:
     name: csi-huawei
   spec:
     enabled: true
     version: 1
   EOF
   ```

   Wait until the module is `Ready`:

   ```shell
   d8 k get module csi-huawei -w
   ```

1. Create a HuaweiStorageConnection and wait until its `READY` column is `True`.
1. Create a HuaweiStorageClass and wait until its `READY` column is `True`.
1. Use the created StorageClass in PersistentVolumeClaims.

If an object is not ready, the `REASON` column and the message of the `Ready` condition describe the cause.
The reasons and the actions to take are listed in the [module FAQ](/modules/csi-huawei/faq.html#what-do-the-status-conditions-and-reasons-mean).

Complete resource examples for iSCSI, Fibre Channel and NFS are given in the [module documentation](/modules/csi-huawei/#creating-a-storageclass).
