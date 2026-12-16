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
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/workqueue"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/priorityqueue"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"controller/apis/deckhouse.io/v1alpha1"
	"controller/apis/deckhouse.io/v1alpha3"
	"controller/internal/helm"
)

func projectInState(name, state, resourceVersion string) *v1alpha3.Project {
	return &v1alpha3.Project{
		ObjectMeta: metav1.ObjectMeta{Name: name, ResourceVersion: resourceVersion},
		Status:     v1alpha3.ProjectStatus{State: state},
	}
}

func TestProjectControllerOptions(t *testing.T) {
	options := projectControllerOptions(4)
	assert.True(t, ptr.Deref(options.UsePriorityQueue, false))
	assert.Equal(t, 4, options.MaxConcurrentReconciles)
	assert.NotNil(t, options.RateLimiter, "the retries keep the bucket of the default limiter")
	assert.Equal(t, 1, projectControllerOptions(0).MaxConcurrentReconciles)
}

// After a start, the listing puts every project into the queue; a project the user creates then, and one
// the listing finds never reconciled, go before the upgrades of the projects that have a release, and a
// change of such a project goes before the ones the listing brought.
func TestProjectEventHandler_PutsNeverReconciledProjectsFirst(t *testing.T) {
	ctx := context.Background()
	q := priorityqueue.New[reconcile.Request]("project-test")
	defer q.ShutDown()
	h := &projectEventHandler{}

	h.Create(ctx, event.CreateEvent{Object: projectInState("listed-a", v1alpha3.ProjectStateDeployed, "1"), IsInInitialList: true}, q)
	h.Create(ctx, event.CreateEvent{Object: projectInState("listed-b", v1alpha3.ProjectStateError, "1"), IsInInitialList: true}, q)
	h.Update(ctx, event.UpdateEvent{
		ObjectOld: projectInState("changed", v1alpha3.ProjectStateDeployed, "1"),
		ObjectNew: projectInState("changed", v1alpha3.ProjectStateDeployed, "2"),
	}, q)
	h.Create(ctx, event.CreateEvent{Object: projectInState("created", "", "1")}, q)
	h.Create(ctx, event.CreateEvent{Object: projectInState("listed-new", "", "1"), IsInInitialList: true}, q)

	var order []string
	for range 5 {
		item, _, shutdown := q.GetWithPriority()
		require.False(t, shutdown)
		order = append(order, item.Name)
		q.Done(item)
	}
	assert.Equal(t, []string{"created", "listed-new", "changed", "listed-a", "listed-b"}, order)
}

// A new leader gets a project being deleted with the listing of a start, which controller-runtime puts at
// the priority of a listing: the deletion waited behind the upgrades of every other project, for minutes
// after each change of leader. A project being deleted goes first from every event, the listing, a resync
// and a generic event included.
func TestProjectEventHandler_PutsDeletionsFirst(t *testing.T) {
	deleting := func(resourceVersion string) *v1alpha3.Project {
		project := projectInState("deleting", v1alpha3.ProjectStateDeployed, resourceVersion)
		project.DeletionTimestamp = &metav1.Time{Time: time.Now()}
		project.Finalizers = []string{v1alpha3.ProjectFinalizer}
		return project
	}
	tests := []struct {
		name string
		send func(context.Context, *projectEventHandler, priorityqueue.PriorityQueue[reconcile.Request])
	}{
		{name: "the listing of a start", send: func(ctx context.Context, h *projectEventHandler, q priorityqueue.PriorityQueue[reconcile.Request]) {
			h.Create(ctx, event.CreateEvent{Object: deleting("1"), IsInInitialList: true}, q)
		}},
		{name: "a resync", send: func(ctx context.Context, h *projectEventHandler, q priorityqueue.PriorityQueue[reconcile.Request]) {
			h.Update(ctx, event.UpdateEvent{ObjectOld: deleting("1"), ObjectNew: deleting("1")}, q)
		}},
		{name: "a generic event", send: func(ctx context.Context, h *projectEventHandler, q priorityqueue.PriorityQueue[reconcile.Request]) {
			h.Generic(ctx, event.GenericEvent{Object: deleting("1")}, q)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := priorityqueue.New[reconcile.Request]("project-test")
			defer q.ShutDown()

			tt.send(context.Background(), &projectEventHandler{}, q)

			item, priority, shutdown := q.GetWithPriority()
			require.False(t, shutdown)
			assert.Equal(t, "deleting", item.Name)
			assert.Equal(t, firstReconcilePriority, priority)
		})
	}
}

// The listing of a start brings every namespace as well, and the namespace of a project wakes the project:
// the listing of the namespaces keeps the projects at the priority of a listing, so that a change of a
// project still goes before the upgrades the listing brought. The handler put them at priority 0 before, and
// a project changed during the upgrades of a start waited for its turn in the order of the listing.
func TestNamespaceEventHandler_KeepsTheListingBehindAChange(t *testing.T) {
	ctx := context.Background()
	q := priorityqueue.New[reconcile.Request]("project-test")
	defer q.ShutDown()
	projects := &projectEventHandler{}
	namespaces := namespaceEventHandler()

	names := make([]string, 100)
	for i := range names {
		names[i] = fmt.Sprintf("p-%03d", i)
		projects.Create(ctx, event.CreateEvent{Object: projectInState(names[i], v1alpha3.ProjectStateDeployed, "1"), IsInInitialList: true}, q)
	}
	for _, name := range names {
		namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
			Name: name, ResourceVersion: "1", Labels: map[string]string{v1alpha3.ResourceLabelProject: name},
		}}
		namespaces.Create(ctx, event.CreateEvent{Object: namespace, IsInInitialList: true}, q)
	}
	projects.Update(ctx, event.UpdateEvent{
		ObjectOld: projectInState("p-090", v1alpha3.ProjectStateDeployed, "1"),
		ObjectNew: projectInState("p-090", v1alpha3.ProjectStateDeployed, "2"),
	}, q)

	item, priority, shutdown := q.GetWithPriority()
	require.False(t, shutdown)
	assert.Equal(t, "p-090", item.Name, "the changed project goes first")
	assert.Zero(t, priority)
	q.Done(item)
	item, priority, _ = q.GetWithPriority()
	assert.Equal(t, "p-000", item.Name, "the listing keeps its order behind the change")
	assert.Equal(t, handler.LowPriority, priority)
}

// The listing of a start puts every project into the queue, one whose status says it reconciled to
// the current template among them: its release is upgraded there if the controller renders it
// otherwise now. Nothing has to be written into the project for that.
func TestProjectPredicate_PassesTheListingOfAStart(t *testing.T) {
	ctx := context.Background()
	q := priorityqueue.New[reconcile.Request]("project-test")
	defer q.ShutDown()
	project := projectInState("deployed", v1alpha3.ProjectStateDeployed, "1")
	project.Generation = 3
	project.Status.ObservedGeneration = 3
	project.Status.TemplateGeneration = 1

	listed := event.CreateEvent{Object: project, IsInInitialList: true}
	require.True(t, projectPredicate(logr.Discard()).Create(listed))
	(&projectEventHandler{}).Create(ctx, listed, q)

	item, priority, _ := q.GetWithPriority()
	assert.Equal(t, "deployed", item.Name)
	assert.Equal(t, handler.LowPriority, priority, "behind the projects created since")
}

// A project whose first reconcile keeps failing keeps its priority, but waits its backoff between the
// tries like any other: the projects behind it go first in the meantime, and it holds one worker per try.
func TestProjectQueue_FailingNewProjectBacksOff(t *testing.T) {
	limiter := projectControllerOptions(4).RateLimiter
	q := priorityqueue.New[reconcile.Request]("project-test", func(o *priorityqueue.Opts[reconcile.Request]) {
		o.RateLimiter = limiter
	})
	defer q.ShutDown()
	failing := reconcile.Request{NamespacedName: client.ObjectKey{Name: "failing"}}
	// the tries that failed before, 5 ms doubled each time: the next waits about 5 s
	for range 10 {
		limiter.When(failing)
	}

	q.AddWithOpts(priorityqueue.AddOpts{RateLimited: true, Priority: ptr.To(firstReconcilePriority)}, failing)
	q.AddWithOpts(priorityqueue.AddOpts{Priority: ptr.To(handler.LowPriority)}, reconcile.Request{NamespacedName: client.ObjectKey{Name: "upgrade"}})

	item, _, _ := q.GetWithPriority()
	assert.Equal(t, "upgrade", item.Name, "the failing project waits its backoff")
	q.Done(item)

	next := make(chan string, 1)
	go func() {
		item, _, _ := q.GetWithPriority()
		next <- item.Name
	}()
	select {
	case name := <-next:
		t.Fatalf("%s came back before its backoff", name)
	case <-time.After(200 * time.Millisecond):
	}
}

// A queue without priorities gets the project all the same.
func TestProjectEventHandler_PlainQueue(t *testing.T) {
	q := workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[reconcile.Request]())
	defer q.ShutDown()

	(&projectEventHandler{}).Create(context.Background(), event.CreateEvent{Object: projectInState("created", "", "1")}, q)

	require.Equal(t, 1, q.Len())
	item, _ := q.Get()
	assert.Equal(t, "created", item.Name)
}

// releaseRevision is the secret the Helm secrets driver keeps a revision of a release in.
func releaseRevision(namespace, rel string, version int, status string) *corev1.Secret {
	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
		Namespace: namespace,
		Name:      fmt.Sprintf("sh.helm.release.v1.%s.v%d", rel, version),
		Labels:    map[string]string{"owner": "helm", "name": rel, "status": status, "version": fmt.Sprint(version)},
	}}
}

// A project whose release an operation left pending or failed -- an install or an upgrade cut off when the
// old leader went away -- shows nothing of it: its status is written after Helm. At a start of a leader it
// came from the listing with the upgrades of every other project and waited for all of them. The releases
// are listed once, on the first event, and such a project goes first, with the projects never reconciled.
func TestProjectEventHandler_PutsInterruptedReleasesFirst(t *testing.T) {
	ctx := context.Background()
	lists := 0
	reader := fake.NewClientBuilder().WithObjects(
		releaseRevision(helm.ReleaseStorageNamespace, "fine", 2, "deployed"),
		releaseRevision(helm.ReleaseStorageNamespace, "cut-install", 1, "pending-install"),
		releaseRevision(helm.ReleaseStorageNamespace, "cut-upgrade", 2, "deployed"),
		releaseRevision(helm.ReleaseStorageNamespace, "cut-upgrade", 3, "pending-upgrade"),
		releaseRevision(helm.ReleaseStorageNamespace, "failed", 4, "failed"),
		releaseRevision("elsewhere", "foreign", 1, "pending-install"),
	).WithInterceptorFuncs(interceptor.Funcs{
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			lists++
			return c.List(ctx, list, opts...)
		},
	}).Build()
	q := priorityqueue.New[reconcile.Request]("project-test")
	defer q.ShutDown()
	h := newProjectEventHandler(reader, logr.Discard())

	for _, name := range []string{"fine", "cut-install", "foreign", "cut-upgrade", "failed"} {
		h.Create(ctx, event.CreateEvent{Object: projectInState(name, v1alpha3.ProjectStateDeployed, "1"), IsInInitialList: true}, q)
	}

	var order []string
	for range 5 {
		item, _, shutdown := q.GetWithPriority()
		require.False(t, shutdown)
		order = append(order, item.Name)
		q.Done(item)
	}
	assert.Equal(t, []string{"cut-install", "cut-upgrade", "failed", "fine", "foreign"}, order)
	assert.Equal(t, 1, lists, "the releases are listed once")
}

// A list of the releases that fails leaves every project at the priority of the listing, and is not
// tried again on every event.
func TestProjectEventHandler_FailedListOfInterruptedReleases(t *testing.T) {
	ctx := context.Background()
	lists := 0
	reader := fake.NewClientBuilder().WithInterceptorFuncs(interceptor.Funcs{
		List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
			lists++
			return errors.New("the API server is away")
		},
	}).Build()
	q := priorityqueue.New[reconcile.Request]("project-test")
	defer q.ShutDown()
	h := newProjectEventHandler(reader, logr.Discard())

	h.Create(ctx, event.CreateEvent{Object: projectInState("a", v1alpha3.ProjectStateDeployed, "1"), IsInInitialList: true}, q)
	h.Create(ctx, event.CreateEvent{Object: projectInState("b", v1alpha3.ProjectStateDeployed, "1"), IsInInitialList: true}, q)

	item, priority, _ := q.GetWithPriority()
	assert.Equal(t, "a", item.Name)
	assert.Equal(t, handler.LowPriority, priority)
	assert.Equal(t, 1, lists)
}

// A first reconcile whose backoff expired goes ahead of a queued template upgrade.
func TestProjectQueue_ReadyRetryPrecedesTemplateUpgrade(t *testing.T) {
	q := priorityqueue.New[reconcile.Request]("ready-retry")
	defer q.ShutDown()
	retry := reconcile.Request{NamespacedName: client.ObjectKey{Name: "new-project"}}
	upgrade := reconcile.Request{NamespacedName: client.ObjectKey{Name: "template-upgrade"}}
	q.AddWithOpts(priorityqueue.AddOpts{Priority: ptr.To(handler.LowPriority)}, upgrade)
	q.AddWithOpts(priorityqueue.AddOpts{Priority: ptr.To(firstReconcilePriority), RateLimited: true}, retry)
	require.Eventually(t, func() bool { return q.Len() == 2 }, time.Second, time.Millisecond)
	item, priority, shutdown := q.GetWithPriority()
	require.False(t, shutdown)
	defer q.Done(item)
	assert.Equal(t, retry, item)
	assert.Equal(t, firstReconcilePriority, priority)
}

func TestQuotaUsageDoesNotOvertakeAWaitingTemplate(t *testing.T) {
	q := priorityqueue.New[reconcile.Request]("quota-churn")
	defer q.ShutDown()
	template := reconcile.Request{NamespacedName: client.ObjectKey{Name: "waiting-template"}}
	q.AddWithOpts(priorityqueue.AddOpts{Priority: ptr.To(handler.LowPriority)}, template)
	old := &corev1.ResourceQuota{ObjectMeta: metav1.ObjectMeta{Name: v1alpha3.ProjectQuotaName, Namespace: "team", ResourceVersion: "1", Labels: map[string]string{v1alpha3.ResourceLabelProject: "team"}}}
	updated := old.DeepCopy()
	updated.ResourceVersion = "2"
	updated.Status.Used = corev1.ResourceList{corev1.ResourcePods: resource.MustParse("1")}
	mainNamespaceQuotaHandler().Update(context.Background(), event.UpdateEvent{ObjectOld: old, ObjectNew: updated}, q)
	require.Equal(t, 2, q.Len(), "the quota signal remains queued")
	item, _, _ := q.GetWithPriority()
	q.Done(item)
	assert.Equal(t, template, item)
	item, priority, _ := q.GetWithPriority()
	q.Done(item)
	assert.Equal(t, "team", item.Name)
	assert.Equal(t, handler.LowPriority, priority)
}

func TestProjectQuotaStatusObserversStillReceiveUsageAndExceededChanges(t *testing.T) {
	old := &v1alpha1.ProjectQuotaStatus{ObjectMeta: metav1.ObjectMeta{Name: "team", ResourceVersion: "1"}}
	usage := old.DeepCopy()
	usage.ResourceVersion = "2"
	usage.Status.Used = corev1.ResourceList{corev1.ResourcePods: resource.MustParse("2")}
	exceeded := usage.DeepCopy()
	exceeded.ResourceVersion = "3"
	exceeded.Status.Conditions = []metav1.Condition{{Type: v1alpha1.ProjectQuotaConditionExceeded, Status: metav1.ConditionTrue, Message: "pods exceeded"}}
	for _, pair := range [][2]*v1alpha1.ProjectQuotaStatus{{old, usage}, {usage, exceeded}} {
		q := priorityqueue.New[reconcile.Request]("project-usage")
		projectQuotaStatusHandler().Update(context.Background(), event.UpdateEvent{ObjectOld: pair[0], ObjectNew: pair[1]}, q)
		require.Equal(t, 1, q.Len())
		req, priority, _ := q.GetWithPriority()
		q.Done(req)
		q.ShutDown()
		assert.Equal(t, "team", req.Name)
		assert.Equal(t, handler.LowPriority, priority)
	}
}

func TestProjectPredicate_DeletionUpdatesWithoutGenerationChange(t *testing.T) {
	p := projectInState("proj", v1alpha3.ProjectStateDeployed, "1")
	p.Spec.ProjectTemplateName = "simple"
	p.Labels = map[string]string{v1alpha3.ResourceLabelProject: p.Name, v1alpha3.ResourceLabelTemplate: "simple"}
	p.Finalizers = []string{"example.invalid/a", "example.invalid/b"}
	pred := projectPredicate(logr.Discard())
	active := p.DeepCopy()
	active.Finalizers = active.Finalizers[1:]
	assert.False(t, pred.Update(event.UpdateEvent{ObjectOld: p, ObjectNew: active}))

	deleting := p.DeepCopy()
	now := metav1.Now()
	deleting.DeletionTimestamp = &now
	assert.True(t, pred.Update(event.UpdateEvent{ObjectOld: p, ObjectNew: deleting}))
	reported := deleting.DeepCopy()
	reported.Status.State = v1alpha3.ProjectStateDeleting
	assert.False(t, pred.Update(event.UpdateEvent{ObjectOld: deleting, ObjectNew: reported}))

	remaining := reported.DeepCopy()
	remaining.Finalizers = remaining.Finalizers[1:]
	assert.True(t, pred.Update(event.UpdateEvent{ObjectOld: reported, ObjectNew: remaining}))
}
