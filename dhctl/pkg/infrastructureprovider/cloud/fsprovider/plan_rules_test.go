// Copyright 2026 Flant JSC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package fsprovider

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLoadPlanRules_FileAbsent(t *testing.T) {
	dir := t.TempDir()

	rule, found, err := loadPlanRules(filepath.Join(dir, "terraform_versions.yml"))
	require.NoError(t, err)
	require.Nil(t, rule)
	require.False(t, found)
}

func TestLoadPlanRules_ValidFile(t *testing.T) {
	dir := t.TempDir()
	infraVersionsFile := filepath.Join(dir, "terraform_versions.yml")
	planRulesFile := filepath.Join(dir, "plan_rules.yml")

	require.NoError(t, os.WriteFile(planRulesFile, []byte(`
vmResource:
  type: kubernetes_manifest
  fieldEquals:
    path: manifest.kind
    value: VirtualMachine
`), 0o644))

	rule, found, err := loadPlanRules(infraVersionsFile)
	require.NoError(t, err)
	require.True(t, found)
	require.NotNil(t, rule)
	require.Equal(t, "kubernetes_manifest", rule.Type)
	require.NotNil(t, rule.FieldEquals)
	require.Equal(t, "manifest.kind", rule.FieldEquals.Path)
	require.Equal(t, "VirtualMachine", rule.FieldEquals.Value)
}

func TestLoadPlanRules_MalformedYAML(t *testing.T) {
	dir := t.TempDir()
	infraVersionsFile := filepath.Join(dir, "terraform_versions.yml")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plan_rules.yml"), []byte("not: [valid"), 0o644))

	_, _, err := loadPlanRules(infraVersionsFile)
	require.Error(t, err)
}

// writeBundleVersions lays out a single-provider bundle versions file and
// returns its path, so the plan-rules tests below start from a parsed store.
func writeBundleVersions(t *testing.T) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), versionFile)
	require.NoError(t, os.WriteFile(path, []byte(`
opentofu: 1.12.0
terraform: 0.14.8
kubernetes:
  namespace: hashicorp
  cloudName: DVP
  type: kubernetes
  version: "2.38.0"
  artifact: terraform-provider-kubernetes
  artifactBinary: terraform-provider-kubernetes
  destinationBinary: terraform-provider-kubernetes
  vmResourceType: kubernetes_manifest
  useOpentofu: true
`), 0o644))

	return path
}

func TestAttachBundlePlanRules_ExistingFileRequiresVMResourceAndValue(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content string
	}{
		{name: "missing vmResource", content: "{}\n"},
		{name: "missing fieldEquals value", content: "vmResource:\n  type: dvp_virtualmachine\n  fieldEquals:\n    path: spec\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			filename := filepath.Join(dir, terraformManagerDir, versionFile)
			require.NoError(t, os.MkdirAll(filepath.Dir(filename), 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(filename), planRulesFilename), []byte(tc.content), 0o600))

			providers := settingsStore{"dvp": {
				NamespaceVal:         new("deckhouse"),
				TypeVal:              new("dvp"),
				CloudNameVal:         new("dvp"),
				VersionVal:           new("1.0.0"),
				DestinationBinaryVal: new("terraform-provider-dvp"),
				VMResourceTypeVal:    new("dvp_virtualmachine"),
				UseOpenTofuVal:       new(false),
			}}

			err := attachBundlePlanRules(filename, providers)
			require.Error(t, err)
			require.NotErrorIs(t, err, errPlanRulesMissing, "an existing invalid file is not an absent-file compatibility case")
			require.Contains(t, err.Error(), "vmResource")
		})
	}
}

func TestAttachBundlePlanRules_RequiresPlanRules(t *testing.T) {
	versions := writeBundleVersions(t)
	store, err := loadProvidersForTest(context.TODO(), versions)
	require.NoError(t, err)

	err = attachBundlePlanRules(versions, store)
	require.Error(t, err)
	require.Contains(t, err.Error(), "plan_rules.yml")
}

func TestAttachBundlePlanRules_AttachesRule(t *testing.T) {
	versions := writeBundleVersions(t)
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(versions), planRulesFilename), []byte(`
vmResource:
  type: kubernetes_manifest
  fieldEquals:
    path: manifest.kind
    value: VirtualMachine
`), 0o644))

	store, err := loadProvidersForTest(context.TODO(), versions)
	require.NoError(t, err)

	require.NoError(t, attachBundlePlanRules(versions, store))
	require.NotNil(t, store["dvp"].VMResource())
}
