# Changelog v1.77.14

## Know before update


 - Before updating, review Alertmanager routes and silences for `D8NamespaceToBeAdopted`. The alert drops the `target_namespace` label, so filters for specific namespaces stop matching it. To match the cluster-wide alert, use `alertname="D8NamespaceToBeAdopted"` and `d8_module="multitenancy-manager"`. The `d8_multitenancy_manager_namespace_to_be_adopted` metric retains `target_namespace`.
 - Control plane components restart on all master nodes, and kubelet restarts on all nodes.
 - If `multitenancy-manager` is disabled, existing rules can now overwrite or remove labels and annotations on namespaces that retain `heritage=multitenancy-manager`. Rolling back does not restore previous values. To keep these namespaces excluded, add their names to `excludeNames` in every matching rule before upgrading.
 - The kube-apiserver restarts on control plane nodes during the update.

## Fixes


 - **[admission-policy-engine]** Fixed CVE-2026-85280 in `github.com/go-openapi/swag/yamlutils` and CVE-2026-116591 in `github.com/klauspost/compress`.
 - **[admission-policy-engine]** Fixed CVE-2026-97044 and CVE-2026-97047 in `golang.org/x/net`.
 - **[candi]** Fix kubelet and containerd startup failures caused by low-integrity systemd drop-in files on Astra Linux SE 1.8.7 and later with mandatory integrity control enabled.
    Bashible schedules kubelet or containerd for restart when it installs, replaces, or removes the corresponding integrity drop-in.
 - **[candi]** Kubernetes is updated to 1.35.12 and 1.36.8, and 1.32, 1.33 and 1.34 are patched, to fix CVE-2026-124275 in kube-apiserver and CVE-2026-126533 in kube-controller-manager.
    Control plane components restart on all master nodes, and kubelet restarts on all nodes.
 - **[cert-manager]** Fixed CVE-2026-97044 and CVE-2026-97047 in `golang.org/x/net`.
 - **[cloud-provider-aws]** Preserve provider-managed VolumeSnapshotClasses when disabling snapshot-controller after migrating to storage-foundation.
 - **[cloud-provider-azure]** Preserve provider-managed VolumeSnapshotClasses when disabling snapshot-controller after migrating to storage-foundation.
 - **[cloud-provider-dvp]** Fix a race that could prevent pods from starting after a DVP volume is reattached on the same node.
 - **[cloud-provider-gcp]** Preserve provider-managed VolumeSnapshotClasses when disabling snapshot-controller after migrating to storage-foundation.
 - **[cloud-provider-openstack]** Preserve provider-managed VolumeSnapshotClasses when disabling snapshot-controller after migrating to storage-foundation.
 - **[cloud-provider-vsphere]** Preserve provider-managed VolumeSnapshotClasses when disabling snapshot-controller after migrating to storage-foundation.
 - **[cni-cilium]** Restore Cilium agent startup on nodes running Kaspersky Endpoint Security for Linux.
 - **[common]** Fixed CVE-2026-97044 and CVE-2026-97047 in `golang.org/x/net`.
 - **[control-plane-manager]** Kubernetes API clients now receive a warning when a custom resource response contains masked sensitive fields, including during dry-run.
    The kube-apiserver restarts on control plane nodes during the update.
 - **[control-plane-manager]** Update google.golang.org/grpc to v1.85.0 in Kubernetes 1.31-1.36 to prevent a kubelet-to-containerd gRPC deadlock under heavy concurrent API load.
    Control plane components (kube-apiserver, kube-controller-manager, kube-scheduler), kube-proxy, and kubelet will be restarted.
 - **[deckhouse-controller]** Reduced registry traffic during module scans and Deckhouse release checks by reusing unchanged metadata and downloading each image layer once per extraction.
 - **[deckhouse]** Fix OpenTelemetry attribute length limits in the Deckhouse controller and webhook handler and update d8 to v0.33.34 with patched Docker and OpenTelemetry dependencies.
    The Deckhouse controller and webhook-handler pods restart during the update.
 - **[deckhouse]** Keep the CNI configuration source priority annotation on Secret kube-system/d8-cni-configuration owned by the deckhouse-hook field manager, so nelm no longer prunes it on cloud-provider converges
 - **[deckhouse]** The d8 CLI, Deckhouse controller and webhook handler use patched compression, YAML and networking dependencies.
    Deckhouse and webhook-handler pods restart during the upgrade.
 - **[dhctl]** Fixed an issue where resuming a multi-master cloud installation could run first-node setup on another control-plane node.
 - **[dhctl]** trim grpc check response, increase grpc message size
 - **[docs]** External module documentation remains available when a page uses the module-include shortcode.
 - **[documentation]** The documentation builder uses patched versions of Hugo and the Go networking library.
    Documentation pods restart during the upgrade.
 - **[istio]** Restore upstream sidecar injector defaults (HTTP probe rewriting under STRICT mTLS and default istio-proxy resources) for operator-free Istio revision v1x27.
 - **[multitenancy-manager]** D8NamespaceToBeAdopted now fires once per cluster and shows the number of affected namespaces and a command to list them.
    Before updating, review Alertmanager routes and silences for `D8NamespaceToBeAdopted`. The alert drops the `target_namespace` label, so filters for specific namespaces stop matching it. To match the cluster-wide alert, use `alertname="D8NamespaceToBeAdopted"` and `d8_module="multitenancy-manager"`. The `d8_multitenancy_manager_namespace_to_be_adopted` metric retains `target_namespace`.
 - **[multitenancy-manager]** Fixed CVE-2026-85280 in `github.com/go-openapi/swag/yamlutils` and CVE-2026-116591 in `github.com/klauspost/compress`.
 - **[multitenancy-manager]** Fixed CVE-2026-97044 and CVE-2026-97047 in `golang.org/x/net`.
 - **[namespace-configurator]** The namespace-configurator module now applies configured labels and annotations to matching namespaces after multitenancy-manager is disabled, even if they retain the heritage=multitenancy-manager label.
    If `multitenancy-manager` is disabled, existing rules can now overwrite or remove labels and annotations on namespaces that retain `heritage=multitenancy-manager`. Rolling back does not restore previous values. To keep these namespaces excluded, add their names to `excludeNames` in every matching rule before upgrading.
 - **[node-manager]** Detect integrity-enabled containerd v2 builds from their version on CSE nodes.
 - **[node-manager]** Fix MCM autoscaler failures during deletion annotation cleanup and startup without node groups, and keep CAPI autoscaling working in clusters with manually joined Static nodes.
 - **[registrypackages]** Update google.golang.org/grpc to v1.85.0 in containerd 1.7.36 and 2.2.10 to prevent a CRI gRPC deadlock under heavy concurrent load.
    containerd will be restarted on all nodes.
 - **[user-authn]** DexProviderCheck accepts corporate `.local` names and private IP addresses when checking sign-in URLs.
 - **[user-authn]** Fixed CVE-2026-97044 and CVE-2026-97047 in `golang.org/x/net`.
 - **[user-authz]** Fixed CVE-2026-97044 and CVE-2026-97047 in `golang.org/x/net`.

## Chore


 - **[docs]** Listed the d8 dist command group in the Deckhouse CLI overview.
