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
