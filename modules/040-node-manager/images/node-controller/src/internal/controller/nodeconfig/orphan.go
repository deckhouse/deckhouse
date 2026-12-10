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

package nodeconfig

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	internalv1alpha1 "github.com/deckhouse/node-controller/api/internal.deckhouse.io/v1alpha1"
	nodecommon "github.com/deckhouse/node-controller/internal/common"
)

// Double the agent silence threshold so a booting node that registered its
// NodeConfig before kubelet registered its Node is never swept while alive.
const orphanNodeConfigGrace = 2 * nodecommon.NodeAgentSilence

func (r *Reconciler) currentTime() time.Time {
	if r.now != nil {
		return r.now()
	}

	return time.Now()
}

func orphanWait(nc *internalv1alpha1.NodeConfig, now time.Time) (time.Duration, bool) {
	if nc.DeletionTimestamp != nil || len(nc.OwnerReferences) > 0 {
		return 0, false
	}

	lastActivity := nc.CreationTimestamp.Time
	if !nc.Status.LastReconcileTime.IsZero() && nc.Status.LastReconcileTime.Time.After(lastActivity) {
		lastActivity = nc.Status.LastReconcileTime.Time
	}

	if lastActivity.IsZero() {
		return 0, false
	}

	if remaining := orphanNodeConfigGrace - now.Sub(lastActivity); remaining > 0 {
		return remaining, true
	}

	return 0, true
}

func (r *Reconciler) sweepOrphanNodeConfigs(
	ctx context.Context,
	nodes []corev1.Node,
	logger logr.Logger,
) (time.Duration, error) {
	configs := &internalv1alpha1.NodeConfigList{}
	if err := r.Client.List(ctx, configs); err != nil {
		return 0, fmt.Errorf("list NodeConfigs for orphan sweep: %w", err)
	}

	present := make(map[string]struct{}, len(nodes))
	for i := range nodes {
		present[nodes[i].Name] = struct{}{}
	}

	var (
		requeue time.Duration
		errs    []error
	)

	for i := range configs.Items {
		nc := &configs.Items[i]
		if _, ok := present[nc.Name]; ok {
			continue
		}

		if nc.DeletionTimestamp != nil || len(nc.OwnerReferences) > 0 {
			continue
		}

		wait, err := r.collectOrphanedNodeConfig(ctx, nc.Name, logger)
		if err != nil {
			errs = append(errs, err)
			continue
		}

		requeue = soonestRequeue(requeue, wait)
	}

	return requeue, errors.Join(errs...)
}

func (r *Reconciler) collectOrphanedNodeConfig(
	ctx context.Context,
	name string,
	logger logr.Logger,
) (time.Duration, error) {
	// Verify absence directly against the API server: a cold cache must not delete
	// a NodeConfig whose Node has already registered.
	err := r.sources.Reader.Get(ctx, types.NamespacedName{Name: name}, &corev1.Node{})
	if err == nil {
		return 0, nil
	}

	if !apierrors.IsNotFound(err) {
		return 0, fmt.Errorf("get live node %s: %w", name, err)
	}

	live := &internalv1alpha1.NodeConfig{}
	if err := r.sources.Reader.Get(ctx, types.NamespacedName{Name: name}, live); err != nil {
		if apierrors.IsNotFound(err) {
			return 0, nil
		}

		return 0, fmt.Errorf("get live NodeConfig %s: %w", name, err)
	}

	wait, eligible := orphanWait(live, r.currentTime())
	if !eligible || wait > 0 {
		return wait, nil
	}

	if err := r.Client.Delete(ctx, live, client.Preconditions{
		UID:             &live.UID,
		ResourceVersion: &live.ResourceVersion,
	}); err != nil {
		if apierrors.IsNotFound(err) {
			return 0, nil
		}

		return 0, fmt.Errorf("delete orphaned NodeConfig %s: %w", name, err)
	}

	logger.Info("orphaned NodeConfig removed", "node", name)

	return 0, nil
}

func soonestRequeue(current, candidate time.Duration) time.Duration {
	if candidate <= 0 {
		return current
	}

	if current == 0 || candidate < current {
		return candidate
	}

	return current
}
