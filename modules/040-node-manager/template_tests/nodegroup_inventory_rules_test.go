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
	"os"
	"path/filepath"
	"regexp"
	"strings"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"

	. "github.com/deckhouse/deckhouse/testing/helm"
)

const (
	nodeGroupInventoryRuleName = "node-manager-nodegroup-inventory"
	nodeGroupInventoryRuleFile = "monitoring/prometheus-rules/nodegroup-inventory.yaml"
)

// The EE build replaces templates/monitoring.yaml of the module with its own copy
// (tools/build_includes/modules-with-exclude-EE.yaml), and the template tests only ever render
// the CE chart, so a rule file listed in one copy and forgotten in the other goes unnoticed.
var _ = Describe("Module :: node-manager :: helm template :: NodeGroup inventory alert", func() {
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
		rule := f.KubernetesResource("PrometheusRule", "d8-cloud-instance-manager", nodeGroupInventoryRuleName)
		Expect(rule.Exists()).To(BeTrue())
		Expect(f.KubernetesResource("PrometheusRule", "d8-cloud-instance-manager", "node-manager-cluster-autoscaler").Exists()).To(BeFalse())

		Expect(rule.Field("spec.groups.0.rules.0.alert").String()).To(Equal("NodeGroupInventoryMissing"))
		Expect(rule.Field("spec.groups.0.rules.0.expr").String()).To(ContainSubstring("max by (node_group) (d8_node_manager_nodegroup_inventory_missing) > 0"))
		Expect(rule.Field("spec.groups.0.rules.0.for").String()).To(Equal("5m"))
		Expect(rule.Field("spec.groups.0.rules.0.labels.severity_level").String()).To(Equal("5"))

		// The description explains the update window, not a release requirement: the update is not
		// held back, the alert catches a window that lasts longer than the node-controller rollout.
		description := rule.Field("spec.groups.0.rules.0.annotations.description").String()
		Expect(description).To(ContainSubstring("Other configured MCM groups can still scale."))
		Expect(description).To(ContainSubstring("Deckhouse deploys `cluster-autoscaler-mcm` only when"))
		Expect(description).To(ContainSubstring("CAPI discovery continues"))
		Expect(description).To(ContainSubstring("rollout status deployment/node-controller"))
		Expect(description).NotTo(ContainSubstring("requirement"))
	})

	It("is listed in the EE copy of templates/monitoring.yaml too", func() {
		modulePath, err := filepath.Abs("..")
		Expect(err).ShouldNot(HaveOccurred())

		ce := prometheusRuleFiles(filepath.Join(modulePath, "templates", "monitoring.yaml"))
		ee := prometheusRuleFiles(filepath.Join(modulePath, "..", "..", "ee", "modules", "040-node-manager", "templates", "monitoring.yaml"))

		Expect(ce).To(ContainElement(nodeGroupInventoryRuleFile))
		Expect(ee).To(Equal(ce))
	})
})

// prometheusRuleFiles returns the rule files a copy of templates/monitoring.yaml names, in order:
// the $prometheusRules list and every append to it.
func prometheusRuleFiles(monitoringTemplate string) []string {
	data, err := os.ReadFile(monitoringTemplate)
	Expect(err).ShouldNot(HaveOccurred())

	quoted := regexp.MustCompile(`"monitoring/prometheus-rules/[^"]+"`).FindAllString(string(data), -1)
	files := make([]string, 0, len(quoted))
	for _, file := range quoted {
		files = append(files, strings.Trim(file, `"`))
	}
	return files
}
