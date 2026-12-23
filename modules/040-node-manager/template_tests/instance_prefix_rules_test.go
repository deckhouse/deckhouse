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

package template_tests

import (
	"maps"
	"path/filepath"
	"slices"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"

	. "github.com/deckhouse/deckhouse/testing/helm"
)

const instancePrefixRuleName = "node-manager-instance-prefix"

// The EE build replaces templates/monitoring.yaml of the module with its own copy
// (tools/build_includes/modules-with-exclude-EE.yaml), and the template tests only ever render
// the CE chart, so a rule file listed in one copy and forgotten in the other goes unnoticed.
var _ = Describe("Module :: node-manager :: helm template :: instancePrefix alert", func() {
	f := SetupHelmConfig(``)

	BeforeEach(func() {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("global.enabledModules", `["vertical-pod-autoscaler", "operator-prometheus", "vertical-pod-autoscaler-crd", "operator-prometheus-crd"]`)
		// No cloud NodeGroups: the rule does not depend on cluster-autoscaler being deployed.
		f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerValues)
		setBashibleAPIServerTLSValues(f)
		f.HelmRender()
		Expect(f.RenderError).ShouldNot(HaveOccurred())
	})

	It("renders the PrometheusRule without cluster-autoscaler", func() {
		rule := f.KubernetesResource("PrometheusRule", "d8-cloud-instance-manager", instancePrefixRuleName)
		Expect(rule.Exists()).To(BeTrue())
		Expect(f.KubernetesResource("PrometheusRule", "d8-cloud-instance-manager", "node-manager-cluster-autoscaler").Exists()).To(BeFalse())

		Expect(rule.Field("spec.groups.0.rules.0.alert").String()).To(Equal("NodeManagerInstancePrefixMismatch"))
		Expect(rule.Field("spec.groups.0.rules.0.expr").String()).To(ContainSubstring("d8_node_manager_instance_prefix_mismatch"))
		// The parameter is deprecated and ignored: the alert only asks to remove it, like the
		// alerts on other deprecated parameters.
		Expect(rule.Field("spec.groups.0.rules.0.labels.severity_level").String()).To(Equal("9"))
	})

	It("renders the same PrometheusRules from the EE copy of templates/monitoring.yaml", func() {
		modulePath, err := filepath.Abs("..")
		Expect(err).ShouldNot(HaveOccurred())
		values := f.ValuesGet("@this").String()

		ce := renderPrometheusRules(modulePath, values, "")
		ee := renderPrometheusRules(modulePath, values,
			filepath.Join(modulePath, "..", "..", "ee", "modules", "040-node-manager", "templates", "monitoring.yaml"))

		Expect(ce).To(HaveKey(instancePrefixRuleName))
		Expect(slices.Sorted(maps.Keys(ee))).To(Equal(slices.Sorted(maps.Keys(ce))))
		Expect(ee).To(Equal(ce))
	})
})
