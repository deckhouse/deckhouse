---
title: Интеграция с облаком встроенной виртуализации
permalink: ru/admin/integrations/virtualization/dvp/services.html
lang: ru
---

Deckhouse Platform интегрируется с инфраструктурой встроенной виртуализации и использует ресурсы [DVPInstanceClass](/modules/cloud-provider-dvp/cr.html#dvpinstanceclass) для описания характеристик виртуальных машин, создаваемых в составе кластера.

Основные возможности:

- Управление ресурсами виртуализации через модуль `cloud-controller-manager`;
- Заказ дисков с использованием компонента CSI storage;
- Интеграция с модулем [`node-manager`](/modules/node-manager/) для поддержки DVPInstanceClass при описании [NodeGroup](/modules/node-manager/cr.html#nodegroup).

{% alert level="info" %}
Интеграция с виртуализацией включается автоматически для всех [облачных кластеров](../../../../glossary.html#cloud-cluster), развёрнутых во встроенной виртуализации.
Дополнительная настройка не требуется.
{% endalert %}

## Балансировщики нагрузки

Чтобы создать балансировщик нагрузки, создайте в дочернем кластере Service с типом `LoadBalancer`. Модуль [`cloud-provider-dvp`](/modules/cloud-provider-dvp/) передаёт его параметры в родительский кластер. Контроллер [`cloud-controller-manager`](/products/kubernetes-platform/documentation/v1/architecture/cluster-and-infrastructure/cloud-providers/cloud-provider-dvp.html#взаимодействия-модуля) создаёт в родительском кластере Service с типом `LoadBalancer` или ресурс [ServiceWithHealthchecks](/modules/service-with-healthchecks/cr.html), который создаёт такой Service. Service в родительском кластере направляет трафик на узлы дочернего кластера.

Ресурсы балансировщика создаются в неймспейсе родительского кластера, заданном параметром [`provider.parameters.namespace`](/modules/cloud-provider-dvp/configuration.html#parameters-provider-parameters-namespace) модуля `cloud-provider-dvp`.

Если в родительском кластере включён модуль [`service-with-healthchecks`](/modules/service-with-healthchecks/) и доступен API ресурса [ServiceWithHealthchecks](/modules/service-with-healthchecks/cr.html), провайдер создаёт ServiceWithHealthchecks. Контроллер модуля создаёт Service с типом `LoadBalancer` и тем же именем. Для TCP-портов он настраивает проверки соответствующих портов NodePort дочернего кластера.

Если API ServiceWithHealthchecks недоступен, провайдер создаёт Service с типом `LoadBalancer` напрямую.

### Включение проверок доступности

Выполняйте следующие действия в контексте родительского кластера.

1. [Включите модуль `service-with-healthchecks`](/modules/service-with-healthchecks/configuration.html#enable).

1. Проверьте, что API ServiceWithHealthchecks доступен:

   ```shell
   d8 k api-resources --api-group=network.deckhouse.io -o name | grep '^servicewithhealthchecks\.'
   ```

   Пример вывода:

   <!-- markdownlint-disable MD031 -->
   ```console
   servicewithhealthchecks.network.deckhouse.io
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

   Требования к [сетевой политике](../../../../glossary.html#network-policy) и правам для ServiceWithHealthchecks описаны в [справочнике ресурса](/modules/service-with-healthchecks/cr.html#servicewithhealthchecks-v1alpha1-spec).

### Создание балансировщика нагрузки

Настройте модуль [`metallb`](/modules/metallb/) в родительском кластере и подготовьте манифест Service для дочернего кластера. Выберите вкладку, соответствующую режиму работы `metallb`.

{% tabs dvp-load-balancer-mode %}
{% tab "L2 LoadBalancer" %}

В родительском кластере [настройте режим L2 LoadBalancer](/modules/metallb/examples.html#пример-использования-metallb-в-режиме-l2-loadbalancer) и создайте [MetalLoadBalancerClass](/modules/metallb/cr.html#metalloadbalancerclass) с именем `ingress`. В манифесте Service дочернего кластера укажите это имя в параметре `spec.loadBalancerClass`, как в примере ниже.

{% endtab %}
{% tab "BGP LoadBalancer" %}

В родительском кластере [настройте режим BGP LoadBalancer](/modules/metallb/examples.html#пример-использования-metallb-в-режиме-bgp-loadbalancer). Чтобы Service обслуживал контроллер MetalLB в режиме BGP LoadBalancer, не задавайте параметр `spec.loadBalancerClass` в манифесте Service дочернего кластера.

{% endtab %}
{% tab "L2 и BGP одновременно" %}

В родительском кластере [настройте оба режима](/modules/metallb/examples.html#пример-одновременного-использования-режимов-l2-loadbalancer-и-bgp-loadbalancer). У всех [MetalLoadBalancerClass](/modules/metallb/cr.html#metalloadbalancerclass) задайте параметр [`spec.isDefault`](/modules/metallb/cr.html#metalloadbalancerclass-v1alpha1-spec-isdefault) в значении `false`.

Чтобы Service обслуживал контроллер MetalLB в режиме L2 LoadBalancer, укажите в параметре [`spec.loadBalancerClass`](/modules/metallb/examples.html#пример-использования-metallb-в-режиме-l2-loadbalancer) Service дочернего кластера имя MetalLoadBalancerClass (пример манифеста — ниже).

Чтобы Service обслуживал контроллер MetalLB в режиме BGP LoadBalancer, не задавайте параметр `spec.loadBalancerClass` в манифесте Service дочернего кластера. В аннотации [`network.deckhouse.io/load-balancer-pool`](/modules/metallb/examples.html#назначение-пула-ip-адресов-для-service-в-режиме-bgp-loadbalancer) укажите имя [MetalLoadBalancerPool](/modules/metallb/cr.html#metalloadbalancerpool) родительского кластера.

{% endtab %}
{% endtabs %}

Подготовьте манифест Service для дочернего кластера с учётом выбранного режима:

```yaml
apiVersion: v1
kind: Service
metadata:
  name: <SERVICE_NAME>
  namespace: <SERVICE_NAMESPACE>
spec:
  type: LoadBalancer
  loadBalancerClass: ingress
  selector:
    app: web
  ports:
    - name: http
      port: 80
      targetPort: 8080
```

Замените `<SERVICE_NAME>` на имя Service, `<SERVICE_NAMESPACE>` на его неймспейс, а `<SERVICE_MANIFEST>` на путь к манифесту.

{% alert level="info" %}
Параметр [`spec.loadBalancerClass`](https://kubernetes.io/docs/concepts/services-networking/service/#load-balancer-class) нельзя изменить после создания Service. Укажите класс в манифесте до его применения.
{% endalert %}

Переключитесь на контекст дочернего кластера и примените манифест:

```shell
d8 k -n <SERVICE_NAMESPACE> apply -f <SERVICE_MANIFEST>
```

Пример вывода:

<!-- markdownlint-disable MD031 -->
```console
service/<SERVICE_NAME> created
```
{: .nowrap-default }
<!-- markdownlint-enable MD031 -->

Проверьте состояние Service в контексте дочернего кластера:

```shell
d8 k -n <SERVICE_NAMESPACE> get svc <SERVICE_NAME>
```

Пример вывода до назначения внешнего IP-адреса:

<!-- markdownlint-disable MD031 -->
```console
NAME             TYPE           CLUSTER-IP     EXTERNAL-IP   PORT(S)               AGE
<SERVICE_NAME>   LoadBalancer   <CLUSTER_IP>   <pending>     80:3<NODE_PORT>/TCP   10s
```
{: .nowrap-default }
<!-- markdownlint-enable MD031 -->

В выводе `<CLUSTER_IP>` и `<NODE_PORT>` указаны значения, которые назначает кластер.

### Включение проверок для существующего балансировщика

Включение модуля [`service-with-healthchecks`](/modules/service-with-healthchecks/) не заменяет уже созданный Service балансировщика ресурсом [ServiceWithHealthchecks](/modules/service-with-healthchecks/cr.html). Чтобы включить проверки для этого Service, выполните следующие шаги. В командах ниже замените `<PARENT_NAMESPACE>` на неймспейс, заданный параметром [`provider.parameters.namespace`](/modules/cloud-provider-dvp/configuration.html#parameters-provider-parameters-namespace), а `<LOAD_BALANCER_NAME>` на имя Service балансировщика в родительском кластере.

1. Включите [проверки доступности](#включение-проверок-доступности) в родительском кластере.

   После включения модуля подождите несколько минут перед пересозданием Service. В течение этого времени провайдер может использовать сохранённый результат проверки доступности API.

1. Переключитесь на контекст дочернего кластера и подготовьте актуальный исходный манифест Service.

   В командах ниже замените `<SERVICE_NAMESPACE>` на неймспейс Service в дочернем кластере, `<SERVICE_NAME>` на его имя, а `<SERVICE_MANIFEST>` на путь к исходному манифесту этого Service.

1. Удалите Service по имени и создайте его из исходного манифеста в контексте дочернего кластера:

   {% alert level="warning" %}
   При пересоздании Service в дочернем кластере Service балансировщика в родительском кластере также будет пересоздан. Доступ через балансировщик прервётся, а внешний IP-адрес может измениться. Выполните операцию в период, когда перерыв в доступе допустим.
   {% endalert %}

   ```shell
   d8 k -n <SERVICE_NAMESPACE> delete service <SERVICE_NAME>
   d8 k -n <SERVICE_NAMESPACE> apply -f <SERVICE_MANIFEST>
   ```

   Пример вывода:

   <!-- markdownlint-disable MD031 -->
   ```console
   service "<SERVICE_NAME>" deleted
   service/<SERVICE_NAME> created
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

1. Переключитесь на контекст родительского кластера и проверьте наличие ServiceWithHealthchecks:

   ```shell
   d8 k -n <PARENT_NAMESPACE> get servicewithhealthchecks
   ```

   Пример вывода:

   <!-- markdownlint-disable MD031 -->
   ```console
   NAME                  TYPE         READY     CLUSTERIP     EXTERNALIP   PORTS   AGE
   <LOAD_BALANCER_NAME>  LoadBalancer <READY>    <CLUSTER_IP>  <pending>     80      20s
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

   ServiceWithHealthchecks и созданный им Service имеют одинаковое имя. Провайдер формирует имя ресурса из UID Service дочернего кластера.

### Проверка назначения внешнего IP-адреса

Если внешний IP-адрес не назначен, переключитесь на контекст родительского кластера и проверьте Service балансировщика.

1. Если API [ServiceWithHealthchecks](/modules/service-with-healthchecks/cr.html) доступен, проверьте наличие ресурса:

   ```shell
   d8 k -n <PARENT_NAMESPACE> get servicewithhealthchecks <LOAD_BALANCER_NAME>
   ```

   Пример вывода:

   <!-- markdownlint-disable MD031 -->
   ```console
   NAME                  TYPE         READY     CLUSTERIP     EXTERNALIP   PORTS   AGE
   <LOAD_BALANCER_NAME>  LoadBalancer <READY>    <CLUSTER_IP>  <pending>     80      20s
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

   Если ресурса нет, балансировщик создан как обычный Service или API был недоступен в момент его создания.

1. Выведите Service балансировщика:

   ```shell
   d8 k -n <PARENT_NAMESPACE> get svc <LOAD_BALANCER_NAME>
   ```

   Пример вывода:

   <!-- markdownlint-disable MD031 -->
   ```console
   NAME                  TYPE           CLUSTER-IP      EXTERNAL-IP   PORT(S)             AGE
   <LOAD_BALANCER_NAME>  LoadBalancer   <CLUSTER_IP>    <pending>     80:3<NODE_PORT>/TCP  2m
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

1. Проверьте параметр `spec.loadBalancerClass` у Service:

   ```shell
   d8 k -n <PARENT_NAMESPACE> get svc <LOAD_BALANCER_NAME> -o jsonpath='{.spec.loadBalancerClass}{"\n"}'
   ```

   Пример вывода:

   <!-- markdownlint-disable MD031 -->
   ```console
   ingress
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

   Если используется режим [L2 LoadBalancer](/modules/metallb/examples.html#пример-использования-metallb-в-режиме-l2-loadbalancer) и команда ничего не вывела, проверьте, задан ли класс в Service дочернего кластера или выбран ли [MetalLoadBalancerClass по умолчанию](/modules/metallb/cr.html#metalloadbalancerclass-v1alpha1-spec-isdefault) в родительском кластере. В режиме [BGP LoadBalancer](/modules/metallb/examples.html#пример-использования-metallb-в-режиме-bgp-loadbalancer) пустое значение ожидаемо. Параметр `spec.loadBalancerClass` нельзя изменить после создания Service. Чтобы задать другой класс, пересоздайте Service в дочернем кластере.

1. Выведите события Service:

   ```shell
   d8 k -n <PARENT_NAMESPACE> get events --field-selector involvedObject.name=<LOAD_BALANCER_NAME>
   ```

   Пример вывода:

   <!-- markdownlint-disable MD031 -->
   ```console
   LAST SEEN   TYPE      REASON      OBJECT                          MESSAGE
   <TIME>      <TYPE>    <REASON>    service/<LOAD_BALANCER_NAME>    <EVENT_MESSAGE>
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

### Проверка состояния ServiceWithHealthchecks

Если внешний IP-адрес назначен, но балансировщик не направляет запросы к рабочей нагрузке, проверьте результаты проверок в ресурсе [ServiceWithHealthchecks](/modules/service-with-healthchecks/cr.html) родительского кластера. Выполняйте команды этого раздела в контексте родительского кластера.

1. Выведите состояние проверок для каждого эндпоинта:

   ```shell
   d8 k -n <PARENT_NAMESPACE> get servicewithhealthchecks <LOAD_BALANCER_NAME> -o jsonpath='{range .status.endpointStatuses[*]}{.podName}{"\t"}{.ready}{"\t"}{.probesSuccessful}{"\t"}{.failedProbes}{"\n"}{end}'
   ```

   Пример вывода:

   <!-- markdownlint-disable MD031 -->
   ```console
   <POD_NAME>   true   false   [<FAILED_PROBE>]
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

   Результаты показывают состояние каждого эндпоинта:

   - `probesSuccessful` показывает, прошли ли все проверки.
   - `failedProbes` содержит проверки, которые завершились ошибкой.
   - `ready` показывает готовность эндпоинта с учётом стандартной проверки готовности и проверок ServiceWithHealthchecks.

   Описание полей приведено в [справочнике ресурса ServiceWithHealthchecks](/modules/service-with-healthchecks/cr.html#servicewithhealthchecks-v1alpha1-status-endpointstatuses).

1. Выведите количество всех эндпоинтов и количество готовых эндпоинтов:

   ```shell
   d8 k -n <PARENT_NAMESPACE> get servicewithhealthchecks <LOAD_BALANCER_NAME> -o jsonpath='{.status.healthcheckCondition.endpoints}{"\t"}{.status.healthcheckCondition.readyEndpoints}{"\n"}'
   ```

   Пример вывода:

   <!-- markdownlint-disable MD031 -->
   ```console
   3   2
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

   Первое значение показывает общее количество эндпоинтов. Второе значение показывает количество готовых эндпоинтов. Если эти значения различаются, проверьте доступность портов NodePort и [сетевую политику балансировщика](#сетевая-политика-балансировщика).

### Сетевая политика балансировщика

Если параметр [`provider.parameters.networkPolicy`](/modules/cloud-provider-dvp/configuration.html#parameters-provider-parameters-networkpolicy) имеет значение `Isolated`, родительский кластер ограничивает входящий трафик к виртуальным машинам дочернего кластера. `cloud-controller-manager` создаёт для каждого балансировщика [NetworkPolicy](../../../configuration/network/policy/kubernetes_networkpolicy.html) в неймспейсе родительского кластера.

1. Переключитесь на контекст дочернего кластера и проверьте значение параметра сетевой политики модуля `cloud-provider-dvp`:

   ```shell
   d8 k get moduleconfig cloud-provider-dvp -o jsonpath='{.spec.settings.provider.parameters.networkPolicy}{"\n"}'
   ```

   Пример вывода:

   <!-- markdownlint-disable MD031 -->
   ```console
   Isolated
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

1. Получите UID исходного Service в дочернем кластере:

   ```shell
   d8 k -n <SERVICE_NAMESPACE> get svc <SERVICE_NAME> -o jsonpath='{.metadata.uid}{"\n"}'
   ```

   Пример вывода:

   <!-- markdownlint-disable MD031 -->
   ```console
   <SERVICE_UID>
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

1. Переключитесь на контекст родительского кластера и выведите NetworkPolicy балансировщика:

   ```shell
   d8 k -n <PARENT_NAMESPACE> get networkpolicy lb-<SERVICE_UID>
   ```

   Пример вывода:

   <!-- markdownlint-disable MD031 -->
   ```console
   NAME                 POD-SELECTOR   AGE
   lb-<SERVICE_UID>     <SELECTOR>     5m
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

   Провайдер обновляет NetworkPolicy при изменении балансировщика и удаляет её вместе с ресурсами балансировщика.
