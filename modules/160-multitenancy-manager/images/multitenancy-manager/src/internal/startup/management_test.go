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

package startup

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	admissionv1 "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/yaml"

	"controller/apis/deckhouse.io/v1alpha2"
)

func TestManagementGateRequiresAllServingReplicas(t *testing.T) {
	p := corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "current", UID: "one", Labels: map[string]string{"pod-template-hash": "current"}}}
	p.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
	old := p.DeepCopy()
	old.UID = "old"
	old.Name = "old"
	old.Labels["pod-template-hash"] = "old"
	old.DeletionTimestamp = &metav1.Time{Time: time.Now().Add(-time.Hour)}
	endpoint := discoveryv1.EndpointSlice{Endpoints: []discoveryv1.Endpoint{{Conditions: discoveryv1.EndpointConditions{Ready: ptr.To(true)}, TargetRef: &corev1.ObjectReference{UID: p.UID}}}}
	_, err := servingPods(p.Name, []corev1.Pod{p, *old}, []discoveryv1.EndpointSlice{endpoint})
	require.Error(t, err, "PreviousPods timeout must not enable migration")
	_, err = servingPods(p.Name, []corev1.Pod{p}, nil)
	require.Error(t, err)
	_, err = servingPods(p.Name, []corev1.Pod{p}, []discoveryv1.EndpointSlice{endpoint})
	require.NoError(t, err)
	replacement := p.DeepCopy()
	replacement.Name, replacement.UID = "restarting", "second"
	replacement.Status.Conditions = nil
	revision, err := servingPods(p.Name, []corev1.Pod{p}, []discoveryv1.EndpointSlice{endpoint})
	require.NoError(t, err)
	extra := endpoint.DeepCopy()
	extra.Endpoints[0].Conditions.Ready = ptr.To(false)
	extra.Endpoints[0].TargetRef.UID = replacement.UID
	stable, err := servingPods(p.Name, []corev1.Pod{p, *replacement}, []discoveryv1.EndpointSlice{endpoint, *extra})
	require.NoError(t, err)
	require.Equal(t, revision, stable)
	endpoint.Endpoints[0].TargetRef.UID = "old"
	_, err = servingPods(p.Name, []corev1.Pod{p}, []discoveryv1.EndpointSlice{endpoint})
	require.Error(t, err)
}

func TestManagementGateRequiresConvertedProject(t *testing.T) {
	data, err := os.ReadFile("../../../../../crds/projects.yaml")
	require.NoError(t, err)
	crd := new(apiextensionsv1.CustomResourceDefinition)
	require.NoError(t, yaml.Unmarshal(data, crd))
	crd.Spec.Conversion = &apiextensionsv1.CustomResourceConversion{
		Strategy: apiextensionsv1.WebhookConverter,
		Webhook: &apiextensionsv1.WebhookConversion{
			ClientConfig: &apiextensionsv1.WebhookClientConfig{CABundle: []byte("test")},
		},
	}
	for _, version := range crd.Spec.Versions {
		if !version.Served {
			continue
		}
		schema := version.Schema.OpenAPIV3Schema
		require.True(t, managementRules(schema), version.Name)
		partial := schema.DeepCopy()
		for i := range partial.XValidations {
			rule := &partial.XValidations[i].Rule
			*rule = strings.ReplaceAll(*rule, ` && self.spec.projectTemplateName != ""`, "")
		}
		require.False(t, managementRules(partial), "checking only the presence of the template permits an empty name")
		partial.XValidations = nil
		require.False(t, managementRules(partial))
		partial = schema.DeepCopy()
		spec := partial.Properties["spec"]
		spec.AnyOf = nil
		partial.Properties["spec"] = spec
		require.False(t, managementRules(partial))
	}
	scheme := runtime.NewScheme()
	require.NoError(t, apiextensionsv1.AddToScheme(scheme))
	require.NoError(t, admissionv1.AddToScheme(scheme))
	require.NoError(t, v1alpha2.AddToScheme(scheme))
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(crd).Build()
	g := ManagementGate{Reader: c}
	_, err = g.configuration(t.Context())
	require.ErrorContains(t, err, "waiting for a converted Project")
	require.NoError(t, c.Create(t.Context(), &v1alpha2.Project{ObjectMeta: metav1.ObjectMeta{Name: "default"}}))
	// A transient failure must not admit the operation or poison the next check.
	fail := true
	g.Reader = interceptor.NewClient(c, interceptor.Funcs{
		List: func(ctx context.Context, cl client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if _, ok := list.(*v1alpha2.ProjectList); ok && fail {
				fail = false
				return apierrors.NewServiceUnavailable("conversion unavailable")
			}
			return cl.List(ctx, list, opts...)
		},
	})
	_, err = g.configuration(t.Context())
	require.ErrorContains(t, err, "conversion unavailable")
	_, err = g.configuration(t.Context())
	// Conversion now has a sample. The next check requires the webhook configuration.
	require.True(t, apierrors.IsNotFound(err))
	require.ErrorContains(t, err, webhookName)
}
