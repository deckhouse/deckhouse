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

package template

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mitchellh/copystructure"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"
)

const (
	repoRootDir     = "../../../../../../.."
	candiRootDir    = repoRootDir + "/candi"
	goldenInputYAML = "../../../../node-controller/src/internal/controller/nodegroup/bashiblecontext/testdata/input.golden.yaml"
)

var extraStepDirGlobs = []string{
	repoRootDir + "/modules/030-cloud-provider-*/candi/bashible/common-steps/all",
	repoRootDir + "/ee/modules/030-*-provider-*/candi/bashible/common-steps/all",
	repoRootDir + "/ee/*/candi/bashible/common-steps/all",
}

func TestNodeGroupBundleIsTheRenderOverTheNodeGroupBundleContext(t *testing.T) {
	cb := realContextBuilder(t)
	cb.stepsStorage.AddNodeGroupConfiguration(&NodeGroupConfiguration{
		ObjectMeta: metav1.ObjectMeta{Name: "versions.sh"},
		Spec: NodeGroupConfigurationSpec{
			Content:    "echo {{ .d8.d8CliVersion }} {{ .kubernetesVersion }} {{ .nodeGroup.name }}",
			Weight:     50,
			NodeGroups: []string{"*"},
			Bundles:    []string{"*"},
		},
	})

	data, _, errs := cb.Build()
	require.Empty(t, errs)

	contexts := roundTripContexts(t, data)
	for _, ng := range cb.clusterInputData.NodeGroups {
		t.Run(ng.Name(), func(t *testing.T) {
			want := renderNodeGroupBundle(t, cb.stepsStorage, contexts, ng.Name())

			require.Contains(t, want, "050_versions.sh")
			require.Equal(t, want, data.nodeGroupBundles[ng.Name()])
		})
	}
}

func TestChecksumRendersNodeGroupConfigurationsWithoutTheVersionMap(t *testing.T) {
	checksums := func(content string) map[string][]byte {
		cb := realContextBuilder(t)
		cb.stepsStorage.AddNodeGroupConfiguration(&NodeGroupConfiguration{
			ObjectMeta: metav1.ObjectMeta{Name: "versions.sh"},
			Spec: NodeGroupConfigurationSpec{
				Content:    content,
				Weight:     50,
				NodeGroups: []string{"*"},
				Bundles:    []string{"*"},
			},
		})

		_, sums, errs := cb.Build()
		require.Empty(t, errs)

		return sums
	}

	require.Equal(t, checksums("echo <no value>"), checksums("echo {{ .d8.d8CliVersion }}"))
	require.NotEqual(t, checksums("echo <no value>"), checksums("echo custom-change"))
}

func TestNodeGroupBundleRendersCloudProviderSecretWithVersionMap(t *testing.T) {
	cb := realContextBuilder(t)
	cb.stepsStorage.cloudProviderStepSecrets["yandex-steps"] = cloudProviderStepsSecret{
		provider: "yandex",
		data: map[string][]byte{
			"050_provider_version.sh.tpl": []byte("echo {{ with .d8 }}{{ .d8CliVersion }}{{ end }}"),
		},
	}

	data, _, errs := cb.Build()
	require.Empty(t, errs)

	d8Map, ok := cb.versionMap["d8"].(map[string]any)
	require.True(t, ok)
	wantVersion, ok := d8Map["d8CliVersion"].(string)
	require.True(t, ok)
	require.NotEmpty(t, wantVersion)

	contexts := roundTripContexts(t, data)
	want := renderNodeGroupBundle(t, cb.stepsStorage, contexts, "cloud-worker")

	require.Equal(t, "echo "+wantVersion, data.nodeGroupBundles["cloud-worker"]["050_provider_version.sh"])
	require.Equal(t, want, data.nodeGroupBundles["cloud-worker"])
}

func TestSystemStepsDoNotModifyTheSharedContext(t *testing.T) {
	repoRoot, err := filepath.Abs(repoRootDir)
	require.NoError(t, err)

	cb := realContextBuilder(t)
	cb.SetRegistryData(map[string]any{
		"mode":       "unmanaged",
		"version":    "unknown",
		"imagesBase": "registry.d8-system.svc/deckhouse/system",
		"hosts": map[string]any{
			"registry.d8-system.svc": map[string]any{
				"mirrors": []any{
					map[string]any{"host": "r.example.com", "scheme": "https"},
				},
			},
		},
		"inlineUpstreams": map[string]any{
			"extra.example.com": map[string]any{
				"mirrors": []any{
					map[string]any{"host": "mirror.example.com", "scheme": "https", "ca": "test-ca"},
				},
			},
		},
	})
	cb.moduleSourcesCA["custom.example.com"] = "module-source-ca"

	templates, err := cb.stepsStorage.loadTemplates("all", "")
	require.NoError(t, err)

	var matchedDirs int
	for _, pattern := range extraStepDirGlobs {
		dirs, globErr := filepath.Glob(pattern)
		require.NoError(t, globErr)

		for _, dir := range dirs {
			matchedDirs++
			extraTemplates := make(map[string][]byte)
			require.NoError(t, cb.stepsStorage.readTemplates(dir, extraTemplates))

			relDir, relErr := filepath.Rel(repoRootDir, dir)
			require.NoError(t, relErr)
			for name, content := range extraTemplates {
				templates[relDir+"/"+name] = content
			}
		}
	}
	require.NotZero(t, matchedDirs)

	// Render from repo root so tpl (.Files.Get "candi/bashible/...") loads embedded helpers.
	t.Chdir(repoRoot)

	data, _, errs := cb.Build()
	require.Empty(t, errs)

	contexts := roundTripContexts(t, data)
	for _, ng := range cb.clusterInputData.NodeGroups {
		for _, prefix := range []string{"bundle-", "bashible-"} {
			t.Run(prefix+ng.Name(), func(t *testing.T) {
				shared := maps.Clone(contexts["versionMap"].(map[string]any))
				maps.Copy(shared, contexts[prefix+ng.Name()].(map[string]any))
				shared["Files"] = Files{}

				before, copyErr := copystructure.Copy(shared)
				require.NoError(t, copyErr)

				for name, content := range templates {
					_, renderErr := renderSharedTemplate(name, content, shared)
					require.NoError(t, renderErr, name)
					require.Equal(t, before, shared, "%s modifies the context the system steps share", name)
				}
			})
		}
	}
}

func roundTripContexts(t *testing.T, data BashibleContextData) map[string]any {
	t.Helper()

	raw, err := yaml.Marshal(data.Map())
	require.NoError(t, err)

	var contexts map[string]any
	require.NoError(t, yaml.Unmarshal(raw, &contexts))

	return contexts
}

func renderNodeGroupBundle(t *testing.T, steps *StepsStorage, contexts map[string]any, ng string) map[string]string {
	t.Helper()

	templateContext := maps.Clone(contexts["versionMap"].(map[string]any))
	maps.Copy(templateContext, contexts["bundle-"+ng].(map[string]any))

	var provider string
	if cloudProvider, ok := templateContext["cloudProvider"].(map[string]any); ok {
		provider = cloudProvider["type"].(string)
	}

	rendered, err := steps.Render("all", provider, templateContext, ng)
	require.NoError(t, err)

	return rendered
}

func BenchmarkContextBuilderBuild(b *testing.B) {
	cb := realContextBuilder(b)

	b.ReportAllocs()

	for b.Loop() {
		if _, _, errs := cb.Build(); len(errs) > 0 {
			b.Fatalf("build errors: %v", errs)
		}
	}
}

func realContextBuilder(tb testing.TB) *ContextBuilder {
	tb.Helper()

	var input inputData
	readYAML(tb, goldenInputYAML, &input)

	var versionMap map[string]any
	readYAML(tb, candiRootDir+"/version_map.yml", &versionMap)

	cb := NewContextBuilder(tb.Context(), NewStepsStorage(tb.Context(), candiRootDir, nil))
	cb.SetInputData(input)
	cb.SetVersionMapData(versionMap)
	cb.SetImagesData(benchImages(100, 10))
	cb.SetRegistryData(map[string]any{
		"mode":       "unmanaged",
		"version":    "unknown",
		"imagesBase": "registry.d8-system.svc/deckhouse/system",
		"hosts": map[string]any{
			"registry.d8-system.svc": map[string]any{
				"mirrors": []any{
					map[string]any{"host": "r.example.com", "scheme": "https"},
				},
			},
		},
	})

	return cb
}

func benchImages(modules, perModule int) map[string]map[string]string {
	images := make(map[string]map[string]string, modules)
	for i := range modules {
		module := make(map[string]string, perModule)
		for j := range perModule {
			module[fmt.Sprintf("image%03d", j)] = "sha256:" + strings.Repeat(fmt.Sprintf("%x", (i+j)%16), 64)
		}

		images[fmt.Sprintf("module%03d", i)] = module
	}

	images["nodeManager"] = map[string]string{"kubernetesApiProxy": "sha256:aa"}
	images["common"] = map[string]string{"pause": "sha256:bb"}
	images["registry"] = map[string]string{"dockerAuth": "sha256:cc", "dockerDistribution": "sha256:dd", "registryAgent": "sha256:ee", "registryProxy": "sha256:ff", "syncer": "sha256:11"}
	images["registrypackages"] = map[string]string{"kubernetesApiProxy": "sha256:22", "nodelet": "sha256:33", "pause": "sha256:44"}

	return images
}

func readYAML(tb testing.TB, path string, out any) {
	tb.Helper()

	data, err := os.ReadFile(path)
	require.NoError(tb, err)
	require.NoError(tb, yaml.Unmarshal(data, out))
}
