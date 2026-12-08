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
	. "github.com/onsi/gomega"

	. "github.com/deckhouse/deckhouse/testing/helm"
)

// The default-cluster-storage-class.deckhouse.io policy refuses the is-default-class annotation on a
// StorageClass and points to the defaultClusterStorageClass setting instead. With Module v2 the user
// changes that setting in the global Module, which the global ModuleConfig only mirrors.

var _ = Describe("Module :: deckhouse :: helm template :: default cluster storage class policy", func() {
	f := SetupHelmConfig(`{deckhouse: {internal: {currentReleaseImageName: test }}}`)

	message := func(moduleV2 bool) string {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("deckhouse", moduleValuesForMasterNode)
		f.ValuesSet("global.moduleV2Enabled", moduleV2)
		f.HelmRender(WithAPIVersions(validatingAdmissionPolicyAPI, validatingAdmissionPolicyBindingAPI))
		Expect(f.RenderError).ShouldNot(HaveOccurred())

		policy := f.KubernetesGlobalResource("ValidatingAdmissionPolicy", "default-cluster-storage-class.deckhouse.io")
		Expect(policy.Exists()).To(BeTrue())
		return policy.Field("spec.validations.0.messageExpression").String()
	}

	It("points to the global ModuleConfig without Module v2", func() {
		Expect(message(false)).To(HaveSuffix("Use `defaultClusterStorageClass` in ModuleConfig `global`'"))
	})

	It("points to the global Module with Module v2", func() {
		Expect(message(true)).To(HaveSuffix("Use `defaultClusterStorageClass` in Module `global`'"))
	})
})
