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

package config

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	fakediscovery "k8s.io/client-go/discovery/fake"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	fakecorev1 "k8s.io/client-go/kubernetes/typed/core/v1/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/deckhouse/deckhouse/dhctl/pkg/app/options"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/client"
)

// These tests intentionally exercise (*fromClusterMetaConfigFiller).Cloud
// without going through the full TestParseConfigFromCluster harness, which
// requires the werf-bundled /deckhouse/candi tree and is skipped locally.
// They verify the mc-flow vs legacy preference rules independently, so a
// regression in Cloud's loader is caught even outside CI.

func mustMetaConfigForProvider(t *testing.T, providerName string) *MetaConfig {
	t.Helper()
	cloud, err := json.Marshal(ClusterConfigCloudSpec{Provider: providerName})
	require.NoError(t, err)
	return &MetaConfig{
		ClusterConfig: map[string]json.RawMessage{
			"cloud": cloud,
		},
	}
}

func mustSeedCloudProviderMC(t *testing.T, kubeCl *client.KubernetesClient, providerName string) {
	t.Helper()
	// schemaStore=nil in these tests skips the validation path entirely,
	// so the content of settings does not matter for correctness. Keep it
	// empty to remain compatible should a future test wire a real schema
	// store: real cloud-provider-<name> schemas do not expose
	// nodes.parameters.layout.
	mc := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "deckhouse.io/v1alpha1",
		"kind":       "ModuleConfig",
		"metadata":   map[string]interface{}{"name": "cloud-provider-" + providerName},
		"spec": map[string]interface{}{
			"version":  float64(2),
			"enabled":  true,
			"settings": map[string]interface{}{},
		},
	}}
	_, err := kubeCl.Dynamic().Resource(ModuleConfigGVR).Create(t.Context(), mc, metav1.CreateOptions{})
	require.NoError(t, err)
}

func testInfraProvider(providerName string) *v1alpha1.InfraProvider {
	return &v1alpha1.InfraProvider{
		TypeMeta: metav1.TypeMeta{APIVersion: "deckhouse.io/v1alpha1", Kind: "InfraProvider"},
		ObjectMeta: metav1.ObjectMeta{
			Name: providerName,
		},
		Spec: v1alpha1.InfraProviderSpec{
			Configuration: &v1alpha1.ConfigurationSpec{
				ModuleConfig: &v1alpha1.ModuleConfigReference{Name: CloudProviderModuleName(providerName)},
			},
			Machines: v1alpha1.MachinesSpec{
				ParametersRef: &v1alpha1.SecretReference{
					Namespace: CloudProviderNamespace(providerName),
					Name:      CloudProviderNamespace(providerName) + "-parameters",
				},
				InstanceClass: v1alpha1.InstanceClassSpec{APIVersion: "deckhouse.io/v1", Kind: "YandexInstanceClass"},
			},
		},
	}
}

func createProviderParametersSecret(t *testing.T, kubeCl *client.KubernetesClient, provider *v1alpha1.InfraProvider, data map[string][]byte) {
	t.Helper()

	ref := provider.Spec.Machines.ParametersRef
	_, err := kubeCl.CoreV1().Secrets(ref.Namespace).Create(t.Context(), &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: ref.Name, Namespace: ref.Namespace},
		Data:       data,
	}, metav1.CreateOptions{})
	require.NoError(t, err)
}

func TestResolveConfigSource(t *testing.T) {
	provider := testInfraProvider("yandex")

	t.Run("no InfraProvider uses legacy", func(t *testing.T) {
		source, err := ResolveConfigSource(t.Context(), client.NewFakeKubernetesClient(), nil)
		require.NoError(t, err)
		require.Empty(t, source)
	})

	t.Run("missing parameters Secret falls back to legacy", func(t *testing.T) {
		source, err := ResolveConfigSource(t.Context(), client.NewFakeKubernetesClient(), provider)
		require.NoError(t, err)
		require.Empty(t, source)
	})

	t.Run("missing key falls back to legacy", func(t *testing.T) {
		kubeCl := client.NewFakeKubernetesClient()
		createProviderParametersSecret(t, kubeCl, provider, nil)
		source, err := ResolveConfigSource(t.Context(), kubeCl, provider)
		require.NoError(t, err)
		require.Empty(t, source)
	})

	for _, source := range []string{ConfigSourceClusterConfiguration, ConfigSourceModuleConfig} {
		t.Run(source, func(t *testing.T) {
			kubeCl := client.NewFakeKubernetesClient()
			createProviderParametersSecret(t, kubeCl, provider, map[string][]byte{v1alpha1.SecretKeyConfigSource: []byte(source)})
			got, err := ResolveConfigSource(t.Context(), kubeCl, provider)
			require.NoError(t, err)
			require.Equal(t, source, got)
		})
	}

	for _, value := range []string{"", "ModuleConfig", "unknown"} {
		t.Run("invalid "+value, func(t *testing.T) {
			kubeCl := client.NewFakeKubernetesClient()
			createProviderParametersSecret(t, kubeCl, provider, map[string][]byte{v1alpha1.SecretKeyConfigSource: []byte(value)})
			got, err := ResolveConfigSource(t.Context(), kubeCl, provider)
			require.Error(t, err)
			require.Empty(t, got)
		})
	}

	t.Run("forbidden is not a legacy fallback", func(t *testing.T) {
		kubeCl := client.NewFakeKubernetesClient()
		kubeCl.CoreV1().(*fakecorev1.FakeCoreV1).PrependReactor("get", "secrets", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, provider.Spec.Machines.ParametersRef.Name, errors.New("denied"))
		})
		source, err := ResolveConfigSource(t.Context(), kubeCl, provider)
		require.Error(t, err)
		require.True(t, apierrors.IsForbidden(err))
		require.Empty(t, source)
	})
}

func TestParseFromCluster_ConfigSourceModuleConfigOverridesExistingPCC(t *testing.T) {
	kubeCl := client.NewFakeKubernetesClient()
	provider := testInfraProvider("yandex")
	createProviderParametersSecret(t, kubeCl, provider, map[string][]byte{
		v1alpha1.SecretKeyConfigSource: []byte(ConfigSourceModuleConfig),
	})
	mustSeedCloudProviderMC(t, kubeCl, "yandex")
	testCreateKubeSystemSecret(t, kubeCl, LegacyProviderClusterConfigSecret, map[string][]byte{
		"cloud-provider-cluster-configuration.yaml": []byte("apiVersion: deckhouse.io/v1\nkind: YandexClusterConfiguration\n"),
	})

	store := newSchemaStore(nil, nil)
	require.NoError(t, store.upload([]byte(`kind: YandexClusterConfiguration
apiVersions:
- apiVersion: deckhouse.io/v1
  openAPISpec:
    type: object
    properties:
      apiVersion: {type: string}
      kind: {type: string}
`)))
	metaConfig := mustMetaConfigForProvider(t, "yandex")
	metaConfig.InfraProvider = provider
	filler := newFromClusterMetaConfigFiller(kubeCl, store)

	_, err := filler.Cloud(t.Context(), metaConfig)
	require.NoError(t, err)
	require.Empty(t, metaConfig.ProviderClusterConfig)
	require.True(t, metaConfig.HasProviderModuleConfig())
}

func TestCloudFiller_ConfigSourceModuleConfigRequiresEnabledModuleConfig(t *testing.T) {
	kubeCl := client.NewFakeKubernetesClient()
	provider := testInfraProvider("yandex")
	createProviderParametersSecret(t, kubeCl, provider, map[string][]byte{
		v1alpha1.SecretKeyConfigSource: []byte(ConfigSourceModuleConfig),
	})
	metaConfig := mustMetaConfigForProvider(t, "yandex")
	metaConfig.InfraProvider = provider
	filler := newFromClusterMetaConfigFiller(kubeCl, newSchemaStore(nil, nil))

	_, err := filler.Cloud(t.Context(), metaConfig)
	require.ErrorContains(t, err, `enabled ModuleConfig "cloud-provider-yandex" was not found`)
}

func TestCloudFiller_ConfigSourceClusterConfigurationRequiresLegacySecret(t *testing.T) {
	kubeCl := client.NewFakeKubernetesClient()
	provider := testInfraProvider("yandex")
	createProviderParametersSecret(t, kubeCl, provider, map[string][]byte{
		v1alpha1.SecretKeyConfigSource: []byte(ConfigSourceClusterConfiguration),
	})
	mustSeedCloudProviderMC(t, kubeCl, "yandex")
	metaConfig := mustMetaConfigForProvider(t, "yandex")
	metaConfig.InfraProvider = provider
	filler := newFromClusterMetaConfigFiller(kubeCl, newSchemaStore(nil, nil))

	_, err := filler.Cloud(t.Context(), metaConfig)
	require.ErrorContains(t, err, `provider parameters Secret selects "clusterConfiguration"`)
	require.ErrorContains(t, err, `Secret "d8-provider-cluster-configuration" was not found`)
	require.Empty(t, metaConfig.ProviderClusterConfig)
}

func TestCloudFiller_ConfigSourceUsesLiveInfraProvider(t *testing.T) {
	kubeCl := client.NewFakeKubernetesClient()
	provider := testInfraProvider("yandex")
	providerObject, err := runtime.DefaultUnstructuredConverter.ToUnstructured(provider)
	require.NoError(t, err)
	_, err = kubeCl.Dynamic().Resource(infraProviderGVR).Create(t.Context(), &unstructured.Unstructured{Object: providerObject}, metav1.CreateOptions{})
	require.NoError(t, err)
	createProviderParametersSecret(t, kubeCl, provider, map[string][]byte{
		v1alpha1.SecretKeyConfigSource: []byte(ConfigSourceModuleConfig),
	})
	mustSeedCloudProviderMC(t, kubeCl, "yandex")
	testCreateKubeSystemSecret(t, kubeCl, LegacyProviderClusterConfigSecret, map[string][]byte{
		"cloud-provider-cluster-configuration.yaml": []byte("apiVersion: deckhouse.io/v1\nkind: YandexClusterConfiguration\n"),
	})

	metaConfig := mustMetaConfigForProvider(t, "yandex")
	filler := newFromClusterMetaConfigFiller(kubeCl, newSchemaStore(nil, nil))
	_, err = filler.Cloud(t.Context(), metaConfig)
	require.NoError(t, err)
	require.NotNil(t, metaConfig.InfraProvider)
	require.Empty(t, metaConfig.ProviderClusterConfig)
	require.True(t, metaConfig.HasProviderModuleConfig())
}

func TestClusterUsesProviderModuleConfig_PCCRemainsAuthoritativeWithoutExplicitModuleSource(t *testing.T) {
	for _, tc := range []struct {
		name         string
		liveProvider bool
		source       string
	}{
		{name: "enabled ModuleConfig marker alone does not replace an existing PCC"},
		{name: "explicit clusterConfiguration", liveProvider: true, source: ConfigSourceClusterConfiguration},
		{name: "live provider without a published source", liveProvider: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			kubeCl := client.NewFakeKubernetesClient()
			testCreateKubeSystemSecret(t, kubeCl, ClusterConfigSecretName, map[string][]byte{
				"cluster-configuration.yaml": []byte("clusterType: Cloud\ncloud:\n  provider: Yandex\n"),
			})
			testCreateKubeSystemSecret(t, kubeCl, LegacyProviderClusterConfigSecret, map[string][]byte{
				"cloud-provider-cluster-configuration.yaml": []byte("apiVersion: deckhouse.io/v1\nkind: YandexClusterConfiguration\n"),
			})
			mustSeedCloudProviderMC(t, kubeCl, "yandex")

			if tc.liveProvider {
				provider := testInfraProvider("yandex")
				providerObject, err := runtime.DefaultUnstructuredConverter.ToUnstructured(provider)
				require.NoError(t, err)
				_, err = kubeCl.Dynamic().Resource(infraProviderGVR).Create(t.Context(), &unstructured.Unstructured{Object: providerObject}, metav1.CreateOptions{})
				require.NoError(t, err)
				if tc.source != "" {
					createProviderParametersSecret(t, kubeCl, provider, map[string][]byte{v1alpha1.SecretKeyConfigSource: []byte(tc.source)})
				}
			}

			usesModuleConfig, err := ClusterUsesProviderModuleConfig(t.Context(), kubeCl)
			require.NoError(t, err)
			require.False(t, usesModuleConfig)
		})
	}
}

func TestClusterUsesProviderModuleConfig_MCOnlyClusterUsesModuleConfig(t *testing.T) {
	kubeCl := client.NewFakeKubernetesClient()
	testCreateKubeSystemSecret(t, kubeCl, ClusterConfigSecretName, map[string][]byte{
		"cluster-configuration.yaml": []byte("clusterType: Cloud\ncloud:\n  provider: Yandex\n"),
	})
	mustSeedCloudProviderMC(t, kubeCl, "yandex")

	usesModuleConfig, err := ClusterUsesProviderModuleConfig(t.Context(), kubeCl)
	require.NoError(t, err)
	require.True(t, usesModuleConfig)
}

func TestBootstrapAndParseFromCluster_ExplicitInstanceClassGVKAndModuleConfigConvention(t *testing.T) {
	t.Run("bootstrap asks for the deterministic module before reading provider.yaml", func(t *testing.T) {
		kubeCl := client.NewFakeKubernetesClientWithListGVR(map[schema.GroupVersionResource]string{ModuleGVR: "ModuleList"})
		module := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "deckhouse.io/v1alpha1",
			"kind":       "Module",
			"metadata":   map[string]any{"name": "cloud-provider-selectel"},
			"properties": map[string]any{"source": moduleSourceEmbedded},
		}}
		_, err := kubeCl.Dynamic().Resource(ModuleGVR).Create(t.Context(), module, metav1.CreateOptions{})
		require.NoError(t, err)

		_, err = moduleDocsFromCluster(t.Context(), kubeCl, "selectel", false)
		require.NoError(t, err)

		for _, action := range kubeCl.Dynamic().(*dynamicfake.FakeDynamicClient).Actions() {
			if action.GetVerb() == "get" && action.GetResource() == ModuleGVR {
				require.Equal(t, "cloud-provider-selectel", action.(k8stesting.GetAction).GetName())
				return
			}
		}

		t.Fatal("the provider Module was not read")
	})

	t.Run("loaded descriptor must obey the same convention", func(t *testing.T) {
		dir := t.TempDir()
		err := os.WriteFile(filepath.Join(dir, "provider.yaml"), []byte(`apiVersion: deckhouse.io/v1alpha1
kind: InfraProvider
metadata:
  name: selectel
spec:
  configuration:
    moduleConfig:
      name: cloud-provider-other
  machines:
    instanceClass:
      kind: ExternalMachineFlavor
`), 0o600)
		require.NoError(t, err)
		_, _, err = findProviderDescriptor("selectel", dir)
		require.ErrorContains(t, err, `moduleConfig.name "cloud-provider-other" must equal "cloud-provider-selectel"`)
	})

	t.Run("live discovery maps the exact GVK to its served plural", func(t *testing.T) {
		customGVR := schema.GroupVersionResource{Group: "infrastructure.example.io", Version: "v1beta1", Resource: "machineflavors"}
		kubeCl := client.NewFakeKubernetesClientWithListGVR(map[schema.GroupVersionResource]string{
			customGVR: "ExternalMachineFlavorList",
			{Group: "deckhouse.io", Version: "v1", Resource: "externalinstanceclasses"}:       "ExternalInstanceClassList",
			{Group: "deckhouse.io", Version: "v1alpha1", Resource: "externalinstanceclasses"}: "ExternalInstanceClassList",
		})
		kubeCl.Discovery().(*fakediscovery.FakeDiscovery).Resources = []*metav1.APIResourceList{{
			GroupVersion: customGVR.GroupVersion().String(),
			APIResources: []metav1.APIResource{{
				Name: customGVR.Resource, Kind: "ExternalMachineFlavor", Verbs: metav1.Verbs{"get", "list"},
			}},
		}}
		class := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "infrastructure.example.io/v1beta1",
			"kind":       "ExternalMachineFlavor",
			"metadata":   map[string]any{"name": "worker"},
		}}
		_, err := kubeCl.Dynamic().Resource(customGVR).Create(t.Context(), class, metav1.CreateOptions{})
		require.NoError(t, err)

		provider := testInfraProvider("external")
		provider.Spec.Machines.InstanceClass = v1alpha1.InstanceClassSpec{
			APIVersion: "infrastructure.example.io/v1beta1",
			Kind:       "ExternalMachineFlavor",
		}
		classes, err := fetchInstanceClassesFromCluster(t.Context(), kubeCl, "external", provider)
		require.NoError(t, err)
		require.Contains(t, classes, "worker")
		require.Equal(t, "infrastructure.example.io/v1beta1", classes["worker"]["apiVersion"])

		vars, err := parseResourcesYAML(`apiVersion: infrastructure.example.io/v1beta1
kind: ExternalMachineFlavor
metadata:
  name: worker
---
apiVersion: deckhouse.io/v1
kind: ExternalInstanceClass
metadata:
  name: legacy
`, provider)
		require.NoError(t, err)
		require.Contains(t, vars.InstanceClasses, "worker")
		require.NotContains(t, vars.InstanceClasses, "legacy")
	})

	t.Run("discovery rejects plural names and aliases instead of selecting another Kind", func(t *testing.T) {
		for _, tc := range []struct {
			name      string
			resource  metav1.APIResource
			wrongKind string
		}{
			{
				name:      "plural name",
				resource:  metav1.APIResource{Name: "externalmachineflavors", Kind: "ExternalMachineFlavor", Verbs: metav1.Verbs{"list"}},
				wrongKind: "ExternalMachineFlavors",
			},
			{
				name:      "short name alias",
				resource:  metav1.APIResource{Name: "machineflavors", Kind: "ExternalMachineFlavor", ShortNames: []string{"machinealias"}, Verbs: metav1.Verbs{"list"}},
				wrongKind: "machinealias",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				gvr := schema.GroupVersionResource{Group: "infrastructure.example.io", Version: "v1beta1", Resource: tc.resource.Name}
				kubeCl := client.NewFakeKubernetesClientWithListGVR(map[schema.GroupVersionResource]string{gvr: "ExternalMachineFlavorList"})
				kubeCl.Discovery().(*fakediscovery.FakeDiscovery).Resources = []*metav1.APIResourceList{{
					GroupVersion: gvr.GroupVersion().String(),
					APIResources: []metav1.APIResource{tc.resource},
				}}
				provider := testInfraProvider("external")
				provider.Spec.Machines.InstanceClass = v1alpha1.InstanceClassSpec{
					APIVersion: gvr.GroupVersion().String(),
					Kind:       tc.wrongKind,
				}

				_, err := fetchInstanceClassesFromCluster(t.Context(), kubeCl, "external", provider)
				require.ErrorContains(t, err, "exact Kind")
			})
		}
	})
}

func TestCloudFiller_LegacyPCCUsesBundleOnlySchema(t *testing.T) {
	kubeCl := client.NewFakeKubernetesClient()
	testCreateKubeSystemSecret(t, kubeCl, LegacyProviderClusterConfigSecret, map[string][]byte{
		"cloud-provider-cluster-configuration.yaml": []byte("apiVersion: deckhouse.io/v1\nkind: BundleOnlyClusterConfiguration\n"),
	})

	bundleDir := t.TempDir()
	writeTestProviderDescriptor(t, bundleDir, "bundleonly", "BundleOnlyClusterConfiguration")
	writeTestProviderSchema(t, bundleDir, "BundleOnlyClusterConfiguration")

	store := newSchemaStore(nil, nil)
	require.NoError(t, store.LoadProviderBundleDir("bundleonly", "sha256:bundleonly", bundleDir))

	metaConfig := mustMetaConfigForProvider(t, "bundleonly")
	metaConfig.ClusterType = CloudClusterType
	filler := newFromClusterMetaConfigFiller(kubeCl, store)
	filler.providerBundleDir = bundleDir

	_, err := filler.Cloud(t.Context(), metaConfig)
	require.NoError(t, err)
	require.Contains(t, metaConfig.ProviderClusterConfig, "kind")
	require.JSONEq(t, `"BundleOnlyClusterConfiguration"`, string(metaConfig.ProviderClusterConfig["kind"]))
}

func TestCloudFiller_LegacyPCCEnforcesProviderDescriptorKind(t *testing.T) {
	kubeCl := client.NewFakeKubernetesClient()
	testCreateKubeSystemSecret(t, kubeCl, LegacyProviderClusterConfigSecret, map[string][]byte{
		"cloud-provider-cluster-configuration.yaml": []byte("apiVersion: deckhouse.io/v1\nkind: OtherClusterConfiguration\n"),
	})

	candiDir := t.TempDir()
	writeTestProviderDescriptor(t, filepath.Join(candiDir, "cloud-providers", "selectel"), "selectel", "SelectelInfrastructure")
	store := newSchemaStore(&options.GlobalOptions{CandiDir: candiDir, ModulesDir: t.TempDir()}, nil)
	require.NoError(t, store.upload([]byte(`kind: OtherClusterConfiguration
apiVersions:
- apiVersion: deckhouse.io/v1
  openAPISpec:
    type: object
    properties:
      apiVersion: {type: string}
      kind: {type: string}
`)))
	metaConfig := mustMetaConfigForProvider(t, "Selectel")
	metaConfig.ClusterType = CloudClusterType
	filler := newFromClusterMetaConfigFiller(kubeCl, store)

	_, err := filler.Cloud(t.Context(), metaConfig)
	require.ErrorContains(t, err, `expected "SelectelInfrastructure"`)
}

func TestCloudFiller_McFlowOnly_NoLegacy(t *testing.T) {
	kubeCl := client.NewFakeKubernetesClient()
	mustSeedCloudProviderMC(t, kubeCl, "yandex")

	mc := mustMetaConfigForProvider(t, "yandex")
	// An empty store isolates the preference logic from schema availability:
	// ModuleConfig validation tolerates ErrSchemaNotFound.
	filler := newFromClusterMetaConfigFiller(kubeCl, newSchemaStore(nil, nil))

	_, err := filler.Cloud(context.Background(), mc)
	require.NoError(t, err)
	require.Empty(t, mc.ProviderClusterConfig, "PCC must stay unset in mc-flow")
	require.Len(t, mc.ModuleConfigs, 1)
	require.Equal(t, "cloud-provider-yandex", mc.ModuleConfigs[0].GetName())
}

// mustSeedYandexSettingsMC creates cloud-provider-yandex with the given spec.enabled,
// or without the field when enabled is nil. The 2022 ConfigMap-to-ModuleConfig
// migration created such settings-only objects without spec.enabled.
func mustSeedYandexSettingsMC(t *testing.T, kubeCl *client.KubernetesClient, enabled *bool) {
	t.Helper()
	spec := map[string]interface{}{
		"version": float64(1),
		"settings": map[string]interface{}{
			"storageClass": map[string]interface{}{"default": "network-ssd"},
		},
	}
	if enabled != nil {
		spec["enabled"] = *enabled
	}
	obj := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "deckhouse.io/v1alpha1",
		"kind":       "ModuleConfig",
		"metadata":   map[string]interface{}{"name": "cloud-provider-yandex"},
		"spec":       spec,
	}}
	_, err := kubeCl.Dynamic().Resource(ModuleConfigGVR).Create(t.Context(), obj, metav1.CreateOptions{})
	require.NoError(t, err)
}

func TestLoadCloudProviderModuleConfig_NotEnabledIsIgnored(t *testing.T) {
	disabled := false
	for name, enabled := range map[string]*bool{"without enabled": nil, "enabled false": &disabled} {
		t.Run(name, func(t *testing.T) {
			kubeCl := client.NewFakeKubernetesClient()
			mustSeedYandexSettingsMC(t, kubeCl, enabled)

			mc, err := loadCloudProviderModuleConfig(t.Context(), kubeCl, "yandex", newSchemaStore(nil, nil))
			require.NoError(t, err)
			require.Nil(t, mc)
		})
	}
}

func TestClusterUsesProviderModuleConfig_WithoutEnabled(t *testing.T) {
	kubeCl := client.NewFakeKubernetesClient()
	testCreateKubeSystemSecret(t, kubeCl, "d8-cluster-configuration", map[string][]byte{
		"cluster-configuration.yaml": []byte("clusterType: Cloud\ncloud:\n  provider: Yandex\n"),
	})
	mustSeedYandexSettingsMC(t, kubeCl, nil)

	usesMC, err := ClusterUsesProviderModuleConfig(t.Context(), kubeCl)
	require.NoError(t, err)
	require.False(t, usesMC)
}

func TestCloudFiller_NeitherMarker(t *testing.T) {
	kubeCl := client.NewFakeKubernetesClient()
	mc := mustMetaConfigForProvider(t, "yandex")
	filler := newFromClusterMetaConfigFiller(kubeCl, newSchemaStore(nil, nil))

	_, err := filler.Cloud(context.Background(), mc)
	require.Error(t, err)
	require.Contains(t, err.Error(), "ModuleConfig")
	require.Contains(t, err.Error(), LegacyProviderClusterConfigSecret)
}

func mustSeedGlobalMC(t *testing.T, kubeCl *client.KubernetesClient, prefix string) {
	t.Helper()
	settings := map[string]interface{}{}
	if prefix != "" {
		settings["prefix"] = prefix
	}
	mc := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "deckhouse.io/v1alpha1",
		"kind":       "ModuleConfig",
		"metadata":   map[string]interface{}{"name": "global"},
		"spec": map[string]interface{}{
			"version":  float64(2),
			"settings": settings,
		},
	}}
	_, err := kubeCl.Dynamic().Resource(ModuleConfigGVR).Create(t.Context(), mc, metav1.CreateOptions{})
	require.NoError(t, err)
}

// Before, a failed read of the global ModuleConfig was logged and dropped, and the prefix fell back to
// an empty cloud.prefix. Now it is an error the retry loops recognise as transient.
func TestCloudFiller_ModuleConfigReadErrorIsTransient(t *testing.T) {
	kubeCl := client.NewFakeKubernetesClient()
	mustSeedCloudProviderMC(t, kubeCl, "yandex")
	kubeCl.Dynamic().(*dynamicfake.FakeDynamicClient).PrependReactor("get", ModuleConfigResource,
		func(action k8stesting.Action) (bool, runtime.Object, error) {
			if action.(k8stesting.GetAction).GetName() != "global" {
				return false, nil, nil
			}
			return true, nil, apierrors.NewInternalError(errors.New("apiserver unavailable"))
		})

	mc := mustMetaConfigForProvider(t, "yandex")
	filler := newFromClusterMetaConfigFiller(kubeCl, newSchemaStore(nil, nil))

	_, err := filler.Cloud(context.Background(), mc)
	require.ErrorIs(t, err, ErrParseConfigTransient)
}

func TestLoadClusterSettingsModuleConfigs_Present(t *testing.T) {
	kubeCl := client.NewFakeKubernetesClient()
	mustSeedGlobalMC(t, kubeCl, "mcprefix")
	mustSeedControlPlaneManagerMC(t, kubeCl, map[string]interface{}{"podSubnetCIDR": "10.11.0.0/16"})

	mcs, err := LoadClusterSettingsModuleConfigs(context.Background(), kubeCl)
	require.NoError(t, err)
	require.Len(t, mcs, 2)
	require.Equal(t, "control-plane-manager", mcs[0].GetName())
	require.Equal(t, "global", mcs[1].GetName())
	require.Equal(t, "mcprefix", mcs[1].Spec.Settings["prefix"])
}

// A missing ModuleConfig is normal: the fields it replaces are still read from ClusterConfiguration.
func TestLoadClusterSettingsModuleConfigs_Absent(t *testing.T) {
	kubeCl := client.NewFakeKubernetesClient()

	mcs, err := LoadClusterSettingsModuleConfigs(context.Background(), kubeCl)
	require.NoError(t, err)
	require.Empty(t, mcs)
}

func mustSeedControlPlaneManagerMC(t *testing.T, kubeCl *client.KubernetesClient, network map[string]interface{}) {
	t.Helper()
	settings := map[string]interface{}{}
	if network != nil {
		settings["network"] = network
	}
	mc := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "deckhouse.io/v1alpha1",
		"kind":       "ModuleConfig",
		"metadata":   map[string]interface{}{"name": "control-plane-manager"},
		"spec": map[string]interface{}{
			"version":  float64(3),
			"settings": settings,
		},
	}}
	_, err := kubeCl.Dynamic().Resource(ModuleConfigGVR).Create(t.Context(), mc, metav1.CreateOptions{})
	require.NoError(t, err)
}

// This is the regression the bug report was: on a cluster whose control-plane-manager
// ModuleConfig owns the network settings and has had them removed from ClusterConfiguration,
// Terraform's clusterConfiguration variable must still carry podSubnetCIDR - not the "object has
// no such attribute" a converge/destroy run got before Cloud() loaded this ModuleConfig at all.
func TestCloudFiller_LoadsControlPlaneManagerNetworkSettings(t *testing.T) {
	kubeCl := client.NewFakeKubernetesClient()
	mustSeedCloudProviderMC(t, kubeCl, "yandex")
	mustSeedControlPlaneManagerMC(t, kubeCl, map[string]interface{}{
		"podSubnetCIDR":     "10.11.0.0/16",
		"serviceSubnetCIDR": "10.22.0.0/16",
	})

	// podSubnetCIDR/serviceSubnetCIDR already removed from ClusterConfiguration - only
	// ModuleConfig has them, exactly like the reported cluster.
	mc := mustMetaConfigForProvider(t, "yandex")
	mc.ClusterType = CloudClusterType
	filler := newFromClusterMetaConfigFiller(kubeCl, newSchemaStore(nil, nil))

	_, err := filler.Cloud(context.Background(), mc)
	require.NoError(t, err)

	infra := mc.clusterConfigForInfrastructure()
	var podSubnetCIDR, serviceSubnetCIDR string
	require.NoError(t, json.Unmarshal(infra["podSubnetCIDR"], &podSubnetCIDR),
		"var.clusterConfiguration.podSubnetCIDR must be present for Terraform")
	require.NoError(t, json.Unmarshal(infra["serviceSubnetCIDR"], &serviceSubnetCIDR))
	require.Equal(t, "10.11.0.0/16", podSubnetCIDR)
	require.Equal(t, "10.22.0.0/16", serviceSubnetCIDR)
}
