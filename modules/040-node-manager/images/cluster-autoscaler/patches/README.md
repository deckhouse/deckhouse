# Patches

## CAPI changes and Static MachineDeployments

When updating the gardener tag or CAPI patches, include zero-replica Static
MachineDeployments in discovery/RBAC checks and regression coverage. Manual Static
nodes and cloud scale-from-zero tests exercise different paths. Follow the
[Static MD review rules](../../../e2e/cluster-autoscaler/static-machinedeployments.md).

## Go module updates (CVE remediation)

`001-go-mod.patch` bumps Go module dependencies to remediate CVEs reported by
Trivy for the cluster-autoscaler binary. The vulnerabilities live in
dependencies linked into the binary (`google.golang.org/grpc`, `x/crypto/ssh`,
`x/net`, `x/text`, and the `k8s.io/*` staging modules), not in
cluster-autoscaler logic, so the fix is a pure `go.mod`/`go.sum` bump — the
gardener source tag is not changed. The patch covers `go.mod` and `go.sum` in
both the main `cluster-autoscaler` module and its nested `apis` module.

All active patches pin `google.golang.org/grpc v1.83.2`, `golang.org/x/crypto v0.58.0`
the OpenTelemetry SDK and trace modules at `v1.47.0` (CVE-2026-128085),
and the OTLP trace exporters at `v1.45.0` (CVE-2026-81870), and bump `cel-go` to `v0.30.0` (GO-2026-6094).


The OpenTelemetry update fixes Unicode replacement characters bypassing
attribute length limits; see [GHSA-q7gw-24fr-5p69](https://github.com/open-telemetry/opentelemetry-go/security/advisories/GHSA-q7gw-24fr-5p69).
`x/net v0.62.0` fixes the two HTML and five HTTP/2 findings detected in
`v0.58.0`; its dependency updates require `x/term v0.47.0` as well.

- 1.33–1.34: `x/net v0.62.0`, `x/text v0.43.0`, `x/crypto v0.58.0`,
  `x/sys v0.49.0`, plus Kubernetes staging bumps with require+replace sync
  (`v1.33.6` / `v1.34.2`).
- 1.35: `k8s.io/kubernetes v1.35.8` (staging
  synced to `v0.35.8`), `x/mod v0.41.0` (CVE-2026-56864/56865), `x/net v0.62.0`,
  `x/text v0.43.0`, `x/crypto v0.58.0`, `x/sys v0.49.0`.
- 1.36 (also used for the 1.37 image): `x/mod v0.41.0`, `x/net v0.62.0`,
  `x/text v0.43.0`, `x/crypto v0.58.0`, `x/sys v0.49.0`; `k8s.io/kubernetes`
  stays at the tag's `v1.36.2`.

On 1.33 `go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc`
is pinned with a `replace` to `v0.58.0`: `google.golang.org/api` v0.264.0 requires
`v0.61.0`, which removed `UnaryClientInterceptor`, still called by
`k8s.io/apiserver` and `k8s.io/cri-client` 0.33.

None of the images built from this branch link `runc` into the binary, so the
runc CVEs (CVE-2024-45310, CVE-2025-31133, CVE-2025-52565, CVE-2025-52881) are
not reported against them. The only affected version was 1.31, where
`k8s.io/mount-utils` imports `runc/libcontainer/userns`; that image is still
built from release branches. From 1.32 on `mount-utils` no longer pulls runc in,
and on 1.33+ `go mod tidy` drops the requirement entirely, so no patch in this
directory pins `runc` any more.

Note that `go mod why -m` answers "is this module needed by the module graph",
which is not the same as "is it linked into the binary": it can report a chain
through the kubemark cloud provider, but that provider is not part of the
build. Always confirm with `go version -m cluster-autoscaler` on the built
binary, since that is exactly what the image scanners read.

Because the patch is generated against a specific gardener tag, it must be
recreated from a clean checkout of that tag; applying a patch made from a
different base fails in CI with `patch does not apply`. Per-version target
versions and the exact recreate commands are documented in each
`<k8s-minor>/README.md`. The Kubernetes minor -> gardener tag mapping lives in
`modules/040-node-manager/oss.yaml`, and `werf.inc.yaml` picks the patch
directory by the gardener tag's minor, so the `1.36/` patches are also used
for the 1.37 image.

## mcm build tag (1.36+)

Since `v1.36.0` gardener registers the mcm provider only under the `mcm` build
tag (`cloudprovider/router/router_mcm.go`), so `werf.inc.yaml` adds
`-tags mcm` for 1.36 and newer. Older tags list mcm in `builder_all.go` and
are built without tags.

## Scale from zero

We want to scale a node group from zero but our MCM revision does not support generic MachineClass CRs. 
With this patch we adds an ability to calculate node-group capacity from MachineDeployment annotations.
It makes sense only for calculation node-group capacity from zero, when we have no nodes presented.

## Kruise advanced daemonsets

Cluster autoscaler can't tell the difference between pods created by apps/v1 and apps.kruise.io/v1alpha1 
daemonsets when simulating if a node can be terminated. This patch makes cluster autoscaler check PDB 
instead of checking if an apps/v1 daemonset exists, when it bumps into a pod created by an advanced daemonset.

## Set priorities for to de deleted machines and clean annotation node.machine.sapcloud.io/trigger-deletion-by-mcm

Deckhouse MCM selects machines for deletion by the
`machinepriority.machine.sapcloud.io` annotation, so the autoscaler does not
cordon them again. The `node.machine.sapcloud.io/trigger-deletion-by-mcm`
annotation remains for pending-deletion accounting in `computeScaleDownData()`.

`Refresh()` preserves the original entries and timestamps of machines still
waiting for deletion. It discards empty names, malformed entries, missing
machines, and failed or terminating machines. It writes only when the annotation
changes and removes the annotation when no entries remain, including the legacy
`~<timestamp>` value.

Cleanup uses a JSON merge patch limited to metadata, so it does not re-serialize
`spec` or change `drainTimeout`. The `resourceVersion` precondition prevents a
concurrent scale-down from losing newly appended machines. A conflict defers
cleanup to the next refresh without aborting autoscaling; other API errors are
still returned.

Regression tests cover unchanged and legacy annotations, partial and complete
cleanup, preservation of metadata and spec, optimistic locking, conflict retry,
and propagation of non-conflict errors.

### Report-all-machine-creation-errors-to-ca.patch

Report all machine creation errors to Cluster Autoscaler, not only ResourceExhausted

Previously, generateInstanceStatus only reported ErrorInfo to the Cluster Autoscaler when a Machine failed with ResourceExhausted error code (quota/stockout).
All other creation failures (invalid image, wrong credentials, network errors, etc.) returned InstanceStatus without ErrorInfo, making them invisible to CA's error handling.

### Fix-upcoming-nodes-deadlock-for-failed-node-groups.patch

Exclude upcoming nodes for groups without active scale-up requests or are backed off in cluster state handling.

GetUpcomingNodes() counts upcoming nodes based solely on target - registered, without checking whether the scale-up is still actively in progress.
When instance creation fails, handleInstanceCreationErrors removes the scaleUpRequest (by decrementing Increase to zero),
but GetUpcomingNodes() continues to report upcoming nodes because the target size was never decreased.

This patch adds two guards in GetUpcomingNodes() to skip counting upcoming nodes when:

- There is no active scaleUpRequest for the node group (indicating the previous scale-up attempt has failed or timed out)
- The node group is in backoff state

This breaks the deadlock: pods remain unschedulable, ScaleUp() is invoked, and the priority expander can fall back to a working lower-priority node group.

The patch exists only for 1.33–1.35: upstream `v1.36.0` has the same two guards in `GetUpcomingNodes()`.

### Skip-node-groups-of-deleted-machine-deployments.patch

Keep cluster-autoscaler-mcm scaling the other node groups while a deleted MachineDeployment is still listed in `--nodes`.

`--nodes` changes only when the `cluster-autoscaler-mcm` Deployment is rolled out with new arguments, so a MachineDeployment that is already gone stays in the list for a while.
In that window every loop failed for all MCM node groups (`Failed to refresh cloud provider config: unable to fetch MachineDeployment object ... not found`,
and with that fixed, `Failed to update node registry` for an entry with a non-zero max size), pending pods got no scale-up, and the autoscaler did not recover until the Pod restarted.

If the MachineDeployment is missing from the lister, `Refresh()` skips cleanup
and `NodeGroups()` excludes the group. If the API returns NotFound during the
cleanup patch from 004, the provider remembers the deleted UID and skips it
even while the lister is stale. A replacement under the same name becomes
eligible as soon as its new UID appears in the lister.

`TestRefreshKeepsScalingAfterMachineDeploymentDeletion` covers both deletion
orders, increases the surviving group's replicas and checks the replacement.

The patch is `008` in every version directory (1.33–1.36), although 1.33–1.35 have no `007` and 1.36 has no `006`.

### 009-skip-manual-static-nodes.patch

The CAPI provider excludes empty normalized provider IDs from Node, Machine and
MachinePool indexes, lookups and instance lists. This keeps manually joined
`static://` nodes and nodes with an uninitialized or trailing-slash provider ID
from aborting autoscaling in mixed clusters.

For adopted CAPS nodes whose spec still contains `static://`, the provider uses
`node.deckhouse.io/provider-id` only when it has the form `static:///<id>` with a
nonempty ID and no further slash. Other node provider IDs cannot be overridden by
this annotation. Group lookup, instance accounting, NodeRef fallback and machine
deletion use the same effective identity without mutating cached Nodes. The
normal CAPI Machine annotation fallback remains available. A CAPS group still
needs autoscaler bounds to be eligible; reading the annotation does not enable
scaling for normal Static groups.

Regression tests cover empty and trailing-slash IDs, mixed MachinePool IDs,
manual and adopted Static nodes, legacy CAPS IDs, invalid annotations and cloud
identity preservation. They also verify CAPI fallback and adopted Machine
resolution through group lookup, instance accounting and deletion.

### 010-skip-disabled-capi-groups-before-capacity.patch

Check scaling bounds before `CanScaleFromZero()` for CAPI MachineDeployments and
MachineSets. Groups with missing bounds or `maxSize=0` are excluded without
reading their infrastructure templates. This prevents an unrelated zero-replica
Static group from blocking cloud autoscaling when CA cannot list its template.
Groups with `minSize=maxSize>0` remain eligible.

Regression tests check template API access for excluded and eligible groups,
including scale from zero and fixed positive bounds.

Upstream: [kubernetes/autoscaler#10894](https://github.com/kubernetes/autoscaler/pull/10894).

Applied to all gardener tags used by `main`: 1.33.1, 1.34.4, 1.35.2 and
1.36.1 (the last also builds the Kubernetes 1.37 image).

Upstream [#10619](https://github.com/kubernetes/autoscaler/pull/10619) checks
RBAC before starting infrastructure informers. Its 30-second timeout bounds
the access-review request; cache synchronization itself still waits on the
controller stop channel. It was merged on 2026-12-07 but is absent from these tags. This
patch only avoids template access for groups already excluded by scaling bounds;
managed groups still need the appropriate template permissions.
