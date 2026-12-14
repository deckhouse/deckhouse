---
title: "Hitachi data storage"
permalink: en/admin/configuration/storage/external/hitachi.html
description: "Connect Hitachi VSP storage systems to Deckhouse Platform using the csi-hitachi module and configure storage classes for iSCSI or Fibre Channel."
---

Deckhouse Platform supports Hitachi Virtual Storage Platform (VSP) storage systems using the [`csi-hitachi`](/modules/csi-hitachi/) module.
The module installs a [CSI driver](../../../../glossary.html#csi-driver) for Hitachi VSP and creates StorageClass objects from the [HitachiStorageClass](/modules/csi-hitachi/cr.html#hitachistorageclass) objects.

The [`csi-hitachi` module documentation](/modules/csi-hitachi/) is the reference for the requirements, the step-by-step setup, the resource fields and troubleshooting.

## Capabilities

The module provides the following storage integration features:

- Supported storage systems: Hitachi Virtual Storage Platform One Block, Virtual Storage Platform 5000 series and Virtual Storage Platform E series.
  For other Hitachi storage systems, contact the [Deckhouse technical support](/tech-support/).
- The iSCSI and Fibre Channel access protocols, selected in the storage class.
- The ReadWriteOnce (RWO) access mode; ReadWriteMany (RWX) is available only for raw block volumes.
- Volume snapshots, if the [`storage-foundation`](/modules/storage-foundation/) module is enabled.
- Installation of the iSCSI and multipath packages and of the multipath settings that Hitachi publishes for VSP LUNs on the nodes.

## Requirements

Before connecting Hitachi VSP storage, check the following prerequisites:

- A deployed and configured Hitachi VSP storage system whose REST API is reachable from the cluster.
- A storage system user with the storage administrator role.
  Its resource group assignment limits the pools and ports the module can use.
- For iSCSI: a unique IQN in `/etc/iscsi/initiatorname.iscsi` on each cluster node and IP connectivity from every node to the storage system ports listed in the class.
- For Fibre Channel: zoning on the fabric between the node HBAs and the storage system ports listed in the class.
  The driver creates host groups but does not create zones.

## Module resources

The module uses the following custom resources to define connections and storage classes:

- [HitachiStorageConnection](/modules/csi-hitachi/cr.html#hitachistorageconnection) describes the connection to one storage system: the REST API address, the credentials and the serial number of the storage system.
- [HitachiStorageClass](/modules/csi-hitachi/cr.html#hitachistorageclass) describes a storage class: the connection, the access protocol, the pool, the storage system ports and the file system.
  The module creates a StorageClass with the same name.

{% alert level="warning" %}
User-created StorageClass objects for the `hspc.csi.hitachi.com` CSI driver are not allowed. Use a HitachiStorageClass.
{% endalert %}

## Setting up

Run all commands on a machine with administrative access to the Kubernetes API.

To configure the Hitachi VSP integration and use its volumes, follow these steps:

1. The module is at the `Experimental` [lifecycle stage](../../../../glossary.html#module-lifecycle-stage).
   Allow experimental modules with the [`allowExperimentalModules`](/modules/deckhouse/configuration.html#parameters-allowexperimentalmodules) parameter, then enable the `csi-hitachi` module:

   ```shell
   d8 k apply -f - <<EOF
   apiVersion: deckhouse.io/v1alpha1
   kind: ModuleConfig
   metadata:
     name: csi-hitachi
   spec:
     enabled: true
     version: 1
   EOF
   ```

   Wait until the module is `Ready`:

   ```shell
   d8 k get module csi-hitachi -w
   ```

1. Create a HitachiStorageConnection and wait until its `READY` column is `True`.
1. Create a HitachiStorageClass and wait until its `READY` column is `True`.
1. Use the created StorageClass in PersistentVolumeClaims.

If an object is not ready, the `REASON` column and the message of the `Ready` condition describe the cause.
The reasons and the actions to take are listed in the [module FAQ](/modules/csi-hitachi/faq.html).

Complete resource examples for iSCSI and Fibre Channel are given in the [module documentation](/modules/csi-hitachi/).
