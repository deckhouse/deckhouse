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

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"

	. "github.com/deckhouse/deckhouse/testing/helm"
)

// monitoring.yaml renders, through helm_lib, the dashboards of monitoring/grafana-dashboards while the
// prometheus module is enabled, and the alerting rules of monitoring/prometheus-rules into d8-system
// while the PrometheusRule kind is installed, which operator-prometheus-crd stands for.

// deckhouseDashboards are the dashboards of monitoring/grafana-dashboards by the folder they go to.
var deckhouseDashboards = map[string]struct{ file, folder string }{
	"d8-deckhouse-main-deckhouse":                     {"main/deckhouse.json", "Main"},
	"d8-deckhouse-kubernetes-cluster-webhook-handler": {"kubernetes-cluster/webhook-handler.json", "Kubernetes Cluster"},
}

var _ = Describe("Module :: deckhouse :: monitoring ::", func() {
	f := SetupHelmConfig(`{deckhouse: {internal: {currentReleaseImageName: test }}}`)

	render := func(enabledModules string) {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSetFromYaml("global.enabledModules", enabledModules)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("deckhouse", moduleValuesForMasterNode)
		f.HelmRender()
		Expect(f.RenderError).ShouldNot(HaveOccurred())
	}

	// helm_lib takes the rules of the .yaml files as they are and renders the .tpl ones as templates.
	rulesFiles := func() []string {
		files, err := filepath.Glob("../monitoring/prometheus-rules/*.yaml")
		Expect(err).ShouldNot(HaveOccurred())
		templates, err := filepath.Glob("../monitoring/prometheus-rules/*.tpl")
		Expect(err).ShouldNot(HaveOccurred())
		files = append(files, templates...)
		Expect(files).ToNot(BeEmpty())
		return files
	}

	ruleName := func(file string) string {
		return "deckhouse-" + strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))
	}

	// annotations joins the summaries and descriptions of the alerts of a PrometheusRule.
	annotations := func(name string) string {
		rule := f.KubernetesResource("PrometheusRule", "d8-system", name)
		Expect(rule.Exists()).To(BeTrue(), "the %s rules should be rendered", name)

		var texts []string
		for _, group := range rule.Field("spec.groups").Array() {
			for _, alert := range group.Get("rules").Array() {
				texts = append(texts, alert.Get("annotations.summary").String(), alert.Get("annotations.description").String())
			}
		}
		return strings.Join(texts, "\n")
	}

	It("renders every dashboard of the module into its folder while prometheus is enabled", func() {
		render(`["prometheus"]`)

		files, err := filepath.Glob("../monitoring/grafana-dashboards/*/*.json")
		Expect(err).ShouldNot(HaveOccurred())
		Expect(files).To(HaveLen(len(deckhouseDashboards)), "every dashboard of the module should be listed here")

		for name, source := range deckhouseDashboards {
			dashboard := f.KubernetesGlobalResource("GrafanaDashboardDefinition", name)
			Expect(dashboard.Exists()).To(BeTrue(), "the %s dashboard should be rendered", name)
			Expect(dashboard.Field("spec.folder").String()).To(Equal(source.folder), name)

			definition, err := os.ReadFile(filepath.Join("../monitoring/grafana-dashboards", source.file))
			Expect(err).ShouldNot(HaveOccurred())
			Expect(dashboard.Field("spec.definition").String()).To(MatchJSON(definition), name)
		}
	})

	It("renders no dashboards while prometheus is disabled", func() {
		render(`["operator-prometheus-crd"]`)

		for name := range deckhouseDashboards {
			Expect(f.KubernetesGlobalResource("GrafanaDashboardDefinition", name).Exists()).To(BeFalse(), name)
		}
	})

	It("renders the alerting rules of every file into d8-system while the PrometheusRule kind is installed", func() {
		render(`["operator-prometheus-crd"]`)

		for _, file := range rulesFiles() {
			name := ruleName(file)
			rule := f.KubernetesResource("PrometheusRule", "d8-system", name)
			Expect(rule.Exists()).To(BeTrue(), "the rules of %s should be rendered as %s", file, name)
			Expect(rule.Field("spec.groups").Array()).ToNot(BeEmpty(), name)
		}
	})

	It("renders no alerting rules while the PrometheusRule kind is not installed", func() {
		render(`["prometheus", "operator-prometheus"]`)

		for _, file := range rulesFiles() {
			name := ruleName(file)
			Expect(f.KubernetesResource("PrometheusRule", "d8-system", name).Exists()).To(BeFalse(), name)
		}
	})

	// With Module v2 the user changes the module settings in the Module, and a migrated module is looked for
	// in the deckhouse-modules PackageRepository, so the instructions of the alerts follow the mode.
	It("gives the instructions of the alerts for the Module v2 mode", func() {
		render(`["operator-prometheus-crd"]`)
		withoutModuleV2 := annotations("deckhouse-deckhouse") + annotations("deckhouse-cni-checks")

		f.ValuesSet("global.moduleV2Enabled", true)
		f.HelmRender()
		Expect(f.RenderError).ShouldNot(HaveOccurred())
		withModuleV2 := annotations("deckhouse-deckhouse") + annotations("deckhouse-cni-checks")

		Expect(withoutModuleV2).To(ContainSubstring("d8 k patch moduleconfig {{ $labels.module }} --type merge"))
		Expect(withoutModuleV2).To(ContainSubstring("d8 k patch moduleconfig deckhouse --type json"))
		Expect(withoutModuleV2).To(ContainSubstring("d8 k patch moduleconfig <CNI_MODULE_NAME>"))
		Expect(withoutModuleV2).To(ContainSubstring("was not found in any ModuleSource registry"))
		Expect(withoutModuleV2).ToNot(ContainSubstring("deckhouse-modules"))

		Expect(withModuleV2).To(ContainSubstring("d8 k patch module {{ $labels.module }} --type merge"))
		Expect(withModuleV2).To(ContainSubstring("d8 k patch module deckhouse --type json"))
		Expect(withModuleV2).To(ContainSubstring("d8 k patch module <CNI_MODULE_NAME>"))
		Expect(withModuleV2).To(ContainSubstring("packages.deckhouse.io/package={{ $labels.module }}"))
		Expect(withModuleV2).ToNot(ContainSubstring("ModuleSource registry"))
	})
})
