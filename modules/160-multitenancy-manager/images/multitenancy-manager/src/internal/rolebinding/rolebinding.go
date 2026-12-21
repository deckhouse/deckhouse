/*
Copyright 2026 Flant JSC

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

// Package rolebinding holds helpers shared by the ProjectRoleBinding and ClusterProjectRoleBinding
// reconcilers and webhooks.
package rolebinding

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	"controller/apis/deckhouse.io/v1alpha3"
)

const (
	// prbServicePrefix/cprbServicePrefix prefix the service RoleBindings fanned out by the
	// PRB/CPRB reconcilers.
	prbServicePrefix  = "d8:prb:"
	cprbServicePrefix = "d8:cprb:"

	// AnnotationDisabledForProjects, when "true" on a ClusterRole, forbids granting it directly via
	// a (Cluster)ProjectRoleBinding or a template-rendered binding. The role may still be aggregated
	// into a custom role.
	AnnotationDisabledForProjects = "rbac.deckhouse.io/disabled-for-direct-use-in-projects"

	// AnnotationDeprecatedReplacedBy names the role a deprecated one was replaced with; user-authz sets
	// it on its compat aliases, and the binding webhooks quote it in the refusal.
	AnnotationDeprecatedReplacedBy = "rbac.deckhouse.io/deprecated-replaced-by"

	// ControllerServiceAccount/DeckhouseServiceAccount are the privileged identities recognised
	// across the module (binding/project/template/protect webhooks and main wiring). They live here,
	// the lowest shared package, so the value is defined once and cannot drift between callers.
	ControllerServiceAccount = "system:serviceaccount:d8-multitenancy-manager:multitenancy-manager"
	DeckhouseServiceAccount  = "system:serviceaccount:d8-system:deckhouse"
)

// PRBServiceName returns the name of the service RoleBinding fanned out for a ProjectRoleBinding.
func PRBServiceName(name string) string {
	return prbServicePrefix + name
}

// CPRBServiceName returns the name of the service RoleBinding fanned out for a
// ClusterProjectRoleBinding.
func CPRBServiceName(name string) string {
	return cprbServicePrefix + name
}

// ProjectNamespaceNames returns the namespaces of the project. It always includes the main
// namespace (the project name) even before the status is populated.
func ProjectNamespaceNames(project *v1alpha3.Project) []string {
	if len(project.Status.Namespaces) == 0 {
		return []string{project.Name}
	}
	names := make([]string, 0, len(project.Status.Namespaces))
	hasMain := false
	for _, ns := range project.Status.Namespaces {
		names = append(names, ns.Name)
		if ns.Name == project.Name {
			hasMain = true
		}
	}
	if !hasMain {
		names = append(names, project.Name)
	}
	return names
}

// CopySubjects deep-copies a subjects slice.
func CopySubjects(in []rbacv1.Subject) []rbacv1.Subject {
	if in == nil {
		return nil
	}
	out := make([]rbacv1.Subject, len(in))
	copy(out, in)
	return out
}

// AllowedRolePrefixes lists the ClusterRole name prefixes that may be granted via PRB/CPRB.
var AllowedRolePrefixes = []string{
	"d8:project:",
	"d8:namespace:",
	"d8:project-capability:",
	"d8:namespace-capability:",
	"d8:custom:",
}

// IsRoleAllowed reports whether a ClusterRole name may be granted via a (Cluster)ProjectRoleBinding.
func IsRoleAllowed(name string) bool {
	for _, prefix := range AllowedRolePrefixes {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

// UpsertParams describes a single service RoleBinding fanned out by a (Cluster)ProjectRoleBinding.
type UpsertParams struct {
	// Verify checks the live source and both ends of the project link on writes.
	Verify *FanoutGuard
	// Name is the service RoleBinding name (PRBServiceName/CPRBServiceName).
	Name string
	// Namespace is the target namespace.
	Namespace string
	// Project labels the binding with its owning project.
	Project string
	// OwnerLabel is the owned-by label key (ResourceLabelOwnedByPRB/ResourceLabelOwnedByCPRB).
	OwnerLabel string
	// OwnerName is the name of the source (Cluster)ProjectRoleBinding.
	OwnerName string
	// RelatedWith is the value of the related-with annotation linking back to the source binding.
	RelatedWith string
	// Subjects are copied into the service RoleBinding.
	Subjects []rbacv1.Subject
	// RoleRef is the granted ClusterRole name.
	RoleRef string
}

// UpsertServiceRoleBinding creates or updates the service RoleBinding described by params, and
// reports whether the API server was actually written to -- the fan-out paces itself by that, not by
// the number of namespaces it walks. roleRef is
// immutable in the Kubernetes API, so a change of role recreates the binding; updates keep the identity of the child being reconciled. setOwner, when non-nil, installs a
// controller owner reference and is only valid for a same-namespace owner — cross-namespace owner
// references are not allowed, so additional namespaces rely on label-based cleanup.
func UpsertServiceRoleBinding(ctx context.Context, c client.Client, params UpsertParams, setOwner func(*rbacv1.RoleBinding) error) (bool, error) {
	apply := func(rb *rbacv1.RoleBinding) error {
		if rb.Labels == nil {
			rb.Labels = map[string]string{}
		}
		rb.Labels[v1alpha3.ResourceLabelHeritage] = v1alpha3.ResourceHeritageMultitenancy
		rb.Labels[v1alpha3.ResourceLabelProject] = params.Project
		rb.Labels[params.OwnerLabel] = params.OwnerName
		if rb.Annotations == nil {
			rb.Annotations = map[string]string{}
		}
		rb.Annotations[v1alpha3.ResourceAnnotationRelatedWith] = params.RelatedWith
		rb.Subjects = CopySubjects(params.Subjects)
		rb.RoleRef = rbacv1.RoleRef{
			APIGroup: rbacv1.GroupName,
			Kind:     "ClusterRole",
			Name:     params.RoleRef,
		}
		if setOwner != nil {
			return setOwner(rb)
		}
		return nil
	}

	rb := &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: params.Name, Namespace: params.Namespace}}
	exists := true
	if err := c.Get(ctx, client.ObjectKeyFromObject(rb), rb); err != nil {
		if !k8serrors.IsNotFound(err) {
			return false, fmt.Errorf("read service RoleBinding: %w", err)
		}
		exists = false
	}
	before := rb.DeepCopy()
	if err := apply(rb); err != nil {
		return false, err
	}
	if exists && equality.Semantic.DeepEqual(before, rb) {
		return false, nil
	}
	if params.Verify != nil {
		if exists && (before.Labels[params.OwnerLabel] != params.OwnerName || before.Labels[v1alpha3.ResourceLabelProject] != params.Project || before.Labels[v1alpha3.ResourceLabelHeritage] != v1alpha3.ResourceHeritageMultitenancy) {
			return false, fmt.Errorf("service RoleBinding %s/%s has a different owner", params.Namespace, params.Name)
		}
		if err := params.Verify.check(ctx, rb); err != nil {
			if exists && k8serrors.HasStatusCause(err, corev1.NamespaceTerminatingCause) {
				// A namespace can stay Terminating indefinitely. Revoke on the
				// verified child without adding users or replacing its role.
				return narrowBinding(ctx, c, before, params.RoleRef, params.Subjects)
			}
			return false, err
		}
	}
	if exists && before.RoleRef.Name != params.RoleRef {
		if err := c.Delete(ctx, before, client.Preconditions{UID: &before.UID, ResourceVersion: &before.ResourceVersion}); err != nil {
			return false, fmt.Errorf("replace service RoleBinding: %w", err)
		}
		exists = false
		rb = &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: params.Name, Namespace: params.Namespace}}
		if err := apply(rb); err != nil {
			return false, err
		}
	}
	if !exists {
		// Kubernetes cannot condition CREATE on the UID of a parent. Reserve
		// the child with no subjects. An old reconcile can never grant access
		// in a replacement namespace by winning a race on the child name.
		rb.Subjects = nil
		if err := c.Create(ctx, rb); err != nil {
			return false, fmt.Errorf("reserve RoleBinding %s/%s: %w", params.Namespace, params.Name, err)
		}
		if len(params.Subjects) == 0 {
			return true, nil
		}
		if params.Verify != nil {
			if err := params.Verify.check(ctx, rb); err != nil {
				if errors.Is(err, errBindingReplaced) {
					return true, err
				}
				if delErr := c.Delete(ctx, rb, client.Preconditions{UID: &rb.UID, ResourceVersion: &rb.ResourceVersion}); delErr != nil && !k8serrors.IsNotFound(delErr) {
					return true, fmt.Errorf("release empty reservation: %w", delErr)
				}
				return true, err
			}
		}
		before = rb.DeepCopy()
		rb.Subjects = CopySubjects(params.Subjects)
	}
	// The UPDATE carries the UID and resourceVersion of that exact child.
	updateErr := c.Update(ctx, rb)
	if updateErr != nil {
		updateErr = fmt.Errorf("update RoleBinding %s/%s: %w", params.Namespace, params.Name, updateErr)
	}
	if params.Verify == nil || len(rb.Subjects) == 0 || k8serrors.IsConflict(updateErr) ||
		k8serrors.IsInvalid(updateErr) || k8serrors.IsForbidden(updateErr) || k8serrors.IsNotFound(updateErr) {
		return updateErr == nil, updateErr
	}
	return updateErr == nil, errors.Join(updateErr, params.Verify.confirm(ctx, c, before, rb, updateErr != nil))
}

// NarrowServiceRoleBinding narrows the service RoleBinding of a namespace the project dropped
// (namespaces.Dropped), which the controller neither creates nor widens: it keeps only the subjects
// the binding still names, and deletes the RoleBinding once none is left or the binding names another
// role, as the role of a RoleBinding cannot change. A revocation thus reaches the namespace, while
// the rights the binding still grants stay there as they were. Subjects are compared by kind,
// namespace and name, as the API server fills in the API group of a stored subject.
func NarrowServiceRoleBinding(ctx context.Context, c client.Client, namespace, name, roleRef string, subjects []rbacv1.Subject) error {
	rb := &rbacv1.RoleBinding{}
	switch err := c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, rb); {
	case k8serrors.IsNotFound(err):
		return nil
	case err != nil:
		return fmt.Errorf("get RoleBinding %s/%s: %w", namespace, name, err)
	}

	_, err := narrowBinding(ctx, c, rb, roleRef, subjects)
	return err
}

func narrowBinding(ctx context.Context, c client.Client, rb *rbacv1.RoleBinding, roleRef string, subjects []rbacv1.Subject) (bool, error) {
	namespace, name := rb.Namespace, rb.Name
	kept := intersectSubjects(rb.Subjects, subjects)

	if rb.RoleRef.Name != roleRef || len(kept) == 0 {
		if err := c.Delete(ctx, rb, client.Preconditions{UID: &rb.UID, ResourceVersion: &rb.ResourceVersion}); err != nil && !k8serrors.IsNotFound(err) {
			return false, fmt.Errorf("delete RoleBinding %s/%s: %w", namespace, name, err)
		}
		return true, nil
	}
	if len(kept) == len(rb.Subjects) {
		return false, nil
	}
	patch := client.MergeFromWithOptions(rb.DeepCopy(), client.MergeFromWithOptimisticLock{})
	rb.Subjects = kept
	if err := c.Patch(ctx, rb, patch); err != nil {
		return false, fmt.Errorf("narrow RoleBinding %s/%s: %w", namespace, name, err)
	}
	return true, nil
}

func intersectSubjects(current, subjects []rbacv1.Subject) []rbacv1.Subject {
	named := make(map[subjectKey]struct{}, len(subjects))
	for _, s := range subjects {
		named[keyOf(s)] = struct{}{}
	}
	return slices.DeleteFunc(CopySubjects(current), func(s rbacv1.Subject) bool {
		_, ok := named[keyOf(s)]
		return !ok
	})
}

// subjectKey identifies a subject of a RoleBinding.
type subjectKey struct {
	kind, namespace, name string
}

func keyOf(s rbacv1.Subject) subjectKey {
	return subjectKey{kind: s.Kind, namespace: s.Namespace, name: s.Name}
}

// PruneServiceRoleBindings deletes the service RoleBindings matching selector whose namespace is not
// in keep, and returns how many it deleted. A nil keep deletes every match, which is what cleanup needs.
func PruneServiceRoleBindings(ctx context.Context, c client.Client, selector map[string]string, keep map[string]struct{}) (int, error) {
	list := &rbacv1.RoleBindingList{}
	if err := c.List(ctx, list, client.MatchingLabels(selector)); err != nil {
		return 0, fmt.Errorf("list service RoleBindings: %w", err)
	}
	pruned := 0
	for i := range list.Items {
		if _, ok := keep[list.Items[i].Namespace]; ok {
			continue
		}
		err := c.Delete(ctx, &list.Items[i], client.Preconditions{UID: &list.Items[i].UID, ResourceVersion: &list.Items[i].ResourceVersion})
		switch {
		case k8serrors.IsNotFound(err):
		case err != nil:
			return pruned, fmt.Errorf("delete stale RoleBinding %s/%s: %w", list.Items[i].Namespace, list.Items[i].Name, err)
		default:
			pruned++
		}
	}
	return pruned, nil
}

// NamespaceSet returns the namespaces of the project as a set, for membership tests and pruning.
func NamespaceSet(project *v1alpha3.Project) map[string]struct{} {
	names := ProjectNamespaceNames(project)
	set := make(map[string]struct{}, len(names))
	for _, ns := range names {
		set[ns] = struct{}{}
	}
	return set
}

// ProjectFanoutChanged reports whether a Project update is relevant to the PRB/CPRB fan-out: only a
// change to the project's namespace set, whether it is virtual, or its deletion state can add or
// remove a service RoleBinding. Frequent status writes (conditions, usage, observedGeneration) are
// ignored so they no longer re-enqueue every binding on every project status write.
func ProjectFanoutChanged(oldProject, newProject *v1alpha3.Project) bool {
	if oldProject.IsVirtual() != newProject.IsVirtual() {
		return true
	}
	if oldProject.DeletionTimestamp.IsZero() != newProject.DeletionTimestamp.IsZero() {
		return true
	}
	oldNames := ProjectNamespaceNames(oldProject)
	newNames := ProjectNamespaceNames(newProject)
	slices.Sort(oldNames)
	slices.Sort(newNames)
	return !slices.Equal(oldNames, newNames)
}

// ProjectFanoutPredicate filters Project watch events feeding the PRB/CPRB fan-out so that only
// changes which can add or remove a service RoleBinding (see ProjectFanoutChanged) re-enqueue the
// bindings; create and delete events always pass.
func ProjectFanoutPredicate() predicate.Predicate {
	return predicate.Funcs{
		UpdateFunc: func(e event.UpdateEvent) bool {
			oldProject, ok := e.ObjectOld.(*v1alpha3.Project)
			if !ok {
				return true
			}
			newProject, ok := e.ObjectNew.(*v1alpha3.Project)
			if !ok {
				return true
			}
			return ProjectFanoutChanged(oldProject, newProject)
		},
	}
}

// MaxFailedNamespacesInMessage caps the namespaces the Ready condition names, so that a fan-out failing
// across a large cluster does not write an unbounded condition message.
const MaxFailedNamespacesInMessage = 10

// FanOutFailureMessage is the message of the Ready=False condition of a ProjectRoleBinding or a
// ClusterProjectRoleBinding after a fan-out that failed in the given namespaces, or in the prune of stale RoleBindings. It names the namespaces in a stable order,
// and only them: the error texts vary between reconciles and would rewrite the status every retry.
func FanOutFailureMessage(failed []string, pruneFailed bool) string {
	var parts []string
	if len(failed) > 0 {
		names := slices.Sorted(slices.Values(failed))
		if len(names) > MaxFailedNamespacesInMessage {
			names = names[:MaxFailedNamespacesInMessage]
		}
		part := fmt.Sprintf("the RoleBinding could not be written in %d namespace(s): %s", len(failed), strings.Join(names, ", "))
		if len(failed) > len(names) {
			part += fmt.Sprintf(" and %d more", len(failed)-len(names))
		}
		parts = append(parts, part)
	}
	if pruneFailed {
		parts = append(parts, "stale RoleBindings could not be deleted")
	}
	return strings.Join(parts, "; ")
}
