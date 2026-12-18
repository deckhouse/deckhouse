---
title: Security policies
permalink: en/virtualization-platform/documentation/admin/platform-management/security/policies.html
description: "Configuring security policies in Deckhouse Platform using Gatekeeper and Pod Security Standards."
---

Deckhouse Platform lets you manage application security in the cluster using a set of policies
that follow the [Kubernetes Pod Security Standards](https://kubernetes.io/docs/concepts/security/pod-security-standards/) model
and can be extended with Deckhouse Platform's built-in mechanisms.

Deckhouse Platform implements security policies using [Gatekeeper](https://open-policy-agent.github.io/gatekeeper/website/docs/).

## Applying Pod Security Standards

Deckhouse Platform supports three security policy levels:

- `privileged`: An unrestricted policy with the broadest possible permissions.
- `baseline`: A minimally restrictive policy that prevents the most well-known and common privilege escalation techniques.
  Allows the use of a standard (minimally specified) Pod configuration.
- `restricted`: A highly restrictive policy with the strictest requirements for Pods.

### Default policy

The default policy is `baseline`.
It applies to non-system namespaces without the `security.deckhouse.io/pod-policy` label.

{% alert level="warning" %}
In Deckhouse Platform versions prior to v1.78, the `privileged` policy was applied by default in clusters bootstrapped with Deckhouse Platform prior to v1.55
or when the bootstrap version could not be determined.
Starting from Deckhouse Platform v1.78, the default policy is `baseline` regardless of the cluster bootstrap version.

If the [`enforcementAction`](/modules/admission-policy-engine/configuration.html#parameters-podsecuritystandards-enforcementaction) parameter is set to `Deny`,
pods that do not comply with the `baseline` policy are denied when recreated.
Updates of such clusters to Deckhouse Platform v1.78 are blocked until the default policy is set explicitly.

If the `admission-policy-engine` module is disabled, the update is not blocked.
After the module is enabled, the `baseline` policy is applied.

To keep the `privileged` policy, set it explicitly in the [`settings.podSecurityStandards.defaultPolicy`](/modules/admission-policy-engine/configuration.html#parameters-podsecuritystandards-defaultpolicy) parameter.
{% endalert %}

### Assigning a policy

You can assign a policy in the following ways:

- Globally, using the [`settings.podSecurityStandards.defaultPolicy`](/modules/admission-policy-engine/configuration.html#parameters-podsecuritystandards-defaultpolicy) parameter of the `admission-policy-engine` module.
- Per namespace, using the `security.deckhouse.io/pod-policy=<POLICY_NAME>` label.

  Example command to assign the `restricted` policy to all Pods in the `my-namespace` namespace:

  ```shell
  d8 k label ns my-namespace security.deckhouse.io/pod-policy=restricted
  ```

### Enforcement modes

Allowed policy enforcement modes:

- `deny`: Blocks actions from being executed.
- `dryrun`: Does not affect execution and used for debugging.
  Event information can be viewed in the Deckhouse web UI or with `d8 k`.
- `warn`: Works like `dryrun` but also displays a warning with the reason the action would have been denied in `deny` mode.

By default, Pod Security Standards policies in Deckhouse Platform are enforced in `deny` mode.
In this mode, application Pods that do not comply with the policies cannot be run in the cluster.

As with policy assignment, enforcement mode can be set:

- Globally, using the [`settings.podSecurityStandards.enforcementAction`](/modules/admission-policy-engine/configuration.html#parameters-podsecuritystandards-enforcementaction) parameter of the `admission-policy-engine` module.
- Per namespace, using the `security.deckhouse.io/pod-policy-action=<POLICY_ACTION>` label.

  Example command to set the `warn` mode for all Pods in the `my-namespace` namespace:

  ```shell
  d8 k label ns my-namespace security.deckhouse.io/pod-policy-action=warn
  ```

### Policies in system namespaces

Namespaces named `d8-*` and `kube-*` hold the components of the platform itself.
Policies apply to them differently from application namespaces, and that difference is not configurable.
The platform also labels the namespaces it creates with `heritage: deckhouse`. A namespace that carries the label but is named otherwise is left out of policies and mutations written for application namespaces; the Pod Security Standards below follow the names.

Every namespace named `d8-*` or `kube-*` is checked against the `restricted` standard.
The `security.deckhouse.io/pod-policy` label and the [`settings.podSecurityStandards.defaultPolicy`](/modules/admission-policy-engine/configuration.html#parameters-podsecuritystandards-defaultpolicy) parameter do not apply there.
A violation is recorded in the audit and shown in the Deckhouse web UI, and the workload still starts.
The exception is a namespace whose module has hardened it: there the standards are enforced and a violating workload is denied.

These checks cannot be tuned from outside the platform.
The labels that govern them, and the workloads they cover, belong to the module that owns the namespace, and Deckhouse Platform returns both to their declared state the next time it applies the configuration.
A module exempts its own workloads where necessary with a SecurityPolicyException that it ships with the module.

OperationPolicy and SecurityPolicy resources also apply to system namespaces in `warn` mode.
A policy with `enforcementAction: Deny` blocks workloads in application namespaces and only reports violations in a system namespace.
No label of the namespace changes that: a module that hardens its own namespace raises the Pod Security Standards there, which has no effect on a policy written for application workloads.

A denying policy that reaches system namespaces is therefore rendered as two Gatekeeper constraints, both visible in the audit and in the Deckhouse web UI:

- The policy's own name: For application namespaces, with the action the policy asks for.
- `d8-system-default-<policy>`: For system namespaces, in `warn` mode.

For the transition to controller-level validation, a denying policy only warns about pod-creating controllers by default.
It checks them in one more constraint, `d8-controllers-<policy>`, in `warn` mode, and the constraint with the policy's own name checks Pods only.
The `podSecurityStandards.controllerValidationEnforcement: Policy` module parameter, or `spec.controllerValidation.mode: Enforce` of the policy,
checks controllers with the action of the policy in the single constraint instead.

The `d8-system-default-`, `d8-pod-security-` and `d8-controllers-` prefixes are reserved: a policy whose name starts with one of them is rejected on creation.
A policy name is limited to 235 characters for the same reason, so that the derived constraint names stay within the 253-character limit for a Kubernetes object name.

A policy is rendered as a single constraint when the split would change nothing:

- The policy uses the `Warn` or the `Dryrun` action.
- The namespaces the policy selects include no system namespace.
- The policy already excludes every system namespace it selects.
- The namespace list uses a leading glob, such as `*-system`, which cannot be intersected with `d8-*` exactly. The single constraint then keeps the policy's action and excludes system namespaces outright.
- The policy selects system namespaces only, in which case the single constraint keeps the policy's name and warns.

Gatekeeper mutations do not apply in system namespaces, whatever labels the namespace carries.
The platform sets the parameters of its own components, so an `Assign` or a `ModifySet` resource is not allowed to change them there.

### Extending a policy

You can extend the `baseline` and `restricted` policies using Gatekeeper templates
by adding extra checks to the existing ones.

To extend a policy:

1. Create a validation template using `ConstraintTemplate`.
1. Apply the template to the `baseline` or `restricted` policy.

Example template for validating the container registry address:

```yaml
apiVersion: templates.gatekeeper.sh/v1
kind: ConstraintTemplate
metadata:
  name: k8sallowedrepos
spec:
  crd:
    spec:
      names:
        kind: K8sAllowedRepos
      validation:
        openAPIV3Schema:
          type: object
          properties:
            repos:
              type: array
              items:
                type: string
  targets:
    - target: admission.k8s.gatekeeper.sh
      rego: |
        package d8.pod_security_standards.extended

        violation[{"msg": msg}] {
          container := input.review.object.spec.containers[_]
          satisfied := [good | repo = input.parameters.repos[_] ; good = startswith(container.image, repo)]
          not any(satisfied)
          msg := sprintf("container <%v> has an invalid image repo <%v>, allowed repos are %v", [container.name, container.image, input.parameters.repos])
        }

        violation[{"msg": msg}] {
          container := input.review.object.spec.initContainers[_]
          satisfied := [good | repo = input.parameters.repos[_] ; good = startswith(container.image, repo)]
          not any(satisfied)
          msg := sprintf("container <%v> has an invalid image repo <%v>, allowed repos are %v", [container.name, container.image, input.parameters.repos])
        }
```

Example of applying the template to the `restricted` policy:

```yaml
apiVersion: constraints.gatekeeper.sh/v1beta1
kind: K8sAllowedRepos
metadata:
  name: prod-repo
spec:
  match:
    kinds:
      - apiGroups: [""]
        kinds: ["Pod"]
    namespaceSelector:
      matchLabels:
        security.deckhouse.io/pod-policy: restricted
  parameters:
    repos:
      - "mycompany.registry.com"
```

In this example, the image address in the `image` field of all Pods in namespaces
labeled `security.deckhouse.io/pod-policy: restricted` is checked.
If the `image` address of a created Pod does not start with `mycompany.registry.com`, the Pod will not be created.

Helpful resources for creating extended policies:

- [Gatekeeper documentation](https://open-policy-agent.github.io/gatekeeper/website/docs/howto/) contains information
  on templates and policy language.
- [Gatekeeper library](https://github.com/open-policy-agent/gatekeeper-library/tree/master/src/general) contains examples
  of validation templates.

## Operational policies

Deckhouse Platform provides a mechanism for creating operational policies using [OperationPolicy](/modules/admission-policy-engine/cr.html#operationpolicy).
Operational policies define requirements for cluster objects. These include allowed container registries, required resources, probes, and more.

The Deckhouse Platform development team recommends applying the following minimal operational policy:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: OperationPolicy
metadata:
  name: common
spec:
  policies:
    allowedRepos:
      - myrepo.example.com
      - registry.deckhouse.io
    requiredResources:
      limits:
        - memory
      requests:
        - cpu
        - memory
    disallowedImageTags:
      - latest
    requiredProbes:
      - livenessProbe
      - readinessProbe
    maxRevisionHistoryLimit: 3
    imagePullPolicy: Always
    priorityClassNames:
    - production-high
    - production-low
    checkHostNetworkDNSPolicy: true
    checkContainerDuplicates: true
  match:
    namespaceSelector:
      labelSelector:
        matchLabels:
          operation-policy.deckhouse.io/enabled: "true"
```

This policy defines basic operational requirements for cluster objects,
including allowed container registries, required resources and probes, restrictions on using images with the `latest` tag,
allowed priority classes, and other settings that improve application security and stability.

To assign this operational policy, add the `operation-policy.deckhouse.io/enabled=true` label to the target namespace:

```shell
d8 k label ns my-namespace operation-policy.deckhouse.io/enabled=true
```

## Security policies

Using [SecurityPolicy](/modules/admission-policy-engine/cr.html#securitypolicy),
you can create security policies that define container behavior restrictions in the cluster,
such as host network access, privileges, AppArmor usage, and more.

Example security policy:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: SecurityPolicy
metadata:
  name: mypolicy
spec:
  enforcementAction: Deny
  policies:
    allowHostIPC: true
    allowHostNetwork: true
    allowHostPID: false
    allowPrivileged: false
    allowPrivilegeEscalation: false
    allowedFlexVolumes:
    - driver: vmware
    allowedHostPorts:
    - max: 4000
      min: 2000
    allowedProcMount: Unmasked
    allowedAppArmor:
    - unconfined
    allowedUnsafeSysctls:
    - kernel.*
    allowedVolumes:
    - hostPath
    - projected
    fsGroup:
      ranges:
      - max: 200
        min: 100
      rule: MustRunAs
    readOnlyRootFilesystem: true
    requiredDropCapabilities:
    - ALL
    runAsGroup:
      ranges:
      - max: 500
        min: 300
      rule: RunAsAny
    runAsUser:
      ranges:
      - max: 200
        min: 100
      rule: MustRunAs
    seccompProfiles:
      allowedLocalhostFiles:
      - my_profile.json
      allowedProfiles:
      - Localhost
    supplementalGroups:
      ranges:
      - max: 133
        min: 129
      rule: MustRunAs
  match:
    namespaceSelector:
      labelSelector:
        matchLabels:
          enforce: mypolicy
```

To assign this security policy, add the `enforce: "mypolicy"` label to the target namespace.

### Partial policy enforcement

To enforce specific security policies without disabling the entire predefined set, follow these steps:

1. Add the `security.deckhouse.io/pod-policy: privileged` label to the target namespace to disable the built-in policy set.
1. Create a [SecurityPolicy](/modules/admission-policy-engine/cr.html#securitypolicy)
   that matches the `baseline` or `restricted` level.
   In the `policies` section, specify only the security settings you need.
1. Add an extra label to the namespace matching the `namespaceSelector` in the SecurityPolicy.

Example SecurityPolicy configuration for the `baseline` level:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: SecurityPolicy
metadata:
  name: baseline
spec:
  enforcementAction: Deny
  policies:
    allowHostIPC: false
    allowHostNetwork: false
    allowHostPID: false
    allowPrivilegeEscalation: true
    allowPrivileged: false
    allowedAppArmor:
      - runtime/default
      - localhost/*
    allowedCapabilities:
      - AUDIT_WRITE
      - CHOWN
      - DAC_OVERRIDE
      - FOWNER
      - FSETID
      - KILL
      - MKNOD
      - NET_BIND_SERVICE
      - SETFCAP
      - SETGID
      - SETPCAP
      - SETUID
      - SYS_CHROOT
    allowedHostPaths: []
    allowedHostPorts:
      - max: 0
        min: 0
    allowedProcMount: Default
    allowedUnsafeSysctls:
      - kernel.shm_rmid_forced
      - net.ipv4.ip_local_port_range
      - net.ipv4.ip_unprivileged_port_start
      - net.ipv4.tcp_syncookies
      - net.ipv4.ping_group_range
      - net.ipv4.ip_local_reserved_ports
      - net.ipv4.tcp_keepalive_time
      - net.ipv4.tcp_fin_timeout
      - net.ipv4.tcp_keepalive_intvl
      - net.ipv4.tcp_keepalive_probes
    seLinux:
      - type: ""
      - type: container_t
      - type: container_init_t
      - type: container_kvm_t
      - type: container_engine_t
    seccompProfiles:
      allowedProfiles:
        - RuntimeDefault
        - Localhost
        - undefined
        - ''
      allowedLocalhostFiles:
        - '*'
  match:
    namespaceSelector:
      labelSelector:
        matchLabels:
          operation-policy.deckhouse.io/baseline-enabled: "true"
```

Example SecurityPolicy configuration for the `restricted` level:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: SecurityPolicy
metadata:
  name: restricted
spec:
  enforcementAction: Deny
  policies:
    allowHostIPC: false
    allowHostNetwork: false
    allowHostPID: false
    allowPrivilegeEscalation: false
    allowPrivileged: false
    allowedAppArmor:
      - runtime/default
      - localhost/*
    allowedCapabilities:
      - NET_BIND_SERVICE
    allowedHostPaths: []
    allowedHostPorts:
      - max: 0
        min: 0
    allowedProcMount: Default
    allowedUnsafeSysctls:
      - kernel.shm_rmid_forced
      - net.ipv4.ip_local_port_range
      - net.ipv4.ip_unprivileged_port_start
      - net.ipv4.tcp_syncookies
      - net.ipv4.ping_group_range
      - net.ipv4.ip_local_reserved_ports
      - net.ipv4.tcp_keepalive_time
      - net.ipv4.tcp_fin_timeout
      - net.ipv4.tcp_keepalive_intvl
      - net.ipv4.tcp_keepalive_probes
    allowedVolumes:
      - configMap
      - csi
      - downwardAPI
      - emptyDir
      - ephemeral
      - persistentVolumeClaim
      - projected
      - secret
    requiredDropCapabilities:
      - ALL
    runAsUser:
      rule: MustRunAsNonRoot
    seLinux:
      - type: ""
      - type: container_t
      - type: container_init_t
      - type: container_kvm_t
      - type: container_engine_t
    seccompProfiles:
      allowedProfiles:
        - RuntimeDefault
        - Localhost
      allowedLocalhostFiles:
        - '*'
  match:
    namespaceSelector:
      labelSelector:
        matchLabels:
          operation-policy.deckhouse.io/restricted-enabled: "true"
```

## Gatekeeper custom resources

Gatekeeper offers advanced capabilities for modifying Kubernetes resources using mutation policies.
These policies are defined through the following custom resources:

- [AssignMetadata](/modules/admission-policy-engine/gatekeeper-cr.html#assignmetadata): Modifies the `metadata` section of a resource.
- [Assign](/modules/admission-policy-engine/gatekeeper-cr.html#assign): Modifies fields other than `metadata`.
- [ModifySet](/modules/admission-policy-engine/gatekeeper-cr.html#modifyset): Adds or removes values from a list,
  such as container run arguments.
- [AssignImage](/modules/admission-policy-engine/gatekeeper-cr.html#assignimage): Modifies the `image` field of a resource.

For more on modifying Kubernetes resources using mutation policies, refer to the [Gatekeeper documentation](https://open-policy-agent.github.io/gatekeeper/website/docs/mutation/).

## Image signature verification

{% alert level="warning" %}
Available in the following Deckhouse Platform editions: EE, Ultimate.

Cosign versions up to v2 are supported. Versions v3 and above are not supported.
{% endalert %}

Deckhouse Platform supports container image signature verification using [Cosign](https://docs.sigstore.dev/cosign/key_management/signing_with_self-managed_keys/).  
Container image signature verification allows you to ensure their integrity (that the image has not been modified since its creation) and authenticity (that the image was created by a trusted source). You can enable container image signature verification in the cluster using the [policies.verifyImageSignatures](/modules/admission-policy-engine/cr.html#securitypolicy-v1alpha1-spec-policies-verifyimagesignatures) parameter in SecurityPolicy.  

Images are signed by creating a special tag in the container registry that contains the image signature.  
The signature is generated for the digest (hash) of your image.  
If your image is `my-repo/app:latest` with the hash `sha256:abc123EXAMPLE`, the tag `my-repo/app:sha256-abc123EXAMPLE.sig` will appear in the image store.

Therefore, the image signing process consists of calculating and publishing an additional tag to the container registry, without modifying the existing image.  
After signing the image, there is no need to push it to the image store again. You only need to log in to the container registry with write access.

To sign an image with Cosign, do the following:

1. Make sure that Cosign version 2 or lower is used:

   Check the version: `cosign version`.

   ```shell
   cosign version
   ```

1. Generate a key pair (public and private):

   ```shell
   cosign generate-key-pair
   ```

1. Sign the image in the container registry using the generated private key:

   ```shell
   cosign sign --key <KEY> <REGISTRY_IMAGE_PATH>
   ```

   Here:
   - `<REGISTRY_IMAGE_PATH>` is the path to the image that needs to be specified at startup, for example, `registry.private.io/labs/application/image:latest`.

To enable container image signature verification in a Deckhouse Platform cluster:

1. Use the [`policies.verifyImageSignatures`](/modules/admission-policy-engine/cr.html#securitypolicy-v1alpha1-spec-policies-verifyimagesignatures)
   parameter in SecurityPolicy and specify the generated public key.

   Example SecurityPolicy configuration for verifying signatures of container images in `registry.private.ru`, located under `/labs/application/`:

   ```yaml
   apiVersion: deckhouse.io/v1alpha1
   kind: SecurityPolicy
   metadata:
     name: verify-image-test
   spec:
     enforcementAction: Deny
     match:
       namespaceSelector:
         labelSelector:
           matchLabels:
             example-security-policy/enabled: true
     policies:
       allowHostIPC: true
       allowHostNetwork: true
       allowHostPID: false
       allowPrivilegeEscalation: true
       allowPrivileged: false
       allowRbacWildcards: true
       verifyImageSignatures:
         - publicKeys:
             - |-
               -----BEGIN PUBLIC KEY-----
               ...
               -----END PUBLIC KEY-----
           reference: registry.private.io/labs/application/*
   ```

   The label name specified in `match.namespaceSelector.labelSelector.matchLabels` can be any name. The label in the policy selector must match the label on the corresponding namespace.

   For more information, see [Configuring policy selectors](/modules/admission-policy-engine/faq.html#how-to-configure-policy-selectors).

1. Create an [OperationPolicy](/modules/admission-policy-engine/cr.html#operationpolicy) that restricts running pods from third-party registries:

   ```yaml
   apiVersion: deckhouse.io/v1alpha1
   kind: OperationPolicy
   metadata:
     name: test-operation-policy
   spec:
     enforcementAction: Deny
     match:
       namespaceSelector:
         labelSelector:
           matchLabels:
             example-operation-policy/enabled: "true"
     policies:
       allowedRepos:
       - registry.private.io/labs/application/
   ```

   The label name specified in `match.namespaceSelector.labelSelector.matchLabels` can be any name. The label in the policy selector must match the label on the corresponding namespace.

   For more information, see [Configuring policy selectors](/modules/admission-policy-engine/faq.html#how-to-configure-policy-selectors).

1. Add a label to the namespace where signature verification should be enabled (specify your namespace):

   ```shell
   d8 k label ns <NAMESPACE> example-security-policy/enabled=true
   ```

1. Add a label to the namespace where running pods from third-party registries should be restricted (specify your namespace):

   ```shell
   d8 k label ns <NAMESPACE> example-operation-policy/enabled=true
   ```

1. To verify how image signing works, deploy pods in the namespace with signed and unsigned images (specify your namespace):

   ```shell
   d8 k -n <NAMESPACE> run signed-pod --image=<SIGNED_IMAGE>
   d8 k -n <NAMESPACE> run unsigned-pod --image=<UNSIGNED_IMAGE>
   ```

According to this policy, if any container image address matches the `reference` parameter value and the image is unsigned,
or the signature does not match the specified keys, pod creation will be denied.

Example error output when creating a pod with an image that fails signature verification:

```console
[verify-image-signatures] Image signature verification failed: nginx:1.17.2
```

## Using alternative security policy management tools

If you use an alternative solution for security policy management in a Deckhouse Platform cluster
(for example, [Kyverno](https://kyverno.io/docs/introduction/)), configure exceptions for the following namespaces:

- `kube-system`
- all namespaces with the `d8-*` prefix (for example, `d8-system`)

Without these exceptions, policies may block or disrupt system component operations.
