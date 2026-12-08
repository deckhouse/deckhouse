/*
Copyright 2024 Flant JSC

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package helm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/go-logr/logr"
	"helm.sh/helm/v3/pkg/releaseutil"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/yaml"

	"controller/apis/deckhouse.io/v1alpha3"
	"controller/internal/naming"
)

var (
	ErrNamespaceOverride = errors.New("objects that defined in different namespaces will still be deployed to project namespace")
)

// BindingRoleRef records the role referenced by a binding object rendered from a project template,
// together with the binding kind/name for diagnostics.
type BindingRoleRef struct {
	BindingKind string
	BindingName string
	RoleKind    string
	RoleName    string
}

type postRenderer struct {
	project  *v1alpha3.Project
	versions map[string]struct{}
	// known, when set, is asked about an api version that versions does not have, before the object is
	// skipped: it may read discovery again (see apiCatalog.has).
	known          func(version string) bool
	logger         logr.Logger
	warning        error
	isFirstInstall bool
	// restoreMainNamespace renders the unmanaged objects of the main namespace on an upgrade, which
	// recreates a main namespace that is gone (see createsUnmanaged).
	restoreMainNamespace bool
	// clusterScoped holds the cluster-scoped api versions, keyed as versions is. createsUnmanaged
	// reads it on restoreMainNamespace; nil means none.
	clusterScoped map[string]struct{}
	// referencedRoles collects the roleRefs of every binding object the template renders.
	referencedRoles []BindingRoleRef
	// manifests, when non-empty, is the source the post-renderer processes instead of the chart's
	// rendered output. Schema-based (v1alpha2) templates are rendered natively in Go
	// (controller/internal/render) and applied through this override, so no user data ever passes
	// through Helm's template engine while the release lifecycle (install/upgrade/prune/history) is
	// still driven by Helm.
	manifests string
	// frozen holds the documents of the deployed revision that the upgrade carries over as they are,
	// past the rules of the post-renderer: the objects of the namespaces the project dropped (see
	// frozenManifests). Each document starts with its separator.
	frozen string
	// namespace is the main namespace of a project whose namespace stays out of the release, as the
	// project manager applies it on every reconcile; nil for any other project.
	namespace *unstructured.Unstructured
	// namespaceOnce is the main namespace of such a project that the template renders with the
	// projects.deckhouse.io/unmanaged label, as the template makes it, set where an unmanaged object is
	// created (see createsUnmanaged): the project manager applies it once, and namespace then carries
	// only the keys of the module.
	namespaceOnce *unstructured.Unstructured
	// mainUnmanaged records that the template renders the main namespace with the
	// projects.deckhouse.io/unmanaged label, also where the render skips it.
	mainUnmanaged bool
	// applyOnce, when set, applies namespaceOnce from Run, which Helm calls before it records the
	// revision (see ApplyNamespace); ctx is the context of the release. onceErr is the error of the
	// apply, onceApplied that it went through.
	applyOnce   ApplyNamespace
	ctx         context.Context
	onceErr     error
	onceApplied bool
}

// outcomeNamespaceOnce is the namespace as the template makes it that is left for the caller to apply:
// none when the post-renderer applied it.
func (r *postRenderer) outcomeNamespaceOnce() *unstructured.Unstructured {
	if r.onceApplied {
		return nil
	}
	return r.namespaceOnce
}

func newPostRenderer(project *v1alpha3.Project, versions map[string]struct{}, logger logr.Logger, isFirstInstall bool) *postRenderer {
	return &postRenderer{
		project:        project,
		versions:       versions,
		logger:         logger.WithName("post-renderer"),
		isFirstInstall: isFirstInstall,
	}
}

// Run post renderer which will remove all namespaces except the project one
// or will add a project namespace if it does not exist in manifests
func (r *postRenderer) Run(renderedManifests *bytes.Buffer) (*bytes.Buffer, error) {
	// clear resources
	r.project.Status.Resources = make(map[string]map[string]v1alpha3.ResourceKind)

	// A schema-based template renders its objects natively; use them as the source of truth instead
	// of the (empty) chart output.
	source := renderedManifests.String()
	if r.manifests != "" {
		source = r.manifests
	}

	var core *unstructured.Unstructured
	builder := strings.Builder{}
	for _, manifest := range releaseutil.SplitManifests(source) {
		object := new(unstructured.Unstructured)
		if err := yaml.Unmarshal([]byte(manifest), object); err != nil {
			r.logger.Info("failed to unmarshal manifest", "project", r.project.Name, "manifest", manifest, "error", err.Error())
			return renderedManifests, err
		}

		// skip empty manifests
		if object.GetAPIVersion() == "" || object.GetKind() == "" {
			continue
		}

		if err := r.processObject(object, &core, &builder); err != nil {
			return renderedManifests, err
		}
	}

	buf := bytes.NewBuffer(nil)

	switch {
	case r.project.NamespaceOutsideRelease():
		// The main namespace of a project made for a namespace that already existed stays out of the
		// release: the project manager applies it itself (see ReleaseOutcome.Namespace).
		if err := r.mainNamespace(core); err != nil {
			return renderedManifests, err
		}
		if r.applyOnce != nil && r.namespaceOnce != nil {
			if err := r.applyOnce(r.ctx, r.namespaceOnce.DeepCopy()); err != nil {
				r.onceErr = err
				return renderedManifests, err
			}
			r.onceApplied = true
		}
	case core == nil:
		// ensure core namespace
		buf.WriteString("\n---\n" + string(r.newNamespace(r.project.Name)))
	default:
		data, err := yaml.Marshal(core.Object)
		if err != nil {
			return renderedManifests, fmt.Errorf("marshal core namespace: %w", err)
		}
		buf.WriteString("\n---\n" + string(data))
	}

	buf.WriteString(builder.String())
	buf.WriteString(r.frozen)

	return buf, nil
}

// processObject renders a single object into builder, applying the label injection and the
// namespace rules. List wrappers (kind: List) are expanded recursively because Helm flattens lists
// only after post-rendering: without this, a binding inside a List would escape the role check, and
// the items would keep the namespace they name and go without the project labels.
func (r *postRenderer) processObject(object *unstructured.Unstructured, core **unstructured.Unstructured, builder *strings.Builder) error {
	if object.IsList() {
		return object.EachListItem(func(item runtime.Object) error {
			nested, ok := item.(*unstructured.Unstructured)
			if !ok {
				return nil
			}
			return r.processObject(nested, core, builder)
		})
	}

	r.collectRoleRef(object)

	// skip resource that not present in the cluster
	if r.versions != nil {
		version := fmt.Sprintf("%s/%s", object.GetAPIVersion(), object.GetKind())
		if _, ok := r.versions[version]; !ok && (r.known == nil || !r.known(version)) {
			r.project.AddResource(object, false)
			r.logger.Info("the resource skipped during render project", "project", r.project.Name, "resource", object.GetName(), "version", version)
			return nil
		}
	}

	labels := object.GetLabels()
	if len(labels) == 0 {
		labels = make(map[string]string)
	}

	// check if resource should be excluded from management
	isUnmanaged := false
	if _, ok := labels[v1alpha3.ResourceLabelUnmanaged]; ok {
		isUnmanaged = true
		if object.GetKind() == "Namespace" && object.GetName() == r.project.Name {
			r.mainUnmanaged = true
		}
		// Include unmanaged resources only where they are created (see createsUnmanaged), so that
		// later upgrades do not update them. The main namespace of a project whose release holds it is the
		// exception: it stays in every revision as the template renders it. An upgrade that left it out
		// would put the bare namespace of newNamespace in its place, and Helm would take the unmanaged
		// label and the keep annotation off the live namespace and put heritage on it; an uninstall of such
		// a revision, by an older controller, deletes the namespace. The revisions before had it as the
		// template renders it, so the upgrade of an unchanged template changes nothing on it.
		mainInRelease := object.GetKind() == "Namespace" && object.GetName() == r.project.Name && !r.project.NamespaceOutsideRelease()
		if !mainInRelease && !r.createsUnmanaged(object) {
			r.logger.Info("the resource is unmanaged and will be skipped (not first install)", "project", r.project.Name, "resource", object.GetName(), "kind", object.GetKind())
			return nil
		}
		// Include the unmanaged resource but mark it to not be tracked
		r.logger.Info("the resource is unmanaged but will be created", "project", r.project.Name, "resource", object.GetName(), "kind", object.GetKind(), "firstInstall", r.isFirstInstall)
		// Add Helm resource-policy annotation to prevent deletion on release uninstall
		annotations := object.GetAnnotations()
		if len(annotations) == 0 {
			annotations = make(map[string]string)
		}
		annotations["helm.sh/resource-policy"] = "keep"
		object.SetAnnotations(annotations)
	}

	// inject multitenancy-manager labels
	// For unmanaged resources, only add project and template labels, not heritage
	// For other resources, skip heritage label if ResourceLabelSkipHeritage is set
	if !isUnmanaged {
		if _, skipHeritage := labels[v1alpha3.ResourceLabelSkipHeritage]; !skipHeritage {
			labels[v1alpha3.ResourceLabelHeritage] = v1alpha3.ResourceHeritageMultitenancy
		}
	}
	labels[v1alpha3.ResourceLabelProject] = r.project.Name
	labels[v1alpha3.ResourceLabelTemplate] = r.project.Spec.ProjectTemplateName

	object.SetLabels(labels)

	if object.GetKind() == "Namespace" {
		// skip other namespaces
		if object.GetName() == r.project.Name {
			// The native render writes the record of a structured template itself; the main
			// namespace of a Helm text gets it here.
			if r.manifests == "" {
				if err := recordTemplateLabels(object); err != nil {
					return err
				}
			}
			r.project.AddResource(object, true)
			*core = object
		}

		return nil
	}

	// Namespaced objects may target ANY namespace of the project (main + additional): schema-based
	// templates render NetworkPolicy/PodLoggingConfig once per project namespace. The render and this
	// post-renderer derive the project namespace set from the same project.Status.Namespaces, so every
	// rendered target is allowed here (no duplicates). An empty namespace defaults to main; a namespace
	// outside the project (e.g. authored by a legacy resourcesTemplate) is forced to main with a warning.
	switch ns := object.GetNamespace(); {
	case ns == "":
		object.SetNamespace(r.project.Name)
	case !r.isProjectNamespace(ns):
		r.warning = ErrNamespaceOverride
		object.SetNamespace(r.project.Name)
	}

	// Track resource in project status only if it's not unmanaged
	// Unmanaged resources are created once but not tracked/updated
	if _, isUnmanaged := labels[v1alpha3.ResourceLabelUnmanaged]; !isUnmanaged {
		r.project.AddResource(object, true)
	}

	data, err := yaml.Marshal(object.Object)
	if err != nil {
		return fmt.Errorf("marshal rendered object %s/%s: %w", object.GetKind(), object.GetName(), err)
	}
	builder.WriteString("\n---\n" + string(data))
	return nil
}

// collectRoleRef records the roleRef of a binding object (native RoleBinding/ClusterRoleBinding or
// a ProjectRoleBinding/ClusterProjectRoleBinding) so the controller can flag templates that grant
// disabled or otherwise forbidden roles.
func (r *postRenderer) collectRoleRef(object *unstructured.Unstructured) {
	var roleRef map[string]string
	switch object.GetKind() {
	case "RoleBinding", "ClusterRoleBinding":
		if !strings.HasPrefix(object.GetAPIVersion(), "rbac.authorization.k8s.io/") {
			return
		}
		roleRef, _, _ = unstructured.NestedStringMap(object.Object, "roleRef")
	case v1alpha3.ProjectRoleBindingKind, v1alpha3.ClusterProjectRoleBindingKind:
		if !strings.HasPrefix(object.GetAPIVersion(), "deckhouse.io/") {
			return
		}
		roleRef, _, _ = unstructured.NestedStringMap(object.Object, "spec", "roleRef")
	default:
		return
	}
	if roleRef == nil {
		return
	}
	r.referencedRoles = append(r.referencedRoles, BindingRoleRef{
		BindingKind: object.GetKind(),
		BindingName: object.GetName(),
		RoleKind:    roleRef["kind"],
		RoleName:    roleRef["name"],
	})
}

// recordTemplateLabels writes the template-labels record on the main namespace a Helm text rendered:
// the labels the text put on it, without the ones the module owns or GitOps tools track objects by,
// which is the set the native render records from namespaceMetadata.labels. The ProjectNamespace
// controller copies these labels to every additional namespace and creates none while the record is
// missing. A record the text wrote itself is replaced.
func recordTemplateLabels(namespace *unstructured.Unstructured) error {
	labels := map[string]string{}
	for key, value := range namespace.GetLabels() {
		if !naming.IsModuleOwnedLabel(key) && !naming.IsGitOpsTrackingLabel(key) {
			labels[key] = value
		}
	}
	// encoding/json sorts the keys, so the value is stable
	record, err := json.Marshal(labels)
	if err != nil {
		return fmt.Errorf("marshal template labels: %w", err)
	}

	annotations := namespace.GetAnnotations()
	if annotations == nil {
		annotations = map[string]string{}
	}
	annotations[naming.TemplateLabelsAnnotation] = string(record)
	namespace.SetAnnotations(annotations)
	return nil
}

// createsUnmanaged reports whether an unmanaged object is rendered. A first install renders every
// one. An upgrade that recreates a main namespace that is gone renders only the main namespace and
// the namespaced objects that land in it: they went with it. An unmanaged object in an additional
// namespace or a cluster-scoped one may still be there, changed by hand or stripped of its Helm
// ownership, and the upgrade would take it over and patch it back to the template, or fail on it and
// leave the main namespace missing. Any other upgrade renders none.
func (r *postRenderer) createsUnmanaged(object *unstructured.Unstructured) bool {
	if r.isFirstInstall {
		return true
	}
	if !r.restoreMainNamespace {
		return false
	}
	if object.GetKind() == "Namespace" {
		return object.GetName() == r.project.Name
	}
	if _, ok := r.clusterScoped[fmt.Sprintf("%s/%s", object.GetAPIVersion(), object.GetKind())]; ok {
		return false
	}
	// an empty namespace and one outside the project both end up in the main namespace below
	ns := object.GetNamespace()
	return ns == "" || ns == r.project.Name || !r.isProjectNamespace(ns)
}

// isProjectNamespace reports whether ns is the project's main namespace or one of its additional
// namespaces (from status.namespaces). Namespaced objects targeting such a namespace are kept as-is;
// anything else is forced to the main namespace.
func (r *postRenderer) isProjectNamespace(ns string) bool {
	if ns == r.project.Name {
		return true
	}
	for _, s := range r.project.Status.Namespaces {
		if s.Name == ns {
			return true
		}
	}
	return false
}

// mainNamespace sets the main namespace of the project for the project manager to apply, as the render
// made it, or as newNamespace makes it when the template has none. It carries the
// NamespaceLabelOutsideRelease label, which the admission policies read, and the keep annotation: the
// apply then never takes keep off, and a revision that holds the namespace again -- written by an older
// controller during a rollout -- cannot make an upgrade delete it. The namespace of a project made for an
// existing namespace is labelled as adopted.
//
// A main namespace that the template renders as unmanaged is applied in full only where an unmanaged
// object is created (namespaceOnce); every apply carries only the keys of the module, so that the
// labels and annotations of the template stay as they were created and are not taken off when a later
// render skips the namespace.
func (r *postRenderer) mainNamespace(core *unstructured.Unstructured) error {
	if r.mainUnmanaged {
		if core != nil {
			r.namespaceOnce = r.withModuleKeys(core.DeepCopy())
		}
		namespace := new(unstructured.Unstructured)
		namespace.SetAPIVersion("v1")
		namespace.SetKind("Namespace")
		namespace.SetName(r.project.Name)
		namespace.SetLabels(map[string]string{
			v1alpha3.ResourceLabelProject:  r.project.Name,
			v1alpha3.ResourceLabelTemplate: r.project.Spec.ProjectTemplateName,
		})
		r.namespace = r.withModuleKeys(namespace)
		return nil
	}

	namespace := core
	if namespace == nil {
		namespace = new(unstructured.Unstructured)
		if err := yaml.Unmarshal(r.newNamespace(r.project.Name), &namespace.Object); err != nil {
			return fmt.Errorf("build the main namespace: %w", err)
		}
	}
	r.namespace = r.withModuleKeys(namespace.DeepCopy())
	return nil
}

// withModuleKeys puts on the main namespace the keys of the module that every apply of it carries and
// drops the fields the API server sets, which an apply must not carry.
func (r *postRenderer) withModuleKeys(namespace *unstructured.Unstructured) *unstructured.Unstructured {
	labels := namespace.GetLabels()
	if labels == nil {
		labels = make(map[string]string, 2)
	}
	labels[v1alpha3.NamespaceLabelOutsideRelease] = "true"
	if r.project.Adopted() {
		labels[v1alpha3.NamespaceLabelAdopted] = "true"
	}
	namespace.SetLabels(labels)
	annotations := namespace.GetAnnotations()
	if annotations == nil {
		annotations = make(map[string]string, 1)
	}
	annotations[ResourcePolicy] = ResourcePolicyKeep
	namespace.SetAnnotations(annotations)
	unstructured.RemoveNestedField(namespace.Object, "metadata", "creationTimestamp")
	unstructured.RemoveNestedField(namespace.Object, "spec")
	unstructured.RemoveNestedField(namespace.Object, "status")
	return namespace
}

func (r *postRenderer) newNamespace(name string) []byte {
	obj := corev1.Namespace{
		TypeMeta: metav1.TypeMeta{
			APIVersion: "v1",
			Kind:       "Namespace",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:   name,
			Labels: map[string]string{},
			// nothing to inherit, and recorded all the same: see recordTemplateLabels
			Annotations: map[string]string{naming.TemplateLabelsAnnotation: "{}"},
		},
	}

	obj.Labels[v1alpha3.ResourceLabelHeritage] = v1alpha3.ResourceHeritageMultitenancy
	obj.Labels[v1alpha3.ResourceLabelProject] = r.project.Name
	obj.Labels[v1alpha3.ResourceLabelTemplate] = r.project.Spec.ProjectTemplateName

	data, _ := yaml.Marshal(obj) //nolint:errcheck // marshaling a static in-memory corev1.Namespace cannot fail
	return data
}
