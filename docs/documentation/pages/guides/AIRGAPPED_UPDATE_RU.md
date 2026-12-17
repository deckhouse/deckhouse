---
title: Обновление Deckhouse Platform в закрытом окружении
permalink: ru/guides/airgapped-update.html
description: Руководство по обновлению Deckhouse Platform в закрытом окружении.
lang: ru
---

{% alert level="info" %}
В руководстве рассматривается Deckhouse Platform Enterprise Edition, но механизмы аналогичны и для [других редакций](../reference/revision-comparison.html).

Для выполнения приведённых в руководстве команд потребуется аутентификация в хранилище образов контейнеров `registry.deckhouse.ru`. Для аутентификации используйте `license-token` в качестве имени и ваш [лицензионный ключ](../glossary.html#license-key) в качестве пароля.

В руководстве используется сторонняя утилита [crane](https://github.com/google/go-containerregistry?tab=readme-ov-file#crane) для анализа хранилища образов. Перед началом работ установите её в соответствии [с официальной инструкцией](https://github.com/google/go-containerregistry/blob/main/cmd/crane/README.md#installation).
{% endalert %}

## Механика обновления платформы с помощью релизных каналов

Обновления Deckhouse Platform основаны [на каналах обновлений](../architecture/updating.html#каналы-обновлений). [Канал обновлений](../glossary.html#release-channel), заданный для установленной у вас копии Deckhouse Platform, можно посмотреть [в ModuleConfig `deckhouse`](/modules/deckhouse/configuration.html), выполнив команду:

```bash
d8 k get mc deckhouse -o jsonpath='{.spec.settings.releaseChannel}'
```

Пример вывода:

```console
Stable
```

Технически обновление Deckhouse Platform выглядит следующим образом: в хранилище образов находится образ с именем `release-channel` и тегом по названию канала обновлений, который указывает на образ уже конкретной версии Deckhouse Platform (при выпуске новой версии этот образ заменяется на новый).

Пример ниже показывает содержимое образа Deckhouse Platform Enterprise Edition с каналом обновлений Alpha.

Выполните следующую команду:

```bash
crane export registry.deckhouse.ru/deckhouse/ee/release-channel:alpha | tar -tf -
```

В результате будет выведен список файлов и директорий, содержащихся внутри образа:

```console
changelog.yaml
version.json
.werf
.werf/stapel
.werf/tmp
.werf/tmp/ssh-auth-sock
```

В образе содержатся два основных файла:

* `changelog.yaml` — содержит описание изменений;
* `version.json` — содержит данные о [canary-развёртывании](../glossary.html#canary-deployment) релиза (`canary`), требования (`requirements`) и нарушения (`disruptions`) ([устаревшее поле](../reference/api/cr.html#deckhouserelease-v1alpha1-spec-disruptions)) релиза, а также саму версию релиза в поле `version`.
  
  Чтобы посмотреть содержимое файла `version.json`, выполните команду:

  ```bash
  crane export registry.deckhouse.ru/deckhouse/ee/release-channel:alpha | tar -xOf - version.json | jq
  ```

  Пример содержимого `version.json`:

  ```json
  {
    "canary": {
      "alpha": {
        "enabled": true,
        "waves": 2,
        "interval": "5m"
      },
      "beta": {
        "enabled": false,
        "waves": 1,
        "interval": "1m"
      },
      "early-access": {
        "enabled": true,
        "waves": 6,
        "interval": "30m"
      },
      "stable": {
        "enabled": true,
        "waves": 6,
        "interval": "30m"
      },
      "rock-solid": {
        "enabled": false,
        "waves": 5,
        "interval": "5m"
      }
    },
    "requirements": {
      "k8s": "1.29",
      "disabledModules": "delivery,l2-load-balancer,ceph-csi",
      "migratedModules": "",
      "autoK8sVersion": "1.31",
      "ingressNginx": "1.9",
      "nodesMinimalOSVersionUbuntu": "18.04",
      "nodesMinimalOSVersionDebian": "10",
      "istioMinimalVersion": "1.21",
      "metallbHasStandardConfiguration": "true",
      "unmetCloudConditions": "true",
      "nodesMinimalLinuxKernelVersion": "5.8.0"
    },
    "disruptions": {
      "1.36": [
        "ingressNginx"
      ]
    },
    "version": "v1.71.5"
  }
  ```

При изменении значения в поле версии (`version`) в файле `version.json` в хранилище образов Deckhouse Platform в кластере применяет новый релиз: создаётся `deckhouserelease` и начинается процесс обновления.

{% alert level="info" %}
Если для модуля `deckhouse` задан ручной [режим обновления](../glossary.html#update-mode) (поле [`settings.update.mode`](/modules/deckhouse/configuration.html#parameters-update-mode)), обновление версии требуется подтвердить вручную.
{% endalert %}

При разрыве [минорных версий](../glossary.html#minor-version) между версией в кластере и версией в образе `release-channel` Deckhouse Platform автоматически попробует восстановить промежуточные `deckhouserelease` для выполнения последовательного обновления.

{% alert level="warning" %}
Обратите внимание, что Deckhouse Platform нельзя обновлять непоследовательно, пропуская минорные релизы (это не относится к патч-релизам). В минорных релизах зачастую присутствуют миграции, которые должны применяться последовательно. Эти миграции время от времени удаляются. Пропуск минорных релизов может привести к следующим последствиям:

- образование «мусора»;
- некорректная работа кластера из-за невыполненных миграций.
{% endalert %}

## Механика обновления модулей из источника

[Модули из источника](../glossary.html#module-from-source) имеют схожую механику обновления, но их релизный цикл отвязан от релизов платформы и полностью самостоятелен.

В кластере есть ресурсы [ModuleSource](../reference/api/cr.html#modulesource), которые отслеживаются Deckhouse Platform, и на основе которых обнаруживается список доступных модулей.

Чтобы посмотреть, из какого репозитория будут устанавливаться модули, используйте команду:

```bash
d8 k get ms deckhouse -o jsonpath='{.spec.registry.repo}'
```

Пример вывода:

```console
registry.deckhouse.ru/deckhouse/ee/modules
```

Посмотреть содержимое репозитория можно с помощью команды:

```bash
crane ls registry.deckhouse.ru/deckhouse/ee/modules
```

Пример вывода:

```console
commander-agent
console
csi-ceph
csi-nfs
observability
operator-postgres
pod-reloader
prompp
sds-local-volume
sds-node-configurator
sds-replicated-volume
secrets-store-integration
snapshot-controller
stronghold
virtualization
```

В качестве примера рассмотрим содержимое образа модуля `console`. В хранилище образов лежит образ с неизменным именем `release` и тегом по имени канала, указывающим на образ уже конкретной версии модуля `console` (при выпуске новой версии модуля этот образ заменяется на новый).

Чтобы посмотреть содержимое этого образа, используйте команду:

```bash
crane export registry.deckhouse.ru/deckhouse/ee/modules/console/release:alpha | tar -tf -
```

Пример вывода:

```console
changelog.yaml
version.json
```

Образ модуля, аналогично образу самой платформы Deckhouse Platform, содержит файлы `changelog.yaml` и `version.json`.

Для просмотра содержимого файла `version.json` используйте команду:

```bash
crane export registry.deckhouse.ru/deckhouse/ee/modules/console/release:alpha | tar -xOf - version.json | jq
```

Пример содержимого `version.json`:

```json
{
  "version": "v1.39.4"
}
```

В поле `version` содержится версия модуля. При её изменении Deckhouse Platform применяет новый релиз (создаётся `modulerelease` и начинается процесс обновления).

{% alert level="warning" %}
Обратите внимание, что модули нельзя обновлять непоследовательно, пропуская через минорные релизы (это не относится к патч-релизам). В минорных релизах зачастую присутствуют миграции, которые должны применяться последовательно. Эти миграции время от времени удаляются. Пропуск минорных релизов может привести к следующим последствиям:

- образование «мусора»;
- некорректная работа кластера из-за невыполненных миграций.
{% endalert %}

При отсутствии необходимых [минорных версий](../glossary.html#minor-version) Deckhouse Platform выведет ошибку вида `minor version is greater than deployed $version by one`.

При разрыве минорных версий между версией в кластере и версией в образе `release` Deckhouse Platform автоматически попробует восстановить промежуточные `modulerelease` для выполнения последовательного обновления.

## Механика обновления баз данных сканера уязвимостей

{% alert level="warning" %}
Доступно в Deckhouse Platform EE, Ultimate, CSE Lite, CSE Pro,  Certified Pro, Certified Core.
{% endalert %}

[Базы уязвимостей](../glossary.html#vulnerability-database) обновляются раз в 6 часов. Модуль `operator-trivy` в кластере самостоятельно скачивает их из хранилища образов контейнеров один раз за этот промежуток.

Образы баз уязвимостей на примере [Deckhouse Platform EE](/modules/operator-trivy/) имеют постоянные имена и теги и находятся по путям:

```text
registry.deckhouse.ru/deckhouse/ee/security/trivy-db:2
registry.deckhouse.ru/deckhouse/ee/security/trivy-java-db:1
registry.deckhouse.ru/deckhouse/ee/security/trivy-checks:0
registry.deckhouse.ru/deckhouse/ee/security/trivy-bdu:1
```

Для настройки периодического обновления образов баз данных уязвимостей используйте конструкцию вида:

```bash
d8 mirror pull --source='registry.deckhouse.ru/deckhouse/ee' --license='<LICENSE_TOKEN>' --no-platform --no-modules $(pwd)/d8-bundle-security-db && d8 mirror push $(pwd)/d8-bundle-security-db <PRIVATE_REGISTRY_HOSTNAME>:5050/dkp/ee --registry-login='<REGISTRY_LOGIN>' --registry-password='<REGISTRY_PASSWORD>' --tls-skip-verify
```

Здесь:

* `<LICENSE_TOKEN>` — [лицензионный ключ](../glossary.html#license-key) Deckhouse Platform;
* `<PRIVATE_REGISTRY_HOSTNAME>` — адрес приватного хранилища образов контейнеров;
* `<REGISTRY_LOGIN>` и `<REGISTRY_PASSWORD>` — учётные данные для доступа к приватному хранилищу образов контейнеров.

## Пример сценария обновления платформы, модулей и баз данных уязвимостей

Чтобы выполнить в [закрытом окружении](../glossary.html#private-environment) обновление Deckhouse Platform, используемых модулей и баз данных уязвимостей до актуальных версий, скачайте последние патч-релизы всех минорных версий платформы и указанных модулей и загрузите их в ваше хранилище образов.

{% alert level="warning" %}
Если [кластер с одним master-узлом](../glossary.html#single-master) изолирован, при обновлении Deckhouse Platform до нового релиза, который меняет образы самого [внутрикластерного кеша](../glossary.html#in-cluster-cache), перезапускается единственная реплика кеша. Пока она перезапускается, узлы не могут загружать образы из кеша, поэтому запуск подов может задержаться.
{% endalert %}

Не удаляйте под кеша вручную, чтобы ускорить обновление. Если новые образы самого кеша ещё не загружены на узел, кеш может не запуститься.

Если сработал алерт `D8RegistryStorageUpdateBlocked`, проверьте его причину в разделе [«Как обновляется кеш»](/modules/registry/latest/faq.html#как-обновляется-кеш) FAQ модуля `registry`.

Если запустить конструкцию `d8 mirror pull --source='registry.deckhouse.ru/deckhouse/ee' --license='<LICENSE_TOKEN>' $(pwd)/d8-bundle` для скачивания всех образов, находящихся на релизных каналах, и всех модулей (которых уже более 30 для Deckhouse Platform EE), то в результате получится объёмный `d8-bundle` (на момент написания руководства объём директории `d8-bundle` составил более 50 ГБ).

Чтобы этого не происходило, выкачивать следует только соответствующие вашей версии образы по следующей инструкции:

1. Получите версию Deckhouse Platform в кластере с помощью команды:

   ```bash
   d8 k -n d8-system get deployment deckhouse -o json | jq -r '.metadata.annotations | {"core.deckhouse.io/edition","core.deckhouse.io/version"}'
   ```

   Пример вывода:

   ```console
   {
     "core.deckhouse.io/edition": "EE",
     "core.deckhouse.io/version": "v1.68.13"
   }
   ```

1. Получите список установленных модулей в кластере:

   ```bash
   d8 k get mr | grep Deployed
   ```

   Пример вывода:

   ```console
   commander-agent-v1.2.4             Deployed                     13d
   console-v1.35.1                    Deployed                     7d4h
   ```

   Добавьте полученный список к команде `d8 mirror pull` в виде ключей: `--include-module='commander-agent@1.2.4' --include-module='console@1.35.1'`.

   Или используйте однострочник вида:

   ```bash
   d8 k get mr -o json | jq -r '.items[] | select(.status.phase == "Deployed") | "--include-module='\''\(.spec.moduleName)@\(.spec.version)'\''"' | paste -sd " " -
   ```

   При зеркалировании образов платформы `d8` также подбирает совместимые опубликованные версии плагинов `package` и `system`. Чтобы включить конкретную версию, добавьте `--include-plugin='system@=<TAG>'`, подставив опубликованный тег. С флагом `--proxy-registry` укажите точные теги всех нужных плагинов и их обязательных зависимостей.

1. Сформируйте финальную команду для скачивания образов, используя полученные ранее параметры:

   ```bash
   d8 mirror pull --source='registry.deckhouse.ru/deckhouse/ee' --license='<LICENSE_TOKEN>' --since-version='v1.68.13' --include-module='commander-agent@1.2.4' --include-module='console@1.35.1' $(pwd)/d8-bundle
   ```

   > Если вы настроили периодическое скачивание и загрузку в ваше хранилище образов контейнеров баз данных уязвимостей, то можно добавить флаг `--no-security-db` для исключения их из процесса перекачивания образов.

   В результате выполнения команды будут скачаны последние патч-релизы всех [минорных версий](../glossary.html#minor-version) платформы и указанных модулей, начиная с последних [патч-версий](../glossary.html#patch-version) минорных версий релиза до актуальных версий, находящихся [на релизных каналах](https://releases.deckhouse.ru/ee).

1. Загрузите полученные артефакты в ваше хранилище следующей командой:

   ```bash
   d8 mirror push $(pwd)/d8-bundle <PRIVATE_REGISTRY_HOSTNAME>:5050/dkp/ee --registry-login='<REGISTRY_LOGIN>' --registry-password='<REGISTRY_PASSWORD>' --tls-skip-verify
   ```

   Если вы переносили плагины для кластера Deckhouse Platform, проверьте доступность нужной версии в целевом хранилище через прокси кластера. В следующем примере используется kubeconfig пользователя с [правами на загрузку плагинов](/modules/registry-packages-proxy/#роли-rbac-создаваемые-модулем).

   ```bash
   d8 dist plugins versions system
   ```

1. Проверьте состояние обновления в кластере с помощью команд:

   ```bash
   d8 k get deckhousereleases.deckhouse.io
   d8 k get modulereleases.deckhouse.io
   d8 system queue list
   ```

## Возможные проблемы

### Release is suspended

При попытке скачать образы платформы с помощью команды `d8 mirror pull d8-bundle/ --license='<LICENSE_KEY>'` возможно возникновение следующей ошибки:

```console
Sep  9 00:10:57.145 INFO  ╔ Pull Deckhouse Platform
Sep  9 00:11:01.532 ERROR Pull Deckhouse Platform failed error="Find tags to mirror: Find versions to mirror: get stable release version from registry: Cannot mirror Deckhouse: source registry contains suspended release channel \"stable\", try again later"
Error: pull failed, see the log for details
```

Это значит, что на одном из [каналов обновлений](../glossary.html#release-channel) развёртывание релиза остановлено. Такая ситуация возникает, если в [образ канала обновлений](../glossary.html#release-channel-image) поступает версия, на которую нужно обновляться, но случилась ситуация, при которой дальнейшее развёртывание релиза на канал остановлено — образ канала обновлений патчится, и в него добавляется флаг `suspend`.

Тем не менее скачать версию платформы в таком случае всё равно возможно с указанием флага `--deckhouse-tag` для `d8 mirror pull`. Например:

```bash
d8 mirror pull d8-bundle/ --license='<LICENSE_KEY>' --deckhouse-tag='v1.71.3'
```

Пример вывода:

```console
Sep 16 12:56:25.074 INFO  ╔ Pull Deckhouse Platform
Sep 16 12:56:25.713 INFO  ║ Skipped releases lookup as tag "v1.71.3" is specifically requested with --deckhouse-tag
Sep 16 12:56:25.714 INFO  ║ Creating OCI Image Layouts
Sep 16 12:56:25.720 INFO  ║ Resolving tags
Sep 16 12:56:26.715 INFO  ║╔ Pull release channels and installers
Sep 16 12:56:26.716 INFO  ║║ Beginning to pull Deckhouse release channels information
Sep 16 12:56:26.717 INFO  ║║ [1 / 1] Pulling registry.deckhouse.ru/deckhouse/ee/release-channel:v1.71.3
Sep 16 12:56:27.087 INFO  ║║ Deckhouse release channels are pulled!
Sep 16 12:56:27.087 INFO  ║║ Beginning to pull installers
Sep 16 12:56:27.087 INFO  ║║ [1 / 1] Pulling registry.deckhouse.ru/deckhouse/ee/install:v1.71.3
...
```

## Особенности при работе с сертифицированной редакцией платформы

При обновлении Deckhouse Platform CSE учитывайте следующие особенности:

* Адрес хранилища образов для Deckhouse Platform CSE: `registry-cse.deckhouse.ru/deckhouse/cse`.
* Начиная с Deckhouse Platform CSE 1.73, платформа поддерживает канал обновлений LTS. После загрузки образов в [локальное хранилище](../glossary.html#local-storage) образов обновление выполняется согласно настройкам [в блоке `spec.settings.update`](/modules/deckhouse/configuration.html#parameters-update) в ModuleConfig `deckhouse`.
* При обновлении с версии, предшествующей Deckhouse Platform CSE 1.73, канал обновлений не используется. Выполните обновление, следуя [«Руководству по обновлению Deckhouse Platform CSE»](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.73-cse/update.html).
