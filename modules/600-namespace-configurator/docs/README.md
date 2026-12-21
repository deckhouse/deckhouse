---
title: "The namespace-configurator module"
description: "Automatic management of annotations and labels on namespaces in the Deckhouse Platform."
---

The `namespace-configurator` module allows to assign annotations and labels to namespaces automatically.

It facilitates to enable new namespaces to monitoring system by adding `extended-monitoring.deckhouse.io/enabled=true` label.

## How does it work?

The module watches namespaces and its configuration for changes. For each rule, it checks the namespace name and labels.

- The module applies labels and annotations if the name matches at least one pattern in `includeNames` and no pattern in `excludeNames`.
- The module always skips namespaces labeled `heritage=upmeter` or `heritage=deckhouse`.
- While `multitenancy-manager` is enabled, the module skips namespaces labeled `heritage=multitenancy-manager` unless the namespace belongs to a read-only project in `Namespace` mode. Check existing rules before upgrading. When the controller removes the project template during migration, matching rules resume applying labels and annotations.
  In `Namespace` mode, rules preserve the `heritage=multitenancy-manager` label, project labels, and the `helm.sh/resource-policy` and `projects.deckhouse.io/*` annotations. Rules can change other `heritage` values on matching namespaces.
  For a project managed through Project, use Project and ProjectTemplate to configure its labels and annotations.
  After you disable `multitenancy-manager`, the usual selection rules apply. You do not need to remove the `heritage` label.

## What do I need to configure?

All you need to do is to specify list of desired labels and annotations and matching patterns for namespaces in the module configuration.
