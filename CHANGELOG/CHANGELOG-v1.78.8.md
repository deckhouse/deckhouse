# Changelog v1.78.8

## Know before update


 - Updating the static API proxy Pod can interrupt its local endpoint for approximately 12 seconds. If the interruption exceeds the remaining leader lease renewal window, kube-scheduler or kube-controller-manager may trigger a leader election.

## Fixes


 - **[admission-policy-engine]** Remove the premature system namespace PSS migration alert in Deckhouse Platform 1.78.
 - **[candi]** Fix kubelet and containerd startup failures caused by low-integrity systemd drop-in files on Astra Linux SE 1.8.7 and later with mandatory integrity control enabled.
    Bashible schedules kubelet or containerd for restart when it installs, replaces, or removes the corresponding integrity drop-in.
 - **[cni-cilium]** Restore Cilium agent startup on nodes running Kaspersky Endpoint Security for Linux.
 - **[deckhouse]** Fix OpenTelemetry attribute length limits in the Deckhouse controller and webhook handler and update d8 to v0.34.13 with patched Docker and OpenTelemetry dependencies.
    The Deckhouse controller and webhook-handler pods restart during the update.
 - **[node-manager]** Exempt the node-local Kubernetes API proxy's required host access from Pod Security Standards checks.
    Updating the static API proxy Pod can interrupt its local endpoint for approximately 12 seconds. If the interruption exceeds the remaining leader lease renewal window, kube-scheduler or kube-controller-manager may trigger a leader election.
 - **[registry]** Account for the node-local registry proxy's required host access in Pod Security Standards checks.

## Fixed vulnerabilities

```yaml
deckhouse:
  webhookHandler:
  - CVE-2026-128085
  - CVE-2026-92542
  - CVE-2026-97054
deckhouseTools:
  web:
  - CVE-2026-128085
  - CVE-2026-92542
registrypackages:
  d8:
  - CVE-2026-128085
  - CVE-2026-92542
```
