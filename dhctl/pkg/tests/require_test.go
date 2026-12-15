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

package tests

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func createDeckhouseTree(t *testing.T, root string) {
	t.Helper()

	for _, rel := range []string{
		filepath.Join("candi", "openapi"),
		"modules",
		"global-hooks",
	} {
		require.NoError(t, os.MkdirAll(filepath.Join(root, rel), 0o755))
	}
}

func writeTestFile(t *testing.T, path string) {
	t.Helper()

	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte("test"), 0o600))
}

func TestPathResolverRepoRoot(t *testing.T) {
	defaultTree := filepath.Join(t.TempDir(), "deckhouse")
	sourceTree := filepath.Join(t.TempDir(), "source-checkout")
	workTree := filepath.Join(t.TempDir(), "work-checkout")
	emptyTree := t.TempDir()

	createDeckhouseTree(t, defaultTree)
	createDeckhouseTree(t, sourceTree)
	createDeckhouseTree(t, workTree)

	sourceFile := filepath.Join(sourceTree, "dhctl", "pkg", "tests", "require.go")
	workSubdir := filepath.Join(workTree, "dhctl", "pkg", "operations", "check")
	require.NoError(t, os.MkdirAll(workSubdir, 0o755))

	cases := []struct {
		name     string
		resolver pathResolver
		wantRoot string
		wantOK   bool
	}{
		{
			name: "prefers default root over source and workdir",
			resolver: pathResolver{
				defaultRoot: defaultTree,
				sourceFile:  sourceFile,
				workDir:     workSubdir,
			},
			wantRoot: defaultTree,
			wantOK:   true,
		},
		{
			name: "falls back to sourceFile when default root is absent",
			resolver: pathResolver{
				defaultRoot: filepath.Join(emptyTree, "missing"),
				sourceFile:  sourceFile,
				workDir:     workSubdir,
			},
			wantRoot: sourceTree,
			wantOK:   true,
		},
		{
			name: "falls back to walking up workDir when default and source are absent",
			resolver: pathResolver{
				defaultRoot: filepath.Join(emptyTree, "missing"),
				sourceFile:  filepath.Join(emptyTree, "dhctl", "pkg", "tests", "require.go"),
				workDir:     workSubdir,
			},
			wantRoot: workTree,
			wantOK:   true,
		},
		{
			name: "returns false when no valid deckhouse tree exists",
			resolver: pathResolver{
				defaultRoot: filepath.Join(emptyTree, "missing"),
				sourceFile:  filepath.Join(emptyTree, "dhctl", "pkg", "tests", "require.go"),
				workDir:     emptyTree,
			},
			wantOK: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := tc.resolver.repoRoot()
			require.Equal(t, tc.wantOK, ok)
			require.Equal(t, tc.wantRoot, got)
		})
	}
}

func TestPathResolverGlobalOptions(t *testing.T) {
	envTree := filepath.Join(t.TempDir(), "env-tree")
	defaultTree := filepath.Join(t.TempDir(), "deckhouse")
	sourceTree := filepath.Join(t.TempDir(), "source-checkout")
	workTree := filepath.Join(t.TempDir(), "work-checkout")
	emptyTree := t.TempDir()

	createDeckhouseTree(t, envTree)
	createDeckhouseTree(t, defaultTree)
	createDeckhouseTree(t, sourceTree)
	createDeckhouseTree(t, workTree)

	defaultCRD := filepath.Join(defaultTree, "crds", "module-config.yaml")
	writeTestFile(t, defaultCRD)

	sourceCRD := filepath.Join(sourceTree, "deckhouse-controller", "crds", "module-config.yaml")
	writeTestFile(t, sourceCRD)

	sourceFile := filepath.Join(sourceTree, "dhctl", "pkg", "tests", "require.go")
	workSubdir := filepath.Join(workTree, "dhctl", "pkg", "config")
	require.NoError(t, os.MkdirAll(workSubdir, 0o755))

	cases := []struct {
		name            string
		resolver        pathResolver
		wantOK          bool
		wantCandiDir    string
		wantModulesDir  string
		wantGlobalHooks string
		wantCRDPath     string
	}{
		{
			name: "env overrides default root and checkout",
			resolver: pathResolver{
				defaultRoot:   defaultTree,
				envCandiDir:   filepath.Join(envTree, "candi"),
				envModulesDir: filepath.Join(envTree, "modules"),
				sourceFile:    sourceFile,
				workDir:       workSubdir,
			},
			wantOK:          true,
			wantCandiDir:    filepath.Join(envTree, "candi"),
			wantModulesDir:  filepath.Join(envTree, "modules"),
			wantGlobalHooks: filepath.Join(envTree, "global-hooks"),
			wantCRDPath:     filepath.Join(envTree, "crds", "module-config.yaml"),
		},
		{
			name: "missing env candi dir fails instead of falling back",
			resolver: pathResolver{
				defaultRoot: defaultTree,
				envCandiDir: filepath.Join(emptyTree, "missing-candi"),
				sourceFile:  sourceFile,
				workDir:     workSubdir,
			},
			wantOK: false,
		},
		{
			name: "missing env modules dir fails instead of falling back",
			resolver: pathResolver{
				defaultRoot:   defaultTree,
				envModulesDir: filepath.Join(emptyTree, "missing-modules"),
				sourceFile:    sourceFile,
				workDir:       workSubdir,
			},
			wantOK: false,
		},
		{
			name: "default root overrides checkout and uses crds path",
			resolver: pathResolver{
				defaultRoot: defaultTree,
				sourceFile:  sourceFile,
				workDir:     workSubdir,
			},
			wantOK:          true,
			wantCandiDir:    filepath.Join(defaultTree, "candi"),
			wantModulesDir:  filepath.Join(defaultTree, "modules"),
			wantGlobalHooks: filepath.Join(defaultTree, "global-hooks"),
			wantCRDPath:     defaultCRD,
		},
		{
			name: "source checkout resolves when default root is absent and uses deckhouse-controller CRD",
			resolver: pathResolver{
				defaultRoot: filepath.Join(emptyTree, "missing"),
				sourceFile:  sourceFile,
				workDir:     workSubdir,
			},
			wantOK:          true,
			wantCandiDir:    filepath.Join(sourceTree, "candi"),
			wantModulesDir:  filepath.Join(sourceTree, "modules"),
			wantGlobalHooks: filepath.Join(sourceTree, "global-hooks"),
			wantCRDPath:     sourceCRD,
		},
		{
			name: "workDir checkout resolves when default root and source are absent",
			resolver: pathResolver{
				defaultRoot: filepath.Join(emptyTree, "missing"),
				sourceFile:  filepath.Join(emptyTree, "dhctl", "pkg", "tests", "require.go"),
				workDir:     workSubdir,
			},
			wantOK:          true,
			wantCandiDir:    filepath.Join(workTree, "candi"),
			wantModulesDir:  filepath.Join(workTree, "modules"),
			wantGlobalHooks: filepath.Join(workTree, "global-hooks"),
			wantCRDPath:     filepath.Join(workTree, "crds", "module-config.yaml"),
		},
		{
			name: "returns false when no tree exists",
			resolver: pathResolver{
				defaultRoot: filepath.Join(emptyTree, "missing"),
				sourceFile:  filepath.Join(emptyTree, "dhctl", "pkg", "tests", "require.go"),
				workDir:     emptyTree,
			},
			wantOK: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts, ok := tc.resolver.globalOptions()
			require.Equal(t, tc.wantOK, ok)

			if !tc.wantOK {
				require.Nil(t, opts)
				return
			}

			require.Equal(t, tc.wantCandiDir, opts.CandiDir)
			require.Equal(t, tc.wantModulesDir, opts.ModulesDir)
			require.Equal(t, tc.wantGlobalHooks, opts.GlobalHooksModule)
			require.Equal(t, tc.wantCRDPath, opts.ModuleConfigCRDPath)
			require.Equal(t, filepath.Join(tc.wantCandiDir, "terraform_versions.yml"), opts.InfrastructureVersions)
			require.Equal(t, filepath.Join(tc.wantCandiDir, "version_map.yml"), opts.VersionMap)
		})
	}
}

func TestPathResolverProviderCandiDir(t *testing.T) {
	envCandi := filepath.Join(t.TempDir(), "env-candi")
	envModules := filepath.Join(t.TempDir(), "env-modules")
	defaultTree := filepath.Join(t.TempDir(), "deckhouse")
	checkoutTree := filepath.Join(t.TempDir(), "checkout")
	emptyTree := t.TempDir()

	createDeckhouseTree(t, defaultTree)
	createDeckhouseTree(t, checkoutTree)

	envCandiAWS := filepath.Join(envCandi, "cloud-providers", "aws")
	writeTestFile(t, filepath.Join(envCandiAWS, "openapi", "cluster_configuration.yaml"))

	envModulesYandex := filepath.Join(envModules, "030-cloud-provider-yandex", "candi")
	writeTestFile(t, filepath.Join(envModulesYandex, "openapi", "cluster_configuration.yaml"))

	defaultCandiAWS := filepath.Join(defaultTree, "candi", "cloud-providers", "aws")
	writeTestFile(t, filepath.Join(defaultCandiAWS, "openapi", "cluster_configuration.yaml"))

	require.NoError(t, os.MkdirAll(filepath.Join(defaultTree, "candi", "cloud-providers", "yandex", "bashible"), 0o755))

	defaultModulesYandex := filepath.Join(defaultTree, "modules", "030-cloud-provider-yandex", "candi")
	writeTestFile(t, filepath.Join(defaultModulesYandex, "openapi", "cluster_configuration.yaml"))

	checkoutCE := filepath.Join(checkoutTree, "modules", "030-cloud-provider-aws", "candi")
	writeTestFile(t, filepath.Join(checkoutCE, "openapi", "cluster_configuration.yaml"))

	checkoutEE := filepath.Join(checkoutTree, "ee", "modules", "030-cloud-provider-openstack", "candi")
	writeTestFile(t, filepath.Join(checkoutEE, "openapi", "cluster_configuration.yaml"))

	checkoutSEPlus := filepath.Join(checkoutTree, "ee", "se-plus", "modules", "030-cloud-provider-vsphere", "candi")
	writeTestFile(t, filepath.Join(checkoutSEPlus, "openapi", "cluster_configuration.yaml"))

	sourceFile := filepath.Join(checkoutTree, "dhctl", "pkg", "tests", "require.go")
	missingDefault := filepath.Join(emptyTree, "missing")

	cases := []struct {
		name     string
		provider string
		resolver pathResolver
		wantDir  string
		wantOK   bool
	}{
		{
			name:     "env candi dir takes precedence over default root and checkout",
			provider: "aws",
			resolver: pathResolver{
				defaultRoot: defaultTree,
				envCandiDir: envCandi,
				sourceFile:  sourceFile,
			},
			wantDir: envCandiAWS,
			wantOK:  true,
		},
		{
			name:     "env modules dir takes precedence over default root and checkout",
			provider: "yandex",
			resolver: pathResolver{
				defaultRoot:   defaultTree,
				envModulesDir: envModules,
				sourceFile:    sourceFile,
			},
			wantDir: envModulesYandex,
			wantOK:  true,
		},
		{
			name:     "default root cloud-providers wins over checkout",
			provider: "aws",
			resolver: pathResolver{
				defaultRoot: defaultTree,
				sourceFile:  sourceFile,
			},
			wantDir: defaultCandiAWS,
			wantOK:  true,
		},
		{
			name:     "skips partial cloud-providers tree without schema and uses default modules",
			provider: "yandex",
			resolver: pathResolver{
				defaultRoot: defaultTree,
				sourceFile:  sourceFile,
			},
			wantDir: defaultModulesYandex,
			wantOK:  true,
		},
		{
			name:     "resolves CE provider module from checkout",
			provider: "aws",
			resolver: pathResolver{
				defaultRoot: missingDefault,
				sourceFile:  sourceFile,
			},
			wantDir: checkoutCE,
			wantOK:  true,
		},
		{
			name:     "resolves EE provider module from checkout",
			provider: "openstack",
			resolver: pathResolver{
				defaultRoot: missingDefault,
				sourceFile:  sourceFile,
			},
			wantDir: checkoutEE,
			wantOK:  true,
		},
		{
			name:     "resolves SE-plus provider module from checkout",
			provider: "vsphere",
			resolver: pathResolver{
				defaultRoot: missingDefault,
				sourceFile:  sourceFile,
			},
			wantDir: checkoutSEPlus,
			wantOK:  true,
		},
		{
			name:     "returns false when provider schema is absent everywhere",
			provider: "dvp",
			resolver: pathResolver{
				defaultRoot: missingDefault,
				sourceFile:  sourceFile,
			},
			wantOK: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, _, ok := tc.resolver.providerCandiDir(tc.provider)
			require.Equal(t, tc.wantOK, ok)
			require.Equal(t, tc.wantDir, got)
		})
	}
}

func TestPathResolverProviderModuleCandiDir(t *testing.T) {
	envModules := filepath.Join(t.TempDir(), "env-modules")
	defaultTree := filepath.Join(t.TempDir(), "deckhouse")
	checkoutTree := filepath.Join(t.TempDir(), "checkout")
	emptyTree := t.TempDir()

	createDeckhouseTree(t, defaultTree)
	createDeckhouseTree(t, checkoutTree)

	checkoutCE := filepath.Join(checkoutTree, "modules", "030-cloud-provider-aws", "candi")
	checkoutEE := filepath.Join(checkoutTree, "ee", "modules", "030-cloud-provider-openstack", "candi")
	checkoutSEPlus := filepath.Join(checkoutTree, "ee", "se-plus", "modules", "030-cloud-provider-vsphere", "candi")

	for _, dir := range []string{checkoutCE, checkoutEE, checkoutSEPlus} {
		require.NoError(t, os.MkdirAll(dir, 0o755))
	}

	sourceFile := filepath.Join(checkoutTree, "dhctl", "pkg", "tests", "require.go")
	missingDefault := filepath.Join(emptyTree, "missing")

	cases := []struct {
		name     string
		provider string
		resolver pathResolver
		want     string
	}{
		{
			name:     "env modules dir overrides default root and checkout",
			provider: "aws",
			resolver: pathResolver{
				defaultRoot:   defaultTree,
				envModulesDir: envModules,
				sourceFile:    sourceFile,
			},
			want: filepath.Join(envModules, "030-cloud-provider-aws", "candi"),
		},
		{
			name:     "default root modules dir overrides checkout",
			provider: "openstack",
			resolver: pathResolver{
				defaultRoot: defaultTree,
				sourceFile:  sourceFile,
			},
			want: filepath.Join(defaultTree, "modules", "030-cloud-provider-openstack", "candi"),
		},
		{
			name:     "checkout CE modules",
			provider: "aws",
			resolver: pathResolver{
				defaultRoot: missingDefault,
				sourceFile:  sourceFile,
			},
			want: checkoutCE,
		},
		{
			name:     "checkout EE modules",
			provider: "openstack",
			resolver: pathResolver{
				defaultRoot: missingDefault,
				sourceFile:  sourceFile,
			},
			want: checkoutEE,
		},
		{
			name:     "checkout SE-plus modules",
			provider: "vsphere",
			resolver: pathResolver{
				defaultRoot: missingDefault,
				sourceFile:  sourceFile,
			},
			want: checkoutSEPlus,
		},
		{
			name:     "missing provider falls back to checkout modules path",
			provider: "dvp",
			resolver: pathResolver{
				defaultRoot: missingDefault,
				sourceFile:  sourceFile,
			},
			want: filepath.Join(checkoutTree, "modules", "030-cloud-provider-dvp", "candi"),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, tc.resolver.providerModuleCandiDir(tc.provider))
		})
	}
}

func TestRepoGlobalOptionsResolvesCurrentTree(t *testing.T) {
	t.Setenv(EnvCandiDir, "")
	t.Setenv(EnvModulesDir, "")

	r := defaultPathResolver()
	require.NotEmpty(t, r.sourceFile)
	require.NotEmpty(t, r.workDir)

	opts, ok := RepoGlobalOptions()
	require.True(t, ok)
	require.DirExists(t, opts.CandiDir)
	require.DirExists(t, opts.ModulesDir)
	require.DirExists(t, opts.GlobalHooksModule)
	require.FileExists(t, opts.InfrastructureVersions)
	require.FileExists(t, opts.VersionMap)
	require.FileExists(t, opts.ModuleConfigCRDPath)
}

func TestRequireCandiDirHonorsEnvOverride(t *testing.T) {
	custom := t.TempDir()
	t.Setenv(EnvCandiDir, custom)

	require.Equal(t, custom, RequireCandiDir(t))
}

func TestProviderCandiDirResolvesCurrentTreeProviders(t *testing.T) {
	t.Setenv(EnvCandiDir, "")
	t.Setenv(EnvModulesDir, "")

	r := defaultPathResolver()

	for _, provider := range []string{"yandex", "aws"} {
		t.Run(provider, func(t *testing.T) {
			dir, _, ok := r.providerCandiDir(provider)
			require.True(t, ok)

			schema := filepath.Join(dir, "openapi", "cluster_configuration.yaml")
			info, err := os.Stat(schema)
			require.NoError(t, err)
			require.True(t, info.Mode().IsRegular())
		})
	}
}
