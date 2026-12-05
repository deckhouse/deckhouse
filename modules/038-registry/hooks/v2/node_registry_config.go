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

// Nodes carrying container runtime registry configuration this module did not write.
//
// The warning exists because of a delay. On containerd v1 an operator's registry configuration lives
// in `/etc/containerd/conf.d/*.toml`, which bashible merges into `config.toml`, and while this module
// manages the registry step 032 refuses such a file outright — two writers of a node's registry
// configuration is the confusion this implementation exists to remove.
//
// But the refusal does not happen when the file appears: bashible finds the node's configuration
// checksum unchanged and does nothing, so the file has no effect until the periodic full run drops
// that checksum by itself, within about four hours. The node then fails in a retry loop, in a moment
// unconnected to anything the operator did.
//
// The refusal belongs to a step that runs when it runs, so the next best thing is to say so the moment
// a node reports carrying such a file. Step 091 already labels every node with
// `node.deckhouse.io/containerd-config-registry`, and this turns that label into a metric while the
// module manages the registry, and into nothing before the handover.
//
// Step 032 refuses a `conf2.d` file (containerd v2) in every mode, and a `conf.d` file (containerd v1)
// only while the module configures the nodes. The metric follows that: in `Unmanaged` nothing refuses a
// v1 file, and the virtualization module writes its `dvcr.toml` exactly there.
package v2

import (
	"context"
	"fmt"
	"sort"

	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/pkg/module_manager/go_hook/metrics"
	"github.com/flant/addon-operator/sdk"
	"github.com/flant/shell-operator/pkg/kube_events_manager/types"
	v1meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/deckhouse/deckhouse/modules/038-registry/hooks/helpers"
)

const (
	// ForeignConfigMetric names the nodes, one series each: an operator fixes this per node, and a
	// count would not tell them which.
	ForeignConfigMetric      = "d8_registry_node_foreign_registry_config"
	foreignConfigMetricGroup = "d8_registry_node_foreign_registry_config"

	// ForeignConfigLabel is set by bashible step 091 on every node.
	ForeignConfigLabel = "node.deckhouse.io/containerd-config-registry"

	// ForeignConfigLabelValue is what that label says when a conf.d file carries registry fields.
	ForeignConfigLabelValue = "custom"

	// criTypeLabel is set by bashible step 032 to the node's `cri` in lower case.
	criTypeLabel        = "node.deckhouse.io/cri-type"
	criTypeContainerdV1 = "containerd"

	foreignConfigSnapName     = "nodes-with-foreign-registry-config"
	foreignConfigModeSnapName = "node-registry-configuration"
)

var _ = sdk.RegisterFunc(
	&go_hook.HookConfig{
		OnBeforeHelm: &go_hook.OrderedConfig{Order: 8},
		Queue:        "/modules/registry/v2",
		Kubernetes: []go_hook.KubernetesConfig{
			{
				// Selected by the label rather than filtered afterwards: on a large cluster this is
				// the difference between watching every node and watching the few that matter.
				Name:       foreignConfigSnapName,
				ApiVersion: "v1",
				Kind:       "Node",
				LabelSelector: &v1meta.LabelSelector{
					MatchLabels: map[string]string{ForeignConfigLabel: ForeignConfigLabelValue},
				},
				FilterFunc: filterForeignConfigNode,
			},
			{
				// The secret that gives the nodes `registryModuleEnable`, read in the same run as the
				// nodes rather than from values another hook writes, so the two cannot disagree.
				Name:       foreignConfigModeSnapName,
				ApiVersion: "v1",
				Kind:       "Secret",
				NameSelector: &types.NameSelector{
					MatchNames: []string{BashibleConfigSecretName},
				},
				NamespaceSelector: &types.NamespaceSelector{
					NameSelector: &types.NameSelector{MatchNames: []string{"d8-system"}},
				},
				FilterFunc: func(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
					return obj.GetName(), nil
				},
			},
		},
	},
	handleForeignConfig,
)

type foreignConfigNode struct {
	Name string `json:"name"`
	CRI  string `json:"cri,omitempty"`
}

func filterForeignConfigNode(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	// The name and the runtime only. What the file contains is on the node, and reading it from here
	// would be a second opinion about something the node already answered.
	return foreignConfigNode{
		Name: obj.GetName(),
		CRI:  obj.GetLabels()[criTypeLabel],
	}, nil
}

func handleForeignConfig(_ context.Context, input *go_hook.HookInput) error {
	input.MetricsCollector.Expire(foreignConfigMetricGroup)

	if !IsActive(input) {
		// Before the handover the module adds no refusal of its own, so it has nothing to warn about.
		return nil
	}

	nodes, err := helpers.SnapshotToList[foreignConfigNode](input, foreignConfigSnapName)
	if err != nil {
		return fmt.Errorf("reading the nodes: %w", err)
	}

	modeSecret, err := helpers.SnapshotToList[string](input, foreignConfigModeSnapName)
	if err != nil {
		return fmt.Errorf("reading the node registry configuration: %w", err)
	}

	refusing := nodesRefusingForeignConfig(nodes, len(modeSecret) > 0)

	for _, node := range refusing {
		input.MetricsCollector.Set(ForeignConfigMetric, 1,
			map[string]string{"node": node},
			metrics.WithGroup(foreignConfigMetricGroup))
	}

	if len(refusing) > 0 {
		input.Logger.Warn("nodes carry container runtime registry configuration this module did not write; "+
			"a full bashible run refuses it and the node stops converging",
			"nodes", refusing)
	}

	return nil
}

// nodesRefusingForeignConfig is the nodes whose step 032 refuses the file they report, sorted. A node
// without the runtime label is reported: assuming it safe would hide a node that may stop converging.
func nodesRefusingForeignConfig(nodes []foreignConfigNode, configuresNodes bool) []string {
	refusing := make([]string, 0, len(nodes))

	for _, node := range nodes {
		if node.CRI == criTypeContainerdV1 && !configuresNodes {
			continue
		}

		refusing = append(refusing, node.Name)
	}

	sort.Strings(refusing)

	return refusing
}
