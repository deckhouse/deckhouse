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

{{- if .registry.proxyEndpoints }}

mkdir -p /etc/kubernetes/manifests

bb-set-proxy

{{- $registry_proxy_image := printf "%s@%s" .registry.imagesBase ( index .images.registry "registryProxy" ) }}

{{- if or ( eq .cri "Containerd") ( eq .cri "ContainerdV2") }}
  {{- $registry_proxy_image = "deckhouse.local/images:registry-proxy" }}
{{- end }}

bb-sync-file /etc/kubernetes/manifests/registry-proxy.yaml - << EOF
apiVersion: v1
kind: Pod
metadata:
  labels:
    component: registry-proxy
    tier: control-plane
    security.deckhouse.io/security-policy-exception: registry-proxy
  name: registry-proxy
  namespace: kube-system
spec:
  dnsPolicy: ClusterFirstWithHostNet
  hostNetwork: true
  securityContext:
    fsGroup: 64535
  shareProcessNamespace: true
  containers:
  - name: registry-proxy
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
    image: {{ $registry_proxy_image }}
    imagePullPolicy: IfNotPresent
    command: ["/usr/sbin/nginx", "-c", "/etc/nginx/config/nginx.conf", "-g", "daemon off;"]
    env:
    - name: PATH
      value: /usr/sbin
    volumeMounts:
    - mountPath: /etc/nginx/config
      name: registry-proxy-conf
      readOnly: true
    - mountPath: /tmp
      name: tmp
  - name: registry-proxy-reloader
    image: {{ $registry_proxy_image }}
    imagePullPolicy: IfNotPresent
    command: ["/registry-proxy-reloader"]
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
    env:
    - name: PATH
      value: /usr/sbin
    volumeMounts:
    - mountPath: /etc/nginx/config
      name: registry-proxy-conf
    - mountPath: /tmp
      name: tmp
  priorityClassName: system-node-critical
  priority: 2000001000
  volumes:
  - hostPath:
      path: /etc/kubernetes/registry-proxy
      type: DirectoryOrCreate
    name: registry-proxy-conf
  - name: tmp
    emptyDir: {}
EOF

bb-unset-proxy

{{- else }}
# Remove static pod manifest and configs
rm -f /etc/kubernetes/manifests/registry-proxy.yaml
rm -rf /etc/kubernetes/registry-proxy
{{- end }}
