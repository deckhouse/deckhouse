# Copyright 2026 Flant JSC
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

{{- $integrityRequested := (.nodeGroup).containerdIntegrityEnabled }}
{{- if and (eq .runType "Normal") (eq .cri "ContainerdV2") (or $integrityRequested (has .deckhouse.edition (list "EE" "FE"))) }}
{{- $transitionFlag := "cntrd-integrity-disabling" }}
{{- $nodeLabel := "node.deckhouse.io/cri-integrity-" }}
{{- if $integrityRequested }}
  {{- $transitionFlag = "cntrd-integrity-enabling" }}
  {{- $nodeLabel = "node.deckhouse.io/cri-integrity=enabled" }}
{{- end }}

transition_pending=no
if bb-flag? {{ $transitionFlag }}; then
  transition_pending=yes
else
{{- if $integrityRequested }}
  # A clean bootstrap has no transition flag. Check the installed binary
  # before labeling nodes that may still be waiting for replacement.
  version_output="$(/opt/deckhouse/bin/containerd --version)"
  [[ "${version_output}" == *'+integrity.'* ]] || exit 0
{{- else }}
  exit 0
{{- end }}
fi

socket=/run/containerd/containerd.sock
crictl --runtime-endpoint="unix://${socket}" info >/dev/null

if [ "${transition_pending}" = yes ]; then
  migration_label=io.deckhouse.integrity.layers-migrated
{{- if $integrityRequested }}
  bb-log-info "Waiting for integrity migration in containerd namespace k8s.io"
  until timeout 60 ctr --address "${socket}" namespaces ls |
    awk -v expected="${migration_label}=true" '
      $1 == "k8s.io" {
        sub(/^[[:blank:]]*k8s[.]io[[:blank:]]+/, "")
        sub(/[[:blank:]]+$/, "")
        count = split($0, labels, ",")
        for (i = 1; i <= count; i++) {
          if (labels[i] == expected) found = 1
        }
      }
      END { exit !found }
    '; do
    sleep 10
  done
{{- else }}
  # A subsequent enable must wait for a fresh migration.
  namespaces="$(timeout 60 ctr --address "${socket}" namespaces ls -q)"
  if grep -qxF k8s.io <<< "${namespaces}"; then
    timeout 60 ctr --address "${socket}" namespaces label k8s.io "${migration_label}="
  fi
{{- end }}
  bb-flag-set reboot
fi

bb-curl-helper-patch-node-metadata "$(bb-d8-node-name)" labels "{{ $nodeLabel }}"
bb-flag-unset {{ $transitionFlag }}
{{- end }}
