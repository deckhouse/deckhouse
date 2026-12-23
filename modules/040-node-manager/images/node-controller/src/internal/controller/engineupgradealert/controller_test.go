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
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	deckhousev1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
	"github.com/deckhouse/node-controller/internal/common"
)

func TestUpgradeAvailableNodeChanges(t *testing.T) {
	tests := []struct {
		name         string
		version      string
		trial        bool
		systemType   deckhousev1.SystemType
		group        string
		deleteNode   bool
		deleteConfig bool
		wantSeries   bool
	}{
		{name: "outdated", version: "1.0.0", wantSeries: true},
		{name: "current version changes", version: "1.5.0", wantSeries: true},
		{name: "node relabeled", version: "1.0.0", group: "masters", wantSeries: true},
		{name: "already up to date", version: "2.0.0"},
		{name: "newer version", version: "3.0.0"},
		{name: "trial in progress", version: "1.0.0", trial: true},
		{name: "unknown"},
		{name: "not Deckhouse Engine", version: "1.0.0", systemType: deckhousev1.SystemTypeGenericOS},
		{name: "node deleted", version: "1.0.0", deleteNode: true},
		{name: "NodeConfig deleted", version: "1.0.0", deleteConfig: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			node, config := engineNode("node-a")
			r, c, registry := newTestReconciler(t, engineRelease(), node, config)
			reconcile(t, r, client.ObjectKeyFromObject(node))
			require.Equal(t, []map[string]string{series(node.Name, "workers", "1.0.0", "2.0.0")}, gatherSeries(t, registry))

			ctx := t.Context()

			group := "workers"
			switch {
			case tc.deleteNode:
				require.NoError(t, c.Delete(ctx, node))
			case tc.deleteConfig:
				require.NoError(t, c.Delete(ctx, config))
			case tc.systemType != "":
				node.Labels[common.NodeSystemTypeLabel] = string(tc.systemType)
				require.NoError(t, c.Update(ctx, node))
			case tc.group != "":
				group = tc.group
				node.Labels[common.NodeGroupLabel] = group
				require.NoError(t, c.Update(ctx, node))
			default:
				require.NoError(t, unstructured.SetNestedField(config.Object, tc.version, "status", "engine", "rootfs", "version"))

				if tc.trial {
					require.NoError(t, unstructured.SetNestedField(config.Object, "sha256:"+strings.Repeat("a", 64), "status", "osImage", "trialDigest"))
				}

				require.NoError(t, c.Update(ctx, config))
			}

			reconcile(t, r, client.ObjectKeyFromObject(node))

			if !tc.wantSeries {
				require.Empty(t, gatherSeries(t, registry))
				return
			}

			require.Equal(t, []map[string]string{series(node.Name, group, tc.version, "2.0.0")}, gatherSeries(t, registry))
		})
	}
}

func TestUpgradeAvailableReleaseChanges(t *testing.T) {
	tests := []struct {
		name    string
		version string
		invalid bool
		deleted bool
	}{
		{name: "version changes", version: "3.0.0"},
		{name: "invalid release", invalid: true},
		{name: "release deleted", deleted: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			nodeA, configA := engineNode("node-a")
			nodeB, configB := engineNode("node-b")
			release := engineRelease()
			r, c, registry := newTestReconciler(t, release, nodeA, configA, nodeB, configB)
			reconcile(t, r, engineReleaseKey)
			require.ElementsMatch(t, []map[string]string{
				series(nodeA.Name, "workers", "1.0.0", "2.0.0"), series(nodeB.Name, "workers", "1.0.0", "2.0.0"),
			}, gatherSeries(t, registry))

			switch {
			case tc.deleted:
				require.NoError(t, c.Delete(t.Context(), release))
			case tc.invalid:
				release.Data["osImageDigest"] = "invalid"
				require.NoError(t, c.Update(t.Context(), release))
			default:
				release.Data["version"] = tc.version
				require.NoError(t, c.Update(t.Context(), release))
			}

			reconcile(t, r, engineReleaseKey)

			if tc.invalid || tc.deleted {
				require.Empty(t, gatherSeries(t, registry))
				return
			}

			require.ElementsMatch(t, []map[string]string{
				series(nodeA.Name, "workers", "1.0.0", tc.version), series(nodeB.Name, "workers", "1.0.0", tc.version),
			}, gatherSeries(t, registry))
		})
	}
}

func newTestReconciler(t *testing.T, objects ...client.Object) (*reconciler, client.Client, *prometheus.Registry) {
	t.Helper()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).WithObjects(
		&unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "deckhouse.io/v1alpha1", "kind": "Module", "metadata": map[string]any{"name": "engine"},
			"properties": map[string]any{"source": "deckhouse"}, "status": map[string]any{"phase": "Ready"},
		}},
		&unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "deckhouse.io/v1alpha1", "kind": "ModuleSource", "metadata": map[string]any{"name": "deckhouse"},
			"spec": map[string]any{"registry": map[string]any{"repo": "registry.example.com/modules"}},
		}},
	).Build()
	gauge := newGauge()
	registry := prometheus.NewRegistry()
	require.NoError(t, registry.Register(gauge))

	return &reconciler{apiReader: c, gauge: gauge, nodes: make(map[string]metricLabels)}, c, registry
}

func engineNode(name string) (*corev1.Node, *unstructured.Unstructured) {
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{
		common.NodeGroupLabel: "workers", common.NodeSystemTypeLabel: string(deckhousev1.SystemTypeDeckhouseEngine),
	}}}
	config := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "internal.deckhouse.io/v1alpha1", "kind": "NodeConfig", "metadata": map[string]any{"name": name},
		"status": map[string]any{"engine": map[string]any{"rootfs": map[string]any{"version": "1.0.0"}}},
	}}

	return node, config
}

func engineRelease() *corev1.ConfigMap {
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: engineReleaseKey.Namespace, Name: engineReleaseKey.Name},
		Data:       map[string]string{"version": "2.0.0", "repository": "engine", "osImageDigest": "sha256:" + strings.Repeat("b", 64)},
	}
}

func reconcile(t *testing.T, r *reconciler, key client.ObjectKey) {
	t.Helper()

	result, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: key})
	require.NoError(t, err)
	if key == engineReleaseKey {
		require.Contains(t, []ctrl.Result{
			{RequeueAfter: releaseResyncInterval},
			{RequeueAfter: releaseUnavailableRequeue},
		}, result)
		return
	}
	require.Equal(t, ctrl.Result{}, result)
}

func series(node, group, current, target string) map[string]string {
	return map[string]string{"node": node, "node_group": group, "current_version": current, "target_version": target}
}

func gatherSeries(t *testing.T, registry *prometheus.Registry) []map[string]string {
	t.Helper()

	families, err := registry.Gather()
	require.NoError(t, err)

	var series []map[string]string

	for _, family := range families {
		require.Equal(t, "d8_node_engine_upgrade_available", family.GetName())

		for _, metric := range family.GetMetric() {
			require.NotNil(t, metric.GetGauge())
			require.InDelta(t, 1, metric.GetGauge().GetValue(), 0)

			labels := make(map[string]string, len(metric.GetLabel()))
			for _, pair := range metric.GetLabel() {
				labels[pair.GetName()] = pair.GetValue()
			}

			series = append(series, labels)
		}
	}

	return series
}
