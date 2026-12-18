---
title: "ALB средствами Kubernetes Gateway API"
permalink: ru/admin/configuration/network/ingress/alb/alb-gateway-api.html
description: "Публикация приложений с помощью Kubernetes Gateway API."
lang: ru
extractedLinksMax: 0
relatedLinks:
  - title: "Миграция с ingress-nginx на alb"
    url: migration.html
  - title: "Публикация приложений средствами Kubernetes Gateway API"
    url: ../../../../../user/network/ingress/alb/gateway-api.html
  - title: "Балансировка входящего трафика"
    url: ../
  - title: "Документация модуля alb"
    url: /modules/alb/
---

Для реализации прикладного балансировщика нагрузки (Application Load Balancer, [ALB](../../../../../glossary.html#alb)) средствами [Kubernetes Gateway API](https://kubernetes.io/docs/concepts/services-networking/gateway/) используется модуль [`alb`](/modules/alb/).

Модуль `alb` реализует прикладной балансировщик нагрузки и позволяет публиковать приложения с помощью Kubernetes Gateway API. Он разворачивает и настраивает инфраструктуру для приёма и маршрутизации внешних запросов, а также проверяет пользовательскую конфигурацию Gateway API.

{% alert level="info" %}
ALB средствами Kubernetes Gateway API может использоваться в кластере совместно с ALB средствами Ingress NGINX Controller.
О совместном использовании с другими модулями и сторонними решениями читайте в разделе [«Совместное использование с другими модулями и сторонними решениями»](#совместное-использование-с-другими-модулями-и-сторонними-решениями).
{% endalert %}

## Обзор и схема

Модуль построен на Kubernetes Gateway API — API маршрутизации входящего трафика, расширяющий модель Ingress API. Объект [ClusterALBInstance](/modules/alb/cr.html#clusteralbinstance) или [ALBInstance](/modules/alb/cr.html#albinstance) создаёт управляемый [Gateway](https://gateway-api.sigs.k8s.io/reference/api-types/gateway/). К Gateway привязывается [ListenerSet](https://gateway-api.sigs.k8s.io/reference/api-types/listenerset/), который описывает обработчики входящих запросов. Маршруты направляют трафик к сервисам приложений.

![Схема прохождения трафика Gateway API](../../../../../images/network/ingress/alb/gateway-api-scheme.svg)

Модуль поддерживает:

- единый декларативный API для HTTP/HTTPS, gRPC, TCP, UDP и TLS passthrough;
- разделение ответственности между администратором кластера ([ClusterALBInstance](/modules/alb/cr.html#clusteralbinstance) или [ALBInstance](/modules/alb/cr.html#albinstance)), администратором неймспейса (ALBInstance и ListenerSet — hostname, TLS, порты) и разработчиками приложения (маршруты);
- обработку запросов: WAF на уровне маршрута, внешнюю аутентификацию, списки разрешённых IP-адресов, ограничение частоты запросов, закрепление сессии (session affinity), GeoIP, BackendTLSPolicy, Proxy Protocol и HTTP/3.

Kubernetes Gateway API и API Gateway — разные понятия. Kubernetes Gateway API — это набор ресурсов Kubernetes для описания маршрутизации трафика к приложениям. API Gateway — архитектурный компонент, предоставляющий единую точку входа к API приложений. Модуль `alb` реализует Kubernetes Gateway API.

Сравнение возможностей модулей `alb` и `ingress-nginx` приведено в разделе [«Сравнение возможностей модулей ingress-nginx и alb»](../#сравнение-возможностей-модулей-ingress-nginx-и-alb).

### Роли объектов

Gateway API разделяет ответственность между администраторами кластера и неймспейса и разработчиками приложений:

- Администратор кластера — управляет инфраструктурой приёма трафика через ClusterALBInstance или ALBInstance (общекластерный Gateway).
- Администратор неймспейса — управляет ALBInstance и ListenerSet (hostname, TLS, порты) в неймспейсе.
- Разработчики приложения — задают маршруты (HTTPRoute, GRPCRoute, TLSRoute, TCPRoute, UDPRoute).

### Зачем нужен ListenerSet

[ListenerSet](https://gateway-api.sigs.k8s.io/reference/api-types/listenerset/) — расширение Gateway API. Объект ListenerSet описывает системные и пользовательские обработчики трафика: имя хоста, режим TLS, порт и протокол. Каждый ListenerSet связывается с родительским Gateway через `spec.parentRef`. Затем к нему подключаются маршруты.

Каждый объект Gateway по умолчанию создаёт два обработчика: `d8-http` (порт `80`) и `d8-https` (порт `443`). Они предназначены для служебных целей — например, для проверки доступности шлюза или работы `cert-manager` (HTTP-01). Для публикации приложений эти обработчики использовать не рекомендуется. Используйте ListenerSet.

### ClusterALBInstance и ALBInstance {#clusteralbinstance-and-albinstance}

При создании управляемого объекта Gateway для публикации пользовательских приложений используются кастомные ресурсы [ClusterALBInstance](/modules/alb/cr.html#clusteralbinstance) (общекластерный объект) и [ALBInstance](/modules/alb/cr.html#albinstance) (объект в неймспейсе).

Особенности и разница между ними описаны в таблице:

| | ClusterALBInstance | ALBInstance |
| :--- | :--- | :--- |
| Назначение | Развёртывание общекластерного Gateway | Развёртывание Gateway в неймспейсе |
| Сценарии использования | - Общая точка входа ([общекластерный шлюз](../../../../../glossary.html#alb-managed-gateway)).<br> - Системный шлюз для публикации веб-интерфейсов служебных компонентов Deckhouse Platform и других модулей (может требоваться [«Действия перед включением и настройкой ALB в кластере»](#действия-перед-включением-и-настройкой-alb-в-кластере)).<br> - Платформенный шлюз | Отдельный шлюз для приложения или команды в выделенном неймспейсе |
| Поддерживаемые типы [инлета](../../../../../glossary.html#inlet) | [`LoadBalancer`](/modules/alb/cr.html#clusteralbinstance-v1alpha1-spec-inlet-loadbalancer), [`HostPort`](/modules/alb/cr.html#clusteralbinstance-v1alpha1-spec-inlet-hostport) | [`LoadBalancer`](/modules/alb/cr.html#albinstance-v1alpha1-spec-inlet-loadbalancer), [`ClusterIP`](/modules/alb/cr.html#albinstance-v1alpha1-spec-inlet-clusterip) |
| Реализация прокси | Envoy Proxy | Envoy Proxy |
| Тип развёртывания | DaemonSet | Deployment |
| Локализация объектов ListenerSet и маршрутов | В любом [пользовательском неймспейсе](../../../../../glossary.html#user-namespace) | В том же неймспейсе, что и объект ALBInstance (обязательно) |
| Права доступа | Администратор кластера | Администратор неймспейса |

После создания ClusterALBInstance или ALBInstance в кластере появляется управляемый объект Gateway (шлюз). При этом:

- Каждый объект Gateway обслуживается как минимум одним экземпляром Envoy Proxy.
- Трафик в него приходит через сервис с типом `LoadBalancer` или напрямую с использованием параметров [`HostPort`](/modules/alb/cr.html#clusteralbinstance-v1alpha1-spec-inlet-hostport).
- На один объект Gateway могут ссылаться несколько объектов ClusterALBInstance или ALBInstance через поле `gatewayName`. В этом случае они используют общий Gateway. Конфигурация инфраструктуры для приёма и обработки трафика при этом может различаться. Поле `gatewayName` можно рассматривать как аналог `ingressClass` для объектов [IngressNginxController](/modules/ingress-nginx/cr.html#ingressnginxcontroller). Итоговая конфигурация берётся из инстанса с наиболее ранним `creationTimestamp` (то есть созданного раньше остальных). У остальных инстансов в статусе устанавливается `conflictPorts: true`, а в `conflictPortsOwner` указывается имя «управляющего» инстанса.

### Валидация конфигурации

Помимо настройки инфраструктуры Gateway API выполняется проверка пользовательских настроек перед применением, чтобы не допустить конфликта. Это позволяет выявлять конфликты между одинаковыми обработчиками трафика в разных объектах ListenerSet, если они ссылаются на один и тот же объект Gateway.

## Инлеты

Инлет определяет, как внешний трафик попадает на Envoy Proxy, обслуживающий объект Gateway:

- [`LoadBalancer`](/modules/alb/cr.html#clusteralbinstance-v1alpha1-spec-inlet-loadbalancer) — приём трафика через сервис с типом `LoadBalancer` ([облачные провайдеры](../../../../../glossary.html#cloud-provider) или bare metal с MetalLB). Доступен и для ClusterALBInstance, и для ALBInstance.
- [`HostPort`](/modules/alb/cr.html#clusteralbinstance-v1alpha1-spec-inlet-hostport) — приём трафика на портах узлов без внешнего балансировщика. Доступен только для ClusterALBInstance.
- [`ClusterIP`](/modules/alb/cr.html#albinstance-v1alpha1-spec-inlet-clusterip) — приём трафика через сервис с типом `ClusterIP`, без внешней точки входа (например, для внутреннего трафика). Доступен только для ALBInstance.

Таблица соответствия типов инлета при миграции с `ingress-nginx` — в разделе [«Настройка инлета»](migration.html#inlet-configuration). Подробные примеры — в разделе [«Примеры для разных окружений»](#infrastructure-examples).

## Как настроить ALB

Публикация приложения предполагает включение модуля, создание управляемого Gateway, ListenerSet и маршрутов.

### Действия перед включением и настройкой ALB в кластере {#действия-перед-включением-и-настройкой-alb-в-кластере}

Перед включением и настройкой [ALB](../../../../../glossary.html#alb) в кластере Deckhouse Platform выполните следующее:

- Проверьте выполнение [требований](/modules/alb/configuration.html#требования) к работе модуля `alb`.
- Если нужно публиковать служебные домены — веб-интерфейсы [служебных компонентов Deckhouse Platform](../../../../../user/web/ui.html) и других модулей, — укажите глобальный параметр [`publicDomainTemplate`](../../../../../reference/api/global.html#parameters-modules-publicdomaintemplate). Без этого параметра системные объекты HTTPRoute, Gateway и ListenerSet для служебных доменов не будут работать корректно, и веб-интерфейсы не опубликуются. Если публикация служебных доменов не требуется, параметр можно не указывать. Подробности — в разделе [«Публикация служебных доменов»](#публикация-служебных-доменов).
- Проверьте совместимость версий API в разделе [«Совместно со сторонними реализациями Gateway API»](#alongside-third-party-gateway-api), если такие решения уже используются в кластере.
- На bare metal для инлета [`LoadBalancer`](/modules/alb/cr.html#clusteralbinstance-v1alpha1-spec-inlet-loadbalancer) подготовьте внешний балансировщик или модуль [`metallb`](/modules/metallb/). Инлет [`HostPort`](/modules/alb/cr.html#clusteralbinstance-v1alpha1-spec-inlet-hostport) доступен только для ClusterALBInstance и не требует MetalLB.

### Включение модуля и создание Gateway {#создание-управляемого-объекта-gateway}

Включите модуль `alb`, как описано в разделе [«Включение модуля»](/modules/alb/configuration.html#enable).

Создайте ClusterALBInstance или ALBInstance. Это приведёт к созданию и настройке управляемого объекта Gateway.

{% alert level="warning" %}
Ручная модификация объектов Gateway, управляемых модулем, не допускается.
{% endalert %}

{% tabs Примеры манифестов Gateway %}
{% tab "ClusterALBInstance" %}

Пример манифеста ClusterALBInstance для создания общекластерного шлюза:

```yaml
apiVersion: network.deckhouse.io/v1alpha1
kind: ClusterALBInstance
metadata:
  name: public-gw
spec:
  gatewayName: public-gw
  inlet:
    type: LoadBalancer
    loadBalancer: {}
```

{% endtab %}
{% tab "ALBInstance" %}

Пример минимальной рабочей конфигурации ALBInstance для публикации шлюза в неймспейсе:

```yaml
apiVersion: network.deckhouse.io/v1alpha1
kind: ALBInstance
metadata:
  name: app-gw
  namespace: prod
spec:
  gatewayName: app-gw
  inlet:
    type: LoadBalancer
    loadBalancer: {}
```

После перехода ALBInstance в состояние `Ready` создайте в том же неймспейсе объекты ListenerSet и HTTPRoute. Порядок их настройки и пример публикации приложения приведены в разделе [«Публикация приложения с ListenerSet и HTTPRoute»](../../../../../user/network/ingress/alb/gateway-api.html#publishing-with-listenerset-and-httproute).

{% endtab %}
{% endtabs %}

### Создание ListenerSet

Объект ListenerSet описывает системные и пользовательские обработчики трафика: имя хоста, режим TLS, порт и протокол. Каждый ListenerSet связывается с родительским Gateway через [`spec.parentRef`](https://gateway-api.sigs.k8s.io/guides/user-guides/listener-set/). Затем к нему подключаются маршруты.

Расположение объектов ListenerSet зависит от используемого типа объекта Gateway:

- Для ClusterALBInstance объекты ListenerSet могут располагаться в любом неймспейсе.
- Для ALBInstance объекты ListenerSet должны располагаться в том же неймспейсе, что и родительский ALBInstance.

В обоих случаях рекомендуется размещать ListenerSet в одном неймспейсе со связанными объектами HTTPRoute, GRPCRoute и TLSRoute. В этом случае дополнительные настройки, например создание [ReferenceGrant](https://gateway-api.sigs.k8s.io/reference/api-types/referencegrant/), не требуются.

В ListenerSet для HTTP/HTTPS указывайте порты `80` и `443`. Это порты слушателей Gateway API. Они не совпадают с параметрами [`hostPort.httpPort`](/modules/alb/cr.html#clusteralbinstance-v1alpha1-spec-inlet-hostport-httpport) и [`hostPort.httpsPort`](/modules/alb/cr.html#clusteralbinstance-v1alpha1-spec-inlet-hostport-httpsport) [инлета](../../../../../glossary.html#inlet) HostPort, которые задают порты на узле.

Объекты TCPRoute и UDPRoute, использующие TCP и UDP-порты из [`additionalPorts`](/modules/alb/cr.html#clusteralbinstance-v1alpha1-spec-inlet-additionalports), привязываются непосредственно к соответствующему слушателю объекта Gateway.

Пример манифеста ListenerSet для управления приёмом входящих HTTP и HTTPS-запросов через [общекластерный шлюз](../../../../../glossary.html#alb-managed-gateway):

```yaml
apiVersion: gateway.networking.k8s.io/v1
kind: ListenerSet
metadata:
  name: app-listeners
  namespace: prod
spec:
  parentRef:
    name: public-gw   # Имя общекластерного Gateway из status ClusterALBInstance.
    namespace: d8-alb
  listeners:
    - name: app-http
      port: 80 # В ListenerSet для HTTP указывайте порт 80. Это не параметр hostPort.httpPort инлета HostPort на узле.
      protocol: HTTP
      hostname: app.example.com
    - name: app-https
      port: 443 # В ListenerSet для HTTPS указывайте порт 443. Это не параметр hostPort.httpsPort инлета HostPort на узле.
      protocol: HTTPS
      hostname: app.example.com
      tls:
        mode: Terminate
        certificateRefs:
          - name: app-tls   # Наименование объекта Secret, содержащего необходимый TLS-сертификат.
            namespace: prod

```

### Создание маршрутов

Для маршрутизации входящих запросов используются следующие типы маршрутов:

- HTTPRoute — для маршрутизации HTTP/HTTPS/TLS запросов. Объекты HTTPRoute поддерживают расширенные настройки с помощью аннотаций, которые дополняют текущую спецификацию Gateway API.
- GRPCRoute — для маршрутизации gRPC-трафика.
- TLSRoute — для сквозной маршрутизации TLS-трафика.
- TCPRoute — для маршрутизации TCP-трафика. Для TCP-портов из [`additionalPorts`](/modules/alb/cr.html#clusteralbinstance-v1alpha1-spec-inlet-additionalports) объект TCPRoute привязывается напрямую к слушателю Gateway, а не к ListenerSet.
- UDPRoute — для маршрутизации UDP-трафика. Для UDP-портов из [`additionalPorts`](/modules/alb/cr.html#clusteralbinstance-v1alpha1-spec-inlet-additionalports) объект UDPRoute привязывается напрямую к слушателю Gateway, а не к ListenerSet.

Объекты HTTPRoute, GRPCRoute и TLSRoute привязываются к ListenerSet. TCPRoute и UDPRoute для TCP/UDP-портов из [`additionalPorts`](/modules/alb/cr.html#clusteralbinstance-v1alpha1-spec-inlet-additionalports) привязываются напрямую к слушателю объекта Gateway.

Пример создания HTTPRoute для HTTP и HTTPS-трафика и другие сценарии публикации — в разделе [«Публикация приложения с ListenerSet и HTTPRoute»](../../../../../user/network/ingress/alb/gateway-api.html#publishing-with-listenerset-and-httproute).

## Публикация служебных доменов {#публикация-служебных-доменов}

{% alert level="warning" %}
Если нужно публиковать служебные домены, укажите глобальный параметр [`publicDomainTemplate`](../../../../../reference/api/global.html#parameters-modules-publicdomaintemplate) — без него системные объекты HTTPRoute/Gateway/ListenerSet для служебных доменов не будут работать корректно, и веб-интерфейсы служебных компонентов Deckhouse Platform и других модулей не будут опубликованы. Если публикация служебных доменов не нужна, параметр можно не указывать.
{% endalert %}

Для предоставления доступа к служебным доменам кластера Deckhouse Platform укажите шлюз по умолчанию. Создайте ClusterALBInstance с нужным типом инлета и [настройками](/modules/alb/cr.html#clusteralbinstance) и установите для него параметр [`spec.defaultDeckhouseGateway: true`](/modules/alb/cr.html#clusteralbinstance-v1alpha1-spec-defaultdeckhousegateway).

Пример манифеста ClusterALBInstance с параметром `spec.defaultDeckhouseGateway: true`:

```yaml
apiVersion: network.deckhouse.io/v1alpha1
kind: ClusterALBInstance
metadata:
  name: public-gw
spec:
  gatewayName: public-gw
  defaultDeckhouseGateway: true
  inlet:
    type: LoadBalancer
    loadBalancer: {}
```

После применения изменений проверьте статус ClusterALBInstance:

```bash
d8 k get clusteralbinstances
```

ClusterALBInstance должен перейти в состояние `Ready` и создать [управляемый Gateway](../../../../../glossary.html#alb-managed-gateway). После этого в соответствующих [системных неймспейсах](../../../../../glossary.html#system-namespace) появятся ListenerSet и HTTPRoute.

{% alert level="info" %}
В настоящее время не все модули Deckhouse Platform доступны через Gateway API. Не отключайте модуль `ingress-nginx` и не удаляйте связанные с ним объекты, пока необходимые веб-интерфейсы не будут опубликованы через Gateway API и не пройдут проверку.
{% endalert %}

После настройки шлюза по умолчанию выполните следующую команду, чтобы увидеть, какие модули **уже** опубликовали служебные HTTPRoute через Gateway API в этом кластере. Команда показывает фактический список уже опубликованных маршрутов, а не полный перечень возможностей платформы:

```shell
d8 k get httproutes -A -l heritage=deckhouse -o json \
  | jq -r '
["MODULE","GATEWAY API SUPPORT"],
(.items
  | map(.metadata.labels.module // "UNKNOWN")
  | unique[]
  | ["d8-" + ., "yes"])
| @tsv
' \
  | column -t -s $'\t'
```

### Выбор шлюза Deckhouse Platform по умолчанию при использовании нескольких ClusterALBInstance

В кластере может быть одновременно несколько общекластерных Gateway, помеченных как шлюз по умолчанию (флаг [`spec.defaultDeckhouseGateway: true`](/modules/alb/cr.html#clusteralbinstance-v1alpha1-spec-defaultdeckhousegateway) в параметрах соответствующих ClusterALBInstance). В этом случае шлюзом по умолчанию становится Gateway, созданный объектом ClusterALBInstance с наиболее ранним `creationTimestamp` (то есть созданный раньше остальных).

Если ни один объект ClusterALBInstance не отмечен как шлюз по умолчанию, Deckhouse Platform допускает использование объекта Gateway, созданного модулем `alb` для инстанса ClusterALBInstance с именем `main`.

### Смена шлюза Deckhouse Platform по умолчанию

Если системные домены Deckhouse Platform необходимо перевести на обслуживание другим объектом Gateway, выполните следующие шаги:

1. Создайте новый объект ClusterALBInstance, описывающий необходимые настройки, и задайте в нём параметр [`spec.defaultDeckhouseGateway: true`](/modules/alb/cr.html#clusteralbinstance-v1alpha1-spec-defaultdeckhousegateway).
1. В текущем объекте ClusterALBInstance, который предоставляет шлюз Deckhouse Platform по умолчанию, задайте `spec.defaultDeckhouseGateway: false`.
1. Проверьте, что все системные объекты ListenerSet теперь ссылаются на новый объект Gateway в `spec.parentRef`.

## Примеры для разных окружений {#infrastructure-examples}

В этом разделе описаны приём трафика в разных окружениях и операции с уже развёрнутым [ALB](../../../../../glossary.html#alb). Полное описание полей кастомных ресурсов приведено в документации [ClusterALBInstance](/modules/alb/cr.html#clusteralbinstance) и [ALBInstance](/modules/alb/cr.html#albinstance). Дополнительные примеры — в [примерах модуля `alb`](/modules/alb/examples.html).

{% tabs Приём трафика %}
{% tab "Облачный провайдер" %}

Пример ClusterALBInstance с [инлетом](../../../../../glossary.html#inlet) [`LoadBalancer`](/modules/alb/cr.html#clusteralbinstance-v1alpha1-spec-inlet-loadbalancer) для [облачного провайдера](../../../../../glossary.html#cloud-provider):

```yaml
apiVersion: network.deckhouse.io/v1alpha1
kind: ClusterALBInstance
metadata:
  name: main
spec:
  gatewayName: public-gw
  inlet:
    type: LoadBalancer
    loadBalancer: {}
```

Чтобы настроить облачный балансировщик, укажите необходимые аннотации для создаваемого объекта Service типа LoadBalancer в параметре [`spec.inlet.loadBalancer.serviceAnnotations`](/modules/alb/cr.html#clusteralbinstance-v1alpha1-spec-inlet-loadbalancer-serviceannotations).
Пример использования Network Load Balancer ([NLB](../../../../../glossary.html#nlb)) в AWS:

```yaml
apiVersion: network.deckhouse.io/v1alpha1
kind: ClusterALBInstance
metadata:
  name: main
spec:
  gatewayName: public-gw
  inlet:
    type: LoadBalancer
    loadBalancer:
      serviceAnnotations:
        service.beta.kubernetes.io/aws-load-balancer-type: "nlb"
```

{% endtab %}
{% tab "Bare metal с MetalLB" %}

Чтобы принимать трафик на bare metal с помощью балансировщика MetalLB, включите модуль [`metallb`](/modules/metallb/) и создайте объект MetalLoadBalancerClass с пулом адресов. Разместите балансировщики MetalLB на тех же узлах, что и поды Envoy Proxy модуля `alb` (обычно [frontend-узлы](../../../../../glossary.html#frontend-node) с лейблом `node-role.deckhouse.io/frontend`):

```yaml
apiVersion: network.deckhouse.io/v1alpha1
kind: MetalLoadBalancerClass
metadata:
  name: alb
spec:
  addressPool:
    - 192.168.2.100-192.168.2.150
  isDefault: false
  l2:
    # Сетевые интерфейсы, с которых анонсируются назначенные IP-адреса.
    interfaces:
      - eth1
  nodeSelector:
    node-role.deckhouse.io/frontend: ""
  type: L2
```

Затем создайте объект ClusterALBInstance и укажите [`spec.inlet.loadBalancer.loadBalancerClass`](/modules/alb/cr.html#clusteralbinstance-v1alpha1-spec-inlet-loadbalancer-loadbalancerclass):

```yaml
apiVersion: network.deckhouse.io/v1alpha1
kind: ClusterALBInstance
metadata:
  name: main
spec:
  gatewayName: public-gw
  inlet:
    type: LoadBalancer
    loadBalancer:
      loadBalancerClass: alb
      serviceAnnotations:
        # Число адресов, выделяемых из пула MetalLoadBalancerClass.
        network.deckhouse.io/l2-load-balancer-external-ips-count: "1"
```

{% endtab %}
{% tab "Bare metal с HostPort" %}

Пример ClusterALBInstance с инлетом [`HostPort`](/modules/alb/cr.html#clusteralbinstance-v1alpha1-spec-inlet-hostport) для bare metal без внешнего балансировщика:

```yaml
apiVersion: network.deckhouse.io/v1alpha1
kind: ClusterALBInstance
metadata:
  name: main
spec:
  gatewayName: public-gw
  inlet:
    type: HostPort
    hostPort:
      httpPort: 80
      httpsPort: 443
```

Чтобы поды Envoy Proxy размещались только на выделенных узлах, задайте [`nodeSelector`](/modules/alb/cr.html#clusteralbinstance-v1alpha1-spec-nodeselector) и [`tolerations`](/modules/alb/cr.html#clusteralbinstance-v1alpha1-spec-tolerations) для ClusterALBInstance.

{% endtab %}
{% tab "Внешний L7-балансировщик" %}

Если модуль `alb` работает за внешним L7-балансировщиком (например, Cloudflare или Qrator), включите [`useProxyProtocol`](/modules/alb/cr.html#clusteralbinstance-v1alpha1-spec-useproxyprotocol), чтобы получать реальные адреса клиентов. Дополнительно ограничьте с помощью [`spec.originalIPDetection`](/modules/alb/cr.html#clusteralbinstance-v1alpha1-spec-originalipdetection) список подсетей, из которых разрешено доверять заголовкам с адресом клиента.

```yaml
apiVersion: network.deckhouse.io/v1alpha1
kind: ClusterALBInstance
metadata:
  name: main
spec:
  gatewayName: public-gw
  inlet:
    type: HostPort
    hostPort:
      httpPort: 80
      httpsPort: 443
  useProxyProtocol: true
  originalIPDetection:
    setRealIPFrom:
      - 10.0.0.0/16
```

{% alert level="warning" %}
Proxy Protocol и HTTP/3 нельзя включать одновременно: если задать оба параметра, контроллер модуля `alb` отклонит конфигурацию как конфликтующую.
{% endalert %}

{% endtab %}
{% endtabs %}

### Смена инлета с сохранением текущего Gateway {#change-inlet}

Чтобы сменить инлет, используемый для уже созданного объекта Gateway, выполните следующие действия:

1. Создайте новый объект ClusterALBInstance или объект ALBInstance с другим именем, но с тем же значением `spec.gatewayName`, используя нужный тип инлета.
1. Проверьте, что новый путь приёма трафика работает корректно.
1. Удалите неактуальный объект ClusterALBInstance или объект ALBInstance.

Так как `gatewayName` не меняется, объект Gateway остаётся прежним. В большинстве случаев объект ListenerSet и маршруты при этом можно не пересоздавать.

### Открытие дополнительного TCP/UDP-порта на общекластерном Gateway {#tcp-port}

Если кроме стандартных HTTP/HTTPS-слушателей на шлюзе нужен отдельный TCP/UDP-порт, добавьте в соответствующий ClusterALBInstance поле [`spec.inlet.additionalPorts`](/modules/alb/cr.html#clusteralbinstance-v1alpha1-spec-inlet-additionalports), например:

```yaml
spec:
  gatewayName: public-gw
  inlet:
    type: LoadBalancer
    loadBalancer: {}
    additionalPorts:
      - port: 9000
        protocol: TCP
```

Контроллер добавит в управляемый объект Gateway слушатель TCP/UDP-трафика с именем секции ([`sectionName`](https://gateway-api.sigs.k8s.io/references/spec/)), например, `tcp-port-9000`. Чтобы привязать к нему TCPRoute, укажите в маршруте имя Gateway и соответствующее значение `sectionName`:

```yaml
apiVersion: gateway.networking.k8s.io/v1alpha2
kind: TCPRoute
metadata:
  name: app-tcp
  namespace: prod
spec:
  parentRefs:
    - name: public-gw
      namespace: d8-alb
      sectionName: tcp-port-9000
      port: 9000
  rules:
    - backendRefs:
        - name: tcp-svc
          port: 9000
```

{% alert level="info" %}
Если объект TCPRoute или UDPRoute создаётся в неймспейсе, отличном от неймспейса целевого Gateway, дополнительно создайте в неймспейсе Gateway объект [ReferenceGrant](https://gateway-api.sigs.k8s.io/reference/api-types/referencegrant/), разрешающий ссылки из неймспейса маршрута.
{% endalert %}

Примеры UDPRoute и шаги публикации приложений — в разделе [«Работа с объектами GRPCRoute, TLSRoute, TCPRoute и UDPRoute»](../../../../../user/network/ingress/alb/gateway-api.html#grpcroute-tlsroute-tcproute-and-udproute-objects).

### Разделение публичной и административной зон {#public-and-admin-zones}

Для публичного и административного трафика можно использовать отдельные объекты Gateway. Это позволяет задать для каждой зоны отдельную точку входа и собственные правила доступа. Такой подход аналогичен использованию отдельного Ingress NGINX Controller и IngressClass для административной зоны.

Создайте отдельный объект Gateway для каждой зоны и ограничьте приём административного трафика с помощью [`spec.acceptRequestsFrom`](/modules/alb/cr.html#clusteralbinstance-v1alpha1-spec-acceptrequestsfrom). Решение о допуске соединения принимается по реальному адресу подключения, а не по заголовкам запроса.

Пример создания двух объектов ClusterALBInstance — для публичной и административной зон:

```yaml
apiVersion: network.deckhouse.io/v1alpha1
kind: ClusterALBInstance
metadata:
  name: public
spec:
  gatewayName: public-gw
  inlet:
    type: LoadBalancer
    loadBalancer: {}
---
apiVersion: network.deckhouse.io/v1alpha1
kind: ClusterALBInstance
metadata:
  name: admin
spec:
  gatewayName: admin-gw
  inlet:
    type: LoadBalancer
    loadBalancer: {}
  acceptRequestsFrom:
    - 1.2.3.4/32
    - 10.0.0.0/16
```

Далее для каждого шлюза создайте отдельные объекты ListenerSet и маршруты. Примеры публикации приложений приведены в разделе [«Публикация приложения с ListenerSet и HTTPRoute»](../../../../../user/network/ingress/alb/gateway-api.html#publishing-with-listenerset-and-httproute).

### Публикация в неймспейсе (ALBInstance) {#namespaced-load-balancer}

Пример минимальной рабочей конфигурации ALBInstance для публикации шлюза в неймспейсе:

```yaml
apiVersion: network.deckhouse.io/v1alpha1
kind: ALBInstance
metadata:
  name: app-gw
  namespace: prod
spec:
  gatewayName: app-gw
  inlet:
    type: LoadBalancer
    loadBalancer: {}
```

После перехода ALBInstance в состояние `Ready` создайте в том же неймспейсе объекты ListenerSet и HTTPRoute. Порядок их настройки и пример публикации приложения приведены в разделе [«Публикация приложения с ListenerSet и HTTPRoute»](../../../../../user/network/ingress/alb/gateway-api.html#publishing-with-listenerset-and-httproute).

### Выпуск TLS-сертификатов с cert-manager {#tls-cert-manager}

Модуль `alb` использует [`cert-manager`](/modules/cert-manager/) для автоматического выпуска TLS-сертификатов. Слушатели `d8-http` и `d8-https` обслуживают запросы HTTP-01 (HTTP-01 challenge) при выпуске сертификата. Чтобы выпустить сертификат для приложения, создайте объект Certificate, который сохранит сертификат в Secret, и укажите этот Secret в `certificateRefs` соответствующего ListenerSet.

Пример сертификата, который создаёт Secret `app-tls` для ListenerSet:

```yaml
apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: app-tls
  namespace: prod
spec:
  secretName: app-tls
  issuerRef:
    name: letsencrypt
    kind: ClusterIssuer
  dnsNames:
    - app.example.com
```

Сертификаты выпускает модуль [`cert-manager`](/modules/cert-manager/). Если модуль `alb` используется вместе с `ingress-nginx`, используйте отдельный ClusterIssuer для каждого типа ALB, как описано в разделе [«Совместно с ingress-nginx»](#alongside-ingress-nginx).

## Совместное использование с другими модулями и сторонними решениями

[ALB](../../../../../glossary.html#alb) средствами Kubernetes Gateway API в кластере Deckhouse Platform можно использовать совместно с ALB средствами Ingress NGINX Controller, а также с ALB на основе сторонних решений Gateway API. Пошаговый переход — в разделе [«Миграция с ingress-nginx на alb»](migration.html).

### Совместно с ingress-nginx {#alongside-ingress-nginx}

ALB средствами Kubernetes Gateway API может использоваться в кластере совместно с [«ALB средствами Ingress NGINX Controller»](nginx.html). В таком случае для каждого из типов ALB рекомендуется использовать отдельный объект ClusterIssuer, чтобы раздельно управлять настройками и жизненными циклами сертификатов. Один и тот же внешний hostname не должен одновременно обслуживаться обоими ALB без разделения на уровне DNS или внешнего балансировщика.

{% alert level="info" %}
Для шлюза Deckhouse Platform по умолчанию объект ClusterIssuer создаётся автоматически. Этот же объект ClusterIssuer используется для выпуска сертификатов системных доменов.
{% endalert %}

### Совместно со сторонними реализациями Gateway API {#alongside-third-party-gateway-api}

Использование сторонних решений Gateway API допускается при условии, что в кластере используются следующие, совместимые с контроллером модуля `alb`, версии API для объектов Gateway API:

- BackendTLSPolicy: v1;
- GatewayClass: v1;
- Gateway: v1;
- ListenerSet: v1;
- GRPCRoute: v1;
- HTTPRoute: v1;
- ReferenceGrant: v1beta1;
- TCPRoute: v1alpha2/v1;
- UDPRoute: v1alpha2/v1;
- TLSRoute: v1.

Контроллер модуля `alb` в процессе запуска проверяет текущие хранимые версии объектов Gateway API. В случае обнаружения расхождения между установленными и требуемыми версиями контроллер прекращает работу. Если же в кластере полностью отсутствует тот или иной тип объекта Gateway API, нужная версия будет создана контроллером автоматически и он продолжит работу.

Для ручной проверки совместимости версий установленных в кластере объектов Gateway API с требуемыми версиями используйте команду:

```bash
declare -A want=(
    [gatewayclasses.gateway.networking.k8s.io]=v1
    [gateways.gateway.networking.k8s.io]=v1
    [grpcroutes.gateway.networking.k8s.io]=v1
    [httproutes.gateway.networking.k8s.io]=v1
    [listenersets.gateway.networking.k8s.io]=v1
    [referencegrants.gateway.networking.k8s.io]=v1beta1
    [tcproutes.gateway.networking.k8s.io]="v1|v1alpha2"
    [udproutes.gateway.networking.k8s.io]="v1|v1alpha2"
    [tlsroutes.gateway.networking.k8s.io]=v1
    [backendtlspolicies.gateway.networking.k8s.io]=v1
)

for crd in "${!want[@]}"; do
    got="$(
        d8 k get crd "$crd" \
          -o jsonpath='{.spec.versions[?(@.storage==true)].name}' \
          2>/dev/null || true
    )"
    if [[ -n "$got" && "$got" =~ ^(${want[$crd]})$ ]]; then
        echo "$crd OK storage=$got"
    else
        echo "$crd FAILED cluster=${got:-MISSING} expected=${want[$crd]}"
    fi
done | sort
```

В остальном модуль конфигурирует и управляет только объектами Gateway определённого GatewayClass, что минимизирует риск возникновения конфликтов при использовании сторонних решений Gateway API.

## Включение HTTP/3 {#http3}

По умолчанию шлюз принимает HTTP/1.1 и HTTP/2. Чтобы включить HTTP/3, задайте [`spec.enableHTTP3: true`](/modules/alb/cr.html#clusteralbinstance-v1alpha1-spec-enablehttp3) в ClusterALBInstance или ALBInstance:

```yaml
apiVersion: network.deckhouse.io/v1alpha1
kind: ClusterALBInstance
metadata:
  name: public-gw
spec:
  gatewayName: public-gw
  enableHTTP3: true
  inlet:
    type: LoadBalancer
    loadBalancer: {}
```

{% alert level="warning" %}
Параметры `enableHTTP3` и `useProxyProtocol` нельзя включать одновременно: если задать оба параметра, контроллер модуля `alb` отклонит конфигурацию как конфликтующую.
{% endalert %}

Учитывайте следующее:

- HTTP/3 использует QUIC поверх UDP. Убедитесь, что балансировщик и сетевые правила пропускают UDP на порт HTTPS (обычно `443`), а не только TCP.
- Для [инлета](../../../../../glossary.html#inlet) `LoadBalancer` проверьте, что облачный или MetalLB-балансировщик принимает UDP на нужном порту.
- Клиенты должны поддерживать HTTP/3. Проверка с рабочей станции:

```shell
curl -vk --http3 https://app.example.com/
```

Если `curl` собран без HTTP/3, используйте клиент с поддержкой QUIC или проверьте доступность UDP-порта и журналы Envoy Proxy.

## Использование GeoIP и GeoLite2 {#geoip}

Модуль `alb` поддерживает добавление полей GeoIP в заголовки HTTP-запросов на основе данных баз [MaxMind GeoIP/GeoLite2](https://dev.maxmind.com/geoip/).

На данный момент возможно подключение следующих [редакций](../../../../../glossary.html#edition) баз:

- GeoIP2-Anonymous-IP;
- GeoIP2-City;
- GeoIP2-ISP;
- GeoIP2-ASN;
- GeoLite2-ASN;
- GeoLite2-City.

{% alert level="info" %}
Текущая интеграция GeoIP поддерживает одновременное использование до 4 баз.
{% endalert %}

Выберите способ получения баз GeoIP:

{% tabs Источник баз GeoIP %}
{% tab "Скачивание баз с MaxMind" %}

Для подключения GeoIP и скачивания баз непосредственно с серверов MaxMind необходимо предварительно создать Secret, содержащий [лицензионный ключ](../../../../../glossary.html#license-key), например:

```bash
d8 k -n prod create secret generic geoip-license \
  --from-literal=licenseKey='<MAXMIND_LICENSE_KEY>'
```

{% alert level="info" %}
При настройке GeoIP для ClusterALBInstance Secret может быть размещён в любом неймспейсе, но рекомендуется разместить его в `d8-alb`.

Для объектов ALBInstance Secret должен располагаться строго в том же неймспейсе, что и объект ALBInstance.
{% endalert %}

После создания Secret укажите его в параметре [`spec.geoIP.licenseKeySecretRef`](/modules/alb/cr.html#albinstance-v1alpha1-spec-geoip-licensekeysecretref) объекта ClusterALBInstance или ALBInstance, например:

```yaml
apiVersion: network.deckhouse.io/v1alpha1
kind: ALBInstance
metadata:
  name: main
  namespace: prod
spec:
  envoyLogLevel: Warning
  gatewayName: custom-gateway
  geoIP:
    licenseKeySecretRef:
      name: geoip-license
```

{% endtab %}
{% tab "Локальное зеркало" %}

Для подключения GeoIP и скачивания баз с локального зеркала укажите его адрес в параметре [`spec.geoIP.maxmindMirror.url`](/modules/alb/cr.html#albinstance-v1alpha1-spec-geoip-maxmindmirror-url), например:

```yaml
apiVersion: network.deckhouse.io/v1alpha1
kind: ALBInstance
metadata:
  name: main
  namespace: prod
spec:
  envoyLogLevel: Warning
  gatewayName: custom-gateway
  geoIP:
    maxmindMirror:
      url: "https://local.geoip:8443"
```

В качестве URL допускается указание адреса локального кеширующего сервера GeoIP в другом неймспейсе, например:

```yaml
apiVersion: network.deckhouse.io/v1alpha1
kind: ALBInstance
metadata:
  name: main
  namespace: prod
spec:
  envoyLogLevel: Warning
  gatewayName: custom-gateway
  geoIP:
    maxmindMirror:
      url: "http://geoproxy-cluster.d8-alb.svc:8080/download"
```

{% endtab %}
{% endtabs %}

### Использование заголовков GeoIP {#headers}

В результате настройки GeoIP в неймспейсе, где работают прокси ClusterALBInstance или ALBInstance, будет запущен сервер кеширования и обновления баз GeoIP. Поды Envoy Proxy затем поочерёдно перезапускаются, чтобы скачивать базы с локального сервера GeoIP.

Для добавления полей GeoIP в заголовки HTTP-запросов укажите имена HTTP-заголовков в параметре [`spec.geoIP.headers`](/modules/alb/cr.html#albinstance-v1alpha1-spec-geoip-headers), например:

```yaml
apiVersion: network.deckhouse.io/v1alpha1
kind: ALBInstance
metadata:
  name: main
  namespace: prod
spec:
  envoyLogLevel: Warning
  gatewayName: custom-gateway
  geoIP:
    headers:
      city: geoip_city
      country: geoip_country
    licenseKeySecretRef:
      name: geoip-license
    maxmindEditionIDs:
      - GeoLite2-City
```

Обновление баз GeoIP осуществляется раз в сутки: сначала на кеширующем сервере, а затем в каждом отдельном поде Envoy Proxy, который обращается к этому серверу.

Параметр [`storageClass`](/modules/alb/configuration.html#parameters-storageclass) модуля `alb` задаёт PVC для компонентов GeoIP.

## Настройка трассировки OpenTelemetry {#tracing}

Модуль `alb` поддерживает экспорт трассировок OpenTelemetry из Envoy Proxy.

Для включения экспорта укажите адрес OpenTelemetry Collector в параметре [`spec.openTelemetry.tracing.url`](/modules/alb/cr.html#clusteralbinstance-v1alpha1-spec-opentelemetry-tracing-url) — в формате `http://`, `https://` или `grpc://`, с указанием хоста, порта и, при необходимости, пути (например, для OTLP/HTTP).

Долю запросов, которые Envoy Proxy случайно выбирает для трассировки, задаёт параметр [`randomSamplingPercentage`](/modules/alb/cr.html#clusteralbinstance-v1alpha1-spec-opentelemetry-tracing-randomsamplingpercentage) (по умолчанию — 25%).

При необходимости настройте подключение с использованием [TLS](/modules/alb/cr.html#clusteralbinstance-v1alpha1-spec-opentelemetry-tracing-tls).

При использовании TLS рекомендуется явно задать параметр [`sni`](/modules/alb/cr.html#clusteralbinstance-v1alpha1-spec-opentelemetry-tracing-tls-sni), если OpenTelemetry Collector находится за прокси или балансировщиком, который выбирает upstream на основе Server Name Indication.

### Настройка TLS для OpenTelemetry

Чтобы передавать данные трассировки OpenTelemetry по TLS, создайте Secret с CA-сертификатом и укажите его в параметре [`spec.openTelemetry.tracing.tls.caSecretName`](/modules/alb/cr.html#clusteralbinstance-v1alpha1-spec-opentelemetry-tracing-tls-casecretname).

- Для ClusterALBInstance или шлюза Deckhouse Platform по умолчанию разместите секрет в неймспейсе `d8-alb`.
- Для ALBInstance разместите Secret в том же неймспейсе, что и объект ALBInstance.

CA-сертификат должен быть сохранён в ключе `cacert`. Дополнительные Subject Alternative Names для проверки сертификата OpenTelemetry Collector задаются параметром [`subjectAltNames`](/modules/alb/cr.html#clusteralbinstance-v1alpha1-spec-opentelemetry-tracing-tls-subjectaltnames), а параметр [`insecureSkipVerify`](/modules/alb/cr.html#clusteralbinstance-v1alpha1-spec-opentelemetry-tracing-tls-insecureskipverify) отключает эту проверку.

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: otel-tracing-ca
  namespace: d8-alb
type: Opaque
stringData:
  cacert: |
    -----BEGIN CERTIFICATE-----
    ...
    -----END CERTIFICATE-----
---
apiVersion: network.deckhouse.io/v1alpha1
kind: ClusterALBInstance
metadata:
  name: proxy-gw
spec:
  gatewayName: proxy-gw
  inlet:
    type: LoadBalancer
    loadBalancer: {}
  openTelemetry:
    tracing:
      url: https://otel-collector.monitoring.svc.cluster.local:4318/v1/traces
      tls:
        sni: otel-collector.monitoring.svc.cluster.local
        caSecretName: otel-tracing-ca
```

## Диагностика и проверка {#verification-and-common-questions}

В этом разделе — проверка готовности шлюза и типичные вопросы при первой настройке. Дополнительные сценарии — в [«FAQ модуля alb»](/modules/alb/faq.html).

- После создания ClusterALBInstance или ALBInstance дождитесь состояния `Ready` и возьмите имя и неймспейс Gateway из `status`. Описание полей — в [ClusterALBInstance status](/modules/alb/cr.html#clusteralbinstance-v1alpha1-status) и [ALBInstance status](/modules/alb/cr.html#albinstance-v1alpha1-status):

  ```bash
  d8 k get clusteralbinstance
  d8 k -n <NAMESPACE> get albinstance
  d8 k -n d8-alb get gateway
  ```

- При [инлете](../../../../../glossary.html#inlet) LoadBalancer возьмите адрес у сервиса балансировщика (обычно в неймспейсе `d8-alb`) и укажите его в DNS для hostname из ListenerSet:

  ```bash
  d8 k -n d8-alb get svc
  ```

- Проверьте, не используется ли один и тот же hostname для двух [ALB](../../../../../glossary.html#alb). Модули `alb` и `ingress-nginx` могут работать в одном кластере, но один и тот же внешний hostname не должен одновременно обслуживаться двумя ALB без явного разделения на уровне DNS или внешнего балансировщика.

- Проверьте, нет ли конфликта в объектах ListenerSet. Если два ListenerSet с одинаковыми обработчиками ссылаются на один Gateway, контроллер отклонит конфликтующую конфигурацию. Измените hostname, порт или протокол либо удалите дублирующий ListenerSet.

- Для диагностики, можно просмотреть конфигурацию, переданную контроллером и конфигуратором прокси в Envoy Proxy, обслуживающий объект Gateway.

  1. Выберите под Envoy Proxy для нужного объекта Gateway:
  
     ```bash
     d8 k -n d8-alb get pods -l alb.deckhouse.io/gateway=shared-gateway
     ```
  
  1. Получите конфигурацию пода с помощью команды (вместо `<ENVOY_PROXY_POD_NAME>` используйте имя пода Envoy Proxy, полученное на предыдущем шаге):
  
     ```bash
     d8 k -n d8-alb exec -it <ENVOY_PROXY_POD_NAME> -- pilot-agent request GET /config_dump
     ```
  
     Если нужен только отдельный раздел конфигурации, явно укажите его:
  
     ```bash
     d8 k -n d8-alb exec -it <ENVOY_PROXY_POD_NAME> -- pilot-agent request GET /config_dump?resource=dynamic_listeners
     d8 k -n d8-alb exec -it <ENVOY_PROXY_POD_NAME> -- pilot-agent request GET /config_dump?resource=dynamic_route_configs
     d8 k -n d8-alb exec -it <ENVOY_PROXY_POD_NAME> -- pilot-agent request GET /config_dump?resource=dynamic_active_clusters
     ```
  
  Так можно проверить, появились ли ожидаемые обработчики трафика, виртуальные хосты и upstream-кластеры после изменения объекта ListenerSet или объекта Route.
