{{- define "multitenancy_manager_metrics_proxy" -}}
{{- $name := index . 1 -}}
{{- with index . 0 -}}
- name: kube-rbac-proxy
  {{- include "helm_lib_module_container_security_context_pss_restricted_flexible" dict | nindent 2 }}
  image: {{ include "helm_lib_module_common_image" (list . "kubeRbacProxy") }}
  imagePullPolicy: 'IfNotPresent'
  args:
    - "--secure-listen-address=$(KUBE_RBAC_PROXY_LISTEN_ADDRESS):9091"
    - "--v=2"
    - "--logtostderr=true"
    - "--stale-cache-interval=1h30m"
    - "--livez-path=/livez"
  livenessProbe:
    httpGet:
      path: /livez
      port: 9091
      scheme: HTTPS
  readinessProbe:
    httpGet:
      path: /livez
      port: 9091
      scheme: HTTPS
  env:
    - name: KUBE_RBAC_PROXY_LISTEN_ADDRESS
      valueFrom:
        fieldRef:
          fieldPath: status.podIP
    - name: KUBE_RBAC_PROXY_CONFIG
      value: |
        upstreams:
        - upstream: http://127.0.0.1:9191/metrics
          path: /metrics
          authorization:
            resourceAttributes:
              namespace: d8-multitenancy-manager
              apiGroup: apps
              apiVersion: v1
              resource: deployments
              subresource: prometheus-metrics
              name: {{ $name }}
        {{- if eq $name "multitenancy-manager" }}
        - upstream: http://127.0.0.1:9192/metrics
          path: /quota-ledger/metrics
          authorization:
            resourceAttributes:
              namespace: d8-multitenancy-manager
              apiGroup: apps
              apiVersion: v1
              resource: deployments
              subresource: prometheus-metrics
              name: {{ $name }}
        {{- end }}
  ports:
    - containerPort: 9091
      name: https-metrics
      protocol: TCP
  resources:
    requests:
      {{- include "helm_lib_module_ephemeral_storage_logs_with_extra" 10 | nindent 6 }}
      {{- include "helm_lib_container_kube_rbac_proxy_resources" . | nindent 6 }}
{{- end }}
{{- end }}

{{- define "multitenancy_manager_pdb" -}}
{{- $name := index . 1 -}}
{{- with index . 0 -}}
---
apiVersion: policy/v1
kind: PodDisruptionBudget
metadata:
  name: {{ $name }}
  namespace: d8-multitenancy-manager
  {{- include "helm_lib_module_labels" (list . (dict "app" $name)) | nindent 2 }}
spec:
  {{- if eq (include "multitenancy_manager_control_plane_managed" .) "true" }}
  minAvailable: 1
  {{- else }}
  minAvailable: {{ include "helm_lib_is_ha_to_value" (list . 1 0) }}
  {{- end }}
  selector:
    matchLabels:
      app: {{ $name }}
{{- end }}
{{- end }}
