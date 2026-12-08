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
	structuralschema "k8s.io/apiextensions-apiserver/pkg/apiserver/schema"
	kjson "k8s.io/apimachinery/pkg/util/json"

	"github.com/deckhouse/deckhouse/modules/038-registry/crds/crdschema"
	. "github.com/deckhouse/deckhouse/testing/helm"
)

// The rendered RegistryConfig against the CEL rules of its CRD, which the API server runs on the
// release's apply. A spec they refuse fails the whole release, so the module stops being reconciled,
// and no test of the values notices: the template drops what it renders only when non-empty, and a
// drain serves a spec captured from an earlier configuration with the mode turned back to Managed.
//
// The rows a drain serves are why this is here. A drain that has no upstream to go to yet keeps the
// configured upstream in what it serves, with the storage of the configuration it captured, so the
// spec may name an upstream with no source of images and with or without the cache; and an air-gap
// it captured carries its source. The rows the rules refuse are controls: without them, a validator
// that found no rules would pass everything.
var _ = Describe("Module :: registry :: helm template :: v2 RegistryConfig passes the CRD rules", func() {
	f := SetupHelmConfig(``)

	var schema *structuralschema.Structural

	BeforeEach(func() {
		crd, err := crdschema.Load("../crds/registryconfig.yaml")
		Expect(err).ShouldNot(HaveOccurred())
		schema, err = crdschema.Structural(crd, "v1alpha1")
		Expect(err).ShouldNot(HaveOccurred())
	})

	// renderedSpecErrors renders the module with the given RegistryConfig values and returns what the
	// CRD rules make of the spec rendered from them.
	renderedSpecErrors := func(registryConfig string) []string {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
		f.ValuesSetFromYaml("registry", v2Enabled)
		f.ValuesSetFromYaml("registry.internal.v2.registryConfig", registryConfig)
		f.HelmRender()
		Expect(f.RenderError).ShouldNot(HaveOccurred())

		config := f.KubernetesGlobalResource("RegistryConfig", "registry")
		Expect(config.Exists()).To(BeTrue())

		// Decoded as the API server decodes it, so that integers stay integers for the rules.
		spec := map[string]any{}
		Expect(kjson.Unmarshal([]byte(config.Field("spec").Raw), &spec)).To(Succeed())

		errs, err := crdschema.ValidateSpec(schema, spec)
		Expect(err).ShouldNot(HaveOccurred())

		messages := make([]string, 0, len(errs))
		for _, e := range errs {
			messages = append(messages, e.Error())
		}
		return messages
	}

	const upstream = `
mode: Managed
primary:
  upstream:
    scheme: HTTPS
    host: registry.deckhouse.io
    path: /deckhouse/ee
`

	for _, row := range []struct {
		name           string
		registryConfig string
		accepted       bool
	}{
		{
			name: "an upstream with the cache and no source",
			registryConfig: upstream + `
storage:
  cache: true
  size: 50Gi
`,
			accepted: true,
		},
		{
			name: "an upstream without the cache",
			registryConfig: upstream + `
storage:
  cache: false
`,
			accepted: true,
		},
		{
			name: "air-gap with a source",
			registryConfig: `
mode: Managed
storage:
  cache: true
  size: 50Gi
  source:
    bundleRef: d8-mirror-bundle
    expectedDigests: 459
`,
			accepted: true,
		},
		{
			name: "no upstream and a cache with no source",
			registryConfig: `
mode: Managed
storage:
  cache: true
  size: 50Gi
`,
			accepted: false,
		},
		{
			name: "no upstream and no cache",
			registryConfig: `
mode: Managed
storage:
  cache: false
`,
			accepted: false,
		},
		{
			name: "an upstream without a path",
			registryConfig: `
mode: Managed
primary:
  upstream:
    scheme: HTTPS
    host: registry.deckhouse.io
    path: ""
storage:
  cache: false
`,
			accepted: false,
		},
	} {
		if row.accepted {
			It("accepts "+row.name, func() {
				Expect(renderedSpecErrors(row.registryConfig)).To(BeEmpty())
			})
		} else {
			It("refuses "+row.name, func() {
				Expect(renderedSpecErrors(row.registryConfig)).NotTo(BeEmpty())
			})
		}
	}
})
