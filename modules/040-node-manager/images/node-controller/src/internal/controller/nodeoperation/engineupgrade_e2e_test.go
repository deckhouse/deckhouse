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

package nodeoperation

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	deckhousev1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
	v1alpha1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1alpha1"
	internalv1alpha1 "github.com/deckhouse/node-controller/api/internal.deckhouse.io/v1alpha1"
	nodecommon "github.com/deckhouse/node-controller/internal/common"
	"github.com/deckhouse/node-controller/internal/testenv"
)

var _ = Describe("UpgradeEngine NodeOperations", Ordered, func() {
	BeforeAll(func(ctx context.Context) {
		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: cloudInstanceManagerNS}}
		err := k8sClient.Create(ctx, ns)
		if err != nil && !apierrors.IsAlreadyExists(err) {
			Expect(err).NotTo(HaveOccurred())
		}

		ms := testEngineModuleSource("deckhouse", testEngineRepo)
		Expect(k8sClient.Create(ctx, ms)).To(Succeed())
		DeferCleanup(func(ctx context.Context) { _ = k8sClient.Delete(ctx, ms) })

		mod := testEngineModule("Ready", "deckhouse")
		Expect(k8sClient.Create(ctx, mod)).To(Succeed())
		DeferCleanup(func(ctx context.Context) { _ = k8sClient.Delete(ctx, mod) })

		cm := testEngineReleaseCM("0.1.25", "engine", testEngineDigest)
		Expect(k8sClient.Create(ctx, cm)).To(Succeed())
		DeferCleanup(func(ctx context.Context) { _ = k8sClient.Delete(ctx, cm) })
	})

	It("rejects obsolete spec.engineUpgrade and keeps UpgradeEngine specs immutable", func(ctx context.Context) {
		node := createEngineTestNode(ctx, testenv.UniqueName("cel-engine"), string(deckhousev1.SystemTypeDeckhouseEngine), "boot-cel")
		op := createOperation(ctx, node.Name, v1alpha1.NodeOperationTypeUpgradeEngine, &v1alpha1.NodeOperationDrainSpec{Skip: true})

		err := k8sClient.Patch(ctx, op, mergePatch(`{"spec":{"engineUpgrade":{"expectedVersion":"0.1.25"}}}`),
			client.FieldValidation(metav1.FieldValidationStrict), client.DryRunAll)
		Expect(apierrors.IsInvalid(err)).To(BeTrue(), "expected unknown field error, got %v", err)
		Expect(err).To(MatchError(ContainSubstring(`unknown field "spec.engineUpgrade"`)))

		Eventually(func(g Gomega) {
			fresh := getOperation(ctx, g, op.Name)
			fresh.Spec.Drain.Skip = false
			g.Expect(k8sClient.Update(ctx, fresh)).To(MatchError(ContainSubstring("immutable")))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	It("refuses GenericOS nodes without cordoning or draining", func(ctx context.Context) {
		node := createEngineTestNode(ctx, testenv.UniqueName("generic"), string(deckhousev1.SystemTypeGenericOS), "boot-1")
		op := createOperation(ctx, node.Name, v1alpha1.NodeOperationTypeUpgradeEngine, nil)

		Eventually(func(g Gomega) {
			fresh := getOperation(ctx, g, op.Name)
			g.Expect(fresh.Status.Phase).To(Equal(v1alpha1.NodeOperationPhaseFailed))
			g.Expect(fresh.Status.Reason).To(Equal("UnsupportedSystemType"))
			g.Expect(fresh.Status.NodeWasUnschedulable).To(BeNil())
			freshNode := &corev1.Node{}
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: node.Name}, freshNode)).To(Succeed())
			g.Expect(freshNode.Annotations).NotTo(HaveKey(nodecommon.DrainingAnnotation))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	It("completes AlreadyUpToDate without cordoning or draining when digest matches", func(ctx context.Context) {
		node := createEngineTestNode(ctx, testenv.UniqueName("uptodate"), string(deckhousev1.SystemTypeDeckhouseEngine), "boot-1")
		createEngineTestNodeConfig(ctx, node.Name, testEngineDigest)
		op := createOperation(ctx, node.Name, v1alpha1.NodeOperationTypeUpgradeEngine, nil)

		Eventually(func(g Gomega) {
			fresh := getOperation(ctx, g, op.Name)
			g.Expect(fresh.Status.Phase).To(Equal(v1alpha1.NodeOperationPhaseCompleted))
			g.Expect(fresh.Status.Reason).To(Equal("AlreadyUpToDate"))
			g.Expect(fresh.Status.NodeWasUnschedulable).To(BeNil())
			freshNode := &corev1.Node{}
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: node.Name}, freshNode)).To(Succeed())
			g.Expect(freshNode.Annotations).NotTo(HaveKey(nodecommon.DrainingAnnotation))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	It("pins target, waits after reboot until NodeConfig confirms digest, then completes", func(ctx context.Context) {
		node := createEngineTestNode(ctx, testenv.UniqueName("upgrade-ok"), string(deckhousev1.SystemTypeDeckhouseEngine), "boot-1")
		nc := createEngineTestNodeConfig(ctx, node.Name, testOldDigest)
		op := createOperation(ctx, node.Name, v1alpha1.NodeOperationTypeUpgradeEngine, &v1alpha1.NodeOperationDrainSpec{Skip: true})

		Eventually(func(g Gomega) {
			fresh := getOperation(ctx, g, op.Name)
			g.Expect(fresh.Status.Phase).To(Equal(v1alpha1.NodeOperationPhaseInProgress))
			g.Expect(fresh.Status.Reason).To(Equal("WaitingForNode"))
			g.Expect(fresh.Status.EngineUpgrade).NotTo(BeNil())
			g.Expect(fresh.Status.EngineUpgrade.Version).To(Equal("0.1.25"))
			g.Expect(fresh.Status.EngineUpgrade.Repository).To(Equal(testEngineRepo))
			g.Expect(fresh.Status.EngineUpgrade.Path).To(Equal("engine"))
			g.Expect(fresh.Status.EngineUpgrade.RootFS).NotTo(BeNil())
			g.Expect(fresh.Status.EngineUpgrade.RootFS.Digest).To(Equal(testEngineDigest))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		By("node reporting RebootStarted")
		reportNodeCondition(ctx, op.Name, nodeReport("RebootStarted", "staging complete, rebooting"))
		Eventually(func(g Gomega) {
			fresh := getOperation(ctx, g, op.Name)
			g.Expect(fresh.Status.Phase).To(Equal(v1alpha1.NodeOperationPhaseInProgress))
			g.Expect(fresh.Status.Reason).To(Equal(reasonRebooting))
			g.Expect(fresh.Status.BootID).To(Equal("boot-1"))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		By("node coming back with new BootID and Ready, but NodeConfig still reporting old digest")
		updateNodeBootID(ctx, node.Name, "boot-2")
		Consistently(func(g Gomega) {
			fresh := getOperation(ctx, g, op.Name)
			g.Expect(fresh.Status.Phase).To(Equal(v1alpha1.NodeOperationPhaseInProgress))
			g.Expect(fresh.Status.Reason).To(Equal(reasonRebooting))
		}, testenv.NegativeCheckDuration, testenv.EventuallyPoll).Should(Succeed())

		By("nodelet confirming trial and publishing new digest in NodeConfig")
		updateNodeConfigOSStatus(ctx, nc.Name, testEngineDigest, false)
		Eventually(func(g Gomega) {
			fresh := getOperation(ctx, g, op.Name)
			g.Expect(fresh.Status.Phase).To(Equal(v1alpha1.NodeOperationPhaseCompleted))
			g.Expect(fresh.Status.Reason).To(Equal("Succeeded"))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	It("fails with EngineUpgradeRolledBack when NodeConfig reports rollback after reboot", func(ctx context.Context) {
		node := createEngineTestNode(ctx, testenv.UniqueName("upgrade-rb"), string(deckhousev1.SystemTypeDeckhouseEngine), "boot-1")
		nc := createEngineTestNodeConfig(ctx, node.Name, testOldDigest)
		op := createOperation(ctx, node.Name, v1alpha1.NodeOperationTypeUpgradeEngine, &v1alpha1.NodeOperationDrainSpec{Skip: true})

		Eventually(func(g Gomega) {
			g.Expect(getOperation(ctx, g, op.Name).Status.Phase).To(Equal(v1alpha1.NodeOperationPhaseInProgress))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		reportNodeCondition(ctx, op.Name, nodeReport("RebootStarted", "rebooting"))
		Eventually(func(g Gomega) {
			g.Expect(getOperation(ctx, g, op.Name).Status.Reason).To(Equal(reasonRebooting))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		updateNodeBootID(ctx, node.Name, "boot-2")
		updateNodeConfigOSStatus(ctx, nc.Name, testOldDigest, true)

		Eventually(func(g Gomega) {
			fresh := getOperation(ctx, g, op.Name)
			g.Expect(fresh.Status.Phase).To(Equal(v1alpha1.NodeOperationPhaseFailed))
			g.Expect(fresh.Status.Reason).To(Equal("EngineUpgradeRolledBack"))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})
})

func createEngineTestNode(ctx context.Context, name, systemType, bootID string) *corev1.Node {
	node := createNode(ctx, name, false)
	patch := client.MergeFrom(node.DeepCopy())
	if node.Labels == nil {
		node.Labels = map[string]string{}
	}
	node.Labels[nodecommon.NodeSystemTypeLabel] = systemType
	Expect(k8sClient.Patch(ctx, node, patch)).To(Succeed())
	updateNodeBootID(ctx, name, bootID)
	return node
}

func updateNodeBootID(ctx context.Context, name, bootID string) {
	Eventually(func(g Gomega) {
		node := &corev1.Node{}
		g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: name}, node)).To(Succeed())
		node.Status.NodeInfo.BootID = bootID
		node.Status.Conditions = []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}
		g.Expect(k8sClient.Status().Update(ctx, node)).To(Succeed())
	}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
}

func createEngineTestNodeConfig(ctx context.Context, nodeName, digest string) *internalv1alpha1.NodeConfig {
	nc := &internalv1alpha1.NodeConfig{
		ObjectMeta: metav1.ObjectMeta{Name: nodeName},
		Spec: internalv1alpha1.NodeSpec{
			SystemType:         internalv1alpha1.SystemTypeDeckhouseEngine,
			NodeName:           nodeName,
			APIServerEndpoints: []string{"https://10.0.0.1:6443"},
			OSImage:            internalv1alpha1.OSImage{Digest: testEngineDigest},
			Kubelet:            internalv1alpha1.Kubelet{BootstrapToken: "abc.def"},
			Extensions:         []internalv1alpha1.Extension{{Name: "nodelet", Digest: testNodeletDigest}},
		},
	}
	Expect(k8sClient.Create(ctx, nc)).To(Succeed())
	DeferCleanup(func(ctx context.Context) { _ = k8sClient.Delete(ctx, nc) })
	updateNodeConfigOSStatus(ctx, nodeName, digest, false)
	return nc
}

func updateNodeConfigOSStatus(ctx context.Context, nodeName, digest string, rolledBack bool) {
	Eventually(func(g Gomega) {
		nc := &internalv1alpha1.NodeConfig{}
		g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: nodeName}, nc)).To(Succeed())

		nc.Status.AppliedGeneration = nc.Generation
		nc.Status.Extensions = []internalv1alpha1.ExtensionStatus{
			{Name: "nodelet", Digest: testNodeletDigest, State: "Ready"},
		}
		nc.Status.OSImage = &internalv1alpha1.OSImageStatus{Digest: digest}
		version := "0.1.24"
		if digest == testEngineDigest {
			version = "0.1.25"
		}
		nc.Status.Engine = &internalv1alpha1.EngineStatus{
			RootFS: &internalv1alpha1.EngineRootFSStatus{Version: version},
		}
		if rolledBack {
			nc.Status.OSImage.FailedDigest = testEngineDigest
			meta.SetStatusCondition(&nc.Status.Conditions, metav1.Condition{
				Type:    osImageUpToDateCondition,
				Status:  metav1.ConditionFalse,
				Reason:  "OSImageRolledBack",
				Message: "initramfs rolled back",
			})
		}
		g.Expect(k8sClient.Status().Update(ctx, nc)).To(Succeed())
	}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
}

func reportNodeCondition(ctx context.Context, opName string, cond metav1.Condition) {
	Eventually(func(g Gomega) {
		op := &v1alpha1.NodeOperation{}
		g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: opName}, op)).To(Succeed())
		meta.SetStatusCondition(&op.Status.Conditions, cond)
		g.Expect(k8sClient.Status().Update(ctx, op)).To(Succeed())
	}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
}
