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
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/deckhouse/deckhouse/dhctl/pkg/config"
	preflight "github.com/deckhouse/deckhouse/dhctl/pkg/preflight"
)

func TestNodeCiliumRouting(t *testing.T) {
	mc := &config.ModuleConfig{}
	mc.Name = "cni-cilium"
	mc.Spec.Enabled = new(true)
	meta := &config.MetaConfig{ModuleConfigs: []*config.ModuleConfig{mc}}

	for _, tc := range []struct {
		name  string
		rules string
		warn  bool
	}{
		{"existing rule at the same priority", "0:\tfrom all lookup local\n100:\tfrom all lookup 121 proto static\n", true},
		{"earlier lookup", "99: from all lookup 121", true},
		{"later lookup", "1000: from all lookup 121", false},
		{"already installed", "100: from all lookup local\n100: from all lookup 121", false},
		{"local lookup comes second", "100: from all lookup 121\n100: from all lookup local", true},
		{"scoped rules", "9: from all fwmark 0x200/0xf00 lookup 2004\n50: from all to 192.0.2.0/24 lookup 121", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node := newFakeNode().on("ip -4 rule show").prints(tc.rules)
			_, err := NodeCiliumRouting(meta, FixedNodeInterface(node)).Run(t.Context())
			if tc.warn {
				assert.ErrorIs(t, err, preflight.ErrWarning)
				assert.ErrorContains(t, err, "lookup 121")
			} else {
				assert.NoError(t, err)
			}
		})
	}

	t.Run("unavailable ip rule does not block installation", func(t *testing.T) {
		_, err := NodeCiliumRouting(meta, FixedNodeInterface(newFakeNode())).Run(t.Context())
		assert.ErrorIs(t, err, preflight.ErrWarning)
	})

	for name, spec := range map[string]config.ModuleConfigSpec{
		"disabled":        {Enabled: new(false)},
		"unspecified":     {},
		"external module": {Enabled: new(true), Source: "custom"},
	} {
		t.Run(name, func(t *testing.T) {
			mc.Spec = spec
			_, err := NodeCiliumRouting(meta, nil).Run(t.Context())
			assert.ErrorIs(t, err, preflight.ErrNotApplicable)
		})
	}
}
