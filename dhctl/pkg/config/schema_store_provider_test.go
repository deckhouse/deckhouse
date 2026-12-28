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

package config

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/deckhouse/deckhouse/dhctl/pkg/app/options"
)

func writeTestProviderSchema(t *testing.T, dir, kind string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "openapi"), 0o755))
	schema := fmt.Sprintf(`kind: %s
apiVersions:
- apiVersion: deckhouse.io/v1
  openAPISpec:
    type: object
    additionalProperties: false
    required: [apiVersion, kind]
    properties:
      apiVersion:
        type: string
      kind:
        type: string
      layout:
        type: string
`, kind)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "openapi", "cluster_configuration.yaml"), []byte(schema), 0o644))
}

func writeRequiredProviderSchema(t *testing.T, dir, requiredField string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "openapi"), 0o755))

	schema := fmt.Sprintf(`kind: PinnedClusterConfiguration
apiVersions:
- apiVersion: deckhouse.io/v1
  openAPISpec:
    type: object
    additionalProperties: false
    required: [apiVersion, kind, %s]
    properties:
      apiVersion: {type: string}
      kind: {type: string}
      %s: {type: string}
`, requiredField, requiredField)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "openapi", "cluster_configuration.yaml"), []byte(schema), 0o600))
}

func TestProviderBundleSchemasAreIsolatedByDirectory(t *testing.T) {
	store := newSchemaStore(nil, nil)
	firstDir := t.TempDir()
	secondDir := t.TempDir()
	writeRequiredProviderSchema(t, firstDir, "first")
	writeRequiredProviderSchema(t, secondDir, "second")

	require.NoError(t, store.upload([]byte(`kind: PinnedClusterConfiguration
apiVersions:
- apiVersion: deckhouse.io/v1
  openAPISpec:
    type: object
    additionalProperties: false
    required: [apiVersion, kind, global]
    properties:
      apiVersion: {type: string}
      kind: {type: string}
      global: {type: string}
`)))

	loads := []struct {
		dir    string
		digest string
	}{
		{dir: firstDir, digest: "sha256:first"},
		{dir: secondDir, digest: "sha256:second"},
	}

	var wg sync.WaitGroup

	errs := make(chan error, len(loads))
	for _, load := range loads {
		wg.Go(func() {
			errs <- store.LoadProviderBundleDir("pinned", load.digest, load.dir)
		})
	}

	wg.Wait()
	close(errs)

	for err := range errs {
		require.NoError(t, err)
	}

	for _, tc := range []struct {
		name  string
		dir   string
		field string
	}{
		{name: "first pinned bundle", dir: firstDir, field: "first"},
		{name: "second pinned bundle", dir: secondDir, field: "second"},
		{name: "global schema remains unchanged", field: "global"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := []byte("apiVersion: deckhouse.io/v1\nkind: PinnedClusterConfiguration\n" + tc.field + ": configured\n")
			_, err := store.Validate(t.Context(), &doc, ValidateOptionProviderBundleDir(tc.dir))
			require.NoError(t, err)
		})
	}
}

func TestLoadProviderDirAddsAndReplacesSchemas(t *testing.T) {
	store := newSchemaStore(nil, nil)

	dirV1 := t.TempDir()
	writeTestProviderSchema(t, dirV1, "TestProviderConfiguration")

	require.NoError(t, store.LoadProviderDir("testprov", "sha256:v1", dirV1))
	require.True(t, store.ProviderSchemasLoaded("testprov", "sha256:v1"))

	index := &SchemaIndex{Kind: "TestProviderConfiguration", Version: "deckhouse.io/v1"}
	require.NotNil(t, store.Get(index))

	doc := []byte("apiVersion: deckhouse.io/v1\nkind: TestProviderConfiguration\nlayout: Standard\n")
	_, err := store.Validate(t.Context(), &doc)
	require.NoError(t, err)

	// Same digest: no-op even though the dir is gone.
	require.NoError(t, os.RemoveAll(dirV1))
	require.NoError(t, store.LoadProviderDir("testprov", "sha256:v1", dirV1))
	require.NotNil(t, store.Get(index))

	// New digest with a different kind replaces the provider's schemas.
	dirV2 := t.TempDir()
	writeTestProviderSchema(t, dirV2, "TestProviderConfigurationV2")
	require.NoError(t, store.LoadProviderDir("testprov", "sha256:v2", dirV2))

	require.Nil(t, store.Get(index), "old provider schema must be dropped on digest change")
	require.NotNil(t, store.Get(&SchemaIndex{Kind: "TestProviderConfigurationV2", Version: "deckhouse.io/v1"}))
	require.False(t, store.ProviderSchemasLoaded("testprov", "sha256:v1"))
	require.True(t, store.ProviderSchemasLoaded("testprov", "sha256:v2"))
}

func TestLoadProviderDirConcurrentWithValidate(t *testing.T) {
	store := newSchemaStore(nil, nil)

	dir := t.TempDir()
	writeTestProviderSchema(t, dir, "TestProviderConfiguration")
	require.NoError(t, store.LoadProviderDir("testprov", "sha256:v1", dir))

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				doc := []byte("apiVersion: deckhouse.io/v1\nkind: TestProviderConfiguration\nlayout: Standard\n")
				_, _ = store.Validate(t.Context(), &doc)
			}
		}()
	}
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				digest := fmt.Sprintf("sha256:rotating-%d-%d", n, j)
				require.NoError(t, store.LoadProviderDir("testprov", digest, dir))
			}
		}(i)
	}
	wg.Wait()
}

func TestValidateLoadedExternalProviderModuleConfigSkipsTypoWarning(t *testing.T) {
	modulesDir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(modulesDir, "030-cloud-provider-gcp"), 0o755))

	providerDir := t.TempDir()
	writeTestProviderSchema(t, providerDir, "DVPClusterConfiguration")

	tests := map[string]struct {
		loadedProvider string
		moduleName     string
		wantWarning    bool
		wantSuggestion string
	}{
		"loaded external provider does not warn": {
			loadedProvider: "dvp",
			moduleName:     "cloud-provider-dvp",
			wantWarning:    false,
		},
		"loaded external provider matches case-insensitively": {
			loadedProvider: "DVP",
			moduleName:     "cloud-provider-dvp",
			wantWarning:    false,
		},
		"different loaded provider still warns on close name": {
			loadedProvider: "dynamix",
			moduleName:     "cloud-provider-dvp",
			wantWarning:    true,
			wantSuggestion: "cloud-provider-gcp",
		},
		"typo in embedded module name still warns when external provider is loaded": {
			loadedProvider: "dvp",
			moduleName:     "cloud-provider-gpc",
			wantWarning:    true,
			wantSuggestion: "cloud-provider-gcp",
		},
	}

	for _, loader := range []struct {
		name string
		load func(*SchemaStore, string, string, string) error
	}{
		{"legacy", (*SchemaStore).LoadProviderDir},
		{"bundle directory", (*SchemaStore).LoadProviderBundleDir},
	} {
		for name, tc := range tests {
			t.Run(loader.name+"/"+name, func(t *testing.T) {
				store := newSchemaStore(&options.GlobalOptions{
					ModulesDir:        modulesDir,
					GlobalHooksModule: t.TempDir(),
				}, nil)
				require.NoError(t, loader.load(store, tc.loadedProvider, "sha256:v1", providerDir))

				buf := captureSlog(t)
				doc := []byte(fmt.Sprintf(`apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: %s
spec:
  enabled: true
`, tc.moduleName))

				_, err := store.Validate(t.Context(), &doc)
				require.ErrorIs(t, err, ErrSchemaNotFound)

				out := buf.String()
				if !tc.wantWarning {
					require.NotContains(t, out, "does not match any module in this installer image")
					return
				}

				require.Contains(t, out, fmt.Sprintf("ModuleConfig %q does not match any module in this installer image", tc.moduleName))
				require.Contains(t, out, fmt.Sprintf("Did you mean %q?", tc.wantSuggestion))
			})
		}
	}
}
