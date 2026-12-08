# Changelog v1.78.5

## Features


 - **[node-manager]** Bump Deckhouse Engine to v0.1.23 (kernel v6.12.118-lvc36-signed, initramfs v0.1.13) and nodelet to v0.1.27; mark `spec.kubelet.bootstrapToken` as sensitive in NodeConfig CRD.
    Callers without access to nodeconfigs/sensitive now receive <omitted> instead of spec.kubelet.bootstrapToken.
 - **[registry]** On FE, ModuleSource `flant` is read from the registry cache in `Managed` mode, including air-gapped clusters.

## Fixes


 - **[candi]** Fix containerd and kubelet startup during node bootstrap on Astra Linux with mandatory integrity control enabled.
    On Astra Linux nodes, bashible restarts Deckhouse-managed containerd and kubelet when it first applies the integrity labels.
 - **[candi]** Restore node bootstrap on Astra Linux SE 1.8.3 and 1.8.5 with mandatory integrity control enabled.
    On affected nodes, Bashible restarts containerd and kubelet after removing the service overrides.
 - **[cloud-provider-vcd]** Restores legacy cloud discovery and infrastructure reconciliation on VMware Cloud Director 10.3 by pinning govcd v2.21.0.
 - **[dhctl]** Fix reading discovered node name and IP during bootstrap and static cluster destroy on nodes with umask 027/077.
 - **[dhctl]** The `node-resolve-hostname` preflight check warns instead of stopping the bootstrap when the node cannot resolve its own hostname; it stopped OpenStack installations on images that do not add the hostname to `/etc/hosts`.
 - **[docs]** List Astra Linux Special Edition 1.8.7 as supported in all Deckhouse 1.78 editions.
 - **[documentation]** Module documentation renders on licensed editions in the `Managed` registry mode docs-builder can read the upstream credentials.
 - **[multitenancy-manager]** A project no longer stays in Terminating indefinitely when its namespace is created again under the same name while the project is being deleted, and the new namespace becomes a project of its own. The rollback of an interrupted first install of a project no longer deletes its namespace, and only the project template, not a label on the live namespace, keeps the namespace when the project is deleted. When the template is gone or does not render, the deletion of the project keeps its main namespace, with the objects of the release in it, and its additional namespaces, and reports the NamespaceKept event.
 - **[node-manager]** Fix coexistence between NodeOperation and annotation-based node draining, clean up deleted Reboot/Disruption operations, and respect Automatic and RollingUpdate disruption windows on Engine nodes.
 - **[node-manager]** Hold NodeConfig spec updates while an approved Disruption is active and fail superseded pre-handover Disruption NodeOperations.
 - **[node-manager]** Stop firing false D8ProblematicNodeGroupConfiguration alerts on Deckhouse Engine nodes and keep NodeStuckInDraining working without node_group_node_status.
 - **[registry]** A registry cache replica on a newly joined control-plane node restarts to serve the reissued certificate with its own address.
 - **[registry]** Returning to `Managed` publishes the in-cluster image address only after every node has applied the layout of the current configuration.
 - **[registry]** Switching from `Managed` to `Unmanaged` moves the cluster to `primary.upstream` only once the module has accepted that upstream and every node pulls from it, so the control plane is no longer sent to a registry it cannot pull from.
    Until then the cluster stays on the in-cluster registry and the new `D8RegistryDrainWaitsForUpstream` alert fires after 10 minutes. If the upstream never passes the check, set the module to `Managed` again with a working `primary.upstream`.
 - **[registry]** The `D8RegistryNodeForeignRegistryConfig` alert no longer fires for containerd v1 nodes while the module is in the `Unmanaged` mode, where such files are still merged; this stops it from firing on every cluster with the `virtualization` module.
 - **[registry]** The registry cache counts an image as held only when it can serve it from the image's own repository, so the cache is no longer reported full, and air-gap is not allowed, while some layers are linked only elsewhere.
    After the update, a cache with such gaps reports itself incomplete until it links them. A connected cluster refills them from the upstream. In an air-gapped one, a new `d8 mirror push` repairs single-platform images the cache holds by digest, and skips images it holds under the bundle's tags and child manifests of a multi-arch index already in the cache.

## Chore


 - **[docs]** List Astra Linux SE 1.8.7 as supported for Deckhouse EE with mandatory integrity control disabled.
