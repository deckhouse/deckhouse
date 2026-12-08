/*
Copyright 2025 Flant JSC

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

package hooks

import (
	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"

	. "github.com/deckhouse/deckhouse/testing/hooks"
)

var _ = Describe("Modules :: deckhouse :: hooks :: check_deckhouse_edition ::", func() {
	f := HookExecutionConfigInit(`{
        "global": {
          "modulesImages": {
			"registry": {
			}
		  }
        }
}`, `{}`)

	editionNotFound := func() float64 {
		for _, m := range f.MetricsCollector.CollectedMetrics() {
			if m.Name == "d8_edition_not_found" {
				return *m.Value
			}
		}
		Fail("the d8_edition_not_found metric is not set")
		return 0
	}

	Context("No edition anywhere", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.GenerateBeforeHelmContext())
			f.RunHook()
		})

		It("Executes correctly", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(editionNotFound()).To(Equal(1.0))
		})
	})

	// The setting comes into the values from the deckhouse ModuleConfig, or from the deckhouse Module with
	// Module v2, so the hook reads it the same way in both modes.
	Context("Edition in the license settings", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.GenerateBeforeHelmContext())
			f.ValuesSet("deckhouse.license.edition", "CE")
			f.RunHook()
			f.ValuesDelete("deckhouse.license")
		})

		It("Metrics must be set", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(editionNotFound()).To(Equal(0.0))
		})
	})

	Context("Unknown edition in the license settings", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.GenerateBeforeHelmContext())
			f.ValuesSet("deckhouse.license.edition", "XE")
			f.RunHook()
			f.ValuesDelete("deckhouse.license")
		})

		It("Metrics must be set", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(editionNotFound()).To(Equal(1.0))
		})
	})

	Context("Edition in global value ", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.GenerateBeforeHelmContext())
			f.ValuesSet("global.deckhouseEdition", "CE")
			f.RunHook()
			f.ValuesDelete("global.deckhouseEdition")
		})

		It("Metrics must be set", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(editionNotFound()).To(Equal(0.0))
		})
	})

	Context("Edition in registry path", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.GenerateBeforeHelmContext())
			f.ValuesSet("global.modulesImages.registry.address", "registry.deckhouse.io")
			f.ValuesSet("global.modulesImages.registry.path", "/deckhouse/ce")
			f.RunHook()
			f.ValuesDelete("global.modulesImages.registry.address")
			f.ValuesDelete("global.modulesImages.registry.path")
		})

		It("Metrics must be set", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(editionNotFound()).To(Equal(0.0))
		})
	})
})
