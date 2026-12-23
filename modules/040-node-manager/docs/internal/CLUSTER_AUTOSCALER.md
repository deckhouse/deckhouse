---
title: "Cluster Autoscaler timing, flags and image builds"
description: How node-manager configures Cluster Autoscaler and when scale-down can start.
---

## Scale-down timings

A Ready node can be removed only after it has stayed unneeded for **more than 5 minutes** and
at least **15 minutes** have passed since the last successful scale-up in any group of the same
CA process. The two clocks run concurrently. The CAPI and MCM Deployments have independent clocks.
See the [Cluster Autoscaler contract](CLUSTER_AUTOSCALER_CONTRACT.md).

In `core/static_autoscaler.go`, CA clears unneeded nodes when the cluster health check fails.
On a healthy pass it tries scale-up and records a success in `lastScaleUpTime`. The planner updates
the list of unneeded nodes before CA checks cooldown. A node keeps its original `unneededSince`
as long as it remains unneeded.

- Cooldown blocks removal while `now < lastScaleUpTime + 15m` or `now < lastScaleDownFailTime + 1m`.
  There is no extra delay after deletion. CA can also suppress removal for a single loop, for
  example when all unschedulable pods are very new.
- Outside cooldown, `core/scaledown/unneeded/nodes.go` requires `now > unneededSince + 5m`
  for a Ready node or `now > unneededSince + 4m` for an unready one. Equality is too early.
  Group minimums, `scale-down-disabled: "true"`, disruption budgets and evacuation constraints
  can still prevent removal.

| Time | Event | Earliest possible action |
|---|---|---|
| 12:00 | Group A scales up | Cooldown until 12:15 |
| 12:02 | A Ready node in group B becomes unneeded | Its own timer runs during cooldown |
| 12:07 | Exactly five minutes have elapsed | Both checks still block removal |
| 12:15 | Cooldown expires | CA may start removing the node in this or a later loop |
| 12:20 | Another Ready node becomes unneeded | With no further scale-up, CA must wait until strictly after 12:25 |

```mermaid
flowchart TD
    A{Cluster healthy?} -->|No| B[Clear unneeded nodes and stop]
    A -->|Yes| C[Try scale-up and record success]
    C --> D[Update unneeded nodes and preserve timestamps]
    D --> E{Cooldown or removal disabled for this loop?}
    E -->|Yes| F[Keep nodes and let timers run]
    E -->|No| G{Unneeded longer than the Ready or unready threshold?}
    G -->|No| F
    G -->|Yes| H[Check group minimum and eviction constraints before removal]
```

## Scaling flags that differ from Gardener defaults

The table compares `templates/cluster-autoscaler/deployment.yaml` with `config/flags/flags.go`
and `config/const.go` in gardener/autoscaler v1.33.1, v1.34.4, v1.35.2 and v1.36.1.
Versions in the table are Gardener versions. The utilization comparison is in
`core/scaledown/eligibility/eligibility.go`.

| Flag | Deckhouse | Upstream | Effect |
|---|---|---|---|
| `--scale-down-unneeded-time` | `5m` | `10m` | How long a Ready node must stay unneeded before it is removed. |
| `--scale-down-unready-time` | `4m` | `20m` | The same for a NotReady node. |
| `--scale-down-delay-after-add` | `15m` | `10m` | How long after any successful scale-up no node is removed. |
| `--scale-down-delay-after-failure` | `1m` | `3m` | How long after a failed scale-down no node is removed. |
| `--scale-down-utilization-threshold` | `0.6` | `0.5` | The larger of CPU and memory requests as fractions of allocatable must be below 0.6 on 1.33–1.34 and at most 0.6 on 1.35–1.36. GPU nodes have a separate threshold. |
| `--unremovable-node-recheck-timeout` | `30s` | `5m` | How soon CA checks again a node it found unremovable. |
| `--skip-nodes-with-system-pods` | `false` | `true` | The `kube-system` namespace alone does not block removal. |
| `--skip-nodes-with-local-storage` | `false` | `true` | Local storage alone does not block removal. |
| `--min-replica-count` | `1` | `0` | A pod is evicted only if its ReplicaSet or ReplicationController has at least this many replicas. |
| `--balance-similar-node-groups` | `true` | `false` | A scale-up is spread across similar groups, for example the zones of one NodeGroup. |
| `--expander` | `priority,least-waste` | `least-waste` | See the priority expander in the contract. |
| `--max-failing-time` | `120m` | `15m` | If no loop succeeds for this long, `/health-check` fails and the liveness probe restarts the container. |
| `--write-status-configmap` | `false` | `true` | No `cluster-autoscaler-status` ConfigMap is written. |

Deckhouse also sets `--expendable-pods-priority-cutoff=-10` explicitly. The defaults
`--scan-interval=10s`, `--scale-down-delay-type-local=false` and `--scale-down-delay-after-delete=0`
explain the loop interval and the scope of cooldown. The provisioning timeout
`--max-node-provision-time=15m` concerns scale-up. It does not set the scale-down delay.

## Image build

The `cluster-autoscaler` entry in `modules/040-node-manager/oss.yaml` maps each Kubernetes minor to a gardener autoscaler tag. The `cluster-autoscaler-<k8s minor>` image is built from that tag with the patches from `images/cluster-autoscaler/patches/<tag minor>/`, so one patch set can serve several Kubernetes minors (gardener `v1.36.1` is used for both 1.36 and 1.37).

Deckhouse runs one binary with two cloud providers: `--cloud-provider=clusterapi` for CAPI node groups and `--cloud-provider=mcm` for MCM node groups (a separate `cluster-autoscaler-mcm` Deployment when a cluster has both). The binary must contain both providers.

### The `mcm` build tag

Since gardener `v1.36.0` cloud providers register themselves through `cloudprovider/router`. The mcm provider is compiled in only with the `mcm` build tag (`router_mcm.go` is `//go:build mcm`); `router_all.go`, built without tags, brings in clusterapi and the other providers but not mcm. Gardener builds with `-tags mcm` too (`.ci/build`).

`werf.inc.yaml` therefore passes `-tags mcm` to `go build` for gardener tags `>= 1.36`. Without it the image builds and the unit tests pass, but cluster-autoscaler started with `--cloud-provider=mcm` exits with `Unknown cloud provider: mcm`. Tags up to `v1.35.x` list mcm in `cloudprovider/builder/builder_all.go` and have no file behind the tag, so the tag is not passed for them and their images stay unchanged.

When bumping to a new tag, check that both providers are still in the build, from the `cluster-autoscaler` directory of the patched source:

```shell
go list -tags mcm -deps . | grep -E 'cloudprovider/(mcm|clusterapi)$'
```

Also compare the build flags with gardener's `.ci/build`, and check that `cluster-autoscaler --help` lists `mcm` in the `--cloud-provider` values.

### Flags

`templates/cluster-autoscaler/deployment.yaml` passes the same flags to every built version. A flag that only a newer version knows makes the older ones exit on an unknown flag, so gate such a flag by version. For example, 1.36 added `--max-startup-time` (20m by default); with our `--max-failing-time=120m` cluster-autoscaler raises it to 2h on its own and logs a warning, so the flag is not passed.
