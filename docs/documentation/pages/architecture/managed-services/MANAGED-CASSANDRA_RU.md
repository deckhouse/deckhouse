---
title: Модуль managed-cassandra
permalink: ru/architecture/managed-services/managed-cassandra.html
lang: ru
search: managed-cassandra, cassandra
description: Архитектура модуля managed-cassandra в Deckhouse Platform.
---

Модуль [`managed-cassandra`](/modules/managed-cassandra/) управляет инстансами распределённой системы управления базами данных класса NoSQL с открытым исходным кодом [Apache Cassandra](https://github.com/apache/cassandra) в Deckhouse Platform. Он предоставляет:

* **Автоматическое развёртывание** — создаёт инстанс Cassandra при помощи простой YAML-конфигурации;
* **Standalone** — поддерживает установку одиночного инстанса;
* **Управление конфигурацией** — отдельный ресурс [CassandraClass](/modules/managed-cassandra/cr.html#cassandraclass) для шаблонизации создания сервиса и гибкой валидации пользовательских параметров;
* **Статус** — отображает текущее состояние развёрнутого инстанса Cassandra.

Подробнее с настройками модуля и примерами его использования можно ознакомиться [в документации модуля](/modules/managed-cassandra/).

## Архитектура модуля

{% alert level="info" %}
Для упрощения схемы приняты следующие допущения:

* На схеме показано, что контейнеры разных подов взаимодействуют друг с другом напрямую. Фактически они взаимодействуют через соответствующие сервисы Kubernetes (внутренние балансировщики). Названия сервисов не указываются, если они очевидны из контекста. В остальных случаях название сервиса указано над стрелкой.
* Поды могут быть запущены в нескольких репликах, однако на схеме все поды изображены в одной реплике.
{% endalert %}

Архитектура модуля [`managed-cassandra`](/modules/managed-cassandra/) на уровне 2 модели C4 и его взаимодействие с другими компонентами Deckhouse Platform изображены на следующей диаграмме:

![Архитектура модуля managed-cassandra](../../images/architecture/managed-services/c4-l2-managed-cassandra.ru.svg)

## Компоненты модуля

Модуль состоит из следующих компонентов:

1. **Managed-cassandra-operator** (Deployment) — оператор Kubernetes, состоящий из одного контейнера **manager** и выполняющий следующие операции:

   - согласование состояния кастомных ресурсов [Cassandra](/modules/managed-cassandra/cr.html#cassandra) во всех [пользовательских неймспейсах](../../glossary.html#user-namespace). Кастомные ресурсы Cassandra и CassandraClass определяют настройки инстанса Cassandra;

   - создание и управление ресурсами StatefulSet, Service, Secret и PersistentVolumeClaim, относящимися к инстансу Cassandra;

   - валидация и мутация кастомных ресурсов Cassandra с помощью механизмов [Validating/Mutating Admission Controllers](https://kubernetes.io/docs/reference/access-authn-authz/admission-controllers/).

1. **D8ms-cas-\<INSTANCE_NAME>** (StatefulSet) — компонент, включающий один контейнер **cassandra** и отвечающий за запуск и работу инстанса Cassandra. Создаётся компонентом managed-cassandra-operator для каждого кастомного ресурса Cassandra.

## Взаимодействия модуля

Модуль взаимодействует с компонентом **kube-apiserver**:

- управляет кастомными ресурсами Cassandra;
- следит за кастомными ресурсами CassandraClass;
- управляет ресурсами StatefulSet, Service, Secret и PersistentVolumeClaim.

С модулем взаимодействуют следующие внешние компоненты:

1. **Kube-apiserver** — валидирует и мутирует кастомные ресурсы Cassandra.

1. **Пользовательские приложения** — отправляют запросы к инстансу Cassandra.
