{{/*
The main namespace of a project that stays out of its Helm release -- made for a namespace that
already existed, or new since the projects.deckhouse.io/namespace-outside-release mark -- carries the
projects.deckhouse.io/namespace-outside-release label. On such a namespace the Helm ownership metadata
-- the app.kubernetes.io/managed-by label and the meta.helm.sh/* annotations -- is not the project's: it
belongs to whoever created the namespace (Pulumi, a Helm chart), and it is not a key of the module
there. On the namespace of a project whose release holds it, it stays a key of the module, as Helm
needs it.

A namespace of a project that is gone carries the projects.deckhouse.io/orphaned label on the old object
(orphaned), which only the controller sets: the policies let whoever may update or delete it do so.

On the namespace of a project managed through it (the projects.deckhouse.io/managed-through-namespace
label of the stored namespace) the template parameters -- the pod policy, monitoring and scanning labels
and the placement annotations -- are the namespace's own: the controller takes them into the project.

ownedLabels and ownedAnnotations are the managed keys of the namespace under review: all of
managedLabels and managedAnnotations, without the keys above where they apply. Both labels are read on
the old object: setting either is refused on its own, so a request cannot free the keys by adding it.
The lists themselves keep them, as the templates may not set them on a namespace through
namespaceMetadata either. The policies that include these variables define managedLabels,
managedAnnotations and oldLabels before them.
*/}}
{{- define "mtm.outside_release_namespace_variables" }}
- name: orphaned
  expression: '"projects.deckhouse.io/orphaned" in variables.oldLabels && variables.oldLabels["projects.deckhouse.io/orphaned"] != ""'
- name: outsideRelease
  expression: '"projects.deckhouse.io/namespace-outside-release" in variables.oldLabels && variables.oldLabels["projects.deckhouse.io/namespace-outside-release"] == "true"'
- name: throughNamespace
  expression: '"projects.deckhouse.io/managed-through-namespace" in variables.oldLabels && variables.oldLabels["projects.deckhouse.io/managed-through-namespace"] == "true"'
- name: ownsHeritage
  expression: '"heritage" in variables.oldLabels && variables.oldLabels["heritage"] == "multitenancy-manager"'
- name: ownedLabels
  expression: 'variables.managedLabels.filter(k, !(variables.throughNamespace && k == "heritage" && !variables.ownsHeritage) && !(variables.outsideRelease && k == "app.kubernetes.io/managed-by") && !(variables.throughNamespace && k in ["security.deckhouse.io/pod-policy", "extended-monitoring.deckhouse.io/enabled", "security-scanning.deckhouse.io/enabled"]))'
- name: ownedAnnotations
  expression: 'variables.managedAnnotations.filter(k, !(variables.outsideRelease && k.startsWith("meta.helm.sh/")) && !(variables.throughNamespace && k in ["scheduler.alpha.kubernetes.io/node-selector", "scheduler.alpha.kubernetes.io/defaultTolerations"]))'
- name: moduleKeysText
  expression: 'variables.throughNamespace ? (variables.ownsHeritage ? "heritage, " : "") + "projects.deckhouse.io/*, quota.projects.deckhouse.io/vm, quota.projects.deckhouse.io/lb" + (variables.outsideRelease ? "" : ", app.kubernetes.io/managed-by, meta.helm.sh/*") : "heritage, projects.deckhouse.io/*, quota.projects.deckhouse.io/vm, quota.projects.deckhouse.io/lb, security.deckhouse.io/pod-policy, extended-monitoring.deckhouse.io/enabled, security-scanning.deckhouse.io/enabled, " + (variables.outsideRelease ? "" : "app.kubernetes.io/managed-by, meta.helm.sh/*, ") + "scheduler.alpha.kubernetes.io/node-selector, scheduler.alpha.kubernetes.io/defaultTolerations"'
{{- end }}
