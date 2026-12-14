---
title: Схемы размещения VMware vSphere
permalink: ru/admin/integrations/virtualization/vsphere/layout.html
lang: ru
---

## Standard

Схема Standard предназначена для размещения кластера внутри инфраструктуры vSphere с возможностью управления ресурсами, сетями и хранилищем.

Особенности:

- Использование vSphere Datacenter в качестве региона ([`region`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-region));
- Использование vSphere Cluster в качестве зоны ([`zones`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-zones));
- Поддержка нескольких зон и размещения узлов по зонам;
- Использование различных Datastore для дисков и томов;
- Поддержка подключения сетей, включая дополнительную сетевую изоляцию (например, MetalLB + BGP).

![Схема размещения Standard в vSphere](../../../../images/cloud-provider-vsphere/vsphere-standard.png)
<!--- Исходник: https://www.figma.com/design/T3ycFB7P6vZIL359UJAm7g/%D0%98%D0%BA%D0%BE%D0%BD%D0%BA%D0%B8-%D0%B8-%D1%81%D1%85%D0%B5%D0%BC%D1%8B?node-id=995-11345&t=Qb5yyWumzPiTBtfL-0 --->

Пример конфигурации:

```yaml
apiVersion: deckhouse.io/v1
kind: VsphereClusterConfiguration
layout: Standard
provider:
  server: '<SERVER>'
  username: '<USERNAME>@<DOMAIN>'
  password: '<PASSWORD>'
vmFolderPath: dev
internalNetworkCIDR: 192.168.199.0/24
regionTagCategory: k8s-region
zoneTagCategory: k8s-zone
region: X1
masterNodeGroup:
  replicas: 1
  zones:
    - ru-central1-a
    - ru-central1-b
  instanceClass:
    numCPUs: 4
    memory: 8192
    template: dev/golden_image
    datastore: dev/lun_1
    mainNetwork: net3-k8s
nodeGroups:
  - name: khm
    replicas: 1
    zones:
      - ru-central1-a
    instanceClass:
      numCPUs: 4
      memory: 8192
      template: dev/golden_image
      datastore: dev/lun_1
      mainNetwork: net3-k8s
sshPublicKey: "<SSH_PUBLIC_KEY>"
zones:
  - ru-central1-a
  - ru-central1-b
```

Обязательные параметры [ресурса VsphereClusterConfiguration](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration):

- `layout` задаёт название схемы размещения. Поддерживается только `Standard`;
- `provider` задаёт параметры подключения к vCenter;
- `region` задаёт тег, присвоенный объекту Datacenter;
- `zoneTagCategory` и `regionTagCategory` задают категории тегов, по которым распознаются регионы и зоны;
- `zones` задаёт список зон, доступных для размещения узлов;
- `masterNodeGroup` задаёт параметры группы master-узлов;
- `vmFolderPath` задаёт путь до директории, в которой будут размещаться виртуальные машины кластера;
- `sshPublicKey` задаёт публичный SSH-ключ для доступа к узлам.

Параметр [`internalNetworkCIDR`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-internalnetworkcidr) обязателен для групп узлов типа `CloudPermanent` из секции [`nodeGroups`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nodegroups) и при настройке дополнительных сетей master-узлов через [`masterNodeGroup.instanceClass.additionalNetworks`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-masternodegroup-instanceclass-additionalnetworks).
Укажите адрес подсети, например `192.168.199.0/24`.

{% alert level="info" %}
Datastore с тегом зоны должен быть подключён ко всем хостам ESXi этой зоны. Если Datastore доступен из нескольких зон, назначьте ему теги всех этих зон.
{% endalert %}
