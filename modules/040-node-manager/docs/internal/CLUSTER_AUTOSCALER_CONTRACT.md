---
title: "Cluster Autoscaler contract"
description: How node-controller, node-manager hooks and cloud providers expose node groups to Cluster Autoscaler.
---

Cluster Autoscaler (CA) scales a MachineDeployment (MD) for each zone of a CloudEphemeral NodeGroup.
It does not read NodeGroup directly. To diagnose a missing group, check `status.engine`, then follow
the discovery path for that engine. A missing MCM argument and a missing CAPI priority rule can have
the same cause.

See [scale-down and image builds](CLUSTER_AUTOSCALER.md), the [provider registration
contract](REGISTRATION_CONTRACT.md) and the [MachineTemplate contract](MACHINE_TEMPLATE_CONTRACT.md).
Paths below start in `modules/040-node-manager/`. Controller paths start in
`images/node-controller/src/internal/`.

## Discovery and priorities

The provider registers its engines (`machineClassKind` for MCM and `capiClusterKind` for CAPI), region and zones. node-controller keeps an existing
`status.engine`. When either engine is possible it checks existing MDs (MCM first), then defaults
to CAPI unless a non-empty `node.deckhouse.io/use-mcm` annotation selects MCM. See `controller/nodegroup/derived_status/compute.go`.

The hook `hooks/scheduling/cluster_autoscaler.go` takes one NodeGroup snapshot. It skips groups
without both bounds, groups other than CloudEphemeral and engines other than CAPI or MCM.
A group is scalable when `spec.cloudInstances.minPerZone < spec.cloudInstances.maxPerZone`.

| Setting | CAPI | MCM |
|---|---|---|
| Deployment and leader election lease | `cluster-autoscaler` | `cluster-autoscaler-mcm` |
| Provider | `clusterapi` | `mcm` |
| Start condition | At least one scalable CAPI group, even without an MD list | At least one non-deleting MD of a scalable MCM group and a non-empty argument list |
| Helm values under `nodeManager.internal` | `deployAutoscaler` | `deployAutoscalerMCM`, `autoscalerMCMNodes` |
| Discovery and bounds | `--node-group-auto-discovery=clusterapi:namespace=d8-cloud-instance-manager` and min/max annotations | One `--nodes=<min>:<max>:d8-cloud-instance-manager.<name>` per listed MD, including fixed groups |
| Priority pattern for an MD named `worker-abcd1234` | `^MachineDeployment/d8-cloud-instance-manager/worker-abcd1234$` | `^worker-abcd1234$` |

Both Deployments use the same image, ServiceAccount `cluster-autoscaler` and priority ConfigMap in
`d8-cloud-instance-manager`. Each process compares priorities, balances similar groups and tracks
cooldowns independently. A pod that fits both engines can trigger both. Changing only CAPI group
bounds updates MD annotations without changing the Deployment arguments. Changing MCM arguments
rolls out the MCM Deployment.

### MachineDeployment inventory

node-controller builds the MD name in `controller/nodegroup/common/machinedeployments.go` from
`[<prefix>-]<nodeGroup>-<first eight hex digits of sha256(clusterUUID + zone)>`.
Without `spec.cloudInstances.zones` the controller takes the union of provider zones and the
`zone` annotations on existing MCM MDs. The controller uses `spec.settings.prefix` from the
global ModuleConfig for MD names and falls back to `ClusterConfiguration.cloud.prefix`.

If the deprecated `spec.settings.instancePrefix` in the `node-manager` ModuleConfig is set and
differs from the cluster prefix for 10 minutes, `NodeManagerInstancePrefixMismatch` fires.
Remove this setting from the `node-manager` ModuleConfig. The module ignores it, so existing
MD names stay the same.

`controller/nodegroup/inventory.go` lists MDs of the selected engine with label
`node-group=<nodeGroup>`, sorted by name. The hook consumes `status.machineDeployments` as published.
It never reconstructs names from the prefix or zones.

| Status | Effect |
|---|---|
| Field absent | Inventory unpublished. The group contributes no MCM arguments or specific priority patterns. CAPI discovery continues. `NodeGroupInventoryMissing` fires after 5 minutes for a CloudEphemeral group with engine CAPI or MCM. |
| `[]` | Published, no MDs. Same hook outputs, no missing inventory alert. |
| Entry with `name` and no deletion timestamp on the MD | The hook uses the group bounds for MCM and the configured priority for either engine. |
| `deleting: true` | The hook omits the priority pattern. MCM retains `--nodes=0:0:d8-cloud-instance-manager.<name>` to identify existing nodes. This entry alone cannot start the Deployment. CAPI still uses its own discovery. |

A failed list or status patch leaves the last published value in place. During an upgrade the
new hook may run before the controller publishes the first list. MCM scaling can pause and
priorities can temporarily fall back to the default. Upgrade or roll back both components together.

### Priority expander

With `--expander=priority,least-waste`, the hook groups anchored patterns by
`spec.cloudInstances.priority` in `nodeManager.internal.clusterAutoscalerPriorities`.
It escapes MD names with `regexp.QuoteMeta` and sorts each list and the MCM arguments.
The MCM group ID is the name alone even though the argument includes the namespace.
`templates/cluster-autoscaler/expander-cm.yaml` renders the `priorities` key of
`cluster-autoscaler-priority-expander`. With at least one pattern the hook adds `.*` at priority
`1`. With none the template writes `{}`. The highest matching priority wins and `least-waste`
breaks ties.

## Template nodes

CA needs a template to evaluate a pending pod before a real node is available. If a discovered
group has no usable NodeInfo, `No node info for` can abort scale-up for all groups of that CA in
Gardener 1.33–1.34. From 1.35 the affected group is skipped.

### CAPI MachineDeployment

`controller/capi/capi_cloud.go` supplies the input to `clusterautoscaler/capi/annotations.go`.
Patch `010` checks bounds before looking up infrastructure for a zero-replica MD or MachineSet.
Missing bounds, zero maximum or a maximum below the minimum exclude a group. Equal positive
bounds remain eligible. At zero replicas the provider also checks that it can build a template.

| Field | Format | Value | Written |
|---|---|---|---|
| Annotation `cluster.x-k8s.io/cluster-api-autoscaler-node-group-min-size` | Integer as a string | `minPerZone` | Always |
| Annotation `cluster.x-k8s.io/cluster-api-autoscaler-node-group-max-size` | Integer as a string | `maxPerZone` | Always |
| Annotation `capacity.cluster-autoscaler.kubernetes.io/labels` | `key=value,key=value`, keys sorted | `nodeTemplate.labels` plus three system labels: `node.deckhouse.io/group`, `node.deckhouse.io/type`, and `node-role.kubernetes.io/<nodeGroup>` with an empty value. On a key clash the system label wins. | Always |
| Annotation `capacity.cluster-autoscaler.kubernetes.io/taints` | `key=value:Effect` or `key:Effect`, comma-separated, sorted | `nodeTemplate.taints` | When the NodeGroup has taints |
| Annotations `capacity.cluster-autoscaler.kubernetes.io/cpu`, `.../memory` | Kubernetes quantity | The template capacity, see [Capacity](#capacity) | `maxPerZone > 0` and the capacity resolved |
| Annotation `capacity.cluster-autoscaler.kubernetes.io/ephemeral-disk` | Kubernetes quantity | Estimated allocatable ephemeral storage | Capacity resolved and the boot disk leaves space after kubelet reservations |
| `spec.replicas` | Integer | See [Field ownership](#field-ownership) | Always |
| `spec.template.spec.infrastructureRef` | `{apiGroup, kind, name}` | The infrastructure MachineTemplate | Always |

Scale-from-zero needs CPU and memory. MD annotations override matching resources in
`status.capacity` of the infrastructure MachineTemplate. For eligible
groups grant `get`, `list` and `watch` on its resource in both the Role and ClusterRole in
`templates/cluster-autoscaler/rbac-for-us.yaml`. Without those permissions informer synchronization
can block discovery even with CPU and memory annotations.

`templateEphemeralStorage` subtracts the nodefs eviction reserve and system-reserved storage
from the boot disk and rounds down to MiB. This estimate can be wrong for a separate kubelet
volume. node-controller does not synthesize per-zone topology labels or GPU annotations. Check the
actual template before relying on scale-from-zero for a pod with those requirements.

### MCM MachineDeployment

`controller/capi/mcm_machinedeployment.go` calls `clusterautoscaler/mcm/annotations.go` only
when `NodeCapacity` is available. The `zone` annotation remains independent of that check.

| Field | Format | Value | Written |
|---|---|---|---|
| Annotation `zone` | String | The zone | Always |
| Annotation `cluster-autoscaler.kubernetes.io/scale-from-zero` | `"true"` | — | `minPerZone == 0`, `maxPerZone > 0` and the capacity resolved |
| Annotations `cluster-autoscaler.kubernetes.io/node-cpu`, `node-memory` | Kubernetes quantity | The capacity, see [Capacity](#capacity) | Same |
| Annotation `cluster-autoscaler.kubernetes.io/node-region` | String | `region` from the registration | Same |
| Annotation `cluster-autoscaler.kubernetes.io/node-zone` | String | The zone | Same |
| `spec.template.spec.nodeTemplate.metadata.labels` | Map | The same three system labels and `nodeTemplate.labels`. On a key clash `nodeTemplate.labels` wins. | Always |
| `spec.template.spec.nodeTemplate.spec.taints` | List of `{key, value, effect}` | `nodeTemplate.taints` | When the NodeGroup has taints |
| `spec.template.spec.class.kind` | String | `machineClassKind` from the registration | Always |
| `spec.replicas` | Integer | See [Field ownership](#field-ownership) | Always |

Patch `003` reads these annotations for provider-specific machine classes. It sets
`topology.kubernetes.io/region` and `topology.kubernetes.io/zone`, assumes 110 pods,
`50378260Ki` of ephemeral storage and zero GPUs. It uses `resource.MustParse` for CPU and
memory. A malformed quantity can crash CA. With a positive minimum and no registered node,
MCM can lack a template even if the InstanceClass has a known size.

The provider handles two cases when the list is out of date.

- An MD in `--nodes` has disappeared. Patch `008` skips a lister miss and remembers the old UID
  on API NotFound during annotation cleanup. A replacement with the same name and a new UID can
  be discovered again.
- An existing MD is missing from `--nodes`. Gardener 1.35+ and patch `012` on 1.33–1.34 treat its
  nodes as unmanaged. Configured groups keep scaling. Errors reading the MachineSet or resolving
  its owner still propagate.

### Capacity

For `maxPerZone > 0`, `clusterautoscaler/capacity/capacity.go` resolves CPU and memory from the
InstanceClass named in `spec.cloudInstances.classReference`. The catalog is
`InstanceTypesCatalog/for-cluster-autoscaler`. For an unrecognized kind both quantities in
`spec.capacity` must be nonzero.

| Kind | Source |
|---|---|
| `YandexInstanceClass`, `ZvirtInstanceClass`, `DynamixInstanceClass` | `cores`, `memory` (MiB) |
| `VsphereInstanceClass` | `numCPUs`, `memory` (MiB) |
| `DVPInstanceClass` | `virtualMachine.cpu.cores`, `virtualMachine.memory.size` |
| `AWSInstanceClass` (`instanceType`), `AzureInstanceClass` (`machineSize`), `GCPInstanceClass` (`machineType`), `OpenStackInstanceClass` (`flavorName`) | the type in the catalog, then `spec.capacity` |
| `VCDInstanceClass` (`sizingPolicy`), `HuaweiCloudInstanceClass` (`flavorName`) | the type in the catalog only |
| Unrecognized kind | `spec.capacity` |

If the calculation fails with a zero minimum, validation fails for either engine. With a positive
minimum, CAPI reports a warning and renders the MD without capacity annotations. MCM does not
report this warning. The error and warning trigger `NodeGroupCapacityMissing` after 10 minutes.
See `controller/nodegroup/derived_status/checks.go`.

## Failed scale-up and fallback

A lower-priority group can help only if the pod still needs capacity and fits there.
Patch `005` reports MCM creation failures beyond quota errors. Patch `006` on 1.33–1.35 excludes
upcoming nodes of groups in backoff or without an active scale-up request. Gardener 1.36 already
has these checks. Patch `007` on 1.36 keeps long-unregistered nodes in the timeout calculation
so the request can time out instead of being counted as successful.

## Standby

For a scalable group, `hooks/scheduling/discover_standby_ng.go` calculates the desired number of
placeholder pods from `spec.cloudInstances.standby`. Both `0` and `0%` disable the reserve.
A percentage uses the group maximum (`maxPerZone × zone count`), rounded down. The limit is the
number of Ready placeholders plus the maximum minus existing nodes, excluding NotReady nodes
younger than 15 minutes from that subtraction. A positive setting requests at least one placeholder.

The template `templates/standby-holder/deployment.yaml` sets the replica count of the
`standby-holder-<nodeGroup>` Deployment to this target. The hook writes the number of Ready
placeholders to `NodeGroup.status.standby`. This count can fall short of the target while pods
are pending. The hook removes the status field when the reserve is disabled.

Each placeholder requests `standbyHolder.overprovisioningRate` percent of the group minima for
allocatable CPU and memory. Ready schedulable nodes take precedence, then any nodes reporting both
resources, then a baseline of 1 CPU and 2 GiB. Priority `-1` is above the expendable cutoff `-10`,
so a pending placeholder can trigger scale-up. Invalid settings disable placeholders for that group
and trigger `NodeGroupStandbyInvalid` after 5 minutes.

## Field ownership

CA changes `spec.replicas` on scale-up and scale-down. node-controller reads the live MD via
`APIReader` before applying it. `calculateReplicas` in `controller/capi/machinedeployment.go`
starts at the minimum, preserves the current value within bounds and clamps it outside them.
For `minPerZone >= maxPerZone` it returns the maximum. A cached read can undo a recent CA write.

CA marks a node for removal with the `ToBeDeletedByClusterAutoscaler` taint. On CAPI it marks
the Machine with `cluster.x-k8s.io/delete-machine`. On MCM patch `004` sets
`machinepriority.machine.sapcloud.io` on the Machine and keeps the MD annotation
`node.machine.sapcloud.io/trigger-deletion-by-mcm` for pending deletion accounting.
node-controller leaves those deletion annotations out of its server-side apply.

### Annotations on Nodes and DaemonSets

- node-controller sets `cluster-autoscaler.kubernetes.io/scale-down-disabled: "true"` on
  CloudPermanent, CloudStatic and Static nodes (`controller/nodetemplate`).
- A DaemonSet whose pods must keep running until the node is gone has
  `cluster-autoscaler.kubernetes.io/enable-ds-eviction: "false"` (helper
  `helm_lib_prevent_ds_eviction_annotation`). See
  [`CLUSTER_AUTOSCALER_DS_EVICTION.md`](CLUSTER_AUTOSCALER_DS_EVICTION.md).

Patch `002` skips relocation of Kruise Advanced DaemonSet pods in simulation. Its PDB check blocks
removal when `currentHealthy <= 1`. For mixed clusters patch `009` excludes empty normalized provider
IDs from CAPI lookups. Handling a Static node identity does not give its MD scaling bounds.

## Invariants

Keep the numbering aligned with the test table in
`images/node-controller/src/internal/clusterautoscaler/README.md`.

1. Compute the MD name once. The suffix must also match the MCM MachineClass and Secret names.
2. Keep the namespace identical in discovery, MDs, RBAC, priority patterns and MCM arguments.
3. Keep annotation keys in `clusterautoscaler` and its provider packages.
4. Preserve quantity, label and taint formats.
5. Supply CAPI capacity for every positive maximum, including fixed groups.
6. Keep CA's replica count inside the configured bounds.
7. Apply only fields node-controller manages. Preserve CA's deletion annotations.
8. Match the real node's labels and taints in the template.
9. Publish `nodeCapacity` in the NodeGroup element only for scale-from-zero. It affects
   `configurationChecksum`. Keep `BootDisk` out of the serialized catalog field `rootDisk`.

## Provider checklist

- [ ] Register the engine, region, zones and InstanceClass kind. Check capacity against
      `TestAllInstanceClassKindsCovered`, including external kinds such as DVP.
- [ ] Check the CAPI template permissions or MCM class and Secret names as applicable.
- [ ] Compare the arguments and patterns with `clusterautoscaler/testdata/contract.golden.yaml`.
      Run `TestContractGolden` in node-controller and `TestContractParity` in the hooks.
- [ ] Check scale-from-zero, priorities and eviction on the provider. See
      [the test scenarios](../../e2e/cluster-autoscaler/README.md) and
      [the patch list](../../images/cluster-autoscaler/patches/README.md).
