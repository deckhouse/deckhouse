---
title: Хранилище образов компонентов Deckhouse Platform
permalink: ru/admin/configuration/registry/
description: "Хранилище образов компонентов Deckhouse Platform: настройка взаимодействия и использование."
lang: ru
search: container registry, registry configuration, edition management, registry management, container images, хранилище образов контейнеров
---

В этом разделе описываются настройки для взаимодействия с [хранилищем образов компонентов Deckhouse Platform](../../../glossary.html#component-registry).

В разделе описаны процессы настройки Deckhouse Platform в уже работающем кластере. Информация о настройках при установке кластера приведена в разделе [«Установка платформы»](../../../installing/).

Возможности и процессы настройки хранилища образов компонентов Deckhouse Platform зависят от способа управления кластером. В [кластерах, полностью управляемых Deckhouse Platform](../../../glossary.html#dp-managed-cluster), управление настройками реализуется с помощью модуля [`registry`](/modules/registry/) (подробнее — в разделе [«Управление хранилищем образов в кластерах, полностью управляемых Deckhouse Platform»](managing-interaction.html)). В Managed Kubernetes-кластерах применяется `helper change-registry`, модуль `registry` не используется (подробнее — в разделе [«Переключение Managed Kubernetes-кластера на использование стороннего хранилища образов контейнеров»](third-party.html)).
