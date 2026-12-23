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
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"text/template"

	dhlog "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/logger"
	"github.com/Masterminds/sprig/v3"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/utils/ptr"

	"github.com/deckhouse/deckhouse/dhctl/pkg/app/options"
	validatev1 "github.com/deckhouse/deckhouse/go_lib/dhctl-provider-protocol/api/validate/v1"
	registry_const "github.com/deckhouse/deckhouse/go_lib/registry/const"
)

func TestEffectiveClusterPrefix(t *testing.T) {
	globalMC := func(prefix string) []*ModuleConfig {
		settings := SettingsValues{}
		if prefix != "" {
			settings["prefix"] = prefix
		}
		mc := &ModuleConfig{Spec: ModuleConfigSpec{Settings: settings}}
		mc.SetName("global")
		return []*ModuleConfig{mc}
	}

	tests := []struct {
		name        string
		moduleCfgs  []*ModuleConfig
		cloudPrefix string
		expected    string
		wantErr     string
	}{
		{name: "the two agree", moduleCfgs: globalMC("sameprefix"), cloudPrefix: "sameprefix", expected: "sameprefix"},
		{name: "global MC prefix unset falls back to cloud.prefix", moduleCfgs: globalMC(""), cloudPrefix: "cloudprefix", expected: "cloudprefix"},
		{name: "no global MC falls back to cloud.prefix", moduleCfgs: nil, cloudPrefix: "cloudprefix", expected: "cloudprefix"},
		{name: "only the global MC sets one", moduleCfgs: globalMC("mcprefix"), cloudPrefix: "", expected: "mcprefix"},
		{name: "neither set", moduleCfgs: globalMC(""), cloudPrefix: "", expected: ""},
		{
			// Resolved silently in favour of the ModuleConfig before, which left the cloud
			// objects named by one prefix and the modules reading the other.
			name:        "a mismatch is refused instead of resolved",
			moduleCfgs:  globalMC("mcprefix"),
			cloudPrefix: "cloudprefix",
			wantErr: `spec.settings.prefix in the "global" ModuleConfig is "mcprefix", the deprecated ClusterConfiguration.cloud.prefix is "cloudprefix". ` +
				`Keep the one the cluster was created with in the ModuleConfig and remove cloud.prefix from ClusterConfiguration`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cloud, err := json.Marshal(ClusterConfigCloudSpec{Provider: "Yandex", Prefix: tt.cloudPrefix})
			require.NoError(t, err)
			m := &MetaConfig{ClusterConfig: map[string]json.RawMessage{"cloud": cloud}, ModuleConfigs: tt.moduleCfgs}
			prefix, err := m.effectiveClusterPrefix()

			if tt.wantErr != "" {
				require.Error(t, err)
				require.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.expected, prefix)
		})
	}
}

func TestClusterConfigForInfrastructure(t *testing.T) {
	cloudPrefixOf := func(cc map[string]json.RawMessage) (string, bool) {
		raw, ok := cc["cloud"]
		if !ok {
			return "", false
		}
		var cloud map[string]any
		if err := json.Unmarshal(raw, &cloud); err != nil {
			return "", false
		}
		p, ok := cloud["prefix"].(string)
		return p, ok
	}

	t.Run("injects prefix into tfvars but leaves the persisted ClusterConfig untouched", func(t *testing.T) {
		m := &MetaConfig{
			ClusterType:   CloudClusterType,
			ClusterPrefix: "lysov-test",
			ClusterConfig: map[string]json.RawMessage{"cloud": json.RawMessage(`{"provider":"Yandex"}`)},
		}

		infra := m.clusterConfigForInfrastructure()

		// tfvars copy has the prefix (and preserves other cloud fields)...
		p, ok := cloudPrefixOf(infra)
		require.True(t, ok)
		require.Equal(t, "lysov-test", p)
		var infraCloud map[string]any
		require.NoError(t, json.Unmarshal(infra["cloud"], &infraCloud))
		require.Equal(t, "Yandex", infraCloud["provider"])

		// ...while the original (→ d8-cluster-configuration secret) has NO prefix.
		_, ok = cloudPrefixOf(m.ClusterConfig)
		require.False(t, ok, "m.ClusterConfig must not be mutated (secret stays clean)")
	})

	t.Run("global MC prefix overrides an existing cloud.prefix in tfvars only", func(t *testing.T) {
		m := &MetaConfig{
			ClusterType:   CloudClusterType,
			ClusterPrefix: "from-mc",
			ClusterConfig: map[string]json.RawMessage{"cloud": json.RawMessage(`{"provider":"AWS","prefix":"old"}`)},
		}
		infra := m.clusterConfigForInfrastructure()
		p, _ := cloudPrefixOf(infra)
		require.Equal(t, "from-mc", p)
		// original preserved verbatim
		orig, _ := cloudPrefixOf(m.ClusterConfig)
		require.Equal(t, "old", orig)
	})

	t.Run("static cluster returns config unchanged", func(t *testing.T) {
		m := &MetaConfig{
			ClusterType:   StaticClusterType,
			ClusterPrefix: "x",
			ClusterConfig: map[string]json.RawMessage{},
		}
		infra := m.clusterConfigForInfrastructure()
		_, ok := infra["cloud"]
		require.False(t, ok)
	})

	// OpenStack and HuaweiCloud layouts read var.clusterConfiguration.podSubnetCIDR (etc.) directly
	// and cannot read ModuleConfig; once a cluster migrates and the field is removed from
	// ClusterConfiguration, Terraform must still get the value the cluster actually runs with, or
	// every apply from then on hits an object with no such attribute at all.
	t.Run("resolves network parameters for Terraform even after they are removed from ClusterConfiguration", func(t *testing.T) {
		m := metaConfigWithNetwork(t,
			nil, // removed from ClusterConfiguration
			map[string]interface{}{
				"podSubnetCIDR":           "10.11.0.0/16",
				"serviceSubnetCIDR":       "10.22.0.0/16",
				"podSubnetNodeCIDRPrefix": "23",
			},
		)
		m.ClusterType = CloudClusterType
		m.ClusterConfig["cloud"] = json.RawMessage(`{"provider":"OpenStack"}`)

		infra := m.clusterConfigForInfrastructure()

		var podSubnetCIDR, serviceSubnetCIDR, podSubnetNodeCIDRPrefix string
		require.NoError(t, json.Unmarshal(infra["podSubnetCIDR"], &podSubnetCIDR))
		require.NoError(t, json.Unmarshal(infra["serviceSubnetCIDR"], &serviceSubnetCIDR))
		require.NoError(t, json.Unmarshal(infra["podSubnetNodeCIDRPrefix"], &podSubnetNodeCIDRPrefix))
		require.Equal(t, "10.11.0.0/16", podSubnetCIDR)
		require.Equal(t, "10.22.0.0/16", serviceSubnetCIDR)
		require.Equal(t, "23", podSubnetNodeCIDRPrefix)

		// The persisted ClusterConfig (→ the secret) must still not carry them.
		_, ok := m.ClusterConfig["podSubnetCIDR"]
		require.False(t, ok)
	})
}

func TestGetDNSAddress(t *testing.T) {
	tests := []struct {
		name   string
		cidr   string
		result string
	}{
		{
			"OK",
			"10.222.0.0/16",
			"10.222.0.10",
		},
		{
			"Bad CIDR",
			"bad cidr",
			"",
		},
		{
			"Tight Mask",
			"10.222.0.0/32",
			"",
		},
		{
			"Not from zero",
			"192.168.0.18/28",
			"192.168.0.26",
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			require.Equal(t, testCase.result, getDNSAddress(t.Context(), testCase.cidr))
		})
	}
}

const metaConfigTestsTemplate = `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Cloud
cloud:
  provider: Yandex
  prefix: cluster
podSubnetCIDR: 10.111.0.0/16
serviceSubnetCIDR: 10.222.0.0/16
kubernetesVersion: "Automatic"
clusterDomain: "cluster.local"
{{- if .proxy }}
proxy:
  {{- if .proxy.httpProxy }}
  httpProxy: {{ .proxy.httpProxy }}
  {{- end }}
  {{- if .proxy.httpsProxy }}
  httpsProxy: {{ .proxy.httpsProxy }}
  {{- end }}
  {{- if .proxy.noProxy }}
  noProxy:
    {{- range .proxy.noProxy }}
    - {{ . }}
    {{- end }}
  {{- end }}
{{- end }}
{{- with .initConfiguration }}
---
apiVersion: deckhouse.io/v1
kind: InitConfiguration
deckhouse:
	{{- with .imagesRepo }}
  imagesRepo: {{ . }}
	{{- end }}
	{{- with .registryDockerCfg }}
  registryDockerCfg: {{ . | b64enc }}
	{{- end }}
{{- end }}
---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: global
spec:
  version: 2
  enabled: true
  settings:
    modules:
      publicDomainTemplate: "%s.example.com"
---
apiVersion: deckhouse.io/v1
kind: YandexClusterConfiguration
layout: WithoutNAT
masterNodeGroup:
  replicas: 1
  instanceClass:
    cores: 4
    memory: 8192
    imageID: id
    diskSizeGB: 50
    externalIPAddresses:
      - Auto
nodeGroups:
  - name: node-group-1
    replicas: 2
    instanceClass:
      cores: 4
      memory: 8192
      imageID: id
      diskSizeGB: 50
      externalIPAddresses:
        - Auto
        - Auto
sshPublicKey: ssh-rsa AAAA
nodeNetworkCIDR: 10.100.0.0/21
provider:
  cloudID: idCloud
  folderID: idFolder
  serviceAccountJSON: |
    {
       "id": "id",
       "service_account_id": "saID",
       "created_at": "2020-01-01T00:00:00Z",
       "key_algorithm": "RSA_2048",
       "public_key": "publicKey",
       "private_key": "privateKey"
    }
{{- with .manifests }}
	{{- range . }}
---
		{{- . }}
	{{- end }}
{{- end }}
`

func renderTestConfig(data map[string]any, config string) string {
	t := template.New("testconfig_template").Funcs(sprig.TxtFuncMap())
	t, err := t.Parse(config)
	if err != nil {
		panic(err)
	}

	var tpl bytes.Buffer

	err = t.Execute(&tpl, data)
	if err != nil {
		panic(err)
	}

	return tpl.String()
}

func dockerCfgAuth(username, password string) string {
	auth := fmt.Sprintf("%s:%s", username, password)
	return base64.StdEncoding.EncodeToString([]byte(auth))
}

func generateDockerCfg(host, username, password string) string {
	return fmt.Sprintf(`{"auths":{"%s":{"auth":"%s"}}}`, host, dockerCfgAuth(username, password))
}

func generateOldDockerCfg(host string, username, password *string) string {
	res := map[string]any{
		"auths": map[string]any{
			host: make(map[string]any),
		},
	}

	if username != nil {
		err := unstructured.SetNestedField(res, *username, "auths", host, "username")
		if err != nil {
			panic(err)
		}
	}

	if password != nil {
		err := unstructured.SetNestedField(res, *password, "auths", host, "password")
		if err != nil {
			panic(err)
		}
	}

	auth, err := json.Marshal(res)
	if err != nil {
		panic(err)
	}

	return string(auth)
}

func generateMetaConfig(t *testing.T, template string, data map[string]any, hasErr bool) *MetaConfig {
	configData := renderTestConfig(data, template)

	cfg, err := ParseConfigFromData(t.Context(), configData, DummyValidatorProvider(), &options.New().Global)
	f := require.NoError
	if hasErr {
		f = require.Error
	}

	f(t, err)

	return cfg
}

func generateMetaConfigForMetaConfigTest(t *testing.T, data map[string]any) *MetaConfig {
	return generateMetaConfig(t, metaConfigTestsTemplate, data, false)
}

// Registry
func TestPrepareRegistry(t *testing.T) {
	t.Run("With CRI (module enable)", func(t *testing.T) {
		t.Run("InitConfig -> unmanaged && legacy", func(t *testing.T) {
			cfg := generateMetaConfigForMetaConfigTest(t, map[string]any{
				"initConfiguration": map[string]any{
					"imagesRepo":        "r.example.com/test/",
					"registryDockerCfg": generateDockerCfg("r.example.com", "a", "b"),
				},
			})
			require.Equal(t, true, cfg.Registry.LegacyMode)
			require.True(t, cfg.Registry.FromInitConfiguration)
			require.False(t, cfg.Registry.FoldedFromDirect)
			require.Equal(t, registry_const.ModeUnmanaged, cfg.Registry.Settings.Mode)
			registry := cfg.Registry.Settings.RemoteData
			require.Equal(t, "r.example.com/test", registry.ImagesRepo)
			require.Equal(t, registry_const.SchemeHTTPS, registry.Scheme)
			require.Equal(t, "a", registry.Username)
			require.Equal(t, "b", registry.Password)
			require.Equal(t, "", registry.CA)
		})
		// Commander's way of naming the registry. It installs as the InitConfiguration above, and is
		// recorded as folded: the preflight messages then point at registry.direct, which the user
		// wrote, and not at registry.unmanaged or InitConfiguration, which they did not.
		t.Run("ModuleConfig Deckhouse Direct -> folded into InitConfiguration && legacy", func(t *testing.T) {
			cfg := generateMetaConfigForMetaConfigTest(t, map[string]any{
				"manifests": []string{
					`
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: deckhouse
spec:
  enabled: true
  settings:
    registry:
      mode: Direct
      direct:
        imagesRepo: r.example.com/test
        scheme: HTTPS
  version: 1
`,
				},
			})
			require.Equal(t, true, cfg.Registry.LegacyMode)
			require.Equal(t, registry_const.ModeUnmanaged, cfg.Registry.Settings.Mode)
			require.True(t, cfg.Registry.FoldedFromDirect)
			require.False(t, cfg.Registry.FromInitConfiguration)
			require.Equal(t, "r.example.com/test", cfg.Registry.Settings.RemoteData.ImagesRepo)
		})
		// The installer adds the registry ModuleConfig, Managed from CE, and resolves it the way it
		// resolves one the user wrote: Direct for the installer, the agent on the first master, and
		// nothing written into the deckhouse ModuleConfig.
		t.Run("Default -> CE edition registry && registry module && not legacy", func(t *testing.T) {
			cfg := generateMetaConfigForMetaConfigTest(t, map[string]any{})
			require.True(t, cfg.RegistryDefaulted())
			require.NotNil(t, cfg.FindModuleConfig("registry"))
			require.Equal(t, false, cfg.Registry.LegacyMode)
			require.True(t, cfg.Registry.FromRegistryModule)
			require.True(t, cfg.Registry.AgentOwnsRuntime)
			require.False(t, cfg.Registry.StoreExpected)
			require.Equal(t, registry_const.ModeDirect, cfg.Registry.Settings.Mode)
			registry := cfg.Registry.Settings.RemoteData
			require.Equal(t, "registry.deckhouse.io/deckhouse/ce", registry.ImagesRepo)
			require.Equal(t, registry_const.SchemeHTTPS, registry.Scheme)
			require.Equal(t, "", registry.Password)
			require.Equal(t, "", registry.Username)
			require.Equal(t, "", registry.CA)
		})
		t.Run("ModuleConfig Deckhouse -> from moduleConfig && not legacy", func(t *testing.T) {
			cfg := generateMetaConfigForMetaConfigTest(t, map[string]any{
				"manifests": []string{
					`
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: deckhouse
spec:
  enabled: true
  settings:
    registry:
      mode: Unmanaged
      unmanaged:
        imagesRepo: r.example.com/test
        username: test-user
        password: test-password
        scheme: HTTPS
        ca: "-----BEGIN CERTIFICATE-----"
  version: 1
`,
				},
			})
			require.Equal(t, false, cfg.Registry.LegacyMode)
			require.False(t, cfg.Registry.FromInitConfiguration)
			require.False(t, cfg.Registry.FoldedFromDirect)
			require.Equal(t, registry_const.ModeUnmanaged, cfg.Registry.Settings.Mode)
			registry := cfg.Registry.Settings.RemoteData
			require.Equal(t, "r.example.com/test", registry.ImagesRepo)
			require.Equal(t, registry_const.SchemeHTTPS, registry.Scheme)
			require.Equal(t, "test-user", registry.Username)
			require.Equal(t, "test-password", registry.Password)
			require.Equal(t, "-----BEGIN CERTIFICATE-----", registry.CA)
		})
		// The mode the whole cluster is built from, not just the mode the installer pulls its own
		// images with. cfg.Registry is what the bashible context reads, and it decides whether the
		// steps that stand up the registry on the node run at all — with an Unmanaged answer here they
		// are skipped, the store stays empty, and Deckhouse never pulls. That is a cluster that
		// installs successfully and does not work, so it is asserted on the parsed configuration
		// rather than on the provider that produced it.
		//
		// Note the cluster in this template is a Cloud one: an installation from a bundle does not
		// depend on the cluster being static.
		t.Run("ModuleConfig registry, a cache with no upstream -> the cluster is built with a local registry", func(t *testing.T) {
			cfg := generateMetaConfigForMetaConfigTest(t, map[string]any{
				"manifests": []string{
					`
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
      size: 20Gi
      source:
        bundleRef: d8-mirror-bundle
        expectedDigests: 556
`,
				},
			})
			require.Equal(t, registry_const.ModeLocal, cfg.Registry.Settings.Mode,
				"a cache with nothing to fill it from over the network is an install from a bundle")
			require.True(t, cfg.Registry.IsLocal())
			require.Equal(t, registry_const.BundleImagesRepo, cfg.Registry.Settings.RemoteData.ImagesRepo,
				"the nodes must be pointed at the bundle registry the tunnel serves, not at an upstream they cannot reach")
		})
		t.Run("ModuleConfig registry, a cache with an upstream -> an ordinary install", func(t *testing.T) {
			cfg := generateMetaConfigForMetaConfigTest(t, map[string]any{
				"manifests": []string{
					`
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
        scheme: HTTPS
        host: registry.deckhouse.io
        path: /deckhouse/ce
    storage:
      cache: true
      size: 20Gi
`,
				},
			})
			require.NotEqual(t, registry_const.ModeLocal, cfg.Registry.Settings.Mode,
				"an upstream is a source of images, so nothing here says bundle")
		})
	})

	// The previous implementation cannot be installed from this release. Refused in the parse that
	// every installation and render goes through, on a static cluster as well as a cloud one: static
	// was where these modes used to be accepted.
	//
	// Refused for commander's converge, check (which runs as converge) and destroy too: nothing in
	// this release acts on these modes, so resources that still name them are refused with the same
	// message rather than converged as some other mode.
	t.Run("ModuleConfig Deckhouse, the previous implementation's modes", func(t *testing.T) {
		const staticCluster = `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Static
podSubnetCIDR: 10.111.0.0/16
serviceSubnetCIDR: 10.222.0.0/16
kubernetesVersion: "Automatic"
clusterDomain: "cluster.local"
`
		modes := map[string]string{
			"Proxy": `      mode: Proxy
      proxy:
        imagesRepo: r.example.com/test
        scheme: HTTPS
`,
			"Local": "      mode: Local\n",
		}

		for mode, registry := range modes {
			deckhouseMC := `
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: deckhouse
spec:
  enabled: true
  version: 1
  settings:
    registry:
` + registry

			clusters := map[string]string{
				"cloud":  renderTestConfig(map[string]any{"manifests": []string{deckhouseMC}}, metaConfigTestsTemplate),
				"static": staticCluster + "---\n" + deckhouseMC,
			}

			for cluster, configData := range clusters {
				for _, operation := range []string{
					"",
					string(validatev1.OperationBootstrap),
					string(validatev1.OperationConverge),
					string(validatev1.OperationDestroy),
				} {
					t.Run(fmt.Sprintf("%s, %s cluster, operation %q -> refused", mode, cluster, operation), func(t *testing.T) {
						_, err := ParseConfigFromData(t.Context(), configData, DummyValidatorProvider(), &options.New().Global,
							ValidateOptionOperation(operation))
						require.Error(t, err)
						require.Contains(t, err.Error(), "belongs to the previous registry implementation")
					})
				}
			}
		}
	})

	// The resources of an installation are parsed with the rest of its configuration, and they can
	// carry another copy of the deckhouse ModuleConfig. The installation reads its registry from the
	// first copy only, and the installer applies every copy, so Proxy or Local in any later one is
	// refused here, before anything is created, and not by the cluster at the end of the bootstrap.
	t.Run("ModuleConfig Deckhouse, the previous implementation's modes in a later copy", func(t *testing.T) {
		const staticCluster = `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Static
podSubnetCIDR: 10.111.0.0/16
serviceSubnetCIDR: 10.222.0.0/16
kubernetesVersion: "Automatic"
clusterDomain: "cluster.local"
`
		deckhouseMC := func(settings string) string {
			return `
---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: deckhouse
spec:
  enabled: true
  version: 1
  settings:
` + settings
		}
		withoutRegistry := deckhouseMC("    bundle: Default\n")
		direct := deckhouseMC(`    registry:
      mode: Direct
      direct:
        imagesRepo: r.example.com/test
        scheme: HTTPS
`)

		for mode, registry := range map[string]string{
			"Proxy": "    registry:\n      mode: Proxy\n      proxy:\n        imagesRepo: r.example.com/test\n        scheme: HTTPS\n",
			"Local": "    registry:\n      mode: Local\n",
		} {
			refused := deckhouseMC(registry)
			for name, configData := range map[string]string{
				"second of two":                   staticCluster + withoutRegistry + refused,
				"between two":                     staticCluster + withoutRegistry + refused + withoutRegistry,
				"after one that names a registry": staticCluster + direct + refused,
			} {
				t.Run(mode+", "+name, func(t *testing.T) {
					_, err := ParseConfigFromData(t.Context(), configData, DummyValidatorProvider(), &options.New().Global,
						ValidateOptionOperation(string(validatev1.OperationBootstrap)))
					require.Error(t, err)
					require.Contains(t, err.Error(), `registry.mode "`+mode+`"`)
					require.Contains(t, err.Error(), "belongs to the previous registry implementation")
				})
			}
		}

		t.Run("copies without these modes are accepted", func(t *testing.T) {
			_, err := ParseConfigFromData(t.Context(), staticCluster+withoutRegistry+direct+withoutRegistry,
				DummyValidatorProvider(), &options.New().Global,
				ValidateOptionOperation(string(validatev1.OperationBootstrap)))
			require.NoError(t, err)
		})
	})

	// A managed cluster (EKS) carries no ClusterConfiguration, so there is no defaultCRI to
	// read. The config is built here instead of parsed from a document: the schema store the
	// parse path needs is not available in this package's tests.
	t.Run("Without ClusterConfiguration", func(t *testing.T) {
		deckhouseMC := &ModuleConfig{Spec: ModuleConfigSpec{
			Version: 1,
			Settings: SettingsValues{"registry": map[string]any{
				"mode": "Unmanaged",
				"unmanaged": map[string]any{
					"imagesRepo": "r.example.com/test",
					"scheme":     "HTTPS",
				},
			}},
		}}
		deckhouseMC.SetName("deckhouse")

		cfg := &MetaConfig{ModuleConfigs: []*ModuleConfig{deckhouseMC}}
		cfg, err := cfg.Prepare(t.Context(), DummyValidatorProvider())
		require.NoError(t, err)
		require.False(t, cfg.HasClusterConfiguration())
		require.Equal(t, registry_const.ModeUnmanaged, cfg.Registry.Settings.Mode)
		require.Equal(t, "r.example.com/test", cfg.Registry.Settings.RemoteData.ImagesRepo)
	})
}

func TestEnrichProxyData(t *testing.T) {
	t.Run("proxy config is absent", func(t *testing.T) {
		cfg := generateMetaConfigForMetaConfigTest(t, map[string]any{})

		p, err := cfg.EnrichProxyData()
		require.NoError(t, err)

		require.Equal(t, p, map[string]any(nil))
	})

	t.Run("proxy config is present, httpProxy is set", func(t *testing.T) {
		cfg := generateMetaConfigForMetaConfigTest(t, map[string]any{
			"proxy": map[string]any{
				"httpProxy": "http://1.2.3.4",
			},
		})

		p, err := cfg.EnrichProxyData()
		require.NoError(t, err)

		require.Equal(t, p, map[string]any{
			"httpProxy": "http://1.2.3.4",
			"noProxy":   []string{"127.0.0.1", "169.254.169.254", "cluster.local", "10.111.0.0/16", "10.222.0.0/16"},
		})
	})

	t.Run("proxy config is present, httpsProxy is set", func(t *testing.T) {
		cfg := generateMetaConfigForMetaConfigTest(t, map[string]any{
			"proxy": map[string]any{
				"httpsProxy": "https://2.3.4.5",
			},
		})

		p, err := cfg.EnrichProxyData()
		require.NoError(t, err)

		require.Equal(t, p, map[string]any{
			"httpsProxy": "https://2.3.4.5",
			"noProxy":    []string{"127.0.0.1", "169.254.169.254", "cluster.local", "10.111.0.0/16", "10.222.0.0/16"},
		})
	})

	t.Run("proxy config is present, all options is set", func(t *testing.T) {
		cfg := generateMetaConfigForMetaConfigTest(t, map[string]any{
			"proxy": map[string]any{
				"httpProxy":  "http://1.2.3.4",
				"httpsProxy": "https://2.3.4.5",
				"noProxy":    []string{"example.com", ".example.com"},
			},
		})

		p, err := cfg.EnrichProxyData()
		require.NoError(t, err)

		require.Equal(t, p, map[string]any{
			"httpProxy":  "http://1.2.3.4",
			"httpsProxy": "https://2.3.4.5",
			"noProxy":    []string{"example.com", ".example.com", "127.0.0.1", "169.254.169.254", "cluster.local", "10.111.0.0/16", "10.222.0.0/16"},
		})
	})

	// The two CIDRs are being migrated to ModuleConfig control-plane-manager; noProxy must exclude
	// the value the control plane actually runs with, not a stale/deprecated ClusterConfiguration
	// field, or in-cluster traffic would go through the proxy on a migrated cluster.
	t.Run("ModuleConfig network settings win over ClusterConfiguration", func(t *testing.T) {
		cfg := metaConfigWithNetwork(t,
			map[string]string{
				"clusterDomain":     "cluster.local",
				"podSubnetCIDR":     "10.111.0.0/16",
				"serviceSubnetCIDR": "10.222.0.0/16",
			},
			map[string]interface{}{
				"podSubnetCIDR":     "10.11.0.0/16",
				"serviceSubnetCIDR": "10.22.0.0/16",
			},
		)
		cfg.ClusterConfig["proxy"] = json.RawMessage(`{"httpProxy":"http://1.2.3.4"}`)

		p, err := cfg.EnrichProxyData()
		require.NoError(t, err)

		require.Equal(t, map[string]any{
			"httpProxy": "http://1.2.3.4",
			"noProxy":   []string{"127.0.0.1", "169.254.169.254", "cluster.local", "10.11.0.0/16", "10.22.0.0/16"},
		}, p)
	})
}

func TestConfigForBashibleBundleTemplateClusterMasterEndpoints(t *testing.T) {
	cfg := generateMetaConfigForMetaConfigTest(t, map[string]any{})
	mingetPath := filepath.Join(t.TempDir(), "minget")
	require.NoError(t, os.WriteFile(mingetPath, []byte("test-minget"), 0o600))
	t.Setenv("DHCTL_MINGET_PATH", mingetPath)
	cfg.ClusterMasterEndpoints = []ClusterMasterEndpoint{
		{
			Address:                "127.0.0.1",
			KubeAPIPort:            6443,
			RPPServerPort:          5444,
			RPPBootstrapServerPort: defaultClusterMasterRPPBootstrapServerPort,
		},
	}

	data, err := cfg.ConfigForBashibleBundleTemplate(t.Context(), "10.0.0.2")
	require.NoError(t, err)

	endpoints, ok := data["clusterMasterEndpoints"].([]map[string]any)
	require.True(t, ok)
	require.Len(t, endpoints, 1)
	require.Equal(t, map[string]any{
		"address":                "127.0.0.1",
		"kubeApiPort":            6443,
		"rppServerPort":          5444,
		"rppBootstrapServerPort": defaultClusterMasterRPPBootstrapServerPort,
	}, endpoints[0])
	require.Equal(t, []string{"127.0.0.1:6443"}, data["clusterMasterKubeAPIEndpoints"])
	require.Equal(t, []string{"http://127.0.0.1:5444"}, data["clusterMasterRPPAddresses"])
	require.Equal(t, []string{fmt.Sprintf("127.0.0.1:%d", defaultClusterMasterRPPBootstrapServerPort)}, data["clusterMasterRPPBootstrapAddresses"])
}

func TestConfigForBashibleBundleTemplateDefaultClusterMasterEndpoints(t *testing.T) {
	cfg := generateMetaConfigForMetaConfigTest(t, map[string]any{})
	mingetPath := filepath.Join(t.TempDir(), "minget")
	expectedMingetBytes := []byte("test-minget")
	require.NoError(t, os.WriteFile(mingetPath, expectedMingetBytes, 0o600))
	t.Setenv("DHCTL_MINGET_PATH", mingetPath)

	data, err := cfg.ConfigForBashibleBundleTemplate(t.Context(), "10.0.0.2")
	require.NoError(t, err)

	endpoints, ok := data["clusterMasterEndpoints"].([]map[string]any)
	require.True(t, ok)
	require.Len(t, endpoints, 1)
	require.Equal(t, map[string]any{
		"address":                "127.0.0.1",
		"rppServerPort":          5444,
		"rppBootstrapServerPort": defaultClusterMasterRPPBootstrapServerPort,
	}, endpoints[0])
	require.Empty(t, data["clusterMasterKubeAPIEndpoints"])
	require.Equal(t, []string{"http://127.0.0.1:5444"}, data["clusterMasterRPPAddresses"])
	require.Equal(t, []string{fmt.Sprintf("127.0.0.1:%d", defaultClusterMasterRPPBootstrapServerPort)}, data["clusterMasterRPPBootstrapAddresses"])

	mingetB64, ok := data["mingetB64"].(string)
	require.True(t, ok)
	require.NotEmpty(t, mingetB64)

	// Gzipped: the script it goes into is the cloud-init user data of cloud nodes, which EC2 caps.
	gzipped, err := base64.StdEncoding.DecodeString(mingetB64)
	require.NoError(t, err)
	zr, err := gzip.NewReader(bytes.NewReader(gzipped))
	require.NoError(t, err)
	mingetBytes, err := io.ReadAll(zr)
	require.NoError(t, err)
	require.Equal(t, expectedMingetBytes, mingetBytes)
}

// Raw pins test source precedence, not membership in the current schema enum.
func TestKubernetesVersionResolution(t *testing.T) {
	mustRaw := func(v string) json.RawMessage {
		b, err := json.Marshal(v)
		require.NoError(t, err)
		return b
	}
	// An empty version models "the setting is absent", which is what the schema allows —
	// kubernetesVersion is an enum without "" in it, so it can never be stored empty.
	cpm := func(version string) *ModuleConfig {
		settings := SettingsValues{}
		if version != "" {
			settings["kubernetesVersion"] = version
		}
		mc := &ModuleConfig{
			Spec: ModuleConfigSpec{
				Enabled:  boolPtr(true),
				Version:  3,
				Settings: settings,
			},
		}
		mc.SetName("control-plane-manager")
		return mc
	}

	t.Run("ModuleConfig wins over ClusterConfiguration", func(t *testing.T) {
		m := &MetaConfig{
			ClusterConfig: map[string]json.RawMessage{"kubernetesVersion": mustRaw("1.33")},
			ModuleConfigs: []*ModuleConfig{cpm("1.35")},
		}
		require.Equal(t, "1.35", m.kubernetesVersionRaw())

		ccm, err := m.ClusterConfigMap()
		require.NoError(t, err)
		require.Equal(t, "1.35", ccm["kubernetesVersion"])
	})

	t.Run("ModuleConfig only when ClusterConfiguration omits the field", func(t *testing.T) {
		m := &MetaConfig{
			ClusterConfig: map[string]json.RawMessage{},
			ModuleConfigs: []*ModuleConfig{cpm("1.34")},
		}
		require.Equal(t, "1.34", m.kubernetesVersionRaw())

		ccm, err := m.ClusterConfigMap()
		require.NoError(t, err)
		require.Equal(t, "1.34", ccm["kubernetesVersion"])
	})

	t.Run("ModuleConfig Automatic is not a sentinel and does not override ClusterConfiguration", func(t *testing.T) {
		// Automatic is legal only in ClusterConfiguration. In ModuleConfig the enum rejects it, so
		// this predicate must not quietly accept it either — a value the schema refuses must never
		// take on meaning here.
		m := &MetaConfig{
			ClusterConfig: map[string]json.RawMessage{"kubernetesVersion": mustRaw("1.33")},
			ModuleConfigs: []*ModuleConfig{cpm("Automatic")},
		}
		require.Equal(t, "Automatic", m.kubernetesVersionRaw())
	})

	t.Run("ModuleConfig Default overrides a pinned ClusterConfiguration and starts on the default", func(t *testing.T) {
		// Presence of the setting decides which document owns the version: an explicit Default
		// means bootstrap starts on the same version Deckhouse will target afterwards.
		m := &MetaConfig{
			ClusterConfig: map[string]json.RawMessage{"kubernetesVersion": mustRaw("1.33")},
			ModuleConfigs: []*ModuleConfig{cpm("Default")},
		}
		require.Equal(t, "", m.kubernetesVersionRaw())

		ccm, err := m.ClusterConfigMap()
		require.NoError(t, err)
		require.Equal(t, DefaultKubernetesVersion, ccm["kubernetesVersion"])
	})

	t.Run("ModuleConfig Default overrides a pinned ClusterConfiguration", func(t *testing.T) {
		m := &MetaConfig{
			ClusterConfig: map[string]json.RawMessage{"kubernetesVersion": mustRaw("1.33")},
			ModuleConfigs: []*ModuleConfig{cpm("Default")},
		}
		require.Equal(t, "", m.kubernetesVersionRaw())

		ccm, err := m.ClusterConfigMap()
		require.NoError(t, err)
		require.Equal(t, DefaultKubernetesVersion, ccm["kubernetesVersion"])
	})

	t.Run("unset ModuleConfig defers to pinned ClusterConfiguration", func(t *testing.T) {
		m := &MetaConfig{
			ClusterConfig: map[string]json.RawMessage{"kubernetesVersion": mustRaw("1.33")},
			ModuleConfigs: []*ModuleConfig{cpm("")},
		}
		require.Equal(t, "1.33", m.kubernetesVersionRaw())

		ccm, err := m.ClusterConfigMap()
		require.NoError(t, err)
		require.Equal(t, "1.33", ccm["kubernetesVersion"])
	})

	t.Run("unset falls back to DefaultKubernetesVersion", func(t *testing.T) {
		m := &MetaConfig{ClusterConfig: map[string]json.RawMessage{}}
		ccm, err := m.ClusterConfigMap()
		require.NoError(t, err)
		require.Equal(t, DefaultKubernetesVersion, ccm["kubernetesVersion"])
	})

	t.Run("Automatic in ClusterConfiguration with Default in ModuleConfig falls back to DefaultKubernetesVersion", func(t *testing.T) {
		m := &MetaConfig{
			ClusterConfig: map[string]json.RawMessage{"kubernetesVersion": mustRaw("Automatic")},
			ModuleConfigs: []*ModuleConfig{cpm("Default")},
		}
		require.Equal(t, "", m.kubernetesVersionRaw())

		ccm, err := m.ClusterConfigMap()
		require.NoError(t, err)
		require.Equal(t, DefaultKubernetesVersion, ccm["kubernetesVersion"])
	})
}

func boolPtr(v bool) *bool { return &v }

func TestMetaConfig_DeepCopy_PreservesValidateInputs(t *testing.T) {
	src := &MetaConfig{
		DownloadRootDir:  "/tmp/dl",
		VersionFilePath:  "/tmp/v.yaml",
		ResourcesYAML:    "kind: X\n",
		ModuleConfigs:    []*ModuleConfig{{Spec: ModuleConfigSpec{Settings: SettingsValues{"k": "v"}}}},
		Images:           imagesDigests{"a": map[string]interface{}{"b": "c"}},
		VersionMap:       map[string]interface{}{"k": "v"},
		InstallerVersion: "1.2.3",
		ShowProgress:     true,
	}
	src.ModuleConfigs[0].SetName("x")

	cp := src.DeepCopy()

	require.Equal(t, src.DownloadRootDir, cp.DownloadRootDir)
	require.Equal(t, src.VersionFilePath, cp.VersionFilePath)
	require.Equal(t, src.ResourcesYAML, cp.ResourcesYAML)
	require.Equal(t, src.InstallerVersion, cp.InstallerVersion)
	require.True(t, cp.ShowProgress)
	require.Len(t, cp.ModuleConfigs, 1)
	require.Equal(t, "x", cp.ModuleConfigs[0].GetName())
	require.Equal(t, "v", cp.VersionMap["k"])
	require.Equal(t, "c", cp.Images["a"]["b"])
}

func TestMetaConfig_DeepCopy_CloudProviderVarsIsDeep(t *testing.T) {
	src := &MetaConfig{
		CloudProviderVars: &CloudProviderVars{
			Settings:   map[string]interface{}{"k": "v"},
			NodeGroups: map[string]map[string]interface{}{"ng": {"replicas": 1}},
		},
	}
	cp := src.DeepCopy()

	cp.CloudProviderVars.Settings["k"] = "mutated"
	cp.CloudProviderVars.NodeGroups["ng"]["replicas"] = 99

	require.Equal(t, "v", src.CloudProviderVars.Settings["k"])
	require.Equal(t, 1, src.CloudProviderVars.NodeGroups["ng"]["replicas"])
}

func TestApplyModuleConfigSettings_TakesFullModuleConfig(t *testing.T) {
	settings := SettingsValues{"masterPool": map[string]interface{}{"replicas": 3}}
	enabled := true
	mc := &ModuleConfig{Spec: ModuleConfigSpec{Version: 2, Settings: settings, Enabled: &enabled}}
	mc.SetName("cloud-provider-dvp")

	m := &MetaConfig{
		ProviderName:  "dvp",
		ModuleConfigs: []*ModuleConfig{mc},
	}

	require.NoError(t, m.applyCloudProviderModuleSettings())

	require.NotNil(t, m.CloudProviderVars)
	spec, ok := m.CloudProviderVars.Settings["spec"].(map[string]interface{})
	require.True(t, ok, "expected spec object in CloudProviderVars.Settings")
	require.Equal(t, float64(2), spec["version"])
	specSettings, ok := spec["settings"].(map[string]interface{})
	require.True(t, ok)
	masterPool, ok := specSettings["masterPool"].(map[string]interface{})
	require.True(t, ok)
	require.Equal(t, float64(3), masterPool["replicas"])
}

func TestApplyModuleConfigSettings_SkipsModuleConfigWithoutEnabled(t *testing.T) {
	settings := SettingsValues{"storageClass": map[string]interface{}{"default": "network-ssd"}}
	mc := &ModuleConfig{Spec: ModuleConfigSpec{Version: 1, Settings: settings}}
	mc.SetName("cloud-provider-yandex")

	m := &MetaConfig{
		ProviderName:  "yandex",
		ModuleConfigs: []*ModuleConfig{mc},
	}

	require.False(t, m.HasProviderModuleConfig())
	require.NoError(t, m.applyCloudProviderModuleSettings())
	require.Nil(t, m.CloudProviderVars)
}

func TestApplyModuleConfigSettings_ForwardsModuleConfigWithoutSettings(t *testing.T) {
	mc := &ModuleConfig{Spec: ModuleConfigSpec{Enabled: boolPtr(true)}}
	mc.SetName("cloud-provider-dvp")

	m := &MetaConfig{
		ProviderName:  "dvp",
		ModuleConfigs: []*ModuleConfig{mc},
	}

	require.NoError(t, m.applyCloudProviderModuleSettings())

	require.NotNil(t, m.CloudProviderVars)
	spec, ok := m.CloudProviderVars.Settings["spec"].(map[string]interface{})
	require.True(t, ok, "expected spec object in CloudProviderVars.Settings")
	require.Equal(t, true, spec["enabled"])
	require.NotContains(t, spec, "settings")
}

func TestApplyModuleConfigSettings_NonEmptyOverlayWinsOverEmpty(t *testing.T) {
	settings := SettingsValues{"masterPool": map[string]interface{}{"replicas": 3}}

	t.Run("empty then non-empty", func(t *testing.T) {
		empty := &ModuleConfig{Spec: ModuleConfigSpec{Enabled: boolPtr(true)}}
		empty.SetName("cloud-provider-dvp")
		full := &ModuleConfig{Spec: ModuleConfigSpec{Version: 2, Settings: settings}}
		full.SetName("cloud-provider-dvp")

		m := &MetaConfig{
			ProviderName:  "dvp",
			ModuleConfigs: []*ModuleConfig{empty, full},
		}

		require.NoError(t, m.applyCloudProviderModuleSettings())

		spec := m.CloudProviderVars.Settings["spec"].(map[string]interface{})
		specSettings, ok := spec["settings"].(map[string]interface{})
		require.True(t, ok)
		masterPool := specSettings["masterPool"].(map[string]interface{})
		require.Equal(t, float64(3), masterPool["replicas"])
	})

	t.Run("non-empty then empty", func(t *testing.T) {
		full := &ModuleConfig{Spec: ModuleConfigSpec{Version: 2, Settings: settings}}
		full.SetName("cloud-provider-dvp")
		empty := &ModuleConfig{Spec: ModuleConfigSpec{Enabled: boolPtr(true)}}
		empty.SetName("cloud-provider-dvp")

		m := &MetaConfig{
			ProviderName:  "dvp",
			ModuleConfigs: []*ModuleConfig{full, empty},
		}

		require.NoError(t, m.applyCloudProviderModuleSettings())

		spec := m.CloudProviderVars.Settings["spec"].(map[string]interface{})
		specSettings, ok := spec["settings"].(map[string]interface{})
		require.True(t, ok)
		masterPool := specSettings["masterPool"].(map[string]interface{})
		require.Equal(t, float64(3), masterPool["replicas"])
	})
}

func TestApplyModuleConfigSettings_DisabledDuplicateWithoutSettingsDoesNotShadowEnabled(t *testing.T) {
	enabled := &ModuleConfig{Spec: ModuleConfigSpec{Enabled: boolPtr(true)}}
	enabled.SetName("cloud-provider-dvp")
	disabled := &ModuleConfig{Spec: ModuleConfigSpec{Enabled: boolPtr(false)}}
	disabled.SetName("cloud-provider-dvp")

	m := &MetaConfig{
		ProviderName:  "dvp",
		ModuleConfigs: []*ModuleConfig{enabled, disabled},
	}

	require.NoError(t, m.applyCloudProviderModuleSettings())

	spec := m.CloudProviderVars.Settings["spec"].(map[string]interface{})
	require.Equal(t, true, spec["enabled"], "the enabled ModuleConfig must be forwarded, not the later disabled duplicate")
}

func TestApplyModuleConfigSettings_UnrelatedModuleNameIsIgnored(t *testing.T) {
	mc := &ModuleConfig{Spec: ModuleConfigSpec{Enabled: boolPtr(true)}}
	mc.SetName("cloud-provider-aws")

	m := &MetaConfig{
		ProviderName:  "dvp",
		ModuleConfigs: []*ModuleConfig{mc},
	}

	require.NoError(t, m.applyCloudProviderModuleSettings())

	require.Nil(t, m.CloudProviderVars)
}

func TestApplyModuleConfigSettings_ForwardsExternalProviderModuleConfigWithoutSettings(t *testing.T) {
	mc := &ModuleConfig{Spec: ModuleConfigSpec{Enabled: boolPtr(true)}}
	mc.SetName("cloud-provider-dvp")

	m := &MetaConfig{
		ProviderName:                 "dvp",
		externalProviderModuleConfig: mc,
	}

	require.NoError(t, m.applyCloudProviderModuleSettings())

	require.NotNil(t, m.CloudProviderVars)
	spec, ok := m.CloudProviderVars.Settings["spec"].(map[string]interface{})
	require.True(t, ok, "expected spec object in CloudProviderVars.Settings")
	require.Equal(t, true, spec["enabled"])
	require.NotContains(t, spec, "settings")
}

func TestApplyModuleConfigSettingsForwardsLegacyDVPSourceOnlyMarker(t *testing.T) {
	mc := &ModuleConfig{Spec: ModuleConfigSpec{Enabled: boolPtr(true), Source: "deckhouse"}}
	mc.APIVersion = "deckhouse.io/v1alpha1"
	mc.Kind = "ModuleConfig"
	mc.SetName("cloud-provider-dvp")

	m := &MetaConfig{
		ProviderName:          "dvp",
		ProviderClusterConfig: map[string]json.RawMessage{"layout": json.RawMessage(`"Standard"`)},
		ModuleConfigs:         []*ModuleConfig{mc},
	}

	require.True(t, m.HasLegacyProviderConfig())
	require.False(t, m.HasProviderModuleConfig())
	require.False(t, m.HasProviderNodeSettings())
	require.NoError(t, m.applyCloudProviderModuleSettings())

	require.NotNil(t, m.CloudProviderVars)
	require.Equal(t, "ModuleConfig", m.CloudProviderVars.Settings["kind"])
	metadata, ok := m.CloudProviderVars.Settings["metadata"].(map[string]interface{})
	require.True(t, ok)
	require.Equal(t, "cloud-provider-dvp", metadata["name"])
	spec, ok := m.CloudProviderVars.Settings["spec"].(map[string]interface{})
	require.True(t, ok)
	require.Equal(t, true, spec["enabled"])
	require.Equal(t, "deckhouse", spec["source"])
	require.NotContains(t, spec, "settings")
}

// mcFlowResources mirrors a DVP bootstrap config: the CloudPermanent node
// groups live in the resources documents, not in a ProviderClusterConfiguration.
const mcFlowResources = `
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: master
spec:
  nodeType: CloudPermanent
  cloudInstances:
    minPerZone: 3
    classReference:
      kind: DVPInstanceClass
      name: master-dvp
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: worker
spec:
  nodeType: CloudPermanent
  cloudInstances:
    minPerZone: 2
    classReference:
      kind: DVPInstanceClass
      name: worker-dvp
  nodeTemplate:
    labels:
      node-role: worker
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: system
spec:
  nodeType: CloudPermanent
  cloudInstances:
    minPerZone: 1
    classReference:
      kind: DVPInstanceClass
      name: worker-dvp
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: ephemeral
spec:
  nodeType: CloudEphemeral
  cloudInstances:
    minPerZone: 5
    maxPerZone: 7
    classReference:
      kind: DVPInstanceClass
      name: worker-dvp
`

func cloudMetaConfig(resourcesYAML string) *MetaConfig {
	return &MetaConfig{
		ClusterConfig: map[string]json.RawMessage{
			"clusterType":       json.RawMessage(`"Cloud"`),
			"serviceSubnetCIDR": json.RawMessage(`"10.222.0.0/16"`),
			"clusterDomain":     json.RawMessage(`"cluster.local"`),
			"cloud":             json.RawMessage(`{"provider":"DVP","prefix":"test"}`),
		},
		ResourcesYAML: resourcesYAML,
	}
}

func TestPrepareDerivesNodeGroupsFromResources(t *testing.T) {
	m, err := cloudMetaConfig(mcFlowResources).Prepare(t.Context(), DummyValidatorProvider())
	require.NoError(t, err)

	require.Equal(t, 3, m.MasterNodeGroupSpec.Replicas)

	require.Len(t, m.TerraNodeGroupSpecs, 2, "master is not a terra node group, CloudEphemeral is not provisioned by dhctl")
	require.Equal(t, "system", m.TerraNodeGroupSpecs[0].Name)
	require.Equal(t, 1, m.TerraNodeGroupSpecs[0].Replicas)
	require.Equal(t, "worker", m.TerraNodeGroupSpecs[1].Name)
	require.Equal(t, 2, m.TerraNodeGroupSpecs[1].Replicas)
	require.Equal(t, map[string]interface{}{"labels": map[string]interface{}{"node-role": "worker"}}, m.TerraNodeGroupSpecs[1].NodeTemplate)
}

// mcFlowResourcesBootstrappedNodeGroup is the "front" CloudPermanent group as an
// mc-flow cluster carries it after bootstrap: the operator's manifest sets no
// nodeTemplate, and NodeGroupManifest wrote an empty one into the cluster. check
// reads this very object back as the config side of the comparison.
const mcFlowResourcesBootstrappedNodeGroup = `
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: front
spec:
  nodeType: CloudPermanent
  systemType: Immutable
  cloudInstances:
    minPerZone: 1
    maxPerZone: 1
    classReference:
      kind: DVPInstanceClass
      name: front-dh-engine
  nodeTemplate: {}
`

// nodeTemplateFromCluster mirrors the cluster side of the node-template
// comparison: dhctl/pkg/kubernetes/actions/entity/node.go, GetNodeGroupTemplates.
func nodeTemplateFromCluster(spec map[string]any) map[string]any {
	template, _ := spec["nodeTemplate"].(map[string]any)
	if len(template) == 0 {
		return nil
	}
	return template
}

func TestPrepareNilsEmptyNodeTemplate(t *testing.T) {
	m, err := cloudMetaConfig(mcFlowResourcesBootstrappedNodeGroup).Prepare(t.Context(), DummyValidatorProvider())
	require.NoError(t, err)

	require.Len(t, m.TerraNodeGroupSpecs, 1)

	// The comparison operations/check.CheckState makes: an empty node template on
	// either side must not be reported as a change.
	fromCluster := nodeTemplateFromCluster(map[string]any{"nodeTemplate": map[string]any{}})
	require.True(t,
		reflect.DeepEqual(fromCluster, m.TerraNodeGroupSpecs[0].NodeTemplate),
		"node template reported as changed: cluster %#v, config %#v",
		fromCluster, m.TerraNodeGroupSpecs[0].NodeTemplate)
	require.Nil(t, m.TerraNodeGroupSpecs[0].NodeTemplate)
}

func TestPrepareKeepsProviderClusterConfigNodeGroups(t *testing.T) {
	m := cloudMetaConfig(mcFlowResources)
	m.ProviderClusterConfig = map[string]json.RawMessage{
		"layout":          json.RawMessage(`"Standard"`),
		"masterNodeGroup": json.RawMessage(`{"replicas":1}`),
		"nodeGroups":      json.RawMessage(`[{"name":"legacy","replicas":7}]`),
	}

	m, err := m.Prepare(t.Context(), DummyValidatorProvider())
	require.NoError(t, err)

	require.Equal(t, 1, m.MasterNodeGroupSpec.Replicas, "provider cluster configuration wins over cluster node groups")
	require.Len(t, m.TerraNodeGroupSpecs, 1)
	require.Equal(t, "legacy", m.TerraNodeGroupSpecs[0].Name)
	require.Equal(t, 7, m.TerraNodeGroupSpecs[0].Replicas)
}

func TestPrepareLegacyDVPKeepsProviderClusterConfigFlowWithMarker(t *testing.T) {
	mc := &ModuleConfig{Spec: ModuleConfigSpec{Enabled: boolPtr(true), Source: "deckhouse"}}
	mc.SetName("cloud-provider-dvp")
	m := cloudMetaConfig(mcFlowResources)
	m.ModuleConfigs = []*ModuleConfig{mc}
	m.ProviderClusterConfig = map[string]json.RawMessage{
		"layout":          json.RawMessage(`"Standard"`),
		"masterNodeGroup": json.RawMessage(`{"replicas":1}`),
		"nodeGroups":      json.RawMessage(`[{"name":"legacy","replicas":7}]`),
	}

	m, err := m.Prepare(t.Context(), DummyValidatorProvider())
	require.NoError(t, err)

	require.True(t, m.HasLegacyProviderConfig())
	require.False(t, m.HasProviderModuleConfig())
	require.False(t, m.HasProviderNodeSettings())
	require.Equal(t, "standard", m.Layout)
	require.Equal(t, 1, m.MasterNodeGroupSpec.Replicas)
	require.Len(t, m.TerraNodeGroupSpecs, 1)
	require.Equal(t, "legacy", m.TerraNodeGroupSpecs[0].Name)
	require.Equal(t, 7, m.TerraNodeGroupSpecs[0].Replicas)
	spec := m.CloudProviderVars.Settings["spec"].(map[string]interface{})
	require.Equal(t, true, spec["enabled"])
	require.Equal(t, "deckhouse", spec["source"])
	require.NotContains(t, spec, "settings")
}

// An explicitly empty nodeGroups list in the provider cluster configuration is
// not distinguished from an absent one: the guard in
// applyNodeGroupReplicasFromCloudProviderVars checks len(), not nil, so the
// cluster node groups are still derived. That is a choice of the guard, not a
// property of the data — this documents the behaviour, it does not bless it.
func TestPrepareDerivesOnEmptyProviderClusterConfigNodeGroups(t *testing.T) {
	m := cloudMetaConfig(mcFlowResources)
	m.ProviderClusterConfig = map[string]json.RawMessage{
		"layout":          json.RawMessage(`"Standard"`),
		"masterNodeGroup": json.RawMessage(`{"replicas":1}`),
		"nodeGroups":      json.RawMessage(`[]`),
	}

	m, err := m.Prepare(t.Context(), DummyValidatorProvider())
	require.NoError(t, err)

	require.Len(t, m.TerraNodeGroupSpecs, 2)
	require.Equal(t, "system", m.TerraNodeGroupSpecs[0].Name)
	require.Equal(t, "worker", m.TerraNodeGroupSpecs[1].Name)
}

// check and converge re-run Prepare on a DeepCopy of an already prepared
// config, so the derivation must not append the same node groups twice.
func TestPrepareOnDeepCopyIsIdempotent(t *testing.T) {
	m, err := cloudMetaConfig(mcFlowResources).Prepare(t.Context(), DummyValidatorProvider())
	require.NoError(t, err)

	again, err := m.DeepCopy().Prepare(t.Context(), DummyValidatorProvider())
	require.NoError(t, err)

	require.Equal(t, m.MasterNodeGroupSpec.Replicas, again.MasterNodeGroupSpec.Replicas)
	require.Equal(t, m.TerraNodeGroupSpecs, again.TerraNodeGroupSpecs)
}

// The manifest is a JSON merge patch applied over the NodeGroup the user's
// resources already put in the cluster, so it must carry dhctl's Manual default
// only where the user expressed no choice.
func TestNodeGroupManifestDefersToUserApprovalMode(t *testing.T) {
	for _, tc := range []struct {
		name        string
		disruptions map[string]interface{}
		wantPatched bool
	}{
		{name: "no disruptions at all", disruptions: nil, wantPatched: true},
		{name: "explicit approvalMode", disruptions: map[string]interface{}{"approvalMode": "Automatic"}, wantPatched: false},
		{name: "disruptions without approvalMode", disruptions: map[string]interface{}{
			"automatic": map[string]interface{}{"drainBeforeApproval": true},
		}, wantPatched: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ngSpec := map[string]interface{}{
				"nodeType": "CloudPermanent",
				"cloudInstances": map[string]interface{}{
					"minPerZone":     float64(2),
					"classReference": map[string]interface{}{"kind": "DVPInstanceClass", "name": "worker-dvp"},
				},
			}
			if tc.disruptions != nil {
				ngSpec["disruptions"] = tc.disruptions
			}

			m := cloudMetaConfig("")
			m.CloudProviderVars = &CloudProviderVars{NodeGroups: map[string]map[string]interface{}{
				"worker": {"spec": ngSpec},
			}}

			spec, ok := nestedMap(m.NodeGroupManifest(TerraNodeGroupSpec{Name: "worker", Replicas: 2}), "spec")
			require.True(t, ok)
			require.NotContains(t, spec, "cloudInstances", "the patch must never carry the replica count")

			disruptions, patched := nestedMap(spec, "disruptions")
			require.Equal(t, tc.wantPatched, patched)
			if tc.wantPatched {
				require.Equal(t, "Manual", disruptions["approvalMode"])
			}
		})
	}
}

func clusterNodeGroup(spec map[string]interface{}) map[string]interface{} {
	return map[string]interface{}{
		"apiVersion": "deckhouse.io/v1",
		"kind":       "NodeGroup",
		"spec":       spec,
	}
}

func cloudPermanentSpec(minPerZone any) map[string]interface{} {
	cloudInstances := map[string]interface{}{
		"classReference": map[string]interface{}{"kind": "DVPInstanceClass", "name": "any"},
	}
	if minPerZone != nil {
		cloudInstances["minPerZone"] = minPerZone
	}
	return map[string]interface{}{"nodeType": "CloudPermanent", "cloudInstances": cloudInstances}
}

// Zero replicas is what converge acts on by deleting the group's nodes, so the
// mc-flow refuses anything it cannot read a keepable count from.
func TestPrepareRejectsUnusableReplicaCount(t *testing.T) {
	for _, tc := range []struct {
		name       string
		nodeGroups map[string]map[string]interface{}
		wantErr    string
	}{
		{
			name:       "master without cloudInstances",
			nodeGroups: map[string]map[string]interface{}{"master": clusterNodeGroup(map[string]interface{}{"nodeType": "CloudPermanent"})},
			wantErr:    "minPerZone",
		},
		{
			name:       "master scaled to zero",
			nodeGroups: map[string]map[string]interface{}{"master": clusterNodeGroup(cloudPermanentSpec(float64(0)))},
			wantErr:    "control plane",
		},
		{
			name: "worker without cloudInstances",
			nodeGroups: map[string]map[string]interface{}{
				"master": clusterNodeGroup(cloudPermanentSpec(float64(1))),
				"worker": clusterNodeGroup(map[string]interface{}{"nodeType": "CloudPermanent"}),
			},
			wantErr: "minPerZone",
		},
		{
			name: "worker with negative minPerZone",
			nodeGroups: map[string]map[string]interface{}{
				"master": clusterNodeGroup(cloudPermanentSpec(float64(1))),
				"worker": clusterNodeGroup(cloudPermanentSpec(float64(-1))),
			},
			wantErr: "negative",
		},
		{
			name:       "master with negative minPerZone",
			nodeGroups: map[string]map[string]interface{}{"master": clusterNodeGroup(cloudPermanentSpec(float64(-1)))},
			wantErr:    "negative",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := cloudMetaConfig("")
			m.CloudProviderVars = &CloudProviderVars{NodeGroups: tc.nodeGroups}

			_, err := m.Prepare(t.Context(), DummyValidatorProvider())
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

// A non-master group scaled to zero is a deliberate choice, not a broken object.
func TestPrepareAllowsZeroReplicasOnNonMaster(t *testing.T) {
	m := cloudMetaConfig("")
	m.CloudProviderVars = &CloudProviderVars{NodeGroups: map[string]map[string]interface{}{
		"master": clusterNodeGroup(cloudPermanentSpec(float64(1))),
		"worker": clusterNodeGroup(cloudPermanentSpec(float64(0))),
	}}

	m, err := m.Prepare(t.Context(), DummyValidatorProvider())
	require.NoError(t, err)
	require.Equal(t, 1, m.MasterNodeGroupSpec.Replicas)
	require.Len(t, m.TerraNodeGroupSpecs, 1)
	require.Equal(t, 0, m.TerraNodeGroupSpecs[0].Replicas)
}

// The legacy flow reads replicas from its ProviderClusterConfiguration, and its
// NodeGroups carry no cloudInstances by design.
func TestPrepareGuardIsOffForLegacyProviderConfig(t *testing.T) {
	m := cloudMetaConfig("")
	m.ProviderClusterConfig = map[string]json.RawMessage{
		"layout":          json.RawMessage(`"Standard"`),
		"masterNodeGroup": json.RawMessage(`{"replicas":1}`),
		"nodeGroups":      json.RawMessage(`[{"name":"legacy","replicas":2}]`),
	}
	m.CloudProviderVars = &CloudProviderVars{NodeGroups: map[string]map[string]interface{}{
		"master": clusterNodeGroup(map[string]interface{}{"nodeType": "CloudPermanent"}),
	}}

	_, err := m.Prepare(t.Context(), DummyValidatorProvider())
	require.NoError(t, err)
}

// A cluster whose NodeGroups lost their replica count must still be destroyable.
func TestPrepareGuardIsOffForDestroy(t *testing.T) {
	m := cloudMetaConfig("")
	m.Operation = string(validatev1.OperationDestroy)
	m.CloudProviderVars = &CloudProviderVars{NodeGroups: map[string]map[string]interface{}{
		"master": clusterNodeGroup(map[string]interface{}{"nodeType": "CloudPermanent"}),
	}}

	_, err := m.Prepare(t.Context(), DummyValidatorProvider())
	require.NoError(t, err)
}

// The guard blocks converge and check, so its message has to carry the way out.
func TestPrepareGuardErrorNamesTheRemedy(t *testing.T) {
	m := cloudMetaConfig("")
	m.CloudProviderVars = &CloudProviderVars{NodeGroups: map[string]map[string]interface{}{
		masterNodeGroupName: clusterNodeGroup(map[string]interface{}{"nodeType": "CloudPermanent"}),
	}}

	_, err := m.Prepare(t.Context(), DummyValidatorProvider())
	require.ErrorContains(t, err, "spec.cloudInstances.classReference")
	require.ErrorContains(t, err, "spec.cloudInstances.minPerZone")
}

// The systemType of a NodeGroup decides how its machines are configured, so it
// has to survive the trip from the NodeGroup resource into the group spec the
// bootstrap works from. Without it every group looks classic and an immutable
// one is handed a bashible cloud config it cannot run.
func TestTerraNodeGroupCarriesItsSystemType(t *testing.T) {
	m := &MetaConfig{
		CloudProviderVars: &CloudProviderVars{
			NodeGroups: map[string]map[string]interface{}{
				"front": {
					"spec": map[string]interface{}{
						"systemType":     "Immutable",
						"cloudInstances": map[string]interface{}{"minPerZone": int64(1)},
					},
				},
				"worker": {
					"spec": map[string]interface{}{
						"cloudInstances": map[string]interface{}{"minPerZone": int64(2)},
					},
				},
			},
		},
	}

	require.NoError(t, applyNodeGroupReplicasFromCloudProviderVars(m))

	byName := map[string]TerraNodeGroupSpec{}
	for _, ng := range m.TerraNodeGroupSpecs {
		byName[ng.Name] = ng
	}

	require.Equal(t, "Immutable", byName["front"].SystemType)
	require.Empty(t, byName["worker"].SystemType, "a group that names no systemType keeps none")
}

func TestFindTerraNodeGroup(t *testing.T) {
	legacy := json.RawMessage(`[{"name":"system","replicas":1},{"name":"worker","replicas":2}]`)

	tests := []struct {
		name    string
		specs   []TerraNodeGroupSpec
		pcc     map[string]json.RawMessage
		group   string
		want    []byte
		wantErr string
	}{
		{
			name:  "mc-flow: specs derived from the cluster node groups, no nodeGroups in the provider cluster configuration",
			specs: []TerraNodeGroupSpec{{Name: "system"}, {Name: "worker"}},
			pcc:   map[string]json.RawMessage{"layout": json.RawMessage(`"Standard"`)},
			group: "worker",
		},
		{
			name:  "legacy: the raw entry of the group at its index",
			specs: []TerraNodeGroupSpec{{Name: "system"}, {Name: "worker"}},
			pcc:   map[string]json.RawMessage{"nodeGroups": legacy},
			group: "worker",
			want:  []byte(`{"name":"worker","replicas":2}`),
		},
		{
			name:  "legacy: an unknown group is not in the specs",
			specs: []TerraNodeGroupSpec{{Name: "system"}, {Name: "worker"}},
			pcc:   map[string]json.RawMessage{"nodeGroups": legacy},
			group: "absent",
		},
		{
			name:  "an explicitly empty nodeGroups list does not address the derived specs",
			specs: []TerraNodeGroupSpec{{Name: "system"}, {Name: "worker"}},
			pcc:   map[string]json.RawMessage{"nodeGroups": json.RawMessage(`[]`)},
			group: "worker",
		},
		{
			name:    "a malformed nodeGroups list stops the caller",
			specs:   []TerraNodeGroupSpec{{Name: "worker"}},
			pcc:     map[string]json.RawMessage{"nodeGroups": json.RawMessage(`{"worker":{}}`)},
			group:   "worker",
			wantErr: "unmarshal node groups from provider cluster configuration",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := &MetaConfig{TerraNodeGroupSpecs: tt.specs, ProviderClusterConfig: tt.pcc}

			settings, err := m.FindTerraNodeGroup(t.Context(), tt.group)

			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				require.Nil(t, settings)
				return
			}
			require.NoError(t, err)
			if tt.want == nil {
				require.Nil(t, settings)
				return
			}
			require.JSONEq(t, string(tt.want), string(settings))
		})
	}
}

// An mc-flow cluster carries no nodeGroups in its provider cluster configuration
// at all, so every node of every converge unmarshalled nil and logged a bare
// "unexpected end of JSON input" at ERROR. An absent key is not a failure.
func TestFindTerraNodeGroupOnMcFlowLogsNothing(t *testing.T) {
	m, err := cloudMetaConfig(mcFlowResources).Prepare(t.Context(), DummyValidatorProvider())
	require.NoError(t, err)
	require.NotEmpty(t, m.TerraNodeGroupSpecs, "the specs come from the cluster node groups")
	require.NotContains(t, m.ProviderClusterConfig, "nodeGroups")

	var captured bytes.Buffer
	ctx := dhlog.ToContext(t.Context(), slog.New(slog.NewTextHandler(&captured, nil)))

	settings, err := m.FindTerraNodeGroup(ctx, "worker")

	require.NoError(t, err)
	require.Nil(t, settings)
	require.Empty(t, captured.String(), "nothing to report: %s", captured.String())
}

// The stored settings of a node group replace the nodeGroups of the legacy provider configuration.
func TestApplyNodeGroupSettingsOverridesLegacyNodeGroups(t *testing.T) {
	m := cloudMetaConfig("")
	m.ProviderClusterConfig = map[string]json.RawMessage{
		"layout":     json.RawMessage(`"Standard"`),
		"nodeGroups": json.RawMessage(`[{"name":"old","replicas":1}]`),
	}

	require.NoError(t, m.ApplyNodeGroupSettings([]byte(`{"name":"kept","replicas":2}`)))

	require.JSONEq(t, `[{"name":"kept","replicas":2}]`, string(m.ProviderClusterConfig["nodeGroups"]))
	require.Equal(t, json.RawMessage(`"Standard"`), m.ProviderClusterConfig["layout"], "the rest of the document stays")
}

// A cluster that configures its provider through resources has no provider cluster configuration
// to put the settings into; writing into the missing map used to panic.
func TestApplyNodeGroupSettingsIsNoopWithoutLegacyProviderConfig(t *testing.T) {
	for name, providerClusterConfig := range map[string]map[string]json.RawMessage{
		"nil":   nil,
		"empty": {},
	} {
		t.Run(name, func(t *testing.T) {
			m := cloudMetaConfig(mcFlowResources)
			m.ProviderClusterConfig = providerClusterConfig

			require.NotPanics(t, func() {
				require.NoError(t, m.ApplyNodeGroupSettings([]byte(`{"name":"kept","replicas":2}`)))
			})
			require.Empty(t, m.ProviderClusterConfig)
		})
	}
}

// The provider ModuleConfig of a cluster in the new format carries the node settings; the one that
// only switches the module on for a legacy cluster does not.
func TestHasProviderNodeSettings(t *testing.T) {
	enabledModuleConfig := func(settings map[string]any) *ModuleConfig {
		moduleConfig := &ModuleConfig{}
		moduleConfig.SetName("cloud-provider-dvp")
		moduleConfig.Spec.Enabled = ptr.To(true)
		moduleConfig.Spec.Settings = settings

		return moduleConfig
	}

	tests := map[string]struct {
		moduleConfig *ModuleConfig
		want         bool
	}{
		"node parameters": {
			moduleConfig: enabledModuleConfig(map[string]any{"nodes": map[string]any{"parameters": map[string]any{"layout": "Standard"}}}),
			want:         true,
		},
		"no settings": {moduleConfig: enabledModuleConfig(nil)},
		"empty node parameters": {
			moduleConfig: enabledModuleConfig(map[string]any{"nodes": map[string]any{"parameters": map[string]any{}}}),
		},
		"settings without nodes": {
			moduleConfig: enabledModuleConfig(map[string]any{"provider": map[string]any{"parameters": map[string]any{"namespace": "team"}}}),
		},
		"no module config": {},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			m := &MetaConfig{ProviderName: "dvp"}
			if tt.moduleConfig != nil {
				m.ModuleConfigs = []*ModuleConfig{tt.moduleConfig}
			}

			require.Equal(t, tt.want, m.HasProviderNodeSettings())
		})
	}
}

// ProviderClusterConfiguration keeps the cluster on the legacy flow whatever enabled
// cloud-provider-<name> ModuleConfig comes with it, for every provider alike.
func TestHasProviderModuleConfigIsFalseWithLegacyProviderConfig(t *testing.T) {
	enabledModuleConfig := func(providerName, source string, settings map[string]any) *ModuleConfig {
		moduleConfig := &ModuleConfig{}
		moduleConfig.SetName("cloud-provider-" + providerName)
		moduleConfig.Spec.Enabled = ptr.To(true)
		moduleConfig.Spec.Source = source
		moduleConfig.Spec.Settings = settings

		return moduleConfig
	}
	nodeSettings := map[string]any{"nodes": map[string]any{"parameters": map[string]any{"layout": "Standard"}}}

	tests := map[string]struct {
		providerName string
		moduleConfig *ModuleConfig
	}{
		"source-only ModuleConfig":         {"yandex", enabledModuleConfig("yandex", "deckhouse", nil)},
		"bare ModuleConfig":                {"dvp", enabledModuleConfig("dvp", "", nil)},
		"ModuleConfig with node settings":  {"dvp", enabledModuleConfig("dvp", "deckhouse", nodeSettings)},
		"ModuleConfig of another provider": {"yandex", enabledModuleConfig("dvp", "deckhouse", nil)},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			m := &MetaConfig{
				ProviderName:          tt.providerName,
				ProviderClusterConfig: map[string]json.RawMessage{"layout": json.RawMessage(`"Standard"`)},
				ModuleConfigs:         []*ModuleConfig{tt.moduleConfig},
			}

			require.False(t, m.HasProviderModuleConfig())
		})
	}

	t.Run("without legacy config the ModuleConfig is the marker", func(t *testing.T) {
		m := &MetaConfig{ProviderName: "yandex", ModuleConfigs: []*ModuleConfig{enabledModuleConfig("yandex", "", nil)}}

		require.True(t, m.HasProviderModuleConfig())
	})
}

func TestFirstMasterContainerdIntegrity(t *testing.T) {
	minget := filepath.Join(t.TempDir(), "minget")
	require.NoError(t, os.WriteFile(minget, []byte("test-minget"), 0600))
	t.Setenv("DHCTL_MINGET_PATH", minget)

	for _, tc := range []struct {
		name, clusterCRI, masterCRI string
		setting                     any
		wantError                   string
	}{
		{"absent keeps cluster v1", "Containerd", "ContainerdV2", nil, ""},
		{"off keeps cluster v2", "ContainerdV2", "NotManaged", false, ""},
		{"cluster v2", "ContainerdV2", "", true, ""},
		{"both v2", "ContainerdV2", "ContainerdV2", true, ""},
		{"cluster v1", "Containerd", "", true, "ClusterConfiguration.defaultCRI=Containerd,"},
		{"master v2 with cluster v1", "Containerd", "ContainerdV2", true, `ClusterConfiguration.defaultCRI=Containerd, master NodeGroup spec.cri.type="ContainerdV2"`},
		{"master v1 with cluster v2", "ContainerdV2", "Containerd", true, `ClusterConfiguration.defaultCRI=ContainerdV2, master NodeGroup spec.cri.type="Containerd"`},
		{"unmanaged master", "ContainerdV2", "NotManaged", true, `master NodeGroup spec.cri.type="NotManaged"`},
		{"invalid setting", "ContainerdV2", "", "true", "containerdIntegrityEnabled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &MetaConfig{ClusterConfig: map[string]json.RawMessage{"defaultCRI": json.RawMessage(fmt.Sprintf("%q", tc.clusterCRI))}}
			if tc.setting != nil {
				mc := &ModuleConfig{Spec: ModuleConfigSpec{Settings: SettingsValues{"containerdIntegrityEnabled": tc.setting}}}
				mc.SetName("node-manager")
				cfg.ModuleConfigs = []*ModuleConfig{mc}
			}
			if tc.masterCRI != "" {
				cfg.ResourcesYAML = "apiVersion: deckhouse.io/v1\nkind: NodeGroup\nmetadata: {name: master}\nspec: {nodeType: Static, cri: {type: " + tc.masterCRI + "}}"
			}
			require.NoError(t, cfg.prepareRegistry())
			data, err := cfg.ConfigForBashibleBundleTemplate(t.Context(), "")
			if tc.wantError != "" {
				require.ErrorContains(t, err, tc.wantError)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.clusterCRI, data["cri"])
			group := data["nodeGroup"].(map[string]any)
			if tc.setting == true {
				require.Equal(t, true, group["containerdIntegrityEnabled"])
			} else {
				require.NotContains(t, group, "containerdIntegrityEnabled")
			}
		})
	}
}
