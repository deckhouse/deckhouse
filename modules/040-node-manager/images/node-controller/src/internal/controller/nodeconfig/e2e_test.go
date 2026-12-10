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
	"context"
	"encoding/base64"
	"fmt"
	"sort"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	deckhousev1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
	v1alpha1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1alpha1"
	internalv1alpha1 "github.com/deckhouse/node-controller/api/internal.deckhouse.io/v1alpha1"
	nodecommon "github.com/deckhouse/node-controller/internal/common"
	"github.com/deckhouse/node-controller/internal/controller/nodegroup/derived_status"
	"github.com/deckhouse/node-controller/internal/testenv"
)

// clusterDNSAddress is the ClusterIP the envtest apiserver assigned to the DNS
// service; the rendered config must point kubelet at it.
var clusterDNSAddress string

// apiServerEndpoints are the addresses envtest publishes for its apiserver.
var apiServerEndpoints []string

// apiServerPodIP is the address of the extra kube-apiserver pod one spec adds;
// it is outside the addresses envtest publishes for its own apiserver.
const apiServerPodIP = "10.99.0.7"

// terminatingPodFinalizer holds a deleted pod in Terminating, since nothing
// finishes a deletion here — there is no kubelet.
const terminatingPodFinalizer = "nodeconfig.test.deckhouse.io/keep-terminating"

// What testenv.EnsureClusterInputs publishes, under the names this package's
// specs and unit tests already use.
const (
	testKubernetesVersion       = testenv.TestKubernetesVersion
	testContainerdDigest        = testenv.TestContainerdDigest
	testContainerdRebuiltDigest = testenv.TestContainerdRebuiltDigest
	testPauseDigest             = testenv.TestPauseDigest
	testRegistryAddress         = testenv.TestRegistryAddress
	testRegistryPath            = testenv.TestRegistryPath
	testRegistryAuth            = testenv.TestRegistryAuth
	testStatusToken             = "test-status-token"
	testCNIDigest               = testenv.TestCNIDigest
	testKubeletDigest           = testenv.TestKubeletDigest
	testNodeletDigest           = testenv.TestNodeletDigest
	testGuestAgentDigest        = testenv.TestGuestAgentDigest
	testOSImageDigest           = testenv.TestOSImageDigest
	testClusterCA               = testenv.TestClusterCA
	testNodeletPackageDigest    = testenv.TestNodeletPackageDigest
	// The extension one spec asks for through a NodeExtensionRequest, and the
	// digest it is rebuilt under.
	testRequestedSysextName          = "custom-ext"
	testRequestedSysextDigest        = "sha256:8888888888888888888888888888888888888888888888888888888888888888"
	testRequestedSysextRebuiltDigest = "sha256:9999999999999999999999999999999999999999999999999999999999999999"
)

// extensionDigests indexes a rendered config's extensions by name.
func extensionDigests(nc *internalv1alpha1.NodeConfig) map[string]string {
	byName := map[string]string{}
	for _, ext := range nc.Spec.Extensions {
		byName[ext.Name] = ext.Digest
	}
	return byName
}

// User story: As a cluster operator, I want immutable nodes configured from the
// NodeGroup I wrote, so that I manage them through the same object as every
// other group and never write per-node configuration by hand.
var _ = Describe("NodeConfig controller", func() {
	BeforeEach(func(ctx context.Context) {
		clusterDNSAddress, apiServerEndpoints = testenv.EnsureClusterInputs(ctx, k8sClient)
	})

	It("renders a NodeConfig for a node of an immutable group", func(ctx context.Context) {
		ngName := testenv.UniqueName("workers-imm")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName, func(ng *deckhousev1.NodeGroup) {
			ng.Spec.Kubelet = &deckhousev1.KubeletSpec{
				MaxPods:              ptr.To[int32](150),
				ContainerLogMaxSize:  "100Mi",
				ContainerLogMaxFiles: ptr.To[int32](7),
			}
			ng.Spec.NodeTemplate = &deckhousev1.NodeTemplate{
				Labels: map[string]string{"role": "worker"},
			}
			ng.Spec.Disruptions = &deckhousev1.DisruptionsSpec{
				ApprovalMode: deckhousev1.DisruptionApprovalModeAutomatic,
				Automatic: &deckhousev1.AutomaticDisruptionSpec{
					Windows: []deckhousev1.DisruptionWindow{{From: "03:00", To: "06:00", Days: []string{"Mon"}}},
				},
			}
		})
		nodeName := testenv.UniqueName("node")
		createNode(ctx, nodeName, ngName)

		Eventually(func(g Gomega) {
			nc := getNodeConfig(ctx, g, nodeName)

			g.Expect(nc.Spec.NodeName).To(Equal(nodeName))

			// The OS image travels as a bare digest: the node compares it with the
			// one it recorded at install to decide a rootfs update, and a tag —
			// which moves under the node — makes that comparison meaningless.
			g.Expect(nc.Spec.OSImage.Digest).To(Equal(testOSImageDigest))

			// Kubelet settings come straight from the NodeGroup.
			g.Expect(nc.Spec.Kubelet.MaxPods).To(Equal(150))
			g.Expect(nc.Spec.Kubelet.ContainerLogMaxSize).To(Equal("100Mi"))
			g.Expect(nc.Spec.Kubelet.ContainerLogMaxFiles).To(Equal(7))
			g.Expect(nc.Spec.Kubelet.ClusterDNS).To(ConsistOf(clusterDNSAddress))
			g.Expect(nc.Spec.Kubelet.ClusterDomain).To(Equal("cluster.local"))
			g.Expect(nc.Spec.Kubelet.NodeLabels).To(HaveKeyWithValue(nodecommon.NodeGroupLabel, internalv1alpha1.NodeLabelValue(ngName)))
			g.Expect(nc.Spec.Kubelet.NodeLabels).To(HaveKeyWithValue("role", internalv1alpha1.NodeLabelValue("worker")))

			// The cluster reads a node's cgroup layout off this label alone;
			// without it node-manager counts the node as unable to run containerd
			// v2 and alerts on it, for every immutable node there is.
			g.Expect(nc.Spec.Kubelet.NodeLabels).To(HaveKeyWithValue(cgroupLabel, internalv1alpha1.NodeLabelValue(cgroupV2Value)))

			// kubelet loads the CA from a file on tmpfs, so the node rewrites
			// it from here on every boot. A config without it leaves a rebooted
			// node unable to start kubelet at all.
			g.Expect(nc.Spec.Kubelet.ClusterCABundle).To(Equal(testClusterCA))

			// A NodeGroup has no disk field, but rendering no selector is a dead
			// node ("neither device nor diskSelector set"); the size bound keeps
			// the megabyte cloud-init drive out.
			g.Expect(nc.Spec.Storage).To(Equal(internalv1alpha1.Storage{
				Disk: internalv1alpha1.Disk{DiskSelector: &internalv1alpha1.DiskSelector{Size: systemDiskSelectorSize}},
			}))

			// The node talks to the API servers the cluster actually has.
			g.Expect(nc.Spec.APIServerEndpoints).To(ConsistOf(apiServerEndpoints))

			// Every immutable node runs these five system extensions, pinned
			// by the digests of this release. The agent is one of them: it is
			// delivered the same way as the rest, so it updates without a reboot.
			g.Expect(nc.Spec.Extensions).To(HaveLen(5))
			byName := map[string]string{}
			for _, ext := range nc.Spec.Extensions {
				byName[ext.Name] = ext.Digest
			}
			g.Expect(byName).To(HaveKeyWithValue(containerdExtension, testContainerdDigest))
			g.Expect(byName).To(HaveKeyWithValue(cniExtension, testCNIDigest))
			g.Expect(byName).To(HaveKeyWithValue(kubeletExtension, testKubeletDigest))
			g.Expect(byName).To(HaveKeyWithValue(nodeletExtension, testNodeletDigest))
			g.Expect(byName).To(HaveKeyWithValue(guestAgentExtension, testGuestAgentDigest))

			// The update windows are the ones the operator configured.
			g.Expect(nc.Spec.UpdatePolicy.Windows).To(Equal([]internalv1alpha1.UpdateWindow{{From: "03:00", To: "06:00", Days: []string{"Mon"}}}))

			g.Expect(nc.Spec.RegistryPackagesProxy.AccessToken).NotTo(BeEmpty())

			// This config replaces the bootstrap one wholesale: kubelet does not
			// start without kernel.panic.
			g.Expect(nc.Spec.Kernel.Sysctl).To(HaveKeyWithValue("kernel.panic", internalv1alpha1.SysctlValue("10")))
			g.Expect(nc.Spec.Kernel.Sysctl).To(HaveKeyWithValue("kernel.panic_on_oops", internalv1alpha1.SysctlValue("1")))
			g.Expect(nc.Spec.Kubelet.ExternalCloudProvider).To(BeTrue())

			// The object is owned by its node, so it is collected with it.
			g.Expect(nc.OwnerReferences).To(HaveLen(1))
			g.Expect(nc.OwnerReferences[0].Kind).To(Equal("Node"))
			g.Expect(nc.OwnerReferences[0].Name).To(Equal(nodeName))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	It("re-renders the nodes of a group when the group changes", func(ctx context.Context) {
		ngName := testenv.UniqueName("workers-imm")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName, func(ng *deckhousev1.NodeGroup) {
			ng.Spec.Kubelet = &deckhousev1.KubeletSpec{MaxPods: ptr.To[int32](110)}
		})
		nodeName := testenv.UniqueName("node")
		createNode(ctx, nodeName, ngName)

		Eventually(func(g Gomega) {
			g.Expect(getNodeConfig(ctx, g, nodeName).Spec.Kubelet.MaxPods).To(Equal(110))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		By("raising maxPods on the NodeGroup")
		setMaxPods(ctx, ngName, 200)

		Eventually(func(g Gomega) {
			g.Expect(getNodeConfig(ctx, g, nodeName).Spec.Kubelet.MaxPods).To(Equal(200))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	// User story: As a cluster operator, I want a Deckhouse Engine node that the
	// fencing watchdog took down to stay down, as a Mutable node does, so that it
	// does not come back while the cluster is deleting it and evicting its pods.
	It("keeps the nodes of a fenced group down after a panic and gives the delay back when fencing is off", func(ctx context.Context) {
		ngName := testenv.UniqueName("workers-imm")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName)
		nodeName := testenv.UniqueName("node")
		createNode(ctx, nodeName, ngName)

		expectKernelPanic := func(want internalv1alpha1.SysctlValue) {
			GinkgoHelper()
			Eventually(func(g Gomega) {
				sysctl := getNodeConfig(ctx, g, nodeName).Spec.Kernel.Sysctl
				g.Expect(sysctl).To(HaveKeyWithValue("kernel.panic", want))
				// kubelet does not start without it, whatever fencing does.
				g.Expect(sysctl).To(HaveKeyWithValue("kernel.panic_on_oops", internalv1alpha1.SysctlValue("1")))
			}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
		}

		expectKernelPanic("10")

		By("enabling fencing on the NodeGroup")
		patchNodeGroup(ctx, ngName, func(ng *deckhousev1.NodeGroup) {
			ng.Spec.Fencing = &deckhousev1.FencingSpec{Mode: deckhousev1.FencingModeSlow}
		})
		expectKernelPanic("0")

		By("switching fencing to Disabled")
		patchNodeGroup(ctx, ngName, func(ng *deckhousev1.NodeGroup) {
			ng.Spec.Fencing = &deckhousev1.FencingSpec{Mode: deckhousev1.FencingModeDisabled}
		})
		expectKernelPanic("10")

		By("enabling the Critical mode")
		patchNodeGroup(ctx, ngName, func(ng *deckhousev1.NodeGroup) {
			ng.Spec.Fencing = &deckhousev1.FencingSpec{Mode: deckhousev1.FencingModeCritical}
		})
		expectKernelPanic("0")

		By("removing fencing from the NodeGroup")
		patchNodeGroup(ctx, ngName, func(ng *deckhousev1.NodeGroup) { ng.Spec.Fencing = nil })
		expectKernelPanic("10")
	})

	// User story: As a cluster operator, I want the extension I asked for to reach
	// my nodes when I write the request and again when I change it, so that a
	// rebuilt image is one edit away.
	It("re-renders the nodes of a group when a NodeExtensionRequest changes", func(ctx context.Context) {
		ngName := testenv.UniqueName("workers-imm")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName)
		nodeName := testenv.UniqueName("node")
		createNode(ctx, nodeName, ngName)

		Eventually(func(g Gomega) {
			g.Expect(getNodeConfig(ctx, g, nodeName).Spec.Extensions).To(HaveLen(5))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		By("asking for a system extension on the group, with no registry-packages-proxy running")
		ner := &v1alpha1.NodeExtensionRequest{
			ObjectMeta: metav1.ObjectMeta{Name: testenv.UniqueName("ext")},
			Spec: v1alpha1.NodeExtensionRequestSpec{
				Extension: v1alpha1.NodeExtension{
					Name: testRequestedSysextName, Digest: testRequestedSysextDigest, Kind: v1alpha1.ExtensionKindSystemExtension,
				},
				NodeGroupSelector: v1alpha1.NodeGroupSelector{MatchNames: []string{ngName}},
			},
		}
		Expect(k8sClient.Create(ctx, ner)).To(Succeed())
		DeferCleanup(func(ctx context.Context) { _ = k8sClient.Delete(ctx, ner) })

		Eventually(func(g Gomega) {
			g.Expect(extensionDigests(getNodeConfig(ctx, g, nodeName))).
				To(HaveKeyWithValue(testRequestedSysextName, testRequestedSysextDigest))

			// The same pass reports the verdict back on the request; no agent runs
			// here to install it, so the node still owes an answer.
			fresh := &v1alpha1.NodeExtensionRequest{}
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: ner.Name}, fresh)).To(Succeed())
			g.Expect(fresh.Status.MatchedNodeGroups).To(ConsistOf(ngName))
			g.Expect(meta.IsStatusConditionTrue(fresh.Status.Conditions, acceptedConditionType)).To(BeTrue())
			g.Expect(fresh.Status.Phase).To(Equal(phasePending))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		By("pointing the request at a rebuilt image")
		patch := client.MergeFrom(ner.DeepCopy())
		ner.Spec.Extension.Digest = testRequestedSysextRebuiltDigest
		Expect(k8sClient.Patch(ctx, ner, patch)).To(Succeed())

		Eventually(func(g Gomega) {
			g.Expect(extensionDigests(getNodeConfig(ctx, g, nodeName))).
				To(HaveKeyWithValue(testRequestedSysextName, testRequestedSysextRebuiltDigest))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	// The request is written with spec.extension: an object in the old shape is refused
	// rather than stored with nothing to install. Plain fields, whatever the Go type knows.
	It("refuses a NodeExtensionRequest written with spec.sysext", func(ctx context.Context) {
		old := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "deckhouse.io/v1alpha1",
			"kind":       "NodeExtensionRequest",
			"metadata":   map[string]any{"name": testenv.UniqueName("old-shape")},
			"spec": map[string]any{
				"sysext": map[string]any{"name": testRequestedSysextName, "digest": testRequestedSysextDigest},
			},
		}}
		Expect(k8sClient.Create(ctx, old)).To(MatchError(ContainSubstring("spec.extension: Required value")))
	})

	// The requester names the kind, one of the two: the API server refuses a request that
	// leaves it to be guessed. Plain fields, whatever the Go type knows.
	It("refuses a NodeExtensionRequest without one of the two kinds", func(ctx context.Context) {
		request := func(extension map[string]any) *unstructured.Unstructured {
			return &unstructured.Unstructured{Object: map[string]any{
				"apiVersion": "deckhouse.io/v1alpha1",
				"kind":       "NodeExtensionRequest",
				"metadata":   map[string]any{"name": testenv.UniqueName("kind")},
				"spec":       map[string]any{"extension": extension},
			}}
		}
		Expect(k8sClient.Create(ctx, request(map[string]any{
			"name": testRequestedSysextName, "digest": testRequestedSysextDigest,
		}))).To(MatchError(ContainSubstring("spec.extension.kind: Required value")))
		Expect(k8sClient.Create(ctx, request(map[string]any{
			"name": testRequestedSysextName, "digest": testRequestedSysextDigest, "kind": "Image",
		}))).To(MatchError(ContainSubstring("spec.extension.kind: Unsupported value")))
	})
	// User story: As a platform module, I want the static pod I publish to reach
	// the nodes of the groups I name and to be told what those nodes made of it,
	// so that a pod running before the API server answers is still something the
	// cluster can see.
	It("delivers a NodeStaticPodRequest to the nodes of a group and reports it back", func(ctx context.Context) {
		ngName := testenv.UniqueName("workers-imm")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName)
		nodeName := testenv.UniqueName("node")
		createNode(ctx, nodeName, ngName)

		// nodelet owns registry.d until a registry module says otherwise.
		Eventually(func(g Gomega) {
			nc := getNodeConfig(ctx, g, nodeName)
			g.Expect(nc.Spec.StaticPods).To(BeEmpty())
			g.Expect(nc.Spec.ContainerRuntime.RegistryConfigOwner).To(BeEmpty())
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		By("publishing a static pod for the group")
		// Named what the registry module names its agent, because the second half of
		// this story is who owns registry.d and the platform recognises the agent by
		// this name. Deleted with the spec, so the fixed name collides with nothing.
		request := &v1alpha1.NodeStaticPodRequest{
			ObjectMeta: metav1.ObjectMeta{Name: registryAgentStaticPodName},
			Spec: v1alpha1.NodeStaticPodRequestSpec{
				NodeGroupSelector: v1alpha1.NodeGroupSelector{MatchNames: []string{ngName}},
			},
		}
		request.Spec.Manifest = "apiVersion: v1\nkind: Pod\nmetadata:\n  name: " + request.Name +
			"\n  namespace: d8-system\nspec:\n  hostNetwork: true\n  containers:\n  - name: agent\n" +
			"    image: deckhouse.local/images:registry-agent\n"
		Expect(k8sClient.Create(ctx, request)).To(Succeed())
		DeferCleanup(func(ctx context.Context) { _ = k8sClient.Delete(ctx, request) })

		Eventually(func(g Gomega) {
			nc := getNodeConfig(ctx, g, nodeName)
			g.Expect(nc.Spec.StaticPods).To(HaveLen(1))
			g.Expect(nc.Spec.StaticPods[0].Name).To(Equal(request.Name))
			g.Expect(nc.Spec.StaticPods[0].Manifest).To(Equal(request.Spec.Manifest),
				"the manifest reaches the node byte for byte")

			// The same pass reports the outcome back on the object.
			fresh := &v1alpha1.NodeStaticPodRequest{}
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: request.Name}, fresh)).To(Succeed())
			g.Expect(fresh.Status.MatchedNodeGroups).To(ConsistOf(ngName))
			g.Expect(meta.IsStatusConditionTrue(fresh.Status.Conditions, acceptedConditionType)).To(BeTrue())
			// No agent runs here to write the manifest, so the node owes an answer.
			g.Expect(fresh.Status.Phase).To(Equal(phasePending))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		By("handing containerd's registry.d to the registry module's agent")
		// It takes both halves. The `agent` key of the configuration that module
		// writes for bashible is the intent, and nothing on the object says it: who
		// owns that directory follows from which modules are enabled. But a node
		// config is rendered for Immutable groups only, where the agent arrives as a
		// static pod or not at all — so the node releases registry.d when it has the
		// agent the intent is about, and not before.
		bashibleConfig := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Namespace: "d8-system", Name: "registry-bashible-config"},
			Data: map[string][]byte{
				"config": []byte("agent:\n  endpoint: 127.0.0.1:5001\nmode: Managed\n"),
			},
		}
		Expect(k8sClient.Create(ctx, bashibleConfig)).To(Succeed())
		DeferCleanup(func(ctx context.Context) { _ = k8sClient.Delete(ctx, bashibleConfig) })

		Eventually(func(g Gomega) {
			nc := getNodeConfig(ctx, g, nodeName)
			g.Expect(nc.Spec.ContainerRuntime.RegistryConfigOwner).To(Equal(internalv1alpha1.RegistryConfigOwnerRegistryAgent))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		By("narrowing the static pod to another group")
		patch := client.MergeFrom(request.DeepCopy())
		request.Spec.NodeGroupSelector.MatchNames = []string{"somebody-else"}
		Expect(k8sClient.Patch(ctx, request, patch)).To(Succeed())

		Eventually(func(g Gomega) {
			nc := getNodeConfig(ctx, g, nodeName)
			g.Expect(nc.Spec.StaticPods).To(BeEmpty())
			g.Expect(nc.Spec.ContainerRuntime.RegistryConfigOwner).To(BeEmpty(),
				"a node with no agent on it keeps writing its own registry.d")
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		By("giving the group its agent back")
		patch = client.MergeFrom(request.DeepCopy())
		request.Spec.NodeGroupSelector.MatchNames = []string{ngName}
		Expect(k8sClient.Patch(ctx, request, patch)).To(Succeed())

		Eventually(func(g Gomega) {
			nc := getNodeConfig(ctx, g, nodeName)
			g.Expect(nc.Spec.ContainerRuntime.RegistryConfigOwner).To(Equal(internalv1alpha1.RegistryConfigOwnerRegistryAgent))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		By("taking registry.d back when the agent mode is switched off")
		Expect(k8sClient.Delete(ctx, bashibleConfig)).To(Succeed())

		Eventually(func(g Gomega) {
			nc := getNodeConfig(ctx, g, nodeName)
			g.Expect(nc.Spec.ContainerRuntime.RegistryConfigOwner).To(BeEmpty())
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	// User story: As a platform module, I want two objects that ask for the same
	// pod to be settled for me, so that a second module publishing the same
	// manifest costs one refused object instead of every static pod on the node.
	//
	// Both entries would carry one namespace/metadata.name into one NodeConfig,
	// and the node keeps whichever entry comes first — so which pod runs would
	// follow the order of the entries, not the age of the objects.
	It("refuses the younger of two NodeStaticPodRequests asking for one pod", func(ctx context.Context) {
		ngName := testenv.UniqueName("workers-imm")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName)
		nodeName := testenv.UniqueName("node")
		createNode(ctx, nodeName, ngName)

		// One pod, asked for twice. The names are chosen so the winner is the same
		// whichever way the contest is decided: envtest stamps creationTimestamp
		// to the second, so two objects created back to back may well share one,
		// and the tie is then broken by name — "aaa" is both the older and the
		// lesser, so there is nothing for this spec to race on.
		manifest := "apiVersion: v1\nkind: Pod\nmetadata:\n  name: shared-agent\n  namespace: d8-system\n" +
			"spec:\n  hostNetwork: true\n  containers:\n  - name: agent\n    image: deckhouse.local/images:registry-agent\n"

		publish := func(base string) *v1alpha1.NodeStaticPodRequest {
			object := &v1alpha1.NodeStaticPodRequest{
				ObjectMeta: metav1.ObjectMeta{Name: testenv.UniqueName(base)},
				Spec: v1alpha1.NodeStaticPodRequestSpec{
					NodeGroupSelector: v1alpha1.NodeGroupSelector{MatchNames: []string{ngName}},
					Manifest:          manifest,
				},
			}
			Expect(k8sClient.Create(ctx, object)).To(Succeed())
			DeferCleanup(func(ctx context.Context) { _ = k8sClient.Delete(ctx, object) })
			return object
		}

		winner := publish("aaa-first")
		loser := publish("bbb-second")

		Eventually(func(g Gomega) {
			// Exactly one entry reaches the node, and it is the older object's.
			nc := getNodeConfig(ctx, g, nodeName)
			g.Expect(nc.Spec.StaticPods).To(HaveLen(1))
			g.Expect(nc.Spec.StaticPods[0].Name).To(Equal(winner.Name))

			// The loser is told why, on the only channel it has.
			fresh := &v1alpha1.NodeStaticPodRequest{}
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: loser.Name}, fresh)).To(Succeed())
			g.Expect(fresh.Status.Phase).To(Equal(phaseDegraded))
			condition := meta.FindStatusCondition(fresh.Status.Conditions, acceptedConditionType)
			g.Expect(condition).NotTo(BeNil())
			g.Expect(condition.Reason).To(Equal(reasonConflict))
			g.Expect(condition.Message).To(ContainSubstring("d8-system/shared-agent"))
			g.Expect(condition.Message).To(ContainSubstring(winner.Name))

			// And the winner is unbothered by the contest it won.
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: winner.Name}, fresh)).To(Succeed())
			g.Expect(meta.IsStatusConditionTrue(fresh.Status.Conditions, acceptedConditionType)).To(BeTrue())
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		By("withdrawing the older object")
		Expect(k8sClient.Delete(ctx, winner)).To(Succeed())

		// The pod is free again, so the object that lost it takes it over. Nothing
		// has to be re-published: losing a contest is not a terminal state.
		Eventually(func(g Gomega) {
			nc := getNodeConfig(ctx, g, nodeName)
			g.Expect(nc.Spec.StaticPods).To(HaveLen(1))
			g.Expect(nc.Spec.StaticPods[0].Name).To(Equal(loser.Name))

			fresh := &v1alpha1.NodeStaticPodRequest{}
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: loser.Name}, fresh)).To(Succeed())
			g.Expect(meta.IsStatusConditionTrue(fresh.Status.Conditions, acceptedConditionType)).To(BeTrue())
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	// User story: As a cluster operator, I want an object whose name my nodes
	// cannot take to be refused on the object, so that one typo costs one static
	// pod rather than every node's whole configuration.
	//
	// A CR name is a DNS subdomain, spec.staticPods[].name is a DNS label: the API
	// server admits "foo.bar" and every node it reached would refuse the NodeConfig
	// whole, so one typo would cost every node of the group its whole configuration.
	It("refuses a NodeStaticPodRequest whose name the node config would not take", func(ctx context.Context) {
		ngName := testenv.UniqueName("workers-imm")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName)
		nodeName := testenv.UniqueName("node")
		createNode(ctx, nodeName, ngName)

		By("publishing an object named like a DNS subdomain")
		request := &v1alpha1.NodeStaticPodRequest{
			ObjectMeta: metav1.ObjectMeta{Name: testenv.UniqueName("foo") + ".bar"},
			Spec: v1alpha1.NodeStaticPodRequestSpec{
				NodeGroupSelector: v1alpha1.NodeGroupSelector{MatchNames: []string{ngName}},
				Manifest: "apiVersion: v1\nkind: Pod\nmetadata:\n  name: subdomain-agent\n  namespace: d8-system\n" +
					"spec:\n  hostNetwork: true\n  containers:\n  - name: agent\n    image: deckhouse.local/images:registry-agent\n",
			},
		}
		Expect(k8sClient.Create(ctx, request)).To(Succeed())
		DeferCleanup(func(ctx context.Context) { _ = k8sClient.Delete(ctx, request) })

		Eventually(func(g Gomega) {
			// The node still gets a config, and it carries no static pod.
			nc := getNodeConfig(ctx, g, nodeName)
			g.Expect(nc.Spec.StaticPods).To(BeEmpty())

			fresh := &v1alpha1.NodeStaticPodRequest{}
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: request.Name}, fresh)).To(Succeed())
			g.Expect(fresh.Status.Phase).To(Equal(phaseDegraded))
			condition := meta.FindStatusCondition(fresh.Status.Conditions, acceptedConditionType)
			g.Expect(condition).NotTo(BeNil())
			g.Expect(condition.Reason).To(Equal(reasonInvalidName))
			g.Expect(condition.Message).To(ContainSubstring(request.Name))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	// User story: As a cluster operator, I want to be told when a setting I wrote
	// is not the setting my nodes get, so that a group running something I did
	// not configure is visible instead of silent.
	It("says on the NodeGroup which settings it had to clamp", func(ctx context.Context) {
		ngName := testenv.UniqueName("workers-clamped")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName, func(ng *deckhousev1.NodeGroup) {
			// Above anything the pod subnet can ask for, so the API server has to
			// take the ceiling itself; RollingUpdate has no counterpart on a node
			// that is replaced rather than updated in place.
			ng.Spec.Kubelet = &deckhousev1.KubeletSpec{MaxPods: ptr.To[int32](1500)}
			ng.Spec.Disruptions = &deckhousev1.DisruptionsSpec{ApprovalMode: deckhousev1.DisruptionApprovalModeRollingUpdate}
		})
		// A taint with no effect, which the NodeGroup CRD takes because it leaves
		// effect optional. Written raw: a typed client always serializes the empty
		// effect, which the enum then refuses — only YAML gets one in.
		Expect(k8sClient.Patch(ctx, &deckhousev1.NodeGroup{ObjectMeta: metav1.ObjectMeta{Name: ngName}},
			client.RawPatch(types.MergePatchType,
				[]byte(`{"spec":{"nodeTemplate":{"taints":[{"key":"dedicated","value":"frontend"}]}}}`)))).To(Succeed())

		nodeName := testenv.UniqueName("node")
		createNode(ctx, nodeName, ngName)

		Eventually(func(g Gomega) {
			nc := getNodeConfig(ctx, g, nodeName)
			// Clamped to the ceiling, which the CRD takes and which is the top of
			// the bashible ladder: a lower one had immutable nodes advertise half
			// the pods of the bashible nodes beside them on a /21 cluster.
			g.Expect(nc.Spec.Kubelet.MaxPods).To(Equal(1000))
			g.Expect(nc.Spec.UpdatePolicy.Mode).To(Equal(string(deckhousev1.DisruptionApprovalModeAutomatic)))

			messages := clampWarnings(ctx, g, ngName)
			g.Expect(messages).To(ContainElement(ContainSubstring("maxPods")))
			g.Expect(messages).To(ContainElement(ContainSubstring("approvalMode")))
			// The taint kubelet cannot register a node with: named, so the
			// operator knows which one the nodes did not get.
			g.Expect(messages).To(ContainElement(ContainSubstring("dedicated")))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	// User story: As a cluster operator, I want my immutable nodes to advertise
	// the same pod capacity as the bashible nodes beside them, so that the
	// scheduler is not told two different things about one cluster.
	It("takes the pod ceiling from the pod subnet, as bashible does", func(ctx context.Context) {
		ngName := testenv.UniqueName("workers-maxpods")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName)
		nodeName := testenv.UniqueName("node")
		createNode(ctx, nodeName, ngName)

		// The suite's cluster gives each node a /23 of the pod subnet, which is
		// 250 pods for a bashible node — so it is 250 here too, not the flat 120
		// of a NodeConfig with nothing configured.
		Eventually(func(g Gomega) {
			g.Expect(getNodeConfig(ctx, g, nodeName).Spec.Kubelet.MaxPods).To(Equal(250))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	It("renders a NodeConfig for a group that has no status yet", func(ctx context.Context) {
		ngName := testenv.UniqueName("workers-fresh")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName)

		// A brand new group has no status.kubernetesVersion: the version has to
		// come from the cluster configuration, or the first node of a group
		// would never get its config.
		ng := &deckhousev1.NodeGroup{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: ngName}, ng)).To(Succeed())
		ng.Status.KubernetesVersion = ""
		Expect(k8sClient.Status().Update(ctx, ng)).To(Succeed())

		nodeName := testenv.UniqueName("node")
		createNode(ctx, nodeName, ngName)

		Eventually(func(g Gomega) {
			nc := getNodeConfig(ctx, g, nodeName)
			byName := map[string]string{}
			for _, ext := range nc.Spec.Extensions {
				byName[ext.Name] = ext.Digest
			}
			g.Expect(byName).To(HaveKeyWithValue(kubeletExtension, testKubeletDigest))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	// User story: As a cluster operator, I want a change to a NodeGroup to reach
	// its immutable nodes a few at a time, so that one bad setting cannot take
	// the whole group down at once — however many nodes the group has, and
	// whether or not their agents ever report back. Silence on a spec nobody
	// publishes any more does not hold a slot (the group would never get the
	// edit that fixes it), but the node that takes the edit does.
	DescribeTable("rolling a NodeGroup change through the group",
		func(ctx context.Context, nodeCount int, preReportApplied bool) {
			ngName := testenv.UniqueName("workers-roll")
			testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName, func(ng *deckhousev1.NodeGroup) {
				ng.Spec.Kubelet = &deckhousev1.KubeletSpec{MaxPods: ptr.To[int32](110)}
			})

			nodes := make([]string, 0, nodeCount)
			for range nodeCount {
				name := testenv.UniqueName("node")
				createNode(ctx, name, ngName)
				nodes = append(nodes, name)
			}

			// Every node is configured on arrival: a node without a config has
			// nothing to run on, so it never waits for a slot.
			Eventually(func(g Gomega) {
				for _, name := range nodes {
					g.Expect(getNodeConfig(ctx, g, name).Spec.Kubelet.MaxPods).To(Equal(110))
				}
			}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
			if preReportApplied {
				for _, name := range nodes {
					reportApplied(ctx, name)
				}
			}

			By("raising maxPods on the NodeGroup, which drifts every node at once")
			setMaxPods(ctx, ngName, 200)

			// One node takes the change; the rest keep the config they have
			// until it reports back, however silent they are themselves.
			Eventually(func(g Gomega) {
				g.Expect(updatedNodes(ctx, g, nodes...)).To(Equal(1))
			}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
			Consistently(func(g Gomega) {
				g.Expect(updatedNodes(ctx, g, nodes...)).To(Equal(1))
			}, testenv.NegativeCheckDuration, testenv.EventuallyPoll).Should(Succeed())

			By("the node that took it reporting the spec it was given")
			reportMovedNode(ctx, nodes...)

			// The next node takes it and holds the slot in its turn: the change
			// walks the group, one proof at a time, instead of arriving
			// everywhere at once.
			Eventually(func(g Gomega) {
				g.Expect(updatedNodes(ctx, g, nodes...)).To(Equal(2))
			}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
			Consistently(func(g Gomega) {
				g.Expect(updatedNodes(ctx, g, nodes...)).To(Equal(2))
			}, testenv.NegativeCheckDuration, testenv.EventuallyPoll).Should(Succeed())
		},
		Entry("two nodes that have proved the config they hold", 2, true),
		// One NodeGroup edit drifts every node at once inside a single pass; the
		// group is listed once, so only the pass counting what it already handed
		// out keeps the nodes after the first from passing the same gate.
		Entry("three nodes drifted by a single pass", 3, true),
		// An absent, outdated or broken agent looks exactly like this from here:
		// a node that never reports the spec applied.
		Entry("three nodes whose agents never report", 3, false),
	)

	// User story: as an operator whose whole group broke on a bad release, I want
	// the fix to reach it. Measured twice on zykov-ab-57a656c4: two workers on
	// generation 1 while the master was on 5, and only raising maxConcurrent moved
	// them.
	It("delivers a new spec to a group where no node has converged", func(ctx context.Context) {
		ngName := testenv.UniqueName("workers-wedged")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName)

		first := testenv.UniqueName("node")
		second := testenv.UniqueName("node")
		createNode(ctx, first, ngName)
		createNode(ctx, second, ngName)

		// Both nodes report the published spec as not applied — a bad release, a
		// registry outage, anything that lands on the whole group at once.
		for _, name := range []string{first, second} {
			Eventually(func(g Gomega) {
				nc := getNodeConfig(ctx, g, name)
				meta.SetStatusCondition(&nc.Status.Conditions, metav1.Condition{
					Type: internalv1alpha1.NodeConfigConditionTypeConfigurationApplied, Status: metav1.ConditionFalse,
					Reason: "RollbackFailed", Message: "the previous configuration could not be restored",
				})
				nc.Status.AppliedGeneration = 0
				g.Expect(k8sClient.Status().Update(ctx, nc)).To(Succeed())
			}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
		}

		By("the release publishing the cure")
		setContainerdDigest(ctx, testContainerdRebuiltDigest)

		curedNodes := func(g Gomega) int {
			cured := 0
			for _, name := range []string{first, second} {
				if digestOf(getNodeConfig(ctx, g, name), containerdExtension) == testContainerdRebuiltDigest {
					cured++
				}
			}
			return cured
		}

		Eventually(func(g Gomega) {
			g.Expect(curedNodes(g)).To(Equal(1),
				"exactly one node of a wedged group must get the cure: none means the group is locked, both means the gate is gone")
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
		// The cure is still a change under test: the node that took it holds the
		// slot until it proves it, so the second node waits its turn.
		Consistently(func(g Gomega) {
			g.Expect(curedNodes(g)).To(Equal(1))
		}, testenv.NegativeCheckDuration, testenv.EventuallyPoll).Should(Succeed())
	})

	// bashible gives the approval to unhealthy nodes first: fixing what is broken
	// beats touching what works. Ported here for the same reason. The healthy node
	// is created first, so without the ordering it takes the only slot, never
	// reports back, and the broken one waits for a change that never arrives.
	It("gives the free slot to the unhealthy node first", func(ctx context.Context) {
		ngName := testenv.UniqueName("workers-priority")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName)

		healthy := testenv.UniqueName("node")
		broken := testenv.UniqueName("node")
		createNode(ctx, healthy, ngName)
		createNode(ctx, broken, ngName)
		heartbeat(ctx, healthy)

		Eventually(func(g Gomega) {
			node := &corev1.Node{}
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: broken}, node)).To(Succeed())
			patch := client.MergeFrom(node.DeepCopy())
			node.Status.Conditions = []corev1.NodeCondition{{
				Type:              corev1.NodeReady,
				Status:            corev1.ConditionFalse,
				Reason:            "KubeletNotReady",
				Message:           "kubelet stopped posting node status",
				LastHeartbeatTime: metav1.Now(),
			}}
			g.Expect(k8sClient.Status().Patch(ctx, node, patch)).To(Succeed())
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		// Both configured and settled first: a node that has just joined is given
		// its config without passing the gate at all, so publishing the change
		// before that has happened would test nothing.
		Eventually(func(g Gomega) {
			g.Expect(digestOf(getNodeConfig(ctx, g, healthy), containerdExtension)).To(Equal(testContainerdDigest))
			g.Expect(digestOf(getNodeConfig(ctx, g, broken), containerdExtension)).To(Equal(testContainerdDigest))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		By("the release publishing a change")
		setContainerdDigest(ctx, testContainerdRebuiltDigest)

		Eventually(func(g Gomega) {
			g.Expect(digestOf(getNodeConfig(ctx, g, broken), containerdExtension)).
				To(Equal(testContainerdRebuiltDigest), "the unhealthy node must be served first")
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
		// The broken node never reports back, so it holds the only slot: the
		// healthy one is left alone, which is the other half of serving the
		// broken one first.
		Consistently(func(g Gomega) {
			g.Expect(digestOf(getNodeConfig(ctx, g, healthy), containerdExtension)).To(Equal(testContainerdDigest))
		}, testenv.NegativeCheckDuration, testenv.EventuallyPoll).Should(Succeed())
	})

	// User story: As an operator, I want a release that ships a rebuilt system
	// extension to reach the fleet on its own. The digests ConfigMap used to be
	// read but not watched, so the new digest sat unnoticed until some unrelated
	// object moved — in a running cluster that is "whenever", since no resync
	// period is set.
	It("re-renders on a new release digest with nothing else moving", func(ctx context.Context) {
		ngName := testenv.UniqueName("workers-digest")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName)
		nodeName := testenv.UniqueName("node")
		createNode(ctx, nodeName, ngName)

		Eventually(func(g Gomega) {
			g.Expect(digestOf(getNodeConfig(ctx, g, nodeName), containerdExtension)).To(Equal(testContainerdDigest))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		By("the release publishing a rebuilt containerd and nothing else happening")
		setContainerdDigest(ctx, testContainerdRebuiltDigest)

		Eventually(func(g Gomega) {
			g.Expect(digestOf(getNodeConfig(ctx, g, nodeName), containerdExtension)).To(Equal(testContainerdRebuiltDigest))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	// User story: As an operator, I want a release that changes the platform's package
	// list to reach every bashible node on its own. The document is read from its own
	// ConfigMap, and with no resync period only a watch on it starts a pass.
	It("re-renders a bashible node on a new platform document with nothing else moving", func(ctx context.Context) {
		ngName := testenv.UniqueName("workers-platform")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName, managedByBashible(deckhousev1.NodeTypeCloudEphemeral))
		nodeName := testenv.UniqueName("node")
		createNode(ctx, nodeName, ngName)

		Eventually(func(g Gomega) {
			g.Expect(getNodeConfig(ctx, g, nodeName).Spec.Extensions).To(ContainElement(HaveField("Name", "which")))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
		generation := publishedGeneration(ctx, nodeName)

		// Settled first: publishing a config brings an all-nodes pass along, and one
		// landing after the write below would pass this spec without the watch.
		Consistently(func(g Gomega) {
			g.Expect(getNodeConfig(ctx, g, nodeName).Generation).To(Equal(generation))
		}, testenv.NegativeCheckDuration, testenv.EventuallyPoll).Should(Succeed())

		By("the release dropping a package from the platform document and nothing else happening")
		original := testenv.PlatformDocument()
		withoutWhich := strings.Replace(original, "  - name: which\n    digest: {{ .images.registrypackages.which223 }}\n", "", 1)
		Expect(withoutWhich).NotTo(Equal(original), "the shipped document no longer lists which")
		patchConfigMapKey(ctx, platformTemplatesConfigMapName, platformDocumentKey, withoutWhich)
		DeferCleanup(func(ctx context.Context) {
			patchConfigMapKey(ctx, platformTemplatesConfigMapName, platformDocumentKey, original)
		})

		Eventually(func(g Gomega) {
			g.Expect(getNodeConfig(ctx, g, nodeName).Spec.Extensions).NotTo(ContainElement(HaveField("Name", "which")))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	// User story: As an operator watching a rootfs update, I want to see how far
	// the node has got. The agent publishes that in status.osImage; a field the
	// CRD does not declare is not merely pruned — the node's whole status apply
	// is refused with "field not declared in schema", so it then reports nothing
	// at all. Measured on zykov-ab-57a656c4 (13.08.2026).
	It("keeps the rootfs update progress the node publishes", func(ctx context.Context) {
		ngName := testenv.UniqueName("workers-osimage-status")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName)
		nodeName := testenv.UniqueName("node")
		createNode(ctx, nodeName, ngName)

		Eventually(func(g Gomega) {
			nc := getNodeConfig(ctx, g, nodeName)
			nc.Status.OSImage = &internalv1alpha1.OSImageStatus{
				Digest:       testOSImageDigest,
				Slot:         "a",
				RootHash:     testRootHash,
				TrialDigest:  testContainerdRebuiltDigest,
				AttemptsLeft: 3,
				FailedDigest: testPauseDigest,
			}
			g.Expect(k8sClient.Status().Update(ctx, nc)).To(Succeed())
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		Eventually(func(g Gomega) {
			nc := getNodeConfig(ctx, g, nodeName)
			g.Expect(nc.Status.OSImage).NotTo(BeNil())
			g.Expect(*nc.Status.OSImage).To(Equal(internalv1alpha1.OSImageStatus{
				Digest:       testOSImageDigest,
				Slot:         "a",
				RootHash:     testRootHash,
				TrialDigest:  testContainerdRebuiltDigest,
				AttemptsLeft: 3,
				FailedDigest: testPauseDigest,
			}))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	// User story: As an operator with a large fleet, I want heartbeats to trigger
	// nothing. The old detection trick — moving an input nothing watches — is
	// gone with the watch above, so this asserts the contract itself: a heartbeat
	// leaves the rendered config, and its generation, untouched.
	It("does not re-render a node that only reported it is alive", func(ctx context.Context) {
		ngName := testenv.UniqueName("workers-heartbeat")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName)
		nodeName := testenv.UniqueName("node")
		createNode(ctx, nodeName, ngName)

		Eventually(func(g Gomega) {
			g.Expect(digestOf(getNodeConfig(ctx, g, nodeName), containerdExtension)).To(Equal(testContainerdDigest))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
		generation := publishedGeneration(ctx, nodeName)

		// Settled first: publishing a config is itself an event that brings an
		// all-nodes pass along, and this spec is about what happens when nothing
		// is happening.
		Consistently(func(g Gomega) {
			g.Expect(getNodeConfig(ctx, g, nodeName).Generation).To(Equal(generation))
		}, testenv.NegativeCheckDuration, testenv.EventuallyPoll).Should(Succeed())

		By("the node reporting it is still alive")
		heartbeat(ctx, nodeName)

		Consistently(func(g Gomega) {
			nc := getNodeConfig(ctx, g, nodeName)
			g.Expect(nc.Generation).To(Equal(generation))
			g.Expect(digestOf(nc, containerdExtension)).To(Equal(testContainerdDigest))
		}, testenv.NegativeCheckDuration, testenv.EventuallyPoll).Should(Succeed())
	})

	It("publishes the new systemType once the node runs the nodelet of the release", func(ctx context.Context) {
		ngName := testenv.UniqueName("workers-spelling")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName)
		nodeName := testenv.UniqueName("node")
		createNode(ctx, nodeName, ngName)

		generation := publishedGeneration(ctx, nodeName)

		By("the node applying its document, the nodelet not reported yet")
		reportApplied(ctx, nodeName)
		Consistently(func(g Gomega) {
			nc := getNodeConfig(ctx, g, nodeName)
			g.Expect(nc.Generation).To(Equal(generation))
			g.Expect(nc.Spec.SystemType).To(Equal(internalv1alpha1.SystemTypeLegacyImmutable))
		}, testenv.NegativeCheckDuration, testenv.EventuallyPoll).Should(Succeed())

		By("the node reporting the nodelet of this release installed")
		Eventually(func(g Gomega) {
			nc := getNodeConfig(ctx, g, nodeName)
			nc.Status.Extensions = []internalv1alpha1.ExtensionStatus{
				{Name: nodeletExtension, Digest: testNodeletDigest, State: extensionStateReady},
			}
			g.Expect(k8sClient.Status().Update(ctx, nc)).To(Succeed())
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		Eventually(func(g Gomega) {
			g.Expect(getNodeConfig(ctx, g, nodeName).Spec.SystemType).To(Equal(internalv1alpha1.SystemTypeDeckhouseEngine))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	// The gate decides from a list and then writes, so the list must be the API
	// server's: judged against a cache that has not caught up, every node sees
	// "nothing updating" and the whole group takes the change at once.
	It("judges the rollout by the group the API server holds, not by a stale cache", func(ctx context.Context) {
		ngName := testenv.UniqueName("workers-gate")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName, func(ng *deckhousev1.NodeGroup) {
			ng.Spec.Kubelet = &deckhousev1.KubeletSpec{MaxPods: ptr.To[int32](110)}
		})
		first := testenv.UniqueName("node")
		second := testenv.UniqueName("node")
		createNode(ctx, first, ngName)
		createNode(ctx, second, ngName)

		Eventually(func(g Gomega) {
			g.Expect(getNodeConfig(ctx, g, first).Spec.Kubelet.MaxPods).To(Equal(110))
			g.Expect(getNodeConfig(ctx, g, second).Spec.Kubelet.MaxPods).To(Equal(110))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
		reportApplied(ctx, first)
		reportApplied(ctx, second)

		// The group as a lagging cache still holds it: every node applied, nothing
		// updating.
		stale := staleGroupSnapshot(ctx, ngName)

		By("raising maxPods, which the controller hands to one of the two")
		setMaxPods(ctx, ngName, 200)

		var moved, waiting string
		Eventually(func(g Gomega) {
			moved, waiting = "", ""
			for _, name := range []string{first, second} {
				if getNodeConfig(ctx, g, name).Spec.Kubelet.MaxPods == 200 {
					moved = name
					continue
				}
				waiting = name
			}
			g.Expect(moved).NotTo(BeEmpty())
			g.Expect(waiting).NotTo(BeEmpty())
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		// The gate renders against the group as it now stands, so the node that
		// took the change reads as carrying the published spec unproven.
		ng := &deckhousev1.NodeGroup{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: ngName}, ng)).To(Succeed())
		gate := gateOver(stale)

		// One node is mid-update and maxConcurrent defaults to one: the other node
		// must wait, however applied the cache believes the group to be.
		// Each check reads the budget afresh — a budget is per pass.
		Eventually(func(g Gomega) {
			g.Expect(rolloutSlotFor(ctx, g, gate, ng, waiting)).To(BeFalse())
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		By("the node that took it reporting the spec it was given")
		reportApplied(ctx, moved)

		Eventually(func(g Gomega) {
			g.Expect(rolloutSlotFor(ctx, g, gate, ng, waiting)).To(BeTrue())
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	// User story: As a cluster operator, I want a node that must restart kubelet
	// to be drained first and to see that happening, so the workload leaves
	// before the interruption and I can tell what is done to the node and why.
	It("asks to interrupt a node through a NodeOperation", func(ctx context.Context) {
		ngName := testenv.UniqueName("workers-disrupt")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName)
		nodeName := testenv.UniqueName("node")
		createNode(ctx, nodeName, ngName)

		// A group of one is interrupted without a drain — there is nowhere for
		// its workload to go — so the group has to look bigger than that.
		ng := &deckhousev1.NodeGroup{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: ngName}, ng)).To(Succeed())
		ng.Status.Nodes = 2
		Expect(k8sClient.Status().Update(ctx, ng)).To(Succeed())

		generation := publishedGeneration(ctx, nodeName)

		By("the agent reporting it cannot apply the config without an interruption")
		requestDisruption(ctx, nodeName, generation)

		// The answer is an operation naming the node and the revision it
		// covers — the same object an operator would create by hand.
		var op *v1alpha1.NodeOperation
		Eventually(func(g Gomega) {
			op = findOperation(ctx, g, nodeName)
			g.Expect(op).NotTo(BeNil())
			g.Expect(op.Spec.Type).To(Equal(v1alpha1.NodeOperationTypeDisruption))
			g.Expect(op.Spec.ConfigGeneration).To(HaveValue(Equal(generation)))
			g.Expect(op.Spec.Drain.Skip).To(BeFalse())
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		// The operation evicts the workload itself and says so: the request on
		// the node carries its identity, and no second operation appears.
		node := &corev1.Node{}
		Eventually(func(g Gomega) {
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: nodeName}, node)).To(Succeed())
			g.Expect(node.Annotations).To(HaveKeyWithValue(nodecommon.DrainingAnnotation, "node-operation/"+string(op.UID)))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		Consistently(func(g Gomega) {
			g.Expect(findOperation(ctx, g, nodeName).Status.Phase).NotTo(Equal(v1alpha1.NodeOperationPhaseInProgress))
			ops := &v1alpha1.NodeOperationList{}
			g.Expect(k8sClient.List(ctx, ops, client.MatchingFields{v1alpha1.NodeOperationNodeNameField: nodeName})).To(Succeed())
			g.Expect(ops.Items).To(ConsistOf(HaveField("Name", op.Name)))
		}, testenv.NegativeCheckDuration, testenv.EventuallyPoll).Should(Succeed())

		By("the drain finishing")
		Eventually(func(g Gomega) {
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: nodeName}, node)).To(Succeed())
			// The answer echoes the request, the way the draining controller
			// does: the annotation names which operation asked, so a finished
			// one cannot erase a live sibling's request.
			node.Annotations[nodecommon.DrainedAnnotation] = node.Annotations[nodecommon.DrainingAnnotation]
			delete(node.Annotations, nodecommon.DrainingAnnotation)
			node.Spec.Unschedulable = true
			g.Expect(k8sClient.Update(ctx, node)).To(Succeed())
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		// The eviction finishing is what lets the operation hand the node over.
		Eventually(func(g Gomega) {
			fresh := &v1alpha1.NodeOperation{}
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: op.Name}, fresh)).To(Succeed())
			g.Expect(fresh.Status.Phase).To(Equal(v1alpha1.NodeOperationPhaseInProgress))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		By("the node taking the operation and reporting it done")
		// The node holds DisruptionApproved True while it works under the operation.
		Eventually(func(g Gomega) {
			nc := getNodeConfig(ctx, g, nodeName)
			meta.SetStatusCondition(&nc.Status.Conditions, metav1.Condition{
				Type: internalv1alpha1.NodeConfigConditionTypeDisruptionApproved, Status: metav1.ConditionTrue, Reason: "Approved",
				Message: "approved by NodeOperation " + op.Name, ObservedGeneration: generation,
			})
			g.Expect(k8sClient.Status().Update(ctx, nc)).To(Succeed())
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
		// The node writes its NodeReported condition alone; node-manager derives the phase.
		Eventually(func(g Gomega) {
			done := findOperation(ctx, g, nodeName)
			meta.SetStatusCondition(&done.Status.Conditions, metav1.Condition{
				Type:    "NodeReported",
				Status:  metav1.ConditionTrue,
				Reason:  "Succeeded",
				Message: "the node applied the configuration",
			})
			g.Expect(k8sClient.Status().Update(ctx, done)).To(Succeed())
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		// The node goes back to the scheduler, and the finished operation stays
		// as the record of what happened.
		Eventually(func(g Gomega) {
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: nodeName}, node)).To(Succeed())
			g.Expect(node.Spec.Unschedulable).To(BeFalse())
			g.Expect(node.Annotations).NotTo(HaveKey(nodecommon.DrainingAnnotation))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
		// A node that applied the revision asks for nothing more, so no second window follows.
		Consistently(func(g Gomega) {
			g.Expect(approvals(ctx, g, nodeName)).To(ConsistOf(HaveField("Name", op.Name)))
		}, testenv.NegativeCheckDuration, testenv.EventuallyPoll).Should(Succeed())
	})

	// User story: As a cluster operator, I want one interruption per change, so a
	// node is not drained twice — once for a revision it was already moved off
	// and can never report done, and once for the one it actually runs.
	It("does not ask to interrupt a node for a revision it has already left", func(ctx context.Context) {
		// Manual first, so the node can be left asking for an interruption that
		// nothing has answered — the state the same pass then publishes a new
		// revision over.
		ngName := testenv.UniqueName("workers-revision")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName, func(ng *deckhousev1.NodeGroup) {
			ng.Spec.Kubelet = &deckhousev1.KubeletSpec{MaxPods: ptr.To[int32](110)}
			ng.Spec.Disruptions = &deckhousev1.DisruptionsSpec{ApprovalMode: deckhousev1.DisruptionApprovalModeManual}
		})
		nodeName := testenv.UniqueName("node")
		createNode(ctx, nodeName, ngName)

		generation := publishedGeneration(ctx, nodeName)

		By("the agent asking to be interrupted for the config it has")
		requestDisruption(ctx, nodeName, generation)

		By("the operator raising maxPods and handing disruptions back to the cluster")
		patchNodeGroup(ctx, ngName, func(ng *deckhousev1.NodeGroup) {
			ng.Spec.Kubelet.MaxPods = ptr.To[int32](200)
			ng.Spec.Disruptions.ApprovalMode = deckhousev1.DisruptionApprovalModeAutomatic
		})

		var current int64
		Eventually(func(g Gomega) {
			nc := getNodeConfig(ctx, g, nodeName)
			g.Expect(nc.Spec.Kubelet.MaxPods).To(Equal(200))
			current = nc.Generation
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		// The node's status still points at the revision it was moved off; an
		// interruption for that one drains the node for a config nobody will
		// report done and holds it cordoned until the operation times out. In
		// Manual mode the request for it may exist, unapproved, but nothing acts on it.
		Consistently(func(g Gomega) {
			for _, op := range approvals(ctx, g, nodeName) {
				g.Expect(op.Spec.ConfigGeneration).NotTo(HaveValue(Equal(current)))
				g.Expect(op.Status.Phase).NotTo(Equal(v1alpha1.NodeOperationPhaseInProgress))
			}
			node := &corev1.Node{}
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: nodeName}, node)).To(Succeed())
			g.Expect(node.Annotations).NotTo(HaveKey(nodecommon.DrainingAnnotation))
		}, testenv.NegativeCheckDuration, testenv.EventuallyPoll).Should(Succeed())

		By("the agent asking again, for the revision it now has")
		requestDisruption(ctx, nodeName, current)

		Eventually(func(g Gomega) {
			var forCurrent []v1alpha1.NodeOperation
			for _, op := range approvals(ctx, g, nodeName) {
				if op.Spec.ConfigGeneration != nil && *op.Spec.ConfigGeneration == current {
					forCurrent = append(forCurrent, op)
				}
			}
			g.Expect(forCurrent).To(HaveLen(1))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	// User story: As a cluster operator, I want a disruption that failed to be
	// retried slowly, so that a node nothing can interrupt is not drained again
	// on every pass until somebody notices.
	It("waits before asking again to interrupt a node whose disruption failed", func(ctx context.Context) {
		ngName := testenv.UniqueName("workers-retry")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName)
		nodeName := testenv.UniqueName("node")
		createNode(ctx, nodeName, ngName)

		// A group of one is interrupted without a drain, which keeps this spec
		// about the retry rather than about the eviction.
		ng := &deckhousev1.NodeGroup{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: ngName}, ng)).To(Succeed())
		ng.Status.Nodes = 1
		Expect(k8sClient.Status().Update(ctx, ng)).To(Succeed())

		generation := publishedGeneration(ctx, nodeName)
		requestDisruption(ctx, nodeName, generation)

		var first string
		Eventually(func(g Gomega) {
			ops := approvals(ctx, g, nodeName)
			g.Expect(ops).To(HaveLen(1))
			first = ops[0].Name
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		By("the operation failing")
		failOperation(ctx, first)

		// The node goes on asking, so without a wait the very next pass mints
		// another approval and interrupts the node again for the same revision.
		touchNodeGroup(ctx, ngName)
		Consistently(func(g Gomega) {
			g.Expect(approvals(ctx, g, nodeName)).To(HaveLen(1))
		}, testenv.NegativeCheckDuration, testenv.EventuallyPoll).Should(Succeed())
	})

	// User story: As a cluster operator, I want node-manager to stay given up on a node once
	// its attempts are spent, so that the node is not interrupted once more each time it
	// reports that node-manager gave up. Retry keeps saying so: the node still asks.
	It("stays given up on a node whose three attempts failed", func(ctx context.Context) {
		ngName := testenv.UniqueName("workers-exhausted")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName)
		nodeName := testenv.UniqueName("node")
		createNode(ctx, nodeName, ngName)
		generation := publishedGeneration(ctx, nodeName)
		nc := getNodeConfig(ctx, Default, nodeName)

		By("three attempts failed")
		finishedAttempt(ctx, nc, v1alpha1.NodeOperationPhaseFailed, 3*time.Hour)
		finishedAttempt(ctx, nc, v1alpha1.NodeOperationPhaseFailed, 2*time.Hour)
		last := finishedAttempt(ctx, nc, v1alpha1.NodeOperationPhaseFailed, time.Hour)

		By("the node asking again for the same revision")
		requestDisruption(ctx, nodeName, generation)
		Eventually(func(g Gomega) {
			g.Expect(retryReasonOf(ctx, g, last.Name)).To(Equal("AttemptsExhausted"))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		By("the node reporting that node-manager gave up")
		Eventually(func(g Gomega) {
			fresh := getNodeConfig(ctx, g, nodeName)
			meta.SetStatusCondition(&fresh.Status.Conditions, metav1.Condition{
				Type: internalv1alpha1.NodeConfigConditionTypeDisruptionApproved, Status: metav1.ConditionFalse, Reason: internalv1alpha1.NodeConfigReasonAttemptsExhausted,
				Message: "3 of 3 attempts failed", ObservedGeneration: generation,
			})
			g.Expect(k8sClient.Status().Update(ctx, fresh)).To(Succeed())
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		Consistently(func(g Gomega) {
			g.Expect(retryReasonOf(ctx, g, last.Name)).To(Equal("AttemptsExhausted"))
			g.Expect(approvals(ctx, g, nodeName)).To(HaveLen(3))
		}, testenv.NegativeCheckDuration, testenv.EventuallyPoll).Should(Succeed())
	})

	// User story: As a cluster operator, I want a multi-homed node to register on
	// the network my cluster runs on, so that I never have to name an address
	// machine by machine.
	It("hands every node the internal networks the cluster was configured with", func(ctx context.Context) {
		ngName := testenv.UniqueName("workers-imm")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName)
		nodeName := testenv.UniqueName("node")
		createNode(ctx, nodeName, ngName)

		// A cloud cluster has no static configuration and a static one no
		// provider configuration, so a pass has to render with neither secret.
		Eventually(func(g Gomega) {
			nc := getNodeConfig(ctx, g, nodeName)

			g.Expect(nc.Spec.APIServerEndpoints).NotTo(BeEmpty(), "the node never got a config at all")
			g.Expect(nc.Spec.InternalNetworkCIDRs).To(BeEmpty())
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		By("the cluster being configured with its internal networks")
		writeStaticClusterConfiguration(ctx, "192.168.42.0/24", "172.16.16.0/24")
		// Nothing watches that secret, so the change lands on the next pass some
		// other event brings along.
		touchNodeGroup(ctx, ngName)

		Eventually(func(g Gomega) {
			g.Expect(getNodeConfig(ctx, g, nodeName).Spec.InternalNetworkCIDRs).
				To(Equal([]string{"192.168.42.0/24", "172.16.16.0/24"}))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	// User story: As a cluster operator, I want to name the interface the cluster
	// runs on when the subnets cannot tell, and to be refused the moment I name
	// two — a node joins the cluster on one address, never on two.
	It("takes one cluster interface and refuses two", func(ctx context.Context) {
		nodeName := testenv.UniqueName("multihomed")
		nc := &internalv1alpha1.NodeConfig{
			ObjectMeta: metav1.ObjectMeta{Name: nodeName},
			Spec: internalv1alpha1.NodeSpec{
				SystemType: internalv1alpha1.SystemTypeLegacyImmutable,
				NodeName:   nodeName,
				OSImage:    internalv1alpha1.OSImage{Digest: testOSImageDigest},
				Network: internalv1alpha1.Network{Interfaces: []internalv1alpha1.NetworkInterface{
					{Name: "eth0", Addresses: []string{"192.0.2.10/24"}, Cluster: true},
					{Name: "eth1", Addresses: []string{"198.51.100.10/24"}, Cluster: true},
				}},
			},
		}
		err := k8sClient.Create(ctx, nc)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("at most one interface"))

		nc.Spec.Network.Interfaces[1].Cluster = false
		Expect(k8sClient.Create(ctx, nc)).To(Succeed())
		DeferCleanup(func(ctx context.Context) { _ = k8sClient.Delete(ctx, nc) })
	})

	// User story: As a cluster operator, I want the token my machine minted for
	// its status port to survive being reconfigured, so that the one channel
	// left when a node loses the API does not close behind me.
	It("keeps the status token a machine published", func(ctx context.Context) {
		ngName := testenv.UniqueName("static-imm")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName, func(ng *deckhousev1.NodeGroup) {
			ng.Spec.NodeType = deckhousev1.NodeTypeStatic
			ng.Spec.CloudInstances = nil
		})
		nodeName := testenv.UniqueName("static")
		createNode(ctx, nodeName, ngName)

		published := &internalv1alpha1.NodeConfig{
			ObjectMeta: metav1.ObjectMeta{Name: nodeName},
			Spec: internalv1alpha1.NodeSpec{
				SystemType:  internalv1alpha1.SystemTypeLegacyImmutable,
				NodeName:    nodeName,
				OSImage:     internalv1alpha1.OSImage{Digest: testOSImageDigest},
				StatusToken: testStatusToken,
			},
		}
		Expect(k8sClient.Create(ctx, published)).To(Succeed())
		DeferCleanup(func(ctx context.Context) { _ = k8sClient.Delete(ctx, published) })

		Eventually(func(g Gomega) {
			nc := getNodeConfig(ctx, g, nodeName)

			g.Expect(nc.Spec.Kubelet.ClusterCABundle).NotTo(BeEmpty(), "the controller never rendered over the published config")
			g.Expect(nc.Spec.StatusToken).To(Equal(testStatusToken))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	// User story: As a cluster operator, I want a bootstrap token a machine copied
	// into its NodeConfig gone once the node is configured, so that every kubelet
	// reading NodeConfigs does not hold a token to join the cluster.
	It("removes a bootstrap token a machine published", func(ctx context.Context) {
		ngName := testenv.UniqueName("static-imm")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName, func(ng *deckhousev1.NodeGroup) {
			ng.Spec.NodeType = deckhousev1.NodeTypeStatic
			ng.Spec.CloudInstances = nil
		})
		nodeName := testenv.UniqueName("static")
		createNode(ctx, nodeName, ngName)

		published := &internalv1alpha1.NodeConfig{
			ObjectMeta: metav1.ObjectMeta{Name: nodeName},
			Spec: internalv1alpha1.NodeSpec{
				SystemType: internalv1alpha1.SystemTypeLegacyImmutable,
				NodeName:   nodeName,
				OSImage:    internalv1alpha1.OSImage{Digest: testOSImageDigest},
				Kubelet:    internalv1alpha1.Kubelet{BootstrapToken: "abcdef.0123456789abcdef"},
			},
		}
		Expect(k8sClient.Create(ctx, published)).To(Succeed())
		DeferCleanup(func(ctx context.Context) { _ = k8sClient.Delete(ctx, published) })

		Eventually(func(g Gomega) {
			nc := getNodeConfig(ctx, g, nodeName)

			g.Expect(nc.Spec.Kubelet.ClusterCABundle).NotTo(BeEmpty(), "the controller never rendered over the published config")
			g.Expect(nc.Spec.Kubelet.BootstrapToken).To(BeEmpty())
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	// User story: As a cluster operator, I want a control-plane restart to leave
	// the nodes of my immutable groups alone, so that upgrading or rebooting a
	// master does not walk a configuration change through the whole fleet.
	It("keeps the API server endpoints steady while an apiserver pod is not ready", func(ctx context.Context) {
		pod := createAPIServerPod(ctx, apiServerPodIP)
		endpoint := fmt.Sprintf("https://%s:%d", apiServerPodIP, apiserverPort)

		ngName := testenv.UniqueName("workers-endpoints")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName)
		nodeName := testenv.UniqueName("node")
		createNode(ctx, nodeName, ngName)

		// The pod is not ready and has never been: its address is published all
		// the same, because the alternative is a node spec that changes shape
		// every time an apiserver is restarted.
		Eventually(func(g Gomega) {
			g.Expect(getNodeConfig(ctx, g, nodeName).Spec.APIServerEndpoints).To(ContainElement(endpoint))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
		generation := publishedGeneration(ctx, nodeName)

		By("the apiserver pod becoming ready")
		Eventually(func(g Gomega) {
			fresh := &corev1.Pod{}
			g.Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(pod), fresh)).To(Succeed())
			fresh.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
			g.Expect(k8sClient.Status().Update(ctx, fresh)).To(Succeed())
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
		// Pods are not watched here, so the endpoints are recomputed on the next
		// pass whatever triggers it; the group is touched to bring that pass
		// forward rather than waiting for an agent heartbeat.
		touchNodeGroup(ctx, ngName)

		// Readiness is not part of the node's desired state, so the pass changed
		// nothing about the node: no new generation, and so no rollout slot and
		// no candidate interruption.
		Consistently(func(g Gomega) {
			nc := getNodeConfig(ctx, g, nodeName)
			g.Expect(nc.Spec.APIServerEndpoints).To(ContainElement(endpoint))
			g.Expect(nc.Generation).To(Equal(generation))
		}, testenv.NegativeCheckDuration, testenv.EventuallyPoll).Should(Succeed())

		// A master really going away: an evicted or deleted mirror pod keeps its
		// address to the end, so waiting for the object to disappear would keep
		// telling the nodes to talk to it.
		By("the apiserver pod being asked to go")
		Expect(k8sClient.Delete(ctx, pod, client.GracePeriodSeconds(0))).To(Succeed())
		touchNodeGroup(ctx, ngName)

		Eventually(func(g Gomega) {
			g.Expect(getNodeConfig(ctx, g, nodeName).Spec.APIServerEndpoints).NotTo(ContainElement(endpoint))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	// User story: As an operator, I want finished operations to disappear on
	// their own, so that the list stays the record of what is happening rather
	// than everything that ever happened — but not before it is worth reading.
	DescribeTable("what becomes of a finished operation",
		func(ctx context.Context, finishedAt func() *metav1.Time, collected bool) {
			ngName := testenv.UniqueName("workers-gc")
			testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName)
			nodeName := testenv.UniqueName("node")
			createNode(ctx, nodeName, ngName)

			op := &v1alpha1.NodeOperation{
				ObjectMeta: metav1.ObjectMeta{Name: testenv.UniqueName("finished")},
				Spec: v1alpha1.NodeOperationSpec{
					Type:     v1alpha1.NodeOperationTypeDrain,
					NodeName: nodeName,
				},
			}
			Expect(k8sClient.Create(ctx, op)).To(Succeed())
			DeferCleanup(func(ctx context.Context) { _ = k8sClient.Delete(ctx, op) })

			By("the node reporting it done, the way the agent does")
			Eventually(func(g Gomega) {
				fresh := &v1alpha1.NodeOperation{}
				g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: op.Name}, fresh)).To(Succeed())
				fresh.Status.Phase = v1alpha1.NodeOperationPhaseCompleted
				fresh.Status.FinishedAt = finishedAt()
				g.Expect(k8sClient.Status().Update(ctx, fresh)).To(Succeed())
			}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

			if collected {
				Eventually(func(g Gomega) {
					err := k8sClient.Get(ctx, types.NamespacedName{Name: op.Name}, &v1alpha1.NodeOperation{})
					g.Expect(apierrors.IsNotFound(err)).To(BeTrue(), "the finished operation must be collected")
				}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
				return
			}

			// Kept, and carrying a finish time either way: the phase the node
			// writes itself is not the path that records one, so without the
			// stamp the operation would be collected on its creation time.
			Eventually(func(g Gomega) {
				fresh := &v1alpha1.NodeOperation{}
				g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: op.Name}, fresh)).To(Succeed())
				g.Expect(fresh.Status.FinishedAt).NotTo(BeNil(), "the finish time must be recorded")
			}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
			Consistently(func(g Gomega) {
				g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: op.Name}, &v1alpha1.NodeOperation{})).To(Succeed())
			}, testenv.NegativeCheckDuration, testenv.EventuallyPoll).Should(Succeed())
		},
		Entry("collected once it is older than the retention",
			func() *metav1.Time { return ptr.To(metav1.NewTime(time.Now().Add(-25 * time.Hour))) }, true),
		Entry("stamped when the node reported it done without a time",
			func() *metav1.Time { return nil }, false),
		Entry("kept while it is still worth reading",
			func() *metav1.Time { return ptr.To(metav1.Now()) }, false),
	)

	// A node waiting for permission has not applied anything, whatever its
	// status claims; taking the claim at face value would walk the change
	// through the whole group while every node sat waiting.
	It("does not count a node waiting for a disruption as updated", func(ctx context.Context) {
		ngName := testenv.UniqueName("workers-wait")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName, func(ng *deckhousev1.NodeGroup) {
			ng.Spec.Kubelet = &deckhousev1.KubeletSpec{MaxPods: ptr.To[int32](110)}
		})
		first := testenv.UniqueName("node")
		second := testenv.UniqueName("node")
		createNode(ctx, first, ngName)
		createNode(ctx, second, ngName)

		Eventually(func(g Gomega) {
			g.Expect(getNodeConfig(ctx, g, first).Spec.Kubelet.MaxPods).To(Equal(110))
			g.Expect(getNodeConfig(ctx, g, second).Spec.Kubelet.MaxPods).To(Equal(110))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
		reportApplied(ctx, first)
		reportApplied(ctx, second)

		By("raising maxPods, and the node that gets it asking to be interrupted")
		setMaxPods(ctx, ngName, 200)

		var waiting string
		Eventually(func(g Gomega) {
			waiting = ""
			for _, name := range []string{first, second} {
				if getNodeConfig(ctx, g, name).Spec.Kubelet.MaxPods == 200 {
					waiting = name
				}
			}
			g.Expect(waiting).NotTo(BeEmpty())
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		// The node reports the way the agent does while holding a config: the
		// generation it is still running, plus the request to interrupt it.
		nc := getNodeConfig(ctx, Default, waiting)
		heldGeneration := nc.Generation
		reportHeld(ctx, waiting, heldGeneration)

		// The other node must not be given the change while this one waits.
		Consistently(func(g Gomega) {
			g.Expect(updatedNodes(ctx, g, first, second)).To(Equal(1))
		}, testenv.NegativeCheckDuration, testenv.EventuallyPoll).Should(Succeed())
	})

	It("leaves a manual group to the operator", func(ctx context.Context) {
		ngName := testenv.UniqueName("workers-manual")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName, func(ng *deckhousev1.NodeGroup) {
			ng.Spec.Disruptions = &deckhousev1.DisruptionsSpec{ApprovalMode: deckhousev1.DisruptionApprovalModeManual}
		})
		nodeName := testenv.UniqueName("node")
		createNode(ctx, nodeName, ngName)

		generation := publishedGeneration(ctx, nodeName)
		requestDisruption(ctx, nodeName, generation)

		// The request is published for the operator to approve, and nothing acts on it
		// until they do: no drain, no deadline running.
		nc := &internalv1alpha1.NodeConfig{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: nodeName}, nc)).To(Succeed())
		var op *v1alpha1.NodeOperation
		Eventually(func(g Gomega) {
			ops := approvals(ctx, g, nodeName)
			g.Expect(ops).To(HaveLen(1))
			op = &ops[0]
			g.Expect(op.Spec.Approved).To(HaveValue(BeFalse()))
			g.Expect(op.Spec.NodeConfigUID).To(Equal(nc.UID))
			g.Expect(op.Spec.ConfigGeneration).To(HaveValue(Equal(generation)))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		Consistently(func(g Gomega) {
			ops := approvals(ctx, g, nodeName)
			g.Expect(ops).To(HaveLen(1))
			g.Expect(ops[0].Status.Phase).To(Equal(v1alpha1.NodeOperationPhasePending))
			g.Expect(ops[0].Status.Reason).To(Equal("WaitingForApproval"))
			g.Expect(ops[0].Status.Deadline).To(BeNil())
			node := &corev1.Node{}
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: nodeName}, node)).To(Succeed())
			g.Expect(node.Annotations).NotTo(HaveKey(nodecommon.DrainingAnnotation))
		}, testenv.NegativeCheckDuration, testenv.EventuallyPoll).Should(Succeed())
	})

	// User story: as a platform module, I want a static pod on every node bashible
	// manages too, so that one NodeStaticPodRequest serves the whole cluster.
	It("renders the agent's document for a node of a bashible-managed group", func(ctx context.Context) {
		ngName := testenv.UniqueName("workers-mutable")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName, managedByBashible(deckhousev1.NodeTypeCloudEphemeral))
		nodeName := testenv.UniqueName("node")
		createNode(ctx, nodeName, ngName)
		platform := testPlatform(GinkgoT())

		Eventually(func(g Gomega) {
			nc := getNodeConfig(ctx, g, nodeName)
			g.Expect(nc.Spec.SystemType).To(Equal(internalv1alpha1.SystemTypeLegacyMutable))
			g.Expect(nc.Spec.NodeName).To(Equal(nodeName))
			g.Expect(nc.Spec.OSImage).To(BeZero())
			g.Expect(nc.Spec.APIServerEndpoints).To(ConsistOf(apiServerEndpoints))
			g.Expect(nc.Spec.FeatureGates).To(Equal(platform.FeatureGates))
			g.Expect(nc.Spec.Extensions).To(Equal(platform.Extensions))
			g.Expect(nc.Labels).To(HaveKeyWithValue(managedByLabel, managedByValue))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		By("asking for a registry package on the group")
		request := &v1alpha1.NodeExtensionRequest{
			ObjectMeta: metav1.ObjectMeta{Name: testenv.UniqueName("pkg")},
			Spec: v1alpha1.NodeExtensionRequestSpec{
				Extension: v1alpha1.NodeExtension{
					Name: "sds-utils", Digest: "sha256:" + strings.Repeat("e", 64), Kind: v1alpha1.ExtensionKindPackage,
				},
				NodeGroupSelector: v1alpha1.NodeGroupSelector{MatchNames: []string{ngName}},
			},
		}
		Expect(k8sClient.Create(ctx, request)).To(Succeed())
		DeferCleanup(func(ctx context.Context) { _ = k8sClient.Delete(ctx, request) })

		Eventually(func(g Gomega) {
			extensions := getNodeConfig(ctx, g, nodeName).Spec.Extensions
			g.Expect(extensions).To(HaveLen(len(platform.Extensions) + 1))
			g.Expect(extensions[len(extensions)-1].Name).To(Equal("sds-utils"))
			g.Expect(extensions[len(extensions)-1].RequestedBy).To(Equal(nerOwner(request.Name)))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	// A bashible node's document is the render alone, so the cluster creates it for a
	// master too. Its agent registers the object only once, at start: a deleted object
	// comes back from this controller or not at all.
	It("creates the NodeConfig of a bashible master and brings it back when deleted", func(ctx context.Context) {
		ngName := testenv.UniqueName("master-mutable")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName, managedByBashible(deckhousev1.NodeTypeCloudPermanent))
		nodeName := testenv.UniqueName("master")
		node := &corev1.Node{
			ObjectMeta: metav1.ObjectMeta{
				Name: nodeName,
				Labels: map[string]string{
					nodecommon.NodeGroupLabel: ngName,
					controlPlaneRoleLabel:     "",
				},
			},
		}
		Expect(k8sClient.Create(ctx, node)).To(Succeed())
		DeferCleanup(func(ctx context.Context) { _ = k8sClient.Delete(ctx, node) })

		var created *internalv1alpha1.NodeConfig
		Eventually(func(g Gomega) {
			created = getNodeConfig(ctx, g, nodeName)
			g.Expect(created.Spec.SystemType).To(Equal(internalv1alpha1.SystemTypeLegacyMutable))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		By("deleting the object, as a release without bashible NodeConfigs does")
		Expect(k8sClient.Delete(ctx, created)).To(Succeed())

		Eventually(func(g Gomega) {
			g.Expect(getNodeConfig(ctx, g, nodeName).UID).NotTo(Equal(created.UID))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	// The first master's agent registers its seed before Deckhouse runs, and this
	// controller completes the object it finds.
	It("completes the seed a bashible node registered", func(ctx context.Context) {
		ngName := testenv.UniqueName("static-mutable")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName, managedByBashible(deckhousev1.NodeTypeStatic))
		nodeName := testenv.UniqueName("node")

		By("the agent registering the seed it was started with")
		// What the first master's seed carries: the installer's proxy, gone once dhctl
		// has finished, and the token that proxy takes.
		seed := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "internal.deckhouse.io/v1alpha1",
			"kind":       "NodeConfig",
			"metadata":   map[string]any{"name": nodeName},
			"spec": map[string]any{
				"systemType": "Mutable",
				"nodeName":   nodeName,
				"registryPackagesProxy": map[string]any{
					"endpoints":   []any{"http://127.0.0.1:5444"},
					"accessToken": base64.StdEncoding.EncodeToString([]byte("passthrough")),
				},
			},
		}}
		Expect(k8sClient.Create(ctx, seed)).To(Succeed())
		DeferCleanup(func(ctx context.Context) { _ = k8sClient.Delete(ctx, seed) })
		createNode(ctx, nodeName, ngName)

		Eventually(func(g Gomega) {
			nc := getNodeConfig(ctx, g, nodeName)
			g.Expect(nc.Spec.FeatureGates).To(HaveKeyWithValue("static-pods", true))
			g.Expect(nc.Spec.APIServerEndpoints).To(ConsistOf(apiServerEndpoints))
			g.Expect(nc.Spec.RegistryPackagesProxy.AccessToken).To(Equal([]byte("proxy-token")),
				"the node keeps the installer's token")

			stored := &unstructured.Unstructured{}
			stored.SetGroupVersionKind(internalv1alpha1.GroupVersion.WithKind("NodeConfig"))
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: nodeName}, stored)).To(Succeed())
			_, found, err := unstructured.NestedFieldNoCopy(stored.Object, "spec", "registryPackagesProxy", "endpoints")
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(found).To(BeFalse(), "the node keeps the installer's proxy, and fetches nothing once dhctl is gone")
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	// A change reaches a bashible group the way it reaches an Engine one: a node
	// at a time, the next one only after the first reports it applied.
	It("hands a change to a bashible group one node at a time", func(ctx context.Context) {
		ngName := testenv.UniqueName("workers-mutable-rollout")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName, managedByBashible(deckhousev1.NodeTypeCloudEphemeral))
		nodes := []string{testenv.UniqueName("node"), testenv.UniqueName("node")}
		for _, name := range nodes {
			createNode(ctx, name, ngName)
		}
		for _, name := range nodes {
			publishedGeneration(ctx, name)
			reportApplied(ctx, name)
		}

		By("publishing a static pod for the group")
		request := &v1alpha1.NodeStaticPodRequest{
			ObjectMeta: metav1.ObjectMeta{Name: testenv.UniqueName("pod")},
			Spec: v1alpha1.NodeStaticPodRequestSpec{
				NodeGroupSelector: v1alpha1.NodeGroupSelector{MatchNames: []string{ngName}},
			},
		}
		request.Spec.Manifest = podManifest(request.Name)
		Expect(k8sClient.Create(ctx, request)).To(Succeed())
		DeferCleanup(func(ctx context.Context) { _ = k8sClient.Delete(ctx, request) })

		withPod := func(g Gomega) []string {
			var given []string
			for _, name := range nodes {
				if len(getNodeConfig(ctx, g, name).Spec.StaticPods) == 1 {
					given = append(given, name)
				}
			}
			return given
		}
		Eventually(func(g Gomega) {
			g.Expect(withPod(g)).To(HaveLen(1))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
		Consistently(func(g Gomega) {
			g.Expect(withPod(g)).To(HaveLen(1))
		}, testenv.NegativeCheckDuration, testenv.EventuallyPoll).Should(Succeed())

		By("the node that took it reporting it applied")
		reportApplied(ctx, withPod(Default)[0])

		Eventually(func(g Gomega) {
			g.Expect(withPod(g)).To(HaveLen(2))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	// bashible asks for the disruptions of the nodes it manages itself; an
	// operation from here would be a second approval for the same node.
	It("never asks to interrupt a node of a bashible-managed group", func(ctx context.Context) {
		ngName := testenv.UniqueName("workers-mutable-disruption")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName, managedByBashible(deckhousev1.NodeTypeCloudEphemeral))
		nodeName := testenv.UniqueName("node")
		createNode(ctx, nodeName, ngName)

		generation := publishedGeneration(ctx, nodeName)
		requestDisruption(ctx, nodeName, generation)

		Consistently(func(g Gomega) {
			g.Expect(findOperation(ctx, g, nodeName)).To(BeNil())
		}, testenv.NegativeCheckDuration, testenv.EventuallyPoll).Should(Succeed())
	})

	It("removes the NodeConfig when a node leaves the immutable group", func(ctx context.Context) {
		ngName := testenv.UniqueName("workers-imm")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName)
		nodeName := testenv.UniqueName("node")
		node := createNode(ctx, nodeName, ngName)

		Eventually(func(g Gomega) {
			getNodeConfig(ctx, g, nodeName)
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		By("dropping the node-group label from the node")
		fresh := &corev1.Node{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: node.Name}, fresh)).To(Succeed())
		patch := client.MergeFrom(fresh.DeepCopy())
		delete(fresh.Labels, nodecommon.NodeGroupLabel)
		Expect(k8sClient.Patch(ctx, fresh, patch)).To(Succeed())

		Eventually(func(g Gomega) {
			nc := &internalv1alpha1.NodeConfig{}
			err := k8sClient.Get(ctx, types.NamespacedName{Name: nodeName}, nc)
			g.Expect(err).To(HaveOccurred())
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	// node-controller re-creates a deleted NodeGroup master, and the masters keep their
	// configuration through the moment the group is gone.
	It("keeps the NodeConfig of a master while NodeGroup master is missing", func(ctx context.Context) {
		nodeName := testenv.UniqueName("master")
		createManagedNodeConfig(ctx, nodeName)
		createNode(ctx, nodeName, "master")

		Consistently(func(g Gomega) {
			getNodeConfig(ctx, g, nodeName)
		}, testenv.NegativeCheckDuration, testenv.EventuallyPoll).Should(Succeed())
	})

	It("removes the NodeConfig of a node whose NodeGroup is missing", func(ctx context.Context) {
		nodeName := testenv.UniqueName("node")
		createManagedNodeConfig(ctx, nodeName)
		createNode(ctx, nodeName, testenv.UniqueName("workers-gone"))

		Eventually(func(g Gomega) {
			err := k8sClient.Get(ctx, types.NamespacedName{Name: nodeName}, &internalv1alpha1.NodeConfig{})
			g.Expect(apierrors.IsNotFound(err)).To(BeTrue(), "got %v", err)
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	It("keeps a fresh ownerless NodeConfig without a Node and removes it once silent past grace", func(ctx context.Context) {
		nodeName := testenv.UniqueName("orphan-nc")
		nc := &internalv1alpha1.NodeConfig{
			ObjectMeta: metav1.ObjectMeta{Name: nodeName},
			Spec: internalv1alpha1.NodeSpec{
				SystemType: internalv1alpha1.SystemTypeDeckhouseEngine,
				NodeName:   nodeName,
				OSImage:    internalv1alpha1.OSImage{Digest: testOSImageDigest},
			},
		}
		Expect(k8sClient.Create(ctx, nc)).To(Succeed())
		DeferCleanup(func(ctx context.Context) {
			Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, nc))).To(Succeed())
		})

		By("keeping the freshly registered object while within the grace period")
		Consistently(func(g Gomega) {
			getNodeConfig(ctx, g, nodeName)
		}, testenv.NegativeCheckDuration, testenv.EventuallyPoll).Should(Succeed())

		By("keeping the object while the agent keeps reporting lastReconcileTime")

		later := time.Now().Add(orphanNodeConfigGrace + time.Minute)

		Eventually(func(g Gomega) {
			fresh := getNodeConfig(ctx, g, nodeName)
			fresh.Status.LastReconcileTime = metav1.NewTime(later.Add(-5 * time.Minute))
			g.Expect(k8sClient.Status().Update(ctx, fresh)).To(Succeed())
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		sweeper := gateOver(k8sClient)
		sweeper.now = func() time.Time { return later }
		wait, err := sweeper.collectOrphanedNodeConfig(ctx, nodeName, GinkgoLogr)
		Expect(err).NotTo(HaveOccurred())
		Expect(wait).To(BeNumerically(">", 0))
		getNodeConfig(ctx, Default, nodeName)

		By("deleting the object once the agent has been silent for the full grace period")

		sweeper.now = func() time.Time { return later.Add(orphanNodeConfigGrace) }
		wait, err = sweeper.collectOrphanedNodeConfig(ctx, nodeName, GinkgoLogr)
		Expect(err).NotTo(HaveOccurred())
		Expect(wait).To(BeZero())

		err = apiReader.Get(ctx, types.NamespacedName{Name: nodeName}, &internalv1alpha1.NodeConfig{})
		Expect(apierrors.IsNotFound(err)).To(BeTrue(), "expected orphan NodeConfig to be deleted, got %v", err)
	})

	It("leaves an owned NodeConfig without a Node to Kubernetes garbage collection", func(ctx context.Context) {
		nodeName := testenv.UniqueName("owned-nc")
		nc := &internalv1alpha1.NodeConfig{
			ObjectMeta: metav1.ObjectMeta{
				Name: nodeName,
				OwnerReferences: []metav1.OwnerReference{{
					APIVersion: corev1.SchemeGroupVersion.String(),
					Kind:       "Node",
					Name:       nodeName,
					UID:        types.UID("deleted-node-uid"),
				}},
			},
			Spec: internalv1alpha1.NodeSpec{
				SystemType: internalv1alpha1.SystemTypeDeckhouseEngine,
				NodeName:   nodeName,
				OSImage:    internalv1alpha1.OSImage{Digest: testOSImageDigest},
			},
		}
		Expect(k8sClient.Create(ctx, nc)).To(Succeed())
		DeferCleanup(func(ctx context.Context) {
			Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, nc))).To(Succeed())
		})

		sweeper := gateOver(k8sClient)
		sweeper.now = func() time.Time { return time.Now().Add(2 * orphanNodeConfigGrace) }
		wait, err := sweeper.collectOrphanedNodeConfig(ctx, nodeName, GinkgoLogr)
		Expect(err).NotTo(HaveOccurred())
		Expect(wait).To(BeZero())
		getNodeConfig(ctx, Default, nodeName)
	})

	// User story: As a cluster operator, I want a master joining an existing
	// cluster to keep the payload it booted with, so that scaling the control
	// plane does not silently move its etcd off the disk the installer chose.
	It("does not race a joining master that cannot label itself yet", func(ctx context.Context) {
		ngName := testenv.UniqueName("master-imm")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName, func(ng *deckhousev1.NodeGroup) {
			ng.Spec.NodeType = deckhousev1.NodeTypeCloudPermanent
			ng.Spec.CloudInstances = nil
		})
		nodeName := testenv.UniqueName("master")

		// A joining master registers WITHOUT the control-plane role label
		// (NodeRestriction); the group label is in the payload's kubelet labels
		// from the start, and it is what must hold the controller back here.
		node := &corev1.Node{
			ObjectMeta: metav1.ObjectMeta{
				Name:   nodeName,
				Labels: map[string]string{nodecommon.NodeGroupLabel: ngName},
			},
		}
		Expect(k8sClient.Create(ctx, node)).To(Succeed())
		DeferCleanup(func(ctx context.Context) { _ = k8sClient.Delete(ctx, node) })

		By("waiting out the window in which the role label does not exist yet")
		Consistently(func(g Gomega) {
			nc := &internalv1alpha1.NodeConfig{}
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: nodeName}, nc)).NotTo(Succeed())
		}, testenv.NegativeCheckDuration, testenv.EventuallyPoll).Should(Succeed())
	})

	// User story: As a cluster operator, I want a static node I provisioned by
	// hand to keep the addresses and disks I gave it, so that the cluster does
	// not render DHCP over its static network and lose the node at its next boot.
	It("does not race a static node that publishes the payload it booted with", func(ctx context.Context) {
		ngName := testenv.UniqueName("static-imm")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName, func(ng *deckhousev1.NodeGroup) {
			ng.Spec.NodeType = deckhousev1.NodeTypeStatic
			ng.Spec.CloudInstances = nil
		})
		nodeName := testenv.UniqueName("static")
		createNode(ctx, nodeName, ngName)

		By("waiting for the node to publish the config it booted with")
		Consistently(func(g Gomega) {
			nc := &internalv1alpha1.NodeConfig{}
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: nodeName}, nc)).NotTo(Succeed())
		}, testenv.NegativeCheckDuration, testenv.EventuallyPoll).Should(Succeed())

		// The payload's shape: an address nothing hands out and a disk the
		// machine was built with. Neither is anything the render can reproduce.
		bootstrapped := &internalv1alpha1.NodeConfig{
			ObjectMeta: metav1.ObjectMeta{Name: nodeName},
			Spec: internalv1alpha1.NodeSpec{
				SystemType: internalv1alpha1.SystemTypeLegacyImmutable,
				NodeName:   nodeName,
				OSImage:    internalv1alpha1.OSImage{Digest: testOSImageDigest},
				Network: internalv1alpha1.Network{
					Interfaces: []internalv1alpha1.NetworkInterface{{
						Name:      "ens3",
						Addresses: []string{"192.168.42.11/24"},
						Gateway:   "192.168.42.1",
					}},
				},
				Storage: internalv1alpha1.Storage{
					Disk: internalv1alpha1.Disk{Device: "/dev/vdb"},
				},
			},
		}
		Expect(k8sClient.Create(ctx, bootstrapped)).To(Succeed())
		DeferCleanup(func(ctx context.Context) { _ = k8sClient.Delete(ctx, bootstrapped) })

		By("letting the controller render over it")
		Eventually(func(g Gomega) {
			nc := getNodeConfig(ctx, g, nodeName)

			// The render did happen: the cluster-wide inputs are in.
			g.Expect(nc.Spec.APIServerEndpoints).To(ConsistOf(apiServerEndpoints))
			g.Expect(nc.Spec.Extensions).To(HaveLen(5))

			// What only the provisioner knew was not dropped.
			g.Expect(nc.Spec.Network.Interfaces).To(HaveLen(1))
			g.Expect(nc.Spec.Network.Interfaces[0].DHCP).To(BeFalse())
			g.Expect(nc.Spec.Network.Interfaces[0].Addresses).To(ConsistOf("192.168.42.11/24"))
			g.Expect(nc.Spec.Storage.Device).To(Equal("/dev/vdb"))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	// User story: As a cluster operator, I want a machine I installed by hand on
	// DHCP to be configured by the cluster without the cluster guessing its network,
	// and to correct that network through the API when the machine changes.
	It("configures a static node and leaves its network to the machine", func(ctx context.Context) {
		ngName := testenv.UniqueName("static-imm")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName, func(ng *deckhousev1.NodeGroup) {
			ng.Spec.NodeType = deckhousev1.NodeTypeStatic
			ng.Spec.CloudInstances = nil
		})
		nodeName := testenv.UniqueName("static")
		createNode(ctx, nodeName, ngName)

		// The shape the NodeConfigTemplate hands out: network and storage are
		// left out, and a DHCP machine fills in neither.
		published := &internalv1alpha1.NodeConfig{
			ObjectMeta: metav1.ObjectMeta{Name: nodeName},
			Spec: internalv1alpha1.NodeSpec{
				SystemType: internalv1alpha1.SystemTypeLegacyImmutable,
				NodeName:   nodeName,
				OSImage:    internalv1alpha1.OSImage{Digest: testOSImageDigest},
			},
		}
		Expect(k8sClient.Create(ctx, published)).To(Succeed())
		DeferCleanup(func(ctx context.Context) { _ = k8sClient.Delete(ctx, published) })

		By("letting the controller render over it")
		Eventually(func(g Gomega) {
			nc := getNodeConfig(ctx, g, nodeName)

			g.Expect(nc.Spec.APIServerEndpoints).To(ConsistOf(apiServerEndpoints))
			g.Expect(nc.Spec.Kubelet.ClusterCABundle).NotTo(BeEmpty(), "the node never got its kubelet CA")
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
		Consistently(func(g Gomega) {
			g.Expect(getNodeConfig(ctx, g, nodeName).Spec.Network).To(BeZero(), "the network is the machine's, not a guess")
		}, testenv.NegativeCheckDuration, testenv.EventuallyPoll).Should(Succeed())

		By("an operator correcting the network through the API")
		nc := &internalv1alpha1.NodeConfig{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: nodeName}, nc)).To(Succeed())
		nc.Spec.Network.Interfaces = []internalv1alpha1.NetworkInterface{{
			Name: "eth9", Addresses: []string{"10.9.9.9/24"},
		}}
		Expect(k8sClient.Update(ctx, nc)).To(Succeed())

		// The next pass keeps it: the controller applies no network at all.
		patchNodeGroup(ctx, ngName, func(ng *deckhousev1.NodeGroup) {
			ng.Spec.Kubelet = &deckhousev1.KubeletSpec{MaxPods: ptr.To[int32](111)}
		})
		Eventually(func(g Gomega) {
			nc := getNodeConfig(ctx, g, nodeName)
			g.Expect(nc.Spec.Kubelet.MaxPods).To(Equal(111))
			g.Expect(nc.Spec.Network.Interfaces).To(ConsistOf(
				internalv1alpha1.NetworkInterface{Name: "eth9", Addresses: []string{"10.9.9.9/24"}}))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	// The agent registers a static node's NodeConfig by name alone. Held back for
	// a rollout slot without the group label and the Node as owner, the object was
	// invisible to the gate, and nothing removed it once the node was gone.
	It("labels and owns a held NodeConfig but leaves its spec to the slot", func(ctx context.Context) {
		ngName := testenv.UniqueName("static-held")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName, func(ng *deckhousev1.NodeGroup) {
			ng.Spec.NodeType = deckhousev1.NodeTypeStatic
			ng.Spec.CloudInstances = nil
		})
		register := func(nodeName string) *internalv1alpha1.NodeConfig {
			GinkgoHelper()
			published := &internalv1alpha1.NodeConfig{
				ObjectMeta: metav1.ObjectMeta{Name: nodeName},
				Spec: internalv1alpha1.NodeSpec{
					SystemType: internalv1alpha1.SystemTypeLegacyImmutable,
					NodeName:   nodeName,
					OSImage:    internalv1alpha1.OSImage{Digest: testOSImageDigest},
				},
			}
			Expect(k8sClient.Create(ctx, published)).To(Succeed())
			DeferCleanup(func(ctx context.Context) { _ = k8sClient.Delete(ctx, published) })
			return published
		}

		By("the first node taking the only slot and never reporting back")
		holder := testenv.UniqueName("static")
		createNode(ctx, holder, ngName)
		register(holder)
		Eventually(func(g Gomega) {
			g.Expect(getNodeConfig(ctx, g, holder).Spec.APIServerEndpoints).To(ConsistOf(apiServerEndpoints))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		By("the second node registering while the group has no slot")
		joiner := testenv.UniqueName("static")
		node := createNode(ctx, joiner, ngName)
		published := register(joiner)

		Eventually(func(g Gomega) {
			nc := getNodeConfig(ctx, g, joiner)
			g.Expect(nc.Labels).To(HaveKeyWithValue(nodecommon.NodeGroupLabel, ngName))
			g.Expect(nc.Labels).To(HaveKeyWithValue(managedByLabel, managedByValue))
			g.Expect(nc.OwnerReferences).To(ConsistOf(HaveField("UID", node.UID)))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
		held := getNodeConfig(ctx, Default, joiner)
		Expect(held.Generation).To(Equal(published.Generation), "the spec was written without a slot")
		Expect(held.Spec).To(Equal(published.Spec))

		By("the gate not counting the held node")
		ng := &deckhousev1.NodeGroup{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: ngName}, ng)).To(Succeed())
		budget, err := gateOver(k8sClient).rolloutBudget(ctx, ng, newPass())
		Expect(err).NotTo(HaveOccurred())
		Expect(budget.holders()).To(Equal([]string{holder}))

		By("the first node reporting it applied")
		reportApplied(ctx, holder)
		Eventually(func(g Gomega) {
			g.Expect(getNodeConfig(ctx, g, joiner).Spec.APIServerEndpoints).To(ConsistOf(apiServerEndpoints))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	// User story: As a cluster operator, I want a DHCP machine that was handed
	// its own resolvers to be configured by the cluster, and its resolvers kept.
	It("configures a static node that published resolvers but no NIC", func(ctx context.Context) {
		ngName := testenv.UniqueName("static-imm")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName, func(ng *deckhousev1.NodeGroup) {
			ng.Spec.NodeType = deckhousev1.NodeTypeStatic
			ng.Spec.CloudInstances = nil
		})
		nodeName := testenv.UniqueName("static")
		createNode(ctx, nodeName, ngName)

		// Resolvers and time servers the installer handed the machine; the NIC
		// is left to DHCP, and the controller adds none.
		published := &internalv1alpha1.NodeConfig{
			ObjectMeta: metav1.ObjectMeta{Name: nodeName},
			Spec: internalv1alpha1.NodeSpec{
				SystemType: internalv1alpha1.SystemTypeLegacyImmutable,
				NodeName:   nodeName,
				OSImage:    internalv1alpha1.OSImage{Digest: testOSImageDigest},
				Network: internalv1alpha1.Network{
					DNS: internalv1alpha1.DNS{Servers: []string{"10.0.0.53"}},
					NTP: internalv1alpha1.NTP{Servers: []string{"10.0.0.123"}},
				},
			},
		}
		Expect(k8sClient.Create(ctx, published)).To(Succeed())
		DeferCleanup(func(ctx context.Context) { _ = k8sClient.Delete(ctx, published) })

		By("letting the controller render over it, admission and all")
		Eventually(func(g Gomega) {
			nc := getNodeConfig(ctx, g, nodeName)

			g.Expect(nc.Spec.APIServerEndpoints).To(ConsistOf(apiServerEndpoints))
			g.Expect(nc.Spec.Kubelet.ClusterCABundle).NotTo(BeEmpty(), "the node never got its kubelet CA")
			g.Expect(nc.Spec.Network.DNS.Servers).To(ConsistOf("10.0.0.53"))
			g.Expect(nc.Spec.Network.NTP.Servers).To(ConsistOf("10.0.0.123"))
			g.Expect(nc.Spec.Network.Interfaces).To(BeEmpty())
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	// User story: As a cluster operator, I want the first master to keep working
	// after Deckhouse is installed, so that installing the very thing that
	// manages the cluster does not take its control plane down.
	It("keeps what the installer gave the first master", func(ctx context.Context) {
		ngName := testenv.UniqueName("master-imm")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName)
		nodeName := testenv.UniqueName("master")

		// The control-plane label is set by the node itself as it brings its
		// apiserver up, which is before it ever reports Ready — so it is there
		// from the first moment the controller can see the node.
		node := &corev1.Node{
			ObjectMeta: metav1.ObjectMeta{
				Name: nodeName,
				Labels: map[string]string{
					nodecommon.NodeGroupLabel: ngName,
					controlPlaneRoleLabel:     "",
				},
			},
		}
		Expect(k8sClient.Create(ctx, node)).To(Succeed())
		DeferCleanup(func(ctx context.Context) { _ = k8sClient.Delete(ctx, node) })

		// The master publishes the payload it was booted with itself; the
		// controller must not race it with an object of its own, which would
		// carry none of these fields and win over the file.
		By("waiting for the node to publish the config it booted with")
		Consistently(func(g Gomega) {
			nc := &internalv1alpha1.NodeConfig{}
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: nodeName}, nc)).NotTo(Succeed())
		}, testenv.NegativeCheckDuration, testenv.EventuallyPoll).Should(Succeed())

		bootstrapped := &internalv1alpha1.NodeConfig{
			ObjectMeta: metav1.ObjectMeta{Name: nodeName},
			Spec: internalv1alpha1.NodeSpec{
				SystemType: internalv1alpha1.SystemTypeLegacyImmutable,
				NodeName:   nodeName,
				Registry:   &internalv1alpha1.Registry{Address: "registry.example.com", Path: "/deckhouse/ce"},
				OSImage:    internalv1alpha1.OSImage{Digest: testOSImageDigest},
				// The installer's shape: its disk plus the one etcd lives on. The
				// mounts mark the section as somebody else's — a selector alone
				// is rendered here too, and keeping it would be write-once.
				Storage: internalv1alpha1.Storage{
					Disk: internalv1alpha1.Disk{DiskSelector: &internalv1alpha1.DiskSelector{Size: ">=30Gi"}},
					Mounts: []internalv1alpha1.Mount{{
						Name:              "kubernetes-data",
						PartitionSelector: &internalv1alpha1.PartitionSelector{Size: "10Gi", Blank: true},
						BindTo:            "/var/lib/etcd",
						Mode:              "0700",
					}},
				},
				Kubelet: internalv1alpha1.Kubelet{
					ServerTLSBootstrap:  ptr.To(false),
					ResourceReservation: &internalv1alpha1.ResourceReservation{Mode: "Auto"},
				},
			},
		}
		Expect(k8sClient.Create(ctx, bootstrapped)).To(Succeed())
		DeferCleanup(func(ctx context.Context) { _ = k8sClient.Delete(ctx, bootstrapped) })

		By("letting the controller render over it")
		Eventually(func(g Gomega) {
			nc := getNodeConfig(ctx, g, nodeName)

			// The render did happen: the cluster-wide inputs are in.
			g.Expect(nc.Spec.APIServerEndpoints).To(ConsistOf(apiServerEndpoints))
			g.Expect(nc.Spec.Extensions).To(HaveLen(5))

			// What only the installer knew was not dropped.
			g.Expect(nc.Spec.Storage.DiskSelector).NotTo(BeNil())
			g.Expect(nc.Spec.Storage.DiskSelector.Size).To(Equal(">=30Gi"))
			g.Expect(nc.Spec.Storage.Mounts).To(HaveLen(1), "etcd must keep the disk it lives on")

			// Registry access, on the other hand, is the cluster's answer now,
			// not the payload's: this node is a control-plane one, so it gets
			// the cluster registry with the credentials from its secret.
			g.Expect(nc.Spec.Registry).NotTo(BeNil())
			g.Expect(nc.Spec.Registry.Address).To(Equal(testRegistryAddress))
			auth, err := base64.StdEncoding.DecodeString(testRegistryAuth)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(nc.Spec.Registry.Auth).To(Equal(auth), "the raw pair, base64 once on the wire")

			// serverTLSBootstrap is left to the cluster: keeping the payload's
			// "false" forever left the master with a self-signed kubelet cert
			// carrying no IP — no exec, no logs, no metrics. kubeReserved is the
			// group's: the value its own schema stores for a group that names none.
			g.Expect(nc.Spec.Kubelet.ServerTLSBootstrap).To(BeNil())
			g.Expect(nc.Spec.Kubelet.ResourceReservation).To(Equal(&internalv1alpha1.ResourceReservation{Mode: "Auto"}))

			// Left empty: nodelet names the pause the containerd extension imports.
			// The CRD must not default it either, or the node would never see it empty.
			g.Expect(nc.Spec.ContainerRuntime.SandboxImage).To(BeEmpty())
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	It("holds spec updates while an approved Disruption is active and keeps its rollout slot", func(ctx context.Context) {
		ngName := testenv.UniqueName("ng-hold")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName)

		n1 := createNode(ctx, testenv.UniqueName("hold-1"), ngName)
		n2 := createNode(ctx, testenv.UniqueName("hold-2"), ngName)
		publishedGeneration(ctx, n1.Name)
		publishedGeneration(ctx, n2.Name)
		reportApplied(ctx, n1.Name)
		reportApplied(ctx, n2.Name)

		By("starting an approved Disruption on the first node")
		// Simulate one node holding an unapplied revision with an approved Disruption.
		setMaxPods(ctx, ngName, 150)
		var disruptingNode, siblingNode string
		Eventually(func(g Gomega) {
			if getNodeConfig(ctx, g, n1.Name).Spec.Kubelet.MaxPods == 150 {
				disruptingNode, siblingNode = n1.Name, n2.Name
				return
			}
			if getNodeConfig(ctx, g, n2.Name).Spec.Kubelet.MaxPods == 150 {
				disruptingNode, siblingNode = n2.Name, n1.Name
				return
			}
			g.Expect(false).To(BeTrue(), "expected one node to receive MaxPods=150")
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		nc1 := getNodeConfig(ctx, Default, disruptingNode)
		genBefore := nc1.Generation
		reportHeld(ctx, disruptingNode, genBefore)

		var opName string
		Eventually(func(g Gomega) {
			ops := approvals(ctx, g, disruptingNode)
			g.Expect(ops).To(HaveLen(1))
			g.Expect(ptr.Deref(ops[0].Spec.Approved, false)).To(BeTrue())
			opName = ops[0].Name
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		By("changing the NodeGroup spec while the approved Disruption is running")
		setMaxPods(ctx, ngName, 200)

		Consistently(func(g Gomega) {
			d := getNodeConfig(ctx, g, disruptingNode)
			g.Expect(d.Generation).To(Equal(genBefore))
			g.Expect(d.Spec.Kubelet.MaxPods).To(Equal(150))
			s := getNodeConfig(ctx, g, siblingNode)
			g.Expect(s.Spec.Kubelet.MaxPods).NotTo(Equal(200), "sibling must not bypass maxConcurrent while disrupting node is held")
		}, testenv.NegativeCheckDuration, testenv.EventuallyPoll).Should(Succeed())

		By("completing the Disruption so the deferred rollout resumes")
		Eventually(func(g Gomega) {
			fresh := &v1alpha1.NodeOperation{}
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: opName}, fresh)).To(Succeed())
			fresh.Status.Phase = v1alpha1.NodeOperationPhaseCompleted
			g.Expect(k8sClient.Status().Update(ctx, fresh)).To(Succeed())
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		// With maxConcurrent=1 and both nodes equally Ready, either node may win
		// the freed slot first; once that winner applies 200, the other receives it.
		var firstWinner string
		Eventually(func(g Gomega) {
			if getNodeConfig(ctx, g, disruptingNode).Spec.Kubelet.MaxPods == 200 {
				firstWinner = disruptingNode
				return
			}
			if getNodeConfig(ctx, g, siblingNode).Spec.Kubelet.MaxPods == 200 {
				firstWinner = siblingNode
				return
			}
			g.Expect(false).To(BeTrue(), "expected one node to receive MaxPods=200 after Disruption completed")
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		if firstWinner != disruptingNode {
			reportApplied(ctx, firstWinner)
			Eventually(func(g Gomega) {
				g.Expect(getNodeConfig(ctx, g, disruptingNode).Spec.Kubelet.MaxPods).To(Equal(200))
			}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
		}
	})
})

// reportHeld is what the agent publishes while it holds a config it may not
// apply yet: the generation it is still running, and the request to interrupt.
func reportHeld(ctx context.Context, name string, heldGeneration int64) {
	GinkgoHelper()

	Eventually(func(g Gomega) {
		nc := getNodeConfig(ctx, g, name)
		meta.SetStatusCondition(&nc.Status.Conditions, metav1.Condition{
			Type:               internalv1alpha1.NodeConfigConditionTypeDisruptionApproved,
			Status:             metav1.ConditionFalse,
			Reason:             "ApprovalPending",
			Message:            "applying this config restarts kubelet",
			ObservedGeneration: heldGeneration,
		})
		// Deliberately claim the held generation is applied, Ready phase and all:
		// the rollout must not take an overstating agent's word while the same
		// status says the node still waits to be interrupted.
		meta.SetStatusCondition(&nc.Status.Conditions, metav1.Condition{
			Type:               internalv1alpha1.NodeConfigConditionTypeConfigurationApplied,
			Status:             metav1.ConditionTrue,
			Reason:             "ReconcileSucceeded",
			Message:            "the node is running the published configuration",
			ObservedGeneration: heldGeneration,
		})
		nc.Status.ObservedGeneration = heldGeneration
		nc.Status.AppliedGeneration = heldGeneration
		nc.Status.Phase = phaseReady
		g.Expect(k8sClient.Status().Update(ctx, nc)).To(Succeed())
	}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
}

// approvals returns every disruption approval that exists for a node, oldest
// first, so a spec can tell "asked once" from "asked again".
func approvals(ctx context.Context, g Gomega, nodeName string) []v1alpha1.NodeOperation {
	ops := &v1alpha1.NodeOperationList{}
	g.Expect(k8sClient.List(ctx, ops)).To(Succeed())
	var found []v1alpha1.NodeOperation
	for i := range ops.Items {
		if ops.Items[i].Spec.Type == v1alpha1.NodeOperationTypeDisruption && ops.Items[i].Spec.NodeName == nodeName {
			found = append(found, ops.Items[i])
		}
	}
	sort.Slice(found, func(i, j int) bool {
		return found[i].CreationTimestamp.Before(&found[j].CreationTimestamp)
	})
	return found
}

// clampWarnings returns the messages of the warnings the controller published on
// a NodeGroup about settings it could not carry over as written.
func clampWarnings(ctx context.Context, g Gomega, ngName string) []string {
	events := &corev1.EventList{}
	g.Expect(k8sClient.List(ctx, events)).To(Succeed())
	var messages []string
	for i := range events.Items {
		event := &events.Items[i]
		if event.Reason == settingClampedEvent && event.InvolvedObject.Name == ngName {
			messages = append(messages, event.Message)
		}
	}
	return messages
}

// touchNodeGroup annotates the group so the controller re-renders its nodes,
// standing in for whichever event would have brought the next pass along.
func touchNodeGroup(ctx context.Context, ngName string) {
	GinkgoHelper()

	Eventually(func(g Gomega) {
		ng := &deckhousev1.NodeGroup{}
		g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: ngName}, ng)).To(Succeed())
		patch := client.MergeFrom(ng.DeepCopy())
		if ng.Annotations == nil {
			ng.Annotations = map[string]string{}
		}
		ng.Annotations["nodeconfig.test.deckhouse.io/touched"] = time.Now().Format(time.RFC3339Nano)
		g.Expect(k8sClient.Patch(ctx, ng, patch)).To(Succeed())
	}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
}

// heartbeat is a kubelet saying nothing except that it is still there.
func heartbeat(ctx context.Context, nodeName string) {
	GinkgoHelper()

	Eventually(func(g Gomega) {
		node := &corev1.Node{}
		g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: nodeName}, node)).To(Succeed())
		node.Status.Conditions = []corev1.NodeCondition{{
			Type:              corev1.NodeReady,
			Status:            corev1.ConditionTrue,
			Reason:            "KubeletReady",
			LastHeartbeatTime: metav1.Now(),
		}}
		g.Expect(k8sClient.Status().Update(ctx, node)).To(Succeed())
	}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
}

// setContainerdDigest republishes the release's containerd sysext, the way a
// Deckhouse update does. Nothing watches the ConfigMap it lives in, so only a
// render pass picks it up — which is what makes it a probe for whether one ran.
func setContainerdDigest(ctx context.Context, digest string) {
	GinkgoHelper()

	patchConfigMapKey(ctx, imagesDigestsConfigMapName, imagesDigestsKey, testenv.ImagesDigestsJSON(digest))
	DeferCleanup(func(ctx context.Context) {
		patchConfigMapKey(ctx, imagesDigestsConfigMapName, imagesDigestsKey, testenv.ImagesDigestsJSON(testContainerdDigest))
	})
}

// patchConfigMapKey sets one key of a ConfigMap the release publishes in cloudInstanceManagerNS.
func patchConfigMapKey(ctx context.Context, name, key, value string) {
	GinkgoHelper()

	cm := &corev1.ConfigMap{}
	Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: cloudInstanceManagerNS, Name: name}, cm)).To(Succeed())
	patch := client.MergeFrom(cm.DeepCopy())
	cm.Data[key] = value
	Expect(k8sClient.Patch(ctx, cm, patch)).To(Succeed())
}

// digestOf returns the digest a config carries for one extension.
func digestOf(nc *internalv1alpha1.NodeConfig, name string) string {
	for _, ext := range nc.Spec.Extensions {
		if ext.Name == name {
			return ext.Digest
		}
	}
	return ""
}

// writeStaticClusterConfiguration publishes the secret a static cluster keeps
// its network layout in. Removed after the spec: it is cluster-wide, and a
// leftover would follow every render that runs after this one.
func writeStaticClusterConfiguration(ctx context.Context, cidrs ...string) {
	GinkgoHelper()

	config := "apiVersion: deckhouse.io/v1\nkind: StaticClusterConfiguration\ninternalNetworkCIDRs:\n"
	for _, cidr := range cidrs {
		config += "- " + cidr + "\n"
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: kubeSystemNS, Name: staticConfigSecretName},
		Data:       map[string][]byte{staticConfigKey: []byte(config)},
	}
	Expect(k8sClient.Create(ctx, secret)).To(Succeed())
	DeferCleanup(func(ctx context.Context) { _ = k8sClient.Delete(ctx, secret) })
}

// gateOver is a reconciler whose cached client is c and whose live reads go to the API server.
func gateOver(c client.Client) *Reconciler {
	gate := &Reconciler{}
	gate.Client = c
	gate.sources = &sourceReader{Reader: apiReader}
	gate.derived = &derived_status.Service{Client: k8sClient}
	return gate
}

// rolloutSlotFor asks the gate whether a node may be handed a new spec, reading
// the group afresh the way the first node of a pass does.
func rolloutSlotFor(ctx context.Context, g Gomega, r *Reconciler, ng *deckhousev1.NodeGroup, nodeName string) bool {
	budget, err := r.rolloutBudget(ctx, ng, newPass())
	g.Expect(err).NotTo(HaveOccurred())
	return budget.hasSlot(nodeName)
}

// staleGroupSnapshot is the group's NodeConfigs as a cache that stopped
// receiving updates would hold them: whatever the API server had at this moment,
// frozen.
func staleGroupSnapshot(ctx context.Context, ngName string) client.Client {
	GinkgoHelper()

	list := &internalv1alpha1.NodeConfigList{}
	Expect(k8sClient.List(ctx, list, client.MatchingLabels{nodecommon.NodeGroupLabel: ngName})).To(Succeed())
	objects := make([]client.Object, 0, len(list.Items))
	for i := range list.Items {
		objects = append(objects, &list.Items[i])
	}
	return fake.NewClientBuilder().WithScheme(suite.Scheme).WithObjects(objects...).Build()
}

// createAPIServerPod adds a never-ready kube-apiserver pod, the shape of a
// restarting master; the finalizer makes it linger in Terminating after delete,
// address still on it, the way a real mirror pod does.
func createAPIServerPod(ctx context.Context, podIP string) *corev1.Pod {
	GinkgoHelper()

	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:  kubeSystemNS,
			Name:       testenv.UniqueName("kube-apiserver"),
			Labels:     map[string]string{"component": "kube-apiserver", "tier": "control-plane"},
			Finalizers: []string{terminatingPodFinalizer},
		},
		Spec: corev1.PodSpec{
			HostNetwork: true,
			Containers:  []corev1.Container{{Name: "kube-apiserver", Image: "kube-apiserver:test"}},
		},
	}
	Expect(k8sClient.Create(ctx, pod)).To(Succeed())
	DeferCleanup(func(ctx context.Context) {
		// The pod has to be gone, not Terminating, before the next spec runs:
		// nothing runs kubelet here to finish the deletion, and a pod left behind
		// goes on publishing its address into every config rendered after it.
		fresh := &corev1.Pod{}
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(pod), fresh); err == nil {
			testenv.RemoveFinalizers(ctx, k8sClient, fresh)
			Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, fresh, client.GracePeriodSeconds(0)))).To(Succeed())
		}
		Eventually(func(g Gomega) {
			err := k8sClient.Get(ctx, client.ObjectKeyFromObject(pod), &corev1.Pod{})
			g.Expect(apierrors.IsNotFound(err)).To(BeTrue())
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	fresh := &corev1.Pod{}
	Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(pod), fresh)).To(Succeed())
	fresh.Status.PodIP = podIP
	Expect(k8sClient.Status().Update(ctx, fresh)).To(Succeed())
	return pod
}

// findOperation returns the operation covering this node, if the controller
// asked for one.
func findOperation(ctx context.Context, g Gomega, nodeName string) *v1alpha1.NodeOperation {
	ops := &v1alpha1.NodeOperationList{}
	g.Expect(k8sClient.List(ctx, ops)).To(Succeed())
	for i := range ops.Items {
		if ops.Items[i].Spec.NodeName == nodeName {
			return &ops.Items[i]
		}
	}
	return nil
}

// failOperation is a disruption that did not work out: a deadline that ran out,
// or a pod nothing could evict.
func failOperation(ctx context.Context, name string) {
	GinkgoHelper()

	Eventually(func(g Gomega) {
		op := &v1alpha1.NodeOperation{}
		g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: name}, op)).To(Succeed())
		op.Status.Phase = v1alpha1.NodeOperationPhaseFailed
		op.Status.FinishedAt = ptr.To(metav1.Now())
		g.Expect(k8sClient.Status().Update(ctx, op)).To(Succeed())
	}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
}

// finishedAttempt records a Disruption of the NodeConfig's revision that ended the given time
// ago. Created unapproved, so nothing acts on the node, and in a second of its own: the order
// of attempts is read off their whole-second creation timestamps.
func finishedAttempt(ctx context.Context, nc *internalv1alpha1.NodeConfig, phase v1alpha1.NodeOperationPhase, ago time.Duration) *v1alpha1.NodeOperation {
	GinkgoHelper()

	time.Sleep(time.Until(time.Now().Truncate(time.Second).Add(time.Second)))
	op := &v1alpha1.NodeOperation{
		ObjectMeta: metav1.ObjectMeta{Name: testenv.UniqueName("attempt")},
		Spec: v1alpha1.NodeOperationSpec{
			Type:             v1alpha1.NodeOperationTypeDisruption,
			NodeName:         nc.Name,
			ConfigGeneration: ptr.To(nc.Generation),
			NodeConfigUID:    nc.UID,
			Approved:         ptr.To(false),
		},
	}
	Expect(k8sClient.Create(ctx, op)).To(Succeed())
	DeferCleanup(func(ctx context.Context) { _ = k8sClient.Delete(ctx, op) })

	Eventually(func(g Gomega) {
		fresh := &v1alpha1.NodeOperation{}
		g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: op.Name}, fresh)).To(Succeed())
		fresh.Status.Phase = phase
		fresh.Status.FinishedAt = ptr.To(metav1.NewTime(time.Now().Add(-ago)))
		g.Expect(k8sClient.Status().Update(ctx, fresh)).To(Succeed())
	}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	return op
}

func retryReasonOf(ctx context.Context, g Gomega, name string) string {
	op := &v1alpha1.NodeOperation{}
	g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: name}, op)).To(Succeed())
	retry := meta.FindStatusCondition(op.Status.Conditions, "Retry")
	g.Expect(retry).NotTo(BeNil())
	g.Expect(retry.Status).To(Equal(metav1.ConditionFalse))
	return retry.Reason
}

// requestDisruption is what the agent does when the config it was given cannot
// be applied without restarting kubelet, containerd or the extensions.
func requestDisruption(ctx context.Context, name string, generation int64) {
	GinkgoHelper()

	Eventually(func(g Gomega) {
		nc := getNodeConfig(ctx, g, name)
		meta.SetStatusCondition(&nc.Status.Conditions, metav1.Condition{
			Type:               internalv1alpha1.NodeConfigConditionTypeDisruptionApproved,
			Status:             metav1.ConditionFalse,
			Reason:             "ApprovalPending",
			Message:            "applying this config restarts kubelet",
			ObservedGeneration: generation,
		})
		g.Expect(k8sClient.Status().Update(ctx, nc)).To(Succeed())
	}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
}

// reportApplied is what the node agent does after reconciling the spec it was
// given: the rollout waits for exactly this before moving on.
func reportApplied(ctx context.Context, name string) {
	GinkgoHelper()

	Eventually(func(g Gomega) {
		nc := getNodeConfig(ctx, g, name)
		meta.SetStatusCondition(&nc.Status.Conditions, metav1.Condition{
			Type:               internalv1alpha1.NodeConfigConditionTypeConfigurationApplied,
			Status:             metav1.ConditionTrue,
			Reason:             "ReconcileSucceeded",
			Message:            "the node is running the published configuration",
			ObservedGeneration: nc.Generation,
		})
		nc.Status.ObservedGeneration = nc.Generation
		nc.Status.AppliedGeneration = nc.Generation
		nc.Status.Phase = phaseReady
		g.Expect(k8sClient.Status().Update(ctx, nc)).To(Succeed())
	}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
}

// patchNodeGroup edits the group the way an operator does.
func patchNodeGroup(ctx context.Context, ngName string, mutate func(*deckhousev1.NodeGroup)) {
	GinkgoHelper()

	ng := &deckhousev1.NodeGroup{}
	Expect(k8sClient.Get(ctx, types.NamespacedName{Name: ngName}, ng)).To(Succeed())
	patch := client.MergeFrom(ng.DeepCopy())
	mutate(ng)
	Expect(k8sClient.Patch(ctx, ng, patch)).To(Succeed())
}

// setMaxPods raises the group's pod ceiling: the everyday NodeGroup edit these
// specs drift a node's config with.
func setMaxPods(ctx context.Context, ngName string, maxPods int32) {
	GinkgoHelper()

	patchNodeGroup(ctx, ngName, func(ng *deckhousev1.NodeGroup) { ng.Spec.Kubelet.MaxPods = ptr.To(maxPods) })
}

// publishedGeneration waits for the node's config to be published and returns
// the revision an agent would report against.
func publishedGeneration(ctx context.Context, nodeName string) int64 {
	GinkgoHelper()

	var generation int64
	Eventually(func(g Gomega) {
		generation = getNodeConfig(ctx, g, nodeName).Generation
		g.Expect(generation).NotTo(BeZero())
	}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	return generation
}

// reportMovedNode plays the agent of whichever node took the new spec: the
// others are still holding the old one and have nothing to report.
func reportMovedNode(ctx context.Context, names ...string) {
	GinkgoHelper()

	for _, name := range names {
		if getNodeConfig(ctx, Default, name).Spec.Kubelet.MaxPods == 200 {
			reportApplied(ctx, name)
		}
	}
}

// updatedNodes counts how many of the named nodes already carry the new spec.
func updatedNodes(ctx context.Context, g Gomega, names ...string) int {
	updated := 0
	for _, name := range names {
		if getNodeConfig(ctx, g, name).Spec.Kubelet.MaxPods == 200 {
			updated++
		}
	}
	return updated
}

func getNodeConfig(ctx context.Context, g Gomega, name string) *internalv1alpha1.NodeConfig {
	nc := &internalv1alpha1.NodeConfig{}
	g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: name}, nc)).To(Succeed())
	return nc
}

func createNode(ctx context.Context, name, ngName string) *corev1.Node {
	GinkgoHelper()

	node := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name:   name,
			Labels: map[string]string{nodecommon.NodeGroupLabel: ngName},
		},
	}
	Expect(k8sClient.Create(ctx, node)).To(Succeed())
	DeferCleanup(func(ctx context.Context) { _ = k8sClient.Delete(ctx, node) })
	return node
}

// createManagedNodeConfig stands for the NodeConfig this controller rendered for the node earlier.
func createManagedNodeConfig(ctx context.Context, name string) {
	GinkgoHelper()

	nc := &internalv1alpha1.NodeConfig{
		ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{managedByLabel: managedByValue}},
		Spec:       internalv1alpha1.NodeSpec{SystemType: internalv1alpha1.SystemTypeLegacyMutable, NodeName: name},
	}
	Expect(k8sClient.Create(ctx, nc)).To(Succeed())
	DeferCleanup(func(ctx context.Context) {
		Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, nc))).To(Succeed())
	})
}

// managedByBashible turns the group testenv.CreateImmutableNodeGroup builds into
// one bashible manages; only a CloudEphemeral one keeps its cloudInstances.
func managedByBashible(nodeType deckhousev1.NodeType) func(*deckhousev1.NodeGroup) {
	return func(ng *deckhousev1.NodeGroup) {
		ng.Spec.SystemType = deckhousev1.SystemTypeGenericOS
		ng.Spec.NodeType = nodeType
		if nodeType != deckhousev1.NodeTypeCloudEphemeral {
			ng.Spec.CloudInstances = nil
		}
	}
}
