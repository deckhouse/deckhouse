# Changelog v1.78.9

## Features


 - **[user-authn]** For OIDC and GitLab sign-ins, Dex warns if a client requests offline access and the offline session has no provider refresh token after sign-in. On clusters that support admission policies and bindings, Kubernetes warns when an OIDC DexProvider is created or updated with a nonempty scope list that omits offline_access.

## Fixes


 - **[admission-policy-engine]** Fixed CVE-2026-85280 in `github.com/go-openapi/swag/yamlutils` and CVE-2026-116591 in `github.com/klauspost/compress`.
 - **[deckhouse]** Keep the CNI configuration source priority annotation on Secret kube-system/d8-cni-configuration owned by the deckhouse-hook field manager, so nelm no longer prunes it on cloud-provider converges
 - **[multitenancy-manager]** Fixed CVE-2026-85280 in `github.com/go-openapi/swag/yamlutils` and CVE-2026-116591 in `github.com/klauspost/compress`.
 - **[node-manager]** Allow cluster-autoscaler to list and watch StaticMachineTemplates for CAPI scale-from-zero.
 - **[user-authn]** DexProviderCheck accepts corporate `.local` names and private IP addresses when checking sign-in URLs.
 - **[user-authn]** Each DexAuthenticator replica temporarily skips retries for refresh tokens it has recorded after a permanent error from Dex. The retry delay is one cookie refresh interval, capped at 24 hours.
 - **[user-authz]** Fixed CVE-2026-116591 in `github.com/klauspost/compress`.
 - **[user-authz]** Fixed a webhook reload failure when the `User`, `Group`, `ClusterProjectRoleBinding`, or `ProjectRoleBinding` API was unavailable.

## Fixed vulnerabilities

```yaml
common:
  debugContainer:
  - CVE-2026-116591
  - CVE-2026-85280
istio:
  cniV1x25x2:
  - CVE-2026-85280
  - CVE-2026-97044
  - CVE-2026-97047
  cniV1x27x9:
  - CVE-2026-85280
  - CVE-2026-97044
  - CVE-2026-97047
  cniV1x29x6:
  - CVE-2026-85280
  - CVE-2026-97044
  - CVE-2026-97047
  configAnalyzerV1x25x2:
  - CVE-2026-116591
  - CVE-2026-85280
  - CVE-2026-97044
  - CVE-2026-97047
  configAnalyzerV1x27x9:
  - CVE-2026-116591
  - CVE-2026-85280
  - CVE-2026-97044
  - CVE-2026-97047
  configAnalyzerV1x29x6:
  - CVE-2026-116591
  - CVE-2026-85280
  - CVE-2026-97044
  - CVE-2026-97047
  kialiV1x25x2:
  - CVE-2026-97044
  - CVE-2026-97047
  kialiV1x27x9:
  - CVE-2026-97044
  - CVE-2026-97047
  operatorV1x25x2:
  - CVE-2026-116591
  - CVE-2026-97044
  - CVE-2026-97047
  pilotV1x25x2:
  - CVE-2026-116591
  - CVE-2026-85280
  - CVE-2026-97044
  - CVE-2026-97047
  pilotV1x27x9:
  - CVE-2026-116591
  - CVE-2026-85280
  - CVE-2026-97044
  - CVE-2026-97047
  pilotV1x29x6:
  - CVE-2026-116591
  - CVE-2026-85280
  - CVE-2026-97044
  - CVE-2026-97047
  proxyv2V1x25x2:
  - CVE-2026-116591
  - CVE-2026-97044
  - CVE-2026-97047
  proxyv2V1x27x9:
  - CVE-2026-116591
  - CVE-2026-97044
  - CVE-2026-97047
  proxyv2V1x29x6:
  - CVE-2026-116591
  - CVE-2026-97044
  - CVE-2026-97047
  waypointController:
  - CVE-2026-85280
  - CVE-2026-97044
  - CVE-2026-97047
```
