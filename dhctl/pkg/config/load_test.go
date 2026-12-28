// Copyright 2021 Flant JSC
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

package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/deckhouse/deckhouse/dhctl/pkg/app/options"
	"github.com/deckhouse/deckhouse/dhctl/pkg/infrastructureprovider/providerdir"
)

// The download dir holds bundles of other digests and of other clusters. Schemas come into the
// store only through an explicit bundle preparation, never by scanning that directory.
func TestSchemaStorePathsDoNotIncludeTheDownloadDir(t *testing.T) {
	candiDir := t.TempDir()
	downloadDir := t.TempDir()
	writeTestProviderSchema(t, providerdir.DigestDir(downloadDir, "ensscan", "sha256:stale"), "EnsScanConfiguration")
	t.Setenv("DHCTL_CLI_ADDITIONAL_SCHEMAS_PATHS", "")

	paths := schemaStorePaths(&options.GlobalOptions{CandiDir: candiDir, DownloadDir: downloadDir})
	require.Equal(t, []string{candiDir}, paths)
}

func TestNewSchemaStoreFromPathsIsIsolatedFromSingleton(t *testing.T) {
	singleton := NewSchemaStore(nil)

	isolatedCandi := t.TempDir()
	extraDir := t.TempDir()
	writeTestProviderSchema(t, isolatedCandi, "IsolatedTestConfiguration")
	writeTestProviderSchema(t, extraDir, "IsolatedExtraConfiguration")

	globalOpts := &options.GlobalOptions{CandiDir: isolatedCandi, ModulesDir: t.TempDir()}

	isolated := NewSchemaStoreFromPaths(globalOpts, NewSchemaStoreFromPathsOptions{Paths: []string{extraDir}})

	candiIndex := &SchemaIndex{Kind: "IsolatedTestConfiguration", Version: "deckhouse.io/v1"}
	extraIndex := &SchemaIndex{Kind: "IsolatedExtraConfiguration", Version: "deckhouse.io/v1"}

	require.NotNil(t, isolated.Get(candiIndex))
	require.NotNil(t, isolated.Get(extraIndex))
	require.Nil(t, singleton.Get(candiIndex))
	require.Nil(t, singleton.Get(extraIndex))
}

func TestLoadClusterConfig_ExternalProviderWithProviderYAML(t *testing.T) {
	const configData = `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Cloud
cloud:
  provider: Selectel
  prefix: cmdr-test
podSubnetCIDR: 10.111.0.0/16
serviceSubnetCIDR: 10.222.0.0/16
kubernetesVersion: "Automatic"
clusterDomain: "cluster.local"
`

	const descriptor = `
apiVersion: deckhouse.io/v1alpha1
kind: InfraProvider
metadata:
  name: selectel
spec:
  configuration:
    clusterConfiguration:
      kind: SelectelClusterConfiguration
  machines:
    instanceClass:
      kind: SelectelInstanceClass
`

	bundleDir := t.TempDir()
	descriptorPath := filepath.Join(bundleDir, "provider.yaml")
	require.NoError(t, os.WriteFile(descriptorPath, []byte(descriptor), 0o600))

	store := newSchemaStore(&options.New().Global, []string{"../../../candi/openapi"})

	_, err := store.Validate(t.Context(), new([]byte(configData)), ValidateOptionProviderBundleDir(bundleDir))
	require.NoError(t, err)

	require.NoError(t, os.Remove(descriptorPath))
	_, err = store.Validate(t.Context(), new([]byte(configData)), ValidateOptionProviderBundleDir(bundleDir))
	require.ErrorContains(t, err, "provider.yaml")
	require.ErrorContains(t, err, "Selectel")

	mismatchedDescriptor := strings.Replace(descriptor, "name: selectel", "name: other", 1)
	require.NoError(t, os.WriteFile(descriptorPath, []byte(mismatchedDescriptor), 0o600))
	_, err = store.Validate(t.Context(), new([]byte(configData)), ValidateOptionProviderBundleDir(bundleDir))
	require.ErrorContains(t, err, "does not match cloud provider")

	require.NoError(t, os.WriteFile(descriptorPath, []byte("spec: ["), 0o600))
	_, err = store.Validate(t.Context(), new([]byte(configData)), ValidateOptionProviderBundleDir(bundleDir))
	require.ErrorContains(t, err, "load provider.yaml")
}

func TestLoadProviderSpecificClusterConfig_ProviderYAMLKind(t *testing.T) {
	const descriptor = `
apiVersion: deckhouse.io/v1alpha1
kind: InfraProvider
metadata:
  name: selectel
spec:
  configuration:
    clusterConfiguration:
      kind: SelectelClusterConfiguration
  machines:
    instanceClass:
      kind: SelectelInstanceClass
`

	const schema = `
kind: SelectelClusterConfiguration
apiVersions:
- apiVersion: deckhouse.io/v1
  openAPISpec:
    type: object
    additionalProperties: false
    required: [apiVersion, kind, layout]
    properties:
      apiVersion: {type: string}
      kind: {type: string}
      layout: {type: string}
`

	bundleDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bundleDir, "provider.yaml"), []byte(descriptor), 0o600))
	globalOptions := &options.GlobalOptions{CandiDir: t.TempDir(), ModulesDir: t.TempDir()}
	store := newSchemaStore(globalOptions, nil)
	require.NoError(t, store.upload([]byte(schema)))

	clusterConfig := ClusterConfig{ClusterType: "Cloud"}
	clusterConfig.Cloud.Provider = "Selectel"

	err := ValidateProviderSpecificClusterConfiguration(
		t.Context(),
		"apiVersion: deckhouse.io/v1\nkind: SelectelClusterConfiguration\nlayout: Standard\n",
		clusterConfig,
		store,
		ValidateOptionCommanderMode(true),
		ValidateOptionProviderBundleDir(bundleDir),
	)
	require.NoError(t, err)
}

func TestParseConfigFromDataDefersMalformedProviderDescriptor(t *testing.T) {
	globalOptions := ensureTestGlobalOptions(t)
	providerDir := filepath.Join(globalOptions.CandiDir, "cloud-providers", "selectel")
	require.NoError(t, os.MkdirAll(providerDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(providerDir, "provider.yaml"), []byte("spec: ["), 0o600))

	originalStore := store
	store = nil
	once = sync.Once{}

	t.Cleanup(func() {
		store = originalStore

		once = sync.Once{}
		if originalStore != nil {
			once.Do(func() {})
		}
	})

	metaConfig, err := ParseConfigFromData(t.Context(), `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Cloud
cloud:
  provider: Selectel
  prefix: selectel-test
podSubnetCIDR: 10.111.0.0/16
serviceSubnetCIDR: 10.222.0.0/16
kubernetesVersion: "Automatic"
clusterDomain: "cluster.local"
`, DummyValidatorProvider(), globalOptions, ValidateOptionDeferProviderValidation(true))
	require.NoError(t, err)
	require.Equal(t, "selectel", metaConfig.ProviderName)
	require.Nil(t, metaConfig.InfraProvider)
}

func TestParseConfigFromDataProviderDescriptorKind(t *testing.T) {
	globalOptions := &options.GlobalOptions{CandiDir: t.TempDir(), ModulesDir: t.TempDir(), DownloadDir: t.TempDir()}
	bundleDir := t.TempDir()
	writeTestProviderDescriptor(t, bundleDir, "selectel", "SelectelInfrastructure")
	writeTestProviderSchema(t, bundleDir, "SelectelInfrastructure")

	store := NewSchemaStore(globalOptions)
	require.NoError(t, store.UploadByPath("../../../candi/openapi/cluster_configuration.yaml"))
	require.NoError(t, store.UploadByPath("../../../candi/openapi/init_configuration.yaml"))
	require.NoError(t, store.LoadProviderDir("selectel", "sha256:selectel", bundleDir))
	require.NoError(t, store.upload([]byte(`kind: OtherClusterConfiguration
apiVersions:
- apiVersion: deckhouse.io/v1
  openAPISpec:
    type: object
    properties:
      apiVersion: {type: string}
      kind: {type: string}
`)))

	for _, tc := range []struct {
		name    string
		pccKind string
		wantErr bool
	}{
		{name: "declared kind without suffix", pccKind: "SelectelInfrastructure"},
		{name: "mismatched kind", pccKind: "OtherClusterConfiguration", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			configData := fmt.Sprintf(`
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Cloud
cloud:
  provider: Selectel
  prefix: cmdr-test
podSubnetCIDR: 10.111.0.0/16
serviceSubnetCIDR: 10.222.0.0/16
kubernetesVersion: "Automatic"
clusterDomain: "cluster.local"
---
apiVersion: deckhouse.io/v1
kind: %s
`, tc.pccKind)

			metaConfig, err := ParseConfigFromData(
				t.Context(), configData, DummyValidatorProvider(), globalOptions,
				ValidateOptionProviderBundleDir(bundleDir),
			)
			if tc.wantErr {
				require.ErrorContains(t, err, `expected "SelectelInfrastructure"`)
				return
			}

			require.NoError(t, err)
			require.True(t, metaConfig.HasLegacyProviderConfig())
		})
	}
}

func writeTestProviderDescriptor(t *testing.T, dir, providerName, pccKind string) {
	t.Helper()

	descriptor := fmt.Sprintf(`apiVersion: deckhouse.io/v1alpha1
kind: InfraProvider
metadata:
  name: %s
spec:
  configuration:
    clusterConfiguration:
      kind: %s
  machines:
    instanceClass:
      kind: TestInstanceClass
`, providerName, pccKind)

	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "provider.yaml"), []byte(descriptor), 0o600))
}

func TestVersionBackwardCompatibility(t *testing.T) {
	newStore := newSchemaStore(&options.New().Global, []string{"/tmp"})

	schema := []byte(`
kind: ClusterConfiguration
apiVersions:
- apiVersion: deckhouse.io/v1
  openAPISpec:
    type: object
    additionalProperties: false
    required: [apiVersion, kind, clusterType]
    properties:
      apiVersion:
        type: string
        enum: [deckhouse.io/v1, deckhouse.io/v1alpha1]
      kind:
        type: string
        enum: [ClusterConfiguration]
      clusterType:
        type: string
        enum: [Cloud, Static]
`)

	err := newStore.upload(schema)
	require.NoError(t, err)

	_, err = newStore.Validate(t.Context(), new([]byte(`
apiVersion: deckhouse.io/v1alpha1
kind: ClusterConfiguration
clusterType: Cloud
`)))
	assert.NoError(t, err)
	_, err = newStore.Validate(t.Context(), new([]byte(`
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Cloud
`)))
	assert.NoError(t, err)
}

func TestSchemaPattern(t *testing.T) {
	newStore := newSchemaStore(&options.New().Global, []string{"/tmp"})

	schema := []byte(`
kind: ClusterConfiguration
apiVersions:
- apiVersion: deckhouse.io/v1
  openAPISpec:
    type: object
    additionalProperties: false
    required: [kind, apiVersion, jsonObject]
    properties:
      kind:
        type: string
      apiVersion:
        type: string
      jsonObject:
        type: string
        pattern: '^[ \t]*\{.*\}[ \t]*$'
`)

	err := newStore.upload(schema)
	require.NoError(t, err)

	_, err = newStore.Validate(t.Context(), new([]byte(`
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
jsonObject: "error"
`)))
	assert.Error(t, err)
	assert.Equal(t, err.Error(), `Document validation failed:
---

apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
jsonObject: "error"


1 error occurred:
	* jsonObject should match '^[ \t]*\{.*\}[ \t]*$'

`)

	_, err = newStore.Validate(t.Context(), new([]byte(`
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
jsonObject: " {}"
`)))
	assert.NoError(t, err)
}

func TestSchemaStore(t *testing.T) {
	newStore := newSchemaStore(&options.New().Global, []string{"/tmp"})

	err := newStore.upload([]byte(`
kind: TestKind
apiVersions:
- apiVersion: test
  openAPISpec:
    type: object
    required: [kind, apiVersion, one, two]
    properties:
      kind:
        type: string
      apiVersion:
        type: string
      one:
        type: string
      two:
        type: string
`))
	if err != nil {
		t.Errorf("uploading error : %v", err)
	}

	tests := []struct {
		name    string
		content string
		wantErr bool
	}{
		{
			"Valid config",
			`
apiVersion: test
kind: TestKind
one: test
two: test
`,
			false,
		},
		{
			"Wrong config",
			`
apiVersion: test
kind: TestKind
one: test
two: test
three: test
`,
			true,
		},
		{
			"Without version",
			`
kind: TestKind
one: "1"
two: "2"
`,
			true,
		},
		{
			"Without kind",
			`
apiVersion: test
one: "1"
two: "2"
`,
			true,
		},
		{
			"Wrong spec",
			`
apiVersion: test
kind: TestKind
one: "1"
`,
			true,
		},
	}

	for _, tc := range tests {
		_, err := newStore.Validate(t.Context(), new([]byte(tc.content)))
		if err != nil && !tc.wantErr {
			t.Errorf("%s: %v", tc.name, err)
		}

		if err == nil && tc.wantErr {
			t.Errorf("%s: expected error, didn't get one", tc.name)
		}
	}
}
