## Version 1.77

### Important

- Support for Kubernetes 1.36 has been added, while support for Kubernetes 1.31 has been discontinued.
  The default Kubernetes version (used when the [`kubernetesVersion`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.77/reference/api/cr.html#clusterconfiguration-kubernetesversion) parameter is set to `Automatic`) has been changed to 1.34.

- Control plane components will be restarted during the update.

- All Ingress NGINX Controller pods will be restarted.

- If the [`enableMultiTenancy`](https://deckhouse.io/modules/user-authz/v1.77/configuration.html#parameters-enablemultitenancy) setting of the `user-authz` module is enabled,
  existing RoleBinding and ClusterRoleBinding objects that were previously ignored
  because of ClusterAuthorizationRule limitations become effective after the update.
  Before updating, review the RoleBinding and ClusterRoleBinding objects assigned to users,
  and modify or remove those that should not grant access.

- If the DP cluster uses custom roles based on the legacy RBACv2 scheme,
  the [`D8UserAuthzLegacyRBACv2CustomRoleFound`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.77/reference/alerts.html#user-authz-d8userauthzlegacyrbacv2customrolefound) alert will fire after the update.
  Such roles must be migrated to the new scheme before updating to DP 1.78, otherwise the update will be blocked.
  The migration procedure is described in the [`user-authz` module FAQ](https://deckhouse.io/modules/user-authz/v1.77/faq.html#how-do-i-migrate-custom-roles-to-the-new-scheme-in-dp-178).

- If the [`metallb`](https://deckhouse.io/modules/metallb/v1.77/) module configuration is managed through GitOps,
  temporarily disable synchronization from your repository before the update.
  After the update, replace the BGP configuration in your repository from ModuleConfig
  with the [MetalLoadBalancerConfiguration](https://deckhouse.io/modules/metallb/v1.77/cr.html#metalloadbalancerconfiguration), [MetalLoadBalancerBGPPeer](https://deckhouse.io/modules/metallb/v1.77/cr.html#metalloadbalancerbgppeer), and [MetalLoadBalancerPool](https://deckhouse.io/modules/metallb/v1.77/cr.html#metalloadbalancerpool) custom resources,
  and then re-enable synchronization.

- If the cluster uses NetworkPolicy objects with the `ipBlock: 0.0.0.0/0` rule,
  after the update they will also apply to intra-cluster traffic.
  It is recommended that you review such policies before the update and adjust them if necessary.

- In the AWS, Azure, and GCP providers, the default CNI has been changed to Cilium.
  Before creating or updating a cluster, make sure that the Linux kernel version is 5.8 or later
  and that network policies and firewalls do not block the UDP ports required for Cilium to operate in VXLAN mode.
  Failure to meet these requirements may result in cluster creation or update failures,
  or in loss of network connectivity between nodes.
  For detailed requirements, refer to ["Network interaction"](https://deckhouse.io/products/kubernetes-platform/documentation/v1.77/reference/network_interaction.html).

- The vSphere, Huawei Cloud, OpenStack, and VCD providers have been migrated from Terraform to OpenTofu.
  The migration is performed automatically and requires no manual actions.

- The Yandex Cloud and OpenStack providers have been migrated from Machine Controller Manager (MCM) to Cluster API (CAPI).
  The management engine is chosen per CloudEphemeral node group. Groups that already exist keep running on MCM,
  and new groups are created on CAPI by default, so a single cluster can contain groups of both kinds.
  To move an existing group, refer to ["How to migrate node groups to Cluster API (CAPI)"](https://deckhouse.io/products/kubernetes-platform/documentation/v1.77/faq.html#how-to-migrate-node-groups-to-cluster-api-capi).

- The following modules are now loaded from external sources
  and are developed on an independent release cycle (no manual migration actions are required):

  - Monitoring modules:

    - `extended-monitoring`
    - `log-shipper`
    - `loki`
    - `monitoring-custom`
    - `monitoring-deckhouse`
    - `monitoring-kubernetes`
    - `monitoring-ping`
    - `okmeter`
    - `operator-prometheus`
    - `prometheus`
    - `prometheus-metrics-adapter`
    - `prometheus-pushgateway`
    - `upmeter`
  
  - The `ingress-nginx` module.

- The `monitoring-kubernetes-control-plane` module has been merged into the `control-plane-manager` module.
  Monitoring of control plane components is now performed by the `control-plane-manager` module.

- The information on the ["Network interaction of the platform components"](https://deckhouse.io/products/kubernetes-platform/documentation/v1.77/reference/network_interaction.html) page has been updated.
  The changes are listed in ["Network subsystem"](#network-subsystem).

### Deckhouse subsystem

- A policy has been added to the [`deckhouse`](https://deckhouse.io/modules/deckhouse/v1.77/) module that prevents non-system users from setting or modifying the `heritage` label.
  This prevents accidental creation of resources that DP may recognize as its own.

- The reliability of updating clusters that use external modules (ModuleSource) has been improved.
  The update starts only after the modules have been preloaded, preventing their temporary unavailability during the update.

- Support has been added to the `registry` module for installing a cluster with the container registry operating in [`Local`](https://deckhouse.io/modules/deckhouse/v1.77/configuration.html#parameters-registry-mode) mode.
  This makes it possible to deploy static clusters without access to an external registry, including in air-gapped environments.

### Kubernetes & Scheduling subsystem

- Changes in the [`descheduler`](https://deckhouse.io/modules/descheduler/v1.77/) module:

  - Added the `descheduler_pod_evictions_total` metric with information about the workload to which the evicted pod belongs.

  - Added the "Workload Happiness" Grafana dashboard, which displays the workload happiness score,
    workload distribution across nodes, and the module activity history (evictions, strategy execution, and timeline).

- Changes in the [`vertical-pod-autoscaler`](https://deckhouse.io/modules/vertical-pod-autoscaler/v1.77/) module:

  - Added the [`VerticalPodAutoscalerDeprecatedUpdateModeAuto`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.77/reference/alerts.html#vertical-pod-autoscaler-verticalpodautoscalerdeprecatedupdatemodeauto) alert and the "VPA Deprecated Update Mode" Grafana dashboard
    to detect VerticalPodAutoscaler objects that use the deprecated `updateMode: Auto mode`.

  - Improved the reliability of the `vertical-pod-autoscaler` webhook deployment.
    Fixed a component startup ordering issue that could cause errors during updates.

- Changes in the [`control-plane-manager`](https://deckhouse.io/modules/control-plane-manager/v1.77/) module:

  - The module has been migrated to a new internal implementation for managing control plane components.
    Added the new [ControlPlaneNode](https://deckhouse.io/modules/control-plane-manager/v1.77/cr.html#controlplanenode) and [ControlPlaneOperation](https://deckhouse.io/modules/control-plane-manager/v1.77/cr.html#controlplaneoperation) custom resources
    to track node state and control plane component update operations.

  - Added automatic etcd defragmentation,
    which is enabled by default for multi-master clusters and runs when fragmentation exceeds 40%.
    A defragmentation schedule can be configured in the [module settings](https://deckhouse.io/modules/control-plane-manager/v1.77/configuration.html#parameters-etcd-defrag).

  - Several settings have been moved to the module ModuleConfig.
    Automatic migration and alerts notifying about the need to update the configuration have also been added:

    - Kubernetes API publishing settings ([`publishAPI`](https://deckhouse.io/modules/control-plane-manager/v1.77/configuration.html#parameters-apiserver-publishapi)) from the `user-authn` module.

    - The [`encryptionAlgorithm`](https://deckhouse.io/modules/control-plane-manager/v1.77/configuration.html#parameters-encryptionalgorithm) parameter from ClusterConfiguration.

    - The [`resourcesRequests`](https://deckhouse.io/modules/control-plane-manager/v1.77/configuration.html#parameters-resourcesrequests) parameter for control plane components from the `global` ModuleConfig.

- Added a patch to `kube-scheduler` that prevents scheduling new pods onto nodes that are undergoing graceful shutdown.

- Accelerated etcd updates in single-master clusters. Eliminated control plane component downtime that occurred during updates.

- Reduced the risk of `kube-controller-manager` throttling under high controller load.

- Accelerated pod startup by enabling parallel pulling of multiple container images.

- Enabled the `KubeletEnsureSecretPulledImages` feature gate by default in the kubelet configuration
  to comply with CIS Benchmark requirements.

### IAM subsystem

- Changes in the [`user-authn`](https://deckhouse.io/modules/user-authn/v1.77/) module:

  - Authentication protection in Dex has been strengthened: [rate limiting](https://deckhouse.io/modules/user-authn/v1.77/configuration.html#parameters-ratelimit) has been added for authentication endpoints,
    LDAP/Crowd accounts are now [automatically blocked](https://deckhouse.io/modules/user-authn/v1.77/configuration.html#parameters-passwordpolicy-lockout) after a series of failed sign-in attempts,
    and external accounts can now be [blocked and unblocked manually](https://deckhouse.io/modules/user-authn/v1.77/cr.html#useroperation-v1-spec-target).

  - The UserOperation resource now supports permanent user locking ([`spec.lock.for: permanent`](https://deckhouse.io/modules/user-authn/v1.77/cr.html#useroperation-v1-spec-lock-for)).
    Audit logs for account operations have also been extended: they now include information about the operation initiator,
    operation type, and target user.

  - Added the [DexProviderCheck](https://deckhouse.io/modules/user-authn/v1.77/cr.html#dexprovidercheck) resource for verifying authentication providers (LDAP, OIDC, and others).
    It allows connection and credential issues to be diagnosed before they affect user sign-in.

  - Added the [`Custom`](https://deckhouse.io/modules/user-authn/v1.77/configuration.html#parameters-passwordpolicy-custom) complexity level to the password policy settings,
    allowing password requirements to be configured flexibly according to corporate standards.

  - Added support for specifying custom labels and annotations in the new [`spec.podMetadata`](https://deckhouse.io/modules/user-authn/v1.77/cr.html#dexauthenticator-v1-spec-podmetadata) field
    of the DexAuthenticator custom resource, for example, annotations for managing the Istio sidecar container.

  - DexAuthenticator now works correctly in namespaces with ResourceQuota
    and policies that require resource limits for all containers.
    Fixed an issue that could prevent the authenticator pod from starting.

- Changes in the [`user-authz`](https://deckhouse.io/modules/user-authz/v1.77/) module:

  - The RBACv2 role model aggregation label scheme changes in DP 1.78.
    Added the [`D8UserAuthzLegacyRBACv2CustomRoleFound`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.77/reference/alerts.html#user-authz-d8userauthzlegacyrbacv2customrolefound) alert, which detects custom roles based on the legacy scheme.
    Such roles must be migrated to the new scheme before updating to DP 1.78;
    otherwise, they will stop working and the update will be blocked.
    The migration procedure is described in the [module FAQ](https://deckhouse.io/modules/user-authz/v1.77/faq.html#how-do-i-migrate-custom-roles-to-the-new-scheme-in-dp-178).

  - If the [`enableMultiTenancy`](https://deckhouse.io/modules/user-authz/v1.77/configuration.html#parameters-enablemultitenancy) setting is enabled, user permissions are now determined
    by the combination of ClusterAuthorizationRule, AuthorizationRule, and standard RBAC rules (RoleBinding/ClusterRoleBinding).
    After the update, existing RBAC bindings that were previously ignored
    because of ClusterAuthorizationRule limitations may become effective.
    It is recommended to review such bindings before the update.
    For details, refer to ["Using ClusterAuthorizationRule and AuthorizationRule together with RBAC"](https://deckhouse.io/modules/user-authz/v1.77/#using-clusterauthorizationrule-and-authorizationrule-together-with-rbac).

  - Added the [`D8UserAuthzPermissionBrowserUnavailable`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.77/reference/alerts.html#user-authz-d8userauthzpermissionbrowserunavailable) alert,
    which notifies about the unavailability of the user permissions browsing service (`permission-browser-apiserver`).

### Security subsystem

- Changes in the [`admission-policy-engine`](https://deckhouse.io/modules/admission-policy-engine/v1.77/) module:

  - SecurityPolicy exceptions (SecurityPolicyException) can now be configured at the individual container level
    instead of only for the entire pod.
    This allows security requirements to be relaxed for a specific sidecar or init container
    without removing restrictions from the entire pod.
    For details, see the [module documentation](https://deckhouse.io/modules/admission-policy-engine/v1.77/#security-policy-exceptions).

  - Added the built-in ValidatingAdmissionPolicy [`deny-deckhouse-finalizers.deckhouse.io`](https://deckhouse.io/modules/admission-policy-engine/v1.77/faq.html#built-in-policy-for-finalizers),
    which prevents manual removal of `deckhouse.io` finalizers from resources.
    This prevents incorrect object deletion and the creation of orphan resources.

- Added a mechanism to the `multitenancy-manager` module for [granting cluster-wide resources to projects](https://deckhouse.io/modules/multitenancy-manager/v1.77/usage.html#granting-cluster-scoped-resources-to-projects).
  DP administrators can now define which cluster resources are available to each project and specify default values for them.
  The mechanism can be used by any DP module to publish its own cluster resources.

- Added the ability to list resources across all accessible namespaces without cluster-wide permissions.
  The `d8 k get <resource> -A --scope=<accessible|projects|system|project:NAME>` command returns only the objects
  the user has access to instead of returning a `403 Forbidden` error.
  For details, see ["Resource listing with access-based filtering"](https://deckhouse.io/products/kubernetes-platform/documentation/v1.77/admin/configuration/access/authorization/filtered-listing.html).

- ACL filtering of the namespace list now supports `watch` requests.
  The `d8 k get ns -w` command displays changes in real time without requiring the command to be re-run.

- The cainjector component of the `cert-manager` module is now [enabled automatically](https://deckhouse.io/modules/cert-manager/v1.77/configuration.html#parameters-enablecainjector)
  when resources using `cert-manager` CA injection are detected.
  It no longer needs to be enabled manually or kept running at all times.

### Cluster & Infrastructure subsystem

- Changes in `dhctl` (CLI installer):

  - Added a preflight check for disk name length in cloud providers.
    If the name exceeds the allowed limit, the installation is aborted before infrastructure provisioning begins.

  - Improved the interactive mode of `dhctl`: added a dedicated area for logs of current operations,
    and made the output more compact by displaying progress instead of a stream of service messages.
    Full logs are still available in debug mode and during non-interactive execution.

  - Improved the preflight check for the `deckhouse` user.
    Repeated bootstrap now correctly handles an existing user, and additional checks help prevent permission-related issues.

  - Fixed issues with cleaning up temporary processes and SSH connections after running the `converge` and `destroy` commands.

  - Fixed the `dhctl lock release` command in interactive mode.

  - Fixed issues in the `dhctl converge-migration` command that could cause migration failures in certain scenarios.

  - Improved the reliability of control plane `converge` operations.
    Checks are now performed in a more appropriate order, and etcd status messages have become more informative.

- Changes in the [`node-manager`](https://deckhouse.io/modules/node-manager/v1.77/) module:

  - Added [Instance API v1alpha2](https://deckhouse.io/modules/node-manager/v1.77/cr.html#instance).
    Instance status and error information is now consolidated into a single resource, simplifying diagnostics.

  - Reduced the wait time for MachineDeployment creation for AWS Spot instances.
    If AWS cannot allocate Spot instances because of insufficient capacity, retries begin sooner.

  - Added the [`spec.kubelet.seccompDefault`](https://deckhouse.io/modules/node-manager/v1.77/cr.html#nodegroup-v1-spec-kubelet-seccompdefault) parameter to the NodeGroup resource,
    allowing the RuntimeDefault seccomp profile to be enabled by default for all workloads without explicit seccomp settings.

- Reduced the probability of false restarts of the CSI Controller in all cloud provider modules
  during short delays by increasing the liveness probe timeout.

- Changes in the [`cloud-provider-dvp`](https://deckhouse.io/modules/cloud-provider-dvp/v1.77/) module:

  - Added support for live disk migration between StorageClass objects without stopping the virtual machine.
    Migration is performed automatically when the StorageClass changes.

  - The module configuration has been migrated to the unified ModuleConfig contract.
    Permanent and Ephemeral nodes are now configured in the same way through InstanceClass and NodeGroup,
    without a separate ProviderClusterConfiguration.
    This simplifies cluster configuration, enables schema versioning and conversion without breaking compatibility,
    and prepares cloud providers for an independent release cycle outside the DP core.
    For details, refer to ["Cluster and Infrastructure"](https://deckhouse.io/products/kubernetes-platform/documentation/v1.77/faq.html#subsystem-cluster-infrastructure) in the DP FAQ.

  - Fixed an issue that could leave LoadBalancer Services in the `Pending` state without creating the parent load balancer.
    Improved conflict handling during ServiceWithHealthchecks updates and load balancer status synchronization.

  - StorageClass objects created through Cluster API clusters now always use the `WaitForFirstConsumer` mode
    regardless of the parent cluster configuration.
    During updates, managed StorageClass objects with an incompatible `volumeBindingMode` are also recreated automatically.
    This eliminates an issue that could block cluster updates and synchronization because of the immutable `volumeBindingMode` field.

- The `cloud-provider-openstack`, `cloud-provider-huaweicloud`, `cloud-provider-vsphere`, and `cloud-provider-vcd` modules now
  use OpenTofu instead of Terraform.
  This makes it possible to use an open infrastructure platform compatible with Terraform,
  reduces dependency on Terraform licensing changes, and aligns these providers
  with other cloud provider modules that already use OpenTofu.

- The OpenStack and Yandex Cloud providers now use Cluster API,
  the industry-standard framework for machine management in Kubernetes.
  To ensure a smooth transition, the legacy mode based on Machine Controller Manager (MCM) remains supported.
  Existing node groups keep running on MCM, while new ones are created on Cluster API.

- Improved virtual machine deletion handling in the [`cloud-provider-huaweicloud`](https://deckhouse.io/modules/cloud-provider-huaweicloud/v1.77/) module,
  increasing resource cleanup reliability and preventing false deletion errors.
  Virtual machines that remain in the deleting state for more than 24 hours
  are now marked with the corresponding status, simplifying diagnostics.

- Updated the CSI plugin and CSI Syncer versions in the [`cloud-provider-vsphere`](https://deckhouse.io/modules/cloud-provider-vsphere/v1.77/) module,
  and fixed known vulnerabilities in Cloud Controller Manager, the CSI plugin, and Terraform Manager.
  This improves integration security and ensures the use of up-to-date component versions.

- Added support for the `vcd.cpi.flant.com/load-balancer-ip` annotation for LoadBalancer Services in the [`cloud-provider-vcd`](https://deckhouse.io/modules/cloud-provider-vcd/v1.77/) module.
  It allows assigning a predefined external IP address to the load balancer.
  If both the annotation and the `spec.loadBalancerIP` field are specified, the annotation takes precedence.

### Network subsystem

- Updated the list of [network ports used by the platform](https://deckhouse.io/products/kubernetes-platform/documentation/v1.77/reference/network_interaction.html).

  - Added entries:

    - `4217/TCP`: Metrics of the `storage-status` module agent.
    - `4264/TCP`: Health check of the `safe-updater` component of the `node-local-dns` module.
    - `4265/TCP`: Profiling of the `safe-updater` component of the `node-local-dns` module using pprof.
    - `4266/TCP`: Metrics of the CSI controller of the `csi-scsi-generic` module.
    - `4267/TCP`: Metrics of the CSI node agents of the `csi-scsi-generic` module.
    - `4268/TCP`: Metrics of the CSI node agents of the `sds-replicated-volume` module.
    - `4273/TCP`: DRBD metrics of the `sds-replicated-volume` module agent.
    - `4274/TCP`: DRBD metrics of the `sds-replicated-volume` module agent (the port to which the proxy forwards requests).
    - `4275/TCP`: Health check of the `agent` component of the `sdn` module.
    - `4276/TCP`: Metrics of the Permission Browser API server of the `user-authz` module.
    - `4277/TCP`: Port of the node agent for automatic alert diagnostics in the `observability` module (`alert-diagnostics-node-agent`), used for requests from the diagnostics controller and connectivity checks between node agents.
      The agent also serves health probes and metrics on this port on `127.0.0.1`.
    - `4278/TCP`: Health checks of the CSI node agents of the `csi-mind-ustor` module.
    - `4279/TCP`: Health check of the CSI controller of the `csi-hitachi` module.
    - `4282/TCP`: Downloading the `rpp-get` utility from `registry-packages-proxy`.
    - `4284/TCP`: Metrics of the `registry` module storage (a local port on `127.0.0.1` accessed by `kube-rbac-proxy`).
      The port is occupied on every master node, but carries no traffic between nodes and requires no firewall rule.
    - `4285/TCP`: Metrics of the `registry` module storage.
    - `4290/TCP`: Webhook handler of the `node-controller` component of the `node-manager` module.
    - `4291/TCP`: Metrics of the `node-controller` component of the `node-manager` module.
    - `4292/TCP`: Health check of the `node-controller` component of the `node-manager` module.
    - `4296/TCP`: Metrics of the `control-plane-manager` component.

  - Removed entries:

    - `4250/TCP`: Health check of the CSI controller of the `sds-local-volume` module.
    - `4271/TCP`: Health check of the CSI controller of the `sds-replicated-volume` module.
    - `4272/TCP`: Metrics of the CSI controller of the `sds-replicated-volume` module.
    - `4294/TCP`: Metrics of `ipv4-options-guard` in the agents of the `cni-flannel` and `cni-simple-bridge` modules.

- Changes in the [`istio`](https://deckhouse.io/modules/istio/v1.77/) module:

  - Added support for Istio 1.27.
    Users now have access to the new features of the latest Istio release using an operatorless mode.

  - Expanded ambient mesh support.
    [New settings](https://deckhouse.io/modules/istio/v1.77/configuration.html#parameters-ambient) provide more explicit control over ambient mesh, allow using waypoint proxies for Layer 7 traffic processing,
    and enable the HBONE protocol for encrypting traffic between pods without requiring a sidecar container to run in every pod.

- Changes in the [`cni-cilium`](https://deckhouse.io/modules/cni-cilium/v1.77/) module:

  - Changed the behavior of NetworkPolicy objects with the `ipBlock: 0.0.0.0/0` rule in the new module version.
    The rule now also applies to intra-cluster traffic.

  - Reduced CPU consumption by Cilium agents. The freed resources become available to user workloads.

- Changes in the [`ingress-nginx`](https://deckhouse.io/modules/ingress-nginx/) module:

  - Added support for IngressNginxController v1.15.

  - Updated the load calculation formula for Ingress NGINX Controller pods used for horizontal scaling of LoadBalancer,
    LoadBalancerWithProxyProtocol, and LoadBalancerWithSSLPassthrough inlets.
    The controller now adds and removes replicas in a timely manner, resulting in more stable behavior under load.

  - Updated the IngressNginxController API to v2.
    The `spec.resourcesRequests` resource consumption settings have been replaced
    with the extended [`spec.resourcesManagement`](https://deckhouse.io/modules/ingress-nginx/cr.html#ingressnginxcontroller-v2-spec-resourcesmanagement) settings, including support for resource limits.
    Compatibility with the v1 API is preserved automatically.

  - Implemented isolated configuration validation, making it possible
    to restore full NGINX configuration validation without reducing the security level.

- Added authorization for the Hubble web interface in the [`cilium-hubble`](https://deckhouse.io/modules/cilium-hubble/v1.77/) module.
  Access to cluster network telemetry can now be restricted by user groups to improve security.

- In the [`metallb`](https://deckhouse.io/modules/metallb/v1.77/) module, BGP mode configuration has been moved from ModuleConfig
  to the dedicated [MetalLoadBalancerPool](https://deckhouse.io/modules/metallb/v1.77/cr.html#metalloadbalancerpool), [MetalLoadBalancerBGPPeer](https://deckhouse.io/modules/metallb/v1.77/cr.html#metalloadbalancerbgppeer), and [MetalLoadBalancerConfiguration](https://deckhouse.io/modules/metallb/v1.77/cr.html#metalloadbalancerconfiguration) custom resources.
  The existing configuration will be migrated automatically, so no manual changes in the cluster are required.
  All new BGP settings must be configured through these resources.

The complete list of changes, including the updated components,
is available in the [changelog](https://github.com/deckhouse/deckhouse/blob/main/CHANGELOG/CHANGELOG-v1.77.md) on GitHub.

## Version 1.76

### Important

- The [fencing-agent component](https://deckhouse.io/modules/node-manager/v1.76/cr.html#nodegroup-v1-spec-fencing-mode) of the `node-manager` module now uses a gossip-based protocol ([memberlist](https://github.com/hashicorp/memberlist) library)
  for distributed node health monitoring.
  This reduces the risk of false worker node reboots when the control plane is unavailable or the API server is under heavy load.

- Fixed an issue where `cluster-autoscaler` could get stuck after a failed machine creation in the cloud
  (for errors other than `ResourceExhausted`).
  The cluster now automatically recovers its ability to scale after temporary cloud provider failures.

### Deckhouse subsystem

- Added support for deploying a DP cluster using the [`Proxy`](https://deckhouse.io/modules/deckhouse/v1.76/configuration.html#parameters-registry-proxy) mode for accessing the container registry.

- `Kubectl` on cluster nodes has been replaced with the `d8 k` alias ([Deckhouse CLI utility](https://deckhouse.io/products/kubernetes-platform/documentation/v1.76/cli/d8/)).

- Changes in `dhctl` (CLI installer):

  - Added support for running `dhctl` as a standalone binary without downloading the full image with all dependencies.
    Required components are pulled from the registry during execution, reducing startup time.

  - Added validation of public SSH keys. Invalid keys are now detected earlier, before they can cause connection issues.

  - Improved handling of TLS certificates for registries. The system certificate pool is now used together with a custom CA.

  - Added validation of InstanceClass against the selected cloud provider before installation, allowing early detection and installation abort in case of misconfiguration.

  - Fixed namespace configuration during bootstrap. `Dhctl` now updates settings even if the namespace already exists.

- Improved multi-master resiliency.
  Kubernetes versions are now correctly detected even when some master nodes are unavailable.
  Kube-apiserver no longer routes requests to etcd nodes in the learner state.

### Kubernetes & Scheduling subsystem

- The [`d8-cluster-kubernetes`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.76/admin/configuration/platform-scaling/control-plane/updating-and-versioning.html#monitoring-kubernetes-update-progress) ConfigMap now includes supported Kubernetes versions (`supportedVersions`),
  versions available for upgrade and downgrade (`availableVersions`), the current automatic version (`automaticVersion`).

- Changes in the [`descheduler`](https://deckhouse.io/modules/descheduler/v1.76/) module:

  - Upgraded to version 0.35.1.
    Added namespace filtering via [label selectors](https://deckhouse.io/modules/descheduler/v1.76/cr.html#descheduler-v1alpha2-spec-namespacelabelselector) and other improvements (see the [module changelog](https://github.com/kubernetes-sigs/descheduler/releases/tag/v0.35.1) for details).

  - Added the [`deschedulingInterval`](https://deckhouse.io/modules/descheduler/v1.76/configuration.html#parameters-deschedulinginterval) parameter to control how often descheduling runs: `Frequent`, `Moderate`, or `Rare`.

  - Added the [`RemovePodsHavingTooManyRestarts`](https://deckhouse.io/modules/descheduler/v1.76/cr.html#descheduler-v1alpha2-spec-strategies-removepodshavingtoomanyrestarts) strategy, which evicts pods exceeding a restart threshold,
    freeing node resources from pods in `CrashLoopBackOff` state.

  - The module now [automatically uses the Kubernetes Metrics API](https://deckhouse.io/modules/descheduler/v1.76/#metrics-provider) when the `metrics.k8s.io` API group is available in the cluster.
    This provides real resource consumption data for strategies to use.

- The [`vertical-pod-autoscaler`](https://deckhouse.io/modules/vertical-pod-autoscaler/v1.76/) module updated to version 1.6.0. Key changes:

  - The [`InPlaceOrRecreate`](https://deckhouse.io/modules/vertical-pod-autoscaler/v1.76/cr.html#verticalpodautoscaler-v1-spec-updatepolicy-updatemode) mode is now used by default.
    In this mode, VPA attempts to adjust pod requests and limits without recreating pods (in-place updates).

  - Reduced likelihood of pod restarts when in-place updates are not possible (via the `--in-place-skip-disruption-budget` flag),
    also [`minReplicas`](https://deckhouse.io/modules/vertical-pod-autoscaler/v1.76/cr.html#verticalpodautoscaler-v1-spec-updatepolicy-minreplicas) value is no longer considered for in-place updates.

- VPA memory recommendations are now rounded to 64 MiB,
  improving readability and reducing unnecessary pod restarts caused by minor recommendation fluctuations.

- For Kubernetes 1.34 and later, the [`DRAExtendedResource`](https://kubernetes.io/docs/reference/command-line-tools-reference/feature-gates/#DRAExtendedResource) feature gate is enabled by default.

- Added the [`D8EtcdHighRequestsLatency`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.76/reference/alerts.html#control-plane-manager-d8etcdhighrequestslatency) alert to detect high etcd request latency, which can lead to API server timeouts.
  A corresponding metric has been added to the "Control Plane Status" dashboard.

### IAM subsystem

- Changes in the [`user-authn`](https://deckhouse.io/modules/user-authn/v1.76/) module:

  - Disabled the insecure [OAuth 2.0 Implicit Flow](https://datatracker.ietf.org/doc/html/draft-ietf-oauth-security-topics#name-implicit-grant).
    In that flow, access tokens are passed in URL fragments, posing leakage risks (for example, via the `Referer` header, browser history, or logs).
    Any integrations using the Authorization Code Flow are unaffected.

  - Added SAML 2.0 support via the [DexProvider](https://deckhouse.io/modules/user-authn/v1.76/cr.html#dexprovider-v1-spec-saml) resource.
    DP clusters can now be connected to such identity providers as AD FS, Okta, Keycloak, OneLogin, and Shibboleth.

  - Added refresh token support for SAML in Dex.
    This allows DexAuthenticator и kubeconfig-generator to refresh tokens without a manual user login.

  - Added Single Logout (SLO) support. The identity provider can end user sessions via `/saml/slo/{connector}`.

  - Fixed stale cache issue on the login page by adding a Dex build-based `cache` parameter to the CSS URL.

- In [multitenancy mode](https://deckhouse.io/modules/user-authz/v1.76/configuration.html#parameters-enablemultitenancy), users without permissions defined via ClusterAuthorizationRule
  no longer see all namespaces in the Deckhouse web UI.
  The default behavior is now deny-by-default: users get an empty namespace list unless access is explicitly granted.
  This does not affect privileged groups (`system:masters`, `kubeadm:cluster-admins`).
  Documentation of the `user-authz` module now includes an [example for granting access to all namespaces](https://deckhouse.io/modules/user-authz/v1.76/usage.html#example-of-granting-access-to-all-namespaces).

- Added support for the [`service-with-health-checks`](https://deckhouse.io/modules/service-with-healthchecks/v1.76/) module in isolated projects.
  A NetworkPolicy exception for the `d8-service-with-healthchecks` namespace has been added to the project template,
  which allows module agents to verify service availability and correctly operate under conditions of network isolation.

### Security subsystem

- Gatekeeper upgraded to 3.22.0 and Ratify to 1.4.0.
  Key changes include a unified CEL and Rego policy behavior, added namespace context support in policies,
  and a CLI tool for policy benchmarking.

- The [`denyVulnerableImages`](https://deckhouse.io/modules/operator-trivy/configuration.html#parameters-denyvulnerableimages) setting has been moved from `admission-policy-engine` to `operator-trivy`,
  making it the single owner of this logic.

- The `cert-manager` module upgraded to 1.20.0.
  Key changes include added support for Azure DNS Private Zones in the DNS01 challenge,
  added annotation `acme.cert-manager.io/http01-ingress-ingressclassname` for redefining IngressClasses in HTTP-01 solvers, and security fixes.

- Updated vulnerable Go dependencies in `multitenancy-manager` (`go-jose`, `golang.org/x/crypto`, `grpc`, etc.).

### Cluster & Infrastructure subsystem

- Changes in the [`node-manager`](https://deckhouse.io/modules/node-manager/v1.76/) module:

  - Improved draining hook event generation for better observability of the node eviction process.

  - Fixed StaticInstance issue causing infinite infrastructure deletion loops. That prevents infinite cleanup and queueing cycles.

  - Apiserver-proxy rewritten from NGINX to native Go implementation for better stability and reconnection speed.

- Changes in the [`cloud-provider-dvp`](https://deckhouse.io/modules/cloud-provider-dvp/v1.76/) module:

  - Added hybrid cluster support. Static master nodes and cloud worker nodes can now be used in a single cluster.

  - Improved converge reliability.
    Reworked the mechanism of resource readiness check and added the fail-fast behavior for possible errors
    when creating the infrastructure.

  - Added default StorageClass inheritance for Cluster API child clusters.

  - Improved VM lifecycle handling, reducing potential problems when deleting VMs and associated objects.

  - Added support for the [`masterNodeGroup.instanceClass.additionalDisks`](https://deckhouse.io/modules/cloud-provider-dvp/v1.76/cluster_configuration.html#dvpclusterconfiguration-masternodegroup-instanceclass-additionaldisks) parameter
    that lets you configure additional disks for master nodes.

- Changes in the [`cloud-provider-aws`](https://deckhouse.io/modules/cloud-provider-aws/v1.76/) module:

  - Spot node draining logic was moved into DP, making the spot node handling more unified.

  - Fixed handling of regions without `DescribeInstanceTopology`, reducing the number of false IAM errors.

- Changes in the [`cloud-provider-openstack`](https://deckhouse.io/modules/cloud-provider-openstack/v1.76/) module:

  - Added `ipMode: Proxy` support for LoadBalancer in Kubernetes 1.32 and later.

  - Added the [`csiDriver.fsGroupPolicy`](https://deckhouse.io/modules/cloud-provider-openstack/v1.76/configuration.html#parameters-csidriver-fsgrouppolicy) parameter for the CSI driver,
    which defines whether the volume supports changing owner and permissions before mounting.

- Changes in the [`cloud-provider-vsphere`](https://deckhouse.io/modules/cloud-provider-vsphere/v1.76/) module:

  - Enabled the CSI snapshotter, enabling volume snapshotting.

  - Fixed zone and datastore detection.
    Now the only considered zones are the ones specified in the provider configuration.

- In the [`cloud-provider-azure`](https://deckhouse.io/modules/cloud-provider-azure/v1.76/) module, added support for NVMe disks on Gen2 VMs.

- In the `cloud-provider-gcp` module, added [`enableNestedVirtualization`](https://deckhouse.io/modules/cloud-provider-gcp/v1.76/cr.html#gcpinstanceclass-v1-spec-enablenestedvirtualization) and [`additionalDisks`](https://deckhouse.io/modules/cloud-provider-gcp/v1.76/cr.html#gcpinstanceclass-v1-spec-additionaldisks) parameters to GCPInstanceClass,
  which let you configure nodes for workloads using virtualization and storage scenarios.

- In the [`cloud-provider-yandex`](https://deckhouse.io/modules/cloud-provider-yandex/v1.76/) module, fixed converge failure when removing externalIPAddresses.

- DVP, Huawei Cloud, and zVirt providers were migrated to Cluster API `v1beta2`.

- For Huawei Cloud and VCD providers, added SecurityPolicyException resources and enabled security policy validations.

### Network subsystem

- Added support for handling incoming traffic via Gateway API using the [`alb`](https://deckhouse.io/modules/alb/) module.

- Changes in the [`cni-cilium`](https://deckhouse.io/modules/cni-cilium/v1.76/) module:

  - Added conntrack table synchronization for live VM migration.

  - Added ICMP (ping) support via ExternalIP for LoadBalancer services with MetalLB.

- Added support for [switching between supported CNI plugins](guides/cni-migration.html) in DP clusters.

- In the `node-local-dns` module, added [`disableIPv6`](https://deckhouse.io/modules/node-local-dns/v1.76/configuration.html#parameters-disableipv6) parameter to disable IPv6 DNS resolution.

The complete list of changes, including the updated components,
is available in the [changelog](https://github.com/deckhouse/deckhouse/blob/main/CHANGELOG/CHANGELOG-v1.76.md) on GitHub.

## Version 1.75

### Important

- Support for Kubernetes 1.35 has been added, while support for Kubernetes 1.30 has been discontinued.
  In future DKP releases, support for Kubernetes 1.31 will be removed.
  The default Kubernetes version (used when the [`kubernetesVersion`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.75/reference/api/cr.html#clusterconfiguration-kubernetesversion) parameter is set to `Automatic`) has been changed to 1.33.

- Update to DKP 1.75 will be blocked if the cluster uses one of the following deprecated component versions (they are no longer supported):
  - IngressNginxController v1.9
  - Istio v1.19

- In DKP 1.75.0–1.75.3, the `PodSecurityStandardsViolation` alert may fire immediately after cluster installation.
  This happens when the `d8-system` namespace is missing the `heritage=deckhouse` label,
  causing Pod Security Standards policies to be mistakenly applied to DKP system pods.
  The issue is fixed in DKP 1.75.4.

  For clusters installed on DKP 1.75.0–1.75.3, add the required label manually using the following command:

  ```shell
  d8 k --as=system:sudouser label namespace d8-system heritage=deckhouse
  ```

- Istio version support changes:
  - Support for Istio 1.19 has been discontinued.
  - Istio 1.21 is now considered deprecated, and support for this version will be discontinued in the upcoming DKP releases.
    To update Istio, follow the [instruction](https://deckhouse.io/modules/istio/v1.75/examples.html#upgrading-istio).

- Starting with Kubernetes 1.35, cluster nodes must use cgroup v2.
  The previous version (cgroup v1) is [considered deprecated](https://github.com/kubernetes/kubernetes/blob/master/CHANGELOG/CHANGELOG-1.35.md#no-really-you-must-read-this-before-you-upgrade-1).
  If cgroup v2 is not supported on a node, the [D8NodeCgroupV2NotSupported](https://deckhouse.io/products/kubernetes-platform/documentation/v1.75/reference/alerts.html#node-manager-d8nodecgroupv2notsupported) alert will be triggered.
  See the [Kubernetes documentation](https://kubernetes.io/docs/concepts/architecture/cgroups/#migrating-cgroupv2) for cgroup v2 migration details.

- Starting with Kubernetes 1.36, cluster nodes must use containerd v2 as the container runtime.
  Support for containerd v1 [will be discontinued](https://kubernetes.io/blog/2025/08/27/kubernetes-v1-34-release/#kubernetes-to-end-containerd-1-x-support-in-v1-36).
  If containerd v2 is not supported on a node, the [D8NodeContainerdV2NotSupported](https://deckhouse.io/products/kubernetes-platform/documentation/v1.75/reference/alerts.html#node-manager-d8nodecontainerdv2notsupported) alert will be triggered.

- The `vertical-pod-autoscaler` module has been updated from version 1.4.1 to [1.5.1](https://github.com/kubernetes/autoscaler/releases/tag/vertical-pod-autoscaler-1.5.1).
  Starting from version 1.5.0, the `updateMode: Auto` mode is [considered deprecated](https://github.com/kubernetes/autoscaler/pull/8426).
  Users are advised to replace it with [`updateMode: InPlaceOrRecreate`](https://deckhouse.io/modules/vertical-pod-autoscaler/v1.75/cr.html#verticalpodautoscaler-v1-spec-updatepolicy-updatemode).
  See the [vertical scaling documentation](https://deckhouse.io/products/kubernetes-platform/documentation/v1.75/architecture/kubernetes-and-scheduling/vpa.html#vpa-operating-modes) for details.

- When issuing new certificates using the [`cert-manager`](https://deckhouse.io/modules/cert-manager/v1.75/) module, the certificate's private key is now re-generated as well.
  This change mitigates potential security risks.

- Pods handling HTTP-01 challenges via Issuer and ClusterIssuer resources now have default resource requests defined.
  As a result, these pods consume part of the cluster and project resource quotas upon creation.

- The [operator-trivy](https://deckhouse.io/modules/operator-trivy/) module is now delivered from an external source
  and follows an independent release cycle. No manual migration steps are required.

### Deckhouse subsystem

- The ModuleSource resource now includes the [`scanInterval`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.75/reference/api/cr.html#modulesource-v1alpha1-spec-scaninterval) parameter
  to control how frequently the container registry is checked for new modules and versions.

- A dedicated node mode with the `node.deckhouse.io/etcd-arbiter` label has been introduced.
  In this mode, only etcd runs on the node (no control plane components).
  This enables a highly available cluster with two master nodes plus a dedicated etcd node,
  reducing resource requirements compared to the traditional three full master nodes configuration.
  See the [High Availability documentation](https://deckhouse.io/products/kubernetes-platform/documentation/v1.75/admin/configuration/high-reliability-and-availability/enable.html#configuring-ha-mode-with-two-master-nodes-and-an-arbiter-node) for details.

- New [operating modes](https://deckhouse.io/modules/registry/v1.75/#description) have been introduced in the `registry` module: **Proxy** (with image caching) and **Local** (for isolated environments).
  These modes are currently supported only for already deployed static clusters and are not yet available during DKP cluster installation.

- Container registry access parameters can now be [configured](https://deckhouse.io/modules/deckhouse/v1.75/configuration.html#parameters-registry) via the deckhouse module during DKP cluster installation.
  Support for the DKP cluster deployment via [Direct](https://deckhouse.io/modules/deckhouse/v1.75/configuration.html#parameters-registry-direct) and [Unmanaged](https://deckhouse.io/modules/deckhouse/v1.75/configuration.html#parameters-registry-unmanaged) modes has been added.
  The Legacy Unmanaged mode (via [InitConfiguration](https://deckhouse.io/products/kubernetes-platform/documentation/v1.75/reference/api/cr.html#initconfiguration-deckhouse-imagesrepo)) is preserved for compatibility.
  If no explicit configuration is provided, the mode is selected automatically.

- Added user shell validation: if a shell other than bash is used, the `dhctl` utility now displays a clear error message.

- Added StaticInstance validation before DKP installation using the corresponding SSHCredentials,
  preventing `dhctl` from reporting readiness before the cluster deployment is actually complete.

- Extended preflight test coverage to improve cluster deployment predictability.

- Partially reduced usage of netcat in bashible, lowering the number of security system triggers.

- Fixed an issue where cluster installation could not be resumed after interruption.

- Fixed Node object deletion logic during `converge`.
  The node is now properly removed from the cluster after the corresponding VM is destroyed.

- Fixed the `--skip-resources` flag behavior in `dhctl destroy` command. Specified resources are now correctly skipped.

### Kubernetes & Scheduling subsystem

- A new `update-observer` component in the [`control-plane-manager`](https://deckhouse.io/modules/control-plane-manager/v1.75/) module enables real-time tracking of control plane component updates (kube-apiserver, kube-scheduler, kube-controller-manager) and kubelet on nodes. This helps detect discrepancies and eliminates "blind spots" during Kubernetes updates.

- For all VPA resources managed by DKP, `updateMode: Auto` has been automatically replaced with [`updateMode: InPlaceOrRecreate`](https://deckhouse.io/modules/vertical-pod-autoscaler/v1.75/cr.html#verticalpodautoscaler-v1-spec-updatepolicy-updatemode).
  For clusters running Kubernetes 1.32 or earlier, the `InPlacePodVerticalScaling` [feature gate](https://deckhouse.io/modules/control-plane-manager/v1.75/#feature-gates) is automatically enabled in control plane components (kube-apiserver, kube-scheduler, kube-controller-manager) and kubelet.
  This allows pod resource changes without recreation.

- The [descheduler](https://deckhouse.io/modules/descheduler/v1.75/) module has been updated to version 0.34. Key changes:
  - Priority-based pod eviction: pods with a higher restart count are evicted first, improving cluster stability during load redistribution.
  - DRA support: proper handling of resources managed via Dynamic Resource Allocation.
  - Default `cpu`, `memory`, and `pods` thresholds removed from [`lowNodeUtilization`](https://deckhouse.io/modules/descheduler/v1.75/cr.html#descheduler-v1alpha2-spec-strategies-lownodeutilization) and [`highNodeUtilization`](https://deckhouse.io/modules/descheduler/v1.75/cr.html#descheduler-v1alpha2-spec-strategies-highnodeutilization) strategies to align with upstream behavior.

### IAM subsystem

- Namespace listing behavior has been changed.
  When requesting all cluster namespaces, users now see only the namespaces they have access to, even without permission to list all namespaces.
  This improves working with multitenancy and UI.

- The ProjectTemplate resource in the `multitenancy-manager` module now supports the unmanaged and skip-heritage options (set via annotations),
  allowing administrators to adjust the DKP control degree over resources:
  - [`unmanaged`](https://deckhouse.io/modules/multitenancy-manager/v1.75/usage.html#excluding-resources-from-management-by-multitenancy-manager): The module does not manage the lifecycle of objects.
  - [`skip-heritage`](https://deckhouse.io/modules/multitenancy-manager/v1.75/usage.html#skipping-creation-of-the-heritage-multitenancy-manager-label): DKP retains management but allows modification by external controllers.

- Added support for authenticating to the Kubernetes API via LDAP using Basic authentication
  instead of OIDC tokens (via the [`ldap.enableBasicAuth`](https://deckhouse.io/modules/user-authn/v1.75/cr.html#dexprovider-v1-spec-ldap-enablebasicauth) parameter in the DexProvider resource).

- The authorization webhook in the [`user-authz`](https://deckhouse.io/modules/user-authz/v1.75/) module now operates in fail-closed mode: if it's unavailable, authorization is denied.
  For improved reliability, webhook communication with the apiserver is performed via the cluster node network.

- The `user-authn` module now supports a global user session lifetime limit (via [`refreshTokenAbsoluteLifetime`](https://deckhouse.io/modules/user-authn/v1.75/configuration.html#parameters-refreshtokenabsolutelifetime)).
  Re-authentication is required after expiration.

- The `user-authn` module now supports [Kerberos (SPNEGO) authentication](https://deckhouse.io/modules/user-authn/v1.75/cr.html#dexprovider-v1-spec-ldap-kerberos) in DKP.

- Updated kube-apiserver TLS cipher suites.
  Removed the following insecure ciphers from the `--tls-cipher-suites` flag: TLS_RSA_WITH_AES_256_GCM_SHA384 and TLS_RSA_WITH_AES_128_GCM_SHA256 (considered unsafe due to RSA key exchange).
  Added TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256 and TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256.

- The anonymous access restriction mechanism for the API server has been modified.
  Instead of using the `--anonymous-auth=false` flag and a sidecar proxy,
  the AuthenticationConfiguration resource is now used to allow anonymous access only to `/livez`, `/readyz`, and `/healthz`.
  This improves cluster resource efficiency. Anonymous probe access remains restricted when public API access is enabled via [`publishAPI.enabled`](https://deckhouse.io/modules/user-authn/v1.75/configuration.html#parameters-publishapi-enabled).

### Security subsystem

- Fixed serialization of empty arrays and objects in [SecurityPolicy](https://deckhouse.io/modules/admission-policy-engine/v1.75/cr.html#securitypolicy) and [OperationPolicy](https://deckhouse.io/modules/admission-policy-engine/v1.75/cr.html#operationpolicy) resources of the `admission-policy-engine` module.
  Previously, some settings could be applied incorrectly.

- Revised ModSecurity extension implementation.
  [OWASP Core Rule Set (CRS)](https://owasp.org/www-project-modsecurity-core-rule-set/) functionality is now available in all supported IngressNginxController versions.

### Cluster & Infrastructure subsystem

- [Lifecycle stages](https://deckhouse.io/products/kubernetes-platform/documentation/v1.75/architecture/module-development/versioning/#module-lifecycle) updated for cloud provider integration modules:
  - [`cloud-provider-dvp`](https://deckhouse.io/modules/cloud-provider-dvp/) (DVP), [`cloud-provider-vcd`](https://deckhouse.io/modules/cloud-provider-vcd/) (VMware Cloud Director), [`cloud-provider-huaweicloud`](https://deckhouse.io/modules/cloud-provider-huaweicloud/) (Huawei Cloud), and [`cloud-provider-zvirt`](https://deckhouse.io/modules/cloud-provider-zvirt/) (zVirt) modules are now General Availability (previously Experimental).

- Added support for swap memory usage by pods.
  Instead of immediate OOM-kill, a pod can temporarily use swap (if configured and available on the node) and continue running after peak usage.
  Requires cgroup v2 and sufficient node resources. For details, see the [`kubelet.memorySwap`](https://deckhouse.io/modules/node-manager/v1.75/cr.html#nodegroup-v1-spec-kubelet-memoryswap) parameter in the NodeGroup resource documentation.

- In the DVP cloud provider:
  - Added the [`networkPolicy`](https://deckhouse.io/modules/cloud-provider-dvp/v1.75/cluster_configuration.html#dvpclusterconfiguration-provider-networkpolicy) parameter to define network traffic rules for workloads within a Project resource.
  - Added `managed-by`, `cluster-uuid`, and `vm_name` labels to all infrastructure objects.
  - Improved CSI driver diagnostics. Diagnostic messages are now displayed directly in PersistentVolumeClaim status.
  - Implemented automatic cleanup of VMBDA objects when a VM is deleted.
  - Fixed an issue where DeckhouseMachine objects could remain in deleting state after VM removal.
  - Fixed an issue where Cloud Controller Manager (CCM) could recreate external load balancers after the associated Kubernetes Service was deleted.

- In Yandex Cloud, fixed a false NAT warning displayed during installation in configurations where NAT is not used.

- In the [`node-manager`](https://deckhouse.io/modules/node-manager/v1.75/) module:
  - Cluster API (CAPI) has been updated from 1.10.6 to 1.11.3, improving stability and provider compatibility.
  - Added a dedicated controller for NodeGroup hooks (extracted from DKP), reducing load on master nodes and improving responsiveness and UI feedback.
  - Added per-GPU MIG configuration support. You can now define a [distinct set of MIG partitions](https://deckhouse.io/modules/node-manager/v1.75/cr.html#nodegroup-v1-spec-gpu-mig-partedconfig) for each physical GPU on a node.
    Previously, MIG configuration was applied at the node level and identical across all GPUs.
    This enables more flexible workload resource allocation on a single node.

### Network subsystem

- In IngressNginxController, the `acceptClientIPHeadersFrom` parameter has been added for the following inlets: [HostPort](https://deckhouse.io/modules/ingress-nginx/v1.75/cr.html#ingressnginxcontroller-v1-spec-hostport-acceptclientipheadersfrom), [HostPortWithProxyProtocol](https://deckhouse.io/modules/ingress-nginx/v1.75/cr.html#ingressnginxcontroller-v1-spec-hostportwithproxyprotocol-acceptclientipheadersfrom), [LoadBalancer](https://deckhouse.io/modules/ingress-nginx/v1.75/cr.html#ingressnginxcontroller-v1-spec-loadbalancer-acceptclientipheadersfrom), and [LoadBalancerWithProxyProtocol](https://deckhouse.io/modules/ingress-nginx/v1.75/cr.html#ingressnginxcontroller-v1-spec-loadbalancerwithproxyprotocol-acceptclientipheadersfrom).
  The parameter defines trusted CIDR ranges for `X-Forwarded-*` headers that should not be overwritten during proxying.

- In the `cni-cilium` module, network observability capabilities have been extended:
  - Added extended metrics for monitoring interactions between specific objects (Pods, Services, Namespaces),
    configurable via the [`extendedMetrics`](https://deckhouse.io/modules/cni-cilium/v1.75/cr.html#hubblemonitoringconfig-v1alpha1-spec-extendedmetrics) parameter of the HubbleMonitoringConfig resource.
  - Implemented export of traffic flow logs for analyzing network interactions,
    configurable via the [`flowLogs`](https://deckhouse.io/modules/cni-cilium/v1.75/cr.html#hubblemonitoringconfig-v1alpha1-spec-flowlogs) parameter of the HubbleMonitoringConfig resource.

- Fixed an issue where, after VM migration in DVP, a LoadBalancer IP address could stop being announced when using MetalLB in BGP mode.

- [IngressNginxController](https://deckhouse.io/modules/ingress-nginx/v1.75/) version support changes:
  - Support for v1.9 has been discontinued.
  - Support for v1.14 has been added.

The complete list of changes, including the updated components,
is available in the [changelog](https://github.com/deckhouse/deckhouse/blob/main/CHANGELOG/CHANGELOG-v1.75.md) on GitHub.

## Version 1.74

### Important

- Support for Kubernetes 1.34 has been added, while support for Kubernetes 1.29 has been discontinued.
  In future DKP releases, support for Kubernetes 1.30 will be removed.
  The default Kubernetes version (used when the [`kubernetesVersion`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.74/reference/api/cr.html#clusterconfiguration-kubernetesversion) parameter is set to `Automatic`) has been changed to [1.32](https://deckhouse.io/products/kubernetes-platform/documentation/v1.74/reference/supported_versions.html#kubernetes).

### Major changes

- Added support for managing experimental and alpha Kubernetes features ([feature gates](https://kubernetes.io/docs/reference/command-line-tools-reference/feature-gates/))
  using the [`enabledFeatureGates`](https://deckhouse.io/modules/control-plane-manager/v1.74/configuration.html#parameters-enabledfeaturegates) parameter of the `control-plane-manager` module.
  For details on managing these features in DKP, refer to the [module documentation](https://deckhouse.io/modules/control-plane-manager/v1.74/#feature-gates).

- The `--terminated-pod-gc-threshold` parameter (the termination threshold for evicted pods)
  is now calculated automatically based on the number of nodes in the cluster.
  This provides a balance between cluster stability and the ability to perform diagnostics.
  Threshold values are available in the [`control-plane-manager` module documentation](https://deckhouse.io/modules/control-plane-manager/v1.74/#dynamic-terminated-pod-garbage-collection-threshold).

- The maximum number of pods ([`maxPods`](https://deckhouse.io/modules/node-manager/v1.74/cr.html#nodegroup-v1-spec-kubelet-maxpods))
  for a node group is now set automatically based on the [`podSubnetNodeCIDRPrefix`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.74/reference/api/cr.html#clusterconfiguration-podsubnetnodecidrprefix) parameter from ClusterConfiguration (unless explicitly specified).
  This ensures stable cluster operation.

- Added the [`vipAddress`](https://deckhouse.io/modules/cloud-provider-huaweicloud/v1.74/cr.html#huaweicloudinstanceclass-v1-spec-vipaddress) parameter
  to the HuaweiCloudInstanceClass resource of the Huawei Cloud provider,
  allowing you to specify a virtual IP address for all nodes in the instance class.

- The Huawei Cloud provider configuration now allows overriding the primary network for the main network interface ([`mainNetwork`](https://deckhouse.io/modules/cloud-provider-huaweicloud/v1.74/cluster_configuration.html#huaweicloudclusterconfiguration-nodegroups-instanceclass-mainnetwork)) and specifying subnets for additional network interfaces ([`additionalNetworks`](https://deckhouse.io/modules/cloud-provider-huaweicloud/v1.74/cluster_configuration.html#huaweicloudclusterconfiguration-nodegroups-instanceclass-additionalnetworks)) on both CloudPermanent and CloudEphemeral nodes.

  **Warning**. When upgrading to DKP 1.74 on Huawei Cloud, a bulk recreation of CloudEphemeral nodes may occur. Due to a temporary node shortage, some Pods may fail to start.

- The archive with debugging data is now collected using the [`d8`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.74/cli/d8/) tool.
  If you need to collect diagnostic data, follow the [instructions](https://deckhouse.io/modules/deckhouse/v1.74/faq.html#how-to-collect-debug-info).

- Now when hook execution fails, all metrics collected by that hook are preserved.
  This prevents loss of debugging information and simplifies the following root-cause analysis.

- Fixed a Deckhouse queue freeze in hybrid clusters that occurred when module configuration parameters were incomplete.

### Security

- Implemented module integrity control based on the EROFS filesystem to improve security and prevent unauthorized modifications.
  The new system requires kernel support for dm-verity and EROFS.

### Network

- Added support for the SCTP (Stream Control Transmission Protocol).
  Applications using this protocol can now run in a Deckhouse cluster.

- Added a `geoproxy` auxiliary microservice to the [`ingress-nginx`](https://deckhouse.io/modules/ingress-nginx/) module.
  This service is aimed at improving the stability of the Ingress NGINX Controller when working with GeoIP databases
  and provides the following features:
  - MaxMind license saving (databases are downloaded from a single point once a day).
  - Persistent data storage (if components are restarted, it doesn't require accessing the MaxMind servers).
  - Lets you specify a custom mirror for downloading databases.

- Added the Prometheus metric `bpf_progs_complexity_max_verified_insts` to assess the number of instructions in eBPF programs
  loaded into the kernel on cluster nodes.
  This metric helps evaluate the compatibility of the networking subsystem with the node kernels.
  The metric requires Linux kernel version 5.16 or newer.

- Added a new metric (`geoip_version`) and dashboards for monitoring GeoIP functionality in the cluster.

- Fixed issues with simultaneous updates of the [`node-local-dns`](https://deckhouse.io/modules/node-local-dns/) module
  and the networking subsystem.

The complete list of changes, including the updated components,
is available in the [changelog](https://github.com/deckhouse/deckhouse/blob/main/CHANGELOG/CHANGELOG-v1.74.md) on GitHub.

## Version 1.73

### Important

- This release includes several important security improvements. Multiple known vulnerabilities have been fixed, including one in the user-authn module (CVE-2025-22868) that could potentially allow bypassing authentication checks. It is recommended that you schedule this update. See the [Security](#security) section for details.

- The `dashboard` module will be removed in future DKP versions. Use the [Deckhouse web UI](https://deckhouse.io/products/kubernetes-platform/documentation/v1.73/user/web/ui.html) instead (requires the [`console`](https://deckhouse.io/modules/console/) module to be enabled).

- The `runtime-audit-engine` module is now loaded from an external source (the `deckhouse` ModuleSource).

- All DKP components will be restarted during the update.

### Major changes

- Added support for changing the registry settings (via the [`mode`](https://deckhouse.io/modules/deckhouse/v1.73/configuration.html#parameters-registry-mode) parameter) in `Unmanaged` mode, similar to `Direct` mode. A new parameter [`checkMode`](https://deckhouse.io/modules/deckhouse/v1.73/configuration.html#parameters-registry-direct-checkmode) has been added to control registry validation behavior:
  - `Default`: Verifies the availability of all system module images and the deckhouse-controller images.
  - `Relax`: Verifies only the deckhouse-controller images.

- Updated requirements for the `email` field of the [User](https://deckhouse.io/modules/user-authn/v1.73/cr.html#user) object: the email address must now be in lowercase. Existing users will not be affected.

- Dex updated to **v2.44.0**. It now allows authentication through available identity providers if one of them is down, and supports authentication via identity providers through a proxy.

- The [User](https://deckhouse.io/modules/user-authn/v1.73/cr.html#user) object status now displays the reason for user lockout (controlled by the [`lockout`](https://deckhouse.io/modules/user-authn/v1.73/configuration.html#parameters-passwordpolicy-lockout) parameter).

- Added the [`additionalDisks`](https://deckhouse.io/modules/cloud-provider-dvp/v1.73/cluster_configuration.html#dvpclusterconfiguration-masternodegroup-instanceclass-additionaldisks) parameter for the Deckhouse Virtualization Platform integration provider, allowing creation and attachment of additional disks to VMs in a NodeGroup (`size` and StorageClass must be specified). This simplifies data distribution across multiple disks.

- Added support for [`additionalMetadata`](https://deckhouse.io/modules/cloud-provider-vcd/v1.73/cr.html#vcdinstanceclass-v1-spec-additionalmetadata) in objects (networks, VMs, disks) for the VMware Cloud Director integration provider. Metadata is merged with existing data, with `additionalMetadata` values taking precedence. Changing `additionalMetadata` triggers recreation of CloudEphemeral node groups that use the affected VCDInstanceClass.

- For the VMware vSphere integration provider, you can now specify an SPBM storage policy ID (via the [`storagePolicyID`](https://deckhouse.io/modules/cloud-provider-vsphere/v1.73/cluster_configuration.html#vsphereclusterconfiguration-storagepolicyid) parameter) and configure automatic creation of a StorageClass for each available SPBM policy. You can now explicitly select a policy for master and worker nodes and use the corresponding storage classes.

- Added alerts to help plan module deprecation or migration:
  - [`ModuleIsDeprecated`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.73//reference/alerts.html#monitoring-deckhouse-moduleisdeprecated): Notifies when a module is deprecated and nearing end of support.
  - [`D8ModuleOutdatedByMajorVersion`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.73//reference/alerts.html#monitoring-deckhouse-d8moduleoutdatedbymajorversion): Notifies when a module is behind by one or more major versions.

- Added [`GeoIPDownloadErrorDetected`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.73/reference/alerts.html#ingress-nginx-geoipdownloaderrordetected) alert to notify about MaxMind GeoIP database download issues.

- The [update notification workflow](https://deckhouse.io/modules/deckhouse/v1.73/usage.html#deckhouse-update-notifications) has changed — a release is applied only after the notification is successfully delivered to the configured webhook. If delivery fails, the update is paused until the webhook is restored.

- Reorganized in-cluster documentation. All module documentation (including connected ones) is now located under the [Modules section](https://deckhouse.io/modules/). Search has been updated.

- For Ingress NGINX Controller v1.10, added the option to enable the profiler (via the [`nginxProfilingEnabled`](https://deckhouse.io/modules/ingress-nginx/v1.73/cr.html#ingressnginxcontroller-v1-spec-nginxprofilingenabled) parameter). Enabling the profiler increases resource consumption but may be useful for debugging controller issues.

- Added support for custom HTTP authentication headers (via the [`headers`](https://deckhouse.io/modules/upmeter/v1.73/cr.html#upmeterremotewrite-v1-spec-config-headers) parameter of UpmeterRemoteWrite) when sending SLA monitoring metrics via Prometheus Remote Write protocol.

- Optimized DKP core module loading, reducing startup time in clusters with many modules.

- Audit logs now show which OIDC provider issued the authentication token

- Deckhouse CLI (`d8`) updated to v0.23.0:
  - Added the [`d8 status`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.73/cli/d8/reference/#d8-status) command, which provides a quick cluster summary (nodes, releases, Deckhouse pods, alerts, registry, Deckhouse settings, CNI, queue state).
  - Added the [`d8 k debug`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.73/cli/d8/reference/#d8-k-debug) command, which runs the DKP built-in debug container (image can be overridden via `--image`). This simplifies interactive pod debugging.
  - Added the `--watch` flag to the [`d8 system queue list`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.73/cli/d8/reference/#d8-system-queue-list) command to track queue state changes.

### Security

- Improved baseline container security. Updated security profiles for the following modules to restrict privileges and access rights to the minimum required: `cni-cilium`, `cni-flannel`, `cni-simple-bridge`, `ingress-nginx`, `istio`, `keepalived`, `kube-dns`, `kube-proxy`, `node-local-dns`, `network-gateway`, `network-policy-engine`, `open-vpn`.

- Added the [`allowRbacWildcards`](https://deckhouse.io/modules/admission-policy-engine/v1.73/cr.html#securitypolicy-v1alpha1-spec-policies-allowrbacwildcards) flag to the SecurityPolicy, controlling whether wildcards are allowed in Role and RoleBinding definitions (set to `true` by default). Security policies can now also restrict interactive connections to pods (`CONNECT` for `pods/exec` and `pods/attach`) within namespaces.

- Added support for preventing creation of pods with specific tolerations from a list ([`policies.disallowedTolerations`](https://deckhouse.io/modules/admission-policy-engine/v1.73/cr.html#operationpolicy-v1alpha1-spec-policies-disallowedtolerations) parameter in the operational policy). This helps prevent user workloads from running on nodes reserved for special tasks.

- Enhanced security in Ingress NGINX Controller v1.12 (distroless image, vulnerability fixes, and other improvements).

- Fixed known vulnerabilities in the following modules: `operator-trivy`, `registry`, `user-authn`, `cloud-provider-dvp`, `multitenancy-manager`, `admission-policy-engine`, `ingress-nginx`, `alertmanager`, `metallb`, `istio`, `node-local-dns`, `kube-apiserver`.

### Network

- For the VMware Cloud Director integration provider, added support for [LoadBalancer](https://deckhouse.io/modules/cloud-provider-vcd/v1.73/environment.html#using-the-loadbalancer) backed by VMware NSX Advanced Load Balancer (ALB/Avi) when using `NSX-T`. Requires the Load Balancer feature to be enabled on the Edge Gateway. If LoadBalancer is enabled after cluster creation, DKP automatically detects and applies the change within an hour. For open ports, DKP creates corresponding `Pool + Virtual Service` pairs. If there is a firewall, add allow rules for the LoadBalancer’s external IP address and relevant ports.

The complete list of changes, including the updated components,
is available in the [changelog](https://github.com/deckhouse/deckhouse/blob/main/CHANGELOG/CHANGELOG-v1.73.md) on GitHub.

## Version 1.72

### Important

- All DKP components will be restarted during the update.
- To use [experimental modules](https://deckhouse.io/products/kubernetes-platform/documentation/v1.72/architecture/module-development/versioning/#module-lifecycle) in the cluster, you now need to explicitly enable the [allowExperimentalModules](https://deckhouse.io/modules/deckhouse/configuration.html#parameters-allowexperimentalmodules) parameter. By default, experimental modules are disabled. Modules that were enabled before the update will not be automatically disabled. However, if an experimental module enabled prior to the update is manually disabled during the update process, you will need to grant permission to use experimental modules again in order to re-enable it.
- If there are WireGuard interfaces on the cluster nodes, you must update the Linux kernel to version 6.8 or higher.

### Major changes

- Added a new [registry module](https://deckhouse.io/modules/registry/) and the ability to adjust container registry parameters without restarting all DKP components. [Two modes](https://deckhouse.io/modules/deckhouse/configuration.html#parameters-registry-mode) for working with the container registry are now available in DKP: `Unmanaged` (the approach used in previous versions) and `Direct` (a new mode). In `Direct` mode, DKP creates a virtual container registry address in the cluster that all DKP components use. Changing the container registry address (for example, switching to a different registry or changing the DKP edition in the cluster) in this mode does not trigger a forced restart of all DKP components.

- Added support for recursive DNS servers (configured via the [recursiveSettings](https://deckhouse.io/modules/cert-manager/configuration.html#parameters-recursivesettings) section of the `cert-manager` module). They are used to verify the existence of a DNS record before starting the ACME DNS-01 domain ownership validation process. This is useful if the same domain is used both publicly and within the cluster, or if the domain has dedicated authoritative DNS servers.

- Introduced separation of modules into critical and functional using the `critical` flag in `module.yaml`. Critical modules are started first. Functional modules are started after the bootstrap process is complete. Their tasks run in parallel and do not block the queue in case of failure. This speeds up cluster installation and improves fault tolerance when starting modules.

- You can now enable logging of all DNS queries (the [enableLogs](https://deckhouse.io/modules/node-local-dns/configuration.html#parameters-enablelogs) parameter of the `node-local-dns` module).

- In the `cloud-provider-vcd` module, a new [WithNAT layout](https://deckhouse.io/modules/cloud-provider-vcd/layouts.html#withnat) has been added for cluster deployment. It automatically configures NAT and, if necessary, firewall rules for accessing nodes through a bastion host. It also supports both `NSX-T` and `NSX-V`. This makes it possible to deploy a cluster in VMware Cloud Director without pre-configuring the environment (unlike the `Standard` layout).

### Security

- Added the fields `user-authn.deckhouse.io/name` and `user-authn.deckhouse.io/preferred_username` to [Kubernetes audit log events](https://deckhouse.io/modules/control-plane-manager/#auditing). These fields display user claims from the OIDC provider, improving authentication monitoring and troubleshooting.

- Kubernetes versions 1.30–1.33 have been updated to the latest patch releases.

- For the AWS provider, added the ability to disable the creation of default security groups (the [disableDefaultSecurityGroup](https://deckhouse.io/modules/cloud-provider-aws/cluster_configuration.html#awsclusterconfiguration-disabledefaultsecuritygroup) parameter). When disabled, security groups must be created manually and explicitly specified in AWSClusterConfiguration, AWSInstanceClass, and NodeGroup. This new feature provides greater control over security settings.

- Added support for password policies for local users (configured in the [passwordPolicy](https://deckhouse.io/modules/user-authn/configuration.html#parameters-passwordpolicy) section). You can now enforce a minimum password complexity, set password expiration, require password rotation, prevent reuse of old passwords, and lock accounts after a specified number of failed login attempts. These changes allow administrators to centrally enforce password requirements and improve cluster security.

The complete list of changes, including the updated components,
is available in the [changelog](https://github.com/deckhouse/deckhouse/blob/main/CHANGELOG/CHANGELOG-v1.72.md) on GitHub.

## Version 1.71

### Important

- Prometheus has been replaced with Deckhouse Prom++. If you want to keep using Prometheus, disable the `prompp` module manually before upgrading DKP by running the command `d8 system module disable prompp`.

- Support for Kubernetes 1.33 has been added, while support for Kubernetes 1.28 has been discontinued. In future DKP releases, support for Kubernetes 1.29 will be removed. The default Kubernetes version (used when the [`kubernetesVersion`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.71/installing/configuration.html#clusterconfiguration-kubernetesversion) parameter is set to `Automatic`) has been changed to [1.31](https://deckhouse.io/products/kubernetes-platform/documentation/v1.71/supported_versions.html#kubernetes).

- Upgrading the cluster to Kubernetes 1.31 requires a sequential update of all nodes, with each node drained. You can control how node updates requiring workload disruptions are applied using the [`disruptions`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.71/modules/node-manager/cr.html#nodegroup-v1-spec-disruptions) parameter section.

- The built-in `snapshot-controller` and `static-routing-manager` modules will now be replaced with their external counterparts of the same name, sourced via ModuleSource `deckhouse`.

- The new version of Cilium requires nodes to run Linux kernel version 5.8 or newer. If any node in the cluster has a kernel older than 5.8, the Deckhouse Kubernetes Platform upgrade will be blocked. Cilium Pods will be restarted.

- All DKP components will be restarted during the update.

### Major changes

- You can now enforce two-factor authentication for static users. This is configured via the [`staticUsers2FA`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.71/modules/user-authn/configuration.html#parameters-staticusers2fa) parameter section of the `user-authn` module.

- Added support for GPUs on nodes. Three GPU resource sharing modes are now available: Exclusive (no sharing), TimeSlicing (time-based sharing), and MIG (a single GPU split into multiple instances). The NodeGroup [spec.gpu](https://deckhouse.io/products/kubernetes-platform/documentation/v1.71/modules/node-manager/cr.html#nodegroup-v1-spec-gpu) parameter section is used to configure the GPU resource sharing mode. Using a GPU on a node requires installing the NVIDIA Container Toolkit and the GPU driver.

- When enabling a module (with `d8 system module enable`) or editing a ModuleConfig resource, a warning is now displayed if multiple module sources are found. In such a case, explicitly specify the module source using the [source](https://deckhouse.io/products/kubernetes-platform/documentation/v1.71/cr.html#moduleconfig-v1alpha1-spec-source) parameter in the module’s configuration.

- Improved error handling for module configuration. Module-related errors no longer block DKP operations. Instead, they are now displayed in the status fields of Module and ModuleRelease objects.

- Improved virtualization support:
  - Added a provider for integration with [Deckhouse Virtualization Platform (DVP)](https://deckhouse.io/products/kubernetes-platform/documentation/v1.71/modules/cloud-provider-dvp/), enabling deployment of DKP clusters on top of DVP.
  - Added support for nested virtualization on nodes in the `cni-cilium` module.

- The `node-manager` module now includes several enhancements for improved node reliability and manageability:
  - You can now prevent a node from restarting if it still hosts critical Pods (labeled with `pod.deckhouse.io/inhibit-node-shutdown`). This can be necessary for workloads with stateful components, such as long-running data migrations.
  - Introduced API version `v1alpha2` for the [SSHCredential](https://deckhouse.io/products/kubernetes-platform/documentation/v1.71/modules/node-manager/cr.html#sshcredentials) resource, where the [`sudoPasswordEncoded`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.71/modules/node-manager/cr.html#sshcredentials-v1alpha2-spec-sudopasswordencoded) parameter allows specifying the `sudo` password in Base64 format.
  - The [`capiEmergencyBrake`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.71/modules/node-manager/configuration.html#parameters-capiemergencybrake) parameter allows you to disable Cluster API (CAPI) in emergency scenarios, preventing potentially destructive changes. Its behavior is similar to the existing [`mcmEmergencyBrake`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.71/modules/node-manager/configuration.html#parameters-mcmemergencybrake) setting.

- Added a pre-installation check to verify connectivity to the DKP container image registry.

- Improved the log file rotation mechanism when using short-term log storage (via the `loki` module). Added the [`LokiInsufficientDiskForRetention`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.71/alerts.html#loki-lokiinsufficientdiskforretention) alert to warn about insufficient disk space for log retention.

- The documentation now includes a [reference for the Deckhouse CLI](https://deckhouse.io/products/kubernetes-platform/documentation/v1.71/deckhouse-cli/reference/) (`d8` utility) commands and parameters.

- When using CEF encoding for collecting logs from [Apache Kafka](https://deckhouse.io/products/kubernetes-platform/documentation/v1.71/modules/log-shipper/cr.html#clusterlogdestination-v1alpha1-spec-kafka-encoding-cef) or [socket](https://deckhouse.io/products/kubernetes-platform/documentation/v1.71/modules/log-shipper/cr.html#clusterlogdestination-v1alpha1-spec-socket-encoding-cef) sources, you can now configure auxiliary CEF fields such as Device Product, Device Vendor, and Device ID.

- The [`passwordHash`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.71/modules/node-manager/cr.html#nodeuser-v1-spec-passwordhash) field in the NodeUser resource is no longer required. This allows you to create users without passwords — for example, in clusters that use external authentication systems (such as PAM or LDAP).

- Added support for CRI Containerd v2 with CgroupsV2. The new version introduces a different configuration format and includes a mechanism to migrate between Containerd v1 and v2. You can change the CRI type used on nodes via the [`cri.type`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.71/modules/node-manager/cr.html#nodegroup-v1-spec-cri-type) parameter and configure it using [`cri.containerdV2`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.71/modules/node-manager/cr.html#nodegroup-v1-spec-cri-containerdv2).

### Security

- [Container image signature verification](https://deckhouse.io/products/kubernetes-platform/documentation/v1.71/modules/admission-policy-engine/cr.html#securitypolicy-v1alpha1-spec-policies-verifyimagesignatures) is now available in DKP SE+. This feature is now supported in DKP SE+ and EE.

- The `log-shipper`, `deckhouse-controller`, and `Istio` (version 1.21) modules have been migrated to distroless builds. This improves security and ensures a more transparent and controlled build process.

- New audit rules have been added to track interactions with containerd. The following are now monitored: access to the `/run/containerd/containerd.sock` socket, modifications to the `/etc/containerd` and `/var/lib/containerd` directories and the `/opt/deckhouse/bin/containerd` file.

- Known vulnerabilities have been fixed in the following modules: `loki`, `extended-monitoring`, `operator-prometheus`, `prometheus`, `prometheus-metrics-adapter`, `user-authn`, and `cloud-provider-zvirt`.

### Network

- Added support for Istio version 1.25.2, which uses the Sail operator instead of the deprecated Istio Operator. Also added support for Kiali version 2.7, without Ambient Mesh support. Istio version 1.19 is now considered deprecated.

- Added support for encrypting traffic between nodes and Pods using the WireGuard protocol (via the [`encryption.mode`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.71/modules/cni-cilium/configuration.html#parameters-encryption-mode) parameter).

- Fixed the logic for determining service readiness in the [ServiceWithHealthcheck](https://deckhouse.io/products/kubernetes-platform/documentation/v1.71/modules/service-with-healthchecks/cr.html#servicewithhealthchecks) resource. Previously, Pods without an IP address (for example, in `Pending` state) could be mistakenly included in the load balancing list.

- Added support for the least-conn load balancing algorithm. This algorithm directs traffic to the service backend with the fewest active connections, improving performance for connection-heavy applications (such as WebSocket services). To use this algorithm, enable the [`extraLoadBalancerAlgorithmsEnabled`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.71/modules/cni-cilium/configuration.html#parameters-extraloadbalanceralgorithmsenabled) parameter in the `cni-cilium` module settings and use the `service.cilium.io/lb-algorithm` annotation on the service and set it to a supported value: random, maglev, or least-conn.

- Fixed an issue in Cilium 1.17 `cilium-operator` where IP addresses were not reused after a `CiliumEndpoint` was deleted. The issue was caused by improper cleanup of priority filters, which could lead to IP pool exhaustion in large clusters.

- Refined the [list of ports used for networking](https://deckhouse.io/products/kubernetes-platform/documentation/v1.71/network_security_setup.html):
  - Added and updated:
    - `4287/UDP`: WireGuard port used for CNI Cilium traffic encryption.
    - `4295-4297/UDP`: Used by the `cni-cilium` module for VXLAN encapsulation of inter-pod traffic in multiple nested virtualization — when DKP with the `virtualization` module enabled is deployed inside virtual machines that are also created in DKP with the `virtualization` module enabled.
    - `4298/UDP`: Used by the `cni-cilium` module for VXLAN encapsulation of traffic between pods if the cluster was deployed on DKP version starting from **1.71** (for clusters deployed on DKP versions up to **1.71**, see the note for ports `4299/UDP`, `8469/UDP`, and `8472/UDP`).
    - `4299/UDP`: Port **for clusters deployed on DKP versions 1.64–1.70.** Used by the `cni-cilium` module for VXLAN encapsulation of traffic between pods. Updating DKP to newer versions will not change the port used unless the `virtualization` module is enabled.
    - `8469/UDP`: Port **for clusters deployed on DKP version 1.63 and below with the `virtualization` module enabled prior to DKP version 1.63.** Used by the `cni-cilium` module for VXLAN encapsulation of traffic between pods. Updating DKP to newer versions will not change the occupied port
    - `8472/UDP`: Port **for clusters deployed on DKP version 1.63 and below.** Used by the `cni-cilium` module for VXLAN encapsulation of traffic between pods. Updating DKP to newer versions will not change the occupied port if the `virtualization` module is not enabled. **Note** that in such clusters, enabling the `virtualization` module on DKP before version 1.70 changes the port:
      - Enabling the `virtualization` module on DKP version 1.63 and below will change it to `8469/UDP` and will not change with subsequent DKP updates
      - Enabling the `virtualization` module on DKP starting from version 1.64 will change it to `4298/UDP` and will not change with subsequent DKP updates
  - Removed:
    - `49152`, `49153/TCP`: Previously used for live migration of virtual machines (in the `virtualization` module). Migration now occurs over the Pod network.

The complete list of changes, including the updated components,
is available in the [changelog](https://github.com/deckhouse/deckhouse/blob/main/CHANGELOG/CHANGELOG-v1.71.md) on GitHub.

## Version 1.70

### Important

- The `ceph-csi` module has been removed. Use the `csi-ceph` module instead. Deckhouse will not be updated as long as `ceph-csi` is enabled in the cluster. For `csi-ceph` migration instructions, refer to the [module documentation](https://deckhouse.io/products/kubernetes-platform/modules/csi-ceph/stable/).

- Version 1.12 of the Ingress NGINX Controller has been added. The default controller version has been changed to 1.10. All Ingress controllers that do not have an explicitly specified version (via the [`controllerVersion`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.70/modules/ingress-nginx/cr.html#ingressnginxcontroller-v1-spec-controllerversion) parameter in the IngressNginxController resource or the [`defaultControllerVersion`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.70/modules/ingress-nginx/configuration.html#parameters-defaultcontrollerversion) parameter in the `ingress-nginx` module) will be restarted.

- The `falco_events` metric (from the `runtime-audit-engine` module) has been removed. The `falco_events` metric was considered deprecated since DKP 1.68. Use the [`falcosecurity_falcosidekick_falco_events_total`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.70/modules/runtime-audit-engine/faq.html#how-to-create-an-alert) metric instead. Dashboards and alerts based on the `falco_events` metric may stop working.

- All DKP components will be restarted during the update.

### Major changes

- In the `Auto` [update mode](https://deckhouse.io/products/kubernetes-platform/documentation/v1.70/modules/deckhouse/configuration.html#parameters-update-mode), patch version updates (for example, from `v1.70.1` to `v1.70.2`) are now applied taking into account the update windows, if they are set. Previously, in this update mode, only minor version updates (for example, from `v1.69.x` to `v1.70.x`) were applied with consideration to update windows, while patch version updates were applied as they appeared on a release channel.
- A node can now be rebooted if the corresponding Node object has the `update.node.deckhouse.io/reboot` annotation set.
- When cleaning up a static node, any local users created by Deckhouse Kubernetes Platform are now also removed.
- Added synchronization monitoring for Istio in multi-cluster configurations. A new alert [`D8IstioRemoteClusterNotSynced`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.70/alerts.html#istio-d8istioremoteclusternotsynced) has been introduced and triggers in the following cases:
  - The remote cluster is offline.
  - The remote API endpoint is not reachable.
  - The remote `ServiceAccount` token is invalid or expired.
  - There is a TLS or certificate issue between the clusters.

- The `deckhouse-controller collect-debug-info` command now also collects [debug information](https://deckhouse.io/products/kubernetes-platform/documentation/v1.70/modules/deckhouse/faq.html#how-to-collect-debug-info) for `Istio`, including:
  - Resources in the `d8-istio` namespace.
  - CRDs from the `istio.io` and `gateway.networking.k8s.io` groups.
  - `Istio` logs.
  - `Sidecar` logs of a single randomly selected user application.

- A new monitoring dashboard has been added to display OpenVPN certificate status. Upon expiration, server certificates will now be reissued, and client certificates will be removed. The following alerts have been added: \
  - [`OpenVPNClientCertificateExpired`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.70/alerts.html#openvpn-openvpnclientcertificateexpired): Warns about expired client certificates.
  - [`OpenVPNServerCACertificateExpired`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.70/alerts.html#openvpn-openvpnservercacertificateexpired): Warns about an expired OpenVPN CA certificate.
  - [`OpenVPNServerCACertificateExpiringSoon`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.70/alerts.html#openvpn-openvpnservercacertificateexpiringsoon) and [`OpenVPNServerCACertificateExpiringInAWeek`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.70/alerts.html#openvpn-openvpnservercacertificateexpiringinaweek): Warn when an OpenVPN CA certificate is expiring in less than 30 or 7 days, respectively.
  - [`OpenVPNServerCertificateExpired`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.70/alerts.html#openvpn-openvpnservercertificateexpired): Warns about an expired OpenVPN server certificate.
  - [`OpenVPNServerCertificateExpiringSoon`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.70/alerts.html#openvpn-openvpnservercertificateexpiringsoon) and [`OpenVPNServerCertificateExpiringInAWeek`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.70/alerts.html#openvpn-openvpnservercertificateexpiringinaweek): Warn when an OpenVPN server certificate is expiring in less than 30 or 7 days, respectively.

- Monitoring dashboards have been renamed and updated:
  - "L2LoadBalancer" renamed to "MetalLB L2"; pool and column filtering added.
  - "Metallb" renamed to "MetalLB BGP"; pool and column filtering added. The ARP request panel has been removed.
  - "L2LoadBalancer / Pools" renamed to "MetalLB / Pools".

- The `upmeter` module’s PVC size has been increased to accommodate data retention for 13 months. In some cases, the previous PVC size was insufficient.

- The [ModuleSource](https://deckhouse.io/products/kubernetes-platform/documentation/v1.70/cr.html#modulesource) resource status now includes information about module versions in the source.

- The [Module](https://deckhouse.io/products/kubernetes-platform/documentation/v1.70/cr.html#module) resource status now includes information about the module’s lifecycle stage. A module can move through the following stages in its lifecycle: Experimental, Preview, General Availability, and Deprecated. For details on module lifecycle stages and how to evaluate its stability, refer to the [corresponding section in the documentation](https://deckhouse.io/products/kubernetes-platform/documentation/v1.70/module-development/versioning/#how-do-i-figure-out-how-stable-a-module-is).

- It is now possible to use stronger or more modern encryption algorithms (such as `RSA-3072`, `RSA-4096`, or `ECDSA-P256`) for control plane cluster certificates instead of the default `RSA-2048`. You can use the [`encryptionAlgorithm`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.70/installing/configuration.html#clusterconfiguration-encryptionalgorithm) parameter in the ClusterConfiguration resource to configure this.

- The `descheduler` module can now be configured to evict pods that are using local storage. Use the [`evictLocalStoragePods`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.70/modules/descheduler/cr.html#descheduler-v1alpha2-spec-evictlocalstoragepods) parameter in the module configuration to adjust this.

- You can now adjust the logging level of the Ingress controller using the [`controllerLogLevel`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.70/modules/ingress-nginx/cr.html#ingressnginxcontroller-v1-spec-controllerloglevel) parameter in the IngressNginxController resource. The default log level is `Info`. Controlling the logging level can help prevent log collector overload during Ingress controller restarts.

### Security

- The severity level of alerts indicating security policy violations has been raised from 7 to 3.

- The configuration for `Yandex Cloud`, `Zvirt`, and `Basis Dynamix` providers now uses `OpenTofu` instead of `Terraform`. This enables easier provider updates, such as applying fixes for known vulnerabilities (CVEs).

- CVE vulnerabilities have been fixed in the following modules: `chrony`, `descheduler`, `dhctl`, `node-manager`, `registry-packages-proxy`, `falco`, `cni-cilium`, and `vertical-pod-autoscaler`.

The complete list of changes, including the updated components,
is available in the [changelog](https://github.com/deckhouse/deckhouse/blob/main/CHANGELOG/CHANGELOG-v1.70.md) on GitHub.

## Version 1.69

### Important

- Support for Kubernetes 1.32 has been added, while support for Kubernetes 1.27 has been discontinued.
  The default Kubernetes version has been changed to [1.30](https://deckhouse.io/products/kubernetes-platform/documentation/v1.69/supported_versions.html#kubernetes).
  In future DKP releases, support for Kubernetes 1.28 will be removed.

- All DKP components will be restarted during the update.

### Major changes

- The `ceph-csi` module is now deprecated.
  Plan to migrate to the [`csi-ceph`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.69/reference/mc/csi-ceph/) module instead.
  For details, refer to the [Ceph documentation](https://deckhouse.io/products/kubernetes-platform/documentation/v1.69/storage/admin/external/ceph.html).

- You can now grant access to Deckhouse web interfaces using user names via the `auth.allowedUserEmails` field.
  Access restriction is configured together with the `auth.allowedUserGroups` parameter
  in configuration of the following modules with web interfaces: `cilium-hubble`, `dashboard`, `deckhouse-tools`,
  `documentation`, `istio`, `openvpn`, `prometheus`, and `upmeter` ([example for `prometheus`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.69/modules/prometheus/configuration.html#parameters-auth-alloweduseremails)).

- A new dashboard **Cilium Nodes Connectivity Status & Latency** has been added to Grafana in the `cni-cilium` module.
  It helps monitor node network connectivity issues.
  The dashboard displays a connectivity matrix similar to the `cilium-health status` command,
  using metrics that are already available in Prometheus.

- A new [`D8KubernetesStaleTokensDetected`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.69/alerts.html#control-plane-manager-d8kubernetesstaletokensdetected) alert has been added in the `control-plane-manager` module
  that is triggered when stale service account tokens are detected in the cluster.

- You can now create a Project from an existing namespace and adopt existing objects into it.
  To do this, annotate the namespace and its resources with `projects.deckhouse.io/adopt`.
  This lets you switch to using Projects without recreating cluster resources.

- A `Terminating` status has been added to ModuleSource and ModuleRelease resources.
  The new status will be displayed when an attempt to delete one of them fails.

- The installer container now automatically configures cluster access after a successful bootstrap.
  A `kubeconfig` file is generated in `~/.kube/config`, and a local TCP proxy is set up through an SSH tunnel.
  This allows you to use kubectl locally right away without manually connecting to the control-plane node via SSH.

- Changes to Kubernetes resources in multi-cluster and federation setups are now tracked directly via Kubernetes API.
  This enables faster synchronization between clusters and eliminates the use of outdated certificates.
  In addition, mounting of ConfigMap and Secret resources into Pods has been removed
  to eliminate family system compromise risks.

- A new [dynamicforward](https://github.com/coredns/coredns/pull/7105) plugin has been added to CoreDNS, improving DNS query processing in the cluster.
  It integrates with `node-local-dns`, continuously monitors `kube-dns` endpoints,
  and automatically updates the list of DNS forwarders.
  If the control-plane node is unavailable,
  DNS queries are still forwarded to available endpoints, improving cluster stability.

- A new log rotation approach has been introduced in the `loki` module.
  Now, old logs are automatically removed when disk usage exceeds a threshold:
  either 95% of PVC size or PVC size minus the size required to store two minutes of log data
  at the configured ingestion rate ([`ingestionRateMB`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.69/modules/loki/configuration.html#parameters-lokiconfig-ingestionratemb)).
  The [`retentionPeriodHours`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.69/modules/loki/configuration.html#parameters-retentionperiodhours) parameter no longer controls the data retention and is used for monitoring alerts only.
  If `loki` begins removing old logs before the set period is reached,
  a [`LokiRetentionPerionViolation`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.69/alerts.html#loki-lokiretentionperionviolation) alert will be triggered,
  informing the user that they must reduce the value of `retentionPeriodHours` or increase the PVC size.

- A new [`nodeDrainTimeoutSecond`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.69/modules/node-manager/cr.html#nodegroup-v1-spec-nodedraintimeoutsecond) parameter lets you set the maximum timeout
  when attempting to drain a node (in seconds) for each NodeGroup resource.
  Previously, you could only use the default value (10 minutes)
  or reduce it to 5 minutes using the `quickShutdown` parameter, which is now deprecated.

- The `openvpn` module now includes a [`defaultClientCertExpirationDays`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.69/modules/openvpn/configuration.html#parameters-clientcertexpirationdays) parameter,
  allowing you to define the lifetime of client certificates.

### Security

- Known vulnerabilities have been addressed in the following modules:
`ingress-nginx`, `istio`, `prometheus`, and `local-path-provisioner`.

The complete list of changes, including the updated components,
is available in the [changelog](https://github.com/deckhouse/deckhouse/blob/main/CHANGELOG/CHANGELOG-v1.69.md) on GitHub.

## Version 1.68

### Important

- After the update,
  the UID will change for all Grafana data sources created using the GrafanaAdditionalDatasource resource.
  If a data source was referenced by UID, that reference will no longer be valid.

### Major changes

- A new parameter, [`iamNodeRole`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.68/modules/cloud-provider-aws/cluster_configuration.html#awsclusterconfiguration-iamnoderole),
  has been introduced for the AWS provider.
  It lets you specify the name of the IAM role to bind to all AWS instances of cluster nodes.
  This can come in handy if you need to grant additional permissions (for example, access to ECR, etc.).

- Creating nodes of the [CloudPermanent type](https://deckhouse.io/products/kubernetes-platform/documentation/v1.68/modules/node-manager/cr.html#nodegroup-v1-spec-nodetype)
  now takes less time.
  Now, CloudPermanent nodes are created in parallel.
  Previously, they were created in parallel only within a single group.

- Monitoring changes:
  - Support for monitoring certificates in secrets of the `Opaque` type has been added.
  - Support for monitoring images in Amazon ECR has been added.
  - A bug that could cause partial loss of metrics when Prometheus instances were restarted has been fixed.

- When using a multi-cluster Istio configuration or federation,
  you can now explicitly specify the list of addresses used for inter-cluster requests.
  Previously, these addresses were determined automatically;
  however, in some configurations, they could not be resolved.

- The DexAuthenticator resource now has a [`highAvailability`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.68/modules/user-authn/cr.html#dexauthenticator-v1-spec-highavailability) parameter
  that controls high availability mode.
  In high availability mode, multiple replicas of the authenticator are launched.
  Previously, high availability mode of all authenticators was determined by a [global parameter](https://deckhouse.io/products/kubernetes-platform/documentation/v1.68/deckhouse-configure-global.html#parameters-highavailability)
  or by the `user-authn` module.
  All authenticators deployed by DKP now inherit the high availability mode of the corresponding module.

- Node labels can now be added, removed, or modified
  using files stored on the node in the `/var/lib/node_labels` directory and its subdirectories.
  The full set of applied labels is stored in the `node.deckhouse.io/last-applied-local-labels` annotation.

- Support for the [Huawei Cloud provider](https://deckhouse.io/products/kubernetes-platform/documentation/v1.68/modules/cloud-provider-huaweicloud/) has been added.

- The new [`keepDeletedFilesOpenedFor`](https://deckhouse.io/products/kubernetes-platform/documentation/v1.68/modules/log-shipper/cr.html#clusterloggingconfig-v1alpha1-spec-kubernetespods-keepdeletedfilesopenedfor) parameter
  in the `log-shipper` module allows you to configure the period to keep the deleted log files open.
  This way, you can continue reading logs from deleted pods for some time if log storage is temporarily unavailable.

- TLS encryption for log collectors (Elasticsearch, Vector, Loki, Splunk, Logstash, Socket, Kafka)
  can now be configured using secrets, rather than by storing certificates in the ClusterLogDestination resources.
  The secret must reside in the `d8-log-shipper` namespace and have the `log-shipper.deckhouse.io/watch-secret: true` label.

- In the [project](https://deckhouse.io/products/kubernetes-platform/documentation/v1.68/modules/multitenancy-manager/cr.html#project) status under the `resources` section,
  you can now see which project resources have been installed.
  Those resources are marked with `installed: true`.

- A new parameter, `--tf-resource-management-timeout`, has been added to the installer.
  It controls the resource creation timeout in cloud environments.
  By default, the timeout is set to 10 minutes.
  This parameter applies only to the following clouds: AWS, Azure, GCP, OpenStack.

### Security

Known vulnerabilities have been addressed in the following modules:

- `admission-policy-engine`
- `chrony`
- `cloud-provider-azure`
- `cloud-provider-gcp`
- `cloud-provider-openstack`
- `cloud-provider-yandex`
- `cloud-provider-zvirt`
- `cni-cilium`
- `control-plane-manager`
- `extended-monitoring`
- `descheduler`
- `documentation`
- `ingress-nginx`
- `istio`
- `loki`
- `metallb`
- `monitoring-kubernetes`
- `monitoring-ping`
- `node-manager`
- `operator-trivy`
- `pod-reloader`
- `prometheus`
- `prometheus-metrics-adapter`
- `registrypackages`
- `runtime-audit-engine`
- `terraform-manager`
- `user-authn`
- `vertical-pod-autoscaler`
- `static-routing-manager`

### Mandatory component restart

The following components will be restarted after updating DKP to 1.68:

- Kubernetes Control Plane
- Ingress controller
- Prometheus, Grafana
- `admission-policy-engine`
- `chrony`
- `cloud-provider-azure`
- `cloud-provider-gcp`
- `cloud-provider-openstack`
- `cloud-provider-yandex`
- `cloud-provider-zvirt`
- `cni-cilium`
- `control-plane-manager`
- `descheduler`
- `documentation`
- `extended-monitoring`
- `ingress-nginx`
- `istio`
- `kube-state-metrics`
- `log-shipper`
- `loki`
- `metallb`
- `monitoring-kubernetes`
- `monitoring-ping`
- `node-manager`
- `openvpn`
- `operator-trivy`
- `prometheus`
- `prometheus-metrics-adapter`
- `pod-reloader`
- `registrypackages`
- `runtime-audit-engine`
- `service-with-healthchecks`
- `static-routing-manager`
- `terraform-manager`
- `user-authn`
- `vertical-pod-autoscaler`

The complete list of changes, including the updated components,
is available in the [changelog](https://github.com/deckhouse/deckhouse/blob/main/CHANGELOG/CHANGELOG-v1.68.md) on GitHub.
