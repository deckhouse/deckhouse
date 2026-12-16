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

set -Eeuo pipefail

enabled="$(kubectl -n d8-user-authz get configmap d8-user-authz-multitenancy-state -o jsonpath='{.data.enableMultiTenancy}')"
if [[ "${enabled}" != true ]]; then
  echo "Bind delegation requires multi-tenancy to be enabled" >&2
  exit 1
fi

# shellcheck source=../common/scripts/lib.sh
source ../common/scripts/lib.sh

ns="${NAMESPACE:?Chainsaw test namespace is required}"
outside_ns="${1:?An application namespace outside the CAR scope is required}"
actor="system:serviceaccount:${ns}:delegator"
recipient="system:serviceaccount:${ns}:recipient"
expect=../common/scripts/expect.sh

kubectl -n "${ns}" create serviceaccount delegator
kubectl -n "${ns}" create serviceaccount recipient
kubectl apply -f - <<'YAML'
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: e2e-authz-bind-target
  labels:
    e2e.deckhouse.io/suite: user-authz
rules:
- apiGroups: [""]
  resources: [pods, nodes]
  verbs: [get]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: e2e-authz-bind-writer
  labels:
    e2e.deckhouse.io/suite: user-authz
rules:
- apiGroups: [deckhouse.io]
  resources: [clusterauthorizationrules]
  verbs: [create, get, patch, update]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: e2e-authz-bind-delegator
  labels:
    e2e.deckhouse.io/suite: user-authz
rules:
- apiGroups: [rbac.authorization.k8s.io]
  resources: [clusterroles]
  resourceNames: [e2e-authz-bind-target, "user-authz:scale"]
  verbs: [bind]
YAML
kubectl create clusterrolebinding e2e-authz-bind-writer \
  --clusterrole=e2e-authz-bind-writer --serviceaccount="${ns}:delegator"
kubectl -n "${ns}" create role e2e-authz-bind-delegator \
  --verb=bind --resource=clusterroles.rbac.authorization.k8s.io \
  --resource-name=e2e-authz-bind-target --resource-name=user-authz:scale
kubectl -n "${ns}" create rolebinding e2e-authz-bind-delegator \
  --role=e2e-authz-bind-delegator --serviceaccount="${ns}:delegator"

manifest() {
  local version="$1"
  cat <<YAML
apiVersion: deckhouse.io/${version}
kind: ClusterAuthorizationRule
metadata:
  name: e2e-authz-bind-grant
  labels:
    e2e.deckhouse.io/suite: user-authz
spec:
  subjects:
  - kind: ServiceAccount
    namespace: ${ns}
    name: recipient
  limitNamespaces: [${ns}]
  additionalRoles:
  - apiGroup: rbac.authorization.k8s.io
    kind: ClusterRole
    name: e2e-authz-bind-target
  allowScale: true
YAML
}

check_outside_scope() {
  local decision
  decision="$(SAR_GROUPS="system:authenticated,system:serviceaccounts,system:serviceaccounts:${ns}" \
    sar_decide "${recipient}" get "" pods "" "${outside_ns}")"
  case "${decision}" in
    "deny either you have no access to the namespace or the namespace does not exist"*) ;;
    *)
      printf 'Expected the authorization webhook to deny pods in %s, got: %s\n' "${outside_ns}" "${decision}" >&2
      return 1
      ;;
  esac
}

manifest v1 | bash "${expect}" denied 'cannot bind ClusterRole "e2e-authz-bind-target" in cluster scope' \
  -- kubectl --as="${actor}" create --dry-run=server -f -
kubectl create clusterrolebinding e2e-authz-bind-delegator \
  --clusterrole=e2e-authz-bind-delegator --serviceaccount="${ns}:delegator"
manifest v1 | bash "${expect}" allowed -- kubectl --as="${actor}" apply --server-side -f -
kubectl wait --for=condition=Ready clusterauthorizationrule/e2e-authz-bind-grant --timeout=90s
manifest v1alpha1 | bash "${expect}" allowed -- kubectl --as="${actor}" apply --server-side --dry-run=server -f -

bash "${expect}" allowed -- kubectl --as="${recipient}" auth can-i -n "${ns}" get pods
check_outside_scope
bash "${expect}" denied 'no' -- kubectl --as="${recipient}" auth can-i -n default get pods
bash "${expect}" allowed -- kubectl --as="${recipient}" auth can-i get nodes
bash "${expect}" allowed -- kubectl --as="${recipient}" auth can-i -n "${ns}" update deployments --subresource=scale
bash "${expect}" denied 'no' -- kubectl --as="${actor}" auth can-i -n "${ns}" get pods

kubectl delete clusterrolebinding e2e-authz-bind-delegator
# The RBAC authorizer can briefly still have the deleted binding in its cache.
for _ in $(seq 1 30); do
  if [[ "$(kubectl --as="${actor}" auth can-i bind clusterroles/e2e-authz-bind-target || true)" == no ]]; then
    break
  fi
  sleep 1
done
manifest v1 | bash "${expect}" denied 'cannot bind ClusterRole "e2e-authz-bind-target" in cluster scope' \
  -- kubectl --as="${actor}" apply --server-side -f -
bash "${expect}" allowed -- kubectl --as="${recipient}" auth can-i -n "${ns}" get pods
check_outside_scope
bash "${expect}" allowed -- kubectl --as="${recipient}" auth can-i get nodes
