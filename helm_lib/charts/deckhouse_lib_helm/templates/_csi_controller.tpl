{{- /* Usage: {{ include "helm_lib_csi_image_with_common_fallback" (list . "<raw-container-name>" "<semver>") }} */ -}}
{{- /* returns image name from storage foundation module if enabled, otherwise from common module */ -}}
{{- define "helm_lib_csi_image_with_common_fallback" }}
  {{- $context := index . 0 }} {{- /* Template context with .Values, .Chart, etc */ -}}
  {{- $rawContainerName := index . 1 | trimAll "\"" }} {{- /* Container raw name */ -}}
  {{- $kubernetesSemVer := index . 2 }} {{- /* Kubernetes semantic version */ -}}
  {{- $imageDigest := "" }}
  {{- $registryBase := $context.Values.global.modulesImages.registry.base }}
  {{- /* Try to get from storage foundation module if enabled */}}
  {{- if $context.Values.global.enabledModules | has "storage-foundation" }}
    {{- $sfRegistryHost := dig "registry" "base" "" (default dict $context.Values.storageFoundation) }}
    {{- if $sfRegistryHost }}
    {{- $registryBase = join "/" (list $sfRegistryHost "modules" "storage-foundation" ) }}
    {{- else }}
    {{- $sfSourceRepo := (include "helm_lib_internal_csi_storage_foundation_source" $context | fromJson).repo | default "" }}
    {{- if $sfSourceRepo }}
    {{- $registryBase = join "/" (list $sfSourceRepo "storage-foundation" ) }}
    {{- else }}
    {{- $registryBase = join "/" (list $registryBase "modules" "storage-foundation" ) }}
    {{- end }}
    {{- end }}
    {{- $storageFoundationDigests := index $context.Values.global.modulesImages.digests "storageFoundation" | default dict }}
    {{- $currentMinor := int $kubernetesSemVer.Minor }}
    {{- $kubernetesMajor := int $kubernetesSemVer.Major }}
    {{- /* Iterate from currentMinor down to 0: use offset from 0 to currentMinor, then calculate minorVersion = currentMinor - offset */}}
    {{- range $offset := until (int (add $currentMinor 1)) }}
      {{- if not $imageDigest }}
        {{- $minorVersion := int (sub $currentMinor $offset) }}
        {{- $containerName := join "" (list $rawContainerName "ForK8SGE" $kubernetesMajor $minorVersion) }}
        {{- $digest := index $storageFoundationDigests $containerName | default "" }}
        {{- if $digest }}
          {{- $imageDigest = $digest }}
        {{- end }}
      {{- end }}
    {{- end }}
    {{- /* Fallback to base container name if no versioned image found (when minor reached 0) */}}
    {{- if not $imageDigest }}
      {{- $imageDigest = index $storageFoundationDigests $rawContainerName | default "" }}
    {{- end }}
  {{- /* Fallback to common module if storage foundation module is not enabled */}}
  {{- else }}
    {{- $containerName := join "" (list $rawContainerName $kubernetesSemVer.Major $kubernetesSemVer.Minor) }}
    {{- $imageDigest = index $context.Values.global.modulesImages.digests "common" $containerName | default "" }}
  {{- end }}
  {{- if $imageDigest }}
    {{- printf "%s@%s" $registryBase $imageDigest }}
  {{- end }}
{{- end }}

{{- /* Resolve the registry of the ModuleSource storage-foundation was downloaded from. */ -}}
{{- /* Returns JSON with the repository (no trailing slash) and the dockerCfg of the ModuleSource, an empty object when the cluster cannot be read or the module has no downloaded source. */ -}}
{{- define "helm_lib_internal_csi_storage_foundation_source" }}
  {{- $result := dict }}
  {{- $module := lookup "deckhouse.io/v1alpha1" "Module" "" "storage-foundation" | default dict }}
  {{- $sourceName := dig "properties" "source" "" $module }}
  {{- if and $sourceName (ne $sourceName "Embedded") }}
    {{- $source := lookup "deckhouse.io/v1alpha1" "ModuleSource" "" $sourceName | default dict }}
    {{- $repo := dig "spec" "registry" "repo" "" $source | trimSuffix "/" }}
    {{- if $repo }}
      {{- $_ := set $result "repo" $repo }}
      {{- $_ := set $result "dockerCfg" (dig "spec" "registry" "dockerCfg" "" $source) }}
    {{- end }}
  {{- end }}
  {{- $result | toJson }}
{{- end }}

{{- /* Resolve the credentials the CSI pods need for the storage-foundation images on top of deckhouse-registry. */ -}}
{{- /* Returns the dockerCfg of the storage-foundation ModuleSource when its repository is not the platform one and the dockerCfg holds auths, empty otherwise. */ -}}
{{- define "helm_lib_internal_csi_storage_foundation_registry_dockercfg" }}
  {{- $context := . }}
  {{- if and ($context.Values.global.enabledModules | has "storage-foundation") (not (dig "registry" "base" "" (default dict $context.Values.storageFoundation))) }}
    {{- $source := include "helm_lib_internal_csi_storage_foundation_source" $context | fromJson }}
    {{- $repo := $source.repo | default "" }}
    {{- $dockercfg := $source.dockerCfg | default "" }}
    {{- $platformRepo := printf "%s/modules" ($context.Values.global.modulesImages.registry.base | trimSuffix "/") }}
    {{- if and $repo $dockercfg (ne $repo $platformRepo) }}
      {{- if ($dockercfg | b64dec | fromJson).auths }}
        {{- $dockercfg }}
      {{- end }}
    {{- end }}
  {{- end }}
{{- end }}

{{- /* Render the pull secret with the credentials of the storage-foundation ModuleSource. */ -}}
{{- define "helm_lib_internal_csi_storage_foundation_registry_secret" }}
  {{- $context := index . 0 }} {{- /* Template context with .Values, .Chart, etc */ -}}
  {{- $name := index . 1 }} {{- /* Secret name */ -}}
  {{- $app := index . 2 }} {{- /* Value of the app label */ -}}
  {{- $dockercfg := index . 3 }} {{- /* Base64-encoded docker config */}}
---
apiVersion: v1
kind: Secret
metadata:
  name: {{ $name }}
  namespace: d8-{{ $context.Chart.Name }}
  {{- include "helm_lib_module_labels" (list $context (dict "app" $app)) | nindent 2 }}
type: kubernetes.io/dockerconfigjson
data:
  .dockerconfigjson: {{ $dockercfg | quote }}
{{- end }}


{{- define "attacher_resources" }}
cpu: 10m
memory: 25Mi
{{- end }}

{{- define "provisioner_resources" }}
cpu: 10m
memory: 25Mi
{{- end }}

{{- define "resizer_resources" }}
cpu: 10m
memory: 25Mi
{{- end }}

{{- define "syncer_resources" }}
cpu: 10m
memory: 25Mi
{{- end }}

{{- define "snapshotter_resources" }}
cpu: 10m
memory: 25Mi
{{- end }}

{{- define "livenessprobe_resources" }}
cpu: 10m
memory: 25Mi
{{- end }}

{{- define "controller_resources" }}
cpu: 10m
memory: 50Mi
{{- end }}

{{- /* Usage: {{ include "helm_lib_csi_controller_manifests" (list . $config) }} */ -}}
{{- define "helm_lib_csi_controller_manifests" }}
  {{- $context := index . 0 }}

  {{- $config := index . 1 }}
  {{- $fullname := $config.fullname | default "csi-controller" }}
  {{- $snapshotterEnabled := dig "snapshotterEnabled" true $config }}
  {{- $snapshotterSnapshotNamePrefix := dig "snapshotterSnapshotNamePrefix" false $config }}
  {{- $resizerEnabled := dig "resizerEnabled" true $config }}
  {{- $resizerHandleVolumeInUseError := dig "resizerHandleVolumeInUseError" true $config }}
  {{- $attacherEnabled := dig "attacherEnabled" true $config }}
  {{- $syncerEnabled := dig "syncerEnabled" false $config }}
  {{- $topologyEnabled := dig "topologyEnabled" true $config }}
  {{- $capacityEnabled := dig "capacityEnabled" true $config }}
  {{- $runAsRootUser := dig "runAsRootUser" false $config }}
  {{- $extraCreateMetadataEnabled := dig "extraCreateMetadataEnabled" false $config }}
  {{- $controllerImage := $config.controllerImage | required "$config.controllerImage is required" }}
  {{- $provisionerTimeout := $config.provisionerTimeout | default "600s" }}
  {{- $attacherTimeout := $config.attacherTimeout | default "600s" }}
  {{- $resizerTimeout := $config.resizerTimeout | default "600s" }}
  {{- $snapshotterTimeout := $config.snapshotterTimeout | default "600s" }}
  {{- $provisionerWorkers := $config.provisionerWorkers | default "10" }}
  {{- $volumeNamePrefix := $config.volumeNamePrefix }}
  {{- $volumeNameUUIDLength := $config.volumeNameUUIDLength }}
  {{- $attacherWorkers := $config.attacherWorkers | default "10" }}
  {{- $resizerWorkers := $config.resizerWorkers | default "10" }}
  {{- $snapshotterWorkers := $config.snapshotterWorkers | default "10" }}
  {{- $csiControllerHaMode := $config.csiControllerHaMode | default false }}
  {{- $additionalCsiControllerPodAnnotations := $config.additionalCsiControllerPodAnnotations | default false }}
  {{- $additionalControllerEnvs := $config.additionalControllerEnvs }}
  {{- $additionalSyncerEnvs := $config.additionalSyncerEnvs }}
  {{- $additionalControllerArgs := $config.additionalControllerArgs }}
  {{- $additionalControllerVolumes := $config.additionalControllerVolumes }}
  {{- $additionalControllerVolumeMounts := $config.additionalControllerVolumeMounts }}
  {{- $additionalControllerVPA := $config.additionalControllerVPA }}
  {{- $additionalControllerPorts := $config.additionalControllerPorts }}
  {{- $additionalContainers := $config.additionalContainers }}
  {{- $csiControllerHostNetwork := $config.csiControllerHostNetwork | default "true" }}
  {{- if kindIs "bool" $config.csiControllerHostNetwork }}
    {{- $csiControllerHostNetwork = toString $config.csiControllerHostNetwork }}
  {{- end }}
  {{- $csiControllerHostPID := $config.csiControllerHostPID | default "false" }}
  {{- if kindIs "bool" $config.csiControllerHostPID }}
    {{- $csiControllerHostPID = toString $config.csiControllerHostPID }}
  {{- end }}
  {{- $livenessProbePort := $config.livenessProbePort | default 9808 }}
  {{- $livenessProbeTimeoutSeconds := $config.livenessProbeTimeoutSeconds | default 5 }}
  {{- $livenessProbeInitialDelaySeconds := $config.livenessProbeInitialDelaySeconds | default 5 }}
  {{- $initContainers := $config.initContainers }}
  {{- $customNodeSelector := $config.customNodeSelector }}
  {{- $additionalPullSecrets := $config.additionalPullSecrets }}
  {{- $forceCsiControllerPrivilegedContainer := $config.forceCsiControllerPrivilegedContainer | default false }}
  {{- $dnsPolicy := $config.dnsPolicy | default "ClusterFirstWithHostNet" }}
  {{- $securityPolicyExceptionEnabled := $config.securityPolicyExceptionEnabled | default false }}

  {{- $kubernetesSemVer := semver $context.Values.global.discovery.kubernetesVersion }}
  {{- $sfRegistryDockercfg := include "helm_lib_internal_csi_storage_foundation_registry_dockercfg" $context }}
  {{- $sfRegistrySecretName := printf "%s-storage-foundation-registry" $fullname }}

  {{- $provisionerImage := include "helm_lib_csi_image_with_common_fallback" (list $context "csiExternalProvisioner" $kubernetesSemVer) }}

  {{- $attacherImage := include "helm_lib_csi_image_with_common_fallback" (list $context "csiExternalAttacher" $kubernetesSemVer) }}

  {{- $resizerImage := include "helm_lib_csi_image_with_common_fallback" (list $context "csiExternalResizer" $kubernetesSemVer) }}

  {{- $syncerImage := dig "syncerImage" "" $config }}

  {{- $snapshotterImage := include "helm_lib_csi_image_with_common_fallback" (list $context "csiExternalSnapshotter" $kubernetesSemVer) }}

  {{- $livenessprobeImage := include "helm_lib_csi_image_with_common_fallback" (list $context "csiLivenessprobe" $kubernetesSemVer) }}

  {{- if $provisionerImage }}
    {{- if ($context.Values.global.enabledModules | has "vertical-pod-autoscaler-crd") }}
---
apiVersion: autoscaling.k8s.io/v1
kind: VerticalPodAutoscaler
metadata:
  name: {{ $fullname }}
  namespace: d8-{{ $context.Chart.Name }}
  {{- include "helm_lib_module_labels" (list $context (dict "app" "csi-controller")) | nindent 2 }}
spec:
  targetRef:
    apiVersion: "apps/v1"
    kind: Deployment
    name: {{ $fullname }}
  updatePolicy:
    updateMode: "InPlaceOrRecreate"
  resourcePolicy:
    {{- /* The recommender runs with --round-memory-bytes=67108864, so it never emits a memory
           recommendation below 64Mi and always rounds up to a multiple of it. A maxAllowed.memory
           that is not a multiple of 64Mi wastes the remainder; one below 64Mi caps every
           recommendation unconditionally. It also splits --pod-recommendation-min-cpu-millicores=25
           evenly across the containers of a pod, so a maxAllowed.cpu below 25m is always binding
           for a single-container pod. Ceilings here are multiples of 64Mi covering the observed
           7-day peaks with headroom; raising them reserves nothing, since container requests come
           from minAllowed. */}}
    containerPolicies:
    - containerName: "provisioner"
      minAllowed:
        {{- include "provisioner_resources" $context | nindent 8 }}
      maxAllowed:
        cpu: 50m
        memory: 128Mi
    {{- if $attacherEnabled }}
    - containerName: "attacher"
      minAllowed:
        {{- include "attacher_resources" $context | nindent 8 }}
      maxAllowed:
        cpu: 50m
        memory: 128Mi
    {{- end }}
    {{- if $resizerEnabled }}
    - containerName: "resizer"
      minAllowed:
        {{- include "resizer_resources" $context | nindent 8 }}
      maxAllowed:
        cpu: 50m
        memory: 128Mi
    {{- end }}
    {{- if and $syncerEnabled $syncerImage }}
    - containerName: "syncer"
      minAllowed:
        {{- include "syncer_resources" $context | nindent 8 }}
      maxAllowed:
        cpu: 50m
        memory: 128Mi
    {{- end }}
    {{- if $snapshotterEnabled }}
    - containerName: "snapshotter"
      minAllowed:
        {{- include "snapshotter_resources" $context | nindent 8 }}
      maxAllowed:
        cpu: 50m
        memory: 128Mi
    {{- end }}
    - containerName: "livenessprobe"
      minAllowed:
        {{- include "livenessprobe_resources" $context | nindent 8 }}
      maxAllowed:
        cpu: 25m
        memory: 64Mi
    - containerName: "controller"
      minAllowed:
        {{- include "controller_resources" $context | nindent 8 }}
      maxAllowed:
        cpu: 100m
        memory: 256Mi
    {{- if $additionalControllerVPA }}
    {{- $additionalControllerVPA | toYaml | nindent 4 }}
    {{- end }}
    {{- end }}
---
apiVersion: policy/v1
kind: PodDisruptionBudget
metadata:
  name: {{ $fullname }}
  namespace: d8-{{ $context.Chart.Name }}
  {{- include "helm_lib_module_labels" (list $context (dict "app" "csi-controller"))  | nindent 2 }}
spec:
  maxUnavailable: 1
  selector:
    matchLabels:
      app: {{ $fullname }}
{{- if $sfRegistryDockercfg }}
{{- include "helm_lib_internal_csi_storage_foundation_registry_secret" (list $context $sfRegistrySecretName "csi-controller" $sfRegistryDockercfg) }}
{{- end }}
---
kind: Deployment
apiVersion: apps/v1
metadata:
  name: {{ $fullname }}
  namespace: d8-{{ $context.Chart.Name }}
  {{- include "helm_lib_module_labels" (list $context (dict "app" "csi-controller")) | nindent 2 }}

spec:
  {{- if $csiControllerHaMode }}
  {{- include "helm_lib_module_controller_on_master_strategy_and_replicas_for_ha" $context | nindent 2 }}
  {{- else }}
  replicas: 1
  strategy:
    type: Recreate
  {{- end }}
  revisionHistoryLimit: 2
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
      {{- if or (hasPrefix "cloud-provider-" $context.Chart.Name) ($additionalCsiControllerPodAnnotations) }}
      annotations:
      {{- if hasPrefix "cloud-provider-" $context.Chart.Name }}
        cloud-config-checksum: {{ include (print $context.Template.BasePath "/cloud-controller-manager/secret.yaml") $context | sha256sum }}
      {{- end }}
      {{- if $additionalCsiControllerPodAnnotations }}
        {{- $additionalCsiControllerPodAnnotations | toYaml | nindent 8 }}
      {{- end }}
      {{- end }}
    spec:
      {{- if $csiControllerHaMode }}
      {{- include "helm_lib_pod_anti_affinity_for_ha" (list $context (dict "app" $fullname)) | nindent 6 }}
      {{- end }}
      hostNetwork: {{ $csiControllerHostNetwork }}
      hostPID: {{ $csiControllerHostPID }}
      {{- if eq $csiControllerHostNetwork "true" }}
      dnsPolicy: {{ $dnsPolicy | quote }}
      {{- end }}
      imagePullSecrets:
      - name: deckhouse-registry
      {{- if $sfRegistryDockercfg }}
      - name: {{ $sfRegistrySecretName }}
      {{- end }}
      {{- if $additionalPullSecrets }}
      {{- $additionalPullSecrets | toYaml | nindent 6 }}
      {{- end }}
      {{- include "helm_lib_priority_class" (tuple $context "system-cluster-critical") | nindent 6 }}
      {{- if $customNodeSelector }}
      nodeSelector:
        {{- $customNodeSelector | toYaml | nindent 8 }}
      {{- else }}
      {{- include "helm_lib_node_selector" (tuple $context "master") | nindent 6 }}
      {{- end }}
      {{- include "helm_lib_tolerations" (tuple $context "any-node" "with-uninitialized") | nindent 6 }}
      {{- if $runAsRootUser }}
      {{- include "helm_lib_module_pod_security_context_run_as_user_root" . | nindent 6 }}
      {{- else }}
      {{- include "helm_lib_module_pod_security_context_run_as_user_deckhouse" . | nindent 6 }}
      {{- end }}
      serviceAccountName: csi
      automountServiceAccountToken: true
      containers:
      - name: provisioner
        {{- include "helm_lib_module_container_security_context_pss_restricted_flexible" (dict "ro" true "seccompProfile" true) | nindent 8 }}
        image: {{ $provisionerImage | quote }}
        args:
        - "--timeout={{ $provisionerTimeout }}"
        - "--v={{ include "helm_lib_module_klog_verbosity" $context }}"
        - "--csi-address=$(ADDRESS)"
  {{- if $volumeNamePrefix }}
        - "--volume-name-prefix={{ $volumeNamePrefix }}"
  {{- end }}
  {{- if $volumeNameUUIDLength }}
        - "--volume-name-uuid-length={{ $volumeNameUUIDLength }}"
  {{- end }}
  {{- if $topologyEnabled }}
        - "--feature-gates=Topology=true"
        - "--strict-topology"
  {{- else }}
        - "--feature-gates=Topology=false"
  {{- end }}
        - "--default-fstype=ext4"
        - "--leader-election=true"
        - "--leader-election-namespace=$(NAMESPACE)"
        - "--leader-election-lease-duration=30s"
        - "--leader-election-renew-deadline=20s"
        - "--leader-election-retry-period=5s"
  {{- if $capacityEnabled }}
        - "--enable-capacity"
        - "--capacity-ownerref-level=2"
  {{- end }}
  {{- if $extraCreateMetadataEnabled }}
        - "--extra-create-metadata=true"
  {{- end }}
        - "--worker-threads={{ $provisionerWorkers }}"
        env:
        - name: ADDRESS
          value: /csi/csi.sock
        - name: POD_NAME
          valueFrom:
            fieldRef:
              apiVersion: v1
              fieldPath: metadata.name
        - name: NAMESPACE
          valueFrom:
            fieldRef:
              apiVersion: v1
              fieldPath: metadata.namespace
        volumeMounts:
        - name: socket-dir
          mountPath: /csi
        resources:
          requests:
            {{- include "helm_lib_module_ephemeral_storage_logs_with_extra" 10 | nindent 12 }}
            {{- include "provisioner_resources" $context | nindent 12 }}
            {{- if $attacherEnabled }}
      - name: attacher
        {{- include "helm_lib_module_container_security_context_pss_restricted_flexible" (dict "ro" true "seccompProfile" true) | nindent 8 }}
        image: {{ $attacherImage | quote }}
        args:
        - "--timeout={{ $attacherTimeout }}"
        - "--v={{ include "helm_lib_module_klog_verbosity" $context }}"
        - "--csi-address=$(ADDRESS)"
        - "--leader-election=true"
        - "--leader-election-namespace=$(NAMESPACE)"
        - "--leader-election-lease-duration=30s"
        - "--leader-election-renew-deadline=20s"
        - "--leader-election-retry-period=5s"
        - "--worker-threads={{ $attacherWorkers }}"
        env:
        - name: ADDRESS
          value: /csi/csi.sock
        - name: NAMESPACE
          valueFrom:
            fieldRef:
              apiVersion: v1
              fieldPath: metadata.namespace
        volumeMounts:
        - name: socket-dir
          mountPath: /csi
        resources:
          requests:
            {{- include "helm_lib_module_ephemeral_storage_logs_with_extra" 10 | nindent 12 }}
            {{- include "attacher_resources" $context | nindent 12 }}
            {{- end }}
            {{- if $resizerEnabled }}
      - name: resizer
        {{- include "helm_lib_module_container_security_context_pss_restricted_flexible" (dict "ro" true "seccompProfile" true) | nindent 8 }}
        image: {{ $resizerImage | quote }}
        args:
        - "--timeout={{ $resizerTimeout }}"
        - "--v={{ include "helm_lib_module_klog_verbosity" $context }}"
        - "--csi-address=$(ADDRESS)"
        - "--leader-election=true"
        - "--leader-election-namespace=$(NAMESPACE)"
        - "--leader-election-lease-duration=30s"
        - "--leader-election-renew-deadline=20s"
        - "--leader-election-retry-period=5s"
        - "--workers={{ $resizerWorkers }}"
        {{- if not $resizerHandleVolumeInUseError }}
        - "--handle-volume-inuse-error=false"
        {{- end }}
        env:
        - name: ADDRESS
          value: /csi/csi.sock
        - name: NAMESPACE
          valueFrom:
            fieldRef:
              apiVersion: v1
              fieldPath: metadata.namespace
        volumeMounts:
        - name: socket-dir
          mountPath: /csi
        resources:
          requests:
            {{- include "helm_lib_module_ephemeral_storage_logs_with_extra" 10 | nindent 12 }}
            {{- include "resizer_resources" $context | nindent 12 }}
            {{- end }}
            {{- if and $syncerEnabled $syncerImage }}
      - name: syncer
        {{- include "helm_lib_module_container_security_context_pss_restricted_flexible" (dict "ro" true "seccompProfile" true) | nindent 8 }}
        image: {{ $syncerImage | quote }}
        args:
        - "--leader-election"
        - "--leader-election-lease-duration=30s"
        - "--leader-election-renew-deadline=20s"
        - "--leader-election-retry-period=10s"
    {{- if $additionalControllerArgs }}
        {{- $additionalControllerArgs | toYaml | nindent 8 }}
    {{- end }}
    {{- if $additionalSyncerEnvs }}
        env:
        {{- $additionalSyncerEnvs | toYaml | nindent 8 }}
    {{- end }}
    {{- if $additionalControllerVolumeMounts }}
        volumeMounts:
        {{- $additionalControllerVolumeMounts | toYaml | nindent 8 }}
    {{- end }}
        resources:
          requests:
            {{- include "helm_lib_module_ephemeral_storage_logs_with_extra" 10 | nindent 12 }}
            {{- include "syncer_resources" $context | nindent 12 }}
            {{- end }}
    {{- if $snapshotterEnabled }}
      - name: snapshotter
        {{- include "helm_lib_module_container_security_context_pss_restricted_flexible" (dict "ro" true "seccompProfile" true) | nindent 8 }}
        image: {{ $snapshotterImage | quote }}
        args:
        - "--timeout={{ $snapshotterTimeout }}"
        - "--v={{ include "helm_lib_module_klog_verbosity" $context }}"
        - "--csi-address=$(ADDRESS)"
        - "--leader-election=true"
        - "--leader-election-namespace=$(NAMESPACE)"
        - "--leader-election-lease-duration=30s"
        - "--leader-election-renew-deadline=20s"
        - "--leader-election-retry-period=5s"
        - "--worker-threads={{ $snapshotterWorkers }}"
        {{- if $snapshotterSnapshotNamePrefix }}
        - "--snapshot-name-prefix={{ $snapshotterSnapshotNamePrefix }}"
        {{- end }}
        env:
        - name: ADDRESS
          value: /csi/csi.sock
        - name: NAMESPACE
          valueFrom:
            fieldRef:
              apiVersion: v1
              fieldPath: metadata.namespace
        volumeMounts:
        - name: socket-dir
          mountPath: /csi
        resources:
          requests:
              {{- include "helm_lib_module_ephemeral_storage_logs_with_extra" 10 | nindent 12 }}
            {{- include "snapshotter_resources" $context | nindent 12 }}
            {{- end }}
      - name: livenessprobe
        {{- include "helm_lib_module_container_security_context_pss_restricted_flexible" (dict "ro" true "seccompProfile" true) | nindent 8 }}
        image: {{ $livenessprobeImage | quote }}
        args:
        - "--csi-address=$(ADDRESS)"
        - "--probe-timeout={{ $livenessProbeTimeoutSeconds }}s"
  {{- if eq $csiControllerHostNetwork "true" }}
        - "--http-endpoint=$(HOST_IP):{{ $livenessProbePort }}"
  {{- else }}
        - "--http-endpoint=$(POD_IP):{{ $livenessProbePort }}"
  {{- end }}
        env:
        - name: ADDRESS
          value: /csi/csi.sock
  {{- if eq $csiControllerHostNetwork "true" }}
        - name: HOST_IP
          valueFrom:
            fieldRef:
              fieldPath: status.hostIP
  {{- else }}
        - name: POD_IP
          valueFrom:
            fieldRef:
              fieldPath: status.podIP
  {{- end }}
        volumeMounts:
        - name: socket-dir
          mountPath: /csi
        resources:
          requests:
            {{- include "helm_lib_module_ephemeral_storage_logs_with_extra" 10 | nindent 12 }}
            {{- include "livenessprobe_resources" $context | nindent 12 }}
      - name: controller
{{- if $forceCsiControllerPrivilegedContainer }}
        {{- include "helm_lib_module_container_security_context_escalated_sys_admin_privileged" . | nindent 8 }}
{{- else }}
        {{- include "helm_lib_module_container_security_context_pss_restricted_flexible" (dict "ro" true "seccompProfile" true) | nindent 8 }}
{{- end }}
        image: {{ $controllerImage | quote }}
        args:
    {{- if $additionalControllerArgs }}
        {{- $additionalControllerArgs | toYaml | nindent 8 }}
    {{- end }}
    {{- if $additionalControllerEnvs }}
        env:
        {{- $additionalControllerEnvs | toYaml | nindent 8 }}
    {{- end }}
        livenessProbe:
          httpGet:
            path: /healthz
            port: {{ $livenessProbePort }}
          initialDelaySeconds: {{ $livenessProbeInitialDelaySeconds }}
          timeoutSeconds: {{ $livenessProbeTimeoutSeconds }}

    {{- if $additionalControllerPorts }}
        ports:
        {{- $additionalControllerPorts | toYaml | nindent 8 }}
    {{- end }}
        volumeMounts:
        - name: socket-dir
          mountPath: /csi
        {{- /* For an unknown reason vSphere csi-controller won't start without `/tmp` directory */ -}}
        {{- if eq $context.Chart.Name "cloud-provider-vsphere" }}
        - name: tmp
          mountPath: /tmp
        {{- end }}
    {{- if $additionalControllerVolumeMounts }}
        {{- $additionalControllerVolumeMounts | toYaml | nindent 8 }}
    {{- end }}
        resources:
          requests:
            {{- include "helm_lib_module_ephemeral_storage_logs_with_extra" 10 | nindent 12 }}
            {{- include "controller_resources" $context | nindent 12 }}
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

      volumes:
      - name: socket-dir
        emptyDir: {}
      {{- /* For an unknown reason vSphere csi-controller won't start without `/tmp` directory */ -}}
      {{- if eq $context.Chart.Name "cloud-provider-vsphere" }}
      - name: tmp
        emptyDir: {}
      {{- end }}

      {{- if $additionalControllerVolumes }}
        {{- $additionalControllerVolumes | toYaml | nindent 6 }}
      {{- end }}

{{- if and $securityPolicyExceptionEnabled (include "helm_lib_api_version_exists" (list $context "deckhouse.io/v1alpha1/SecurityPolicyException")) }}
{{- $controllerContainer := dict "name" "controller" "securityContext" (dict "allowPrivilegeEscalation" false) "ports" ($additionalControllerPorts | default list) }}
{{- $relaxations := include "helm_lib_csi_spe_container_relaxations" (list (concat (list $controllerContainer) ($additionalContainers | default list) ($initContainers | default list)) (eq $csiControllerHostNetwork "true")) | fromYaml }}
{{- $privileged := or $forceCsiControllerPrivilegedContainer (gt (len $relaxations.privileged) 0) }}
{{- $escalation := or $forceCsiControllerPrivilegedContainer (gt (len $relaxations.escalation) 0) }}
{{- $root := or $runAsRootUser (gt (len $relaxations.root) 0) }}
{{- $capabilityValues := $relaxations.capabilityValues }}
{{- if $forceCsiControllerPrivilegedContainer }}
  {{- $capabilityValues = prepend $capabilityValues "SYS_ADMIN" | uniq }}
{{- end }}
{{- $hostPathVolumes := list }}
{{- range $volume := $additionalControllerVolumes | default list }}
  {{- if $volume.hostPath }}
    {{- $hostPathVolumes = append $hostPathVolumes $volume }}
  {{- end }}
{{- end }}
{{- if or $privileged $escalation $root $capabilityValues $relaxations.seLinux (eq $csiControllerHostNetwork "true") (ne $csiControllerHostPID "false") $hostPathVolumes }}
---
apiVersion: deckhouse.io/v1alpha1
kind: SecurityPolicyException
metadata:
  name: {{ $fullname }}
  namespace: d8-{{ $context.Chart.Name }}
  {{- include "helm_lib_module_labels" (list $context (dict "app" "csi-controller")) | nindent 2 }}
spec:
  {{- if or $privileged $escalation $root $capabilityValues $relaxations.seLinux }}
  securityContext:
    {{- if $privileged }}
    privileged:
      allowedValue: true
      metadata:
        description: |
        {{- if $forceCsiControllerPrivilegedContainer }}
          Allow privileged mode for CSI Controller.
          The CSI Controller requires privileged access to perform storage management operations that need direct access to host resources, including device management and volume lifecycle control.
        {{- end }}
        {{- if $relaxations.privileged }}
          Allow privileged mode for the {{ $relaxations.privileged | join ", " }} container(s) of the CSI Controller.
        {{- end }}
    {{- end }}
    {{- if $escalation }}
    allowPrivilegeEscalation:
      allowedValue: true
      metadata:
        description: |
        {{- if $forceCsiControllerPrivilegedContainer }}
          Allow privilege escalation for CSI Controller.
          A privileged container always runs with privilege escalation allowed.
        {{- end }}
        {{- if $relaxations.escalation }}
          Allow privilege escalation for the {{ $relaxations.escalation | join ", " }} container(s) of the CSI Controller.
        {{- end }}
    {{- end }}
    {{- if $capabilityValues }}
    capabilities:
      allowedValues:
        add:
          {{- $capabilityValues | toYaml | nindent 10 }}
      metadata:
        description: |
        {{- if $forceCsiControllerPrivilegedContainer }}
          Allow SYS_ADMIN capability for CSI Controller.
          The CSI Controller requires SYS_ADMIN capability to perform privileged storage management operations such as volume provisioning, snapshotting, and direct interaction with the storage backend.
        {{- end }}
        {{- if $relaxations.capabilities }}
          Allow the capabilities added by the {{ $relaxations.capabilities | join ", " }} container(s) of the CSI Controller: {{ $relaxations.capabilityValues | join ", " }}.
        {{- end }}
    {{- end }}
    {{- if $root }}
    runAsUser:
      allowedValues:
        - 0
      metadata:
        description: |
        {{- if $runAsRootUser }}
          Allow running as root user (UID 0) for CSI Controller.
          The CSI Controller requires root privileges to interact with storage backends, manage volume lifecycle operations, and access cloud provider APIs.
        {{- end }}
        {{- if $relaxations.root }}
          Allow running as root user (UID 0) for the {{ $relaxations.root | join ", " }} container(s) of the CSI Controller.
        {{- end }}
    runAsNonRoot:
      allowedValue: false
      metadata:
        description: |
        {{- if $runAsRootUser }}
          Allow running as root for CSI Controller.
          The CSI Controller requires root access for storage management operations that need elevated privileges to interact with the underlying infrastructure.
        {{- end }}
        {{- if $relaxations.root }}
          Allow running as root for the {{ $relaxations.root | join ", " }} container(s) of the CSI Controller.
        {{- end }}
    {{- end }}
    {{- if $relaxations.seLinux }}
    {{- include "helm_lib_csi_spe_selinux_options" (list $relaxations "CSI Controller") | trim | nindent 4 }}
    {{- end }}
  {{- end }}
  {{- if or (eq $csiControllerHostNetwork "true") (ne $csiControllerHostPID "false") }}
  network:
    {{- if eq $csiControllerHostNetwork "true" }}
    hostNetwork:
      allowedValue: true
      metadata:
        description: |
          Allow host network access for CSI Controller.
          The CSI Controller requires host network access to communicate with cloud provider API endpoints for volume provisioning, attachment, snapshot, and lifecycle management operations.
    {{- if $relaxations.hostPorts }}
    {{- include "helm_lib_csi_spe_host_ports" (list $relaxations.hostPorts "CSI Controller") | trim | nindent 4 }}
    {{- end }}
    {{- end }}
    {{- if ne $csiControllerHostPID "false" }}
    hostPID:
      allowedValue: true
      metadata:
        description: |
          Allow host PID namespace access for CSI Controller.
          The CSI Controller requires host PID namespace access to interact with host processes for storage operations and coordinate with system-level services.
    {{- end }}
  {{- end }}
  {{- if $hostPathVolumes }}
  volumes:
    types:
      allowedValues:
        - hostPath
      metadata:
        description: |
          Allow hostPath volume type for CSI Controller.
          The CSI Controller requires hostPath volumes for accessing host-level resources needed for storage management operations specific to the cloud provider implementation.
    hostPath:
      allowedValues:
    {{- range $volume := $hostPathVolumes }}
      {{- $readOnly := false }}
        {{- range $volumeMount := $additionalControllerVolumeMounts }}
          {{- if eq $volumeMount.name $volume.name }}
            {{- $readOnly = (default false $volumeMount.readOnly) }}
          {{- end }}
        {{- end }}
        - path: {{ $volume.hostPath.path }}
          readOnly: {{ $readOnly }}
          metadata:
            description: |
              Allow access to additional hostPath volume at {{ $volume.hostPath.path }}.
              This hostPath volume is required by the CSI Controller for storage management operations specific to the cloud provider implementation.
    {{- end }}
  {{- end }}
{{- end }}
{{- end }}
{{- end }}
{{- end }}


{{- /* Usage: {{ include "helm_lib_csi_controller_rbac" . }} */ -}}
{{- define "helm_lib_csi_controller_rbac" }}
---
apiVersion: v1
kind: ServiceAccount
metadata:
  name: csi
  namespace: d8-{{ .Chart.Name }}
  {{- include "helm_lib_module_labels" (list . (dict "app" "csi-controller")) | nindent 2 }}
automountServiceAccountToken: false

# ===========
# provisioner
# ===========
# Source https://github.com/kubernetes-csi/external-provisioner/blob/master/deploy/kubernetes/rbac.yaml
---
kind: ClusterRole
apiVersion: rbac.authorization.k8s.io/v1
metadata:
  name: d8:{{ .Chart.Name }}:csi:controller:external-provisioner
  {{- include "helm_lib_module_labels" (list . (dict "app" "csi-controller")) | nindent 2 }}
rules:
- apiGroups: [""]
  resources: ["persistentvolumes"]
  verbs: ["get", "list", "watch", "create", "delete"]
- apiGroups: [""]
  resources: ["persistentvolumeclaims"]
  verbs: ["get", "list", "watch", "update"]
- apiGroups: [""]
  resources: ["secrets"]
  verbs: ["get", "list", "watch"]
- apiGroups: ["storage.k8s.io"]
  resources: ["storageclasses"]
  verbs: ["get", "list", "watch"]
- apiGroups: [""]
  resources: ["events"]
  verbs: ["list", "watch", "create", "update", "patch"]
- apiGroups: ["snapshot.storage.k8s.io"]
  resources: ["volumesnapshots"]
  verbs: ["get", "list", "watch", "update", "patch"]
- apiGroups: ["snapshot.storage.k8s.io"]
  resources: ["volumesnapshotcontents"]
  verbs: ["get", "list"]
- apiGroups: ["storage.k8s.io"]
  resources: ["csinodes"]
  verbs: ["get", "list", "watch"]
- apiGroups: [""]
  resources: ["nodes"]
  verbs: ["get", "list", "watch"]
# Access to volumeattachments is only needed when the CSI driver
# has the PUBLISH_UNPUBLISH_VOLUME controller capability.
# In that case, external-provisioner will watch volumeattachments
# to determine when it is safe to delete a volume.
- apiGroups: ["storage.k8s.io"]
  resources: ["volumeattachments"]
  verbs: ["get", "list", "watch"]
{{- if (include "helm_lib_api_version_exists" (list . "storage-foundation.deckhouse.io/v1alpha1/VolumeRestoreRequest")) }}
# When storage-foundation is enabled, the stock external-provisioner is replaced with its fork
# (see helm_lib_csi_image_with_common_fallback), which additionally runs the VolumeRestoreRequest
# executor: a cluster-wide informer on volumerestorerequests that provisions the target volume and
# creates the PV/PVC pair for it. The sidecar is deployed by the driver module, so its
# provisioner SA needs these permissions in every module that uses this define.
# volumerestorerequests/status is intentionally NOT granted: the status is owned by the
# storage-foundation controller, which derives it from the target PVC; the sidecar only executes.
- apiGroups: ["storage-foundation.deckhouse.io"]
  resources: ["volumerestorerequests"]
  verbs: ["get", "list", "watch"]
# Complements the stock persistentvolumeclaims rule above (get/list/watch/update).
- apiGroups: [""]
  resources: ["persistentvolumeclaims"]
  verbs: ["create", "patch"]
{{- end }}
---
kind: ClusterRoleBinding
apiVersion: rbac.authorization.k8s.io/v1
metadata:
  name: d8:{{ .Chart.Name }}:csi:controller:external-provisioner
  {{- include "helm_lib_module_labels" (list . (dict "app" "csi-controller")) | nindent 2 }}
subjects:
- kind: ServiceAccount
  name: csi
  namespace: d8-{{ .Chart.Name }}
roleRef:
  kind: ClusterRole
  name: d8:{{ .Chart.Name }}:csi:controller:external-provisioner
  apiGroup: rbac.authorization.k8s.io
---
kind: Role
apiVersion: rbac.authorization.k8s.io/v1
metadata:
  name: csi:controller:external-provisioner
  namespace: d8-{{ .Chart.Name }}
  {{- include "helm_lib_module_labels" (list . (dict "app" "csi-controller")) | nindent 2 }}
rules:
# Only one of the following rules for endpoints or leases is required based on
# what is set for `--leader-election-type`. Endpoints are deprecated in favor of Leases.
- apiGroups: [""]
  resources: ["endpoints"]
  verbs: ["get", "watch", "list", "delete", "update", "create"]
- apiGroups: ["coordination.k8s.io"]
  resources: ["leases"]
  verbs: ["get", "watch", "list", "delete", "update", "create"]
# Permissions for CSIStorageCapacity are only needed enabling the publishing
# of storage capacity information.
- apiGroups: ["storage.k8s.io"]
  resources: ["csistoragecapacities"]
  verbs: ["get", "list", "watch", "create", "update", "patch", "delete"]
# The GET permissions below are needed for walking up the ownership chain
# for CSIStorageCapacity. They are sufficient for deployment via
# StatefulSet (only needs to get Pod) and Deployment (needs to get
# Pod and then ReplicaSet to find the Deployment).
- apiGroups: [""]
  resources: ["pods"]
  verbs: ["get"]
- apiGroups: ["apps"]
  resources: ["replicasets"]
  verbs: ["get"]
---
kind: RoleBinding
apiVersion: rbac.authorization.k8s.io/v1
metadata:
  name: csi:controller:external-provisioner
  namespace: d8-{{ .Chart.Name }}
  {{- include "helm_lib_module_labels" (list . (dict "app" "csi-controller")) | nindent 2 }}
subjects:
- kind: ServiceAccount
  name: csi
  namespace: d8-{{ .Chart.Name }}
roleRef:
  kind: Role
  name: csi:controller:external-provisioner
  apiGroup: rbac.authorization.k8s.io

# ========
# attacher
# ========
# Source https://github.com/kubernetes-csi/external-attacher/blob/master/deploy/kubernetes/rbac.yaml
---
kind: ClusterRole
apiVersion: rbac.authorization.k8s.io/v1
metadata:
  name: d8:{{ .Chart.Name }}:csi:controller:external-attacher
  {{- include "helm_lib_module_labels" (list . (dict "app" "csi-controller")) | nindent 2 }}
rules:
- apiGroups: [""]
  resources: ["persistentvolumes"]
  verbs: ["get", "list", "watch", "update", "patch"]
- apiGroups: ["storage.k8s.io"]
  resources: ["csinodes"]
  verbs: ["get", "list", "watch"]
- apiGroups: ["storage.k8s.io"]
  resources: ["volumeattachments"]
  verbs: ["get", "list", "watch", "update", "patch"]
- apiGroups: ["storage.k8s.io"]
  resources: ["volumeattachments/status"]
  verbs: ["patch"]
---
kind: ClusterRoleBinding
apiVersion: rbac.authorization.k8s.io/v1
metadata:
  name: d8:{{ .Chart.Name }}:csi:controller:external-attacher
  {{- include "helm_lib_module_labels" (list . (dict "app" "csi-controller")) | nindent 2 }}
subjects:
- kind: ServiceAccount
  name: csi
  namespace: d8-{{ .Chart.Name }}
roleRef:
  kind: ClusterRole
  name: d8:{{ .Chart.Name }}:csi:controller:external-attacher
  apiGroup: rbac.authorization.k8s.io
---
kind: Role
apiVersion: rbac.authorization.k8s.io/v1
metadata:
  name: csi:controller:external-attacher
  namespace: d8-{{ .Chart.Name }}
  {{- include "helm_lib_module_labels" (list . (dict "app" "csi-controller")) | nindent 2 }}
rules:
- apiGroups: ["coordination.k8s.io"]
  resources: ["leases"]
  verbs: ["get", "watch", "list", "delete", "update", "create"]
---
kind: RoleBinding
apiVersion: rbac.authorization.k8s.io/v1
metadata:
  name: csi:controller:external-attacher
  namespace: d8-{{ .Chart.Name }}
  {{- include "helm_lib_module_labels" (list . (dict "app" "csi-controller")) | nindent 2 }}
subjects:
- kind: ServiceAccount
  name: csi
  namespace: d8-{{ .Chart.Name }}
roleRef:
  kind: Role
  name: csi:controller:external-attacher
  apiGroup: rbac.authorization.k8s.io

# =======
# resizer
# =======
# Source https://github.com/kubernetes-csi/external-resizer/blob/master/deploy/kubernetes/rbac.yaml
---
kind: ClusterRole
apiVersion: rbac.authorization.k8s.io/v1
metadata:
  name: d8:{{ .Chart.Name }}:csi:controller:external-resizer
  {{- include "helm_lib_module_labels" (list . (dict "app" "csi-controller")) | nindent 2 }}
rules:
- apiGroups: [""]
  resources: ["persistentvolumes"]
  verbs: ["get", "list", "watch", "patch"]
- apiGroups: [""]
  resources: ["persistentvolumeclaims"]
  verbs: ["get", "list", "watch"]
- apiGroups: [""]
  resources: ["pods"]
  verbs: ["get", "list", "watch"]
- apiGroups: [""]
  resources: ["persistentvolumeclaims/status"]
  verbs: ["patch"]
- apiGroups: [""]
  resources: ["events"]
  verbs: ["list", "watch", "create", "update", "patch"]
---
kind: ClusterRoleBinding
apiVersion: rbac.authorization.k8s.io/v1
metadata:
  name: d8:{{ .Chart.Name }}:csi:controller:external-resizer
  {{- include "helm_lib_module_labels" (list . (dict "app" "csi-controller")) | nindent 2 }}
subjects:
- kind: ServiceAccount
  name: csi
  namespace: d8-{{ .Chart.Name }}
roleRef:
  kind: ClusterRole
  name: d8:{{ .Chart.Name }}:csi:controller:external-resizer
  apiGroup: rbac.authorization.k8s.io
---
kind: Role
apiVersion: rbac.authorization.k8s.io/v1
metadata:
  name: csi:controller:external-resizer
  namespace: d8-{{ .Chart.Name }}
  {{- include "helm_lib_module_labels" (list . (dict "app" "csi-controller")) | nindent 2 }}
rules:
- apiGroups: ["coordination.k8s.io"]
  resources: ["leases"]
  verbs: ["get", "watch", "list", "delete", "update", "create"]
---
kind: RoleBinding
apiVersion: rbac.authorization.k8s.io/v1
metadata:
  name: csi:controller:external-resizer
  namespace: d8-{{ .Chart.Name }}
  {{- include "helm_lib_module_labels" (list . (dict "app" "csi-controller")) | nindent 2 }}
subjects:
- kind: ServiceAccount
  name: csi
  namespace: d8-{{ .Chart.Name }}
roleRef:
  kind: Role
  name: csi:controller:external-resizer
  apiGroup: rbac.authorization.k8s.io
# ========
# snapshotter
# ========
# Source https://github.com/kubernetes-csi/external-snapshotter/blob/master/deploy/kubernetes/csi-snapshotter/rbac-csi-snapshotter.yaml
---
kind: ClusterRole
apiVersion: rbac.authorization.k8s.io/v1
metadata:
  name: d8:{{ .Chart.Name }}:csi:controller:external-snapshotter
  {{- include "helm_lib_module_labels" (list . (dict "app" "csi-controller")) | nindent 2 }}
rules:
- apiGroups: [""]
  resources: ["events"]
  verbs: ["list", "watch", "create", "update", "patch"]
- apiGroups: [""]
  resources: ["secrets"]
  verbs: ["get", "list"]
- apiGroups: ["snapshot.storage.k8s.io"]
  resources: ["volumesnapshotclasses"]
  verbs: ["get", "list", "watch"]
- apiGroups: ["snapshot.storage.k8s.io"]
  resources: ["volumesnapshotcontents"]
  verbs: ["create", "get", "list", "watch", "update", "delete", "patch"]
- apiGroups: ["snapshot.storage.k8s.io"]
  resources: ["volumesnapshotcontents/status"]
  verbs: ["update", "patch"]
---
kind: ClusterRoleBinding
apiVersion: rbac.authorization.k8s.io/v1
metadata:
  name: d8:{{ .Chart.Name }}:csi:controller:external-snapshotter
  {{- include "helm_lib_module_labels" (list . (dict "app" "csi-controller")) | nindent 2 }}
subjects:
- kind: ServiceAccount
  name: csi
  namespace: d8-{{ .Chart.Name }}
roleRef:
  kind: ClusterRole
  name: d8:{{ .Chart.Name }}:csi:controller:external-snapshotter
  apiGroup: rbac.authorization.k8s.io
---
kind: Role
apiVersion: rbac.authorization.k8s.io/v1
metadata:
  name: csi:controller:external-snapshotter
  namespace: d8-{{ .Chart.Name }}
  {{- include "helm_lib_module_labels" (list . (dict "app" "csi-controller")) | nindent 2 }}
rules:
- apiGroups: ["coordination.k8s.io"]
  resources: ["leases"]
  verbs: ["get", "watch", "list", "delete", "update", "create"]
---
kind: RoleBinding
apiVersion: rbac.authorization.k8s.io/v1
metadata:
  name: csi:controller:external-snapshotter
  namespace: d8-{{ .Chart.Name }}
  {{- include "helm_lib_module_labels" (list . (dict "app" "csi-controller")) | nindent 2 }}
subjects:
- kind: ServiceAccount
  name: csi
  namespace: d8-{{ .Chart.Name }}
roleRef:
  kind: Role
  name: csi:controller:external-snapshotter
  apiGroup: rbac.authorization.k8s.io
{{- end }}
