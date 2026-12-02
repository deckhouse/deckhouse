## Patches

### 001-go-mod.patch

Bump go.mod dependencies to fix known CVEs.

### 002-go-mod.patch

Bump go.mod dependencies to fix known CVEs:
- CVE-2026-56854 (CRITICAL), CVE-2026-56855, CVE-2026-78662: golang.org/x/crypto -> v0.56.0
- CVE-2026-84304, GHSA-hrxh-6v49-42gf: google.golang.org/grpc -> v1.83.1
- GHSA-gcjh-h69q-9w9g: github.com/google/cel-go -> v0.29.0
- transitively required by the above: golang.org/x/net -> v0.58.0, golang.org/x/text -> v0.41.0, golang.org/x/mod -> v0.40.0

### 003-cleanup-shared-hc-firewall.patch

Backport of kubernetes/cloud-provider-gcp#1377 "Clean up shared node health
check firewall on external load balancer deletion" (not yet released).
On deletion of the last LoadBalancer service the CCM now also deletes the
shared node health check `k8s-<cluster-id>-node` and its firewall rule
`k8s-<cluster-id>-node-http-hc`, which previously outlived the cluster and
blocked `dhctl destroy` of `google_compute_network.kube`. Remove this patch
when the CCM version includes #1377.
