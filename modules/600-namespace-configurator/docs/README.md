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
- While `multitenancy-manager` is enabled, the module skips namespaces labeled `heritage=multitenancy-manager`, including those for which a project was created automatically.
  This rule applies even if you can still manage the project through its namespace (`projects.deckhouse.io/managed-through-namespace=true`).
  After you disable `multitenancy-manager`, the usual selection rules apply. You do not need to remove the `heritage` label.

## What do I need to configure?

All you need to do is to specify list of desired labels and annotations and matching patterns for namespaces in the module configuration.
