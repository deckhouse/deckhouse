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

: "${GO_TEST_RUNNER:?Go test report runner is required}"
cd "$(git rev-parse --show-toplevel)"
suite=${1:?Specify controller, module-hooks, module-hooks-1, module-hooks-2, modules, modules-1..modules-4, checkout or dhctl}
diff_base=${DIFF_BASE:-HEAD~1}
full_run=${GO_TEST_ALL:-false}
failed_suites=()
skipped_suite=false

# The former root and dhctl jobs supported skipping their suites by MR label.
labels='[]'
if [[ -n "${CI_MERGE_REQUEST_IID:-}" ]]; then
  labels=$(curl -fsS --retry 3 --retry-delay 2 --max-time 30 --header "JOB-TOKEN: ${CI_JOB_TOKEN}" \
    "${CI_API_V4_URL}/projects/${CI_MERGE_REQUEST_PROJECT_ID}/merge_requests/${CI_MERGE_REQUEST_IID}" |
    jq -ce '.labels | arrays')
fi

skip_suite() {
  local label=${SKIP_LABEL:-skip/$1}
  if jq -e --arg label "$label" 'index($label) != null' <<< "$labels" >/dev/null; then
    printf 'Skipping %s because of label %s\n' "$1" "$label"
    skipped_suite=true
    return 0
  fi
  return 1
}

affected() {
  if [[ "$full_run" == true ]]; then
    return 0
  fi
  local status=0
  git diff --quiet --no-renames "$diff_base"...HEAD -- "$@" || status=$?
  case "$status" in
    0) return 1 ;;
    1) return 0 ;;
    *) exit "$status" ;;
  esac
}

run_suite() {
  local name=$1
  shift
  printf '\n==> %s\n' "$name"
  "$@" || failed_suites+=("$name")
}

test_node_controller() (
  cd "$1/src" || exit
  local status=0
  GOFLAGS="${GOFLAGS:+$GOFLAGS }-buildvcs=false" make test LOCALBIN="$2" || status=$?
  if [[ -s cover-unit.out ]]; then
    "$GO_TEST_RUNNER" --import-coverprofile cover-unit.out || status=$?
  fi
  exit "$status"
)

test_registry_module() (
  cd "$1" || exit
  GOFLAGS="${GOFLAGS:+$GOFLAGS }-buildvcs=false" "$GO_TEST_RUNNER" -race -timeout "${TEST_TIMEOUT:-15m}" ./...
)

test_fencing_agent() (
  cd "$1/src" || exit
  GOFLAGS="${GOFLAGS:+$GOFLAGS }-buildvcs=false" "$GO_TEST_RUNNER" -race ./...
)

test_fencing_controller() (
  cd "$1/src" || exit
  local assets
  assets=$(make -s envtest LOCALBIN="$2" | tail -n 1)
  [[ -d "$assets" ]] || {
    printf 'Failed to resolve KUBEBUILDER_ASSETS from %s/src/Makefile: %s\n' "$1" "$assets" >&2
    exit 1
  }
  KUBEBUILDER_ASSETS="$assets" GOFLAGS="${GOFLAGS:+$GOFLAGS }-buildvcs=false" "$GO_TEST_RUNNER" -race ./...
)

test_dhctl() (
  cd dhctl || exit
  local -a packages=()
  mapfile -t packages < <(go list ./pkg/... ./cmd/... | grep -Ev '/pkg/preflight(/|$)')
  (( ${#packages[@]} > 0 )) || exit 1
  "$GO_TEST_RUNNER" -v -vet=off "${packages[@]}"
)

test_root_suite() {
  if ! skip_suite tests; then
    run_suite "$@"
  fi
}

test_root_libraries() {
  if [[ "$full_run" == true ]]; then
    test_root_suite 'Root Go libraries' env GO_TEST_REPORT_SUITE=go-libraries \
      "$GO_TEST_RUNNER" -race -timeout "${TESTS_TIMEOUT:-15m}" ./go_lib/...
  fi
}

test_dedicated_nested_modules() {
  if [[ "${CI_PIPELINE_SOURCE:-}" != merge_request_event && "$full_run" != true ]]; then
    return 0
  fi

  local node_manager=modules/040-node-manager
  local node_controller=$node_manager/images/node-controller
  local fencing_agent=$node_manager/images/fencing-agent
  local fencing_controller=$node_manager/images/fencing-controller
  local envtest_bin=${ENVTEST_ASSETS_DIR:-$HOME/envtest-assets}
  mkdir -p "$envtest_bin"

  # The controller suites also exercise the shared renderer and read manifests owned by other modules.
  if affected "$node_controller" "$node_manager/crds" modules/030-cloud-provider-yandex/crds \
      go_lib/machinetemplate ':(glob)**/030-cloud-provider-*/templates/registration.yaml' \
      ':(glob)**/030-cloud-provider-*/cloud-instance-manager/machine-class.yaml' \
      "$node_manager/templates/cluster-autoscaler" "$node_manager/hooks/internal/clusterautoscaler" \
      modules/002-deckhouse/templates/priority-class/standby.yaml; then
    run_suite node-controller test_node_controller "$node_controller" "$envtest_bin"
  fi
  if affected "$fencing_agent" "$fencing_controller" "$node_controller/crds" \
      "$node_manager/crds" "$node_manager/templates/fencing-agent"; then
    run_suite fencing-agent test_fencing_agent "$fencing_agent"
    run_suite fencing-controller test_fencing_controller "$fencing_controller" "$envtest_bin"
  fi

  local registry_images=modules/038-registry/images
  local registry_library=go_lib/registry
  # The registry library's tests also read the credentials agent source.
  if affected "$registry_library" "$registry_images/registry-agent" "$registry_images/registry-controller" \
      "$registry_images/registry-syncer" "$registry_images/docker-distribution" \
      modules/039-registry-packages-proxy/images/registry-packages-proxy/src/internal/credentials/agent.go; then
    local module
    for module in "$registry_images/registry-agent/src" "$registry_images/registry-controller/src" \
        "$registry_images/registry-syncer/src" "$registry_images/docker-distribution/wrapper" "$registry_library"; do
      run_suite "$module" test_registry_module "$module"
    done
  fi
}

test_changed_nested_modules() {
  local shard_index=$1
  local shard_total=$2
  local -a nested_exclusions=()
  if [[ "${CI_PIPELINE_SOURCE:-}" == merge_request_event || "$full_run" == true ]]; then
    nested_exclusions=(
      go_lib/registry
      modules/040-node-manager/images/fencing-agent/src
      modules/040-node-manager/images/fencing-controller/src
    )
  fi

  run_suite 'Nested Go modules' env \
    CI_NODE_INDEX="$shard_index" CI_NODE_TOTAL="$shard_total" \
    bash tools/test-changed.sh "${nested_exclusions[@]}"
}

test_module_hooks_shard() {
  local shard_index=$1
  local shard_total=$2
  local -a candidate_dirs=(
    modules
    global-hooks
    ee/modules
    ee/fe/modules
    ee/be/modules
    ee/se/modules
    ee/se-plus/modules
  )
  if [[ "$full_run" == true ]]; then
    candidate_dirs+=(ee/cse/modules)
  fi

  local -a roots=()
  local dir
  for dir in "${candidate_dirs[@]}"; do
    if [[ -d "$dir" ]]; then
      roots+=("./${dir}/...")
    fi
  done
  (( ${#roots[@]} > 0 )) || {
    echo 'No module hook directories found.' >&2
    return 1
  }

  make -k bin/gator bin/opa || return 1

  local pkg_list
  pkg_list=$(go list "${roots[@]}") || return 1
  local -a all_pkgs=()
  local -a shard_pkgs=()
  if [[ -n "$pkg_list" ]]; then
    mapfile -t all_pkgs < <(LC_ALL=C sort -u <<< "$pkg_list")
  fi
  (( ${#all_pkgs[@]} > 0 )) || {
    echo 'No Go packages found for module-hooks.' >&2
    return 1
  }

  local i
  for ((i = shard_index - 1; i < ${#all_pkgs[@]}; i += shard_total)); do
    shard_pkgs+=("${all_pkgs[i]}")
  done
  printf 'Module hooks shard %s/%s: %d/%d packages\n' \
    "$shard_index" "$shard_total" "${#shard_pkgs[@]}" "${#all_pkgs[@]}"
  if (( ${#shard_pkgs[@]} == 0 )); then
    return 0
  fi

  GO_TEST_REPORT_SUITE="module-hooks-${shard_index}" \
    "$GO_TEST_RUNNER" -cover -race -timeout="${TESTS_TIMEOUT:-15m}" -vet=off "${shard_pkgs[@]}"
}

case "$suite" in
  controller)
    test_root_suite 'Deckhouse controller' make -k tests-controller
    ;;
  module-hooks)
    test_root_suite 'Module hooks and templates' make -k tests-modules
    ;;
  module-hooks-1)
    test_root_suite 'Module hooks and templates (1/2)' test_module_hooks_shard 1 2
    ;;
  module-hooks-2)
    test_root_suite 'Module hooks and templates (2/2)' test_module_hooks_shard 2 2
    ;;
  modules-1)
    test_root_libraries
    test_dedicated_nested_modules
    ;;
  modules-2)
    test_changed_nested_modules 1 3
    ;;
  modules-3)
    test_changed_nested_modules 2 3
    ;;
  modules-4)
    test_changed_nested_modules 3 3
    ;;
  modules)
    test_root_libraries
    test_dedicated_nested_modules
    test_changed_nested_modules 1 1
    ;;
  checkout)
    test_root_suite 'Deckhouse controller and module hooks' make -k tests-controller tests-modules
    test_root_libraries
    test_dedicated_nested_modules
    test_changed_nested_modules "${CI_NODE_INDEX:-1}" "${CI_NODE_TOTAL:-1}"
    ;;
  dhctl)
    if ! skip_suite dhctl_tests; then
      run_suite dhctl test_dhctl
    fi
    ;;
  *)
    printf 'Unknown Go unit test suite: %s\n' "$suite" >&2
    exit 1
    ;;
esac

if (( ${#failed_suites[@]} > 0 )); then
  printf '\nFailed Go test suites\n' >&2
  printf '  %s\n' "${failed_suites[@]}" >&2
  exit 1
fi
if [[ "$full_run" == true && "$skipped_suite" == true ]]; then
  echo 'The full unit coverage measurement is incomplete because a suite was skipped.' >&2
  exit 1
fi
