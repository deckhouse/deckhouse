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

package validate

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRevertKeys(t *testing.T) {
	object := func(labels map[string]any) map[string]any {
		metadata := map[string]any{"name": "team"}
		if labels != nil {
			metadata["labels"] = labels
		}
		return map[string]any{"metadata": metadata, "spec": map[string]any{"x": "y"}}
	}
	tests := []struct {
		name     string
		old, new map[string]any
		want     map[string]any
		reverted []string
	}{
		{name: "a key left out comes back", old: object(map[string]any{"a": "1", "own": "x"}), new: object(map[string]any{"own": "y"}),
			want: object(map[string]any{"a": "1", "own": "y"}), reverted: []string{"a"}},
		{name: "a changed key gets the old value", old: object(map[string]any{"a": "1"}), new: object(map[string]any{"a": "2"}),
			want: object(map[string]any{"a": "1"}), reverted: []string{"a"}},
		{name: "a key set by hand goes", old: object(map[string]any{"own": "x"}), new: object(map[string]any{"own": "x", "b": "2"}),
			want: object(map[string]any{"own": "x"}), reverted: []string{"b"}},
		{name: "no labels at all", old: object(map[string]any{"a": "1"}), new: object(nil),
			want: object(map[string]any{"a": "1"}), reverted: []string{"a"}},
		{name: "the only key set by hand goes with the map", old: object(nil), new: object(map[string]any{"b": "2"}),
			want: object(nil), reverted: []string{"b"}},
		{name: "nothing to revert", old: object(map[string]any{"a": "1"}), new: object(map[string]any{"a": "1", "own": "y"}),
			want: object(map[string]any{"a": "1", "own": "y"})},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reverted, err := RevertKeys(tt.old, tt.new, "labels", []string{"a", "b"})
			require.NoError(t, err)
			assert.Equal(t, tt.reverted, reverted)
			assert.Equal(t, tt.want, tt.new)
		})
	}
}
