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

package resourcesize

import (
	"encoding/json"
	"fmt"

	"github.com/werf/nelm/v2/pkg/resource/spec"
)

const ServiceGroup = "managed-services.deckhouse.io"

func IsService(kind string) bool {
	switch kind {
	case "Cassandra", "Clickhouse", "HiveMetastore", "Kafka", "Memcached", "Opensearch", "Postgres", "Rabbit", "Starrocks", "Trino", "Valkey":
		return true
	}
	return false
}

// ServiceResources holds only the requested fields of spec.instance.
type ServiceResources struct {
	Cores        *int32 `json:"cores,omitempty"`
	CoreFraction string `json:"coreFraction,omitempty"`
	Memory       string `json:"memory,omitempty"`
	Storage      string `json:"storage,omitempty"`
}

const serviceProgram = `%s as $r |
(if $r.cores != null then .spec.instance.cpu.cores = $r.cores else . end) |
(if $r.coreFraction != null then
 .spec.instance.cpu.coreFraction = (if (.kind == "Postgres" or .kind == "Memcached") and .apiVersion == "managed-services.deckhouse.io/v1alpha1"
 then ($r.coreFraction | rtrimstr("%%") | tonumber) else $r.coreFraction end)
else . end) |
(if $r.memory != null then .spec.instance.memory.size = $r.memory else . end) |
if $r.storage == null then .
elif (.spec.instance.persistentVolumeClaim | type) == "object" then .spec.instance.persistentVolumeClaim.size = $r.storage
else error("\(.kind) '\(.metadata.name)': package does not define spec.instance.persistentVolumeClaim") end`

func servicePatch(namespace string, request Request) (spec.Patch, error) {
	data, err := json.Marshal(request.Service)
	if err != nil {
		return spec.Patch{}, fmt.Errorf("encode %s '%s' resources: %w", request.Kind, request.Name, err)
	}
	patch := workloadPatch(request, fmt.Sprintf(serviceProgram, data))
	patch.Match.Groups = []string{ServiceGroup}
	patch.Match.Namespaces = []string{namespace}
	return patch, nil
}
