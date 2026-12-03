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
# role_escalation is a separate handler (its own .Files.Get), loaded the same way so the test can
# compare the Commander constants the two files each declare.
cluster_roles = load_validation_webhook(Path(__file__).parent / "cluster_roles.py")
role_escalation = load_validation_webhook(Path(__file__).parent / "role_escalation.py")


# The tail of the refusal of a use-role label above viewer on a system or subsystem role.
DENY_USE_ROLE_TAIL = (
    'a system or subsystem role that is not built into the platform is projected into the namespaces of its '
    'modules as "viewer" at most, because those namespaces hold the ServiceAccounts of the platform. '
    'Set "rbac.deckhouse.io/use-role: viewer"; without the label the role is not projected into those '
    "namespaces at all."
)


def binding_context(name, labels=None, rules=None, selector_labels=None, annotations=None, username="kubernetes-admin"):
    object_ = {
        "apiVersion": "rbac.authorization.k8s.io/v1",
        "kind": "ClusterRole",
        "metadata": {"name": name},
    }
    if labels is not None:
        object_["metadata"]["labels"] = labels
    if annotations is not None:
        object_["metadata"]["annotations"] = annotations
    if rules is not None:
        object_["rules"] = rules
    if selector_labels is not None:
        object_["aggregationRule"] = {
            "clusterRoleSelectors": [{"matchLabels": ml} for ml in selector_labels]
        }
    return DotMap(
        {
            "binding": "rbacv2-cluster-roles.deckhouse.io",
            "review": {
                "request": {
                    "uid": "5c2c5f30-5a8e-4a4e-9d52-25d44a3677b1",
                    "operation": "CREATE",
                    "userInfo": {"username": username},
                    "object": object_,
                }
            },
        }
    )


SOME_RULES = [{"apiGroups": [""], "resources": ["pods"], "verbs": ["get", "list"]}]

RESERVED_PREFIX_MSG = (
    'ClusterRole names with the "d8:" prefix are reserved for Deckhouse. '
    'Use the "d8:custom:" prefix for custom roles and capabilities.'
)


def _cr(name, labels=None, annotations=None, rules=None, aggregation=None):
    obj = {
        "apiVersion": "rbac.authorization.k8s.io/v1",
        "kind": "ClusterRole",
        "metadata": {"name": name},
    }
    if labels is not None:
        obj["metadata"]["labels"] = labels
    if annotations is not None:
        obj["metadata"]["annotations"] = annotations
    if rules is not None:
        obj["rules"] = rules
    if aggregation is not None:
        obj["aggregationRule"] = aggregation
    return obj


def update_binding_context(old_object, new_object, username="kubernetes-admin"):
    return DotMap(
        {
            "binding": "rbacv2-cluster-roles.deckhouse.io",
            "review": {
                "request": {
                    "uid": "5c2c5f30-5a8e-4a4e-9d52-25d44a3677b1",
                    "operation": "UPDATE",
                    "userInfo": {"username": username},
                    "object": new_object,
                    "oldObject": old_object,
                }
            },
        }
    )


class TestClusterRolesValidation(unittest.TestCase):
    def run_hook(self, ctx):
        return hook.testrun(cluster_roles.main, [ctx])

    def test_plain_cluster_role_is_allowed(self):
        out = self.run_hook(binding_context("my-own-role", rules=SOME_RULES))
        tests.assert_validation_allowed(self, out, None)

    def test_d8_prefix_is_reserved(self):
        for name in ["d8:namespace:admin", "d8:system:manager", "d8:whatever"]:
            with self.subTest(name=name):
                out = self.run_hook(binding_context(name, rules=SOME_RULES))
                tests.assert_validation_deny(
                    self,
                    out,
                    'ClusterRole names with the "d8:" prefix are reserved for Deckhouse. '
                    'Use the "d8:custom:" prefix for custom roles and capabilities.',
                )

    def test_commander_agent_writes_commander_roles(self):
        # Commander's global and workspace roles, named after what its users called them.
        for name in ["d8:commander:commander-admin", "d8:commander:workspace:developers"]:
            with self.subTest(name=name):
                out = self.run_hook(
                    binding_context(name, rules=SOME_RULES, username=cluster_roles.COMMANDER_AGENT)
                )
                tests.assert_validation_allowed(self, out, None)

    def test_commander_prefix_is_reserved_for_everyone_else(self):
        # A cluster administrator, another ServiceAccount of the agent's namespace, and the
        # Commander ServiceAccount that applies the initial User on the cluster it was installed by.
        for username in [
            "kubernetes-admin",
            "system:serviceaccount:d8-commander-agent:default",
            "system:serviceaccount:d8-commander:cluster-manager",
        ]:
            with self.subTest(username=username):
                out = self.run_hook(
                    binding_context("d8:commander:t-q-editor", rules=SOME_RULES, username=username)
                )
                tests.assert_validation_deny(self, out, RESERVED_PREFIX_MSG)

    def test_commander_bootstrap_exception_only_applies_to_create_and_name(self):
        # The temporary exception lets system:masters create d8:commander:* roles and nothing more:
        # the other checks of the webhook still apply to such a role.
        use_role_msg = 'ClusterRole "d8:commander:reader" must not carry "rbac.deckhouse.io/use-role: admin"'
        for name, operation, labels, expected in [
            ("d8:commander:workspace:reader", "CREATE", None, None),
            ("d8:commander:reader", "UPDATE", None, RESERVED_PREFIX_MSG),
            ("d8:other:reader", "CREATE", None, RESERVED_PREFIX_MSG),
            (
                "d8:commander:reader",
                "CREATE",
                {"rbac.deckhouse.io/scope": "system", "rbac.deckhouse.io/use-role": "admin"},
                use_role_msg,
            ),
        ]:
            with self.subTest(name=name, operation=operation, labels=labels):
                ctx = binding_context(name, labels=labels, rules=SOME_RULES, username="dhctl")
                ctx.review.request.operation = operation
                ctx.review.request.userInfo.groups = ["system:masters"]
                error = cluster_roles.validation_error(ctx)
                if expected is None:
                    self.assertIsNone(error)
                else:
                    self.assertIsNotNone(error)
                    self.assertTrue(error.startswith(expected), error)

    def test_commander_bootstrap_exception_needs_system_masters(self):
        # The exception is granted by the group, not by the name of the bootstrap user.
        for groups in [None, [], ["system:authenticated", "kubeadm:cluster-admins"]]:
            with self.subTest(groups=groups):
                ctx = binding_context("d8:commander:reader", rules=SOME_RULES, username="dhctl")
                if groups is not None:
                    ctx.review.request.userInfo.groups = groups
                self.assertEqual(cluster_roles.validation_error(ctx), RESERVED_PREFIX_MSG)

    def test_commander_agent_gets_no_other_d8_name(self):
        for name in ["d8:project:admin", "d8:commander-agent", "d8:whatever"]:
            with self.subTest(name=name):
                out = self.run_hook(
                    binding_context(name, rules=SOME_RULES, username=cluster_roles.COMMANDER_AGENT)
                )
                tests.assert_validation_deny(self, out, RESERVED_PREFIX_MSG)

    def test_commander_role_update_by_someone_else_is_denied(self):
        old = _cr("d8:commander:operator", rules=SOME_RULES)
        new = _cr("d8:commander:operator", rules=SOME_RULES + [{"apiGroups": [""], "resources": ["secrets"], "verbs": ["get"]}])
        out = self.run_hook(update_binding_context(old, new))
        tests.assert_validation_deny(self, out, RESERVED_PREFIX_MSG)

    def test_commander_role_update_by_the_agent_is_allowed(self):
        old = _cr("d8:commander:operator", rules=SOME_RULES)
        new = _cr("d8:commander:operator", rules=[{"apiGroups": ["*"], "resources": ["*"], "verbs": ["*"]}])
        out = self.run_hook(update_binding_context(old, new, username=cluster_roles.COMMANDER_AGENT))
        tests.assert_validation_allowed(self, out, None)

    def test_custom_meta_on_commander_role_by_someone_else_is_allowed(self):
        # The display-annotation exception of the built-in roles, and no more than that.
        old = _cr("d8:commander:operator", rules=SOME_RULES)
        new = _cr("d8:commander:operator", rules=SOME_RULES, annotations={"custom.meta.deckhouse.io/title": "Operator"})
        out = self.run_hook(update_binding_context(old, new))
        tests.assert_validation_allowed(self, out, None)

    def test_builtin_kind_labels_are_reserved(self):
        for kind in ["role", "capability"]:
            with self.subTest(kind=kind):
                out = self.run_hook(
                    binding_context("my-role", labels={"rbac.deckhouse.io/kind": kind})
                )
                tests.assert_validation_deny(
                    self,
                    out,
                    f'The label "rbac.deckhouse.io/kind: {kind}" is reserved for Deckhouse '
                    'built-in objects. Use "custom-role" or "custom-capability" instead.',
                )

    def test_custom_kind_requires_custom_name_prefix(self):
        out = self.run_hook(
            binding_context(
                "my-role",
                labels={"rbac.deckhouse.io/kind": "custom-role"},
                selector_labels=[{"rbac.deckhouse.io/aggregate-to-namespace-as": "viewer"}],
            )
        )
        tests.assert_validation_deny(
            self,
            out,
            'ClusterRole "my-role" labeled "rbac.deckhouse.io/kind: custom-role" '
            'must be named with the "d8:custom:" prefix.',
        )

    def test_custom_role_must_not_define_rules(self):
        out = self.run_hook(
            binding_context(
                "d8:custom:namespace:developer",
                labels={"rbac.deckhouse.io/kind": "custom-role"},
                rules=SOME_RULES,
                selector_labels=[{"rbac.deckhouse.io/aggregate-to-namespace-as": "viewer"}],
            )
        )
        tests.assert_validation_deny(
            self,
            out,
            'ClusterRole "d8:custom:namespace:developer" with "rbac.deckhouse.io/kind: custom-role" '
            "must not define rules. Move the rules to a custom-capability and aggregate it.",
        )

    def test_custom_role_must_define_aggregation(self):
        out = self.run_hook(
            binding_context(
                "d8:custom:namespace:developer",
                labels={"rbac.deckhouse.io/kind": "custom-role"},
            )
        )
        tests.assert_validation_deny(
            self,
            out,
            'ClusterRole "d8:custom:namespace:developer" with "rbac.deckhouse.io/kind: custom-role" '
            "must define aggregationRule.clusterRoleSelectors.",
        )

    def test_custom_role_projection_above_viewer_is_denied(self):
        for use_role in ("user", "manager", "admin", "superadmin", "backup-agent"):
            with self.subTest(use_role=use_role):
                out = self.run_hook(
                    binding_context(
                        "d8:custom:security:auditor",
                        labels={
                            "rbac.deckhouse.io/kind": "custom-role",
                            "rbac.deckhouse.io/scope": "subsystem",
                            "rbac.deckhouse.io/subsystem": "security",
                            "rbac.deckhouse.io/use-role": use_role,
                        },
                        selector_labels=[{"rbac.deckhouse.io/aggregate-to-security-as": "viewer"}],
                    )
                )
                tests.assert_validation_deny(
                    self,
                    out,
                    f'ClusterRole "d8:custom:security:auditor" must not carry "rbac.deckhouse.io/use-role: {use_role}": '
                    + DENY_USE_ROLE_TAIL,
                )

    def test_custom_role_projection_as_viewer_is_allowed(self):
        out = self.run_hook(
            binding_context(
                "d8:custom:security:auditor",
                labels={
                    "rbac.deckhouse.io/kind": "custom-role",
                    "rbac.deckhouse.io/scope": "subsystem",
                    "rbac.deckhouse.io/subsystem": "security",
                    "rbac.deckhouse.io/use-role": "viewer",
                },
                selector_labels=[{"rbac.deckhouse.io/aggregate-to-security-as": "viewer"}],
            )
        )
        tests.assert_validation_allowed(self, out, None)

    def test_custom_capability_with_a_projection_label_is_denied(self):
        out = self.run_hook(
            binding_context(
                "d8:custom:system-capability:x",
                labels={
                    "rbac.deckhouse.io/kind": "custom-capability",
                    "rbac.deckhouse.io/scope": "system",
                    "rbac.deckhouse.io/use-role": "admin",
                },
                rules=SOME_RULES,
            )
        )
        tests.assert_validation_deny(
            self,
            out,
            'ClusterRole "d8:custom:system-capability:x" must not carry "rbac.deckhouse.io/use-role: admin": '
            + DENY_USE_ROLE_TAIL,
        )

    def test_projection_label_is_checked_by_scope_whatever_the_name(self):
        # user-authz-controller projects every ClusterRole with a system or subsystem scope label,
        # whatever its name and kind, so a role without the custom kind is held to the same limit.
        out = self.run_hook(
            binding_context(
                "evil",
                labels={"rbac.deckhouse.io/scope": "subsystem", "rbac.deckhouse.io/use-role": "superadmin"},
                selector_labels=[{"rbac.deckhouse.io/aggregate-to-security-as": "viewer"}],
            )
        )
        tests.assert_validation_deny(
            self, out, 'ClusterRole "evil" must not carry "rbac.deckhouse.io/use-role: superadmin": ' + DENY_USE_ROLE_TAIL
        )

    def test_projection_label_without_a_manage_scope_is_not_checked(self):
        out = self.run_hook(
            binding_context("reader", labels={"rbac.deckhouse.io/use-role": "admin"}, rules=SOME_RULES)
        )
        tests.assert_validation_allowed(self, out, None)

    def test_commander_role_projection_label_is_left_to_commander(self):
        out = self.run_hook(
            binding_context(
                "d8:commander:operator",
                labels={"rbac.deckhouse.io/scope": "system", "rbac.deckhouse.io/use-role": "admin"},
                rules=SOME_RULES,
                username=cluster_roles.COMMANDER_AGENT,
            )
        )
        tests.assert_validation_allowed(self, out, None)

    def test_commander_role_projection_label_by_someone_else_is_denied(self):
        out = self.run_hook(
            binding_context(
                "d8:commander:operator",
                labels={"rbac.deckhouse.io/scope": "system", "rbac.deckhouse.io/use-role": "admin"},
                rules=SOME_RULES,
            )
        )
        tests.assert_validation_deny(self, out, RESERVED_PREFIX_MSG)

    def test_custom_role_lineage_mixing_is_forbidden(self):
        out = self.run_hook(
            binding_context(
                "d8:custom:namespace:developer",
                labels={"rbac.deckhouse.io/kind": "custom-role"},
                selector_labels=[
                    {"rbac.deckhouse.io/aggregate-to-namespace-as": "admin"},
                    {"rbac.deckhouse.io/aggregate-to-system-as": "manager"},
                ],
            )
        )
        tests.assert_validation_deny(
            self,
            out,
            'ClusterRole "d8:custom:namespace:developer" must not aggregate the "system" lineage '
            'together with the "namespace" lineage: mixing system and namespace/project scopes is forbidden.',
        )

    def test_custom_capability_may_not_aggregate_at_all(self):
        # This used to check lineage mixing on a capability. A capability now may not carry an
        # aggregationRule in the first place -- it is the leaf of the model -- so that refusal comes
        # first and covers mixing as well; lineage mixing on a role is checked by the test above.
        out = self.run_hook(
            binding_context(
                "d8:custom:namespace-capability:foo",
                labels={"rbac.deckhouse.io/kind": "custom-capability"},
                selector_labels=[
                    {"rbac.deckhouse.io/aggregate-to-project-as": "admin"},
                    {"rbac.deckhouse.io/aggregate-to-network-as": "manager"},
                ],
            )
        )
        tests.assert_validation_deny(
            self,
            out,
            'ClusterRole "d8:custom:namespace-capability:foo" with "rbac.deckhouse.io/kind: '
            'custom-capability" must not define aggregationRule: a capability carries rules and is '
            "aggregated by roles, it does not aggregate other capabilities.",
        )

    def test_valid_custom_role_is_allowed(self):
        # The documented pattern: a custom role pulls a custom lineage with its own
        # capabilities plus a base built-in tenant lineage.
        out = self.run_hook(
            binding_context(
                "d8:custom:namespace:developer",
                labels={"rbac.deckhouse.io/kind": "custom-role"},
                selector_labels=[
                    {"rbac.deckhouse.io/aggregate-to-mycustom-as": "manager"},
                    {"rbac.deckhouse.io/aggregate-to-namespace-as": "viewer"},
                ],
            )
        )
        tests.assert_validation_allowed(self, out, None)

    def test_valid_custom_capability_is_allowed(self):
        out = self.run_hook(
            binding_context(
                "d8:custom:namespace-capability:view-logs",
                labels={
                    "rbac.deckhouse.io/kind": "custom-capability",
                    "rbac.deckhouse.io/aggregate-to-namespace-as": "viewer",
                },
                rules=SOME_RULES,
            )
        )
        tests.assert_validation_allowed(self, out, None)

    def test_custom_meta_annotations_are_allowed_on_custom_role(self):
        # Administrators may override how a role is displayed via the
        # custom.meta.deckhouse.io/{title,description} annotations (UI priority
        # custom.meta > <lang>.meta > name). The webhook must not reject them.
        out = self.run_hook(
            binding_context(
                "d8:custom:namespace:developer",
                labels={"rbac.deckhouse.io/kind": "custom-role"},
                annotations={
                    "custom.meta.deckhouse.io/title": "Developer (custom)",
                    "custom.meta.deckhouse.io/description": "Custom developer role",
                    "en.meta.deckhouse.io/title": "Developer",
                    "ru.meta.deckhouse.io/title": "Developer [ru]",
                },
                selector_labels=[{"rbac.deckhouse.io/aggregate-to-namespace-as": "viewer"}],
            )
        )
        tests.assert_validation_allowed(self, out, None)

    def test_custom_meta_annotations_are_allowed_on_custom_capability(self):
        out = self.run_hook(
            binding_context(
                "d8:custom:namespace-capability:view-logs",
                labels={
                    "rbac.deckhouse.io/kind": "custom-capability",
                    "rbac.deckhouse.io/aggregate-to-namespace-as": "viewer",
                },
                annotations={
                    "custom.meta.deckhouse.io/title": "View logs (custom)",
                    "custom.meta.deckhouse.io/description": "Read pod logs",
                },
                rules=SOME_RULES,
            )
        )
        tests.assert_validation_allowed(self, out, None)

    def test_custom_meta_annotations_are_allowed_on_plain_role(self):
        out = self.run_hook(
            binding_context(
                "my-own-role",
                rules=SOME_RULES,
                annotations={"custom.meta.deckhouse.io/title": "My role"},
            )
        )
        tests.assert_validation_allowed(self, out, None)

    def test_admin_can_aggregate_disabled_role_into_custom_role(self):
        # A role annotated rbac.deckhouse.io/disabled-for-direct-use-in-projects must not be
        # granted directly via a (Cluster)ProjectRoleBinding, but an administrator may still
        # aggregate it into their own custom role. This webhook validates only the custom-role
        # object (name/kind/rules/selectors/lineage) and never inspects the disabled annotation on
        # the aggregated targets, so the aggregation is allowed.
        out = self.run_hook(
            binding_context(
                "d8:custom:project:auditor",
                labels={"rbac.deckhouse.io/kind": "custom-role"},
                selector_labels=[
                    {"rbac.deckhouse.io/aggregate-to-project-as": "view"},
                ],
            )
        )
        tests.assert_validation_allowed(self, out, None)

    # An administrator may override a BUILT-IN role's display name by setting only the
    # custom.meta.deckhouse.io/* annotations on it, despite the reserved "d8:" prefix.
    def test_admin_can_set_custom_meta_on_builtin_role(self):
        old = _cr(
            "d8:namespace:admin",
            labels={"rbac.deckhouse.io/kind": "role"},
            annotations={"en.meta.deckhouse.io/title": "Namespace Administrator"},
        )
        new = _cr(
            "d8:namespace:admin",
            labels={"rbac.deckhouse.io/kind": "role"},
            annotations={
                "en.meta.deckhouse.io/title": "Namespace Administrator",
                "custom.meta.deckhouse.io/title": "NS Owner",
                "custom.meta.deckhouse.io/description": "Renamed by the platform admin",
            },
        )
        out = self.run_hook(update_binding_context(old, new))
        tests.assert_validation_allowed(self, out, None)

    def test_builtin_role_update_changing_rules_is_denied(self):
        old = _cr("d8:namespace:admin", rules=[])
        new = _cr(
            "d8:namespace:admin",
            rules=SOME_RULES,
            annotations={"custom.meta.deckhouse.io/title": "sneaky"},
        )
        out = self.run_hook(update_binding_context(old, new))
        tests.assert_validation_deny(self, out, RESERVED_PREFIX_MSG)

    def test_builtin_role_update_changing_aggregation_is_denied(self):
        old = _cr(
            "d8:namespace:admin",
            aggregation={"clusterRoleSelectors": [{"matchLabels": {"a": "1"}}]},
        )
        new = _cr(
            "d8:namespace:admin",
            aggregation={"clusterRoleSelectors": [{"matchLabels": {"a": "2"}}]},
            annotations={"custom.meta.deckhouse.io/title": "sneaky"},
        )
        out = self.run_hook(update_binding_context(old, new))
        tests.assert_validation_deny(self, out, RESERVED_PREFIX_MSG)

    def test_builtin_role_update_changing_non_custom_annotation_is_denied(self):
        old = _cr("d8:namespace:admin", annotations={"en.meta.deckhouse.io/title": "A"})
        new = _cr(
            "d8:namespace:admin",
            annotations={
                "en.meta.deckhouse.io/title": "B",
                "custom.meta.deckhouse.io/title": "x",
            },
        )
        out = self.run_hook(update_binding_context(old, new))
        tests.assert_validation_deny(self, out, RESERVED_PREFIX_MSG)

    def test_builtin_role_update_changing_labels_is_denied(self):
        old = _cr("d8:namespace:admin", labels={"rbac.deckhouse.io/kind": "role"})
        new = _cr(
            "d8:namespace:admin",
            labels={"rbac.deckhouse.io/kind": "role", "evil": "1"},
            annotations={"custom.meta.deckhouse.io/title": "x"},
        )
        out = self.run_hook(update_binding_context(old, new))
        tests.assert_validation_deny(self, out, RESERVED_PREFIX_MSG)


CAPABILITY = "rbac.deckhouse.io/capability"


def delegatable_labels(scope):
    """
    Labels of a custom role claiming the delegatable label.

    The scope is explicit because a tenant-scoped role is not allowed to aggregate cluster-level
    capabilities in the first place, and that rule would answer first. Declaring the role
    system-scoped isolates the delegatable check -- and reproduces the very attempt it exists to
    stop: claim the cluster scope, which may aggregate anything, and ask for the label anyway.
    """
    return {
        "rbac.deckhouse.io/kind": "custom-role",
        "rbac.deckhouse.io/scope": scope,
        "rbac.deckhouse.io/delegatable": "true",
    }

def delegatable_deny_msg(scope):
    return (
        f'ClusterRole "d8:custom:{scope}:role-a" must not be labeled "rbac.deckhouse.io/delegatable: true": '
        "a role bindable inside a project may aggregate namespace and project capabilities only."
    )


class TestDelegatableCustomRole(unittest.TestCase):
    """
    The delegatable label is what lets a role reach a project namespace, so it may only be claimed
    by a role assembled from namespace/project capabilities. The lineage check next to it does not
    cover this: it reads the "aggregate-to-<lineage>-as" selectors, while a role built from
    individual capabilities selects them by the capability label instead.
    """

    def run_hook(self, ctx):
        return hook.testrun(cluster_roles.main, [ctx])

    def _run(self, selector_values, labels=None, scope="project"):
        return self.run_hook(
            binding_context(
                f"d8:custom:{scope}:role-a",
                labels=labels if labels is not None else delegatable_labels(scope),
                selector_labels=[{CAPABILITY: value} for value in selector_values],
            )
        )

    def test_namespace_capabilities_may_be_delegatable(self):
        out = self._run(["namespace-capability.kubernetes.view_logs", "namespace-capability.cert-manager.view"])
        tests.assert_validation_allowed(self, out, None)

    def test_project_capabilities_may_be_delegatable(self):
        out = self._run(["project-capability.multitenancy-manager.view"])
        tests.assert_validation_allowed(self, out, None)

    def test_custom_tenant_capabilities_may_be_delegatable(self):
        out = self._run(["custom.project-capability.extra-a1b2c3", "custom.namespace-capability.extra-d4e5f6"])
        tests.assert_validation_allowed(self, out, None)

    def test_system_capability_may_not_be_delegatable(self):
        out = self._run(["namespace-capability.kubernetes.view_logs", "system-capability.deckhouse.manage"], scope="system")
        tests.assert_validation_deny(self, out, delegatable_deny_msg("system"))

    def test_subsystem_capability_may_not_be_delegatable(self):
        out = self._run(["subsystem-capability.security.view"], scope="system")
        tests.assert_validation_deny(self, out, delegatable_deny_msg("system"))

    def test_custom_system_capability_may_not_be_delegatable(self):
        out = self._run(["custom.system-capability.hh-bqjxg0"], scope="system")
        tests.assert_validation_deny(self, out, delegatable_deny_msg("system"))

    def test_unreadable_capability_value_may_not_be_delegatable(self):
        out = self._run(["whatever"], scope="system")
        tests.assert_validation_deny(self, out, delegatable_deny_msg("system"))

    def test_tenant_lineage_selector_may_be_delegatable(self):
        out = self.run_hook(
            binding_context(
                "d8:custom:project:role-a",
                labels=delegatable_labels("project"),
                selector_labels=[{"rbac.deckhouse.io/aggregate-to-namespace-as": "admin"}],
            )
        )
        tests.assert_validation_allowed(self, out, None)

    def test_system_lineage_selector_may_not_be_delegatable(self):
        out = self.run_hook(
            binding_context(
                "d8:custom:system:role-a",
                labels=delegatable_labels("system"),
                selector_labels=[{"rbac.deckhouse.io/aggregate-to-security-as": "viewer"}],
            )
        )
        tests.assert_validation_deny(self, out, delegatable_deny_msg("system"))

    def test_selector_by_another_label_may_not_be_delegatable(self):
        out = self.run_hook(
            binding_context(
                "d8:custom:system:role-a",
                labels=delegatable_labels("system"),
                selector_labels=[{"some.other/label": "value"}],
            )
        )
        tests.assert_validation_deny(self, out, delegatable_deny_msg("system"))

    def test_same_role_without_the_label_is_untouched(self):
        out = self._run(
            ["system-capability.deckhouse.manage"],
            labels={"rbac.deckhouse.io/kind": "custom-role", "rbac.deckhouse.io/scope": "system"},
            scope="system",
        )
        tests.assert_validation_allowed(self, out, None)


AGGREGATED_RULES = [{"apiGroups": [""], "resources": ["pods"], "verbs": ["get"]}]
CUSTOM_ROLE_LABELS = {"rbac.deckhouse.io/kind": "custom-role"}
AGGREGATION = {"clusterRoleSelectors": [{"matchLabels": {"rbac.deckhouse.io/capability": "namespace-capability.kubernetes.view_logs"}}]}

NO_RULES_MSG = (
    'ClusterRole "d8:custom:project:role-a" with "rbac.deckhouse.io/kind: custom-role" must not define rules. '
    "Move the rules to a custom-capability and aggregate it."
)


class TestAggregatedCustomRoleIsEditable(unittest.TestCase):
    """
    After creation .rules belongs to the aggregation controller, so every later write carries rules
    the user never authored — a plain "kubectl label" sends them straight back. Objecting to those
    would make an aggregated custom role uneditable, which is why UPDATE compares with the old
    object instead of just looking at the presence of rules.
    """

    def run_hook(self, ctx):
        return hook.testrun(cluster_roles.main, [ctx])

    def _role(self, labels=None, rules=None):
        return _cr(
            "d8:custom:project:role-a",
            labels=labels if labels is not None else CUSTOM_ROLE_LABELS,
            rules=rules,
            aggregation=AGGREGATION,
        )

    def test_create_with_rules_is_still_denied(self):
        out = self.run_hook(
            binding_context(
                "d8:custom:project:role-a",
                labels=CUSTOM_ROLE_LABELS,
                rules=AGGREGATED_RULES,
                selector_labels=[{"rbac.deckhouse.io/capability": "namespace-capability.kubernetes.view_logs"}],
            )
        )
        tests.assert_validation_deny(self, out, NO_RULES_MSG)

    def test_labeling_an_aggregated_role_is_allowed(self):
        old = self._role(rules=AGGREGATED_RULES)
        new = self._role(
            labels={**CUSTOM_ROLE_LABELS, "rbac.deckhouse.io/delegatable": "true"},
            rules=AGGREGATED_RULES,
        )
        out = self.run_hook(update_binding_context(old, new))
        tests.assert_validation_allowed(self, out, None)

    def test_changing_the_rules_of_an_aggregated_role_is_denied(self):
        old = self._role(rules=AGGREGATED_RULES)
        new = self._role(rules=AGGREGATED_RULES + [{"apiGroups": [""], "resources": ["secrets"], "verbs": ["*"]}])
        out = self.run_hook(update_binding_context(old, new))
        tests.assert_validation_deny(self, out, NO_RULES_MSG)

    def test_adding_rules_to_a_role_that_had_none_is_denied(self):
        old = self._role()
        new = self._role(rules=AGGREGATED_RULES)
        out = self.run_hook(update_binding_context(old, new))
        tests.assert_validation_deny(self, out, NO_RULES_MSG)

    def test_dropping_the_rules_is_allowed(self):
        old = self._role(rules=AGGREGATED_RULES)
        new = self._role()
        out = self.run_hook(update_binding_context(old, new))
        tests.assert_validation_allowed(self, out, None)


class TestTenantRoleStaysWithinItsWorld(unittest.TestCase):
    """
    Containment goes one way. A role granted in a namespace or a project must not reach for
    cluster-level capabilities, while a system/subsystem role may include namespace-level ones: a
    platform administrator holds those anyway, and forbidding it would only force duplication.
    """

    def run_hook(self, ctx):
        return hook.testrun(cluster_roles.main, [ctx])

    def _run(self, scope, selector, name="d8:custom:project:role-a", subsystem=None):
        labels = {"rbac.deckhouse.io/kind": "custom-role"}
        if scope is not None:
            labels["rbac.deckhouse.io/scope"] = scope
        if subsystem is not None:
            labels["rbac.deckhouse.io/subsystem"] = subsystem

        return self.run_hook(binding_context(name, labels=labels, selector_labels=[selector]))

    def _deny_msg(self, scope, offending, name="d8:custom:project:role-a"):
        return (
            f'ClusterRole "{name}" with "rbac.deckhouse.io/scope: {scope}" must not aggregate {offending}: '
            "a role granted in a namespace or a project may only aggregate namespace and project capabilities."
        )

    def test_project_role_takes_tenant_capabilities(self):
        for value in ("namespace-capability.kubernetes.view_logs", "project-capability.multitenancy-manager.view"):
            with self.subTest(value=value):
                out = self._run("project", {CAPABILITY: value})
                tests.assert_validation_allowed(self, out, None)

    def test_project_role_may_not_take_cluster_capabilities(self):
        for value in ("system-capability.deckhouse.manage", "subsystem-capability.security.view", "custom.system-capability.hh-bqjxg0"):
            with self.subTest(value=value):
                out = self._run("project", {CAPABILITY: value})
                tests.assert_validation_deny(self, out, self._deny_msg("project", f'capability "{value}"'))

    def test_namespace_role_may_not_take_cluster_capabilities(self):
        out = self._run("namespace", {CAPABILITY: "system-capability.deckhouse.manage"}, name="d8:custom:namespace:role-a")
        tests.assert_validation_deny(
            self,
            out,
            self._deny_msg("namespace", 'capability "system-capability.deckhouse.manage"', name="d8:custom:namespace:role-a"),
        )

    def test_tenant_role_may_not_take_a_system_lineage(self):
        out = self._run("project", {"rbac.deckhouse.io/aggregate-to-security-as": "viewer"})
        tests.assert_validation_deny(self, out, self._deny_msg("project", 'the "security" lineage'))

    def test_tenant_role_may_not_take_a_subsystem_lineage(self):
        """
        Every subsystem of the role model, the old ones that the aliases still collect, and the all
        lineage of the previous scheme, which the aliases of d8:manage:all and d8:use:role collect.
        """
        for lineage in (
            "iam",
            "security",
            "cluster",
            "delivery",
            "network",
            "storage",
            "observability",
            "managed-services",
            "deckhouse",
            "infrastructure",
            "kubernetes",
            "networking",
            "all",
        ):
            for scope, name in (("project", "d8:custom:project:role-a"), ("namespace", "d8:custom:namespace:role-a")):
                with self.subTest(lineage=lineage, scope=scope):
                    out = self._run(scope, {f"rbac.deckhouse.io/aggregate-to-{lineage}-as": "manager"}, name=name)
                    tests.assert_validation_deny(self, out, self._deny_msg(scope, f'the "{lineage}" lineage', name=name))

    def test_tenant_role_takes_a_tenant_lineage(self):
        out = self._run("project", {"rbac.deckhouse.io/aggregate-to-namespace-as": "admin"})
        tests.assert_validation_allowed(self, out, None)

    def test_cluster_role_may_take_namespace_capabilities(self):
        """The asymmetry: the other direction is allowed on purpose."""
        for scope, name, subsystem in (("system", "d8:custom:system:role-a", None), ("subsystem", "d8:custom:security:role-a", "security")):
            with self.subTest(scope=scope):
                out = self._run(scope, {CAPABILITY: "namespace-capability.kubernetes.view_logs"}, name=name, subsystem=subsystem)
                tests.assert_validation_allowed(self, out, None)

    def test_cluster_role_takes_cluster_capabilities(self):
        out = self._run("system", {CAPABILITY: "system-capability.deckhouse.manage"}, name="d8:custom:system:role-a")
        tests.assert_validation_allowed(self, out, None)

    def test_cluster_role_takes_the_capabilities_of_a_module_on_the_previous_scheme(self):
        """
        The D8UserAuthzRetiredAggregationLabel alert tells to select the capabilities of a module of
        the previous scheme by the module and the manage kind, with the old lineage at a level for a
        role that only views, because they carry no capability label.
        """
        for selector in (
            {"module": "ingress-nginx", "rbac.deckhouse.io/kind": "manage"},
            {"module": "ingress-nginx", "rbac.deckhouse.io/kind": "manage", "rbac.deckhouse.io/aggregate-to-networking-as": "viewer"},
        ):
            with self.subTest(selector=selector):
                out = self._run("system", selector, name="d8:custom:system:ingress-nginx")
                tests.assert_validation_allowed(self, out, None)

    def test_role_without_a_scope_is_treated_as_tenant(self):
        """It is bindable by a project role binding, so it is judged by the stricter rule."""
        out = self._run(None, {CAPABILITY: "system-capability.deckhouse.manage"})
        tests.assert_validation_deny(self, out, self._deny_msg("<unset>", 'capability "system-capability.deckhouse.manage"'))

    def test_capability_without_aggregation_is_untouched(self):
        out = self.run_hook(
            binding_context(
                "d8:custom:project-capability:cap-a",
                labels={"rbac.deckhouse.io/kind": "custom-capability", "rbac.deckhouse.io/scope": "project"},
                rules=SOME_RULES,
            )
        )
        tests.assert_validation_allowed(self, out, None)


class TestNameMatchesScope(unittest.TestCase):
    """
    The name is what people read in a binding, in an audit log and in the console, while the checks
    judge by the scope label. A role called "d8:custom:project:foo" that declares itself
    system-scoped tells two different stories, so it is refused.
    """

    def run_hook(self, ctx):
        return hook.testrun(cluster_roles.main, [ctx])

    def _run(self, name, kind="custom-role", scope=None, subsystem=None):
        labels = {"rbac.deckhouse.io/kind": kind}
        if scope is not None:
            labels["rbac.deckhouse.io/scope"] = scope
        if subsystem is not None:
            labels["rbac.deckhouse.io/subsystem"] = subsystem

        return self.run_hook(
            binding_context(
                name,
                labels=labels,
                selector_labels=[{CAPABILITY: "namespace-capability.kubernetes.view_logs"}],
            )
        )

    def _deny_msg(self, name, scope, expected):
        return (
            f'ClusterRole "{name}" with "rbac.deckhouse.io/scope: {scope}" must be named '
            f'"d8:custom:{expected}:<name>": the name and the scope must not disagree.'
        )

    def test_matching_names_are_allowed(self):
        for name, scope in (
            ("d8:custom:namespace:role-a", "namespace"),
            ("d8:custom:project:role-a", "project"),
            ("d8:custom:system:role-a", "system"),
        ):
            with self.subTest(scope=scope):
                tests.assert_validation_allowed(self, self._run(name, scope=scope), None)

    def test_a_project_name_may_not_claim_the_system_scope(self):
        out = self._run("d8:custom:project:role-a", scope="system")
        tests.assert_validation_deny(self, out, self._deny_msg("d8:custom:project:role-a", "system", "system"))

    def test_a_system_name_may_not_claim_a_tenant_scope(self):
        out = self._run("d8:custom:system:role-a", scope="project")
        tests.assert_validation_deny(self, out, self._deny_msg("d8:custom:system:role-a", "project", "project"))

    def test_subsystem_role_is_named_after_its_subsystem(self):
        tests.assert_validation_allowed(
            self, self._run("d8:custom:security:role-a", scope="subsystem", subsystem="security"), None
        )

    def test_subsystem_role_named_after_another_subsystem_is_denied(self):
        out = self._run("d8:custom:storage:role-a", scope="subsystem", subsystem="security")
        tests.assert_validation_deny(self, out, self._deny_msg("d8:custom:storage:role-a", "subsystem", "security"))

    def test_subsystem_role_without_the_subsystem_label_is_not_judged_by_name(self):
        """Nothing names the expected segment, so there is nothing to compare the name against."""
        tests.assert_validation_allowed(self, self._run("d8:custom:whatever:role-a", scope="subsystem"), None)

    def test_capability_is_named_after_its_scope(self):
        tests.assert_validation_allowed(
            self,
            self.run_hook(
                binding_context(
                    "d8:custom:project-capability:cap-a",
                    labels={"rbac.deckhouse.io/kind": "custom-capability", "rbac.deckhouse.io/scope": "project"},
                    rules=SOME_RULES,
                )
            ),
            None,
        )

    def test_capability_named_after_another_scope_is_denied(self):
        out = self.run_hook(
            binding_context(
                "d8:custom:namespace-capability:cap-a",
                labels={"rbac.deckhouse.io/kind": "custom-capability", "rbac.deckhouse.io/scope": "system"},
                rules=SOME_RULES,
            )
        )
        tests.assert_validation_deny(
            self, out, self._deny_msg("d8:custom:namespace-capability:cap-a", "system", "system-capability")
        )

    def test_a_role_without_a_scope_claims_nothing(self):
        """It declares no scope, so there is no second story to contradict — and the containment
        rule already judges it as tenant-scoped."""
        tests.assert_validation_allowed(self, self._run("d8:custom:system:role-a"), None)


class TestDelegatableOutsideTheFramework(unittest.TestCase):
    """
    The grant registry admits a ClusterRole into a project by one label and nothing else: it excludes
    everything without rbac.deckhouse.io/delegatable and admits everything with it. So the label has
    to answer for itself, whatever the object calls itself otherwise — a role that carried it without
    the framework labels used to be bindable in every project and validated by nothing.
    """

    def run_hook(self, ctx):
        return hook.testrun(cluster_roles.main, [ctx])

    def _deny_msg(self, name):
        return (
            f'ClusterRole "{name}" must not be labeled "rbac.deckhouse.io/delegatable: true": '
            "a role bindable inside a project may aggregate namespace and project capabilities only."
        )

    def test_own_rules_without_the_kind_label(self):
        out = self.run_hook(
            binding_context(
                "team-a-role",
                labels={"rbac.deckhouse.io/delegatable": "true"},
                rules=[{"apiGroups": ["*"], "resources": ["*"], "verbs": ["*"]}],
            )
        )
        tests.assert_validation_deny(self, out, self._deny_msg("team-a-role"))

    def test_system_lineage_without_the_kind_label(self):
        out = self.run_hook(
            binding_context(
                "team-a-role",
                labels={"rbac.deckhouse.io/delegatable": "true"},
                selector_labels=[{"rbac.deckhouse.io/aggregate-to-security-as": "manager"}],
            )
        )
        tests.assert_validation_deny(self, out, self._deny_msg("team-a-role"))

    def test_tenant_capabilities_without_the_kind_label_are_fine(self):
        """The label is not a framework membership card: what it demands is tenant capabilities."""
        out = self.run_hook(
            binding_context(
                "team-a-role",
                labels={"rbac.deckhouse.io/delegatable": "true"},
                selector_labels=[{CAPABILITY: "namespace-capability.kubernetes.view_logs"}],
            )
        )
        tests.assert_validation_allowed(self, out, None)

    def test_a_role_without_the_label_is_none_of_this_business(self):
        out = self.run_hook(
            binding_context("team-a-role", rules=[{"apiGroups": ["*"], "resources": ["*"], "verbs": ["*"]}])
        )
        tests.assert_validation_allowed(self, out, None)


class TestCustomNameWithoutTheKindLabel(unittest.TestCase):
    """A d8:custom: name is a claim of its own, and the rules about what such a name may mean apply
    to it whether or not the object also carries the framework label."""

    def run_hook(self, ctx):
        return hook.testrun(cluster_roles.main, [ctx])

    def test_mixing_lineages(self):
        out = self.run_hook(
            binding_context(
                "d8:custom:project:role-a",
                labels={},
                selector_labels=[
                    {"rbac.deckhouse.io/aggregate-to-project-as": "user"},
                    {"rbac.deckhouse.io/aggregate-to-security-as": "manager"},
                ],
            )
        )
        tests.assert_validation_deny(
            self,
            out,
            'ClusterRole "d8:custom:project:role-a" must not aggregate the "security" lineage together '
            'with the "project" lineage: mixing system and namespace/project scopes is forbidden.',
        )

    def test_the_name_must_not_contradict_the_scope(self):
        out = self.run_hook(
            binding_context(
                "d8:custom:project:role-a",
                labels={"rbac.deckhouse.io/scope": "system"},
                selector_labels=[{"rbac.deckhouse.io/aggregate-to-system-as": "manager"}],
            )
        )
        tests.assert_validation_deny(
            self,
            out,
            'ClusterRole "d8:custom:project:role-a" with "rbac.deckhouse.io/scope: system" must be named '
            '"d8:custom:system:<name>": the name and the scope must not disagree.',
        )


class TestPlatformLineageLabelOnObject(unittest.TestCase):
    """
    The aggregation label on the object itself is what the platform roles select. An object that
    carries it without declaring itself a custom capability would be poured into the platform role
    by the aggregation controller, whatever its name -- so it is refused.
    """

    def run_hook(self, ctx):
        return hook.testrun(cluster_roles.main, [ctx])

    def test_plain_role_with_namespace_lineage_label_is_denied(self):
        out = self.run_hook(
            binding_context(
                "my-role",
                labels={"rbac.deckhouse.io/aggregate-to-namespace-as": "admin"},
                rules=SOME_RULES,
            )
        )
        tests.assert_validation_deny(
            self,
            out,
            'ClusterRole "my-role" carries the aggregation label of the "namespace" lineage but is not '
            'labeled "rbac.deckhouse.io/kind: custom-capability": only a custom capability may aggregate '
            "into a platform role.",
        )

    def test_plain_role_with_subsystem_lineage_label_is_denied(self):
        out = self.run_hook(
            binding_context(
                "my-role",
                labels={"rbac.deckhouse.io/aggregate-to-network-as": "manager"},
                rules=SOME_RULES,
            )
        )
        tests.assert_validation_deny(
            self,
            out,
            'ClusterRole "my-role" carries the aggregation label of the "network" lineage but is not '
            'labeled "rbac.deckhouse.io/kind: custom-capability": only a custom capability may aggregate '
            "into a platform role.",
        )

    def test_plain_role_with_a_lineage_label_of_the_role_model_is_denied(self):
        for lineage in ("iam", "cluster", "delivery", "network", "managed-services"):
            with self.subTest(lineage=lineage):
                out = self.run_hook(
                    binding_context(
                        "my-role",
                        labels={f"rbac.deckhouse.io/aggregate-to-{lineage}-as": "manager"},
                        rules=SOME_RULES,
                    )
                )
                tests.assert_validation_deny(
                    self,
                    out,
                    f'ClusterRole "my-role" carries the aggregation label of the "{lineage}" lineage but is not '
                    'labeled "rbac.deckhouse.io/kind: custom-capability": only a custom capability may aggregate '
                    "into a platform role.",
                )

    def test_custom_role_with_lineage_label_on_itself_is_denied(self):
        # A custom role aggregates capabilities through selectors; carrying the lineage label on
        # itself would make the platform role aggregate the custom role instead.
        out = self.run_hook(
            binding_context(
                "d8:custom:namespace:developer",
                labels={
                    "rbac.deckhouse.io/kind": "custom-role",
                    "rbac.deckhouse.io/aggregate-to-namespace-as": "admin",
                },
                selector_labels=[{"rbac.deckhouse.io/capability": "custom.namespace-capability.x"}],
            )
        )
        tests.assert_validation_deny(
            self,
            out,
            'ClusterRole "d8:custom:namespace:developer" carries the aggregation label of the "namespace" '
            'lineage but is not labeled "rbac.deckhouse.io/kind: custom-capability": only a custom '
            "capability may aggregate into a platform role.",
        )

    def test_custom_capability_with_lineage_label_is_allowed(self):
        out = self.run_hook(
            binding_context(
                "d8:custom:namespace-capability:developer-base",
                labels={
                    "rbac.deckhouse.io/kind": "custom-capability",
                    "rbac.deckhouse.io/scope": "namespace",
                    "rbac.deckhouse.io/aggregate-to-namespace-as": "manager",
                },
                rules=SOME_RULES,
            )
        )
        tests.assert_validation_allowed(self, out, None)

    def test_use_capability_of_the_previous_scheme_is_denied(self):
        # The d8:use:role:* aliases collect "kind: use" with the kubernetes lineage for the bindings
        # to the old names. The kubernetes lineage is a system lineage here, so a user can no longer
        # create or relabel such an object, and the aliases collect only what the previous release
        # and the modules released on their own left behind.
        out = self.run_hook(
            binding_context(
                "custom:use:capability:mycustom:superresource:view",
                labels={
                    "rbac.deckhouse.io/kind": "use",
                    "rbac.deckhouse.io/aggregate-to-kubernetes-as": "user",
                },
                rules=SOME_RULES,
            )
        )
        tests.assert_validation_deny(
            self,
            out,
            'ClusterRole "custom:use:capability:mycustom:superresource:view" carries the aggregation label of '
            'the "kubernetes" lineage but is not labeled "rbac.deckhouse.io/kind: custom-capability": only a '
            "custom capability may aggregate into a platform role.",
        )

    def test_objects_of_the_previous_scheme_on_the_all_lineage_are_denied(self):
        # The d8:use:role:<level> aliases collect "kind: use" with aggregate-to-all-as, the label of
        # the use roles of the modules with a subsystem of their own, and d8:manage:all:<level>
        # collects "kind: manage" with it. A user can create neither, so the aliases collect only
        # what the previous release and the modules left behind.
        for kind, level in (("use", "admin"), ("manage", "manager")):
            with self.subTest(kind=kind):
                out = self.run_hook(
                    binding_context(
                        f"custom:{kind}:all",
                        labels={
                            "rbac.deckhouse.io/kind": kind,
                            "rbac.deckhouse.io/aggregate-to-all-as": level,
                        },
                        rules=SOME_RULES,
                    )
                )
                tests.assert_validation_deny(
                    self,
                    out,
                    f'ClusterRole "custom:{kind}:all" carries the aggregation label of the "all" lineage but is not '
                    'labeled "rbac.deckhouse.io/kind: custom-capability": only a custom capability may aggregate '
                    "into a platform role.",
                )

    def test_custom_subsystem_role_of_the_previous_release_is_frozen(self):
        # The FAQ of the previous release labelled a custom subsystem role with aggregate-to-all-as, so
        # d8:manage:all:<level> collects it. Such a role stays as it is: an update that keeps the label and
        # changes what the role aggregates or grants is denied, one that changes nothing of it is allowed
        # (a GitOps tool applies the same manifest again), one that drops the label is allowed.
        old = _cr(
            "custom:manage:mycustom:manager",
            labels={
                "rbac.deckhouse.io/use-role": "admin",
                "rbac.deckhouse.io/kind": "manage",
                "rbac.deckhouse.io/level": "subsystem",
                "rbac.deckhouse.io/subsystem": "custom",
                "rbac.deckhouse.io/aggregate-to-all-as": "manager",
            },
            aggregation={
                "clusterRoleSelectors": [
                    {"matchLabels": {"rbac.deckhouse.io/kind": "manage", "rbac.deckhouse.io/aggregate-to-mycustom-as": "manager"}}
                ]
            },
        )
        frozen_msg = (
            'ClusterRole "custom:manage:mycustom:manager" carries the aggregation label of the "all" lineage but is '
            'not labeled "rbac.deckhouse.io/kind: custom-capability": only a custom capability may aggregate into '
            "a platform role."
        )
        relabelled = _cr(
            old["metadata"]["name"],
            labels={**old["metadata"]["labels"], "team": "ops", "helm.sh/chart": "roles-0.2.0"},
            aggregation=old["aggregationRule"],
        )
        out = self.run_hook(update_binding_context(old, relabelled))
        tests.assert_validation_allowed(self, out, None)

        reaggregated = _cr(
            old["metadata"]["name"],
            labels=old["metadata"]["labels"],
            aggregation={"clusterRoleSelectors": [{"matchLabels": {"rbac.deckhouse.io/kind": "manage"}}]},
        )
        out = self.run_hook(update_binding_context(old, reaggregated))
        tests.assert_validation_deny(self, out, frozen_msg)

        with_rules = _cr(
            old["metadata"]["name"],
            labels=old["metadata"]["labels"],
            rules=SOME_RULES,
            aggregation=old["aggregationRule"],
        )
        out = self.run_hook(update_binding_context(old, with_rules))
        tests.assert_validation_deny(self, out, frozen_msg)

        other_level = _cr(
            old["metadata"]["name"],
            labels={**old["metadata"]["labels"], "rbac.deckhouse.io/aggregate-to-all-as": "admin"},
            aggregation=old["aggregationRule"],
        )
        out = self.run_hook(update_binding_context(old, other_level))
        tests.assert_validation_deny(self, out, frozen_msg)

        another_lineage = _cr(
            old["metadata"]["name"],
            labels={**old["metadata"]["labels"], "rbac.deckhouse.io/aggregate-to-namespace-as": "admin"},
            aggregation=old["aggregationRule"],
        )
        out = self.run_hook(update_binding_context(old, another_lineage))
        tests.assert_validation_deny(
            self,
            out,
            'ClusterRole "custom:manage:mycustom:manager" carries the aggregation label of the "all, namespace" '
            'lineage but is not labeled "rbac.deckhouse.io/kind: custom-capability": only a custom capability may '
            "aggregate into a platform role.",
        )

        released = _cr(
            old["metadata"]["name"],
            labels={k: v for k, v in old["metadata"]["labels"].items() if k != "rbac.deckhouse.io/aggregate-to-all-as"},
            aggregation=old["aggregationRule"],
        )
        out = self.run_hook(update_binding_context(old, released))
        tests.assert_validation_allowed(self, out, None)

    def test_frozen_role_applied_again_is_allowed(self):
        # The frozen form of the FAQ: rules instead of aggregationRule. Argo CD applies it again with its
        # tracking label; the rules it pours into the platform role stay as they were.
        labels = {"rbac.deckhouse.io/kind": "use", "rbac.deckhouse.io/aggregate-to-kubernetes-as": "user"}
        frozen = _cr("custom:use:capability:mycustom:superresource:view", labels=labels, rules=SOME_RULES)
        reapplied = _cr(
            frozen["metadata"]["name"],
            labels={**labels, "argocd.argoproj.io/instance": "roles"},
            rules=SOME_RULES,
        )
        out = self.run_hook(update_binding_context(frozen, reapplied))
        tests.assert_validation_allowed(self, out, None)

    def test_frozen_role_relabelled_for_the_platform_selectors_is_denied(self):
        # The platform roles select by more than the aggregation label: d8:manage:* take a lineage with kind
        # NotIn [use], and the alerts skip a role with the module label. Changing those labels changes what
        # the platform collects or what the alert sees, so it is not an unchanged re-apply.
        labels = {"rbac.deckhouse.io/kind": "use", "rbac.deckhouse.io/aggregate-to-kubernetes-as": "manager"}
        name = "custom:use:capability:mycustom:superresource:manage"
        frozen = _cr(name, labels=labels, rules=SOME_RULES)
        changes = {
            "kind changed to manage": {**labels, "rbac.deckhouse.io/kind": "manage"},
            "kind removed": {"rbac.deckhouse.io/aggregate-to-kubernetes-as": "manager"},
            "module label added": {**labels, "module": "user-authz"},
            "heritage label added": {**labels, "heritage": "deckhouse"},
            "scope label added": {**labels, "rbac.deckhouse.io/scope": "namespace"},
        }
        for change, new_labels in changes.items():
            with self.subTest(change=change):
                out = self.run_hook(update_binding_context(frozen, _cr(name, labels=new_labels, rules=SOME_RULES)))
                tests.assert_validation_deny(
                    self,
                    out,
                    f'ClusterRole "{name}" carries the aggregation label of the "kubernetes" lineage but is not '
                    'labeled "rbac.deckhouse.io/kind: custom-capability": only a custom capability may aggregate '
                    "into a platform role.",
                )

    def test_foreign_aggregation_label_is_not_ours(self):
        # cluster.x-k8s.io/aggregate-to-manager and the like belong to other controllers.
        out = self.run_hook(
            binding_context(
                "capi-aggregated",
                labels={"cluster.x-k8s.io/aggregate-to-manager": "true"},
                rules=SOME_RULES,
            )
        )
        tests.assert_validation_allowed(self, out, None)

    def test_unknown_lineage_label_is_not_platform(self):
        out = self.run_hook(
            binding_context(
                "my-role",
                labels={"rbac.deckhouse.io/aggregate-to-mycustom-as": "manager"},
                rules=SOME_RULES,
            )
        )
        tests.assert_validation_allowed(self, out, None)


class TestCustomCapabilityDoesNotAggregate(unittest.TestCase):
    def run_hook(self, ctx):
        return hook.testrun(cluster_roles.main, [ctx])

    def test_custom_capability_with_aggregation_rule_is_denied(self):
        out = self.run_hook(
            binding_context(
                "d8:custom:namespace-capability:composite",
                labels={
                    "rbac.deckhouse.io/kind": "custom-capability",
                    "rbac.deckhouse.io/scope": "namespace",
                },
                selector_labels=[{"rbac.deckhouse.io/capability": "custom.namespace-capability.a"}],
            )
        )
        tests.assert_validation_deny(
            self,
            out,
            'ClusterRole "d8:custom:namespace-capability:composite" with "rbac.deckhouse.io/kind: '
            'custom-capability" must not define aggregationRule: a capability carries rules and is '
            "aggregated by roles, it does not aggregate other capabilities.",
        )

    def test_custom_capability_with_rules_only_is_allowed(self):
        out = self.run_hook(
            binding_context(
                "d8:custom:namespace-capability:leaf",
                labels={
                    "rbac.deckhouse.io/kind": "custom-capability",
                    "rbac.deckhouse.io/scope": "namespace",
                },
                rules=SOME_RULES,
            )
        )
        tests.assert_validation_allowed(self, out, None)


class TestSubsystemList(unittest.TestCase):
    """The subsystems of the role model are the system side. So are the subsystems of the legacy scheme
    that the model renamed or merged: no role of the model aggregates them, but the system capabilities
    of a module that has not migrated still carry them."""

    SUBSYSTEMS = ("iam", "security", "cluster", "delivery", "network", "storage", "observability", "managed-services")
    LEGACY_ONLY = ("deckhouse", "infrastructure", "kubernetes", "networking", "all")

    def run_hook(self, ctx):
        return hook.testrun(cluster_roles.main, [ctx])

    def test_the_lineages_are_the_system_and_the_subsystems(self):
        self.assertEqual(cluster_roles.SYSTEM_LINEAGES, {"system", *self.SUBSYSTEMS})
        self.assertEqual(cluster_roles.LEGACY_SYSTEM_LINEAGES, set(self.LEGACY_ONLY))

    def test_plain_role_with_the_label_of_a_subsystem_is_denied(self):
        for subsystem in self.SUBSYSTEMS + self.LEGACY_ONLY:
            with self.subTest(subsystem=subsystem):
                out = self.run_hook(binding_context("my-role", labels={f"rbac.deckhouse.io/aggregate-to-{subsystem}-as": "manager"}, rules=SOME_RULES))
                tests.assert_validation_deny(
                    self,
                    out,
                    f'ClusterRole "my-role" carries the aggregation label of the "{subsystem}" lineage but is not labeled '
                    '"rbac.deckhouse.io/kind: custom-capability": only a custom capability may aggregate into a platform role.',
                )

    def test_namespace_role_must_not_aggregate_a_subsystem(self):
        for subsystem in self.SUBSYSTEMS + self.LEGACY_ONLY:
            with self.subTest(subsystem=subsystem):
                out = self.run_hook(binding_context(
                    "d8:custom:namespace:role-a",
                    labels={"rbac.deckhouse.io/kind": "custom-role", "rbac.deckhouse.io/scope": "namespace"},
                    selector_labels=[{f"rbac.deckhouse.io/aggregate-to-{subsystem}-as": "viewer"}],
                ))
                tests.assert_validation_deny(
                    self,
                    out,
                    f'ClusterRole "d8:custom:namespace:role-a" with "rbac.deckhouse.io/scope: namespace" must not aggregate '
                    f'the "{subsystem}" lineage: a role granted in a namespace or a project may only aggregate namespace and project capabilities.',
                )

    def test_project_role_must_not_aggregate_a_legacy_subsystem(self):
        # The system capability of a module that has not migrated, such as d8:manage:permission:module:<module>:edit
        # with aggregate-to-infrastructure-as, would otherwise travel into a project.
        for subsystem in self.LEGACY_ONLY:
            with self.subTest(subsystem=subsystem):
                out = self.run_hook(binding_context(
                    "d8:custom:project:role-a",
                    labels={"rbac.deckhouse.io/kind": "custom-role", "rbac.deckhouse.io/scope": "project"},
                    selector_labels=[{f"rbac.deckhouse.io/aggregate-to-{subsystem}-as": "manager"}],
                ))
                tests.assert_validation_deny(
                    self,
                    out,
                    f'ClusterRole "d8:custom:project:role-a" with "rbac.deckhouse.io/scope: project" must not aggregate '
                    f'the "{subsystem}" lineage: a role granted in a namespace or a project may only aggregate namespace and project capabilities.',
                )

    def test_label_of_a_custom_lineage_is_neutral(self):
        out = self.run_hook(binding_context("my-role", labels={"rbac.deckhouse.io/aggregate-to-mycustom-as": "manager"}, rules=SOME_RULES))
        tests.assert_validation_allowed(self, out, None)


def with_subsystems(ctx, *subsystems):
    """The binding context with the subsystem roles the snapshot holds."""
    ctx.snapshots = {cluster_roles.SUBSYSTEM_ROLES_SNAPSHOT: [{"filterResult": {"subsystem": s}} for s in subsystems]}
    return ctx


class TestSubsystemOfAModule(unittest.TestCase):
    """A module the DKP subsystem table puts in none of the platform's subsystems may ship a subsystem of
    its own with its d8:subsystem roles; its lineage is then as much the system side as the platform's."""

    # The snapshot itself, its name, label selector and jqFilter, is a context binding of
    # templates/rbacv2-cluster-roles-validation-webhook.yaml, checked in template_tests/validation_webhooks_test.go.

    def run_hook(self, ctx):
        return hook.testrun(cluster_roles.main, [ctx])

    def test_aggregation_label_of_a_module_subsystem_is_the_platforms(self):
        labels = {"rbac.deckhouse.io/aggregate-to-example-as": "manager"}

        out = self.run_hook(with_subsystems(binding_context("sneaks-into-example", labels=labels, rules=SOME_RULES), "example"))
        tests.assert_validation_deny(
            self,
            out,
            'ClusterRole "sneaks-into-example" carries the aggregation label of the "example" lineage but is not labeled '
            '"rbac.deckhouse.io/kind: custom-capability": only a custom capability may aggregate into a platform role.',
        )

        # Without the subsystem role in the cluster the lineage is nobody's, and neutral.
        out = self.run_hook(binding_context("sneaks-into-example", labels=labels, rules=SOME_RULES))
        tests.assert_validation_allowed(self, out, None)

    def test_namespace_role_must_not_aggregate_a_module_subsystem(self):
        out = self.run_hook(with_subsystems(binding_context(
            "d8:custom:namespace:example-nodes",
            labels={"rbac.deckhouse.io/kind": "custom-role", "rbac.deckhouse.io/scope": "namespace"},
            selector_labels=[{"rbac.deckhouse.io/aggregate-to-example-as": "manager"}],
        ), "example"))
        tests.assert_validation_deny(
            self,
            out,
            'ClusterRole "d8:custom:namespace:example-nodes" with "rbac.deckhouse.io/scope: namespace" must not aggregate '
            'the "example" lineage: a role granted in a namespace or a project may only aggregate namespace and project capabilities.',
        )

    def test_subsystem_roles_of_the_platform_change_nothing(self):
        # user-authz ships the d8:subsystem:<name>:<level> roles of every platform subsystem, so the
        # snapshot repeats lineages the webhook already knows.
        ctx = with_subsystems(binding_context("my-role", labels={"rbac.deckhouse.io/aggregate-to-mycustom-as": "manager"}, rules=SOME_RULES), "cluster", "iam")
        self.assertEqual(cluster_roles._system_lineages(DotMap(ctx.toDict())), cluster_roles.SYSTEM_LINEAGES | cluster_roles.LEGACY_SYSTEM_LINEAGES)
        tests.assert_validation_allowed(self, self.run_hook(ctx), None)


class TestBuiltInCapabilityValueIsReserved(unittest.TestCase):
    """
    A role selects a capability by its capability label, and the aggregation controller takes every
    ClusterRole that carries the value. A value without the custom. prefix on an object a user writes
    would pour that object's rules into every role that selects the built-in capability.
    """

    SECRETS = [{"apiGroups": [""], "resources": ["secrets"], "verbs": ["get", "list"]}]

    def run_hook(self, ctx):
        return hook.testrun(cluster_roles.main, [ctx])

    def deny_message(self, name, value):
        return (
            f'ClusterRole "{name}" must not carry "rbac.deckhouse.io/capability: {value}": '
            'the values without the "custom." prefix are reserved for Deckhouse built-in capabilities.'
        )

    def test_custom_capability_with_a_built_in_value_is_denied(self):
        name = "d8:custom:namespace-capability:spoof"
        out = self.run_hook(
            binding_context(
                name,
                labels={
                    "rbac.deckhouse.io/kind": "custom-capability",
                    "rbac.deckhouse.io/scope": "namespace",
                    "rbac.deckhouse.io/capability": "namespace-capability.cert-manager.view",
                },
                rules=self.SECRETS,
            )
        )
        tests.assert_validation_deny(self, out, self.deny_message(name, "namespace-capability.cert-manager.view"))

    def test_role_without_a_kind_with_a_built_in_value_is_denied(self):
        out = self.run_hook(
            binding_context(
                "anything",
                labels={"rbac.deckhouse.io/capability": "namespace-capability.cert-manager.view"},
                rules=self.SECRETS,
            )
        )
        tests.assert_validation_deny(self, out, self.deny_message("anything", "namespace-capability.cert-manager.view"))

    def test_update_that_adds_a_built_in_value_is_denied(self):
        old = _cr("anything", rules=self.SECRETS)
        new = _cr("anything", labels={"rbac.deckhouse.io/capability": "system-capability.user-authz.edit"}, rules=self.SECRETS)
        out = self.run_hook(update_binding_context(old, new))
        tests.assert_validation_deny(self, out, self.deny_message("anything", "system-capability.user-authz.edit"))

    def test_update_that_keeps_a_built_in_value_is_allowed(self):
        """An object written before the check existed is applied again, with new rules and labels."""
        labels = {"rbac.deckhouse.io/capability": "namespace-capability.cert-manager.view"}
        old = _cr("anything", labels=labels, rules=self.SECRETS)
        new = _cr("anything", labels={**labels, "team": "a"}, rules=SOME_RULES)
        tests.assert_validation_allowed(self, self.run_hook(update_binding_context(old, new)), None)

    def test_update_that_changes_a_built_in_value_is_denied(self):
        old = _cr("anything", labels={"rbac.deckhouse.io/capability": "namespace-capability.cert-manager.view"}, rules=self.SECRETS)
        new = _cr("anything", labels={"rbac.deckhouse.io/capability": "system-capability.user-authz.edit"}, rules=self.SECRETS)
        out = self.run_hook(update_binding_context(old, new))
        tests.assert_validation_deny(self, out, self.deny_message("anything", "system-capability.user-authz.edit"))

    def test_update_that_turns_a_custom_value_into_a_built_in_one_is_denied(self):
        old = _cr("anything", labels={"rbac.deckhouse.io/capability": "custom.namespace-capability.team.view"}, rules=self.SECRETS)
        new = _cr("anything", labels={"rbac.deckhouse.io/capability": "namespace-capability.cert-manager.view"}, rules=self.SECRETS)
        out = self.run_hook(update_binding_context(old, new))
        tests.assert_validation_deny(self, out, self.deny_message("anything", "namespace-capability.cert-manager.view"))

    def test_custom_value_is_allowed(self):
        out = self.run_hook(
            binding_context(
                "d8:custom:namespace-capability:team-view",
                labels={
                    "rbac.deckhouse.io/kind": "custom-capability",
                    "rbac.deckhouse.io/scope": "namespace",
                    "rbac.deckhouse.io/capability": "custom.namespace-capability.team.view",
                },
                rules=SOME_RULES,
            )
        )
        tests.assert_validation_allowed(self, out, None)

    def test_selecting_built_in_values_is_allowed(self):
        out = self.run_hook(
            binding_context(
                "d8:custom:namespace:cert-manager-only",
                labels={
                    "rbac.deckhouse.io/kind": "custom-role",
                    "rbac.deckhouse.io/scope": "namespace",
                    "rbac.deckhouse.io/delegatable": "true",
                },
                selector_labels=[{"rbac.deckhouse.io/capability": "namespace-capability.cert-manager.view"}],
            )
        )
        tests.assert_validation_allowed(self, out, None)

    def test_display_annotations_on_a_built_in_capability_are_allowed(self):
        labels = {
            "heritage": "deckhouse",
            "rbac.deckhouse.io/kind": "capability",
            "rbac.deckhouse.io/capability": "namespace-capability.cert-manager.view",
        }
        old = _cr("d8:namespace-capability:cert-manager:view", labels=labels, rules=SOME_RULES)
        new = _cr(
            "d8:namespace-capability:cert-manager:view",
            labels=labels,
            annotations={"custom.meta.deckhouse.io/title": "Certificates, read"},
            rules=SOME_RULES,
        )
        tests.assert_validation_allowed(self, self.run_hook(update_binding_context(old, new)), None)


class TestCommanderConstantsMatchRoleEscalation(unittest.TestCase):
    """COMMANDER_AGENT and COMMANDER_PREFIX are copied into both handlers, because each one is
    inserted into its own ValidationWebhook via .Files.Get and cannot import the other. This is
    what keeps the two copies from drifting."""

    def test_commander_agent_and_prefix_match(self):
        self.assertEqual(role_escalation.COMMANDER_AGENT, cluster_roles.COMMANDER_AGENT)
        self.assertEqual(role_escalation.COMMANDER_PREFIX, cluster_roles.COMMANDER_PREFIX)


if __name__ == "__main__":
    unittest.main()
