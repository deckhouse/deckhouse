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

import json
import subprocess
import unittest
from unittest.mock import patch

import identity_assign as assign
from pathlib import Path
from subprocess import CalledProcessError, TimeoutExpired
from unittest import mock
from deckhouse.tests import load_validation_webhook
from deckhouse import hook, tests
from dotmap import DotMap
from identity_assign_test import STAR, STAR_ALL, CAR_EDIT, USERS_EDIT

# The ValidationWebhook renders the kernel and the check into one hook.
identity_privilege = load_validation_webhook(
    Path(__file__).parent / "identity_assign.py",
    Path(__file__).parent / "identity_bind.py",
    Path(__file__).parent / "identity_privilege.py",
)


HELPDESK = "eve@corp"
CLUSTER_ADMIN = "alice@corp"
SUPERADMIN = "root@corp"
PRIVILEGED_EMAIL = "root@corp"
PRIVILEGED_GROUP = "superadmins"
SECURITY = "sec@corp"


def clusterrole(name, rules, labels=None, access_level="", heritage=True):
    labels = dict(labels or {})
    if heritage:
        labels.setdefault("heritage", "deckhouse")
    return {"filterResult": {
        "name": name,
        "rules": rules,
        "accessLevel": access_level,
        "labels": labels,
    }}


def default_croles():
    return [
        clusterrole("user-authz:user", USERS_EDIT),
        clusterrole("user-authz:editor", [{"apiGroups": ["apps"], "resources": ["deployments"],
                                           "verbs": ["create", "update", "patch", "delete"]}]),
        clusterrole("user-authz:admin", USERS_EDIT + CAR_EDIT),
        clusterrole("user-authz:cluster-editor", [{"apiGroups": ["apps"], "resources": ["daemonsets"],
                                                   "verbs": ["create", "update", "patch", "delete"]}]),
        clusterrole("user-authz:cluster-admin", STAR,
                    {"can-assign-basic-max": "ClusterAdmin"}),
        clusterrole("user-authz:super-admin", STAR_ALL, {
            "can-assign-basic-max": "SuperAdmin",
            "can-assign-scope": "system",
            "can-assign-max-level": "superadmin",
        }),
        # The default Kubernetes ClusterRole: every rule, no can-assign labels, no heritage label.
        clusterrole("cluster-admin", STAR_ALL, heritage=False),
        clusterrole("d8:manage:security:manager", CAR_EDIT + USERS_EDIT, {
            "can-assign-basic-max": "ClusterEditor",
            "can-assign-scope": "subsystem",
            "can-assign-subsystem": "security",
            "can-assign-max-level": "manager",
        }),
        clusterrole("d8:manage:all:manager", STAR_ALL, {
            "can-assign-basic-max": "ClusterEditor",
            "can-assign-scope": "system",
            "can-assign-max-level": "manager",
        }),
        clusterrole("d8:manage:permission:module:user-authz:edit", CAR_EDIT, {
            "can-assign-basic-max": "ClusterAdmin",
        }),
        clusterrole("d8:manage:permission:module:user-authn:edit", USERS_EDIT),
        clusterrole("d8:subsystem:security:admin", CAR_EDIT),
        clusterrole("d8:subsystem:security:superadmin", STAR_ALL),
        clusterrole("d8:system:superadmin", STAR_ALL),
        clusterrole("pwn", []),
        clusterrole("d8:custom:evil", []),
        clusterrole("d8:project:admin", USERS_EDIT),
        clusterrole("d8:namespace:admin", USERS_EDIT),
    ]


def snapshots(privileged_email=PRIVILEGED_EMAIL, privileged_group=PRIVILEGED_GROUP,
              cluster_admin=CLUSTER_ADMIN):
    return {
        assign.CAR_SNAP: [
            {"filterResult": {
                "name": "super",
                "accessLevel": "SuperAdmin",
                "additionalRoles": [],
                "userSubjects": [privileged_email],
                "groupSubjects": [privileged_group],
                "saSubjects": [],
            }},
            {"filterResult": {
                "name": "cadmins",
                "accessLevel": "ClusterAdmin",
                "additionalRoles": [],
                "userSubjects": [cluster_admin, HELPDESK],
                "groupSubjects": [],
                "saSubjects": [],
            }},
        ],
        assign.AR_SNAP: [],
        assign.CRB_SNAP: [],
        assign.CPRB_SNAP: [],
        assign.PRB_SNAP: [],
        assign.CROLE_SNAP: default_croles(),
        assign.USER_SNAP: [],
        assign.GROUP_SNAP: [],
    }


def manager_snaps():
    """The security manager bound through a ClusterRoleBinding, with multi-tenancy on."""
    return {
        assign.CRB_SNAP: [{"filterResult": {
            "name": "sec",
            "role": "d8:manage:security:manager",
            "userSubjects": [SECURITY],
            "groupSubjects": [],
            "saSubjects": [],
        }}],
        assign.MT_STATE_SNAP: [{"filterResult": {"enableMultiTenancy": True}}],
    }


def ctx(kind, operation, spec, old_spec=None, username=HELPDESK, groups=None,
        extra_snaps=None, labels=None, old_labels=None, api_group="deckhouse.io"):
    obj = None if spec is None and kind != "ClusterRole" else {
        "apiVersion": "v1",
        "kind": kind,
        "metadata": {"name": "obj", "labels": labels or {}},
        "spec": spec or {},
    }
    if kind == "ClusterRole":
        obj = {
            "apiVersion": "rbac.authorization.k8s.io/v1",
            "kind": "ClusterRole",
            "metadata": {"name": (spec or {}).get("name", "obj"), "labels": labels or {}},
            "rules": (spec or {}).get("rules") or [],
        }
        old = None
        if old_spec is not None or old_labels is not None:
            old = {
                "apiVersion": "rbac.authorization.k8s.io/v1",
                "kind": "ClusterRole",
                "metadata": {"name": (old_spec or spec or {}).get("name", "obj"),
                             "labels": old_labels or {}},
                "rules": (old_spec or {}).get("rules") or [],
            }
    else:
        old = None if old_spec is None else {
            "apiVersion": "deckhouse.io/v1",
            "kind": kind,
            "metadata": {"name": "obj"},
            "spec": old_spec,
        }
    snaps = snapshots()
    if extra_snaps:
        for k, v in extra_snaps.items():
            snaps.setdefault(k, []).extend(v)
    return DotMap({
        "binding": "d8-user-authz-identity-assign.deckhouse.io",
        "review": {
            "request": {
                "uid": "00000000-0000-0000-0000-000000000001",
                "kind": {"group": api_group, "version": "v1", "kind": kind},
                "operation": operation,
                "userInfo": {"username": username, "groups": groups or []},
                "object": obj,
                "oldObject": old,
            }
        },
        "snapshots": snaps,
        "type": "Validating",
    })


def isolated_helpdesk_ctx(*args, **kwargs):
    kwargs.setdefault("username", HELPDESK)
    context = ctx(*args, **kwargs)
    context.snapshots[assign.CAR_SNAP][1].filterResult.userSubjects = [CLUSTER_ADMIN]
    return context


GITOPS = "system:serviceaccount:gitops:deployer"
GITOPS_GROUPS = ["system:serviceaccounts", "system:serviceaccounts:gitops", "system:authenticated"]


def gitops_crb():
    return {assign.CRB_SNAP: [{"filterResult": {
        "name": "gitops-deployer",
        "role": "cluster-admin",
        "userSubjects": [],
        "groupSubjects": [],
        "saSubjects": ["gitops:deployer"],
    }}]}


def limited_car_with_cluster_admin(**limits):
    """A CAR granting cluster-admin to the gitops SA in some namespaces, and the bindings it renders."""
    car = {
        "name": "gitops-apps",
        "accessLevel": "User",
        "additionalRoles": ["cluster-admin"],
        "namespaceSelector": None,
        "limitNamespaces": [],
        "userSubjects": [],
        "groupSubjects": [],
        "saSubjects": ["gitops:deployer"],
    }
    car.update(limits)
    bindings = [
        ("user-authz:gitops-apps:additional-role:cluster-admin", "cluster-admin"),
        ("user-authz:gitops-apps:user", "user-authz:user"),
        ("user-authz:gitops-apps:user:custom", "user-authz:user:custom"),
    ]
    return {
        assign.CAR_SNAP: [{"filterResult": car}],
        assign.CRB_SNAP: [{"filterResult": {
            "name": name,
            "role": role,
            "userSubjects": [],
            "groupSubjects": [],
            "saSubjects": ["gitops:deployer"],
        }} for name, role in bindings],
    }


def platform_admins_crb():
    return {"filterResult": {
        "name": "platform-admins",
        "role": "cluster-admin",
        "userSubjects": [],
        "groupSubjects": ["platform-admins"],
        "saSubjects": [],
    }}


class TestIdentityAssignHook(unittest.TestCase):
    def run_hook(self, context):
        return hook.testrun(identity_privilege.main, [context])

    def test_helpdesk_cannot_create_user_for_superadmin_email(self):
        out = self.run_hook(isolated_helpdesk_ctx(
            "User", "CREATE", {"email": PRIVILEGED_EMAIL, "password": "x"}))
        self.assertFalse(out.validations.data[0]["allowed"])
        self.assertIn("user-authz:super-admin", out.validations.data[0]["message"])

    def test_helpdesk_cannot_delete_superadmin_user(self):
        out = self.run_hook(isolated_helpdesk_ctx(
            "User", "DELETE", None, old_spec={"email": PRIVILEGED_EMAIL}))
        self.assertFalse(out.validations.data[0]["allowed"])

    def test_helpdesk_can_create_ordinary_user(self):
        out = self.run_hook(isolated_helpdesk_ctx(
            "User", "CREATE", {"email": "dev@corp", "password": "x"}))
        tests.assert_validation_allowed(self, out, None)

    def test_clusteradmin_cannot_recreate_superadmin_user(self):
        out = self.run_hook(ctx(
            "User", "CREATE", {"email": PRIVILEGED_EMAIL}, username=CLUSTER_ADMIN))
        self.assertFalse(out.validations.data[0]["allowed"])

    def test_clusteradmin_can_manage_another_clusteradmin_user(self):
        out = self.run_hook(ctx(
            "User", "DELETE", None, old_spec={"email": CLUSTER_ADMIN}, username=CLUSTER_ADMIN))
        tests.assert_validation_allowed(self, out, None)

    def test_superadmin_can_delete_superadmin_user(self):
        out = self.run_hook(ctx(
            "User", "DELETE", None, old_spec={"email": PRIVILEGED_EMAIL}, username=SUPERADMIN))
        tests.assert_validation_allowed(self, out, None)

    def test_annotation_does_not_bypass_can_assign(self):
        out = self.run_hook(isolated_helpdesk_ctx(
            "User", "CREATE", {"email": PRIVILEGED_EMAIL}))
        self.assertFalse(out.validations.data[0]["allowed"])

    def test_clusteradmin_cannot_write_superadmin_car(self):
        out = self.run_hook(ctx(
            "ClusterAuthorizationRule", "CREATE",
            {"accessLevel": "SuperAdmin",
             "subjects": [{"kind": "User", "name": "eve@corp"}]},
            username=CLUSTER_ADMIN))
        self.assertFalse(out.validations.data[0]["allowed"])
        self.assertIn("user-authz:super-admin", out.validations.data[0]["message"])

    def test_clusteradmin_can_write_clusteradmin_car(self):
        out = self.run_hook(ctx(
            "ClusterAuthorizationRule", "CREATE",
            {"accessLevel": "ClusterAdmin",
             "subjects": [{"kind": "User", "name": "peer@corp"}]},
            username=CLUSTER_ADMIN))
        tests.assert_validation_allowed(self, out, None)

    def test_clusteradmin_cannot_attach_cluster_admin_additional_role(self):
        out = self.run_hook(ctx(
            "ClusterAuthorizationRule", "CREATE",
            {"accessLevel": "User",
             "additionalRoles": [{"apiGroup": "rbac.authorization.k8s.io",
                                  "kind": "ClusterRole", "name": "cluster-admin"}],
             "subjects": [{"kind": "User", "name": "eve@corp"}]},
            username=CLUSTER_ADMIN))
        self.assertFalse(out.validations.data[0]["allowed"])

    def test_deckhouse_sa_is_allowed(self):
        out = self.run_hook(ctx(
            "User", "DELETE", None, old_spec={"email": PRIVILEGED_EMAIL},
            username="system:serviceaccount:d8-system:deckhouse"))
        tests.assert_validation_allowed(self, out, None)

    def test_system_masters_is_allowed(self):
        out = self.run_hook(ctx(
            "User", "CREATE", {"email": PRIVILEGED_EMAIL},
            username="kubernetes-admin", groups=["system:masters"]))
        tests.assert_validation_allowed(self, out, None)

    def test_apiserver_is_allowed(self):
        out = self.run_hook(ctx(
            "User", "DELETE", None, old_spec={"email": PRIVILEGED_EMAIL},
            username="system:apiserver"))
        tests.assert_validation_allowed(self, out, None)

    def test_authn_only_can_create_ordinary_user(self):
        out = self.run_hook(isolated_helpdesk_ctx(
            "User", "CREATE", {"email": "dev@corp", "password": "x"}))
        tests.assert_validation_allowed(self, out, None)

    def test_authn_only_cannot_create_user_whose_email_has_user_level_car(self):
        out = self.run_hook(isolated_helpdesk_ctx(
            "User", "CREATE", {"email": "granted-user@corp"},
            extra_snaps={assign.CAR_SNAP: [{"filterResult": {
                "name": "plain",
                "accessLevel": "User",
                "additionalRoles": [],
                "userSubjects": ["granted-user@corp"],
                "groupSubjects": [],
                "saSubjects": [],
            }}]}))
        self.assertFalse(out.validations.data[0]["allowed"])

    def test_group_car_does_not_protect_user_without_membership(self):
        out = self.run_hook(isolated_helpdesk_ctx(
            "User", "DELETE", None, old_spec={"email": "admin@deckhouse.io"}))
        tests.assert_validation_allowed(self, out, None)

    def test_group_membership_protects_user_without_spec_groups(self):
        extra = {
            assign.USER_SNAP: [{"filterResult": {
                "name": "admin", "email": "admin@deckhouse.io", "groups": [],
            }}],
            assign.GROUP_SNAP: [{"filterResult": {
                "name": PRIVILEGED_GROUP, "members": ["admin"],
            }}],
        }
        out = self.run_hook(isolated_helpdesk_ctx(
            "User", "DELETE", None, old_spec={"email": "admin@deckhouse.io"},
            extra_snaps=extra))
        self.assertFalse(out.validations.data[0]["allowed"])

    def test_nested_group_membership_protects_user_delete(self):
        extra = {
            assign.USER_SNAP: [{"filterResult": {
                "name": "admin", "email": "admin@deckhouse.io", "groups": [],
            }}],
            assign.GROUP_SNAP: [
                {"filterResult": {
                    "name": "inner",
                    "members": [{"kind": "User", "name": "admin"}],
                }},
                {"filterResult": {
                    "name": PRIVILEGED_GROUP,
                    "members": [{"kind": "Group", "name": "inner"}],
                }},
            ],
        }
        out = self.run_hook(isolated_helpdesk_ctx(
            "User", "DELETE", None, old_spec={"email": "admin@deckhouse.io"},
            extra_snaps=extra))
        self.assertFalse(out.validations.data[0]["allowed"])
        self.assertIn("user-authz:super-admin", out.validations.data[0]["message"])

    def test_user_spec_groups_superadmin_is_denied(self):
        out = self.run_hook(isolated_helpdesk_ctx(
            "User", "CREATE",
            {"email": "admin@deckhouse.io", "groups": [PRIVILEGED_GROUP]}))
        self.assertFalse(out.validations.data[0]["allowed"])

    def test_clusteradmin_cannot_write_all_manager_additional_role(self):
        out = self.run_hook(ctx(
            "ClusterAuthorizationRule", "CREATE",
            {"accessLevel": "User",
             "additionalRoles": [{"name": "d8:manage:all:manager"}],
             "subjects": [{"kind": "User", "name": "eve@corp"}]},
            username=CLUSTER_ADMIN))
        self.assertFalse(out.validations.data[0]["allowed"])

    def test_clusteradmin_can_write_user_authz_edit_additional_role(self):
        out = self.run_hook(ctx(
            "ClusterAuthorizationRule", "CREATE",
            {"accessLevel": "User",
             "additionalRoles": [{"name": "d8:manage:permission:module:user-authz:edit"}],
             "subjects": [{"kind": "User", "name": "peer@corp"}]},
            username=CLUSTER_ADMIN))
        tests.assert_validation_allowed(self, out, None)

    def test_clusteradmin_cannot_write_unknown_additional_role(self):
        out = self.run_hook(ctx(
            "ClusterAuthorizationRule", "CREATE",
            {"accessLevel": "User",
             "additionalRoles": [{"name": "cluster-write-all"}],
             "subjects": [{"kind": "User", "name": "eve@corp"}]},
            username=CLUSTER_ADMIN))
        self.assertFalse(out.validations.data[0]["allowed"])

    def test_clusteradmin_cannot_delete_superadmin_car(self):
        out = self.run_hook(ctx(
            "ClusterAuthorizationRule", "DELETE", None,
            old_spec={"accessLevel": "SuperAdmin",
                      "subjects": [{"kind": "User", "name": "eve@corp"}]},
            username=CLUSTER_ADMIN))
        self.assertFalse(out.validations.data[0]["allowed"])
        self.assertIn("user-authz:super-admin", out.validations.data[0]["message"])

    def test_clusteradmin_cannot_downgrade_superadmin_car(self):
        out = self.run_hook(ctx(
            "ClusterAuthorizationRule", "UPDATE",
            {"accessLevel": "User",
             "subjects": [{"kind": "User", "name": "eve@corp"}]},
            old_spec={"accessLevel": "SuperAdmin",
                      "subjects": [{"kind": "User", "name": "eve@corp"}]},
            username=CLUSTER_ADMIN))
        self.assertFalse(out.validations.data[0]["allowed"])
        self.assertIn("user-authz:super-admin", out.validations.data[0]["message"])

    def test_clusteradmin_cannot_repoint_superadmin_car(self):
        out = self.run_hook(ctx(
            "ClusterAuthorizationRule", "UPDATE",
            {"accessLevel": "SuperAdmin",
             "subjects": [{"kind": "User", "name": "other@corp"}]},
            old_spec={"accessLevel": "SuperAdmin",
                      "subjects": [{"kind": "User", "name": "eve@corp"}]},
            username=CLUSTER_ADMIN))
        self.assertFalse(out.validations.data[0]["allowed"])

    def test_clusteradmin_can_delete_clusteradmin_car(self):
        out = self.run_hook(ctx(
            "ClusterAuthorizationRule", "DELETE", None,
            old_spec={"accessLevel": "ClusterAdmin",
                      "subjects": [{"kind": "User", "name": "peer@corp"}]},
            username=CLUSTER_ADMIN))
        tests.assert_validation_allowed(self, out, None)

    def test_superadmin_can_delete_superadmin_car(self):
        out = self.run_hook(ctx(
            "ClusterAuthorizationRule", "DELETE", None,
            old_spec={"accessLevel": "SuperAdmin",
                      "subjects": [{"kind": "User", "name": "eve@corp"}]},
            username=SUPERADMIN))
        tests.assert_validation_allowed(self, out, None)

    def test_security_manager_cannot_delete_superadmin_car(self):
        extra = {assign.CRB_SNAP: [{"filterResult": {
            "name": "sec",
            "role": "d8:manage:security:manager",
            "userSubjects": [SECURITY],
            "groupSubjects": [],
            "saSubjects": [],
        }}]}
        out = self.run_hook(ctx(
            "ClusterAuthorizationRule", "DELETE", None,
            old_spec={"accessLevel": "SuperAdmin",
                      "subjects": [{"kind": "User", "name": "peer@corp"}]},
            username=SECURITY, extra_snaps=extra))
        self.assertFalse(out.validations.data[0]["allowed"])

    def test_security_manager_cannot_delete_clusteradmin_car(self):
        out = self.run_hook(ctx(
            "ClusterAuthorizationRule", "DELETE", None,
            old_spec={"accessLevel": "ClusterAdmin",
                      "subjects": [{"kind": "User", "name": "peer@corp"}]},
            username=SECURITY, extra_snaps=manager_snaps()))
        self.assertFalse(out.validations.data[0]["allowed"])

    def test_security_manager_can_delete_clustereditor_car(self):
        out = self.run_hook(ctx(
            "ClusterAuthorizationRule", "DELETE", None,
            old_spec={"accessLevel": "ClusterEditor",
                      "subjects": [{"kind": "User", "name": "peer@corp"}]},
            username=SECURITY, extra_snaps=manager_snaps()))
        tests.assert_validation_allowed(self, out, None)

    def test_deckhouse_sa_can_delete_superadmin_car(self):
        out = self.run_hook(ctx(
            "ClusterAuthorizationRule", "DELETE", None,
            old_spec={"accessLevel": "SuperAdmin",
                      "subjects": [{"kind": "User", "name": "eve@corp"}]},
            username="system:serviceaccount:d8-system:deckhouse"))
        tests.assert_validation_allowed(self, out, None)

    def test_clusteradmin_cannot_delete_car_with_cluster_admin_additional_role(self):
        out = self.run_hook(ctx(
            "ClusterAuthorizationRule", "DELETE", None,
            old_spec={"accessLevel": "User",
                      "additionalRoles": [{"name": "cluster-admin"}],
                      "subjects": [{"kind": "User", "name": "eve@corp"}]},
            username=CLUSTER_ADMIN))
        self.assertFalse(out.validations.data[0]["allowed"])

    def test_superadmin_can_write_superadmin_car(self):
        out = self.run_hook(ctx(
            "ClusterAuthorizationRule", "CREATE",
            {"accessLevel": "SuperAdmin",
             "subjects": [{"kind": "User", "name": "peer@corp"}]},
            username=SUPERADMIN))
        tests.assert_validation_allowed(self, out, None)

    def test_superadmin_group_member_can_write_superadmin_car(self):
        out = self.run_hook(ctx(
            "ClusterAuthorizationRule", "CREATE",
            {"accessLevel": "SuperAdmin",
             "subjects": [{"kind": "Group", "name": "more-admins"}]},
            username="someone@corp", groups=[PRIVILEGED_GROUP]))
        tests.assert_validation_allowed(self, out, None)

    def test_admin_ar_cannot_write_clusteradmin_car(self):
        extra = {assign.AR_SNAP: [{"filterResult": {
            "name": "ns-admin",
            "namespace": "app",
            "accessLevel": "Admin",
            "additionalRoles": [],
            "userSubjects": [HELPDESK],
            "groupSubjects": [],
            "saSubjects": [],
        }}]}
        out = self.run_hook(isolated_helpdesk_ctx(
            "ClusterAuthorizationRule", "CREATE",
            {"accessLevel": "ClusterAdmin",
             "subjects": [{"kind": "User", "name": "x@corp"}]},
            extra_snaps=extra))
        self.assertFalse(out.validations.data[0]["allowed"])

    def test_admin_ar_cannot_write_admin_car(self):
        extra = {assign.AR_SNAP: [{"filterResult": {
            "name": "ns-admin",
            "namespace": "app",
            "accessLevel": "Admin",
            "additionalRoles": [],
            "userSubjects": [HELPDESK],
            "groupSubjects": [],
            "saSubjects": [],
        }}]}
        out = self.run_hook(isolated_helpdesk_ctx(
            "ClusterAuthorizationRule", "CREATE",
            {"accessLevel": "Admin",
             "subjects": [{"kind": "User", "name": "x@corp"}]},
            extra_snaps=extra))
        self.assertFalse(out.validations.data[0]["allowed"])

    def test_emptied_superadmin_role_does_not_admit_superadmin_car(self):
        extra = {
            assign.CRB_SNAP: [{"filterResult": {
                "name": "sec",
                "role": "d8:manage:security:manager",
                "userSubjects": [SECURITY],
                "groupSubjects": [],
                "saSubjects": [],
            }}],
            assign.CROLE_SNAP: [clusterrole("user-authz:super-admin", [], {
                "can-assign-basic-max": "SuperAdmin",
                "can-assign-scope": "system",
                "can-assign-max-level": "superadmin",
            })],
        }
        out = self.run_hook(ctx(
            "ClusterAuthorizationRule", "CREATE",
            {"accessLevel": "SuperAdmin",
             "subjects": [{"kind": "User", "name": "eve@corp"}]},
            username=SECURITY, extra_snaps=extra))
        self.assertFalse(out.validations.data[0]["allowed"])
        self.assertIn("user-authz:super-admin", out.validations.data[0]["message"])

    def test_crb_security_manager_cannot_write_clusteradmin_car(self):
        # A manager assigns up to ClusterEditor, not ClusterAdmin.
        out = self.run_hook(ctx(
            "ClusterAuthorizationRule", "CREATE",
            {"accessLevel": "ClusterAdmin",
             "subjects": [{"kind": "User", "name": "peer@corp"}]},
            username=SECURITY, extra_snaps=manager_snaps()))
        self.assertFalse(out.validations.data[0]["allowed"])
        self.assertIn("user-authz:cluster-admin", out.validations.data[0]["message"])

    def test_crb_security_manager_writes_clustereditor_car(self):
        out = self.run_hook(ctx(
            "ClusterAuthorizationRule", "CREATE",
            {"accessLevel": "ClusterEditor",
             "subjects": [{"kind": "User", "name": "peer@corp"}]},
            username=SECURITY, extra_snaps=manager_snaps()))
        tests.assert_validation_allowed(self, out, None)

    def test_manager_cannot_open_the_system_namespaces(self):
        # Opening the system namespaces is a ClusterAdmin assignment, whatever the access level.
        opening = {
            "allowAccessToSystemNamespaces": {"allowAccessToSystemNamespaces": True},
            "matchAny": {"namespaceSelector": {"matchAny": True}},
            "label of d8-system": {"namespaceSelector": {"labelSelector": {
                "matchLabels": {"kubernetes.io/metadata.name": "d8-system"}}}},
            "label that no namespace has yet": {"namespaceSelector": {"labelSelector": {"matchLabels": {"team": "a"}}}},
            "NotIn": {"namespaceSelector": {"labelSelector": {"matchExpressions": [
                {"key": "team", "operator": "NotIn", "values": ["a"]}]}}},
            "empty labelSelector": {"namespaceSelector": {"labelSelector": {}}},
        }
        for name, scope in opening.items():
            with self.subTest(name):
                for username, allowed in ((SECURITY, False), (CLUSTER_ADMIN, True), (SUPERADMIN, True)):
                    spec = {"accessLevel": "Editor", "subjects": [{"kind": "User", "name": "peer@corp"}], **scope}
                    out = self.run_hook(ctx("ClusterAuthorizationRule", "CREATE", spec,
                                            username=username, extra_snaps=manager_snaps()))
                    self.assertEqual(out.validations.data[0]["allowed"], allowed, username)
                    if not allowed:
                        self.assertIn("opens the system namespaces", out.validations.data[0]["message"])

    def test_manager_writes_a_rule_for_application_namespaces(self):
        named = {"matchExpressions": [{"key": "kubernetes.io/metadata.name", "operator": "In", "values": ["app-a"]}]}
        for scope in ({}, {"namespaceSelector": {"labelSelector": named}}, {"limitNamespaces": ["app-.*"]}):
            with self.subTest(scope=scope):
                spec = {"accessLevel": "Editor", "subjects": [{"kind": "User", "name": "peer@corp"}], **scope}
                out = self.run_hook(ctx("ClusterAuthorizationRule", "CREATE", spec,
                                        username=SECURITY, extra_snaps=manager_snaps()))
                tests.assert_validation_allowed(self, out, None)

    def test_manager_cannot_open_the_system_namespaces_without_multitenancy(self):
        # With multi-tenancy off, or its state unknown, every rule reaches every namespace.
        for state in (False, None):
            with self.subTest(state=state):
                snaps = manager_snaps()
                snaps[assign.MT_STATE_SNAP] = [] if state is None else [{"filterResult": {"enableMultiTenancy": False}}]
                spec = {"accessLevel": "Editor", "subjects": [{"kind": "User", "name": "peer@corp"}]}
                out = self.run_hook(ctx("ClusterAuthorizationRule", "CREATE", spec,
                                        username=SECURITY, extra_snaps=snaps))
                self.assertFalse(out.validations.data[0]["allowed"])

    # A rule that opens the system namespaces makes its identities ClusterAdmin targets on every path.
    OPS_CAR = {"filterResult": {
        "name": "ops-system", "accessLevel": "Editor", "additionalRoles": [], "namespaceSelector": None,
        "limitNamespaces": [], "allowAccessToSystemNamespaces": True,
        "userSubjects": ["ops@corp"], "groupSubjects": ["ops"], "saSubjects": [],
    }}

    def ops_snaps(self):
        snaps = manager_snaps()
        snaps[assign.CAR_SNAP] = [self.OPS_CAR]
        return snaps

    def test_manager_cannot_join_a_group_that_reaches_the_system_namespaces(self):
        for username, allowed in ((SECURITY, False), (SUPERADMIN, True)):
            with self.subTest(username=username):
                out = self.run_hook(ctx("Group", "UPDATE",
                                        {"name": "ops", "members": [{"kind": "User", "name": "sec"}]},
                                        old_spec={"name": "ops", "members": []},
                                        username=username, extra_snaps=self.ops_snaps()))
                self.assertEqual(out.validations.data[0]["allowed"], allowed)

    def test_manager_cannot_create_a_user_for_an_email_that_reaches_the_system_namespaces(self):
        out = self.run_hook(ctx("User", "CREATE", {"email": "ops@corp"},
                                username=SECURITY, extra_snaps=self.ops_snaps()))
        self.assertFalse(out.validations.data[0]["allowed"])
        self.assertIn("user-authz:cluster-admin", out.validations.data[0]["message"])

    def test_manager_cannot_reset_a_user_that_reaches_the_system_namespaces(self):
        snaps = self.ops_snaps()
        snaps[assign.USER_SNAP] = [{"filterResult": {"name": "ops", "email": "ops@corp", "groups": []}}]
        out = self.run_hook(ctx("UserOperation", "CREATE", {"user": "ops", "type": "ResetPassword"},
                                username=SECURITY, extra_snaps=snaps))
        self.assertFalse(out.validations.data[0]["allowed"])

    def test_manager_cannot_connect_a_provider_that_asserts_an_identity_in_the_system_namespaces(self):
        provider = {"type": "OIDC", "displayName": "ops", "oidc": {"issuer": "https://idp", "clientID": "a"},
                    "allowedIdentities": {"emails": ["ops@corp"], "groups": ["nobody"]}}
        out = self.run_hook(ctx("DexProvider", "CREATE", provider, username=SECURITY, extra_snaps=self.ops_snaps()))
        self.assertFalse(out.validations.data[0]["allowed"])

    def test_manager_cannot_add_a_rule_for_a_subject_already_in_the_system_namespaces(self):
        # The authorization webhook joins the rules of a subject: this Editor rule would work there too.
        for subjects in ([{"kind": "Group", "name": "ops"}], [{"kind": "User", "name": "ops@corp"}]):
            with self.subTest(subjects=subjects):
                out = self.run_hook(ctx("ClusterAuthorizationRule", "CREATE",
                                        {"accessLevel": "Editor", "subjects": subjects},
                                        username=SECURITY, extra_snaps=self.ops_snaps()))
                self.assertFalse(out.validations.data[0]["allowed"])
                self.assertIn("opens the system namespaces", out.validations.data[0]["message"])

    @staticmethod
    def group_snap(name, *members):
        return {"filterResult": {"name": name, "members": [{"kind": kind, "name": m} for kind, m in members]}}

    def test_manager_cannot_add_a_rule_that_joins_a_reaching_rule_through_groups(self):
        # The authorization webhook joins the rules of a request: of its user and of every group in its token.
        u = {"filterResult": {"name": "u", "email": "u@corp", "groups": []}}
        cases = {
            "a member of devs is in ops": ([self.group_snap("devs", ("User", "u")), self.group_snap("ops", ("User", "u"))],
                                           [u], "devs"),
            "devs is nested in ops": ([self.group_snap("ops", ("Group", "devs")), self.group_snap("devs")], [], "devs"),
            "ops is nested in top": ([self.group_snap("top", ("Group", "ops")), self.group_snap("ops")], [], "ops"),
        }
        top_car = {"filterResult": {**self.OPS_CAR["filterResult"], "name": "top-system",
                                    "userSubjects": [], "groupSubjects": ["top"]}}
        for name, (groups, users, target) in cases.items():
            with self.subTest(name):
                snaps = self.ops_snaps()
                snaps[assign.CAR_SNAP] = [top_car] if target == "ops" else [self.OPS_CAR]
                snaps[assign.GROUP_SNAP] = groups
                snaps[assign.USER_SNAP] = users
                for username, allowed in ((SECURITY, False), (SUPERADMIN, True)):
                    out = self.run_hook(ctx("ClusterAuthorizationRule", "CREATE",
                                            {"accessLevel": "Editor", "subjects": [{"kind": "Group", "name": target}]},
                                            username=username, extra_snaps=snaps))
                    self.assertEqual(out.validations.data[0]["allowed"], allowed, username)

    def test_manager_cannot_add_a_rule_that_joins_a_reaching_rule_of_their_own(self):
        cases = {
            "an IdP group of the manager reaches": (
                [{"kind": "User", "name": SECURITY}], ["ops"], self.OPS_CAR),
            "the manager reaches, the rule is for an IdP group of theirs": (
                [{"kind": "Group", "name": "idp-team"}], ["idp-team"],
                {"filterResult": {**self.OPS_CAR["filterResult"], "userSubjects": [SECURITY], "groupSubjects": []}}),
            "every authenticated request reaches": (
                [{"kind": "User", "name": SECURITY}], [],
                {"filterResult": {**self.OPS_CAR["filterResult"], "userSubjects": [],
                                  "groupSubjects": ["system:authenticated"]}}),
        }
        for name, (subjects, token_groups, reaching) in cases.items():
            with self.subTest(name):
                snaps = manager_snaps()
                snaps[assign.CAR_SNAP] = [reaching]
                out = self.run_hook(ctx("ClusterAuthorizationRule", "CREATE",
                                        {"accessLevel": "Editor", "subjects": subjects},
                                        username=SECURITY, groups=token_groups, extra_snaps=snaps))
                self.assertFalse(out.validations.data[0]["allowed"])
                self.assertIn("opens the system namespaces", out.validations.data[0]["message"])

    def test_manager_cannot_add_a_rule_for_a_virtual_group_that_joins_a_reaching_rule(self):
        # A rule for system:authenticated or system:serviceaccounts[:<namespace>] applies to every such request.
        def reaching(**subjects):
            return {"filterResult": {**self.OPS_CAR["filterResult"], "accessLevel": "User", "userSubjects": [],
                                     "groupSubjects": [], "saSubjects": [], **subjects}}
        local_user = {"filterResult": {"name": "u", "email": "u@corp", "groups": []}}
        cases = {
            "every request, a local user reaches": (
                [{"kind": "Group", "name": "system:authenticated"}], reaching(userSubjects=["u@corp"]), [local_user]),
            "every request, an IdP group reaches": (
                [{"kind": "Group", "name": "system:authenticated"}], reaching(groupSubjects=["idp-team"]), []),
            "the ServiceAccounts of app, app/bot reaches": (
                [{"kind": "Group", "name": "system:serviceaccounts:app"}], reaching(saSubjects=["app:bot"]), []),
            "every ServiceAccount, app/bot reaches": (
                [{"kind": "Group", "name": "system:serviceaccounts"}], reaching(saSubjects=["app:bot"]), []),
            "app/bot named as a User, the ServiceAccount reaches": (
                [{"kind": "User", "name": "system:serviceaccount:app:bot"}], reaching(saSubjects=["app:bot"]), []),
            "app/bot, the ServiceAccount named as a User reaches": (
                [{"kind": "ServiceAccount", "namespace": "app", "name": "bot"}],
                reaching(userSubjects=["system:serviceaccount:app:bot"]), []),
        }
        for name, (subjects, reaching_car, users) in cases.items():
            with self.subTest(name):
                snaps = manager_snaps()
                snaps[assign.CAR_SNAP] = [reaching_car]
                snaps[assign.USER_SNAP] = users
                for username, allowed in ((SECURITY, False), (SUPERADMIN, True)):
                    out = self.run_hook(ctx("ClusterAuthorizationRule", "CREATE",
                                            {"accessLevel": "Editor", "subjects": subjects},
                                            username=username, extra_snaps=snaps))
                    self.assertEqual(out.validations.data[0]["allowed"], allowed, username)
                    if not allowed:
                        self.assertIn("opens the system namespaces", out.validations.data[0]["message"])

    def test_manager_cannot_add_a_reaching_member_to_a_group_with_rules(self):
        editor = {"filterResult": {**self.OPS_CAR["filterResult"], "name": "devs-edit",
                                   "allowAccessToSystemNamespaces": False, "userSubjects": [],
                                   "groupSubjects": ["devs"]}}
        ops_user = {"filterResult": {"name": "o", "email": "ops@corp", "groups": []}}
        peer = {"filterResult": {"name": "p", "email": "peer@corp", "groups": []}}
        cases = {
            "a user with a reaching rule": ("UPDATE", [{"kind": "User", "name": "o"}], False),
            "a group with a reaching rule": ("UPDATE", [{"kind": "Group", "name": "ops"}], False),
            "a new group with a reaching member": ("CREATE", [{"kind": "User", "name": "o"}], False),
            "a user without one": ("UPDATE", [{"kind": "User", "name": "p"}], True),
        }
        for name, (operation, members, allowed) in cases.items():
            with self.subTest(name):
                snaps = manager_snaps()
                snaps[assign.CAR_SNAP] = [self.OPS_CAR, editor]
                snaps[assign.USER_SNAP] = [ops_user, peer]
                snaps[assign.GROUP_SNAP] = [self.group_snap("ops")]
                old = None if operation == "CREATE" else {"name": "devs", "members": []}
                out = self.run_hook(ctx("Group", operation, {"name": "devs", "members": members}, old_spec=old,
                                        username=SECURITY, extra_snaps=snaps))
                self.assertEqual(out.validations.data[0]["allowed"], allowed)
                if not allowed:
                    self.assertIn("lets into the system namespaces", out.validations.data[0]["message"])
        # a member that was already there is not added by the write
        snaps = manager_snaps()
        snaps[assign.CAR_SNAP] = [self.OPS_CAR, editor]
        snaps[assign.USER_SNAP] = [ops_user]
        kept = [{"kind": "User", "name": "o"}]
        out = self.run_hook(ctx("Group", "UPDATE", {"name": "devs", "members": kept, "x": 1},
                                old_spec={"name": "devs", "members": kept}, username=SECURITY, extra_snaps=snaps))
        tests.assert_validation_allowed(self, out, None)

    def test_manager_cannot_rename_a_group_onto_a_name_with_rules(self):
        # A rename gives every member the rules of the new name: here u, whom another rule lets into the
        # system namespaces, would get the Editor rule of devs there too.
        reaching = {"filterResult": {**self.OPS_CAR["filterResult"], "accessLevel": "User",
                                     "userSubjects": ["u@corp"], "groupSubjects": []}}
        editors = {"filterResult": {**self.OPS_CAR["filterResult"], "name": "devs-edit",
                                    "allowAccessToSystemNamespaces": False, "userSubjects": [],
                                    "groupSubjects": ["devs"]}}
        snaps = manager_snaps()
        snaps[assign.CAR_SNAP] = [reaching, editors]
        snaps[assign.USER_SNAP] = [{"filterResult": {"name": "u", "email": "u@corp", "groups": []}}]
        members = [{"kind": "User", "name": "u"}]
        for old_name, username, allowed in (("tmp", SECURITY, False), ("tmp", SUPERADMIN, True), ("devs", SECURITY, True)):
            with self.subTest(old_name=old_name, username=username):
                out = self.run_hook(ctx("Group", "UPDATE", {"name": "devs", "members": members},
                                        old_spec={"name": old_name, "members": members},
                                        username=username, extra_snaps=snaps))
                self.assertEqual(out.validations.data[0]["allowed"], allowed)

    def test_manager_cannot_join_a_group_nested_in_a_privileged_one(self):
        # A member of devs is a member of admins too, and gets the rules of both.
        admins = {"filterResult": {**self.OPS_CAR["filterResult"], "name": "admins", "accessLevel": "ClusterAdmin",
                                   "allowAccessToSystemNamespaces": False, "userSubjects": [],
                                   "groupSubjects": ["admins"]}}
        snaps = manager_snaps()
        snaps[assign.CAR_SNAP] = [admins]
        snaps[assign.GROUP_SNAP] = [self.group_snap("admins", ("Group", "devs"))]
        out = self.run_hook(ctx("Group", "UPDATE", {"name": "devs", "members": [{"kind": "User", "name": "sec"}]},
                                old_spec={"name": "devs", "members": []}, username=SECURITY, extra_snaps=snaps))
        self.assertFalse(out.validations.data[0]["allowed"])
        self.assertIn("user-authz:cluster-admin", out.validations.data[0]["message"])

    def test_manager_cannot_turn_multitenancy_off(self):
        def mc(settings):
            return {"apiVersion": "deckhouse.io/v1alpha1", "kind": "ModuleConfig",
                    "metadata": {"name": "user-authz"}, "spec": {"version": 1, "settings": settings}}
        for username, allowed in ((SECURITY, False), (CLUSTER_ADMIN, True), (SUPERADMIN, True)):
            with self.subTest(username=username):
                c = ctx("ModuleConfig", "UPDATE", {}, username=username, extra_snaps=manager_snaps())
                c.review.request.object = DotMap(mc({"enableMultiTenancy": False}))
                c.review.request.oldObject = DotMap(mc({"enableMultiTenancy": True}))
                out = self.run_hook(c)
                self.assertEqual(out.validations.data[0]["allowed"], allowed, username)
                if not allowed:
                    self.assertIn("turning multi-tenancy off", out.validations.data[0]["message"])
        # turning it on, an unrelated edit and another ModuleConfig are not checked
        for name, old, new in (("user-authz", {"enableMultiTenancy": False}, {"enableMultiTenancy": True}),
                               ("user-authz", {"x": 1}, {"x": 2}),
                               ("prometheus", {"enableMultiTenancy": True}, {"enableMultiTenancy": False})):
            with self.subTest(name=name, old=old, new=new):
                c = ctx("ModuleConfig", "UPDATE", {}, username=SECURITY, extra_snaps=manager_snaps())
                obj, prev = mc(new), mc(old)
                obj["metadata"]["name"] = prev["metadata"]["name"] = name
                c.review.request.object = DotMap(obj)
                c.review.request.oldObject = DotMap(prev)
                tests.assert_validation_allowed(self, self.run_hook(c), None)

    def test_manager_cannot_take_a_rule_out_of_the_system_namespaces(self):
        # An UPDATE is measured on both sides, so narrowing a rule that opens them is refused too.
        spec = {"accessLevel": "Editor", "subjects": [{"kind": "User", "name": "peer@corp"}]}
        out = self.run_hook(ctx("ClusterAuthorizationRule", "UPDATE", spec,
                                old_spec={**spec, "allowAccessToSystemNamespaces": True},
                                username=SECURITY, extra_snaps=manager_snaps()))
        self.assertFalse(out.validations.data[0]["allowed"])

    def test_crb_security_manager_cannot_write_superadmin_car(self):
        extra = {assign.CRB_SNAP: [{"filterResult": {
            "name": "sec",
            "role": "d8:manage:security:manager",
            "userSubjects": [SECURITY],
            "groupSubjects": [],
            "saSubjects": [],
        }}]}
        out = self.run_hook(ctx(
            "ClusterAuthorizationRule", "CREATE",
            {"accessLevel": "SuperAdmin",
             "subjects": [{"kind": "User", "name": "peer@corp"}]},
            username=SECURITY, extra_snaps=extra))
        self.assertFalse(out.validations.data[0]["allowed"])

    def test_empty_project_binding_snapshots_need_no_api_reads(self):
        context = isolated_helpdesk_ctx("User", "CREATE", {"email": "dev@corp"})
        with mock.patch("subprocess.run") as read:
            tests.assert_validation_allowed(self, self.run_hook(context), None)
            read.assert_not_called()

    def test_missing_identity_context_is_checked_against_the_exact_crd(self):
        for snapshot, plural in ((assign.CPRB_SNAP, "clusterprojectrolebindings"),
                                 (assign.PRB_SNAP, "projectrolebindings"),
                                 (assign.USER_SNAP, "users"),
                                 (assign.GROUP_SNAP, "groups")):
            for present in (False, True):
                with self.subTest(snapshot=snapshot, present=present), mock.patch("subprocess.run") as read:
                    context = isolated_helpdesk_ctx("User", "CREATE", {"email": "dev@corp"})
                    del context.snapshots[snapshot]
                    read.return_value.stdout = '{"items": [{}]}' if present else '{"items": []}'
                    result = self.run_hook(context).validations.data[0]
                    self.assertEqual(result["allowed"], not present)
                    read.assert_called_once()
                    self.assertTrue(read.call_args.args[0][-1].endswith("metadata.name=" + plural + ".deckhouse.io"))

    def test_missing_membership_data_blocks_rule_changes_while_crd_exists(self):
        for snapshot in (assign.USER_SNAP, assign.GROUP_SNAP):
            with self.subTest(snapshot=snapshot), mock.patch("subprocess.run") as read:
                context = isolated_helpdesk_ctx("ClusterAuthorizationRule", "CREATE", {"accessLevel": "User"})
                del context.snapshots[snapshot]
                read.return_value.stdout = '{"items": [{}]}'
                result = self.run_hook(context).validations.data[0]
                self.assertFalse(result["allowed"])
                self.assertIn("synchronized", result["message"])

    def test_malformed_snapshot_is_not_an_empty_collection(self):
        context = isolated_helpdesk_ctx("User", "CREATE", {"email": "dev@corp"})
        context.snapshots[assign.GROUP_SNAP] = {}
        with mock.patch("subprocess.run") as read:
            self.assertFalse(self.run_hook(context).validations.data[0]["allowed"])
            read.assert_not_called()

    def test_cannot_verify_missing_project_binding_apis(self):
        for failure in (OSError(), TimeoutExpired("kubectl", 3), CalledProcessError(1, "kubectl")):
            with self.subTest(failure=failure), mock.patch("subprocess.run", side_effect=failure):
                context = isolated_helpdesk_ctx("User", "CREATE", {"email": "dev@corp"})
                del context.snapshots[assign.PRB_SNAP]
                self.assertFalse(self.run_hook(context).validations.data[0]["allowed"])

    def test_requests_without_grant_checks_do_not_read_missing_binding_crds(self):
        logout = {"type": "Logout", "user": "member"}
        cases = [
            ctx("UserOperation", "CREATE", logout, username=assign.USER_API_SA),
            dex_ctx("UPDATE", dex_oidc(displayName="renamed"), old_spec=P1),
        ]
        for context in cases:
            with self.subTest(kind=context.review.request.kind.kind), mock.patch(
                    "subprocess.run", side_effect=TimeoutExpired("kubectl", 3)) as read:
                del context.snapshots[assign.PRB_SNAP]
                tests.assert_validation_allowed(self, self.run_hook(context), None)
                read.assert_not_called()

    def test_requests_that_need_grants_still_require_binding_context(self):
        cases = [
            ctx("UserOperation", "CREATE", {"type": "Logout", "user": "member"}),
            dex_ctx("UPDATE", dex_oidc(enabled=True), old_spec=P1),
        ]
        for context in cases:
            with self.subTest(kind=context.review.request.kind.kind), mock.patch(
                    "subprocess.run", side_effect=TimeoutExpired("kubectl", 3)) as read:
                del context.snapshots[assign.PRB_SNAP]
                result = self.run_hook(context).validations.data[0]
                self.assertFalse(result["allowed"])
                self.assertIn("synchronized", result["message"])
                read.assert_called_once()

    def test_only_a_confirmed_absence_allows_identity_changes(self):
        for response in ("", "{}", '{"items": null}', '{"items": [{}]}'):
            with self.subTest(response=response), mock.patch("subprocess.run") as read:
                read.return_value.stdout = response
                context = isolated_helpdesk_ctx("Group", "CREATE", {"name": "dev"})
                del context.snapshots[assign.CPRB_SNAP]
                self.assertFalse(self.run_hook(context).validations.data[0]["allowed"])

    def test_check_grants_from_each_available_snapshot(self):
        for snapshot, role in ((assign.CPRB_SNAP, "d8:project:admin"),
                               (assign.PRB_SNAP, "d8:namespace:admin"),
                               (assign.CRB_SNAP, "cluster-admin")):
            with self.subTest(snapshot=snapshot), mock.patch("subprocess.run") as read:
                read.return_value.stdout = '{"items": []}'
                extra = {snapshot: [{"filterResult": {"role": role, "userSubjects": ["admin@corp"]}}]}
                context = isolated_helpdesk_ctx("User", "CREATE", {"email": "admin@corp"}, extra_snaps=extra)
                for other in (assign.CPRB_SNAP, assign.PRB_SNAP):
                    if other != snapshot:
                        del context.snapshots[other]
                result = self.run_hook(context).validations.data[0]
                self.assertFalse(result["allowed"])
                self.assertIn(role, result["message"])

    def test_no_project_binding_apis(self):
        with mock.patch("subprocess.run") as read:
            read.return_value.stdout = '{"items": []}'
            context = isolated_helpdesk_ctx("User", "CREATE", {"email": "dev@corp"})
            del context.snapshots[assign.PRB_SNAP], context.snapshots[assign.CPRB_SNAP]
            tests.assert_validation_allowed(self, self.run_hook(context), None)
            path = "/apis/apiextensions.k8s.io/v1/customresourcedefinitions?fieldSelector=metadata.name="
            self.assertCountEqual([call.args[0] for call in read.call_args_list], [
                ["kubectl", "get", "--raw", path + "clusterprojectrolebindings.deckhouse.io"],
                ["kubectl", "get", "--raw", path + "projectrolebindings.deckhouse.io"],
            ])
            first, second = [call.kwargs["timeout"] for call in read.call_args_list]
            self.assertTrue(0 < second <= first <= 3)

    def test_helpdesk_cannot_recreate_user_holding_project_admin_via_cprb(self):
        # a ClusterProjectRoleBinding occupies the email like a ClusterRoleBinding does
        extra = {assign.CPRB_SNAP: [{"filterResult": {
            "name": "team-admins",
            "namespace": "",
            "role": "d8:project:admin",
            "userSubjects": ["padmin@corp"],
            "groupSubjects": [],
            "saSubjects": [],
        }}]}
        out = self.run_hook(isolated_helpdesk_ctx(
            "User", "CREATE", {"email": "padmin@corp"}, extra_snaps=extra))
        self.assertFalse(out.validations.data[0]["allowed"])
        self.assertIn("d8:project:admin", out.validations.data[0]["message"])

    def test_helpdesk_cannot_recreate_user_holding_namespace_admin_via_prb(self):
        extra = {assign.PRB_SNAP: [{"filterResult": {
            "name": "ns-admins",
            "namespace": "team",
            "role": "d8:namespace:admin",
            "userSubjects": ["nadmin@corp"],
            "groupSubjects": [],
            "saSubjects": [],
        }}]}
        out = self.run_hook(isolated_helpdesk_ctx(
            "User", "CREATE", {"email": "nadmin@corp"}, extra_snaps=extra))
        self.assertFalse(out.validations.data[0]["allowed"])

    def test_clusteradmin_can_recreate_user_holding_project_admin_via_cprb(self):
        extra = {assign.CPRB_SNAP: [{"filterResult": {
            "name": "team-admins",
            "namespace": "",
            "role": "d8:project:admin",
            "userSubjects": ["padmin@corp"],
            "groupSubjects": [],
            "saSubjects": [],
        }}]}
        out = self.run_hook(ctx(
            "User", "CREATE", {"email": "padmin@corp"}, username=CLUSTER_ADMIN, extra_snaps=extra))
        tests.assert_validation_allowed(self, out, None)

    def test_cluster_admin_crb_can_write_superadmin_car(self):
        out = self.run_hook(ctx(
            "ClusterAuthorizationRule", "CREATE",
            {"accessLevel": "SuperAdmin",
             "subjects": [{"kind": "User", "name": "peer@corp"}]},
            username=GITOPS, groups=GITOPS_GROUPS, extra_snaps=gitops_crb()))
        tests.assert_validation_allowed(self, out, None)

    def test_cluster_admin_crb_can_write_cluster_admin_additional_role(self):
        out = self.run_hook(ctx(
            "ClusterAuthorizationRule", "CREATE",
            {"accessLevel": "User",
             "additionalRoles": [{"apiGroup": "rbac.authorization.k8s.io",
                                  "kind": "ClusterRole", "name": "cluster-admin"}],
             "subjects": [{"kind": "User", "name": "peer@corp"}]},
            username=GITOPS, groups=GITOPS_GROUPS, extra_snaps=gitops_crb()))
        tests.assert_validation_allowed(self, out, None)

    def test_cluster_admin_crb_can_delete_superadmin_car(self):
        out = self.run_hook(ctx(
            "ClusterAuthorizationRule", "DELETE", None,
            old_spec={"accessLevel": "SuperAdmin",
                      "subjects": [{"kind": "User", "name": "eve@corp"}]},
            username=GITOPS, groups=GITOPS_GROUPS, extra_snaps=gitops_crb()))
        tests.assert_validation_allowed(self, out, None)

    def test_cluster_admin_crb_can_write_group_bound_to_cluster_admin(self):
        extra = gitops_crb()
        extra[assign.CRB_SNAP].append(platform_admins_crb())
        out = self.run_hook(ctx(
            "Group", "UPDATE",
            {"name": "platform-admins", "members": [{"kind": "User", "name": "ops"}]},
            old_spec={"name": "platform-admins", "members": []},
            username=GITOPS, groups=GITOPS_GROUPS, extra_snaps=extra))
        tests.assert_validation_allowed(self, out, None)

    def test_cluster_admin_crb_can_recreate_superadmin_user(self):
        out = self.run_hook(ctx(
            "User", "CREATE", {"email": PRIVILEGED_EMAIL},
            username=GITOPS, groups=GITOPS_GROUPS, extra_snaps=gitops_crb()))
        tests.assert_validation_allowed(self, out, None)

    def test_limited_car_with_cluster_admin_cannot_write_superadmin_car(self):
        out = self.run_hook(ctx(
            "ClusterAuthorizationRule", "CREATE",
            {"accessLevel": "SuperAdmin",
             "subjects": [{"kind": "User", "name": "peer@corp"}]},
            username=GITOPS, groups=GITOPS_GROUPS,
            extra_snaps=limited_car_with_cluster_admin(limitNamespaces=["app-.*"])))
        self.assertFalse(out.validations.data[0]["allowed"])
        self.assertIn("user-authz:super-admin", out.validations.data[0]["message"])

    def test_limited_car_that_allows_system_namespaces_cannot_write_superadmin_car(self):
        out = self.run_hook(ctx(
            "ClusterAuthorizationRule", "CREATE",
            {"accessLevel": "SuperAdmin",
             "subjects": [{"kind": "User", "name": "peer@corp"}]},
            username=GITOPS, groups=GITOPS_GROUPS,
            extra_snaps=limited_car_with_cluster_admin(limitNamespaces=["app-.*"],
                                                       allowAccessToSystemNamespaces=True)))
        self.assertFalse(out.validations.data[0]["allowed"])
        self.assertIn("user-authz:super-admin", out.validations.data[0]["message"])

    def test_open_car_counts_as_full_access_only_without_multitenancy(self):
        # A rule without namespace limits and without allowAccessToSystemNamespaces: with multi-tenancy
        # on, the authorization webhook keeps it out of the system namespaces; without it, the rule
        # reaches every namespace. A missing state ConfigMap counts as on.
        spec = {"accessLevel": "SuperAdmin", "subjects": [{"kind": "User", "name": "peer@corp"}]}
        for multitenancy in (False, True, None):
            with self.subTest(multitenancy=multitenancy):
                extra = limited_car_with_cluster_admin()
                if multitenancy is not None:
                    extra[assign.MT_STATE_SNAP] = [{"filterResult": {"enableMultiTenancy": multitenancy}}]
                out = self.run_hook(ctx("ClusterAuthorizationRule", "CREATE", spec,
                                        username=GITOPS, groups=GITOPS_GROUPS, extra_snaps=extra))
                self.assertEqual(out.validations.data[0]["allowed"], multitenancy is False)

    def test_selector_car_with_cluster_admin_cannot_write_group_bound_to_cluster_admin(self):
        extra = limited_car_with_cluster_admin(
            namespaceSelector={"labelSelector": {"matchLabels": {"team": "apps"}}})
        extra[assign.CRB_SNAP].append(platform_admins_crb())
        out = self.run_hook(ctx(
            "Group", "UPDATE",
            {"name": "platform-admins", "members": [{"kind": "User", "name": "ops"}]},
            old_spec={"name": "platform-admins", "members": []},
            username=GITOPS, groups=GITOPS_GROUPS, extra_snaps=extra))
        self.assertFalse(out.validations.data[0]["allowed"])
        self.assertIn("cluster-admin", out.validations.data[0]["message"])

    def test_group_occupied_name_denied_for_helpdesk(self):
        out = self.run_hook(isolated_helpdesk_ctx(
            "Group", "CREATE", {"name": PRIVILEGED_GROUP, "members": []}))
        self.assertFalse(out.validations.data[0]["allowed"])

    def test_group_ordinary_name_allowed(self):
        out = self.run_hook(isolated_helpdesk_ctx(
            "Group", "CREATE", {"name": "devs", "members": []}))
        tests.assert_validation_allowed(self, out, None)

    def test_group_member_change_on_superadmin_group_denied(self):
        out = self.run_hook(isolated_helpdesk_ctx(
            "Group", "UPDATE",
            {"name": PRIVILEGED_GROUP, "members": [{"kind": "User", "name": HELPDESK}]},
            old_spec={"name": PRIVILEGED_GROUP, "members": []}))
        self.assertFalse(out.validations.data[0]["allowed"])

    def test_forged_custom_range_labels_are_ignored(self):
        extra = {
            assign.CRB_SNAP: [{"filterResult": {
                "name": "pwn",
                "role": "pwn",
                "userSubjects": [HELPDESK],
                "groupSubjects": [],
                "saSubjects": [],
            }}],
            assign.CROLE_SNAP: [clusterrole("pwn", [], {
                "can-assign-max-level": "superadmin",
                "can-assign-basic-max": "SuperAdmin",
            })],
        }
        out = self.run_hook(isolated_helpdesk_ctx(
            "ClusterAuthorizationRule", "CREATE",
            {"accessLevel": "SuperAdmin",
             "subjects": [{"kind": "User", "name": "x@corp"}]},
            extra_snaps=extra))
        self.assertFalse(out.validations.data[0]["allowed"])

    def test_clusteradmin_cannot_relabel_own_role_to_superadmin(self):
        out = self.run_hook(ctx(
            "ClusterRole", "UPDATE",
            {"name": "user-authz:cluster-admin", "rules": STAR},
            old_spec={"name": "user-authz:cluster-admin", "rules": STAR},
            username=CLUSTER_ADMIN,
            labels={"user-authz.deckhouse.io/can-assign-basic-max": "SuperAdmin"},
            old_labels={"user-authz.deckhouse.io/can-assign-basic-max": "ClusterAdmin"},
            api_group="rbac.authorization.k8s.io"))
        self.assertFalse(out.validations.data[0]["allowed"])

    def test_deckhouse_can_write_can_assign_labels(self):
        out = self.run_hook(ctx(
            "ClusterRole", "UPDATE",
            {"name": "d8:manage:security:manager", "rules": []},
            old_spec={"name": "d8:manage:security:manager", "rules": []},
            username="system:serviceaccount:d8-system:deckhouse",
            labels={"user-authz.deckhouse.io/can-assign-basic-max": "ClusterAdmin"},
            old_labels={},
            api_group="rbac.authorization.k8s.io"))
        tests.assert_validation_allowed(self, out, None)

    def test_helpdesk_cannot_reset_superadmin_via_useroperation(self):
        extra = {
            assign.USER_SNAP: [{"filterResult": {
                "name": "root", "email": PRIVILEGED_EMAIL, "groups": [],
            }}],
        }
        out = self.run_hook(isolated_helpdesk_ctx(
            "UserOperation", "CREATE",
            {"user": "root", "type": "ResetPassword", "initiatorType": "admin"},
            extra_snaps=extra))
        self.assertFalse(out.validations.data[0]["allowed"])
        self.assertIn("user-authz:super-admin", out.validations.data[0]["message"])

    def test_helpdesk_initiator_self_does_not_bypass_useroperation(self):
        extra = {
            assign.USER_SNAP: [{"filterResult": {
                "name": "root", "email": PRIVILEGED_EMAIL, "groups": [],
            }}],
        }
        out = self.run_hook(isolated_helpdesk_ctx(
            "UserOperation", "CREATE",
            {"user": "root", "type": "ResetPassword", "initiatorType": "self"},
            extra_snaps=extra))
        self.assertFalse(out.validations.data[0]["allowed"])

    def test_helpdesk_can_reset_ordinary_user(self):
        extra = {
            assign.USER_SNAP: [{"filterResult": {
                "name": "dev", "email": "dev@corp", "groups": [],
            }}],
        }
        out = self.run_hook(isolated_helpdesk_ctx(
            "UserOperation", "CREATE",
            {"user": "dev", "type": "ResetPassword"},
            extra_snaps=extra))
        tests.assert_validation_allowed(self, out, None)

    def test_useroperation_target_email_superadmin_denied(self):
        out = self.run_hook(isolated_helpdesk_ctx(
            "UserOperation", "CREATE",
            {"type": "Lock", "target": {"connectorID": "ldap", "email": PRIVILEGED_EMAIL}}))
        self.assertFalse(out.validations.data[0]["allowed"])

    def test_useroperation_membership_superadmin_denied(self):
        extra = {
            assign.USER_SNAP: [{"filterResult": {
                "name": "admin", "email": "admin@deckhouse.io", "groups": [],
            }}],
            assign.GROUP_SNAP: [{"filterResult": {
                "name": PRIVILEGED_GROUP, "members": ["admin"],
            }}],
        }
        out = self.run_hook(isolated_helpdesk_ctx(
            "UserOperation", "CREATE",
            {"user": "admin", "type": "ResetPassword"},
            extra_snaps=extra))
        self.assertFalse(out.validations.data[0]["allowed"])

    def test_user_api_sa_can_reset_superadmin(self):
        extra = {
            assign.USER_SNAP: [{"filterResult": {
                "name": "root", "email": PRIVILEGED_EMAIL, "groups": [],
            }}],
        }
        out = self.run_hook(ctx(
            "UserOperation", "CREATE",
            {"user": "root", "type": "ResetPassword", "initiatorType": "self"},
            username=assign.USER_API_SA, extra_snaps=extra))
        tests.assert_validation_allowed(self, out, None)

    def test_superadmin_can_reset_superadmin_via_useroperation(self):
        extra = {
            assign.USER_SNAP: [{"filterResult": {
                "name": "root", "email": PRIVILEGED_EMAIL, "groups": [],
            }}],
        }
        out = self.run_hook(ctx(
            "UserOperation", "CREATE",
            {"user": "root", "type": "ResetPassword"},
            username=SUPERADMIN, extra_snaps=extra))
        tests.assert_validation_allowed(self, out, None)

    def test_cluster_admin_crb_can_reset_superadmin_via_useroperation(self):
        extra = gitops_crb()
        extra[assign.USER_SNAP] = [{"filterResult": {
            "name": "root", "email": PRIVILEGED_EMAIL, "groups": [],
        }}]
        out = self.run_hook(ctx(
            "UserOperation", "CREATE",
            {"user": "root", "type": "ResetPassword"},
            username=GITOPS, groups=GITOPS_GROUPS, extra_snaps=extra))
        tests.assert_validation_allowed(self, out, None)

    def test_limited_car_with_cluster_admin_cannot_reset_superadmin_via_useroperation(self):
        extra = limited_car_with_cluster_admin(limitNamespaces=["app-.*"])
        extra[assign.USER_SNAP] = [{"filterResult": {
            "name": "root", "email": PRIVILEGED_EMAIL, "groups": [],
        }}]
        out = self.run_hook(ctx(
            "UserOperation", "CREATE",
            {"user": "root", "type": "ResetPassword"},
            username=GITOPS, groups=GITOPS_GROUPS, extra_snaps=extra))
        self.assertFalse(out.validations.data[0]["allowed"])

    def test_clusterrole_cannot_claim_platform_heritage(self):
        out = self.run_hook(ctx(
            "ClusterRole", "CREATE",
            {"name": "d8:manage:pwned:admin", "rules": []},
            username=CLUSTER_ADMIN,
            labels={"heritage": "deckhouse"}))
        self.assertFalse(out.validations.data[0]["allowed"])
        self.assertIn("heritage: deckhouse", out.validations.data[0]["message"])

    def test_clusterrole_platform_name_without_heritage_allowed(self):
        out = self.run_hook(ctx(
            "ClusterRole", "CREATE",
            {"name": "d8:manage:pwned:admin", "rules": []},
            username=CLUSTER_ADMIN))
        tests.assert_validation_allowed(self, out, None)

    def test_clusterrole_custom_name_with_heritage_allowed(self):
        out = self.run_hook(ctx(
            "ClusterRole", "CREATE",
            {"name": "d8:custom:app", "rules": []},
            username=CLUSTER_ADMIN,
            labels={"heritage": "deckhouse"}))
        tests.assert_validation_allowed(self, out, None)

    def test_deckhouse_sa_can_install_platform_clusterrole(self):
        out = self.run_hook(ctx(
            "ClusterRole", "CREATE",
            {"name": "d8:manage:all:admin", "rules": []},
            username="system:serviceaccount:d8-system:deckhouse",
            labels={"heritage": "deckhouse"}))
        tests.assert_validation_allowed(self, out, None)

    def test_clusterrole_unrelated_label_change_allowed(self):
        out = self.run_hook(ctx(
            "ClusterRole", "UPDATE",
            {"name": "custom", "rules": []},
            old_spec={"name": "custom", "rules": []},
            username=CLUSTER_ADMIN,
            labels={"foo": "bar"},
            old_labels={"foo": "baz"},
            api_group="rbac.authorization.k8s.io"))
        tests.assert_validation_allowed(self, out, None)


# --- DexProvider gate: spec.md M1/M2 (specs/002-dexprovider-identity-gate) ---

AUTHN_EDIT = "authn@corp"
CUSTOM = "custom@corp"
DEXPROVIDERS_WRITE = [{"apiGroups": ["deckhouse.io"], "resources": ["dexproviders"],
                       "verbs": ["get", "create", "update", "patch", "delete"]}]


def dex_oidc(**extra):
    spec = {"type": "OIDC", "displayName": "corp", "enabled": False,
            "oidc": {"issuer": "https://idp", "clientID": "a", "clientSecret": "s",
                     "promptType": "login",
                     "scopes": ["openid", "profile", "email", "groups"]}}
    for k, v in extra.items():
        if k in ("allowedIdentities", "displayName", "enabled", "groupPrefix"):
            spec[k] = v
        else:
            spec["oidc"][k] = v
    return spec


P1 = dex_oidc()
P2 = dex_oidc(allowedGroups=["contractors"])
P3 = dex_oidc(allowedIdentities={"emailDomains": ["contractor.example"]})
P4_CLEAN = dex_oidc(allowedIdentities={"emailDomains": ["contractor.example"],
                                       "groups": ["contractors"]})
P4_EDITOR = dex_oidc(allowedIdentities={"emails": ["boss@partner.example"],
                                        "groups": ["contractors"]})
P4_TRAP = dex_oidc(allowedIdentities={"emailDomains": ["contractor.example"],
                                      "groups": ["gate-trap"]})


def dex_extra():
    """Bindings for the four non-basic actors plus the trap grants."""
    return {
        assign.CAR_SNAP: [
            {"filterResult": {"name": "boss", "accessLevel": "Editor", "additionalRoles": [],
                              "userSubjects": ["boss@partner.example"],
                              "groupSubjects": [], "saSubjects": []}},
            {"filterResult": {"name": "trap", "accessLevel": "SuperAdmin", "additionalRoles": [],
                              "userSubjects": [], "groupSubjects": ["gate-trap"],
                              "saSubjects": []}},
            {"filterResult": {"name": "corp-trap", "accessLevel": "SuperAdmin", "additionalRoles": [],
                              "userSubjects": [], "groupSubjects": ["corp:gate-trap"],
                              "saSubjects": []}},
        ],
        assign.CRB_SNAP: [
            {"filterResult": {"name": "sec", "role": "d8:manage:security:manager",
                              "userSubjects": [SECURITY], "groupSubjects": [], "saSubjects": []}},
            {"filterResult": {"name": "authn", "role": "d8:manage:permission:module:user-authn:edit",
                              "userSubjects": [AUTHN_EDIT], "groupSubjects": [], "saSubjects": []}},
            {"filterResult": {"name": "custom", "role": "dexproviders-writer",
                              "userSubjects": [CUSTOM], "groupSubjects": [], "saSubjects": []}},
        ],
        assign.CROLE_SNAP: [
            clusterrole("dexproviders-writer", DEXPROVIDERS_WRITE, heritage=False),
        ],
    }


def dex_ctx(operation, spec, old_spec=None, **kw):
    kw.setdefault("extra_snaps", dex_extra())
    return ctx("DexProvider", operation, spec, old_spec=old_spec, **kw)


class TestDexProviderGate(unittest.TestCase):
    def run_hook(self, context):
        return hook.testrun(identity_privilege.main, [context])

    def allowed(self, context):
        out = self.run_hook(context)
        tests.assert_validation_allowed(self, out, None)

    def denied(self, context, *needles):
        out = self.run_hook(context)
        self.assertFalse(out.validations.data[0]["allowed"])
        msg = out.validations.data[0]["message"]
        self.assertIn("the provider can assert identities that already carry roles", msg)
        for needle in needles:
            self.assertIn(needle, msg)
        return msg

    # M1: CREATE by actor x form -------------------------------------------------
    def test_superadmin_creates_every_form(self):
        for form in (P1, P2, P3, P4_CLEAN, P4_EDITOR, P4_TRAP):
            self.allowed(dex_ctx("CREATE", form, username=SUPERADMIN))

    def test_clusteradmin_cannot_create_open_provider(self):
        self.denied(dex_ctx("CREATE", P1, username=CLUSTER_ADMIN), "user-authz:super-admin")

    def test_clusteradmin_cannot_create_groups_only_closed_provider(self):
        self.denied(dex_ctx("CREATE", P2, username=CLUSTER_ADMIN), "user-authz:super-admin")

    def test_clusteradmin_cannot_create_email_only_closed_provider(self):
        # SuperAdmin is granted to a group in the fixture, and the group axis is open.
        self.denied(dex_ctx("CREATE", P3, username=CLUSTER_ADMIN), "user-authz:super-admin")

    def test_clusteradmin_creates_closed_provider_with_no_targets(self):
        self.allowed(dex_ctx("CREATE", P4_CLEAN, username=CLUSTER_ADMIN))

    def test_clusteradmin_creates_closed_provider_within_range(self):
        self.allowed(dex_ctx("CREATE", P4_EDITOR, username=CLUSTER_ADMIN))

    def test_clusteradmin_cannot_create_closed_provider_reaching_superadmin_group(self):
        self.denied(dex_ctx("CREATE", P4_TRAP, username=CLUSTER_ADMIN), "user-authz:super-admin")

    # A groupPrefix puts the same string in front of every group the provider asserts, so only the groups that
    # start with it are in reach, and allowedIdentities.groups names them with it.
    def test_clusteradmin_creates_email_closed_provider_whose_prefix_reaches_no_grant(self):
        form = dex_oidc(groupPrefix="partner:", allowedIdentities={"emailDomains": ["contractor.example"]})
        self.allowed(dex_ctx("CREATE", form, username=CLUSTER_ADMIN))

    def test_clusteradmin_cannot_create_email_closed_provider_whose_prefix_reaches_a_superadmin_group(self):
        form = dex_oidc(groupPrefix="corp:", allowedIdentities={"emailDomains": ["contractor.example"]})
        self.denied(dex_ctx("CREATE", form, username=CLUSTER_ADMIN), "user-authz:super-admin")

    def test_clusteradmin_cannot_create_provider_listing_the_prefixed_trap_group(self):
        form = dex_oidc(groupPrefix="corp:", allowedIdentities={"emailDomains": ["contractor.example"],
                                                                "groups": ["corp:gate-trap"]})
        self.denied(dex_ctx("CREATE", form, username=CLUSTER_ADMIN), "user-authz:super-admin")

    def test_clusteradmin_creates_provider_listing_the_trap_group_without_the_prefix(self):
        # dex puts the prefix in front before it compares: "gate-trap" can never be asserted
        form = dex_oidc(groupPrefix="corp:", allowedIdentities={"emailDomains": ["contractor.example"],
                                                                "groups": ["gate-trap"]})
        self.allowed(dex_ctx("CREATE", form, username=CLUSTER_ADMIN))

    def test_clusteradmin_cannot_add_a_prefix_that_reaches_a_superadmin_group(self):
        old = P4_CLEAN
        new = dex_oidc(groupPrefix="corp:", allowedIdentities={"emailDomains": ["contractor.example"]})
        self.denied(dex_ctx("UPDATE", new, old_spec=old, username=CLUSTER_ADMIN), "user-authz:super-admin")

    def test_clusteradmin_cannot_create_closed_provider_with_basic_auth(self):
        # basic auth of an OIDC provider bypasses dex and its allowedIdentities (card 71728749)
        form = dex_oidc(enableBasicAuth=True, allowedIdentities=P4_CLEAN["allowedIdentities"])
        self.denied(dex_ctx("CREATE", form, username=CLUSTER_ADMIN), "user-authz:super-admin")
        self.allowed(dex_ctx("CREATE", form, username=SUPERADMIN))

    def test_clusteradmin_cannot_enable_basic_auth_on_closed_provider(self):
        form = dex_oidc(enableBasicAuth=True, allowedIdentities=P4_CLEAN["allowedIdentities"])
        self.denied(dex_ctx("UPDATE", form, old_spec=P4_CLEAN, username=CLUSTER_ADMIN), "user-authz:super-admin")

    def test_security_manager_matches_clusteradmin(self):
        self.denied(dex_ctx("CREATE", P1, username=SECURITY))
        self.allowed(dex_ctx("CREATE", P4_CLEAN, username=SECURITY))
        self.allowed(dex_ctx("CREATE", P4_EDITOR, username=SECURITY))
        self.denied(dex_ctx("CREATE", P4_TRAP, username=SECURITY))

    def test_user_authn_edit_without_range_only_passes_empty_targets(self):
        self.denied(dex_ctx("CREATE", P1, username=AUTHN_EDIT))
        self.allowed(dex_ctx("CREATE", P4_CLEAN, username=AUTHN_EDIT))
        self.denied(dex_ctx("CREATE", P4_EDITOR, username=AUTHN_EDIT), "user-authz:editor")

    def test_custom_role_outside_the_model_only_passes_empty_targets(self):
        self.denied(dex_ctx("CREATE", P1, username=CUSTOM))
        self.allowed(dex_ctx("CREATE", P4_CLEAN, username=CUSTOM))
        self.denied(dex_ctx("CREATE", P4_EDITOR, username=CUSTOM), "user-authz:editor")

    def test_identity_without_any_role_passes_only_empty_targets(self):
        self.denied(isolated_helpdesk_ctx("DexProvider", "CREATE", P1))
        self.allowed(isolated_helpdesk_ctx("DexProvider", "CREATE", P4_CLEAN))

    def test_service_identities_are_exempt(self):
        self.allowed(dex_ctx("CREATE", P1, username="system:serviceaccount:d8-system:deckhouse"))
        self.allowed(dex_ctx("CREATE", P1, username="dhctl"))
        self.allowed(dex_ctx("CREATE", P1, username="x", groups=["system:masters"]))
        self.allowed(dex_ctx("CREATE", P1,
                             username="system:serviceaccount:kube-system:argocd",
                             groups=["system:serviceaccounts:kube-system"]))

    def test_deny_message_follows_the_contract(self):
        msg = self.denied(dex_ctx("CREATE", P1, username=CLUSTER_ADMIN))
        self.assertTrue(msg.startswith(
            'dexproviders.deckhouse.io "obj": the provider can assert identities that already '
            'carry roles ['))
        self.assertIn("can-assign range is basic<=ClusterAdmin", msg)
        self.assertIn("Narrow spec.allowedIdentities", msg)

    # M2: UPDATE on a foreign open provider (actor B) ----------------------------
    def test_clusteradmin_rotates_secret_of_foreign_open_provider(self):
        self.allowed(dex_ctx("UPDATE", dex_oidc(clientSecret="new"), old_spec=P1,
                             username=CLUSTER_ADMIN))

    def test_clusteradmin_renames_and_disables_foreign_open_provider(self):
        self.allowed(dex_ctx("UPDATE", dex_oidc(displayName="renamed"), old_spec=P1,
                             username=CLUSTER_ADMIN))
        self.allowed(dex_ctx("UPDATE", dex_oidc(enabled=False), old_spec=dex_oidc(enabled=True),
                             username=CLUSTER_ADMIN))

    def test_clusteradmin_cannot_re_enable_foreign_open_provider(self):
        # P1 is stored disabled; switching it back on is a fresh connection (review #15)
        self.denied(dex_ctx("UPDATE", dex_oidc(enabled=True), old_spec=P1, username=CLUSTER_ADMIN),
                    "user-authz:super-admin")
        self.allowed(dex_ctx("UPDATE", dex_oidc(enabled=True), old_spec=P1, username=SUPERADMIN))
        # ... and a closed provider within range comes back on for its owner
        off = dex_oidc(allowedIdentities={"emailDomains": ["contractor.example"], "groups": ["contractors"]})
        on = dict(off); on["enabled"] = True
        self.allowed(dex_ctx("UPDATE", on, old_spec=off, username=CLUSTER_ADMIN))

    def test_clusteradmin_reapplies_foreign_open_provider(self):
        self.allowed(dex_ctx("UPDATE", dex_oidc(), old_spec=P1, username=CLUSTER_ADMIN))
        self.allowed(dex_ctx("UPDATE", dex_oidc(scopes=["groups", "email", "profile", "openid"]),
                             old_spec=P1, username=CLUSTER_ADMIN))

    def test_clusteradmin_narrows_foreign_open_provider(self):
        self.allowed(dex_ctx("UPDATE", P4_CLEAN, old_spec=P1, username=CLUSTER_ADMIN))

    def test_clusteradmin_cannot_repoint_foreign_open_provider(self):
        self.denied(dex_ctx("UPDATE", dex_oidc(issuer="https://evil"), old_spec=P1,
                            username=CLUSTER_ADMIN), "user-authz:super-admin")

    def test_clusteradmin_cannot_touch_other_connector_fields_of_foreign_open_provider(self):
        self.denied(dex_ctx("UPDATE", dex_oidc(promptType="consent"), old_spec=P1,
                            username=CLUSTER_ADMIN))
        self.denied(dex_ctx("UPDATE", dex_oidc(insecureSkipEmailVerified=True), old_spec=P1,
                            username=CLUSTER_ADMIN))

    def test_user_authn_edit_rotates_secret_of_foreign_open_provider(self):
        self.allowed(dex_ctx("UPDATE", dex_oidc(clientSecret="new"), old_spec=P1,
                             username=AUTHN_EDIT))

    # M2: UPDATE on the actor's own closed provider (actor A) --------------------
    def test_clusteradmin_widens_own_provider_to_a_domain_without_grants(self):
        new = dex_oidc(allowedIdentities={"emailDomains": ["contractor.example", "nobody.example"],
                                          "groups": ["contractors"]})
        self.allowed(dex_ctx("UPDATE", new, old_spec=P4_CLEAN, username=CLUSTER_ADMIN))

    def test_clusteradmin_cannot_widen_own_provider_to_the_trap_group(self):
        self.denied(dex_ctx("UPDATE", P4_TRAP, old_spec=P4_CLEAN, username=CLUSTER_ADMIN),
                    "user-authz:super-admin")

    def test_clusteradmin_cannot_open_the_email_axis_of_own_provider(self):
        new = dex_oidc(allowedIdentities={"groups": ["contractors"]})
        self.denied(dex_ctx("UPDATE", new, old_spec=P4_CLEAN, username=CLUSTER_ADMIN),
                    "user-authz:super-admin")

    def test_clusteradmin_repoints_own_provider_with_no_targets(self):
        new = dex_oidc(issuer="https://other",
                       allowedIdentities={"emailDomains": ["contractor.example"],
                                          "groups": ["contractors"]})
        self.allowed(dex_ctx("UPDATE", new, old_spec=P4_CLEAN, username=CLUSTER_ADMIN))

    def test_cluster_admin_crb_creates_open_provider(self):
        extra = dex_extra()
        extra[assign.CRB_SNAP].extend(gitops_crb()[assign.CRB_SNAP])
        self.allowed(dex_ctx("CREATE", P1, username=GITOPS, groups=GITOPS_GROUPS, extra_snaps=extra))

    def test_limited_car_with_cluster_admin_cannot_create_open_provider(self):
        extra = dex_extra()
        limited = limited_car_with_cluster_admin(limitNamespaces=["app-.*"])
        extra[assign.CAR_SNAP].extend(limited[assign.CAR_SNAP])
        extra[assign.CRB_SNAP].extend(limited[assign.CRB_SNAP])
        self.denied(dex_ctx("CREATE", P1, username=GITOPS, groups=GITOPS_GROUPS, extra_snaps=extra),
                    "user-authz:super-admin")

    def test_superadmin_widens_anything(self):
        self.allowed(dex_ctx("UPDATE", P4_TRAP, old_spec=P4_CLEAN, username=SUPERADMIN))
        self.allowed(dex_ctx("UPDATE", P1, old_spec=P4_CLEAN, username=SUPERADMIN))


# --- TokenExchangeProvider with spec.identity.issuerNames: Trusted --------------

TEP_WRITE = [{"apiGroups": ["deckhouse.io"], "resources": ["tokenexchangeproviders"],
              "verbs": ["get", "list", "create", "update", "patch", "delete"]}]

SYSTEM_SUPERADMIN = "system-superadmin@corp"
IAM_SUPERADMIN = "iam-superadmin@corp"
SYSTEM_MANAGER = "system-manager@corp"
IAM_MANAGER = "iam-manager@corp"
COMMANDER_AGENT = "system:serviceaccount:d8-commander-agent:commander-agent"
COMMANDER_AGENT_GROUPS = ["system:serviceaccounts", "system:serviceaccounts:d8-commander-agent",
                          "system:authenticated"]
AUTHN_CONTROLLER = "system:serviceaccount:d8-user-authn:controller"
AUTHN_CONTROLLER_GROUPS = ["system:serviceaccounts", "system:serviceaccounts:d8-user-authn",
                           "system:authenticated"]


def tep_croles():
    """Platform roles as the cluster renders them: the can-assign labels are the ones of
    templates/rbacv2/global/{system,subsystem/iam}/roles/*.yaml, and the rules are narrow, so an
    actor's range comes from the labels and never from full access."""
    return [
        clusterrole("d8:system:superadmin", TEP_WRITE, {
            "can-assign-basic-max": "SuperAdmin",
            "can-assign-scope": "system",
            "can-assign-max-level": "superadmin",
            "scope": "system",
        }),
        clusterrole("d8:subsystem:iam:superadmin", TEP_WRITE, {
            "can-assign-basic-max": "SuperAdmin",
            "can-assign-scope": "subsystem",
            "can-assign-subsystem": "iam",
            "can-assign-max-level": "superadmin",
            "scope": "subsystem",
            "subsystem": "iam",
        }),
        clusterrole("d8:system:manager", TEP_WRITE, {
            "can-assign-basic-max": "ClusterEditor",
            "can-assign-scope": "system",
            "can-assign-max-level": "manager",
            "scope": "system",
        }),
        clusterrole("d8:subsystem:iam:manager", TEP_WRITE, {
            "can-assign-basic-max": "ClusterEditor",
            "can-assign-scope": "subsystem",
            "can-assign-subsystem": "iam",
            "can-assign-max-level": "manager",
            "scope": "subsystem",
            "subsystem": "iam",
        }),
        # Shaped like d8:commander-agent: every resource, no nonResourceURLs (so no full access),
        # the SuperAdmin can-assign labels and heritage: deckhouse.
        clusterrole("d8:commander-agent", STAR, {
            "can-assign-basic-max": "SuperAdmin",
            "can-assign-scope": "system",
            "can-assign-max-level": "superadmin",
        }),
    ]


def tep_extra():
    def crb_user(name, role, user):
        return {"filterResult": {"name": name, "role": role, "userSubjects": [user],
                                 "groupSubjects": [], "saSubjects": []}}
    return {
        assign.CRB_SNAP: [
            crb_user("system-superadmin", "d8:system:superadmin", SYSTEM_SUPERADMIN),
            crb_user("iam-superadmin", "d8:subsystem:iam:superadmin", IAM_SUPERADMIN),
            crb_user("system-manager", "d8:system:manager", SYSTEM_MANAGER),
            crb_user("iam-manager", "d8:subsystem:iam:manager", IAM_MANAGER),
            {"filterResult": {"name": "d8:commander-agent", "role": "d8:commander-agent",
                              "userSubjects": [], "groupSubjects": [],
                              "saSubjects": ["d8-commander-agent:commander-agent"]}},
        ] + gitops_crb()[assign.CRB_SNAP],
        assign.CROLE_SNAP: tep_croles(),
    }


def tep(**identity):
    """A TokenExchangeProvider spec; identity fields replace the default prefixed mapping."""
    ident = {"username": {"claim": "sub", "prefix": "ci:"}}
    ident.update(identity)
    return {
        "issuer": "https://ci.example",
        "keys": {"jwks": '{"keys": []}'},
        "audiences": [{"exact": "kubernetes"}],
        "identity": ident,
        "clients": ["kubernetes"],
    }


TEP_PREFIXED = tep()
TEP_TRUSTED = tep(issuerNames="Trusted", username={"claim": "email"})
TEP_TRUSTED_GROUPS = tep(issuerNames="Trusted", username={"claim": "email"},
                         groups=[{"claim": "groups"}])


def tep_ctx(operation, spec, old_spec=None, fresh=False, kind="TokenExchangeProvider", **kw):
    """fresh: a cluster where no one but the requester carries a role: no ClusterAuthorizationRule
    or AuthorizationRule, and only the requester's own ClusterRoleBinding is left."""
    kw.setdefault("extra_snaps", tep_extra())
    context = ctx(kind, operation, spec, old_spec=old_spec, **kw)
    if fresh:
        username = context.review.request.userInfo.username
        sa = assign.sa_key(username)
        context.snapshots[assign.CAR_SNAP] = []
        context.snapshots[assign.AR_SNAP] = []
        context.snapshots[assign.CRB_SNAP] = [
            item for item in context.snapshots[assign.CRB_SNAP]
            if username in (item.filterResult.userSubjects or [])
            or (sa and sa in (item.filterResult.saSubjects or []))]
    return context


class TestTokenExchangeProviderTrustedGate(unittest.TestCase):
    def run_hook(self, context):
        return hook.testrun(identity_privilege.main, [context])

    def allowed(self, context):
        out = self.run_hook(context)
        tests.assert_validation_allowed(self, out, None)

    def denied(self, context, *needles):
        out = self.run_hook(context)
        self.assertFalse(out.validations.data[0]["allowed"])
        msg = out.validations.data[0]["message"]
        self.assertIn('tokenexchangeproviders.deckhouse.io "obj"', msg)
        self.assertIn("without a prefix", msg)
        self.assertIn("SuperAdmin", msg)
        for needle in needles:
            self.assertIn(needle, msg)
        return msg

    # The SuperAdmin range, on every ladder --------------------------------------
    def test_rbacv1_superadmin_car_creates_trusted(self):
        self.allowed(tep_ctx("CREATE", TEP_TRUSTED, username=SUPERADMIN))
        self.allowed(tep_ctx("CREATE", TEP_TRUSTED_GROUPS, username=SUPERADMIN))

    def test_rbacv1_superadmin_group_creates_trusted(self):
        self.allowed(tep_ctx("CREATE", TEP_TRUSTED, username="someone@corp", groups=[PRIVILEGED_GROUP]))

    def test_system_superadmin_creates_trusted(self):
        self.allowed(tep_ctx("CREATE", TEP_TRUSTED, username=SYSTEM_SUPERADMIN))

    def test_iam_superadmin_creates_trusted(self):
        # Its range reaches user-authz:super-admin (basic-max SuperAdmin, max-level superadmin).
        self.allowed(tep_ctx("CREATE", TEP_TRUSTED, username=IAM_SUPERADMIN))

    def test_cluster_admin_crb_creates_trusted(self):
        self.allowed(tep_ctx("CREATE", TEP_TRUSTED, username=GITOPS, groups=GITOPS_GROUPS))

    def test_commander_agent_shaped_role_creates_trusted(self):
        context = tep_ctx("CREATE", TEP_TRUSTED, username=COMMANDER_AGENT, groups=COMMANDER_AGENT_GROUPS)
        catalog = assign.load_catalog(context.snapshots)
        # The range comes from the labels: the role has no nonResourceURLs, so no full access.
        self.assertFalse(assign.actor_has_full_access(context.review.request.userInfo, context.snapshots, catalog))
        self.allowed(context)
        self.allowed(tep_ctx("UPDATE", tep(issuerNames="Trusted", username={"claim": "email"},
                                           email={"claim": "email"}),
                             old_spec=TEP_TRUSTED, username=COMMANDER_AGENT, groups=COMMANDER_AGENT_GROUPS))

    def test_superadmin_creates_trusted_on_fresh_cluster(self):
        self.allowed(tep_ctx("CREATE", TEP_TRUSTED, username=SYSTEM_SUPERADMIN, fresh=True))

    # Below the SuperAdmin range ---------------------------------------------------
    def test_system_manager_cannot_create_trusted(self):
        self.denied(tep_ctx("CREATE", TEP_TRUSTED, username=SYSTEM_MANAGER), "system/*<=manager")

    def test_iam_manager_cannot_create_trusted(self):
        self.denied(tep_ctx("CREATE", TEP_TRUSTED, username=IAM_MANAGER), "subsystem/iam<=manager")
        self.denied(tep_ctx("CREATE", TEP_TRUSTED_GROUPS, username=IAM_MANAGER))

    def test_legacy_cluster_admin_cannot_create_trusted(self):
        self.denied(tep_ctx("CREATE", TEP_TRUSTED, username=CLUSTER_ADMIN), "basic<=ClusterAdmin")

    def test_requester_without_roles_cannot_create_trusted(self):
        self.denied(tep_ctx("CREATE", TEP_TRUSTED, username="nobody@corp"), "range is none")

    def test_manager_cannot_create_trusted_on_fresh_cluster(self):
        # No person carries a role yet, so a check by the grants in reach (as for DexProvider) would
        # find no target and admit it; the trusted gate does not depend on existing grants.
        for manager in (IAM_MANAGER, SYSTEM_MANAGER):
            context = tep_ctx("CREATE", TEP_TRUSTED, username=manager, fresh=True)
            self.assertEqual(assign.dex_target_roles(P1, context.snapshots),
                             [f"d8:{'subsystem:iam' if manager == IAM_MANAGER else 'system'}:manager"])
            self.denied(context)
            # Control: on the same cluster the same manager connects an open DexProvider, which is
            # measured by the grants in reach; only the manager's own role is there.
            self.allowed(tep_ctx("CREATE", P1, username=manager, fresh=True, kind="DexProvider"))

    def test_manager_denied_when_super_admin_role_is_missing_from_catalog(self):
        context = tep_ctx("CREATE", TEP_TRUSTED, username=IAM_MANAGER)
        context.snapshots[assign.CROLE_SNAP] = [
            item for item in context.snapshots[assign.CROLE_SNAP]
            if item.filterResult.name != "user-authz:super-admin"]
        self.denied(context)

    # UPDATE ---------------------------------------------------------------------
    def test_manager_updates_trusted_with_identical_spec(self):
        # A finalizer, a label or a re-apply leaves the spec as it was.
        self.allowed(tep_ctx("UPDATE", TEP_TRUSTED, old_spec=TEP_TRUSTED, username=IAM_MANAGER))
        self.allowed(tep_ctx("UPDATE", TEP_TRUSTED, old_spec=TEP_TRUSTED, username=SYSTEM_MANAGER, fresh=True))

    def test_authn_controller_sets_finalizer_on_trusted(self):
        self.allowed(tep_ctx("UPDATE", TEP_TRUSTED, old_spec=TEP_TRUSTED,
                             username=AUTHN_CONTROLLER, groups=AUTHN_CONTROLLER_GROUPS))
        self.denied(tep_ctx("UPDATE", tep(issuerNames="Trusted", username={"claim": "upn"}),
                            old_spec=TEP_TRUSTED, username=AUTHN_CONTROLLER, groups=AUTHN_CONTROLLER_GROUPS))

    def test_manager_cannot_add_issuer_names(self):
        self.denied(tep_ctx("UPDATE", TEP_TRUSTED, old_spec=TEP_PREFIXED, username=IAM_MANAGER))

    def test_manager_cannot_remove_issuer_names(self):
        self.denied(tep_ctx("UPDATE", TEP_PREFIXED, old_spec=TEP_TRUSTED, username=IAM_MANAGER))

    def test_manager_cannot_change_keys_or_issuer_of_trusted(self):
        keys = tep(issuerNames="Trusted", username={"claim": "email"})
        keys["keys"] = {"jwks": '{"keys": [{"kty": "RSA"}]}'}
        self.denied(tep_ctx("UPDATE", keys, old_spec=TEP_TRUSTED, username=IAM_MANAGER))
        issuer = tep(issuerNames="Trusted", username={"claim": "email"})
        issuer["issuer"] = "https://evil.example"
        self.denied(tep_ctx("UPDATE", issuer, old_spec=TEP_TRUSTED, username=SYSTEM_MANAGER))

    def test_superadmin_changes_trusted(self):
        issuer = tep(issuerNames="Trusted", username={"claim": "email"})
        issuer["issuer"] = "https://other.example"
        self.allowed(tep_ctx("UPDATE", issuer, old_spec=TEP_TRUSTED, username=IAM_SUPERADMIN))
        self.allowed(tep_ctx("UPDATE", TEP_PREFIXED, old_spec=TEP_TRUSTED, username=SUPERADMIN))

    # Exemptions -----------------------------------------------------------------
    def test_exempt_requesters_create_trusted(self):
        self.allowed(tep_ctx("CREATE", TEP_TRUSTED, username="dhctl", fresh=True))
        self.allowed(tep_ctx("CREATE", TEP_TRUSTED, username="system:serviceaccount:d8-system:deckhouse",
                             fresh=True))
        self.allowed(tep_ctx("CREATE", TEP_TRUSTED, username="kubernetes-admin",
                             groups=["system:masters"], fresh=True))

    # A prefixed TokenExchangeProvider stays as it is today ------------------------
    def test_manager_creates_and_changes_prefixed(self):
        self.allowed(tep_ctx("CREATE", TEP_PREFIXED, username=IAM_MANAGER))
        self.allowed(tep_ctx("CREATE", TEP_PREFIXED, username=SYSTEM_MANAGER, fresh=True))
        changed = tep(username={"claim": "sub", "prefix": "ops:"}, groups=[{"claim": "groups", "prefix": "ops:"}])
        self.allowed(tep_ctx("UPDATE", changed, old_spec=TEP_PREFIXED, username=IAM_MANAGER))

    def test_manager_creates_prefixed_even_with_a_superadmin_grant_under_the_prefix(self):
        extra = tep_extra()
        extra[assign.CAR_SNAP] = [{"filterResult": {
            "name": "ci-root", "accessLevel": "SuperAdmin", "additionalRoles": [],
            "userSubjects": ["ci:root"], "groupSubjects": [], "saSubjects": []}}]
        self.allowed(tep_ctx("CREATE", TEP_PREFIXED, username=IAM_MANAGER, extra_snaps=extra))


class TestBindDelegation(unittest.TestCase):
    runner = "system:serviceaccount:automation:runner"
    groups = ["system:serviceaccounts", "system:serviceaccounts:automation", "system:authenticated"]
    role = "application-deployer"
    ref = {"name": role, "kind": "ClusterRole", "apiGroup": "rbac.authorization.k8s.io"}
    subject = {"kind": "ServiceAccount", "name": "worker", "namespace": "app"}

    def setUp(self):
        self.spec = {"subjects": [self.subject], "limitNamespaces": ["app"],
                     "additionalRoles": [self.ref], "allowScale": True}
        self.bound = {(self.role, ""), ("user-authz:scale", "")}
        self.checked = []
        self.multitenancy = True

    def request(self, kind, operation, spec, old_spec=None, username=None):
        roles = [clusterrole(name, USERS_EDIT, heritage=False) for name in
                 (self.role, "release-viewer", "user-authz:scale", "user-authz:port-forward", "user-authz:user:custom")]
        ctx_ = ctx(kind, operation, spec, old_spec=old_spec,
                   username=username or self.runner, groups=self.groups, extra_snaps={
                       assign.CROLE_SNAP: roles,
                       assign.MT_STATE_SNAP: [{"filterResult": {"enableMultiTenancy": self.multitenancy}}],
                   })
        ctx_.review.request.userInfo.uid = "runner-uid"
        ctx_.review.request.userInfo.extra = {"authentication.kubernetes.io/credential-id": ["test-credential"]}
        if kind == "AuthorizationRule":
            ctx_.review.request.namespace = "app"
        return ctx_

    def review(self, argv, **kwargs):
        self.assertEqual(argv, ["kubectl", "create", "--raw",
                               "/apis/authorization.k8s.io/v1/subjectaccessreviews", "-f", "-"])
        self.assertGreater(kwargs["timeout"], 0)
        data = json.loads(kwargs["input"])
        self.assertEqual(data["kind"], "SubjectAccessReview")
        review = data["spec"]
        self.assertEqual(review["user"], self.runner)
        self.assertEqual(review["groups"], self.groups)
        self.assertEqual(review["uid"], "runner-uid")
        self.assertEqual(review["extra"], {"authentication.kubernetes.io/credential-id": ["test-credential"]})
        attrs = review["resourceAttributes"]
        self.assertEqual(attrs["group"], "rbac.authorization.k8s.io")
        self.assertEqual(attrs["resource"], "clusterroles")
        self.assertEqual(attrs["verb"], "bind")
        key = (attrs["name"], attrs.get("namespace", ""))
        self.checked.append(key)
        return subprocess.CompletedProcess(argv, 0, json.dumps({
            "status": {"allowed": key in self.bound},
        }), "")

    def validate(self, request):
        with patch("subprocess.run", side_effect=self.review):
            return identity_privilege.validate(request)

    def test_scoped_car_with_additional_role_and_scale(self):
        request = self.request("ClusterAuthorizationRule", "CREATE", self.spec)
        self.assertEqual(self.validate(request), (None, True))
        self.assertCountEqual(self.checked, self.bound)

    def test_requires_bind_on_scale_and_does_not_reuse_admission(self):
        request = self.request("ClusterAuthorizationRule", "CREATE", self.spec)
        self.assertTrue(self.validate(request)[1])
        self.bound.remove(("user-authz:scale", ""))
        error, allowed = self.validate(self.request("ClusterAuthorizationRule", "UPDATE", self.spec, self.spec))
        self.assertFalse(allowed)
        self.assertIn("user-authz:scale", error)

    def test_namespaced_bind_does_not_authorize_car(self):
        self.bound = {(self.role, "app"), ("user-authz:scale", "app")}
        self.assertFalse(self.validate(self.request("ClusterAuthorizationRule", "CREATE", self.spec))[1])
        self.assertTrue(self.checked)
        self.assertTrue(all(namespace == "" for _, namespace in self.checked))

    def test_unrestricted_car_cannot_use_bind(self):
        shapes = ({}, {"limitNamespaces": ["^.+$"]}, {"namespaceSelector": {"matchAny": True}},
                  {"namespaceSelector": {"labelSelector": {}}, "limitNamespaces": ["app"]})
        for shape in shapes:
            with self.subTest(shape=shape):
                spec = {key: value for key, value in self.spec.items() if key != "limitNamespaces"}
                self.assertFalse(self.validate(self.request("ClusterAuthorizationRule", "CREATE", spec | shape))[1])
        self.assertEqual(self.checked, [])

    def test_car_checks_previous_role_on_update(self):
        old = self.spec | {"additionalRoles": [self.ref | {"name": "release-viewer"}]}
        error, allowed = self.validate(self.request("ClusterAuthorizationRule", "UPDATE", self.spec, old))
        self.assertFalse(allowed)
        self.assertIn("release-viewer", error)

    def test_car_keeps_system_namespace_check(self):
        spec = self.spec | {"allowAccessToSystemNamespaces": True}
        error, allowed = self.validate(self.request("ClusterAuthorizationRule", "CREATE", spec))
        self.assertFalse(allowed)
        self.assertIn("system namespaces", error)

    def test_normal_user_cannot_use_bind(self):
        self.assertFalse(self.validate(self.request("ClusterAuthorizationRule", "CREATE", self.spec,
                                                    username="writer@example.com"))[1])
        self.assertEqual(self.checked, [])

    def test_ar_checks_roles_of_both_states_in_request_namespace(self):
        old = {"subjects": [self.subject], "accessLevel": "User", "portForwarding": True}
        new = {"subjects": [self.subject], "allowScale": True}
        self.bound = {(role, "app") for role in ("user-authz:user", "user-authz:user:custom",
                                                 "user-authz:scale", "user-authz:port-forward")}
        request = self.request("AuthorizationRule", "UPDATE", new, old)
        self.assertEqual(self.validate(request), (None, True))
        self.assertCountEqual(self.checked, self.bound)
        self.bound.remove(("user-authz:port-forward", "app"))
        self.assertFalse(self.validate(request)[1])

    def test_disabled_or_unknown_multitenancy_cannot_use_bind(self):
        for state in (False, None):
            with self.subTest(state=state):
                self.multitenancy = state
                request = self.request("ClusterAuthorizationRule", "CREATE", self.spec)
                self.assertFalse(self.validate(request)[1])
        self.assertEqual(self.checked, [])

    def test_car_filter_forms_use_cluster_bind(self):
        for shape in (
            {"limitNamespaces": ["app", "review"]},
            {"limitNamespaces": ["app-.*"]},
            {"namespaceSelector": {"labelSelector": {"matchLabels": {"kubernetes.io/metadata.name": "app"}}},
             "limitNamespaces": [".*"]},
        ):
            with self.subTest(shape=shape):
                self.checked.clear()
                request = self.request("ClusterAuthorizationRule", "CREATE", self.spec | shape)
                self.assertTrue(self.validate(request)[1])
                self.assertCountEqual(self.checked, self.bound)

    def test_alpha_car_uses_stored_v1_before_authorizing_old_state(self):
        request = self.request("ClusterAuthorizationRule", "UPDATE", self.spec, self.spec)
        request.review.request.kind.version = "v1alpha1"
        request.review.request.oldObject.metadata.resourceVersion = "42"
        read = "kubectl", "get", "--raw", "/apis/deckhouse.io/v1/clusterauthorizationrules/obj"
        stored = {
            "kind": "ClusterAuthorizationRule",
            "metadata": {"resourceVersion": "42"},
            "spec": self.spec | {"namespaceSelector": {"matchAny": True}},
        }

        def serve(argv, **kwargs):
            if tuple(argv) == read:
                return subprocess.CompletedProcess(argv, 0, json.dumps(stored), "")
            return self.review(argv, **kwargs)

        with patch("subprocess.run", side_effect=serve):
            self.assertFalse(identity_privilege.validate(request)[1])
            self.assertEqual(self.checked, [])
            stored["spec"].pop("namespaceSelector")
            self.assertTrue(identity_privilege.validate(request)[1])
            self.assertCountEqual(self.checked, self.bound)
            stored["metadata"]["resourceVersion"] = "43"
            self.assertFalse(identity_privilege.validate(request)[1])

    def test_nonauthorized_identity_cannot_enable_car_bind(self):
        request = self.request("ClusterAuthorizationRule", "CREATE", self.spec)
        request.review.request.userInfo.groups = ["system:authenticated"]
        self.assertFalse(self.validate(request)[1])
        self.assertEqual(self.checked, [])

    def test_ar_ordinary_users_and_mtm_cleanup_keep_their_previous_path(self):
        for username in ("writer@example.com", "system:serviceaccount:d8-multitenancy-manager:multitenancy-manager"):
            request = self.request("AuthorizationRule", "UPDATE", {"accessLevel": "User"}, {"accessLevel": "Admin"},
                                   username=username)
            if username.endswith(":multitenancy-manager"):
                request.review.request.userInfo.groups = ["system:serviceaccounts",
                                                           "system:serviceaccounts:d8-multitenancy-manager"]
            self.assertTrue(self.validate(request)[1])
        self.assertEqual(self.checked, [])

    def test_sar_indeterminate_result_is_denied_even_with_allowed(self):
        status = {"allowed": True, "evaluationError": "authorizer unavailable"}
        result = subprocess.CompletedProcess([], 0, json.dumps({"status": status}), "")
        with patch("subprocess.run", return_value=result):
            self.assertFalse(identity_privilege.validate(self.request("ClusterAuthorizationRule", "CREATE", self.spec))[1])

    def test_bind_backend_failure_refuses_ar(self):
        spec = {"subjects": [self.subject], "allowScale": True}
        with patch("subprocess.run", side_effect=subprocess.TimeoutExpired("kubectl", 1)):
            self.assertFalse(identity_privilege.validate(self.request("AuthorizationRule", "CREATE", spec))[1])


if __name__ == "__main__":
    unittest.main()
