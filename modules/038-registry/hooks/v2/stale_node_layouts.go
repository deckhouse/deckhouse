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

// The layouts of nodes the module no longer manages, removed as the agent leaves each node.
//
// A RegistryNode is the registry controller's: it writes one per node while the module manages the
// pull path and deletes those it no longer wants. But the controller is rendered only while the module
// manages, and leaving `Managed` removes it on the same release that stops managing — so it never runs
// with a configuration that wants none of them, and every node kept its RegistryNode after `Managed` →
// `Unmanaged` for good, still saying reconciled and listening for an agent long gone.
//
// They are not removed together, because the agents read them. An agent whose RegistryNode is gone
// takes its `_default` out of the runtime's registry directory, and the agents leave the nodes one at a
// time, as bashible reaches each node in turn: a node group updates one node at a time by default, so
// on a large group the last node is reached many minutes after the first. Removed together, every node
// still waiting for its turn would lose the agent's routing before bashible gave it anything in its
// place. So each goes once the agent is off its node, which the kubelet says by removing the agent's
// mirror pod.
//
// Whether the module manages the nodes is not read from the internal values alone. They live only in
// the memory of the Deckhouse pod and are written at OnBeforeHelm, while this hook's Synchronization runs
// before that: on the first pass after a restart the values say "not managing" in a cluster that is
// Managed, and every layout would go from under its running agent. The controller writes it back at once,
// so the Delete never sees the object gone and the hook fails on every retry, and the module never
// becomes ready: a bootstrap from a bundle, where Deckhouse rolls out once as its image moves to the
// in-cluster registry, hit this every time. So the RegistryConfig resource has a say too: the templates
// render it only while the module manages the nodes, it outlives a restart, and the release that stops
// managing removes it.
package v2

import (
	"context"
	"fmt"
	"slices"
	"sort"

	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/sdk"
	"github.com/flant/shell-operator/pkg/kube_events_manager/types"
	v1meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	registryv1alpha1 "github.com/deckhouse/deckhouse/go_lib/registry/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/modules/038-registry/hooks/helpers"
)

const (
	nodeLayoutsSnapName    = "registry-node-layouts"
	agentPodsSnapName      = "registry-agent-pods"
	renderedConfigSnapName = "registry-rendered-config"

	// agentPodLabel is what both manifests of the agent label its pod with: the bashible step
	// (candi/bashible/common-steps/all/053) and the Engine one (templates/v2/node-static-pod.yaml).
	agentPodLabel      = "component"
	agentPodLabelValue = "registry-agent"
)

var _ = sdk.RegisterFunc(
	&go_hook.HookConfig{
		// After the release, so that a module that no longer manages the nodes has had that applied
		// rather than only decided; and on every change of either kind below, so that each layout goes
		// when its agent does rather than on the next release.
		OnAfterHelm: &go_hook.OrderedConfig{Order: 10},
		Queue:       "/modules/registry/v2",
		Kubernetes: []go_hook.KubernetesConfig{
			{
				Name:       nodeLayoutsSnapName,
				ApiVersion: "deckhouse.io/v1alpha1",
				Kind:       "RegistryNode",
				FilterFunc: func(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
					return obj.GetName(), nil
				},
			},
			{
				// The mirror pods of the agent's static pod: the kubelet removes one once the agent is
				// off its node.
				Name:       agentPodsSnapName,
				ApiVersion: "v1",
				Kind:       "Pod",
				NamespaceSelector: &types.NamespaceSelector{
					NameSelector: &types.NameSelector{MatchNames: []string{"kube-system"}},
				},
				LabelSelector: &v1meta.LabelSelector{
					MatchLabels: map[string]string{agentPodLabel: agentPodLabelValue},
				},
				FilterFunc: filterAgentPodNode,
			},
			{
				// The RegistryConfig the last release rendered: present while the module manages the
				// nodes, and the one record of that which survives a restart of Deckhouse.
				Name:       renderedConfigSnapName,
				ApiVersion: "deckhouse.io/v1alpha1",
				Kind:       "RegistryConfig",
				NameSelector: &types.NameSelector{
					MatchNames: []string{"registry"},
				},
				FilterFunc: filterRenderedConfigMode,
			},
		},
	},
	handleStaleNodeLayouts,
)

func filterRenderedConfigMode(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	mode, _, err := unstructured.NestedString(obj.Object, "spec", "mode")
	if err != nil {
		return nil, fmt.Errorf("reading the mode of RegistryConfig %s: %w", obj.GetName(), err)
	}

	return mode, nil
}

func filterAgentPodNode(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	node, _, err := unstructured.NestedString(obj.Object, "spec", "nodeName")
	if err != nil {
		return nil, fmt.Errorf("reading the node of pod %s: %w", obj.GetName(), err)
	}

	return node, nil
}

func handleStaleNodeLayouts(_ context.Context, input *go_hook.HookInput) error {
	layouts, err := helpers.SnapshotToList[string](input, nodeLayoutsSnapName)
	if err != nil {
		return fmt.Errorf("reading the node layouts: %w", err)
	}
	agents, err := helpers.SnapshotToList[string](input, agentPodsSnapName)
	if err != nil {
		return fmt.Errorf("reading the agent pods: %w", err)
	}

	rendered, err := helpers.SnapshotToList[string](input, renderedConfigSnapName)
	if err != nil {
		return fmt.Errorf("reading the rendered registry configuration: %w", err)
	}

	manages := managesNodes(accessor(input).Get()) || renderedAsManaged(rendered)
	stale := staleNodeLayouts(manages, layouts, agents)
	if len(stale) == 0 {
		return nil
	}

	input.Logger.Info("removing the layouts of nodes the agent has left", "nodes", stale)
	for _, name := range stale {
		input.PatchCollector.Delete("deckhouse.io/v1alpha1", "RegistryNode", "", name)
	}

	return nil
}

// managesNodes answers whether the module runs the agent on the nodes: the same question the templates
// ask (`registry_v2_manages`), asked of the same values. A drain still in progress reads as managing,
// since the configuration it serves from is `Managed`.
func managesNodes(values Values) bool {
	return values.Enabled &&
		values.RegistryConfig != nil &&
		values.RegistryConfig.Mode == string(registryv1alpha1.ModeManaged)
}

// renderedAsManaged answers the same question from the RegistryConfig in the cluster: rendered only
// under `registry_v2_manages`, so a Managed one means the last release managed the nodes, whatever the
// values of this process have or have not been told yet.
func renderedAsManaged(modes []string) bool {
	return slices.Contains(modes, string(registryv1alpha1.ModeManaged))
}

// staleNodeLayouts names the RegistryNode objects to remove: none while the module manages the nodes —
// they are the controller's then — and otherwise those of nodes with no agent pod left.
func staleNodeLayouts(manages bool, layouts, agentNodes []string) []string {
	if manages {
		return nil
	}

	var stale []string
	for _, name := range layouts {
		if !slices.Contains(agentNodes, name) {
			stale = append(stale, name)
		}
	}
	sort.Strings(stale)

	return stale
}
