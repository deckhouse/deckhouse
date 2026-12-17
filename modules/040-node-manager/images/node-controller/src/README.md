# Node Controller

Standalone Kubernetes controller for managing NodeGroup resources in Deckhouse.
Replaces several shell/Go hooks from the `040-node-manager` module with a native controller-runtime based controller.

## What it replaces

| Original hook | Replaced by |
|---|---|
| `hooks/node_group.py` (conversion webhook) | `internal/webhook/nodegroup_conversion_handler.go` |
| `hooks/node_group` (validation webhook) | `internal/webhook/nodegroup_webhook.go` |

The hooks replaced by controllers are listed per controller in [Controllers](#controllers).

## Components

### Validation Webhook

Cross-field and cluster-state validations, including checks ported from the original bash hook `hooks/node_group`:

| # | Validation | Type |
|---|---|---|
| 1 | Cloud cluster name length (prefix + name ≤ 42) | CREATE |
| 2 | nodeType immutability | UPDATE |
| 3 | minPerZone ≤ maxPerZone | CREATE/UPDATE |
| 4 | maxPods warning (IP exhaustion) | CREATE/UPDATE |
| 5 | Unknown zone (from provider config) | CREATE/UPDATE |
| 6 | Docker CRI forbidden | CREATE/UPDATE |
| 7 | CRI config must match type | CREATE/UPDATE |
| 8 | CRI change on master with <3 endpoints (warning) | UPDATE |
| 9 | Taints not in customTolerationKeys | CREATE/UPDATE |
| 10 | RollingUpdate only for CloudEphemeral | CREATE/UPDATE |
| 11 | staticInstances.labelSelector immutability | UPDATE |
| 12 | Duplicate taints (same key+effect) | CREATE/UPDATE |
| 13 | topologyManager.policy other than None requires Auto/Static resourceReservation | CREATE/UPDATE |
| 14 | topologyManager.policy other than None + Static reservation requires a positive CPU quantity | CREATE/UPDATE |
| 15 | CRI change with custom containerd nodes | UPDATE |
| 16 | ContainerdV2 with unsupported nodes | UPDATE |
| 17 | memorySwap requires cgroup v2 | UPDATE |
| 18 | A topologyManager change warns about kubelet restart; a policy other than None also warns about disruption | UPDATE |
| 19 | Deprecated topologyManager.enabled has no effect; a warning with the removal command when it is true, or false next to a policy other than None | CREATE/UPDATE |

Validations handled by CRD and NOT duplicated in webhook:
- Name format (pattern), name length (maxLength)
- nodeType enum values
- CloudEphemeral requires cloudInstances (oneOf)
- Static must not have cloudInstances (oneOf)
- cloudInstances requires classReference (required)
- CRI type enum values

### Conversion Webhook

Custom conversion handler (not using standard `conversion.NewWebhookHandler()`) because it needs cluster state access to determine `CloudPermanent` vs `CloudStatic` when converting `Hybrid` nodeType from spoke versions.

Reads provider config from Secret `kube-system/d8-provider-cluster-configuration` to check if a NodeGroup name is listed in provider's node groups (→ CloudPermanent) or not (→ CloudStatic).

## Controllers

Every controller is registered in `internal/register/controllers/controllers.go`, runs in the same
manager and reads through the same cache. **Watches** is the resource whose events drive its
reconcile loop.

### NodeGroup-driven

| Controller | Watches | What it does | Took over from |
|---|---|---|---|
| `nodegroup-status` | NodeGroup | Writes the whole `NodeGroup.status`: node counts, readiness, effective Kubernetes version, conditions, and the one-time `status.engine` pin (MCM or CAPI). | `update_node_group_status.go` — [docs](docs/controller-nodegroup-status.md) |
| `bashible-context` | NodeGroup | Assembles the Secret `d8-cloud-instance-manager/bashible-apiserver-context` — the single input bashible-apiserver renders node configuration from. | helm define `bashible_input_data` |
| `nodegroup-update-approval` | NodeGroup | Approves node updates one at a time and handles disruption approval. | `update_approval.go` — [docs](docs/controller-update-approval.md) |
| `master-node-group` | NodeGroup `master` (plus one enqueue at startup) | Creates the `master` NodeGroup with the finalizer `node-manager.deckhouse.io/master-node-group` if it is absent, adds the finalizer to an existing one and never changes its spec. A deleted group is re-created with the same spec, labels and annotations. Node type of a new group comes from `clusterType` in the Secret `kube-system/d8-cluster-configuration`. | `create_master_node_group.go` |

### Node-driven

| Controller | Watches | What it does | Took over from |
|---|---|---|---|
| `node-template` | Node | Applies labels, annotations and taints from `NodeGroup.spec.nodeTemplate` to the group's nodes. | `handle_node_templates.go` — [docs](docs/controller-node-template.md) |
| `node-draining` | Node | Drains a node that carries the draining annotation, and once a spot node is drained, deletes its Instance so the cloud VM is released. | `handle_draining.go`, `handle_spot_instance_deletion.go` — [docs](docs/controller-draining.md) |
| `bashible-cleanup` | Node | Removes bootstrap labels and taints after bashible finishes its first run. | `remove_bashible_completed_labels_and_taints.go` — [docs](docs/controller-bashible-cleanup.md) |
| `static-provider-id` | Node | Sets `spec.providerID = static://` on Static nodes that have none. | `set_provider_id_on_static_nodes.go` — [docs](docs/controller-static-provider-id.md) |
| `csi-taint` | Node | Removes the `node.deckhouse.io/csi-not-bootstrapped` taint once the node's CSINode registers a driver. | `remove_csi_taints.go` |

### Machines (CAPI and MCM)

Six independent controllers in `internal/controller/capi` — they share a package, not a loop.
Details: [docs/controller-capi.md](docs/controller-capi.md).

| Controller | Watches | What it does |
|---|---|---|
| `capi-machine-deployment` | NodeGroup | Renders the MachineDeployments of a NodeGroup: CAPI ones per zone, or MCM MachineClass + MachineDeployment when the group runs on MCM. Cleans them up when the NodeGroup is deleted. The `master` NodeGroup is left alone: it never carries the finalizer `node-manager.deckhouse.io/capi-md-cleanup`, and its machines are not cleaned up when it is deleted. |
| `capi-cluster-resources` | Secret `d8-node-manager-cloud-provider` | Creates the cluster-level CAPI `Cluster` and applies its `MachineHealthCheck`. |
| `capi-control-plane` | DeckhouseControlPlane | Marks the externally managed control plane ready so CAPI proceeds. |
| `capi-api-version` | MachineDeployment (CAPI) | Backfills the infrastructure `apiGroup` on objects created under the older v1beta1 contract. |
| `capi-finalizer-cleanup` | Cluster (CAPI) | Removes the `deckhouse.io/capi-controller-manager` finalizer so a deleted Cluster is not stuck. |
| `capi-md-metrics` | MachineDeployment (CAPI) | Exports per-MachineDeployment gauges to the metrics endpoint. |

`machine-drain` (`internal/controller/machinedrain`) watches CAPI Machines. When a Machine held by the
pre-drain hook of node-manager is deleted, it creates a `Drain` NodeOperation for its node and removes the
hook once the Drain ends. A node that is gone or not Ready gets no Drain: the hook is removed at once, and
the NodeGroup gets the event `MachineDeletedWithoutDrain`. In a `Static` or `CloudStatic` group without
`nodeDrainTimeoutSecond` the Drain has no time limit, as the CAPI drain had none there.

### Deckhouse Engine nodes (olcedar)

| Controller | Watches | What it does |
|---|---|---|
| `node-config` | Node | Renders a `NodeConfig` for every node from the NodeGroup and live cluster state: the whole node for a Deckhouse Engine (`systemType: DeckhouseEngine`) NodeGroup, the static pods, the agent's own package, the platform packages and the registry packages NodeExtensionRequests ask for on a bashible one; the on-node agent reconciles the node towards it. Compiles the `NodeStaticPodRequest` objects that select the group into `spec.staticPods`, and owns the `NodeStaticPodRequest` / `NodeExtensionRequest` status counters (matched, applied, failed, pending nodes). |
| `node-bootstrap` | NodeBootstrapConfig | Cluster API bootstrap provider for Deckhouse Engine NodeGroups: renders each Machine's `NodeConfig` userdata into a Secret and advertises it through the `NodeBootstrapConfig` status CAPI waits on. |
| `registry-upstream-verifier` | RegistryUpstream | Checks the `upstream.host` of each RegistryUpstream once per spec generation: it answers `/v2/` as a registry and accepts the object's credentials. Writes the `Verified` condition, which both arbitrators (`node-config` here, registry-controller under the registry agent) require before accepting the object. A failed check is repeated every minute. Goes through the cluster proxy, passed as `REGISTRY_PROBE_*` variables. |
| `node-operation` | NodeOperation | Carries a node-interrupting operation (reboot, eviction, permission to apply a disruptive config) from recorded intent to result: evicts, hands over via `InProgress`, the node reports back. A Drain carries the finalizer `node-manager.deckhouse.io/drain-request`: deleting a running one withdraws its drain request and leaves the cordon. |

The NodeConfig CRD, `modules/040-node-manager/crds/nodeconfig.yaml`, is copied, not edited: its schema has one
source, the nodelet repository, which generates `crds/internal.deckhouse.io_nodeconfigs.yaml` from its public API
package. Copy it at the tag of the nodelet the release ships, `$nodeletVersion` in
`images/platform/registrypackages/nodelet/werf.inc.yaml`:

```bash
modules/040-node-manager/hack/sync-nodeconfig-crd.sh
```

The Go types in `api/internal.deckhouse.io/v1alpha1` keep the same shape for node-controller itself, and
`TestTheGoTypesAndTheShippedCRDAgree` fails when the copied schema and the types drift apart: a change of the
schema starts in nodelet, and these types follow it.

### Instances and users

| Controller | Watches | What it does | Took over from |
|---|---|---|---|
| `instance` | Instance | Keeps the cluster-scoped `Instance` objects in sync with what backs them: a CAPI Machine, an MCM Machine, or a plain Node. See [package docs](internal/controller/instance/README.md). | — |
| `nodeuser-status` | NodeUser | Owns `NodeUser.status`. Nodes write and clear their own `status.errors` entries; this controller drops the entries of nodes that no longer exist. | `clear_nodeuser_errors.go` |

### Migrations

All of them are transitional and will be removed once every supported cluster has passed through them.

| Controller | Watches | What it does |
|---|---|---|
| `capi-crd-migration` | CustomResourceDefinition | Moves the cluster-api CRDs to `v1beta2` storage and keeps the conversion webhook `caBundle` of the CRDs it owns current. |
| `cluster-prefix-migration` | ModuleConfig | Copies `cloud.prefix` from the deprecated ClusterConfiguration into the `global` ModuleConfig as `spec.settings.prefix`. |

## Request Flow

### Validation Flow

```
kubectl apply NodeGroup
        │
        ▼
┌─────────────────┐
│  kube-apiserver  │
│  (CRD OpenAPI)   │──── name pattern, maxLength, nodeType enum,
│                  │     cloudInstances oneOf, classReference required
└────────┬────────┘
         │ (if CRD passes)
         ▼
┌──────────────────────────────────────────────────────┐
│  ValidatingWebhook: node-controller :9443             │
│  POST /validate-deckhouse-io-v1-nodegroup             │
│                                                      │
│  ┌─────────────────────────────────────────────────┐ │
│  │ 1. Decode AdmissionRequest (new + old object)   │ │
│  │ 2. Load cluster state:                          │ │
│  │    ├─ Secret d8-cluster-configuration           │ │
│  │    │  (clusterType, prefix, defaultCRI,         │ │
│  │    │   podSubnetNodeCIDRPrefix)                  │ │
│  │    ├─ Secret d8-provider-cluster-configuration  │ │
│  │    │  (zones from discovery data)               │ │
│  │    ├─ ModuleConfig "global"                     │ │
│  │    │  (customTolerationKeys)                    │ │
│  │    ├─ Endpoints "kubernetes"                    │ │
│  │    │  (apiserver endpoint count)                │ │
│  │    └─ Nodes with specific labels                │ │
│  │       (custom containerd, v2-unsupported)       │ │
│  │ 3. Run 17 validations                           │ │
│  │ 4. Return Allowed/Denied/Warnings               │ │
│  └─────────────────────────────────────────────────┘ │
└──────────────────────────────────────────────────────┘
         │
         ▼
    ┌──────────┐   ┌──────────┐
    │ Allowed  │   │  Denied  │
    │ (+ warn) │   │ (+ msg)  │
    └──────────┘   └──────────┘
```

### Conversion Flow

```
kubectl get nodegroups.v1alpha2.deckhouse.io
        │
        ▼
┌─────────────────┐
│  kube-apiserver  │  storage version: v1
│                  │  requested: v1alpha2
│  "need to convert│  
│   v1 → v1alpha2" │
└────────┬────────┘
         │
         ▼
┌──────────────────────────────────────────────────────┐
│  ConversionWebhook: node-controller :9443             │
│  POST /convert                                        │
│                                                      │
│  ┌─────────────────────────────────────────────────┐ │
│  │ 1. Parse ConversionReview                       │ │
│  │ 2. For each object:                             │ │
│  │    ├─ Determine source version                  │ │
│  │    ├─ Convert to Hub (v1) if needed             │ │
│  │    └─ Convert from Hub to target version        │ │
│  │                                                 │ │
│  │ Spoke → Hub (v1alpha1/v1alpha2 → v1):           │ │
│  │    Cloud  → CloudEphemeral                      │ │
│  │    Static → Static                              │ │
│  │    Hybrid → ? (need cluster state!)             │ │
│  │      ├─ Read Secret d8-provider-cluster-config  │ │
│  │      ├─ name in provider nodeGroups?            │ │
│  │      │   YES → CloudPermanent                   │ │
│  │      │   NO  → CloudStatic                      │ │
│  │      └─ name == "master" → CloudPermanent       │ │
│  │                                                 │ │
│  │ Hub → Spoke (v1 → v1alpha1/v1alpha2):           │ │
│  │    CloudEphemeral → Cloud                       │ │
│  │    CloudPermanent → Hybrid                      │ │
│  │    CloudStatic    → Hybrid                      │ │
│  │    Static         → Static                      │ │
│  │                                                 │ │
│  │ 3. Return converted objects                     │ │
│  └─────────────────────────────────────────────────┘ │
└──────────────────────────────────────────────────────┘
         │
         ▼
┌─────────────────┐
│  kube-apiserver  │
│  returns v1alpha2│
│  to client       │
└─────────────────┘
```

## API Versions

| Version | Role | nodeType values |
|---|---|---|
| `v1` | Hub (storage) | CloudEphemeral, CloudPermanent, CloudStatic, Static |
| `v1alpha2` | Spoke | Cloud, Static, Hybrid (+ NotManaged CRI, ContainerdV2) |
| `v1alpha1` | Spoke | Cloud, Static, Hybrid |

### Conversion Mapping

```
v1alpha1/v1alpha2 → v1:
  Cloud  → CloudEphemeral (if has cloudInstances)
  Static → Static
  Hybrid → CloudPermanent (if name in provider config) or CloudStatic

v1 → v1alpha1/v1alpha2:
  CloudEphemeral → Cloud
  CloudPermanent → Hybrid
  CloudStatic    → Hybrid
  Static         → Static
```

## How Shell-Operator Works

Shell-Operator is a framework for building Kubernetes operators using scripts or Go functions.

```
┌─────────────────────────────────────────────────────────────────────────────┐
│                           SHELL-OPERATOR                                     │
│                                                                             │
│  ╔═══════════════════════════════════════════════════════════════════════╗ │
│  ║  STARTUP                                                               ║ │
│  ║                                                                       ║ │
│  ║  1. Reads all hooks from /hooks/                                      ║ │
│  ║  2. For each hook, parses bindings (which resources to watch)         ║ │
│  ║  3. For each binding:                                                 ║ │
│  ║     • Makes List request to API Server (gets all objects)             ║ │
│  ║     • Applies FilterFunc (extracts only needed fields)                ║ │
│  ║     • Saves result in cache (separate cache per binding)              ║ │
│  ║     • Opens Watch connection (for receiving events)                   ║ │
│  ╚═══════════════════════════════════════════════════════════════════════╝ │
│                                                                             │
│  ╔═══════════════════════════════════════════════════════════════════════╗ │
│  ║  RUNTIME                                                               ║ │
│  ║                                                                       ║ │
│  ║      Watch ◄═══════════════════════════════════════ API Server        ║ │
│  ║        │                                                              ║ │
│  ║        │  Event: "NodeGroup system changed"                           ║ │
│  ║        │  • Streaming connection (not polling)                        ║ │
│  ║        │  • API Server pushes events                                  ║ │
│  ║        ▼                                                              ║ │
│  ║   ┌─────────────────────────────────────────────────────────────┐    ║ │
│  ║   │  FilterFunc(object)                                          │    ║ │
│  ║   │  • Extracts only needed fields                              │    ║ │
│  ║   │  • NodeGroup ~5KB → statusNodeGroup ~100 bytes              │    ║ │
│  ║   └─────────────────────────────────────────────────────────────┘    ║ │
│  ║        │                                                              ║ │
│  ║        ▼                                                              ║ │
│  ║   cachedObjects[binding] = FilterFunc result                          ║ │
│  ║        │                                                              ║ │
│  ║        ▼                                                              ║ │
│  ║   Queue.Add(event)                                                    ║ │
│  ╚═══════════════════════════════════════════════════════════════════════╝ │
│                                                                             │
│  ╔═══════════════════════════════════════════════════════════════════════╗ │
│  ║  HOOK EXECUTION                                                        ║ │
│  ║                                                                       ║ │
│  ║   Build snapshots from cache (NO API requests):                       ║ │
│  ║   snapshots = {                                                       ║ │
│  ║     "ngs":   cachedObjects["ngs"],                                    ║ │
│  ║     "nodes": cachedObjects["nodes"],                                  ║ │
│  ║   }                                                                   ║ │
│  ║        │                                                              ║ │
│  ║        ▼                                                              ║ │
│  ║   hook.Run(input)                                                     ║ │
│  ║   • input.Snapshots contains all data                                 ║ │
│  ║   • Hook reads: input.Snapshots.Get("ngs")                            ║ │
│  ║   • Hook creates patches: input.PatchCollector.Patch(...)             ║ │
│  ║        │                                                              ║ │
│  ║        ▼                                                              ║ │
│  ║   Apply patches → PATCH to API Server (only API request)              ║ │
│  ╚═══════════════════════════════════════════════════════════════════════╝ │
└─────────────────────────────────────────────────────────────────────────────┘
```

---

## How Node-Controller Works

Node-Controller uses controller-runtime library with native Kubernetes patterns.

```
┌─────────────────────────────────────────────────────────────────────────────┐
│                           NODE-CONTROLLER                                    │
│                                                                             │
│  ╔═══════════════════════════════════════════════════════════════════════╗ │
│  ║  STARTUP                                                               ║ │
│  ║                                                                       ║ │
│  ║  1. Controller-manager starts                                         ║ │
│  ║  2. Creates Shared Informer Cache:                                    ║ │
│  ║     • Makes List for each resource type                               ║ │
│  ║     • Saves FULL objects (no FilterFunc)                              ║ │
│  ║     • Opens Watch connections                                         ║ │
│  ║  3. Starts Webhook Server on :9443                                    ║ │
│  ║  4. Registers Reconcilers                                             ║ │
│  ║                                                                       ║ │
│  ║  Key: ONE shared cache for all components                             ║ │
│  ╚═══════════════════════════════════════════════════════════════════════╝ │
│                                                                             │
│  ╔═══════════════════════════════════════════════════════════════════════╗ │
│  ║  SHARED INFORMER CACHE                                                 ║ │
│  ║                                                                       ║ │
│  ║   NodeGroup:         [master, system, worker]                         ║ │
│  ║   Node:              [node-1, node-2, node-3, ...]                    ║ │
│  ║   Machine:           [machine-1, machine-2, ...]                      ║ │
│  ║   MachineDeployment: [md-system, md-worker, ...]                      ║ │
│  ║                                                                       ║ │
│  ║   • Stores FULL objects (all fields available)                        ║ │
│  ║   • Updated automatically via Watch                                   ║ │
│  ║   • All components read from ONE cache                                ║ │
│  ║                         ▲                                             ║ │
│  ║                         │ Watch (streaming)                           ║ │
│  ║                    API Server                                         ║ │
│  ╚═══════════════════════════════════════════════════════════════════════╝ │
│                                                                             │
│            ┌────────────────────┼────────────────────┐                     │
│            ▼                    ▼                    ▼                     │
│  ╔═════════════════╗ ╔═════════════════╗ ╔═════════════════╗              │
│  ║   VALIDATING    ║ ║   CONVERSION    ║ ║   RECONCILER    ║              │
│  ║    WEBHOOK      ║ ║    WEBHOOK      ║ ║                 ║              │
│  ║                 ║ ║                 ║ ║                 ║              │
│  ║ Called BEFORE   ║ ║ Called for      ║ ║ Called when     ║              │
│  ║ saving to etcd  ║ ║ version convert ║ ║ resources change║              │
│  ║                 ║ ║                 ║ ║                 ║              │
│  ║ r.Get() → CACHE ║ ║ r.Get() → CACHE ║ ║ r.Get() → CACHE ║              │
│  ╚═════════════════╝ ╚═════════════════╝ ╚═════════════════╝              │
│                                                                             │
│  ╔═══════════════════════════════════════════════════════════════════════╗ │
│  ║  RECONCILER                                                            ║ │
│  ║                                                                       ║ │
│  ║   Reconcile(ctx, Request{Name: "system"})                             ║ │
│  ║                                                                       ║ │
│  ║   1. r.Get(ctx, name, &ng)       ──► reads from CACHE                 ║ │
│  ║   2. r.List(ctx, &nodes, ...)    ──► reads from CACHE                 ║ │
│  ║   3. r.List(ctx, &machines, ...) ──► reads from CACHE                 ║ │
│  ║   4. Calculate status                                                 ║ │
│  ║   5. r.Status().Patch()          ──► ONLY API request                 ║ │
│  ║                                                                       ║ │
│  ║   Built-in: rate limiting, backoff, leader election, metrics          ║ │
│  ╚═══════════════════════════════════════════════════════════════════════╝ │
└─────────────────────────────────────────────────────────────────────────────┘
```

---

## CAPI machine templates: two engines, on purpose

For cloud-ephemeral NodeGroups the CAPI reconciler must answer one question per zone — *does this
change require recreating the machines?* — and, when it does, produce a new immutable
infrastructure MachineTemplate under a new name (renaming the referenced template is how CAPI
triggers a rollout). Two engines answer it, selected per provider by the contents of the provider's
CAPI secret:

| | v2 (`capi/template.yaml` present) | v1 legacy (no `template.yaml`) |
|---|---|---|
| Provider ships | one file: `rolloutFields` + template | `machine-template.yaml` + `instance-class.checksum` (+ `machine-deployment-spec-patch.yaml`) |
| Template context | `.instanceClass`, `.provider`, `.zone`, `.nodeGroup.name`, `.cluster` | synthetic helm values tree (`.Values.nodeManager.internal.cloudProvider.<type>…`) |
| "Did anything change?" | declared fields, compared **by value** against a snapshot on the object | sha256 over the **bytes** of a rendered checksum template |
| Object name | `<ng>-<zone-hash>-gen<N>` | `<ng>-<sha(clusterUUID+zone+checksum)>` |
| Writes to an existing object | never (create-only) | SSA apply on every reconcile |
| Code | `go_lib/machinetemplate` + `capi/capi_template_v2.go` | `nodegroup/machineclass` + `capi/capi_template.go` |

The contract for provider teams is documented in
`modules/040-node-manager/docs/internal/MACHINE_TEMPLATE_CONTRACT.md`.

### Why the legacy engine is still here

All seven in-tree CAPI providers (dvp, yandex, openstack, huaweicloud, dynamix, vcd, zvirt) ship
v2. The v1 path is nevertheless kept, for two reasons that are not about them:

1. **Out-of-tree provider modules.** Since the *External cloud provider module* ADR a provider is
   an independently released module that publishes its templates into a labelled secret. Deleting
   the v1 path would break every such module the moment node-manager is upgraded, on a schedule
   its authors do not control. It goes when they have migrated, not when we have.
2. **MCM is still on it.** The same renderer (`nodegroup/machineclass`) serves the MCM
   `machine-class.yaml` path and its checksums, which live until MCM itself is removed.

What the legacy path costs is bounded and understood: it is not on the v2 code path (the two
branch once, in `reconcileCloudMDsRendered`), it has no shared state with v2, and its guarantee —
that a v2 provider file behaves exactly like the v1 file it replaced — is enforced by the parity
harness in `go_lib/machinetemplate/providertest/migration`, run from each provider module's
`template_tests/migration_test.go`, which renders archived copies of the v1 files
(`<module>/template_tests/testdata/v1/`) and compares both the rendered object and the
rollout decision, field by field.

### Old generations are kept for a while

The pruner deletes a superseded generation only once no MachineSet references it any more — that is
what keeps a rollout from stalling (kubernetes-sigs/cluster-api#6588) — and then keeps the newest
few anyway (`keptGenerations`). The snapshot annotation on those objects is the only durable record
of what a rollout changed: the NodeGroup event carrying the same diff is dropped by Kubernetes after
about an hour, so without them "why did my machines roll last night" has no answer. They have no
controller and cost a few kilobytes each.

### Direction matters: forward is free, backward rolls once

Moving a live cluster **to** v2 touches nothing: node-controller adopts the checksum-named template
the MachineDeployment already references, writes the snapshot into its metadata and calls it the
current generation (`envtest_machinetemplate_v2_test.go`, "adopts a checksum-named template …").

Rolling a Deckhouse release **back** to a version without v2 does roll the machines once: the v1
engine names templates by the checksum and has no notion of generations, so it creates its own
object and switches the MachineDeployment to it. That is pinned by a spec ("switches back to a
checksum-named template when the provider contract is withdrawn") so it is a known, tested
consequence rather than a surprise during an incident.

**When the last provider migrates**, deleting the v1 CAPI path means: the `contract == nil` branch
in `reconcileCloudMDsRendered`, `applyCAPIMachineTemplate`, `applyMachineDeploymentSpecPatch` and
the checksum machinery in `nodegroup/machineclass` used by CAPI. The parity harness and its
`testdata/v1` snapshots go at the same time — they exist to prove the transition, not the result.

## Key Differences

### Cache Architecture

```
┌─────────────────────────────────────────────────────────────────────────────┐
│  SHELL-OPERATOR                                                             │
│                                                                             │
│  Hook 1: cache [NodeGroup, Node, Machine, MachineDeployment]                │
│  Hook 2: cache [NodeGroup, Secret, ModuleConfig, Endpoints]                 │
│  Hook 3: cache [NodeGroup, Node]                                            │
│                                                                             │
│  → NodeGroup stored in 3 caches = memory duplication                        │
├─────────────────────────────────────────────────────────────────────────────┤
│  NODE-CONTROLLER                                                            │
│                                                                             │
│  ┌─────────────────────────────────────────────────────────────────────┐   │
│  │                    SHARED INFORMER CACHE                             │   │
│  │                                                                     │   │
│  │  NodeGroup ─────┬────► Validating Webhook                           │   │
│  │                 ├────► Conversion Webhook                           │   │
│  │                 └────► Reconciler                                   │   │
│  │                                                                     │   │
│  │  One cache, all components read from it                             │   │
│  └─────────────────────────────────────────────────────────────────────┘   │
└─────────────────────────────────────────────────────────────────────────────┘
```

## Controller Registration

### Shell-Operator Style

```go
var _ = sdk.RegisterFunc(&go_hook.HookConfig{
    Queue: "/modules/node-manager/update_ngs_statuses",
    Kubernetes: []go_hook.KubernetesConfig{
        {
            Name:       "ngs",
            Kind:       "NodeGroup",
            ApiVersion: "deckhouse.io/v1",
            FilterFunc: updStatusFilterNodeGroup,  // filtering
        },
        {
            Name:          "nodes",
            Kind:          "Node",
            LabelSelector: &metav1.LabelSelector{...},
            FilterFunc:    updStatusFilterNode,
        },
    },
}, handleUpdateNGStatus)
```

### Node-Controller Style

```go
// Step 1: Auto-register controller
var _ = Register("NodeGroupStatus", SetupNodeGroupStatusController)

// Step 2: Setup function
func SetupNodeGroupStatusController(mgr ctrl.Manager) error {
    return (&NodeGroupStatusReconciler{
        Client:   mgr.GetClient(),
        Recorder: mgr.GetEventRecorderFor("node-controller"),
    }).SetupWithManager(mgr)
}

// Step 3: Configure watches
func (r *NodeGroupStatusReconciler) SetupWithManager(mgr ctrl.Manager) error {
    return ctrl.NewControllerManagedBy(mgr).
        For(&v1.NodeGroup{}).                           // primary resource
        Watches(                                        // secondary: Node
            &corev1.Node{},
            handler.EnqueueRequestsFromMapFunc(r.nodeToNodeGroup),
            builder.WithPredicates(nodeHasGroupLabel),
        ).
        Watches(                                        // secondary: Machine
            &unstructured.Unstructured{...MCMMachineGVK},
            handler.EnqueueRequestsFromMapFunc(r.machineToNodeGroup),
        ).
        Watches(                                        // secondary: MachineDeployment
            &unstructured.Unstructured{...MCMMachineDeploymentGVK},
            handler.EnqueueRequestsFromMapFunc(r.mdToNodeGroup),
        ).
        Named("nodegroup-status").
        Complete(r)
}
```

### Registration Flow

```
┌─────────────────────────────────────────────────────────────────────────────┐
│  1. Go loads package → var _ = Register(...) executes                       │
│                                                                             │
│  2. Register() adds to global controllers slice:                            │
│     controllers = [{name: "NodeGroupStatus", setup: SetupFunc}]             │
│                                                                             │
│  3. main() calls controller.SetupAll(mgr, disabled)                         │
│                                                                             │
│  4. SetupAll loops through controllers, calls setup(mgr) for each           │
│                                                                             │
│  5. Setup configures:                                                       │
│     • For(&NodeGroup{})           — primary, Reconcile gets its name        │
│     • Watches(&Node{})            — secondary, mapFunc → primary name       │
│     • Watches(&Machine{})         — secondary, mapFunc → primary name       │
│     • Predicate                   — filters events (not objects)            │
│                                                                             │
│  6. mgr.Start() runs informers and reconcile loop                           │
└─────────────────────────────────────────────────────────────────────────────┘
```

## Project Structure

```
node-controller/src/
├── api/deckhouse.io/
│   ├── v1/                                    # Hub version (storage)
│   │   ├── groupversion_info.go
│   │   ├── nodegroup_types.go                 # Type definitions with all fields
│   │   ├── nodegroup_conversion.go            # Hub() marker
│   │   └── zz_generated.deepcopy.go
│   ├── v1alpha1/                              # Spoke version
│   │   ├── doc.go
│   │   ├── groupversion_info.go
│   │   ├── nodegroup_types.go
│   │   ├── nodegroup_conversion.go            # ConvertTo/ConvertFrom
│   │   ├── conversion.go                      # Custom field mappings
│   │   └── zz_generated.deepcopy.go
│   └── v1alpha2/                              # Spoke version (+ NotManaged, ContainerdV2)
│       ├── doc.go
│       ├── groupversion_info.go
│       ├── nodegroup_types.go
│       ├── nodegroup_conversion.go
│       └── zz_generated.deepcopy.go
├── cmd/
│   └── main.go                                # Entry point, manager setup
├── internal/
│   ├── controller/
│   │   ├── register_controller.go             # Registry + SetupAll for auto-registration
│   │   ├── nodegroup_status_controller.go     # Status reconciler (init() auto-registers)
│   │   └── nodegroup_status_controller_test.go
│   └── webhook/
│       ├── nodegroup_webhook.go               # Validation webhook (17 checks)
│       ├── nodegroup_webhook_test.go
│       ├── nodegroup_conversion_handler.go    # Conversion webhook
│       ├── nodegroup_conversion_handler_test.go
│       ├── nodestaticpodrequest_webhook.go    # NodeStaticPodRequest validation: name, reserved names, manifest
│       └── nodestaticpodrequest_webhook_test.go
├── docs/
│   └── hooks-migration.md
├── hack/
│   └── boilerplate.go.txt
├── go.mod
├── go.sum
├── Makefile
├── PROJECT
└── README.md
```

## Building

```bash
# Generate DeepCopy methods
make generate

# Build binary
make build

# Build Docker image
make docker-build IMG=your-registry/node-controller:tag

# Run locally (requires kubeconfig)
make run
```

## Dev Builds with Werf

```bash
# Build specific image
bin/werf build node-manager/node-controller \
  --repo <REGISTRY>/deckhouse \
  --save-build-report=true \
  --build-report-path images_tags_werf.json

# Get image name from report
jq -r '.Images."node-manager/node-controller".DockerImageName' images_tags_werf.json

# Deploy to cluster
kubectl set image deployment/node-controller-manager \
  -n d8-cloud-instance-manager \
  node-controller=<IMAGE_FROM_JSON>
```

## Testing

Two levels **envtest** integration tests run the controller in a real manager against a real
kube-apiserver and assert object state, **unit** tests cover pure logic. Each controller has a
`Test<Name>ControllerEnvtest` suite (skipped automatically if the envtest binaries are absent).

### Running

```bash
make test          # unit + every envtest suite, whole module, with coverage
                   # (downloads the envtest k8s binaries via setup-envtest the first time)
make test-envtest  # just the envtest suites, each run live; ENVTEST_DEBUG / ENVTEST_LOGS below

# a single suite (fast iteration); --bin-dir $(pwd)/bin makes setup-envtest return an ABSOLUTE path:
make envtest   # once, to download the binaries into ./bin
KUBEBUILDER_ASSETS="$(bin/setup-envtest use 1.34.1 --bin-dir $(pwd)/bin -p path)" \
  go test ./internal/controller/draining -run DrainingControllerEnvtest -v -ginkgo.v
```

> envtest is a **real** kube-apiserver + etcd, but with **no kubelet, controller-manager, GC or
> scheduler**. `KUBEBUILDER_ASSETS` must be an **absolute** path to the binaries (a relative one
> fails with `fork/exec bin/k8s/.../etcd: no such file or directory` because `go test`'s working
> dir is the package dir). `make test` / `make test-envtest` set it for you.

### Inspecting a running envtest test with real kubectl

The envtest apiserver only lives for the duration of the suite, so to poke it by hand you pause a
spec. `testenv.PauseForKubectl` writes an admin kubeconfig to `/tmp/envtest.kubeconfig` and blocks:

1. Add the pause where you want to look — or focus the ready-made debug spec in
   `internal/controller/instance/e2e_debug_test.go` (change `XIt` to `FIt`):

   ```go
   testenv.PauseForKubectl(GinkgoWriter, testEnv, cfg, 5*time.Minute)
   ```

2. Run the suite (`make test-envtest`, or the single-suite command above).

3. While it is paused, in **another terminal**:

   ```bash
   KUBECONFIG=/tmp/envtest.kubeconfig kubectl get instances,nodes,machines.cluster.x-k8s.io -A
   ```

   It's a real apiserver — `apply`/`patch`/`delete` work too. For a non-blocking grab of the
   kubeconfig (e.g. in `BeforeSuite`) use `testenv.WriteKubeconfig(testEnv, cfg, path)`.

### Debug output

| Flag | Effect |
| --- | --- |
| `ENVTEST_LOGS=1` | print the controller's own logs during the suite |
| `ENVTEST_DEBUG=1` | after each spec, dump cluster state as **real `kubectl get … -o wide`** output (Nodes + the NodeGroup/Instance/Machine CRs that the suite installed) via `testenv.KubectlDumpNodeObjects` — works in every suite |
| `-ginkgo.v` | per-spec names + `By(...)` steps (already enabled by `make test-envtest`) |

```bash
ENVTEST_LOGS=1 ENVTEST_DEBUG=1 make test-envtest
```

## Deployment

The controller is deployed as part of the `040-node-manager` module:
- Deployment: `d8-cloud-instance-manager/node-controller-manager`
- Webhook certificates: generated by `hooks/generate_node_controller_webhook_certs.go`
- CRD patching: `hooks/nodegroup_crd_conversion_webhook.go` patches the CRD to point conversion webhook to node-controller

## License

Apache License 2.0
