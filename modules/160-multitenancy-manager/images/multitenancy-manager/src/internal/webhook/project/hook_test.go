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
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	admissionv1 "k8s.io/api/admission/v1"
	authnv1 "k8s.io/api/authentication/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
	"sigs.k8s.io/yaml"

	grantsv1alpha2 "controller/api/v1alpha2"
	"controller/apis/deckhouse.io/v1alpha1"
	"controller/apis/deckhouse.io/v1alpha2"
	"controller/apis/deckhouse.io/v1alpha3"
	"controller/internal/helm"
	nsmanager "controller/internal/manager/namespace"
	projectmanager "controller/internal/manager/project"
	"controller/internal/naming"
	rolebindingwebhook "controller/internal/webhook/rolebinding"
)

func TestValidateStandardFields(t *testing.T) {
	bareMemory := corev1.ResourceList{"requests.memory": resource.MustParse("1073741824")}
	stale := []v1alpha3.Administrator{{Kind: "ServiceAccount", Name: "robot"}}
	bothAdministrators := v1alpha3.ProjectSpec{
		Administrators: []v1alpha3.Administrator{{Kind: "User", Name: "alice"}},
		Parameters:     map[string]any{"administrators": []any{"bob"}},
	}
	bothQuotas := v1alpha3.ProjectSpec{
		Quota:      corev1.ResourceList{"pods": resource.MustParse("10")},
		Parameters: map[string]any{"resourceQuota": "10Gi"},
	}

	cases := []struct {
		name           string
		administrators []v1alpha3.Administrator
		// quota is spec.quota as the request writes it: a Go string is a JSON string, a Go int a
		// JSON number.
		quota      map[string]any
		parameters map[string]any
		// old is the stored project of an update; nil checks the project as a create.
		old *v1alpha3.Project
		// v1alpha2Create checks the project as a create through deckhouse.io/v1alpha2.
		v1alpha2Create bool
		denied         bool
		warned         bool
	}{
		{
			name: "empty is valid",
		},
		{
			name:           "valid administrators and quota",
			administrators: []v1alpha3.Administrator{{Kind: "User", Name: "alice"}, {Kind: "Group", Name: "team"}},
			quota: map[string]any{
				"requests.cpu":    "2",
				"requests.memory": "1Gi",
				"limits.memory":   "512Mi",
				"pods":            "10",
			},
		},
		{
			name: "cpu and pods may be bare numbers",
			quota: map[string]any{
				"requests.cpu": 5,
				"limits.cpu":   "500m",
				"pods":         "10",
			},
		},
		{
			name:  "memory with decimal SI unit is allowed",
			quota: map[string]any{"requests.memory": "1G"},
		},
		{
			name:   "bare memory is denied",
			quota:  map[string]any{"requests.memory": "5"},
			denied: true,
		},
		{
			name:   "bare storage is denied",
			quota:  map[string]any{"requests.storage": "5"},
			denied: true,
		},
		{
			name:   "ephemeral-storage without unit is denied",
			quota:  map[string]any{"requests.ephemeral-storage": "100"},
			denied: true,
		},
		{
			name:   "memory milli suffix is denied",
			quota:  map[string]any{"limits.memory": "1000m"},
			denied: true,
		},
		{
			// the canonical form of 1000000 is 1M, which ends in a unit
			name:   "a bare multiple of a power of 1000 is denied",
			quota:  map[string]any{"requests.memory": "1000000"},
			denied: true,
		},
		{
			name:   "a bare JSON number is denied",
			quota:  map[string]any{"requests.storage": 1000000},
			denied: true,
		},
		{
			name:  "a zero memory or storage needs no unit",
			quota: map[string]any{"requests.storage": "0", "limits.memory": 0},
		},
		{
			name:   "bare memory the stored project already holds",
			quota:  map[string]any{"requests.memory": "1073741824"},
			old:    &v1alpha3.Project{Spec: v1alpha3.ProjectSpec{Quota: bareMemory}},
			warned: true,
		},
		{
			name:   "bare memory the stored project holds in another spelling",
			quota:  map[string]any{"requests.memory": "1073741824000m"},
			old:    &v1alpha3.Project{Spec: v1alpha3.ProjectSpec{Quota: bareMemory}},
			warned: true,
		},
		{
			name: "bare memory next to a key the update changes",
			quota: map[string]any{
				"requests.memory": 1073741824,
				"requests.cpu":    "4",
			},
			old:    &v1alpha3.Project{Spec: v1alpha3.ProjectSpec{Quota: bareMemory}},
			warned: true,
		},
		{
			name:   "bare memory an update sets",
			quota:  map[string]any{"requests.memory": "2147483648"},
			old:    &v1alpha3.Project{Spec: v1alpha3.ProjectSpec{Quota: bareMemory}},
			denied: true,
		},
		{
			name: "bare storage an update adds",
			quota: map[string]any{
				"requests.memory":  "1073741824",
				"requests.storage": "10",
			},
			old:    &v1alpha3.Project{Spec: v1alpha3.ProjectSpec{Quota: bareMemory}},
			denied: true,
		},
		{
			// a manifest of the previous release, created again from a backup or by a GitOps tool
			name: "bare memory and storage of a create through v1alpha2 pass with a warning",
			quota: map[string]any{
				"requests.memory":  5368709120,
				"requests.storage": "10737418240",
			},
			v1alpha2Create: true,
			warned:         true,
		},
		{
			name:           "a unit a create through v1alpha2 writes needs no warning",
			quota:          map[string]any{"requests.memory": "5Gi"},
			v1alpha2Create: true,
		},
		{
			name:  "hugepages count may be bare",
			quota: map[string]any{"requests.hugepages-2Mi": "5"},
		},
		{
			// the conversion carries bare numbers of the resourceQuota parameter over into spec.quota
			name: "bare memory and storage kept unchanged by an update pass with a warning",
			quota: map[string]any{
				"requests.memory":  "5368709120",
				"requests.storage": 10737418240,
			},
			old: &v1alpha3.Project{Spec: v1alpha3.ProjectSpec{Quota: corev1.ResourceList{
				"requests.memory":  resource.MustParse("5368709120"),
				"requests.storage": resource.MustParse("10737418240"),
			}}},
			warned: true,
		},
		{
			name:  "a bare multiple of a power of 1000 kept unchanged by an update passes with a warning",
			quota: map[string]any{"requests.memory": 1000},
			old: &v1alpha3.Project{Spec: v1alpha3.ProjectSpec{
				Quota: corev1.ResourceList{"requests.memory": resource.MustParse("1000")},
			}},
			warned: true,
		},
		{
			name:  "bare memory changed by an update is denied",
			quota: map[string]any{"limits.memory": "6"},
			old: &v1alpha3.Project{Spec: v1alpha3.ProjectSpec{
				Quota: corev1.ResourceList{"limits.memory": resource.MustParse("5")},
			}},
			denied: true,
		},
		{
			name: "bare memory added by an update is denied",
			quota: map[string]any{
				"requests.cpu":    "1",
				"requests.memory": "5",
			},
			old: &v1alpha3.Project{Spec: v1alpha3.ProjectSpec{
				Quota: corev1.ResourceList{"requests.cpu": resource.MustParse("1")},
			}},
			denied: true,
		},
		{
			name:  "bare memory lowered by an update is denied",
			quota: map[string]any{"limits.memory": "4294967296"},
			old: &v1alpha3.Project{Spec: v1alpha3.ProjectSpec{
				Quota: corev1.ResourceList{"limits.memory": resource.MustParse("5368709120")},
			}},
			denied: true,
		},
		{
			// 0 reads the same in every unit, so it needs none even under a key the stored quota lacks
			name:  "a bare zero added by an update needs no unit",
			quota: map[string]any{"requests.memory": "0"},
			old: &v1alpha3.Project{Spec: v1alpha3.ProjectSpec{
				Quota: corev1.ResourceList{"requests.cpu": resource.MustParse("1")},
			}},
		},
		{
			name:           "invalid administrator kind",
			administrators: []v1alpha3.Administrator{{Kind: "ServiceAccount", Name: "robot"}},
			denied:         true,
		},
		{
			name:           "empty administrator name",
			administrators: []v1alpha3.Administrator{{Kind: "User", Name: ""}},
			denied:         true,
		},
		{
			name:           "an administrator the stored project already has",
			administrators: append([]v1alpha3.Administrator{{Kind: "User", Name: "alice"}}, stale...),
			old:            &v1alpha3.Project{Spec: v1alpha3.ProjectSpec{Administrators: stale}},
		},
		{
			name:           "an invalid administrator an update adds",
			administrators: append([]v1alpha3.Administrator{{Kind: "Robot", Name: "r2"}}, stale...),
			old:            &v1alpha3.Project{Spec: v1alpha3.ProjectSpec{Administrators: stale}},
			denied:         true,
		},
		{
			name:           "administrators next to the parameter they replace",
			administrators: []v1alpha3.Administrator{{Kind: "User", Name: "alice"}},
			parameters:     map[string]any{"administrators": []any{"bob"}},
			denied:         true,
		},
		{
			name:           "an empty administrators list next to the parameter",
			administrators: []v1alpha3.Administrator{},
			parameters:     map[string]any{"administrators": []any{map[string]any{"subject": "User", "name": "bob"}}},
			denied:         true,
		},
		{
			name:       "quota next to the parameter it replaces",
			quota:      map[string]any{"pods": "10"},
			parameters: map[string]any{"resourceQuota": map[string]any{"pods": "1", "scopes": []any{"BestEffort"}}},
			denied:     true,
		},
		{
			name:       "an empty quota next to the parameter",
			quota:      map[string]any{},
			parameters: map[string]any{"resourceQuota": "10Gi"},
			denied:     true,
		},
		{
			name:           "administrators next to the parameter as the stored project has them",
			administrators: bothAdministrators.Administrators,
			parameters:     bothAdministrators.Parameters,
			old:            &v1alpha3.Project{Spec: *bothAdministrators.DeepCopy()},
		},
		{
			name:       "a quota next to the parameter as the stored project has them",
			quota:      map[string]any{"pods": "10"},
			parameters: bothQuotas.Parameters,
			old:        &v1alpha3.Project{Spec: *bothQuotas.DeepCopy()},
		},
		{
			name:           "administrators an update changes next to the parameter",
			administrators: []v1alpha3.Administrator{{Kind: "User", Name: "carol"}},
			parameters:     bothAdministrators.Parameters,
			old:            &v1alpha3.Project{Spec: *bothAdministrators.DeepCopy()},
			denied:         true,
		},
		{
			name:       "a parameter an update changes next to the quota",
			quota:      map[string]any{"pods": "10"},
			parameters: map[string]any{"resourceQuota": "20Gi"},
			old:        &v1alpha3.Project{Spec: *bothQuotas.DeepCopy()},
			denied:     true,
		},
		{
			// nil and an empty list compare equal, and only one of them is set
			name:           "an empty administrators list an update adds next to the parameter",
			administrators: []v1alpha3.Administrator{},
			parameters:     map[string]any{"administrators": []any{"bob"}},
			old:            &v1alpha3.Project{Spec: v1alpha3.ProjectSpec{Parameters: map[string]any{"administrators": []any{"bob"}}}},
			denied:         true,
		},
		{
			name:           "standard fields next to null parameters",
			administrators: []v1alpha3.Administrator{{Kind: "User", Name: "alice"}},
			quota:          map[string]any{"pods": "10"},
			parameters:     map[string]any{"administrators": nil, "resourceQuota": nil},
		},
		{
			name:       "parameters without standard fields",
			parameters: map[string]any{"administrators": []any{"bob"}, "resourceQuota": "10Gi"},
		},
		{
			name:           "administrators next to a quota left in the parameters",
			administrators: []v1alpha3.Administrator{{Kind: "User", Name: "alice"}},
			parameters:     map[string]any{"resourceQuota": "10Gi"},
		},
		{
			name:           "a line separator in an administrator name",
			administrators: []v1alpha3.Administrator{{Kind: "User", Name: "alice\u2028x"}},
			denied:         true,
		},
		{
			name:           "a paragraph separator in an administrator name",
			administrators: []v1alpha3.Administrator{{Kind: "Group", Name: "team\u2029x"}},
			denied:         true,
		},
		{
			name:           "a next line character in an administrator name",
			administrators: []v1alpha3.Administrator{{Kind: "User", Name: "alice\u0085x"}},
			denied:         true,
		},
		{
			name:           "a C1 control in an administrator name",
			administrators: []v1alpha3.Administrator{{Kind: "User", Name: "alice\u0080x"}},
			denied:         true,
		},
		{
			name:           "a control sequence introducer in an administrator name",
			administrators: []v1alpha3.Administrator{{Kind: "Group", Name: "team\u009bx"}},
			denied:         true,
		},
		{
			name:           "a no-break space in an administrator name",
			administrators: []v1alpha3.Administrator{{Kind: "User", Name: "alice\u00a0x"}},
		},
		{
			// the conversion lifts a name the schema of a v1alpha2 template let in
			name:           "a line separator in a name an update keeps passes with a warning",
			administrators: []v1alpha3.Administrator{{Kind: "User", Name: "bob"}, {Kind: "User", Name: "alice\u2028x"}},
			old:            &v1alpha3.Project{Spec: v1alpha3.ProjectSpec{Administrators: []v1alpha3.Administrator{{Kind: "User", Name: "alice\u2028x"}}}},
			warned:         true,
		},
		{
			name:           "a line separator in a name an update adds is denied",
			administrators: []v1alpha3.Administrator{{Kind: "User", Name: "bob"}, {Kind: "User", Name: "alice\u2028x"}},
			old:            &v1alpha3.Project{Spec: v1alpha3.ProjectSpec{Administrators: []v1alpha3.Administrator{{Kind: "User", Name: "bob"}}}},
			denied:         true,
		},
		{
			// the stored project has the name, but not this administrator
			name:           "a line separator in a name an update moves to another kind is denied",
			administrators: []v1alpha3.Administrator{{Kind: "Group", Name: "alice\u2028x"}},
			old:            &v1alpha3.Project{Spec: v1alpha3.ProjectSpec{Administrators: []v1alpha3.Administrator{{Kind: "User", Name: "alice\u2028x"}}}},
			denied:         true,
		},
		{
			// the controller acts as the users under the prefix, and an administrator of this project
			// would hand the user of another one the rights of an administrator here
			name:           "the user of another project as an administrator is denied",
			administrators: []v1alpha3.Administrator{{Kind: "User", Name: naming.ProjectUser("victim")}},
			denied:         true,
		},
		{
			name:           "a group under the reserved prefix as an administrator is denied",
			administrators: []v1alpha3.Administrator{{Kind: "Group", Name: naming.ReservedUserPrefix + "anything"}},
			denied:         true,
		},
		{
			name:           "a name that only starts like the reserved prefix",
			administrators: []v1alpha3.Administrator{{Kind: "Group", Name: "system:multitenancy-manager-team"}},
		},
		{
			name:           "an update that adds the user of another project is denied",
			administrators: []v1alpha3.Administrator{{Kind: "User", Name: "bob"}, {Kind: "User", Name: naming.ProjectUser("victim")}},
			old:            &v1alpha3.Project{Spec: v1alpha3.ProjectSpec{Administrators: []v1alpha3.Administrator{{Kind: "User", Name: "bob"}}}},
			denied:         true,
		},
		{
			name:           "the user of another project the stored project names passes with a warning",
			administrators: []v1alpha3.Administrator{{Kind: "User", Name: naming.ProjectUser("victim")}},
			old: &v1alpha3.Project{Spec: v1alpha3.ProjectSpec{
				Administrators: []v1alpha3.Administrator{{Kind: "User", Name: naming.ProjectUser("victim")}},
			}},
			warned: true,
		},
		{
			// a Helm text renders the parameter into the subjects of objects the controller applies
			name:       "the user of another project in the administrators parameter is denied",
			parameters: map[string]any{"administrators": []any{map[string]any{"subject": "User", "name": naming.ProjectUser("victim")}}},
			denied:     true,
		},
		{
			name:       "the user of another project in the administrators parameter the stored project has passes with a warning",
			parameters: map[string]any{"administrators": []any{map[string]any{"subject": "User", "name": naming.ProjectUser("victim")}}},
			old: &v1alpha3.Project{Spec: v1alpha3.ProjectSpec{Parameters: map[string]any{
				"administrators": []any{map[string]any{"subject": "User", "name": naming.ProjectUser("victim")}},
			}}},
			warned: true,
		},
		{
			name:       "other users in the administrators parameter",
			parameters: map[string]any{"administrators": []any{map[string]any{"subject": "User", "name": "alice"}}},
		},
		{
			name:           "a kept name does not let a bare memory value through",
			administrators: []v1alpha3.Administrator{{Kind: "User", Name: "alice\u2028x"}},
			quota:          map[string]any{"requests.memory": "5"},
			old:            &v1alpha3.Project{Spec: v1alpha3.ProjectSpec{Administrators: []v1alpha3.Administrator{{Kind: "User", Name: "alice\u2028x"}}}},
			denied:         true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(map[string]any{"spec": map[string]any{
				"administrators": tc.administrators,
				"quota":          tc.quota,
				"parameters":     tc.parameters,
			}})
			require.NoError(t, err)
			project := new(v1alpha3.Project)
			require.NoError(t, json.Unmarshal(raw, project))
			spellings, err := quotaSpellings(raw)
			require.NoError(t, err)

			msg, warnings := validateStandardFields(project, spellings, tc.old, tc.v1alpha2Create)
			if tc.denied {
				assert.NotEmpty(t, msg)
			} else {
				assert.Empty(t, msg)
			}
			if tc.warned {
				assert.NotEmpty(t, warnings)
			} else {
				assert.Empty(t, warnings)
			}
		})
	}
}

// The unit rule reads a quota value as the request writes it. The parsed Quantity would not do: its
// canonical form of a bare 1000 is 1k and of a bare 5000000 is 5M, and both end in a unit.
func TestHasByteUnitSuffix(t *testing.T) {
	cases := []struct {
		name    string
		value   string // the JSON of a spec.quota value
		hasUnit bool
	}{
		{name: "a string of digits", value: `"1000"`},
		{name: "a string of digits that reads 5M in canonical form", value: `"5000000"`},
		{name: "a lowercase exponent", value: `"1e3"`},
		{name: "an uppercase exponent", value: `"1E6"`},
		{name: "a string of digits that is no multiple of 1000", value: `"2048"`},
		{name: "a JSON number", value: `1000`},
		{name: "a JSON number that is no multiple of 1000", value: `2048`},
		{name: "a decimal kilo", value: `"1k"`, hasUnit: true},
		{name: "a binary kilo", value: `"1Ki"`, hasUnit: true},
		{name: "a decimal mega", value: `"5M"`, hasUnit: true},
		{name: "a binary mega", value: `"512Mi"`, hasUnit: true},
		{name: "a fraction of a binary giga", value: `"1.5Gi"`, hasUnit: true},
		{name: "a unit with spaces around it, which Quantity trims", value: `" 5Gi "`, hasUnit: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spellings, err := quotaSpellings([]byte(`{"spec":{"quota":{"requests.memory":` + tc.value + `}}}`))
			require.NoError(t, err)
			assert.Equal(t, tc.hasUnit, hasByteUnitSuffix(spellings["requests.memory"]))
		})
	}
}

func newValidator(t *testing.T, objs ...client.Object) *validator {
	t.Helper()
	// the chart the controller ships, so a test renders what the webhook renders in the cluster
	helmClient, err := helm.NewRenderOnly("../../../helmlib", logr.Discard())
	require.NoError(t, err)
	// the requester may write the ProjectQuotaStatus of every project unless a test says otherwise
	reviewer := &quotaReviewer{allowed: true}
	return &validator{client: newClientBuilder(t, objs...).WithInterceptorFuncs(interceptor.Funcs{Create: reviewer.create}).Build(), helmClient: helmClient}
}

func newClientBuilder(t *testing.T, objs ...client.Object) *fake.ClientBuilder {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{
		corev1.AddToScheme, authorizationv1.AddToScheme, v1alpha1.AddToScheme, v1alpha2.AddToScheme, v1alpha3.AddToScheme, grantsv1alpha2.AddToScheme,
	} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...)
}

// The template is read at v1alpha2, and projected onto the legacy shape only for the Helm render. A
// read at v1alpha1 loses the structured fields, and while that version was not served every project
// write was denied with "no matches for kind ProjectTemplate in version deckhouse.io/v1alpha1".
func TestProjectTemplateByName(t *testing.T) {
	schema := map[string]any{"type": "object"}
	stored := &v1alpha2.ProjectTemplate{
		ObjectMeta: metav1.ObjectMeta{Name: "simple"},
		Spec: v1alpha2.ProjectTemplateSpec{
			Description:      "a template",
			ParametersSchema: v1alpha2.ParametersSchema{OpenAPIV3Schema: schema},
		},
	}

	v := newValidator(t, stored)

	template, err := v.projectTemplateByName(context.Background(), "simple")
	require.NoError(t, err)
	require.NotNil(t, template, "the template was not found at the storage version")
	assert.Equal(t, "a template", template.Spec.Description)
	assert.Equal(t, schema, template.Spec.ParametersSchema.OpenAPIV3Schema)

	missing, err := v.projectTemplateByName(context.Background(), "absent")
	require.NoError(t, err)
	assert.Nil(t, missing)
}

func projectWithParameters(parameters map[string]any) *v1alpha3.Project {
	return &v1alpha3.Project{
		ObjectMeta: metav1.ObjectMeta{Name: "foo"},
		Spec:       v1alpha3.ProjectSpec{Parameters: parameters},
	}
}

func updateRequest(t *testing.T, user string, old, updated *v1alpha3.Project) admission.Request {
	t.Helper()
	oldRaw, err := json.Marshal(old)
	require.NoError(t, err)
	newRaw, err := json.Marshal(updated)
	require.NoError(t, err)
	return admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
		Operation: admissionv1.Update,
		UserInfo:  authnv1.UserInfo{Username: user},
		Object:    runtime.RawExtension{Raw: newRaw},
		OldObject: runtime.RawExtension{Raw: oldRaw},
	}}
}

// An ordinary project remains editable.
func TestHandle_ProjectSpecIsUserEditable(t *testing.T) {
	v := newValidator(t)
	ctx := context.Background()

	old := projectWithParameters(map[string]any{"namespace": map[string]any{"labels": map[string]any{"a": "1"}}})
	updated := projectWithParameters(map[string]any{"namespace": map[string]any{"labels": map[string]any{"a": "2"}}})

	resp := v.Handle(ctx, updateRequest(t, "alice", old, updated))
	assert.True(t, resp.Allowed)
}

// The down-conversion writes a standard field over the parameter it was lifted from, so a v1alpha3
// client that sets both is refused on create and on update, before the template is even looked up.
func TestHandle_StandardFieldNextToItsParameter(t *testing.T) {
	v := newValidator(t)
	ctx := context.Background()

	old := projectWithParameters(map[string]any{"administrators": []any{"bob"}})
	updated := old.DeepCopy()
	updated.Spec.Administrators = []v1alpha3.Administrator{{Kind: "User", Name: "alice"}}

	resp := v.Handle(ctx, updateRequest(t, "alice", old, updated))
	assert.False(t, resp.Allowed)
	assert.Contains(t, resp.Result.Message, "spec.administrators and spec.parameters.administrators cannot both be set")

	created := projectWithParameters(map[string]any{"resourceQuota": map[string]any{"requests": map[string]any{"cpu": "1"}}})
	created.Spec.Quota = corev1.ResourceList{"requests.cpu": resource.MustParse("1")}
	raw, err := json.Marshal(created)
	require.NoError(t, err)
	resp = v.Handle(ctx, admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
		Operation: admissionv1.Create,
		UserInfo:  authnv1.UserInfo{Username: "alice"},
		Object:    runtime.RawExtension{Raw: raw},
	}})
	assert.False(t, resp.Allowed)
	assert.Contains(t, resp.Result.Message, "spec.quota and spec.parameters.resourceQuota cannot both be set")

	// the parameter alone is allowed
	resp = v.Handle(ctx, updateRequest(t, "alice", old, old))
	assert.True(t, resp.Allowed, resp.Result)
}

// The up-conversion lifts what an older release accepted, such as a memory quota without a unit, into
// the standard fields. An update of anything else has to go through, and only what an update changes
// is checked. A stored project that does not decode leaves the update to be checked in full. A user's
// update decodes the stored project earlier, for the checks of the project's own labels, so the case
// is one of the controller.
func TestHandle_UpdateKeepsWhatTheStoredProjectHolds(t *testing.T) {
	v := newValidator(t)
	ctx := context.Background()

	old := projectWithParameters(map[string]any{"networkPolicy": "Isolated"})
	old.Spec.Quota = corev1.ResourceList{"requests.memory": resource.MustParse("1073741824")}
	edited := old.DeepCopy()
	edited.Spec.Description = "edited"
	edited.Labels = map[string]string{"team": "backend"}

	resp := v.Handle(ctx, updateRequest(t, "alice", old, edited))
	assert.True(t, resp.Allowed, resp.Result)
	require.Len(t, resp.Warnings, 1)
	assert.Contains(t, resp.Warnings[0], "requests.memory is 1073741824 without a unit suffix")

	changed := edited.DeepCopy()
	changed.Spec.Quota["requests.memory"] = resource.MustParse("2147483648")
	resp = v.Handle(ctx, updateRequest(t, "alice", old, changed))
	assert.False(t, resp.Allowed)
	assert.Contains(t, resp.Result.Message, "requests.memory must include a unit suffix")

	undecodable := updateRequest(t, rolebindingwebhook.ControllerServiceAccount, old, edited)
	undecodable.OldObject.Raw = []byte(`{"metadata":{"name":"foo"},"spec":{"quota":{"requests.memory":"lots"}}}`)
	resp = v.Handle(ctx, undecodable)
	assert.False(t, resp.Allowed)
	assert.Contains(t, resp.Result.Message, "requests.memory must include a unit suffix")
}

// A project written with administrators and resourceQuota in its parameters, on a template whose
// schema requires both, comes out of the conversion with the two in its standard fields and with
// the bare byte counts it was written with. Writing it back unchanged, as a GitOps re-apply does,
// has to pass; a new bare byte count does not.
func TestHandle_UpdateOfAProjectFromTheParametersLayout(t *testing.T) {
	const schema = `
type: object
required: [administrators, resourceQuota]
properties:
  administrators:
    type: array
    items:
      type: object
      required: [subject, name]
      properties:
        subject: {type: string, enum: [User, Group]}
        name: {type: string, minLength: 1}
  resourceQuota:
    type: object
    properties:
      requests:
        type: object
        properties:
          memory:
            oneOf:
              - {type: number}
              - {type: string}
`
	openAPI := map[string]any{}
	require.NoError(t, yaml.Unmarshal([]byte(schema), &openAPI))
	template := &v1alpha2.ProjectTemplate{
		ObjectMeta: metav1.ObjectMeta{Name: "custom"},
		Spec:       v1alpha2.ProjectTemplateSpec{ParametersSchema: v1alpha2.ParametersSchema{OpenAPIV3Schema: openAPI}},
	}
	old := &v1alpha3.Project{
		ObjectMeta: metav1.ObjectMeta{Name: "team"},
		Spec: v1alpha3.ProjectSpec{
			ProjectTemplateName: "custom",
			Administrators:      []v1alpha3.Administrator{{Kind: "User", Name: "alice"}},
			Quota:               corev1.ResourceList{"requests.memory": resource.MustParse("5368709120")},
		},
	}
	v := newValidator(t, template)

	t.Run("the unchanged project passes with a warning", func(t *testing.T) {
		resp := v.Handle(context.Background(), updateRequest(t, "alice", old, old.DeepCopy()))
		assert.True(t, resp.Allowed, resp.Result)
		assert.NotEmpty(t, resp.Warnings)
	})

	t.Run("a new bare byte count is denied", func(t *testing.T) {
		updated := old.DeepCopy()
		updated.Spec.Quota["requests.memory"] = resource.MustParse("6442450944")
		resp := v.Handle(context.Background(), updateRequest(t, "alice", old, updated))
		assert.False(t, resp.Allowed)
		assert.Contains(t, resp.Result.Message, "requests.memory must include a unit suffix")
	})

	t.Run("a byte count with a unit passes without a warning", func(t *testing.T) {
		updated := old.DeepCopy()
		updated.Spec.Quota["requests.memory"] = resource.MustParse("6Gi")
		resp := v.Handle(context.Background(), updateRequest(t, "alice", old, updated))
		assert.True(t, resp.Allowed, resp.Result)
		assert.Empty(t, resp.Warnings)
	})
}

// The unit rule reads spec.quota as the request writes it, a JSON number or a string, and not as
// the parsed Quantity prints it: there a bare 1000000 reads 1M and a bare 1000 reads 1k. A request
// that writes such a value anew is refused, and one that leaves it as it was passes with a warning
// that names the value as written. A bare 0 reads the same in every unit and needs none.
func TestHandle_BareByteQuotaAsWritten(t *testing.T) {
	request := func(operation admissionv1.Operation, old, updated string) admission.Request {
		req := admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
			Operation: operation,
			UserInfo:  authnv1.UserInfo{Username: "alice"},
			Object:    runtime.RawExtension{Raw: []byte(updated)},
		}}
		if old != "" {
			req.OldObject = runtime.RawExtension{Raw: []byte(old)}
		}
		return req
	}
	project := func(memory string) string {
		return `{"metadata":{"name":"team"},"spec":{"quota":{"requests.memory":` + memory + `}}}`
	}
	v := newValidator(t)

	for _, memory := range []string{`1000000`, `"1000000"`} {
		t.Run("a new bare "+memory+" is refused", func(t *testing.T) {
			resp := v.Handle(context.Background(), request(admissionv1.Create, "", project(memory)))
			assert.False(t, resp.Allowed)
			assert.Contains(t, resp.Result.Message, "requests.memory must include a unit suffix")

			resp = v.Handle(context.Background(), request(admissionv1.Update, project(`"1Gi"`), project(memory)))
			assert.False(t, resp.Allowed)
			assert.Contains(t, resp.Result.Message, "requests.memory must include a unit suffix")
		})
	}

	t.Run("an unchanged bare 1000 passes with a warning", func(t *testing.T) {
		resp := v.Handle(context.Background(), request(admissionv1.Update, project(`1000`), project(`1000`)))
		assert.True(t, resp.Allowed, resp.Result)
		require.Len(t, resp.Warnings, 1)
		assert.Contains(t, resp.Warnings[0], "requests.memory is 1000 without a unit suffix")
	})

	t.Run("a unit passes without a warning", func(t *testing.T) {
		resp := v.Handle(context.Background(), request(admissionv1.Update, project(`1000`), project(`"1k"`)))
		assert.True(t, resp.Allowed, resp.Result)
		assert.Empty(t, resp.Warnings)
	})

	for _, memory := range []string{`0`, `"0"`} {
		t.Run("a new bare "+memory+" passes without a warning", func(t *testing.T) {
			resp := v.Handle(context.Background(), request(admissionv1.Create, "", project(memory)))
			assert.True(t, resp.Allowed, resp.Result)
			assert.Empty(t, resp.Warnings)
		})
	}

	// The resourceQuota parameter of a v1alpha2 project took bare numbers, and the conversion lifts
	// them into spec.quota as they are. A create through v1alpha2, as a restore from a backup or a
	// GitOps tool that creates the project again writes it, passes with a warning. An update through
	// v1alpha2 that sets a new one does not.
	throughV1alpha2 := func(req admission.Request) admission.Request {
		req.RequestKind = &metav1.GroupVersionKind{Group: "deckhouse.io", Version: "v1alpha2", Kind: "Project"}
		return req
	}
	for _, memory := range []string{`1000000`, `"1000000"`} {
		t.Run("a bare "+memory+" a create through v1alpha2 writes passes with a warning", func(t *testing.T) {
			resp := v.Handle(context.Background(), throughV1alpha2(request(admissionv1.Create, "", project(memory))))
			assert.True(t, resp.Allowed, resp.Result)
			require.Len(t, resp.Warnings, 1)
			assert.Contains(t, resp.Warnings[0], "requests.memory is 1000000 without a unit suffix")
			assert.Contains(t, resp.Warnings[0], "created through deckhouse.io/v1alpha2")

			resp = v.Handle(context.Background(), throughV1alpha2(request(admissionv1.Update, project(`"1Gi"`), project(memory))))
			assert.False(t, resp.Allowed)
			assert.Contains(t, resp.Result.Message, "requests.memory must include a unit suffix")
		})
	}
}

func TestHandle_CreateOverExistingNamespace(t *testing.T) {
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "foo"}}
	v := newValidator(t, ns)
	ctx := context.Background()

	createReq := func(user string, labels map[string]string) admission.Request {
		project := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "foo", Labels: labels}}
		raw, err := json.Marshal(project)
		require.NoError(t, err)
		return admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
			Operation: admissionv1.Create,
			UserInfo:  authnv1.UserInfo{Username: user},
			Object:    runtime.RawExtension{Raw: raw},
		}}
	}

	// the controller adopts an existing namespace into a project of its own
	resp := v.Handle(ctx, createReq(rolebindingwebhook.ControllerServiceAccount, nil))
	assert.True(t, resp.Allowed)

	// a regular user creating a project that collides with an existing namespace is denied
	resp = v.Handle(ctx, createReq("alice", nil))
	assert.False(t, resp.Allowed)
	assert.Contains(t, resp.Result.Message, "a namespace with its name exists")
}

// The name rules the webhook enforces on create. The platform prefixes are reserved. Of the
// "<project>-*" names only the ones a ProjectNamespace has claimed are taken: any other such name is
// a separate project, and the webhook lets it through with a warning that says so, because it reads
// like an additional namespace of the other project and is not one.
func TestHandle_ProjectNameValidation(t *testing.T) {
	createReq := func(t *testing.T, name string) admission.Request {
		t.Helper()
		project := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: name}}
		raw, err := json.Marshal(project)
		require.NoError(t, err)
		return admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
			Operation: admissionv1.Create,
			UserInfo:  authnv1.UserInfo{Username: "alice"},
			Object:    runtime.RawExtension{Raw: raw},
		}}
	}
	project := func(name string) *v1alpha3.Project {
		return &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: name}}
	}

	t.Run("platform prefixes are reserved", func(t *testing.T) {
		v := newValidator(t)
		for _, name := range []string{"d8-system", "d8-foo", "kube-system", "kube-foo"} {
			resp := v.Handle(context.Background(), createReq(t, name))
			assert.False(t, resp.Allowed, name)
			assert.Contains(t, resp.Result.Message, "cannot start with 'd8-' or 'kube-'", name)
		}
	})

	t.Run("a name under an existing project's name is a separate project, with a warning", func(t *testing.T) {
		v := newValidator(t, project("foo"))
		resp := v.Handle(context.Background(), createReq(t, "foo-bar"))
		require.True(t, resp.Allowed, resp.Result)
		require.Len(t, resp.Warnings, 1)
		assert.Contains(t, resp.Warnings[0], `Project "foo-bar" is not an additional namespace of project "foo"`)
		assert.Contains(t, resp.Warnings[0], `create a ProjectNamespace in the "foo" namespace`)
	})

	t.Run("every project whose name the new one extends is named", func(t *testing.T) {
		v := newValidator(t, project("foo-bar"), project("foo"))
		resp := v.Handle(context.Background(), createReq(t, "foo-bar-baz"))
		require.True(t, resp.Allowed, resp.Result)
		require.Len(t, resp.Warnings, 2)
		assert.Contains(t, resp.Warnings[0], `additional namespace of project "foo"`)
		assert.Contains(t, resp.Warnings[1], `additional namespace of project "foo-bar"`)
	})

	t.Run("the warning comes with a project on a template as well", func(t *testing.T) {
		template := &v1alpha2.ProjectTemplate{
			ObjectMeta: metav1.ObjectMeta{Name: "team"},
			Spec: v1alpha2.ProjectTemplateSpec{
				ParametersSchema: v1alpha2.ParametersSchema{OpenAPIV3Schema: map[string]any{"type": "object"}},
			},
		}
		v := newValidator(t, project("foo"), template)
		created := project("foo-bar")
		created.Spec.ProjectTemplateName = "team"
		raw, err := json.Marshal(created)
		require.NoError(t, err)
		resp := v.Handle(context.Background(), admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
			Operation: admissionv1.Create,
			UserInfo:  authnv1.UserInfo{Username: "alice"},
			Object:    runtime.RawExtension{Raw: raw},
		}})
		require.True(t, resp.Allowed, resp.Result)
		require.Len(t, resp.Warnings, 1)
		assert.Contains(t, resp.Warnings[0], `additional namespace of project "foo"`)
	})

	t.Run("a name that existing projects extend is allowed, with a warning naming them", func(t *testing.T) {
		v := newValidator(t, project("foo-qux"), project("foo-bar"))
		resp := v.Handle(context.Background(), createReq(t, "foo"))
		require.True(t, resp.Allowed, resp.Result)
		require.Len(t, resp.Warnings, 1)
		assert.Contains(t, resp.Warnings[0], `named like additional namespaces of project "foo" are separate projects: "foo-bar", "foo-qux"`)
	})

	t.Run("a virtual project has no additional namespaces to be confused with", func(t *testing.T) {
		virtual := project(projectmanager.DefaultProjectName)
		virtual.Labels = map[string]string{v1alpha3.ProjectLabelVirtualProject: "true"}
		v := newValidator(t, virtual)
		resp := v.Handle(context.Background(), createReq(t, projectmanager.DefaultProjectName+"-apps"))
		assert.True(t, resp.Allowed, resp.Result)
		assert.Empty(t, resp.Warnings)
	})

	t.Run("a name a ProjectNamespace has claimed is refused", func(t *testing.T) {
		// The ProjectNamespace claims "foo-bar" the moment it is created; the namespace appears only
		// when the controller gets to it, so there is no namespace to find yet.
		claim := &v1alpha3.ProjectNamespace{
			ObjectMeta: metav1.ObjectMeta{Name: "cache", Namespace: "foo"},
			Spec:       v1alpha3.ProjectNamespaceSpec{Name: "bar"},
		}
		v := newValidator(t, project("foo"), claim)
		resp := v.Handle(context.Background(), createReq(t, "foo-bar"))
		assert.False(t, resp.Allowed)
		assert.Contains(t, resp.Result.Message, "the 'cache' ProjectNamespace of the 'foo' project claims a namespace with its name")
	})

	t.Run("a claim the cache has not seen yet is read from the API server", func(t *testing.T) {
		// A GitOps sync applies a ProjectNamespace and a Project under its resulting name one after
		// the other, so the claim may reach the API server before the cache of the webhook.
		claim := &v1alpha3.ProjectNamespace{
			ObjectMeta: metav1.ObjectMeta{Name: "cache", Namespace: "foo"},
			Spec:       v1alpha3.ProjectNamespaceSpec{Name: "bar"},
		}
		cached := newValidator(t, project("foo"))
		live := newValidator(t, project("foo"), claim)
		v := &validator{client: cached.client, reader: live.client}
		resp := v.Handle(context.Background(), createReq(t, "foo-bar"))
		assert.False(t, resp.Allowed)
		assert.Contains(t, resp.Result.Message, "the 'cache' ProjectNamespace of the 'foo' project claims a namespace with its name")
	})

	t.Run("an unrelated name is allowed beside both, without a warning", func(t *testing.T) {
		v := newValidator(t, project("foo"))
		resp := v.Handle(context.Background(), createReq(t, "foobar"))
		assert.True(t, resp.Allowed, resp.Result)
		assert.Empty(t, resp.Warnings)
	})
}

// A binding can still name the ServiceAccounts of a namespace that is gone, a deleted additional
// namespace for one. A project under that name would hand them to its creator, so the name is refused
// until the subjects are removed, and the refusal names neither the binding nor its project.
func TestHandle_NameAStoredBindingGrantsTo(t *testing.T) {
	createReq := func(t *testing.T, user, name string) admission.Request {
		t.Helper()
		raw, err := json.Marshal(&v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: name}})
		require.NoError(t, err)
		return admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
			Operation: admissionv1.Create,
			UserInfo:  authnv1.UserInfo{Username: user},
			Object:    runtime.RawExtension{Raw: raw},
		}}
	}
	serviceAccount := func(namespace string) rbacv1.Subject {
		return rbacv1.Subject{Kind: rbacv1.ServiceAccountKind, Name: "deployer", Namespace: namespace}
	}
	projectBinding := func(namespace string, subject rbacv1.Subject) *v1alpha3.ProjectRoleBinding {
		return &v1alpha3.ProjectRoleBinding{
			ObjectMeta: metav1.ObjectMeta{Name: "leaky", Namespace: namespace},
			Spec:       v1alpha3.ProjectRoleBindingSpec{Subjects: []rbacv1.Subject{subject}},
		}
	}
	clusterBinding := &v1alpha3.ClusterProjectRoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "leaky"},
		Spec:       v1alpha3.ClusterProjectRoleBindingSpec{Subjects: []rbacv1.Subject{serviceAccount("tools-ci")}},
	}
	foo := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "foo"}}

	t.Run("a binding of the project the name extends", func(t *testing.T) {
		v := newValidator(t, foo, projectBinding("foo", serviceAccount("foo-extra")))
		resp := v.Handle(context.Background(), createReq(t, "bob", "foo-extra"))
		assert.False(t, resp.Allowed)
		assert.Equal(t, "The 'foo-extra' project cannot be created, a ProjectRoleBinding of another project still grants rights to "+
			"ServiceAccounts of a namespace with this name. These subjects have to be removed from that binding first", resp.Result.Message)
	})

	t.Run("a cluster-wide binding", func(t *testing.T) {
		v := newValidator(t, clusterBinding)
		resp := v.Handle(context.Background(), createReq(t, "bob", "tools-ci"))
		assert.False(t, resp.Allowed)
		assert.Contains(t, resp.Result.Message, "The 'tools-ci' project cannot be created, a ClusterProjectRoleBinding still grants rights to ServiceAccounts of a namespace with this name")
		assert.NotContains(t, resp.Result.Message, "leaky")
	})

	t.Run("the group of the service accounts of the namespace", func(t *testing.T) {
		v := newValidator(t, foo, projectBinding("foo", rbacv1.Subject{Kind: rbacv1.GroupKind, Name: "system:serviceaccounts:foo-extra"}))
		resp := v.Handle(context.Background(), createReq(t, "bob", "foo-extra"))
		assert.False(t, resp.Allowed)
	})

	t.Run("bindings of other namespaces leave the name free", func(t *testing.T) {
		v := newValidator(t, foo, clusterBinding, projectBinding("foo", serviceAccount("foo-queue")))
		resp := v.Handle(context.Background(), createReq(t, "bob", "foo-extra"))
		assert.True(t, resp.Allowed, resp.Result)
		require.Len(t, resp.Warnings, 1, "the name still reads like an additional namespace of foo")
	})

	// The controller adopts a namespace that exists already, so there is no name left to protect.
	t.Run("the controller adopting a namespace", func(t *testing.T) {
		v := newValidator(t, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "tools-ci"}}, clusterBinding)
		resp := v.Handle(context.Background(), createReq(t, rolebindingwebhook.ControllerServiceAccount, "tools-ci"))
		assert.True(t, resp.Allowed, resp.Result)
	})
}

// The "virtual" template belongs to the platform's virtual projects. A user project on it would be
// handled as virtual by the project controller and as ordinary by everything keyed on the
// virtual-project label, and every ClusterProjectRoleBinding would then fail on its namespace.
func TestHandle_VirtualTemplateIsReserved(t *testing.T) {
	createReq := func(t *testing.T, user, name string) admission.Request {
		t.Helper()
		project := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: name}}
		project.Spec.ProjectTemplateName = projectmanager.VirtualTemplate
		raw, err := json.Marshal(project)
		require.NoError(t, err)
		return admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
			Operation: admissionv1.Create,
			UserInfo:  authnv1.UserInfo{Username: user},
			Object:    runtime.RawExtension{Raw: raw},
		}}
	}

	t.Run("a user may not create a project on the virtual template", func(t *testing.T) {
		v := newValidator(t)
		resp := v.Handle(context.Background(), createReq(t, "alice", "virtual"))
		assert.False(t, resp.Allowed)
		assert.Contains(t, resp.Result.Message, "reserved for the platform's virtual projects")
	})

	t.Run("a user may not move an existing project onto the virtual template", func(t *testing.T) {
		v := newValidator(t)
		old := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "team"}}
		old.Spec.ProjectTemplateName = "default"
		updated := old.DeepCopy()
		updated.Spec.ProjectTemplateName = projectmanager.VirtualTemplate
		resp := v.Handle(context.Background(), updateRequest(t, "alice", old, updated))
		assert.False(t, resp.Allowed)
		assert.Contains(t, resp.Result.Message, "reserved for the platform's virtual projects")
	})

	t.Run("a user may not take the platform's virtual project names either, whatever the template", func(t *testing.T) {
		v := newValidator(t)
		for _, name := range []string{projectmanager.DefaultProjectName, projectmanager.DeckhouseProjectName} {
			project := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: name}}
			project.Spec.ProjectTemplateName = "default"
			raw, err := json.Marshal(project)
			require.NoError(t, err)
			resp := v.Handle(context.Background(), admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
				Operation: admissionv1.Create,
				UserInfo:  authnv1.UserInfo{Username: "alice"},
				Object:    runtime.RawExtension{Raw: raw},
			}})
			assert.False(t, resp.Allowed, name)
			assert.Contains(t, resp.Result.Message, "reserved for the platform's virtual projects", name)
		}
	})

	t.Run("the controller keeps creating the platform's virtual projects", func(t *testing.T) {
		v := newValidator(t)
		for _, name := range []string{projectmanager.DefaultProjectName, projectmanager.DeckhouseProjectName} {
			resp := v.Handle(context.Background(), createReq(t, rolebindingwebhook.ControllerServiceAccount, name))
			assert.True(t, resp.Allowed, name)
		}
	})
}

// The virtual-project label marks the platform's virtual projects. On a project that renders from a
// template it made everything keyed on IsVirtual skip the project, while its namespace kept the grant
// policies.
func TestHandle_VirtualProjectLabelIsReserved(t *testing.T) {
	ctx := context.Background()
	project := func(labels map[string]string) *v1alpha3.Project {
		p := projectWithParameters(nil)
		p.Labels = labels
		return p
	}
	virtual := map[string]string{v1alpha3.ProjectLabelVirtualProject: "true"}

	t.Run("a user may not create a project with it", func(t *testing.T) {
		raw, err := json.Marshal(project(virtual))
		require.NoError(t, err)
		resp := newValidator(t).Handle(ctx, admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
			Operation: admissionv1.Create,
			UserInfo:  authnv1.UserInfo{Username: "alice"},
			Object:    runtime.RawExtension{Raw: raw},
		}})
		assert.False(t, resp.Allowed)
		assert.Contains(t, resp.Result.Message, v1alpha3.ProjectLabelVirtualProject)
	})

	tests := []struct {
		name     string
		user     string
		old, new map[string]string
		expected bool
		warns    bool
	}{
		{name: "a user may not add it", user: "alice", old: nil, new: virtual, expected: false},
		{name: "a project that already carries it keeps it with a warning", user: "alice", old: virtual, new: virtual, expected: true, warns: true},
		{name: "a user may remove it", user: "alice", old: virtual, new: nil, expected: true},
		{name: "another value does not make the project virtual", user: "alice", old: nil,
			new: map[string]string{v1alpha3.ProjectLabelVirtualProject: "false"}, expected: true},
		{name: "the controller is not checked", user: rolebindingwebhook.ControllerServiceAccount, old: nil, new: virtual, expected: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := newValidator(t).Handle(ctx, updateRequest(t, tt.user, project(tt.old), project(tt.new)))
			assert.Equal(t, tt.expected, resp.Allowed, "%v", resp.Result)
			if tt.warns {
				assert.Contains(t, fmt.Sprint(resp.Warnings), v1alpha3.ProjectLabelVirtualProject)
			}
		})
	}
}

// The projects.deckhouse.io/adopted-namespace-uid annotation keeps the namespace of a project out of
// its release: only the controller sets it, and nobody else may add, change or remove it.
func TestHandle_AdoptedNamespaceUIDIsTheControllers(t *testing.T) {
	ctx := context.Background()
	project := func(uid string) *v1alpha3.Project {
		p := projectWithParameters(nil)
		if uid != "" {
			p.Annotations = map[string]string{v1alpha3.ProjectAnnotationAdoptedNamespaceUID: uid}
		}
		return p
	}

	t.Run("a user may not create a project with it", func(t *testing.T) {
		raw, err := json.Marshal(project("uid-a"))
		require.NoError(t, err)
		resp := newValidator(t).Handle(ctx, admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
			Operation: admissionv1.Create,
			UserInfo:  authnv1.UserInfo{Username: "alice"},
			Object:    runtime.RawExtension{Raw: raw},
		}})
		assert.False(t, resp.Allowed)
		assert.Contains(t, resp.Result.Message, v1alpha3.ProjectAnnotationAdoptedNamespaceUID)
	})

	tests := []struct {
		name     string
		user     string
		old, new string
		expected bool
	}{
		{name: "a user may not add it", user: "alice", old: "", new: "uid-a"},
		{name: "a user may not change it", user: "alice", old: "uid-a", new: "uid-b"},
		{name: "a user may not remove it", user: "alice", old: "uid-a", new: ""},
		{name: "a user keeps it", user: "alice", old: "uid-a", new: "uid-a", expected: true},
		{name: "the controller records a new UID", user: rolebindingwebhook.ControllerServiceAccount, old: "uid-a", new: "uid-b", expected: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := newValidator(t).Handle(ctx, updateRequest(t, tt.user, project(tt.old), project(tt.new)))
			assert.Equal(t, tt.expected, resp.Allowed, "%v", resp.Result)
			if !tt.expected {
				assert.Contains(t, resp.Result.Message, v1alpha3.ProjectAnnotationAdoptedNamespaceUID)
			}
		})
	}
}

// The projects.deckhouse.io/namespace-outside-release annotation keeps the main namespace of a project
// out of its release: only the controller sets it, on a project without a release, and nobody else may
// add, change or remove it, a manifest that replaces the whole Project included.
func TestHandle_NamespaceOutsideReleaseIsTheControllers(t *testing.T) {
	ctx := context.Background()
	project := func(value string) *v1alpha3.Project {
		p := projectWithParameters(nil)
		if value != "" {
			p.Annotations = map[string]string{v1alpha3.ProjectAnnotationNamespaceOutsideRelease: value}
		}
		return p
	}

	t.Run("a user may not create a project with it", func(t *testing.T) {
		raw, err := json.Marshal(project("true"))
		require.NoError(t, err)
		resp := newValidator(t).Handle(ctx, admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
			Operation: admissionv1.Create,
			UserInfo:  authnv1.UserInfo{Username: "alice"},
			Object:    runtime.RawExtension{Raw: raw},
		}})
		assert.False(t, resp.Allowed)
		assert.Contains(t, resp.Result.Message, v1alpha3.ProjectAnnotationNamespaceOutsideRelease)
	})

	tests := []struct {
		name     string
		user     string
		old, new string
		expected bool
	}{
		{name: "a user may not add it", user: "alice", old: "", new: "true"},
		{name: "a user may not change it", user: "alice", old: "true", new: "false"},
		{name: "a user may not remove it", user: "alice", old: "true", new: ""},
		{name: "a user keeps it", user: "alice", old: "true", new: "true", expected: true},
		{name: "the controller marks a project", user: rolebindingwebhook.ControllerServiceAccount, old: "", new: "true", expected: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := newValidator(t).Handle(ctx, updateRequest(t, tt.user, project(tt.old), project(tt.new)))
			assert.Equal(t, tt.expected, resp.Allowed, "%v", resp.Result)
			if !tt.expected {
				assert.Contains(t, resp.Result.Message, v1alpha3.ProjectAnnotationNamespaceOutsideRelease)
			}
		})
	}
}

func TestHandle_NamespaceModeMarksAreTheControllers(t *testing.T) {
	ctx := context.Background()
	project := func(label, generation string) *v1alpha3.Project {
		p := projectWithParameters(nil)
		if label != "" {
			p.Labels = map[string]string{v1alpha3.LabelManagedThroughNamespace: label}
		}
		if generation != "" {
			p.Annotations = map[string]string{v1alpha3.ProjectAnnotationAdoptedGeneration: generation}
		}
		return p
	}

	t.Run("a user may not create a project with them", func(t *testing.T) {
		raw, err := json.Marshal(project("true", ""))
		require.NoError(t, err)
		resp := newValidator(t).Handle(ctx, admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
			Operation: admissionv1.Create,
			UserInfo:  authnv1.UserInfo{Username: "alice"},
			Object:    runtime.RawExtension{Raw: raw},
		}})
		assert.False(t, resp.Allowed)
		assert.Contains(t, resp.Result.Message, v1alpha3.LabelManagedThroughNamespace)
	})

	tests := []struct {
		name     string
		user     string
		old, new *v1alpha3.Project
		expected bool
	}{
		{name: "a user may not add the label", user: "alice", old: project("", ""), new: project("true", "")},
		{name: "a user may not change the label", user: "alice", old: project("false", ""), new: project("true", "")},
		{name: "a user may not add the annotation", user: "alice", old: project("", ""), new: project("", "1")},
		{name: "a user may not change the annotation", user: "alice", old: project("", "1"), new: project("", "2")},
		{name: "a user may not take the label off", user: "alice", old: project("true", "1"), new: project("", "1")},
		{name: "a user may not take the annotation off", user: "alice", old: project("true", "1"), new: project("true", "")},
		{name: "a user keeps them", user: "alice", old: project("true", "1"), new: project("true", "1"), expected: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := newValidator(t).Handle(ctx, updateRequest(t, tt.user, tt.old, tt.new))
			assert.Equal(t, tt.expected, resp.Allowed, "%v", resp.Result)
		})
	}

	for kind, tc := range map[string]struct {
		key      string
		old, new *v1alpha3.Project
	}{
		"label":      {key: v1alpha3.LabelManagedThroughNamespace, old: project("", ""), new: project("true", "")},
		"annotation": {key: v1alpha3.ProjectAnnotationAdoptedGeneration, old: project("", ""), new: project("", "1")},
	} {
		resp := newValidator(t).Handle(ctx, updateRequest(t, "alice", tc.old, tc.new))
		require.False(t, resp.Allowed, kind)
		assert.Equal(t, fmt.Sprintf("The multitenancy-manager controller manages the %s %s of project %q. You cannot set, change, or remove this field manually. For a new project, omit this field. For an existing project, keep its stored value.",
			tc.key, kind, tc.new.Name), resp.Result.Message, kind)
	}
}

// TestHandle_ProjectLabelIsTheProjectName: projects.deckhouse.io/project on a Project names that
// project and nothing else, since grant policies select projects by it. Removing it is let through with
// a warning, since the controller puts it back.
func TestHandle_ProjectLabelIsTheProjectName(t *testing.T) {
	v := newValidator(t)
	ctx := context.Background()

	withLabel := func(value string) *v1alpha3.Project {
		p := projectWithParameters(nil)
		if value != "" {
			p.Labels = map[string]string{v1alpha3.ResourceLabelProject: value}
		}
		return p
	}

	tests := []struct {
		name     string
		user     string
		value    string
		expected bool
		warns    bool
	}{
		{name: "the project name", user: "alice", value: "foo", expected: true},
		{name: "removing the label", user: "alice", value: "", expected: true, warns: true},
		{name: "another project's name", user: "alice", value: "bar", expected: false},
		{name: "the controller is not checked", user: rolebindingwebhook.ControllerServiceAccount, value: "bar", expected: true},
		{name: "the controller may remove it", user: rolebindingwebhook.ControllerServiceAccount, value: "", expected: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := v.Handle(ctx, updateRequest(t, tt.user, withLabel("foo"), withLabel(tt.value)))
			assert.Equal(t, tt.expected, resp.Allowed, "%v", resp.Result)
			if !tt.warns {
				assert.Empty(t, resp.Warnings)
				return
			}
			require.Len(t, resp.Warnings, 1)
			assert.Contains(t, resp.Warnings[0], v1alpha3.ResourceLabelProject)
			assert.Contains(t, resp.Warnings[0], "puts it back")
		})
	}

	t.Run("a project that never had the label, before the controller stamps it", func(t *testing.T) {
		resp := v.Handle(ctx, updateRequest(t, "alice", withLabel(""), withLabel("")))
		assert.True(t, resp.Allowed, "%v", resp.Result)
		assert.Empty(t, resp.Warnings)
	})
}

// TestHandle_ProjectTemplateLabelFollowsTheTemplate: the project-template label says which template the
// project uses, and template-managed policies and template wake-ups rely on it. It keeps its value or
// takes the one of spec.projectTemplateName and cannot name another template. Removing it is let through
// with a warning, since the controller puts it back.
func TestHandle_ProjectTemplateLabelFollowsTheTemplate(t *testing.T) {
	v := newValidator(t)
	ctx := context.Background()

	project := func(template, label string) *v1alpha3.Project {
		p := projectWithParameters(nil)
		p.Spec.ProjectTemplateName = template
		if label != "" {
			p.Labels = map[string]string{v1alpha3.ResourceLabelTemplate: label}
		}
		return p
	}

	tests := []struct {
		name     string
		old      *v1alpha3.Project
		updated  *v1alpha3.Project
		expected bool
	}{
		{name: "unchanged", old: project("a", "a"), updated: project("a", "a"), expected: true},
		{name: "a template switch keeps the old label until the controller stamps it", old: project("a", "a"), updated: project("b", "a"), expected: true},
		{name: "a template switch that sets the new label", old: project("a", "a"), updated: project("b", "b"), expected: true},
		{name: "another template", old: project("a", "a"), updated: project("a", "c"), expected: false},
		{name: "removing the label", old: project("a", "a"), updated: project("a", ""), expected: true},
		{name: "setting a wrong label where there was none", old: project("a", ""), updated: project("a", "c"), expected: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := v.Handle(ctx, updateRequest(t, "alice", tt.old, tt.updated))
			assert.Equal(t, tt.expected, resp.Allowed, "%v", resp.Result)
		})
	}

	// A manifest that replaces the whole Project (kubectl replace, Argo CD with Replace=true) carries
	// neither label. The update goes through with one warning per label, ahead of the warnings of the
	// later checks, and the controller stamps them again.
	t.Run("a replace without the labels the controller stamped", func(t *testing.T) {
		old := project("a", "a")
		old.Labels[v1alpha3.ResourceLabelProject] = "foo"
		resp := v.Handle(ctx, updateRequest(t, "alice", old, project("a", "")))
		require.True(t, resp.Allowed, "%v", resp.Result)
		require.GreaterOrEqual(t, len(resp.Warnings), 2, "%v", resp.Warnings)
		assert.Contains(t, resp.Warnings[0], v1alpha3.ResourceLabelProject+" label")
		assert.Contains(t, resp.Warnings[1], v1alpha3.ResourceLabelTemplate+" label")
	})
}

// TestHandle_ModuleOwnedNamespaceLabels: the built-in templates take namespaceMetadata.labels from the
// namespace.labels parameter, so only the Project webhook sees what a project sets there, and a label
// the module owns is refused instead of being dropped by the renderer. A project that already carries
// one stays editable: only a label set anew is refused, a kept one is named in a warning. The
// controller and Deckhouse are not checked.
func TestHandle_ModuleOwnedNamespaceLabels(t *testing.T) {
	template := &v1alpha2.ProjectTemplate{
		ObjectMeta: metav1.ObjectMeta{Name: "tmpl"},
		Spec: v1alpha2.ProjectTemplateSpec{
			NamespaceMetadata: &v1alpha2.NamespaceMetadata{Labels: v1alpha2.FromParamRef[map[string]string]("namespace.labels")},
			ParametersSchema: v1alpha2.ParametersSchema{OpenAPIV3Schema: map[string]any{
				"type": "object", "properties": map[string]any{"namespace": map[string]any{"type": "object", "properties": map[string]any{
					"labels": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
				}}},
			}},
		},
	}
	v := newValidator(t, template)
	ctx := context.Background()

	withLabels := func(labels map[string]any) *v1alpha3.Project {
		project := projectWithParameters(map[string]any{"namespace": map[string]any{"labels": labels}})
		project.Spec.ProjectTemplateName = "tmpl"
		project.Labels = map[string]string{v1alpha3.ResourceLabelTemplate: "tmpl"}
		return project
	}
	privileged := map[string]any{"security.deckhouse.io/pod-policy": "privileged"}
	privilegedAndTeam := map[string]any{"security.deckhouse.io/pod-policy": "privileged", "team": "a"}

	t.Run("create", func(t *testing.T) {
		raw, err := json.Marshal(withLabels(privileged))
		require.NoError(t, err)
		resp := v.Handle(ctx, admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
			Operation: admissionv1.Create,
			UserInfo:  authnv1.UserInfo{Username: "alice"},
			Object:    runtime.RawExtension{Raw: raw},
		}})
		require.False(t, resp.Allowed)
		assert.Contains(t, resp.Result.Message, "the parameter 'namespace.labels' sets namespace labels the module owns")
		assert.Contains(t, resp.Result.Message, "security.deckhouse.io/pod-policy (set it through spec.podSecurityStandard)")
	})

	// The warning of a kept label joins the list of the earlier checks: an edit that also drops the
	// project label the controller stamped gets both warnings, the one about the dropped project label
	// first.
	t.Run("an edit that keeps a label the project had and removes the project label", func(t *testing.T) {
		old := withLabels(privileged)
		old.Labels[v1alpha3.ResourceLabelProject] = "foo"
		resp := v.Handle(ctx, updateRequest(t, "alice", old, withLabels(privilegedAndTeam)))
		require.True(t, resp.Allowed, "%v", resp.Result)
		assert.Equal(t, []string{
			`the projects.deckhouse.io/project label of the "foo" project is set by the multitenancy-manager controller, which puts it back`,
			"the parameter 'namespace.labels' of the 'foo' project sets namespace labels the module owns, and the project does not apply them: " +
				"security.deckhouse.io/pod-policy (set it through spec.podSecurityStandard); remove them from the parameter",
		}, resp.Warnings)
	})

	tests := []struct {
		name     string
		user     string
		old      *v1alpha3.Project
		updated  *v1alpha3.Project
		allowed  bool
		mentions string
		warns    string
	}{
		{
			name:     "a pod policy label set anew",
			user:     "alice",
			old:      withLabels(map[string]any{"team": "a"}),
			updated:  withLabels(privilegedAndTeam),
			mentions: "security.deckhouse.io/pod-policy (set it through spec.podSecurityStandard)",
		},
		{
			name:     "a label of the controller set anew",
			user:     "alice",
			old:      withLabels(nil),
			updated:  withLabels(map[string]any{"projects.deckhouse.io/project": "other"}),
			mentions: "projects.deckhouse.io/project (the controller sets it)",
		},
		{
			name:     "a new value of a label the project had",
			user:     "alice",
			old:      withLabels(privileged),
			updated:  withLabels(map[string]any{"security.deckhouse.io/pod-policy": "baseline"}),
			mentions: "security.deckhouse.io/pod-policy",
		},
		{
			name:     "a label kept on a template switch is set anew",
			user:     "alice",
			old:      func() *v1alpha3.Project { p := withLabels(privileged); p.Spec.ProjectTemplateName = "other"; return p }(),
			updated:  withLabels(privileged),
			mentions: "security.deckhouse.io/pod-policy",
		},
		{
			name:    "an ordinary label",
			user:    "alice",
			old:     withLabels(nil),
			updated: withLabels(map[string]any{"team": "a"}),
			allowed: true,
		},
		{
			name:    "an edit that keeps a label the project had",
			user:    "alice",
			old:     withLabels(privileged),
			updated: withLabels(privilegedAndTeam),
			allowed: true,
			warns:   "security.deckhouse.io/pod-policy (set it through spec.podSecurityStandard)",
		},
		{
			name:    "removing a label the project had",
			user:    "alice",
			old:     withLabels(privilegedAndTeam),
			updated: withLabels(map[string]any{"team": "a"}),
			allowed: true,
		},
		{
			name: "the controller stamps a project that carries one",
			user: rolebindingwebhook.ControllerServiceAccount,
			old: func() *v1alpha3.Project {
				p := withLabels(privileged)
				p.Annotations = map[string]string{v1alpha3.ProjectAnnotationRequireSync: "true"}
				return p
			}(),
			updated: func() *v1alpha3.Project {
				p := withLabels(privileged)
				p.Labels[v1alpha3.ResourceLabelProject] = p.Name
				p.Finalizers = []string{v1alpha3.ProjectFinalizer}
				return p
			}(),
			allowed: true,
		},
		{
			name: "the controller removes the finalizer of a deleted project that carries one",
			user: rolebindingwebhook.ControllerServiceAccount,
			old: func() *v1alpha3.Project {
				p := withLabels(privileged)
				p.Finalizers = []string{v1alpha3.ProjectFinalizer}
				p.DeletionTimestamp = &metav1.Time{}
				return p
			}(),
			updated: func() *v1alpha3.Project {
				p := withLabels(privileged)
				p.DeletionTimestamp = &metav1.Time{}
				return p
			}(),
			allowed: true,
		},
		{
			name:    "Deckhouse is not checked either",
			user:    rolebindingwebhook.DeckhouseServiceAccount,
			old:     withLabels(nil),
			updated: withLabels(privileged),
			allowed: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := v.Handle(ctx, updateRequest(t, tt.user, tt.old, tt.updated))
			require.Equal(t, tt.allowed, resp.Allowed, resp.Result.Message)
			if tt.mentions != "" {
				assert.Contains(t, resp.Result.Message, "the parameter 'namespace.labels' sets namespace labels the module owns")
				assert.Contains(t, resp.Result.Message, tt.mentions)
			}
			if tt.warns == "" {
				assert.Empty(t, resp.Warnings)
				return
			}
			require.Len(t, resp.Warnings, 1)
			assert.Contains(t, resp.Warnings[0], "the project does not apply them")
			assert.Contains(t, resp.Warnings[0], tt.warns)
		})
	}
}

// The webhook renders a resourcesTemplate before it lets a project on: a text that does not render
// and a parameter that becomes manifest structure are refused at admission, and an object put into a
// namespace outside the project passes with a warning, since the post-renderer moves it to the main
// namespace.
func TestHandle_HelmRender(t *testing.T) {
	helmTemplate := func(name, resources string) *v1alpha2.ProjectTemplate {
		return &v1alpha2.ProjectTemplate{
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Spec: v1alpha2.ProjectTemplateSpec{
				ParametersSchema: v1alpha2.ParametersSchema{OpenAPIV3Schema: map[string]any{
					"type": "object", "properties": map[string]any{"owner": map[string]any{"type": "string"}},
				}},
				ResourcesTemplate: resources,
			},
		}
	}
	v := newValidator(t,
		helmTemplate("unquoted", "---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: owner\ndata:\n  owner: {{ .parameters.owner }}\n"),
		helmTemplate("broken", "{{ .parameters.owner"),
		helmTemplate("elsewhere", "---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: owner\n  namespace: kube-system\n"),
	)

	create := func(t *testing.T, template, owner string) admission.Response {
		t.Helper()
		project := projectWithParameters(map[string]any{"owner": owner})
		project.Name = "team"
		project.Spec.ProjectTemplateName = template
		raw, err := json.Marshal(project)
		require.NoError(t, err)
		return v.Handle(context.Background(), admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
			Operation: admissionv1.Create,
			UserInfo:  authnv1.UserInfo{Username: "alice"},
			Object:    runtime.RawExtension{Raw: raw},
		}})
	}

	t.Run("an ordinary parameter passes", func(t *testing.T) {
		resp := create(t, "unquoted", "alice")
		assert.True(t, resp.Allowed, resp.Result)
		assert.Empty(t, resp.Warnings)
	})

	t.Run("a parameter that becomes an object is refused", func(t *testing.T) {
		resp := create(t, "unquoted", "alice\n---\napiVersion: rbac.authorization.k8s.io/v1\nkind: ClusterRoleBinding\nmetadata:\n  name: escalation\n")
		require.False(t, resp.Allowed)
		assert.Contains(t, resp.Result.Message, helm.ErrParameterInjection.Error())
	})

	t.Run("a text that does not render is refused", func(t *testing.T) {
		resp := create(t, "broken", "alice")
		require.False(t, resp.Allowed)
		assert.Contains(t, resp.Result.Message, "render chart")
	})

	t.Run("an object in a foreign namespace passes with a warning", func(t *testing.T) {
		resp := create(t, "elsewhere", "alice")
		assert.True(t, resp.Allowed, resp.Result)
		assert.Contains(t, resp.Warnings, helm.ErrNamespaceOverride.Error())
	})
}

// The manifests of a template are rehearsed like a Helm text: a text that does not render and a
// parameter that becomes manifest structure are refused at admission.
func TestHandle_ManifestsRender(t *testing.T) {
	manifestsTemplate := func(name, manifests string) *v1alpha2.ProjectTemplate {
		return &v1alpha2.ProjectTemplate{
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Spec: v1alpha2.ProjectTemplateSpec{
				ParametersSchema: v1alpha2.ParametersSchema{OpenAPIV3Schema: map[string]any{
					"type": "object", "properties": map[string]any{"owner": map[string]any{"type": "string"}},
				}},
				Manifests: manifests,
			},
		}
	}
	v := newValidator(t,
		manifestsTemplate("unquoted", "---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: owner\ndata:\n  owner: {{ .parameters.owner }}\n"),
		manifestsTemplate("broken", "{{ .parameters.owner"),
	)

	create := func(t *testing.T, template, owner string) admission.Response {
		t.Helper()
		project := projectWithParameters(map[string]any{"owner": owner})
		project.Name = "team"
		project.Spec.ProjectTemplateName = template
		raw, err := json.Marshal(project)
		require.NoError(t, err)
		return v.Handle(context.Background(), admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
			Operation: admissionv1.Create,
			UserInfo:  authnv1.UserInfo{Username: "alice"},
			Object:    runtime.RawExtension{Raw: raw},
		}})
	}

	t.Run("an ordinary parameter passes", func(t *testing.T) {
		resp := create(t, "unquoted", "alice")
		assert.True(t, resp.Allowed, resp.Result)
	})

	t.Run("a parameter that becomes an object is refused", func(t *testing.T) {
		resp := create(t, "unquoted", "alice\n---\napiVersion: rbac.authorization.k8s.io/v1\nkind: RoleBinding\nmetadata:\n  name: escalation\n")
		require.False(t, resp.Allowed)
		assert.Contains(t, resp.Result.Message, "the manifests of the 'unquoted' project template")
		assert.Contains(t, resp.Result.Message, helm.ErrParameterInjection.Error())
	})

	t.Run("a text that does not render is refused", func(t *testing.T) {
		resp := create(t, "broken", "alice")
		require.False(t, resp.Allowed)
		assert.Contains(t, resp.Result.Message, "render chart")
	})
}

// An object that the API server refuses to the user of the project, such as an AuthorizationRule of
// the Admin level, does not refuse the project, whose other objects are applied, but the project is
// admitted with a warning that names each such object.
func TestHandle_ManifestsRefusedKinds(t *testing.T) {
	ruleKind := schema.GroupVersionKind{Group: "deckhouse.io", Version: "v1alpha1", Kind: "AuthorizationRule"}
	manifestsTemplate := func(name, manifests string) *v1alpha2.ProjectTemplate {
		return &v1alpha2.ProjectTemplate{
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Spec:       v1alpha2.ProjectTemplateSpec{Manifests: manifests},
		}
	}
	rule := func(name, level string) string {
		return "---\napiVersion: deckhouse.io/v1alpha1\nkind: AuthorizationRule\nmetadata:\n  name: " + name + "\n" +
			"spec:\n  accessLevel: " + level + "\n  subjects:\n  - kind: User\n    name: alice\n"
	}
	const configMap = "---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: info\n"
	rules := configMap + rule("admins", "Admin") +
		"---\napiVersion: v1\nkind: List\nitems:\n" +
		"- apiVersion: deckhouse.io/v1alpha1\n  kind: AuthorizationRule\n  metadata:\n    name: editors\n    namespace: team-dev\n  spec:\n    accessLevel: Editor\n" +
		"- apiVersion: deckhouse.io/v1alpha1\n  kind: AuthorizationRule\n  metadata:\n    name: dev-admins\n    namespace: team-dev\n  spec:\n    accessLevel: Admin\n"
	templates := []client.Object{
		manifestsTemplate("rules", rules),
		manifestsTemplate("levels", configMap+rule("users", "User")+rule("privileged", "PrivilegedUser")+rule("editors", "Editor")),
		manifestsTemplate("plain", configMap),
	}
	const (
		lead = "the manifests of the 'rules' project template render objects that the API server refuses to apply " +
			"as the system:multitenancy-manager:project:team user, so the 'team' project switches to Error until the template leaves them out: "
		refusal  = " of the Admin level, set the administrators of the project in .spec.administrators of the Project"
		admins   = "AuthorizationRule team/admins" + refusal
		devAdmin = "AuthorizationRule team-dev/dev-admins" + refusal
	)
	v := newValidator(t, templates...)

	// existing is a rule that is there already in the main namespace of the project, under the name
	// of the Admin rule of the render, for the users it names.
	existing := func(level string, users ...string) *unstructured.Unstructured {
		object := new(unstructured.Unstructured)
		object.SetGroupVersionKind(ruleKind)
		object.SetNamespace("team")
		object.SetName("admins")
		subjects := make([]any, 0, len(users))
		for _, user := range users {
			subjects = append(subjects, map[string]any{"kind": "User", "name": user})
		}
		object.Object["spec"] = map[string]any{"accessLevel": level, "subjects": subjects}
		return object
	}
	// withRules is a validator whose cluster serves AuthorizationRule and holds the objects.
	withRules := func(t *testing.T, objects ...client.Object) *validator {
		t.Helper()
		mapper := meta.NewDefaultRESTMapper(nil)
		mapper.Add(ruleKind, meta.RESTScopeNamespace)
		return &validator{
			client:     newClientBuilder(t, append(slices.Clone(templates), objects...)...).WithRESTMapper(mapper).Build(),
			helmClient: v.helmClient,
		}
	}
	// failingRuleReads is a validator whose reads of an AuthorizationRule fail with err.
	failingRuleReads := func(t *testing.T, err error) *validator {
		t.Helper()
		get := func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if obj.GetObjectKind().GroupVersionKind() == ruleKind {
				return err
			}
			return c.Get(ctx, key, obj, opts...)
		}
		return &validator{
			client:     newClientBuilder(t, templates...).WithInterceptorFuncs(interceptor.Funcs{Get: get}).Build(),
			helmClient: v.helmClient,
		}
	}
	write := func(t *testing.T, v *validator, template string, status []v1alpha3.ManifestObject) admission.Response {
		t.Helper()
		project := projectWithParameters(map[string]any{})
		project.Name = "team"
		project.Spec.ProjectTemplateName = template
		project.Status.ManifestObjects = status
		// the rules of the render go to the main namespace and to team-dev, which is one of the project
		project.Status.Namespaces = []v1alpha3.NamespaceStatus{
			{Name: "team", Kind: v1alpha3.NamespaceKindMain}, {Name: "team-dev", Kind: v1alpha3.NamespaceKindAdditional},
		}
		raw, err := json.Marshal(project)
		require.NoError(t, err)
		operation := admissionv1.Create
		var old runtime.RawExtension
		if status != nil {
			operation, old = admissionv1.Update, runtime.RawExtension{Raw: raw}
		}
		return v.Handle(context.Background(), admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
			Operation: operation,
			UserInfo:  authnv1.UserInfo{Username: "alice"},
			Object:    runtime.RawExtension{Raw: raw},
			OldObject: old,
		}})
	}

	t.Run("an Admin rule passes with a warning that names every such rule", func(t *testing.T) {
		resp := write(t, v, "rules", nil)
		require.True(t, resp.Allowed, resp.Result)
		require.Len(t, resp.Warnings, 1)
		assert.Equal(t, lead+admins+"; "+devAdmin, resp.Warnings[0])
	})

	t.Run("rules of the other levels pass without a warning", func(t *testing.T) {
		resp := write(t, v, "levels", nil)
		require.True(t, resp.Allowed, resp.Result)
		assert.Empty(t, resp.Warnings)
	})

	t.Run("manifests without a rule pass without a warning", func(t *testing.T) {
		resp := write(t, v, "plain", nil)
		require.True(t, resp.Allowed, resp.Result)
		assert.Empty(t, resp.Warnings)
	})

	// A rule that exists outside the status, such as one of the Helm release the project moves off,
	// is updated by the takeover, and the webhook reads it past the cache.
	t.Run("an Admin rule that exists already is not named", func(t *testing.T) {
		resp := write(t, withRules(t, existing("Admin", "alice", "bob")), "rules", nil)
		require.True(t, resp.Allowed, resp.Result)
		require.Len(t, resp.Warnings, 1)
		assert.Equal(t, lead+devAdmin, resp.Warnings[0], "the update keeps the rule Admin for fewer subjects, which the policy lets through")
	})

	t.Run("an Admin rule that the render gives a new subject is named", func(t *testing.T) {
		resp := write(t, withRules(t, existing("Admin", "bob")), "rules", nil)
		require.True(t, resp.Allowed, resp.Result)
		require.Len(t, resp.Warnings, 1)
		assert.Equal(t, lead+admins+"; "+devAdmin, resp.Warnings[0], "the policy refuses an update that adds a subject to an Admin rule")
	})

	t.Run("a rule that the render raises to Admin is named", func(t *testing.T) {
		resp := write(t, withRules(t, existing("Editor")), "rules", nil)
		require.True(t, resp.Allowed, resp.Result)
		require.Len(t, resp.Warnings, 1)
		assert.Equal(t, lead+admins+"; "+devAdmin, resp.Warnings[0], "the policy refuses an update that raises a rule to Admin")
	})

	// The status lists an object before its apply, so it does not tell a rule that exists from a
	// refused one; a rule that the status lists and that is not there is named.
	t.Run("a rule the status lists but that does not exist is named", func(t *testing.T) {
		resp := write(t, v, "rules", []v1alpha3.ManifestObject{
			{APIVersion: "deckhouse.io/v1alpha1", Kind: "AuthorizationRule", Namespace: "team", Name: "admins"},
		})
		require.True(t, resp.Allowed, resp.Result)
		require.Len(t, resp.Warnings, 1)
		assert.Equal(t, lead+admins+"; "+devAdmin, resp.Warnings[0])
	})

	// With user-authz disabled the kind is not served: no admission policy refuses the rule, and the
	// ManifestsApplied condition names what keeps the objects from being applied.
	t.Run("a rule of a kind the API server does not serve is not named", func(t *testing.T) {
		noMatch := &meta.NoKindMatchError{GroupKind: ruleKind.GroupKind(), SearchedVersions: []string{ruleKind.Version}}
		resp := write(t, failingRuleReads(t, noMatch), "rules", nil)
		require.True(t, resp.Allowed, resp.Result)
		assert.Empty(t, resp.Warnings)
	})

	t.Run("a rule whose read fails otherwise is named", func(t *testing.T) {
		resp := write(t, failingRuleReads(t, errors.New("connection refused")), "rules", nil)
		require.True(t, resp.Allowed, resp.Result)
		require.Len(t, resp.Warnings, 1)
		assert.Equal(t, lead+admins+"; "+devAdmin, resp.Warnings[0], "a warning too many does less harm than one too few")
	})
}

// An object of the manifests in a namespace that is neither a namespace of the project nor made by a
// ProjectNamespace of the same manifests is named in a warning, as the controller refuses the render
// for it; a namespace that a ProjectNamespace of the manifests makes is not.
func TestHandle_ManifestsNamespaces(t *testing.T) {
	template := func(name, manifests string) *v1alpha2.ProjectTemplate {
		return &v1alpha2.ProjectTemplate{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: v1alpha2.ProjectTemplateSpec{Manifests: manifests}}
	}
	const made = "---\napiVersion: deckhouse.io/v1alpha3\nkind: ProjectNamespace\nmetadata:\n  name: backend\nspec:\n  name: backend\n" +
		"---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: settings\n  namespace: '{{ .projectName }}-backend'\n"
	const unmade = "---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: settings\n  namespace: '{{ .projectName }}-backend'\n"
	v := newValidator(t, template("made", made), template("unmade", unmade))

	create := func(t *testing.T, template string) admission.Response {
		t.Helper()
		project := projectWithParameters(map[string]any{})
		project.Name = "team"
		project.Spec.ProjectTemplateName = template
		raw, err := json.Marshal(project)
		require.NoError(t, err)
		return v.Handle(context.Background(), admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
			Operation: admissionv1.Create,
			UserInfo:  authnv1.UserInfo{Username: "alice"},
			Object:    runtime.RawExtension{Raw: raw},
		}})
	}

	t.Run("a namespace the manifests make", func(t *testing.T) {
		resp := create(t, "made")
		require.True(t, resp.Allowed, resp.Result)
		assert.Empty(t, resp.Warnings)
	})

	t.Run("a namespace nobody makes", func(t *testing.T) {
		resp := create(t, "unmade")
		require.True(t, resp.Allowed, resp.Result)
		require.Len(t, resp.Warnings, 1)
		assert.Contains(t, resp.Warnings[0], "the manifests of the 'unmade' project template put objects into namespaces that are not namespaces of the 'team' project")
		assert.Regexp(t, `: team-backend$`, resp.Warnings[0])
	})
}

// Only a resourcesTemplate and manifests are rehearsed through Helm. A chart that fails whatever it
// renders tells them apart: a project on structured fields passes, one on a Helm text or on manifests
// is refused.
func TestHandle_HelmRenderOnlyForAHelmText(t *testing.T) {
	chart := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(chart, "rehearsed.yaml"), []byte(`{{ fail "rehearsed" }}`), 0o600))
	helmClient, err := helm.NewRenderOnly(chart, logr.Discard())
	require.NoError(t, err)

	schema := v1alpha2.ParametersSchema{OpenAPIV3Schema: map[string]any{"type": "object"}}
	structured := &v1alpha2.ProjectTemplate{
		ObjectMeta: metav1.ObjectMeta{Name: "structured"},
		Spec: v1alpha2.ProjectTemplateSpec{
			ParametersSchema:    schema,
			PodSecurityStandard: v1alpha2.LiteralParam(v1alpha2.PodSecurityStandardBaseline),
		},
	}
	helmText := &v1alpha2.ProjectTemplate{
		ObjectMeta: metav1.ObjectMeta{Name: "helm"},
		Spec: v1alpha2.ProjectTemplateSpec{
			ParametersSchema:  schema,
			ResourcesTemplate: "---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cm\n",
		},
	}
	manifests := structured.DeepCopy()
	manifests.Name = "manifests"
	manifests.Spec.Manifests = "---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cm\n"
	v := newValidator(t, structured, helmText, manifests)
	v.helmClient = helmClient

	create := func(t *testing.T, template string) admission.Response {
		t.Helper()
		project := projectWithParameters(nil)
		project.Name = "team"
		project.Spec.ProjectTemplateName = template
		raw, err := json.Marshal(project)
		require.NoError(t, err)
		return v.Handle(context.Background(), admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
			Operation: admissionv1.Create,
			UserInfo:  authnv1.UserInfo{Username: "alice"},
			Object:    runtime.RawExtension{Raw: raw},
		}})
	}

	resp := create(t, "structured")
	assert.True(t, resp.Allowed, resp.Result)

	resp = create(t, "helm")
	require.False(t, resp.Allowed)
	assert.Contains(t, resp.Result.Message, "rehearsed")

	resp = create(t, "manifests")
	require.False(t, resp.Allowed)
	assert.Contains(t, resp.Result.Message, "rehearsed")
}

// The request is read as JSON, so an administrator name keeps an unescaped U+0085 that a YAML
// decoder would fold into a space, and the check sees it. A name with a line break or a C1 control is
// refused unless the update keeps it.
func TestHandle_ControlCharacterInAnAdministratorName(t *testing.T) {
	v := newValidator(t)

	for _, name := range []string{"alice\u0085x", "alice\u2028x", "alice\u2029x", "alice\u0080x", "alice\u009bx"} {
		raw, err := json.Marshal(&v1alpha3.Project{
			ObjectMeta: metav1.ObjectMeta{Name: "team"},
			Spec:       v1alpha3.ProjectSpec{Administrators: []v1alpha3.Administrator{{Kind: "User", Name: name}}},
		})
		require.NoError(t, err)

		resp := v.Handle(context.Background(), admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
			Operation: admissionv1.Create,
			UserInfo:  authnv1.UserInfo{Username: "alice"},
			Object:    runtime.RawExtension{Raw: raw},
		}})
		require.False(t, resp.Allowed, "%q", name)
		assert.Contains(t, resp.Result.Message, "must not contain control characters or line breaks")

		// an update that keeps the name passes with a warning
		resp = v.Handle(context.Background(), admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
			Operation: admissionv1.Update,
			UserInfo:  authnv1.UserInfo{Username: "alice"},
			Object:    runtime.RawExtension{Raw: raw},
			OldObject: runtime.RawExtension{Raw: raw},
		}})
		require.True(t, resp.Allowed, "%q: %v", name, resp.Result)
		assert.NotEmpty(t, resp.Warnings, "%q", name)
	}
}

// The v1alpha2 -> v1alpha3 conversion leaves administrators or resourceQuota in spec.parameters when it
// cannot give them back as they were, and the built-in templates declare neither any more, so there
// the two grant no access and set no quota. A project that holds them, as e2e-bidef-zero and
// e2e-bidef-noadm of the upgrade e2e test do on the built-in default template, can be written as it
// is, edited and moved to another built-in template that keeps the value, with a warning, and so can
// a project moved there from a template that declares the two. A value that grants or limits nothing
// passes on create too, with a warning. Any other new or changed value is refused and pointed to the
// standard field, and a request through v1alpha2, which has only the parameters, is told the shape
// the conversion lifts. Another parameter the schema does not declare is still refused, and a
// template that declares the two still checks them.
func TestHandle_WhatTheConversionLeavesInTheParameters(t *testing.T) {
	builtin := func(file string) *v1alpha2.ProjectTemplate {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join("..", "..", "..", "templates", file))
		require.NoError(t, err)
		template := new(v1alpha2.ProjectTemplate)
		require.NoError(t, yaml.Unmarshal(raw, template))
		return template
	}
	const declaring = `
type: object
properties:
  administrators:
    type: array
    minItems: 1
    items:
      type: object
      properties:
        subject: {type: string, enum: [User, Group]}
        name: {type: string}
  resourceQuota:
    type: object
    properties:
      requests: {type: object, properties: {cpu: {type: string}, memory: {type: string}}}
`
	openAPI := map[string]any{}
	require.NoError(t, yaml.Unmarshal([]byte(declaring), &openAPI))
	declares := &v1alpha2.ProjectTemplate{
		ObjectMeta: metav1.ObjectMeta{Name: "declares"},
		Spec: v1alpha2.ProjectTemplateSpec{
			ParametersSchema:    v1alpha2.ParametersSchema{OpenAPIV3Schema: openAPI},
			PodSecurityStandard: v1alpha2.LiteralParam(v1alpha2.PodSecurityStandardBaseline),
		},
	}
	v := newValidator(t, builtin("default.yaml"), builtin("secure.yaml"), declares)
	ctx := context.Background()

	onDefault := func(parameters map[string]any) *v1alpha3.Project {
		return &v1alpha3.Project{
			ObjectMeta: metav1.ObjectMeta{Name: "team"},
			Spec:       v1alpha3.ProjectSpec{ProjectTemplateName: "default", Parameters: parameters},
		}
	}
	// through names the version a request is written in, as the API server reports it to a webhook
	// with matchPolicy: Equivalent
	through := func(req admission.Request, version string) admission.Request {
		req.RequestKind = &metav1.GroupVersionKind{Group: "deckhouse.io", Version: version, Kind: "Project"}
		return req
	}
	create := func(t *testing.T, project *v1alpha3.Project, version string) admission.Response {
		t.Helper()
		raw, err := json.Marshal(project)
		require.NoError(t, err)
		return v.Handle(ctx, through(admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
			Operation: admissionv1.Create,
			UserInfo:  authnv1.UserInfo{Username: "alice"},
			Object:    runtime.RawExtension{Raw: raw},
		}}, version))
	}
	update := func(t *testing.T, user string, old, updated *v1alpha3.Project, version string) admission.Response {
		t.Helper()
		return v.Handle(ctx, through(updateRequest(t, user, old, updated), version))
	}
	const shapeOfAdministrators = "which a deckhouse.io/v1alpha2 manifest sets through this parameter when it is a non-empty list whose items hold only a subject, User or Group, and a name that is not empty and has no ASCII control character"
	const shapeOfQuota = `which a deckhouse.io/v1alpha2 manifest sets through this parameter when it is a non-empty object whose top-level keys do not start with "requests." or "limits.", whose requests and limits, if they are objects, are not empty, and whose other values and the values under requests and limits are quantities such as 2, 500m or 1Gi other than the number 0, which set no limit; leave such a limit out to keep it unset, since the string "0" is a hard limit of zero`

	t.Run("a value that grants or limits nothing passes with a warning", func(t *testing.T) {
		tests := []struct {
			name      string
			parameter string
			value     any
		}{
			{name: "an empty administrators list", parameter: "administrators", value: []any{}},
			{name: "null administrators", parameter: "administrators", value: nil},
			{name: "an empty quota", parameter: "resourceQuota", value: map[string]any{}},
			{name: "a null quota", parameter: "resourceQuota", value: nil},
			{
				name:      "a quota of the number 0, nulls and empty requests",
				parameter: "resourceQuota",
				value: map[string]any{
					"pods":     float64(0),
					"requests": map[string]any{},
					"limits":   map[string]any{"cpu": float64(0), "memory": nil},
				},
			},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				resp := create(t, onDefault(map[string]any{tt.parameter: tt.value}), "v1alpha3")
				require.True(t, resp.Allowed, resp.Result)
				require.Len(t, resp.Warnings, 1)
				assert.Equal(t, "the parameter '"+tt.parameter+"' of the 'team' project has no effect on the 'default' project template, whose parametersSchema does not declare it; remove it from the parameters",
					resp.Warnings[0])
			})
		}
	})

	t.Run("a new value that would grant or limit something is refused", func(t *testing.T) {
		tests := []struct {
			name      string
			version   string
			parameter string
			value     any
			expected  string
		}{
			{
				// a later write through v1alpha2 would lift it into spec.administrators
				name:      "administrators a v1alpha3 client puts into the parameters",
				version:   "v1alpha3",
				parameter: "administrators",
				value:     []any{map[string]any{"subject": "User", "name": "alice"}},
				expected:  "grants no access; set spec.administrators instead",
			},
			{
				name:      "administrators with an access level written through v1alpha2",
				version:   "v1alpha2",
				parameter: "administrators",
				value:     []any{map[string]any{"subject": "User", "name": "alice", "accessLevel": "Admin"}},
				expected:  "grants no access; set spec.administrators instead, " + shapeOfAdministrators,
			},
			{
				// the quota 1.77 limited the memory of
				name:      "a quota with the number 0 written through v1alpha2",
				version:   "v1alpha2",
				parameter: "resourceQuota",
				value:     map[string]any{"requests": map[string]any{"cpu": float64(0), "memory": "2Gi"}},
				expected:  "sets no quota; set spec.quota instead, " + shapeOfQuota,
			},
			{
				// a later write through v1alpha2 would lift it into spec.quota as a limit of zero
				name:      "a quota of the string 0 a v1alpha3 client puts into the parameters",
				version:   "v1alpha3",
				parameter: "resourceQuota",
				value:     map[string]any{"requests": map[string]any{"cpu": "0"}},
				expected:  "sets no quota; set spec.quota instead",
			},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				resp := create(t, onDefault(map[string]any{tt.parameter: tt.value}), tt.version)
				require.False(t, resp.Allowed)
				assert.Equal(t,
					"The project 'team' is invalid: the parameter '"+tt.parameter+"' has no effect on the 'default' project template, whose parametersSchema does not declare it, and "+tt.expected,
					resp.Result.Message)
			})
		}
	})

	t.Run("a template that declares the two takes them without a warning", func(t *testing.T) {
		project := onDefault(map[string]any{
			"administrators": []any{map[string]any{"subject": "User", "name": "alice"}},
			"resourceQuota":  map[string]any{"requests": map[string]any{"cpu": "1"}},
		})
		project.Spec.ProjectTemplateName = "declares"
		resp := create(t, project, "v1alpha3")
		assert.True(t, resp.Allowed, resp.Result)
		assert.Empty(t, resp.Warnings)
	})

	stored := []struct {
		name    string
		project *v1alpha3.Project
		// parameter is the one the conversion left in the parameters, and changed another value of it
		parameter string
		changed   any
		// kept is the end of the warning for an update that keeps the value, after the template
		kept string
		// keptThroughV1alpha2 is that end for an update through v1alpha2
		keptThroughV1alpha2 string
		// refused is a part of the denial on a move to the template that declares the two
		refused string
	}{
		{
			name: "e2e-bidef-zero, a quota with the number 0",
			project: func() *v1alpha3.Project {
				project := onDefault(map[string]any{
					"resourceQuota": map[string]any{"requests": map[string]any{"cpu": float64(0), "memory": "2Gi"}},
				})
				project.Spec.Administrators = []v1alpha3.Administrator{{Kind: "User", Name: "alice@example.com"}}
				return project
			}(),
			parameter:           "resourceQuota",
			changed:             map[string]any{"requests": map[string]any{"cpu": float64(0), "memory": "3Gi"}},
			kept:                ", and sets no quota; it is accepted because it did not change, and spec.quota is the place for a quota",
			keptThroughV1alpha2: ", and sets no quota; it is accepted because it did not change, and spec.quota is the place for a quota, " + shapeOfQuota,
			refused:             "resourceQuota.requests.cpu in body must be of type string",
		},
		{
			name: "e2e-bidef-noadm, an empty administrators list",
			project: func() *v1alpha3.Project {
				project := onDefault(map[string]any{"administrators": []any{}})
				project.Spec.Quota = corev1.ResourceList{"requests.cpu": resource.MustParse("1")}
				return project
			}(),
			parameter:           "administrators",
			changed:             []any{map[string]any{"subject": "User", "name": "bob"}},
			kept:                "; remove it from the parameters",
			keptThroughV1alpha2: "; remove it from the parameters",
			refused:             "administrators in body should have at least 1 items",
		},
		{
			name: "administrators with an access level",
			project: onDefault(map[string]any{
				"administrators": []any{map[string]any{"subject": "User", "name": "alice", "accessLevel": "Admin"}},
			}),
			parameter:           "administrators",
			changed:             []any{map[string]any{"subject": "User", "name": "bob", "accessLevel": "Admin"}},
			kept:                ", and grants no access; it is accepted because it did not change, and spec.administrators is the place for administrators",
			keptThroughV1alpha2: ", and grants no access; it is accepted because it did not change, and spec.administrators is the place for administrators, " + shapeOfAdministrators,
			refused:             "administrators.accessLevel in body is a forbidden property",
		},
	}
	for _, tt := range stored {
		t.Run(tt.name, func(t *testing.T) {
			warned := func(t *testing.T, resp admission.Response, template, end string) {
				t.Helper()
				require.True(t, resp.Allowed, resp.Result)
				require.Len(t, resp.Warnings, 1)
				assert.Equal(t, "the parameter '"+tt.parameter+"' of the 'team' project has no effect on the '"+template+"' project template, whose parametersSchema does not declare it"+end,
					resp.Warnings[0])
			}

			warned(t, update(t, "alice", tt.project, tt.project.DeepCopy(), "v1alpha3"), "default", tt.kept)

			edited := tt.project.DeepCopy()
			edited.Spec.Description = "edited"
			edited.Spec.Parameters["networkPolicy"] = "NotRestricted"
			warned(t, update(t, "alice", tt.project, edited, "v1alpha2"), "default", tt.keptThroughV1alpha2)

			moved := tt.project.DeepCopy()
			moved.Spec.ProjectTemplateName = "secure"
			warned(t, update(t, "alice", tt.project, moved, "v1alpha3"), "secure", tt.kept)

			// the value is kept whatever template the stored project is on, one that declares the two
			// included
			fromDeclaring := tt.project.DeepCopy()
			fromDeclaring.Spec.ProjectTemplateName = "declares"
			warned(t, update(t, "alice", fromDeclaring, tt.project.DeepCopy(), "v1alpha3"), "default", tt.kept)

			changed := tt.project.DeepCopy()
			changed.Spec.Parameters[tt.parameter] = tt.changed
			resp := update(t, "alice", tt.project, changed, "v1alpha3")
			assert.False(t, resp.Allowed, "changed")
			assert.Contains(t, resp.Result.Message, "the parameter '"+tt.parameter+"' has no effect on the 'default' project template")

			// the controller, which the webhook configuration leaves out anyway, is not checked
			resp = update(t, rolebindingwebhook.ControllerServiceAccount, tt.project, changed, "v1alpha3")
			assert.True(t, resp.Allowed, "changed by the controller: %v", resp.Result)
			assert.Empty(t, resp.Warnings)

			undeclared := tt.project.DeepCopy()
			undeclared.Spec.Parameters["owner"] = "alice"
			resp = update(t, "alice", tt.project, undeclared, "v1alpha3")
			assert.False(t, resp.Allowed, "another undeclared parameter")
			assert.Contains(t, resp.Result.Message, "owner in body is a forbidden property")

			moved.Spec.ProjectTemplateName = "declares"
			resp = update(t, "alice", tt.project, moved, "v1alpha3")
			assert.False(t, resp.Allowed, "moved to a template that declares the two")
			assert.Contains(t, resp.Result.Message, tt.refused)
		})
	}
}

// The garbage collector deletes a Project whose owner is gone, past the project delete check, so an
// update may not give a Project an owner: one that does not exist, or exists under another UID, deletes
// it and, through its finalizer, all its namespaces. Removing an owner deletes nothing and passes. The
// copies of the namespace owners are recorded by the controller alone: a user may not add or change the
// record, and may remove it only together with the copies it lists. The controller passes.
func TestHandle_OwnerReferencesAreNotAdded(t *testing.T) {
	v := newValidator(t)
	ctx := context.Background()

	owner := metav1.OwnerReference{APIVersion: "v1", Kind: "Namespace", Name: "victim", UID: "00000000-0000-0000-0000-000000000001"}
	plain := projectWithParameters(nil)
	owned := plain.DeepCopy()
	owned.OwnerReferences = []metav1.OwnerReference{owner}

	resp := v.Handle(ctx, updateRequest(t, "alice", plain, owned))
	assert.False(t, resp.Allowed, "an added owner is refused")
	assert.Contains(t, resp.Result.Message, `the ownerReferences of the "foo" Project cannot be added or changed`)

	changed := owned.DeepCopy()
	changed.OwnerReferences[0].UID = "00000000-0000-0000-0000-000000000002"
	resp = v.Handle(ctx, updateRequest(t, "alice", owned, changed))
	assert.False(t, resp.Allowed, "a changed owner is refused")

	resp = v.Handle(ctx, updateRequest(t, "alice", owned, plain))
	assert.True(t, resp.Allowed, "a removed owner deletes nothing")

	resp = v.Handle(ctx, updateRequest(t, "alice", owned, owned))
	assert.True(t, resp.Allowed, "the owners the Project has stay")

	recorded := plain.DeepCopy()
	recorded.Annotations = map[string]string{v1alpha3.ProjectAnnotationNamespaceOwners: string(owner.UID)}
	resp = v.Handle(ctx, updateRequest(t, "alice", plain, recorded))
	assert.False(t, resp.Allowed, "the record of the copied owners is the controller's")
	assert.Contains(t, resp.Result.Message, v1alpha3.ProjectAnnotationNamespaceOwners)
	resp = v.Handle(ctx, updateRequest(t, "alice", recorded, plain))
	assert.True(t, resp.Allowed, "a record without the owners it lists is removed, as a whole-object replace does")

	copied := owned.DeepCopy()
	copied.Annotations = map[string]string{v1alpha3.ProjectAnnotationNamespaceOwners: string(owner.UID)}
	resp = v.Handle(ctx, updateRequest(t, "alice", copied, plain))
	assert.True(t, resp.Allowed, "the copies and their record are removed together, as a whole-object replace does")
	resp = v.Handle(ctx, updateRequest(t, "alice", copied, owned))
	assert.False(t, resp.Allowed, "a record is not removed while a copy it lists stays")
	assert.Contains(t, resp.Result.Message, v1alpha3.ProjectAnnotationNamespaceOwners)
	resp = v.Handle(ctx, updateRequest(t, "alice", copied, copied))
	assert.True(t, resp.Allowed, "the record stays as it is")

	rewritten := copied.DeepCopy()
	rewritten.Annotations[v1alpha3.ProjectAnnotationNamespaceOwners] = "00000000-0000-0000-0000-000000000002"
	resp = v.Handle(ctx, updateRequest(t, "alice", copied, rewritten))
	assert.False(t, resp.Allowed, "the record of the copied owners is not changed by users")

	resp = v.Handle(ctx, updateRequest(t, rolebindingwebhook.ControllerServiceAccount, plain, owned))
	assert.True(t, resp.Allowed, "the controller copies the owners of the namespace")
}

func TestReleasedProjectAdmission(t *testing.T) {
	const marker = "projects.deckhouse.io/released-from-template"
	v := newValidator(t)
	old := projectWithParameters(nil)
	protected := old.DeepCopy()
	protected.Annotations = map[string]string{marker: "v1/released/project/namespace"}
	changed := protected.DeepCopy()
	changed.Spec.Description = "user edit"
	for _, pair := range [][2]*v1alpha3.Project{{old, protected}, {protected, old}, {protected, changed}} {
		response := v.Handle(t.Context(), updateRequest(t, "alice", pair[0], pair[1]))
		require.False(t, response.Allowed)
		require.Contains(t, response.Result.Message, marker)
	}
}

func TestReleasedProjectExternalFinalizer(t *testing.T) {
	const marker = v1alpha3.ProjectAnnotationReleased
	const mtm = v1alpha3.ProjectFinalizer
	const external = "example.org/controller"
	const other = "example.org/other"
	v := newValidator(t)
	for _, test := range []string{"remove", "last", "live", "remove MTM", "replace", "add", "marker", "spec", "label", "owner", "unknown field", "no change", "reorder"} {
		t.Run(test, func(t *testing.T) {
			p := projectWithParameters(nil)
			now := metav1.Now()
			p.DeletionTimestamp = &now
			p.Finalizers = []string{external, mtm, other}
			p.Annotations = map[string]string{marker: "v1/released/p/n"}
			if test == "live" {
				p.DeletionTimestamp = nil
			}
			if test == "last" {
				p.Finalizers = []string{external}
			}
			next := p.DeepCopy()
			next.Finalizers = next.Finalizers[1:]
			switch test {
			case "remove MTM":
				next.Finalizers = []string{external, other}
			case "replace":
				next.Finalizers = []string{mtm, "example.org/replaced"}
			case "add":
				next.Finalizers = append(next.Finalizers, external)
			case "marker":
				delete(next.Annotations, marker)
			case "spec":
				next.Spec.Description = "changed"
			case "label":
				next.Labels = map[string]string{"changed": "yes"}
			case "owner":
				next.OwnerReferences = []metav1.OwnerReference{{UID: "other"}}
			case "no change":
				next.Finalizers = p.Finalizers
			case "reorder":
				next.Finalizers = []string{other, mtm}
			}
			req := updateRequest(t, "system:serviceaccount:other:controller", p, next)
			if test == "unknown field" {
				var obj map[string]any
				require.NoError(t, json.Unmarshal(req.Object.Raw, &obj))
				require.NoError(t, unstructured.SetNestedField(obj, "future", "spec", "unknown"))
				var err error
				req.Object.Raw, err = json.Marshal(obj)
				require.NoError(t, err)
			}
			got := v.Handle(t.Context(), req)
			require.Equal(t, test == "remove" || test == "last", got.Allowed, "%v", got.Result)
			if test != "no change" {
				guard := v.validateReturn(t.Context(), req)
				require.Equal(t, test == "remove" || test == "last", guard.Allowed, "%v", guard.Result)
			}
		})
	}
}

func TestReleasedProjectFinalizerPreservesGrantsAndProtectedFields(t *testing.T) {
	old := grantsProject("team", nil)
	now := metav1.Now()
	old.DeletionTimestamp = &now
	old.ResourceVersion = "5"
	old.Annotations = map[string]string{v1alpha3.ProjectAnnotationReleased: "v1/released/p/n", v1alpha3.ProjectAnnotationAdoptedNamespaceUID: "n"}
	old.Finalizers = []string{"other.example/controller", v1alpha3.ProjectFinalizer}
	stored := old.DeepCopy()
	stored.Spec.Grants = &v1alpha3.ProjectGrants{GrantPolicies: []string{"web"}}
	v := newValidator(t, stored)
	updated := old.DeepCopy()
	updated.Finalizers = updated.Finalizers[1:]
	t.Run("alpha2 omits grants", func(t *testing.T) {
		req := updateRequest(t, "operator", old, updated)
		req.RequestKind = grantRequest(admissionv1.Update, "v1alpha2").RequestKind
		response := v.Handle(t.Context(), req)
		require.False(t, response.Allowed)
		require.Contains(t, response.Result.Message, "would erase")
		response = v.validateReturn(t.Context(), req)
		require.False(t, response.Allowed)
		require.Contains(t, response.Result.Message, "would erase")
	})
	t.Run("protected UID", func(t *testing.T) {
		updated.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID] = "other"
		req := updateRequest(t, "operator", old, updated)
		response := adoptedNamespaceMutator{}.Handle(t.Context(), req)
		require.False(t, response.Allowed)
	})
}

func TestNamespaceManagementRejectsImplicitExit(t *testing.T) {
	old := projectWithParameters(nil)
	old.Labels = map[string]string{v1alpha3.LabelManagedThroughNamespace: "true"}
	old.Annotations = map[string]string{v1alpha3.ProjectAnnotationAdoptedNamespaceUID: "ns", v1alpha3.ProjectAnnotationAdoptedGeneration: "33"}
	old.Generation = 33
	v := newValidator(t)
	for name, change := range map[string]func(*v1alpha3.Project){
		"parameters": func(p *v1alpha3.Project) { p.Spec.Parameters = map[string]any{"requiredRequests": true} },
		"template":   func(p *v1alpha3.Project) { p.Spec.ProjectTemplateName = "simple" },
		"metadata":   func(p *v1alpha3.Project) { p.Labels["team"] = "dev" },
		"annotation": func(p *v1alpha3.Project) { p.Annotations["note"] = "copied" },
		"finalizer":  func(p *v1alpha3.Project) { p.Finalizers = []string{"example.com/test"} },
	} {
		t.Run(name, func(t *testing.T) {
			next := old.DeepCopy()
			change(next)
			resp := v.Handle(t.Context(), updateRequest(t, "alice", old, next))
			require.False(t, resp.Allowed)
			assert.Contains(t, resp.Result.Message, "Namespace")
		})
	}
	require.True(t, v.Handle(t.Context(), updateRequest(t, "alice", old, old)).Allowed)
	delete(old.Labels, v1alpha3.LabelManagedThroughNamespace)
	next := old.DeepCopy()
	next.Labels = map[string]string{"team": "dev"}
	require.True(t, v.Handle(t.Context(), updateRequest(t, "alice", old, next)).Allowed)
}

func TestManagementModeRejectsCopiesAndImplicitTransitions(t *testing.T) {
	for _, mode := range []string{"Namespace", "Project"} {
		t.Run(mode, func(t *testing.T) {
			v := newValidator(t)
			p := projectWithParameters(nil)
			p.Spec.ManagementMode = mode
			raw, err := json.Marshal(p)
			require.NoError(t, err)
			req := admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{Operation: admissionv1.Create, UserInfo: authnv1.UserInfo{Username: "tenant"}, Object: runtime.RawExtension{Raw: raw}}}
			if mode == "Namespace" {
				require.False(t, v.Handle(t.Context(), req).Allowed)
			}
			p.Annotations = map[string]string{v1alpha3.ProjectAnnotationPromotion: "copied"}
			req.Object.Raw, err = json.Marshal(p)
			require.NoError(t, err)
			require.False(t, v.Handle(t.Context(), req).Allowed)
		})
	}
}

func TestTransferAuthorization(t *testing.T) {
	for _, version := range []string{"v1alpha2", "v1alpha3"} {
		for _, choice := range []string{"auto", "manual"} {
			for _, decision := range []string{"allow", "deny", "no decision", "error", "unavailable"} {
				for at := 1; at <= 3; at++ {
					if decision == "allow" && at != 3 {
						continue
					}
					t.Run(fmt.Sprintf("%s/%s/%s/%d", version, choice, decision, at), func(t *testing.T) {
						p := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "foo", UID: "project-uid", Generation: 33, Labels: map[string]string{v1alpha3.LabelManagedThroughNamespace: "true", v1alpha3.ResourceLabelProject: "foo"}, Annotations: map[string]string{v1alpha3.ProjectAnnotationAdoptedNamespaceUID: "ns-uid", v1alpha3.ProjectAnnotationNamespaceOutsideRelease: "true"}}, Spec: v1alpha3.ProjectSpec{ManagementMode: "Namespace"}}
						p.Status.State = "Deployed"
						p.Status.ObservedGeneration = p.Generation
						p.SetConditionTrue(v1alpha3.ProjectConditionManagementModeReady)
						ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "foo", UID: "ns-uid", Labels: map[string]string{v1alpha3.LabelManagedThroughNamespace: "true", v1alpha3.ResourceLabelProject: "foo"}}}
						tpl := &v1alpha2.ProjectTemplate{ObjectMeta: metav1.ObjectMeta{Name: "simple", UID: "simple"}, Spec: v1alpha2.ProjectTemplateSpec{ParametersSchema: v1alpha2.ParametersSchema{OpenAPIV3Schema: map[string]any{"type": "object", "properties": map[string]any{"requiredRequests": map[string]any{"type": "boolean"}}}}}}
						v := newValidator(t, p, ns, tpl)
						next := p.DeepCopy()
						next.Spec.ManagementMode = "Project"
						if choice == "manual" {
							next.Spec.ProjectTemplateName = "simple"
						}
						req := updateRequest(t, "alice", p, next)
						req.RequestKind = &metav1.GroupVersionKind{Group: "deckhouse.io", Version: version, Kind: "Project"}
						req.UserInfo.UID = "uid"
						req.UserInfo.Groups = []string{"staff"}
						req.UserInfo.Extra = map[string]authnv1.ExtraValue{"team": {"ops"}}
						dry := true
						req.DryRun = &dry
						count := 0
						v.client = newClientBuilder(t, p, ns, tpl).WithInterceptorFuncs(interceptor.Funcs{Create: func(_ context.Context, _ client.WithWatch, o client.Object, _ ...client.CreateOption) error {
							review := o.(*authorizationv1.SubjectAccessReview)
							count++
							expected := []authorizationv1.ResourceAttributes{{Verb: "create", Group: "deckhouse.io", Version: version, Resource: "projects"}, {Verb: "update", Resource: "namespaces", Namespace: "foo", Name: "foo", Version: "v1"}, {Verb: "delete", Resource: "namespaces", Namespace: "foo", Name: "foo", Version: "v1"}}
							require.LessOrEqual(t, count, len(expected))
							require.Equal(t, expected[count-1], *review.Spec.ResourceAttributes)
							require.Equal(t, "alice", review.Spec.User)
							require.Equal(t, "uid", review.Spec.UID)
							require.Equal(t, req.UserInfo.Groups, review.Spec.Groups)
							require.Equal(t, authorizationv1.ExtraValue{"ops"}, review.Spec.Extra["team"])
							review.Status.Allowed = true
							if count == at {
								switch decision {
								case "deny":
									review.Status.Denied = true
								case "no decision":
									review.Status.Allowed = false
								case "error":
									review.Status.EvaluationError = "not available"
								case "unavailable":
									return errors.New("unavailable")
								}
							}
							return nil
						}}).Build()
						for range 2 {
							resp := modeMutator{reader: v.client}.Handle(t.Context(), req)
							require.True(t, resp.Allowed, "%v", resp.Result)
							req.Object.Raw = mutated(t, req, resp)
						}
						var got v1alpha3.Project
						require.NoError(t, json.Unmarshal(req.Object.Raw, &got))
						require.Equal(t, "simple", got.Spec.ProjectTemplateName)
						require.True(t, strings.HasPrefix(got.Annotations[v1alpha3.ProjectAnnotationPromotion], choice+"/"))
						resp := v.Handle(t.Context(), req)
						require.Equal(t, at, count, "%v", resp.Result)
						require.Equal(t, decision == "allow", resp.Allowed, "%v", resp.Result)
					})
				}
			}
		}
	}
}

func TestOrdinaryTemplateBeforeValidation(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "templates", "simple.yaml"))
	require.NoError(t, err)
	tpl := new(v1alpha2.ProjectTemplate)
	require.NoError(t, yaml.Unmarshal(data, tpl))
	for _, version := range []string{"v1alpha2", "v1alpha3"} {
		for _, name := range []string{"omitted", "empty", "named"} {
			t.Run(version+"/"+name, func(t *testing.T) {
				v := newValidator(t, tpl.DeepCopy())
				for _, value := range []any{false, "invalid"} {
					spec := map[string]any{"parameters": map[string]any{"requiredRequests": value}}
					switch name {
					case "named":
						spec["projectTemplateName"] = "simple"
					case "empty":
						spec["projectTemplateName"] = ""
					}
					raw, err := json.Marshal(map[string]any{"metadata": map[string]any{"name": "sample"}, "spec": spec})
					require.NoError(t, err)
					dry := true
					req := admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
						Operation: admissionv1.Create, Name: "sample", UserInfo: authnv1.UserInfo{Username: "alice"},
						RequestKind: &metav1.GroupVersionKind{Group: "deckhouse.io", Version: version, Kind: "Project"},
						Object:      runtime.RawExtension{Raw: raw}, DryRun: &dry,
					}}
					resp := modeMutator{reader: v.client}.Handle(t.Context(), req)
					require.True(t, resp.Allowed, "%v", resp.Result)
					req.Object.Raw = mutated(t, req, resp)
					var p v1alpha3.Project
					require.NoError(t, json.Unmarshal(req.Object.Raw, &p))
					require.Equal(t, "simple", p.Spec.ProjectTemplateName)
					response := v.Handle(t.Context(), req)
					require.Equal(t, value == false, response.Allowed, "%v", response.Result)
					if value == "invalid" {
						require.Contains(t, response.Result.Message, "requiredRequests")
					}
				}
			})
		}
	}
}

func TestAutoSelectionRequiresExplicitRetry(t *testing.T) {
	p := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "foo", Generation: 2, Labels: map[string]string{v1alpha3.LabelManagedThroughNamespace: "true"}, Annotations: map[string]string{v1alpha3.ProjectAnnotationAdoptedNamespaceUID: "first", v1alpha3.ProjectAnnotationPromotion: "auto/previous"}}, Spec: v1alpha3.ProjectSpec{ManagementMode: "Project", ProjectTemplateName: "simple"}}
	p.Status.ObservedGeneration = 2
	v1alpha3.SetConditionWithReason(&p.Status.Conditions, v1alpha3.ProjectConditionManagementModeReady, corev1.ConditionFalse, "PromotionInputChanged", "changed")
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "foo", UID: "first", Labels: map[string]string{v1alpha3.LabelManagedThroughNamespace: "true", v1alpha3.ResourceLabelProject: "foo", "security.deckhouse.io/pod-policy": "baseline"}}}
	v := newValidator(t, p, ns, &v1alpha2.ProjectTemplate{ObjectMeta: metav1.ObjectMeta{Name: "simple"}}, &v1alpha2.ProjectTemplate{ObjectMeta: metav1.ObjectMeta{Name: "default"}})
	m := modeMutator{reader: v.client}
	req := updateRequest(t, "alice", p, p.DeepCopy())
	r := m.Handle(t.Context(), req)
	require.False(t, r.Allowed, "a repeated patch retaining the old selection cannot confirm a manual transfer")
	require.Contains(t, r.Result.Message, "null")
	cleared := p.DeepCopy()
	cleared.Spec.ProjectTemplateName = ""
	req = updateRequest(t, "alice", p, cleared)
	r = m.Handle(t.Context(), req)
	require.True(t, r.Allowed, "%v", r.Result)
	var got v1alpha3.Project
	require.NoError(t, json.Unmarshal(mutated(t, req, r), &got))
	require.Equal(t, "default", got.Spec.ProjectTemplateName)
	require.True(t, strings.HasPrefix(got.Annotations[v1alpha3.ProjectAnnotationPromotion], "auto/"))
}

func TestPromotionNamespaceRequiresExternalCleanup(t *testing.T) {
	p := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{
		Name: "foo", Annotations: map[string]string{v1alpha3.ProjectAnnotationAdoptedNamespaceUID: "ns-uid"},
	}}
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name: p.Name, UID: "ns-uid",
		Labels: map[string]string{v1alpha3.LabelManagedThroughNamespace: "true", v1alpha3.ResourceLabelProject: p.Name},
	}}
	check := func() error {
		_, err := promotionNamespace(t.Context(), newClientBuilder(t, ns).Build(), p)
		return err
	}
	ns.Spec.Finalizers = []corev1.FinalizerName{corev1.FinalizerKubernetes}
	require.NoError(t, check())
	ns.Finalizers = []string{"example.org/cleanup"}
	require.ErrorContains(t, check(), "external ownership")
	ns.Finalizers = nil
	ns.OwnerReferences = []metav1.OwnerReference{{Name: "external", UID: "owner-uid"}}
	require.ErrorContains(t, check(), "external ownership")
}

func TestTransferRejectsUndeclaredLegacyParameters(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "templates", "simple.yaml"))
	require.NoError(t, err)
	tpl := new(v1alpha2.ProjectTemplate)
	require.NoError(t, yaml.Unmarshal(data, tpl))
	for _, legacy := range []bool{false, true} {
		for name, value := range map[string]any{"resourceQuota": map[string]any{"requests": map[string]any{"cpu": float64(0)}}, "administrators": []any{}} {
			p := &v1alpha3.Project{Spec: v1alpha3.ProjectSpec{ManagementMode: "Project", ProjectTemplateName: "simple", Parameters: map[string]any{name: value}}}
			old := &v1alpha3.Project{Spec: v1alpha3.ProjectSpec{ManagementMode: "Namespace"}}
			denied, _ := undeclaredLeftovers(p, old, tpl, legacy)
			require.Contains(t, denied, name)
			denied, warnings := undeclaredLeftovers(p, nil, tpl, legacy)
			require.Empty(t, denied)
			require.Len(t, warnings, 1)
		}
	}
}

func TestConfirmUnchangedManualSelection(t *testing.T) {
	project := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{
		Name: "team", UID: "project", Generation: 3,
		Labels:      map[string]string{v1alpha3.LabelManagedThroughNamespace: "true"},
		Annotations: map[string]string{v1alpha3.ProjectAnnotationAdoptedNamespaceUID: "ns"},
	}, Spec: v1alpha3.ProjectSpec{ManagementMode: "Project", ProjectTemplateName: "simple", Parameters: map[string]any{"requiredRequests": false}}}
	project.Status.ObservedGeneration = project.Generation
	v1alpha3.SetConditionWithReason(&project.Status.Conditions, v1alpha3.ProjectConditionManagementModeReady, corev1.ConditionFalse, v1alpha3.ProjectReasonPromotionInputChanged, "changed")
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name: project.Name, UID: "ns", Labels: map[string]string{v1alpha3.LabelManagedThroughNamespace: "true", v1alpha3.ResourceLabelProject: project.Name},
	}}
	tpl := &v1alpha2.ProjectTemplate{ObjectMeta: metav1.ObjectMeta{Name: "simple", UID: "template", Generation: 1}}
	key := v1alpha3.ProjectAnnotationPromotion
	project.Annotations[key] = nsmanager.PromotionRecord(project, ns, tpl, project.Spec, false)
	tpl.Generation++
	handler := modeMutator{reader: newClientBuilder(t, ns, tpl).Build()}
	req := updateRequest(t, "alice", project, project.DeepCopy())
	response := handler.Handle(t.Context(), req)
	require.True(t, response.Allowed, "%v", response.Result)
	var got v1alpha3.Project
	require.NoError(t, json.Unmarshal(mutated(t, req, response), &got))
	require.Equal(t, project.Spec, got.Spec)
	require.NotEqual(t, project.Annotations[key], got.Annotations[key])
	require.Equal(t, nsmanager.PromotionRecord(project, ns, tpl, project.Spec, false), got.Annotations[key])
}

func TestReturnToNamespaceRequiresDedicatedPermission(t *testing.T) {
	const key = "projects.deckhouse.io/return-to-namespace"
	for _, version := range []string{"v1alpha2", "v1alpha3"} {
		t.Run(version, func(t *testing.T) {
			p := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "foo", UID: "p", ResourceVersion: "9", Generation: 2, Annotations: map[string]string{v1alpha3.ProjectAnnotationNamespaceOutsideRelease: "true"}}, Spec: v1alpha3.ProjectSpec{ProjectTemplateName: "simple"}}
			p.Status.State = "Deployed"
			p.Status.ObservedGeneration = 2
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "foo", UID: "ns", Labels: map[string]string{v1alpha3.ResourceLabelProject: "foo"}}}
			next := p.DeepCopy()
			next.Annotations[key] = "p/ns/9"
			req := updateRequest(t, "operator", p, next)
			req.RequestKind = &metav1.GroupVersionKind{Group: "deckhouse.io", Version: version, Kind: "Project"}
			v := newValidator(t, p, ns)
			checked := false
			v.client = newClientBuilder(t, p, ns).WithInterceptorFuncs(interceptor.Funcs{Create: func(_ context.Context, _ client.WithWatch, obj client.Object, _ ...client.CreateOption) error {
				review := obj.(*authorizationv1.SubjectAccessReview)
				a := review.Spec.ResourceAttributes
				if a.Subresource == "returntonamespace" {
					checked = true
					require.Equal(t, authorizationv1.ResourceAttributes{Group: "deckhouse.io", Version: version, Resource: "projects", Subresource: "returntonamespace", Name: "foo", Verb: "update"}, *a)
					return nil
				}
				review.Status.Allowed = true
				return nil
			}}).Build()
			r := v.validateReturn(t.Context(), req)
			require.True(t, checked)
			require.False(t, r.Allowed)
			require.Contains(t, r.Result.Message, "projects/returntonamespace")
			next.Annotations[v1alpha3.ProjectAnnotationReturnReceipt] = "receipt"
			for _, actor := range []string{"operator", "system:serviceaccount:d8-system:deckhouse", "system:serviceaccount:d8-multitenancy-manager:multitenancy-manager"} {
				create := updateRequest(t, actor, p, next)
				create.Operation = admissionv1.Create
				create.OldObject = runtime.RawExtension{}
				require.False(t, v.validateReturn(t.Context(), create).Allowed)
				require.False(t, v.validateReturn(t.Context(), updateRequest(t, actor, next, p)).Allowed)
			}
		})
	}
}

func TestTransferGuardStatusAndServiceFields(t *testing.T) {
	before := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "app", UID: "project", ResourceVersion: "opaque", Annotations: map[string]string{
		v1alpha3.ProjectAnnotationReleased:         "v1/promoting/project/ns",
		v1alpha3.ProjectAnnotationPromotion:        "committed/manual/example",
		v1alpha3.ProjectAnnotationPromotionReceipt: "existing",
	}, Labels: map[string]string{v1alpha3.LabelManagedThroughNamespace: "true"}}, Spec: v1alpha3.ProjectSpec{ManagementMode: v1alpha3.ManagementModeProject, ProjectTemplateName: "simple"}}
	v := newValidator(t, before)
	for _, who := range []string{"operator", "system:serviceaccount:d8-system:deckhouse"} {
		next := before.DeepCopy()
		next.Status.State = "Error"
		r := updateRequest(t, who, before, next)
		r.SubResource = "status"
		require.False(t, v.validateReturn(t.Context(), r).Allowed)
		for _, field := range []string{v1alpha3.ProjectAnnotationReleased, v1alpha3.ProjectAnnotationPromotionReceipt, v1alpha3.ProjectAnnotationPromotion, v1alpha3.ProjectAnnotationRetained} {
			next = before.DeepCopy()
			next.Annotations[field] = "foreign"
			require.False(t, v.validateReturn(t.Context(), updateRequest(t, who, before, next)).Allowed, field)
		}
	}
	next := before.DeepCopy()
	next.Status.State = "Error"
	r := updateRequest(t, "system:serviceaccount:d8-multitenancy-manager:multitenancy-manager", before, next)
	r.SubResource = "status"
	require.True(t, v.validateReturn(t.Context(), r).Allowed)
}

func TestTransferChecksSystemWriterRights(t *testing.T) {
	for _, username := range []string{"system:sudouser", rolebindingwebhook.DeckhouseServiceAccount, "system:serviceaccount:kube-system:example", rolebindingwebhook.ControllerServiceAccount} {
		t.Run(username, func(t *testing.T) {
			p := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: "team", Generation: 2, Labels: map[string]string{v1alpha3.LabelManagedThroughNamespace: "true"}, Annotations: map[string]string{v1alpha3.ProjectAnnotationAdoptedNamespaceUID: "ns"}}, Spec: v1alpha3.ProjectSpec{ManagementMode: v1alpha3.ManagementModeNamespace}}
			p.Status.State = v1alpha3.ProjectStateDeployed
			p.Status.ObservedGeneration = p.Generation
			p.SetConditionTrue(v1alpha3.ProjectConditionManagementModeReady)
			ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: p.Name, UID: "ns", Labels: map[string]string{v1alpha3.LabelManagedThroughNamespace: "true", v1alpha3.ResourceLabelProject: p.Name}}}
			tpl := &v1alpha2.ProjectTemplate{ObjectMeta: metav1.ObjectMeta{Name: "simple"}}
			v := newValidator(t, p, ns, tpl)
			calls := 0
			v.client = newClientBuilder(t, p, ns, tpl).WithInterceptorFuncs(interceptor.Funcs{Create: func(_ context.Context, _ client.WithWatch, obj client.Object, _ ...client.CreateOption) error {
				review := obj.(*authorizationv1.SubjectAccessReview)
				require.Equal(t, username, review.Spec.User)
				review.Status.Denied = true
				calls++
				return nil
			}}).Build()
			next := p.DeepCopy()
			next.Spec.ManagementMode = v1alpha3.ManagementModeProject
			next.Spec.ProjectTemplateName = "simple"
			resp := modeMutator{reader: v.client, validator: v}.Handle(t.Context(), updateRequest(t, username, p, next))
			if username == rolebindingwebhook.ControllerServiceAccount {
				require.True(t, resp.Allowed)
				require.Empty(t, resp.Patches)
				require.Zero(t, calls)
				return
			}
			require.Equal(t, 1, calls)
			require.False(t, resp.Allowed)
			require.Contains(t, resp.Result.Message, "requires create on projects")
		})
	}
}
