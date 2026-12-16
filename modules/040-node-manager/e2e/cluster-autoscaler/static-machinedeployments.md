# Static MachineDeployments in Cluster Autoscaler changes

When changing Cluster Autoscaler (CA), review Static MachineDeployments alongside
cloud groups. A passing cloud scale-from-zero test does not cover the
StaticMachineTemplate informer or its RBAC.

This note describes the `clusterapi` provider reviewed at gardener/autoscaler
`v1.35.2`. Recheck the selected source tag and Deckhouse patches when updating CA;
this is not a claim that every future version behaves the same way.

## Distinguish the three cases

| Case | What CA sees | Required coverage |
| --- | --- | --- |
| Manually joined Static node | A Kubernetes Node; it need not have a CAPI Machine or MachineDeployment | Node-to-group association and providerID handling |
| CAPS-managed Static group | A CAPI MachineDeployment referring to StaticMachineTemplate | Discovery, scaling eligibility, infrastructure informer RBAC, including zero replicas |
| Cloud CAPI group | A CAPI MachineDeployment referring to a provider-specific template | Capacity, scale-up/down and that provider's RBAC |

A Node with `spec.providerID: static://...` is not evidence that the cluster has
a Static MachineDeployment. Likewise, a successful DVP scale-from-zero run only
proves the exercised DVP path, not access to StaticMachineTemplate. The Yandex
scale-from-zero test currently pins its groups to MCM with `use-mcm: "true"`;
other Yandex scenarios can use CAPI. Inspect the actual CA args and test manifest.

## Why a group that should be ignored can block CA

The reviewed CAPI provider lists all scalable resources allowed by its discovery
configuration. A namespace-only discovery selector also includes Static
MachineDeployments in that namespace. Without autodiscovery, the reviewed provider
lists across namespaces. Its controller does not use `--nodes` as an explicit
resource allowlist.

`newNodeGroupFromScalableResource()` accepts missing min/max annotations as zero
bounds. For a resource with `spec.replicas: 0`, it calls `CanScaleFromZero()` before
rejecting a group whose maximum size is zero. `InstanceCapacity()` attempts to
read the referenced infrastructure template even when CPU/memory annotations are
present. The template is loaded through a dynamic informer, and CA waits for its
cache to synchronize. Persistent `Forbidden` on list/watch prevents this wait
from completing until the controller is stopped.

The infrastructure type is taken from `infrastructureRef`: the same code can read
DeckhouseMachineTemplate for a cloud DVP group and StaticMachineTemplate for a
CAPS group. Do not blanket-exclude StaticMachineTemplate by kind: eligibility
must be determined from the intended discovery and scaling contract.

## Rules for changes and reviews

- Inspect the running `--cloud-provider`, discovery arguments and image. A shared
  ServiceAccount name does not make the MCM and CAPI paths equivalent.
- Inventory MachineDeployments, their replica counts, min/max annotations and
  infrastructure references. Include groups outside the intended cloud test.
- Check the effective ServiceAccount permissions for every referenced template.
  A cluster-wide list of a namespaced resource needs ClusterRole permissions via
  a ClusterRoleBinding; a namespaced Role alone is insufficient for that request.
- Keep StaticMachineTemplate permissions in node-manager's CA RBAC. Provider
  modules can aggregate permissions for their own templates. Rights assigned to
  node-controller or to user-authz roles do not automatically reach the CA SA.
- Exercise a cloud CAPI scale-from-zero operation with an unrelated Static
  MachineDeployment at zero replicas in the same discovery scope. Verify that
  the cloud operation and later CA loops complete, not only that the Pod is Ready.
- Test managed and excluded groups separately. Do not test just a resource name
  in rendered YAML: assert the API group, verbs and binding subject.
- Treat a reported Deckhouse version as the observation point. Establish the
  introduction boundary from source/image/configuration history before calling
  a patch release the cause.

## Fix ownership

The immediate RBAC fix belongs to Deckhouse node-manager. MR
[!2355](https://fox.flant.com/deckhouse/deckhouse/-/merge_requests/2355) adds read
permissions for StaticMachineTemplate to the Role and ClusterRole used by CA.
It does not change discovery or the order of eligibility checks.

Early rejection belongs to the generic `cloudprovider/clusterapi` implementation
in [kubernetes/autoscaler](https://github.com/kubernetes/autoscaler), which
Deckhouse consumes through gardener/autoscaler. Move the existing check for
invalid/no scaling capacity before `CanScaleFromZero()`. Preserve the existing
semantics for `min == max > 0`; do not replace the check with `max > min`.

The regression test should prove that an excluded zero-replica resource causes no
infrastructure informer/API access, while an eligible cloud group still builds
its NodeGroup and can read its template. Keep tests for positive and zero
replicas and for eligible/ineligible bounds. A Deckhouse patch against each
supported gardener tag can deliver the fix before the upstream release contains
it. Cloud-provider-dvp/yandex templates are not the owning layer for this generic
control-flow change. The same check ordering was still present in upstream commit
[`94cc6bb9b4f3`](https://github.com/kubernetes/autoscaler/blob/94cc6bb9b4f3dbce97f218aecff869f4f841f2d0/cluster-autoscaler/cloudprovider/clusterapi/clusterapi_nodegroup.go#L615),
checked on 2026-12-15. The early check is proposed in
[upstream #10894](https://github.com/kubernetes/autoscaler/pull/10894) and
[Deckhouse !2367](https://fox.flant.com/deckhouse/deckhouse/-/merge_requests/2367).

Upstream [#10619](https://github.com/kubernetes/autoscaler/pull/10619), merged on
2026-12-07, already checks list/watch permissions through SelfSubjectAccessReview
before starting the infrastructure informer. A denied review avoids the blocking
lookup and allows annotation fallback. Its 30-second timeout applies to the
access-review request, not to `WaitForCacheSync`. The checked gardener tags
1.33.1, 1.34.4, 1.35.2 and 1.36.1 do not contain this change. In current upstream
master the early check avoids unnecessary template and permission lookups for
excluded groups; it is not the only protection against the original RBAC failure.

Reordering the checks does not make a genuinely managed template's permissions
optional, and it does not add a timeout or cancellation policy for other informer
failures. Those are separate changes requiring their own semantics and tests.

## Verification boundaries

The review confirmed that CA versions, provider patches, Deployment, RBAC and
the deployment-requirements hook were identical in Deckhouse `1.78.0`, `1.78.4`
and `1.78.5`. The reported incident was observed on `1.78.5`; its first affected
release was not established. The initial RBAC review used read-only cluster checks. The follow-up mixed DVP
regression, including a zero-replica Static MD and cloud scale from zero, is
tracked in [!2367](https://fox.flant.com/deckhouse/deckhouse/-/merge_requests/2367).

## Sources

- [CAPI resource discovery, gardener v1.35.2](https://github.com/gardener/autoscaler/blob/v1.35.2/cluster-autoscaler/cloudprovider/clusterapi/clusterapi_controller.go#L873)
- [Eligibility check ordering](https://github.com/gardener/autoscaler/blob/v1.35.2/cluster-autoscaler/cloudprovider/clusterapi/clusterapi_nodegroup.go#L546)
- [Missing min/max annotation handling](https://github.com/gardener/autoscaler/blob/v1.35.2/cluster-autoscaler/cloudprovider/clusterapi/clusterapi_utils.go#L190)
- [Infrastructure capacity lookup](https://github.com/gardener/autoscaler/blob/v1.35.2/cluster-autoscaler/cloudprovider/clusterapi/clusterapi_unstructured.go#L311)
- [Dynamic informer and cache sync](https://github.com/gardener/autoscaler/blob/v1.35.2/cluster-autoscaler/cloudprovider/clusterapi/clusterapi_controller.go#L970)
- [Deckhouse Static MD construction at the reviewed release](https://fox.flant.com/deckhouse/deckhouse/-/blob/54806fce83ec5f220595ec361f649bf15ca6c2da/modules/040-node-manager/images/node-controller/src/internal/controller/capi/machinedeployment.go#L392)
- [CA RBAC](../../templates/cluster-autoscaler/rbac-for-us.yaml)
- [Yandex MCM test group](tests/common/manifests/nodegroup-100-yandex.yaml)
- [DVP CAPI test group](tests/common/manifests/nodegroup-100-dvp.yaml)
