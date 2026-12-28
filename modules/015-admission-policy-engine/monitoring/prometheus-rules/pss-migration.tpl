- name: admission-policy-engine.pss-migration
  rules:
    - alert: D8SystemNamespaceRestrictedMigrationDev
      expr: |
        max(d8_gatekeeper_exporter_constraint_information{
          name=~"d8-pod-security-(baseline|restricted)-system", enforcementAction=~"warn|deny"
        }) > 0
        and on () (max(deckhouse_build_info{version="dev"}) == 1)
      for: 10m
      labels:
        severity_level: "5"
        d8_module: admission-policy-engine
        d8_component: gatekeeper
      annotations:
        plk_protocol_version: "1"
        plk_markup_format: markdown
        summary: System namespaces have Pod Security Standards Restricted violations.
        description: |-
          Review Pod Security Standards violations in this development build before releasing the affected modules.
          Query `d8_gatekeeper_exporter_constraint_violations{name=~"d8-pod-security-(baseline|restricted)-system",violating_name!=""}`.
    - alert: D8SystemNamespaceRestrictedModuleUpdateRequired
      expr: |
        count(
          max by (module) (
            d8_gatekeeper_exporter_system_pss_violation_owner{owner_type="module",module_origin="external",module!="okmeter"}
          ) > 0
        ) > 0
        unless on () (max(deckhouse_build_info{version="dev"}) == 1)
      for: 10m
      labels:
        severity_level: "5"
        d8_module: admission-policy-engine
        d8_component: gatekeeper
      annotations:
        plk_protocol_version: "1"
        plk_markup_format: markdown
        summary: Update external modules with Restricted policy violations in system namespaces.
        description: |-
          External modules with Pod Security Standards Restricted violations in system namespaces: **{{`{{ $value }}`}}**.
          Update each affected module to the latest version available on your update channel.
          In deny mode, Gatekeeper rejects new or replacement Pods that violate these policies.

          List affected modules and objects:
          ```prometheus
          d8_gatekeeper_exporter_system_pss_violation_owner{owner_type="module",module_origin="external",module!="okmeter"} > 0
          ```

          If a violation persists after updating, find the policy and violation text in `d8_gatekeeper_exporter_constraint_violations` using the `violating_namespace`, `violating_kind`, and `violating_name` label values from the previous query.
    - alert: D8SystemNamespaceRestrictedEOLModuleActionRequired
      expr: |
        max by (module) (
          d8_gatekeeper_exporter_system_pss_violation_owner{owner_type="module",module="okmeter"}
        ) > 0
        unless on () (max(deckhouse_build_info{version="dev"}) == 1)
      for: 10m
      labels:
        severity_level: "5"
        d8_module: admission-policy-engine
        d8_component: gatekeeper
      annotations:
        plk_protocol_version: "1"
        plk_markup_format: markdown
        summary: Address Pod Security Standards Restricted violations in the end-of-life okmeter module.
        description: |-
          The `okmeter` module has reached end of life (EOL) and will receive no updates. It manages workloads that violate Pod Security Standards Restricted in a system namespace.
          In deny mode, Gatekeeper rejects new or replacement Pods that violate these policies.

          Disable the module or create a SecurityPolicyException in the workload namespace and reference it from the Pod template. See the [SecurityPolicyException example]({{ include "helm_lib_module_documentation_uri" (list . "/modules/admission-policy-engine/#security-policy-exceptions") | trim }}).

          List affected objects with `d8_gatekeeper_exporter_system_pss_violation_owner{owner_type="module",module="okmeter"}`.
    - alert: D8SystemNamespaceRestrictedWorkloadMigrationRequired
      expr: |
        count(
          max by (violating_namespace, violating_kind, violating_name) (
            d8_gatekeeper_exporter_system_pss_violation_owner{owner_type="workload",covered_by_controller!="true"}
          ) > 0
        ) > 0
        unless on () (max(deckhouse_build_info{version="dev"}) == 1)
      for: 10m
      labels:
        severity_level: "5"
        d8_module: admission-policy-engine
        d8_component: gatekeeper
      annotations:
        plk_protocol_version: "1"
        plk_markup_format: markdown
        summary: Workloads in system namespaces violate the Restricted Pod Security Standard.
        description: |-
          Workloads with Pod Security Standards Restricted violations: **{{`{{ $value }}`}}**.
          List affected objects and inspect the `violation_msg` label:
          ```prometheus
          d8_gatekeeper_exporter_constraint_violations{
            name=~"d8-pod-security-(baseline|restricted)-system",
            source_type="PSS", violation_enforcement=~"warn|deny", violating_name!=""
          }
          and on (violating_namespace, violating_kind, violating_name)
          d8_gatekeeper_exporter_system_pss_violation_owner{owner_type="workload",covered_by_controller!="true"} > 0
          ```

          Make the workload comply with Pod Security Standards Restricted. For a required exception, create a SecurityPolicyException in the workload namespace and reference it from the Pod template. See the [SecurityPolicyException example]({{ include "helm_lib_module_documentation_uri" (list . "/modules/admission-policy-engine/#security-policy-exceptions") | trim }}).
          In `deny` mode, Gatekeeper rejects requests to create pods that violate these policies. This also applies when a controller replaces a pod.

          If `podSecurityStandards.controllerValidation` is `false`, Gatekeeper applies these rules to pods only, including during admission. This also applies to individual rules listed in `podSecurityStandards.controllerValidationExcludedPolicies`. Check the pod templates of scaled-down workloads and suspended jobs for violations before scaling up workloads or resuming jobs.
    - alert: D8SystemNamespaceRestrictedMigrationNeedsInvestigation
      expr: |
        (
          max(
            d8_gatekeeper_exporter_constraint_violations_truncated{
              name=~"d8-pod-security-(baseline|restricted)-system", source_type="PSS"
            }
            and on (kind, name)
            d8_gatekeeper_exporter_constraint_information{enforcementAction=~"warn|deny"}
          ) > 0
          or
          max(
            d8_gatekeeper_exporter_constraint_violations{
              name=~"d8-pod-security-(baseline|restricted)-system",
              source_type="PSS", violation_enforcement=~"warn|deny", violating_name!=""
            }
            unless on (violating_namespace, violating_kind, violating_name) (
              d8_gatekeeper_exporter_system_pss_violation_owner{owner_type="workload"}
              or
              d8_gatekeeper_exporter_system_pss_violation_owner{owner_type="module",module_origin="external"}
              or
              d8_gatekeeper_exporter_system_pss_violation_owner{owner_type="module",module="okmeter"}
            )
          ) > 0
        )
        unless on () (max(deckhouse_build_info{version="dev"}) == 1)
      for: 10m
      labels:
        severity_level: "5"
        d8_module: admission-policy-engine
        d8_component: gatekeeper
      annotations:
        plk_protocol_version: "1"
        plk_markup_format: markdown
        summary: Investigate remaining system namespace Pod Security Standards Restricted violations.
        description: |-
          Check system namespace Pod Security Standards violations that are not covered by the module update, EOL module, or workload alerts.
          In deny mode, Gatekeeper rejects new or replacement Pods that violate these policies.

          For violations in a built-in module, contact Deckhouse support. List the affected objects:
          ```prometheus
          d8_gatekeeper_exporter_system_pss_violation_owner{owner_type="module",module_origin="embedded",module!="okmeter"} > 0
          ```

          Check objects with an unknown owner or module source:
          ```prometheus
          d8_gatekeeper_exporter_system_pss_violation_owner{owner_type="unknown"}
          or
          d8_gatekeeper_exporter_system_pss_violation_owner{owner_type="module",module_origin="",module!="okmeter"}
          ```

          Find violations with no ownership metric:
          ```prometheus
          d8_gatekeeper_exporter_constraint_violations{
            name=~"d8-pod-security-(baseline|restricted)-system",
            source_type="PSS", violation_enforcement=~"warn|deny", violating_name!=""
          }
          unless on (violating_namespace, violating_kind, violating_name)
          d8_gatekeeper_exporter_system_pss_violation_owner
          ```

          Find constraints with truncated audit results. Gatekeeper records up to 200 detailed violations per constraint. Fix the reported violations and check the next audit:
          ```prometheus
          d8_gatekeeper_exporter_constraint_violations_truncated{
            name=~"d8-pod-security-(baseline|restricted)-system", source_type="PSS"
          } > 0
          and on (kind, name)
          d8_gatekeeper_exporter_constraint_information{enforcementAction=~"warn|deny"}
          ```
