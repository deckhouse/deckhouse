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

package nodeconfig

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"slices"
	"strconv"
	"strings"

	infrav1alpha1 "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"
	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/normalize"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	sigsyaml "sigs.k8s.io/yaml"

	deckhousev1alpha1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1alpha1"
	internalv1alpha1 "github.com/deckhouse/node-controller/api/internal.deckhouse.io/v1alpha1"
	"github.com/deckhouse/node-controller/internal/cloudprovider"
	"github.com/deckhouse/node-controller/internal/common"
	"github.com/deckhouse/node-controller/internal/network"
)

// clusterInputs is everything outside the NodeGroup that a rendered NodeConfig
// needs. It is read once per reconcile pass from the cluster itself: the
// controller has no access to Deckhouse values.
type clusterInputs struct {
	// APIServerEndpoints are the addresses the node-local proxy balances over.
	APIServerEndpoints []string
	// InternalNetworkCIDRs are the subnets the cluster's own traffic runs on.
	// A multi-homed node picks the interface addressed inside one of them; a
	// cluster that never said has none, and every node picks for itself.
	InternalNetworkCIDRs []string
	// BootTimeNTPServers are the servers masters step their clock by at boot, already
	// held to the agent's bounds; none while that synchronization is off (renderNTP).
	BootTimeNTPServers []string
	// KubernetesVersion is the cluster's minor version, e.g. "1.34". kubelet's
	// feature gates depend on it (bashible turns DRA gates on by version), so a
	// node not told the version cannot follow.
	KubernetesVersion string
	// OSImage is the Deckhouse Engine image of this release, pinned by digest. The node
	// compares it with the digest it recorded at install and updates its root
	// when they differ, so a tag here would make every update undecidable.
	OSImage internalv1alpha1.OSImage
	// ClusterDomain and ClusterDNS configure kubelet's DNS.
	ClusterDomain string
	ClusterDNS    string
	// DefaultMaxPods is the pods-per-node ceiling for a group that does not set
	// one, derived from the pod subnet the way bashible derives it. A node that
	// disagrees with the rest of the fleet skews the scheduler for all of it.
	DefaultMaxPods int
	// KubernetesCA is the cluster CA bundle, PEM. kubelet loads it from disk on
	// every start, and on an immutable node that file lives on tmpfs — a config
	// without it leaves the node unable to start kubelet after a reboot.
	KubernetesCA string
	// SysextDigests maps an extension name to the image digest to pull.
	SysextDigests map[string]string
	// NodeletVersion is the OCI "nodelet" version label resolved for the
	// cluster's nodelet image digest (sysext on Engine, package on Mutable).
	// Empty when not resolved yet or absent on an older image.
	NodeletVersion string
	// RegistryPackagesProxyToken authenticates against the packages proxy, raw.
	RegistryPackagesProxyToken []byte
	// Platform is what the platform puts on every node bashible configures, and what
	// its packages claim in the requests' contest (platform.go).
	Platform platformDocument
	// RegistryAgentMode says the registry module has handed containerd's
	// registry.d to its own node agent: containerRuntime.registryOwner says "agent".
	RegistryAgentMode bool
	// Registry is how a node reaches the cluster's registry on its own. Every
	// node gets it: the pulls containerd makes for itself — the control-plane
	// static pods of a bootstrapping master among them — carry no imagePullSecret.
	Registry *internalv1alpha1.Registry
	// RegistryRoutes are the other registries the nodes route on their own, arbitrated
	// once per pass; nodeRegistry decides whether a node gets them.
	RegistryRoutes registryRoutes
	// NodeExtensions are the legacy requests in the order their uniqueness contest
	// ran; used for nodes that do not advertise NodeConfigPatchV1 yet.
	NodeExtensions         []*deckhousev1alpha1.NodeExtensionRequest
	NodeExtensionConflicts map[string]nerConflict
	// RawNERs and RawNGERs are all extension requests read for per-node PatchV1 compilation.
	RawNERs  []deckhousev1alpha1.NodeExtensionRequest
	RawNGERs []deckhousev1alpha1.NodeGroupExtensionRequest
	// NodeStaticPodRequests are the pods the platform asks kubelet to run outside
	// the scheduler, in the order their pod contest ran; like the extension
	// requests that contest is cluster-wide, so it is settled here once per pass
	// rather than once per node. NodeStaticPodRequestsRejected says which objects
	// this controller refused and why.
	NodeStaticPodRequests         []*deckhousev1alpha1.NodeStaticPodRequest
	NodeStaticPodRequestsRejected map[string]nsprRefusal
}

// sourceReader reads cluster state straight from the API server: these
// decisions are followed by writes and the manager's cache is a beat behind.
type sourceReader struct {
	Reader client.Reader
	// rootHash resolves the OS image digest to the root hash of the root inside it,
	// once per image. Nil until the first use, so the zero sourceReader the tests
	// build keeps working.
	rootHash *rootHashResolver
	// nodeletVersion resolves the OCI "nodelet" label for the active nodelet and
	// nodelet-sysext digests, once per digest.
	nodeletVersion *nodeletVersionResolver
}

// readClusterInputs collects the common inputs for immutable nodes. A failed
// read stops the render rather than rolling out a fallback value node by node.
func (s *sourceReader) readClusterInputs(ctx context.Context, kubernetesVersion string) (clusterInputs, error) {
	in := clusterInputs{KubernetesVersion: kubernetesVersion}
	if err := s.readClusterState(ctx, &in); err != nil {
		return in, err
	}
	if err := s.readReleaseImages(ctx, &in); err != nil {
		return in, err
	}
	return in, nil
}

// readClusterState fills in what the cluster decides for every node: where its
// API servers are, its DNS, its CA and its pod density.
func (s *sourceReader) readClusterState(ctx context.Context, in *clusterInputs) error {
	endpoints, err := s.readAPIServerEndpoints(ctx)
	if err != nil {
		return err
	}
	if len(endpoints) == 0 {
		return errors.New("no API server endpoints discovered")
	}
	in.APIServerEndpoints = endpoints

	config, err := s.readClusterConfiguration(ctx)
	if err != nil {
		return err
	}
	in.ClusterDomain = cmp.Or(config.ClusterDomain, network.DefaultClusterDomain)
	in.DefaultMaxPods = defaultMaxPodsFor(config.PodSubnetNodeCIDRPrefix)

	dns, err := s.readClusterDNS(ctx)
	if err != nil {
		return err
	}
	in.ClusterDNS = dns

	in.KubernetesCA, err = s.readClusterCA(ctx)
	if err != nil {
		return err
	}

	in.InternalNetworkCIDRs, err = s.readInternalNetworkCIDRs(ctx)
	return err
}

// readBootTimeNTPServers returns the NTP servers of the boot-time clock step; none without
// the ConfigMap. Names past the agent's schema are dropped, since it refuses a document whole.
func (s *sourceReader) readBootTimeNTPServers(ctx context.Context) ([]string, error) {
	cm := &corev1.ConfigMap{}
	err := s.Reader.Get(ctx, types.NamespacedName{Namespace: cloudInstanceManagerNS, Name: bootTimeSyncConfigMapName}, cm)
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s/%s: %w", cloudInstanceManagerNS, bootTimeSyncConfigMapName, err)
	}
	raw, ok := cm.Data[bootTimeSyncServersKey]
	if !ok {
		return nil, nil
	}

	var published []string
	if err := json.Unmarshal([]byte(raw), &published); err != nil {
		return nil, fmt.Errorf("parse %s in %s/%s: %w", bootTimeSyncServersKey, cloudInstanceManagerNS, bootTimeSyncConfigMapName, err)
	}

	var servers []string

	for _, server := range published {
		if len(servers) == maxNTPServers {
			break
		}
		if server == "" || len(server) > maxNTPServerLength {
			continue
		}
		servers = append(servers, server)
	}
	return servers, nil
}

// readInternalNetworkCIDRs returns the subnets the cluster's own traffic runs
// on: the static configuration's list first, then the provider's single subnet.
// A cluster carries one of the two secrets, so a missing one is an empty answer.
func (s *sourceReader) readInternalNetworkCIDRs(ctx context.Context) ([]string, error) {
	static, err := s.readConfigurationSecret(ctx, kubeSystemNS, staticConfigSecretName, staticConfigKey)
	if err != nil {
		return nil, err
	}
	cidrs, _, err := unstructured.NestedStringSlice(static, "internalNetworkCIDRs")
	if err != nil {
		return nil, fmt.Errorf("read the internal networks of %s/%s: %w", kubeSystemNS, staticConfigSecretName, err)
	}

	providerCIDR, moduleConfigSelected, err := s.infraProviderNetworkCIDR(ctx)
	if err != nil {
		return nil, err
	}

	if moduleConfigSelected {
		if providerCIDR == "" {
			return cidrs, nil
		}

		return append(cidrs, providerCIDR), nil
	}

	provider, err := s.readConfigurationSecret(ctx, kubeSystemNS, providerConfigSecretName, providerConfigKey)
	if err != nil {
		return nil, err
	}
	cidr, err := providerInternalNetworkCIDR(provider)
	if err != nil {
		return nil, err
	}
	if cidr == "" {
		return cidrs, nil
	}
	return append(cidrs, cidr), nil
}

func (s *sourceReader) infraProviderNetworkCIDR(ctx context.Context) (string, bool, error) {
	providers := &unstructured.UnstructuredList{}
	providers.SetGroupVersionKind(schema.GroupVersionKind{Group: "deckhouse.io", Version: "v1alpha1", Kind: "InfraProviderList"})

	if err := s.Reader.List(ctx, providers); err != nil {
		if apimeta.IsNoMatchError(err) || runtime.IsNotRegisteredError(err) {
			return "", false, nil
		}

		return "", false, fmt.Errorf("list InfraProviders: %w", err)
	}

	if len(providers.Items) == 0 {
		return "", false, nil
	}

	incumbent := 0

	for i := 1; i < len(providers.Items); i++ {
		candidateTime := providers.Items[i].GetCreationTimestamp()

		incumbentTime := providers.Items[incumbent].GetCreationTimestamp()
		if candidateTime.Before(&incumbentTime) ||
			(candidateTime.Equal(&incumbentTime) && providers.Items[i].GetName() < providers.Items[incumbent].GetName()) {
			incumbent = i
		}
	}

	providerDocument := &infrav1alpha1.InfraProvider{}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(providers.Items[incumbent].Object, providerDocument); err != nil {
		return "", false, fmt.Errorf("decode InfraProvider: %w", err)
	}

	condition := apimeta.FindStatusCondition(providerDocument.Status.Conditions, infrav1alpha1.ConditionAccepted)
	if condition == nil {
		return "", false, nil
	}

	if condition.Status == metav1.ConditionFalse && condition.ObservedGeneration == providerDocument.Generation &&
		condition.Reason == "ModuleDowngraded" {
		return "", false, nil
	}

	if condition.Status != metav1.ConditionTrue || condition.ObservedGeneration != providerDocument.Generation {
		return "", false, fmt.Errorf("InfraProvider %s is not Accepted at its current generation", providerDocument.Name)
	}

	provider, _, err := normalize.NormalizeForRuntime(providerDocument)
	if err != nil {
		return "", false, fmt.Errorf("normalize InfraProvider: %w", err)
	}

	ref := provider.Spec.Machines.ParametersRef
	if ref == nil {
		return "", false, fmt.Errorf("InfraProvider %s has no parametersRef", provider.Name)
	}

	parameters, err := (cloudprovider.SecretReader{Reader: s.Reader}).GetProviderSecret(ctx, provider.Name, ref.Namespace, ref.Name)
	if err != nil {
		return "", false, err
	}

	if string(parameters.Data[infrav1alpha1.SecretKeyConfigSource]) != "moduleConfig" {
		return "", false, nil
	}

	if provider.Spec.Configuration == nil || provider.Spec.Configuration.ModuleConfig == nil || provider.Spec.Cluster == nil {
		return "", false, fmt.Errorf("InfraProvider %s selects moduleConfig without its ModuleConfig or cluster contract", provider.Name)
	}

	moduleConfigName := provider.Spec.Configuration.ModuleConfig.Name
	moduleConfig := &unstructured.Unstructured{}
	moduleConfig.SetGroupVersionKind(network.ModuleConfigGVK())

	if err := s.Reader.Get(ctx, types.NamespacedName{Name: moduleConfigName}, moduleConfig); err != nil {
		return "", false, fmt.Errorf("read provider ModuleConfig %s: %w", moduleConfigName, err)
	}

	enabled, _, err := unstructured.NestedBool(moduleConfig.Object, "spec", "enabled")
	if err != nil {
		return "", false, fmt.Errorf("read provider ModuleConfig %s enabled: %w", moduleConfigName, err)
	}

	if !enabled {
		return "", false, fmt.Errorf("provider ModuleConfig %s is not enabled", moduleConfigName)
	}

	root, found, err := unstructured.NestedMap(moduleConfig.Object, "spec", "settings", "nodes", "parameters")
	if err != nil {
		return "", false, fmt.Errorf("read provider ModuleConfig %s node parameters: %w", moduleConfigName, err)
	}

	if !found {
		return "", true, nil
	}

	field := provider.Spec.Cluster.NodeNetwork
	if field.Section == infrav1alpha1.SectionLayout {
		layout, _, err := unstructured.NestedString(moduleConfig.Object, "spec", "settings", "layout")
		if err != nil {
			return "", false, fmt.Errorf("read provider ModuleConfig %s layout: %w", moduleConfigName, err)
		}

		section := normalize.LayoutSectionKey(layout)
		if section == "" {
			return "", true, nil
		}

		layoutParameters, found, err := unstructured.NestedMap(root, section)
		if err != nil {
			return "", false, fmt.Errorf("read provider ModuleConfig %s layout %s: %w", moduleConfigName, section, err)
		}

		if !found {
			return "", true, nil
		}

		root = layoutParameters
	}

	if field.Field == "" {
		return "", true, nil
	}

	cidr, found, err := unstructured.NestedString(root, strings.Split(field.Field, ".")...)
	if err != nil {
		return "", false, fmt.Errorf("read provider ModuleConfig %s field %s: %w", moduleConfigName, field.Field, err)
	}

	if !found {
		return "", true, nil
	}

	return cidr, true, nil
}

// readConfigurationSecret returns one of the cluster's configuration documents
// as a plain map. An absent secret is the other kind of cluster and yields
// nothing; a document that cannot be parsed stops the pass, as every read here does.
func (s *sourceReader) readConfigurationSecret(ctx context.Context, namespace, name, key string) (map[string]any, error) {
	secret := &corev1.Secret{}
	err := s.Reader.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, secret)
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s/%s: %w", namespace, name, err)
	}
	raw, ok := secret.Data[key]
	if !ok {
		return nil, nil
	}
	var config map[string]any
	if err := sigsyaml.Unmarshal(raw, &config); err != nil {
		return nil, fmt.Errorf("parse %s of %s/%s: %w", key, namespace, name, err)
	}
	return config, nil
}

// providerNetworkCIDRPaths maps a provider ClusterConfiguration kind to where it
// keeps the subnet its nodes are addressed in, first match wins. Mirrors their
// candi/openapi/cluster_configuration.yaml schemas and dhctl/pkg/immutable/network_cidrs.go.
var providerNetworkCIDRPaths = map[string][][]string{
	"AWSClusterConfiguration":         {{"nodeNetworkCIDR"}},
	"AzureClusterConfiguration":       {{"subnetCIDR"}},
	"DynamixClusterConfiguration":     {{"nodeNetworkCIDR"}},
	"GCPClusterConfiguration":         {{"subnetworkCIDR"}},
	"HuaweiCloudClusterConfiguration": {{"standard", "internalNetworkCIDR"}, {"vpcPeering", "internalNetworkCIDR"}},
	"OpenStackClusterConfiguration":   {{"standard", "internalNetworkCIDR"}, {"standardWithNoRouter", "internalNetworkCIDR"}},
	"VCDClusterConfiguration":         {{"internalNetworkCIDR"}},
	"VsphereClusterConfiguration":     {{"internalNetworkCIDR"}},
	"YandexClusterConfiguration":      {{"nodeNetworkCIDR"}},
}

// providerInternalNetworkCIDR picks the node subnet out of a provider cluster
// configuration, read unstructured: typing ten providers here would be ten
// schemas to keep in step for one string each.
func providerInternalNetworkCIDR(config map[string]any) (string, error) {
	kind, _, err := unstructured.NestedString(config, "kind")
	if err != nil {
		return "", fmt.Errorf("read the kind of %s/%s: %w", kubeSystemNS, providerConfigSecretName, err)
	}
	for _, path := range providerNetworkCIDRPaths[kind] {
		cidr, found, err := unstructured.NestedString(config, path...)
		if err != nil {
			return "", fmt.Errorf("read %s.%s of %s: %w", kind, strings.Join(path, "."), providerConfigSecretName, err)
		}
		if found && cidr != "" {
			return cidr, nil
		}
	}
	return "", nil
}

// readReleaseImages fills in what the release ships and how a node reaches it.
func (s *sourceReader) readReleaseImages(ctx context.Context, in *clusterInputs) error {
	// One read for the system extensions and the OS image: they come out of the
	// same ConfigMap, and reading it twice pays twice.
	images, err := s.readImagesDigests(ctx)
	if err != nil {
		return err
	}

	in.SysextDigests, err = sysextDigests(images, in.KubernetesVersion)
	if err != nil {
		return err
	}
	in.NodeletVersion = s.nodeletVersions().known(in.SysextDigests[nodeletExtension])

	in.RegistryPackagesProxyToken, err = s.readPackagesProxyToken(ctx)
	if err != nil {
		return err
	}

	// imagesRepo is the root hash resolver's; the render takes the registry only.
	in.Registry, _, err = s.readRegistry(ctx)
	if err != nil {
		return err
	}
	in.RegistryRoutes, err = s.readRegistryRoutes(ctx, in.Registry)
	if err != nil {
		return err
	}

	// The OS image is delivered by the external engine module and upgraded via
	// NodeOperation (UpgradeEngine). When images_digests.json still carries a
	// legacy nodeManager.engine entry, keep populating spec.osImage; otherwise
	// leave it empty so NodeSpec omits spec.osImage.
	if osImage, err := digestAt(images, nodeManagerDigestsKey, osImageName); err == nil && osImage != "" {
		in.OSImage = internalv1alpha1.OSImage{
			Digest:   osImage,
			RootHash: s.rootHashes().known(osImage),
		}
	}

	in.RegistryAgentMode, err = s.readRegistryAgentMode(ctx)
	if err != nil {
		return err
	}

	ners, err := s.readNodeExtensionRequests(ctx)
	if err != nil {
		return err
	}
	in.RawNERs = ners
	// The platform's packages contend with Packages alone, which an Engine node never takes.
	in.NodeExtensions, in.NodeExtensionConflicts = settleNERs(ners, nil)

	ngers, err := s.readNodeGroupExtensionRequests(ctx)
	if err != nil {
		return err
	}
	in.RawNGERs = ngers

	nsprs, err := s.readNodeStaticPodRequests(ctx)
	if err != nil {
		return err
	}
	in.NodeStaticPodRequests = orderedNSPRs(nsprs)
	in.NodeStaticPodRequestsRejected, _ = rejectedNSPRs(in.NodeStaticPodRequests)

	return nil
}

// rootHashes is the resolver, built on first use so that a sourceReader assembled
// by hand — which is every test — needs no wiring to stay valid.
func (s *sourceReader) rootHashes() *rootHashResolver {
	if s.rootHash == nil {
		s.rootHash = newRootHashResolver()
	}
	return s.rootHash
}

// nodeletVersions is the OCI version label resolver, built on first use so a
// zero sourceReader in tests keeps working without Setup.
func (s *sourceReader) nodeletVersions() *nodeletVersionResolver {
	if s.nodeletVersion == nil {
		s.nodeletVersion = newNodeletVersionResolver()
	}
	return s.nodeletVersion
}

// readRegistry describes the cluster's registry: the spec a node needs to reach
// it, and the repository every image of the release lives in.
//
// The registry module's configuration comes first, and the secret is what is left
// without one. On a cluster whose pull path that module manages, the secret names
// the in-cluster registry with no account, because on a node that address is the
// agent and the agent asks for none — but the resolver here dials from the pod
// network, and a node this controller describes is told the registry before any
// agent of its own runs.
func (s *sourceReader) readRegistry(ctx context.Context) (*internalv1alpha1.Registry, string, error) {
	if registry, imagesRepo, found, err := s.readRegistryUpstream(ctx); err != nil || found {
		return registry, imagesRepo, err
	}

	secret := &corev1.Secret{}
	if err := s.Reader.Get(ctx, types.NamespacedName{Namespace: d8SystemNS, Name: deckhouseRegistrySecret}, secret); err != nil {
		return nil, "", fmt.Errorf("read the registry configuration from %s/%s: %w", d8SystemNS, deckhouseRegistrySecret, err)
	}

	address := string(secret.Data[registryAddressKey])
	if address == "" {
		return nil, "", fmt.Errorf("secret %s/%s carries no %q", d8SystemNS, deckhouseRegistrySecret, registryAddressKey)
	}

	auth, err := registryAuth(secret.Data[registryDockerConfigKey], address)
	if err != nil {
		return nil, "", fmt.Errorf("read the registry credentials from %s/%s: %w", d8SystemNS, deckhouseRegistrySecret, err)
	}

	registry := &internalv1alpha1.Registry{
		Address:  address,
		Path:     string(secret.Data[registryPathKey]),
		Scheme:   strings.ToUpper(string(secret.Data[registrySchemeKey])),
		CABundle: string(secret.Data[registryCAKey]),
		Auth:     auth,
	}

	imagesRepo := string(secret.Data[registryImagesKey])
	if imagesRepo == "" {
		imagesRepo = address + registry.Path
	}
	return registry, imagesRepo, nil
}

// readRegistryUpstream is the upstream the registry module fetches from, as its
// resolved configuration names it. found is false, with no error, wherever that
// object cannot answer: no such kind in the cluster, no object, a role that does
// not allow reading it yet, or no upstream at all — which is what an air-gapped
// cluster is, and there the in-cluster registry is the only one there is.
func (s *sourceReader) readRegistryUpstream(ctx context.Context) (*internalv1alpha1.Registry, string, bool, error) {
	config := &unstructured.Unstructured{}
	config.SetAPIVersion(registryConfigAPIVersion)
	config.SetKind(registryConfigKind)
	err := s.Reader.Get(ctx, types.NamespacedName{Name: registryConfigName}, config)
	switch {
	case apierrors.IsNotFound(err), apierrors.IsForbidden(err), apimeta.IsNoMatchError(err), runtime.IsNotRegisteredError(err):
		return nil, "", false, nil
	case err != nil:
		return nil, "", false, fmt.Errorf("read the registry configuration %s: %w", registryConfigName, err)
	}

	upstream, _, err := unstructured.NestedMap(config.Object, "spec", "primary", "upstream")
	if err != nil {
		return nil, "", false, fmt.Errorf("read the upstream from %s %s: %w", registryConfigKind, registryConfigName, err)
	}
	host, _ := upstream["host"].(string)
	if host == "" {
		return nil, "", false, nil
	}

	registry := &internalv1alpha1.Registry{Address: host, Scheme: "HTTPS"}
	registry.Path, _ = upstream["path"].(string)
	registry.CABundle, _ = upstream["ca"].(string)
	if scheme, _ := upstream["scheme"].(string); scheme != "" {
		registry.Scheme = strings.ToUpper(scheme)
	}

	auth, err := upstreamAuth(upstream)
	if err != nil {
		return nil, "", false, fmt.Errorf("read the upstream credentials from %s %s: %w", registryConfigKind, registryConfigName, err)
	}
	registry.Auth = auth
	return registry, host + registry.Path, true, nil
}

// upstreamAuth is the raw "user:password" of the registry module's upstream: given as
// a pair, or pre-encoded the way a docker config's auth field carries it.
func upstreamAuth(upstream map[string]any) ([]byte, error) {
	auth, ok := upstream["auth"].(map[string]any)
	if !ok {
		return nil, nil
	}
	username, _ := auth["username"].(string)
	password, _ := auth["password"].(string)
	encoded, _ := auth["auth"].(string)
	if password == sensitiveDataOmitted || encoded == sensitiveDataOmitted {
		return nil, fmt.Errorf("registry credentials are masked: grant node-controller permission to read the registryconfigs/sensitive subresource")
	}
	if username != "" || password != "" {
		return []byte(username + ":" + password), nil
	}
	return decodeDockerAuth(encoded)
}

// registryAuth pulls one registry's raw "user:password" out of a docker config. No
// credentials is fine (anonymous pull), but an unparsable config is an error —
// treating it as anonymous fails against a private registry with no cause shown.
func registryAuth(dockerConfig []byte, address string) ([]byte, error) {
	if len(dockerConfig) == 0 {
		return nil, nil
	}
	var config struct {
		Auths map[string]struct {
			Auth string `json:"auth"`
		} `json:"auths"`
	}
	if err := json.Unmarshal(dockerConfig, &config); err != nil {
		return nil, fmt.Errorf("parse %s: %w", registryDockerConfigKey, err)
	}
	return decodeDockerAuth(config.Auths[address].Auth)
}

// decodeDockerAuth turns the base64 auth field of a docker config into the raw
// "user:password" NodeConfig carries; empty stays empty.
func decodeDockerAuth(encoded string) ([]byte, error) {
	if encoded == "" {
		return nil, nil
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("decode the registry credentials: %w", err)
	}
	return raw, nil
}

// readRegistryAgentMode reports whether the registry module has handed
// containerd's registry.d to its node agent. The signal is the "agent" key of
// the configuration that module already writes for bashible — the same key that
// silences the bashible step which would otherwise write per-registry
// directories there, so both kinds of node follow one decision.
//
// A cluster with no such secret, or one whose configuration has no agent key, is
// simply a cluster where nodelet owns the directory: that is the answer, not a
// failure. A document that does not parse is a failure, like every read here.
func (s *sourceReader) readRegistryAgentMode(ctx context.Context) (bool, error) {
	config, err := s.readConfigurationSecret(ctx, d8SystemNS, registryBashibleConfigSecret, registryBashibleConfigKey)
	if err != nil {
		return false, err
	}
	return config[registryBashibleAgentKey] != nil, nil
}

// digestAt returns one image's digest out of the release's digest map. Absent
// means the release did not build it, and rendering stops rather than guessing:
// a node told a wrong image can neither be installed nor updated.
func digestAt(all map[string]map[string]string, group, name string) (string, error) {
	digest := all[group][name]
	if digest == "" {
		return "", fmt.Errorf("no %s/%s digest in %s", group, name, imagesDigestsKey)
	}
	return digest, nil
}

// readNodeExtensionRequests lists the extension requests; an empty list is fine.
// Read live, while the status pass lists from the cache: the two halves settle the
// contest alike eventually, and a newer object costs one more pass.
func (s *sourceReader) readNodeExtensionRequests(ctx context.Context) ([]deckhousev1alpha1.NodeExtensionRequest, error) {
	list := &deckhousev1alpha1.NodeExtensionRequestList{}
	if err := s.Reader.List(ctx, list); err != nil {
		return nil, fmt.Errorf("list node extension requests: %w", err)
	}
	return list.Items, nil
}

// readNodeGroupExtensionRequests lists all group-level extension patch requests.
func (s *sourceReader) readNodeGroupExtensionRequests(ctx context.Context) ([]deckhousev1alpha1.NodeGroupExtensionRequest, error) {
	list := &deckhousev1alpha1.NodeGroupExtensionRequestList{}
	if err := s.Reader.List(ctx, list); err != nil {
		return nil, fmt.Errorf("list node group extension requests: %w", err)
	}
	return list.Items, nil
}

// readNodeStaticPodRequests lists the static pods the platform publishes; an
// empty list is fine. Read live, while the status pass lists from the cache: the
// two halves are eventually consistent, and a newer object costs one more pass.
func (s *sourceReader) readNodeStaticPodRequests(ctx context.Context) ([]deckhousev1alpha1.NodeStaticPodRequest, error) {
	list := &deckhousev1alpha1.NodeStaticPodRequestList{}
	if err := s.Reader.List(ctx, list); err != nil {
		return nil, fmt.Errorf("list node static pod requests: %w", err)
	}
	return list.Items, nil
}

// readClusterCA returns the cluster CA bundle, PEM. It comes from the ConfigMap
// Kubernetes publishes for every ServiceAccount, so there is nothing
// module-specific to keep in sync.
func (s *sourceReader) readClusterCA(ctx context.Context) (string, error) {
	cm := &corev1.ConfigMap{}
	if err := s.Reader.Get(ctx, types.NamespacedName{Namespace: kubeSystemNS, Name: clusterCAConfigMap}, cm); err != nil {
		return "", fmt.Errorf("read the cluster CA from %s/%s: %w", kubeSystemNS, clusterCAConfigMap, err)
	}
	ca := cm.Data[clusterCAKey]
	if ca == "" {
		return "", fmt.Errorf("configmap %s/%s carries no %s", kubeSystemNS, clusterCAConfigMap, clusterCAKey)
	}
	return ca, nil
}

// readAPIServerEndpoints merges control-plane pod IPs with the kubernetes
// EndpointSlice. Deliberately readiness-blind: these land in every node's spec,
// and restart churn would re-render the fleet. Terminating pods are dropped.
func (s *sourceReader) readAPIServerEndpoints(ctx context.Context) ([]string, error) {
	set := make(map[string]struct{})

	pods := &corev1.PodList{}
	if err := s.Reader.List(ctx, pods,
		client.InNamespace(kubeSystemNS),
		client.MatchingLabels(common.APIServerPodLabels),
	); err != nil {
		return nil, fmt.Errorf("list kube-apiserver pods: %w", err)
	}
	for i := range pods.Items {
		pod := &pods.Items[i]
		if pod.DeletionTimestamp != nil || pod.Status.PodIP == "" {
			continue
		}
		set["https://"+net.JoinHostPort(pod.Status.PodIP, strconv.Itoa(apiserverPort))] = struct{}{}
	}

	slice := &discoveryv1.EndpointSlice{}
	if err := s.Reader.Get(ctx, types.NamespacedName{Namespace: apiServerEndpointSliceNS, Name: apiServerEndpointSliceName}, slice); err != nil {
		return nil, fmt.Errorf("read the %s/%s EndpointSlice: %w", apiServerEndpointSliceNS, apiServerEndpointSliceName, err)
	}
	var ports []int32
	for _, port := range slice.Ports {
		if port.Name == nil || *port.Name != apiServerPortName {
			continue
		}
		if port.Port == nil {
			continue
		}
		ports = append(ports, *port.Port)
	}
	for _, endpoint := range slice.Endpoints {
		for _, addr := range endpoint.Addresses {
			for _, port := range ports {
				set["https://"+net.JoinHostPort(addr, strconv.Itoa(int(port)))] = struct{}{}
			}
		}
	}

	return slices.Sorted(maps.Keys(set)), nil
}

// readClusterDNS returns the in-cluster DNS service address. Finding none is an
// error, not an empty answer: a pass that saw no DNS service would publish a
// DNS-less config to every immutable node and roll it out as a change.
func (s *sourceReader) readClusterDNS(ctx context.Context) (string, error) {
	list := &corev1.ServiceList{}
	if err := s.Reader.List(ctx, list, client.InNamespace(kubeSystemNS)); err != nil {
		return "", fmt.Errorf("list the DNS services in %s: %w", kubeSystemNS, err)
	}

	dns := ""
	chosen := ""
	for i := range list.Items {
		svc := &list.Items[i]
		app := svc.Labels[dnsAppLabel]
		if app != "kube-dns" && app != "coredns" {
			continue
		}
		ip := svc.Spec.ClusterIP
		if ip == "" || ip == corev1.ClusterIPNone {
			continue
		}
		if svc.Name == kubeDNSServiceName {
			return ip, nil
		}
		// Whichever candidate the list happened to end on used to win, so two
		// DNS services meant a cluster DNS address that changed on its own. The
		// first name in order is an arbitrary choice, but the same one every pass.
		if chosen == "" || svc.Name < chosen {
			chosen, dns = svc.Name, ip
		}
	}
	if dns == "" {
		return "", fmt.Errorf("no DNS service with %s in (kube-dns, coredns) and a cluster IP in %s", dnsAppLabel, kubeSystemNS)
	}
	return dns, nil
}

// clusterConfiguration is the part of the cluster's own configuration a node
// config is rendered from.
type clusterConfiguration struct {
	ClusterDomain string `json:"clusterDomain"`
	// PodSubnetNodeCIDRPrefix is how much of the pod subnet each node gets, and
	// so how many pods can fit on one. ClusterConfiguration writes it as a
	// string, and dhctl's rendered copy as a number, so it is read as either.
	PodSubnetNodeCIDRPrefix intstr.IntOrString `json:"podSubnetNodeCIDRPrefix"`
}

// readClusterConfiguration reads the cluster configuration secret. A failure is
// reported rather than replaced by defaults: quietly rendering defaults would
// reconfigure every node of every immutable group.
func (s *sourceReader) readClusterConfiguration(ctx context.Context) (clusterConfiguration, error) {
	secret := &corev1.Secret{}
	if err := s.Reader.Get(ctx, types.NamespacedName{Namespace: kubeSystemNS, Name: clusterConfigSecretName}, secret); err != nil {
		return clusterConfiguration{}, fmt.Errorf("read the cluster configuration from %s/%s: %w", kubeSystemNS, clusterConfigSecretName, err)
	}
	raw, ok := secret.Data[clusterConfigKey]
	if !ok {
		return clusterConfiguration{}, fmt.Errorf("secret %s/%s carries no %q", kubeSystemNS, clusterConfigSecretName, clusterConfigKey)
	}
	var config clusterConfiguration
	if err := sigsyaml.Unmarshal(raw, &config); err != nil {
		return clusterConfiguration{}, fmt.Errorf("parse %s/%s: %w", kubeSystemNS, clusterConfigSecretName, err)
	}

	// TODO: Remove when cluster-configuration is removed and use only ModuleConfig
	// ModuleConfig wins when set (see package network). Read fail-closed like the rest of this
	// function: a silently unresolved override would render a wrong DefaultMaxPods for every
	// immutable node.
	mcNetwork, err := network.FromModuleConfig(ctx, s.Reader)
	if err != nil {
		return clusterConfiguration{}, fmt.Errorf("resolve network settings: %w", err)
	}
	if mcNetwork.PodSubnetNodeCIDRPrefix != "" {
		config.PodSubnetNodeCIDRPrefix = intstr.FromString(mcNetwork.PodSubnetNodeCIDRPrefix)
	}
	config.ClusterDomain = cmp.Or(mcNetwork.ClusterDomain, config.ClusterDomain)

	return config, nil
}

// defaultMaxPodsFor derives the default pods-per-node from the pod subnet, as
// bashible does (candi/bashible/common-steps/all/064_configure_kubelet.sh.tpl) —
// no scheduler skew between node kinds; dhctl mirrors it (pkg/immutable/nodeconfig.go).
func defaultMaxPodsFor(prefix intstr.IntOrString) int {
	byPrefix := map[int]int{24: 120, 23: 250, 22: 500, 21: 1000}
	steps := slices.Sorted(maps.Keys(byPrefix))
	bits := prefix.IntValue()
	if bits == 0 {
		bits = defaultPodSubnetNodeCIDRPrefix
	}
	// A prefix outside the ladder takes the nearest step, as the template does.
	return byPrefix[min(max(bits, steps[0]), steps[len(steps)-1])]
}

// readImagesDigests returns the digest of every image the release ships, keyed
// by group and then by image name. The group is a key in this map, not a path
// segment: every Deckhouse image lives in one repository, addressed by digest.
func (s *sourceReader) readImagesDigests(ctx context.Context) (map[string]map[string]string, error) {
	cm := &corev1.ConfigMap{}
	if err := s.Reader.Get(ctx, types.NamespacedName{Namespace: cloudInstanceManagerNS, Name: imagesDigestsConfigMapName}, cm); err != nil {
		return nil, fmt.Errorf("read image digests: %w", err)
	}

	raw, ok := cm.Data[imagesDigestsKey]
	if !ok {
		return nil, fmt.Errorf("configmap %s/%s has no %q key", cloudInstanceManagerNS, imagesDigestsConfigMapName, imagesDigestsKey)
	}

	var all map[string]map[string]string
	if err := json.Unmarshal([]byte(raw), &all); err != nil {
		return nil, fmt.Errorf("parse image digests: %w", err)
	}
	return all, nil
}

// sysextDigests picks the system extension digests for this release: one
// containerd, one CNI, the agent and the guest agent, and the kubelet matching
// the group's Kubernetes version. The digests live in the same ConfigMap
// bashible-apiserver reads.
func sysextDigests(all map[string]map[string]string, kubernetesVersion string) (map[string]string, error) {
	packages := all[registryPackagesDigestsKey]
	if len(packages) == 0 {
		return nil, fmt.Errorf("no %q digests in %s", registryPackagesDigestsKey, imagesDigestsKey)
	}

	// The image names carry the version with the separators stripped:
	// containerdSysext2, kubernetesCniSysext162, kubeletSysext135. Neither of
	// these two follows the Kubernetes version, so neither is looked up by it.
	imagePrefixes := map[string]string{
		containerdExtension: "containerdSysext",
		cniExtension:        "kubernetesCniSysext",
	}
	digests := make(map[string]string, len(imagePrefixes)+3)
	for _, name := range slices.Sorted(maps.Keys(imagePrefixes)) {
		digest, err := soleDigest(packages, imagePrefixes[name])
		if err != nil {
			return nil, err
		}
		if digest == "" {
			return nil, fmt.Errorf("no %s system extension digest in %s", name, imagesDigestsKey)
		}
		digests[name] = digest
	}

	// Read by exact key: these two images have no version in their names, so the
	// numeric tail soleDigest looks for is absent by construction.
	for name, image := range map[string]string{
		nodeletExtension:    nodeletSysextImage,
		guestAgentExtension: guestAgentSysextImage,
	} {
		digest := packages[image]
		if digest == "" {
			return nil, fmt.Errorf("no %s system extension digest in %s", name, imagesDigestsKey)
		}
		digests[name] = digest
	}

	kubelet := pickKubeletDigest(packages, kubernetesVersion)
	if kubelet == "" {
		return nil, fmt.Errorf("no %s system extension digest for Kubernetes %s", kubeletExtension, kubernetesVersion)
	}
	digests[kubeletExtension] = kubelet

	return digests, nil
}

// versionedImages returns the images named the prefix followed by a version, as
// image name to version. Everything after the prefix is the version, so a
// non-numeric tail is another image whose name merely starts the same way.
// Mirrors dhctl/pkg/immutable/digests.go:87.
func versionedImages(packages map[string]string, prefix string) map[string]int {
	found := map[string]int{}
	for name := range packages {
		suffix, ok := strings.CutPrefix(name, prefix)
		if !ok {
			continue
		}
		version, err := strconv.Atoi(suffix)
		if err != nil {
			continue
		}
		found[name] = version
	}
	return found
}

// soleDigest returns the digest of the one image with the given prefix. It picks
// no newest because none can be told: "kubernetesCniSysext1610" is ambiguous.
// Several is a build defect, reported. Mirrors dhctl/pkg/immutable/digests.go:106.
func soleDigest(packages map[string]string, prefix string) (string, error) {
	found := slices.Sorted(maps.Keys(versionedImages(packages, prefix)))
	switch len(found) {
	case 0:
		return "", nil
	case 1:
		return packages[found[0]], nil
	default:
		return "", fmt.Errorf("the release carries %d %q system extensions (%s): their names do not say which one is newer",
			len(found), prefix, strings.Join(found, ", "))
	}
}

// pickKubeletDigest returns the kubelet extension serving a Kubernetes minor.
// Current releases name it by minor alone. Patch-suffixed names from older
// releases remain a fallback while an upgrade is in flight; the newest patch
// wins, compared numerically rather than lexicographically.
// Mirrors dhctl/pkg/immutable/digests.go.
func pickKubeletDigest(packages map[string]string, kubernetesVersion string) string {
	minor := strings.ReplaceAll(kubernetesVersion, ".", "")
	if minor == "" {
		return ""
	}
	prefix := "kubeletSysext" + minor
	if digest := packages[prefix]; digest != "" {
		return digest
	}
	best, bestPatch := "", -1
	for name, patch := range versionedImages(packages, prefix) {
		if patch > bestPatch {
			best, bestPatch = packages[name], patch
		}
	}
	return best
}

// readPackagesProxyToken returns the raw token the node presents to the registry
// packages proxy; the NodeConfig field encodes it on the wire.
func (s *sourceReader) readPackagesProxyToken(ctx context.Context) ([]byte, error) {
	secret := &corev1.Secret{}
	if err := s.Reader.Get(ctx, types.NamespacedName{Namespace: cloudInstanceManagerNS, Name: registryPackagesProxyTokenSecret}, secret); err != nil {
		return nil, fmt.Errorf("read registry packages proxy token: %w", err)
	}
	token, ok := secret.Data[registryPackagesProxyTokenKey]
	if !ok || len(token) == 0 {
		return nil, fmt.Errorf("secret %s/%s has no %q key", cloudInstanceManagerNS, registryPackagesProxyTokenSecret, registryPackagesProxyTokenKey)
	}
	return token, nil
}
