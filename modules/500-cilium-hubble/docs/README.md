---
title: "The cilium-hubble module"
description: "Visualization of the Deckhouse Platform cluster network stack using Cilium Hubble."
webIfaces:
- name: hubble
---

The `cilium-hubble` module provides visualization of the cluster network stack if the cilium CNI is enabled.

Enabling `cilium-hubble` deploys Hubble UI. The module has no setting to disable the web interface separately. To view events from the command line, run [`hubble observe`](/products/kubernetes-platform/documentation/v1/admin/configuration/network/policy/troubleshooting.html#observability-via-hubble) in a Cilium agent pod. By default, the command shows only events from the node where that pod runs.

## Requirements

The following is required for the `cilium-hubble` module:

- Linux kernel version >= 5.8 with eBPF support.
- [BPF Type Format (BTF)](https://www.kernel.org/doc/html/v5.8/bpf/btf.html) support enabled. You can verify it as follows:
  - Run `ls -lah /sys/kernel/btf/vmlinux` — if the file exists, BTF is supported.
  - Run `grep -E "CONFIG_DEBUG_INFO_BTF=(y|m)" /boot/config-*` — if the parameter is enabled, BTF is supported.
