## Patches

These patches are applied to gardener `v1.36.1`. The same build is used for
the k8s 1.36 and 1.37 images (see `oss.yaml`).

Since `v1.36.0` gardener registers cloud providers through
`cloudprovider/router`, and the mcm provider is compiled in only with the `mcm`
build tag (`router_mcm.go`). `werf.inc.yaml` therefore builds 1.36+ with
`-tags mcm`; `router_all.go` is still built with that tag, so `clusterapi`
stays in the binary too. Without the tag the binary has no `mcm` provider and
`--cloud-provider=mcm` fails at startup.

### 001-go-mod.patch

Bumps Go module dependencies to remediate CVEs reported by Trivy for the
cluster-autoscaler binary. The vulnerabilities live in dependencies linked
into the binary, not in cluster-autoscaler logic, so the fix is a pure
`go.mod`/`go.sum` bump. The gardener tag stays `v1.36.1`.

Changes in `cluster-autoscaler/go.mod`:

- `google.golang.org/grpc`: `v1.79.3` -> `v1.83.2` (CVE-2026-84303, CVE-2026-84304,
  CVE-2026-84445, GHSA-hrxh-6v49-42gf)
- `go.opentelemetry.io/otel/exporters/otlp/otlptrace` and
  `.../otlptrace/otlptracegrpc`: `v1.45.0` (CVE-2026-81870 / GO-2026-6505).
- `go.opentelemetry.io/otel/sdk` and `go.opentelemetry.io/otel/trace`: `v1.47.0`
  ([CVE-2026-128085](https://github.com/open-telemetry/opentelemetry-go/security/advisories/GHSA-q7gw-24fr-5p69));
  core `otel`, `otel/metric`, `otel/log` and `otel/sdk/metric` follow to `v1.47.0`
- `github.com/google/cel-go`: `v0.26.1` -> `v0.30.0` (GO-2026-6094 / GHSA-gcjh-h69q-9w9g)
- `golang.org/x/mod`: `v0.35.0` -> `v0.41.0` (CVE-2026-56864, CVE-2026-56865)
- `golang.org/x/crypto`: `v0.52.0` -> `v0.58.0` (CVE-2026-56854, CVE-2026-56855, CVE-2026-78662)
- `golang.org/x/net`: `v0.55.0` -> `v0.62.0` (CVE-2026-46600)
- `golang.org/x/text`: `v0.37.0` -> `v0.43.0` (CVE-2026-56852)
- `golang.org/x/sys`: `v0.45.0` -> `v0.49.0`

`k8s.io/kubernetes` stays at `v1.36.2`: Trivy reports nothing against it.
In `cluster-autoscaler/apis/go.mod` `x/mod`, `x/net`, `x/text` and `x/sys`
are synced to the same versions.

`x/net v0.62.0` fixes CVE-2026-78661, CVE-2026-97045 and the HTTP/2 findings
CVE-2026-78659, CVE-2026-78660, CVE-2026-78663, CVE-2026-78669 and
CVE-2026-97032. The nested `apis` module uses the same fixed `x/net` version.

To recreate this patch, check out the clean tag and re-apply the bumps:

```shell
git clone <SOURCE_REPO>/gardener/autoscaler.git
cd autoscaler && git checkout v1.36.1
cd cluster-autoscaler
go get google.golang.org/grpc@v1.83.2 \
  go.opentelemetry.io/otel/sdk@v1.47.0 \
  go.opentelemetry.io/otel/trace@v1.47.0 \
  go.opentelemetry.io/otel/exporters/otlp/otlptrace@v1.45.0 \
  go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc@v1.45.0 \
  github.com/google/cel-go@v0.30.0 \
  golang.org/x/sys@v0.49.0 \
  golang.org/x/net@v0.62.0 \
  golang.org/x/text@v0.43.0 \
  golang.org/x/crypto@v0.58.0 \
  golang.org/x/mod@v0.41.0
cd apis
go get golang.org/x/net@v0.62.0 \
  golang.org/x/text@v0.43.0 \
  golang.org/x/mod@v0.41.0 \
  golang.org/x/sys@v0.49.0
go mod tidy
cd ..
go mod tidy
cd ..
git diff -- cluster-autoscaler/go.mod cluster-autoscaler/go.sum \
            cluster-autoscaler/apis/go.mod cluster-autoscaler/apis/go.sum \
  > 001-go-mod.patch
```

### 002-kruise-ads.patch

Makes cluster-autoscaler check PDBs for pods owned by `apps.kruise.io`
advanced DaemonSets instead of looking up an `apps/v1` DaemonSet. See the
top-level `README.md`.

### 003-scale-from-zero.patch

Calculates node group capacity from MachineDeployment annotations so a node
group can scale from zero. See the top-level `README.md`.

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

### No 006-fix-upcoming-nodes-deadlock-for-failed-node-groups.patch

Not needed since `v1.36.0`: upstream `GetUpcomingNodes()` already skips node
groups without an active scale-up request and backed-off node groups (it came
in with gardener's "Sync upstream v1.36.0").

### 011-refuse-unsafe-mcm-scale-up-rollback.patch

When a scale-up times out, CA asks the provider to undo the full increase,
even if some nodes have already joined. Reducing MachineDeployment replicas
can make MCM delete registered nodes. The MCM provider therefore returns an
error from `DecreaseTargetSize` and leaves the target unchanged.

CA still backs off the group. MCM may keep retrying and create extra VMs
after demand has subsided. Normal scale-down through `DeleteNodes` is unchanged.

The regression test checks that a rollback with one ready replica out of
three returns an error and issues no writes to the MCM API.

### 007-scale-up-timeout-for-long-unregistered-nodes.patch

Makes a scale-up whose machines never become nodes time out, so the node group
is backed off and the priority expander can fall back to another group.

In `v1.36.0`, `ClusterStateRegistry.updateScaleRequests` decides that a
scale-up is complete with `calculateUpcomingNodesInNodeGroup`, which is
`CurrentTarget - (Ready + Unready + Suspended + LongUnregistered)`
(upstream kubernetes/autoscaler#9860). Instances that are still unregistered
after `MaxNodeProvisionTime` move to `LongUnregistered` and stop counting as
upcoming, and this check runs before the scale-up timeout check. Both
deadlines expire about 15 minutes after the scale-up, a few seconds apart, so
the request is usually closed as a success: no `ScaleUpTimedOut` event, no backoff, and every 15
minutes CA scales up the same broken group again.

The patch keeps long-unregistered instances pending in `updateScaleRequests`
only:

```go
upcoming, ok := csr.getUpcomingNodesInNodeGroup(nodeGroupName)
// Long-unregistered nodes aren't upcoming, but they haven't fulfilled the request.
pending := upcoming + len(csr.perNodeGroupReadiness[nodeGroupName].LongUnregistered)
if !ok || pending <= 0 {
```

The request now reaches the timeout branch, which registers a failed scale-up
with the `timeout` error code and backs the node group off.
`calculateUpcomingNodesInNodeGroup` and `GetUpcomingNodes()` are unchanged, so
long-unregistered instances are still not injected into the cluster snapshot
as upcoming nodes. The patch also adds `TestLongUnregisteredScaleUpBacksOff`
(fails without the fix) and `TestScaleUpCompletionWithDeletedNodes` to
`clusterstate_test.go`.

This is a backport of the upstream fix:

- issue: https://github.com/kubernetes-sigs/cluster-autoscaler/issues/150
- PR: https://github.com/kubernetes-sigs/cluster-autoscaler/pull/157

The upstream code takes a `context.Context` and uses structured logging; the
patch adapts it to the `v1.36.0` API. 1.35 is not affected: there a scale-up
is complete only when registered nodes reach the target size, so
long-unregistered instances still hit the timeout. Drop this patch once the fix
is in a gardener autoscaler release that `oss.yaml` points to.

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
