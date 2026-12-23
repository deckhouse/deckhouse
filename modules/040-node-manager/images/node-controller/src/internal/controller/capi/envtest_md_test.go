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

package capi

import (
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	gomegatypes "github.com/onsi/gomega/types"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	capiv1beta2 "github.com/deckhouse/node-controller/api/cluster.x-k8s.io/v1beta2"
	deckhousev1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
	"github.com/deckhouse/node-controller/internal/clusterautoscaler/capacity"
	autoscalercapi "github.com/deckhouse/node-controller/internal/clusterautoscaler/capi"
	"github.com/deckhouse/node-controller/internal/common"
	"github.com/deckhouse/node-controller/internal/controller/nodegroup/derived_status"
	"github.com/deckhouse/node-controller/internal/testenv"
)

// This spec guards the two regressions the cluster benchmarks caught:
//   - the MachineDeployment must be rendered in the FIRST reconcile after NodeGroup
//     creation (the engine is derived, not awaited from status.engine — the status
//     controller is not part of this suite on purpose);
//   - the event filters (For-predicates, MD create filter) must not starve the
//     controller of the creation event.
var _ = Describe("CAPI MachineDeployment rendering", func() {
	const icName = "ubuntu"

	// diskIcName carries a root disk; icName does not, which is how a class whose disk size
	// node-controller cannot know looks to it.
	const diskIcName = "ubuntu-disk"

	newInstanceClassNamed := func(name string) *unstructured.Unstructured {
		ic := &unstructured.Unstructured{}
		ic.SetAPIVersion("deckhouse.io/v1alpha1")
		ic.SetKind("DVPInstanceClass")
		ic.SetName(name)
		Expect(unstructured.SetNestedMap(ic.Object, map[string]interface{}{
			"cpu": map[string]interface{}{
				"cores":        int64(4),
				"coreFraction": "100%",
			},
			"memory": map[string]interface{}{"size": "8Gi"},
		}, "spec", "virtualMachine")).To(Succeed())
		if name == diskIcName {
			Expect(unstructured.SetNestedField(ic.Object, "30Gi", "spec", "rootDisk", "size")).To(Succeed())
		}
		return ic
	}
	newInstanceClass := func() *unstructured.Unstructured { return newInstanceClassNamed(icName) }

	newNodeGroup := func(name string) *deckhousev1.NodeGroup {
		ng := &deckhousev1.NodeGroup{}
		ng.Name = name
		ng.Spec.NodeType = deckhousev1.NodeTypeCloudEphemeral
		ng.Spec.CloudInstances = &deckhousev1.CloudInstancesSpec{
			ClassReference: deckhousev1.ClassReference{Kind: "DVPInstanceClass", Name: icName},
			MinPerZone:     1,
			MaxPerZone:     1,
			Zones:          []string{"zone-a"},
		}
		return ng
	}

	It("renders the MachineDeployment and infrastructure template for a fresh NodeGroup", func() {
		Expect(client.IgnoreAlreadyExists(k8sClient.Create(suiteCtx, newInstanceClass()))).To(Succeed())

		ng := newNodeGroup("cap-e2e")
		Expect(k8sClient.Create(suiteCtx, ng)).To(Succeed())
		DeferCleanup(func() {
			_ = k8sClient.Delete(suiteCtx, ng)
			Eventually(func() bool {
				mdList := &capiv1beta2.MachineDeploymentList{}
				_ = k8sClient.List(suiteCtx, mdList, client.InNamespace(common.MachineNamespace),
					client.MatchingLabels{"node-group": ng.Name})
				return len(mdList.Items) == 0
			}, 30*time.Second, 250*time.Millisecond).Should(BeTrue(), "MDs must be cleaned up on NodeGroup deletion")
		})

		var md *capiv1beta2.MachineDeployment
		Eventually(func() error {
			mdList := &capiv1beta2.MachineDeploymentList{}
			if err := k8sClient.List(suiteCtx, mdList, client.InNamespace(common.MachineNamespace),
				client.MatchingLabels{"node-group": ng.Name}); err != nil {
				return err
			}
			if len(mdList.Items) != 1 {
				return fmt.Errorf("expected 1 MachineDeployment, got %d", len(mdList.Items))
			}
			md = &mdList.Items[0]
			return nil
		}, 20*time.Second, 250*time.Millisecond).Should(Succeed())

		By("the MD references the rendered infrastructure template and a stable bootstrap secret name")
		infraRef := md.Spec.Template.Spec.InfrastructureRef
		Expect(infraRef.Kind).To(Equal("DeckhouseMachineTemplate"))
		Expect(md.Spec.Template.Spec.Bootstrap.DataSecretName).NotTo(BeNil())
		Expect(*md.Spec.Template.Spec.Bootstrap.DataSecretName).To(HavePrefix(ng.Name + "-"))

		By("the infrastructure template exists and is owned by node-controller's SSA apply")
		mt := &unstructured.Unstructured{}
		mt.SetAPIVersion("infrastructure.cluster.x-k8s.io/v1alpha1")
		mt.SetKind("DeckhouseMachineTemplate")
		Expect(k8sClient.Get(suiteCtx, types.NamespacedName{
			Namespace: common.MachineNamespace, Name: infraRef.Name,
		}, mt)).To(Succeed())
		Expect(mt.GetLabels()).To(HaveKeyWithValue("node-group", ng.Name))
	})

	It("publishes CPU and memory capacity for scale-from-zero", func() {
		Expect(client.IgnoreAlreadyExists(k8sClient.Create(suiteCtx, newInstanceClass()))).To(Succeed())

		ng := newNodeGroup(testenv.UniqueName("cap-zero"))
		ng.Spec.CloudInstances.MinPerZone = 0
		Expect(k8sClient.Create(suiteCtx, ng)).To(Succeed())
		DeferCleanup(func() { _ = k8sClient.Delete(suiteCtx, ng) })

		Eventually(func(g Gomega) map[string]string {
			mdList := &capiv1beta2.MachineDeploymentList{}
			g.Expect(k8sClient.List(suiteCtx, mdList, client.InNamespace(common.MachineNamespace),
				client.MatchingLabels{"node-group": ng.Name})).To(Succeed())
			g.Expect(mdList.Items).To(HaveLen(1))
			return mdList.Items[0].Annotations
		}, 20*time.Second, 250*time.Millisecond).Should(SatisfyAll(
			HaveKeyWithValue("capacity.cluster-autoscaler.kubernetes.io/cpu", "4"),
			HaveKeyWithValue("capacity.cluster-autoscaler.kubernetes.io/memory", "8Gi"),
			Not(HaveKey("capacity.cluster-autoscaler.kubernetes.io/ephemeral-disk")),
		))
	})

	// Without it the template node has no ephemeral-storage: a pod requesting any never scales the
	// group up from zero, and identical zones stop counting as similar for balancing.
	It("publishes the root disk as ephemeral-disk for scale-from-zero", func() {
		Expect(client.IgnoreAlreadyExists(k8sClient.Create(suiteCtx, newInstanceClassNamed(diskIcName)))).To(Succeed())

		ng := newNodeGroup(testenv.UniqueName("cap-disk"))
		ng.Spec.CloudInstances.ClassReference.Name = diskIcName
		ng.Spec.CloudInstances.MinPerZone = 0
		Expect(k8sClient.Create(suiteCtx, ng)).To(Succeed())
		DeferCleanup(func() { _ = k8sClient.Delete(suiteCtx, ng) })

		Eventually(func(g Gomega) map[string]string {
			mdList := &capiv1beta2.MachineDeploymentList{}
			g.Expect(k8sClient.List(suiteCtx, mdList, client.InNamespace(common.MachineNamespace),
				client.MatchingLabels{"node-group": ng.Name})).To(Succeed())
			g.Expect(mdList.Items).To(HaveLen(1))
			return mdList.Items[0].Annotations
		}, 20*time.Second, 250*time.Millisecond).Should(SatisfyAll(
			HaveKeyWithValue("capacity.cluster-autoscaler.kubernetes.io/cpu", "4"),
			// 30Gi less evictionHard nodefs.available (5%) and Auto's systemReserved (1Gi).
			HaveKeyWithValue("capacity.cluster-autoscaler.kubernetes.io/ephemeral-disk", "28160Mi"),
		))
	})

	DescribeTable("renders the bootstrap template of a Deckhouse Engine group",
		func(systemType deckhousev1.SystemType) {
			Expect(client.IgnoreAlreadyExists(k8sClient.Create(suiteCtx, newInstanceClass()))).To(Succeed())

			ng := newNodeGroup(testenv.UniqueName("cap-engine"))
			ng.Spec.SystemType = systemType
			Expect(testenv.CreateNodeGroup(suiteCtx, k8sClient, ng)).To(Succeed())
			DeferCleanup(func() { _ = k8sClient.Delete(suiteCtx, ng) })

			tmpl := &unstructured.Unstructured{}
			tmpl.SetAPIVersion("bootstrap.deckhouse.io/v1alpha1")
			tmpl.SetKind("NodeBootstrapConfigTemplate")
			Eventually(func() error {
				return k8sClient.Get(suiteCtx, types.NamespacedName{Namespace: common.MachineNamespace, Name: ng.Name}, tmpl)
			}, 20*time.Second, 250*time.Millisecond).Should(Succeed())
		},
		Entry("DeckhouseEngine", deckhousev1.SystemTypeDeckhouseEngine),
		Entry("Immutable", deckhousev1.SystemTypeLegacyImmutable),
	)

	// Mechanism 2 of the contract: what reaches the API server is what the package returns. A
	// golden test of the package cannot see the reconciler bypassing it, losing keys on the way to
	// the object or overwriting them after the call; this spec holds the stored object against the
	// package called on the same input, key by key, for a group from zero and a group with nodes.
	It("applies to the MachineDeployment exactly what clusterautoscaler/capi.Annotations returns", func() {
		Expect(client.IgnoreAlreadyExists(k8sClient.Create(suiteCtx, newInstanceClassNamed(diskIcName)))).To(Succeed())

		for _, bounds := range []struct{ min, max int32 }{{0, 2}, {1, 3}} {
			ng := newNodeGroup(testenv.UniqueName(fmt.Sprintf("cap-contract-%d", bounds.min)))
			ng.Spec.CloudInstances.ClassReference.Name = diskIcName
			ng.Spec.CloudInstances.MinPerZone = bounds.min
			ng.Spec.CloudInstances.MaxPerZone = bounds.max
			ng.Spec.NodeTemplate = &deckhousev1.NodeTemplate{
				Labels: map[string]string{"team": "ml", "node.deckhouse.io/gpu": ""},
				Taints: []corev1.Taint{
					{Key: "dedicated", Value: "gpu", Effect: corev1.TaintEffectNoSchedule},
					{Key: "accelerator", Effect: corev1.TaintEffectNoExecute},
				},
			}
			Expect(k8sClient.Create(suiteCtx, ng)).To(Succeed())
			DeferCleanup(func() { _ = k8sClient.Delete(suiteCtx, ng) })

			// The NodeGroup as the reconciler reads it, CRD defaults included, and the class
			// newInstanceClassNamed describes: 4 cores, 8Gi, a 30Gi root disk.
			stored := &deckhousev1.NodeGroup{}
			Expect(k8sClient.Get(suiteCtx, client.ObjectKeyFromObject(ng), stored)).To(Succeed())
			nodeLabels, nodeTaints := derived_status.NodeLabelsAndTaints(stored)
			bootDisk := resource.MustParse("30Gi")
			storage, ok := templateEphemeralStorage(bootDisk, stored.Spec.Kubelet)
			Expect(ok).To(BeTrue())
			want := autoscalercapi.Annotations(autoscalercapi.NodeGroupInput{
				MinReplicas: bounds.min,
				MaxReplicas: bounds.max,
				Labels:      nodeLabels,
				Taints:      nodeTaints,
				Capacity: &capacity.InstanceType{
					CPU: resource.MustParse("4"), Memory: resource.MustParse("8Gi"), BootDisk: bootDisk,
				},
				TemplateEphemeralStorage: &storage,
			})
			Expect(want.CapacityMissing).To(BeFalse())
			Expect(want.Annotations).To(HaveLen(7), "bounds, labels, taints, cpu, memory and ephemeral-disk")

			matchers := make([]gomegatypes.GomegaMatcher, 0, len(want.Annotations))
			for key, value := range want.Annotations {
				matchers = append(matchers, HaveKeyWithValue(key, value))
			}
			Eventually(func(g Gomega) map[string]string {
				mdList := &capiv1beta2.MachineDeploymentList{}
				g.Expect(k8sClient.List(suiteCtx, mdList, client.InNamespace(common.MachineNamespace),
					client.MatchingLabels{"node-group": ng.Name})).To(Succeed())
				g.Expect(mdList.Items).To(HaveLen(1))
				return mdList.Items[0].Annotations
			}, 20*time.Second, 250*time.Millisecond).Should(SatisfyAll(matchers...), "NodeGroup %s", ng.Name)
		}
	})

	// A class node-controller cannot size: no template node for the autoscaler. Check #3 refuses a
	// group that scales from zero — it could never get a node — and a group with nodes is rendered
	// without the capacity annotations; its NodeGroup carries the warning (status controller, not in
	// this suite).
	Context("when the node capacity does not resolve", func() {
		var className string

		BeforeEach(func() {
			className = testenv.UniqueName("unsized")
			ic := &unstructured.Unstructured{}
			ic.SetAPIVersion("deckhouse.io/v1alpha1")
			ic.SetKind("DVPInstanceClass")
			ic.SetName(className)
			// No memory size.
			Expect(unstructured.SetNestedField(ic.Object, int64(4), "spec", "virtualMachine", "cpu", "cores")).To(Succeed())
			Expect(k8sClient.Create(suiteCtx, ic)).To(Succeed())
			DeferCleanup(func() { _ = k8sClient.Delete(suiteCtx, ic) })
		})

		listMDs := func(g Gomega, ngName string) []capiv1beta2.MachineDeployment {
			mdList := &capiv1beta2.MachineDeploymentList{}
			g.Expect(k8sClient.List(suiteCtx, mdList, client.InNamespace(common.MachineNamespace),
				client.MatchingLabels{"node-group": ngName})).To(Succeed())
			return mdList.Items
		}

		It("renders a group with nodes without the capacity annotations", func() {
			ng := newNodeGroup(testenv.UniqueName("cap-unsized"))
			ng.Spec.CloudInstances.ClassReference.Name = className
			ng.Spec.CloudInstances.MaxPerZone = 3
			Expect(k8sClient.Create(suiteCtx, ng)).To(Succeed())
			DeferCleanup(func() { _ = k8sClient.Delete(suiteCtx, ng) })

			Eventually(func(g Gomega) map[string]string {
				mds := listMDs(g, ng.Name)
				g.Expect(mds).To(HaveLen(1))
				return mds[0].Annotations
			}, 20*time.Second, 250*time.Millisecond).Should(SatisfyAll(
				HaveKeyWithValue(autoscalercapi.MinSizeAnnotation, "1"),
				HaveKeyWithValue(autoscalercapi.MaxSizeAnnotation, "3"),
				Not(HaveKey(autoscalercapi.CPUAnnotation)),
				Not(HaveKey(autoscalercapi.MemoryAnnotation)),
				Not(HaveKey(autoscalercapi.EphemeralDiskAnnotation)),
			))
		})

		It("renders nothing for a group that scales from zero", func() {
			ng := newNodeGroup(testenv.UniqueName("cap-unsized-zero"))
			ng.Spec.CloudInstances.ClassReference.Name = className
			ng.Spec.CloudInstances.MinPerZone = 0
			ng.Spec.CloudInstances.MaxPerZone = 3
			Expect(k8sClient.Create(suiteCtx, ng)).To(Succeed())
			DeferCleanup(func() { _ = k8sClient.Delete(suiteCtx, ng) })

			By("waiting for the reconcile: the cleanup finalizer goes on before anything is rendered")
			Eventually(func(g Gomega) []string {
				got := &deckhousev1.NodeGroup{}
				g.Expect(k8sClient.Get(suiteCtx, client.ObjectKeyFromObject(ng), got)).To(Succeed())
				return got.Finalizers
			}, 20*time.Second, 250*time.Millisecond).Should(ContainElement(mdCleanupFinalizer))

			Consistently(func(g Gomega) {
				g.Expect(listMDs(g, ng.Name)).To(BeEmpty())
			}, 3*time.Second, 250*time.Millisecond).Should(Succeed())
		})
	})

	// Before the migration helm rendered the infrastructure template and pruned it when the
	// NodeGroup left its values. node-controller took the rendering over, and for a while
	// nothing took the deletion over: a live cluster ended up with one orphaned template per
	// zone for every NodeGroup ever deleted.
	It("deletes the infrastructure template when the NodeGroup is removed", func() {
		Expect(client.IgnoreAlreadyExists(k8sClient.Create(suiteCtx, newInstanceClass()))).To(Succeed())

		ng := newNodeGroup(testenv.UniqueName("cap-teardown"))
		Expect(k8sClient.Create(suiteCtx, ng)).To(Succeed())

		templates := func(g Gomega) []unstructured.Unstructured {
			list := &unstructured.UnstructuredList{}
			list.SetAPIVersion("infrastructure.cluster.x-k8s.io/v1alpha1")
			list.SetKind("DeckhouseMachineTemplateList")
			g.Expect(k8sClient.List(suiteCtx, list, client.InNamespace(common.MachineNamespace),
				client.MatchingLabels{"node-group": ng.Name})).To(Succeed())
			return list.Items
		}

		Eventually(func(g Gomega) int { return len(templates(g)) },
			20*time.Second, 250*time.Millisecond).Should(Equal(1), "the template must be rendered first")

		Expect(k8sClient.Delete(suiteCtx, ng)).To(Succeed())

		Eventually(func(g Gomega) int { return len(templates(g)) },
			30*time.Second, 250*time.Millisecond).Should(BeZero(), "no template may outlive its NodeGroup")

		Eventually(func() bool {
			got := &deckhousev1.NodeGroup{}
			return apierrors.IsNotFound(k8sClient.Get(suiteCtx, client.ObjectKeyFromObject(ng), got))
		}, 30*time.Second, 250*time.Millisecond).Should(BeTrue(), "the finalizer must be released")
	})

	// Rolling nodes is never acceptable. dataSecretName is part of spec.template, so rewriting
	// it replaces the MachineSet and recreates every node of the group. MachineDeployments
	// created before the Secret name became zone-based carry a checksum-based name, and the
	// reconciler must keep it instead of applying the name it would compute today.
	It("never rewrites the bootstrap secret name of an existing MachineDeployment", func() {
		Expect(client.IgnoreAlreadyExists(k8sClient.Create(suiteCtx, newInstanceClass()))).To(Succeed())

		ng := newNodeGroup("cap-adopt")
		Expect(k8sClient.Create(suiteCtx, ng)).To(Succeed())
		DeferCleanup(func() { _ = k8sClient.Delete(suiteCtx, ng) })

		mdKey := types.NamespacedName{}
		Eventually(func() error {
			mdList := &capiv1beta2.MachineDeploymentList{}
			if err := k8sClient.List(suiteCtx, mdList, client.InNamespace(common.MachineNamespace),
				client.MatchingLabels{"node-group": ng.Name}); err != nil {
				return err
			}
			if len(mdList.Items) != 1 {
				return fmt.Errorf("expected 1 MachineDeployment, got %d", len(mdList.Items))
			}
			mdKey = client.ObjectKeyFromObject(&mdList.Items[0])
			return nil
		}, 20*time.Second, 250*time.Millisecond).Should(Succeed())

		By("pinning a legacy, checksum-style bootstrap secret name on the existing MD")
		const legacyName = "cap-adopt-legacychecksum"
		// The reconcile that created this MachineDeployment may still be in flight, holding the
		// computed name it read before the pin; its apply would overwrite the pin and the
		// assertion below would then be measuring that race instead of adoption. Re-pin until it
		// sticks — once no apply is in flight, the value stays and the loop ends.
		Eventually(func(g Gomega) string {
			md := &capiv1beta2.MachineDeployment{}
			g.Expect(k8sClient.Get(suiteCtx, mdKey, md)).To(Succeed())
			if name := md.Spec.Template.Spec.Bootstrap.DataSecretName; name != nil && *name == legacyName {
				return *name
			}
			patched := md.DeepCopy()
			patched.Spec.Template.Spec.Bootstrap.DataSecretName = ptr(legacyName)
			g.Expect(k8sClient.Patch(suiteCtx, patched, client.MergeFrom(md))).To(Succeed())
			return ""
		}, 20*time.Second, 500*time.Millisecond).Should(Equal(legacyName))

		By("forcing a reconcile that re-applies the MachineDeployment")
		fresh := &deckhousev1.NodeGroup{}
		Expect(k8sClient.Get(suiteCtx, types.NamespacedName{Name: ng.Name}, fresh)).To(Succeed())
		bumped := fresh.DeepCopy()
		bumped.Annotations = map[string]string{"manual-rollout-id": "adopt-1"}
		Expect(k8sClient.Patch(suiteCtx, bumped, client.MergeFrom(fresh))).To(Succeed())

		By("the legacy name survives — no MachineSet replacement, no node roll")
		Consistently(func(g Gomega) {
			got := &capiv1beta2.MachineDeployment{}
			g.Expect(k8sClient.Get(suiteCtx, mdKey, got)).To(Succeed())
			g.Expect(got.Spec.Template.Spec.Bootstrap.DataSecretName).NotTo(BeNil())
			g.Expect(*got.Spec.Template.Spec.Bootstrap.DataSecretName).To(Equal(legacyName))
		}, 5*time.Second, 500*time.Millisecond).Should(Succeed())
	})
})

// User story: As a cluster operator, I want the machines of the control plane to survive a deletion
// of NodeGroup master, so that node-controller restores the group onto nodes that are still there.
var _ = Describe("CAPI MachineDeployment controller and NodeGroup master", func() {
	const masterName = "master"
	// holdFinalizer keeps a deleted master in deletion for the specs to watch: envtest runs no
	// masternodegroup controller, whose own finalizer does that in a cluster.
	const holdFinalizer = "test.deckhouse.io/hold"

	getMaster := func(g Gomega) *deckhousev1.NodeGroup {
		ng := &deckhousev1.NodeGroup{}
		g.Expect(k8sClient.Get(suiteCtx, types.NamespacedName{Name: masterName}, ng)).To(Succeed())
		return ng
	}

	createMaster := func(finalizers ...string) {
		ng := &deckhousev1.NodeGroup{ObjectMeta: metav1.ObjectMeta{Name: masterName, Finalizers: finalizers}}
		ng.Spec.NodeType = deckhousev1.NodeTypeStatic
		Expect(k8sClient.Create(suiteCtx, ng)).To(Succeed())
		DeferCleanup(func() {
			testenv.RemoveFinalizers(suiteCtx, k8sClient, getMaster(Default))
			Expect(client.IgnoreNotFound(k8sClient.Delete(suiteCtx, ng))).To(Succeed())
			Eventually(func() bool {
				return apierrors.IsNotFound(k8sClient.Get(suiteCtx, client.ObjectKeyFromObject(ng), &deckhousev1.NodeGroup{}))
			}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(BeTrue())
		})
	}

	It("never puts the cleanup finalizer on NodeGroup master", func() {
		createMaster()

		Consistently(func(g Gomega) {
			g.Expect(getMaster(g).Finalizers).NotTo(ContainElement(mdCleanupFinalizer))
		}, testenv.NegativeCheckDuration, testenv.EventuallyPoll).Should(Succeed())
	})

	It("takes the cleanup finalizer an older release put off NodeGroup master", func() {
		createMaster(mdCleanupFinalizer)

		Eventually(func(g Gomega) {
			g.Expect(getMaster(g).Finalizers).NotTo(ContainElement(mdCleanupFinalizer))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	It("keeps the MachineDeployments of a deleted NodeGroup master", func() {
		createMaster(mdCleanupFinalizer, holdFinalizer)

		md := &capiv1beta2.MachineDeployment{
			ObjectMeta: metav1.ObjectMeta{
				Name:      testenv.UniqueName("master"),
				Namespace: common.MachineNamespace,
				Labels:    map[string]string{"node-group": masterName},
			},
			Spec: capiv1beta2.MachineDeploymentSpec{
				ClusterName: "static",
				Selector:    metav1.LabelSelector{MatchLabels: map[string]string{"node-group": masterName}},
				Template: capiv1beta2.MachineTemplateSpec{
					ObjectMeta: capiv1beta2.ObjectMeta{Labels: map[string]string{"node-group": masterName}},
					Spec: capiv1beta2.MachineSpec{
						ClusterName: "static",
						Bootstrap:   capiv1beta2.Bootstrap{DataSecretName: ptr("manual-bootstrap-for-master")},
						InfrastructureRef: capiv1beta2.ContractVersionedObjectReference{
							APIGroup: "infrastructure.cluster.x-k8s.io",
							Kind:     "StaticMachineTemplate",
							Name:     masterName,
						},
					},
				},
			},
		}
		Expect(k8sClient.Create(suiteCtx, md)).To(Succeed())
		DeferCleanup(func() {
			Expect(client.IgnoreNotFound(k8sClient.Delete(suiteCtx, md))).To(Succeed())
		})

		Expect(k8sClient.Delete(suiteCtx, getMaster(Default))).To(Succeed())
		Eventually(func(g Gomega) {
			g.Expect(getMaster(g).Finalizers).To(ConsistOf(holdFinalizer), "released without a cleanup")
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
		Consistently(func(g Gomega) {
			g.Expect(k8sClient.Get(suiteCtx, client.ObjectKeyFromObject(md), &capiv1beta2.MachineDeployment{})).To(Succeed())
		}, testenv.NegativeCheckDuration, testenv.EventuallyPoll).Should(Succeed())
	})
})
