---
title: Установка и управление приложениями
permalink: ru/user/marketplace/applications.html
description: "Установка, обновление и удаление приложений в Deckhouse Platform Marketplace. Просмотр доступных версий пакетов, создание Application, проверка условий статуса, управление несколькими экземплярами, настройка ресурсов и автомасштабирования рабочих нагрузок, автоматическое обновление и правила совместимости версий."
lang: ru
search: Application, install application, application conditions, установка приложения, условия приложения, обновление приложения, удаление приложения, resourceRequests, ресурсы рабочих нагрузок, автомасштабирование, minReplicas, maxReplicas, HorizontalPodAutoscaler, VerticalPodAutoscaler, автоматическое обновление, окна обновлений, spec.update, versionCompatibilityRules, upgrade.from, правила совместимости версий
---

В этом разделе описан порядок просмотра доступных версий [пакетов](../../glossary.html#marketplace-package) а также, установка, обновление и удаление приложений.

## Просмотр доступных версий пакетов

Чтобы получить список всех доступных версий пакетов, выполните следующую команду (можно использовать сокращённое имя `apv` для объектов ApplicationPackageVersion):

```bash
d8 k get apv
```

Пример вывода:

<!-- markdownlint-disable MD031 -->
```console
NAME                           PACKAGE    REPOSITORY    METADATALOADED   USEDBY   AGE
my-registry-redis-v7.2.0       redis      my-registry   True             1        2d
my-registry-redis-v7.3.0       redis      my-registry   True                      5h
my-registry-postgres-v15.0.0   postgres   my-registry   True             2        2d
```
{: .nowrap-default }
<!-- markdownlint-enable MD031 -->

В имени объекта ApplicationPackageVersion используется следующий формат: `<REPOSITORY_NAME>-<PACKAGE_NAME>-<PACKAGE_VERSION>`. Чтобы увидеть также время загрузки метаданных и ошибку загрузки при её наличии, добавьте в команду `-o wide`.

Чтобы отфильтровать версии по имени пакета, выполните следующую команду (в примере — версии пакета `redis`):

```bash
d8 k get apv -l packages.deckhouse.io/package=redis
```

Чтобы узнать, в каких репозиториях доступен пакет, выполните следующую команду (можно использовать сокращённое имя — `ap` для объектов ApplicationPackage):

```bash
d8 k get ap redis \
  -o jsonpath='{.status.availableRepositories}'
```

{% alert level="info" %}
`MetadataLoaded=True` в выводе означает, что OpenAPI-схема пакета, описание и требования успешно загружены из репозитория. Версию пакета с `MetadataLoaded=False` нельзя установить, пока не загружены метаданные.
{% endalert %}

### Пакеты, доступные в проекте

Если включён модуль `multitenancy-manager`, в каждом неймспейсе [проекта](../../glossary.html#project) есть объект [AvailableClusterResource](/modules/multitenancy-manager/cr.html#availableclusterresource) с именем `applicationpackages`, в котором перечислены пакеты, доступные для установки в проекте. В отличие от объектов ApplicationPackage, его можно прочитать с ролями неймспейса.

Чтобы просмотреть содержимое объекта `applicationpackages`, выполните следующую команду:

```bash
d8 k get available applicationpackages -n <NAMESPACE> -o yaml
```

Сокращённый пример вывода:

```console
status:
  grantedResourceKind: ApplicationPackage
  availableCount: 2
  available:
    - name: postgres
      fields:
        availableRepositories:
          - my-registry
        releaseChannels:
          my-registry:
            stable: v15.0.0
    - name: redis
      fields:
        availableRepositories:
          - my-registry
        releaseChannels:
          my-registry:
            alpha: v7.3.0
            stable: v7.2.0
```

В поле `fields.availableRepositories` перечислены репозитории, в которых доступен [пакет](../../glossary.html#marketplace-package), а в поле `fields.releaseChannels` — версии пакета на [каналах обновлений](../../glossary.html#release-channel) каждого репозитория.

В списке версий пакетов (`d8 k get apv`) есть и пакеты, недоступные проекту.

Application с пакетом, который недоступен проекту, отклоняется с сообщением:

```text
[multitenancy] Application "<APPLICATION_NAME>" references "<PACKAGE_NAME>" which is not available to project "<PROJECT_NAME>". Ask the cluster administrator to grant it.
```

Пакеты, доступные для установки в проекте, администратор кластера выбирает с помощью ClusterResourceGrantPolicy для ресурса `applicationpackages` (подробнее — в разделе [«Настройка доступа к пакетам»](../../admin/configuration/marketplace/package-access.html)). По умолчанию в проекте доступны все пакеты. Приложение, установленное до того, как его пакет стал недоступен в проекте, продолжает работать.

## Установка приложения

Чтобы установить приложение, создайте объект [Application](../../reference/api/cr.html#application) в нужном неймспейсе.

Пример манифеста для установки Redis из пакета `redis` версии `v7.2.0` с настройкой `maxmemory`:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: Application
metadata:
  name: redis-cache
  namespace: my-app
spec:
  packageName: redis
  packageVersion: "v7.2.0"
  # Имя PackageRepository, в котором находится пакет.
  packageRepositoryName: my-registry
  settings:
    replicas: 3
    maxmemory: "256mb"
```

{% alert level="info" %}
Секция настроек `spec.settings` проверяется по OpenAPI-схеме, определённой в [пакете](../../glossary.html#marketplace-package). Если схема отклоняет настройки, Application не создаётся. Схема опубликована [в поле `status.packageSchemas.settingsSchema`](../../reference/api/cr.html#applicationpackageversion-v1alpha1-status-packageschemas-settingsschema) объекта ApplicationPackageVersion пакета.
{% endalert %}

### Ограничения на имена

Имя Application (`metadata.name`) должно быть **не длиннее 24 символов**. Application с более длинным именем отклоняется при создании. Имя экземпляра входит в имена всех объектов приложения. Имена объектов создаются в формате `d8a-<INSTANCE_NAME>-<SUFFIX>`, например, `d8a-redis-cache-server`, и должны укладываться в ограничения Kubernetes на длину имён (подробнее — [в разделе «Архитектура»](../../architecture/marketplace/concepts.html#ограничения-на-имена)).

## Проверка статуса приложения

Чтобы получить краткую информацию о статусе приложения, выполните следующую команду:

```bash
d8 k get applications -n <NAMESPACE> <APPLICATION_NAME>
```

Пример вывода:

```console
NAME          PACKAGE   VERSION   STATE   MESSAGE   AGE
redis-cache   redis     v7.2.0    Ready             5m
```

Чтобы увидеть также репозиторий и условия `Installed` и `Ready`, добавьте `-o wide`.

Чтобы получить полный статус, включая условия (conditions), выполните следующую команду:

```bash
d8 k get applications -n <NAMESPACE> <APPLICATION_NAME> -o yaml
```

### Условия

Состояние приложения подробно описывается набором условий:

| Условие | Значение |
|---|---|
| `Installed` | Первичная установка завершена: пакет загружен, хуки выполнены, манифесты применены, а Deployment и StatefulSet приложения готовы |
| `UpdateInstalled` | Новая версия установлена: она загружена, хуки выполнены, манифесты применены. Условие появляется после первого изменения версии пакета |
| `ConfigurationApplied` | Текущая конфигурация применена: настройки, хуки и манифесты |
| `Scaled` | Все Deployment и StatefulSet приложения развёрнуты и имеют нужное количество готовых реплик |
| `Managed` | Deckhouse Platform управляет приложением. `False` в [режиме обслуживания](../../architecture/marketplace/lifecycle.html#режим-обслуживания) или если Deckhouse Platform не может поддерживать приложение в управляемом состоянии, например, из-за ошибок хуков или манифестов |
| `Ready` | Приложение готово к работе. Во время обновления условие может оставаться `True`, пока работает предыдущая версия |

Пока первичная установка не завершена, у приложения есть только условие `Installed`. Остальные условия появляются, когда оно становится `True`, и снова убираются, пока оно `False`, например, если отключён модуль, от которого зависит приложение. Пока приложение удаляется, все условия имеют статус `False` с причиной `Deleting`.

Чтобы быстро просмотреть все условия, выполните следующую команду:

```bash
d8 k get applications -n <NAMESPACE> <APPLICATION_NAME> \
  -o jsonpath='{range .status.conditions[*]}{.type}: {.status} ({.reason}){"\n"}{end}'
```

Пример вывода:

```console
Installed: True (Installed)
UpdateInstalled: False (Pending)
ConfigurationApplied: True (ConfigurationApplied)
Managed: True (Managed)
Scaled: True (Scaled)
Ready: True (Ready)
```

### Краткое описание состояния

[Секция `status.summary`](../../reference/api/cr.html#application-v1alpha1-status-summary) содержит краткое описание текущего состояния приложения. При диагностике используйте эту информацию в первую очередь:

```yaml
status:
  summary:
    state: Updating
    message: "Update is waiting for dependent modules to converge; previous version is still serving"
    tip: "Wait — the previous version is still working. The update will continue automatically once dependent modules converge."
```

Описание полей `status.summary` приведено [в подразделе про ресурс Application](../../reference/api/cr.html#application-v1alpha1-status-summary).

## Установка нескольких экземпляров

Один и тот же [пакет](../../glossary.html#marketplace-package) можно установить несколько раз в одном или разных неймспейсах, каждый раз с отдельным именем и настройками. Например, можно создать два экземпляра Redis: один для кеширования, другой для сессий:

```yaml
# Экземпляр для кеширования.
apiVersion: deckhouse.io/v1alpha1
kind: Application
metadata:
  name: redis-cache
  namespace: team-alpha
spec:
  packageName: redis
  packageRepositoryName: my-registry
  packageVersion: "v7.2.0"
  settings:
    maxmemory: "512mb"
---
# Экземпляр для хранения сессий.
apiVersion: deckhouse.io/v1alpha1
kind: Application
metadata:
  name: redis-sessions
  namespace: team-alpha
spec:
  packageName: redis
  packageRepositoryName: my-registry
  packageVersion: "v7.2.0"
  settings:
    maxmemory: "128mb"
```

Объекты каждого экземпляра называются в формате `d8a-<INSTANCE_NAME>-<SUFFIX>`. Например, `d8a-redis-cache-server` и `d8a-redis-sessions-server`. Благодаря этому, имена не конфликтуют.

## Настройка ресурсов рабочих нагрузок

[Параметр `spec.resourceRequests`](../../reference/api/cr.html#application-v1alpha1-spec-resourcerequests) переопределяет количество реплик, ресурсы контейнеров и размеры дисков, которые пакет задаёт рабочим нагрузкам приложения. Каждая запись определяет нагрузку по типу (`kind`) и имени объекта (`name`) в формате `d8a-<INSTANCE_NAME>-<SUFFIX>`. Для нагрузок, контейнеров и дисков, не перечисленных в параметре, сохраняются настройки из пакета. Подробнее о параметрах — в описании [Application](../../reference/api/cr.html#application).

### Автомасштабирование

Если пакет развёртывает для рабочей нагрузки HorizontalPodAutoscaler или VerticalPodAutoscaler, можно закрепить значения, которыми он управляет, или задать для них диапазон:

- HorizontalPodAutoscaler. Если `replicas` больше нуля, Deckhouse Platform устанавливает это значение для рабочей нагрузки и в обе границы HPA. Количество реплик фиксируется, и срабатывает алерт `ApplicationHorizontalPodAutoscalerPinned`. При `replicas: 0` значение применяется только к рабочей нагрузке, а границы HPA не меняются.

  Чтобы HPA выбирал количество реплик в заданном диапазоне, укажите `minReplicas` и `maxReplicas`.

- VerticalPodAutoscaler. Если в `resources.requests` задан запрос `cpu` или `memory` и VPA управляет этим ресурсом, Deckhouse Platform устанавливает запрос для рабочей нагрузки и в обе границы политики VPA. Запрос фиксируется, и срабатывает алерт `ApplicationVerticalPodAutoscalerPinned`. Если задано ограничение `cpu` или `memory`, VPA не меняет ограничения контейнера; если VPA управляет соответствующим ресурсом, также срабатывает алерт `ApplicationVerticalPodAutoscalerPinned`.

  Чтобы VPA выбирал запросы `cpu` или `memory` контейнера в заданном диапазоне, укажите `resources.min` и `resources.max`.

Пример манифеста, в котором HorizontalPodAutoscaler поддерживает от 2 до 10 реплик Deployment `d8a-shop-backend`, VerticalPodAutoscaler выбирает запросы контейнера `backend` в пределах диапазона, а у контейнера `proxy` фиксированные запросы и ограничения:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: Application
metadata:
  name: shop
  namespace: my-app
spec:
  packageName: shop
  packageVersion: "v1.4.0"
  packageRepositoryName: my-registry
  resourceRequests:
    - kind: Deployment
      name: d8a-shop-backend
      minReplicas: 2
      maxReplicas: 10
      containers:
        - name: backend
          resources:
            min:
              cpu: 250m
              memory: 256Mi
            max:
              cpu: "2"
              memory: 2Gi
        - name: proxy
          resources:
            requests:
              cpu: 100m
              memory: 128Mi
            limits:
              memory: 256Mi
```

Диапазон всегда задаётся обеими границами и заменяет фиксированные значения, которые он ограничивает, поэтому Application отклоняется, если:

- `minReplicas` указан без `maxReplicas` или наоборот;
- `min` и `max` контейнера заданы не вместе или для разных ресурсов;
- `min` и `max` заданы, но не содержат ни `cpu`, ни `memory`;
- `replicas` указан вместе с `minReplicas` и `maxReplicas`;
- `minReplicas` больше `maxReplicas` или диапазон реплик задан для нагрузки, отличной от Deployment, StatefulSet и ReplicaSet;
- для контейнера с `min` и `max` заданы запросы или ограничения `cpu` или `memory` (`ephemeral-storage` задавать можно: VerticalPodAutoscaler им не управляет);
- `min` ресурса больше его `max`.

В ошибке указаны нагрузка и контейнер и объяснено, как исправить проблему. Например:

```console
Application 'my-app/shop' has invalid spec.resourceRequests: Deployment 'd8a-shop-backend', container 'backend': set both min and max: a range needs both bounds, but only min is set
```

Чтобы закрепить ресурс контейнера с диапазоном на одном значении, укажите одинаковое значение в `min` и `max`.

Особенности диапазонов:

- Deckhouse Platform не меняет количество реплик в самой нагрузке: в пределах диапазона его выбирает HorizontalPodAutoscaler.
- Пока у VerticalPodAutoscaler нет первой рекомендации, поды работают с запросами из [пакета](../../glossary.html#marketplace-package).

Если диапазон не применяет ни один HorizontalPodAutoscaler или VerticalPodAutoscaler приложения (например, пакет не развёртывает HorizontalPodAutoscaler для нагрузки или модуль `vertical-pod-autoscaler` выключен), Deckhouse Platform применяет диапазон как фиксированные значения: у нагрузки устанавливается `minReplicas` реплик, а контейнер получает `min` как запрос и `max` как ограничение ресурса. При этом срабатывает алерт `ApplicationHorizontalPodAutoscalerMissing` или `ApplicationVerticalPodAutoscalerMissing`. Чтобы исправить это, сделайте HorizontalPodAutoscaler или VerticalPodAutoscaler доступным или замените диапазон фиксированными значениями.

Если пакет не разрешает менять количество реплик нагрузки, Deckhouse Platform не применяет изменение: в условиях Application появляется причина `ScalingForbidden`, а в сообщении указана нагрузка. Чтобы исправить это, измените или удалите количество реплик или диапазон нагрузки в `spec.resourceRequests`.

## Настройка ресурсов управляемых сервисов

При включённом флаге `DECKHOUSE_ENABLE_RESOURCE_REQUESTS=true` (включён по умолчанию) в `spec.resourceRequests` можно задать ресурсы на один экземпляр управляемого сервиса.

| Поддерживаемые значения `kind` | Настройки на один экземпляр |
|---|---|
| `Cassandra`, `Clickhouse`, `Kafka`, `Opensearch`, `Postgres`, `Rabbit`, `Starrocks`, `Valkey` | CPU, память и размер диска, если пакет объявляет диск |
| `HiveMetastore`, `Memcached`, `Trino` | CPU и память |

Укажите точные `kind` и `metadata.name` из манифеста пакета. В неймспейсе приложения релиз должен содержать ровно один такой объект группы `managed-services.deckhouse.io`.
Если пакет переименовал или отключил сервис, обновите или удалите запись вместе с изменением пакета, иначе применение остановится.

В примере для основной базы заданы все параметры, а для `reports` меняется только память.
Если указываете `coreFraction`, задайте его строкой от `"0%"` до `"100%"`. Для ресурсов Postgres и Memcached API версии `managed-services.deckhouse.io/v1alpha1` Deckhouse Platform преобразует значение в целое число.

```yaml
spec:
  resourceRequests:
    - kind: Postgres
      name: d8a-shop-primary
      cpu:
        cores: 4
        coreFraction: "50%"
      memory:
        size: 8Gi
      persistentVolumeClaim:
        size: 100Gi
    - kind: Postgres
      name: d8a-shop-reports
      spec:
        instance:
          memory:
            size: 16Gi
```

Пропущенные параметры определяет пакет. Чтобы сбросить значение, удалите поле и опустевшие блоки. После сброса последнего параметра удалите запись.
Чтобы задать размер диска, убедитесь, что пакет объявляет диск. При включённом флаге Deckhouse сохраняет размер из текущего объекта сервиса, если после обновления или сброса размер оказался бы меньше.
Расширение диска необратимо. Изменение CPU или памяти может привести к пересозданию подов.

Допустимые сочетания параметров определяет класс сервиса. Вебхук сервиса может отклонить обновление всего релиза.
После применения проверьте `status.conditions` и `status.lastValidConfiguration` сервиса. При `ConfigurationValid=False` оператор может продолжить работу с предыдущими настройками.

## Обновление приложения

Версию приложения можно изменить вручную или настроить автоматическое обновление. В обоих случаях переходы между версиями ограничены [правилами совместимости версий](#правила-совместимости-версий) пакета.

### Ручное обновление

Чтобы обновить приложение, измените значение [поля `spec.packageVersion`](../../reference/api/cr.html#application-v1alpha1-spec-packageversion) на нужную версию и примените изменение:

```bash
d8 k patch applications -n <NAMESPACE> <APPLICATION_NAME> --type=merge -p '{"spec":{"packageVersion":"v7.3.0"}}'
```

Пока идёт обновление, в условии `UpdateInstalled` указан статус `False` с причиной `Pending`, а затем с причиной `ApplyingManifests`, пока применяются манифесты новой версии. После успешного обновления условие становится `True`. Предыдущая версия работает, пока обновление не завершится.

Если указанной версии нет в репозитории, изменение отклоняется, а текущая версия продолжает работать. Если Deckhouse Platform не удаётся загрузить новую версию, `UpdateInstalled` становится `False` с причиной `DownloadFailed`, а текущая версия продолжает работать.

Если правила совместимости версий не разрешают перейти с текущей версии на указанную за один шаг, изменение тоже отклоняется — с ошибкой `incompatible version`. В этом случае обновите приложение последовательно, через промежуточные версии.

### Автоматическое обновление

Настройки обновления задаются только в самом приложении — [в параметре `spec.update`](../../reference/api/cr.html#application-v1alpha1-spec-update). Общих настроек обновления для всех приложений кластера нет.

[Режим обновления](../../reference/api/cr.html#application-v1alpha1-spec-update-mode) задаётся в параметре `spec.update.mode`:

- `Manual` — автоматическое обновление выключено, версия меняется только вручную. Режим используется, если `spec.update` не задан.
- `AutoPatch` — Deckhouse Platform автоматически устанавливает новые [патч-версии](../../glossary.html#patch-version) в рамках текущей [минорной версии](../../glossary.html#minor-version). На новую минорную или мажорную версию приложение переводится вручную.
- `Auto` — Deckhouse Platform автоматически обновляет приложение на все новые версии, на которые разрешают перейти правила совместимости версий.

Пример манифеста, в котором Redis автоматически обновляется на новые патч-версии по вторникам и субботам с 8:00 до 15:00 UTC:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: Application
metadata:
  name: redis-cache
  namespace: my-app
spec:
  packageName: redis
  packageVersion: "v7.2.0"
  packageRepositoryName: my-registry
  update:
    mode: AutoPatch
    windows:
      - from: "8:00"
        to: "15:00"
        days:
          - Tue
          - Sat
```

Автоматическое обновление выполняется так:

- В любом [режиме обновления](../../glossary.html#update-mode) Deckhouse Platform строит путь обновления до самой новой версии пакета в кластере, до которой позволяют дойти правила совместимости версий, и публикует его [в поле `status.update.plan`](../../reference/api/cr.html#application-v1alpha1-status-update-plan). В режимах `Auto` и `AutoPatch` версия, которую автоматическое обновление установит следующей, публикуется [в поле `status.update.automaticVersion`](../../reference/api/cr.html#application-v1alpha1-status-update-automaticversion).
- Обновление идёт по шагам: следующая версия выбирается только после того, как предыдущая установлена и приложение готово к работе (условие `Ready`).
- Автоматическое обновление не меняет поле `spec.packageVersion`. В режимах `Auto` и `AutoPatch` приложение работает на более новой из версий `spec.packageVersion` и `status.update.automaticVersion`.

[Окна обновлений](../../reference/api/cr.html#application-v1alpha1-spec-update-windows) `spec.update.windows` действуют в режимах `Auto` и `AutoPatch`: новая версия, в том числе указанная в `spec.packageVersion` вручную, устанавливается только в [окно обновлений](../../glossary.html#update-window). Пока приложение ждёт окна, условие `UpdateInstalled` имеет статус `False` с причиной `WaitingWindow`. Если окна не заданы, обновление устанавливается в любое время. В режиме `Manual` окна не действуют. Первая установка приложения окна не ждёт.

Оповещения об обновлениях для приложения не настраиваются: используются [параметры `update.notification`](/modules/deckhouse/configuration.html#parameters-update-notification) модуля `deckhouse`. Если в них задан вебхук, в режимах `Auto` и `AutoPatch` Deckhouse Platform отправляет на него оповещение о предстоящем обновлении приложения (`subject: Application`) и устанавливает обновление не раньше чем через `minimalNotificationTime` после оповещения. Об обновлении патч-версии оповещение отправляется только при `releaseType: All`. Если отправить оповещение не удаётся, Deckhouse Platform повторяет попытки, а обновление ждёт. Пока оповещение не отправлено или не прошло время `minimalNotificationTime`, условие `UpdateInstalled` имеет статус `False` с причиной `WaitingNotification`. Отправленное оповещение показано [в поле `status.update.notified`](../../reference/api/cr.html#application-v1alpha1-status-update-notified).

### Откат на предыдущую версию

Чтобы откатить приложение, укажите в `spec.packageVersion` более раннюю версию. По умолчанию правила совместимости версий разрешают откат только на патч-версии текущей минорной версии. В режимах `Auto` и `AutoPatch` приложение работает на более новой из версий `spec.packageVersion` и `status.update.automaticVersion`, поэтому перед откатом переключите приложение в режим `Manual`.

{% alert level="warning" %}
При откате Deckhouse Platform не применяет никакой логики миграции. При необходимости перед применением изменения убедитесь, что настройки совместимы с целевой версией.
{% endalert %}

### Правила совместимости версий

Каждая версия [пакета](../../glossary.html#marketplace-package) может задать в файле `package.yaml` правила совместимости версий `versionCompatibilityRules`. Они определяют, на какие версии приложение можно обновить или откатить за один шаг. Правила действуют и при ручном изменении `spec.packageVersion`, и при автоматическом обновлении.

Лимиты задаются отдельно для обновления (`upgrade.step`) и отката (`downgrade.step`):

- `patches` — на сколько патч-версий можно перейти в рамках одной минорной версии;
- `minor` — на сколько минорных версий можно перейти в рамках одной мажорной версии;
- `major` — на сколько мажорных версий можно перейти.

Значение `-1` снимает ограничение, `0` запрещает переход, положительное число задаёт наибольшую разницу номеров версий. Проверяется лимит только старшей из изменившихся частей версии: при смене мажорной версии — `major`, при смене минорной — `minor`. Действуют правила версии, с которой выполняется переход, кроме описанного ниже ограничения `upgrade.from`. Разница считается по номерам версий, а не по числу опубликованных версий: при `minor: 1` с версии `v1.2.3` нельзя сразу перейти на `v1.4.0`, даже если версий `v1.3.*` нет.

Если лимит не задан, используется значение по умолчанию:

| Лимит | `upgrade.step` | `downgrade.step` |
|---|---|---|
| `patches` | `-1` — любая патч-версия в рамках минорной версии | `-1` — любая патч-версия в рамках минорной версии |
| `minor` | `1` — следующая минорная версия | `0` — откат минорной версии запрещён |
| `major` | `0` — переход на другую мажорную версию запрещён | `0` — откат мажорной версии запрещён |

Действующие правила версии, в которых незаданные лимиты заменены значениями по умолчанию, опубликованы [в поле `status.packageMetadata.versionCompatibilityRules`](../../reference/api/cr.html#applicationpackageversion-v1alpha1-status-packagemetadata-versioncompatibilityrules) объекта ApplicationPackageVersion:

```bash
d8 k get apv my-registry-redis-v7.2.0 -o jsonpath='{.status.packageMetadata.versionCompatibilityRules}'
```

Пример правил в `package.yaml`:

```yaml
versionCompatibilityRules:
  upgrade:
    step:
      # Обновление до трёх минорных версий вперёд за один шаг.
      minor: 3
      # Обновление на следующую мажорную версию.
      major: 1
  downgrade:
    step:
      # Откат до пяти патч-версий назад в рамках минорной версии.
      patches: 5
      # Откат на предыдущую минорную версию.
      minor: 1
```

Остальные лимиты (`upgrade.step.patches` и `downgrade.step.major`) в примере получают значения по умолчанию.

#### Ограничение upgrade.from

Лимиты `step` задаются в версии, с которой выполняется переход, и не меняются после её публикации. Поэтому ранние версии не могут разрешить переход на версию, которая вышла позже, например на новую мажорную. Новая версия может сама указать, с каких версий на неё можно обновиться: для этого в её `package.yaml` задаётся ограничение `upgrade.from` в формате SemVer:

```yaml
# package.yaml версии v2.0.0.
versionCompatibilityRules:
  upgrade:
    from: ">= 1.5.0"
```

Если `upgrade.from` задан, он имеет приоритет над лимитами `upgrade.step` версии, с которой выполняется обновление: на эту версию можно обновиться только с версий, которые удовлетворяют ограничению. Ограничение разрешает переходы, которые запрещают лимиты, и запрещает переходы, которые они разрешают. В примере приложение обновляется на `v2.0.0` с любой версии начиная с `v1.5.0`, хотя по умолчанию переход на другую мажорную версию запрещён. С версий ниже `v1.5.0` приложение обновляется через промежуточные версии.

Некорректное ограничение запрещает обновление на эту версию. На откат `upgrade.from` не влияет: откат выполняется по лимитам `downgrade.step` версии, с которой он выполняется.

## Удаление приложения

Чтобы удалить приложение, удалите объект Application. Например:

```bash
d8 k delete applications -n <NAMESPACE> <APPLICATION_NAME>
```

При удалении Application Deckhouse Platform удаляет объекты Kubernetes приложения, кроме объектов, которые шаблоны [пакета](../../glossary.html#marketplace-package) защищают аннотацией `helm.sh/resource-policy: keep`. Объекты, которые приложение создаёт во время работы, и объекты, которые остаются после удаления Helm-релиза (например, Helm-хуки), удаляются, если пакет объявляет их [orphan-ресурсами](../../architecture/marketplace/lifecycle.html#orphan-ресурсы). Объект Application остаётся в кластере, пока Deckhouse Platform не завершит удаление.

## FAQ

### Можно ли обновлять приложение автоматически?

Да. Задайте режим `Auto` или `AutoPatch` [в параметре `spec.update.mode`](../../reference/api/cr.html#application-v1alpha1-spec-update-mode). Подробнее — [в подразделе «Автоматическое обновление»](#автоматическое-обновление).

### Может ли Application зависеть от другого Application?

Нет. Application может объявлять зависимости только от модулей (через `requirements.modules` в `package.yaml`). Это архитектурное ограничение, которое обеспечивает изоляцию экземпляров.

### Можно ли установить одно и то же приложение в разные неймспейсы?

Да. Создайте объекты Application с одинаковыми `packageName` и `packageVersion` в разных неймспейсах. Каждый из них будет полностью независимым экземпляром.
