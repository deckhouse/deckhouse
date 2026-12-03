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

# The operator template imports these as well; they make the file importable by the tests.
from typing import Optional
from dotmap import DotMap


# Anti-escalation guard for namespaced Role and ClusterRole objects (RBAC v2).
#
# A namespace administrator holds the d8:namespace:admin role, which aggregates the
# d8:namespace-capability:kubernetes:manage_security capability (CRUD on namespaced
# `roles`/`rolebindings` but NOT `escalate`/`bind`/`*`). Native
# Kubernetes RBAC already prevents creating a (Cluster)Role with permissions the requester does not
# already hold (no `escalate` verb is granted anywhere in the RBAC v2 templates), so the primary
# escalation path is closed by the API server itself.
#
# This webhook is a precise defense-in-depth layer: it forbids non-privileged users from authoring a
# Role/ClusterRole whose rules grant mutating access to the Deckhouse project-management API
# resources (group deckhouse.io: projects, projecttemplates, projectrolebindings,
# clusterprojectrolebindings, and projectnamespaces). Those rights must be conferred only
# by the built-in d8:project:* roles and their capabilities (created by Deckhouse / the aggregation
# controller, which are excluded via matchConditions). Ordinary namespaced RBAC (configmaps,
# secrets, the user's own workloads) is untouched.
#
# The webhook judges what a rule names, not what it ends up granting. A rule with a bare * in apiGroups
# and resources names no project-management resource and passes, although a Role */*/* in a namespace
# grants create on its projectrolebindings and projectnamespaces too. For such a rule the protection is
# the API server's escalation check alone: no template grants the escalate verb, so only a principal that
# already holds every permission of the rule in that scope can write it - a cluster administrator, the
# controller of a chart such as Argo CD or Flux, or the multitenancy-manager ServiceAccount rendering a
# ProjectTemplate a cluster administrator wrote. A tenant cannot.


PROTECTED_GROUP = "deckhouse.io"
# Project-management resources whose mutation confers project-level powers. projectnamespaces
# is a shipped CRD (modules/160-multitenancy-manager/crds/projectnamespaces.yaml).
PROTECTED_RESOURCES = {
    "projects",
    "projecttemplates",
    "projectrolebindings",
    "clusterprojectrolebindings",
    "projectnamespaces",
}
MUTATING_VERBS = {"create", "update", "patch", "delete", "deletecollection"}

# Privileged identities that legitimately author the built-in d8:project:* roles/capabilities. They
# are excluded at the API server via matchConditions; the same check is repeated in-hook as
# defense-in-depth for clusters where admission matchConditions are unavailable.
PRIVILEGED_USERS = {
    "system:apiserver",
    "system:serviceaccount:d8-system:deckhouse",
    "system:serviceaccount:kube-system:clusterrole-aggregation-controller",
}

# Break-glass cluster administrators. A namespace admin is never in these groups.
BYPASS_GROUPS = {
    "system:masters",
    "kubeadm:cluster-admins",
}

# Commander's roles on a managed cluster, written by its agent; see COMMANDER_PREFIX in
# cluster_roles.py. Their rules are whatever Commander's users define, * on every API included.
COMMANDER_PREFIX = "d8:commander:"
COMMANDER_AGENT = "system:serviceaccount:d8-commander-agent:commander-agent"


# Platform ClusterRoles live under the reserved d8: prefix (cluster_roles.py): Deckhouse ships
# d8:project:* and the rest, which nobody else may write, and the Commander agent writes
# d8:commander:*. The escalation threat is a tenant Role, a d8:custom:* ClusterRole, or a
# d8:commander:* ClusterRole that someone other than the agent writes, not those names.
def is_platform_owned_clusterrole(kind: str, name: str, username: Optional[str]) -> bool:
    if kind != "ClusterRole" or not name.startswith("d8:") or name.startswith("d8:custom:"):
        return False
    return not name.startswith(COMMANDER_PREFIX) or username == COMMANDER_AGENT


def rule_grants_protected(rule: dict) -> bool:
    groups = set(rule.get("apiGroups") or [])
    # subresources (e.g. projectrolebindings/status) escalate just as well; match on the base name.
    resources = {str(r).split("/", 1)[0] for r in (rule.get("resources") or [])}
    verbs = {str(v).lower() for v in (rule.get("verbs") or [])}

    # The rule has to name the project-management API: the group, or one of its resources. A bare * on
    # both does grant the protected resources, but it is left to the API server's escalation check (see the
    # header): it refuses such a role to anyone who does not already hold every permission it grants, and
    # charts such as Argo CD and Flux ship one for their controllers.
    names_protected = PROTECTED_GROUP in groups or bool(resources & PROTECTED_RESOURCES)
    group_match = "*" in groups or PROTECTED_GROUP in groups
    resource_match = "*" in resources or bool(resources & PROTECTED_RESOURCES)
    verb_match = "*" in verbs or bool(verbs & MUTATING_VERBS)
    return names_protected and group_match and resource_match and verb_match


def rules_unchanged(request) -> bool:
    """True on an UPDATE that keeps the rules: applying the role again, with new labels say, grants nothing
    it did not grant before, whoever wrote those rules and whenever."""
    if request.operation != "UPDATE":
        return False
    old = request.oldObject
    if hasattr(old, "toDict"):
        old = old.toDict()
    new = request.object
    if hasattr(new, "toDict"):
        new = new.toDict()
    if not old:
        return False
    return (old.get("rules") or []) == (new.get("rules") or [])


def validation_error(ctx: DotMap) -> Optional[str]:
    user_info = ctx.review.request.userInfo
    if hasattr(user_info, "toDict"):
        user_info = user_info.toDict()
    username = (user_info or {}).get("username")
    if username in PRIVILEGED_USERS:
        return None
    groups = set((user_info or {}).get("groups") or [])
    if groups & BYPASS_GROUPS:
        return None

    obj = ctx.review.request.object
    if hasattr(obj, "toDict"):
        obj = obj.toDict()

    kind = obj.get("kind") or "Role"
    name = obj.get("metadata", {}).get("name", "")
    if is_platform_owned_clusterrole(kind, name, username):
        return None
    if rules_unchanged(ctx.review.request):
        return None
    rules = obj.get("rules") or []

    for rule in rules:
        if rule_grants_protected(rule):
            return (
                f'{kind} "{name}" must not grant mutating access to Deckhouse project-management '
                f'resources ({", ".join(sorted(PROTECTED_RESOURCES))} in group "{PROTECTED_GROUP}"). '
                "These permissions are conferred only by the built-in d8:project:* roles and their "
                "capabilities; granting them through a custom Role/ClusterRole would escalate "
                "namespace privileges to project-management privileges."
            )

    return None

# The template calls validate(ctx) and expects a (message, allowed) pair, while the check above keeps
# its original shape and returns the reason or None.
def validate(ctx: DotMap) -> tuple[Optional[str], bool]:
    message = validation_error(ctx)
    return (message, False) if message else (None, True)
