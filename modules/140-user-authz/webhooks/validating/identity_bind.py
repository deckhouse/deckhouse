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


import json
import subprocess
import time
from urllib.parse import quote

_BIND_TIMEOUT_SECONDS = 5
_BIND_GROUP = "rbac.authorization.k8s.io"
_BIND_REVIEW_PATH = "/apis/authorization.k8s.io/v1/subjectaccessreviews"
# Keep the unbounded spellings in step with rules.Matcher.MatchesEverything.
_UNBOUNDED_PATTERNS = frozenset((".*", "^.*", ".*$", "^.*$", ".+", "^.+", ".+$", "^.+$"))
_MTM_CONTROLLER = "system:serviceaccount:d8-multitenancy-manager:multitenancy-manager"


def is_service_account(user_info) -> bool:
    info = assign._dict(user_info)
    sa = assign.sa_key(info.get("username"))
    if not sa:
        return False

    parts = sa.split(":")
    if len(parts) != 2 or not all(parts):
        return False

    groups = assign._list(info.get("groups"))
    return "system:serviceaccounts" in groups and f"system:serviceaccounts:{parts[0]}" in groups


def car_has_bind_scope(spec: dict) -> bool:
    selector = spec.get("namespaceSelector")
    if selector is not None:
        selector = assign._dict(selector)
        labels = assign._dict(selector.get("labelSelector"))
        return not selector.get("matchAny") and bool(labels.get("matchLabels") or labels.get("matchExpressions"))
    patterns = assign._list(spec.get("limitNamespaces"))
    return bool(patterns) and all(
        isinstance(pattern, str) and pattern and pattern not in _UNBOUNDED_PATTERNS for pattern in patterns
    )


def binding_roles(specs: List[dict], *, namespaced: bool) -> List[str]:
    """The role references produced by the user-authz controller's desired.Bindings."""
    roles = set()
    for spec in specs:
        level = spec.get("accessLevel")
        if level:
            base = assign.basic_role_for_level(level)
            if not base or (namespaced and level not in assign.BASIC_INCLUDES[assign.AR_ACCESS_LEVEL_CAP]):
                raise ValueError("invalid accessLevel")
            roles.add(base)
            if level != "SuperAdmin":
                roles.add(base + ":custom")
        if spec.get("portForwarding") is True:
            roles.add("user-authz:port-forward")
        if spec.get("allowScale") is True:
            roles.add("user-authz:scale")
        for ref in assign._list(spec.get("additionalRoles")):
            ref = assign._dict(ref)
            name = ref.get("name")
            if (namespaced or not isinstance(name, str) or not name or name in (".", "..")
                    or any(char in name for char in "/%")
                    or ref.get("kind") not in (None, "", "ClusterRole")
                    or ref.get("apiGroup") not in (None, "", _BIND_GROUP)):
                raise ValueError("invalid additionalRoles reference")
            roles.add(name)
    return sorted(roles)


def _api_json(args: List[str], deadline: float, body: Optional[dict] = None) -> dict:
    timeout = deadline - time.monotonic()
    if timeout <= 0:
        raise TimeoutError("role assignment check exceeded its deadline")
    # Use the same in-cluster kubectl transport as the heritage webhook. In this image Python
    # has no SSL module, and a kubectl client-config flag would disable in-cluster credentials.
    completed = subprocess.run(
        ["kubectl", *args], input=json.dumps(body) if body is not None else None,
        capture_output=True, text=True, timeout=timeout, check=True,
    )
    decoded = json.loads(completed.stdout)
    if not isinstance(decoded, dict):
        raise ValueError("invalid API server response")
    return decoded


def _stored_car_spec(req, deadline: float) -> dict:
    # v1alpha1 drops namespaceSelector. Check the stored v1 view of the same version
    # before using bind to authorize changing or deleting the previous grant.
    old = assign._dict(req.oldObject)
    meta = assign._dict(old.get("metadata"))
    name = meta.get("name")
    rv = meta.get("resourceVersion")
    if not isinstance(name, str) or not name or not isinstance(rv, str) or not rv:
        raise ValueError("missing stored rule version")
    path = "/apis/deckhouse.io/v1/clusterauthorizationrules/" + quote(name, safe="")
    stored = _api_json(["get", "--raw", path], deadline)
    if (stored.get("kind") != "ClusterAuthorizationRule"
            or assign._dict(stored.get("metadata")).get("resourceVersion") != rv):
        raise ValueError("the stored rule changed")
    return _spec(stored)


def _check_role_bind(user: dict, role: str, namespace: str, deadline: float) -> bool:
    review = {
        "apiVersion": "authorization.k8s.io/v1",
        "kind": "SubjectAccessReview",
        "spec": {
            "user": user["username"],
            "groups": user.get("groups") or [],
            "uid": user.get("uid") or "",
            "extra": user.get("extra") or {},
            "resourceAttributes": {
                "group": _BIND_GROUP,
                "version": "*",
                "resource": "clusterroles",
                "name": role,
                "namespace": namespace,
                "verb": "bind",
            },
        },
    }
    result = _api_json(["create", "--raw", _BIND_REVIEW_PATH, "-f", "-"], deadline, review)
    status = assign._dict(result.get("status"))
    if status.get("evaluationError") or "allowed" not in status:
        raise ValueError("the API server did not determine bind authorization")
    return status["allowed"] is True and not status.get("denied")


def validate_bind(req, specs: List[dict], namespace: str, catalog: dict, deadline: float) -> Optional[str]:
    user = assign._dict(req.userInfo)
    scope = f'namespace "{namespace}"' if namespace else "cluster scope"
    try:
        roles = binding_roles(specs, namespaced=bool(namespace))
    except ValueError:
        return "Cannot determine the ClusterRoles granted by the authorization rule"

    for role in roles:
        if role not in catalog:
            return f'Cannot verify bind on ClusterRole "{role}" in {scope}: role not found'
        try:
            if not _check_role_bind(user, role, namespace, deadline):
                return f'ServiceAccount cannot bind ClusterRole "{role}" in {scope}'
        except (OSError, ValueError, subprocess.SubprocessError):
            return f'Cannot verify bind on ClusterRole "{role}" in {scope}'
    if roles:
        print(json.dumps({
            "msg": "Authorization rule assignment allowed by bind",
            "admissionUID": req.uid,
            "user": user["username"],
            "resource": req.kind.kind,
            "operation": req.operation,
            "namespace": namespace,
            "clusterRoles": roles,
            "dryRun": req.dryRun is True,
        }))
    return None
