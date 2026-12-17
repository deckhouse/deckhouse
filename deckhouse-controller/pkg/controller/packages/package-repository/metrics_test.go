// Copyright 2025 Flant JSC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package packagerepository

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/workqueue"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/event"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/metrics"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
	metricsstorage "github.com/deckhouse/deckhouse/pkg/metrics-storage"
)

// TestScanMetrics checks both publication and which events schedule a scan.
func TestScanMetrics(t *testing.T) {
	storage := metricsstorage.NewMetricStorage(metricsstorage.WithNewRegistry())
	require.NoError(t, metrics.RegisterDeckhouseControllerMetrics(storage))
	events := repositoryEvents(storage.Grouped())
	ctx := t.Context()
	queue := workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[ctrl.Request]())
	t.Cleanup(queue.ShutDown)
	drain := func() {
		t.Helper()
		require.Equal(t, 1, queue.Len())
		req, shutdown := queue.Get()
		require.False(t, shutdown)
		require.Equal(t, "main", req.Name)
		queue.Done(req)
	}
	update := func(old, next *v1alpha1.PackageRepository) {
		t.Helper()
		events.Update(ctx, event.TypedUpdateEvent[*v1alpha1.PackageRepository]{ObjectOld: old, ObjectNew: next}, queue)
	}
	repo := &v1alpha1.PackageRepository{ObjectMeta: metav1.ObjectMeta{Name: "main", CreationTimestamp: metav1.Unix(100, 0)}}
	repo.Status.Conditions = []metav1.Condition{{Type: v1alpha1.PackageRepositoryConditionLastScanSucceeded, Status: metav1.ConditionFalse}}
	scope := "Unknown"
	read := func(name string) []float64 {
		families, err := storage.Gather()
		require.NoError(t, err)
		var values []float64
		for _, f := range families {
			if f.GetName() != name {
				continue
			}
			for _, m := range f.Metric {
				require.Len(t, m.Label, 2)
				require.Equal(t, metrics.LabelScope, m.Label[1].GetName())
				require.Equal(t, scope, m.Label[1].GetValue())
				require.Equal(t, metrics.LabelRepository, m.Label[0].GetName())
				require.Equal(t, "main", m.Label[0].GetValue())
				values = append(values, m.GetGauge().GetValue())
			}
		}
		return values
	}
	module := v1alpha1.PackageRepositoryStatusPackage{Name: "echo", Type: "Module"}
	app := v1alpha1.PackageRepositoryStatusPackage{Name: "app", Type: "Application"}
	empty := func() {
		t.Helper()
		for _, name := range []string{metrics.PackageRepositoryScanFailed, metrics.PackageRepositoryScanInterval, metrics.PackageRepositoryScanReferenceTimestamp} {
			require.Empty(t, read(name))
		}
	}
	events.Create(ctx, event.TypedCreateEvent[*v1alpha1.PackageRepository]{Object: repo}, queue)
	drain()
	require.Equal(t, []float64{1}, read(metrics.PackageRepositoryScanFailed))
	for _, tc := range []struct {
		want      string
		inventory []v1alpha1.PackageRepositoryStatusPackage
	}{
		{"Application", []v1alpha1.PackageRepositoryStatusPackage{app}},
		{"Mixed", []v1alpha1.PackageRepositoryStatusPackage{module, app}},
		{"Unknown", nil},
		{"Module", []v1alpha1.PackageRepositoryStatusPackage{module}},
	} {
		next := repo.DeepCopy()
		next.Status.Packages = tc.inventory
		update(repo, next)
		require.Zero(t, queue.Len())
		repo = next
		scope = tc.want
		require.Equal(t, []float64{1}, read(metrics.PackageRepositoryScanFailed))
	}
	require.Equal(t, []float64{100}, read(metrics.PackageRepositoryScanReferenceTimestamp))
	require.Equal(t, []float64{defaultScanInterval.Seconds()}, read(metrics.PackageRepositoryScanInterval))
	recovered := repo.DeepCopy()
	last := metav1.Unix(700, 0)
	recovered.Status.LastScanTime = &last
	recovered.Spec.ScanInterval = &metav1.Duration{Duration: time.Minute}
	recovered.Status.Conditions[0].Status = metav1.ConditionTrue
	recovered.Generation++
	update(repo, recovered)
	drain()
	require.Equal(t, []float64{0}, read(metrics.PackageRepositoryScanFailed))
	require.Equal(t, []float64{700}, read(metrics.PackageRepositoryScanReferenceTimestamp))
	require.Equal(t, []float64{minScanInterval.Seconds()}, read(metrics.PackageRepositoryScanInterval))
	failed := recovered.DeepCopy()
	failed.Status.Conditions[0].Status = metav1.ConditionFalse
	update(recovered, failed)
	require.Zero(t, queue.Len(), "reporting a failed scan must not start another scan")
	require.Equal(t, []float64{1}, read(metrics.PackageRepositoryScanFailed))
	terminating := failed.DeepCopy()
	now := metav1.Now()
	terminating.DeletionTimestamp = &now
	update(failed, terminating)
	empty()

	// A missed update before the final delete must also drop all series.
	events.Create(ctx, event.TypedCreateEvent[*v1alpha1.PackageRepository]{Object: repo}, queue)
	drain()
	require.Equal(t, []float64{1}, read(metrics.PackageRepositoryScanFailed))
	events.Delete(ctx, event.TypedDeleteEvent[*v1alpha1.PackageRepository]{Object: repo, DeleteStateUnknown: true}, queue)
	drain()
	empty()
}
