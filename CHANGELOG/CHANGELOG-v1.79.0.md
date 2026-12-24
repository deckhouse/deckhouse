# Changelog v1.79.0

## Know before update


 - A NodeGroup with `spec.gpu` gets GPU only when the `gpu` module (EE, FE) is enabled. With the module disabled, node-manager no longer deploys the NVIDIA components and no longer configures containerd for GPU, so Pods requesting `nvidia.com/gpu` are not scheduled on such nodes. Enable the `gpu` module before the update. If the module is disabled, containerd restarts once on the nodes of NodeGroups with `spec.gpu`.
 - A binding to a deprecated d8:manage:cluster:* role no longer grants the rights to manage the descheduler module. Bind the module permissions shipped by the external module to keep these rights.
 - A binding to a deprecated d8:manage:cluster:* role no longer grants the rights to manage the vertical-pod-autoscaler module. Bind the module permissions shipped by the external module to keep these rights.
 - A binding to a deprecated d8:manage:infrastructure:* or d8:manage:all:* role no longer grants the rights for LocalPathProvisioner resources; a binding to a deprecated d8:manage:storage:* role grants them. Bind the d8:subsystem:storage:* roles to keep these rights.
 - All DexAuthenticator pods are removed. After an update from a version whose Dex client of a DexAuthenticator has the ID `<name>-<namespace>-dex-authenticator`, the users of every DexAuthenticator, the ones in `d8-*` namespaces included, sign in once more; otherwise the users of DexAuthenticator objects outside `d8-*` namespaces do. The fields `highAvailability`, `resources`, `nodeSelector`, `tolerations` and `podMetadata` of DexAuthenticator have no effect.
 - An update of a DexAuthenticator that changes its `applications` list (`v2alpha1`) or `additionalApplications` list (`v1`) is refused while an application in that list has a `signOutURL` that does not start with `/` or contains `?` or `#`. Fix that `signOutURL` first: such an address never signed users out.
 - Before updating from 1.78.5, list the projects still managed through their namespaces with `d8 k get projects -l projects.deckhouse.io/managed-through-namespace=true`. Update your GitOps manifests and CI jobs to change project parameters or delete a project through its Project object. Manage additional namespaces through ProjectNamespace objects. On upgrade, the controller imports the last effective namespace parameters for projects still in this mode and removes the mode markers.
 - Before upgrading to 1.79, download a kubeconfig from the console and verify sign-in if you use a kubeconfig issued by the former generator. For a custom connection named generator or generator-<number>, rename it before downloading the replacement or download its new kubeconfig after upgrading. Retired clients can no longer sign in or refresh tokens.
 - Before upgrading, check Projects for the `projects.deckhouse.io/released-from-template` annotation. Remove it only if you have confirmed it was added by mistake. After the upgrade, regular users cannot remove it. If its origin is unclear, leave it in place and contact support.
 - Before upgrading, check the permissions of ServiceAccounts that create or update AuthorizationRules. They need `bind` permission in the rule namespace for every ClusterRole the rule grants. ServiceAccounts that change `spec.roleRef.name` in a project role binding need `bind` permission on both the previous and the new ClusterRole. For a ProjectRoleBinding, the permission is checked in the project's main namespace. For a ClusterProjectRoleBinding, it is checked at cluster scope.
 - Control plane components restart on all master nodes, and kubelet restarts on all nodes.
 - Copies of Secrets made by secret-copier get the `heritage: deckhouse` label and can no longer be modified or deleted manually by users, including the cluster administrator. To change or remove a copy, change the source Secret in the `default` namespace.
 - Deckhouse Pods restart. Before updating a cluster with controller API protection enabled, update clients to support the native paths and allow access to the new ports.
 - During the port switch, authorization requests may be denied. On Kubernetes 1.34 and later, the API server may also skip session revocation checks if `/revocation` is unavailable. If `apiserver.authz.webhookURL` in `control-plane-manager` explicitly points to the built-in webhook at `https://127.0.0.1:40443/`, verify before upgrading that you can update the ModuleConfig even when the webhook is unavailable. Do not remove `webhookURL` or `webhookCA`. Removing both can temporarily lift namespace restrictions. Once the new webhook is ready on port `21443` on every master node, change only `webhookURL` to `https://127.0.0.1:21443/`. Keep `webhookCA` unchanged. Verify that each API server calls the webhook and enforces namespace restrictions. Third-party webhooks require no changes.
 - Existing per-container limits still apply. Before upgrading, check the peak number of threads across all containers in each pod, including sidecars. Once the pod reaches the limit, attempts to create processes or threads fail with EAGAIN.
    The upgrade restarts kubelet on all nodes. Running pods, including static control plane pods, retain their previous limit until recreated.
 - Existing vSphere clusters with fewer static IP addresses than replicas in a node group will be unable to converge or be destroyed until the configuration is corrected.
 - Fencing agent pods restart. Engine pods gain a root init container to prepare runtime paths, with MKNOD only in armed groups. Mutable nodes wait for Bashible to prepare softdog.
 - If `PILOT_SKIP_VALIDATE_TRUST_DOMAIN` is set in `controlPlane.extraEnvs`, remove it before upgrading. If it is set to `"true"`, first verify that each `IstioFederation.spec.trustDomain` matches the remote cluster's domain to avoid interrupting mTLS traffic.
 - If `multitenancy-manager` is disabled, existing rules can now overwrite or remove labels and annotations on namespaces that retain `heritage=multitenancy-manager`. Rolling back does not restore previous values. To keep these namespaces excluded, add their names to `excludeNames` in every matching rule before upgrading.
 - If the `global` ModuleConfig sets `applications.update`, remove the parameter before the update, otherwise the global settings fail validation.
 - If you filter RBACv2 migration alerts by name, include `D8UserAuthzModuleBindingDeprecatedRBACv2Role` in your Alertmanager routes and silences for module-managed bindings.
 - In 1.78.0–1.78.3, Deckhouse does not start after the update if `refreshTokenAbsoluteLifetime` of `user-authn` is shorter than 2190h and `refreshTokenValidIfNotUsedFor` is not set. Before updating such a cluster, set `refreshTokenValidIfNotUsedFor` to a value not longer than `refreshTokenAbsoluteLifetime`. If Deckhouse already does not start, delete the `deckhouse-webhook` ValidatingWebhookConfiguration and set that value in the ModuleConfig; Deckhouse recreates the webhook when it starts.
 - In 1.78.0–1.78.3, Deckhouse does not start after the update if the `user-authn` ModuleConfig of settings version 1 or 2 sets `idTokenTTL` to zero. Such an `idTokenTTL` is now converted to `5h59m`, or to `refreshTokenAbsoluteLifetime` if it is shorter. If Deckhouse already does not start, delete the `deckhouse-webhook` ValidatingWebhookConfiguration and remove the zero `idTokenTTL` from the ModuleConfig; Deckhouse recreates the webhook when it starts.
 - In project namespaces, the grant webhooks now check the priority class of Pods, PodTemplates and the pod templates of ReplicationController, Deployment, StatefulSet, DaemonSet, ReplicaSet, Job and CronJob.
    - Project users can no longer create these objects with system-node-critical, system-cluster-critical, cluster-medium, cluster-low or standby, and no ClusterResourceGrantPolicy can allow these classes. In project namespaces, only members of the system:masters and system:nodes groups and the service accounts of d8-system, kube-system and d8-user-authz can still use them. Every namespace outside a project is adopted into one, so this also applies to infrastructure that an administrator installs into a namespace of their own: objects with these classes created by a cluster administrator signed in through Dex, by GitOps tools or by third-party operators (for example, CSI or CNI agents with system-node-critical) are rejected, and there is no way to allow them.
    - production-high and deployment-machinery are now unavailable to projects by default. A new object with one of them is rejected unless a ClusterResourceGrantPolicy lists the class in allowed. To grant it without narrowing the other classes, set `allowed: [production-high]` together with `availabilityDefault: All` in the policy entry for `priorityclasses` (see "Granting a reserved resource" in the module documentation). production-medium, production-low, staging and develop stay available.
    - The classes that stay available are still above cluster-low: a project with production-medium, production-low or staging can preempt the platform components that run with cluster-low (for example, Dex, descheduler, the cert-manager controller, the Istio operator and Kiali, and the etcd backup CronJob) and the pods of other projects. This is accepted; if it is not acceptable for a cluster, narrow the classes available to projects with a ClusterResourceGrantPolicy, for example `allowed: [develop]`. Classes added by the administrator or by third-party charts are available whatever their priority; close high ones with `denied` in a policy for all projects.
    - Existing objects keep working: an update that keeps the class is allowed, and the pods that kube-controller-manager creates for existing workloads are not checked. Re-creating an object (delete and apply, `kubectl replace --force`) is a create and is checked; a replace without deletion (Helm --force, `kubectl replace`, GitOps replace) is an update and keeps the class. Before updating, check the manifests applied to project namespaces (Helm charts, GitOps) for these classes.
    - A pod created without a priority class gets the cluster default class (develop). If a policy makes develop unavailable to a project, such pods are rejected, including pods created by module controllers.
    - While multitenancy-manager is unavailable, the API server rejects CREATE and UPDATE of Pods, ReplicationControllers, PodTemplates, Deployments, StatefulSets, DaemonSets, ReplicaSets, Jobs and CronJobs in project namespaces (failurePolicy: Fail), so such workloads cannot be created or changed until it is back. This includes updates by controllers, such as label, annotation or finalizer patches of pods and workloads, among them controllers of Deckhouse modules running outside d8-system. If its endpoint hangs, a request waits up to 10 seconds in each of the two webhooks (mutating and validating, timeoutSeconds: 10), which can raise API server latency. This is the price of isolation. The webhooks skip kube-controller-manager (it writes as kube-system service accounts), so existing replicas are still re-created, and they skip the system:masters and system:nodes groups and the service accounts of d8-system, kube-system and d8-user-authz. Subresources and DELETE are not intercepted, so pod binding by kube-scheduler and scheduler extenders, evictions by the descheduler, Cluster Autoscaler and VPA, and fencing are not affected directly; a rejected pod never reaches the scheduling queue, and controllers that only bind, evict or delete pods are affected only through API server load and latency.
 - In projects whose ClusterResourceGrantPolicy sets a default StorageClass different from the cluster default, new PersistentVolumeClaims without a class get the project default instead of the cluster default.
 - Pods using zVirt CSI volumes could hang in Terminating or Completed forever - the driver reported a successful unmount while the mount point stayed alive, and kubelet waited indefinitely during pod cleanup. The driver now detects a stale mount entry and returns an error so kubelet can retry.
 - ProjectQuota objects can no longer be created by hand, and the controller is the only writer of ProjectQuotaStatus. Setting spec.quota of a Project needs the update verb on projects/quota in the deckhouse.io group instead of write access to projectquotas; the manage_quotas capability and the ClusterAdmin role grant it. Automatic legacy ProjectQuota objects are retired; manually created legacy objects are not migrated.
 - Remove spec.mainNetwork from all VCDInstanceClasses and source manifests before updating to 1.79. Update external consumers of this field. VM networks remain unchanged.
 - The descheduler module is now delivered as an external module. A Deckhouse update is allowed only when the module is downloaded from a module source. During the update, the descheduler Pods are restarted once; the Descheduler resources and the module settings are kept.
 - The kube-apiserver restarts on control plane nodes during the update.
 - The local-path-provisioner module is now delivered as an external module. A Deckhouse update is allowed only when the module is available from a module source. During the update, the local-path-provisioner Pods are restarted; StorageClasses and PersistentVolumes are kept.
 - The vertical-pod-autoscaler module is now delivered as an external module. A Deckhouse update is allowed only when the module is available from a module source. During the update, the vertical-pod-autoscaler Pods are restarted once; VerticalPodAutoscaler objects are kept.
 - To keep following a dev image, set packages.deckhouse.io/dev-mode to "true" and move the tag from packages.deckhouse.io/dev-tag to spec.packageVersion. The old dev-tag and dev-digest annotations are ignored.
 - Updating the static API proxy Pod can interrupt its local endpoint for approximately 12 seconds. If the interruption exceeds the remaining leader lease renewal window, kube-scheduler or kube-controller-manager may trigger a leader election.
 - Upgrade through a 1.78 patch containing the guard. Updates to 1.79 remain blocked until spec.mainNetwork is removed from every VCDInstanceClass.
 - kube-apiserver, kube-controller-manager and kube-scheduler on master nodes and kubelet on all nodes restart in all editions.

## Features


 - **[admission-policy-engine]** Accept optional Russian justifications in the `SecurityPolicyException` API.
 - **[admission-policy-engine]** Deny images deployment based on SBOM content
 - **[admission-policy-engine]** Report PSS Restricted violations in system namespaces and verify Gatekeeper audit coverage.
 - **[admission-policy-engine]** Warn operators about module updates and workload migrations required for system namespace PSS Restricted before Deckhouse Platform 1.80.
 - **[candi]** Kubelet now limits each pod to 32768 PIDs shared across all its containers.
    Existing per-container limits still apply. Before upgrading, check the peak number of threads across all containers in each pod, including sidecars. Once the pod reaches the limit, attempts to create processes or threads fail with EAGAIN.
    The upgrade restarts kubelet on all nodes. Running pods, including static control plane pods, retain their previous limit until recreated.
 - **[cloud-provider-dynamix]** Support selecting a storage endpoint and pool for Dynamix node disks and persistent volumes.
 - **[cloud-provider-vcd]** Builds capcd, CCM and CSI from Flant-maintained forks with VCD API negotiation capped at 38.1; adds UDP LoadBalancer support, client-IP preservation via the vcd.cpi.flant.com/preserve-client-ip annotation with NSX-T firewall groups, batched cloud-init VM configuration to reduce VCD API contention during scale-out, and VCDInstanceClass.spec.additionalNetworks for attaching extra org VDC networks (changing it recreates CloudEphemeral nodes).
 - **[cni-cilium]** Added an upgrade check and the `CNICiliumPolicyWithRemovedL7RulesFound` alert to block upgrading to Cilium 1.20 while policies use removed Kafka or proxylib L7 rules (`rules.kafka`, `rules.l7proto`, `rules.l7`).
 - **[cni-cilium]** NetworkPeering now supports IPAM for Main network.
 - **[control-plane-manager]** Audit Deckhouse Group changes and UserOperation creation at Metadata level when no earlier audit rule matches.
 - **[control-plane-manager]** Audit platform releases and changes to module overrides, log delivery, and security event configuration.
 - **[control-plane-manager]** Enable compact pre-compressed /openapi/v2 caching in kube-apiserver in EE editions to reduce memory usage, with the D8DisableOpenAPIV2CompactCache feature gate to opt out.
    kube-apiserver, kube-controller-manager and kube-scheduler on master nodes and kubelet on all nodes restart in all editions.
 - **[control-plane-manager]** The d8-cluster-kubernetes ConfigMap now exports the feature gates catalog (available by component, deprecated, forbidden, and future deprecation versions) for the target Kubernetes version.
 - **[control-plane-manager]** kube-apiserver 1.35+ in EE, FE and CSE keeps watch cache objects as encoded bytes compressed with S2 and answers LIST and WATCH from them without decoding; `D8DisableBlobWatchCache` turns it off.
    Control plane components and kube-proxy will be restarted in all editions.
 - **[control-plane-manager]** kube-apiserver compresses object values in etcd with zstd in EE, FE and CSE; the `D8DisableStorageCompression` feature gate turns it off.
    kube-apiserver, kube-controller-manager and kube-scheduler on master nodes and kubelet on all nodes restart in all editions.
 - **[control-plane-manager]** kube-apiserver reads zstd-compressed values from etcd; it still writes uncompressed values.
    kube-apiserver restarts on all master nodes.
 - **[control-plane-manager]** kube-apiserver runs with the `CBORServingAndStorage` feature gate: custom resources are stored in etcd in CBOR and served in CBOR to clients that request it.
    kube-apiserver will be restarted. Custom resources are written to etcd in CBOR on their next update, tools that read etcd directly get CBOR.
 - **[deckhouse-controller]** Automatically negotiate CBOR for dynamic Kubernetes API traffic and fall back to JSON when needed.
 - **[deckhouse-controller]** Module dev mode follows image tags without a published package version and reports registry errors in Module status.
    To keep following a dev image, set packages.deckhouse.io/dev-mode to "true" and move the tag from packages.deckhouse.io/dev-tag to spec.packageVersion. The old dev-tag and dev-digest annotations are ignored.
 - **[deckhouse]** Add the `enableProtectedControllerAPI` setting to serve controller metrics, API and profiling only over HTTPS with Kubernetes RBAC checks; disabled by default.
 - **[deckhouse]** Added Module v2 alerts for blocked updates, unhealthy workloads, stalled hook queues, configuration errors, and package delivery failures.
 - **[deckhouse]** Editing the settings of an Application or a Module whose automatic update is pending warns when the settings would block that update.
 - **[deckhouse]** In FE, the `flant` PackageRepository is created when Module v2 is enabled, so the modules of the `flant` source are available with Module v2.
 - **[deckhouse]** Serve the protected controller API directly over HTTPS on port 4222 and the classic debug API on port 9652.
    Deckhouse Pods restart. Before updating a cluster with controller API protection enabled, update clients to support the native paths and allow access to the new ports.
 - **[deckhouse]** The `d8peer-` object name prefix is reserved for the peering module.
 - **[deckhouse]** The experimental Module v2 mode is enabled with the `moduleV2Enabled` global parameter instead of the `enableModuleV2` parameter of the `deckhouse` module.
 - **[deckhouse]** Users can change `spec.scanInterval` of the PackageRepository resources created by Deckhouse, as they can for ModuleSource.
 - **[deckhouse]** With Module v2 enabled, modules update automatically up to the version of their release channel, following `spec.update` of the Module or the update settings of the `deckhouse` module.
    With `enableModuleV2`, a module without `spec.update` follows the update mode of the `deckhouse` module (`AutoPatch` by default) and starts installing newer patch versions of its release channel. To keep a module on its version, set `spec.update.mode` to `Manual` in the Module.
 - **[deckhouse]** With Module v2 enabled, the module's admission webhooks and policies check the `Module` resource instead of `ModuleConfig` and `ModuleUpdatePolicy`, and its alerts refer to `Module`.
 - **[dhctl]** Support bootstrapping multiple classic static master nodes in a single `dhctl bootstrap` run without CAPS.
 - **[docs]** Added a download endpoint for the Deckhouse Commander terraform provider supporting trdl and version-specific archives.
 - **[metallb]** Add project grants for MetalLB L2 classes and explicitly named BGP address pools.
    All classes and pools are available by default. Existing projects do not need grants before upgrading.
    A Service waiting for its default L2 class binds automatically once access is granted. Revoking access preserves existing bindings and IP addresses.
    Automatic BGP address allocation and requests for a specific IP continue to follow MetalLB allocation rules.
 - **[multitenancy-manager]** A `catalogFields` value of a GrantableClusterResourceDefinition can now be up to 1024 bytes long (was 512 bytes).
 - **[multitenancy-manager]** A project records who created it and who last changed it in the projects.deckhouse.io/created-by and projects.deckhouse.io/last-modified-by annotations.
 - **[multitenancy-manager]** AvailableClusterResource carries the API group and kind of the granted resource in status and labels; an alert fires on a GrantableClusterResourceReference that does not resolve to a definition.
 - **[multitenancy-manager]** Cluster administrators can create GrantableClusterResourceDefinition and GrantableClusterResourceReference objects to restrict per project the cluster-wide resources of separately installed software, such as third-party operators.
 - **[multitenancy-manager]** IngressClass is registered in cluster-resource grants, so a ClusterResourceGrantPolicy can restrict which IngressClasses a project may use in `spec.ingressClassName` and the `kubernetes.io/ingress.class` annotation.
 - **[multitenancy-manager]** PriorityClass is registered in cluster-resource grants, projects can no longer assign themselves the priority classes reserved for the platform, and production-high and deployment-machinery need an explicit grant.
    In project namespaces, the grant webhooks now check the priority class of Pods, PodTemplates and the pod templates of ReplicationController, Deployment, StatefulSet, DaemonSet, ReplicaSet, Job and CronJob.
    - Project users can no longer create these objects with system-node-critical, system-cluster-critical, cluster-medium, cluster-low or standby, and no ClusterResourceGrantPolicy can allow these classes. In project namespaces, only members of the system:masters and system:nodes groups and the service accounts of d8-system, kube-system and d8-user-authz can still use them. Every namespace outside a project is adopted into one, so this also applies to infrastructure that an administrator installs into a namespace of their own: objects with these classes created by a cluster administrator signed in through Dex, by GitOps tools or by third-party operators (for example, CSI or CNI agents with system-node-critical) are rejected, and there is no way to allow them.
    - production-high and deployment-machinery are now unavailable to projects by default. A new object with one of them is rejected unless a ClusterResourceGrantPolicy lists the class in allowed. To grant it without narrowing the other classes, set `allowed: [production-high]` together with `availabilityDefault: All` in the policy entry for `priorityclasses` (see "Granting a reserved resource" in the module documentation). production-medium, production-low, staging and develop stay available.
    - The classes that stay available are still above cluster-low: a project with production-medium, production-low or staging can preempt the platform components that run with cluster-low (for example, Dex, descheduler, the cert-manager controller, the Istio operator and Kiali, and the etcd backup CronJob) and the pods of other projects. This is accepted; if it is not acceptable for a cluster, narrow the classes available to projects with a ClusterResourceGrantPolicy, for example `allowed: [develop]`. Classes added by the administrator or by third-party charts are available whatever their priority; close high ones with `denied` in a policy for all projects.
    - Existing objects keep working: an update that keeps the class is allowed, and the pods that kube-controller-manager creates for existing workloads are not checked. Re-creating an object (delete and apply, `kubectl replace --force`) is a create and is checked; a replace without deletion (Helm --force, `kubectl replace`, GitOps replace) is an update and keeps the class. Before updating, check the manifests applied to project namespaces (Helm charts, GitOps) for these classes.
    - A pod created without a priority class gets the cluster default class (develop). If a policy makes develop unavailable to a project, such pods are rejected, including pods created by module controllers.
    - While multitenancy-manager is unavailable, the API server rejects CREATE and UPDATE of Pods, ReplicationControllers, PodTemplates, Deployments, StatefulSets, DaemonSets, ReplicaSets, Jobs and CronJobs in project namespaces (failurePolicy: Fail), so such workloads cannot be created or changed until it is back. This includes updates by controllers, such as label, annotation or finalizer patches of pods and workloads, among them controllers of Deckhouse modules running outside d8-system. If its endpoint hangs, a request waits up to 10 seconds in each of the two webhooks (mutating and validating, timeoutSeconds: 10), which can raise API server latency. This is the price of isolation. The webhooks skip kube-controller-manager (it writes as kube-system service accounts), so existing replicas are still re-created, and they skip the system:masters and system:nodes groups and the service accounts of d8-system, kube-system and d8-user-authz. Subresources and DELETE are not intercepted, so pod binding by kube-scheduler and scheduler extenders, evictions by the descheduler, Cluster Autoscaler and VPA, and fencing are not affected directly; a rejected pod never reaches the scheduling queue, and controllers that only bind, evict or delete pods are affected only through API server load and latency.
 - **[multitenancy-manager]** Projects now show the Deleting state during cleanup and report deletion errors in status.conditions.
 - **[multitenancy-manager]** RuntimeClass is registered as a grantable cluster resource, so ClusterResourceGrantPolicy can restrict which RuntimeClasses projects use in pods and workloads.
 - **[multitenancy-manager]** The ProjectQuota kind is renamed to ProjectQuotaStatus and becomes read-only; the project quota is set in Project.spec.quota only.
    ProjectQuota objects can no longer be created by hand, and the controller is the only writer of ProjectQuotaStatus. Setting spec.quota of a Project needs the update verb on projects/quota in the deckhouse.io group instead of write access to projectquotas; the manage_quotas capability and the ClusterAdmin role grant it. Automatic legacy ProjectQuota objects are retired; manually created legacy objects are not migrated.
 - **[multitenancy-manager]** `defaultFrom` picks the cluster default as Kubernetes does: only the exact value `true`, the newest of several marked objects, and also the annotations in the new `additionalAnnotationKeys`; the `DefaultFromResolved` condition shows the result.
 - **[node-manager]** Add the `NodeGroupUsesDeprecatedMCMEngine` alert for NodeGroups that are still managed by Machine Controller Manager and have to be recreated on CAPI.
 - **[node-manager]** Added the `containerdIntegrityEnabled` setting to turn on containerd integrity control on `ContainerdV2` nodes in EE.
 - **[node-manager]** Bump Deckhouse Engine to v0.1.22 and nodelet to v0.1.26; remove `spec.network.hostname` from NodeConfig.
 - **[node-manager]** Bump Deckhouse Engine to v0.1.23 (kernel v6.12.118-lvc36-signed, initramfs v0.1.13) and nodelet to v0.1.27; mark `spec.kubelet.bootstrapToken` as sensitive in NodeConfig CRD.
    Callers without access to nodeconfigs/sensitive now receive <omitted> instead of spec.kubelet.bootstrapToken.
 - **[node-manager]** Bump Deckhouse Engine to v0.1.24 with writable `/etc/nvme` for NVMe over Fabrics.
 - **[node-manager]** Removed the built-in GPU support; GPU nodes are now served only by the `gpu` module.
    A NodeGroup with `spec.gpu` gets GPU only when the `gpu` module (EE, FE) is enabled. With the module disabled, node-manager no longer deploys the NVIDIA components and no longer configures containerd for GPU, so Pods requesting `nvidia.com/gpu` are not scheduled on such nodes. Enable the `gpu` module before the update. If the module is disabled, containerd restarts once on the nodes of NodeGroups with `spec.gpu`.
 - **[node-manager]** Support manually provisioned Deckhouse Engine nodes in CloudStatic node groups.
 - **[node-manager]** The `NodeGroupUsesDeprecatedInCoreGPU` alert is replaced with `NodeGroupGPUModuleDisabled`.
    Silences and alert routes that match the old alert name no longer apply.
 - **[pkg]** The `kube-rbac-auth` Go module authenticates clients by certificate, as `--client-ca-file` of kube-rbac-proxy does.
 - **[pkg]** The `kube-rbac-auth` Go module checks access per route with `Middleware.Require` and builds the TLS configuration of an application-owned listener with `NewTLSConfig`.
 - **[pkg]** The `kube-rbac-auth` Go module exposes metrics of its checks and accepts the `pkg/log` logger.
 - **[registry]** A RegistryUpstream is accepted only after its upstream host answers as a container registry and accepts the credentials; a host with a scheme or a path is refused by the API server.
    A RegistryUpstream created or changed after the update routes nowhere until node-manager checks its `spec.upstream.host`, and stays rejected with the `Unreachable` or `AuthFailed` reason while the host does not answer or refuses the credentials. Objects accepted before the update are not checked again.
 - **[registry]** Added the `RegistryMirror` resource, which makes a group of nodes pull the image set by digest from a registry near them, falling back to the in-cluster cache or the upstream.
    The registry-controller and the registry agent on every node are restarted.
 - **[registry]** On FE, ModuleSource `flant` is read from the registry cache in `Managed` mode, including air-gapped clusters.
 - **[registry]** The `User` and `ClusterAdmin` access levels of the basic role model get access to the registry module resources, matching its RBACv2 capabilities.
 - **[registry]** The publication endpoint that `d8 mirror push` writes through is also published through Gateway API when the `alb` module provides a Gateway.
    The `registry-push` Ingress follows the global `modules.ingress.enabled` setting and is not created when it is `false`.
 - **[user-authn]** A change of a DexAuthenticator reaches the shared dex-authenticator within seconds instead of up to a minute and more.
    The pods of the shared dex-authenticator instances restart one at a time.
 - **[user-authn]** Add security events for Dex authentication, account lockouts, password changes, TOTP failures and refresh-token misuse.
 - **[user-authn]** Dex logs a warning when a sign-in gets no refresh token from the provider, and an OIDC DexProvider whose scopes have no offline_access gets a warning on create and update.
 - **[user-authn]** DexAuthenticator gets `requiredPermission` and `requiredAccess`: access to the applications by a Kubernetes permission and by access to namespaces or projects.
 - **[user-authn]** DexAuthenticator objects are served by two shared dex-authenticator instances in `d8-user-authn`: no pods and no secrets of the authenticator are left in the namespaces of applications.
    All DexAuthenticator pods are removed. After an update from a version whose Dex client of a DexAuthenticator has the ID `<name>-<namespace>-dex-authenticator`, the users of every DexAuthenticator, the ones in `d8-*` namespaces included, sign in once more; otherwise the users of DexAuthenticator objects outside `d8-*` namespaces do. The fields `highAvailability`, `resources`, `nodeSelector`, `tolerations` and `podMetadata` of DexAuthenticator have no effect.
 - **[user-authn]** Set `spec.identity.issuerNames: Trusted` to preserve the names of a trusted token issuer.
 - **[user-authn]** The UserIdentity of a user of an existing provider is deleted after `retention.inactiveUserIdentities` (180 days by default) without sign-ins once the user's refresh tokens have expired.
 - **[user-authn]** The controller keeps a connectivity check (DexProviderCheck) for every enabled DexProvider and every TokenExchangeProvider, without waiting for the web UI to create it.
 - **[user-authn]** The new User field requirePasswordChangeOnFirstLogin makes the user change the initial password at the first sign-in.
 - **[user-authn]** UserOperation ResetPassword can keep the new password without a forced change at the next sign-in: set resetPassword.requirePasswordChange to false.
 - **[user-authz]** Allow ServiceAccounts to assign roles through scoped ClusterAuthorizationRules using Kubernetes bind permissions.
    Before upgrading, check the permissions of ServiceAccounts that create or update AuthorizationRules. They need `bind` permission in the rule namespace for every ClusterRole the rule grants. ServiceAccounts that change `spec.roleRef.name` in a project role binding need `bind` permission on both the previous and the new ClusterRole. For a ProjectRoleBinding, the permission is checked in the project's main namespace. For a ClusterProjectRoleBinding, it is checked at cluster scope.
 - **[user-authz]** With Module v2 enabled, the RBACv2 roles of modules grant access to the module's `Module` instead of its `ModuleConfig`.

## Fixes


 - **[admission-policy-engine]** Fixed CVE-2026-128085 in `go.opentelemetry.io/otel/sdk`, CVE-2026-128085 in `go.opentelemetry.io/otel/trace` and GO-2026-5932 in `golang.org/x/crypto`.
 - **[admission-policy-engine]** Fixed CVE-2026-97044 and CVE-2026-97047 in `golang.org/x/net`.
 - **[admission-policy-engine]** Update Ratify to 1.4.9 to pick up upstream dependency security fixes.
 - **[candi]** A joining node finds registry-packages-proxy through the cluster when the proxy has moved since its bootstrap script was rendered, so the installation no longer hangs waiting for the node.
 - **[candi]** Added a filter for available k8s in get_oss_version_by_id
 - **[candi]** Containerd drop-ins of the `gpu` module no longer mark a node with `node.deckhouse.io/containerd-config=custom`, so they do not block a CRI change.
 - **[candi]** Fix containerd and kubelet startup during node bootstrap on Astra Linux with mandatory integrity control enabled.
    On Astra Linux nodes, bashible restarts Deckhouse-managed containerd and kubelet when it first applies the integrity labels.
 - **[candi]** Fix kubelet and containerd startup failures caused by low-integrity systemd drop-in files on Astra Linux SE 1.8.7 and later with mandatory integrity control enabled.
    Bashible schedules kubelet or containerd for restart when it installs, replaces, or removes the corresponding integrity drop-in.
 - **[candi]** Kubernetes is updated to 1.35.12, 1.36.8 and 1.37.4, and 1.33 and 1.34 are patched, to fix CVE-2026-124275 in kube-apiserver and CVE-2026-126533 in kube-controller-manager.
    Control plane components restart on all master nodes, and kubelet restarts on all nodes.
 - **[candi]** Preserve containerd and kubelet integrity labels when upgrading Astra Linux SE from 1.8.7 to a later version.
 - **[candi]** Prevent audit rule load errors from blocking static node bootstrap.
 - **[candi]** Restore node bootstrap on Astra Linux SE 1.8.3 and 1.8.5 with mandatory integrity control enabled.
    On affected nodes, Bashible restarts containerd and kubelet after removing the service overrides.
 - **[cert-manager]** Update cert-manager to 1.21.3 to fix repeated ACME renewals and enforce certificate ownership of private key Secrets.
 - **[cert-manager]** Validate IngressClass grants when saving an Issuer with ACME HTTP-01 solvers.
    If a new or recreated Issuer references a restricted IngressClass, choose a class available to the project. Existing unchanged references remain valid on update.
 - **[cloud-provider-aws]** AWS spot nodes stuck in `Ready,SchedulingDisabled` after a `REBALANCE_RECOMMENDATION` from AWS are now drained and replaced, matching the `spot-itn` path
 - **[cloud-provider-aws]** Preserve provider-managed VolumeSnapshotClasses when disabling snapshot-controller after migrating to storage-foundation.
 - **[cloud-provider-azure]** Disable the node-ipam controller in the cloud-controller-manager to prevent duplicate pod CIDRs and conflicting routes.
 - **[cloud-provider-azure]** Preserve provider-managed VolumeSnapshotClasses when disabling snapshot-controller after migrating to storage-foundation.
 - **[cloud-provider-azure]** Prevent Terraform drift for the Azure VM platform update setting
 - **[cloud-provider-gcp]** GCP cluster deletion no longer fails on leftover CCM firewall rules
 - **[cloud-provider-gcp]** Preserve provider-managed VolumeSnapshotClasses when disabling snapshot-controller after migrating to storage-foundation.
 - **[cloud-provider-openstack]** Fix OpenStackCluster rendering when network lists are missing or empty
 - **[cloud-provider-openstack]** Preserve provider-managed VolumeSnapshotClasses when disabling snapshot-controller after migrating to storage-foundation.
 - **[cloud-provider-openstack]** Removes the CAPO validating webhook entry for OpenStackCluster so node-manager no longer deadlocks when the OpenStackCluster spec is re-rendered (master join/replacement, upgrades).
 - **[cloud-provider-openstack]** fix cinder-csi self-deadlock on re-auth after token expiry
 - **[cloud-provider-openstack]** look up the kubernetes-data device via a stable `/dev/disk/by-id/*<volume-id-prefix>*` glob so a `vdX` reorder at master bootstrap no longer trips the bashible fallback that could reformat the OpenStack config-drive
 - **[cloud-provider-vcd]** Power the VM back on if changing its sizing policy fails after the VM was powered off.
 - **[cloud-provider-vcd]** Remove the unused VCDInstanceClass spec.mainNetwork field.
    Remove spec.mainNetwork from all VCDInstanceClasses and source manifests before updating to 1.79. Update external consumers of this field. VM networks remain unchanged.
 - **[cloud-provider-vcd]** Require VCDInstanceClass mainNetwork cleanup before upgrading.
    Upgrade through a 1.78 patch containing the guard. Updates to 1.79 remain blocked until spec.mainNetwork is removed from every VCDInstanceClass.
 - **[cloud-provider-vcd]** Restores legacy cloud discovery and infrastructure reconciliation on VMware Cloud Director 10.3 by pinning govcd v2.21.0.
 - **[cloud-provider-vcd]** Stop detaching CSI disks from VCD master VMs during converge
 - **[cloud-provider-vcd]** optimize VM cache refresh and avoid blocking cache reads
 - **[cloud-provider-vcd]** preserve VM not-found errors to allow orphaned Node cleanup
 - **[cloud-provider-vsphere]** Fixed cyclic reuse of mainNetworkIPAddresses
    Existing vSphere clusters with fewer static IP addresses than replicas in a node group will be unable to converge or be destroyed until the configuration is corrected.
 - **[cloud-provider-vsphere]** Preserve provider-managed VolumeSnapshotClasses when disabling snapshot-controller after migrating to storage-foundation.
 - **[cloud-provider-vsphere]** fix NodeGroup teardown hang caused by premature deletion of an override VSphereDeploymentZone while a CAPI Machine still references it
 - **[cloud-provider-yandex]** quote label values in generated MachineClass manifests
 - **[cloud-provider-zvirt]** Fixes csi-driver startup crash "TLS not configured" when insecure is false and no caBundle is set (fallback to the system CA pool), fixes volume resize finalizing without node filesystem expansion when ControllerExpandVolume is retried, and allows the first ModuleConfig v2 enable on a running cluster without manual namespace creation via dhctl.
 - **[cloud-provider-zvirt]** zVirt CSI driver NodeUnpublishVolume now verifies that the unmount actually succeeded
    Pods using zVirt CSI volumes could hang in Terminating or Completed forever - the driver reported a successful unmount while the mount point stayed alive, and kubelet waited indefinitely during pod cleanup. The driver now detects a stale mount entry and returns an error so kubelet can retry.
 - **[cni-cilium]** Fixed a loss of cross-node connectivity caused by Cilium restoring stale internal IP addresses after a node was recreated with a different Pod CIDR.
    Cilium agents will restart. Nodes that need a new router IP may briefly lose connectivity while Cilium regenerates endpoints.
 - **[cni-cilium]** Fixed kernel version parsing for distribution suffixes. Upgrades requiring Linux 5.10 or later now wait until Deckhouse can determine the minimum kernel version across nodes.
 - **[cni-cilium]** Fixed packet loss caused by Cilium overwriting the MTU of interfaces managed by other network plugins.
    Cilium agents restart during the update. Cilium skips MTU updates for
    existing unmarked pod interfaces until their pod sandboxes are recreated.
 - **[cni-cilium]** Restore Cilium agent startup on nodes running Kaspersky Endpoint Security for Linux.
 - **[common]** A PVC that clones another PVC is now provisioned even if the source PVC is deleted after provisioning of a clone has started, instead of staying `Pending` with the source stuck in `Terminating`.
    CSI controller Pods of the storage modules that use the common csi-provisioner image restart.
 - **[common]** Fixed CVE-2026-78659, CVE-2026-78660, CVE-2026-78661, CVE-2026-78663, CVE-2026-78669, CVE-2026-97032 and CVE-2026-97045 in `golang.org/x/net`.
 - **[common]** Fixed CVE-2026-97044 and CVE-2026-97047 in `golang.org/x/net`.
 - **[control-plane-manager]** Fix skipped etcd backups on small disks with large backend quotas.
 - **[control-plane-manager]** In clusters with two or more masters, kube-apiserver now spreads HTTP/2 clients across instances with `--goaway-chance=0.001`.
 - **[control-plane-manager]** Kubernetes API clients now receive a warning when a custom resource response contains masked sensitive fields, including during server-side dry-run.
    The kube-apiserver restarts on control plane nodes during the update.
 - **[control-plane-manager]** Report unknown fields when clients create or update custom resources using CBOR with Strict or Warn field validation.
    The kube-apiserver restarts when its image is updated.
 - **[control-plane-manager]** Unblock control plane updates when managed certificates or kubeconfig files are missing.
 - **[control-plane-manager]** Update google.golang.org/grpc to v1.85.0 in Kubernetes 1.33-1.37 to prevent a kubelet-to-containerd gRPC deadlock under heavy concurrent API load.
    Control plane components (kube-apiserver, kube-controller-manager, kube-scheduler), kube-proxy, and kubelet will be restarted.
 - **[deckhouse-controller]** Applications take the update mode and update windows only from their own `spec.update`, and update notifications only from the `deckhouse` module settings.
    An application without `spec.update` is updated in the `Manual` mode, so a change of `spec.packageVersion` applies at once, without the update windows and notifications of the `deckhouse` module. The `spec.update.blockOnAlerts` field is removed from Application.
 - **[deckhouse-controller]** Disable confirmation for modules and deletion confirmation for applications now follow the active revision.
 - **[deckhouse-controller]** Fixed Commander cluster synchronization after upgrading to DKP 1.78 when a template omits the default node subnet prefix or cluster domain.
 - **[deckhouse-controller]** Module release alerts no longer resolve and fire again while nothing changes for the release.
 - **[deckhouse-controller]** PackageRepository now rejects an empty scanInterval. Omit the field to use the default six-hour interval.
 - **[deckhouse-controller]** Reduced registry traffic during module scans and Deckhouse release checks by reusing metadata for unchanged release channels.
 - **[deckhouse-controller]** Releases of a still-embedded module no longer raise manual approval alerts once the module has a deployed release.
 - **[deckhouse-controller]** Show Disabled for Module v2 modules that are switched off and have no installed release.
 - **[deckhouse-controller]** The DeckhouseReleaseIsBlocked alert now resolves when the affected release is suspended.
 - **[deckhouse]** A module enabled through ModuleConfig gets its releases right away instead of waiting for the next ModuleSource scan.
 - **[deckhouse]** Added global hook to sync ingress and gateway api settings.
 - **[deckhouse]** Application autoscaling and maintenance alerts identify the correct namespace and keep same-named applications separate.
    Custom queries for application autoscaling and maintenance metrics must use application_namespace instead of namespace or exported_namespace to identify the application namespace.
 - **[deckhouse]** Default gateway override is fixed.
 - **[deckhouse]** Default ingress class and gateway overrides are fixed.
 - **[deckhouse]** Explicitly disabled V2 modules now report Disabled instead of candidate preparation or dependency errors after a Deckhouse restart.
 - **[deckhouse]** Fix OpenTelemetry attribute length limits in the Deckhouse controller and webhook handler and update d8 to v0.34.13 with patched Docker and OpenTelemetry dependencies.
    The Deckhouse controller and webhook-handler pods restart during the update.
 - **[deckhouse]** Fixed network loss after CNI migration cleanup and migration stalls caused by VPA evictions.
 - **[deckhouse]** Keep admission webhooks available while Deckhouse v2 retries restoring installed packages.
 - **[deckhouse]** Keep the CNI configuration source priority annotation on Secret kube-system/d8-cni-configuration owned by the deckhouse-hook field manager, so nelm no longer prunes it on cloud-provider converges
 - **[deckhouse]** Module release alerts keep firing through a missed or failed scrape and resolve up to four scrape intervals after the release is approved or deleted.
 - **[deckhouse]** Reduce duplicate notifications for module releases awaiting manual approval.
    Review notification routes and silences that match ModuleReleaseIsWaitingManualApproval or depend on the previous per-release labels or severity levels of ModuleReleaseIsOutdated.
 - **[deckhouse]** Restore default support for upgrading external Module v2 packages from 0.x to 1.x.
 - **[deckhouse]** Restore versioned Module and Application settings using the saved schema version and preserve immutable Application fields across schema changes.
 - **[deckhouse]** Restored ready-to-run approval commands and added the total number of pending releases to the ModuleReleaseIsWaitingManualApproval alert.
 - **[deckhouse]** Restored the `ModuleReleaseIsWaitingManualApproval` alert name for Module v1 releases awaiting manual approval.
    Update any alert routes, silences, and dashboards that use `ModuleReleaseIsOutdated` to track pending approvals.
 - **[deckhouse]** Review and approve pending module releases from a single cluster-wide alert.
 - **[deckhouse]** The Application webhook checks the `x-deckhouse-validations` transition rules of the settings, so changing the version and the settings in one edit no longer bypasses them.
 - **[deckhouse]** The `mc-update-windows.deckhouse.io` policy no longer refuses a `deckhouse` ModuleConfig without `spec.settings`.
 - **[deckhouse]** The `publicDomainTemplate` check refuses a new template that matches a cluster domain alias and no longer blocks changes of other `global` settings because of a stored template.
 - **[deckhouse]** The d8 CLI, Deckhouse controller and webhook handler use patched compression, YAML and networking dependencies.
    Deckhouse and webhook-handler pods restart during the upgrade.
 - **[deckhouse]** With Module v2 enabled, module hooks see their ModuleConfig settings again, so settings such as `cni-cilium` `tunnelMode` apply.
 - **[deckhouse]** sync openapi in cse
 - **[dhctl]** An external cloud provider module now requires a ModuleConfig that is not disabled, and dhctl no longer adds an empty `spec.settings` to it.
 - **[dhctl]** An interrupted bootstrap can be resumed by running the same command again, including a bootstrap from a bundle in an air-gapped environment.
 - **[dhctl]** Bump lib-connection to v0.18.5 (fix kubectl proxy port detection over Go SSH, drop direct govalue dependency, and fix CVEs in golang.org/x/net and golang.org/x/crypto).
 - **[dhctl]** Clarify NodeGroup error reporting in cluster bootstrap logs.
 - **[dhctl]** Delete `alb` instance custom resources before `LoadBalancer` Services during `dhctl destroy` so `gateway-controller` does not recreate them and time out service cleanup.
 - **[dhctl]** Destroy no longer deletes the static CAPI Cluster, which made CAPS wipe masters added from StaticInstances and broke etcd quorum before dhctl cleaned them.
 - **[dhctl]** Fix reading discovered node name and IP during bootstrap and static cluster destroy on nodes with umask 027/077.
 - **[dhctl]** Fix updating an existing NodeUser during converge and persist its credentials before waiting for control-plane nodes.
 - **[dhctl]** Fixed a registry packages proxy tunnel error when resuming bootstrap of a cloud cluster with multiple control-plane nodes.
 - **[dhctl]** Provider bundle errors now show the original error followed by a hint: change the release channel, add a ModuleSource, pin the module image with ModulePullOverride, or add an enabled ModuleConfig.
 - **[dhctl]** Report intermediate progress while deleting Deckhouse resources during cluster destruction.
 - **[dhctl]** Respect --logger-type and stop mixing JSON records with plain UI lines on stdout in dhctl and terraform-manager pods.
 - **[dhctl]** Retry reading RegistryConfig when the Kubernetes API connection closes unexpectedly or is reset.
 - **[dhctl]** Retry requests when Kubernetes admission is temporarily unavailable so dhctl can save infrastructure state after the API recovers.
 - **[dhctl]** The `node-resolve-hostname` preflight check warns instead of stopping the bootstrap when the node cannot resolve its own hostname; it stopped OpenStack installations on images that do not add the hostname to `/etc/hosts`.
 - **[dhctl]** dhctl opens the SSH connection to the cluster's registry storage only when it needs the storage, reaches it with `--ssh-legacy-mode` too, and does so in `terraform check` and in commander converge's check.
 - **[dhctl]** dhctl reads an external cloud provider module from the cluster's own registry storage through the SSH tunnel when the cluster has no upstream registry, so `config edit`, `converge` and `check` work on air-gapped clusters.
 - **[docs]** Documented automatic application updates and version compatibility rules, including their defaults and `upgrade.from`.
 - **[docs]** External module documentation remains available when a page uses the module-include shortcode.
 - **[docs]** List Astra Linux Special Edition 1.8.7 for all editions in the supported OS table.
 - **[docs]** Remove the Bitrix24 chat widget from the Russian and English documentation.
 - **[docs]** Restored missing Deckhouse Platform articles in search results and fixed search indexing for pages with force_searchable set to true.
 - **[documentation]** Module documentation renders on licensed editions in the `Managed` registry mode: docs-builder can read the upstream credentials.
 - **[documentation]** The documentation builder uses Hugo v0.172.3 and patched zstd and Go networking libraries.
    Documentation pods restart during the upgrade.
 - **[global-hooks]** Removed the `applications.update` global parameter; the update settings of an application are set only in its `spec.update`.
    If the `global` ModuleConfig sets `applications.update`, remove the parameter before the update, otherwise the global settings fail validation.
 - **[helm_lib]** Update deckhouse_lib_helm to 1.72.49: online PVC expansion for VCD and registration probes for the CSI node registrar
 - **[istio]** Istio no longer allows disabling peer trust domain validation through `controlPlane.extraEnvs`.
    If `PILOT_SKIP_VALIDATE_TRUST_DOMAIN` is set in `controlPlane.extraEnvs`, remove it before upgrading. If it is set to `"true"`, first verify that each `IstioFederation.spec.trustDomain` matches the remote cluster's domain to avoid interrupting mTLS traffic.
 - **[istio]** Restore upstream sidecar injector defaults (HTTP probe rewriting under STRICT mTLS, default istio-proxy resources, and istio-config-analyzer compatibility) for operator-free Istio revisions (v1x27, v1x29).
 - **[kube-proxy]** Keep kube-proxy pods admissible under Restricted pod security enforcement.
 - **[kube-proxy]** Rebuilt kube-proxy with the CBOR fixes.
    kube-proxy pods will be restarted.
 - **[multitenancy-manager]** A PersistentVolumeClaim created without a StorageClass gets the project default even when the cluster default StorageClass is available to the project, and `storageClassName: ""` is no longer replaced.
    In projects whose ClusterResourceGrantPolicy sets a default StorageClass different from the cluster default, new PersistentVolumeClaims without a class get the project default instead of the cluster default.
 - **[multitenancy-manager]** A PersistentVolumeClaim with the `volume.beta.kubernetes.io/storage-class` annotation is checked by the class in the annotation, which Kubernetes uses instead of `spec.storageClassName`, so a project user cannot get a volume in a class the project may not use.
 - **[multitenancy-manager]** A change a user makes to a project no longer waits behind the upgrades of all the projects of a template that was changed. After a leader change, the controller prioritizes projects being deleted. A high-priority retry runs ahead of queued template upgrades once its backoff expires. The controller skips client-side OpenAPI validation during Helm installs and upgrades of project releases. When the API server throttles Helm requests, the controller reduces both the request rate and the burst size.
 - **[multitenancy-manager]** A namespace that keeps the label of a project that is gone gets the projects.deckhouse.io/orphaned label, kept when the controller marked the main namespace as kept and lost otherwise, and whoever may delete or update it can delete it or take the project label off to make it a project of its own. The new D8ProjectNamespaceLost alert reports a lost namespace. After an update, this alert can also fire if an earlier Deckhouse Platform version kept the namespace when deleting the Project without marking it as kept. A namespace marked as kept retains its orphaned label while its Project is being deleted, preventing a false D8ProjectNamespaceLost alert.
 - **[multitenancy-manager]** A project being deleted no longer waits indefinitely for a namespace that is finalized but still there, and issues its deletes once instead of on every check of its namespace.
 - **[multitenancy-manager]** A project namespace whose `d8-project-quota` kube-controller-manager has not calculated for 5 minutes accepts objects without the quota until it is calculated, and the `D8ProjectQuotaNotCalculated` alert fires.
 - **[multitenancy-manager]** A project no longer stays in Terminating indefinitely when its namespace is created again under the same name while the project is being deleted, and the new namespace becomes a project of its own. The rollback of an interrupted first install of a project no longer deletes its namespace, and only the project template, not a label on the live namespace, keeps the namespace when the project is deleted. If the controller cannot determine which namespaces to keep because the project template is missing or fails to render, it completes Project deletion. It preserves the objects of the project’s Helm release, including network policies and resource quotas, in the main namespace and in each additional namespace retained for that project.
    Check the NamespaceKept event and the workloads in each retained namespace. With orphaned namespace handling, a user with the required permissions can delete a namespace marked `projects.deckhouse.io/orphaned: kept` or release it from project management. If the namespace still has the project label and admission refuses deletion, contact the cluster administrator.
 - **[multitenancy-manager]** A project that the previous version managed through its namespace is managed through the Project only: the template parameters set on the namespace go into the project once, and the projects.deckhouse.io/managed-through-namespace label and the projects.deckhouse.io/adopted-generation annotation are removed.
    Before updating from 1.78.5, list the projects still managed through their namespaces with `d8 k get projects -l projects.deckhouse.io/managed-through-namespace=true`. Update your GitOps manifests and CI jobs to change project parameters or delete a project through its Project object. Manage additional namespaces through ProjectNamespace objects. On upgrade, the controller imports the last effective namespace parameters for projects still in this mode and removes the mode markers.
 - **[multitenancy-manager]** A project whose Helm install was interrupted by a restart of the controller, or whose install was not fully recorded, is no longer shown as Deployed over an unfinished release: the next reconcile finishes the install without deleting its objects or going to Error, and after a change of leader such projects are reconciled before the others.
 - **[multitenancy-manager]** A project whose template binds a deprecated `d8:use:role:*` role with a plain RoleBinding stays `Deployed`, and the namespace of a project already deployed is no longer held when the project gets a quota.
 - **[multitenancy-manager]** After a restart of the controller, a project, its status and its main namespace are no longer written when nothing in them changed. The lastProbeTime of a project condition now changes only together with the condition.
 - **[multitenancy-manager]** After an upgrade, users can still change project settings and delete projects through their main namespaces. Newly adopted projects use this mode until a user edits the Project spec or adds the first ProjectNamespace.
 - **[multitenancy-manager]** An update of a Project or a project namespace that leaves out or changes a key the module set (d8 k replace, Argo CD with server-side apply, d8 k label) is no longer refused. A mutating webhook puts the key back, and the response warns about it.
 - **[multitenancy-manager]** Check project grants when an object update activates a previously ignored explicit or implicit reference to a cluster resource.
    An update that activates a reference unavailable to the project is rejected. Select an available resource or ask the administrator to grant access before retrying.
 - **[multitenancy-manager]** Creating a ProjectTemplate with `resourcesTemplate` or through `deckhouse.io/v1alpha1` returns a warning instead of a refusal, so GitOps tools and backup restores can recreate such templates until the field is removed.
 - **[multitenancy-manager]** Fixed CVE-2026-116591 in `github.com/klauspost/compress` and CVE-2026-85280 in `github.com/go-openapi/swag/yamlutils`.
 - **[multitenancy-manager]** Fixed CVE-2026-97044 and CVE-2026-97047 in `golang.org/x/net`.
 - **[multitenancy-manager]** If the main namespace belongs to another Helm release, the project controller preserves a `helm.sh/resource-policy: keep` annotation owned by that release or another field manager. It also retains the annotation if its owner cannot be identified. The controller does not add the annotation for a foreign release and removes an existing `keep` only when the ownership records identify the project controller as its sole owner.
 - **[multitenancy-manager]** Keep grant checks and defaulting available when the project controller is down.
    Two additional grant admission replicas run on control plane nodes.
 - **[multitenancy-manager]** New, adopted and changed projects no longer wait behind the upgrades of the other projects, the upgrades of many projects finish faster, and a restart of the controller no longer writes into every project of a template. The multitenancy-manager controller now uses controller-runtime v0.23.3. After the update, project releases rendered from a Helm text with an older post-renderer revision are upgraded once, even if the template and its parameters have not changed. On clusters with many such projects, expect a wave of Helm writes.
 - **[multitenancy-manager]** Only a PersistentVolumeClaim restored from a VolumeSnapshot or cloned from a PersistentVolumeClaim keeps its StorageClass; a claim filled by another data source gets the project default again.
 - **[multitenancy-manager]** Only the controller sets the projects.deckhouse.io/project-namespace, projects.deckhouse.io/namespace-role, projects.deckhouse.io/quota and quota.projects.deckhouse.io/* labels of a namespace, and a main namespace with an unknown value of the quota label is held until the quota of its project is calculated.
 - **[multitenancy-manager]** Recreating a Project with the same name no longer carries over its individual grants. Shared policies still apply when their selectors match.
 - **[multitenancy-manager]** Removed alerts that fire on healthy clusters or on Deckhouse internals, and stopped alerting on objects kept by projects of built-in templates.
    Alerts removed: D8ProjectQuotaNotSupported, MultitenancyManagerProjectNamedLikeAdditionalNamespace, MultitenancyManagerProjectHandoverStuck, D8ProjectQuotaLedgerDrift, D8ProjectQuotaLeaderFlapping, D8ProjectQuotaLedgerSlow, D8ProjectQuotaOvershoot, D8ResourceQuotaAdmissionDegraded. Routes and silences that match these names no longer match anything. MultitenancyManagerProjectKeepsHelmTemplateObjects no longer fires for projects of built-in templates.
 - **[multitenancy-manager]** The D8NamespaceNotAdopted alert no longer fires for a namespace whose project waits for its first reconcile, nor during an update of the module. The alert also covers a Project in the Error state while its namespace still lacks the `projects.deckhouse.io/project` label.
 - **[multitenancy-manager]** The controller reserves the projects.deckhouse.io/released-from-template annotation. Users cannot set it, and Projects with this annotation are protected from user edits and deletion.
    Before upgrading, check Projects for the `projects.deckhouse.io/released-from-template` annotation. Remove it only if you have confirmed it was added by mistake. After the upgrade, regular users cannot remove it. If its origin is unclear, leave it in place and contact support.
 - **[multitenancy-manager]** The finalize and status subresources of a project namespace are checked by the same admission rules as the namespace itself.
 - **[multitenancy-manager]** The main namespace of a project made for an existing namespace, or of a new project, is no longer part of the Helm release of the project; the controller applies its labels and annotations itself, keeps the Helm metadata of the namespace creator. A namespace becomes a project at once. If a namespace outside its project release was created but Helm did not finish restoring its resources, the controller retries the restore. On first install or restore it applies the unmanaged namespace metadata rendered by the template before Helm records the revision. On a namespace owned by another Helm release it preserves that release's keep annotation.
 - **[multitenancy-manager]** The main namespace of every project leaves the Helm release of the project after the update, without being deleted or created again: the controller applies its labels and annotations itself, and removes the Helm ownership metadata it had set for the release.
    A value of app.kubernetes.io/managed-by that an earlier version overwrote on an adopted namespace is not restored. A project made by hand that had already taken its namespace but kept the HelmOwnership condition is reconciled again.
 - **[multitenancy-manager]** The objects of a project release are restored into a main namespace that the controller created right before a restart interrupted it.
 - **[multitenancy-manager]** The project quota takes `requests.loadbalancers` for `services.loadbalancers`, and a key a ResourceQuota does not accept no longer holds the namespaces of the project pending.
 - **[multitenancy-manager]** When you disable `multitenancy-manager`, Deckhouse now attempts to remove the `heritage=multitenancy-manager` label from namespaces. If cleanup is interrupted or an update is rejected, check which namespaces still have the label and remove it manually.
 - **[namespace-configurator]** The namespace-configurator module now applies configured labels and annotations to matching namespaces after multitenancy-manager is disabled, even if they retain the heritage=multitenancy-manager label.
    If `multitenancy-manager` is disabled, existing rules can now overwrite or remove labels and annotations on namespaces that retain `heritage=multitenancy-manager`. Rolling back does not restore previous values. To keep these namespaces excluded, add their names to `excludeNames` in every matching rule before upgrading.
 - **[network-gateway]** Disable privilege escalation for SNAT pods so they pass Restricted pod security enforcement.
 - **[network-policy-engine]** Allow kube-router to enforce NetworkPolicy when system namespaces use the Restricted pod security profile.
 - **[node-local-dns]** Allow node-local DNS and its metrics endpoint to run on the host network under Restricted pod security enforcement.
 - **[node-manager]** Cluster Autoscaler no longer reduces the target size of an MCM node group on a scale-up timeout, preventing this rollback from deleting registered nodes.
    Cluster Autoscaler restarts on Kubernetes 1.36 and 1.37. MCM may continue provisioning VMs after demand subsides, which can increase cloud costs.
 - **[node-manager]** Collect orphaned ownerless NodeConfig objects without a Node after a 20m silence grace period and base rollout maxConcurrent percentage on live Nodes.
 - **[node-manager]** Defer OS image updates on Deckhouse Engine nodes until bootstrap finishes and the node becomes Ready, and wait for managed pods before broadcasting shutdown to kubelet (nodelet v0.1.24, Engine image v0.1.21).
    Deckhouse Engine nodes reboot into the new OS image according to their NodeGroup update rules.
 - **[node-manager]** Discover live registry-packages-proxy pods via kube-apiserver in nodelet when derived apiServerEndpoints fail (nodelet v0.1.25).
 - **[node-manager]** Exclude CAPI groups disabled by autoscaling bounds before reading infrastructure templates.
    Cluster Autoscaler will restart.
 - **[node-manager]** Exempt the node-local Kubernetes API proxy's required host access from Pod Security Standards checks.
    Updating the static API proxy Pod can interrupt its local endpoint for approximately 12 seconds. If the interruption exceeds the remaining leader lease renewal window, kube-scheduler or kube-controller-manager may trigger a leader election.
 - **[node-manager]** Fix MCM autoscaler failures during deletion annotation cleanup and startup without node groups, and keep CAPI autoscaling working in clusters with manually joined Static nodes.
 - **[node-manager]** Fix `StaticInstance` getting stuck in a bootstrap loop after cleanup, and status patches failing on legacy conditions.
 - **[node-manager]** Fix coexistence between NodeOperation and annotation-based node draining, clean up deleted Reboot/Disruption operations, and respect Automatic and RollingUpdate disruption windows on Engine nodes.
 - **[node-manager]** Fix stale `node_group_node_status` metrics remaining after a `Node` or `NodeGroup` is deleted.
 - **[node-manager]** Hold NodeConfig spec updates while an approved Disruption is active and fail superseded pre-handover Disruption NodeOperations.
 - **[node-manager]** Keep master controller pod templates invariant when additional masters join and drop redundant anti-affinity on single-replica node-group-exporter.
    Single-master and non-HA clusters will roll out master controllers once; HA clusters will roll out node-group-exporter once. Rolling node-group-exporter back to the prior manifest on a single monitoring node requires a temporary 0/1 strategy.
 - **[node-manager]** Prevent CAPI autoscaling from blocking on missing StaticMachineTemplate read permissions.
 - **[node-manager]** Reduced `bashible-apiserver` memory usage when the bashible context is updated.
    `bashible-apiserver` pods will restart.
 - **[node-manager]** Stop firing false D8ProblematicNodeGroupConfiguration alerts on Deckhouse Engine nodes and keep NodeStuckInDraining working without node_group_node_status.
 - **[node-manager]** Use softdog for fencing, recover unowned timers, and prepare the watchdog and socket on Deckhouse Engine.
    Fencing agent pods restart. Engine pods gain a root init container to prepare runtime paths, with MKNOD only in armed groups. Mutable nodes wait for Bashible to prepare softdog.
 - **[node-manager]** fix caps-controller-manager failing to update status on StaticInstance objects created before v1.76
 - **[registry-packages-proxy]** Coalesce concurrent cache misses, replace the fixed 300s write timeout with per-chunk idle deadlines, propagate upstream stream and digest errors, and pool upstream HTTP transports.
    registry-packages-proxy pods will restart.
 - **[registry-packages-proxy]** Keep registry-packages-proxy pod template invariant when additional masters join so the proxy does not roll out mid-bootstrap.
    Single-master clusters and clusters with highAvailability disabled will roll out registry-packages-proxy once on update.
 - **[registry-packages-proxy]** Reject CSE node packages with untrusted manifest signatures, including requests through registry aliases and cached downloads.
    The registry-packages-proxy pods will be restarted.
 - **[registry-packages-proxy]** Run one registry-packages-proxy replica on every master node so each master address serves package proxy ports.
 - **[registry-packages-proxy]** The proxy no longer crashes when the API server refuses its watch, and starts the watch again.
 - **[registry]** A registry cache replica on a newly joined control-plane node restarts to serve the reissued certificate with its own address.
 - **[registry]** A restart of Deckhouse no longer removes RegistryNode objects in the Managed mode, which stopped a bootstrap from a bundle at waiting for Deckhouse to become ready.
 - **[registry]** Account for the node-local registry proxy's required host access in Pod Security Standards checks.
 - **[registry]** Every registry cache replica holds the images of a ModuleSource on the upstream's `modules` path where the nodes pull them, so the cache keeps serving them after a leader change while the upstream is unreachable.
 - **[registry]** Fix pulling images from Docker Hub (`docker.io`) when the `registry` module is enabled without an explicit `RegistryUpstream` for `docker.io`.
    `registry-agent` pods will be restarted on all nodes.
 - **[registry]** Fixed the air-gapped bootstrap in the `Local` mode from a bundle with more than 1000 tags in one repository. The bundle registry now paginates `tags/list` and `_catalog` with the `Link` header, so all images are copied to the node.
 - **[registry]** In the Managed mode pods reach the in-cluster registry address `registry.d8-system.svc:5001` through the Service `d8-system/registry`, with a read-only account for the platform's image set and the store's certificate authority in the global registry values, so modules that fetch their own artifacts, such as operator-trivy, work again.
    Deckhouse and multitenancy-manager restart once. Without the cache, registry-storage-proxy pods run on the master nodes. The registry-agent static pods on all nodes, the registry-storage pods on master nodes and registry-controller restart. Rolling back to a version without this change requires deleting the Service `d8-system/registry` by hand.
 - **[registry]** Keep registry master workload pod templates invariant across master count transitions.
    Single-master clusters will roll out registry-controller, registry-storage and registry-storage-image-holder once on update.
 - **[registry]** Leaving the Managed mode for Unmanaged no longer leaves a node with the agent's containerd drop-in pointing at the stopped agent, or without the registry configuration the agent removed.
 - **[registry]** Match masked mirror credentials to their registry endpoints when mirror lists are reordered.
 - **[registry]** Replicate and verify platform and module release-channel tags across registry storage replicas.
 - **[registry]** Returning to `Managed` publishes the in-cluster image address only after every node has applied the layout of the current configuration.
 - **[registry]** Strip the upstream origin from absolute pagination Link headers in registry-agent so clients stay on the local proxy.
 - **[registry]** Switching from `Managed` to `Unmanaged` moves the cluster to `primary.upstream` only once the module has accepted that upstream and every node pulls from it, so the control plane is no longer sent to a registry it cannot pull from.
    Until then the cluster stays on the in-cluster registry and the new `D8RegistryDrainWaitsForUpstream` alert fires after 10 minutes. If the upstream never passes the check, set the module to `Managed` again with a working `primary.upstream`.
 - **[registry]** Switching the module from `Managed` to `Unmanaged` removes the `RegistryNode` objects as the agent leaves each node.
 - **[registry]** Switching to `mode: Managed` waits for the configured upstream to pass the controller's check before image references move to the in-cluster registry, and a `registry` ModuleConfig with `mode: Managed`, an upstream and an empty `path` is rejected.
    A stored `registry` ModuleConfig with `mode: Managed`, an upstream and no `path` no longer validates. Such a configuration never worked; set `primary.upstream.path`.
 - **[registry]** The `D8RegistryNodeForeignRegistryConfig` alert no longer fires for containerd v1 nodes while the module is in the `Unmanaged` mode, where such files are still merged; this stops it from firing on every cluster with the `virtualization` module.
 - **[registry]** The `host` of the upstream registry and its mirrors is validated as a host with an optional port; the license and the password are marked as sensitive in the settings schema.
    A ModuleConfig `registry` with a scheme or a path in `primary.upstream.host` or `primary.upstream.mirrors[].host` fails validation after the update. Move them to `scheme` and `path` before updating.
 - **[registry]** The `registry.deckhouse.io` API (RegistryImage) is registered only with the cache turned on, so without the cache, namespaces no longer stay `Terminating` while `registry-controller` is unavailable.
 - **[registry]** The node registry agent fetches image layers over HTTP/1.1, one connection per layer, so pulls through it are no longer capped by a single HTTP/2 connection.
    The `registry-agent` static pods restart on every node.
 - **[registry]** The registry agent now answers the token challenge of an upstream configured without credentials itself, so a cluster in `Managed` mode works with the public CE registry or a mirror open to anonymous pulls, including one behind a private CA.
 - **[registry]** The registry cache counts an image as held only when it can serve it from the image's own repository, so the cache is no longer reported full, and air-gap is not allowed, while some layers are linked only elsewhere.
    After the update, a cache with such gaps reports itself incomplete until it links them. A connected cluster refills them from the upstream. In an air-gapped one, a new `d8 mirror push` repairs single-platform images the cache holds by digest, and skips images it holds under the bundle's tags and child manifests of a multi-arch index already in the cache.
 - **[registry]** The registry cache keeps and fills the images of modules run through a ModulePullOverride, so garbage collection no longer deletes images their pods run on.
    The registry-storage pods on master nodes restart one by one.
 - **[registry]** registry-agent passes the request query on to the registry, so paginated tag listings, including the module source listing, return every page.
    The registry-agent static pod restarts on every node.
 - **[registrypackages]** Fix AppArmor denying signals between processes of one container on Ubuntu kernels 7.0.0-41 and later.
    containerd restarts on all nodes. On nodes where the old AppArmor profile is already loaded, the fix applies after a node reboot.
 - **[registrypackages]** Update google.golang.org/grpc to v1.85.0 in containerd 1.7.36 and 2.2.10 to prevent a CRI gRPC deadlock under heavy concurrent load.
    containerd will be restarted on all nodes.
 - **[registrypackages]** build d8 once
 - **[registrypackages]** rpp-get tries every registry-packages-proxy endpoint before an attempt fails and retries connection timeouts, so a node that reaches only the master of its own zone during bootstrap joins the cluster.
 - **[secret-copier]** Secrets that cannot be copied are reported by the `D8SecretCopierSecretNotCopied` alert; copies are labeled `heritage: deckhouse`.
    Copies of Secrets made by secret-copier get the `heritage: deckhouse` label and can no longer be modified or deleted manually by users, including the cluster administrator. To change or remove a copy, change the source Secret in the `default` namespace.
 - **[user-authn]** A DexAuthenticator session is no longer lost when Dex completes a token refresh after the 10-second deadline of the request.
    All DexAuthenticator pods will be restarted. User sessions are restored from the cookie.
 - **[user-authn]** A failure to issue or renew the basic-auth-proxy client certificate no longer blocks the module release, and the log shows why the certificate Job failed.
    Until the first certificate is issued, basic-auth-proxy is not deployed and the published Kubernetes API does not accept basic authentication.
 - **[user-authn]** Basic-auth prefix is stripped from the url and access to internal endpoints is blocked.
    The basic-auth-proxy will be restarted.
 - **[user-authn]** Deckhouse loads the `user-authn` settings of 1.77 with a zero `idTokenTTL` and accepts `sessions.absoluteLifetime` shorter than a day without `sessions.validIfNotUsedFor`.
    In 1.78.0–1.78.3, Deckhouse does not start after the update if the `user-authn` ModuleConfig of settings version 1 or 2 sets `idTokenTTL` to zero. Such an `idTokenTTL` is now converted to `5h59m`, or to `refreshTokenAbsoluteLifetime` if it is shorter. If Deckhouse already does not start, delete the `deckhouse-webhook` ValidatingWebhookConfiguration and remove the zero `idTokenTTL` from the ModuleConfig; Deckhouse recreates the webhook when it starts.
 - **[user-authn]** Deckhouse no longer fails to start when `refreshTokenAbsoluteLifetime` is shorter than 2190h and `refreshTokenValidIfNotUsedFor` is not set; the default unused time of refresh tokens is now capped by their lifetime.
    In 1.78.0–1.78.3, Deckhouse does not start after the update if `refreshTokenAbsoluteLifetime` of `user-authn` is shorter than 2190h and `refreshTokenValidIfNotUsedFor` is not set. Before updating such a cluster, set `refreshTokenValidIfNotUsedFor` to a value not longer than `refreshTokenAbsoluteLifetime`. If Deckhouse already does not start, delete the `deckhouse-webhook` ValidatingWebhookConfiguration and set that value in the ModuleConfig; Deckhouse recreates the webhook when it starts.
 - **[user-authn]** Dex asks for the second factor before it shows that the allow-lists of an application refuse the user, so a password alone no longer tells whether the account may sign in.
    Dex pods restart. A refused user now sees the refusal after the second factor; a user without a registered second factor is refused instead of being offered to register one. The Dex session of a sign-in with a second factor is created after the factor. The password grant answers a refused user with the error of a wrong password.
 - **[user-authn]** Dex garbage collection deletes every expired AuthRequest in one pass and runs every 30 seconds while AuthRequests expire, so a stream of unfinished sign-ins no longer fills the AuthRequest quota.
 - **[user-authn]** Dex no longer crash-loops when none of its connectors can be opened at startup, for example when the only DexProvider is down, and opens the connector on the next login.
 - **[user-authn]** Dex retries Kubernetes API requests throttled with 429, limits its requests in flight, sends again a create that the ResourceQuota admission refused with 409 Conflict, writes the updates of one offline session in batches, and no longer fails a login whose create reached the API server twice.
    Dex pods are restarted.
 - **[user-authn]** Dex stays ready while the Kubernetes API throttles its requests.
 - **[user-authn]** DexAuthenticator logs and security events carry the host served by ingress-nginx instead of the X-Forwarded-Host header sent by the client.
 - **[user-authn]** DexAuthenticator no longer refreshes a refresh token that Dex has refused, so a page that polls its backend after the sign-in has ended no longer sends a refusal to Dex every few seconds.
 - **[user-authn]** DexProviderCheck accepts corporate `.local` names and private IP addresses when checking sign-in URLs.
 - **[user-authn]** Every Dex pod opens a connector that failed to open again every 30 seconds, so D8DexConnectorNotInitialized stops without a restart of Dex once the provider is reachable.
    Dex pods restart.
 - **[user-authn]** Fixed CVE-2026-128085 in `go.opentelemetry.io/otel/trace`.
 - **[user-authn]** Fixed CVE-2026-97044 and CVE-2026-97047 in `golang.org/x/net`.
 - **[user-authn]** Prevent false client table alerts when the shared dex-authenticator loads the Secret before its volume is ready.
 - **[user-authn]** Raise the AuthRequest quota of Dex from 10000 to 25000.
 - **[user-authn]** Removed alerts about the internal state of user-authn-controller and dex-authenticator, and stopped alerting on the DexProvider of Deckhouse Commander.
    Alerts removed: D8UserAuthnIdentityMigrationIncomplete, D8UserAuthnRevocationFeedLagging, D8UserAuthnRevocationFeedNotConsumed, D8UserAuthnControllerReconcileErrorsHigh. Routes and silences that match these names no longer match anything.
 - **[user-authn]** Restore deleted ReferenceGrant objects needed for DexAuthenticator sign-in through ALB.
 - **[user-authn]** Secrets of DexProvider, password hashes of User and new password hashes of UserOperation are now hidden from API readers without access to the sensitive subresource.
    Users, tools and scripts that read these fields without the `<resource>/sensitive` permission now get `<omitted>` instead of the value. Updates that send `<omitted>` back keep the stored value.
 - **[user-authn]** The IAM manager role no longer reads password hashes, neither of local users nor the new ones in UserOperations.
    Holders of `d8:subsystem:iam:manager` now get `<omitted>` instead of `spec.password` in User and of `spec.resetPassword.newPasswordHash` in UserOperation. They still set and reset passwords.
 - **[user-authn]** The Service of a DexAuthenticator points at the absolute DNS name of the shared dex-authenticator instance, so ingress-nginx no longer walks the DNS search list to resolve it.
 - **[user-authn]** The `controlPlaneConfigurator.dexCAMode` description now states that the CA is used in issued kubeconfig files and does not affect `kube-apiserver`.
 - **[user-authn]** The `signOutURL` of a DexAuthenticator must be a path that starts with `/` and has no `?` or `#`; an object stored with another value keeps the sign-in of its applications and names the address in its `Served` condition.
    An update of a DexAuthenticator that changes its `applications` list (`v2alpha1`) or `additionalApplications` list (`v1`) is refused while an application in that list has a `signOutURL` that does not start with `/` or contains `?` or `#`. Fix that `signOutURL` first: such an address never signed users out.
 - **[user-authn]** The network policy of dex-authenticator allows DNS to any address, so name resolution works with node-local-dns in hostNetwork.
 - **[user-authn]** The shared dex-authenticator answers 503 instead of refreshing every session through Dex when its Redis stalls, and its two replicas run on different nodes where the cluster has two.
    The shared dex-authenticator and Dex pods will be restarted.
 - **[user-authn]** Update Dex to 2.46.1 and OAuth2 Proxy to 7.15.6, including Entra ID tenant detection and authentication error fixes.
 - **[user-authn]** With Dex sessions enabled, signing in to another domain of a DexAuthenticator no longer signs the user out of the first one.
 - **[user-authz]** Allow cluster bootstrap administrators to create Commander ClusterRoles while keeping role content validation.
 - **[user-authz]** Clarify when module roles need a separate RoleBinding and when the deprecated RBACv2 aliases are scheduled for removal.
 - **[user-authz]** Fixed CVE-2026-116591 in `github.com/klauspost/compress`.
 - **[user-authz]** Fixed CVE-2026-128085 in `go.opentelemetry.io/otel/sdk` and CVE-2026-128085 in `go.opentelemetry.io/otel/trace`.
 - **[user-authz]** Fixed CVE-2026-97044 and CVE-2026-97047 in `golang.org/x/net`.
 - **[user-authz]** Fixed a webhook reload failure when the `User`, `Group`, `ClusterProjectRoleBinding`, or `ProjectRoleBinding` API was unavailable.
 - **[user-authz]** Removed alerts a cluster administrator cannot act on, and stopped alerting on the ClusterRoles of modules in the foreign aggregation label and legacy custom role alerts.
    Alerts removed: D8UserAuthzRulePropagationLag, D8UserAuthzReleaseSlow, D8UserAuthzRenderSlow, D8UserAuthzControllerReconcileErrorsHigh. Routes and silences that match these names no longer match anything. The ClusterRoles of modules no longer hold an update on the legacyRBACv2CustomRolesCount requirement.
 - **[user-authz]** The D8UserAuthzModuleBindingDeprecatedRBACv2Role alert now identifies the module that manages a binding to an outdated role.
    If you filter RBACv2 migration alerts by name, include `D8UserAuthzModuleBindingDeprecatedRBACv2Role` in your Alertmanager routes and silences for module-managed bindings.
 - **[user-authz]** The `D8UserAuthzDeprecatedRBACv2RoleInUse` alert now correctly identifies `d8:use:role:viewer` as the namespace role for both `manager` and `viewer` aliases of `d8:manage:*`.
 - **[user-authz]** The `d8:namespace:*` and `d8:project:*` roles now include the use roles and use capabilities of modules still on the previous RBACv2 labels, such as virtualization and sdn, as the deprecated `d8:use:role:*` aliases do.
 - **[user-authz]** The `rbacv2-cluster-roles` webhook is relaxed. It accepts an update of a role of the previous scheme that keeps its rules, `aggregationRule`, `rbac.deckhouse.io/*`, `module` and `heritage` labels, so a GitOps tool can apply such a role again.
 - **[user-authz]** The `rbacv2-role-escalation` webhook is relaxed. It accepts a role with a bare `*` in `apiGroups`, `resources` and `verbs`, such as the controller roles of Argo CD and Flux, and an update that keeps the rules of a role.
 - **[user-authz]** The `user-authz` authorization webhook now listens on `127.0.0.1:21443` to avoid conflicts with outgoing connections.
    During the port switch, authorization requests may be denied. On Kubernetes 1.34 and later, the API server may also skip session revocation checks if `/revocation` is unavailable. If `apiserver.authz.webhookURL` in `control-plane-manager` explicitly points to the built-in webhook at `https://127.0.0.1:40443/`, verify before upgrading that you can update the ModuleConfig even when the webhook is unavailable. Do not remove `webhookURL` or `webhookCA`. Removing both can temporarily lift namespace restrictions. Once the new webhook is ready on port `21443` on every master node, change only `webhookURL` to `https://127.0.0.1:21443/`. Keep `webhookCA` unchanged. Verify that each API server calls the webhook and enforces namespace restrictions. Third-party webhooks require no changes.

## Chore


 - **[candi]** Bump patch versions of Kubernetes images.
    Kubernetes control-plane components will restart, kubelet will restart
 - **[cilium-hubble]** Moved the Hubble UI build assets to the network dependency repositories.
 - **[cni-cilium]** Moved the Cilium agent build caches and dependencies to the network dependency repositories.
 - **[control-plane-manager]** etcd is updated to 3.6.17.
    etcd on all master nodes will be restarted.
 - **[deckhouse-controller]** Disable periodic Nelm progress tables in package rollout logs.
 - **[deckhouse]** The Deckhouse controller serves port 4204 itself; the `kube-rbac-proxy` sidecar is removed from its Pod.
 - **[deckhouse]** The annotation that skips the update windows for one version is `packages.deckhouse.io/apply-now` for both Applications and Modules; `application.deckhouse.io/apply-now` is no longer read.
 - **[deckhouse]** The embedded descheduler module is removed; the module is now delivered as an external module.
    The descheduler module is now delivered as an external module. A Deckhouse update is allowed only when the module is downloaded from a module source. During the update, the descheduler Pods are restarted once; the Descheduler resources and the module settings are kept.
 - **[deckhouse]** The embedded local-path-provisioner module is removed; the module is now delivered as an external module.
    The local-path-provisioner module is now delivered as an external module. A Deckhouse update is allowed only when the module is available from a module source. During the update, the local-path-provisioner Pods are restarted; StorageClasses and PersistentVolumes are kept.
 - **[deckhouse]** The embedded vertical-pod-autoscaler module is removed; the module is now delivered as an external module.
    The vertical-pod-autoscaler module is now delivered as an external module. A Deckhouse update is allowed only when the module is available from a module source. During the update, the vertical-pod-autoscaler Pods are restarted once; VerticalPodAutoscaler objects are kept.
 - **[dhctl]** Changed the default metrics listener of converge exporters to authenticated HTTPS on port 9100.
 - **[docs]** List Astra Linux SE 1.8.7 as supported for Deckhouse EE with mandatory integrity control disabled.
 - **[docs]** Updated instructions for granting access to Deckhouse CLI plugins and mirroring them into private registries.
 - **[infra-provider-baremetal]** Migrate baremetal provider controller images to the container-base distroless image.
    Baremetal instance manager, baremetal operator, CAPM3 controller manager, cloud controller manager and Ironic standalone operator will restart when their images are updated.
 - **[infra-provider-baremetal]** The module checks the operating system image of the nodes of groups with fencing enabled for the softdog module and the watchdog device, and reports the result in the node annotation.
 - **[node-manager]** Add kernel version guidance to the containerd v2 migration alert for nodes with 100 or more CPUs.
 - **[node-manager]** Replaced kube-rbac-proxy sidecars with in-process authentication for node-controller and node-group-exporter.
 - **[registry]** Replaced kube-rbac-proxy sidecars with in-process authentication for registry-controller and registry-storage.
 - **[registrypackages]** Update delivery-kit-sdk to v1.4.2 and remove C build dependencies from d8-bcheck.
 - **[terraform-manager]** Replaced kube-rbac-proxy sidecars with in-process authentication for terraform-auto-converger and terraform-state-exporter.
 - **[user-authn]** Retire OAuth2 clients used by the former kubeconfig generator and clean up its orphaned TLS Secrets.
    Before upgrading to 1.79, download a kubeconfig from the console and verify sign-in if you use a kubeconfig issued by the former generator. For a custom connection named generator or generator-<number>, rename it before downloading the replacement or download its new kubeconfig after upgrading. Retired clients can no longer sign in or refresh tokens.
 - **[user-authz]** The legacy role aliases and manage permissions of the core no longer include the descheduler module.
    A binding to a deprecated d8:manage:cluster:* role no longer grants the rights to manage the descheduler module. Bind the module permissions shipped by the external module to keep these rights.
 - **[user-authz]** The legacy role aliases and manage permissions of the core no longer include the vertical-pod-autoscaler module.
    A binding to a deprecated d8:manage:cluster:* role no longer grants the rights to manage the vertical-pod-autoscaler module. Bind the module permissions shipped by the external module to keep these rights.
 - **[user-authz]** The legacy role aliases no longer list local-path-provisioner among the modules of the old infrastructure subsystem.
    A binding to a deprecated d8:manage:infrastructure:* or d8:manage:all:* role no longer grants the rights for LocalPathProvisioner resources; a binding to a deprecated d8:manage:storage:* role grants them. Bind the d8:subsystem:storage:* roles to keep these rights.

## Fixed vulnerabilities

```yaml
admissionPolicyEngine:
  constraintExporter:
  - CVE-2026-97044
  - CVE-2026-97047
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  ratify:
  - CVE-2026-116585
  - CVE-2026-116586
  - CVE-2026-116587
  - CVE-2026-85747
  - CVE-2026-97044
  - CVE-2026-97047
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97053
certManager:
  certManagerAcmeSolver:
  - CVE-2026-128085
  - CVE-2026-78661
  - CVE-2026-97045
  certManagerCainjector:
  - CVE-2026-128085
  - CVE-2026-78661
  - CVE-2026-97045
  certManagerController:
  - CVE-2026-116585
  - CVE-2026-116586
  - CVE-2026-116587
  - CVE-2026-128085
  - CVE-2026-78661
  - CVE-2026-97045
  certManagerWebhook:
  - CVE-2026-128085
  - CVE-2026-78661
  - CVE-2026-97045
cloudProviderDynamix:
  capdControllerManager:
  - CVE-2026-128085
  - CVE-2026-78661
  - CVE-2026-97044
  - CVE-2026-97045
  - CVE-2026-97047
  cloudDataDiscoverer:
  - CVE-2026-25680
  - CVE-2026-25681
  - CVE-2026-27136
  - CVE-2026-33814
  - CVE-2026-39821
  - CVE-2026-39824
  - CVE-2026-39827
  - CVE-2026-39828
  - CVE-2026-39829
  - CVE-2026-39830
  - CVE-2026-39831
  - CVE-2026-39832
  - CVE-2026-39833
  - CVE-2026-39834
  - CVE-2026-39835
  - CVE-2026-42502
  - CVE-2026-42506
  - CVE-2026-42508
  - CVE-2026-46595
  - CVE-2026-46597
  - CVE-2026-46598
  - CVE-2026-46600
  - CVE-2026-56851
  - CVE-2026-56852
  - CVE-2026-56854
  - CVE-2026-56855
  - CVE-2026-78659
  - CVE-2026-78660
  - CVE-2026-78661
  - CVE-2026-78662
  - CVE-2026-78663
  - CVE-2026-78669
  - CVE-2026-97032
  - CVE-2026-97044
  - CVE-2026-97045
  - CVE-2026-97047
  dynamixCsiDriver:
  - CVE-2026-78661
  - CVE-2026-97044
  - CVE-2026-97045
  - CVE-2026-97047
cloudProviderVcd:
  capcdControllerManager:
  - CVE-2026-128085
  cloudControllerManager:
  - CVE-2026-128085
common:
  debugContainer:
  - CVE-2026-116591
  - CVE-2026-85280
  kubeRbacProxy:
  - CVE-2026-97044
  - CVE-2026-97047
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
controlPlaneManager:
  controlPlaneManager:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  kubeApiserver135:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  kubeApiserver136:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  kubeApiserver137:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  kubeControllerManager135:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  kubeControllerManager136:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  kubeControllerManager137:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  kubeScheduler135:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  kubeScheduler136:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  kubeScheduler137:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
deckhouse:
  webhookHandler:
  - CVE-2026-116591
  - CVE-2026-128085
  - CVE-2026-85280
  - CVE-2026-92542
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97053
  - CVE-2026-97054
deckhouseTools:
  web:
  - CVE-2026-116591
  - CVE-2026-128085
  - CVE-2026-85280
  - CVE-2026-92542
  - CVE-2026-97044
  - CVE-2026-97047
documentation:
  docsBuilder:
  - CVE-2026-116591
  - CVE-2026-97044
  - CVE-2026-97047
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
istio:
  allianceHealthcheck:
  - CVE-2026-116591
  - CVE-2026-97044
  - CVE-2026-97047
  apiProxy:
  - CVE-2026-97044
  - CVE-2026-97047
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
  kialiV1x29x6:
  - CVE-2026-97044
  - CVE-2026-97047
  metadataExporter:
  - CVE-2026-97044
  - CVE-2026-97047
  metricsExporter:
  - CVE-2026-116591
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
kubeProxy:
  kubeProxy134:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  kubeProxy135:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  kubeProxy136:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  kubeProxy137:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
multitenancyManager:
  multitenancyManager:
  - CVE-2026-116591
  - CVE-2026-97044
  - CVE-2026-97047
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
nodeManager:
  bashibleApiserver:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  clusterAutoscaler133:
  - CVE-2026-128085
  - CVE-2026-78659
  - CVE-2026-78660
  - CVE-2026-78661
  - CVE-2026-78663
  - CVE-2026-78669
  - CVE-2026-97032
  - CVE-2026-97045
  clusterAutoscaler134:
  - CVE-2026-128085
  - CVE-2026-78659
  - CVE-2026-78660
  - CVE-2026-78661
  - CVE-2026-78663
  - CVE-2026-78669
  - CVE-2026-97032
  - CVE-2026-97045
  clusterAutoscaler135:
  - CVE-2026-128085
  - CVE-2026-78659
  - CVE-2026-78660
  - CVE-2026-78661
  - CVE-2026-78663
  - CVE-2026-78669
  - CVE-2026-97032
  - CVE-2026-97045
  clusterAutoscaler136:
  - CVE-2026-128085
  - CVE-2026-78659
  - CVE-2026-78660
  - CVE-2026-78661
  - CVE-2026-78663
  - CVE-2026-78669
  - CVE-2026-97032
  - CVE-2026-97045
  clusterAutoscaler137:
  - CVE-2026-128085
  - CVE-2026-78659
  - CVE-2026-78660
  - CVE-2026-78661
  - CVE-2026-78663
  - CVE-2026-78669
  - CVE-2026-97032
  - CVE-2026-97045
registrypackages:
  d8:
  - CVE-2026-116591
  - CVE-2026-128085
  - CVE-2026-85280
  - CVE-2026-92542
  - CVE-2026-97044
  - CVE-2026-97047
  kubectl13313:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  kubectl13413:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  kubectl13512:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  kubectl1368:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  kubectl1374:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  kubelet13313:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  kubelet13413:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  kubelet13512:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  kubelet1368:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  kubelet1374:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
terraformManager:
  terraformManager:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  terraformManagerAws:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  terraformManagerAzure:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  terraformManagerDynamix:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  terraformManagerGcp:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  terraformManagerHuaweicloud:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  terraformManagerOpenstack:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  terraformManagerVcd:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  terraformManagerVsphere:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  terraformManagerZvirt:
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
userAuthn:
  basicAuthProxy:
  - CVE-2026-97044
  - CVE-2026-97047
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  dex:
  - CVE-2026-97044
  - CVE-2026-97047
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  dexAuthenticator:
  - CVE-2026-116585
  - CVE-2026-116586
  - CVE-2026-116587
  - CVE-2026-128085
  selfSignedGenerator:
  - CVE-2026-97044
  - CVE-2026-97047
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  userApi:
  - CVE-2026-97044
  - CVE-2026-97047
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  userAuthnController:
  - CVE-2026-97044
  - CVE-2026-97047
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
userAuthz:
  permissionBrowserApiserver:
  - CVE-2026-97044
  - CVE-2026-97047
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  userAuthzController:
  - CVE-2026-97044
  - CVE-2026-97047
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
  webhook:
  - CVE-2026-116591
  - CVE-2026-97044
  - CVE-2026-97047
  - CVE-2026-97048
  - CVE-2026-97049
  - CVE-2026-97050
  - CVE-2026-97053
```
