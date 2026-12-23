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

package derived_status

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"

	v1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
)

func TestRunCloudChecks_NonCloud(t *testing.T) {
	res := RunCloudChecks(CloudCheckInput{
		NodeType:     v1.NodeTypeStatic,
		KindInUse:    "D8TestInstanceClass",
		ClassRefKind: "Wrong",
	})
	assert.False(t, res.Processed)
	assert.Empty(t, res.Error, "non-cloud NG must not run checks or set an error")
}

func TestRunCloudChecks_NoKindInUse(t *testing.T) {
	res := RunCloudChecks(CloudCheckInput{
		NodeType:     v1.NodeTypeCloudEphemeral,
		KindInUse:    "",
		ClassRefKind: "D8TestInstanceClass",
	})
	assert.False(t, res.Processed)
	assert.Empty(t, res.Error)
}

// check #1: classReference.kind must equal the cluster's allowed kind.
func TestRunCloudChecks_KindMismatch(t *testing.T) {
	res := RunCloudChecks(CloudCheckInput{
		NodeType:     v1.NodeTypeCloudEphemeral,
		KindInUse:    "D8TestInstanceClass",
		ClassRefKind: "OtherInstanceClass",
		ClassRefName: "proper1",
	})
	assert.False(t, res.Processed)
	assert.Equal(t,
		"Invalid classReference.kind 'OtherInstanceClass'. Expected 'D8TestInstanceClass'. Please update the NodeGroup to use the correct instance class kind.",
		res.Error)
}

// check #2: the referenced instance class must exist.
func TestRunCloudChecks_UnknownClass(t *testing.T) {
	res := RunCloudChecks(CloudCheckInput{
		NodeType:        v1.NodeTypeCloudEphemeral,
		KindInUse:       "D8TestInstanceClass",
		ClassRefKind:    "D8TestInstanceClass",
		ClassRefName:    "missing",
		KnownClassNames: []string{"proper1", "other"},
	})
	assert.False(t, res.Processed)
	assert.Equal(t,
		"Instance class 'missing' of type 'D8TestInstanceClass' not found. Please create the required instance class or update the NodeGroup to reference an existing one.",
		res.Error)
}

// check #3: scale-from-zero (min==0 && max>0) requires a resolvable capacity.
func TestRunCloudChecks_ScaleFromZeroCapacityFailure(t *testing.T) {
	res := RunCloudChecks(CloudCheckInput{
		NodeType:        v1.NodeTypeCloudEphemeral,
		KindInUse:       "D8TestInstanceClass",
		ClassRefKind:    "D8TestInstanceClass",
		ClassRefName:    "proper1",
		KnownClassNames: []string{"proper1"},
		MinPerZone:      0,
		MaxPerZone:      3,
		CapacityErr:     errors.New("not found"),
	})
	assert.False(t, res.Processed)
	assert.Equal(t,
		"Capacity calculation failed for instance class 'proper1'. The instance type is not found in built-in types and no capacity is set. ScaleFromZero will not work. Please set capacity in the D8TestInstanceClass 'proper1' or use a supported instance type.",
		res.Error)
	assert.Equal(t, &CapacityMissing{InstanceClassKind: "D8TestInstanceClass", InstanceClassName: "proper1", ScaleFromZero: true},
		res.CapacityMissing)
}

// The counterpart of check #3 for a group that does not scale from zero: nothing is withheld — the
// MachineDeployment is rendered without the capacity annotations — but on Cluster API the group has
// no cluster-autoscaler template node, and the NodeGroup says so.
func TestRunCloudChecks_CapacityMissingWarnsWhenMinAboveZero(t *testing.T) {
	const warning = "Capacity calculation failed for instance class 'proper1'. The instance type is not found in built-in types and no capacity is set. The MachineDeployments carry no capacity annotations: while none of the NodeGroup's nodes is registered, cluster-autoscaler skips the NodeGroup when scaling up, and up to version 1.34 fails to scale up any NodeGroup. Please set capacity in the D8TestInstanceClass 'proper1' or use a supported instance type."

	withNodes := &CapacityMissing{InstanceClassKind: "D8TestInstanceClass", InstanceClassName: "proper1"}

	for _, tc := range []struct {
		name        string
		engine      string
		minPerZone  int32
		maxPerZone  int32
		wantWarning string
		wantMissing *CapacityMissing
	}{
		{name: "CAPI group with nodes", engine: EngineCAPI, minPerZone: 1, maxPerZone: 3, wantWarning: warning, wantMissing: withNodes},
		// MCM MachineDeployments carry capacity annotations for scale from zero only, whatever the
		// capacity, so the warning would not name a fix: it waits for step 5b with the engine condition.
		{name: "MCM group with nodes", engine: engineMCM, minPerZone: 1, maxPerZone: 3},
		{name: "a group that holds no node", engine: EngineCAPI, minPerZone: 0, maxPerZone: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := RunCloudChecks(CloudCheckInput{
				NodeType:            v1.NodeTypeCloudEphemeral,
				KindInUse:           "D8TestInstanceClass",
				ClassRefKind:        "D8TestInstanceClass",
				ClassRefName:        "proper1",
				KnownClassNames:     []string{"proper1"},
				MinPerZone:          tc.minPerZone,
				MaxPerZone:          tc.maxPerZone,
				Engine:              tc.engine,
				TemplateCapacityErr: errors.New("not found"),
			})
			assert.True(t, res.Processed, "a warning withholds nothing")
			assert.Empty(t, res.Error)
			assert.Equal(t, tc.wantWarning, res.CapacityWarning)
			assert.Equal(t, tc.wantMissing, res.CapacityMissing)
		})
	}
}

func TestRunCloudChecks_InvalidZones(t *testing.T) {
	res := RunCloudChecks(CloudCheckInput{
		NodeType:        v1.NodeTypeCloudEphemeral,
		KindInUse:       "D8TestInstanceClass",
		ClassRefKind:    "D8TestInstanceClass",
		ClassRefName:    "proper1",
		KnownClassNames: []string{"proper1"},
		SpecZones:       []string{"z9"},
		DefaultZones:    []string{"b", "a", "c"},
	})
	assert.False(t, res.Processed)
	assert.Equal(t,
		"Invalid zones specified: [z9]. Available zones: [a b c]. Please update the NodeGroup to use valid zones.",
		res.Error)
}

// check #4 is skipped when there are no default zones to validate against.
func TestRunCloudChecks_NoDefaultZonesSkipsZoneCheck(t *testing.T) {
	res := RunCloudChecks(CloudCheckInput{
		NodeType:        v1.NodeTypeCloudEphemeral,
		KindInUse:       "D8TestInstanceClass",
		ClassRefKind:    "D8TestInstanceClass",
		ClassRefName:    "proper1",
		KnownClassNames: []string{"proper1"},
		SpecZones:       []string{"whatever"},
		DefaultZones:    nil,
	})
	assert.True(t, res.Processed)
	assert.Empty(t, res.Error)
}

// All checks pass: the NG is processed and receives cloud overlays.
func TestRunCloudChecks_AllPass(t *testing.T) {
	res := RunCloudChecks(CloudCheckInput{
		NodeType:        v1.NodeTypeCloudEphemeral,
		KindInUse:       "D8TestInstanceClass",
		ClassRefKind:    "D8TestInstanceClass",
		ClassRefName:    "proper1",
		KnownClassNames: []string{"proper1"},
		MinPerZone:      1,
		MaxPerZone:      3,
		SpecZones:       []string{"a", "c"},
		DefaultZones:    []string{"a", "b", "c"},
	})
	assert.True(t, res.Processed)
	assert.Empty(t, res.Error)
}

// Processed=false gates the whole cloud overlay away, and every consumer keys its fallback off a
// non-empty Error: the bashible context keeps the last-good entry only when Error is set. A silent
// Processed=false therefore publishes a NodeGroup without instanceClass instead of keeping the
// previous one — a checksum shift on every node. The only legitimate silent case is a NodeGroup
// with no cloud at all.
func TestRunCloudChecks_UnprocessedAlwaysCarriesAReason(t *testing.T) {
	tests := []struct {
		name string
		in   CloudCheckInput
	}{
		{
			name: "wrong kind",
			in: CloudCheckInput{
				NodeType: v1.NodeTypeCloudEphemeral, KindInUse: "AWSInstanceClass",
				ClassRefKind: "YandexInstanceClass", ClassRefName: "worker",
			},
		},
		{
			name: "class not found",
			in: CloudCheckInput{
				NodeType: v1.NodeTypeCloudEphemeral, KindInUse: "AWSInstanceClass",
				ClassRefKind: "AWSInstanceClass", ClassRefName: "worker",
				KnownClassNames: []string{"other"},
			},
		},
		{
			name: "capacity unresolvable for scale from zero",
			in: CloudCheckInput{
				NodeType: v1.NodeTypeCloudEphemeral, KindInUse: "AWSInstanceClass",
				ClassRefKind: "AWSInstanceClass", ClassRefName: "worker",
				KnownClassNames: []string{"worker"},
				MinPerZone:      0, MaxPerZone: 3,
				CapacityErr: errors.New("unknown instance type"),
			},
		},
		{
			name: "unknown zone",
			in: CloudCheckInput{
				NodeType: v1.NodeTypeCloudEphemeral, KindInUse: "AWSInstanceClass",
				ClassRefKind: "AWSInstanceClass", ClassRefName: "worker",
				KnownClassNames: []string{"worker"},
				MinPerZone:      1, MaxPerZone: 3,
				SpecZones: []string{"zzz"}, DefaultZones: []string{"a"},
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := RunCloudChecks(tc.in)

			assert.False(t, got.Processed)
			assert.NotEmpty(t, got.Error, "Processed=false without an Error silently drops the cloud overlay")
		})
	}
}

// A NodeGroup with no cloud is unprocessed on purpose and has nothing to report.
func TestRunCloudChecks_NoCloudIsSilentlyUnprocessed(t *testing.T) {
	got := RunCloudChecks(CloudCheckInput{NodeType: v1.NodeTypeStatic})

	assert.False(t, got.Processed)
	assert.Empty(t, got.Error)
}
