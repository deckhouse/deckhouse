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

package standby

import (
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/intstr"
)

// The TestCompute_ErrorN_ tests follow the standby errors of the hook before this package:
//  1. requests came from the Node last in the snapshot, that is last by name;
//  2. the cap by the group maximum counted only Ready schedulable Nodes, so NotReady and cordoned Nodes looked like room;
//  3. requests followed one Node, so another Node changed them and recreated every holder;
//  4. a Node without status.allocatable gave zero requests;
//  5. standby "0%" and "00" kept one holder.

func readyNode(cpu, memory string) Node {
	return Node{Ready: true, CPU: resource.MustParse(cpu), Memory: resource.MustParse(memory)}
}

func notReady(node Node) Node {
	node.Ready = false
	return node
}

func cordoned(node Node) Node {
	node.Unschedulable = true
	return node
}

func nodes(count int, node Node) []Node {
	result := make([]Node, count)
	for i := range result {
		result[i] = node
	}
	return result
}

func settings(standby intstr.IntOrString, maxPerZone, zones int, rate int64) Settings {
	return Settings{Standby: standby, MaxPerZone: maxPerZone, Zones: zones, OverprovisioningRate: rate}
}

func enabled(replicas int, cpu, memory string) Result {
	return Result{Enabled: true, Replicas: replicas, CPU: cpu, Memory: memory}
}

type computeTest struct {
	name    string
	in      Input
	want    Result
	wantErr bool
}

func runComputeTests(t *testing.T, tests []computeTest) {
	t.Helper()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Compute(tt.in)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("Compute() = %+v, want an error", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("Compute() error: %v", err)
			}
			if got != tt.want {
				t.Errorf("Compute() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestCompute_Error1_RequestsDoNotDependOnNodeOrder(t *testing.T) {
	newest := readyNode("8", "16Gi")
	oldest := readyNode("2", "4Gi")
	middle := readyNode("4", "8Gi")
	s := settings(intstr.FromInt32(2), 10, 1, 50)
	want := enabled(2, "1", "2048Mi")

	runComputeTests(t, []computeTest{
		{name: "smallest Node first", in: Input{Settings: s, Nodes: []Node{oldest, middle, newest}}, want: want},
		{name: "smallest Node in the middle", in: Input{Settings: s, Nodes: []Node{newest, oldest, middle}}, want: want},
		{name: "smallest Node last", in: Input{Settings: s, Nodes: []Node{newest, middle, oldest}}, want: want},
	})
}

// The examples follow the design of the cap: max 10 and rate 50 unless the name says otherwise.
func TestCompute_Error2_MaxCountsAllNodesButStartingOnes(t *testing.T) {
	now := time.Date(2026, time.October, 26, 12, 0, 0, 0, time.UTC)
	// Every Node is a minute old unless a case makes it older: a Ready Node takes room at any age.
	node := readyNode("4", "8Gi")
	node.Created = now.Add(-time.Minute)
	notReadyFor := func(age time.Duration) Node {
		n := notReady(node)
		n.Created = now.Add(-age)
		return n
	}
	in := func(s Settings, readyHolders int, groupNodes ...[]Node) Input {
		var all []Node
		for _, n := range groupNodes {
			all = append(all, n...)
		}
		return Input{Settings: s, Nodes: all, ReadyHolders: readyHolders, Now: now}
	}
	five := intstr.FromInt32(5)
	max10 := settings(five, 10, 1, 50)

	runComputeTests(t, []computeTest{
		{
			name: "A: 8 Ready Nodes and 3 Ready holders leave room for 2 pending holders",
			in:   in(max10, 3, nodes(8, node)),
			want: enabled(5, "2", "4096Mi"),
		},
		{
			name: "B: a group at the maximum keeps its 3 Ready holders",
			in:   in(max10, 3, nodes(10, node)),
			want: enabled(3, "2", "4096Mi"),
		},
		{
			name: "C: 9 Ready Nodes and 3 Ready holders leave room for 1 pending holder",
			in:   in(max10, 3, nodes(9, node)),
			want: enabled(4, "2", "4096Mi"),
		},
		{
			name: "D: 2 NotReady Nodes starting for the pending holders keep their room",
			in:   in(max10, 3, nodes(8, node), nodes(2, notReadyFor(5*time.Minute))),
			want: enabled(5, "2", "4096Mi"),
		},
		{
			name: "D, the NotReady Nodes are older than 15 minutes and take room",
			in:   in(max10, 3, nodes(8, node), nodes(2, notReadyFor(20*time.Minute))),
			want: enabled(3, "2", "4096Mi"),
		},
		{
			name: "D, the NotReady Nodes are 15 minutes old and take room",
			in:   in(max10, 3, nodes(8, node), nodes(2, notReadyFor(15*time.Minute))),
			want: enabled(3, "2", "4096Mi"),
		},
		{
			name: "D, the NotReady Nodes are a second younger than 15 minutes and keep their room",
			in:   in(max10, 3, nodes(8, node), nodes(2, notReadyFor(15*time.Minute-time.Second))),
			want: enabled(5, "2", "4096Mi"),
		},
		{
			name: "E: cordoned Nodes take room, one holder is kept",
			in:   in(max10, 0, nodes(8, node), nodes(2, cordoned(node))),
			want: enabled(1, "2", "4096Mi"),
		},
		{
			name: "F: max 20, 2 Ready Nodes, standby 30",
			in:   in(settings(intstr.FromInt32(30), 20, 1, 50), 0, nodes(2, node)),
			want: enabled(18, "2", "4096Mi"),
		},
		{
			name: "J: rate 30, 9 Ready Nodes: the room of one Node is one holder whatever the rate",
			in:   in(settings(five, 10, 1, 30), 0, nodes(9, node)),
			want: enabled(1, "1200m", "2457Mi"),
		},
	})
}

func TestCompute_Error3_RequestsIgnoreNodesAboveTheSmallest(t *testing.T) {
	smallest := readyNode("4", "8Gi")
	s := settings(intstr.FromInt32(2), 10, 1, 50)
	want := enabled(2, "2", "4096Mi")

	runComputeTests(t, []computeTest{
		{name: "one Node", in: Input{Settings: s, Nodes: []Node{smallest}}, want: want},
		{name: "a bigger Node joins", in: Input{Settings: s, Nodes: []Node{smallest, readyNode("8", "16Gi")}}, want: want},
		{name: "a Node bigger in CPU only joins", in: Input{Settings: s, Nodes: []Node{smallest, readyNode("16", "8Gi")}}, want: want},
		{name: "a smaller NotReady Node joins", in: Input{Settings: s, Nodes: []Node{smallest, notReady(readyNode("2", "4Gi"))}}, want: want},
		{name: "a smaller cordoned Node joins", in: Input{Settings: s, Nodes: []Node{smallest, cordoned(readyNode("2", "4Gi"))}}, want: want},
	})
}

func TestCompute_Error4_NodeWithoutAllocatableIsSkipped(t *testing.T) {
	s := settings(intstr.FromInt32(2), 10, 1, 50)
	withoutAllocatable := Node{Ready: true}
	withoutMemory := Node{Ready: true, CPU: resource.MustParse("2")}

	runComputeTests(t, []computeTest{
		{
			name: "the only Node reports no allocatable",
			in:   Input{Settings: s, Nodes: []Node{withoutAllocatable}},
			want: enabled(2, "500m", "1024Mi"),
		},
		{
			name: "a Node without allocatable next to one with it",
			in:   Input{Settings: s, Nodes: []Node{withoutAllocatable, readyNode("6", "4126652008")}},
			want: enabled(2, "3", "1967Mi"),
		},
		{
			name: "a Node reports CPU but no memory",
			in:   Input{Settings: s, Nodes: []Node{withoutMemory, readyNode("6", "4126652008")}},
			want: enabled(2, "3", "1967Mi"),
		},
	})
}

func TestCompute_Error5_ZeroStandbyInAnyNotationDisablesStandby(t *testing.T) {
	in := func(standby intstr.IntOrString) Input {
		return Input{Settings: settings(standby, 10, 1, 50), Nodes: []Node{readyNode("4", "8Gi")}}
	}

	runComputeTests(t, []computeTest{
		{name: "integer 0", in: in(intstr.FromInt32(0)), want: Result{}},
		{name: `string "0"`, in: in(intstr.FromString("0")), want: Result{}},
		{name: `string "00"`, in: in(intstr.FromString("00")), want: Result{}},
		{name: `string "0%"`, in: in(intstr.FromString("0%")), want: Result{}},
		{name: `string "000%"`, in: in(intstr.FromString("000%")), want: Result{}},
		{name: `string "01" is one holder`, in: in(intstr.FromString("01")), want: enabled(1, "2", "4096Mi")},
		{name: "not a number", in: in(intstr.FromString("two")), wantErr: true},
		{name: "a percent sign only", in: in(intstr.FromString("%")), wantErr: true},
		{name: "negative integer", in: in(intstr.FromInt32(-1)), wantErr: true},
		{name: "negative string", in: in(intstr.FromString("-1")), wantErr: true},
	})
}

func TestCompute_TwoNodesWithDifferentAllocatable_Minimum(t *testing.T) {
	s := settings(intstr.FromInt32(2), 10, 1, 50)

	runComputeTests(t, []computeTest{
		{
			name: "one Node smaller in both",
			in:   Input{Settings: s, Nodes: []Node{readyNode("6", "4126652008"), readyNode("4", "2063326004")}},
			want: enabled(2, "2", "983Mi"),
		},
		{
			// The holder has to fit on either Node, so CPU and memory are taken from different Nodes.
			name: "each Node smaller in one resource",
			in:   Input{Settings: s, Nodes: []Node{readyNode("4", "16Gi"), readyNode("8", "8Gi")}},
			want: enabled(2, "2", "4096Mi"),
		},
	})
}

// Without a Node that reports allocatable the holders request rate percent of a Node of 1 CPU and 2Gi.
func TestCompute_NoNodes_Defaults(t *testing.T) {
	runComputeTests(t, []computeTest{
		{name: "rate 50", in: Input{Settings: settings(intstr.FromInt32(2), 10, 1, 50)}, want: enabled(2, "500m", "1024Mi")},
		{name: "rate 80", in: Input{Settings: settings(intstr.FromInt32(2), 10, 1, 80)}, want: enabled(2, "800m", "1638Mi")},
		{
			name: "only Nodes without allocatable",
			in: Input{
				Settings: settings(intstr.FromInt32(2), 10, 1, 50),
				Nodes:    []Node{{Ready: true}, notReady(Node{})},
			},
			want: enabled(2, "500m", "1024Mi"),
		},
	})
}

// When no Node of the group is Ready and schedulable, the requests come from the Nodes that are
// there, NotReady or cordoned, and stay what they were: the reboot or the drain of the only Node
// must not swing the requests to the defaults and back, which would recreate the holders twice.
func TestCompute_NoReadySchedulableNodes_RequestsStayFromTheNodesPresent(t *testing.T) {
	s := settings(intstr.FromInt32(2), 10, 1, 50)
	small, big := readyNode("2", "4Gi"), readyNode("4", "8Gi")
	want := enabled(2, "1", "2048Mi")

	runComputeTests(t, []computeTest{
		{name: "both Ready", in: Input{Settings: s, Nodes: []Node{small, big}}, want: want},
		{name: "all Nodes NotReady: requests the same", in: Input{Settings: s, Nodes: []Node{notReady(small), notReady(big)}}, want: want},
		{name: "all Nodes cordoned: requests the same", in: Input{Settings: s, Nodes: []Node{cordoned(small), cordoned(big)}}, want: want},
		{name: "NotReady and cordoned: the smallest of them", in: Input{Settings: s, Nodes: []Node{notReady(big), cordoned(small)}}, want: want},
		{
			name: "a Ready schedulable Node wins over a smaller NotReady one",
			in:   Input{Settings: s, Nodes: []Node{big, notReady(small)}},
			want: enabled(2, "2", "4096Mi"),
		},
	})
}

func TestCompute_PercentRoundsDown(t *testing.T) {
	in := func(standby string, maxPerZone, zones int) Input {
		return Input{Settings: settings(intstr.FromString(standby), maxPerZone, zones, 50)}
	}

	runComputeTests(t, []computeTest{
		{name: "25% of 10 is 2", in: in("25%", 5, 2), want: enabled(2, "500m", "1024Mi")},
		{name: "19% of 10 is 1", in: in("19%", 10, 1), want: enabled(1, "500m", "1024Mi")},
		{name: "33% of 60 is 19", in: in("33%", 20, 3), want: enabled(19, "500m", "1024Mi")},
		{name: "5% of 10 is zero, one holder is kept", in: in("5%", 10, 1), want: enabled(1, "500m", "1024Mi")},
		{name: "100% of 10 is 10", in: in("100%", 10, 1), want: enabled(10, "500m", "1024Mi")},
	})
}

func TestCompute_InvalidOverprovisioningRate(t *testing.T) {
	runComputeTests(t, []computeTest{
		{name: "zero", in: Input{Settings: settings(intstr.FromInt32(2), 10, 1, 0)}, wantErr: true},
		{name: "over 100", in: Input{Settings: settings(intstr.FromInt32(2), 10, 1, 101)}, wantErr: true},
	})
}

func TestRequested(t *testing.T) {
	ptr := func(v intstr.IntOrString) *intstr.IntOrString { return &v }

	tests := []struct {
		name    string
		standby *intstr.IntOrString
		want    bool
	}{
		{name: "unset", standby: nil, want: false},
		{name: "integer 0", standby: ptr(intstr.FromInt32(0)), want: false},
		{name: `string "0"`, standby: ptr(intstr.FromString("0")), want: false},
		{name: `string "00"`, standby: ptr(intstr.FromString("00")), want: false},
		{name: `string "0%"`, standby: ptr(intstr.FromString("0%")), want: false},
		{name: "integer 2", standby: ptr(intstr.FromInt32(2)), want: true},
		{name: `string "10%"`, standby: ptr(intstr.FromString("10%")), want: true},
		{name: "not a number is left to Compute", standby: ptr(intstr.FromString("two")), want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Requested(tt.standby); got != tt.want {
				t.Errorf("Requested() = %v, want %v", got, tt.want)
			}
		})
	}
}
