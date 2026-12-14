---
title: Интеграция со службами VMware vSphere
permalink: ru/admin/integrations/virtualization/vsphere/services.html
lang: ru
---

Deckhouse Platform интегрируется с инфраструктурой VMware vSphere и использует [ресурсы VsphereInstanceClass](/modules/cloud-provider-vsphere/cr.html#vsphereinstanceclass) для описания характеристик виртуальных машин, создаваемых в составе кластера Kubernetes.

Основные возможности:

- Заказ и удаление виртуальных машин через vCenter API;
- Размещение узлов кластера в разных кластерах ([`zones`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-zones)) и датацентрах ([`region`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-region));
- Использование шаблонов виртуальных машин с `cloud-init`;
- Поддержка сетей с DHCP, статической адресацией и дополнительными интерфейсами;
- Работа с хранилищем: заказ root-дисков и PVC на базе Datastore или CNS-дисков;
- Поддержка механизмов балансировки входящего трафика:
  - через внешние балансировщики;
  - через MetalLB (в режиме BGP).

{% alert level="info" %}
DP поддерживает гибридную интеграцию с VMware vSphere. Подробнее о настройке можно узнать в разделе [«Гибридный кластер с vSphere»](../../hybrid/vsphere-hybrid.html).
{% endalert %}

## Управление ресурсами vSphere

В кластере на базе vSphere используются узлы четырёх типов:

- Платформа автоматически заказывает, создаёт и удаляет узлы типа [`CloudEphemeral`](../../../../architecture/cluster-and-infrastructure/node-management/cloud-ephemeral-nodes.html). Их количество задаёт ресурс [NodeGroup](/modules/node-manager/cr.html#nodegroup), а параметры виртуальных машин описывает ресурс [VsphereInstanceClass](/modules/cloud-provider-vsphere/cr.html#vsphereinstanceclass).
- Постоянные узлы типа [`CloudPermanent`](../../../../architecture/cluster-and-infrastructure/node-management/cloud-permanent-nodes.html) получают конфигурацию из ресурса VsphereClusterConfiguration. Изменения применяются командой `dhctl converge`. К этому типу относятся master-узлы кластера, которые описаны в секции [`masterNodeGroup`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-masternodegroup), и узлы групп из секции [`nodeGroups`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nodegroups).
- Узлы типа [`CloudStatic`](../../../../architecture/cluster-and-infrastructure/node-management/cloud-static-nodes.html) представляют собой виртуальные машины vSphere, созданные вручную или сторонними инструментами и подключённые к кластеру. Ими управляет `cloud-controller-manager`, поэтому такие узлы получают метаданные о регионе и зоне, а при удалении виртуальной машины из vSphere объект Node этой машины удаляется из кластера.
- Узлы типа [`Static`](../../../../architecture/cluster-and-infrastructure/node-management/static-nodes.html) работают на серверах bare metal или на виртуальных машинах, которые не управляются облачным провайдером.

Как добавлять узлы, изменять их количество и удалять их, описано в разделах [«Основы управления узлами в Deckhouse Platform»](/products/kubernetes-platform/documentation/v1/admin/configuration/platform-scaling/node/node-management.html) и [«Добавление и управление облачными узлами»](/products/kubernetes-platform/documentation/v1/admin/configuration/platform-scaling/node/cloud-node.html).

Ниже приведены примеры создания группы узлов и настройки размещения виртуальных машин для vSphere.

## Узлы под управлением CAPI

Новые группы узлов типа `CloudEphemeral` по умолчанию управляются Cluster API (CAPI). Для создания группы достаточно описать параметры виртуальных машин в инстанс-классе и связать его с группой узлов.

Перед созданием узлов включите планировщик Distributed Resource Scheduler (DRS) в каждом Cluster, которому назначен тег зоны. Порядок настройки описан в разделе [«Включение DRS с использованием vSphere Client»](authorization.html#включение-drs-с-использованием-vsphere-client).

### Создание группы узлов

Инстанс-класс [VsphereInstanceClass](/modules/cloud-provider-vsphere/cr.html#vsphereinstanceclass) задаёт параметры виртуальных машин, а ресурс [NodeGroup](/modules/node-manager/cr.html#nodegroup) определяет их количество и зоны размещения.
В примере группа `worker` содержит два узла в одной зоне. Каждому узлу выделяется два vCPU, 4096 МиБ памяти и корневой диск размером 40 ГиБ.

Пример манифеста VsphereInstanceClass:

```yaml
apiVersion: deckhouse.io/v1
kind: VsphereInstanceClass
metadata:
  name: worker
spec:
  numCPUs: 2
  memory: 4096
  rootDiskSize: 40
  template: <TEMPLATE_PATH>
  mainNetwork: <NETWORK_PATH>
  datastore: <DATASTORE_PATH>
```

Замените `<TEMPLATE_PATH>`, `<NETWORK_PATH>` и `<DATASTORE_PATH>` путями к шаблону виртуальной машины, основной сети и Datastore относительно Datacenter.
Например, путь к шаблону может иметь вид `dev/golden_image`, а путь к Datastore `dev/lun_1`.
Значение [`rootDiskSize`](/modules/cloud-provider-vsphere/cr.html#vsphereinstanceclass-v1-spec-rootdisksize) не должно быть меньше размера корневого диска в шаблоне.
Чтобы подключить дополнительные сетевые интерфейсы, добавьте пути к их сетям в параметр [`additionalNetworks`](/modules/cloud-provider-vsphere/cr.html#vsphereinstanceclass-v1-spec-additionalnetworks).

Пример манифеста NodeGroup:

```yaml
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: worker
spec:
  nodeType: CloudEphemeral
  cloudInstances:
    classReference:
      kind: VsphereInstanceClass
      name: worker
    minPerZone: 2
    maxPerZone: 2
    zones:
      - <ZONE_TAG_NAME>
```

В параметре [`cloudInstances.classReference`](/modules/node-manager/cr.html#nodegroup-v1-spec-cloudinstances-classreference) указан инстанс-класс `worker` из предыдущего примера.
Замените `<ZONE_TAG_NAME>` именем тега зоны, назначенного объекту Cluster.
Параметры [`minPerZone`](/modules/node-manager/cr.html#nodegroup-v1-spec-cloudinstances-minperzone) и [`maxPerZone`](/modules/node-manager/cr.html#nodegroup-v1-spec-cloudinstances-maxperzone) задают минимальное и максимальное количество узлов в каждой зоне из списка [`zones`](/modules/node-manager/cr.html#nodegroup-v1-spec-cloudinstances-zones).
При равных значениях платформа поддерживает заданное количество узлов. Чтобы разрешить автоматическое масштабирование группы, увеличьте `maxPerZone`.

1. Сохраните манифесты в файлы `vsphere-instance-class.yaml` и `node-group.yaml` и примените их:

   ```shell
   d8 k apply -f vsphere-instance-class.yaml -f node-group.yaml
   ```

1. Проверьте, что группа использует CAPI:

   ```shell
   d8 k get nodegroup worker -o jsonpath='{.status.engine}{"\n"}'
   ```

   В параметре [`status.engine`](/modules/node-manager/cr.html#nodegroup-v1-status-engine) должно появиться значение `CAPI`:

   ```console
   CAPI
   ```

1. Дождитесь готовности узлов группы:

   ```shell
   d8 k get nodes -l node.deckhouse.io/group=worker
   ```

   В группе должны появиться два узла со статусом `Ready`.

### Размещение виртуальных машин

Чтобы выбрать Datastore и Resource Pool для виртуальных машин группы, задайте параметры [`datastore`](/modules/cloud-provider-vsphere/cr.html#vsphereinstanceclass-v1-spec-datastore) и [`resourcePool`](/modules/cloud-provider-vsphere/cr.html#vsphereinstanceclass-v1-spec-resourcepool) в её инстанс-классе.
Путь к Datastore задаётся относительно Datacenter и может включать родительские папки. Путь к Resource Pool задаётся относительно зоны, которой соответствует объект vSphere Cluster.

1. Откройте инстанс-класс группы `worker` для редактирования:

   ```shell
   d8 k edit vsphereinstanceclass worker
   ```

1. Укажите выбранные Datastore и Resource Pool в секции `spec`, сохранив остальные параметры инстанс-класса:

   ```yaml
   spec:
     datastore: <DATASTORE_PATH>
     resourcePool: <RESOURCE_POOL_PATH>
   ```

   Замените `<DATASTORE_PATH>` и `<RESOURCE_POOL_PATH>` путями к выбранным Datastore и Resource Pool.
   Сохраните изменения.

Если `datastore` не указан, модуль использует Datastore из инстанс-класса master-узлов. Если `resourcePool` не указан, модуль использует значение из данных обнаружения vSphere.

{% alert level="warning" %}
При изменении этих параметров платформа пересоздаёт узлы групп под управлением CAPI, которые используют этот инстанс-класс.
{% endalert %}

### Узлы с несколькими сетями и ограничением ресурсов

Виртуальные машины можно подключать к дополнительным сетям и ограничивать потребление ресурсов на стороне vSphere.
В примере узел подключается к сети хранения данных, а его потребление процессора ограничено 4000 МГц.

```yaml
apiVersion: deckhouse.io/v1
kind: VsphereInstanceClass
metadata:
  name: storage-worker
spec:
  numCPUs: 8
  memory: 16384
  rootDiskSize: 60
  template: <TEMPLATE_PATH>
  mainNetwork: <NETWORK_PATH>
  additionalNetworks:
    - <STORAGE_NETWORK_PATH>
  datastore: <DATASTORE_PATH>
  runtimeOptions:
    cpuLimit: 4000
    memoryReservation: 100
```

Вместо `<STORAGE_NETWORK_PATH>` укажите путь к дополнительной сети относительно Datacenter.
Плейсхолдеры `<TEMPLATE_PATH>`, `<NETWORK_PATH>` и `<DATASTORE_PATH>` задают пути к шаблону, основной сети и Datastore относительно Datacenter.

Параметр [`cpuLimit`](/modules/cloud-provider-vsphere/cr.html#vsphereinstanceclass-v1-spec-runtimeoptions-cpulimit) задаёт предел потребления процессора в МГц.
Параметр [`memoryReservation`](/modules/cloud-provider-vsphere/cr.html#vsphereinstanceclass-v1-spec-runtimeoptions-memoryreservation) резервирует память в процентах от значения [`memory`](/modules/cloud-provider-vsphere/cr.html#vsphereinstanceclass-v1-spec-memory), по умолчанию он равен 80.

{% alert level="warning" %}
Занижение параметра `cpuLimit` замедляет работу узла.
{% endalert %}

### Теги vCenter

Чтобы найти виртуальные машины кластера в vSphere Client, откройте категорию `deckhouse-cluster-name` и выберите тег с UUID кластера. Deckhouse Platform создаёт этот тег и использует его для виртуальных машин узлов под управлением CAPI.

Для узлов под управлением CAPI платформа не создаёт тег `deckhouse-node-role/<NODE_GROUP>-<ZONE>`. Чтобы получить узлы отдельной группы в Kubernetes, выполните команду:

```shell
d8 k get nodes -l node.deckhouse.io/group=<NODE_GROUP_NAME>
```

Замените `<NODE_GROUP_NAME>` именем группы узлов.

## Удаление узлов CloudPermanent в vSphere

Узлы типа [`CloudPermanent`](../../../../architecture/cluster-and-infrastructure/node-management/cloud-permanent-nodes.html) создаются на основании конфигурации групп узлов, заданной в секции [`nodeGroups`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nodegroups) ресурса VsphereClusterConfiguration.

Параметр [`replicas`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nodegroups-replicas) определяет необходимое количество виртуальных машин в группе. После изменения конфигурации необходимо выполнить команду `dhctl converge` для запуска Terraform и актуализации состояния виртуальных машин в VMware vSphere в соответствии с указанным количеством реплик.

Чтобы уменьшить количество узлов в группе, уменьшите значение `replicas` и выполните `dhctl converge`.

{% alert level="warning" %}
Не удаляйте описание группы из секции [`nodeGroups`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nodegroups), пока значение параметра [`replicas`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nodegroups-replicas) больше нуля.

Если удалить описание группы до уменьшения количества реплик до нуля, состояние Terraform может рассинхронизироваться с состоянием виртуальных машин и дисков в VMware vSphere. В результате последующее выполнение `dhctl converge` может завершиться ошибкой и потребовать ручного восстановления состояния.
{% endalert %}

### Уменьшение количества узлов

Чтобы уменьшить количество узлов в группе `CloudPermanent`:

1. Откройте конфигурацию vSphere для редактирования:

   ```shell
   d8 system edit provider-cluster-configuration
   ```

1. В секции [`nodeGroups`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nodegroups) найдите необходимую группу и уменьшите значение параметра [`replicas`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nodegroups-replicas) до требуемого количества узлов.

   Например, чтобы уменьшить количество узлов в группе `worker` с трёх до двух, установите `replicas: 2`:

   ```yaml
   nodeGroups:
   - name: worker
     replicas: 2
     zones:
     - zone-a
     instanceClass:
       numCPUs: 4
       memory: 8192
       template: Templates/ubuntu-24.04
       datastore: datastore-1
       mainNetwork: network-1
   ```

   Сохраните изменения.

1. [В установочном контейнере DP](/products/kubernetes-platform/documentation/v1/installing/#установка) примените изменённую конфигурацию:

   ```shell
   dhctl converge \
     --ssh-host <MASTER_NODE_IP> \
     --ssh-user <USERNAME> \
     --ssh-agent-private-keys /tmp/.ssh/<SSH_PRIVATE_KEY_NAME>
   ```

   {% alert level="info" %}
   Используйте установочный контейнер той же [редакции](../../../../glossary.html#edition) и версии, что и в кластере.
   {% endalert %}

1. Дождитесь завершения `dhctl converge` и проверьте количество узлов в группе:

   ```shell
   d8 k get nodes -l node.deckhouse.io/group=<NODE_GROUP_NAME>
   ```

### Полное удаление группы узлов

Полное удаление группы `CloudPermanent` выполняется в два этапа. Сначала необходимо уменьшить количество реплик до нуля и дождаться удаления узлов и виртуальных машин. После этого можно удалить описание группы из конфигурации vSphere.

Чтобы полностью удалить группу `CloudPermanent`:

1. Откройте конфигурацию vSphere для редактирования:

   ```shell
   d8 system edit provider-cluster-configuration
   ```

1. В секции [`nodeGroups`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nodegroups) найдите удаляемую группу и установите для неё значение `replicas: 0`. Не удаляйте описание группы на этом этапе. Например:

   ```yaml
   nodeGroups:
   - name: worker
     replicas: 0
     zones:
     - zone-a
     instanceClass:
       numCPUs: 4
       memory: 8192
       template: Templates/ubuntu-24.04
       datastore: datastore-1
       mainNetwork: network-1
   ```

   Сохраните изменения.

1. [В установочном контейнере DP](/products/kubernetes-platform/documentation/v1/installing/#установка) примените изменённую конфигурацию:

   ```shell
   dhctl converge \
     --ssh-host <MASTER_NODE_IP> \
     --ssh-user <USERNAME> \
     --ssh-agent-private-keys /tmp/.ssh/<SSH_PRIVATE_KEY_NAME>
   ```

1. Дождитесь успешного завершения `dhctl converge` и убедитесь, что в группе не осталось узлов:

   ```shell
   d8 k get nodes -l node.deckhouse.io/group=<NODE_GROUP_NAME>
   ```

   Команда не должна возвращать узлы удаляемой группы.

   Также убедитесь с помощью vSphere Client, что связанные с группой виртуальные машины удалены.

1. Повторно откройте конфигурацию vSphere:

   ```shell
   d8 system edit provider-cluster-configuration
   ```

1. Удалите описание группы из секции `nodeGroups` и сохраните изменения.

1. Повторно примените конфигурацию:

   ```shell
   dhctl converge \
     --ssh-host <MASTER_NODE_IP> \
     --ssh-user <USERNAME> \
     --ssh-agent-private-keys /tmp/.ssh/<SSH_PRIVATE_KEY_NAME>
   ```

1. Убедитесь, что объект NodeGroup удалён:

   ```shell
   d8 k get nodegroup <NODE_GROUP_NAME>
   ```

   Команда должна завершиться сообщением о том, что запрашиваемый ресурс не найден.
