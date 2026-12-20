---
title: "The deckhouse module: FAQ"
---

## How to run kube-bench in my cluster?

First, you have to exec in Deckhouse Pod:

```shell
d8 k -n d8-system exec -ti svc/deckhouse-leader -c deckhouse -- bash
```

Then you have to select which node you want to run kube-bench.

* Run on random node:

  ```shell
  curl -s https://raw.githubusercontent.com/aquasecurity/kube-bench/main/job.yaml | d8 k create -f -
  ```

* Run on specific node, e.g. control-plane node:

  ```shell
  curl -s https://raw.githubusercontent.com/aquasecurity/kube-bench/main/job.yaml | d8 k apply -f - --dry-run=client -o json | jq '.spec.template.spec.tolerations=[{"operator": "Exists"}] | .spec.template.spec.nodeSelector={"node-role.kubernetes.io/control-plane": ""}' | d8 k create -f -
  ```

Then you can check report:

```shell
d8 k logs job.batch/kube-bench
```

{% alert level="warning" %}
Deckhouse set the log retention period to 7 days. However, according to the security requirements specified in kube-bench, logs should be retained for at least 30 days. Use separate storage for logs if you need to keep logs for more than 7 days.
{% endalert %}

## How to collect debug info?

Run the command in a terminal with the kubeconfig for the target cluster:

```shell
d8 system collect-debug-info
```

The command saves `deckhouse-debug-YYYY_MM_DD-HH-MM.tar.gz` in the current working directory on the machine running `d8` and prints the file path. The file name uses local time.

The archive can be redirected from stdout to a file. If collection fails or is interrupted, that file may be empty or incomplete:

```shell
d8 system collect-debug-info > deckhouse-debug-$(date +"%Y_%m_%d").tar.gz
d8 system collect-debug-info > /home/admin/deckhouse-debug-$(date +"%Y_%m_%d").tar.gz
```

To list the accepted exclusion keys, run:

```shell
d8 system collect-debug-info --list-exclude
```

Pass a comma-separated list of keys to `--exclude`. The `ccm-logs`, `csi-controller-logs`, and `capo-controller-logs` keys exclude the corresponding logs for all cloud provider modules:

```shell
d8 system collect-debug-info --exclude ccm-logs,csi-controller-logs
```

{% alert level="warning" %}
The archive may contain unredacted container logs and the full audit policy Secret. The `kubeRBACProxyCA` and `registry.dockercfg` fields in the Deckhouse global values are redacted. Review the archive before sending it to the Deckhouse team through an agreed support channel.
{% endalert %}

### Archive contents

The command collects data through the Deckhouse leader pod. The contents depend on the available cluster resources, modules in the `Ready` phase, and the selected exclusions. If the module list is unavailable, collectors with fixed file names still run, and the cloud log collectors that use the `{module-name}` template are skipped.

If individual collectors fail or report diagnostics, the command keeps the data already collected. Details are written to `archive-diagnostics.txt`. The table lists files at the top level of the archive.

<table>
<thead>
<tr>
<th>Category</th>
<th>Collected data</th>
<th>Files in the archive</th>
</tr>
</thead>
<tbody>
<tr>
<td rowspan="5"><strong>Deckhouse</strong></td>
<td>Queue state</td>
<td><code>deckhouse-queue.txt</code></td>
</tr>
<tr>
<td>Global values</td>
<td><code>cluster-global-values.json</code></td>
</tr>
<tr>
<td>Edition, version, and container image from the <code>deckhouse</code> Deployment</td>
<td><code>deckhouse-version.json</code></td>
</tr>
<tr>
<td>Deckhouse releases and pod logs</td>
<td><code>deckhouse-releases.json</code><br><code>deckhouse-logs.json</code></td>
</tr>
<tr>
<td>Metadata of the <code>d8-system/cluster-key</code> Secret with the <code>kubectl.kubernetes.io/last-applied-configuration</code> annotation removed, and <code>EffectiveLicense</code> objects</td>
<td><code>deckhouse-licensing.txt</code></td>
</tr>

<tr>
<td rowspan="2"><strong>Modules</strong></td>
<td>Module, ModuleConfig, ModuleSource, ModulePullOverride, and ModuleUpdatePolicy objects</td>
<td><code>deckhouse-enabled-modules.json</code><br><code>deckhouse-module-configs.json</code><br><code>deckhouse-module-sources.json</code><br><code>deckhouse-module-pull-overrides.json</code><br><code>deckhouse-module-update-policies.json</code></td>
</tr>
<tr>
<td>Modules in <code>NoResourceReconciliation</code> maintenance mode</td>
<td><code>deckhouse-maintenance-modules.txt</code></td>
</tr>

<tr>
<td rowspan="4"><strong>Cluster resources</strong></td>
<td>Objects returned by <code>kubectl get all</code> in namespaces labeled <code>heritage=deckhouse</code> and in <code>kube-system</code></td>
<td><code>d8-all.json</code></td>
</tr>
<tr>
<td>Nodes, node groups, and node group configurations</td>
<td><code>cluster-nodes.json</code><br><code>cluster-node-groups.json</code><br><code>cluster-node-group-configuration.json</code></td>
</tr>
<tr>
<td>Namespaces, events across all namespaces, and CRDs with version schemas removed</td>
<td><code>cluster-namespace.json</code><br><code>cluster-events.json</code><br><code>cluster-crd.json</code></td>
</tr>
<tr>
<td>Pods with containers that are not ready in <code>d8-*</code> and <code>kube-system</code> namespaces, excluding completed and evicted pods</td>
<td><code>cluster-bad-pods.txt</code></td>
</tr>

<tr>
<td rowspan="6"><strong>Machines and controllers</strong></td>
<td>Cluster API and Machine Controller Manager Machine objects</td>
<td><code>instance-manager-capi-machines.json</code><br><code>instance-manager-mcm-cloud-machines.json</code></td>
</tr>
<tr>
<td>Instance and StaticInstance objects</td>
<td><code>instance-manager-instances.json</code><br><code>instance-manager-staticinstances.json</code></td>
</tr>
<tr>
<td>MachineDeployment objects for static nodes and, when a cloud provider module is present, for cloud nodes</td>
<td><code>instance-manager-static-machine-deployment.txt</code><br><code>instance-manager-cloud-machine-deployment.txt</code></td>
</tr>
<tr>
<td>CAPI and CAPS controller logs</td>
<td><code>instance-manager-capi-controller-manager-logs.txt</code><br><code>instance-manager-caps-controller-manager-logs.txt</code></td>
</tr>
<tr>
<td>Machine Controller Manager pods and logs, and Cluster Autoscaler logs</td>
<td><code>instance-manager-machine-controller-manager.json</code><br><code>instance-manager-mcm-logs.txt</code><br><code>instance-manager-autoscaler-logs.txt</code></td>
</tr>
<tr>
<td>CCM, CSI, and CAPO logs for each cloud provider module</td>
<td><code>d8-{module-name}-ccm-logs.txt</code><br><code>d8-{module-name}-csi-controller-logs.txt</code><br><code>d8-{module-name}-capo-controller-logs.txt</code></td>
</tr>

<tr>
<td rowspan="2"><strong>Control plane</strong></td>
<td>Control Plane Manager and etcd logs</td>
<td><code>kube-system-control-plane-manager-logs.txt</code><br><code>kube-system-etcd-logs.txt</code></td>
</tr>
<tr>
<td>Kubernetes API server, controller manager, scheduler, and DNS logs</td>
<td><code>kube-system-kube-apiserver-logs.txt</code><br><code>kube-system-kube-controller-manager-logs.txt</code><br><code>kube-system-kube-scheduler-logs.txt</code><br><code>kube-system-kube-dns-logs.txt</code></td>
</tr>

<tr>
<td rowspan="2"><strong>Monitoring and autoscaling</strong></td>
<td>ClusterAlert and PrometheusRemoteWrite objects, and Prometheus logs</td>
<td><code>cluster-alerts.json</code><br><code>monitoring-prometheusremotewrites.json</code><br><code>monitoring-prometheus-logs.txt</code></td>
</tr>
<tr>
<td>Vertical Pod Autoscaler component logs</td>
<td><code>kube-system-vpa-admission-controller-logs.txt</code><br><code>kube-system-vpa-recommender-logs.txt</code><br><code>kube-system-vpa-updater-logs.txt</code></td>
</tr>

<tr>
<td rowspan="4"><strong>Security and certificates</strong></td>
<td>ClusterAuthorizationRule and AuthorizationRule objects</td>
<td><code>security-cluster-authorization-rules.json</code><br><code>security-authorization-rules.json</code></td>
</tr>
<tr>
<td>Mutating and validating admission webhook configurations</td>
<td><code>other-mutatingwebhookconfigurations.json</code><br><code>other-validatingwebhookconfigurations.json</code></td>
</tr>
<tr>
<td><code>kube-system/audit-policy</code> Secret</td>
<td><code>kube-system-audit-policy.json</code></td>
</tr>
<tr>
<td>cert-manager logs and <code>Certificate</code> objects when the <code>cert-manager</code> module is present</td>
<td><code>d8-cert-manager-logs.txt</code><br><code>d8-cert-manager-all-certificate.json</code></td>
</tr>

<tr>
<td rowspan="4"><strong>Networking</strong></td>
<td>When the <code>istio</code> module is present: resources from <code>kubectl get all</code> in <code>d8-istio</code>, Istio and Gateway API objects, and Envoy configuration</td>
<td><code>d8-istio-resources.json</code><br><code>d8-istio-custom-resources.json</code><br><code>d8-istio-envoy-config.json</code></td>
</tr>
<tr>
<td>When the <code>istio</code> module is present: logs from istiod, the ingress gateway, and one selected pod with <code>istio-proxy</code></td>
<td><code>d8-istio-system-logs.txt</code><br><code>d8-istio-ingress-logs.txt</code><br><code>d8-istio-users-logs.txt</code></td>
</tr>
<tr>
<td>Cilium health status when the <code>cni-cilium</code> module is present</td>
<td><code>network-cni-cilium-health-status.txt</code></td>
</tr>
<tr>
<td>IngressNginxController objects</td>
<td><code>network-ingressnginxcontrollers.json</code></td>
</tr>

<tr>
<td rowspan="1"><strong>Storage</strong></td>
<td><code>storage.deckhouse.io/v1alpha1</code> resources being deleted</td>
<td><code>other-storage-deckhouse-io-terminating.txt</code></td>
</tr>

<tr>
<td rowspan="1"><strong>Virtualization</strong></td>
<td>DVCR, virt-controller, and virtualization-controller logs when the <code>virtualization</code> module is present</td>
<td><code>d8-virtualization-dvcr-logs.txt</code><br><code>d8-virtualization-virt-controller-logs.txt</code><br><code>d8-virtualization-controller-logs.txt</code></td>
</tr>

<tr>
<td rowspan="1"><strong>Collection report</strong></td>
<td>Errors, timeouts, and other diagnostics, if reported during collection</td>
<td><code>archive-diagnostics.txt</code></td>
</tr>
</tbody>
</table>

To collect a separate archive with the pod list and logs from the `d8-virtualization` namespace, run `d8 system collect-debug-info virtualization`.

## How to debug pod problems with ephemeral containers?

Run the following command:

```shell
d8 k -n <namespace_name> debug -it <pod_name> --image=ubuntu <container_name>
```

More info in [official documentation](https://kubernetes.io/docs/tasks/debug/debug-application/debug-running-pod/#ephemeral-container).

An ephemeral container cannot be added to a Pod labeled `heritage: deckhouse`, see the next section.

## Who can run exec into Deckhouse Platform pods and scale Deckhouse Platform objects?

Only Deckhouse Platform system users.
For all other users, including those with the `ClusterAdmin` and `SuperAdmin` roles, the `deckhouse` module prohibits the following operations in any namespace:

* `kubectl exec`, `kubectl attach`, `kubectl cp`, `kubectl port-forward` and `kubectl debug` into a Pod labeled `heritage: deckhouse`. The restriction also applies to `kubectl port-forward` to Services if the request is directed to a protected Pod.
* `kubectl scale` of Deployment, StatefulSet, ReplicaSet or ReplicationController resources labeled `heritage: deckhouse`, unless the object is under maintenance, that is, labeled `maintenance.deckhouse.io/no-resource-reconciliation`.

The `heritage: deckhouse` label is checked on the object itself. For example, if a Deployment has this label but a Pod created by it does not, the access restrictions do not apply to that Pod.

These restrictions do not apply to the following users and components:

* `system:sudouser`.
* `dhctl` and `observability`.
* Service accounts from `d8-*` and `kube-*` namespaces (`system:serviceaccount:d8-*`, `system:serviceaccount:kube-*`), including the Deckhouse Platform controllers and the Horizontal Pod Autoscaler from `kube-controller-manager`.
* Kubernetes control plane components (`system:apiserver`, `system:kube-controller-manager`, `system:kube-scheduler`, `system:volume-scheduler`) and nodes belonging to the `system:nodes` group.
* Members of the `system:masters` group, that is, when using `super-admin.conf` on a master node. The restrictions still apply when using `admin.conf` (the `kubeadm:cluster-admins` group).

Except for `system:masters`, these are the same users that are allowed to modify resources with the `heritage: deckhouse` label. The restrictions apply regardless of whether the `admission-policy-engine` module is enabled in the cluster.

Requests are validated by the `webhook-handler` Pods in the `d8-system` namespace. If these Pods are unavailable, requests are rejected. In this case, the following operations are blocked in all namespaces for all users except those listed above, regardless of whether the `heritage: deckhouse` label is present:

* `kubectl exec`, `kubectl attach`, `kubectl cp`, and `kubectl port-forward` for any Pod.
* `kubectl scale` for any Deployment, StatefulSet, ReplicaSet, or ReplicationController resource.

To access a Pod for diagnostics, you can use `system:sudouser` or `super-admin.conf` on a master node.

Example of executing a command in a Pod as `system:sudouser`:

```shell
d8 k --as=system:sudouser -n d8-system exec -it <POD_NAME> -- sh
```

{% alert level="warning" %}
You must have permission to impersonate the `system:sudouser` user.
{% endalert %}

## How to debug node problems with ephemeral containers?

Run the following command:

```shell
d8 k debug node/mynode -it --image=ubuntu
```

More info in [official documentation](https://kubernetes.io/docs/tasks/debug/debug-application/debug-running-pod/#node-shell-session).
