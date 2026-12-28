// Copyright 2021 Flant JSC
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
	"maps"
	"net"
	"os"
	"sort"
	"strconv"
	"strings"

	dhlog "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/logger"
	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"
	"github.com/iancoleman/strcase"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	validatev1 "github.com/deckhouse/deckhouse/go_lib/dhctl-provider-protocol/api/validate/v1"
	registry_const "github.com/deckhouse/deckhouse/go_lib/registry/const"
	"github.com/deckhouse/deckhouse/go_lib/registry/models/initconfig"
	"github.com/deckhouse/deckhouse/go_lib/registry/models/moduleconfig"

	"github.com/deckhouse/deckhouse/dhctl/pkg/config/digests"
	"github.com/deckhouse/deckhouse/dhctl/pkg/config/registry"
	"github.com/deckhouse/deckhouse/dhctl/pkg/global"
	"github.com/deckhouse/deckhouse/dhctl/pkg/minget"
	"github.com/deckhouse/deckhouse/dhctl/pkg/util/input"
	"github.com/deckhouse/deckhouse/dhctl/pkg/util/maputil"
)

type MetaConfig struct {
	ClusterType          string                 `json:"-"`
	Layout               string                 `json:"-"`
	OriginalLayout       string                 `json:"-"`
	ProviderName         string                 `json:"-"`
	OriginalProviderName string                 `json:"-"`
	ClusterPrefix        string                 `json:"-"`
	ClusterDNSAddress    string                 `json:"-"`
	DeckhouseConfig      DeckhouseClusterConfig `json:"-"`
	MasterNodeGroupSpec  MasterNodeGroupSpec    `json:"-"`
	TerraNodeGroupSpecs  []TerraNodeGroupSpec   `json:"-"`

	ClusterConfig     map[string]json.RawMessage `json:"clusterConfiguration"`
	InitClusterConfig map[string]json.RawMessage `json:"-"`
	ModuleConfigs     []*ModuleConfig            `json:"-"`

	CloudProviderVars *CloudProviderVars `json:"-"`
	// Operation propagates the dhctl entry point (bootstrap/converge/destroy/
	// check) to the provider validator. It is intentionally serialised
	// (json:"operation") so a JSON round-trip through dhctl-server RPC or a
	// state-cache fallback preserves it. MarshalConfig clears it before
	// emitting tfvars, since the terraform layer does not consume it.
	Operation string `json:"operation,omitempty"`

	ClusterDomain string `json:"-"`

	ProviderClusterConfig map[string]json.RawMessage `json:"providerClusterConfiguration,omitempty"`
	StaticClusterConfig   map[string]json.RawMessage `json:"staticClusterConfiguration,omitempty"`

	VersionMap                map[string]any          `json:"-"`
	Images                    imagesDigests           `json:"-"`
	Registry                  registry.Config         `json:"-"`
	UUID                      string                  `json:"clusterUUID,omitempty"`
	InstallerVersion          string                  `json:"-"`
	ResourcesYAML             string                  `json:"-"`
	ResourceManagementTimeout string                  `json:"resourceManagementTimeout,omitempty"`
	ClusterMasterEndpoints    []ClusterMasterEndpoint `json:"-"`
	DownloadRootDir           string                  `json:"-"`
	// ProviderBundleDir is the unpacked bundle this configuration was parsed with.
	// Empty for a static cluster and for a provider using local candi without a pinned bundle.
	ProviderBundleDir string                  `json:"-"`
	InfraProvider     *v1alpha1.InfraProvider `json:"-"`
	ShowProgress      bool                    `json:"-"`

	// VersionFilePath is the absolute path to the deckhouse version file
	// embedded in the installer image. Required by LoadInstallerVersion and
	// DeckhouseInstaller.GetImageTag.
	VersionFilePath string `json:"-"`

	// Recovered from ResourcesYAML. Kept apart from ModuleConfigs on purpose: those are created
	// in the cluster before deckhouse is installed, while this one has to land after its
	// ModuleSource.
	externalProviderModuleConfig *ModuleConfig `json:"-"`

	// registryDefaulted records that the registry ModuleConfig among ModuleConfigs was added by the
	// installer, because the configuration named no registry. See addDefaultRegistryModuleConfig.
	registryDefaulted bool `json:"-"`
}

type imagesDigests map[string]map[string]any

type ClusterMasterEndpoint struct {
	Address                string `json:"address" yaml:"address"`
	KubeAPIPort            int    `json:"kubeApiPort,omitempty" yaml:"kubeApiPort,omitempty"`
	RPPServerPort          int    `json:"rppServerPort,omitempty" yaml:"rppServerPort,omitempty"`
	RPPBootstrapServerPort int    `json:"rppBootstrapServerPort,omitempty" yaml:"rppBootstrapServerPort,omitempty"`
}

const (
	defaultClusterMasterAddress                = "127.0.0.1"
	defaultClusterMasterRPPServerPort          = 5444
	defaultClusterMasterRPPBootstrapServerPort = 4282

	// ClusterConfiguration's "track Deckhouse default" sentinel; ModuleConfig accepts only Default.
	automaticKubernetesVersion       = "Automatic"
	defaultKubernetesVersionSentinel = "Default"
)

func validateProviderConfig(ctx context.Context, validatorProvider MetaConfigValidatorProvider, m *MetaConfig) (*MetaConfig, error) {
	validate := validatorProvider(ctx, m.ProviderName, m.ProviderBundleDir)
	if validate == nil {
		return m, nil
	}

	if err := validate(ctx, m.buildProviderInput()); err != nil {
		return nil, err
	}

	return m, nil
}

// Prepare extracts all necessary information from raw json messages to the root structure
func (m *MetaConfig) Prepare(ctx context.Context, validatorProvider MetaConfigValidatorProvider) (*MetaConfig, error) {
	if len(m.ClusterConfig) > 0 {
		if err := json.Unmarshal(m.ClusterConfig["clusterType"], &m.ClusterType); err != nil {
			return nil, fmt.Errorf("unable to parse cluster type from cluster configuration: %v", err)
		}

		// ServiceSubnetCIDR is set via Network() from network.go, value could be in mc control-plane-manager as well as in deprecated cluster-configuration.
		m.ClusterDNSAddress = getDNSAddress(ctx, m.Network().ServiceSubnetCIDR)

		// May come from ModuleConfig or from the deprecated ClusterConfiguration field.
		m.ClusterDomain = m.ClusterDomainResolved()

		// Everything about the cluster's address space that the documents alone decide. It lives
		// here rather than in preflight because preflight does not run for `dhctl config`, does
		// not run for converge, and is turned off wholesale by --preflight-skip-all-checks — and
		// none of these parameters can be changed after the cluster is created.
		if err := validateClusterNetworking(ctx, m); err != nil {
			return nil, err
		}

		warnAboutKubernetesVersion(ctx, m)
	}

	// The documents against each other, rather than each against its own schema.
	if err := validateClusterDocuments(ctx, m); err != nil {
		return nil, err
	}

	if len(m.InitClusterConfig) > 0 {
		if err := json.Unmarshal(m.InitClusterConfig["deckhouse"], &m.DeckhouseConfig); err != nil {
			return nil, fmt.Errorf("unable to unmarshal deckhouse configuration: %v", err)
		}
	}

	// Prepare registry config
	if err := m.prepareRegistry(); err != nil {
		return nil, fmt.Errorf("unable to initialize registry config: %w", err)
	}

	if m.ClusterType != CloudClusterType {
		return validateProviderConfig(ctx, validatorProvider, m)
	}

	if err := m.prepareProviderName(); err != nil {
		return nil, err
	}
	prefix, err := m.effectiveClusterPrefix()
	if err != nil {
		return nil, err
	}
	m.ClusterPrefix = prefix

	if err := m.extractProviderClusterFields(); err != nil {
		return nil, err
	}

	if m.CloudProviderVars == nil && m.ResourcesYAML != "" {
		cv, err := parseResourcesYAML(m.ResourcesYAML, m.InfraProvider)
		if err != nil {
			return nil, fmt.Errorf("parse cloud provider resources: %w", err)
		}
		m.CloudProviderVars = cv
	}

	if err := m.recoverExternalProviderModuleConfig(); err != nil {
		return nil, err
	}

	if err := m.applyCloudProviderModuleSettings(); err != nil {
		return nil, err
	}

	// Derive replica counts from the cluster NodeGroups in CloudProviderVars,
	// the only source of them when PCC carries no nodeGroups (mc-flow). Must
	// run after CloudProviderVars is resolved above: with it still nil the
	// typed fields stay zeroed and bootstrap creates neither the additional
	// masters nor any CloudPermanent node. Re-entrant by the guards inside —
	// check and converge re-run Prepare on a DeepCopy of a prepared config.
	if err := applyNodeGroupReplicasFromCloudProviderVars(m); err != nil {
		return nil, err
	}

	nilEmptyNodeTemplates(m.TerraNodeGroupSpecs)

	return validateProviderConfig(ctx, validatorProvider, m)
}

// nilEmptyNodeTemplates spells "no node template" as nil, the way the cluster
// side of the comparison does (entity.GetNodeGroupTemplates). dhctl writes
// spec.nodeTemplate: {} for a group whose config sets none, and check reads
// that object back as the config side on an mc-flow cluster.
func nilEmptyNodeTemplates(specs []TerraNodeGroupSpec) {
	for i := range specs {
		if len(specs[i].NodeTemplate) == 0 {
			specs[i].NodeTemplate = nil
		}
	}
}

// extractProviderClusterFields populates the typed Layout, MasterNodeGroupSpec
// and TerraNodeGroupSpecs from PCC. For providers that require PCC a missing
// field fails fast instead of running converge with zeroed typed fields. When
// PCC carries no nodeGroups (mc-flow) the specs come from
// applyNodeGroupReplicasFromCloudProviderVars, which Prepare calls once
// CloudProviderVars is known.
func (m *MetaConfig) extractProviderClusterFields() error {
	pccRequired := ProviderRequiresClusterConfig(m.ProviderName)
	pccPresent := len(m.ProviderClusterConfig) > 0

	if raw, ok := m.ProviderClusterConfig["layout"]; ok && len(raw) > 0 {
		var layout string
		if err := json.Unmarshal(raw, &layout); err != nil {
			return fmt.Errorf("unmarshal layout from provider cluster configuration: %w", err)
		}
		if layout != "" {
			m.OriginalLayout = layout
			m.Layout = strcase.ToKebab(layout)
		}
	} else if pccRequired && pccPresent {
		return fmt.Errorf("provider cluster configuration for %q is missing required field %q", m.ProviderName, "layout")
	}
	if raw, ok := m.ProviderClusterConfig["masterNodeGroup"]; ok && len(raw) > 0 {
		if err := json.Unmarshal(raw, &m.MasterNodeGroupSpec); err != nil {
			return fmt.Errorf("unmarshal master node group from provider cluster configuration: %w", err)
		}
	} else if pccRequired && pccPresent {
		return fmt.Errorf("provider cluster configuration for %q is missing required field %q", m.ProviderName, "masterNodeGroup")
	}
	if raw, ok := m.ProviderClusterConfig["nodeGroups"]; ok && len(raw) > 0 {
		m.TerraNodeGroupSpecs = []TerraNodeGroupSpec{}
		if err := json.Unmarshal(raw, &m.TerraNodeGroupSpecs); err != nil {
			return fmt.Errorf("unmarshal node groups from provider cluster configuration: %w", err)
		}
	}
	// "nodeGroups" is not required even for whitelisted providers: a
	// master-only cluster is legitimate.

	return nil
}

// masterNodeGroupName is the canonical control-plane NodeGroup name; renaming
// it is not supported in Deckhouse.
const masterNodeGroupName = "master"

func applyNodeGroupReplicasFromCloudProviderVars(m *MetaConfig) error {
	if m.CloudProviderVars == nil {
		return nil
	}
	// Only a flow that reads the count from the NodeGroups needs it known, and only
	// an operation that acts on it: legacy takes it from ProviderClusterConfiguration,
	// destroy removes the nodes regardless and must stay possible.
	mustKnowNodeCount := !m.HasLegacyProviderConfig() && m.Operation != string(validatev1.OperationDestroy)

	if masterNg, hasMaster := m.CloudProviderVars.NodeGroups[masterNodeGroupName]; hasMaster && m.MasterNodeGroupSpec.Replicas == 0 {
		if mustKnowNodeCount {
			if err := requireNodeGroupReplicas(masterNg, masterNodeGroupName); err != nil {
				return err
			}
		}
		if r, ok := nodeGroupMinPerZone(masterNg); ok && r > 0 {
			m.MasterNodeGroupSpec.Replicas = r
		}
	}
	if len(m.TerraNodeGroupSpecs) == 0 && len(m.CloudProviderVars.NodeGroups) > 0 {
		// Iterate over sorted names so the order of TerraNodeGroupSpecs
		// is reproducible. Map iteration is randomised by the Go runtime;
		// downstream state-hash comparisons see spurious drift otherwise.
		for _, name := range sortedKeys(m.CloudProviderVars.NodeGroups) {
			if name == masterNodeGroupName {
				continue
			}
			ng := m.CloudProviderVars.NodeGroups[name]
			if mustKnowNodeCount {
				if err := requireNodeGroupReplicas(ng, name); err != nil {
					return err
				}
			}
			r, _ := nodeGroupMinPerZone(ng)
			nodeTemplate, _ := nestedMap(ng, "spec", "nodeTemplate")
			systemType, _ := nestedString(ng, "spec", "systemType")
			m.TerraNodeGroupSpecs = append(m.TerraNodeGroupSpecs, TerraNodeGroupSpec{
				Name:         name,
				Replicas:     r,
				SystemType:   systemType,
				NodeTemplate: nodeTemplate,
			})
		}
	}

	return nil
}

// requireNodeGroupReplicas rejects a CloudPermanent NodeGroup no keepable node
// count can be read from. Converge acts on a zero by deleting every node of the
// group, so an unreadable count must stop it rather than be read as zero.
func requireNodeGroupReplicas(ng map[string]interface{}, name string) error {
	replicas, ok := nodeGroupMinPerZone(ng)
	if !ok {
		return fmt.Errorf(
			"NodeGroup %q is CloudPermanent but has no spec.cloudInstances.minPerZone: "+
				"dhctl cannot tell how many nodes it must keep. Set spec.cloudInstances.classReference "+
				"and spec.cloudInstances.minPerZone on it, or re-apply the NodeGroup from your configuration", name)
	}
	if replicas < 0 {
		return fmt.Errorf(
			"NodeGroup %q has spec.cloudInstances.minPerZone: %d: it cannot be negative",
			name, replicas)
	}
	if name == masterNodeGroupName && replicas < 1 {
		return fmt.Errorf(
			"NodeGroup %q has spec.cloudInstances.minPerZone: %d: the control plane cannot be scaled to zero",
			name, replicas)
	}
	return nil
}

// nodeGroupMinPerZone reports the node count of a CloudPermanent NodeGroup and
// whether it is set at all; an explicit zero and an absent value mean different
// things to the caller.
func nodeGroupMinPerZone(ng map[string]interface{}) (int, bool) {
	cloudInstances, ok := nestedMap(ng, "spec", "cloudInstances")
	if !ok {
		return 0, false
	}
	switch n := cloudInstances["minPerZone"].(type) {
	case float64:
		return int(n), true
	case int64:
		return int(n), true
	case int:
		return n, true
	}
	return 0, false
}

func sortedKeys(m map[string]map[string]interface{}) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// nestedString reads a string at path, and "" when the path names anything else.
func nestedString(obj map[string]interface{}, path ...string) (string, bool) {
	parent, ok := nestedMap(obj, path[:len(path)-1]...)
	if !ok {
		return "", false
	}
	value, ok := parent[path[len(path)-1]].(string)
	return value, ok
}

func nestedMap(obj map[string]interface{}, path ...string) (map[string]interface{}, bool) {
	cur := obj
	for _, p := range path {
		next, ok := cur[p].(map[string]interface{})
		if !ok {
			return nil, false
		}
		cur = next
	}
	return cur, true
}

// cloudProviderModuleSettings is the typed view of the fields dhctl reads
// out of the cloud-provider-<name> ModuleConfig in the ModuleConfig-only flow.
type cloudProviderModuleSettings struct {
	Nodes struct {
		Parameters struct {
			Layout string `json:"layout"`
		} `json:"parameters"`
	} `json:"nodes"`
}

// applyCloudProviderModuleSettings fills CloudProviderVars.Settings from the
// cloud-provider-<name> ModuleConfig and extracts the typed Layout. Used on
// bootstrap-from-file when <Provider>ClusterConfiguration is not supplied —
// the external validator and terraform-modules read settings from the MC
// instead.
//
// CloudProviderVars.Settings holds the *full* ModuleConfig object (apiVersion,
// kind, metadata, spec.{version, settings, enabled}), not just spec.settings.
// terraform-modules/migration reads var.settings.spec.version and
// var.settings.spec.settings.*; the DVP external validator forwards
// input.ModuleConfig back as result.vars.settings unchanged.
//
// Users can supply multiple ModuleConfigs with the same name (e.g. a base v1
// "enabled: true" entry plus a v2 overlay with the actual settings). We pick
// the *last* entry that carries non-empty Spec.Settings so that overlays win;
// if none of them carry settings, we fall back to the last *enabled* matching
// entry (e.g. a plain "enabled: true" MC) so the external validator still sees
// that the MC is present rather than treating it as absent. A later disabled
// duplicate must not shadow it.
// Nothing is applied unless one of them is enabled.
func (m *MetaConfig) applyCloudProviderModuleSettings() error {
	picked := m.findProviderModuleConfigForSettings()
	if picked == nil {
		return nil
	}

	mcMap, err := moduleConfigToMap(picked)
	if err != nil {
		return err
	}
	if m.CloudProviderVars == nil {
		m.CloudProviderVars = &CloudProviderVars{}
	}
	if len(m.CloudProviderVars.Settings) == 0 {
		m.CloudProviderVars.Settings = mcMap
	}

	if m.Layout == "" {
		if layout := picked.Spec.layoutString(); layout != "" {
			m.OriginalLayout = layout
			m.Layout = strcase.ToKebab(layout)
		}
	}
	return nil
}

func (m *MetaConfig) findProviderModuleConfigForSettings() *ModuleConfig {
	if m == nil || m.ProviderName == "" {
		return nil
	}

	name := CloudProviderModuleName(m.ProviderName)
	var picked, lastEnabled *ModuleConfig
	var lastSource string
	var lastEnabledValue *bool

	remember := func(mc *ModuleConfig) {
		if mc == nil || mc.GetName() != name {
			return
		}
		if mc.Spec.Enabled != nil && !*mc.Spec.Enabled {
			return
		}
		if mc.Spec.Source != "" {
			lastSource = mc.Spec.Source
		}
		if moduleConfigEnabled(mc) {
			lastEnabled = mc
			lastEnabledValue = mc.Spec.Enabled
		}
		if len(mc.Spec.Settings) > 0 {
			picked = mc
		}
	}

	for _, mc := range m.ModuleConfigs {
		remember(mc)
	}
	remember(m.externalProviderModuleConfig)

	if lastEnabled == nil {
		return nil
	}
	if picked == nil {
		picked = lastEnabled
	}

	copy := *picked
	copy.Spec = picked.Spec
	if copy.Spec.Source == "" {
		copy.Spec.Source = lastSource
	}
	if copy.Spec.Enabled == nil {
		copy.Spec.Enabled = lastEnabledValue
	}
	return &copy
}

func moduleConfigToMap(mc *ModuleConfig) (map[string]interface{}, error) {
	raw, err := json.Marshal(mc)
	if err != nil {
		return nil, fmt.Errorf("marshal cloud-provider module config: %w", err)
	}
	var out map[string]interface{}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("unmarshal cloud-provider module config: %w", err)
	}
	return out, nil
}

func (s ModuleConfigSpec) layoutString() string {
	raw, err := json.Marshal(s.Settings)
	if err != nil {
		return ""
	}
	var typed cloudProviderModuleSettings
	if err := json.Unmarshal(raw, &typed); err != nil {
		return ""
	}
	return typed.Nodes.Parameters.Layout
}

func (m *MetaConfig) clusterCloudSpec() (ClusterConfigCloudSpec, error) {
	var cloud ClusterConfigCloudSpec
	if err := json.Unmarshal(m.ClusterConfig["cloud"], &cloud); err != nil {
		return cloud, fmt.Errorf("parse cloud spec: %w", err)
	}
	return cloud, nil
}

func (m *MetaConfig) prepareProviderName() error {
	cloud, err := m.clusterCloudSpec()
	if err != nil {
		return err
	}
	if cloud.Provider == "" {
		return fmt.Errorf("unmarshal cloud section from cluster configuration: provider is empty")
	}
	m.ProviderName = strings.ToLower(cloud.Provider)
	m.OriginalProviderName = cloud.Provider
	return nil
}

func (m *MetaConfig) buildProviderInput() ProviderInput {
	return ProviderInput{
		ProviderName:          m.ProviderName,
		ClusterPrefix:         m.ClusterPrefix,
		Layout:                m.Layout,
		Operation:             m.Operation,
		ProviderClusterConfig: m.ProviderClusterConfig,
		CloudProviderVars:     m.CloudProviderVars,
	}
}

func (m *MetaConfig) prepareRegistry() error {
	var (
		initConfig        *initconfig.Config
		deckhouseSettings *moduleconfig.DeckhouseSettings
		defaultCRI        registry_const.CRIType
	)

	// Init config
	if len(m.InitClusterConfig) > 0 {
		rawJSON, err := json.Marshal(m.InitClusterConfig)
		if err != nil {
			return err
		}
		initConfig, err = registry.ParseJSONInitConfig(rawJSON)
		if err != nil {
			return err
		}
	}

	// Deckhouse mc
	if mc := m.FindModuleConfig("deckhouse"); mc != nil {
		rawJSON, err := json.Marshal(mc)
		if err != nil {
			return err
		}
		deckhouseSettings, err = registry.ParseJSONDeckhouseMC(rawJSON)
		if err != nil {
			return err
		}
	}

	// Registry mc. An installation whose images come from a bundle is recognised from the registry
	// module's own configuration — a cache to hold them and no upstream to fetch them from — and
	// resolves to Local, exactly as RegistryConfigProvider does over the raw documents.
	//
	// It has to be decided here too, and not only there, because this is the result the cluster is
	// built from: it becomes m.Registry, which the bashible context reads, which decides whether the
	// steps that stand up the registry on the node run at all. Deciding it only where the installer
	// downloads its own images leaves those steps switched off — the store then stays empty and
	// Deckhouse never pulls, which is what happened the first time.
	var bundleFacts registry.BundleBootstrapInputs
	if mc := m.FindModuleConfig("registry"); mc != nil {
		rawJSON, err := json.Marshal(mc)
		if err != nil {
			return err
		}
		bundleFacts, err = registry.BundleFactsFromModuleConfig(rawJSON)
		if err != nil {
			return err
		}
	}
	// Before Resolve, which expresses an installation from a bundle as Local too, and that one must
	// pass. For every parse, commander's converge, check and destroy and its ValidateResources and
	// ConfigExtender previews included: nothing in this release can act on these modes, and
	// resources that still name them have to be corrected rather than read as something they do
	// not say. commander.ParseMetaConfig rewords the refusal for converge, check and destroy with
	// registry.ExistingClusterRefusal.
	//
	// Over every copy of the deckhouse ModuleConfig, not only over the first one read above: see
	// refusePreviousRegistryModes.
	if err := refusePreviousRegistryModes(m.ModuleConfigs); err != nil {
		return err
	}

	// Before Resolve — see the same call in RegistryConfigProvider for why the order matters.
	initConfig, deckhouseSettings, folded, err := registry.FoldLegacyDirectIntoInit(initConfig, deckhouseSettings)
	if err != nil {
		return err
	}

	deckhouseSettings, providerOpts := bundleFacts.Resolve(deckhouseSettings)
	if folded {
		providerOpts = append(providerOpts, registry.WithInitFoldedFromDirect())
	}

	// Default CRI. The node-manager ModuleConfig setting takes precedence over the
	// deprecated ClusterConfiguration.defaultCRI field (see effectiveDefaultCRI).
	if cri := m.effectiveDefaultCRI(); cri != "" {
		defaultCRI = registry_const.CRIType(cri)
	}

	registry, err := registry.NewConfigProvider(
		initConfig,
		deckhouseSettings,
		providerOpts...,
	).Config(
		defaultCRI,
		m.HasClusterConfiguration(),
	)

	if err == nil {
		m.Registry = registry
	}
	return err
}

// refusePreviousRegistryModes runs registry.RefusePreviousImplementationModes over the registry
// settings of every deckhouse ModuleConfig in mcs.
//
// A configuration can carry several copies of that ModuleConfig. The resources of an installation
// are parsed together with the rest of it: the --resources of dhctl bootstrap, and the init
// resources and resources of commander and the server. The installation reads its registry from
// one copy only, the first in prepareRegistry and the last in RegistryConfigProvider, and the
// installer still applies every copy in turn, so a later one replaces an earlier one in the
// cluster. Checking only the copy that was read let Proxy or Local in another copy through: the
// installer either replaced or dropped its registry section without a word or, for an installation
// configured through InitConfiguration, created it as written, and then the cluster refused it
// late in the bootstrap, with the infrastructure already created.
func refusePreviousRegistryModes(mcs []*ModuleConfig) error {
	for _, mc := range mcs {
		if mc == nil || mc.GetName() != "deckhouse" {
			continue
		}

		rawJSON, err := json.Marshal(mc)
		if err != nil {
			return err
		}

		if err := registry.RefusePreviousImplementationModesInModuleConfig(rawJSON); err != nil {
			return err
		}
	}

	return nil
}

func (m *MetaConfig) GetFullUUID() (string, error) {
	if m.UUID == "" {
		return "", fmt.Errorf("Unable to get full UUID for provider '%s/%s'. It is empty", m.ClusterPrefix, m.ProviderName)
	}
	return m.UUID, nil
}

func (m *MetaConfig) GetTerraNodeGroups() []TerraNodeGroupSpec {
	return m.TerraNodeGroupSpecs
}

func (m *MetaConfig) GetClusterDomain() string {
	return m.ClusterDomain
}

// FindTerraNodeGroup returns the node group's raw provider cluster configuration
// entry, or nil when there is none: an mc-flow cluster carries no nodeGroups there
// at all. Nil settings is expected downstream, a parse failure is not.
func (m *MetaConfig) FindTerraNodeGroup(_ context.Context, nodeGroupName string) ([]byte, error) {
	raw := m.ProviderClusterConfig["nodeGroups"]
	if len(raw) == 0 {
		return nil, nil
	}

	for index, ng := range m.TerraNodeGroupSpecs {
		if ng.Name != nodeGroupName {
			continue
		}
		var terraNodeGroups []json.RawMessage
		if err := json.Unmarshal(raw, &terraNodeGroups); err != nil {
			return nil, fmt.Errorf("unmarshal node groups from provider cluster configuration: %w", err)
		}
		// An explicitly empty nodeGroups list still lets the specs be derived from
		// the cluster NodeGroups, so the index need not address the raw list.
		if index >= len(terraNodeGroups) {
			return nil, nil
		}
		return terraNodeGroups[index], nil
	}

	return nil, nil
}

func (m *MetaConfig) IsStatic() bool {
	return m.ClusterType == "Static"
}

// HasClusterConfiguration reports whether the config carries a ClusterConfiguration at all.
// A cluster whose control plane dhctl did not create (a managed one, EKS) has none: dhctl is
// used on it only to install Deckhouse and create resources, and every fact ClusterConfiguration
// carries - the cluster type included - is unknown. IsStatic is therefore false on such a
// cluster because the type is unknown, not because the cluster is a cloud one.
func (m *MetaConfig) HasClusterConfiguration() bool {
	return m != nil && len(m.ClusterConfig) > 0
}

// findProviderModuleConfig returns the enabled cloud-provider-<name>
// ModuleConfig when it is the selected provider configuration source. The live
// cluster parser removes a leftover PCC when configSource selects ModuleConfig;
// without that signal, a PCC keeps the legacy flow for compatibility.
func (m *MetaConfig) findProviderModuleConfig() *ModuleConfig {
	if m == nil || m.ProviderName == "" || m.HasLegacyProviderConfig() {
		return nil
	}

	return m.findEnabledProviderModuleConfig()
}

func (m *MetaConfig) findEnabledProviderModuleConfig() *ModuleConfig {
	name := CloudProviderModuleName(m.ProviderName)
	for _, mc := range m.ModuleConfigs {
		if mc.GetName() == name && moduleConfigEnabled(mc) {
			return mc
		}
	}
	if m.externalProviderModuleConfig != nil && moduleConfigEnabled(m.externalProviderModuleConfig) {
		return m.externalProviderModuleConfig
	}
	return nil
}

func (m *MetaConfig) hasProviderModuleNodeSettings() bool {
	name := CloudProviderModuleName(m.ProviderName)
	for _, mc := range m.ModuleConfigs {
		if mc.GetName() == name && moduleConfigEnabled(mc) && moduleConfigHasNodeSettings(mc) {
			return true
		}
	}
	return m.externalProviderModuleConfig != nil &&
		moduleConfigEnabled(m.externalProviderModuleConfig) &&
		moduleConfigHasNodeSettings(m.externalProviderModuleConfig)
}

// HasProviderModuleConfig reports whether the cluster carries an enabled
// cloud-provider-<name> ModuleConfig (the new mc-flow provider format).
func (m *MetaConfig) HasProviderModuleConfig() bool {
	return m.findProviderModuleConfig() != nil
}

// HasEnabledProviderModuleConfig reports whether the cluster carries an enabled
// cloud-provider-<name> ModuleConfig at all, whichever flow the cluster is on.
func (m *MetaConfig) HasEnabledProviderModuleConfig() bool {
	return m != nil && m.ProviderName != "" && m.findEnabledProviderModuleConfig() != nil
}

// HasProviderNodeSettings reports whether the enabled cloud-provider-<name> ModuleConfig carries the
// node settings of the new provider model (settings.nodes.parameters). A ModuleConfig that only
// switches the module on, as a legacy cluster has, does not.
func (m *MetaConfig) HasProviderNodeSettings() bool {
	return m != nil && m.ProviderName != "" && m.hasProviderModuleNodeSettings()
}

func moduleConfigHasNodeSettings(mc *ModuleConfig) bool {
	parameters, found, err := unstructured.NestedFieldNoCopy(map[string]any(mc.Spec.Settings), "nodes", "parameters")
	if err != nil || !found {
		return false
	}

	values, ok := parameters.(map[string]any)

	return ok && len(values) > 0
}

// HasLegacyProviderConfig reports whether the cluster carries a non-empty
// d8-provider-cluster-configuration payload (the legacy provider format).
func (m *MetaConfig) HasLegacyProviderConfig() bool {
	return m != nil && len(m.ProviderClusterConfig) > 0
}

// ApplyNodeGroupSettings pins the stored settings of one node group as the "nodeGroups" document
// of the legacy provider cluster configuration, so a node of that group is planned with the
// settings it was created with. A cluster that configures its provider through resources has no
// such document: its groups come from the resources and there is nothing to override, so the
// call leaves the configuration as it is.
func (m *MetaConfig) ApplyNodeGroupSettings(settings []byte) error {
	if !m.HasLegacyProviderConfig() {
		return nil
	}

	nodeGroupsSettings, err := json.Marshal([]json.RawMessage{settings})
	if err != nil {
		return err
	}
	m.ProviderClusterConfig["nodeGroups"] = nodeGroupsSettings

	return nil
}

func (m *MetaConfig) ExtractMasterNodeGroupStaticSettings(ctx context.Context) map[string]any {
	static := make(map[string]any)

	if len(m.StaticClusterConfig) == 0 {
		return static
	}

	var internalNetworkCIDRs []string
	if data, ok := m.StaticClusterConfig["internalNetworkCIDRs"]; ok {
		err := json.Unmarshal(data, &internalNetworkCIDRs)
		if err != nil {
			dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("unmarshalling internalNetworkCIDRs: %v", err))
			return static
		}
	}

	static["internalNetworkCIDRs"] = internalNetworkCIDRs
	return static
}

// NodeGroupManifest prepares NodeGroup custom resource for static nodes, which were ordered by infrastructure utility.
// Applied as a merge patch over the user's NodeGroup, so it carries neither
// cloudInstances nor an approvalMode the user already chose.
func (m *MetaConfig) NodeGroupManifest(terraNodeGroup TerraNodeGroupSpec) map[string]any {
	if terraNodeGroup.NodeTemplate == nil {
		terraNodeGroup.NodeTemplate = make(map[string]any)
	}

	spec := map[string]any{
		"nodeType":     "CloudPermanent",
		"nodeTemplate": terraNodeGroup.NodeTemplate,
	}
	if !m.nodeGroupSetsApprovalMode(terraNodeGroup.Name) {
		spec["disruptions"] = map[string]any{"approvalMode": "Manual"}
	}

	return map[string]any{
		"apiVersion": "deckhouse.io/v1",
		"kind":       "NodeGroup",
		"metadata": map[string]any{
			"name": terraNodeGroup.Name,
		},
		"spec": spec,
	}
}

func (m *MetaConfig) nodeGroupSetsApprovalMode(nodeGroupName string) bool {
	if m.CloudProviderVars == nil {
		return false
	}
	disruptions, ok := nestedMap(m.CloudProviderVars.NodeGroups[nodeGroupName], "spec", "disruptions")
	if !ok {
		return false
	}
	mode, _ := disruptions["approvalMode"].(string)
	return mode != ""
}

func (m *MetaConfig) MarshalFullConfig() []byte {
	data, _ := json.Marshal(m)
	return data
}

// MarshalConfig serializes the MetaConfig to JSON. When CloudProviderVars is
// set, its fields (settings, nodeGroups, instanceClasses, secrets) are added at
// the top level alongside clusterConfiguration/providerClusterConfiguration.
func (m *MetaConfig) MarshalConfig() []byte {
	type cfg struct {
		*MetaConfig
		Settings        map[string]interface{}            `json:"settings,omitempty"`
		NodeGroups      map[string]map[string]interface{} `json:"nodeGroups,omitempty"`
		InstanceClasses map[string]map[string]interface{} `json:"instanceClasses,omitempty"`
		Secrets         map[string]map[string]interface{} `json:"secrets,omitempty"`
	}

	newM := m.DeepCopy()
	newM.StaticClusterConfig = nil
	// Operation is not part of the terraform input contract — strip it
	// before the tfvars JSON reaches OpenTofu/Terraform.
	newM.Operation = ""
	// Materialize cloud.prefix from the resolved cluster prefix for the Terraform
	// layouts (which read var.clusterConfiguration.cloud.prefix). This affects the
	// tfvars only — m.ClusterConfig / the d8-cluster-configuration secret stay clean.
	newM.ClusterConfig = m.clusterConfigForInfrastructure()

	wrap := cfg{MetaConfig: newM}
	if cv := m.CloudProviderVars; cv != nil {
		wrap.Settings = cv.Settings
		wrap.NodeGroups = cv.NodeGroups
		wrap.InstanceClasses = cv.InstanceClasses
		wrap.Secrets = cv.Secrets
	}

	data, _ := json.Marshal(wrap)
	return data
}

func (m *MetaConfig) ClusterConfigYAML() ([]byte, error) {
	if m.ClusterConfig == nil {
		return []byte{}, nil
	}
	return yaml.Marshal(m.ClusterConfig)
}

func (m *MetaConfig) ProviderClusterConfigYAML() ([]byte, error) {
	if m.ProviderClusterConfig == nil {
		return []byte{}, nil
	}
	return yaml.Marshal(m.ProviderClusterConfig)
}

func (m *MetaConfig) StaticClusterConfigYAML() ([]byte, error) {
	if m.StaticClusterConfig == nil {
		return []byte{}, nil
	}
	return yaml.Marshal(m.StaticClusterConfig)
}

// Both sentinels are handled: this is also called on values that never went through
// kubernetesVersionRaw.
func resolveKubernetesVersion(v string) string {
	if v == "" || isModuleConfigTrackDefault(v) || v == automaticKubernetesVersion {
		return DefaultKubernetesVersion
	}
	return v
}

// ModuleConfig takes Default only; ClusterConfiguration keeps the older Automatic.
func isModuleConfigTrackDefault(version string) bool {
	return version == defaultKubernetesVersionSentinel
}

func isClusterConfigurationPinned(version string) bool {
	return version != "" &&
		version != automaticKubernetesVersion &&
		version != defaultKubernetesVersionSentinel
}

// Same preference as global-hooks resolveTargetKubernetesVersion: a present ModuleConfig setting →
// pinned ClusterConfiguration → empty. Presence of the ModuleConfig field decides, so Default there
// returns empty and bootstrap starts on the Deckhouse default.
func (m *MetaConfig) kubernetesVersionRaw() string {
	version := m.setting(clusterSettingKubernetesVersion)
	mcVersion, ccVersion := version.fromModuleConfig, version.fromClusterConfig

	switch {
	case isModuleConfigTrackDefault(mcVersion):
		return ""
	case mcVersion != "":
		return mcVersion
	case isClusterConfigurationPinned(ccVersion):
		return ccVersion
	default:
		return ""
	}
}

func (m *MetaConfig) ClusterConfigMap() (map[string]interface{}, error) {
	raw := m.ClusterConfig
	out := make(map[string]interface{}, len(raw))
	for k, v := range raw {
		var a any
		if err := json.Unmarshal(v, &a); err != nil {
			return nil, fmt.Errorf("unmarshal ClusterConfiguration field %q: %w", k, err)
		}
		out[k] = a
	}
	// Always publish the effective concrete version (pinned MC → pinned CC → Default) so
	// control-plane templates and bashible see one resolved value even when the field is
	// absent from CC.
	out["kubernetesVersion"] = resolveKubernetesVersion(m.kubernetesVersionRaw())
	// Same reason for the network parameters: control-plane templates read
	// clusterConfiguration.podSubnetNodeCIDRPrefix for --node-cidr-mask-size and the two CIDRs for
	// --cluster-cidr / --service-cluster-ip-range, and the fields may live in ModuleConfig now.
	// Mirrors the substitution the in-cluster global hook does into global.clusterConfiguration.
	m.setNetworkInto(out)
	// kube-apiserver.yaml.tpl reads clusterConfiguration.clusterDomain for the service-account issuer.
	out["clusterDomain"] = m.ClusterDomainResolved()
	return out, nil
}

// setNetworkInto substitutes the resolved network parameters into a rendered ClusterConfiguration
// map, so templates keep reading clusterConfiguration.* unedited. Absent values are left out rather
// than written as "": a template rendering a missing key is a visible failure, while an empty string
// silently becomes an invalid apiserver flag.
func (m *MetaConfig) setNetworkInto(out map[string]interface{}) {
	network := m.Network()

	if network.PodSubnetCIDR != "" {
		out["podSubnetCIDR"] = network.PodSubnetCIDR
	}
	if network.ServiceSubnetCIDR != "" {
		out["serviceSubnetCIDR"] = network.ServiceSubnetCIDR
	}
	out["podSubnetNodeCIDRPrefix"] = network.PodSubnetNodeCIDRPrefix
}

func (m *MetaConfig) ConfigForBashibleBundleTemplate(ctx context.Context, nodeIP string) (map[string]interface{}, error) {
	data := make(map[string]interface{}, len(m.ClusterConfig))

	for key, value := range m.ClusterConfig {
		var t any
		err := json.Unmarshal(value, &t)
		if err != nil {
			return nil, fmt.Errorf("cluster config unmarshal: %v", err)
		}
		data[key] = t
	}

	data["kubernetesVersion"] = resolveKubernetesVersion(m.kubernetesVersionRaw())
	data["clusterDomain"] = m.ClusterDomainResolved()

	clusterBootstrap := map[string]any{
		"clusterDomain":     data["clusterDomain"],
		"clusterDNSAddress": m.ClusterDNSAddress,
	}

	if nodeIP != "" {
		clusterBootstrap["cloud"] = map[string]any{"nodeIP": nodeIP}
	}

	nodeGroup := map[string]any{
		"name":     "master",
		"nodeType": "CloudPermanent",
		"cloudInstances": map[string]any{
			"classReference": map[string]string{
				"name": "master",
			},
		},
	}

	if m.ClusterType == StaticClusterType {
		nodeGroup["nodeType"] = "Static"
		nodeGroup["static"] = m.ExtractMasterNodeGroupStaticSettings(ctx)
	}

	if m.ClusterType == CloudClusterType {
		nodeGroup["cloudProviderType"] = m.ProviderName
	}

	if mc := m.FindModuleConfig("node-manager"); mc != nil {
		const setting = "containerdIntegrityEnabled"
		enabled, _, err := unstructured.NestedBool(mc.Spec.Settings, setting)
		if err != nil {
			return nil, fmt.Errorf("read node-manager %s: %w", setting, err)
		}
		if enabled {
			master, err := m.MasterNodeGroup()
			if err != nil {
				return nil, err
			}
			masterCRI, _, err := unstructured.NestedString(master, "spec", "cri", "type")
			if err != nil {
				return nil, fmt.Errorf("read master NodeGroup CRI: %w", err)
			}
			const v2 = string(registry_const.CRIContainerdV2)
			if data["defaultCRI"] != v2 || (masterCRI != "" && masterCRI != v2) {
				return nil, fmt.Errorf("%s requires %s: ClusterConfiguration.defaultCRI=%v, master NodeGroup spec.cri.type=%q (empty inherits defaultCRI)", setting, v2, data["defaultCRI"], masterCRI)
			}
			nodeGroup[setting] = true
		}
	}

	configForBashibleBundleTemplate := make(map[string]any)
	maps.Copy(configForBashibleBundleTemplate, m.VersionMap)

	if IsCSEdition(Edition) {
		configForBashibleBundleTemplate["deckhouse"] = map[string]any{"edition": "CSE"}
	}

	configForBashibleBundleTemplate["runType"] = "ClusterBootstrap"

	configForBashibleBundleTemplate["cri"] = data["defaultCRI"]
	configForBashibleBundleTemplate["kubernetesVersion"] = data["kubernetesVersion"]
	configForBashibleBundleTemplate["nodeGroup"] = nodeGroup
	configForBashibleBundleTemplate["clusterBootstrap"] = clusterBootstrap
	configForBashibleBundleTemplate["proxy"] = make(map[string]any)
	if data["proxy"] != nil {
		proxyData, err := m.EnrichProxyData()
		if err != nil {
			return nil, err
		}
		if proxyData != nil {
			configForBashibleBundleTemplate["proxy"] = proxyData
		}
	}

	// Registry
	registryContext, err := m.Registry.
		Manifest().
		BashibleContext(registry.GeneratePKI)
	if err != nil {
		return nil, fmt.Errorf("create registry bashible context: %s", err)
	}
	configForBashibleBundleTemplate["registry"] = registryContext.ToMap()

	if tag := m.deckhouseImageTag(ctx); tag != "" && registryContext.ImagesBase != "" {
		configForBashibleBundleTemplate["deckhouseImageRef"] = fmt.Sprintf("%s:%s", registryContext.ImagesBase, tag)
	}

	images := m.Images
	configForBashibleBundleTemplate["images"] = images.ConvertToMap()
	clusterMasterEndpoints := m.clusterMasterEndpointsBashibleContext()
	configForBashibleBundleTemplate["clusterMasterEndpoints"] = clusterMasterEndpoints
	configForBashibleBundleTemplate["clusterMasterKubeAPIEndpoints"] = clusterMasterEndpointAddresses(clusterMasterEndpoints, "kubeApiPort")
	configForBashibleBundleTemplate["clusterMasterRPPAddresses"] = clusterMasterHTTPAddresses(clusterMasterEndpoints, "rppServerPort")
	configForBashibleBundleTemplate["clusterMasterRPPBootstrapAddresses"] = clusterMasterEndpointAddresses(clusterMasterEndpoints, "rppBootstrapServerPort")

	mingetB64, err := minget.GzipBase64(ctx)
	if err != nil {
		return nil, fmt.Errorf("get minget bytes: %w", err)
	}
	configForBashibleBundleTemplate["mingetB64"] = mingetB64

	return configForBashibleBundleTemplate, nil
}

// NodeGroupConfig returns values for infrastructure utility to order master node
// or static node. When CloudProviderVars is set, its fields are added at the top
// level.
func (m *MetaConfig) NodeGroupConfig(nodeGroupName string, nodeIndex int, cloudConfig string) []byte {
	result := map[string]any{
		"clusterConfiguration":         m.clusterConfigForInfrastructure(),
		"providerClusterConfiguration": m.ProviderClusterConfig,
		"nodeIndex":                    nodeIndex,
		"cloudConfig":                  cloudConfig,
	}

	if nodeGroupName != "master" {
		result["nodeGroupName"] = nodeGroupName
	}

	if len(m.UUID) > 0 {
		result["clusterUUID"] = m.UUID
	}

	if len(m.ResourceManagementTimeout) > 0 {
		result["resourceManagementTimeout"] = m.ResourceManagementTimeout
	}

	if cv := m.CloudProviderVars; cv != nil {
		if cv.Settings != nil {
			result["settings"] = cv.Settings
		}
		if cv.NodeGroups != nil {
			result["nodeGroups"] = cv.NodeGroups
		}
		if cv.InstanceClasses != nil {
			result["instanceClasses"] = cv.InstanceClasses
		}
		if cv.Secrets != nil {
			result["secrets"] = cv.Secrets
		}
	}

	data, _ := json.Marshal(result)
	return data
}

func (m *MetaConfig) CachePath() string {
	return fmt.Sprintf("%s-%s-terraform-state-cache", m.ClusterPrefix, m.ProviderName)
}

func (m *MetaConfig) DeepCopy() *MetaConfig {
	out := *m
	out.Registry = *m.Registry.DeepCopy()
	out.ClusterConfig = cloneMap(m.ClusterConfig)
	out.InitClusterConfig = cloneMap(m.InitClusterConfig)
	out.ProviderClusterConfig = cloneMap(m.ProviderClusterConfig)
	out.StaticClusterConfig = cloneMap(m.StaticClusterConfig)
	out.CloudProviderVars = cloneCloudProviderVars(m.CloudProviderVars)
	out.ModuleConfigs = cloneModuleConfigs(m.ModuleConfigs)
	if m.externalProviderModuleConfig != nil {
		out.externalProviderModuleConfig = cloneModuleConfigs([]*ModuleConfig{m.externalProviderModuleConfig})[0]
	}
	out.VersionMap = cloneMap(m.VersionMap)
	out.Images = cloneNestedMap(m.Images)
	if m.TerraNodeGroupSpecs != nil {
		out.TerraNodeGroupSpecs = make([]TerraNodeGroupSpec, len(m.TerraNodeGroupSpecs))
		copy(out.TerraNodeGroupSpecs, m.TerraNodeGroupSpecs)
	}
	if m.ClusterMasterEndpoints != nil {
		out.ClusterMasterEndpoints = make([]ClusterMasterEndpoint, len(m.ClusterMasterEndpoints))
		copy(out.ClusterMasterEndpoints, m.ClusterMasterEndpoints)
	}
	return &out
}

// cloneMap is a thin nil-preserving wrapper over maputil.Clone — DeepCopy
// callers rely on nil staying nil (matters for json.Marshal omitempty).
func cloneMap[K comparable, V any](in map[K]V) map[K]V {
	if in == nil {
		return nil
	}
	return maputil.Clone(in)
}

func cloneNestedMap[K comparable, V any](in map[K]map[K]V) map[K]map[K]V {
	if in == nil {
		return nil
	}
	out := make(map[K]map[K]V, len(in))
	for k, v := range in {
		out[k] = cloneMap(v)
	}
	return out
}

func cloneCloudProviderVars(v *CloudProviderVars) *CloudProviderVars {
	if v == nil {
		return nil
	}
	return &CloudProviderVars{
		Settings:        cloneMap(v.Settings),
		NodeGroups:      cloneNestedMap(v.NodeGroups),
		InstanceClasses: cloneNestedMap(v.InstanceClasses),
		Secrets:         cloneNestedMap(v.Secrets),
	}
}

func cloneModuleConfigs(in []*ModuleConfig) []*ModuleConfig {
	if in == nil {
		return nil
	}
	out := make([]*ModuleConfig, len(in))
	for i, mc := range in {
		if mc == nil {
			continue
		}
		cp := *mc
		cp.Spec.Settings = SettingsValues(cloneMap(map[string]interface{}(mc.Spec.Settings)))
		if mc.Spec.Enabled != nil {
			enabled := *mc.Spec.Enabled
			cp.Spec.Enabled = &enabled
		}
		out[i] = &cp
	}
	return out
}

func (m *MetaConfig) clusterMasterEndpointsBashibleContext() []map[string]any {
	clusterMasterEndpoints := m.effectiveClusterMasterEndpoints()
	endpoints := make([]map[string]any, 0, len(clusterMasterEndpoints))

	for _, endpoint := range clusterMasterEndpoints {
		item := map[string]any{
			"address": endpoint.Address,
		}

		if endpoint.KubeAPIPort != 0 {
			item["kubeApiPort"] = endpoint.KubeAPIPort
		}
		if endpoint.RPPServerPort != 0 {
			item["rppServerPort"] = endpoint.RPPServerPort
		}
		if endpoint.RPPBootstrapServerPort != 0 {
			item["rppBootstrapServerPort"] = endpoint.RPPBootstrapServerPort
		}

		endpoints = append(endpoints, item)
	}

	return endpoints
}

func clusterMasterEndpointAddresses(endpoints []map[string]any, portName string) []string {
	addresses := make([]string, 0, len(endpoints))

	for _, endpoint := range endpoints {
		address, ok := endpoint["address"].(string)
		if !ok || address == "" {
			continue
		}

		port, ok := endpoint[portName].(int)
		if !ok || port == 0 {
			continue
		}

		addresses = append(addresses, fmt.Sprintf("%s:%d", address, port))
	}

	return addresses
}

func clusterMasterHTTPAddresses(endpoints []map[string]any, portName string) []string {
	addresses := clusterMasterEndpointAddresses(endpoints, portName)

	for i := range addresses {
		addresses[i] = "http://" + addresses[i]
	}

	return addresses
}

func (m *MetaConfig) effectiveClusterMasterEndpoints() []ClusterMasterEndpoint {
	if len(m.ClusterMasterEndpoints) > 0 {
		return m.ClusterMasterEndpoints
	}

	return []ClusterMasterEndpoint{
		{
			Address:                defaultClusterMasterAddress,
			RPPServerPort:          defaultClusterMasterRPPServerPort,
			RPPBootstrapServerPort: defaultClusterMasterRPPBootstrapServerPort,
		},
	}
}

func (m *MetaConfig) LoadVersionMap(filename string) error {
	versionMap := make(map[string]any)

	versionMapFile, err := os.ReadFile(filename)
	if err != nil {
		return fmt.Errorf("%s file load: %v", filename, err)
	}

	err = yaml.Unmarshal(versionMapFile, &versionMap)
	if err != nil {
		return fmt.Errorf("%s file unmarshal: %v", filename, err)
	}

	m.VersionMap = versionMap

	return nil
}

func (m *MetaConfig) EnrichProxyData() (map[string]any, error) {
	type proxy struct {
		HTTPProxy  string   `json:"httpProxy" yaml:"httpProxy"`
		HTTPSProxy string   `json:"httpsProxy" yaml:"httpsProxy"`
		NoProxy    []string `json:"noProxy" yaml:"noProxy"`
	}

	p := &proxy{}
	cp, ok := m.ClusterConfig["proxy"]
	if !ok {
		return nil, nil
	}

	err := json.Unmarshal(cp, &p)
	if err != nil {
		return nil, fmt.Errorf("cannot unmarshal proxy cfg: %v", err)
	}

	clusterDomain := m.ClusterDomainResolved()

	// Network CIDRs are set via Network() from network.go, values could be in mc control-plane-manager as well as in deprecated cluster-configuration.
	network := m.Network()

	p.NoProxy = append(p.NoProxy, "127.0.0.1", "169.254.169.254", clusterDomain, network.PodSubnetCIDR, network.ServiceSubnetCIDR)

	ret := make(map[string]any)
	if p.HTTPProxy != "" {
		ret["httpProxy"] = p.HTTPProxy
	}
	if p.HTTPSProxy != "" {
		ret["httpsProxy"] = p.HTTPSProxy
	}
	ret["noProxy"] = p.NoProxy

	return ret, nil
}

func (m *MetaConfig) LoadImagesDigests() error {
	imagesDigests, err := digests.GetAllDigests()
	if err != nil {
		return fmt.Errorf("Cannot get image digests: %w", err)
	}

	m.Images = imagesDigests

	return nil
}

// effectiveClusterPrefix resolves the cluster prefix used to name cloud
// infrastructure. The global ModuleConfig setting (spec.settings.prefix) is the
// new home for this value and takes precedence over the deprecated
// ClusterConfiguration.cloud.prefix, which is being removed together with the
// whole cloud section. Falls back to cloudPrefix during the transition.
// effectiveClusterPrefix picks the prefix the installer names cloud objects with. The two places
// it can be written must agree: the ModuleConfig value is what in-cluster consumers read, the
// ClusterConfiguration value is what the Terraform layouts read, and a cluster whose objects are
// named by one while its modules expect the other is a cluster nobody can reason about.
//
// The mismatch used to be resolved silently in favour of the ModuleConfig. The operator learned
// about it from the cloud rejecting a resource name, or from bashible ten minutes in with
// "FAIL Hostname '<prefix>-master-0'".
func (m *MetaConfig) effectiveClusterPrefix() (string, error) {
	prefix := m.setting(clusterSettingPrefix)
	modulePrefix, cloudPrefix := prefix.fromModuleConfig, prefix.fromClusterConfig

	switch {
	case modulePrefix == "":
		return cloudPrefix, nil
	case cloudPrefix == "":
		return modulePrefix, nil
	case modulePrefix != cloudPrefix:
		return "", fmt.Errorf(
			"the cluster prefix is set twice with different values: spec.settings.prefix in the \"global\" ModuleConfig is %q, "+
				"the deprecated ClusterConfiguration.cloud.prefix is %q. Keep the one the cluster was created with "+
				"in the ModuleConfig and remove cloud.prefix from ClusterConfiguration",
			modulePrefix, cloudPrefix)
	default:
		return modulePrefix, nil
	}
}

// clusterConfigForInfrastructure returns the ClusterConfiguration to feed to the
// infrastructure utility (Terraform/OpenTofu): cloud.prefix materialized from
// the resolved cluster prefix, and the three network parameters resolved the
// same way as everywhere else (ModuleConfig control-plane-manager, else the
// deprecated ClusterConfiguration field). The Terraform layouts read
// var.clusterConfiguration.* directly and cannot read ModuleConfig:
//   - cloud.prefix: when set only via the global ModuleConfig (and omitted
//     from ClusterConfiguration.cloud), dhctl fills it in for them.
//   - podSubnetCIDR/serviceSubnetCIDR/podSubnetNodeCIDRPrefix: several
//     providers (OpenStack, HuaweiCloud; GCP with its own fallback default)
//     read these directly, so once a cluster migrates and the field is
//     removed from ClusterConfiguration, Terraform would otherwise be handed
//     an object with no such attribute at all — a hard apply-time error, on
//     every apply from then on, not just once.
//
// It never mutates m.ClusterConfig: that object is persisted verbatim into the
// d8-cluster-configuration secret, so a value that lives only in ModuleConfig
// must not leak back into the ClusterConfiguration there.
func (m *MetaConfig) clusterConfigForInfrastructure() map[string]json.RawMessage {
	out := make(map[string]json.RawMessage, len(m.ClusterConfig)+3)
	for k, v := range m.ClusterConfig {
		out[k] = v
	}

	if m.ClusterType == CloudClusterType && m.ClusterPrefix != "" {
		// Start from the existing cloud section, or an empty one when it has
		// already been dropped from ClusterConfiguration — the prefix must still
		// reach the Terraform layouts either way, never silently empty. A
		// malformed existing section is left untouched rather than guessed at.
		cloud := map[string]json.RawMessage{}
		malformed := false
		if rawCloud, ok := out["cloud"]; ok {
			malformed = json.Unmarshal(rawCloud, &cloud) != nil
		}
		if prefixJSON, err := json.Marshal(m.ClusterPrefix); !malformed && err == nil {
			cloud["prefix"] = prefixJSON
			if newCloud, err := json.Marshal(cloud); err == nil {
				out["cloud"] = newCloud
			}
		}
	}

	network := m.Network()
	if network.PodSubnetCIDR != "" {
		if encoded, err := json.Marshal(network.PodSubnetCIDR); err == nil {
			out["podSubnetCIDR"] = encoded
		}
	}
	if network.ServiceSubnetCIDR != "" {
		if encoded, err := json.Marshal(network.ServiceSubnetCIDR); err == nil {
			out["serviceSubnetCIDR"] = encoded
		}
	}
	if encoded, err := json.Marshal(network.PodSubnetNodeCIDRPrefix); err == nil {
		out["podSubnetNodeCIDRPrefix"] = encoded
	}

	return out
}

// FindModuleConfig
// if not found returns nil
func (m *MetaConfig) FindModuleConfig(module string) *ModuleConfig {
	if len(m.ModuleConfigs) == 0 {
		return nil
	}

	for _, moduleConfig := range m.ModuleConfigs {
		if moduleConfig.Name == module {
			return moduleConfig
		}
	}

	return nil
}

// deckhouseImageTag returns the deckhouse-controller image tag for the bashible
// prefetch: semver from the installer's version file, falling back to DevBranch.
func (m *MetaConfig) deckhouseImageTag(ctx context.Context) string {
	if m.VersionFilePath != "" {
		if tag, ok := ReadVersionTagFromInstallerContainer(ctx, m.VersionFilePath, m.DownloadRootDir); ok {
			return tag
		}
	}
	return m.DeckhouseConfig.DevBranch
}

func (m *MetaConfig) LoadInstallerVersion() error {
	rawFile, err := os.ReadFile(m.VersionFilePath)
	if err != nil {
		fallback, fallbackErr := readUnpackedCandiVersion(m.DownloadRootDir)
		if fallbackErr != nil {
			return fmt.Errorf("read installer version: %w", errors.Join(err, fallbackErr))
		}
		rawFile = fallback
	}

	m.InstallerVersion = strings.TrimSpace(string(rawFile))

	return nil
}

func (m *MetaConfig) GetReplicasByNodeGroupName(nodeGroupName string) int {
	if nodeGroupName == global.MasterNodeGroupName {
		return m.MasterNodeGroupSpec.Replicas
	}

	for _, group := range m.GetTerraNodeGroups() {
		if group.Name == nodeGroupName {
			return group.Replicas
		}
	}

	return 0
}

func getDNSAddress(ctx context.Context, serviceCIDR string) string {
	ip, ipnet, err := net.ParseCIDR(serviceCIDR)
	if err != nil {
		dhlog.FromContext(ctx).DebugContext(ctx, "serviceSubnetCIDR is not a valid CIDR (should be validated with the openapi schema)")
		return ""
	}

	inc := func(ip net.IP) {
		for j := len(ip) - 1; j >= 0; j-- {
			ip[j]++
			if ip[j] > 0 {
				break
			}
		}
	}

	clusterDNS := ""
	counter := 0
	for ip := ip.Mask(ipnet.Mask); ipnet.Contains(ip); inc(ip) {
		// The .10 address for /24 network is dns address
		if counter == 10 {
			clusterDNS = ip.String()
			break
		}
		counter++
	}

	return clusterDNS
}

func (i *imagesDigests) ConvertToMap() map[string]any {
	res := make(map[string]any)
	for k, v := range *i {
		res[k] = v
	}
	return res
}

func GetIndexFromNodeName(name string) (int, error) {
	index, err := strconv.Atoi(name[strings.LastIndex(name, "-")+1:])
	if err != nil {
		return 0, err
	}
	return index, nil
}

// effectiveDefaultCRI resolves the container runtime that should be used for the
// bootstrapped node. The node-manager ModuleConfig setting (spec.settings.defaultCRI)
// is the new home for this option and takes precedence over the deprecated
// ClusterConfiguration.defaultCRI field when it is set to a non-default value.
//
// When neither source specifies a value it falls back to the built-in default
// (Containerd), but only if a ClusterConfiguration is present. This mirrors the
// former ClusterConfiguration schema default, which applied only within a
// ClusterConfiguration document: with no ClusterConfiguration there is no cluster
// to bootstrap, and the registry config relies on an empty CRI to stay disabled.
func (m *MetaConfig) effectiveDefaultCRI() string {
	if mc := m.FindModuleConfig("node-manager"); mc != nil {
		if raw, ok := mc.Spec.Settings["defaultCRI"]; ok {
			if cri, ok := raw.(string); ok && cri != "" && cri != string(registry_const.CRIContainerdV1) {
				return cri
			}
		}
	}

	if raw, ok := m.ClusterConfig["defaultCRI"]; ok {
		var cri string
		if err := json.Unmarshal(raw, &cri); err == nil && cri != "" {
			return cri
		}
	}

	if len(m.ClusterConfig) > 0 {
		return string(registry_const.CRIContainerdV1)
	}

	return ""
}

// The document lands in ResourcesYAML whenever its module is absent from the installer's modules
// dir, and unpacking the bundle does not move it back: LoadProviderDir accepts only the names in
// schemaFileNames. An already-parsed ModuleConfig wins, it went through validation.
func (m *MetaConfig) recoverExternalProviderModuleConfig() error {
	if m.ProviderName == "" || m.ResourcesYAML == "" {
		return nil
	}
	if m.FindModuleConfig(CloudProviderModuleName(m.ProviderName)) != nil {
		return nil
	}

	md, err := ParseModuleDocs(input.YAMLSplitRegexp.Split(strings.TrimSpace(m.ResourcesYAML), -1))
	if err != nil {
		return fmt.Errorf("recover cloud provider module config: %w", err)
	}
	if mc := md.ProviderConfigs[CloudProviderModuleName(m.ProviderName)]; mc != nil {
		m.externalProviderModuleConfig = mc
	}
	return nil
}
