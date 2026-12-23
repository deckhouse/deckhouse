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

package engineupgradealert

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	deckhousev1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
	v1alpha1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1alpha1"
	internalv1alpha1 "github.com/deckhouse/node-controller/api/internal.deckhouse.io/v1alpha1"
	"github.com/deckhouse/node-controller/internal/common"
	"github.com/deckhouse/node-controller/internal/controller/nodeoperation"
	"github.com/deckhouse/node-controller/internal/register"
)

const (
	releaseUnavailableRequeue = 30 * time.Second
	releaseResyncInterval     = 5 * time.Minute
)

var engineReleaseKey = client.ObjectKey{Namespace: "d8-cloud-instance-manager", Name: "engine-release"}

func init() {
	gauge := newGauge()
	ctrlmetrics.Registry.MustRegister(gauge)
	register.RegisterController("engine-upgrade-alert", &corev1.Node{}, &reconciler{
		gauge: gauge, nodes: make(map[string]metricLabels),
	})
}

func newGauge() *prometheus.GaugeVec {
	return prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "d8_node_engine_upgrade_available",
		Help: "Whether a Deckhouse Engine node can upgrade to the available release.",
	}, []string{"node", "node_group", "current_version", "target_version"})
}

type metricLabels struct {
	group, current, target string
}

type reconciler struct {
	apiReader client.Reader
	gauge     *prometheus.GaugeVec
	mu        sync.Mutex
	nodes     map[string]metricLabels
}

// Release and individual node requests must not publish the same node out of order.
func (r *reconciler) MaxConcurrentReconciles() int { return 1 }

func (r *reconciler) Setup(_ context.Context, mgr ctrl.Manager) error {
	r.apiReader = mgr.GetAPIReader()

	return nil
}

func (r *reconciler) ForPredicates() []predicate.Predicate {
	return []predicate.Predicate{predicate.Funcs{UpdateFunc: func(e event.UpdateEvent) bool {
		oldLabels, newLabels := e.ObjectOld.GetLabels(), e.ObjectNew.GetLabels()

		return oldLabels[common.NodeGroupLabel] != newLabels[common.NodeGroupLabel] ||
			oldLabels[common.NodeSystemTypeLabel] != newLabels[common.NodeSystemTypeLabel]
	}}}
}

func (r *reconciler) SetupWatches(w register.Watcher) {
	w.Watches(&internalv1alpha1.NodeConfig{}, &handler.EnqueueRequestForObject{})
	w.Watches(&corev1.ConfigMap{}, &handler.EnqueueRequestForObject{}, builder.WithPredicates(predicate.NewPredicateFuncs(
		func(obj client.Object) bool { return client.ObjectKeyFromObject(obj) == engineReleaseKey },
	)))
}

func (r *reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	if req.NamespacedName == engineReleaseKey {
		return r.refreshRelease(ctx)
	}

	var node corev1.Node
	if err := r.apiReader.Get(ctx, req.NamespacedName, &node); err != nil {
		if apierrors.IsNotFound(err) {
			r.updateSeries(req.Name, nil)
			return ctrl.Result{}, nil
		}

		return ctrl.Result{}, fmt.Errorf("read Node/%s: %w", req.Name, err)
	}

	if !deckhousev1.IsDeckhouseEngine(deckhousev1.SystemType(node.Labels[common.NodeSystemTypeLabel])) {
		r.updateSeries(node.Name, nil)
		return ctrl.Result{}, nil
	}

	target, _, _, err := nodeoperation.ResolveEngineRelease(ctx, r.apiReader)
	if err != nil {
		return ctrl.Result{}, err
	}

	return ctrl.Result{}, r.refreshNode(ctx, &node, target)
}

func (r *reconciler) refreshRelease(ctx context.Context) (ctrl.Result, error) {
	target, _, _, err := nodeoperation.ResolveEngineRelease(ctx, r.apiReader)
	if err != nil {
		return ctrl.Result{}, err
	}

	if target == nil {
		r.mu.Lock()
		defer r.mu.Unlock()

		for name, labels := range r.nodes {
			r.gauge.DeleteLabelValues(name, labels.group, labels.current, labels.target)
			delete(r.nodes, name)
		}

		// Requeue so Module/engine becoming Ready after ConfigMap creation is picked up
		// without adding a cluster-wide Module/ModuleSource informer.
		return ctrl.Result{RequeueAfter: releaseUnavailableRequeue}, nil
	}

	var nodes corev1.NodeList
	if err := r.apiReader.List(ctx, &nodes); err != nil {
		return ctrl.Result{}, fmt.Errorf("list Nodes: %w", err)
	}

	var failures []error

	for i := range nodes.Items {
		node := &nodes.Items[i]
		if !deckhousev1.IsDeckhouseEngine(deckhousev1.SystemType(node.Labels[common.NodeSystemTypeLabel])) {
			r.updateSeries(node.Name, nil)
			continue
		}

		if err := r.refreshNode(ctx, node, target); err != nil {
			failures = append(failures, err)
		}
	}

	if err := errors.Join(failures...); err != nil {
		return ctrl.Result{}, err
	}

	return ctrl.Result{RequeueAfter: releaseResyncInterval}, nil
}

func (r *reconciler) refreshNode(ctx context.Context, node *corev1.Node, target *v1alpha1.NodeOperationEngineUpgradeStatus) error {
	if target == nil {
		r.updateSeries(node.Name, nil)
		return nil
	}

	state, err := nodeoperation.ReadNodeEngineState(ctx, r.apiReader, node.Name)
	if err != nil {
		return err
	}

	if nodeoperation.ClassifyNodeEngine(state, target.Version, target.RootFS.Digest) != nodeoperation.EngineNodeOutdated {
		r.updateSeries(node.Name, nil)
		return nil
	}

	r.updateSeries(node.Name, &metricLabels{
		group: node.Labels[common.NodeGroupLabel], current: state.Version, target: target.Version,
	})

	return nil
}

func (r *reconciler) updateSeries(name string, next *metricLabels) {
	r.mu.Lock()
	defer r.mu.Unlock()

	old, exists := r.nodes[name]
	if exists && next != nil && old == *next {
		return
	}

	if exists {
		r.gauge.DeleteLabelValues(name, old.group, old.current, old.target)
		delete(r.nodes, name)
	}

	if next != nil {
		r.gauge.WithLabelValues(name, next.group, next.current, next.target).Set(1)
		r.nodes[name] = *next
	}
}
