---
title: "Запуск и проверка модуля в кластере"
permalink: ru/architecture/module-development/run/
lang: ru
description: Запуск модуля в кластере Deckhouse Platform с помощью ModuleSource, ModuleUpdatePolicy и ModuleConfig, а также проверка его работоспособности.
---

В этом разделе рассмотрен процесс запуска модуля в кластере Deckhouse Platform, а также подключение Deckhouse Module Tools для проверки модуля и сбора метрик.

## Запуск модуля в кластере Deckhouse Platform

Чтобы запустить модуль в кластере, необходимо выполнить следующие шаги:

- [Определить источник модулей](#источник-модулей) (ресурс [ModuleSource](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#modulesource)).
- _(не обязательно)_ Определить [политику обновления модуля](#политика-обновления-модуля) (ресурс [ModuleUpdatePolicy](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#moduleupdatepolicy)).
- [Включить модуль в кластере](#включение-модуля-в-кластере) (ресурс [ModuleConfig](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#moduleconfig)).

### Источник модулей

Deckhouse Platform может работать со следующими видами модулей:

- [Встроенные модули](../../../glossary.html#built-in-module). Входят в состав Deckhouse Platform. Релизный цикл привязан к релизному циклу Deckhouse Platform.
- Модули из [источника модулей](/products/kubernetes-platform/documentation/v1/architecture/module-development/run/#источник-модулей). Релизный цикл таких модулей не привязан к релизному циклу Deckhouse Platform.

Чтобы указать, откуда кластеру получать информацию о модулях, создайте ресурс [ModuleSource](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#modulesource). В нем задаются адрес хранилища образов контейнеров, из которого Deckhouse Platform будет загружать модули, параметры аутентификации и другие настройки доступа.

Пример ресурса ModuleSource:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleSource
metadata:
  name: example
spec:
  registry:
    repo: registry.example.com/deckhouse/modules
    dockerCfg: <base64 encoded credentials>
```

После создания ресурса ModuleSource Deckhouse Platform начнет выполнять периодическую синхронизацию данных с [источником модулей](../../../glossary.html#module-source) (загружать информацию о модулях, доступных в источнике). По умолчанию синхронизация выполняется раз в 30 минут. Изменить интервал можно в [параметре `scanInterval`](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#modulesource-v1alpha1-spec-scaninterval).

Проверить состояние синхронизации можно с помощью следующей команды:

```shell
d8 k get ms
```

Пример вывода в случае успешной синхронизации:

```shell
$ d8 k get ms
NAME        COUNT   SYNC   MSG
example     2       16s    Ready
```

В случае ошибок синхронизации в столбце `MSG` будет указано общее описание ошибки. Пример:

<!-- markdownlint-disable MD031 -->
```console
$ d8 k get ms
NAME        COUNT   SYNC   MSG
example     2       16s    Some errors occurred. Inspect status for details
```
{: .nowrap-default }
<!-- markdownlint-enable MD031 -->

Подробную информацию об ошибках можно получить в поле `pullError` в статусе ресурса ModuleSource.

Пример получения подробной информации об ошибках из источника модулей `example`:

```console
$ d8 k get ms example -o jsonpath='{range .status.modules[*]}{.name}{" module error:\n\t"}{.pullError}{"\n"}{end}'
module-1 module error:
  fetch image error: GET https://registry.example.com/v2/deckhouse/modules/module-1/release/manifests/stable: MANIFEST_UNKNOWN: manifest unknown; map[Tag:stable]
module-2 module error:
  fetch image error: GET https://registry.example.com/v2/deckhouse/modules/module-2/release/manifests/stable: MANIFEST_UNKNOWN: manifest unknown; map[Tag:stable]
```

В случае успешной синхронизации, поле `.status.modules` ресурса ModuleSource будет содержать список модулей, доступных для включения в кластере.

Пример получения списка модулей, доступных из источника модулей `example`:

```console
$ d8 k get ms example -o jsonpath='{.status.modules[*].name}'
module-1 module-2
```

Полный список модулей, доступных из всех созданных в кластере источников модулей, можно получить с помощью следующей команды:

```shell
d8 k get ms  -o jsonpath='{.items[*].status.modules[*].name}'
```

После создания ресурса ModuleSource и успешной синхронизации, в кластере должны начать появляться _модули_ — ресурсы [Module](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#module) (Deckhouse Platform создает их автоматически, создавать их не нужно).
Посмотреть список модулей можно с помощью следующей команды:

```shell
d8 k get module
```

Пример получения списка модулей:

<!-- markdownlint-disable MD031 -->
```console
$ d8 k get module
NAME       STAGE    SOURCE   PHASE       ENABLED   READY
module-one                   Available   False     False                      
module-two                   Available   False     False                      
```
{: .nowrap-default }
<!-- markdownlint-enable MD031 -->

Чтобы получить дополнительную информацию о модуле, выполните следующую команду:

```shell
d8 k get module module-one -oyaml
```

Пример вывода:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: Module
metadata:
  creationTimestamp: "2024-12-12T10:49:40Z"
  generation: 1
  name: module-one
  resourceVersion: "241504954"
  uid: 3ae75474-8e96-4105-a939-6df71cba82d8
properties:
  availableSources:
  - example
status:
  conditions:
  - lastProbeTime: "2024-12-12T10:49:41Z"
    lastTransitionTime: "2024-12-12T10:49:41Z"
    message: disabled
    reason: Disabled
    status: "False"
    type: EnabledByModuleConfig
  - lastProbeTime: "2024-12-12T10:49:41Z"
    lastTransitionTime: "2024-12-12T10:49:41Z"
    status: "False"
    type: EnabledByModuleManager
  - lastProbeTime: "2024-12-16T15:46:26Z"
    lastTransitionTime: "2024-12-12T10:49:41Z"
    message: not installed
    reason: NotInstalled
    status: "False"
    type: IsReady
  phase: Available
```

В Module указаны доступные источники из которых его можно скачать (в примере он только один).

Далее нужно включить модуль. Для этого нужно создать ModuleConfig с названием модуля.

За включение модуля отвечает параметр `enabled` ModuleConfig. Если модуль доступен из нескольких источников (ресурс ModuleSource), необходимый источник можно указать в параметре `source`.

Политику обновления (имя ModuleUpdatePolicy) можно указать в параметре `updatePolicy`. Политику обновления можно не указывать, — в этом случае она будет унаследована от параметров обновления Deckhouse Platform ([releaseChannel](/modules/deckhouse/configuration.html#parameters-releasechannel) и [update](/modules/deckhouse/configuration.html#parameters-update) ModuleConfig `deckhouse`).

Пример ModuleConfig для включения модуля `module-one` из источника `example`:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: module-one
spec:
  enabled: true
  source: example
```

{% alert level="warning" %}
Если в конфигурации модуля есть обязательные параметры, и модуль включён без их указания, произойдёт ошибка валидации конфигурации. В этом случае сработает [алерт `D8DeckhouseModuleValidationError`](../../../reference/alerts.html#deckhouse-d8deckhousemodulevalidationerror), а модуль не будет успешно активирован.

Для получения подробной информации используйте команду:

```shell
d8 k get mr -l module=<MODULE_NAME>
```

Убедитесь, что вы указываете необходимые параметры конфигурации в `ModuleConfig` согласно документации модуля.
{% endalert %}

После включения модуля, он должен перейти в фазу скачивания (`Downloading`):

```shell
$ d8 k get module module-one
NAME        STAGE    SOURCE   PHASE         ENABLED   READY
module-one           example  Downloading   False     False
```

{% alert level="warning" %}
Если модуль не перешел в фазу скачивания, проверьте источник модуля (ModuleSource), возможно модуль не может скачаться.
{% endalert %}

После успешного скачивания модуль перейдет в фазу установки (`Installing`):

```shell
$ d8 k get module module-one
NAME        STAGE    SOURCE   PHASE         ENABLED   READY
module-one           example  Installing    False     False
```

Если модуль успешно установился, то он перейдет в фазу готовности (`Ready`):

```shell
$ d8 k get module module-one
NAME        STAGE   SOURCE   PHASE  ENABLED  READY
module-one          example  Ready  True     True
```

Пример объекта Module в кластере, когда модуль успешно установился:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: Module
metadata:
  creationTimestamp: "2024-11-18T15:34:15Z"
  generation: 1
  name: module-one
  resourceVersion: "242153004"
  uid: 7111cee7-50cd-4ecf-ba20-d691b13b0f59
properties:
  availableSources:
  - example
  releaseChannel: Stable
  requirements:
    deckhouse: '> v1.63.0'
    kubernetes: '> v1.25.0'
  source: example
  version: v0.7.24
  weight: 910
status:
  conditions:
  - lastProbeTime: "2024-12-12T15:49:35Z"
    lastTransitionTime: "2024-12-12T15:49:35Z"
    status: "True"
    type: EnabledByModuleConfig
  - lastProbeTime: "2024-12-17T09:35:27Z"
    lastTransitionTime: "2024-12-12T15:49:39Z"
    status: "True"
    type: EnabledByModuleManager
  - lastProbeTime: "2024-12-17T09:35:27Z"
    lastTransitionTime: "2024-12-17T09:35:25Z"
    status: "True"
    type: IsReady
  - lastProbeTime: "2024-12-17T09:32:50Z"
    lastTransitionTime: "2024-12-17T09:32:50Z"
    status: "False"
    type: IsOverridden
  hooksState: 'v0.7.24/hooks/moduleVersion.py: ok'
  phase: Ready
```

В Module можно увидеть текущую установленную версию модуля, его вес, источник откуда он скачался, зависимости и релизный канал.

При возникновении каких либо ошибок, модуль перейдет в фазу ошибки (`Error`):

<!-- markdownlint-disable MD031 -->
```console
$ d8 k get module module-one
NAME        STAGE    SOURCE   PHASE  ENABLED  READY
module-one           example  Error  True     Error
```
{: .nowrap-default }
<!-- markdownlint-enable MD031 -->

Если у включенного модуля есть несколько доступных источников, и в его ModuleConfig явно не выбран источник модуля, модуль перейдет в фазу конфликта (`Conflict`):

<!-- markdownlint-disable MD031 -->
```console
$ d8 k get module module-one
NAME        STAGE    SOURCE   PHASE     ENABLED  READY
module-one                    Conflict  False    False
```
{: .nowrap-default }
<!-- markdownlint-enable MD031 -->

Чтобы разрешить конфликт, укажите источник модуля (имя ModuleSource) явно в ModuleConfig.

После скачивания модуля в кластере появятся релизы модуля — объекты ModuleRelease.

Посмотреть список релизов можно с помощью следующей команды:

```shell
d8 k get mr
```

Пример получения списка релизов модулей:

<!-- markdownlint-disable MD031 -->
```console
$ d8 k get mr
NAME                       PHASE        UPDATE POLICY   TRANSITIONTIME   MESSAGE
module-one-v0.7.23         Superseded   deckhouse       33h              
module-one-v0.7.24         Deployed     deckhouse       33h              
module-two-v1.2.0          Superseded   deckhouse       48d              
module-two-v1.2.1          Superseded   deckhouse       48d              
module-two-v1.2.3          Deployed     deckhouse       48d              
module-two-v1.2.4          Superseded   deckhouse       44d              
module-two-v1.2.5          Pending      deckhouse       44d              Waiting for the 'release.deckhouse.io/approved: \"true\"' annotation
```
{: .nowrap-default }
<!-- markdownlint-enable MD031 -->

Если релиз модуля находится в статусе `Superseded`, это значит что релиз модуля устарел, и есть более новый релиз, который его заменил.

{% alert level="warning" %}
Если релиз модуля находится в статусе `Pending`, то это значит что он требует ручного подтверждения для установки (смотри далее [про политику обновления модуля](#политика-обновления-модуля)). Подтвердить релиз модуля можно следующей командой (укажите имя moduleRelease):

```shell
d8 k annotate mr <module_release_name> modules.deckhouse.io/approved="true"
```

Для удобства это можно сделать с помощью [`d8`](/products/kubernetes-platform/documentation/v1/cli/d8/) CLI (имена модулей и версии автодополняются):

```shell
d8 system module approve <module-name> <version>
```

{% endalert %}

### Переключение модуля на другой источник модулей

Если необходимо развернуть модуль из другого источника модулей, выполните следующие шаги:

1. Создайте новый [ресурс ModuleSource](#источник-модулей).

1. Укажите его в поле `source` в ModuleConfig.

1. Проверьте, что новые релизы модуля (объекты ModuleRelease) создаются из нового источника модулей в соответствии с политикой обновления:

   ```shell
   d8 k get mr
   ```

### Политика обновления модуля

[Политика обновления модуля](../../../glossary.html#module-update-policy) — это правила, по которым Deckhouse Platform обновляет модули в кластере. Она определяется ресурсом [ModuleUpdatePolicy](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#moduleupdatepolicy), в котором можно настроить:
- [режим обновления](../../../glossary.html#update-mode) модуля (автоматический, ручной, обновления отключены);
- канал стабильности, используемый при обновлении;
- окна автоматического обновления, в пределах которых разрешено обновление модуля.

Создавать ресурс ModuleUpdatePolicy не обязательно. Если политика обновления для модуля не определена (отсутствует соответствующий ресурс ModuleUpdatePolicy), то настройки обновления соответствуют настройкам обновления самого Deckhouse Platform (параметр [update](/modules/deckhouse/configuration.html#parameters-update) модуля `deckhouse`).

Пример ресурса ModuleUpdatePolicy, политика обновления которого разрешает автоматическое обновление модуля по понедельникам и средам с 13:30 до 14:00 UTC:

```yaml
apiVersion: deckhouse.io/v1alpha2
kind: ModuleUpdatePolicy
metadata:
  name: example-update-policy
spec:
  releaseChannel: Alpha
  update:
    mode: Auto
    windows:
    - days:
      - "Mon"
      - "Wed"
      from: "13:30"
      to: "14:00"
```

Политика обновления указывается в поле `updatePolicy` в ModuleConfig.

### Включение модуля в кластере

Прежде чем включить модуль, проверьте что он доступен для включения. Выполните следующую команду, чтобы вывести список всех доступных модулей Deckhouse Platform:

```shell
d8 k get modules
```

Модуль должен быть в списке.

Пример вывода:

<!-- markdownlint-disable MD031 -->
```console
$ d8 k get module
NAME       STAGE    SOURCE   PHASE       ENABLED   READY
...
module-one                   Available   False     False                      
module-two                   Available   False     False     
...
```
{: .nowrap-default }
<!-- markdownlint-enable MD031 -->

Вывод показывает, что модуль `module-one` доступен для включения.

Если модуля нет в списке, то проверьте что определен [источник модулей](#источник-модулей) и модуль есть в списке в источнике модулей. Также проверьте [политику обновления](#политика-обновления-модуля) модуля (если она определена). Если политика обновления модуля не определена, то она соответствует политике обновления Deckhouse Platform (параметр [releaseChannel](/modules/deckhouse/configuration.html#parameters-releasechannel) и секция [update](/modules/deckhouse/configuration.html#parameters-update) параметров модуля `deckhouse`).

Включить модуль можно аналогично встроенному модулю Deckhouse Platform любым из следующих способов:

- Выполнить следующую команду (укажите имя модуля):

  ```shell
  d8 system module enable <MODULE_NAME>
  ```

- Создать ресурс `ModuleConfig` с параметром `enabled: true` и настройками модуля.

  Пример [ModuleConfig](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#moduleconfig), для включения и настройки модуля `module-one` в кластере:

  ```yaml
  apiVersion: deckhouse.io/v1alpha1
  kind: ModuleConfig
  metadata:
    name: module-one
  spec:
    enabled: true
    settings:
      parameter: value
    version: 1
  ```

### Если что-то пошло не так

Если при включении модуля в кластере возникли ошибки, то получить информацию о них можно следующими способами:
- Посмотреть журнал Deckhouse:

  ```shell
  d8 k -n d8-system logs -l app=deckhouse
  ```

- Посмотреть объект Module подробнее:

  ```console
  d8 k get module module-one -oyaml
  ```
  
- Посмотреть объект ModuleConfig модуля:

  Пример вывода информации об ошибке модуля `module-one`:

  <!-- markdownlint-disable MD031 -->
  ```console
  $ d8 k get moduleconfig module-one
  NAME        ENABLED   VERSION   AGE   MESSAGE
  module-one  true                7s    Ignored: unknown module name
  ```
  {: .nowrap-default }
  <!-- markdownlint-enable MD031 -->

- Посмотреть объект ModuleSource:

  Пример вывода если у источника модуля есть проблемы со скачиванием модуля:

  <!-- markdownlint-disable MD031 -->
  ```console
  $ d8 k get ms
  NAME        COUNT   SYNC   MSG
  example     2       16s    Some errors occurred. Inspect status for details
  ```
  {: .nowrap-default }
  <!-- markdownlint-enable MD031 -->

По аналогии [с DeckhouseRelease](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#deckhouserelease) (ресурсом [релиза Deckhouse Platform](../../../glossary.html#dp-release)) у модулей есть аналогичный ресурс — [ModuleRelease](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#modulerelease). Deckhouse Platform создает ModuleRelease исходя из того, что хранится в хранилище образов.
При поиске проблем с модулем проверьте также доступные в кластере ModuleRelease:

```shell
d8 k get mr
```

Пример вывода:

<!-- markdownlint-disable MD031 -->
```console
$ d8 k get mr
NAME                 PHASE        UPDATE POLICY          TRANSITIONTIME   MESSAGE
module-1-v1.23.2     Pending      example-update-policy  3m               Waiting for the 'release.deckhouse.io/approved: "true"' annotation
```
{: .nowrap-default }
<!-- markdownlint-enable MD031 -->

В примере вывода показан ModuleRelease, когда режим обновления (параметр [update.mode](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#moduleupdatepolicy-v1alpha2-spec) ModuleUpdatePolicy установлен в `Manual`. В этом случае необходимо вручную подтвердить установку новой версии модуля, установив на ModuleRelease аннотацию `modules.deckhouse.io/approved="true"`:

```shell
d8 k annotate mr module-1-v1.23.2 modules.deckhouse.io/approved="true"
```

Для удобства это можно сделать с помощью [`d8`](/products/kubernetes-platform/documentation/v1/cli/d8/) CLI (имена модулей и версии автодополняются):

```shell
d8 system module approve module-1 v1.23.2
```

## Подключение Deckhouse Module Tools для проверки модуля

Для автоматической проверки структуры модуля и, при необходимости, отправки статистики, в сборку можно подключить Deckhouse Module Tools (DMT).

### Для GitHub-проектов

Для GitHub доступен отдельный [GitHub Action](https://github.com/deckhouse/modules-actions/blob/main/lint/action.yml) для подключения DMT к модулю.

Чтобы подключить DMT, в конфигурации workflow сборки `[project].github/workflows/build.yml` добавьте шаг для выполнения проверки:

{% raw %}

```yaml
jobs:
  lint:
    runs-on: ubuntu-latest
    continue-on-error: true
    name: Linting
    steps:
      - uses: actions/checkout@v4
      - uses: deckhouse/modules-actions/lint@main
      env:
         DMT_METRICS_URL: ${{ secrets.DMT_METRICS_URL }}
         DMT_METRICS_TOKEN: ${{ secrets.DMT_METRICS_TOKEN }}
```

{% endraw %}

Переменные `DMT_METRICS_URL` и `DMT_METRICS_TOKEN` – необязательные. При их наличии DMT будет отправлять телеметрию на указанный адрес.

> Если модуль находится в GitHub-группе `deckhouse`, значения этих переменных будут автоматически получены из настроенных секретов.

Пример полной конфигурации можно увидеть в файле [build_dev.yml](https://github.com/deckhouse/csi-nfs/blob/main/.github/workflows/build_dev.yml#L39C1-L42C62).

Для упрощения настройки сборки воспользуйтесь [шаблонами конфигурации](https://github.com/deckhouse/modules-actions/blob/main/.examples/build.yml).

### Для GitLab-проектов

Для GitLab также доступны готовые шаблоны, которые можно подключить в `.gitlab-ci.yml`  для автоматической настройки процессов сборки и проверки корректности:

- **Setup**: [Шаблон конфигурации для настройки](https://github.com/deckhouse/modules-gitlab-ci/blob/main/templates/Setup.gitlab-ci.yml).
- **Build**: [Шаблон конфигурации для процесса сборки](https://github.com/deckhouse/modules-gitlab-ci/blob/main/templates/Build.gitlab-ci.yml).

#### Шаги для подключения

1. В файле `.gitlab-ci.yml` вашего проекта добавьте ссылки на шаблоны:

    ```yaml
    include:
      - remote: https://raw.githubusercontent.com/deckhouse/modules-gitlab-ci/refs/heads/main/templates/Setup.gitlab-ci.yml
      - remote: https://raw.githubusercontent.com/deckhouse/modules-gitlab-ci/refs/heads/main/templates/Build.gitlab-ci.yml
    ```

1. После подключения шаблонов, в той же конфигурации `.gitlab-ci.yml` добавьте шаг для выполнения проверки:

    ```yaml
    Lint:
      extends: .lint
    ```
