// Copyright 2026 Flant JSC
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

package nelm

import (
	"errors"
	"fmt"
	"testing"

	klient "github.com/flant/kube-client/client"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	discoveryfake "k8s.io/client-go/discovery/fake"
	"k8s.io/client-go/dynamic/fake"
	ktesting "k8s.io/client-go/testing"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/app"
)

func TestScalingLimits(t *testing.T) {
	for _, tc := range []struct{ group, version, kind, resource, field string }{
		{"apps", "v1", "Deployment", "deployments", "replicas"},
		{"apps", "v1", "StatefulSet", "statefulsets", "replicas"},
		{"apps", "v1", "ReplicaSet", "replicasets", "replicas"},
		{"autoscaling", "v2", "HorizontalPodAutoscaler", "horizontalpodautoscalers", "minReplicas"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			t.Setenv(app.EnvEnableResourceRequests, "true")
			client := klient.NewFake(nil)
			s := Service{kube: client}
			gvr := schema.GroupVersionResource{Group: tc.group, Version: tc.version, Resource: tc.resource}
			version := gvr.GroupVersion().String()
			client.Discovery().(*discoveryfake.FakeDiscovery).Resources = []*metav1.APIResourceList{{GroupVersion: version, APIResources: []metav1.APIResource{{Kind: tc.kind, Name: tc.resource, Verbs: metav1.Verbs{"get"}}}}}
			resource := client.Dynamic().Resource(gvr).Namespace("shop")
			check := func(spec, annotation string) error {
				rendered := fmt.Sprintf(`---
# Source: test
---
apiVersion: v1
kind: ConfigMap
metadata: {name: config}
---
apiVersion: %s
kind: %s
metadata:
  name: web
  annotations:
    packages.deckhouse.io/%s: "true"
spec: {%s}
`, version, tc.kind, annotation, spec)
				return s.checkScaling(t.Context(), "shop", fakeApplication{namespace: "shop"}, rendered)
			}
			replicas := func(n int) string { return fmt.Sprintf("%s: %d", tc.field, n) }
			require.NoError(t, check(replicas(3), "scale-down-disabled"))
			require.NoError(t, check(replicas(3), "scale-disabled"))
			obj := &unstructured.Unstructured{Object: map[string]any{
				"apiVersion": version, "kind": tc.kind,
				"metadata": map[string]any{"name": "web", "namespace": "shop"},
				"spec":     map[string]any{tc.field: int64(3)},
			}}
			live, err := resource.Create(t.Context(), obj, metav1.CreateOptions{})
			require.NoError(t, err)
			require.NoError(t, check(replicas(5), "scale-down-disabled"))
			require.NoError(t, unstructured.SetNestedField(live.Object, int64(5), "spec", tc.field))
			_, err = resource.Update(t.Context(), live, metav1.UpdateOptions{})
			require.NoError(t, err)
			require.NoError(t, check(replicas(5), "scale-down-disabled"))
			for _, spec := range []string{replicas(4), replicas(3), ""} {
				err = check(spec, "scale-down-disabled")
				require.ErrorContains(t, err, "to go below 5")
				require.Equal(t, reasonScalingForbidden, err.(*reasonError).Reason())
			}
			require.NoError(t, check(replicas(5), "scale-disabled"))
			for _, spec := range []string{replicas(4), replicas(6), ""} {
				err = check(spec, "scale-disabled")
				require.ErrorContains(t, err, "to change from 5")
				require.Equal(t, reasonScalingForbidden, err.(*reasonError).Reason())
			}
			if tc.field == "minReplicas" {
				require.NoError(t, unstructured.SetNestedField(live.Object, int64(8), "spec", "maxReplicas"))
				_, err = resource.Update(t.Context(), live, metav1.UpdateOptions{})
				require.NoError(t, err)
				require.NoError(t, check("minReplicas: 5, maxReplicas: 8", "scale-disabled"))
				for _, maximum := range []int{7, 9} {
					require.ErrorContains(t, check(fmt.Sprintf("minReplicas: 5, maxReplicas: %d", maximum), "scale-disabled"), "maxReplicas to change from 8")
				}
			}
			require.NoError(t, unstructured.SetNestedField(live.Object, int64(0), "spec", tc.field))
			_, err = resource.Update(t.Context(), live, metav1.UpdateOptions{})
			require.NoError(t, err)
			require.ErrorContains(t, check(replicas(1), "scale-disabled"), "to change from 0")
			client.Dynamic().(*fake.FakeDynamicClient).PrependReactor("get", "*", func(ktesting.Action) (bool, runtime.Object, error) { return true, nil, errors.New("access denied") })
			require.ErrorContains(t, check(replicas(4), "scale-down-disabled"), "access denied")
			require.NoError(t, check(replicas(4), "unrelated"))
			t.Setenv(app.EnvEnableResourceRequests, "false")
			require.NoError(t, check(replicas(4), "scale-down-disabled"))
		})
	}
}

func TestScalingLimitsHPATarget(t *testing.T) {
	t.Setenv(app.EnvEnableResourceRequests, "true")
	client := klient.NewFake(nil)
	s := Service{kube: client}
	client.Discovery().(*discoveryfake.FakeDiscovery).Resources = []*metav1.APIResourceList{
		{GroupVersion: "apps/v1", APIResources: []metav1.APIResource{{Kind: "Deployment", Name: "deployments", Verbs: metav1.Verbs{"get"}}}},
		{GroupVersion: "autoscaling/v2", APIResources: []metav1.APIResource{{Kind: "HorizontalPodAutoscaler", Name: "horizontalpodautoscalers", Verbs: metav1.Verbs{"get"}}}},
	}
	deployments := client.Dynamic().Resource(schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}).Namespace("shop")
	_, err := deployments.Create(t.Context(), &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apps/v1", "kind": "Deployment",
		"metadata": map[string]any{"name": "web", "namespace": "shop"},
		"spec":     map[string]any{"replicas": int64(5)},
	}}, metav1.CreateOptions{})
	require.NoError(t, err)
	check := func(annotation string, minimum, maximum int) error {
		rendered := fmt.Sprintf(`apiVersion: autoscaling/v2
kind: HorizontalPodAutoscaler
metadata:
  name: autoscaler
  annotations:
    packages.deckhouse.io/%s: "true"
spec:
  scaleTargetRef: {apiVersion: apps/v1, kind: Deployment, name: web}
  minReplicas: %d
  maxReplicas: %d
`, annotation, minimum, maximum)
		return s.checkScaling(t.Context(), "shop", fakeApplication{namespace: "shop"}, rendered)
	}
	require.ErrorContains(t, check("scale-down-disabled", 3, 4), "Deployment 'web' to go below 5")
	require.NoError(t, check("scale-down-disabled", 3, 5))
	require.NoError(t, check("scale-disabled", 3, 7))
	require.ErrorContains(t, check("scale-disabled", 6, 7), "to go above 5")
	require.ErrorContains(t, check("scale-disabled", 3, 4), "to go below 5")
}
