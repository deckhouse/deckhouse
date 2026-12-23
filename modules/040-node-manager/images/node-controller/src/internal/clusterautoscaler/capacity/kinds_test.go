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

package capacity

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/resource"
	"sigs.k8s.io/yaml"
)

// repositoryRoot is the deckhouse repository, relative to this package.
const repositoryRoot = "../../../../../../../.."

// registrationGlobs are where the cloud-provider modules live in every edition.
var registrationGlobs = []string{
	"modules/030-cloud-provider-*/templates/registration.yaml",
	"ee/modules/030-cloud-provider-*/templates/registration.yaml",
	"ee/*/modules/030-cloud-provider-*/templates/registration.yaml",
}

var instanceClassKindLine = regexp.MustCompile(`(?m)^instanceClassKind:\s*\{\{\s*b64enc\s+"([A-Za-z0-9]+)"`)

// testInstanceClassKind belongs to the d8test provider node-controller's own suites run against. It
// has no module and no registration.yaml.
const testInstanceClassKind = "D8TestInstanceClass"

// registeredInstanceClassKinds returns the InstanceClass kind of every cloud-provider module, keyed
// by kind, with the registration.yaml that publishes it.
func registeredInstanceClassKinds(t *testing.T) map[string]string {
	t.Helper()

	kinds := map[string]string{}
	for _, glob := range registrationGlobs {
		files, err := filepath.Glob(filepath.Join(repositoryRoot, glob))
		require.NoError(t, err)
		for _, file := range files {
			content, err := os.ReadFile(file)
			require.NoError(t, err)
			matches := instanceClassKindLine.FindAllSubmatch(content, -1)
			require.Len(t, matches, 1, "%s must publish exactly one instanceClassKind", file)
			kinds[string(matches[0][1])] = file
		}
	}
	// Guards the globs: a repository layout change must not turn this test into a comparison of
	// two empty sets.
	require.GreaterOrEqual(t, len(kinds), 10, "registration.yaml files found: %v", kinds)
	return kinds
}

// capacityCaseKinds returns the case strings of the kind switch in CalculateNodeTemplateCapacity.
func capacityCaseKinds(t *testing.T) []string {
	t.Helper()

	file, err := parser.ParseFile(token.NewFileSet(), "capacity.go", nil, 0)
	require.NoError(t, err)

	var kinds []string
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "CalculateNodeTemplateCapacity" {
			continue
		}
		ast.Inspect(fn.Body, func(node ast.Node) bool {
			clause, ok := node.(*ast.CaseClause)
			if !ok {
				return true
			}
			for _, expr := range clause.List {
				lit, ok := expr.(*ast.BasicLit)
				require.True(t, ok && lit.Kind == token.STRING, "a case of CalculateNodeTemplateCapacity is not a string literal")
				kind, err := strconv.Unquote(lit.Value)
				require.NoError(t, err)
				kinds = append(kinds, kind)
			}
			return true
		})
	}
	require.NotEmpty(t, kinds, "no case found in CalculateNodeTemplateCapacity")
	sort.Strings(kinds)
	return kinds
}

// Every provider's InstanceClass resolves to a template-node capacity. The reference set of kinds is
// what the cloud-provider modules register, not this package: a provider without a case gets a
// capacity only from an explicit spec.capacity, so its groups that scale from zero fail check #3 and
// the others get no template node; a case without a provider is dead code.
func TestAllInstanceClassKindsCovered(t *testing.T) {
	registered := registeredInstanceClassKinds(t)
	// DVP ships separately, so its registration cannot be discovered from this repository.
	registered["DVPInstanceClass"] = "the external cloud-provider-dvp module"
	registered[testInstanceClassKind] = "the d8test provider of the node-controller suites"
	cases := capacityCaseKinds(t)

	for kind, source := range registered {
		assert.Contains(t, cases, kind, "%s registers %s, which CalculateNodeTemplateCapacity has no case for", source, kind)
	}
	for _, kind := range cases {
		_, ok := registered[kind]
		assert.True(t, ok, "CalculateNodeTemplateCapacity has a case for %s, which no cloud provider registers", kind)
	}

	catalog := NewInstanceTypesCatalog([]InstanceType{
		{Name: "t3a.xlarge", CPU: resource.MustParse("4"), Memory: resource.MustParse("8Gi")},
		{Name: "Standard_D4s_v3", CPU: resource.MustParse("4"), Memory: resource.MustParse("8Gi")},
		{Name: "n2d-standard-4", CPU: resource.MustParse("4"), Memory: resource.MustParse("8Gi")},
		{Name: "m1.large", CPU: resource.MustParse("4"), Memory: resource.MustParse("8Gi")},
		{Name: "vcd-4-8", CPU: resource.MustParse("4"), Memory: resource.MustParse("8Gi")},
		{Name: "s7n.xlarge.2", CPU: resource.MustParse("4"), Memory: resource.MustParse("8Gi")},
		{Name: "d8test-4-8", CPU: resource.MustParse("4"), Memory: resource.MustParse("8Gi")},
	})
	// One InstanceClass per case, each resolving to 4 CPU and 8Gi.
	table := []struct {
		kind string
		spec string
	}{
		{"AWSInstanceClass", `{instanceType: t3a.xlarge}`},
		{"AzureInstanceClass", `{machineSize: Standard_D4s_v3}`},
		{"DVPInstanceClass", `{virtualMachine: {cpu: {cores: 4}, memory: {size: 8Gi}}}`},
		{"D8TestInstanceClass", `{type: d8test-4-8}`},
		{"DynamixInstanceClass", `{cores: 4, memory: 8192}`},
		{"GCPInstanceClass", `{machineType: n2d-standard-4}`},
		{"HuaweiCloudInstanceClass", `{flavorName: s7n.xlarge.2}`},
		{"OpenStackInstanceClass", `{flavorName: m1.large}`},
		{"VCDInstanceClass", `{sizingPolicy: vcd-4-8}`},
		{"VsphereInstanceClass", `{numCPUs: 4, memory: 8192}`},
		{"YandexInstanceClass", `{cores: 4, memory: 8192}`},
		{"ZvirtInstanceClass", `{cores: 4, memory: 8192}`},
		// No case: the provider-agnostic spec.capacity.
		{"AcmeCloudInstanceClass", `{capacity: {cpu: 4, memory: 8Gi}}`},
	}

	inTable := map[string]bool{}
	for _, row := range table {
		inTable[row.kind] = true
		t.Run(row.kind, func(t *testing.T) {
			var spec map[string]interface{}
			require.NoError(t, yaml.Unmarshal([]byte(row.spec), &spec))
			got, err := CalculateNodeTemplateCapacity(row.kind, spec, catalog)
			require.NoError(t, err)
			assert.Equal(t, "4", got.CPU.String())
			assert.Equal(t, "8Gi", got.Memory.String())
		})
	}
	for _, kind := range cases {
		assert.True(t, inTable[kind], "case %s has no row in the table", kind)
	}
	assert.NotContains(t, cases, "AcmeCloudInstanceClass", "the spec.capacity row must stay a kind without a case")
}
