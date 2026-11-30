---
title: "Модуль descheduler"
description: "Модуль descheduler Deckhouse Platform вытесняет поды по условиям активных стратегий, чтобы планировщик разместил их заново с учётом текущего состояния кластера."
relatedLinks:
  - title: "Перераспределение подов"
    url: /products/kubernetes-platform/documentation/v1/admin/configuration/app-scaling/pod-eviction/scheduler.html
  - title: "Перебалансировка виртуальных машин"
    url: /products/kubernetes-platform/documentation/v1/admin/configuration/high-reliability-and-availability/vm-reliability.html
---

Модуль помогает администраторам перераспределять рабочие нагрузки после изменения состояния кластера. Он вытесняет поды, которые подходят под условия активных [стратегий](#стратегии), после чего планировщик кластера размещает новые поды с учётом текущих правил. Поды, которые нельзя вытеснить сразу, например поды виртуальных машин, покидают узел [в фоновом режиме](#вытеснение-в-фоновом-режиме): виртуальная машина не пересоздаётся, а переносится на другой узел живой миграцией.

Работа модуля описывается кастомным ресурсом [Descheduler](cr.html#descheduler): каждый объект Descheduler задаёт стратегии, а также поды и узлы, к которым они применяются. Модуль анализирует состояние кластера с интервалом, заданным в параметре [`deschedulingInterval`](configuration.html#parameters-deschedulinginterval), по умолчанию каждые 15 минут.

Модуль основан на проекте [descheduler](https://github.com/kubernetes-sigs/descheduler).

## Основные возможности

Модуль решает следующие задачи:

- перераспределяет поды с перегруженных узлов на менее нагруженные;
- концентрирует поды на меньшем числе узлов для последующего сокращения кластера;
- уменьшает концентрацию одинаковых подов одного контроллера на одном узле;
- вытесняет поды, нарушающие node affinity, pod anti-affinity или ограничения распределения по топологии;
- вытесняет поды, достигшие заданного числа перезапусков контейнеров;
- ограничивает вытеснение для выбранных подов, неймспейсов и узлов, а также подов с приоритетом ниже заданного порога и выбранным StorageClass;
- учитывает фоновое вытеснение, в том числе живые миграции виртуальных машин.

## Как работает модуль

Для перераспределения нагрузки модуль использует правила, указанные в объекте [Descheduler](cr.html#descheduler):

1. Администратор создаёт объект Descheduler, в котором настраивает необходимые стратегии.
1. В каждом цикле модуль оценивает состояние узлов и подов по выбранным источникам данных.
1. Модуль выбирает кандидатов в соответствии с настроенными стратегиями и проверяет условия вытеснения.
1. Kubernetes обрабатывает запросы на вытеснение, а планировщик размещает новые поды.

Сценарии перераспределения с пошаговой настройкой описаны в разделе [«Перераспределение подов»](/products/kubernetes-platform/documentation/v1/admin/configuration/app-scaling/pod-eviction/scheduler.html#перераспределение-подов) документации Deckhouse Platform.

## Стратегии

Стратегии включаются и настраиваются в секции [`spec.strategies`](cr.html#descheduler-v1alpha2-spec-strategies) Descheduler. Стратегии `LowNodeUtilization`, `HighNodeUtilization` и `RemovePodsViolatingInterPodAntiAffinity` рассматривают поды в порядке возрастания приоритета. При равном приоритете порядок QoS такой: `BestEffort`, `Burstable`, `Guaranteed`.

Следующие параметры используют селекторы лейблов Kubernetes для отбора кандидатов на вытеснение и проверки узлов назначения:

- [`spec.podLabelSelector`](cr.html#descheduler-v1alpha2-spec-podlabelselector) — отбирает поды по лейблам;
- [`spec.namespaceLabelSelector`](cr.html#descheduler-v1alpha2-spec-namespacelabelselector) — отбирает поды по лейблам их неймспейсов;
- [`spec.nodeLabelSelector`](cr.html#descheduler-v1alpha2-spec-nodelabelselector) — по лейблам выбирает узлы, которые Descheduler проверяет как узлы назначения перед вытеснением. Под с узла вне селектора тоже может быть вытеснен, если он помещается на выбранный узел и проходит остальные проверки.

Виртуальную машину Descheduler обрабатывает как её под. Пользовательские лейблы VirtualMachine переносятся на этот под, поэтому `spec.podLabelSelector` отбирает и виртуальные машины.

Параметр [`spec.priorityClassThreshold`](cr.html#descheduler-v1alpha2-spec-priorityclassthreshold) ограничивает обработку подами, приоритет которых ниже заданного порога.

### HighNodeUtilization

Стратегия размещает поды компактнее. Она определяет недостаточно нагруженные узлы и вытесняет с них поды, чтобы поды разместились на меньшем числе узлов. Вместе с автоматическим масштабированием узлов это сокращает количество узлов.

Недостаточно нагруженный узел — узел, использование ресурсов которого не выше всех пороговых значений, заданных в секции [`spec.strategies.highNodeUtilization.thresholds`](cr.html#descheduler-v1alpha2-spec-strategies-highnodeutilization-thresholds).

Чтобы вытесненные поды размещались на более загруженных узлах, используйте профиль планировщика [`high-node-utilization`](/modules/control-plane-manager/faq.html#профили-планировщика).
Задайте `spec.schedulerName: high-node-utilization` в шаблоне подов целевой рабочей нагрузки. В Deployment это поле `spec.template.spec.schedulerName`.
Этот профиль нельзя установить как профиль по умолчанию. Для виртуальных машин стратегия не подходит: в VirtualMachine нельзя указать профиль планировщика.

Стратегия включается параметром [`spec.strategies.highNodeUtilization.enabled`](cr.html#descheduler-v1alpha2-spec-strategies-highnodeutilization-enabled).

Использование ресурсов узла учитывает [extended-ресурсы](https://kubernetes.io/docs/tasks/configure-pod-container/extended-resource/) и рассчитывается по сумме [запросов](https://kubernetes.io/docs/concepts/configuration/manage-resources-containers/#requests-and-limits) подов, а не по фактическому потреблению. Лимиты игнорируются. Это соответствует работе kube-scheduler, который использует тот же принцип при размещении подов на узлах.

Стратегия всегда использует запросы подов независимо от того, зарегистрирована ли в кластере API-группа `metrics.k8s.io` (раздел [«Поставщик метрик»](#поставщик-метрик)).

{% alert level="warning" %}
В GKE нельзя настроить планировщик по умолчанию, но можно использовать стратегию `optimize-utilization` или развернуть второй пользовательский планировщик.
{% endalert %}

### LowNodeUtilization

Стратегия нагружает узлы равномернее. Она определяет недостаточно нагруженные узлы и вытесняет поды с избыточно нагруженных узлов. Стратегия предполагает, что вытесненные поды будут пересозданы на недостаточно нагруженных узлах при обычном поведении планировщика.

Недостаточно нагруженный узел — узел, использование ресурсов которого не выше всех пороговых значений, заданных в секции [`spec.strategies.lowNodeUtilization.thresholds`](cr.html#descheduler-v1alpha2-spec-strategies-lownodeutilization-thresholds).

Избыточно нагруженный узел — узел, использование ресурсов которого больше хотя бы одного из пороговых значений, заданных в секции [`spec.strategies.lowNodeUtilization.targetThresholds`](cr.html#descheduler-v1alpha2-spec-strategies-lownodeutilization-targetthresholds).

Узлы с использованием ресурсов в диапазоне между `thresholds` и `targetThresholds` считаются оптимально нагруженными. Поды с таких узлов не вытесняются.

Стратегия включается параметром [`spec.strategies.lowNodeUtilization.enabled`](cr.html#descheduler-v1alpha2-spec-strategies-lownodeutilization-enabled).

По умолчанию `thresholds` и `targetThresholds` задают абсолютные значения в процентах.

Если параметр [`spec.strategies.lowNodeUtilization.useDeviationThresholds`](cr.html#descheduler-v1alpha2-spec-strategies-lownodeutilization-usedeviationthresholds) равен `true`, они отсчитываются от средней нагрузки всех узлов кластера в состоянии Ready.
Узел считается недостаточно нагруженным, если использование ресурсов на нём не выше среднего значения за вычетом `thresholds`, и избыточно нагруженным, если оно выше среднего значения с прибавлением `targetThresholds`.
Например, при средней загрузке CPU 40% параметры `thresholds: {cpu: 5}` и `targetThresholds: {cpu: 5}` делают узлы с загрузкой не выше 35% недостаточно нагруженными, а выше 45% избыточно нагруженными.
Так стратегия удерживает узлы в коридоре ±5% от среднего значения.

Секции `thresholds` и `targetThresholds` не должны быть пустыми и должны содержать одинаковый набор ресурсов. Без `useDeviationThresholds: true` значение `thresholds` каждого ресурса не должно превышать его значение в `targetThresholds`. При нарушении этих требований descheduler прекращает выполнение стратегий, а ошибка видна только в логе descheduler.

Чтобы вытеснять поды постепенно, задайте параметр [`spec.strategies.lowNodeUtilization.evictionLimits.node`](cr.html#descheduler-v1alpha2-spec-strategies-lownodeutilization-evictionlimits-node) — максимальное количество подов, которые стратегия вытесняет с одного узла за один цикл работы модуля. Виртуальная машина, которая ещё мигрирует с узла, занимает место в лимите в каждом цикле. Поэтому для виртуальных машин параметр ограничивает количество одновременных миграций с одного узла. Без параметра модуль это количество не ограничивает.

Источник данных об использовании ресурсов узла зависит от того, зарегистрирована ли в кластере API-группа `metrics.k8s.io` (раздел [«Поставщик метрик»](#поставщик-метрик)):

- Если API-группа не зарегистрирована, использование ресурсов учитывает [extended-ресурсы](https://kubernetes.io/docs/tasks/configure-pod-container/extended-resource/) и рассчитывается по сумме [запросов](https://kubernetes.io/docs/concepts/configuration/manage-resources-containers/#requests-and-limits) подов, а не по фактическому потреблению. Лимиты игнорируются. Это соответствует работе kube-scheduler, который использует тот же принцип при размещении подов на узлах.
- Если API-группа зарегистрирована, стратегия использует фактическое потребление ресурсов из Metrics API вместо запросов. Значения близки к выводу `d8 k top`, но перестают совпадать с оценкой kube-scheduler: узел с исчерпанными запросами может считаться недостаточно нагруженным, и поды с него не вытесняются.

#### Загрузка CPU, усреднённая за 15 минут

Мгновенные значения из Metrics API и запросы подов реагируют на кратковременные всплески нагрузки. Чтобы балансировать узлы по устойчивой нагрузке, задайте параметру [`spec.strategies.lowNodeUtilization.metricsSource`](cr.html#descheduler-v1alpha2-spec-strategies-lownodeutilization-metricssource) значение `Prometheus`. Тогда стратегия использует загрузку CPU узла, усреднённую за последние 15 минут. Prometheus кластера рассчитывает её по данным node-exporter.

В этом режиме стратегия работает следующим образом:

- Используется только ключ `cpu` из `thresholds` и `targetThresholds` как процент CPU узла. Ключ обязателен в обеих секциях, остальные ключи игнорируются.
- Должен быть включён модуль `prometheus`. Если модуль выключен, стратегия работает как со значением `Default`, а в лог Deckhouse Platform записывается предупреждение.
- С `useDeviationThresholds: true` стратегия удерживает узлы в коридоре вокруг средней по кластеру загрузки CPU за 15 минут.
- Стратегия не может оценить вклад одного пода в среднее значение, поэтому за цикл вытесняет с каждого избыточно нагруженного узла один под. Если задан `evictionLimits.node`, стратегия вытесняет с каждого избыточно нагруженного узла до указанного количества подов: в этом режиме параметр увеличивает число вытеснений. Не задавайте `evictionLimits.node` с этим источником.
- Среднее значение отражает вытеснения с задержкой до 15 минут. [С интервалом работы](configuration.html#parameters-deschedulinginterval) `Frequent` узел остаётся избыточно нагруженным несколько циклов после вытеснений и с него повторно вытесняются поды. С этим источником используйте интервал `Moderate` или `Rare`.
- Если Prometheus недоступен или в нём нет данных хотя бы для одного узла в состоянии Ready, стратегия этого Descheduler пропускает цикл. Данных для узла нет, если на нём не работает node-exporter или его не удаётся опросить, либо если узел только добавлен и ещё не опрошен дважды. Остальные объекты Descheduler продолжают работать.

Пример Descheduler для этого режима приведён на странице [«Примеры»](examples.html).

#### Проверка узла назначения

В кластерах с включённым модулем `control-plane-manager` стратегия перед вытеснением пода запрашивает у kube-scheduler предполагаемый узел назначения. kube-scheduler выполняет для пода пробный цикл планирования без исходного узла и возвращает узлы с наибольшей оценкой.

Стратегия использует ответ следующим образом:

- Под вытесняется, только если каждый узел с наибольшей оценкой в этом цикле недостаточно нагружен по `thresholds` этого же Descheduler. С `useDeviationThresholds: true` это значит не выше среднего значения за вычетом `thresholds`. Собственных порогов у проверки нет.
- Если kube-scheduler разместил бы под на узле, который не является недостаточно нагруженным, или не нашёл для него узла, под остаётся на месте, и стратегия проверяет следующий под того же узла.
- Под также остаётся на месте, если kube-scheduler не ответил или ответил ошибкой: без проверки стратегия под не вытесняет.
- На время проверки kube-scheduler приостанавливает обычное планирование, поэтому число проверок ограничено. После 5 проверок подов одного избыточно нагруженного узла, которые не разрешили вытеснение, узел ждёт следующего цикла. После 100 проверок за цикл Descheduler больше не вытесняет поды до следующего цикла.
- Если проверка не нашла для пода подходящего узла или один из узлов с наибольшей оценкой не является недостаточно нагруженным, остальные поды того же контроллера на исходном узле в этом цикле не проверяются.
- Для виртуальной машины проверяется её текущий под. Целевой под живой миграции создаётся по той же спецификации виртуальной машины, поэтому результат проверки близок к фактическому размещению, но может от него отличаться.

Проверка действует для каждого Descheduler с включённой стратегией `lowNodeUtilization` и не отключается. В управляемом Kubernetes, где модуль `control-plane-manager` выключен, стратегия работает без проверки. Метрика `descheduler_simulate_target_check_total` считает проверки по результату.

### RemoveDuplicates

Стратегия не допускает работы нескольких подов-дубликатов на одном узле. Дубликаты — поды одного контроллера (ReplicaSet, ReplicationController, StatefulSet) или одного Job в одном неймспейсе с одинаковыми образами контейнеров. Если на узле работают два дубликата или больше, модуль вытесняет лишние поды, чтобы они лучше распределились по кластеру. Поды виртуальных машин дубликатами не считаются: у пода каждой виртуальной машины свой владелец.

Такая ситуация возникает, если часть узлов кластера вышла из строя и поды с них были перемещены на другие узлы. Когда вышедшие из строя узлы снова доступны, стратегия вытесняет дублирующиеся поды с других узлов.

Стратегия включается параметром [`spec.strategies.removeDuplicates.enabled`](cr.html#descheduler-v1alpha2-spec-strategies-removeduplicates-enabled).

### RemovePodsHavingTooManyRestarts

Стратегия вытесняет поды со слишком большим количеством перезапусков. Под становится кандидатом на вытеснение, когда суммарное число перезапусков его контейнеров достигает порога [`spec.strategies.removePodsHavingTooManyRestarts.podRestartThreshold`](cr.html#descheduler-v1alpha2-spec-strategies-removepodshavingtoomanyrestarts-podrestartthreshold). Перезапуски init-контейнеров не учитываются.

`CrashLoopBackOff` — один из возможных симптомов. Под в фазе `Running` тоже может стать кандидатом, если число перезапусков достигло порога.

Стратегия включается параметром [`spec.strategies.removePodsHavingTooManyRestarts.enabled`](cr.html#descheduler-v1alpha2-spec-strategies-removepodshavingtoomanyrestarts-enabled).

### RemovePodsViolatingInterPodAntiAffinity

Стратегия `RemovePodsViolatingInterPodAntiAffinity` проверяет обязательные [правила inter-pod anti-affinity](https://kubernetes.io/docs/concepts/scheduling-eviction/assign-pod-node/#inter-pod-affinity-and-anti-affinity) каждого пода.

Допустим, у подов `podB` и `podC` заданы обязательные правила inter-pod anti-affinity, запрещающие размещать их на одном узле с `podA`. Если все три пода работают на одном узле, кандидатами на вытеснение становятся `podB` и `podC` при прохождении остальных проверок.

Стратегия включается параметром [`spec.strategies.removePodsViolatingInterPodAntiAffinity.enabled`](cr.html#descheduler-v1alpha2-spec-strategies-removepodsviolatinginterpodantiaffinity-enabled).

### RemovePodsViolatingNodeAffinity

Стратегия вытесняет поды, которые нарушают [правила node affinity](https://kubernetes.io/docs/concepts/scheduling-eviction/assign-pod-node/#node-affinity).

В зависимости от параметра [`spec.strategies.removePodsViolatingNodeAffinity.nodeAffinityType`](cr.html#descheduler-v1alpha2-spec-strategies-removepodsviolatingnodeaffinity-nodeaffinitytype) стратегия рассматривает правило `requiredDuringSchedulingIgnoredDuringExecution` node affinity пода как правило `requiredDuringSchedulingRequiredDuringExecution`, а правило `preferredDuringSchedulingIgnoredDuringExecution` как правило `preferredDuringSchedulingPreferredDuringExecution`.

Пример для `nodeAffinityType: requiredDuringSchedulingIgnoredDuringExecution`. Под размещён на узле, который на момент планирования соответствовал правилу `requiredDuringSchedulingIgnoredDuringExecution` node affinity. Если со временем узел перестанет соответствовать правилу и появится другой доступный узел, который ему соответствует, стратегия вытеснит под с узла, на котором он был размещён изначально.

Пример для `nodeAffinityType: preferredDuringSchedulingIgnoredDuringExecution`. Под размещён на узле, потому что на момент планирования не было других узлов, которые соответствуют правилу `preferredDuringSchedulingIgnoredDuringExecution` node affinity. Если со временем в кластере появится доступный узел, который соответствует этому правилу, стратегия вытеснит под с узла, на котором он был размещён изначально.

Стратегия включается параметром [`spec.strategies.removePodsViolatingNodeAffinity.enabled`](cr.html#descheduler-v1alpha2-spec-strategies-removepodsviolatingnodeaffinity-enabled).

### RemovePodsViolatingTopologySpreadConstraint

Стратегия вытесняет поды, которые нарушают [ограничения распределения по топологии](https://kubernetes.io/docs/concepts/workloads/pods/pod-topology-spread-constraints/). Вытесняется минимальное количество подов, необходимое для приведения доменов топологии в соответствие с `maxSkew` каждого ограничения. Например, стратегия перераспределяет поды между зонами после восстановления зоны из аварии.

Стратегия включается параметром [`spec.strategies.removePodsViolatingTopologySpreadConstraint.enabled`](cr.html#descheduler-v1alpha2-spec-strategies-removepodsviolatingtopologyspreadconstraint-enabled).

## Поставщик метрик

Если в кластере зарегистрирована API-группа `metrics.k8s.io`, модуль обнаруживает её и переключает [стратегию](#lownodeutilization) `LowNodeUtilization` на фактическое потребление ресурсов из Metrics API вместо запросов подов.
В Deckhouse Platform API-группу предоставляет модуль `prometheus-metrics-adapter`.
Модуль включён в наборах `Default` и `Managed`, поэтому этот режим обычно активен.
В других кластерах API-группу предоставляет, например, [metrics-server](https://github.com/kubernetes-sigs/metrics-server).

Модуль переключается по наличию APIService, а не по его доступности.
Значения в параметрах [`thresholds`](cr.html#descheduler-v1alpha2-spec-strategies-lownodeutilization-thresholds) и [`targetThresholds`](cr.html#descheduler-v1alpha2-spec-strategies-lownodeutilization-targetthresholds) в этом случае задают процент от ёмкости узла, занятой по фактическому потреблению, а не по запросам подов.
Потребление CPU и памяти учитывает весь узел, включая системные демоны, и сглаживается скользящим средним, поэтому изменение проявляется примерно за минуту.
Для `pods` по-прежнему используется число подов.
На стратегию `HighNodeUtilization` это не влияет: она всегда использует запросы подов.

Действий от пользователя не требуется. Если API-группа зарегистрирована после запуска модуля, под `descheduler` автоматически перезапускается с обновлёнными настройками.

Если API-группа `metrics.k8s.io` не зарегистрирована в кластере, использование ресурсов оценивается по запросам подов.

## Вытеснение в фоновом режиме

Модуль поддерживает вытеснение в фоновом режиме — возможность `EvictionsInBackground` проекта descheduler в статусе alpha ([KEP-1397](https://github.com/kubernetes-sigs/descheduler/issues/1397)). Возможность всегда включена, отдельной настройки модуля для неё нет.

Обычно каждое вытеснение завершается сразу: запрос к eviction API либо выполняется, либо отклоняется. Для некоторых рабочих нагрузок вытеснение таким способом невозможно. Например, поду виртуальной машины сначала требуется живая миграция, которая может занимать минуты и требовать повторных попыток.

Под с аннотацией `descheduler.alpha.kubernetes.io/request-evict-only` вытесняется в фоновом режиме следующим образом:

1. Модуль отправляет для пода запрос к eviction API.
1. Под не удаляется. Запрос принимается к исполнению, и в ответ приходит код `429 Too Many Requests` с сообщением, которое содержит `Eviction triggered evacuation`. Такой ответ означает, что вытеснение запущено, а не отклонено. Ответ `429` с другим сообщением модуль считает неудачным вытеснением.
1. На время вытеснения, например живой миграции, на под устанавливается аннотация `descheduler.alpha.kubernetes.io/eviction-in-progress`.
1. Когда вытеснение завершается, под удаляется с исходного узла.

Для виртуальных машин обе аннотации устанавливает модуль `virtualization`, задавать их вручную не требуется.

Модуль отслеживает такие поды и не отправляет для них новый запрос, пока под не будет удалён или пока с него не снимут аннотацию `descheduler.alpha.kubernetes.io/eviction-in-progress`. Запрос отправляется повторно в следующих случаях:

- аннотация `descheduler.alpha.kubernetes.io/eviction-in-progress` не появилась на поде, и с момента запроса прошло 10–20 минут;
- под `descheduler` перезапустился до появления аннотации. Под перезапускается при изменении `spec` любого объекта Descheduler.

Отслеживаемые поды занимают место в лимите [`spec.strategies.lowNodeUtilization.evictionLimits.node`](cr.html#descheduler-v1alpha2-spec-strategies-lownodeutilization-evictionlimits-node). Другого лимита для фоновых вытеснений нет: остальные стратегии и стратегия `LowNodeUtilization` без этого параметра не ограничивают число одновременных фоновых вытеснений.

Фоновое вытеснение не создаёт событие на поде и не учитывается в метрике `descheduler_pod_evictions_total`. Принятые запросы, включая повторные, считает метрика `descheduler_pods_evicted_total` с лейблом `result="background"`.

Поды без аннотации `descheduler.alpha.kubernetes.io/request-evict-only` вытесняются как обычно. В кластерах, где ни один контроллер не отвечает на запрос вытеснения описанным образом, возможность ничего не меняет.

## Ограничения

Вытеснение зависит от защиты подов, доступных узлов и ограничений рабочей нагрузки. Часть ограничений можно снять для отдельного пода аннотацией `descheduler.alpha.kubernetes.io/evict`. Для виртуальной машины аннотацию нельзя задать в VirtualMachine: модуль `virtualization` не переносит аннотации с префиксом `descheduler.alpha.kubernetes.io/` на под виртуальной машины.

### Ограничения, которые снимает аннотация

На под с аннотацией `descheduler.alpha.kubernetes.io/evict` ограничения из этой таблицы не действуют. Такой под вытесняется, если это допускают [ограничения, которые действуют всегда](#ограничения-которые-действуют-всегда). Без аннотации модуль не вытесняет поды, которые подходят хотя бы под одно из условий:

| Условие | Как изменить |
| --- | --- |
| Под находится в неймспейсе `d8-*` или `kube-system` | — |
| Под имеет класс приоритета `system-cluster-critical` или `system-node-critical` | — |
| Приоритет пода не ниже значения [`spec.priorityClassThreshold`](cr.html#descheduler-v1alpha2-spec-priorityclassthreshold) | Повысьте порог |
| Под не подходит под селектор [`spec.podLabelSelector`](cr.html#descheduler-v1alpha2-spec-podlabelselector) | Измените селектор |
| Под использует локальное хранилище: том `emptyDir` или `hostPath`. Под это условие подходят и поды виртуальных машин | Задайте параметр [`spec.evictLocalStoragePods: true`](cr.html#descheduler-v1alpha2-spec-evictlocalstoragepods) |
| Под использует PersistentVolumeClaim из StorageClass, указанного в параметре [`spec.protectedStorageClasses`](cr.html#descheduler-v1alpha2-spec-protectedstorageclasses) | Уберите StorageClass из списка |
| Под принадлежит [DaemonSet](https://kubernetes.io/docs/concepts/workloads/controllers/daemonset/) | — |
| Под является статическим, mirror- или завершающимся подом | — |
| У пода нет владельца, и он не находится в фазе `Failed` | — |

### Ограничения, которые действуют всегда

Следующие ограничения действуют на все поды, в том числе на поды с аннотацией `descheduler.alpha.kubernetes.io/evict`:

| Условие | Поведение |
| --- | --- |
| Под находится в неймспейсе, который не выбирает селектор [`spec.namespaceLabelSelector`](cr.html#descheduler-v1alpha2-spec-namespacelabelselector) | Под не вытесняется |
| Для пода нет другого подходящего узла | Под не вытесняется |
| Вытеснение нарушает [PodDisruptionBudget](https://kubernetes.io/docs/concepts/workloads/pods/disruptions/) | Kubernetes отклоняет запрос на вытеснение, и под остаётся на узле |
| Стратегия `LowNodeUtilization` использует Metrics API, и метрики получить не удалось | Стратегия пропускает цикл и не переключается на запросы подов |
| Стратегия `LowNodeUtilization` использует источник `Prometheus` | Учитывается только CPU. Если нет данных хотя бы для одного узла в состоянии Ready, стратегия пропускает цикл |
| У стратегии `RemoveDuplicates` подходящих узлов меньше, чем подов контроллера | На одном узле остаётся несколько подов контроллера |

Подходящий узел — это другой узел в состоянии `Ready`, не переведённый в режим cordon и соответствующий [`spec.nodeLabelSelector`](cr.html#descheduler-v1alpha2-spec-nodelabelselector). Под должен помещаться на этот узел с учётом `nodeSelector`, обязательной node affinity, taints `NoSchedule` и `NoExecute`, обязательной anti-affinity и requests относительно allocatable-ресурсов.

Проверка подходящего узла не учитывает топологию томов, host-порты, обязательную pod affinity, ограничения распределения по топологии и DRA-claims. Под с локальным или зональным томом может быть вытеснен, хотя вернуться он может только на тот же узел или в ту же зону.
