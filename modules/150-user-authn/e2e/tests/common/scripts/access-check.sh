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

# Helpers of the cases that check requiredPermission and requiredAccess of a DexAuthenticator
# through ingress-nginx, the way a browser meets them. Source the file after lib.sh:
#
#   source ../../tests/common/scripts/lib.sh
#   source ../../tests/common/scripts/access-check.sh
#   access_init <TEST_NAME> <DEXAUTHENTICATOR_NAME>
#
# The shared dex-authenticator keeps an allow for 60 seconds and a deny for 10 (patch 020 of its
# image, constants); an error is never kept. The waits of the cases are parameters, so that a run
# against an image with other constants needs no edit:
#   E2E_AUTHN_ALLOW_TTL       seconds an allow is kept (60);
#   E2E_AUTHN_DENY_TTL        seconds a deny is kept (10);
#   E2E_AUTHN_CACHE_MARGIN    seconds added to a TTL for the delivery of RBAC and the requests (30);
#   E2E_AUTHN_SERVED_TIMEOUT  seconds to wait for the Served condition of a generation (300).
#
# Requests go to a Ready ingress-nginx controller pod with --resolve, so the host of the application
# keeps its name and its cookies. /dex-authenticator/auth is requested through the Ingress of the
# DexAuthenticator, which ingress-nginx sends to the shared instance with the name of the Service of
# the object in Host (upstream-vhost): that is how the instance picks the client. The answer of /auth
# to the auth subrequest of an application never reaches a browser, so it is read here directly.
# The helpers never print a password, a cookie or a token.

ACCESS_ALLOW_TTL="${E2E_AUTHN_ALLOW_TTL:-60}"
ACCESS_DENY_TTL="${E2E_AUTHN_DENY_TTL:-10}"
ACCESS_MARGIN="${E2E_AUTHN_CACHE_MARGIN:-30}"
ACCESS_SERVED_TIMEOUT="${E2E_AUTHN_SERVED_TIMEOUT:-300}"
# The titles of the pages of images/dex-authenticator/templates/error.html.
ACCESS_PAGE_TITLE_DENIED_EN="No access to this application"
# The Russian title of the page, as UTF-8 bytes so the comparison also works in the C locale.
ACCESS_PAGE_TITLE_DENIED_RU=$'\xd0\x9d\xd0\xb5\xd1\x82 \xd0\xb4\xd0\xbe\xd1\x81\xd1\x82\xd1\x83\xd0\xbf\xd0\xb0 \xd0\xba \xd0\xbf\xd1\x80\xd0\xb8\xd0\xbb\xd0\xbe\xd0\xb6\xd0\xb5\xd0\xbd\xd0\xb8\xd1\x8e'
ACCESS_PAGE_TITLE_UNAVAILABLE_EN="Access check is temporarily unavailable"
# The Russian title of the page, as UTF-8 bytes so the comparison also works in the C locale.
ACCESS_PAGE_TITLE_UNAVAILABLE_RU=$'\xd0\x9f\xd1\x80\xd0\xbe\xd0\xb2\xd0\xb5\xd1\x80\xd0\xba\xd0\xb0 \xd0\xb4\xd0\xbe\xd1\x81\xd1\x82\xd1\x83\xd0\xbf\xd0\xb0 \xd0\xb2\xd1\x80\xd0\xb5\xd0\xbc\xd0\xb5\xd0\xbd\xd0\xbd\xd0\xbe \xd0\xbd\xd0\xb5\xd0\xb4\xd0\xbe\xd1\x81\xd1\x82\xd1\x83\xd0\xbf\xd0\xbd\xd0\xb0'

# access_init <TEST_NAME> <DEXAUTHENTICATOR_NAME> sets ACC_TEST, ACC_DA, ACC_DIR and ACC_HOST (the
# public domain of the application, kept in the state directory), and discovers Dex and the ingress
# controller. NS must be set.
access_init() {
  ACC_TEST="$1"
  ACC_DA="$2"
  : "${NS:?NS is required}"
  ACC_DIR="$(state_dir "${ACC_TEST}")"
  if [[ -s "${ACC_DIR}/app-host" ]]; then
    ACC_HOST="$(cat "${ACC_DIR}/app-host")"
  else
    ACC_HOST="$(public_domain "${ACC_DA}")"
    printf '%s' "${ACC_HOST}" > "${ACC_DIR}/app-host"
  fi
  ACC_BODY="${ACC_DIR}/body"
  ACC_HEADERS="${ACC_DIR}/headers"
  dex_discover
  ingress_discover
}

# access_apply_da <SPEC_JSON> applies the DexAuthenticator through v1 with applicationDomain,
# applicationIngressClassName and the keys of SPEC_JSON in spec. A client-side apply removes the keys
# an earlier apply set and this one does not, so a call states the whole spec the step needs.
access_apply_da() {
  local spec="$1"
  jq -n --arg name "${ACC_DA}" --arg host "${ACC_HOST}" --arg class "${ING_CLASS}" --argjson spec "${spec}" '{
      apiVersion: "deckhouse.io/v1",
      kind: "DexAuthenticator",
      metadata: {name: $name},
      spec: ({applicationDomain: $host, applicationIngressClassName: $class} + $spec)
    }' | kubectl -n "${NS}" apply -f - >/dev/null
  log "Applied DexAuthenticator ${ACC_DA} with $(jq -c . <<<"${spec}"), generation $(access_generation)"
}

access_generation() {
  kubectl -n "${NS}" get dexauthenticators.deckhouse.io "${ACC_DA}" -o jsonpath='{.metadata.generation}'
}

# access_wait_served <STATUS> [REASON] waits until the Served condition has the status (and the
# reason) for the present generation of the object. Right after a change of the spec the condition of
# the previous generation is still there, and the fields take effect only once every pod of the
# instance has loaded the record of the new generation.
access_wait_served() {
  local want="$1" reason="${2:-}" deadline obj
  deadline=$(( $(date +%s) + ACCESS_SERVED_TIMEOUT ))
  while :; do
    obj="$(kubectl -n "${NS}" get dexauthenticators.deckhouse.io "${ACC_DA}" -o json)"
    if jq -e --arg want "${want}" --arg reason "${reason}" '
        .metadata.generation as $gen
        | [(.status.conditions // [])[] | select(.type == "Served")] | first
        | . != null and .status == $want and .observedGeneration == $gen
          and ($reason == "" or .reason == $reason)' <<<"${obj}" >/dev/null; then
      log "DexAuthenticator ${ACC_DA}: Served=${want}${reason:+ (${reason})} for generation $(jq -r .metadata.generation <<<"${obj}")"
      return 0
    fi
    if (( $(date +%s) >= deadline )); then
      die "DexAuthenticator ${ACC_DA} did not get Served=${want}${reason:+ with reason ${reason}} for generation $(jq -r .metadata.generation <<<"${obj}") in ${ACCESS_SERVED_TIMEOUT}s; the condition: $(jq -c '[(.status.conditions // [])[] | select(.type == "Served")]' <<<"${obj}")"
    fi
    sleep 3
  done
}

# access_instance prints the instance that serves the object, from the message of its Served condition
# ("The <instance> instance serves the object.").
access_instance() {
  kubectl -n "${NS}" get dexauthenticators.deckhouse.io "${ACC_DA}" -o json \
    | jq -r '[(.status.conditions // [])[] | select(.type == "Served")] | first | .message // ""' \
    | sed -n 's/^The \(.*\) instance serves the object\.$/\1/p'
}

# access_apply_ingress <SERVICE> <PORT_NAME> creates the Ingress of the application with the auth
# annotations. Authorization is among the response headers, so that the application of a
# DexAuthenticator with sendAuthorizationHeader gets the ID token.
access_apply_ingress() {
  local service="$1" port="$2" auth_url
  auth_url="https://${ACC_DA}-dex-authenticator.${NS}.svc.$(cluster_domain)/dex-authenticator/auth"
  kubectl -n "${NS}" apply -f - >/dev/null <<MANIFEST
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: ${ACC_DA}
  annotations:
    nginx.ingress.kubernetes.io/auth-signin: https://\$host/dex-authenticator/sign_in
    nginx.ingress.kubernetes.io/auth-url: ${auth_url}
    nginx.ingress.kubernetes.io/auth-response-headers: X-Auth-Request-User,X-Auth-Request-Email,Authorization
spec:
  ingressClassName: ${ING_CLASS}
  rules:
    - host: ${ACC_HOST}
      http:
        paths:
          - path: /
            pathType: Prefix
            backend:
              service:
                name: ${service}
                port:
                  name: ${port}
MANIFEST
  log "Ingress ${ACC_DA}: host ${ACC_HOST}, auth-url ${auth_url}"
}

# access_curl <CURL_ARGS...> requests the host of the application through the ingress controller pod.
access_curl() {
  curl -sS -k --max-time 30 "${ING_CURL_ARGS[@]}" --resolve "${ACC_HOST}:443:${ING_IP}" "$@"
}

# access_header <HEADERS_FILE> <NAME> prints the value of a response header (the last one of the name).
access_header() {
  awk -v name="$(tr '[:upper:]' '[:lower:]' <<<"$2")" '
    { line = $0; sub(/\r$/, "", line); i = index(line, ":") }
    i > 0 && tolower(substr(line, 1, i - 1)) == name { v = substr(line, i + 1); sub(/^[ \t]+/, "", v); value = v }
    END { printf "%s", value }' "$1"
}

# access_title <BODY_FILE> prints the text of the <title> element of a page.
access_title() {
  tr -d '\r\n' < "$1" | sed -n 's:.*<title>\([^<]*\)</title>.*:\1:p'
}

# access_sign_in <USER_NAME> <JAR> signs the user in to the application the way a browser does: an
# anonymous request is redirected to the sign-in page, which redirects to Dex; the password form of the
# local connector is posted, and the callback sets the session cookie in JAR. The email of the user is
# <USER_NAME>@example.com. Returns 0 with a session and 2 when Dex refused the user with its page
# "Access denied" (an allow-list of the client). Any other failure is retried for 3 minutes, while Dex
# learns of a new user or the ingress controller loads a route, and then fails the case.
access_sign_in() {
  local user="$1" jar="$2" email password out sign_in_url dex_auth_url redirect_uri dex_jar deadline last="" rc
  email="${user}@example.com"
  password="$(user_password "${ACC_TEST}" "${user}")"
  deadline=$(( $(date +%s) + 180 ))
  while :; do
    rc=0
    access_sign_in_once || rc=$?
    case "${rc}" in
      0|2) return "${rc}" ;;
    esac
    (( $(date +%s) < deadline )) || die "user ${user} could not sign in to ${ACC_HOST}: ${last}"
    sleep 5
  done
}

# access_sign_in_once is one attempt of access_sign_in, with its local variables: 0 with a session,
# 2 for a refusal of Dex, 1 otherwise with the reason in `last`.
access_sign_in_once() {
  : > "${jar}"
  out="$(access_curl -b "${jar}" -c "${jar}" -o "${ACC_BODY}" -w '%{http_code} %{redirect_url}' "https://${ACC_HOST}/hostname" || true)"
  if [[ "${out%% *}" != "302" || "${out#* }" != *"/dex-authenticator/sign_in"* ]]; then
    last="an anonymous request must be redirected to /dex-authenticator/sign_in, got '${out%%\?*}'"
    return 1
  fi
  sign_in_url="${out#* }"
  out="$(access_curl -b "${jar}" -c "${jar}" -o "${ACC_BODY}" -w '%{http_code} %{redirect_url}' "${sign_in_url}" || true)"
  dex_auth_url="${out#* }"
  if [[ "${out%% *}" != "302" || "${dex_auth_url}" != "${DEX_ISSUER}/auth?"* ]]; then
    last="sign_in must redirect to ${DEX_ISSUER}/auth, got '${out%%\?*}': $(html_text "${ACC_BODY}" | head -c 200)"
    return 1
  fi
  redirect_uri="$(query_param "${dex_auth_url}" redirect_uri || true)"
  dex_jar="${jar}.dex"
  : > "${dex_jar}"
  # The local connector is opened directly, which skips the choice of a connector.
  out="$(dex_curl -b "${dex_jar}" -c "${dex_jar}" -o "${ACC_BODY}" -w '%{http_code} %{redirect_url}' "${dex_auth_url/\/auth\?//auth/local?}" || true)"
  if [[ "${out#* }" != *"/auth/local/login"* ]]; then
    last="Dex did not open the login form: '${out%%\?*}': $(html_text "${ACC_BODY}" | head -c 200)"
    return 1
  fi
  out="$(dex_curl -b "${dex_jar}" -c "${dex_jar}" -o "${ACC_BODY}" -w '%{http_code} %{redirect_url}' \
    --data-urlencode "login=${email}" --data-urlencode "password@$(secret_file "${password}")" "${out#* }" || true)"
  AUTH_JAR="${dex_jar}" AUTH_BODY="${ACC_BODY}" AUTH_STATUS="${out%% *}" AUTH_LOCATION="${out#* }"
  dex_follow_steps || true
  # Patch 200 of Dex: a user outside an allow-list of the client gets HTTP 401 "Access denied".
  if [[ "${AUTH_STATUS}" == "401" ]] && grep -q "Access denied" "${ACC_BODY}"; then
    log "Dex refused ${user} for ${ACC_HOST}: HTTP 401 Access denied"
    return 2
  fi
  if [[ "${AUTH_STATUS}" != "303" || "${AUTH_LOCATION}" != "${redirect_uri}?"*"code="* ]]; then
    last="Dex must redirect to the callback with a code, got '${AUTH_STATUS} ${AUTH_LOCATION%%\?*}': $(html_text "${ACC_BODY}" | head -c 200)"
    return 1
  fi
  out="$(access_curl -b "${jar}" -c "${jar}" -o "${ACC_BODY}" -w '%{http_code} %{redirect_url}' "${AUTH_LOCATION}" || true)"
  if [[ "${out%% *}" != "302" ]]; then
    last="the callback must redirect back to the application, got '${out%%\?*}': $(html_text "${ACC_BODY}" | head -c 200)"
    return 1
  fi
  log "User ${user} signed in to ${ACC_HOST}"
  return 0
}

# access_expect_refused_by_dex <USER_NAME> <WHAT> requires Dex to refuse the sign-in of the user.
access_expect_refused_by_dex() {
  local rc=0
  access_sign_in "$1" "${ACC_DIR}/refused.jar" || rc=$?
  (( rc == 2 )) || die "$2: Dex must refuse the sign-in of $1 with HTTP 401 Access denied, the user signed in"
  log "$2: Dex refused the sign-in of $1"
}

# access_auth <JAR> requests /dex-authenticator/auth with the session of JAR and sets ACC_RESULT:
#   allowed      HTTP 200 or 202;
#   denied       HTTP 401 with X-Auth-Request-Result: Denied;
#   unavailable  HTTP 401 with X-Auth-Request-Result: Unavailable;
#   nosession    HTTP 401 without X-Auth-Request-Result;
#   code:<N>     any other answer (000 is a connection error or a timeout).
access_auth() {
  local jar="$1" code result
  : > "${ACC_HEADERS}"
  code="$(access_curl -b "${jar}" -c "${jar}" -D "${ACC_HEADERS}" -o "${ACC_BODY}" -w '%{http_code}' \
    "https://${ACC_HOST}/dex-authenticator/auth" || true)"
  code="${code:-000}"
  result="$(access_header "${ACC_HEADERS}" X-Auth-Request-Result)"
  case "${code}:${result}" in
    200:*|202:*) ACC_RESULT="allowed" ;;
    401:Denied) ACC_RESULT="denied" ;;
    401:Unavailable) ACC_RESULT="unavailable" ;;
    401:) ACC_RESULT="nosession" ;;
    *) ACC_RESULT="code:${code}${result:+/${result}}" ;;
  esac
}

# access_expect <JAR> <WANT> <WITHIN_SECONDS> <WHAT> waits until /auth answers WANT four times in a
# row, so that both replicas of the instance are likely asked; at the moment a kept decision expires two
# replicas may disagree for a second. The first answer of the final run must come within the limit. It
# logs how long the change took and leaves the seconds in ACC_ELAPSED.
access_expect() {
  local jar="$1" want="$2" within="$3" what="$4" start now deadline streak=0 first=0 seen=""
  start="$(date +%s)"
  deadline=$(( start + within ))
  while :; do
    access_auth "${jar}"
    now="$(date +%s)"
    if [[ "${ACC_RESULT}" == "${want}" ]]; then
      (( streak > 0 )) || first="${now}"
      streak=$(( streak + 1 ))
      (( streak < 4 )) || break
    else
      streak=0
      [[ " ${seen} " == *" ${ACC_RESULT} "* ]] || seen+=" ${ACC_RESULT}"
    fi
    if (( streak == 0 && now >= deadline )) || (( now >= deadline + 15 )); then
      die "${what}: /auth must answer ${want} within ${within}s, it also answered:${seen:- nothing else}"
    fi
    if (( streak > 0 )); then sleep 1; else sleep 2; fi
  done
  ACC_ELAPSED=$(( first - start ))
  (( ACC_ELAPSED <= within )) || die "${what}: /auth answered ${want} only after ${ACC_ELAPSED}s, the limit is ${within}s"
  log "${what}: /auth answers ${want} (after ${ACC_ELAPSED}s, limit ${within}s)"
}

# access_expect_stays <JAR> <WANT> <SECONDS> <WHAT> requires /auth to answer WANT for the whole period.
# Up to three answers 000, 502, 503 or 504 of the ingress controller are reported, not counted.
access_expect_stays() {
  local jar="$1" want="$2" seconds="$3" what="$4" deadline transient=0 n=0
  deadline=$(( $(date +%s) + seconds ))
  while (( $(date +%s) < deadline )); do
    access_auth "${jar}"
    n=$(( n + 1 ))
    if [[ "${ACC_RESULT}" != "${want}" ]]; then
      case "${ACC_RESULT}" in
        code:000|code:502*|code:503*|code:504*)
          transient=$(( transient + 1 ))
          (( transient <= 3 )) || die "${what}: the ingress controller answered ${ACC_RESULT} more than 3 times"
          echo "${what}: transient answer ${ACC_RESULT}, not counted"
          ;;
        *) die "${what}: /auth must keep answering ${want} for ${seconds}s, request ${n} got ${ACC_RESULT}" ;;
      esac
    fi
    sleep 2
  done
  log "${what}: /auth answered ${want} for ${seconds}s (${n} requests)"
}

# access_app <JAR> <PATH> requests the application through its Ingress and sets ACC_APP_CODE and
# ACC_APP_LOCATION; the body is in ACC_BODY.
access_app() {
  local out
  out="$(access_curl -b "$1" -c "$1" -o "${ACC_BODY}" -w '%{http_code} %{redirect_url}' "https://${ACC_HOST}$2" || true)"
  ACC_APP_CODE="${out%% *}"
  ACC_APP_LOCATION="${out#* }"
}

# access_expect_app_redirect <JAR> <WHAT> requires the application to send the browser to the sign-in
# page, which is what ingress-nginx does with a 401 of /auth.
access_expect_app_redirect() {
  access_app "$1" /hostname
  [[ "${ACC_APP_CODE}" == "302" && "${ACC_APP_LOCATION}" == *"/dex-authenticator/sign_in"* ]] \
    || die "$2: the application must redirect to /dex-authenticator/sign_in, got '${ACC_APP_CODE} ${ACC_APP_LOCATION%%\?*}'"
  log "$2: the application redirects to ${ACC_APP_LOCATION%%\?*}"
}

# access_expect_app_ok <JAR> <WHAT> requires the application to answer through the Ingress.
access_expect_app_ok() {
  access_app "$1" /hostname
  [[ "${ACC_APP_CODE}" == "200" ]] || die "$2: the application must answer HTTP 200, got '${ACC_APP_CODE} ${ACC_APP_LOCATION%%\?*}'"
  log "$2: the application answers HTTP 200"
}

# access_sign_in_page <JAR> <LANG> [FETCH_MODE] opens the sign-in page with the session of JAR the way
# a browser follows the redirect of ingress-nginx, back to /hostname of the application. The jar is only
# read: the page marks a redirect back with a cookie for 10 seconds, and a visit with that cookie gets
# the page 503 whatever the check answers. Sets ACC_PAGE_CODE, ACC_PAGE_LOCATION and ACC_PAGE_RD; the
# headers are in ACC_HEADERS and the page in ACC_BODY.
access_sign_in_page() {
  local jar="$1" lang="$2" mode="${3:-navigate}" out accept="text/html,application/xhtml+xml"
  ACC_PAGE_RD="https://${ACC_HOST}/hostname"
  [[ "${mode}" == "navigate" ]] || accept="application/json"
  : > "${ACC_HEADERS}"
  out="$(access_curl -b "${jar}" -D "${ACC_HEADERS}" -o "${ACC_BODY}" -w '%{http_code} %{redirect_url}' \
    -H "Sec-Fetch-Mode: ${mode}" -H "Accept: ${accept}" -H "Accept-Language: ${lang}" \
    "https://${ACC_HOST}/dex-authenticator/sign_in?rd=$(urlencode "${ACC_PAGE_RD}")" || true)"
  ACC_PAGE_CODE="${out%% *}"
  ACC_PAGE_LOCATION="${out#* }"
}

# access_expect_denied_page <JAR> <WHAT> requires the sign-in page of a user without the access to be
# the page 403 in English and in Russian.
access_expect_denied_page() {
  local jar="$1" what="$2" lang want title type
  for lang in en ru; do
    if [[ "${lang}" == "ru" ]]; then want="${ACCESS_PAGE_TITLE_DENIED_RU}"; else want="${ACCESS_PAGE_TITLE_DENIED_EN}"; fi
    access_sign_in_page "${jar}" "${lang}"
    type="$(access_header "${ACC_HEADERS}" Content-Type)"
    title="$(access_title "${ACC_BODY}")"
    [[ "${ACC_PAGE_CODE}" == "403" && "${type}" == text/html* && "${title}" == "${want}" ]] \
      || die "${what}: sign_in (${lang}) must answer 403 text/html '${want}', got '${ACC_PAGE_CODE}' '${type}' '${title}'"
  done
  log "${what}: sign_in answers 403 text/html '${ACCESS_PAGE_TITLE_DENIED_EN}' / '${ACCESS_PAGE_TITLE_DENIED_RU}'"
}

# access_expect_unavailable_page <JAR> <WHAT> requires the sign-in page of a check that could not be
# answered to be the page 503 that goes back to the application after 10 seconds, in English and in
# Russian, and a script to get 503 with Retry-After and no page.
access_expect_unavailable_page() {
  local jar="$1" what="$2" lang want title type retry
  for lang in en ru; do
    if [[ "${lang}" == "ru" ]]; then want="${ACCESS_PAGE_TITLE_UNAVAILABLE_RU}"; else want="${ACCESS_PAGE_TITLE_UNAVAILABLE_EN}"; fi
    access_sign_in_page "${jar}" "${lang}"
    type="$(access_header "${ACC_HEADERS}" Content-Type)"
    retry="$(access_header "${ACC_HEADERS}" Retry-After)"
    title="$(access_title "${ACC_BODY}")"
    [[ "${ACC_PAGE_CODE}" == "503" && "${type}" == text/html* && "${retry}" == "10" && "${title}" == "${want}" ]] \
      || die "${what}: sign_in (${lang}) must answer 503 text/html, Retry-After 10, '${want}', got '${ACC_PAGE_CODE}' '${type}' '${retry}' '${title}'"
    # html/template may escape the address in the attribute; the delay and the host are what count.
    grep -q "<meta http-equiv=\"refresh\" content=\"10; url=[^\"]*${ACC_HOST}" "${ACC_BODY}" \
      || die "${what}: the page 503 (${lang}) must go back to ${ACC_HOST} after 10 seconds: $(grep -o '<meta http-equiv="refresh"[^>]*>' "${ACC_BODY}" || echo 'no refresh')"
  done
  access_sign_in_page "${jar}" en cors
  retry="$(access_header "${ACC_HEADERS}" Retry-After)"
  [[ "${ACC_PAGE_CODE}" == "503" && "${retry}" == "10" ]] \
    || die "${what}: sign_in for a script must answer 503 with Retry-After 10, got '${ACC_PAGE_CODE}' '${retry}'"
  log "${what}: sign_in answers 503 text/html, Retry-After 10, refresh after 10s, '${ACCESS_PAGE_TITLE_UNAVAILABLE_EN}' / '${ACCESS_PAGE_TITLE_UNAVAILABLE_RU}'; a script gets 503"
}

# access_expect_allowed_page <JAR> <WHAT> requires the sign-in page of a user with the access to send
# the browser back to the checked address.
access_expect_allowed_page() {
  access_sign_in_page "$1" en
  [[ "${ACC_PAGE_CODE}" == "302" && "${ACC_PAGE_LOCATION}" == "${ACC_PAGE_RD}" ]] \
    || die "$2: sign_in must redirect back to ${ACC_PAGE_RD}, got '${ACC_PAGE_CODE} ${ACC_PAGE_LOCATION%%\?*}'"
  log "$2: sign_in redirects back to ${ACC_PAGE_RD}"
}

# access_rolebinding <NAMESPACE> <NAME> <role|clusterrole> <ROLE> <user|group> <SUBJECT> creates or
# updates a RoleBinding.
access_rolebinding() {
  local manifest
  manifest="$(kubectl -n "$1" create rolebinding "$2" "--$3=$4" "--$5=$6" --dry-run=client -o yaml)"
  [[ -n "${manifest}" ]] || die "kubectl rendered no RoleBinding $1/$2"
  kubectl apply -f - <<<"${manifest}" >/dev/null
  log "RoleBinding $1/$2: $3 $4 for $5 $6"
}

# access_delete_rolebindings <NAMESPACE> <NAME...>
access_delete_rolebindings() {
  local ns="$1"
  shift
  kubectl -n "${ns}" delete rolebindings.rbac.authorization.k8s.io "$@" --ignore-not-found >/dev/null
  log "Deleted RoleBindings in ${ns}: $*"
}

# access_namespace_api prints "present" when the cluster serves the NamespaceAccessReview API of
# permission-browser (user-authz, BE and EE with multitenancy) and "absent" when the group is not
# registered or has no such resource, as user-authn-controller decides it. Any other answer of the API
# server fails the case: an aggregated API that does not answer is neither.
access_namespace_api() {
  local out
  if out="$(kubectl get --raw /apis/authorization.deckhouse.io/v1alpha1 2>&1)"; then
    if jq -e '[.resources[]?.name] | index("namespaceaccessreviews") != null' <<<"${out}" >/dev/null; then
      echo present
    else
      echo absent
    fi
    return 0
  fi
  if [[ "${out}" == *"NotFound"* || "${out}" == *"the server could not find the requested resource"* ]]; then
    echo absent
    return 0
  fi
  die "the discovery of authorization.deckhouse.io/v1alpha1 failed: ${out:0:300}"
}
