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
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/deckhouse/deckhouse/go_lib/machinetemplate"

	"github.com/deckhouse/deckhouse/go_lib/machinetemplate/providertest/crdschema"
	"github.com/deckhouse/deckhouse/go_lib/machinetemplate/providertest/fixture"
)

func readFile(t *testing.T, path string) []byte {
	t.Helper()

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return data
}

// checkRolloutParity mutates every field of the fixture InstanceClass and requires the v2
// rolloutFields decision to match the v1 checksum decision.
func (s TemplateSuite) checkRolloutParity(t *testing.T) {
	t.Helper()

	contract := s.Contract(t)
	checksumTemplate := s.LegacyChecksumTemplate(t)

	baseChecksum := s.LegacyChecksum(t, checksumTemplate, s.data().InstanceClass, "")

	for _, path := range s.mutationPaths(contract) {
		t.Run(path, func(t *testing.T) {
			// An InstanceClass field added after the v1 checksum was frozen has no v1 counterpart
			// to agree with: v1 cannot hash a field it never knew. Such a field states its reason
			// in RolloutExceptions, the same way provider-config fields introduced with the v2
			// contract do.
			if reason, documented := s.RolloutExceptions[path]; documented {
				t.Skip(reason)
			}

			if reason, excluded := s.postV1Reason(InstanceClassNamespace, path); excluded {
				t.Skip(reason)
			}

			mutated := fixture.Mutate(t, s.data().InstanceClass, path)

			v1Rolls := s.LegacyChecksum(t, checksumTemplate, mutated, "") != baseChecksum

			changes, err := machinetemplate.Changes(s.data().InstanceClass, mutated, contract.RolloutFields)
			require.NoError(t, err)
			v2Rolls := len(changes) > 0

			assert.Equal(t, v1Rolls, v2Rolls,
				"changing %s: v1 checksum rolls=%v, v2 rolloutFields rolls=%v — either fix "+
					"rolloutFields or document the difference in RolloutExceptions",
				path, v1Rolls, v2Rolls)
		})
	}
}

// checkConfigRolloutParity is the second axis of the v1 checksum context: the cloud-provider config.
// checkRolloutParity mutates the InstanceClass only, and rolloutFields can name nothing else, so
// nothing in the v2 contract hints that a provider config change ever recreated machines — yet the
// v1 vcd checksum merged the provider-wide `metadata` into the hash, and the
// VCDClusterConfiguration schema promises that recreation to the user in so many words.
func (s TemplateSuite) checkConfigRolloutParity(t *testing.T) {
	t.Helper()

	contract := s.Contract(t)
	checksumTemplate := s.LegacyChecksumTemplate(t)

	baseChecksum := s.LegacyChecksum(t, checksumTemplate, s.data().InstanceClass, "")

	for _, path := range s.providerMutationPaths(contract) {
		t.Run(path, func(t *testing.T) {
			if reason, documented := s.RolloutExceptions[path]; documented {
				t.Skip(reason)
			}

			if reason, excluded := s.postV1Reason(ProviderNamespace, path); excluded {
				t.Skip(reason)
			}

			mutated := fixture.Mutate(t, s.data().ProviderConfig, path)

			v1Rolls := s.LegacyChecksumWithProvider(t, checksumTemplate, s.data().InstanceClass, mutated, "") != baseChecksum

			changes, err := machinetemplate.Changes(s.data().ProviderConfig, mutated, contract.ProviderRolloutFields)
			require.NoError(t, err)
			v2Rolls := len(changes) > 0

			assert.Equal(t, v1Rolls, v2Rolls,
				"changing provider config %s: v1 checksum rolls=%v, v2 providerRolloutFields rolls=%v — "+
					"either fix providerRolloutFields or document the difference in RolloutExceptions",
				path, v1Rolls, v2Rolls)
		})
	}
}

// checkRolloutParityAgainstCRD takes the field list from the provider's own InstanceClass CRD
// instead of the hand-written fixture, so a field nobody remembered — and therefore nobody put in
// rolloutFields — still gets asked the only question that matters:
//
//	does changing it roll machines under v2 exactly when it rolled them under v1?
//
// A field the provider forgot in rolloutFields fails here as "v1 rolls, v2 does not" (a change the
// user asks for silently not reaching the machines), and a field listed by mistake fails as "v2
// rolls, v1 does not" (a rollout the user did not ask for).
func (s TemplateSuite) checkRolloutParityAgainstCRD(t *testing.T) {
	t.Helper()

	contract := s.Contract(t)
	checksumTemplate := s.LegacyChecksumTemplate(t)

	fields := crdschema.Fields(t, s.Current.CRDFile(t))
	require.NotEmpty(t, fields, "the provider CRD must describe its InstanceClass spec")

	baseChecksum := s.LegacyChecksum(t, checksumTemplate, s.data().InstanceClass, "")

	// Three mutations per field, because the ways a provider file can drift differ: a real new
	// value, an empty one (the shape a GitOps template collapses to), and the field disappearing
	// altogether.
	mutations := []struct {
		name  string
		apply func(spec map[string]any, field crdschema.Field)
	}{
		{name: "set", apply: func(spec map[string]any, field crdschema.Field) {
			fixture.SetPath(spec, field.Path, crdschema.SampleValue(field.Kind))
		}},
		{name: "empty", apply: func(spec map[string]any, field crdschema.Field) {
			fixture.SetPath(spec, field.Path, crdschema.ZeroValue(field.Kind))
		}},
		{name: "removed", apply: func(spec map[string]any, field crdschema.Field) {
			fixture.DeletePath(spec, field.Path)
		}},
	}

	for _, field := range fields {
		for _, mutation := range mutations {
			t.Run(field.Path+"/"+mutation.name, func(t *testing.T) {
				if reason, documented := s.RolloutExceptions[field.Path+"/"+mutation.name]; documented {
					t.Skip(reason)
				}
				if reason, excluded := s.postV1Reason(InstanceClassNamespace, field.Path); excluded {
					t.Skip(reason)
				}

				mutated := fixture.DeepCopy(t, s.data().InstanceClass)
				mutation.apply(mutated, field)

				v1Rolls := s.LegacyChecksum(t, checksumTemplate, mutated, "") != baseChecksum

				changes, err := machinetemplate.Changes(s.data().InstanceClass, mutated, contract.RolloutFields)
				require.NoError(t, err)
				v2Rolls := len(changes) > 0

				assert.Equal(t, v1Rolls, v2Rolls,
					"%s %s (declared in the provider CRD): v1 checksum rolls=%v, rolloutFields roll=%v — "+
						"either the field is missing from rolloutFields, or it is listed there while v1 ignored it",
					mutation.name, field.Path, v1Rolls, v2Rolls)
			})
		}
	}
}

// checkRolloutExceptionsAreLive fails on a RolloutExceptions key that matches no case the rollout
// loops run. Each documented exception turns one case into a t.Skip, so a key left behind after the
// field was renamed or removed would silently exempt nothing today and whatever reuses the name
// tomorrow. The exceptions that are live are logged with their reasons, so a skip is never silent.
func (s TemplateSuite) checkRolloutExceptionsAreLive(t *testing.T) {
	t.Helper()

	if len(s.RolloutExceptions) == 0 {
		return
	}

	contract := s.Contract(t)

	known := map[string]struct{}{}
	for _, path := range s.mutationPaths(contract) {
		known[path] = struct{}{}
	}
	for _, path := range s.providerMutationPaths(contract) {
		known[path] = struct{}{}
	}
	for _, field := range crdschema.Fields(t, s.Current.CRDFile(t)) {
		for _, mutation := range []string{"set", "empty", "removed"} {
			known[field.Path+"/"+mutation] = struct{}{}
		}
	}

	keys := make([]string, 0, len(s.RolloutExceptions))
	for key := range s.RolloutExceptions {
		keys = append(keys, key)
	}
	slices.Sort(keys)

	for _, key := range keys {
		reason := s.RolloutExceptions[key]
		assert.NotEmpty(t, reason, "RolloutExceptions[%q] must say why v1 and v2 disagree", key)
		if _, live := known[key]; !live {
			t.Errorf("RolloutExceptions[%q] matches no rollout case: the field was renamed or removed, drop the exception", key)
			continue
		}
		t.Logf("documented exception %s: %s", key, reason)
	}
}

// checkPostV1FieldsAreReal is what keeps the PostV1Fields escape hatch honest. Every entry both
// narrows a comparison and makes a claim — "v1 has no answer about this path" — and the claim is
// what is checked here, on the archived v1 files themselves: the checksum must ignore the field and
// the v1 template must not render it.
func (s TemplateSuite) checkPostV1FieldsAreReal(t *testing.T) {
	t.Helper()

	if len(s.PostV1Fields) == 0 {
		return
	}

	contract := s.Contract(t)
	checksumTemplate := s.LegacyChecksumTemplate(t)
	baseChecksum := s.LegacyChecksum(t, checksumTemplate, s.data().InstanceClass, "")

	v1Object, err := s.LegacyRender(t, s.data().InstanceClass)
	require.NoError(t, err)
	v2Object, err := s.Render(t, contract, s.data().InstanceClass, s.data().ProviderConfig)
	require.NoError(t, err)
	crdFields := crdschema.Fields(t, s.Current.CRDFile(t))

	for key, reason := range s.PostV1Fields {
		t.Run(key, func(t *testing.T) {
			assert.NotEmpty(t, reason, "an exclusion must say why v1 has no answer about the field")

			namespace, path, split := strings.Cut(key, ".")
			require.True(t, split, "a PostV1Fields key is <namespace>.<path>")
			segments := strings.Split(path, ".")

			switch namespace {
			case InstanceClassNamespace:
				assert.True(t,
					slices.ContainsFunc(crdFields, func(field crdschema.Field) bool { return field.Path == path }),
					"the provider InstanceClass CRD declares no %s", path)

				mutated := fixture.Mutate(t, s.data().InstanceClass, path)
				assert.Equal(t, baseChecksum, s.LegacyChecksum(t, checksumTemplate, mutated, ""),
					"the v1 checksum does react to %s, so v1 does have an answer about it and the "+
						"rollout comparison must not be excluded", path)
			case ProviderNamespace:
				_, found, err := unstructured.NestedFieldNoCopy(s.data().ProviderConfig, segments...)
				require.NoError(t, err)
				assert.True(t, found, "the provider config fixture publishes no %s", path)

				mutated := fixture.Mutate(t, s.data().ProviderConfig, path)
				assert.Equal(t, baseChecksum, s.LegacyChecksumWithProvider(t, checksumTemplate, s.data().InstanceClass, mutated, ""),
					"the v1 checksum does react to provider config %s, so the rollout comparison "+
						"must not be excluded", path)
			case RenderedNamespace:
				_, found, err := unstructured.NestedFieldNoCopy(v2Object, segments...)
				require.NoError(t, err)
				assert.True(t, found, "the template renders no %s", path)

				_, found, err = unstructured.NestedFieldNoCopy(v1Object, segments...)
				require.NoError(t, err)
				assert.False(t, found,
					"the v1 template does render %s, so dropping it from the v2 object hides a real "+
						"difference between the two engines", path)
			default:
				t.Fatalf("unknown PostV1Fields namespace %q", namespace)
			}
		})
	}
}

// checkManualRolloutIDParity checks the operator's explicit lever separately: it does not live in
// the InstanceClass, so the field-mutation loop cannot reach it.
func (s TemplateSuite) checkManualRolloutIDParity(t *testing.T) {
	t.Helper()

	checksumTemplate := s.LegacyChecksumTemplate(t)

	base := s.LegacyChecksum(t, checksumTemplate, s.data().InstanceClass, "")
	rolled := s.LegacyChecksum(t, checksumTemplate, s.data().InstanceClass, "2026-07-31")
	v1Rolls := base != rolled

	// v2 compares the stored manual-rollout-id for every provider, in node-controller rather than
	// in the provider file — see ensureMachineTemplateGeneration. So the only possible difference
	// is a provider whose v1 checksum ignored the annotation, and each such provider has to say so
	// in its suite.
	assert.Equal(t, !s.ManualRolloutIDIgnoredByV1, v1Rolls,
		"the v1 behaviour of manual-rollout-id changed: update the suite or the migration notes")
}
