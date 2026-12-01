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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/deckhouse/deckhouse/go_lib/machinetemplate/providertest/crdschema"
	"github.com/deckhouse/deckhouse/go_lib/machinetemplate/providertest/fixture"
)

// checkRenderParity renders the provider through both engines on the fixture and requires the
// resulting objects to be identical. The migration is a change of contract, not of provider logic:
// a different object here means the migration changes machines.
func (s TemplateSuite) checkRenderParity(t *testing.T) {
	t.Helper()

	contract := s.Contract(t)

	v2Object, err := s.Render(t, contract, s.data().InstanceClass, s.data().ProviderConfig)
	require.NoError(t, err, "v2 template must render")

	v1Object, err := s.LegacyRender(t, s.data().InstanceClass)
	require.NoError(t, err, "v1 template must still render (it is the reference)")

	assert.Equal(t, v1Object, s.withoutPostV1Fields(t, v2Object),
		"v2 must render exactly what v1 rendered: a different object here means the migration "+
			"changes machines, not just the contract")
}

// checkConfigRenderParity is the other half of the provider-config question: the rollout decision
// lost the provider config, but did the template itself? checkRenderParity compares one render on
// one fixture, so a v2 template that stopped reading an input renders identically to v1 as long as
// nobody changes that input. Mutating it is what tells the two apart.
func (s TemplateSuite) checkConfigRenderParity(t *testing.T) {
	t.Helper()

	contract := s.Contract(t)

	for _, path := range s.providerMutationPaths(contract) {
		t.Run(path, func(t *testing.T) {
			mutated := fixture.Mutate(t, s.data().ProviderConfig, path)

			v1Object, err := s.LegacyRenderWithProvider(t, s.data().InstanceClass, mutated)
			require.NoError(t, err, "v1 template must still render")
			v2Object, err := s.Render(t, contract, s.data().InstanceClass, mutated)
			require.NoError(t, err, "v2 template must still render")

			assert.Equal(t, v1Object, s.withoutPostV1Fields(t, v2Object),
				"changing provider config %s renders differently under v2: the migrated template "+
					"reads a different set of provider inputs than the v1 one", path)
		})
	}
}

// checkEdgeSpecParity runs both engines on the InstanceClass shapes a fixture never has: only the
// CRD-required fields, and every optional field set to its zero value.
//
// This is where a mechanical migration is most likely to have drifted. The v1 templates gate
// optional fields on truthiness, while the v2 ones must use get/hasKey to survive missingkey=error
// — and hasKey says yes for a field that is present and zero, where truthiness says no.
func (s TemplateSuite) checkEdgeSpecParity(t *testing.T) {
	t.Helper()

	contract := s.Contract(t)
	crd := s.Current.CRDFile(t)
	fields := crdschema.Fields(t, crd)
	required := crdschema.Required(t, crd)

	specs := map[string]map[string]any{
		"only required fields":     crdschema.MinimalSpec(t, s.data().InstanceClass, required),
		"optional fields zeroed":   crdschema.ZeroedSpec(t, s.data().InstanceClass, fields, required),
		"optional fields absent":   crdschema.MinimalSpec(t, s.data().InstanceClass, required),
		"fixture with empty lists": crdschema.EmptyListSpec(t, s.data().InstanceClass),
	}

	for name, spec := range specs {
		t.Run(name, func(t *testing.T) {
			v1Object, v1Err := s.LegacyRender(t, spec)
			v2Object, v2Err := s.Render(t, contract, spec, s.data().ProviderConfig)
			if v2Err == nil {
				v2Object = s.withoutPostV1Fields(t, v2Object)
			}

			if v1Err != nil {
				require.Error(t, v2Err,
					"v1 refuses this InstanceClass but v2 renders it — the migration changed what is accepted")
				return
			}
			require.NoError(t, v2Err,
				"v1 renders this InstanceClass but v2 refuses it — the migration changed what is accepted")
			assert.Equal(t, v1Object, v2Object,
				"the two engines disagree on an edge-case InstanceClass")
		})
	}
}

// checkConfigFixtureCoversTheAxis keeps checkConfigRolloutParity from passing by having nothing to
// mutate. A provider whose v1 checksum read the helm values, or whose v2 template reads .provider,
// depends on the cloud-provider config — and an empty fixture would silently drop exactly the axis
// that hid the vcd regression.
func (s TemplateSuite) checkConfigFixtureCoversTheAxis(t *testing.T) {
	t.Helper()

	contract := s.Contract(t)
	checksumTemplate := s.LegacyChecksumTemplate(t)

	v1ReadsConfig := strings.Contains(string(checksumTemplate), ".Values")
	v2ReadsConfig := strings.Contains(contract.Template, ".provider")
	if !v1ReadsConfig && !v2ReadsConfig {
		return
	}

	assert.NotEmpty(t, s.data().ProviderConfig,
		"the v1 checksum reads .Values=%v and the v2 template reads .provider=%v, so this provider "+
			"depends on the cloud-provider config: the fixture must carry one for the checks to mutate",
		v1ReadsConfig, v2ReadsConfig)
}
