---
title: "SCSI-based data storage"
permalink: en/admin/configuration/storage/external/scsi.html
---

Deckhouse Platform supports storage systems connected via iSCSI or Fibre Channel using the [`csi-scsi-generic`](/modules/csi-scsi-generic/) module.
The module installs a [CSI driver](../../../../glossary.html#csi-driver) that creates volumes from LUNs pre-provisioned on the storage system,
and creates StorageClass objects from the [SCSIStorageClass](/modules/csi-scsi-generic/cr.html#scsistorageclass) objects.

The [`csi-scsi-generic` module documentation](/modules/csi-scsi-generic/) is the reference for the requirements, the step-by-step setup, the resource fields and troubleshooting.

## Capabilities

The module provides the following features for pre-provisioned LUNs:

- Discovering LUNs via iSCSI or Fibre Channel.
- Creating PersistentVolumes from pre-provisioned LUNs and wiping the data on a LUN when its PersistentVolume is deleted.
- Attaching LUNs to the nodes, creating multipath devices and mounting them in pods, and detaching LUNs from the nodes.
- Using volumes in the ReadWriteOnce (RWO) access mode;
  ReadWriteMany (RWX) is available only in Deckhouse Platform virtualization.

## Limitations

The module does not manage the storage system, so it does not support:

- Creating LUNs on the storage system
- Resizing LUNs
- Creating snapshots

{% alert level="danger" %}
Every LUN of a target declared in an SCSITarget belongs to the module, including LUNs mapped to the target later.
The module hands any of them out as a volume and wipes it when the volume is deleted.
Do not use LUNs of such a target for anything else.
{% endalert %}

## Requirements

Before connecting storage over iSCSI or Fibre Channel, check the following prerequisites:

- A deployed and configured storage system providing access to LUNs via iSCSI or Fibre Channel, with the LUNs pre-provisioned on it
- For iSCSI: a unique IQN in `/etc/iscsi/initiatorname.iscsi` on each cluster node
- For Fibre Channel: FC HBAs on the cluster nodes, and zoning and LUN masking configured in the SAN

The full list of requirements is given in the [module documentation](/modules/csi-scsi-generic/#requirements).

## Module resources

The module uses the following custom resources for targets, discovered LUNs, and storage classes:

- [SCSITarget](/modules/csi-scsi-generic/cr.html#scsitarget) describes the connection to one SCSI target over iSCSI or Fibre Channel,
  and the labels for the devices discovered on it.
  Several SCSITargets for one storage system provide multipath.
- [SCSIDevice](/modules/csi-scsi-generic/cr.html#scsidevice) represents a discovered LUN.
  The module creates these objects itself.
- [SCSIStorageClass](/modules/csi-scsi-generic/cr.html#scsistorageclass) describes a storage class: the label selector of the devices and the volume cleanup method.
  The module creates a StorageClass with the same name.

## Setting up

Run all commands on a machine with administrative access to the Kubernetes API.

To connect storage over iSCSI or Fibre Channel to the Kubernetes cluster, follow these steps:

1. Enable the `csi-scsi-generic` module:

   ```shell
   d8 k apply -f - <<EOF
   apiVersion: deckhouse.io/v1alpha1
   kind: ModuleConfig
   metadata:
     name: csi-scsi-generic
   spec:
     enabled: true
     version: 1
   EOF
   ```

   Wait until the module is `Ready`:

   ```shell
   d8 k get module csi-scsi-generic -w
   ```

1. Create SCSITarget objects and wait until their `READY` column is `True`.
   The module discovers the LUNs and creates SCSIDevice objects for them.
1. Create an SCSIStorageClass and wait until its `READY` column is `True`.
1. Use the created StorageClass in PersistentVolumeClaims.

If an object is not ready, the `REASON` column and the message of the `Ready` condition describe the cause.
The reasons and the actions to take are listed in the [module FAQ](/modules/csi-scsi-generic/faq.html#what-do-the-status-conditions-and-reasons-mean).

Complete resource examples for iSCSI and Fibre Channel are given in the [module documentation](/modules/csi-scsi-generic/#quick-start).
