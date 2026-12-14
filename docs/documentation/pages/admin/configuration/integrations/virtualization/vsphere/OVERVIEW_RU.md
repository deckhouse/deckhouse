---
title: Интеграция с VMware vSphere
permalink: ru/admin/integrations/virtualization/vsphere/overview.html
lang: ru
---

Deckhouse Platform интегрируется с инфраструктурой VMware vSphere. Характеристики виртуальных машин, создаваемых в составе кластера, описывает ресурс [VsphereInstanceClass](/modules/cloud-provider-vsphere/cr.html#vsphereinstanceclass), а параметры облачной инфраструктуры кластера задаёт ресурс [VsphereClusterConfiguration](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration).

Основные возможности:

- Заказ и удаление виртуальных машин через vCenter API. Как это работает для разных типов узлов, описано в разделе [«Управление ресурсами vSphere»](node-management.html#управление-ресурсами-vsphere).
- Размещение узлов кластера в нескольких объектах Cluster ([`zones`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-zones)) одного Datacenter ([`region`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-region)).
- Использование шаблонов виртуальных машин с `cloud-init`. Требования к образу и подготовка шаблона описаны в разделе [«Подключение и авторизация в VMware vSphere»](authorization.html#подготовка-образа-виртуальной-машины).
- Поддержка сетей с DHCP, статической адресацией и дополнительными интерфейсами. Схема размещения ресурсов приведена в разделе [«Standard»](layout.html#standard).
- Работа с хранилищем. Порядок заказа корневых дисков и томов PersistentVolume на базе Datastore и дисков CNS описан на странице [«Хранилище и балансировка нагрузки»](load-balancing-and-storage.html).
- Поддержка механизмов балансировки входящего трафика. Доступные варианты описаны на странице [«Хранилище и балансировка нагрузки»](load-balancing-and-storage.html):
  - через внешние балансировщики;
  - через MetalLB в режимах L2 и BGP;
  - через NSX-T.
