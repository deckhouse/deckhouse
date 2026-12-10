# Changelog v1.78.7

## Know before update


 - Control plane components restart on all master nodes, and kubelet restarts on all nodes.
 - The kube-apiserver restarts on control plane nodes during the update.

## Features


 - **[admission-policy-engine]** Report PSS Restricted violations in system namespaces and verify Gatekeeper audit coverage before upgrading to 1.79.
 - **[registry]** The registry push endpoint supports Gateway API with the alb module.
    The registry-push Ingress follows the global modules.ingress.enabled setting.

## Fixes


 - **[admission-policy-engine]** Fixed CVE-2026-128085 in `go.opentelemetry.io/otel/sdk`, CVE-2026-128085 in `go.opentelemetry.io/otel/trace`, GO-2026-5932 in `golang.org/x/crypto` and CVE-2026-97044 and CVE-2026-97047 in `golang.org/x/net`.
 - **[candi]** Kubernetes is updated to 1.35.12, 1.36.8 and 1.37.4, and 1.33 and 1.34 are patched, to fix CVE-2026-124275 in kube-apiserver and CVE-2026-126533 in kube-controller-manager.
    Control plane components restart on all master nodes, and kubelet restarts on all nodes.
 - **[cloud-provider-vcd]** Detect VCDInstanceClasses using the obsolete mainNetwork field.
 - **[common]** Fixed CVE-2026-78659, CVE-2026-78660, CVE-2026-78661, CVE-2026-78663, CVE-2026-78669, CVE-2026-97032, CVE-2026-97044, CVE-2026-97045 and CVE-2026-97047 in `golang.org/x/net`.
 - **[control-plane-manager]** Kubernetes API clients now receive a warning when a custom resource response contains masked sensitive fields, including during dry-run.
    The kube-apiserver restarts on control plane nodes during the update.
 - **[deckhouse]** Added global hook to sync ingress and gateway api settings.
 - **[multitenancy-manager]** Fixed CVE-2026-97044 and CVE-2026-97047 in `golang.org/x/net`.
 - **[node-manager]** Fix MCM autoscaler failures during deletion annotation cleanup and startup without node groups, and keep CAPI autoscaling working in clusters with manually joined Static nodes.
 - **[registry]** Fix pulling images from Docker Hub (`docker.io`) when the `registry` module is enabled without an explicit `RegistryUpstream` for `docker.io`.
    the `registry-agent` pods will be restarted on all nodes.
 - **[user-authn]** Fixed CVE-2026-128085 in `go.opentelemetry.io/otel/trace` and CVE-2026-97044 and CVE-2026-97047 in `golang.org/x/net`.
 - **[user-authz]** Fixed CVE-2026-128085 in `go.opentelemetry.io/otel/sdk`, CVE-2026-128085 in `go.opentelemetry.io/otel/trace` and CVE-2026-97044 and CVE-2026-97047 in `golang.org/x/net`.

## Chore


 - **[docs]** Listed the d8 dist command group in the Deckhouse CLI overview.

## Fixed vulnerabilities

```yaml
documentation:
  docsBuilder:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
nodeManager:
  clusterAutoscaler133:
  - CVE-2026-128085
  - CVE-2026-78659
  - CVE-2026-78660
  - CVE-2026-78661
  - CVE-2026-78663
  - CVE-2026-78669
  - CVE-2026-97032
  - CVE-2026-97045
  clusterAutoscaler134:
  - CVE-2026-128085
  - CVE-2026-78659
  - CVE-2026-78660
  - CVE-2026-78661
  - CVE-2026-78663
  - CVE-2026-78669
  - CVE-2026-97032
  - CVE-2026-97045
  clusterAutoscaler135:
  - CVE-2026-128085
  - CVE-2026-78659
  - CVE-2026-78660
  - CVE-2026-78661
  - CVE-2026-78663
  - CVE-2026-78669
  - CVE-2026-97032
  - CVE-2026-97045
  clusterAutoscaler136:
  - CVE-2026-128085
  - CVE-2026-78659
  - CVE-2026-78660
  - CVE-2026-78661
  - CVE-2026-78663
  - CVE-2026-78669
  - CVE-2026-97032
  - CVE-2026-97045
  clusterAutoscaler137:
  - CVE-2026-128085
  - CVE-2026-78659
  - CVE-2026-78660
  - CVE-2026-78661
  - CVE-2026-78663
  - CVE-2026-78669
  - CVE-2026-97032
  - CVE-2026-97045
```
