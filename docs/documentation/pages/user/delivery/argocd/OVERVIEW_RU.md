---
title: "Доставка приложений с помощью Argo CD"
permalink: ru/user/delivery/argocd/
description: "Доставка приложений с помощью Argo CD в Deckhouse Platform."
lang: ru
search: argocd, доставка приложений
relatedLinks:
  - title: "Официальный сайт Argo CD"
    url: "https://argo-cd.readthedocs.io"
  - title: "Официальный сайт Argo CD Operator"
    url: "https://argocd-operator.readthedocs.io"
---

В этом разделе описано, как организовать доставку приложений с помощью Argo CD в Deckhouse Platform.

Argo CD позволяет описывать приложения декларативно и синхронизировать их состояние с содержимым Git-репозитория.
Пользователь задаёт источник манифестов, целевой кластер, неймспейс и параметры синхронизации,
после чего Argo CD развёртывает приложение и поддерживает его в целевом состоянии.

В Deckhouse Platform экземпляры Argo CD разворачиваются с помощью модуля [operator-argo](/modules/operator-argo/).
Работа с Argo CD обычно включает:

- создание или использование существующего объекта [AppProject](/modules/operator-argo/cr.html#appproject);
- подготовку целевого неймспейса для приложения;
- создание приложения через веб-интерфейс Argo CD;
- создание приложения с помощью CLI-утилиты `argocd`;
- создание объекта [Application](/modules/operator-argo/cr.html#application), описывающего источник приложения и правила синхронизации.

{% alert level="info" %}
Вы можете скачать CLI-утилиту `argocd` в разделе «Documentation» веб-интерфейса Argo CD. Инструкцию по работе с CLI-утилитой можно получить, выполнив `argocd --help`.
{% endalert %}

## Предварительные условия

Перед началом работы должны быть выполнены следующие условия:

- администратор кластера включил модуль [operator-argo](/modules/operator-argo/);
- администратор развернул хотя бы один экземпляр Argo CD;
- у пользователя есть доступ к нужному экземпляру Argo CD и целевым неймспейсам.

Если экземпляр Argo CD ещё не развёрнут, обратитесь к администратору или воспользуйтесь инструкцией из раздела [«Запуск Argo CD»](/products/kubernetes-platform/documentation/v1/admin/configuration/delivery/argocd/setup/).

## Проекты AppProject

[AppProject](/modules/operator-argo/cr.html#appproject) — это кастомный ресурс Argo CD, который задаёт логические границы [проекта](../../../glossary.html#project). С его помощью можно определить:

- какие Git-репозитории разрешено использовать как источник приложений;
- в какие кластеры и неймспейсы разрешено развёртывать приложения;
- какие кластерные и namespaced-ресурсы разрешено использовать;
- какие роли и политики доступа действуют внутри проекта.

Каждый объект [Application](/modules/operator-argo/cr.html#application) должен ссылаться на проект через параметр [`spec.project`](/modules/operator-argo/cr.html#application-v1alpha1-spec-project).

По умолчанию в Argo CD существует проект `default`. Его можно использовать для первых экспериментов и простых сценариев.
Для production-окружений рекомендуется создать отдельные объекты AppProject, чтобы ограничить доступ к репозиториям, кластерам и неймспейсам.

{% alert level="warning" %}
По умолчанию создавать объекты AppProject могут только администратор кластера (пользователь с ролью `SuperAdmin`) и администратор экземпляра Argo CD.
{% endalert %}

Манифест объекта AppProject `default` приведён ниже:

```yaml
apiVersion: argoproj.io/v1alpha1
kind: AppProject
metadata:
  name: default
  namespace: argocd
spec:
  clusterResourceWhitelist:
  - group: '*'
    kind: '*'
  destinations:
  - namespace: '*'
    server: '*'
  sourceRepos:
  - '*'
```

## Подготовка неймспейса

Перед развёртыванием приложения убедитесь, что у целевого неймспейса есть лейбл `argocd.argoproj.io/managed-by`, указывающий, какой экземпляр Argo CD управляет ресурсами в этом неймспейсе. Если лейбл отсутствует, обратитесь к администратору для его настройки.

Пример:

```console
d8 k get ns demo --show-labels
NAME   STATUS   AGE     LABELS
demo   Active   5d18h   argocd.argoproj.io/managed-by=argocd,kubernetes.io/metadata.name=demo
```

В этом примере неймспейс `demo` будет управляться экземпляром Argo CD, развёрнутым в неймспейсе `argocd`.

## Развёртывание приложения

Приложение в Argo CD можно создать несколькими способами:

- интерактивно — через веб-интерфейс Argo CD;
- с помощью CLI-утилиты `argocd`;
- декларативно — с помощью объекта [Application](/modules/operator-argo/cr.html#application).

### Создание приложения через веб-интерфейс Argo CD

Приложение можно создать через веб-интерфейс Argo CD. Для этого:

1. Откройте веб-интерфейс нужного экземпляра Argo CD.
1. Перейдите в раздел «Applications».
1. Нажмите «New App».
1. Укажите имя приложения, [проект](../../../glossary.html#project), репозиторий, ревизию, путь к манифестам или чарту, а также целевой кластер и неймспейс.
1. При необходимости настройте автоматическую синхронизацию и дополнительные параметры.
1. Нажмите «Create».

Поля формы в веб-интерфейсе соответствуют основным параметрам объекта Application: проекту, источнику приложения, целевому кластеру, неймспейсу и политике синхронизации.

### Создание приложения с помощью CLI-утилиты argocd

CLI-утилита `argocd` позволяет создавать и сопровождать приложения из командной строки. Бинарный файл `argocd` можно загрузить из раздела «Documentation» веб-интерфейса Argo CD.

Перед созданием приложения аутентифицируйтесь с помощью команды:

```bash
argocd login <ARGOCD_DOMAIN>:443
```

{% alert level="info" %}
При использовании аутентификации через SSO добавьте к команде логина флаг `--sso`.
{% endalert %}

Пример создания приложения:

```bash
argocd app create guestbook \
  --repo https://github.com/argoproj/argocd-example-apps.git \
  --path guestbook \
  --dest-namespace demo \
  --dest-server https://kubernetes.default.svc \
  --directory-recurse \
  --sync-policy automated \
  --self-heal \
  --auto-prune
```

В команде указываются источник приложения, целевой кластер, неймспейс и политика синхронизации.

Чтобы просмотреть статус развёрнутого приложения, используйте команду `argocd app get <APP_NAME>`, например:

```console
argocd app get guestbook
Name:               argocd/guestbook
Project:            default
Server:             https://kubernetes.default.svc
Namespace:          demo
URL:                https://argocd.192.168.0.235.sslip.io/applications/guestbook
Source:
- Repo:             https://github.com/argoproj/argocd-example-apps.git
  Target:
  Path:             guestbook
SyncWindow:         Sync Allowed
Sync Policy:        Automated (Prune)
Sync Status:        Synced to  (8088f4c)
Health Status:      Healthy

GROUP  KIND        NAMESPACE  NAME          STATUS  HEALTH   HOOK  MESSAGE
apps   Deployment  demo       guestbook-ui  Synced  Healthy        deployment.apps/guestbook-ui unchanged
       Service     demo       guestbook-ui  Synced  Healthy
```

### Создание приложения с помощью объекта Application

{% alert level="warning" %}
Перед созданием объекта [Application](/modules/operator-argo/cr.html#application) убедитесь, что у вас есть необходимые права в неймспейсе, в котором запущен экземпляр Argo CD (в примерах ниже — `argocd`). По умолчанию создавать объекты Application может только администратор кластера (пользователь с ролью `SuperAdmin`).
{% endalert %}

Для описания приложения используется объект [Application](/modules/operator-argo/cr.html#application). В нём указываются:

- проект Argo CD ([`spec.project`](/modules/operator-argo/cr.html#application-v1alpha1-spec-project));
- источник манифестов или чарта ([`spec.source`](/modules/operator-argo/cr.html#application-v1alpha1-spec-source));
- целевой кластер и неймспейс ([`spec.destination`](/modules/operator-argo/cr.html#application-v1alpha1-spec-destination));
- политика синхронизации ([`spec.syncPolicy`](/modules/operator-argo/cr.html#application-v1alpha1-spec-syncpolicy)).

Пример объекта Application:

```yaml
apiVersion: argoproj.io/v1alpha1
kind: Application
metadata:
  name: demo
  namespace: argocd
spec:
  destination:
    namespace: demo
    server: https://kubernetes.default.svc
  project: default
  source:
    path: helm-guestbook
    repoURL: https://github.com/argoproj/argocd-example-apps
    targetRevision: HEAD
  syncPolicy:
    # Включить автоматическую синхронизацию.
    automated:
      # Удалять устаревшие ресурсы.
      prune: true
      # Включить самовосстановление в случае сторонних изменений.
      selfHeal: true
```

После создания объекта Application Argo CD начнёт отслеживать состояние приложения и синхронизировать его с содержимым репозитория.
В результате в неймспейсе `demo` должны появиться ресурсы, относящиеся к приложению `demo`:

```console
d8 k -n demo get deployment,svc,pod
NAME                                  READY   UP-TO-DATE   AVAILABLE   AGE
deployment.apps/demo-helm-guestbook   1/1     1            1           15s

NAME                          TYPE        CLUSTER-IP      EXTERNAL-IP   PORT(S)   AGE
service/demo-helm-guestbook   ClusterIP   10.222.177.84   <none>        80/TCP    15s

NAME                                       READY   STATUS    RESTARTS   AGE
pod/demo-helm-guestbook-66d5d69ccd-xfkb7   1/1     Running   0          15s
```
