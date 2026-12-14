---
title: "NetApp data storage"
permalink: en/admin/configuration/storage/external/netapp.html
---

Deckhouse Platform supports NetApp storage systems using the [`csi-netapp`](/modules/csi-netapp/) module.
The module installs a [CSI driver](../../../../glossary.html#csi-driver) based on NetApp Trident and creates StorageClass objects from the [NetappStorageClass](/modules/csi-netapp/cr.html#netappstorageclass) objects.

The [`csi-netapp` module documentation](/modules/csi-netapp/) is the reference for the requirements, the step-by-step setup, the resource fields and troubleshooting.

## Capabilities

The following storage integration features are available:

- Storage systems compatible with [NetApp Trident CSI](https://github.com/NetApp/trident).
  For other NetApp storage systems, contact the [Deckhouse technical support](/tech-support/).
- The data protocol is selected in the connection: iSCSI (default), Fibre Channel or Network File System (NFS).
  See the [custom resources](/modules/csi-netapp/cr.html#netappstorageconnection) for details.
- The ReadWriteOnce (RWO) access mode; ReadWriteMany (RWX) is available only in Deckhouse Platform virtualization.
- Volume snapshots, if the [`storage-foundation`](/modules/storage-foundation/) module is enabled.

## Requirements

A deployed and configured NetApp storage system and a unique IQN in `/etc/iscsi/initiatorname.iscsi` on each cluster node are required.

## Module resources

The module uses the following custom resources to define connections and storage classes:

- [NetappStorageConnection](/modules/csi-netapp/cr.html#netappstorageconnection) describes the connection to a storage system: the management address, the credentials, the SVM and the data protocol.
- [NetappStorageClass](/modules/csi-netapp/cr.html#netappstorageclass) describes a storage class: the connection, the file system and the provisioning type.
  The module creates a StorageClass with the same name.

{% alert level="warning" %}
User-created StorageClass objects for the `csi.netapp.com` CSI driver are not allowed. Use a NetappStorageClass.
{% endalert %}

## Setting up

Run all commands on a machine with administrative access to the Kubernetes API.

To configure the NetApp integration and use its volumes, follow these steps:

1. Enable the `csi-netapp` module:

   ```shell
   d8 k apply -f - <<EOF
   apiVersion: deckhouse.io/v1alpha1
   kind: ModuleConfig
   metadata:
     name: csi-netapp
   spec:
     enabled: true
     version: 1
   EOF
   ```

   Wait until the module is `Ready`:

   ```shell
   d8 k get module csi-netapp -w
   ```

1. Create a NetappStorageConnection and wait until its `READY` and `BACKEND` columns are `True`.
   The `BACKEND` column shows the state of the backend that Trident reports for the connection.
1. Create a NetappStorageClass and wait until its `READY` column is `True`.
1. Use the created StorageClass in PersistentVolumeClaims.

If an object is not ready, the `REASON` column and the message of the `Ready` condition describe the cause.
The reasons and the actions to take are listed in the [module FAQ](/modules/csi-netapp/faq.html#what-do-the-status-conditions-and-reasons-mean).

Complete resource examples are given in the [module documentation](/modules/csi-netapp/#configuring-cluster-integration-with-the-netapp-storage-system).
