# Changelog v1.77

## Know before update


 - A StaticInstance whose connectivity check fails now keeps its reservation for the whole bootstrap window instead of returning to the pool on every failed attempt, and the bootstrap (20 min) and cleanup (10 min) timeouts, which previously never fired, are now reachable.
    If nothing ever ran on the host, the bootstrap timeout returns the instance to the pool after 20 minutes as before.
    If the host was already bootstrapped in part, the instance returns only through MachineHealthCheck remediation (nodeStartupTimeoutSeconds: 1200) plus the cleanup timeout, so it becomes available again roughly 20 + 10 minutes after the failure, and remediation reboots the host as part of the cleanup.
 - A cluster still on 1.76 whose user-authn ModuleConfig sets idTokenTTL to 6h or more updates to this release without Deckhouse crash-looping, and stays on it until idTokenTTL is lowered below 6h. A cluster already crash-looping on 1.77.0 or 1.77.1 does not recover by itself, since the release controller runs in the pod that is down; set failurePolicy Ignore on the module-configs.deckhouse-webhook.deckhouse.io webhook of the deckhouse-webhook ValidatingWebhookConfiguration, lower idTokenTTL below 6h, and restart the deckhouse pod.
 - A subject who can manage Users or Groups cannot delete or recreate an identity
    whose email or group name already carries roles they cannot assign. The same
    subject cannot create or update a ClusterAuthorizationRule whose accessLevel
    or additionalRoles sit outside their can-assign range. A security subsystem
    manager can still assign ClusterAdmin and cannot assign SuperAdmin.
    The collision annotation does not bypass this check. GitOps ServiceAccounts
    that are not exempt cannot create a User after a SuperAdmin CAR for that email.
 - Affects clusters where `publishAPI` is enabled together with `enableBasicAuth` on a
    Crowd, OIDC or LDAP `DexProvider`. Both are disabled by default, so a default
    installation is not affected.
    
    Previously the proxy copied directory group names into the `X-Remote-Group` header
    verbatim. Because kube-apiserver trusts that header from this proxy, a user in a
    directory group literally named `system:masters` was granted cluster-admin. Group
    names are chosen by the directory administrator, not by Kubernetes.
    
    After updating, any group whose name begins with `system:` is dropped before the
    request reaches kube-apiserver, and each drop is logged by the basic-auth-proxy pod
    with the user and the group name. A user authenticating with a `system:`-prefixed
    username is refused with `403 Forbidden`. This matches the `userValidationRules`
    already enforced on the OIDC/JWT path.
    
    Before updating, audit your directory for groups whose name begins with `system:`
    and check whether anyone currently relies on one to reach the Kubernetes API through
    basic auth. Such users will lose those privileges on update and must be granted
    access through a normal group bound by RBAC instead. Check the basic-auth-proxy logs
    after updating for `dropping group` messages.
 - After the update, the controller adds the annotations and labels of every ServiceWithHealthchecks to the Service created for it.
    If a ServiceWithHealthchecks of the `LoadBalancer` type carries annotations that configure the load balancer
    (`network.deckhouse.io/load-balancer-ips`, `network.deckhouse.io/load-balancer-shared-ip-key` and similar),
    the load balancer controller applies them and may assign a different address to the service, which causes a short interruption of the connections.
 - All control plane components will be restarted.
 - All the `ingress-nginx` module Pods will be restarted.
 - Applying this change restarts control-plane components.
 - Before updating, review Alertmanager routes and silences for `D8NamespaceToBeAdopted`. The alert drops the `target_namespace` label, so filters for specific namespaces stop matching it. To match the cluster-wide alert, use `alertname="D8NamespaceToBeAdopted"` and `d8_module="multitenancy-manager"`. The `d8_multitenancy_manager_namespace_to_be_adopted` metric retains `target_namespace`.
 - Before updating, review SecurityPolicy resources that set allowHostNetwork: false without allowedHostPorts.
    In releases 1.77.0–1.77.10, these policies did not reject pods using hostNetwork.
    After updating, creating or recreating such pods is denied. Existing running pods are not evicted.
    Remove hostNetwork from the workloads, or explicitly set allowHostNetwork: true if host networking is intended.
 - Before, such an entry stopped the webhook from reloading the rules, so subjects of rules added later, and every subject after a restart of the webhook, were not limited to their namespaces. Subjects of a rule whose only entry is invalid now get no namespace through the entries of that rule.
 - CAPI NodeGroups whose MachineDeployment was stuck on an old MachineTemplate are rolled to the current InstanceClass after the update, within maxSurgePerZone/maxUnavailablePerZone. Groups already on the current template are not touched.
 - Cilium agent and operator pods will be restarted.
 - Cilium agent pods are restarted to apply the fixes.
 - Cilium agent pods will be restarted.
 - Cilium agent pods will be restarted. With DSR, the DSR IPv4 option is stripped before the packet reaches the pod.
 - Cloud provider configuration for DKP clusters deployed in DVP needs to be migrated from ProviderClusterConfiguration to ModuleConfig settings. For migration instructions, refer to "Cluster and Infrastructure" in the DKP FAQ.
 - Clusters bootstrapped before v1.55 were switched to the `Baseline` default PSS policy in 1.77, which denies privileged workloads in user namespaces.
    After the update, the default policy on these clusters becomes less strict: it is switched back to `Privileged`, and privileged pods in user namespaces pass admission again.
    To keep the `Baseline` policy, set `settings.podSecurityStandards.defaultPolicy: Baseline` explicitly in the `admission-policy-engine` ModuleConfig.
 - Clusters whose `d8-system/install-data` ConfigMap holds an empty or invalid version and whose `podSecurityStandards.defaultPolicy` isn't set were switched to the `Baseline` default PSS policy in 1.77.
    After the update, the default policy on these clusters becomes less strict: it is switched back to `Privileged`.
    To keep the `Baseline` policy, set `settings.podSecurityStandards.defaultPolicy: Baseline` explicitly in the `admission-policy-engine` ModuleConfig.
 - Containers attached through the `pods/ephemeralcontainers` subresource were not seen by
    the module's webhook, so no policy was evaluated for them: SecurityPolicy, OperationPolicy,
    Pod Security Standards and image signature verification were all bypassed by `kubectl debug`.
    After the update these requests are validated.
    
    On clusters with restricted Pod Security Standards, `deny-exec` or strict SecurityPolicy,
    typical debug images (root user, writable root filesystem, interactive `-it`) will now be
    rejected. Adjust the policies or use a SecurityPolicyException for the namespaces where
    debugging must stay available.
    
    The webhook uses `failurePolicy: Fail`, so while Gatekeeper is unavailable `kubectl debug`
    will not work in user namespaces. System namespaces are excluded from the webhook and are
    not affected.
 - Control plane components and kubelet will be restarted.
 - Control plane components restart on all master nodes, and kubelet restarts on all nodes.
 - CoreDNS pods will be restarted.
 - Creating a `Group` or a `User`, or renaming an existing one, so that `Group.spec.name` matches a group subject or `User.spec.email` matches a user subject of an existing AuthorizationRule or ClusterAuthorizationRule is now rejected, preventing an unintended privilege grant. The email is compared after lowercasing, since that is the form that reaches the token. Set the `user-authz.deckhouse.io/allow-authorization-rule-collision` annotation to `"true"` on the object if the collision is intentional. Already existing objects keep working and only produce a warning. Any declarative flow that manages both the rule and the identity is affected, not only one that deletes and recreates the identity: a first-time apply denies the `Group` or `User` whenever the rule happens to be applied first, and nothing guarantees the order. Add the annotation to such objects before upgrading. Deleting a `Group` or a `User` whose name is still a subject of a rule now produces a warning, since the rule keeps granting that name.
 - Custom roles of the legacy experimental RBACv2 scheme must be migrated to the new `d8:custom:*` scheme before upgrading to DKP 1.78. The `D8UserAuthzLegacyRBACv2CustomRoleFound` alert identifies affected roles. Refer to the `user-authz` module FAQ for migration instructions.
 - Deckhouse 1.78 makes `Baseline` the default PSS policy for all clusters.
    On clusters bootstrapped with a Deckhouse version lower than v1.55 or with an unknown bootstrap version, the `PodSecurityStandardsDefaultPolicyNotSet` alert fires, and the update to 1.78 is blocked until `settings.podSecurityStandards.defaultPolicy` is set explicitly in the `admission-policy-engine` ModuleConfig.
    To keep the current behavior, set `defaultPolicy: Privileged`. To switch to `Baseline` or `Restricted`, make sure that the workloads in non-system namespaces comply with the chosen policy first.
 - During the first `user-authz` release after the update the per-role bindings are protected from the release engine, the aggregated ones are created, and the per-role bindings are deleted right after the release. Permissions granted through annotated ClusterRoles stay in place throughout.
    The `user-authz.deckhouse.io/access-level` label is now set automatically on annotated ClusterRoles.
    In audit logs, access granted through annotated ClusterRoles is attributed to `user-authz:<level>:custom` instead of the individual ClusterRole.
 - Endpoints for pods in a terminal phase (Failed/Succeeded) are no longer published. In DVP clusters this prevents traffic from being routed to a VirtualMachine IP that has been reused by another pod. Pods being deleted are now published with the serving and terminating conditions, which enables the graceful shutdown flow for consumers. Pod readiness is derived from the PodReady condition, and stale probe results are reset when a pod becomes not ready, is recreated, or changes its IP.
 - Exec and attach requests in user namespaces reach Gatekeeper again, as in Deckhouse 1.73 and 1.74.
    Every constraint that matches them is evaluated again, including a constraint without `match.kinds`
    or with `kinds: ["*"]` whose policy does not check `input.review.operation`.
    Before updating, check that such constraints do not deny `kubectl exec` and `kubectl attach`
    for users who need them.
 - Fixes recreation of all CloudEphemeral nodes on upgrade to 1.76.9. The MachineDeployment
    replica count was dropped and the MachineDeployment was scaled to zero.
 - Flannel pods will be restarted.
 - If `multitenancy-manager` is disabled, existing rules can now overwrite or remove labels and annotations on namespaces that retain `heritage=multitenancy-manager`. Rolling back does not restore previous values. To keep these namespaces excluded, add their names to `excludeNames` in every matching rule before upgrading.
 - If your cluster was previously upgraded to DKP 1.76.0 from a version earlier than 1.76 and was not patched, `kubectl logs` and `kubectl exec` may fail cluster-wide for all users. Apply the manual workaround from the [PR description](https://github.com/deckhouse/deckhouse/pull/20877) before upgrading.
 - In a cluster with the `proxy` parameter of `ClusterConfiguration` set, the `cert-manager` controller
    sends requests to the ACME server, HashiCorp Vault and the DNS provider APIs through the proxy server.
    The `HTTP-01` self-check also requests the domain through the proxy server.
    If the proxy server cannot reach the issuer or the public address of the cluster, add these addresses to `noProxy`.
 - In the `metallb` module, BGP configuration was migrated from ModuleConfig to dedicated custom resources. Existing configuration is migrated automatically during the update. Before editing the generated resources, disable further migration by updating the ModuleConfig version. Afterwards, remove the obsolete BGP settings from the ModuleConfig. See the module documentation for details.
 - Machines are not recreated on update. Machines created before the update keep the standard network type and no labels until the NodeGroup is rolled out (change a rolling InstanceClass field or set the `manual-rollout-id` annotation on the NodeGroup). Machines stuck in provisioning because of `additionalSubnets` become ready without recreation.
 - NodeGroups that already have preemptible: true under the CAPI engine keep their current regular VMs until the next rollout (any rollout-triggering InstanceClass change or manual-rollout-id); after that rollout their nodes become preemptible VMs and are rotated every ~20h.
 - Nodes in maintenance mode could previously cause the fencing-agent to crash while attempting to arm the watchdog. The agent now skips watchdog arming during maintenance and resumes it automatically afterwards.
 - On a NodeGroup with `spec.gpu`, a failing GPU check used to abort the bashible run and be retried forever, so the node never configured kubelet and never received updates from any other module. Such a node now converges and only its GPU stays unusable. If `/usr/bin/nvidia-container-runtime` is absent, containerd is now configured with `runc` as the default runtime instead of `nvidia`; on a node whose configuration previously selected `nvidia` this changes the containerd config and therefore restarts containerd. Previously such a node could not start any container at all.
 - On upgrade, every DexAuthenticator that carries the
    `dexauthenticator.deckhouse.io/allow-access-to-kubernetes` annotation gets a freshly generated client
    secret, because it previously received the client secret of the privileged `kubernetes` OAuth2 client
    instead. Its pods roll once and users of those applications may have to sign in again. Each rotation is
    written to the Deckhouse log as `Rotating DexAuthenticator client secret that reused the shared kubernetes
    client secret`, with the authenticator name and namespace.
    
    If that annotation was ever used outside the `d8-*` and `kube-*` namespaces, the shared secret must be
    considered disclosed to anyone who could read Secrets in those namespaces, and has to be rotated by hand.
    Deleting the Secret alone does not rotate it: while the value is non-empty in memory the owning hook
    re-renders the same one. Rotate it as follows.
    
    1. If a GitOps tool syncs the `d8-user-authn` namespace, exclude
       `Secret/kubernetes-dex-client-app-secret` from that sync first, otherwise it is restored to the old
       value.
    2. Blank the stored value:
       `kubectl -n d8-user-authn patch secret kubernetes-dex-client-app-secret --type merge -p '{"data":{"secret":""}}'`
    3. Drop the in-memory copy: `kubectl -n d8-system rollout restart deployment/deckhouse`
    4. Check that `kubectl -n d8-user-authn get secret kubernetes-dex-client-app-secret -o jsonpath='{.data.secret}'`
       now differs from the previous value. If it does not, the module re-rendered the old value before the
       restart took effect; repeat steps 2 and 3.
    
    The blast radius of that rotation is wider than the `kubernetes` client alone. The same value is the client
    secret of the `kubeconfig-generator`, `kubeconfig-publish-api` and every `kubeconfig-<slug>` OAuth2 client,
    and it is passed to basic-auth-proxy as `--ldap-client-secret`. In-cluster consumers are re-rendered and
    their pods roll automatically, but kubeconfig files already downloaded from the kubeconfig generator carry
    the old client secret and can no longer refresh their tokens, so their users must download a new
    kubeconfig. Already issued ID tokens keep working until they expire, at most `settings.idTokenTTL`.
    
    Deleting and recreating a DexAuthenticator is always a safe way to force a fresh per-authenticator secret:
    the credentials Secret is regenerated with the resource. Its content is owned by Deckhouse, so no GitOps
    change is needed for the per-authenticator rotation itself.
 - Only a subject allowed to update the user-authn ModuleConfig, or the Deckhouse service account, may add the `dexclient.deckhouse.io/allow-access-to-kubernetes` or `dexauthenticator.deckhouse.io/allow-access-to-kubernetes` annotation. Objects that already carry it keep working and stay editable by their owners as long as they are updated in place. A GitOps controller that deletes and recreates such an object instead of patching it will have the recreation denied, and the object will come back without access to the Kubernetes API unless the controller's service account is allowed to update the user-authn ModuleConfig.
 - Pods of the kube-proxy, cni-cilium, cni-flannel, and cni-simple-bridge agent DaemonSets will be restarted because their cni-migration-init-checker init container image is updated.
 - Pods using zVirt CSI volumes could hang in Terminating or Completed forever - the driver reported a successful unmount while the mount point stayed alive, and kubelet waited indefinitely during pod cleanup. The driver now detects a stale mount entry and returns an error so kubelet can retry.
 - Project administrators (user-authz Admin access level) can no longer create, update or delete SecurityPolicyException resources; the permission now requires ClusterAdmin. Clusters that granted accessLevel Admin to untrusted tenants over RBAC v1 were exposed to node-level privilege escalation. RBAC v2 use/manage roles were never affected.
 - Setting the annotation no longer requires write access to the user-authn ModuleConfig. Module administrators are unaffected, as their roles already carry the new permission, and so are the platform's own components in `d8-system` and `kube-system`. Any other subject that sets the annotation, a cluster provisioner in particular, has to be granted `create` on the subresource, which for a single namespace is:
    
        apiVersion: rbac.authorization.k8s.io/v1
        kind: Role
        metadata:
          name: allow-access-to-kubernetes
          namespace: <namespace>
        rules:
        - apiGroups: ["deckhouse.io"]
          resources: ["dexclients/allow-access-to-kubernetes", "dexauthenticators/allow-access-to-kubernetes"]
          verbs: ["create"]
    
    bound to the subject with a RoleBinding in the same namespace, or with a ClusterRole and a ClusterRoleBinding to grant it cluster-wide.
 - Subjects holding only the user-authn view role or the legacy ClusterAdmin user-authn role can no longer list `passwords.dex.coreos.com` or `offlinesessionses.dex.coreos.com`. Use `User` objects for user inventory instead.
 - TLS connections from nodes to hosts whose certificates chain to `emSign ECC Root CA - G3` or Comodo `AAA Certificate Services` (eMudhra / emSign issued) will fail. Reissue such certificates from another CA before the update.
 - The CoreDNS and kube-dns components will be restarted after the update.
 - The SSH key and sudo password in `SSHCredentials` (used by CAPS to reach static nodes) are now
    returned as `<omitted>` to callers without `get` on the `sshcredentials/sensitive` subresource,
    masked in the audit log, and encrypted in etcd when `apiserver.encryptionEnabled` is on.
    `d8:manage:infrastructure:viewer` and `:manager` no longer see these values. CAPS still does, and
    so does every holder of a `deckhouse.io` wildcard, since `*` matches subresources: `SuperAdmin`,
    the `kubeadm:cluster-admins` group, and the `deckhouse` and `webhook-handler` SAs of `d8-system`.
    
    For masked readers the `last-applied-configuration` annotation disappears from `get -o yaml`,
    and creating an `SSHCredentials` with `<omitted>` fails with `422 Invalid` — editing still works.
    Treat previously exposed keys as leaked and rotate them. With `apiserver.encryptionEnabled` on,
    rewrite existing objects to encrypt them: `d8 k get sshcredentials -o json | d8 k replace -f -`.
 - The `cni-cilium` components (cilium-agent, operator) will be restarted. A change has been made to the Network Policy that affects the behavior of the `ipBlock: 0.0.0.0/0` rule.
 - The `d8:manage:permission:subsystem:kubernetes:view_resources` role no longer grants `nodes/proxy`,
    `nodes/log`, `nodes/metrics` and `nodes/stats`. Users holding `d8:manage:kubernetes:viewer`,
    `d8:manage:infrastructure:viewer` or any role aggregating them lose access to the kubelet API through
    `/api/v1/nodes/<node>/proxy/...`. `nodes` themselves stay readable. Automation that relied on reaching
    the kubelet API with one of these roles must be granted a dedicated role explicitly.
 - The `dexclient.deckhouse.io/allow-access-to-kubernetes` and
    `dexauthenticator.deckhouse.io/allow-access-to-kubernetes` annotations were previously
    evaluated by key presence, so any value — including "false" — granted the client the
    right to obtain tokens with `aud=kubernetes` and placed it into `trustedPeers` of the
    `kubernetes` OAuth2Client, whose tokens kube-apiserver accepts.
    
    The value is now parsed as a boolean. Only 1, t, T, TRUE, true and True grant the
    capability. Any other value, including "false", "0", "yes", "enabled" and an empty
    string, disables it; unparseable values are rejected with a warning in the
    deckhouse Pod log naming the object and the offending value.
    
    Affected: clusters with a DexClient or DexAuthenticator that carries the annotation
    with a value other than a boolean true. Those objects lose access to the Kubernetes
    API on update, which for most of them is the behaviour their author intended.
    
    Before updating, run
    `kubectl get dexclient,dexauthenticator -A -o json | jq -r '.items[] | select(.metadata.annotations | to_entries[]? | select(.key | endswith("deckhouse.io/allow-access-to-kubernetes")) | .value | ascii_downcase | IN("1","t","true") | not) | "\(.kind)/\(.metadata.namespace)/\(.metadata.name)"'`
    and, for every object listed, either set the annotation to "true" if it genuinely needs
    Kubernetes API access, or remove the annotation to confirm it does not.
 - The `early-oom` DaemonSet in the `d8-cloud-instance-manager` namespace will be removed.
 - The `egress-gateway-agent` component will be restarted.
 - The `local-path-provisioner` Pod is restarted during the update. PV provisioning and teardown briefly pauses while the new Pod becomes `Ready`; existing volumes are not affected. If you use a custom `helperPod.yaml` template in the `local-path-config` ConfigMap, remove any unsupported security-sensitive settings before upgrading. Otherwise, the `local-path-provisioner` will reject the template after the update.
 - The `metallb` components (controller, speaker, l2lb) will be restarted.
 - The `node-local-dns` components will be restarted.
 - The `service-with-healthchecks` components (controller, agent) will be restarted.
 - The `service-with-healthchecks` status logic was heavily refactored to reduce API and etcd load. If you rely on `lastProbeTime` observability on every probe, explicitly enable `verboseStatus` in the module configuration.
 - The `vpa-recommender` pod is restarted and recommendations are recalculated with the new granularity.
    Memory recommendations will generally become lower (less over-provisioning), CPU recommendations become
    multiples of 10m. VPA objects with `updateMode: Auto`/`Recreate` may evict and recreate pods to apply
    the updated requests.
 - The cilium-hubble components (hubble-ui, hubble-relay) will restart after the update.
 - The cni-cilium components (cilium agent, operator) will restart after the update.
 - The grant webhooks are now removed together with the module. On a cluster where `multitenancy-manager` is already disabled at the update, the `cluster-objects-grants-defaulting` and `cluster-objects-grants-validator` webhook configurations left by earlier versions stay, and writes to grantable resources in project namespaces (for example, removing a PVC finalizer) keep failing with `service "multitenancy-manager" not found`. Delete them by hand:
    `d8 k delete mutatingwebhookconfiguration cluster-objects-grants-defaulting`
    `d8 k delete validatingwebhookconfiguration cluster-objects-grants-validator`
    Nothing has to be done on clusters where the module is enabled.
 - The kube-apiserver restarts on control plane nodes during the update.
 - The metallb components (controller, speaker, l2lb) will restart after the update.
 - The minimum supported version of Kubernetes is now 1.32. All control plane components will be restarted.
 - The next minor release turns each namespace outside a project into a project, after which the namespace is deleted only through its Project and the labels the module sets on it are changed only through the project, so tools that create and delete namespaces by themselves, for example, Argo CD, stop working. The update to that release stays pending while such a namespace is left. Before updating, choose one of two options, not both: disable the module if the cluster does not use projects (check with `d8 k get projects`, the default and deckhouse projects do not count), or change these tools to manage projects and only then add the projects.deckhouse.io/adopt annotation to the namespaces.
 - The node-local-dns DaemonSet pods will restart after the update.
 - This release fixes an issue where transient cluster DNS failures could cause the user-authz-webhook to restart, temporarily denying all Kubernetes API requests until DNS recovered.
 - Unsafe custom HelperPod settings in the `local-path-config` ConfigMap are no longer accepted. Default DKP installations are unaffected.
 - Upgrade does not recreate any node. NodeGroups that already have preemptible: true under the CAPI engine keep their current regular VMs; Machines created after the upgrade (scale-up, replacement) are preemptible, so such NodeGroups run mixed VMs until a full rollout (any rollout-triggering InstanceClass change or the manual-rollout-id annotation). Preemptible VMs are rotated every ~20h.
 - ValidatingAdmissionPolicy reserved-public-hosts-* is removed. Ingresses that were denied because they matched publicDomainTemplate are allowed again. settings.reservedPublicHosts in ModuleConfig deckhouse remains accepted and is ignored. Enforcement returns in a later release.
 - Values taken from `Project.spec.parameters` are now quoted where they are substituted into the
    shipped project templates, and a parameter that changes the structure of the rendered manifests
    rather than only their values is refused for any template, including custom ones. An administrator
    name may no longer contain control characters, and `clusterLogDestinationName` must be a Kubernetes
    object name or empty. Both are checked from the reconcile loop as well as at admission, so a
    project already carrying such a value goes into an error state on its next reconcile rather than
    at its next edit; the same holds for a custom template that turns a parameter into several objects
    or into YAML, which is refused when the project is created, edited, or reconciled with a change to
    apply. The module's admission policy now also matches CREATE, so objects labelled
    `heritage: multitenancy-manager` can only be created by the module itself.
 - Vertical Pod Autoscaler components will be restarted.
 - When using containerdV2, the performance of istio-cni breaks when mounting internal paths.
 - With `enableMultiTenancy` enabled in the `user-authz` settings, effective permissions now include both ClusterAuthorizationRule and Kubernetes RBAC permissions. Existing RoleBinding and ClusterRoleBinding objects that were previously ignored outside the ClusterAuthorizationRule scope may become effective after the upgrade. Review existing RBAC bindings for affected users and groups.
 - `d8:manage:permission:module:multitenancy-manager:edit` no longer grants write access to
    `projecttemplates`. A `ProjectTemplate` renders into a release applied by a ServiceAccount bound
    to `cluster-admin`, and its `spec.resourcesTemplate` is arbitrary, so authoring one is equivalent
    to holding `cluster-admin` and is not a module-level permission.
    
    Reading templates stays in `d8:manage:permission:module:multitenancy-manager:view`, and creating a
    `Project` on an existing template stays in the edit role. The legacy `ClusterAdmin` access level
    and the `kubeadm:cluster-admins` group keep the right. A subject that authored templates through
    the manager role has to be granted one of those instead.
 - `spec.oidc.scopes` items are now validated against `^\S+$` in both served versions of DexProvider. A scope containing whitespace could never work, because OAuth2 passes scopes as a space-delimited list, but it was previously admitted and silently broke authentication. Stored objects are not invalidated, however a DexProvider holding such a value is rejected on its next write until the value is corrected, which also affects a GitOps flow that reapplies the object unchanged.
 - cilium-agent pods are restarted on all nodes.
 - cni-flannel pods will be restarted.
 - kube-proxy pods will be restarted.
 - kube-scheduler will be restarted on all control-plane nodes.
    
    Pod placement changes only for pods that explicitly set `schedulerName: high-node-utilization`;
    the `default-scheduler` profile is not affected. Pods using this profile must declare resource
    `requests` — the scheduler scores nodes using `NonZeroRequested`, substituting 100m CPU / 200Mi
    memory for containers without requests, which makes bin packing operate on synthetic numbers.
 - metallb pods will be restarted.
 - network-policy-engine pods will be restarted.
 - node-controller, capi-controller-manager, machine-controller-manager and bashible-apiserver do not run on a master tainted with a key from `global.modules.placement.customTolerationKeys`. Remove such taints from the master NodeGroup before the update.
 - node-local-dns pods will be restarted.
 - simple-bridge pods will be restarted.

## Features


 - **[admission-policy-engine]** Added a ValidatingAdmissionPolicy that forbids removing Deckhouse finalizers containing `deckhouse.io`. [#21217](https://github.com/deckhouse/deckhouse/pull/21217)
 - **[admission-policy-engine]** Added a complex nodeAffinity selector for the Gatekeeper controller-manager. [#20656](https://github.com/deckhouse/deckhouse/pull/20656)
 - **[admission-policy-engine]** Added the `PodSecurityStandardsDefaultPolicyNotSet` alert that fires when the `install-data` ConfigMap is missing and the default PSS policy must be set explicitly in the ModuleConfig. [#23269](https://github.com/deckhouse/deckhouse/pull/23269)
 - **[admission-policy-engine]** Grant kubeadm:cluster-admins group granular full access to module CRDs via dedicated ClusterRole d8:admission-policy-engine:admin-kubeconfig. [#19420](https://github.com/deckhouse/deckhouse/pull/19420)
 - **[admission-policy-engine]** Refactored constraints and tests and added support for container-level SecurityPolicyException. [#18668](https://github.com/deckhouse/deckhouse/pull/18668)
 - **[admission-policy-engine]** Report the availability of the module components with alerts.
 - **[admission-policy-engine]** The `PodSecurityStandardsDefaultPolicyNotSet` alert now fires when `podSecurityStandards.defaultPolicy` isn't set and the `Privileged` policy is derived from the bootstrap version. The update to Deckhouse 1.78 is blocked until the policy is set explicitly.
    Deckhouse 1.78 makes `Baseline` the default PSS policy for all clusters.
    On clusters bootstrapped with a Deckhouse version lower than v1.55 or with an unknown bootstrap version, the `PodSecurityStandardsDefaultPolicyNotSet` alert fires, and the update to 1.78 is blocked until `settings.podSecurityStandards.defaultPolicy` is set explicitly in the `admission-policy-engine` ModuleConfig.
    To keep the current behavior, set `defaultPolicy: Privileged`. To switch to `Baseline` or `Restricted`, make sure that the workloads in non-system namespaces comply with the chosen policy first.
 - **[candi]** Added golang v1.27.0 [#22485](https://github.com/deckhouse/deckhouse/pull/22485)
 - **[candi]** Added oss.yaml files for cloud provider modules. [#18989](https://github.com/deckhouse/deckhouse/pull/18989)
 - **[candi]** Added support for Kubernetes 1.36 and discontinued support for Kubernetes 1.31. The default Kubernetes version was changed from 1.33 to 1.34. [#19623](https://github.com/deckhouse/deckhouse/pull/19623)
    The minimum supported version of Kubernetes is now 1.32. All control plane components will be restarted.
 - **[candi]** Added x-kubernetes-sensitive-data masking for sensitive fields. [#19634](https://github.com/deckhouse/deckhouse/pull/19634)
 - **[candi]** Base images updated to v3 [#23037](https://github.com/deckhouse/deckhouse/pull/23037)
 - **[candi]** Migrated node-manager (candi) builds to the unified builder with package manager and Go toolchain. [#19882](https://github.com/deckhouse/deckhouse/pull/19882)
 - **[cert-manager]** Add the `highAvailability` parameter to control the HA mode of the module independently of the global setting.
 - **[cert-manager]** Auto-enable cainjector when cluster resources require cert-manager CA injection annotations. [#19850](https://github.com/deckhouse/deckhouse/pull/19850)
 - **[cert-manager]** `cert-manager` uses the cluster-wide proxy server from the `proxy` parameter of `ClusterConfiguration`.
    In a cluster with the `proxy` parameter of `ClusterConfiguration` set, the `cert-manager` controller
    sends requests to the ACME server, HashiCorp Vault and the DNS provider APIs through the proxy server.
    The `HTTP-01` self-check also requests the domain through the proxy server.
    If the proxy server cannot reach the issuer or the public address of the cluster, add these addresses to `noProxy`.
 - **[cilium-hubble]** Added authorization to the Cilium Hubble UI. [#18895](https://github.com/deckhouse/deckhouse/pull/18895)
 - **[cilium-hubble]** Fixed securityContext and added a SecurityPolicyException. [#21545](https://github.com/deckhouse/deckhouse/pull/21545)
 - **[cloud-provider-aws]** Added oss.yaml files for cloud provider modules. [#18989](https://github.com/deckhouse/deckhouse/pull/18989)
 - **[cloud-provider-aws]** Migrated AWS to Cilium CNI by default for new clusters. [#19774](https://github.com/deckhouse/deckhouse/pull/19774)
 - **[cloud-provider-aws]** Migrated cloud-provider RBAC v1 `user-authz` ClusterRoles to a shared `helm-lib` template. [#19964](https://github.com/deckhouse/deckhouse/pull/19964)
 - **[cloud-provider-aws]** Migrated cloud-provider-aws builds to the unified builder with package manager and Go toolchain. [#19616](https://github.com/deckhouse/deckhouse/pull/19616)
 - **[cloud-provider-azure]** Added oss.yaml files for cloud provider modules. [#18989](https://github.com/deckhouse/deckhouse/pull/18989)
 - **[cloud-provider-azure]** Migrated Azure CCM and CDD deployments to shared lib-helm templates. [#19264](https://github.com/deckhouse/deckhouse/pull/19264)
 - **[cloud-provider-azure]** Migrated cloud-provider RBAC v1 `user-authz` ClusterRoles to a shared `helm-lib` template. [#19964](https://github.com/deckhouse/deckhouse/pull/19964)
 - **[cloud-provider-azure]** Migrated remaining cloud-provider Go artifact builds to the unified `builder/golang` image. [#20084](https://github.com/deckhouse/deckhouse/pull/20084)
 - **[cloud-provider-azure]** Migrated to Cilium CNI by default for new clusters. [#19807](https://github.com/deckhouse/deckhouse/pull/19807)
 - **[cloud-provider-dvp]** Add an option to disable the CCM LoadBalancer functionality via ConfigMap. [#21296](https://github.com/deckhouse/deckhouse/pull/21296)
 - **[cloud-provider-dvp]** Added live StorageClass migration for VM disks via DeckhouseMachine spec changes. [#19919](https://github.com/deckhouse/deckhouse/pull/19919)
 - **[cloud-provider-dvp]** Added oss.yaml files for cloud provider modules. [#18989](https://github.com/deckhouse/deckhouse/pull/18989)
 - **[cloud-provider-dvp]** Cleaned up LoadBalancer and ServiceWithHealthchecks resources during DVP cluster deletion. [#20078](https://github.com/deckhouse/deckhouse/pull/20078)
 - **[cloud-provider-dvp]** Enabled the security policy check and added SecurityPolicyException for DVP CSI and CCM. [#18873](https://github.com/deckhouse/deckhouse/pull/18873)
 - **[cloud-provider-dvp]** Migrated cloud-provider RBAC v1 `user-authz` ClusterRoles to a shared `helm-lib` template. [#19964](https://github.com/deckhouse/deckhouse/pull/19964)
 - **[cloud-provider-dvp]** Migrated module configuration from ProviderClusterConfiguration to ModuleConfig. [#20236](https://github.com/deckhouse/deckhouse/pull/20236)
    Cloud provider configuration for DKP clusters deployed in DVP needs to be migrated from ProviderClusterConfiguration to ModuleConfig settings. For migration instructions, refer to "Cluster and Infrastructure" in the DKP FAQ.
 - **[cloud-provider-dvp]** Migrated remaining cloud-provider Go artifact builds to the unified `builder/golang` image. [#20084](https://github.com/deckhouse/deckhouse/pull/20084)
 - **[cloud-provider-dynamix]** Added oss.yaml files for cloud provider modules. [#18989](https://github.com/deckhouse/deckhouse/pull/18989)
 - **[cloud-provider-dynamix]** Migrated Dynamix, GCP, and OpenStack templates to define from helm-lib. [#19267](https://github.com/deckhouse/deckhouse/pull/19267)
 - **[cloud-provider-dynamix]** Migrated cloud-provider RBAC v1 `user-authz` ClusterRoles to a shared `helm-lib` template. [#19964](https://github.com/deckhouse/deckhouse/pull/19964)
 - **[cloud-provider-dynamix]** Migrated remaining cloud-provider Go artifact builds to the unified `builder/golang` image. [#20084](https://github.com/deckhouse/deckhouse/pull/20084)
 - **[cloud-provider-gcp]** Added oss.yaml files for cloud provider modules. [#18989](https://github.com/deckhouse/deckhouse/pull/18989)
 - **[cloud-provider-gcp]** Migrated Dynamix, GCP, and OpenStack templates to define from helm-lib. [#19267](https://github.com/deckhouse/deckhouse/pull/19267)
 - **[cloud-provider-gcp]** Migrated cloud-provider RBAC v1 `user-authz` ClusterRoles to a shared `helm-lib` template. [#19964](https://github.com/deckhouse/deckhouse/pull/19964)
 - **[cloud-provider-gcp]** Migrated remaining cloud-provider Go artifact builds to the unified `builder/golang` image. [#20084](https://github.com/deckhouse/deckhouse/pull/20084)
 - **[cloud-provider-gcp]** Migrated to Cilium CNI by default for new clusters. [#19807](https://github.com/deckhouse/deckhouse/pull/19807)
 - **[cloud-provider-huaweicloud]** Added oss.yaml files for cloud provider modules. [#18989](https://github.com/deckhouse/deckhouse/pull/18989)
 - **[cloud-provider-huaweicloud]** Bumped the CAPI provider to cluster-api v1.12 and fixed the Machine initialization contract. [#20723](https://github.com/deckhouse/deckhouse/pull/20723)
 - **[cloud-provider-huaweicloud]** Migrated cloud-provider RBAC v1 `user-authz` ClusterRoles to a shared `helm-lib` template. [#19964](https://github.com/deckhouse/deckhouse/pull/19964)
 - **[cloud-provider-huaweicloud]** Migrated remaining cloud-provider Go artifact builds to the unified `builder/golang` image. [#20084](https://github.com/deckhouse/deckhouse/pull/20084)
 - **[cloud-provider-huaweicloud]** Switched Huawei Cloud to OpenTofu mode with terraform-state migration in terraform-manager. [#19647](https://github.com/deckhouse/deckhouse/pull/19647)
 - **[cloud-provider-openstack]** Added CAPI support for the OpenStack cloud provider. [#20515](https://github.com/deckhouse/deckhouse/pull/20515)
 - **[cloud-provider-openstack]** Added oss.yaml files for cloud provider modules. [#18989](https://github.com/deckhouse/deckhouse/pull/18989)
 - **[cloud-provider-openstack]** Migrated Dynamix, GCP, and OpenStack templates to define from helm-lib. [#19267](https://github.com/deckhouse/deckhouse/pull/19267)
 - **[cloud-provider-openstack]** Migrated cloud-provider RBAC v1 `user-authz` ClusterRoles to a shared `helm-lib` template. [#19964](https://github.com/deckhouse/deckhouse/pull/19964)
 - **[cloud-provider-openstack]** Migrated remaining cloud-provider Go artifact builds to the unified `builder/golang` image. [#20084](https://github.com/deckhouse/deckhouse/pull/20084)
 - **[cloud-provider-openstack]** Switched OpenStack to OpenTofu mode with terraform-state migration in terraform-manager. [#19381](https://github.com/deckhouse/deckhouse/pull/19381)
 - **[cloud-provider-vcd]** Added oss.yaml files for cloud provider modules. [#18989](https://github.com/deckhouse/deckhouse/pull/18989)
 - **[cloud-provider-vcd]** Added support for setting a predefined VCD LoadBalancer IP via Service annotation. [#19953](https://github.com/deckhouse/deckhouse/pull/19953)
 - **[cloud-provider-vcd]** Migrated Dynamix, GCP, and OpenStack templates to define from helm-lib. [#19267](https://github.com/deckhouse/deckhouse/pull/19267)
 - **[cloud-provider-vcd]** Migrated cloud-provider RBAC v1 `user-authz` ClusterRoles to a shared `helm-lib` template. [#19964](https://github.com/deckhouse/deckhouse/pull/19964)
 - **[cloud-provider-vcd]** Migrated from Terraform to OpenTofu. [#19594](https://github.com/deckhouse/deckhouse/pull/19594)
 - **[cloud-provider-vcd]** Migrated remaining cloud-provider Go artifact builds to the unified `builder/golang` image. [#20084](https://github.com/deckhouse/deckhouse/pull/20084)
 - **[cloud-provider-vcd]** Migrated the VCD CAPI provider to cluster-api v1.12 with the v1beta2 contract. [#18518](https://github.com/deckhouse/deckhouse/pull/18518)
 - **[cloud-provider-vsphere]** Added oss.yaml files for cloud provider modules. [#18989](https://github.com/deckhouse/deckhouse/pull/18989)
 - **[cloud-provider-vsphere]** Enabled the security policy check and added SecurityPolicyException rendering for vSphere CCM and CSI components. [#18905](https://github.com/deckhouse/deckhouse/pull/18905)
 - **[cloud-provider-vsphere]** Migrated cloud-provider RBAC v1 `user-authz` ClusterRoles to a shared `helm-lib` template. [#19964](https://github.com/deckhouse/deckhouse/pull/19964)
 - **[cloud-provider-vsphere]** Migrated from Terraform to OpenTofu. [#19645](https://github.com/deckhouse/deckhouse/pull/19645)
 - **[cloud-provider-vsphere]** Migrated remaining cloud-provider Go artifact builds to the unified `builder/golang` image. [#20084](https://github.com/deckhouse/deckhouse/pull/20084)
 - **[cloud-provider-yandex]** Add ru-central1-f zone support via explicit zone selection with a four-zone limit.
    Existing clusters are unaffected; the default zone set (ru-central1-a, ru-central1-b, ru-central1-d, ru-central1-e) is statically pinned. To use ru-central1-f, list it in `zones` instead of one of the default zones; the dropped zone's subnet is replaced by a new subnet in ru-central1-f and the nodes in it are recreated.
 - **[cloud-provider-yandex]** Add ru-central1-f zone support via explicit zone selection with a four-zone limit.
 - **[cloud-provider-yandex]** Added CAPI support for the Yandex provider. [#19432](https://github.com/deckhouse/deckhouse/pull/19432)
 - **[cloud-provider-yandex]** Added oss.yaml files for cloud provider modules. [#18989](https://github.com/deckhouse/deckhouse/pull/18989)
 - **[cloud-provider-yandex]** Enabled the security policy check and added SecurityPolicyException rendering for Yandex CCM and CSI components. [#18899](https://github.com/deckhouse/deckhouse/pull/18899)
 - **[cloud-provider-yandex]** Migrated cloud-provider RBAC v1 `user-authz` ClusterRoles to a shared `helm-lib` template. [#19964](https://github.com/deckhouse/deckhouse/pull/19964)
 - **[cloud-provider-yandex]** Migrated remaining cloud-provider Go artifact builds to the unified `builder/golang` image. [#20084](https://github.com/deckhouse/deckhouse/pull/20084)
 - **[cloud-provider-zvirt]** Added oss.yaml files for cloud provider modules. [#18989](https://github.com/deckhouse/deckhouse/pull/18989)
 - **[cloud-provider-zvirt]** Enabled the security policy check and added SecurityPolicyException rendering for zVirt CCM and CSI components. [#18902](https://github.com/deckhouse/deckhouse/pull/18902)
 - **[cloud-provider-zvirt]** Migrated cloud-provider RBAC v1 `user-authz` ClusterRoles to a shared `helm-lib` template. [#19964](https://github.com/deckhouse/deckhouse/pull/19964)
 - **[cloud-provider-zvirt]** Migrated remaining cloud-provider Go artifact builds to the unified `builder/golang` image. [#20084](https://github.com/deckhouse/deckhouse/pull/20084)
 - **[cni-cilium]** Added RBACv1 roles (User and ClusterEditor) for HubbleMonitoringConfig resource. [#19629](https://github.com/deckhouse/deckhouse/pull/19629)
 - **[cni-cilium]** Added a CVE-2026-98432 mitigation that filters IPv4 TCP SYN packets with IP options in the host and pod network namespaces (`ipv4OptionsGuard`; `Enforce` for new clusters, `Audit` for existing ones).
    Cilium agent pods will be restarted. With DSR, the DSR IPv4 option is stripped before the packet reaches the pod.
 - **[cni-cilium]** Added an alert and a release requirement that block the Cilium update while CiliumNetworkPolicy or CiliumClusterwideNetworkPolicy objects use the `fromRequires` or `toRequires` fields.
 - **[cni-cilium]** Disabled BPF trace events by default. [#19997](https://github.com/deckhouse/deckhouse/pull/19997)
 - **[cni-cilium]** Fixed securityContext and added a SecurityPolicyException. [#21545](https://github.com/deckhouse/deckhouse/pull/21545)
 - **[cni-cilium]** Reduced the CPU load in cilium-agent with hubble enabled. [#19669](https://github.com/deckhouse/deckhouse/pull/19669)
 - **[cni-flannel]** Added a CVE-2026-98432 mitigation that filters IPv4 TCP SYN packets with IP options in the host and pod network namespaces (`ipv4OptionsGuard`; `Enforce` for new clusters, `Audit` for existing ones).
    Flannel pods will be restarted.
 - **[cni-flannel]** Fixed securityContext and added SecurityPolicyException [#21709](https://github.com/deckhouse/deckhouse/pull/21709)
 - **[cni-simple-bridge]** Added a CVE-2026-98432 mitigation that filters IPv4 TCP SYN packets with IP options in the host and pod network namespaces (`ipv4OptionsGuard`; `Enforce` for new clusters, `Audit` for existing ones).
    simple-bridge pods will be restarted.
 - **[common]** Add token_namespace and token_name labels to serviceaccount_stale_tokens_total kube-apiserver metric [#19506](https://github.com/deckhouse/deckhouse/pull/19506)
 - **[common]** Added a Kubernetes scheduler patch that prevents scheduling pods onto nodes during graceful shutdown. [#20264](https://github.com/deckhouse/deckhouse/pull/20264)
 - **[common]** Added opt-in ACL-filtered cross-namespace listing for `d8 k get -A --scope=...` so users without cluster-wide RBAC get filtered results instead of 403. [#21206](https://github.com/deckhouse/deckhouse/pull/21206)
    kube-apiserver image is rebuilt; control-plane components restart during the update.
 - **[common]** Added oss.yaml files for cloud provider modules. [#18989](https://github.com/deckhouse/deckhouse/pull/18989)
 - **[common]** Added real-time namespace watching via `d8 k get ns -w`. [#21101](https://github.com/deckhouse/deckhouse/pull/21101)
 - **[common]** Added real-time support for `d8 k get ns -w`. [#19676](https://github.com/deckhouse/deckhouse/pull/19676)
 - **[common]** Updated the Ingress NGINX Controller file system layout and added the `validationIsolationMode` setting. [#18145](https://github.com/deckhouse/deckhouse/pull/18145)
    All Ingress NGINX Controller pods will be restarted.
 - **[control-plane-manager]** Added periodic etcd defragmentation with a configurable schedule via ModuleConfig. [#20575](https://github.com/deckhouse/deckhouse/pull/20575)
 - **[control-plane-manager]** Added the ControlPlaneNode and ControlPlaneOperation resources for monitoring and managing control plane updates. [#17798](https://github.com/deckhouse/deckhouse/pull/17798)
    All control plane components will be restarted.
 - **[control-plane-manager]** Control-plane resource requests can now be configured in ModuleConfig control-plane-manager. [#20127](https://github.com/deckhouse/deckhouse/pull/20127)
 - **[control-plane-manager]** Extend d8:control-plane-manager:admin-kubeconfig-supplement with granular permissions for standard Kubernetes resources not covered by user-authz:cluster-admin. [#19420](https://github.com/deckhouse/deckhouse/pull/19420)
 - **[control-plane-manager]** Moved the encryptionAlgorithm parameter to the control-plane-manager ModuleConfig. [#20497](https://github.com/deckhouse/deckhouse/pull/20497)
 - **[control-plane-manager]** Publish API ingress settings are moved to control-plane-manager module, ingress resource is moved to kube-system namespace. [#18628](https://github.com/deckhouse/deckhouse/pull/18628)
 - **[control-plane-manager]** The basic audit policy logs Pod status updates from kubelet with the request body, so container terminations and their reasons get into the audit log.
 - **[deckhouse-controller]** Added mechanism for blocking deckhouse release if cluster have alerts with high severity. [#20616](https://github.com/deckhouse/deckhouse/pull/20616)
 - **[deckhouse-controller]** Added resource grant resolving. [#20841](https://github.com/deckhouse/deckhouse/pull/20841)
 - **[deckhouse-controller]** When an Application is deleted, Deckhouse also deletes the objects of the kinds listed in the package's `orphanResources` value that the application left in its namespace.
 - **[deckhouse-controller]** harden migrated modules check [#20949](https://github.com/deckhouse/deckhouse/pull/20949)
 - **[deckhouse]** Add package health monitor. [#19711](https://github.com/deckhouse/deckhouse/pull/19711)
 - **[deckhouse]** Added a beforeDeleteHelm hook binding for packages. [#21344](https://github.com/deckhouse/deckhouse/pull/21344)
 - **[deckhouse]** Added a conditions summary to applications. [#20273](https://github.com/deckhouse/deckhouse/pull/20273)
 - **[deckhouse]** Added a newly-found versions counter to PackageRepositoryOperation. [#19929](https://github.com/deckhouse/deckhouse/pull/19929)
 - **[deckhouse]** Added localized disable messages to modules and packages. [#20791](https://github.com/deckhouse/deckhouse/pull/20791)
 - **[deckhouse]** Added maintenance mode for applications. [#21173](https://github.com/deckhouse/deckhouse/pull/21173)
 - **[deckhouse]** Added publicDomainTemplate for the application platform. [#21052](https://github.com/deckhouse/deckhouse/pull/21052)
 - **[deckhouse]** Added the x-deckhouse-ui-order extension to application package settings schemas. [#21465](https://github.com/deckhouse/deckhouse/pull/21465)
 - **[deckhouse]** Added the x-deckhouse-ui-validation-description extension to application package settings schemas. [#21495](https://github.com/deckhouse/deckhouse/pull/21495)
 - **[deckhouse]** Allowed specific experimental modules via allowedExperimentalModules. [#20582](https://github.com/deckhouse/deckhouse/pull/20582)
 - **[deckhouse]** Application status now exposes endpoints (`status.urls` with `url` and `description`) collected from chart Ingresses annotated with `packages.deckhouse.io/application-endpoint`. [#21104](https://github.com/deckhouse/deckhouse/pull/21104)
 - **[deckhouse]** Check registry pagination to enable incremental scan. [#18898](https://github.com/deckhouse/deckhouse/pull/18898)
 - **[deckhouse]** Export module versions to DOP via mm_module_enabled. [#19290](https://github.com/deckhouse/deckhouse/pull/19290)
 - **[deckhouse]** Made the `settings.bundle` parameter immutable after the cluster is deployed. [#20557](https://github.com/deckhouse/deckhouse/pull/20557)
 - **[deckhouse]** Make packages nelm operation timeout configurable [#21621](https://github.com/deckhouse/deckhouse/pull/21621)
 - **[deckhouse]** Makes CCM create NPs on every lb creation while using networkPolicy - Restricted
 - **[deckhouse]** Packages cleanup orphan nelm releases. [#19773](https://github.com/deckhouse/deckhouse/pull/19773)
 - **[deckhouse]** Reserved the d8a- prefix for Deckhouse application objects. [#21431](https://github.com/deckhouse/deckhouse/pull/21431)
 - **[deckhouse]** Rework D8DeckhouseQueueIsHung alert with queue head info and severity based on module criticality. [#20476](https://github.com/deckhouse/deckhouse/pull/20476)
 - **[deckhouse]** Surface scan results on PackageRepository status. [#20279](https://github.com/deckhouse/deckhouse/pull/20279)
 - **[deckhouse]** The PackageRepositoryOperation type field now uses an enum. [#19951](https://github.com/deckhouse/deckhouse/pull/19951)
 - **[deckhouse]** Until an Application or a Module is installed, `Installed` is the only condition it reports; the other conditions appear once `Installed` becomes `True`.
 - **[deckhouse]** Webhook-handler will reload exited shell-operator now. [#19592](https://github.com/deckhouse/deckhouse/pull/19592)
 - **[descheduler]** Added a DRS-Lens Grafana dashboard showing the workload happiness score. [#21143](https://github.com/deckhouse/deckhouse/pull/21143)
 - **[dhctl]** Add global flag dhctl, improve interactive logging. [#19879](https://github.com/deckhouse/deckhouse/pull/19879)
 - **[dhctl]** Added a log area to the interactive mode of dhctl. [#20351](https://github.com/deckhouse/deckhouse/pull/20351)
 - **[dhctl]** Added a preflight check for cloud disk name length. [#20029](https://github.com/deckhouse/deckhouse/pull/20029)
 - **[dhctl]** Added basic OpenTelemetry support to dhctl. [#19738](https://github.com/deckhouse/deckhouse/pull/19738)
 - **[dhctl]** Added bootstrap support with the `Local` registry mode. [#18262](https://github.com/deckhouse/deckhouse/pull/18262)
 - **[dhctl]** Added bundle-specific system requirements to preflight validation. [#21408](https://github.com/deckhouse/deckhouse/pull/21408)
 - **[dhctl]** Added deprecation warnings in dhctl for deprecated fields in resources. [#21273](https://github.com/deckhouse/deckhouse/pull/21273)
 - **[dhctl]** Added support in `dhctl` for working with a dependency image and invoking a validator shipped with the cloud provider module. [#20236](https://github.com/deckhouse/deckhouse/pull/20236)
    Cloud provider configuration for DKP clusters deployed in DVP needs to be migrated from ProviderClusterConfiguration to ModuleConfig settings. For migration instructions, refer to "Cluster and Infrastructure" in the DKP FAQ.
 - **[dhctl]** Generate cni-* ModuleConfig from each cloud provider's candi/cni-bootstrap.yml at bootstrap, with user-override confirmation and gRPC inspection (Validation.ConfigExtender). [#20143](https://github.com/deckhouse/deckhouse/pull/20143)
 - **[dhctl]** Improved the preflight check for the deckhouse user. [#19431](https://github.com/deckhouse/deckhouse/pull/19431)
 - **[dhctl]** Logging refactoring for dhctl. [#19422](https://github.com/deckhouse/deckhouse/pull/19422)
 - **[dhctl]** Switched the default SSH implementation in dhctl to gossh. [#21256](https://github.com/deckhouse/deckhouse/pull/21256)
 - **[docs]** Added a new security events documentation page. [#19706](https://github.com/deckhouse/deckhouse/pull/19706)
 - **[docs]** Added oss.yaml files for cloud provider modules. [#18989](https://github.com/deckhouse/deckhouse/pull/18989)
 - **[istio]** Add ambient waypoint support with RBAC fixes for Gateway API resources. [#19841](https://github.com/deckhouse/deckhouse/pull/19841)
 - **[istio]** Add explicit configuration option `ambient.enabled` to manage Istio ambient mesh. [#19318](https://github.com/deckhouse/deckhouse/pull/19318)
 - **[istio]** Added Istio v1.27 OpenAPI support and operator-free compatibility hooks. [#20757](https://github.com/deckhouse/deckhouse/pull/20757)
 - **[istio]** Added a threat model for CE and EE editions. [#20435](https://github.com/deckhouse/deckhouse/pull/20435)
 - **[istio]** Added deploy dependencies for Istio webhook configurations. [#20992](https://github.com/deckhouse/deckhouse/pull/20992)
 - **[istio]** Added support for an extra root CA for JWKS fetching in Istio. [#20567](https://github.com/deckhouse/deckhouse/pull/20567)
 - **[istio]** Added support for custom annotations on the Istio Ingress Gateway controller. [#20486](https://github.com/deckhouse/deckhouse/pull/20486)
 - **[istio]** Added support for custom extension providers. [#20685](https://github.com/deckhouse/deckhouse/pull/20685)
 - **[istio]** Added the WaypointInstance CRD and waypoint-controller for Istio waypoint proxy management. [#20188](https://github.com/deckhouse/deckhouse/pull/20188)
 - **[istio]** Added the alliance-healthcheck component to monitor inter-cluster connectivity. [#19006](https://github.com/deckhouse/deckhouse/pull/19006)
 - **[istio]** Changed the API-proxy VPA update mode to avoid work interruption. [#19602](https://github.com/deckhouse/deckhouse/pull/19602)
 - **[istio]** Changed the preferred Istio default subdomain for metadata-exporter. [#19299](https://github.com/deckhouse/deckhouse/pull/19299)
    matadata-exporter pod will be restarted
 - **[istio]** Enabled HBONE support on sidecar proxies when ambient mode is enabled. [#19715](https://github.com/deckhouse/deckhouse/pull/19715)
 - **[istio]** Implemented graceful metadata secret renewal for multiclusters. [#19278](https://github.com/deckhouse/deckhouse/pull/19278)
 - **[istio]** Implemented the Istio Telemetry API. [#19636](https://github.com/deckhouse/deckhouse/pull/19636)
 - **[istio]** Modernized IngressIstioController gateway manifests and added client network topology configuration. [#21304](https://github.com/deckhouse/deckhouse/pull/21304)
    Existing IngressIstioController gateway DaemonSets are rolled out after upgrade. Default static resource requests change from 350m CPU/500Mi memory to 100m CPU/128Mi memory; default VPA bounds change to 100m–1000m CPU and 128Mi–2000Mi memory. Set explicit resourcesRequests values before upgrading if the previous sizing must be retained.
 - **[istio]** Updated the Istio module documentation for automatic data plane upgrades. [#20817](https://github.com/deckhouse/deckhouse/pull/20817)
 - **[keepalived]** Fixed securityContext and added SecurityPolicyException [#21713](https://github.com/deckhouse/deckhouse/pull/21713)
 - **[kube-proxy]** Fixed securityContext and added SecurityPolicyException [#21710](https://github.com/deckhouse/deckhouse/pull/21710)
 - **[metallb]** Added RBACv1 roles (User and ClusterAdmin) for MetalLoadBalancerClass resource. [#19627](https://github.com/deckhouse/deckhouse/pull/19627)
 - **[metallb]** Refactored BGP configuration to use dedicated CRDs (MetalLoadBalancerPool, MetalLoadBalancerBGPPeer, MetalLoadBalancerConfiguration) instead of ModuleConfig. [#18660](https://github.com/deckhouse/deckhouse/pull/18660)
    In the `metallb` module, BGP configuration was migrated from ModuleConfig to dedicated custom resources. Existing configuration is migrated automatically during the update. Before editing the generated resources, disable further migration by updating the ModuleConfig version. Afterwards, remove the obsolete BGP settings from the ModuleConfig. See the module documentation for details.
 - **[multitenancy-manager]** A new alert warns about a user project template named `simple`, which the built-in template of the same name overwrites after the update.
 - **[multitenancy-manager]** Cluster resource grants — control which cluster-scoped resources a project may use, set per-project defaults, and cap usage with object quotas. [#20520](https://github.com/deckhouse/deckhouse/pull/20520)
 - **[multitenancy-manager]** Cluster resource grants — split governed-resource definitions from validation/defaulting reference paths so any module can register a path; object quota delegated to Kubernetes ResourceQuota. [#20611](https://github.com/deckhouse/deckhouse/pull/20611)
 - **[multitenancy-manager]** Grant kubeadm:cluster-admins group granular full access to module CRDs via dedicated ClusterRole d8:multitenancy-manager:admin-kubeconfig. [#19420](https://github.com/deckhouse/deckhouse/pull/19420)
 - **[multitenancy-manager]** The new D8NamespaceToBeAdopted alert names each namespace outside a project that the next release turns into a project of its own, and the update to that release waits until no such namespace is left.
    The next minor release turns each namespace outside a project into a project, after which the namespace is deleted only through its Project and the labels the module sets on it are changed only through the project, so tools that create and delete namespaces by themselves, for example, Argo CD, stop working. The update to that release stays pending while such a namespace is left. Before updating, choose one of two options, not both: disable the module if the cluster does not use projects (check with `d8 k get projects`, the default and deckhouse projects do not count), or change these tools to manage projects and only then add the projects.deckhouse.io/adopt annotation to the namespaces.
 - **[network-gateway]** Fixed securityContext and added SecurityPolicyException [#21712](https://github.com/deckhouse/deckhouse/pull/21712)
 - **[network-policy-engine]** Fixed securityContext and added SecurityPolicyException [#21711](https://github.com/deckhouse/deckhouse/pull/21711)
 - **[node-local-dns]** Implemented a new `nodeLocalDns` option to disable IPv6 DNS resolving. [#19282](https://github.com/deckhouse/deckhouse/pull/19282)
 - **[node-manager]** Add cluster-autoscaler 1.35 support with ported Deckhouse patches and CVE dependency bumps. [#21821](https://github.com/deckhouse/deckhouse/pull/21821)
 - **[node-manager]** Added Instance API v1alpha2 with a unified machine and bashible status model. [#18795](https://github.com/deckhouse/deckhouse/pull/18795)
 - **[node-manager]** Added a release requirement that can block updates while nodes are still running containerd v1.x. [#22015](https://github.com/deckhouse/deckhouse/pull/22015)
 - **[node-manager]** Added an e2e test for cluster-autoscaler. [#18817](https://github.com/deckhouse/deckhouse/pull/18817)
 - **[node-manager]** Alert when a NodeGroup uses the deprecated built-in GPU support while the `gpu` module is disabled.
 - **[node-manager]** Moved CAPI v1beta2 management into node-controller. [#20682](https://github.com/deckhouse/deckhouse/pull/20682)
 - **[node-manager]** Removed `early-oom` component from the `node-manager` module. [#20806](https://github.com/deckhouse/deckhouse/pull/20806)
    The `early-oom` DaemonSet in the `d8-cloud-instance-manager` namespace will be removed.
 - **[registry-packages-proxy]** Added handling of deckhouse-cli artefacts to registry-packages-proxy. [#20025](https://github.com/deckhouse/deckhouse/pull/20025)
 - **[registry-packages-proxy]** Made CLI image pulls in registry-packages-proxy platform-aware. [#20795](https://github.com/deckhouse/deckhouse/pull/20795)
 - **[registry-packages-proxy]** Served the plugin contract from the image manifest in registry-packages-proxy. [#20800](https://github.com/deckhouse/deckhouse/pull/20800)
 - **[registry]** Added bootstrap support with the `Local` registry mode. [#18262](https://github.com/deckhouse/deckhouse/pull/18262)
 - **[registry]** Migration part of new registry implementation. [#23049](https://github.com/deckhouse/deckhouse/pull/23049)
 - **[registrypackages]** Added oss.yaml files for cloud provider modules. [#18989](https://github.com/deckhouse/deckhouse/pull/18989)
 - **[registrypackages]** Added patches for containerd 2.2.3 with integrity logic. [#19076](https://github.com/deckhouse/deckhouse/pull/19076)
 - **[registrypackages]** Added patches for containerd 2.2.4 with integrity logic. [#20298](https://github.com/deckhouse/deckhouse/pull/20298)
 - **[registrypackages]** Fixed containerd patches for the integrity feature when using a custom CA. [#20845](https://github.com/deckhouse/deckhouse/pull/20845)
 - **[service-with-healthchecks]** Added RBACv1 roles (User and Editor) for ServiceWithHealthchecks resource. [#19625](https://github.com/deckhouse/deckhouse/pull/19625)
 - **[user-authn]** Added the DexProviderCheck resource for on-demand connectivity and credential diagnostics of Dex authentication providers. [#20319](https://github.com/deckhouse/deckhouse/pull/20319)
 - **[user-authn]** Brute-force protection for Dex — per-IP rate limit on password endpoints and account lockout for LDAP/Crowd connectors. [#19542](https://github.com/deckhouse/deckhouse/pull/19542)
 - **[user-authn]** DexAuthenticator logins, logouts, failed and denied logins, CSRF mismatches and failed session refreshes are delivered as security events when the `security-events-manager` module is enabled.
 - **[user-authn]** Grant kubeadm:cluster-admins group granular full access to module CRDs via dedicated ClusterRole d8:user-authn:admin-kubeconfig. [#19420](https://github.com/deckhouse/deckhouse/pull/19420)
 - **[user-authn]** Reconcile users, passwords, operations, and Dex provider checks in a dedicated controller instead of module hooks. [#22361](https://github.com/deckhouse/deckhouse/pull/22361)
 - **[user-authn]** Update the Dex authentication page to the new Deckhouse branding, with light and dark themes selected by the user's system settings. [#23155](https://github.com/deckhouse/deckhouse/pull/23155)
 - **[user-authn]** UserOperation audit logs record the initiator admin's email from the deckhouse.io/initiator annotation, along with the operation type and the target user. [#20281](https://github.com/deckhouse/deckhouse/pull/20281)
 - **[user-authn]** UserOperation supports permanent user locks via spec.lock.permanent. [#20281](https://github.com/deckhouse/deckhouse/pull/20281)
 - **[user-authz]** Added alert and DKP 1.78 release requirement for custom roles of the legacy experimental RBACv2 scheme. [#21381](https://github.com/deckhouse/deckhouse/pull/21381)
    Custom roles of the legacy experimental RBACv2 scheme must be migrated to the new `d8:custom:*` scheme before upgrading to DKP 1.78. The `D8UserAuthzLegacyRBACv2CustomRoleFound` alert identifies affected roles. Refer to the `user-authz` module FAQ for migration instructions.
 - **[user-authz]** Grant kubeadm:cluster-admins group granular full access to module CRDs via dedicated ClusterRole d8:user-authz:admin-kubeconfig. [#19420](https://github.com/deckhouse/deckhouse/pull/19420)
 - **[user-authz]** New `D8UserAuthzLimitNamespacesEntryNeedsRewrite` and `D8UserAuthzLimitNamespacesEntryInvalid` alerts report ClusterAuthorizationRule `limitNamespaces` entries that are anchored only in part or are not valid regular expressions.
 - **[user-authz]** Occupying an identity that already carries a grant, or writing a ClusterAuthorizationRule, now requires covering permissions or an explicit can-assign range.
    A subject who can manage Users or Groups cannot delete or recreate an identity
    whose email or group name already carries roles they cannot assign. The same
    subject cannot create or update a ClusterAuthorizationRule whose accessLevel
    or additionalRoles sit outside their can-assign range. A security subsystem
    manager can still assign ClusterAdmin and cannot assign SuperAdmin.
    The collision annotation does not bypass this check. GitOps ServiceAccounts
    that are not exempt cannot create a User after a SuperAdmin CAR for that email.
 - **[user-authz]** The new `D8UserAuthzLegacyRBACv2CapabilityBindingFound` alert lists the bindings to built-in capabilities that the next minor release renames without aliases, and names the new name of each capability.
 - **[user-authz]** The new `D8UserAuthzLegacyRBACv2CustomCapabilityFound` alert lists custom capabilities that extend the namespace roles only through labels the next role scheme does not select.
 - **[vertical-pod-autoscaler]** Upgrade Vertical Pod Autoscaler to v1.7.0. [#21387](https://github.com/deckhouse/deckhouse/pull/21387)
    Vertical Pod Autoscaler components will be restarted.

## Fixes


 - **[admission-policy-engine]** Admission policies are now evaluated for ephemeral containers added with `kubectl debug`. [#22401](https://github.com/deckhouse/deckhouse/pull/22401)
    Containers attached through the `pods/ephemeralcontainers` subresource were not seen by
    the module's webhook, so no policy was evaluated for them: SecurityPolicy, OperationPolicy,
    Pod Security Standards and image signature verification were all bypassed by `kubectl debug`.
    After the update these requests are validated.
    
    On clusters with restricted Pod Security Standards, `deny-exec` or strict SecurityPolicy,
    typical debug images (root user, writable root filesystem, interactive `-it`) will now be
    rejected. Adjust the policies or use a SecurityPolicyException for the namespaces where
    debugging must stay available.
    
    The webhook uses `failurePolicy: Fail`, so while Gatekeeper is unavailable `kubectl debug`
    will not work in user namespaces. System namespaces are excluded from the webhook and are
    not affected.
 - **[admission-policy-engine]** An unavailable Gatekeeper no longer blocks system components in namespaces that opted into security policy checks, which could deadlock the cluster together with the CNI agent.
 - **[admission-policy-engine]** Bumped ratify to 1.4.1 and fixed DMT allowing multiple oss.yaml files. [#20797](https://github.com/deckhouse/deckhouse/pull/20797)
 - **[admission-policy-engine]** Changed the default PSS policy to Baseline for unrecognized Deckhouse versions. [#19663](https://github.com/deckhouse/deckhouse/pull/19663)
 - **[admission-policy-engine]** Changed the label for container SecurityPolicyExceptions. [#20678](https://github.com/deckhouse/deckhouse/pull/20678)
 - **[admission-policy-engine]** Disabling the module deletes the webhook configurations before Gatekeeper, so the uninstall no longer blocks `exec` and the Deckhouse queue.
 - **[admission-policy-engine]** Enforce the host-network restriction when allowed host ports are unspecified.
    Before updating, review SecurityPolicy resources that set allowHostNetwork: false without allowedHostPorts.
    In releases 1.77.0–1.77.10, these policies did not reject pods using hostNetwork.
    After updating, creating or recreating such pods is denied. Existing running pods are not evicted.
    Remove hostNetwork from the workloads, or explicitly set allowHostNetwork: true if host networking is intended.
 - **[admission-policy-engine]** Fix reporting of Gatekeeper provider and mutator statuses.
 - **[admission-policy-engine]** Fixed CVE-2026-114437 in `github.com/go-chi/chi/v5` and CVE-2026-63209 in `github.com/klauspost/compress`.
 - **[admission-policy-engine]** Fixed CVE-2026-116585, CVE-2026-116586 and CVE-2026-116587 in `github.com/go-jose/go-jose/v4` and CVE-2026-78661 and CVE-2026-97045 in `golang.org/x/net`.
 - **[admission-policy-engine]** Fixed CVE-2026-128085 in `go.opentelemetry.io/otel/sdk` and CVE-2026-128085 in `go.opentelemetry.io/otel/trace`.
 - **[admission-policy-engine]** Fixed CVE-2026-78659, CVE-2026-78660, CVE-2026-78663, CVE-2026-78669 and CVE-2026-97032 in `golang.org/x/net` and CVE-2026-56851 in `golang.org/x/text`.
 - **[admission-policy-engine]** Fixed CVE-2026-85280 in `github.com/go-openapi/swag/yamlutils` and CVE-2026-116591 in `github.com/klauspost/compress`.
 - **[admission-policy-engine]** Fixed CVE-2026-97044 and CVE-2026-97047 in `golang.org/x/net`.
 - **[admission-policy-engine]** Fixed CVEs in the `gatekeeper` and `ratify` images. [#23321](https://github.com/deckhouse/deckhouse/pull/23321)
 - **[admission-policy-engine]** Fixed Gatekeeper policies for `kubectl exec` and `kubectl attach` being skipped in user namespaces.
    Exec and attach requests in user namespaces reach Gatekeeper again, as in Deckhouse 1.73 and 1.74.
    Every constraint that matches them is evaluated again, including a constraint without `match.kinds`
    or with `kinds: ["*"]` whose policy does not check `input.review.operation`.
    Before updating, check that such constraints do not deny `kubectl exec` and `kubectl attach`
    for users who need them.
 - **[admission-policy-engine]** Fixed the constraint-template check for the AssignImage CRD. [#20782](https://github.com/deckhouse/deckhouse/pull/20782)
 - **[admission-policy-engine]** Fixed the default Pod Security Standards (PSS) policy being switched to `Baseline` without notice when the bootstrap version in the `d8-system/install-data` ConfigMap is empty or invalid. Such clusters now get the `Privileged` policy.
    Clusters whose `d8-system/install-data` ConfigMap holds an empty or invalid version and whose `podSecurityStandards.defaultPolicy` isn't set were switched to the `Baseline` default PSS policy in 1.77.
    After the update, the default policy on these clusters becomes less strict: it is switched back to `Privileged`.
    To keep the `Baseline` policy, set `settings.podSecurityStandards.defaultPolicy: Baseline` explicitly in the `admission-policy-engine` ModuleConfig.
 - **[admission-policy-engine]** Made Gatekeeper pods tolerate the csi-not-bootstrapped taint to prevent webhook deadlock during worker node replacement. [#19383](https://github.com/deckhouse/deckhouse/pull/19383)
 - **[admission-policy-engine]** Pods with a Localhost AppArmor profile set in `securityContext` are no longer denied by the Baseline policy.
 - **[admission-policy-engine]** Restored the `Privileged` default PSS policy for clusters bootstrapped before v1.55 (without the `install-data` ConfigMap). [#23259](https://github.com/deckhouse/deckhouse/pull/23259)
    Clusters bootstrapped before v1.55 were switched to the `Baseline` default PSS policy in 1.77, which denies privileged workloads in user namespaces.
    After the update, the default policy on these clusters becomes less strict: it is switched back to `Privileged`, and privileged pods in user namespaces pass admission again.
    To keep the `Baseline` policy, set `settings.podSecurityStandards.defaultPolicy: Baseline` explicitly in the `admission-policy-engine` ModuleConfig.
 - **[admission-policy-engine]** Restrict SecurityPolicyException write access to ClusterAdmin, closing a tenant-to-node privilege escalation. [#22447](https://github.com/deckhouse/deckhouse/pull/22447)
    Project administrators (user-authz Admin access level) can no longer create, update or delete SecurityPolicyException resources; the permission now requires ClusterAdmin. Clusters that granted accessLevel Admin to untrusted tenants over RBAC v1 were exposed to node-level privilege escalation. RBAC v2 use/manage roles were never affected.
 - **[admission-policy-engine]** Updated Gatekeeper to 3.22.2 to fix CVEs. [#20454](https://github.com/deckhouse/deckhouse/pull/20454)
 - **[admission-policy-engine]** fix cve [#21986](https://github.com/deckhouse/deckhouse/pull/21986)
 - **[candi]** A GPU problem no longer blocks node convergence.
    On a NodeGroup with `spec.gpu`, a failing GPU check used to abort the bashible run and be retried forever, so the node never configured kubelet and never received updates from any other module. Such a node now converges and only its GPU stays unusable. If `/usr/bin/nvidia-container-runtime` is absent, containerd is now configured with `runc` as the default runtime instead of `nvidia`; on a node whose configuration previously selected `nvidia` this changes the containerd config and therefore restarts containerd. Previously such a node could not start any container at all.
 - **[candi]** A new cloud node sets up the provider network before it installs bootstrap packages, so it can download them from a master in another zone.
 - **[candi]** Bump base images to v0.5.85, moving the Go builders to 1.25.13 and clearing Go stdlib CVEs in prebuilt images. [#22684](https://github.com/deckhouse/deckhouse/pull/22684)
 - **[candi]** Changed the automatic Kubernetes version from 1.33 to 1.34. [#20572](https://github.com/deckhouse/deckhouse/pull/20572)
    Automatic k8s version is changed to 1.34 from 1.33, automatic setting will result in upgrade.
 - **[candi]** Enable the DRADeviceTaints feature gate by default for Kubernetes 1.33–1.35. [#21745](https://github.com/deckhouse/deckhouse/pull/21745)
 - **[candi]** Fix a flaky containerd-integrity check that could trigger spurious full containerd wipes and reboots. [#22624](https://github.com/deckhouse/deckhouse/pull/22624)
 - **[candi]** Fix containerd and kubelet startup during node bootstrap on Astra Linux with mandatory integrity control enabled.
    On Astra Linux nodes, bashible restarts Deckhouse-managed containerd and kubelet when it first applies the integrity labels.
 - **[candi]** Fix hanging sysctl tuner on nodes with many loop and dm devices [#22756](https://github.com/deckhouse/deckhouse/pull/22756)
 - **[candi]** Fix kubelet and containerd startup failures caused by low-integrity systemd drop-in files on Astra Linux SE 1.8.7 and later with mandatory integrity control enabled.
    Bashible schedules kubelet or containerd for restart when it installs, replaces, or removes the corresponding integrity drop-in.
 - **[candi]** Fixed 01-bootstrap-prerequisites.sh. [#20367](https://github.com/deckhouse/deckhouse/pull/20367)
 - **[candi]** Fixed an intermittent bootstrap hang where kube-apiserver never started because kubelet read its manifest while it was being written.
 - **[candi]** Fixed containerd credential escaping by rendering username and password into the auth string. [#20589](https://github.com/deckhouse/deckhouse/pull/20589)
 - **[candi]** Fixed static node cleanup to wipe data on externally mounted volumes before unmounting, preventing stale data from causing re-bootstrap failures. [#20066](https://github.com/deckhouse/deckhouse/pull/20066)
 - **[candi]** GPU compute capability check no longer requires `bc`.
 - **[candi]** Install kubernetes-cni 1.9.1 on nodes. [#21963](https://github.com/deckhouse/deckhouse/pull/21963)
 - **[candi]** Kubernetes is updated to 1.35.12 and 1.36.8, and 1.32, 1.33 and 1.34 are patched, to fix CVE-2026-124275 in kube-apiserver and CVE-2026-126533 in kube-controller-manager.
    Control plane components restart on all master nodes, and kubelet restarts on all nodes.
 - **[candi]** Made the `005_integrate_kubernetes_data_device.sh.tpl` step idempotent. [#21168](https://github.com/deckhouse/deckhouse/pull/21168)
 - **[candi]** New nodes reboot on the first bashible run again when a step requests it. Only the first master skips this reboot.
 - **[candi]** Persist `net.core.bpf_jit_harden` for GPU nodes in an own sysctl drop-in instead of editing distribution files that may be absent.
 - **[candi]** Removed the Python requirement from bashible bootstrap and switched Registry Packages Proxy package installation to static binaries. [#18626](https://github.com/deckhouse/deckhouse/pull/18626)
 - **[candi]** Restore node bootstrap on Astra Linux SE 1.8.3 and 1.8.5 with mandatory integrity control enabled.
    On affected nodes, Bashible restarts containerd and kubelet after removing the service overrides.
 - **[candi]** Retried kube API errors in rpp-get during registry packages discovery. [#19673](https://github.com/deckhouse/deckhouse/pull/19673)
 - **[candi]** Revert feature gate DRADeviceTaints [#21726](https://github.com/deckhouse/deckhouse/pull/21726)
 - **[candi]** The first master bootstrap waits for `kube-apiserver` readiness instead of failing the control-plane step on `connection refused`.
 - **[candi]** Used a short timeout for deleting MirrorPods. [#20565](https://github.com/deckhouse/deckhouse/pull/20565)
 - **[candi]** bashible verifies the rpp-get binary against the image digest from its bundle before running it; a substituted bootstrap proxy on a master can no longer hand a binary to the nodes.
    A node that joins while a registry-packages-proxy pod of the previous release is still running on a master waits until a pod of this release answers.
 - **[candi]** containerd v2 no longer starts without the `erofs` snapshotter, and loads the `erofs` module before start. [#22885](https://github.com/deckhouse/deckhouse/pull/22885)
 - **[candi]** kube-apiserver no longer caches watches for `ManifestCheckpointContentChunk` resources from `state-snapshotter`. [#21208](https://github.com/deckhouse/deckhouse/pull/21208)
    kube-apiserver static pod is reconfigured and restarts on the next control-plane sync.
 - **[cert-manager]** Fixed CVE-2026-128085 in `go.opentelemetry.io/otel/sdk` and CVE-2026-128085 in `go.opentelemetry.io/otel/trace`.
 - **[cert-manager]** Fixed CVE-2026-78659, CVE-2026-78660, CVE-2026-78663, CVE-2026-78669 and CVE-2026-97032 in `golang.org/x/net`.
 - **[cert-manager]** Fixed CVE-2026-97044 and CVE-2026-97047 in `golang.org/x/net`.
 - **[cert-manager]** Fixed CVEs in the cert-manager images. [#23333](https://github.com/deckhouse/deckhouse/pull/23333)
 - **[cert-manager]** Restore the `cert-manager` and `cainjector` permissions that were lost against the upstream chart, including access to `ListenerSet` resources. [#23075](https://github.com/deckhouse/deckhouse/pull/23075)
 - **[cert-manager]** The `spec.certificateOwnerRef` field of a certificate no longer causes an endless Secret update loop when it differs from the global owner reference setting that `cleanupOrphanSecrets` enables in the `CertManager` HTTPS mode, and is applied to an already issued Secret.
 - **[cert-manager]** The metrics proxy of the controller is no longer restarted by its liveness probe while its node is short of CPU.
    The `cert-manager` controller pod restarts.
 - **[cert-manager]** The webhook keeps serving requests during a rollout and during a rotation of its CA, and the controller waits for the API server at startup instead of restarting.
 - **[cert-manager]** fix cve [#21986](https://github.com/deckhouse/deckhouse/pull/21986)
 - **[chrony]** Fixed the unit-detection condition in the `disable-ntp-on-node.sh` node step. [#23034](https://github.com/deckhouse/deckhouse/pull/23034)
 - **[cilium-hubble]** Bump the cel-go dependency in the hubble-ui backend to fix known CVEs. [#21872](https://github.com/deckhouse/deckhouse/pull/21872)
    The cilium-hubble components (hubble-ui, hubble-relay) will restart after the update.
 - **[cilium-hubble]** Fixed CVE-2026-29181 in hubble-ui-backend by bumping OpenTelemetry Go to v1.41.0. [#20087](https://github.com/deckhouse/deckhouse/pull/20087)
 - **[cilium-hubble]** Fixed CVE-2026-41520 in hubble-ui-backend. [#20359](https://github.com/deckhouse/deckhouse/pull/20359)
 - **[cilium-hubble]** Fixed a known vulnerability in the Hubble relay image.
 - **[cilium-hubble]** Fixed known vulnerabilities in the Hubble Relay and Hubble UI images.
 - **[cilium-hubble]** Fixed known vulnerabilities in the Hubble relay and UI images.
 - **[cloud-provider-aws]** Added a new Bashible step to install `linux-modules-extra` on Ubuntu nodes. [#19415](https://github.com/deckhouse/deckhouse/pull/19415)
 - **[cloud-provider-aws]** Adds SecurityPolicyException for CCM and CSI components, fixes VPA and PodMonitor module guards, migrates hand-written templates to helm_lib helpers. [#21397](https://github.com/deckhouse/deckhouse/pull/21397)
 - **[cloud-provider-aws]** Bumped Go module dependencies to fix known CVEs in terraform-manager, cloud-data-discoverer; documented GO-2026-5932 vulnerability via VEX. [#20780](https://github.com/deckhouse/deckhouse/pull/20780)
 - **[cloud-provider-aws]** Bumped helm_lib with liveness probe parameters for the CSI controller. [#19694](https://github.com/deckhouse/deckhouse/pull/19694)
 - **[cloud-provider-aws]** Do not fail the node bootstrap or update when `linux-modules-extra` is unavailable for the running kernel. [#21955](https://github.com/deckhouse/deckhouse/pull/21955)
 - **[cloud-provider-aws]** Preserve provider-managed VolumeSnapshotClasses when disabling snapshot-controller after migrating to storage-foundation.
 - **[cloud-provider-aws]** fix GetCapacity not implemented error spam in logs [#22903](https://github.com/deckhouse/deckhouse/pull/22903)
 - **[cloud-provider-azure]** Bumped Go module dependencies to fix known CVEs in azuredisk-csi, cloud-data-discoverer. [#20780](https://github.com/deckhouse/deckhouse/pull/20780)
 - **[cloud-provider-azure]** Bumped helm_lib with liveness probe parameters for the CSI controller. [#19694](https://github.com/deckhouse/deckhouse/pull/19694)
 - **[cloud-provider-azure]** Disable the node-ipam controller in the cloud-controller-manager to prevent duplicate pod CIDRs and conflicting routes.
 - **[cloud-provider-azure]** Fix multimaster bootstrap by falling back to the `d8-masters-kubernetes-data-device-path` Secret when the master data device LUN is not provided via cloud-init. [#23090](https://github.com/deckhouse/deckhouse/pull/23090)
 - **[cloud-provider-azure]** Preserve provider-managed VolumeSnapshotClasses when disabling snapshot-controller after migrating to storage-foundation.
 - **[cloud-provider-azure]** fix GetCapacity not implemented error spam in logs [#22903](https://github.com/deckhouse/deckhouse/pull/22903)
 - **[cloud-provider-dvp]** Add skip storage class annotation handling to skip discovery of some storage classes from parent clusters, e.g., local disks. [#19696](https://github.com/deckhouse/deckhouse/pull/19696)
 - **[cloud-provider-dvp]** Added mount points for the validation-webhook image so serving certificates persist correctly. [#21526](https://github.com/deckhouse/deckhouse/pull/21526)
 - **[cloud-provider-dvp]** Added the d8_cloud_provider_dvp_migration_pending metric for the D8CloudProviderDVPMigrationPending alert. [#21409](https://github.com/deckhouse/deckhouse/pull/21409)
 - **[cloud-provider-dvp]** Always use WaitForFirstConsumer for child-cluster DVP StorageClasses and recreate incompatible managed classes during upgrade. [#20116](https://github.com/deckhouse/deckhouse/pull/20116)
 - **[cloud-provider-dvp]** Bumped Go module dependencies to fix known CVEs in cloud-controller-manager, dvp-csi, capdvp, cloud-data-discoverer. [#20780](https://github.com/deckhouse/deckhouse/pull/20780)
 - **[cloud-provider-dvp]** Bumped helm_lib with liveness probe parameters for the CSI controller. [#19694](https://github.com/deckhouse/deckhouse/pull/19694)
 - **[cloud-provider-dvp]** Clusters with `networkPolicy - None` in the provider configuration no longer get NetworkPolicies created for LoadBalancer Services.
 - **[cloud-provider-dvp]** Creates ModuleConfig/cloud-provider-dvp automatically when it is missing.
 - **[cloud-provider-dvp]** Fix CVEs [#22319](https://github.com/deckhouse/deckhouse/pull/22319)
 - **[cloud-provider-dvp]** Fix a race that could prevent pods from starting after a DVP volume is reattached on the same node.
 - **[cloud-provider-dvp]** Fixed CVEs in the cloud-provider-dvp module. [#20796](https://github.com/deckhouse/deckhouse/pull/20796)
 - **[cloud-provider-dvp]** Fixed LoadBalancer stuck in pending by retrying on conflict when updating ServiceWithHealthchecks and propagating IP to the child cluster service status. [#19590](https://github.com/deckhouse/deckhouse/pull/19590)
 - **[cloud-provider-dvp]** Fixed ModuleConfig access for users with the d8:manage:infrastructure:viewer and d8:manage:infrastructure:manager roles. [#21487](https://github.com/deckhouse/deckhouse/pull/21487)
 - **[cloud-provider-dvp]** Fixed duplicate volume mounts in the DVP CSI driver on kubelet retries. [#20714](https://github.com/deckhouse/deckhouse/pull/20714)
 - **[cloud-provider-dvp]** Fixed the `D8CloudProviderDVPMigrationPending` alert that kept firing after the migration resources were applied. [#23248](https://github.com/deckhouse/deckhouse/pull/23248)
 - **[cloud-provider-dvp]** Fixes DVP CSI staging so volumes with filesystems detected by Kubernetes SafeFormatAndMount are preserved and unformatted volumes are formatted without using lsblk.
 - **[cloud-provider-dvp]** Fixes cluster bootstrap getting stuck when `capdvp-controller-manager` and the validation webhook cannot reach the API server and DNS before the CNI is ready. [#23357](https://github.com/deckhouse/deckhouse/pull/23357)
 - **[cloud-provider-dvp]** Made cloud-init secrets immutable to prevent post-bootstrap data mutation. [#20930](https://github.com/deckhouse/deckhouse/pull/20930)
 - **[cloud-provider-dvp]** Made the DVP CSI driver wait for VirtualDisk readiness in CreateVolume so provisioning errors are propagated instead of marking the PV as Bound. [#20566](https://github.com/deckhouse/deckhouse/pull/20566)
 - **[cloud-provider-dvp]** Restored correct service-lb-controller enablement in cloud-provider-dvp. [#20177](https://github.com/deckhouse/deckhouse/pull/20177)
 - **[cloud-provider-dvp]** Stop infinite check/converge loop caused by the DVP controller annotation on the cloud-init Secret.
 - **[cloud-provider-dvp]** Stopped setting empty `dvp.deckhouse.io/cluster-uuid` and `dvp.deckhouse.io/hostname` labels. [#21110](https://github.com/deckhouse/deckhouse/pull/21110)
 - **[cloud-provider-dvp]** The CSI driver reports a volume as detached from a node only after the disk is released by the node virtual machine, so with virtualization that keeps the VM listed on the disk until it is released, the volume is not attached to two nodes at once.
 - **[cloud-provider-dvp]** The CSI driver reports the volume limit of a node, so the scheduler does not place more volumes on a node than its virtual machine can attach.
 - **[cloud-provider-dvp]** Treated a missing VMBDA as success on disk detach. [#21266](https://github.com/deckhouse/deckhouse/pull/21266)
 - **[cloud-provider-dvp]** add labels to cloudinit secrets in the terraform [#20321](https://github.com/deckhouse/deckhouse/pull/20321)
 - **[cloud-provider-dvp]** fix CSI vmBDA retry loop that caused x1580 retries and blocked new PVC mounts on static→dynamic node migration [#20145](https://github.com/deckhouse/deckhouse/pull/20145)
 - **[cloud-provider-dvp]** fix GetCapacity not implemented error spam in logs [#22903](https://github.com/deckhouse/deckhouse/pull/22903)
 - **[cloud-provider-dvp]** fix dvp kubernetes dependency mismatch [#21367](https://github.com/deckhouse/deckhouse/pull/21367)
 - **[cloud-provider-dvp]** skip foreign nodes in cloud controller manager [#21780](https://github.com/deckhouse/deckhouse/pull/21780)
 - **[cloud-provider-dynamix]** Bumped helm_lib with liveness probe parameters for the CSI controller. [#19694](https://github.com/deckhouse/deckhouse/pull/19694)
 - **[cloud-provider-gcp]** Bumped Go module dependencies to fix known CVEs in terraform-manager, cloud-controller-manager, cloud-data-discoverer; documented GO-2026-5932 vulnerability via VEX. [#20780](https://github.com/deckhouse/deckhouse/pull/20780)
 - **[cloud-provider-gcp]** Bumped helm_lib with liveness probe parameters for the CSI controller. [#19694](https://github.com/deckhouse/deckhouse/pull/19694)
 - **[cloud-provider-gcp]** Preserve provider-managed VolumeSnapshotClasses when disabling snapshot-controller after migrating to storage-foundation.
 - **[cloud-provider-gcp]** fix GetCapacity not implemented error spam in logs [#22903](https://github.com/deckhouse/deckhouse/pull/22903)
 - **[cloud-provider-huaweicloud]** Adds patches to the upstream version to make it ignore static nodes [#21351](https://github.com/deckhouse/deckhouse/pull/21351)
 - **[cloud-provider-huaweicloud]** Bumped helm_lib with liveness probe parameters for the CSI controller. [#19694](https://github.com/deckhouse/deckhouse/pull/19694)
 - **[cloud-provider-huaweicloud]** Recreated the etcd disk when a master VM is recreated. [#20801](https://github.com/deckhouse/deckhouse/pull/20801)
 - **[cloud-provider-huaweicloud]** Separated HuaweiCloudMachine VM lookup logic for create/delete and marked machines stuck in Deleting for more than 24h. [#19375](https://github.com/deckhouse/deckhouse/pull/19375)
 - **[cloud-provider-openstack]** Add the missing with-uninitialized toleration strategy for capo-controller-manager. [#21706](https://github.com/deckhouse/deckhouse/pull/21706)
 - **[cloud-provider-openstack]** Bumped Go module dependencies to fix known CVEs in terraform-manager, cloud-controller-manager, cinder-csi-plugin, cloud-data-discoverer; documented GO-2026-5932, CVE-2026-41579 vulnerabilities via VEX. [#20780](https://github.com/deckhouse/deckhouse/pull/20780)
 - **[cloud-provider-openstack]** Bumped helm_lib with liveness probe parameters for the CSI controller. [#19694](https://github.com/deckhouse/deckhouse/pull/19694)
 - **[cloud-provider-openstack]** CAPI now mirrors MCM — `configDrive` honors `externalNetworkDHCP`, and additional networks always produce ports
 - **[cloud-provider-openstack]** Fix OpenStackCluster rendering when network lists are missing or empty
 - **[cloud-provider-openstack]** Fixed a permanent cinder-csi-plugin failure after re-authentication in long-running pods. [#20394](https://github.com/deckhouse/deckhouse/pull/20394)
 - **[cloud-provider-openstack]** Fixes cluster bootstrap getting stuck when `capo-controller-manager` cannot reach the API server and DNS before the CNI is ready. [#23357](https://github.com/deckhouse/deckhouse/pull/23357)
 - **[cloud-provider-openstack]** Fixes creation of nodes with `rootDiskSize` when the node availability zone does not exist in Cinder.
 - **[cloud-provider-openstack]** Preserve provider-managed VolumeSnapshotClasses when disabling snapshot-controller after migrating to storage-foundation.
 - **[cloud-provider-openstack]** Prevented the OpenStack CCM from deleting Kubernetes nodes when OpenStack temporarily reports an instance as not found. [#20743](https://github.com/deckhouse/deckhouse/pull/20743)
 - **[cloud-provider-openstack]** Removes the CAPO validating webhook entry for OpenStackCluster so node-manager no longer deadlocks when the OpenStackCluster spec is re-rendered (master join/replacement, upgrades).
 - **[cloud-provider-openstack]** fix CloudEphemeral node creation in non-default availability zones via automatic Cinder-AZ discovery and new OpenStackInstanceClass.volumeTypeMap field
 - **[cloud-provider-openstack]** fix cinder-csi self-deadlock on re-auth after token expiry
 - **[cloud-provider-vcd]** Added werf deploy-dependency annotations to capcd webhook configurations to enforce correct deploy ordering. [#20987](https://github.com/deckhouse/deckhouse/pull/20987)
 - **[cloud-provider-vcd]** Batch VM cache refresh on cache miss [#23315](https://github.com/deckhouse/deckhouse/pull/23315)
 - **[cloud-provider-vcd]** Bumped Go module dependencies to fix known CVEs in infra-controller-manager, cloud-data-discoverer. [#20780](https://github.com/deckhouse/deckhouse/pull/20780)
 - **[cloud-provider-vcd]** Bumped helm_lib with liveness probe parameters for the CSI controller. [#19694](https://github.com/deckhouse/deckhouse/pull/19694)
 - **[cloud-provider-vcd]** Fix LogrAdapter panic in VCD infra-controller-manager [#20107](https://github.com/deckhouse/deckhouse/pull/20107)
 - **[cloud-provider-vcd]** Fixed a malformed CCM --controllers argument and restored legacy controller names for VCD Legacy. [#21261](https://github.com/deckhouse/deckhouse/pull/21261)
 - **[cloud-provider-vcd]** Fixed the SecurityPolicyException in CAPCD. [#19539](https://github.com/deckhouse/deckhouse/pull/19539)
 - **[cloud-provider-vcd]** Fixes an intermittent "network still in use" error during cluster deletion with the WithNAT placement strategy. [#22329](https://github.com/deckhouse/deckhouse/pull/22329)
 - **[cloud-provider-vcd]** Fixes cluster bootstrap getting stuck when `capcd-controller-manager` cannot reach the API server and DNS before the CNI is ready. [#23357](https://github.com/deckhouse/deckhouse/pull/23357)
 - **[cloud-provider-vcd]** Fixes infra-controller-manager pods scheduling on the same node in HA mode. [#20752](https://github.com/deckhouse/deckhouse/pull/20752)
 - **[cloud-provider-vcd]** Fixes the module getting stuck in Error on upgrade from 1.76 because of the immutable selector of the `capcd-controller-manager` Deployment.
 - **[cloud-provider-vcd]** Restores legacy cloud discovery and infrastructure reconciliation on VMware Cloud Director 10.3 by pinning govcd v2.21.0.
 - **[cloud-provider-vcd]** optimize VM cache refresh and avoid blocking cache reads
 - **[cloud-provider-vcd]** preserve VM not-found errors to allow orphaned Node cleanup
 - **[cloud-provider-vsphere]** Bumped Go module dependencies to fix known CVEs in terraform-manager, cloud-data-discoverer. [#20780](https://github.com/deckhouse/deckhouse/pull/20780)
 - **[cloud-provider-vsphere]** Bumped helm_lib with liveness probe parameters for the CSI controller. [#19694](https://github.com/deckhouse/deckhouse/pull/19694)
 - **[cloud-provider-vsphere]** Fixed master node creation when the datastore is set as a path with parent folders.
 - **[cloud-provider-vsphere]** Preserve provider-managed VolumeSnapshotClasses when disabling snapshot-controller after migrating to storage-foundation.
 - **[cloud-provider-vsphere]** Upgraded CSI plugin versions and fixed CVEs in cloud-provider-vsphere. [#18159](https://github.com/deckhouse/deckhouse/pull/18159)
 - **[cloud-provider-vsphere]** fix missing default StorageClass annotation when a DatastoreCluster entry sorts before all Datastore entries [#21111](https://github.com/deckhouse/deckhouse/pull/21111)
 - **[cloud-provider-vsphere]** normalizes new paths and makes bashible resolve existing paths case-insensitively [#19653](https://github.com/deckhouse/deckhouse/pull/19653)
 - **[cloud-provider-yandex]** A Node that cannot be resolved to a Yandex Instance no longer blocks target group synchronization for the whole cluster. [#22464](https://github.com/deckhouse/deckhouse/pull/22464)
 - **[cloud-provider-yandex]** Bumped Go module dependencies to fix known CVEs in cloud-metrics-exporter, cloud-migrator, cloud-data-discoverer. [#20780](https://github.com/deckhouse/deckhouse/pull/20780)
 - **[cloud-provider-yandex]** Bumped helm_lib with liveness probe parameters for the CSI controller. [#19694](https://github.com/deckhouse/deckhouse/pull/19694)
 - **[cloud-provider-yandex]** Fixed the volume-expansion-mode annotation so Yandex CSI supports online PVC resize. [#20578](https://github.com/deckhouse/deckhouse/pull/20578)
 - **[cloud-provider-yandex]** Preemptible nodes are created as preemptible VMs and rotated before the 24h limit when a NodeGroup is managed by the CAPI engine.
    NodeGroups that already have preemptible: true under the CAPI engine keep their current regular VMs until the next rollout (any rollout-triggering InstanceClass change or manual-rollout-id); after that rollout their nodes become preemptible VMs and are rotated every ~20h.
 - **[cloud-provider-yandex]** Preemptible nodes are created as preemptible VMs and rotated before the 24h limit when a NodeGroup is managed by the CAPI engine.
    Upgrade does not recreate any node. NodeGroups that already have preemptible: true under the CAPI engine keep their current regular VMs; Machines created after the upgrade (scale-up, replacement) are preemptible, so such NodeGroups run mixed VMs until a full rollout (any rollout-triggering InstanceClass change or the manual-rollout-id annotation). Preemptible VMs are rotated every ~20h.
 - **[cloud-provider-yandex]** Restored `additionalSubnets`, `networkType` and VM labels (`nodes.parameters.labels`, `additionalLabels`) for CAPI-managed Yandex nodes.
    Machines are not recreated on update. Machines created before the update keep the standard network type and no labels until the NodeGroup is rolled out (change a rolling InstanceClass field or set the `manual-rollout-id` annotation on the NodeGroup). Machines stuck in provisioning because of `additionalSubnets` become ready without recreation.
 - **[cloud-provider-yandex]** fix "Address in use" failures when replacing nodes and when removing external IP addresses [#23256](https://github.com/deckhouse/deckhouse/pull/23256)
    dhctl converge no longer deadlocks on master replacement or externalIPAddresses removal in Yandex Cloud; the terraform-manager provider release is patched to detach one-to-one NAT before deleting a reserved address.
 - **[cloud-provider-yandex]** quote label values in generated MachineClass manifests
 - **[cloud-provider-zvirt]** Bumped Go module dependencies to fix known CVEs in cloud-controller-manager, capz, cloud-data-discoverer. [#20780](https://github.com/deckhouse/deckhouse/pull/20780)
 - **[cloud-provider-zvirt]** Bumped helm_lib with liveness probe parameters for the CSI controller. [#19694](https://github.com/deckhouse/deckhouse/pull/19694)
 - **[cloud-provider-zvirt]** Prevent capz-controller-manager from crashlooping without diagnostics when zVirt tags cannot be created. [#22459](https://github.com/deckhouse/deckhouse/pull/22459)
 - **[cloud-provider-zvirt]** Resize the boot disk of a recreated VM, let a replaced VM actually power off, and recreate the VM when customNetworkConfig changes. [#23065](https://github.com/deckhouse/deckhouse/pull/23065)
 - **[cloud-provider-zvirt]** VMs are now actually removed from zVirt on NodeGroup scale-down and cluster destroy
 - **[cloud-provider-zvirt]** zVirt CSI driver NodeUnpublishVolume now verifies that the unmount actually succeeded
    Pods using zVirt CSI volumes could hang in Terminating or Completed forever - the driver reported a successful unmount while the mount point stayed alive, and kubelet waited indefinitely during pod cleanup. The driver now detects a stale mount entry and returns an error so kubelet can retry.
 - **[cni-cilium]** Bump cel-go and gopacket dependencies to fix known CVEs. [#21872](https://github.com/deckhouse/deckhouse/pull/21872)
    The cni-cilium components (cilium agent, operator) will restart after the update.
 - **[cni-cilium]** Bumped Go dependencies in the egress-gateway-agent image to fix known CVEs. [#21558](https://github.com/deckhouse/deckhouse/pull/21558)
    The `egress-gateway-agent` component will be restarted.
 - **[cni-cilium]** Changed default cilium-agent health check port from 9876 to 9879 to avoid conflict with Istio's ControlZ port. [#20348](https://github.com/deckhouse/deckhouse/pull/20348)
 - **[cni-cilium]** Fix agent-wide deadlock in ipcache label injection and a nil-pointer crash in policy cache under identity churn. [#22586](https://github.com/deckhouse/deckhouse/pull/22586)
    Cilium agent pods are restarted to apply the fixes.
 - **[cni-cilium]** Fixed CVE-2026-41520 for the cilium-bugtool util. [#20067](https://github.com/deckhouse/deckhouse/pull/20067)
 - **[cni-cilium]** Fixed Cilium agent CPU overload on nodes with many CPUs. [#19903](https://github.com/deckhouse/deckhouse/pull/19903)
 - **[cni-cilium]** Fixed a known vulnerability in the Cilium images.
    Cilium agent and operator pods will be restarted.
 - **[cni-cilium]** Fixed file descriptor, connection and lock leaks in Cilium found by static analysis.
 - **[cni-cilium]** Fixed infinite reconciliation of EgressGateway objects and improved status reporting. [#19219](https://github.com/deckhouse/deckhouse/pull/19219)
 - **[cni-cilium]** Fixed known vulnerabilities in the Cilium agent and operator images.
    Cilium agent pods will be restarted on all nodes.
 - **[cni-cilium]** Fixed known vulnerabilities in the Cilium images.
    Cilium agent and operator pods will be restarted.
 - **[cni-cilium]** Fixed packet loss caused by Cilium overwriting the MTU of interfaces managed by other network plugins.
    Cilium agents restart during the update. Cilium skips MTU updates for
    existing unmarked pod interfaces until their pod sandboxes are recreated.
 - **[cni-cilium]** Restore Cilium agent startup on nodes running Kaspersky Endpoint Security for Linux.
 - **[cni-cilium]** Restore cilium-agent startup on nodes with BPF JIT hardening enabled by tolerating ErrRestrictedKernel in the eBPF probe. [#22646](https://github.com/deckhouse/deckhouse/pull/22646)
    cilium-agent pods are restarted on all nodes.
 - **[cni-cilium]** The ipv4-options-guard sidecar no longer writes to the host `/etc`, so Cilium agents start on Deckhouse Engine nodes.
    Cilium agent pods will be restarted.
 - **[cni-cilium]** Updated Cilium from 1.17.4 to 1.17.17. [#20720](https://github.com/deckhouse/deckhouse/pull/20720)
    The `cni-cilium` components (cilium-agent, operator) will be restarted. A change has been made to the Network Policy that affects the behavior of the `ipBlock: 0.0.0.0/0` rule.
 - **[cni-flannel]** Fixed known vulnerabilities in the flanneld image.
    cni-flannel pods will be restarted.
 - **[cni-flannel]** Reverted module stage from Deprecated back to General Availability to stop false deprecation alerts. [#20294](https://github.com/deckhouse/deckhouse/pull/20294)
 - **[cni-flannel]** The ipv4-options-guard sidecar no longer writes to the host `/etc`, so Flannel pods start on Deckhouse Engine nodes.
    Flannel pods will be restarted.
 - **[cni-simple-bridge]** Fix simple bridge script to add ip rule for two NICs nodes. [#20428](https://github.com/deckhouse/deckhouse/pull/20428)
 - **[cni-simple-bridge]** The ipv4-options-guard sidecar no longer writes to the host `/etc`, so simple-bridge pods start on Deckhouse Engine nodes.
    simple-bridge pods will be restarted.
 - **[common]** Added checks for the `observability` module in `upmeter`. [#18111](https://github.com/deckhouse/deckhouse/pull/18111)
 - **[common]** Added support for `op_*` PromQL functions to the `operator-prometheus` parser. [#20254](https://github.com/deckhouse/deckhouse/pull/20254)
 - **[common]** Bump golang.org/x/net, golang.org/x/text, golang.org/x/sys and google.golang.org/grpc in CSI sidecar patches to fix the vulnerabilities they carry. [#22614](https://github.com/deckhouse/deckhouse/pull/22614)
 - **[common]** Enforced permanent use of the default CA bundle in `image-availability-exporter` in the `extended-monitoring` module. [#20175](https://github.com/deckhouse/deckhouse/pull/20175)
 - **[common]** Fix CVEs in the `kube-rbac-proxy` image. [#23325](https://github.com/deckhouse/deckhouse/pull/23325)
 - **[common]** Fix kubelet podSandbox order [#23215](https://github.com/deckhouse/deckhouse/pull/23215)
 - **[common]** Fixed CVE-2026-29181 in CoreDNS. [#20038](https://github.com/deckhouse/deckhouse/pull/20038)
 - **[common]** Fixed CVE-2026-40898 in CoreDNS by updating the quic-go dependency. [#20736](https://github.com/deckhouse/deckhouse/pull/20736)
 - **[common]** Fixed CVE-2026-78659, CVE-2026-78660, CVE-2026-78663, CVE-2026-78669 and CVE-2026-97032 in `golang.org/x/net` in kube-rbac-proxy.
 - **[common]** Fixed CVE-2026-97044 and CVE-2026-97047 in `golang.org/x/net`.
 - **[common]** Fixed CVEs in the `events-exporter`, `extended-monitoring-exporter`, `image-availability-exporter`, and `x509-certificate-exporter` images. [#20395](https://github.com/deckhouse/deckhouse/pull/20395)
    The corresponding exporter Pods will be restarted.
 - **[common]** Fixed CVEs in the `k8s-prometheus-adapter` and `prometheus-reverse-proxy` images by bumping grpc to v1.79.3 and otel/sdk to v1.43.0. [#20395](https://github.com/deckhouse/deckhouse/pull/20395)
    The `prometheus-metrics-adapter` Pods will be restarted.
 - **[common]** Fixed CVEs in the `kube-state-metrics`, `node-exporter`, `oom-kills-exporter`, and `kubelet-eviction-thresholds-exporter` images. [#20395](https://github.com/deckhouse/deckhouse/pull/20395)
    The corresponding monitoring Pods will be restarted.
 - **[common]** Fixed CVEs in the `loki` image by updating Go dependencies. [#20395](https://github.com/deckhouse/deckhouse/pull/20395)
    The `loki` Pod will be restarted.
 - **[common]** Fixed CVEs in the `monitoring-ping` image by updating Go dependencies. [#20395](https://github.com/deckhouse/deckhouse/pull/20395)
    The `monitoring-ping` Pods will be restarted.
 - **[common]** Fixed CVEs in the `prometheus-operator` image by rebuilding on the golang builder and updating Go dependencies. [#20395](https://github.com/deckhouse/deckhouse/pull/20395)
    The `prometheus-operator` Pod will be restarted.
 - **[common]** Fixed CVEs in the `pushgateway` image by bumping it from 1.11.1 to 1.11.3. [#20395](https://github.com/deckhouse/deckhouse/pull/20395)
    The `pushgateway` Pod will be restarted.
 - **[common]** Fixed CVEs in the `upmeter` and `smoke-mini` images by updating Go dependencies. [#20395](https://github.com/deckhouse/deckhouse/pull/20395)
    The `upmeter` and `smoke-mini` Pods will be restarted.
 - **[common]** Fixed CVEs in the vector reloader image by updating Go dependencies. [#20395](https://github.com/deckhouse/deckhouse/pull/20395)
    The `log-shipper` Pods will be restarted.
 - **[common]** Fixed IngressNginxController HPA CPU metric calculation to use per-pod CPU and smoother averaging in `ingress-nginx`. [#20426](https://github.com/deckhouse/deckhouse/pull/20426)
    HPA for LoadBalancer-based IngressNginxController may scale more accurately under real load and react less noisily due to the metric window change from 1m to 3m.
 - **[common]** Fixed a `kube-apiserver` panic on JSON Patch requests whose `add`/`replace` of the whole document or `test` operation lacks the `value` field; such requests are now rejected with a validation error.
 - **[common]** Fixed a kubelet panic when decreasing a container memory limit in place while pod-level memory usage stats are unavailable. [#22623](https://github.com/deckhouse/deckhouse/pull/22623)
 - **[common]** Fixed a nil pointer panic in `upmeter` on shutdown when server initialization is incomplete. [#19554](https://github.com/deckhouse/deckhouse/pull/19554)
 - **[common]** Fixed activating modsecurity CRS rules when the Ingress NGINX Controller is running with IsolatedProcess validation. [#20155](https://github.com/deckhouse/deckhouse/pull/20155)
    All Ingress NGINX Controller pods will be restarted.
 - **[common]** Fixed invalid PromQL expression in the `D8UpmeterProbeGarbagePodsFromDeployments` alert of `upmeter`. [#19571](https://github.com/deckhouse/deckhouse/pull/19571)
 - **[common]** Fixed known vulnerabilities in the CNI migration images.
 - **[common]** Fixed known vulnerabilities in the CoreDNS image used by the node-local-dns module.
 - **[common]** Fixed known vulnerabilities in the cni-migration-controller and cni-migration-init-checker images.
    Pods of the kube-proxy, cni-cilium, cni-flannel, and cni-simple-bridge agent DaemonSets will be restarted because their cni-migration-init-checker init container image is updated.
 - **[common]** Fixed mount points in a `geoproxy` image in `ingress-nginx`. [#20099](https://github.com/deckhouse/deckhouse/pull/20099)
    Geoproxy image will be restarted.
 - **[common]** Fixed the StaticInstance preflight check failing when SSHCredentials has no private key. [#19527](https://github.com/deckhouse/deckhouse/pull/19527)
 - **[common]** Fixed the `D8UpmeterProbeGarbagePodsFromDeployments` alert to eliminate false positives. [#19382](https://github.com/deckhouse/deckhouse/pull/19382)
 - **[common]** Hide inaccessible Projects. [#22077](https://github.com/deckhouse/deckhouse/pull/22077)
    Applying this change restarts control-plane components.
 - **[common]** Improved isolated validation for Ingress NGINX Controller 1.14 and 1.15. [#19543](https://github.com/deckhouse/deckhouse/pull/19543)
    controller pods with version 1.14 and 1.15 will be restarted.
 - **[common]** Mask sensitive CRD fields (x-kubernetes-sensitive-data) in create/update/patch responses, not only reads. [#22273](https://github.com/deckhouse/deckhouse/pull/22273)
    x-kubernetes-sensitive-data fix will restarts the kube-apiserver (control-plane) component.
 - **[common]** Normalized the kernel version from uname to semver for non-standard Linux release names. [#19329](https://github.com/deckhouse/deckhouse/pull/19329)
    Nodes with Debian 13 kernels (e.g. 6.12.74+deb13+1-cloud-amd64) previously failed the kernel version check and could not join the cluster.
 - **[common]** Quoted all variable interpolations in YAML manifests rendered by the `upmeter` observability-rules-group-recording and observability-rules-group-alert probes. [#20217](https://github.com/deckhouse/deckhouse/pull/20217)
 - **[common]** Restricted the system scope so `d8 k get` with `--scope=system` returns only `default`, `d8-*`, and `kube-*` namespaces. [#21532](https://github.com/deckhouse/deckhouse/pull/21532)
    kube-apiserver image is rebuilt; control-plane components restart during the update.
 - **[common]** Switched smoke-mini checks to full service FQDN to reduce unnecessary requests and added request/session timeouts to prevent hanging probe calls. [#19310](https://github.com/deckhouse/deckhouse/pull/19310)
    upmeter probes
 - **[common]** Update nginx in common/nginx-static to 1.30.7 to fix CVEs.
    Pods using common/nginx-static (registry-proxy, basic-auth, deckhouse-tools, documentation) will be restarted.
 - **[common]** Updated NGINX to 1.30.1 in the `ingress-nginx` module. [#19846](https://github.com/deckhouse/deckhouse/pull/19846)
    All Ingress NGINX Controller pods will be restarted.
 - **[common]** Updated NGINX to 1.30.2 in `ingress-nginx`. [#20173](https://github.com/deckhouse/deckhouse/pull/20173)
    All Ingress NGINX Controller pods will be restarted.
 - **[common]** Updated `golang.org/x/net`, `golang.org/x/text`, `google.golang.org/grpc` and `github.com/klauspost/compress` in CSI sidecars to fix CVEs.
 - **[common]** Updated `golang.org/x/net`, `golang.org/x/text`, `google.golang.org/grpc` and `github.com/klauspost/compress` in the Kubernetes 1.31 CSI sidecars of CSE to fix CVEs.
 - **[common]** fix cve [#21986](https://github.com/deckhouse/deckhouse/pull/21986)
 - **[common]** kube-apiserver returns a single short validation error for an invalid `fieldManager` instead of an error for every invalid character.
 - **[control-plane-manager]** A new etcd `maxDbSize` is applied without a `deckhouse` restart.
 - **[control-plane-manager]** Added an audit policy rule to log kubectl get logs requests (pods/log). [#20274](https://github.com/deckhouse/deckhouse/pull/20274)
 - **[control-plane-manager]** Allow change labels and annotations for secret d8-secret-encryption-key [#20103](https://github.com/deckhouse/deckhouse/pull/20103)
 - **[control-plane-manager]** Allowed admins to manage ModuleReleases, ModuleDocumentations, and ModuleSettingsDefinitions. [#19931](https://github.com/deckhouse/deckhouse/pull/19931)
 - **[control-plane-manager]** Bumped vulnerable Go dependencies in control-plane components to close known CVEs. [#21417](https://github.com/deckhouse/deckhouse/pull/21417)
 - **[control-plane-manager]** Control plane components are no longer restarted in parallel when a node is NotReady or after a certificate renewal.
 - **[control-plane-manager]** Fix CVEs in Kubernetes 1.31 components.
 - **[control-plane-manager]** Fix dhctl bootstrap failing on CSE clusters with 'apiserver.signature Enforce' on control-plane-manager moduleConfig [#21962](https://github.com/deckhouse/deckhouse/pull/21962)
 - **[control-plane-manager]** Fix kubectl exec through Kubernetes API published with Gateway API.
 - **[control-plane-manager]** Fix the `high-node-utilization` kube-scheduler profile, which spread pods across nodes instead of packing them onto the most loaded ones. [#22527](https://github.com/deckhouse/deckhouse/pull/22527)
    kube-scheduler will be restarted on all control-plane nodes.
    
    Pod placement changes only for pods that explicitly set `schedulerName: high-node-utilization`;
    the `default-scheduler` profile is not affected. Pods using this profile must declare resource
    `requests` — the scheduler scores nodes using `NonZeroRequested`, substituting 100m CPU / 200Mi
    memory for containers without requests, which makes bin packing operate on synthetic numbers.
 - **[control-plane-manager]** Fixed ControlPlaneOperation failures on clusters whose root CAs have a non-default subject.
 - **[control-plane-manager]** Fixed Helm adoption of `kubeadm:cluster-admins` ClusterRoleBinding on upgrade from a DKP version prior to 1.76. [#20877](https://github.com/deckhouse/deckhouse/pull/20877)
    If your cluster was previously upgraded to DKP 1.76.0 from a version earlier than 1.76 and was not patched, `kubectl logs` and `kubectl exec` may fail cluster-wide for all users. Apply the manual workaround from the [PR description](https://github.com/deckhouse/deckhouse/pull/20877) before upgrading.
 - **[control-plane-manager]** Fixed ModuleConfig deletion in control-plane-manager. [#21094](https://github.com/deckhouse/deckhouse/pull/21094)
 - **[control-plane-manager]** Fixed a deadlock where a periodic etcd defragmentation operation could hold the etcd operation slot forever. [#21353](https://github.com/deckhouse/deckhouse/pull/21353)
 - **[control-plane-manager]** Fixed a goroutine leak in the helm release deprecation scan when listing releases fails.
 - **[control-plane-manager]** Fixed an error in the root certificate validation function. [#20507](https://github.com/deckhouse/deckhouse/pull/20507)
 - **[control-plane-manager]** Fixed the publishAPI migration for clusters with legacy user-authn v1 settings. [#19921](https://github.com/deckhouse/deckhouse/pull/19921)
 - **[control-plane-manager]** Improved recovery and convergence of interrupted etcd member joins. [#21467](https://github.com/deckhouse/deckhouse/pull/21467)
    New and recreated control-plane nodes now retry partially completed etcd joins and learner promotion automatically. Existing healthy etcd members are unaffected.
 - **[control-plane-manager]** Keep `resource.k8s.io/v1beta1` enabled in `kube-apiserver` 1.34.
 - **[control-plane-manager]** Kubernetes API clients now receive a warning when a custom resource response contains masked sensitive fields, including during dry-run.
    The kube-apiserver restarts on control plane nodes during the update.
 - **[control-plane-manager]** Preserve custom TLS certificates when enabling a default Gateway.
 - **[control-plane-manager]** Removed upmeter from the AUDIT-RULES file. [#21169](https://github.com/deckhouse/deckhouse/pull/21169)
    go generation tests
 - **[control-plane-manager]** Skip rebind of ClusterRoleBinding/kubeadm:cluster-admins until the cluster is fully bootstrapped; harden the reconciliation hook. Fixes "cannot change roleRef" on fresh clusters. [#19667](https://github.com/deckhouse/deckhouse/pull/19667)
 - **[control-plane-manager]** The basic audit policy records an exec into a pod (`pods/exec`) in all namespaces again, as it did before Deckhouse 1.77.
 - **[control-plane-manager]** The helm releases scan hook now really paginates the list of helm release secrets instead of fetching all of them at once, removing ~1 GB memory spikes of the deckhouse pod on clusters with many helm releases.
 - **[control-plane-manager]** The migration hook for the api listener is added.
 - **[control-plane-manager]** The publish API certificate hook no longer deletes the active TLS secret (kube-system/kubernetes-tls) on deckhouse restart. [#22269](https://github.com/deckhouse/deckhouse/pull/22269)
 - **[control-plane-manager]** Update Go dependencies of `control-plane-manager` and `etcd` images and record VEX statements for `GO-2026-5932`. [#22152](https://github.com/deckhouse/deckhouse/pull/22152)
 - **[control-plane-manager]** Update google.golang.org/grpc to v1.85.0 in Kubernetes 1.31-1.36 to prevent a kubelet-to-containerd gRPC deadlock under heavy concurrent API load.
    Control plane components (kube-apiserver, kube-controller-manager, kube-scheduler), kube-proxy, and kubelet will be restarted.
 - **[control-plane-manager]** Updated Go dependencies of Kubernetes control plane components to fix known vulnerabilities.
    Control plane components and kubelet will be restarted.
 - **[csi-vsphere]** Migrated storage policy support  from the `cloud-provider-vsphere` module. [#19965](https://github.com/deckhouse/deckhouse/pull/19965)
 - **[csi-vsphere]** resolve vsphere-syncer image from module config instead of 000-common [#22451](https://github.com/deckhouse/deckhouse/pull/22451)
 - **[deckhouse-controller]** A module enabled in the bundle is no longer disabled when its ModuleConfig does not set `enabled`.
 - **[deckhouse-controller]** A module that conditionally depends on another is no longer disabled when an incompatible version of that dependency is enabled; the enable is rejected instead. [#20334](https://github.com/deckhouse/deckhouse/pull/20334)
 - **[deckhouse-controller]** A pending module release no longer loses its Kubernetes, Deckhouse and module requirements, so an update that the cluster does not satisfy stays pending instead of disabling the module.
 - **[deckhouse-controller]** Deleting an Application now also deletes objects with the `werf.io/ownership: anyone` or `werf.io/resource-policy` annotation, such as Jobs deployed only on install, if the package lists their kinds in `orphanResources`. Only `helm.sh/resource-policy: keep` protects an object.
 - **[deckhouse-controller]** Do not commit the package repository registry checksum when no application could be annotated, which left them all on stale registry settings. [#23126](https://github.com/deckhouse/deckhouse/pull/23126)
 - **[deckhouse-controller]** Fixed ModuleConfig validation. [#21257](https://github.com/deckhouse/deckhouse/pull/21257)
 - **[deckhouse-controller]** Fixed a SIGSEGV on a nil HookController when module hook registration is retried after a transient failure. [#21201](https://github.com/deckhouse/deckhouse/pull/21201)
 - **[deckhouse-controller]** Fixed a bug when PackageRepository always used a HTTPS scheme. [#22558](https://github.com/deckhouse/deckhouse/pull/22558)
 - **[deckhouse-controller]** Fixed an applications charts rendering issue. [#20260](https://github.com/deckhouse/deckhouse/pull/20260)
 - **[deckhouse-controller]** Fixed image pulls for modules served by ModulePullOverride when another source updates its registry or the override is not ready during Deckhouse startup.
 - **[deckhouse-controller]** Fixed showing warnings while errors during kubectl edit. [#21264](https://github.com/deckhouse/deckhouse/pull/21264)
 - **[deckhouse-controller]** Fixed validation for switching ClusterConfiguration kubernetesVersion from an explicit version to Automatic. [#20323](https://github.com/deckhouse/deckhouse/pull/20323)
 - **[deckhouse-controller]** Honor a channel-level release suspend for clusters that reach the suspended version through a step-by-step update. [#22745](https://github.com/deckhouse/deckhouse/pull/22745)
    A Deckhouse release suspended on its release channel is no longer applied by clusters that are behind and reach it through a step-by-step update. The suspend flag lives only in the release-channel image; previously it was dropped when the target release was built from its per-version image, so lagging clusters updated to a suspended release anyway.
 - **[deckhouse-controller]** Module releases rendered with nelm no longer raise false absent-resource alerts. [#21834](https://github.com/deckhouse/deckhouse/pull/21834)
 - **[deckhouse-controller]** Module sources now scan the registry every 30 minutes by default, reducing registry load
 - **[deckhouse-controller]** ModuleDocumentation will not be created for embedded modules. [#21682](https://github.com/deckhouse/deckhouse/pull/21682)
 - **[deckhouse-controller]** Prevent module hooks from running with unavailable snapshots while waiting for Deckhouse to restart after a module update
 - **[deckhouse-controller]** Reduced registry traffic during module scans and Deckhouse release checks by reusing unchanged metadata and downloading each image layer once per extraction.
 - **[deckhouse-controller]** Releases of a still-embedded module no longer raise manual approval alerts once the module has a deployed release.
 - **[deckhouse-controller]** Stop the module source registry fan-out from replaying and flooding the main queue with duplicate moduleRun tasks. [#23126](https://github.com/deckhouse/deckhouse/pull/23126)
 - **[deckhouse-controller]** add werf dependency to webhook [#20968](https://github.com/deckhouse/deckhouse/pull/20968)
 - **[deckhouse-controller]** nelm now takes over fields left by the old Helm 3 engine, so stale fields get removed on module upgrade. [#21834](https://github.com/deckhouse/deckhouse/pull/21834)
 - **[deckhouse]** A DVP cluster migrated to the new provider configuration format keeps its `networkPolicy - None` instead of silently switching to `Isolated`.
 - **[deckhouse]** A module enabled through ModuleConfig gets its releases right away instead of waiting for the next ModuleSource scan.
 - **[deckhouse]** Add verbosity to veritysetup format and delete damaged hash. [#22128](https://github.com/deckhouse/deckhouse/pull/22128)
 - **[deckhouse]** Added admission policy that denies non-system users from setting or changing the `heritage` label. [#19668](https://github.com/deckhouse/deckhouse/pull/19668)
    Non-system users can no longer add or modify the `heritage` label; this prevents accidental creation of user-managed resources that become protected by Deckhouse heritage restrictions.
 - **[deckhouse]** Allow editing and deleting the resources of an application under maintenance. [#23113](https://github.com/deckhouse/deckhouse/pull/23113)
 - **[deckhouse]** An unset `settings.update.mode` now defaults to `AutoPatch` instead of silently running as `Auto`. [#21926](https://github.com/deckhouse/deckhouse/pull/21926)
 - **[deckhouse]** Bump containerd to v2.2.10 and dependencies to fix CVEs
 - **[deckhouse]** Bumped addon-operator to fix module installation with conversion webhooks. [#21366](https://github.com/deckhouse/deckhouse/pull/21366)
 - **[deckhouse]** Cleaned availableRepositories on PackageRepository deletion. [#19973](https://github.com/deckhouse/deckhouse/pull/19973)
 - **[deckhouse]** Deleted module documentation when a module is disabled. [#20434](https://github.com/deckhouse/deckhouse/pull/20434)
 - **[deckhouse]** Drive the webhook-handler hook reload's kubernetes-binding enable to completion with retry so validating webhooks are not left denying requests due to empty snapshots. [#21247](https://github.com/deckhouse/deckhouse/pull/21247)
 - **[deckhouse]** Fix ModuleConfig admission rejecting a module with a disabled conditional dependency [#22642](https://github.com/deckhouse/deckhouse/pull/22642)
 - **[deckhouse]** Fix OpenTelemetry attribute length limits in the Deckhouse controller and webhook handler and update d8 to v0.33.34 with patched Docker and OpenTelemetry dependencies.
    The Deckhouse controller and webhook-handler pods restart during the update.
 - **[deckhouse]** Fix RBAC permissions for deckhouse user. [#22287](https://github.com/deckhouse/deckhouse/pull/22287)
 - **[deckhouse]** Fix a minor Deckhouse release being auto-applied as a patch when no Deployed release object is present. [#21984](https://github.com/deckhouse/deckhouse/pull/21984)
 - **[deckhouse]** Fix an empty package status after a successful install [#22651](https://github.com/deckhouse/deckhouse/pull/22651)
 - **[deckhouse]** Fix exp modules auto enabling. [#19670](https://github.com/deckhouse/deckhouse/pull/19670)
 - **[deckhouse]** Fix package status deadlock via coalescing workqueue. [#20676](https://github.com/deckhouse/deckhouse/pull/20676)
 - **[deckhouse]** Fix random startup failures with 'waitid - no child processes' when restoring erofs modules.
 - **[deckhouse]** Fixed ModulePullOverride for bundle-enabled modules. [#20763](https://github.com/deckhouse/deckhouse/pull/20763)
 - **[deckhouse]** Fixed Scaled stuck in Unknown on controller startup. [#20169](https://github.com/deckhouse/deckhouse/pull/20169)
 - **[deckhouse]** Fixed deletion of load balancers backed by ServiceWithHealthchecks, which failed because the child Service is protected by the `heritage - deckhouse` label in the parent cluster.
 - **[deckhouse]** Fixed image extraction to respect opaque whiteouts. [#20502](https://github.com/deckhouse/deckhouse/pull/20502)
 - **[deckhouse]** Forbid Application instance names longer than 24 characters [#22542](https://github.com/deckhouse/deckhouse/pull/22542)
 - **[deckhouse]** Keep the CNI configuration source priority annotation on Secret kube-system/d8-cni-configuration owned by the deckhouse-hook field manager, so nelm no longer prunes it on cloud-provider converges
 - **[deckhouse]** Made module installation atomic and re-download incomplete versions. [#21462](https://github.com/deckhouse/deckhouse/pull/21462)
 - **[deckhouse]** Made validation webhooks return the Invalid reason. [#19904](https://github.com/deckhouse/deckhouse/pull/19904)
 - **[deckhouse]** Prevent NELM resource monitor reflector retries and handle resource namespaces correctly. [#22099](https://github.com/deckhouse/deckhouse/pull/22099)
 - **[deckhouse]** Re-enable kubernetes bindings in webhook-handler reload so hooks using `includeSnapshotsFrom` get populated snapshots. [#20644](https://github.com/deckhouse/deckhouse/pull/20644)
 - **[deckhouse]** Recover from panics in nelm client. [#19808](https://github.com/deckhouse/deckhouse/pull/19808)
 - **[deckhouse]** Resolve `registry.d8-system.svc` to a node running the in-cluster registry proxy during bootstrap, instead of always to `127.0.0.1`.
    Applying a discovered address restarts the Deckhouse Pod once.
 - **[deckhouse]** Restore ClusterAdmin read access to ModuleSettingsDefinition so the console can show module settings again.
 - **[deckhouse]** Restore ModuleIsInMaintenanceMode alert by switching to d8_module_config_maintenance sourced from ModuleConfig. [#19352](https://github.com/deckhouse/deckhouse/pull/19352)
 - **[deckhouse]** Restore kubectl plugin lookup in d8 k and d8 kubectl
 - **[deckhouse]** Revoke permission to use moduleconfig to user. [#19672](https://github.com/deckhouse/deckhouse/pull/19672)
 - **[deckhouse]** Show the Terminating phase while package repositories are being deleted
 - **[deckhouse]** Stop reserving platform public hostnames at admission; keep the ModuleConfig field so existing settings still validate. [#22534](https://github.com/deckhouse/deckhouse/pull/22534)
    ValidatingAdmissionPolicy reserved-public-hosts-* is removed. Ingresses that were denied because they matched publicDomainTemplate are allowed again. settings.reservedPublicHosts in ModuleConfig deckhouse remains accepted and is ignored. Enforcement returns in a later release.
 - **[deckhouse]** The d8 CLI, Deckhouse controller and webhook handler use patched compression, YAML and networking dependencies.
    Deckhouse and webhook-handler pods restart during the upgrade.
 - **[deckhouse]** The reserved public hosts policies no longer make every aggregated apiserver in the cluster watch all ConfigMaps, which left permission-browser-apiserver permanently unready and stopped namespace deletion cluster-wide. [#22462](https://github.com/deckhouse/deckhouse/pull/22462)
 - **[deckhouse]** Update d8 CLI and scoped runtime VEX exceptions for known vulnerabilities.
 - **[deckhouse]** Update runtime libraries and VEX exceptions for known vulnerabilities
 - **[deckhouse]** Used non-controller ownerRefs for multi-source package CRs. [#20045](https://github.com/deckhouse/deckhouse/pull/20045)
 - **[deckhouse]** bump addon-operator to run the module startup phase unconditionally [#22466](https://github.com/deckhouse/deckhouse/pull/22466)
 - **[dhctl]** Added an explicit error when the discovered node IP is empty. [#21356](https://github.com/deckhouse/deckhouse/pull/21356)
 - **[dhctl]** Added reverse tunnel reachability checks. [#20609](https://github.com/deckhouse/deckhouse/pull/20609)
 - **[dhctl]** Added support for CAPI v1beta2 when deleting clusters and machines on destroy. [#21134](https://github.com/deckhouse/deckhouse/pull/21134)
 - **[dhctl]** Added verbose logging to bootstrap-phase subcommands in dhctl. [#21301](https://github.com/deckhouse/deckhouse/pull/21301)
 - **[dhctl]** Apply all deckhouse prerequisites (registry pull secret, RBAC, cluster-configuration secrets, d8-cluster-uuid, ...) before the deckhouse Deployment during bootstrap, so the controller never starts ahead of resources it and its hooks read. [#21132](https://github.com/deckhouse/deckhouse/pull/21132)
 - **[dhctl]** Bootstrap creates the CloudPermanent nodes and the additional masters for providers configured through ModuleConfig. [#21951](https://github.com/deckhouse/deckhouse/pull/21951)
 - **[dhctl]** Bound the registry packages proxy to an OS-assigned local port to avoid collisions during parallel bootstrap. [#21042](https://github.com/deckhouse/deckhouse/pull/21042)
 - **[dhctl]** Destroy and abort of a static cluster now fail instead of reporting success when a control-plane node was not cleaned because of an SSH error or cleanup timeout.
 - **[dhctl]** Destroy no longer deletes the static CAPI Cluster, which made CAPS wipe masters added from StaticInstances and broke etcd quorum before dhctl cleaned them.
 - **[dhctl]** Fix dhctl converge-migration interactive run. [#19923](https://github.com/deckhouse/deckhouse/pull/19923)
 - **[dhctl]** Fix panic in in-cluster converge-migration run of dhctl. [#19823](https://github.com/deckhouse/deckhouse/pull/19823)
 - **[dhctl]** Fix reading discovered node name and IP during bootstrap and static cluster destroy on nodes with umask 027/077.
 - **[dhctl]** Fix static preflights for dhctl run outside an install container. [#19809](https://github.com/deckhouse/deckhouse/pull/19809)
 - **[dhctl]** Fix the static-instances-ssh-access preflight check failing with "read-only file system" when the installer runs in a pod. [#21996](https://github.com/deckhouse/deckhouse/pull/21996)
 - **[dhctl]** Fixed SSH cleanup in dhctl. [#20301](https://github.com/deckhouse/deckhouse/pull/20301)
 - **[dhctl]** Fixed StaticInstance SSH credential preflight checks in dhctl. [#21460](https://github.com/deckhouse/deckhouse/pull/21460)
 - **[dhctl]** Fixed a converge-migration failure when no nodes need deletion. [#19835](https://github.com/deckhouse/deckhouse/pull/19835)
 - **[dhctl]** Fixed a gRPC stream cancel deadlock in dhctl for Commander. [#20998](https://github.com/deckhouse/deckhouse/pull/20998)
 - **[dhctl]** Fixed a panic caused by nil dereference in the dhctl destroy command. [#19716](https://github.com/deckhouse/deckhouse/pull/19716)
 - **[dhctl]** Fixed a panic in Commander Attach options. [#20894](https://github.com/deckhouse/deckhouse/pull/20894)
 - **[dhctl]** Fixed a panic in static preflight. [#20392](https://github.com/deckhouse/deckhouse/pull/20392)
 - **[dhctl]** Fixed a panic in the dhctl converge command. [#19753](https://github.com/deckhouse/deckhouse/pull/19753)
 - **[dhctl]** Fixed an issue where resuming a multi-master cloud installation could run first-node setup on another control-plane node.
 - **[dhctl]** Fixed bootstrap in the `Local` registry mode. [#20516](https://github.com/deckhouse/deckhouse/pull/20516)
 - **[dhctl]** Fixed confirmation in dhctl. [#19917](https://github.com/deckhouse/deckhouse/pull/19917)
 - **[dhctl]** Fixed progress bar behavior in dhctl. [#20219](https://github.com/deckhouse/deckhouse/pull/20219)
 - **[dhctl]** Fixed terraform-auto-converger, terraform-state-exporter and `dhctl converge` failing on cloud clusters whose `cloud-provider-<name>` ModuleConfig has no `spec.enabled` field. dhctl now treats `spec.enabled` as optional and a ModuleConfig without it as disabled. [#23317](https://github.com/deckhouse/deckhouse/pull/23317)
 - **[dhctl]** Fixed the `pkill d8 k proxy` command in dhctl. [#20466](https://github.com/deckhouse/deckhouse/pull/20466)
 - **[dhctl]** Fixed the lock release command failing in an interactive terminal. [#20097](https://github.com/deckhouse/deckhouse/pull/20097)
 - **[dhctl]** Fixed the operation of `SSHProviderInitializer.Cleanup` for bootstrap commands. [#20096](https://github.com/deckhouse/deckhouse/pull/20096)
 - **[dhctl]** Fixed the terraform-auto-converger init container failing on clusters already migrated to OpenTofu - the migration check now skips planning when no Terraform state is stored in the cluster. [#23329](https://github.com/deckhouse/deckhouse/pull/23329)
 - **[dhctl]** Keep the SSH host list and master readiness checks in sync with the infrastructure state during master converge.
 - **[dhctl]** Omitted an error return when the static config is missing. [#20405](https://github.com/deckhouse/deckhouse/pull/20405)
 - **[dhctl]** Preflight checks are no longer re-run on every dhctl-server restart when the cluster config is unchanged. [#21108](https://github.com/deckhouse/deckhouse/pull/21108)
 - **[dhctl]** Prepared the control-plane template config for migration from ClusterConfiguration to ModuleConfig. [#19826](https://github.com/deckhouse/deckhouse/pull/19826)
 - **[dhctl]** Preserve existing SSH keys when switching to the temporary converge user.
 - **[dhctl]** Pull the external provider bundle from the upstream registry when dhctl runs outside the cluster, so manual converge/destroy no longer fails on the unreachable in-cluster registry mirror. [#21509](https://github.com/deckhouse/deckhouse/pull/21509)
 - **[dhctl]** Read external provider settings from its own bundle, so check and converge no longer fail on a download directory reused after bootstrap. [#21396](https://github.com/deckhouse/deckhouse/pull/21396)
 - **[dhctl]** Refuse to create the legacy provider Secret when editing the config of a ModuleConfig-driven cluster. [#21396](https://github.com/deckhouse/deckhouse/pull/21396)
 - **[dhctl]** Replaced app package references with the options package in multiple files. [#19702](https://github.com/deckhouse/deckhouse/pull/19702)
 - **[dhctl]** Restoring of handling api_server_url and api_server_token in dhctl [#23293](https://github.com/deckhouse/deckhouse/pull/23293)
 - **[dhctl]** The bootstrap terminal no longer shows glued lines, FAILED for bashible step attempts that recovered, or "Unhandled Error" from client-go.
 - **[dhctl]** Wait for stronghold cluster sync before node deletion [#19643](https://github.com/deckhouse/deckhouse/pull/19643)
 - **[dhctl]** trim grpc check response, increase grpc message size
 - **[docs]** Add info about kernel requirement for containerdv2 migration. [#19437](https://github.com/deckhouse/deckhouse/pull/19437)
 - **[docs]** Change security events docs [#20993](https://github.com/deckhouse/deckhouse/pull/20993)
 - **[docs]** External module documentation remains available when a page uses the module-include shortcode.
 - **[docs]** List Astra Linux Special Edition 1.8.7 with mandatory integrity control disabled for all Deckhouse 1.77 editions.
 - **[documentation]** Fix a memory leak in the documentation builder so memory is released between builds; add CPU/memory limits and an opt-in profiling endpoint. [#21934](https://github.com/deckhouse/deckhouse/pull/21934)
 - **[documentation]** The documentation builder uses patched versions of Hugo and the Go networking library.
    Documentation pods restart during the upgrade.
 - **[helm_lib]** Size the resources of a module whose `resourcesManagement` names a fractional quantity, instead of rendering a zero limit.
    Bumping `deckhouse_lib_helm` from `1.72.11` to `1.72.24` also drops the `drbd.linbit.com` taint
    tolerations from `helm_lib_tolerations`, so pods rendered through it no longer tolerate
    `lost-quorum`, `force-io-error` and `ignore-fail-over`, and aligns the VPA `maxAllowed` memory to
    the recommender's 64Mi quantum.
 - **[istio]** Add missing tools to proxyv2 images so the application-aware proxy termination hook works correctly. [#22040](https://github.com/deckhouse/deckhouse/pull/22040)
 - **[istio]** Added CARGO_PROXY to ztunnel image build [#20042](https://github.com/deckhouse/deckhouse/pull/20042)
 - **[istio]** Aligned CNI templates with upstream and fixed Istio 1.25 compatibility. [#20332](https://github.com/deckhouse/deckhouse/pull/20332)
 - **[istio]** CNI-node readonly root filesystem enable fix [#19762](https://github.com/deckhouse/deckhouse/pull/19762)
    When using containerdV2, the performance of istio-cni breaks when mounting internal paths.
 - **[istio]** Changed the proxy UID to 1337. [#20074](https://github.com/deckhouse/deckhouse/pull/20074)
 - **[istio]** Deckhouse update requirements now take into account Istio control planes that are still being removed.
 - **[istio]** Excluded Istio v1.27 images from the CSE build. [#20296](https://github.com/deckhouse/deckhouse/pull/20296)
 - **[istio]** Fix graceful draining of established HTTP connections when application pods terminate. [#22067](https://github.com/deckhouse/deckhouse/pull/22067)
 - **[istio]** Fix injected sidecars and gateways not getting a seccompProfile and an istio-proxy livenessProbe in some configurations.
 - **[istio]** Fix leaking istiod control plane after removing an Istio version or disabling the module.
 - **[istio]** Fix operator 1.25 startup with containerd v2 and RO rootfs [#21795](https://github.com/deckhouse/deckhouse/pull/21795)
 - **[istio]** Fix the istio module release failing for Istio 1.25 after `sidecar.resourcesManagement.static` is removed.
 - **[istio]** Fixed CVEs in Istio as part of the July security update. [#21548](https://github.com/deckhouse/deckhouse/pull/21548)
 - **[istio]** Fixed CVEs in istioctl. [#21496](https://github.com/deckhouse/deckhouse/pull/21496)
 - **[istio]** Fixed `alliance-healthcheck` keeping the sidecar of the previous Istio version after a `globalVersion` change.
 - **[istio]** Fixed access to api-proxy via ALB. [#21142](https://github.com/deckhouse/deckhouse/pull/21142)
 - **[istio]** Fixed ambient mode on nodes with legacy iptables, where `istio-cni-node` crashed on Istio 1.25 and used nftables instead of legacy iptables on Istio 1.27 and later.
    In ambient mode with Istio 1.27 or later, on nodes with legacy iptables, `istio-cni-node` switches from nftables to legacy iptables. Pods that were added to the mesh before the update keep their nftables rules. Restart these pods after the update. Otherwise, removing such a pod from the mesh without a restart leaves its old redirect rules in place, and the pod loses network connectivity.
 - **[istio]** Fixed ingressGateway advertise FQDN failing to create a ServiceEntry. [#19395](https://github.com/deckhouse/deckhouse/pull/19395)
 - **[istio]** Fixed istio module installation with nelm v2 when Istio is managed by the istio operator (versions below 1.27).
 - **[istio]** Fixed nelm rollout ordering for Certificate resources. [#20924](https://github.com/deckhouse/deckhouse/pull/20924)
 - **[istio]** Fixed the discovery_operator_versions_to_install hook to migrate from Istio 1.21 to 1.25. [#19434](https://github.com/deckhouse/deckhouse/pull/19434)
 - **[istio]** Fixed the istio module getting stuck when switching `globalVersion` from 1.21 while proxies are still connected to the 1.21 control plane.
 - **[istio]** Fixed werf files for Istio v1.27. [#20285](https://github.com/deckhouse/deckhouse/pull/20285)
 - **[istio]** More stable switching between Istio revisions. [#21034](https://github.com/deckhouse/deckhouse/pull/21034)
 - **[istio]** Restore Istiod pod anti-affinity for Istio 1.25 installations managed by the Sail Operator. [#22167](https://github.com/deckhouse/deckhouse/pull/22167)
 - **[istio]** Restore upstream sidecar injector defaults (HTTP probe rewriting under STRICT mTLS and default istio-proxy resources) for operator-free Istio revision v1x27.
 - **[istio]** Reverted setting readOnlyRootFilesystem to true in istio-init. [#21601](https://github.com/deckhouse/deckhouse/pull/21601)
 - **[istio]** Switching back to Istio 1.21 no longer removes the `networking.istio.io/v1` API from the Istio CRDs and no longer breaks the istio release.
 - **[istio]** The Istio operator now recovers Helm releases stuck in the `pending-*` or `uninstalling` state.
 - **[istio]** fixed CVEs in module images [#19364](https://github.com/deckhouse/deckhouse/pull/19364)
    module pods will be restarted
 - **[kube-dns]** Bumped Go dependencies in the sts-pods-hosts-appender-webhook and coredns images to fix known CVEs. [#21389](https://github.com/deckhouse/deckhouse/pull/21389)
    The CoreDNS and kube-dns components will be restarted after the update.
 - **[kube-dns]** Fixed a known vulnerability in the CoreDNS image.
    CoreDNS pods will be restarted.
 - **[kube-dns]** Fixed known vulnerabilities in the CoreDNS and sts-pods-hosts-appender images.
    CoreDNS pods will be restarted.
 - **[kube-dns]** Fixing of the subsystems list for modules. [#20925](https://github.com/deckhouse/deckhouse/pull/20925)
 - **[kube-dns]** Set resource limits for the `render-etc-hosts-with-cluster-domain-aliases` init container so that pods can be created in namespaces with a ResourceQuota on `limits.cpu`/`limits.memory`. [#23295](https://github.com/deckhouse/deckhouse/pull/23295)
 - **[kube-proxy]** Fixed known vulnerabilities in the kube-proxy images.
    kube-proxy pods will be restarted.
 - **[kube-proxy]** Fixed known vulnerabilities in the kube-proxy init-container image.
    kube-proxy pods will be restarted.
 - **[kube-proxy]** Fixed kube-proxy failing to start on Kubernetes 1.36 and higher because of the removed `TopologyAwareHints` feature gate. [#23336](https://github.com/deckhouse/deckhouse/pull/23336)
    The `d8-kube-proxy` pods will be restarted on all nodes.
 - **[kube-proxy]** Fixing of the subsystems list for modules. [#20925](https://github.com/deckhouse/deckhouse/pull/20925)
 - **[local-path-provisioner]** Add wildcard tolerations to the helper pod template so PVC provisioning works on tainted nodes after local-path-provisioner v0.0.32+. [#19447](https://github.com/deckhouse/deckhouse/pull/19447)
 - **[local-path-provisioner]** Backport HelperPod template validation to `local-path-provisioner` v0.0.34 to fix CVE-2026-44543 (HelperPod Template Injection, GHSA-7fxv-8wr2-mfc4, CVSS 8.7 High). [#20237](https://github.com/deckhouse/deckhouse/pull/20237)
    The `local-path-provisioner` Pod is restarted during the update. PV provisioning and teardown briefly pauses while the new Pod becomes `Ready`; existing volumes are not affected. If you use a custom `helperPod.yaml` template in the `local-path-config` ConfigMap, remove any unsupported security-sensitive settings before upgrading. Otherwise, the `local-path-provisioner` will reject the template after the update.
 - **[local-path-provisioner]** Update local-path-provisioner to v0.0.36 to pick up the upstream fix for CVE-2026-44543 (HelperPod template injection, CVSS 8.7). [#20449](https://github.com/deckhouse/deckhouse/pull/20449)
    Unsafe custom HelperPod settings in the `local-path-config` ConfigMap are no longer accepted. Default DKP installations are unaffected.
 - **[local-path-provisioner]** Updated `golang.org/x/net`, `golang.org/x/text` and `github.com/klauspost/compress` to fix CVEs.
 - **[local-path-provisioner]** `config.json` of the provisioner is serialized from a structure, and the CRD accepts in `spec.path` only an absolute path without quotes, backslashes, whitespace and control characters. A crafted path can no longer add manifests to the module release.
 - **[metallb]** Bumped Go dependencies in the metallb and l2lb images to fix known CVEs. [#21391](https://github.com/deckhouse/deckhouse/pull/21391)
    The `metallb` components (controller, speaker, l2lb) will be restarted.
 - **[metallb]** Fixed BGP migration to preserve pool allocation flags and allow users to manage migrated resources after switching ModuleConfig to version 3.
 - **[metallb]** Fixed CVE-2026-78661 and CVE-2026-97045 in the metallb and l2lb images.
    The metallb components (controller, speaker, l2lb) will restart after the update.
 - **[metallb]** Fixed creation of `BGPPeer` objects on Kubernetes 1.36+, which blocked BGP sessions and LoadBalancer IP announcements in BGP mode. [#23312](https://github.com/deckhouse/deckhouse/pull/23312)
 - **[metallb]** Fixed known vulnerabilities in the MetalLB images.
    metallb pods will be restarted.
 - **[multitenancy-manager]** A main namespace that a project template renders with the projects.deckhouse.io/unmanaged label keeps that label and its helm.sh/resource-policy: keep annotation on an upgrade, so an uninstall of the release no longer deletes it.
 - **[multitenancy-manager]** A project parameter can no longer inject objects into the rendered project manifests. [#22091](https://github.com/deckhouse/deckhouse/pull/22091)
    Values taken from `Project.spec.parameters` are now quoted where they are substituted into the
    shipped project templates, and a parameter that changes the structure of the rendered manifests
    rather than only their values is refused for any template, including custom ones. An administrator
    name may no longer contain control characters, and `clusterLogDestinationName` must be a Kubernetes
    object name or empty. Both are checked from the reconcile loop as well as at admission, so a
    project already carrying such a value goes into an error state on its next reconcile rather than
    at its next edit; the same holds for a custom template that turns a parameter into several objects
    or into YAML, which is refused when the project is created, edited, or reconciled with a change to
    apply. The module's admission policy now also matches CREATE, so objects labelled
    `heritage: multitenancy-manager` can only be created by the module itself.
 - **[multitenancy-manager]** D8NamespaceToBeAdopted now fires once per cluster and shows the number of affected namespaces and a command to list them.
    Before updating, review Alertmanager routes and silences for `D8NamespaceToBeAdopted`. The alert drops the `target_namespace` label, so filters for specific namespaces stop matching it. To match the cluster-wide alert, use `alertname="D8NamespaceToBeAdopted"` and `d8_module="multitenancy-manager"`. The `d8_multitenancy_manager_namespace_to_be_adopted` metric retains `target_namespace`.
 - **[multitenancy-manager]** Disabling the module now removes the cluster-objects grant webhooks, which used to stay behind and block writes in project namespaces.
    The grant webhooks are now removed together with the module. On a cluster where `multitenancy-manager` is already disabled at the update, the `cluster-objects-grants-defaulting` and `cluster-objects-grants-validator` webhook configurations left by earlier versions stay, and writes to grantable resources in project namespaces (for example, removing a PVC finalizer) keep failing with `service "multitenancy-manager" not found`. Delete them by hand:
    `d8 k delete mutatingwebhookconfiguration cluster-objects-grants-defaulting`
    `d8 k delete validatingwebhookconfiguration cluster-objects-grants-validator`
    Nothing has to be done on clusters where the module is enabled.
 - **[multitenancy-manager]** Fixed CVE-2026-116585, CVE-2026-116586 and CVE-2026-116587 in `github.com/go-jose/go-jose/v4` and CVE-2026-78661 and CVE-2026-97045 in `golang.org/x/net`.
 - **[multitenancy-manager]** Fixed CVE-2026-63209 in `github.com/klauspost/compress`.
 - **[multitenancy-manager]** Fixed CVE-2026-78659, CVE-2026-78660, CVE-2026-78663, CVE-2026-78669 and CVE-2026-97032 in `golang.org/x/net`.
 - **[multitenancy-manager]** Fixed CVE-2026-85280 in `github.com/go-openapi/swag/yamlutils` and CVE-2026-116591 in `github.com/klauspost/compress`.
 - **[multitenancy-manager]** Fixed CVE-2026-97044 and CVE-2026-97047 in `golang.org/x/net`.
 - **[multitenancy-manager]** Fixed a vulnerability in the `multitenancy-manager` image.
 - **[multitenancy-manager]** Fixed vulnerabilities in the `multitenancy-manager` image. [#23361](https://github.com/deckhouse/deckhouse/pull/23361)
 - **[multitenancy-manager]** Grant and project admission webhooks no longer deadlock the Deckhouse queue when the multitenancy-manager backend denies, is slow, or is unreachable. [#20700](https://github.com/deckhouse/deckhouse/pull/20700)
 - **[multitenancy-manager]** Harden authn/authz validations and quote digit-only Project administrator names. [#22083](https://github.com/deckhouse/deckhouse/pull/22083)
    Existing ModuleConfigs with idTokenTTL >= 6h raise D8UserAuthnIDTokenTTLTooLong until lowered.
    User.spec.password patches after create are rejected; reset via UserOperation or d8 iam user reset-password.
 - **[multitenancy-manager]** Refresh grant webhook CA bundles after the admission certificate is rotated. [#22822](https://github.com/deckhouse/deckhouse/pull/22822)
 - **[multitenancy-manager]** The D8NamespaceToBeAdopted alert now has severity 8 and says that after the update to Deckhouse Platform 1.78.5 or later an adopted namespace can still be deleted directly and its template parameters changed on it until its Project is changed.
 - **[multitenancy-manager]** The Project conversions of the next release are registered in advance, so reads and writes of projects keep working while webhook-handler is updated in HA mode.
 - **[multitenancy-manager]** The controller takes its leader lease with any number of replicas, so a rollout of a single-replica installation no longer has two pods upgrading project Helm releases at once.
    In single-replica installations a new controller pod reconciles projects only after the previous pod has stopped and released the lease. If the previous pod is lost without a shutdown, for example together with its node, the new pod starts reconciling projects 60 to about 78 seconds after it starts.
 - **[multitenancy-manager]** The module manager role no longer grants authoring of project templates. [#22331](https://github.com/deckhouse/deckhouse/pull/22331)
    `d8:manage:permission:module:multitenancy-manager:edit` no longer grants write access to
    `projecttemplates`. A `ProjectTemplate` renders into a release applied by a ServiceAccount bound
    to `cluster-admin`, and its `spec.resourcesTemplate` is arbitrary, so authoring one is equivalent
    to holding `cluster-admin` and is not a module-level permission.
    
    Reading templates stays in `d8:manage:permission:module:multitenancy-manager:view`, and creating a
    `Project` on an existing template stays in the edit role. The legacy `ClusterAdmin` access level
    and the `kubeadm:cluster-admins` group keep the right. A subject that authored templates through
    the manager role has to be granted one of those instead.
 - **[multitenancy-manager]** The rollback of an interrupted first install of a project no longer deletes the namespace the project was made for.
 - **[multitenancy-manager]** The webhooks no longer leave zombie processes in webhook-handler until it runs out of pids.
 - **[multitenancy-manager]** fix cve [#21986](https://github.com/deckhouse/deckhouse/pull/21986)
 - **[namespace-configurator]** The namespace-configurator module now applies configured labels and annotations to matching namespaces after multitenancy-manager is disabled, even if they retain the heritage=multitenancy-manager label.
    If `multitenancy-manager` is disabled, existing rules can now overwrite or remove labels and annotations on namespaces that retain `heritage=multitenancy-manager`. Rolling back does not restore previous values. To keep these namespaces excluded, add their names to `excludeNames` in every matching rule before upgrading.
 - **[network-gateway]** Fix dnsmasq (DHCP) and snat containers crash-loop. [#22150](https://github.com/deckhouse/deckhouse/pull/22150)
 - **[network-gateway]** Fixed user and group in ConfigMap [#22296](https://github.com/deckhouse/deckhouse/pull/22296)
    network-gateway pod's will be restarted
 - **[network-gateway]** Updated dnsmasq to v2.92-alt2 to address multiple security vulnerabilities. [#19928](https://github.com/deckhouse/deckhouse/pull/19928)
 - **[network-policy-engine]** Fixed known vulnerabilities in the kube-router image.
    network-policy-engine pods will be restarted.
 - **[network-policy-engine]** Reverted module stage from Deprecated back to General Availability to stop false deprecation alerts. [#20294](https://github.com/deckhouse/deckhouse/pull/20294)
 - **[node-local-dns]** Bump Go dependencies in the coredns helper image to fix known CVEs. [#21871](https://github.com/deckhouse/deckhouse/pull/21871)
    The node-local-dns DaemonSet pods will restart after the update.
 - **[node-local-dns]** Bumped Go dependencies in the safe-updater and stale-dns-connections-cleaner images to fix known CVEs. [#21389](https://github.com/deckhouse/deckhouse/pull/21389)
    The `node-local-dns` components will be restarted.
 - **[node-local-dns]** Fixed DNS errors during node-local-dns pod restarts in clusters with Cilium.
 - **[node-local-dns]** Fixed a known vulnerability in the node-local-dns CoreDNS image.
    node-local-dns pods will be restarted.
 - **[node-local-dns]** Fixed known vulnerabilities in the node-local-dns images.
    node-local-dns pods will be restarted.
 - **[node-manager]** A CAPI node no longer boots without a bootstrap token when its NodeGroup is new.
 - **[node-manager]** A StaticInstance whose StaticMachine was deleted is returned to Pending and becomes available for bootstrapping again instead of staying out of the pool forever.
 - **[node-manager]** A node-manager release no longer waits for capi-controller-manager when neither capi nor its webhooks change.
 - **[node-manager]** Added RBAC policies for PersistentVolumes managed by capi-controller-manager. [#19291](https://github.com/deckhouse/deckhouse/pull/19291)
 - **[node-manager]** Added RBAC rules for node-manager. [#19720](https://github.com/deckhouse/deckhouse/pull/19720)
 - **[node-manager]** Added cleanup for oversized MCM MachineSet revision history annotation [#19652](https://github.com/deckhouse/deckhouse/pull/19652)
 - **[node-manager]** Annotate CAPI MachineDeployments with CPU/memory capacity for scale-from-zero [#21824](https://github.com/deckhouse/deckhouse/pull/21824)
 - **[node-manager]** CAPI crd served version fix [#19665](https://github.com/deckhouse/deckhouse/pull/19665)
 - **[node-manager]** Creating or re-applying an already-existing StaticInstance no longer fails address validation. [#21108](https://github.com/deckhouse/deckhouse/pull/21108)
 - **[node-manager]** Deployed `node-group-exporter` only after the cluster is bootstrapped. [#21008](https://github.com/deckhouse/deckhouse/pull/21008)
 - **[node-manager]** Detect integrity-enabled containerd v2 builds from their version on CSE nodes.
 - **[node-manager]** Disable HTTP keep-alives in kubernetes-api-proxy `/readyz` probes so connections close immediately after each check.
    Static pods and DaemonSet pods of `kubernetes-api-proxy` will restart.
 - **[node-manager]** Enabled hostNetwork for node-controller during bootstrap. [#19974](https://github.com/deckhouse/deckhouse/pull/19974)
 - **[node-manager]** Filled empty Instance.spec.nodeRef when the linked Machine reports a node name. [#20432](https://github.com/deckhouse/deckhouse/pull/20432)
    <what to expect for users, possibly MULTI-LINE>, required if impact_level is high ↓
 - **[node-manager]** Fix CVEs in fencing-agent and cluster-autoscaler images (CVE-2026-56852, GHSA-hrxh-6v49-42gf, CVE-2026-46600). [#22374](https://github.com/deckhouse/deckhouse/pull/22374)
 - **[node-manager]** Fix MCM autoscaler failures during deletion annotation cleanup and startup without node groups, and keep CAPI autoscaling working in clusters with manually joined Static nodes.
 - **[node-manager]** Fix NodeCapacity calculation. [#22719](https://github.com/deckhouse/deckhouse/pull/22719)
 - **[node-manager]** Fix `StaticInstance` getting stuck in a bootstrap loop after cleanup, and status patches failing on legacy conditions.
 - **[node-manager]** Fix create_rbac_and_certificate_for_kubernetes_api_proxy hook behavior. [#22419](https://github.com/deckhouse/deckhouse/pull/22419)
 - **[node-manager]** Fix d8-shutdown-inhibitor failing to start on nodes where another package overrides the logind inhibit delay. [#22530](https://github.com/deckhouse/deckhouse/pull/22530)
 - **[node-manager]** Fix fencing-agent crash when starting on a node in maintenance mode. [#20527](https://github.com/deckhouse/deckhouse/pull/20527)
    Nodes in maintenance mode could previously cause the fencing-agent to crash while attempting to arm the watchdog. The agent now skips watchdog arming during maintenance and resumes it automatically afterwards.
 - **[node-manager]** Fixed TLS vulnerabilities for `capi-controller-manager`. [#20144](https://github.com/deckhouse/deckhouse/pull/20144)
 - **[node-manager]** Fixed `StaticInstance` webhook markers and corrected `SSHCredentials` conversion logs for `v1alpha1`/`v1alpha2`. [#19757](https://github.com/deckhouse/deckhouse/pull/19757)
 - **[node-manager]** Fixed a duplicate v1alpha2 version in the NodeGroup CRD. [#20844](https://github.com/deckhouse/deckhouse/pull/20844)
 - **[node-manager]** Fixed a node-controller rollout deadlock on single-master clusters. [#21181](https://github.com/deckhouse/deckhouse/pull/21181)
 - **[node-manager]** Fixed cluster-autoscaler alert rules for MCM mode. [#20866](https://github.com/deckhouse/deckhouse/pull/20866)
 - **[node-manager]** Fixed cluster-autoscaler not scaling CAPI node groups up from zero for pods requesting ephemeral storage, and putting the whole scale-up of a multi-zone node group into a single zone.
 - **[node-manager]** Fixed cluster-autoscaler scale-from-zero node label verification. [#20948](https://github.com/deckhouse/deckhouse/pull/20948)
    low
 - **[node-manager]** Fixed cluster-autoscaler stopping autoscaling of all node groups and restarting every two hours when an MCM node group has `minPerZone` equal to `maxPerZone`.
 - **[node-manager]** Fixed cluster-autoscaler using node group names without the cluster prefix after a Deckhouse restart, which stopped autoscaling and triggered the `D8ClusterAutoscalerTooManyErrors` alert.
 - **[node-manager]** Fixed constant NodeGroup status updates by node-controller on every Node update.
 - **[node-manager]** Fixed the CAPI MachineHealthCheck replacing cloud nodes that take longer than 5 minutes to become Ready after registering, and limited remediation to when at most half of the CAPI machines are unhealthy.
    The cloud MachineHealthCheck is updated in existing clusters. A node in Ready=False is replaced after 10 minutes instead of 5 (Ready=Unknown still after 5), and remediation stops while more than 50% of the cluster's CAPI machines are unhealthy.
 - **[node-manager]** Fixed the convert static cluster configuration hook. [#21345](https://github.com/deckhouse/deckhouse/pull/21345)
 - **[node-manager]** Fixed the keep-policy hook failing when the CAPI conversion webhook is unavailable. [#20990](https://github.com/deckhouse/deckhouse/pull/20990)
 - **[node-manager]** Hide the CAPS SSH key and sudo password in SSHCredentials from users without the `sshcredentials/sensitive` subresource. [#22632](https://github.com/deckhouse/deckhouse/pull/22632)
    The SSH key and sudo password in `SSHCredentials` (used by CAPS to reach static nodes) are now
    returned as `<omitted>` to callers without `get` on the `sshcredentials/sensitive` subresource,
    masked in the audit log, and encrypted in etcd when `apiserver.encryptionEnabled` is on.
    `d8:manage:infrastructure:viewer` and `:manager` no longer see these values. CAPS still does, and
    so does every holder of a `deckhouse.io` wildcard, since `*` matches subresources: `SuperAdmin`,
    the `kubeadm:cluster-admins` group, and the `deckhouse` and `webhook-handler` SAs of `d8-system`.
    
    For masked readers the `last-applied-configuration` annotation disappears from `get -o yaml`,
    and creating an `SSHCredentials` with `<omitted>` fails with `422 Invalid` — editing still works.
    Treat previously exposed keys as leaked and rotate them. With `apiserver.encryptionEnabled` on,
    rewrite existing objects to encrypt them: `d8 k get sshcredentials -o json | d8 k replace -f -`.
 - **[node-manager]** Hooks no longer fail the module run when a NodeGroup, Node or NodeUser is deleted between the snapshot and the patch. Such failures delayed the readiness of the `deckhouse` pod in clusters that delete NodeGroups often.
 - **[node-manager]** Improve fencing-agent health monitor logging — warn on fallback feeding, error on watchdog starvation, add diagnostic context to all feeding log messages. [#19400](https://github.com/deckhouse/deckhouse/pull/19400)
    Operators can now detect degraded fencing states (quorum loss, API unreachability) through log levels and diagnostic fields without parsing log messages.
 - **[node-manager]** Include system labels in CAPI MachineDeployment capacity annotation for correct scale-from-zero behavior [#20174](https://github.com/deckhouse/deckhouse/pull/20174)
    On CAPI-based clusters (DVP, VCD, zVirt, Dynamix, HuaweiCloud), scale-from-zero now correctly handles pods with nodeSelector targeting system labels (node.deckhouse.io/group, node.deckhouse.io/type, node-role.kubernetes.io/<ng-name>). Previously such pods remained Pending indefinitely when NodeGroup had minPerZone=0. No user action required — the fix is applied automatically on upgrade.
 - **[node-manager]** Increase the capi-controller-manager VPA maximum memory recommendation to prevent health-check failures and restarts under memory pressure. [#23203](https://github.com/deckhouse/deckhouse/pull/23203)
 - **[node-manager]** MachineDeployment `spec.replicas` is no longer dropped on upgrade, so cloud nodes are not recreated. [#22338](https://github.com/deckhouse/deckhouse/pull/22338)
    Fixes recreation of all CloudEphemeral nodes on upgrade to 1.76.9. The MachineDeployment
    replica count was dropped and the MachineDeployment was scaled to zero.
 - **[node-manager]** Made shutdown-inhibitor set the GracefulShutdownPostpone condition only to True or False. [#20716](https://github.com/deckhouse/deckhouse/pull/20716)
 - **[node-manager]** Master controllers leave an unreachable master after about 100 seconds and are not evicted from a single master.
 - **[node-manager]** Master controllers no longer tolerate keys from `customTolerationKeys`, so a key that repeats a built-in one no longer blocks pod updates.
    node-controller, capi-controller-manager, machine-controller-manager and bashible-apiserver do not run on a master tainted with a key from `global.modules.placement.customTolerationKeys`. Remove such taints from the master NodeGroup before the update.
 - **[node-manager]** Nodes trust the registry CA from a ModuleSource that has `dockerCfg` set again.
    bashible-apiserver no longer skips such ModuleSources, so their CA is added to the node configuration. Bashible will be rerun on all nodes.
 - **[node-manager]** Prevented a kube-api-proxy outage when upstreams.json contains null or empty data. [#20026](https://github.com/deckhouse/deckhouse/pull/20026)
 - **[node-manager]** Reduce node-manager Helm release Secret size to avoid exceeding the 1 MiB etcd limit on clusters with many Static or Hybrid NodeGroups.
 - **[node-manager]** Reduced MachineDeployment creationTimeout to 5m for AWS spot instances. [#19073](https://github.com/deckhouse/deckhouse/pull/19073)
    <what to expect for users, possibly MULTI-LINE>, required if impact_level is high ↓
 - **[node-manager]** Removed the conflicting `ms` short name from the CAPI MachineSet CRD. [#21189](https://github.com/deckhouse/deckhouse/pull/21189)
 - **[node-manager]** Require a non-empty cluster UUID when rendering the node bootstrap script, preventing static nodes from stalling ~20m on a registry-packages-proxy 404. [#21132](https://github.com/deckhouse/deckhouse/pull/21132)
 - **[node-manager]** Restore the default maxSurge behavior for NodeGroups with maxSurgePerZone set to 0.
 - **[node-manager]** Stop caps-controller-manager from rewriting StaticInstance objects in a hot loop when a connectivity check fails, which caused a sustained load on etcd. [#23207](https://github.com/deckhouse/deckhouse/pull/23207)
    A StaticInstance whose connectivity check fails now keeps its reservation for the whole bootstrap window instead of returning to the pool on every failed attempt, and the bootstrap (20 min) and cleanup (10 min) timeouts, which previously never fired, are now reachable.
    If nothing ever ran on the host, the bootstrap timeout returns the instance to the pool after 20 minutes as before.
    If the host was already bootstrapped in part, the instance returns only through MachineHealthCheck remediation (nodeStartupTimeoutSeconds: 1200) plus the cleanup timeout, so it becomes available again roughly 20 + 10 minutes after the failure, and remediation reboots the host as part of the cleanup.
 - **[node-manager]** fix webook validation in node-controller on cri changes in nodegroup. [#20050](https://github.com/deckhouse/deckhouse/pull/20050)
 - **[node-manager]** hook to restore apiVersion on CAPI resources. [#20330](https://github.com/deckhouse/deckhouse/pull/20330)
 - **[node-manager]** node-controller no longer removes taints set by other components on the first reconcile of Static and CloudPermanent nodes. [#22988](https://github.com/deckhouse/deckhouse/pull/22988)
 - **[node-manager]** node-controller reads the CAPI instance-class checksum from a helm-rendered ConfigMap instead of a possibly stale MachineTemplate, so MachineDeployments follow InstanceClass changes and their bootstrap Secrets keep a valid token. [#22909](https://github.com/deckhouse/deckhouse/pull/22909)
    CAPI NodeGroups whose MachineDeployment was stuck on an old MachineTemplate are rolled to the current InstanceClass after the update, within maxSurgePerZone/maxUnavailablePerZone. Groups already on the current template are not touched.
 - **[openvpn]** Fixed known vulnerabilities in the ovpn-admin and easyrsa-migrator images.
 - **[prometheus]** Fixed CVEs in the `alertmanager`, `alerts-receiver`, `grafana-v10`, `memcached`, `mimir`, `prometheus`, `promxy` and `trickster` images by bumping dependencies and rebuilding on the golang builder. [#20395](https://github.com/deckhouse/deckhouse/pull/20395)
    Prometheus, Grafana, Alertmanager, and other monitoring components will be restarted.
 - **[registry-packages-proxy]** Added a fast path for already installed packages and improved logging in rpp-get. [#20015](https://github.com/deckhouse/deckhouse/pull/20015)
 - **[registry-packages-proxy]** Fixed registry-packages-proxy hanging after a cache error and serving corrupted packages, which blocked node updates.
 - **[registry-packages-proxy]** Grant registry-packages-proxy RBAC to read unmasked registry credentials (modulesources/sensitive, packagerepositories/sensitive), restoring authentication to private registries. [#21513](https://github.com/deckhouse/deckhouse/pull/21513)
 - **[registry-packages-proxy]** Reject CSE node packages with untrusted manifest signatures, including requests through registry aliases and cached downloads.
    The registry-packages-proxy pods will be restarted.
 - **[registry-packages-proxy]** The bootstrap port serves the manifest and the layer of the rpp-get image, so a node can verify the binary it installs.
 - **[registry-packages-proxy]** The proxy serves `deckhouse-cli` and `deckhouse-cli/plugins/<name>` images from the registry root above the cluster's edition repository. [#22391](https://github.com/deckhouse/deckhouse/pull/22391)
 - **[registry-packages-proxy]** deckhouse-cli and plugin downloads now work in registries filled by `d8 mirror push`; the proxy probes the cluster repo first, then the edition-trimmed root, and remembers the working one. [#22661](https://github.com/deckhouse/deckhouse/pull/22661)
 - **[registry]** Bump dependencies in registry.
 - **[registry]** Fix the order in which the Unmanaged params are stored for the fallback to the Legacy mode. [#22976](https://github.com/deckhouse/deckhouse/pull/22976)
 - **[registry]** Fixed known vulnerabilities in the docker-auth image.
    The registry in-cluster proxy and node services pods will be restarted.
 - **[registry]** Fixed the air-gapped bootstrap in the `Local` mode from a bundle with more than 1000 tags in one repository. The bundle registry now paginates `tags/list` and `_catalog` with the `Link` header, so all images are copied to the node.
 - **[registry]** In the `Proxy` mode, reuse upstream auth challenges and tokens instead of requesting them before every request to the upstream registry.
 - **[registry]** Require brackets around IPv6 upstream registry URL hosts and accept bracketed addresses with or without a port.
 - **[registry]** The update to DP 1.78 is held as soon as `registry.mode` `Proxy` or `Local`, or a switch between `Direct` and `Unmanaged`, is set in the `deckhouse` ModuleConfig, and the message of the held release lists the migration steps for each mode.
    A cluster that uses `Proxy` or `Local` of the previous registry implementation, or `Direct` without the `registry` ModuleConfig, is not updated to DP 1.78, as before. This now also applies from the moment such a mode is set in the `deckhouse` ModuleConfig, before the switch starts. Migrate as described in "Migrating from the previous implementation to the current one" in the registry documentation. Clusters already prepared for the migration are not affected.
 - **[registrypackages]** Bump `containerd` v2 to 2.2.7 and patch `crictl` 1.36.0 Go dependencies to fix known CVEs. [#22152](https://github.com/deckhouse/deckhouse/pull/22152)
    Nodes with `ContainerdV2` will restarts the `containerd` service .
 - **[registrypackages]** Bump kubernetes-cni to 1.9.1 and update vulnerable Go dependencies to fix CVEs. [#21963](https://github.com/deckhouse/deckhouse/pull/21963)
 - **[registrypackages]** Bumped `containerd` to 1.7.36 / 2.2.9 and OpenTelemetry to 1.45.0 in `containerd` and `crictl` to fix CVEs.
 - **[registrypackages]** Bumped containerd to 1.7.35/2.2.8; bumped grpc, x/crypto, and websocket in containerd, crictl, and Kubernetes 1.32–1.36 gomod patches. [#23087](https://github.com/deckhouse/deckhouse/pull/23087)
 - **[registrypackages]** Close CVEs in `cfssl`, `docker-registry` and `rpp-get` by bumping vulnerable Go dependencies, and build `yq` from `pm` at 4.53.6. [#22684](https://github.com/deckhouse/deckhouse/pull/22684)
 - **[registrypackages]** Fix AppArmor denying signals between processes of one container on Ubuntu kernels 7.0.0-41 and later.
    containerd restarts on all nodes. On nodes where the old AppArmor profile is already loaded, the fix applies after a node reboot.
 - **[registrypackages]** Fix dm-verity devices that could never be closed for containerd 2.2.7 (CSE only). [#22807](https://github.com/deckhouse/deckhouse/pull/22807)
 - **[registrypackages]** Fixed known vulnerabilities in the kubernetes-cni package.
 - **[registrypackages]** Fsync the EROFS layer blob in `containerd` before committing snapshot metadata, so an unclean shutdown can no longer leave an unmountable image layer. [#23145](https://github.com/deckhouse/deckhouse/pull/23145)
 - **[registrypackages]** Nodes stop trusting `emSign ECC Root CA - G3` and Comodo `AAA Certificate Services`, the roots behind the compromised eMudhra intermediate CAs.
    TLS connections from nodes to hosts whose certificates chain to `emSign ECC Root CA - G3` or Comodo `AAA Certificate Services` (eMudhra / emSign issued) will fail. Reissue such certificates from another CA before the update.
 - **[registrypackages]** Support rebuilding legacy image layers and preserve verity data in CSE.
 - **[registrypackages]** Update containerdv2 patch
 - **[registrypackages]** Update google.golang.org/grpc to v1.85.0 in containerd 1.7.36 and 2.2.10 to prevent a CRI gRPC deadlock under heavy concurrent load.
    containerd will be restarted on all nodes.
 - **[registrypackages]** Updated `registrypackages/docker-registry` image Go dependencies to fix Go CVEs. [#20377](https://github.com/deckhouse/deckhouse/pull/20377)
 - **[registrypackages]** Updated the Mozilla CA snapshot used by d8-ca-updater and made the build fail on trusted expired certificates. [#20939](https://github.com/deckhouse/deckhouse/pull/20939)
 - **[registrypackages]** rpp-get tries every registry-packages-proxy endpoint before an attempt fails and retries connection timeouts, so a node that reaches only the master of its own zone during bootstrap joins the cluster.
 - **[service-with-healthchecks]** Annotations and labels of a ServiceWithHealthchecks are now copied to the Service created for it. [#22835](https://github.com/deckhouse/deckhouse/pull/22835)
    After the update, the controller adds the annotations and labels of every ServiceWithHealthchecks to the Service created for it.
    If a ServiceWithHealthchecks of the `LoadBalancer` type carries annotations that configure the load balancer
    (`network.deckhouse.io/load-balancer-ips`, `network.deckhouse.io/load-balancer-shared-ip-key` and similar),
    the load balancer controller applies them and may assign a different address to the service, which causes a short interruption of the connections.
 - **[service-with-healthchecks]** Bumped Go dependencies in the `service-with-healthchecks` image to fix known CVEs. [#21392](https://github.com/deckhouse/deckhouse/pull/21392)
    The `service-with-healthchecks` components (controller, agent) will be restarted.
 - **[service-with-healthchecks]** Fixed a load balancer losing all its endpoints for good after a target pod was replaced. [#22979](https://github.com/deckhouse/deckhouse/pull/22979)
    The `service-with-healthchecks` controller and agent are restarted.
    A `ServiceWithHealthchecks` that was left in `NotAllEndpointsAreReady` with no EndpointSlice
    recovers automatically once the updated agent starts, no manual action is needed.
 - **[service-with-healthchecks]** Fixed an API server overload issue ("status storm"), resolved validation errors for ClusterIP services, corrected pod readiness evaluation logic, and improved code quality. [#19455](https://github.com/deckhouse/deckhouse/pull/19455)
    The `service-with-healthchecks` status logic was heavily refactored to reduce API and etcd load. If you rely on `lastProbeTime` observability on every probe, explicitly enable `verboseStatus` in the module configuration.
 - **[service-with-healthchecks]** Fixed metrics endpoints being reachable without going through kube-rbac-proxy authorization. [#23166](https://github.com/deckhouse/deckhouse/pull/23166)
 - **[service-with-healthchecks]** Status updates were refactored.
    The controller and agent pods will be restared.
 - **[service-with-healthchecks]** Stopped publishing terminated pods in EndpointSlices and started publishing pods being deleted as terminating endpoints. [#22836](https://github.com/deckhouse/deckhouse/pull/22836)
    Endpoints for pods in a terminal phase (Failed/Succeeded) are no longer published. In DVP clusters this prevents traffic from being routed to a VirtualMachine IP that has been reused by another pod. Pods being deleted are now published with the serving and terminating conditions, which enables the graceful shutdown flow for consumers. Pod readiness is derived from the PodReady condition, and stale probe results are reset when a pod becomes not ready, is recreated, or changes its IP.
 - **[terraform-manager]** Fixed known vulnerabilities in opentofu.
    The terraform-manager pods will be restarted.
 - **[terraform-manager]** Fixed the `to-tofu-migrator` init container of `terraform-auto-converger` failing to resolve the provider bundle digest, which kept auto-converge from starting.
 - **[user-authn]** A DexAuthenticator with a name longer than 45 characters no longer logs its users out on every run of the hook.
 - **[user-authn]** A DexClient or a DexAuthenticator in a namespace whose name YAML reads as a number or a boolean no longer breaks the user-authn release.
 - **[user-authn]** A password reset of a local user keeps the replaced password in the password history, and the password change form refuses the current password in every case.
    After a reset, the previous password cannot be reused when passwordHistoryLimit is set; the current password cannot be set again through the change form, and a lowered passwordHistoryLimit applies at the next password change.
 - **[user-authn]** Added the missing `kubeconfigPublishAPIEncodedName` field to CSE OpenAPI values. [#20864](https://github.com/deckhouse/deckhouse/pull/20864)
 - **[user-authn]** Adding the allow-access-to-kubernetes annotation to a DexClient or a DexAuthenticator now requires cluster-level authority over the user-authn module. [#22358](https://github.com/deckhouse/deckhouse/pull/22358)
    Only a subject allowed to update the user-authn ModuleConfig, or the Deckhouse service account, may add the `dexclient.deckhouse.io/allow-access-to-kubernetes` or `dexauthenticator.deckhouse.io/allow-access-to-kubernetes` annotation. Objects that already carry it keep working and stay editable by their owners as long as they are updated in place. A GitOps controller that deletes and recreates such an object instead of patching it will have the recreation denied, and the object will come back without access to the Kubernetes API unless the controller's service account is allowed to update the user-authn ModuleConfig.
 - **[user-authn]** Administrator lock now blocks login, password grant, and refresh without passwordPolicy.lockout. [#22630](https://github.com/deckhouse/deckhouse/pull/22630)
 - **[user-authn]** An idTokenTTL of 6h or more no longer stops Deckhouse from starting; it raises the D8UserAuthnIDTokenTTLTooLong alert and blocks the update to the next minor release until it is lowered. [#23267](https://github.com/deckhouse/deckhouse/pull/23267)
    A cluster still on 1.76 whose user-authn ModuleConfig sets idTokenTTL to 6h or more updates to this release without Deckhouse crash-looping, and stays on it until idTokenTTL is lowered below 6h. A cluster already crash-looping on 1.77.0 or 1.77.1 does not recover by itself, since the release controller runs in the pod that is down; set failurePolicy Ignore on the module-configs.deckhouse-webhook.deckhouse.io webhook of the deckhouse-webhook ValidatingWebhookConfiguration, lower idTokenTTL below 6h, and restart the deckhouse pod.
 - **[user-authn]** Commander releases older than 1.18 can grant Kubernetes API access on DexClient again. [#22521](https://github.com/deckhouse/deckhouse/pull/22521)
 - **[user-authn]** Default DKP gateway requirement is removed from dex-authenticator template.
 - **[user-authn]** Dex answers the refresh of a locked user, of a user deleted from the local store or LDAP, and of a claimed or expired refresh token with `invalid_grant` (HTTP 400), so that applications and a Dex that signs in through this one send the user to sign in.
    Dex pods restart. A client of Dex that expects HTTP 429 on the refresh of a locked user, HTTP 500 for a deleted one, or `invalid_request` for a claimed or expired refresh token gets HTTP 400 `invalid_grant`. The password and token exchange grants and the sign-in page answer as before.
 - **[user-authn]** Dex garbage collection deletes every expired AuthRequest in one pass and runs every 30 seconds while AuthRequests expire, so a stream of unfinished sign-ins no longer fills the AuthRequest quota.
 - **[user-authn]** DexClient and DexAuthenticator now honour the value of the allow-access-to-kubernetes annotation instead of merely its presence. [#21979](https://github.com/deckhouse/deckhouse/pull/21979)
    The `dexclient.deckhouse.io/allow-access-to-kubernetes` and
    `dexauthenticator.deckhouse.io/allow-access-to-kubernetes` annotations were previously
    evaluated by key presence, so any value — including "false" — granted the client the
    right to obtain tokens with `aud=kubernetes` and placed it into `trustedPeers` of the
    `kubernetes` OAuth2Client, whose tokens kube-apiserver accepts.
    
    The value is now parsed as a boolean. Only 1, t, T, TRUE, true and True grant the
    capability. Any other value, including "false", "0", "yes", "enabled" and an empty
    string, disables it; unparseable values are rejected with a warning in the
    deckhouse Pod log naming the object and the offending value.
    
    Affected: clusters with a DexClient or DexAuthenticator that carries the annotation
    with a value other than a boolean true. Those objects lose access to the Kubernetes
    API on update, which for most of them is the behaviour their author intended.
    
    Before updating, run
    `kubectl get dexclient,dexauthenticator -A -o json | jq -r '.items[] | select(.metadata.annotations | to_entries[]? | select(.key | endswith("deckhouse.io/allow-access-to-kubernetes")) | .value | ascii_downcase | IN("1","t","true") | not) | "\(.kind)/\(.metadata.namespace)/\(.metadata.name)"'`
    and, for every object listed, either set the annotation to "true" if it genuinely needs
    Kubernetes API access, or remove the annotation to confirm it does not.
 - **[user-authn]** DexProviderCheck accepts corporate `.local` names and private IP addresses when checking sign-in URLs.
 - **[user-authn]** Drop the dead per-DexAuthenticator redirect URI from the privileged kubernetes OAuth2 client. [#22360](https://github.com/deckhouse/deckhouse/pull/22360)
 - **[user-authn]** Fix Dex token refresh with upstream providers that rotate refresh tokens (GitLab), which logged users out every `idTokenTTL`. [#21685](https://github.com/deckhouse/deckhouse/pull/21685)
 - **[user-authn]** Fixed CVE-2026-116585, CVE-2026-116586 and CVE-2026-116587 in `github.com/go-jose/go-jose/v4` and CVE-2026-78661 and CVE-2026-97045 in `golang.org/x/net`.
 - **[user-authn]** Fixed CVE-2026-128085 in `go.opentelemetry.io/otel/trace`.
 - **[user-authn]** Fixed CVE-2026-78659, CVE-2026-78660, CVE-2026-78663, CVE-2026-78669 and CVE-2026-97032 in `golang.org/x/net`.
 - **[user-authn]** Fixed CVE-2026-97044 and CVE-2026-97047 in `golang.org/x/net`.
 - **[user-authn]** Fixed CVEs in the module images. [#23373](https://github.com/deckhouse/deckhouse/pull/23373)
 - **[user-authn]** Fixed DexAuthenticator pod creation under ResourceQuota by setting init container CPU/memory limits to the sum of main container limits. [#21313](https://github.com/deckhouse/deckhouse/pull/21313)
 - **[user-authn]** Fixed vulnerabilities in the `kubeconfig-generator` image.
 - **[user-authn]** Harden authn/authz validations and quote digit-only Project administrator names. [#22083](https://github.com/deckhouse/deckhouse/pull/22083)
    Existing ModuleConfigs with idTokenTTL >= 6h raise D8UserAuthnIDTokenTTLTooLong until lowered.
    User.spec.password patches after create are rejected; reset via UserOperation or d8 iam user reset-password.
 - **[user-authn]** Improve basic-auth-proxy request handling, cache implementation, and shutdown behavior. [#20076](https://github.com/deckhouse/deckhouse/pull/20076)
 - **[user-authn]** In Deckhouse CSE, a DexProvider with `enableBasicAuth` is rejected, since the edition does not ship the basic authentication proxy; the CSE copy of the CRD also gets the LDAP TLS checks of the module.
    In Deckhouse CSE, a DexProvider that already has `enableBasicAuth: true` keeps it after the update, and any change to its `oidc` or `ldap` section is rejected until `enableBasicAuth` is set to `false`. The same holds for an LDAP provider that combines `insecureNoSSL` with `startTLS`, `insecureSkipVerify` or `rootCAData`. Set `enableBasicAuth: false` and resolve the LDAP TLS settings on such providers.
 - **[user-authn]** Issue a dedicated OAuth2 client secret per DexAuthenticator instead of reusing the shared cluster client secret. [#22360](https://github.com/deckhouse/deckhouse/pull/22360)
    On upgrade, every DexAuthenticator that carries the
    `dexauthenticator.deckhouse.io/allow-access-to-kubernetes` annotation gets a freshly generated client
    secret, because it previously received the client secret of the privileged `kubernetes` OAuth2 client
    instead. Its pods roll once and users of those applications may have to sign in again. Each rotation is
    written to the Deckhouse log as `Rotating DexAuthenticator client secret that reused the shared kubernetes
    client secret`, with the authenticator name and namespace.
    
    If that annotation was ever used outside the `d8-*` and `kube-*` namespaces, the shared secret must be
    considered disclosed to anyone who could read Secrets in those namespaces, and has to be rotated by hand.
    Deleting the Secret alone does not rotate it: while the value is non-empty in memory the owning hook
    re-renders the same one. Rotate it as follows.
    
    1. If a GitOps tool syncs the `d8-user-authn` namespace, exclude
       `Secret/kubernetes-dex-client-app-secret` from that sync first, otherwise it is restored to the old
       value.
    2. Blank the stored value:
       `kubectl -n d8-user-authn patch secret kubernetes-dex-client-app-secret --type merge -p '{"data":{"secret":""}}'`
    3. Drop the in-memory copy: `kubectl -n d8-system rollout restart deployment/deckhouse`
    4. Check that `kubectl -n d8-user-authn get secret kubernetes-dex-client-app-secret -o jsonpath='{.data.secret}'`
       now differs from the previous value. If it does not, the module re-rendered the old value before the
       restart took effect; repeat steps 2 and 3.
    
    The blast radius of that rotation is wider than the `kubernetes` client alone. The same value is the client
    secret of the `kubeconfig-generator`, `kubeconfig-publish-api` and every `kubeconfig-<slug>` OAuth2 client,
    and it is passed to basic-auth-proxy as `--ldap-client-secret`. In-cluster consumers are re-rendered and
    their pods roll automatically, but kubeconfig files already downloaded from the kubeconfig generator carry
    the old client secret and can no longer refresh their tokens, so their users must download a new
    kubeconfig. Already issued ID tokens keep working until they expire, at most `settings.idTokenTTL`.
    
    Deleting and recreating a DexAuthenticator is always a safe way to force a fresh per-authenticator secret:
    the credentials Secret is regenerated with the resource. Its content is owned by Deckhouse, so no GitOps
    change is needed for the per-authenticator rotation itself.
 - **[user-authn]** Local users keep the passwords they changed in Dex when the cluster updates from 1.76.
 - **[user-authn]** Protected applications keep serving users during a short dex outage and during restarts.
 - **[user-authn]** Quote DexProvider-derived values rendered into the basic-auth-proxy Deployment and the Dex configuration file to prevent YAML injection. [#22354](https://github.com/deckhouse/deckhouse/pull/22354)
 - **[user-authn]** Raise the AuthRequest quota of Dex from 10000 to 25000.
 - **[user-authn]** Reject mutually exclusive LDAP TLS settings in DexProvider; alert on legacy objects. [#19844](https://github.com/deckhouse/deckhouse/pull/19844)
    spec.ldap.insecureNoSSL combined with startTLS, insecureSkipVerify, or a non-empty rootCAData is now rejected by the CRD. Pre-existing DexProvider objects with such combinations keep working but trigger
    D8DexProviderLDAPTLSConflict until updated. Audit with: kubectl get dexproviders.deckhouse.io -o yaml | yq '.items[] | select(.spec.type=="LDAP") | {name: .metadata.name, ldap: .spec.ldap | pick(["insecureNoSSL","startTLS","insecureSkipVerify","rootCAData"])}'
 - **[user-authn]** Reject newly introduced group membership cycles while allowing existing cycles to be repaired.
 - **[user-authn]** Reject whitespace in DexProvider OIDC scopes, which the OAuth2 protocol cannot represent. [#22354](https://github.com/deckhouse/deckhouse/pull/22354)
    `spec.oidc.scopes` items are now validated against `^\S+$` in both served versions of DexProvider. A scope containing whitespace could never work, because OAuth2 passes scopes as a space-delimited list, but it was previously admitted and silently broke authentication. Stored objects are not invalidated, however a DexProvider holding such a value is rejected on its next write until the value is corrected, which also affects a GitOps flow that reapplies the object unchanged.
 - **[user-authn]** Remove list access to Dex password and offline-session storage from the user-authn read-only and cluster-admin roles. [#22364](https://github.com/deckhouse/deckhouse/pull/22364)
    Subjects holding only the user-authn view role or the legacy ClusterAdmin user-authn role can no longer list `passwords.dex.coreos.com` or `offlinesessionses.dex.coreos.com`. Use `User` objects for user inventory instead.
 - **[user-authn]** Restrict the Job that issues the `basic-auth-proxy` certificate to the read-only front-proxy CA files and cover it with a SecurityPolicyException.
 - **[user-authn]** The `idTokenTTL` description and the `D8UserAuthnIDTokenTTLTooLong` alert say that a value of 6 hours or more is replaced with `5h59m` by the next settings version, and what lowering it does to DexAuthenticator sessions and issued ID tokens.
 - **[user-authn]** The kubeconfig generator web UI shows a banner that it is removed in 1.78 and that kubeconfig is now available in the Deckhouse console.
 - **[user-authn]** The legacy publish API certificate hook no longer deletes TLS secrets in d8-user-authn on deckhouse restart. [#22269](https://github.com/deckhouse/deckhouse/pull/22269)
 - **[user-authn]** The policy gating the allow-access-to-kubernetes annotation no longer applies to platform components, and proves authority with a create permission on the dexclients/allow-access-to-kubernetes and dexauthenticators/allow-access-to-kubernetes subresources instead of write access to the user-authn ModuleConfig. [#22390](https://github.com/deckhouse/deckhouse/pull/22390)
    Setting the annotation no longer requires write access to the user-authn ModuleConfig. Module administrators are unaffected, as their roles already carry the new permission, and so are the platform's own components in `d8-system` and `kube-system`. Any other subject that sets the annotation, a cluster provisioner in particular, has to be granted `create` on the subresource, which for a single namespace is:
    
        apiVersion: rbac.authorization.k8s.io/v1
        kind: Role
        metadata:
          name: allow-access-to-kubernetes
          namespace: <namespace>
        rules:
        - apiGroups: ["deckhouse.io"]
          resources: ["dexclients/allow-access-to-kubernetes", "dexauthenticators/allow-access-to-kubernetes"]
          verbs: ["create"]
    
    bound to the subject with a RoleBinding in the same namespace, or with a ClusterRole and a ClusterRoleBinding to grant it cluster-wide.
 - **[user-authn]** The webhooks no longer leave zombie processes in webhook-handler until it runs out of pids.
 - **[user-authn]** UserOperation no longer keeps the bcrypt password hash in spec.resetPassword.newPasswordHash after the operation completes. [#20281](https://github.com/deckhouse/deckhouse/pull/20281)
 - **[user-authn]** basic-auth-proxy no longer forwards reserved `system:` groups and usernames from the external directory to kube-apiserver. [#21978](https://github.com/deckhouse/deckhouse/pull/21978)
    Affects clusters where `publishAPI` is enabled together with `enableBasicAuth` on a
    Crowd, OIDC or LDAP `DexProvider`. Both are disabled by default, so a default
    installation is not affected.
    
    Previously the proxy copied directory group names into the `X-Remote-Group` header
    verbatim. Because kube-apiserver trusts that header from this proxy, a user in a
    directory group literally named `system:masters` was granted cluster-admin. Group
    names are chosen by the directory administrator, not by Kubernetes.
    
    After updating, any group whose name begins with `system:` is dropped before the
    request reaches kube-apiserver, and each drop is logged by the basic-auth-proxy pod
    with the user and the group name. A user authenticating with a `system:`-prefixed
    username is refused with `403 Forbidden`. This matches the `userValidationRules`
    already enforced on the OIDC/JWT path.
    
    Before updating, audit your directory for groups whose name begins with `system:`
    and check whether anyone currently relies on one to reach the Kubernetes API through
    basic auth. Such users will lose those privileges on update and must be granted
    access through a normal group bound by RBAC instead. Check the basic-auth-proxy logs
    after updating for `dropping group` messages.
 - **[user-authn]** dex-authenticator no longer writes the request headers, cookies included, to the log when the CSRF cookie is missing.
 - **[user-authn]** fix cve [#21986](https://github.com/deckhouse/deckhouse/pull/21986)
 - **[user-authz]** An AuthorizationRule in a namespace whose name YAML reads as a number, a boolean or null no longer breaks the module's bindings.
 - **[user-authz]** Extend cluster-admin clusterrole  with kubelet-api-admin rights. [#19878](https://github.com/deckhouse/deckhouse/pull/19878)
 - **[user-authz]** Fix multitenancy check hooks [#22178](https://github.com/deckhouse/deckhouse/pull/22178)
 - **[user-authz]** Fix multitenancy validatiing webhook to read effective enableMultiTenancy from the Module `v1alpha2` CR [#21967](https://github.com/deckhouse/deckhouse/pull/21967)
 - **[user-authz]** Fixed CVE-2026-128085 in `go.opentelemetry.io/otel/sdk` and CVE-2026-128085 in `go.opentelemetry.io/otel/trace`.
 - **[user-authz]** Fixed CVE-2026-78659, CVE-2026-78660, CVE-2026-78663, CVE-2026-78669 and CVE-2026-97032 in `golang.org/x/net` and CVE-2026-56851 in `golang.org/x/text`.
 - **[user-authz]** Fixed CVE-2026-78661 and CVE-2026-97045 in `golang.org/x/net`.
 - **[user-authz]** Fixed CVE-2026-97044 and CVE-2026-97047 in `golang.org/x/net`.
 - **[user-authz]** Fixed CVEs in the `permission-browser-apiserver` image. [#23324](https://github.com/deckhouse/deckhouse/pull/23324)
 - **[user-authz]** Grant custom ClusterRoles (annotated with `user-authz.deckhouse.io/access-level`) through one aggregated ClusterRole per access level, so the number of bindings per ClusterAuthorizationRule/AuthorizationRule no longer depends on the number of such roles. [#22967](https://github.com/deckhouse/deckhouse/pull/22967)
    During the first `user-authz` release after the update the per-role bindings are protected from the release engine, the aggregated ones are created, and the per-role bindings are deleted right after the release. Permissions granted through annotated ClusterRoles stay in place throughout.
    The `user-authz.deckhouse.io/access-level` label is now set automatically on annotated ClusterRoles.
    In audit logs, access granted through annotated ClusterRoles is attributed to `user-authz:<level>:custom` instead of the individual ClusterRole.
 - **[user-authz]** Group the module alerts under a group named apart from the alerts themselves, so the incident shelf accepts them. [#22994](https://github.com/deckhouse/deckhouse/pull/22994)
 - **[user-authz]** Harden authn/authz validations and quote digit-only Project administrator names. [#22083](https://github.com/deckhouse/deckhouse/pull/22083)
    Existing ModuleConfigs with idTokenTTL >= 6h raise D8UserAuthnIDTokenTTLTooLong until lowered.
    User.spec.password patches after create are rejected; reset via UserOperation or d8 iam user reset-password.
 - **[user-authz]** Hide namespace existence in access denials. [#22077](https://github.com/deckhouse/deckhouse/pull/22077)
 - **[user-authz]** Honor CAR-independent RBAC in webhook and permission-browser [#21243](https://github.com/deckhouse/deckhouse/pull/21243)
    With `enableMultiTenancy` enabled in the `user-authz` settings, effective permissions now include both ClusterAuthorizationRule and Kubernetes RBAC permissions. Existing RoleBinding and ClusterRoleBinding objects that were previously ignored outside the ClusterAuthorizationRule scope may become effective after the upgrade. Review existing RBAC bindings for affected users and groups.
 - **[user-authz]** Managers who assign roles by range can again change DexProviders, UserOperations, Users and Groups of identities that hold a ClusterAuthorizationRule.
 - **[user-authz]** Reject local Group names and User emails that collide with a subject already granted privileges by an authorization rule. [#22352](https://github.com/deckhouse/deckhouse/pull/22352)
    Creating a `Group` or a `User`, or renaming an existing one, so that `Group.spec.name` matches a group subject or `User.spec.email` matches a user subject of an existing AuthorizationRule or ClusterAuthorizationRule is now rejected, preventing an unintended privilege grant. The email is compared after lowercasing, since that is the form that reaches the token. Set the `user-authz.deckhouse.io/allow-authorization-rule-collision` annotation to `"true"` on the object if the collision is intentional. Already existing objects keep working and only produce a warning. Any declarative flow that manages both the rule and the identity is affected, not only one that deletes and recreates the identity: a first-time apply denies the `Group` or `User` whenever the rule happens to be applied first, and nothing guarantees the order. Add the annotation to such objects before upgrading. Deleting a `Group` or a `User` whose name is still a subject of a rule now produces a warning, since the rule keeps granting that name.
 - **[user-authz]** Remove node subresources from the RBACv2 viewer permission role [#22392](https://github.com/deckhouse/deckhouse/pull/22392)
    The `d8:manage:permission:subsystem:kubernetes:view_resources` role no longer grants `nodes/proxy`,
    `nodes/log`, `nodes/metrics` and `nodes/stats`. Users holding `d8:manage:kubernetes:viewer`,
    `d8:manage:infrastructure:viewer` or any role aggregating them lose access to the kubelet API through
    `/api/v1/nodes/<node>/proxy/...`. `nodes` themselves stay readable. Automation that relied on reaching
    the kubelet API with one of these roles must be granted a dedicated role explicitly.
 - **[user-authz]** The RBACv2 roles d8:manage:* and d8:use:role:* keep the rights of the modules that have already switched to the capability labels of the next release while the upgrade to it is in progress.
 - **[user-authz]** The `D8UserAuthzLegacyRBACv2CustomRoleFound` alert lists every custom role that selects capabilities by the `rbac.deckhouse.io/kind: manage|use` label or by the aggregation label of a lineage the next role model does not collect, or that loses its RoleBindings in the namespaces of the modules, and the FAQ describes how to prepare such a role before the update without losing access.
 - **[user-authz]** The authorization webhook answers the requests in flight when it restarts instead of denying them.
 - **[user-authz]** The authorization webhook keeps applying ClusterAuthorizationRules when a `limitNamespaces` entry is not a valid regular expression; the entry is left out, and its rule covers fewer namespaces.
    Before, such an entry stopped the webhook from reloading the rules, so subjects of rules added later, and every subject after a restart of the webhook, were not limited to their namespaces. Subjects of a rule whose only entry is invalid now get no namespace through the entries of that rule.
 - **[user-authz]** The authorization webhook no longer restarts while the API server is unreachable, which could deadlock the control plane on bootstrap or an API server restart with multitenancy enabled.
 - **[user-authz]** The identity-assign check treats an identity with every permission across the cluster, such as a subject of `cluster-admin` bound by a ClusterRoleBinding, as SuperAdmin.
    Such identities can write ClusterAuthorizationRules, Users and Groups that carry `SuperAdmin` or `cluster-admin`. A ClusterAuthorizationRule gives this right only without `namespaceSelector` and `limitNamespaces` and, with multi-tenancy on, only with `allowAccessToSystemNamespaces: true`, even if it grants `cluster-admin`.
 - **[user-authz]** The webhooks no longer leave zombie processes in webhook-handler until it runs out of pids.
 - **[user-authz]** User-authz-webhook now uses the node-local kube-apiserver endpoint for its discovery cache and liveness check, instead of resolving the `kubernetes.default` DNS name. [#21066](https://github.com/deckhouse/deckhouse/pull/21066)
    This release fixes an issue where transient cluster DNS failures could cause the user-authz-webhook to restart, temporarily denying all Kubernetes API requests until DNS recovered.
 - **[user-authz]** a `kube-apiserver` health probes no longer fail when `authz-webhook` is unavailable.
 - **[user-authz]** fix cve [#21986](https://github.com/deckhouse/deckhouse/pull/21986)
 - **[vertical-pod-autoscaler]** Fix a panic in vpa-updater and vpa-admission-controller when a pod with a container without resources is capped to a LimitRange of type Pod.
 - **[vertical-pod-autoscaler]** Reduce VPA memory recommendation rounding from 64Mi to 16Mi and round CPU recommendations up to 10m. [#22525](https://github.com/deckhouse/deckhouse/pull/22525)
    The `vpa-recommender` pod is restarted and recommendations are recalculated with the new granularity.
    Memory recommendations will generally become lower (less over-provisioning), CPU recommendations become
    multiples of 10m. VPA objects with `updateMode: Auto`/`Recreate` may evict and recreate pods to apply
    the updated requests.

## Chore


 - **[admission-policy-engine]** Adapt e2e tests to release-1.77.
 - **[candi]** Base images updated to v3.1.24
 - **[candi]** Bump patch versions of Kubernetes images.
    Kubernetes control-plane components will restart, kubelet will restart
 - **[candi]** Enable the `DRADeviceTaints` feature gate by default for Kubernetes 1.34+. [#21708](https://github.com/deckhouse/deckhouse/pull/21708)
    kube-apiserver, kube-scheduler, and kube-controller-manager will restart on clusters running Kubernetes 1.34 or newer.
 - **[candi]** Migrated bashible bootstrap from kubectl to d8-curl for Kubernetes API calls. [#19023](https://github.com/deckhouse/deckhouse/pull/19023)
 - **[candi]** Removed the default for encryptionAlgorithm in the ClusterConfiguration OpenAPI spec. [#20975](https://github.com/deckhouse/deckhouse/pull/20975)
 - **[candi]** Set kubelet `serializeImagePulls` to `false` to allow parallel image pulls on nodes. [#20415](https://github.com/deckhouse/deckhouse/pull/20415)
    Kubelet configuration changes on nodes and is applied through the normal node reconfiguration flow.
 - **[candi]** Update d8 to v0.33.22 and remove obsolete ELF build dependencies.
 - **[candi]** Updated base images to v1.3.22 to address yq CVEs. [#21864](https://github.com/deckhouse/deckhouse/pull/21864)
 - **[candi]** base images updated to 3.1.23
 - **[candi]** base images updated to v3.1.27
 - **[candi]** base_images - fix base/distroless final image [#22345](https://github.com/deckhouse/deckhouse/pull/22345)
    low
 - **[candi]** bump cosign to 3.1.3/2.6.5 [#22761](https://github.com/deckhouse/deckhouse/pull/22761)
 - **[candi]** minget removed from alt_base_images [#22723](https://github.com/deckhouse/deckhouse/pull/22723)
 - **[candi]** update base images [#22177](https://github.com/deckhouse/deckhouse/pull/22177)
 - **[cilium-hubble]** Moved the Hubble UI build assets to the network dependency repositories.
 - **[cloud-provider-aws]** Removed the legacy d8-cni-configuration hook and Helm template. [#20834](https://github.com/deckhouse/deckhouse/pull/20834)
 - **[cloud-provider-aws]** Reverted the removal of the legacy d8-cni-configuration hook and Helm template. [#21043](https://github.com/deckhouse/deckhouse/pull/21043)
 - **[cloud-provider-azure]** Removed the legacy d8-cni-configuration hook and Helm template. [#20834](https://github.com/deckhouse/deckhouse/pull/20834)
 - **[cloud-provider-azure]** Reverted the removal of the legacy d8-cni-configuration hook and Helm template. [#21043](https://github.com/deckhouse/deckhouse/pull/21043)
 - **[cloud-provider-dvp]** Bumped the capdvp-controller-manager cluster-api dependency to v1.12.3. [#20664](https://github.com/deckhouse/deckhouse/pull/20664)
 - **[cloud-provider-dvp]** Removed the legacy d8-cni-configuration hook and Helm template. [#20834](https://github.com/deckhouse/deckhouse/pull/20834)
 - **[cloud-provider-dvp]** Reverted the removal of the legacy d8-cni-configuration hook and Helm template. [#21043](https://github.com/deckhouse/deckhouse/pull/21043)
 - **[cloud-provider-dvp]** migrated the DVP CSI driver system dependencies to the Container Factory package manager. [#22595](https://github.com/deckhouse/deckhouse/pull/22595)
 - **[cloud-provider-dynamix]** Removed the legacy d8-cni-configuration hook and Helm template. [#20834](https://github.com/deckhouse/deckhouse/pull/20834)
 - **[cloud-provider-dynamix]** Reverted the removal of the legacy d8-cni-configuration hook and Helm template. [#21043](https://github.com/deckhouse/deckhouse/pull/21043)
 - **[cloud-provider-gcp]** Removed the legacy d8-cni-configuration hook and Helm template. [#20834](https://github.com/deckhouse/deckhouse/pull/20834)
 - **[cloud-provider-gcp]** Reverted the removal of the legacy d8-cni-configuration hook and Helm template. [#21043](https://github.com/deckhouse/deckhouse/pull/21043)
 - **[cloud-provider-huaweicloud]** Removed the legacy d8-cni-configuration hook and Helm template. [#20834](https://github.com/deckhouse/deckhouse/pull/20834)
 - **[cloud-provider-huaweicloud]** Reverted the removal of the legacy d8-cni-configuration hook and Helm template. [#21043](https://github.com/deckhouse/deckhouse/pull/21043)
 - **[cloud-provider-openstack]** Removed the legacy d8-cni-configuration hook and Helm template. [#20834](https://github.com/deckhouse/deckhouse/pull/20834)
 - **[cloud-provider-openstack]** Reverted the removal of the legacy d8-cni-configuration hook and Helm template. [#21043](https://github.com/deckhouse/deckhouse/pull/21043)
 - **[cloud-provider-vcd]** Removed the legacy d8-cni-configuration hook and Helm template. [#20834](https://github.com/deckhouse/deckhouse/pull/20834)
 - **[cloud-provider-vcd]** Reverted the removal of the legacy d8-cni-configuration hook and Helm template. [#21043](https://github.com/deckhouse/deckhouse/pull/21043)
 - **[cloud-provider-vsphere]** Added module hook and template rendering tests for hybrid clusters with the vSphere cloud provider. [#19209](https://github.com/deckhouse/deckhouse/pull/19209)
 - **[cloud-provider-vsphere]** Removed the legacy d8-cni-configuration hook and Helm template. [#20834](https://github.com/deckhouse/deckhouse/pull/20834)
 - **[cloud-provider-vsphere]** Reverted the removal of the legacy d8-cni-configuration hook and Helm template. [#21043](https://github.com/deckhouse/deckhouse/pull/21043)
 - **[cloud-provider-vsphere]** move csi-vsphere-syncer image from 000-common into the cloud-provider-vsphere module [#21839](https://github.com/deckhouse/deckhouse/pull/21839)
 - **[cloud-provider-yandex]** Removed the legacy d8-cni-configuration hook and Helm template. [#20834](https://github.com/deckhouse/deckhouse/pull/20834)
 - **[cloud-provider-yandex]** Reverted the removal of the legacy d8-cni-configuration hook and Helm template. [#21043](https://github.com/deckhouse/deckhouse/pull/21043)
 - **[cloud-provider-zvirt]** Removed the legacy d8-cni-configuration hook and Helm template. [#20834](https://github.com/deckhouse/deckhouse/pull/20834)
 - **[cloud-provider-zvirt]** Reverted the removal of the legacy d8-cni-configuration hook and Helm template. [#21043](https://github.com/deckhouse/deckhouse/pull/21043)
 - **[cni-cilium]** BPF conntrack, NAT, neighbor and socket reverse NAT map sizes can now be set per node with CiliumNodeConfig. [#23385](https://github.com/deckhouse/deckhouse/pull/23385)
    `cilium-agent` Pods will be restarted.
 - **[cni-cilium]** Enabled BPF trace events for the Hubble module by default. [#21550](https://github.com/deckhouse/deckhouse/pull/21550)
 - **[cni-cilium]** Moved the Cilium agent build caches and dependencies to the network dependency repositories.
 - **[cni-simple-bridge]** Fixed securityContext and added SecurityPolicyException [#21765](https://github.com/deckhouse/deckhouse/pull/21765)
 - **[common]** Added Ingress Nginx controller 1.15 and removed controller 1.10 with its `nginxProfilingEnabled` flag. [#19509](https://github.com/deckhouse/deckhouse/pull/19509)
    Users must switch to controller version 1.12 or newer.
 - **[common]** Moved the `extended-monitoring` module from the embedded to the external source. [#20670](https://github.com/deckhouse/deckhouse/pull/20670)
    extended-monitoring module
 - **[common]** Moved the `ingress-nginx` module from the embedded to the external source. [#20528](https://github.com/deckhouse/deckhouse/pull/20528)
    All the `ingress-nginx` module Pods will be restarted.
 - **[common]** Moved the `log-shipper` module to an external source. [#19710](https://github.com/deckhouse/deckhouse/pull/19710)
    log-shipper module
 - **[common]** Moved the `monitoring-applications` module from the embedded to the external source. [#21464](https://github.com/deckhouse/deckhouse/pull/21464)
    monitoring-applications module
 - **[common]** Moved the `monitoring-custom` module from the embedded to the external source. [#20667](https://github.com/deckhouse/deckhouse/pull/20667)
    monitoring-custom module
 - **[common]** Moved the `monitoring-kubernetes` module from the embedded to the external source. The Helm deprecated-API check and `autoK8sVersion` release requirement were migrated to `control-plane-manager`. [#21006](https://github.com/deckhouse/deckhouse/pull/21006)
    monitoring-kubernetes module
 - **[common]** Moved the `monitoring-ping` module from the embedded to the external source. [#20642](https://github.com/deckhouse/deckhouse/pull/20642)
 - **[common]** Moved the `prometheus-metrics-adapter` module from the embedded to the external source. [#20634](https://github.com/deckhouse/deckhouse/pull/20634)
    prometheus-metrics-adapter module
 - **[common]** Moved the `prometheus-pushgateway` module from the embedded to the external source. [#20591](https://github.com/deckhouse/deckhouse/pull/20591)
 - **[common]** Moved the `upmeter` module from the embedded to the external source. [#20869](https://github.com/deckhouse/deckhouse/pull/20869)
    upmeter
 - **[common]** Reduced the final release size by removing unused common images. [#20590](https://github.com/deckhouse/deckhouse/pull/20590)
 - **[common]** Refactored RBACv1 roles (User and ClusterEditor) for the IngressNginxController resource in `ingress-nginx`. [#19911](https://github.com/deckhouse/deckhouse/pull/19911)
 - **[common]** Remove `etcdctl` and `etcdutl` from the debug container image. [#22006](https://github.com/deckhouse/deckhouse/pull/22006)
 - **[common]** Removed the legacy get_cni_secret hook and cniSecretData values field. [#20834](https://github.com/deckhouse/deckhouse/pull/20834)
 - **[common]** Reverted the removal of the legacy get_cni_secret hook and cniSecretData values field. [#21043](https://github.com/deckhouse/deckhouse/pull/21043)
 - **[common]** Switch leftover Go image builds to builder/golang and pm instead of Alpine/apk [#21686](https://github.com/deckhouse/deckhouse/pull/21686)
 - **[common]** Updated IngressNginxController API to support improved resource management. [#18461](https://github.com/deckhouse/deckhouse/pull/18461)
 - **[common]** Updated `RUSTFLAGS` in `log-shipper` to improve security. [#18642](https://github.com/deckhouse/deckhouse/pull/18642)
 - **[control-plane-manager]** Disabled the kube-api QPS rate limit for kube-controller-manager. [#20410](https://github.com/deckhouse/deckhouse/pull/20410)
 - **[control-plane-manager]** Update Kubernetes patch versions to 1.34.10, 1.35.7 and 1.36.3 [#21932](https://github.com/deckhouse/deckhouse/pull/21932)
 - **[deckhouse-controller]** Bump nelm to v1.31.0. The `status.tracking` report of Application now has the operation graph (`id`, `category`, `dependsOn`), the `Canceled` status, and no `waitingFor`. [#23191](https://github.com/deckhouse/deckhouse/pull/23191)
 - **[deckhouse-controller]** Bumped Kubernetes libraries to support Kubernetes 1.36. [#20488](https://github.com/deckhouse/deckhouse/pull/20488)
 - **[deckhouse-controller]** Updated addon-operator to v1.23.3. [#21170](https://github.com/deckhouse/deckhouse/pull/21170)
 - **[deckhouse]** Allow ClusterAdmin manage ModuleSettingsDefinitions with RBAC. [#21749](https://github.com/deckhouse/deckhouse/pull/21749)
 - **[deckhouse]** Built base-for-go on the distroless builder/golang image. [#20531](https://github.com/deckhouse/deckhouse/pull/20531)
 - **[deckhouse]** Bump dmt v0.1.91. [#21236](https://github.com/deckhouse/deckhouse/pull/21236)
 - **[deckhouse]** Created the monitoring-security module in CSE. [#20063](https://github.com/deckhouse/deckhouse/pull/20063)
 - **[deckhouse]** Decouple from dhctl/cmd/commands. [#19624](https://github.com/deckhouse/deckhouse/pull/19624)
 - **[deckhouse]** Finish failed operations. [#19236](https://github.com/deckhouse/deckhouse/pull/19236)
 - **[deckhouse]** Merge the monitoring-deckhouse module (dashboard, alert rules, PodMonitor) into the deckhouse module. [#20727](https://github.com/deckhouse/deckhouse/pull/20727)
 - **[deckhouse]** Removed the `app` short name from the `Application` resource. [#22138](https://github.com/deckhouse/deckhouse/pull/22138)
 - **[deckhouse]** Removed the in-tree operator-prometheus, prometheus, and loki modules; they are now sourced externally. [#20884](https://github.com/deckhouse/deckhouse/pull/20884)
 - **[deckhouse]** Update nelm version to v1.30.3. [#23005](https://github.com/deckhouse/deckhouse/pull/23005)
 - **[dhctl]** Increased attempts for creating Deckhouse manifests in dhctl. [#20494](https://github.com/deckhouse/deckhouse/pull/20494)
 - **[docs]** Added Search API and OpenSearch admin API documentation for Deckhouse Code. [#21234](https://github.com/deckhouse/deckhouse/pull/21234)
 - **[docs]** Added ability to to specify localized title and description in OpenAPI example to render them in the documentation. [#21688](https://github.com/deckhouse/deckhouse/pull/21688)
 - **[docs]** Info about editions for egressgateway has been edited. [#19545](https://github.com/deckhouse/deckhouse/pull/19545)
 - **[docs]** List Astra Linux SE 1.8.7 as supported for Deckhouse EE with mandatory integrity control disabled.
 - **[docs]** Listed the d8 dist command group in the Deckhouse CLI overview.
 - **[docs]** Local authentication article in product documentation updated via [#20187](https://github.com/deckhouse/deckhouse/pull/20187)
 - **[docs]** Upgrade Hugo to v0.161.1. [#20131](https://github.com/deckhouse/deckhouse/pull/20131)
 - **[documentation]** Fix CVEs. Upgrade Hugo to v0.161.1 in documentation builder. [#20131](https://github.com/deckhouse/deckhouse/pull/20131)
 - **[go_lib]** Removed the legacy get_cni_secret hook library. [#20834](https://github.com/deckhouse/deckhouse/pull/20834)
 - **[istio]** Added CRDs for Istio v1.27. [#20046](https://github.com/deckhouse/deckhouse/pull/20046)
 - **[istio]** Added ClusterRoles (RBAC v1) over Istio module CustomResources. [#19587](https://github.com/deckhouse/deckhouse/pull/19587)
 - **[istio]** Added HTTPRoute for multiclusters. [#19603](https://github.com/deckhouse/deckhouse/pull/19603)
    low
 - **[istio]** Added Istio images for version 1.27.9. [#19810](https://github.com/deckhouse/deckhouse/pull/19810)
 - **[istio]** Added a logout button to the Kiali console. [#20922](https://github.com/deckhouse/deckhouse/pull/20922)
 - **[istio]** Added custom templates for the non-operator Istio mode. [#20284](https://github.com/deckhouse/deckhouse/pull/20284)
 - **[istio]** Added the supportsOperator flag in istio.internal.versionMap. [#19996](https://github.com/deckhouse/deckhouse/pull/19996)
 - **[istio]** Alliance-healthcheck now auto-restarts when globalVersion has been changed [#21783](https://github.com/deckhouse/deckhouse/pull/21783)
 - **[istio]** Built Clang binaries using a prepared LLVM cache. [#20816](https://github.com/deckhouse/deckhouse/pull/20816)
 - **[istio]** Changed UID and GID across all pods in the Istio module. [#18851](https://github.com/deckhouse/deckhouse/pull/18851)
    operator will be restarted
 - **[istio]** Fixed CVE-2026-56864 and CVE-2026-56865 in waypoint-controller↓ [#22285](https://github.com/deckhouse/deckhouse/pull/22285)
 - **[istio]** Fixed DMT lint errors in the istio module. [#21574](https://github.com/deckhouse/deckhouse/pull/21574)
 - **[istio]** Fixed Kiali image builds for CSE. [#21047](https://github.com/deckhouse/deckhouse/pull/21047)
 - **[istio]** Fixed Prometheus CVEs in Istio v1.27. [#20807](https://github.com/deckhouse/deckhouse/pull/20807)
 - **[istio]** Fixed a CVE in Istio images by bumping cel-go and cleaning up image configuration. [#21586](https://github.com/deckhouse/deckhouse/pull/21586)
 - **[istio]** Fixed prometheus, oras-go and go CVEs. [#21893](https://github.com/deckhouse/deckhouse/pull/21893)
 - **[istio]** Justified CVE-2026-42151 and CVE-2026-42154 with VEX in pilot and operator images. [#19949](https://github.com/deckhouse/deckhouse/pull/19949)
 - **[istio]** Justified CVE-2026-44903 with VEX and fixed CVE-2026-46680 in operator 1.25. [#20212](https://github.com/deckhouse/deckhouse/pull/20212)
 - **[istio]** Refactored Istio hooks to prepare for v1.27. [#20258](https://github.com/deckhouse/deckhouse/pull/20258)
 - **[istio]** Removed the d8-istio namespace from the exclude_namespaces list in cni-config. [#20630](https://github.com/deckhouse/deckhouse/pull/20630)
 - **[istio]** Set readOnlyRootFilesystem to true in the istio-init container. [#21096](https://github.com/deckhouse/deckhouse/pull/21096)
 - **[istio]** Skipped operator/IOP/Sail install paths when supportsOperator is false. [#20117](https://github.com/deckhouse/deckhouse/pull/20117)
 - **[istio]** changed vex CVE justifications in pilots images [#19572](https://github.com/deckhouse/deckhouse/pull/19572)
 - **[kube-dns]** Fixed securityContext and added a SecurityPolicyException. [#21501](https://github.com/deckhouse/deckhouse/pull/21501)
 - **[kube-proxy]** Fixed securityContext and added SecurityPolicyException [#21759](https://github.com/deckhouse/deckhouse/pull/21759)
 - **[metallb]** Fixed securityContext and added a SecurityPolicyException. [#21520](https://github.com/deckhouse/deckhouse/pull/21520)
 - **[network-gateway]** Fixed securityContext and added SecurityPolicyException [#21760](https://github.com/deckhouse/deckhouse/pull/21760)
 - **[network-policy-engine]** Fixed securityContext and added SecurityPolicyException [#21758](https://github.com/deckhouse/deckhouse/pull/21758)
 - **[node-local-dns]** Fixed securityContext and added a SecurityPolicyException. [#21501](https://github.com/deckhouse/deckhouse/pull/21501)
 - **[node-manager]** Containerd v1 is removed from the CSE edition [#22197](https://github.com/deckhouse/deckhouse/pull/22197)
 - **[node-manager]** Migrated node and NodeGroup reconciliation hooks to node-controller. [#18481](https://github.com/deckhouse/deckhouse/pull/18481)
 - **[node-manager]** Refactored the CAPS provider. [#18746](https://github.com/deckhouse/deckhouse/pull/18746)
 - **[node-manager]** Update cluster-autoscaler to gardener v1.34.4 and v1.35.2.
 - **[node-manager]** Updated Cluster API from v1.11.3 to v1.12.9. [#21112](https://github.com/deckhouse/deckhouse/pull/21112)
 - **[openvpn]** Fixed securityContext and added a SecurityPolicyException. [#21538](https://github.com/deckhouse/deckhouse/pull/21538)
 - **[registry-packages-proxy]** Add VEX statements for x/crypto/ssh findings.
 - **[registrypackages]** Added containerd, kubelet, and kubernetes-cni sysext packages to registrypackages. [#20765](https://github.com/deckhouse/deckhouse/pull/20765)
 - **[registrypackages]** Update delivery-kit-sdk to v1.4.2 and remove C build dependencies from d8-bcheck.
 - **[registrypackages]** Updated containerd to 1.7.34 and 2.2.6, runc to 1.3.6, and related containerd and crictl dependencies. [#21347](https://github.com/deckhouse/deckhouse/pull/21347)
 - **[terraform-manager]** Add VEX statements for the opentofu binary in base-opentofu.
 - **[terraform-manager]** Upgraded OpenTofu to 1.12.0. [#20001](https://github.com/deckhouse/deckhouse/pull/20001)
 - **[user-authn]** Adapt e2e tests to release-1.77.
 - **[user-authz]** Adapt e2e tests to release-1.77.
 - **[user-authz]** Documented migration from the deprecated RBACv2 role names (d8:manage:*, d8:use:role:*) and old custom-role scheme to the new one (d8:system:*, d8:subsystem:*, d8:namespace:*, d8:custom:*). [#21290](https://github.com/deckhouse/deckhouse/pull/21290)
 - **[vertical-pod-autoscaler]** Added a cluster alert and Grafana dashboard that detect VerticalPodAutoscalers using the deprecated Auto update mode. [#20532](https://github.com/deckhouse/deckhouse/pull/20532)
 - **[vertical-pod-autoscaler]** Update VPA to upstream 1.7.3.
