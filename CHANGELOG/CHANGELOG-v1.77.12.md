# Changelog v1.77.12

## Fixes


 - **[cloud-provider-openstack]** Removes the CAPO validating webhook entry for OpenStackCluster so node-manager no longer deadlocks when the OpenStackCluster spec is re-rendered (master join/replacement, upgrades).
 - **[deckhouse]** A module enabled through ModuleConfig gets its releases right away instead of waiting for the next ModuleSource scan.
 - **[registry]** Fixed the air-gapped bootstrap in the `Local` mode from a bundle with more than 1000 tags in one repository. The bundle registry now paginates `tags/list` and `_catalog` with the `Link` header, so all images are copied to the node.
 - **[user-authn]** Dex garbage collection deletes every expired AuthRequest in one pass and runs every 30 seconds while AuthRequests expire, so a stream of unfinished sign-ins no longer fills the AuthRequest quota.
 - **[user-authn]** Raise the AuthRequest quota of Dex from 10000 to 25000.
