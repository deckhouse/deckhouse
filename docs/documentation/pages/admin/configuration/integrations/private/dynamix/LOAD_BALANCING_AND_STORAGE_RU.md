---
title: Хранилище и балансировка нагрузки в Basis Dynamix
permalink: ru/admin/integrations/private/dynamix/load-balancing-and-storage.html
lang: ru
---

## Хранилище

Убедитесь, что выбранная политика хранения доступна аккаунту и находится в статусе `ENABLED`.

Размещение дисков узлов в Basis Dynamix определяет политика хранения, которая задаёт доступные эндпоинты хранилища (storage endpoint, SEP), пулы и лимит операций ввода-вывода в секунду (IOPS).
Укажите параметр [`storagePolicy`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storagepolicy) в DynamixClusterConfiguration на одном уровне с [`masterNodeGroup`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-masternodegroup).
Чтобы выбрать конкретные SEP и пул, задайте параметры [`storageEndpoint`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storageendpoint) и [`storagePool`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storagepool) на том же уровне.
Для [`storagePool`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storagepool) обязательно укажите [`storageEndpoint`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storageendpoint). Используйте имена из Basis Dynamix:

| Параметр | Размещение |
| --- | --- |
| [`storagePolicy`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storagepolicy) | Basis Dynamix выбирает SEP и пул внутри политики |
| [`storagePolicy`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storagepolicy), [`storageEndpoint`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storageendpoint) | Basis Dynamix выбирает пул в заданном SEP |
| [`storagePolicy`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storagepolicy), [`storageEndpoint`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storageendpoint), [`storagePool`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storagepool) | Диск создаётся в заданных SEP и пуле |

Чтобы переопределить размещение для [группы узлов](../../../../glossary.html#node-group), задайте [`storagePolicy`](/modules/cloud-provider-dynamix/cr.html#dynamixinstanceclass-v1-spec-storagepolicy) в [`masterNodeGroup.instanceClass`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-masternodegroup-instanceclass-storagepolicy), [`nodeGroups[].instanceClass`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-nodegroups-instanceclass-storagepolicy) или [DynamixInstanceClass](/modules/cloud-provider-dynamix/cr.html#dynamixinstanceclass-v1-spec-storagepolicy).
Для выбора SEP или пула в инстанс-классе обязательно укажите параметр [`storagePolicy`](/modules/cloud-provider-dynamix/cr.html#dynamixinstanceclass-v1-spec-storagepolicy).
Если в инстанс-классе указана только [`storagePolicy`](/modules/cloud-provider-dynamix/cr.html#dynamixinstanceclass-v1-spec-storagepolicy), Basis Dynamix выбирает SEP и пул внутри этой политики.
Если [`storagePolicy`](/modules/cloud-provider-dynamix/cr.html#dynamixinstanceclass-v1-spec-storagepolicy) в инстанс-классе отсутствует, группа наследует все три параметра кластера.

Эти настройки применяются к загрузочным дискам и дискам etcd master-узлов.
Размещение томов приложений при создании определяет StorageClass.
Размер корневого диска узла в ГиБ задаёт параметр [`rootDiskSizeGb`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-masternodegroup-instanceclass-rootdisksizegb).

Пример параметров размещения дисков узлов в DynamixClusterConfiguration:

```yaml
storagePolicy: storage_policy01
storageEndpoint: tnas_de_shared
storagePool: pool_bwp_sdn
masterNodeGroup:
  replicas: 1
  instanceClass:
    rootDiskSizeGb: 50
```

Для каждой доступной аккаунту политики хранения в статусе `ENABLED` Deckhouse Platform создаёт StorageClass для политики, её SEP и пулов.
Правила именования, ограничения и исключение StorageClass из автоматического создания описаны [в FAQ модуля](/modules/cloud-provider-dynamix/faq.html#какие-storageclass-создаёт-deckhouse-platform).
Пример собственного StorageClass приведён [в разделе о заданном размещении томов](/modules/cloud-provider-dynamix/faq.html#как-создать-storageclass-с-заданным-размещением).

{% alert level="info" %}
Отключайте политику хранения в Basis Dynamix, только когда её не используют узлы и тома кластера. При отключении политики Deckhouse Platform отвязывает её [от группы ресурсов кластера](/modules/cloud-provider-dynamix/environment.html#политики-хранения-в-группе-ресурсов-кластера) и удаляет созданные для неё StorageClass.
{% endalert %}

### Изменение размещения дисков

Изменение [`storagePolicy`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storagepolicy), [`storageEndpoint`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storageendpoint) или [`storagePool`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storagepool) запускает пересоздание узлов с типом [`CloudEphemeral`](/modules/node-manager/cr.html#nodegroup-v1-spec-nodetype).
При изменении этих параметров в DynamixInstanceClass пересоздаются узлы групп, использующих этот ресурс.
При изменении общих параметров DynamixClusterConfiguration пересоздаются узлы всех групп, в том числе групп с настройками размещения в инстанс-классе.

Пересоздание происходит и при удалении параметра инстанс-класса, значение которого совпадало с унаследованным значением кластера.
[Master-узлы](../../../../glossary.html#master-node) и узлы групп из [`nodeGroups`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-nodegroups) Deckhouse Platform не пересоздаёт. Новые значения применяются к ним только при создании.
Изменение StorageClass не перемещает существующие тома.

## Балансировка нагрузки

Платформа Basis Dynamix не предоставляет встроенного балансировщика нагрузки. Для организации входящего трафика в кластер Deckhouse Platform рекомендуются следующие подходы:

1. Внешний балансировщик. Если в вашей инфраструктуре есть внешний балансировщик (аппаратный или программный), настройте проброс портов 80 и 443 на [frontend-узлы](../../../../glossary.html#frontend-node) кластера.

1. Использование MetalLB. Для обеспечения отказоустойчивой балансировки можно использовать MetalLB в L2-режиме.

Рекомендации:

- Выделите отдельную L2-сеть с DHCP и доступом в интернет.
- Настройте диапазон IP-адресов, из которого MetalLB будет анонсировать адреса.
- Обеспечьте подключение этой сети к frontend-узлам кластера.
- В конфигурации VirtualMachine Template оставьте сетевые интерфейсы пустыми. Deckhouse Platform создаст их автоматически.

{% alert level="info" %}
Поддержка BGP-режима зависит от сетевой инфраструктуры и не гарантируется в Basis Dynamix.
{% endalert %}

### Настройка Service типа LoadBalancer

Для настройки Service типа LoadBalancer добавьте в манифест Service следующие аннотации:

```yaml
metadata:
  annotations:
    dynamix.cpi.flant.com/internal-network-name: <internal_name>
    dynamix.cpi.flant.com/external-network-name: <external_name>
```

Обе аннотации обязательны:

- `dynamix.cpi.flant.com/internal-network-name` — имя внутренней сети в Basis Dynamix;
- `dynamix.cpi.flant.com/external-network-name` — имя внешней сети в Basis Dynamix.

Термины «внутренняя сеть» и «внешняя сеть» используются в контексте Basis Dynamix. Внешняя сеть не обязательно должна быть публичной и может использовать серые IP-адреса.

Если одна из аннотаций не указана, cloud-controller-manager завершит обработку Service с ошибкой.
