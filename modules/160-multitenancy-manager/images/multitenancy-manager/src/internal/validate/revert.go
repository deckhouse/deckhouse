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
	"fmt"
	"maps"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// RevertKeys puts back into the metadata field (labels or annotations) of updated the keys of old, as
// old has them: a key old has and updated changes or leaves out gets the old value, and a key old does
// not have is taken out of updated. It returns the keys it put back, sorted as given, and whether
// updated changed. A webhook mutates every update with it, whatever its verb -- the API server hands a
// patch and an apply to a mutating webhook as the whole object -- so a key of the module survives a
// manifest that leaves it out and a change by hand alike, and the caller warns about each key.
func RevertKeys(old, updated map[string]any, field string, keys []string) ([]string, error) {
	stored, _, err := unstructured.NestedStringMap(old, "metadata", field)
	if err != nil {
		return nil, fmt.Errorf("read the %s of the stored object: %w", field, err)
	}
	current, _, err := unstructured.NestedStringMap(updated, "metadata", field)
	if err != nil {
		return nil, fmt.Errorf("read the %s of the object: %w", field, err)
	}
	result := maps.Clone(current)
	if result == nil {
		result = map[string]string{}
	}
	var reverted []string
	for _, key := range keys {
		oldValue, had := stored[key]
		newValue, has := current[key]
		if had == has && oldValue == newValue {
			continue
		}
		if had {
			result[key] = oldValue
		} else {
			delete(result, key)
		}
		reverted = append(reverted, key)
	}
	if len(reverted) == 0 {
		return nil, nil
	}
	if len(result) == 0 {
		unstructured.RemoveNestedField(updated, "metadata", field)
		return reverted, nil
	}
	if err := unstructured.SetNestedStringMap(updated, result, "metadata", field); err != nil {
		return nil, fmt.Errorf("set the %s of the object: %w", field, err)
	}
	return reverted, nil
}

// RevertedKeyWarning is the warning a mutating webhook returns for a key RevertKeys put back.
func RevertedKeyWarning(key string) string {
	return fmt.Sprintf("%s is managed by multitenancy-manager; the change was dropped", key)
}
