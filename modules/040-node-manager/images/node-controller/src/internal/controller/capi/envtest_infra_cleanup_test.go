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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	deckhousev1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
	"github.com/deckhouse/node-controller/internal/cloudprovider"
	"github.com/deckhouse/node-controller/internal/common"
	ngcommon "github.com/deckhouse/node-controller/internal/controller/nodegroup/common"
	"github.com/deckhouse/node-controller/internal/testenv"
)

// User story: As an operator deleting an upgraded NodeGroup while its provider catalog is unavailable, I want cleanup to recover the engine kinds from live MachineDeployments, so that no infrastructure templates or credentials are orphaned.
var _ = Describe("NodeGroup cleanup without a provider catalog", func() {
	It("persists recovered kinds before deleting MachineDeployments and removes all owned objects", func() {
		name := testenv.UniqueName("cleanup")
		legacy := &corev1.Secret{}
		legacyKey := types.NamespacedName{Namespace: cloudprovider.RegistrationSecretNamespace, Name: cloudprovider.RegistrationSecretBaseName}
		Expect(k8sClient.Get(suiteCtx, legacyKey, legacy)).To(Succeed())
		originalData := legacy.Data
		legacy.Data = nil
		Expect(k8sClient.Update(suiteCtx, legacy)).To(Succeed())
		DeferCleanup(func() {
			fresh := &corev1.Secret{}
			Expect(k8sClient.Get(suiteCtx, legacyKey, fresh)).To(Succeed())
			fresh.Data = originalData
			Expect(k8sClient.Update(suiteCtx, fresh)).To(Succeed())
		})

		ng := &deckhousev1.NodeGroup{ObjectMeta: metav1.ObjectMeta{Name: name, Finalizers: []string{mdCleanupFinalizer}},
			Spec: deckhousev1.NodeGroupSpec{
				NodeType: deckhousev1.NodeTypeCloudEphemeral,
				CloudInstances: &deckhousev1.CloudInstancesSpec{
					ClassReference: deckhousev1.ClassReference{Kind: "DVPInstanceClass", Name: "worker"},
					MinPerZone:     1, MaxPerZone: 1, Zones: []string{"zone-a"},
				},
			}}
		Expect(k8sClient.Create(suiteCtx, ng)).To(Succeed())
		DeferCleanup(func() { _ = k8sClient.Delete(suiteCtx, ng) })

		capiMD := cleanupEnvtestCAPIDeployment(name+"-current", name)
		mcmMD := newUnstructured("machine.sapcloud.io", "v1alpha1", "MachineDeployment")
		mcmMD.SetName(name + "-mcm")
		mcmMD.SetNamespace(common.MachineNamespace)
		mcmMD.SetLabels(map[string]string{ngcommon.MachineDeploymentNodeGroupLabel: name})
		mcmMD.SetFinalizers([]string{"test.deckhouse.io/hold-deletion"})
		Expect(unstructured.SetNestedMap(mcmMD.Object, map[string]any{
			"kind": "YandexMachineClass", "name": name + "-class",
		}, "spec", "template", "spec", "class")).To(Succeed())

		for _, object := range []client.Object{capiMD, mcmMD} {
			Expect(k8sClient.Create(suiteCtx, object)).To(Succeed())
			DeferCleanup(func() {
				testenv.RemoveFinalizers(suiteCtx, k8sClient, object)
				_ = k8sClient.Delete(suiteCtx, object)
			})
		}

		template := newUnstructured("infrastructure.cluster.x-k8s.io", "v1alpha1", "DeckhouseMachineTemplate")
		template.SetName(name + "-template")
		template.SetNamespace(common.MachineNamespace)
		template.SetLabels(map[string]string{ngcommon.MachineDeploymentNodeGroupLabel: name})

		machineClass := newUnstructured("machine.sapcloud.io", "v1alpha1", "YandexMachineClass")
		machineClass.SetName(name + "-class")
		machineClass.SetNamespace(common.MachineNamespace)
		machineClass.SetLabels(map[string]string{ngcommon.MachineDeploymentNodeGroupLabel: name})

		credentials := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
			Namespace: common.MachineNamespace, Name: name + "-class",
			Labels: map[string]string{
				"heritage": "deckhouse", "module": "node-manager", ngcommon.MachineDeploymentNodeGroupLabel: name,
			},
		}, Data: map[string][]byte{"userData": []byte("test-value")}}
		for _, object := range []client.Object{template, machineClass, credentials} {
			Expect(k8sClient.Create(suiteCtx, object)).To(Succeed())
		}

		Expect(k8sClient.Delete(suiteCtx, ng)).To(Succeed())
		Eventually(func(g Gomega) {
			fresh := &deckhousev1.NodeGroup{}
			g.Expect(k8sClient.Get(suiteCtx, types.NamespacedName{Name: name}, fresh)).To(Succeed())
			g.Expect(fresh.Annotations).To(HaveKeyWithValue(cleanupTemplateGVKAnnotation,
				"infrastructure.cluster.x-k8s.io/v1alpha1/DeckhouseMachineTemplate"))
			g.Expect(fresh.Annotations).To(HaveKeyWithValue(cleanupMachineClassKindAnnotation, "YandexMachineClass"))

			for _, object := range []client.Object{capiMD, mcmMD} {
				g.Expect(k8sClient.Get(suiteCtx, client.ObjectKeyFromObject(object), object)).To(Succeed())
				g.Expect(object.GetDeletionTimestamp().IsZero()).To(BeFalse())
			}

			g.Expect(k8sClient.Get(suiteCtx, client.ObjectKeyFromObject(machineClass), machineClass)).To(Succeed())
			g.Expect(k8sClient.Get(suiteCtx, client.ObjectKeyFromObject(credentials), credentials)).To(Succeed())
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		Eventually(func() bool {
			return apierrors.IsNotFound(k8sClient.Get(suiteCtx, client.ObjectKeyFromObject(template), template))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(BeTrue())

		for _, object := range []client.Object{capiMD, mcmMD} {
			testenv.RemoveFinalizers(suiteCtx, k8sClient, object)
		}

		Eventually(func(g Gomega) {
			err := k8sClient.Get(suiteCtx, types.NamespacedName{Name: name}, &deckhousev1.NodeGroup{})
			g.Expect(apierrors.IsNotFound(err)).To(BeTrue())

			for _, object := range []client.Object{machineClass, credentials} {
				err := k8sClient.Get(suiteCtx, client.ObjectKeyFromObject(object), object)
				g.Expect(apierrors.IsNotFound(err)).To(BeTrue())
			}
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})
})

func cleanupEnvtestCAPIDeployment(name, ngName string) *unstructured.Unstructured {
	md := newUnstructured("cluster.x-k8s.io", "v1beta2", "MachineDeployment")
	md.SetName(name)
	md.SetNamespace(common.MachineNamespace)
	md.SetLabels(map[string]string{ngcommon.MachineDeploymentNodeGroupLabel: ngName})
	md.SetFinalizers([]string{"test.deckhouse.io/hold-deletion"})

	reference := map[string]any{"kind": "DeckhouseMachineTemplate", "name": ngName + "-template"}
	reference["apiGroup"] = "infrastructure.cluster.x-k8s.io"
	Expect(unstructured.SetNestedMap(md.Object, reference, "spec", "template", "spec", "infrastructureRef")).To(Succeed())
	Expect(unstructured.SetNestedField(md.Object, "test", "spec", "clusterName")).To(Succeed())
	Expect(unstructured.SetNestedField(md.Object, "test", "spec", "template", "spec", "clusterName")).To(Succeed())
	Expect(unstructured.SetNestedMap(md.Object, map[string]any{"dataSecretName": name},
		"spec", "template", "spec", "bootstrap")).To(Succeed())
	Expect(unstructured.SetNestedMap(md.Object, map[string]any{"matchLabels": map[string]any{"node-group": ngName}},
		"spec", "selector")).To(Succeed())
	Expect(unstructured.SetNestedMap(md.Object, map[string]any{"node-group": ngName},
		"spec", "template", "metadata", "labels")).To(Succeed())

	return md
}
