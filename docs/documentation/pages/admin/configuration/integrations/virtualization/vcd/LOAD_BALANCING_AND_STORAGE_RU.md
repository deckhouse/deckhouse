---
title: Хранилище и балансировка нагрузки в VMware Cloud Director
permalink: ru/admin/integrations/virtualization/vcd/load-balancing-and-storage.html
lang: ru
---

## Использование хранилища

* VCD поддерживает CSI. Диски создаются как VCD Independent Disks.
* Guest property `disk.EnableUUID` должно быть разрешено для используемых шаблонов виртуальных машин.
* Deckhouse Platform поддерживает изменение размера дисков с версии v1.59.1.

Имя StorageClass'а, который будет использоваться в кластере по умолчанию, можно настроить (параметр [default](/modules/cloud-provider-vcd/configuration.html#parameters-storageclass-default)) и отфильтровать ненужные StorageClass'ы (параметр [exclude](/modules/cloud-provider-vcd/configuration.html#parameters-storageclass-exclude)).

## Использование балансировщика нагрузки

Deckhouse Platform создаёт балансировщики нагрузки для ресурсов Service с типом `LoadBalancer` в VMware Cloud Director (VCD). Для балансировки используется VMware NSX Advanced Load Balancer (Avi Networks).

Балансировка нагрузки доступна только при использовании NSX-T и должна быть включена на Edge Gateway.

Deckhouse Platform раз в час проверяет состояние балансировки на Edge Gateway и автоматически обнаруживает её включение после создания кластера.

Для каждого порта Service платформа создаёт связку Pool + Virtual Service. Если используется файрвол, разрешите трафик на внешний IP-адрес балансировщика и соответствующие порты.

### Использование UDP-портов

UDP-порты поддерживаются при использовании нового набора компонентов VCD и API версии `37.2` или выше. Чтобы использовать UDP, задайте значение `UDP` в параметре [`spec.ports[].protocol`](https://kubernetes.io/docs/reference/kubernetes-api/core/service-v1/#ServicePort) ресурса Service.

### Сохранение IP-адресов клиентов

При использовании нового набора компонентов VCD и API версии `37.2` или выше платформа поддерживает прозрачный режим балансировки (IP Transparency), в котором IP-адреса клиентов сохраняются при передаче трафика к узлам.

Чтобы настроить сохранение IP-адресов клиентов:

1. Включите прозрачный режим на Edge Gateway.
1. Убедитесь, что учётная запись для доступа к VCD имеет права на просмотр, создание, изменение и удаление групп файрвола NSX-T на используемом Edge Gateway.
1. Добавьте к ресурсу Service аннотацию `vcd.cpi.flant.com/preserve-client-ip` со значением `"true"`.
1. Задайте параметру [`spec.externalTrafficPolicy`](../../../configuration/network/other/bpflb.html) ресурса Service значение `Local`, чтобы сохранить IP-адреса клиентов при передаче трафика от узлов к приложению.

{% alert level="warning" %}
При значении `Local` параметра [`externalTrafficPolicy`](../../../configuration/network/other/bpflb.html) узлы без целевой рабочей нагрузки отбрасывают трафик. Для UDP платформа не создаёт проверки работоспособности, поэтому разместите целевую рабочую нагрузку на всех worker-узлах, которые включены в балансировку.
{% endalert %}

Чтобы отключить прозрачный режим для Service, удалите аннотацию или задайте ей значение `"false"`.

### Назначение внешнего IP-адреса

Чтобы задать предопределённый внешний IP-адрес балансировщика VCD, добавьте к ресурсу Service аннотацию `vcd.cpi.flant.com/load-balancer-ip`. Если заданы и эта аннотация, и параметр [`spec.loadBalancerIP`](https://kubernetes.io/docs/reference/kubernetes-api/core/service-v1/#ServiceSpec), приоритет имеет непустое значение аннотации. Параметр [`spec.loadBalancerIP`](https://kubernetes.io/docs/reference/kubernetes-api/core/service-v1/#ServiceSpec) поддерживается для совместимости.

Пример Service для перенаправления трафика с `192.0.2.10:443` на порт `8443` рабочей нагрузки с лейблом `app: example`:

```yaml
apiVersion: v1
kind: Service
metadata:
  name: example
  annotations:
    vcd.cpi.flant.com/load-balancer-ip: "192.0.2.10"
spec:
  type: LoadBalancer
  selector:
    app: example
  ports:
    - name: https
      port: 443
      targetPort: 8443
```
