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

from pathlib import Path
from deckhouse.tests import load_validation_webhook
from deckhouse import hook, tests
from dotmap import DotMap

# The hook lives in a ValidationWebhook manifest; the harness assembles it the way webhook-operator does.
role_escalation = load_validation_webhook(Path(__file__).parent / "role_escalation.py")


def binding_context(kind, name, rules, username="namespace-admin", namespace=None, operation="CREATE", old_rules=None):
    metadata = {"name": name}
    if namespace is not None:
        metadata["namespace"] = namespace
    object_ = {
        "apiVersion": "rbac.authorization.k8s.io/v1",
        "kind": kind,
        "metadata": metadata,
        "rules": rules,
    }
    request = {
        "uid": "5c2c5f30-5a8e-4a4e-9d52-25d44a3677b1",
        "operation": operation,
        "userInfo": {"username": username},
        "object": object_,
    }
    if old_rules is not None:
        request["oldObject"] = {**object_, "rules": old_rules}
    return DotMap(
        {
            "binding": "rbacv2-role-escalation.deckhouse.io",
            "review": {"request": request},
        }
    )


def rule(groups, resources, verbs):
    return {"apiGroups": groups, "resources": resources, "verbs": verbs}


PRB_WRITE = rule(["deckhouse.io"], ["projectrolebindings"], ["create"])
CONFIGMAP_RULE = rule([""], ["configmaps"], ["get", "list", "create", "update", "delete"])


def expected_deny(kind, name):
    # mirrors role_escalation.validate's message so the assertion stays in sync with the source.
    resources = ", ".join(sorted(role_escalation.PROTECTED_RESOURCES))
    return (
        f'{kind} "{name}" must not grant mutating access to Deckhouse project-management '
        f'resources ({resources} in group "{role_escalation.PROTECTED_GROUP}"). '
        "These permissions are conferred only by the built-in d8:project:* roles and their "
        "capabilities; granting them through a custom Role/ClusterRole would escalate "
        "namespace privileges to project-management privileges."
    )


class TestRoleEscalationValidation(unittest.TestCase):
    def run_hook(self, ctx):
        return hook.testrun(role_escalation.main, [ctx])

    def test_namespace_admin_role_with_projectrolebindings_write_is_denied(self):
        out = self.run_hook(binding_context("Role", "escalate", [PRB_WRITE], namespace="team-a"))
        tests.assert_validation_deny(self, out, expected_deny("Role", "escalate"))

    def test_normal_namespaced_role_is_allowed(self):
        out = self.run_hook(binding_context("Role", "app-editor", [CONFIGMAP_RULE], namespace="team-a"))
        tests.assert_validation_allowed(self, out, None)

    def test_clusterrole_with_projects_write_is_denied(self):
        out = self.run_hook(
            binding_context("ClusterRole", "d8:custom:namespace-capability:bad",
                            [rule(["deckhouse.io"], ["projects"], ["update"])])
        )
        tests.assert_validation_deny(self, out, expected_deny("ClusterRole", "d8:custom:namespace-capability:bad"))

    def test_read_only_on_protected_resources_is_allowed(self):
        # get/list/watch are not escalation; the project view capabilities legitimately read these.
        out = self.run_hook(
            binding_context("Role", "viewer",
                            [rule(["deckhouse.io"], ["projectrolebindings"], ["get", "list", "watch"])],
                            namespace="team-a")
        )
        tests.assert_validation_allowed(self, out, None)

    def test_wildcard_group_and_resource_is_allowed(self):
        # A bare * names no project-management resource. The API server refuses such a role to anyone who
        # does not hold every permission it grants, so its author already has them; refusing it here broke
        # Argo CD, Flux and the operators whose charts ship a */*/* role, on install and on every upgrade.
        for operation in ["CREATE", "UPDATE"]:
            with self.subTest(operation=operation):
                out = self.run_hook(
                    binding_context("Role", "wild", [rule(["*"], ["*"], ["*"])], namespace="team-a", operation=operation)
                )
                tests.assert_validation_allowed(self, out, None)

    def test_argo_cd_controller_clusterrole_is_allowed(self):
        for username in ["system:serviceaccount:argocd:argocd-application-controller", "dex-admin"]:
            with self.subTest(username=username):
                out = self.run_hook(
                    binding_context(
                        "ClusterRole",
                        "argocd-application-controller",
                        [rule(["*"], ["*"], ["*"]), {"nonResourceURLs": ["*"], "verbs": ["*"]}],
                        username=username,
                    )
                )
                tests.assert_validation_allowed(self, out, None)

    def test_project_template_role_with_wildcards_is_allowed(self):
        # multitenancy-manager renders the resources of a ProjectTemplate under its own ServiceAccount.
        out = self.run_hook(
            binding_context(
                "Role",
                "project-owner",
                [rule(["*"], ["*"], ["*"])],
                username="system:serviceaccount:d8-multitenancy-manager:multitenancy-manager",
                namespace="team-a",
            )
        )
        tests.assert_validation_allowed(self, out, None)

    def test_wildcard_group_with_a_protected_resource_is_denied(self):
        out = self.run_hook(
            binding_context("Role", "wild-group", [rule(["*"], ["projectrolebindings"], ["create"])], namespace="team-a")
        )
        tests.assert_validation_deny(self, out, expected_deny("Role", "wild-group"))

    def test_update_that_keeps_the_rules_is_allowed(self):
        # The role was written before this check, or by someone it skips; applying it again with new labels
        # grants nothing new.
        out = self.run_hook(
            binding_context("Role", "escalate", [PRB_WRITE], namespace="team-a", operation="UPDATE", old_rules=[PRB_WRITE])
        )
        tests.assert_validation_allowed(self, out, None)

    def test_update_that_adds_a_protected_rule_is_denied(self):
        out = self.run_hook(
            binding_context(
                "Role",
                "escalate",
                [CONFIGMAP_RULE, PRB_WRITE],
                namespace="team-a",
                operation="UPDATE",
                old_rules=[CONFIGMAP_RULE],
            )
        )
        tests.assert_validation_deny(self, out, expected_deny("Role", "escalate"))

    def test_deckhouse_group_wildcard_resource_write_is_denied(self):
        out = self.run_hook(
            binding_context("Role", "wild-deckhouse",
                            [rule(["deckhouse.io"], ["*"], ["patch"])], namespace="team-a")
        )
        tests.assert_validation_deny(self, out, expected_deny("Role", "wild-deckhouse"))

    def test_subresource_on_protected_is_denied(self):
        out = self.run_hook(
            binding_context("Role", "subres",
                            [rule(["deckhouse.io"], ["clusterprojectrolebindings/status"], ["update"])],
                            namespace="team-a")
        )
        tests.assert_validation_deny(self, out, expected_deny("Role", "subres"))

    def test_protected_resource_in_other_group_is_allowed(self):
        # a "projects" resource in some unrelated group is not a Deckhouse project-management object.
        out = self.run_hook(
            binding_context("Role", "other-projects",
                            [rule(["example.com"], ["projects"], ["create"])], namespace="team-a")
        )
        tests.assert_validation_allowed(self, out, None)

    def test_update_operation_is_validated(self):
        out = self.run_hook(
            binding_context("Role", "escalate", [PRB_WRITE], namespace="team-a", operation="UPDATE")
        )
        tests.assert_validation_deny(self, out, expected_deny("Role", "escalate"))

    def test_deckhouse_sa_is_allowed_to_author_protected_rules(self):
        # the built-in roles are authored by Deckhouse / the aggregation controller; they bypass.
        out = self.run_hook(
            binding_context("ClusterRole", "d8:project-capability:multitenancy-manager:manage_rbac",
                            [PRB_WRITE], username="system:serviceaccount:d8-system:deckhouse")
        )
        tests.assert_validation_allowed(self, out, None)

    def test_commander_agent_writes_a_commander_clusterrole(self):
        # A Commander role may carry * on every API, deckhouse.io project-management resources
        # included; the agent applying it is the platform, not a tenant escalating.
        out = self.run_hook(
            binding_context(
                "ClusterRole",
                "d8:commander:commander-admin",
                [rule(["*"], ["*"], ["*"])],
                username=role_escalation.COMMANDER_AGENT,
            )
        )
        tests.assert_validation_allowed(self, out, None)

    def test_commander_clusterrole_by_someone_else_is_denied(self):
        # The lab case: a ClusterRole with project write, named under Commander's prefix.
        for username in [
            "namespace-admin",
            "e2e-super-admin",
            "system:serviceaccount:d8-commander-agent:default",
        ]:
            for operation in ["CREATE", "UPDATE"]:
                with self.subTest(username=username, operation=operation):
                    out = self.run_hook(
                        binding_context(
                            "ClusterRole",
                            "d8:commander:t-q-editor",
                            [rule(["deckhouse.io"], ["projects", "projecttemplates"], ["create", "update"])],
                            username=username,
                            operation=operation,
                        )
                    )
                    tests.assert_validation_deny(self, out, expected_deny("ClusterRole", "d8:commander:t-q-editor"))

    def test_platform_clusterrole_prefix_is_allowed(self):
        out = self.run_hook(
            binding_context("ClusterRole", "d8:project:admin", [PRB_WRITE])
        )
        tests.assert_validation_allowed(self, out, None)

    def test_namespaced_role_with_platform_looking_name_is_still_denied(self):
        for username in ["namespace-admin", role_escalation.COMMANDER_AGENT]:
            with self.subTest(username=username):
                out = self.run_hook(
                    binding_context("Role", "d8:commander:commander-admin", [PRB_WRITE],
                                    username=username, namespace="team-a")
                )
                tests.assert_validation_deny(self, out, expected_deny("Role", "d8:commander:commander-admin"))

    def test_system_masters_is_allowed(self):
        ctx = binding_context("Role", "escalate", [PRB_WRITE], namespace="team-a")
        ctx.review.request.userInfo.groups = ["system:masters"]
        tests.assert_validation_allowed(self, self.run_hook(ctx), None)


if __name__ == "__main__":
    unittest.main()
