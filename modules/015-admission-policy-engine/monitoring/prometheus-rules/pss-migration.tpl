- name: admission-policy-engine.pss-migration
  rules:
    - alert: D8SystemNamespaceRestrictedMigration
      expr: |
        max(
          d8_gatekeeper_exporter_constraint_information{
            name=~"d8-pod-security-(baseline|restricted)-system",
            enforcementAction="warn"
          }
        ) > 0
      for: 10m
      labels:
        severity_level: "5"
        d8_module: admission-policy-engine
        d8_component: gatekeeper
      annotations:
        plk_protocol_version: "1"
        plk_markup_format: markdown
        summary: Workloads in system namespaces do not meet Pod Security Standards Restricted.
        description: |-
          Gatekeeper found Pod Security Standards Restricted violations in namespaces whose names start with
          `d8-` or `kube-`. These checks report warnings in Deckhouse Platform 1.78. Deckhouse Platform 1.79 requires a clean
          audit before upgrading. In `deny` mode, Pods that violate the policy are rejected when created or
          replaced.

          For each affected workload, choose the action that applies:

          1. If the workload belongs to a required external module, update the module to a version that
             includes the necessary SecurityPolicyExceptions.
          2. If the workload belongs to a module that is no longer needed, disable the module.
          3. If this is a user workload, create a SecurityPolicyException in its namespace and reference
             it from the Pod template. See the
             [SecurityPolicyException example]({{ include "helm_lib_module_documentation_uri" (list . "/modules/admission-policy-engine/#security-policy-exceptions") | trim }}).

          To list affected objects and their violations, run this query:

          ```prometheus
          count by (violating_namespace, violating_kind, violating_name, kind, violation_msg) (
            d8_gatekeeper_exporter_constraint_violations{
              source_type="PSS",
              name=~"d8-pod-security-(baseline|restricted)-system",
              violating_name!=""
            }
          )
          ```

          When controller validation is disabled or rules are listed in `controllerValidationExcludedPolicies`,
          the affected rules are checked on existing Pods only. Check Pod templates of scaled-down workloads
          and suspended jobs for those rules before upgrading.

          The audit stores up to 200 detailed violations per constraint. Fix the reported workloads and
          check again after a new audit to see any remaining violations.
