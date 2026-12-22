---
title: Интеграция с ПО и решениями для безопасности
permalink: ru/admin/configuration/security/integration.html
lang: ru
---

Deckhouse Platform поддерживает интеграцию с [Kaspersky Unified Monitoring and Analysis Platform (KUMA)](https://lp.kaspersky.com/ru/kuma/),
единой системой мониторинга и анализа от «Лаборатории Касперского».
В рамках интеграции [события безопасности](../../../glossary.html#security-event) и журналы аудита из кластера передаются в KUMA для дальнейшего анализа.

## Отправка логов в KUMA

Для отправки логов в систему KUMA настройте [сбор и доставку логов на стороне Deckhouse Platform](../logging/delivery.html),
используя следующие ресурсы:

- [ClusterLogDestination](/modules/log-shipper/cr.html#clusterlogdestination) — задаёт параметры хранилища логов;
- [ClusterLoggingConfig](/modules/log-shipper/cr.html#clusterloggingconfig) — задаёт параметры сбора логов из кластера.

{% alert level="info" %}
На стороне KUMA настройте соответствующие ресурсы для приёма событий.
{% endalert %}

### Примеры конфигурации ClusterLogDestination и ClusterLoggingConfig

В примерах ниже описаны варианты конфигурации ресурсов ClusterLogDestination и ClusterLoggingConfig для отправки логов в разных форматах.

{% tabs cld_clc_config_examples %}

{% tab "В формате JSON по UDP" %}

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ClusterLogDestination
metadata:
  name: kuma-udp-json
spec:
  type: Socket
  socket:
    address: IP_ADDRESS:PORT # Замените при настройке.
    mode: UDP
    encoding:
      codec: "JSON"
---
apiVersion: deckhouse.io/v1alpha2
kind: ClusterLoggingConfig
metadata:
  name: kubelet-audit-logs
spec:
  type: File
  file:
    include:
    - /var/log/kube-audit/audit.log
  destinationRefs:
    - kuma-udp-json
```

{% endtab %}

{% tab "В формате JSON по TCP" %}

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ClusterLogDestination
metadata:
  name: kuma-tcp-json
spec:
  type: Socket
  socket:
    address: IP_ADDRESS:PORT # Замените при настройке.
    mode: TCP
    tcp:
      verifyCertificate: false
      verifyHostname: false
    encoding:
      codec: "JSON"
---
apiVersion: deckhouse.io/v1alpha2
kind: ClusterLoggingConfig
metadata:
  name: kubelet-audit-logs
spec:
  type: File
  file:
    include:
    - /var/log/kube-audit/audit.log
  destinationRefs:
    - kuma-tcp-json
```

{% endtab %}

{% tab "В формате CEF по TCP" %}

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ClusterLogDestination
metadata:
  name: kuma-tcp-cef
spec:
  type: Socket
  socket:
    extraLabels:
      cef.name: d8
      cef.severity: "1"
    address: IP_ADDRESS:PORT # Замените при настройке.
    mode: TCP
    tcp:
      verifyCertificate: false
      verifyHostname: false
    encoding:
      codec: "CEF"
---
apiVersion: deckhouse.io/v1alpha2
kind: ClusterLoggingConfig
metadata:
  name: kubelet-audit-logs
spec:
  type: File
  file:
    include:
    - /var/log/kube-audit/audit.log
  logFilter:
    - field: userAgent
      operator: Regex
      values: [ "kubelet.*" ]
  destinationRefs:
    - kuma-tcp-cef
```

{% endtab %}

{% tab "В формате Syslog по TCP" %}

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ClusterLogDestination
metadata:
  name: kuma-tcp-syslog
spec:
  type: Socket
  socket:
    address: IP_ADDRESS:PORT # Замените при настройке.
    mode: TCP
    tcp:
      verifyCertificate: false
      verifyHostname: false
    encoding:
      codec: "Syslog"
---
apiVersion: deckhouse.io/v1alpha2
kind: ClusterLoggingConfig
metadata:
  name: kubelet-audit-logs
spec:
  type: File
  file:
    include:
    - /var/log/kube-audit/audit.log
  logFilter:
    - field: userAgent
      operator: Regex
      values: [ "kubelet.*" ]
  destinationRefs:
    - kuma-tcp-syslog
```

{% endtab %}

{% tab "Apache Kafka" %}

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ClusterLogDestination
metadata:
  name: kuma-kafka
spec:
  type: Kafka
  kafka:
    bootstrapServers:
      - kafka-address:9092 # Замените при настройке.
    topic: k8s-logs
---
apiVersion: deckhouse.io/v1alpha2
kind: ClusterLoggingConfig
metadata:
  name: kubelet-audit-logs
spec:
  destinationRefs:
    - kuma-kafka
  file:
    include:
      - /var/log/kube-audit/audit.log
  logFilter:
    - field: userAgent
      operator: Regex
      values:
        - kubelet.*
  type: File
```

{% endtab %}

{% endtabs %}

## Особенности настройки KCS

Kaspersky Container Security (KCS) для мониторинга среды выполнения требует расширенных прав доступа к ядру ОС. В частности, компонент `kcs-ih` (Image Hub) должен работать в привилегированном режиме. При этом некоторые механизмы управления привилегиями процессов на уровне ядра ОС Linux должны быть отключены. Подробнее — в документации [Kaspersky Container Security](https://support.kaspersky.ru/container-security/2.1/306180).

Чтобы мониторинг среды выполнения с KCS работал в кластере Deckhouse Platform, назначьте лейбл `security.deckhouse.io/pod-policy=privileged` неймспейсу, в котором размещаются компоненты KCS.

Пример команды для назначения лейбла:

```shell
d8 k label namespace kcs security.deckhouse.io/pod-policy=privileged
```

## Исключения при антивирусном сканировании узлов

Если на узлах кластера Deckhouse Platform используются антивирусные средства (например, Kaspersky Endpoint Security (KESL)),
вам может понадобиться исключить из анализа служебные директории Deckhouse Platform, чтобы избежать ложных срабатываний.

Перечень служебных директорий Deckhouse Platform ([также доступен в CSV](/products/kubernetes-platform/documentation/v1/deckhouse-directories.csv)):

| Директория | Назначение |
| ---------- | ---------- |
| `/etc/cni/` (любой узел) | Файлы настройки модуля CNI |
| `/etc/kubernetes` (любой узел) | Манифесты [статических подов](../../../glossary.html#static-pod), файлы сертификатов PKI |
| `/mnt/kubernetes-data` ([master-узел](../../../glossary.html#master-node)) | Существует только в кластерах, развёрнутых в облаке, когда используется отдельный диск для базы данных etcd |
| `/mnt/vector-data` (любой узел, модуль `log-shipper`) | Служебные данные статуса отправленных журналов |
| `/opt/cni/bin/` (любой узел) | Исполняемые файлы модуля CNI |
| `/opt/deckhouse/bin/` (любой узел) | Исполняемые файлы, необходимые для работы Deckhouse Platform |
| `/var/lib/bashible` (любой узел) | Файлы настройки узла |
| `/var/lib/containerd` (любой узел) | Используется для хранения данных, связанных с работой CRI (например, containerd). Содержит слои образов контейнеров, снимки файловых систем контейнеров метаинформацию, логи и другую информацию контейнеров |
| `/var/lib/deckhouse/` (master-узел) | Файлы модулей Deckhouse Platform, динамически загружаемых из хранилища образов |
| `/var/lib/etcd` (master-узел) | База данных etcd |
| `/var/lib/kubelet/` (любой узел) | Файлы настройки kubelet |
| `/var/lib/upmeter` (master-узел, модуль `upmeter`) | База данных [модуля `upmeter`](/modules/upmeter/) |
| `/var/log/containers` (любой узел) | Журналы контейнеров (при использовании containerd) |
| `/var/log/pods/` (любой узел) | Журналы всех контейнеров подов, запущенных на узле |

### Рекомендации по настройке KESL

Для корректной работы Deckhouse Platform при наличии установленного решения KESL выполните следующие шаги:

1. Отключите следующие задачи на стороне KESL:

   - `Firewall Management (ID: 12)`;
   - `Web Threat Protection (ID: 14)`;
   - `Network Threat Protection (ID: 17)`;
   - `Web Control (ID: 26)`;
   - `Mail Monitoring ( ID: 35 )`.

   {% alert level="info" %}
   В будущих версиях KESL список задач может отличаться.
   {% endalert %}

1. Убедитесь, что ресурсы узлов соответствуют требованиям:

   - [Deckhouse Platform](../../../guides/production.html#требования-к-ресурсам);
   - [KESL](https://support.kaspersky.com/KES4Linux/12.1.0/ru-RU/197642.htm).

1. Для оптимизации производительности следуйте [официальным рекомендациям «Лаборатории Касперского»](https://support.kaspersky.com/KES4Linux/12.1.0/ru-RU/206054.htm).

## Настройка auditd на узлах

При использовании auditd большое количество событий от bashible, containerd и kubelet может затруднять анализ событий безопасности на уровне ОС и приводить к быстрому заполнению журнала аудита.

Чтобы уменьшить количество таких событий, можно настроить исключения. Ниже приведён пример правил, применявшихся на узлах с Ubuntu для 64-битных системных вызовов (arch=b64):

{% alert level="warning" %}
Разместите правила исключения перед общими правилами регистрации событий (always,exit), поскольку auditd использует первое совпавшее правило.
{% endalert %}

```text
## Исключите события системных вызовов, связанные с объектами в служебных каталогах Deckhouse Platform:
-a never,exit -F arch=b64 -S all -F dir=/var/lib/bashible/ -F key=bashible-dir-ignore
-a never,exit -F arch=b64 -S all -F dir=/opt/deckhouse/bin/ -F key=bashible-deckhouse-bin

## Исключите события системных вызовов, связанные с объектами в каталоге kubelet:
-a never,exit -F arch=b64 -S all -F dir=/var/lib/kubelet/ -F key=kubelet-deckhouse-dir

## Исключите события системных вызовов, связанные с объектами в каталоге containerd:
-a never,exit -F arch=b64 -S all -F dir=/var/lib/containerd/ -F key=containerd-deckhouse-dir
```
