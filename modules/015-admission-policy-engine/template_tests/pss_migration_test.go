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
	"os/exec"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"

	. "github.com/deckhouse/deckhouse/testing/helm"
)

var _ = Describe("Module :: admissionPolicyEngine :: PSS migration alerts", func() {
	f := SetupHelmConfig(`{
		"admissionPolicyEngine": {
			"podSecurityStandards": {},
			"internal": {
				"bootstrapped": true,
				"podSecurityStandards": {"enforcementActions": ["deny"]},
				"ratify": {"webhook": {"ca": "test-ca", "crt": "test-crt", "key": "test-key"}},
				"webhook": {"ca": "test-ca", "crt": "test-crt", "key": "test-key"},
				"trackedConstraintResources": [],
				"trackedMutateResources": []
			}
		}
	}`)

	renderAlerts := func(version string) string {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.deckhouseVersion", version)
		f.ValuesSet("global.enabledModules", []string{"operator-prometheus-crd"})
		f.ValuesSet("global.modulesImages", GetModulesImages())
		manifests := map[string]string{}
		f.HelmRender(WithFilteredRenderOutput(manifests, []string{"templates/monitoring.yaml"}))
		Expect(f.RenderError).ShouldNot(HaveOccurred())
		var rendered strings.Builder
		for _, manifest := range manifests {
			rendered.WriteString(manifest)
		}
		return rendered.String()
	}

	It("renders migration rules across versions and gates the dev alert by the build metric", func() {
		for _, version := range []string{"", "dev", "v1.79.0-pr2237+abcdef0", "v1.79.0-main+abcdef0", "v1.78.7", "v1.79.0", "v1.80.0"} {
			alerts := renderAlerts(version)
			Expect(alerts).To(ContainSubstring("D8SystemNamespaceRestrictedMigrationDev"))
			Expect(alerts).To(ContainSubstring(`and on () (max(deckhouse_build_info{version="dev"}) == 1)`))
			Expect(alerts).To(ContainSubstring("D8SystemNamespaceRestrictedModuleUpdateRequired"))
			Expect(alerts).To(ContainSubstring("D8SystemNamespaceRestrictedEOLModuleActionRequired"))
			Expect(alerts).To(ContainSubstring("D8SystemNamespaceRestrictedWorkloadMigrationRequired"))
			Expect(alerts).To(ContainSubstring("D8SystemNamespaceRestrictedMigrationNeedsInvestigation"))
		}
	})

	It("provides remediation guidance for migration alerts", func() {
		alerts := renderAlerts("v1.79.0")
		Expect(alerts).To(ContainSubstring("D8SystemNamespaceRestrictedModuleUpdateRequired"))
		Expect(alerts).To(ContainSubstring("Update each affected module to the latest version available on your update channel."))
		Expect(alerts).To(ContainSubstring("For violations in a built-in module, contact Deckhouse support."))
		Expect(alerts).NotTo(ContainSubstring("Minimum fixed release"))
		Expect(alerts).To(ContainSubstring("D8SystemNamespaceRestrictedWorkloadMigrationRequired"))
		Expect(alerts).To(ContainSubstring(`covered_by_controller!="true"`))
		Expect(alerts).To(ContainSubstring("D8SystemNamespaceRestrictedMigrationNeedsInvestigation"))
		Expect(alerts).To(ContainSubstring(`unless on () (max(deckhouse_build_info{version="dev"}) == 1)`))
	})

	It("keeps a single alert per action when Pods rotate or the number of violations changes", func() {
		promtool, err := exec.LookPath("promtool")
		if err != nil {
			promtool = filepath.Join(moduleDir(), "../../bin/promtool")
			if _, err := os.Stat(promtool); os.IsNotExist(err) {
				Skip("Run make bin/promtool to test PSS migration rules")
			}
		}

		renderAlerts("v1.79.0")
		rule := f.KubernetesResource("PrometheusRule", nsName, "admission-policy-engine-pss-migration")
		Expect(rule.Exists()).To(BeTrue())
		dir, err := os.MkdirTemp("", "pss-migration-*")
		Expect(err).NotTo(HaveOccurred())
		defer os.RemoveAll(dir)
		Expect(os.WriteFile(filepath.Join(dir, "rules.yaml"), []byte(rule.Field("spec").Raw), 0o600)).To(Succeed())
		fixture, err := os.ReadFile("testdata/pss-migration.test.yaml")
		Expect(err).NotTo(HaveOccurred())
		Expect(os.WriteFile(filepath.Join(dir, "test.yaml"), fixture, 0o600)).To(Succeed())

		cmd := exec.Command(promtool, "test", "rules", "test.yaml")
		cmd.Dir = dir
		output, err := cmd.CombinedOutput()
		Expect(err).NotTo(HaveOccurred(), string(output))
	})

	It("routes okmeter violations to the end-of-life alert", func() {
		alerts := renderAlerts("v1.79.0")
		Expect(alerts).To(ContainSubstring("D8SystemNamespaceRestrictedEOLModuleActionRequired"))
		Expect(alerts).To(ContainSubstring(`d8_gatekeeper_exporter_system_pss_violation_owner{owner_type="module",module="okmeter"}`))
		Expect(alerts).To(ContainSubstring(`d8_gatekeeper_exporter_system_pss_violation_owner{owner_type="module",module_origin="external",module!="okmeter"}`))
	})
})
