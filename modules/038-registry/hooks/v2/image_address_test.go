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
	"fmt"
	"strings"
	"testing"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	registryv1alpha1 "github.com/deckhouse/deckhouse/go_lib/registry/apis/deckhouse.io/v1alpha1"
	registry_const "github.com/deckhouse/deckhouse/go_lib/registry/const"
	. "github.com/deckhouse/deckhouse/testing/hooks"
)

func TestImageAddressSwitched(t *testing.T) {
	cases := []struct {
		name  string
		state imageAddressState
		// switched is whether image references may name the in-cluster registry.
		switched bool
		// blocked is a fragment of the reason, checked when not switched.
		blocked string
	}{{
		// A cluster that has just started managing its pull path. The controller has
		// written nothing yet, so no node can resolve the in-cluster address.
		name:     "nothing has happened yet",
		state:    imageAddressState{},
		switched: false,
		blocked:  "no nodes are known yet",
	}, {
		// The race a count of reconciled layouts alone would miss. One node is configured
		// and reports so; the other two have no layout at all and would be left with
		// image references naming an address their runtime cannot resolve.
		name: "one node of three configured, and that one reports success",
		state: imageAddressState{
			Configured: true, Nodes: 3, Layouts: 1, Applied: 1,
			Waiting: []string{"worker-1", "worker-2"},
		},
		switched: false,
		blocked:  "written 1 layouts for 3 nodes; waiting for worker-1, worker-2",
	}, {
		name: "every node has a layout, not all of them applied",
		state: imageAddressState{
			Configured: true, Nodes: 3, Layouts: 3, Applied: 2,
			Waiting: []string{"worker-2"},
		},
		switched: false,
		blocked:  "2 of 3 nodes have applied the layout they were given; waiting for worker-2",
	}, {
		name:     "every node is applying the layout it was given",
		state:    imageAddressState{Configured: true, Nodes: 3, Layouts: 3, Applied: 3},
		switched: true,
	}, {
		// The return to Managed. Every node still has the layout of the previous period, and
		// its agent's last report on it reads as applied — but that agent was stopped when
		// the module left, and bashible has not installed the new one yet.
		name: "every layout was compiled for an earlier configuration",
		state: imageAddressState{
			Configured: true, Nodes: 3, Earlier: 3,
			Waiting: []string{"master-0", "worker-1", "worker-2"},
		},
		switched: false,
		blocked: "3 layouts were compiled for an earlier configuration and wait for the controller " +
			"to compile them again; waiting for master-0, worker-1, worker-2",
	}, {
		// The first pass of the return runs before the release has rendered the
		// RegistryConfig, so there is nothing to tell this period's layouts by.
		name:     "the RegistryConfig has not been rendered yet",
		state:    imageAddressState{Nodes: 3, Earlier: 3, Waiting: []string{"master-0", "worker-1", "worker-2"}},
		switched: false,
		blocked:  "the RegistryConfig has not been rendered yet",
	}, {
		// The names are for the operator reading the log, and a list of every node in a large
		// cluster is not something anyone reads.
		name: "many nodes waiting are named a few at a time",
		state: imageAddressState{
			Configured: true, Nodes: 7, Layouts: 7,
			Waiting: []string{"node-1", "node-2", "node-3", "node-4", "node-5", "node-6", "node-7"},
		},
		switched: false,
		blocked:  "waiting for node-1, node-2, node-3, node-4, node-5 and 2 more",
	}, {
		// The property the whole cluster's ability to pull rests on. Once image
		// references name the in-cluster registry, one node whose agent falls behind must
		// not take that address away: doing so re-renders every workload in the cluster
		// back onto the upstream, and an air-gapped cluster has no upstream to go back to.
		name: "a node falls behind after the address is already published",
		state: imageAddressState{
			AlreadyPublished: true,
			Nodes:            3,
			Layouts:          3,
			Applied:          1,
		},
		switched: true,
	}, {
		// The same property under the harshest reading of it: whatever the cluster looks
		// like now, the question has already been answered.
		name:     "the address is published and nothing else is known",
		state:    imageAddressState{AlreadyPublished: true},
		switched: true,
	}, {
		// The installer publishes the address itself, before the release has rendered the
		// RegistryConfig — and stickiness has to hold whatever the RegistryConfig is doing.
		name: "the address is published and the RegistryConfig is not there",
		state: imageAddressState{
			AlreadyPublished: true,
			Nodes:            3,
			Earlier:          3,
			Waiting:          []string{"master-0", "worker-1", "worker-2"},
		},
		switched: true,
	}}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.switched, test.state.switched())
			if test.switched {
				return
			}
			assert.Contains(t, test.state.blockedReason(), test.blocked)
		})
	}
}

// TestRegistryNodeConvergenceFilter is about the difference between an agent that succeeded
// and an agent that applied what the cluster asked for.
//
// An agent that cannot use the layout the API offers — a credential it cannot resolve, for
// instance — treats that as an unreachable API and serves the layout it was installed with
// instead. It then reports success, because from its own point of view it did succeed. So a
// node reporting `reconciled` is not a node running the cluster's configuration, and using
// that alone here would publish the in-cluster address to a cluster where some nodes are
// still routing by whatever they were bootstrapped with.
func TestRegistryNodeConvergenceFilter(t *testing.T) {
	cases := []struct {
		name       string
		configUID  string
		generation int64
		observed   int64
		reconciled bool
		applied    bool
	}{{
		name:       "applied the generation it was given",
		generation: 7,
		observed:   7,
		reconciled: true,
		applied:    true,
	}, {
		name:       "reports success on an older generation",
		generation: 8,
		observed:   7,
		reconciled: true,
		applied:    false,
	}, {
		// What a fallback looks like: no generation reported at all, because the layout
		// came from a file on disk rather than from the API.
		name:       "reports success on no generation at all",
		generation: 3,
		observed:   0,
		reconciled: true,
		applied:    false,
	}, {
		name:       "has not applied its layout",
		generation: 4,
		observed:   4,
		reconciled: false,
		applied:    false,
	}, {
		// The configuration it was compiled from is passed on as it is: whether that is the
		// current one is decided against the RegistryConfig, not here.
		name:       "compiled from a configuration, and applied",
		configUID:  "registry-config-current",
		generation: 5,
		observed:   5,
		reconciled: true,
		applied:    true,
	}}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			node := &registryv1alpha1.RegistryNode{
				ObjectMeta: metav1.ObjectMeta{Name: "worker-1", Generation: test.generation},
				Spec:       registryv1alpha1.RegistryNodeSpec{ConfigUID: test.configUID},
				Status: registryv1alpha1.RegistryNodeStatus{
					ObservedGeneration: test.observed,
					Reconciled:         test.reconciled,
				},
			}

			raw, err := runtime.DefaultUnstructuredConverter.ToUnstructured(node)
			assert.NoError(t, err)

			result, err := filterRegistryNodeConvergence(&unstructured.Unstructured{Object: raw})
			assert.NoError(t, err)
			assert.Equal(t, nodeConvergence{
				Name:      "worker-1",
				ConfigUID: test.configUID,
				Applied:   test.applied,
			}, result)
		})
	}
}

func TestRegistryConfigUIDFilter(t *testing.T) {
	config := &unstructured.Unstructured{}
	config.SetName(registryv1alpha1.SingletonName)
	config.SetUID("registry-config-current")

	result, err := filterRegistryConfigUID(config)
	assert.NoError(t, err)
	assert.Equal(t, "registry-config-current", result)
}

// TestImageAddressConvergence is the step from what the cluster holds to what the decision reads:
// which nodes have a layout of this Managed period that their agent applied.
//
// Two ways to count wrong, both of which publish an address some node cannot resolve. Counting a
// layout of an earlier period counts an agent bashible has stopped: its last report outlives it, and
// reads as applied. Counting layouts instead of matching them to nodes lets a layout left for a node
// that has gone stand in for one that has just joined.
func TestImageAddressConvergence(t *testing.T) {
	const current, earlier = "registry-config-current", "registry-config-earlier"

	applied := func(name, configUID string) nodeConvergence {
		return nodeConvergence{Name: name, ConfigUID: configUID, Applied: true}
	}
	pending := func(name, configUID string) nodeConvergence {
		return nodeConvergence{Name: name, ConfigUID: configUID}
	}
	nodes := []string{"master-0", "worker-1", "worker-2"}

	cases := []struct {
		name      string
		configUID string
		nodes     []string
		layouts   []nodeConvergence
		want      imageAddressState
		switched  bool
	}{{
		name:      "every node applied a layout of this period",
		configUID: current,
		nodes:     nodes,
		layouts: []nodeConvergence{
			applied("master-0", current), applied("worker-1", current), applied("worker-2", current),
		},
		want:     imageAddressState{Configured: true, Nodes: 3, Layouts: 3, Applied: 3},
		switched: true,
	}, {
		// The return to Managed, as the first pass after the controller has started finds it.
		name:      "every layout was applied in an earlier period",
		configUID: current,
		nodes:     nodes,
		layouts: []nodeConvergence{
			applied("master-0", earlier), applied("worker-1", earlier), applied("worker-2", earlier),
		},
		want: imageAddressState{
			Configured: true, Nodes: 3, Earlier: 3,
			Waiting: []string{"master-0", "worker-1", "worker-2"},
		},
	}, {
		// Layouts written by a controller predating the stamp carry no uid. Not current in any
		// period, however applied they look.
		name:      "layouts with no configuration uid at all",
		configUID: current,
		nodes:     nodes,
		layouts: []nodeConvergence{
			applied("master-0", current), applied("worker-1", ""), applied("worker-2", ""),
		},
		want: imageAddressState{
			Configured: true, Nodes: 3, Layouts: 1, Applied: 1, Earlier: 2,
			Waiting: []string{"worker-1", "worker-2"},
		},
	}, {
		// The controller has stamped the layout, so its generation moved; the agent has not
		// reported the new one yet.
		name:      "stamped, not yet applied",
		configUID: current,
		nodes:     nodes,
		layouts: []nodeConvergence{
			applied("master-0", current), pending("worker-1", current), applied("worker-2", current),
		},
		want: imageAddressState{
			Configured: true, Nodes: 3, Layouts: 3, Applied: 2,
			Waiting: []string{"worker-1"},
		},
	}, {
		// The first pass of the return runs before the release renders the RegistryConfig. An
		// empty uid on both sides must not read as a match.
		name:      "no RegistryConfig, and layouts that carry no uid either",
		configUID: "",
		nodes:     nodes,
		layouts: []nodeConvergence{
			applied("master-0", ""), applied("worker-1", ""), applied("worker-2", ""),
		},
		want: imageAddressState{
			Nodes: 3, Earlier: 3,
			Waiting: []string{"master-0", "worker-1", "worker-2"},
		},
	}, {
		name:      "no RegistryConfig, and layouts of an earlier period",
		configUID: "",
		nodes:     nodes,
		layouts: []nodeConvergence{
			applied("master-0", earlier), applied("worker-1", earlier), applied("worker-2", earlier),
		},
		want: imageAddressState{
			Nodes: 3, Earlier: 3,
			Waiting: []string{"master-0", "worker-1", "worker-2"},
		},
	}, {
		// worker-gone was removed and worker-new joined; the controller has not yet deleted the
		// layout of the one or written the layout of the other. Three applied layouts for three
		// nodes, and one of the nodes has none.
		name:      "a layout left for a node that has gone does not cover one that joined",
		configUID: current,
		nodes:     []string{"master-0", "worker-1", "worker-new"},
		layouts: []nodeConvergence{
			applied("master-0", current), applied("worker-1", current), applied("worker-gone", current),
		},
		want: imageAddressState{
			Configured: true, Nodes: 3, Layouts: 2, Applied: 2,
			Waiting: []string{"worker-new"},
		},
	}, {
		name:      "a node with no layout at all",
		configUID: current,
		nodes:     nodes,
		layouts:   []nodeConvergence{applied("master-0", current), applied("worker-2", current)},
		want: imageAddressState{
			Configured: true, Nodes: 3, Layouts: 2, Applied: 2,
			Waiting: []string{"worker-1"},
		},
	}}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			got := convergence(test.configUID, test.nodes, test.layouts)
			assert.Equal(t, test.want, got)
			assert.Equal(t, test.switched, got.switched())
		})
	}
}

// TestADrainTakesTheAddressAwayWhileItIsStillServed is the ordering the withdrawal depends on.
//
// The address has to go first and the service second. Reversed — which is what the module used to do —
// the cluster goes on naming a registry that no longer exists, the platform's own Deployment included,
// until every release has been re-rendered. The stickiness that normally protects a published address
// must not protect it here, which is what the first case checks.
func TestADrainTakesTheAddressAwayWhileItIsStillServed(t *testing.T) {
	draining := &DrainState{Active: true, References: 3}
	settled := imageAddressState{Configured: true, Nodes: 2, Layouts: 2, Applied: 2, UpstreamValid: true}

	address, because := publishedAddress(imageAddressState{AlreadyPublished: true}, draining)
	assert.Empty(t, address, "a published address is withdrawn by a drain, sticky or not")
	assert.Contains(t, because, "leaving the pull path")

	address, _ = publishedAddress(settled, draining)
	assert.Empty(t, address, "and it is not published again while the drain lasts")

	address, because = publishedAddress(settled, nil)
	assert.Equal(t, registry_const.HostWithPath, address,
		"without a drain the answer is unchanged: %s", because)

	address, _ = publishedAddress(settled, &DrainState{Active: false})
	assert.Equal(t, registry_const.HostWithPath, address,
		"a drain that has finished is not a drain")
}

// The return to Managed, through the hook as the cluster runs it.
//
// The module left the pull path and came back. The RegistryNodes are still there, and so is the status
// the last agents of the previous period wrote into them: reconciled, at the generation they were given.
// Those agents are gone — bashible stopped them when the module left — and the address must wait for the
// ones bashible installs now. What tells them apart is the uid of the RegistryConfig, which the release
// creates anew on every return, and which the controller stamps into every layout it compiles.
var _ = Describe("Modules :: registry :: hooks :: v2 :: image address :: return to Managed ::", func() {
	f := HookExecutionConfigInit(`{"registry":{"internal":{"v2":{"enabled":true}}}}`, `{}`)
	f.RegisterCRD("deckhouse.io", "v1alpha1", "RegistryNode", false)
	f.RegisterCRD("deckhouse.io", "v1alpha1", "RegistryConfig", false)

	const current, earlier = "registry-config-current", "registry-config-earlier"
	nodes := []string{"master-0", "worker-1", "worker-2"}

	cluster := func() string {
		var manifests strings.Builder
		for _, name := range nodes {
			fmt.Fprintf(&manifests, `
---
apiVersion: v1
kind: Node
metadata:
  name: %s
`, name)
		}
		return manifests.String()
	}

	// registryConfigProbed is the RegistryConfig with the controller's verdict on its upstream.
	registryConfigProbed := func(uid, upstreamValid string) string {
		return fmt.Sprintf(`
---
apiVersion: deckhouse.io/v1alpha1
kind: RegistryConfig
metadata:
  name: registry
  uid: %s
  generation: 1
spec:
  mode: Managed
status:
  conditions:
  - type: UpstreamValid
    status: %q
    reason: Probed
    message: probed
    observedGeneration: 1
    lastTransitionTime: "2026-12-07T00:00:00Z"
`, uid, upstreamValid)
	}
	registryConfig := func(uid string) string { return registryConfigProbed(uid, "True") }

	// layouts are every node's RegistryNode, compiled for configUID at generation, with the agent's
	// report of having applied observed.
	layouts := func(configUID string, generation, observed int) string {
		var manifests strings.Builder
		for _, name := range nodes {
			fmt.Fprintf(&manifests, `
---
apiVersion: deckhouse.io/v1alpha1
kind: RegistryNode
metadata:
  name: %s
  generation: %d
spec:
  configUID: %q
status:
  observedGeneration: %d
  reconciled: true
  proxyListening: true
`, name, generation, configUID, observed)
		}
		return manifests.String()
	}

	imageAddress := func() string {
		return f.ValuesGet("registry.internal.v2.imageAddress").String()
	}

	Context("before the release has rendered the RegistryConfig", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(cluster() + layouts(earlier, 3, 3)))
			f.RunHook()
		})

		It("does not take the previous period's reports for this one's", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(imageAddress()).To(BeEmpty())
		})
	})

	Context("with the RegistryConfig rendered, before the controller has compiled the layouts again", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(cluster() + registryConfig(current) + layouts(earlier, 3, 3)))
			f.RunHook()
		})

		It("does not publish the address", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(imageAddress()).To(BeEmpty())
		})
	})

	Context("with layouts that predate the stamp", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(cluster() + registryConfig(current) + layouts("", 3, 3)))
			f.RunHook()
		})

		It("does not count them as this period's", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(imageAddress()).To(BeEmpty())
		})
	})

	Context("once the controller has stamped the layouts, before the new agents applied them", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(cluster() + registryConfig(current) + layouts(current, 4, 3)))
			f.RunHook()
		})

		It("waits for the agents", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(imageAddress()).To(BeEmpty())
		})
	})

	Context("once every agent of this period has applied the stamped layout", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(cluster() + registryConfig(current) + layouts(current, 4, 4)))
			f.RunHook()
		})

		It("publishes the address", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(imageAddress()).To(Equal(registry_const.HostWithPath))
		})
	})

	// The first entry into Managed with an upstream the probe refused, an empty or wrong path: the
	// controller has nothing to hold, so the agents apply it and report so.
	Context("once every agent has applied a layout whose upstream failed the probe", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(cluster() + registryConfigProbed(current, "False") + layouts(current, 4, 4)))
			f.RunHook()
		})

		It("does not publish the address", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(imageAddress()).To(BeEmpty())
		})
	})
})

// TestTheAddressWaitsForTheUpstreamToPassTheProbe: the first entry into Managed with an upstream the
// probe refused leaves the agents applying it and reporting so; the address is not published then. A
// published address stays, and a drain asks `switched` about its own destination, not this.
func TestTheAddressWaitsForTheUpstreamToPassTheProbe(t *testing.T) {
	converged := imageAddressState{Configured: true, Nodes: 2, Layouts: 2, Applied: 2}
	assert.True(t, converged.switched(), "the convergence a drain reads does not depend on the probe")

	address, because := publishedAddress(converged, nil)
	assert.Empty(t, address)
	assert.Contains(t, because, "has not passed the controller's probe")

	converged.UpstreamValid = true
	address, _ = publishedAddress(converged, nil)
	assert.Equal(t, registry_const.HostWithPath, address)

	address, _ = publishedAddress(imageAddressState{AlreadyPublished: true}, nil)
	assert.Equal(t, registry_const.HostWithPath, address, "a published address was taken back")
}

// TestFilterUpstreamValid: the probe's verdict counts only for the generation it was reached for. A
// verdict on the previous spec says nothing about the path just written.
func TestFilterUpstreamValid(t *testing.T) {
	object := func(generation int64, condition *metav1.Condition) *unstructured.Unstructured {
		config := &registryv1alpha1.RegistryConfig{
			TypeMeta:   metav1.TypeMeta{APIVersion: registryv1alpha1.GroupVersion.String(), Kind: "RegistryConfig"},
			ObjectMeta: metav1.ObjectMeta{Name: registryv1alpha1.SingletonName, Generation: generation},
		}
		if condition != nil {
			config.Status.Conditions = []metav1.Condition{*condition}
		}
		raw, err := runtime.DefaultUnstructuredConverter.ToUnstructured(config)
		if err != nil {
			t.Fatal(err)
		}
		return &unstructured.Unstructured{Object: raw}
	}
	valid := func(status metav1.ConditionStatus, generation int64) *metav1.Condition {
		return &metav1.Condition{
			Type: registryv1alpha1.ConditionUpstreamValid, Status: status, ObservedGeneration: generation,
			Reason: "Probed", LastTransitionTime: metav1.Now(),
		}
	}

	cases := []struct {
		name   string
		object *unstructured.Unstructured
		want   bool
	}{
		{"passed for this generation", object(2, valid(metav1.ConditionTrue, 2)), true},
		{"passed for the previous generation", object(3, valid(metav1.ConditionTrue, 2)), false},
		{"failed", object(2, valid(metav1.ConditionFalse, 2)), false},
		{"not probed yet", object(1, nil), false},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			result, err := filterUpstreamValid(test.object)
			assert.NoError(t, err)
			assert.Equal(t, test.want, result)
		})
	}
}
