---
title: Настройка интеграции с Basis Dynamix
permalink: ru/admin/integrations/private/dynamix/configuration.html
lang: ru
---

## Обязательные параметры

- [`layout`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-layout) — [схема размещения](../../../../glossary.html#layout);
- [`sshPublicKey`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-sshpublickey) — публичный ключ для доступа к узлам;
- [`location`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-location) — имя локации Basis Dynamix, в которой создаётся группа ресурсов кластера;
- [`account`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-account) — имя аккаунта в облаке;
- [`storagePolicy`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storagepolicy) — имя политики хранения (storage policy), которая по умолчанию используется для дисков виртуальных машин;
- [`provider.controllerUrl`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-provider-controllerurl), [`oAuth2Url`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-provider-oauth2url), [`appId`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-provider-appid), [`appSecret`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-provider-appsecret) — параметры доступа к API;
- [`imageName`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-masternodegroup-instanceclass-imagename) — название образа ОС;
- [`externalNetwork`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-masternodegroup-instanceclass-externalnetwork) — имя внешней сети;
- [`nodeNetworkCIDR`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-nodenetworkcidr) — адресное пространство внутренней сети (только для схемы `StandardWithInternalNetwork`).

Чтобы выбрать эндпоинт хранилища (storage endpoint, SEP) и пул, задайте параметры [`storageEndpoint`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storageendpoint) и [`storagePool`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storagepool).
Параметр [`storagePool`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storagepool) требует [`storageEndpoint`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storageendpoint) в том же объекте конфигурации.
Правила выбора и наследования описаны [в разделе «Хранилище»](load-balancing-and-storage.html#хранилище).

{% alert level="warning" %}
Изменение [`storagePolicy`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storagepolicy), [`storageEndpoint`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storageendpoint) или [`storagePool`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-storagepool) запускает пересоздание узлов с типом `CloudEphemeral`. Условия описаны [в разделе «Изменение размещения дисков»](load-balancing-and-storage.html#изменение-размещения-дисков).
{% endalert %}

Чтобы изменения параметров вступили в силу, выполните [`dhctl converge`](../../../configuration/#изменение-конфигурации-кластера).

## DNS-серверы

Если внешняя сеть не передаёт узлам адреса DNS-серверов, задайте их в параметре [`nameservers`](/modules/cloud-provider-dynamix/cluster_configuration.html#dynamixclusterconfiguration-nameservers).
