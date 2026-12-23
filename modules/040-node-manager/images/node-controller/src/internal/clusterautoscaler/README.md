# clusterautoscaler

The rules of the cluster-autoscaler contract that node-controller implements: what cluster-autoscaler
reads from the objects node-controller writes, and how it is spelled. node-controller decides *when*
to write a MachineDeployment, a taint or an annotation; this folder decides *what* cluster-autoscaler
finds there. The folder belongs to the cluster-autoscaler team (`.gitlab/CODEOWNERS`);
`capacity/` to both teams, because its `InstanceType` is part of the NodeGroup
element hashed into every node's configuration checksum.

The contract itself is `docs/internal/CLUSTER_AUTOSCALER_CONTRACT.md` (fox MR !494; until it is
merged, this README and the tests below are the reference). A merge request that changes
`contract.go`, `capi.Annotations` or `mcm.Annotations` changes that document too.

## Layout

| Path | What |
| --- | --- |
| `contract.go` | Named constants of the contract: namespace, taint and annotation keys of the Node, the expendable-pods cutoff and the standby priority. |
| `capi/` | `Annotations`, `TemplateLabels`, `TemplateTaints`: the CAPI MachineDeployment annotations. Formatting only — the label and taint set comes from `derived_status.NodeLabelsAndTaints`, the capacity from `capacity/`. |
| `mcm/` | `Annotations`: the template-node annotations of an MCM MachineDeployment. |
| `capacity/` | The size of a template node, from an InstanceClass and the instance types catalog. |
| `contract_test.go` | The literal guard, the dependency direction, the contract golden against the templates, this README's table. |
| `testdata/contract.golden.yaml` | The contract values node-controller and the node-manager hooks share; the hooks hold their own copy against it. |

Not here, on purpose:

- the MachineDeployment name (`nodegroup/common.MachineDeploymentName`): after the hooks read the names
  from NodeGroup `status.machineDeployments`, nobody outside node-controller computes it;
- the kubelet reserves behind the ephemeral-disk annotation (`templateEphemeralStorage` in
  `controller/capi`): node-controller's knowledge of the kubelet, handed in as
  `NodeGroupInput.TemplateEphemeralStorage`;
- whether a group gets an annotation at all (`shouldDisableScaleDown`, the `NodeCapacity != nil` gate of
  the MCM annotations): node-controller's decision;
- the `--nodes` format, the priority expander patterns and the auto-discovery flag: only the hooks and
  the templates build them; `testdata/contract.golden.yaml` ties them to this side.

## Invariants and their tests

The invariants are the ones of the contract document. `TestReadmeInvariantTable` fails when a row
names a test that does not exist; paths are relative to the node-controller module.

| # | Invariant | Test | File |
| --- | --- | --- | --- |
| 1 | One MachineDeployment name, computed once | `TestMachineDeploymentName` | `internal/controller/nodegroup/common/machinedeployments_test.go` |
| 1 | The provider MachineClass templates name the class and its Secret the same way | `TestMachineClassNameIsMachineDeploymentSuffix` | `internal/controller/nodegroup/machineclass/machineclass_name_test.go` |
| 2 | Namespace `d8-cloud-instance-manager` | `TestInvariant2_Namespace` | `internal/clusterautoscaler/contract_test.go` |
| 2 | The namespace the cluster-autoscaler Deployment watches | `TestContractGolden` | `internal/clusterautoscaler/contract_test.go` |
| 3 | Annotation keys | `TestInvariant3_AnnotationKeys` | `internal/clusterautoscaler/capi/annotations_test.go` |
| 3 | Annotation keys, MCM | `TestInvariant3_AnnotationKeys` | `internal/clusterautoscaler/mcm/annotations_test.go` |
| 3 | The whole MachineDeployment object, byte for byte | `TestBuildCAPIMachineDeployment_Golden` | `internal/controller/capi/md_golden_test.go` |
| 3 | The whole MachineDeployment object, byte for byte, MCM | `TestBuildMCMMachineDeployment_Golden` | `internal/controller/capi/md_golden_test.go` |
| 3 | What reaches the API server is what `capi.Annotations` returns | `It("applies to the MachineDeployment exactly what clusterautoscaler/capi.Annotations returns")` | `internal/controller/capi/envtest_md_test.go` |
| 3 | What reaches the API server is what `mcm.Annotations` returns, MCM | `It("applies to the MachineDeployment exactly what clusterautoscaler/mcm.Annotations returns")` | `internal/controller/capi/envtest_mcm_annotations_test.go` |
| 4 | Value formats: quantities, `k=v`, `k=v:Effect` | `TestInvariant4_ValueFormats` | `internal/clusterautoscaler/capi/annotations_test.go` |
| 4 | Value formats, MCM | `TestInvariant4_ValueFormats` | `internal/clusterautoscaler/mcm/annotations_test.go` |
| 5 | CAPI capacity for every group that can hold a node | `TestInvariant5_CapacityForFixedGroups` | `internal/clusterautoscaler/capi/annotations_test.go` |
| 5 | A capacity that does not resolve is reported, not dropped silently | `TestRunCloudChecks_CapacityMissingWarnsWhenMinAboveZero` | `internal/controller/nodegroup/derived_status/checks_test.go` |
| 5 | The NodeGroup condition for both cases | `It("reports a capacity that does not resolve: an error from zero, a warning above it")` | `internal/controller/nodegroup/e2e_status_test.go` |
| 5 | `d8_node_group_capacity_missing` (alert `NodeGroupCapacityMissing`) follows the verdict of the latest pass | `TestTrackCapacityMissing` | `internal/controller/nodegroup/derived_status/metrics_test.go` |
| 5 | Every provider's InstanceClass resolves to a capacity | `TestAllInstanceClassKindsCovered` | `internal/clusterautoscaler/capacity/kinds_test.go` |
| 6 | `spec.replicas` belongs to cluster-autoscaler: kept within the bounds, never reset | `TestDesiredReplicas` | `internal/controller/capi/machinedeployment_test.go` |
| 7 | Server-side apply of node-controller's own fields only | `TestBuildCAPIMachineDeployment_Golden` | `internal/controller/capi/md_golden_test.go` |
| 8 | The template node carries the labels and taints of the real node | `TestInvariant8_TemplateNodeMatchesNode` | `internal/controller/capi/md_golden_test.go` |
| 9 | `nodeCapacity` reaches the NodeGroup element for scale from zero only | `TestBuildSnapshot_TemplateCapacityIsResolvedAboveZeroMinButNotPublished` | `internal/controller/nodegroup/derived_status/snapshot_test.go` |
| — | The keys are spelled in this folder only | `TestNoAutoscalerLiteralsOutsidePackage` | `internal/clusterautoscaler/contract_test.go` |
| — | The guard catches an upstream constant and a concatenation, not a comment or a test | `TestNoAutoscalerLiteralsOutsidePackage_Fixture` | `internal/clusterautoscaler/contract_test.go` |
| — | The copied Cluster API types are left out by import path, with their two constants and nothing else | `TestNoAutoscalerLiteralsOutsidePackage_CopiedUpstream` | `internal/clusterautoscaler/contract_test.go` |
| — | This folder does not import the controllers | `TestClusterAutoscalerDoesNotImportControllers` | `internal/clusterautoscaler/contract_test.go` |

The literal guard type-checks the whole module and flags every expression whose constant string value
holds a cluster-autoscaler key pattern, unless it names a constant of this folder: a literal, a
constant concatenation, a format string, an upstream constant (`sigs.k8s.io/cluster-api` exports the
CAPI keys too). Tests and `testdata/` are left out — a test asserts on the literal on purpose. So is
`api/cluster.x-k8s.io/`, the Cluster API types copied from upstream: `tools/validation/copyright.go`
does not accept their header yet, so any edit of them fails the copyright check, and
`v1beta2/common_types.go` keeps the two autoscaler constants upstream declares until it does. Their uses
anywhere else are still reported. A value built at run time is not constant and passes; the guard
catches inattention, not intent.

## A new cloud provider

1. `templates/registration.yaml` publishes `instanceClassKind`. The test reads all embedded registrations.
   Register an external provider explicitly in `TestAllInstanceClassKindsCovered`, as for DVP.
2. `capacity/capacity.go` gets a `case` for that kind, or the InstanceClass publishes `spec.capacity`;
   `TestAllInstanceClassKindsCovered` fails until the case and its table row exist.
3. On MCM, `cloud-instance-manager/machine-class.yaml` names the class and its `secretRef`
   `{{ .nodeGroup.name }}-{{ printf "%v%v" clusterUUID .zoneName | sha256sum | trunc 8 }}`;
   `TestMachineClassNameIsMachineDeploymentSuffix` must list the template.
4. Nothing else here: the annotations do not depend on the provider.

## MCM: split out and still woven in

Dropping the MCM support of cluster-autoscaler should be a matter of deleting files with `mcm` in
their name plus the places in the right column.

| Split out | Still woven in |
| --- | --- |
| `mcm/` | `controller/capi/mcm_machinedeployment.go`: the `NodeCapacity != nil` gate of the annotations |
| | `controller/nodegroup/derived_status`: `NodeCapacity` published for scale from zero only |
| | `templates/cluster-autoscaler`: the `cluster-autoscaler-mcm` Deployment and its `--nodes` |

## When this becomes a module of its own

Not before a second consumer — the hooks, another image, shared NodeGroup types. Then the folder moves
to `modules/040-node-manager/pkg/clusterautoscaler` with its own `go.mod`, the way
`go_lib/machinetemplate` is set up. Until then it stays a plain package of the
node-controller module: no `go.mod`, no CI job, no build change of its own.
