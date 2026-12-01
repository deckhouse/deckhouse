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
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/deckhouse/deckhouse/go_lib/machinetemplate/providertest/crdschema"
	"github.com/deckhouse/deckhouse/go_lib/machinetemplate/providertest/fixture"
)

// checkEveryFieldIsClassified answers the question the mutation loops cannot: is every field of the
// provider CRD an intentional part of the MachineTemplate contract?
//
// A field outside rolloutFields that no template reads passes every other check — nothing rolls,
// nothing renders, and an omission looks exactly like a decision. That is how a field a provider
// meant to send to the cloud stops reaching it without a single red test. So each field has to be
// declared, either as a rollout field or as NotInMachineTemplate with the reason.
func (s Suite) checkEveryFieldIsClassified(t *testing.T) {
	t.Helper()

	contract := s.Contract(t)
	fields := crdschema.Fields(t, s.CRDFile(t))
	require.NotEmpty(t, fields, "the provider CRD must describe its InstanceClass spec")

	inCRD := map[string]struct{}{}
	for _, field := range fields {
		inCRD[field.Path] = struct{}{}
	}

	for _, field := range fields {
		t.Run(field.Path, func(t *testing.T) {
			reason, declared := s.NotInMachineTemplate[field.Path]
			rollout := rolloutCovers(contract.RolloutFields, field.Path)

			if declared {
				assert.NotEmpty(t, reason,
					"NotInMachineTemplate must say why the MachineTemplate ignores %s", field.Path)
				assert.False(t, rollout,
					"%s is declared both in rolloutFields and in NotInMachineTemplate: pick one", field.Path)
				return
			}

			assert.True(t, rollout,
				"%s is in the provider InstanceClass CRD, but neither rolloutFields nor NotInMachineTemplate "+
					"mentions it: decide whether changing it recreates the machines, and write the answer down",
				field.Path)
		})
	}

	for path, reason := range s.NotInMachineTemplate {
		t.Run("declared/"+path, func(t *testing.T) {
			assert.NotEmpty(t, reason,
				"NotInMachineTemplate must say why the MachineTemplate ignores %s", path)
			_, known := inCRD[path]
			assert.True(t, known,
				"NotInMachineTemplate names %s, but the provider CRD has no such field", path)
		})
	}
}

// checkRolloutFieldsChangeTheObject closes the other half of the contract: a field that recreates
// the machines must reach them.
//
// A rollout field the template stopped rendering is invisible to every other check — the rollout
// decision still matches, the object still looks right, and each edit replaces healthy machines
// with identical ones.
func (s Suite) checkRolloutFieldsChangeTheObject(t *testing.T) {
	t.Helper()

	contract := s.Contract(t)
	fields := crdschema.Fields(t, s.CRDFile(t))

	base, err := s.Render(t, contract, s.Data.InstanceClass, s.Data.ProviderConfig)
	require.NoError(t, err, "the fixture InstanceClass must render")

	for _, field := range fields {
		if !rolloutCovers(contract.RolloutFields, field.Path) {
			continue
		}

		t.Run(field.Path, func(t *testing.T) {
			changed := false
			for _, mutation := range fieldMutations(t, s.Data.InstanceClass, field) {
				mutated := fixture.DeepCopy(t, s.Data.InstanceClass)
				mutation.apply(mutated)

				obj, err := s.Render(t, contract, mutated, s.Data.ProviderConfig)
				if err != nil {
					// A shape the template refuses is not a shape a user can have: the
					// reconciler fails before anything is created.
					continue
				}
				if !reflect.DeepEqual(base, obj) {
					changed = true
					break
				}
			}

			if reason, declared := s.RolloutWithoutRenderChange[field.Path]; declared {
				assert.NotEmpty(t, reason,
					"RolloutWithoutRenderChange must say why %s recreates the machines without changing the object",
					field.Path)
				assert.False(t, changed,
					"%s is declared as a rollout field that does not change the rendered object, but it does: "+
						"drop the declaration", field.Path)
				return
			}

			assert.True(t, changed,
				"%s recreates the machines, but no change to it alters the rendered MachineTemplate: "+
					"the recreated machines would be identical to the ones they replace. Either render the field "+
					"or drop it from rolloutFields", field.Path)
		})
	}

	for path, reason := range s.RolloutWithoutRenderChange {
		t.Run("declared/"+path, func(t *testing.T) {
			assert.NotEmpty(t, reason,
				"RolloutWithoutRenderChange must say why %s recreates the machines without changing the object", path)
			assert.True(t, rolloutCovers(contract.RolloutFields, path),
				"RolloutWithoutRenderChange names %s, but rolloutFields does not: a field that does not roll "+
					"cannot roll without changing the object", path)
		})
	}
}

// rolloutCovers reports whether rolloutFields names path, directly or through an ancestor:
// "runtimeOptions" covers "runtimeOptions.cpuLimit".
func rolloutCovers(fields []string, path string) bool {
	for _, field := range fields {
		if path == field || strings.HasPrefix(path, field+".") {
			return true
		}
	}
	return false
}

type fieldMutation struct {
	name  string
	apply func(spec map[string]any)
}

// fieldMutations are the edits every field-driven check applies. They cover the three shapes a
// provider file can drift on — a real new value, the value a GitOps template collapses to, and the
// field disappearing — plus an edit that keeps the container and changes one entry inside it.
//
// The last one is not redundant: a map keyed by zone (openstack volumeTypeMap) renders nothing for
// a replacement that carries no key the template looks up, so without it a change that really does
// reach the machines reads as a no-op.
func fieldMutations(t *testing.T, spec map[string]any, field crdschema.Field) []fieldMutation {
	t.Helper()

	inPlace := inPlaceMutations(t, spec, field)

	out := make([]fieldMutation, 0, 3+len(inPlace))
	out = append(out,
		fieldMutation{name: "set", apply: func(spec map[string]any) {
			fixture.SetPath(spec, field.Path, sampleValue(t, spec, field))
		}},
		fieldMutation{name: "empty", apply: func(spec map[string]any) {
			fixture.SetPath(spec, field.Path, crdschema.ZeroValue(field.Kind))
		}},
		fieldMutation{name: "removed", apply: func(spec map[string]any) {
			fixture.DeletePath(spec, field.Path)
		}},
	)

	return append(out, inPlace...)
}

// sampleValue is the CRD-typed probe value, moved off the value the fixture already holds: a
// boolean that defaults to true would otherwise "change" to the same true and prove nothing.
func sampleValue(t *testing.T, spec map[string]any, field crdschema.Field) any {
	t.Helper()

	value := crdschema.SampleValue(field.Kind)
	current, present, err := fixture.NestedValue(spec, strings.Split(field.Path, ".")...)
	if err != nil || !present || !reflect.DeepEqual(current, value) {
		return value
	}

	switch field.Kind {
	case "boolean":
		return !current.(bool)
	case "integer", "number":
		return float64(4243)
	default:
		return "crd-parity-2"
	}
}

// inPlaceMutations keep the container and edit what is inside it: the entry the template looks up
// by the fixture zone, and one more key for a map the template iterates or addresses differently.
//
// A replacement value alone is not enough here: a map keyed by zone (openstack volumeTypeMap)
// renders nothing for a map that carries no key the template looks up, so a change that really
// does reach the machines would read as a no-op.
func inPlaceMutations(t *testing.T, spec map[string]any, field crdschema.Field) []fieldMutation {
	t.Helper()

	current, present, err := fixture.NestedValue(spec, strings.Split(field.Path, ".")...)
	if err != nil || !present {
		return nil
	}

	switch value := current.(type) {
	case map[string]any:
		return []fieldMutation{
			{name: "in-place", apply: func(spec map[string]any) {
				probe := any("crd-parity-in-place")
				if existing, ok := value[fixture.Zone]; ok {
					probe = inPlaceProbe(existing)
				}
				fixture.SetPath(spec, field.Path+"."+fixture.Zone, probe)
			}},
			{name: "in-place-new-key", apply: func(spec map[string]any) {
				fixture.SetPath(spec, field.Path+".crd-parity-probe", "crd-parity-in-place")
			}},
		}
	case []any:
		return []fieldMutation{
			{name: "in-place", apply: func(spec map[string]any) {
				extended := make([]any, 0, len(value)+1)
				extended = append(extended, value...)
				fixture.SetPath(spec, field.Path, append(extended, "crd-parity-in-place"))
			}},
		}
	default:
		return nil
	}
}

// inPlaceProbe changes one existing value while keeping its type, so the template still parses it.
func inPlaceProbe(value any) any {
	switch typed := value.(type) {
	case bool:
		return !typed
	case float64:
		return float64(4243)
	case map[string]any:
		probe := map[string]any{"crd-parity-probe": "crd-parity-in-place"}
		for key, nested := range typed {
			probe[key] = nested
		}
		return probe
	case []any:
		extended := make([]any, 0, len(typed)+1)
		extended = append(extended, typed...)
		return append(extended, "crd-parity-in-place")
	default:
		return "crd-parity-in-place"
	}
}
