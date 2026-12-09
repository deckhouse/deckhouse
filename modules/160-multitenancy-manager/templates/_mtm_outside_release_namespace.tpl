{{/*
The main namespace of a project that stays out of its Helm release -- made for a namespace that
already existed, or new since the projects.deckhouse.io/namespace-outside-release mark -- carries the
projects.deckhouse.io/namespace-outside-release label. On such a namespace the Helm ownership metadata
-- the app.kubernetes.io/managed-by label and the meta.helm.sh/* annotations -- is not the project's: it
belongs to whoever created the namespace (Pulumi, a Helm chart), and it is not a key of the module
there. On the namespace of a project whose release holds it, it stays a key of the module, as Helm
needs it. ownedLabels and ownedAnnotations are the managed keys of the namespace under review: all of
managedLabels and managedAnnotations, without the Helm ownership metadata on a namespace outside the
release. The label is read on the old object: setting it is refused on its own, so a request cannot
free the metadata by adding it. The policies that include these variables define managedLabels,
managedAnnotations and oldLabels before them.
*/}}
{{- define "mtm.outside_release_namespace_variables" }}
- name: outsideRelease
  expression: '"projects.deckhouse.io/namespace-outside-release" in variables.oldLabels && variables.oldLabels["projects.deckhouse.io/namespace-outside-release"] == "true"'
- name: ownedLabels
  expression: 'variables.outsideRelease ? variables.managedLabels.filter(k, k != "app.kubernetes.io/managed-by") : variables.managedLabels'
- name: ownedAnnotations
  expression: 'variables.outsideRelease ? variables.managedAnnotations.filter(k, !k.startsWith("meta.helm.sh/")) : variables.managedAnnotations'
{{- end }}
