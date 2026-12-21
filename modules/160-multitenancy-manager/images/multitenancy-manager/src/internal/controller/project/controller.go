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

package project

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	netv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/util/retry"
	"k8s.io/client-go/util/workqueue"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/priorityqueue"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	grants "controller/api/v1alpha2"
	"controller/apis/deckhouse.io/v1alpha1"
	"controller/apis/deckhouse.io/v1alpha2"
	"controller/apis/deckhouse.io/v1alpha3"
	"controller/internal/helm"
	"controller/internal/impersonate"
	projectmanager "controller/internal/manager/project"
	"controller/internal/naming"
	"controller/internal/rolebinding"
	"controller/internal/startup"
)

const controllerName = "d8-project-controller"

func Register(runtimeManager manager.Manager, helmClient *helm.Client, logger logr.Logger, migration *startup.Migration, workers int, gate *startup.ManagementGate) error {
	// spec.manifests of a template is applied as the user of the project, not as the controller
	manifestsClients := impersonate.NewClients(runtimeManager.GetConfig(), runtimeManager.GetScheme(), runtimeManager.GetRESTMapper())
	wc, err := client.NewWithWatch(runtimeManager.GetConfig(), client.Options{Scheme: runtimeManager.GetScheme(), HTTPClient: runtimeManager.GetHTTPClient(), Mapper: runtimeManager.GetRESTMapper()})
	if err != nil {
		return fmt.Errorf("create release inventory client: %w", err)
	}
	inventory := projectmanager.NewRevisionIndex(wc, gate.Pod, logger)
	if err := runtimeManager.Add(inventory); err != nil {
		return fmt.Errorf("add release inventory: %w", err)
	}
	r := &reconciler{
		init:   new(sync.WaitGroup),
		logger: logger.WithName(controllerName),
		client: runtimeManager.GetClient(),
		manager: projectmanager.New(runtimeManager.GetClient(), helmClient, logger,
			projectmanager.WithRevisionIndex(inventory), projectmanager.WithManagementGate(gate), projectmanager.WithManifestsClients(manifestsClients), projectmanager.WithAPIReader(runtimeManager.GetAPIReader()),
			projectmanager.WithEventRecorder(runtimeManager.GetEventRecorderFor(controllerName))), //nolint:staticcheck // Keep the existing core/v1 event stream.
	}

	r.init.Add(1)

	// init project manager, it has to ensure default templates
	if err := runtimeManager.Add(manager.RunnableFunc(func(ctx context.Context) error {
		return retry.OnError(
			wait.Backoff{
				Steps:    10,
				Duration: 100 * time.Millisecond,
				Factor:   2.0,
				Jitter:   0.1,
			},
			func(e error) bool {
				logger.Info("failed to init project manager - try to retry", "error", e.Error())
				return true
			},
			func() error {
				return r.manager.Init(ctx, runtimeManager.GetWebhookServer().StartedChecker(), r.init, migration)
			},
		)
	})); err != nil {
		return fmt.Errorf("init project manager: %w", err)
	}

	projectController, err := controller.New(controllerName, runtimeManager, controller.Options{Reconciler: r})
	if err != nil {
		return fmt.Errorf("create project controller: %w", err)
	}

	r.logger.Info("initialize project controller")
	return ctrl.NewControllerManagedBy(runtimeManager).
		// the name the builder gave the controller from For(&v1alpha3.Project{}), kept for its metrics
		Named("project").
		WithOptions(projectControllerOptions(workers)).
		// a project that has never reconciled, and one whose release an operation left pending or failed,
		// goes before the upgrades of the others
		Watches(&v1alpha3.Project{}, newProjectEventHandler(runtimeManager.GetAPIReader(), r.logger),
			builder.WithPredicates(projectPredicate(logger))).
		Watches(&corev1.Namespace{}, namespaceEventHandler(),
			builder.WithPredicates(namespaceWatchPredicate{})).
		// a template that appears or whose spec changes wakes the projects that have not reconciled to it
		Watches(&v1alpha2.ProjectTemplate{}, templateProjectsHandler(runtimeManager.GetClient()),
			builder.WithPredicates(templateChangePredicate{})).
		Watches(&grants.ClusterResourceGrantPolicy{}, accessChangeHandler(runtimeManager.GetClient()), builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Watches(&netv1.NetworkPolicy{}, accessChangeHandler(runtimeManager.GetClient()), builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		// the handover of a Helm text release waits for d8-project-quota of the main namespace; the
		// ones of the other namespaces move with every object created there and wake only the
		// ProjectQuotaStatus, whose status the project mirrors
		Watches(&corev1.ResourceQuota{}, mainNamespaceQuotaHandler()).
		Watches(&v1alpha1.ProjectQuotaStatus{}, projectQuotaStatusHandler()).
		// a handover of a Helm text release waits for the administrators binding to be Ready, and the
		// manifests of a template wait for the binding of the user they are applied as
		Watches(&v1alpha3.ProjectRoleBinding{}, standardFieldHandler(v1alpha3.ProjectAdministratorsBinding, v1alpha3.ProjectManifestsBinding)).
		// the objects that the manifests put into a namespace they make wait for the binding of their
		// user to reach it, which its Ready condition does not tell, as the fan-out into a namespace
		// that appears does not change the generation of the binding
		Watches(&rbacv1.RoleBinding{}, standardFieldHandler(manifestsFanOutName), builder.WithPredicates(manifestsFanOutCreated())).
		Complete(projectController)
}

// projectPredicate passes the events of a project that the controller reconciles it on. A creation
// passes, the listing of a start or of a change of leader among them: every project reconciles then, and
// its release is upgraded where its hash is not the one the controller renders now, a release of an older
// controller included. A start writes nothing into the projects to get there.
func projectPredicate(logger logr.Logger) predicate.Predicate {
	return predicate.Or(
		predicate.AnnotationChangedPredicate{},
		predicate.GenerationChangedPredicate{},
		customPredicate[client.Object]{logger: logger},
		predicate.Funcs{UpdateFunc: ownLabelsDrifted},
	)
}

// templateProjectsHandler enqueues the projects of a template whose status.templateGeneration is not the
// generation of the template: the ones that have not reconciled to its current spec. It reads the
// projects from the cache and writes nothing, so a start or a change of leader, which sees every template
// as created, costs no write; the projects reconcile there from their own listing in any case.
//
// The projects go at handler.LowPriority, as the listing of a start does: a template that many projects
// use wakes a wave of upgrades, and a change a user makes to a project, at the priority of a change, goes
// before it rather than wait for the whole wave.
func templateProjectsHandler(reader client.Reader) handler.EventHandler {
	return templateWaveHandler{reader: reader}
}

type templateWaveHandler struct {
	reader client.Reader
}

func (h templateWaveHandler) Create(ctx context.Context, e event.CreateEvent, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
	h.enqueue(ctx, e.Object, q)
}

func (h templateWaveHandler) Update(ctx context.Context, e event.UpdateEvent, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
	h.enqueue(ctx, e.ObjectNew, q)
}

func (templateWaveHandler) Delete(context.Context, event.DeleteEvent, workqueue.TypedRateLimitingInterface[reconcile.Request]) {
}

func (templateWaveHandler) Generic(context.Context, event.GenericEvent, workqueue.TypedRateLimitingInterface[reconcile.Request]) {
}

// enqueue adds the projects of the template that have not reconciled to its generation, at
// handler.LowPriority where the queue has priorities.
func (h templateWaveHandler) enqueue(ctx context.Context, template client.Object, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
	priorityQueue, prioritized := q.(priorityqueue.PriorityQueue[reconcile.Request])
	for _, request := range staleTemplateProjects(ctx, h.reader, template) {
		if prioritized {
			priorityQueue.AddWithOpts(priorityqueue.AddOpts{Priority: ptr.To(handler.LowPriority)}, request)
			continue
		}
		q.Add(request)
	}
}

// staleTemplateProjects lists the projects of the template, by their template label, that have not
// reconciled to its generation.
func staleTemplateProjects(ctx context.Context, reader client.Reader, template client.Object) []reconcile.Request {
	projects := new(v1alpha3.ProjectList)
	if err := reader.List(ctx, projects, client.MatchingLabels{v1alpha3.ResourceLabelTemplate: template.GetName()}); err != nil {
		return nil
	}
	var requests []reconcile.Request
	for i := range projects.Items {
		project := &projects.Items[i]
		if project.Status.TemplateGeneration == template.GetGeneration() {
			continue
		}
		requests = append(requests, reconcile.Request{NamespacedName: client.ObjectKey{Name: project.Name}})
	}
	return requests
}

// templateChangePredicate passes a template that appears and one whose spec changed (its generation).
type templateChangePredicate struct {
	predicate.Funcs
}

func (templateChangePredicate) Create(event.CreateEvent) bool { return true }

func (templateChangePredicate) Update(e event.UpdateEvent) bool {
	return e.ObjectOld != nil && e.ObjectNew != nil && e.ObjectOld.GetGeneration() != e.ObjectNew.GetGeneration()
}

func (templateChangePredicate) Delete(event.DeleteEvent) bool { return false }

func (templateChangePredicate) Generic(event.GenericEvent) bool { return false }

// manifestsFanOutName is the name of the RoleBinding that the d8-manifests ProjectRoleBinding fans
// out into every namespace of the project.
var manifestsFanOutName = rolebinding.PRBServiceName(v1alpha3.ProjectManifestsBinding)

// manifestsFanOutCreated lets through the creation of a fanned-out RoleBinding of the d8-manifests
// binding only: that is what the objects of a new namespace wait for, and the other events of the
// RoleBindings of the cluster are not the project's business.
func manifestsFanOutCreated() predicate.Predicate {
	return predicate.Funcs{
		CreateFunc:  func(e event.CreateEvent) bool { return e.Object.GetName() == manifestsFanOutName },
		UpdateFunc:  func(event.UpdateEvent) bool { return false },
		DeleteFunc:  func(event.DeleteEvent) bool { return false },
		GenericFunc: func(event.GenericEvent) bool { return false },
	}
}

// mainNamespaceQuotaHandler wakes the project of the d8-project-quota ResourceQuota of its main
// namespace.
func mainNamespaceQuotaHandler() handler.EventHandler {
	return quotaHandler(func(_ context.Context, object client.Object) []reconcile.Request {
		return mainNamespaceQuotaRequests(object)
	})
}

func projectQuotaStatusHandler() handler.EventHandler {
	return quotaHandler(func(_ context.Context, object client.Object) []reconcile.Request {
		return []reconcile.Request{{NamespacedName: client.ObjectKey{Name: object.GetName()}}}
	})
}

// mainNamespaceQuotaRequests is the request for the project of a d8-project-quota in its main
// namespace, and nothing for any other object.
func mainNamespaceQuotaRequests(object client.Object) []reconcile.Request {
	requests := standardFieldRequests(object, v1alpha3.ProjectQuotaName)
	if len(requests) == 0 || requests[0].Name != object.GetNamespace() {
		return nil
	}
	return requests
}

// standardFieldHandler wakes the project of a controller-managed object of one of the given names.
func standardFieldHandler(names ...string) handler.EventHandler {
	return handler.EnqueueRequestsFromMapFunc(func(_ context.Context, object client.Object) []reconcile.Request {
		return standardFieldRequests(object, names...)
	})
}

// standardFieldRequests is the request for the project an object of one of the given names belongs to
// by its project label, and nothing for any other object.
func standardFieldRequests(object client.Object, names ...string) []reconcile.Request {
	if !slices.Contains(names, object.GetName()) {
		return nil
	}
	project := object.GetLabels()[v1alpha3.ResourceLabelProject]
	if project == "" {
		return nil
	}
	return []reconcile.Request{{NamespacedName: client.ObjectKey{Name: project}}}
}

// namespaceEventHandler is the handler of the namespace events of the project controller. The listing of a
// start, and a resync, put the projects at handler.LowPriority as the listing of the projects does, and a
// change of a namespace at 0. The handler adds by Add, which a priority queue takes at 0: every namespace of
// the listing raised its project to 0, so the projects of the listing had no priority below a change, and a
// project changed during the upgrades of a start waited for its turn in the order of the listing.
func namespaceEventHandler() handler.EventHandler {
	return handler.WithLowPriorityWhenUnchanged[client.Object, reconcile.Request](namespaceProjectHandler{})
}

// namespaceProjectHandler wakes the owning real project and the virtual project
// that inventories unowned namespaces. Update maps both the old and the new
// object: after adopt the new ns is owned, so only the old side still names
// virtual default/deckhouse.
type namespaceProjectHandler struct{}

var _ handler.EventHandler = namespaceProjectHandler{}

func (namespaceProjectHandler) Create(_ context.Context, e event.CreateEvent, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
	enqueueNamespaceProjects(q, e.Object)
}

func (namespaceProjectHandler) Update(_ context.Context, e event.UpdateEvent, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
	enqueueNamespaceProjects(q, e.ObjectOld, e.ObjectNew)
}

func (namespaceProjectHandler) Delete(_ context.Context, e event.DeleteEvent, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
	enqueueNamespaceProjects(q, e.Object)
}

func (namespaceProjectHandler) Generic(_ context.Context, e event.GenericEvent, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
	enqueueNamespaceProjects(q, e.Object)
}

func enqueueNamespaceProjects(q workqueue.TypedRateLimitingInterface[reconcile.Request], objects ...client.Object) {
	for _, req := range namespaceProjectRequests(objects...) {
		q.Add(req)
	}
}

func namespaceProjectRequests(objects ...client.Object) []reconcile.Request {
	seen := make(map[string]struct{})
	var reqs []reconcile.Request
	for _, object := range objects {
		if object == nil {
			continue
		}
		for _, req := range requestsForNamespace(object) {
			if _, ok := seen[req.Name]; ok {
				continue
			}
			seen[req.Name] = struct{}{}
			reqs = append(reqs, req)
		}
	}
	return reqs
}

func requestsForNamespace(object client.Object) []reconcile.Request {
	var reqs []reconcile.Request
	if proj := object.GetLabels()[v1alpha3.ResourceLabelProject]; proj != "" {
		reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKey{Name: proj}})
	}
	if virtual := projectmanager.VirtualProjectName(object); virtual != "" {
		reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKey{Name: virtual}})
	}
	// Adopt creates the same-name Project before Helm can label the namespace.
	// Without this, dropping foreign meta.helm.sh/* never wakes that Error Project.
	if name := object.GetName(); name != "" {
		reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKey{Name: name}})
	}
	return reqs
}

type namespaceWatchPredicate struct {
	predicate.Funcs
}

func (namespaceWatchPredicate) Create(event.CreateEvent) bool { return true }

func (namespaceWatchPredicate) Delete(event.DeleteEvent) bool { return true }

func (namespaceWatchPredicate) Update(e event.UpdateEvent) bool {
	if e.ObjectOld == nil || e.ObjectNew == nil {
		return false
	}
	if !e.ObjectNew.GetDeletionTimestamp().IsZero() {
		return true
	}
	oldProject := e.ObjectOld.GetLabels()[v1alpha3.ResourceLabelProject]
	newProject := e.ObjectNew.GetLabels()[v1alpha3.ResourceLabelProject]
	oldHeritage := e.ObjectOld.GetLabels()[v1alpha3.ResourceLabelHeritage]
	newHeritage := e.ObjectNew.GetLabels()[v1alpha3.ResourceLabelHeritage]
	if oldProject != newProject || oldHeritage != newHeritage {
		return true
	}
	return helmOwnershipChanged(e.ObjectOld, e.ObjectNew) || outsideReleaseKeysChanged(e.ObjectOld, e.ObjectNew) ||
		throughNamespaceChanged(e.ObjectOld, e.ObjectNew)
}

// outsideReleaseKeysChanged reports a change of the keys the project manager applies to the main namespace
// of a project that stays out of its release and must have back at once: the keep annotation, which stops
// an upgrade by an older controller from deleting the namespace, and the label the admission policies
// read.
func outsideReleaseKeysChanged(oldObj, newObj client.Object) bool {
	return oldObj.GetAnnotations()[helm.ResourcePolicy] != newObj.GetAnnotations()[helm.ResourcePolicy] ||
		oldObj.GetLabels()[v1alpha3.NamespaceLabelOutsideRelease] != newObj.GetLabels()[v1alpha3.NamespaceLabelOutsideRelease]
}

// throughNamespaceChanged reports a change that a project managed through its namespace acts on: the mode
// label of the namespace, and, while either side carries it, a template parameter of the namespace.
func throughNamespaceChanged(oldObj, newObj client.Object) bool {
	oldL, newL := oldObj.GetLabels(), newObj.GetLabels()
	if oldL[v1alpha3.LabelManagedThroughNamespace] != newL[v1alpha3.LabelManagedThroughNamespace] {
		return true
	}
	if newL[v1alpha3.LabelManagedThroughNamespace] != "true" {
		return false
	}
	for _, key := range naming.TemplateParameterLabels {
		oldV, oldOK := oldL[key]
		newV, newOK := newL[key]
		if oldOK != newOK || oldV != newV {
			return true
		}
	}
	oldA, newA := oldObj.GetAnnotations(), newObj.GetAnnotations()
	for _, key := range naming.TemplateParameterAnnotations {
		oldV, oldOK := oldA[key]
		newV, newOK := newA[key]
		if oldOK != newOK || oldV != newV {
			return true
		}
	}
	return false
}

func helmOwnershipChanged(oldObj, newObj client.Object) bool {
	oldA, newA := oldObj.GetAnnotations(), newObj.GetAnnotations()
	return oldA[helm.ResourceAnnotationReleaseName] != newA[helm.ResourceAnnotationReleaseName] ||
		oldA[helm.ResourceAnnotationReleaseNamespace] != newA[helm.ResourceAnnotationReleaseNamespace]
}

var _ reconcile.Reconciler = &reconciler{}

type reconciler struct {
	init    *sync.WaitGroup
	manager *projectmanager.Manager
	client  client.Client
	logger  logr.Logger
}

func (r *reconciler) Reconcile(ctx context.Context, req reconcile.Request) (reconcile.Result, error) {
	// wait for init
	r.init.Wait()

	r.logger.V(1).Info("reconcile the project", "project", req.Name)
	project := new(v1alpha3.Project)
	if err := r.client.Get(ctx, req.NamespacedName, project); err != nil {
		if apierrors.IsNotFound(err) {
			r.logger.V(1).Info("the project not found", "project", req.Name)
			r.manager.Forget(req.Name)
			return reconcile.Result{}, nil
		}
		r.logger.Error(err, "failed to get the project", "project", req.Name)
		return reconcile.Result{}, err
	}

	// handle virtual projects
	if project.Spec.ProjectTemplateName == projectmanager.VirtualTemplate {
		r.logger.V(1).Info("handle the virtual project", "project", req.Name)
		return r.manager.HandleVirtual(ctx, project)
	}

	// handle the project deletion
	if !project.DeletionTimestamp.IsZero() {
		r.logger.Info("delete the project", "project", project.Name)
		return r.manager.Delete(ctx, project)
	}

	// ensure the project
	r.logger.V(1).Info("ensure the project", "project", project.Name)
	return r.manager.Handle(ctx, project)
}

// ownLabelsDrifted wakes a project whose projects.deckhouse.io/project or project-template label no
// longer says what the controller stamps (the project name, spec.projectTemplateName). Grant policies
// select projects by these labels, and a label-only edit changes neither the generation nor an
// annotation, so the other predicates miss it. The Project webhook refuses another value from anyone but
// the platform and lets a removal through with a warning; this puts the labels back after either. Virtual
// projects are stamped once, when they are created, and are left out.
func ownLabelsDrifted(e event.UpdateEvent) bool {
	project, ok := e.ObjectNew.(*v1alpha3.Project)
	if !ok || project.IsVirtual() {
		return false
	}
	return project.Labels[v1alpha3.ResourceLabelProject] != project.Name ||
		project.Labels[v1alpha3.ResourceLabelTemplate] != project.Spec.ProjectTemplateName
}

type customPredicate[T metav1.Object] struct {
	predicate.TypedFuncs[T]
	logger logr.Logger
}

func (p customPredicate[T]) Update(e event.TypedUpdateEvent[T]) bool {
	if isNil(e.ObjectOld) {
		p.logger.Error(nil, "update event has no old object to update", "event", e)
		return false
	}
	if isNil(e.ObjectNew) {
		p.logger.Error(nil, "update event has no new object for update", "event", e)
		return false
	}

	// Refresh WaitingForFinalizers when another controller removes its finalizer.
	if !e.ObjectNew.GetDeletionTimestamp().IsZero() &&
		(e.ObjectOld.GetDeletionTimestamp().IsZero() || !slices.Equal(e.ObjectOld.GetFinalizers(), e.ObjectNew.GetFinalizers())) {
		return true
	}

	// skip projects that do not require sync
	if val, ok := e.ObjectNew.GetAnnotations()[v1alpha3.ProjectAnnotationRequireSync]; ok && val == "true" {
		return true
	}

	return e.ObjectNew.GetGeneration() != e.ObjectOld.GetGeneration()
}

func (p customPredicate[T]) Delete(_ event.TypedDeleteEvent[T]) bool {
	return true
}

func isNil(arg any) bool {
	if v := reflect.ValueOf(arg); !v.IsValid() || ((v.Kind() == reflect.Pointer ||
		v.Kind() == reflect.Interface ||
		v.Kind() == reflect.Slice ||
		v.Kind() == reflect.Map ||
		v.Kind() == reflect.Chan ||
		v.Kind() == reflect.Func) && v.IsNil()) {
		return true
	}
	return false
}

// A change to a selector can unblock a migration without changing the
// Project itself. Only wake pairs stopped by their access check.
func accessChangeHandler(reader client.Reader) handler.EventHandler {
	return handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, _ client.Object) []reconcile.Request {
		var list v1alpha3.ProjectList
		if err := reader.List(ctx, &list); err != nil {
			ctrl.LoggerFrom(ctx).Error(err, "list projects blocked by access changes")
			return nil
		}
		var requests []reconcile.Request
		for i := range list.Items {
			project := &list.Items[i]
			for _, cond := range project.Status.Conditions {
				if cond.Type == v1alpha3.ProjectConditionManagementModeReady && cond.Status == corev1.ConditionFalse && cond.Reason == v1alpha3.ProjectReasonAccessChange {
					requests = append(requests, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(project)})
					break
				}
			}
		}
		return requests
	})
}
