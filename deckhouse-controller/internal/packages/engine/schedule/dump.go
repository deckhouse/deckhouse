// Copyright 2026 Flant JSC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package schedule

import (
	"maps"
	"slices"
	"time"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/schedule/rule"
)

// dump is the serialization envelope for the scheduler endpoint.
type dump struct {
	Paused bool                `json:"paused" yaml:"paused"`
	Nodes  map[string]nodeDump `json:"nodes" yaml:"nodes"`
}

// nodeDump is one node: what was registered, its facts and the last computation.
type nodeDump struct {
	Version        string                `json:"version" yaml:"version"`
	Module         bool                  `json:"module" yaml:"module"`
	Order          Order                 `json:"order" yaml:"order"`
	EffectiveOrder Order                 `json:"effectiveOrder" yaml:"effectiveOrder"`
	Decision       rule.Decision         `json:"decision" yaml:"decision"`
	Dependencies   map[string]Dependency `json:"dependencies,omitempty" yaml:"dependencies,omitempty"`
	Subscriptions  []string              `json:"subscriptions,omitempty" yaml:"subscriptions,omitempty"`
	Published      bool                  `json:"published" yaml:"published"`
	OwnInputs      string                `json:"ownInputs,omitempty" yaml:"ownInputs,omitempty"`
	Applied        string                `json:"applied,omitempty" yaml:"applied,omitempty"`
	Output         string                `json:"output,omitempty" yaml:"output,omitempty"`
	Inputs         string                `json:"inputs" yaml:"inputs"`
	Converged      bool                  `json:"converged" yaml:"converged"`
	Gate           bool                  `json:"gate" yaml:"gate"`
}

func sortedKeys(set map[string]struct{}) []string {
	return slices.Sorted(maps.Keys(set))
}

// dumpNode: s.mu held.
func dumpNode(n *node) nodeDump {
	return nodeDump{
		Version:        n.revision,
		Module:         n.module,
		Order:          n.order,
		EffectiveOrder: n.effectiveOrder,
		Decision:       n.decision,
		Dependencies:   maps.Clone(n.dependencies),
		Subscriptions:  sortedKeys(n.subscriptions),
		Published:      n.facts.Version != "",
		OwnInputs:      n.facts.OwnInputs,
		Applied:        n.facts.Applied,
		Output:         n.facts.Output,
		Inputs:         n.inputs,
		Converged:      n.converged,
		Gate:           n.gate,
	}
}

// Dump returns a snapshot of all nodes.
func (s *Scheduler) Dump() any {
	s.mu.RLock()
	defer s.mu.RUnlock()

	snapshot := &dump{
		Paused: s.paused,
		Nodes:  make(map[string]nodeDump, len(s.nodes)),
	}

	for _, n := range s.nodes {
		snapshot.Nodes[n.name] = dumpNode(n)
	}

	return snapshot
}

// DumpByName returns a snapshot of one node; nil when it is unknown.
func (s *Scheduler) DumpByName(name string) any {
	s.mu.RLock()
	defer s.mu.RUnlock()

	n, ok := s.nodes[name]
	if !ok {
		return nil
	}

	return dumpNode(n)
}

// Unconverged is what Converged waits for in the scheduler.
type Unconverged struct {
	DurationSeconds *float64
	Paused          bool                       // Paused: paused or stopped, nothing is computed.
	Nodes           map[string]UnconvergedNode // Nodes are the unconverged global and module nodes; empty while Paused.
}

// UnconvergedNode describes a pending module or global and its immediate blockers.
type UnconvergedNode struct {
	Revision string
	WaitsFor []string
}

// Unconverged returns the global and module nodes Converged waits for; applications never hold it.
func (s *Scheduler) Unconverged() Unconverged {
	s.mu.RLock()
	defer s.mu.RUnlock()

	res := Unconverged{Paused: s.paused || s.stopped, Nodes: make(map[string]UnconvergedNode)}
	if res.Paused {
		return res
	}

	if !s.convergingSince.IsZero() {
		res.DurationSeconds = new(time.Since(s.convergingSince).Seconds())
	}

	var fronts map[Order][]string

	global := s.nodes[GlobalNode]
	globalPending := global != nil && !global.converged
	if globalPending {
		res.Nodes[GlobalNode] = UnconvergedNode{Revision: global.revision}
	} else {
		fronts = s.previousTiers()
	}

	for _, name := range s.enabled {
		n := s.nodes[name]
		if n.converged {
			continue
		}

		// Keep dependency chains visible even when a shared barrier blocks the whole chain.
		waits := s.pendingDependencies(n)
		if len(waits) == 0 {
			if globalPending {
				waits = []string{GlobalNode}
			} else {
				waits = fronts[n.effectiveOrder]
			}
		}

		res.Nodes[name] = UnconvergedNode{Revision: n.revision, WaitsFor: waits}
	}

	return res
}

// pendingDependencies lists unfinished dependencies and AnyOf members retained by computeOrdering.
// The caller holds s.mu.
func (s *Scheduler) pendingDependencies(n *node) []string {
	var names []string
	for name := range n.dependencies {
		if dep := s.nodes[name]; dep != nil && !dep.converged {
			names = append(names, name)
		}
	}

	for name := range n.anyOfWaits {
		if !s.nodes[name].converged {
			names = append(names, name)
		}
	}

	slices.Sort(names)

	return slices.Compact(names)
}

// previousTiers maps each unfinished tier to all unfinished nodes in the tier just below it.
// The caller holds s.mu.
func (s *Scheduler) previousTiers() map[Order][]string {
	tiers := make(map[Order][]string)
	for _, n := range s.nodes {
		if !n.converged {
			tiers[n.effectiveOrder] = append(tiers[n.effectiveOrder], n.name)
		}
	}

	previous := make(map[Order][]string, len(tiers))
	var below []string
	for _, order := range slices.Sorted(maps.Keys(tiers)) {
		previous[order] = below
		below = tiers[order]
		slices.Sort(below)
	}

	return previous
}
