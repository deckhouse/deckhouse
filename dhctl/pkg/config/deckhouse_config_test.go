/*
Copyright 2023 Flant JSC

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

package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/deckhouse/deckhouse/dhctl/pkg/app/options"
)

const configOverridesTemplate = `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Static
podSubnetCIDR: 10.111.0.0/16
serviceSubnetCIDR: 10.222.0.0/16
kubernetesVersion: "Automatic"
clusterDomain: "cluster.local"
---
apiVersion: deckhouse.io/v1
kind: InitConfiguration
deckhouse:
  devBranch: aaaa
{{- if .bundle }}
  bundle: {{ .bundle }}
{{- end }}

{{- if .releaseChannel }}
  releaseChannel: {{ .releaseChannel }}
{{- end }}

{{- if .logLevel }}
  logLevel: {{ .logLevel }}
{{- end }}

{{- if .configOverrides}}
{{- .configOverrides | nindent 2 }}
{{- end }}
---
apiVersion: deckhouse.io/v1alpha1
# type of the configuration section
kind: StaticClusterConfiguration
# address space for the cluster's internal network
internalNetworkCIDRs:
- 192.168.199.0/24
---
{{- if .moduleConfigs}}
{{- .moduleConfigs }}
{{- end }}
`

func assertModuleConfig(t *testing.T, mc *ModuleConfig, enabled bool, version int, setting map[string]any) {
	require.NotNil(t, mc.Spec.Enabled)
	require.Equal(t, *mc.Spec.Enabled, enabled)
	require.Equal(t, mc.Spec.Version, version)
	require.Equal(t, mc.Spec.Settings, SettingsValues(setting))
}

// defaultRegistrySettings are the registry ModuleConfig settings of an installation whose
// configuration names no registry: the module managing the pull path from the public CE registry.
var defaultRegistrySettings = map[string]any{
	"mode": "Managed",
	"primary": map[string]any{
		"upstream": map[string]any{
			"scheme": "HTTPS",
			"host":   "registry.deckhouse.io",
			"path":   "/deckhouse/ce",
		},
	},
}

// moduleConfigNamed returns the ModuleConfig called name, failing the test when there is none.
func moduleConfigNamed(t *testing.T, mcs []*ModuleConfig, name string) *ModuleConfig {
	t.Helper()

	for _, mc := range mcs {
		if mc.GetName() == name {
			return mc
		}
	}
	require.Failf(t, "no ModuleConfig", "%q is not among the ModuleConfigs", name)
	return nil
}

func generateMetaConfigForDeckhouseConfigTest(t *testing.T, data map[string]any) *MetaConfig {
	return generateMetaConfig(t, configOverridesTemplate, data, false)
}

func generateMetaConfigForDeckhouseConfigTestWithErr(t *testing.T, data map[string]any) *MetaConfig {
	return generateMetaConfig(t, configOverridesTemplate, data, true)
}

// moduleWithoutSpec names a module the schema store knows but holds no
// openapi/config-values.yaml for. The repository has no such module of its own any more,
// so registerModuleWithoutSpec adds one to the store, the way loading a module directory
// without openapi does. The store is a process-wide singleton, so this cannot be done with
// a modules directory of the test's own.
const moduleWithoutSpec = "no-spec"

func registerModuleWithoutSpec(t *testing.T) {
	t.Helper()

	st := NewSchemaStore(&options.New().Global)
	st.mu.Lock()
	st.modulesCache[moduleWithoutSpec] = struct{}{}
	st.mu.Unlock()

	t.Cleanup(func() {
		st.mu.Lock()
		delete(st.modulesCache, moduleWithoutSpec)
		st.mu.Unlock()
	})
}

func TestModuleDeckhouseConfigRegistryOverrides(t *testing.T) {
	tpl := `
{{ with .enableCRI }}
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Static
podSubnetCIDR: 10.111.0.0/16
serviceSubnetCIDR: 10.222.0.0/16
kubernetesVersion: "Automatic"
clusterDomain: "cluster.local"
---
apiVersion: deckhouse.io/v1alpha1
# type of the configuration section
kind: StaticClusterConfiguration
# address space for the cluster's internal network
internalNetworkCIDRs:
- 192.168.199.0/24
{{- end }}
{{- with .manifests }}
	{{- range . }}
---
		{{- . }}
	{{- end }}
{{- end }}
`

	initConfig := `
apiVersion: deckhouse.io/v1
kind: InitConfiguration
deckhouse:
  imagesRepo: "r.example.com/test/"
  # registryDockerCfg: {"auths":{"r.example.com":{"username":"test-user","password":"test-password"}}}
  registryDockerCfg: eyJhdXRocyI6eyJyLmV4YW1wbGUuY29tIjp7InVzZXJuYW1lIjoidGVzdC11c2VyIiwicGFzc3dvcmQiOiJ0ZXN0LXBhc3N3b3JkIn19fQ==
  registryCA: "-----BEGIN CERTIFICATE-----"
  registryScheme: HTTPS
`
	moduleConfigDeckhouse := `
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: deckhouse
spec:
  enabled: true
  settings:
    bundle: Default
    logLevel: Info
    registry:
      mode: Unmanaged
      unmanaged:
        imagesRepo: r.example.com/test
        username: test-user
        password: test-password
        scheme: HTTPS
        ca: "-----BEGIN CERTIFICATE-----"
  version: 1
`
	assert := func(t *testing.T, tplCtx, expect map[string]any) {
		metaConfig := generateMetaConfig(t, tpl, tplCtx, false)
		installConfig, err := PrepareDeckhouseInstallConfig(t.Context(), metaConfig, &options.New().Global)
		require.NoError(t, err)
		require.Len(t, installConfig.ModuleConfigs, 1)
		assertModuleConfig(t, installConfig.ModuleConfigs[0], true, 1, expect)
	}

	t.Run("InitConfiguration -> always empty", func(t *testing.T) {
		t.Run("Without CRI (module disable) -> empty", func(t *testing.T) {
			assert(t,
				map[string]any{
					"enableCRI": false,
					"manifests": []string{initConfig},
				},
				map[string]any{
					"bundle":   "Default",
					"logLevel": "Info",
				})
		})
		t.Run("With CRI (module enable) -> empty", func(t *testing.T) {
			assert(t,
				map[string]any{
					"enableCRI": true,
					"manifests": []string{initConfig},
				},
				map[string]any{
					"bundle":   "Default",
					"logLevel": "Info",
				})
		})
	})
	t.Run("Default -> CE edition registry", func(t *testing.T) {
		t.Run("Without CRI (module disable) -> empty", func(t *testing.T) {
			assert(t,
				map[string]any{
					"enableCRI": false,
				},
				map[string]any{
					"bundle":   "Default",
					"logLevel": "Info",
				})
		})
		// Through the registry module, and nothing in the deckhouse ModuleConfig: its registry section
		// is the previous implementation's, which the current one takes for an unmanaged cluster.
		t.Run("With CRI (module enable) -> registry ModuleConfig, Managed from CE", func(t *testing.T) {
			metaConfig := generateMetaConfig(t, tpl, map[string]any{"enableCRI": true}, false)
			installConfig, err := PrepareDeckhouseInstallConfig(t.Context(), metaConfig, &options.New().Global)
			require.NoError(t, err)
			require.Len(t, installConfig.ModuleConfigs, 2)

			assertModuleConfig(t, moduleConfigNamed(t, installConfig.ModuleConfigs, "deckhouse"), true, 1, map[string]any{
				"bundle":   "Default",
				"logLevel": "Info",
			})
			assertModuleConfig(t, moduleConfigNamed(t, installConfig.ModuleConfigs, "registry"), true, 1, defaultRegistrySettings)
		})
	})
	t.Run("ModuleConfig Deckhouse", func(t *testing.T) {
		// The template emits the ClusterConfiguration only with enableCRI, and a
		// config with none declares no defaultCRI for dhctl to refuse.
		t.Run("Without ClusterConfiguration -> parsed, not refused", func(t *testing.T) {
			tplCtx := map[string]any{
				"enableCRI": false,
				"manifests": []string{moduleConfigDeckhouse},
			}
			_ = generateMetaConfig(t, tpl, tplCtx, false)
		})
		t.Run("With CRI (module enable) -> from moduleConfig", func(t *testing.T) {
			assert(t,
				map[string]any{
					"enableCRI": true,
					"manifests": []string{moduleConfigDeckhouse},
				},
				map[string]any{
					"bundle":   "Default",
					"logLevel": "Info",
					"registry": map[string]any{
						"mode": "Unmanaged",
						"unmanaged": map[string]any{
							"imagesRepo": "r.example.com/test",
							"username":   "test-user",
							"password":   "test-password",
							"scheme":     "HTTPS",
							"ca":         "-----BEGIN CERTIFICATE-----",
						},
					},
				})
		})
	})

	// Settings the installer derives from the registry ModuleConfig stay out of the deckhouse one:
	// the cluster is the current implementation's, and that section is the previous one's. Written,
	// it carried the upstream credential, and for a bundle installation — mode Local — it made every
	// later edit of the deckhouse ModuleConfig in a cloud cluster fail admission.
	t.Run("ModuleConfig registry -> no registry section", func(t *testing.T) {
		deckhouseSettings := func(t *testing.T, registryMC string) SettingsValues {
			metaConfig := generateMetaConfig(t, tpl, map[string]any{
				"enableCRI": true,
				"manifests": []string{registryMC},
			}, false)
			require.True(t, metaConfig.Registry.FromRegistryModule)

			installConfig, err := PrepareDeckhouseInstallConfig(t.Context(), metaConfig, &options.New().Global)
			require.NoError(t, err)
			for _, mc := range installConfig.ModuleConfigs {
				if mc.GetName() == "deckhouse" {
					return mc.Spec.Settings
				}
			}
			require.Fail(t, "no deckhouse ModuleConfig")
			return nil
		}
		expect := SettingsValues{"bundle": "Default", "logLevel": "Info"}

		t.Run("Managed with an upstream", func(t *testing.T) {
			require.Equal(t, expect, deckhouseSettings(t, `
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: registry
spec:
  enabled: true
  version: 1
  settings:
    mode: Managed
    primary:
      upstream:
        host: r.example.com
        path: /test
        auth:
          username: test-user
          password: test-password
    storage:
      cache: true
`))
		})
		t.Run("a registry section the user wrote is dropped", func(t *testing.T) {
			metaConfig := generateMetaConfig(t, tpl, map[string]any{
				"enableCRI": true,
				"manifests": []string{`
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: registry
spec:
  enabled: true
  version: 1
  settings:
    mode: Managed
    storage:
      cache: true
`, `
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: deckhouse
spec:
  enabled: true
  version: 1
  settings:
    bundle: Default
    logLevel: Info
    registry:
      mode: Direct
      direct:
        imagesRepo: r.example.com/test
        scheme: HTTPS
        license: a-license-that-must-not-reach-the-cluster
`},
			}, false)
			require.True(t, metaConfig.Registry.FromRegistryModule)
			require.False(t, metaConfig.Registry.FoldedFromDirect,
				"the section is folded, but the registry comes from the registry ModuleConfig")

			installConfig, err := PrepareDeckhouseInstallConfig(t.Context(), metaConfig, &options.New().Global)
			require.NoError(t, err)
			for _, mc := range installConfig.ModuleConfigs {
				if mc.GetName() == "deckhouse" {
					require.NotContains(t, mc.Spec.Settings, "registry")
					return
				}
			}
			require.Fail(t, "no deckhouse ModuleConfig")
		})
		t.Run("Managed from a bundle", func(t *testing.T) {
			require.Equal(t, expect, deckhouseSettings(t, `
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: registry
spec:
  enabled: true
  version: 1
  settings:
    mode: Managed
    storage:
      cache: true
`))
		})
	})
}

func TestModuleDeckhouseConfigOverridesAndMc(t *testing.T) {
	t.Run("Use default bundle and logLevel", func(t *testing.T) {
		metaConfig := generateMetaConfigForDeckhouseConfigTest(t, map[string]any{
			"moduleConfigs": `
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: common
spec:
  enabled: false
`,
		})

		iCfg, err := PrepareDeckhouseInstallConfig(t.Context(), metaConfig, &options.New().Global)
		require.NoError(t, err)

		require.Equal(t, iCfg.LogLevel, "Info")
		require.Equal(t, iCfg.Bundle, "Default")

		// common, the default registry and deckhouseCm
		require.Len(t, iCfg.ModuleConfigs, 3)

		deckhouseMC := moduleConfigNamed(t, iCfg.ModuleConfigs, "deckhouse")
		require.Contains(t, deckhouseMC.Spec.Settings, "bundle")
		require.Equal(t, deckhouseMC.Spec.Settings["bundle"], "Default")

		require.Contains(t, deckhouseMC.Spec.Settings, "logLevel")
		require.Equal(t, deckhouseMC.Spec.Settings["logLevel"], "Info")

		require.NotContains(t, deckhouseMC.Spec.Settings, "registry")
	})

	t.Run("Use bundle and logLevel from module config", func(t *testing.T) {
		metaConfig := generateMetaConfigForDeckhouseConfigTest(t, map[string]any{
			"moduleConfigs": `
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: deckhouse
spec:
  enabled: true
  settings:
    bundle: Minimal
    logLevel: Debug
  version: 1
`,
		})

		iCfg, err := PrepareDeckhouseInstallConfig(t.Context(), metaConfig, &options.New().Global)
		require.NoError(t, err)

		require.Equal(t, iCfg.LogLevel, "Debug")
		require.Equal(t, iCfg.Bundle, "Minimal")

		// deckhouse and the default registry
		require.Len(t, iCfg.ModuleConfigs, 2)
	})

	t.Run("Forbid to use configOverrides", func(t *testing.T) {
		generateMetaConfigForDeckhouseConfigTestWithErr(t, map[string]any{
			"configOverrides": `
configOverrides:
  istioEnabled: false
  global:
    modules:
      publicDomainTemplate: "%s.example.com"
  cniCiliumEnabled: true
  cniCilium:
    tunnelMode: VXLAN
  common:
    testString: aaaaa
`,
		})
	})

	t.Run("Forbid to use releaseChannel", func(t *testing.T) {
		generateMetaConfigForDeckhouseConfigTestWithErr(t, map[string]any{
			"releaseChannel": "Beta",
		})
	})

	t.Run("Forbid to use bundle", func(t *testing.T) {
		generateMetaConfigForDeckhouseConfigTestWithErr(t, map[string]any{
			"bundle": "Default",
		})
	})

	t.Run("Forbid to use logLevel", func(t *testing.T) {
		generateMetaConfigForDeckhouseConfigTestWithErr(t, map[string]any{
			"logLevel": "Info",
		})
	})

	t.Run("Correct parse module configs", func(t *testing.T) {
		metaConfig := generateMetaConfigForDeckhouseConfigTest(t, map[string]any{
			"moduleConfigs": `
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: deckhouse
spec:
  enabled: true
  settings:
    bundle: Minimal
    logLevel: Debug
  version: 1
---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: istio
spec:
  enabled: false
`,
		})

		iCfg, err := PrepareDeckhouseInstallConfig(t.Context(), metaConfig, &options.New().Global)
		require.NoError(t, err)

		require.Len(t, iCfg.ModuleConfigs, 3)

		assertModuleConfig(t, moduleConfigNamed(t, iCfg.ModuleConfigs, "deckhouse"), true, 1, map[string]any{
			"bundle":   "Minimal",
			"logLevel": "Debug",
		})

		assertModuleConfig(t, moduleConfigNamed(t, iCfg.ModuleConfigs, "istio"), false, 0, nil)

		assertModuleConfig(t, moduleConfigNamed(t, iCfg.ModuleConfigs, "registry"), true, 1, defaultRegistrySettings)
	})

	t.Run("Fail settings without version", func(t *testing.T) {
		metaConfig := generateMetaConfigForDeckhouseConfigTestWithErr(t, map[string]any{
			"moduleConfigs": `
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: deckhouse
spec:
  enabled: true
  settings:
    bundle: Minimal
    logLevel: Debug
---
`,
		})

		_, err := PrepareDeckhouseInstallConfig(t.Context(), metaConfig, &options.New().Global)
		require.Error(t, err)
	})

	t.Run("Fail with incorrect settings", func(t *testing.T) {
		metaConfig := generateMetaConfigForDeckhouseConfigTestWithErr(t, map[string]any{
			"moduleConfigs": `
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: deckhouse
spec:
  enabled: true
  settings:
    bundle: AAAAAAAAAAA
    logLevel: Debug
  version: 1
---
`,
		})

		_, err := PrepareDeckhouseInstallConfig(t.Context(), metaConfig, &options.New().Global)
		require.Error(t, err)
	})

	t.Run("Module without spec file should ok without settings", func(t *testing.T) {
		registerModuleWithoutSpec(t)
		metaConfig := generateMetaConfigForDeckhouseConfigTest(t, map[string]any{
			"moduleConfigs": `
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: ` + moduleWithoutSpec + `
spec:
  enabled: true
`,
		})

		iCfg, err := PrepareDeckhouseInstallConfig(t.Context(), metaConfig, &options.New().Global)
		require.NoError(t, err)

		require.Len(t, iCfg.ModuleConfigs, 3)

		assertModuleConfig(t, moduleConfigNamed(t, iCfg.ModuleConfigs, moduleWithoutSpec), true, 0, nil)
	})

	t.Run("Module without spec file should fail with settings", func(t *testing.T) {
		registerModuleWithoutSpec(t)
		metaConfig := generateMetaConfigForDeckhouseConfigTestWithErr(t, map[string]any{
			"moduleConfigs": `
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: ` + moduleWithoutSpec + `
spec:
  enabled: true
  version: 1
  settings:
    invalid: true
`,
		})

		_, err := PrepareDeckhouseInstallConfig(t.Context(), metaConfig, &options.New().Global)
		require.Error(t, err)
	})
}

// An external provider's ModuleConfig never reaches MetaConfig.ModuleConfigs: parseDocument files
// it under ResourcesYAML and recoverExternalProviderModuleConfig keeps it in a field of its own.
// The installer still has to see it - HasProviderModuleConfig gates the provider namespace and
// the d8-candi-cloud-provider-discovery-data Secret, which is the only source of discovery data
// the module has when there is no d8-provider-cluster-configuration.
func TestPrepareDeckhouseInstallConfigProviderModuleConfig(t *testing.T) {
	enabled := true
	const externalProviderResources = `
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: cloud-provider-dvp
spec:
  version: 1
  enabled: true
  source: deckhouse
  settings:
    nodes:
      parameters:
        layout: Standard
`

	deckhouseModuleConfig := func() *ModuleConfig {
		return &ModuleConfig{
			ObjectMeta: metav1.ObjectMeta{Name: "deckhouse"},
			Spec:       ModuleConfigSpec{Version: 1, Settings: SettingsValues{}},
		}
	}

	tests := []struct {
		name       string
		metaConfig *MetaConfig
		expect     bool
	}{
		{
			name: "external provider, recovered from ResourcesYAML",
			metaConfig: &MetaConfig{
				ProviderName:  "dvp",
				ModuleConfigs: []*ModuleConfig{deckhouseModuleConfig()},
				ResourcesYAML: externalProviderResources,
			},
			expect: true,
		},
		{
			name: "in-tree provider, parsed into ModuleConfigs",
			metaConfig: &MetaConfig{
				ProviderName: "dvp",
				ModuleConfigs: []*ModuleConfig{
					deckhouseModuleConfig(),
					{ObjectMeta: metav1.ObjectMeta{Name: CloudProviderModuleName("dvp")}, Spec: ModuleConfigSpec{Enabled: &enabled}},
				},
			},
			expect: true,
		},
		{
			name: "no provider ModuleConfig anywhere",
			metaConfig: &MetaConfig{
				ProviderName:  "dvp",
				ModuleConfigs: []*ModuleConfig{deckhouseModuleConfig()},
			},
			expect: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.NoError(t, tt.metaConfig.recoverExternalProviderModuleConfig())
			require.Equal(t, tt.expect, tt.metaConfig.HasProviderModuleConfig())

			installConfig, err := PrepareDeckhouseInstallConfig(t.Context(), tt.metaConfig, &options.New().Global)
			require.NoError(t, err)
			require.Equal(t, tt.expect, installConfig.HasProviderModuleConfig())
		})
	}
}

func TestReadVersionTagFallsBackToTheUnpackedCandi(t *testing.T) {
	const digest = "sha256:7777777777777777777777777777777777777777777777777777777777777777"

	stubEmbeddedDigests(t, `{"common": {"candi": "`+digest+`"}}`)

	downloadDir := t.TempDir()
	versionFile := filepath.Join(downloadDir, "candi@"+digest, "deckhouse", "version")
	require.NoError(t, os.MkdirAll(filepath.Dir(versionFile), 0o755))
	require.NoError(t, os.WriteFile(versionFile, []byte("v1.77.0\n"), 0o644))

	tag, ok := ReadVersionTagFromInstallerContainer(t.Context(), filepath.Join(t.TempDir(), "absent"), downloadDir)
	require.True(t, ok)
	require.Equal(t, "v1.77.0", tag)
}
