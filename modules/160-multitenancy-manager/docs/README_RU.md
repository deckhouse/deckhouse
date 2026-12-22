---
title: "Модуль multitenancy-manager"
search: multitenancy
description: Создание изолированных проектов для команд разработки по шаблонам проектов.
---

Модуль позволяет создавать проекты в кластере Kubernetes. **Проект** — это изолированное окружение, в котором можно развернуть приложения.

## Основные возможности

- Создание проектов по шаблонам проектов. Шаблон задаёт профиль безопасности подов, сетевую изоляцию, сбор логов, размещение на узлах и другие политики неймспейсов проекта.
- Несколько неймспейсов в одном проекте. Настройки шаблона и выданный проекту доступ распространяются на все из них.
- Доступ ко всему проекту через `.spec.administrators`, ProjectRoleBinding и ClusterProjectRoleBinding.
- Квота ресурсов для каждого проекта.
- Проект для каждого неймспейса: неймспейс, созданный напрямую, автоматически становится проектом.
- Управление тем, какие cluster-wide-ресурсы, например StorageClass или ClusterIssuer, могут использовать проекты.

{% alert level="warning" %}
Модуль [secret-copier](/modules/secret-copier/) нельзя использовать вместе с модулем `multitenancy-manager`: он копирует секреты во все неймспейсы, в том числе в неймспейсы проектов.
{% endalert %}

## Состав проекта

В проект входят:

* **Основной неймспейс** — создаётся автоматически, его имя совпадает с именем проекта.
* **Дополнительные неймспейсы** (опционально) — создаются ресурсом [ProjectNamespace](./cr.html#projectnamespace) и получают имена вида `<имя проекта>-<имя>`. Настройки проекта (политики безопасности, сетевые политики, сбор логов и т. п.) и выданный на проект доступ автоматически распространяются на все его неймспейсы.
* **Стандартные поля** — список администраторов ([`.spec.administrators`](./cr.html#project-v1alpha3-spec-administrators)) и квоты ресурсов ([`.spec.quota`](./cr.html#project-v1alpha3-spec-quota)), управляемые самим ресурсом [Project](./cr.html#project) независимо от шаблона.
* **Ресурсы из шаблона** (опционально) — политики и настройки, описанные в [ProjectTemplate](./cr.html#projecttemplate) и создаваемые контроллером в неймспейсах проекта, а также объекты из его `manifests`, которые применяются с правами администратора проекта.

## Как работает модуль

В этом разделе описано, как модуль создаёт проекты, добавляет в них неймспейсы, выдаёт доступ и превращает существующие неймспейсы в проекты.

### Создание проекта

Для создания проекта используются [ресурсы](https://kubernetes.io/docs/concepts/extend-kubernetes/api-extension/custom-resources/):

* [ProjectTemplate](./cr.html#projecttemplate) — ресурс, который описывает шаблон проекта: какие настройки и политики получат его неймспейсы и какие параметры можно передать при создании проекта;
* [Project](./cr.html#project) — ресурс, который описывает конкретный проект.

При создании ресурса [Project](./cr.html#project) из определённого [ProjectTemplate](./cr.html#projecttemplate) происходит следующее:

1. Переданные [параметры](./cr.html#project-v1alpha3-spec-parameters) валидируются по OpenAPI-спецификации (параметр [`parametersSchema.openAPIV3Schema`](./cr.html#projecttemplate-v1alpha2-spec-parametersschema-openapiv3schema) ресурса [ProjectTemplate](./cr.html#projecttemplate));
1. Создаётся неймспейс с тем же именем, что у [Project](./cr.html#project);
1. Из шаблона создаются ресурсы проекта:
   * для современных шаблонов (`deckhouse.io/v1alpha2`) настройки, например профиль безопасности подов, сетевая изоляция, сбор логов и размещение на узлах, описываются [структурированными полями](usage.html#структурированные-шаблоны). Контроллер сам создаёт из них нужные объекты в каждом неймспейсе проекта. Другие объекты описываются в [`manifests`](usage.html#описание-других-объектов-в-manifests) и применяются с правами администратора проекта;
   * шаблон с Helm-полем `resourcesTemplate` рендерится через Helm. Эта форма устарела, как и версия `deckhouse.io/v1alpha1` ресурса ProjectTemplate, в которой другой формы нет ([подробнее](usage.html#проверки-шаблонов)). При добавлении `resourcesTemplate` и при создании через `deckhouse.io/v1alpha1` возвращается предупреждение, а в одном из следующих релизов поле будет удалено, поэтому [переведите такой шаблон](usage.html#перевод-шаблона-с-helm-текста) на структурированные поля и `manifests`;
1. Стандартные поля проекта применяются независимо от шаблона: [`.spec.quota`](./cr.html#project-v1alpha3-spec-quota) преобразуется в [ProjectQuotaStatus](./cr.html#projectquotastatus) проекта, который создаёт ResourceQuota `d8-project-quota` в каждом неймспейсе проекта, а [`.spec.administrators`](./cr.html#project-v1alpha3-spec-administrators) — в автоматически управляемый [ProjectRoleBinding](./cr.html#projectrolebinding).

API ресурса Project обслуживается как `deckhouse.io/v1alpha3`. Манифесты `v1alpha2` продолжают работать благодаря вебхуку конвертации, а версия `v1alpha1` больше не обслуживается (подробнее — [в разделе «Версии API ресурса Project»](usage.html#версии-api-ресурса-project)). Поле `projectTemplateName` необязательно: если его не указать, используется шаблон `simple`, создающий только неймспейс проекта.

При создании проекта проверяется его имя. Недопустимы имена длиннее 61 символа, имена с системными префиксами `d8-` и `kube-`, имена существующих неймспейсов и неймспейсов, которые уже занял ресурс ProjectNamespace, а также имена неймспейсов, чьи ServiceAccount всё ещё указаны в кластерной привязке или в привязке другого проекта. Проект `foo-bar` рядом с проектом `foo` создать можно, но это отдельный проект, а не дополнительный неймспейс проекта `foo`. Вебхук предупреждает об этом, а такие пары показывает алерт ([подробнее](usage.html#правила-именования-проектов)).

{% alert level="warning" %}
Изменение шаблона проекта применяется ко всем проектам, созданным по нему.
{% endalert %}

### Несколько неймспейсов в проекте

Проект может включать несколько неймспейсов. Дополнительные неймспейсы создаются ресурсом [ProjectNamespace](./cr.html#projectnamespace) в основном неймспейсе проекта и получают имена вида `<имя проекта>-<имя>` (например, `backend-cache` для проекта `backend`).

На дополнительные неймспейсы автоматически распространяются:

* настройки шаблона проекта — профиль безопасности подов, сетевые политики, сбор логов и другие политики создаются в каждом неймспейсе проекта;
* доступ, выданный через [ProjectRoleBinding](./cr.html#projectrolebinding) и [ClusterProjectRoleBinding](./cr.html#clusterprojectrolebinding), включая автоматический доступ администраторов проекта.

Квота проекта ([`.spec.quota`](./cr.html#project-v1alpha3-spec-quota)) применяется во всех неймспейсах проекта как единый лимит на сумму их потребления.

При удалении проекта удаляются все его неймспейсы — и основной, и дополнительные. Подробнее — [в примерах использования](usage.html#дополнительные-неймспейсы-проекта).

### Доступ к проекту

Доступ пользователей к проекту управляется на уровне всего проекта, а не отдельных неймспейсов:

* Субъекты из [`.spec.administrators`](./cr.html#project-v1alpha3-spec-administrators) автоматически получают роль администратора проекта (`d8:project:admin`).
* Ресурс [ProjectRoleBinding](./cr.html#projectrolebinding) выдаёт роль во всех неймспейсах одного проекта.
* [ClusterProjectRoleBinding](./cr.html#clusterprojectrolebinding) выдаёт роль сразу во всех проектах кластера, кроме виртуальных.

ProjectRoleBinding и ClusterProjectRoleBinding могут выдавать только ClusterRole с именами `d8:project:*`, `d8:namespace:*`, `d8:project-capability:*`, `d8:namespace-capability:*` или `d8:custom:*`. Подробнее о ролях — [в документации модуля `user-authz`](/modules/user-authz/). Подробнее о привязках — [в примерах использования](usage.html#предоставление-доступа-внутри-проекта).

### Автоматическое создание проектов для неймспейсов

Пользователи по-прежнему могут создавать неймспейсы напрямую (`d8 k create namespace`), если параметр [`allowNamespacesWithoutProjects`](configuration.html#parameters-allownamespaceswithoutprojects) не равен `false`. При `false` пользователи создают окружения как объекты Project, а напрямую неймспейсы создают только администраторы кластера (`system:masters`, `system:sudouser`), Deckhouse, контроллер модуля и системные компоненты. Каждый неймспейс, не входящий ни в один проект, становится отдельным полноценным проектом с тем же именем:

* шаблон подбирается по тому, что на неймспейсе уже есть: `secure` — если включено сканирование уязвимостей, `default` — если задан Pod Security Standard или расширенный мониторинг, иначе `simple` (только неймспейс);
* параметры проекта заполняются из текущего состояния неймспейса, поэтому при переходе внутри него ничего не меняется;
* пока вы не измените `spec` объекта Project или не добавите первый ProjectNamespace, вы можете [управлять автоматически созданным проектом через неймспейс](usage.html#автоматическое-создание-проекта-для-неймспейса).

Системные неймспейсы (`d8-*`, `kube-*`, `upmeter-*`, `default` и всё с лейблом `heritage: deckhouse` или `heritage: upmeter`) в проекты не превращаются: их учитывает виртуальный проект `deckhouse` (кроме `default`).
Лейбла, который оставляет новый пользовательский неймспейс без проекта, нет: пользователи не могут ставить на неймспейс лейбл `heritage: upmeter`, а лейбл `projects.deckhouse.io/project` ставит только модуль.
Неймспейс с именем длиннее 61 символа (предел для имени Project) тоже пропускается, как и неймспейс с именем `deckhouse`: Project с таким именем — виртуальный проект.

Создать неймспейс, который не может стать проектом, пользователи не могут ([подробнее](usage.html#автоматическое-создание-проекта-для-неймспейса)).

### Изоляция проекта

Неймспейс сам по себе не изолирует проект. Проект добавляет следующее:

* доступ ко всему проекту через [`.spec.administrators`](./cr.html#project-v1alpha3-spec-administrators), ProjectRoleBinding и ClusterProjectRoleBinding; обычный RoleBinding в одном неймспейсе допускается для делегируемых ролей;
* ограничение ресурсов на весь проект через [`.spec.quota`](./cr.html#project-v1alpha3-spec-quota), которое применяется как ResourceQuota `d8-project-quota` в каждом неймспейсе проекта и как лимит на сумму их потребления;
* сетевую изоляцию через поле [`networkPolicy.mode: Isolated`](./cr.html#projecttemplate-v1alpha2-spec-networkpolicy-mode) шаблона;
* профиль безопасности подов через поле [`podSecurityStandard`](./cr.html#projecttemplate-v1alpha2-spec-podsecuritystandard) шаблона.

## Управление доступом к cluster-wide-ресурсам

Объекты в неймспейсах проектов могут ссылаться на cluster-wide-ресурсы. Например, PersistentVolumeClaim может использовать StorageClass,
Certificate — ClusterIssuer, RoleBinding — ClusterRole. Модуль позволяет администраторам
кластера определять, какие cluster-wide-ресурсы можно использовать из неймспейсов
проектов, и какое значение используется по умолчанию.

Механизм работает независимо от RBAC. RBAC определяет, *кто может создавать и изменять* объекты, а механизм управления доступом к cluster-wide-ресурсам — *какие ресурсы* могут использовать эти объекты.

### Принцип работы управления доступом

Для управления доступом к cluster-wide-ресурсам используются следующие ресурсы:

* [GrantableClusterResourceDefinition](./cr.html#grantableclusterresourcedefinition) регистрирует тип cluster-wide-ресурсов, доступом к которому можно управлять. Такие ресурсы поставляются Deckhouse Platform или разработчиками модулей. Для ресурсов ПО, установленного отдельно (например, стороннего оператора), их создаёт администратор кластера.
* [GrantableClusterResourceReference](./cr.html#grantableclusterresourcereference) определяет, где используется зарегистрированный cluster-wide-ресурс. Например, какое поле ресурса содержит ссылку на него. Такие ресурсы поставляются модулями, а для полей ПО, установленного отдельно, их создаёт администратор кластера.
* [ClusterResourceGrantPolicy](./cr.html#clusterresourcegrantpolicy) задаёт правила доступа. Администратор кластера с помощью лейблов выбирает проекты, на которые распространяется политика, определяет разрешённые и запрещённые ресурсы, а также ресурс, используемый по умолчанию.
* В каждом неймспейсе каждого проекта контроллер поддерживает [AvailableClusterResource](./cr.html#availableclusterresource) для каждого GrantableClusterResourceDefinition. Он содержит список cluster-wide-ресурсов, доступных проекту по применимым политикам, и предназначен только для чтения.
* При создании или изменении объекта вебхуки проверяют, разрешено ли ему использовать указанный cluster-wide-ресурс. При создании объекта также может автоматически подставляться ресурс, заданный для проекта по умолчанию.

Пока контроллер модуля недоступен, вебхуки отклоняют запросы. До его восстановления объекты зарегистрированных типов (например, Pod, Deployment, StatefulSet, Job, PersistentVolumeClaim, Service или RoleBinding) в неймспейсах проектов могут создавать и изменять только участники групп `system:masters` и `system:nodes` и сервисные аккаунты неймспейсов `d8-system`, `kube-system` и `d8-user-authz`. Это касается и изменений от контроллеров, например патчей лейблов, аннотаций или финализаторов подов и нагрузок, в том числе от контроллеров модулей Deckhouse Platform из других неймспейсов. Запрос проходит через два вебхука, и API-сервер ожидает ответа от каждого из них не более 10 секунд. Чтобы контроллер оставался доступным, включите [`highAvailability`](configuration.html#parameters-highavailability).

<script src="/assets/js/mermaid.min.js"></script>
<script>mermaid.initialize({ startOnLoad: true });</script>

<pre class="mermaid">
flowchart LR
    A["Разработчик модуля или Deckhouse Platform<br/>поставляет<br/>GrantableClusterResourceDefinition<br/>и GrantableClusterResourceReference"] --> C
    B["Администратор кластера<br/>создаёт<br/>ClusterResourceGrantPolicy"] --> C["Контроллер"]
    C --> D["Создаёт<br/>AvailableClusterResource<br/>в неймспейсе каждого проекта"]
    E["Пользователь создаёт объект<br/>(например,<br/>PersistentVolumeClaim)"] --> F["Mutating-вебхук<br/>/defaults"]
    F --> G["Validating-вебхук<br/>/is-granted"]
    D -. Доступные имена .-> G
    G --> H["Объект создан<br/>или отклонён"]
</pre>

Пока администратор не создал ClusterResourceGrantPolicy, доступность ресурсов определяется их регистрацией: ресурсы доступны всем проектам, если в GrantableClusterResourceDefinition задано `defaultAvailability: All` (значение по умолчанию) и ресурс не попадает под фильтры `excluded` или `reserved`.

Квотирование ресурсов не является частью данного механизма — оно делегировано стандартному
ресурсу Kubernetes ResourceQuota.

Проверка доступа выполняется только для объектов в неймспейсах проектов. Если политика доступа изменяется, уже используемые существующими объектами cluster-wide-ресурсы остаются доступными для этих объектов.

### Порядок проверки доступа и подстановки значений по умолчанию

Механизм определяет доступность cluster-wide-ресурсов и значения по умолчанию на основе зарегистрированных ресурсов и применяемых к проекту политик.

#### Определение доступности cluster-wide-ресурса

Если на cluster-wide-ресурс распространяется несколько правил, его доступность определяется в следующем порядке:

1. Значение [`excluded`](./cr.html#grantableclusterresourcedefinition-v1alpha1-spec-excluded) в GrantableClusterResourceDefinition — ресурс недоступен независимо от настроек политик.
1. Значение [`denied`](./cr.html#clusterresourcegrantpolicy-v1alpha2-spec-resources-denied) и [`deniedSelector`](./cr.html#clusterresourcegrantpolicy-v1alpha2-spec-resources-deniedselector) в соответствующей записи ClusterResourceGrantPolicy.
1. Значение [`allowed`](./cr.html#clusterresourcegrantpolicy-v1alpha2-spec-resources-allowed) и [`allowedSelector`](./cr.html#clusterresourcegrantpolicy-v1alpha2-spec-resources-allowedselector) в соответствующей записи ClusterResourceGrantPolicy.
1. Значение [`reserved`](./cr.html#grantableclusterresourcedefinition-v1alpha1-spec-reserved) в GrantableClusterResourceDefinition — зарезервированный ресурс, который не стал доступен на предыдущих шагах, недоступен. Следующие шаги к нему не применяются, поэтому `availabilityDefault: All` не делает его доступным.
1. Значение [`availabilityDefault`](./cr.html#clusterresourcegrantpolicy-v1alpha2-spec-resources-availabilitydefault) в записях ClusterResourceGrantPolicy, которые применяются к проекту. Если в записи задан `allowed` или `allowedSelector` без `availabilityDefault`, все ресурсы вне её списков недоступны. Если хотя бы одна применимая запись задаёт `All`, это значение имеет приоритет над `None` в других записях.
1. Значение [`defaultAvailability`](./cr.html#grantableclusterresourcedefinition-v1alpha1-spec-defaultavailability) в GrantableClusterResourceDefinition.

Решает первый подходящий шаг. Шаги 2, 3 и 5 объединяют записи всех ClusterResourceGrantPolicy, которые применяются к проекту, включая служебные политики его шаблона и самого проекта.

#### Подстановка значений по умолчанию

Поведение при создании объекта зависит от режима, заданного [в GrantableClusterResourceReference](./cr.html#grantableclusterresourcereference-v1alpha1-spec-fieldpaths-defaulting):

* `None` — значение проверяется на доступность, но не подставляется автоматически;
* `FillEmpty` — если значение не указано, подставляется значение по умолчанию для проекта;
* `Coerce` — если значение не указано или указанный cluster-wide-ресурс недоступен проекту, подставляется значение по умолчанию для проекта. О замене указанного значения сообщается предупреждением (admission warning) в ответе на запрос.

Значение по умолчанию для проекта определяется в следующем порядке:

1. Значение [`default`](./cr.html#clusterresourcegrantpolicy-v1alpha2-spec-resources-default) из соответствующей записи ClusterResourceGrantPolicy.
1. Значение, определённое с помощью [`defaultFrom`](./cr.html#grantableclusterresourcedefinition-v1alpha1-spec-defaultfrom) в GrantableClusterResourceDefinition.
1. Если значение не найдено, оно не подставляется.

#### Проверка существующих объектов

При изменении политики доступа значения, уже используемые существующими объектами, сохраняются. При обновлении объекта проверяются только новые значения: если значение в поле не изменилось, оно остаётся допустимым даже после ограничения доступа.

Это позволяет существующим объектам продолжать работу после ограничения доступа к cluster-wide-ресурсам.

#### Системные запросы

Запросы компонентов платформы и участников группы `system:masters` не проверяются. Компоненты платформы — это API-сервер, ServiceAccount Deckhouse, этого модуля и модуля `user-authz`, все ServiceAccount неймспейсов `d8-system`, `kube-system` и `d8-user-authz`, а также kubelet. Чтобы проверить политику, выполните запрос от имени пользователя проекта, например `d8 k --as <USER_NAME>`.

### Мониторинг нарушений политик доступа

Если существующий объект использует cluster-wide-ресурс, который стал недоступен проекту после изменения политики, объект продолжает работать, но такое расхождение отслеживается средствами мониторинга.

При обнаружении таких объектов срабатывает [алерт `ClusterResourceGrantPolicyViolation`](/products/kubernetes-platform/documentation/v1/reference/alerts.html#multitenancy-manager-clusterresourcegrantpolicyviolation). Информацию о нарушениях можно просмотреть на дашборде Grafana в разделе «Security» → «Cluster Resource Grant Violations».

Для мониторинга используется метрика `d8_cluster_objects_grant_violated`. Её отдаёт контроллер модуля: он пересчитывает нарушения при каждой обработке неймспейса проекта и не реже чем раз в две минуты по тем же правилам доступности, что и вебхук `/is-granted`.

Чтобы избежать дублирования, одно и то же нарушение не учитывается повторно для дочерних объектов. Например, если Deployment использует недоступный RuntimeClass, нарушение учитывается только для Deployment, но не для его ReplicaSet и подов.

### Ресурсы, регистрируемые Deckhouse Platform

Deckhouse Platform регистрирует следующие cluster-wide-ресурсы:

| Имя определения | Cluster-wide-ресурс | Где используется | Режим подстановки значения по умолчанию |
| --- | --- | --- | --- |
| `storageclasses` | StorageClass (storage.k8s.io) | PersistentVolumeClaim `.spec.storageClassName` и аннотация `volume.beta.kubernetes.io/storage-class`. Шаблоны PersistentVolumeClaim в StatefulSet и эфемерных томах подов и контроллеров рабочих нагрузок | `Coerce` для PersistentVolumeClaim в общем случае. `None` для PersistentVolumeClaim с `.spec.dataSource` или `.spec.dataSourceRef` вида VolumeSnapshot или PersistentVolumeClaim, для PersistentVolumeClaim с beta-аннотацией и для шаблонов |
| `loadbalancerclasses` | Значение `loadbalancerclass` | Service `.spec.loadBalancerClass` (для сервисов типа `LoadBalancer`) | `FillEmpty` |
| `clusterissuers` | ClusterIssuer (cert-manager.io) | Certificate `.spec.issuerRef.name`; Ingress: аннотация `cert-manager.io/cluster-issuer` | `FillEmpty` или `None` |
| `clusterroles` | ClusterRole (rbac.authorization.k8s.io) | RoleBinding `.roleRef.name` | `None` |
| `runtimeclasses` | RuntimeClass (node.k8s.io) | Pod `.spec.runtimeClassName`; шаблон пода в ReplicationController, PodTemplate, Deployment, StatefulSet, DaemonSet, ReplicaSet, Job и CronJob | `None` |
| `ingressclasses` | IngressClass (networking.k8s.io) | Ingress `.spec.ingressClassName`; Ingress: аннотация `kubernetes.io/ingress.class`<br>Issuer (если включён `cert-manager`) — `ingressClassName`, `class` и аннотация `kubernetes.io/ingress.class` в шаблоне Ingress для HTTP-01 | `None` |
| `applicationpackages` | ApplicationPackage (deckhouse.io) | Application `.spec.packageName` | `None` |
| `priorityclasses` | PriorityClass (scheduling.k8s.io) | Pod `.spec.priorityClassName`; шаблон пода в ReplicationController, Deployment, StatefulSet, DaemonSet, ReplicaSet, Job и CronJob; PodTemplate `.template.spec.priorityClassName` | `None` для Pod и PodTemplate, `FillEmpty` для шаблонов пода в рабочих нагрузках |

Регистрация `clusterroles` исключает все ClusterRole без лейбла `rbac.deckhouse.io/delegatable: "true"`. По умолчанию RoleBinding в проекте может ссылаться на роли `d8:namespace:*` и `d8:project:*`, устаревшие псевдонимы `d8:use:role:*` и роли `user-authz:user`, `user-authz:privileged-user`, `user-authz:editor` и `user-authz:admin` упрощённой модели.

Регистрация `priorityclasses` делит классы приоритета Deckhouse Platform на три группы:

| Классы | Доступность проектам |
|---|---|
| `system-node-critical`, `system-cluster-critical`, `cluster-medium`, `cluster-low`, `standby` | Исключены и зарезервированы за платформой. Их нельзя открыть никакой политикой ClusterResourceGrantPolicy. В неймспейсах проектов создавать объекты с ними могут только участники групп `system:masters` и `system:nodes` и сервисные аккаунты неймспейсов `d8-system`, `kube-system` и `d8-user-authz` |
| `production-high`, `deployment-machinery` | Зарезервированы и по умолчанию недоступны. Класс `production-high` выше по приоритету, чем компоненты платформы с классом `cluster-medium`, а `deployment-machinery` предназначен для компонентов сборки и развёртывания приложений, например в выделенных CI/CD-проектах |
| `production-medium`, `production-low`, `staging`, `develop` и классы, добавленные администратором | Доступны по умолчанию |

Чтобы выдать зарезервированный класс доверенным проектам, не ограничивая остальные классы, укажите его в `allowed` и задайте `availabilityDefault: All` (подробнее — [в подразделе «Выдача зарезервированного ресурса»](usage.html#выдача-зарезервированного-ресурса)):

```yaml
apiVersion: multitenancy.deckhouse.io/v1alpha2
kind: ClusterResourceGrantPolicy
metadata:
  name: priorityclasses-production-high
spec:
  projectSelector:
    matchLabels:
      tier: critical
  resources:
    - resourceName: priorityclasses
      allowed:
        - production-high
      availabilityDefault: All
```

Объекты, которые уже используют зарезервированный класс, продолжают работать и обновляться, пока класс в них не меняется. Создание нового объекта с таким классом в проекте, которому класс не выдан, отклоняется.

Классы с приоритетом не ниже `cluster-medium` по умолчанию недоступны проектам, поскольку их использование может позволить приложениям вытеснять критически важные компоненты платформы (`production-high`). Также по умолчанию недоступны классы, предназначенные для инфраструктурных компонентов, а не пользовательских приложений (исключённые классы и `deployment-machinery`). Некоторые классы, доступные по умолчанию, имеют более высокий приоритет, чем `cluster-low`. По этой причине проект с классом `production-medium`, `production-low` или `staging` может вытеснить компоненты платформы с классом `cluster-low` (например, Dex, `descheduler`, контроллер `cert-manager`, оператор Istio и Kiali, CronJob резервного копирования etcd) и поды других проектов. Если это неприемлемо, ограничьте набор доступных проектам классов с помощью политики, например `allowed: [develop]`.

Каждый неймспейс, не относящийся к существующему проекту, включается в проект, поэтому ограничения на использование классов приоритета распространяются и на инфраструктурные компоненты, которые администратор устанавливает в собственном неймспейсе. Объекты, которые создаёт там администратор кластера, вошедший через Dex, инструменты GitOps или сторонние операторы (например, агенты CSI или CNI с `system-node-critical`), отклоняются, и никакая политика их не разрешает.

Классы, которые добавляет администратор или сторонний чарт, доступны по умолчанию независимо от приоритета. Чтобы закрыть класс с высоким приоритетом для всех проектов, укажите его в `denied` политики, выбирающей все проекты.

Значение `default` политики для `priorityclasses` применяется только к шаблонам подов (Deployment, StatefulSet, Job и других), в которых класс не указан. Если пользователь или контроллер модуля создаёт под без `.spec.priorityClassName` (например, под для проверки владения доменом, создаваемый модулем `cert-manager`), Kubernetes ещё до проверки назначает ему класс приоритета по умолчанию. В Deckhouse Platform это `develop`. Если этот класс недоступен проекту, такой под отклоняется, поэтому, ограничивая классы приоритета, оставьте класс кластера по умолчанию доступным. Если контроллер при каждой синхронизации переписывает шаблон пода целиком (например, с помощью Server-Side Apply в инструментах GitOps), при следующей синхронизации он удаляет класс приоритета, подставленный через `default`. В результате соответствующие рабочие нагрузки однократно перезапускаются и получают класс приоритета по умолчанию, заданный в кластере.

Классы приоритета в неймспейсе также можно ограничить параметром [`priorityClassNames`](/modules/admission-policy-engine/cr.html#operationpolicy-v1alpha1-spec-policies-priorityclassnames) OperationPolicy модуля `admission-policy-engine`.

Определение `clusterissuers` поставляется [модулем `cert-manager`](/modules/cert-manager/), поэтому оно регистрируется только при включённом модуле `cert-manager`.

Определение `storageclasses` и его GrantableClusterResourceReference (`storageclasses-pvc` и reference для шаблонов) регистрирует этот модуль, если не включён [модуль `storage-foundation`](/modules/storage-foundation/) версии 1.0.3 или новее. Если такая версия `storage-foundation` включена, их регистрирует он под теми же именами и может расширять. При включении, выключении и обновлении `storage-foundation` до такой версии объекты переходят от одного модуля к другому, поэтому ClusterResourceGrantPolicy продолжают ограничивать StorageClass.

Регистрация `runtimeclasses` проверяет шаблоны подов в контроллерах нагрузки, потому что создаваемые ими поды записывают контроллеры Kubernetes, на которые проверка не распространяется. Значение по умолчанию для RuntimeClass не подставляется: в Kubernetes нет RuntimeClass по умолчанию, а подстановка изменила бы, на каких узлах запускаются поды и какую часть квоты они занимают. Deckhouse Platform не создаёт собственные ресурсы RuntimeClass, поэтому ни один класс не исключается из проверки. Классы, созданные администратором или поставляемые внешними модулями (например, модулем `gpu`), доступны всем проектам, пока их не ограничит политика ClusterResourceGrantPolicy. Запрос без `runtimeClassName` или с неизменённым значением проверяется без обращений к API-серверу.

С этой регистрацией создание и изменение подов в неймспейсах проектов зависит от доступности модуля: пока контроллер модуля недоступен, проверка отклоняет запрос (`failurePolicy: Fail`). Поды, которые создают контроллеры Kubernetes, Deckhouse Platform и `kube-system`, не проверяются. Поды, которые создают другие операторы, проверяются на уровне Pod, поэтому отказ получает оператор, а не пользователь, создавший его ресурс. Например, если в KubeVirt задан `defaultRuntimeClass` и проекту этот RuntimeClass недоступен, `virt-controller` не сможет создать под `virt-launcher`, и виртуальная машина не запустится.

Регистрация `ingressclasses` проверяет ingress-класс, указанный в поле `.spec.ingressClassName` и в аннотации `kubernetes.io/ingress.class` создаваемого или изменяемого объекта Ingress. Проверка класса в двух местах необходима, так как Ingress-контроллер читает аннотацию, если поле `.spec.ingressClassName` не задано. Модуль ingress-класс не подставляет: при создании Ingress без поля и без аннотации Kubernetes записывает в `.spec.ingressClassName` IngressClass с аннотацией `ingressclass.kubernetes.io/is-default-class: "true"`, и он проверяется как любой другой. В проекте, которому IngressClass по умолчанию недоступен, такой Ingress отклоняется, и класс нужно указать явно (в поле `.spec.ingressClassName` или в аннотации `kubernetes.io/ingress.class`). Значение `default` для `ingressclasses` в ClusterResourceGrantPolicy к Ingress не применяется, хотя каталог его показывает: класс пользователи указывают сами.

Ограничивайте IngressClass списком разрешённых. Имя IngressClass внешнего контроллера держите равным значению его флага `--ingress-class`: контроллер сравнивает аннотацию `kubernetes.io/ingress.class` с этим флагом, а не с именем IngressClass, поэтому при списке запрещённых аннотация может указать контроллер значением, которого в списке нет.

Ingress без класса обслуживают контроллеры IngressClass `nginx`, запущенные с `--watch-ingress-without-class`, независимо от того, какой IngressClass отмечен по умолчанию. Поэтому такой Ingress проверяется так, как если бы в нём был указан класс `nginx`: в проекте, которому `nginx` недоступен, отклоняется изменение, удаляющее и `.spec.ingressClassName`, и аннотацию, а также создание Ingress без класса, если ни у одного IngressClass нет аннотации `ingressclass.kubernetes.io/is-default-class: "true"` (иначе Kubernetes при создании подставляет класс по умолчанию, и проверяется он). На Ingress, у которых класса не было и до изменения, это не влияет.

Если проекту недоступен IngressClass, указанный в HTTP-01-солвере ClusterIssuer `letsencrypt` и `letsencrypt-staging` (параметр `ingressClassHttp01` модуля `cert-manager`, по умолчанию — глобальный класс Ingress), сертификаты этого проекта через них не выпускаются: Ingress солвера отклоняется, а ошибка видна только в ресурсе Challenge. В таком проекте используйте Issuer или ClusterIssuer, солвер которого указывает доступный класс, либо аннотацию `acme.cert-manager.io/http01-edit-in-place` на Ingress.

Если вебхук проверки прав доступа к IngressClass недоступен, API-сервер Kubernetes отклоняет запросы на создание и изменение Ingress в неймспейсах проектов (`failurePolicy: Fail`). Если включён модуль `cert-manager`, это также относится к созданию и изменению Issuer.

### Ресурсы механизма управления доступом

| Ресурс | Область | Кто создаёт | Ручное создание | Назначение |
| --- | --- | --- | --- | --- |
| [GrantableClusterResourceDefinition](./cr.html#grantableclusterresourcedefinition) | Кластер | Разработчик модуля, Deckhouse Platform или администратор кластера | Разрешено для кастомных ресурсов | Регистрирует тип cluster-wide-ресурса, доступом к которому можно управлять |
| [GrantableClusterResourceReference](./cr.html#grantableclusterresourcereference) | Кластер | Разработчик модуля или администратор кластера | Разрешено для полей кастомных ресурсов | Определяет, где используется зарегистрированный cluster-wide-ресурс |
| [ClusterResourceGrantPolicy](./cr.html#clusterresourcegrantpolicy) | Кластер | Администратор кластера | Обязательно | Определяет доступные и запрещённые ресурсы, а также ресурс, используемый проектом по умолчанию |
| [AvailableClusterResource](./cr.html#availableclusterresource) | Неймспейс | Контроллер (автоматически) | Запрещено (защищено вебхуком) | Каталог доступных проекту ресурсов, только для чтения |

Подробные сценарии настройки доступа, просмотр доступных ресурсов в проектах, правила проверки и подстановки значений по умолчанию, а также рекомендации для разработчиков модулей приведены [в разделе «Примеры использования»](usage.html#управление-доступом-к-cluster-wide-ресурсам).
