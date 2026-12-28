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

# Verify admission-policy-engine bootstrap through Deckhouse hook metrics.
# Scrape the leader the way the cluster serves the controller:
# - Protected controller API: HTTPS on controller port 4222.
#   Trust the public CA managed by Deckhouse.
#   Authenticate as the test ServiceAccount with access to metrics.
# - Otherwise: plain HTTP on the controller port 4222.
# Require this module's metrics and reject an unfinished bootstrap.
set -Eeuo pipefail
source "../common/scripts/lib.sh"

# Keep the bearer token in private files, outside command-line arguments and logs.
umask 077
request_dir="$(mktemp -d)"
port_forward_pid=""
cleanup() {
  if [[ -n "${port_forward_pid}" ]]; then
    kill "${port_forward_pid}" 2>/dev/null || true
    wait "${port_forward_pid}" 2>/dev/null || true
  fi
  rm -rf "${request_dir}"
}
trap cleanup EXIT

# The leader Service publishes this port only when the controller API is protected.
# The process timeout also bounds kubectl discovery and retries.
controller_api_port="$(timeout --kill-after=1s 9s kubectl --request-timeout=8s \
  -n d8-system get service deckhouse-leader \
  -o jsonpath='{.spec.ports[?(@.name=="controller-api")].port}')"

if [[ -n "${controller_api_port}" ]]; then
  # This ConfigMap contains the public serving CA, not its private key.
  timeout --kill-after=1s 9s kubectl --request-timeout=8s \
    -n d8-system get configmap kube-rbac-proxy-ca.crt \
    -o jsonpath='{.data.ca\.crt}' > "${request_dir}/ca.crt"
  [[ -s "${request_dir}/ca.crt" ]] || fail "The kube-rbac-proxy serving CA is empty"

  # The runner's kubeconfig requests a token for the test ServiceAccount.
  # The metrics request uses that account's permissions.
  metrics_token="$(timeout --kill-after=1s 9s kubectl --request-timeout=8s \
    -n e2e-ape create token e2e-ape-deckhouse-metrics-reader --duration=10m)"
  [[ -n "${metrics_token}" ]] || fail "The metrics service account token is empty"
  printf 'header = "Authorization: Bearer %s"\n' "${metrics_token}" > "${request_dir}/curlrc"
  unset metrics_token
fi

proxy_server_name=deckhouse-kube-rbac-proxy.d8-system.svc
curl_options=(--disable --silent --show-error --fail --noproxy '*' --connect-timeout 5 --max-time 10)
metrics_url=""
hook_metrics=""

# Leave time for local processing and cleanup within the 3-minute Chainsaw step.
# Wait budget: 30s setup + 6 * (10s kubectl + 10s curl) + 5 * 5s sleep = 175s.
for attempt in {1..6}; do
  if (( attempt > 1 )); then
    sleep 5
  fi

  # A failed scrape may coincide with a leader change, so refresh its IP.
  # During the change no Pod may carry the leader label; the next attempt looks again.
  leader_ip="$(timeout --kill-after=1s 9s kubectl --request-timeout=8s \
    -n d8-system get pod -l app=deckhouse,leader=true \
    -o jsonpath='{.items[*].status.podIP}' || true)"
  leader_ip="${leader_ip%% *}"
  [[ -n "${leader_ip}" ]] || continue

  if [[ -n "${controller_api_port}" && -z "${port_forward_pid}" ]]; then
    leader_service="$(timeout --kill-after=1s 9s kubectl --request-timeout=8s \
      -n d8-system get service deckhouse-leader -o jsonpath='{.metadata.name}' || true)"
    if [[ -n "${leader_service}" ]]; then
      kubectl -n d8-system port-forward --address 127.0.0.1 "service/${leader_service}" 4222:8080 \
        >/tmp/e2e-ape-deckhouse-metrics-port-forward.log 2>&1 &
      port_forward_pid=$!
      for _ in {1..20}; do
        if curl --disable --silent --show-error --fail --noproxy '*' --max-time 1 \
            "http://127.0.0.1:4222/metrics/hooks" >/dev/null 2>&1; then
          break
        fi
        sleep 1
      done
    fi
  fi

  # curl --resolve requires brackets around IPv6 addresses.
  resolve_ip="${leader_ip}"
  if [[ "${resolve_ip}" == *:* ]]; then
    resolve_ip="[${resolve_ip}]"
  fi

  if [[ -n "${controller_api_port}" ]]; then
    # Connect to the leader IP while verifying the DNS name in its certificate.
    # The CA verifies the server; the bearer token identifies the test ServiceAccount.
    metrics_url="https://${proxy_server_name}:${controller_api_port}/metrics/hooks"
    if hook_metrics="$(curl "${curl_options[@]}" --proto '=https' \
        --config "${request_dir}/curlrc" \
        --cacert "${request_dir}/ca.crt" \
        --resolve "${proxy_server_name}:${controller_api_port}:127.0.0.1" \
        "${metrics_url}")"; then
      break
    fi
  else
    metrics_url="http://${leader_ip}:4222/metrics/hooks"
    leader_pod="$(timeout --kill-after=1s 9s kubectl --request-timeout=8s \
      -n d8-system get pod -l app=deckhouse,leader=true \
      -o jsonpath='{.items[0].metadata.name}' || true)"
    if hook_metrics="$(kubectl -n d8-system exec "${leader_pod}" -c deckhouse -- \
        /usr/bin/curl -sS --fail --max-time 10 "${metrics_url}")"; then
      break
    fi
  fi

  # A failed transfer may still have returned part of the response.
  hook_metrics=""
done
[[ -n "${leader_ip}" ]] || fail "No Deckhouse leader pod found"
[[ -n "${hook_metrics}" ]] || fail "Cannot scrape ${metrics_url} on leader ${leader_ip}"

# An unrelated response could also lack the bootstrap metric.
# This persistent metric confirms that we reached the module's hook metrics.
if ! grep -q '^d8_admission_policy_engine_pss_default_action' <<<"${hook_metrics}"; then
  fail "d8_admission_policy_engine_pss_default_action is missing: the scrape does not reach the hook metrics of the module"
fi

# The hook removes this metric after bootstrap; a sample of 1 means it is unfinished.
bootstrap_samples="$(grep '^d8_admission_policy_engine_not_bootstrapped' <<<"${hook_metrics}" || true)"
log "Samples: ${bootstrap_samples:-<none, the metric is expired>}"
if grep -Eq ' 1(\.0+)?$' <<<"${bootstrap_samples}"; then
  fail "The module reports itself as not bootstrapped"
fi
