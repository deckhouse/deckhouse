# Cluster Autoscaler E2E Tests

End-to-end tests for **Cluster Autoscaler** behavior in the `node-manager` module, using [Kyverno Chainsaw](https://kyverno.github.io/chainsaw/).

## Overview

These tests validate scale-from-zero, Priority Expander selection and fallback, safe-to-evict scale-down, node label selector matching, ephemeral-storage requests and zone balancing on DVP (Cluster API) and Yandex Cloud (MCM and Cluster API) clusters.

The root `Taskfile.yaml` includes each scenario as a separate Task include. Shared workload manifests live in `tests/common/manifests/deployment.yaml`: three `pause` replicas with `nodeSelector: app=e2e-autoscaler-test`, strict pod anti-affinity per node, and tolerations for `dedicated=worker-100` and `dedicated=worker-50` taints so pods land only on the intended test NodeGroups.

Each scenario lives in `tests/<name>/` and is executed via Task wrappers that call `chainsaw test` with JUnit reports in `./reports/`.

## Chainsaw

[Chainsaw](https://kyverno.github.io/chainsaw/) is a declarative e2e testing tool for Kubernetes. Tests are defined in YAML as a sequence of steps with `try`/`catch`/`finally` blocks. Chainsaw creates a temporary namespace per test, applies resources, runs assertions and scripts, and cleans up automatically.

**Key concepts:**

- `try` — main operations; the step fails if any operation fails
- `catch` — runs only on failure (diagnostics collection)
- `cleanup` — runs after the step completes (resource deletion)
- `$NAMESPACE` — auto-generated test namespace; the `e2e-nginx` Deployment is applied there

Shared Chainsaw settings are in `chainsaw-config.yaml` at the suite root (`failFast: true`, `parallel: 1`, test discovery via `chainsaw-test.yaml`).

## Prerequisites

### Tools

| Tool                                            | Purpose                                                  |
| ----------------------------------------------- | -------------------------------------------------------- |
| `kubectl`                                       | Cluster access; context must be set before running tests |
| [Chainsaw](https://kyverno.github.io/chainsaw/) | `chainsaw test`, `chainsaw lint`                         |
| [Task](https://taskfile.dev/)                   | Wrapper commands in `Taskfile.yml`                       |
| `jq`                                            | Clone `*InstanceClass` resources in test scripts         |

**Install Chainsaw**

Homebrew (macOS/Linux):

```bash
brew tap kyverno/chainsaw https://github.com/kyverno/chainsaw
brew install kyverno/chainsaw/chainsaw
```

Go install:

```bash
go install github.com/kyverno/chainsaw@latest
```

Or download a binary from [Chainsaw releases](https://github.com/kyverno/chainsaw/releases).

**Verify:**

```bash
chainsaw version
task --version
kubectl cluster-info
```

### Cluster requirements

**General (all scenarios):**

1. Deckhouse with the `node-manager` module and cloud nodes (`CloudEphemeral` NodeGroups).
2. Cluster Autoscaler deployed and Ready:
   - Deployment `cluster-autoscaler` in namespace `d8-cloud-instance-manager`
   - CA is enabled when at least one `NodeGroup` has `nodeType: CloudEphemeral` and `minPerZone < maxPerZone` (see the `cluster_autoscaler` hook in `hooks/scheduling/`)
3. Priority Expander configured: `--expander=priority,least-waste` in CA args (module default).
4. NodeGroup priorities published to ConfigMap `cluster-autoscaler-priority-expander` via the `cluster_autoscaler` hook from `spec.cloudInstances.priority`: one exact pattern per MachineDeployment in `status.machineDeployments` of the group.
5. RBAC to create/delete `NodeGroup`, `DVPInstanceClass` / `YandexInstanceClass`, and `Deployment`; restart CA; read logs and events.

**DVP scenarios (`*-dvp`):**

- DVP provider (or another provider with `cloud-provider=clusterapi` in CA args)
- Existing `DVPInstanceClass` named `worker` (template for cloning). The test NodeGroups inherit `systemType` from the groups using this class so the disk image and bootstrap mechanism agree. Without a source group, the default bootstrap applies.
- CA container args contain `clusterapi`

**Yandex scenarios (`*-yandex`):**

- Yandex Cloud
- Existing `YandexInstanceClass` named `worker`
- `ca-zone-balancing-yandex` is the exception to the MCM note below: its NodeGroup runs on CAPI (Deckhouse 1.77+) and spans every zone, so it needs at least two zones and uses the CA Deployment with `--cloud-provider=clusterapi`.
- The test NodeGroups carry `node.deckhouse.io/use-mcm: "true"`, so they run on MCM even when Yandex NodeGroups default to CAPI. Their CA is the Deployment with `--cloud-provider=mcm`: `cluster-autoscaler` when the cluster has only MCM NodeGroups, `cluster-autoscaler-mcm` next to the CAPI one otherwise. The tests look it up after creating the NodeGroups.

**Static MachineDeployments:**

CAPI changes must also cover an unrelated Static MachineDeployment at zero
replicas in the discovery scope. Cloud DVP/Yandex scale-from-zero tests do not
exercise StaticMachineTemplate RBAC. Check the effective CA ServiceAccount rights
and that later CA loops still complete; Pod readiness is insufficient. See
[Static MachineDeployments in CA changes](static-machinedeployments.md) for the
failure mechanism, review rules and regression-test scope.

**Resources and cost:**

- Tests create NodeGroups `e2e-worker-100`, `e2e-worker-50`, and/or other `e2e-*` groups, clone instance classes, and deploy `e2e-nginx` (3 replicas with anti-affinity → up to 3 new VMs).
- Tests restart `cluster-autoscaler` (Yandex scenarios: the Deployment with `--cloud-provider=mcm`).
- Scale-from-zero scenarios typically take tens of minutes; fallback scenarios up to 30–60 minutes (Yandex longer).
- Cleanup removes test resources; nodes labeled `app=e2e-autoscaler-test` are polled for up to ~10 minutes (timeout logs a warning, does not fail the test).
- Waits that last minutes (`e2e-nginx` readiness) poll with `kubectl` in a script instead of a chainsaw `assert`: an `assert` stops at the first failed API request and reports only the last mismatch, so a single transient API error used to end a 15-minute wait within seconds.
- With the `multitenancy-manager` module the test namespace becomes a Project that cannot be deleted directly. The last step cleanup deletes that Project (and with it the namespace), so chainsaw's own namespace cleanup passes; without the module there is no Project and nothing to do.

**Deckhouse and Kubernetes versions:**

The tests rely only on version-independent signals, so the same scenarios run on older and newer releases:

- The mcm cluster-autoscaler is found by its `--cloud-provider=mcm` argument, not by name: before Deckhouse 1.77 Yandex runs only MCM and that is `cluster-autoscaler`; from 1.77 a cluster with CAPI NodeGroups runs `cluster-autoscaler-mcm` next to it.
- `node.deckhouse.io/use-mcm` is ignored by releases without the CAPI migration, and `NodeGroup.status.engine` (1.77+) is only printed for diagnostics, never asserted.
- Zones come from node labels, not from a hard-coded list.
- The exception is `assert-cloud-machine-health-check` in the DVP scenarios: it asserts the fixed MachineHealthCheck spec, so it fails on a release that predates the fix. That is what it is for.

## Directory Structure

```text
cluster-autoscaler/
├── Taskfile.yaml              # includes all scenarios
├── chainsaw-config.yaml       # shared timeouts and execution settings
└── tests/
    ├── common/manifests/      # shared e2e-nginx Deployment
    ├── common/step-templates/ # shared steps: the MachineHealthCheck checks of the DVP scenarios
    ├── ca-scale-from-zero-*/
    ├── ca-priority-fallback-*/
    ├── ca-safe-to-evict-*/
    ├── ca-scale-from-zero-node-label-dvp/
    ├── ca-scale-from-zero-ephemeral-storage-dvp/
    └── ca-zone-balancing-yandex/
```

Per-scenario details (steps, manifests, expected outcomes): `tests/<name>/<name>.md`.

## Available Tests

| Task command                                 | Provider   | Description                                                            | Expected node group                                       |
| -------------------------------------------- | ---------- | ---------------------------------------------------------------------- | --------------------------------------------------------- |
| `task ca-scale-from-zero-dvp:run`            | clusterapi | Priority Expander selects high-priority group on scale-from-zero       | All pods on `e2e-worker-100`; no nodes in `e2e-worker-50` |
| `task ca-scale-from-zero-yandex:run`         | mcm        | Same as DVP for Yandex Cloud                                           | All pods on `e2e-worker-100`; no nodes in `e2e-worker-50` |
| `task ca-priority-fallback-dvp:run`          | clusterapi | Fallback to lower-priority group when top-priority group is broken     | All pods on `e2e-worker-50`                               |
| `task ca-priority-fallback-yandex:run`       | mcm        | Same fallback with invalid Yandex image                                | All pods on `e2e-worker-50`                               |
| `task ca-safe-to-evict-dvp:run`              | clusterapi | Scale-down with `safe-to-evict: "true"` annotation on a standalone pod | Node removed after Deployment deleted                     |
| `task ca-safe-to-evict-yandex:run`           | mcm        | Same safe-to-evict scale-down for Yandex                               | Node removed after Deployment deleted                     |
| `task ca-scale-from-zero-node-label-dvp:run` | clusterapi | Scale-from-zero with `nodeSelector` on `node.deckhouse.io/group`       | CA matches system labels in capacity annotation           |
| `task ca-scale-from-zero-ephemeral-storage-dvp:run` | clusterapi | Scale-from-zero for a pod requesting `ephemeral-storage`, alongside an unmanaged zero-replica Static MD | MachineDeployment has `ephemeral-disk`; pod on `e2e-worker-ephemeral` |
| `task ca-zone-balancing-yandex:run`          | clusterapi | Scale-from-zero of a multi-zone CAPI NodeGroup is split across zones   | Nodes of `e2e-worker-zones` in more than one zone         |

**DVP vs Yandex differences (scale-from-zero / fallback):**

- DVP priority tests wait for the active MachineDeployment IDs of both groups to appear under the correct priorities in the expander ConfigMap before restarting CA and applying the workload. CAPI discovery can precede this ConfigMap update.
- Yandex: create instance class and NodeGroups → wait for the CA Deployment with `--cloud-provider=mcm` to list them → restart it; read logs with `--all-containers --since=10m` (fallback: `--since=90m`, up to 60 min wait)
- Priority fallback (both providers): both NodeGroups are created in one zone, the zone of a `worker` node (`topology.kubernetes.io/zone`; no pinning if nodes do not carry the label). CA sees one node group per zone, and with several zones the broken group's zones time out one after another and are never all backed off at once, so the fallback could outlast the test.

## MachineHealthCheck checks (DVP scenarios)

`ca-scale-from-zero-dvp`, `ca-scale-from-zero-node-label-dvp` and `ca-safe-to-evict-dvp` scale CAPI machines up from zero, so they also check the cloud MachineHealthCheck that node-controller manages in `d8-cloud-instance-manager` (every one whose `spec.clusterName` is not `static`). Both steps are step templates in `tests/common/step-templates/`:

- `assert-cloud-machine-health-check` runs before anything is created. It polls for up to 6 minutes (node-controller applies the object on start and every 5 minutes) until the MachineHealthCheck has Ready=False 600s, Ready=Unknown 300s, `nodeStartupTimeoutSeconds: 1200` and `remediation.triggerIf.unhealthyLessThanOrEqualTo: "50%"`, and prints its spec and field managers otherwise. A node registers before CNI and bashible finish, so with Ready=False at 300s MachineHealthCheck deleted machines still pulling images and the scale-up never finished. A cluster upgraded from an older release keeps the object it had, so the step catches a cluster where the update did not reach it.
- `assert-no-machine-health-check-remediation` runs once the workload is Ready. It fails on a `MachineMarkedUnhealthy` event in `d8-cloud-instance-manager` for a machine of the test NodeGroups (CAPI names a machine after its MachineDeployment, `[<prefix>-]<NodeGroup>-<zone hash>`) newer than the test namespace, and prints the events and the MachineHealthCheck status. Before the fix such a remediation surfaced only as the 16-minute timeout of `assert-pods-running`.

Manual checks:

```bash
kubectl get machinehealthchecks.v1beta2.cluster.x-k8s.io -n d8-cloud-instance-manager -o yaml
kubectl get events -n d8-cloud-instance-manager --field-selector reason=MachineMarkedUnhealthy
```

## Running Tests

### Run all five DVP scenarios serially

Export the DVP kubeconfig for both Chainsaw and kubectl. Run the following command from the suite root.

```bash
mkdir -p reports
chainsaw test --config chainsaw-config.yaml --parallel 1 --fail-fast=false \
  --report-format JUNIT-STEP --report-path reports/ tests/*-dvp
```

Engine nodes can reboot during bootstrap. Placement checks exclude Succeeded pods left by shutdown. The safe-to-evict test waits for the same workload pod to stay Ready for two minutes on Engine before creating the standalone pod.

### Validate without a cluster

From a scenario directory:

```bash
cd modules/040-node-manager/e2e/cluster-autoscaler/tests/ca-scale-from-zero-dvp
task dry-run
```

From the suite root (all scenarios):

```bash
cd modules/040-node-manager/e2e/cluster-autoscaler
task dry-run
```

### Run a single scenario

From a scenario directory:

```bash
cd modules/040-node-manager/e2e/cluster-autoscaler/tests/ca-scale-from-zero-yandex

task run          # full output + JUnit in ./reports/
task run:quiet    # errors and summary only
task run:debug    # pause on failure + fail-fast
```

From the suite root via includes:

```bash
cd modules/040-node-manager/e2e/cluster-autoscaler

task ca-scale-from-zero-dvp:run
task ca-scale-from-zero-yandex:run
task ca-priority-fallback-dvp:run
task ca-priority-fallback-yandex:run
task ca-safe-to-evict-dvp:run
task ca-safe-to-evict-yandex:run
task ca-scale-from-zero-node-label-dvp:run
task ca-scale-from-zero-ephemeral-storage-dvp:run
task ca-zone-balancing-yandex:run
```

### Run all scenarios

```bash
cd modules/040-node-manager/e2e/cluster-autoscaler
task run
```

Run only scenarios matching your cloud provider (DVP or Yandex).

### Direct Chainsaw invocation

```bash
cd modules/040-node-manager/e2e/cluster-autoscaler/tests/ca-scale-from-zero-dvp

mkdir -p reports
chainsaw test --test-dir . \
  --config ../../chainsaw-config.yaml \
  --parallel 1 \
  --report-format JUNIT-STEP \
  --report-path ./reports/
```

### kubectl context

Chainsaw uses the current `kubectl` context. Before running:

```bash
kubectl config current-context
kubectl get deployment cluster-autoscaler -n d8-cloud-instance-manager
kubectl get dvpinstanceclass worker      # DVP scenarios
# or
kubectl get yandexinstanceclass worker   # Yandex scenarios
```

## Timeouts

From `chainsaw-config.yaml`:

| Timeout | Value |
| ------- | ----- |
| apply   | 60s   |
| assert  | 15m   |
| error   | 15m   |
| delete  | 5m    |
| cleanup | 20m   |
| exec    | 5m    |

Individual steps poll CA logs for 5–30 minutes; Yandex fallback scenarios allow up to 60 minutes. Plan 30–90 minutes per full run depending on scenario and cloud provider.

## Reports and Debugging

- JUnit reports: `tests/<scenario>/reports/chainsaw-report.xml` (`reports/` is gitignored)
- On failure, tests collect events and CA pod logs from `d8-cloud-instance-manager`
- Useful manual checks:

```bash
kubectl logs -n d8-cloud-instance-manager -l app=cluster-autoscaler -c cluster-autoscaler --tail=200
kubectl get nodegroup e2e-worker-100 e2e-worker-50
kubectl get nodes -l app=e2e-autoscaler-test
```

## Troubleshooting

| Symptom                                            | Likely cause                                                                                           |
| -------------------------------------------------- | ------------------------------------------------------------------------------------------------------ |
| CA deployment missing                              | No `CloudEphemeral` NodeGroup with `minPerZone < maxPerZone`                                           |
| Assert on `worker` InstanceClass fails             | Base `worker` NodeGroup or instance class does not exist                                               |
| `grep clusterapi` fails                            | Wrong scenario for your cloud provider                                                                 |
| No CA Deployment with `mcm` (Yandex)               | `use-mcm` NodeGroup not rendered yet, or provider lacks MCM                                            |
| Timeout waiting for priority logs                  | Slow cloud, quotas, or MCM/CAPI errors                                                                 |
| Fallback timeout                                   | Long backoff; Yandex scenarios allow up to 1 hour                                                      |
| `assert-cloud-machine-health-check` fails          | node-controller did not apply the fixed MachineHealthCheck: old release, or an apply error in its logs |
| `assert-no-machine-health-check-remediation` fails | MachineHealthCheck replaced a bootstrapping test machine; check its checks and the events              |
