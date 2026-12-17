---
title: Managing control plane
description: Deckhouse manages a Kubernetes cluster control plane components — certificates, manifests, versions. Manages the configuration of the etcd cluster and maintains an up-to-date kubectl configuration.
---

The `control-plane-manager` (CPM) module is responsible for managing the cluster's control plane components. It runs on all master nodes of the cluster (nodes that have the `node-role.kubernetes.io/control-plane: ""` label).

The control-plane-manager:

- **Manages certificates** required for the operation of the control plane (renews certificates and re-issues them in response to configuration changes, among other things). This feature allows the CPM to automatically maintain a secure control plane configuration and quickly add additional SANs for organizing secure access to the Kubernetes API.
- **Configures components**. The CPM module automatically creates the required configs and manifests of the control plane components.
- **Upgrades/downgrades components**. Makes sure that the versions of the components in the cluster are the same.
- **Manages the configuration of the etcd cluster** and its members. The CPM module scales master nodes and migrates the cluster from single-master to multi-master (and vice versa).
- **Configures kubeconfig**. The CPM module maintains up-to-date kubeconfig files on control-plane nodes. It generates, renews, and updates kubeconfigs for control-plane components and the admin kubeconfig (`admin.conf`). By default, it creates a symlink for the root user (`/root/.kube/config` -> `admin.conf`). When the [user-authz](/modules/user-authz/) module is enabled, the symlink can be turned off via the `rootKubeconfigSymlink` parameter in the **control-plane-manager** module (see [FAQ](faq.html#cluster-admin-access-model)). The CPM also hardens file permissions on `admin.conf` and `super-admin.conf`.
- **Extends scheduler functionality** by integrating external plugins via webhooks. Manages by [KubeSchedulerWebhookConfiguration](cr.html#kubeschedulerwebhookconfiguration) resource. Allows more complex logic to be used in workload scheduling tasks within the cluster. For example:
  - placing data storage application pods closer to the data itself,
  - state-based node prioritization (network load, storage subsystem status, etc.),
  - dividing nodes into zones, etc.
- **Monitors the control plane**. The CPM module organizes secure metrics collection and provides a basic set of monitoring rules for the control plane components. For details, refer to [Control plane monitoring](#control-plane-monitoring).
- **Periodic etcd defragmentation**. In clusters with three or more etcd members, this feature is enabled by default. For more details, see the description of the [`etcd.defrag`](configuration.html#parameters-etcd-defrag) parameter.

## Managing certificates

The CPM module manages certificates of the `control-plane` components, such as:

- Server certificates for `kube-apiserver` & `etcd`. These are stored in the secret `d8-pki` of the namespace `kube-system`:
  - the root CA kubernetes certificate (`ca.crt` & `ca.key`),
  - the root CA etcd certificate (`etcd/ca.crt` & `etcd/ca.key`),
  - the RSA certificate and the key for signing Service Accounts (`sa.pub` & `sa.key`),
  - the root CA certificate for the extension API servers (`front-proxy-ca.key` & `front-proxy-ca.crt`).
- Client certificates for connecting `control-plane` components to each other. The CPM module issues, renews, and re-issues if something has changed (e.g., the SAN list). These certificates are stored on the nodes only:
  - The server-side API server certificate (`apiserver.crt` & `apiserver.key`).
  - The client-side certificate for connecting `kube-apiserver` to `kubelet` (`apiserver-kubelet-client.crt` & `apiserver-kubelet-client.key`).
  - The client-side certificate for connecting `kube-apiserver` to `etcd` (`apiserver-etcd-client.crt` & `apiserver-etcd-client.key`).
  - The client-side certificate for connecting `kube-apiserver` to the extension API servers (`front-proxy-client.crt` & `front-proxy-client.key`).
  - The server-side `etcd` certificate (`etcd/server.crt` & `etcd/server.key`).
  - The client-side certificate for connecting `etcd` to other cluster members (`etcd/peer.crt` & `etcd/peer.key`).
  - The client-side certificate for connecting `kubelet` to `etcd` for performing health-checks  (`etcd/healthcheck-client.crt` & `etcd/healthcheck-client.key`).

Also, the CPM module lets you add the additional SANs to certificates (this way, you can quickly and effortlessly add more "entry points" to the Kubernetes API).

The CPM module automatically updates the kubeconfig configuration when certificates are changed.

## Scaling

The CPM module supports `control plane` running in a *single-master* or *multi-master* mode.

In the *single-master* mode:

- `kube-apiserver` only uses the `etcd` instance that is hosted on the same node;
- A proxy server is configured on the node that responds to localhost, `kube-apiserver` responds to the IP address of the master node.

In the *multi-master* mode, `control plane` components are automatically deployed in a fault-tolerant manner:

- `kube-apiserver`  is configured to work with all etcd instances;
- The additional proxy server that processes localhost requests is set up on each master node. By default, the proxy server sends requests to the local `kube-apiserver` instance. If it is unavailable, the proxy tries to connect to other `kube-apiserver` instances.

### Scaling master nodes

The `control-plane` nodes are scaled automatically using the `node-role.kubernetes.io/control-plane=""` label:

- Attaching the `node-role.kubernetes.io/control-plane=""` label to a node results in deploying `control plane` components on this node, connecting the new `etcd` node to the etcd cluster, and regenerating all the necessary certificates and config files.
- Removing the `node-role.kubernetes.io/control-plane=""` label results in deleting all `control plane` components on a node, gracefully removing it from the etcd cluster, and regenerating all the necessary config files and certificates.

{% alert level="warning" %}
Manual `etcd` [actions](./faq.html#what-if-the-etcd-cluster-fails) are required when decreasing the number of nodes from two to one. In all other cases, all the necessary actions are performed automatically. Please note that when scaling from any number of master nodes to one, sooner or later at the last step, the situation of scaling nodes from two to one will arise.
{% endalert %}

### Dynamic terminated pod garbage collection threshold

Automatically configures the optimal `--terminated-pod-gc-threshold` based on cluster size:

- **Small clusters** (less than 100 nodes): 1000 terminated Pods.
- **Medium clusters** (from 100 to 300 nodes): 3000 terminated Pods.
- **Large clusters** (from 300 nodes): 6000 terminated Pods.

{% alert level="info" %}
Note. This feature only takes effect in environments where the `--terminated-pod-gc-threshold` parameter is configurable. On managed Kubernetes services (such as EKS, GKE, AKS), this setting is controlled by managed provider.
{% endalert %}

## Configuring Control Plane Resource Requests

The module allows you to configure the total CPU and memory resource requests for control plane components on each master node: `kube-apiserver`, `etcd`, `kube-controller-manager`, and `kube-scheduler`.

Use the [`resourcesRequests`](configuration.html#parameters-resourcesrequests) parameter in the `control-plane-manager` ModuleConfig:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: control-plane-manager
spec:
  version: 3
  enabled: true
  settings:
    resourcesRequests:
      cpu: 1000m
      memory: 500Mi
```

The specified values are used as a common requests budget for control plane components on each master node. Deckhouse Platform distributes this budget between control plane static pods when rendering their manifests in the following fixed proportions:

| Component                 | Share | Requests for `cpu: 1000m` | Requests for `memory: 500Mi` |
| ------------------------- | ----- | ------------------------- | ---------------------------- |
| `kube-apiserver`          | 45%   | `450m`                    | `225Mi`                      |
| `etcd`                    | 35%   | `350m`                    | `175Mi`                      |
| `kube-controller-manager` | 10%   | `100m`                    | `50Mi`                       |
| `kube-scheduler`          | 10%   | `100m`                    | `50Mi`                       |

If CPU or memory requests are not explicitly specified, the module automatically calculates requests for the corresponding resource for each control plane component once a day based on the average usage over the previous seven days, plus a 10% margin so that actual usage stays below the request. In this mode the proportions above do not apply: each component gets a request derived from its own measured usage. Explicitly specifying the total amount of CPU or memory disables automatic request calculation for that resource for all control plane components.

{% alert level="info" %}
These settings do not apply if the cluster control plane is managed by a cloud provider, for example in GKE, AKS, or EKS.
{% endalert %}

## Version control

**Patch versions** of control plane components (i.e. within the minor version, for example, from `1.31.13` to `1.31.14`) are upgraded automatically together with the Deckhouse Platform version updates. You can't manage patch version upgrades.

Upgrading **minor versions** of control plane components (e.g. from `1.33.*` to `1.34.*`) can be managed using the [`kubernetesVersion`](configuration.html#parameters-kubernetesversion) parameter of the `control-plane-manager` ModuleConfig. It specifies tracking the Deckhouse Platform default (if set to `Default`) or the desired minor version of the control plane. The default control plane version (to use with `kubernetesVersion: Default`) as well as a list of supported Kubernetes versions can be found in [the "Supported Kubernetes and OS versions"](/products/kubernetes-platform/documentation/v1/reference/supported_versions.html) section.

The cluster Kubernetes version is resolved in one order: `kubernetesVersion` in the `control-plane-manager` ModuleConfig, then the deprecated [`ClusterConfiguration.kubernetesVersion`](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#clusterconfiguration-kubernetesversion), then the version the current Deckhouse release defaults to. The ModuleConfig setting wins whenever it is set, `Default` included; while it is unset, the deprecated field still decides. Deckhouse raises the `D8ObsoleteKubernetesVersionFieldInClusterConfiguration` alert for as long as the deprecated field is present at all — including when ModuleConfig already owns the version — and it clears once the field is removed from `ClusterConfiguration`.

Example of pinning a Kubernetes version:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: control-plane-manager
spec:
  version: 3
  enabled: true
  settings:
    kubernetesVersion: "1.33"
```

The control plane upgrade is performed in a safe way for both single-master and multi-master clusters. The API server may be temporarily unavailable during the upgrade. At the same time, it does not affect the operation of applications in the cluster and can be performed without scheduling a maintenance window.

If the target version (set with the [kubernetesVersion](configuration.html#parameters-kubernetesversion) parameter) does not match the current control plane version in the cluster, a smart strategy for changing component versions is applied:

- General remarks
  - Updating in different NodeGroups is performed in parallel. Within each NodeGroup, nodes are updated sequentially, one at a time.
- When upgrading:
  - Upgrades are carried out sequentially, one minor version at a time: 1.33 -> 1.34, 1.34 -> 1.35, 1.35 -> 1.36, 1.36 -> 1.37.
  - At each step, the control plane version is upgraded first, followed by kubelet upgrades on the cluster nodes.
- When downgrading:
  - Successful downgrading is only guaranteed for a single version down from the maximum minor version of the control plane ever used in the cluster.
  - kubelets on the cluster nodes are downgraded first, followed by the control plane components.

## Exposing the Kubernetes API

The kube-apiserver component is only available within the internal cluster network by default. This module solves the problem of providing simple and secure external access to the Kubernetes API from outside the cluster.

### Via Ingress

By configuring the [`apiserver.publishAPI.ingress`](configuration.html#parameters-apiserver-publishapi-ingress) parameters, you can publish the API server on a dedicated domain (for more details, see the [section on service domains in the documentation](/products/kubernetes-platform/documentation/v1/reference/api/global.html)).

During configuration, you can specify:

* The list of network addresses and subnets from which connections are allowed;
* The Ingress controller on which the publication occurs;
* Whether to use a manually provided TLS certificate, one obtained via cert-manager, or an automatic self-signed certificate.

By default, a special CA certificate will be generated and a kubeconfig generator will be automatically configured.

### Via Gateway API

If the [`alb`](/modules/alb/) module is enabled in the cluster and a Gateway can be resolved for it (either a default Gateway discovered automatically, or one set explicitly via the `gatewayAPI` settings), the API server is additionally published via the Gateway API: a `ListenerSet` and an `HTTPRoute` are automatically created in the `kube-system` namespace, using the same hostname as for [Ingress](#via-ingress).

This publication method:

* Is controlled by the same [`apiserver.publishAPI.ingress.enabled`](configuration.html#parameters-apiserver-publishapi-ingress) parameter. There is no separate parameter to enable it.
* Requires the `global.modules.publicDomainTemplate` parameter to be set (for more details, see the [section on service domains in the API documentation](/products/kubernetes-platform/documentation/v1/reference/api/global.html)).
* Does not depend on whether the Ingress controller is enabled — it works as a fully independent mechanism alongside it.

{% alert level="warning" %}
If the Ingress controller and the `alb` module (with a resolvable Gateway) are enabled in the cluster at the same time, the API server gets published both via Ingress and via the Gateway API, under the same hostname. Only one of the two will actually be reachable by that name, depending on where its DNS record points. The other stays configured but unused. Don't disable the Ingress controller until you've confirmed that publication via the Gateway API works as expected.
{% endalert %}

### Via a Service of type LoadBalancer

By configuring the [`apiserver.publishAPI.loadBalancer`](configuration.html#parameters-apiserver-publishapi-loadbalancer) parameters, you can create a service of type LoadBalancer named `kube-system/d8-control-plane-apiserver`.

During configuration, you can specify:

* The list of network addresses and subnets from which connections are allowed;
* The external port of the service;
* Annotations on the service for load balancer provider settings.

## Exposing the Kubernetes API over Ingress

The kube-apiserver component (without advanced configuration) is only accessible in the internal cluster network. This module enables easy and secure access to Kubernetes API from outside the cluster. The API server is exposed on a dedicated domain (for more details, see the [section on service domains in the documentation](/products/kubernetes-platform/documentation/v1/reference/api/global.html)).

When configuring, you can:

* list network addresses from which connection is allowed;
* list groups that are allowed to access the API server;
* specify Ingress-controller to authenticate on.

By default, a special CA certificate will be generated and the kubeconfig generator will be automatically configured.

## Auditing

Kubernetes [Auditing](https://kubernetes.io/docs/tasks/debug/debug-cluster/audit/) can help you if you need to keep track of operations in your Namespaces or troubleshoot the cluster. You can configure it by setting the appropriate [Audit Policy](https://kubernetes.io/docs/tasks/debug/debug-cluster/audit/#audit-policy). As the result you will have the log file `/var/log/kube-audit/audit.log` containing audit events according to the configured Policy.

By default, in a cluster with Deckhouse Platform, a basic policy is created for logging events:

- related to the creation, deletion, and changing of resources;
- committed from the names of ServiceAccounts from the "system" Namespace `kube-system`, `d8-*`;
- committed with resources in the "system" Namespace `kube-system`, `d8-*`.

A basic policy can be disabled by setting the [basicAuditPolicyEnabled](configuration.html#parameters-apiserver-basicauditpolicyenabled) flag to `false`.

When OIDC authentication is configured, additional user information is included in audit logs under the `user.extra` field:
- `user-authn.deckhouse.io/name` — user's display name
- `user-authn.deckhouse.io/preferred_username` — user's preferred username  
- `user-authn.deckhouse.io/dex-provider` — Dex provider identifier (requires `federated:id` scope)
- `user-authn.deckhouse.io/sub` — `sub` claim of the token: the user and the Dex provider in one identifier
- `user-authn.deckhouse.io/generation` — generation of the user's Dex account the token was issued at; the `user-authn` module raises it when it revokes the user's tokens

You can find how to set up policies in [a special FAQ section](faq.html#how-do-i-configure-additional-audit-policies).

## Control plane monitoring

The module organizes secure metrics collection and provides a basic set of monitoring rules for the following cluster components:

- `kube-apiserver`;
- `kube-controller-manager`;
- `kube-scheduler`;
- `kube-etcd`.

## Admission plugins enabled by default

When installing the Deckhouse Platform, in addition to the standard admission plugins enabled by Kubernetes, the module enables several additional ones. For more information about admission plugins, see the [Kubernetes documentation](https://kubernetes.io/docs/reference/access-authn-authz/admission-controllers/#validatingadmissionwebhook).

### Standard admission plugins enabled by Kubernetes

Kubernetes enables the following standard admission plugins:

| Admission plugin | Type | Short description |
| --- | --- | --- |
| **NamespaceLifecycle** | Validating | Prevents the creation of new objects in namespaces that are in the process of being deleted (termination) or in non-existent namespaces. It also prevents the deletion of system namespaces: `default`, `kube-system`, and `kube-public`. |
| **LimitRanger** | Mutating and Validating | Monitors incoming requests and checks whether they violate the limits specified in the LimitRange object within the namespace. It is used to enforce resource limits at the container and pod levels. |
| **ServiceAccount** | Mutating and Validating | Automates the handling of ServiceAccounts. If a pod does not specify a `ServiceAccount`, it automatically assigns the `default` account from the same namespace. It also verifies that the specified ServiceAccount exists. |
| **TaintNodesByCondition** | Mutating | A standard security plugin that automatically adds taints to newly created nodes based on their status (e.g., `NotReady` or `Unreachable`). This prevents pods from being scheduled on new nodes before their labels are updated to accurately reflect their declared state. |
| **PodSecurity** | Validating | Checks new pods before they are launched and determines whether to allow them based on the requested security context and the restrictions set by the Pod Security Standards in the namespace where the pod will reside. |
| **Priority** | Mutating and Validating | Uses the `priorityClassName` field and populates the integer priority value. If the priority class is not found, the pod is rejected. |
| **DefaultTolerationSeconds** | Mutating | Sets default toleration values for Pods for the `notready:NoExecute` and `unreachable:NoExecute` taints if the Pod does not have its own tolerations. The default value is **5 minutes**. |
| **DefaultStorageClass** | Mutating | Oversees the creation of PersistentVolumeClaim objects. If a specific StorageClass is not specified in the request, it automatically adds the StorageClass labeled `default`. This ensures that users who do not specify a StorageClass will receive the default StorageClass. |
| **StorageObjectInUseProtection** | Mutating | Protects storage objects (such as PersistentVolumes) that are in use by pods from accidental deletion. Adds the `kubernetes.io/pvc-protection` or `kubernetes.io/pv-protection` finalizers, which prevent the resource from being deleted while it is in use. |
| **PersistentVolumeClaimResize** | Validating | Performs additional checks on incoming requests to resize a PersistentVolumeClaim. By default, it prohibits resizing of all claims, except in cases where the claim’s StorageClass explicitly allows resizing by setting the `allowVolumeExpansion` parameter to `true`. |
| **RuntimeClass** | Mutating and Validating | Takes the `RuntimeClass` into account when creating pods. Sets the `pod.Spec.Overhead` field according to the selected runtime class and validates requests. |
| **CertificateApproval** | Validating | Monitors requests to approve `CertificateSigningRequests` and performs additional authorization checks to ensure the user has the rights to approve certificate requests. |
| **CertificateSigning** | Validating | Monitors updates to the `status.certificate` field in a CertificateSigningRequest and verifies that the user has the rights to sign the certificate request, using the `spec.signerName` value specified in the CertificateSigningRequest resource. |
| **ClusterTrustBundleAttest** | Validating | Analyzes and attests to the trustworthiness of the Kubernetes cluster. This may include verifying certificates, security configurations, and other parameters related to the cluster’s integrity. |
| **CertificateSubjectRestriction** | Validating | Monitors the creation of CertificateSigningRequests where `spec.signerName` = `kubernetes.io/kube-apiserver-client`. Rejects requests that specify the `system:masters` group. |
| **DefaultIngressClass** | Mutating | Monitors the creation of Ingress objects. If no Ingress class is specified in the request, it automatically adds the Ingress class labeled as “default.” |
| **PodTopologyLabels** | Mutating | Adds topology labels (e.g., availability zone) to pods bound to a node, corresponding to the labels of that node. |
| **MutatingAdmissionPolicy** | Validating and Mutating | A mechanism within the admission control system that allows objects to be modified when they are created or updated during the request admission process. |
| **MutatingAdmissionWebhook** | Mutating | Invokes all mutating webhooks that correspond to the request. Webhooks can modify the object and are invoked sequentially. |
| **ValidatingAdmissionPolicy** | Validating | Allows declarative validation to be embedded directly into the API, without using external HTTP calls. It checks the CEL for incoming requests that meet the criteria. It is enabled when both the `validatingadmissionpolicy` feature and the `admissionregistration.k8s.io/v1alpha1` group/version are active. If any of the `ValidatingAdmissionPolicy` policies fail, the request is rejected. |
| **ValidatingAdmissionWebhook** | Validating | Invokes all validating webhooks that match the request to check the object. |
| **ResourceQuota** | Validating | Monitors incoming requests and checks whether they violate the limits specified in the ResourceQuota object in the namespace. Used to limit the total consumption of resources (CPU, memory, number of objects) in the namespace. |

### Additional admission plugins enabled by the module

In addition to the [standard admission plugins enabled by Kubernetes](#standard-admission-plugins-enabled-by-kubernetes), the module enables the following admission plugins (which cannot be disabled):

| Admission plugin | Type | Short description |
| --- | --- | --- |
| **EventRateLimit** | Validating | Addresses the issue of API server overload caused by requests to save new events. Allows you to configure limits at the namespace, user, or global level. |
| **ExtendedResourceToleration** | Mutating | Automatically adds tolerations to pods requesting extended resources (e.g., GPU, FPGA). This allows you to allocate special nodes for such pods—nodes that are pre-tainted with the resource name—without manually adding tolerations to the pods. |
| **NodeRestriction** | Validating | Restricts the set of Node and Pod objects that the kubelet can modify. Enhances cluster security. |
| **PodNodeSelector** | Mutating and Validating | Defines and restricts which node selectors can be used within a namespace, based on reading the namespace annotation and global configuration. |
| **PodTolerationRestriction** | Mutating and Validating | Checks the pod’s toleration for conflicts with tolerations specified at the namespace level. If there are no conflicts, it merges the pod’s and namespace’s tolerations. It also checks the pod against a “whitelist” of tolerations. |

{% alert level="info" %}

In addition to the admission plugins listed above (which are enabled by Kubernetes and the module), you can also enable some additional ones. To do this, use the [`apiserver.admissionPlugins`](configuration.html#parameters-apiserver-admissionplugins) parameter.

The `PodNodeSelector` and `PodTolerationRestriction` plugins are still listed among the allowed values of that parameter for backward compatibility only: they are always enabled, so specifying them has no effect and causes no error.

{% endalert %}

## Feature Gates

You can configure feature gates using the [enabledFeatureGates](configuration.html#parameters-enabledFeatureGates) parameter of the `control-plane-manager` ModuleConfig.

Changing the list of feature gates causes a restart of the corresponding component (for example, `kube-apiserver`, `kube-scheduler`, `kube-controller-manager`, `kubelet`).

The following example enables the `ComponentFlagz` and `ComponentStatusz` feature gates:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: control-plane-manager
spec:
  version: 3
  enabled: true
  settings:
    enabledFeatureGates:
      - ComponentFlagz
      - ComponentStatusz
```

If a feature gate is not supported or is deprecated, the monitoring system generates the [D8ProblematicFeatureGateInUse](/products/kubernetes-platform/documentation/v1/reference/alerts.html#control-plane-manager-d8problematicfeaturegateinuse) alert indicating that the feature gate will not be applied.

{% alert level="warning" %}
The Kubernetes version update (controlled by the [kubernetesVersion](configuration.html#parameters-kubernetesversion) parameter) will not occur if the list of enabled feature gates for the new version of Kubernetes includes deprecated feature gates.
{% endalert %}

More information about feature gates is available in the [Kubernetes documentation](https://kubernetes.io/docs/reference/command-line-tools-reference/feature-gates/){:target="_blank"}.

{% include feature_gates.liquid %}

## Compression of object values in etcd

In Deckhouse Platform Core and Ultimate, kube-apiserver compresses object values with the zstd algorithm before writing them to etcd. This reduces the size of the etcd database, its snapshots and the traffic between etcd members. etcd itself is not modified.

A value is compressed if its size is between 1 KiB and 1 MiB and compression makes it at least 10% smaller. Other values are written uncompressed. Values of previously created objects are compressed the next time the objects are changed.

All Deckhouse Platform editions support reading compressed values. A cluster moved to the Open edition keeps working with compressed values, however any new values will be written uncompressed.

### Disabling compression

To disable compression, add the `D8DisableStorageCompression` feature gate to the [`enabledFeatureGates`](configuration.html#parameters-enabledFeatureGates) parameter of the ModuleConfig resource of `control-plane-manager`:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: control-plane-manager
spec:
  version: 3
  enabled: true
  settings:
    enabledFeatureGates:
      - D8DisableStorageCompression
```

After the configuration is applied, kube-apiserver restarts. Compressed values can still be read. The next update of an object writes its value uncompressed, even if the object's content has not changed.

In Deckhouse Platform Open, this feature gate has no effect, so it can stay in ModuleConfig when the edition changes.

### Restoring from a backup

To restore a single object with a compressed value from an etcd backup, you need the `zstd` utility. For details, see ["How do I restore a Kubernetes object from an etcd backup?"](faq.html#how-do-i-restore-a-kubernetes-object-from-an-etcd-backup).

## Compact OpenAPI v2 cache

In Deckhouse Platform Core and Ultimate, `kube-apiserver` stores the cached `/openapi/v2` specification as compressed bytes rather than parsed object structures in memory. This reduces the memory footprint of `kube-apiserver`, especially in clusters with many CustomResourceDefinitions, without changing the API responses or headers.

### Disabling the compact cache

To disable the compact `/openapi/v2` cache and restore the upstream behavior, add the `D8DisableOpenAPIV2CompactCache` feature gate to the [`enabledFeatureGates`](configuration.html#parameters-enabledFeatureGates) parameter of the ModuleConfig resource of `control-plane-manager`:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: control-plane-manager
spec:
  version: 3
  enabled: true
  settings:
    enabledFeatureGates:
      - D8DisableOpenAPIV2CompactCache
```

After the configuration is applied, `kube-apiserver` restarts.

In Deckhouse Platform Open, this feature gate has no effect, so it can stay in ModuleConfig when the edition changes.

## Protecting sensitive fields in custom resources

The `CRDSensitiveData` feature gate provides field-level protection for sensitive data in resources
marked with the `x-kubernetes-sensitive-data: true` annotation.
This feature is implemented as a patch to `kube-apiserver` (`apiextensions-apiserver`)
and is supported starting from Kubernetes version 1.31.

The `x-kubernetes-sensitive-data` marker is validated by `kube-apiserver` when applying a resource:

- Marker requires the `CRDSensitiveData` feature gate to be enabled. It is enabled by default and shouldn't be specified manually.
- Marker can't be set on the root of the schema (the `openAPIV3Schema` node).
  To protect all fields of a resource, add the marker to the `spec` property (or a subtree below it),
  not to the schema root — the root also includes system fields (`apiVersion`, `kind`, `metadata`), which cannot be encrypted.
- Field type must be one of the OpenAPI v3 types: `string`, `integer`, `number`, `boolean`, `object`, or `array`.
  Applying the marker to `object` or `array` makes the entire subtree sensitive.
- Fields defined with `x-kubernetes-int-or-string: true` are supported.
- Marker is not allowed inside `anyOf`, `oneOf`, `allOf`, or `not` branches (this is enforced by the structural schema validator).

If at least one field in the resource schema is marked with `x-kubernetes-sensitive-data: true`,
the following protection mechanisms are applied to all custom resources of this type:

- **Encryption in etcd**: Entire resource is encrypted using the same mechanism as Kubernetes Secrets.
  Requires enabling the `apiserver.encryptionEnabled` parameter.
- **RBAC-based field filtering**: For `get`, `list`, and `watch` requests, sensitive fields are removed from API responses
  if the caller does not have the corresponding permissions on the `<resource>/sensitive` subresource.
- **Audit log masking**: Values of sensitive fields are replaced with `"******"` in audit logs,
  regardless of RBAC permissions and audit level.

To add encryption in etcd to sensitive data protection, set the [`apiserver.encryptionEnabled`](configuration.html#parameters-apiserver-encryptionenabled) parameter to `true`.
The `CRDSensitiveData` feature gate is enabled by default and it shouldn't be specified manually:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: control-plane-manager
spec:
  version: 3
  enabled: true
  settings:
    apiserver:
      encryptionEnabled: true
```

{% alert level="warning" %}
Enabling `encryptionEnabled` is irreversible and triggers a `kube-apiserver` restart.
{% endalert %}

For details, see the following sections:

- [FAQ](faq.html#how-do-i-protect-sensitive-fields-in-custom-resources): Instructions for enabling sensitive data protection.
- [Examples](examples.html#protecting-resources-with-sensitive-fields): Configuration examples and results.
