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

if [[ "$(bb-is-bundle)" != astra ]]; then
  exit 0
fi

astra_mic_unit_changed() {
  systemd_reload_needed=yes
  bb-flag-set "$restart_flag"
}

systemd_reload_needed=no
bb-event-on 'bb-sync-file-changed' astra_mic_unit_changed

# On Astra 1.8.3 and 1.8.5, systemd caps the service integrity level at the
# drop-in file's level, which can be 0. Enable the label starting with Astra 1.8.7.
enable_astra_mic_label=no
if [[ -r /etc/astra_version ]]; then
  astra_version="$(< /etc/astra_version)"
  if dpkg --validate-version "$astra_version" && dpkg --compare-versions "$astra_version" ge 1.8.7; then
    enable_astra_mic_label=yes
  fi
fi

for service in kubelet containerd-deckhouse; do
  drop_in_dir="/etc/systemd/system/${service}.service.d"
  drop_in="${drop_in_dir}/20-deckhouse-astra-mic.conf"
  restart_flag="${service%-deckhouse}-need-restart"

  if [[ "$enable_astra_mic_label" != yes ]]; then
    if [[ -e "$drop_in" || -L "$drop_in" ]]; then
      rm -f -- "$drop_in" || exit 1
      astra_mic_unit_changed
    fi
    continue
  fi

  {{- if not (or (eq .cri "Containerd") (eq .cri "ContainerdV2")) }}
  if [[ "$service" == containerd-deckhouse ]]; then
    continue
  fi
  {{- end }}

  mkdir -p "$drop_in_dir"
  # Astra 1.8.7 accepts this label with MIC disabled and can lower the effective level.
  bb-sync-file "$drop_in" - <<'EOF'
[Service]
PDPLabel=0:63:0
EOF
done

if [[ "$systemd_reload_needed" == yes ]]; then
  systemctl daemon-reload
fi
