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

# Keep the functional suite on one Dex configuration as its tests create and delete Users.
set -Eeuo pipefail

script_dir="$(dirname "${BASH_SOURCE[0]}")"
source "${script_dir}/lib.sh"

bash "${script_dir}/ensure-module.sh"

dex_config_checksum() {
  kubectl -n "${DEX_NAMESPACE}" get deployment dex -o json |
    jq -er '.spec.template.metadata.annotations["checksum/config"]'
}

local_passwords_enabled() {
  kubectl -n "${DEX_NAMESPACE}" get secret dex -o jsonpath='{.data.config\.yaml}' |
    base64 -d | grep -E '^[[:space:]]*enablePasswordDB:[[:space:]]+true[[:space:]]*$' >/dev/null
}

wait_for_local_config() {
  local checksum
  local_passwords_enabled || return 1
  checksum="$(dex_config_checksum)" || return 1
  [[ -n "${checksum}" && "${checksum}" != "${old_checksum}" ]]
}

old_checksum=""
if ! local_passwords_enabled; then
  old_checksum="$(dex_config_checksum)"
fi

# This User has no groups or bindings. Discard its random password and let the existing suite
# cleanup remove the object. Its TTL also covers a run interrupted before that cleanup.
fixture=e2e-authn-local-connector
kubectl wait --for=delete "users.deckhouse.io/${fixture}" --timeout=60s
create_user local-connector "${fixture}" "${fixture}@example.com" 6h
rm -f "$(state_dir local-connector)/${fixture}.password"

wait_for 300 "Dex deployment uses the local password database" wait_for_local_config
kubectl -n "${DEX_NAMESPACE}" rollout status deployment/dex --timeout=5m
