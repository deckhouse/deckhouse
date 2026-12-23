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

package v1alpha1

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	v1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
)

func boolPtr(v bool) *bool {
	return &v
}

func TestSpecConversion_PreservesSeccompDefault_ToV1(t *testing.T) {
	in := &NodeGroupSpec{
		NodeType: NodeTypeCloud,
		Kubelet: &KubeletSpec{
			SeccompDefault: boolPtr(true),
		},
	}

	out := &v1.NodeGroupSpec{}
	if err := ConvertV1alpha1NodeGroupSpecToV1NodeGroupSpec(in, out, nil); err != nil {
		t.Fatalf("conversion to v1 failed: %v", err)
	}

	if out.Kubelet == nil || out.Kubelet.SeccompDefault == nil || !*out.Kubelet.SeccompDefault {
		t.Fatalf("seccompDefault was not converted to v1")
	}
}

func TestSpecConversion_PreservesSeccompDefault_FromV1(t *testing.T) {
	in := &v1.NodeGroupSpec{
		NodeType: v1.NodeTypeCloudEphemeral,
		Kubelet: &v1.KubeletSpec{
			SeccompDefault: boolPtr(true),
		},
	}

	out := &NodeGroupSpec{}
	if err := ConvertV1NodeGroupSpecToV1alpha1NodeGroupSpec(in, out, nil); err != nil {
		t.Fatalf("conversion from v1 failed: %v", err)
	}

	if out.Kubelet == nil || out.Kubelet.SeccompDefault == nil || !*out.Kubelet.SeccompDefault {
		t.Fatalf("seccompDefault was not converted from v1")
	}
}

// A write issued at v1alpha1 round-trips through the hub, so a systemType the
// conversion drops is stored as Mutable — flipping an immutable group's
// MachineDeployments to bashible bootstrap and re-creating every machine.
func TestSpecConversion_PreservesSystemType_RoundTrip(t *testing.T) {
	tests := []struct {
		name string
		in   SystemType
	}{
		{name: "DeckhouseEngine survives the round-trip", in: SystemTypeDeckhouseEngine},
		{name: "GenericOS survives the round-trip", in: SystemTypeGenericOS},
		{name: "immutable survives the round-trip", in: SystemTypeLegacyImmutable},
		{name: "mutable survives the round-trip", in: SystemTypeLegacyMutable},
		{name: "unset stays unset", in: ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			src := &NodeGroupSpec{NodeType: NodeTypeCloud, SystemType: tc.in}

			hub := &v1.NodeGroupSpec{}
			if err := ConvertV1alpha1NodeGroupSpecToV1NodeGroupSpec(src, hub, nil); err != nil {
				t.Fatalf("conversion to v1 failed: %v", err)
			}
			if hub.SystemType != v1.SystemType(tc.in) {
				t.Fatalf("systemType in v1 = %q, want %q", hub.SystemType, tc.in)
			}

			back := &NodeGroupSpec{}
			if err := ConvertV1NodeGroupSpecToV1alpha1NodeGroupSpec(hub, back, nil); err != nil {
				t.Fatalf("conversion from v1 failed: %v", err)
			}
			if back.SystemType != tc.in {
				t.Fatalf("systemType after the round-trip = %q, want %q", back.SystemType, tc.in)
			}
		})
	}
}

// lostInV1alpha1 lists the v1 status fields v1alpha1 has no room for. Every other field has to survive
// v1 -> v1alpha1 -> v1: a write through v1alpha1 (a GitOps manifest, `kubectl label
// ng.v1alpha1.deckhouse.io`) sends the stored object through the conversion webhook and back, and
// whatever the converters drop is erased from the cluster.
var lostInV1alpha1 = map[string]string{
	"Conditions": "v1alpha1 has no conditions; they are gone until the status controller's next pass",
}

// The round trip walks v1.NodeGroupStatus by reflection, so the next status field fails here
// until the converters carry it or lostInV1alpha1 names it.
func TestStatusConversion_RoundTripKeepsEveryV1Field(t *testing.T) {
	var want v1.NodeGroupStatus
	next := 0
	fillNonZero(t, reflect.ValueOf(&want).Elem(), "status", &next)

	got := statusRoundTrip(t, want)

	wantV, gotV := reflect.ValueOf(want), reflect.ValueOf(got)
	for i := 0; i < wantV.NumField(); i++ {
		name := wantV.Type().Field(i).Name
		if _, lost := lostInV1alpha1[name]; lost {
			if !gotV.Field(i).IsZero() {
				t.Errorf("status.%s survives the round trip now: drop it from lostInV1alpha1", name)
			}
			continue
		}
		if !reflect.DeepEqual(wantV.Field(i).Interface(), gotV.Field(i).Interface()) {
			t.Errorf("status.%s does not survive v1 -> v1alpha1 -> v1:\nwant %#v\n got %#v",
				name, wantV.Field(i).Interface(), gotV.Field(i).Interface())
		}
	}
}

// Readers of status.machineDeployments tell "not published" (absent) from "no MachineDeployments"
// ([]), so a write through v1alpha1 must not turn one into the other.
func TestStatusConversion_MachineDeploymentsKeepAbsentApartFromEmpty(t *testing.T) {
	tests := []struct {
		name string
		in   []v1.MachineDeploymentRef
	}{
		{name: "absent stays absent", in: nil},
		{name: "empty stays empty", in: []v1.MachineDeploymentRef{}},
		{name: "names and deleting stay as they are", in: []v1.MachineDeploymentRef{
			{Name: "whatever-worker-abcd1234"},
			{Name: "whatever-worker-efgh5678", Deleting: true},
		}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := statusRoundTrip(t, v1.NodeGroupStatus{MachineDeployments: tc.in})
			if !reflect.DeepEqual(got.MachineDeployments, tc.in) {
				t.Fatalf("machineDeployments after the round trip = %#v, want %#v", got.MachineDeployments, tc.in)
			}
		})
	}
}

// statusRoundTrip converts a v1 status to v1alpha1 and back the way the conversion webhook does:
// the v1alpha1 object crosses the wire as JSON, so a tag that drops an empty value loses it here.
func statusRoundTrip(t *testing.T, in v1.NodeGroupStatus) v1.NodeGroupStatus {
	t.Helper()

	alpha := &NodeGroup{}
	if err := alpha.ConvertFrom(&v1.NodeGroup{Status: in}); err != nil {
		t.Fatalf("convert from v1 failed: %v", err)
	}

	raw, err := json.Marshal(alpha)
	if err != nil {
		t.Fatalf("marshal v1alpha1: %v", err)
	}
	decoded := &NodeGroup{}
	if err := json.Unmarshal(raw, decoded); err != nil {
		t.Fatalf("unmarshal v1alpha1: %v", err)
	}

	hub := &v1.NodeGroup{}
	if err := decoded.ConvertTo(hub); err != nil {
		t.Fatalf("convert to v1 failed: %v", err)
	}
	return hub.Status
}

// fillNonZero gives every exported field under v its own non-zero value, one element in every
// slice and a value behind every pointer, so a converter that drops or swaps a field shows up. A
// kind it cannot fill fails the test instead of leaving a field zero and passing unchecked.
func fillNonZero(t *testing.T, v reflect.Value, path string, next *int) {
	t.Helper()

	*next++
	switch v.Kind() {
	case reflect.String:
		v.SetString(fmt.Sprintf("%s-%d", path, *next))
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int32, reflect.Int64:
		v.SetInt(int64(*next))
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fillNonZero(t, v.Elem(), path, next)
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		fillNonZero(t, v.Index(0), path+"[0]", next)
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if field := v.Type().Field(i); field.IsExported() {
				fillNonZero(t, v.Field(i), path+"."+field.Name, next)
			}
		}
	default:
		t.Fatalf("%s: fillNonZero cannot fill a %s", path, v.Kind())
	}
}
