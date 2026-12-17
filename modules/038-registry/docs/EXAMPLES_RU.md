---
title: "Модуль registry: примеры использования"
description: "Пошаговые примеры переключения между режимами registry в Deckhouse Platform."
---

{% alert level="warning" %}
Если в процессе переключения образ какого-либо модуля не загрузился заново и модуль не переустановился, для устранения проблемы воспользуйтесь [инструкцией](/products/kubernetes-platform/documentation/v1/faq.html#что-делать-если-образ-модуля-не-скачался-и-модуль-не-переустанов).
{% endalert  %}

## Включение модуля

Чтобы модуль начал управлять тем, как кластер загружает образы, задайте [`mode: Managed`](configuration.html#parameters-mode) и укажите данные хранилища образов контейнеров:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: registry
spec:
  version: 1
  enabled: true
  settings:
    mode: Managed
    primary:
      upstream:
        host: registry.deckhouse.io
        path: /deckhouse/ee
        scheme: HTTPS
        auth:
          license: <LICENSE_KEY>
```

Модуль публикует готовый вариант этой конфигурации для вашего кластера — с адресом, путём,
схемой, удостоверяющим центром и учётными данными того хранилища образов контейнеров, из которого кластер уже
загружает образы:

```bash
d8 k -n d8-system get secret registry-suggested-config -o jsonpath='{.data.registry-mc\.yaml}' | base64 -d
```

Просмотрите его и примените. Это экономит не столько набор текста, сколько перенос: эти значения
разбросаны по секрету и по docker-конфигурации, и именно при переписывании руками появляется
обрезанный путь или неверный удостоверяющий центр — в единственной настройке, которая решает,
сможет ли кластер загружать образы вообще.

Чтобы посмотреть, как изменение вступает в силу, используйте команды:

```bash
d8 k get registryconfig registry -o jsonpath='{.status}' | jq
d8 k get registrynodes -o custom-columns=\
NODE:.metadata.name,APPLIED:.status.observedGeneration,OK:.status.reconciled,BACKENDS:.status.activeBackends
```

## Включение внутрикластерного кеша

Чтобы включить внутрикластерный кеш, добавьте ModuleConfig модуля настройку [`storage.cache`](configuration.html#parameters-storage-cache) и укажите размер хранилища:

```yaml
spec:
  settings:
    mode: Managed
    primary:
      upstream:
        host: registry.deckhouse.io
        path: /deckhouse/ee
        auth:
          license: <LICENSE_KEY>
    storage:
      cache: true
      size: 50Gi
```

На узлах при этом не перенастраивается ничего. Container runtime и так запрашивает у агента информацию про любое хранилище образов контейнеров, а агент начинает в первую очередь обращаться к кешу, оставляя upstream резервным путём. Поэтому отсутствие данных в кеше с первой же минуты означает более медленную загрузку, а не неудачную.

Чтобы проверить наполнение внутрикластерного кеша, используйте команду:

```bash
d8 k get registrystorage registry -o jsonpath='{.status}' | jq '{phase,fill,leader,allReplicasFull}'
```

Выключение внутрикластерного кеша — то же изменение в обратную сторону, и такое же безопасное. Блобы на диске остаются нетронутыми, поэтому при повторном включении кеш пополнится уже накопленными данными, а не начнёт наполняться с нуля. Если возвращаться к кешу вы не собираетесь, [освободите занимаемое им место](faq.html#как-удалить-с-узла-оставшиеся-данные-кеша).

## Установка изолированного кластера

Кластер можно сразу установить изолированным: образы попадают в него из бандла через установщик, а upstream'а у
кластера нет с самого начала. Как устроена такая установка и какие у неё ограничения, описано в разделе
[«Установка из бандла»](/modules/registry/#установка-из-бандла).

Чтобы установить изолированный кластер из бандла, выполните следующие шаги:

1. Подготовьте список модулей, которые будут работать в кластере и будут добавлены в бандл вручную. [Встроенные модули](/products/kubernetes-platform/documentation/v1/glossary.html#built-in-module) Deckhouse Platform всегда входят в бандл (их добавлять в список не нужно), а [модули из источника](/products/kubernetes-platform/documentation/v1/architecture/module-development/run/#источник-модулей) скачиваются, только если их указать в списке. Но при этом если ни один модуль из источника не указан в списке, при выполнении команды `d8 mirror pull` будут скачаны все модули из источника: для редакции Ultimate/EE 1.78, например, это 77 модулей и около 75 ГБ, из них 40 % — модули, которые в типовом кластере не включаются (`ai-*`, `code`, `sds-*`, `managed-*`). Весь бандл проходит через SSH-соединение установщика с первым master-узлом и размещается на его диске, поэтому лишние модули увеличивают время установки и занимают место на диске.

   Включите в список:

   - модуль облачного провайдера (если изолированный кластер устанавливается в облаке);
   - модули из источника, которые вам необходимы;
   - модули из `requirements.modules` всех выше перечисленных модулей: `d8 mirror pull` зависимости не добавляет.

   Наборы модулей и зависимости модуля записаны в его `module.yaml` (`accessibility.editions.<редакция>.enabledInBundles`,
   а если ключа редакции нет — `accessibility.editions._default.enabledInBundles`; `requirements.modules`). Для получения этой информации используйте команды:

   Получить список модулей, доступных для определенной редакции:

   ```bash
   crane ls registry.deckhouse.ru/deckhouse/<EDITION>/modules
   ```

   Посмотреть файл `module.yaml` для конкретного модуля:

   ```bash
   crane export registry.deckhouse.ru/deckhouse/<EDITION>/modules/<MODULE_NAME>/release:<CHANNEL> - \
     | tar -xO module.yaml
   ```

   Пример фрагмента `module.yaml` с зависимостями от других модулей:

   ```yaml
   requirements:
     deckhouse: ">= 1.68"
     kubernetes: ">= 1.29"
     bootstrapped: true
     modules:
       cert-manager: ">= 0.0.0"
   ```

   Модули, которые понадобятся позже, загрузите в кластер командой `d8 mirror push`, как описано в разделе
   [«Механика обновления модулей из источника»](/products/kubernetes-platform/documentation/v1/guides/airgapped-update.html#механика-обновления-модулей-из-источника).

1. На машине с доступом в интернет скачайте бандл той версии и редакции Deckhouse Platform, которую будете устанавливать. Все модули из списка, подготовленного на предыдущем шаге, перечислите с помощью флагов `--include-module`:

   ```bash
   d8 mirror pull --source registry.deckhouse.ru/deckhouse/<EDITION> --license <LICENSE_KEY> \
     --deckhouse-tag <VERSION> --no-security-db \
     --include-module <MODULE_NAME> --include-module <MODULE_NAME> ./d8-bundle
   ```

   Если указан флаг `--no-security-db`, базы сканера уязвимостей не скачиваются: они нужны, только если в кластере будет включён модуль `operator-trivy`.

1. Посчитайте число уникальных дайджестов в бандле — это значение для
   [`storage.source.expectedDigests`](configuration.html#parameters-storage-source-expecteddigests):

   ```bash
   for t in ./d8-bundle/*.tar; do tar -xOf "$t" --wildcards '*index.json'; done \
     | jq -r '.manifests[]?.digest' | sort -u > bundle-digests
   wc -l < bundle-digests
   ```

   Считайте по всем архивам бандла. В `platform.tar` файл `index.json` лежит в корне, а в архивах модулей — в
   подкаталогах, поэтому подсчёт только по `platform.tar` даст заниженное значение.

   Затем проверьте, что бандл и установщик из одной сборки. Установщик запрашивает из бандла образы по
   дайджестам, записанным в него при сборке, и все они должны быть в бандле:

   ```bash
   docker run --rm --entrypoint cat registry.deckhouse.ru/deckhouse/<EDITION>/install:<VERSION> \
     /deckhouse/candi/images_digests.json \
     | jq -r '.. | strings | select(startswith("sha256:"))' | sort -u > installer-digests
   comm -23 installer-digests bundle-digests | wc -l
   ```

   Команда должна вывести `0`. Иначе бандл и установщик разных версий или редакций. Если использовать бандл и установщик разных версий или редакций, в облачном кластере установка
   остановится в самом начале с ошибкой `manifest descriptor ... not found`, а в статическом — после настройки
   первого узла, когда под `deckhouse` останется в `ImagePullBackOff` с ошибкой `not found` для образа
   `registry.d8-system.svc:5001/system/deckhouse@sha256:...`.

1. Перенесите бандл на машину внутри периметра, с которой будете запускать установщик. Установщик раздаёт бандл
   с этой машины, а первый master-узел получает его через обратный SSH-туннель, то есть весь бандл проходит через
   SSH-соединение с узлом. Выбирайте машину в одной сети с узлами: на медленном или нестабильном канале установка
   затягивается или прерывается. Для облачного кластера с этой машины и из кластера должен быть доступен API облака.

1. Подготовьте конфигурацию установки:

   - В InitConfiguration не указывайте хранилище образов контейнеров (`imagesRepo` и `registryDockerCfg`).
   - Добавьте ModuleConfig `registry` с кешем, описанием бандла и без `primary.upstream`:

     ```yaml
     apiVersion: deckhouse.io/v1alpha1
     kind: ModuleConfig
     metadata:
       name: registry
     spec:
       enabled: true
       version: 1
       settings:
         mode: Managed
         storage:
           cache: true
           size: 40Gi # Не меньше размера бандла.
           source:
             bundleRef: d8-mirror-bundle
             expectedDigests: 860 # Число из шага 3.
     ```

   - Рассчитайте диск master-узлов. Во время установки [`storage.size`](configuration.html#parameters-storage-size)
     не применяется: установщик загружает весь бандл в каталог `/opt/deckhouse/registry` на первом master-узле,
     а ограничивает запись только резерв — 20 % файловой системы (не больше 60 ГиБ), которые остаются свободными. Кеш продолжает
     работать с этими данными, а остальные master-узлы получают копию набора образов. На корневом диске каждого
     master-узла должны поместиться бандл, система с образами контейнеров и резерв. Например, для бандла 18 ГБ
     хватает диска 60 ГиБ и `storage.size: 40Gi`.
   - Подготовьте путь для обновлений. Новые образы попадают в изолированный кластер только через `d8 mirror push`
     через эндпоинт публикации. Чтобы он появился, задайте
     [`publicDomainTemplate`](/products/kubernetes-platform/documentation/v1/reference/api/global.html#parameters-modules-publicdomaintemplate),
     не выключайте модуль `cert-manager` и добавьте в конфигурацию установки
     [IngressNginxController](/modules/ingress-nginx/cr.html#ingressnginxcontroller). Подробнее — в разделе
     [«Изолированные кластеры»](/modules/registry/#изолированные-кластеры).

1. Запустите установщик той же версии и редакции, что и бандл, и передайте ему каталог бандла в флаге
   `--img-bundle-path`. Если установщик работает в контейнере, смонтируйте каталог бандла в контейнер.

   ```bash
   dhctl bootstrap \
     --ssh-user=<SSH_USER> --ssh-agent-private-keys=/tmp/.ssh/<SSH_PRIVATE_KEY_FILE> \
     --config=/config.yml \
     --img-bundle-path=/d8-bundle
   ```

1. После установки проверьте, что кеш готов, а upstream'а у кластера нет:

   ```bash
   d8 k get registrystorage registry -o jsonpath='{.status}' | jq '{phase,fill,leader}'
   d8 k get registryconfig registry -o jsonpath='{.status.effectiveUpstream}'
   ```

   `phase` должен быть `Ready`, а `effectiveUpstream` — пустым. `fill.total` равен `expectedDigests`, то есть
   числу образов во всём бандле, а `fill.filled` — числу образов из набора, нужного кластеру, которые хранит
   лидер. Поэтому при `Ready` `filled` меньше `total`.

   Затем найдите поды, которые не смогли загрузить образ:

   ```bash
   d8 k get pods -A | grep -E 'ErrImagePull|ImagePullBackOff'
   ```

   Такой под означает, что образа его модуля нет в бандле. Скачайте бандл с этим модулем
   (`d8 mirror pull --include-module <MODULE_NAME>`) и загрузите его в кластер командой `d8 mirror push`, как
   описано в разделе [«Переход в air-gap»](#переход-в-air-gap).

   Сразу после установки часть модулей может работать не на последних версиях своего канала обновлений, а их
   минорные обновления — ждать подтверждения: релизы в статусе `Pending` с сообщением об аннотации
   `modules.deckhouse.io/approved`. С изолированностью кластера это не связано.

   ```bash
   d8 k get modulereleases | grep Pending
   ```

Для `dhctl converge`, изменения числа master-узлов и `dhctl destroy` в изолированном кластере установщику не нужен
доступ к хранилищу образов: недостающие образы он получает из хранилища кластера через SSH-соединение с master-узлом.
Используйте установщик той же версии DP, что работает в кластере.

## Переход в air-gap

У изолированного кластера нет upstream'а (не указан в параметре [`primary.upstream`](configuration.html#parameters-primary-upstream)). Кеш для такого кластера — единственный источник образов, а путь внутрь — `d8 mirror push`. Поскольку полнота кеша должна быть проверяемой, прежде чем можно будет доверять только ему, в [`storage.source`](configuration.html#parameters-storage-source) необходимо описать ожидаемый набор образов.

Для перевода кластера air-gap выполните следующие действия:

1. Скачайте образы на машину, у которой есть доступ в интернет:

   ```bash
   d8 mirror pull --license <LICENSE_KEY> ./d8-bundle
   ```

1. Загрузите их в кластер через эндпоинт публикации:

   ```bash
   PUSH_SECRET=$(d8 k -n d8-system get secret registry-storage-push -o json)
   d8 mirror push ./d8-bundle registry.example.com/system/deckhouse \
     --registry-login "$(echo "$PUSH_SECRET" | jq -r .data.username | base64 -d)" \
     --registry-password "$(echo "$PUSH_SECRET" | jq -r .data.password | base64 -d)"
   ```

   Эндпоинт публикации существует, только пока включён кеш, задан `publicDomainTemplate` и включён
   модуль `cert-manager`; см. [«Изолированные кластеры»](/modules/registry/#изолированные-кластеры).

1. Опишите ожидаемый набор образов в кеше и уберите upstream:

   ```yaml
   spec:
     settings:
       mode: Managed
       storage:
         cache: true
         size: 50Gi
         source:
           bundleRef: d8-mirror-bundle
           expectedDigests: 459
   ```

Upstream убирается с узлов не в тот момент, когда его убрали из конфигурации, а когда лидер
кеша будет держать весь ожидаемый набор образов и в неймспейсах платформы (`kube-system` и `d8-*`)
не останется ссылок на upstream. Это единственный переход, который иначе мог бы оставить
все узлы без источника образов, поэтому он ждёт — и сообщает об этом.
Когда upstream убирается, хранилище образов перезапускается, и ресурс RegistryStorage может
ненадолго перейти в `Failed`: это ожидаемо, дождитесь возврата в `Ready`.

{% alert level="warning" %}
Нагрузки в других неймспейсах не учитываются. Если образы ваших нагрузок ссылаются на адрес
upstream, переведите их на адрес внутри кластера до того, как убрать upstream: после его снятия
им неоткуда будет скачать образы.
{% endalert %}

Для проверки статуса перехода используйте команды:

Проверьте, содержит ли лидер кеша весь ожидаемый набор образов и сколько нагрузок платформы ещё
ссылаются на upstream (`upstreamReferences`):

```bash
d8 k get registrystorage registry -o jsonpath='{.status}' | jq '{safeToDropUpstream,fill,upstreamReferences}'
```

Ненулевое `upstreamReferences` означает, что обновление нагрузок платформы ещё не завершилось
и они не перешли на адрес внутри кластера. Лог `registry-controller` называет до пяти таких
объектов при каждом изменении их количества. Чтобы посмотреть последнюю такую строку, выполните:

```bash
d8 k -n d8-system logs -l app=registry-controller -c registry-controller --prefix --tail=-1 | grep 'still names the upstream' | tail -1
```

Получите значение `effectiveUpstream`:

```bash
d8 k get registryconfig registry -o jsonpath='{.status.effectiveUpstream}' | jq
```

Пока `effectiveUpstream` заполнен, кластер им пользуется. Когда он опустеет, кластер изолирован.

Если переход не завершается, найдите, что его держит:

- Кеш не полон (`safeToDropUpstream: false`, а у лидера нет `full`): дождитесь наполнения или
  проверьте `error` лидера в `.status.replicas`.
- `upstreamReferences` не опускается до нуля: завершите или исправьте обновление объектов,
  которые называет лог `registry-controller`.
- У лидера `full`, а `upstreamReferences` равно `0`: upstream удерживается, пока `syncer`,
  работающий на узле лидера, не прочитает своё хранилище и не отметит свой отчёт полем
  `syncerStartedAt`, обычно не позже чем через две минуты после запуска. Удержание не закончится,
  пока под хранилища на узле лидера не Ready или пока в нём работает `syncer`, выпущенный до
  появления этого поля (во время обновления модуля). Пока upstream удерживается, под хранилища
  лидера можно безопасно удалить: новый `syncer` прочитает своё хранилище и отметит отчёт, обычно
  не позже чем через две минуты.
  Посмотреть отчёт лидера и причину, которую называет контроллер:

  ```bash
  d8 k get registrystorage registry -o json | jq '.status as $s | $s.replicas[] | select(.node == $s.leader) | {node,full,error,syncerStartedAt}'
  d8 k -n d8-system logs -l app=registry-controller -c registry-controller --prefix --tail=-1 | grep 'the upstream is held' | tail -1
  ```

Чтобы остаться на upstream, верните тот же `primary.upstream` в ModuleConfig: кластер всё это
время им пользовался и продолжит пользоваться.

## Добавление ещё одного хранилища образов контейнеров

Хранилище образов контейнеров, которое не является источником образов компонентов Deckhouse Platform, объявляется отдельным ресурсом [RegistryUpstream](cr.html#registryupstream), а не ещё одним полем в ModuleConfig. Пример:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: RegistryUpstream
metadata:
  name: virtualization-images
spec:
  match: images.virtualization.example.com
  upstream:
    host: vendor.example.com
    path: /virtualization
    scheme: HTTPS
    auth:
      username: robot
      password: <PASSWORD>
```

После этого загрузки, обращающиеся к `images.virtualization.example.com`, маршрутизируются
агентом на каждом узле в `vendor.example.com/virtualization`, а учётные данные и удостоверяющий
центр держит кластер, а не каждая нагрузка по отдельности. На узлах для этого не
перенастраивается ничего.

После создания RegistryUpstream проверьте, что ресурс принят. Ресурс отклоняется в следующих случаях:

- Конфликт с основным хранилищем или с другим ресурсом, претендующим на то же имя. Ресурс отклоняется, а не объединяется.
- Ресурс содержит некорректное поле, например `ca`, не являющийся PEM-сертификатом.
- Хост из `upstream.host` не отвечает как хранилище образов контейнеров или не принимает учётные данные из `upstream.auth`. Результат проверки показывает условие `Verified`.
- Если при добавлении ресурса превышается любой из лимитов:
  - одновременное применение настроек не более 256 объектов RegistryUpstream;
  - суммарный размер полей `spec` ресурсов в формате JSON не должен превышать 256 КиБ.

Чтобы проверить, принят ли ресурс, используйте команду:

```bash
d8 k get registryupstreams -o wide
```

## Загрузка из ближайшего к узлам зеркала

Узлы, далёкие от control plane, могут загружать набор образов из ближайшего хранилища образов контейнеров
Сначала подготовьте хранилище: оно должно отдавать набор образов по дайджесту под одним
префиксом. Например:

- проект proxy-cache в Harbor, настроенный на `registry.deckhouse.io`: префикс `/<project>/deckhouse/<edition>`;
- проект, наполненный командой `d8 mirror push <bundle> harbor.example.com/<project>/<path>`: префикс
  `/<project>/<path>`.

Затем выберите узлы, которые будут обращаться к нему в первую очередь:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: RegistryMirror
metadata:
  name: gpu-eu
spec:
  nodeSelector:
    matchLabels:
      node.deckhouse.io/group: gpu-eu
  source:
    host: harbor.eu.example.com
    path: /d8-proxy/deckhouse/ee
    auth:
      username: robot
      password: <PASSWORD>
```

Теперь агент на каждом узле группы `gpu-eu` запрашивает содержимое по дайджесту сначала у
`harbor.eu.example.com`, а потом у кеша или upstream. Теги по-прежнему разрешают кеш или upstream, и
всё, недоступное в зеркале, загружается оттуда.

Для публичного проекта не указывайте `auth`. Агент обращается к зеркалу анонимно и, если хранилище
требует токен, получает анонимный токен.

Проверьте, что зеркало принято и для скольких узлов:

```bash
d8 k get registrymirrors -o wide
```

Объект отклоняется, если выбранный им узел уже обслуживает зеркало, созданное раньше (причина
`NodeConflict`; сузьте `nodeSelector` одного из них), или если поле в `spec` задано неверно
(`InvalidSpec`).

Сколько отдаёт зеркало, видно по метрике `d8_registry_agent_mirror_requests_total` каждого узла с
разбивкой по результату: `hit`, `miss`, `refused`, `unavailable` и `digest_mismatch`. Много промахов
(`miss`) означает, что в зеркале нет нужных образов, загружаемых узлами, `refused` означает неверные ключи
доступа.

## Загрузка из приватного хранилища образов контейнеров без его объявления

Чтобы загружать образы из хранилища, о котором модуль не знает, ничего объявлять не нужно. Когда модуль управляет путём загрузки образов, агент на узле — это то, к чему container runtime обращается за любым хранилищем образов, включая те, о которых у модуля нет информации. Ненастроенное хранилище образов контейнеров проксируется без изменений, вместе с теми учётными данными, которые уже были в запросе.

Поэтому обычный `imagePullSecret` работает точно так же, как в кластере, где этот модуль никогда не включался.

Для создания секрета с учётными данными приватного хранилища образов контейнеров выполните команду:

```bash
d8 k create secret docker-registry my-private-registry \
  --docker-server=private.example.com \
  --docker-username=robot \
  --docker-password=<PASSWORD>
```

Для использования этого секрета при загрузке образов укажите его в `imagePullSecrets` пода:

```yaml
apiVersion: v1
kind: Pod
metadata:
  name: example
spec:
  imagePullSecrets:
  - name: my-private-registry
  containers:
  - name: app
    image: private.example.com/team/app:v1
```

Создавать RegistryUpstream стоит только если вы хотите, чтобы учётные данные хранил кластер, а не каждая нагрузка по отдельности, или если хранилище образов контейнеров требует удостоверяющий центр, которого на узлах нет.

## Выключение управления

Чтобы модуль перестал управлять путём загрузки образов контейнеров, установите параметр [`mode`](configuration.html#parameters-mode) в `Unmanaged`:

```yaml
spec:
  settings:
    mode: Unmanaged
```

После этого кластер переходит на `primary.upstream`, с которым работал модуль, и с этого момента его указывает секрет `deckhouse-registry`. Но переходит он, только когда проверка модуля приняла этот upstream, а до тех пор образы по-прежнему отдаёт внутрикластерное хранилище (подробнее — в разделе [«Архитектура»](/modules/registry/#архитектура)). Когда на внутрикластерное хранилище больше ничего не ссылается, компоненты модуля удаляются, а написанная им конфигурация узлов отзывается.

Данные кеша на master-узлах намеренно сохраняются: при повторном включении кеш дополнится только недостающими образами из хранилища образов контейнеров, а не начнёт наполняться заново. Если кеш больше не понадобится, [освободите занимаемое им место](faq.html#как-удалить-с-узла-оставшиеся-данные-кеша).

## Примеры для реализации v1

Всё, что ниже, относится к кластеру, который всё ещё работает на реализации v1
(Deckhouse Platform до версии 1.77 включительно), настраиваемой через ModuleConfig `deckhouse`.
Процесс перехода описан в разделе
[«Как устроена миграция на модуль registry»](faq.html#как-устроена-миграция-на-модуль-registry).

### Переключение на режим `Unmanaged`

Для переключения уже работающего кластера на режим `Unmanaged` выполните следующие шаги:

{% alert level="danger" %}
Изменение хранилища образов контейнеров в `Unmanaged` режиме приведёт к перезапуску всех компонентов Deckhouse Platform.
{% endalert %}

1. Убедитесь, что модуль `registry` включен и работает. Для этого выполните следующую команду:

   ```bash
   d8 k get module registry -o wide
   ```

   Пример вывода:

   ```console
   NAME       WEIGHT ...  PHASE   ENABLED   DISABLED MESSAGE   READY
   registry   38     ...  Ready   True                         True
   ```

1. Проверьте, чтобы очередь Deckhouse была пустой и без ошибок:

   ```shell
   d8 system queue list
   ```

   Пример вывода:

   ```console
   Summary:
   - 'main' queue: empty.
   - 107 other queues (0 active, 107 empty): 0 tasks.
   - no tasks to handle.
   ```

1. Установите настройки режима `Unmanaged` в [ModuleConfig `deckhouse`](/modules/deckhouse/configuration.html#parameters-registry-unmanaged). Если используется хранилище образов контейнеров, отличное от `registry.deckhouse.ru`, ознакомьтесь с конфигурацией модуля [`deckhouse`](/modules/deckhouse/) для корректной настройки.

   Пример конфигурации:

   ```yaml
   apiVersion: deckhouse.io/v1alpha1
   kind: ModuleConfig
   metadata:
     name: deckhouse
   spec:
     version: 1
     enabled: true
     settings:
       registry:
         mode: Unmanaged
         unmanaged:
           imagesRepo: registry.deckhouse.ru/deckhouse/ee
           scheme: HTTPS
           license: <LICENSE_KEY> # Замените на ваш лицензионный ключ.
   ```

1. Проверьте статус переключения хранилища образов контейнеров в секрете `registry-state`, используя [инструкцию](faq.html#как-посмотреть-статус-переключения-режима-registry).

   Пример вывода:

   ```yaml
   conditions:
   # ...
     - lastTransitionTime: "..."
       message: ""
       reason: ""
       status: "True"
       type: Ready
   hash: ..
   mode: Unmanaged
   target_mode: Unmanaged
   ```

1. При необходимости переключения на старый метод управления хранилищем образов контейнеров, ознакомьтесь с [инструкцией](faq.html#как-мигрировать-обратно-с-модуля-registry).

{% alert level="warning" %}
Это устаревший (deprecated) формат управления хранилищем образов контейнеров.
{% endalert %}
