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

package providerdir

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

const validProviderYAML = `apiVersion: deckhouse.io/v1alpha1
kind: InfraProvider
metadata:
  name: test
spec:
  cluster:
    sshPublicKey:
      field: sshKey
    terraform:
      namespace: hashicorp
      type: google
      sourceBinaryName: terraform-provider-gcp
      binaryName: terraform-provider-google
      versions:
      - version: "6.0.0"
  machines:
    instanceClass:
      kind: TestInstanceClass
`

func TestLoadProviderYAML_ValidAndBroken(t *testing.T) {
	t.Run("valid", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "provider.yaml"), []byte(validProviderYAML), 0o600))

		provider, found, err := LoadProviderYAML(dir)
		require.NoError(t, err)
		require.True(t, found)
		require.Equal(t, "test", provider.Name)
		require.Equal(t, "sshKey", provider.Spec.Cluster.SSHPublicKey.Field)
		require.Equal(t, "terraform-provider-gcp", provider.Spec.Cluster.Terraform.SourceBinaryName)
	})

	t.Run("broken is an error, not a legacy fallback", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "provider.yaml"), []byte("spec: ["), 0o600))

		provider, found, err := LoadProviderYAML(dir)
		require.Error(t, err)
		require.True(t, found)
		require.Nil(t, provider)
	})

	t.Run("invalid is an error, not a legacy fallback", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "provider.yaml"), []byte("apiVersion: deckhouse.io/v1alpha1\nkind: InfraProvider\n"), 0o600))

		provider, found, err := LoadProviderYAML(dir)
		require.Error(t, err)
		require.True(t, found)
		require.Nil(t, provider)
	})

	t.Run("absent enables the legacy fallback", func(t *testing.T) {
		provider, found, err := LoadProviderYAML(t.TempDir())
		require.NoError(t, err)
		require.False(t, found)
		require.Nil(t, provider)
	})
}

func TestResolveBundleRoots(t *testing.T) {
	for _, tc := range []struct {
		name       string
		candiDir   string
		wantCandi  string
		wantTFRoot string
	}{
		{name: "root candi layout", wantCandi: ".", wantTFRoot: "terraform-manager"},
		{name: "nested candi layout", candiDir: "candi", wantCandi: "candi", wantTFRoot: "terraform-manager"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			require.NoError(t, os.MkdirAll(filepath.Join(dir, tc.candiDir, "layouts"), 0o755))
			require.NoError(t, os.MkdirAll(filepath.Join(dir, "terraform-manager"), 0o755))

			candiRoot, artifactsRoot, err := ResolveBundleRoots(dir)
			require.NoError(t, err)
			require.Equal(t, filepath.Join(dir, tc.wantCandi), candiRoot)
			require.Equal(t, filepath.Join(dir, tc.wantTFRoot), artifactsRoot)
		})
	}

	t.Run("legacy bundle without layouts", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "terraform-manager"), 0o755))

		candiRoot, artifactsRoot, err := ResolveBundleRoots(dir)
		require.NoError(t, err)
		require.Equal(t, dir, candiRoot)
		require.Equal(t, filepath.Join(dir, "terraform-manager"), artifactsRoot)
	})

	t.Run("nested legacy cni bootstrap", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "candi"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "candi", "cni-bootstrap.yml"), []byte("schemaVersion: 1\n"), 0o600))
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "terraform-manager"), 0o755))

		candiRoot, artifactsRoot, err := ResolveBundleRoots(dir)
		require.NoError(t, err)
		require.Equal(t, filepath.Join(dir, "candi"), candiRoot)
		require.Equal(t, filepath.Join(dir, "terraform-manager"), artifactsRoot)
	})

	t.Run("root candi layout with unrelated candi/module-openapi dir", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "openapi"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "openapi", "cluster_configuration.yaml"), []byte("kind: DVPClusterConfiguration\n"), 0o600))
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "layouts"), 0o755))
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "candi", "module-openapi"), 0o755))
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "terraform-manager"), 0o755))

		candiRoot, artifactsRoot, err := ResolveBundleRoots(dir)
		require.NoError(t, err)
		require.Equal(t, dir, candiRoot)
		require.Equal(t, filepath.Join(dir, "terraform-manager"), artifactsRoot)
		require.Equal(t, filepath.Join(dir, "openapi", "cluster_configuration.yaml"), SchemaPath(dir))
	})

	t.Run("missing artifacts root", func(t *testing.T) {
		_, _, err := ResolveBundleRoots(t.TempDir())
		require.Error(t, err)
	})
}
