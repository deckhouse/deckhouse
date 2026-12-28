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

package config

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"
	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/normalize"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/yaml"

	"github.com/deckhouse/deckhouse/dhctl/pkg/global"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/client"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/kubeerrors"
)

const (
	ClusterConfigSecretName = "d8-cluster-configuration"

	// LegacyProviderClusterConfigSecret holds the pre-mc-flow provider config.
	LegacyProviderClusterConfigSecret = "d8-provider-cluster-configuration"

	ConfigSourceClusterConfiguration = "clusterConfiguration"
	ConfigSourceModuleConfig         = "moduleConfig"
)

var infraProviderGVR = schema.GroupVersionResource{Group: "deckhouse.io", Version: "v1alpha1", Resource: "infraproviders"}

func ResolveConfigSource(ctx context.Context, kubeClient *client.KubernetesClient, ip *v1alpha1.InfraProvider) (string, error) {
	if ip == nil {
		return "", nil
	}

	ref := ip.Spec.Machines.ParametersRef
	if ref == nil {
		ref = &v1alpha1.SecretReference{
			Namespace: CloudProviderNamespace(ip.Name),
			Name:      CloudProviderNamespace(ip.Name) + "-parameters",
		}
	}

	secret, err := kubeClient.CoreV1().Secrets(ref.Namespace).Get(ctx, ref.Name, metav1.GetOptions{})
	if k8serrors.IsNotFound(err) {
		return "", nil
	}

	if err != nil {
		return "", fmt.Errorf("get provider parameters Secret %q: %w", ref.Namespace+"/"+ref.Name, err)
	}

	raw, found := secret.Data[v1alpha1.SecretKeyConfigSource]
	if !found {
		return "", nil
	}

	source := string(raw)
	switch source {
	case ConfigSourceClusterConfiguration, ConfigSourceModuleConfig:
		return source, nil
	default:
		return "", fmt.Errorf("parse %s in provider parameters Secret %q: unsupported value %q, expected %q or %q",
			v1alpha1.SecretKeyConfigSource, ref.Namespace+"/"+ref.Name, source,
			ConfigSourceClusterConfiguration, ConfigSourceModuleConfig)
	}
}

func infraProviderFromCluster(ctx context.Context, kubeCl *client.KubernetesClient, providerName string) (*v1alpha1.InfraProvider, error) {
	obj, err := kubeCl.Dynamic().Resource(infraProviderGVR).Get(ctx, strings.ToLower(providerName), metav1.GetOptions{})
	if k8serrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get InfraProvider %q: %w", providerName, err)
	}

	raw, err := json.Marshal(obj.Object)
	if err != nil {
		return nil, fmt.Errorf("marshal InfraProvider %q: %w", providerName, err)
	}

	provider, err := normalize.ParseAndNormalize(raw)
	if err != nil {
		return nil, fmt.Errorf("parse InfraProvider %q: %w", providerName, err)
	}

	return provider, nil
}

// clusterConfigFromCluster is the d8-cluster-configuration Secret split into
// what callers need.
type clusterConfigFromCluster struct {
	// Raw is the document itself, kept for schema validation.
	Raw    []byte
	Parsed map[string]json.RawMessage
	Type   string
	// Provider is the lowercased cloud provider name, "" for a non-cloud cluster.
	Provider string
}

func readClusterConfigFromCluster(ctx context.Context, kubeCl *client.KubernetesClient) (clusterConfigFromCluster, error) {
	secret, err := kubeCl.CoreV1().Secrets(global.ConfigsNS).Get(ctx, ClusterConfigSecretName, metav1.GetOptions{})
	if kubeerrors.IsConnectionLoss(err) {
		return clusterConfigFromCluster{}, fmt.Errorf("%w: get Secret %q: %w", ErrParseConfigTransient, ClusterConfigSecretName, err)
	}
	if err != nil {
		return clusterConfigFromCluster{}, err
	}

	cfg := clusterConfigFromCluster{Raw: secret.Data["cluster-configuration.yaml"]}
	if err := yaml.Unmarshal(cfg.Raw, &cfg.Parsed); err != nil {
		return clusterConfigFromCluster{}, fmt.Errorf("unmarshal cluster configuration: %w", err)
	}
	if err := json.Unmarshal(cfg.Parsed["clusterType"], &cfg.Type); err != nil {
		return clusterConfigFromCluster{}, fmt.Errorf("parse cluster type: %w", err)
	}
	if cfg.Type != CloudClusterType {
		return cfg, nil
	}

	var cloud ClusterConfigCloudSpec
	if err := json.Unmarshal(cfg.Parsed["cloud"], &cloud); err != nil {
		return clusterConfigFromCluster{}, fmt.Errorf("parse cloud provider from cluster config: %w", err)
	}
	cfg.Provider = strings.ToLower(cloud.Provider)
	return cfg, nil
}

// ClusterUsesProviderModuleConfig reports whether the running cluster is
// configured through the enabled cloud-provider-<name> ModuleConfig (mc-flow)
// rather than the legacy d8-provider-cluster-configuration Secret. A non-cloud
// cluster reports false.
func ClusterUsesProviderModuleConfig(ctx context.Context, kubeCl *client.KubernetesClient) (bool, error) {
	cfg, err := readClusterConfigFromCluster(ctx, kubeCl)
	if err != nil || cfg.Provider == "" {
		return false, err
	}

	provider, err := infraProviderFromCluster(ctx, kubeCl, cfg.Provider)
	if err != nil {
		return false, err
	}

	if provider != nil {
		source, err := ResolveConfigSource(ctx, kubeCl, provider)
		if err != nil {
			return false, err
		}

		switch source {
		case ConfigSourceModuleConfig:
			return true, nil
		case ConfigSourceClusterConfiguration:
			return false, nil
		}
	}

	_, err = kubeCl.CoreV1().Secrets(global.ConfigsNS).Get(ctx, LegacyProviderClusterConfigSecret, metav1.GetOptions{})
	if err == nil {
		return false, nil
	}
	if !k8serrors.IsNotFound(err) {
		return false, fmt.Errorf("get legacy provider cluster configuration Secret: %w", err)
	}

	// Ask the API directly instead of going through loadCloudProviderModuleConfig:
	// parsing the ModuleConfig would need a SchemaStore — and building one is what
	// freezes the process-wide store, so a store built for this check would then be
	// handed to the edit itself.
	obj, err := getEnabledModuleConfig(ctx, kubeCl, CloudProviderModuleName(cfg.Provider))
	if err != nil {
		return false, err
	}
	return obj != nil, nil
}

// getEnabledModuleConfig returns the named ModuleConfig from the cluster, or nil
// when it is absent or has no spec.enabled: true.
func getEnabledModuleConfig(ctx context.Context, kubeCl *client.KubernetesClient, name string) (*unstructured.Unstructured, error) {
	obj, err := kubeCl.Dynamic().Resource(ModuleConfigGVR).Get(ctx, name, metav1.GetOptions{})
	if k8serrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get ModuleConfig %q: %w", name, err)
	}

	enabled, _, err := unstructured.NestedBool(obj.Object, "spec", "enabled")
	if err != nil {
		return nil, fmt.Errorf("read spec.enabled of ModuleConfig %q: %w", name, err)
	}
	if !enabled {
		return nil, nil
	}
	return obj, nil
}

// nilType instantiates ByClusterType[T] for fillers that produce no value,
// keeping `return nil, err` valid in every branch.
type nilType *struct{}

type fromClusterMetaConfigFiller struct {
	kubeCl            *client.KubernetesClient
	schemaStore       *SchemaStore
	providerBundleDir string
}

func newFromClusterMetaConfigFiller(kubeCl *client.KubernetesClient, schemaStore *SchemaStore) *fromClusterMetaConfigFiller {
	return &fromClusterMetaConfigFiller{
		kubeCl:      kubeCl,
		schemaStore: schemaStore,
	}
}

// Cloud loads cloud-provider configuration from the running cluster. A published
// moduleConfig source selects ModuleConfig; otherwise both markers are loaded
// and PCC keeps the legacy flow. If neither marker exists, loading fails.
func (f *fromClusterMetaConfigFiller) Cloud(ctx context.Context, metaConfig *MetaConfig) (nilType, error) {
	if err := metaConfig.prepareProviderName(); err != nil {
		return nil, err
	}

	if metaConfig.InfraProvider == nil {
		provider, err := infraProviderFromCluster(ctx, f.kubeCl, metaConfig.ProviderName)
		if err != nil {
			return nil, err
		}

		metaConfig.InfraProvider = provider
	}

	configSource := ""

	if metaConfig.InfraProvider != nil {
		resolvedSource, err := ResolveConfigSource(ctx, f.kubeCl, metaConfig.InfraProvider)
		if err != nil {
			return nil, err
		}

		configSource = resolvedSource
	}

	mc, err := loadCloudProviderModuleConfig(ctx, f.kubeCl, metaConfig.ProviderName, f.schemaStore)
	if err != nil {
		return nil, err
	}
	if mc != nil {
		metaConfig.ModuleConfigs = append(metaConfig.ModuleConfigs, mc)
	}

	moduleConfigs, err := LoadClusterSettingsModuleConfigs(ctx, f.kubeCl)
	if err != nil {
		return nil, err
	}
	metaConfig.ModuleConfigs = append(metaConfig.ModuleConfigs, moduleConfigs...)

	if configSource == ConfigSourceModuleConfig {
		if mc == nil {
			return nil, fmt.Errorf("provider parameters Secret selects %q, but enabled ModuleConfig %q was not found",
				ConfigSourceModuleConfig, CloudProviderModuleName(metaConfig.ProviderName))
		}

		metaConfig.ProviderClusterConfig = nil

		return nil, nil
	}

	pcc, err := loadLegacyProviderClusterConfig(ctx, f.kubeCl, f.schemaStore, f.providerBundleDir)
	if err != nil {
		return nil, err
	}
	if pcc != nil {
		var kind string
		if err := json.Unmarshal(pcc["kind"], &kind); err != nil {
			return nil, fmt.Errorf("parse provider cluster configuration kind: %w", err)
		}

		providerKind, knownProvider, err := resolveProviderKindForStore(metaConfig.OriginalProviderName, f.providerBundleDir, f.schemaStore)
		if err != nil {
			return nil, err
		}

		if knownProvider && providerKind != "" && kind != providerKind {
			return nil, fmt.Errorf("unknown kind, expected %q", providerKind)
		}

		metaConfig.ProviderClusterConfig = pcc
	}

	if configSource == ConfigSourceClusterConfiguration && pcc == nil {
		return nil, fmt.Errorf("provider parameters Secret selects %q, but Secret %q was not found in namespace %q",
			ConfigSourceClusterConfiguration, LegacyProviderClusterConfigSecret, global.ConfigsNS)
	}

	if mc == nil && pcc == nil {
		return nil, fmt.Errorf(
			"cluster has neither enabled ModuleConfig %q nor Secret %q in namespace %q",
			CloudProviderModuleName(metaConfig.ProviderName),
			LegacyProviderClusterConfigSecret,
			global.ConfigsNS,
		)
	}

	return nil, nil
}

// LoadClusterSettingsModuleConfigs reads them from a live cluster. A missing one is normal: a setting
// it does not carry is read from the deprecated ClusterConfiguration field.
func LoadClusterSettingsModuleConfigs(ctx context.Context, kubeCl *client.KubernetesClient) ([]*ModuleConfig, error) {
	names := ClusterSettingsModuleConfigs()
	mcs := make([]*ModuleConfig, 0, len(names))
	for _, name := range names {
		obj, err := kubeCl.Dynamic().Resource(ModuleConfigGVR).Get(ctx, name, metav1.GetOptions{})
		if k8serrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			// Same classification as dhctl/pkg/kubernetes/actions/registrydata/registrydata.go
			// (GetRegistryData retry loop): only a permanent auth error is not worth retrying.
			if kubeerrors.IsPermanentAuthError(ctx, err) {
				return nil, fmt.Errorf("get ModuleConfig %q: %w", name, err)
			}
			return nil, fmt.Errorf("%w: get ModuleConfig %q: %w", ErrParseConfigTransient, name, err)
		}

		raw, err := json.Marshal(obj.Object)
		if err != nil {
			return nil, fmt.Errorf("marshal ModuleConfig %q: %w", name, err)
		}
		mc := &ModuleConfig{}
		if err := json.Unmarshal(raw, mc); err != nil {
			return nil, fmt.Errorf("unmarshal ModuleConfig %q: %w", name, err)
		}
		mcs = append(mcs, mc)
	}
	return mcs, nil
}

func loadCloudProviderModuleConfig(ctx context.Context, kubeCl *client.KubernetesClient, providerName string, schemaStore *SchemaStore) (*ModuleConfig, error) {
	obj, err := getEnabledModuleConfig(ctx, kubeCl, CloudProviderModuleName(providerName))
	if err != nil || obj == nil {
		return nil, err
	}
	return moduleConfigFromUnstructured(ctx, obj, schemaStore)
}

// moduleConfigFromUnstructured deserialises a ModuleConfig fetched from the
// cluster and validates it against its registered schema, so a kubectl-patched
// invalid ModuleConfig fails fast here instead of as a confusing downstream
// validation error. A module without a registered schema is accepted.
func moduleConfigFromUnstructured(ctx context.Context, obj *unstructured.Unstructured, schemaStore *SchemaStore) (*ModuleConfig, error) {
	raw, err := json.Marshal(obj.Object)
	if err != nil {
		return nil, fmt.Errorf("marshal ModuleConfig: %w", err)
	}

	yamlDoc, err := yaml.JSONToYAML(raw)
	if err != nil {
		return nil, fmt.Errorf("convert ModuleConfig to YAML: %w", err)
	}
	if _, err := schemaStore.Validate(ctx, &yamlDoc); err != nil && !errors.Is(err, ErrSchemaNotFound) {
		return nil, fmt.Errorf("validate ModuleConfig %q: %w", obj.GetName(), err)
	}

	mc := &ModuleConfig{}
	if err := json.Unmarshal(raw, mc); err != nil {
		return nil, fmt.Errorf("unmarshal ModuleConfig: %w", err)
	}
	return mc, nil
}

func loadLegacyProviderClusterConfig(ctx context.Context, kubeCl *client.KubernetesClient, schemaStore *SchemaStore, providerBundleDir string) (map[string]json.RawMessage, error) {
	secret, err := kubeCl.CoreV1().Secrets(global.ConfigsNS).Get(ctx, LegacyProviderClusterConfigSecret, metav1.GetOptions{})
	if k8serrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get Secret %q: %w", LegacyProviderClusterConfigSecret, err)
	}

	return parseLegacyProviderClusterConfig(ctx, secret, schemaStore, providerBundleDir)
}

func parseLegacyProviderClusterConfig(ctx context.Context, secret *corev1.Secret, schemaStore *SchemaStore, providerBundleDir string) (map[string]json.RawMessage, error) {
	data, ok := secret.Data["cloud-provider-cluster-configuration.yaml"]
	if !ok || len(data) == 0 {
		return nil, fmt.Errorf("cloud-provider-cluster-configuration.yaml not found in Secret or empty")
	}

	if _, err := schemaStore.Validate(ctx, &data, ValidateOptionProviderBundleDir(providerBundleDir)); err != nil {
		return nil, fmt.Errorf("validate provider cluster configuration: %w", err)
	}
	var parsed map[string]json.RawMessage
	if err := yaml.Unmarshal(data, &parsed); err != nil {
		return nil, fmt.Errorf("unmarshal provider cluster configuration: %w", err)
	}
	return parsed, nil
}

func (f *fromClusterMetaConfigFiller) Static(ctx context.Context, metaConfig *MetaConfig) (nilType, error) {
	moduleConfigs, err := LoadClusterSettingsModuleConfigs(ctx, f.kubeCl)
	if err != nil {
		return nil, err
	}
	metaConfig.ModuleConfigs = append(metaConfig.ModuleConfigs, moduleConfigs...)

	// The configuration may be absent entirely: auto-discovery covers it.
	staticClusterConfig, err := f.kubeCl.CoreV1().Secrets(global.ConfigsNS).Get(ctx, "d8-static-cluster-configuration", metav1.GetOptions{})
	if k8serrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	staticClusterConfigData, ok := staticClusterConfig.Data["static-cluster-configuration.yaml"]
	if !ok || len(staticClusterConfigData) == 0 {
		return nil, nil
	}

	if _, err := f.schemaStore.Validate(ctx, &staticClusterConfigData); err != nil {
		return nil, fmt.Errorf("validate static cluster configuration: %w", err)
	}

	var parsedStaticClusterConfig map[string]json.RawMessage
	if err := yaml.Unmarshal(staticClusterConfigData, &parsedStaticClusterConfig); err != nil {
		return nil, fmt.Errorf("unmarshal static cluster configuration: %w", err)
	}

	metaConfig.StaticClusterConfig = parsedStaticClusterConfig

	return nil, nil
}

func (f *fromClusterMetaConfigFiller) Incorrect(_ context.Context, metaConfig *MetaConfig) (nilType, error) {
	return nil, UnsupportedClusterTypeErr(metaConfig)
}
