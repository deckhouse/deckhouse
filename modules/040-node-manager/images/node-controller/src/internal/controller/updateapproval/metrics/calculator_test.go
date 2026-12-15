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

package metrics

import (
	"fmt"
	"sync"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"

	v1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
	ua "github.com/deckhouse/node-controller/internal/controller/updateapproval/common"
)

func TestCalculateNodeStatus(t *testing.T) {
	automaticNG := &v1.NodeGroup{Spec: v1.NodeGroupSpec{
		Disruptions: &v1.DisruptionsSpec{ApprovalMode: v1.DisruptionApprovalModeAutomatic},
	}}
	manualNG := &v1.NodeGroup{Spec: v1.NodeGroupSpec{
		Disruptions: &v1.DisruptionsSpec{ApprovalMode: v1.DisruptionApprovalModeManual},
	}}

	tests := []struct {
		name            string
		node            ua.NodeInfo
		ng              *v1.NodeGroup
		desiredChecksum string
		want            string
	}{
		{
			name: "waiting for approval has highest priority",
			node: ua.NodeInfo{IsWaitingForApproval: true, IsApproved: true},
			ng:   automaticNG,
			want: "WaitingForApproval",
		},
		{
			name: "approved, disruption required and draining",
			node: ua.NodeInfo{IsApproved: true, IsDisruptionRequired: true, IsDraining: true},
			ng:   automaticNG,
			want: "DrainingForDisruption",
		},
		{
			name: "draining without disruption required",
			node: ua.NodeInfo{IsDraining: true},
			ng:   automaticNG,
			want: "Draining",
		},
		{
			name: "drained",
			node: ua.NodeInfo{IsDrained: true},
			ng:   automaticNG,
			want: "Drained",
		},
		{
			name: "approved, disruption required, automatic mode",
			node: ua.NodeInfo{IsApproved: true, IsDisruptionRequired: true},
			ng:   automaticNG,
			want: "WaitingForDisruptionApproval",
		},
		{
			name: "approved, disruption required, manual mode",
			node: ua.NodeInfo{IsApproved: true, IsDisruptionRequired: true},
			ng:   manualNG,
			want: "WaitingForManualDisruptionApproval",
		},
		{
			name: "approved and disruption approved",
			node: ua.NodeInfo{IsApproved: true, IsDisruptionApproved: true},
			ng:   automaticNG,
			want: "DisruptionApproved",
		},
		{
			name: "approved only",
			node: ua.NodeInfo{IsApproved: true},
			ng:   automaticNG,
			want: "Approved",
		},
		{
			name: "rolling update",
			node: ua.NodeInfo{IsRollingUpdate: true},
			ng:   automaticNG,
			want: "RollingUpdate",
		},
		{
			name: "empty checksum",
			node: ua.NodeInfo{ConfigurationChecksum: ""},
			ng:   automaticNG,
			want: "UpdateFailedNoConfigChecksum",
		},
		{
			name:            "checksum differs from desired",
			node:            ua.NodeInfo{ConfigurationChecksum: "old"},
			ng:              automaticNG,
			desiredChecksum: "new",
			want:            "ToBeUpdated",
		},
		{
			name:            "checksum equals desired",
			node:            ua.NodeInfo{ConfigurationChecksum: "same"},
			ng:              automaticNG,
			desiredChecksum: "same",
			want:            "UpToDate",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := CalculateNodeStatus(tt.node, tt.ng, tt.desiredChecksum); got != tt.want {
				t.Fatalf("CalculateNodeStatus() = %q, want %q", got, tt.want)
			}
		})
	}
}

func gaugeValue(t *testing.T, node, nodeGroup, status string) float64 {
	t.Helper()
	var m dto.Metric
	g, err := updateApprovalNodeGroupNodeStatus.GetMetricWithLabelValues(node, nodeGroup, status)
	if err != nil {
		t.Fatalf("get metric: %v", err)
	}
	if err := g.Write(&m); err != nil {
		t.Fatalf("write metric: %v", err)
	}
	return m.GetGauge().GetValue()
}

func TestSetNodeStatusMetrics_OnlyMatchingStatusIsOne(t *testing.T) {
	updateApprovalNodeGroupNodeStatus.Reset()

	SetNodeStatusMetrics("n1", "worker", "Approved")

	if got := gaugeValue(t, "n1", "worker", "Approved"); got != 1 {
		t.Fatalf("expected Approved gauge = 1, got %v", got)
	}
	if got := gaugeValue(t, "n1", "worker", "WaitingForApproval"); got != 0 {
		t.Fatalf("expected WaitingForApproval gauge = 0, got %v", got)
	}
	if got := gaugeValue(t, "n1", "worker", "UpToDate"); got != 0 {
		t.Fatalf("expected UpToDate gauge = 0, got %v", got)
	}
}

func TestSetNodeMetrics_DerivesStatusFromNode(t *testing.T) {
	updateApprovalNodeGroupNodeStatus.Reset()

	node := ua.NodeInfo{Name: "n2", NodeGroup: "worker", IsWaitingForApproval: true}
	ng := &v1.NodeGroup{}

	SetNodeMetrics(node, ng, "checksum")

	if got := gaugeValue(t, "n2", "worker", "WaitingForApproval"); got != 1 {
		t.Fatalf("expected WaitingForApproval gauge = 1, got %v", got)
	}
	if got := gaugeValue(t, "n2", "worker", "Approved"); got != 0 {
		t.Fatalf("expected Approved gauge = 0, got %v", got)
	}
}

func TestRegister_AddsCollectorToControllerRegistry(t *testing.T) {
	// Clean state in case another test in this binary already registered it.
	ctrlmetrics.Registry.Unregister(updateApprovalNodeGroupNodeStatus)

	Register()
	t.Cleanup(func() { ctrlmetrics.Registry.Unregister(updateApprovalNodeGroupNodeStatus) })

	updateApprovalNodeGroupNodeStatus.Reset()
	SetNodeStatusMetrics("reg-node", "worker", "Approved")

	families, err := ctrlmetrics.Registry.Gather()
	if err != nil {
		t.Fatalf("gather registry: %v", err)
	}
	found := false
	for _, fam := range families {
		if fam.GetName() == "node_group_node_status" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("expected node_group_node_status metric family to be registered")
	}
}

func resetMetricsForTest() {
	trackedNodesMu.Lock()
	clear(trackedNodes)
	trackedNodesMu.Unlock()

	updateApprovalNodeGroupNodeStatus.Reset()
}

func hasSeries(t *testing.T, nodeGroup, nodeName string) bool {
	t.Helper()

	reg := prometheus.NewRegistry()
	if err := reg.Register(updateApprovalNodeGroupNodeStatus); err != nil {
		t.Fatalf("register gauge: %v", err)
	}

	families, err := reg.Gather()
	if err != nil {
		t.Fatalf("gather registry: %v", err)
	}

	for _, fam := range families {
		if fam.GetName() != "node_group_node_status" {
			continue
		}

		for _, m := range fam.GetMetric() {
			var gotGroup, gotNode bool

			for _, lp := range m.GetLabel() {
				if lp.GetName() == "node_group" && lp.GetValue() == nodeGroup {
					gotGroup = true
				}

				if lp.GetName() == "node" && lp.GetValue() == nodeName {
					gotNode = true
				}
			}

			if gotGroup && gotNode {
				return true
			}
		}
	}

	return false
}

func TestSyncNodeGroupMetrics_DeletesRemovedNodes(t *testing.T) {
	resetMetricsForTest()

	ng := &v1.NodeGroup{ObjectMeta: metav1.ObjectMeta{Name: "worker"}}
	otherNG := &v1.NodeGroup{ObjectMeta: metav1.ObjectMeta{Name: "system"}}

	SyncNodeGroupMetrics(ng, []ua.NodeInfo{
		{Name: "n1", NodeGroup: "worker"},
		{Name: "n2", NodeGroup: "worker", ConfigurationChecksum: "abc"},
	}, "abc")
	SyncNodeGroupMetrics(otherNG, []ua.NodeInfo{
		{Name: "s1", NodeGroup: "system", ConfigurationChecksum: "abc"},
	}, "abc")

	if got := gaugeValue(t, "n1", "worker", "UpdateFailedNoConfigChecksum"); got != 1 {
		t.Fatalf("expected UpdateFailedNoConfigChecksum=1 for n1, got %v", got)
	}

	SyncNodeGroupMetrics(ng, []ua.NodeInfo{
		{Name: "n2", NodeGroup: "worker", ConfigurationChecksum: "abc"},
	}, "abc")

	if hasSeries(t, "worker", "n1") {
		t.Fatal("expected stale series for removed node n1 to be deleted")
	}

	if !hasSeries(t, "worker", "n2") {
		t.Fatal("expected series for remaining node n2 to stay")
	}

	if !hasSeries(t, "system", "s1") {
		t.Fatal("expected series for unrelated group system to stay")
	}

	SyncNodeGroupMetrics(ng, nil, "abc")

	if hasSeries(t, "worker", "n2") {
		t.Fatal("expected series for last node n2 to be deleted when group becomes empty")
	}

	trackedNodesMu.Lock()
	_, exists := trackedNodes["worker"]
	trackedNodesMu.Unlock()

	if exists {
		t.Fatal("expected empty nodegroup entry to be removed from trackedNodes")
	}
}

func TestDeleteNodeGroupMetrics_ClearsGaugeAndTracking(t *testing.T) {
	resetMetricsForTest()

	ng := &v1.NodeGroup{ObjectMeta: metav1.ObjectMeta{Name: "ephemeral"}}
	SyncNodeGroupMetrics(ng, []ua.NodeInfo{
		{Name: "e1", NodeGroup: "ephemeral"},
	}, "abc")

	DeleteNodeGroupMetrics("ephemeral")

	if hasSeries(t, "ephemeral", "e1") {
		t.Fatal("expected series for deleted nodegroup to be cleared")
	}

	trackedNodesMu.Lock()
	_, exists := trackedNodes["ephemeral"]
	trackedNodesMu.Unlock()

	if exists {
		t.Fatal("expected deleted nodegroup entry to be removed from trackedNodes")
	}
}

func TestSyncNodeGroupMetrics_ConcurrentNodeGroups(t *testing.T) {
	resetMetricsForTest()

	const groups = 8

	var wg sync.WaitGroup
	for i := range groups {
		wg.Go(func() {
			ngName := fmt.Sprintf("group-%d", i)
			ng := &v1.NodeGroup{ObjectMeta: metav1.ObjectMeta{Name: ngName}}
			n1 := ua.NodeInfo{Name: fmt.Sprintf("node-%d-1", i), NodeGroup: ngName}
			n2 := ua.NodeInfo{Name: fmt.Sprintf("node-%d-2", i), NodeGroup: ngName, ConfigurationChecksum: "abc"}

			SyncNodeGroupMetrics(ng, []ua.NodeInfo{n1, n2}, "abc")
			SyncNodeGroupMetrics(ng, []ua.NodeInfo{n2}, "abc")
			DeleteNodeGroupMetrics(ngName)
		})
	}

	wg.Wait()

	trackedNodesMu.Lock()
	remaining := len(trackedNodes)
	trackedNodesMu.Unlock()

	if remaining != 0 {
		t.Fatalf("expected no tracked groups remaining, got %d", remaining)
	}
}
