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

package providerzones

import (
	"encoding/json"
	"fmt"

	"sigs.k8s.io/yaml"
)

// Keep in sync with images/node-controller/src/internal/cloudprovider/snapshot.go.
func Decode(raw []byte) ([]string, error) {
	data, err := yaml.YAMLToJSONStrict(raw)
	if err != nil {
		return nil, fmt.Errorf("decode zones.yaml: %w", err)
	}

	var zones []*string
	if err := json.Unmarshal(data, &zones); err != nil || zones == nil {
		var document struct {
			Zones []*string `json:"zones"`
		}
		if err := json.Unmarshal(data, &document); err != nil || document.Zones == nil {
			return nil, fmt.Errorf("decode zones.yaml as a zones list")
		}
		zones = document.Zones
	}

	names := make([]string, 0, len(zones))
	for i, zone := range zones {
		if zone == nil {
			return nil, fmt.Errorf("decode zones.yaml: zone at index %d is null", i)
		}
		names = append(names, *zone)
	}

	return Deduplicate(names), nil
}

func Deduplicate(zones []string) []string {
	seen := make(map[string]struct{}, len(zones))
	result := make([]string, 0, len(zones))
	for _, zone := range zones {
		if _, ok := seen[zone]; zone == "" || ok {
			continue
		}

		seen[zone] = struct{}{}
		result = append(result, zone)
	}

	return result
}
