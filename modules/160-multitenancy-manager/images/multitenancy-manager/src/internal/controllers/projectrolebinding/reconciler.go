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

// Package projectrolebinding reconciles ProjectRoleBinding objects by fanning out a service
// RoleBinding (d8:prb:<name>) into every namespace of the target project.
package projectrolebinding

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	ctrllog "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"controller/apis/deckhouse.io/v1alpha3"
	"controller/internal/namespaces"
	"controller/internal/rolebinding"
)

const (
	// subjectNamespaceIndex indexes a ProjectRoleBinding by the namespaces other than its own whose
	// ServiceAccounts its subjects name (see subjectNamespaces).
	subjectNamespaceIndex = ".spec.subjects.serviceAccountNamespaces"

	// reasonSubjectsLeftOut is the reason of the Warning event sent when the set of subjects the
	// fan-out leaves out changes.
	reasonSubjectsLeftOut = "SubjectsLeftOut"
)

// Reconciler fans out service RoleBindings for ProjectRoleBinding objects.
type Reconciler struct {
	reader client.Reader
	client.Client

	// Recorder reports the subjects the fan-out leaves out on the ProjectRoleBinding. Optional.
	Recorder record.EventRecorder
}

// Reconcile keeps the service RoleBindings of a single ProjectRoleBinding in sync with the
// namespaces of its project.
func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := ctrllog.FromContext(ctx).WithValues("projectrolebinding", req.NamespacedName.String())

	prb := &v1alpha3.ProjectRoleBinding{}
	if err := r.Get(ctx, req.NamespacedName, prb); err != nil {
		if k8serrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, fmt.Errorf("get ProjectRoleBinding: %w", err)
	}

	// The project's main namespace equals the project name, which equals the binding namespace.
	project := &v1alpha3.Project{}
	projectFound := true
	if err := r.Get(ctx, types.NamespacedName{Name: req.Namespace}, project); err != nil {
		if !k8serrors.IsNotFound(err) {
			return ctrl.Result{}, fmt.Errorf("get project: %w", err)
		}
		projectFound = false
	}

	// Cleanup path: the binding is being deleted, or its project is gone/terminating.
	if !prb.DeletionTimestamp.IsZero() || !projectFound || !project.DeletionTimestamp.IsZero() {
		if err := r.cleanup(ctx, prb.Name, req.Namespace); err != nil {
			return ctrl.Result{}, err
		}
		if controllerutil.ContainsFinalizer(prb, v1alpha3.ProjectRoleBindingFinalizer) {
			controllerutil.RemoveFinalizer(prb, v1alpha3.ProjectRoleBindingFinalizer)
			if err := r.Update(ctx, prb); err != nil && !k8serrors.IsNotFound(err) {
				return ctrl.Result{}, fmt.Errorf("remove finalizer: %w", err)
			}
		}
		return ctrl.Result{}, nil
	}

	if !controllerutil.ContainsFinalizer(prb, v1alpha3.ProjectRoleBindingFinalizer) {
		controllerutil.AddFinalizer(prb, v1alpha3.ProjectRoleBindingFinalizer)
		if err := r.Update(ctx, prb); err != nil {
			return ctrl.Result{}, fmt.Errorf("add finalizer: %w", err)
		}
	}

	// Defense in depth: the admission webhook already restricts roleRef, but never fan out a
	// forbidden role even if the webhook was bypassed or the role was disabled after binding.
	if !rolebinding.IsRoleAllowed(prb.Spec.RoleRef.Name) {
		log.Info("roleRef is not allowed for project bindings, cleaning up", "roleRef", prb.Spec.RoleRef.Name)
		if err := r.cleanup(ctx, prb.Name, prb.Namespace); err != nil {
			return ctrl.Result{}, err
		}
		message := fmt.Sprintf("roleRef %q is not allowed for project bindings", prb.Spec.RoleRef.Name)
		if v1alpha3.SetCondition(&prb.Status.Conditions, v1alpha3.ProjectRoleBindingConditionReady, corev1.ConditionFalse, message) {
			if err := r.Status().Update(ctx, prb); err != nil {
				return ctrl.Result{}, fmt.Errorf("update status: %w", err)
			}
		}
		return ctrl.Result{}, nil
	}

	// A namespace the project dropped in an edition where a project has only its main namespace is not
	// fanned out into, even while the status of the project, which catches up with the labels only at
	// its next reconcile, still lists it: its RoleBinding is only narrowed (below).
	dropped, err := namespaces.Dropped(ctx, r.Client, prb.Namespace)
	if err != nil {
		return ctrl.Result{}, err
	}
	target := slices.DeleteFunc(rolebinding.ProjectNamespaceNames(project), func(ns string) bool {
		_, ok := dropped[ns]
		return ok
	})
	related := fmt.Sprintf("%s/%s", prb.Namespace, prb.Name)

	// A ServiceAccount gets the rights only while its namespace is a namespace of the project, whatever
	// the webhook saw when the subject was added. The spec is left as it is, and a subject comes back
	// into the RoleBindings once its namespace is a namespace of the project again. The administrators
	// binding the controller writes carries the administrators the project names, whatever namespace
	// their ServiceAccounts are in.
	var administrators []v1alpha3.Administrator
	if rolebinding.IsAdministratorsBinding(prb.Name, prb.Labels[v1alpha3.ResourceLabelManagedBy]) {
		administrators = project.Spec.Administrators
	}
	subjects, leftOut, err := rolebinding.SplitProjectSubjects(ctx, r.Client, prb.Namespace, prb.Spec.Subjects, administrators)
	if err != nil {
		return ctrl.Result{}, err
	}

	// Fan out into every namespace, accumulating per-namespace errors so a single bad namespace
	// does not block the rest of the project (relevant at scale). With every subject left out the
	// RoleBindings stay, without subjects, so they grant nothing and need no other handling.
	var errs []error
	var failed []string
	for _, ns := range target {
		// NamespaceLifecycle forbids only a create in a namespace that is being deleted. An update
		// or a delete of a RoleBinding that is already there still applies, which is how a subject
		// or a role is revoked while the namespace terminates. A create the API server refuses
		// because the namespace is terminating is not a failure of the binding. A namespace made
		// again under the same name wakes the binding through its event (requestsForNamespace).
		err := r.upsertRoleBinding(ctx, prb, ns, related, subjects, project)
		if err != nil && k8serrors.HasStatusCause(err, corev1.NamespaceTerminatingCause) {
			log.V(1).Info("the namespace is terminating, so a refused RoleBinding write is ignored", "namespace", ns)
			continue
		}
		if err != nil {
			errs = append(errs, err)
			failed = append(failed, ns)
		}
	}

	// A namespace the project dropped keeps its RoleBinding, which the fan-out neither creates nor
	// widens there, but a revocation reaches it: it is narrowed to the subjects the binding still names,
	// its left-out ServiceAccounts included, as their namespaces did not stop being named.
	named := slices.Concat(subjects, leftOut)
	for ns := range dropped {
		if err := rolebinding.NarrowServiceRoleBinding(ctx, r.Client, ns, rolebinding.PRBServiceName(prb.Name), prb.Spec.RoleRef.Name, named); err != nil {
			errs = append(errs, err)
			failed = append(failed, ns)
		}
	}

	// Nor is a RoleBinding pruned in a namespace with the label of the project that the status does not
	// list yet, as after a switch back to an edition with additional namespaces: the fan-out updates it
	// in place once the status lists the namespace, rather than making it anew.
	labelled, err := namespaces.LabelledBy(ctx, r.Client, map[string]struct{}{prb.Namespace: {}})
	if err != nil {
		return ctrl.Result{}, err
	}
	pruneErr := r.pruneRoleBindings(ctx, prb.Name, prb.Namespace, target, labelled)
	if pruneErr != nil {
		errs = append(errs, pruneErr)
	}

	// The status is written whatever the fan-out did: a namespace of the project that refuses the
	// binding -- one that is missing -- must not leave the binding without its status. A create
	// refused because the namespace is terminating is not such a failure. Ready says which
	// namespaces failed, and the error below retries them.
	readyStatus, readyMessage := corev1.ConditionTrue, ""
	if len(errs) > 0 {
		readyStatus, readyMessage = corev1.ConditionFalse, rolebinding.FanOutFailureMessage(failed, pruneErr != nil)
	}

	// Write status only when it actually changed: an unconditional write would bump the condition
	// timestamps and re-enqueue this object through the For() watch, causing a reconcile hot-loop.
	changed := false
	if prb.Status.ObservedGeneration != prb.Generation {
		prb.Status.ObservedGeneration = prb.Generation
		changed = true
	}
	if v1alpha3.SetCondition(&prb.Status.Conditions, v1alpha3.ProjectRoleBindingConditionReady, readyStatus, readyMessage) {
		changed = true
	}
	bound, leftOutMessage := corev1.ConditionTrue, ""
	if len(leftOut) > 0 {
		bound, leftOutMessage = corev1.ConditionFalse, subjectsLeftOutMessage(leftOut)
	}
	leftOutChanged := v1alpha3.SetCondition(&prb.Status.Conditions, v1alpha3.ProjectRoleBindingConditionSubjectsBound, bound, leftOutMessage)
	if leftOutChanged {
		changed = true
	}
	if changed {
		if err := r.Status().Update(ctx, prb); err != nil {
			return ctrl.Result{}, errors.Join(append(errs, fmt.Errorf("update status: %w", err))...)
		}
	}

	// The event goes out once for each set of left-out subjects, after the status that records the set
	// is written, so a restart or a new leader does not send it again.
	if leftOutChanged && len(leftOut) > 0 && r.Recorder != nil {
		r.Recorder.Event(prb, corev1.EventTypeWarning, reasonSubjectsLeftOut, leftOutMessage)
	}

	if len(errs) > 0 {
		return ctrl.Result{}, errors.Join(errs...)
	}

	log.Info("the project role binding reconciled", "namespaces", len(target), "subjectsLeftOut", len(leftOut))
	return ctrl.Result{}, nil
}

// subjectsLeftOutMessage lists the subjects the fan-out leaves out, sorted, so that the message and
// with it the condition change only when the set does. It does not say which project a namespace
// belongs to now, as the readers of this binding may not be allowed to see that project.
func subjectsLeftOutMessage(leftOut []rbacv1.Subject) string {
	names := make([]string, 0, len(leftOut))
	for _, s := range leftOut {
		if s.Kind == rbacv1.ServiceAccountKind {
			names = append(names, fmt.Sprintf("%s %s/%s", s.Kind, s.Namespace, s.Name))
		} else {
			names = append(names, s.Kind+" "+s.Name)
		}
	}
	slices.Sort(names)
	return "The subjects are left out of the RoleBindings because their ServiceAccounts are not in a namespace of the project: " +
		strings.Join(slices.Compact(names), ", ")
}

func (r *Reconciler) upsertRoleBinding(ctx context.Context, prb *v1alpha3.ProjectRoleBinding, ns, related string, subjects []rbacv1.Subject, project *v1alpha3.Project) error {
	// The main-namespace RoleBinding is owned by the PRB (same namespace); cross-namespace
	// ownerReferences are not allowed, so additional namespaces rely on label-based cleanup.
	var setOwner func(*rbacv1.RoleBinding) error
	if ns == prb.Namespace {
		setOwner = func(rb *rbacv1.RoleBinding) error {
			return controllerutil.SetControllerReference(prb, rb, r.Scheme())
		}
	}
	_, err := rolebinding.UpsertServiceRoleBinding(ctx, r.Client, rolebinding.UpsertParams{
		Name:        rolebinding.PRBServiceName(prb.Name),
		Namespace:   ns,
		Project:     prb.Namespace,
		Verify:      rolebinding.VerifyFanout(r.reader, prb, project, ns),
		OwnerLabel:  v1alpha3.ResourceLabelOwnedByPRB,
		OwnerName:   prb.Name,
		RelatedWith: related,
		Subjects:    subjects,
		RoleRef:     prb.Spec.RoleRef.Name,
	}, setOwner)
	return err
}

// pruneRoleBindings deletes service RoleBindings of this PRB in namespaces that are neither in the
// target set nor labelled with the project (namespaces.LabelledBy): a namespace the project dropped,
// whose RoleBinding the reconcile only narrows, or one the status does not list yet. It is scoped to
// the project (PRB names are only unique within a project namespace), so it never touches bindings of
// an identically named PRB in another project. A nil target, the cleanup of the binding, deletes every
// RoleBinding of it.
func (r *Reconciler) pruneRoleBindings(ctx context.Context, name, project string, target []string, labelled map[string]struct{}) error {
	var keep map[string]struct{}
	if target != nil {
		keep = make(map[string]struct{}, len(target)+len(labelled))
		for ns := range labelled {
			keep[ns] = struct{}{}
		}
		for _, ns := range target {
			keep[ns] = struct{}{}
		}
	}
	_, err := rolebinding.PruneServiceRoleBindings(ctx, r.Client, map[string]string{
		v1alpha3.ResourceLabelOwnedByPRB: name,
		v1alpha3.ResourceLabelProject:    project,
	}, keep)
	return err
}

// cleanup removes every service RoleBinding fanned out by the named PRB within its project.
func (r *Reconciler) cleanup(ctx context.Context, name, project string) error {
	return r.pruneRoleBindings(ctx, name, project, nil, nil)
}

// SetupWithManager wires the reconciler and its watches.
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	r.reader = mgr.GetAPIReader()
	enqueueByProject := handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, obj client.Object) []reconcile.Request {
		return r.requestsForProject(ctx, obj.GetName())
	})

	enqueueByOwnedRoleBinding := handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, obj client.Object) []reconcile.Request {
		name, ok := obj.GetLabels()[v1alpha3.ResourceLabelOwnedByPRB]
		if !ok {
			return nil
		}
		related := obj.GetAnnotations()[v1alpha3.ResourceAnnotationRelatedWith]
		parts := strings.SplitN(related, "/", 2)
		if len(parts) != 2 {
			return nil
		}
		return []reconcile.Request{{NamespacedName: types.NamespacedName{Namespace: parts[0], Name: name}}}
	})

	// A namespace can come and go without a change to the binding or to its project, when a
	// ProjectNamespace is deleted or a namespace under the freed name is made for another project. The
	// index finds the bindings whose subjects name the ServiceAccounts of a namespace, so the change
	// reaches them. A namespace of a project deleted and made again under the same name leaves the
	// namespace list of the project as it was, so the project watch does not see it, and the create
	// into it was refused while it terminated: the event of the namespace reaches the bindings of its
	// project too. The setup has no context of its own, and the indexer uses it only to look up the
	// informer.
	if err := mgr.GetFieldIndexer().IndexField(context.Background(), &v1alpha3.ProjectRoleBinding{}, subjectNamespaceIndex, subjectNamespaces); err != nil {
		return fmt.Errorf("index ProjectRoleBindings by the namespaces of their subjects: %w", err)
	}

	return ctrl.NewControllerManagedBy(mgr).
		// Only spec changes (generation bumps) re-enqueue the PRB itself; status writes must not,
		// or the reconcile loops on its own writes. The owned-RoleBinding watch below still catches
		// external drift of the fanned-out bindings.
		For(&v1alpha3.ProjectRoleBinding{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Watches(&v1alpha3.Project{}, enqueueByProject, builder.WithPredicates(rolebinding.ProjectFanoutPredicate())).
		Watches(&rbacv1.RoleBinding{}, enqueueByOwnedRoleBinding).
		Watches(&corev1.Namespace{}, handler.EnqueueRequestsFromMapFunc(r.requestsForNamespace), builder.WithPredicates(membershipMayChange())).
		Named("project-role-binding").
		Complete(r)
}

// subjectNamespaces is the subjectNamespaceIndex of a ProjectRoleBinding. Its own namespace, the main
// namespace of the project, is left out, as its ServiceAccounts always get the rights.
func subjectNamespaces(obj client.Object) []string {
	prb, ok := obj.(*v1alpha3.ProjectRoleBinding)
	if !ok {
		return nil
	}
	return rolebinding.ServiceAccountNamespaces(prb.Spec.Subjects, prb.Namespace)
}

// requestsForProject enqueues the ProjectRoleBindings of the project, which are in its main namespace.
func (r *Reconciler) requestsForProject(ctx context.Context, project string) []reconcile.Request {
	list := &v1alpha3.ProjectRoleBindingList{}
	if err := r.List(ctx, list, client.InNamespace(project)); err != nil {
		ctrllog.FromContext(ctx).Error(err, "list ProjectRoleBindings for project watch", "project", project)
		return nil
	}
	reqs := make([]reconcile.Request, 0, len(list.Items))
	for i := range list.Items {
		reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: list.Items[i].Namespace, Name: list.Items[i].Name}})
	}
	return reqs
}

// requestsForNamespace enqueues the ProjectRoleBindings whose subjects name the ServiceAccounts of the
// namespace, and the ProjectRoleBindings of the project the namespace is labelled with.
func (r *Reconciler) requestsForNamespace(ctx context.Context, obj client.Object) []reconcile.Request {
	list := &v1alpha3.ProjectRoleBindingList{}
	if err := r.List(ctx, list, client.MatchingFields{subjectNamespaceIndex: obj.GetName()}); err != nil {
		ctrllog.FromContext(ctx).Error(err, "list ProjectRoleBindings for namespace watch", "namespace", obj.GetName())
		return nil
	}
	reqs := make([]reconcile.Request, 0, len(list.Items))
	for i := range list.Items {
		reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: list.Items[i].Namespace, Name: list.Items[i].Name}})
	}
	if project := obj.GetLabels()[v1alpha3.ResourceLabelProject]; project != "" {
		for _, req := range r.requestsForProject(ctx, project) {
			if !slices.Contains(reqs, req) {
				reqs = append(reqs, req)
			}
		}
	}
	return reqs
}

// membershipMayChange lets through the namespace events that can change whether the ServiceAccounts
// of the namespace get the rights of a binding, or whether a binding of its project can be written
// into it. The namespace appears or is gone, its project label changes, or its deletion starts.
// Create and delete events always pass. After a relist of the informer, a namespace deleted and made
// again under the same name comes as one update: the old object is deleting, the new one is not and
// has another UID. That update passes too, so a binding refused by the deleting namespace reaches
// the new one.
func membershipMayChange() predicate.Predicate {
	return predicate.Funcs{
		UpdateFunc: func(e event.UpdateEvent) bool {
			label := v1alpha3.ResourceLabelProject
			if e.ObjectOld.GetLabels()[label] != e.ObjectNew.GetLabels()[label] {
				return true
			}
			if e.ObjectOld.GetUID() != e.ObjectNew.GetUID() {
				return true
			}
			return e.ObjectOld.GetDeletionTimestamp().IsZero() != e.ObjectNew.GetDeletionTimestamp().IsZero()
		},
	}
}
