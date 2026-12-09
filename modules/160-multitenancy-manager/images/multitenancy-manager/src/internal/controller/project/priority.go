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

package project

import (
	"context"
	"sync"

	"github.com/go-logr/logr"
	"helm.sh/helm/v3/pkg/release"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/selection"
	"k8s.io/client-go/util/workqueue"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/priorityqueue"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"controller/apis/deckhouse.io/v1alpha3"
	"controller/internal/helm"
)

// firstReconcilePriority is the priority of a project that has never reconciled: a new project, or one
// the controller has just made for an adopted namespace. It goes before the projects that only upgrade a
// release they already have, which come at priority 0 for a change and at handler.LowPriority from the
// listing of a start or a change of leader. After a start of a large cluster, that is a thousand and more
// upgrades in the queue, and a project the user has just created would otherwise wait behind all of them.
//
// A retry retains its priority and becomes eligible again when its backoff expires.
const firstReconcilePriority = 10

// projectControllerOptions are the options of the controller of the projects: the workers that reconcile
// projects at once, and a priority queue, so that projectEventHandler can put a new project before the
// upgrades. The retries keep the limiter of the controller without the priority queue, the per-item
// backoff and a bucket of 10 retries a second for all items: the priority queue alone would drop the
// bucket.
func projectControllerOptions(workers int) controller.Options {
	return controller.Options{
		MaxConcurrentReconciles: max(workers, 1),
		UsePriorityQueue:        ptr.To(true),
		RateLimiter:             workqueue.DefaultTypedControllerRateLimiter[reconcile.Request](),
	}
}

// projectEventHandler enqueues the project of an event, as handler.EnqueueRequestForObject does, and puts a
// project that has never reconciled at firstReconcilePriority, and so a project whose release an operation
// left pending or failed when the leader got the queue.
type projectEventHandler struct {
	handler.EnqueueRequestForObject

	// reader lists the revisions of the releases past the cache; without it no release counts as
	// interrupted.
	reader client.Reader
	logger logr.Logger
	// interruptedOnce fills interrupted on the first creation event, the first event of the leader.
	interruptedOnce sync.Once
	// interrupted holds the names of the releases that have a revision an operation left pending or
	// failed. It is read only after interruptedOnce.
	interrupted map[string]struct{}
}

var _ handler.EventHandler = &projectEventHandler{}

func newProjectEventHandler(reader client.Reader, logger logr.Logger) *projectEventHandler {
	return &projectEventHandler{reader: reader, logger: logger}
}

func (h *projectEventHandler) Create(ctx context.Context, e event.CreateEvent, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
	if (neverReconciled(e.Object) || beingDeleted(e.Object) || h.releaseInterrupted(ctx, e.Object)) && addFirst(q, e.Object) {
		return
	}
	h.EnqueueRequestForObject.Create(ctx, e, q)
}

// The labels the Helm secrets driver puts on the secret of a revision.
const (
	helmLabelOwner  = "owner"
	helmLabelName   = "name"
	helmLabelStatus = "status"
)

// interruptedRevisions selects the revisions an operation left: the one a process killed or a write lost
// left pending, and the one that failed. The release of such a revision needs its project reconciled to be
// whole again, and the project shows nothing of it: its status is written after Helm, and a project cut off
// in a release keeps the status of the reconcile before.
var interruptedRevisions = labels.SelectorFromSet(labels.Set{helmLabelOwner: "helm"}).Add(*mustRequirement(helmLabelStatus, selection.In,
	string(release.StatusPendingInstall), string(release.StatusPendingUpgrade), string(release.StatusPendingRollback), string(release.StatusFailed)))

func mustRequirement(key string, op selection.Operator, values ...string) *labels.Requirement {
	requirement, err := labels.NewRequirement(key, op, values)
	if err != nil {
		panic(err)
	}
	return requirement
}

// releaseInterrupted reports whether the release of the project has a revision an operation left pending
// or failed. The releases are listed once, on the first creation event: the sources of the controller start
// when the replica becomes the leader, so the first event is the listing of the leader, and a release cut off
// while another replica led, or while none did, is in the list. A list taken at the start of the process
// would miss them, as a replica starts long before it leads. A project whose release has an old failed
// revision under a deployed one gets the priority too, and its reconcile finds the release up to date.
func (h *projectEventHandler) releaseInterrupted(ctx context.Context, object client.Object) bool {
	if h.reader == nil {
		return false
	}
	h.interruptedOnce.Do(func() { h.interrupted = h.listInterrupted(ctx) })
	_, ok := h.interrupted[helm.ReleaseName(object.GetName())]
	return ok
}

// listInterrupted lists the releases with a revision an operation left: the metadata of the secrets of the
// revisions, by their labels, from the watch cache of the API server. A failed list leaves the projects at
// the priority of the listing, where they waited before.
func (h *projectEventHandler) listInterrupted(ctx context.Context) map[string]struct{} {
	secrets := new(metav1.PartialObjectMetadataList)
	secrets.SetGroupVersionKind(corev1.SchemeGroupVersion.WithKind("SecretList"))
	if err := h.reader.List(ctx, secrets, &client.ListOptions{
		Namespace:     helm.ReleaseStorageNamespace,
		LabelSelector: interruptedRevisions,
		Raw:           &metav1.ListOptions{ResourceVersion: "0"},
	}); err != nil {
		h.logger.Error(err, "list the releases an operation left pending or failed, their projects wait for the listing")
		return nil
	}
	interrupted := make(map[string]struct{}, len(secrets.Items))
	for i := range secrets.Items {
		interrupted[secrets.Items[i].Labels[helmLabelName]] = struct{}{}
	}
	h.logger.Info("the projects whose release an operation left pending or failed go first", "releases", len(interrupted))
	return interrupted
}

func (h *projectEventHandler) Update(ctx context.Context, e event.UpdateEvent, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
	if (neverReconciled(e.ObjectNew) || beingDeleted(e.ObjectNew)) && addFirst(q, e.ObjectNew) {
		return
	}
	h.EnqueueRequestForObject.Update(ctx, e, q)
}

func (h *projectEventHandler) Generic(ctx context.Context, e event.GenericEvent, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
	if beingDeleted(e.Object) && addFirst(q, e.Object) {
		return
	}
	h.EnqueueRequestForObject.Generic(ctx, e, q)
}

// beingDeleted reports whether the object is a project being deleted. Its deletion goes first from every
// event: the listing of a new leader and a resync are at the priority of a listing, and a deletion would
// wait there behind the upgrades of every other project, for minutes after each change of leader.
func beingDeleted(object client.Object) bool {
	return object != nil && !object.GetDeletionTimestamp().IsZero()
}

// neverReconciled reports whether the object is a project without a state: one the controller has not
// reconciled yet, so it has no Helm release.
func neverReconciled(object client.Object) bool {
	project, ok := object.(*v1alpha3.Project)
	return ok && project != nil && project.Status.State == ""
}

// addFirst adds the project at firstReconcilePriority, and reports false when the queue has no priorities.
func addFirst(q workqueue.TypedRateLimitingInterface[reconcile.Request], object client.Object) bool {
	priorityQueue, ok := q.(priorityqueue.PriorityQueue[reconcile.Request])
	if !ok {
		return false
	}
	priorityQueue.AddWithOpts(priorityqueue.AddOpts{Priority: ptr.To(firstReconcilePriority)},
		reconcile.Request{NamespacedName: client.ObjectKeyFromObject(object)})
	return true
}

// Quota updates still wake every project selected by the mapper, including both
// owners on a label change. Usage churn shares FIFO order with template waves.
func quotaHandler(mapRequests handler.MapFunc) handler.EventHandler {
	return quotaEvents{handler.EnqueueRequestsFromMapFunc(mapRequests)}
}

type quotaEvents struct{ handler.EventHandler }

func (h quotaEvents) Update(ctx context.Context, e event.UpdateEvent, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
	if pq, ok := q.(priorityqueue.PriorityQueue[reconcile.Request]); ok {
		q = quotaUpdateQueue{pq}
	}
	h.EventHandler.Update(ctx, e, q)
}

type quotaUpdateQueue struct {
	priorityqueue.PriorityQueue[reconcile.Request]
}

func (q quotaUpdateQueue) Add(req reconcile.Request) {
	q.AddWithOpts(priorityqueue.AddOpts{Priority: ptr.To(handler.LowPriority)}, req)
}
