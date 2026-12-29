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

package immutable

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	constant "github.com/deckhouse/deckhouse/go_lib/registry/const"

	"github.com/deckhouse/deckhouse/dhctl/pkg/config"
	"github.com/deckhouse/deckhouse/dhctl/pkg/config/registry"
	"github.com/deckhouse/deckhouse/dhctl/pkg/immutable/immutabletest"
)

// testMetaConfig and testCandiDir hold the package's own tests to the fixtures
// in immutabletest, which the bootstrap steps outside this package share.
var (
	testMetaConfig = immutabletest.MetaConfig
	testCandiDir   = immutabletest.CandiDir
)

// maxPods must match what bashible computes for every other node
// (candi/bashible/common-steps/all/064_configure_kubelet.sh.tpl) — the scheduler
// believes it — including the prefixes outside the ladder's own range.
func TestNodeConfigMaxPodsFollowsThePodSubnet(t *testing.T) {
	tests := []struct {
		prefix  string
		expect  int
		comment string
	}{
		{prefix: "26", expect: 120},
		{prefix: "24", expect: 120},
		{prefix: "23", expect: 250},
		{prefix: "22", expect: 500},
		{prefix: "21", expect: 1000, comment: "bashible computes 1000 here, and so does every other node in the cluster"},
		{prefix: "16", expect: 1000, comment: "below the ladder bashible stays on its bottom step"},
		{prefix: "", expect: 120, comment: "bashible defaults the prefix to 24"},
	}

	for _, tt := range tests {
		t.Run("prefix "+tt.prefix, func(t *testing.T) {
			metaConfig := testMetaConfig(t)
			if tt.prefix == "" {
				delete(metaConfig.ClusterConfig, "podSubnetNodeCIDRPrefix")
			} else {
				metaConfig.ClusterConfig["podSubnetNodeCIDRPrefix"] = json.RawMessage(`"` + tt.prefix + `"`)
			}

			nodeConfig, err := buildNodeConfig(t.Context(), nodeConfigInput{
				NodeName:   "example-master-0",
				MetaConfig: metaConfig,
			})
			require.NoError(t, err)
			require.Equal(t, tt.expect, nodeConfig.Spec.Kubelet.MaxPods, tt.comment)
		})
	}
}

// A static cluster runs no cloud-controller-manager, so nothing ever removes the
// uninitialized taint kubelet registers with and the node takes no workload.
// bashible gates both on the node type (…/068_configure_kubelet_systemd_unit.sh.tpl).
func TestNodeConfigCloudProviderFollowsTheClusterType(t *testing.T) {
	static := testMetaConfig(t)
	static.ClusterType = config.StaticClusterType

	nodeConfig, err := buildNodeConfig(t.Context(), nodeConfigInput{NodeName: "master-0", MetaConfig: static})
	require.NoError(t, err)
	require.False(t, nodeConfig.Spec.Kubelet.ExternalCloudProvider,
		"there is no cloud-controller-manager to initialise the node")
	require.Equal(t, nodeTypeStatic, nodeConfig.Spec.Kubelet.NodeLabels[nodeTypeLabel])

	inCloud, err := buildNodeConfig(t.Context(), nodeConfigInput{NodeName: "master-0", MetaConfig: testMetaConfig(t)})
	require.NoError(t, err)
	require.True(t, inCloud.Spec.Kubelet.ExternalCloudProvider,
		"a cloud node gets its providerID from the cloud-controller-manager, and CAPI matches Machine to Node by it")
	require.Equal(t, nodeTypeCloudPermanent, inCloud.Spec.Kubelet.NodeLabels[nodeTypeLabel])
}

func TestNodeConfigNamesTheSystemTypeOfTheMaster(t *testing.T) {
	nodeConfig, err := buildNodeConfig(t.Context(), nodeConfigInput{NodeName: "master-0", MetaConfig: testMetaConfig(t)})
	require.NoError(t, err)
	require.Equal(t, "DeckhouseEngine", nodeConfig.Spec.Kubelet.NodeLabels[systemTypeLabel])
	require.Equal(t, "Immutable", nodeConfig.Spec.SystemType)
}

func TestSysextDigestsMissing(t *testing.T) {
	metaConfig := testMetaConfig(t)
	delete(metaConfig.Images["registrypackages"], "kubeletSysext134")

	err := ValidateSysext(t.Context(), metaConfig)
	require.Error(t, err)
	require.Contains(t, err.Error(), `no "kubelet" system extension digest for Kubernetes 1.34`)
}

func TestSysextDigestsPrefersMinorOnlyName(t *testing.T) {
	metaConfig := testMetaConfig(t)
	metaConfig.Images["registrypackages"]["kubeletSysext13410"] = "sha256:9999999999999999999999999999999999999999999999999999999999999999"

	extensions, err := sysextExtensions(metaConfig.Images.ConvertToMap(), "1.34")
	require.NoError(t, err)
	require.Contains(t, extensions, extension{Name: kubeletExtension, Digest: immutabletest.KubeletDigest})
}

func TestSysextDigestsPicksNewestPatchFromOlderReleases(t *testing.T) {
	metaConfig := testMetaConfig(t)
	delete(metaConfig.Images["registrypackages"], "kubeletSysext134")
	metaConfig.Images["registrypackages"]["kubeletSysext13410"] = immutabletest.KubeletDigest
	metaConfig.Images["registrypackages"]["kubeletSysext1349"] = "sha256:9999999999999999999999999999999999999999999999999999999999999999"

	extensions, err := sysextExtensions(metaConfig.Images.ConvertToMap(), "1.34")
	require.NoError(t, err)
	require.Contains(t, extensions, extension{Name: kubeletExtension, Digest: immutabletest.KubeletDigest})
}

// The camelcase function strips version separators, so "kubernetesCniSysext1610"
// is 1.6.10, 1.61.0 and 16.1.0 at once; no comparison gets all readings right,
// so two candidates are refused instead of silently resolved.
func TestSysextDigestsRefusesAmbiguousVersions(t *testing.T) {
	metaConfig := testMetaConfig(t)
	metaConfig.Images["registrypackages"]["kubernetesCniSysext1610"] = immutabletest.CNIDigest
	metaConfig.Images["registrypackages"]["kubernetesCniSysext170"] = "sha256:9999999999999999999999999999999999999999999999999999999999999999"
	delete(metaConfig.Images["registrypackages"], "kubernetesCniSysext162")

	err := ValidateSysext(t.Context(), metaConfig)
	require.Error(t, err)
	require.Contains(t, err.Error(), "kubernetesCniSysext1610, kubernetesCniSysext170")
	require.Contains(t, err.Error(), "which one is newer")
}

// The document dhctl writes must list every extension node-controller renders.
// A node prunes the installed extensions its document does not list, and pruning
// nodelet runs "systemctl stop nodelet.service" — the agent stops itself, and an
// explicitly stopped unit is not restarted, so the node loses its API proxy for
// good. Measured on zykov-ab-19be2a59 (13.08.2026): "stop nodelet.service before
// pruning extension nodelet: signal: killed".
func TestNodeConfigListsEveryExtensionNodeControllerRenders(t *testing.T) {
	nodeConfig, err := buildNodeConfig(t.Context(), nodeConfigInput{
		NodeName:   "example-master-0",
		MetaConfig: testMetaConfig(t),
	})
	require.NoError(t, err)

	var names []string
	for _, e := range nodeConfig.Spec.Extensions {
		names = append(names, e.Name)
	}
	require.ElementsMatch(t,
		[]string{containerdExtension, kubeletExtension, cniExtension, nodeletExtension, guestAgentExtension}, names)
}

// The one containerd and the one CNI extension the installer ships are found by
// their prefix alone, and an image whose name merely starts the same way is not
// one of them.
func TestSysextDigestsIgnoresNonVersionSuffixes(t *testing.T) {
	metaConfig := testMetaConfig(t)
	metaConfig.Images["registrypackages"]["containerdSysextArtifact224"] = "sha256:9999999999999999999999999999999999999999999999999999999999999999"

	extensions, err := sysextExtensions(metaConfig.Images.ConvertToMap(), "1.34")
	require.NoError(t, err)
	require.Contains(t, extensions, extension{Name: containerdExtension, Digest: immutabletest.ContainerdDigest})
}

// The registry is split from the configured imagesRepo, not taken raw: the
// trailing-slash row shows why. No sandbox image is rendered — the containerd
// extension ships pause, as on every node node-controller renders.
func TestNodeConfigImageReferencesFollowTheConfiguredRegistry(t *testing.T) {
	tests := []struct {
		name        string
		imagesRepo  string
		wantAddress string
		wantPath    string
	}{
		{
			name:        "address, port and path",
			imagesRepo:  "registry.internal.example.com:5000/mirror/deckhouse",
			wantAddress: "registry.internal.example.com:5000",
			wantPath:    "/mirror/deckhouse",
		},
		{
			name:        "a trailing slash the schema lets through",
			imagesRepo:  "registry.example.com/deckhouse/ce/",
			wantAddress: "registry.example.com",
			wantPath:    "/deckhouse/ce",
		},
		{
			name:        "no path at all",
			imagesRepo:  "registry.example.com",
			wantAddress: "registry.example.com",
			wantPath:    "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			metaConfig := testMetaConfig(t)
			metaConfig.Registry.Settings.RemoteData.ImagesRepo = tt.imagesRepo

			nodeConfig, err := buildNodeConfig(t.Context(), nodeConfigInput{
				NodeName:   "example-master-0",
				MetaConfig: metaConfig,
			})
			require.NoError(t, err)

			require.Equal(t, tt.wantAddress, nodeConfig.Spec.Registry.Address)
			require.Equal(t, tt.wantPath, nodeConfig.Spec.Registry.Path)
			require.Empty(t, nodeConfig.Spec.ContainerRuntime.SandboxImage)
		})
	}
}

// The mount gives a control-plane node its etcd disk, so the three things that
// make it work are asserted directly: blank (a cloud disk has no partition
// table), the static pod's hostPath, and the mode etcd checks on every start.
func TestEtcdMountClaimsABlankDiskUnderEtcd(t *testing.T) {
	mounts := etcdMounts()

	require.Len(t, mounts, 1)
	require.Equal(t, "/var/lib/etcd", mounts[0].BindTo)
	require.Equal(t, "0700", mounts[0].Mode)
	require.Equal(t, "10Gi", mounts[0].PartitionSelector.Size)
	require.True(t, mounts[0].PartitionSelector.Blank)
	require.LessOrEqual(t, len(mounts[0].Name), 16, "the name becomes an ext4 label")
}

// Local mode's RemoteData is the bundle registry the installer runs on
// 127.0.0.1, which exists only inside the installer container. Baked into the
// document the machine pulls nothing, starts no kubelet and says nothing about
// it, so the builder refuses the mode itself — a preflight can be skipped.
func TestNodeConfigRefusesTheInstallersOwnBundleRegistry(t *testing.T) {
	metaConfig := testMetaConfig(t)
	metaConfig.Registry.Settings = registry.ModeSettings{
		Mode: constant.ModeLocal,
		RemoteData: registry.Data{
			ImagesRepo: constant.BundleImagesRepo,
			Scheme:     constant.BundleScheme,
		},
	}

	_, err := buildNodeConfig(t.Context(), nodeConfigInput{
		NodeName:   "example-master-0",
		MetaConfig: metaConfig,
	})

	require.ErrorContains(t, err, string(constant.ModeLocal), "the mode the operator has to change")
	require.ErrorContains(t, err, constant.BundleAddressWithPort, "the address that would be baked into the document")
	require.ErrorContains(t, err, "mode: Managed with primary.upstream", "what to bootstrap with instead")
}

// A cluster whose registry ModuleConfig names an upstream and asks for a cache is
// resolved by BundleBootstrapInputs.Resolve into Direct plus WithAgent, so this is the
// ordinary shape of an Engine cluster installed from `mc/registry` — not an exotic one.
//
// The node is installed with the agent on it, as a bashible node is. The `deckhouse-registry`
// secret names the in-cluster address, which only the agent serves, and the module's
// NodeStaticPodRequest cannot bring the agent to the first master: the module is deployed by
// the very Deckhouse that cannot pull its image without one. Measured on 2026-10-02: without
// this the deckhouse pod sat in ImagePullBackOff on "lookup registry.d8-system.svc on
// 8.8.8.8:53: no such host".
//
// spec.registry stays the upstream: it is what the agent routes by until the API answers.
func TestNodeConfigCarriesTheAgentWhenTheAgentOwnsTheRuntime(t *testing.T) {
	const agentDigest = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	metaConfig := testMetaConfig(t)
	metaConfig.Registry.Settings.Mode = constant.ModeDirect
	metaConfig.Registry.AgentOwnsRuntime = true
	metaConfig.Images[registryDigestsKey] = map[string]any{registryAgentImage: agentDigest}

	nodeConfig, err := buildNodeConfig(t.Context(), nodeConfigInput{
		NodeName:   "example-master-0",
		MetaConfig: metaConfig,
	})

	require.NoError(t, err, "an agent-owned pull path is how an Engine cluster installs from mc/registry")
	require.Equal(t, "dev-registry.deckhouse.io", nodeConfig.Spec.Registry.Address,
		"the agent's seed is the upstream the node names")
	require.Equal(t, "RegistryAgent", nodeConfig.Spec.ContainerRuntime.RegistryConfigOwner)
	require.Len(t, nodeConfig.Spec.StaticPods, 1)
	require.Equal(t, registryAgentStaticPodName, nodeConfig.Spec.StaticPods[0].Name,
		"node-controller recognises the agent by this name and keeps registry.d with it")
	require.Contains(t, nodeConfig.Spec.StaticPods[0].Manifest, "image: deckhouse.local/images:registry-agent",
		"the image the containerd extension imports, which needs no registry to start")
	require.Contains(t, nodeConfig.Spec.StaticPods[0].Manifest,
		`registry.deckhouse.io/agent-image-digest: "`+agentDigest+`"`,
		"the tag is the same in every release, so the digest is what makes a new agent start")
	require.NotContains(t, nodeConfig.Spec.StaticPods[0].Manifest, registryAgentDigestPlaceholder)
}

// An installer without the agent's digest cannot write a manifest that would ever change, so
// it refuses rather than install an agent that no release could replace.
func TestNodeConfigRefusesTheAgentWithoutItsDigest(t *testing.T) {
	metaConfig := testMetaConfig(t)
	metaConfig.Registry.Settings.Mode = constant.ModeDirect
	metaConfig.Registry.AgentOwnsRuntime = true
	delete(metaConfig.Images, registryDigestsKey)

	_, err := buildNodeConfig(t.Context(), nodeConfigInput{
		NodeName:   "example-master-0",
		MetaConfig: metaConfig,
	})

	require.Error(t, err)
}

// Without the agent nothing changes hands: nodelet writes registry.d from spec.registry.
func TestNodeConfigCarriesNoAgentByDefault(t *testing.T) {
	metaConfig := testMetaConfig(t)
	metaConfig.Registry.Settings.Mode = constant.ModeDirect

	nodeConfig, err := buildNodeConfig(t.Context(), nodeConfigInput{
		NodeName:   "example-master-0",
		MetaConfig: metaConfig,
	})

	require.NoError(t, err)
	require.Empty(t, nodeConfig.Spec.StaticPods)
	require.Empty(t, nodeConfig.Spec.ContainerRuntime.RegistryConfigOwner)
}

// Direct on its own is how every immutable master is installed.
// Direct carries the same upstream as Unmanaged, and a config parsed from a
// cluster resolves to it: refusing Local must not take Direct with it.
func TestNodeConfigTakesTheUpstreamOfADirectRegistry(t *testing.T) {
	metaConfig := testMetaConfig(t)
	metaConfig.Registry.Settings.Mode = constant.ModeDirect

	nodeConfig, err := buildNodeConfig(t.Context(), nodeConfigInput{
		NodeName:   "example-master-0",
		MetaConfig: metaConfig,
	})

	require.NoError(t, err)
	require.Equal(t, "dev-registry.deckhouse.io", nodeConfig.Spec.Registry.Address)
}

// The etcd mount was rendered for every group while only masters came through
// here. A CloudPermanent worker whose instanceClass attaches a blank 10Gi disk
// got it formatted and bound at /var/lib/etcd where no etcd runs — and
// node-controller's day-2 render reads any mount as explicit storage and keeps
// it for the node's whole life.
func TestOnlyTheMasterGroupGetsTheEtcdMount(t *testing.T) {
	worker, err := buildNodeConfig(t.Context(), nodeConfigInput{
		NodeName:      "front-0",
		NodeGroupName: "front",
		MetaConfig:    testMetaConfig(t),
	})
	require.NoError(t, err)
	require.Empty(t, worker.Spec.Storage.Mounts, "no etcd runs outside the master group")

	master, err := buildNodeConfig(t.Context(), nodeConfigInput{
		NodeName:   "master-0",
		MetaConfig: testMetaConfig(t),
	})
	require.NoError(t, err)
	require.Equal(t, etcdMounts(), master.Spec.Storage.Mounts,
		"a caller naming no group is building the first master, which needs the disk")
}
