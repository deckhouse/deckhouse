---
title: "Cloud provider — Yandex Cloud"
description: "Cloud resource management in Deckhouse Platform using Yandex Cloud."
---

The `cloud-provider-yandex` module integrates Deckhouse Platform with [Yandex Cloud](https://cloud.yandex.com/). It allows the [`node-manager`](/modules/node-manager/) module to use Yandex Cloud resources when provisioning nodes for a [NodeGroup](/modules/node-manager/cr.html#nodegroup).

Features of the `cloud-provider-yandex` module:

- Managing Yandex Cloud resources via `cloud-controller-manager`:
  - creates network routes for the `PodNetwork` network on the Yandex Cloud side;
  - creates Network Load Balancers and target groups for Services of the LoadBalancer type;
  - updates instance and Kubernetes node metadata and removes from Kubernetes nodes that no longer exist in Yandex Cloud.
- Provisioning disks via the Yandex CSI driver (`yandex.csi.flant.com`) and creating StorageClasses for Yandex Cloud disk types so that PersistentVolumes can be requested from the cluster.
- Provisioning base infrastructure and CloudPermanent nodes using the [Terraform/OpenTofu provider](/products/kubernetes-platform/documentation/v1/architecture/cluster-and-infrastructure/cloud-providers/cloud-provider-yandex.html#module-interactions) `terraform-provider-yandex`.
- Provisioning CloudEphemeral nodes via Machine Controller Manager (MCM) or Cluster API (CAPI). Virtual machine parameters are set in the [YandexInstanceClass](/modules/cloud-provider-yandex/cr.html#yandexinstanceclass) resource.
- Registering with [`node-manager`](/modules/node-manager/) so that [YandexInstanceClass](/modules/cloud-provider-yandex/cr.html#yandexinstanceclass) can be used when describing a [NodeGroup](/modules/node-manager/cr.html#nodegroup).
- Enabling CNI for new clusters automatically. Starting with Deckhouse Platform 1.76, [`cni-cilium`](/modules/cni-cilium/) is used by default.

{% alert level="warning" %}
If the cluster was installed with the [YandexClusterConfiguration](/modules/cloud-provider-yandex/cluster_configuration.html#yandexclusterconfiguration) schema, it must be migrated to the ModuleConfig-based configuration.
Until the migration is complete, the [`D8CloudProviderYandexCloudMigrationPending`](/products/kubernetes-platform/documentation/v1/reference/alerts.html#cloud-provider-yandex-d8cloudprovideryandexcloudmigrationpending) alert fires and a Deckhouse Platform update can be blocked.

The migration procedure is described in ["How to migrate a cloud provider to ModuleConfig-based configuration"](/products/kubernetes-platform/documentation/v1/faq.html#how-to-migrate-a-cloud-provider-to-moduleconfig-based-configurat).
{% endalert %}

{% alert level="warning" %}
The module is migrating CloudEphemeral node management from Machine Controller Manager (MCM) to Cluster API (CAPI). Existing [NodeGroups](/modules/node-manager/cr.html#nodegroup) continue to use MCM, while new ones are created with CAPI by default. For migrating existing groups, see ["How to migrate node groups to Cluster API (CAPI)"](/products/kubernetes-platform/documentation/v1/faq.html#how-to-migrate-node-groups-to-cluster-api-capi).
{% endalert %}
