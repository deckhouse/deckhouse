## Patches

### 001-go-mod.patch

Bumps Go module dependencies to remediate CVEs reported by Trivy for the
cluster-autoscaler binary. The vulnerabilities live in indirect/build
dependencies that are linked into the binary (x/crypto/ssh, x/net, k8s
staging modules), not in cluster-autoscaler logic, so the fix is a pure
`go.mod`/`go.sum` bump. The gardener tag stays `v1.32.3`.

Applied to both `cluster-autoscaler/go.mod` and `cluster-autoscaler/apis/go.mod`:

- `go` directive: `1.23.0` (+ `toolchain go1.23.2`) -> `1.26.0`
- `google.golang.org/grpc`: `v1.65.0` -> `v1.83.2` (CVE-2026-84303, CVE-2026-84304, CVE-2026-84445)
- `go.opentelemetry.io/otel/exporters/otlp/otlptrace` and
  `.../otlptrace/otlptracegrpc`: `v1.45.0` (CVE-2026-81870 / GO-2026-6505).
- `go.opentelemetry.io/otel/sdk` and `go.opentelemetry.io/otel/trace`: `v1.47.0`
  ([CVE-2026-128085](https://github.com/open-telemetry/opentelemetry-go/security/advisories/GHSA-q7gw-24fr-5p69));
  core `otel`, `otel/metric`, `otel/log` and `otel/sdk/metric` follow to `v1.47.0`
- `go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc`:
  `replace` to `v0.53.0`. `google.golang.org/api` (pulled to `v0.264.0` by the
  bumps above) requires `v0.61.0`, which removed `UnaryClientInterceptor`, still
  called by `k8s.io/apiserver` and `k8s.io/cri-client` of this minor
- `golang.org/x/net`: `v0.38.0` -> `v0.58.0` (HTML parser / HTTP2 / idna CVEs)
- `golang.org/x/text`: `v0.23.0` -> `v0.42.0` (Unicode processing CVEs)
- `golang.org/x/sys`: `v0.31.0` -> `v0.48.0`
- `golang.org/x/crypto`: `v0.36.0` -> `v0.57.0` (x/crypto/ssh CVEs)
- `github.com/google/cel-go`: left at `v0.22.0` (apiserver 0.32.x incompatible with cel-go >= v0.29; GO-2026-6094 covered by VEX — NativeTypes/ParseStructTag not used)
- `azidentity`: `v1.5.2` -> `v1.6.0`; `jwt/v4`: `v4.5.0` -> `v4.5.2`
- `github.com/opencontainers/runc`: `v1.2.1` -> `v1.2.9`. This does not change
  the image — no runc package is linked into the 1.32 binary, so scanners report
  no runc findings here and `go version -m cluster-autoscaler` lists the same
  module set with and without the pin. It is kept only to keep the module graph
  free of a known-vulnerable version and to stay in sync with `1.31/`
- `k8s.io/kubernetes`: `v1.32.0` -> `v1.32.10`, and all `k8s.io/*` staging
  modules (require + replace) synced to `v0.32.10` (kube-controller-manager
  SSRF, CVE-2025-13281)

The existing OpenVEX statements cover the seven HTML/HTTP2 findings in
`x/net v0.58.0`; this update preserves that version and those mitigations.

To recreate this patch, check out the clean tag and re-apply the bumps:

```shell
git clone <SOURCE_REPO>/gardener/autoscaler.git
cd autoscaler && git checkout v1.32.3
cd cluster-autoscaler
go get google.golang.org/grpc@v1.83.2 \
  go.opentelemetry.io/otel/sdk@v1.47.0 \
  go.opentelemetry.io/otel/trace@v1.47.0 \
  go.opentelemetry.io/otel/exporters/otlp/otlptrace@v1.45.0 \
  go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc@v1.45.0 \
  golang.org/x/crypto@v0.57.0 \
  golang.org/x/net@v0.58.0 \
  golang.org/x/sys@v0.48.0 \
  golang.org/x/text@v0.42.0 \
  github.com/Azure/azure-sdk-for-go/sdk/azidentity@v1.6.0 \
  github.com/golang-jwt/jwt/v4@v4.5.2 \
  github.com/opencontainers/runc@v1.2.9
go get k8s.io/kubernetes@v1.32.10
# sync every k8s.io/* require and replace directive to v0.32.10
go mod edit -replace=go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc=go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc@v0.53.0
cd apis
go get google.golang.org/grpc@v1.82.1 \
  golang.org/x/net@v0.56.0 \
  golang.org/x/text@v0.39.0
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
