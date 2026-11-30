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

# The access check of a DexAuthenticator that cannot be answered. The ClusterRoleBinding that lets the
# shared dex-authenticator ask its reviews is deleted, so the API server answers every review with 403:
# an error, which the instance never keeps. Once the allow the instance kept before has expired, /auth
# must answer 401 Unavailable and the sign-in page 503, never let the user in.
#
# Usage: scenarios.sh <SCENARIO>; NS is the namespace of the test.
#
# Parameters, besides those of access-check.sh:
#   E2E_AUTHN_UNAVAILABLE_MARGIN    seconds past the expiry of the kept allow before the check (10);
#   E2E_AUTHN_UNAVAILABLE_ATTEMPTS  how many times the wait starts again when Deckhouse restored the
#                                   binding before the check (3).
set -Eeuo pipefail
source ../../tests/common/scripts/lib.sh
source ../../tests/common/scripts/access-check.sh

TEST="access-check-unavailable"
USER_NAME="e2e-authn-unav-user"
BINDING="../../tests/common/scripts/access-reviews-binding.sh"
IMMEDIATE=30
MARGIN="${E2E_AUTHN_UNAVAILABLE_MARGIN:-10}"
ATTEMPTS="${E2E_AUTHN_UNAVAILABLE_ATTEMPTS:-3}"


# binding_present tells whether the access-reviews binding exists; an error of the API server fails the
# case (it is called in conditions, where set -e does not apply).
binding_present() {
  local state
  state="$(bash "${BINDING}" present)"
  [[ "${state}" == "present" || "${state}" == "absent" ]] || die "cannot tell whether the access-reviews binding is present"
  [[ "${state}" == "present" ]]
}

# reviews_refused <INSTANCE> tells whether the API server refuses the reviews of the instance now, for
# up to 15 seconds while the deletion of the binding reaches the authorizer.
reviews_refused() {
  local out deadline=$(( $(date +%s) + 15 ))
  while :; do
    out="$(kubectl auth can-i create subjectaccessreviews.authorization.k8s.io --as "system:serviceaccount:d8-user-authn:$1" \
      --as-group system:serviceaccounts --as-group system:serviceaccounts:d8-user-authn 2>&1)" || true
    [[ "${out}" == no* ]] && return 0
    (( $(date +%s) < deadline )) || { echo "kubectl auth can-i answered: ${out}"; return 1; }
    sleep 2
  done
}

scenario_user() {
  create_user "${TEST}" "${USER_NAME}" "${USER_NAME}@example.com"
}

# The object asks for a permission the user has and, where permission-browser serves
# NamespaceAccessReview, for access to the namespace, which the RoleBinding gives: then both reviews
# fail when the binding is gone.
scenario_protect() {
  local api namespace_access=false spec
  api="$(access_namespace_api)"
  [[ -n "${api}" ]] || die "cannot tell whether the cluster serves the NamespaceAccessReview API"
  [[ "${api}" == "present" ]] && namespace_access=true
  log "BRANCH: NamespaceAccessReview API ${api}: requiredAccess ${namespace_access}"
  access_apply_ingress e2e-authn-unav-app http
  spec='{"allowedGroups":["e2e-authn-unav-group"],"requiredPermission":{"resource":"configmaps","verb":"get"}}'
  # requiredAccess with the default scope Namespace: access to the namespace of the object.
  if [[ "${namespace_access}" == "true" ]]; then
    spec="$(jq -c '. + {requiredAccess: {scope: "Namespace"}}' <<<"${spec}")"
  fi
  access_apply_da "${spec}"
  access_wait_served True
}

scenario_allowed() {
  access_sign_in "${USER_NAME}" "${JAR}" || die "the user must be able to sign in"
  access_expect "${JAR}" allowed "${IMMEDIATE}" "the user with the permission, the reviews answered"
  access_expect_app_ok "${JAR}" "the user with the permission"
  # The instance keeps this allow for ACCESS_ALLOW_TTL seconds from now.
  date +%s > "${ACC_DIR}/last-allow"
}

# (and for the review of permission-browser where it is served).
scenario_unavailable() {
  local instance last until attempt=1 restored n proven=false
  instance="$(access_instance)"
  [[ -n "${instance}" ]] || die "cannot tell which instance serves DexAuthenticator ${ACC_DA}"
  bash "${BINDING}" save "${instance}"
  bash "${BINDING}" remove
  # The case proves something only if nothing else lets the instance ask the reviews.
  if ! reviews_refused "${instance}"; then
    log "NOT PROVEN: system:serviceaccount:d8-user-authn:${instance} may still create SubjectAccessReviews without the binding (another binding grants it); the unit tests of patch 020 are the guard"
    return 0
  fi
  last="$(cat "${ACC_DIR}/last-allow")"
  until=$(( last + ACCESS_ALLOW_TTL + MARGIN ))

  while (( attempt <= ATTEMPTS )); do
    # No request reaches the instance while the kept allow expires: a review happens only on a request,
    # so a binding Deckhouse brings back meanwhile is deleted again before it can answer one.
    restored=0
    log "Attempt ${attempt}: waiting $(( until - $(date +%s) ))s until the kept allow has expired"
    while (( $(date +%s) < until )); do
      if binding_present; then
        restored=$(( restored + 1 ))
        bash "${BINDING}" remove
      fi
      sleep 2
    done
    if binding_present; then
      bash "${BINDING}" remove
      restored=$(( restored + 1 ))
    fi
    (( restored == 0 )) || log "Deckhouse created the binding again ${restored} times during the wait; it was deleted again"
    sleep 3

    for n in 1 2 3 4 5; do
      access_auth "${JAR}"
      case "${ACC_RESULT}" in
        unavailable) ;;
        allowed)
          if binding_present; then
            log "Deckhouse created the binding again right before request ${n}; the allow it gave is kept for ${ACCESS_ALLOW_TTL}s, starting over"
            bash "${BINDING}" remove
            until=$(( $(date +%s) + ACCESS_ALLOW_TTL + MARGIN ))
            attempt=$(( attempt + 1 ))
            continue 2
          fi
          die "/auth let the user in while the reviews fail and the kept allow has expired"
          ;;
        *) die "/auth must answer 401 Unavailable while the reviews fail, request ${n} got ${ACC_RESULT}" ;;
      esac
      sleep 1
    done
    proven=true
    break
  done
  if [[ "${proven}" != "true" ]]; then
    log "NOT PROVEN: Deckhouse created the access-reviews binding again in each of ${ATTEMPTS} attempts before the check; the unit tests of patch 020 (an error never kept, an expired allow never used) are the guard"
    return 0
  fi
  log "/auth answers 401 with X-Auth-Request-Result Unavailable after the kept allow expired, never 200"
  access_expect_app_redirect "${JAR}" "reviews failing"
  access_expect_unavailable_page "${JAR}" "reviews failing"
  if binding_present; then
    log "The binding came back during the page checks; the checks above had already passed"
  fi
}

scenario_restored() {
  bash "${BINDING}" restore
  # An error is never kept: the next review after the binding is back answers.
  access_expect "${JAR}" allowed "$(( IMMEDIATE * 2 ))" "the binding restored"
  access_expect_app_ok "${JAR}" "the binding restored"
}

scenario_cleanup() {
  kubectl delete users.deckhouse.io "${USER_NAME}" --ignore-not-found || true
}

# The scenarios that only create or delete objects do without the discovery of Dex and the ingress
# controller, so that a cleanup never stops at a controller that is not Ready.
case "${1:-}" in
  user | cleanup) ;;
  *)
    access_init "${TEST}" e2e-authn-unav
    JAR="${ACC_DIR}/${USER_NAME}.jar"
    ;;
esac

case "${1:-}" in
  user) scenario_user ;;
  protect) scenario_protect ;;
  allowed) scenario_allowed ;;
  unavailable) scenario_unavailable ;;
  restored) scenario_restored ;;
  cleanup) scenario_cleanup ;;
  *) die "unknown scenario '${1:-}'" ;;
esac
