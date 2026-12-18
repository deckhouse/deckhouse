---
title: Управление узлами в VMware Cloud Director
permalink: ru/admin/integrations/virtualization/vcd/node-management.html
lang: ru
---

Количество и параметры процесса заказа машин в облаке настраиваются в кастомном ресурсе [NodeGroup](/modules/node-manager/cr.html#nodegroup), в котором также указывается название используемого для этой [группы узлов](../../../../glossary.html#node-group) [инстанс-класса](../../../../glossary.html#instance-class) (параметр `cloudInstances.classReference`). Инстанс-класс для cloud-провайдера VCD — это кастомный ресурс [VCDInstanceClass](/modules/cloud-provider-vcd/cr.html#vcdinstanceclass), в котором указываются конкретные параметры самих машин.

Ниже представлен пример конфигурации VCDInstanceClass для эфемерных узлов cloud-провайдера VMware Cloud Director.

## Пример конфигурации кастомного ресурса VCDInstanceClass

```yaml
apiVersion: deckhouse.io/v1
kind: VCDInstanceClass
metadata:
  name: test
spec:
  rootDiskSizeGb: 90
  sizingPolicy: payg-4-8
  storageProfile: SSD-dc1-pub1-cl1
  template: MyOrg/Linux/ubuntu2204-cloud-ova
```

## Подключение узлов к дополнительным сетям

Чтобы подключить узлы группы с типом `CloudEphemeral` к дополнительным сетям, задайте параметр [`spec.additionalNetworks`](/modules/cloud-provider-vcd/cr.html#vcdinstanceclass-v1-spec-additionalnetworks) в ресурсе [VCDInstanceClass](/modules/cloud-provider-vcd/cr.html#vcdinstanceclass), на который ссылается параметр [`cloudInstances.classReference`](/modules/node-manager/cr.html#nodegroup-v1-spec-cloudinstances-classreference) группы.

Например, можно подключить к [frontend-узлам](/products/kubernetes-platform/documentation/v1/glossary.html#frontend-node) отдельную сеть для пулов IP-адресов [MetalLB](/modules/metallb/).

Сети должны существовать заранее в виртуальном дата-центре организации. Для получения IP-адресов на новых сетевых интерфейсах Deckhouse Platform использует DHCP, который должен быть доступен в дополнительных сетях. Если параметр [`additionalNetworks`](/modules/cloud-provider-vcd/cr.html#vcdinstanceclass-v1-spec-additionalnetworks) не задан, Deckhouse Platform подключает виртуальные машины (ВМ) узлов только к основной сети.

Пример [VCDInstanceClass](/modules/cloud-provider-vcd/cr.html#vcdinstanceclass) для подключения ВМ узлов к сети `additional-network` в дополнение к основной сети:

{% offtopic title="Пример VCDInstanceClass с дополнительной сетью" %}

```yaml
apiVersion: deckhouse.io/v1
kind: VCDInstanceClass
metadata:
  name: additional-networks
spec:
  storageProfile: SSD-dc1-pub1-cl1
  template: MyOrg/Linux/ubuntu2204-cloud-ova
  additionalNetworks:
    - additional-network
```

{% endofftopic %}

{% alert level="warning" %}
Изменение параметра [`additionalNetworks`](/modules/cloud-provider-vcd/cr.html#vcdinstanceclass-v1-spec-additionalnetworks) приводит к пересозданию узлов во всех [группах узлов](/modules/node-manager/cr.html#nodegroup) с типом `CloudEphemeral`, использующих этот [VCDInstanceClass](/modules/cloud-provider-vcd/cr.html#vcdinstanceclass).
{% endalert %}
