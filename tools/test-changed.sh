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

# Run `go test` in nested Go modules touched by the diff between $DIFF_BASE and
# HEAD. The modules are found by changed-go-modules.sh.
#
# `make tests-modules` (TESTS_PATH = ./modules/... and the ee ones) stops at a
# nested module boundary, so tests of images/*/src, go_lib/* and pkg/* modules
# with their own go.mod never run in CI otherwise. Modules that already have a
# dedicated CI job are skipped, see SKIP_MODULES.
#
# Packages under e2e/ are left out, as the modules' own `make test` does: they
# need a kind cluster and docker. Suites built on controller-runtime envtest get
# kube-apiserver and etcd through KUBEBUILDER_ASSETS, downloaded by setup-envtest
# only when an affected module has such a suite. Without the assets these suites
# either fail or skip themselves, and a skipped suite tests nothing.
#
# Inputs (env vars):
#   DIFF_BASE             — git ref/SHA to diff against. Default: HEAD~1.
#   GO_TEST_ARGS          — args for `go test` before the package list.
#                           Default: -timeout ${TEST_TIMEOUT:-15m}.
#   GO_TEST_RUNNER        — optional executable that receives the Go test arguments.
#   GO_TEST_ALL           — enumerate tracked Go modules instead of using DIFF_BASE.
#   KUBEBUILDER_ASSETS    — envtest binaries; when set, nothing is downloaded.
#   ENVTEST_K8S_VERSION   — Kubernetes version of the envtest binaries. Default: 1.34.1.
#   SETUP_ENVTEST_VERSION — setup-envtest version to install. Default: release-0.22.
#   ENVTEST_DIR           — where setup-envtest and the binaries go.
#                           Default: ${XDG_CACHE_HOME:-$HOME/.cache}/deckhouse-envtest.

# Arguments are additional repo-relative module directories to skip.

set -Eeuo pipefail

DIFF_BASE="${DIFF_BASE:-HEAD~1}"
GO_TEST_ARGS="${GO_TEST_ARGS:--timeout ${TEST_TIMEOUT:-15m}}"
TEST_COMMAND=(go test)
if [[ -n "${GO_TEST_RUNNER:-}" ]]; then
  TEST_COMMAND=("$GO_TEST_RUNNER")
fi
ENVTEST_K8S_VERSION="${ENVTEST_K8S_VERSION:-1.34.1}"
SETUP_ENVTEST_VERSION="${SETUP_ENVTEST_VERSION:-release-0.22}"
ENVTEST_DIR="${ENVTEST_DIR:-${ENVTEST_ASSETS_DIR:-${XDG_CACHE_HOME:-$HOME/.cache}/deckhouse-envtest}}"

# These modules are covered by dedicated test suites.
SKIP_MODULES=(
  '.'
  'dhctl'
  'modules/040-node-manager/images/node-controller/src'
  'modules/038-registry/images/registry-agent/src'
  'modules/038-registry/images/registry-controller/src'
  'modules/038-registry/images/registry-syncer/src'
  'modules/038-registry/images/docker-distribution/wrapper'
  "$@"
)

# Download the envtest binaries once and export KUBEBUILDER_ASSETS. envtest reads
# KUBEBUILDER_ASSETS before the BinaryAssetsDirectory a suite sets itself.
ensure_envtest() {
  if [[ -n "${KUBEBUILDER_ASSETS:-}" ]]; then
    return 0
  fi
  echo "Installing envtest binaries for Kubernetes ${ENVTEST_K8S_VERSION} into ${ENVTEST_DIR}"
  # Called from a condition, where set -e does not apply: every step returns explicitly.
  mkdir -p "$ENVTEST_DIR" || return 1
  if [[ ! -x "$ENVTEST_DIR/setup-envtest" ]]; then
    GOBIN="$ENVTEST_DIR" GOFLAGS="${GOFLAGS:+$GOFLAGS }-buildvcs=false" \
      go install "sigs.k8s.io/controller-runtime/tools/setup-envtest@${SETUP_ENVTEST_VERSION}" || return 1
  fi
  local assets
  assets="$("$ENVTEST_DIR/setup-envtest" use "$ENVTEST_K8S_VERSION" --bin-dir "$ENVTEST_DIR" -p path)" || return 1
  [[ -n "$assets" ]] || return 1
  export KUBEBUILDER_ASSETS="$assets"
}

uses_envtest() {
  grep -rq --include='*_test.go' 'sigs.k8s.io/controller-runtime/pkg/envtest' "$1"
}

if [[ "${GO_TEST_ALL:-}" == true ]]; then
  # The full coverage run also includes the registry library and fencing suites.
  SKIP_MODULES+=(
    'go_lib/registry'
    'modules/040-node-manager/images/fencing-agent/src'
    'modules/040-node-manager/images/fencing-controller/src'
  )
  changed="$(git ls-files -- 'go.mod' '*/go.mod' |
    awk '$0 !~ /(^|\/)(testdata|vendor|e2e)(\/|$)|-e2e\/go\.mod$/ {sub(/(^|\/)go\.mod$/, ""); print ($0 == "" ? "." : $0)}')"
else
  # A failed git diff must fail the job.
  changed="$(
    DIFF_BASE="$DIFF_BASE" bash "$(dirname "${BASH_SOURCE[0]}")/changed-go-modules.sh" \
      '*.go' \
      'go.mod' 'go.sum' \
      '**/go.mod' '**/go.sum' \
      'go_lib/k8sversions/versions_generated.yml' \
      '**/testdata/**'
  )"
fi
CHANGED_MODULES=()
if [[ -n "$changed" ]]; then
  mapfile -t CHANGED_MODULES <<< "$changed"
fi

AFFECTED=()
for mod in "${CHANGED_MODULES[@]}"; do
  skip=""
  for skipped in "${SKIP_MODULES[@]}"; do
    if [[ "$mod" == "$skipped" ]]; then
      skip=1
      break
    fi
  done
  if [[ -n "$skip" ]]; then
    echo "Skipping ./${mod}: listed in SKIP_MODULES."
    continue
  fi
  AFFECTED+=("$mod")
done

if (( ${#AFFECTED[@]} == 0 )); then
  echo "No nested Go modules to test."
  exit 0
fi

shard_index=${CI_NODE_INDEX:-1}
shard_total=${CI_NODE_TOTAL:-1}
echo "Go modules in shard $shard_index/$shard_total:"

FAILED=()
for ((i = shard_index - 1; i < ${#AFFECTED[@]}; i += shard_total)); do
  mod=${AFFECTED[i]}
  echo ""
  echo "============================================================"
  echo "Running go test in ./${mod}"
  echo "============================================================"
  if uses_envtest "$mod" && ! ensure_envtest; then
    echo "Could not install the envtest binaries." >&2
    FAILED+=("$mod")
    continue
  fi
  (
    cd "$mod"
    pkgs="$(GOFLAGS="${GOFLAGS:+$GOFLAGS }-buildvcs=false" go list ./...)" || exit 1
    pkgs="$(grep -vE '/e2e(/|$)' <<< "$pkgs" || true)"
    if [[ -z "$pkgs" ]]; then
      echo "No packages to test outside e2e/."
      exit 0
    fi
    # shellcheck disable=SC2086 # GO_TEST_ARGS holds several flags, pkgs several packages.
    GOFLAGS="${GOFLAGS:+$GOFLAGS }-buildvcs=false" "${TEST_COMMAND[@]}" $GO_TEST_ARGS $pkgs
  ) || FAILED+=("$mod")
done

if (( ${#FAILED[@]} > 0 )); then
  echo ""
  echo "go test failed in:"
  for mod in "${FAILED[@]}"; do echo "  - $mod"; done
  exit 1
fi
