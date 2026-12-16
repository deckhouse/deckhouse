# Changelog v1.78.10

## Know before update


 - If `multitenancy-manager` is disabled, existing rules can now overwrite or remove labels and annotations on namespaces that retain `heritage=multitenancy-manager`. Rolling back does not restore previous values. To keep these namespaces excluded, add their names to `excludeNames` in every matching rule before upgrading.
 - If you filter RBACv2 migration alerts by name, include `D8UserAuthzModuleBindingDeprecatedRBACv2Role` in your Alertmanager routes and silences for module-managed bindings.

## Fixes


 - **[documentation]** The documentation builder uses Hugo v0.172.3 and patched zstd and Go networking libraries.
    Documentation pods restart during the upgrade.
 - **[namespace-configurator]** The namespace-configurator module now applies configured labels and annotations to matching namespaces after multitenancy-manager is disabled, even if they retain the heritage=multitenancy-manager label.
    If `multitenancy-manager` is disabled, existing rules can now overwrite or remove labels and annotations on namespaces that retain `heritage=multitenancy-manager`. Rolling back does not restore previous values. To keep these namespaces excluded, add their names to `excludeNames` in every matching rule before upgrading.
 - **[node-manager]** Fix stale `node_group_node_status` metrics remaining after a `Node` or `NodeGroup` is deleted.
 - **[user-authz]** Clarify that the platform RBACv2 role aliases remain available in 1.79 and are scheduled for removal in 1.80.
 - **[user-authz]** The D8UserAuthzModuleBindingDeprecatedRBACv2Role alert now identifies the module that manages a binding to an outdated role.
    If you filter RBACv2 migration alerts by name, include `D8UserAuthzModuleBindingDeprecatedRBACv2Role` in your Alertmanager routes and silences for module-managed bindings.

## Fixed vulnerabilities

```yaml
documentation:
  docsBuilder:
  - CVE-2026-116591
  - CVE-2026-97044
  - CVE-2026-97047
```
