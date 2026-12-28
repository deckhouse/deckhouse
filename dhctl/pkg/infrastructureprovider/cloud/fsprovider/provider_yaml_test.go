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
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"

	"github.com/deckhouse/deckhouse/dhctl/pkg/config"
	"github.com/deckhouse/deckhouse/dhctl/pkg/infrastructureprovider/cloud"
	"github.com/deckhouse/deckhouse/dhctl/pkg/util/image"
)

func writeProviderDescriptor(t *testing.T, candiRoot, name, sourceBinary, binaryName string, versions ...string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(candiRoot, 0o755))

	versionsYAML := ""
	for _, version := range versions {
		versionsYAML += fmt.Sprintf("      - version: %q\n", version)
	}

	document := fmt.Sprintf(`apiVersion: deckhouse.io/v1alpha1
kind: InfraProvider
metadata:
  name: %s
spec:
  cluster:
    vmResources:
    - type: %s_instance
    terraform:
      namespace: hashicorp
      type: %s
      sourceBinaryName: %s
      binaryName: %s
      versions:
%s  machines:
    instanceClass:
      kind: TestInstanceClass
`, name, name, name, sourceBinary, binaryName, versionsYAML)
	require.NoError(t, os.WriteFile(filepath.Join(candiRoot, "provider.yaml"), []byte(document), 0o600))
}

func writeVersionsFragment(t *testing.T, artifactsRoot, name, sourceBinary, binaryName string, versions ...string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(artifactsRoot, 0o755))

	versionsYAML := ""
	if len(versions) == 1 {
		versionsYAML = fmt.Sprintf("  version: %q\n", versions[0])
	} else {
		versionsYAML = "  versions:\n"
		for _, version := range versions {
			versionsYAML += fmt.Sprintf("  - %q\n", version)
		}
	}

	document := fmt.Sprintf(`%s:
  namespace: hashicorp
  cloudName: %s
  type: %s
%s  artifactBinary: %s
  destinationBinary: %s
  vmResourceType: %s_instance
  useOpentofu: true
`, name, name, name, versionsYAML, sourceBinary, binaryName, name)
	require.NoError(t, os.WriteFile(filepath.Join(artifactsRoot, versionFile), []byte(document), 0o600))
}

func writeExecutable(t *testing.T, filename string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(filename), 0o755))
	require.NoError(t, os.WriteFile(filename, []byte("#!/bin/sh\n"), 0o755))
}

func TestDescriptorRuleAllowsExplicitEmptyValue(t *testing.T) {
	provider := &v1alpha1.InfraProvider{Spec: v1alpha1.InfraProviderSpec{Cluster: &v1alpha1.ClusterSpec{
		Terraform: &v1alpha1.TerraformSpec{
			Namespace: "hashicorp",
			Type:      "external",
			Versions:  []v1alpha1.TerraformVersion{{Version: "1.0.0"}},
		},
		VMResources: []v1alpha1.VMResourceSpec{{
			Type:        "external_instance",
			FieldEquals: &v1alpha1.FieldEquals{Path: "spec.role", Value: new("")},
		}},
	}}}
	provider.Name = "external"

	set, err := settingsFromInfraProvider(provider, toolVersions{terraform: "1.9.0", opentofu: "1.9.0"})
	require.NoError(t, err)
	require.Empty(t, set.VMResource().FieldEquals.Value)
}

func TestPinnedInTreeBundle_OverridesCandiLayoutsAndPlugins(t *testing.T) {
	for _, tc := range []struct {
		name           string
		provider       string
		candiDir       string
		sourceBinary   string
		binaryName     string
		legacy         bool
		versions       []string
		selected       string
		expectedSource string
	}{
		{name: "yandex root layout", provider: "yandex", sourceBinary: "terraform-provider-yandex", binaryName: "terraform-provider-yandex", versions: []string{"4.0.0"}, selected: "4.0.0", expectedSource: "terraform-provider-yandex"},
		{name: "zvirt root layout", provider: "zvirt", sourceBinary: "terraform-provider-ovirt", binaryName: "terraform-provider-ovirt", versions: []string{"2.0.0"}, selected: "2.0.0", expectedSource: "terraform-provider-ovirt"},
		{name: "conventional binary names without overrides", provider: "external", versions: []string{"1.0.0"}, selected: "1.0.0", expectedSource: "terraform-provider-external"},
		{name: "gcp nested layout and source binary mapping", provider: "gcp", candiDir: "candi", sourceBinary: "terraform-provider-gcp", binaryName: "terraform-provider-google", versions: []string{"6.0.0"}, selected: "6.0.0", expectedSource: "terraform-provider-gcp"},
		{name: "vcd nested layout and versioned binary", provider: "vcd", candiDir: "candi", sourceBinary: "terraform-provider-vcd", binaryName: "terraform-provider-vcd", versions: []string{"3.10.0", "3.14.1"}, selected: "3.14.1", expectedSource: "terraform-provider-vcd-v3.14.1"},
		{name: "phase 1 gcp without descriptor or plan rules", provider: "gcp", candiDir: "candi", sourceBinary: "terraform-provider-gcp", binaryName: "terraform-provider-google", legacy: true, versions: []string{"4.85.0"}, selected: "4.85.0", expectedSource: "terraform-provider-gcp"},
		{name: "phase 1 vcd without descriptor or plan rules", provider: "vcd", candiDir: "candi", sourceBinary: "terraform-provider-vcd", binaryName: "terraform-provider-vcd", legacy: true, versions: []string{"3.10.0", "3.14.1"}, selected: "3.14.1", expectedSource: "terraform-provider-vcd-v3.14.1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			bundleDir := filepath.Join(root, "bundle")
			candiRoot := filepath.Join(bundleDir, tc.candiDir)
			artifactsRoot := filepath.Join(bundleDir, terraformManagerDir)
			cloudProviderDir := filepath.Join(root, "cloud-providers")

			if tc.legacy {
				writeVersionsFragment(t, artifactsRoot, tc.provider, tc.sourceBinary, tc.binaryName, tc.versions...)
			} else {
				writeProviderDescriptor(t, candiRoot, tc.provider, tc.sourceBinary, tc.binaryName, tc.versions...)
				require.NoError(t, os.MkdirAll(artifactsRoot, 0o755))
			}

			bundleLayout := filepath.Join(candiRoot, "layouts", "standard")
			require.NoError(t, os.MkdirAll(bundleLayout, 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(bundleLayout, "main.tf"), []byte("bundle"), 0o600))
			localLayout := filepath.Join(cloudProviderDir, tc.provider, "layouts", "standard")
			require.NoError(t, os.MkdirAll(localLayout, 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(localLayout, "main.tf"), []byte("local"), 0o600))

			expectedBinary := tc.binaryName
			if expectedBinary == "" {
				expectedBinary = "terraform-provider-" + tc.provider
			}

			writeExecutable(t, filepath.Join(artifactsRoot, tc.expectedSource))
			localPlugin := filepath.Join(root, "plugins", "registry.opentofu.org", "hashicorp", tc.provider, tc.selected, "linux_amd64", expectedBinary)
			writeExecutable(t, localPlugin)

			versionsFile := writeCandiVersions(t)
			store, err := loadOrGetStore(t.Context(), versionsFile, cloudProviderDir, bundleDir)
			require.NoError(t, err)

			set := store[tc.provider]
			require.NotNil(t, set)
			require.Equal(t, tc.versions, set.Versions())
			require.Equal(t, expectedBinary, set.DestinationBinary())

			if tc.legacy {
				require.NotNil(t, set.VMResource())
				require.Equal(t, tc.provider+"_instance", set.VMResource().Type)
			}

			destination := t.TempDir()
			modules := newModulesProvider(cloudProviderDir, bundleDir)
			require.NoError(t, modules.DownloadModules(t.Context(), cloud.DownloadModulesParams{
				ModulesParams: cloud.ModulesParams{Settings: set},
			}, destination))
			content, err := os.ReadFile(filepath.Join(destination, "layouts", "standard", "main.tf"))
			require.NoError(t, err)
			require.Equal(t, "bundle", string(content))

			plugins := newPluginsProvider(filepath.Join(root, "plugins"))
			plugins.download = func(context.Context, string, string, image.RegistryConfig, bool) error {
				return errors.New("a pinned bundle must not download or substitute another plugin")
			}
			pluginDestination := filepath.Join(t.TempDir(), expectedBinary)
			require.NoError(t, plugins.DownloadPlugin(t.Context(), cloud.InfrastructurePluginProviderParams{
				Version:  cloud.Version{Version: tc.selected, Arch: "linux_amd64"},
				Settings: set,
			}, pluginDestination, &config.MetaConfig{ProviderBundleDir: bundleDir}))
			target, err := os.Readlink(pluginDestination)
			require.NoError(t, err)
			require.Equal(t, filepath.Join(artifactsRoot, tc.expectedSource), target)
			require.NotEqual(t, localPlugin, target)
		})
	}
}

func TestSettingsProviderReadsLocalProviderYAML(t *testing.T) {
	root := t.TempDir()
	cloudProviderDir := filepath.Join(root, "cloud-providers")
	writeProviderDescriptor(t, filepath.Join(cloudProviderDir, "external"), "external", "terraform-provider-external", "terraform-provider-external", "1.2.3")

	versionsFile := writeCandiVersions(t)
	di, err := GetDi(t.Context(), &DIParams{
		InfraVersionsFile: versionsFile,
		BinariesDir:       root,
		CloudProviderDir:  cloudProviderDir,
		PluginsDir:        root,
	})
	require.NoError(t, err)
	set, err := di.SettingsProvider.GetSettings(t.Context(), "external", cloud.ProviderAdditionalParams{})
	require.NoError(t, err)
	require.Equal(t, []string{"1.2.3"}, set.Versions())
}

func TestPinnedBundleBypassesBrokenLocalDescriptors(t *testing.T) {
	root := t.TempDir()
	bundleDir := filepath.Join(root, "bundle")
	writeProviderDescriptor(t, bundleDir, "external", "terraform-provider-external", "terraform-provider-external", "1.2.3")
	require.NoError(t, os.MkdirAll(filepath.Join(bundleDir, terraformManagerDir), 0o755))
	cloudProviderDir := filepath.Join(root, "cloud-providers")
	require.NoError(t, os.MkdirAll(filepath.Join(cloudProviderDir, "stale"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(cloudProviderDir, "stale", "provider.yaml"), []byte("spec: ["), 0o600))

	store, err := loadOrGetStore(t.Context(), writeCandiVersions(t), cloudProviderDir, bundleDir)
	require.NoError(t, err)
	require.Equal(t, []string{"1.2.3"}, store["external"].Versions())
}

func TestLocalProviderYAMLErrorIsScopedToRequestedProvider(t *testing.T) {
	root := t.TempDir()
	cloudProviderDir := filepath.Join(root, "cloud-providers")
	writeProviderDescriptor(t, filepath.Join(cloudProviderDir, "a"), "a", "terraform-provider-a", "terraform-provider-a", "1.2.3")
	providerDir := filepath.Join(cloudProviderDir, "external")
	require.NoError(t, os.MkdirAll(providerDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(providerDir, "provider.yaml"), []byte(`apiVersion: deckhouse.io/v1alpha1
kind: InfraProvider
metadata:
  name: external
spec:
  cluster:
    vmResources:
    - type: external_instance
  machines:
    instanceClass:
      kind: ExternalInstanceClass
`), 0o600))
	versionsFile := writeCandiVersions(t)
	provider := newSettingsProvider(t.Context(), versionsFile, "", func(ctx context.Context, infraVersionsFile, bundleDir string) (settingsStore, error) {
		return loadOrGetStore(ctx, infraVersionsFile, cloudProviderDir, bundleDir)
	})

	set, err := provider.GetSettings(t.Context(), "a", cloud.ProviderAdditionalParams{})
	require.NoError(t, err, "provider B's optional subsection must not block provider A")
	require.Equal(t, []string{"1.2.3"}, set.Versions())
	_, err = provider.GetSettings(t.Context(), "external", cloud.ProviderAdditionalParams{})
	require.Error(t, err)
	require.Contains(t, err.Error(), "spec.cluster.terraform")
}

func TestPinnedProviderYAMLErrorDoesNotFallBack(t *testing.T) {
	root := t.TempDir()
	bundleDir := filepath.Join(root, "bundle")
	writeVersionsFragment(t, filepath.Join(bundleDir, terraformManagerDir), "aws", "terraform-provider-aws", "terraform-provider-aws", "9.9.9")
	require.NoError(t, os.WriteFile(filepath.Join(bundleDir, "provider.yaml"), []byte("spec: ["), 0o600))

	_, err := loadOrGetStore(t.Context(), writeCandiVersions(t), filepath.Join(root, "cloud-providers"), bundleDir)
	require.Error(t, err)
}
