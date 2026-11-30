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

# The scenarios of requiredPermission and requiredAccess on one DexAuthenticator,
# e2e-authn-rp, whose spec each scenario sets as a whole. Every scenario waits for the Served
# condition of the generation it applied before it asserts anything.
#
# Usage: scenarios.sh <SCENARIO>; NS is the namespace of the test.
#
# The shared dex-authenticator keeps a decision under a key of the client, the permission, the user
# and the groups, so each scenario asks for a permission of its own: a decision of a previous scenario
# never answers for it. A scenario that waits for a kept decision says so, with the limits of
# access-check.sh (E2E_AUTHN_ALLOW_TTL, E2E_AUTHN_DENY_TTL, E2E_AUTHN_CACHE_MARGIN).
set -Eeuo pipefail
source ../../tests/common/scripts/lib.sh
source ../../tests/common/scripts/access-check.sh

TEST="dex-authenticator-required-permission"
OTHER_NS="e2e-authn-rp-other"
U1="e2e-authn-rp-user"
U2="e2e-authn-rp-member"
U3="e2e-authn-rp-outsider"
U1_EMAIL="${U1}@example.com"
U2_EMAIL="${U2}@example.com"
G_ALLOWED="e2e-authn-rp-allowed"
G_GRANTED="e2e-authn-rp-granted"
# The spec every scenario starts from: the user must be in the allowed group, and the application gets
# the ID token in Authorization.
BASE_SPEC="{\"allowedGroups\":[\"${G_ALLOWED}\"],\"sendAuthorizationHeader\":true}"
# A new permission has no decision kept: the first answers come from a review.
IMMEDIATE=30

DENY_WAIT=$(( ACCESS_DENY_TTL + ACCESS_MARGIN ))
ALLOW_WAIT=$(( ACCESS_ALLOW_TTL + ACCESS_MARGIN ))

# init discovers Dex and the ingress controller; the scenarios that only create or delete objects do
# without it, so that a cleanup never stops at a controller that is not Ready.
# Sessions: J1 of U1 signed in before the fields were set, JG of U1 and J2 of U2 signed in after.
init() {
  access_init "${TEST}" e2e-authn-rp
  J1="${ACC_DIR}/${U1}.jar"
  JG="${ACC_DIR}/${U1}.groups.jar"
  J2="${ACC_DIR}/${U2}.jar"
}

# spec <EXTRA_JSON> prints the base spec with the keys of EXTRA_JSON.
spec() {
  local extra="${1:-}"
  [[ -n "${extra}" ]] || extra='{}'
  jq -c --argjson extra "${extra}" '. + $extra' <<<"${BASE_SPEC}"
}

# apply <EXTRA_JSON> applies the spec and waits until the instance serves its generation.
apply() {
  access_apply_da "$(spec "${1:-}")"
  access_wait_served True
}

sign_in() {
  access_sign_in "$1" "$2" || die "user $1 must be able to sign in to the application"
}

# token_groups <JAR> prints the groups claim of the ID token the application gets in Authorization and
# checks that the token has no deckhouse_groups claim. The token is not printed.
token_groups() {
  local token claims
  access_app "$1" "/header?key=Authorization"
  [[ "${ACC_APP_CODE}" == "200" ]] || die "the application must answer /header, got ${ACC_APP_CODE}"
  token="$(tr -d '\r\n' < "${ACC_BODY}")"
  : > "${ACC_BODY}"
  [[ "${token}" == "Bearer "*.*.* ]] || die "the application must get 'Authorization: Bearer <ID token>' (sendAuthorizationHeader), got ${#token} characters"
  claims="$(jwt_claims "${token#Bearer }")"
  [[ -n "${claims}" ]] || die "the ID token in Authorization does not decode"
  jq -e 'has("deckhouse_groups") | not' <<<"${claims}" >/dev/null \
    || die "the ID token the application gets must not carry deckhouse_groups"
  jq -e --arg email "${U1_EMAIL}" '.email == $email' <<<"${claims}" >/dev/null \
    || die "the ID token the application gets must be of ${U1_EMAIL}, it is of $(jq -r .email <<<"${claims}")"
  jq -c '.groups // []' <<<"${claims}"
}

scenario_users() {
  create_user "${TEST}" "${U1}" "${U1_EMAIL}"
  create_user "${TEST}" "${U2}" "${U2_EMAIL}"
  create_user "${TEST}" "${U3}" "${U3}@example.com"
}

scenario_groups_ready() {
  user_groups() {
    kubectl get users.deckhouse.io "${U1}" -o json \
      | jq -e --arg a "${G_ALLOWED}" --arg g "${G_GRANTED}" '(.status.groups // []) | (index($a) != null) and (index($g) != null)'
  }
  wait_for 180 "User ${U1} in groups ${G_ALLOWED} and ${G_GRANTED}" user_groups
  kubectl -n "${OTHER_NS}" create role e2e-authn-rp-configmaps-get --verb=get --resource=configmaps --dry-run=client -o yaml \
    | kubectl apply -f - >/dev/null
  log "Role ${OTHER_NS}/e2e-authn-rp-configmaps-get"
}

scenario_protect() {
  access_apply_ingress e2e-authn-rp-app http
  apply
}

# An object without the fields lets a user of the allowed group in without any right.
scenario_without_fields_before() {
  sign_in "${U1}" "${J1}"
  access_expect "${J1}" allowed "${IMMEDIATE}" "no fields, no right of the user"
  [[ -z "$(access_header "${ACC_HEADERS}" X-Auth-Request-Result)" ]] \
    || die "an allowed /auth must not carry X-Auth-Request-Result"
  access_expect_app_ok "${J1}" "no fields"
  access_app "${J1}" "/header?key=X-Auth-Request-Email"
  [[ "${ACC_APP_CODE}" == "200" && "$(tr -d '\r\n' < "${ACC_BODY}")" == "${U1_EMAIL}" ]] \
    || die "the application must get X-Auth-Request-Email ${U1_EMAIL}, got ${ACC_APP_CODE}"
  log "the application gets X-Auth-Request-Email ${U1_EMAIL}"
}

# The schema refuses a permission without a verb and a key it does not know (strict
# field validation of kubectl), and takes a complete one.
scenario_schema() {
  local out rc
  manifest() {
    jq -n --argjson perm "$1" '{
        apiVersion: "deckhouse.io/v1", kind: "DexAuthenticator",
        metadata: {name: "e2e-authn-rp-schema"},
        spec: {applicationDomain: "e2e-authn-rp-schema.example.com", applicationIngressClassName: "e2e-authn-unused",
               requiredPermission: $perm}}'
  }
  rc=0
  out="$(manifest '{"resource":"configmaps","verb":"get","name":"x","subresource":"status","group":""}' \
    | kubectl -n "${NS}" create --dry-run=server -f - 2>&1)" || rc=$?
  (( rc == 0 )) || die "a complete requiredPermission must be accepted: ${out}"
  rc=0
  out="$(manifest '{"resource":"configmaps"}' | kubectl -n "${NS}" create --dry-run=server -f - 2>&1)" || rc=$?
  (( rc != 0 )) && [[ "${out}" == *"spec.requiredPermission.verb: Required value"* ]] \
    || die "requiredPermission without verb must be refused with 'spec.requiredPermission.verb: Required value', got (${rc}): ${out}"
  log "${out}"
  rc=0
  out="$(manifest '{"resource":"configmaps","verb":"get","namespace":"other"}' | kubectl -n "${NS}" create --dry-run=server -f - 2>&1)" || rc=$?
  (( rc != 0 )) && [[ "${out}" == *'unknown field "spec.requiredPermission.namespace"'* ]] \
    || die "requiredPermission.namespace must be refused as an unknown field, got (${rc}): ${out}"
  log "${out}"
}

# A user without the permission is refused, the sign-in page says so
# in both languages; a permission in another namespace does not count; a RoleBinding in the namespace
# of the object lets the user in.
scenario_permission() {
  apply '{"requiredPermission":{"resource":"configmaps","verb":"get"}}'
  # A session made now carries the full groups: the Dex client of an object with a check asks for them.
  sign_in "${U1}" "${J1}"
  access_expect "${J1}" denied "${IMMEDIATE}" "no permission"
  access_expect_app_redirect "${J1}" "no permission"
  access_expect_denied_page "${J1}" "no permission"
  access_rolebinding "${OTHER_NS}" e2e-authn-rp-user-configmaps-get role e2e-authn-rp-configmaps-get user "${U1_EMAIL}"
  access_expect_stays "${J1}" denied "${DENY_WAIT}" "the permission in ${OTHER_NS} only"
  access_rolebinding "${NS}" e2e-authn-rp-user-configmaps-get role e2e-authn-rp-configmaps-get user "${U1_EMAIL}"
  access_expect "${J1}" allowed "${DENY_WAIT}" "RoleBinding in the namespace of the object (deny kept ${ACCESS_DENY_TTL}s)"
  access_expect_app_ok "${J1}" "RoleBinding in the namespace of the object"
  access_expect_allowed_page "${J1}" "RoleBinding in the namespace of the object"
}

# A revoked permission denies once the kept allow expires; a granted one allows once the
# kept deny expires.
scenario_ttl() {
  access_expect "${J1}" allowed "${IMMEDIATE}" "before the revocation"
  access_delete_rolebindings "${NS}" e2e-authn-rp-user-configmaps-get
  access_expect "${J1}" denied "${ALLOW_WAIT}" "RoleBinding deleted (allow kept ${ACCESS_ALLOW_TTL}s)"
  access_rolebinding "${NS}" e2e-authn-rp-user-configmaps-get role e2e-authn-rp-configmaps-get user "${U1_EMAIL}"
  access_expect "${J1}" allowed "${DENY_WAIT}" "RoleBinding created again (deny kept ${ACCESS_DENY_TTL}s)"
  access_delete_rolebindings "${NS}" e2e-authn-rp-user-configmaps-get
  access_delete_rolebindings "${OTHER_NS}" e2e-authn-rp-user-configmaps-get
}

# The name and the subresource of the permission.
scenario_name_subresource() {
  access_rolebinding "${NS}" e2e-authn-rp-user-configmaps-other-name role e2e-authn-rp-configmaps-get-other-name user "${U1_EMAIL}"
  apply '{"requiredPermission":{"resource":"configmaps","verb":"get","name":"e2e-authn-rp-target"}}'
  access_expect "${J1}" denied "${IMMEDIATE}" "the right on another name only"
  access_rolebinding "${NS}" e2e-authn-rp-user-configmaps-get role e2e-authn-rp-configmaps-get user "${U1_EMAIL}"
  access_expect "${J1}" allowed "${DENY_WAIT}" "the right without resourceNames"
  access_delete_rolebindings "${NS}" e2e-authn-rp-user-configmaps-other-name e2e-authn-rp-user-configmaps-get

  access_rolebinding "${NS}" e2e-authn-rp-user-pods-get role e2e-authn-rp-pods-get user "${U1_EMAIL}"
  apply '{"requiredPermission":{"resource":"pods","verb":"get","subresource":"log"}}'
  access_expect "${J1}" denied "${IMMEDIATE}" "the right on pods, not on pods/log"
  access_rolebinding "${NS}" e2e-authn-rp-user-pods-log-get role e2e-authn-rp-pods-log-get user "${U1_EMAIL}"
  access_expect "${J1}" allowed "${DENY_WAIT}" "control, the right on pods/log"
  access_delete_rolebindings "${NS}" e2e-authn-rp-user-pods-get e2e-authn-rp-user-pods-log-get
}

# A ClusterRoleBinding grants the permission in the namespace of the object.
scenario_cluster_role_binding() {
  local manifest
  apply '{"requiredPermission":{"resource":"configmaps","verb":"watch"}}'
  access_expect "${J1}" denied "${IMMEDIATE}" "control, no ClusterRoleBinding"
  manifest="$(kubectl create clusterrolebinding e2e-authn-rp-user-configmaps-watch --clusterrole=e2e-authn-rp-configmaps-watch \
    --user="${U1_EMAIL}" --dry-run=client -o yaml)"
  [[ -n "${manifest}" ]] || die "kubectl rendered no ClusterRoleBinding"
  kubectl apply -f - <<<"${manifest}" >/dev/null
  access_expect "${J1}" allowed "${DENY_WAIT}" "ClusterRoleBinding"
  kubectl delete clusterrolebinding e2e-authn-rp-user-configmaps-watch --ignore-not-found >/dev/null
}

# The permission of a group the user is in but the object does not allow lets
# the user in; the application sees only the allowed group. A user in that group only is refused by Dex.
scenario_groups() {
  local groups
  apply '{"requiredPermission":{"resource":"configmaps","verb":"list"}}'
  sign_in "${U1}" "${JG}"
  access_expect "${JG}" denied "${IMMEDIATE}" "control, no binding of ${G_GRANTED}"
  access_rolebinding "${NS}" e2e-authn-rp-granted-configmaps-list role e2e-authn-rp-configmaps-list group "${G_GRANTED}"
  access_expect "${JG}" allowed "${DENY_WAIT}" "the permission of ${G_GRANTED}, which is not in allowedGroups"
  # The headers of the last allowed /auth are what ingress-nginx could pass on to the application.
  # Patch 003 of the image removes X-Auth-Request-Groups for every object; the ID token below is what
  # the application can read the groups from.
  [[ -z "$(access_header "${ACC_HEADERS}" X-Auth-Request-Groups)" ]] \
    || die "/auth must not answer with X-Auth-Request-Groups"
  access_expect_app_ok "${JG}" "the permission of a group outside allowedGroups"
  groups="$(token_groups "${JG}")"
  [[ "${groups}" == "[\"${G_ALLOWED}\"]" ]] \
    || die "the ID token in Authorization must carry only the allowed group ${G_ALLOWED}, it carries ${groups}"
  log "/auth answers without X-Auth-Request-Groups; the ID token in Authorization has groups ${groups} and no deckhouse_groups"

  access_expect_refused_by_dex "${U3}" "a user in ${G_GRANTED} only, which has the permission"
  access_delete_rolebindings "${NS}" e2e-authn-rp-granted-configmaps-list
}

# A permission granted to system:authenticated lets in every user who signed in.
scenario_system_authenticated() {
  apply '{"requiredPermission":{"resource":"configmaps","verb":"list"}}'
  sign_in "${U2}" "${J2}"
  access_expect "${J2}" denied "${IMMEDIATE}" "control, ${U2} has no binding"
  access_rolebinding "${NS}" e2e-authn-rp-authenticated-configmaps-list role e2e-authn-rp-configmaps-list group system:authenticated
  access_expect "${J2}" allowed "${DENY_WAIT}" "the permission of system:authenticated"
  access_delete_rolebindings "${NS}" e2e-authn-rp-authenticated-configmaps-list
}

# allowedEmails and requiredPermission apply together.
scenario_allowed_emails() {
  access_rolebinding "${NS}" e2e-authn-rp-member-services-get role e2e-authn-rp-services-get user "${U2_EMAIL}"
  apply "{\"allowedEmails\":[\"${U1_EMAIL}\"],\"requiredPermission\":{\"resource\":\"services\",\"verb\":\"get\"}}"
  access_expect "${JG}" denied "${IMMEDIATE}" "${U1} is in allowedEmails and has no permission"
  access_expect_refused_by_dex "${U2}" "${U2} has the permission and is not in allowedEmails"
  access_delete_rolebindings "${NS}" e2e-authn-rp-member-services-get
}

# requiredAccess with the API of permission-browser; without it the object is not served
# (namespace_access_unavailable).
scenario_namespace_access() {
  local api
  api="$(access_namespace_api)"
  [[ -n "${api}" ]] || die "cannot tell whether the cluster serves the NamespaceAccessReview API"
  if [[ "${api}" == "absent" ]]; then
    log "BRANCH: the cluster does not serve namespaceaccessreviews.authorization.deckhouse.io: requiredAccess must leave the object unserved"
    namespace_access_unavailable
    return
  fi
  log "BRANCH: the cluster serves namespaceaccessreviews.authorization.deckhouse.io: requiredAccess is checked"

  apply '{"requiredAccess":{"scope":"Namespace"}}'
  access_expect "${JG}" denied "${IMMEDIATE}" "${U1} has no access to ${NS}"
  access_rolebinding "${NS}" e2e-authn-rp-authenticated-configmaps-list role e2e-authn-rp-configmaps-list group system:authenticated
  access_expect_stays "${JG}" denied "${DENY_WAIT}" "access to ${NS} only through system:authenticated"
  access_rolebinding "${NS}" e2e-authn-rp-user-configmaps-get role e2e-authn-rp-configmaps-get user "${U1_EMAIL}"
  access_expect "${JG}" allowed "${DENY_WAIT}" "RoleBinding of ${U1} in ${NS}"

  # U2 gets the permission through system:authenticated and has no access to the namespace of its own.
  access_rolebinding "${NS}" e2e-authn-rp-authenticated-services-get role e2e-authn-rp-services-get group system:authenticated
  apply '{"requiredAccess":{"scope":"Namespace"},"requiredPermission":{"resource":"services","verb":"get"}}'
  # allowedEmails of the previous scenario may have ended the session of U2.
  sign_in "${U2}" "${J2}"
  access_expect "${J2}" denied "${IMMEDIATE}" "${U2} has the permission and no access to ${NS}"
  access_expect_stays "${J2}" denied "${DENY_WAIT}" "a kept deny of the permission expired, the namespace still denies"
  access_rolebinding "${NS}" e2e-authn-rp-member-configmaps-get role e2e-authn-rp-configmaps-get user "${U2_EMAIL}"
  access_expect "${J2}" allowed "${DENY_WAIT}" "control, ${U2} has both"
  access_delete_rolebindings "${NS}" e2e-authn-rp-authenticated-configmaps-list e2e-authn-rp-user-configmaps-get \
    e2e-authn-rp-authenticated-services-get e2e-authn-rp-member-configmaps-get
}

# Without the API the object gets Served=False NamespaceAccessUnavailable. It keeps its record, with
# its secrets, its Service and its routes, and the record checks the namespace access, which the
# instance cannot check without the API: nobody gets through it.
namespace_access_unavailable() {
  local auth_ip code deadline
  access_apply_da "$(spec '{"requiredAccess":{"scope":"Namespace"}}')"
  access_wait_served False NamespaceAccessUnavailable
  auth_ip="$(kubectl -n d8-user-authn get service dex-authenticator -o jsonpath='{.spec.clusterIP}')"
  [[ -n "${auth_ip}" ]] || die "Service d8-user-authn/dex-authenticator has no ClusterIP"
  [[ "${auth_ip}" == *:* ]] && auth_ip="[${auth_ip}]"
  # An auth subrequest for the host without a session, the way ingress-nginx sends it.
  code="$(curl -sk --max-time 10 -o /dev/null -w '%{http_code}' -H "X-Original-URL: https://${ACC_HOST}/" \
    "https://${auth_ip}/dex-authenticator/auth" || true)"
  [[ "${code}" == 4* ]] || die "R9: the /auth of the instance for ${ACC_HOST} answered ${code}"
  log "R9: the instance answers ${code} for ${ACC_HOST}"
  # The application must never answer 200 to the signed-in user.
  deadline=$(( $(date +%s) + 30 ))
  while (( $(date +%s) < deadline )); do
    access_app "${JG}" /hostname
    [[ "${ACC_APP_CODE}" != 2* ]] || die "R9: the application answered ${ACC_APP_CODE} to a signed-in user without the API"
    sleep 3
  done
  log "R9: the application refuses the signed-in user (last answer ${ACC_APP_CODE})"
}

# ---- requiredAccess with the namespaces and the projects ----------------------------------------------
#
# The scenarios below need the NamespaceAccessReview API of permission-browser; the ones with projects
# also need multitenancy-manager (Project, ProjectNamespace, ProjectRoleBinding). They log SKIP and
# succeed where the cluster does not offer that, the way namespace-access logs its branch.
#
# The projects are e2e-authn-rp-pa and e2e-authn-rp-pb, each with the additional namespace
# <project>-extra, so each has two namespaces. U1 and U2 are both in allowedGroups.
RA_NS_A="e2e-authn-rp-a"
RA_NS_B="e2e-authn-rp-b"
RA_NS_MISSING="e2e-authn-rp-missing"
PRJ_A="e2e-authn-rp-pa"
PRJ_B="e2e-authn-rp-pb"
PRJ_X="extra"
PRB_NAME="e2e-authn-rp-prb"

# mtm_ready succeeds when multitenancy-manager is enabled and serves Project.
mtm_ready() {
  local phase
  phase="$(kubectl get module multitenancy-manager -o jsonpath='{.status.phase}' 2>/dev/null || true)"
  [[ "${phase}" == "Ready" ]] && kubectl get crd projects.deckhouse.io >/dev/null 2>&1
}

# namespace_api_present logs the SKIP and fails when the cluster has no NamespaceAccessReview API.
namespace_api_present() {
  local api
  api="$(access_namespace_api)"
  [[ -n "${api}" ]] || die "cannot tell whether the cluster serves the NamespaceAccessReview API"
  if [[ "${api}" == "absent" ]]; then
    log "SKIP: the cluster does not serve namespaceaccessreviews.authorization.deckhouse.io, requiredAccess with namespaces and projects is not checked here"
    return 1
  fi
}

# projects_usable logs the SKIP and fails unless the projects of the case can be used.
projects_usable() {
  if ! mtm_ready; then
    log "SKIP: the module multitenancy-manager is not enabled, the project scenarios do not run"
    return 1
  fi
  namespace_api_present || return 1
  if [[ -s "${ACC_DIR}/projects-skipped" ]]; then
    log "SKIP: $(cat "${ACC_DIR}/projects-skipped")"
    return 1
  fi
}

# grant_access <NAMESPACE> <BINDING_SUFFIX> <EMAIL> gives the user a Role in the namespace through a
# RoleBinding of the user, which is the access to the namespace for permission-browser.
grant_access() {
  kubectl -n "$1" create role e2e-authn-rp-access --verb=get --resource=configmaps --dry-run=client -o yaml \
    | kubectl apply -f - >/dev/null
  access_rolebinding "$1" "e2e-authn-rp-access-$2" role e2e-authn-rp-access user "$3"
}

# wait_checked_namespaces <JSON_ARRAY> <exact|contains> waits until status.requiredAccess.namespaces of
# the DexAuthenticator (NS, ACC_DA) is the array, or has all of its items.
wait_checked_namespaces() {
  local want="$1" mode="$2"
  checked_namespaces_ok() {
    kubectl -n "${NS}" get dexauthenticators.deckhouse.io "${ACC_DA}" -o json \
      | jq -e --argjson want "${want}" --arg mode "${mode}" '
          ((.status.requiredAccess.namespaces // []) | map(if type == "object" then .name else . end) | sort) as $got
          | if $mode == "exact" then $got == ($want | sort)
            else $want | all(.[]; . as $w | $got | index($w) != null) end'
  }
  wait_for 180 "status.requiredAccess.namespaces of ${NS}/${ACC_DA} ${mode} ${want}" checked_namespaces_ok
}

# wait_prb_fanned <NAMESPACE...> waits until the RoleBinding of the ProjectRoleBinding exists in every
# namespace of the list.
wait_prb_fanned() {
  local ns
  for ns in "$@"; do
    prb_rolebinding_exists() { kubectl -n "${ns}" get rolebindings.rbac.authorization.k8s.io "d8:prb:${PRB_NAME}" >/dev/null 2>&1; }
    wait_for 180 "RoleBinding d8:prb:${PRB_NAME} in ${ns}" prb_rolebinding_exists
  done
}

# apply_prb <PROJECT> <EMAIL> grants d8:project:viewer to the user in every namespace of the project.
apply_prb() {
  kubectl apply -f - >/dev/null <<MANIFEST
apiVersion: deckhouse.io/v1alpha3
kind: ProjectRoleBinding
metadata:
  name: ${PRB_NAME}
  namespace: $1
spec:
  subjects:
    - kind: User
      name: $2
  roleRef:
    kind: ClusterRole
    name: d8:project:viewer
MANIFEST
  log "ProjectRoleBinding $1/${PRB_NAME}: d8:project:viewer for user $2"
}

# delete_prb <PROJECT> removes the ProjectRoleBinding and waits until its RoleBindings are gone.
delete_prb() {
  local ns
  kubectl -n "$1" delete projectrolebindings.deckhouse.io "${PRB_NAME}" --ignore-not-found >/dev/null
  for ns in "$1" "$1-${PRJ_X}"; do
    prb_rolebinding_gone() { ! kubectl -n "${ns}" get rolebindings.rbac.authorization.k8s.io "d8:prb:${PRB_NAME}" >/dev/null 2>&1; }
    wait_for 180 "RoleBinding d8:prb:${PRB_NAME} gone from ${ns}" prb_rolebinding_gone
  done
}

# Two projects with two namespaces each, for the scenarios that follow. Where ProjectNamespace cannot be
# created (the editions without it), the scenarios that need it are skipped, with the reason.
scenario_projects_create() {
  local p out
  projects_usable || return 0
  for p in "${PRJ_A}" "${PRJ_B}"; do
    kubectl apply -f - >/dev/null <<MANIFEST
apiVersion: deckhouse.io/v1alpha3
kind: Project
metadata:
  name: ${p}
spec:
  description: A project of the requiredAccess scenarios of user-authn e2e.
  projectTemplateName: simple
MANIFEST
    kubectl wait --for=jsonpath='{.status.state}'=Deployed "projects.deckhouse.io/${p}" --timeout=300s
    if ! out="$(kubectl apply -f - 2>&1 <<MANIFEST
apiVersion: deckhouse.io/v1alpha3
kind: ProjectNamespace
metadata:
  name: ${PRJ_X}
  namespace: ${p}
spec:
  name: ${PRJ_X}
MANIFEST
    )"; then
      printf '%s' "ProjectNamespace cannot be created in this cluster (${out:0:200}), the project scenarios do not run" > "${ACC_DIR}/projects-skipped"
      log "SKIP: $(cat "${ACC_DIR}/projects-skipped")"
      return 0
    fi
    kubectl -n "${p}" wait --for=jsonpath='{.status.namespace}'="${p}-${PRJ_X}" "projectnamespaces.deckhouse.io/${PRJ_X}" --timeout=300s
    project_has_both() {
      kubectl get projects.deckhouse.io "${p}" -o json \
        | jq -e --arg a "${p}" --arg b "${p}-${PRJ_X}" '[.status.namespaces[]?.name] | (index($a) != null) and (index($b) != null)'
    }
    wait_for 180 "Project ${p} lists ${p} and ${p}-${PRJ_X}" project_has_both
  done
  log "Projects ${PRJ_A} and ${PRJ_B} have two namespaces each"
}

# The Projects are deleted (the chainsaw cleanup runs delete-namespace.sh for the main namespaces first);
# the extra namespaces go with their Projects, and the case waits for it.
scenario_projects_cleanup() {
  local ns deadline
  kubectl delete projects.deckhouse.io "${PRJ_A}" "${PRJ_B}" --ignore-not-found --wait=false >/dev/null 2>&1 || true
  deadline=$(( $(date +%s) + 300 ))
  for ns in "${PRJ_A}-${PRJ_X}" "${PRJ_B}-${PRJ_X}"; do
    while kubectl get namespace "${ns}" >/dev/null 2>&1; do
      (( $(date +%s) < deadline )) || die "namespace ${ns} is still there after its Project was deleted"
      sleep 3
    done
  done
}

# scope Project: access to ALL namespaces of the project of the namespace of the object. The
# DexAuthenticator lives in the main namespace of project A; a RoleBinding in one of the two namespaces
# is not enough, a ProjectRoleBinding of the project is.
scenario_required_access_project() {
  projects_usable || return 0
  local ja1 ja2 da="e2e-authn-rp-pa"
  NS="${PRJ_A}"
  ACC_DA="${da}"
  ACC_HOST="$(public_domain "${da}")"
  ja1="${ACC_DIR}/pa.${U1}.jar"
  ja2="${ACC_DIR}/pa.${U2}.jar"
  log "BRANCH: multitenancy-manager and the NamespaceAccessReview API are present: scope Project in ${NS}, namespaces ${PRJ_A} and ${PRJ_A}-${PRJ_X}"

  kubectl -n "${NS}" apply -f manifests/app.yaml >/dev/null
  kubectl -n "${NS}" rollout status deployment/e2e-authn-rp-app --timeout=5m
  access_apply_ingress e2e-authn-rp-app http
  apply '{"requiredAccess":{"scope":"Project"}}'
  wait_checked_namespaces "[\"${PRJ_A}\",\"${PRJ_A}-${PRJ_X}\"]" exact
  kubectl -n "${NS}" get dexauthenticators.deckhouse.io "${da}" -o json \
    | jq -e '(.status.requiredAccess.unresolved // []) | length == 0' >/dev/null \
    || die "scope Project must leave nothing unresolved: $(kubectl -n "${NS}" get dexauthenticators.deckhouse.io "${da}" -o jsonpath='{.status.requiredAccess}')"

  sign_in "${U1}" "${ja1}"
  access_expect "${ja1}" denied "${IMMEDIATE}" "scope Project, ${U1} has no access to the project"
  access_expect_app_redirect "${ja1}" "scope Project, no access"
  grant_access "${PRJ_A}" user1 "${U1_EMAIL}"
  access_expect_stays "${ja1}" denied "${DENY_WAIT}" "${U1} has access to ${PRJ_A} only, not to ${PRJ_A}-${PRJ_X}"

  apply_prb "${PRJ_A}" "${U2_EMAIL}"
  wait_prb_fanned "${PRJ_A}" "${PRJ_A}-${PRJ_X}"
  sign_in "${U2}" "${ja2}"
  access_expect "${ja2}" allowed "${DENY_WAIT}" "${U2} has the access to the project through a ProjectRoleBinding"
  access_expect_app_ok "${ja2}" "scope Project, ProjectRoleBinding"

  # Control: the access to the second namespace completes U1, so the deny above was about that namespace.
  grant_access "${PRJ_A}-${PRJ_X}" user1 "${U1_EMAIL}"
  access_expect "${ja1}" allowed "${DENY_WAIT}" "${U1} has the access to both namespaces of the project"

  delete_prb "${PRJ_A}"
  access_delete_rolebindings "${PRJ_A}" e2e-authn-rp-access-user1
  access_delete_rolebindings "${PRJ_A}-${PRJ_X}" e2e-authn-rp-access-user1
}

# scope Namespaces: access to at least one of the listed namespaces; a namespace that does not exist is
# reported in status.requiredAccess.unresolved and gives no access to anybody.
scenario_required_access_namespaces() {
  namespace_api_present || return 0
  bash "${E2E_LIB_DIR}/create-namespace.sh" "${RA_NS_A}"
  bash "${E2E_LIB_DIR}/create-namespace.sh" "${RA_NS_B}"
  log "BRANCH: the cluster serves namespaceaccessreviews.authorization.deckhouse.io: scope Namespaces with ${RA_NS_A}, ${RA_NS_B} and the missing ${RA_NS_MISSING}"

  apply "{\"requiredAccess\":{\"scope\":\"Namespaces\",\"namespaces\":[\"${RA_NS_A}\",\"${RA_NS_B}\",\"${RA_NS_MISSING}\"]}}"
  wait_checked_namespaces "[\"${RA_NS_A}\",\"${RA_NS_B}\"]" exact
  kubectl -n "${NS}" get dexauthenticators.deckhouse.io "${ACC_DA}" -o json \
    | jq -e --arg m "${RA_NS_MISSING}" '(.status.requiredAccess.unresolved // []) | tostring | contains($m)' >/dev/null \
    || die "status.requiredAccess.unresolved must contain ${RA_NS_MISSING}: $(kubectl -n "${NS}" get dexauthenticators.deckhouse.io "${ACC_DA}" -o jsonpath='{.status.requiredAccess}')"
  log "status.requiredAccess.unresolved names ${RA_NS_MISSING}"

  sign_in "${U1}" "${JG}"
  sign_in "${U2}" "${J2}"
  access_expect "${JG}" denied "${IMMEDIATE}" "${U1} has access to none of the namespaces"
  access_expect "${J2}" denied "${IMMEDIATE}" "${U2} has access to none of the namespaces"
  grant_access "${RA_NS_B}" user1 "${U1_EMAIL}"
  access_expect "${JG}" allowed "${DENY_WAIT}" "${U1} has access to ${RA_NS_B} only: one namespace of the list is enough"
  access_expect_app_ok "${JG}" "scope Namespaces, access to one namespace"
  access_expect "${J2}" denied "${IMMEDIATE}" "${U2} still has access to none of the namespaces"
  grant_access "${RA_NS_A}" user2 "${U2_EMAIL}"
  access_expect "${J2}" allowed "${DENY_WAIT}" "${U2} has access to ${RA_NS_A} only"
}

# scope Projects: access to at least one of the listed projects, inside it to ALL its namespaces.
scenario_required_access_projects() {
  projects_usable || return 0
  log "BRANCH: multitenancy-manager and the NamespaceAccessReview API are present: scope Projects with ${PRJ_A} and ${PRJ_B}"
  apply "{\"requiredAccess\":{\"scope\":\"Projects\",\"projects\":[\"${PRJ_A}\",\"${PRJ_B}\"]}}"
  wait_checked_namespaces "[\"${PRJ_A}\",\"${PRJ_A}-${PRJ_X}\",\"${PRJ_B}\",\"${PRJ_B}-${PRJ_X}\"]" contains

  sign_in "${U1}" "${JG}"
  sign_in "${U2}" "${J2}"
  access_expect "${JG}" denied "${IMMEDIATE}" "${U1} has no access to any project"
  grant_access "${PRJ_A}" user1 "${U1_EMAIL}"
  access_expect_stays "${JG}" denied "${DENY_WAIT}" "${U1} has access to one namespace of ${PRJ_A} and nothing in ${PRJ_B}"

  apply_prb "${PRJ_B}" "${U2_EMAIL}"
  wait_prb_fanned "${PRJ_B}" "${PRJ_B}-${PRJ_X}"
  access_expect "${J2}" allowed "${DENY_WAIT}" "${U2} has access to all namespaces of ${PRJ_B}: one project of the list is enough"
  access_expect_app_ok "${J2}" "scope Projects, ProjectRoleBinding of ${PRJ_B}"
  access_expect_stays "${JG}" denied 10 "${U1} is still refused"

  delete_prb "${PRJ_B}"
  access_delete_rolebindings "${PRJ_A}" e2e-authn-rp-access-user1
}

# scope Project in a namespace outside a project is refused when the object is written. Server-side
# dry-run, so that nothing is created: default is a virtual project (or has no project label).
scenario_required_access_outside_project() {
  local out rc
  if ! mtm_ready; then
    log "SKIP: the module multitenancy-manager is not enabled, the write check of scope Project does not run"
    return 0
  fi
  manifest() {
    jq -n --argjson access "$1" '{
        apiVersion: "deckhouse.io/v1", kind: "DexAuthenticator",
        metadata: {name: "e2e-authn-rp-outside"},
        spec: {applicationDomain: "e2e-authn-rp-outside.example.com", applicationIngressClassName: "e2e-authn-unused",
               requiredAccess: $access}}'
  }
  rc=0
  out="$(manifest '{"scope":"Namespace"}' | kubectl -n default create --dry-run=server -f - 2>&1)" || rc=$?
  (( rc == 0 )) || die "control: scope Namespace in the namespace default must be accepted: ${out}"
  rc=0
  out="$(manifest '{"scope":"Project"}' | kubectl -n default create --dry-run=server -f - 2>&1)" || rc=$?
  (( rc != 0 )) && [[ "${out}" == *requiredAccess* ]] \
    || die "scope Project in the namespace default must be refused with a message about requiredAccess, got (${rc}): ${out}"
  log "${out}"
}

# Without the fields the object lets the user in as before, without any right.
scenario_without_fields_after() {
  apply
  kubectl -n "${NS}" get dexauthenticators.deckhouse.io e2e-authn-rp -o json \
    | jq -e '.spec.requiredPermission == null and .spec.requiredAccess == null' >/dev/null \
    || die "the fields must be gone from the spec"
  # The record may have been dropped in the previous scenario: a new session.
  sign_in "${U1}" "${J1}"
  access_expect "${J1}" allowed "${IMMEDIATE}" "the fields removed, no right of the user"
  access_expect_app_ok "${J1}" "the fields removed"
}

scenario_cleanup() {
  kubectl -n "${NS}" delete rolebindings.rbac.authorization.k8s.io --ignore-not-found \
    e2e-authn-rp-user-configmaps-get e2e-authn-rp-user-configmaps-other-name e2e-authn-rp-user-pods-get \
    e2e-authn-rp-user-pods-log-get e2e-authn-rp-granted-configmaps-list e2e-authn-rp-authenticated-configmaps-list \
    e2e-authn-rp-member-services-get e2e-authn-rp-authenticated-services-get e2e-authn-rp-member-configmaps-get || true
  kubectl delete clusterrolebinding e2e-authn-rp-user-configmaps-watch --ignore-not-found || true
  kubectl delete users.deckhouse.io "${U1}" "${U2}" "${U3}" --ignore-not-found || true
}

case "${1:-}" in
  users | groups-ready | cleanup | projects-cleanup) ;;
  *) init ;;
esac

case "${1:-}" in
  users) scenario_users ;;
  groups-ready) scenario_groups_ready ;;
  protect) scenario_protect ;;
  without-fields-before) scenario_without_fields_before ;;
  schema) scenario_schema ;;
  permission) scenario_permission ;;
  ttl) scenario_ttl ;;
  name-subresource) scenario_name_subresource ;;
  cluster-role-binding) scenario_cluster_role_binding ;;
  groups) scenario_groups ;;
  system-authenticated) scenario_system_authenticated ;;
  allowed-emails) scenario_allowed_emails ;;
  namespace-access) scenario_namespace_access ;;
  projects-create) scenario_projects_create ;;
  required-access-namespaces) scenario_required_access_namespaces ;;
  required-access-project) scenario_required_access_project ;;
  required-access-projects) scenario_required_access_projects ;;
  required-access-outside-project) scenario_required_access_outside_project ;;
  projects-cleanup) scenario_projects_cleanup ;;
  without-fields-after) scenario_without_fields_after ;;
  cleanup) scenario_cleanup ;;
  *) die "unknown scenario '${1:-}'" ;;
esac
