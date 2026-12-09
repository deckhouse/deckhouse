/*
Copyright 2025 Flant JSC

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

package namespace

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/go-logr/logr"
	"golang.org/x/time/rate"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/util/retry"
	"k8s.io/client-go/util/workqueue"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"controller/apis/deckhouse.io/v1alpha3"
	namespacemanager "controller/internal/manager/namespace"
	"controller/internal/namespaces"
	"controller/internal/startup"
)

const (
	controllerName = "d8-namespace-controller"

	// maxRetryDelay caps the delay before a namespace whose adoption failed is tried again. The default
	// backoff of a controller grows to minutes, and a namespace stays out of its project, raising
	// D8NamespaceNotAdopted, that long after what refused the adoption is gone.
	maxRetryDelay = 30 * time.Second

	// upmeterNamespacePrefix covers canary / probe namespaces that are not all
	// covered by namespaces.IsSystem (that helper only knows upmeter-probe-namespace-).
	upmeterNamespacePrefix = "upmeter-"
)

func Register(runtimeManager manager.Manager, logger logr.Logger, migration *startup.Migration, startupWait time.Duration) error {
	r := &reconciler{
		init:    new(sync.WaitGroup),
		logger:  logger.WithName(controllerName),
		client:  runtimeManager.GetClient(),
		manager: namespacemanager.New(runtimeManager.GetClient(), logger).WithAPIReader(runtimeManager.GetAPIReader()),
	}

	r.init.Add(1)

	// init namespace manager
	if err := runtimeManager.Add(manager.RunnableFunc(func(ctx context.Context) error {
		return retry.OnError(
			wait.Backoff{
				Steps:    10,
				Duration: 100 * time.Millisecond,
				Factor:   2.0,
				Jitter:   0.1,
			},
			func(e error) bool {
				logger.Info("failed to init namespace manager, try to retry", "error", e.Error())
				return true
			},
			func() error {
				return r.manager.Init(ctx, runtimeManager.GetWebhookServer().StartedChecker(), r.init, migration)
			},
		)
	})); err != nil {
		return fmt.Errorf("init namespace manager: %w", err)
	}

	if err := runtimeManager.Add(newNotAdoptedReporter(runtimeManager.GetClient(), r.logger, startupWait)); err != nil {
		return fmt.Errorf("add the report of the namespaces not adopted: %w", err)
	}
	if err := runtimeManager.Add(newOrphanKeeper(runtimeManager.GetClient(), runtimeManager.GetAPIReader(), r.logger)); err != nil {
		return fmt.Errorf("add the keeper of the namespaces of the projects that are gone: %w", err)
	}

	// One controller runs the queue, so its options are the ones that apply: the builder makes a
	// controller of its own around whatever reconciler it is given.
	r.logger.Info("initialize namespace controller")
	return ctrl.NewControllerManagedBy(runtimeManager).
		Named(controllerName).
		For(&corev1.Namespace{}, builder.WithPredicates(customPredicate[client.Object]{logger: logger})).
		// A Project that goes wakes the namespace of its name, which waited for it to be adopted.
		Watches(&v1alpha3.Project{}, projectGoneHandler()).
		WithOptions(controllerOptions()).
		Complete(r)
}

// controllerOptions are the options of the namespace controller.
func controllerOptions() controller.Options {
	return controller.Options{MaxConcurrentReconciles: namespacemanager.WorkLimit, RateLimiter: retryLimiter()}
}

// retryLimiter is the default rate limiter of a controller with the delay of one namespace capped at
// maxRetryDelay.
func retryLimiter() workqueue.TypedRateLimiter[reconcile.Request] {
	return workqueue.NewTypedMaxOfRateLimiter(
		workqueue.NewTypedItemExponentialFailureRateLimiter[reconcile.Request](5*time.Millisecond, maxRetryDelay),
		&workqueue.TypedBucketRateLimiter[reconcile.Request]{Limiter: rate.NewLimiter(rate.Limit(10), 100)},
	)
}

var _ reconcile.Reconciler = &reconciler{}

type reconciler struct {
	init    *sync.WaitGroup
	manager *namespacemanager.Manager
	client  client.Client
	logger  logr.Logger
}

func (r *reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	// wait for init
	r.init.Wait()

	r.logger.Info("reconcile the namespace", "namespace", req.Name)
	namespace := new(corev1.Namespace)
	if err := r.client.Get(ctx, req.NamespacedName, namespace); err != nil {
		if apierrors.IsNotFound(err) {
			r.logger.Info("the namespace not found", "namespace", req.Name)
			return reconcile.Result{}, nil
		}
		r.logger.Error(err, "failed to get the namespace", "namespace", req.Name)
		return reconcile.Result{}, err
	}

	// Retired markers (finalizer / managed-by-namespace label) must be peeled on every
	// reconcile, including Terminating namespaces. Migration used to do this only when
	// the project still needed a template; a half-finished run left glue nobody removes.
	if namespacemanager.HasRetiredMarkers(namespace) {
		if err := r.manager.ClearRetiredMarkers(ctx, namespace); err != nil {
			return reconcile.Result{}, err
		}
	}

	// A namespace on its way out is otherwise left alone: the project owns it now, and
	// deleting it only makes the project reconcile recreate it.
	if !namespace.DeletionTimestamp.IsZero() {
		return reconcile.Result{}, nil
	}

	if !isAdoptionCandidate(namespace) {
		return reconcile.Result{}, nil
	}

	return r.manager.Adopt(ctx, namespace)
}

// isAdoptionCandidate reports whether a namespace has to be turned into a project of its own.
func isAdoptionCandidate(obj metav1.Object) bool {
	name := obj.GetName()
	// The Project named like the namespace is the virtual one, which lists the namespaces of the
	// platform: the namespace cannot become a project of its own, so it is not reported as waiting for
	// adoption either. The namespace-adoption policy refuses to create one named deckhouse.
	if v1alpha3.IsVirtualProjectName(name) {
		return false
	}
	if len(name) > v1alpha3.ProjectNameMaxLength {
		return false
	}
	if namespaces.IsSystem(name) || strings.HasPrefix(name, upmeterNamespacePrefix) {
		return false
	}
	labels := obj.GetLabels()
	switch labels[v1alpha3.ResourceLabelHeritage] {
	case v1alpha3.ResourceHeritageDeckhouse, v1alpha3.ResourceHeritageUpmeter:
		return false
	}
	// A namespace with the label is left alone even when the value is empty. The empty value names no
	// project, but before the namespace-ownership policy refused it, it was the way to keep a namespace
	// out of adoption, and such a namespace keeps that.
	_, labeled := labels[v1alpha3.ResourceLabelProject]
	return !labeled
}

func needsReconcile(obj metav1.Object) bool {
	return namespacemanager.HasRetiredMarkers(obj) || isAdoptionCandidate(obj)
}

type customPredicate[T metav1.Object] struct {
	predicate.TypedFuncs[T]
	logger logr.Logger
}

func (p customPredicate[T]) Create(e event.TypedCreateEvent[T]) bool {
	if isNil(e.Object) {
		p.logger.Error(nil, "create event has no object", "event", e)
		return false
	}
	return needsReconcile(e.Object)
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
	return needsReconcile(e.ObjectNew)
}

// Delete is intentionally ignored: a namespace that disappears is recreated by the reconcile of the
// project that owns it, and a namespace that never belonged to a project has nothing to clean up.
func (p customPredicate[T]) Delete(_ event.TypedDeleteEvent[T]) bool {
	return false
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
