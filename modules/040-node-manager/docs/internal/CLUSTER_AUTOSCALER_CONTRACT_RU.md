---
title: "Контракт Cluster Autoscaler"
description: Как node-controller, хуки node-manager и облачные провайдеры передают группы узлов в Cluster Autoscaler.
---

Cluster Autoscaler (CA) масштабирует отдельный MachineDeployment (MD) для каждой зоны NodeGroup
типа CloudEphemeral. Саму NodeGroup CA не читает. Если группа пропала, проверьте `status.engine`
и способ обнаружения групп для этого движка. Пропавший аргумент MCM и пропавшее правило
приоритета CAPI могут иметь общую причину.

См. [scale-down и сборку образов](CLUSTER_AUTOSCALER_RU.md), [контракт регистрации
провайдера](REGISTRATION_CONTRACT_RU.md) и [контракт MachineTemplate](MACHINE_TEMPLATE_CONTRACT_RU.md).
Пути указаны относительно `modules/040-node-manager/`, для кода контроллера — относительно
`images/node-controller/src/internal/`.

## Обнаружение групп и приоритеты

Провайдер регистрирует движки (`machineClassKind` для MCM и `capiClusterKind` для CAPI), регион и зоны. node-controller сохраняет заполненный
`status.engine`. Если доступны оба движка, контроллер проверяет существующие MD (сначала MCM).
Когда MD ещё нет, он выбирает CAPI по умолчанию или MCM по непустой аннотации `node.deckhouse.io/use-mcm`.
См. `controller/nodegroup/derived_status/compute.go`.

Хук `hooks/scheduling/cluster_autoscaler.go` берёт один снимок NodeGroup. Он обрабатывает
только CloudEphemeral с обеими границами и движком CAPI или MCM. Группа масштабируется, если
`spec.cloudInstances.minPerZone < spec.cloudInstances.maxPerZone`.

| Параметр | CAPI | MCM |
|---|---|---|
| Deployment и Lease для выбора лидера | `cluster-autoscaler` | `cluster-autoscaler-mcm` |
| Провайдер | `clusterapi` | `mcm` |
| Условие запуска | Есть масштабируемая группа CAPI, даже если список MD ещё не опубликован | Есть MD масштабируемой группы MCM без отметки об удалении и непустой список аргументов |
| Значения Helm в `nodeManager.internal` | `deployAutoscaler` | `deployAutoscalerMCM`, `autoscalerMCMNodes` |
| Обнаружение и границы | `--node-group-auto-discovery=clusterapi:namespace=d8-cloud-instance-manager` и аннотации min/max | По одному `--nodes=<min>:<max>:d8-cloud-instance-manager.<name>` на каждый MD из списка, включая группы фиксированного размера |
| Правило приоритета для MD с именем `worker-abcd1234` | `^MachineDeployment/d8-cloud-instance-manager/worker-abcd1234$` | `^worker-abcd1234$` |

Оба Deployment используют общий образ, ServiceAccount `cluster-autoscaler` и ConfigMap приоритетов
в `d8-cloud-instance-manager`. Каждый процесс независимо сравнивает приоритеты, балансирует
похожие группы и отслеживает cooldown. Под, который подходит обоим движкам, может вызвать рост
обеих групп. Изменение только границ CAPI обновляет аннотации MD без смены аргументов Deployment.
При изменении аргументов MCM перезапускается под соответствующего Deployment.

### Список MachineDeployment

node-controller формирует имя MD в `controller/nodegroup/common/machinedeployments.go` по формуле
`[<prefix>-]<nodeGroup>-<первые восемь hex-символов sha256(clusterUUID + zone)>`.
Если `spec.cloudInstances.zones` не задано, контроллер объединяет зоны провайдера со значениями
аннотаций `zone` существующих MD MCM. Для имени MD контроллер берёт `spec.settings.prefix` из
глобального ModuleConfig, а при отсутствии префикса — `ClusterConfiguration.cloud.prefix`.

Если устаревший параметр `spec.settings.instancePrefix` в ModuleConfig `node-manager` задан
и отличается от префикса кластера 10 минут, срабатывает `NodeManagerInstancePrefixMismatch`.
Удалите этот параметр из ModuleConfig `node-manager`. Модуль его игнорирует, поэтому имена
существующих MD останутся прежними.

`controller/nodegroup/inventory.go` выбирает MD нужного движка по лейблу `node-group=<nodeGroup>`
и сортирует по имени. Хук берёт готовые имена из `status.machineDeployments`. Префикс и зоны
для этого ему не нужны.

| Состояние | Результат |
|---|---|
| Поле отсутствует | Список ещё не опубликован. Группа не даёт аргументов MCM и собственных правил приоритета. Обнаружение CAPI продолжается. Через 5 минут для CloudEphemeral с движком CAPI или MCM срабатывает `NodeGroupInventoryMissing`. |
| `[]` | Список опубликован, MD нет. Хук выдаёт тот же результат, алерт об отсутствии списка не срабатывает. |
| Есть `name`, у MD нет отметки об удалении | Хук использует границы группы для MCM и заданный приоритет для обоих движков. |
| `deleting: true` | Хук пропускает правило приоритета. MCM сохраняет `--nodes=0:0:d8-cloud-instance-manager.<name>` для распознавания существующих узлов. Одна такая запись не включает Deployment. CAPI по-прежнему обнаруживает группы самостоятельно. |

При ошибке получения списка или записи статуса сохраняется последнее опубликованное значение.
При обновлении новый хук может запуститься до первой публикации списка контроллером. Возможны
пауза в масштабировании MCM и временный переход на приоритет по умолчанию. Обновляйте и
откатывайте оба компонента вместе.

### Priority expander

При `--expander=priority,least-waste` хук группирует правила полного совпадения по
`spec.cloudInstances.priority` в `nodeManager.internal.clusterAutoscalerPriorities`.
Он экранирует имена MD через `regexp.QuoteMeta`, сортирует каждый список правил и аргументы MCM.
ID группы MCM содержит только имя, хотя в аргумент входит и пространство имён.
`templates/cluster-autoscaler/expander-cm.yaml` формирует ключ `priorities` в ConfigMap
`cluster-autoscaler-priority-expander`. Если есть хотя бы одно правило, хук добавляет `.*`
с приоритетом `1`. Если правил нет, шаблон записывает `{}`. Побеждает наивысший подходящий
приоритет, при равенстве выбирает `least-waste`.

## Шаблонные узлы

По шаблону CA проверяет, поместится ли ожидающий под на ещё не созданном узле. Если у найденной
группы нет подходящего NodeInfo, в Gardener 1.33–1.34 ошибка `No node info for` может прервать
scale-up всех групп этого CA. Начиная с 1.35 CA пропускает только затронутую группу.

### CAPI MachineDeployment

`controller/capi/capi_cloud.go` передаёт данные в `clusterautoscaler/capi/annotations.go`.
Патч `010` проверяет границы до обращения к инфраструктурному шаблону MD или MachineSet с нулём
реплик. CA пропускает группы без границ, с нулевым максимумом или максимумом ниже минимума.
Группы с равными положительными границами остаются. При нуле реплик провайдер дополнительно
проверяет, может ли построить шаблон.

| Поле | Формат | Значение | Когда пишется |
|---|---|---|---|
| Аннотация `cluster.x-k8s.io/cluster-api-autoscaler-node-group-min-size` | Целое число строкой | `minPerZone` | Всегда |
| Аннотация `cluster.x-k8s.io/cluster-api-autoscaler-node-group-max-size` | Целое число строкой | `maxPerZone` | Всегда |
| Аннотация `capacity.cluster-autoscaler.kubernetes.io/labels` | `key=value,key=value`, ключи отсортированы | `nodeTemplate.labels` и три системных лейбла: `node.deckhouse.io/group`, `node.deckhouse.io/type`, `node-role.kubernetes.io/<nodeGroup>` с пустым значением. При совпадении ключа побеждает системный лейбл. | Всегда |
| Аннотация `capacity.cluster-autoscaler.kubernetes.io/taints` | `key=value:Effect` или `key:Effect` через запятую, отсортированы | `nodeTemplate.taints` | Если у NodeGroup есть taints |
| Аннотации `capacity.cluster-autoscaler.kubernetes.io/cpu`, `.../memory` | Kubernetes quantity | Capacity шаблона, см. [Откуда берётся capacity](#откуда-берётся-capacity) | `maxPerZone > 0` и capacity вычислена |
| Аннотация `capacity.cluster-autoscaler.kubernetes.io/ephemeral-disk` | Kubernetes quantity | Оценка доступного ephemeral storage | Capacity вычислена и после вычета резервов kubelet на загрузочном диске остаётся место |
| `spec.replicas` | Целое число | См. [Владение полями](#владение-полями) | Всегда |
| `spec.template.spec.infrastructureRef` | `{apiGroup, kind, name}` | Инфраструктурный MachineTemplate | Всегда |

Для масштабирования с нуля нужны CPU и память. Аннотации MD имеют приоритет над одноимёнными
ресурсами в `status.capacity` инфраструктурного MachineTemplate. Для
подходящих групп дайте CA права `get`, `list` и `watch` на этот ресурс в Role и ClusterRole
в `templates/cluster-autoscaler/rbac-for-us.yaml`. Без прав ожидание синхронизации кеша может
заблокировать обнаружение групп даже при наличии аннотаций CPU и памяти.

`templateEphemeralStorage` вычитает из размера загрузочного диска резерв на вытеснение по
`nodefs` и системный резерв, округляя результат вниз до МиБ. Если kubelet использует отдельный
том, оценка может быть неточной. node-controller не добавляет автоматически лейблы топологии
для каждой зоны и аннотации GPU. Для подов с такими требованиями проверьте фактический шаблон
перед масштабированием с нуля.

### MCM MachineDeployment

`controller/capi/mcm_machinedeployment.go` вызывает `clusterautoscaler/mcm/annotations.go` только
при наличии `NodeCapacity`. Аннотация `zone` от этой проверки не зависит.

| Поле | Формат | Значение | Когда пишется |
|---|---|---|---|
| Аннотация `zone` | Строка | Зона | Всегда |
| Аннотация `cluster-autoscaler.kubernetes.io/scale-from-zero` | `"true"` | — | `minPerZone == 0`, `maxPerZone > 0` и capacity вычислена |
| Аннотации `cluster-autoscaler.kubernetes.io/node-cpu`, `node-memory` | Kubernetes quantity | Capacity, см. [Откуда берётся capacity](#откуда-берётся-capacity) | Так же |
| Аннотация `cluster-autoscaler.kubernetes.io/node-region` | Строка | `region` из регистрации | Так же |
| Аннотация `cluster-autoscaler.kubernetes.io/node-zone` | Строка | Зона | Так же |
| `spec.template.spec.nodeTemplate.metadata.labels` | Словарь | Те же три системных лейбла и `nodeTemplate.labels`. При совпадении ключа побеждает `nodeTemplate.labels`. | Всегда |
| `spec.template.spec.nodeTemplate.spec.taints` | Список `{key, value, effect}` | `nodeTemplate.taints` | Если у NodeGroup есть taints |
| `spec.template.spec.class.kind` | Строка | `machineClassKind` из регистрации | Всегда |
| `spec.replicas` | Целое число | См. [Владение полями](#владение-полями) | Всегда |

Для классов машин конкретных провайдеров патч `003` читает эти аннотации, устанавливает
`topology.kubernetes.io/region` и `topology.kubernetes.io/zone` и задаёт лимит в 110 подов,
`50378260Ki` ephemeral storage и ноль GPU. CPU и память разбирает `resource.MustParse`.
Некорректное значение может аварийно завершить CA. При положительном минимуме и отсутствии
зарегистрированных узлов у MCM может не быть шаблона даже при известном размере InstanceClass.

При рассинхронизации списка с состоянием кластера поведение зависит от того, где отсутствует MD.

- MD ещё есть в `--nodes`, но уже удалён. Патч `008` пропускает отсутствующий в кеше MD.
  При ответе API NotFound во время очистки аннотации он запоминает старый UID. Новый MD
  с тем же именем и другим UID снова может попасть в список групп CA.
- MD существует, но ещё не попал в `--nodes`. Gardener начиная с 1.35 и патч `012` на 1.33–1.34
  считают его узлы неуправляемыми. Остальные настроенные группы продолжают масштабироваться.
  Ошибки чтения MachineSet или поиска его владельца по-прежнему возвращаются вызывающему коду.

### Откуда берётся capacity

При `maxPerZone > 0` функция из `clusterautoscaler/capacity/capacity.go` определяет CPU и память
по InstanceClass из `spec.cloudInstances.classReference`. Используется каталог
`InstanceTypesCatalog/for-cluster-autoscaler`. Для неизвестного kind оба значения в
`spec.capacity` должны быть ненулевыми.

| Kind | Источник |
|---|---|
| `YandexInstanceClass`, `ZvirtInstanceClass`, `DynamixInstanceClass` | `cores`, `memory` (MiB) |
| `VsphereInstanceClass` | `numCPUs`, `memory` (MiB) |
| `DVPInstanceClass` | `virtualMachine.cpu.cores`, `virtualMachine.memory.size` |
| `AWSInstanceClass` (`instanceType`), `AzureInstanceClass` (`machineSize`), `GCPInstanceClass` (`machineType`), `OpenStackInstanceClass` (`flavorName`) | тип в каталоге, затем `spec.capacity` |
| `VCDInstanceClass` (`sizingPolicy`), `HuaweiCloudInstanceClass` (`flavorName`) | только тип в каталоге |
| Неизвестный kind | `spec.capacity` |

Если при нулевом минимуме расчёт завершился ошибкой, проверка NodeGroup не проходит для обоих
движков. При положительном минимуме CAPI выдаёт предупреждение и создаёт MD без аннотаций
capacity. У MCM такого предупреждения нет. И ошибка, и предупреждение через 10 минут вызывают
`NodeGroupCapacityMissing`. См. `controller/nodegroup/derived_status/checks.go`.

## Ошибка scale-up и переход к другой группе

Группа с меньшим приоритетом может помочь, если под всё ещё нуждается в ресурсах и подходит
для этой группы. Патч `005` передаёт CA в том числе ошибки создания машин MCM, не связанные
с квотой. Патч `006` на 1.33–1.35 исключает из подсчёта ожидаемые узлы групп в backoff или
без активного запроса на рост. В Gardener 1.36 эти проверки уже есть. Патч `007` на 1.36
учитывает долго не регистрирующиеся узлы при проверке таймаута, чтобы CA не счёл такой запрос
успешным раньше времени.

## Резерв standby

Для масштабируемой группы хук `hooks/scheduling/discover_standby_ng.go` рассчитывает число
резервных подов по `spec.cloudInstances.standby`. Значения `0` и `0%` отключают резерв.
Процент берётся от максимума группы (`maxPerZone × число зон`) с округлением вниз. Лимит равен
числу готовых резервных подов плюс максимум группы минус число существующих узлов. Узлы NotReady
младше 15 минут из лимита не вычитаются. При положительной настройке хук запрашивает хотя бы
один резервный под.

Шаблон `templates/standby-holder/deployment.yaml` задаёт рассчитанное число реплик Deployment
`standby-holder-<nodeGroup>`. В `NodeGroup.status.standby` хук записывает число готовых резервных
подов. Пока часть подов ожидает размещения, это число может быть меньше заданного. При отключении
резерва хук удаляет поле из статуса.

Под запрашивает `standbyHolder.overprovisioningRate` процентов от минимальных значений allocatable
CPU и памяти в группе. Сначала учитываются доступные для планирования Ready-узлы, затем любые
узлы с данными по обоим ресурсам. Если таких узлов нет, за основу берутся 1 CPU и 2 ГиБ.
Приоритет `-1` выше порога `-10`, поэтому ожидающий под может вызвать scale-up. Ошибка настройки
отключает резерв только этой группы и через 5 минут вызывает `NodeGroupStandbyInvalid`.

## Владение полями

CA меняет `spec.replicas` при scale-up и scale-down. Перед применением MD node-controller читает
его из API через `APIReader`. Функция `calculateReplicas` в `controller/capi/machinedeployment.go`
начинает с минимума, сохраняет текущее значение внутри диапазона и ограничивает его за пределами
диапазона. При `minPerZone >= maxPerZone` она возвращает максимум. Чтение из кеша может отменить
недавнее изменение CA.

Перед удалением CA добавляет узлу taint `ToBeDeletedByClusterAutoscaler`. В CAPI он ставит
на Machine аннотацию `cluster.x-k8s.io/delete-machine`. В MCM патч `004` выставляет
`machinepriority.machine.sapcloud.io` на Machine и сохраняет аннотацию MD
`node.machine.sapcloud.io/trigger-deletion-by-mcm` для учёта ожидающих удаления машин.
node-controller не включает эти аннотации удаления в server-side apply.

### Аннотации на Node и DaemonSet

- node-controller ставит `cluster-autoscaler.kubernetes.io/scale-down-disabled: "true"` на узлы
  CloudPermanent, CloudStatic и Static (`controller/nodetemplate`).
- У DaemonSet, поды которого должны работать, пока узел не удалён, есть аннотация
  `cluster-autoscaler.kubernetes.io/enable-ds-eviction: "false"` (хелпер
  `helm_lib_prevent_ds_eviction_annotation`). См.
  [`CLUSTER_AUTOSCALER_DS_EVICTION_RU.md`](CLUSTER_AUTOSCALER_DS_EVICTION_RU.md).

Патч `002` пропускает перенос подов Kruise Advanced DaemonSet при симуляции. Проверка PDB для них
блокирует удаление при `currentHealthy <= 1`. В смешанных кластерах патч `009` исключает пустые
после нормализации provider ID из поиска CAPI. Распознавание Static-узла не задаёт его MD
границы масштабирования.

## Инварианты

Нумерация соответствует таблице тестов в
`images/node-controller/src/internal/clusterautoscaler/README.md`.

1. Вычисляйте имя MD в одном месте. Суффикс должен совпадать с именами MachineClass и Secret MCM.
2. Используйте одно пространство имён для обнаружения групп, MD, RBAC, правил приоритета и аргументов MCM.
3. Храните ключи аннотаций в `clusterautoscaler` и его пакетах провайдеров.
4. Сохраняйте форматы количественных значений, лейблов и taints.
5. Передавайте capacity CAPI для любого положительного максимума, включая фиксированные группы.
6. Сохраняйте выставленное CA число реплик в пределах заданных границ.
7. Применяйте только поля node-controller. Сохраняйте аннотации удаления CA.
8. Сверяйте лейблы и taints шаблона с реальным узлом.
9. Публикуйте `nodeCapacity` в элементе NodeGroup только для масштабирования с нуля. Оно влияет на
   `configurationChecksum`. Сохраняйте исходное значение `rootDisk` из каталога при сериализации,
   даже если фактический размер загрузочного диска `BootDisk` отличается.

## Чек-лист для модуля cloud-provider

- [ ] Зарегистрируйте движок, регион, зоны и kind InstanceClass. Проверьте capacity в
      `TestAllInstanceClassKindsCovered`, включая внешние провайдеры вроде DVP.
- [ ] Для CAPI проверьте права на шаблон, для MCM — имена класса и Secret.
- [ ] Сверьте аргументы и приоритеты с `clusterautoscaler/testdata/contract.golden.yaml`.
      Запустите `TestContractGolden` в node-controller и `TestContractParity` в хуках.
- [ ] Проверьте масштабирование с нуля, приоритеты и выселение подов у провайдера.
      См. [сценарии тестирования](../../e2e/cluster-autoscaler/README.md) и
      [список патчей](../../images/cluster-autoscaler/patches/README.md).
