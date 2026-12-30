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

package validation

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	admissionv1 "k8s.io/api/admission/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/deckhouse/module-sdk/pkg/settingscheck"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/schedule"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/addonutils"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/openapi"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha2"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1beta1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/helpers"
	"github.com/deckhouse/deckhouse/pkg/log"
	metricstorage "github.com/deckhouse/deckhouse/pkg/metrics-storage"
)

const (
	v2ModuleName = "v2-module"
	v2Repository = "deckhouse"
	v2Version    = "v1.2.0"
)

// fakeModulePackageManager implements the modulePackageManager interface for tests.
type fakeModulePackageManager struct {
	disableRequired bool
	disableMessage  string
	enabled         map[string]bool

	validateResult  settingscheck.Result
	validateErr     error
	validateCalled  bool
	validateVersion int

	checkErr       error
	checkCalled    bool
	gotConstraints schedule.Constraints

	exclusiveErr error
	gotExclusive string
}

// GetPackageDisableConfirmation returns the active revision's disable policy.
func (f *fakeModulePackageManager) GetPackageDisableConfirmation(_ string) (string, bool) {
	return f.disableMessage, f.disableRequired
}

func (f *fakeModulePackageManager) IsPackageEnabled(name string) bool {
	return f.enabled[name]
}

func (f *fakeModulePackageManager) GetEnabledModuleNames() []string {
	names := make([]string, 0, len(f.enabled))
	for name, on := range f.enabled {
		if on {
			names = append(names, name)
		}
	}
	return names
}

func (f *fakeModulePackageManager) ValidatePackageSettings(_ context.Context, _ string, settingsVersion int, _ addonutils.Values) (settingscheck.Result, error) {
	f.validateCalled = true
	f.validateVersion = settingsVersion
	return f.validateResult, f.validateErr
}

func (f *fakeModulePackageManager) CheckConstraints(_ string, constraints schedule.Constraints) error {
	f.checkCalled = true
	f.gotConstraints = constraints
	return f.checkErr
}

func (f *fakeModulePackageManager) ValidateModuleExclusiveGroup(group string) error {
	f.gotExclusive = group
	return f.exclusiveErr
}

// newModuleV2 builds the v1beta1 Module a ModuleConfig feeds; installed marks the version as running.
func newModuleV2(installed bool) *v1beta1.Module {
	module := &v1beta1.Module{
		ObjectMeta: metav1.ObjectMeta{Name: v2ModuleName},
		Spec: v1beta1.ModuleSpec{
			PackageRepositoryName: v2Repository,
			PackageVersion:        v2Version,
		},
	}
	if installed {
		module.Status.CurrentVersion = &v1beta1.ModuleStatusVersion{Version: v2Version}
	}
	return module
}

// ranModuleV2 is newModuleV2(true) after a successful run: its settings checkpoint is written.
func ranModuleV2(settings string) *v1beta1.Module {
	module := newModuleV2(true)
	module.Status.LastAppliedConfiguration = runtime.RawExtension{Raw: []byte(settings)}
	return module
}

// newMPV builds the package version newModuleV2 selects.
func newMPV(meta *v1alpha1.ModulePackageVersionStatusMetadata, schema *openapi.OpenAPIV3Schema) *v1alpha1.ModulePackageVersion {
	mpv := &v1alpha1.ModulePackageVersion{
		ObjectMeta: metav1.ObjectMeta{Name: v1alpha1.MakeModulePackageVersionName(v2Repository, v2ModuleName, v2Version)},
		Status:     v1alpha1.ModulePackageVersionStatus{PackageMetadata: meta},
	}
	if schema != nil {
		mpv.Status.PackageSchemas = &v1alpha1.PackageVersionStatusSchemas{
			SettingsSchema: &v1alpha1.PackageSchema{OpenAPIV3Schema: schema},
		}
	}
	return mpv
}

// withConversions publishes the settings conversions on the package version.
func withConversions(mpv *v1alpha1.ModulePackageVersion, conversions ...v1alpha1.PackageSettingsConversion) *v1alpha1.ModulePackageVersion {
	mpv.Status.PackageSchemas.SettingsConversions = conversions
	return mpv
}

// renameCountConversion is version 2 of v2SettingsSchema: version 1 named "replicas" "count".
var renameCountConversion = v1alpha1.PackageSettingsConversion{
	Version: 2,
	Expr:    []string{"if .count != null then .replicas = .count end", "del(.count)"},
}

// v2SettingsSchema requires a string "replicas" and freezes "storageClass" once the version runs.
func v2SettingsSchema() *openapi.OpenAPIV3Schema {
	return &openapi.OpenAPIV3Schema{
		Type: openapi.StringOrArray{"object"},
		Properties: map[string]openapi.OpenAPIV3Schema{
			"replicas":     {Type: openapi.StringOrArray{"string"}},
			"storageClass": {Type: openapi.StringOrArray{"string"}, XImmutable: true},
			"tier": {
				Type:         openapi.StringOrArray{"string"},
				XValidations: []openapi.ValidationRule{{Expression: "self == oldSelf || oldSelf != 'gold'", Message: "gold tier is sticky"}},
			},
		},
		Required: []string{"replicas"},
	}
}

// newTestDepsV2 builds what both Module v2 handlers take besides the package manager.
func newTestDepsV2(t *testing.T, allowExperimental bool, objs ...client.Object) (client.Client, metricstorage.Storage, *helpers.DeckhouseSettingsContainer) {
	t.Helper()

	scheme := runtime.NewScheme()
	require.NoError(t, v1alpha1.AddToScheme(scheme))
	require.NoError(t, v1alpha2.AddToScheme(scheme))
	require.NoError(t, v1beta1.AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))

	fakeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()

	metricStorage := metricstorage.NewMetricStorage(metricstorage.WithNewRegistry(), metricstorage.WithLogger(log.NewNop()))

	deckhouseSettings := helpers.DefaultDeckhouseSettings()
	deckhouseSettings.AllowExperimentalModules = allowExperimental
	settings := helpers.NewDeckhouseSettingsContainer(deckhouseSettings, metricStorage)

	return fakeClient, metricStorage, settings
}

func callHandler(t *testing.T, handler http.Handler, review *admissionv1.AdmissionReview) *admissionv1.AdmissionResponse {
	t.Helper()

	body, err := json.Marshal(review)
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodPost, "/validate", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)

	require.Equal(t, http.StatusOK, recorder.Code)

	var response admissionv1.AdmissionReview
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	require.NotNil(t, response.Response)

	return response.Response
}

// assertResponse checks the verdict and, for a rejection, the message fragment.
func assertResponse(t *testing.T, resp *admissionv1.AdmissionResponse, wantAllowed bool, wantMessage string) {
	t.Helper()

	if wantAllowed {
		assert.True(t, resp.Allowed, "unexpected rejection: %v", resp.Result)
		return
	}

	require.False(t, resp.Allowed)
	require.NotNil(t, resp.Result)
	assert.Contains(t, resp.Result.Message, wantMessage)
}

func newAdmissionReview(operation string, obj, oldObj any) *admissionv1.AdmissionReview {
	review := &admissionv1.AdmissionReview{
		TypeMeta: metav1.TypeMeta{APIVersion: "admission.k8s.io/v1", Kind: "AdmissionReview"},
		Request:  &admissionv1.AdmissionRequest{UID: "test-uid", Operation: admissionv1.Operation(operation)},
	}
	if obj != nil {
		raw, _ := json.Marshal(obj)
		review.Request.Object = runtime.RawExtension{Raw: raw}
	}
	if oldObj != nil {
		raw, _ := json.Marshal(oldObj)
		review.Request.OldObject = runtime.RawExtension{Raw: raw}
	}
	return review
}

func TestSettingsConverterMixedStatusFormats(t *testing.T) {
	converter, err := settingsConverter(&v1alpha1.PackageVersionStatusSchemas{
		SettingsConversions: []v1alpha1.PackageSettingsConversion{
			{Version: 2, Expr: []string{".b = .a", "del(.a)"}},
			{Version: 3, Up: []string{".c = .b", "del(.b)"}, Down: []string{".b = .c", "del(.c)"}},
		},
	})
	require.NoError(t, err)
	settings, err := convertSettingsToLatest(converter, 1, map[string]any{"a": "value"})
	require.NoError(t, err)
	require.Equal(t, map[string]any{"c": "value"}, settings)
}
