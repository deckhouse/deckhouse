{{- /*
# Copyright 2024 Flant JSC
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
*/}}
#!/bin/bash
set -Eeo pipefail
{{- $packagesProxy := .packagesProxy | default (dict) }}
{{- $candi := "candi/bashible/lib.sh.tpl" -}}
{{- $deckhouse := "/deckhouse/candi/bashible/lib.sh.tpl" -}}
{{- $lib := .Files.Get $deckhouse | default (.Files.Get $candi) -}}
{{- $ctx := . -}}
{{- tpl (printf `%s
{{ template "bb-minget" $ }}
{{ template "bb-discover-node-name" $ }}
{{- if eq $.runType "ClusterBootstrap" }}
{{ template "bb-d8-node-name" $ }}
{{- end }}` $lib) $ctx }}
export PACKAGES_PROXY_BOOTSTRAP_CLUSTER_UUID="{{ .clusterUUID | default "" }}"
export PACKAGES_PROXY_BOOTSTRAP_ADDRESSES="{{ .clusterMasterRPPBootstrapAddresses | join " " }}"
{{ if gt (len .clusterMasterKubeAPIEndpoints) 0 }}
export PACKAGES_PROXY_KUBE_APISERVER_ENDPOINTS="{{ .clusterMasterKubeAPIEndpoints | join "," }}"
{{ else }}
export PACKAGES_PROXY_TOKEN="{{ get $packagesProxy "token" | default "passthrough" }}"
export PACKAGES_PROXY_ADDRESSES="{{ .clusterMasterRPPAddresses | join "," }}"
{{ end }}
bb-minget-install
{{- /*
  Until installed on a joining node: nothing runs this script a second time, so giving up here
  is final. The first master is bootstrapped by the installer, over its own tunnel, and the
  installer reports a failure to someone who can act on it.
*/}}
bb-rpp-get-install{{ if ne .runType "ClusterBootstrap" }} 0{{ end }}
{{- if and (ne .nodeGroup.nodeType "Static") ( .nodeGroup.cloudProviderType )}}
  {{- $bootstrap_script_network := "" }}
  {{- with .nodeGroup.cloudProviderBootstrapNetworksPath }}
    {{- $bootstrap_script_network = $.Files.Get . }}
  {{- end }}
  {{- if not $bootstrap_script_network }}
    {{- $bootstrap_script_network = $.Files.Get (printf "deckhouse/candi/cloud-providers/%s/bashible/bootstrap-networks.sh.tpl" .nodeGroup.cloudProviderType) | default ($.Files.Get (printf "candi/cloud-providers/%s/bashible/bootstrap-networks.sh.tpl" .nodeGroup.cloudProviderType) ) }}
  {{- end }}
  {{- if $bootstrap_script_network }}
    {{- $bootstrap_script_network = regexReplaceAll "^#!/bin/bash\n" $bootstrap_script_network "" }}
    {{- tpl ($bootstrap_script_network) $ | nindent 0 }}
  {{- end }}
{{- end }}
{{ with .images.registrypackages }}
/opt/deckhouse/bin/rpp-get install "jq:{{ .jq }}" "curl:{{ .d8Curl }}" "tailLog:{{ .tailLog }}"
export PATH="/opt/deckhouse/bin:/usr/local/bin:$PATH"
{{- end }}
mkdir -p /var/lib/bashible
bb-discover-node-name
{{- if eq .runType "ClusterBootstrap" }}
{{- $bbniCandi := "candi/bashible/bb_node_ip.sh.tpl" }}
{{- $bbniDeckhouse := "/deckhouse/candi/bashible/bb_node_ip.sh.tpl" }}
{{- $bbni := .Files.Get $bbniDeckhouse | default (.Files.Get $bbniCandi) }}
(
{{- tpl $bbni . | nindent 0 }}
)
{{- tpl (.Files.Get "/deckhouse/candi/bashible/nodelet_install.sh.tpl" | default (.Files.Get "candi/bashible/nodelet_install.sh.tpl")) . | nindent 0 }}
{{- end }}
