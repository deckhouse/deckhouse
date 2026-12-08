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

package coexistence_test

import (
	"context"
	"time"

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
	v1alpha2 "github.com/deckhouse/node-controller/api/deckhouse.io/v1alpha2"
	internalv1alpha1 "github.com/deckhouse/node-controller/api/internal.deckhouse.io/v1alpha1"
	nodecommon "github.com/deckhouse/node-controller/internal/common"
	ua "github.com/deckhouse/node-controller/internal/controller/updateapproval/common"
	"github.com/deckhouse/node-controller/internal/testenv"
)

const (
	spotTerminationLabel = "node.deckhouse.io/termination-in-progress"
	podHoldFinalizer     = "coexistence.test.deckhouse.io/hold"
)

// User story: As a cluster operator, I want NodeOperation drains and bashible
// annotation-based drains to coexist safely across controllers so uncordon,
// concurrent updates, operation cancellation, and maintenance windows never
// reboot a live node, strand a cordon, or delete a spot instance prematurely.
var _ = Describe("NodeOperation and annotation-based drain coexistence", func() {
	It("drops stale drained=node-operation/<uid> after uncordon without deleting a spot Instance", func(ctx context.Context) {
		ngName := testenv.UniqueName("ng-drain-uncordon")
		createStaticNodeGroup(ctx, ngName, nil)

		nodeName := testenv.UniqueName("node-drain-uncordon")
		createReadyNode(ctx, nodeName, ngName, nil)

		podName := testenv.UniqueName("pod-evict")
		createBoundPod(ctx, podName, nodeName, false)

		op := createNodeOperation(ctx, nodeName, v1alpha1.NodeOperationTypeDrain)
		marker := nodecommon.NodeOperationDrainSource + "/" + string(op.UID)

		Eventually(func(g Gomega) {
			fresh := getOperation(ctx, g, op.Name)
			g.Expect(fresh.Status.Phase).To(Equal(v1alpha1.NodeOperationPhaseCompleted))

			n := getNode(ctx, g, nodeName)
			g.Expect(n.Spec.Unschedulable).To(BeTrue())
			g.Expect(n.Annotations).To(HaveKeyWithValue(nodecommon.DrainedAnnotation, marker))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		By("keeping drained=node-operation/<uid> while the node stays cordoned")
		Consistently(func(g Gomega) {
			n := getNode(ctx, g, nodeName)
			g.Expect(n.Spec.Unschedulable).To(BeTrue())
			g.Expect(n.Annotations).To(HaveKeyWithValue(nodecommon.DrainedAnnotation, marker))
		}, testenv.NegativeCheckDuration, testenv.EventuallyPoll).Should(Succeed())

		By("uncordoning the node alongside a spot Instance and termination label")
		createInstance(ctx, nodeName)
		patchNode(ctx, nodeName, func(n *corev1.Node) {
			n.Spec.Unschedulable = false
			if n.Labels == nil {
				n.Labels = map[string]string{}
			}

			n.Labels[spotTerminationLabel] = "true"
		})

		Eventually(func(g Gomega) {
			n := getNode(ctx, g, nodeName)
			g.Expect(n.Annotations).NotTo(HaveKey(nodecommon.DrainedAnnotation))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		Consistently(func(g Gomega) {
			inst := &v1alpha2.Instance{}
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: nodeName}, inst)).To(Succeed())
			g.Expect(inst.DeletionTimestamp.IsZero()).To(BeTrue())
		}, testenv.NegativeCheckDuration, testenv.EventuallyPoll).Should(Succeed())
	})

	It("clears stale drained=node-operation/<uid> before completing a new bashible drain", func(ctx context.Context) {
		ngName := testenv.UniqueName("ng-stale-reboot")
		createStaticNodeGroup(ctx, ngName, nil)

		nodeName := testenv.UniqueName("node-stale-reboot")
		createReadyNode(ctx, nodeName, ngName, map[string]string{
			nodecommon.DrainedAnnotation: nodecommon.NodeOperationDrainSource + "/old-op-uid",
		})

		podName := testenv.UniqueName("pod-stuck-bashible")
		createBoundPod(ctx, podName, nodeName, true)

		By("requesting a bashible drain while the stale drained marker is still present")
		patchNode(ctx, nodeName, func(n *corev1.Node) {
			if n.Annotations == nil {
				n.Annotations = map[string]string{}
			}

			n.Annotations[nodecommon.DrainingAnnotation] = "bashible"
		})

		Eventually(func(g Gomega) {
			n := getNode(ctx, g, nodeName)
			g.Expect(n.Spec.Unschedulable).To(BeTrue())
			g.Expect(n.Annotations).To(HaveKeyWithValue(nodecommon.DrainingAnnotation, "bashible"))
			g.Expect(n.Annotations).NotTo(HaveKey(nodecommon.DrainedAnnotation))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		By("never exposing a drained marker while eviction is still blocked")
		Consistently(func(g Gomega) {
			n := getNode(ctx, g, nodeName)
			g.Expect(n.Annotations).To(HaveKeyWithValue(nodecommon.DrainingAnnotation, "bashible"))
			g.Expect(n.Annotations).NotTo(HaveKey(nodecommon.DrainedAnnotation))
		}, testenv.NegativeCheckDuration, testenv.EventuallyPoll).Should(Succeed())

		By("completing the bashible drain once the pod exits")
		releasePod(ctx, podName)

		Eventually(func(g Gomega) {
			n := getNode(ctx, g, nodeName)
			g.Expect(n.Annotations).NotTo(HaveKey(nodecommon.DrainingAnnotation))
			g.Expect(n.Annotations).To(HaveKeyWithValue(nodecommon.DrainedAnnotation, "bashible"))
			g.Expect(n.Spec.Unschedulable).To(BeTrue())
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	It("preserves a NodeOperation drained marker and cordon during updateapproval cleanup", func(ctx context.Context) {
		ngName := testenv.UniqueName("ng-ua-cleanup")
		createStaticNodeGroup(ctx, ngName, nil)
		setChecksum(ctx, ngName, "checksum-v1")

		nodeName := testenv.UniqueName("node-ua-cleanup")
		createReadyNode(ctx, nodeName, ngName, map[string]string{
			ua.ConfigurationChecksumAnnotation: "checksum-v1",
		})

		op := createNodeOperation(ctx, nodeName, v1alpha1.NodeOperationTypeDrain)
		marker := nodecommon.NodeOperationDrainSource + "/" + string(op.UID)

		Eventually(func(g Gomega) {
			g.Expect(getOperation(ctx, g, op.Name).Status.Phase).To(Equal(v1alpha1.NodeOperationPhaseCompleted))
			g.Expect(getNode(ctx, g, nodeName).Annotations).To(HaveKeyWithValue(nodecommon.DrainedAnnotation, marker))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		By("triggering bashible update cleanup on the up-to-date node")
		patchNode(ctx, nodeName, func(n *corev1.Node) {
			n.Annotations[ua.ApprovedAnnotation] = ""
		})

		Eventually(func(g Gomega) {
			n := getNode(ctx, g, nodeName)
			g.Expect(n.Annotations).NotTo(HaveKey(ua.ApprovedAnnotation))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		Consistently(func(g Gomega) {
			n := getNode(ctx, g, nodeName)
			g.Expect(n.Spec.Unschedulable).To(BeTrue())
			g.Expect(n.Annotations).To(HaveKeyWithValue(nodecommon.DrainedAnnotation, marker))
		}, testenv.NegativeCheckDuration, testenv.EventuallyPoll).Should(Succeed())
	})

	It("skips bashible disruption approval and RollingUpdate deletion while a NodeOperation drain is active", func(ctx context.Context) {
		ngName := testenv.UniqueName("ng-ua-foreign-drain")
		createStaticNodeGroup(ctx, ngName, func(ng *deckhousev1.NodeGroup) {
			ng.Spec.Disruptions = &deckhousev1.DisruptionsSpec{
				ApprovalMode: deckhousev1.DisruptionApprovalModeRollingUpdate,
			}
		})
		setNodeGroupReadyStatus(ctx, ngName, 3)
		setChecksum(ctx, ngName, "checksum-v2")

		nodeName := testenv.UniqueName("node-ua-foreign-drain")
		createReadyNode(ctx, nodeName, ngName, map[string]string{
			ua.ConfigurationChecksumAnnotation: "checksum-v1",
		})
		createInstance(ctx, nodeName)

		podName := testenv.UniqueName("pod-stuck-op")
		createBoundPod(ctx, podName, nodeName, true)

		op := createNodeOperation(ctx, nodeName, v1alpha1.NodeOperationTypeReboot)
		marker := nodecommon.NodeOperationDrainSource + "/" + string(op.UID)

		Eventually(func(g Gomega) {
			n := getNode(ctx, g, nodeName)
			g.Expect(n.Annotations).To(HaveKeyWithValue(nodecommon.DrainingAnnotation, marker))
			g.Expect(n.Spec.Unschedulable).To(BeTrue())
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		By("asking updateapproval for a RollingUpdate disruption on the same node")
		patchNode(ctx, nodeName, func(n *corev1.Node) {
			n.Annotations[ua.ApprovedAnnotation] = ""
			n.Annotations[ua.RollingUpdateAnnotation] = ""
			n.Annotations[ua.DisruptionRequiredAnnotation] = ""
		})

		Consistently(func(g Gomega) {
			n := getNode(ctx, g, nodeName)
			g.Expect(n.Annotations).To(HaveKeyWithValue(nodecommon.DrainingAnnotation, marker))
			g.Expect(n.Annotations).NotTo(HaveKey(ua.DisruptionApprovedAnnotation))

			inst := &v1alpha2.Instance{}
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: nodeName}, inst)).To(Succeed())
			g.Expect(inst.DeletionTimestamp.IsZero()).To(BeTrue())
		}, testenv.NegativeCheckDuration, testenv.EventuallyPoll).Should(Succeed())
	})

	It("releases draining and cordon when a pre-handover Reboot is deleted, and keeps cordon when InProgress", func(ctx context.Context) {
		ngName := testenv.UniqueName("ng-delete-reboot")
		createStaticNodeGroup(ctx, ngName, nil)

		By("deleting a Reboot while its eviction is blocked on a pod")

		nodePre := testenv.UniqueName("node-delete-pre")
		createReadyNode(ctx, nodePre, ngName, nil)

		podPre := testenv.UniqueName("pod-stuck-reboot")
		createBoundPod(ctx, podPre, nodePre, true)

		opPre := createNodeOperation(ctx, nodePre, v1alpha1.NodeOperationTypeReboot)
		markerPre := nodecommon.NodeOperationDrainSource + "/" + string(opPre.UID)

		Eventually(func(g Gomega) {
			n := getNode(ctx, g, nodePre)
			g.Expect(n.Annotations).To(HaveKeyWithValue(nodecommon.DrainingAnnotation, markerPre))
			g.Expect(n.Spec.Unschedulable).To(BeTrue())

			fresh := getOperation(ctx, g, opPre.Name)
			g.Expect(fresh.Finalizers).NotTo(BeEmpty())
			g.Expect(fresh.Status.Phase).NotTo(Equal(v1alpha1.NodeOperationPhaseInProgress))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		Expect(k8sClient.Delete(ctx, opPre)).To(Succeed())

		Eventually(func(g Gomega) {
			err := k8sClient.Get(ctx, types.NamespacedName{Name: opPre.Name}, &v1alpha1.NodeOperation{})
			g.Expect(apierrors.IsNotFound(err)).To(BeTrue())

			n := getNode(ctx, g, nodePre)
			g.Expect(n.Annotations).NotTo(HaveKey(nodecommon.DrainingAnnotation))
			g.Expect(n.Annotations).NotTo(HaveKey(nodecommon.DrainedAnnotation))
			g.Expect(n.Spec.Unschedulable).To(BeFalse())
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		By("deleting a Reboot that already reached InProgress")

		nodeInProg := testenv.UniqueName("node-delete-inprog")
		createReadyNode(ctx, nodeInProg, ngName, nil)
		createBoundPod(ctx, testenv.UniqueName("pod-evict-reboot"), nodeInProg, false)

		opInProg := createNodeOperation(ctx, nodeInProg, v1alpha1.NodeOperationTypeReboot)

		Eventually(func(g Gomega) {
			g.Expect(getOperation(ctx, g, opInProg.Name).Status.Phase).To(Equal(v1alpha1.NodeOperationPhaseInProgress))
			g.Expect(getNode(ctx, g, nodeInProg).Spec.Unschedulable).To(BeTrue())
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		Expect(k8sClient.Delete(ctx, opInProg)).To(Succeed())

		Eventually(func(g Gomega) {
			err := k8sClient.Get(ctx, types.NamespacedName{Name: opInProg.Name}, &v1alpha1.NodeOperation{})
			g.Expect(apierrors.IsNotFound(err)).To(BeTrue())
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		Consistently(func(g Gomega) {
			g.Expect(getNode(ctx, g, nodeInProg).Spec.Unschedulable).To(BeTrue())
		}, testenv.NegativeCheckDuration, testenv.EventuallyPoll).Should(Succeed())
	})

	It("defers Deckhouse Engine Disruptions outside RollingUpdate windows and drains once the window opens", func(ctx context.Context) {
		testenv.EnsureClusterInputs(ctx, k8sClient)

		nowUTC := time.Now().UTC()
		dayNames := []string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"}
		today := dayNames[nowUTC.Weekday()]
		otherDay := dayNames[(nowUTC.Weekday()+2)%7]

		ngName := testenv.UniqueName("ng-engine-window")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName, func(ng *deckhousev1.NodeGroup) {
			ng.Spec.Disruptions = &deckhousev1.DisruptionsSpec{
				ApprovalMode: deckhousev1.DisruptionApprovalModeRollingUpdate,
				RollingUpdate: &deckhousev1.RollingUpdateDisruptionSpec{
					Windows: []deckhousev1.DisruptionWindow{{From: "02:00", To: "03:00", Days: []string{otherDay}}},
				},
			}
		})

		nodeName := testenv.UniqueName("node-engine-window")
		createReadyNode(ctx, nodeName, ngName, nil)

		var ncGen int64

		Eventually(func(g Gomega) {
			nc := &internalv1alpha1.NodeConfig{}
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: nodeName}, nc)).To(Succeed())
			ncGen = nc.Generation
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		requestDisruption(ctx, nodeName, ncGen)

		By("creating no Disruption NodeOperation while the RollingUpdate window is closed")
		Consistently(func(g Gomega) {
			g.Expect(operationsForNode(ctx, g, nodeName)).To(BeEmpty())
		}, testenv.NegativeCheckDuration, testenv.EventuallyPoll).Should(Succeed())

		By("opening the RollingUpdate window so nodeconfig creates the Disruption and draining completes it")
		Eventually(func(g Gomega) {
			ng := &deckhousev1.NodeGroup{}
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: ngName}, ng)).To(Succeed())
			ng.Spec.Disruptions.RollingUpdate.Windows = []deckhousev1.DisruptionWindow{{From: "00:00", To: "00:00", Days: []string{today}}}
			g.Expect(k8sClient.Update(ctx, ng)).To(Succeed())
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		var openGen int64

		Eventually(func(g Gomega) {
			nc := &internalv1alpha1.NodeConfig{}
			g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: nodeName}, nc)).To(Succeed())
			g.Expect(nc.Generation).To(BeNumerically(">", ncGen))
			openGen = nc.Generation
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		requestDisruption(ctx, nodeName, openGen)

		Eventually(func(g Gomega) {
			ops := operationsForNode(ctx, g, nodeName)
			g.Expect(ops).To(HaveLen(1))
			g.Expect(ops[0].Spec.Type).To(Equal(v1alpha1.NodeOperationTypeDisruption))
			g.Expect(ops[0].Status.Phase).To(Equal(v1alpha1.NodeOperationPhaseInProgress))
			g.Expect(getNode(ctx, g, nodeName).Spec.Unschedulable).To(BeTrue())
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})
})

func createStaticNodeGroup(ctx context.Context, name string, mutate func(*deckhousev1.NodeGroup)) *deckhousev1.NodeGroup {
	GinkgoHelper()

	ng := &deckhousev1.NodeGroup{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: deckhousev1.NodeGroupSpec{
			NodeType: deckhousev1.NodeTypeStatic,
		},
	}
	if mutate != nil {
		mutate(ng)
	}

	Expect(k8sClient.Create(ctx, ng)).To(Succeed())
	DeferCleanup(func(ctx context.Context) {
		_ = client.IgnoreNotFound(k8sClient.Delete(ctx, ng))
	})

	return ng
}

func setNodeGroupReadyStatus(ctx context.Context, name string, ready int32) {
	GinkgoHelper()

	Eventually(func(g Gomega) {
		ng := &deckhousev1.NodeGroup{}
		g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: name}, ng)).To(Succeed())
		ng.Status.Nodes = ready
		ng.Status.Ready = ready
		ng.Status.Desired = ready
		g.Expect(k8sClient.Status().Update(ctx, ng)).To(Succeed())
	}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
}

func setChecksum(ctx context.Context, ngName, checksum string) {
	GinkgoHelper()

	Eventually(func(g Gomega) {
		secret := &corev1.Secret{}
		g.Expect(k8sClient.Get(ctx, types.NamespacedName{
			Name:      ua.ConfigurationChecksumsSecretName,
			Namespace: ua.MachineNamespace,
		}, secret)).To(Succeed())

		if secret.Data == nil {
			secret.Data = map[string][]byte{}
		}

		secret.Data[ngName] = []byte(checksum)
		g.Expect(k8sClient.Update(ctx, secret)).To(Succeed())
	}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
}

func createReadyNode(ctx context.Context, name, ngName string, annotations map[string]string) *corev1.Node {
	GinkgoHelper()

	node := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Labels:      map[string]string{nodecommon.NodeGroupLabel: ngName},
			Annotations: annotations,
		},
	}
	Expect(k8sClient.Create(ctx, node)).To(Succeed())
	DeferCleanup(func(ctx context.Context) {
		_ = client.IgnoreNotFound(k8sClient.Delete(ctx, node))
	})

	Eventually(func(g Gomega) {
		fresh := &corev1.Node{}
		g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: name}, fresh)).To(Succeed())
		fresh.Status.Conditions = []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}
		g.Expect(k8sClient.Status().Update(ctx, fresh)).To(Succeed())
	}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

	return node
}

func createBoundPod(ctx context.Context, name, nodeName string, stuck bool) *corev1.Pod {
	GinkgoHelper()

	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: metav1.NamespaceDefault,
		},
		Spec: corev1.PodSpec{
			NodeName:                      nodeName,
			TerminationGracePeriodSeconds: new(int64(0)),
			Containers:                    []corev1.Container{{Name: "c", Image: "busybox"}},
		},
	}
	if stuck {
		pod.Finalizers = []string{podHoldFinalizer}
	}

	Expect(k8sClient.Create(ctx, pod)).To(Succeed())
	DeferCleanup(func(ctx context.Context) {
		releasePod(ctx, name)
		_ = client.IgnoreNotFound(k8sClient.Delete(ctx, pod, client.GracePeriodSeconds(0)))
	})

	return pod
}

func releasePod(ctx context.Context, name string) {
	GinkgoHelper()

	Eventually(func(g Gomega) {
		fresh := &corev1.Pod{}

		err := k8sClient.Get(ctx, types.NamespacedName{Namespace: metav1.NamespaceDefault, Name: name}, fresh)
		if apierrors.IsNotFound(err) {
			return
		}

		g.Expect(err).NotTo(HaveOccurred())

		if len(fresh.Finalizers) == 0 {
			return
		}

		testenv.RemoveFinalizers(ctx, k8sClient, fresh)
	}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
}

func createInstance(ctx context.Context, name string) *v1alpha2.Instance {
	GinkgoHelper()

	inst := &v1alpha2.Instance{ObjectMeta: metav1.ObjectMeta{Name: name}}
	Expect(k8sClient.Create(ctx, inst)).To(Succeed())
	DeferCleanup(func(ctx context.Context) {
		_ = client.IgnoreNotFound(k8sClient.Delete(ctx, inst))
	})

	return inst
}

func createNodeOperation(ctx context.Context, nodeName string, opType v1alpha1.NodeOperationType) *v1alpha1.NodeOperation {
	GinkgoHelper()

	op := &v1alpha1.NodeOperation{
		ObjectMeta: metav1.ObjectMeta{Name: testenv.UniqueName("op")},
		Spec: v1alpha1.NodeOperationSpec{
			Type:     opType,
			NodeName: nodeName,
		},
	}
	Expect(k8sClient.Create(ctx, op)).To(Succeed())
	DeferCleanup(func(ctx context.Context) {
		fresh := &v1alpha1.NodeOperation{}
		if err := k8sClient.Get(ctx, types.NamespacedName{Name: op.Name}, fresh); err == nil {
			testenv.RemoveFinalizers(ctx, k8sClient, fresh)
			_ = client.IgnoreNotFound(k8sClient.Delete(ctx, fresh))
		}
	})

	return op
}

func patchNode(ctx context.Context, name string, mutate func(*corev1.Node)) {
	GinkgoHelper()

	Eventually(func(g Gomega) {
		n := &corev1.Node{}
		g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: name}, n)).To(Succeed())
		before := n.DeepCopy()
		mutate(n)
		g.Expect(k8sClient.Patch(ctx, n, client.MergeFrom(before))).To(Succeed())
	}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
}

func getNode(ctx context.Context, g Gomega, name string) *corev1.Node {
	GinkgoHelper()

	n := &corev1.Node{}
	g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: name}, n)).To(Succeed())

	return n
}

func getOperation(ctx context.Context, g Gomega, name string) *v1alpha1.NodeOperation {
	GinkgoHelper()

	op := &v1alpha1.NodeOperation{}
	g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: name}, op)).To(Succeed())

	return op
}

func operationsForNode(ctx context.Context, g Gomega, nodeName string) []v1alpha1.NodeOperation {
	GinkgoHelper()

	list := &v1alpha1.NodeOperationList{}
	g.Expect(k8sClient.List(ctx, list)).To(Succeed())

	var matched []v1alpha1.NodeOperation

	for _, op := range list.Items {
		if op.Spec.NodeName == nodeName {
			matched = append(matched, op)
		}
	}

	return matched
}

func requestDisruption(ctx context.Context, name string, generation int64) {
	GinkgoHelper()

	Eventually(func(g Gomega) {
		nc := &internalv1alpha1.NodeConfig{}
		g.Expect(k8sClient.Get(ctx, types.NamespacedName{Name: name}, nc)).To(Succeed())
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
