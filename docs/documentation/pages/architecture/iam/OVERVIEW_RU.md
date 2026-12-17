---
title: Подсистема IAM
permalink: ru/architecture/iam/
lang: ru
search: iam, identity and access management, управление идентификацией и доступом
description: Архитектура подсистемы Identity and Access Management в Deckhouse Platform.
extractedLinksOnlyMax: 0
extractedLinksMax: 0
---

В данном подразделе описывается архитектура [подсистемы](../../glossary.html#subsystem) IAM (Identity and Access Management, идентификация и управление доступом) платформы Deckhouse Platform.

{% alert level="info" %}
Практики безопасности, связанные с IAM, подробно разобраны в курсе [«Инструменты безопасности в Deckhouse Platform»](https://deckhouse.ru/courses/security-tools-in-dkp/) в [Deckhouse Академии](https://deckhouse.ru/academy/).
{% endalert %}

Подсистема IAM отвечает за следующие функции в Deckhouse Platform:

* [аутентификация пользователей](authentication.html);
* [ролевая модель](../../glossary.html#rbac) управления доступом (RBAC);
* [мультитенантность](multitenancy.html);
* автоматическое назначение аннотаций и лейблов неймспейсам.

В подсистему IAM входят следующие модули, реализующие описанные выше функции:

* [`user-authn`](/modules/user-authn/) — аутентификация пользователей;
* [`user-authz`](/modules/user-authz/) — ролевая модель управления доступом;
* [`multitenancy-manager`](/modules/multitenancy-manager/) — мультитенантность;
* [`namespace-configurator`](/modules/namespace-configurator/) — автоматическое назначение аннотаций и лейблов неймспейсам.
