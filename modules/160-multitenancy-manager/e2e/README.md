# Multitenancy-manager e2e tests

This directory holds the Chainsaw e2e suites of the `multitenancy-manager` module.
The GitLab e2e pipeline runs them on a fresh cluster through `testing/e2e/run-module-tests.sh`.

## Covered cases

The functional suite (`tests/`) covers the following cases:

| Case | What it asserts |
|------|-----------------|
| `project-default-lifecycle` | A Project on `default` reaches `Deployed` with all conditions `True`; the namespace gets the project, template, pod security and monitoring labels; `isolated` NetworkPolicy, `d8-project-quota`, `d8-administrators` and its RoleBinding, the `storageclasses` catalog and the Helm release exist; a parameter change is rendered; deletion removes the namespace and the release. |
| `project-secure-enforced` | A Project on `secure` renders the OperationPolicy and the quota; Gatekeeper refuses a privileged pod; the quota refuses a pod over it; `agnhost connect` reaches a `netexec` server from the same project and is blocked from another project. |
| `template-update-propagates` | A change of a custom ProjectTemplate reaches two projects within 60 seconds; afterwards the resourceVersion and Helm revision of both projects stay the same for 45 seconds; a template in use cannot be deleted. |
| `project-delete-cleanup` | A ProjectNamespace adds an additional namespace that inherits labels and the NetworkPolicy; misplaced ProjectNamespaces are refused; the `projects/delete` webhook refuses a user (`--as`) who cannot delete each namespace and names it; deletion removes both namespaces and the release. |
| `webhook-rejections` | The Project, ProjectTemplate and ProjectNamespace checks refuse invalid objects with the exact messages of the code; a Project on a missing template is admitted with a warning and reports `ProjectTemplateFound=False`. |
| `drift-and-protection` | A project administrator cannot delete `d8-administrators`; `system:masters` cannot change a template object or a module-owned namespace label but can set its own label; a quota change made as `system:sudouser` and a removed Project label are reverted. |
| `projectrolebinding-access` | A ProjectRoleBinding fans out into every project namespace, including one added later, and grants nothing outside; wrong roles, foreign ServiceAccounts, misplaced bindings and privilege escalation are refused. |
| `clusterprojectrolebinding-fanout` | A ClusterProjectRoleBinding reaches existing and new projects but not the `default` namespace; deleting it removes the RoleBindings; `cluster-admin` is refused. |
| `cluster-resource-grant` | A ClusterResourceGrantPolicy narrows the catalog; a PVC class is coerced with a warning; a PVC with `storageClassName: ""` keeps it; a PVC without a class gets the project default even when the project may use the cluster default StorageClass (skipped on a cluster without one); the `storageclasses` registration reports `DefaultFromResolved`; a Service class outside the grant is refused, a missing one is defaulted; a StatefulSet volume claim template and a Deployment ephemeral volume are refused with a class outside the grant, admitted with a granted or an empty class, and without a class are refused while the cluster default StorageClass is outside the grant and admitted while it is granted or the cluster has none; removing a GrantableClusterResourceDefinition removes its AvailableClusterResource. |
| `namespace-adoption` | The controller selects the `simple` template for a plain namespace and `default` for one with the extended monitoring label. The test checks that the pod security profile propagates from the Namespace to the Project. While the project is managed through its namespace, the API allows a server-side dry run of a Namespace deletion. After a user edits the Project spec and the project leaves this mode, the API denies the same request. The main namespace stays outside the project's Helm release. It retains the creator's `app.kubernetes.io/managed-by` label. Helm ownership metadata remains editable. If a user tries to remove the `projects.deckhouse.io/adopted` and `projects.deckhouse.io/namespace-outside-release` labels, the module preserves them and issues a warning. Replacing the entire Namespace or Project preserves protected keys. With `allowNamespacesWithoutProjects: false`, a regular user cannot create a namespace directly, while a member of `system:masters` can. |
| `security-policy-in-template` | `allowedUIDs` and `allowedGIDs` of `secure` render a SecurityPolicy; a pod outside the range is refused, a pod inside it is admitted. |
| `helm-to-structured-switch` | A Helm text template moved to structured fields and `manifests` keeps the UIDs of the NetworkPolicy and the ConfigMap; the project ends `Deployed` with no kept objects. |
| `api-conversion` | Project `v1alpha2` and `v1alpha3`, ClusterResourceGrantPolicy `v1alpha2` to `v1alpha1` and ProjectTemplate `v1alpha2` to `v1alpha1` convert as the conversion webhooks describe. |
| `project-name-collision` | A Project named `<project>-<suffix>` is admitted with the webhook warning and gets the `NamedLikeAdditionalNamespace` event. |
| `project-namespace-restored` | The main namespace of a Project deleted directly as `system:sudouser` is recreated with the project labels, and the Project stays `Deployed`. |
| `project-delete-recreate` | A Project is deleted and its namespace is created again in a tight loop while the Project is still being deleted, ten times; every time the old Project is gone within 2 minutes and the new namespace becomes a project of its own, and at least one attempt is proven, by the resourceVersions of a watch, to have created the namespace before the old Project went. |
| `clusterprojectrolebinding-status` | While one project namespace is held in `Terminating`, a ClusterProjectRoleBinding still reaches the active projects and reports `Ready=True`. The held namespace gets the RoleBinding once the controller recreates it. |

The destructive suite (`tests-destructive/`) has one case.
In `rollout-restart-under-probe`, the controller Deployment is restarted
while a probe sends dry-run creates of a Project and a ProjectRoleBinding every 200 ms.
The case asserts that no request fails,
that the Helm revision and the generation of an existing project do not change,
and that pods of only one revision remain.
The `PreviousRevisionStillRunning` event is not checked:
the controller sends it only after a 10-minute wait for the old pods.

## Prerequisites

Each test enables the modules it needs with `tests/common/scripts/ensure-module.sh`:
`multitenancy-manager`, `user-authz` and `admission-policy-engine`.
The script calls `testing/e2e/lib/module-enabled.sh ensure`, which records the original `spec.enabled` value.
`tests/common/scripts/module-setting.sh` changes only one setting of a ModuleConfig.
`restore-modules.sh` runs before and after each suite.
It deletes the `e2e-mtm-` objects a killed run left behind and puts the ModuleConfig changes back;
`spec.enabled` is restored with `module-enabled.sh restore-all`.

The tests run in the existing `default` namespace.
This avoids creating another Project for an ephemeral `chainsaw-*` namespace.
All objects use the `e2e-mtm-` prefix.
The helpers `module-enabled.sh` and `wait-deckhouse-queue.sh` are shared by the module suites and live in `testing/e2e/lib`.
The Taskfile finds them through `E2E_LIB_DIR`: the CI bundle sets it, in a checkout it defaults to that directory.

The tests assume the following about the cluster:

- the CNI enforces NetworkPolicy;
- the `registry.k8s.io/e2e-test-images/agnhost:2.53` image can be pulled;
- the kubeconfig user can impersonate users and groups,
  including `system:masters` and `system:sudouser`;
- the cluster runs a commercial edition of Deckhouse Platform:
  in Deckhouse Platform Open, the creation of a ProjectNamespace is refused,
  and the cases that create one fail.

## How to run

To run the suites, use the following commands:

```shell
task -d modules/160-multitenancy-manager/e2e run
task -d modules/160-multitenancy-manager/e2e run:destructive
task -d modules/160-multitenancy-manager/e2e lint
```

The `run` tasks exit with code 0 when every case passes.
The JUnit reports `multitenancy-manager.xml` and `multitenancy-manager-destructive.xml`
are written to `E2E_REPORTS_DIR`, or to `./reports` when it is not set.
The `lint` task prints `The document is valid` for the configuration and for every test.

## Cases that are not automated

The following planned checks are not automated:

- Firing of the `MultitenancyManagerPreviousRevisionStillRunning` alert.
  It has `for: 15m`, and the suite has no Prometheus access.
  The tests check the pod revisions instead.
- A ClusterProjectRoleBinding with a selector.
  The resource has no selector and always covers every non-virtual project, which the test checks.
- `Ready=False` after a write failure in an active project namespace.
  The unit test `TestReconcile_WritesStatusWhenANamespaceFails` covers the failed namespace and bound project count.
