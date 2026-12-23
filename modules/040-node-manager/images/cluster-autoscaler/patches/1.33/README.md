## Patches

### 001-go-mod.patch

Bumps Go module dependencies to remediate CVEs reported by Trivy for the
cluster-autoscaler binary. The vulnerabilities live in indirect/build
dependencies that are linked into the binary (x/crypto/ssh, x/net, k8s
staging modules), not in cluster-autoscaler logic, so the fix is a pure
`go.mod`/`go.sum` bump. The gardener tag stays `v1.33.1`.

Applied to both `cluster-autoscaler/go.mod` and `cluster-autoscaler/apis/go.mod`:

- `go` directive: `1.24.0` (+ `toolchain go1.24.5`) -> `1.26.0`
- `google.golang.org/grpc`: `v1.68.1` -> `v1.83.2` (CVE-2026-84303, CVE-2026-84304, CVE-2026-84445)
- `go.opentelemetry.io/otel/exporters/otlp/otlptrace` and
  `.../otlptrace/otlptracegrpc`: `v1.45.0` (CVE-2026-81870 / GO-2026-6505).
- `go.opentelemetry.io/otel/sdk` and `go.opentelemetry.io/otel/trace`: `v1.47.0`
  ([CVE-2026-128085](https://github.com/open-telemetry/opentelemetry-go/security/advisories/GHSA-q7gw-24fr-5p69));
  core `otel`, `otel/metric`, `otel/log` and `otel/sdk/metric` follow to `v1.47.0`
- `go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc`:
  `replace` to `v0.58.0`. `google.golang.org/api` (pulled to `v0.264.0` by the
  bumps above) requires `v0.61.0`, which removed `UnaryClientInterceptor`, still
  called by `k8s.io/apiserver` and `k8s.io/cri-client` of this minor
- `golang.org/x/net`: `v0.38.0` -> `v0.62.0` (HTML parser / HTTP2 / idna CVEs)
- `golang.org/x/text`: `v0.23.0` -> `v0.43.0` (Unicode processing CVEs)
- `golang.org/x/sys`: `v0.31.0` -> `v0.49.0`
- `golang.org/x/crypto`: `v0.36.0` -> `v0.58.0` (x/crypto/ssh CVEs)
- `github.com/google/cel-go`: `v0.23.2` -> `v0.30.0` (GO-2026-6094 / GHSA-gcjh-h69q-9w9g)
- `k8s.io/kubernetes`: `v1.33.0` -> `v1.33.6`, and all `k8s.io/*` staging
  modules (require + replace) synced to `v0.33.6` (kube-controller-manager
  SSRF CVE-2025-13281; NodeRestriction/DRA bypass CVE-2025-4563)

`x/net v0.62.0` fixes CVE-2026-78661, CVE-2026-97045 and the HTTP/2 findings
CVE-2026-78659, CVE-2026-78660, CVE-2026-78663, CVE-2026-78669 and
CVE-2026-97032. The nested `apis` module uses the same fixed `x/net` version.

To recreate this patch, check out the clean tag and re-apply the bumps:

```shell
git clone <SOURCE_REPO>/gardener/autoscaler.git
cd autoscaler && git checkout v1.33.1
cd cluster-autoscaler
go get google.golang.org/grpc@v1.83.2 \
  go.opentelemetry.io/otel/sdk@v1.47.0 \
  go.opentelemetry.io/otel/trace@v1.47.0 \
  go.opentelemetry.io/otel/exporters/otlp/otlptrace@v1.45.0 \
  go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc@v1.45.0 \
  github.com/google/cel-go@v0.30.0 \
  golang.org/x/crypto@v0.58.0 \
  golang.org/x/net@v0.62.0 \
  golang.org/x/sys@v0.49.0 \
  golang.org/x/text@v0.43.0
go get k8s.io/kubernetes@v1.33.6
# sync every k8s.io/* require and replace directive to v0.33.6
go mod edit -replace=go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc=go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc@v0.58.0
cd apis
go get google.golang.org/grpc@v1.82.1 \
  golang.org/x/net@v0.62.0 \
  golang.org/x/text@v0.43.0
cd ..
go mod tidy && (cd apis && go mod tidy)
cd ..
git diff -- cluster-autoscaler/go.mod cluster-autoscaler/go.sum \
            cluster-autoscaler/apis/go.mod cluster-autoscaler/apis/go.sum \
  > 001-go-mod.patch
```

### 002-kruise-ads.patch

TODO: add description

### 003-scale-from-zero.patch

TODO: add description

### 004-set-priorities-for-to-de-deleted-machines-and-clean-annotation.patch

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

### 005-report-all-machine-creation-errors-to-ca.patch

Report all machine creation errors to Cluster Autoscaler, not only ResourceExhausted

Previously, generateInstanceStatus only reported ErrorInfo to the Cluster Autoscaler when a Machine failed with ResourceExhausted error code (quota/stockout).
All other creation failures (invalid image, wrong credentials, network errors, etc.) returned InstanceStatus without ErrorInfo, making them invisible to CA's error handling.

### 006-fix-upcoming-nodes-deadlock-for-failed-node-groups.patch

Exclude upcoming nodes for groups without active scale-up requests or are backed off in cluster state handling.

GetUpcomingNodes() counts upcoming nodes based solely on target - registered, without checking whether the scale-up is still actively in progress.
When instance creation fails, handleInstanceCreationErrors removes the scaleUpRequest (by decrementing Increase to zero),
but GetUpcomingNodes() continues to report upcoming nodes because the target size was never decreased.

This patch adds two guards in GetUpcomingNodes() to skip counting upcoming nodes when:

- There is no active scaleUpRequest for the node group (indicating the previous scale-up attempt has failed or timed out)
- The node group is in backoff state

This breaks the deadlock: pods remain unschedulable, ScaleUp() is invoked, and the priority expander can fall back to a working lower-priority node group.

### 008-skip-node-groups-of-deleted-machine-deployments.patch

Keeps `cluster-autoscaler-mcm` scaling the other node groups while a deleted
MachineDeployment is still listed in `--nodes`.

`--nodes` changes only when the `cluster-autoscaler-mcm` Deployment is rolled
out with new arguments, so a MachineDeployment that is already gone stays in
the list for a while. Without the patch every loop fails in that window, for all
MCM node groups, until the Pod restarts:

- `nodeGroup.Refresh()` returns `unable to fetch MachineDeployment object ... not found`,
  and `RunOnce` stops with `Failed to refresh cloud provider config`;
- even with `Refresh()` fixed, an entry with a non-zero max size keeps the group
  in `NodeGroups()`, and `TargetSize()` stops the loop with
  `Failed to update node registry: unable to fetch MachineDeployment object ...`.

If the MachineDeployment is missing from the lister, `Refresh()` skips cleanup
and `NodeGroups()` excludes the group. If the API returns NotFound during the
cleanup patch from 004, the provider remembers the deleted UID and skips it
even while the lister is stale. A replacement under the same name becomes
eligible as soon as its new UID appears in the lister.

`TestRefreshKeepsScalingAfterMachineDeploymentDeletion` covers both deletion
orders, increases the surviving group's replicas and checks the replacement.

`NodeGroupForNode()` is unchanged: a node that is still left from the deleted
MachineDeployment keeps its node group, as with a `0:0` entry.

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

### 012-ignore-unconfigured-machine-deployments.patch

A node can belong to a MachineDeployment that is missing from the current
`--nodes` arguments while NodeGroup status is being populated. Reporting an
error for that node prevents the autoscaler from building templates for the
configured groups.

Backport the MCM lookup change from [Gardener 1.35](https://github.com/gardener/autoscaler/commit/0c36fcdad154641c1564daa2b6a7e3fc6154ef98).
The provider treats nodes of unlisted deployments as unmanaged. Configured
groups, including `0:0` entries, still resolve by name. Errors reading the
MachineSet or finding its owner still propagate.

The regression test looks up both nodes, scales the configured group and
checks that the other deployment keeps its original replica count.
