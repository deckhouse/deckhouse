# Changelog v1.78.12

## Fixes


 - **[dhctl]** Allow Commander-managed clusters to migrate deprecated subnet CIDRs and the cloud prefix from ClusterConfiguration to ModuleConfigs.
 - **[node-manager]** Cluster Autoscaler no longer reduces the target size of an MCM node group on a scale-up timeout, preventing this rollback from deleting registered nodes.
    Cluster Autoscaler restarts on Kubernetes 1.36 and 1.37. MCM may continue provisioning VMs after demand subsides, which can increase cloud costs.
 - **[node-manager]** Prevent conflicting cloud prefix values during migration and accidental removal of the last configured cloud prefix.
 - **[registry]** Replicate and verify platform and module release-channel tags across registry storage replicas.
 - **[registry]** Strip the upstream origin from absolute pagination Link headers in registry-agent so clients stay on the local proxy.
