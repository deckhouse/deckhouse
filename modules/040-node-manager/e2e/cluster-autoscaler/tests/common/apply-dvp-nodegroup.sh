#!/usr/bin/env bash

# Copyright 2026 Flant JSC
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

set -euo pipefail

# The cloned instance class carries the disk image, but the NodeGroup selects
# its bootstrap mechanism. Preserve the default when no group sets systemType.
system_type=$(kubectl get nodegroups -o json | jq -er '
  [.items[] | select(.metadata.deletionTimestamp == null)
   | select(.spec.cloudInstances.classReference.kind == "DVPInstanceClass"
            and .spec.cloudInstances.classReference.name == "worker")
   | .spec.systemType // ""] | unique
  | if length > 1 then error("Conflicting system types for DVPInstanceClass worker")
    else .[0] // "" end')

zone=""
if [[ $2 == single-zone ]]; then
  # The broken group must back off in all its zones at once for fallback.
  zone=$(kubectl get nodes -l node.deckhouse.io/group=worker -o json |
    jq -r '[.items[].metadata.labels["topology.kubernetes.io/zone"] // empty][0] // ""')
fi

kubectl create --dry-run=client -o json -f "$1" |
  jq --arg system "$system_type" --arg zone "$zone" '
    if $system != "" then .spec.systemType = $system else . end |
    if $zone != "" then .spec.cloudInstances.zones = [$zone] else . end' |
  kubectl apply -f -
