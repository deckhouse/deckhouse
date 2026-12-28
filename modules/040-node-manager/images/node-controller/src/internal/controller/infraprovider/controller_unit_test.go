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

package infraprovider

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/deckhouse/node-controller/internal/cloudprovider"
	"github.com/deckhouse/node-controller/internal/register"
)

func TestReasonForErrorClassifiesNotFoundTemplateSecretAsInvalidReference(t *testing.T) {
	err := apierrors.NewNotFound(corev1.Resource("secrets"), "provider-template-secret")

	assert.Equal(t, v1alpha1.ReasonInvalidReference, reasonForError(err))
}

func TestReasonForErrorUsesTypedReason(t *testing.T) {
	for _, reason := range []string{
		v1alpha1.ReasonRevisionMismatch,
		v1alpha1.ReasonKindNotServed,
		v1alpha1.ReasonUnsupportedContractVersion,
		v1alpha1.ReasonInvalidTemplate,
		v1alpha1.ReasonInvalidConfiguration,
	} {
		t.Run(reason, func(t *testing.T) {
			err := fmt.Errorf("validate: %w", cloudprovider.WithReason(reason, errors.New("failed")))
			assert.Equal(t, reason, reasonForError(err))
		})
	}

	forbidden := apierrors.NewForbidden(corev1.Resource("secrets"), "provider", nil)
	err := cloudprovider.WithReason(v1alpha1.ReasonInvalidReference, forbidden)
	assert.Equal(t, v1alpha1.ReasonAccessDenied, reasonForError(err))
}

func TestApplyStatusUsesEngineReasonWhenCommonValidationSucceeds(t *testing.T) {
	provider := &v1alpha1.InfraProvider{
		ObjectMeta: metav1.ObjectMeta{Name: "test", Generation: 1},
		Spec: v1alpha1.InfraProviderSpec{Machines: v1alpha1.MachinesSpec{
			InstanceClass: v1alpha1.InstanceClassSpec{APIVersion: "deckhouse.io/v1", Kind: "TestInstanceClass"},
			Engines:       v1alpha1.EnginesSpec{MCM: &v1alpha1.MCMEngineSpec{}},
		}},
	}
	snapshot := &cloudprovider.ValidatedSnapshot{
		Provider: provider,
		Registration: cloudprovider.Registration{
			Type: "test", Region: "region", InstanceClassKind: "TestInstanceClass",
			InstanceClassAPIVersion: "v1", MachineClassKind: "TestMachineClass",
			CloudVariables: map[string]any{}, FromInfraProvider: true,
		},
		Engines: map[string]*cloudprovider.EngineSnapshot{
			cloudprovider.EngineMCM: {ReadError: apierrors.NewNotFound(corev1.Resource("secrets"), "engine")},
		},
	}

	var patched *unstructured.Unstructured

	baseClient := fake.NewClientBuilder().WithScheme(runtime.NewScheme()).Build()
	wrapped := interceptor.NewClient(baseClient, interceptor.Funcs{
		SubResourcePatch: func(_ context.Context, _ client.Client, _ string, obj client.Object, _ client.Patch, _ ...client.SubResourcePatchOption) error {
			patched = obj.(*unstructured.Unstructured).DeepCopy()

			return nil
		},
	})
	reconciler := &Reconciler{Base: register.Base{Client: wrapped}}

	err := reconciler.applyStatus(t.Context(), provider, snapshot, "", nil)
	require.NoError(t, err)
	require.NotNil(t, patched)

	conditions, found, err := unstructured.NestedSlice(patched.Object, "status", "conditions")
	require.NoError(t, err)
	require.True(t, found)

	for _, raw := range conditions {
		condition := raw.(map[string]any)
		if condition["type"] != v1alpha1.ConditionAccepted {
			continue
		}

		assert.Equal(t, v1alpha1.ReasonInvalidReference, condition["reason"])

		return
	}

	t.Fatal("Accepted condition not found")
}

func TestReconcileModuleDowngradedPublishesSingleConditionMessage(t *testing.T) {
	const message = "provider module was downgraded; legacy registration is active"

	provider := statusTestMCMProvider("downgrade")
	legacy := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
		Namespace: cloudprovider.RegistrationSecretNamespace,
		Name:      cloudprovider.RegistrationSecretBaseName,
	}}
	base := fake.NewClientBuilder().WithScheme(statusTestScheme(t)).WithObjects(provider, legacy).Build()
	wrapped, patched := captureStatusPatch(base)
	reconciler := &Reconciler{Base: register.Base{Client: wrapped}, APIReader: base}

	_, err := reconciler.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: provider.Name}})

	require.NoError(t, err)
	accepted := unitTestCondition(t, patched(), v1alpha1.ConditionAccepted)
	assert.Equal(t, string(metav1.ConditionFalse), accepted["status"])
	assert.Equal(t, "ModuleDowngraded", accepted["reason"])
	assert.Equal(t, 1, strings.Count(accepted["message"].(string), message))
}

func TestApplyStatusClassifiesUnsupportedMachineTemplateVersion(t *testing.T) {
	provider := statusTestCAPIProvider("future")
	parameters := statusTestParameters(provider)
	templates := statusTestCAPISecret(provider)
	templates.Data[cloudprovider.CAPIMachineTemplateKey] = []byte("version: v3\nrolloutFields: [image]\ntemplate: |\n  apiVersion: infrastructure.cluster.x-k8s.io/v1alpha1\n  kind: TestMachineTemplate\n  spec: {}\n")
	base := fake.NewClientBuilder().WithScheme(statusTestScheme(t)).WithObjects(parameters, templates).Build()

	patched := loadAndApplyStatus(t, provider, base)

	condition := unitTestCondition(t, patched, v1alpha1.ConditionCAPIAccepted)
	assert.Equal(t, string(metav1.ConditionFalse), condition["status"])
	assert.Equal(t, v1alpha1.ReasonUnsupportedContractVersion, condition["reason"])
}

func TestApplyStatusClassifiesUnsupportedVersionBeforeStrictDecoding(t *testing.T) {
	provider := statusTestCAPIProvider("future")
	parameters := statusTestParameters(provider)
	templates := statusTestCAPISecret(provider)
	templates.Data[cloudprovider.CAPIMachineTemplateKey] = []byte("version: v3\nv3OnlyField: true\nrolloutFields: [image]\ntemplate: |\n  apiVersion: infrastructure.cluster.x-k8s.io/v1alpha1\n  kind: TestMachineTemplate\n  spec: {}\n")
	base := fake.NewClientBuilder().WithScheme(statusTestScheme(t)).WithObjects(parameters, templates).Build()

	patched := loadAndApplyStatus(t, provider, base)

	condition := unitTestCondition(t, patched, v1alpha1.ConditionCAPIAccepted)
	assert.Equal(t, string(metav1.ConditionFalse), condition["status"])
	assert.Equal(t, v1alpha1.ReasonUnsupportedContractVersion, condition["reason"])
}

func TestLoadValidatedSnapshotStatusSeparatesUserTextFromInvalidReferences(t *testing.T) {
	tests := []struct {
		name           string
		mutateProvider func(*v1alpha1.InfraProvider)
		wantReason     string
	}{
		{
			name: "moduleConfig name containing diagnostic text",
			mutateProvider: func(provider *v1alpha1.InfraProvider) {
				provider.Spec.Configuration = &v1alpha1.ConfigurationSpec{
					ModuleConfig: &v1alpha1.ModuleConfigReference{Name: "invalid reference: user text"},
				}
			},
			wantReason: v1alpha1.ReasonInvalidConfiguration,
		},
		{
			name: "invalid parametersRef namespace",
			mutateProvider: func(provider *v1alpha1.InfraProvider) {
				provider.Spec.Machines.ParametersRef.Namespace = "kube-system"
			},
			wantReason: v1alpha1.ReasonInvalidReference,
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			provider := statusTestMCMProvider("test")
			testCase.mutateProvider(provider)
			parameters := statusTestParameters(provider)
			templates := statusTestMCMSecret(provider)
			base := fake.NewClientBuilder().WithScheme(statusTestScheme(t)).WithObjects(parameters, templates).Build()

			patched := loadAndApplyStatus(t, provider, base)

			for _, conditionType := range []string{v1alpha1.ConditionAccepted, v1alpha1.ConditionMCMAccepted} {
				condition := unitTestCondition(t, patched, conditionType)
				assert.Equal(t, string(metav1.ConditionFalse), condition["status"])
				assert.Equal(t, testCase.wantReason, condition["reason"])
			}
		})
	}
}

func TestLoadValidatedSnapshotStatusClassifiesSecretReferenceErrors(t *testing.T) {
	tests := []struct {
		name           string
		mutateProvider func(*v1alpha1.InfraProvider)
		mutateSecrets  func(parameters, templates *corev1.Secret)
		omitTemplates  bool
		getError       error
		wantReason     string
	}{
		{
			name: "untrusted parameters namespace",
			mutateProvider: func(provider *v1alpha1.InfraProvider) {
				provider.Spec.Machines.ParametersRef.Namespace = "kube-system"
			},
			wantReason: v1alpha1.ReasonInvalidReference,
		},
		{
			name: "untrusted engine namespace",
			mutateProvider: func(provider *v1alpha1.InfraProvider) {
				provider.Spec.Machines.Engines.MCM.MachineClass.Template.SecretRef.Namespace = "kube-system"
			},
			wantReason: v1alpha1.ReasonInvalidReference,
		},
		{
			name: "missing Secret key",
			mutateSecrets: func(_, templates *corev1.Secret) {
				delete(templates.Data, "machine-class.yaml")
			},
			wantReason: v1alpha1.ReasonInvalidReference,
		},
		{
			name:          "Secret NotFound",
			omitTemplates: true,
			wantReason:    v1alpha1.ReasonInvalidReference,
		},
		{
			name:       "Secret Forbidden",
			getError:   apierrors.NewForbidden(corev1.Resource("secrets"), "mcm", nil),
			wantReason: v1alpha1.ReasonAccessDenied,
		},
		{
			name:       "Secret InternalError",
			getError:   apierrors.NewInternalError(errors.New("server failed")),
			wantReason: v1alpha1.ReasonInvalidConfiguration,
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			provider := statusTestMCMProvider("test")
			if testCase.mutateProvider != nil {
				testCase.mutateProvider(provider)
			}

			parameters := statusTestParameters(provider)

			templates := statusTestMCMSecret(provider)
			if testCase.mutateSecrets != nil {
				testCase.mutateSecrets(parameters, templates)
			}

			objects := []client.Object{parameters}
			if !testCase.omitTemplates {
				objects = append(objects, templates)
			}

			funcs := interceptor.Funcs{
				Get: func(ctx context.Context, underlying client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					if testCase.getError != nil && key.Name == templates.Name {
						return testCase.getError
					}

					return underlying.Get(ctx, key, obj, opts...)
				},
			}
			base := fake.NewClientBuilder().WithScheme(statusTestScheme(t)).WithObjects(objects...).WithInterceptorFuncs(funcs).Build()

			patched := loadAndApplyStatus(t, provider, base)

			for _, conditionType := range []string{v1alpha1.ConditionAccepted, v1alpha1.ConditionMCMAccepted} {
				condition := unitTestCondition(t, patched, conditionType)
				assert.Equal(t, string(metav1.ConditionFalse), condition["status"])
				assert.Equal(t, testCase.wantReason, condition["reason"])
			}
		})
	}
}

func loadAndApplyStatus(t *testing.T, provider *v1alpha1.InfraProvider, base client.WithWatch) *unstructured.Unstructured {
	t.Helper()

	snapshot, err := cloudprovider.LoadValidatedSnapshot(t.Context(), provider, cloudprovider.SecretReader{Reader: base}, base)
	require.NoError(t, err)

	wrapped, patched := captureStatusPatch(base)
	reconciler := &Reconciler{Base: register.Base{Client: wrapped}}
	require.NoError(t, reconciler.applyStatus(t.Context(), provider, snapshot, "", nil))
	require.NotNil(t, patched())

	return patched()
}

func captureStatusPatch(base client.WithWatch) (client.Client, func() *unstructured.Unstructured) {
	var patched *unstructured.Unstructured

	wrapped := interceptor.NewClient(base, interceptor.Funcs{
		SubResourcePatch: func(_ context.Context, _ client.Client, _ string, obj client.Object, _ client.Patch, _ ...client.SubResourcePatchOption) error {
			patched = obj.(*unstructured.Unstructured).DeepCopy()

			return nil
		},
	})

	return wrapped, func() *unstructured.Unstructured { return patched }
}

func unitTestCondition(t *testing.T, patched *unstructured.Unstructured, conditionType string) map[string]any {
	t.Helper()
	require.NotNil(t, patched)

	conditions, found, err := unstructured.NestedSlice(patched.Object, "status", "conditions")
	require.NoError(t, err)
	require.True(t, found)

	for _, raw := range conditions {
		condition := raw.(map[string]any)
		if condition["type"] == conditionType {
			return condition
		}
	}

	t.Fatalf("%s condition not found", conditionType)

	return nil
}

func statusTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()

	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	cloudprovider.AddInfraProviderToScheme(scheme)

	return scheme
}

func statusTestMCMProvider(name string) *v1alpha1.InfraProvider {
	provider := statusTestProvider(name)
	secretRef := v1alpha1.SecretReference{Namespace: "d8-cloud-provider-" + name, Name: "mcm"}
	provider.Spec.Machines.Engines.MCM = &v1alpha1.MCMEngineSpec{MachineClass: v1alpha1.MachineClassSpec{
		APIVersion: "machine.sapcloud.io/v1alpha1", Kind: "TestMachineClass",
		Template:         v1alpha1.TemplateReference{SecretRef: *secretRef.DeepCopy()},
		ChecksumTemplate: v1alpha1.TemplateReference{SecretRef: *secretRef.DeepCopy()},
		Credentials:      v1alpha1.CredentialsReference{Template: v1alpha1.TemplateReference{SecretRef: *secretRef.DeepCopy()}},
	}}

	return provider
}

func statusTestCAPIProvider(name string) *v1alpha1.InfraProvider {
	provider := statusTestProvider(name)
	secretRef := v1alpha1.SecretReference{Namespace: "d8-cloud-provider-" + name, Name: "capi"}
	provider.Spec.Machines.Engines.CAPI = &v1alpha1.CAPIEngineSpec{
		InfrastructureCluster: v1alpha1.InfrastructureClusterSpec{
			APIVersion: "infrastructure.cluster.x-k8s.io/v1alpha1", Kind: "TestCluster",
			Template: v1alpha1.TemplateReference{SecretRef: *secretRef.DeepCopy()},
		},
		MachineTemplate: v1alpha1.MachineTemplateSpec{
			APIVersion: "infrastructure.cluster.x-k8s.io/v1alpha1", Kind: "TestMachineTemplate",
			Template: v1alpha1.TemplateReference{SecretRef: *secretRef.DeepCopy()},
		},
	}

	return provider
}

func statusTestProvider(name string) *v1alpha1.InfraProvider {
	return &v1alpha1.InfraProvider{
		TypeMeta: metav1.TypeMeta{APIVersion: "deckhouse.io/v1alpha1", Kind: "InfraProvider"},
		ObjectMeta: metav1.ObjectMeta{
			Name: name, Generation: 1,
			Annotations: map[string]string{v1alpha1.AnnotationReleaseRevision: "release-a"},
		},
		Spec: v1alpha1.InfraProviderSpec{Machines: v1alpha1.MachinesSpec{
			ParametersRef: &v1alpha1.SecretReference{Namespace: "d8-cloud-provider-" + name, Name: "parameters"},
			InstanceClass: v1alpha1.InstanceClassSpec{APIVersion: "deckhouse.io/v1", Kind: "TestInstanceClass"},
		}},
	}
}

func statusTestParameters(provider *v1alpha1.InfraProvider) *corev1.Secret {
	ref := provider.Spec.Machines.ParametersRef

	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
		Namespace: ref.Namespace, Name: ref.Name,
		Annotations: map[string]string{v1alpha1.AnnotationReleaseRevision: "release-a"},
	}, Data: map[string][]byte{
		v1alpha1.SecretKeyParametersYAML: []byte("image: test\n"),
		v1alpha1.SecretKeyZonesYAML:      []byte("- zone-a\n"),
		v1alpha1.SecretKeyRegion:         []byte("region-a"),
	}}
}

func statusTestMCMSecret(provider *v1alpha1.InfraProvider) *corev1.Secret {
	ref := provider.Spec.Machines.Engines.MCM.MachineClass.Template.SecretRef

	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
		Namespace: ref.Namespace, Name: ref.Name,
		Annotations: map[string]string{v1alpha1.AnnotationReleaseRevision: "release-a"},
	}, Data: map[string][]byte{
		"machine-class.yaml":                         []byte("apiVersion: machine.sapcloud.io/v1alpha1\nkind: TestMachineClass\nmetadata:\n  name: test\n"),
		"machine-class.checksum":                     []byte("{{ .nodeGroup.name }}"),
		"config-for-machine-controller-manager.yaml": []byte("credential: dGVzdC12YWx1ZQ==\n"),
	}}
}

func statusTestCAPISecret(provider *v1alpha1.InfraProvider) *corev1.Secret {
	ref := provider.Spec.Machines.Engines.CAPI.MachineTemplate.Template.SecretRef

	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
		Namespace: ref.Namespace, Name: ref.Name,
		Annotations: map[string]string{v1alpha1.AnnotationReleaseRevision: "release-a"},
	}, Data: map[string][]byte{
		cloudprovider.CAPIClusterTemplateKey: []byte("version: v1\ntemplate: |\n  apiVersion: infrastructure.cluster.x-k8s.io/v1alpha1\n  kind: TestCluster\n  metadata:\n    name: test\n"),
	}}
}


func TestApplyStatusSkipsNoOpPatchWhenStatusUnchanged(t *testing.T) {
	provider := &v1alpha1.InfraProvider{
		ObjectMeta: metav1.ObjectMeta{
			Name: "test", Generation: 2,
			Annotations: map[string]string{v1alpha1.AnnotationReleaseRevision: "release-a"},
		},
		Spec: v1alpha1.InfraProviderSpec{Machines: v1alpha1.MachinesSpec{
			InstanceClass: v1alpha1.InstanceClassSpec{APIVersion: "deckhouse.io/v1", Kind: "TestInstanceClass"},
			Engines:       v1alpha1.EnginesSpec{MCM: &v1alpha1.MCMEngineSpec{}},
		}},
		Status: v1alpha1.InfraProviderStatus{
			ObservedGeneration:         2,
			ObservedDependenciesDigest: "deps-digest",
			ObservedEngineDigests:      v1alpha1.EngineDigests{MCM: "mcm-digest"},
			Conditions: []metav1.Condition{
				{
					Type:               v1alpha1.ConditionAccepted,
					Status:             metav1.ConditionFalse,
					ObservedGeneration: 2,
					Reason:             v1alpha1.ReasonInvalidReference,
					Message:            "InvalidReference: missing secret",
				},
				{
					Type:               v1alpha1.ConditionMCMAccepted,
					Status:             metav1.ConditionFalse,
					ObservedGeneration: 2,
					Reason:             v1alpha1.ReasonInvalidReference,
					Message:            "InvalidReference: missing secret",
				},
			},
		},
	}
	snapshot := &cloudprovider.ValidatedSnapshot{
		Provider:     provider,
		Dependencies: "deps-digest",
		Parameters: &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
			Annotations: map[string]string{v1alpha1.AnnotationReleaseRevision: "release-a"},
		}},
		Registration: cloudprovider.Registration{
			Type: "test", Region: "region", Zones: []string{"zone-a"}, InstanceClassKind: "TestInstanceClass",
			InstanceClassAPIVersion: "v1", MachineClassKind: "TestMachineClass",
			CloudVariables: map[string]any{}, FromInfraProvider: true,
		},
		Engines: map[string]*cloudprovider.EngineSnapshot{
			cloudprovider.EngineMCM: {
				Digest:    "mcm-digest",
				ReadError: cloudprovider.WithReason(v1alpha1.ReasonInvalidReference, errors.New("missing secret")),
			},
		},
	}

	patchCalls := 0
	baseClient := fake.NewClientBuilder().WithScheme(runtime.NewScheme()).Build()
	wrapped := interceptor.NewClient(baseClient, interceptor.Funcs{
		SubResourcePatch: func(_ context.Context, _ client.Client, _ string, _ client.Object, _ client.Patch, _ ...client.SubResourcePatchOption) error {
			patchCalls++
			return nil
		},
	})
	reconciler := &Reconciler{Base: register.Base{Client: wrapped}}

	accepted, err := reconciler.applyStatusWithResult(t.Context(), provider, snapshot, "", nil)
	require.NoError(t, err)
	assert.False(t, accepted)
	assert.Equal(t, 0, patchCalls)
}
