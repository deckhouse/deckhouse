---
title: Жизненный цикл и отладка
permalink: ru/architecture/marketplace/lifecycle.html
description: "Как Deckhouse Platform устанавливает, обновляет, согласует и удаляет Application: проверки при создании, требования, порядок хуков и операций Helm, удаление и осиротевшие ресурсы, восстановление ресурсов, отслеживание развёртывания, режим обслуживания и инструменты отладки."
lang: ru
search: application lifecycle, maintenance mode, NoResourceReconciliation, deckhouse-controller packages, orphanResources, orphan resources, жизненный цикл приложения, режим обслуживания, отладка приложения, удаление приложения, осиротевшие ресурсы
---

На этой странице описано, как Deckhouse Platform запускает [экземпляр приложения](../../glossary.html#application-instance) и какие инструменты помогают отлаживать [пакет](../../glossary.html#marketplace-package).

## Проверки при создании и изменении

Когда [Application](../../reference/api/cr.html#application) создаётся или изменяется, validating-вебхук Deckhouse Platform проверяет, что:

- имя Application не длиннее 24 символов;
- ApplicationPackage существует, а ApplicationPackageVersion для указанных репозитория, пакета и версии существует и метаданные для неё загружены;
- настройки соответствуют схеме настроек версии пакета (подробнее — [в разделе «Настройки приложения»](settings.html#когда-проверяются-настройки));
- кластер удовлетворяет [требованиям пакета](application-development.html#требования): версиям Kubernetes и Deckhouse Platform и зависимостям от модулей. В сообщении об отказе указываются невыполненное требование, требуемое значение и значение в кластере.

## Этапы установки

Deckhouse Platform обрабатывает каждый экземпляр приложения в отдельной очереди по шагам:

1. **Загрузка.** Deckhouse Platform загружает [bundle пакета](../../glossary.html#marketplace-package-bundle) указанной версии из репозитория.
2. **Чтение пакета.** Deckhouse Platform читает `package.yaml`, схемы и `images_digests.json` и находит [хуки](../../glossary.html#module-hook).
3. **Планирование.** Deckhouse Platform ждёт, пока не выполнятся требования пакета: бутстрап кластера завершён, версии Kubernetes и Deckhouse Platform соответствуют ограничениям, а модули из `requirements.modules` включены. Пока Deckhouse Platform ждёт модули, от которых зависит приложение, это отражается в поле [`status.summary`](../../reference/api/cr.html#application-v1alpha1-status-summary) ресурса Application.
4. **Конфигурация.** Deckhouse Platform проверяет и применяет настройки.
5. **Инициализация хуков.** Deckhouse Platform включает привязки `schedule` и мониторы Kubernetes хуков и выполняет `Synchronization` привязок Kubernetes. В первый раз после чтения пакета Deckhouse Platform также запускает хуки `onStartup`.
6. **Применение.** Deckhouse Platform запускает хуки `beforeHelm`, рендерит шаблоны и применяет их с помощью Nelm, а затем запускает хуки `afterHelm`. Если хуки `afterHelm` меняют values, Deckhouse Platform применяет шаблоны ещё раз.

Шаги 4–6 составляют [цикл согласования](../../glossary.html#application-reconciliation). На шаге применения Deckhouse Platform обновляет Helm-релиз только если это нужно: при первой установке, если последняя ревизия релиза не развёрнута, если отрендеренные манифесты изменились или если каких-то ресурсов нет в кластере.

Порядок привязок хуков и обработка ошибок хуков описаны в разделе [«Хуки»](hooks.html#привязки-и-порядок-выполнения).

## События и реакции

| Событие | Реакция Deckhouse Platform |
|---|---|
| Меняется поле [`spec.settings`](../../reference/api/cr.html#application-v1alpha1-spec-settings) или [`spec.maintenance`](../../reference/api/cr.html#application-v1alpha1-spec-maintenance) ресурса Application | Новый цикл согласования |
| Хук `schedule` или хук с привязкой Kubernetes меняет values | Новый цикл согласования |
| Меняется поле [`spec.packageVersion`](../../reference/api/cr.html#application-v1alpha1-spec-packageversion) ресурса Application | Deckhouse Platform останавливает хуки текущей версии, сохраняя её ресурсы, и проходит все шаги с новой версией. Шаблоны новой версии применяются как обновление того же Helm-релиза |
| Deckhouse Platform перезапускается | Deckhouse Platform заново читает пакет и проходит все шаги, включая хуки `onStartup` |
| Ресурс приложения удалён из кластера | Deckhouse Platform восстанавливает его (подробнее — [в подразделе «Восстановление ресурсов»](#восстановление-ресурсов)) |
| Требования пакета перестают выполняться, например, отключается модуль из `requirements.modules.mandatory` | Deckhouse Platform удаляет приложение, но сохраняет Application (подробнее — [в подразделе «Приостановка»](#приостановка)) |
| Application удаляется | Deckhouse Platform удаляет приложение и его [orphan-ресурсы](#orphan-ресурсы), после чего удаляется Application (подробнее — [в подразделе «Удаление»](#удаление)) |

## Приостановка

Deckhouse Platform проверяет требования пакета на постоянной основе, не только при создании Application. Если требования установленного приложения перестают выполняться, Deckhouse Platform действует следующим образом:

1. Запускает хуки `beforeDeleteHelm`.
2. Удаляет Helm-релиз, из-за чего удаляются ресурсы приложения.
3. Запускает хуки `afterDeleteHelm`.

Application остаётся в кластере в состоянии `Suspended`, а [orphan-ресурсы](#orphan-ресурсы) приложения не удаляются. Когда требования снова выполняются, Deckhouse Platform заново устанавливает приложение с теми же настройками.

{% alert level="warning" %}
Ресурсы удаляются вместе с Helm-релизом, включая PersistentVolumeClaim. Чтобы сохранить данные, добавьте к PersistentVolumeClaim аннотацию `helm.sh/resource-policy: keep` (подробнее — [в разделе «Аннотации Nelm»](nelm-annotations.html#2-сохранение-ресурса-при-uninstall-или-удалении-из-чарта)).
{% endalert %}

## Удаление

При удалении Application Deckhouse Platform действует следующим образом:

1. Запускает хуки `beforeDeleteHelm`.
2. Удаляет Helm-релиз и ждёт удаления его ресурсов.
3. Запускает хуки `afterDeleteHelm` и останавливает хуки: отключает привязки `schedule` и мониторы Kubernetes.
4. Удаляет [orphan-ресурсы](#orphan-ресурсы) приложения.
5. Удаляет Application.

Если шаг завершается с ошибкой, Deckhouse Platform повторяет его с увеличивающейся задержкой — от 15 секунд до 2 часов. Application остаётся в кластере, пока все шаги не выполнятся успешно.

### Orphan-ресурсы

Удаление Helm-релиза удаляет только объекты релиза. В неймспейсе остаются:

- объекты, которые рабочие нагрузки или хуки приложения создают во время работы;
- объекты шаблонов, которые Nelm не удаляет при удалении релиза, если они ещё есть в кластере (подробнее — [в разделе «Аннотации Nelm»](nelm-annotations.html#аннотации-жизненного-цикла)):
  - Helm-хуки, то есть объекты с аннотацией `helm.sh/hook`;
  - объекты с аннотацией `werf.io/ownership: anyone`, например, Job, который развёртывается только при установке;
  - объекты с аннотацией `helm.sh/resource-policy: keep` и объекты, у которых аннотация `werf.io/resource-policy` содержит `keep` или `skip-delete`.

Чтобы Deckhouse Platform удалял такие объекты вместе с Application, перечислите их типы в поле `orphanResources` values: задайте список как значение по умолчанию этого поля в `openapi/values.yaml`. Например:

```yaml
x-extend:
  schema: settings.yaml
type: object
properties:
  orphanResources:
    type: array
    default:
      - kind: Job
        version: batch/v1
      - kind: ConfigMap
        version: v1
    items:
      type: object
      required: [kind, version]
      properties:
        kind:
          type: string
        version:
          type: string
```

Каждый элемент списка содержит следующие поля:

- `kind` — тип объектов, например, `Job`.
- `version` — версия API в формате `<GROUP>/<VERSION>`, например, `batch/v1`, или только `<VERSION>`, например, `v1`. Версии без группы соответствует тип во всех группах API, которые обслуживают его в этой версии, поэтому элементу с `kind: Job` и `version: v1` соответствуют и объекты Job из `batch/v1`. Чтобы тип выбирался только из одной группы, укажите группу.

Объявляйте поле в `openapi/values.yaml`, а не в `openapi/settings.yaml`, чтобы пользователи не могли изменить список в `spec.settings`. Deckhouse Platform читает список из values текущей версии [пакета](../../glossary.html#marketplace-package) в момент удаления Application. Если предыдущие версии пакета создавали объекты других типов, оставьте эти типы в списке.

Deckhouse Platform удаляет объекты перечисленных типов, которые находятся в неймспейсе Application и имеют лейбл `packages.deckhouse.io/instance: <INSTANCE_NAME>`. Имена объектов не важны. Deckhouse Platform добавляет этот лейбл ко всем объектам, отрендеренным из шаблонов, включая Helm-хуки (подробнее — [в разделе «Шаблоны»](templates.html#лейблы-и-защита-объектов)). Объекты, созданные рабочими нагрузками и [хуками](../../glossary.html#module-hook), не получают лейбл автоматически, поэтому задавайте её сами. Например, хук задаёт в лейбле имя экземпляра:

```go
input.PatchCollector.CreateOrUpdate(&corev1.ConfigMap{
    TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "ConfigMap"},
    ObjectMeta: metav1.ObjectMeta{
        Name:   "state",
        Labels: map[string]string{"packages.deckhouse.io/instance": input.Instance.Name()},
    },
    Data: map[string]string{"instance": input.Instance.Name()},
})
```

Рабочая нагрузка может получить имя экземпляра из шаблонов (`.Application.Instance.Name`), например, через переменную окружения.

Deckhouse Platform удаляет объекты после удаления Helm-релиза и остановки хуков, чтобы приложение не могло создать их заново. Зависимые объекты удаляются в фоне: например, поды удалённого Job удаляет сборщик мусора Kubernetes, поэтому их тип перечислять не нужно. Deckhouse Platform не ждёт, пока объекты исчезнут: объект, у которого есть финализаторы, остаётся в кластере, пока финализаторы не будут сняты, даже после удаления Application.

Deckhouse Platform не удаляет:

- Объекты с аннотацией `helm.sh/resource-policy: keep`, даже если задана аннотация `werf.io/resource-policy`. Другие аннотации объект не защищают: Deckhouse Platform удаляет объекты, у которых аннотация `werf.io/resource-policy` содержит `keep` или `skip-delete`, и объекты с аннотацией `werf.io/ownership: anyone`, например, Job из сценария [«Ресурс, рендерящийся только при первой установке»](nelm-annotations.html#ресурс-рендерящийся-только-при-первой-установке).
- Объекты, которые уже удаляются.
- Объекты типов уровня кластера и типов, которые кластер не обслуживает, например, кастомных ресурсов, определение которых (CRD) не установлено. Deckhouse Platform пропускает такие типы и пишет предупреждение в свой лог.

Deckhouse Platform удаляет [orphan-ресурсы](../../glossary.html#application-orphan-resources) только при удалении Application. При [приостановке](#приостановка) приложения и при изменении версии пакета объекты остаются, потому что приложение может снова их использовать. Если пакет приложения не загружен в момент удаления Application, например, потому что Deckhouse Platform не удалось загрузить [bundle пакета](../../glossary.html#marketplace-package-bundle), Deckhouse Platform удаляет Helm-релиз, но не удаляет orphan-ресурсы.

Если Deckhouse Platform не удаётся получить список объектов или удалить их, например, когда API-сервер недоступен, Deckhouse Platform удаляет остальные объекты и повторяет шаг. Если значение `orphanResources` не является списком типов, Deckhouse Platform пишет ошибку в свой лог и удаляет Application, не удаляя orphan-ресурсы.

Deckhouse Platform записывает в свой лог каждый удалённый объект, каждый объект с аннотацией `helm.sh/resource-policy: keep` и каждый пропущенный тип: ищите в [логе](#логи) строку `orphan`. Пока Deckhouse Platform повторяет шаг, в очереди приложения находится задача `Purge` с ошибкой (подробнее — [в подразделе «Состояние в Deckhouse Platform»](#состояние-в-deckhouse-platform)).

## Восстановление ресурсов

Deckhouse Platform запоминает ресурсы, отрендеренные из шаблонов, и каждые 4–5 минут проверяет, что все они есть в кластере. Если какого-то ресурса нет, Deckhouse Platform запускает [цикл согласования](../../glossary.html#application-reconciliation), и ресурс создаётся заново.

Deckhouse Platform проверяет только наличие ресурсов, но не их содержимое. Проверка приостанавливается, пока работают хуки, и отключена в [режиме обслуживания](#режим-обслуживания).

## Отслеживание развёртывания

Когда Deckhouse Platform применяет шаблоны, Nelm ждёт, пока ресурсы перейдут в состояние `Ready`. Ожиданием управляют [аннотации отслеживания](nelm-annotations.html#аннотации-отслеживания). Логи подов не собираются, поэтому [аннотации логов](nelm-annotations.html#аннотации-логов) не действуют.

Ход текущего применения публикуется [в поле `status.tracking`](../../reference/api/cr.html#application-v1alpha1-status-tracking) ресурса Application: список операций Nelm с их состояниями и зависимостями.

Одно применение ограничено 30 минутами. Если лимит превышен, Deckhouse Platform отменяет применение, а в сообщении условия указываются до пяти ресурсов, готовности которых ждал Deckhouse Platform, например:

```text
install nelm release 'my-namespace.myapp': apply timed out after 30m0s, waiting for Job/d8a-myapp-migrate
```

Работает ли приложение после применения, определяется по его Deployment и StatefulSet (подробнее — [в подразделе «Состояние рабочих нагрузок»](templates.html#состояние-рабочих-нагрузок)).

## Режим обслуживания

Чтобы отладить или вручную поменять настройки в установленном приложении, переведите его в [режим обслуживания](../../glossary.html#no-resource-reconciliation):

```yaml
spec:
  maintenance: NoResourceReconciliation
```

В режиме обслуживания:

- Deckhouse Platform перестаёт применять шаблоны: изменения настроек и values не отражаются на ресурсах. Хуки продолжают работать.
- Удалённые ресурсы не восстанавливаются.
- Deckhouse Platform добавляет к ресурсам, отрендеренным из шаблонов, лейбл `maintenance.deckhouse.io/no-resource-reconciliation`, и [admission-политики](../../glossary.html#admission-policy) перестают их защищать, поэтому ресурсы можно менять вручную. Чтобы добавить лейбл, Deckhouse Platform один раз применяет шаблоны при включении режима.
- Срабатывает [алерт `ApplicationIsInMaintenanceMode`](../../reference/alerts.html#deckhouse-applicationisinmaintenancemode).

Чтобы вернуть приложение к обычной работе, удалите поле `spec.maintenance`. Deckhouse Platform применит шаблоны, что восстановит управляемое состояние ресурсов и удалит лейбл.

## Отладка

### Статус Application

При разработке [пакета](../../glossary.html#marketplace-package) полезны следующие [поля статуса ресурса Application](../../reference/api/cr.html#application-v1alpha1-status):

| Поле | Описание |
|---|---|
| `status.summary` | Общее состояние приложения, причина и подсказка о том, что делать |
| `status.conditions` | Подробные условия (подробнее — [в разделе «Установка и управление приложениями»](../../user/marketplace/applications.html#условия)) |
| `status.currentVersion.version` | Установленная версия пакета |
| `status.lastAppliedConfiguration` | Итоговые настройки последнего успешного применения |
| `status.urls` | [Адреса приложения](templates.html#адреса-приложения) |
| `status.tracking` | Отчёт Nelm о ходе текущего или последнего применения |

Пример:

```bash
d8 k -n <NAMESPACE> get applications <INSTANCE_NAME> -o jsonpath='{.status.summary}'
```

### Состояние в Deckhouse Platform

Команда `deckhouse-controller packages` показывает состояние приложения в Deckhouse Platform. Имя пакета указывается в формате `<NAMESPACE>.<INSTANCE_NAME>`. Выполняйте команду в контейнере `deckhouse` пода Deckhouse Platform, являющегося лидером.

{% alert level="warning" %}
Вывод содержит values и учётные данные для доступа к хранилищу образов. Доступ к нему должен быть только у администраторов кластера.
{% endalert %}

- Чтобы отрендерить шаблоны с текущими values, выполните следующую команду:

  ```bash
  d8 k -n d8-system exec svc/deckhouse-leader -c deckhouse -- deckhouse-controller packages render <NAMESPACE>.<INSTANCE_NAME>
  ```

- Чтобы показать загруженный пакет (путь, описание, дайджесты образов, репозиторий, values, [хуки](../../glossary.html#module-hook) и внутренние условия), выполните следующую команду:

  ```bash
  d8 k -n d8-system exec svc/deckhouse-leader -c deckhouse -- deckhouse-controller packages dump --name <NAMESPACE>.<INSTANCE_NAME>
  ```

- Чтобы показать снимки привязок Kubernetes хуков, выполните следующую команду:

  ```bash
  d8 k -n d8-system exec svc/deckhouse-leader -c deckhouse -- deckhouse-controller packages snapshots <NAMESPACE>.<INSTANCE_NAME>
  ```

- Чтобы показать очереди задач приложения, выполните следующую команду:

  ```bash
  d8 k -n d8-system exec svc/deckhouse-leader -c deckhouse -- deckhouse-controller packages queue dump --name <NAMESPACE>.<INSTANCE_NAME>
  ```

- Чтобы показать состояние приложения в планировщике (например, какое требование не выполнено), выполните следующую команду:

  ```bash
  d8 k -n d8-system exec svc/deckhouse-leader -c deckhouse -- deckhouse-controller packages scheduler dump --name <NAMESPACE>.<INSTANCE_NAME>
  ```

### Логи

Deckhouse Platform записывает события обработки приложения, включая вывод хуков, в свой лог:

```bash
d8 k -n d8-system logs svc/deckhouse-leader -c deckhouse | grep '<NAMESPACE>.<INSTANCE_NAME>'
```
