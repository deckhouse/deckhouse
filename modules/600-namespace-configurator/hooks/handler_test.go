/*
Copyright 2021 Flant JSC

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
	"testing"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	"github.com/tidwall/gjson"

	. "github.com/deckhouse/deckhouse/testing/hooks"
)

var _ = Describe("Modules :: namespace-configurator :: hooks :: handler ::", func() {
	f := HookExecutionConfigInit(`{"namespaceConfigurator":{}}`, `{}`)

	Context("Empty config", func() {
		BeforeEach(func() {
			f.KubeStateSet(`
---
apiVersion: v1
kind: Namespace
metadata:
  name: test1
---
apiVersion: v1
kind: Namespace
metadata:
  name: test2
  labels:
    extended-monitoring.deckhouse.io/enabled: "true"
`)
			f.BindingContexts.Set(f.GenerateBeforeHelmContext())
			f.RunHook()
		})

		It("Expected patch", func() {
			ns := f.KubernetesResource("Namespace", "", "test1")
			Expect(ns.Field(`metadata.labels.extended-monitoring\.deckhouse\.io/enabled`).Exists()).To(BeFalse())
			ns = f.KubernetesResource("Namespace", "", "test2")
			Expect(ns.Field(`metadata.labels.extended-monitoring\.deckhouse\.io/enabled`).Exists()).To(BeTrue())
		})

		Context("Adding new config", func() {
			BeforeEach(func() {
				f.ValuesSetFromYaml("namespaceConfigurator", []byte(`
---
configurations:
  - labels:
      extended-monitoring.deckhouse.io/enabled: "true"
    includeNames: ["test1"]
`))
				f.BindingContexts.Set(f.GenerateBeforeHelmContext())
				f.RunHook()
			})
			It("Expected patch", func() {
				ns := f.KubernetesResource("Namespace", "", "test1")
				Expect(ns.Field(`metadata.labels.extended-monitoring\.deckhouse\.io/enabled`).Exists()).To(BeTrue())
				ns = f.KubernetesResource("Namespace", "", "test2")
				Expect(ns.Field(`metadata.labels.extended-monitoring\.deckhouse\.io/enabled`).Exists()).To(BeTrue())
			})

		})
	})
	Context("Patch cases", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("namespaceConfigurator", []byte(`
---
configurations:
  - annotations: {"some":null}
    labels: {"foo":"bar","bee":null}
    includeNames: ["test1", "test2", "test3", "test4", "test6"]
    excludeNames: ["test2"]
  - labels: {"qqq":"zzz"}
    includeNames: ["my*"]
`))
			f.BindingContexts.Set(f.KubeStateSet(`
---
apiVersion: v1
kind: Namespace
metadata:
  annotations:
    some: val
  name: test1
---
apiVersion: v1
kind: Namespace
metadata:
  name: test2
  annotations:
    some: val
  labels:
    foo: bar
---
apiVersion: v1
kind: Namespace
metadata:
  name: test3
  labels:
    foo: baz
---
apiVersion: v1
kind: Namespace
metadata:
  name: test4
---
apiVersion: v1
kind: Namespace
metadata:
  name: test5
  labels:
    foo: baz
---
apiVersion: v1
kind: Namespace
metadata:
  name: test6
  labels:
    foo: bar
---
apiVersion: v1
kind: Namespace
metadata:
  name: myns
  labels: {}
`))
			f.RunHook()
		})

		It("Expected patch", func() {
			ns := f.KubernetesResource("Namespace", "", "test1")
			Expect(ns.Field(`metadata.annotations.some`).Exists()).To(BeFalse())

			ns = f.KubernetesResource("Namespace", "", "test1")
			Expect(ns.Field(`metadata.labels.foo`).Exists()).To(BeTrue())
			Expect(ns.Field("metadata.labels.foo").String()).To(Equal(`bar`))
			Expect(ns.Field(`metadata.labels.bee`).Exists()).To(BeFalse())
			Expect(ns.Field(`metadata.labels.qqq`).Exists()).To(BeFalse())

			ns = f.KubernetesResource("Namespace", "", "test3")
			Expect(ns.Field(`metadata.labels.foo`).Exists()).To(BeTrue())
			Expect(ns.Field("metadata.labels.foo").String()).To(Equal(`bar`))
			Expect(ns.Field(`metadata.labels.bee`).Exists()).To(BeFalse())
			Expect(ns.Field(`metadata.labels.qqq`).Exists()).To(BeFalse())

			ns = f.KubernetesResource("Namespace", "", "test4")
			Expect(ns.Field(`metadata.labels.foo`).Exists()).To(BeTrue())
			Expect(ns.Field("metadata.labels.foo").String()).To(Equal(`bar`))
			Expect(ns.Field(`metadata.labels.bee`).Exists()).To(BeFalse())
			Expect(ns.Field(`metadata.labels.qqq`).Exists()).To(BeFalse())

			ns = f.KubernetesResource("Namespace", "", "test2")
			Expect(ns.Field(`metadata.labels.foo`).Exists()).To(BeTrue())
			Expect(ns.Field("metadata.labels.foo").String()).To(Equal(`bar`))
			Expect(ns.Field(`metadata.labels.bee`).Exists()).To(BeFalse())
			Expect(ns.Field(`metadata.labels.qqq`).Exists()).To(BeFalse())

			ns = f.KubernetesResource("Namespace", "", "test5")
			Expect(ns.Field(`metadata.labels.foo`).Exists()).To(BeTrue())
			Expect(ns.Field("metadata.labels.foo").String()).To(Equal(`baz`))
			Expect(ns.Field(`metadata.labels.bee`).Exists()).To(BeFalse())
			Expect(ns.Field(`metadata.labels.qqq`).Exists()).To(BeFalse())

			ns = f.KubernetesResource("Namespace", "", "test6")
			Expect(ns.Field(`metadata.labels.foo`).Exists()).To(BeTrue())
			Expect(ns.Field("metadata.labels.foo").String()).To(Equal(`bar`))
			Expect(ns.Field(`metadata.labels.bee`).Exists()).To(BeFalse())
			Expect(ns.Field(`metadata.labels.qqq`).Exists()).To(BeFalse())

			ns = f.KubernetesResource("Namespace", "", "myns")
			Expect(ns.Field(`metadata.labels.foo`).Exists()).To(BeFalse())
			Expect(ns.Field(`metadata.labels.bee`).Exists()).To(BeFalse())
			Expect(ns.Field(`metadata.labels.qqq`).String()).To(Equal(`zzz`))
		})
	})

	Context("Pattern matching", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("namespaceConfigurator", []byte(`
---
configurations:
  - labels:
      extended-monitoring.deckhouse.io/enabled: "true"
    includeNames: ["prod-.*","infra-.*"]
    excludeNames: ["infra-test"]
`))
			f.BindingContexts.Set(f.KubeStateSet(`
---
apiVersion: v1
kind: Namespace
metadata:
  name: foo
---
apiVersion: v1
kind: Namespace
metadata:
  name: prod-ns1
---
apiVersion: v1
kind: Namespace
metadata:
  name: infra-ns1
---
apiVersion: v1
kind: Namespace
metadata:
  name: infra-test
---
apiVersion: v1
kind: Namespace
metadata:
  name: infra-test2
  labels:
    extended-monitoring.deckhouse.io/enabled: "true"
---
apiVersion: v1
kind: Namespace
metadata:
  name: infra-test3
  labels:
    heritage: upmeter
---
apiVersion: v1
kind: Namespace
metadata:
  name: prod-ns2
  labels:
    extended-monitoring.deckhouse.io/enabled: "true"
`))
			f.RunHook()
		})

		It("Expected patch", func() {
			ns := f.KubernetesResource("Namespace", "", "prod-ns1")
			Expect(ns.Field(`metadata.labels.extended-monitoring\.deckhouse\.io/enabled`).Exists()).To(BeTrue())
			ns = f.KubernetesResource("Namespace", "", "infra-ns1")
			Expect(ns.Field(`metadata.labels.extended-monitoring\.deckhouse\.io/enabled`).Exists()).To(BeTrue())

			ns = f.KubernetesResource("Namespace", "", "foo")
			Expect(ns.Field(`metadata.labels.extended-monitoring\.deckhouse\.io/enabled`).Exists()).To(BeFalse())
			ns = f.KubernetesResource("Namespace", "", "infra-test")
			Expect(ns.Field(`metadata.labels.extended-monitoring\.deckhouse\.io/enabled`).Exists()).To(BeFalse())
			ns = f.KubernetesResource("Namespace", "", "infra-test2")
			Expect(ns.Field(`metadata.labels.extended-monitoring\.deckhouse\.io/enabled`).Exists()).To(BeTrue())
			ns = f.KubernetesResource("Namespace", "", "prod-ns2")
			Expect(ns.Field(`metadata.labels.extended-monitoring\.deckhouse\.io/enabled`).Exists()).To(BeTrue())
			ns = f.KubernetesResource("Namespace", "", "infra-test3")
			Expect(ns.Field(`metadata.labels.extended-monitoring\.deckhouse\.io/enabled`).Exists()).To(BeFalse())
		})
	})
	Context("Namespace ownership", func() {
		BeforeEach(func() {
			f.ValuesSet("global.enabledModules", []string{"namespace-configurator", "multitenancy-manager"})
			f.ValuesSetFromYaml("namespaceConfigurator", []byte(`
---
configurations:
  - labels:
      test-label: "test-value"
    includeNames: [".*"]
`))
			f.BindingContexts.Set(f.KubeStateSet(`
---
apiVersion: v1
kind: Namespace
metadata:
  name: default
---
apiVersion: v1
kind: Namespace
metadata:
  name: other-ns
  labels:
    heritage: other
---
apiVersion: v1
kind: Namespace
metadata:
  name: deckhouse-ns
  labels:
    heritage: deckhouse
---
apiVersion: v1
kind: Namespace
metadata:
  name: multi-ns
  labels:
    heritage: multitenancy-manager
---
apiVersion: v1
kind: Namespace
metadata:
  name: upmeter-ns
  labels:
    heritage: upmeter
`))
			f.RunHook()
		})

		It("configures ordinary namespaces and skips namespaces managed by enabled modules", func() {
			ns := f.KubernetesResource("Namespace", "", "default")
			Expect(ns.Field(`metadata.labels.test-label`).String()).To(Equal("test-value"))

			ns = f.KubernetesResource("Namespace", "", "other-ns")
			Expect(ns.Field(`metadata.labels.test-label`).String()).To(Equal("test-value"))

			ns = f.KubernetesResource("Namespace", "", "deckhouse-ns")
			Expect(ns.Field(`metadata.labels.test-label`).Exists()).To(BeFalse())

			ns = f.KubernetesResource("Namespace", "", "multi-ns")
			Expect(ns.Field(`metadata.labels.test-label`).Exists()).To(BeFalse())

			ns = f.KubernetesResource("Namespace", "", "upmeter-ns")
			Expect(ns.Field(`metadata.labels.test-label`).Exists()).To(BeFalse())
		})
	})

	Context("An existing project namespace", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("namespaceConfigurator", []byte(`
configurations:
  - includeNames: ["^tenant$"]
    labels:
      team: new
    annotations:
      owner: new
`))
			f.KubeStateSet(`
apiVersion: v1
kind: Namespace
metadata:
  name: tenant
  labels:
    heritage: multitenancy-manager
    projects.deckhouse.io/project: tenant
    projects.deckhouse.io/adopted: "true"
    projects.deckhouse.io/managed-through-namespace: "true"
    team: old
  annotations:
    owner: old
`)
		})

		runBeforeHelm := func() {
			f.BindingContexts.Set(f.GenerateBeforeHelmContext())
			f.RunHook()
			Expect(f).To(ExecuteSuccessfully())
		}

		expectMetadata := func(value string) {
			ns := f.KubernetesResource("Namespace", "", "tenant")
			Expect(ns.Field("metadata.labels.team").String()).To(Equal(value))
			Expect(ns.Field("metadata.annotations.owner").String()).To(Equal(value))
			Expect(ns.Field("metadata.labels.heritage").String()).To(Equal("multitenancy-manager"))
			Expect(ns.Field(`metadata.labels.projects\.deckhouse\.io/project`).String()).To(Equal("tenant"))
			Expect(ns.Field(`metadata.labels.projects\.deckhouse\.io/adopted`).String()).To(Equal("true"))
			Expect(ns.Field(`metadata.labels.projects\.deckhouse\.io/managed-through-namespace`).String()).To(Equal("true"))
		}

		It("applies configuration only while multitenancy-manager is disabled", func() {
			f.ValuesSet("global.enabledModules", []string{"namespace-configurator", "multitenancy-manager"})
			runBeforeHelm()
			expectMetadata("old")

			f.ValuesSet("global.enabledModules", []string{"namespace-configurator"})
			runBeforeHelm()
			expectMetadata("new")

			// Sync the snapshot with the hook's own patch before checking for redundant writes.
			f.KubeStateSet(f.KubernetesResource("Namespace", "", "tenant").ToYaml())
			runBeforeHelm()
			Expect(f.PatchCollector.Operations()).To(BeEmpty())

			f.ValuesSet("global.enabledModules", []string{"namespace-configurator", "multitenancy-manager"})
			f.ValuesSet("namespaceConfigurator.configurations.0.labels.team", "changed")
			f.ValuesSet("namespaceConfigurator.configurations.0.annotations.owner", "changed")
			runBeforeHelm()
			expectMetadata("new")
			Expect(f.PatchCollector.Operations()).To(BeEmpty())
		})

		It("respects name filters while multitenancy-manager is disabled", func() {
			f.ValuesSet("global.enabledModules", []string{"namespace-configurator"})
			f.ValuesSet("namespaceConfigurator.configurations.0.excludeNames", []string{"^tenant$"})
			runBeforeHelm()
			expectMetadata("old")

			f.ValuesSet("namespaceConfigurator.configurations.0.excludeNames", []string{})
			f.ValuesSet("namespaceConfigurator.configurations.0.includeNames", []string{"^other$"})
			runBeforeHelm()
			expectMetadata("old")
		})

		It("leaves the namespace alone when the enabled module list is unavailable", func() {
			runBeforeHelm()
			expectMetadata("old")
		})

		It("skips loading configurations when all namespaces are managed", func() {
			f.ValuesSet("global.enabledModules", []string{"namespace-configurator", "multitenancy-manager"})
			f.ValuesSet("namespaceConfigurator.configurations.0.includeNames", []string{"["})
			runBeforeHelm()
			expectMetadata("old")
		})
	})
})

func TestMultitenancyManagerDisabledWithInvalidModules(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input string
	}{
		{"null list", `null`},
		{"object instead of a list", `{}`},
		{"null module name", `["namespace-configurator", null]`},
		{"numeric module name", `["namespace-configurator", 42]`},
		{"empty module name", `["namespace-configurator", ""]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if multitenancyManagerDisabled(gjson.Parse(tc.input)) {
				t.Errorf("invalid enabledModules %s must not imply that multitenancy-manager is disabled", tc.input)
			}
		})
	}
}
