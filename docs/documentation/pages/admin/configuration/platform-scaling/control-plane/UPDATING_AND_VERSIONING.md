---
title: "Updating Kubernetes and versioning"
permalink: en/admin/configuration/platform-scaling/control-plane/updating-and-versioning.html
---

## Updating and version management

The control plane update process in Deckhouse Platform is fully automated.

- Deckhouse Platform supports the latest five Kubernetes versions.
- You can roll back the control plane one [minor version](../../../../glossary.html#minor-version) and upgrade forward several minor versions — one at a time.
- [Patch versions](../../../../glossary.html#patch-version) (e.g., `1.35.3` → `1.35.5`) are updated automatically with Deckhouse and cannot be managed manually.
- Minor versions are set manually using the [`kubernetesVersion`](/modules/control-plane-manager/configuration.html#parameters-kubernetesversion) parameter in the `control-plane-manager` ModuleConfig.

### Changing the Kubernetes version

You can downgrade only one minor version from the highest version ever used in the cluster. Upgrades proceed one minor version at a time.

1. Open the `control-plane-manager` ModuleConfig editor:

   ```shell
   d8 k edit mc control-plane-manager
   ```

1. Set the target Kubernetes version using the `settings.kubernetesVersion` parameter:

   ```yaml
   apiVersion: deckhouse.io/v1alpha1
   kind: ModuleConfig
   metadata:
     name: control-plane-manager
   spec:
     version: 3
     enabled: true
     settings:
       kubernetesVersion: "1.35"
   ```

   {% alert level="info" %}
   The kubernetesVersion field in [ClusterConfiguration](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#clusterconfiguration), previously used to select the Kubernetes version, has been deprecated. Until the `settings.kubernetesVersion` parameter of the `control-plane-manager` module is set, this field determines the cluster's Kubernetes version. Once the parameter is set, its value is used instead. Do not change the Kubernetes version via [ClusterConfiguration](../../../../glossary.html#cluster-configuration).
   {% endalert %}

1. Save the changes.
1. Wait for the update to complete. You can track the update progress with the `d8 k get no` command. The update can be considered complete when the updated version appears in the `VERSION` column of each cluster node in the command output.

## Monitoring Kubernetes update progress

The [`control-plane-manager`](/modules/control-plane-manager/) module includes the `update-observer` component, which provides up-to-date information about the Kubernetes version update process in the cluster.

`update-observer` component:

- reads cluster configuration from the `d8-cluster-configuration` Secret
- tracks kubelet versions on all nodes via `nodeInfo.kubeletVersion`
- collects versions from all control plane instances via the `control-plane-manager.deckhouse.io/kubernetes-version` annotation
- creates and maintains the **`d8-cluster-kubernetes`** ConfigMap in the `kube-system` namespace with detailed update status.

The `d8-cluster-kubernetes` ConfigMap displays:

- **Component status**: Versions of control plane components (kube-apiserver, kube-scheduler, kube-controller-manager) on each [master node](../../../../glossary.html#master-node).
- **Node progress**: How many nodes have been updated and the total count.
- **Target and current version**: The desired version from configuration and the actual state during the update.
- **Version mismatch**: If any components are running a version different from the target (including newer than desired).
- **Version lists**:
  - `supportedVersions`: Lists minor Kubernetes versions supported in the current [Deckhouse Platform release](../../../../glossary.html#dp-release).
  - `availableVersions`: Lists versions that can be selected for upgrade or downgrade in the *current* cluster. The set is limited by the highest minor version ever installed on the cluster and by the rule that downgrade proceeds one minor at a time.
- **`maxUsedKubernetesVersion`**: The highest minor version the cluster has ever converged onto. It only ever rises, and it is what limits how far the version can be rolled back.
- **`automaticVersion`**: Default Kubernetes minor version for the installed Deckhouse Platform version. Automatic selection is configured by setting [`kubernetesVersion`](/modules/control-plane-manager/configuration.html#parameters-kubernetesversion) to `Default` in the `control-plane-manager` ModuleConfig. The field value does not depend on the current Kubernetes version in the cluster.
- **`featureGates`**: Feature gates catalog for the target Kubernetes version (`spec.desiredVersion`):
  - `available`: Feature gates that can be enabled using the [`enabledFeatureGates` parameter](/modules/control-plane-manager/configuration.html#parameters-enabledfeaturegates) of the `control-plane-manager` module, grouped by component (`apiserver`, `kubeControllerManager`, `kubeScheduler`, `kubelet`).
  - `deprecated`: Feature gates deprecated in the target Kubernetes version (omitted when empty).
  - `forbidden`: Feature gates forbidden in the target Kubernetes version (omitted when empty).
  - `deprecatedInFutureVersions`: Map of available feature gates to the earliest known future Kubernetes minor version in which each gate becomes deprecated (omitted when empty).

During an update, the `featureGates` catalog reflects the target Kubernetes version. The feature gates applied at intermediate stages may differ from those in the catalog.

During `ControlPlaneUpdating`, `status.progress` reflects overall upgrade progress across intermediate minor versions. For a multi-hop upgrade (for example, 1.33 → 1.35), the percentage increases as each hop completes, not only when every control plane component reaches the final target.

Minor versions in the ConfigMap (`spec`, `status`, and metadata labels such as `k8s-version` and `max-k8s-version`) use the same string format as the `kubernetesVersion` parameter, meaning without a `v` prefix (for example, `"1.33"`).

You can see in real time which components are being updated, at what stage the process is, and whether the update has "stuck" on any node or component.

To view the update status, run the command:

```shell
d8 k get configmap d8-cluster-kubernetes -n kube-system -o yaml
```

### ConfigMap content examples

The `data.spec` and `data.status` fields store YAML with the `spec` field (target version and [update mode](../../../../glossary.html#update-mode)) and the `status` field (current state). Below are examples of the content for various situations.

#### Cluster up to date (3 master nodes, 3 worker nodes)

```yaml
apiVersion: v1
data:
  spec: |
    desiredVersion: "1.32"
    updateMode: Manual
    automaticVersion: "1.33"
  status: |
    currentVersion: "1.32"
    supportedVersions:
    - "1.30"
    - "1.31"
    - "1.32"
    - "1.33"
    - "1.34"
    availableVersions:
    - "1.31"
    - "1.32"
    - "1.33"
    - "1.34"
    phase: UpToDate
    controlPlane:
    - name: master-1
      phase: UpToDate
      components:
        kube-apiserver: "1.32"
        kube-controller-manager: "1.32"
        kube-scheduler: "1.32"
    - name: master-2
      phase: UpToDate
      components:
        kube-apiserver: "1.32"
        kube-controller-manager: "1.32"
        kube-scheduler: "1.32"
    - name: master-0
      phase: UpToDate
      components:
        kube-apiserver: "1.32"
        kube-controller-manager: "1.32"
        kube-scheduler: "1.32"
    nodes:
      desiredCount: 6
      upToDateCount: 6
kind: ConfigMap
metadata:
  annotations:
    cause: idle
    lastReconciliationTime: "2026-02-02T01:13:05Z"
    lastUpToDateTime: "2026-01-30T16:26:36Z"
  creationTimestamp: "2026-01-16T16:48:45Z"
  labels:
    heritage: deckhouse
    k8s-version: "1.32"
    max-k8s-version: "1.33"
  name: d8-cluster-kubernetes
  namespace: kube-system
  resourceVersion: "20837731"
  uid: ba981996-f737-469c-9ce1-53aa46135994
```

#### Start of update (e.g., Kubernetes version downgrade)

The target version is already set; the control plane or nodes are still transitioning to it.

```yaml
apiVersion: v1
data:
  spec: |
    desiredVersion: "1.32"
    updateMode: Manual
    automaticVersion: "1.33"
  status: |
    currentVersion: "1.33"
    supportedVersions:
    - "1.30"
    - "1.31"
    - "1.32"
    - "1.33"
    - "1.34"
    availableVersions:
    - "1.32"
    - "1.33"
    - "1.34"
    phase: ControlPlaneUpdating
    progress: 0%
    controlPlane:
    - name: master-0
      phase: Updating
      components:
        kube-apiserver: "1.33"
        kube-controller-manager: "1.33"
        kube-scheduler: "1.33"
    - name: master-1
      phase: Updating
      components:
        kube-apiserver: "1.33"
        kube-controller-manager: "1.33"
        kube-scheduler: "1.33"
    - name: master-2
      phase: Updating
      components:
        kube-apiserver: "1.33"
        kube-controller-manager: "1.33"
        kube-scheduler: "1.33"
    nodes:
      desiredCount: 6
      upToDateCount: 0
kind: ConfigMap
metadata:
  annotations:
    cause: downgradeK8s
    lastReconciliationTime: "2026-02-02T11:34:42Z"
    lastUpToDateTime: "2026-02-02T11:09:59Z"
  creationTimestamp: "2026-01-16T16:48:45Z"
  labels:
    heritage: deckhouse
    k8s-version: "1.33"
    max-k8s-version: "1.33"
  name: d8-cluster-kubernetes
  namespace: kube-system
  resourceVersion: "21379847"
  uid: ba981996-f737-469c-9ce1-53aa46135994
```

#### Control plane update in progress

Some master nodes are already on the new version, others are still updating; progress is shown as a percentage:

```yaml
apiVersion: v1
data:
  spec: |
    desiredVersion: "1.32"
    updateMode: Manual
    automaticVersion: "1.33"
  status: |
    currentVersion: "1.33"
    supportedVersions:
    - "1.30"
    - "1.31"
    - "1.32"
    - "1.33"
    - "1.34"
    availableVersions:
    - "1.32"
    - "1.33"
    - "1.34"
    phase: ControlPlaneUpdating
    progress: 60%
    controlPlane:
    - name: master-0
      phase: Updating
      components:
        kube-apiserver: "1.33"
        kube-controller-manager: "1.33"
        kube-scheduler: "1.33"
    - name: master-1
      phase: Updating
      components:
        kube-apiserver: "1.33"
        kube-controller-manager: "1.33"
        kube-scheduler: "1.33"
    - name: master-2
      phase: UpToDate
      components:
        kube-apiserver: "1.32"
        kube-controller-manager: "1.32"
        kube-scheduler: "1.32"
    nodes:
      desiredCount: 6
      upToDateCount: 6
kind: ConfigMap
metadata:
  annotations:
    cause: downgradeK8s
    lastReconciliationTime: "2026-02-02T11:41:55Z"
    lastUpToDateTime: "2026-02-02T11:09:59Z"
  creationTimestamp: "2026-01-16T16:48:45Z"
  labels:
    heritage: deckhouse
    k8s-version: "1.33"
    max-k8s-version: "1.33"
  name: d8-cluster-kubernetes
  namespace: kube-system
  resourceVersion: "21388343"
  uid: ba981996-f737-469c-9ce1-53aa46135994
```

#### Intermediate step of a multi-hop upgrade (e.g. 1.33 → 1.35)

In the configuration, the target Kubernetes version may be several [minor versions](../../../../glossary.html#minor-version) ahead of the current cluster version. In this case, the upgrade is performed step by step through intermediate minor versions.

The `status.currentVersion` field reflects the current upgrade step (the active minor version the cluster is being brought to at the moment). Within a single step, individual control plane components may temporarily run different minor versions.

The `progress` field reflects the entire upgrade path, including intermediate versions. Therefore, its value can be significantly greater than 0% even before all components reach the target version.

```yaml
apiVersion: v1
data:
  spec: |
    desiredVersion: "1.35"
    updateMode: Manual
    automaticVersion: "1.33"
  status: |
    currentVersion: "1.34"
    supportedVersions:
    - "1.31"
    - "1.32"
    - "1.33"
    - "1.34"
    - "1.35"
    availableVersions:
    - "1.33"
    - "1.34"
    - "1.35"
    phase: ControlPlaneUpdating
    progress: 60%
    controlPlane:
    - name: master-0
      phase: Updating
      components:
        kube-apiserver: "1.35"
        kube-controller-manager: "1.34"
        kube-scheduler: "1.34"
    - name: master-1
      phase: Updating
      components:
        kube-apiserver: "1.34"
        kube-controller-manager: "1.34"
        kube-scheduler: "1.34"
    - name: master-2
      phase: Updating
      components:
        kube-apiserver: "1.34"
        kube-controller-manager: "1.34"
        kube-scheduler: "1.34"
    nodes:
      desiredCount: 6
      upToDateCount: 0
kind: ConfigMap
metadata:
  annotations:
    cause: upgradeK8s
    lastReconciliationTime: "2026-04-17T09:43:08Z"
    lastUpToDateTime: "2026-04-15T13:43:59Z"
  creationTimestamp: "2026-01-16T16:48:45Z"
  labels:
    heritage: deckhouse
    k8s-version: "1.33"
    max-k8s-version: "1.33"
  name: d8-cluster-kubernetes
  namespace: kube-system
  resourceVersion: "1753458"
  uid: ba981996-f737-469c-9ce1-53aa46135994
```

#### Cluster up to date (2 master nodes, 1 arbitr node and 3 worker nodes)

```yaml
apiVersion: v1
data:
  spec: |
    desiredVersion: "1.33"
    updateMode: Manual
    automaticVersion: "1.33"
  status: |
    currentVersion: "1.33"
    supportedVersions:
    - "1.30"
    - "1.31"
    - "1.32"
    - "1.33"
    - "1.34"
    availableVersions:
    - "1.32"
    - "1.33"
    - "1.34"
    phase: UpToDate
    controlPlane:
    - name: master-0
      phase: UpToDate
      components:
        kube-apiserver: "1.33"
        kube-controller-manager: "1.33"
        kube-scheduler: "1.33"
    - name: master-1
      phase: UpToDate
      components:
        kube-apiserver: "1.33"
        kube-controller-manager: "1.33"
        kube-scheduler: "1.33"
    nodes:
      desiredCount: 6
      upToDateCount: 6
kind: ConfigMap
metadata:
  annotations:
    cause: upgradeK8s
    lastReconciliationTime: "2026-02-02T11:09:59Z"
    lastUpToDateTime: "2026-02-02T11:09:59Z"
  creationTimestamp: "2026-01-16T16:48:45Z"
  labels:
    heritage: deckhouse
    k8s-version: "1.33"
    max-k8s-version: "1.33"
  name: d8-cluster-kubernetes
  namespace: kube-system
  resourceVersion: "21357074"
  uid: ba981996-f737-469c-9ce1-53aa46135994
```

#### Failure of one or more control plane components

The master node has `phase: Failed`; the `description` field contains the reason (e.g., pod or container not in `Running` state):

```yaml
apiVersion: v1
data:
  spec: |
    desiredVersion: "1.32"
    updateMode: Manual
    automaticVersion: "1.33"
  status: |
    currentVersion: "1.32"
    supportedVersions:
    - "1.30"
    - "1.31"
    - "1.32"
    - "1.33"
    - "1.34"
    availableVersions:
    - "1.31"
    - "1.32"
    - "1.33"
    - "1.34"
    phase: ControlPlaneUpdating
    progress: 73%
    controlPlane:
    - name: master-1
      phase: UpToDate
      components:
        kube-apiserver: "1.32"
        kube-controller-manager: "1.32"
        kube-scheduler: "1.32"
    - name: master-2
      phase: Updating
      components:
        kube-apiserver: "1.33"
        kube-controller-manager: "1.33"
        kube-scheduler: "1.33"
    - name: master-0
      phase: Failed
      components:
        kube-apiserver: "1.32"
        kube-controller-manager: "1.32"
        kube-scheduler: "1.32"
    nodes:
      desiredCount: 6
      upToDateCount: 6
kind: ConfigMap
metadata:
```
