---
title: "Модуль descheduler: примеры"
description: "Примеры перераспределения нагрузки и защиты подов от вытеснения с помощью модуля descheduler в Deckhouse Platform."
---

Примеры на этой странице — манифесты объектов Descheduler. Создайте объект по манифесту одним из следующих способов:

{% tabs descheduler_create %}
{% tab "Веб-интерфейс" %}

1. Перейдите в раздел «Система» → «Управление системой» → «Кластер» → «Планирование» → «Deschedulers».
1. Нажмите «Создать».
1. Перейдите на вкладку «YAML», вставьте манифест и нажмите «Применить».

{% endtab %}
{% tab "CLI" %}

Сохраните манифест в файл `descheduler.yaml` и примените его:

```shell
d8 k apply -f descheduler.yaml
```

{% endtab %}
{% endtabs %}

## Настройка интервала перераспределения подов

Чтобы настроить, как часто модуль `descheduler` будет запускать цикл перераспределения подов, используйте параметр [`deschedulingInterval`](configuration.html#parameters-deschedulinginterval). Этот параметр задаёт частоту проверки, но не гарантирует вытеснение в каждом цикле. Условия вытеснения задаются в объекте Descheduler.

Например, чтобы запускать `descheduler` каждые 5 минут, укажите `deschedulingInterval: Frequent`:

{% tabs descheduler_interval %}
{% tab "Веб-интерфейс" %}

1. Перейдите в раздел «Система» → «Управление системой» → «Кластер» → «Платформа» → «Модули».
1. Откройте модуль `descheduler` и перейдите на вкладку «Настройки».
1. Задайте для параметра `deschedulingInterval` значение `Frequent` и сохраните изменения.

{% endtab %}
{% tab "CLI" %}

Задайте параметр в ModuleConfig `descheduler`:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: descheduler
spec:
  version: 2
  settings:
    deschedulingInterval: Frequent
  # ...
```

{% endtab %}
{% endtabs %}

## Перераспределение подов с перегруженных узлов

[При включённом модуле `descheduler`](configuration.html#enable) примените приведённый ниже манифест объекта Descheduler. Стратегия выбирает узлы с загрузкой CPU не выше 20% как возможные назначения и вытесняет поды с узлов с загрузкой выше 50%. Источник загрузки определяется настройкой `metricsSource: Default`:

```yaml
apiVersion: deckhouse.io/v1alpha2
kind: Descheduler
metadata:
  name: low-node-utilization
spec:
  strategies:
    lowNodeUtilization:
      enabled: true
      thresholds:
        cpu: 20
      targetThresholds:
        cpu: 50
```

Ожидаемый результат: при наличии подходящих узлов назначения и подов, допускающих вытеснение, нагрузка перераспределяется с узлов выше порога 50%. Поды защищённых категорий и запросы, нарушающие PodDisruptionBudget, не обрабатываются как обычные кандидаты.

## Балансировка относительно средней загрузки

Стратегия использует отклонения на 5 процентных пунктов от средней загрузки CPU Ready-узлов. Например, при среднем значении 40% узлы с загрузкой не выше 35% считаются недостаточно нагруженными, а выше 45% — избыточно нагруженными. Лимит задаёт не более двух вытеснений с узла за цикл и учитывает фоновые вытеснения:

```yaml
apiVersion: deckhouse.io/v1alpha2
kind: Descheduler
metadata:
  name: low-node-utilization-deviation
spec:
  strategies:
    lowNodeUtilization:
      enabled: true
      useDeviationThresholds: true
      thresholds:
        cpu: 5
      targetThresholds:
        cpu: 5
      evictionLimits:
        node: 2
```

Ожидаемый результат: при выполнении условий вытеснения стратегия уменьшает отклонение нагрузки от среднего значения. Под виртуальной машины, который ещё мигрирует с узла, занимает место в лимите. Достижение диапазона не гарантируется: оно зависит от доступных узлов и ограничений подов.

## Балансировка по загрузке CPU за 15 минут

Включите [модуль `prometheus`](/modules/prometheus/configuration.html#enable) и используйте интервал `Moderate` или `Rare` для `descheduler`. Источник `Prometheus` усредняет загрузку CPU узлов за 15 минут. Усреднение уменьшает влияние кратковременных всплесков, но не исключает их влияние полностью. Не задавайте `evictionLimits.node`: в этом режиме он увеличивает число вытеснений с узла за цикл:

```yaml
apiVersion: deckhouse.io/v1alpha2
kind: Descheduler
metadata:
  name: low-node-utilization-prometheus
spec:
  strategies:
    lowNodeUtilization:
      enabled: true
      metricsSource: Prometheus
      useDeviationThresholds: true
      thresholds:
        cpu: 5
      targetThresholds:
        cpu: 5
```

Ожидаемый результат: стратегия выбирает кандидатов по отклонению от средней загрузки на 5 процентных пунктов и вытесняет не более одного пода с каждого избыточно нагруженного узла за цикл. При недоступности Prometheus или отсутствии данных хотя бы для одного Ready-узла балансировка этой стратегии пропускается.

## Концентрация подов на меньшем числе узлов

Задайте `spec.schedulerName: high-node-utilization` в шаблоне подов целевой нагрузки, как описано [в профилях планировщика](/modules/control-plane-manager/faq.html#профили-планировщика). Для Deployment это поле `spec.template.spec.schedulerName`. Затем примените манифест объекта Descheduler.

```yaml
apiVersion: deckhouse.io/v1alpha2
kind: Descheduler
metadata:
  name: high-node-utilization
spec:
  strategies:
    highNodeUtilization:
      enabled: true
      thresholds:
        cpu: 50
        memory: 50
```

Ожидаемый результат: стратегия вытесняет подходящие поды с узлов, на которых запросы CPU и памяти не превышают 50% доступных ресурсов. Вытесненные поды после пересоздания используют профиль `high-node-utilization` со стратегией `MostAllocated` и предпочитают узлы с большей долей уже запрошенных ресурсов. Удаление освободившихся узлов требует автоматического масштабирования.

## Защита подов по StorageClass

Параметр [`protectedStorageClasses`](cr.html#descheduler-v1alpha2-spec-protectedstorageclasses) исключает из обработки поды с PersistentVolumeClaim из указанных StorageClass. Замените `local-path` на имя класса хранилища, который требуется защитить:

```yaml
apiVersion: deckhouse.io/v1alpha2
kind: Descheduler
metadata:
  name: protect-local-storage
spec:
  protectedStorageClasses:
    - local-path
  strategies:
    lowNodeUtilization:
      enabled: true
      thresholds:
        cpu: 20
      targetThresholds:
        cpu: 50
```

Ожидаемый результат: поды с PersistentVolumeClaim из StorageClass `local-path` исключаются из кандидатов. Защита также действует, если PersistentVolumeClaim не найден или его `storageClassName` пуст. Аннотация `descheduler.alpha.kubernetes.io/evict` обходит этот фильтр.

Чтобы отключить защиту по StorageClass, удалите `protectedStorageClasses`. Пустой список недопустим.

## Проверка результата

После применения манифеста из примеров выше проверьте события вытеснения и журналы модуля:

```shell
d8 k get events -A --field-selector reportingComponent=sigs.k8s.io.descheduler
d8 k logs deployment/descheduler \
  -n d8-descheduler \
  -c descheduler \
  --since=30m
```

События модуля показывают обработанные вытеснения, кроме [фоновых](./#вытеснение-в-фоновом-режиме): живая миграция виртуальной машины событие не создаёт. Отсутствие вытеснений само по себе не означает ошибку: проверьте наличие подходящих узлов, пороги и ограничения подов.

## Диагностика

Ошибка чтения данных о загрузке останавливает балансировку соответствующей стратегии в текущем цикле. Порядок действий зависит от сообщения в журнале:

| Сообщение | Причина | Действие |
| --- | --- | --- |
| `unable to find metric entry for` | В ответе Prometheus нет данных для узла | Проверьте сбор метрик node-exporter для этого узла и дождитесь как минимум двух успешных опросов |
| `unable to find node` | Metrics API не вернул необходимые метрики узла | Проверьте доступность зарегистрированного Metrics API и данные узла |
| `pod does not fit on any other node` | Другие узлы не удовлетворяют условиям размещения пода | Проверьте доступные ресурсы, селекторы, taints и состояние узлов |

Если сообщение не появляется в журнале, задайте для [`logLevel`](configuration.html#parameters-loglevel) значение `Debug` на время диагностики: на этом уровне записывается, почему под не был вытеснен. После устранения причины верните прежний уровень, чтобы сократить объём журналов.
