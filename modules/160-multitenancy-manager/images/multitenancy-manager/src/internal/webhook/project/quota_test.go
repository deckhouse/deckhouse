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
	"encoding/json"
	"os"
	"testing"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	admissionv1 "k8s.io/api/admission/v1"
	authenticationv1 "k8s.io/api/authentication/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
	"sigs.k8s.io/yaml"

	"controller/apis/deckhouse.io/v1alpha1"
	"controller/apis/deckhouse.io/v1alpha2"
	"controller/apis/deckhouse.io/v1alpha3"
	"controller/internal/helm"
)

// quotaReviewer answers the SubjectAccessReviews of the right to set the quota of a project, the update
// verb on projects/quota, and records them; other reviews are refused.
type quotaReviewer struct {
	allowed bool
	reviews []authorizationv1.ResourceAttributes
}

func (r *quotaReviewer) create(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
	review, ok := obj.(*authorizationv1.SubjectAccessReview)
	if !ok {
		return c.Create(ctx, obj, opts...)
	}
	attributes := review.Spec.ResourceAttributes
	if attributes != nil && attributes.Group == "deckhouse.io" && attributes.Resource == "projects" && attributes.Subresource == "quota" {
		r.reviews = append(r.reviews, *attributes)
		review.Status.Allowed = r.allowed
	}
	return nil
}

func quotaProject(quota corev1.ResourceList) *v1alpha3.Project {
	return &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "team"}, Spec: v1alpha3.ProjectSpec{Quota: quota}}
}

func TestCheckQuota(t *testing.T) {
	user := authenticationv1.UserInfo{Username: "alice@example.com"}
	pods := corev1.ResourceList{"pods": resource.MustParse("10")}
	tests := []struct {
		name       string
		stored     *v1alpha3.Project
		project    *v1alpha3.Project
		existing   *v1alpha1.ProjectQuotaStatus
		privileged bool
		allowed    bool
		denied     string
		verb       string
		warnings   []string
	}{
		{name: "a new quota needs the right to set the quota", project: quotaProject(pods), allowed: true, verb: "update"},
		{name: "without the right", project: quotaProject(pods), denied: "needs the right to update projects/quota", verb: "update"},
		{name: "a changed quota", stored: quotaProject(corev1.ResourceList{"pods": resource.MustParse("5")}), project: quotaProject(pods), allowed: true, verb: "update"},
		{name: "a cleared quota", stored: quotaProject(pods), project: quotaProject(nil), allowed: true, verb: "update"},
		{name: "an unchanged quota is not checked", stored: quotaProject(pods), project: quotaProject(pods)},
		{name: "the controller is not asked about", project: quotaProject(pods), privileged: true},
		{name: "a ProjectQuotaStatus the controller made", stored: quotaProject(corev1.ResourceList{"pods": resource.MustParse("5")}), project: quotaProject(pods),
			existing: &v1alpha1.ProjectQuotaStatus{ObjectMeta: metav1.ObjectMeta{Name: "team", Labels: map[string]string{v1alpha3.ResourceLabelManagedBy: v1alpha3.ManagedByController}}},
			allowed:  true, verb: "update"},
		{name: "a limit lowered below the usage is allowed with a warning", stored: quotaProject(corev1.ResourceList{"pods": resource.MustParse("20"), "requests.cpu": resource.MustParse("8")}),
			project: quotaProject(corev1.ResourceList{"pods": resource.MustParse("5"), "requests.cpu": resource.MustParse("8")}),
			existing: &v1alpha1.ProjectQuotaStatus{ObjectMeta: metav1.ObjectMeta{Name: "team"},
				Status: v1alpha1.ProjectQuotaStatusStatus{Used: corev1.ResourceList{"pods": resource.MustParse("12"), "requests.cpu": resource.MustParse("9")}}},
			allowed: true, verb: "update",
			warnings: []string{"pods: the limit 5 is below what the project uses, 12; nothing running is evicted, and creating more is denied until the usage is back within the limit"}},
		{name: "the usage of another project", project: quotaProject(pods),
			existing: &v1alpha1.ProjectQuotaStatus{ObjectMeta: metav1.ObjectMeta{Name: "other"}, Status: v1alpha1.ProjectQuotaStatusStatus{Used: corev1.ResourceList{"pods": resource.MustParse("50")}}},
			allowed:  true, verb: "update"},
		{name: "a refused key", project: quotaProject(corev1.ResourceList{"resourcequotas": resource.MustParse("1")}), allowed: true, denied: "quota of the 'team' project is invalid"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reviewer := &quotaReviewer{allowed: tt.allowed}
			builder := newClientBuilder(t)
			if tt.existing != nil {
				builder = builder.WithObjects(tt.existing)
			}
			v := &validator{client: builder.WithInterceptorFuncs(interceptor.Funcs{Create: reviewer.create}).Build()}
			denied, warnings, err := v.checkQuota(context.Background(), user, tt.project, tt.stored, tt.privileged)
			require.NoError(t, err)
			assert.Equal(t, tt.warnings, warnings)
			if tt.denied == "" {
				assert.Empty(t, denied)
			} else {
				assert.Contains(t, denied, tt.denied)
			}
			if tt.verb == "" {
				assert.Empty(t, reviewer.reviews)
				return
			}
			require.Len(t, reviewer.reviews, 1)
			assert.Equal(t, tt.verb, reviewer.reviews[0].Verb)
			assert.Equal(t, "team", reviewer.reviews[0].Name)
		})
	}
}

// newValidatorWithQuotaRight is newValidator whose requester has, or has not, the right to set the quota
// of every project.
func newValidatorWithQuotaRight(t *testing.T, allowed bool, objs ...client.Object) *validator {
	t.Helper()
	helmClient, err := helm.NewRenderOnly("../../../helmlib", logr.Discard())
	require.NoError(t, err)
	reviewer := &quotaReviewer{allowed: allowed}
	return &validator{client: newClientBuilder(t, objs...).WithInterceptorFuncs(interceptor.Funcs{Create: reviewer.create}).Build(), helmClient: helmClient}
}

// writeThrough is a request of a write of the project through the version, with the stored project as
// the old object for an update. subresource is "" or "status".
func writeThrough(t *testing.T, version, subresource string, old, project *v1alpha3.Project) admission.Request {
	t.Helper()
	raw, err := json.Marshal(project)
	require.NoError(t, err)
	req := admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
		Operation:   admissionv1.Create,
		UserInfo:    authenticationv1.UserInfo{Username: "argocd"},
		RequestKind: &metav1.GroupVersionKind{Group: "deckhouse.io", Version: version, Kind: "Project"},
		SubResource: subresource,
		Object:      runtime.RawExtension{Raw: raw},
	}}
	if old != nil {
		oldRaw, err := json.Marshal(old)
		require.NoError(t, err)
		req.Operation = admissionv1.Update
		req.OldObject = runtime.RawExtension{Raw: oldRaw}
	}
	return req
}

// A GitOps tool applies the project through deckhouse.io/v1alpha2 with requests.loadbalancers in its
// resourceQuota parameter, which a template of its own turns into services.loadbalancers. The
// conversion lifts the key into spec.quota, where it is an alias of services.loadbalancers. A write
// through v1alpha2 is checked against the stored project after the round trip
// v1alpha3 -> v1alpha2 -> v1alpha3, which gives spec.quota back as it was (TestQuotaRoundTrip of
// webhooks/conversion/projects_test.py, the same quota), so the old object here is the stored project.
func TestHandle_TheAliasOfLoadBalancers(t *testing.T) {
	raw, err := os.ReadFile("../../helm/testdata/compat177/loadbalancers-from-requests.yaml")
	require.NoError(t, err)
	template := new(v1alpha2.ProjectTemplate)
	require.NoError(t, yaml.Unmarshal(raw, template))
	storedProject := &v1alpha3.Project{
		ObjectMeta: metav1.ObjectMeta{Name: "team"},
		Spec: v1alpha3.ProjectSpec{
			ProjectTemplateName: template.Name,
			Quota: corev1.ResourceList{"requests.cpu": resource.MustParse("4"), "requests.memory": resource.MustParse("8Gi"),
				"requests.loadbalancers": resource.MustParse("10")},
		},
	}
	ctx := context.Background()
	const needsTheRight = "Changing spec.quota of the 'team' project needs the right to update projects/quota of deckhouse.io for it"

	for _, version := range []string{"v1alpha2", "v1alpha3"} {
		t.Run("a create through "+version+" passes with a warning", func(t *testing.T) {
			v := newValidatorWithQuotaRight(t, true, template)
			resp := v.Handle(ctx, writeThrough(t, version, "", nil, storedProject.DeepCopy()))
			require.True(t, resp.Allowed, resp.Result)
			assert.Contains(t, resp.Warnings, "requests.loadbalancers: use services.loadbalancers")
		})

		t.Run("a create through "+version+" with the alias next to its key is refused", func(t *testing.T) {
			v := newValidatorWithQuotaRight(t, true)
			both := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "team"}, Spec: v1alpha3.ProjectSpec{
				Quota: corev1.ResourceList{"requests.loadbalancers": resource.MustParse("10"), "services.loadbalancers": resource.MustParse("5")}}}
			resp := v.Handle(ctx, writeThrough(t, version, "", nil, both))
			require.False(t, resp.Allowed)
			assert.Contains(t, resp.Result.Message, "requests.loadbalancers and services.loadbalancers are the same limit; set one of them")
		})

		t.Run("a create through "+version+" with another key a ResourceQuota refuses is refused", func(t *testing.T) {
			v := newValidatorWithQuotaRight(t, true)
			other := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "team"}, Spec: v1alpha3.ProjectSpec{
				Quota: corev1.ResourceList{"requests.widgets": resource.MustParse("10")}}}
			resp := v.Handle(ctx, writeThrough(t, version, "", nil, other))
			require.False(t, resp.Allowed)
			assert.Equal(t, "The quota of the 'team' project is invalid: requests.widgets: a ResourceQuota does not accept this key", resp.Result.Message)
		})
	}

	// the requester has no right to set the quota from here on
	t.Run("an unchanged apply through v1alpha2 passes without the right", func(t *testing.T) {
		v := newValidatorWithQuotaRight(t, false, template)
		applied := storedProject.DeepCopy()
		applied.Annotations = map[string]string{"kubectl.kubernetes.io/last-applied-configuration": "{}"}
		resp := v.Handle(ctx, writeThrough(t, "v1alpha2", "", storedProject, applied))
		assert.True(t, resp.Allowed, resp.Result)
	})

	t.Run("a change of the quota through v1alpha2 needs the right", func(t *testing.T) {
		v := newValidatorWithQuotaRight(t, false, template)
		changed := storedProject.DeepCopy()
		changed.Spec.Quota["requests.cpu"] = resource.MustParse("8")
		resp := v.Handle(ctx, writeThrough(t, "v1alpha2", "", storedProject, changed))
		require.False(t, resp.Allowed)
		assert.Contains(t, resp.Result.Message, needsTheRight)
	})

	// A write of the status through v1alpha2 makes the same round trip of the spec, which leaves
	// spec.quota as it is: the status webhook has nothing to refuse.
	t.Run("a write of the status through v1alpha2 passes", func(t *testing.T) {
		v := newValidatorWithQuotaRight(t, false, template, storedProject.DeepCopy())
		stored := new(v1alpha3.Project)
		require.NoError(t, v.client.Get(ctx, client.ObjectKey{Name: "team"}, stored))
		written := stored.DeepCopy()
		written.Status.State = v1alpha3.ProjectStateDeployed
		resp := (&statusValidator{validator: v}).Handle(ctx, writeThrough(t, "v1alpha2", "status", stored, written))
		assert.True(t, resp.Allowed, resp.Result)
	})
}
