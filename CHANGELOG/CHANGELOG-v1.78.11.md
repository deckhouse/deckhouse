# Changelog v1.78.11

## Know before update


 - Before upgrading, check Projects for the `projects.deckhouse.io/released-from-template` annotation. Remove it only if you have confirmed it was added by mistake. After the upgrade, regular users cannot remove it. If its origin is unclear, leave it in place and contact support.

## Features


 - **[cloud-provider-dynamix]** Support selecting a storage endpoint and pool for Dynamix node disks and persistent volumes.
 - **[cni-cilium]** Added an alert and an upgrade check for policies that use Kafka or proxylib L7 rules removed in Cilium 1.20.

## Fixes


 - **[cloud-provider-aws]** Preserve provider-managed VolumeSnapshotClasses when disabling snapshot-controller after migrating to storage-foundation.
 - **[cloud-provider-azure]** Preserve provider-managed VolumeSnapshotClasses when disabling snapshot-controller after migrating to storage-foundation.
 - **[cloud-provider-azure]** Prevent Terraform drift for the Azure VM platform update setting
 - **[cloud-provider-gcp]** Preserve provider-managed VolumeSnapshotClasses when disabling snapshot-controller after migrating to storage-foundation.
 - **[cloud-provider-openstack]** Preserve provider-managed VolumeSnapshotClasses when disabling snapshot-controller after migrating to storage-foundation.
 - **[cloud-provider-vcd]** Stop detaching CSI disks from VCD master VMs during converge
 - **[cloud-provider-vsphere]** Preserve provider-managed VolumeSnapshotClasses when disabling snapshot-controller after migrating to storage-foundation.
 - **[cni-cilium]** Fixed kernel version parsing for distribution suffixes. Upgrades requiring Linux 5.10 or later now wait for complete kernel version information from Linux nodes.
 - **[deckhouse-controller]** Reduced registry traffic during module scans and Deckhouse release checks by reusing metadata for unchanged release channels.
 - **[deckhouse-controller]** The DeckhouseReleaseIsBlocked alert now resolves when the affected release is suspended.
 - **[deckhouse]** The d8 CLI, Deckhouse controller and webhook handler use patched compression, YAML and networking dependencies.
    Deckhouse and webhook-handler pods restart during the upgrade.
 - **[dhctl]** Fixed an issue where resuming a multi-master cloud installation could run first-node setup on the wrong control-plane node.
 - **[dhctl]** Retry requests when Kubernetes admission is temporarily unavailable so dhctl can save infrastructure state after the API recovers.
 - **[istio]** Restore upstream sidecar injector defaults (HTTP probe rewriting under STRICT mTLS, default istio-proxy resources, and istio-config-analyzer compatibility) for operator-free Istio revisions (v1x27, v1x29).
 - **[multitenancy-manager]** Prevented a recreated project from receiving individual resource grants from the previous project with the same name.
 - **[multitenancy-manager]** Prevented the controller from reapplying a template during an update after a project stopped using it.
    Before upgrading, check Projects for the `projects.deckhouse.io/released-from-template` annotation. Remove it only if you have confirmed it was added by mistake. After the upgrade, regular users cannot remove it. If its origin is unclear, leave it in place and contact support.
 - **[multitenancy-manager]** When you disable `multitenancy-manager`, Deckhouse now attempts to remove the `heritage=multitenancy-manager` label from namespaces. If cleanup is interrupted or an update is rejected, check which namespaces still have the label and remove it manually.

## Fixed vulnerabilities

```yaml
cloudProviderDynamix:
  capdControllerManager:
  - CVE-2026-128085
  - CVE-2026-78661
  - CVE-2026-97044
  - CVE-2026-97045
  - CVE-2026-97047
  dynamixCsiDriver:
  - CVE-2026-78661
  - CVE-2026-97044
  - CVE-2026-97045
  - CVE-2026-97047
deckhouse:
  webhookHandler:
  - CVE-2026-116591
  - CVE-2026-85280
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97053
deckhouseTools:
  web:
  - CVE-2026-116591
  - CVE-2026-85280
  - CVE-2026-97044
  - CVE-2026-97047
descheduler:
  descheduler:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
registrypackages:
  d8:
  - CVE-2026-116591
  - CVE-2026-85280
  - CVE-2026-97044
  - CVE-2026-97047
verticalPodAutoscaler:
  admissionController:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  recommender:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  updater:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
```
