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
  bb-flag-set astra-mic-daemon-reload || return 1
  bb-flag-set "$restart_flag"
}

astra_mic_remove_drop_in() {
  if [[ -e "$drop_in" || -L "$drop_in" ]]; then
    astra_mic_unit_changed || return 1
    rm -f -- "$drop_in"
  fi
}

astra_mic_read_ilev() {
  local listing label ilev ignored
  listing="$(LC_ALL=C pdp-ls -Md -- "$1")" || return 1
  # pdp-ls -M places the label after mode, link count, owner and group.
  read -r ignored ignored ignored ignored label ignored <<< "$listing"
  [[ "$label" == *:*:*:* ]] || return 1
  IFS=: read -r ignored ilev ignored <<< "$label"
  printf '%s\n' "$ilev"
}

astra_mic_prepare_drop_in_dir() {
  local ilev
  [[ "$mic_max_ilev" == 63 && ! -L "$drop_in_dir" ]] || return 0
  ilev="$(astra_mic_read_ilev "$drop_in_dir")" || return 0
  case "$ilev" in
    0|Low|$'\xd0\x9d\xd0\xb8\xd0\xb7\xd0\xba\xd0\xb8\xd0\xb9') ;;
    *) return 0 ;;
  esac

  # A low directory can prevent raising the integrity level of its children.
  # Merge the label on the directory itself; existing drop-ins keep their labels.
  pdpl-file -u 0:63:0:0 "$drop_in_dir" || bb-log-warning "Could not raise the integrity level of '$drop_in_dir'."
}

astra_mic_drop_in_is_usable() {
  local ilev
  [[ -f "$1" && ! -L "$1" ]] || return 1
  [[ "$mic_max_ilev" == 0 ]] && return 0
  ilev="$(astra_mic_read_ilev "$1")" || return 1
  # Astra can print the name of the maximum integrity label instead of its number.
  case "$ilev" in
    63) return 0 ;;
    High|$'\xd0\x92\xd1\x8b\xd1\x81\xd0\xbe\xd0\xba\xd0\xb8\xd0\xb9') [[ "$mic_max_ilev" == 63 ]] ;;
    *) return 1 ;;
  esac
}

astra_mic_prepare_drop_in_label() {
  astra_mic_drop_in_is_usable "$1" && return 0

  # A directory without iinh can create a low-integrity file even when its own level is 63.
  pdpl-file 0:63:0:0 "$1" && astra_mic_drop_in_is_usable "$1"
}

astra_mic_install_drop_in() (
  local candidate
  # Use a temporary file in the same directory to retain its label when renamed.
  candidate="$(mktemp -- "${drop_in}.XXXXXX")" || exit 1
  trap 'rm -f -- "$candidate"' EXIT
  printf '%s\n' "$drop_in_contents" > "$candidate" || exit 1
  chmod 0644 "$candidate" || exit 1

  if ! astra_mic_prepare_drop_in_label "$candidate" || ! cmp -s -- "$candidate" <(printf '%s\n' "$drop_in_contents"); then
    bb-log-warning "Skipping '$drop_in': could not verify the integrity label or contents of the new drop-in."
    if ! astra_mic_drop_in_is_usable "$drop_in"; then
      astra_mic_remove_drop_in || exit 1
    fi
    exit 0
  fi

  astra_mic_unit_changed || exit 1
  mv -fT -- "$candidate" "$drop_in"
)

# On Astra 1.8.3 and 1.8.5, systemd caps the service integrity level at the
# drop-in file's level, which can be 0. Enable the label starting with Astra 1.8.7.
enable_astra_mic_label=no
if [[ -r /etc/astra_version ]]; then
  astra_version="$(< /etc/astra_version)"
  if dpkg --validate-version "$astra_version" && dpkg --compare-versions "$astra_version" ge 1.8.7; then
    enable_astra_mic_label=yes
  fi
fi

mic_max_ilev=""
if [[ -r /sys/module/parsec/parameters/max_ilev ]]; then
  mic_max_ilev="$(< /sys/module/parsec/parameters/max_ilev)"
fi
drop_in_contents=$'[Service]\nPDPLabel=0:63:0'

for service in kubelet containerd-deckhouse; do
  drop_in_dir="/etc/systemd/system/${service}.service.d"
  drop_in="${drop_in_dir}/20-deckhouse-astra-mic.conf"
  restart_flag="${service%-deckhouse}-need-restart"

  if [[ "$enable_astra_mic_label" != yes ]]; then
    astra_mic_remove_drop_in || exit 1
    continue
  fi

  {{- if not (or (eq .cri "Containerd") (eq .cri "ContainerdV2")) }}
  if [[ "$service" == containerd-deckhouse ]]; then
    continue
  fi
  {{- end }}

  if astra_mic_drop_in_is_usable "$drop_in" && cmp -s -- "$drop_in" <(printf '%s\n' "$drop_in_contents"); then
    continue
  fi

  mkdir -p -- "$drop_in_dir" || exit 1
  astra_mic_prepare_drop_in_dir
  astra_mic_install_drop_in || exit 1
done

if bb-flag? astra-mic-daemon-reload; then
  systemctl daemon-reload || exit 1
  bb-flag-unset astra-mic-daemon-reload
fi
