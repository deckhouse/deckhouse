# nodegroup-status

**Name:** `nodegroup-status`
**Primary resource:** `NodeGroup`
**Replaces hook:** `update_node_group_status.go`

## Purpose

Computes and updates the `status` subresource of each NodeGroup.
Aggregates information from Nodes, Machines, MachineDeployments, and Secrets
to produce node counts, conditions, cloud status, and machine failures.

## Watched Resources

| Resource | Trigger | MapFunc |
|----------|---------|---------|
| `NodeGroup` | Generation or annotation change (primary) | — |
| `Node` | Label/status change | `node.deckhouse.io/group` → NodeGroup name |
| `Machine` (MCM) | Any change | OwnerRef → MachineDeployment → NodeGroup name |
| `MachineDeployment` (MCM) | Any change | Label → NodeGroup name |
| `Machine` (CAPI) | Any change | Same mapping |
| `MachineDeployment` (CAPI) | Any change | Same mapping |
| `Secret` (configuration-checksums) | Change | Enqueue all NodeGroups |
| `Secret` (provider registration) | Change | Enqueue only the NodeGroups of that provider |
| `InstanceClass` (every registered kind) | Any change | Enqueue the NodeGroups referencing it |
| `NodeConfig` | Group label, applied or held generation, approval wait | `node.deckhouse.io/group` → NodeGroup name |

The NodeGroup filter drops the controller's own status writes — without it every patch woke the
controller again. The registration Secrets are the ones labelled
`cloud-provider.deckhouse.io/registration` in `kube-system`; the InstanceClass watch is started
lazily, because the kind and version come from those Secrets and may appear after this pod did.

## Reconciliation Logic

```
NodeGroup changed (or secondary resource triggers re-enqueue)
  │
  ├─ NodeGroup not found? → done
  │
  ├─ Publish status.machineDeployments (CloudEphemeral with engine MCM or CAPI): list the
  │   engine's MachineDeployments, separate patch only on change; a list or patch error leaves
  │   the field as it was, does not stop the steps below and is returned at the end of the pass
  │
  ├─ cloudprovider.Load — one read of the registrations per reconcile, shared by every step
  │   below; a read failure aborts the reconcile instead of passing "no cloud" down
  │
  ├─ Compute node status (nodestatus.Service):
  │   ├─ List nodes with label node.deckhouse.io/group=<ng.Name>
  │   ├─ Count: total, ready, upToDate
  │   └─ Build per-node data for condition calculation
  │
  ├─ Compute cloud status (cloudstatus.Service) — for CloudEphemeral:
  │   ├─ Get MachineDeployments for this NodeGroup
  │   ├─ Get Machines and their status
  │   ├─ Calculate: desired, min, max, instances, failures
  │   ├─ Detect frozen MachineDeployments
  │   └─ Zone count: the NodeGroup's own zones, else the ones its provider published
  │
  ├─ Compute derived status (derived_status.ComputeWithCloudChecks):
  │   ├─ Engine, effective Kubernetes version, CRI, instance class
  │   └─ Validation error (e.g. Invalid classReference.kind)
  │
  ├─ Calculate conditions (conditionscalc):
  │   ├─ Ready, Updating, WaitingForDisruptiveApproval, Error, Scaling
  │   └─ Based on: node states, machine states, errors
  │
  ├─ Build condition summary string
  │
  ├─ Compare new status with existing status
  │   └─ If different → Status().Patch() to API server
  │
  ├─ Engine written by this pass? → publish status.machineDeployments again, so the list comes
  │   with the engine
  │
  ├─ Patch processed status annotation
  │
  └─ status.machineDeployments not published? → return its error, so the reconcile is retried
```

## Status Fields Updated

| Field | Source |
|-------|--------|
| `status.nodes` | Count of nodes in NodeGroup |
| `status.ready` | Count of ready nodes |
| `status.upToDate` | Generic OS group: count of nodes matching the configuration checksum. Deckhouse Engine group: count of nodes whose NodeConfig applied its current generation (`appliedGeneration == generation` and `ConfigurationApplied=True` at it) |
| `status.desired` | From MachineDeployment replicas (CloudEphemeral only) |
| `status.min` / `status.max` | From MachineDeployment (CloudEphemeral only) |
| `status.instances` | Running machine instances (CloudEphemeral only) |
| `status.kubernetesVersion` | Effective version, clamped to the kube-apiserver version |
| `status.error` | Validation error plus the latest machine failure |
| `status.conditions` | Calculated conditions array |
| `status.conditionSummary` | Human-readable summary |
| `status.lastMachineFailures` | Recent machine creation failures |
| `status.deckhouse.observed` / `processed` / `synced` | Second patch through `processed_status` |
| `status.engine` | Engine from `derived_status`, written once and never changed |
| `status.machineDeployments` | Names of the engine's MachineDeployments, sorted, `deleting` from `deletionTimestamp`; `[]` when there are none (CloudEphemeral with engine MCM or CAPI only). Own patch, before the rest of the status |

## Sub-packages

| Package | Purpose |
|---------|---------|
| `derived_status/` | Engine, version, CRI, zones, instance class, validation — shared with `capi` and `bashiblecontext` |
| `cloud_status/` | MachineDeployment/Machine aggregation, zones, failures |
| `node_status/` | Node counting and readiness computation |
| `conditions/` | Condition summary + event creation |
| `conditionscalc/` | Condition calculation logic (Ready, Updating, etc.) |
| `processed_status/` | Processed status annotation patching + checksum |
| `nodegroupfilter/` | Spec filtering for processed status |
| `common/` | Shared constants, types, GVKs, predicates, mappers |

## Files

- `controller.go` — main reconciler, watches setup, orchestration
- `derived_status/` — derived values and validation shared with the `capi` controllers
- `cloud_status/` — 6 files for cloud provider status
- `node_status/` — node counting
- `conditions/` — condition service
- `conditionscalc/` — condition calculation engine
- `processed_status/` — annotation management
- `common/` — shared types and helpers
