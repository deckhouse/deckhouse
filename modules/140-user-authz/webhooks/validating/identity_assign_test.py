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

import unittest

import identity_assign as assign


STAR = [{"apiGroups": ["*"], "resources": ["*"], "verbs": ["*"]}]
STAR_ALL = STAR + [{"nonResourceURLs": ["*"], "verbs": ["*"]}]
CAR_EDIT = [{"apiGroups": ["deckhouse.io"], "resources": ["clusterauthorizationrules"],
             "verbs": ["create", "update", "patch", "delete"]}]
USERS_EDIT = [{"apiGroups": ["deckhouse.io"], "resources": ["users", "groups"],
               "verbs": ["create", "update", "patch", "delete"]}]


def entry(name, rules=None, labels=None, access_level="", heritage=True):
    labels = dict(labels or {})
    if heritage:
        labels.setdefault("heritage", "deckhouse")
    return assign.CatalogEntry(name=name, rules=rules or [], labels=labels,
                               access_level=access_level)


def catalog(*entries):
    return {e.name: e for e in entries}


# The range of the old d8:manage:security:manager, which its compatibility alias keeps.
SECURITY_LABELS = {
    "can-assign-basic-max": "ClusterAdmin",
    "can-assign-scope": "subsystem",
    "can-assign-subsystem": "security",
    "can-assign-max-level": "admin",
}
# The range of d8:subsystem:iam:manager: the IAM subsystem assigns the roles.
IAM_LABELS = {
    "can-assign-basic-max": "ClusterAdmin",
    "can-assign-scope": "subsystem",
    "can-assign-subsystem": "iam",
    "can-assign-max-level": "admin",
}

CLUSTER_ADMIN_LABELS = {"can-assign-basic-max": "ClusterAdmin"}
SYSTEM_MANAGER_LABELS = {
    "can-assign-basic-max": "ClusterAdmin",
    "can-assign-scope": "system",
    "can-assign-max-level": "admin",
}
SUPER_LABELS = {
    "can-assign-basic-max": "SuperAdmin",
    "can-assign-scope": "system",
    "can-assign-max-level": "superadmin",
}


def default_catalog():
    return catalog(
        entry("user-authz:user", rules=USERS_EDIT),
        entry("user-authz:admin", rules=USERS_EDIT + CAR_EDIT),
        entry("user-authz:cluster-admin", rules=STAR, labels=CLUSTER_ADMIN_LABELS),
        entry("user-authz:super-admin", rules=STAR_ALL, labels=SUPER_LABELS),
        # The default Kubernetes ClusterRole: every rule, no can-assign labels, no heritage label.
        entry("cluster-admin", rules=STAR_ALL, heritage=False),
        entry("d8:manage:security:manager", rules=CAR_EDIT + USERS_EDIT, labels=SECURITY_LABELS),
        entry("d8:manage:all:manager", rules=STAR_ALL, labels={
            "can-assign-basic-max": "ClusterAdmin",
            "can-assign-scope": "system",
            "can-assign-max-level": "admin",
        }),
        entry("d8:manage:permission:module:user-authz:edit", rules=CAR_EDIT,
              labels={"can-assign-basic-max": "ClusterAdmin"}),
        entry("d8:manage:permission:module:user-authn:edit", rules=USERS_EDIT),
        entry("d8:subsystem:security:admin", rules=CAR_EDIT),
        entry("d8:subsystem:security:superadmin", rules=STAR_ALL),
        entry("d8:system:superadmin", rules=STAR_ALL),
        entry("d8:namespace:admin", rules=USERS_EDIT),
        # the granular catalog: the ranges live on the system and IAM managers
        entry("d8:system:manager", rules=CAR_EDIT + USERS_EDIT, labels=SYSTEM_MANAGER_LABELS),
        entry("d8:subsystem:iam:manager", rules=CAR_EDIT + USERS_EDIT, labels=IAM_LABELS),
        entry("d8:subsystem:iam:viewer", rules=[]),
        entry("d8:subsystem:iam:superadmin", rules=STAR_ALL),
        entry("d8:subsystem:security:manager", rules=[]),
        entry("d8:subsystem:security:viewer", rules=[]),
        entry("d8:subsystem:network:manager", rules=[]),
        entry("d8:namespace:superadmin", rules=STAR_ALL),
        entry("d8:system-capability:user-authz:edit", rules=CAR_EDIT),
    )


class TestCovers(unittest.TestCase):
    def test_star_covers_specific(self):
        self.assertTrue(assign.covers(STAR, CAR_EDIT))

    def test_specific_does_not_cover_star(self):
        self.assertFalse(assign.covers(CAR_EDIT, STAR))

    def test_cluster_admin_does_not_cover_superadmin_nonresource(self):
        self.assertFalse(assign.covers(STAR, STAR_ALL))

    def test_empty_target_is_covered(self):
        self.assertTrue(assign.covers(CAR_EDIT, []))

    def test_resource_names_all_not_covered_by_named(self):
        owner = [{"apiGroups": ["deckhouse.io"], "resources": ["moduleconfigs"],
                  "resourceNames": ["user-authz"], "verbs": ["update"]}]
        servant = [{"apiGroups": ["deckhouse.io"], "resources": ["moduleconfigs"],
                    "verbs": ["update"]}]
        self.assertFalse(assign.covers(owner, servant))

    def test_nonresource_prefix(self):
        owner = [{"nonResourceURLs": ["/healthz*"], "verbs": ["get"]}]
        servant = [{"nonResourceURLs": ["/healthz/foo"], "verbs": ["get"]}]
        self.assertTrue(assign.covers(owner, servant))


class TestDescribeAndRange(unittest.TestCase):
    def test_describe_main_and_rbacv2_names(self):
        self.assertEqual(assign.describe_role("d8:manage:security:manager").scope, "subsystem")
        self.assertEqual(assign.describe_role("d8:manage:security:manager").subsystem, "security")
        self.assertEqual(assign.describe_role("d8:manage:all:manager").scope, "system")
        self.assertEqual(assign.describe_role("d8:subsystem:security:admin").level, "admin")
        self.assertEqual(assign.describe_role("d8:system:superadmin").level, "superadmin")
        self.assertIsNone(assign.describe_role("d8:manage:permission:module:user-authz:edit"))

    def test_custom_labels_are_ignored(self):
        cat = default_catalog()
        cat["pwn"] = entry("pwn", labels={"can-assign-max-level": "superadmin"})
        leftover = assign.can_assign(["pwn"], ["user-authz:super-admin"], cat)
        self.assertEqual(leftover, ["user-authz:super-admin"])

    def test_d8_custom_labels_are_ignored(self):
        cat = default_catalog()
        cat["d8:custom:evil"] = entry(
            "d8:custom:evil",
            labels={"can-assign-basic-max": "SuperAdmin", "can-assign-max-level": "superadmin"},
        )
        leftover = assign.can_assign(["d8:custom:evil"], ["user-authz:super-admin"], cat)
        self.assertEqual(leftover, ["user-authz:super-admin"])

    def test_security_assigns_clusteradmin_not_superadmin(self):
        cat = default_catalog()
        actor = ["d8:manage:security:manager"]
        self.assertIsNone(assign.can_assign(actor, ["user-authz:cluster-admin"], cat))
        self.assertEqual(assign.can_assign(actor, ["user-authz:super-admin"], cat),
                         ["user-authz:super-admin"])
        self.assertIsNone(assign.can_assign(actor, ["d8:subsystem:security:admin"], cat))
        self.assertEqual(assign.can_assign(actor, ["d8:subsystem:security:superadmin"], cat),
                         ["d8:subsystem:security:superadmin"])
        self.assertEqual(assign.can_assign(actor, ["d8:system:superadmin"], cat),
                         ["d8:system:superadmin"])

    def test_granular_iam_manager_range(self):
        cat = default_catalog()
        actor = ["d8:subsystem:iam:manager"]
        # basic levels up to ClusterAdmin
        self.assertIsNone(assign.can_assign(actor, ["user-authz:cluster-admin"], cat))
        self.assertEqual(assign.can_assign(actor, ["user-authz:super-admin"], cat), ["user-authz:super-admin"])
        # IAM roles up to the manager level, nothing outside the subsystem
        self.assertIsNone(assign.can_assign(actor, ["d8:subsystem:iam:viewer"], cat))
        self.assertIsNone(assign.can_assign(actor, ["d8:subsystem:iam:manager"], cat))
        self.assertEqual(assign.can_assign(actor, ["d8:subsystem:iam:superadmin"], cat),
                         ["d8:subsystem:iam:superadmin"])
        self.assertEqual(assign.can_assign(actor, ["d8:subsystem:security:manager"], cat),
                         ["d8:subsystem:security:manager"])
        self.assertEqual(assign.can_assign(actor, ["d8:subsystem:network:manager"], cat),
                         ["d8:subsystem:network:manager"])
        # disasters stay out of reach
        self.assertEqual(assign.can_assign(actor, ["cluster-admin"], cat), ["cluster-admin"])
        self.assertEqual(assign.can_assign(actor, ["d8:system:superadmin"], cat), ["d8:system:superadmin"])
        self.assertEqual(assign.can_assign(actor, ["d8:namespace:superadmin"], cat), ["d8:namespace:superadmin"])

    def test_granular_security_manager_assigns_nothing(self):
        # the range moved to the IAM subsystem: the security manager assigns only what it covers
        cat = default_catalog()
        actor = ["d8:subsystem:security:manager"]
        self.assertEqual(assign.can_assign(actor, ["user-authz:user"], cat), ["user-authz:user"])
        self.assertEqual(assign.can_assign(actor, ["d8:subsystem:security:viewer"], cat),
                         ["d8:subsystem:security:viewer"])

    def test_security_alias_keeps_the_old_security_range(self):
        # a subject still bound to d8:manage:security:manager assigns what it assigned before the
        # IAM subsystem took the range over: the security roles, old and new names, up to manager
        cat = default_catalog()
        actor = ["d8:manage:security:manager"]
        self.assertIsNone(assign.can_assign(actor, ["d8:subsystem:security:manager"], cat))
        self.assertIsNone(assign.can_assign(actor, ["d8:subsystem:security:viewer"], cat))
        self.assertEqual(assign.can_assign(actor, ["d8:subsystem:iam:viewer"], cat),
                         ["d8:subsystem:iam:viewer"])

    def test_granular_system_manager_range(self):
        cat = default_catalog()
        actor = ["d8:system:manager"]
        self.assertIsNone(assign.can_assign(actor, ["user-authz:cluster-admin"], cat))
        self.assertIsNone(assign.can_assign(actor, ["d8:subsystem:iam:manager"], cat))
        self.assertIsNone(assign.can_assign(actor, ["d8:subsystem:security:manager"], cat))
        self.assertIsNone(assign.can_assign(actor, ["d8:subsystem:network:manager"], cat))
        self.assertIsNone(assign.can_assign(actor, ["d8:system:manager"], cat))
        self.assertEqual(assign.can_assign(actor, ["d8:system:superadmin"], cat), ["d8:system:superadmin"])
        self.assertEqual(assign.can_assign(actor, ["user-authz:super-admin"], cat), ["user-authz:super-admin"])

    def test_iam_superadmin_range_stays_inside_its_subsystem(self):
        cat = default_catalog()
        cat["d8:subsystem:iam:superadmin"] = entry("d8:subsystem:iam:superadmin", rules=[], labels={
            "can-assign-basic-max": "SuperAdmin",
            "can-assign-scope": "subsystem",
            "can-assign-subsystem": "iam",
            "can-assign-max-level": "superadmin",
        })
        cat["d8:subsystem:network:superadmin"] = entry("d8:subsystem:network:superadmin", rules=[])
        actor = ["d8:subsystem:iam:superadmin"]
        # the basic disasters are within reach of any superadmin range
        self.assertIsNone(assign.can_assign(actor, ["user-authz:super-admin"], cat))
        self.assertIsNone(assign.can_assign(actor, ["cluster-admin"], cat))
        # its own subsystem up to superadmin
        self.assertIsNone(assign.can_assign(actor, ["d8:subsystem:iam:superadmin"], cat))
        self.assertIsNone(assign.can_assign(actor, ["d8:subsystem:iam:manager"], cat))
        # superadmin roles of another scope are not
        self.assertEqual(assign.can_assign(actor, ["d8:system:superadmin"], cat), ["d8:system:superadmin"])
        self.assertEqual(assign.can_assign(actor, ["d8:subsystem:security:superadmin"], cat),
                         ["d8:subsystem:security:superadmin"])
        self.assertEqual(assign.can_assign(actor, ["d8:subsystem:network:superadmin"], cat),
                         ["d8:subsystem:network:superadmin"])
        self.assertEqual(assign.can_assign(actor, ["d8:namespace:superadmin"], cat), ["d8:namespace:superadmin"])

    def test_system_superadmin_range_reaches_every_superadmin_role(self):
        cat = default_catalog()
        cat["d8:system:superadmin"] = entry("d8:system:superadmin", rules=[], labels=SUPER_LABELS)
        cat["d8:subsystem:network:superadmin"] = entry("d8:subsystem:network:superadmin", rules=[])
        actor = ["d8:system:superadmin"]
        for target in ["cluster-admin", "user-authz:super-admin", "d8:system:superadmin",
                       "d8:subsystem:iam:superadmin", "d8:subsystem:security:superadmin",
                       "d8:subsystem:network:superadmin",
                       "d8:namespace:superadmin"]:
            self.assertIsNone(assign.can_assign(actor, [target], cat), target)

    def test_capability_carries_no_range(self):
        # capabilities cannot be bound through a ClusterRoleBinding and carry no range: a subject
        # holding only the user-authz edit capability assigns nothing it does not cover
        cat = default_catalog()
        self.assertEqual(assign.can_assign(["d8:system-capability:user-authz:edit"], ["user-authz:user"], cat),
                         ["user-authz:user"])

    def test_empty_target_allows(self):
        self.assertIsNone(assign.can_assign([], [], default_catalog()))

    def test_emptied_superadmin_rules_are_not_covered(self):
        cat = default_catalog()
        cat["user-authz:super-admin"] = entry(
            "user-authz:super-admin", rules=[], labels=SUPER_LABELS)
        leftover = assign.can_assign(
            ["d8:manage:security:manager"], ["user-authz:super-admin"], cat)
        self.assertEqual(leftover, ["user-authz:super-admin"])

    def test_emptied_cluster_admin_rules_are_not_covered(self):
        cat = default_catalog()
        cat["cluster-admin"] = entry("cluster-admin", rules=[], labels=SUPER_LABELS)
        leftover = assign.can_assign(
            ["d8:manage:security:manager"], ["cluster-admin"], cat)
        self.assertEqual(leftover, ["cluster-admin"])

    def test_rewritten_superadmin_rules_are_not_covered(self):
        shrunk = [{"apiGroups": ["rbac.authorization.k8s.io"],
                   "resources": ["clusterroles"], "verbs": ["update"]}]
        cat = default_catalog()
        cat["d8:manage:security:manager"] = entry(
            "d8:manage:security:manager",
            rules=CAR_EDIT + USERS_EDIT + shrunk,
            labels=SECURITY_LABELS,
        )
        cat["user-authz:super-admin"] = entry(
            "user-authz:super-admin", rules=shrunk, labels=SUPER_LABELS)
        leftover = assign.can_assign(
            ["d8:manage:security:manager"], ["user-authz:super-admin"], cat)
        self.assertEqual(leftover, ["user-authz:super-admin"])

    def test_rewritten_cluster_admin_rules_are_not_covered(self):
        shrunk = [{"apiGroups": ["rbac.authorization.k8s.io"],
                   "resources": ["clusterroles"], "verbs": ["update"]}]
        cat = default_catalog()
        cat["d8:manage:security:manager"] = entry(
            "d8:manage:security:manager",
            rules=CAR_EDIT + USERS_EDIT + shrunk,
            labels=SECURITY_LABELS,
        )
        cat["cluster-admin"] = entry("cluster-admin", rules=shrunk, labels=SUPER_LABELS)
        leftover = assign.can_assign(
            ["d8:manage:security:manager"], ["cluster-admin"], cat)
        self.assertEqual(leftover, ["cluster-admin"])

    def test_missing_catalog_role_is_not_assigned_by_range(self):
        leftover = assign.can_assign(
            ["d8:manage:security:manager"],
            ["d8:manage:security:user"],
            default_catalog())
        self.assertEqual(leftover, ["d8:manage:security:user"])

    def test_security_assigns_present_security_user_by_range(self):
        cat = default_catalog()
        cat["d8:manage:security:user"] = entry("d8:manage:security:user", rules=USERS_EDIT)
        self.assertIsNone(assign.can_assign(
            ["d8:manage:security:manager"], ["d8:manage:security:user"], cat))

    def test_access_level_annotation_ignored_on_custom(self):
        cat = default_catalog()
        cat["pwn"] = entry("pwn", rules=STAR_ALL, access_level="User")
        leftover = assign.can_assign(
            ["d8:manage:security:manager"], ["pwn"], cat)
        self.assertEqual(leftover, ["pwn"])

    def test_unknown_additional_role_fail_closed(self):
        leftover = assign.can_assign(
            ["user-authz:cluster-admin"], ["cluster-write-all"], default_catalog())
        self.assertEqual(leftover, ["cluster-write-all"])

    def test_superadmin_cover_allows_disaster(self):
        self.assertIsNone(assign.can_assign(
            ["user-authz:super-admin"], ["cluster-admin"], default_catalog()))

    def test_authn_edit_does_not_assign_occupied(self):
        leftover = assign.can_assign(
            ["d8:manage:permission:module:user-authn:edit"],
            ["user-authz:super-admin"], default_catalog())
        self.assertEqual(leftover, ["user-authz:super-admin"])

    def test_platform_owned_predicate(self):
        self.assertTrue(assign.is_platform_range_role("d8:manage:security:manager"))
        self.assertTrue(assign.is_platform_range_role("user-authz:cluster-admin"))
        self.assertTrue(assign.is_platform_range_role("cluster-admin"))
        self.assertFalse(assign.is_platform_range_role("d8:custom:x"))
        self.assertFalse(assign.is_platform_range_role("pwn"))


class TestIdentityCollection(unittest.TestCase):
    def test_actor_from_crb_only(self):
        snaps = {
            assign.CAR_SNAP: [],
            assign.AR_SNAP: [],
            assign.CRB_SNAP: [{"filterResult": {
                "name": "sec",
                "role": "d8:manage:security:manager",
                "userSubjects": ["sec@corp"],
                "groupSubjects": [],
                "saSubjects": [],
            }}],
            assign.CROLE_SNAP: [],
        }
        self.assertEqual(
            assign.actor_roles({"username": "sec@corp", "groups": []}, snaps),
            ["d8:manage:security:manager"])

    def test_actor_roles_ignore_authorization_rules(self):
        snaps = {
            assign.CAR_SNAP: [],
            assign.AR_SNAP: [{"filterResult": {
                "name": "ns-admin",
                "namespace": "app",
                "accessLevel": "Admin",
                "additionalRoles": ["cluster-admin"],
                "userSubjects": ["eve@corp"],
                "groupSubjects": [],
                "saSubjects": [],
            }}],
            assign.CRB_SNAP: [],
            assign.CROLE_SNAP: [],
        }
        self.assertEqual(assign.actor_roles({"username": "eve@corp", "groups": []}, snaps), [])

    def test_target_user_includes_spec_groups(self):
        snaps = {
            assign.CAR_SNAP: [{"filterResult": {
                "name": "g",
                "accessLevel": "SuperAdmin",
                "additionalRoles": [],
                "userSubjects": [],
                "groupSubjects": ["superadmins"],
                "saSubjects": [],
            }}],
            assign.AR_SNAP: [],
            assign.CRB_SNAP: [],
            assign.CROLE_SNAP: [],
        }
        self.assertEqual(
            assign.target_user_roles(snaps, "admin@deckhouse.io", ["superadmins"]),
            ["user-authz:super-admin"])
        self.assertEqual(assign.target_user_roles(snaps, "admin@deckhouse.io", []), [])

    def test_target_email_lowercase_against_lowercase_subject(self):
        snaps = {
            assign.CAR_SNAP: [{"filterResult": {
                "name": "u",
                "accessLevel": "SuperAdmin",
                "additionalRoles": [],
                "userSubjects": ["admin@corp"],
                "groupSubjects": [],
                "saSubjects": [],
            }}],
            assign.AR_SNAP: [],
            assign.CRB_SNAP: [],
            assign.CROLE_SNAP: [],
        }
        self.assertEqual(assign.target_user_roles(snaps, "Admin@Corp"), ["user-authz:super-admin"])

    def test_exempt_groups(self):
        self.assertTrue(assign.is_exempt({"username": "x", "groups": ["system:masters"]}))
        self.assertTrue(assign.is_exempt(
            {"username": "system:serviceaccount:kube-system:foo",
             "groups": ["system:serviceaccounts:kube-system"]}))
        self.assertFalse(assign.is_exempt({"username": "eve@corp", "groups": []}))

    def test_membership_from_group_snapshot(self):
        snaps = {
            assign.USER_SNAP: [{"filterResult": {
                "name": "admin", "email": "admin@deckhouse.io", "groups": [],
            }}],
            assign.GROUP_SNAP: [{"filterResult": {
                "name": "superadmins", "members": ["admin"],
            }}],
            assign.CAR_SNAP: [],
            assign.AR_SNAP: [],
            assign.CRB_SNAP: [],
        }
        self.assertEqual(assign.membership_groups(snaps, email="admin@deckhouse.io"),
                         ["superadmins"])

    def test_membership_walks_nested_groups(self):
        snaps = {
            assign.USER_SNAP: [{"filterResult": {
                "name": "admin", "email": "admin@deckhouse.io", "groups": [],
            }}],
            assign.GROUP_SNAP: [
                {"filterResult": {
                    "name": "inner",
                    "members": [{"kind": "User", "name": "admin"}],
                }},
                {"filterResult": {
                    "name": "superadmins",
                    "members": [{"kind": "Group", "name": "inner"}],
                }},
            ],
            assign.CAR_SNAP: [],
            assign.AR_SNAP: [],
            assign.CRB_SNAP: [],
        }
        self.assertEqual(assign.membership_groups(snaps, email="admin@deckhouse.io"),
                         ["inner", "superadmins"])

    def test_membership_nested_group_cycle_stops(self):
        snaps = {
            assign.GROUP_SNAP: [
                {"filterResult": {
                    "name": "a",
                    "members": [{"kind": "Group", "name": "b"},
                                {"kind": "User", "name": "admin"}],
                }},
                {"filterResult": {
                    "name": "b",
                    "members": [{"kind": "Group", "name": "a"}],
                }},
            ],
        }
        self.assertEqual(assign.groups_containing_user(snaps, "admin"), ["a", "b"])

    def test_range_ignores_forged_can_assign_labels_without_heritage(self):
        cat = default_catalog()
        cat["d8:manage:pwned:manager"] = entry(
            "d8:manage:pwned:manager", rules=[], labels=SUPER_LABELS, heritage=False)
        rng = assign.actor_range(["d8:manage:pwned:manager"], cat)
        self.assertIsNone(rng.basic_max)
        self.assertIsNone(rng.max_level)

    def test_user_record_name_does_not_fallback_to_email(self):
        snaps = {
            assign.USER_SNAP: [
                {"filterResult": {"name": "other", "email": "eve@corp", "groups": ["superadmins"]}},
                {"filterResult": {"name": "eve", "email": "eve-real@corp", "groups": []}},
            ],
        }
        rec = assign.user_record(snaps, name="eve", email="eve@corp")
        self.assertEqual(rec["name"], "eve")
        self.assertEqual(rec["email"], "eve-real@corp")
        self.assertIsNone(assign.user_record(snaps, name="missing", email="eve@corp"))
        self.assertEqual(assign.user_record(snaps, email="eve@corp")["name"], "other")


GITOPS = "system:serviceaccount:gitops:deployer"
GITOPS_INFO = {"username": GITOPS, "groups": ["system:serviceaccounts", "system:serviceaccounts:gitops"]}


def car_fr(name, *, users=(), groups=(), sas=(), access_level="", additional_roles=(),
           namespace_selector=None, limit_namespaces=(), allow_system=False):
    return {"filterResult": {
        "name": name,
        "accessLevel": access_level,
        "additionalRoles": list(additional_roles),
        "namespaceSelector": namespace_selector,
        "limitNamespaces": list(limit_namespaces),
        "allowAccessToSystemNamespaces": allow_system,
        "userSubjects": list(users),
        "groupSubjects": list(groups),
        "saSubjects": list(sas),
    }}


def crb_fr(name, role, *, users=(), groups=(), sas=()):
    return {"filterResult": {
        "name": name,
        "role": role,
        "userSubjects": list(users),
        "groupSubjects": list(groups),
        "saSubjects": list(sas),
    }}


def mt_state(enabled):
    """The multi-tenancy state snapshot, with None for a missing ConfigMap."""
    return [] if enabled is None else [{"filterResult": {"enableMultiTenancy": enabled}}]


def assign_snaps(cars=(), crbs=(), multitenancy=True):
    return {
        assign.CAR_SNAP: list(cars),
        assign.AR_SNAP: [],
        assign.CRB_SNAP: list(crbs),
        assign.CROLE_SNAP: [],
        assign.MT_STATE_SNAP: mt_state(multitenancy),
    }


def open_car(name="admins", *, allow_system=True, **kwargs):
    """A rule granting cluster-admin to ops@corp, and the binding user-authz-controller renders for it."""
    car = car_fr(name, users=["ops@corp"], access_level="User", additional_roles=["cluster-admin"],
                 allow_system=allow_system, **kwargs)
    crb = crb_fr(f"user-authz:{name}:additional-role:cluster-admin", "cluster-admin", users=["ops@corp"])
    return car, crb


OPS_INFO = {"username": "ops@corp", "groups": []}


class TestFullAccess(unittest.TestCase):
    def full_access(self, snaps, info=None, cat=None):
        return assign.actor_has_full_access(info or GITOPS_INFO, snaps, cat or default_catalog())

    def test_namespace_limited_car(self):
        limited = assign.car_is_namespace_limited
        limits = {
            "limitNamespaces": {"limit_namespaces": ["app-.*"]},
            "labelSelector": {"namespace_selector": {"labelSelector": {"matchLabels": {"team": "a"}}}},
            "matchAny": {"namespace_selector": {"matchAny": True}},
            "empty selector": {"namespace_selector": {}},
        }
        for multitenancy in (True, False, None):
            for name, limit in limits.items():
                for allow_system in (True, False):
                    with self.subTest(limit=name, allow_system=allow_system, multitenancy=multitenancy):
                        fr = car_fr("limited", allow_system=allow_system, **limit)["filterResult"]
                        self.assertTrue(limited(fr, multitenancy=multitenancy))
            with self.subTest(limit="none", multitenancy=multitenancy):
                fr = car_fr("open", allow_system=True)["filterResult"]
                self.assertFalse(limited(fr, multitenancy=multitenancy))
        # The authorization webhook keeps a rule out of the system namespaces only with multi-tenancy on,
        # and an unknown state counts as on.
        self.assertTrue(limited(car_fr("no-system")["filterResult"], multitenancy=True))
        self.assertFalse(limited(car_fr("no-system")["filterResult"], multitenancy=False))
        self.assertTrue(limited(car_fr("no-system")["filterResult"], multitenancy=None))

    def test_limit_that_covers_every_namespace_still_counts(self):
        # The check does not read the patterns on purpose, so a rule that reaches every namespace
        # through limitNamespaces errs on the strict side.
        for pattern in (".*", "^.*$", ".+"):
            with self.subTest(pattern=pattern):
                fr = car_fr("all", allow_system=True, limit_namespaces=[pattern])["filterResult"]
                self.assertTrue(assign.car_is_namespace_limited(fr, multitenancy=True))

    def test_multitenancy_state(self):
        self.assertIs(assign.multitenancy_state(assign_snaps(multitenancy=True)), True)
        self.assertIs(assign.multitenancy_state(assign_snaps(multitenancy=False)), False)
        self.assertIsNone(assign.multitenancy_state(assign_snaps(multitenancy=None)))
        self.assertIsNone(assign.multitenancy_state({}))
        self.assertIsNone(assign.multitenancy_state(
            {assign.MT_STATE_SNAP: [{"filterResult": {"enableMultiTenancy": None}}]}))

    def test_full_access_by_multitenancy_state(self):
        # The state ConfigMap says "true" or "false", or is missing. A missing one, for example
        # before the chart has rendered it, counts a rule without allowAccessToSystemNamespaces
        # as limited, as with multi-tenancy on.
        for multitenancy, allow_system, expected in (
                (True, True, True), (True, False, False),
                (False, True, True), (False, False, True),
                (None, True, True), (None, False, False)):
            with self.subTest(multitenancy=multitenancy, allow_system=allow_system):
                car, crb = open_car(allow_system=allow_system)
                snaps = assign_snaps(cars=[car], crbs=[crb], multitenancy=multitenancy)
                self.assertIs(self.full_access(snaps, OPS_INFO), expected)

    def test_cluster_admin_crb_is_full_access(self):
        snaps = assign_snaps(crbs=[crb_fr("gitops", "cluster-admin", sas=["gitops:deployer"])])
        self.assertTrue(self.full_access(snaps))

    def test_cluster_admin_crb_on_a_group_is_full_access(self):
        snaps = assign_snaps(crbs=[crb_fr("platform", "cluster-admin", groups=["platform"])])
        self.assertTrue(self.full_access(snaps, {"username": "ops@corp", "groups": ["platform"]}))

    def test_car_without_namespace_limits_is_full_access(self):
        car, crb = open_car()
        self.assertTrue(self.full_access(assign_snaps(cars=[car], crbs=[crb]), OPS_INFO))

    def test_car_counts_only_through_the_bindings_it_renders(self):
        # user-authz-controller renders nothing for a rule it refuses, for example one whose
        # additionalRoles apiGroup is not rbac.authorization.k8s.io, and nothing yet for a new rule.
        car, _ = open_car()
        self.assertFalse(self.full_access(assign_snaps(cars=[car]), OPS_INFO))

    def test_car_kept_out_of_system_namespaces_is_not_full_access(self):
        car, crb = open_car(allow_system=False)
        self.assertFalse(self.full_access(assign_snaps(cars=[car], crbs=[crb]), OPS_INFO))

    def test_car_without_system_namespaces_is_full_access_without_multitenancy(self):
        # Without multi-tenancy the authorization webhook is not installed and the rule reaches every
        # namespace; multitenancy.py refuses allowAccessToSystemNamespaces, so no rule can set it.
        car, crb = open_car(allow_system=False)
        self.assertTrue(self.full_access(assign_snaps(cars=[car], crbs=[crb], multitenancy=False), OPS_INFO))

    def test_limited_car_is_not_full_access_without_multitenancy(self):
        car, crb = open_car(limit_namespaces=["app-.*"])
        self.assertFalse(self.full_access(assign_snaps(cars=[car], crbs=[crb], multitenancy=False), OPS_INFO))

    def test_car_with_limit_namespaces_is_not_full_access(self):
        snaps = assign_snaps(
            cars=[car_fr("limited", sas=["gitops:deployer"], access_level="User",
                         additional_roles=["cluster-admin"], limit_namespaces=["app-.*"])],
            crbs=[
                crb_fr("user-authz:limited:additional-role:cluster-admin", "cluster-admin",
                       sas=["gitops:deployer"]),
                crb_fr("user-authz:limited:user", "user-authz:user", sas=["gitops:deployer"]),
            ])
        self.assertFalse(self.full_access(snaps))

    def test_car_with_namespace_selector_is_not_full_access(self):
        snaps = assign_snaps(
            cars=[car_fr("selected", groups=["platform"], additional_roles=["cluster-admin"],
                         namespace_selector={"labelSelector": {"matchLabels": {"team": "a"}}})],
            crbs=[crb_fr("user-authz:selected:additional-role:cluster-admin", "cluster-admin",
                         groups=["platform"])])
        self.assertFalse(self.full_access(snaps, {"username": "ops@corp", "groups": ["platform"]}))

    def test_plain_crb_counts_next_to_a_limited_car(self):
        snaps = assign_snaps(
            cars=[car_fr("limited", sas=["gitops:deployer"], additional_roles=["cluster-admin"],
                         limit_namespaces=["app-.*"])],
            crbs=[
                crb_fr("user-authz:limited:additional-role:cluster-admin", "cluster-admin",
                       sas=["gitops:deployer"]),
                crb_fr("gitops", "cluster-admin", sas=["gitops:deployer"]),
            ])
        self.assertTrue(self.full_access(snaps))

    def test_limited_car_does_not_hide_bindings_of_another_rule(self):
        snaps = assign_snaps(
            cars=[car_fr("limited", sas=["gitops:deployer"], limit_namespaces=["app-.*"])],
            crbs=[crb_fr("user-authz:limited-open:additional-role:cluster-admin", "cluster-admin",
                         sas=["gitops:deployer"])])
        self.assertTrue(self.full_access(snaps))

    def test_rules_short_of_everything_are_not_full_access(self):
        cat = default_catalog()
        cat["read-everything"] = entry("read-everything", rules=[
            {"apiGroups": ["*"], "resources": ["*"], "verbs": ["get", "list", "watch"]},
            {"nonResourceURLs": ["*"], "verbs": ["*"]},
        ])
        for role in ("user-authz:cluster-admin", "d8:manage:security:manager", "read-everything"):
            with self.subTest(role=role):
                snaps = assign_snaps(crbs=[crb_fr("b", role, sas=["gitops:deployer"])])
                self.assertFalse(self.full_access(snaps, cat=cat))

    def test_full_access_adds_up_over_bindings(self):
        cat = default_catalog()
        cat["non-resource-all"] = entry("non-resource-all", rules=[{"nonResourceURLs": ["*"], "verbs": ["*"]}])
        snaps = assign_snaps(crbs=[
            crb_fr("resources", "user-authz:cluster-admin", sas=["gitops:deployer"]),
            crb_fr("urls", "non-resource-all", groups=["system:serviceaccounts:gitops"]),
        ])
        self.assertTrue(self.full_access(snaps, cat=cat))

    def test_bindings_of_others_do_not_count(self):
        snaps = assign_snaps(
            cars=[car_fr("admins", users=["ops@corp"], additional_roles=["cluster-admin"])],
            crbs=[crb_fr("platform", "cluster-admin", groups=["platform"], sas=["gitops:other"])])
        self.assertFalse(self.full_access(snaps))

    def test_role_missing_from_catalog_is_not_full_access(self):
        cat = default_catalog()
        del cat["cluster-admin"]
        snaps = assign_snaps(crbs=[crb_fr("gitops", "cluster-admin", sas=["gitops:deployer"])])
        self.assertFalse(self.full_access(snaps, cat=cat))

    def test_full_access_is_the_superadmin_range(self):
        self.assertEqual(
            assign.actor_range([], default_catalog(), full_access=True),
            assign.AssignRange(basic_max="SuperAdmin", scope="system", subsystems=(),
                               max_level="superadmin"))

    def test_full_access_assigns_disaster_roles(self):
        actor = ["cluster-admin"]
        cat = default_catalog()
        for target in ("user-authz:super-admin", "cluster-admin", "d8:system:superadmin",
                       "d8:subsystem:security:superadmin"):
            with self.subTest(target=target):
                self.assertEqual(assign.can_assign(actor, [target], cat), [target])
                self.assertIsNone(assign.can_assign(actor, [target], cat, full_access=True))

    def test_project_role_bindings_are_not_cluster_wide(self):
        snaps = assign_snaps()
        snaps[assign.CPRB_SNAP] = [crb_fr("team", "cluster-admin", sas=["gitops:deployer"])]
        snaps[assign.PRB_SNAP] = [crb_fr("ns", "cluster-admin", sas=["gitops:deployer"])]
        self.assertFalse(self.full_access(snaps))

    def test_full_access_assigns_a_role_absent_from_catalog(self):
        cat = default_catalog()
        self.assertEqual(assign.can_assign(["cluster-admin"], ["gone:role"], cat), ["gone:role"])
        self.assertIsNone(assign.can_assign(["cluster-admin"], ["gone:role"], cat, full_access=True))


class TestUnknownRoles(unittest.TestCase):
    def test_role_absent_from_catalog_is_leftover_below_superadmin(self):
        cat = default_catalog()
        self.assertEqual(assign.can_assign(["user-authz:cluster-admin"], ["gone:role"], cat),
                         ["gone:role"])
        self.assertEqual(assign.can_assign(["d8:manage:all:manager"], ["gone:role"], cat),
                         ["gone:role"])

    def test_superadmin_range_covers_a_role_absent_from_catalog(self):
        # A ClusterRoleBinding outliving its ClusterRole still names a human
        # subject; that must not lock SuperAdmin out of every open provider.
        cat = default_catalog()
        self.assertIsNone(assign.can_assign(["user-authz:super-admin"], ["gone:role"], cat))
        self.assertIsNone(assign.can_assign(["cluster-admin"], ["gone:role", "user-authz:super-admin"], cat,
                                            full_access=True))

    def test_forged_superadmin_range_does_not_cover_unknown_roles(self):
        cat = default_catalog()
        cat["d8:system:pwned"] = entry("d8:system:pwned", rules=[], labels=SUPER_LABELS, heritage=False)
        self.assertEqual(assign.can_assign(["d8:system:pwned"], ["gone:role"], cat), ["gone:role"])


class TestTargetOwnership(unittest.TestCase):
    """A level is read off a target role only when the platform installed it (review #14)."""

    def test_rbacv2_target_without_heritage_is_leftover_inside_range(self):
        cat = default_catalog()
        cat["d8:manage:networking:user"] = entry("d8:manage:networking:user", rules=STAR, heritage=False)
        actor = ["d8:manage:security:manager"]
        cat["d8:manage:security:manager"] = entry("d8:manage:security:manager", rules=CAR_EDIT, labels={
            "can-assign-basic-max": "ClusterAdmin", "can-assign-scope": "subsystem",
            "can-assign-subsystem": "networking", "can-assign-max-level": "admin"})
        self.assertEqual(assign.can_assign(actor, ["d8:manage:networking:user"], cat),
                         ["d8:manage:networking:user"])
        cat["d8:manage:networking:user"] = entry("d8:manage:networking:user", rules=STAR)
        self.assertIsNone(assign.can_assign(actor, ["d8:manage:networking:user"], cat))

    def test_basic_annotation_without_heritage_is_leftover_inside_range(self):
        cat = default_catalog()
        cat["d8:x"] = entry("d8:x", rules=STAR, access_level="User", heritage=False)
        cat["editor-range"] = entry("editor-range", rules=CAR_EDIT, labels={"can-assign-basic-max": "Editor"})
        # the actor's own range label is honoured only on platform names; use a real one
        cat["user-authz:editor"] = entry("user-authz:editor", rules=CAR_EDIT, labels={"can-assign-basic-max": "Editor"})
        actor = ["user-authz:editor"]
        self.assertEqual(assign.can_assign(actor, ["d8:x"], cat), ["d8:x"])
        cat["d8:x"] = entry("d8:x", rules=STAR, access_level="User")
        self.assertIsNone(assign.can_assign(actor, ["d8:x"], cat))

    def test_ladder_name_without_heritage_is_leftover(self):
        # Rules the actor does not cover, so range is the only way in; the ladder
        # name alone must not open it.
        cat = default_catalog()
        cat["user-authz:user"] = entry("user-authz:user", rules=STAR_ALL, heritage=False)
        self.assertEqual(assign.can_assign(["user-authz:cluster-admin"], ["user-authz:user"], cat),
                         ["user-authz:user"])
        cat["user-authz:user"] = entry("user-authz:user", rules=STAR_ALL)
        self.assertIsNone(assign.can_assign(["user-authz:cluster-admin"], ["user-authz:user"], cat))

    def test_forged_high_level_still_hits_disaster_first(self):
        cat = default_catalog()
        cat["d8:manage:all:superadmin"] = entry("d8:manage:all:superadmin", rules=[], heritage=False)
        self.assertEqual(assign.can_assign(["user-authz:cluster-admin"], ["d8:manage:all:superadmin"], cat),
                         ["d8:manage:all:superadmin"])
        self.assertIsNone(assign.can_assign(["user-authz:super-admin"], ["d8:manage:all:superadmin"], cat))

    def test_basic_level_of_requires_ownership(self):
        self.assertIsNone(assign.basic_level_of("user-authz:editor", None))
        self.assertIsNone(assign.basic_level_of("user-authz:editor", entry("user-authz:editor", heritage=False)))
        self.assertEqual(assign.basic_level_of("user-authz:editor", entry("user-authz:editor")), "Editor")
        self.assertIsNone(assign.basic_level_of("d8:x", entry("d8:x", access_level="User", heritage=False)))
        self.assertEqual(assign.basic_level_of("d8:x", entry("d8:x", access_level="User")), "User")

    def test_custom_aggregate_stands_for_its_level(self):
        # Every ClusterAuthorizationRule below SuperAdmin also binds user-authz:<level>:custom.
        self.assertEqual(assign.basic_level_of("user-authz:editor:custom", entry("user-authz:editor:custom")), "Editor")
        self.assertEqual(assign.basic_level_of("user-authz:privileged-user:custom",
                                               entry("user-authz:privileged-user:custom")), "PrivilegedUser")
        self.assertEqual(assign.basic_level_of("user-authz:cluster-admin:custom",
                                               entry("user-authz:cluster-admin:custom")), "ClusterAdmin")
        self.assertIsNone(assign.basic_level_of("user-authz:editor:custom",
                                                entry("user-authz:editor:custom", heritage=False)))
        self.assertIsNone(assign.basic_level_of("user-authz:super-admin:custom",
                                                entry("user-authz:super-admin:custom")))

    def test_range_assigner_reaches_the_custom_aggregate_of_a_rule(self):
        # The identity a DexProvider or a UserOperation targets carries both bindings of its rule.
        manager = "d8:subsystem:iam:manager"
        targets = ["user-authz:editor", "user-authz:editor:custom"]
        for rules in ([], [{"apiGroups": ["example.io"], "resources": ["widgets"], "verbs": ["get"]}]):
            with self.subTest(rules=rules):
                cat = default_catalog()
                cat["user-authz:editor"] = entry("user-authz:editor")
                cat["user-authz:editor:custom"] = entry("user-authz:editor:custom", rules=rules)
                self.assertIsNone(assign.can_assign([manager], targets, cat))

    def test_custom_aggregate_above_the_range_is_leftover(self):
        cat = default_catalog()
        cat["d8:x:editor-assigner"] = entry("d8:x:editor-assigner", labels={"can-assign-basic-max": "Editor"})
        cat["user-authz:admin:custom"] = entry("user-authz:admin:custom")
        cat["user-authz:editor:custom"] = entry("user-authz:editor:custom")
        self.assertEqual(assign.can_assign(["d8:x:editor-assigner"], ["user-authz:admin:custom"], cat),
                         ["user-authz:admin:custom"])
        self.assertIsNone(assign.can_assign(["d8:x:editor-assigner"], ["user-authz:editor:custom"], cat))

    def test_forged_custom_aggregate_is_leftover(self):
        cat = default_catalog()
        cat["user-authz:editor:custom"] = entry("user-authz:editor:custom", heritage=False)
        self.assertEqual(assign.can_assign(["d8:subsystem:iam:manager"], ["user-authz:editor:custom"], cat),
                         ["user-authz:editor:custom"])


# --- DexProvider: identity space -> targets (specs/002-dexprovider-identity-gate) ---

def car(name, level, users=(), groups=(), additional=()):
    return {"filterResult": {
        "name": name, "accessLevel": level, "additionalRoles": list(additional),
        "userSubjects": list(users), "groupSubjects": list(groups), "saSubjects": [],
    }}


def crb(name, role, users=(), groups=()):
    return {"filterResult": {
        "name": name, "role": role,
        "userSubjects": list(users), "groupSubjects": list(groups), "saSubjects": [],
    }}


def dex_snaps():
    return {
        assign.CAR_SNAP: [
            car("super", "SuperAdmin", users=["root@corp"], groups=["superadmins"]),
            car("cadmins", "ClusterAdmin", users=["alice@corp"]),
            car("boss", "Editor", users=["Boss@Contractor.Example"]),
            car("trap", "SuperAdmin", groups=["gate-trap"]),
            car("parent-super", "SuperAdmin", groups=["parent"]),
        ],
        assign.AR_SNAP: [{"filterResult": {
            "name": "ns-admin", "namespace": "app", "accessLevel": "SuperAdmin",
            "additionalRoles": [], "userSubjects": ["dev@contractor.example"],
            "groupSubjects": [], "saSubjects": [],
        }}],
        assign.CRB_SNAP: [
            crb("sa-binding", "user-authz:user", users=["system:serviceaccount:d8-system:x"]),
            crb("masters", "cluster-admin", groups=["system:masters"]),
            crb("devs-view", "d8:manage:security:viewer", groups=["devs"]),
        ],
        assign.CROLE_SNAP: [],
        assign.USER_SNAP: [],
        assign.GROUP_SNAP: [{"filterResult": {
            "name": "parent", "members": [{"kind": "Group", "name": "child"}],
        }}],
    }


def oidc(**extra):
    spec = {"type": "OIDC", "displayName": "corp",
            "oidc": {"issuer": "https://idp", "clientID": "a", "clientSecret": "s",
                     "scopes": ["openid", "email", "groups"]}}
    for k, v in extra.items():
        if k in ("allowedIdentities", "tokenExchange", "groupPrefix"):
            spec[k] = v
        else:
            spec["oidc"][k] = v
    return spec


class TestDexIdentityFilters(unittest.TestCase):
    def test_email_axis_open_without_block(self):
        self.assertIsNone(assign.dex_email_filter(oidc()))

    def test_email_axis_open_with_empty_lists(self):
        self.assertIsNone(assign.dex_email_filter(
            oidc(allowedIdentities={"emails": [], "emailDomains": []})))

    def test_email_filter_lowercases_and_splits_axes(self):
        emails, domains = assign.dex_email_filter(oidc(allowedIdentities={
            "emails": ["Alice@Corp", " bob@corp "], "emailDomains": ["Contractor.Example"]}))
        self.assertEqual(emails, frozenset({"alice@corp", "bob@corp"}))
        self.assertEqual(domains, frozenset({"contractor.example"}))

    def test_email_filter_ignores_non_strings(self):
        emails, domains = assign.dex_email_filter(oidc(allowedIdentities={
            "emails": ["a@corp", 5, None, ""], "emailDomains": [{"x": 1}]}))
        self.assertEqual(emails, frozenset({"a@corp"}))
        self.assertEqual(domains, frozenset())

    def test_group_axis_open_for_ldap(self):
        self.assertIsNone(assign.dex_group_filter({"type": "LDAP", "ldap": {"host": "x"}}))

    def test_group_axis_open_for_oidc_without_allowed_groups(self):
        self.assertIsNone(assign.dex_group_filter(oidc()))

    def test_group_axis_closed_by_oidc_allowed_groups(self):
        self.assertEqual(assign.dex_group_filter(oidc(allowedGroups=["devs", "ops"])),
                         frozenset({"devs", "ops"}))

    def test_group_axis_closed_by_gitlab_and_crowd_groups(self):
        self.assertEqual(assign.dex_group_filter(
            {"type": "Gitlab", "gitlab": {"groups": ["g1"]}}), frozenset({"g1"}))
        self.assertEqual(assign.dex_group_filter(
            {"type": "Crowd", "crowd": {"groups": ["c1"]}}), frozenset({"c1"}))

    def test_group_axis_bitbucket_teams_unless_team_groups(self):
        self.assertEqual(assign.dex_group_filter(
            {"type": "BitbucketCloud", "bitbucketCloud": {"teams": ["t1"]}}), frozenset({"t1"}))
        self.assertIsNone(assign.dex_group_filter(
            {"type": "BitbucketCloud",
             "bitbucketCloud": {"teams": ["t1"], "includeTeamGroups": True}}))

    def test_group_axis_github_needs_teams_on_every_org(self):
        closed = {"type": "Github", "github": {"orgs": [
            {"name": "acme", "teams": ["dev", "ops"]}, {"name": "lab", "teams": ["x"]}]}}
        self.assertEqual(assign.dex_group_filter(closed),
                         frozenset({"acme:dev", "acme:ops", "lab:x"}))
        open_org = {"type": "Github", "github": {"orgs": [
            {"name": "acme", "teams": ["dev"]}, {"name": "lab"}]}}
        self.assertIsNone(assign.dex_group_filter(open_org))
        self.assertIsNone(assign.dex_group_filter({"type": "Github", "github": {"orgs": []}}))

    def test_group_axis_saml_needs_filter_groups(self):
        self.assertIsNone(assign.dex_group_filter(
            {"type": "SAML", "saml": {"allowedGroups": ["a"]}}))
        self.assertEqual(assign.dex_group_filter(
            {"type": "SAML", "saml": {"allowedGroups": ["a"], "filterGroups": True}}),
            frozenset({"a"}))

    def test_group_axis_universal_block(self):
        self.assertEqual(assign.dex_group_filter(
            {"type": "LDAP", "ldap": {}, "allowedIdentities": {"groups": ["g"]}}),
            frozenset({"g"}))

    def test_group_axis_universal_intersects_connector_filter(self):
        spec = oidc(allowedGroups=["devs", "ops"], allowedIdentities={"groups": ["ops", "qa"]})
        self.assertEqual(assign.dex_group_filter(spec), frozenset({"ops"}))


def crowd(**extra):
    spec = {"type": "Crowd", "displayName": "crowd",
            "crowd": {"baseURL": "https://crowd", "clientID": "a", "clientSecret": "s"}}
    for k, v in extra.items():
        if k == "allowedIdentities":
            spec["allowedIdentities"] = v
        else:
            spec["crowd"][k] = v
    return spec


class TestDexBasicAuthFilters(unittest.TestCase):
    # basic-auth-proxy checks an OIDC or a Crowd password with the provider itself:
    # dex and its allowedIdentities are not on that path (card 71728749).
    CLOSED = {"emails": ["alice@corp"], "groups": ["devs"]}

    def test_oidc_basic_auth_opens_both_axes(self):
        spec = oidc(enableBasicAuth=True, allowedGroups=["devs"], allowedIdentities=self.CLOSED)
        self.assertIsNone(assign.dex_email_filter(spec))
        self.assertIsNone(assign.dex_group_filter(spec))

    def test_oidc_without_basic_auth_keeps_its_limits(self):
        spec = oidc(enableBasicAuth=False, allowedGroups=["devs"], allowedIdentities=self.CLOSED)
        self.assertIsNotNone(assign.dex_email_filter(spec))
        self.assertEqual(assign.dex_group_filter(spec), frozenset({"devs"}))

    def test_crowd_basic_auth_keeps_only_crowd_groups(self):
        spec = crowd(enableBasicAuth=True, groups=["devs", "ops"], allowedIdentities=self.CLOSED)
        self.assertIsNone(assign.dex_email_filter(spec))
        self.assertEqual(assign.dex_group_filter(spec), frozenset({"devs", "ops"}))

    def test_crowd_basic_auth_without_crowd_groups_opens_the_group_axis(self):
        self.assertIsNone(assign.dex_group_filter(crowd(enableBasicAuth=True, allowedIdentities=self.CLOSED)))

    def test_ldap_basic_auth_goes_through_dex(self):
        spec = {"type": "LDAP", "ldap": {"host": "x", "enableBasicAuth": True},
                "allowedIdentities": self.CLOSED}
        self.assertEqual(assign.dex_email_filter(spec), (frozenset({"alice@corp"}), frozenset()))
        self.assertEqual(assign.dex_group_filter(spec), frozenset({"devs"}))

    def test_flag_of_another_connector_is_ignored(self):
        # the basic-auth-proxy template reads enableBasicAuth of the block of the type only
        spec = {"type": "LDAP", "ldap": {"host": "x"}, "oidc": {"enableBasicAuth": True},
                "allowedIdentities": self.CLOSED}
        self.assertIsNotNone(assign.dex_email_filter(spec))


class TestDexGroupPrefix(unittest.TestCase):
    """The prefix goes in front of every group the provider asserts: the groups it can reach are those with it."""

    CLOSED_EMAIL = {"emailDomains": ["nobody.example"]}

    def snaps(self):
        snaps = dex_snaps()
        snaps[assign.CAR_SNAP] = list(snaps[assign.CAR_SNAP]) + [
            car("corp-ops", "Editor", groups=["corp:ops"]),
            car("corp-trap", "SuperAdmin", groups=["corp:gate-trap"]),
            car("system-prefixed", "SuperAdmin", groups=["system:corp:x"]),
        ]
        return snaps

    def test_no_prefix_changes_nothing(self):
        self.assertEqual(assign.dex_group_prefix(oidc()), "")
        self.assertIsNone(assign.dex_group_filter(oidc()))
        self.assertEqual(assign.dex_group_filter(oidc(allowedGroups=["devs"])), frozenset({"devs"}))

    def test_prefix_is_read(self):
        self.assertEqual(assign.dex_group_prefix(oidc(groupPrefix="corp:")), "corp:")
        self.assertEqual(assign.dex_group_prefix({"type": "LDAP", "groupPrefix": "ldap:"}), "ldap:")

    def test_prefix_that_is_no_string_is_none(self):
        self.assertEqual(assign.dex_group_prefix(oidc(groupPrefix=5)), "")

    def test_open_group_axis_stays_open_with_a_prefix(self):
        self.assertIsNone(assign.dex_group_filter(oidc(groupPrefix="corp:")))

    def test_connector_filter_gets_the_prefix(self):
        self.assertEqual(assign.dex_group_filter(oidc(groupPrefix="corp:", allowedGroups=["devs", "corp:ops"])),
                         frozenset({"corp:devs", "corp:ops"}))

    def test_universal_list_names_the_groups_of_the_tokens(self):
        spec = oidc(groupPrefix="corp:", allowedIdentities={"groups": ["corp:devs"]})
        self.assertEqual(assign.dex_group_filter(spec), frozenset({"corp:devs"}))

    def test_universal_list_without_the_prefix_matches_nothing(self):
        # dex puts the prefix in front before it compares, so "devs" can never be asserted
        spec = oidc(groupPrefix="corp:", allowedIdentities={"groups": ["devs"]})
        self.assertEqual(assign.dex_group_filter(spec), frozenset())

    def test_universal_list_and_connector_filter_intersect_with_the_prefix(self):
        spec = oidc(groupPrefix="corp:", allowedGroups=["devs", "ops"],
                    allowedIdentities={"groups": ["corp:ops", "corp:qa"]})
        self.assertEqual(assign.dex_group_filter(spec), frozenset({"corp:ops"}))

    def test_basic_auth_of_oidc_ignores_the_prefix(self):
        # basic-auth-proxy passes the groups as they are
        spec = oidc(groupPrefix="corp:", enableBasicAuth=True)
        self.assertEqual(assign.dex_group_prefix(spec), "")
        self.assertIsNone(assign.dex_group_filter(spec))

    def test_open_group_axis_reaches_only_the_groups_with_the_prefix(self):
        targets = assign.dex_target_roles(
            oidc(groupPrefix="corp:", allowedIdentities=self.CLOSED_EMAIL), self.snaps())
        self.assertEqual(sorted(targets), ["user-authz:editor", "user-authz:super-admin"])
        # the grants of groups of another namespace are out of reach: superadmins, gate-trap, devs
        without = assign.dex_target_roles(oidc(allowedIdentities=self.CLOSED_EMAIL), self.snaps())
        self.assertIn("d8:manage:security:viewer", without)
        self.assertNotIn("d8:manage:security:viewer", targets)

    def test_prefix_leaves_the_email_axis_alone(self):
        targets = assign.dex_target_roles(oidc(groupPrefix="corp:"), self.snaps())
        self.assertIn("user-authz:cluster-admin", targets)
        self.assertIn("user-authz:super-admin", targets)

    def test_group_of_the_gate_trap_is_out_of_reach_with_a_prefix(self):
        spec = oidc(groupPrefix="corp:", allowedIdentities={"emailDomains": ["nobody.example"], "groups": ["gate-trap"]})
        self.assertEqual(assign.dex_target_roles(spec, self.snaps()), [])

    def test_prefixed_group_of_the_gate_trap_is_reachable(self):
        spec = oidc(groupPrefix="corp:",
                    allowedIdentities={"emailDomains": ["nobody.example"], "groups": ["corp:gate-trap"]})
        self.assertEqual(assign.dex_target_roles(spec, self.snaps()), ["user-authz:super-admin"])

    def test_connector_filter_names_the_group_of_the_identity_provider(self):
        spec = oidc(groupPrefix="corp:", allowedGroups=["gate-trap"],
                    allowedIdentities={"emailDomains": ["nobody.example"]})
        self.assertEqual(assign.dex_target_roles(spec, self.snaps()), ["user-authz:super-admin"])

    def test_system_prefixed_group_is_never_reachable(self):
        spec = oidc(groupPrefix="system:corp:", allowedIdentities={"emailDomains": ["nobody.example"]})
        self.assertEqual(assign.dex_target_roles(spec, self.snaps()), [])

    def test_changing_the_prefix_is_not_a_benign_update(self):
        old = oidc(groupPrefix="corp:", allowedIdentities={"groups": ["corp:devs"]})
        new = oidc(groupPrefix="other:", allowedIdentities={"groups": ["corp:devs"]})
        self.assertFalse(assign.dex_benign_update(old, new))

    def test_adding_a_prefix_is_not_a_benign_update(self):
        self.assertFalse(assign.dex_benign_update(oidc(), oidc(groupPrefix="corp:")))

    def test_narrowing_with_a_prefix_is_a_benign_update(self):
        old = oidc(groupPrefix="corp:", allowedIdentities={"groups": ["corp:devs", "corp:ops"]})
        new = oidc(groupPrefix="corp:", allowedIdentities={"groups": ["corp:devs"]})
        self.assertTrue(assign.dex_benign_update(old, new))


class TestDexTargetRoles(unittest.TestCase):
    def test_open_provider_targets_every_human_grant(self):
        targets = assign.dex_target_roles({"type": "LDAP", "ldap": {"host": "x"}}, dex_snaps())
        self.assertIn("user-authz:super-admin", targets)
        self.assertIn("user-authz:cluster-admin", targets)
        self.assertIn("user-authz:editor", targets)
        self.assertIn("d8:manage:security:viewer", targets)

    def test_open_provider_skips_system_prefixed_subjects(self):
        # kube-apiserver refuses OIDC usernames and groups with the system: prefix,
        # so no provider can assert them.
        targets = assign.dex_target_roles({"type": "LDAP", "ldap": {"host": "x"}}, dex_snaps())
        self.assertNotIn("user-authz:user", targets)
        self.assertNotIn("cluster-admin", targets)

    def test_groups_closed_email_open_still_reaches_user_grants(self):
        targets = assign.dex_target_roles(oidc(allowedGroups=["devs"]), dex_snaps())
        self.assertIn("user-authz:super-admin", targets)
        self.assertIn("d8:manage:security:viewer", targets)
        self.assertNotIn("cluster-admin", targets)

    def test_email_closed_groups_open_still_reaches_group_grants(self):
        targets = assign.dex_target_roles(
            oidc(allowedIdentities={"emailDomains": ["contractor.example"]}), dex_snaps())
        self.assertIn("user-authz:editor", targets)
        self.assertIn("user-authz:super-admin", targets)
        self.assertNotIn("user-authz:cluster-admin", targets)

    def test_both_closed_targets_only_listed_identities(self):
        targets = assign.dex_target_roles(oidc(
            allowedIdentities={"emailDomains": ["contractor.example"], "groups": ["devs"]}),
            dex_snaps())
        self.assertEqual(sorted(targets),
                         ["d8:manage:security:viewer", "user-authz:admin", "user-authz:editor"])

    def test_namespaced_rule_is_capped_at_admin(self):
        targets = assign.dex_target_roles(oidc(
            allowedIdentities={"emails": ["dev@contractor.example"], "groups": ["none"]}),
            dex_snaps())
        self.assertEqual(targets, ["user-authz:admin"])

    def test_both_closed_with_no_grants_is_empty(self):
        targets = assign.dex_target_roles(oidc(
            allowedIdentities={"emailDomains": ["nobody.example"], "groups": ["none"]}),
            dex_snaps())
        self.assertEqual(targets, [])

    def test_email_match_is_case_insensitive(self):
        targets = assign.dex_target_roles(oidc(
            allowedIdentities={"emails": ["boss@contractor.example"], "groups": ["none"]}),
            dex_snaps())
        self.assertEqual(targets, ["user-authz:editor"])

    def test_domain_match_is_exact(self):
        targets = assign.dex_target_roles(oidc(
            allowedIdentities={"emailDomains": ["example"], "groups": ["none"]}),
            dex_snaps())
        self.assertEqual(targets, [])

    def test_group_trap_reaches_superadmin(self):
        targets = assign.dex_target_roles(oidc(
            allowedIdentities={"emailDomains": ["nobody.example"], "groups": ["gate-trap"]}),
            dex_snaps())
        self.assertEqual(targets, ["user-authz:super-admin"])

    def test_oidc_basic_auth_reaches_every_human_grant(self):
        closed = {"emailDomains": ["nobody.example"], "groups": ["none"]}
        self.assertEqual(assign.dex_target_roles(oidc(allowedIdentities=closed), dex_snaps()), [])
        targets = assign.dex_target_roles(oidc(enableBasicAuth=True, allowedIdentities=closed), dex_snaps())
        self.assertIn("user-authz:super-admin", targets)
        self.assertIn("user-authz:cluster-admin", targets)
        self.assertIn("d8:manage:security:viewer", targets)
        self.assertNotIn("cluster-admin", targets)

    def test_crowd_basic_auth_reaches_user_grants_and_crowd_groups(self):
        closed = {"emailDomains": ["nobody.example"], "groups": ["none"]}
        targets = assign.dex_target_roles(crowd(enableBasicAuth=True, groups=["devs"], allowedIdentities=closed),
                                          dex_snaps())
        self.assertIn("user-authz:cluster-admin", targets)
        self.assertIn("d8:manage:security:viewer", targets)
        self.assertNotIn("cluster-admin", targets)

    def test_parent_group_grant_is_not_inherited_by_idp_groups(self):
        # research R8: Group nesting is applied to local Users only; a token from an
        # external IdP carries exactly the groups the IdP asserted.
        targets = assign.dex_target_roles(oidc(
            allowedIdentities={"emailDomains": ["nobody.example"], "groups": ["child"]}),
            dex_snaps())
        self.assertEqual(targets, [])

    def test_local_user_group_membership_is_not_inherited_by_email(self):
        snaps = dex_snaps()
        snaps[assign.USER_SNAP] = [{"filterResult": {
            "name": "boss", "email": "boss@contractor.example", "groups": ["superadmins"]}}]
        targets = assign.dex_target_roles(oidc(
            allowedIdentities={"emails": ["boss@contractor.example"], "groups": ["none"]}),
            snaps)
        self.assertEqual(targets, ["user-authz:editor"])


class TestDexAllowedIdentitiesCombinations(unittest.TestCase):
    """Every combination of the three lists, against the same grant fixture."""

    def targets(self, **block):
        return sorted(assign.dex_target_roles(oidc(allowedIdentities=block), dex_snaps()))

    def test_emails_only_leaves_the_group_axis_open(self):
        # boss is Editor; every Group-subject grant is reachable through the open axis
        self.assertEqual(self.targets(emails=["boss@contractor.example"]),
                         ["d8:manage:security:viewer", "user-authz:editor", "user-authz:super-admin"])

    def test_domains_only_leaves_the_group_axis_open(self):
        self.assertEqual(self.targets(emailDomains=["contractor.example"]),
                         ["d8:manage:security:viewer", "user-authz:admin", "user-authz:editor",
                          "user-authz:super-admin"])

    def test_groups_only_leaves_the_email_axis_open(self):
        # every User-subject grant is reachable; the listed group adds its own
        self.assertEqual(self.targets(groups=["devs"]),
                         ["d8:manage:security:viewer", "user-authz:admin", "user-authz:cluster-admin",
                          "user-authz:editor", "user-authz:super-admin"])

    def test_emails_and_domains_together_close_the_email_axis(self):
        # root@corp by address, dev@contractor.example by domain; groups stay open
        self.assertEqual(self.targets(emails=["root@corp"], emailDomains=["contractor.example"]),
                         ["d8:manage:security:viewer", "user-authz:admin", "user-authz:editor",
                          "user-authz:super-admin"])

    def test_emails_and_groups(self):
        self.assertEqual(self.targets(emails=["boss@contractor.example"], groups=["devs"]),
                         ["d8:manage:security:viewer", "user-authz:editor"])

    def test_domains_and_groups(self):
        self.assertEqual(self.targets(emailDomains=["contractor.example"], groups=["devs"]),
                         ["d8:manage:security:viewer", "user-authz:admin", "user-authz:editor"])

    def test_all_three_lists(self):
        self.assertEqual(self.targets(emails=["alice@corp"], emailDomains=["contractor.example"],
                                      groups=["devs", "gate-trap"]),
                         ["d8:manage:security:viewer", "user-authz:admin", "user-authz:cluster-admin",
                          "user-authz:editor", "user-authz:super-admin"])

    def test_all_three_lists_with_nothing_granted(self):
        self.assertEqual(self.targets(emails=["nobody@corp"], emailDomains=["nobody.example"],
                                      groups=["nobody"]), [])

    def test_empty_lists_behave_as_absent(self):
        self.assertEqual(self.targets(emails=[], emailDomains=[], groups=[]),
                         self.targets())
        self.assertEqual(self.targets(emails=[], emailDomains=["contractor.example"], groups=[]),
                         self.targets(emailDomains=["contractor.example"]))

    def test_emails_list_narrowing_and_widening(self):
        two = oidc(allowedIdentities={"emails": ["a@corp", "b@corp"], "groups": ["g"]})
        one = oidc(allowedIdentities={"emails": ["a@corp"], "groups": ["g"]})
        self.assertTrue(assign.dex_benign_update(two, one))
        self.assertFalse(assign.dex_benign_update(one, two))

    def test_moving_an_address_into_a_domain_is_not_treated_as_narrowing(self):
        # a@corp -> domain corp admits more than a@corp did; checked as a fresh connection
        by_email = oidc(allowedIdentities={"emails": ["a@corp"], "groups": ["g"]})
        by_domain = oidc(allowedIdentities={"emailDomains": ["corp"], "groups": ["g"]})
        self.assertFalse(assign.dex_benign_update(by_email, by_domain))


class TestDexBenignUpdate(unittest.TestCase):
    def test_identical_is_benign(self):
        self.assertTrue(assign.dex_benign_update(oidc(), oidc()))

    def test_token_exchange_flag_is_benign(self):
        # The user-authn controller sets the flag on providers that existed before it; administrators turn it off.
        self.assertTrue(assign.dex_benign_update(oidc(), oidc(tokenExchange={"enabled": True})))
        self.assertTrue(assign.dex_benign_update(oidc(tokenExchange={"enabled": True}), oidc(tokenExchange={"enabled": False})))
        # The flag does not hide another change.
        self.assertFalse(assign.dex_benign_update(oidc(), oidc(tokenExchange={"enabled": True}, issuer="https://other.example.com")))

    def test_credential_rotation_is_benign(self):
        self.assertTrue(assign.dex_benign_update(oidc(clientSecret="old"), oidc(clientSecret="new")))
        old = {"type": "LDAP", "ldap": {"host": "h", "bindPW": "a"}}
        new = {"type": "LDAP", "ldap": {"host": "h", "bindPW": "b"}}
        self.assertTrue(assign.dex_benign_update(old, new))

    def test_display_name_and_disabling_are_benign(self):
        new = oidc(); new["displayName"] = "renamed"
        self.assertTrue(assign.dex_benign_update(oidc(), new))
        on = oidc(); on["enabled"] = True
        off = oidc(); off["enabled"] = False
        self.assertTrue(assign.dex_benign_update(on, off))
        self.assertTrue(assign.dex_benign_update(oidc(), off))  # absent enabled means true

    def test_enabling_is_a_fresh_connection(self):
        # Disabling is the containment action for a suspect provider; undoing it
        # must not be free for an actor that could not have created it (review #15).
        on = oidc(); on["enabled"] = True
        off = oidc(); off["enabled"] = False
        self.assertFalse(assign.dex_benign_update(off, on))
        self.assertFalse(assign.dex_benign_update(off, oidc()))
        # ... even when the rest of the spec only narrows
        narrowed_on = oidc(allowedIdentities={"emailDomains": ["a"], "groups": ["g"]})
        self.assertFalse(assign.dex_benign_update(off, narrowed_on))

    def test_list_order_and_null_noise_are_benign(self):
        new = oidc(scopes=["groups", "email", "openid"])
        self.assertTrue(assign.dex_benign_update(oidc(), new))
        new = oidc(insecureSkipVerify=None)
        new["oidc"]["allowedGroups"] = []
        self.assertTrue(assign.dex_benign_update(oidc(), new))

    def test_narrowing_is_benign(self):
        self.assertTrue(assign.dex_benign_update(
            oidc(), oidc(allowedIdentities={"emailDomains": ["a"], "groups": ["g"]})))
        self.assertTrue(assign.dex_benign_update(
            oidc(allowedIdentities={"emailDomains": ["a", "b"]}),
            oidc(allowedIdentities={"emailDomains": ["a"]})))
        self.assertTrue(assign.dex_benign_update(
            oidc(allowedGroups=["a", "b"]), oidc(allowedGroups=["a"])))
        saml_off = {"type": "SAML", "saml": {"ssoURL": "u", "allowedGroups": ["a"]}}
        saml_on = {"type": "SAML", "saml": {"ssoURL": "u", "allowedGroups": ["a"], "filterGroups": True}}
        self.assertTrue(assign.dex_benign_update(saml_off, saml_on))

    def test_widening_is_not_benign(self):
        self.assertFalse(assign.dex_benign_update(
            oidc(allowedIdentities={"emailDomains": ["a"]}),
            oidc(allowedIdentities={"emailDomains": ["a", "b"]})))
        self.assertFalse(assign.dex_benign_update(
            oidc(allowedIdentities={"emailDomains": ["a"], "groups": ["g"]}),
            oidc(allowedIdentities={"groups": ["g"]})))
        self.assertFalse(assign.dex_benign_update(
            oidc(allowedGroups=["a"]), oidc(allowedGroups=["a", "b"])))
        self.assertFalse(assign.dex_benign_update(oidc(allowedGroups=["a"]), oidc()))

    def test_source_or_other_connector_changes_are_not_benign(self):
        self.assertFalse(assign.dex_benign_update(oidc(), oidc(issuer="https://other")))
        self.assertFalse(assign.dex_benign_update(oidc(), oidc(promptType="consent")))
        self.assertFalse(assign.dex_benign_update(oidc(), oidc(insecureSkipEmailVerified=True)))
        self.assertFalse(assign.dex_benign_update(
            oidc(), {"type": "LDAP", "displayName": "corp", "ldap": {"host": "h"}}))

    def test_narrowing_plus_source_change_is_not_benign(self):
        self.assertFalse(assign.dex_benign_update(
            oidc(), oidc(issuer="https://other",
                         allowedIdentities={"emailDomains": ["a"], "groups": ["g"]})))


class TestDexDenyMessage(unittest.TestCase):
    def test_message_names_provider_leftover_range_and_remedy(self):
        rng = assign.AssignRange(basic_max="ClusterAdmin", scope=None, subsystems=(), max_level=None)
        msg = assign.deny_dex_message("corp", ["user-authz:super-admin"], rng)
        self.assertTrue(msg.startswith('dexproviders.deckhouse.io "corp": the provider can assert '
                                       'identities that already carry roles [user-authz:super-admin]'))
        self.assertIn("basic<=ClusterAdmin", msg)
        self.assertIn("spec.allowedIdentities", msg)
        self.assertIn("SuperAdmin", msg)

class TestBasicRangeIncludes(unittest.TestCase):
    """A can-assign range covers the basic levels its basic-max includes (the README), not everything
    that sorts below it: ClusterEditor does not include Admin."""

    @staticmethod
    def catalog(basic_max):
        uncovered = [{"apiGroups": ["example.io"], "resources": ["things"], "verbs": ["create"]}]
        entries = [
            {"filterResult": {"name": role, "rules": uncovered, "accessLevel": "", "labels": {"heritage": "deckhouse"}}}
            for role in assign.BASIC_LEVEL_ROLE.values()
        ]
        entries.append({"filterResult": {"name": "d8:test:manager", "rules": [], "accessLevel": "", "labels": {
            "heritage": "deckhouse", "user-authz.deckhouse.io/can-assign-basic-max": basic_max}}})
        return assign.load_catalog({assign.CROLE_SNAP: entries})

    def test_cluster_editor_range(self):
        catalog = self.catalog("ClusterEditor")
        for level, covered in (("User", True), ("PrivilegedUser", True), ("Editor", True), ("Admin", False),
                               ("ClusterEditor", True), ("ClusterAdmin", False), ("SuperAdmin", False)):
            with self.subTest(level=level):
                leftover = assign.can_assign(["d8:test:manager"], [assign.BASIC_LEVEL_ROLE[level]], catalog)
                self.assertEqual(leftover is None, covered)

    def test_cluster_admin_range_covers_everything_below_superadmin(self):
        catalog = self.catalog("ClusterAdmin")
        for level in ("User", "PrivilegedUser", "Editor", "Admin", "ClusterEditor", "ClusterAdmin"):
            with self.subTest(level=level):
                self.assertIsNone(assign.can_assign(["d8:test:manager"], [assign.BASIC_LEVEL_ROLE[level]], catalog))

    def test_every_level_includes_itself_and_what_it_includes(self):
        for level, included in assign.BASIC_INCLUDES.items():
            self.assertIn(level, included)
            for lower in included:
                self.assertLessEqual(assign.BASIC_INCLUDES[lower], included, (level, lower))

    def test_union_of_incomparable_ranges_errs_on_the_strict_side(self):
        self.assertEqual(assign._wider_basic("Admin", "ClusterEditor"), "ClusterEditor")
        self.assertEqual(assign._wider_basic("ClusterEditor", "Admin"), "ClusterEditor")
        self.assertEqual(assign._wider_basic("ClusterEditor", "ClusterAdmin"), "ClusterAdmin")
        self.assertEqual(assign._wider_basic(None, "Editor"), "Editor")


class TestSystemNamespaceReach(unittest.TestCase):
    def snaps(self, multitenancy=True, cars=None, users=None, groups=None):
        out = {assign.CAR_SNAP: cars or [], assign.USER_SNAP: users or [], assign.GROUP_SNAP: groups or []}
        if multitenancy is not None:
            out[assign.MT_STATE_SNAP] = [{"filterResult": {"enableMultiTenancy": multitenancy}}]
        return out

    def reaches(self, spec, **kw):
        return assign.car_reaches_system_namespaces(spec, self.snaps(**kw))

    def test_multitenancy_off_or_unknown_reaches(self):
        self.assertTrue(self.reaches({}, multitenancy=False))
        self.assertTrue(self.reaches({}, multitenancy=None))

    def test_plain_rule_and_limit_namespaces_do_not_reach(self):
        self.assertFalse(self.reaches({}))
        self.assertFalse(self.reaches({"limitNamespaces": ["d8-.*"]}))

    def test_allow_access_and_match_any_reach(self):
        self.assertTrue(self.reaches({"allowAccessToSystemNamespaces": True}))
        self.assertTrue(self.reaches({"namespaceSelector": {"matchAny": True}}))

    def test_label_selector_reaches_unless_it_names_application_namespaces(self):
        def selector(sel):
            return {"namespaceSelector": {"labelSelector": sel}}
        name = "kubernetes.io/metadata.name"
        # a label may be put on a system namespace later, or come with a new one
        self.assertTrue(self.reaches(selector({"matchLabels": {"team": "a"}})))
        self.assertTrue(self.reaches(selector({})))
        self.assertTrue(self.reaches(selector({"matchExpressions": [{"key": name, "operator": "NotIn", "values": ["d8-system"]}]})))
        self.assertTrue(self.reaches(selector({"matchLabels": {name: "d8-system"}})))
        self.assertTrue(self.reaches(selector({"matchExpressions": [{"key": name, "operator": "In", "values": ["app", "kube-system"]}]})))
        # the API server sets this label to the name, so a selector by it names its namespaces
        self.assertFalse(self.reaches(selector({"matchLabels": {name: "app"}})))
        self.assertFalse(self.reaches(selector({"matchExpressions": [{"key": name, "operator": "In", "values": ["app", "web"]}],
                                                "matchLabels": {"team": "a"}})))

    def test_namespace_selector_ignores_allow_access(self):
        spec = {"namespaceSelector": {"labelSelector": {"matchLabels": {"kubernetes.io/metadata.name": "app"}}},
                "allowAccessToSystemNamespaces": True}
        self.assertFalse(self.reaches(spec))

    def test_system_namespace_names(self):
        for name in ("d8-system", "kube-system", "default", "upmeter-probe", None):
            self.assertTrue(assign.is_system_namespace_name(name), name)
        for name in ("app", "d8system", "kubernetes-apps", "antiopa", "loghouse"):
            self.assertFalse(assign.is_system_namespace_name(name), name)


class TestSharedSubjects(unittest.TestCase):
    """The authorization webhook joins the rules of a subject, so a rule without namespace fields works in
    the system namespaces once another rule lets one of its subjects in."""

    REACHING = {"filterResult": {"name": "ops-system", "accessLevel": "User", "additionalRoles": [],
                                 "allowAccessToSystemNamespaces": True, "namespaceSelector": None,
                                 "userSubjects": ["ops@corp"], "groupSubjects": ["ops"], "saSubjects": ["d8-x:robot"]}}

    def snaps(self, cars=None, groups=None, users=None):
        return {assign.CAR_SNAP: cars if cars is not None else [self.REACHING], assign.GROUP_SNAP: groups or [],
                assign.USER_SNAP: users or [], assign.MT_STATE_SNAP: [{"filterResult": {"enableMultiTenancy": True}}]}

    def shares(self, subjects, user_info=None, **kw):
        return assign.car_shares_subjects_with_a_reaching_rule({"subjects": subjects}, self.snaps(**kw), user_info)

    @staticmethod
    def group(name, *members):
        return {"filterResult": {"name": name, "members": [{"kind": kind, "name": member} for kind, member in members]}}

    @staticmethod
    def user(name, email):
        return {"filterResult": {"name": name, "email": email, "groups": []}}

    def test_direct_subjects(self):
        self.assertTrue(self.shares([{"kind": "Group", "name": "ops"}]))
        self.assertTrue(self.shares([{"kind": "User", "name": "ops@corp"}]))
        self.assertTrue(self.shares([{"kind": "ServiceAccount", "namespace": "d8-x", "name": "robot"}]))
        self.assertFalse(self.shares([{"kind": "Group", "name": "devs"}]))

    def test_local_group_membership(self):
        groups = [{"filterResult": {"name": "ops", "members": [{"kind": "User", "name": "dev@corp"}]}}]
        self.assertTrue(self.shares([{"kind": "User", "name": "dev@corp"}], groups=groups))

    def test_rule_that_does_not_reach_is_not_shared(self):
        quiet = {"filterResult": {**self.REACHING["filterResult"], "allowAccessToSystemNamespaces": False}}
        self.assertFalse(self.shares([{"kind": "Group", "name": "ops"}], cars=[quiet]))

    def test_members_of_a_group_and_its_nesting(self):
        # The rule is for devs; each case has a request that also carries ops.
        u = self.user("u", "u@corp")
        cases = {
            "a member of devs and ops": ([self.group("devs", ("User", "u")), self.group("ops", ("User", "u"))], [u]),
            "devs nested in ops": ([self.group("ops", ("Group", "devs")), self.group("devs")], []),
            "a group nested in devs nested in ops": (
                [self.group("ops", ("Group", "devs")), self.group("devs", ("Group", "team")), self.group("team")], []),
            "a group nested in devs and in ops": (
                [self.group("devs", ("Group", "team")), self.group("ops", ("Group", "team")), self.group("team")], []),
        }
        for name, (groups, users) in cases.items():
            with self.subTest(name):
                self.assertTrue(self.shares([{"kind": "Group", "name": "devs"}], groups=groups, users=users))
        # ops nested in a reaching top: a rule for ops reaches through top
        top = {"filterResult": {**self.REACHING["filterResult"], "groupSubjects": ["top"], "userSubjects": [],
                                "saSubjects": []}}
        self.assertTrue(self.shares([{"kind": "Group", "name": "ops"}], cars=[top],
                                    groups=[self.group("top", ("Group", "ops")), self.group("ops")]))
        # a member of ops only is not a request the rule for devs applies to
        self.assertFalse(self.shares([{"kind": "Group", "name": "devs"}], users=[u],
                                     groups=[self.group("devs"), self.group("ops", ("User", "u"))]))

    def test_a_user_subject_by_email(self):
        # A rule names a local user by email, and the User object goes by another name: its groups count.
        u = self.user("u", "u@corp")
        self.assertTrue(self.shares([{"kind": "User", "name": "u@corp"}], users=[u],
                                    groups=[self.group("ops", ("User", "u"))]))
        self.assertTrue(self.shares([{"kind": "User", "name": "U@Corp"}], users=[u],
                                    groups=[self.group("ops", ("User", "u"))]))
        top = {"filterResult": {**self.REACHING["filterResult"], "groupSubjects": ["top"], "userSubjects": [],
                                "saSubjects": []}}
        self.assertTrue(self.shares([{"kind": "User", "name": "u@corp"}], cars=[top], users=[u],
                                    groups=[self.group("top", ("Group", "team")), self.group("team", ("User", "u"))]))
        self.assertFalse(self.shares([{"kind": "User", "name": "u@corp"}], users=[u],
                                     groups=[self.group("devs", ("User", "u"))]))

    def test_groups_from_the_user_spec(self):
        # user-authn puts the groups of the User spec into the token too.
        ops_user = {"filterResult": {"name": "o", "email": "ops@corp", "groups": ["devs"]}}
        self.assertTrue(self.shares([{"kind": "Group", "name": "devs"}], users=[ops_user]))
        self.assertFalse(self.shares([{"kind": "Group", "name": "qa"}], users=[ops_user]))

    def test_the_requester(self):
        mine = [{"kind": "User", "name": "me@corp"}]
        idp = {"username": "me@corp", "groups": ["ops", "system:authenticated"]}
        self.assertTrue(self.shares(mine, user_info=idp))
        self.assertTrue(self.shares([{"kind": "Group", "name": "idp-team"}],
                                    user_info={"username": "ops@corp", "groups": ["idp-team"]}))
        # a requester the rule does not apply to brings nothing
        self.assertFalse(self.shares([{"kind": "User", "name": "peer@corp"}], user_info=idp))
        self.assertFalse(self.shares(mine, user_info={"username": "me@corp", "groups": ["devs"]}))

    def test_implicit_groups(self):
        everyone = {"filterResult": {**self.REACHING["filterResult"], "groupSubjects": ["system:authenticated"],
                                     "userSubjects": [], "saSubjects": []}}
        robots = {"filterResult": {**everyone["filterResult"], "groupSubjects": ["system:serviceaccounts:apps"]}}
        self.assertTrue(self.shares([{"kind": "User", "name": "peer@corp"}], cars=[everyone]))
        self.assertTrue(self.shares([{"kind": "Group", "name": "idp-team"}], cars=[everyone]))
        self.assertTrue(self.shares([{"kind": "ServiceAccount", "namespace": "apps", "name": "ci"}], cars=[robots]))
        self.assertFalse(self.shares([{"kind": "ServiceAccount", "namespace": "other", "name": "ci"}], cars=[robots]))
        self.assertFalse(self.shares([{"kind": "User", "name": "peer@corp"}], cars=[robots]))

    def rule(self, **subjects):
        return {"filterResult": {**self.REACHING["filterResult"], "userSubjects": [], "groupSubjects": [],
                                 "saSubjects": [], **subjects}}

    def test_virtual_group_subjects(self):
        # A rule for a group that every request of a kind carries applies to each such request, so it joins
        # with every reaching rule that lets one of them in.
        everyone = [{"kind": "Group", "name": "system:authenticated"}]
        all_sas = [{"kind": "Group", "name": "system:serviceaccounts"}]
        apps_sas = [{"kind": "Group", "name": "system:serviceaccounts:apps"}]
        user = self.rule(userSubjects=["u@corp"])
        idp_group = self.rule(groupSubjects=["idp-team"])
        apps_bot = self.rule(saSubjects=["apps:bot"])
        other_bot = self.rule(saSubjects=["other:bot"])
        cases = [
            (everyone, user, True), (everyone, idp_group, True), (everyone, apps_bot, True),
            (everyone, self.rule(), False),
            (all_sas, apps_bot, True), (all_sas, other_bot, True),
            (all_sas, self.rule(groupSubjects=["system:serviceaccounts:apps"]), True),
            (all_sas, self.rule(userSubjects=["system:serviceaccount:apps:bot"]), True),
            (all_sas, user, False), (all_sas, idp_group, False),
            (apps_sas, apps_bot, True), (apps_sas, self.rule(groupSubjects=["system:serviceaccounts"]), True),
            (apps_sas, self.rule(groupSubjects=["system:serviceaccounts:apps"]), True),
            (apps_sas, self.rule(groupSubjects=["system:authenticated"]), True),
            (apps_sas, other_bot, False), (apps_sas, self.rule(groupSubjects=["system:serviceaccounts:other"]), False),
            (apps_sas, user, False),
        ]
        for subjects, reaching, shared in cases:
            with self.subTest(subjects=subjects[0]["name"], reaching=reaching["filterResult"]):
                self.assertEqual(self.shares(subjects, cars=[reaching]), shared)

    def test_service_account_usernames(self):
        # The authorization webhook and RBAC match a User named system:serviceaccount:<ns>:<name> to that
        # ServiceAccount.
        as_user = [{"kind": "User", "name": "system:serviceaccount:app:bot"}]
        as_sa = [{"kind": "ServiceAccount", "namespace": "app", "name": "bot"}]
        self.assertTrue(self.shares(as_user, cars=[self.rule(saSubjects=["app:bot"])]))
        self.assertTrue(self.shares(as_sa, cars=[self.rule(userSubjects=["system:serviceaccount:app:bot"])]))
        self.assertFalse(self.shares(as_user, cars=[self.rule(saSubjects=["app:other"])]))
        self.assertFalse(self.shares([{"kind": "User", "name": "bot@corp"}], cars=[self.rule(saSubjects=["app:bot"])]))

    def test_no_reaching_rule_skips_the_walk(self):
        quiet = {"filterResult": {**self.REACHING["filterResult"], "allowAccessToSystemNamespaces": False}}
        self.assertFalse(self.shares([{"kind": "Group", "name": "system:authenticated"}], cars=[quiet]))


class TestTargetGroupsRoles(unittest.TestCase):
    """The roles of several groups at once are the roles of each of them."""

    def test_same_as_collect_roles_for_identity(self):
        def car(name, groups, level="Editor"):
            return {"filterResult": {"name": name, "accessLevel": level, "additionalRoles": [],
                                     "allowAccessToSystemNamespaces": False, "namespaceSelector": None,
                                     "userSubjects": [], "groupSubjects": groups, "saSubjects": []}}
        snaps = {
            assign.CAR_SNAP: [car("a", ["devs"]), car("b", ["ops", "devs"], "Admin"), car("c", ["qa"], "User"),
                              {"filterResult": {**car("reach", ["devs"])["filterResult"],
                                                "allowAccessToSystemNamespaces": True}}],
            assign.AR_SNAP: [{"filterResult": {"name": "ar", "namespace": "x", "accessLevel": "PrivilegedUser",
                                               "groupSubjects": ["ops"], "userSubjects": [], "saSubjects": []}},
                             # an AR level above the cap of a namespaced rule
                             {"filterResult": {"name": "ar-high", "namespace": "x", "accessLevel": "ClusterAdmin",
                                               "groupSubjects": ["qa"], "userSubjects": [], "saSubjects": []}}],
            assign.CRB_SNAP: [{"filterResult": {"name": "crb", "role": "d8:system:viewer", "groupSubjects": ["devs"]}}],
            assign.CPRB_SNAP: [{"filterResult": {"name": "cprb", "role": "d8:project:manager", "groupSubjects": ["ops"]}}],
            assign.PRB_SNAP: [{"filterResult": {"name": "prb", "role": "d8:project:user", "groupSubjects": ["ops"]}}],
            assign.MT_STATE_SNAP: [{"filterResult": {"enableMultiTenancy": True}}],
        }
        def one(group):
            return set(assign.collect_roles_for_identity(snaps, "group", group, lowercase_user=False, as_target=True))
        for group in ("devs", "ops", "qa", "nobody"):
            with self.subTest(group=group):
                self.assertEqual(set(assign.target_groups_roles(snaps, [group])), one(group))
        self.assertIn("d8:project:manager", one("ops"))
        self.assertIn("user-authz:admin", one("qa"), "an AuthorizationRule level is capped")
        self.assertEqual(set(assign.target_groups_roles(snaps, ["devs", "ops", "qa", "nobody"])),
                         one("devs") | one("ops") | one("qa"))
        self.assertEqual(assign.target_groups_roles(snaps, []), [])


class TestGroupMembersReachSystemNamespaces(unittest.TestCase):
    """A new member of a group takes the rules of the group and of the groups above it, joined with its own."""

    REACHING = TestSharedSubjects.REACHING
    EDITOR = {"filterResult": {"name": "devs-edit", "accessLevel": "Editor", "additionalRoles": [],
                               "allowAccessToSystemNamespaces": False, "namespaceSelector": None,
                               "userSubjects": [], "groupSubjects": ["devs"], "saSubjects": []}}

    def reaches(self, members, *, cars=None, groups=None, users=None, group="devs"):
        snaps = {assign.CAR_SNAP: cars if cars is not None else [self.REACHING, self.EDITOR],
                 assign.GROUP_SNAP: groups or [], assign.USER_SNAP: users or [],
                 assign.MT_STATE_SNAP: [{"filterResult": {"enableMultiTenancy": True}}]}
        return assign.group_members_reach_system_namespaces(snaps, group, members)

    def test_cases(self):
        ops_user = TestSharedSubjects.user("o", "ops@corp")
        plain_user = TestSharedSubjects.user("p", "peer@corp")
        group = TestSharedSubjects.group
        self.assertTrue(self.reaches([("User", "o")], users=[ops_user]))
        self.assertTrue(self.reaches([("Group", "ops")], groups=[group("ops")]))
        self.assertTrue(self.reaches([("Group", "team")], groups=[group("team"), group("ops", ("Group", "team"))]))
        self.assertFalse(self.reaches([("User", "p")], users=[plain_user]))
        # a group without rules of its own gives the rules of the group above it
        self.assertTrue(self.reaches([("User", "o")], users=[ops_user], group="team",
                                     groups=[group("devs", ("Group", "team"))]))
        # no rule for the group or above: nothing joins
        self.assertFalse(self.reaches([("User", "o")], users=[ops_user], cars=[self.REACHING]))


class TestTurnsMultitenancyOff(unittest.TestCase):
    def snaps(self, state=True):
        return {} if state is None else {assign.MT_STATE_SNAP: [{"filterResult": {"enableMultiTenancy": state}}]}

    def test_cases(self):
        on = {"enableMultiTenancy": True}
        off = {"enableMultiTenancy": False}
        cases = [
            ("UPDATE", on, off, True, True),
            ("UPDATE", on, {}, True, True),          # removing the field falls back to the edition default
            ("UPDATE", {}, off, True, True),
            ("UPDATE", {}, {}, True, False),          # an unrelated edit
            ("UPDATE", off, on, True, False),
            ("UPDATE", on, on, True, False),
            ("DELETE", on, {}, True, True),
            ("DELETE", {}, {}, True, True),           # the edition default may be on
            ("UPDATE", on, off, False, False),        # already off: nothing to open
            ("UPDATE", on, off, None, True),
        ]
        for operation, old, new, state, want in cases:
            with self.subTest(operation=operation, old=old, new=new, state=state):
                self.assertEqual(assign.turns_multitenancy_off(operation, old, new, self.snaps(state)), want)


def tep_spec(**identity):
    ident = {"username": {"claim": "sub", "prefix": "ci:"}}
    ident.update(identity)
    return {"issuer": "https://ci.example", "keys": {"jwks": "{}"}, "identity": ident}


class TestTokenExchangeProviderTrusted(unittest.TestCase):
    TRUSTED = tep_spec(issuerNames="Trusted", username={"claim": "email"})
    PREFIXED = tep_spec()

    def test_trusted_issuer_names(self):
        self.assertTrue(assign.tep_trusted_issuer_names(self.TRUSTED))
        for spec in (self.PREFIXED, {}, None, {"identity": None}, {"identity": "Trusted"},
                     tep_spec(issuerNames=""), tep_spec(issuerNames="trusted"),
                     tep_spec(issuerNames=["Trusted"])):
            with self.subTest(spec=spec):
                self.assertFalse(assign.tep_trusted_issuer_names(spec))

    def test_write_needs_superadmin(self):
        changed = tep_spec(issuerNames="Trusted", username={"claim": "upn"})
        cases = [
            ("CREATE", None, self.TRUSTED, True),
            ("CREATE", None, self.PREFIXED, False),
            ("UPDATE", self.TRUSTED, self.TRUSTED, False),       # finalizer, label, status
            ("UPDATE", self.TRUSTED, changed, True),
            ("UPDATE", self.PREFIXED, self.TRUSTED, True),       # the field is added
            ("UPDATE", self.TRUSTED, self.PREFIXED, True),       # the field is removed
            ("UPDATE", self.PREFIXED, tep_spec(username={"claim": "sub", "prefix": "ops:"}), False),
            ("DELETE", self.TRUSTED, None, False),
        ]
        for operation, old, new, want in cases:
            with self.subTest(operation=operation, old=old, new=new):
                self.assertEqual(assign.tep_trusted_write_needs_superadmin(operation, old, new), want)

    def test_deny_message(self):
        rng = assign.AssignRange(basic_max="ClusterEditor", scope="subsystem", subsystems=("iam",),
                                 max_level="manager")
        msg = assign.deny_tep_trusted_message("corp", rng)
        self.assertTrue(msg.startswith('tokenexchangeproviders.deckhouse.io "corp": '))
        self.assertIn("spec.identity.issuerNames: Trusted", msg)
        self.assertIn("without a prefix", msg)
        self.assertIn("SuperAdmin", msg)
        self.assertIn("basic<=ClusterEditor, subsystem/iam<=manager", msg)



if __name__ == "__main__":
    unittest.main()
