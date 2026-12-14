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

{{- $containerdV2 := eq .cri "ContainerdV2" }}
{{- $integrityRequested := and $containerdV2 (.nodeGroup).containerdIntegrityEnabled }}
{{- $cseIntegrity := and $containerdV2 (eq .deckhouse.edition "CSE") }}
{{- /* dhctl bootstrap can select the integrity package without an edition. */}}
{{- $checkIntegrityTransition := or $integrityRequested (has .deckhouse.edition (list "EE" "FE")) }}
{{- $enableFlag := "cntrd-integrity-enabling" }}
{{- $disableFlag := "cntrd-integrity-disabling" }}

{{- if $checkIntegrityTransition }}
cntrd_installed_variant() {
  local binary=/opt/deckhouse/bin/containerd
  local version_output

  if [ ! -x "${binary}" ]; then
    echo absent
    return
  fi

  if ! version_output="$("${binary}" --version)" || [ -z "${version_output}" ]; then
    bb-log-error "Cannot determine installed containerd integrity support"
    return 1
  fi

  if [[ "${version_output}" == *'+integrity.'* ]]; then
    echo integrity
  else
    echo ordinary
  fi
}

installed_variant="$(cntrd_installed_variant)"

{{- if not $containerdV2 }}
if [ "${installed_variant}" = integrity ] ||
   bb-flag? {{ $enableFlag }} || bb-flag? {{ $disableFlag }}; then
  bb-log-error "Disable integrity on ContainerdV2 before changing the CRI"
  exit 1
fi
{{- end }}
{{- end }}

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

# Still an event handler, because bb-dnf-install fires the same event and selinux-policy
# below comes from dnf, not from rpp-get. What containerd used to do here now sits at its
# own install, where the result file says plainly whether anything changed.
post-install() {
  local PACKAGE="$1"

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
  target={{ if $containerdV2 }}2{{ else }}1{{ end }}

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

  if [ "${cur}" = "${target}" ]; then
    return 0
  fi
{{- if $integrityRequested }}
  bb-log-error "Upgrade to ordinary ContainerdV2 before enabling integrity"
  exit 1
{{- else }}
  bb-flag-set cntrd-major-version-changed
  bb-deckhouse-get-disruptive-update-approval
{{- end }}
}

{{- if or $integrityRequested $cseIntegrity }}
cntrd_check_integrity_prerequisites() {
  local variant="${1}"
  local store_entry=

  if [ "${variant}" = absent ]; then
    if [ -d /var/lib/containerd ]; then
      store_entry="$(find /var/lib/containerd -mindepth 1 -print -quit)"
    fi
    if [ "${FIRST_BASHIBLE_RUN}" != yes ] || [ -n "${store_entry}" ]; then
      bb-log-error "Integrity requires ContainerdV2 or a clean bootstrap"
      return 1
    fi
  fi

  if [ "${variant}" != integrity ] &&
     { ! modprobe -q dm_verity || [ ! -c /dev/mapper/control ]; }; then
    bb-log-error "Containerd integrity requires dm-verity and device mapper"
    return 1
  fi
}
{{- end }}

{{- if $cseIntegrity }}
cntrd_integrity_migration_check() {
  local migrated_marker="/var/lib/containerd/.cntrd-integrity-migrated"
  [ -f "$migrated_marker" ] && return 0

  local help_output
  if ! help_output="$(cntrd_safe_output containerd --help)"; then
    bb-log-error "Cannot determine containerd integrity-check support, refusing to continue"
    exit 1
  fi

  if [[ "$help_output" == *'--integrity-check-interval'* ]]; then
    [ -d /var/lib/containerd ] && touch "$migrated_marker"
    return 0
  fi

  cntrd_check_integrity_prerequisites ordinary
  bb-log-info "Switching to containerd with integrity checks, containerd state wipe is required"
  bb-flag-set cntrd-integrity-migration-required
}

if command -v containerd &>/dev/null; then
  cntrd_integrity_migration_check
else
  cntrd_check_integrity_prerequisites absent
fi
{{- end }}

command -v containerd &>/dev/null && cntrd_version_change_check

{{- if $cseIntegrity }}

if bb-flag? cntrd-integrity-migration-required; then
  bb-deckhouse-get-disruptive-update-approval
  bb-log-info "Pre-installing local image packages before containerd state wipe"
  if ! bb-flag? cntrd-major-version-changed; then
    bb-flag-set cntrd-integrity-restore-kubelet
  fi
  rpp-get install \
    "pause:{{ $.images.registrypackages.pause }}" \
    "kubernetes-api-proxy:{{ $.images.registrypackages.kubernetesApiProxy }}" \
    "registry-proxy:{{ $.images.registrypackages.registryProxy }}"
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
{{- if $containerdV2 }}
  {{- $containerd = "containerd2210" }}
  {{- if $integrityRequested }}
    {{- $containerd = "containerdIntegrity2210" }}
  {{- end }}
rpp-get install "erofs:{{ .images.registrypackages.erofs }}" "cryptsetup:{{ .images.registrypackages.cryptsetup }}"
{{- end }}

# Block on the packages this step needs (prefetched by 001_prefetch_registry_packages).
# If the prefetch never ran or timed out, rpp-get below will fetch inline.
bb-rpp-wait-fetched "containerd" "{{ index $.images.registrypackages $containerd }}" || true
bb-rpp-wait-fetched "crictl" "{{ index .images.registrypackages (printf "crictl%s" (.kubernetesVersion | replace "." "")) | toString }}" || true
bb-rpp-wait-fetched "toml-merge" "{{ .images.registrypackages.tomlMerge01 }}" || true
__sec wait_prefetch

{{- if and $containerdV2 $checkIntegrityTransition }}
{{- $targetVariant := "ordinary" }}
{{- $transitionFlag := $disableFlag }}
{{- if $integrityRequested }}
{{- $targetVariant = "integrity" }}
{{- $transitionFlag = $enableFlag }}
if bb-flag? {{ $disableFlag }}; then
  bb-log-error "Finish disabling integrity before enabling it again"
  exit 1
fi

if bb-flag? cntrd-major-version-changed || bb-flag? cntrd-integrity-migration-required; then
  bb-log-error "Finish the containerd migration before enabling integrity"
  exit 1
fi

cntrd_check_integrity_prerequisites "${installed_variant}"
{{- else }}
if bb-flag? {{ $enableFlag }}; then
  bb-log-error "Finish enabling integrity before disabling it"
  exit 1
fi
{{- end }}

# Switching the package on an existing node requires disruption approval.
if [ "${installed_variant}" != absent ] && [ "${installed_variant}" != {{ $targetVariant }} ]; then
  if [ "${FIRST_BASHIBLE_RUN}" = yes ]; then
    bb-log-error "Cannot switch an existing containerd during bootstrap"
    exit 1
  fi
  bb-deckhouse-get-disruptive-update-approval
  bb-flag-set {{ $transitionFlag }}
  bb-flag-set containerd-need-restart
fi
if bb-flag? {{ $transitionFlag }}; then
  bb-curl-helper-patch-node-metadata "$(bb-d8-node-name)" labels \
    node.deckhouse.io/cri-integrity=in-progress
fi
{{- end }}

containerd_result="$(mktemp)"
rpp-get install --result "${containerd_result}" "containerd:{{- index $.images.registrypackages $containerd }}" "crictl:{{ index .images.registrypackages (printf "crictl%s" (.kubernetesVersion | replace "." "")) | toString }}" "toml-merge:{{ .images.registrypackages.tomlMerge01 }}"

# --result lists only what rpp-get changed, so the unit is reloaded and the restart flag
# raised on an actual containerd upgrade rather than on every bashible pass.
if grep -q '^installed containerd$' "${containerd_result}"; then
  systemctl daemon-reload
  systemctl enable containerd-deckhouse.service
  bb-flag-set containerd-need-restart
fi
rm -f "${containerd_result}"
__sec pkg_install
{{- end }}
