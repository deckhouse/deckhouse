---
title: "Модуль cert-manager"
description: "Управление сертификатами в кластере Deckhouse Platform."
---

{%- assign target_item = site.data.modules.metadata.modules[page['module-kebab-name']]['oss'] | where: "id", "cert-manager" | first -%}
Устанавливает надежную и высокодоступную инсталляцию
{%- if target_item %} cert-manager [версии {{ target_item.version }}](<{{ target_item.link }}/tree/v{{ target_item.version }}>)
{%- else %} [cert-manager](https://github.com/jetstack/cert-manager){% endif %}.

При установке модуля автоматически учитываются особенности кластера:

- компонент (webhook), к которому обращается `kube-apiserver`, устанавливается на master-узлы;
- в случае недоступности вебхука производится временное удаление `apiservice`, чтобы недоступность *cert-manager* не блокировала работу кластера.

Обновление самого модуля происходит в автоматическом режиме, в том числе с миграцией ресурсов cert-manager.

## Возможности модуля cert-manager (с учетом внесенных изменений)

Модуль обеспечивает использование всех возможностей оригинального cert-manager, в том числе:

- заказ сертификатов во всех поддерживаемых источниках, таких как *Let’s Encrypt*, *HashiCorp Vault*, *Venafi*;
- выпуск самоподписанных сертификатов;
- поддержку актуальности сертификатов, автоматический перевыпуск и т. д.

Изменения в оригинальный [cert-manager](https://github.com/jetstack/cert-manager) были внесены, чтобы поды `cm-acme-http-solver` могли выполняться на master-узлах и выделенных узлах.

## Ограничение ClusterIssuer для проектов

При включённом [модуле `multitenancy-manager`](/modules/multitenancy-manager/) модуль `cert-manager` регистрирует ClusterIssuer как cluster-wide-ресурс, использование которого из пространств имён проектов можно ограничить. Регистрация — это GrantableClusterResourceDefinition `clusterissuers`. Она распространяется на следующие ссылки:

- поле `.spec.issuerRef.name` ресурса Certificate, если в `.spec.issuerRef.kind` указано ClusterIssuer;
- аннотацию `cert-manager.io/cluster-issuer` ресурса Ingress.

По умолчанию каждый ClusterIssuer доступен всем проектам. Чтобы сократить список или задать ClusterIssuer, используемый по умолчанию, создайте [ClusterResourceGrantPolicy](/modules/multitenancy-manager/cr.html#clusterresourcegrantpolicy) с `resourceName: clusterissuers`.

## Ограничение IngressClass для Issuer

Если включён модуль `multitenancy-manager`, модуль `cert-manager` регистрирует ссылки на IngressClass в настройках HTTP-01 ресурса Issuer.
Чтобы ограничить выбор класса для проектов, создайте [ClusterResourceGrantPolicy](/modules/multitenancy-manager/cr.html#clusterresourcegrantpolicy) с `resourceName: ingressclasses`.
При создании и изменении Issuer Deckhouse Platform независимо проверяет поля `ingressClassName` и устаревшее `class`, а также аннотацию `kubernetes.io/ingress.class` в `ingressTemplate.metadata.annotations`.

## Мониторинг

Модуль обеспечивает экспорт метрик в Prometheus для мониторинга:

- срока действия сертификатов;
- корректности перевыпуска сертификатов.

## Роли доступа к ресурсам

В модуле предопределены несколько продуманных ролей для удобного доступа к ресурсам:

- `User` – доступ на чтение к ресурсам Certificate и Issuer в доступных ему namespace, а также к глобальным ClusterIssue;
- `Editor` – управление ресурсами Certificate и Issuer в доступных ему namespace;
- `ClusterEditor` – управление ресурсами Certificate и Issuer в любых namespace;
- `SuperAdmin` – управление внутренними служебными объектами.
