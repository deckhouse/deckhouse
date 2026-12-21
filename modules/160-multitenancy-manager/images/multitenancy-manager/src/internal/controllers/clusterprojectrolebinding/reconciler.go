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

// Package clusterprojectrolebinding reconciles ClusterProjectRoleBinding objects by fanning out a
// service RoleBinding (d8:cprb:<name>) into every namespace of every non-virtual project.
package clusterprojectrolebinding

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/flowcontrol"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	ctrllog "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/metrics"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"controller/apis/deckhouse.io/v1alpha3"
	"controller/internal/namespaces"
	"controller/internal/rolebinding"
)

// Reconciler fans out service RoleBindings for ClusterProjectRoleBinding objects.
type Reconciler struct {
	reader client.Reader
	client.Client
	// Limiter paces the writes of one fan-out. A ClusterProjectRoleBinding spans every namespace of
	// every project, and an unpaced loop over thousands of them is a burst the API server has to
	// absorb from a single client. Nil means the default budget (fanOutQPS / fanOutBurst).
	Limiter flowcontrol.RateLimiter
}

const (
	// fanOutQPS and fanOutBurst are the write budget of one fan-out. Sized so that the fan-out of
	// two or three projects still completes within seconds (the e2e waits give it 60 s) while a
	// cluster with thousands of namespaces spreads its writes over minutes instead of a burst.
	fanOutQPS   = 20
	fanOutBurst = 40
)

// fanOutDuration is how long one ClusterProjectRoleBinding reconcile spent writing its RoleBindings.
var fanOutDuration = prometheus.NewHistogram(prometheus.HistogramOpts{
	Name:    "d8_multitenancy_cprb_fanout_duration_seconds",
	Help:    "Wall time of one ClusterProjectRoleBinding fan-out (RoleBinding upserts and prunes across the project namespaces).",
	Buckets: []float64{0.1, 0.5, 1, 2, 5, 10, 30, 60, 120, 300},
})

func init() {
	metrics.Registry.MustRegister(fanOutDuration)
}

// wait spends one token of the fan-out budget. SetupWithManager always installs a limiter, so a nil
// one means a Reconciler built by hand -- a unit test -- and those are not worth pacing.
func (r *Reconciler) wait(ctx context.Context) error {
	if r.Limiter == nil {
		return nil
	}
	return r.Limiter.Wait(ctx)
}

// Reconcile keeps the service RoleBindings of a single ClusterProjectRoleBinding in sync with the
// namespaces of all non-virtual projects.
func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := ctrllog.FromContext(ctx).WithValues("clusterprojectrolebinding", req.Name)

	cprb := &v1alpha3.ClusterProjectRoleBinding{}
	if err := r.Get(ctx, req.NamespacedName, cprb); err != nil {
		if k8serrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, fmt.Errorf("get ClusterProjectRoleBinding: %w", err)
	}

	if !cprb.DeletionTimestamp.IsZero() {
		if err := r.cleanup(ctx, cprb.Name); err != nil {
			return ctrl.Result{}, err
		}
		if controllerutil.ContainsFinalizer(cprb, v1alpha3.ClusterProjectRoleBindingFinalizer) {
			controllerutil.RemoveFinalizer(cprb, v1alpha3.ClusterProjectRoleBindingFinalizer)
			if err := r.Update(ctx, cprb); err != nil && !k8serrors.IsNotFound(err) {
				return ctrl.Result{}, fmt.Errorf("remove finalizer: %w", err)
			}
		}
		return ctrl.Result{}, nil
	}

	if !controllerutil.ContainsFinalizer(cprb, v1alpha3.ClusterProjectRoleBindingFinalizer) {
		controllerutil.AddFinalizer(cprb, v1alpha3.ClusterProjectRoleBindingFinalizer)
		if err := r.Update(ctx, cprb); err != nil {
			return ctrl.Result{}, fmt.Errorf("add finalizer: %w", err)
		}
	}

	// Defense in depth: the admission webhook already restricts roleRef, but never fan out a
	// forbidden role even if the webhook was bypassed or the role was disabled after binding.
	if !rolebinding.IsRoleAllowed(cprb.Spec.RoleRef.Name) {
		log.Info("roleRef is not allowed for project bindings, cleaning up", "roleRef", cprb.Spec.RoleRef.Name)
		if err := r.cleanup(ctx, cprb.Name); err != nil {
			return ctrl.Result{}, err
		}
		message := fmt.Sprintf("roleRef %q is not allowed for project bindings", cprb.Spec.RoleRef.Name)
		changed := false
		if cprb.Status.BoundProjects != 0 {
			cprb.Status.BoundProjects = 0
			changed = true
		}
		if v1alpha3.SetCondition(&cprb.Status.Conditions, v1alpha3.ClusterProjectRoleBindingConditionReady, corev1.ConditionFalse, message) {
			changed = true
		}
		if changed {
			if err := r.Status().Update(ctx, cprb); err != nil {
				return ctrl.Result{}, fmt.Errorf("update status: %w", err)
			}
		}
		return ctrl.Result{}, nil
	}

	projects := &v1alpha3.ProjectList{}
	if err := r.List(ctx, projects); err != nil {
		return ctrl.Result{}, fmt.Errorf("list projects: %w", err)
	}

	// target maps each namespace that must carry the binding to its owning project. A namespace a
	// project dropped in an edition where a project has only its main namespace is left out of it, even
	// while the status of the project, which catches up with the labels only at its next reconcile, still
	// lists it: its RoleBinding is only narrowed (below).
	dropped, err := namespaces.DroppedOfAnyProject(ctx, r.Client)
	if err != nil {
		return ctrl.Result{}, err
	}
	target := make(map[string]string, len(projects.Items))
	bound := make(map[string]struct{}, len(projects.Items))
	byProject := map[string]*v1alpha3.Project{}
	boundProjects := 0
	for i := range projects.Items {
		project := &projects.Items[i]
		if project.IsVirtual() {
			continue
		}
		if !project.DeletionTimestamp.IsZero() {
			continue
		}
		byProject[project.Name] = project
		boundProjects++
		bound[project.Name] = struct{}{}
		for _, ns := range rolebinding.ProjectNamespaceNames(project) {
			if _, ok := dropped[ns]; !ok {
				target[ns] = project.Name
			}
		}
	}

	// Fan out into every namespace, accumulating per-namespace errors so a single bad namespace
	// does not block the rest of the cluster (CPRB can span thousands of namespaces). A token is
	// taken for each namespace actually written to, so the burst a large cluster sees on a real
	// change is spread out while a resync that changes nothing costs no waiting at all -- the walk
	// is cheap, the writes are not, and this controller runs one reconcile at a time.
	started := time.Now()
	defer func() { fanOutDuration.Observe(time.Since(started).Seconds()) }()
	var errs []error
	var failed []string
	// failedProjects are the projects with a namespace the binding did not reach; boundProjects
	// counts only the projects the binding is applied to in every namespace.
	failedProjects := make(map[string]struct{})
	written := 0
	for ns, project := range target {
		// NamespaceLifecycle forbids only a create in a namespace that is being deleted. An update
		// or a delete of a RoleBinding that is already there still applies, which is how a subject
		// or a role is revoked while the namespace terminates. A create the API server refuses
		// because the namespace is terminating is not a failure of the binding.
		wrote, err := r.upsertRoleBinding(ctx, cprb, ns, byProject[project])
		if err != nil && k8serrors.HasStatusCause(err, corev1.NamespaceTerminatingCause) {
			log.V(1).Info("the namespace is terminating, so a refused RoleBinding write is ignored", "namespace", ns)
			continue
		}
		if err != nil {
			errs = append(errs, err)
			failed = append(failed, ns)
			failedProjects[project] = struct{}{}
			continue
		}
		if !wrote {
			continue
		}
		written++
		if err := r.wait(ctx); err != nil {
			return ctrl.Result{}, fmt.Errorf("fan-out rate limiter: %w", err)
		}
	}

	// A namespace a project dropped keeps its RoleBinding, which the fan-out neither creates nor widens
	// there, but a revocation reaches it: it is narrowed to the subjects the binding still names.
	for ns := range dropped {
		if err := rolebinding.NarrowServiceRoleBinding(ctx, r.Client, ns, rolebinding.CPRBServiceName(cprb.Name), cprb.Spec.RoleRef.Name, cprb.Spec.Subjects); err != nil {
			errs = append(errs, err)
			failed = append(failed, ns)
		}
	}

	// Nor is a RoleBinding pruned in a namespace labelled with a project the binding applies to that the
	// status does not list yet, as after a switch back to an edition with additional namespaces: the
	// fan-out updates it in place once the status lists the namespace, rather than making it anew.
	labelled, err := namespaces.LabelledBy(ctx, r.Client, bound)
	if err != nil {
		return ctrl.Result{}, err
	}
	pruned, pruneErr := r.pruneRoleBindings(ctx, cprb.Name, target, labelled)
	if pruneErr != nil {
		errs = append(errs, pruneErr)
	}

	// The status is written whatever the fan-out did: a namespace that refuses the binding -- one
	// that is missing -- must not leave every ClusterProjectRoleBinding of the cluster without its
	// status. A create refused because the namespace is terminating is not such a failure. Ready
	// says which namespaces failed, and the error below retries them.
	readyStatus, readyMessage := corev1.ConditionTrue, ""
	if len(errs) > 0 {
		readyStatus, readyMessage = corev1.ConditionFalse, rolebinding.FanOutFailureMessage(failed, pruneErr != nil)
	}

	// Write status only when it actually changed: an unconditional write would bump the condition
	// timestamps and re-enqueue this object through the For() watch, causing a reconcile hot-loop.
	boundProjects -= len(failedProjects)
	boundProjects32 := int32(min(boundProjects, 1<<31-1))
	changed := false
	if cprb.Status.ObservedGeneration != cprb.Generation {
		cprb.Status.ObservedGeneration = cprb.Generation
		changed = true
	}
	if cprb.Status.BoundProjects != boundProjects32 {
		cprb.Status.BoundProjects = boundProjects32
		changed = true
	}
	if v1alpha3.SetCondition(&cprb.Status.Conditions, v1alpha3.ClusterProjectRoleBindingConditionReady, readyStatus, readyMessage) {
		changed = true
	}
	if changed {
		if err := r.Status().Update(ctx, cprb); err != nil {
			errs = append(errs, fmt.Errorf("update status: %w", err))
		}
	}

	if len(errs) > 0 {
		return ctrl.Result{}, errors.Join(errs...)
	}

	// A pass that wrote and deleted no role binding and left the status as it was changed nothing; it
	// goes to the debug level so that resyncs do not fill the log.
	summary := log
	if written == 0 && pruned == 0 && !changed {
		summary = log.V(1)
	}
	summary.Info("the cluster project role binding reconciled",
		"namespaces", len(target), "projects", boundProjects, "written", written, "pruned", pruned)
	return ctrl.Result{}, nil
}

func (r *Reconciler) upsertRoleBinding(ctx context.Context, cprb *v1alpha3.ClusterProjectRoleBinding, ns string, project *v1alpha3.Project) (bool, error) {
	return rolebinding.UpsertServiceRoleBinding(ctx, r.Client, rolebinding.UpsertParams{
		Name:        rolebinding.CPRBServiceName(cprb.Name),
		Namespace:   ns,
		Project:     project.Name,
		Verify:      rolebinding.VerifyFanout(r.reader, cprb, project, ns),
		OwnerLabel:  v1alpha3.ResourceLabelOwnedByCPRB,
		OwnerName:   cprb.Name,
		RelatedWith: cprb.Name,
		Subjects:    cprb.Spec.Subjects,
		RoleRef:     cprb.Spec.RoleRef.Name,
	}, nil)
}

// pruneRoleBindings deletes the service RoleBindings of the binding in namespaces that are neither in
// target nor labelled with a project the binding applies to (namespaces.LabelledBy): a namespace a
// project dropped, whose RoleBinding the reconcile only narrows, or one the status does not list yet.
// A nil target, the cleanup of the binding, deletes every RoleBinding of it.
func (r *Reconciler) pruneRoleBindings(ctx context.Context, name string, target map[string]string, labelled map[string]struct{}) (int, error) {
	var keep map[string]struct{}
	if target != nil {
		keep = make(map[string]struct{}, len(target)+len(labelled))
		for ns := range labelled {
			keep[ns] = struct{}{}
		}
		for ns := range target {
			keep[ns] = struct{}{}
		}
	}
	return rolebinding.PruneServiceRoleBindings(ctx, r.Client, map[string]string{
		v1alpha3.ResourceLabelOwnedByCPRB: name,
	}, keep)
}

func (r *Reconciler) cleanup(ctx context.Context, name string) error {
	_, err := r.pruneRoleBindings(ctx, name, nil, nil)
	return err
}

// SetupWithManager wires the reconciler and its watches. The fan-out is sequential
// (MaxConcurrentReconciles: 1) because every reconcile walks the full project list.
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	r.reader = mgr.GetAPIReader()
	// Built here rather than lazily on first reconcile: a lazy initializer writes r.Limiter from the
	// reconcile goroutine, which is a data race the moment MaxConcurrentReconciles stops being 1.
	if r.Limiter == nil {
		r.Limiter = flowcontrol.NewTokenBucketRateLimiter(fanOutQPS, fanOutBurst)
	}

	enqueueAll := handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, _ client.Object) []reconcile.Request {
		list := &v1alpha3.ClusterProjectRoleBindingList{}
		if err := r.List(ctx, list); err != nil {
			ctrllog.FromContext(ctx).Error(err, "list ClusterProjectRoleBindings for project watch")
			return nil
		}
		reqs := make([]reconcile.Request, 0, len(list.Items))
		for i := range list.Items {
			reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Name: list.Items[i].Name}})
		}
		return reqs
	})

	enqueueByOwnedRoleBinding := handler.EnqueueRequestsFromMapFunc(func(_ context.Context, obj client.Object) []reconcile.Request {
		name, ok := obj.GetLabels()[v1alpha3.ResourceLabelOwnedByCPRB]
		if !ok {
			return nil
		}
		return []reconcile.Request{{NamespacedName: types.NamespacedName{Name: name}}}
	})

	return ctrl.NewControllerManagedBy(mgr).
		// Only spec changes (generation bumps) re-enqueue the CPRB itself; status writes must not,
		// or the reconcile loops on its own writes. The project watch is narrowed so that a project
		// status write only re-enqueues every CPRB when the namespace set actually changed.
		For(&v1alpha3.ClusterProjectRoleBinding{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		WithOptions(controller.Options{MaxConcurrentReconciles: 1}).
		Watches(&v1alpha3.Project{}, enqueueAll, builder.WithPredicates(rolebinding.ProjectFanoutPredicate())).
		Watches(&rbacv1.RoleBinding{}, enqueueByOwnedRoleBinding).
		Watches(&corev1.Namespace{}, enqueueAll, builder.WithPredicates(projectNamespaceCreated())).
		Named("cluster-project-role-binding").
		Complete(r)
}

// projectNamespaceCreated lets through the creation of a project namespace. A main namespace deleted
// and created again by the project reconcile leaves the namespace set of the project as it was, so
// the project watch does not see it, and a create into the namespace is refused while it terminates.
// Without this watch the RoleBindings would come back into the namespace only on some later reconcile.
func projectNamespaceCreated() predicate.Predicate {
	return predicate.Funcs{
		CreateFunc: func(e event.CreateEvent) bool {
			_, ok := e.Object.GetLabels()[v1alpha3.ResourceLabelProject]
			return ok
		},
		UpdateFunc:  func(event.UpdateEvent) bool { return false },
		DeleteFunc:  func(event.DeleteEvent) bool { return false },
		GenericFunc: func(event.GenericEvent) bool { return false },
	}
}
