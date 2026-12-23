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

package nodegroup

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
	internalv1alpha1 "github.com/deckhouse/node-controller/api/internal.deckhouse.io/v1alpha1"
	mcmv1alpha1 "github.com/deckhouse/node-controller/api/machine.sapcloud.io/v1alpha1"
	"github.com/deckhouse/node-controller/internal/cloudprovider"
	providermock "github.com/deckhouse/node-controller/internal/cloudprovider/mock"
	nodecommon "github.com/deckhouse/node-controller/internal/common"
	"github.com/deckhouse/node-controller/internal/controller/nodegroup/common"
	calcconditions "github.com/deckhouse/node-controller/internal/controller/nodegroup/conditionscalc"
	"github.com/deckhouse/node-controller/internal/testenv"
)

const kubeSystemNamespace = "kube-system"

// uniqueNG yields a unique cluster-scoped NodeGroup name per spec. NodeGroups are cluster-scoped
// and envtest namespaces never truly delete, so each spec uses its own name for isolation.
func uniqueNG(base string) string { return testenv.UniqueName(base) }

func createNodeGroup(ng *v1.NodeGroup) *v1.NodeGroup {
	Expect(k8sClient.Create(suiteCtx, ng)).To(Succeed())
	return ng
}

func staticNodeGroup(name string) *v1.NodeGroup {
	return &v1.NodeGroup{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec:       v1.NodeGroupSpec{NodeType: v1.NodeTypeStatic},
	}
}

func cloudEphemeralNodeGroup(name string, zones []string, minPerZone, maxPerZone int32) *v1.NodeGroup {
	return &v1.NodeGroup{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: v1.NodeGroupSpec{
			NodeType: v1.NodeTypeCloudEphemeral,
			CloudInstances: &v1.CloudInstancesSpec{
				Zones:          zones,
				MinPerZone:     minPerZone,
				MaxPerZone:     maxPerZone,
				ClassReference: v1.ClassReference{Kind: "DVPInstanceClass", Name: name + "-class"},
			},
		},
	}
}

// createGroupNode creates a Node labelled into ngName. ready controls the NodeReady condition;
// checksum (when non-empty) sets the configuration-checksum annotation; extraAnnotations are
// merged in (e.g. disruption-required).
func createGroupNode(name, ngName string, ready bool, checksum string, extraAnnotations map[string]string) *corev1.Node {
	annotations := map[string]string{}
	for k, v := range extraAnnotations {
		annotations[k] = v
	}
	if checksum != "" {
		annotations[nodecommon.ConfigurationChecksumAnnotation] = checksum
	}
	node := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Labels:      map[string]string{nodecommon.NodeGroupLabel: ngName},
			Annotations: annotations,
		},
	}
	Expect(k8sClient.Create(suiteCtx, node)).To(Succeed())

	status := corev1.ConditionFalse
	if ready {
		status = corev1.ConditionTrue
	}
	node.Status.Conditions = []corev1.NodeCondition{{Type: corev1.NodeReady, Status: status}}
	Expect(k8sClient.Status().Update(suiteCtx, node)).To(Succeed())
	return node
}

// createAPIServerPod creates a kube-apiserver static pod carrying the version annotation
// control-plane-manager stamps on the real manifest. The labels match the Pod cache scope, so
// the controller sees it through its informer exactly as it would in a cluster.
func createAPIServerPod(name, version string) *corev1.Pod {
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Namespace:   kubeSystemNamespace,
			Labels:      map[string]string{"component": "kube-apiserver", "tier": "control-plane"},
			Annotations: map[string]string{"control-plane-manager.deckhouse.io/kubernetes-version": version},
		},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "kube-apiserver", Image: "kube-apiserver:" + version}},
		},
	}
	Expect(k8sClient.Create(suiteCtx, pod)).To(Succeed())
	return pod
}

// createControlPlaneNode creates a master Node reporting kubeletVersion. It exists to prove the
// clamp ignores it: a kubelet-derived clamp would pin the effective version to this value.
func createControlPlaneNode(name, kubeletVersion string) *corev1.Node {
	node := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name:   name,
			Labels: map[string]string{"node-role.kubernetes.io/control-plane": ""},
		},
	}
	Expect(k8sClient.Create(suiteCtx, node)).To(Succeed())

	node.Status.NodeInfo = corev1.NodeSystemInfo{KubeletVersion: kubeletVersion}
	Expect(k8sClient.Status().Update(suiteCtx, node)).To(Succeed())
	return node
}

// defaultDesiredKubernetesVersion seeds every spec via BeforeEach: the target version now comes
// from d8-cluster-kubernetes, and without the fixture it degrades to the running kube-apiserver
// version, which most specs do not create. Specs that assert on the version override it by calling
// the helper again.
const defaultDesiredKubernetesVersion = "1.33"

// createClusterKubernetesConfigMap upserts the ConfigMap so a spec-specific desiredVersion wins
// over the one seeded in BeforeEach instead of silently losing to an AlreadyExists no-op.
func createClusterKubernetesConfigMap(desiredVersion string) *corev1.ConfigMap {
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "d8-cluster-kubernetes", Namespace: kubeSystemNamespace},
		Data: map[string]string{
			"spec": "desiredVersion: \"" + desiredVersion + "\"\nupdateMode: Manual\n",
		},
	}

	err := k8sClient.Create(suiteCtx, cm)
	if apierrors.IsAlreadyExists(err) {
		existing := &corev1.ConfigMap{}
		Expect(k8sClient.Get(suiteCtx, types.NamespacedName{
			Namespace: kubeSystemNamespace, Name: "d8-cluster-kubernetes"}, existing)).To(Succeed())
		existing.Data = cm.Data
		Expect(k8sClient.Update(suiteCtx, existing)).To(Succeed())
		return existing
	}
	Expect(err).To(Succeed())
	return cm
}

func createChecksumSecret(ngName, checksum string) *corev1.Secret {
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      common.ConfigurationChecksumsSecretName,
			Namespace: common.MachineNamespace,
			// bashible-apiserver owns and labels this secret in production; the production
			// cache scopes machine-namespace Secret informers by that label, so cached reads
			// (and the checksum watch) see the fixture only when it carries the label.
			Labels: map[string]string{"app": "bashible-apiserver"},
		},
		Data: map[string][]byte{ngName: []byte(checksum)},
	}
	Expect(k8sClient.Create(suiteCtx, secret)).To(Succeed())
	return secret
}

// createMCMMachine creates an MCM Machine carrying the node-group label on its node template, the
// source the controller counts as an instance of ngName.
func createMCMMachine(name, ngName string) *mcmv1alpha1.Machine {
	m := &mcmv1alpha1.Machine{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: common.MachineNamespace,
			Labels:    map[string]string{nodecommon.NodeGroupLabel: ngName},
		},
		Spec: mcmv1alpha1.MachineSpec{
			NodeTemplateSpec: mcmv1alpha1.NodeTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{nodecommon.NodeGroupLabel: ngName}},
			},
		},
	}
	Expect(k8sClient.Create(suiteCtx, m)).To(Succeed())
	return m
}

// createMCMMachineDeployment creates an MCM MachineDeployment (unstructured) for ngName with the
// given replicas; failureMsg, when set, adds a status.failedMachines entry the controller turns
// into a LastMachineFailure and an Error condition.
func createMCMMachineDeployment(name, ngName string, replicas int64, failureMsg string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(common.MCMMachineDeploymentGVK)
	u.SetName(name)
	u.SetNamespace(common.MachineNamespace)
	u.SetLabels(map[string]string{"node-group": ngName})
	Expect(unstructured.SetNestedField(u.Object, replicas, "spec", "replicas")).To(Succeed())
	Expect(k8sClient.Create(suiteCtx, u)).To(Succeed())

	if failureMsg != "" {
		Expect(unstructured.SetNestedSlice(u.Object, []interface{}{
			map[string]interface{}{
				"name": name + "-broken",
				"lastOperation": map[string]interface{}{
					"description":    failureMsg,
					"lastUpdateTime": "2025-06-01T00:00:00Z",
				},
			},
		}, "status", "failedMachines")).To(Succeed())
		Expect(k8sClient.Status().Update(suiteCtx, u)).To(Succeed())
	}
	return u
}

func getNG(name string) *v1.NodeGroup {
	ng := &v1.NodeGroup{}
	Expect(k8sClient.Get(suiteCtx, types.NamespacedName{Name: name}, ng)).To(Succeed())
	return ng
}

func conditionStatus(ng *v1.NodeGroup, condType string) metav1.ConditionStatus {
	for i := range ng.Status.Conditions {
		if ng.Status.Conditions[i].Type == condType {
			return ng.Status.Conditions[i].Status
		}
	}
	return ""
}

// updateNodeConfigStatus writes the status the node agent would report, stamped like the agent
// stamps its node-level conditions: with the generation the node last looked at.
func updateNodeConfigStatus(name string, mutate func(*internalv1alpha1.NodeConfig)) {
	GinkgoHelper()
	nc := &internalv1alpha1.NodeConfig{}
	Expect(k8sClient.Get(suiteCtx, types.NamespacedName{Name: name}, nc)).To(Succeed())
	nc.Status.ObservedGeneration = nc.Generation
	nc.Status.StaticPods = []internalv1alpha1.StaticPodStatus{}
	mutate(nc)
	Expect(k8sClient.Status().Update(suiteCtx, nc)).To(Succeed())
}

func setNodeConfigCondition(nc *internalv1alpha1.NodeConfig, condType string, status metav1.ConditionStatus, reason string) {
	meta.SetStatusCondition(&nc.Status.Conditions, metav1.Condition{
		Type:               condType,
		Status:             status,
		Reason:             reason,
		ObservedGeneration: nc.Generation,
	})
}

// processedDeckhouse reads the unstructured status.deckhouse the status controller writes
// (synced flag, observed.checkSum and processed.checkSum); these fields are not on the typed
// NodeGroupStatus.
func processedDeckhouse(name string) (synced, observedCheckSum, processedCheckSum string) {
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(v1.GroupVersion.WithKind("NodeGroup"))
	if err := k8sClient.Get(suiteCtx, types.NamespacedName{Name: name}, u); err != nil {
		return "", "", ""
	}
	synced, _, _ = unstructured.NestedString(u.Object, "status", "deckhouse", "synced")
	observedCheckSum, _, _ = unstructured.NestedString(u.Object, "status", "deckhouse", "observed", "checkSum")
	processedCheckSum, _, _ = unstructured.NestedString(u.Object, "status", "deckhouse", "processed", "checkSum")
	return synced, observedCheckSum, processedCheckSum
}

// User story: As a platform user, I want my NodeGroup's status to accurately report node/ready/
// up-to-date counters, cloud desired/min/max, machine failures and an overall readiness summary, so
// that I can monitor the health and scaling of my node pool at a glance.
var _ = Describe("NodeGroup status controller", func() {
	// Every spec needs d8-cluster-kubernetes: AfterEach -> cleanupNodeGroupEnv deletes it, so a
	// BeforeSuite fixture would not survive past the first spec.
	BeforeEach(func() {
		createClusterKubernetesConfigMap(defaultDesiredKubernetesVersion)
	})

	Context("Static NodeGroup", func() {
		It("reports zero counters and a Ready summary when there are no nodes", func() {
			name := uniqueNG("static-empty")
			createNodeGroup(staticNodeGroup(name))

			Eventually(func(g Gomega) {
				ng := getNG(name)
				g.Expect(ng.Status.Nodes).To(Equal(int32(0)))
				g.Expect(ng.Status.Ready).To(Equal(int32(0)))
				g.Expect(ng.Status.UpToDate).To(Equal(int32(0)))
				g.Expect(ng.Status.Desired).To(Equal(int32(0)))
				g.Expect(ng.Status.ConditionSummary).NotTo(BeNil())
				g.Expect(ng.Status.ConditionSummary.Ready).To(Equal("True"))
				g.Expect(conditionStatus(ng, common.ConditionTypeReady)).To(Equal(metav1.ConditionTrue))
			}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
		})

		It("counts nodes and ready nodes, and marks up-to-date by matching checksum", func() {
			name := uniqueNG("static-counts")
			createNodeGroup(staticNodeGroup(name))
			createChecksumSecret(name, "good")
			createGroupNode(name+"-n1", name, true, "good", nil)
			createGroupNode(name+"-n2", name, true, "good", nil)
			createGroupNode(name+"-n3", name, false, "stale", nil)

			Eventually(func(g Gomega) {
				ng := getNG(name)
				g.Expect(ng.Status.Nodes).To(Equal(int32(3)))
				g.Expect(ng.Status.Ready).To(Equal(int32(2)))
				g.Expect(ng.Status.UpToDate).To(Equal(int32(2)))
			}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
		})

		It("sets Updating and WaitingForDisruptiveApproval when a node needs disruptive approval", func() {
			name := uniqueNG("static-disrupt")
			createNodeGroup(staticNodeGroup(name))
			createGroupNode(name+"-n1", name, true, "", map[string]string{
				nodecommon.DisruptionRequiredAnnotation: "",
			})

			Eventually(func(g Gomega) {
				ng := getNG(name)
				g.Expect(ng.Status.Nodes).To(Equal(int32(1)))
				g.Expect(conditionStatus(ng, common.ConditionTypeUpdating)).To(Equal(metav1.ConditionTrue))
				g.Expect(conditionStatus(ng, common.ConditionTypeWaitingForDisruptiveApproval)).To(Equal(metav1.ConditionTrue))
			}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
		})

		It("does not populate cloud counters for a Static NodeGroup", func() {
			name := uniqueNG("static-nocloud")
			createNodeGroup(staticNodeGroup(name))

			// Positive control: wait until the controller has populated the summary, so the
			// zero cloud counters below are a real result and not a not-yet-reconciled state.
			Eventually(func(g Gomega) {
				g.Expect(getNG(name).Status.ConditionSummary).NotTo(BeNil())
			}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

			Consistently(func(g Gomega) {
				ng := getNG(name)
				g.Expect(ng.Status.Desired).To(Equal(int32(0)))
				g.Expect(ng.Status.Min).To(Equal(int32(0)))
				g.Expect(ng.Status.Max).To(Equal(int32(0)))
				g.Expect(ng.Status.Instances).To(Equal(int32(0)))
				g.Expect(conditionStatus(ng, common.ConditionTypeScaling)).To(BeEmpty())
			}, testenv.NegativeCheckDuration, testenv.EventuallyPoll).Should(Succeed())
		})
	})

	Context("Immutable NodeGroup", func() {
		// User story: As a platform user, I want the status of an Immutable group to show where
		// its rollout is, so that UPTODATE, Updating and WaitingForDisruptiveApproval tell me the
		// same about Engine nodes as they do about bashible nodes.
		It("reads the rollout of its nodes off their NodeConfigs", func() {
			name := uniqueNG("immutable-rollout")
			ng := staticNodeGroup(name)
			ng.Spec.SystemType = v1.SystemTypeDeckhouseEngine
			createNodeGroup(ng)
			nodeName := name + "-n1"
			createGroupNode(nodeName, name, true, "", nil)

			nc := &internalv1alpha1.NodeConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:   nodeName,
					Labels: map[string]string{nodecommon.NodeGroupLabel: name},
				},
				Spec: internalv1alpha1.NodeSpec{
					SystemType: internalv1alpha1.SystemTypeLegacyImmutable,
					NodeName:   nodeName,
					OSImage:    internalv1alpha1.OSImage{Digest: testenv.TestOSImageDigest},
				},
			}
			Expect(k8sClient.Create(suiteCtx, nc)).To(Succeed())
			DeferCleanup(func() { _ = k8sClient.Delete(suiteCtx, nc) })

			By("the node applied the generation it was given")
			updateNodeConfigStatus(nodeName, func(nc *internalv1alpha1.NodeConfig) {
				nc.Status.AppliedGeneration = nc.Generation
				setNodeConfigCondition(nc, "ConfigurationApplied", metav1.ConditionTrue, "ReconcileSucceeded")
			})
			Eventually(func(g Gomega) {
				ng := getNG(name)
				g.Expect(ng.Status.UpToDate).To(Equal(int32(1)))
				g.Expect(conditionStatus(ng, common.ConditionTypeUpdating)).To(Equal(metav1.ConditionFalse))
				g.Expect(conditionStatus(ng, common.ConditionTypeWaitingForDisruptiveApproval)).To(Equal(metav1.ConditionFalse))
			}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

			By("the next generation waits for disruption approval")
			published := &internalv1alpha1.NodeConfig{}
			Expect(k8sClient.Get(suiteCtx, types.NamespacedName{Name: nodeName}, published)).To(Succeed())
			published.Spec.Kubelet.MaxPods = 120
			Expect(k8sClient.Update(suiteCtx, published)).To(Succeed())
			updateNodeConfigStatus(nodeName, func(nc *internalv1alpha1.NodeConfig) {
				setNodeConfigCondition(nc, "ConfigurationApplied", metav1.ConditionFalse, "DisruptionApprovalPending")
				setNodeConfigCondition(nc, "DisruptionApproved", metav1.ConditionFalse, "ApprovalPending")
			})
			Eventually(func(g Gomega) {
				ng := getNG(name)
				g.Expect(ng.Status.UpToDate).To(Equal(int32(0)))
				g.Expect(conditionStatus(ng, common.ConditionTypeUpdating)).To(Equal(metav1.ConditionTrue))
				g.Expect(conditionStatus(ng, common.ConditionTypeWaitingForDisruptiveApproval)).To(Equal(metav1.ConditionTrue))
			}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
		})
	})

	Context("CloudEphemeral NodeGroup", func() {
		It("computes desired/min/max/instances from the MachineDeployment and machines", func() {
			name := uniqueNG("cloud-counts")
			createNodeGroup(cloudEphemeralNodeGroup(name, []string{"a", "b"}, 1, 4))
			createMCMMachineDeployment(name+"-md", name, 3, "")
			createMCMMachine(name+"-m1", name)
			createMCMMachine(name+"-m2", name)

			Eventually(func(g Gomega) {
				ng := getNG(name)
				g.Expect(ng.Status.Min).To(Equal(int32(2)))     // minPerZone 1 * 2 zones
				g.Expect(ng.Status.Max).To(Equal(int32(8)))     // maxPerZone 4 * 2 zones
				g.Expect(ng.Status.Desired).To(Equal(int32(3))) // MachineDeployment replicas
				g.Expect(ng.Status.Instances).To(Equal(int32(2)))
				// Desired (3) > existing nodes (0): controller reports Scaling.
				g.Expect(conditionStatus(ng, common.ConditionTypeScaling)).To(Equal(metav1.ConditionTrue))
			}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
		})

		It("surfaces a failed machine as a LastMachineFailure, Error condition and non-ready summary", func() {
			name := uniqueNG("cloud-failed")
			createNodeGroup(cloudEphemeralNodeGroup(name, []string{"a"}, 1, 2))
			createMCMMachineDeployment(name+"-md", name, 1, "provider quota exceeded")

			Eventually(func(g Gomega) {
				ng := getNG(name)
				g.Expect(ng.Status.LastMachineFailures).To(HaveLen(1))
				g.Expect(ng.Status.LastMachineFailures[0].LastOperation).NotTo(BeNil())
				g.Expect(ng.Status.LastMachineFailures[0].LastOperation.Description).To(Equal("provider quota exceeded"))
				g.Expect(conditionStatus(ng, common.ConditionTypeError)).To(Equal(metav1.ConditionTrue))
				g.Expect(ng.Status.ConditionSummary).NotTo(BeNil())
				g.Expect(ng.Status.ConditionSummary.Ready).To(Equal("False"))
			}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
		})

		// createBothCapableProviderSecret publishes a provider that ships both engines, which is
		// what makes status.engine ambiguous. The Secret has a fixed cluster-wide name, so every
		// spec using it must be Serial.
		createBothCapableProviderSecret := func() {
			providerSecret := providermock.DefaultRegistration(map[string][]byte{
				"type":             []byte("yandex"),
				"machineClassKind": []byte("YandexMachineClass"),
				"capiClusterKind":  []byte("YandexCluster"),
			})
			Expect(k8sClient.Create(suiteCtx, providerSecret)).To(Succeed())
			DeferCleanup(func() {
				Expect(client.IgnoreNotFound(k8sClient.Delete(suiteCtx, providerSecret))).To(Succeed())
			})
		}

		It("pins a legacy NodeGroup to MCM instead of the both-capable default", Serial, func() {
			createBothCapableProviderSecret()

			name := uniqueNG("legacy-pin")
			createMCMMachineDeployment(name+"-nova", name, 1, "")
			createNodeGroup(cloudEphemeralNodeGroup(name, []string{"a"}, 1, 2))

			Eventually(func() string {
				return getNG(name).Status.Engine
			}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Equal("MCM"))
		})

		// The pin is irreversible, and writing CAPI for a group that really runs MCM recreates
		// every machine of the group. This is the direction every NodeGroup of a fresh
		// both-capable cluster takes, so the live read must not turn it into an MCM pin.
		It("pins a NodeGroup with no MCM MachineDeployment to CAPI", Serial, func() {
			createBothCapableProviderSecret()

			name := uniqueNG("fresh-pin")
			createNodeGroup(cloudEphemeralNodeGroup(name, []string{"a"}, 1, 2))

			Eventually(func() string {
				return getNG(name).Status.Engine
			}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Equal("CAPI"))
		})

		// A Cluster API group whose node capacity does not resolve has no cluster-autoscaler
		// template node. Scaling from zero it cannot work at all, which is an error; a group with
		// nodes works until none of them is registered, which is a warning on the same condition.
		It("reports a capacity that does not resolve: an error from zero, a warning above it", Serial, func() {
			// The default registration has a fixed name, hence Serial.
			providerSecret := providermock.DefaultRegistration(map[string][]byte{
				"type":                                   []byte("d8test"),
				"capiClusterKind":                        []byte("D8TestCluster"),
				cloudprovider.InstanceClassKindKey:       []byte(testClassKind),
				cloudprovider.InstanceClassAPIVersionKey: []byte("v1"),
			})
			Expect(k8sClient.Create(suiteCtx, providerSecret)).To(Succeed())
			DeferCleanup(func() {
				Expect(client.IgnoreNotFound(k8sClient.Delete(suiteCtx, providerSecret))).To(Succeed())
			})

			// An instance type outside the (absent) catalog and no spec.capacity.
			className := testenv.UniqueName("unknown-type")
			class := instanceClass(testClassKind, className, nil)
			Expect(unstructured.SetNestedField(class.Object, "d8test-unknown", "spec", "type")).To(Succeed())
			Expect(k8sClient.Create(suiteCtx, class)).To(Succeed())
			DeferCleanup(func() {
				Expect(client.IgnoreNotFound(k8sClient.Delete(suiteCtx, class))).To(Succeed())
			})

			capacityGroup := func(base string, minPerZone int32) string {
				ng := cloudEphemeralNodeGroup(uniqueNG(base), []string{"a"}, minPerZone, 2)
				ng.Spec.CloudInstances.ClassReference = v1.ClassReference{Kind: testClassKind, Name: className}
				return createNodeGroup(ng).Name
			}
			fromZero := capacityGroup("capacity-zero", 0)
			withNodes := capacityGroup("capacity-nodes", 1)

			errorCondition := func(g Gomega, name string) metav1.Condition {
				ng := getNG(name)
				g.Expect(ng.Status.Engine).To(Equal("CAPI"))
				condition := meta.FindStatusCondition(ng.Status.Conditions, common.ConditionTypeError)
				g.Expect(condition).NotTo(BeNil())
				return *condition
			}

			By("an error for the group that scales from zero")
			Eventually(func(g Gomega) {
				condition := errorCondition(g, fromZero)
				g.Expect(condition.Status).To(Equal(metav1.ConditionTrue))
				g.Expect(condition.Message).To(ContainSubstring("ScaleFromZero will not work"))
				g.Expect(condition.Message).To(ContainSubstring("instance class '" + className + "'"))
				g.Expect(getNG(fromZero).Status.Error).To(ContainSubstring("Capacity calculation failed"))
			}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

			By("a warning for the group with nodes: in the message, with the condition and the summary left clear")
			Eventually(func(g Gomega) {
				condition := errorCondition(g, withNodes)
				g.Expect(condition.Status).To(Equal(metav1.ConditionFalse))
				g.Expect(condition.Message).To(HavePrefix(calcconditions.ReasonCapacityMissing +
					": Capacity calculation failed for instance class '" + className + "'."))
				ng := getNG(withNodes)
				g.Expect(ng.Status.Error).To(BeEmpty())
				g.Expect(ng.Status.ConditionSummary).NotTo(BeNil())
				g.Expect(ng.Status.ConditionSummary.Ready).To(Equal("True"))
			}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

			By("d8_node_group_capacity_missing for both, told apart by scale_from_zero")
			series := func(name string) func() ([]string, error) {
				return func() ([]string, error) { return capacityMissingSeries(name) }
			}
			Eventually(series(fromZero), testenv.EventuallyTimeout, testenv.EventuallyPoll).
				Should(Equal([]string{testClassKind + "/" + className + " scale_from_zero=true"}))
			Eventually(series(withNodes), testenv.EventuallyTimeout, testenv.EventuallyPoll).
				Should(Equal([]string{testClassKind + "/" + className + " scale_from_zero=false"}))

			By("no series left by a deleted NodeGroup")
			deleted := getNG(fromZero)
			Expect(k8sClient.Delete(suiteCtx, deleted)).To(Succeed())
			testenv.RemoveFinalizers(suiteCtx, k8sClient, deleted)
			Eventually(series(fromZero), testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(BeEmpty())

			By("none once the capacity resolves")
			resolved := &unstructured.Unstructured{}
			resolved.SetGroupVersionKind(class.GroupVersionKind())
			Expect(k8sClient.Get(suiteCtx, client.ObjectKeyFromObject(class), resolved)).To(Succeed())
			Expect(unstructured.SetNestedMap(resolved.Object, map[string]interface{}{"cpu": "2", "memory": "4Gi"},
				"spec", "capacity")).To(Succeed())
			Expect(k8sClient.Update(suiteCtx, resolved)).To(Succeed())
			Eventually(series(withNodes), testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(BeEmpty())
		})
	})

	Context("effective Kubernetes version", func() {
		It("clamps by the kube-apiserver version, not by the control-plane kubelet version", func() {
			// The clamp keeps nodes from running ahead of the control plane, and its value is
			// what bashible installs as the kubelet package — master NodeGroup included. Reading
			// it from the control-plane Nodes' kubeletVersion would make it bound itself:
			// control-plane-manager refuses to advance the control plane past the node kubelets,
			// so neither side could ever move and no minor upgrade would complete. The apiserver
			// legitimately runs one minor ahead, which is what this spec pins: kubelet 1.33,
			// apiserver 1.35, target 1.36 -> 1.35.
			createClusterKubernetesConfigMap("1.36")
			createAPIServerPod("kube-apiserver-master-0", "1.35")
			createControlPlaneNode(uniqueNG("cp-node"), "v1.33.4")

			name := uniqueNG("kubever")
			createNodeGroup(staticNodeGroup(name))

			Eventually(func(g Gomega) {
				ng := &v1.NodeGroup{}
				g.Expect(k8sClient.Get(suiteCtx, client.ObjectKey{Name: name}, ng)).To(Succeed())
				g.Expect(ng.Status.KubernetesVersion).To(Equal("1.35"))
			}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
		})

		It("takes the lowest apiserver version while the control plane is mid-roll", func() {
			createClusterKubernetesConfigMap("1.36")
			createAPIServerPod("kube-apiserver-master-0", "1.35")
			createAPIServerPod("kube-apiserver-master-1", "1.34")
			createAPIServerPod("kube-apiserver-master-2", "1.34")

			name := uniqueNG("kubever-min")
			createNodeGroup(staticNodeGroup(name))

			Eventually(func(g Gomega) {
				ng := &v1.NodeGroup{}
				g.Expect(k8sClient.Get(suiteCtx, client.ObjectKey{Name: name}, ng)).To(Succeed())
				g.Expect(ng.Status.KubernetesVersion).To(Equal("1.34"))
			}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
		})
	})

	Context("deprecated fencing mode", func() {
		It("leaves a Watchdog NodeGroup with watchdog.timeout as the user wrote it", func() {
			name := uniqueNG("fencing-watchdog")
			ng := staticNodeGroup(name)
			ng.Spec.Fencing = &v1.FencingSpec{
				Mode:     v1.FencingModeWatchdog,
				Watchdog: &v1.FencingWatchdogSpec{Timeout: "60s"},
			}
			createNodeGroup(ng)

			// The controller has reconciled once it records the processed spec.
			Eventually(func(g Gomega) {
				_, _, processedCheckSum := processedDeckhouse(name)
				g.Expect(processedCheckSum).NotTo(BeEmpty())
			}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

			Expect(getNG(name).Spec.Fencing).To(Equal(&v1.FencingSpec{
				Mode:     v1.FencingModeWatchdog,
				Watchdog: &v1.FencingWatchdogSpec{Timeout: "60s"},
			}))
		})
	})

	Context("processed status", func() {
		It("records observed and processed and settles synced=True after reconciliation", func() {
			name := uniqueNG("processed")
			createNodeGroup(staticNodeGroup(name))

			// The controller records the observed spec and the processed spec from the same
			// reconcile (get_crds used to write observed BeforeHelm; without a writer synced
			// stayed False forever). Both checksums match, so synced settles True.
			Eventually(func(g Gomega) {
				synced, observedCheckSum, processedCheckSum := processedDeckhouse(name)
				g.Expect(processedCheckSum).NotTo(BeEmpty())
				g.Expect(observedCheckSum).To(Equal(processedCheckSum))
				g.Expect(synced).To(Equal("True"))
			}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
		})
	})
})

// User story: As the cluster-autoscaler hooks, I want the NodeGroup status to name the group's
// MachineDeployments, so that I configure the autoscaler from the objects that exist instead of
// recomputing names that may not match them.
var _ = Describe("NodeGroup status controller", func() {
	BeforeEach(func() {
		createClusterKubernetesConfigMap(defaultDesiredKubernetesVersion)
	})

	Context("status.machineDeployments", func() {
		const holdFinalizer = "test/hold"

		// envtest serves the CRD without the conversion webhook, so a read at an alpha version
		// shows what that version's schema keeps; the converters have their own round-trip tests
		// in api/deckhouse.io.
		servedVersions := []string{"v1alpha1", "v1alpha2", "v1"}

		inventory := func(name string) []v1.MachineDeploymentRef {
			return getNG(name).Status.MachineDeployments
		}

		inventoryAt := func(g Gomega, version, name string) ([]interface{}, bool) {
			u := &unstructured.Unstructured{}
			u.SetAPIVersion(v1.GroupVersion.Group + "/" + version)
			u.SetKind("NodeGroup")
			g.Expect(k8sClient.Get(suiteCtx, client.ObjectKey{Name: name}, u)).To(Succeed())
			list, found, err := unstructured.NestedSlice(u.Object, "status", "machineDeployments")
			g.Expect(err).NotTo(HaveOccurred())
			return list, found
		}

		// poke changes an annotation, which makes the status controller reconcile the group
		// outside its watches.
		poke := func(name string) {
			GinkgoHelper()
			ng := getNG(name)
			patched := ng.DeepCopy()
			if patched.Annotations == nil {
				patched.Annotations = map[string]string{}
			}
			patched.Annotations["test/poke"] = testenv.UniqueName("poke")
			Expect(k8sClient.Patch(suiteCtx, patched, client.MergeFrom(ng))).To(Succeed())
		}

		// setEngine stands in for the engine derived_status pins: without a provider registration
		// a CloudEphemeral group stays on None. The annotation wakes the controller, whose
		// For-predicate ignores status writes; the cache sees the annotation after the engine.
		setEngine := func(name, engine string) {
			GinkgoHelper()
			ng := getNG(name)
			patched := ng.DeepCopy()
			patched.Status.Engine = engine
			Expect(k8sClient.Status().Patch(suiteCtx, patched, client.MergeFrom(ng))).To(Succeed())
			poke(name)
		}

		// createCAPIMachineDeployment creates the smallest CAPI MachineDeployment the CRD accepts,
		// labelled into ngName.
		createCAPIMachineDeployment := func(name, ngName string) *unstructured.Unstructured {
			GinkgoHelper()
			u := &unstructured.Unstructured{Object: map[string]interface{}{
				"spec": map[string]interface{}{
					"clusterName": "e2e",
					"selector": map[string]interface{}{
						"matchLabels": map[string]interface{}{"node-group": ngName},
					},
					"template": map[string]interface{}{
						"spec": map[string]interface{}{
							"clusterName": "e2e",
							"bootstrap":   map[string]interface{}{"dataSecretName": name},
							"infrastructureRef": map[string]interface{}{
								"apiGroup": "infrastructure.cluster.x-k8s.io",
								"kind":     "DeckhouseMachineTemplate",
								"name":     name,
							},
						},
					},
				},
			}}
			u.SetGroupVersionKind(common.CAPIMachineDeploymentGVK)
			u.SetName(name)
			u.SetNamespace(common.MachineNamespace)
			u.SetLabels(map[string]string{"node-group": ngName})
			Expect(k8sClient.Create(suiteCtx, u)).To(Succeed())
			return u
		}

		hold := func(md *unstructured.Unstructured) {
			GinkgoHelper()
			patched := md.DeepCopy()
			patched.SetFinalizers([]string{holdFinalizer})
			Expect(k8sClient.Patch(suiteCtx, patched, client.MergeFrom(md))).To(Succeed())
		}

		// Without a reconcile the controller has nothing to publish from: the engine it pins is
		// the only trigger, so this spec fails if the list waits for a MachineDeployment event.
		It("publishes [] together with the engine it pins", Serial, func() {
			providerSecret := providermock.DefaultRegistration(map[string][]byte{
				"type":             []byte("yandex"),
				"machineClassKind": []byte("YandexMachineClass"),
				"capiClusterKind":  []byte("YandexCluster"),
			})
			Expect(k8sClient.Create(suiteCtx, providerSecret)).To(Succeed())
			DeferCleanup(func() {
				Expect(client.IgnoreNotFound(k8sClient.Delete(suiteCtx, providerSecret))).To(Succeed())
			})

			name := uniqueNG("inv-pin")
			createNodeGroup(cloudEphemeralNodeGroup(name, []string{"a"}, 1, 2))

			Eventually(func(g Gomega) {
				ng := getNG(name)
				g.Expect(ng.Status.Engine).To(Equal("CAPI"))
				g.Expect(ng.Status.MachineDeployments).NotTo(BeNil(), "[] is published with the engine, not left absent")
				g.Expect(ng.Status.MachineDeployments).To(BeEmpty())
			}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
		})

		It("lists only the MachineDeployments of the engine in status.engine, sorted, in every version", func() {
			mcmGroup := uniqueNG("inv-mcm")
			capiGroup := uniqueNG("inv-capi")
			createNodeGroup(cloudEphemeralNodeGroup(mcmGroup, []string{"a", "b"}, 1, 2))
			createNodeGroup(cloudEphemeralNodeGroup(capiGroup, []string{"a"}, 1, 2))
			setEngine(mcmGroup, "MCM")
			setEngine(capiGroup, "CAPI")

			createMCMMachineDeployment(mcmGroup+"-b", mcmGroup, 1, "")
			createMCMMachineDeployment(mcmGroup+"-a", mcmGroup, 1, "")
			createCAPIMachineDeployment(mcmGroup+"-capi", mcmGroup)
			createCAPIMachineDeployment(capiGroup+"-a", capiGroup)
			createMCMMachineDeployment(capiGroup+"-mcm", capiGroup, 1, "")
			// Another group's MachineDeployment, carrying a name that sorts between the two above.
			createMCMMachineDeployment(mcmGroup+"-a1", uniqueNG("inv-other"), 1, "")

			Eventually(func(g Gomega) {
				g.Expect(inventory(mcmGroup)).To(Equal([]v1.MachineDeploymentRef{
					{Name: mcmGroup + "-a"}, {Name: mcmGroup + "-b"},
				}))
				g.Expect(inventory(capiGroup)).To(Equal([]v1.MachineDeploymentRef{{Name: capiGroup + "-a"}}))
			}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

			for _, version := range servedVersions {
				Eventually(func(g Gomega) {
					list, found := inventoryAt(g, version, mcmGroup)
					g.Expect(found).To(BeTrue(), "status.machineDeployments is pruned at %s", version)
					g.Expect(list).To(Equal([]interface{}{
						map[string]interface{}{"name": mcmGroup + "-a"},
						map[string]interface{}{"name": mcmGroup + "-b"},
					}))
				}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
			}
		})

		It("keeps a MachineDeployment being deleted with deleting: true until it is gone, then leaves []", func() {
			name := uniqueNG("inv-delete")
			createNodeGroup(cloudEphemeralNodeGroup(name, []string{"a"}, 1, 2))
			setEngine(name, "MCM")
			md := createMCMMachineDeployment(name+"-a", name, 1, "")
			hold(md)

			Eventually(func() []v1.MachineDeploymentRef {
				return inventory(name)
			}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Equal([]v1.MachineDeploymentRef{{Name: name + "-a"}}))

			Expect(k8sClient.Delete(suiteCtx, md)).To(Succeed())
			Eventually(func() []v1.MachineDeploymentRef {
				return inventory(name)
			}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Equal([]v1.MachineDeploymentRef{{Name: name + "-a", Deleting: true}}))

			Expect(k8sClient.Get(suiteCtx, client.ObjectKeyFromObject(md), md)).To(Succeed())
			testenv.RemoveFinalizers(suiteCtx, k8sClient, md)

			for _, version := range servedVersions {
				Eventually(func(g Gomega) {
					list, found := inventoryAt(g, version, name)
					g.Expect(found).To(BeTrue(), "the last MachineDeployment gone leaves [] at %s, not an absent field", version)
					g.Expect(list).To(BeEmpty())
				}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
			}
		})

		It("leaves the field out for a group that is not CloudEphemeral or has no engine", func() {
			// A Static group with staticInstances runs on CAPI and has a CAPI MachineDeployment
			// with the node-group label; the autoscaler must not see it.
			static := uniqueNG("inv-static")
			staticNG := staticNodeGroup(static)
			staticNG.Spec.StaticInstances = &v1.StaticInstancesSpec{Count: ptr.To[int32](1)}
			createNodeGroup(staticNG)
			Eventually(func() string {
				return getNG(static).Status.Engine
			}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Equal("CAPI"))
			createCAPIMachineDeployment(static, static)

			noEngine := uniqueNG("inv-none")
			createNodeGroup(cloudEphemeralNodeGroup(noEngine, []string{"a"}, 1, 2))
			createMCMMachineDeployment(noEngine+"-a", noEngine, 1, "")
			Eventually(func() *v1.ConditionSummary {
				return getNG(noEngine).Status.ConditionSummary
			}, testenv.EventuallyTimeout, testenv.EventuallyPoll).ShouldNot(BeNil())

			Consistently(func(g Gomega) {
				g.Expect(inventory(static)).To(BeNil())
				g.Expect(inventory(noEngine)).To(BeNil())
			}, 3*time.Second, testenv.EventuallyPoll).Should(Succeed())
		})

		It("does not change the field while its MachineDeployments do not change", func() {
			name := uniqueNG("inv-steady")
			createNodeGroup(cloudEphemeralNodeGroup(name, []string{"a"}, 1, 2))
			setEngine(name, "MCM")
			createMCMMachineDeployment(name+"-a", name, 1, "")
			want := []v1.MachineDeploymentRef{{Name: name + "-a"}}
			Eventually(func() []v1.MachineDeploymentRef {
				return inventory(name)
			}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Equal(want))

			// A pass with nothing new must leave the list as it is. The field is compared, not
			// resourceVersion: the processed-status patch moves that on every pass.
			poke(name)
			Consistently(func() []v1.MachineDeploymentRef {
				return inventory(name)
			}, 5*time.Second, testenv.EventuallyPoll).Should(Equal(want))
		})

		// The schema half of a write through an alpha version: the object is decoded at that
		// version and pruned by its schema before it is stored.
		It("survives a write through v1alpha1 and v1alpha2", func() {
			name := uniqueNG("inv-alpha")
			createNodeGroup(cloudEphemeralNodeGroup(name, []string{"a"}, 1, 2))
			setEngine(name, "MCM")
			createMCMMachineDeployment(name+"-a", name, 1, "")
			want := []v1.MachineDeploymentRef{{Name: name + "-a"}}
			Eventually(func() []v1.MachineDeploymentRef {
				return inventory(name)
			}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Equal(want))

			for _, version := range []string{"v1alpha1", "v1alpha2"} {
				u := &unstructured.Unstructured{}
				u.SetAPIVersion(v1.GroupVersion.Group + "/" + version)
				u.SetKind("NodeGroup")
				u.SetName(name)
				patch := []byte(`{"metadata":{"labels":{"written-through":"` + version + `"}}}`)
				Expect(k8sClient.Patch(suiteCtx, u, client.RawPatch(types.MergePatchType, patch))).To(Succeed())
				// Labels do not wake the controller, so whatever the write dropped stays dropped.
				Expect(inventory(name)).To(Equal(want), "a write through %s dropped status.machineDeployments", version)
			}
		})
	})
})

var _ = AfterEach(func() {
	cleanupNodeGroupEnv()
})

// cleanupNodeGroupEnv removes every spec-created object. NodeGroups, Nodes and Machines are the
// inputs; the checksum Secret is shared (named configuration-checksums) so it is deleted too.
// Names are unique per spec, so this fully isolates specs despite envtest never truly deleting.
func cleanupNodeGroupEnv() {
	Eventually(func(g Gomega) {
		ngList := &v1.NodeGroupList{}
		g.Expect(k8sClient.List(suiteCtx, ngList)).To(Succeed())
		for i := range ngList.Items {
			_ = client.IgnoreNotFound(k8sClient.Delete(suiteCtx, &ngList.Items[i]))
			testenv.RemoveFinalizers(suiteCtx, k8sClient, &ngList.Items[i])
		}

		nodeList := &corev1.NodeList{}
		g.Expect(k8sClient.List(suiteCtx, nodeList)).To(Succeed())
		for i := range nodeList.Items {
			_ = client.IgnoreNotFound(k8sClient.Delete(suiteCtx, &nodeList.Items[i]))
		}

		mcmList := &mcmv1alpha1.MachineList{}
		g.Expect(k8sClient.List(suiteCtx, mcmList)).To(Succeed())
		for i := range mcmList.Items {
			_ = client.IgnoreNotFound(k8sClient.Delete(suiteCtx, &mcmList.Items[i]))
		}

		// Both engines: a spec may leave a CAPI MachineDeployment, or one held by a finalizer.
		var mdItems []unstructured.Unstructured
		for _, gvk := range []schema.GroupVersionKind{common.MCMMachineDeploymentGVK, common.CAPIMachineDeploymentGVK} {
			mdList := &unstructured.UnstructuredList{}
			mdList.SetGroupVersionKind(gvk.GroupVersion().WithKind("MachineDeploymentList"))
			g.Expect(k8sClient.List(suiteCtx, mdList)).To(Succeed())
			for i := range mdList.Items {
				_ = client.IgnoreNotFound(k8sClient.Delete(suiteCtx, &mdList.Items[i]))
				testenv.RemoveFinalizers(suiteCtx, k8sClient, &mdList.Items[i])
			}
			mdItems = append(mdItems, mdList.Items...)
		}

		secret := &corev1.Secret{}
		err := k8sClient.Get(suiteCtx, types.NamespacedName{
			Namespace: common.MachineNamespace, Name: common.ConfigurationChecksumsSecretName}, secret)
		if err == nil {
			_ = client.IgnoreNotFound(k8sClient.Delete(suiteCtx, secret))
		}

		// The version inputs live in kube-system and would otherwise leak into later specs.
		podList := &corev1.PodList{}
		g.Expect(k8sClient.List(suiteCtx, podList, client.InNamespace(kubeSystemNamespace))).To(Succeed())
		for i := range podList.Items {
			_ = client.IgnoreNotFound(k8sClient.Delete(suiteCtx, &podList.Items[i]))
		}

		clusterCfg := &corev1.Secret{}
		if err := k8sClient.Get(suiteCtx, types.NamespacedName{
			Namespace: kubeSystemNamespace, Name: "d8-cluster-configuration"}, clusterCfg); err == nil {
			_ = client.IgnoreNotFound(k8sClient.Delete(suiteCtx, clusterCfg))
		}

		clusterKubernetes := &corev1.ConfigMap{}
		if err := k8sClient.Get(suiteCtx, types.NamespacedName{
			Namespace: kubeSystemNamespace, Name: "d8-cluster-kubernetes"}, clusterKubernetes); err == nil {
			_ = client.IgnoreNotFound(k8sClient.Delete(suiteCtx, clusterKubernetes))
		}

		g.Expect(ngList.Items).To(BeEmpty())
		g.Expect(podList.Items).To(BeEmpty())
		g.Expect(nodeList.Items).To(BeEmpty())
		g.Expect(mcmList.Items).To(BeEmpty())
		g.Expect(mdItems).To(BeEmpty())
	}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
}
