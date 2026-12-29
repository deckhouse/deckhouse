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
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	v1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
	deckhousev1alpha1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1alpha1"
	internalv1alpha1 "github.com/deckhouse/node-controller/api/internal.deckhouse.io/v1alpha1"
)

func patchV1NodeConfig(name string) *internalv1alpha1.NodeConfig {
	return &internalv1alpha1.NodeConfig{
		ObjectMeta: metav1.ObjectMeta{Name: name, Generation: 3},
		Spec: internalv1alpha1.NodeSpec{
			NodeName: name,
			Network: internalv1alpha1.Network{
				Interfaces: []internalv1alpha1.NetworkInterface{
					{Name: "eth0", Addresses: []string{"192.168.10.10/24"}},
				},
			},
		},
		Status: internalv1alpha1.NodeConfigStatus{
			Agent: &internalv1alpha1.AgentStatus{
				Version:      "v0.3.0",
				Capabilities: []string{internalv1alpha1.CapabilityNodeConfigPatchV1},
			},
		},
	}
}

func engineNG(name string) *v1.NodeGroup {
	return &v1.NodeGroup{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec:       v1.NodeGroupSpec{SystemType: v1.SystemTypeDeckhouseEngine},
	}
}

func TestCompileNodePatchesCapabilityGateAndFreeze(t *testing.T) {
	ng := engineNG("worker")
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker-0"}}
	nger := deckhousev1alpha1.NodeGroupExtensionRequest{
		ObjectMeta: metav1.ObjectMeta{Name: "tune-sysctl"},
		Spec: deckhousev1alpha1.NodeGroupExtensionRequestSpec{
			NodeGroups: []string{"worker"},
			Kernel: &deckhousev1alpha1.ExtensionKernel{
				Sysctl: map[string]string{"vm.max_map_count": "1048576"},
			},
		},
	}
	in := clusterInputs{RawNGERs: []deckhousev1alpha1.NodeGroupExtensionRequest{nger}}

	// 1. Old agent without capability -> no PatchV1 output, NGER gets Pending/CapabilityMissing.
	oldNC := &internalv1alpha1.NodeConfig{ObjectMeta: metav1.ObjectMeta{Name: "worker-0"}}
	res := compileNodePatches(ng, node, oldNC, in, nil)
	require.Empty(t, res.Sysctl)
	issue, ok := res.Issues[patchRef{Kind: internalv1alpha1.ObjectOwnerKindNodeGroupExtensionRequest, Name: "tune-sysctl"}]
	require.True(t, ok)
	require.Equal(t, deckhousev1alpha1.RequestNodeStatePending, issue.State)
	require.Equal(t, "CapabilityMissing", issue.Reason)

	// 2. Agent lost capability AFTER mounts were published -> CapabilityFrozen preserves mounts verbatim!
	downgradedNC := &internalv1alpha1.NodeConfig{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-0"},
		Spec: internalv1alpha1.NodeSpec{
			ExtensionMounts: []internalv1alpha1.ExtensionMount{{
				Name:        "drbd-etc",
				Directory:   "/var/lib/drbd/etc",
				BindTo:      "/etc/drbd.d",
				State:       internalv1alpha1.ExtensionStatePresent,
				RequestedBy: internalv1alpha1.ObjectOwner{Kind: internalv1alpha1.ObjectOwnerKindNodeGroupExtensionRequest, Name: "drbd"},
			}},
		},
	}
	frozen := compileNodePatches(ng, node, downgradedNC, in, nil)
	require.True(t, frozen.CapabilityFrozen)
	require.Len(t, frozen.ExtensionMounts, 1)
	require.Equal(t, "drbd-etc", frozen.ExtensionMounts[0].Name)
	lostIssue := frozen.Issues[patchRef{Kind: internalv1alpha1.ObjectOwnerKindNodeGroupExtensionRequest, Name: "tune-sysctl"}]
	require.Equal(t, deckhousev1alpha1.RequestNodeStateFailed, lostIssue.State)
	require.Equal(t, "CapabilityLost", lostIssue.Reason)
}

func TestCompileNodePatchesHierarchyOverrideAndStatelessDedup(t *testing.T) {
	ng := engineNG("storage")
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "storage-0"}}
	existing := patchV1NodeConfig("storage-0")

	t1 := metav1.NewTime(time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC))
	t2 := metav1.NewTime(time.Date(2026, 1, 1, 11, 0, 0, 0, time.UTC))

	// Two NGERs share identical vm.max_map_count & singleton drbd module -> stateless dedup (NO conflict).
	// NGER2 also introduces a conflicting vm.swappiness -> NGER2 loses that key with Conflict!
	// Per-node NER overrides vm.max_map_count and adds static IP on vlan100 (NER > NGER).
	mtu := int32(9000)
	nger1 := deckhousev1alpha1.NodeGroupExtensionRequest{
		ObjectMeta: metav1.ObjectMeta{Name: "nger-1", CreationTimestamp: t1},
		Spec: deckhousev1alpha1.NodeGroupExtensionRequestSpec{
			NodeGroups: []string{"storage"},
			Kernel: &deckhousev1alpha1.ExtensionKernel{
				Modules: []deckhousev1alpha1.KernelModule{
					{Name: "drbd", Params: []string{"usermode_helper=disabled"}},
					{Name: "drbd_transport_tcp"},
				},
				Sysctl: map[string]string{
					"vm.max_map_count": "524288",
					"vm.swappiness":    "1",
				},
			},
			Network: &deckhousev1alpha1.GroupExtensionNetwork{
				Interfaces: []deckhousev1alpha1.GroupExtensionNetworkInterface{{
					Name: "vlan100",
					Type: "VLAN",
					VLAN: deckhousev1alpha1.ExtensionVLAN{Link: "eth0", ID: 100},
					MTU:  &mtu,
				}},
			},
		},
	}
	nger2 := deckhousev1alpha1.NodeGroupExtensionRequest{
		ObjectMeta: metav1.ObjectMeta{Name: "nger-2", CreationTimestamp: t2},
		Spec: deckhousev1alpha1.NodeGroupExtensionRequestSpec{
			NodeGroups: []string{"*"},
			Kernel: &deckhousev1alpha1.ExtensionKernel{
				// Singleton drbd with same params -> stateless dedup into [drbd, drbd_transport_tcp]!
				Modules: []deckhousev1alpha1.KernelModule{
					{Name: "drbd", Params: []string{"usermode_helper=disabled"}},
				},
				Sysctl: map[string]string{
					"vm.max_map_count": "524288", // identical -> dedup
					"vm.swappiness":    "10",     // different -> Conflict vs nger-1
				},
			},
		},
	}
	perNodeNER := deckhousev1alpha1.NodeExtensionRequest{
		ObjectMeta: metav1.ObjectMeta{Name: "storage-0-override", CreationTimestamp: t2},
		Spec: deckhousev1alpha1.NodeExtensionRequestSpec{
			NodeName: "storage-0",
			Kernel: &deckhousev1alpha1.ExtensionKernel{
				Sysctl: map[string]string{"vm.max_map_count": "1048576"},
			},
			Network: &deckhousev1alpha1.NodeExtensionNetwork{
				Interfaces: []deckhousev1alpha1.NodeExtensionNetworkInterface{{
					Name:      "vlan100",
					Type:      "VLAN",
					VLAN:      deckhousev1alpha1.ExtensionVLAN{Link: "eth0", ID: 100},
					MTU:       &mtu,
					Addresses: []string{"10.100.0.10/24"},
				}},
			},
		},
	}

	in := clusterInputs{
		APIServerEndpoints:   []string{"https://192.168.10.2:6443"},
		InternalNetworkCIDRs: []string{"192.168.10.0/24"},
		RawNGERs:             []deckhousev1alpha1.NodeGroupExtensionRequest{nger2, nger1},
		RawNERs:              []deckhousev1alpha1.NodeExtensionRequest{perNodeNER},
	}

	res := compileNodePatches(ng, node, existing, in, nil)

	// Per-node NER overrides vm.max_map_count, while nger-1's vm.swappiness stays intact!
	require.Equal(t, internalv1alpha1.SysctlValue("1048576"), res.Sysctl["vm.max_map_count"])
	require.Equal(t, internalv1alpha1.SysctlValue("1"), res.Sysctl["vm.swappiness"])

	// Module order preserved: [drbd, drbd_transport_tcp] with no cycle/conflict.
	require.Equal(t, []string{"drbd", "drbd_transport_tcp"}, res.ModuleOrder)
	require.Len(t, res.KernelModules, 2)

	// Network interface vlan100 gets per-node static IP override.
	require.NotNil(t, res.ExtensionNetwork)
	require.Len(t, res.ExtensionNetwork.Interfaces, 1)
	require.Equal(t, []string{"10.100.0.10/24"}, res.ExtensionNetwork.Interfaces[0].Addresses)

	// nger-2 lost vm.swappiness with Conflict against nger-1.
	cIssue, hasConflict := res.Issues[patchRef{Kind: internalv1alpha1.ObjectOwnerKindNodeGroupExtensionRequest, Name: "nger-2"}]
	require.True(t, hasConflict)
	require.Equal(t, deckhousev1alpha1.RequestNodeStateConflict, cIssue.State)
	require.Contains(t, cIssue.Message, "nger-1")

	// nger-1 and perNodeNER have NO issues.
	require.NotContains(t, res.Issues, patchRef{Kind: internalv1alpha1.ObjectOwnerKindNodeGroupExtensionRequest, Name: "nger-1"})
	require.NotContains(t, res.Issues, patchRef{Kind: internalv1alpha1.ObjectOwnerKindNodeExtensionRequest, Name: "storage-0-override"})
}

func TestCompileNodePatchesSecurityValidation(t *testing.T) {
	ng := engineNG("worker")
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker-0"}}
	existing := patchV1NodeConfig("worker-0")

	badSysctl := deckhousev1alpha1.NodeGroupExtensionRequest{
		ObjectMeta: metav1.ObjectMeta{Name: "bad-sysctl"},
		Spec: deckhousev1alpha1.NodeGroupExtensionRequestSpec{
			NodeGroups: []string{"worker"},
			Kernel:     &deckhousev1alpha1.ExtensionKernel{Sysctl: map[string]string{"kernel.panic": "99"}},
		},
	}
	badMount := deckhousev1alpha1.NodeGroupExtensionRequest{
		ObjectMeta: metav1.ObjectMeta{Name: "bad-mount"},
		Spec: deckhousev1alpha1.NodeGroupExtensionRequestSpec{
			NodeGroups: []string{"worker"},
			Storage: &deckhousev1alpha1.ExtensionStorage{
				Mounts: []deckhousev1alpha1.ExtensionMountSpec{{
					Name:      "steal-pki",
					Directory: "/var/lib/kubelet/pki",
					BindTo:    "/etc/drbd.d",
				}},
			},
		},
	}
	badNet := deckhousev1alpha1.NodeExtensionRequest{
		ObjectMeta: metav1.ObjectMeta{Name: "bad-net"},
		Spec: deckhousev1alpha1.NodeExtensionRequestSpec{
			NodeName: "worker-0",
			Network: &deckhousev1alpha1.NodeExtensionNetwork{
				Interfaces: []deckhousev1alpha1.NodeExtensionNetworkInterface{{
					Name:      "vlan200",
					Type:      "VLAN",
					VLAN:      deckhousev1alpha1.ExtensionVLAN{Link: "eth0", ID: 200},
					Addresses: []string{"192.168.10.50/24"}, // overlaps machine subnet & API endpoint!
				}},
			},
		},
	}

	in := clusterInputs{
		APIServerEndpoints:   []string{"https://192.168.10.2:6443"},
		InternalNetworkCIDRs: []string{"192.168.10.0/24"},
		RawNGERs:             []deckhousev1alpha1.NodeGroupExtensionRequest{badSysctl, badMount},
		RawNERs:              []deckhousev1alpha1.NodeExtensionRequest{badNet},
	}

	res := compileNodePatches(ng, node, existing, in, nil)
	require.Empty(t, res.Sysctl)
	require.Empty(t, res.ExtensionMounts)
	require.Nil(t, res.ExtensionNetwork)

	require.Equal(t, "ForbiddenSysctl", res.Issues[patchRef{Kind: internalv1alpha1.ObjectOwnerKindNodeGroupExtensionRequest, Name: "bad-sysctl"}].Reason)
	require.Equal(t, "ForbiddenPath", res.Issues[patchRef{Kind: internalv1alpha1.ObjectOwnerKindNodeGroupExtensionRequest, Name: "bad-mount"}].Reason)
	require.Equal(t, "InvalidNetwork", res.Issues[patchRef{Kind: internalv1alpha1.ObjectOwnerKindNodeExtensionRequest, Name: "bad-net"}].Reason)
}

func TestCompileNodePatchesMountTombstonesAndNoLiveSwap(t *testing.T) {
	ng := engineNG("worker")
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker-0"}}
	existing := patchV1NodeConfig("worker-0")
	existing.Spec.ExtensionMounts = []internalv1alpha1.ExtensionMount{{
		Name:        "drbd-etc",
		Directory:   "/var/lib/drbd/v1",
		BindTo:      "/etc/drbd.d",
		State:       internalv1alpha1.ExtensionStatePresent,
		RequestedBy: internalv1alpha1.ObjectOwner{Kind: internalv1alpha1.ObjectOwnerKindNodeGroupExtensionRequest, Name: "drbd"},
	}}

	// 1. NGER swaps directory to /var/lib/drbd/v2 on same bindTo -> old becomes Absent, new held as CleanupPending!
	swappedNGER := deckhousev1alpha1.NodeGroupExtensionRequest{
		ObjectMeta: metav1.ObjectMeta{Name: "drbd"},
		Spec: deckhousev1alpha1.NodeGroupExtensionRequestSpec{
			NodeGroups: []string{"worker"},
			Storage: &deckhousev1alpha1.ExtensionStorage{
				Mounts: []deckhousev1alpha1.ExtensionMountSpec{{
					Name:      "drbd-etc",
					Directory: "/var/lib/drbd/v2",
					BindTo:    "/etc/drbd.d",
				}},
			},
		},
	}
	in := clusterInputs{RawNGERs: []deckhousev1alpha1.NodeGroupExtensionRequest{swappedNGER}}
	res := compileNodePatches(ng, node, existing, in, nil)
	require.Len(t, res.ExtensionMounts, 1)
	require.Equal(t, "/var/lib/drbd/v1", res.ExtensionMounts[0].Directory)
	require.Equal(t, internalv1alpha1.ExtensionStateAbsent, res.ExtensionMounts[0].State)
	issue := res.Issues[patchRef{Kind: internalv1alpha1.ObjectOwnerKindNodeGroupExtensionRequest, Name: "drbd"}]
	require.Equal(t, deckhousev1alpha1.RequestNodeStateCleanupPending, issue.State)

	// 2a. If node rolled back to LKG (AppliedGeneration < Generation), Removed
	// status on the failed pass must NOT drop the tombstone.
	existing.Spec.ExtensionMounts[0].State = internalv1alpha1.ExtensionStateAbsent
	existing.Status.AppliedGeneration = existing.Generation - 1
	existing.Status.Mounts = []internalv1alpha1.MountStatus{{
		Name:               "drbd-etc",
		ObservedGeneration: existing.Generation,
		State:              internalv1alpha1.MountStateRemoved,
	}}
	resRollback := compileNodePatches(ng, node, existing, in, nil)
	require.Len(t, resRollback.ExtensionMounts, 1)
	require.Equal(t, internalv1alpha1.ExtensionStateAbsent, resRollback.ExtensionMounts[0].State)

	// 2b. Once node actually applied current generation with Removed -> tombstone drops and v2 publishes as Present!
	existing.Status.AppliedGeneration = existing.Generation
	res2 := compileNodePatches(ng, node, existing, in, nil)
	require.Len(t, res2.ExtensionMounts, 1)
	require.Equal(t, "/var/lib/drbd/v2", res2.ExtensionMounts[0].Directory)
	require.Equal(t, internalv1alpha1.ExtensionStatePresent, res2.ExtensionMounts[0].State)
	require.Empty(t, res2.Issues)
}

func TestEvaluatePatchFleetHonestGenerationAndItemStatus(t *testing.T) {
	ref := patchRef{Kind: internalv1alpha1.ObjectOwnerKindNodeGroupExtensionRequest, Name: "tune"}
	compiled := newCompiledNodePatch()
	compiled.ActiveSysctl[ref] = map[string]string{"vm.max_map_count": "1048576"}

	nc := patchV1NodeConfig("worker-0")
	nc.Generation = 5
	nc.Spec.Kernel.Sysctl = map[string]internalv1alpha1.SysctlValue{"vm.max_map_count": "524288"} // Old value still published!
	nc.Status.AppliedGeneration = 5
	nc.Status.Conditions = []metav1.Condition{{
		Type:               internalv1alpha1.NodeConfigConditionTypeConfigurationApplied,
		Status:             metav1.ConditionTrue,
		ObservedGeneration: 5,
		Reason:             "Applied",
	}}
	nc.Status.Sysctl = []internalv1alpha1.SysctlStatus{{
		Name:               "vm.max_map_count",
		ObservedGeneration: 5,
		Applied:            true,
	}}

	f := fleet{configs: map[string]*internalv1alpha1.NodeConfig{"worker-0": nc}}

	// Old spec value on an applied generation -> MUST be Pending, not Applied!
	sumOld := evaluatePatchFleet(ref, []string{"worker-0"}, f, map[string]compiledNodePatch{"worker-0": compiled})
	require.Equal(t, int32(0), sumOld.applied)
	require.Equal(t, int32(1), sumOld.pending)

	// New spec value published, but appliedGeneration < generation -> MUST still be Pending!
	nc.Spec.Kernel.Sysctl["vm.max_map_count"] = "1048576"
	nc.Status.AppliedGeneration = 4
	sum := evaluatePatchFleet(ref, []string{"worker-0"}, f, map[string]compiledNodePatch{"worker-0": compiled})
	require.Equal(t, int32(0), sum.applied)
	require.Equal(t, int32(1), sum.pending)

	// Once appliedGeneration == 5 and ConfigurationApplied=True@5 with matching spec -> Applied!
	nc.Status.AppliedGeneration = 5
	sum2 := evaluatePatchFleet(ref, []string{"worker-0"}, f, map[string]compiledNodePatch{"worker-0": compiled})
	require.Equal(t, int32(1), sum2.applied)
	require.Equal(t, int32(0), sum2.pending)
	require.Equal(t, int32(0), sum2.failed)
}

func TestCompileNodePatchesIndirectModuleCycleAndVLANTombstone(t *testing.T) {
	ng := engineNG("worker")
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker-0"}}
	existing := patchV1NodeConfig("worker-0")
	existing.Spec.ExtensionNetwork = &internalv1alpha1.ExtensionNetwork{
		Interfaces: []internalv1alpha1.ExtensionNetworkInterface{{
			Name:        "vlan100",
			VLAN:        internalv1alpha1.NetworkVLAN{Link: "eth0", ID: 100},
			State:       internalv1alpha1.ExtensionStatePresent,
			RequestedBy: internalv1alpha1.ObjectOwner{Kind: internalv1alpha1.ObjectOwnerKindNodeGroupExtensionRequest, Name: "net"},
		}},
	}

	// Level 1 orders [a, b, c]; Level 2 overrides with [c, a] (indirect cycle with a->b->c).
	// Level 2 order must strictly win (c before a) without silent fallback.
	nger := deckhousev1alpha1.NodeGroupExtensionRequest{
		ObjectMeta: metav1.ObjectMeta{Name: "mods-l1"},
		Spec: deckhousev1alpha1.NodeGroupExtensionRequestSpec{
			NodeGroups: []string{"worker"},
			Kernel: &deckhousev1alpha1.ExtensionKernel{
				Modules: []deckhousev1alpha1.KernelModule{{Name: "a"}, {Name: "b"}, {Name: "c"}},
			},
		},
	}
	ner := deckhousev1alpha1.NodeExtensionRequest{
		ObjectMeta: metav1.ObjectMeta{Name: "mods-l2"},
		Spec: deckhousev1alpha1.NodeExtensionRequestSpec{
			NodeName: "worker-0",
			Kernel: &deckhousev1alpha1.ExtensionKernel{
				Modules: []deckhousev1alpha1.KernelModule{{Name: "c"}, {Name: "a"}},
			},
			// Re-tag vlan100 from VLAN 100 to VLAN 200 -> old becomes Absent, new waits in CleanupPending.
			Network: &deckhousev1alpha1.NodeExtensionNetwork{
				Interfaces: []deckhousev1alpha1.NodeExtensionNetworkInterface{{
					Name: "vlan100",
					Type: "VLAN",
					VLAN: deckhousev1alpha1.ExtensionVLAN{Link: "eth0", ID: 200},
				}},
			},
		},
	}
	in := clusterInputs{
		RawNGERs: []deckhousev1alpha1.NodeGroupExtensionRequest{nger},
		RawNERs:  []deckhousev1alpha1.NodeExtensionRequest{ner},
	}

	res := compileNodePatches(ng, node, existing, in, nil)
	idxC := slices.Index(res.ModuleOrder, "c")
	idxA := slices.Index(res.ModuleOrder, "a")
	require.GreaterOrEqual(t, idxC, 0)
	require.GreaterOrEqual(t, idxA, 0)
	require.Less(t, idxC, idxA, "Level-2 order [c, a] must win over indirect Level-1 cycle [a, b, c], got %v", res.ModuleOrder)

	require.NotNil(t, res.ExtensionNetwork)
	require.Len(t, res.ExtensionNetwork.Interfaces, 1)
	require.Equal(t, int32(100), res.ExtensionNetwork.Interfaces[0].VLAN.ID)
	require.Equal(t, internalv1alpha1.ExtensionStateAbsent, res.ExtensionNetwork.Interfaces[0].State)
	issue := res.Issues[patchRef{Kind: internalv1alpha1.ObjectOwnerKindNodeExtensionRequest, Name: "mods-l2"}]
	require.Equal(t, deckhousev1alpha1.RequestNodeStateCleanupPending, issue.State)
}

func TestCapabilityLossFreezeSurvivesPerNodeNERDeletion(t *testing.T) {
	ng := engineNG("worker")
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker-0"}}
	existing := patchV1NodeConfig("worker-0")

	ner := deckhousev1alpha1.NodeExtensionRequest{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-0-ext"},
		Spec: deckhousev1alpha1.NodeExtensionRequestSpec{
			NodeName: "worker-0",
			Extensions: []deckhousev1alpha1.NodeExtension{{
				Name:   "drbd",
				Kind:   deckhousev1alpha1.ExtensionKindSystemExtension,
				Digest: "sha256:1111111111111111111111111111111111111111111111111111111111111111",
			}},
		},
	}

	// Step 1: publish extension-only per-node NER on a PatchV1 node.
	spec, published := renderSpecForNodeWithMeta(ng, node, existing, clusterInputs{
		RawNERs: []deckhousev1alpha1.NodeExtensionRequest{ner},
	})
	require.True(t, published, "extension-only per-node NER must mark PatchV1 provenance")
	existing.Spec = spec
	setPatchV1PublishedAnnotation(existing, published)

	// Step 2: node downgrades (loses NodeConfigPatchV1) AND per-node NER is deleted.
	existing.Status.Agent.Capabilities = nil
	frozen := compileNodePatches(ng, node, existing, clusterInputs{}, nil)
	require.True(t, frozen.CapabilityFrozen, "freeze must hold even after per-node NER deletion")
	require.True(t, frozen.HasPatchV1Content, "provenance annotation must stay while frozen")
	require.Len(t, frozen.Extensions, 1)
	require.Equal(t, "drbd", frozen.Extensions[0].Name)
}

func TestShadowedNGERChecksWinningExtensionAndModuleParams(t *testing.T) {
	ng := engineNG("worker")
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker-0"}}
	existing := patchV1NodeConfig("worker-0")

	digestA := "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	digestB := "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	nger := deckhousev1alpha1.NodeGroupExtensionRequest{
		ObjectMeta: metav1.ObjectMeta{Name: "group-drbd"},
		Spec: deckhousev1alpha1.NodeGroupExtensionRequestSpec{
			NodeGroups: []string{"worker"},
			Extensions: []deckhousev1alpha1.NodeExtension{{
				Name:   "drbd",
				Kind:   deckhousev1alpha1.ExtensionKindSystemExtension,
				Digest: digestA,
			}},
			Kernel: &deckhousev1alpha1.ExtensionKernel{
				Modules: []deckhousev1alpha1.KernelModule{{Name: "drbd", Params: []string{"minor_count=16"}}},
			},
		},
	}
	ner := deckhousev1alpha1.NodeExtensionRequest{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-0-override"},
		Spec: deckhousev1alpha1.NodeExtensionRequestSpec{
			NodeName: "worker-0",
			Extensions: []deckhousev1alpha1.NodeExtension{{
				Name:   "drbd",
				Kind:   deckhousev1alpha1.ExtensionKindSystemExtension,
				Digest: digestB,
			}},
			Kernel: &deckhousev1alpha1.ExtensionKernel{
				Modules: []deckhousev1alpha1.KernelModule{{Name: "drbd", Params: []string{"minor_count=32"}}},
			},
		},
	}

	compiled := compileNodePatches(ng, node, existing, clusterInputs{
		RawNGERs: []deckhousev1alpha1.NodeGroupExtensionRequest{nger},
		RawNERs:  []deckhousev1alpha1.NodeExtensionRequest{ner},
	}, nil)
	ngerRef := patchRef{Kind: internalv1alpha1.ObjectOwnerKindNodeGroupExtensionRequest, Name: "group-drbd"}
	require.True(t, compiled.Shadowed[ngerRef])

	// Held rollout: NodeConfig is applied at generation 4, but still holds old digestA + minor_count=16.
	nc := patchV1NodeConfig("worker-0")
	nc.Generation = 4
	nc.Status.AppliedGeneration = 4
	nc.Status.Conditions = []metav1.Condition{{
		Type:               "ConfigurationApplied",
		Status:             metav1.ConditionTrue,
		ObservedGeneration: 4,
	}}
	nc.Spec.Extensions = []internalv1alpha1.Extension{{Name: "drbd", Digest: digestA}}
	nc.Spec.Kernel.Modules = []internalv1alpha1.KernelModule{{Name: "drbd", Params: []string{"minor_count=16"}}}
	nc.Spec.Kernel.ModuleOrder = []string{"drbd"}
	nc.Status.Extensions = []internalv1alpha1.ExtensionStatus{{Name: "drbd", Digest: digestA, State: extensionStateReady}}

	f := fleet{configs: map[string]*internalv1alpha1.NodeConfig{"worker-0": nc}}
	sumHeld := evaluatePatchFleet(ngerRef, []string{"worker-0"}, f, map[string]compiledNodePatch{"worker-0": compiled})
	require.Equal(t, int32(0), sumHeld.applied, "shadowed NGER must not be credited Applied while rollout holds old digestA")
	require.Equal(t, int32(1), sumHeld.pending)

	// New digestB published, but module params still old minor_count=16 -> still Pending.
	nc.Spec.Extensions[0].Digest = digestB
	nc.Status.Extensions[0].Digest = digestB
	sumParamsHeld := evaluatePatchFleet(ngerRef, []string{"worker-0"}, f, map[string]compiledNodePatch{"worker-0": compiled})
	require.Equal(t, int32(0), sumParamsHeld.applied, "shadowed NGER must not be credited Applied while rollout holds old module params")
	require.Equal(t, int32(1), sumParamsHeld.pending)

	// Winning digestB + minor_count=32 published and applied -> Applied!
	nc.Spec.Kernel.Modules[0].Params = []string{"minor_count=32"}
	sumDone := evaluatePatchFleet(ngerRef, []string{"worker-0"}, f, map[string]compiledNodePatch{"worker-0": compiled})
	require.Equal(t, int32(1), sumDone.applied)
	require.Equal(t, int32(0), sumDone.pending)
}

func TestEngineSysextPlatformCountEnforcesMergedCap(t *testing.T) {
	ng := engineNG("worker")
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker-0"}}
	existing := patchV1NodeConfig("worker-0")

	var ngers []deckhousev1alpha1.NodeGroupExtensionRequest
	for i := 0; i < 128; i++ {
		name := fmt.Sprintf("ext-%03d", i)
		ngers = append(ngers, deckhousev1alpha1.NodeGroupExtensionRequest{
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Spec: deckhousev1alpha1.NodeGroupExtensionRequestSpec{
				NodeGroups: []string{"worker"},
				Extensions: []deckhousev1alpha1.NodeExtension{{
					Name:   name,
					Kind:   deckhousev1alpha1.ExtensionKindSystemExtension,
					Digest: fmt.Sprintf("sha256:%064x", i+1),
				}},
			},
		})
	}
	in := clusterInputs{
		SysextDigests: map[string]string{
			"containerd": "sha256:ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff",
		},
		RawNGERs: ngers,
	}

	compiled := compileNodePatches(ng, node, existing, in, nil)
	require.Len(t, compiled.Extensions, 127, "1 platform sysext + 127 requested = 128 maxMergedExtensions")
	lastRef := patchRef{Kind: internalv1alpha1.ObjectOwnerKindNodeGroupExtensionRequest, Name: "ext-127"}
	require.Equal(t, "CapacityExceeded", compiled.Issues[lastRef].Reason)
}

func TestExtensionNetworkDefaultRouteAndMetric(t *testing.T) {
	ng := engineNG("worker")
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker-0"}}
	existing := patchV1NodeConfig("worker-0")
	existing.Spec.Network.Interfaces = []internalv1alpha1.NetworkInterface{{
		Name:      "eth0",
		Addresses: []string{"10.12.0.10/24"},
	}}

	metric2000 := uint32(2000)
	metric3000 := uint32(3000)
	in := clusterInputs{
		APIServerEndpoints:   []string{"https://10.12.0.58:6443"},
		InternalNetworkCIDRs: []string{"10.12.0.0/16"},
		RawNGERs: []deckhousev1alpha1.NodeGroupExtensionRequest{{
			ObjectMeta: metav1.ObjectMeta{Name: "net-default"},
			Spec: deckhousev1alpha1.NodeGroupExtensionRequestSpec{
				NodeGroups: []string{"worker"},
				Network: &deckhousev1alpha1.GroupExtensionNetwork{
					Interfaces: []deckhousev1alpha1.GroupExtensionNetworkInterface{{
						Name: "vlan200",
						Type: "VLAN",
						VLAN: deckhousev1alpha1.ExtensionVLAN{Link: "eth0", ID: 200},
						Routes: []deckhousev1alpha1.ExtensionRoute{
							{Gateway: "192.168.200.1", Metric: &metric2000},
							{Networks: []string{"0.0.0.0/0"}, Gateway: "192.168.200.2", Metric: &metric3000},
						},
					}},
				},
			},
		}},
	}

	compiled := compileNodePatches(ng, node, existing, in, nil)
	require.Empty(t, compiled.Issues)
	require.NotNil(t, compiled.ExtensionNetwork)
	require.Len(t, compiled.ExtensionNetwork.Interfaces, 1)
	routes := compiled.ExtensionNetwork.Interfaces[0].Routes
	require.Len(t, routes, 2)
	require.NotNil(t, routes[0].Metric)
	require.Equal(t, uint32(2000), *routes[0].Metric)
	require.NotNil(t, routes[1].Metric)
	require.Equal(t, uint32(3000), *routes[1].Metric)
}

func TestCompileNodePatchesInvalidEditPreservesLiveMountAndVLAN(t *testing.T) {
	ng := engineNG("worker")
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker-0"}}
	existing := patchV1NodeConfig("worker-0")
	existing.Spec.Network.Interfaces = []internalv1alpha1.NetworkInterface{{
		Name:      "eth0",
		Addresses: []string{"10.12.0.10/24"},
	}}
	existing.Spec.ExtensionMounts = []internalv1alpha1.ExtensionMount{{
		Name:        "drbd-etc",
		Directory:   "/var/lib/drbd/etc",
		BindTo:      "/etc/drbd.d",
		State:       internalv1alpha1.ExtensionStatePresent,
		RequestedBy: internalv1alpha1.ObjectOwner{Kind: internalv1alpha1.ObjectOwnerKindNodeGroupExtensionRequest, Name: "drbd"},
	}}
	existing.Spec.ExtensionNetwork = &internalv1alpha1.ExtensionNetwork{
		Interfaces: []internalv1alpha1.ExtensionNetworkInterface{{
			Name:        "vlan200",
			VLAN:        internalv1alpha1.NetworkVLAN{Link: "eth0", ID: 200},
			Addresses:   []string{"192.168.200.10/24"},
			State:       internalv1alpha1.ExtensionStatePresent,
			RequestedBy: internalv1alpha1.ObjectOwner{Kind: internalv1alpha1.ObjectOwnerKindNodeExtensionRequest, Name: "node-net"},
		}},
	}

	in := clusterInputs{
		APIServerEndpoints:   []string{"https://10.12.2.33:6443"},
		InternalNetworkCIDRs: []string{"10.12.0.0/16"},
		RawNGERs: []deckhousev1alpha1.NodeGroupExtensionRequest{{
			ObjectMeta: metav1.ObjectMeta{Name: "drbd"},
			Spec: deckhousev1alpha1.NodeGroupExtensionRequestSpec{
				NodeGroups: []string{"worker"},
				Storage: &deckhousev1alpha1.ExtensionStorage{
					Mounts: []deckhousev1alpha1.ExtensionMountSpec{{
						Name:      "drbd-etc",
						Directory: "/var/lib/drbd/etc",
						BindTo:    "/etc/ssh", // invalid forbidden path typo
					}},
				},
			},
		}},
		RawNERs: []deckhousev1alpha1.NodeExtensionRequest{{
			ObjectMeta: metav1.ObjectMeta{Name: "node-net"},
			Spec: deckhousev1alpha1.NodeExtensionRequestSpec{
				NodeName: "worker-0",
				Network: &deckhousev1alpha1.NodeExtensionNetwork{
					Interfaces: []deckhousev1alpha1.NodeExtensionNetworkInterface{{
						Name:      "vlan200",
						Type:      "VLAN",
						VLAN:      deckhousev1alpha1.ExtensionVLAN{Link: "eth0", ID: 200},
						Addresses: []string{"10.12.2.250/24"}, // invalid overlap with API server
					}},
				},
			},
		}},
	}

	compiled := compileNodePatches(ng, node, existing, in, nil)
	require.Equal(t, deckhousev1alpha1.RequestNodeStateFailed, compiled.Issues[patchRef{Kind: internalv1alpha1.ObjectOwnerKindNodeGroupExtensionRequest, Name: "drbd"}].State)
	require.Equal(t, deckhousev1alpha1.RequestNodeStateFailed, compiled.Issues[patchRef{Kind: internalv1alpha1.ObjectOwnerKindNodeExtensionRequest, Name: "node-net"}].State)

	// Working mount and VLAN must stay Present (not torn down to Absent).
	require.Len(t, compiled.ExtensionMounts, 1)
	require.Equal(t, internalv1alpha1.ExtensionStatePresent, compiled.ExtensionMounts[0].State)
	require.Equal(t, "/etc/drbd.d", compiled.ExtensionMounts[0].BindTo)

	require.NotNil(t, compiled.ExtensionNetwork)
	require.Len(t, compiled.ExtensionNetwork.Interfaces, 1)
	require.Equal(t, internalv1alpha1.ExtensionStatePresent, compiled.ExtensionNetwork.Interfaces[0].State)
	require.Equal(t, []string{"192.168.200.10/24"}, compiled.ExtensionNetwork.Interfaces[0].Addresses)
}

func TestCompileNodePatchesRejectsIPv6RouteAndGateway(t *testing.T) {
	ng := engineNG("worker")
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker-0"}}
	existing := patchV1NodeConfig("worker-0")
	existing.Spec.Network.Interfaces = []internalv1alpha1.NetworkInterface{{
		Name:      "eth0",
		Addresses: []string{"10.12.0.10/24"},
	}}

	in := clusterInputs{
		APIServerEndpoints: []string{"https://10.12.2.33:6443"},
		RawNERs: []deckhousev1alpha1.NodeExtensionRequest{
			{
				ObjectMeta: metav1.ObjectMeta{Name: "bad-gw"},
				Spec: deckhousev1alpha1.NodeExtensionRequestSpec{
					NodeName: "worker-0",
					Network: &deckhousev1alpha1.NodeExtensionNetwork{
						Interfaces: []deckhousev1alpha1.NodeExtensionNetworkInterface{{
							Name:      "vlan201",
							Type:      "VLAN",
							VLAN:      deckhousev1alpha1.ExtensionVLAN{Link: "eth0", ID: 201},
							Addresses: []string{"192.168.201.10/24"},
							Routes:    []deckhousev1alpha1.ExtensionRoute{{Gateway: "fd00::1", Networks: []string{"192.168.202.0/24"}}},
						}},
					},
				},
			},
			{
				ObjectMeta: metav1.ObjectMeta{Name: "bad-dst"},
				Spec: deckhousev1alpha1.NodeExtensionRequestSpec{
					NodeName: "worker-0",
					Network: &deckhousev1alpha1.NodeExtensionNetwork{
						Interfaces: []deckhousev1alpha1.NodeExtensionNetworkInterface{{
							Name:      "vlan202",
							Type:      "VLAN",
							VLAN:      deckhousev1alpha1.ExtensionVLAN{Link: "eth0", ID: 202},
							Addresses: []string{"192.168.202.10/24"},
							Routes:    []deckhousev1alpha1.ExtensionRoute{{Gateway: "192.168.202.1", Networks: []string{"fd00:202::/64"}}},
						}},
					},
				},
			},
		},
	}

	compiled := compileNodePatches(ng, node, existing, in, nil)
	require.Equal(t, deckhousev1alpha1.RequestNodeStateFailed, compiled.Issues[patchRef{Kind: internalv1alpha1.ObjectOwnerKindNodeExtensionRequest, Name: "bad-gw"}].State)
	require.Equal(t, deckhousev1alpha1.RequestNodeStateFailed, compiled.Issues[patchRef{Kind: internalv1alpha1.ObjectOwnerKindNodeExtensionRequest, Name: "bad-dst"}].State)
	require.Nil(t, compiled.ExtensionNetwork)
}

func TestCompileNodePatchesNetworkTombstoneRequiresAppliedGeneration(t *testing.T) {
	ng := engineNG("worker")
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker-0"}}
	existing := patchV1NodeConfig("worker-0")
	existing.Generation = 5
	existing.Status.AppliedGeneration = 4
	existing.Spec.ExtensionNetwork = &internalv1alpha1.ExtensionNetwork{
		Interfaces: []internalv1alpha1.ExtensionNetworkInterface{{
			Name:        "vlan200",
			VLAN:        internalv1alpha1.NetworkVLAN{Link: "eth0", ID: 200},
			State:       internalv1alpha1.ExtensionStateAbsent,
			RequestedBy: internalv1alpha1.ObjectOwner{Kind: internalv1alpha1.ObjectOwnerKindNodeGroupExtensionRequest, Name: "net"},
		}},
	}
	existing.Status.Network = &internalv1alpha1.NetworkStatus{
		Interfaces: []internalv1alpha1.NetworkInterfaceStatus{{
			Name:               "vlan200",
			ObservedGeneration: 5,
			State:              internalv1alpha1.NetworkInterfaceStateRemoved,
		}},
	}

	// AppliedGeneration < Generation -> keep tombstone.
	compiled := compileNodePatches(ng, node, existing, clusterInputs{}, nil)
	require.NotNil(t, compiled.ExtensionNetwork)
	require.Len(t, compiled.ExtensionNetwork.Interfaces, 1)
	require.Equal(t, internalv1alpha1.ExtensionStateAbsent, compiled.ExtensionNetwork.Interfaces[0].State)

	// Once AppliedGeneration == Generation -> prune tombstone.
	existing.Status.AppliedGeneration = 5
	compiled2 := compileNodePatches(ng, node, existing, clusterInputs{}, nil)
	require.Nil(t, compiled2.ExtensionNetwork)
}
