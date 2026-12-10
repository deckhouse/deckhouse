# Patches

## Go module updates (CVE remediation)

`001-go-mod.patch` bumps Go module dependencies to remediate CVEs reported by
Trivy for the cluster-autoscaler binary. The vulnerabilities live in
dependencies linked into the binary (`google.golang.org/grpc`, `x/crypto/ssh`,
`x/net`, `x/text`, and the `k8s.io/*` staging modules), not in
cluster-autoscaler logic, so the fix is a pure `go.mod`/`go.sum` bump — the
gardener source tag is not changed. The patch covers `go.mod` and `go.sum` in
both the main `cluster-autoscaler` module and its nested `apis` module.

All active patches pin `google.golang.org/grpc v1.83.2`, `golang.org/x/crypto v0.57.0`
the OpenTelemetry SDK and trace modules at `v1.47.0` (CVE-2026-128085),
and the OTLP trace exporters at `v1.45.0` (CVE-2026-81870). `cel-go` is bumped to
`v0.30.0` on 1.33+ (GO-2026-6094); on 1.31/1.32 it stays at the gardener
upstream version because apiserver 0.31/0.32 is incompatible with cel-go >=
v0.29 (`TwoVarComprehensions` API). For 1.32 that finding is covered by
`known_vulnerabilities.vex`.


The OpenTelemetry update fixes Unicode replacement characters bypassing
attribute length limits; see [GHSA-q7gw-24fr-5p69](https://github.com/open-telemetry/opentelemetry-go/security/advisories/GHSA-q7gw-24fr-5p69).
The existing `x/net v0.58.0` OpenVEX decisions remain in effect. CSE still
builds the 1.31 image and must be included in build and scan verification.

- 1.31 (CSE still builds this image from gardener `v1.31.1`): `x/net v0.58.0`,
  `x/text v0.42.0`, `x/crypto v0.57.0`, `x/sys v0.48.0`, `azidentity v1.6.0`, `jwt/v4 v4.5.2`,
  `runc v1.2.9`, `k8s.io/kubernetes v1.31.6` with staging require+replace
  synced to `v0.31.6`. There is no 1.31.x fix for CVE-2025-13281; that finding
  is documented in `known_vulnerabilities.vex`.
- 1.32–1.34: `x/net v0.58.0`, `x/text v0.42.0`, `x/crypto v0.57.0`,
  `x/sys v0.48.0`, plus Kubernetes staging bumps with require+replace sync
  (`v1.32.10` / `v1.33.6` / `v1.34.2`). 1.32 also pins `azidentity v1.6.0`,
  `jwt/v4 v4.5.2` and `runc v1.2.9`.
- 1.35 (also used for the 1.36 image): `k8s.io/kubernetes v1.35.8` (staging
  synced to `v0.35.8`), `x/mod v0.41.0` (CVE-2026-56864/56865), `x/net v0.58.0`,
  `x/text v0.42.0`, `x/crypto v0.57.0`, `x/sys v0.48.0`.

On 1.31–1.33 `go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc`
is pinned with a `replace` (`v0.53.0` on 1.31/1.32, `v0.58.0` on 1.33):
`google.golang.org/api` v0.264.0 requires `v0.61.0`, which removed
`UnaryClientInterceptor`, still called by `k8s.io/apiserver` and
`k8s.io/cri-client` up to 0.33.

The runc CVEs (CVE-2024-45310, CVE-2025-31133, CVE-2025-52565,
CVE-2025-52881) only ever affected the **1.31** image: there `k8s.io/mount-utils`
imports `runc/libcontainer/userns`, so the module is linked into the binary and
Trivy reports it. From 1.32 on, `mount-utils` no longer pulls runc in and the
module is absent from the binary, so the `v1.2.9` pin in `1.32/` is a no-op for
the image — it is kept only for module-graph hygiene and parity with `1.31/`.
On 1.33+ `go mod tidy` drops the requirement entirely.

Note that `go mod why -m` answers "is this module needed by the module graph",
which is not the same as "is it linked into the binary": on 1.32 it reports a
chain through the kubemark cloud provider, but that provider is not part of the
build. Always confirm with `go version -m cluster-autoscaler` on the built
binary, since that is exactly what the image scanners read.

Because the patch is generated against a specific gardener tag, it must be
recreated from a clean checkout of that tag; applying a patch made from a
different base fails in CI with `patch does not apply`. Per-version target
versions and the exact recreate commands are documented in each
`<k8s-minor>/README.md`. Note that the `1.35/` patch is also used for the
1.36 image (`werf.inc.yaml` clamps `$maxVersion = "1.35"`).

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

### 009-skip-manual-static-nodes.patch

The CAPI provider excludes empty normalized providerIDs from Node, Machine and
MachinePool indexes and rejects empty lookup keys. Manually joined Static nodes
with the shared `static://` sentinel and newly registered nodes without a
providerID cannot abort autoscaling for other groups.

Adopted CAPS nodes keep `static://` in `spec.providerID`; their unique
`node.deckhouse.io/provider-id` annotation is used consistently for membership,
instance IDs, NodeRef fallback and deletion. The annotation must have the form
`static:///<non-empty-id>` with no additional slash. Generated SHA-256 IDs and
legacy custom CAPS IDs remain compatible. Other providers retain their normal
identity lookup, and CAPS groups still need the usual CAPI autoscaling bounds.

Regression tests cover manual and adopted Static nodes, uninitialized and
trailing-slash IDs, invalid annotations, cloud and unique CAPS identities,
MachinePool index filtering, empty lookups and adopted-node identity consumers.
