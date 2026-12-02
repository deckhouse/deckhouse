# Changelog v1.78.3

## Know before update


 - An update of a DexAuthenticator that changes its `applications` list (`v2alpha1`) or `additionalApplications` list (`v1`) is refused while an application in that list has a `signOutURL` that does not start with `/` or contains `?` or `#`. Fix that `signOutURL` first: such an address never signed users out.
 - Pods using zVirt CSI volumes could hang in Terminating or Completed forever - the driver reported a successful unmount while the mount point stayed alive, and kubelet waited indefinitely during pod cleanup. The driver now detects a stale mount entry and returns an error so kubelet can retry.

## Features


 - **[control-plane-manager]** Audit Deckhouse Group changes and UserOperation creation at Metadata level when no earlier audit rule matches.
 - **[node-manager]** Bump Deckhouse Engine to v0.1.22 and nodelet to v0.1.26; remove `spec.network.hostname` from NodeConfig.
 - **[user-authn]** Add security events for Dex authentication, account lockouts, password changes, TOTP failures, and refresh-token misuse.

## Fixes


 - **[cloud-provider-gcp]** GCP cluster deletion no longer fails on leftover CCM firewall rules
 - **[cloud-provider-openstack]** Removes the CAPO validating webhook entry for OpenStackCluster so node-manager no longer deadlocks when the OpenStackCluster spec is re-rendered (master join/replacement, upgrades).
 - **[cloud-provider-vsphere]** fix NodeGroup teardown hang caused by premature deletion of an override VSphereDeploymentZone while a CAPI Machine still references it
 - **[cloud-provider-zvirt]** zVirt CSI driver NodeUnpublishVolume now verifies that the unmount actually succeeded
    Pods using zVirt CSI volumes could hang in Terminating or Completed forever - the driver reported a successful unmount while the mount point stayed alive, and kubelet waited indefinitely during pod cleanup. The driver now detects a stale mount entry and returns an error so kubelet can retry.
 - **[common]** A PVC that clones another PVC is now provisioned even if the source PVC is deleted after provisioning of a clone has started, instead of staying `Pending` with the source stuck in `Terminating`.
    CSI controller Pods of the storage modules that use the common csi-provisioner image restart.
 - **[deckhouse]** A module enabled through ModuleConfig gets its releases right away instead of waiting for the next ModuleSource scan.
 - **[multitenancy-manager]** A project namespace whose `d8-project-quota` kube-controller-manager has not calculated for 5 minutes accepts objects without the quota until it is calculated, and the `D8ProjectQuotaNotCalculated` alert fires.
 - **[multitenancy-manager]** A project whose template binds a deprecated `d8:use:role:*` role with a plain RoleBinding stays `Deployed`, and the namespace of a project already deployed is no longer held when the project gets a quota.
 - **[multitenancy-manager]** Creating a ProjectTemplate with `resourcesTemplate` or through `deckhouse.io/v1alpha1` returns a warning instead of a refusal, so GitOps tools and backup restores can recreate such templates until the field is removed.
 - **[multitenancy-manager]** The project quota takes `requests.loadbalancers` for `services.loadbalancers`, and a key a ResourceQuota does not accept no longer holds the namespaces of the project pending.
 - **[node-manager]** fix caps-controller-manager failing to update status on StaticInstance objects created before v1.76
 - **[registry]** A restart of Deckhouse no longer removes RegistryNode objects in the Managed mode, which stopped a bootstrap from a bundle at waiting for Deckhouse to become ready.
 - **[registry]** Fixed the air-gapped bootstrap in the `Local` mode from a bundle with more than 1000 tags in one repository. The bundle registry now paginates `tags/list` and `_catalog` with the `Link` header, so all images are copied to the node.
 - **[registry]** Switching the module from `Managed` to `Unmanaged` removes the `RegistryNode` objects as the agent leaves each node.
 - **[registry]** The node registry agent fetches image layers over HTTP/1.1, one connection per layer, so pulls through it are no longer capped by a single HTTP/2 connection.
    The `registry-agent` static pods restart on every node.
 - **[user-authn]** Basic-auth is stripped from the url and access to internal endpoints is blocked.
    The basic-auth-proxy will be restarted.
 - **[user-authn]** Dex garbage collection deletes every expired AuthRequest in one pass and runs every 30 seconds while AuthRequests expire, so a stream of unfinished sign-ins no longer fills the AuthRequest quota.
 - **[user-authn]** Raise the AuthRequest quota of Dex from 10000 to 25000.
 - **[user-authn]** The `signOutURL` of a DexAuthenticator must be a path that starts with `/` and has no `?` or `#`; an object stored with another value no longer fails the release of the module and keeps the sign-in of its applications.
    An update of a DexAuthenticator that changes its `applications` list (`v2alpha1`) or `additionalApplications` list (`v1`) is refused while an application in that list has a `signOutURL` that does not start with `/` or contains `?` or `#`. Fix that `signOutURL` first: such an address never signed users out.
 - **[user-authz]** The `d8:namespace:*` and `d8:project:*` roles now include the use roles and use capabilities of modules still on the previous RBACv2 labels, such as virtualization and sdn, as the deprecated `d8:use:role:*` aliases do.

## Chore


 - **[registrypackages]** Update delivery-kit-sdk to v1.4.2 and remove C build dependencies from d8-bcheck.
