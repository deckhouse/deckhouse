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

package migration

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/yaml"

	"github.com/deckhouse/deckhouse/go_lib/machinetemplate/cluster"

	"github.com/deckhouse/deckhouse/go_lib/machinetemplate/providertest/capicluster"
)

// ClusterSuite compares one provider's cluster and credentials contracts with the output the
// node-manager Helm chart produced before cluster rendering moved into node-controller.
//
// The goldens are evidence, not a snapshot of the current code, so a failing comparison means either
// the contract or the fixture changed — never that the golden needs a refresh. Rewriting a golden to
// match what node-controller outputs today turns the test into a mirror of the code it checks. When
// a golden is genuinely in doubt, read the deleted files out of history:
//
//	git log --diff-filter=D -- modules/040-node-manager/templates/capi_cluster.yaml
//	git show <that commit>^:<module>/capi/cluster.yaml
type ClusterSuite struct {
	// Current is the contract under test: the same Suite the provider's capicluster test runs.
	Current capicluster.Suite

	// ModulePath is the module path relative to the repository root, recorded in inputs.yaml.
	ModulePath string

	// TestdataDir holds <provider>/{cluster.yaml,credentials.yaml,inputs.yaml}, relative to the
	// test package. Defaults to testdata/helm.
	TestdataDir string

	// AdjustGolden patches the expected object where the frozen Helm output and the contract differ
	// on purpose. Every use must be explained next to the goldens it touches.
	AdjustGolden func(expected *unstructured.Unstructured)
}

// RunCluster checks the cluster and credentials contracts against the frozen Helm output and pins
// them to the inputs they were rendered from.
func RunCluster(t *testing.T, s ClusterSuite) {
	t.Helper()

	t.Run(s.Current.Module.Provider, func(t *testing.T) {
		t.Run("render-matches-golden", s.checkRenderMatchesGolden)
		t.Run("credentials-match-golden", s.checkCredentialsMatchGolden)
		t.Run("inputs-are-pinned", s.checkInputsArePinned)
	})
}

func (s ClusterSuite) testdataDir() string {
	if s.TestdataDir != "" {
		return s.TestdataDir
	}
	return filepath.Join("testdata", "helm")
}

func (s ClusterSuite) golden(t *testing.T, name string) *unstructured.Unstructured {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(s.testdataDir(), s.Current.Module.Provider, name))
	require.NoError(t, err)
	object, err := cluster.DecodeExactlyOne(name, data)
	require.NoError(t, err)
	return object
}

// checkRenderMatchesGolden compares the rendered cluster object with its golden.
func (s ClusterSuite) checkRenderMatchesGolden(t *testing.T) {
	t.Helper()

	actual := s.Current.Render(t, s.Current.ProviderConfig)
	addLegacyModuleLabels(actual)

	expected := s.golden(t, "cluster.yaml")
	if s.AdjustGolden != nil {
		s.AdjustGolden(expected)
	}
	require.Equal(t, expected.Object, actual.Object)
}

// checkCredentialsMatchGolden compares the rendered credentials Secret with its golden when the
// module ships one.
func (s ClusterSuite) checkCredentialsMatchGolden(t *testing.T) {
	t.Helper()

	raw, found := s.Current.Module.TryRead(t, "capi", "credentials.yaml")
	if !found {
		t.Logf("%s ships no capi/credentials.yaml, nothing to compare", s.Current.Module.Provider)
		return
	}
	contract, err := cluster.ParseCredentials(raw)
	require.NoError(t, err)
	actual, err := contract.Render(s.Current.RenderData(s.Current.ProviderConfig))
	require.NoError(t, err)

	// Helm put the module labels on every object it rendered, this one included.
	if actual.Labels == nil {
		actual.Labels = map[string]string{}
	}
	actual.Labels["heritage"] = "deckhouse"
	actual.Labels["module"] = "node-manager"

	expected := s.golden(t, "credentials.yaml")
	expectedData, _, err := unstructured.NestedStringMap(expected.Object, "data")
	require.NoError(t, err)
	actualData := make(map[string]string, len(actual.Data))
	for key, value := range actual.Data {
		actualData[key] = string(value)
	}
	require.Equal(t, expectedData, actualData)

	expected.Object["data"] = nil
	actualObject, err := runtime.DefaultUnstructuredConverter.ToUnstructured(actual)
	require.NoError(t, err)
	actualObject["data"] = nil
	require.Equal(t, expected.Object, actualObject)
}

// checkInputsArePinned checks the fixture still matches the inputs recorded next to the goldens. The
// goldens come from a deleted chart and cannot be re-rendered, so this is what catches a fixture
// that drifted away from them. Rewrite the records with UPDATE_PARITY_INPUTS=1.
func (s ClusterSuite) checkInputsArePinned(t *testing.T) {
	t.Helper()

	ref := s.Current.ClusterRef()
	recorded, err := yaml.Marshal(map[string]any{
		"module": s.ModulePath,
		"registration": map[string]any{
			"capiClusterName":       ref.Name,
			"capiClusterKind":       ref.Kind,
			"capiClusterAPIVersion": ref.APIVersion,
		},
		"renderData": map[string]any{
			"provider":     s.Current.ProviderConfig,
			"cluster":      map[string]any{"name": s.Current.ClusterObjectName(), "namespace": cluster.Namespace},
			"prefix":       s.Current.Prefix,
			"controlPlane": controlPlaneRecord(s.Current.ControlPlaneEndpoints()),
		},
	})
	require.NoError(t, err)

	path := filepath.Join(s.testdataDir(), s.Current.Module.Provider, "inputs.yaml")
	if os.Getenv("UPDATE_PARITY_INPUTS") != "" {
		require.NoError(t, os.WriteFile(path, recorded, 0o644))
		return
	}
	expected, err := os.ReadFile(path)
	require.NoError(t, err, "every golden records the inputs it was rendered from")
	require.Equal(t, string(expected), string(recorded),
		"the fixture no longer matches %s; rerun with UPDATE_PARITY_INPUTS=1 and check the golden still holds", path)
}

func controlPlaneRecord(endpoints []cluster.Endpoint) []map[string]any {
	record := make([]map[string]any, 0, len(endpoints))
	for _, endpoint := range endpoints {
		record = append(record, map[string]any{"host": endpoint.Host, "port": endpoint.Port})
	}
	return record
}

// addLegacyModuleLabels adds the labels the node-manager chart stamped on everything it rendered.
// The goldens carry them, so a comparison without them would fail for the wrong reason.
func addLegacyModuleLabels(object *unstructured.Unstructured) {
	labels := object.GetLabels()
	if labels == nil {
		labels = map[string]string{}
	}
	labels["heritage"] = "deckhouse"
	labels["module"] = "node-manager"
	object.SetLabels(labels)
}
