{{- /* Usage: {{ include "helm_lib_storage_class_guard_policy" (list . $config) }}*/ -}}
{{- /* Generates a ValidatingAdmissionPolicy and binding protecting module StorageClasses from direct modifications except annotations and managedFields. Requires Kubernetes 1.30 or newer (admissionregistration.k8s.io/v1); the module must declare it in module.yaml requirements.*/ -}}
{{- /* $config: provisioners (required non-empty list), classKind (required string), serviceAccounts (list, default ["controller"]), namespace (string, default "d8-<chart>"), additionalUsernames (list, default []). The Deckhouse SA system:serviceaccount:d8-system:deckhouse is always exempt; an empty serviceAccounts list disables only module SA exemptions.*/ -}}
{{- /* message: optional non-empty plain string with {name}, {provisioner}, {classKind}, and {module} placeholders. Defaults to the HPE-style denial text. The module is .Chart.Name; name and provisioner come from object (oldObject on DELETE). Literal text is escaped for CEL; unknown placeholders stay literal.*/ -}}
{{- define "helm_lib_storage_class_guard_policy" }}
  {{- $context := index . 0 }} {{- /* Template context with .Values, .Chart, etc*/ -}}
  {{- $config := index . 1 }} {{- /* Policy configuration*/ -}}
  {{- $helper := "helm_lib_storage_class_guard_policy" }}
  {{- range $key := list "classKind" "namespace" "message" }}
    {{- if and (hasKey $config $key) (not (kindIs "string" (get $config $key))) }}
      {{- fail (printf "%s: $config.%s must be a string" $helper $key) }}
    {{- end }}
  {{- end }}
  {{- if empty $config.classKind }}
    {{- fail (printf "%s: $config.classKind is required" $helper) }}
  {{- end }}
  {{- $classKind := $config.classKind }}
  {{- $provisioners := $config.provisioners }}
  {{- if or (not (kindIs "slice" $provisioners)) (empty $provisioners) }}
    {{- fail (printf "%s: $config.provisioners must be a non-empty list of strings" $helper) }}
  {{- end }}
  {{- range $provisioner := $provisioners }}
    {{- if or (not (kindIs "string" $provisioner)) (empty $provisioner) }}
      {{- fail (printf "%s: $config.provisioners must contain non-empty strings" $helper) }}
    {{- end }}
  {{- end }}
  {{- $namespace := $config.namespace | default (printf "d8-%s" $context.Chart.Name) }}
  {{- $serviceAccounts := list "controller" }}
  {{- if hasKey $config "serviceAccounts" }}
    {{- $serviceAccounts = $config.serviceAccounts }}
  {{- end }}
  {{- $additionalUsernames := list }}
  {{- if hasKey $config "additionalUsernames" }}
    {{- $additionalUsernames = $config.additionalUsernames }}
  {{- end }}
  {{- range $key, $userList := dict "serviceAccounts" $serviceAccounts "additionalUsernames" $additionalUsernames }}
    {{- if not (kindIs "slice" $userList) }}
      {{- fail (printf "%s: $config.%s must be a list" $helper $key) }}
    {{- end }}
    {{- range $username := $userList }}
      {{- if or (not (kindIs "string" $username)) (empty $username) }}
        {{- fail (printf "%s: $config.%s must contain non-empty strings" $helper $key) }}
      {{- end }}
      {{- if and (eq $key "serviceAccounts") (hasPrefix "system:" $username) }}
        {{- fail (printf "%s: $config.serviceAccounts entries must be SA names, not usernames starting with system:" $helper) }}
      {{- end }}
    {{- end }}
  {{- end }}
  {{- $usernames := concat (list "system:serviceaccount:d8-system:deckhouse") $additionalUsernames }}
  {{- range $serviceAccount := $serviceAccounts }}
    {{- $usernames = append $usernames (printf "system:serviceaccount:%s:%s" $namespace $serviceAccount) }}
  {{- end }}
  {{- $message := "Direct modifications to the StorageClass (other than annotations) with the provisioner {provisioner} are not allowed. Please use {classKind} for such operations." }}
  {{- if hasKey $config "message" }}
    {{- if empty $config.message }}
      {{- fail (printf "%s: $config.message must not be empty" $helper) }}
    {{- end }}
    {{- $message = $config.message }}
  {{- end }}
  {{- $substitutions := dict "{name}" "(object != null ? object.metadata.name : oldObject.metadata.name)" "{provisioner}" "(object != null ? object.provisioner : oldObject.provisioner)" "{classKind}" ($classKind | toJson) "{module}" ($context.Chart.Name | toJson) }}
  {{- $messageParts := list }}
  {{- $remaining := $message }}
  {{- range $placeholder := regexFindAll "\\{(name|provisioner|classKind|module)\\}" $message -1 }}
    {{- $literal := first (splitList $placeholder $remaining) }}
    {{- $messageParts = append $messageParts ($literal | toJson) }}
    {{- $messageParts = append $messageParts (get $substitutions $placeholder) }}
    {{- $remaining = trimPrefix (printf "%s%s" $literal $placeholder) $remaining }}
  {{- end }}
  {{- $messageParts = append $messageParts ($remaining | toJson) }}
  {{- $name := printf "d8-%s-storage-class-guard" $context.Chart.Name }}
---
apiVersion: admissionregistration.k8s.io/v1
kind: ValidatingAdmissionPolicy
metadata:
  name: {{ $name }}
  {{- include "helm_lib_module_labels" (list $context) | nindent 2 }}
spec:
  failurePolicy: Fail
  matchConstraints:
    resourceRules:
      - apiGroups: ["storage.k8s.io"]
        apiVersions: ["v1"]
        operations: ["CREATE", "UPDATE", "DELETE"]
        resources: ["storageclasses"]
        scope: Cluster
  matchConditions:
    - name: module-provisioner
      expression: >-
        (object != null && object.provisioner in {{ $provisioners | toJson }}) ||
        (oldObject != null && oldObject.provisioner in {{ $provisioners | toJson }})
    - name: non-exempt-user
      expression: >-
        !(request.userInfo.username in {{ $usernames | toJson }})
  validations:
    - expression: >-
        request.operation == "UPDATE" &&
        object.provisioner == oldObject.provisioner
        {{- range $field := list "parameters" "reclaimPolicy" "volumeBindingMode" "allowVolumeExpansion" "mountOptions" "allowedTopologies" "metadata.labels" "metadata.finalizers" "metadata.ownerReferences" "metadata.generateName" }}
        && (has(object.{{ $field }}) == has(oldObject.{{ $field }}))
        && (!has(object.{{ $field }}) || object.{{ $field }} == oldObject.{{ $field }})
        {{- end }}
      messageExpression: >-
        {{ join " + " $messageParts }}
      reason: Forbidden
---
apiVersion: admissionregistration.k8s.io/v1
kind: ValidatingAdmissionPolicyBinding
metadata:
  name: {{ $name }}
  {{- include "helm_lib_module_labels" (list $context) | nindent 2 }}
spec:
  policyName: {{ $name }}
  validationActions: [Deny]
{{- end }}

{{- /* Usage: {{ include "helm_lib_storage_class_name_conflict_policy" (list . $config) }}*/ -}}
{{- /* Generates a ValidatingAdmissionPolicy and binding rejecting class CR creation when a same-name StorageClass is owned by another module. Requires Kubernetes 1.30 or newer (admissionregistration.k8s.io/v1); the module must declare it in module.yaml requirements.*/ -}}
{{- /* $config: group (required string), version (string, default "*"), resource (required plural, lowercase DNS label, at most 63 characters), classKind (required string). Set exactly one non-empty ownership list: provisioners or managedByLabelValues (values of storage.deckhouse.io/managed-by).*/ -}}
{{- /* The binding selects every StorageClass as a parameter; all evaluations must allow the request. When no StorageClasses exist, creation is allowed.*/ -}}
{{- define "helm_lib_storage_class_name_conflict_policy" }}
  {{- $context := index . 0 }} {{- /* Template context with .Values, .Chart, etc*/ -}}
  {{- $config := index . 1 }} {{- /* Policy configuration*/ -}}
  {{- $helper := "helm_lib_storage_class_name_conflict_policy" }}
  {{- range $key := list "group" "version" "resource" "classKind" }}
    {{- if and (hasKey $config $key) (not (kindIs "string" (get $config $key))) }}
      {{- fail (printf "%s: $config.%s must be a string" $helper $key) }}
    {{- end }}
  {{- end }}
  {{- range $key := list "group" "resource" "classKind" }}
    {{- if empty (get $config $key) }}
      {{- fail (printf "%s: $config.%s is required" $helper $key) }}
    {{- end }}
  {{- end }}
  {{- $group := $config.group }}
  {{- $version := $config.version | default "*" }}
  {{- $resource := $config.resource }}
  {{- $classKind := $config.classKind }}
  {{- if or (gt (len $resource) 63) (not (regexMatch "^[a-z0-9]([-a-z0-9]*[a-z0-9])?$" $resource)) }}
    {{- fail (printf "%s: $config.resource must be a lowercase DNS label of at most 63 characters" $helper) }}
  {{- end }}
  {{- if eq (hasKey $config "provisioners") (hasKey $config "managedByLabelValues") }}
    {{- fail (printf "%s: exactly one of $config.provisioners or $config.managedByLabelValues must be set" $helper) }}
  {{- end }}
  {{- $ownershipKey := "provisioners" }}
  {{- if hasKey $config "managedByLabelValues" }}
    {{- $ownershipKey = "managedByLabelValues" }}
  {{- end }}
  {{- $ownership := get $config $ownershipKey }}
  {{- if or (not (kindIs "slice" $ownership)) (empty $ownership) }}
    {{- fail (printf "%s: $config.%s must be a non-empty list of strings" $helper $ownershipKey) }}
  {{- end }}
  {{- range $owner := $ownership }}
    {{- if or (not (kindIs "string" $owner)) (empty $owner) }}
      {{- fail (printf "%s: $config.%s must contain non-empty strings" $helper $ownershipKey) }}
    {{- end }}
  {{- end }}
  {{- $name := printf "d8-%s-%s-name-conflict" $context.Chart.Name $resource }}
---
apiVersion: admissionregistration.k8s.io/v1
kind: ValidatingAdmissionPolicy
metadata:
  name: {{ $name }}
  {{- include "helm_lib_module_labels" (list $context) | nindent 2 }}
spec:
  failurePolicy: Fail
  paramKind:
    apiVersion: storage.k8s.io/v1
    kind: StorageClass
  matchConstraints:
    resourceRules:
      - apiGroups: [{{ $group | quote }}]
        apiVersions: [{{ $version | quote }}]
        operations: ["CREATE"]
        resources: [{{ $resource | quote }}]
        scope: Cluster
  validations:
    - expression: >-
        params.metadata.name != object.metadata.name ||
        {{- if hasKey $config "provisioners" }}
        params.provisioner in {{ $ownership | toJson }}
        {{- else }}
        (has(params.metadata.labels) &&
        "storage.deckhouse.io/managed-by" in params.metadata.labels &&
        params.metadata.labels["storage.deckhouse.io/managed-by"] in {{ $ownership | toJson }})
        {{- end }}
      messageExpression: >-
        'StorageClass "' + params.metadata.name + '" already exists with provisioner "' + params.provisioner +
        {{- if hasKey $config "provisioners" }}
        {{ printf "\"; choose a different %s name" $classKind | toJson }}
        {{- else }}
        {{ printf "\" and is not managed by the module; choose a different %s name" $classKind | toJson }}
        {{- end }}
      reason: Forbidden
---
apiVersion: admissionregistration.k8s.io/v1
kind: ValidatingAdmissionPolicyBinding
metadata:
  name: {{ $name }}
  {{- include "helm_lib_module_labels" (list $context) | nindent 2 }}
spec:
  policyName: {{ $name }}
  paramRef:
    selector: {}
    parameterNotFoundAction: Allow
  validationActions: [Deny]
{{- end }}
