# Changelog v1.77.11

## Know before update


 - Before updating, review SecurityPolicy resources that set allowHostNetwork: false without allowedHostPorts.
    In releases 1.77.0–1.77.10, these policies did not reject pods using hostNetwork.
    After updating, creating or recreating such pods is denied. Existing running pods are not evicted.
    Remove hostNetwork from the workloads, or explicitly set allowHostNetwork: true if host networking is intended.
 - Pods using zVirt CSI volumes could hang in Terminating or Completed forever - the driver reported a successful unmount while the mount point stayed alive, and kubelet waited indefinitely during pod cleanup. The driver now detects a stale mount entry and returns an error so kubelet can retry.

## Fixes


 - **[admission-policy-engine]** Enforce the host-network restriction when allowed host ports are unspecified.
    Before updating, review SecurityPolicy resources that set allowHostNetwork: false without allowedHostPorts.
    In releases 1.77.0–1.77.10, these policies did not reject pods using hostNetwork.
    After updating, creating or recreating such pods is denied. Existing running pods are not evicted.
    Remove hostNetwork from the workloads, or explicitly set allowHostNetwork: true if host networking is intended.
 - **[admission-policy-engine]** Fixed CVE-2026-128085 in `go.opentelemetry.io/otel/sdk` and CVE-2026-128085 in `go.opentelemetry.io/otel/trace`.
 - **[cert-manager]** Fixed CVE-2026-128085 in `go.opentelemetry.io/otel/sdk` and CVE-2026-128085 in `go.opentelemetry.io/otel/trace`.
 - **[cloud-provider-openstack]** fix cinder-csi self-deadlock on re-auth after token expiry
 - **[cloud-provider-zvirt]** zVirt CSI driver NodeUnpublishVolume now verifies that the unmount actually succeeded
    Pods using zVirt CSI volumes could hang in Terminating or Completed forever - the driver reported a successful unmount while the mount point stayed alive, and kubelet waited indefinitely during pod cleanup. The driver now detects a stale mount entry and returns an error so kubelet can retry.
 - **[dhctl]** Destroy no longer deletes the static CAPI Cluster, which made CAPS wipe masters added from StaticInstances and broke etcd quorum before dhctl cleaned them.
 - **[node-manager]** A CAPI node no longer boots without a bootstrap token when its NodeGroup is new.
 - **[user-authn]** Fixed CVE-2026-128085 in `go.opentelemetry.io/otel/trace`.
 - **[user-authn]** Reject newly introduced group membership cycles while allowing existing cycles to be repaired.
 - **[user-authz]** Fixed CVE-2026-128085 in `go.opentelemetry.io/otel/sdk` and CVE-2026-128085 in `go.opentelemetry.io/otel/trace`.

## Chore


 - **[admission-policy-engine]** Adapt e2e tests to release-1.77.
 - **[user-authn]** Adapt e2e tests to release-1.77.
 - **[user-authz]** Adapt e2e tests to release-1.77.
