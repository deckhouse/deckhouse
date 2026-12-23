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
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	deckhousev1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
	"github.com/deckhouse/node-controller/internal/cloudprovider"
	"github.com/deckhouse/node-controller/internal/clusterautoscaler/capacity"
	autoscalermcm "github.com/deckhouse/node-controller/internal/clusterautoscaler/mcm"
	"github.com/deckhouse/node-controller/internal/common"
	ngcommon "github.com/deckhouse/node-controller/internal/controller/nodegroup/common"
	"github.com/deckhouse/node-controller/internal/testenv"
)

// Mechanism 2 of the contract for MCM, the counterpart of the CAPI spec in envtest_md_test.go: what
// reaches the API server is what clusterautoscaler/mcm.Annotations returns. The mcm provider reads
// the template node of a group that scales from zero only, so node-controller hands the package a
// capacity for such a group alone, and a group with nodes must carry none of the keys.
var _ = Describe("MCM MachineDeployment autoscaler annotations", func() {
	const zone = "zone-a"

	BeforeEach(serveMCM)

	It("applies to the MachineDeployment exactly what clusterautoscaler/mcm.Annotations returns", func() {
		catalog, err := cloudprovider.GetCatalog(suiteCtx, k8sClient)
		Expect(err).NotTo(HaveOccurred())
		region := catalog.Default().Region
		Expect(region).NotTo(BeEmpty(), "the suite's registration publishes a region")

		for _, bounds := range []struct{ min, max int32 }{{0, 2}, {1, 3}} {
			name := testenv.UniqueName(fmt.Sprintf("mcm-contract-%d", bounds.min))

			ic := &unstructured.Unstructured{}
			ic.SetAPIVersion("deckhouse.io/v1alpha1")
			ic.SetKind("DVPInstanceClass")
			ic.SetName(name)
			Expect(unstructured.SetNestedMap(ic.Object, map[string]interface{}{
				"cpu":    map[string]interface{}{"cores": int64(2), "coreFraction": "100%"},
				"memory": map[string]interface{}{"size": "4Gi"},
			}, "spec", "virtualMachine")).To(Succeed())
			Expect(k8sClient.Create(suiteCtx, ic)).To(Succeed())
			DeferCleanup(func() { _ = k8sClient.Delete(suiteCtx, ic) })

			ng := &deckhousev1.NodeGroup{}
			ng.Name = name
			ng.Annotations = map[string]string{"node.deckhouse.io/use-mcm": "true"}
			ng.Spec.NodeType = deckhousev1.NodeTypeCloudEphemeral
			ng.Spec.CloudInstances = &deckhousev1.CloudInstancesSpec{
				ClassReference: deckhousev1.ClassReference{Kind: "DVPInstanceClass", Name: ic.GetName()},
				MinPerZone:     bounds.min,
				MaxPerZone:     bounds.max,
				Zones:          []string{zone},
			}
			Expect(k8sClient.Create(suiteCtx, ng)).To(Succeed())
			DeferCleanup(func() { _ = k8sClient.Delete(suiteCtx, ng) })

			// The capacity of the class as the package computes it: 2 cores, 4Gi.
			classCapacity, err := capacity.CalculateNodeTemplateCapacity(ic.GetKind(), ic.Object["spec"], nil)
			Expect(err).NotTo(HaveOccurred())
			Expect(classCapacity).NotTo(BeNil())
			// Every key the package writes for this zone, and what node-controller hands it for the
			// group: the capacity when the group scales from zero, nothing otherwise.
			keys := autoscalermcm.Annotations(zone, region, classCapacity)
			var groupCapacity *capacity.InstanceType
			if bounds.min == 0 {
				groupCapacity = classCapacity
			}
			want := autoscalermcm.Annotations(zone, region, groupCapacity)
			if bounds.min == 0 {
				Expect(want).To(HaveLen(5), "scale from zero, region, zone, cpu and memory")
			} else {
				Expect(want).To(BeEmpty())
			}

			matchers := make([]gomegatypes.GomegaMatcher, 0, len(keys))
			for key := range keys {
				if value, ok := want[key]; ok {
					matchers = append(matchers, HaveKeyWithValue(key, value))
				} else {
					matchers = append(matchers, Not(HaveKey(key)))
				}
			}
			Eventually(func(g Gomega) map[string]string {
				mdList := &unstructured.UnstructuredList{}
				mdList.SetGroupVersionKind(ngcommon.MCMMachineDeploymentGVK.GroupVersion().WithKind("MachineDeploymentList"))
				g.Expect(k8sClient.List(suiteCtx, mdList, client.InNamespace(common.MachineNamespace),
					client.MatchingLabels{ngcommon.MachineDeploymentNodeGroupLabel: ng.Name})).To(Succeed())
				g.Expect(mdList.Items).To(HaveLen(1))
				return mdList.Items[0].GetAnnotations()
			}, 20*time.Second, 250*time.Millisecond).Should(SatisfyAll(matchers...), "NodeGroup %s", ng.Name)
		}
	})
})
