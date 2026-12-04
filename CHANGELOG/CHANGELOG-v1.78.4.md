# Changelog v1.78.4

## Know before update


 - An update from a 1.77 release that checks the requirement stays pending while namespaces outside projects are left. This release turns each such namespace into a project, after which it is deleted only through its Project and the labels the module sets on it are changed only through the project, so tools that create and delete namespaces by themselves, for example, Argo CD, stop working. Before updating, choose one of two options, not both: disable the module if the cluster does not use projects (check with `d8 k get projects`, the default and deckhouse projects do not count), or change these tools to manage projects and only then add the projects.deckhouse.io/adopt annotation to the namespaces. The D8NamespaceToBeAdopted alert lists the namespaces.
 - In 1.78.0–1.78.3, Deckhouse does not start after the update if `refreshTokenAbsoluteLifetime` of `user-authn` is shorter than 2190h and `refreshTokenValidIfNotUsedFor` is not set. Before updating such a cluster, set `refreshTokenValidIfNotUsedFor` to a value not longer than `refreshTokenAbsoluteLifetime`. If Deckhouse already does not start, delete the `deckhouse-webhook` ValidatingWebhookConfiguration and set that value in the ModuleConfig; Deckhouse recreates the webhook when it starts.
 - In 1.78.0–1.78.3, Deckhouse does not start after the update if the `user-authn` ModuleConfig of settings version 1 or 2 sets `idTokenTTL` to zero. Such an `idTokenTTL` is now converted to `5h59m`, or to `refreshTokenAbsoluteLifetime` if it is shorter. If Deckhouse already does not start, delete the `deckhouse-webhook` ValidatingWebhookConfiguration and remove the zero `idTokenTTL` from the ModuleConfig; Deckhouse recreates the webhook when it starts.

## Features


 - **[control-plane-manager]** Audit platform releases and changes to module overrides, log delivery, and security event configuration.
 - **[multitenancy-manager]** The update from 1.77 waits while namespaces outside projects are left, which this release turns into projects.
    An update from a 1.77 release that checks the requirement stays pending while namespaces outside projects are left. This release turns each such namespace into a project, after which it is deleted only through its Project and the labels the module sets on it are changed only through the project, so tools that create and delete namespaces by themselves, for example, Argo CD, stop working. Before updating, choose one of two options, not both: disable the module if the cluster does not use projects (check with `d8 k get projects`, the default and deckhouse projects do not count), or change these tools to manage projects and only then add the projects.deckhouse.io/adopt annotation to the namespaces. The D8NamespaceToBeAdopted alert lists the namespaces.

## Fixes


 - **[candi]** Added a filter for available k8s in get_oss_version_by_id
 - **[cloud-provider-aws]** AWS spot nodes stuck in `Ready,SchedulingDisabled` after a `REBALANCE_RECOMMENDATION` from AWS are now drained and replaced, matching the `spot-itn` path
 - **[cni-cilium]** Fixed packet loss caused by Cilium overwriting the MTU of interfaces managed by other network plugins.
    Cilium agents restart during the update. Cilium skips MTU updates for
    existing unmarked pod interfaces until their pod sandboxes are recreated.
 - **[dhctl]** An interrupted bootstrap can be resumed by running the same command again, including a bootstrap from a bundle in an air-gapped environment.
 - **[global-hooks]** Fixed falling back to default ingress class 'nginx'.
 - **[registry]** Preserve registry mirror credentials when clients without sensitive access edit mirror lists.
 - **[registry]** The `registry.deckhouse.io` API (RegistryImage) is registered only with the cache turned on, so without the cache, namespaces no longer stay `Terminating` while `registry-controller` is unavailable.
 - **[user-authn]** Deckhouse loads the `user-authn` settings of 1.77 with a zero `idTokenTTL` and accepts `sessions.absoluteLifetime` shorter than a day without `sessions.validIfNotUsedFor`.
    In 1.78.0–1.78.3, Deckhouse does not start after the update if the `user-authn` ModuleConfig of settings version 1 or 2 sets `idTokenTTL` to zero. Such an `idTokenTTL` is now converted to `5h59m`, or to `refreshTokenAbsoluteLifetime` if it is shorter. If Deckhouse already does not start, delete the `deckhouse-webhook` ValidatingWebhookConfiguration and remove the zero `idTokenTTL` from the ModuleConfig; Deckhouse recreates the webhook when it starts.
 - **[user-authn]** Deckhouse no longer fails to start when `refreshTokenAbsoluteLifetime` is shorter than 2190h and `refreshTokenValidIfNotUsedFor` is not set; the default unused time of refresh tokens is now capped by their lifetime.
    In 1.78.0–1.78.3, Deckhouse does not start after the update if `refreshTokenAbsoluteLifetime` of `user-authn` is shorter than 2190h and `refreshTokenValidIfNotUsedFor` is not set. Before updating such a cluster, set `refreshTokenValidIfNotUsedFor` to a value not longer than `refreshTokenAbsoluteLifetime`. If Deckhouse already does not start, delete the `deckhouse-webhook` ValidatingWebhookConfiguration and set that value in the ModuleConfig; Deckhouse recreates the webhook when it starts.
 - **[user-authn]** The network policy of dex-authenticator allows DNS to any address, so name resolution works with node-local-dns in hostNetwork.
 - **[user-authz]** The `rbacv2-cluster-roles` webhook is relaxed. It accepts an update of a role of the previous scheme that keeps its rules, `aggregationRule`, `rbac.deckhouse.io/*`, `module` and `heritage` labels, so a GitOps tool can apply such a role again.
 - **[user-authz]** The `rbacv2-role-escalation` webhook is relaxed. It accepts a role with a bare `*` in `apiGroups`, `resources` and `verbs`, such as the controller roles of Argo CD and Flux, and an update that keeps the rules of a role.

## Chore


 - **[cilium-hubble]** Moved the Hubble UI build assets to the network dependency repositories.
 - **[cni-cilium]** Moved the Cilium agent build caches and dependencies to the network dependency repositories.
