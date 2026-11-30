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

# Takes away and gives back the right of a shared dex-authenticator instance to ask the access reviews
# of requiredPermission and requiredAccess: the ClusterRoleBinding
# d8:user-authn:shared-dex-authenticator:access-reviews:<instance> of templates/shared-dex-authenticator/rbac-for-us.yaml.
# Without it the API server answers every review of the instance with 403, which the instance treats as
# a check that could not be answered.
#
# Usage: access-reviews-binding.sh save <INSTANCE> | remove | present | restore
#   save     records the binding in E2E_STATE_DIR, once: a repeated save keeps the first record;
#   remove   deletes the recorded binding;
#   present  prints "present" or "absent";
#   restore  creates the recorded binding again if it is absent and removes the record. Without a
#            record it does nothing, so restore-modules.sh can call it after every suite.
#
# The binding carries the heritage label of Deckhouse, which the label-objects.deckhouse.io admission
# policy protects from every user but a few: the script acts as system:sudouser, as the suites of
# multitenancy-manager do. Deckhouse itself creates the binding again when its check of the release
# finds it absent, every 4.5 to 5.5 minutes; restore is still run in `finally`, in the cleanup of the
# case and by restore-modules.sh.
set -Eeuo pipefail

state_dir="${E2E_STATE_DIR:-/tmp/e2e-authn-state}"
record="${state_dir}/access-reviews-binding.json"
as=(--as system:sudouser --as-group system:masters)

recorded_name() {
  [[ -s "${record}" ]] || { >&2 echo "no record of the binding in ${record}"; exit 1; }
  jq -er '.metadata.name' "${record}"
}

presence() {
  local out
  out="$(kubectl get clusterrolebindings.rbac.authorization.k8s.io "$1" --ignore-not-found -o name)"
  if [[ -n "${out}" ]]; then echo present; else echo absent; fi
}

case "${1:-}" in
  save)
    name="d8:user-authn:shared-dex-authenticator:access-reviews:${2:?instance is required}"
    if [[ -s "${record}" ]]; then
      echo "The binding is recorded already: $(recorded_name)"
      exit 0
    fi
    mkdir -p "${state_dir}"
    obj="$(kubectl get clusterrolebindings.rbac.authorization.k8s.io "${name}" -o json)"
    [[ -n "${obj}" ]] || { >&2 echo "ClusterRoleBinding ${name} is empty"; exit 1; }
    (umask 077 && jq 'del(.metadata.uid, .metadata.resourceVersion, .metadata.creationTimestamp,
        .metadata.managedFields, .metadata.generation, .metadata.selfLink, .status)' <<<"${obj}" > "${record}.tmp")
    mv "${record}.tmp" "${record}"
    echo "Recorded ClusterRoleBinding ${name}"
    ;;
  remove)
    name="$(recorded_name)"
    kubectl delete clusterrolebindings.rbac.authorization.k8s.io "${name}" --ignore-not-found "${as[@]}" >/dev/null
    echo "Deleted ClusterRoleBinding ${name}"
    ;;
  present)
    name="$(recorded_name)"
    presence "${name}"
    ;;
  restore)
    [[ -s "${record}" ]] || exit 0
    name="$(recorded_name)"
    if [[ "$(presence "${name}")" == "absent" ]]; then
      # Deckhouse may create it at the same moment: AlreadyExists is fine, the presence is checked below.
      if out="$(kubectl create -f "${record}" "${as[@]}" 2>&1)"; then
        echo "Created ClusterRoleBinding ${name} again"
      elif [[ "${out}" == *AlreadyExists* || "${out}" == *"already exists"* ]]; then
        echo "ClusterRoleBinding ${name} was created again by Deckhouse meanwhile"
      else
        >&2 echo "${out}"
        exit 1
      fi
    else
      echo "ClusterRoleBinding ${name} is present"
    fi
    [[ "$(presence "${name}")" == "present" ]] || { >&2 echo "ClusterRoleBinding ${name} is still absent"; exit 1; }
    rm -f "${record}"
    ;;
  *)
    >&2 echo "usage: $0 save <INSTANCE> | remove | present | restore"
    exit 2
    ;;
esac
