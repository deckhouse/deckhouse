## Patches

Warning! Some required patches that extend kubernetes functionally located in `ee/modules/000-common/images/kubernetes/patches/`
directory.

### 000-gomod.patch

Bumps Go dependencies in the root `go.mod`/`go.sum` (and the `go` directive in `go.work` where needed) to fix known CVEs in the Kubernetes binaries, including `kube-proxy`. The build runs `GOWORK=off go mod vendor` after the patches are applied, so only the root module files are changed; staging modules pick up the new versions through MVS.

On all versions the binaries are built with `golang.org/x/net` v0.62.0 (with `golang.org/x/crypto` v0.58.0 and `golang.org/x/text` v0.43.0), `google.golang.org/grpc` v1.85.0 (includes the fix for the HTTP/2 control buffer deadlock over Unix sockets, grpc/grpc-go#9330), `go.opentelemetry.io/otel`, `otel/sdk`, `otel/exporters/otlp/otlptrace` and `otlptracegrpc` v1.45.0 (with `go.opentelemetry.io/proto/otlp` v1.11.0). This moves `otlptracegrpc` from the upstream v1.27.0-v1.40.0 to v1.45.0.

The patch is carried on 1.31 (CSE only) through 1.36 and must apply first (`000`), before patches that touch `go.work.sum` or source code. Regenerate it with `go get` on the upstream tag with the whole patch set applied. Remove the bumps once the upstream patch release ships the same or newer versions.

### local-init-configuration.patch

We want to include in join data the following:

```yaml
apiVersion: kubeadm.k8s.io/v1beta2
kind: InitConfiguration
localAPIEndpoint:
  advertiseAddress: { { .nodeIP | quote } }
  bindPort: 6443
```

> Consider finding a way to do it without patching the `kubeadm` or make a PR to the upstream.

### pdb-daemonset.patch

Supports DaemonSets in disruption controller by adding /scale subresource to daemonsets API. It allows to control the eviction rate of DaemonSet pods.

> Upstream PR https://github.com/kubernetes/kubernetes/pull/98307.

### fix-mount-hostaliases.patch

Fixes a bug where pods with hostNetwork ignored host aliases (k8s < 1.32):

> https://github.com/kubernetes/kubernetes/pull/126460

### resource-quota-ignore-mechanism.patch

Add resource quota ignore mechanism for k8s pvc and pod based on labels

### kubelet-graceful-shutdown-cleanup-memory-manager-state

This patch ensures that the Memory Manager state file is removed during a graceful node shutdown.

The Memory Manager stores the node memory state in a file. After a reboot, the amount of used memory may slightly differ from the previous state, which can make the stored state invalid and prevent the kubelet from starting. Removing the state file before shutdown ensures that the Memory Manager starts with a clean state after the reboot.
See issue: https://github.com/kubernetes/kubernetes/issues/131253

### kubelet-disable-k-panic-check

Kubelet strictly checks that the `kernel.panic` parameter equals 10, now, regardless of kubelet settings, only a warning is used. The `kernel.panic` parameter itself is strictly controlled by the DKP platform

### namespace-list-acl-filtering.patch

Two related mechanisms, both opt-in and both leaving default `list/get/watch`
behavior for any client that doesn't ask otherwise completely unchanged:

**Namespaces (unconditional).** Users without cluster-wide `list/get/watch
namespaces` receive an ACL-filtered response for `GET /api/v1/namespaces`,
`GET /api/v1/namespaces/{name}` and `WATCH /api/v1/namespaces` instead of a
flat 403. The kube-apiserver authorization filter bypasses the initial 403
for these three verbs and delegates filtering to the Namespace storage, which
queries the aggregated extension API `authorization.deckhouse.io/v1alpha1`
resource `accessiblenamespaces` served by `permission-browser-apiserver`
(APIService `v1alpha1.authorization.deckhouse.io`) and returns only
accessible namespaces. `watch` synthesizes `ADDED`/`DELETED` events when the
user's accessible-namespace set changes mid-watch (polling
`accessiblenamespaces`, ~1s cadence) -- the canonical OpenShift
`userProjectWatcher` pattern.

**Generic `-A --scope=<kind>` (opt-in, every built-in namespaced resource).**
The same mechanism generalized to arbitrary namespaced resources, gated by two
request headers (`X-Deckhouse-Scope`, `X-Deckhouse-Project`) rather than being
unconditional: absent header, absent bypass, byte-for-byte vanilla behavior.
`scope=accessible` reproduces the namespaces mechanism's RBAC-floor
semantics for any resource; `scope=projects|project:<name>` additionally
classify by the `projects.deckhouse.io/project` namespace label
(multitenancy-manager's Project CRD), and `scope=system` by a fixed name-based
allowlist (`default`, `d8-*`, `kube-*`) independent of that label -- both
resolved via a direct loopback `Namespace LIST` rather than a new
permission-browser endpoint.

Coverage is wired centrally in `pkg/controlplane/apiserver`'s `InstallAPIs`,
which walks every built-in API group's storage map and attaches the filter to
each namespaced, non-subresource resource backed by a `*genericregistry.Store`
(via the promoted `DeckhouseScopeStore` method). No per-resource storage.go
edits. `namespaces` is excluded structurally (it wraps rather than embeds its
Store and keeps its own unconditional filter above).

Namespaced **CustomResourceDefinitions** are covered too, wired analogously in
apiextensions-apiserver's `crdHandler.getOrCreateServingInfoFor` as each CRD
version's storage is built (`customresource.REST` also embeds
`*genericregistry.Store` and does not override List/Get/Watch, so the same
`store.ScopeFilter` hook applies); registration is dropped on CRD teardown.
Because that wiring edits the same two apiextensions files that
`010-x-kubernetes-sensitive-data` also edits, and the acl-filtering patch
applies before `010` in the chain, patch `010` is shipped **regenerated** so
its `customresource_handler.go` hunks apply cleanly on top of the CRD wiring —
a context-only re-roll, no semantic change to `010` (see its README entry).
Cluster-scoped CRDs are skipped (no namespace to classify/floor).

This whole mechanism (namespaces + generic `--scope` + CRD coverage) is carried
on every k8s version DKP builds — 1.32 through 1.36. The acl-filtering patch
keeps its per-version number (`006` on 1.32, `005` on 1.33/1.34, `007` on
1.35/1.36) since its position in each version's chain differs; the `010`
re-roll applies per version too.

The filter's `RBACFloor`/`Classify` loopback calls are served through a shared
TTL cache (default 1s, `SCOPEFILTER_RESOLVE_CACHE_TTL` /
`SCOPEFILTER_WATCH_POLL_INTERVAL` to tune) with singleflight de-duplication, so
many concurrent `--scope` watches collapse to ~one `permission-browser` resolve
per key per TTL instead of one per watch per poll tick.

See `k8s.io/apiserver/pkg/registry/generic/scopefilter` (staging) for the
shared implementation both mechanisms build on.

If `permission-browser-apiserver` is not present/unavailable (APIService is
not `Available=True` or a request fails), both mechanisms fall back to
vanilla Kubernetes (403 for users without permissions).

### kubelet-inappropriate-manifest-name.patch

This patch ensures that files like `kube-apiserver.backup`, `kube-apiserver.yaml.bak`, or any other non-YAML files are not processed as static pod manifests,
this prevents kubelet from accidentally processing backup files or other non-manifest files in the `/etc/kubernetes/manifests directory`.
See issues:
- https://github.com/kubernetes/kubernetes/issues/55596
- https://github.com/kubernetes/kubernetes/issues/129364 -> https://github.com/kubernetes/kubernetes/pull/105695

### set-usage-GOPROXY.patch

Removes GOPROXY=off from the build so that our value is used when building the image.

### 010-x-kubernetes-sensitive-data.patch
x-kubernetes-sensitive-data marks a field as containing sensitive data (e.g. passwords, API keys).
When set the API server will: encrypt the value at rest in etcd (using the same transformer as Secrets) hide the field from get/list/watch responses unless the caller has RBAC permissions to access the sensitive subresource and unconditionally mask the value in audit logs.
See our KEP:
- https://github.com/kubernetes/enhancements/pull/5937
- https://github.com/kubernetes/enhancements/issues/5933

> Note (Deckhouse): the `apiserver.go` / `customresource_handler.go` hunks of
> this patch were regenerated so they apply cleanly on top of the CRD
> scope-filter wiring added by `namespace-list-acl-filtering.patch` (which
> applies earlier in the chain). This is a context-only re-roll — the
> sensitive-data feature itself is unchanged. If you update this patch,
> regenerate it against a tree that already has the earlier patch applied.

### 011-fix-stale-token-metrics.patch

Patch enhances the observability of stale ServiceAccount tokens by adding namespace and name labels to the `serviceaccount_stale_tokens_total` metric.

Why it is needed:
Previously, the `serviceaccount_stale_tokens_total` metric was a simple counter without any labels. While it indicated that some clients were using outdated tokens (past their warnafter threshold), it provided no information about which ServiceAccounts were responsible

### fix-scheduler-node-graceful-shutdown.patch

Patch prevents the scheduler from placing new pods on nodes that are in graceful shutdown.

Why it is needed:
During graceful node shutdown, kubelet reports the shutdown state through the `NodeReady` condition. The scheduler must treat such nodes as unschedulable and react to `NodeReady` condition updates so pods can be queued again when the shutdown state is cleared.

> Upstream PR https://github.com/kubernetes/kubernetes/pull/139249

### short-del-timeout-for-mirror.patch
Added a 5s timeout context wrapping the Delete call in DeleteMirrorPod, that kubelet can proceed immediately after the API call times out or succeeds, restoring normal static pod re-creation latency.

See issues:
- https://github.com/kubernetes/kubernetes/issues/139502

### fix-container-memory-usage-in-resize-validation.patch (1.34+)

Fixes a kubelet panic in `validateMemoryResizeAction`
(`pkg/kubelet/kuberuntime/kuberuntime_manager.go`): the per-container check
dereferences `podUsageStats.Memory.UsageBytes` instead of
`cStats.Memory.UsageBytes`. That pointer is nil-checked only in the
`podLimitDecreasing` branch, so an in-place resize decreasing **only a
container** memory limit panics kubelet when the runtime reports no pod-level
memory stats.

Only the source change is carried, the upstream test case is dropped.
`validateMemoryResizeAction` does not exist in 1.32/1.33, so the patch is
carried on 1.34 (`014`), 1.35 (`014`) and 1.36 (`013`) only.

> Upstream PR https://github.com/kubernetes/kubernetes/pull/141100

### order-sandbox-by-attempt-or-create-time.patch (1.32-1.34)

Makes `podSandboxByCreated.Less` order sandboxes by `Metadata.Attempt` instead of
`CreatedAt`, falling back to `CreatedAt` when either sandbox has no metadata
(`pkg/kubelet/kuberuntime/helpers.go`).

A system clock rollback (common at boot, when NTP starts around the static pods)
can make an older sandbox look newer than the current one. Kubelet then picks the
stale sandbox as the latest one, and the runtime refuses to create a new sandbox
because the pod name is still reserved by the previous attempt. The attempt
counter is monotonic and immune to clock jumps, so it is the correct ordering key.

Only the source change is carried, the upstream test case is dropped. k8s 1.35+
already ship this code, so the patch is carried on 1.32 (`015`), 1.33 (`014`) and
1.34 (`015`) only.

> Upstream PR https://github.com/kubernetes/kubernetes/pull/130551

### json-patch-require-value.patch

Rejects JSON Patch operations without the `value` member where `gopkg.in/evanphx/json-patch.v4` dereferences a nil value and kube-apiserver panics while applying the patch:

- `add` and `replace` that target the whole document (`"path": ""`), in v4.12.0 and v4.13.0;
- `test` with any path. v4.12.0 panics when the tested field is missing or `null`; v4.13.0 does not panic but lets such a test pass, which makes no sense either.

The check runs before `Patch.Apply` in every place kube-apiserver applies a JSON Patch:

- `PATCH` requests with `application/json-patch+json` (`pkg/endpoints/handlers/patch.go`), answered with `400 Bad Request`;
- patches returned by mutating admission webhooks (`pkg/admission/plugin/webhook/mutating/dispatcher.go`);
- patches produced by MutatingAdmissionPolicy (`pkg/admission/plugin/policy/mutating/patch/json_patch.go`).

The shared check lives in a new package, `k8s.io/apiserver/pkg/util/jsonpatch`. It checks whether the `value` key is present, so an explicit `"value": null` is still accepted.

`add` and `replace` operations with a non-empty path and no `value` are deliberately left as they are: the library treats the missing value as `null` there. RFC 6902 requires `value`, but rejecting such patches would break existing clients.

The patch is carried on 1.31 (`013`), 1.32 (`016`), 1.33 (`016`), 1.34 (`017`), 1.35 (`016`) and 1.36 (`015`). 1.31 is built for CSE only; MutatingAdmissionPolicy does not exist there, so the 1.31 patch covers `PATCH` requests and mutating webhooks only.

### limit-field-manager-validation-errors.patch

Bounds the errors `ValidateFieldManager` (`k8s.io/apimachinery/pkg/apis/meta/v1/validation`) returns for an invalid field manager:

- a value longer than 128 bytes gets a single `FieldValueTooLong` error, and its characters are not checked;
- a shorter value gets an error for the first non-printable character only.

Before the patch, every non-printable character produced its own `FieldValueInvalid` error, and each of these errors carried the whole value. A long `fieldManager` query parameter of a create, update or patch request, or a long `managedFields[].manager` in an object, made kube-apiserver build an error list that grows quadratically with the value length and join it into the `422` message. Such a request took seconds of CPU and a lot of memory, and the response was huge. Now the `422` response contains a single cause. Valid values are not affected.

The patch is carried on 1.31 (`014`), 1.32 (`017`), 1.33 (`017`), 1.34 (`018`), 1.35 (`017`) and 1.36 (`016`).

### cve-2026-124275-jsonpath-concurrent-findresults.patch (1.32-1.34)

Fixes CVE-2026-124275. `JSONPath.FindResults` in `staging/src/k8s.io/client-go/util/jsonpath/jsonpath.go` rewrote the shared parsed template while it evaluated a `range`, so concurrent Table reads of custom resources whose CRD has an `additionalPrinterColumns[].jsonPath` with `range` raced in kube-apiserver. The race can crash kube-apiserver and, on some builds, lead to code execution in it. The patch evaluates on a per-call copy of the template and passes the nodes explicitly.

The patch is a verbatim copy of the upstream release-1.35 cherry-pick, including its test: run `go test -mod=readonly -race k8s.io/client-go/util/jsonpath` on the patched tree. It is carried on 1.32 (`018`), 1.33 (`018`) and 1.34 (`019`), which upstream no longer patches; 1.35.12 and 1.36.8 already have the fix.

> Upstream PR https://github.com/kubernetes/kubernetes/pull/144798, advisory https://github.com/kubernetes/kubernetes/issues/144789

### cve-2026-126533-metadata-client-validate-names.patch (1.32-1.34)

Fixes CVE-2026-126533. The client-go metadata client (`staging/src/k8s.io/client-go/metadata/metadata.go`) put names and namespaces into the request path without checks, so the garbage collector of kube-controller-manager resolved a crafted owner reference name such as `../../pods/<name>/proxy` to the proxy subresource and followed a redirect from the target with its service account token. The patch rejects names and namespaces that are not valid path segments, as the dynamic client does, and makes the HTTP client of the garbage collector refuse redirects (`cmd/kube-controller-manager/app/core.go`).

The patch is a copy of the upstream release-1.35 cherry-pick, including its tests: run `go test -mod=readonly k8s.io/client-go/metadata` on the patched tree. It is carried on 1.32 (`019`), 1.33 (`019`) and 1.34 (`020`). In all of them the garbage collector start function returns three values, as it does before 1.35. On 1.32 and 1.33 the `List` check is also placed before the watch-list branch that they still have, so both paths are covered. 1.35.12 and 1.36.8 already have the fix.

> Upstream PR https://github.com/kubernetes/kubernetes/pull/144795, advisory https://github.com/kubernetes/kubernetes/issues/144790
