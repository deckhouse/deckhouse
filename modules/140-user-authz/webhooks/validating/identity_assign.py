#!/usr/bin/python3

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


# can-assign kernel for identity admission.
#
# A Kubernetes username is the Dex email claim. Grants live on that string
# (CAR / AR / CRB), not on the User object. Creating a credential for a free
# string is regular CRUD. Touching an occupied string, or writing a CAR, is
# user-role assignment:
#
#   allow if covers(actor.rules, target.rules)
#        or every target role is inside the actor's labeled can-assign range
#
# Range labels are honored only on platform-owned ClusterRole names. Custom
# roles are cover-only (fail closed). An actor whose cluster-wide rules grant
# everything, such as a subject of the default cluster-admin ClusterRole, holds
# the SuperAdmin range.

from typing import Any, Dict, Iterable, List, NamedTuple, Optional, Sequence, Set, Tuple

LABEL_BASIC_MAX = "user-authz.deckhouse.io/can-assign-basic-max"
LABEL_SCOPE = "user-authz.deckhouse.io/can-assign-scope"
LABEL_SUBSYSTEM = "user-authz.deckhouse.io/can-assign-subsystem"
LABEL_MAX_LEVEL = "user-authz.deckhouse.io/can-assign-max-level"
ANNOTATION_ACCESS_LEVEL = "user-authz.deckhouse.io/access-level"

CAN_ASSIGN_LABELS = (LABEL_BASIC_MAX, LABEL_SCOPE, LABEL_SUBSYSTEM, LABEL_MAX_LEVEL)

CAR_SNAP = "d8-user-authz-assign-cluster-authorization-rules"
AR_SNAP = "d8-user-authz-assign-authorization-rules"
CRB_SNAP = "d8-user-authz-assign-cluster-role-bindings"
CPRB_SNAP = "d8-user-authz-assign-cluster-project-role-bindings"
PRB_SNAP = "d8-user-authz-assign-project-role-bindings"
CROLE_SNAP = "d8-user-authz-assign-cluster-roles"
USER_SNAP = "d8-user-authz-assign-users"
GROUP_SNAP = "d8-user-authz-assign-groups"
MT_STATE_SNAP = "d8-user-authz-assign-multitenancy-state"

USER_API_SA = "system:serviceaccount:d8-user-authn:user-api"

SA_PREFIX = "system:serviceaccount:"

BASIC_LEVEL_ROLE = {
    "User": "user-authz:user",
    "PrivilegedUser": "user-authz:privileged-user",
    "Editor": "user-authz:editor",
    "Admin": "user-authz:admin",
    "ClusterEditor": "user-authz:cluster-editor",
    "ClusterAdmin": "user-authz:cluster-admin",
    "SuperAdmin": "user-authz:super-admin",
}

# The aggregated ClusterRole of the custom roles of each level (templates/cluster-roles-custom-aggregated.yaml).
# Every ClusterAuthorizationRule below SuperAdmin binds it next to user-authz:<level>, so it stands for
# that level: assigning a level assigns its custom extension too, the way car_target_roles counts a rule
# by its accessLevel alone.
CUSTOM_LEVEL_ROLE = {
    role + ":custom": level for level, role in BASIC_LEVEL_ROLE.items() if level != "SuperAdmin"
}

BASIC_ORDER = {
    "User": 10,
    "PrivilegedUser": 20,
    "Editor": 30,
    "Admin": 40,
    "ClusterEditor": 50,
    "ClusterAdmin": 60,
    "SuperAdmin": 70,
}

# The basic levels each basic level includes, itself among them (the role descriptions of the basic
# model in the README). A can-assign range covers what its basic-max includes, not everything that sorts
# below it: ClusterEditor is Editor with some cluster-wide objects and does not include Admin, the
# management of a namespace, although Admin sorts below it in BASIC_ORDER.
BASIC_INCLUDES = {
    "User": frozenset({"User"}),
    "PrivilegedUser": frozenset({"User", "PrivilegedUser"}),
    "Editor": frozenset({"User", "PrivilegedUser", "Editor"}),
    "Admin": frozenset({"User", "PrivilegedUser", "Editor", "Admin"}),
    "ClusterEditor": frozenset({"User", "PrivilegedUser", "Editor", "ClusterEditor"}),
    "ClusterAdmin": frozenset({"User", "PrivilegedUser", "Editor", "Admin", "ClusterEditor", "ClusterAdmin"}),
    "SuperAdmin": frozenset(BASIC_ORDER),
}

# Access to the system namespaces through a ClusterAuthorizationRule is assigned as the ClusterAdmin
# level: the system namespaces hold the ServiceAccounts of the platform, and a requester whose range
# stops below ClusterAdmin, such as the system or the iam manager, must not open them to anyone.
SYSTEM_NAMESPACES_LEVEL = "ClusterAdmin"

RBACV2_LEVELS = ("viewer", "user", "manager", "admin", "superadmin")
RBACV2_ORDER = {name: i for i, name in enumerate(RBACV2_LEVELS)}

DISASTER_NAMES = frozenset({
    "cluster-admin",
    "user-authz:super-admin",
})

EXEMPT_USERS = frozenset({
    "system:apiserver",
    "system:sudouser",
    "system:kube-controller-manager",
    "system:kube-scheduler",
    "system:volume-scheduler",
    "dhctl",
    "observability",
    "system:serviceaccount:d8-system:deckhouse",
    "system:serviceaccount:kube-system:clusterrole-aggregation-controller",
})

EXEMPT_GROUPS = frozenset({
    "system:masters",
    "system:serviceaccounts:kube-system",
})

AR_ACCESS_LEVEL_CAP = "Admin"

# Every verb on every resource of every API group and on every non-resource
# URL: the rules of the default cluster-admin ClusterRole.
FULL_ACCESS_RULES = (
    {"apiGroups": ["*"], "resources": ["*"], "verbs": ["*"]},
    {"nonResourceURLs": ["*"], "verbs": ["*"]},
)

# Name prefix of the ClusterRoleBindings rendered from a ClusterAuthorizationRule:
# user-authz:<rule>:<postfix>. A rule name cannot contain a colon.
RULE_BINDING_PREFIX = "user-authz:"

_ALL_NAMES = object()


class RoleDesc(NamedTuple):
    scope: str
    subsystem: str
    level: str


class AssignRange(NamedTuple):
    basic_max: Optional[str]
    scope: Optional[str]
    subsystems: Tuple[str, ...]
    max_level: Optional[str]


SUPERADMIN_RANGE = AssignRange(basic_max="SuperAdmin", scope="system", subsystems=(),
                               max_level="superadmin")


class CatalogEntry(NamedTuple):
    name: str
    rules: List[dict]
    labels: dict
    access_level: str


def as_plain(obj: Any) -> Any:
    if obj is None:
        return None
    if hasattr(obj, "toDict"):
        return obj.toDict()
    return obj


def _list(obj: Any) -> list:
    value = as_plain(obj)
    if not value:
        return []
    if isinstance(value, list):
        return value
    return list(value)


def _dict(obj: Any) -> dict:
    value = as_plain(obj)
    return value if isinstance(value, dict) else {}


def iter_filter_results(snapshots: Any, snap_name: str) -> Iterable[dict]:
    if snapshots is None:
        return
    snaps = snapshots.get(snap_name) if hasattr(snapshots, "get") else None
    if not snaps:
        return
    for item in snaps:
        item = as_plain(item) or {}
        if isinstance(item, dict):
            fr = as_plain(item.get("filterResult")) or {}
        else:
            fr = as_plain(getattr(item, "filterResult", None)) or {}
        if isinstance(fr, dict):
            yield fr


def _subjects(fr: dict, key: str) -> list:
    return [s for s in _list(fr.get(key)) if isinstance(s, str)]


def sa_key(username: str) -> Optional[str]:
    if not isinstance(username, str) or not username.startswith(SA_PREFIX):
        return None
    return username[len(SA_PREFIX):]


def is_exempt(user_info: Any) -> bool:
    info = _dict(user_info)
    username = info.get("username") or ""
    if username in EXEMPT_USERS:
        return True
    groups = [g for g in _list(info.get("groups")) if isinstance(g, str)]
    return bool(EXEMPT_GROUPS.intersection(groups))


def is_platform_range_role(name: str) -> bool:
    if not isinstance(name, str) or not name:
        return False
    if name == "cluster-admin":
        return True
    if name.startswith("user-authz:"):
        return True
    return name.startswith("d8:") and not name.startswith("d8:custom:")


def is_platform_owned(entry: Optional["CatalogEntry"]) -> bool:
    """Whether the platform installed this ClusterRole.

    A platform role name carries meaning to this webhook -- the level in
    `d8:manage:<subsystem>:admin`, the access-level annotation, the can-assign
    labels. Anyone able to create a ClusterRole can pick such a name, and with
    no rules in it the apiserver's escalation check has nothing to object to
    when it is created or bound, so the name alone cannot be trusted. Every
    platform role is helm-labelled `heritage: deckhouse`, and
    `system-roles.deckhouse.io` refuses that label on both CREATE and UPDATE to
    everything but the platform itself, so it is a marker a requester cannot
    put on a role of their own.
    """
    if entry is None:
        return False
    if entry.name in DISASTER_NAMES:
        return True
    return entry.labels.get("heritage") == "deckhouse"


def basic_role_for_level(level: Optional[str], *, cap: Optional[str] = None) -> Optional[str]:
    if not isinstance(level, str) or level not in BASIC_LEVEL_ROLE:
        return None
    if cap and BASIC_ORDER.get(level, 0) > BASIC_ORDER.get(cap, 0):
        level = cap
    return BASIC_LEVEL_ROLE[level]


def additional_role_names(spec: Any) -> List[str]:
    names = []
    for item in _list(_dict(spec).get("additionalRoles")):
        if isinstance(item, str):
            if item:
                names.append(item)
            continue
        item = _dict(item)
        name = item.get("name")
        if isinstance(name, str) and name:
            names.append(name)
    return names


def load_catalog(snapshots: Any) -> dict:
    catalog = {}
    for fr in iter_filter_results(snapshots, CROLE_SNAP):
        name = fr.get("name")
        if not isinstance(name, str) or not name:
            continue
        catalog[name] = CatalogEntry(
            name=name,
            rules=[r for r in _list(fr.get("rules")) if isinstance(r, dict)],
            labels=_dict(fr.get("labels")),
            access_level=fr.get("accessLevel") or "",
        )
    return catalog


def _fr_role_names(fr: dict, *, namespaced: bool, snapshots: Any = None) -> List[str]:
    """The roles a ClusterAuthorizationRule or AuthorizationRule snapshot grants. With snapshots, a
    ClusterAuthorizationRule that opens the system namespaces also grants the ClusterAdmin role, because
    that is what reaching them amounts to (SYSTEM_NAMESPACES_LEVEL): this is for the roles an identity
    already carries as a target, never for the range of a requester."""
    names = []
    cap = AR_ACCESS_LEVEL_CAP if namespaced else None
    basic = basic_role_for_level(fr.get("accessLevel"), cap=cap)
    if basic:
        names.append(basic)
    # AuthorizationRule has no additionalRoles field; ignore a forged snapshot key.
    if namespaced:
        return names
    for role in _list(fr.get("additionalRoles")):
        if isinstance(role, str) and role:
            names.append(role)
    if snapshots is not None and car_reaches_system_namespaces(fr, snapshots, unknown_reaches=False):
        system_role = BASIC_LEVEL_ROLE[SYSTEM_NAMESPACES_LEVEL]
        if system_role not in names:
            names.append(system_role)
    return names


def _match_user_subject(subjects: Sequence[str], email: str, *, lowercase_needle: bool) -> bool:
    if lowercase_needle:
        needle = email.lower()
        return needle in [s for s in subjects if s == s.lower()]
    return email in subjects


def collect_roles_for_identity(snapshots: Any, kind: str, name: str, *,
                               lowercase_user: bool,
                               include_namespaced: bool = True,
                               as_target: bool = False) -> List[str]:
    """Role names already attached to this token identity via CAR / AR / CRB. As a target, a
    ClusterAuthorizationRule that opens the system namespaces counts as ClusterAdmin (_fr_role_names)."""
    if not isinstance(name, str) or not name:
        return []

    if kind == "user":
        key = "userSubjects"
    elif kind == "group":
        key = "groupSubjects"
        lowercase_user = False
    elif kind == "sa":
        key = "saSubjects"
        lowercase_user = False
    else:
        return []

    found: List[str] = []
    seen: Set[str] = set()

    def add(role: str) -> None:
        if role and role not in seen:
            seen.add(role)
            found.append(role)

    sources = [(CAR_SNAP, False)]
    if include_namespaced:
        sources.append((AR_SNAP, True))
    for snap_name, namespaced in sources:
        for fr in iter_filter_results(snapshots, snap_name):
            subjects = _subjects(fr, key)
            if kind == "user":
                ok = _match_user_subject(subjects, name, lowercase_needle=lowercase_user)
            else:
                ok = name in subjects
            if ok:
                for role in _fr_role_names(fr, namespaced=namespaced, snapshots=snapshots if as_target else None):
                    add(role)

    # The granular model grants roles through ClusterRoleBindings and, across the namespaces of a
    # project, through ClusterProjectRoleBindings (cluster-wide) and ProjectRoleBindings (in the
    # project): all three occupy the identity.
    binding_sources = [CRB_SNAP, CPRB_SNAP]
    if include_namespaced:
        binding_sources.append(PRB_SNAP)
    for snap_name in binding_sources:
        for fr in iter_filter_results(snapshots, snap_name):
            subjects = _subjects(fr, key)
            if kind == "user":
                ok = _match_user_subject(subjects, name, lowercase_needle=lowercase_user)
            else:
                ok = name in subjects
            if ok:
                role = fr.get("role")
                if isinstance(role, str):
                    add(role)

    return found


def actor_roles(user_info: Any, snapshots: Any) -> List[str]:
    info = _dict(user_info)
    username = info.get("username") or ""
    groups = [g for g in _list(info.get("groups")) if isinstance(g, str)]
    found: List[str] = []
    seen: Set[str] = set()

    def add_all(roles: Iterable[str]) -> None:
        for role in roles:
            if role not in seen:
                seen.add(role)
                found.append(role)

    add_all(collect_roles_for_identity(
        snapshots, "user", username, lowercase_user=False, include_namespaced=False))
    sa = sa_key(username)
    if sa:
        add_all(collect_roles_for_identity(
            snapshots, "sa", sa, lowercase_user=False, include_namespaced=False))
    for group in groups:
        add_all(collect_roles_for_identity(
            snapshots, "group", group, lowercase_user=False, include_namespaced=False))
    return found


def multitenancy_state(snapshots: Any) -> Optional[bool]:
    """Whether enableMultiTenancy is in effect, or None when that is unknown.

    templates/namespace.yaml renders the d8-user-authz-multitenancy-state
    ConfigMap in both states, with enableMultiTenancy "true" or "false". A
    missing ConfigMap, or one with any other value, leaves the state unknown,
    for example until the chart has rendered it, and car_is_namespace_limited
    then takes the strict side. multitenancy.py reads the same ConfigMap and
    treats anything but "true" as off, which is the strict side there.
    """
    states = [fr.get("enableMultiTenancy") for fr in iter_filter_results(snapshots, MT_STATE_SNAP)]
    if any(state is True for state in states):
        return True
    if any(state is False for state in states):
        return False
    return None


def car_is_namespace_limited(fr: dict, *, multitenancy: Optional[bool]) -> bool:
    """Whether a ClusterAuthorizationRule snapshot may leave out some namespaces.

    Any namespaceSelector counts, matchAny included, and so does any non-empty
    limitNamespaces, whether or not multi-tenancy is on. This holds on purpose
    even for entries that cover every namespace, such as ".*" with
    allowAccessToSystemNamespaces. The check does not read the patterns, so
    such a rule errs on the strict side.

    With multi-tenancy on, a rule without allowAccessToSystemNamespaces counts
    too, because the authorization webhook keeps it out of the system
    namespaces, and a rule that does not reach them must not assign a role
    that would. With multi-tenancy off, the authorization webhook is not
    installed, and multitenancy.py refuses all three fields, so a rule reaches
    every namespace. With the state unknown (multitenancy is None), a rule
    without allowAccessToSystemNamespaces counts as with multi-tenancy on.
    """
    if fr.get("namespaceSelector") is not None or bool(_list(fr.get("limitNamespaces"))):
        return True
    return multitenancy is not False and fr.get("allowAccessToSystemNamespaces") is not True


# The label the API server sets on every namespace to its name; nobody can change it.
NAMESPACE_NAME_LABEL = "kubernetes.io/metadata.name"


def is_system_namespace_name(name: Any) -> bool:
    """Whether a namespace name is a system one: those a rule without allowAccessToSystemNamespaces does
    not open (go_lib/user-authz/rules/system.go: kube-*, d8-*, default) and upmeter-*, which
    multitenancy-manager never turns into a project either."""
    if not isinstance(name, str):
        return True
    return name.startswith(("kube-", "d8-", "upmeter-")) or name == "default"


def _selector_names_only_applications(selector: Any) -> bool:
    """Whether a label selector can match only namespaces it names by kubernetes.io/metadata.name, none of
    them a system one. Any other selector may match a system namespace, now or once someone labels one or
    a module adds one, so only this form is known not to reach them."""
    selector = _dict(selector)
    named = _dict(selector.get("matchLabels")).get(NAMESPACE_NAME_LABEL)
    if isinstance(named, str):
        return not is_system_namespace_name(named)
    for expression in _list(selector.get("matchExpressions")):
        expression = _dict(expression)
        if expression.get("key") == NAMESPACE_NAME_LABEL and expression.get("operator") == "In":
            values = _list(expression.get("values"))
            if values and not any(is_system_namespace_name(v) for v in values):
                return True
    return False


def car_reaches_system_namespaces(spec: Any, snapshots: Any, *, unknown_reaches: bool = True) -> bool:
    """Whether a ClusterAuthorizationRule, by its own fields, opens a system namespace.

    With multi-tenancy off, or its state unknown, a rule reaches every namespace. With it on,
    namespaceSelector decides alone when it is set, as the authorization webhook decides: matchAny opens
    every namespace, and a labelSelector opens the namespaces it matches, system ones included, so it
    counts as reaching them unless it names its namespaces by kubernetes.io/metadata.name. Without
    namespaceSelector, only allowAccessToSystemNamespaces opens them: limitNamespaces never does.
    A spec and a ClusterAuthorizationRule snapshot have these fields under the same names.

    The state of multi-tenancy is unknown only until the chart renders its ConfigMap. A rule being written
    is then taken to reach every namespace; an existing rule weighed as the roles of its identities is
    taken as with multi-tenancy on (unknown_reaches=False), the side car_is_namespace_limited takes too.
    """
    spec = _dict(spec)
    state = multitenancy_state(snapshots)
    if state is False or (state is None and unknown_reaches):
        return True
    if spec.get("namespaceSelector") is not None:
        selector = _dict(spec.get("namespaceSelector"))
        if selector.get("matchAny"):
            return True
        return not _selector_names_only_applications(selector.get("labelSelector"))
    return spec.get("allowAccessToSystemNamespaces") is True


def car_spec_subjects(spec: Any) -> Dict[str, Set[str]]:
    """The subjects of a ClusterAuthorizationRule spec, keyed as in its snapshot."""
    out: Dict[str, Set[str]] = {"userSubjects": set(), "groupSubjects": set(), "saSubjects": set()}
    for subject in _list(_dict(spec).get("subjects")):
        subject = _dict(subject)
        name, kind = subject.get("name"), subject.get("kind")
        if not isinstance(name, str) or not name:
            continue
        if kind == "User":
            out["userSubjects"].add(name)
        elif kind == "Group":
            out["groupSubjects"].add(name)
        elif kind == "ServiceAccount":
            out["saSubjects"].add(f"{subject.get('namespace') or ''}:{name}")
    return out


AUTHENTICATED_GROUP = "system:authenticated"
SERVICE_ACCOUNTS_GROUP = "system:serviceaccounts"
SERVICE_ACCOUNTS_NAMESPACE_PREFIX = SERVICE_ACCOUNTS_GROUP + ":"
# covered_identities keys beside the subject keys of a snapshot: whether every authenticated request is
# covered, and the namespaces whose every ServiceAccount is ("" for every namespace).
EVERYONE = "everyone"
SA_NAMESPACES = "saNamespaces"


class _Directory:
    """The Group and User snapshots of a request, indexed once for the walks of covered_identities."""

    def __init__(self, snapshots: Any):
        self.groups = _group_by_name(snapshots)
        self.parents: Dict[str, List[str]] = {}
        self.children: Dict[str, List[str]] = {}
        self.direct_groups: Dict[str, List[str]] = {}
        self.user_members: Dict[str, List[str]] = {}
        for name, fr in self.groups.items():
            for kind, member in _member_refs(fr):
                if kind == "Group":
                    self.parents.setdefault(member, []).append(name)
                    self.children.setdefault(name, []).append(member)
                else:
                    self.direct_groups.setdefault(member, []).append(name)
                    self.user_members.setdefault(name, []).append(member)
        self.by_name: Dict[str, List[dict]] = {}
        self.by_email: Dict[str, List[dict]] = {}
        self.by_spec_group: Dict[str, List[dict]] = {}
        for fr in iter_filter_results(snapshots, USER_SNAP):
            name = fr.get("name") if isinstance(fr.get("name"), str) else ""
            email = fr.get("email") if isinstance(fr.get("email"), str) else ""
            if name:
                self.by_name.setdefault(name, []).append(fr)
            if email:
                self.by_email.setdefault(email.lower(), []).append(fr)
            for group in _list(fr.get("groups")):
                if isinstance(group, str) and group:
                    self.by_spec_group.setdefault(group, []).append(fr)

    @staticmethod
    def _walk(edges: Dict[str, List[str]], seeds: Iterable[str]) -> List[str]:
        found: List[str] = []
        seen: Set[str] = set()
        for seed in seeds:
            if isinstance(seed, str) and seed and seed not in seen:
                seen.add(seed)
                found.append(seed)
        i = 0
        while i < len(found):
            for nxt in edges.get(found[i], []):
                if nxt not in seen:
                    seen.add(nxt)
                    found.append(nxt)
            i += 1
        return found

    def ancestors(self, seeds: Iterable[str]) -> List[str]:
        """Seeds and the groups above them, as _ancestor_groups."""
        return self._walk(self.parents, seeds)

    def descendants(self, seeds: Iterable[str]) -> List[str]:
        """Seeds and the groups nested in them, at any depth."""
        return self._walk(self.children, seeds)

    def membership(self, name: str) -> List[str]:
        """The groups of the User object of this name, as membership_groups: the groups that list it, the
        groups of its spec and every group above them."""
        seeds = list(self.direct_groups.get(name, []))
        for fr in self.by_name.get(name, [])[:1]:
            seeds.extend(g for g in _list(fr.get("groups")) if isinstance(g, str) and g)
        return self.ancestors(seeds)


def _subject_keys(users: Iterable[str], groups: Iterable[str], sas: Iterable[str]) -> Dict[str, Set[str]]:
    """Subjects keyed as in a snapshot. A User named system:serviceaccount:<namespace>:<name> is that
    ServiceAccount: the authorization webhook and RBAC match such a username to it."""
    users, groups, sas = set(users), set(groups), set(sas)
    for user in list(users):
        key = sa_key(user)
        if key:
            sas.add(key)
    return {"userSubjects": users, "groupSubjects": groups, "saSubjects": sas}


def covered_identities(snapshots: Any, subjects: Dict[str, Set[str]], user_info: Any = None,
                       directory: Optional[_Directory] = None) -> Dict[str, Any]:
    """Every username, group and ServiceAccount a request can carry when a rule with these subjects applies
    to it. The authorization webhook joins all the rules of the username, the groups and the ServiceAccount
    of a request, so another rule applies to such a request too when it names one of them (_names_one_of).

    Requests are known for the local Users: the Users the subjects name and the members of their groups at
    any depth, with the groups user-authn puts into their tokens, every group they are in and its parents. A
    group subject also stands for the members it may get later, so the groups nested in it count with their
    parents. The requester is known by its username and the groups of its token (user_info). Every
    authenticated request carries system:authenticated, a ServiceAccount also system:serviceaccounts and
    system:serviceaccounts:<namespace>, so a rule for one of these groups applies to every such request
    (EVERYONE, SA_NAMESPACES). The groups an identity provider asserts for other users are not known here.
    """
    directory = directory or _Directory(snapshots)
    named = _subject_keys(subjects["userSubjects"], subjects["groupSubjects"], subjects["saSubjects"])
    subject_users, subject_groups, subject_sas = named["userSubjects"], named["groupSubjects"], named["saSubjects"]

    lowered = {u.lower() for u in subject_users}
    users = set(subject_users) | lowered
    nested = directory.descendants(subject_groups)
    groups = set(directory.ancestors(nested))
    sas = set(subject_sas)

    for user in subject_users:
        groups.update(directory.membership(user))
    covered: Dict[int, dict] = {}
    for email in lowered:
        for fr in directory.by_email.get(email, []):
            covered[id(fr)] = fr
    for group in nested:
        for name in directory.user_members.get(group, []):
            for fr in directory.by_name.get(name, []):
                covered[id(fr)] = fr
        for fr in directory.by_spec_group.get(group, []):
            covered[id(fr)] = fr
    for fr in covered.values():
        email = fr.get("email") if isinstance(fr.get("email"), str) else ""
        if email:
            users.update({email, email.lower()})
        name = fr.get("name") if isinstance(fr.get("name"), str) else ""
        groups.update(directory.ancestors(
            directory.direct_groups.get(name, []) + [g for g in _list(fr.get("groups")) if isinstance(g, str) and g]))

    info = _dict(user_info)
    username = info.get("username") if isinstance(info.get("username"), str) else ""
    token_groups = {g for g in _list(info.get("groups")) if isinstance(g, str) and g}
    sa = sa_key(username) or ""
    if username and (username in subject_users or username.lower() in lowered
                     or token_groups & subject_groups or (sa and sa in subject_sas)):
        users.add(username)
        groups.update(token_groups)
        if sa:
            sas.add(sa)

    sa_namespaces: Set[str] = set()
    if SERVICE_ACCOUNTS_GROUP in subject_groups:
        sa_namespaces.add("")
    sa_namespaces.update(g[len(SERVICE_ACCOUNTS_NAMESPACE_PREFIX):] for g in subject_groups
                         if g.startswith(SERVICE_ACCOUNTS_NAMESPACE_PREFIX))
    if users or groups:
        groups.add(AUTHENTICATED_GROUP)
    if sa_namespaces:
        groups.update({AUTHENTICATED_GROUP, SERVICE_ACCOUNTS_GROUP})
    for key in sas:
        namespace = key.partition(":")[0]
        groups.update({AUTHENTICATED_GROUP, SERVICE_ACCOUNTS_GROUP, f"{SERVICE_ACCOUNTS_NAMESPACE_PREFIX}{namespace}"})
    return {"userSubjects": users, "groupSubjects": groups, "saSubjects": sas,
            EVERYONE: AUTHENTICATED_GROUP in subject_groups, SA_NAMESPACES: sa_namespaces}


def _names_one_of(fr: dict, identities: Dict[str, Any]) -> bool:
    """Whether a rule snapshot names one of the identities as its subject (covered_identities)."""
    rule = _subject_keys(_subjects(fr, "userSubjects"), _subjects(fr, "groupSubjects"), _subjects(fr, "saSubjects"))
    if any(rule[key] & identities[key] for key in ("userSubjects", "groupSubjects", "saSubjects")):
        return True
    if identities.get(EVERYONE) and any(rule.values()):
        return True
    namespaces = identities.get(SA_NAMESPACES) or set()
    if not namespaces:
        return False
    every = "" in namespaces
    if any(every or key.partition(":")[0] in namespaces for key in rule["saSubjects"]):
        return True
    return any(group.startswith(SERVICE_ACCOUNTS_NAMESPACE_PREFIX)
               and (every or group[len(SERVICE_ACCOUNTS_NAMESPACE_PREFIX):] in namespaces)
               for group in rule["groupSubjects"])


def _reaching_rules(snapshots: Any) -> List[dict]:
    return [fr for fr in iter_filter_results(snapshots, CAR_SNAP) if car_reaches_system_namespaces(fr, snapshots)]


def car_shares_subjects_with_a_reaching_rule(spec: Any, snapshots: Any, user_info: Any = None) -> bool:
    """Whether a request the rule applies to is also let into the system namespaces by an existing
    ClusterAuthorizationRule (covered_identities). The authorization webhook joins all the rules of a
    request, allowAccessToSystemNamespaces and the selectors by OR, so the rule then works in the system
    namespaces too."""
    reaching = _reaching_rules(snapshots)
    if not reaching:
        return False
    identities = covered_identities(snapshots, car_spec_subjects(spec), user_info)
    return any(_names_one_of(fr, identities) for fr in reaching)


def group_members_reach_system_namespaces(snapshots: Any, group_name: str, members: Iterable[Tuple[str, str]]) -> bool:
    """Whether a Group gives its new members a ClusterAuthorizationRule while one of them is already let into
    the system namespaces by another rule, which the authorization webhook joins with it. A member gets the
    rules of the group and of every group above it; a Group member passes them on to its own members at any
    depth (covered_identities)."""
    directory = _Directory(snapshots)
    above = set(directory.ancestors([group_name]))
    if not any(above & set(_subjects(fr, "groupSubjects")) for fr in iter_filter_results(snapshots, CAR_SNAP)):
        return False
    reaching = _reaching_rules(snapshots)
    if not reaching:
        return False
    for kind, name in members:
        subjects: Dict[str, Set[str]] = {"userSubjects": set(), "groupSubjects": set(), "saSubjects": set()}
        if kind == "Group":
            subjects["groupSubjects"].add(name)
        else:
            record = (directory.by_name.get(name) or [{}])[0]
            email = record.get("email")
            if not isinstance(email, str) or not email:
                continue
            subjects["userSubjects"].add(email)
        identities = covered_identities(snapshots, subjects, directory=directory)
        if any(_names_one_of(fr, identities) for fr in reaching):
            return True
    return False


def rule_of_binding(name: Any) -> str:
    """The rule named in a user-authz:<rule>:<postfix> binding name, or an empty string."""
    if not isinstance(name, str) or not name.startswith(RULE_BINDING_PREFIX):
        return ""
    rule, sep, _ = name[len(RULE_BINDING_PREFIX):].partition(":")
    return rule if sep else ""


def actor_cluster_wide_roles(user_info: Any, snapshots: Any) -> List[str]:
    """Roles the actor holds in every namespace and over cluster-scoped objects.

    They come from ClusterRoleBindings. user-authz-controller renders a
    ClusterAuthorizationRule into user-authz:<rule>:<postfix> bindings, and
    only the bindings it rendered count: a rule it refuses, for example one
    with an additionalRoles apiGroup other than rbac.authorization.k8s.io,
    grants nothing new. The bindings of a namespace-limited rule
    (car_is_namespace_limited) do not count either, because the multi-tenancy
    authorization webhook keeps them inside the rule's namespaces. Project
    role bindings reach only the namespaces of their projects and do not
    count.
    """
    info = _dict(user_info)
    username = info.get("username") or ""
    sa = sa_key(username) or ""
    groups = {g for g in _list(info.get("groups")) if isinstance(g, str)}

    def is_subject(fr: dict) -> bool:
        if username and username in _subjects(fr, "userSubjects"):
            return True
        if sa and sa in _subjects(fr, "saSubjects"):
            return True
        return any(g in groups for g in _subjects(fr, "groupSubjects"))

    multitenancy = multitenancy_state(snapshots)
    limited: Set[str] = set()
    for fr in iter_filter_results(snapshots, CAR_SNAP):
        name = fr.get("name")
        if isinstance(name, str) and name and car_is_namespace_limited(fr, multitenancy=multitenancy):
            limited.add(name)

    found: List[str] = []
    seen: Set[str] = set()
    for fr in iter_filter_results(snapshots, CRB_SNAP):
        role = fr.get("role")
        if (is_subject(fr) and rule_of_binding(fr.get("name")) not in limited
                and isinstance(role, str) and role and role not in seen):
            seen.add(role)
            found.append(role)
    return found


def actor_has_full_access(user_info: Any, snapshots: Any, catalog: dict) -> bool:
    """Whether the actor's cluster-wide roles grant every verb on everything."""
    rules = union_rules(actor_cluster_wide_roles(user_info, snapshots), catalog)
    return covers(rules, FULL_ACCESS_RULES)


def user_record(snapshots: Any, *, name: str = "", email: str = "") -> Optional[dict]:
    name = name if isinstance(name, str) else ""
    email = email.lower() if isinstance(email, str) and email else ""
    if name:
        for fr in iter_filter_results(snapshots, USER_SNAP):
            if (fr.get("name") or "") == name:
                return fr
        return None
    if not email:
        return None
    for fr in iter_filter_results(snapshots, USER_SNAP):
        fr_email = fr.get("email") or ""
        fr_email_l = fr_email.lower() if isinstance(fr_email, str) else ""
        if fr_email_l == email:
            return fr
    return None


def _group_by_name(snapshots: Any) -> dict:
    by_name = {}
    for fr in iter_filter_results(snapshots, GROUP_SNAP):
        name = fr.get("name")
        if isinstance(name, str) and name and name not in by_name:
            by_name[name] = fr
    return by_name


def _member_refs(fr: dict) -> List[Tuple[str, str]]:
    """(kind, name) from a Group snapshot. A bare string is a User name (tests)."""
    found: List[Tuple[str, str]] = []
    for member in _list(fr.get("members")):
        if isinstance(member, str) and member:
            found.append(("User", member))
            continue
        item = _dict(member)
        kind = item.get("kind")
        name = item.get("name")
        if kind in ("User", "Group") and isinstance(name, str) and name:
            found.append((kind, name))
    return found


def _ancestor_groups(by_name: dict, seeds: Iterable[str]) -> List[str]:
    """Parents of seeds, including the seeds. Cycle-safe. Same walk as user-authn groups.go."""
    parents: dict = {}
    for name, fr in by_name.items():
        for kind, member in _member_refs(fr):
            if kind == "Group":
                parents.setdefault(member, []).append(name)

    found: List[str] = []
    seen: Set[str] = set()
    queue: List[str] = []
    for seed in seeds:
        if isinstance(seed, str) and seed and seed not in seen:
            seen.add(seed)
            found.append(seed)
            queue.append(seed)
    i = 0
    while i < len(queue):
        child = queue[i]
        i += 1
        for parent in parents.get(child, []):
            if parent not in seen:
                seen.add(parent)
                found.append(parent)
                queue.append(parent)
    return found


def groups_containing_user(snapshots: Any, user_name: str) -> List[str]:
    if not isinstance(user_name, str) or not user_name:
        return []
    by_name = _group_by_name(snapshots)
    direct = []
    for name, fr in by_name.items():
        if any(kind == "User" and member == user_name for kind, member in _member_refs(fr)):
            direct.append(name)
    return _ancestor_groups(by_name, direct)


def membership_groups(snapshots: Any, *, user_name: str = "", email: str = "",
                      spec_groups: Optional[Iterable[str]] = None) -> List[str]:
    found: List[str] = []
    seen: Set[str] = set()

    def add(names: Iterable[str]) -> None:
        for name in names:
            if isinstance(name, str) and name and name not in seen:
                seen.add(name)
                found.append(name)

    add(_list(spec_groups))
    if user_name:
        add(groups_containing_user(snapshots, user_name))
    rec = user_record(snapshots, name=user_name, email=email)
    if rec:
        add(groups_containing_user(snapshots, rec.get("name") or ""))
        add(_list(rec.get("groups")))
    add(_ancestor_groups(_group_by_name(snapshots), found))
    return found


def target_user_roles(snapshots: Any, email: str, groups: Optional[Iterable[str]] = None) -> List[str]:
    found: List[str] = []
    seen: Set[str] = set()

    def add_all(roles: Iterable[str]) -> None:
        for role in roles:
            if role not in seen:
                seen.add(role)
                found.append(role)

    add_all(collect_roles_for_identity(snapshots, "user", email, lowercase_user=True, as_target=True))
    for group in _list(groups):
        if isinstance(group, str) and group:
            add_all(collect_roles_for_identity(snapshots, "group", group, lowercase_user=False, as_target=True))
    return found


def target_group_roles(snapshots: Any, group_name: str) -> List[str]:
    return target_groups_roles(snapshots, [group_name])


def target_groups_roles(snapshots: Any, group_names: Iterable[str]) -> List[str]:
    """The roles of the groups as a target, as collect_roles_for_identity gives them for one group, in one
    pass over the rules and the bindings."""
    names = {g for g in group_names if isinstance(g, str) and g}
    found: List[str] = []
    if not names:
        return found
    seen: Set[str] = set()

    def add(role: Any) -> None:
        if isinstance(role, str) and role and role not in seen:
            seen.add(role)
            found.append(role)

    for snap_name, namespaced in ((CAR_SNAP, False), (AR_SNAP, True)):
        for fr in iter_filter_results(snapshots, snap_name):
            if names.intersection(_subjects(fr, "groupSubjects")):
                for role in _fr_role_names(fr, namespaced=namespaced, snapshots=snapshots):
                    add(role)
    for snap_name in (CRB_SNAP, CPRB_SNAP, PRB_SNAP):
        for fr in iter_filter_results(snapshots, snap_name):
            if names.intersection(_subjects(fr, "groupSubjects")):
                add(fr.get("role"))
    return found


# --- DexProvider: the identity space a provider can assert ---------------------
#
# Connecting a provider is not a role assignment by itself: dex asserts an
# email and a set of groups, and the grants behind those strings are whatever
# the cluster already holds. What a provider can assert is bounded on two axes.
# `spec.groupPrefix` goes in front of every group the provider asserts. Everything Dex-side then
# names the groups with it: the groups of the tokens, the rules of the cluster, and the lists
# that bound them (allowedIdentities.groups), while the group filters of a connector type name
# the groups of the identity provider, which get the prefix when they pass through Dex.
#
# The email axis is bounded only by `spec.allowedIdentities` (emails, domains);
# the group axis by the same block and by the connector's own group filters,
# where dex demonstrably narrows the claim to a list (see research R3.1). An
# axis without a limiter is open: every grant on a human subject of that kind
# is reachable. Group nesting from Group objects is not applied: the platform
# expands it for local Users only, an external token carries exactly the
# groups the IdP asserted (research R8). Basic auth of an OIDC or a Crowd
# provider does not pass through dex, so it is measured without the limiters
# dex applies, see _dex_basic_auth_bypass.

DEX_ALLOWED_IDENTITIES = "allowedIdentities"
DEX_GROUP_PREFIX = "groupPrefix"

# Fields whose change neither moves the identity source nor widens the space.
# `enabled` is handled separately: switching a provider off is free, switching
# it back on is measured as a fresh connection, because disabling is the
# containment action for a suspect provider and undoing it must not be free
# for an actor that could not have created it.
DEX_BENIGN_TOP_FIELDS = frozenset({"displayName"})
DEX_CREDENTIAL_FIELDS = frozenset({"clientSecret", "bindPW"})

DEX_CONNECTOR_BLOCKS = ("oidc", "saml", "ldap", "crowd", "gitlab", "github", "bitbucketCloud")

# Connector fields that only narrow the group claim. Stripped before comparing
# the rest of the spec, then compared as sets through dex_group_filter.
DEX_GROUP_LIMITER_FIELDS = {
    "oidc": ("allowedGroups",),
    "gitlab": ("groups",),
    "crowd": ("groups",),
    "bitbucketCloud": ("teams", "includeTeamGroups"),
    "saml": ("allowedGroups", "filterGroups"),
}


def _clean_strings(values: Any, *, lower: bool) -> List[str]:
    out = []
    for value in _list(values):
        if not isinstance(value, str):
            continue
        value = value.strip()
        if not value:
            continue
        out.append(value.lower() if lower else value)
    return out


def _dex_assertable(subject: str) -> bool:
    # kube-apiserver refuses OIDC usernames and groups carrying the system:
    # prefix, so no provider can assert those subjects.
    return isinstance(subject, str) and bool(subject) and not subject.startswith("system:")


def _dex_basic_auth_bypass(spec: dict) -> Optional[str]:
    """"OIDC" or "Crowd" when basic auth of the provider bypasses dex, else None.

    basic-auth-proxy checks the password of such a provider with the provider
    itself and passes the login it was given as the user, with the groups the
    provider returns: every group of the OIDC userinfo answer, and for Crowd
    only crowd.groups when that is set. allowedIdentities and the OIDC group
    filter do not apply on that path. Basic auth of an LDAP provider goes
    through dex and keeps its limits. The type and the block are matched the
    way the basic-auth-proxy template matches them; publishAPI is not read,
    since it can be turned on later without touching the provider.
    """
    kind = spec.get("type")
    block = {"OIDC": "oidc", "Crowd": "crowd"}.get(kind)
    if block and bool(_dict(spec.get(block)).get("enableBasicAuth")):
        return kind
    return None


def dex_email_filter(spec: Any) -> Optional[Tuple[frozenset, frozenset]]:
    """(emails, domains), lowercase, or None when the email axis is open."""
    spec = _dict(spec)
    if _dex_basic_auth_bypass(spec):
        # basic auth passes any login the provider accepts
        return None
    block = _dict(spec.get(DEX_ALLOWED_IDENTITIES))
    emails = frozenset(_clean_strings(block.get("emails"), lower=True))
    domains = frozenset(_clean_strings(block.get("emailDomains"), lower=True))
    if not emails and not domains:
        return None
    return emails, domains


def _connector_group_filter(spec: dict) -> Optional[frozenset]:
    kind = spec.get("type")
    if kind == "OIDC":
        groups = _clean_strings(_dict(spec.get("oidc")).get("allowedGroups"), lower=False)
        return frozenset(groups) if groups else None
    if kind == "Gitlab":
        groups = _clean_strings(_dict(spec.get("gitlab")).get("groups"), lower=False)
        return frozenset(groups) if groups else None
    if kind == "Crowd":
        groups = _clean_strings(_dict(spec.get("crowd")).get("groups"), lower=False)
        return frozenset(groups) if groups else None
    if kind == "BitbucketCloud":
        block = _dict(spec.get("bitbucketCloud"))
        if block.get("includeTeamGroups"):
            # team/group entries under the allowed teams are not enumerable
            return None
        teams = _clean_strings(block.get("teams"), lower=False)
        return frozenset(teams) if teams else None
    if kind == "Github":
        orgs = [_dict(o) for o in _list(_dict(spec.get("github")).get("orgs"))]
        if not orgs:
            return None
        found: Set[str] = set()
        for org in orgs:
            name = org.get("name")
            teams = _clean_strings(org.get("teams"), lower=False)
            if not isinstance(name, str) or not name or not teams:
                # an org without teams admits every team of that org
                return None
            found.update(f"{name}:{team}" for team in teams)
        return frozenset(found)
    if kind == "SAML":
        block = _dict(spec.get("saml"))
        if not block.get("filterGroups"):
            return None
        groups = _clean_strings(block.get("allowedGroups"), lower=False)
        return frozenset(groups) if groups else None
    return None


def dex_group_prefix(spec: Any) -> str:
    """The prefix dex puts in front of the groups the provider asserts, or "".

    Basic auth of an OIDC or a Crowd provider does not pass through dex, so the prefix does not apply to it
    (the CRD refuses the two together; a spec that has both is measured as if it had no prefix).
    """
    spec = _dict(spec)
    prefix = spec.get(DEX_GROUP_PREFIX)
    if not isinstance(prefix, str) or _dex_basic_auth_bypass(spec):
        return ""
    return prefix


def _prefixed(prefix: str, names: Iterable[str]) -> frozenset:
    # A group that starts with the prefix already keeps its name, as in dex.
    return frozenset(n if n.startswith(prefix) else prefix + n for n in names)


def dex_group_filter(spec: Any) -> Optional[frozenset]:
    """Group names dex narrows the claim to, with the prefix, or None when the group axis is open.

    The names of allowedIdentities.groups are those of the tokens, with the prefix; the filters of the
    connector type name the groups of the identity provider and get the prefix in front. A name of
    allowedIdentities.groups without the prefix can never be asserted: dex puts the prefix in front of the
    group before it compares, so such a name matches nothing.
    """
    spec = _dict(spec)
    bypass = _dex_basic_auth_bypass(spec)
    if bypass == "OIDC":
        return None
    if bypass == "Crowd":
        # a Crowd basic auth login keeps only crowd.groups, whatever allowedIdentities says
        return _connector_group_filter(spec)
    prefix = dex_group_prefix(spec)
    universal = _clean_strings(_dict(spec.get(DEX_ALLOWED_IDENTITIES)).get("groups"), lower=False)
    # A list that names nothing but groups dex can never assert still closes the axis, to nothing.
    listed = bool(universal)
    connector = _connector_group_filter(spec)
    if prefix:
        universal = [g for g in universal if g.startswith(prefix)]
        if connector is not None:
            connector = _prefixed(prefix, connector)
    if listed and connector is not None:
        return frozenset(universal) & connector
    if listed:
        return frozenset(universal)
    return connector


def _grant_roles(snapshots: Any, key: str, wanted) -> List[str]:
    """Roles on subjects of one kind (userSubjects / groupSubjects) accepted by `wanted`."""
    found: List[str] = []
    seen: Set[str] = set()

    def add(roles: Iterable[str]) -> None:
        for role in roles:
            if role and role not in seen:
                seen.add(role)
                found.append(role)

    for snap_name, namespaced in ((CAR_SNAP, False), (AR_SNAP, True)):
        for fr in iter_filter_results(snapshots, snap_name):
            if any(wanted(s) for s in _subjects(fr, key)):
                add(_fr_role_names(fr, namespaced=namespaced, snapshots=snapshots))
    for fr in iter_filter_results(snapshots, CRB_SNAP):
        if any(wanted(s) for s in _subjects(fr, key)):
            role = fr.get("role")
            if isinstance(role, str):
                add([role])
    return found


def dex_target_roles(spec: Any, snapshots: Any) -> List[str]:
    """Roles already granted to identities the provider can assert."""
    email_filter = dex_email_filter(spec)
    group_filter = dex_group_filter(spec)

    if email_filter is None:
        users_wanted = _dex_assertable
    else:
        emails, domains = email_filter

        def users_wanted(subject: str) -> bool:
            if not _dex_assertable(subject):
                return False
            lowered = subject.lower()
            if lowered in emails:
                return True
            _, _, domain = lowered.rpartition("@")
            return bool(domain) and domain in domains

    prefix = dex_group_prefix(spec)
    if group_filter is None and prefix:
        # an open group axis, but every group dex asserts has the prefix
        def groups_wanted(subject: str) -> bool:
            return _dex_assertable(subject) and subject.startswith(prefix)
    elif group_filter is None:
        groups_wanted = _dex_assertable
    else:
        def groups_wanted(subject: str) -> bool:
            return _dex_assertable(subject) and subject in group_filter

    found: List[str] = []
    seen: Set[str] = set()
    for role in _grant_roles(snapshots, "userSubjects", users_wanted) + \
            _grant_roles(snapshots, "groupSubjects", groups_wanted):
        if role not in seen:
            seen.add(role)
            found.append(role)
    return found


def _dex_normalize(value: Any) -> Any:
    """Order-free, noise-free view of a spec fragment for equality checks."""
    value = as_plain(value)
    if isinstance(value, dict):
        items = []
        for key in sorted(value):
            norm = _dex_normalize(value[key])
            if norm is None or norm == () or norm == "":
                continue
            items.append((str(key), norm))
        return tuple(items)
    if isinstance(value, list):
        return tuple(sorted((_dex_normalize(v) for v in value), key=repr))
    return value


def _dex_strip(spec: dict, *, limiters: bool) -> dict:
    """Spec without credentials, display fields and (optionally) group limiters."""
    out = {}
    for key, value in spec.items():
        if key in DEX_BENIGN_TOP_FIELDS:
            continue
        if key == DEX_ALLOWED_IDENTITIES and limiters:
            continue
        if key in DEX_CONNECTOR_BLOCKS and isinstance(as_plain(value), dict):
            block = {}
            for field, inner in _dict(value).items():
                if field in DEX_CREDENTIAL_FIELDS:
                    continue
                if limiters and field in DEX_GROUP_LIMITER_FIELDS.get(key, ()):
                    continue
                if limiters and key == "github" and field == "orgs":
                    inner = [{k: v for k, v in _dict(org).items() if k != "teams"}
                             for org in _list(inner)]
                block[field] = inner
            out[key] = block
            continue
        out[key] = value
    return out


def _dex_enabled(spec: dict) -> bool:
    # The CRD defaults `enabled` to true; an absent field means enabled.
    value = spec.get("enabled")
    return True if value is None else bool(value)


def _subset(new: Optional[frozenset], old: Optional[frozenset]) -> bool:
    if old is None:
        return True
    if new is None:
        return False
    return new <= old


def dex_benign_update(old_spec: Any, new_spec: Any) -> bool:
    """Whether an UPDATE can be admitted without recomputing targets.

    Benign: credential rotation, display name, enabled, tokenExchange, a no-op
    re-apply, or a change that only narrows the identity space. Anything else may
    move the identity source or widen the space and is checked as a fresh
    connection. tokenExchange leaves the space alone: the allow-lists of the
    connector apply to exchanged tokens too, and the dexprovider-token-exchange
    ValidatingAdmissionPolicy of user-authn lets it only be turned off, but for
    the one-time migration of its controller.
    """
    old = _dict(old_spec)
    new = _dict(new_spec)
    if _dex_enabled(new) and not _dex_enabled(old):
        return False
    old = {k: v for k, v in old.items() if k not in ("enabled", "tokenExchange")}
    new = {k: v for k, v in new.items() if k not in ("enabled", "tokenExchange")}
    if _dex_normalize(_dex_strip(old, limiters=False)) == _dex_normalize(_dex_strip(new, limiters=False)):
        return True
    if _dex_normalize(_dex_strip(old, limiters=True)) != _dex_normalize(_dex_strip(new, limiters=True)):
        return False
    old_email = dex_email_filter(old)
    new_email = dex_email_filter(new)
    if old_email is None:
        email_ok = True
    elif new_email is None:
        email_ok = False
    else:
        email_ok = new_email[0] <= old_email[0] and new_email[1] <= old_email[1]
    return email_ok and _subset(dex_group_filter(new), dex_group_filter(old))


def car_target_roles(spec: Any) -> List[str]:
    spec = _dict(spec)
    names = []
    basic = basic_role_for_level(spec.get("accessLevel"))
    if basic:
        names.append(basic)
    names.extend(additional_role_names(spec))
    out, seen = [], set()
    for name in names:
        if name not in seen:
            seen.add(name)
            out.append(name)
    return out


def describe_role(name: str, labels: Optional[dict] = None) -> Optional[RoleDesc]:
    labels = labels or {}
    if (name.startswith("d8:manage:permission:") or ":capability:" in name
            or name.startswith("d8:system-capability:")):
        return None

    rbac_scope = labels.get("rbac.deckhouse.io/scope") or labels.get("scope") or ""
    rbac_sub = labels.get("rbac.deckhouse.io/subsystem") or labels.get("subsystem") or ""

    parts = name.split(":")
    level = ""
    scope = rbac_scope
    subsystem = rbac_sub

    if name.startswith("d8:use:role:") and len(parts) >= 4:
        scope = "namespace"
        level = parts[3]
    elif name.startswith("d8:manage:all:") and len(parts) == 4:
        scope = "system"
        level = parts[3]
    elif name.startswith("d8:manage:") and len(parts) == 4:
        scope = "subsystem"
        subsystem = parts[2]
        level = parts[3]
    elif name.startswith("d8:subsystem:") and len(parts) >= 4:
        scope = "subsystem"
        subsystem = parts[2]
        level = parts[-1]
    elif name.startswith("d8:system:") and len(parts) == 3:
        scope = "system"
        level = parts[2]
    elif name.startswith("d8:namespace:") and len(parts) == 3:
        scope = "namespace"
        level = parts[2]
    elif name.startswith("d8:project:") and len(parts) == 3:
        scope = "project"
        level = parts[2]

    if level not in RBACV2_ORDER:
        return None
    if not scope:
        return None
    return RoleDesc(scope=scope, subsystem=subsystem, level=level)


def basic_level_of(name: str, entry: Optional[CatalogEntry]) -> Optional[str]:
    """Basic level a role stands for, read only off a platform-owned role.

    Both the ladder names and the access-level annotation are strings a
    requester with create on clusterroles can put on a role of their own, so
    neither is trusted without the heritage marker. The disaster check stays
    name-based on purpose: it only ever makes the verdict stricter.
    """
    if not is_platform_owned(entry):
        return None
    for level, role in BASIC_LEVEL_ROLE.items():
        if name == role:
            return level
    if name in CUSTOM_LEVEL_ROLE:
        return CUSTOM_LEVEL_ROLE[name]
    if entry.access_level in BASIC_ORDER and is_platform_range_role(name):
        return entry.access_level
    return None


def is_disaster(name: str, entry: Optional[CatalogEntry]) -> bool:
    if name in DISASTER_NAMES:
        return True
    desc = describe_role(name, entry.labels if entry else None)
    return bool(desc and desc.level == "superadmin")


def _range_from_entry(entry: CatalogEntry) -> Optional[AssignRange]:
    if not is_platform_range_role(entry.name) or not is_platform_owned(entry):
        return None
    labels = entry.labels
    basic_max = labels.get("can-assign-basic-max") or labels.get(LABEL_BASIC_MAX) or None
    scope = labels.get("can-assign-scope") or labels.get(LABEL_SCOPE) or None
    subsystem = labels.get("can-assign-subsystem") or labels.get(LABEL_SUBSYSTEM) or ""
    max_level = labels.get("can-assign-max-level") or labels.get(LABEL_MAX_LEVEL) or None
    if basic_max and basic_max not in BASIC_ORDER:
        basic_max = None
    if max_level and max_level not in RBACV2_ORDER:
        max_level = None
    if scope not in ("subsystem", "system", None):
        scope = None
    if not basic_max and not max_level:
        return None
    subsystems = (subsystem,) if subsystem and scope == "subsystem" else ()
    return AssignRange(basic_max=basic_max, scope=scope, subsystems=subsystems, max_level=max_level)


def _wider_basic(current: Optional[str], candidate: str) -> str:
    """The basic-max of the union of two ranges. A level that includes the other wins; of two that do
    not include each other (Admin and ClusterEditor) the one that sorts higher stays, which leaves the
    other out and errs on the strict side. No platform role ranges over either of them alone."""
    if current is None or BASIC_INCLUDES[candidate] >= BASIC_INCLUDES[current]:
        return candidate
    if BASIC_INCLUDES[current] >= BASIC_INCLUDES[candidate]:
        return current
    return candidate if BASIC_ORDER[candidate] > BASIC_ORDER[current] else current


def merge_ranges(entries: Iterable[CatalogEntry]) -> AssignRange:
    basic_max = None
    max_level = None
    system = False
    subsystems: Set[str] = set()
    for entry in entries:
        rng = _range_from_entry(entry)
        if rng is None:
            continue
        if rng.basic_max:
            basic_max = _wider_basic(basic_max, rng.basic_max)
        if rng.max_level and RBACV2_ORDER[rng.max_level] >= RBACV2_ORDER.get(max_level, -1):
            max_level = rng.max_level
        if rng.scope == "system":
            system = True
        subsystems.update(rng.subsystems)
    return AssignRange(
        basic_max=basic_max,
        scope="system" if system else ("subsystem" if subsystems else None),
        subsystems=tuple(sorted(subsystems)),
        max_level=max_level,
    )


def actor_range(actor_role_names: Sequence[str], catalog: dict, *,
                full_access: bool = False) -> AssignRange:
    """The actor's can-assign range.

    An actor with full access (actor_has_full_access) holds the SuperAdmin
    range on both ladders. Otherwise the range merges the can-assign labels
    of the actor's platform roles.
    """
    if full_access:
        return SUPERADMIN_RANGE
    entries = []
    for name in actor_role_names:
        entry = catalog.get(name)
        if entry:
            entries.append(entry)
    return merge_ranges(entries)


def role_in_range(name: str, entry: Optional[CatalogEntry], rng: AssignRange) -> bool:
    if is_disaster(name, entry):
        # cluster-admin and user-authz:super-admin: any superadmin range reaches them. A granular
        # superadmin role additionally has to sit inside the range's scope, so a subsystem
        # superadmin does not hand out the superadmin role of another subsystem or of the system.
        if name in DISASTER_NAMES:
            return rng.basic_max == "SuperAdmin" or rng.max_level == "superadmin"
        if rng.max_level != "superadmin":
            return False
        if rng.scope == "system":
            return True
        desc = describe_role(name, entry.labels if entry else None)
        return bool(desc and rng.scope == "subsystem" and desc.scope == "subsystem"
                    and desc.subsystem in rng.subsystems)

    # A range is a statement about platform roles. A self-made role under a
    # platform name is leftover for everyone below the SuperAdmin range,
    # whatever its name or annotations claim.
    if not is_platform_owned(entry):
        return False

    basic = basic_level_of(name, entry)
    if basic and rng.basic_max:
        if basic in BASIC_INCLUDES[rng.basic_max]:
            return True

    desc = describe_role(name, entry.labels)
    if not desc or not rng.max_level:
        return False
    if RBACV2_ORDER[desc.level] > RBACV2_ORDER[rng.max_level]:
        return False
    if rng.scope == "system":
        return True
    if rng.scope == "subsystem":
        return desc.scope == "subsystem" and desc.subsystem in rng.subsystems
    return False


def _owner_verbs(rule: dict) -> list:
    return [v for v in _list(rule.get("verbs")) if isinstance(v, str)]


def _contains_star_or(items: Sequence[str], needle: str) -> bool:
    return "*" in items or needle in items


def _non_resource_covers(owner_url: str, servant_url: str) -> bool:
    if owner_url == "*":
        return True
    if owner_url.endswith("*"):
        return servant_url.startswith(owner_url[:-1])
    return owner_url == servant_url


def _resource_rule_covers(owner: dict, verb: str, group: str, resource: str, name: Any) -> bool:
    if _list(owner.get("nonResourceURLs")):
        return False
    if not _contains_star_or(_owner_verbs(owner), verb):
        return False
    groups = [g for g in _list(owner.get("apiGroups")) if isinstance(g, str)]
    if not groups:
        groups = [""]
    if not _contains_star_or(groups, group):
        return False
    resources = [r for r in _list(owner.get("resources")) if isinstance(r, str)]
    if not _contains_star_or(resources, resource):
        return False
    owner_names = [n for n in _list(owner.get("resourceNames")) if isinstance(n, str)]
    if name is _ALL_NAMES:
        return not owner_names
    if owner_names and name not in owner_names:
        return False
    return True


def _nonresource_rule_covers(owner: dict, verb: str, url: str) -> bool:
    urls = [u for u in _list(owner.get("nonResourceURLs")) if isinstance(u, str)]
    if not urls:
        return False
    if not _contains_star_or(_owner_verbs(owner), verb):
        return False
    return any(_non_resource_covers(u, url) for u in urls)


def _servant_atoms(rule: dict) -> List[tuple]:
    verbs = [v for v in _list(rule.get("verbs")) if isinstance(v, str)]
    urls = [u for u in _list(rule.get("nonResourceURLs")) if isinstance(u, str)]
    if urls:
        return [("non", verb, url) for verb in verbs for url in urls]
    groups = [g for g in _list(rule.get("apiGroups")) if isinstance(g, str)] or [""]
    resources = [r for r in _list(rule.get("resources")) if isinstance(r, str)]
    names = [n for n in _list(rule.get("resourceNames")) if isinstance(n, str)]
    name_atoms: List[Any] = names or [_ALL_NAMES]
    return [
        ("res", verb, group, resource, name)
        for verb in verbs
        for group in groups
        for resource in resources
        for name in name_atoms
    ]


def covers(owner_rules: Sequence[dict], servant_rules: Sequence[dict]) -> bool:
    """Conservative port of Kubernetes rbac.Covers: every servant atom must match an owner rule."""
    owners = [r for r in owner_rules if isinstance(r, dict)]
    for servant in servant_rules:
        if not isinstance(servant, dict):
            return False
        atoms = _servant_atoms(servant)
        if not atoms:
            continue
        for atom in atoms:
            if atom[0] == "non":
                ok = any(_nonresource_rule_covers(owner, atom[1], atom[2]) for owner in owners)
            else:
                ok = any(
                    _resource_rule_covers(owner, atom[1], atom[2], atom[3], atom[4])
                    for owner in owners
                )
            if not ok:
                return False
    return True


def union_rules(role_names: Sequence[str], catalog: dict) -> List[dict]:
    rules = []
    for name in role_names:
        entry = catalog.get(name)
        if entry:
            rules.extend(entry.rules)
    return rules


def _has_coverable_rules(rules: Sequence[dict]) -> bool:
    for rule in rules:
        if isinstance(rule, dict) and _servant_atoms(rule):
            return True
    return False


def can_assign(actor_role_names: Sequence[str], target_role_names: Sequence[str],
               catalog: dict, *, full_access: bool = False) -> Optional[List[str]]:
    """
    None means allow. A list is the leftover target roles the actor cannot assign.

    Disaster names (cluster-admin, SuperAdmin, rbacv2 superadmin) require the
    SuperAdmin range even when the live ClusterRole was rewritten to rules the
    actor already covers. An actor with full access holds that range. Cover is
    only used for non-disaster roles that still have atoms. A role missing from
    the catalog is leftover for everyone below the SuperAdmin range: range is
    not inferred from the name alone.
    """
    targets = [n for n in target_role_names if isinstance(n, str) and n]
    if not targets:
        return None

    rng = actor_range(actor_role_names, catalog, full_access=full_access)
    # A SuperAdmin range (either ladder) is the only one that may recreate a
    # role the catalog does not have: a ClusterRoleBinding whose role was
    # removed still names a human subject and is a target, and it must not lock
    # such a requester out. Roles the catalog does have are judged one by one,
    # so a superadmin of one subsystem still cannot hand out the superadmin
    # role of another subsystem or of the system.
    superadmin_range = rng.basic_max == "SuperAdmin" or rng.max_level == "superadmin"
    actor_rules = union_rules(actor_role_names, catalog)
    leftover = []
    for name in targets:
        entry = catalog.get(name)
        if is_disaster(name, entry):
            if role_in_range(name, entry, rng):
                continue
            leftover.append(name)
            continue
        if entry is None:
            if superadmin_range:
                continue
            leftover.append(name)
            continue
        if _has_coverable_rules(entry.rules) and covers(actor_rules, entry.rules):
            continue
        if role_in_range(name, entry, rng):
            continue
        leftover.append(name)
    if not leftover:
        return None
    return leftover


def range_summary(rng: AssignRange) -> str:
    parts = []
    if rng.basic_max:
        parts.append(f"basic<={rng.basic_max}")
    if rng.max_level:
        scope = rng.scope or "?"
        sub = ",".join(rng.subsystems) if rng.subsystems else "*"
        parts.append(f"{scope}/{sub}<={rng.max_level}")
    return ", ".join(parts) if parts else "none"


def deny_message(resource: str, field: str, value: str, leftover: Sequence[str],
                 rng: AssignRange) -> str:
    roles = ", ".join(leftover)
    return (
        f'{resource} "{field}" "{value}" already carries roles [{roles}]; '
        f"the requester's can-assign range is {range_summary(rng)} and does not cover them"
    )


def deny_car_message(name: str, leftover: Sequence[str], rng: AssignRange) -> str:
    roles = ", ".join(leftover)
    return (
        f'clusterauthorizationrules.deckhouse.io "{name}" grants roles [{roles}], '
        f"which are outside the requester's can-assign range ({range_summary(rng)})"
    )


def deny_car_system_namespaces_message(name: str, rng: AssignRange) -> str:
    return (
        f'clusterauthorizationrules.deckhouse.io "{name}" opens the system namespaces '
        "(allowAccessToSystemNamespaces, namespaceSelector.matchAny, a labelSelector that does not name its "
        "namespaces by kubernetes.io/metadata.name, a subject that another rule already lets into them, "
        "or multi-tenancy off), which is a ClusterAdmin assignment outside the requester's can-assign range "
        f"({range_summary(rng)}). Limit the rule to named namespaces of applications or ask a ClusterAdmin "
        "or a SuperAdmin"
    )


def deny_group_system_namespaces_message(name: str, rng: AssignRange) -> str:
    return (
        f'groups.deckhouse.io "{name}" adds a member that a ClusterAuthorizationRule already lets into the '
        "system namespaces, so the rules of the group work there too, which is a ClusterAdmin assignment "
        f"outside the requester's can-assign range ({range_summary(rng)}). Ask a ClusterAdmin or a SuperAdmin"
    )


def turns_multitenancy_off(operation: str, old_settings: Any, new_settings: Any, snapshots: Any) -> bool:
    """Whether a write of the user-authz ModuleConfig may turn multi-tenancy off. With it off, every
    ClusterAuthorizationRule reaches every namespace, the system ones included. A write that leaves
    enableMultiTenancy as it was, absent before and after, changes nothing (the edition default stays);
    one that sets it to anything but true, removes it, or deletes the ModuleConfig may turn it off. Only
    a cluster with multi-tenancy on, or its state unknown, has anything to lose."""
    if multitenancy_state(snapshots) is False:
        return False
    old, new = _dict(old_settings), _dict(new_settings)
    if operation == "DELETE":
        return "enableMultiTenancy" in old or multitenancy_state(snapshots) is True
    if "enableMultiTenancy" in new:
        return new.get("enableMultiTenancy") is not True
    return "enableMultiTenancy" in old


def deny_multitenancy_off_message(rng: AssignRange, resource: str = "moduleconfigs") -> str:
    return (
        f'{resource}.deckhouse.io "user-authz": turning multi-tenancy off makes every '
        "ClusterAuthorizationRule reach the system namespaces, which is a ClusterAdmin assignment outside "
        f"the requester's can-assign range ({range_summary(rng)}). Ask a ClusterAdmin or a SuperAdmin"
    )


def deny_label_message(name: str) -> str:
    return (
        f'clusterroles.rbac.authorization.k8s.io "{name}" cannot change '
        f"user-authz.deckhouse.io/can-assign-* labels; those labels are platform-owned"
    )


def deny_uo_message(target: str, leftover: Sequence[str], rng: AssignRange) -> str:
    roles = ", ".join(leftover)
    return (
        f'useroperations.deckhouse.io target "{target}" already carries roles [{roles}]; '
        f"the requester's can-assign range is {range_summary(rng)} and does not cover them"
    )


def deny_dex_message(name: str, leftover: Sequence[str], rng: AssignRange) -> str:
    roles = ", ".join(leftover)
    return (
        f'dexproviders.deckhouse.io "{name}": the provider can assert identities that '
        f"already carry roles [{roles}]; the requester's can-assign range is "
        f"{range_summary(rng)} and does not cover them. Narrow spec.allowedIdentities "
        f"(emails, emailDomains, groups) or ask a SuperAdmin"
    )


# --- TokenExchangeProvider: names without a prefix -------------------------------
#
# A TokenExchangeProvider with spec.identity.issuerNames: Trusted issues user names, emails and
# groups without the provider's prefix, so the names it issues are the names of the people of the
# cluster. Its author picks the issuer and its keys, so the provider can act as any person, now or
# later: a grant made after the provider exists reaches it too. The write is therefore measured
# against the SuperAdmin range itself, not against the grants that exist when it is written (as
# for DexProvider), and a fresh cluster with no grants yet is no exception. A provider whose names
# carry a prefix is not checked here.

TEP_TRUSTED_ISSUER_NAMES = "Trusted"
TEP_SUPERADMIN_ROLE = "user-authz:super-admin"


def tep_trusted_issuer_names(spec: Any) -> bool:
    identity = _dict(_dict(spec).get("identity"))
    return identity.get("issuerNames") == TEP_TRUSTED_ISSUER_NAMES


def tep_trusted_write_needs_superadmin(operation: str, old_spec: Any, new_spec: Any) -> bool:
    """Whether a write of a TokenExchangeProvider needs the SuperAdmin range: CREATE of a provider
    with names without a prefix, and an UPDATE that changes the spec while the old or the new spec
    has them, which covers adding and removing issuerNames. An UPDATE that leaves the spec as it was
    (a finalizer, a label, a re-apply) and a DELETE need nothing."""
    if operation == "CREATE":
        return tep_trusted_issuer_names(new_spec)
    if operation != "UPDATE":
        return False
    old, new = _dict(old_spec), _dict(new_spec)
    if not (tep_trusted_issuer_names(old) or tep_trusted_issuer_names(new)):
        return False
    return old != new


def deny_tep_trusted_message(name: str, rng: AssignRange) -> str:
    return (
        f'tokenexchangeproviders.deckhouse.io "{name}": with spec.identity.issuerNames: '
        f"{TEP_TRUSTED_ISSUER_NAMES} the provider issues user names, emails and groups without a prefix, "
        f"so it can act as any person of the cluster; creating it or changing its spec requires the "
        f"SuperAdmin can-assign range ({TEP_SUPERADMIN_ROLE}), and the requester's can-assign range is "
        f"{range_summary(rng)}. Ask a SuperAdmin"
    )


def _labels_of(obj: Any) -> dict:
    return _dict(_dict(_dict(obj).get("metadata")).get("labels"))


def can_assign_labels_changed(old_obj: Any, new_obj: Any) -> bool:
    old_labels = _labels_of(old_obj)
    new_labels = _labels_of(new_obj)
    for key in CAN_ASSIGN_LABELS:
        if old_labels.get(key) != new_labels.get(key):
            return True
    return False


def claims_platform_ownership(new_obj: Any) -> bool:
    """Whether the write presents the ClusterRole as platform-installed.

    `heritage: deckhouse` on a platform-shaped name is what makes this webhook
    read a level out of that name, so a non-exempt requester must not be able
    to write one. `system-roles.deckhouse.io` is the gate that enforces it, and
    it is the stricter of the two: it refuses the label to everyone but the
    platform, where this one exempts break-glass identities. This check is a
    deliberate second layer, so that narrowing that webhook cannot silently
    make the level readings here forgeable.
    """
    name = _dict(_dict(new_obj).get("metadata")).get("name")
    if not is_platform_range_role(name if isinstance(name, str) else ""):
        return False
    return _labels_of(new_obj).get("heritage") == "deckhouse"


def deny_heritage_message(name: str) -> str:
    return (
        f'clusterroles.rbac.authorization.k8s.io "{name}" cannot carry '
        f"heritage: deckhouse under a platform role name; that combination "
        f"marks a role as platform-installed and is reserved for the platform"
    )
