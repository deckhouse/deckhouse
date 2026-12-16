# Copyright 2025 Flant JSC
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

{{- if or ( eq .cri "Containerd") ( eq .cri "ContainerdV2") }}

auditctl_available=false
audit_rules_immutable=false
if command -v auditctl &>/dev/null; then
  auditctl_available=true
  if audit_status="$(LC_ALL=C auditctl -s 2>/dev/null)" &&
     grep -Eq '^enabled[[:blank:]]+2[[:space:]]*$' <<< "$audit_status"; then
    audit_rules_immutable=true
  fi
fi

_reload_audit_rules() {
  if ! command -v augenrules &>/dev/null; then
    bb-log-info "augenrules is not installed, skipping audit rule reload"
    return
  fi

  if "$audit_rules_immutable"; then
    if ! augenrules; then
      bb-log-warning "Failed to regenerate /etc/audit/audit.rules"
    fi
    bb-log-warning "Audit rules are immutable, files in /etc/audit/rules.d are synchronized, loading into the kernel was skipped"
    return
  fi

  local attempt
  for attempt in 1 2 3; do
    if augenrules --load; then
      bb-flag-unset auditd-need-reload
      return
    fi
    if [[ "$attempt" != 3 ]]; then
      sleep 1
    fi
  done
  bb-log-warning "Failed to load audit rules after 3 attempts, will retry on the next full Bashible run, see journalctl -t auditctl"
}

_on_audit_rules_changed() {
  bb-flag-set auditd-need-reload
}

if [ -d /etc/audit/rules.d ]; then
  bb-event-on 'bb-sync-file-changed' '_on_audit_rules_changed'
  bb-sync-file /etc/audit/rules.d/containerd-deckhouse.rules - << "EOF"

# exclude containerd internal operations such as image unpacking and others. A large number of operations can create a heavy load on auditd.
-a never,exit -F dir=/var/lib/containerd -F exe=/opt/deckhouse/bin/containerd
# exclude runc internal operations such as image unpacking and others. A large number of operations can create a heavy load on auditd.
-a never,exit -F dir=/var/lib/containerd -F exe=/opt/deckhouse/bin/runc
# watch containerd config changes
-w /etc/containerd/config.toml -p wa -k containerd
# record containerd binary exec
-a always,exit -F arch=b64 -S execve -F path=/opt/deckhouse/bin/containerd -k containerd
# detect data modifications
-a always,exit -F arch=b64 -F dir=/var/lib/containerd -F perm=w -k containerd
# watch containerd binary modifications
-w /opt/deckhouse/bin/containerd -p wa -k containerd
# watch runc binary modifications
-w /opt/deckhouse/bin/runc -p wa -k containerd

EOF
  bb-sync-file /etc/audit/rules.d/z99-deckhouse.rules - << "EOF"
-b 65536
EOF
  if bb-flag? auditd-need-reload; then
    _reload_audit_rules
  fi
fi
if ! "$auditctl_available"; then
  bb-log-info "auditctl is not installed, skipping backlog configuration"
elif ! "$audit_rules_immutable"; then
  auditctl -b 65536 || bb-log-warning "Failed to configure auditctl backlog, continuing with defaults"
fi

{{- end }}
