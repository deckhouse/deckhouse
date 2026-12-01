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

// Package migration is the evidence that moving a provider from the legacy renderers to the v2
// contract changed no machine and no cluster object.
//
// It is a temporary layer. It compares the current contract with output frozen before the
// migration: the archived v1 machine template and checksum in testdata/v1, and the objects the
// node-manager Helm chart rendered in testdata/helm. Once a provider has no v1 left to answer to,
// its migration_test.go and those two directories are deleted together, and nothing else in
// providertest changes.
//
// The frozen files are a reference, not a snapshot to refresh: regenerate them only by running the
// legacy renderer at the commit where the module still had it, and only when the fixture changes for
// a reason.
package migration

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	sigsyaml "sigs.k8s.io/yaml"

	"github.com/deckhouse/deckhouse/go_lib/machinetemplate"
	"github.com/deckhouse/deckhouse/go_lib/machinetemplate/machineclass"

	"github.com/deckhouse/deckhouse/go_lib/machinetemplate/providertest/capitemplate"
	"github.com/deckhouse/deckhouse/go_lib/machinetemplate/providertest/fixture"
)

// The three namespaces of a PostV1Fields key — the axis the excluded path belongs to.
const (
	InstanceClassNamespace = "instanceClass"
	ProviderNamespace      = "provider"
	RenderedNamespace      = "rendered"
)

// TemplateSuite compares one provider's v2 contract with the archived v1 machine template.
type TemplateSuite struct {
	// Current is the v2 contract under test: the same Suite the provider's capitemplate test runs.
	Current capitemplate.Suite

	// LegacyDir is where the archived v1 files are kept, relative to the test package. Defaults to
	// testdata/v1.
	LegacyDir string

	// RolloutExceptions lists "<field>/<mutation>" cases where v1 and v2 deliberately disagree, with
	// the reason as the value. Keep it empty unless the difference is understood and cannot roll an
	// existing cluster.
	RolloutExceptions map[string]string
	// PostV1Fields names the parts of the contract that did not exist when this provider's v1
	// snapshot was taken, with the reason as the value. Keys are namespaced dot-paths:
	//
	//	instanceClass.<path> — an InstanceClass field: excluded from the rollout-parity loops
	//	provider.<path>      — a cloud-provider config field: the same, on the provider axis
	//	rendered.<path>      — a path in the rendered object: dropped from the v2 object before it
	//	                       is compared with the v1 one
	PostV1Fields map[string]string
	// ManualRolloutIDIgnoredByV1 records that this provider's v1 checksum template never read
	// manualRolloutID, so the operator's `manual-rollout-id` annotation did not roll its CAPI
	// machines at all.
	ManualRolloutIDIgnoredByV1 bool
}

// RunTemplate runs every v1-parity check on the files this provider archived. It fails when the
// archive or the contract is missing.
func RunTemplate(t *testing.T, s TemplateSuite) {
	t.Helper()

	t.Run(s.Current.Module.Provider, func(t *testing.T) {
		require.FileExists(t, filepath.Join(s.legacyDir(), "instance-class.checksum"),
			"%s: the archived v1 checksum template must exist", s.Current.Module.Provider)
		require.FileExists(t, filepath.Join(s.legacyDir(), "machine-template.yaml"),
			"%s: the archived v1 machine template must exist", s.Current.Module.Provider)

		t.Run("render-parity", s.checkRenderParity)
		t.Run("render-parity-on-edge-specs", s.checkEdgeSpecParity)
		t.Run("rollout-parity", s.checkRolloutParity)
		t.Run("rollout-parity-against-crd", s.checkRolloutParityAgainstCRD)
		t.Run("config-rollout-parity", s.checkConfigRolloutParity)
		t.Run("config-render-parity", s.checkConfigRenderParity)
		t.Run("config-fixture-covers-the-axis", s.checkConfigFixtureCoversTheAxis)
		t.Run("rollout-exceptions-are-live", s.checkRolloutExceptionsAreLive)
		t.Run("post-v1-fields-are-real", s.checkPostV1FieldsAreReal)
		t.Run("manual-rollout-id-parity", s.checkManualRolloutIDParity)
	})
}

func (s TemplateSuite) legacyDir() string {
	if s.LegacyDir != "" {
		return s.LegacyDir
	}
	return filepath.Join("testdata", "v1")
}

func (s TemplateSuite) provider() string {
	return s.Current.Module.Provider
}

func (s TemplateSuite) data() fixture.Data {
	return s.Current.Data
}

// Contract loads the provider's v2 contract.
func (s TemplateSuite) Contract(t *testing.T) *machinetemplate.Contract {
	t.Helper()

	return s.Current.Contract(t)
}

// Render renders the v2 contract on one InstanceClass and provider config.
func (s TemplateSuite) Render(t *testing.T, contract *machinetemplate.Contract, instanceClass, providerConfig map[string]any) (map[string]any, error) {
	t.Helper()

	return s.Current.Render(t, contract, instanceClass, providerConfig)
}

// LegacyChecksumTemplate reads the archived v1 checksum template.
func (s TemplateSuite) LegacyChecksumTemplate(t *testing.T) []byte {
	t.Helper()

	return readFile(t, filepath.Join(s.legacyDir(), "instance-class.checksum"))
}

// LegacyRender renders the archived v1 machine template for an arbitrary InstanceClass spec,
// returning the render error instead of failing: edge-case tests assert that both engines accept
// or refuse the same input.
func (s TemplateSuite) LegacyRender(t *testing.T, instanceClass map[string]any) (map[string]any, error) {
	t.Helper()

	return s.LegacyRenderWithProvider(t, instanceClass, s.data().ProviderConfig)
}

// LegacyRenderWithProvider is LegacyRender with the provider config replaced.
func (s TemplateSuite) LegacyRenderWithProvider(t *testing.T, instanceClass, providerConfig map[string]any) (map[string]any, error) {
	t.Helper()

	rendered, err := machineclass.RenderMachineClass(readFile(t, filepath.Join(s.legacyDir(), "machine-template.yaml")), map[string]any{
		"Values": map[string]any{
			"global": map[string]any{
				"discovery": map[string]any{
					"clusterUUID": fixture.ClusterUUID,
					"podSubnet":   fixture.PodSubnet,
				},
			},
			"nodeManager": map[string]any{
				"internal": map[string]any{
					"cloudProvider": map[string]any{s.provider(): providerConfig},
				},
			},
		},
		"nodeGroup":             legacyNodeGroupValues(instanceClass, ""),
		"zoneName":              fixture.Zone,
		"templateName":          fixture.NodeGroup + "-8ad9c341",
		"instanceClassChecksum": "3f7a02c1",
	})
	if err != nil {
		return nil, err
	}

	obj := map[string]any{}
	if err := sigsyaml.Unmarshal(rendered, &obj); err != nil {
		return nil, err
	}
	delete(obj, "metadata")
	return obj, nil
}

// LegacyChecksum renders the archived v1 checksum template on the suite's provider config.
func (s TemplateSuite) LegacyChecksum(t *testing.T, template []byte, instanceClass map[string]any, manualRolloutID string) string {
	t.Helper()

	return s.LegacyChecksumWithProvider(t, template, instanceClass, s.data().ProviderConfig, manualRolloutID)
}

// LegacyChecksumWithProvider is LegacyChecksum with the provider config replaced.
func (s TemplateSuite) LegacyChecksumWithProvider(t *testing.T, template []byte, instanceClass, providerConfig map[string]any, manualRolloutID string) string {
	t.Helper()

	checksum, err := machineclass.RenderChecksum(template, legacyNodeGroupValues(instanceClass, manualRolloutID), map[string]any{s.provider(): providerConfig})
	require.NoError(t, err)
	return checksum
}

func legacyNodeGroupValues(instanceClass map[string]any, manualRolloutID string) map[string]any {
	return map[string]any{
		"name":            fixture.NodeGroup,
		"instanceClass":   instanceClass,
		"manualRolloutID": manualRolloutID,
		"cloudInstances": map[string]any{
			"classReference": map[string]any{"name": fixture.NodeGroup + "-class"},
		},
	}
}

// postV1Reason answers whether v1 has an opinion about path. A field that did not exist under v1
// takes its children with it: "instanceClass.volumeTypeMap" covers "volumeTypeMap.zone-a" too.
func (s TemplateSuite) postV1Reason(namespace, path string) (string, bool) {
	for key, reason := range s.PostV1Fields {
		excluded, ok := strings.CutPrefix(key, namespace+".")
		if !ok {
			continue
		}
		if path == excluded || strings.HasPrefix(path, excluded+".") {
			return reason, true
		}
	}
	return "", false
}

// withoutPostV1Fields drops the paths v1 never rendered from a v2 object, so that everything else
// about it is still compared with the v1 render.
func (s TemplateSuite) withoutPostV1Fields(t *testing.T, object map[string]any) map[string]any {
	t.Helper()

	out := fixture.DeepCopy(t, object)
	for key := range s.PostV1Fields {
		if path, isRendered := strings.CutPrefix(key, RenderedNamespace+"."); isRendered {
			fixture.DeletePath(out, path)
		}
	}
	return out
}

// mutationPaths is every leaf of the InstanceClass fixture plus every rolloutField it does not set
// — so the checks cover both "value changed" and "field appeared".
func (s TemplateSuite) mutationPaths(contract *machinetemplate.Contract) []string {
	paths := map[string]struct{}{}
	fixture.CollectLeafPaths(s.data().InstanceClass, paths)
	for _, field := range contract.RolloutFields {
		paths[field] = struct{}{}
	}
	return fixture.SortedPaths(paths)
}

// providerMutationPaths is the same idea as mutationPaths, over the cloud-provider config.
func (s TemplateSuite) providerMutationPaths(contract *machinetemplate.Contract) []string {
	paths := map[string]struct{}{}
	fixture.CollectLeafPaths(s.data().ProviderConfig, paths)
	for _, field := range contract.ProviderRolloutFields {
		paths[field] = struct{}{}
	}
	return fixture.SortedPaths(paths)
}
