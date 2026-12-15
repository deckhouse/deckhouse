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

{{- if or ( eq .cri "Containerd") ( eq .cri "ContainerdV2") }}

__sec_start=$(date +%s.%N)
__sec() {
  local now dur
  now=$(date +%s.%N)
  dur=$(awk -v s="$__sec_start" -v e="$now" 'BEGIN{printf "%.3f", e-s}')
  echo "[bashible-timing] step=031_install_containerd.sh section=$1 dur=${dur}s"
  __sec_start=$now
}

bb-event-on 'bb-package-installed' 'post-install'

# This handler triggered by 'bb-event-fire "bb-package-installed" "${PACKAGE}"'
# All arguments (except the event name, i.e. 'bb-package-installed')
# passed to the bb-event-fire() function are passed to the post-install() function.
# This means that the post-install() function is called with an argument
# containing the name of the installed package, which is used in the logic below.
#
# For example:
# - 'post-install containerd'
# - 'post-install crictl'

post-install() {
  local PACKAGE="$1"

  if [[ "${PACKAGE}" == "containerd" ]]; then
    systemctl daemon-reload
    systemctl enable containerd-deckhouse.service
    bb-flag-set containerd-need-restart
  fi

  if [[ "${PACKAGE}" == "selinux-policy" ]]; then
    bb-log-info "Setting reboot flag due to selinux-policy installation"
    bb-flag-set reboot
  fi
}

cntrd_safe_output() {
  local out rc=0
  out="$("$@")" || rc=$?
  if [ "$rc" -ne 0 ] || [ -z "$out" ]; then
    bb-log-warning "'$*' produced no usable output (exit code $rc)"
    return 1
  fi
  printf '%s' "$out"
}

cntrd_version_change_check() {
  local cur target version_output
  target={{ if eq .cri "ContainerdV2" }}2{{ else }}1{{ end }}

  if ! version_output="$(cntrd_safe_output containerd --version)"; then
    bb-log-error "Cannot determine the installed containerd version, refusing to continue"
    exit 1
  fi

  local -a fields
  read -r -a fields <<< "$version_output"
  cur="${fields[2]:-}"
  cur="${cur#v}"     # v1.7.34 -> 1.7.34
  cur="${cur%%.*}"   # 1.7.34  -> 1

  if [[ ! "$cur" =~ ^[0-9]+$ ]]; then
    bb-log-error "Cannot parse the containerd version from '${version_output}', refusing to continue"
    exit 1
  fi

  if [ "$cur" != "$target" ]; then
    bb-flag-set cntrd-major-version-changed
    bb-deckhouse-get-disruptive-update-approval
  fi
}

command -v containerd &>/dev/null && cntrd_version_change_check

{{- $integrityEditions := list "CSE" }}
{{- if and (eq .cri "ContainerdV2") (has .deckhouse.edition $integrityEditions) }}
cntrd_integrity_migration_check() {
  local migrated_marker="/var/lib/containerd/.cntrd-integrity-migrated"
  [ -f "$migrated_marker" ] && return 0

  local version_output help_output
  if ! version_output="$(cntrd_safe_output containerd --version)" ||
     ! help_output="$(cntrd_safe_output containerd --help)"; then
    bb-log-error "Cannot determine containerd integrity-check support, refusing to continue"
    exit 1
  fi

  if [[ "$version_output" == *'+integrity.'* || "$help_output" == *'--integrity-check-interval'* ]]; then
    [ -d /var/lib/containerd ] && touch "$migrated_marker"
    return 0
  fi

  bb-log-info "Switching to containerd with integrity checks, containerd state wipe is required"
  bb-flag-set cntrd-integrity-migration-required
  bb-deckhouse-get-disruptive-update-approval
}

command -v containerd &>/dev/null && cntrd_integrity_migration_check

if bb-flag? cntrd-integrity-migration-required; then
  bb-log-info "Pre-installing local image packages before containerd state wipe"
  if ! bb-flag? cntrd-major-version-changed; then
    bb-flag-set cntrd-integrity-restore-kubelet
  fi
  bb-package-install "pause:{{ $.images.registrypackages.pause }}"
  bb-package-install "kubernetes-api-proxy:{{ $.images.registrypackages.kubernetesApiProxy }}"
  bb-package-install "registry-proxy:{{ $.images.registrypackages.registryProxy }}"
fi
{{- end }}

if bb-is-distro-like? "rhel"; then
  if bb-dnf-package? "selinux-policy"; then
    if ! bb-dnf-package? "container-selinux"; then
      bb-log-info "Installing container-selinux"
      bb-dnf-install "container-selinux"
    fi
  else
    bb-log-info "Installing selinux-policy and container-selinux"
    bb-dnf-install "selinux-policy"
    bb-dnf-install "container-selinux"
  fi
fi

{{- $containerd := "containerd1736"}}
{{- if eq .cri "ContainerdV2" }}
  {{- $containerd = "containerd2210" }}
bb-package-install "erofs:{{ .images.registrypackages.erofs }}" "cryptsetup:{{ .images.registrypackages.cryptsetup }}"
{{- end }}

# Block on the packages this step needs (prefetched by 001_prefetch_registry_packages).
# If the prefetch never ran or timed out, bb-package-install below will fetch inline.
bb-rpp-wait-fetched "containerd" "{{ index $.images.registrypackages $containerd }}" || true
bb-rpp-wait-fetched "crictl" "{{ index .images.registrypackages (printf "crictl%s" (.kubernetesVersion | replace "." "")) | toString }}" || true
bb-rpp-wait-fetched "toml-merge" "{{ .images.registrypackages.tomlMerge01 }}" || true
__sec wait_prefetch

bb-package-install "containerd:{{- index $.images.registrypackages $containerd }}" "crictl:{{ index .images.registrypackages (printf "crictl%s" (.kubernetesVersion | replace "." "")) | toString }}" "toml-merge:{{ .images.registrypackages.tomlMerge01 }}"
__sec pkg_install
{{- end }}
