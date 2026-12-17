{{- define "node_driver_registrar_resources" }}
cpu: 12m
memory: 25Mi
{{- end }}

{{- define "node_resources" }}
cpu: 12m
memory: 25Mi
{{- end }}

{{- /* Usage: {{ include "helm_lib_csi_node_manifests" (list . $config) }} */ -}}
{{- /* renders the CSI node DaemonSet with its VerticalPodAutoscaler and SecurityPolicyException */ -}}
{{- /* node-driver-registrar listens on no TCP port. With storage-foundation enabled, which then supplies the registrar image, it gets exec startup and liveness probes that run it with `--mode=kubelet-registration-probe` and `REGISTRATION_PROBE_DRIVER_NAME` set to `$config.driverFQDN`, which must be the name the driver reports; `$config.additionalNodeLivenessProbesCmd` replaces them with an exec liveness probe of its own */ -}}
{{- /* the registrar image of storage-foundation with its registration probe patch fails these probes when the registration socket of the driver is gone from the kubelet plugin registry or does not answer; an earlier storage-foundation image passes them, as the mode has been a no-op upstream since v2.9.0. The common module image gets no probe: upstream will drop the mode in its next major release */ -}}
{{- /* `$config.livenessProbePort` and `$config.startupProbeFailureThreshold` are no longer used: a caller that still sets them renders without error, and no port, `--http-endpoint` or `httpGet` probe is added */ -}}
{{- define "helm_lib_csi_node_manifests" }}
  {{- $context := index . 0 }}

  {{- $config := index . 1 }}
  {{- $fullname := $config.fullname | default "csi-node" }}
  {{- $nodeImage := $config.nodeImage | required "$config.nodeImage is required" }}
  {{- $driverFQDN := $config.driverFQDN | required "$config.driverFQDN is required" }}
  {{- $serviceAccount := $config.serviceAccount | default "" }}
  {{- $additionalNodeVPA := $config.additionalNodeVPA }}
  {{- $additionalNodeEnvs := $config.additionalNodeEnvs }}
  {{- $additionalNodeArgs := $config.additionalNodeArgs }}
  {{- $additionalNodeVolumes := $config.additionalNodeVolumes }}
  {{- $additionalNodeVolumeMounts := $config.additionalNodeVolumeMounts }}
  {{- $additionalNodePorts := $config.additionalNodePorts }}
  {{- $additionalNodeLivenessProbesCmd := $config.additionalNodeLivenessProbesCmd }}
  {{- $registrationProbe := and (not $additionalNodeLivenessProbesCmd) ($context.Values.global.enabledModules | default list | has "storage-foundation") }}
  {{- $additionalNodeSelectorTerms := $config.additionalNodeSelectorTerms }}
  {{- $additionalNodeSelectorTermsOr := $config.additionalNodeSelectorTermsOr }}
  {{- $customNodeSelector := $config.customNodeSelector }}
  {{- $forceCsiNodeAndStaticNodesDepoloy := $config.forceCsiNodeAndStaticNodesDepoloy | default false }}
  {{- $setSysAdminCapability := $config.setSysAdminCapability | default false }}
  {{- $additionalContainers := $config.additionalContainers }}
  {{- $initContainers := $config.initContainers }}
  {{- $additionalPullSecrets := $config.additionalPullSecrets }}
  {{- $csiNodeLifecycle := $config.csiNodeLifecycle | default false }}
  {{- $csiNodeDriverRegistrarLifecycle := $config.csiNodeDriverRegistrarLifecycle | default false }}
  {{- $additionalCsiNodePodAnnotations := $config.additionalCsiNodePodAnnotations | default false }}
  {{- $csiNodeHostNetwork := $config.csiNodeHostNetwork | default "true" }}
  {{- if kindIs "bool" $config.csiNodeHostNetwork }}
    {{- $csiNodeHostNetwork = toString $config.csiNodeHostNetwork }}
  {{- end }}
  {{- $csiNodeHostPID := $config.csiNodeHostPID | default "false" }}
  {{- if kindIs "bool" $config.csiNodeHostPID }}
    {{- $csiNodeHostPID = toString $config.csiNodeHostPID }}
  {{- end }}
  {{- $dnsPolicy := $config.dnsPolicy | default "ClusterFirstWithHostNet" }}
  {{- $securityPolicyExceptionEnabled := $config.securityPolicyExceptionEnabled | default false }}
  {{- $kubernetesSemVer := semver $context.Values.global.discovery.kubernetesVersion }}
  {{- $sfRegistryDockercfg := include "helm_lib_internal_csi_storage_foundation_registry_dockercfg" $context }}
  {{- $sfRegistrySecretName := printf "%s-storage-foundation-registry" $fullname }}
  {{- $driverRegistrarImage := include "helm_lib_csi_image_with_common_fallback" (list $context "csiNodeDriverRegistrar" $kubernetesSemVer) }}
  {{- if $driverRegistrarImage }}
    {{- if or $forceCsiNodeAndStaticNodesDepoloy (include "_helm_lib_cloud_or_hybrid_cluster" $context) }}
      {{- if ($context.Values.global.enabledModules | has "vertical-pod-autoscaler-crd") }}
---
apiVersion: autoscaling.k8s.io/v1
kind: VerticalPodAutoscaler
metadata:
  name: {{ $fullname }}
  namespace: d8-{{ $context.Chart.Name }}
  {{- include "helm_lib_module_labels" (list $context (dict "app" "csi-node")) | nindent 2 }}
spec:
  targetRef:
    apiVersion: "apps/v1"
    kind: DaemonSet
    name: {{ $fullname }}
  updatePolicy:
    updateMode: "InPlaceOrRecreate"
  resourcePolicy:
    containerPolicies:
    {{- if $additionalNodeVPA }}
    {{- $additionalNodeVPA | toYaml | nindent 4 }}
    {{- end }}
    - containerName: "node-driver-registrar"
      minAllowed:
        {{- include "node_driver_registrar_resources" $context | nindent 8 }}
      maxAllowed:
        cpu: 25m
        memory: 64Mi
    {{- /* The node container is the driver itself, so its peak depends on the backend: the
           observed 7-day peaks range from 24Mi/1m for csi-nfs to 84Mi/70m for csi-huawei. */}}
    - containerName: "node"
      minAllowed:
        {{- include "node_resources" $context | nindent 8 }}
      maxAllowed:
        cpu: 100m
        memory: 128Mi
    {{- end }}
{{- if $sfRegistryDockercfg }}
{{- include "helm_lib_internal_csi_storage_foundation_registry_secret" (list $context $sfRegistrySecretName "csi-node" $sfRegistryDockercfg) }}
{{- end }}
---
kind: DaemonSet
apiVersion: apps/v1
metadata:
  name: {{ $fullname }}
  namespace: d8-{{ $context.Chart.Name }}
  {{- include "helm_lib_module_labels" (list $context (dict "app" "csi-node")) | nindent 2 }}
spec:
  updateStrategy:
    type: RollingUpdate
  selector:
    matchLabels:
      app: {{ $fullname }}
  template:
    metadata:
      labels:
        app: {{ $fullname }}
        {{- if and $securityPolicyExceptionEnabled (include "helm_lib_api_version_exists" (list $context "deckhouse.io/v1alpha1/SecurityPolicyException")) }}
        security.deckhouse.io/security-policy-exception: {{ $fullname }}
        {{- end }}
      {{- if or (hasPrefix "cloud-provider-" $context.Chart.Name) ($additionalCsiNodePodAnnotations) }}
      annotations:
      {{- if hasPrefix "cloud-provider-" $context.Chart.Name }}
        cloud-config-checksum: {{ include (print $context.Template.BasePath "/cloud-controller-manager/secret.yaml") $context | sha256sum }}
      {{- end }}
      {{- if $additionalCsiNodePodAnnotations }}
        {{- $additionalCsiNodePodAnnotations | toYaml | nindent 8 }}
      {{- end }}
      {{- end }}
    spec:
      {{- if $customNodeSelector }}
      nodeSelector:
        {{- $customNodeSelector | toYaml | nindent 8 }}
      {{- else }}
      affinity:
        nodeAffinity:
          requiredDuringSchedulingIgnoredDuringExecution:
            nodeSelectorTerms:
            {{- $nodeTypes := list "CloudEphemeral" "CloudPermanent" "CloudStatic" }}
            {{- if $forceCsiNodeAndStaticNodesDepoloy }}
            {{- $nodeTypes = append $nodeTypes "Static" }}
            {{- end }}
            {{- $nodeTypeExpression := dict "operator" "In" "key" "node.deckhouse.io/type" "values" $nodeTypes }}
            {{- range $term := prepend (default (list) $additionalNodeSelectorTermsOr) (default (list) $additionalNodeSelectorTerms) }}
            - matchExpressions:
              {{- prepend (default (list) $term) $nodeTypeExpression | toYaml | nindent 14 }}
            {{- end }}
      {{- end }}
      imagePullSecrets:
      - name: deckhouse-registry
      {{- if $sfRegistryDockercfg }}
      - name: {{ $sfRegistrySecretName }}
      {{- end }}
      {{- if $additionalPullSecrets }}
      {{- $additionalPullSecrets | toYaml | nindent 6 }}
      {{- end }}
      {{- include "helm_lib_priority_class" (tuple $context "system-node-critical") | nindent 6 }}
      {{- include "helm_lib_tolerations" (tuple $context "any-node" "with-no-csi" "with-uninitialized") | nindent 6 }}
      {{- include "helm_lib_module_pod_security_context_run_as_user_root" . | nindent 6 }}
      hostNetwork: {{ $csiNodeHostNetwork }}
      hostPID: {{ $csiNodeHostPID }}
      {{- if eq $csiNodeHostNetwork "true" }}
      dnsPolicy: {{ $dnsPolicy | quote }}
      {{- end }}
      containers:
      - name: node-driver-registrar
        {{- include "helm_lib_module_container_security_context_pss_restricted_flexible" (dict "ro" true "seccompProfile" true "uid" "0" "runAsNonRoot" false) | nindent 8 }}
        image: {{ $driverRegistrarImage | quote }}
        args:
        - "--v={{ include "helm_lib_module_klog_verbosity" $context }}"
        - "--csi-address=$(CSI_ENDPOINT)"
        - "--kubelet-registration-path=$(DRIVER_REG_SOCK_PATH)"
        env:
        - name: CSI_ENDPOINT
          value: "/csi/csi.sock"
        - name: DRIVER_REG_SOCK_PATH
          value: "/var/lib/kubelet/csi-plugins/{{ $driverFQDN }}/csi.sock"
        {{- if $registrationProbe }}
        - name: REGISTRATION_PROBE_DRIVER_NAME
          value: {{ $driverFQDN | quote }}
        {{- end }}
        - name: KUBE_NODE_NAME
          valueFrom:
            fieldRef:
              fieldPath: spec.nodeName
      {{- if $csiNodeDriverRegistrarLifecycle }}
        lifecycle:
          {{- $csiNodeDriverRegistrarLifecycle | toYaml | nindent 10 }}
      {{- end }}
      {{- if $additionalNodeLivenessProbesCmd }}
        livenessProbe:
          initialDelaySeconds: 3
          exec:
            command:
        {{- $additionalNodeLivenessProbesCmd | toYaml | nindent 12 }}
      {{- else if $registrationProbe }}
        {{- $registrationProbeCmd := list "/csi-node-driver-registrar" (printf "--kubelet-registration-path=/var/lib/kubelet/csi-plugins/%s/csi.sock" $driverFQDN) "--mode=kubelet-registration-probe" }}
        startupProbe:
          exec:
            command:
            {{- $registrationProbeCmd | toYaml | nindent 12 }}
          periodSeconds: 10
          timeoutSeconds: 5
          failureThreshold: 30
        livenessProbe:
          exec:
            command:
            {{- $registrationProbeCmd | toYaml | nindent 12 }}
          periodSeconds: 10
          timeoutSeconds: 5
          failureThreshold: 3
      {{- end }}
        volumeMounts:
        - name: plugin-dir
          mountPath: /csi
        - name: registration-dir
          mountPath: /registration
        resources:
          requests:
            {{- include "helm_lib_module_ephemeral_storage_only_logs" 10 | nindent 12 }}
            {{- include "node_driver_registrar_resources" $context | nindent 12 }}
      - name: node
        securityContext:
          allowPrivilegeEscalation: true
          privileged: true
          readOnlyRootFilesystem: true
          seccompProfile:
            type: RuntimeDefault
          capabilities:
            drop:
              - ALL
        {{- if $setSysAdminCapability }}
            add:
            - SYS_ADMIN
        {{- end }}
        image: {{ $nodeImage }}
        args:
      {{- if $additionalNodeArgs }}
        {{- $additionalNodeArgs | toYaml | nindent 8 }}
      {{- end }}
      {{- if $additionalNodeEnvs }}
        env:
        {{- $additionalNodeEnvs | toYaml | nindent 8 }}
      {{- end }}
      {{- if $additionalNodePorts }}
        ports:
        {{- $additionalNodePorts | toYaml | nindent 8 }}
      {{- end }}
      {{- if $csiNodeLifecycle }}
        lifecycle:
          {{- $csiNodeLifecycle | toYaml | nindent 10 }}
      {{- end }}
        volumeMounts:
        - name: kubelet-dir
          mountPath: /var/lib/kubelet
          mountPropagation: "Bidirectional"
        - name: plugin-dir
          mountPath: /csi
        - name: device-dir
          mountPath: /dev
        {{- if $additionalNodeVolumeMounts }}
          {{- $additionalNodeVolumeMounts | toYaml | nindent 8 }}
        {{- end }}
        resources:
          requests:
            {{- include "helm_lib_module_ephemeral_storage_logs_with_extra" 10 | nindent 12 }}
            {{- include "node_resources" $context | nindent 12 }}

      {{- if $additionalContainers }}
        {{- $additionalContainers | toYaml | nindent 6 }}
      {{- end }}

  {{- if $initContainers }}
      initContainers:
    {{- range $initContainer := $initContainers }}
      - resources:
          requests:
            {{- include "helm_lib_module_ephemeral_storage_logs_with_extra" 10 | nindent 12 }}
        {{- $initContainer | toYaml | nindent 8 }}
    {{- end }}
  {{- end }}

      serviceAccount: {{ $serviceAccount | quote }}
      serviceAccountName: {{ $serviceAccount | quote }}
      automountServiceAccountToken: true
      volumes:
      - name: registration-dir
        hostPath:
          path: /var/lib/kubelet/plugins_registry/
          type: Directory
      - name: kubelet-dir
        hostPath:
          path: /var/lib/kubelet
          type: Directory
      - name: plugin-dir
        hostPath:
          path: /var/lib/kubelet/csi-plugins/{{ $driverFQDN }}/
          type: DirectoryOrCreate
      - name: device-dir
        hostPath:
          path: /dev
          type: Directory

      {{- if $additionalNodeVolumes }}
        {{- $additionalNodeVolumes | toYaml | nindent 6 }}
      {{- end }}

{{- if and $securityPolicyExceptionEnabled (include "helm_lib_api_version_exists" (list $context "deckhouse.io/v1alpha1/SecurityPolicyException")) }}
{{- $nodeContainer := dict "name" "node" "securityContext" (dict "allowPrivilegeEscalation" true) "ports" ($additionalNodePorts | default list) }}
{{- $relaxations := include "helm_lib_csi_spe_container_relaxations" (list (concat (list $nodeContainer) ($additionalContainers | default list) ($initContainers | default list)) (eq $csiNodeHostNetwork "true")) | fromYaml }}
{{- $capabilityValues := $relaxations.capabilityValues }}
{{- if $setSysAdminCapability }}
  {{- $capabilityValues = prepend $capabilityValues "SYS_ADMIN" | uniq }}
{{- end }}
---
apiVersion: deckhouse.io/v1alpha1
kind: SecurityPolicyException
metadata:
  name: {{ $fullname }}
  namespace: d8-{{ $context.Chart.Name }}
  {{- include "helm_lib_module_labels" (list $context (dict "app" "csi-node")) | nindent 2 }}
spec:
  securityContext:
    privileged:
      allowedValue: true
      metadata:
        description: |
          Allow privileged mode for CSI Node Driver.
          The CSI Node Driver requires privileged access to perform critical storage operations such as mounting/unmounting volumes, formatting block devices, and interacting directly with the host kernel for disk management.
    runAsNonRoot:
      allowedValue: false
      metadata:
        description: |
          Allow running as root for CSI Node Driver.
          The CSI Node Driver requires root access to perform privileged storage operations on the host, including device management and filesystem mounting.
    allowPrivilegeEscalation:
      allowedValue: true
      metadata:
        description: |
          Allow privilege escalation for CSI Node Driver.
          The node plugin may need to escalate privileges during mount, unmount, and device operations that rely on setuid helpers or additional capabilities beyond the container's initial security context.
    runAsUser:
      allowedValues:
        - 0
      metadata:
        description: |
          Allow running as root user (UID 0) for CSI Node Driver.
          The CSI Node Driver and node-driver-registrar require root privileges to perform storage operations, interact with host devices, and manage volume mounts.
  {{- if $capabilityValues }}
    capabilities:
      allowedValues:
        add:
          {{- $capabilityValues | toYaml | nindent 10 }}
      metadata:
        description: |
        {{- if $setSysAdminCapability }}
          Allow SYS_ADMIN capability for CSI Node Driver.
          The CSI Node Driver requires SYS_ADMIN capability to perform privileged filesystem operations such as mounting, unmounting, and managing block devices on the host.
        {{- end }}
        {{- if $relaxations.capabilities }}
          Allow the capabilities added by the {{ $relaxations.capabilities | join ", " }} container(s) of the CSI Node: {{ $relaxations.capabilityValues | join ", " }}.
        {{- end }}
  {{- end }}
  {{- if $relaxations.seLinux }}
    {{- include "helm_lib_csi_spe_selinux_options" (list $relaxations "CSI Node") | trim | nindent 4 }}
  {{- end }}

  {{- if or (eq $csiNodeHostNetwork "true") (ne $csiNodeHostPID "false") }}
  network:
  {{- if eq $csiNodeHostNetwork "true" }}
    hostNetwork:
      allowedValue: true
      metadata:
        description: |
          Allow host network access for CSI Node Driver.
          The CSI Node Driver requires host network access to communicate with the CSI Controller, coordinate volume attachment operations, and synchronize storage metadata across the cluster.
    {{- if $relaxations.hostPorts }}
    {{- include "helm_lib_csi_spe_host_ports" (list $relaxations.hostPorts "CSI Node") | trim | nindent 4 }}
    {{- end }}
  {{- end }}
  {{- if ne $csiNodeHostPID "false" }}
    hostPID:
      allowedValue: true
      metadata:
        description: |
          Allow host PID namespace access for CSI Node Driver.
          The CSI Node Driver requires host PID namespace access to interact with host processes for storage operations such as detecting mount points and managing device attachments.
  {{- end }}
  {{- end }}

  volumes:
    types:
      allowedValues:
        - hostPath
      metadata:
        description: |
          Allow hostPath volume type for CSI Node.
          The CSI Node Driver requires hostPath volumes to access host filesystem paths for proper operation, including communication with the container runtime and access to block devices.
    hostPath:
      allowedValues:
        - path: /var/lib/kubelet/plugins_registry/
          readOnly: false
          metadata:
            description: |
              Allow access to the CSI plugin registry directory.
              CSI Node Driver registers itself in this directory to enable dynamic discovery and communication with the kubelet.
        - path: /var/lib/kubelet
          readOnly: false
          metadata:
            description: |
              Allow access to the kubelet root directory.
              Required for CSI Node Driver to manage volume mounts and access kubelet data structures.
        - path: /var/lib/kubelet/csi-plugins/{{ $driverFQDN }}/
          readOnly: false
          metadata:
            description: |
              Allow access to the CSI plugin directory.
              This directory contains the CSI driver socket and persistent data required for volume attachment and mounting operations.
        - path: /dev
          readOnly: false
          metadata:
            description: |
              Allow access to host device directory.
              CSI Node Driver requires access to /dev to manage block devices and perform disk operations for persistent volumes.
    {{- if $additionalNodeVolumes }}
      {{- range $volume := $additionalNodeVolumes }}
        {{- if $volume.hostPath }}
          {{- $readOnly := false }}
          {{- range $volumeMount := $additionalNodeVolumeMounts }}
            {{- if eq $volumeMount.name $volume.name }}
              {{- $readOnly = (default false $volumeMount.readOnly) }}
            {{- end }}
          {{- end }}
        - path: {{ $volume.hostPath.path }}
          readOnly: {{ $readOnly }}
          metadata:
            description: |
              Allow access to additional hostPath volume at {{ $volume.hostPath.path }}.
              This additional hostPath volume is required by the CSI Node Driver for extended storage operations specific to the cloud provider implementation.
        {{- end }}
      {{- end }}
    {{- end }}
{{- end }}
{{- end }}
{{- end }}
{{- end }}
