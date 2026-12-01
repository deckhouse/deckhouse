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

package capitemplate

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/deckhouse/deckhouse/go_lib/machinetemplate"

	"github.com/deckhouse/deckhouse/go_lib/machinetemplate/providertest/crdschema"
	"github.com/deckhouse/deckhouse/go_lib/machinetemplate/providertest/fixture"
)

// registrationValue pulls a literal out of `key: {{ b64enc "value" | quote }}`, the shape every
// provider's registration template uses for these two fields.
func registrationValue(t *testing.T, registration []byte, key string) string {
	t.Helper()

	pattern := regexp.MustCompile(key + `:\s*{{\s*b64enc\s+"([^"]+)"`)
	match := pattern.FindSubmatch(registration)
	require.NotNil(t, match, "%s must be declared as a literal in the registration template", key)
	return string(match[1])
}

// checkRolloutFieldsResolveInTheConfig pins providerRolloutFields to the shape of the provider
// subtree of d8-node-manager-cloud-provider — which is the contract, not the
// ProviderClusterConfiguration or the ModuleConfig behind it.
//
// Renaming a key is what breaks: the declared path stops resolving, so the current value compares as
// absent against a snapshot that still holds it, and every machine of the provider rolls.
func (s Suite) checkRolloutFieldsResolveInTheConfig(t *testing.T) {
	t.Helper()

	contract := s.Contract(t)

	for _, field := range contract.ProviderRolloutFields {
		_, found, err := unstructured.NestedFieldNoCopy(s.Data.ProviderConfig, strings.Split(field, ".")...)
		require.NoError(t, err, "providerRolloutFields %s runs through a non-map in the provider config", field)
		assert.True(t, found,
			"providerRolloutFields names %s, but the provider config fixture publishes no such key — "+
				"either the subtree was reshaped and the list was not, or the fixture is stale", field)
	}
}

// checkNoRolloutMeansNoChange is the invariant that matters most: whenever node-controller decides
// NOT to create a generation, the object it would render must be identical to the one already in the
// cluster.
//
// Break it and a user's edit is silently dropped — the machines keep running a configuration the
// InstanceClass no longer describes, and nothing says so. It covers what a rollout-decision test
// cannot: rolloutFields that misses a field the template actually reads, and the empty-value folding
// in the comparison.
func (s Suite) checkNoRolloutMeansNoChange(t *testing.T) {
	t.Helper()

	contract := s.Contract(t)
	fields := crdschema.Fields(t, s.CRDFile(t))
	required := crdschema.Required(t, s.CRDFile(t))
	minimal := crdschema.MinimalSpec(t, s.Data.InstanceClass, required)

	for _, field := range fields {
		for _, base := range []struct {
			name string
			spec map[string]any
		}{
			{name: "from fixture", spec: s.Data.InstanceClass},
			{name: "from minimal", spec: minimal},
		} {
			for _, value := range fieldMutations(t, base.spec, field) {
				t.Run(field.Path+"/"+base.name+"/"+value.name, func(t *testing.T) {
					before := fixture.DeepCopy(t, base.spec)
					after := fixture.DeepCopy(t, before)
					value.apply(after)

					changes, err := machinetemplate.Changes(before, after, contract.RolloutFields)
					require.NoError(t, err)
					if len(changes) > 0 {
						return // a rollout was decided; whether the object changes is not this test's question
					}

					beforeObject, beforeErr := s.Render(t, contract, before, s.Data.ProviderConfig)
					afterObject, afterErr := s.Render(t, contract, after, s.Data.ProviderConfig)
					if beforeErr != nil || afterErr != nil {
						// An InstanceClass the template refuses is not a shape a user can have —
						// the reconcile fails before anything is created.
						return
					}

					assert.Equal(t, beforeObject, afterObject,
						"changing %s produced a different MachineTemplate, but node-controller decided not to roll: "+
							"the user's change would never reach the machines", field.Path)
				})
			}
		}
	}
}
