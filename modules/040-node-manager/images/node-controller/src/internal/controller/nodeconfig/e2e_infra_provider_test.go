// Copyright 2026 Flant JSC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package nodeconfig

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	infrav1alpha1 "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"

	deckhousev1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
	"github.com/deckhouse/node-controller/internal/testenv"
)

// User story: As a cluster operator, I want changing the provider configuration
// source to update existing nodes automatically, so that no node keeps stale network settings.
var _ = Describe("NodeConfig InfraProvider parameter updates", func() {
	BeforeEach(func(ctx SpecContext) {
		clusterDNSAddress, apiServerEndpoints = testenv.EnsureClusterInputs(ctx, k8sClient)
	})

	It("reconciles existing NodeConfigs when configSource changes", func(ctx SpecContext) {
		testenv.EnsureObject(ctx, k8sClient, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "d8-cloud-provider-yandex"}})

		parameters := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: "d8-cloud-provider-yandex-parameters", Namespace: "d8-cloud-provider-yandex"},
			Data:       map[string][]byte{infrav1alpha1.SecretKeyConfigSource: []byte("clusterConfiguration")},
		}
		legacy := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: providerConfigSecretName, Namespace: kubeSystemNS},
			Data: map[string][]byte{providerConfigKey: []byte(
				"kind: YandexClusterConfiguration\nnodeNetworkCIDR: 10.241.32.0/20\n")},
		}
		moduleConfig := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "deckhouse.io/v1alpha1", "kind": "ModuleConfig",
			"metadata": map[string]any{"name": "cloud-provider-yandex"},
			"spec": map[string]any{
				"enabled": true,
				"settings": map[string]any{
					"layout": "WithoutNAT",
					"nodes": map[string]any{"parameters": map[string]any{
						"withoutNAT": map[string]any{"nodeNetworkCIDR": "10.240.0.0/16"},
					}},
				},
			},
		}}
		provider := &infrav1alpha1.InfraProvider{
			ObjectMeta: metav1.ObjectMeta{Name: "yandex"},
			Spec: infrav1alpha1.InfraProviderSpec{
				Configuration: &infrav1alpha1.ConfigurationSpec{
					ClusterConfiguration: &infrav1alpha1.ClusterConfigurationReference{Kind: "YandexClusterConfiguration"},
					ModuleConfig:         &infrav1alpha1.ModuleConfigReference{Name: "cloud-provider-yandex"},
				},
				Cluster: &infrav1alpha1.ClusterSpec{NodeNetwork: infrav1alpha1.FieldSpec{
					Field: "nodeNetworkCIDR", Section: infrav1alpha1.SectionLayout,
				}},
				Machines: infrav1alpha1.MachinesSpec{
					InstanceClass: infrav1alpha1.InstanceClassSpec{Kind: "YandexInstanceClass"},
					ParametersRef: &infrav1alpha1.SecretReference{
						Name: parameters.Name, Namespace: parameters.Namespace,
					},
				},
			},
		}

		for _, object := range []client.Object{parameters, legacy, moduleConfig, provider} {
			Expect(k8sClient.Create(ctx, object)).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, object))).To(Succeed())
			})
		}

		provider.Status.Conditions = []metav1.Condition{{
			Type: infrav1alpha1.ConditionAccepted, Status: metav1.ConditionTrue,
			ObservedGeneration: provider.Generation, Reason: "Valid", LastTransitionTime: metav1.Now(),
		}}
		provider.Status.ObservedParametersRV = parameters.ResourceVersion
		Expect(k8sClient.Status().Update(ctx, provider)).To(Succeed())

		ngName := testenv.UniqueName("config-source")
		testenv.CreateImmutableNodeGroup(ctx, k8sClient, ngName, func(ng *deckhousev1.NodeGroup) {})

		nodeName := testenv.UniqueName("config-source-node")
		createNode(ctx, nodeName, ngName)

		Eventually(func(g Gomega) {
			g.Expect(getNodeConfig(ctx, g, nodeName).Spec.InternalNetworkCIDRs).To(Equal([]string{"10.241.32.0/20"}))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		parameters.Data[infrav1alpha1.SecretKeyConfigSource] = []byte("moduleConfig")
		Expect(k8sClient.Update(ctx, parameters)).To(Succeed())
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(provider), provider)).To(Succeed())
		provider.Status.ObservedParametersRV = parameters.ResourceVersion
		Expect(k8sClient.Status().Update(ctx, provider)).To(Succeed())

		Eventually(func(g Gomega) {
			g.Expect(getNodeConfig(ctx, g, nodeName).Spec.InternalNetworkCIDRs).To(Equal([]string{"10.240.0.0/16"}))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})
})
