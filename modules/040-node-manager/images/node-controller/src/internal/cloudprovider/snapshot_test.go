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

package cloudprovider

import (
	"errors"
	"fmt"
	"testing"

	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestOperationGateMatrix(t *testing.T) {
	tests := []struct {
		name      string
		accepted  bool
		ready     bool
		expCreate bool
		expRepair bool
	}{
		{name: "accepted and ready", accepted: true, ready: true, expCreate: true, expRepair: true},
		{name: "accepted but not ready", accepted: true, ready: false, expCreate: false, expRepair: true},
		{name: "not accepted", accepted: false, ready: true, expCreate: false, expRepair: false},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			gate := NewOperationGate(validatedGateSnapshot(testCase.accepted, testCase.ready), EngineCAPI)
			assert.Equal(t, testCase.expCreate, gate.AllowCreateUpdate())
			assert.Equal(t, testCase.expRepair, gate.AllowCredentialsRepair())
			assert.True(t, gate.AllowDelete())
		})
	}
}

func TestOperationGateRejectsUnvalidatedInputs(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*ValidatedSnapshot)
	}{
		{name: "stale accepted generation", mutate: func(s *ValidatedSnapshot) {
			s.Provider.Generation = 2
			for i := range s.Provider.Status.Conditions {
				s.Provider.Status.Conditions[i].ObservedGeneration = 2
			}

			s.Provider.Status.ObservedGeneration = 1
		}},
		{name: "stale engine digest", mutate: func(s *ValidatedSnapshot) {
			s.Provider.Status.ObservedEngineDigests.CAPI = "old"
		}},
		{name: "unconfirmed parameters", mutate: func(s *ValidatedSnapshot) {
			s.Provider.Status.ObservedParametersRV = "old"
		}},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			snapshot := validatedGateSnapshot(true, true)
			testCase.mutate(snapshot)
			gate := NewOperationGate(snapshot, EngineCAPI)
			assert.False(t, gate.AllowCreateUpdate())
			assert.False(t, gate.AllowCredentialsRepair())
			assert.True(t, gate.AllowDelete())
		})
	}
}

func TestModuleDowngradeDetection(t *testing.T) {
	notFound := apierrors.NewNotFound(schema.GroupResource{Resource: "secrets"}, "missing")
	forbidden := apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, "denied", nil)
	internalErr := apierrors.NewInternalError(errors.New("apiserver unavailable"))

	t.Run("all new secrets NotFound without dual-publish", func(t *testing.T) {
		legacy := &corev1.Secret{}
		snapshot := validatedGateSnapshot(true, true)
		snapshot.Parameters = nil
		snapshot.ParametersError = fmt.Errorf("read parameters: %w", notFound)
		snapshot.Engines[EngineCAPI].Secrets = nil
		snapshot.Engines[EngineCAPI].ReadError = fmt.Errorf("read CAPI: %w", notFound)
		assert.True(t, moduleDowngraded(snapshot, legacy))
	})

	t.Run("partial rollback with leftover engine Secret still falls back", func(t *testing.T) {
		legacy := &corev1.Secret{}
		snapshot := validatedGateSnapshot(true, true)
		snapshot.Parameters = nil
		snapshot.ParametersError = fmt.Errorf("read parameters: %w", notFound)
		assert.True(t, moduleDowngraded(snapshot, legacy))
	})

	t.Run("partial rollback with leftover parameters Secret still falls back", func(t *testing.T) {
		legacy := &corev1.Secret{}
		snapshot := validatedGateSnapshot(true, true)
		snapshot.Engines[EngineCAPI].Secrets = nil
		snapshot.Engines[EngineCAPI].ReadError = fmt.Errorf("read CAPI: %w", notFound)
		assert.True(t, moduleDowngraded(snapshot, legacy))
	})

	t.Run("rollback with removed RBAC returning Forbidden falls back", func(t *testing.T) {
		legacy := &corev1.Secret{}
		snapshot := validatedGateSnapshot(true, true)
		snapshot.Parameters = nil
		snapshot.ParametersError = fmt.Errorf("read parameters: %w", forbidden)
		snapshot.Engines[EngineCAPI].Secrets = nil
		snapshot.Engines[EngineCAPI].ReadError = errors.Join(notFound, forbidden)
		assert.True(t, moduleDowngraded(snapshot, legacy))
	})

	t.Run("transient API error does not trigger ModuleDowngraded", func(t *testing.T) {
		legacy := &corev1.Secret{}
		snapshot := validatedGateSnapshot(true, true)
		snapshot.Parameters = nil
		snapshot.ParametersError = fmt.Errorf("read parameters: %w", internalErr)
		snapshot.Engines[EngineCAPI].Secrets = nil
		snapshot.Engines[EngineCAPI].ReadError = notFound
		assert.False(t, moduleDowngraded(snapshot, legacy))
	})

	t.Run("all secrets present is not downgraded", func(t *testing.T) {
		legacy := &corev1.Secret{}
		snapshot := validatedGateSnapshot(true, true)
		assert.False(t, moduleDowngraded(snapshot, legacy))
	})

	t.Run("lost Secrets on a dual-publishing module stay fail-closed", func(t *testing.T) {
		legacy := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Annotations: map[string]string{v1alpha1.AnnotationDualPublish: "true"},
			},
		}
		snapshot := validatedGateSnapshot(true, true)
		snapshot.Parameters = nil
		snapshot.ParametersError = notFound
		snapshot.Engines[EngineCAPI].Secrets = nil
		snapshot.Engines[EngineCAPI].ReadError = forbidden
		assert.False(t, moduleDowngraded(snapshot, legacy))
	})
}

func TestSecretsDigestContainsOnlyIdentityAndErrorMarker(t *testing.T) {
	first := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{UID: "uid", ResourceVersion: "7"}, Data: map[string][]byte{"value": []byte("first")}}
	second := first.DeepCopy()
	second.Data["value"] = []byte("second")
	key := types.NamespacedName{Namespace: "provider", Name: "template"}
	firstDigest := secretsDigest(map[types.NamespacedName]*corev1.Secret{key: first}, nil)
	secondDigest := secretsDigest(map[types.NamespacedName]*corev1.Secret{key: second}, nil)
	assert.Equal(t, firstDigest, secondDigest)
	assert.NotContains(t, firstDigest, "first")
	assert.NotContains(t, secondDigest, "second")
	assert.NotEqual(t, firstDigest, secretsDigest(map[types.NamespacedName]*corev1.Secret{key: first}, errors.New("read failed")))
}

func TestCatalogUsesLegacyWhileProviderIsPendingButNotWhenRejected(t *testing.T) {
	for _, testCase := range []struct {
		name     string
		accepted *metav1.Condition
		expType  string
		expInfra bool
	}{
		{name: "pending", expType: "legacy"},
		{name: "rejected", accepted: &metav1.Condition{Type: v1alpha1.ConditionAccepted, Status: metav1.ConditionFalse, ObservedGeneration: 1}, expType: "pending", expInfra: true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			provider := catalogTestProvider("pending")
			if testCase.accepted != nil {
				provider.Status.Conditions = []metav1.Condition{*testCase.accepted}
			}

			parameters, templates := catalogTestSecrets(provider)
			legacy := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
				Namespace: RegistrationSecretNamespace, Name: RegistrationSecretBaseName,
			}, Data: map[string][]byte{
				"type": []byte("legacy"), "legacy": []byte("{}"), "region": []byte("region"),
				"zones": []byte(`["zone-a"]`), "instanceClassKind": []byte("LegacyInstanceClass"),
				"instanceClassAPIVersion": []byte("v1"), "machineClassKind": []byte("LegacyMachineClass"),
			}}
			client := catalogTestClient(t, provider, parameters, templates, legacy)

			catalog, err := GetCatalogWithSecrets(t.Context(), client, SecretReader{Reader: client})
			require.NoError(t, err)
			assert.Equal(t, testCase.expType, catalog.defaultProvider.Type)
			assert.Equal(t, testCase.expInfra, catalog.defaultProvider.FromInfraProvider)

			if testCase.expInfra {
				assert.False(t, NewOperationGate(catalog.defaultProvider.Snapshot, EngineMCM).AllowCreateUpdate())
			}
		})
	}
}

func TestCustomTemplateKeysPopulateLogicalSlotsWithoutCollisions(t *testing.T) {
	provider := catalogTestProvider("custom-keys")
	provider.Spec.Machines.Engines.MCM = nil
	provider.Spec.Machines.Engines.CAPI = &v1alpha1.CAPIEngineSpec{
		InfrastructureCluster: v1alpha1.InfrastructureClusterSpec{
			APIVersion: "infrastructure.cluster.x-k8s.io/v1alpha1", Kind: "TestCluster",
			Template:    v1alpha1.TemplateReference{SecretRef: v1alpha1.SecretReference{Namespace: "d8-cloud-provider-custom-keys", Name: "infrastructure", Key: "infrastructure.yaml"}},
			Credentials: &v1alpha1.CredentialsReference{Template: v1alpha1.TemplateReference{SecretRef: v1alpha1.SecretReference{Namespace: "d8-cloud-provider-custom-keys", Name: "credentials", Key: "infrastructure.yaml"}}},
		},
		MachineTemplate: v1alpha1.MachineTemplateSpec{
			APIVersion: "infrastructure.cluster.x-k8s.io/v1alpha1", Kind: "TestMachineTemplate",
			Template: v1alpha1.TemplateReference{SecretRef: v1alpha1.SecretReference{Namespace: "d8-cloud-provider-custom-keys", Name: "machine", Key: "infrastructure.yaml"}},
		},
	}
	parameters, _ := catalogTestSecrets(provider)
	annotations := map[string]string{v1alpha1.AnnotationReleaseRevision: "release-a"}
	infrastructure := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: parameters.Namespace, Name: "infrastructure", Annotations: annotations}, Data: map[string][]byte{
		"infrastructure.yaml": []byte("version: v1\ntemplate: |\n  apiVersion: infrastructure.cluster.x-k8s.io/v1alpha1\n  kind: TestCluster\n  metadata:\n    name: custom-keys\n"),
	}}
	machine := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: parameters.Namespace, Name: "machine", Annotations: annotations}, Data: map[string][]byte{
		"infrastructure.yaml": []byte("version: v2\nrolloutFields: [image]\ntemplate: |\n  apiVersion: infrastructure.cluster.x-k8s.io/v1alpha1\n  kind: TestMachineTemplate\n  spec: {}\n"),
	}}
	credentials := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: parameters.Namespace, Name: "credentials", Annotations: annotations}, Data: map[string][]byte{
		"infrastructure.yaml": []byte("version: v1\ntemplate: |\n  apiVersion: v1\n  kind: Secret\n  metadata:\n    name: capi-user-credentials\n"),
	}}
	client := catalogTestClient(t, provider, parameters, infrastructure, machine, credentials)

	snapshot, err := LoadValidatedSnapshot(t.Context(), provider, SecretReader{Reader: client}, client)
	require.NoError(t, err)
	require.NoError(t, snapshot.CommonError)
	data, err := snapshot.TemplateData(EngineCAPI)
	require.NoError(t, err)
	assert.Equal(t, infrastructure.Data["infrastructure.yaml"], data[CAPIClusterTemplateKey])
	assert.Equal(t, machine.Data["infrastructure.yaml"], data[CAPIMachineTemplateKey])
	assert.Equal(t, credentials.Data["infrastructure.yaml"], data[CAPICredentialsTemplateKey])

	source := Source{}
	runtimeProvider := Provider{Registration: snapshot.Registration, Snapshot: snapshot}
	clusterInputs, err := source.LoadCAPIClusterInputs(t.Context(), runtimeProvider)
	require.NoError(t, err)
	assert.NotNil(t, clusterInputs.Cluster)
	assert.NotNil(t, clusterInputs.Credentials)
	machineInputs, err := source.LoadCAPIMachineInputs(t.Context(), runtimeProvider)
	require.NoError(t, err)
	assert.NotNil(t, machineInputs.Template)
}

func TestRuntimeNotRegisteredUsesKubernetesPredicates(t *testing.T) {
	gvk := schema.GroupVersionKind{Group: "deckhouse.io", Version: "v1alpha1", Kind: "InfraProvider"}
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "no kind match", err: &apimeta.NoKindMatchError{GroupKind: gvk.GroupKind()}, want: true},
		{name: "not registered", err: runtime.NewNotRegisteredErrForKind("test", gvk), want: true},
		{name: "not found", err: apierrors.NewNotFound(schema.GroupResource{Resource: "infraproviders"}, "test"), want: true},
		{name: "unrelated", err: errors.New("read failed"), want: false},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			assert.Equal(t, testCase.want, runtimeNotRegistered(testCase.err))
		})
	}
}

func TestTemplateDataReturnsIndependentCopy(t *testing.T) {
	snapshot := &ValidatedSnapshot{Engines: map[string]*EngineSnapshot{
		EngineCAPI: {Data: map[string][]byte{CAPIClusterTemplateKey: []byte("original")}},
	}}

	first, err := snapshot.TemplateData(EngineCAPI)
	require.NoError(t, err)

	first[CAPIClusterTemplateKey][0] = 'X'
	first["injected"] = []byte("value")

	second, err := snapshot.TemplateData(EngineCAPI)
	require.NoError(t, err)
	assert.Equal(t, []byte("original"), second[CAPIClusterTemplateKey])
	assert.NotContains(t, second, "injected")
}

func TestRegistrationExposesMachineCreationTimeoutOverrides(t *testing.T) {
	provider := catalogTestProvider("selectel")
	parameters, templates := catalogTestSecrets(provider)
	parameters.Data[v1alpha1.SecretKeyMCMParams] = []byte("machineCreationTimeoutOverrides:\n  spot: 7m\n")
	client := catalogTestClient(t, provider, parameters, templates)

	snapshot, err := LoadValidatedSnapshot(t.Context(), provider, SecretReader{Reader: client}, client)
	require.NoError(t, err)
	require.NoError(t, snapshot.MCMParamsError)
	assert.Equal(t, map[string]string{"spot": "7m"}, snapshot.Registration.MachineCreationTimeoutOverrides)
}

func catalogTestProvider(name string) *v1alpha1.InfraProvider {
	return &v1alpha1.InfraProvider{
		TypeMeta:   metav1.TypeMeta{APIVersion: "deckhouse.io/v1alpha1", Kind: "InfraProvider"},
		ObjectMeta: metav1.ObjectMeta{Name: name, Annotations: map[string]string{v1alpha1.AnnotationReleaseRevision: "release-a"}},
		Spec: v1alpha1.InfraProviderSpec{Machines: v1alpha1.MachinesSpec{
			ParametersRef: &v1alpha1.SecretReference{Namespace: "d8-cloud-provider-" + name, Name: "parameters"},
			InstanceClass: v1alpha1.InstanceClassSpec{APIVersion: "deckhouse.io/v1", Kind: "TestInstanceClass"},
			Engines: v1alpha1.EnginesSpec{MCM: &v1alpha1.MCMEngineSpec{MachineClass: v1alpha1.MachineClassSpec{
				APIVersion: "machine.sapcloud.io/v1alpha1", Kind: "TestMachineClass",
				Template:         v1alpha1.TemplateReference{SecretRef: v1alpha1.SecretReference{Namespace: "d8-cloud-provider-" + name, Name: "mcm"}},
				ChecksumTemplate: v1alpha1.TemplateReference{SecretRef: v1alpha1.SecretReference{Namespace: "d8-cloud-provider-" + name, Name: "mcm"}},
				Credentials:      v1alpha1.CredentialsReference{Template: v1alpha1.TemplateReference{SecretRef: v1alpha1.SecretReference{Namespace: "d8-cloud-provider-" + name, Name: "mcm"}}},
			}}},
		}},
	}
}

func catalogTestSecrets(provider *v1alpha1.InfraProvider) (*corev1.Secret, *corev1.Secret) {
	namespace := "d8-cloud-provider-" + provider.Name
	annotations := map[string]string{v1alpha1.AnnotationReleaseRevision: "release-a"}
	parameters := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "parameters", Annotations: annotations}, Data: map[string][]byte{
		v1alpha1.SecretKeyParametersYAML: []byte("image: test\n"),
		v1alpha1.SecretKeyZonesYAML:      []byte("- zone-a\n"),
		v1alpha1.SecretKeyRegion:         []byte("region-a"),
	}}
	templates := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "mcm", Annotations: annotations}, Data: map[string][]byte{
		"machine-class.yaml":                         []byte("kind: TestMachineClass\n"),
		"machine-class.checksum":                     []byte("{{ .nodeGroup.name }}"),
		"config-for-machine-controller-manager.yaml": []byte("credential: dGVzdC12YWx1ZQ==\n"),
	}}

	return parameters, templates
}

func catalogTestClient(t *testing.T, objects ...client.Object) client.Client {
	t.Helper()

	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	AddInfraProviderToScheme(scheme)

	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
}

func validatedGateSnapshot(accepted, ready bool) *ValidatedSnapshot {
	conditionStatus := func(value bool) metav1.ConditionStatus {
		if value {
			return metav1.ConditionTrue
		}

		return metav1.ConditionFalse
	}
	provider := &v1alpha1.InfraProvider{
		TypeMeta: metav1.TypeMeta{APIVersion: "deckhouse.io/v1alpha1", Kind: "InfraProvider"},
		ObjectMeta: metav1.ObjectMeta{
			Name: "test", Generation: 1,
			Annotations: map[string]string{v1alpha1.AnnotationReleaseRevision: "release-a"},
		},
		Status: v1alpha1.InfraProviderStatus{
			ObservedGeneration: 1, ObservedParametersRV: "10",
			ObservedEngineDigests: v1alpha1.EngineDigests{CAPI: "capi-digest"},
			Conditions: []metav1.Condition{
				{Type: v1alpha1.ConditionAccepted, Status: conditionStatus(accepted), ObservedGeneration: 1},
				{Type: v1alpha1.ConditionCAPIAccepted, Status: conditionStatus(accepted), ObservedGeneration: 1},
				{Type: v1alpha1.ConditionReady, Status: conditionStatus(ready), ObservedGeneration: 1},
			},
		},
	}
	provider.Spec.Machines.ParametersRef = &v1alpha1.SecretReference{Namespace: "d8-cloud-provider-test", Name: "parameters"}
	provider.Spec.Machines.Engines.CAPI = &v1alpha1.CAPIEngineSpec{}
	parameters := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
		Namespace: "d8-cloud-provider-test", Name: "parameters", ResourceVersion: "10",
		Annotations: map[string]string{v1alpha1.AnnotationReleaseRevision: "release-a"},
	}}

	return &ValidatedSnapshot{
		Provider: provider, Parameters: parameters,
		Engines: map[string]*EngineSnapshot{EngineCAPI: {Digest: "capi-digest"}},
	}
}

func TestDecodeZonesRejectsNull(t *testing.T) {
	for name, raw := range map[string]string{
		"list":    "[zone-a, null]",
		"mapping": "{zones: [zone-a, null]}",
	} {
		t.Run(name, func(t *testing.T) {
			zones, err := decodeZones([]byte(raw))
			require.ErrorContains(t, err, "zone at index 1 is null")
			require.Nil(t, zones)
		})
	}
}

func TestDecodeZonesDeduplicates(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
		want []string
	}{
		{name: "list", raw: "[zone-a, zone-a, zone-b]", want: []string{"zone-a", "zone-b"}},
		{name: "mapping", raw: "zones: [zone-a, zone-a, zone-b]", want: []string{"zone-a", "zone-b"}},
		{name: "first occurrence order", raw: "[zone-b, zone-a, zone-b]", want: []string{"zone-b", "zone-a"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			zones, err := decodeZones([]byte(tc.raw))
			require.NoError(t, err)
			require.Equal(t, tc.want, zones)
		})
	}
}
