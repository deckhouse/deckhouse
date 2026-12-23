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

package scheduling

import (
	"fmt"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/ginkgo/extensions/table"
	. "github.com/onsi/gomega"
	"k8s.io/utils/ptr"

	"github.com/deckhouse/deckhouse/pkg/metrics-storage/operation"
	. "github.com/deckhouse/deckhouse/testing/hooks"
)

var _ = Describe("Modules :: node-manager :: hooks :: instance_prefix_metric ::", func() {
	f := HookExecutionConfigInit(`{"nodeManager":{"internal":{}}}`, `{}`)

	expire := operation.MetricOperation{
		Group:  "d8_node_manager_instance_prefix",
		Action: operation.ActionExpireMetrics,
	}

	mismatch := func(value float64, instancePrefix, clusterPrefix string) operation.MetricOperation {
		return operation.MetricOperation{
			Name:   "d8_node_manager_instance_prefix_mismatch",
			Group:  "d8_node_manager_instance_prefix",
			Action: operation.ActionGaugeSet,
			Value:  ptr.To(value),
			Labels: map[string]string{"instance_prefix": instancePrefix, "cluster_prefix": clusterPrefix},
		}
	}

	It("Reads only values: runs before helm in the module queue and has no bindings", func() {
		config := f.GoHook.GetConfig()
		Expect(config.OnBeforeHelm).NotTo(BeNil())
		Expect(config.Queue).To(Equal("/modules/node-manager"))
		Expect(config.Kubernetes).To(BeEmpty())
		Expect(config.Schedule).To(BeEmpty())
	})

	// globalPrefix and instancePrefix are left unset when empty; cloudPrefix empty means a static cluster.
	DescribeTable("Compares nodeManager.instancePrefix with the prefix node-controller uses",
		func(globalPrefix, cloudPrefix, instancePrefix string, want []operation.MetricOperation) {
			f.ValuesSetFromYaml("global.clusterConfiguration", []byte(clusterConfiguration(cloudPrefix)))
			if globalPrefix != "" {
				f.ValuesSet("global.prefix", globalPrefix)
			}
			if instancePrefix != "" {
				f.ValuesSet("nodeManager.instancePrefix", instancePrefix)
			}

			f.BindingContexts.Set(f.GenerateBeforeHelmContext())
			f.RunHook()

			Expect(f).To(ExecuteSuccessfully())
			Expect(f.MetricsCollector.CollectedMetrics()).To(BeEquivalentTo(want))
		},
		Entry("parameter not set: no series",
			"kube", "kube", "",
			[]operation.MetricOperation{expire}),
		Entry("parameter equals global.prefix: 0",
			"kube", "sandbox", "kube",
			[]operation.MetricOperation{expire, mismatch(0, "kube", "kube")}),
		Entry("parameter differs from global.prefix: 1",
			"kube", "kube", "other",
			[]operation.MetricOperation{expire, mismatch(1, "other", "kube")}),
		Entry("parameter equals cloud.prefix, but global.prefix wins: 1",
			"kube", "sandbox", "sandbox",
			[]operation.MetricOperation{expire, mismatch(1, "sandbox", "kube")}),
		Entry("global.prefix not set, parameter equals cloud.prefix: 0",
			"", "sandbox", "sandbox",
			[]operation.MetricOperation{expire, mismatch(0, "sandbox", "sandbox")}),
		Entry("global.prefix not set, parameter differs from cloud.prefix: 1",
			"", "sandbox", "kube",
			[]operation.MetricOperation{expire, mismatch(1, "kube", "sandbox")}),
		Entry("static cluster without either prefix, parameter set: 1",
			"", "", "kube",
			[]operation.MetricOperation{expire, mismatch(1, "kube", "")}),
	)
})

// clusterConfiguration returns a Cloud ClusterConfiguration with the given cloud.prefix, or a
// Static one without the cloud section when the prefix is empty.
func clusterConfiguration(cloudPrefix string) string {
	clusterType := "clusterType: Static\n"
	if cloudPrefix != "" {
		clusterType = fmt.Sprintf("clusterType: Cloud\ncloud:\n  provider: OpenStack\n  prefix: %s\n", cloudPrefix)
	}

	return `apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
` + clusterType + `clusterDomain: cluster.local
defaultCRI: Containerd
kubernetesVersion: "1.33"
podSubnetCIDR: 10.111.0.0/16
podSubnetNodeCIDRPrefix: "24"
serviceSubnetCIDR: 10.222.0.0/16
`
}
