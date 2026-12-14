---
title: "HPE data storage"
permalink: en/admin/configuration/storage/external/hpe.html
---

Deckhouse Platform supports HPE storage systems using the [`csi-hpe`](/modules/csi-hpe/) module.
The module installs a [CSI driver](../../../../glossary.html#csi-driver) for HPE SAN and creates StorageClass objects from the [HPEStorageClass](/modules/csi-hpe/cr.html#hpestorageclass) objects.

The [`csi-hpe` module documentation](/modules/csi-hpe/) is the reference for the requirements, the step-by-step setup, the resource fields and troubleshooting.

## Capabilities

The module supports the following storage families, access protocols and volume operations:

- Supported storage families (selected in the connection):

  - HPE 3PAR, Primera, Alletra 9000 and Alletra MP B10000
  - HPE Nimble and HPE Alletra 5000/6000

  For other HPE storage systems, contact the [Deckhouse technical support](/tech-support/).
- The iSCSI and Fibre Channel access protocols.
- The ReadWriteOnce (RWO) access mode; ReadWriteMany (RWX) is available only in Deckhouse Platform virtualization.
- Volume snapshots, if the [`storage-foundation`](/modules/storage-foundation/) module is enabled.

## Requirements

A deployed and configured HPE storage system and a unique IQN in `/etc/iscsi/initiatorname.iscsi` on each cluster node are required.

## Module resources

The module uses the following custom resources to define connections and storage classes:

- [HPEStorageConnection](/modules/csi-hpe/cr.html#hpestorageconnection) describes the connection to a storage system: the storage family, the API address and the credentials.
- [HPEStorageClass](/modules/csi-hpe/cr.html#hpestorageclass) describes a storage class: the connection, the pool, the access protocol and the file system.
  The module creates a StorageClass with the same name.

{% alert level="warning" %}
User-created StorageClass objects for the `csi.hpe.com` CSI driver are not allowed. Use an HPEStorageClass.
{% endalert %}

## Setting up

Run all commands on a machine with administrative access to the Kubernetes API.

To configure the HPE integration and use its volumes, follow these steps:

1. Enable the `csi-hpe` module:

   ```shell
   d8 k apply -f - <<EOF
   apiVersion: deckhouse.io/v1alpha1
   kind: ModuleConfig
   metadata:
     name: csi-hpe
   spec:
     enabled: true
     version: 1
   EOF
   ```

   Wait until the module is `Ready`:

   ```shell
   d8 k get module csi-hpe -w
   ```

1. Create an HPEStorageConnection and wait until its `READY` column is `True`.
1. Create an HPEStorageClass and wait until its `READY` column is `True`.
1. Use the created StorageClass in PersistentVolumeClaims.

If an object is not ready, the `REASON` column and the message of the `Ready` condition describe the cause.
The reasons and the actions to take are listed in the [module FAQ](/modules/csi-hpe/faq.html#what-do-the-status-conditions-and-reasons-mean).

Complete resource examples are given in the [module documentation](/modules/csi-hpe/#creating-a-storageclass).
