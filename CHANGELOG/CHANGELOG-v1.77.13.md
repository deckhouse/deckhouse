# Changelog v1.77.13

## Know before update


 - The next minor release turns each namespace outside a project into a project, after which the namespace is deleted only through its Project and the labels the module sets on it are changed only through the project, so tools that create and delete namespaces by themselves, for example, Argo CD, stop working. The update to that release stays pending while such a namespace is left. Before updating, choose one of two options, not both: disable the module if the cluster does not use projects (check with `d8 k get projects`, the default and deckhouse projects do not count), or change these tools to manage projects and only then add the projects.deckhouse.io/adopt annotation to the namespaces.

## Features


 - **[multitenancy-manager]** The new D8NamespaceToBeAdopted alert names each namespace outside a project that the next release turns into a project of its own, and the update to that release waits until no such namespace is left.
    The next minor release turns each namespace outside a project into a project, after which the namespace is deleted only through its Project and the labels the module sets on it are changed only through the project, so tools that create and delete namespaces by themselves, for example, Argo CD, stop working. The update to that release stays pending while such a namespace is left. Before updating, choose one of two options, not both: disable the module if the cluster does not use projects (check with `d8 k get projects`, the default and deckhouse projects do not count), or change these tools to manage projects and only then add the projects.deckhouse.io/adopt annotation to the namespaces.

## Fixes


 - **[admission-policy-engine]** Fix reporting of Gatekeeper provider and mutator statuses.
 - **[candi]** Fix containerd and kubelet startup during node bootstrap on Astra Linux with mandatory integrity control enabled.
    On Astra Linux nodes, bashible restarts Deckhouse-managed containerd and kubelet when it first applies the integrity labels.
 - **[candi]** Restore node bootstrap on Astra Linux SE 1.8.3 and 1.8.5 with mandatory integrity control enabled.
    On affected nodes, Bashible restarts containerd and kubelet after removing the service overrides.
 - **[cloud-provider-vcd]** Restores legacy cloud discovery and infrastructure reconciliation on VMware Cloud Director 10.3 by pinning govcd v2.21.0.
 - **[cni-cilium]** Fixed packet loss caused by Cilium overwriting the MTU of interfaces managed by other network plugins.
    Cilium agents restart during the update. Cilium skips MTU updates for
    existing unmarked pod interfaces until their pod sandboxes are recreated.
 - **[dhctl]** Fix reading discovered node name and IP during bootstrap and static cluster destroy on nodes with umask 027/077.
 - **[docs]** List Astra Linux Special Edition 1.8.7 with mandatory integrity control disabled for all Deckhouse 1.77 editions.
 - **[multitenancy-manager]** A main namespace that a project template renders with the projects.deckhouse.io/unmanaged label keeps that label and its helm.sh/resource-policy: keep annotation on an upgrade, so an uninstall of the release no longer deletes it.
 - **[multitenancy-manager]** The D8NamespaceToBeAdopted alert now has severity 8 and says that after the update to Deckhouse Platform 1.78.5 or later an adopted namespace can still be deleted directly and its template parameters changed on it until its Project is changed.
 - **[multitenancy-manager]** The rollback of an interrupted first install of a project no longer deletes the namespace the project was made for.
 - **[user-authn]** The kubeconfig generator web UI shows a banner that it is removed in 1.78 and that kubeconfig is now available in the Deckhouse console.

## Chore


 - **[cilium-hubble]** Moved the Hubble UI build assets to the network dependency repositories.
 - **[cni-cilium]** Moved the Cilium agent build caches and dependencies to the network dependency repositories.
 - **[docs]** List Astra Linux SE 1.8.7 as supported for Deckhouse EE with mandatory integrity control disabled.
