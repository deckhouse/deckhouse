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
	"testing"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	"github.com/stretchr/testify/assert"

	registryv1alpha1 "github.com/deckhouse/deckhouse/go_lib/registry/apis/deckhouse.io/v1alpha1"
	. "github.com/deckhouse/deckhouse/testing/hooks"
)

// TestALayoutGoesOnlyWithItsAgent is the order the layouts are removed in.
//
// An agent whose RegistryNode is gone takes its routing out of the runtime's configuration at once,
// while bashible may not reach that node for many minutes yet. So a layout goes when its own node has
// no agent left, and not when the module stops managing.
func TestALayoutGoesOnlyWithItsAgent(t *testing.T) {
	layouts := []string{"worker-b", "master-0", "worker-a"}

	assert.Empty(t, staleNodeLayouts(true, layouts, nil),
		"while the module manages the nodes the layouts are the controller's, agent or not")

	assert.Equal(t, []string{"master-0", "worker-a", "worker-b"}, staleNodeLayouts(false, layouts, nil),
		"no agent is left anywhere")

	assert.Equal(t, []string{"master-0"}, staleNodeLayouts(false, layouts, []string{"worker-a", "worker-b"}),
		"the agents still running on the workers read their layouts")

	assert.Empty(t, staleNodeLayouts(false, nil, []string{"worker-a"}),
		"an agent with no layout is not this hook's to act on")
}

// TestTheModuleManagesTheNodesExactlyWhenTheTemplatesSaySo keeps this hook's question the one
// `registry_v2_manages` asks. Answering "not managing" while the templates still render the agent
// would remove every layout under running agents.
func TestTheModuleManagesTheNodesExactlyWhenTheTemplatesSaySo(t *testing.T) {
	managed := &RegistryConfig{Mode: string(registryv1alpha1.ModeManaged)}
	unmanaged := &RegistryConfig{Mode: string(registryv1alpha1.ModeUnmanaged)}

	assert.True(t, managesNodes(Values{Enabled: true, RegistryConfig: managed}))
	assert.True(t, managesNodes(Values{Enabled: true, RegistryConfig: managed, Drain: &DrainState{Active: true}}),
		"a drain serves from the configuration captured as Managed, agents included")

	assert.False(t, managesNodes(Values{Enabled: true, RegistryConfig: unmanaged}))
	assert.False(t, managesNodes(Values{Enabled: true, RegistryConfig: &RegistryConfig{}}),
		"an empty configuration is not Managed, as the templates read it")
	assert.False(t, managesNodes(Values{Enabled: true}))
	assert.False(t, managesNodes(Values{Enabled: false, RegistryConfig: managed}),
		"the previous implementation owns the cluster")
}

// TestTheRenderedConfigurationSaysManagedOnlyInManaged reads the record a restart leaves: the
// RegistryConfig the last release rendered.
func TestTheRenderedConfigurationSaysManagedOnlyInManaged(t *testing.T) {
	assert.True(t, renderedAsManaged([]string{string(registryv1alpha1.ModeManaged)}))
	assert.False(t, renderedAsManaged(nil), "no RegistryConfig: the last release did not manage the nodes")
	assert.False(t, renderedAsManaged([]string{string(registryv1alpha1.ModeUnmanaged)}))
	assert.False(t, renderedAsManaged([]string{""}))
}

func staleLayout(node string) string {
	return fmt.Sprintf(`
---
apiVersion: deckhouse.io/v1alpha1
kind: RegistryNode
metadata:
  name: %s
`, node)
}

func staleAgent(node string) string {
	return fmt.Sprintf(`
---
apiVersion: v1
kind: Pod
metadata:
  name: registry-agent-%[1]s
  namespace: kube-system
  labels:
    component: registry-agent
spec:
  nodeName: %[1]s
`, node)
}

func renderedConfig(mode string) string {
	return fmt.Sprintf(`
---
apiVersion: deckhouse.io/v1alpha1
kind: RegistryConfig
metadata:
  name: registry
spec:
  mode: %s
`, mode)
}

var _ = Describe("Modules :: registry :: hooks :: v2 :: stale node layouts ::", func() {
	f := HookExecutionConfigInit(`{"registry":{"internal":{"v2":{"enabled":true,"registryConfig":{"mode":"Unmanaged"}}}}}`, `{}`)
	f.RegisterCRD("deckhouse.io", "v1alpha1", "RegistryNode", false)
	f.RegisterCRD("deckhouse.io", "v1alpha1", "RegistryConfig", false)

	layout, agent := staleLayout, staleAgent

	Context("in Unmanaged, with the agent gone from one node of two", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(layout("master-0") + layout("worker-a") + agent("worker-a")))
			f.RunHook()
		})

		It("removes the layout of that node and keeps the other", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.KubernetesGlobalResource("RegistryNode", "master-0").Exists()).To(BeFalse())
			Expect(f.KubernetesGlobalResource("RegistryNode", "worker-a").Exists()).To(BeTrue())
		})
	})

	Context("in Managed, with no agent anywhere", func() {
		BeforeEach(func() {
			f.ValuesSet("registry.internal.v2.registryConfig.mode", "Managed")
			f.BindingContexts.Set(f.KubeStateSet(layout("master-0") + layout("worker-a")))
			f.RunHook()
		})

		It("leaves the layouts to the controller", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.KubernetesGlobalResource("RegistryNode", "master-0").Exists()).To(BeTrue())
			Expect(f.KubernetesGlobalResource("RegistryNode", "worker-a").Exists()).To(BeTrue())
		})
	})
})

// After a restart of Deckhouse the internal values are empty until the module's first OnBeforeHelm, and
// this hook's Synchronization runs before it.
var _ = Describe("Modules :: registry :: hooks :: v2 :: stale node layouts :: after a restart ::", func() {
	f := HookExecutionConfigInit(`{"registry":{"internal":{"v2":{}}}}`, `{}`)
	f.RegisterCRD("deckhouse.io", "v1alpha1", "RegistryNode", false)
	f.RegisterCRD("deckhouse.io", "v1alpha1", "RegistryConfig", false)

	Context("in a cluster the module manages, with no agent pod seen yet", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(renderedConfig("Managed") + staleLayout("master-0")))
			f.RunHook()
		})

		It("leaves the layout to the controller", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.KubernetesGlobalResource("RegistryNode", "master-0").Exists()).To(BeTrue())
		})
	})

	Context("in a cluster the module no longer manages", func() {
		BeforeEach(func() {
			f.BindingContexts.Set(f.KubeStateSet(staleLayout("master-0") + staleLayout("worker-a") + staleAgent("worker-a")))
			f.RunHook()
		})

		It("still removes the layout the agent has left", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.KubernetesGlobalResource("RegistryNode", "master-0").Exists()).To(BeFalse())
			Expect(f.KubernetesGlobalResource("RegistryNode", "worker-a").Exists()).To(BeTrue())
		})
	})
})
