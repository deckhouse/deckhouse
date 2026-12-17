---
title: Модуль observability
permalink: ru/architecture/observability/observability.html
lang: ru
search: observability, grafana, alertmanager, dashboard, дашборд, alert, алерт, алертинг
description: Архитектура модуля observability в Deckhouse Platform.
---

Модуль [`observability`](/modules/observability/) расширяет функциональность модуля [`prometheus`](/modules/prometheus/) и [веб-интерфейса Deckhouse](/modules/console/), предоставляя дополнительные возможности для гибкого управления метриками, [дашбордами](../../glossary.html#dashboard) и алертами, а также средства разграничения доступа к ним.

Возможности модуля:

* **Управление дашбордами** — модуль позволяет пользователям добавлять собственные дашборды в формате Grafana.
* **Управление [группами триггеров и метрик](../../glossary.html#monitoring-rule-group)** — модуль позволяет создавать и настраивать собственные группы [триггеров](../../glossary.html#alerting-rule) и метрик.
* **Настройка уведомлений** — модуль позволяет настраивать [каналы уведомлений](../../glossary.html#alert-notification-channel) (Telegram, Slack, электронная почта, вебхуки), [политики уведомлений](../../glossary.html#alert-notification-policy), а также дает возможность отключать уведомления при необходимости.
* **Работа с алертами** — модуль предоставляет информацию об активных алертах, а также сохраняет историю завершенных алертов.
* **Предоставление стандартных источников данных**.
* **Поддержка пользовательских источников данных** — модуль дополнительно к предоставляемому набору стандартных источников данных позволяет добавить пользовательские.

Подробнее с описанием модуля можно ознакомиться [в разделе документации модуля](/modules/observability/).

## Архитектура модуля

{% alert level="info" %}
Для упрощения схемы приняты следующие допущения:

* На схеме контейнеры разных подов показаны как взаимодействующие напрямую. Фактически обмен выполняется через соответствующие сервисы Kubernetes (внутренние балансировщики). Названия сервисов не указываются, если они очевидны из контекста. В остальных случаях название сервиса приводится над стрелкой.
* Поды могут быть запущены в нескольких репликах, однако на схеме каждый под показан в единственном экземпляре.
{% endalert %}

Архитектура модуля [`observability`](/modules/observability/) на уровне 2 модели C4 и его взаимодействия с другими компонентами Deckhouse Platform изображены на следующей диаграмме:

![Архитектура модуля observability](../../images/architecture/observability/c4-l2-observability.ru.svg)

## Компоненты модуля

Модуль состоит из следующих компонентов:

1. **Observability-controller** — состоит из одного контейнера **observability-controller**, управляет жизненным циклом большинства кастомных ресурсов модуля, таких как ObservabilityMetricsRulesGroup, ObservabilityNotificationChannels, ObservabilityNotificationSilence и других. С полным списком ресурсов, которыми управляет модуль, можно ознакомиться [в разделе «Кастомные ресурсы»](/modules/observability/cr.html) документации модуля.

1. **Observability-webhook** — состоит из одного контейнера **observability-webhook**, реализующего вебхук-сервер для проверки и изменения кастомных ресурсов через механизмы [Validating/Mutating Admission Controllers](https://kubernetes.io/docs/reference/access-authn-authz/admission-controllers/).

1. **Alert-kube-api** — состоит из одного контейнера **alert-kube-api**, реализует [Kubernetes Extension API Server](https://kubernetes.io/docs/tasks/extend-kubernetes/setup-extension-api-server/), который расширяет Kubernetes API кастомными ресурсами ObservabilityAlert и ClusterObservabilityAlert. Alert-kube-api позволяет запрашивать алерты как кастомные ресурсы, используя в качестве бэкенда компонент Alertmanager модуля, и кеширует их в памяти для быстрого доступа.

1. **Alertmanager** — принимает алерты от компонента prometheus-main модуля [`prometheus`](/modules/prometheus/), обрабатывает и отправляет их конечным получателям. Deckhouse Platform поддерживает отправку алертов через следующие каналы доставки:

   * `Email`;
   * `Telegram`;
   * `Slack`;
   * `Webhook`.

   Компонент содержит следующие контейнеры:

   * **alertmanager** — основной контейнер. В модуле используется в форк [оригинального Alertmanager](https://github.com/prometheus/alertmanager) от компании «Флант», поддерживающий [мультитенантность](../iam/multitenancy.html): разделение алертов на системные (кластерные) и проектные. Доставка алертов (политики, каналы, сайленсеры) также мультитенантная, что позволяет индивидуально настроить каналы и политики доставки в разных проектах.

   * **kube-rbac-proxy** — сайдкар-контейнер с авторизующим прокси на основе Kubernetes RBAC для организации защищенного доступа к API-эндпоинту Alertmanager. Является [Open Source-проектом](https://github.com/brancz/kube-rbac-proxy).

1. **Grafana** — компонент, предоставляющий веб-интерфейс для визуализации данных мониторинга. В модуле используется [форк](https://github.com/okmeter/grafana) [Grafana](https://github.com/grafana/grafana) от компании «Флант». Используемая модификация Grafana обладает расширенными возможностями, такими как разграничение доступа к метрикам и дашбордам в рамках [мультитенантности](../iam/multitenancy.html). Дашборды Grafana модуля [`observability`](/modules/observability/) интегрированы в [веб-интерфейс Deckhouse](/modules/console/) (управление системой мониторинга из одного окна).

   Компонент содержит следующие контейнеры:

   * **grafana** — основной контейнер;
   * **grafana-kube-storage** — сайдкар-контейнер, реализующий бэкенд для контейнера grafana и предоставляющий управление ресурсами Dashboard и чтение ресурсов Datasource API компонента Grafana. Данные ресурсы позволяют просматривать и управлять дашбордами в пределах неймспейсов (проектов), а также подключать пользовательские источники данных;
   * **nginx** — сайдкар-контейнер, представляющий собой прокси-сервер NGINX, чья основная задача — это раздача статических файлов. Является [Open Source-проектом](https://github.com/nginx/nginx).

1. **Label-enforcer** — компонент, выполняющий авторизацию и проксирование запросов пользователей к источникам метрик (prometheus-main через сервис label-proxy) и логов (loki через сервис logs-gateway), указанным в ресурсах Datasource API компонента grafana. Label-enforcer проверяет RBAC-доступ к данным мониторинга в зависимости от прав пользователя, получает список доступных неймспейсов и обогащает запросы лейблами для возможности фильтрации запрашиваемых данных в рамках неймспейсов пользователей. Подробнее о разграничении доступа к метрикам можно ознакомиться [в документации модуля](/modules/observability/metrics.html). Label-enforcer обрабатывает запросы на чтение и запись метрик.

   Состоит из единственного контейнера **enforcer**.

1. **Opagent** (DaemonSet) — агент, предназначенный для сбора метрик с операционной системы и прикладного программного обеспечения, установленного на серверы. Разработан компанией «Флант» для [Deckhouse Optics](/products/observability-platform/) на основе [Okagent (агента Okmeter)](https://okmeter.ru/docs/features/), входящего в состав системы мониторинга [Okmeter](https://okmeter.ru/docs/overview/).

   В модуле [`observability`](/modules/observability/) opAgent подключается к [managed-сервисам](../../glossary.html#managed-service), таким как [`managed-postgres`](/modules/managed-postgres/), [`managed-memcached`](/modules/managed-memcached/), [`managed-kafka`](/modules/managed-kafka/) и другим (список поддерживаемых сервисов постоянно расширяется), собирает с них метрики, после чего отправляет их в компонент prometheus-main модуля [`prometheus`](/modules/prometheus/). Если включен модуль [`observability-platform`](/modules/observability-platform/), opAgent собирает метрики с узлов кластера и отправляет их в [Deckhouse Optics](/products/observability-platform/).

   OpAgent отправляет собранные данные по протоколу [Prometheus Remote Write](https://prometheus.io/docs/specs/prw/remote_write_spec/):

   * метрики managed-сервисов — в Prometheus через label-enforcer;
   * метрики с узлов кластера — в [Deckhouse Optics](/products/observability-platform/).

   Состоит из единственного контейнера **opagent**.

## Взаимодействия модуля

Модуль взаимодействует со следующими компонентами:

1. **Kube-apiserver**:

   * для авторизации запросов к данным мониторинга;
   * для управления кастомными ресурсами модуля.

1. **Prometheus-main** — использует в качестве источника и приемника данных.
1. **Loki** — использует в качестве источника данных.
1. **Получатели алертов** — отправляет алерты.
1. [Deckhouse Observability Platform](/products/observability-platform/) — использует в качестве приемника данных (метрики узлов).

С модулем взаимодействуют следующие внешние компоненты:

1. **Kube-apiserver**:

   * выполняет проверку и изменение кастомных ресурсов модуля (с помощью validating- и mutating-вебхуков);
   * пересылает в alert-kube-api запросы на кастомные ресурсы ObservabilityAlert и ClusterObservabilityAlert.

1. **Prometheus-main** — отправляет алерты в Alertmanager.
1. **[Веб-интерфейс Deckhouse](/modules/console/)** — использует Grafana для визуализации данных мониторинга.
