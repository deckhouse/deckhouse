---
title: "Distributed Ceph storage"
permalink: en/admin/configuration/storage/external/ceph.html
description: "Configure Ceph distributed storage integration in Deckhouse Platform. RBD and CephFS setup, authentication configuration, and high availability storage management."
---

Ceph is a scalable distributed storage system that ensures high availability and fault tolerance of data.
Deckhouse Platform connects to an existing Ceph cluster using the [`csi-ceph`](/modules/csi-ceph/) module.
The module installs a [CSI driver](../../../../glossary.html#csi-driver) and creates StorageClass objects based on RADOS Block Device (RBD) or CephFS.

The [`csi-ceph` module documentation](/modules/csi-ceph/) is the reference for the requirements, the step-by-step setup, the resource fields and troubleshooting.

## Capabilities

The module supports the following volume types and operations:

- RBD volumes with the ReadWriteOnce (RWO) access mode.
- CephFS volumes with the ReadWriteOnce (RWO) and ReadWriteMany (RWX) access modes.
- Volume snapshots, if the [`storage-foundation`](/modules/storage-foundation/) module is enabled.
- Automatic migration from the `ceph-csi` module.
  The migration requires preparation: follow the procedure in the [module documentation](/modules/csi-ceph/#migration-from-ceph-csi-module).

## Requirements

Before connecting a Ceph cluster, check the following prerequisites:

- A Ceph cluster of a supported version.
  The supported versions are listed in the [module FAQ](/modules/csi-ceph/faq.html#which-versions-of-ceph-clusters-are-supported).
- Network access from the cluster nodes to **all** components of the Ceph cluster (monitors, OSD, managers and, for CephFS, metadata servers), not only to the monitors.
  The required ports are listed in the [module documentation](/modules/csi-ceph/).
- A Ceph user with the permissions (`caps`) required for RBD, CephFS or both.
  Examples are given in the [module FAQ](/modules/csi-ceph/faq.html#examples-of-permissions-caps-for-ceph-users).

## Module resources

The module uses the following custom resources to define connections and storage classes:

- [CephClusterConnection](/modules/csi-ceph/cr.html#cephclusterconnection) describes the connection to a Ceph cluster: the cluster ID, the monitors and the user.
- [CephStorageClass](/modules/csi-ceph/cr.html#cephstorageclass) describes a storage class: the connection, the type (`RBD` or `CephFS`) and the pool or the file system.
  The module creates a StorageClass with the same name.

{% alert level="warning" %}
Create StorageClass objects for the module only through the CephStorageClass resource.
A StorageClass created manually may lead to errors.
{% endalert %}

## Setting up

Run all commands on a machine with administrative access to the Kubernetes API.

To configure the Ceph integration and use its volumes, follow these steps:

1. Enable the `csi-ceph` module:

   ```shell
   d8 k apply -f - <<EOF
   apiVersion: deckhouse.io/v1alpha1
   kind: ModuleConfig
   metadata:
     name: csi-ceph
   spec:
     enabled: true
     version: 1
   EOF
   ```

   Wait until the module is `Ready`:

   ```shell
   d8 k get module csi-ceph -w
   ```

1. Create a CephClusterConnection and wait until its `READY` column is `True`.
1. Create a CephStorageClass and wait until its `READY` column is `True`.
1. Use the created StorageClass in PersistentVolumeClaims.

If an object is not ready, the `REASON` column and the message of the `Ready` condition describe the cause.
The reasons and the actions to take are listed in the [module FAQ](/modules/csi-ceph/faq.html#what-do-the-status-conditions-and-reasons-mean).

Complete resource examples are given in the [module documentation](/modules/csi-ceph/#connecting-to-a-ceph-cluster) and on the ["Examples"](/modules/csi-ceph/examples.html) page.
