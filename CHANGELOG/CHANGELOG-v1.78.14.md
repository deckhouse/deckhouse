# Changelog v1.78.14

## Know before update


 - Updating legacy VCD mode restarts capcd-controller-manager. New CloudEphemeral nodes can proceed with CAPI machine-to-node binding and scheduling after infrastructure initialization completes.

## Fixes


 - **[cloud-provider-vcd]** Backports the VCD legacy CAPCD initialization status fix so CloudEphemeral machines can transition from Provisioning to Running after their Nodes become Ready.
    Updating legacy VCD mode restarts capcd-controller-manager. New CloudEphemeral nodes can proceed with CAPI machine-to-node binding and scheduling after infrastructure initialization completes.
 - **[deckhouse-controller]** The packages.deckhouse.io/apply-now annotation now skips update windows and notification delays for intermediate Application upgrades through the specified version.
 - **[documentation]** The documentation builder can now fetch module documentation from registries accessible only through the cluster proxy.
    Documentation pods restart on upgrade if a cluster proxy is configured. Add any S3 and STS endpoints that require direct access to ClusterConfiguration.proxy.noProxy.
 - **[registry]** Fix duplicate `docker.io` mirror table in `containerd` v1 config when a `RegistryUpstream` matches `docker.io` while the `registry` module does not manage nodes.

## Fixed vulnerabilities

```yaml
common:
  debugContainer:
  - CVE-2026-97044
  - CVE-2026-97047
descheduler:
  descheduler:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
verticalPodAutoscaler:
  admissionController:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  recommender:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  updater:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
```
