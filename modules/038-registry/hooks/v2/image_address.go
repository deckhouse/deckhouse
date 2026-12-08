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
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/sdk"
	"github.com/flant/shell-operator/pkg/kube_events_manager/types"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	registryv1alpha1 "github.com/deckhouse/deckhouse/go_lib/registry/apis/deckhouse.io/v1alpha1"
	registry_const "github.com/deckhouse/deckhouse/go_lib/registry/const"
	"github.com/deckhouse/deckhouse/modules/038-registry/hooks/helpers"
)

// ImageAddressConfigMapName is where the address container image references are rendered
// from is published for the platform to read.
//
// The address is the module's answer to a question asked outside of it: a global hook
// renders every embedded module's image references, and until this existed it took the
// address from the `deckhouse-registry` secret — the contour this implementation is meant
// to remove. Published as a cluster object rather than a value because the reader is a
// global hook, which runs before any module and cannot see module values. A ConfigMap and
// not a Secret: an address is not a credential, and the credentials for this registry are
// never in an image reference — the node agent supplies them.
//
// Owned by the Helm release, which is what withdraws it. Setting `mode: Unmanaged` or
// disabling the module removes it, and the platform falls back to the registry it was
// installed with. That fallback is the reason this is conditional at all; in the state
// this module is heading for, the address is simply a constant.
//
// The installer publishes it too, on a cluster whose first master comes up with the agent
// already on it: there the answer is known before any node exists to report it, and asking
// the question anyway is what moved every image reference onto the upstream and back while
// the second master was joining.
const ImageAddressConfigMapName = registry_const.ImageAddressConfigMapName

// ImageAddressKey is the only key in it.
const ImageAddressKey = registry_const.ImageAddressConfigMapKey

const (
	imageAddressSnapName  = "image-address"
	registryNodesSnapName = "registry-nodes"
	allNodesSnapName      = "all-nodes"
	currentConfigSnapName = "current-registry-config"
	upstreamValidSnapName = "upstream-valid"

	// waitingNodeExamples is how many of the nodes holding the address back are named, and no more.
	// The decision is about all of them; the names are there so that the log line says where to look.
	waitingNodeExamples = 5
)

var _ = sdk.RegisterFunc(
	&go_hook.HookConfig{
		// After the hook that resolves the configuration, whose `manages` answer decides
		// whether the ConfigMap is rendered at all.
		OnBeforeHelm: &go_hook.OrderedConfig{Order: 15},
		Queue:        "/modules/registry/v2",
		Kubernetes: []go_hook.KubernetesConfig{
			{
				// Watched for its own existence, which is what makes the decision
				// below stick. See `switched`.
				Name:       imageAddressSnapName,
				ApiVersion: "v1",
				Kind:       "ConfigMap",
				NameSelector: &types.NameSelector{
					MatchNames: []string{ImageAddressConfigMapName},
				},
				NamespaceSelector: &types.NamespaceSelector{
					NameSelector: &types.NameSelector{MatchNames: []string{"d8-system"}},
				},
				FilterFunc: func(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
					return obj.GetName(), nil
				},
			},
			{
				Name:       registryNodesSnapName,
				ApiVersion: registryv1alpha1.GroupVersion.String(),
				Kind:       "RegistryNode",
				FilterFunc: filterRegistryNodeConvergence,
			},
			{
				// For its uid alone, which tells the layouts of this Managed period from the
				// ones an earlier period left behind. See `nodeConvergence.ConfigUID`. Nothing
				// else of it is read, so the controller writing its status does not run this.
				Name:       currentConfigSnapName,
				ApiVersion: registryv1alpha1.GroupVersion.String(),
				Kind:       "RegistryConfig",
				NameSelector: &types.NameSelector{
					MatchNames: []string{registryv1alpha1.SingletonName},
				},
				FilterFunc: filterRegistryConfigUID,
			},
			{
				// Whether the controller's probe passed the configured upstream. See `switched`.
				Name:       upstreamValidSnapName,
				ApiVersion: registryv1alpha1.GroupVersion.String(),
				Kind:       "RegistryConfig",
				NameSelector: &types.NameSelector{
					MatchNames: []string{registryv1alpha1.SingletonName},
				},
				FilterFunc: filterUpstreamValid,
			},
			{
				// Every node, not only the masters: the address is rendered once for the
				// whole cluster, so it is safe only when every node can resolve it.
				Name:       allNodesSnapName,
				ApiVersion: "v1",
				Kind:       "Node",
				FilterFunc: func(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
					return obj.GetName(), nil
				},
			},
		},
	},
	handleImageAddress,
)

// nodeConvergence is what a single node contributes to the decision.
type nodeConvergence struct {
	// Name is the node the layout is for. Matched against the nodes of the cluster by name
	// rather than counted: a layout left for a node that is gone must not stand in for a node
	// that has just joined and has none yet.
	Name string `json:"name"`

	// ConfigUID is the uid of the RegistryConfig the layout was compiled from.
	//
	// The layouts outlive a spell in Unmanaged, and so does the status the last agents wrote into
	// them — the agents stop without saying so, and nothing else writes it. On return, everything
	// in that status still looks applied. The RegistryConfig, though, is created anew on every
	// return, and the controller stamps its uid into each layout, which moves the generation an
	// agent has to report. A layout carrying another uid, or none at all, is therefore one nobody
	// has applied in this period.
	ConfigUID string `json:"configUID,omitempty"`

	// Applied reports that the agent applied the generation it was given, rather than
	// merely reporting success on something else. An agent that cannot use what the API
	// offers serves the layout it was installed with and still reports success, so
	// `Reconciled` alone does not mean the cluster's configuration is in effect.
	Applied bool `json:"applied"`
}

func filterRegistryNodeConvergence(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	var node registryv1alpha1.RegistryNode
	if err := sdk.FromUnstructured(obj, &node); err != nil {
		return nil, fmt.Errorf("converting the registry node: %w", err)
	}

	return convergenceOf(&node), nil
}

// convergenceOf is what a node's layout contributes, here and to a drain (see drainLayout).
func convergenceOf(node *registryv1alpha1.RegistryNode) nodeConvergence {
	return nodeConvergence{
		Name:      node.Name,
		ConfigUID: node.Spec.ConfigUID,
		Applied: node.Status.Reconciled &&
			node.Status.ObservedGeneration == node.Generation,
	}
}

func filterRegistryConfigUID(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	return string(obj.GetUID()), nil
}

// filterUpstreamValid reports that UpstreamValid is True for the generation the object is at.
func filterUpstreamValid(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	var config registryv1alpha1.RegistryConfig
	if err := sdk.FromUnstructured(obj, &config); err != nil {
		return nil, fmt.Errorf("converting the registry config: %w", err)
	}

	condition := apimeta.FindStatusCondition(config.Status.Conditions, registryv1alpha1.ConditionUpstreamValid)
	return condition != nil &&
		condition.Status == metav1.ConditionTrue &&
		condition.ObservedGeneration == config.Generation, nil
}

func handleImageAddress(_ context.Context, input *go_hook.HookInput) error {
	published, err := readImageAddressState(input)
	if err != nil {
		return err
	}

	values := accessor(input)
	current := values.Get()

	address, because := publishedAddress(published, current.Drain)
	current.ImageAddress = address
	if address == "" {
		input.Logger.Info(
			"image references point at the registry the cluster was installed with",
			"reason", because)
	}

	values.Set(current)
	return nil
}

// publishedAddress is the whole decision: the address the platform renders image references from, and
// why, when it is not the in-cluster one.
//
// A drain answers first, and answers with nothing. It is the one case where the address is taken away
// while the module is still serving it, and that is the point: from that moment renders follow
// `deckhouse-registry`, which keeps naming the in-cluster address until the drain points it at the
// configured upstream, once the module's check has accepted it and every node pulls from it
// (checkDestination in drain.go). The platform then moves off an address that still answers. The
// service outliving its advertisement is the deliberate order; the reverse leaves the platform naming
// a registry that is already gone. See `hooks/v2/drain.go`.
func publishedAddress(state imageAddressState, drain *DrainState) (string, string) {
	if drain != nil && drain.Active {
		return "", "the module is leaving the pull path and the cluster is still moving off it"
	}

	// Not published before the controller's probe passed the upstream. On the first entry into
	// `Managed` the controller has nothing to hold, so the nodes run on the configured upstream even
	// when it failed, an empty or wrong path, and report it applied. Here rather than in `switched`,
	// which the drain asks about another upstream. Once published, the address stays.
	if !state.AlreadyPublished && !state.UpstreamValid {
		return "", "the configured upstream has not passed the controller's probe (the UpstreamValid " +
			"condition of RegistryConfig is not True)"
	}

	if state.switched() {
		return registry_const.HostWithPath, ""
	}

	return "", state.blockedReason()
}

// imageAddressState is what the decision is made from.
type imageAddressState struct {
	// AlreadyPublished reports that the ConfigMap exists.
	AlreadyPublished bool

	// Configured reports that the RegistryConfig of this Managed period exists. Until it does
	// there is nothing a layout could be current against: on a return to Managed, the first
	// pass runs before the release has rendered it.
	Configured bool

	// Nodes is the number of nodes in the cluster.
	Nodes int

	// Layouts is the number of nodes the controller has written a layout for in this period.
	Layouts int

	// Earlier is the number of nodes whose layout was compiled for an earlier configuration,
	// or by a controller that did not say which. Left over from a previous Managed period until
	// the controller compiles them again.
	Earlier int

	// Applied is how many of this period's layouts their agent has applied.
	Applied int

	// Waiting names the nodes without an applied layout of this period, sorted. The decision
	// is that this is empty.
	Waiting []string

	// UpstreamValid reports that the controller's probe passed the configured upstream. Read by
	// publishedAddress only; a drain asks `switched` about its own destination.
	UpstreamValid bool
}

// switched answers whether image references may name the in-cluster registry.
//
// The address is rendered once for the whole cluster, and the name it uses resolves nowhere
// except through the node agent. So it is safe exactly when every node's agent is applying the
// layout the cluster gave it: switching earlier re-renders every workload into a reference
// nothing can pull yet, and on `Unmanaged` -> `Managed` that window is the minutes a bashible
// rollout takes.
//
// Sticky, which is the more important half: once the cluster renders the in-cluster address, one
// node whose agent falls behind must not take it away again and re-render every workload back
// onto the upstream — an address that answers nothing at all in an air-gapped cluster. So the
// question is asked once and the ConfigMap's existence is the record of the answer; the Helm
// release withdraws it when the module stops managing the pull path, and only then is it asked
// again.
//
// Asked again means asked of this period's agents. On `Unmanaged` -> `Managed` the layouts of the
// previous period are still there, carrying the status their agents wrote before bashible stopped
// them, and it looks exactly like success. Only a layout stamped with the uid of the current
// RegistryConfig counts, and an agent can report applying one only after the stamp moved its
// generation — see `nodeConvergence.ConfigUID`. Every node is matched by name, so a layout left
// for a node that has gone does not cover one that has just joined.
func (s imageAddressState) switched() bool {
	if s.AlreadyPublished {
		return true
	}

	return s.Configured && s.Nodes > 0 && len(s.Waiting) == 0
}

// blockedReason says why in the words of what is missing.
func (s imageAddressState) blockedReason() string {
	var reason string
	switch {
	case s.Nodes == 0:
		return "no nodes are known yet"
	case !s.Configured:
		return "the RegistryConfig has not been rendered yet"
	case s.Earlier > 0:
		reason = fmt.Sprintf(
			"%d layouts were compiled for an earlier configuration and wait for the controller to compile them again",
			s.Earlier)
	case s.Layouts != s.Nodes:
		reason = fmt.Sprintf("the controller has written %d layouts for %d nodes", s.Layouts, s.Nodes)
	default:
		reason = fmt.Sprintf("%d of %d nodes have applied the layout they were given",
			s.Applied, s.Layouts)
	}

	return reason + "; waiting for " + namedExamples(s.Waiting)
}

// namedExamples names the first few and counts the rest.
func namedExamples(names []string) string {
	if len(names) <= waitingNodeExamples {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s and %d more",
		strings.Join(names[:waitingNodeExamples], ", "), len(names)-waitingNodeExamples)
}

func readImageAddressState(input *go_hook.HookInput) (imageAddressState, error) {
	if _, err := helpers.SnapshotToSingle[string](input, imageAddressSnapName); err == nil {
		return imageAddressState{AlreadyPublished: true}, nil
	}

	nodes, err := helpers.SnapshotToList[string](input, allNodesSnapName)
	if err != nil {
		return imageAddressState{}, fmt.Errorf("reading the nodes: %w", err)
	}

	layouts, err := helpers.SnapshotToList[nodeConvergence](input, registryNodesSnapName)
	if err != nil {
		return imageAddressState{}, fmt.Errorf("reading the node layouts: %w", err)
	}

	configUID, err := helpers.SnapshotToSingle[string](input, currentConfigSnapName)
	if err != nil && !errors.Is(err, helpers.ErrNoSnapshot) {
		return imageAddressState{}, fmt.Errorf("reading the registry configuration: %w", err)
	}

	state := convergence(configUID, nodes, layouts)
	if valid, err := helpers.SnapshotToSingle[bool](input, upstreamValidSnapName); err == nil {
		state.UpstreamValid = valid
	}
	return state, nil
}

// convergence is how far the cluster's nodes are from resolving the in-cluster address, as of the
// RegistryConfig whose uid is given — empty when there is none.
//
// An empty uid is never current, on either side. A RegistryConfig always has one once it exists, and a
// layout without one was written before the controller stamped them, so in no period can it be the
// layout of this one.
func convergence(configUID string, nodes []string, layouts []nodeConvergence) imageAddressState {
	result := imageAddressState{
		Configured: configUID != "",
		Nodes:      len(nodes),
	}

	byNode := make(map[string]nodeConvergence, len(layouts))
	for _, layout := range layouts {
		byNode[layout.Name] = layout
	}

	for _, name := range nodes {
		layout, found := byNode[name]
		switch {
		case !found:
			// A node that has just joined, or a controller that has not run yet.
		case !result.Configured || layout.ConfigUID != configUID:
			result.Earlier++
		case layout.Applied:
			result.Layouts++
			result.Applied++
			continue
		default:
			result.Layouts++
		}
		result.Waiting = append(result.Waiting, name)
	}
	sort.Strings(result.Waiting)

	return result
}
