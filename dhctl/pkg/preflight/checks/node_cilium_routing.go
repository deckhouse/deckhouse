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

package checks

import (
	"context"
	"regexp"
	"strconv"

	"github.com/deckhouse/deckhouse/dhctl/pkg/config"
	preflight "github.com/deckhouse/deckhouse/dhctl/pkg/preflight"
)

const NodeCiliumRoutingCheckName preflight.CheckName = "node-cilium-routing"

func NodeCiliumRouting(meta *config.MetaConfig, nodeInterface NodeInterfaceFunc) preflight.Check {
	return preflight.Check{
		Name:        NodeCiliumRoutingCheckName,
		Description: "no catch-all IPv4 rule precedes Cilium's local table lookup",
		Phase:       preflight.PhasePostInfra,
		Retry:       preflight.NoRetry,
		Timeout:     preflight.NodeCheckTimeout,
		Run: func(ctx context.Context) (string, error) {
			if meta == nil {
				return "", preflight.NotApplicable("no cluster configuration")
			}
			mc := meta.FindModuleConfig("cni-cilium")
			if mc == nil || mc.Spec.Enabled == nil || !*mc.Spec.Enabled || (mc.Spec.Source != "" && mc.Spec.Source != "deckhouse") {
				return "", preflight.NotApplicable("the built-in cni-cilium module is not explicitly enabled")
			}

			node, err := nodeInterface(ctx)
			if err != nil {
				return "", err
			}
			output, err := hostCommandOutput(ctx, node, "ip", "-4", "rule", "show")
			if err != nil {
				return "", preflight.Warning("could not check IPv4 routing rules on %s: %v", hostPhrase(node), err)
			}
			if rule := ruleBeforeCiliumLocal(output); rule != "" {
				return "", preflight.Warning("%s has IPv4 rule %q. Cilium moves the local lookup to priority 100. "+
					"If this table routes traffic for the node's own addresses, the node may become unreachable. "+
					"Review ip -4 rule show and place the rule after the local lookup or narrow its scope", hostPhrase(node), rule)
			}
			return "", nil
		},
	}
}

// Match only unconditional table lookups. A rule scoped to a mark, source or
// destination can legitimately run before local routing.
var catchAllLookup = regexp.MustCompile(`(?m)^([0-9]+):[ \t]+from all lookup (\S+)(?: proto \S+)?[ \t]*$`)

func ruleBeforeCiliumLocal(output []byte) string {
	// Cilium adds its priority 100 rule after existing rules of equal priority,
	// then removes the kernel's priority 0 lookup. On a retry it may already be in place.
	for _, match := range catchAllLookup.FindAllStringSubmatch(string(output), -1) {
		priority, err := strconv.Atoi(match[1])
		if err != nil || priority > 100 {
			continue
		}
		if match[2] == "local" || match[2] == "255" {
			if priority == 0 {
				continue
			}
			return ""
		}
		return match[0]
	}
	return ""
}
