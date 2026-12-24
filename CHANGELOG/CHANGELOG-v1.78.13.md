# Changelog v1.78.13

## Know before update


 - Cilium agents restart and recalculate policies for existing pods. Previously missing traffic restrictions may take effect.

## Features


 - **[istio]** Add the `alliance.healthcheck.enabled` setting to allow disabling `alliance-healthcheck`.
    The `metadata-exporter` pod restarts once on upgrade due to the new `ALLIANCE_HEALTHCHECK_ENABLED` environment variable.

## Fixes


 - **[cloud-provider-openstack]** Restore `capiMachineDeploymentSpecPatch` in the registration secret so that upgrading a cluster from 1.77 to 1.78 no longer wipes `failureDomain` from CAPI MachineDeployments and rolls the nodes.
    No effect on clusters already running 1.78 — node-controller applies the restored patch idempotently over the v2 machine-template contract.
 - **[cloud-provider-zvirt]** Fixes csi-driver startup crash "TLS not configured" when insecure is false and no caBundle is set (fallback to the system CA pool), fixes volume resize finalizing without node filesystem expansion when ControllerExpandVolume is retried, and allows the first ModuleConfig v2 enable on a running cluster without manual namespace creation via dhctl.
 - **[cni-cilium]** Fixed a race that could leave pods sharing a security identity with incomplete network policies.
    Cilium agents restart and recalculate policies for existing pods. Previously missing traffic restrictions may take effect.
 - **[docs]** External module documentation remains available when a page uses the module-include shortcode.
 - **[docs]** Restored missing Deckhouse Platform articles in search results and fixed search indexing for pages with force_searchable set to true.

## Fixed vulnerabilities

```yaml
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
