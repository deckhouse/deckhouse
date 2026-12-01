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

package fixture

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"
)

// DeepCopy returns a copy of a spec, so a test can mutate it without touching the fixture.
func DeepCopy(t *testing.T, spec map[string]any) map[string]any {
	t.Helper()

	return runtime.DeepCopyJSON(spec)
}

// Mutate returns a deep copy of the spec with one dot-path changed to a value that is different but
// still type-plausible, so provider templates keep rendering.
func Mutate(t *testing.T, spec map[string]any, path string) map[string]any {
	t.Helper()

	mutated := DeepCopy(t, spec)
	segments := strings.Split(path, ".")
	current := mutated
	for _, segment := range segments[:len(segments)-1] {
		next, ok := current[segment].(map[string]any)
		if !ok {
			next = map[string]any{}
			current[segment] = next
		}
		current = next
	}
	last := segments[len(segments)-1]
	current[last] = mutatedValue(current[last])
	return mutated
}

func mutatedValue(value any) any {
	switch typed := value.(type) {
	case string:
		return typed + "-changed"
	case float64:
		return typed + 1
	case bool:
		return !typed
	case []any:
		return append(append([]any{}, typed...), "extra")
	case map[string]any:
		out := map[string]any{"extra": "value"}
		for k, v := range typed {
			out[k] = v
		}
		return out
	default:
		// absent field: give it a value, which is the "field appeared" case
		return "value"
	}
}

// SetPath writes a value at a dot-path, creating the maps on the way.
func SetPath(spec map[string]any, path string, value any) {
	segments := strings.Split(path, ".")
	current := spec
	for _, segment := range segments[:len(segments)-1] {
		next, ok := current[segment].(map[string]any)
		if !ok {
			next = map[string]any{}
			current[segment] = next
		}
		current = next
	}
	current[segments[len(segments)-1]] = value
}

// DeletePath removes the value at a dot-path, if it is there.
func DeletePath(spec map[string]any, path string) {
	segments := strings.Split(path, ".")
	current := spec
	for _, segment := range segments[:len(segments)-1] {
		next, ok := current[segment].(map[string]any)
		if !ok {
			return
		}
		current = next
	}
	delete(current, segments[len(segments)-1])
}

// FieldPresent reads a dot-path, reporting whether it is there at all.
func FieldPresent(spec map[string]any, path string) (any, bool) {
	current := any(spec)
	for _, segment := range strings.Split(path, ".") {
		m, ok := current.(map[string]any)
		if !ok {
			return nil, false
		}
		current, ok = m[segment]
		if !ok {
			return nil, false
		}
	}
	return current, true
}

// NestedMap reads a nested object out of a rendered (or read) object.
func NestedMap(obj map[string]any, keys ...string) (map[string]any, bool, error) {
	value, found, err := NestedValue(obj, keys...)
	if err != nil || !found {
		return nil, found, err
	}
	out, ok := value.(map[string]any)
	if !ok {
		return nil, false, fmt.Errorf("%s is %T, not a map", strings.Join(keys, "."), value)
	}
	return out, true, nil
}

// NestedSlice reads a nested list out of a rendered (or read) object.
func NestedSlice(obj map[string]any, keys ...string) ([]any, bool, error) {
	value, found, err := NestedValue(obj, keys...)
	if err != nil || !found {
		return nil, found, err
	}
	out, ok := value.([]any)
	if !ok {
		return nil, false, fmt.Errorf("%s is %T, not a list", strings.Join(keys, "."), value)
	}
	return out, true, nil
}

// NestedValue reads a nested value out of a rendered (or read) object.
func NestedValue(obj map[string]any, keys ...string) (any, bool, error) {
	current := any(obj)
	for _, key := range keys {
		m, ok := current.(map[string]any)
		if !ok {
			return nil, false, fmt.Errorf("%s is not a map", key)
		}
		current, ok = m[key]
		if !ok {
			return nil, false, nil
		}
	}
	return current, true, nil
}

// LeafPaths returns the dot-path of every leaf of a spec, sorted. A leaf is a scalar, a list or an
// empty map: a non-empty map is walked into.
func LeafPaths(spec map[string]any) []string {
	paths := map[string]struct{}{}
	collectLeafPaths(spec, "", paths)
	return SortedPaths(paths)
}

// SortedPaths returns the keys of a path set in order.
func SortedPaths(paths map[string]struct{}) []string {
	out := make([]string, 0, len(paths))
	for path := range paths {
		out = append(out, path)
	}
	sort.Strings(out)
	return out
}

// CollectLeafPaths adds the leaf dot-paths of spec to out.
func CollectLeafPaths(spec map[string]any, out map[string]struct{}) {
	collectLeafPaths(spec, "", out)
}

func collectLeafPaths(value map[string]any, prefix string, out map[string]struct{}) {
	for key, val := range value {
		path := key
		if prefix != "" {
			path = prefix + "." + key
		}
		if nested, ok := val.(map[string]any); ok && len(nested) > 0 {
			collectLeafPaths(nested, path, out)
			continue
		}
		out[path] = struct{}{}
	}
}
