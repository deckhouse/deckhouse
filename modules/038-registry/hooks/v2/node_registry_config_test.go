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

package v2

import (
	"os"
	"testing"

	sdkpkg "github.com/deckhouse/module-sdk/pkg"
	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/deckhouse/deckhouse/pkg/metrics-storage/operation"
)

const bashibleSteps = "../../../../candi/bashible/common-steps/all/"

func TestTheForeignConfigFilterReportsTheNodeNameAndRuntime(t *testing.T) {
	node := func(labels map[string]any) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "v1",
			"kind":       "Node",
			"metadata":   map[string]any{"name": "master-0", "labels": labels},
		}}
	}

	for cri, want := range map[string]foreignConfigNode{
		"containerd":   {Name: "master-0", CRI: "containerd"},
		"containerdv2": {Name: "master-0", CRI: "containerdv2"},
		"":             {Name: "master-0"},
	} {
		labels := map[string]any{ForeignConfigLabel: ForeignConfigLabelValue}
		if cri != "" {
			labels[criTypeLabel] = cri
		}

		result, err := filterForeignConfigNode(node(labels))
		require.NoError(t, err)
		assert.Equal(t, want, result, "cri-type %q", cri)
	}
}

// The labels are a contract with the bashible steps that write them: a typo on either side turns the
// warning into silence, so the spellings are read from the steps themselves.
func TestTheLabelsAreSpelledTheWayBashibleWritesThem(t *testing.T) {
	registryStep, err := os.ReadFile(bashibleSteps + "091_check_containerd_conf.d.sh.tpl")
	require.NoError(t, err)
	assert.Contains(t, string(registryStep), ForeignConfigLabel+"=${label_value}")
	assert.Contains(t, string(registryStep), `label_value="`+ForeignConfigLabelValue+`"`)

	criStep, err := os.ReadFile(bashibleSteps + "032_set_cri_type_label.sh.tpl")
	require.NoError(t, err)
	assert.Contains(t, string(criStep), criTypeLabel+"=${label_value}")
	assert.Contains(t, string(criStep), "| lower",
		"the step writes `cri` in lower case, so containerd v1 (`Containerd`) reads as "+criTypeContainerdV1)
}

func TestOnlyTheNodesWhoseStep032RefusesTheFileAreReported(t *testing.T) {
	nodes := []foreignConfigNode{
		{Name: "worker-v1", CRI: "containerd"},
		{Name: "worker-v2", CRI: "containerdv2"},
		{Name: "master-unlabelled"},
	}

	assert.Equal(t, []string{"master-unlabelled", "worker-v1", "worker-v2"},
		nodesRefusingForeignConfig(nodes, true),
		"with the module configuring the nodes, step 032 refuses the file on every runtime")

	assert.Equal(t, []string{"master-unlabelled", "worker-v2"},
		nodesRefusingForeignConfig(nodes, false),
		"in Unmanaged, containerd v1 merges conf.d; v2 still refuses conf2.d, and an unknown runtime is reported")

	assert.Empty(t, nodesRefusingForeignConfig(nil, true))
}

// The handler with the snapshots addon-operator hands it: the mode is the secret's presence in the same
// run, not values another hook writes.
func TestTheForeignConfigMetricFollowsTheNodeConfigurationSecret(t *testing.T) {
	type result struct {
		reported []string
		expired  bool
	}

	run := func(t *testing.T, enabled, secret bool, nodes ...foreignConfigNode) result {
		t.Helper()

		input, collector := newHookInput(t, nil, map[string]any{
			"internal": map[string]any{"v2": map[string]any{"enabled": enabled}},
		})

		nodeSnapshots := make([]sdkpkg.Snapshot, 0, len(nodes))
		for _, node := range nodes {
			nodeSnapshots = append(nodeSnapshots, &go_hook.Wrapped{Wrapped: node})
		}

		snapshots := go_hook.Snapshots{foreignConfigSnapName: nodeSnapshots}
		if secret {
			snapshots[foreignConfigModeSnapName] = []sdkpkg.Snapshot{
				&go_hook.Wrapped{Wrapped: BashibleConfigSecretName},
			}
		}

		input.Snapshots = snapshots

		require.NoError(t, handleForeignConfig(t.Context(), input))

		var got result

		for _, op := range collector.CollectedMetrics() {
			switch {
			case op.Action == operation.ActionExpireMetrics && op.Group == foreignConfigMetricGroup:
				got.expired = true
			case op.Action == operation.ActionGaugeSet && op.Name == ForeignConfigMetric:
				got.reported = append(got.reported, op.Labels["node"])
			}
		}

		return got
	}

	v1 := foreignConfigNode{Name: "worker-v1", CRI: "containerd"}
	v2 := foreignConfigNode{Name: "worker-v2", CRI: "containerdv2"}

	assert.Equal(t, result{reported: []string{"worker-v1", "worker-v2"}, expired: true}, run(t, true, true, v1, v2),
		"Managed or a drain: the nodes get the module's configuration")
	assert.Equal(t, result{reported: []string{"worker-v2"}, expired: true}, run(t, true, false, v1, v2),
		"Unmanaged: virtualization's conf.d/dvcr.toml on a containerd v1 node is not reported")
	assert.Equal(t, result{expired: true}, run(t, false, true, v1, v2),
		"before the handover nothing is reported")
	assert.Equal(t, result{expired: true}, run(t, true, true),
		"the last node gone: its series is expired and nothing is set")
}
