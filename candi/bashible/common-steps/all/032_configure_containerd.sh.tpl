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
_on_containerd_config_changed() {
  bb-flag-set containerd-need-restart
}


migrate() {
  bb-log-info "Starting containerd migration"
  systemctl stop kubelet.service
  bb-flag-set kubelet-need-restart
  crictl ps -q | xargs -r crictl stop -t 0 && crictl ps -a -q | xargs -r crictl rm -f
  systemctl stop containerd-deckhouse.service
  for i in $(mount | grep -E '/var/lib/containerd/[^[:space:]]+' | cut -d " " -f3); do umount $i; done
  if [ -d /var/lib/containerd/io.containerd.snapshotter.v1.erofs ]; then
    chattr -i /var/lib/containerd/io.containerd.snapshotter.v1.erofs/snapshots/*/layer.erofs
  fi
  rm -rf /var/lib/containerd/*
  bb-flag-set containerd-need-restart
  bb-flag-set need-local-images-import
  bb-flag-set reboot
  bb-flag-unset cntrd-major-version-changed
  bb-flag-unset cntrd-integrity-migration-required
  bb-flag-unset disruption
  bb-log-info "Finished containerd migration"
}

bb-event-on 'containerd-config-file-changed' '_on_containerd_config_changed'

  {{- $max_concurrent_downloads := 8 }}
  {{- if hasKey .nodeGroup.cri "containerd" }}
    {{- $max_concurrent_downloads = .nodeGroup.cri.containerd.maxConcurrentDownloads | default $max_concurrent_downloads }}
  {{- end }}

  {{- $sandbox_image := "registry.k8s.io/pause:3.2" }}
  {{- if (((.images).registrypackages).pause) }}
    {{ $sandbox_image = "deckhouse.local/images:pause" }}
  {{- end }}

  {{- if and .nodeGroup.gpu (ne .deckhouse.edition "CSE") }}
# The containerd default runtime is resolved at run time, not at template time. The
# NVIDIA Container Toolkit is an external prerequisite of a GPU node and may simply be
# absent: pointing default_runtime_name at a runtime whose BinaryName does not exist
# breaks EVERY container on the node (CNI, storage, all DaemonSets), not only the GPU
# workloads. The deprecated in-core GPU path must not be able to take the whole node
# down, so the default runtime falls back to runc while the toolkit is missing.
containerd_default_runtime="nvidia"
if ! command -v /usr/bin/nvidia-container-runtime >/dev/null 2>&1; then
  containerd_default_runtime="runc"
  bb-log-error "/usr/bin/nvidia-container-runtime is not installed, keeping 'runc' as the containerd default runtime. GPU workloads will NOT work on this node until NVIDIA Container Toolkit is installed; general purpose containers keep working."
fi

# net.core.bpf_jit_harden must be relaxed to 1 on a GPU node, otherwise
# nvidia-container-cli fails and GPU pods end up in CreateContainerError.
# https://github.com/NVIDIA/nvidia-container-toolkit/issues/117#issuecomment-1758781872
#
# The value is persisted in our own drop-in instead of editing distro files in place:
# they may be absent, and the value may be set in a different file. The "zz" prefix
# only orders our file last WITHIN /etc/sysctl.d - it says nothing about the other
# sysctl sources, see the /etc/sysctl.conf fixup below.
bb-sync-file /etc/sysctl.d/99-zz-nvidia-bpf-jit-harden.conf - <<< "net.core.bpf_jit_harden = 1"

# procps applies /etc/sysctl.conf AFTER all the drop-in directories, so a value set
# there overrides the drop-in above on every `sysctl --system`. RED OS ships
# `net.core.bpf_jit_harden = 2` exactly in /etc/sysctl.conf, hence this in-place
# fixup. It only rewrites an explicit `= 2` assignment (idempotent, and a no-op when
# the file or the setting is absent) and must never fail the step.
if [ -f /etc/sysctl.conf ] && grep -qE '^[[:space:]]*net\.core\.bpf_jit_harden[[:space:]]*=[[:space:]]*2[[:space:]]*$' /etc/sysctl.conf; then
  sed -i -E 's/^([[:space:]]*net\.core\.bpf_jit_harden[[:space:]]*=[[:space:]]*)2[[:space:]]*$/\11/' /etc/sysctl.conf \
    || bb-log-warning "Failed to relax net.core.bpf_jit_harden in /etc/sysctl.conf. GPU containers may fail to start after 'sysctl --system'."
fi
  {{- else }}
# Not a GPU NodeGroup, or the edition is CSE. The assignment is not optional: both
# deckhouse.toml heredocs below interpolate this variable, and an unset one would render
# an empty default_runtime_name and break every container on the node.
containerd_default_runtime="runc"
  {{- end }}

systemd_cgroup=true
# Overriding cgroup type from external config file
if [ -f /var/lib/bashible/cgroup_config ] && [ "$(cat /var/lib/bashible/cgroup_config)" == "cgroupfs" ]; then
  systemd_cgroup=false
fi


{{- if eq .cri "ContainerdV2" }}
# generated using `containerd config migrate` by containerd version `containerd containerd.io 2.0.4 1a43cb6a1035441f9aca8f5666a9b3ef9e70ab20`
bb-sync-file /etc/containerd/deckhouse.toml - << EOF
version = 3
imports = ['/etc/containerd/conf2.d/*.toml']
root = "/var/lib/containerd"
state = "/run/containerd"
plugin_dir = ""
disabled_plugins = []
required_plugins = ["io.containerd.snapshotter.v1.erofs"]
oom_score = 0

[grpc]
  address = "/run/containerd/containerd.sock"
  tcp_address = ""
  tcp_tls_cert = ""
  tcp_tls_key = ""
  uid = 0
  gid = 0
  max_recv_message_size = 16777216
  max_send_message_size = 16777216

[ttrpc]
  address = ""
  uid = 0
  gid = 0

[debug]
  address = ""
  uid = 0
  gid = 0
  level = ""

[metrics]
  address = ""
  grpc_histogram = false

[plugins]
  [plugins.'io.containerd.cri.v1.images']
    snapshotter = "erofs"
    disable_snapshot_annotations = true
    discard_unpacked_layers = true
    max_concurrent_downloads = {{ $max_concurrent_downloads }}
    image_pull_with_sync_fs = false
    image_pull_progress_timeout = '5m0s'
    stats_collect_period = 10

    [plugins.'io.containerd.cri.v1.images'.pinned_images]
      sandbox = {{ $sandbox_image | quote }}

    [plugins.'io.containerd.cri.v1.images'.registry]
      config_path = "/etc/containerd/registry.d"

    [plugins.'io.containerd.cri.v1.images'.image_decryption]
      key_model = ''

  [plugins.'io.containerd.cri.v1.runtime']
    enable_selinux = false
    selinux_category_range = 1024
    max_container_log_line_size = 16384
    disable_apparmor = false
    restrict_oom_score_adj = false
    disable_proc_mount = false
    unset_seccomp_profile = ""
    tolerate_missing_hugetlb_controller = true
    disable_hugetlb_controller = true
    device_ownership_from_security_context = true
    ignore_image_defined_volumes = false
    netns_mounts_under_state_dir = false
    enable_unprivileged_ports = true
    enable_unprivileged_icmp = true
    enable_cdi = true
    cdi_spec_dirs = ['/etc/cdi', '/var/run/cdi']
    drain_exec_sync_io_timeout = '0s'
    ignore_deprecation_warnings = []
    [plugins.'io.containerd.cri.v1.runtime'.containerd]
      default_runtime_name = "${containerd_default_runtime}"
      ignore_blockio_not_enabled_errors = false
      ignore_rdt_not_enabled_errors = false
  {{- if and .nodeGroup.gpu (ne .deckhouse.edition "CSE") }}
      [plugins.'io.containerd.cri.v1.runtime'.containerd.runtimes]
        [plugins.'io.containerd.cri.v1.runtime'.containerd.runtimes.nvidia]
          privileged_without_host_devices = false
          runtime_engine = ""
          runtime_root = ""
          runtime_type = "io.containerd.runc.v2"
          [plugins.'io.containerd.cri.v1.runtime'.containerd.runtimes.nvidia.options]
            BinaryName = "/usr/bin/nvidia-container-runtime"
            SystemdCgroup = ${systemd_cgroup}
  {{ end }}
        [plugins.'io.containerd.cri.v1.runtime'.containerd.runtimes.runc]
          runtime_type = 'io.containerd.runc.v2'
          runtime_path = ''
          pod_annotations = []
          container_annotations = []
          privileged_without_host_devices = false
          privileged_without_host_devices_all_devices_allowed = false
          base_runtime_spec = ''
          cni_conf_dir = ''
          cni_max_conf_num = 0
          sandboxer = 'podsandbox'
          io_type = ''

          [plugins.'io.containerd.cri.v1.runtime'.containerd.runtimes.runc.options]
            BinaryName = ''
            CriuImagePath = ''
            CriuWorkPath = ''
            IoGid = 0
            IoUid = 0
            NoNewKeyring = false
            Root = ''
            ShimCgroup = ''
            SystemdCgroup = ${systemd_cgroup}
    [plugins.'io.containerd.cri.v1.runtime'.cni]
      bin_dirs = ['/opt/cni/bin']
      conf_dir = '/etc/cni/net.d'
      max_conf_num = 1
      setup_serially = false
      conf_template = ''
      ip_pref = ''
      use_internal_loopback = false

  [plugins.'io.containerd.differ.v1.erofs']
    mkfs_options = []

  [plugins.'io.containerd.gc.v1.scheduler']
    pause_threshold = 0.02
    deletion_threshold = 0
    mutation_threshold = 100
    schedule_delay = '0s'
    startup_delay = '100ms'

  [plugins."io.containerd.grpc.v1.cri"]
    disable_tcp_service = true
    stream_server_address = "127.0.0.1"
    stream_server_port = "0"
    stream_idle_timeout = "4h0m0s"
    enable_tls_streaming = false

    [plugins."io.containerd.grpc.v1.cri".x509_key_pair_streaming]
      tls_cert_file = ""
      tls_key_file = ""

  [plugins."io.containerd.internal.v1.opt"]
    path = "/opt/containerd"

  [plugins.'io.containerd.metadata.v1.bolt']
    content_sharing_policy = 'shared'
    no_sync = false

  [plugins.'io.containerd.monitor.container.v1.restart']
    interval = "10s"

  [plugins.'io.containerd.monitor.task.v1.cgroups']
    no_prometheus = false

  [plugins."io.containerd.runtime.v2.task"]
    platforms = ["linux/amd64"]

  [plugins.'io.containerd.service.v1.diff-service']
    default = ['erofs']
    sync_fs = false

  [plugins.'io.containerd.service.v1.tasks-service']
    blockio_config_file = ''
    rdt_config_file = ''

  [plugins.'io.containerd.shim.v1.manager']
    env = []

  [plugins.'io.containerd.snapshotter.v1.erofs']
    root_path = ''
    ovl_mount_options = []

  [plugins.'io.containerd.transfer.v1.local']
    max_concurrent_downloads = {{ $max_concurrent_downloads }}
    concurrent_layer_fetch_buffer = 0
    max_concurrent_uploaded_layers = 3
    check_platform_supported = false
    config_path = ''

[cgroup]
  path = ""

[timeouts]
  'io.containerd.timeout.bolt.open' = '0s'
  'io.containerd.timeout.cri.defercleanup' = '1m0s'
  'io.containerd.timeout.metrics.shimstats' = '2s'
  "io.containerd.timeout.shim.cleanup" = "5s"
  "io.containerd.timeout.shim.load" = "5s"
  "io.containerd.timeout.shim.shutdown" = "3s"
  "io.containerd.timeout.task.state" = "2s"
EOF

{{- end }}

{{- if eq .cri "Containerd" }}
# generated using `containerd config default` by containerd version `containerd containerd.io 1.4.3 269548fa27e0089a8b8278fc4fc781d7f65a939b`
bb-sync-file /etc/containerd/deckhouse.toml - << EOF
version = 2
root = "/var/lib/containerd"
state = "/run/containerd"
plugin_dir = ""
disabled_plugins = []
required_plugins = []
oom_score = 0
[grpc]
  address = "/run/containerd/containerd.sock"
  tcp_address = ""
  tcp_tls_cert = ""
  tcp_tls_key = ""
  uid = 0
  gid = 0
  max_recv_message_size = 16777216
  max_send_message_size = 16777216
[ttrpc]
  address = ""
  uid = 0
  gid = 0
[debug]
  address = ""
  uid = 0
  gid = 0
  level = ""
[metrics]
  address = ""
  grpc_histogram = false
[cgroup]
  path = ""
[timeouts]
  "io.containerd.timeout.shim.cleanup" = "5s"
  "io.containerd.timeout.shim.load" = "5s"
  "io.containerd.timeout.shim.shutdown" = "3s"
  "io.containerd.timeout.task.state" = "2s"
[plugins]
  [plugins."io.containerd.gc.v1.scheduler"]
    pause_threshold = 0.02
    deletion_threshold = 0
    mutation_threshold = 100
    schedule_delay = "0s"
    startup_delay = "100ms"
  [plugins."io.containerd.grpc.v1.cri"]
    disable_tcp_service = true
    stream_server_address = "127.0.0.1"
    stream_server_port = "0"
    stream_idle_timeout = "4h0m0s"
    enable_selinux = false
    selinux_category_range = 1024
    sandbox_image = {{ $sandbox_image | quote }}
    stats_collect_period = 10
    systemd_cgroup = false
    enable_tls_streaming = false
    max_container_log_line_size = 16384
    disable_cgroup = false
    disable_apparmor = false
    restrict_oom_score_adj = false
    max_concurrent_downloads = {{ $max_concurrent_downloads }}
    disable_proc_mount = false
    unset_seccomp_profile = ""
    tolerate_missing_hugetlb_controller = true
    disable_hugetlb_controller = true
    ignore_image_defined_volumes = false
    device_ownership_from_security_context = true
    enable_cdi = true
    cdi_spec_dirs = ['/etc/cdi', '/var/run/cdi']
    [plugins."io.containerd.grpc.v1.cri".containerd]
      snapshotter = "overlayfs"
      default_runtime_name = "${containerd_default_runtime}"
      no_pivot = false
      disable_snapshot_annotations = true
      discard_unpacked_layers = true
      [plugins."io.containerd.grpc.v1.cri".containerd.default_runtime]
        runtime_type = ""
        runtime_engine = ""
        runtime_root = ""
        privileged_without_host_devices = false
        base_runtime_spec = ""
      [plugins."io.containerd.grpc.v1.cri".containerd.untrusted_workload_runtime]
        runtime_type = ""
        runtime_engine = ""
        runtime_root = ""
        privileged_without_host_devices = false
        base_runtime_spec = ""
      [plugins."io.containerd.grpc.v1.cri".containerd.runtimes]
        [plugins."io.containerd.grpc.v1.cri".containerd.runtimes.runc]
          runtime_type = "io.containerd.runc.v2"
          runtime_engine = ""
          runtime_root = ""
          privileged_without_host_devices = false
          base_runtime_spec = ""
          [plugins."io.containerd.grpc.v1.cri".containerd.runtimes.runc.options]
            SystemdCgroup = ${systemd_cgroup}
  {{- if and .nodeGroup.gpu (ne .deckhouse.edition "CSE") }}
        [plugins."io.containerd.grpc.v1.cri".containerd.runtimes.nvidia]
          privileged_without_host_devices = false
          runtime_engine = ""
          runtime_root = ""
          runtime_type = "io.containerd.runc.v2"
          [plugins."io.containerd.grpc.v1.cri".containerd.runtimes.nvidia.options]
            BinaryName = "/usr/bin/nvidia-container-runtime"
            SystemdCgroup = ${systemd_cgroup}
  {{- end }}
    [plugins."io.containerd.grpc.v1.cri".cni]
      bin_dir = "/opt/cni/bin"
      conf_dir = "/etc/cni/net.d"
      max_conf_num = 1
      conf_template = ""
    [plugins."io.containerd.grpc.v1.cri".registry]
{{- if .registry.registryModuleEnable }}
    config_path = "/etc/containerd/registry.d"
{{- else }}
  {{- /*
    The accepted RegistryUpstream objects ride along with the cluster's own hosts here: while
    the registry module configures no node (disabled, or in Unmanaged mode) this runtime gets
    no config_path and reads its mirrors from config.toml, not from registry.d, where nodelet
    writes them on every other node (and on this one too while the module configures it).
    bashible-apiserver puts them into the context only then, and leaves out the ones with a
    path, which inline mirrors cannot rewrite, and the ones whose registry already has a table
    below, which a second one would make unparsable (pkg/template/registry/upstreams.go). The
    cluster's own hosts come first: on a clash, merge keeps the first.

    config.toml keys the credentials and the authority by the registry, so each registry gets
    one table: the configs table is opened once, a registry already written is not written
    again, and a ModuleSource authority goes into the table of a registry written here (when
    the mirror brings none of its own) rather than into a second one.
  */}}
  {{- $inline_hosts := merge (dict) .registry.hosts (.registry.inlineUpstreams | default dict) }}
  {{- $has_docker_io := false }}
  {{- range $host_name, $_ := $inline_hosts }}
    {{- if eq ($host_name | lower) "docker.io" }}
      {{- $has_docker_io = true }}
    {{- end }}
  {{- end }}
      [plugins."io.containerd.grpc.v1.cri".registry.mirrors]
  {{- if not $has_docker_io }}
        [plugins."io.containerd.grpc.v1.cri".registry.mirrors."docker.io"]
          endpoint = ["https://registry-1.docker.io"]
  {{- end }}
  {{- $module_sources_ca := dict }}
  {{- if eq .runType "Normal" }}
    {{- range $registryAddr, $ca := (.normal.moduleSourcesCA | default dict) }}
      {{- if $ca }}
        {{- $_ := set $module_sources_ca ($registryAddr | lower) true }}
      {{- end }}
    {{- end }}
  {{- end }}
  {{- range $host_name, $host_values := $inline_hosts }}
        [plugins."io.containerd.grpc.v1.cri".registry.mirrors."{{ $host_name }}"]
          endpoint = [{{- range $i, $mirror := $host_values.mirrors }}{{ if $i }}, {{ end }}{{ printf "%s://%s" $mirror.scheme $mirror.host| quote }}{{- end }}]
  {{- end }}
      [plugins."io.containerd.grpc.v1.cri".registry.configs]
  {{- $configured := dict }}
  {{- range $host_name, $host_values := $inline_hosts }}
    {{- range $mirror := $host_values.mirrors }}
      {{- $registry := $mirror.host | lower }}
      {{- if not (hasKey $configured $registry) }}
        {{- $_ := set $configured $registry true }}
        [plugins."io.containerd.grpc.v1.cri".registry.configs."{{ $mirror.host }}".auth]
          {{- if (($mirror).auth).username }}
          auth = {{ printf "%s:%s" ($mirror.auth.username) ($mirror.auth.password | default "") | b64enc | quote }}
          {{- else }}
          auth = {{ (($mirror).auth).auth | default "" | quote }}
          {{- end }}
        {{- $ca_file := "" }}
        {{- if $mirror.ca }}
          {{- $ca_file = printf "/opt/deckhouse/share/ca-certificates/registry-%s-ca.crt" $registry }}
        {{- else if and (eq $mirror.scheme "https") (hasKey $module_sources_ca $registry) }}
          {{- $ca_file = printf "/opt/deckhouse/share/ca-certificates/%s-ca.crt" $registry }}
        {{- end }}
        {{- if or $ca_file (eq $mirror.scheme "http") }}
        [plugins."io.containerd.grpc.v1.cri".registry.configs."{{ $mirror.host }}".tls]
          {{- if $ca_file }}
          ca_file = {{ $ca_file | quote }}
          {{- end }}
          {{- if eq $mirror.scheme "http" }}
          insecure_skip_verify = true
          {{- end }}
        {{- end }}
      {{- end }}
    {{- end }}
  {{- end }}
  {{- range $registry, $_ := $module_sources_ca }}
    {{- if not (hasKey $configured $registry) }}
        [plugins."io.containerd.grpc.v1.cri".registry.configs."{{ $registry }}".tls]
          ca_file = "/opt/deckhouse/share/ca-certificates/{{ $registry }}-ca.crt"
    {{- end }}
  {{- end }}
{{- end }}
    [plugins."io.containerd.grpc.v1.cri".image_decryption]
      key_model = ""
    [plugins."io.containerd.grpc.v1.cri".x509_key_pair_streaming]
      tls_cert_file = ""
      tls_key_file = ""
  [plugins."io.containerd.internal.v1.opt"]
    path = "/opt/containerd"
  [plugins."io.containerd.internal.v1.restart"]
    interval = "10s"
  [plugins."io.containerd.metadata.v1.bolt"]
    content_sharing_policy = "shared"
  [plugins."io.containerd.monitor.v1.cgroups"]
    no_prometheus = false
  [plugins."io.containerd.runtime.v1.linux"]
    shim = "containerd-shim"
    runtime = "runc"
    runtime_root = ""
    no_shim = false
    shim_debug = false
  [plugins."io.containerd.runtime.v2.task"]
    platforms = ["linux/amd64"]
  [plugins."io.containerd.service.v1.diff-service"]
    default = ["walking"]
  [plugins."io.containerd.snapshotter.v1.devmapper"]
    root_path = ""
    pool_name = ""
    base_image_size = ""
    async_remove = false
EOF
{{- end }}


additional_configs() {
  local conf_dir="$1"
  local root_path="/etc/containerd"
  local full_conf_path="$root_path/$conf_dir"

  if ls "${full_conf_path}/"*.toml >/dev/null 2>/dev/null; then
    toml-merge "$root_path/deckhouse.toml" "${full_conf_path}/"*.toml -
  else
    cat "$root_path/deckhouse.toml"
  fi
}

# Refuses to merge an operator's file that carries registry fields, and refuses by failing.
#
# Deliberately a hard stop rather than a warning: under this registry implementation the runtime's
# registry configuration comes from `registry.d`, and merging these fields into config.toml would
# either be silently ignored (containerd v1 with `config_path` set) or rejected by containerd
# itself (v2, where those fields are gone) — and a containerd that will not start is worse for the
# node than a step that will not finish.
#
# What used to be wrong here was the timing, not the refusal: the operator learned hours later,
# from a node that had stopped converging. Now a node that reports such a file raises
# `d8_registry_node_foreign_registry_config` from the handover on. When the refusal starts depends
# on the runtime: a `conf2.d` file (containerd v2) is refused in every mode, with or without the
# module, while a `conf.d` file (containerd v1) is refused only once the module configures the
# nodes, with `mode: Managed`, so a cluster handed over in `Unmanaged` gets that warning first.
check_additional_configs() {
  local full_conf_path="$1"
  local ctrd_version="$2"

  if ls ${full_conf_path}/*.toml >/dev/null 2>&1; then
    for path in ${full_conf_path}/*.toml; do
      if [ "$ctrd_version" = "v1" ]; then
        if bb-ctrd-v1-has-registry-fields "${path}"; then
          >&2 echo "Failed to merge $path: it contains custom registry fields, configure them in /etc/containerd/registry.d instead"
          exit 1
        fi
      fi
      if [ "$ctrd_version" = "v2" ]; then
        if bb-ctrd-v2-has-registry-fields "${path}"; then
          >&2 echo "Failed to merge $path: it contains custom registry fields, configure them in /etc/containerd/registry.d instead"
          exit 1
        fi
      fi
    done
  fi
}

# Check additional configs and write final config
{{- if eq .cri "ContainerdV2" }}
check_additional_configs /etc/containerd/conf2.d "v2"
rm -rf /etc/containerd/conf.d/
bb-sync-file /etc/containerd/config.toml - containerd-config-file-changed < /etc/containerd/deckhouse.toml
{{- else if eq .cri "Containerd" }}
  {{- if .registry.registryModuleEnable }}
check_additional_configs /etc/containerd/conf.d "v1"
  {{- end }}
rm -rf /etc/containerd/conf2.d/
containerd_toml=$(additional_configs conf.d)
bb-sync-file /etc/containerd/config.toml - containerd-config-file-changed <<< "${containerd_toml}"
{{- end }}

bb-sync-file /etc/crictl.yaml - << "EOF"
runtime-endpoint: unix:/var/run/containerd/containerd.sock
image-endpoint: unix:/var/run/containerd/containerd.sock
timeout: 2
debug: false
pull-image-on-create: false
EOF
{{- end }}

{{- if or ( eq .cri "Containerd") ( eq .cri "ContainerdV2") }}
if bb-flag? cntrd-major-version-changed || bb-flag? cntrd-integrity-migration-required; then
  migrate
fi
{{- end }}
