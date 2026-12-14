---
title: "Модуль cilium-hubble"
description: "Визуализация сетевого стека кластера Deckhouse Platform с помощью Cilium Hubble."
webIfaces:
- name: hubble
---

Модуль `cilium-hubble` обеспечивает визуализацию сетевого стека кластера, если включен Cilium CNI.

При включении `cilium-hubble` Deckhouse Platform развёртывает Hubble UI. Отдельно отключить веб-интерфейс в настройках модуля нельзя. Для просмотра событий из консоли запустите [`hubble observe`](/products/kubernetes-platform/documentation/v1/admin/configuration/network/policy/troubleshooting.html#наблюдаемость-через-hubble) в поде агента Cilium. По умолчанию команда показывает только события узла, на котором работает выбранный под.

## Требования

Для работы модуля `cilium-hubble` необходимы:

- Версия ядра Linux >= 5.8 с поддержкой eBPF.
- Поддержка формата метаданных [BPF Type Format (BTF)](https://www.kernel.org/doc/html/v5.8/bpf/btf.html). Проверить можно следующими способами:
  - выполнить команду `ls -lah /sys/kernel/btf/vmlinux` — наличие файла подтверждает поддержку BTF;
  - выполнить команду `grep -E "CONFIG_DEBUG_INFO_BTF=(y|m)" /boot/config-*` — если параметр включён, BTF поддерживается.
