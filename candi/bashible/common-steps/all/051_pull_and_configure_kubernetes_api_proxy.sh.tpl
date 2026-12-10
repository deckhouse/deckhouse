# Copyright 2023 Flant JSC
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

mkdir -p /etc/kubernetes/manifests

bb-set-proxy

{{- $kubernetes_api_proxy_image := printf "%s@%s" .registry.imagesBase ( index .images.nodeManager "kubernetesApiProxy" ) }}

{{- if or ( eq .cri "Containerd") ( eq .cri "ContainerdV2") }}
  {{- $kubernetes_api_proxy_image = "deckhouse.local/images:kubernetes-api-proxy" }}
{{- end }}

{{- if or ( eq .cri "Containerd") ( eq .cri "ContainerdV2") }}
# The static pod refers to a local tag that step 034 re-imports in place, so a new
# image leaves the manifest unchanged and kubelet keeps running the old container.
# Removing the container makes kubelet start a new one in the same pod from the
# current tag within ~2.5s. A manifest change replaces the whole pod instead and
# keeps 127.0.0.1:6445 closed for ~12s. A prolonged interruption or a delayed
# lease renewal can cause kube-controller-manager or kube-scheduler to lose leadership.
restart_kubernetes_api_proxy_on_stale_image() {
  if ! command -v crictl >/dev/null 2>&1; then
    bb-log-warning "crictl is not available, cannot check the kubernetes-api-proxy image"
    return 0
  fi

  local want have id
  want="$(crictl inspecti -o go-template --template '{{ "{{.status.id}}{{range .status.repoDigests}} {{.}}{{end}}" }}' {{ $kubernetes_api_proxy_image }})"
  if [[ "${want}" != sha256:* ]]; then
    bb-log-warning "Unexpected image refs '${want}' for {{ $kubernetes_api_proxy_image }}, skipping the kubernetes-api-proxy restart"
    return 0
  fi

  for id in $(crictl ps --name '^kubernetes-api-proxy$' -q); do
    have="$(crictl inspect -o go-template --template '{{ "{{.status.imageRef}}" }}' "${id}")"
    if [[ "${have}" != *sha256:* ]]; then
      bb-log-warning "Unexpected image ref '${have}' in container ${id}, skipping the kubernetes-api-proxy restart"
      continue
    fi
    if [[ " ${want} " != *" ${have} "* ]]; then
      bb-log-info "kubernetes-api-proxy container ${id} runs ${have}, restarting it on ${want%% *}"
      crictl rm -f "${id}"
    fi
  done
}

kubernetes_api_proxy_manifest_before="$(sha256sum /etc/kubernetes/manifests/kubernetes-api-proxy.yaml 2>/dev/null || true)"
{{- end }}

bb-sync-file /etc/kubernetes/manifests/kubernetes-api-proxy.yaml - << EOF
apiVersion: v1
kind: Pod
metadata:
  labels:
    component: kubernetes-api-proxy
    tier: control-plane
    security.deckhouse.io/security-policy-exception: kubernetes-api-proxy
  name: kubernetes-api-proxy
  namespace: kube-system
spec:
  priorityClassName: system-node-critical
  priority: 2000001000
  hostNetwork: true
  dnsPolicy: ClusterFirstWithHostNet
  securityContext:
    fsGroup: 64535
  volumes:
    - name: certs
      hostPath:
        path: /etc/kubernetes/kubernetes-api-proxy
        type: Directory
    - name: upstreams
      hostPath:
        path: /etc/kubernetes/kubernetes-api-proxy/upstreams.json
        type: FileOrCreate
  containers:
    - name: kubernetes-api-proxy
      securityContext:
        allowPrivilegeEscalation: false
        capabilities:
          drop:
          - ALL
          add:
          - DAC_OVERRIDE
          - SETGID
          - SETUID
        readOnlyRootFilesystem: true
        runAsGroup: 0
        runAsNonRoot: false
        runAsUser: 0
        seccompProfile:
          type: RuntimeDefault
      image: {{ $kubernetes_api_proxy_image }}
      imagePullPolicy: IfNotPresent
      args:
        - "--listen-address=127.0.0.1"
        - "--listen-port=6445"
        - "--health-listen=127.0.0.1:6480"
        - "--log-level=info"
        - "--as-static-pod=true"
        - "--fallback-file=/var/run/kubernetes.io/kubernetes-api-proxy/upstreams.json"
      ports:
        - name: https
          containerPort: 6445
          hostPort: 6445
          protocol: TCP
        - name: health
          containerPort: 6480
          protocol: TCP
      readinessProbe:
        httpGet:
          path: /readyz
          port: health
          host: 127.0.0.1
        initialDelaySeconds: 2
        periodSeconds: 5
      livenessProbe:
        httpGet:
          path: /healthz
          port: health
          host: 127.0.0.1
        initialDelaySeconds: 2
        periodSeconds: 10
      resources:
        requests:
          cpu: 50m
          memory: 64Mi
        limits:
          cpu: 500m
          memory: 256Mi
      volumeMounts:
        - name: certs
          mountPath: /var/run/kubernetes.io/kubernetes-api-proxy
          readOnly: true
        - name: upstreams
          mountPath: /var/run/kubernetes.io/kubernetes-api-proxy/upstreams.json
          readOnly: false
EOF
{{- if or ( eq .cri "Containerd") ( eq .cri "ContainerdV2") }}

if [[ "$(sha256sum /etc/kubernetes/manifests/kubernetes-api-proxy.yaml)" == "${kubernetes_api_proxy_manifest_before}" ]]; then
  restart_kubernetes_api_proxy_on_stale_image
fi
{{- end }}

bb-unset-proxy
