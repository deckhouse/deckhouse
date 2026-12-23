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
	"strings"

	"github.com/flant/kube-client/manifest/releaseutil"
	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	"helm.sh/helm/v3/pkg/chart/loader"
	"sigs.k8s.io/yaml"

	. "github.com/deckhouse/deckhouse/testing/helm"
	libhelm "github.com/deckhouse/deckhouse/testing/library/helm"
)

const nodeGroupCapacityRuleName = "node-manager-node-group-capacity"

// The metric is published by node-controller; the rule must reach Prometheus from both copies of
// templates/monitoring.yaml. The EE build replaces the module's file with its own
// (tools/build_includes/modules-with-exclude-EE.yaml), and the template tests only ever render the
// CE chart, so a rule file listed in one copy and forgotten in the other goes unnoticed otherwise.
var _ = Describe("Module :: node-manager :: helm template :: NodeGroup capacity alert", func() {
	f := SetupHelmConfig(``)

	BeforeEach(func() {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("global.enabledModules", `["vertical-pod-autoscaler", "operator-prometheus", "vertical-pod-autoscaler-crd", "operator-prometheus-crd"]`)
		f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerValues)
		setBashibleAPIServerTLSValues(f)
		f.HelmRender()
		Expect(f.RenderError).ShouldNot(HaveOccurred())
	})

	// Both cases stop cluster-autoscaler from starting nodes: a group from zero gets no
	// MachineDeployment, and a group with nodes, while none of them is registered, fails every
	// scale-up in the cluster on cluster-autoscaler 1.34 and older.
	It("renders NodeGroupCapacityMissing for a group from zero and for a group with nodes, both at severity 4", func() {
		rule := f.KubernetesResource("PrometheusRule", nodeManagerNamespace, nodeGroupCapacityRuleName)
		Expect(rule.Exists()).To(BeTrue())

		severities := map[string]string{}
		for _, alert := range rule.Field("spec.groups.0.rules").Array() {
			Expect(alert.Get("alert").String()).To(Equal("NodeGroupCapacityMissing"))
			for _, scaleFromZero := range []string{"true", "false"} {
				if strings.Contains(alert.Get("expr").String(), `d8_node_group_capacity_missing{scale_from_zero="`+scaleFromZero+`"}`) {
					severities[scaleFromZero] = alert.Get("labels.severity_level").String()
				}
			}
		}
		Expect(severities).To(Equal(map[string]string{"true": "4", "false": "4"}))
	})

	It("renders the same rule from the EE copy of templates/monitoring.yaml", func() {
		modulePath, err := filepath.Abs("..")
		Expect(err).ShouldNot(HaveOccurred())
		values := f.ValuesGet("@this").String()

		ce := monitoringPrometheusRules(modulePath, values, "")
		ee := monitoringPrometheusRules(modulePath, values,
			filepath.Join(modulePath, "..", "..", "ee", "modules", "040-node-manager", "templates", "monitoring.yaml"))

		Expect(ce).To(HaveKey(nodeGroupCapacityRuleName))
		Expect(ee).To(HaveKeyWithValue(nodeGroupCapacityRuleName, ce[nodeGroupCapacityRuleName]))
	})
})

// monitoringPrometheusRules renders the module chart and returns the specs of the PrometheusRules
// templates/monitoring.yaml renders, by name. A non-empty monitoringTemplate replaces that file
// first, the way an edition build overlays it.
func monitoringPrometheusRules(modulePath, values, monitoringTemplate string) map[string]interface{} {
	const monitoringTemplateName = "templates/monitoring.yaml"

	chart, err := loader.Load(modulePath)
	Expect(err).ShouldNot(HaveOccurred())

	if monitoringTemplate != "" {
		data, err := os.ReadFile(monitoringTemplate)
		Expect(err).ShouldNot(HaveOccurred())

		replaced := false
		for _, template := range chart.Templates {
			if template.Name == monitoringTemplateName {
				template.Data = data
				replaced = true
			}
		}
		Expect(replaced).To(BeTrue(), "the chart has no %s", monitoringTemplateName)
	}

	files, err := libhelm.Renderer{}.RenderChart(chart, values)
	Expect(err).ShouldNot(HaveOccurred())

	rules := map[string]interface{}{}
	for _, manifest := range releaseutil.SplitManifests(files[chart.Name()+"/"+monitoringTemplateName]) {
		var object struct {
			Kind     string `json:"kind"`
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
			Spec interface{} `json:"spec"`
		}
		Expect(yaml.Unmarshal([]byte(manifest), &object)).To(Succeed())
		if object.Kind == "PrometheusRule" {
			rules[object.Metadata.Name] = object.Spec
		}
	}
	return rules
}
