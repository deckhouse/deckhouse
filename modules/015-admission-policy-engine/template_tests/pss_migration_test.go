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

	It("does not render migration alerts in release 1.78", func() {
		for _, version := range []string{"dev", "v1.79.0-pr2235+abcdef0", "v1.78.7"} {
			Expect(renderAlerts(version)).NotTo(ContainSubstring("D8SystemNamespaceRestricted"))
		}
	})
})
