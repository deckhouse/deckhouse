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
	. "github.com/onsi/ginkgo"
	. "github.com/onsi/ginkgo/extensions/table"
	. "github.com/onsi/gomega"

	. "github.com/deckhouse/deckhouse/testing/helm"
)

var _ = Describe("Module :: node-manager :: helm template :: Engine upgrade alert", func() {
	f := SetupHelmConfig(``)

	DescribeTable("renders the alert only with the PrometheusRule CRD enabled", func(enabled bool) {
		modules := []string{"vertical-pod-autoscaler"}
		if enabled {
			modules = append(modules, "operator-prometheus-crd")
		}

		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.enabledModules", modules)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("nodeManager", nodeManagerConfigValues+nodeManagerValues)
		f.ApplyOpenAPIDefaults()
		setBashibleAPIServerTLSValues(f)
		f.HelmRender()
		Expect(f.RenderError).NotTo(HaveOccurred())

		rule := f.KubernetesResource("PrometheusRule", "d8-cloud-instance-manager", "node-manager-engine-upgrade")
		Expect(rule.Exists()).To(Equal(enabled))

		if !enabled {
			return
		}

		Expect(rule.Field("spec.groups.0.name").String()).To(Equal("d8.engine-upgrade"))

		alert := "spec.groups.0.rules.0."
		Expect(rule.Field(alert + "alert").String()).To(Equal("DeckhouseEngineUpgradeAvailable"))
		Expect(rule.Field(alert + "expr").String()).To(Equal(`count by (target_version) (max by (node, target_version) (d8_node_engine_upgrade_available == 1)) > 0`))
		Expect(rule.Field(alert + "for").String()).To(Equal("15m"))
		Expect(rule.Field(alert + "labels.tier").String()).To(Equal("cluster"))
		Expect(rule.Field(alert + "labels.severity_level").String()).To(Equal("9"))
		Expect(rule.Field(alert + "annotations.plk_markup_format").String()).To(Equal("markdown"))
		Expect(rule.Field(alert + "annotations.plk_protocol_version").String()).To(Equal("1"))
		Expect(rule.Field(alert + "annotations.summary").String()).To(Equal(`{{ $value }} Deckhouse Engine node(s) can be upgraded to {{ $labels.target_version }}.`))
		description := rule.Field(alert + "annotations.description").String()
		Expect(description).To(ContainSubstring("d8 k get nodeconfig -o custom-columns="))
		Expect(description).To(ContainSubstring("type: UpgradeEngine"))
		Expect(description).To(ContainSubstring("d8 k get ngop engine-upgrade-workers -w"))
	},
		Entry("enabled", true),
		Entry("disabled", false),
	)
})
