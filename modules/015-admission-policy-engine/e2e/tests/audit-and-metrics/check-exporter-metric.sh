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

# Scrapes the constraint exporter from the gatekeeper-audit pod and waits
# for d8_gatekeeper_exporter_constraint_violations to carry the violation of the test pod.
# The exporter polls the constraint statuses every 30 seconds.
set -Eeuo pipefail
source "../common/scripts/lib.sh"

port_forward_pid=""
cleanup() {
  if [[ -n "${port_forward_pid}" ]]; then
    kill "${port_forward_pid}" 2>/dev/null || true
    wait "${port_forward_pid}" 2>/dev/null || true
  fi
}
trap cleanup EXIT
deadline=$(( $(date +%s) + 300 ))
while true; do
  ip="$(kubectl -n "${APE_NS}" get pod -l app=gatekeeper,control-plane=audit-controller \
    -o jsonpath='{.items[0].status.podIP}' 2>/dev/null || true)"
  metrics=""
  if [[ -n "${ip}" ]]; then
    if [[ -n "${port_forward_pid}" ]] && ! kill -0 "${port_forward_pid}" 2>/dev/null; then
      port_forward_pid=""
    fi
    if [[ -z "${port_forward_pid}" ]]; then
      pod="$(kubectl -n "${APE_NS}" get pod -l app=gatekeeper,control-plane=audit-controller \
        -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true)"
      if [[ -n "${pod}" ]]; then
        kubectl -n "${APE_NS}" port-forward --address 127.0.0.1 "pod/${pod}" 15060:15060 \
          >/tmp/e2e-ape-constraint-exporter-port-forward.log 2>&1 &
        port_forward_pid=$!
        for _ in {1..20}; do
          if curl -sS --max-time 1 "http://127.0.0.1:15060/metrics" >/dev/null 2>&1; then
            break
          fi
          sleep 1
        done
      fi
    fi
    metrics="$(curl -sS --max-time 10 "http://127.0.0.1:15060/metrics" || true)"
  fi
  samples="$(grep '^d8_gatekeeper_exporter_constraint_violations{' <<<"${metrics}" \
    | grep 'kind="D8ReadOnlyRootFilesystem"' \
    | grep '[{,]name="e2e-ape-sp-audit"' \
    | grep 'violating_name="e2e-ape-audit-violator"' \
    | grep 'violating_namespace="e2e-ape-audit"' || true)"
  if grep -Eq ' 1(\.0+)?$' <<<"${samples}"; then
    log "Exporter reports the violation: ${samples}"
    break
  fi
  if (( $(date +%s) >= deadline )); then
    echo "Exporter up: $(grep '^d8_gatekeeper_exporter_up' <<<"${metrics}" || echo '<no sample>')"
    echo "Samples of the test constraint: $(grep 'e2e-ape-sp-audit' <<<"${metrics}" || echo '<none>')"
    [[ -n "${metrics}" ]] || echo "Nothing scraped from the constraint-exporter port-forward"
    fail "d8_gatekeeper_exporter_constraint_violations does not report the test violation"
  fi
  sleep 10
done
