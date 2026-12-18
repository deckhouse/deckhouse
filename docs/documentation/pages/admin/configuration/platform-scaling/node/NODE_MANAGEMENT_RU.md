---
title: "Основы управления узлами в Deckhouse"
permalink: ru/admin/configuration/platform-scaling/node/node-management.html
lang: ru
---

Deckhouse Platform поддерживает полный цикл управления узлами:

- Автоматическое масштабирование количества узлов в зависимости от нагрузки;
- Обновление узлов и поддержание их в актуальном состоянии;
- Централизованное управление конфигурацией групп узлов через CRD NodeGroup;
- Использование различных типов узлов: постоянные, временные, облачные или bare-metal.

{% alert level="info" %}
Deckhouse Platform может работать как с bare-metal, так и с [облачными кластерами](../../../../glossary.html#cloud-cluster), обеспечивая гибкость и расширяемость.
{% endalert %}

[Группы узлов](../../../../glossary.html#node-group) позволяют логически сегментировать инфраструктуру кластера. В Deckhouse Platform часто используются следующие типы [NodeGroup](/modules/node-manager/cr.html#nodegroup) по назначению:

- `master` — управляющие узлы (control plane);
- `front` — узлы для маршрутизации HTTP(S)-трафика;
- `monitoring` — узлы для размещения компонентов мониторинга;
- `worker` — узлы для пользовательских приложений;
- `system` — выделенные узлы для [системных компонентов](../../../../glossary.html#system-component).

В каждой группе можно централизованно задавать настройки узлов, включая версию Kubernetes, ресурсы, taint'ы, лейблы, параметры kubelet и прочее.

{% alert level="info" %}
Управление узлами доступно только для [кластеров, полностью управляемых Deckhouse Platform](../../../../glossary.html#dp-managed-cluster). Для Managed Kubernetes-кластеров такая возможность не поддерживается.
{% endalert %}

## Автоматическое развёртывание и обновление

В Deckhouse Platform реализован автоматизированный механизм управления жизненным циклом узлов на основе объектов [NodeGroup](/modules/node-manager/cr.html#nodegroup). Deckhouse Platform обеспечивает как начальное развёртывание узлов, так и их обновление при изменении конфигурации, поддерживая как облачные, так и bare-metal кластеры (при наличии интеграции с модулем `node-manager`).

Как это работает:

1. NodeGroup — основной объект управления группами узлов. Он определяет тип узлов, их количество, шаблоны ресурсов и ключевые параметры (например, настройки kubelet, taint'ов и др.).
1. При создании или изменении NodeGroup, модуль `node-manager` автоматически приводит состояние узлов в соответствие с заданной конфигурацией.
1. Обновление происходит без вмешательства пользователя — устаревшие узлы удаляются, новые создаются автоматически.

Рассмотрим автоматическое обновление на примере обновления версии kubelet.

1. Пользователь изменяет параметры в секции `kubelet` объекта NodeGroup.
1. Deckhouse Platform определяет, что текущие узлы не соответствуют новой конфигурации.
1. Последовательно создаются новые узлы с обновлёнными настройками.
1. Старые узлы постепенно удаляются из кластера.

   ```yaml
   apiVersion: deckhouse.io/v1
   kind: NodeGroup
   metadata:
     name: worker-cloud
   spec:
     nodeType: CloudEphemeral
     cloudInstances:
       classReference:
         kind: AnotherCloudInstanceClass
         name: my-class
   ```

## Базовая настройка узлов и операционной системы

При создании и подключении узлов Deckhouse Platform автоматически выполняет ряд действий, необходимых для корректной работы кластера:

- установка и настройка поддерживаемой операционной системы;
- отключение автоматических обновлений пакетов;
- настройка журналирования и системных параметров;
- установка необходимых пакетов и утилит;
- настройка компонента `kubernetes-api-proxy` для балансировки трафика от `kubelet` к API-серверам;
- установка и конфигурация компонентов container runtime (`containerd`) и `kubelet`;
- включение узла в состав кластера Kubernetes.

Эти операции выполняются автоматически при использовании `bootstrap.sh` или при подключении узлов через ресурсы [StaticInstance](/modules/node-manager/cr.html#staticinstance) и [SSHCredentials](/modules/node-manager/cr.html#sshcredentials).

### Обновления, требующие прерывания работы узла

Некоторые обновления, например, обновление версии `containerd` или обновление kubelet на несколько версий вперед,
требуют прерывания работы узла и могут привести к кратковременному простою системных компонентов (*[disruptive-обновления](../../../../glossary.html#disruptive-update)*).
Режим применения таких обновлений настраивается с помощью [параметра `disruptions.approvalMode`](/modules/node-manager/cr.html#nodegroup-v1-spec-disruptions-approvalmode):

- `Manual` — режим ручного подтверждения disruptive-обновлений.
  При появлении доступного disruptive-обновления отображается [алерт `NodeRequiresDisruptionApprovalForUpdate`](../../../../reference/alerts.html#node-manager-noderequiresdisruptionapprovalforupdate).
  
  Чтобы подтвердить disruptive-обновление,
  установите аннотацию `update.node.deckhouse.io/disruption-approved=` на каждый узел в группе, следуя примеру:

  ```shell
  d8 k annotate node <NODE-NAME> update.node.deckhouse.io/disruption-approved=
  ```

  > **Важно**. В этом режиме не выполняется автоматический drain узла.
  > При необходимости выполните drain вручную перед установкой аннотации.
  >
  > Чтобы избежать проблем при выполнении drain,
  > всегда устанавливайте режим `Manual` для группы [master-узлов](../../../../glossary.html#master-node).

- `Automatic` — режим автоматического разрешения disruptive-обновлений.
  
  В этом режиме по умолчанию выполняется автоматический drain узла перед применением обновления.
  Поведение можно изменить с помощью [параметра `disruptions.automatic.drainBeforeApproval`](/modules/node-manager/cr.html#nodegroup-v1-spec-disruptions-automatic-drainbeforeapproval) в настройках узла.

- `RollingUpdate` — режим, при котором будет создан новый узел с обновлёнными настройками, а старый будет удалён.
  Применим только к облачным узлам.

  В этом режиме на время обновления в кластере создаётся дополнительный узел.
  Это может быть удобно, если в кластере нет ресурсов для временного размещения нагрузки с обновляемого узла.

## Узлы Deckhouse Engine

Узлы Deckhouse Engine объединяются в группы так же, как остальные узлы кластера. Признаком группы таких узлов является
параметр [`spec.systemType: DeckhouseEngine`](/modules/node-manager/cr.html#nodegroup-v1-spec-systemtype)
ресурса NodeGroup. Группы с `systemType: GenericOS` или без этого параметра состоят из
узлов, которые настраивает [bashible](../../../../architecture/cluster-and-infrastructure/node-management/bashible.html).

Архитектура узла описана [в разделе архитектуры платформы](../../../../architecture/cluster-and-infrastructure/node-management/deckhouse-engine.html), а установка платформы на такие узлы — [в руководстве по Deckhouse Engine](../../../../installing/deckhouse-engine.html).

### Диагностика без входа на узел

На узел Deckhouse Engine нельзя войти по SSH. Состояние узла можно отследить:

- в статусе ресурса NodeConfig — условия по каждой подсистеме (монтирование дисков, containerd,
  kubelet, образ и другие) и фаза узла;
- на консоли машины — экран `nodelet` с информацией о состоянии узла,
  адресе портала обслуживания и сетевых интерфейсов, а также полный журнал на последовательной
  консоли;
- в журналах и файлах узла через отладочный под — с помощью команды `d8 k debug node/<NODE_NAME> -it --image=<IMAGE>`.

Если узел потерял связь с кластером, для диагностики и восстановления можно воспользоваться порталом обслуживания по адресу
`https://<NODE_ADDRESS>:50000`. Вход — по одноразовому токену [из поля `status.maintenanceToken`](/modules/node-manager/cr.html#nodeconfig-v1alpha1-status-maintenancetoken)
ресурса NodeConfig (нужно право доступа к `nodeconfigs/sensitive`). Изменять что-либо через портал
можно, только если узел больше минуты не получает ответа от API кластера: например, временно
поправить сеть или загрузить исправленный NodeConfig.

### Ограничения

Учитывайте следующие ограничения при настройке узлов:

- узел Deckhouse Engine нельзя настроить ресурсом NodeGroupConfiguration — все настройки задаются через NodeConfig;
- параметр `systemType: DeckhouseEngine` нельзя снять с группы или заменить на `GenericOS`. Группа
  может стать `DeckhouseEngine`, только пока в ней нет узлов, настроенных [bashible](../../../../glossary.html#bashible).

## Пример системной NodeGroup

[Системные узлы](../../../../glossary.html#system-node) — это узлы, предназначенные для запуска [системных компонентов](../../../../glossary.html#system-component). Обычно они выделяются с помощью лейблов и taint'ов, чтобы туда не попадали пользовательские поды. Системные узлы могут быть как статическими, так и облачными.

Пример:

```yaml
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: system
spec:
  nodeTemplate:
    labels:
      node-role.deckhouse.io/system: ""
    taints:
      - effect: NoExecute
        key: dedicated.deckhouse.io
        value: system
  nodeType: Static
```

## Примеры описания NodeGroupConfiguration

### Установка плагина cert-manager для kubectl на master-узлах

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: NodeGroupConfiguration
metadata:
  name: add-cert-manager-plugin.sh
spec:
  weight: 100
  bundles:
  - "*"
  nodeGroups:
  - "master"
  content: |
    if [ -x /usr/local/bin/kubectl-cert_manager ]; then
      exit 0
    fi
    curl -L https://github.com/cert-manager/cert-manager/releases/download/v1.7.1/kubectl-cert_manager-linux-amd64.tar.gz -o - | tar -zxvf - kubectl-cert_manager
    mv kubectl-cert_manager /usr/local/bin
```

## Конфигурация werf для игнорирования состояния Ready у группы узлов

[Werf](https://ru.werf.io) проверяет состояние `Ready` у ресурсов и в случае его наличия дожидается, пока значение станет `True`.

Создание (обновление) ресурса NodeGroup в кластере может занять значительное время (до готовности всех узлов). При использовании werf (например, в CI/CD) это может привести к превышению таймаута сборки.

Чтобы werf игнорировал состояние NodeGroup, добавьте к ресурсу [NodeGroup](/modules/node-manager/cr.html#nodegroup) следующие аннотации:

```yaml
metadata:
  annotations:
    werf.io/fail-mode: IgnoreAndContinueDeployProcess
    werf.io/track-termination-mode: NonBlocking
```

## Настройки для групп с узлами Static и CloudStatic

[Группы узлов](../../../../glossary.html#node-group) с типами Static и [CloudStatic](../../../../glossary.html#cloud-static-node) предназначены для управления вручную созданными узлами — как физическими (bare-metal), так и виртуальными (в облаке, но без участия автоматических контроллеров Deckhouse Platform). Эти узлы подключаются вручную или через [StaticInstance](/modules/node-manager/cr.html#staticinstance) и не поддерживают автоматическое обновление и масштабирование.

Особенности конфигурации:

- Все действия по обновлению (обновление kubelet, перезапуск, замена узлов) выполняются вручную или через внешние автоматизации вне Deckhouse Platform.

- Рекомендуется явно указывать желаемую версию kubelet, чтобы обеспечить единообразие между узлами, особенно если они подключаются с разными версиями вручную:
  
  ```yaml
  nodeTemplate:
     kubelet:
       version: "1.28"
  ```

- Подключение узлов к кластеру может выполняться вручную или автоматически, в зависимости от конфигурации:
  - **Вручную** — пользователь скачивает [bootstrap-скрипт](../../../../glossary.html#bootstrap-script), настраивает сервер, запускает скрипт вручную.
  - **Автоматически ([CAPS](../../../../glossary.html#caps))** — при использовании [StaticInstance](/modules/node-manager/cr.html#staticinstance) и [SSHCredentials](/modules/node-manager/cr.html#sshcredentials), Deckhouse Platform автоматически подключает и настраивает узлы.
  - **Смешанный подход** — вручную добавленный узел можно передать под управление CAPS, используя аннотацию `static.node.deckhouse.io/skip-bootstrap-phase: ""`.

Если включён Cluster API Provider Static (CAPS), в NodeGroup можно использовать секцию `staticInstances`. Это позволяет Deckhouse Platform автоматически подключать, настраивать и, при необходимости, отключать [статические узлы](../../../../glossary.html#static-node) на основе ресурсов StaticInstance и SSHCredentials.

> В [NodeGroup](/modules/node-manager/cr.html#nodegroup) с типами Static и CloudStatic можно явно указать количество узлов в параметре `spec.staticInstances.count`. Это позволяет задать ожидаемое количество узлов — Deckhouse Platform использует это значение для контроля состояния и автоматизации.

## Запуск Deckhouse Platform на произвольном узле

Для запуска Deckhouse Platform на произвольном узле установите у модуля `deckhouse` соответствующий [параметр](/modules/deckhouse/configuration.html) `nodeSelector` и не задавайте `tolerations`. Необходимые значения `tolerations` в этом случае будут проставлены автоматически.

{% alert level="warning" %}
Используйте для запуска Deckhouse Platform только узлы с типом **CloudStatic** или **Static**. Также избегайте использования для запуска Deckhouse Platform группы узлов (`NodeGroup`), содержащей только один узел.
{% endalert %}

Пример конфигурации модуля:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: deckhouse
spec:
  version: 1
  settings:
    nodeSelector:
      node-role.deckhouse.io/deckhouse: ""
```
