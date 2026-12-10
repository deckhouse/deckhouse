---
title: "Планировщик"
permalink: ru/admin/configuration/app-scaling/pod-eviction/scheduler.html
description: "Настройка планировщика Kubernetes в Deckhouse Platform. Политики планирования подов, выбор узлов, распределение ресурсов и оптимизация распределения рабочих нагрузок в кластере."
lang: ru
---

## Распределение подов

Планировщик размещает поды на узлах с учётом доступных ресурсов и заданных правил. Его поведение можно расширить с помощью плагинов и настроек размещения в Deckhouse Platform.

### Общее устройство планировщика

Планировщик (scheduler) — это компонент, отвечающий за распределение подов между узлами кластера на основе доступных ресурсов и заданных правил. Он выбирает наиболее подходящий узел для запуска каждого пода, учитывая множество факторов, таких как доступность CPU и памяти, расположение данных, топологию сети, лейблы узлов и специфические требования приложений.

Планировщик работает поэтапно, проходя через несколько фаз, в каждой из которых задействуются различные плагины. Эти плагины оценивают узлы на соответствие заданным критериям и помогают выбрать оптимальный вариант для размещения пода.

Основные задачи планировщика:

- Фильтрация (Filtering) — определение узлов, которые соответствуют требованиям пода.
- Оценка (Scoring) — присвоение баллов узлам на основе различных критериев (чем выше балл, тем лучше узел).
- Принятие решения (Binding) — назначение пода на лучший узел по итогам оценки.

Используемые плагины могут работать в одной или нескольких фазах. Например, один плагин может участвовать только в фильтрации, а другой — как в фильтрации, так и в оценке.

Примеры плагинов:

- ImageLocality (фаза: Scoring) — отдаёт предпочтение узлам, на которых уже есть образы контейнеров, необходимые для пода. Это помогает сократить время развёртывания, так как контейнеру не нужно загружать образ с удалённого репозитория.

- TaintToleration (фазы: Filtering, Scoring) — реализует механизм taints и tolerations. Позволяет избежать назначения подов на узлы с нежелательными характеристиками или, наоборот, принудительно размещать их на специальных узлах (например, с выделенными ресурсами).

- NodePorts (фаза: Filtering) — проверяет, есть ли у узла свободные порты, необходимые для работы пода. Это особенно важно для сервисов с фиксированными NodePort, так как на одном узле не может быть двух подов, использующих один и тот же порт.

С полным списком плагинов можно ознакомиться [в документации Kubernetes](https://kubernetes.io/docs/reference/scheduling/config/#scheduling-plugins).

### Этапы планирования подов

Процесс назначения подов на узлы в Deckhouse Platform проходит через несколько ключевых этапов. Планировщик анализирует доступные узлы, применяет различные критерии фильтрации и оценки, а затем выбирает наиболее подходящий узел для запуска пода.

На первой фазе Filtering активируются плагины фильтрации, которые из всех доступных узлов выбирают те, которые удовлетворяют определённым условиям фильтрации (например, taints, nodePorts, nodeName, unschedulable и другие).

Если узлы распределены по различным зонам (availability zones), Deckhouse Platform чередует выбор зон, чтобы избежать размещения всех подов в одной зоне. Например, если узлы расположены так:

```console
Zone 1: Node 1, Node 2, Node 3, Node 4
Zone 2: Node 5, Node 6
```

То выбор будет происходить в таком порядке:

```console
Node 1, Node 5, Node 2, Node 6, Node 3, Node 4
```

Важно отметить, что планировщик не проверяет все узлы в кластере, а лишь их часть, что оптимизирует процесс планирования. Количество проверяемых узлов зависит от размера кластера:

- В небольших кластерах (≤50 узлов) проверяются все узлы;
- В средних кластерах (100 узлов) — 50% узлов;
- В очень крупных кластерах (5000 узлов) — 10% узлов;
- Минимальный порог — 5% узлов, если их количество превышает 5000.

После завершения этапа фильтрации начинается фаза оценки (Scoring). На этом этапе каждый узел из отфильтрованного списка получает баллы от различных scoring-плагинов, которые анализируют его характеристики и соответствие требованиям пода.

Каждый плагин оценивает узел по своему критерию и присваивает ему определённое количество баллов. Затем все оценки суммируются, формируя общий рейтинг узла.

Основные факторы, которые учитываются при оценке:

- Загрузка узла (`pod capacity`) — учитывается доступное количество CPU и памяти. Узлы с большим количеством свободных ресурсов получают более высокий балл.
- Локальность образов контейнеров (ImageLocality) — узлы, на которых уже загружены необходимые образы контейнеров, получают преимущество.
- Учёт `affinity` и `anti-affinity` — если под должен размещаться рядом с определёнными подами или, наоборот, быть от них изолирован, узлы, соответствующие этим требованиям, получают более высокий приоритет.
- Доступность хранилища (`volume provisioning`) — узлы, на которых доступны необходимые PersistentVolumes, оцениваются выше.

После суммирования всех оценок узел с наибольшим итоговым баллом выбирается для запуска пода.

Если несколько узлов получили одинаковую максимальную оценку, выбор происходит случайным образом, чтобы избежать неэффективного предсказуемого распределения нагрузки.

### Как изменить или расширить логику работы планировщика

Планировщик можно гибко настраивать и расширять с помощью дополнительных плагинов. Это позволяет адаптировать его поведение под специфические требования кластера, например, учитывать нестандартные метрики, особые правила распределения рабочих нагрузок или приоритетность узлов.

Каждый такой плагин представляет собой вебхук, который должен соответствовать следующим требованиям:

- Использование TLS — соединение с плагином должно быть защищено с использованием TLS.
- Доступность — плагин должен быть развёрнут как сервис внутри кластера и доступен через HTTP(S).
- Поддержка стандартных `Verbs` — плагин должен поддерживать стандартные операции планировщика:
  - `filterVerb = filter` — участвует в фильтрации узлов перед выбором места для пода.
  - `prioritizeVerb = prioritize` — участвует в оценке узлов на этапе Scoring.
- Кеширование информации об узлах — предполагается, что все подключаемые плагины могут кешировать информацию об узле (параметр `nodeCacheCapable: true`) для повышения производительности.

Подключение расширенного (extender) плагина осуществляется через ресурс [KubeSchedulerWebhookConfiguration](/modules/control-plane-manager/cr.html#kubeschedulerwebhookconfiguration). Ресурс определяет конфигурацию внешнего вебхука планировщика (kube-scheduler) и позволяет учитывать более сложные условия при планировании нагрузки в кластере, например:

- размещение подов приложений ближе к узлам хранения данных;
- приоритизация узлов в зависимости от их состояния (сетевой нагрузки, состояния подсистемы хранения);
- разделение узлов на зоны.

Пример подключения внешнего плагина планировщика через вебхук:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: KubeSchedulerWebhookConfiguration
metadata:
  name: sds-replicated-volume
webhooks:
- weight: 5
  failurePolicy: Ignore
  clientConfig:
    service:
      name: scheduler
      namespace: d8-sds-replicated-volume
      port: 8080
      path: /scheduler
    caBundle: ABCD=
  timeout: 5s
```

{% alert level="danger" %}
Если используется параметр `failurePolicy: Fail`, то при сбое работы вебхука планировщик полностью прекратит свою работу, и новые поды не смогут быть запущены. Тщательно протестируйте работу расширяемых плагинов перед развёртыванием в production-окружении.
{% endalert %}

### Дополнительные механизмы управления размещением подов

Deckhouse Platform предоставляет гибкие механизмы для управления размещением подов в кластере. Эти механизмы позволяют оптимизировать балансировку нагрузки, повышать отказоустойчивость и изолировать системные и рабочие нагрузки.

Основные способы управления размещением подов:

- Использование лейблов узлов ([`NodeGroup.spec.nodeTemplate.labels`](/modules/node-manager/cr.html#nodegroup-v1-spec-nodetemplate-labels)). Позволяет явно указать, на каких узлах должны запускаться определённые поды, с помощью `spec.nodeSelector` или `spec.affinity.nodeAffinity`.
- Настройка taints и tolerations. Позволяет ограничить запуск подов только на определённых узлах, предотвращая их размещение на неподходящих узлах.
- Использование пользовательских toleration-ключей ([`settings.modules.placement.customTolerationKeys`](../../../../reference/api/global.html#parameters-modules-placement-customtolerationkeys)). Позволяет управлять запуском критически важных компонентов Deckhouse (например, CNI и CSI) на выделенных узлах.

1. Использование nodeSelector — позволяет явно указывать узлы, на которых должны запускаться поды. Это делается путём назначения лейблов узлам и последующего использования `spec.nodeSelector` в манифесте пода. Пример:

   Предположим, узел `kube-system-1` предназначен для сервисов мониторинга. Добавьте на него лейбл:

   ```shell
   d8 k label node kube-system-1 node-role/monitoring=""
   ```

   Теперь, чтобы развернуть поды **только** на этом узле, в Deployment добавляется nodeSelector:

   ```yaml
   nodeSelector:
    node-role/monitoring: ""
   ```

1. Использование taints и tolerations — в отличие от nodeSelector, taints позволяют запретить запуск подов на узлах, если у них нет соответствующего toleration. Это гарантирует, что на узле будут запускаться только определённые сервисы. Пример:

   Например, есть узел `kube-frontend-1`, который предназначен только [для Ingress-контроллеров](../../../../glossary.html#ingress-controller). Добавим на него taint:

   ```shell
   d8 k taint node kube-frontend-1 node-role/frontend="":NoExecute
   ```

   Теперь на этом узле не будет запускаться ничего, кроме подов, у которых есть соответствующий toleration:

   ```yaml
   tolerations:
   - effect: NoExecute
     key: node-role/frontend
   ```

   Это позволяет защитить узел от случайного запуска на нём других подов, не относящихся к его предназначению.

1. Deckhouse Platform поддерживает [механизм `customTolerationKeys`](../../../../reference/api/global.html#parameters-modules-placement-customtolerationkeys), который позволяет явно определять допустимые toleration-ключи. Это полезно, если требуется разместить системные сервисы (CNI, CSI и другие) на определённых узлах. Пример:

   ```yaml
   customTolerationKeys:
   - dedicated.example.com
   - node-dedicated.example.com/master
   ```

   Этот механизм позволяет:

   - Разделять узлы на зоны, выделяя одни под Ingress-контроллеры, другие под системные сервисы (Prometheus, VPN, CoreDNS).
   - Изолировать критически важные приложения [от системных компонентов](../../../../glossary.html#system-component), избегая конкуренции за ресурсы.

### Профили планировщика

Планировщик поддерживает несколько профилей, которые определяют стратегию размещения подов в кластере. В зависимости от выбранного профиля поды будут распределяться на узлы с разной логикой балансировки нагрузки.

- `default-scheduler` — стандартный профиль, который старается равномерно распределять поды по узлам, отдавая предпочтение менее загруженным.
- `high-node-utilization` — профиль, который размещает поды на более загруженных узлах. Это может быть полезно в сценариях, когда необходимо разместить рабочие нагрузки на меньшем числе узлов и освободить неиспользуемые узлы для дальнейшего выключения или перераспределения ресурсов.

Для выбора профиля планировщика укажите его в параметре `spec.schedulerName` манифеста пода. Пример:

```yaml
apiVersion: v1
kind: Pod
metadata:
  name: scheduler-example
  labels:
    name: scheduler-example
spec:
  schedulerName: high-node-utilization
  containers:
  - name: example-pod
    image: registry.k8s.io/pause:2.0  
```

## Перераспределение подов

Deckhouse Platform может перераспределять поды по узлам после изменения состояния кластера.
С заданным интервалом он вытесняет поды, которые подходят под условия активных стратегий, и планировщик размещает новые поды с учётом текущего состояния кластера.
Например, Deckhouse Platform может переносить поды с перегруженных узлов, уплотнять поды на меньшем числе узлов перед уменьшением кластера и возвращать обратно те поды, которые снова подходят под их правила affinity.

Чтобы использовать [перераспределение подов](../../../../glossary.html#pod-redistribution), [включите модуль `descheduler`](/modules/descheduler/configuration.html#enable) и создайте объект Descheduler с нужными стратегиями.
Настройки модуля необязательны: модуль работает со значениями по умолчанию.

### Создание Descheduler

Объект [Descheduler](/modules/descheduler/cr.html#descheduler) задаёт стратегии, а также поды и узлы, к которым они применяются.
В кластере может быть несколько объектов Descheduler, и каждый из них работает независимо.
Примеры на этой странице — манифесты Descheduler: создайте объект по любому из них одним из следующих способов.

{% tabs descheduler_create %}
{% tab "Веб-интерфейс" %}

1. Перейдите в раздел «Система» → «Управление системой» → «Кластер» → «Планирование» → «Deschedulers».
1. Нажмите «Создать».
1. Введите имя объекта в поле «Наименование».
1. На вкладке «Конфигурация» в блоке «Стратегии» включите нужные стратегии и задайте их пороги.
   Чтобы задать параметры, которых нет в форме, или использовать манифест из примеров на этой странице, перейдите на вкладку «YAML» и измените манифест.
1. Нажмите «Применить».

Созданный объект появится в списке раздела «Deschedulers».

{% endtab %}
{% tab "CLI" %}

Сохраните манифест объекта Descheduler в файл `descheduler.yaml` и примените его:

```shell
d8 k apply -f descheduler.yaml
```

Чтобы проверить созданные объекты, выполните команду:

```shell
d8 k get deschedulers
```

{% endtab %}
{% endtabs %}

### Настройки модуля

Настройки модуля задают, как часто модуль проверяет кластер и насколько подробно пишет журнал:

- [`deschedulingInterval`](/modules/descheduler/configuration.html#parameters-deschedulinginterval) — интервал между циклами перераспределения. `Frequent` запускает цикл каждые 5 минут, `Moderate` — каждые 15 минут, `Rare` — каждые 30 минут. Интервал задаёт частоту проверки кластера, но не гарантирует вытеснение в каждом цикле;
- [`logLevel`](/modules/descheduler/configuration.html#parameters-loglevel) — уровень логирования модуля. На уровне `Debug` записывается, почему под не был вытеснен; этот уровень используется [для диагностики](#проверка-результата-и-диагностика).

Например, чтобы запускать цикл перераспределения каждые 5 минут, задайте для `deschedulingInterval` значение `Frequent`:

{% tabs descheduler_settings %}
{% tab "Веб-интерфейс" %}

1. Перейдите в раздел «Система» → «Управление системой» → «Кластер» → «Платформа» → «Модули».
1. Откройте модуль `descheduler` и перейдите на вкладку «Настройки».
1. Задайте для параметра `deschedulingInterval` значение `Frequent` и сохраните изменения.

{% endtab %}
{% tab "CLI" %}

Выполните команду:

```shell
d8 k patch moduleconfig descheduler --type merge -p '{"spec":{"version":2,"settings":{"deschedulingInterval":"Frequent"}}}'
```

{% endtab %}
{% endtabs %}

### Ограничение обрабатываемых подов и узлов

Следующие параметры используют селекторы лейблов Kubernetes для отбора кандидатов на вытеснение и проверки узлов назначения:

- [`spec.podLabelSelector`](/modules/descheduler/cr.html#descheduler-v1alpha2-spec-podlabelselector) — выбирает поды по лейблам;
- [`spec.namespaceLabelSelector`](/modules/descheduler/cr.html#descheduler-v1alpha2-spec-namespacelabelselector) — выбирает поды по лейблам их неймспейсов;
- [`spec.nodeLabelSelector`](/modules/descheduler/cr.html#descheduler-v1alpha2-spec-nodelabelselector) — по лейблам выбирает узлы, которые Descheduler проверяет как узлы назначения перед вытеснением. Под с узла вне селектора тоже может быть вытеснен, если он помещается на выбранный узел и проходит остальные проверки.

Каждый селектор поддерживает поля `matchLabels` и `matchExpressions` с операторами `In`, `NotIn`, `Exists` и `DoesNotExist`.

#### Порог приоритета подов

Параметр [`spec.priorityClassThreshold`](/modules/descheduler/cr.html#descheduler-v1alpha2-spec-priorityclassthreshold) ограничивает вытеснение подами, приоритет которых ниже порога.
Если параметр не задан, порогом служит приоритет класса `system-cluster-critical`.

Порог задаётся одним из двух способов:

- по имени класса: с `priorityClassThreshold.name` вытесняются только поды с приоритетом ниже [указанного класса приоритета](./priority-classes.html);
- по числовому значению: с `priorityClassThreshold.value` вытесняются поды с приоритетом ниже указанного целого числа.

Следующий Descheduler вытесняет только поды с приоритетом ниже класса `high-priority`:

```yaml
apiVersion: deckhouse.io/v1alpha2
kind: Descheduler
metadata:
  name: custom
spec:
  priorityClassThreshold:
    name: high-priority
  strategies:
    removeDuplicates:
      enabled: true
```

#### Защита подов по StorageClass

Параметр [`spec.protectedStorageClasses`](/modules/descheduler/cr.html#descheduler-v1alpha2-spec-protectedstorageclasses) исключает из вытеснения поды с PersistentVolumeClaim из перечисленных StorageClass.
Используйте его для подов, данные которых остаются на одном узле, например с локальными томами.

Следующий Descheduler выравнивает загрузку CPU и не вытесняет поды с PersistentVolumeClaim из StorageClass `local-path`. Замените `local-path` на имя StorageClass, который нужно защитить:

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

Защита также действует, если PersistentVolumeClaim не найден или его `storageClassName` пуст.
Чтобы отключить защиту, удалите `protectedStorageClasses`: пустой список недопустим.

### Какие поды не вытесняются

Без аннотации `descheduler.alpha.kubernetes.io/evict` модуль не вытесняет под в следующих случаях:

- под находится в неймспейсе `d8-*` или `kube-system`;
- под имеет [класс приоритета](../../../../glossary.html#priority-class) `system-cluster-critical` или `system-node-critical`;
- приоритет пода не ниже [порога приоритета](#порог-приоритета-подов);
- под не подходит под селектор `spec.podLabelSelector`;
- под использует [локальное хранилище](../../../../glossary.html#local-storage) (том `emptyDir` или `hostPath`), а параметр [`spec.evictLocalStoragePods`](/modules/descheduler/cr.html#descheduler-v1alpha2-spec-evictlocalstoragepods) не равен `true`;
- под использует PersistentVolumeClaim [из защищённого StorageClass](#защита-подов-по-storageclass);
- под принадлежит DaemonSet;
- под является статическим, mirror- или завершающимся подом;
- у пода нет владельца, и он не находится в фазе `Failed`.

Аннотация `descheduler.alpha.kubernetes.io/evict` снимает эти ограничения для отдельного пода. Следующие ограничения действуют на все поды, в том числе на поды с аннотацией:

- под находится в неймспейсе, который не выбирает селектор `spec.namespaceLabelSelector`;
- для пода нет другого подходящего узла;
- вытеснение нарушает [PodDisruptionBudget](https://kubernetes.io/docs/concepts/workloads/pods/disruptions/): Kubernetes отклоняет запрос на вытеснение.

Полный перечень ограничений приведён в разделе [«Ограничения»](/modules/descheduler/#ограничения) документации модуля.

Стратегии `LowNodeUtilization`, `HighNodeUtilization` и `RemovePodsViolatingInterPodAntiAffinity` рассматривают поды в порядке возрастания приоритета. При равном приоритете порядок QoS такой: `BestEffort`, `Burstable`, `Guaranteed`.

### Стратегии перераспределения

Раздел [`spec.strategies`](/modules/descheduler/cr.html#descheduler-v1alpha2-spec-strategies) объекта Descheduler перечисляет стратегии, которые нужно включить и настроить.
У каждой стратегии есть флаг `enabled`, по умолчанию он равен `false`.

#### Уплотнение подов на меньшем числе узлов

Стратегия `HighNodeUtilization` концентрирует рабочие нагрузки на меньшем числе узлов: она вытесняет поды с недостаточно нагруженных узлов, чтобы они разместились на остальных узлах.
Вместе с автомасштабированием кластера это уменьшает число узлов.

Чтобы вытесненные поды размещались на более загруженных узлах, используйте профиль планировщика [`high-node-utilization`](#профили-планировщика).
Задайте `spec.schedulerName: high-node-utilization` в шаблоне подов целевой рабочей нагрузки. В Deployment это поле `spec.template.spec.schedulerName`.
Этот профиль нельзя установить как профиль по умолчанию. Для виртуальных машин стратегия не подходит: в VirtualMachine нельзя указать профиль планировщика.

Узел считается недостаточно нагруженным, если использование его ресурсов не выше всех значений [`thresholds`](/modules/descheduler/cr.html#descheduler-v1alpha2-spec-strategies-highnodeutilization-thresholds).
Использование рассчитывается по сумме запросов подов, а не по фактическому потреблению.
Если ресурс не указан в `thresholds`, его порог равен 100.

Следующий Descheduler вытесняет поды с узлов, на которых запросы CPU и памяти не превышают 50% доступных ресурсов.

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

{% alert level="warning" %}
В GKE нельзя настроить планировщик по умолчанию, но можно использовать стратегию `optimize-utilization` или развернуть второй пользовательский планировщик.
{% endalert %}

#### Перераспределение подов с перегруженных узлов

Стратегия `LowNodeUtilization` загружает узлы равномернее: она вытесняет поды с избыточно нагруженных узлов, предполагая, что планировщик разместит их на недостаточно нагруженных узлах.

- Узел считается недостаточно нагруженным, если использование его ресурсов не выше всех значений [`thresholds`](/modules/descheduler/cr.html#descheduler-v1alpha2-spec-strategies-lownodeutilization-thresholds).
- Узел считается избыточно нагруженным, если использование его ресурсов превышает хотя бы одно значение [`targetThresholds`](/modules/descheduler/cr.html#descheduler-v1alpha2-spec-strategies-lownodeutilization-targetthresholds).
- Поды на узлах с использованием между `thresholds` и `targetThresholds` не вытесняются.

Разделы `thresholds` и `targetThresholds` не могут быть пустыми и должны перечислять одни и те же ресурсы.

Следующий Descheduler вытесняет поды с узлов с загрузкой CPU выше 50%, если есть узлы с загрузкой не выше 20%:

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

Источник данных об использовании ресурсов узлов зависит от кластера:

- Если в кластере зарегистрирована API-группа `metrics.k8s.io`, стратегия использует фактическое потребление ресурсов из Metrics API. В Deckhouse Platform API-группу предоставляет модуль `prometheus-metrics-adapter`, который включён в [наборах модулей](../../../../glossary.html#module-bundle) `Default` и `Managed`.
- Если API-группа не зарегистрирована, использование рассчитывается по сумме запросов подов, как это делает kube-scheduler.

В кластерах с включённым модулем `control-plane-manager` стратегия вытесняет под, только если kube-scheduler разместит его на недостаточно нагруженном узле.

#### Балансировка относительно средней загрузки

По умолчанию `thresholds` и `targetThresholds` задаются абсолютными процентами.
С [`useDeviationThresholds: true`](/modules/descheduler/cr.html#descheduler-v1alpha2-spec-strategies-lownodeutilization-usedeviationthresholds) они отсчитываются от средней загрузки узлов в состоянии Ready.

Следующий Descheduler удерживает узлы в пределах ±5 процентных пунктов от средней загрузки CPU.
Например, при среднем значении 40% узлы с загрузкой не выше 35% считаются недостаточно нагруженными, а выше 45% — избыточно нагруженными.
Параметр [`evictionLimits.node`](/modules/descheduler/cr.html#descheduler-v1alpha2-spec-strategies-lownodeutilization-evictionlimits-node) допускает не более двух вытеснений с узла за цикл:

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

Достижение диапазона не гарантируется: оно зависит от доступных узлов и ограничений подов.

#### Балансировка по загрузке CPU за 15 минут

Мгновенная загрузка реагирует на кратковременные всплески нагрузки.
Чтобы выравнивать узлы по устойчивой нагрузке, задайте [`metricsSource: Prometheus`](/modules/descheduler/cr.html#descheduler-v1alpha2-spec-strategies-lownodeutilization-metricssource): стратегия будет использовать загрузку CPU узла, усреднённую за последние 15 минут.

Для источника `Prometheus` действуют следующие требования:

- модуль [`prometheus`](/modules/prometheus/configuration.html#enable) включён. Если он выключен, стратегия использует источник по умолчанию;
- используется только ключ `cpu` в `thresholds` и `targetThresholds`, и он обязателен в обоих разделах;
- [интервал перераспределения](#настройки-модуля) — `Moderate` или `Rare`: среднее значение отражает вытеснения с задержкой до 15 минут;
- `evictionLimits.node` не задан: с этим источником стратегия вытесняет по одному поду с каждого избыточно нагруженного узла за цикл, а параметр увеличивает это число.

Следующий Descheduler выбирает узлы по отклонению на 5 процентных пунктов от средней загрузки CPU за 15 минут:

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

Если Prometheus недоступен или у него нет данных хотя бы для одного узла в состоянии Ready, стратегия этого Descheduler пропускает цикл.

#### Удаление дубликатов подов

Стратегия `RemoveDuplicates` не допускает запуска на одном узле нескольких подов одного контроллера (ReplicaSet, ReplicationController, StatefulSet) или одного Job.
Если на узле работают два или больше таких подов, стратегия вытесняет лишние, чтобы они распределились по кластеру.
Так бывает, например, после того как отказавшие узлы снова становятся доступны.

Чтобы включить стратегию, задайте `strategies.removeDuplicates.enabled`:

```yaml
spec:
  strategies:
    removeDuplicates:
      enabled: true
```

#### Вытеснение подов с большим числом перезапусков

Стратегия `RemovePodsHavingTooManyRestarts` вытесняет под, когда суммарное число перезапусков его контейнеров достигает порога [`podRestartThreshold`](/modules/descheduler/cr.html#descheduler-v1alpha2-spec-strategies-removepodshavingtoomanyrestarts-podrestartthreshold).
Перезапуски init-контейнеров не учитываются.
`CrashLoopBackOff` — один из возможных симптомов. Под в фазе `Running` тоже может стать кандидатом, если число перезапусков достигло порога.

Чтобы включить стратегию, задайте `strategies.removePodsHavingTooManyRestarts.enabled`:

```yaml
spec:
  strategies:
    removePodsHavingTooManyRestarts:
      enabled: true
```

#### Вытеснение подов, нарушающих правила anti-affinity

Стратегия `RemovePodsViolatingInterPodAntiAffinity` проверяет обязательные [правила inter-pod anti-affinity](https://kubernetes.io/docs/concepts/scheduling-eviction/assign-pod-node/#inter-pod-affinity-and-anti-affinity) каждого пода.
Допустим, у подов `podB` и `podC` заданы обязательные правила inter-pod anti-affinity, запрещающие размещать их на одном узле с `podA`. Если все три пода работают на одном узле, кандидатами на вытеснение становятся `podB` и `podC` при прохождении остальных проверок.

Чтобы включить стратегию, задайте `strategies.removePodsViolatingInterPodAntiAffinity.enabled`:

```yaml
spec:
  strategies:
    removePodsViolatingInterPodAntiAffinity:
      enabled: true
```

#### Вытеснение подов, нарушающих правила node affinity

Стратегия `RemovePodsViolatingNodeAffinity` вытесняет поды, которые больше не соответствуют своим правилам [node affinity](https://kubernetes.io/docs/concepts/scheduling-eviction/assign-pod-node/#node-affinity).
Параметр [`nodeAffinityType`](/modules/descheduler/cr.html#descheduler-v1alpha2-spec-strategies-removepodsviolatingnodeaffinity-nodeaffinitytype) задаёт проверяемые типы правил:

- `requiredDuringSchedulingIgnoredDuringExecution` — если узел перестаёт соответствовать правилу, например после удаления лейбла, а другой доступный узел ему соответствует, стратегия вытесняет под;
- `preferredDuringSchedulingIgnoredDuringExecution` — если в кластере появляется узел, который соответствует предпочтительному правилу, стратегия вытесняет под с узла, на котором он был размещён.

Чтобы включить стратегию, задайте `strategies.removePodsViolatingNodeAffinity.enabled`:

```yaml
spec:
  strategies:
    removePodsViolatingNodeAffinity:
      enabled: true
      nodeAffinityType:
        - requiredDuringSchedulingIgnoredDuringExecution
        - preferredDuringSchedulingIgnoredDuringExecution
```

#### Вытеснение подов, нарушающих ограничения распределения по топологии

Стратегия `RemovePodsViolatingTopologySpreadConstraint` вытесняет поды, которые нарушают [ограничения распределения по топологии](https://kubernetes.io/docs/concepts/workloads/pods/pod-topology-spread-constraints/).
Она вытесняет минимальное число подов, необходимое, чтобы выровнять домены топологии в пределах `maxSkew` каждого ограничения, например после восстановления зоны после сбоя.

Чтобы включить стратегию, задайте `strategies.removePodsViolatingTopologySpreadConstraint.enabled`:

```yaml
spec:
  strategies:
    removePodsViolatingTopologySpreadConstraint:
      enabled: true
```

### Вытеснение в фоновом режиме

Некоторые поды нельзя вытеснить сразу. Например, под виртуальной машины сначала переносится на другой узел [живой миграцией](../../../../glossary.html#live-migration), которая может занимать минуты.
Модуль отслеживает такие незавершённые вытеснения и не отправляет для пода новый запрос, пока под не покинет узел.
Это поведение включено всегда и не требует настройки.

Незавершённые вытеснения занимают место в лимите [`evictionLimits.node`](/modules/descheduler/cr.html#descheduler-v1alpha2-spec-strategies-lownodeutilization-evictionlimits-node) стратегии `LowNodeUtilization`. Без параметра модуль не ограничивает число одновременных вытеснений в фоновом режиме.

Вытеснение в фоновом режиме не создаёт событие на поде и не отображается на дашборде «Descheduler / Workload Happiness». Принятые запросы считает метрика `descheduler_pods_evicted_total` с лейблом `result="background"`.

[Перебалансировка виртуальных машин](../../../../glossary.html#vm-rebalancing) описана в разделе [«Перебалансировка ВМ»](../../high-reliability-and-availability/vm-reliability.html#перебалансировка-вм).

### Проверка результата и диагностика

После создания Descheduler проверьте события вытеснения и журнал модуля:

```shell
d8 k get events -A --field-selector reportingComponent=sigs.k8s.io.descheduler
```

```shell
d8 k logs deployment/descheduler \
  -n d8-descheduler \
  -c descheduler \
  --since=30m
```

События создаются для всех вытеснений, кроме [фоновых](#вытеснение-в-фоновом-режиме).
Отсутствие вытеснений само по себе не означает ошибку: проверьте наличие подходящих узлов, пороги и ограничения подов.
При ошибке чтения данных о загрузке соответствующая стратегия пропускает текущий цикл. Порядок действий зависит от сообщения в журнале:

| Сообщение | Причина | Действие |
| --- | --- | --- |
| `unable to find metric entry for` | В ответе Prometheus нет данных для узла | Проверьте сбор метрик node-exporter для этого узла и дождитесь как минимум двух успешных опросов |
| `unable to find node` | Metrics API не вернул необходимые метрики узла | Проверьте доступность зарегистрированного Metrics API и данные узла |
| `pod does not fit on any other node` | Другие узлы не удовлетворяют условиям размещения пода | Проверьте доступные ресурсы, селекторы, taints и состояние узлов |

Если причины нет в журнале, задайте для [`logLevel`](#настройки-модуля) значение `Debug` на время диагностики: на этом уровне записывается, почему под не был вытеснен.
После устранения причины верните прежний уровень, чтобы сократить объём журналов.

При включённом модуле `prometheus` [дашборд](../../../../glossary.html#dashboard) Grafana «Descheduler / Workload Happiness» показывает результат перераспределения:
состояние рабочих нагрузок (перезапуски, завершения из-за нехватки памяти и поды в фазах `Pending`, `Failed` и `Unknown`), разницу загрузки узлов и вытеснения по стратегиям, результатам, неймспейсам и узлам.
