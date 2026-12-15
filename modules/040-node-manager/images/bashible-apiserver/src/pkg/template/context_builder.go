/*
Copyright 2023 Flant JSC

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

package template

import (
	"context"
	"crypto/sha256"
	"fmt"
	"hash"
	"maps"
	"reflect"
	"sort"
	"strings"

	"github.com/mohae/deepcopy"
	"github.com/pkg/errors"
	"sigs.k8s.io/yaml"
)

type ContextBuilder struct {
	ctx context.Context

	stepsStorage *StepsStorage

	registryData     map[string]interface{}
	clusterInputData inputData
	versionMap       map[string]interface{}
	imagesDigests    map[string]map[string]string // module: { image_name: tag }

	// debug function injection
	emitStepsOutput func(string, map[string]string)

	moduleSourcesCA        map[string]string
	nodeUserConfigurations map[string][]*UserConfiguration
}

func NewContextBuilder(ctx context.Context, stepsStorage *StepsStorage) *ContextBuilder {
	cb := &ContextBuilder{
		ctx:                    ctx,
		stepsStorage:           stepsStorage,
		nodeUserConfigurations: make(map[string][]*UserConfiguration),
		moduleSourcesCA:        make(map[string]string),
	}

	return cb
}

type bashibleContexts map[string]interface{}

type BashibleContextData struct {
	bashibleContexts // rendered contexts

	nodeGroupBundles map[string]map[string]string

	Images     map[string]map[string]string `json:"images" yaml:"images"`
	VersionMap map[string]interface{}       `json:"versionMap" yaml:"versionMap"`
	Registry   map[string]interface{}       `json:"registry" yaml:"registry"`
	Proxy      map[string]interface{}       `json:"proxy" yaml:"proxy"`
	Deckhouse  deckhouse                    `json:"deckhouse" yaml:"deckhouse"`
}

// Map returns context data as map[string]interface{} for proper yaml marshalling
func (bd BashibleContextData) Map() map[string]interface{} {
	result := make(map[string]interface{})

	for key, value := range bd.bashibleContexts {
		result[key] = value
	}

	result["images"] = bd.Images
	result["registry"] = bd.Registry
	result["versionMap"] = bd.VersionMap
	result["proxy"] = bd.Proxy
	result["deckhouse"] = bd.Deckhouse
	if bashibleData, ok := bd.VersionMap["bashible"]; ok {
		result["bashible"] = bashibleData
	}

	return result
}

// templateData shares one images and one registry map between all NodeGroup contexts. Nothing may
// mutate them: templates render on the deep copy Engine.deepCopyData makes.
func (bd BashibleContextData) templateData() (map[string]any, error) {
	contexts := bd.Map()
	data := make(map[string]any, len(contexts))

	for key, value := range contexts {
		raw, err := yaml.Marshal(value)
		if err != nil {
			return nil, fmt.Errorf("marshal %s: %w", key, err)
		}

		var converted any
		if err := yaml.Unmarshal(raw, &converted); err != nil {
			return nil, fmt.Errorf("unmarshal %s: %w", key, err)
		}

		data[key] = converted
	}

	shareTopLevelValues(data, "images", "registry")

	return data, nil
}

func shareTopLevelValues(data map[string]any, keys ...string) {
	for name, value := range data {
		ngContext, ok := value.(map[string]any)
		if !ok || (!strings.HasPrefix(name, "bundle-") && !strings.HasPrefix(name, "bashible-")) {
			continue
		}

		for _, key := range keys {
			if current, ok := ngContext[key]; ok && reflect.DeepEqual(current, data[key]) {
				ngContext[key] = data[key]
			}
		}
	}
}

func (cb *ContextBuilder) SetRegistryData(rd map[string]interface{}) {
	cb.registryData = rd
}

func (cb *ContextBuilder) SetImagesData(data map[string]map[string]string) {
	cb.imagesDigests = data
}

func (cb *ContextBuilder) SetVersionMapData(data map[string]interface{}) {
	cb.versionMap = data
}

func (cb *ContextBuilder) SetInputData(data inputData) {
	sort.Strings(data.AllowedBundles)
	sort.Slice(data.NodeGroups, func(i, j int) bool {
		ngi := data.NodeGroups[i]
		ngj := data.NodeGroups[j]

		return ngi.Name() < ngj.Name()
	})
	cb.clusterInputData = data
}

func (cb *ContextBuilder) Build() (BashibleContextData, map[string][]byte, map[string]error) {
	bb := BashibleContextData{
		bashibleContexts: make(map[string]interface{}),
		nodeGroupBundles: make(map[string]map[string]string, len(cb.clusterInputData.NodeGroups)),
		VersionMap:       cb.versionMap,
		Images:           cb.imagesDigests,
		Registry:         cb.registryData,
		Proxy:            cb.clusterInputData.Proxy,
		Deckhouse:        cb.clusterInputData.Deckhouse,
	}

	ngMap := make(map[string][]byte)
	errorsMap := make(map[string]error)
	hashMap := make(map[string]hash.Hash, len(cb.clusterInputData.NodeGroups))
	clusterMasterKubeAPIEndpoints, clusterMasterRPPAddresses, clusterMasterRPPBootstrapAddresses := clusterMasterEndpointAddresses(cb.clusterInputData.ClusterMasterEndpoints)

	commonContext := &tplContextCommon{
		versionMapWrapper:                  versionMapFromMap(cb.versionMap),
		RunType:                            "Normal",
		ClusterUUID:                        cb.clusterInputData.ClusterUUID,
		ClusterMasterEndpoints:             cb.clusterInputData.ClusterMasterEndpoints,
		ClusterMasterKubeAPIEndpoints:      clusterMasterKubeAPIEndpoints,
		ClusterMasterRPPAddresses:          clusterMasterRPPAddresses,
		ClusterMasterRPPBootstrapAddresses: clusterMasterRPPBootstrapAddresses,
		Normal: normal{
			PodSubnetNodeCIDRPrefix: cb.clusterInputData.PodSubnetNodeCIDRPrefix,
			ClusterDomain:           cb.clusterInputData.ClusterDomain,
			ClusterDNSAddress:       cb.clusterInputData.ClusterDNSAddress,
			BootstrapTokens:         cb.clusterInputData.BootstrapTokens,
			APIServerEndpoints:      cb.clusterInputData.APIServerEndpoints,
			ClusterMasterEndpoints:  cb.clusterInputData.ClusterMasterEndpoints,
			APIServerProxyCerts:     cb.clusterInputData.APIServerProxyCerts,
			KubernetesCA:            cb.clusterInputData.KubernetesCA,
			ModuleSourcesCA:         cb.moduleSourcesCA,
		},
		Registry:                   cb.registryData,
		Images:                     cb.imagesDigests,
		Proxy:                      cb.clusterInputData.Proxy,
		Deckhouse:                  cb.clusterInputData.Deckhouse,
		PackagesProxy:              cb.clusterInputData.PackagesProxy,
		AllowedKubeletFeatureGates: cb.clusterInputData.AllowedKubeletFeatureGates,
	}

	for _, ng := range cb.clusterInputData.NodeGroups {
		checksumCollector, ok := hashMap[ng.Name()]
		if !ok {
			checksumCollector = sha256.New()
			hashMap[ng.Name()] = checksumCollector
		}
		bundleContextName := fmt.Sprintf("bundle-%s", ng.Name())
		bashibleContextName := fmt.Sprintf("bashible-%s", ng.Name())
		cloudProvider := cb.clusterInputData.getCloudProvider(ng.CloudProviderType())

		bundleNgContext := cb.newBundleNGContext(ng, cb.clusterInputData.Freq, cloudProvider, commonContext)
		bb.bashibleContexts[bundleContextName] = bundleNgContext

		bashibleContext, ngSteps, err := cb.newBashibleContext(checksumCollector, ng, cb.versionMap, cloudProvider, &bundleNgContext)
		if err != nil {
			errorsMap[bundleContextName] = err
		} else {
			bb.nodeGroupBundles[ng.Name()] = ngSteps
		}
		// bashibleContext always exists. Err is only for checksum generation
		bb.bashibleContexts[bashibleContextName] = bashibleContext
	}

	for _, ng := range cb.clusterInputData.NodeGroups {
		bashibleContextName := fmt.Sprintf("bashible-%s", ng.Name())
		checksumCollector := hashMap[ng.Name()]
		checksum := fmt.Sprintf("%x", checksumCollector.Sum(nil))
		bcr := bb.bashibleContexts[bashibleContextName]
		bc := bcr.(bashibleContext)
		bc.ConfigurationChecksum = checksum
		bb.bashibleContexts[bashibleContextName] = bc
		ngMap[ng.Name()] = []byte(checksum)
	}

	return bb, ngMap, errorsMap
}

func (cb *ContextBuilder) newBashibleContext(checksumCollector hash.Hash, ng nodeGroup, versionMap map[string]any, cloudProvider cloudProvider, bundleNgContext *bundleNGContext) (bashibleContext, map[string]string, error) {
	bc := bashibleContext{
		KubernetesVersion:                  ng.KubernetesVersion(),
		ClusterUUID:                        cb.clusterInputData.ClusterUUID,
		ClusterMasterEndpoints:             cb.clusterInputData.ClusterMasterEndpoints,
		ClusterMasterKubeAPIEndpoints:      bundleNgContext.tplContextCommon.ClusterMasterKubeAPIEndpoints,
		ClusterMasterRPPAddresses:          bundleNgContext.tplContextCommon.ClusterMasterRPPAddresses,
		ClusterMasterRPPBootstrapAddresses: bundleNgContext.tplContextCommon.ClusterMasterRPPBootstrapAddresses,
		Normal: map[string]any{
			"apiserverEndpoints":     bundleNgContext.tplContextCommon.Normal.APIServerEndpoints,
			"clusterMasterEndpoints": bundleNgContext.tplContextCommon.Normal.ClusterMasterEndpoints,
			"apiserverProxyCerts":    bundleNgContext.tplContextCommon.Normal.APIServerProxyCerts,
		},
		NodeGroup: ng,
		RunType:   "Normal",

		Images:                     cb.imagesDigests,
		Registry:                   cb.registryData,
		Proxy:                      cb.clusterInputData.Proxy,
		Deckhouse:                  cb.clusterInputData.Deckhouse,
		CloudProviderType:          cloudProvider.Type(), // Deprecated: use `.nodeGroup.cloudProviderType`
		PackagesProxy:              cb.clusterInputData.PackagesProxy,
		AllowedKubeletFeatureGates: cb.clusterInputData.AllowedKubeletFeatureGates,
	}

	bundleInput, err := cb.generateBashibleChecksum(checksumCollector, bc, bundleNgContext, versionMap)
	if err != nil {
		return bc, nil, errors.Wrap(err, "checksum calc failed")
	}

	ngSteps, err := cb.buildNodeGroupBundle(bundleInput, versionMap)
	if err != nil {
		return bc, nil, errors.Wrap(err, "node group bundle build failed")
	}

	return bc, ngSteps, nil
}

type nodeGroupBundleRenderInput struct {
	systemSteps       map[string]string
	providerTemplates map[string][]byte
	ngConfigs         []*nodeConfigurationScript
	bundleContext     map[string]any
}

func (cb *ContextBuilder) generateBashibleChecksum(checksumCollector hash.Hash, bc bashibleContext, bundleNgContext *bundleNGContext, versionMap map[string]any) (nodeGroupBundleRenderInput, error) {
	err := bc.AddToChecksum(checksumCollector)
	if err != nil {
		return nodeGroupBundleRenderInput{}, err
	}

	bcData, err := yaml.Marshal(bc)
	if err != nil {
		return nodeGroupBundleRenderInput{}, errors.Wrap(err, "marshal bashibleContext failed")
	}

	var res map[string]any

	err = yaml.Unmarshal(bcData, &res)
	if err != nil {
		return nodeGroupBundleRenderInput{}, errors.Wrap(err, "unmarshal bashibleContext failed")
	}

	// enrich context map with version-map data
	for k, v := range versionMap {
		res[k] = v
	}

	providerType, err := bundleNgContext.CloudProvider.providerType()
	if err != nil {
		return nodeGroupBundleRenderInput{}, err
	}

	// render steps
	steps, err := cb.stepsStorage.Render("all", providerType, res)
	if err != nil {
		return nodeGroupBundleRenderInput{}, errors.Wrap(err, "steps render failed")
	}

	if cb.emitStepsOutput != nil {
		cb.emitStepsOutput(bc.NodeGroup.Name(), steps)
	}

	stepsData, err := yaml.Marshal(steps)
	if err != nil {
		return nodeGroupBundleRenderInput{}, errors.Wrap(err, "marshal steps failed")
	}

	checksumCollector.Write(stepsData)

	var bundleRes map[string]any

	bundleData, err := yaml.Marshal(bundleNgContext)
	if err != nil {
		return nodeGroupBundleRenderInput{}, errors.Wrap(err, "marshal bundleNGContext failed")
	}

	err = yaml.Unmarshal(bundleData, &bundleRes)
	if err != nil {
		return nodeGroupBundleRenderInput{}, errors.Wrap(err, "unmarshal bundleNGContext failed")
	}

	// render ng steps
	systemSteps, providerTemplates, err := cb.stepsStorage.renderSystemScriptsWithProviderTemplates("all", providerType, bundleRes)
	if err != nil {
		return nodeGroupBundleRenderInput{}, errors.Wrap(err, "NG steps render failed")
	}

	ngConfigs := cb.stepsStorage.snapshotNodeGroupConfigurations(bc.NodeGroup.Name())

	ngSteps := maps.Clone(systemSteps)
	cb.stepsStorage.addNodeGroupConfigurations(ngSteps, ngConfigs, bundleRes)

	if cb.emitStepsOutput != nil {
		cb.emitStepsOutput(bc.NodeGroup.Name(), ngSteps)
	}

	ngStepsData, err := yaml.Marshal(ngSteps)
	if err != nil {
		return nodeGroupBundleRenderInput{}, errors.Wrap(err, "marshal NG steps failed")
	}

	checksumCollector.Write(ngStepsData)

	return nodeGroupBundleRenderInput{
		systemSteps:       systemSteps,
		providerTemplates: providerTemplates,
		ngConfigs:         ngConfigs,
		bundleContext:     bundleRes,
	}, nil
}

// The checksum renders steps over the bundle context alone, while nodegroupbundles
// has always served external provider steps and NodeGroupConfigurations over the full
// version map under the bundle context. Built-in steps read no extra version map keys.
func (cb *ContextBuilder) buildNodeGroupBundle(input nodeGroupBundleRenderInput, versionMap map[string]any) (map[string]string, error) {
	bundleSteps := maps.Clone(input.systemSteps)
	if len(input.providerTemplates) == 0 && len(input.ngConfigs) == 0 {
		return bundleSteps, nil
	}

	fullContext := withVersionMap(input.bundleContext, versionMap)
	if err := renderCloudProviderSteps(bundleSteps, input.providerTemplates, fullContext); err != nil {
		return nil, err
	}

	cb.stepsStorage.addNodeGroupConfigurations(bundleSteps, input.ngConfigs, fullContext)

	return bundleSteps, nil
}

func withVersionMap(bundleContext, versionMap map[string]any) map[string]any {
	templateContext := maps.Clone(versionMap)
	if templateContext == nil {
		templateContext = make(map[string]any, len(bundleContext))
	}

	maps.Copy(templateContext, bundleContext)

	return templateContext
}

func (cb *ContextBuilder) newBundleNGContext(ng nodeGroup, freq interface{}, cloudProvider cloudProvider, contextCommon *tplContextCommon) bundleNGContext {
	return bundleNGContext{
		tplContextCommon:          contextCommon,
		KubernetesVersion:         ng.KubernetesVersion(),
		CRI:                       ng.CRIType(),
		NodeGroup:                 ng,
		CloudProvider:             cloudProvider,
		NodeStatusUpdateFrequency: freq,
		NodeUsers:                 cb.getNodeUserConfigurations(ng.Name()),
	}
}

func (cb *ContextBuilder) getNodeUserConfigurations(nodeGroup string) []*UserConfiguration {
	wildcardBundle := fmt.Sprintf("*:%s", nodeGroup)
	totalWildcard := "*:*"
	users := make([]*UserConfiguration, 0, len(cb.nodeUserConfigurations[wildcardBundle])+len(cb.nodeUserConfigurations[totalWildcard]))

	users = append(users, cb.nodeUserConfigurations[wildcardBundle]...)
	users = append(users, cb.nodeUserConfigurations[totalWildcard]...)

	sort.SliceStable(users, func(i, j int) bool {
		return users[i].Name < users[j].Name
	})

	return users
}

func versionMapFromMap(m map[string]interface{}) versionMapWrapper {
	var res versionMapWrapper

	if v, ok := m["k8s"].(map[string]interface{}); ok {
		res.K8s = v
	}

	if v, ok := m["bashible"].(map[string]interface{}); ok {
		res.Bashible = v
	}

	return res
}

func clusterMasterEndpointAddresses(endpoints []clusterMasterEndpoint) ([]string, []string, []string) {
	kubeAPIEndpoints := make([]string, 0, len(endpoints))
	rppAddresses := make([]string, 0, len(endpoints))
	rppBootstrapAddresses := make([]string, 0, len(endpoints))

	for _, endpoint := range endpoints {
		if endpoint.KubeAPIPort != 0 {
			kubeAPIEndpoints = append(kubeAPIEndpoints, fmt.Sprintf("%s:%d", endpoint.Address, endpoint.KubeAPIPort))
		}
		if endpoint.RPPServerPort != 0 {
			rppAddresses = append(rppAddresses, fmt.Sprintf("%s:%d", endpoint.Address, endpoint.RPPServerPort))
		}
		if endpoint.RPPBootstrapServerPort != 0 {
			rppBootstrapAddresses = append(rppBootstrapAddresses, fmt.Sprintf("%s:%d", endpoint.Address, endpoint.RPPBootstrapServerPort))
		}
	}

	return kubeAPIEndpoints, rppAddresses, rppBootstrapAddresses
}

type nodeGroup map[string]interface{}

func (ng nodeGroup) Name() string {
	if name, ok := ng["name"]; ok {
		return name.(string)
	}

	return ""
}

func (ng nodeGroup) KubernetesVersion() string {
	if kv, ok := ng["kubernetesVersion"]; ok {
		return kv.(string)
	}

	return ""
}

func (ng nodeGroup) CRIType() string {
	if cri, ok := ng["cri"]; ok {
		if typ, ok := cri.(map[string]interface{})["type"]; ok {
			return typ.(string)
		}
	}

	return ""
}

// FencingEnabled is true when spec.fencing.mode is set and is not Disabled.
func (ng nodeGroup) FencingEnabled() bool {
	fencing, _ := ng["fencing"].(map[string]interface{})
	mode, _ := fencing["mode"].(string)
	return mode != "" && mode != "Disabled"
}

// CloudProviderType is resolved by node-controller; empty means the group is outside any cloud.
func (ng nodeGroup) CloudProviderType() string {
	if typ, ok := ng["cloudProviderType"].(string); ok {
		return typ
	}

	return ""
}

type bashibleContext struct {
	ConfigurationChecksum              string                  `json:"configurationChecksum" yaml:"configurationChecksum"`
	KubernetesVersion                  string                  `json:"kubernetesVersion" yaml:"kubernetesVersion"`
	ClusterUUID                        string                  `json:"clusterUUID,omitempty" yaml:"clusterUUID,omitempty"`
	ClusterMasterEndpoints             []clusterMasterEndpoint `json:"clusterMasterEndpoints,omitempty" yaml:"clusterMasterEndpoints,omitempty"`
	ClusterMasterKubeAPIEndpoints      []string                `json:"clusterMasterKubeAPIEndpoints,omitempty" yaml:"clusterMasterKubeAPIEndpoints,omitempty"`
	ClusterMasterRPPAddresses          []string                `json:"clusterMasterRPPAddresses,omitempty" yaml:"clusterMasterRPPAddresses,omitempty"`
	ClusterMasterRPPBootstrapAddresses []string                `json:"clusterMasterRPPBootstrapAddresses,omitempty" yaml:"clusterMasterRPPBootstrapAddresses,omitempty"`
	Normal                             interface{}             `json:"normal" yaml:"normal"`
	NodeGroup                          nodeGroup               `json:"nodeGroup" yaml:"nodeGroup"`
	RunType                            string                  `json:"runType" yaml:"runType"` // Normal

	// Enrich with images and registry
	Images                     map[string]map[string]string `json:"images" yaml:"images"`
	Registry                   map[string]interface{}       `json:"registry" yaml:"registry"`
	Proxy                      map[string]interface{}       `json:"proxy" yaml:"proxy"`
	Deckhouse                  deckhouse                    `json:"deckhouse" yaml:"deckhouse"`
	CloudProviderType          string                       `json:"cloudProviderType" yaml:"cloudProviderType"` // Deprecated: use `.nodeGroup.cloudProviderType`
	PackagesProxy              map[string]interface{}       `json:"packagesProxy" yaml:"packagesProxy"`
	AllowedKubeletFeatureGates []string                     `json:"allowedKubeletFeatureGates,omitempty" yaml:"allowedKubeletFeatureGates,omitempty"`
}

func (bc *bashibleContext) AddToChecksum(checksumCollector hash.Hash) error {
	cpy := deepcopy.Copy(bc)
	bcCopy := cpy.(*bashibleContext)

	cloudInstancesRaw, ok := bcCopy.NodeGroup["cloudInstances"]
	if ok {
		cloudInstances, ok := cloudInstancesRaw.(map[string]interface{})
		if ok {
			// remove counter for prevent updating nodes while upscale
			delete(cloudInstances, "maxPerZone")
			delete(cloudInstances, "maxSurgePerZone")
			delete(cloudInstances, "maxUnavailablePerZone")
			delete(cloudInstances, "minPerZone")
			delete(cloudInstances, "zones")
		}
	}

	// The bashible steps depend only on whether fencing is on, not on the fencing mode.
	// Keep only this fact, so that a mode change does not update the nodes.
	if bcCopy.NodeGroup.FencingEnabled() {
		bcCopy.NodeGroup["fencing"] = true
	} else {
		delete(bcCopy.NodeGroup, "fencing")
	}

	bcData, err := yaml.Marshal(bcCopy)
	if err != nil {
		return errors.Wrap(err, "marshal bashibleContext for checksum collect failed")
	}

	checksumCollector.Write(bcData)

	return nil
}

// for appropriate marshalling
type versionMapWrapper struct {
	K8s      map[string]interface{} `json:"k8s" yaml:"k8s"`
	Bashible map[string]interface{} `json:"bashible,omitempty" yaml:"bashible,omitempty"`
}

type tplContextCommon struct {
	versionMapWrapper

	RunType                            string                  `json:"runType" yaml:"runType"`
	ClusterUUID                        string                  `json:"clusterUUID,omitempty" yaml:"clusterUUID,omitempty"`
	ClusterMasterEndpoints             []clusterMasterEndpoint `json:"clusterMasterEndpoints,omitempty" yaml:"clusterMasterEndpoints,omitempty"`
	ClusterMasterKubeAPIEndpoints      []string                `json:"clusterMasterKubeAPIEndpoints,omitempty" yaml:"clusterMasterKubeAPIEndpoints,omitempty"`
	ClusterMasterRPPAddresses          []string                `json:"clusterMasterRPPAddresses,omitempty" yaml:"clusterMasterRPPAddresses,omitempty"`
	ClusterMasterRPPBootstrapAddresses []string                `json:"clusterMasterRPPBootstrapAddresses,omitempty" yaml:"clusterMasterRPPBootstrapAddresses,omitempty"`
	Normal                             normal                  `json:"normal" yaml:"normal"`

	Images   map[string]map[string]string `json:"images" yaml:"images"`
	Registry map[string]interface{}       `json:"registry" yaml:"registry"`

	Proxy                      map[string]interface{} `json:"proxy,omitempty" yaml:"proxy,omitempty"`
	Deckhouse                  deckhouse              `json:"deckhouse" yaml:"deckhouse"`
	PackagesProxy              map[string]interface{} `json:"packagesProxy,omitempty" yaml:"packagesProxy,omitempty"`
	AllowedKubeletFeatureGates []string               `json:"allowedKubeletFeatureGates,omitempty" yaml:"allowedKubeletFeatureGates,omitempty"`
}

type bundleNGContext struct {
	*tplContextCommon

	KubernetesVersion string        `json:"kubernetesVersion" yaml:"kubernetesVersion"`
	CRI               string        `json:"cri" yaml:"cri"`
	NodeGroup         nodeGroup     `json:"nodeGroup" yaml:"nodeGroup"`
	CloudProvider     cloudProvider `json:"cloudProvider,omitempty" yaml:"cloudProvider,omitempty"`

	NodeStatusUpdateFrequency interface{} `json:"nodeStatusUpdateFrequency,omitempty" yaml:"nodeStatusUpdateFrequency,omitempty"`

	NodeUsers []*UserConfiguration `json:"nodeUsers" yaml:"nodeUsers"`
}

type normal struct {
	PodSubnetNodeCIDRPrefix string                  `json:"podSubnetNodeCIDRPrefix" yaml:"podSubnetNodeCIDRPrefix"`
	ClusterDomain           string                  `json:"clusterDomain" yaml:"clusterDomain"`
	ClusterDNSAddress       string                  `json:"clusterDNSAddress" yaml:"clusterDNSAddress"`
	BootstrapTokens         map[string]string       `json:"bootstrapTokens" yaml:"bootstrapTokens"`
	APIServerEndpoints      []string                `json:"apiserverEndpoints,omitempty" yaml:"apiserverEndpoints,omitempty"` // Deprecated
	ClusterMasterEndpoints  []clusterMasterEndpoint `json:"clusterMasterEndpoints" yaml:"clusterMasterEndpoints"`
	APIServerProxyCerts     map[string]interface{}  `json:"apiserverProxyCerts" yaml:"apiserverProxyCerts"`
	KubernetesCA            string                  `json:"kubernetesCA" yaml:"kubernetesCA"`
	ModuleSourcesCA         map[string]string       `json:"moduleSourcesCA" yaml:"moduleSourcesCA"`
}

type clusterMasterEndpoint struct {
	Address                string `json:"address" yaml:"address"`
	KubeAPIPort            int    `json:"kubeApiPort" yaml:"kubeApiPort"`
	RPPServerPort          int    `json:"rppServerPort" yaml:"rppServerPort"`
	RPPBootstrapServerPort int    `json:"rppBootstrapServerPort" yaml:"rppBootstrapServerPort"`
}

type deckhouse struct {
	Channel string `json:"channel" yaml:"channel"`
	Version string `json:"version" yaml:"version"`
	Edition string `json:"edition" yaml:"edition"`
}

// cloudProvider is the registration a cloud-provider module publishes.
type cloudProvider map[string]interface{}

// Type names the directory the provider's bashible steps are loaded from.
func (cp cloudProvider) Type() string {
	pType, _ := cp.providerType()

	return pType
}

func (cp cloudProvider) providerType() (string, error) {
	// absent cloud provider means static nodes
	if len(cp) == 0 {
		return "", nil
	}

	pType, ok := cp["type"].(string)
	if !ok {
		return "", fmt.Errorf("cloudProvider.type is not a string")
	}

	return pType, nil
}

type inputData struct {
	Version                    int                     `json:"version,omitempty" yaml:"version,omitempty"`
	Deckhouse                  deckhouse               `json:"deckhouse" yaml:"deckhouse"`
	PodSubnetNodeCIDRPrefix    string                  `json:"podSubnetNodeCIDRPrefix" yaml:"podSubnetNodeCIDRPrefix"`
	ClusterDomain              string                  `json:"clusterDomain" yaml:"clusterDomain"`
	ClusterDNSAddress          string                  `json:"clusterDNSAddress" yaml:"clusterDNSAddress"`
	ClusterUUID                string                  `json:"clusterUUID,omitempty" yaml:"clusterUUID,omitempty"`
	ClusterMasterEndpoints     []clusterMasterEndpoint `json:"clusterMasterEndpoints,omitempty" yaml:"clusterMasterEndpoints,omitempty"`
	CloudProvider              cloudProvider           `json:"cloudProvider,omitempty" yaml:"cloudProvider,omitempty"` // Deprecated
	CloudProviders             []cloudProvider         `json:"cloudProviders,omitempty" yaml:"cloudProviders,omitempty"`
	Proxy                      map[string]interface{}  `json:"proxy,omitempty" yaml:"proxy,omitempty"`
	BootstrapTokens            map[string]string       `json:"bootstrapTokens,omitempty" yaml:"bootstrapTokens,omitempty"`
	PackagesProxy              map[string]interface{}  `json:"packagesProxy,omitempty" yaml:"packagesProxy,omitempty"`
	APIServerEndpoints         []string                `json:"apiserverEndpoints" yaml:"apiserverEndpoints"`
	APIServerProxyCerts        map[string]interface{}  `json:"apiserverProxyCerts" yaml:"apiserverProxyCerts"`
	KubernetesCA               string                  `json:"kubernetesCA" yaml:"kubernetesCA"`
	AllowedBundles             []string                `json:"allowedBundles" yaml:"allowedBundles"`
	NodeGroups                 []nodeGroup             `json:"nodeGroups" yaml:"nodeGroups"`
	Freq                       interface{}             `json:"NodeStatusUpdateFrequency,omitempty" yaml:"NodeStatusUpdateFrequency,omitempty"`
	AllowedKubeletFeatureGates []string                `json:"allowedKubeletFeatureGates,omitempty" yaml:"allowedKubeletFeatureGates,omitempty"`
}

// getCloudProvider returns the registration a NodeGroup named, or nil when it named none.
//
// A document written before the per-NodeGroup contract carries no version and no per-group type;
// there the single cluster provider is the answer for every group.
func (input inputData) getCloudProvider(pType string) cloudProvider {
	if input.Version < 1 {
		return input.CloudProvider
	}

	if pType == "" {
		return nil
	}

	for i := range input.CloudProviders {
		provider := input.CloudProviders[i]
		if provider.Type() == pType {
			return provider
		}
	}
	return nil
}
