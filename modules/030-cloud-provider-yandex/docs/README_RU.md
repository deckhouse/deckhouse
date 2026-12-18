---
title: "Cloud provider — Yandex Cloud"
description: "Управление облачными ресурсами в Deckhouse Platform с помощью Yandex Cloud."
---

Модуль `cloud-provider-yandex` обеспечивает интеграцию Deckhouse Platform с [Yandex Cloud](https://cloud.yandex.ru/). Он предоставляет возможность модулю [`node-manager`](/modules/node-manager/) использовать ресурсы Yandex Cloud при заказе узлов для [NodeGroup](/modules/node-manager/cr.html#nodegroup).

Функции модуля `cloud-provider-yandex`:

- Управление ресурсами Yandex Cloud через `cloud-controller-manager`:
  - создаёт сетевые маршруты для сети `PodNetwork` на стороне Yandex Cloud;
  - создаёт Network Load Balancer и целевые группы для Service с типом LoadBalancer;
  - актуализирует метаданные инстансов и узлов Kubernetes и удаляет из Kubernetes узлы, которых больше нет в Yandex Cloud.
- Заказ дисков через CSI-драйвер Yandex (`yandex.csi.flant.com`) и создание StorageClass для типов дисков Yandex Cloud, чтобы из кластера можно было заказывать PersistentVolume.
- Заказ базовой инфраструктуры и CloudPermanent-узлов с помощью [Terraform/OpenTofu-провайдера](/products/kubernetes-platform/documentation/v1/architecture/cluster-and-infrastructure/cloud-providers/cloud-provider-yandex.html#взаимодействия-модуля) `terraform-provider-yandex`.
- Заказ CloudEphemeral-узлов через Machine Controller Manager (MCM) или Cluster API (CAPI). Параметры виртуальных машин задаются в ресурсе [YandexInstanceClass](/modules/cloud-provider-yandex/cr.html#yandexinstanceclass).
- Регистрация в модуле [`node-manager`](/modules/node-manager/), чтобы [YandexInstanceClass](/modules/cloud-provider-yandex/cr.html#yandexinstanceclass) можно было указывать при описании [NodeGroup](/modules/node-manager/cr.html#nodegroup).
- Автоматическое включение CNI для новых кластеров. Начиная с Deckhouse Platform 1.76 по умолчанию используется [`cni-cilium`](/modules/cni-cilium/).

{% alert level="warning" %}
Если кластер был установлен со схемой [YandexClusterConfiguration](/modules/cloud-provider-yandex/cluster_configuration.html#yandexclusterconfiguration), необходима миграция на конфигурацию через ModuleConfig.
Пока миграция не выполнена, срабатывает [алерт `D8CloudProviderYandexCloudMigrationPending`](/products/kubernetes-platform/documentation/v1/reference/alerts.html#cloud-provider-yandex-d8cloudprovideryandexcloudmigrationpending), а обновление Deckhouse Platform может блокироваться.

Порядок миграции описан в разделе [«Как мигрировать облачный провайдер на конфигурацию через ModuleConfig»](/products/kubernetes-platform/documentation/v1/faq.html#как-мигрировать-облачный-провайдер-на-конфигурацию-через-modulec).
{% endalert %}

{% alert level="warning" %}
Модуль находится в процессе миграции управления CloudEphemeral-узлами с Machine Controller Manager (MCM) на Cluster API (CAPI). Существующие [NodeGroup](/modules/node-manager/cr.html#nodegroup) продолжают использовать MCM, а новые по умолчанию создаются с использованием CAPI. Порядок миграции существующих групп описан в разделе [«Как мигрировать группы узлов на Cluster API (CAPI)»](/products/kubernetes-platform/documentation/v1/faq.html#как-мигрировать-группы-узлов-на-cluster-api-capi).
{% endalert %}
