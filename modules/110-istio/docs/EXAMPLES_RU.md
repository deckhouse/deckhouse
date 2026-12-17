---
title: "Модуль istio: примеры"
description: "Практические примеры использования модуля istio: маршрутизация, балансировка, авторизация, ingress, телеметрия, диагностика с помощью istioctl, обновление control plane и автоматическое обновление сайдкаров data plane."
---

## Circuit Breaker

Для выявления проблемных эндпоинтов используются настройки `outlierDetection` в кастомном ресурсе [DestinationRule](istio-cr.html#destinationrule).
Более подробно алгоритм Outlier Detection описан [в документации Envoy](https://www.envoyproxy.io/docs/envoy/latest/intro/arch_overview/upstream/outlier).

Пример:

```yaml
apiVersion: networking.istio.io/v1beta1
kind: DestinationRule
metadata:
  name: reviews-cb-policy
spec:
  host: reviews.prod.svc.cluster.local
  trafficPolicy:
    connectionPool:
      tcp:
        maxConnections: 100 # Максимальное число соединений в сторону host, суммарно для всех эндпоинтов.
      http:
        maxRequestsPerConnection: 10 # Каждые 10 запросов, соединение будет пересоздаваться.
    outlierDetection:
      consecutive5xxErrors: 7 # Допустимо 7 ошибок (включая пятисотые, TCP-таймауты и HTTP-таймауты)
      interval: 5m            # в течение пяти минут,
      baseEjectionTime: 15m   # после которых эндпоинт будет исключен из балансировки на 15 минут.
```

А также для настройки HTTP-таймаутов используется ресурс [VirtualService](istio-cr.html#virtualservice). Эти таймауты также учитываются при подсчете статистики ошибок на эндпоинтах.

Пример:

```yaml
apiVersion: networking.istio.io/v1beta1
kind: VirtualService
metadata:
  name: my-productpage-rule
  namespace: myns
spec:
  hosts:
  - productpage
  http:
  - timeout: 5s
    route:
    - destination:
        host: productpage
```

## Балансировка gRPC

{% alert level="warning" %}
Чтобы балансировка gRPC-сервисов заработала автоматически, присвойте имя с префиксом или значением `grpc` для порта в соответствующем сервисе.
{% endalert %}

## Locality Failover

{% alert level="info" %}При необходимости ознакомьтесь с [документацией Istio о Locality Failover](https://istio.io/latest/docs/tasks/traffic-management/locality-load-balancing/failover/).{% endalert %}

Istio позволяет настроить приоритетный географический failover между эндпоинтами. Для определения зоны Istio использует лейблы узлов с соответствующей иерархией:

* `topology.istio.io/subzone`;
* `topology.kubernetes.io/zone`;
* `topology.kubernetes.io/region`.

Это полезно для межкластерного failover при использовании совместно с [мультикластером](#устройство-мультикластера-из-двух-кластеров-с-помощью-ресурса-istiomulticluster).

{% alert level="warning" %}
Для включения Locality Failover используется ресурс DestinationRule, в котором также необходимо настроить `outlierDetection`.
{% endalert %}

Пример:

```yaml
apiVersion: networking.istio.io/v1beta1
kind: DestinationRule
metadata:
  name: helloworld
spec:
  host: helloworld
  trafficPolicy:
    loadBalancer:
      localityLbSetting:
        enabled: true # Включили Locality Failover.
    outlierDetection: # outlierDetection включить обязательно.
      consecutive5xxErrors: 1
      interval: 1s
      baseEjectionTime: 1m
```

## Retry

С помощью ресурса [VirtualService](istio-cr.html#virtualservice) можно настроить Retry для запросов.

{% alert level="warning" %}
По умолчанию при возникновении ошибок все запросы (включая POST-запросы) выполняются повторно до трех раз.
{% endalert %}

Пример:

```yaml
apiVersion: networking.istio.io/v1beta1
kind: VirtualService
metadata:
  name: ratings-route
spec:
  hosts:
  - ratings.prod.svc.cluster.local
  http:
  - route:
    - destination:
        host: ratings.prod.svc.cluster.local
    retries:
      attempts: 3
      perTryTimeout: 2s
      retryOn: gateway-error,connect-failure,refused-stream
```

## Canary

Istio отвечает лишь за гибкую маршрутизацию запросов, которая опирается на спецзаголовки запросов (например, cookie) или просто на случайность. За настройку этой маршрутизации и переключение между канареечными версиями отвечает CI/CD-система.

Подразумевается, что в одном неймспейсе развёрнуты два Deployment с разными версиями приложения. У подов разных версий разные лейблы (`version: v1` и `version: v2`).

Требуется настроить два кастомных ресурса:

* [DestinationRule](istio-cr.html#destinationrule) с описанием, как идентифицировать разные версии вашего приложения (subset);
* [VirtualService](istio-cr.html#virtualservice) с описанием, как распределять трафик между разными версиями приложения.

Пример:

```yaml
apiVersion: networking.istio.io/v1beta1
kind: DestinationRule
metadata:
  name: productpage-canary
spec:
  host: productpage
  # subset доступны только при обращении к хосту через VirtualService из пода под управлением Istio.
  # Эти subset должны быть указаны в маршрутах.
  subsets:
  - name: v1
    labels:
      version: v1
  - name: v2
    labels:
      version: v2
```

### Распределение по наличию cookie

```yaml
apiVersion: networking.istio.io/v1beta1
kind: VirtualService
metadata:
  name: productpage-canary
spec:
  hosts:
  - productpage
  http:
  - match:
    - headers:
       cookie:
         regex: "^(.*;?)?(canary=yes)(;.*)?"
    route:
    - destination:
        host: productpage
        subset: v2 # Ссылка на subset из DestinationRule.
  - route:
    - destination:
        host: productpage
        subset: v1
```

### Распределение по вероятности

```yaml
apiVersion: networking.istio.io/v1beta1
kind: VirtualService
metadata:
  name: productpage-canary
spec:
  hosts:
  - productpage
  http:
  - route:
    - destination:
        host: productpage
        subset: v1 # Ссылка на subset из DestinationRule.
      weight: 90 # Процент трафика, который получат поды с лейблом version: v1.
  - route:
    - destination:
        host: productpage
        subset: v2
      weight: 10
```

## Ingress для публикации приложений

### Istio Ingress Gateway

Кастомный ресурс [IngressIstioController](cr.html#ingressistiocontroller) разворачивает выделенный прокси Istio Ingress Gateway. Каждый экземпляр контроллера получает собственный класс шлюза, и нужный экземпляр выбирается из ресурса Istio `Gateway` по соответствующему лейблу `istio.deckhouse.io/ingress-gateway-class`. Модуль управляет рабочей нагрузкой шлюза и его ресурсом `Service`, тогда как ресурсы `Gateway` и маршрутизации (`VirtualService`) остаются под вашим управлением.

Начните с создания `IngressIstioController`. В примере ниже HTTP и HTTPS публикуются на выбранных frontend-узлах через host-порты:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: IngressIstioController
metadata:
  name: main
spec:
  # Значение, которое выбирается ресурсами Gateway через лейбл istio.deckhouse.io/ingress-gateway-class.
  ingressGatewayClass: istio-hp
  # IngressIstioController поддерживает инлеты LoadBalancer, NodePort и HostPort.
  inlet: HostPort
  hostPort:
    httpPort: 80
    httpsPort: 443
  nodeSelector:
    node-role.deckhouse.io/frontend: ""
  tolerations:
    - effect: NoExecute
      key: dedicated.deckhouse.io
      operator: Equal
      value: frontend
  resourcesRequests:
    mode: VPA
```

Обратите внимание, что ресурс Secret с TLS для ingress gateway должен быть создан в пространстве имён `d8-ingress-istio`, а не в пространстве имён приложения — эту деталь легко упустить.

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: app-tls-secret
  namespace: d8-ingress-istio # Обратите внимание, неймспейс не является app-ns.
type: kubernetes.io/tls
data:
  tls.crt: |
    <tls.crt data>
  tls.key: |
    <tls.key data>
```

```yaml
apiVersion: networking.istio.io/v1beta1
kind: Gateway
metadata:
  name: gateway-app
  namespace: app-ns
spec:
  selector:
    # Селектор лейблов для использования Istio Ingress Gateway main-hp.
    istio.deckhouse.io/ingress-gateway-class: istio-hp
  servers:
    - port:
        # Стандартный шаблон для использования протокола HTTP.
        number: 80
        name: http
        protocol: HTTP
      hosts:
        - app.example.com
    - port:
        # Стандартный шаблон для использования протокола HTTPS.
        number: 443
        name: https
        protocol: HTTPS
      tls:
        mode: SIMPLE
        # Ресурс Secret с сертификатом и ключом, который должен быть создан в нейсмпейсе d8-ingress-istio.
        # Поддерживаемые форматы ресурсов Secret можно посмотреть по ссылке https://istio.io/latest/docs/tasks/traffic-management/ingress/secure-ingress/#key-formats.
        credentialName: app-tls-secret
      hosts:
        - app.example.com
```

```yaml
apiVersion: networking.istio.io/v1beta1
kind: VirtualService
metadata:
  name: vs-app
  namespace: app-ns
spec:
  gateways:
    - gateway-app
  hosts:
    - app.example.com
  http:
    - route:
        - destination:
            host: app-svc
```

Полный список настроек контроллера — аннотации балансировщика нагрузки, топология сети, планирование и управление ресурсами — приведён в [справочнике по кастомному ресурсу IngressIstioController](cr.html#ingressistiocontroller).

#### Сохранение атрибутов клиента за внешними прокси

Когда шлюз развёрнут за другими прокси или балансировщиками нагрузки (например, за облачным балансировщиком или обратным прокси), настройте [`spec.networkTopology`](cr.html#ingressistiocontroller-v1alpha1-spec-networktopology), чтобы шлюз мог корректно извлекать исходные атрибуты клиента, например IP-адрес источника. Подробнее — [в документации Istio о топологии сети шлюза](https://istio.io/latest/docs/ops/configuration/traffic-management/network-topologies/).

Используйте [`numTrustedProxies`](cr.html#ingressistiocontroller-v1alpha1-spec-networktopology-numtrustedproxies), когда вышестоящие прокси передают IP-адрес клиента в заголовке `X-Forwarded-For`. Укажите количество доверенных прокси, развёрнутых перед шлюзом, чтобы Istio извлекал корректный адрес клиента и заполнял заголовок `X-Envoy-External-Address` для вышестоящих сервисов. Например, если перед шлюзом находятся облачный балансировщик и обратный прокси, укажите значение `2`:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: IngressIstioController
metadata:
  name: main
spec:
  ingressGatewayClass: istio-hp
  inlet: LoadBalancer
  networkTopology:
    numTrustedProxies: 2
  nodeSelector:
    node-role.deckhouse.io/frontend: ""
  resourcesRequests:
    mode: VPA
```

Используйте [`proxyProtocol`](cr.html#ingressistiocontroller-v1alpha1-spec-networktopology-proxyprotocol), когда вышестоящий L4/TCP-балансировщик передаёт атрибуты клиента через [PROXY-протокол](https://www.haproxy.org/download/1.8/doc/proxy-protocol.txt), а не через HTTP-заголовки. При включении этого параметра шлюз начинает разбирать заголовок PROXY-протокола во входящих TCP-соединениях:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: IngressIstioController
metadata:
  name: main
spec:
  ingressGatewayClass: istio-hp
  inlet: LoadBalancer
  networkTopology:
    proxyProtocol: true
  nodeSelector:
    node-role.deckhouse.io/frontend: ""
  resourcesRequests:
    mode: VPA
```

{% alert level="info" %}
`numTrustedProxies` и `proxyProtocol` можно использовать вместе. Если настроены оба параметра и входящий запрос содержит заголовок `X-Forwarded-For`, Istio использует доверенную цепочку `X-Forwarded-For` вместо атрибутов PROXY-протокола.
{% endalert %}

#### Управление запросами ресурсов шлюза

Используйте [`spec.resourcesRequests`](cr.html#ingressistiocontroller-v1alpha1-spec-resourcesrequests) для управления запросами (requests) CPU и памяти для подов ingress gateway. Доступны два режима:

- `Static` — запросы задаются напрямую и остаются фиксированными:

  ```yaml
  apiVersion: deckhouse.io/v1alpha1
  kind: IngressIstioController
  metadata:
    name: main
  spec:
    ingressGatewayClass: istio-hp
    inlet: HostPort
    hostPort:
      httpPort: 80
      httpsPort: 443
    resourcesRequests:
      mode: Static
      static:
        cpu: 100m
        memory: 128Mi
  ```

- `VPA` — [Vertical Pod Autoscaler](https://github.com/kubernetes/design-proposals-archive/blob/main/autoscaling/vertical-pod-autoscaler.md) изменяет запросы в заданных пределах `min`/`max`. Начиная с версии Deckhouse Platform 1.75, рекомендуемым режимом VPA является `InPlaceOrRecreate`: он изменяет ресурсы пода «на месте» (in-place), если это поддерживается кластером, и пересоздаёт под в противном случае (устаревший режим `Auto` всегда пересоздаёт под):

  ```yaml
  apiVersion: deckhouse.io/v1alpha1
  kind: IngressIstioController
  metadata:
    name: main
  spec:
    ingressGatewayClass: istio-hp
    inlet: HostPort
    hostPort:
      httpPort: 80
      httpsPort: 443
    resourcesRequests:
      mode: VPA
      vpa:
        mode: InPlaceOrRecreate
        cpu:
          min: 100m
          max: 1000m
        memory:
          min: 128Mi
          max: 2048Mi
  ```

### Ingress NGINX

Для работы с Ingress NGINX требуется подготовить:

* Ingress-контроллер, добавив к нему сайдкар от Istio. В нашем случае — включить параметр `enableIstioSidecar` в кастомном ресурсе [IngressNginxController](/modules/ingress-nginx/cr.html#ingressnginxcontroller) модуля [ingress-nginx](/modules/ingress-nginx/).
* Ingress-ресурс, который ссылается на Service. Обязательные аннотации для Ingress-ресурса:
  * `nginx.ingress.kubernetes.io/service-upstream: "true"` — с этой аннотацией Ingress-контроллер будет отправлять запросы на ClusterIP сервиса (из диапазона Service CIDR) вместо того, чтобы слать их напрямую в поды приложения. Sidecar-контейнер `istio-proxy` перехватывает трафик только в сторону диапазона Service CIDR, остальные запросы отправляются напрямую;
  * `nginx.ingress.kubernetes.io/upstream-vhost: myservice.myns.svc` — с данной аннотацией сайдкар сможет идентифицировать прикладной сервис, для которого предназначен запрос.

Примеры:

```yaml
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: productpage
  namespace: bookinfo
  annotations:
    # Просим nginx проксировать трафик на ClusterIP вместо собственных IP подов.
    nginx.ingress.kubernetes.io/service-upstream: "true"
    # В Istio вся маршрутизация осуществляется на основе `Host:` заголовка запросов.
    # Чтобы не сообщать Istio о существовании внешнего домена `productpage.example.com`,
    # мы просто используем внутренний домен, о котором Istio осведомлен.
    nginx.ingress.kubernetes.io/upstream-vhost: productpage.bookinfo.svc
spec:
  rules:
    - host: productpage.example.com
      http:
        paths:
        - path: /
          pathType: Prefix
          backend:
            service:
              name: productpage
              port:
                number: 9080
```

```yaml
apiVersion: v1
kind: Service
metadata:
  name: productpage
  namespace: bookinfo
spec:
  ports:
  - name: http
    port: 9080
  selector:
    app: productpage
  type: ClusterIP
```

## Примеры настройки авторизации

### Алгоритм принятия решения

Как только для приложения создается AuthorizationPolicy, начинает работать следующий алгоритм принятия решения о судьбе запроса:

* Если запрос попадает под политику DENY — запретить запрос.
* Если для данного приложения нет политик ALLOW — разрешить запрос.
* Если запрос попадает под политику ALLOW — разрешить запрос.
* Все остальные запросы — запретить.

Иными словами, если вы явно что-то запретили, работает только ваш запрет. Если же вы что-то явно разрешили, теперь разрешены только явно одобренные запросы (запреты никуда не исчезают и имеют приоритет).

{% alert level="warning" %}
Для работы политик, основанных на высокоуровневых параметрах, таких как неймспейсы или principal, необходимо, чтобы все вовлеченные сервисы работали под управлением Istio. Также между приложениями должен быть организован Mutual TLS.
{% endalert %}

Примеры:
* Запретим POST-запросы для приложения myapp. Отныне, так как для приложения появилась политика, согласно алгоритму выше будут запрещены только POST-запросы к приложению.

  ```yaml
  apiVersion: security.istio.io/v1beta1
  kind: AuthorizationPolicy
  metadata:
    name: deny-post-requests
    namespace: foo
  spec:
    selector:
      matchLabels:
        app: myapp
    action: DENY
    rules:
    - to:
      - operation:
          methods: ["POST"]
  ```

* Для приложения создана разрешающая политика ALLOW. При ней будут разрешены только запросы из неймспейса `bar`, остальные запрещены.

  ```yaml
  apiVersion: security.istio.io/v1beta1
  kind: AuthorizationPolicy
  metadata:
    name: deny-all
    namespace: foo
  spec:
    selector:
      matchLabels:
        app: myapp
    action: ALLOW # default, можно не указывать.
    rules:
    - from:
      - source:
          namespaces: ["bar"]
  ```

* Здесь для приложения создана политика ALLOW. При этом она не содержит ни одного правила, вследствие чего ни один запрос не попадает под критерии фильтрации. Однако сам факт наличия политики активирует алгоритм проверки, где всё, что не разрешено явно, считается запрещенным. В данном случае блокируются абсолютно все запросы

  ```yaml
  apiVersion: security.istio.io/v1beta1
  kind: AuthorizationPolicy
  metadata:
    name: deny-all
    namespace: foo
  spec:
    selector:
      matchLabels:
        app: myapp
    action: ALLOW # default, можно не указывать.
    rules: []
  ```

* Здесь для приложения создана политика ALLOW (это default) и одно пустое правило. Под это правило попадает любой запрос и автоматически получает разрешение.

  ```yaml
  apiVersion: security.istio.io/v1beta1
  kind: AuthorizationPolicy
  metadata:
    name: allow-all
    namespace: foo
  spec:
    selector:
      matchLabels:
        app: myapp
    rules:
    - {}
  ```

### Запретить все действия в рамках неймспейса foo

Два способа:

* Запретить явно. Здесь мы создаем политику DENY с единственным универсальным фильтром `{}`, под который попадают все запросы:

  ```yaml
  apiVersion: security.istio.io/v1beta1
  kind: AuthorizationPolicy
  metadata:
    name: deny-all
    namespace: foo
  spec:
    action: DENY
    rules:
    - {}
  ```

* Неявно. Здесь мы создаем политику ALLOW (по умолчанию), но не создаем ни одного фильтра, так что ни один запрос под нее не попадет и будет автоматически запрещен.

  ```yaml
  apiVersion: security.istio.io/v1beta1
  kind: AuthorizationPolicy
  metadata:
    name: deny-all
    namespace: foo
  spec: {}
  ```

### Запретить доступ только из неймспейса foo

```yaml
apiVersion: security.istio.io/v1beta1
kind: AuthorizationPolicy
metadata:
 name: deny-from-ns-foo
 namespace: myns
spec:
 action: DENY
 rules:
 - from:
   - source:
       namespaces: ["foo"]
```

### Разрешить запросы только в рамках нашего неймспейса foo

```yaml
apiVersion: security.istio.io/v1beta1
kind: AuthorizationPolicy
metadata:
 name: allow-intra-namespace-only
 namespace: foo
spec:
 action: ALLOW
 rules:
 - from:
   - source:
       namespaces: ["foo"]
```

### Разрешить из любого места в нашем кластере

```yaml
apiVersion: security.istio.io/v1beta1
kind: AuthorizationPolicy
metadata:
 name: allow-all-from-my-cluster
 namespace: myns
spec:
 action: ALLOW
 rules:
 - from:
   - source:
       principals: ["mycluster.local/*"]
```

### Разрешить любые запросы только кластеров foo или bar

```yaml
apiVersion: security.istio.io/v1beta1
kind: AuthorizationPolicy
metadata:
 name: allow-all-from-foo-or-bar-clusters-to-ns-baz
 namespace: baz
spec:
 action: ALLOW
 rules:
 - from:
   - source:
       principals: ["foo.local/*", "bar.local/*"]
```

### Разрешить любые запросы только от сущностей из неймспейса baz кластеров foo или bar

```yaml
apiVersion: security.istio.io/v1beta1
kind: AuthorizationPolicy
metadata:
 name: allow-all-from-foo-or-bar-clusters-to-ns-baz
 namespace: baz
spec:
 action: ALLOW
 rules:
 - from:
   - source: # Правила ниже логически перемножаются.
       namespaces: ["baz"]
       principals: ["foo.local/*", "bar.local/*"]
```

### Разрешить из любого кластера (по mTLS)

{% alert level="warning" %}
Если есть запрещающие правила, у них будет приоритет. Подробнее — в разделе [«Алгоритм принятия решения»](#алгоритм-принятия-решения).
{% endalert %}

Пример:

```yaml
apiVersion: security.istio.io/v1beta1
kind: AuthorizationPolicy
metadata:
 name: allow-all-from-any-cluster-with-mtls
 namespace: myns
spec:
 action: ALLOW
 rules:
 - from:
   - source:
       principals: ["*"] # Принудительное использование mTLS.
```

### Разрешить вообще откуда угодно (в том числе без mTLS)

```yaml
apiVersion: security.istio.io/v1beta1
kind: AuthorizationPolicy
metadata:
 name: allow-all-from-any
 namespace: myns
spec:
 action: ALLOW
 rules: [{}]
```

## Устройство федерации из двух кластеров с помощью кастомного ресурса IstioFederation

{% alert level="warning" %}Доступно в редакциях Enterprise Edition, Ultimate, Certified Security Edition Pro, Certified Pro.{% endalert %}

{% alert level="warning" %}Федерация работает только с рабочими нагрузками в режиме сайдкаров. Подробнее — в разделе [Ограничения ambient mesh](./#ограничения-ambient-mesh).{% endalert %}

{% alert level="warning" %}Параметр [`spec.trustDomain`](cr.html#istiofederation-v1alpha1-spec-trustdomain) устарел.{% endalert %}

Cluster A:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: IstioFederation
metadata:
  name: cluster-b
spec:
  metadataEndpoint: https://istio.k8s-b.example.com/metadata/
  trustDomain: cluster-b.local
```

Cluster B:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: IstioFederation
metadata:
  name: cluster-a
spec:
  metadataEndpoint: https://istio.k8s-a.example.com/metadata/
  trustDomain: cluster-a.local
```

Если удалённый кластер работает на версии Deckhouse Platform ниже 1.78, укажите его доверенный домен [в поле `spec.trustDomain`](cr.html#istiofederation-v1alpha1-spec-trustdomain) ресурса IstioFederation в локальном кластере. После обновления удалённого кластера до версии 1.78 удалите это поле: Deckhouse Platform будет автоматически определять этот домен на основе приватных метаданных удалённого сервера.

## Устройство мультикластера из двух кластеров с помощью ресурса IstioMulticluster

{% alert level="warning" %}Доступно в редакциях Enterprise Edition, Ultimate, Certified Security Edition Pro, Deckhouse Platform Certified Pro.{% endalert %}

{% alert level="warning" %}Мультикластер работает только с рабочими нагрузками в режиме сайдкаров. Подробнее — в разделе [Ограничения ambient mesh](./#ограничения-ambient-mesh).{% endalert %}

Cluster A:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: IstioMulticluster
metadata:
  name: cluster-b
spec:
  metadataEndpoint: https://istio.k8s-b.example.com/metadata/
```

Cluster B:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: IstioMulticluster
metadata:
  name: cluster-a
spec:
  metadataEndpoint: https://istio.k8s-a.example.com/metadata/
```

## Ambient mesh

{% alert level="warning" %}Доступно только в Enterprise Edition и Certified Security Edition Pro.{% endalert %}

{% alert level="warning" %}Поддержка ambient mesh является экспериментальной и не рекомендуется для использования в production-окружении.{% endalert %}

{% alert level="warning" %}Рабочие нагрузки в режиме ambient не могут участвовать в федерации и мультикластере. Подробнее — в разделе [Ограничения ambient mesh](./#ограничения-ambient-mesh).{% endalert %}

Упоминаемые в этом подразделе компоненты ambient mesh описаны [на странице с основным описанием модуля](./#ambient-mesh).

### Включение ambient mesh

Для работы режима ambient требуется режим перенаправления трафика [`CNIPlugin`](#ограничения-режима-перенаправления-прикладного-трафика-cniplugin) и Istio 1.25 или более новой версии.

Пример конфигурации модуля с включенным режимом ambient:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: istio
spec:
  enabled: true
  version: 2
  settings:
    dataPlane:
      trafficRedirectionSetupMode: CNIPlugin
    ambient:
      enabled: true
```

После включения модуль запускает DaemonSet `ztunnel` и контроллер waypoint. Чтобы подключить рабочие нагрузки к сети ambient, выполните следующие шаги.

### Подключение рабочих нагрузок к сети ambient (L4)

Добавьте лейбл `istio.io/dataplane-mode=ambient` на неймспейс, чтобы захватывать трафик его подов с помощью `ztunnel`. Это позволяет использовать возможности уровня L4 (Mutual TLS, идентификация, авторизация L4) без сайдкара:

```shell
d8 k label namespace myns istio.io/dataplane-mode=ambient
```

### Добавление waypoint для возможностей L7

Чтобы получить возможности уровня L7 (маршрутизация HTTP, авторизация L7, более подробная телеметрия), создайте в неймспейсе ресурс [WaypointInstance](cr.html#waypointinstance).

Пример ресурса WaypointInstance, который создаёт waypoint для всех рабочих нагрузок и сервисов неймспейса:

```yaml
apiVersion: network.deckhouse.io/v1alpha1
kind: WaypointInstance
metadata:
  name: main
  namespace: myns
spec:
  waypointFor: All
  replicasManagement:
    mode: Static
    static:
      replicas: 2
  resourcesManagement:
    mode: VPA
    vpa:
      mode: InPlaceOrRecreate
      cpu:
        min: 100m
        max: 1000m
      memory:
        min: 128Mi
        max: 2048Mi
```

Контроллер создаёт инфраструктуру waypoint (Deployment, Service, Gateway, VPA, а также PDB — если эффективное количество реплик `>= 2`). Контроллер **не** подключает рабочие нагрузки к waypoint. Для этого используйте лейбл `istio.io/use-waypoint`.

Чтобы подключить все рабочие нагрузки и сервисы неймспейса к waypoint, выполните следующую команду:

```shell
d8 k label namespace myns istio.io/use-waypoint=main
```

Чтобы подключить отдельный сервис или рабочую нагрузку, выполните следующую команду:

```shell
d8 k -n myns label service myservice istio.io/use-waypoint=main
```

### Отключение ambient mesh

{% alert level="warning" %}
Перед отключением режима ambient удалите все ресурсы WaypointInstance. При отключенном режиме ambient контроллер waypoint не запускается и не может согласовывать или удалять ресурсы waypoint. Это приводит к появлению orphan-ресурсов, о чём Deckhouse Platform сигнализирует алертом [`D8IstioActiveWaypointsWithAmbientDisabled`](/products/kubernetes-platform/documentation/v1/reference/alerts.html#istio-d8istioactivewaypointswithambientdisabled).
{% endalert %}

Чтобы отключить режим ambient, выполните следующие шаги:

1. Проверьте наличие ресурсов WaypointInstance и при необходимости удалите их с помощью следующих команд:

   ```shell
   d8 k get waypointinstance -A
   d8 k -n myns delete waypointinstance main
   ```

2. Отключите режим, установив значение `false` для параметра [`ambient.enabled`](configuration.html#parameters-ambient-enabled) в настройках модуля.

## Управление поведением data plane

### Job-ы с сайдкаром Istio

Модуль не добавляет сайдкар в поды Job, если шаблон пода не запрашивает это явно:

```yaml
spec:
  template:
    metadata:
      annotations:
        sidecar.istio.io/inject: "true"
```

В примере предполагается, что на неймспейсе установлен лейбл для инъекции Istio. Если такого лейбла нет, вместо аннотации используйте лейбл `sidecar.istio.io/inject: "true"` в шаблоне пода. Для CronJob укажите эти настройки в `spec.jobTemplate.spec.template.metadata`.

Обычный сайдкар, который по умолчанию добавляет Istio 1.25, продолжает работать после завершения контейнера приложения и не даёт Job завершиться. Если под использует обычный сайдкар, например в Istio 1.25, также добавьте в шаблон пода аннотацию `sidecar.istio.io/nativeSidecar: "true"`.

### Предотвращение завершения работы istio-proxy до завершения соединений основного приложения

С [нативными сайдкарами](./#нативные-сайдкары), которые Istio 1.27 и новее добавляют по умолчанию, `istio-proxy` останавливается только после завершения контейнеров приложения: он получает SIGTERM после них, и приложение не теряет сеть при остановке.

С обычным сайдкаром, который по умолчанию добавляет Istio 1.25, все контейнеры пода, включая `istio-proxy`, получают SIGTERM одновременно. Приложения, которым при остановке нужна сеть, теряют её, если `istio-proxy` завершается раньше. Для таких подов добавьте в `istio-proxy` preStop-хук. Хук ждёт, пока в сетевом пространстве имён пода не останется сетевых сокетов приложения:

```yaml
annotations:
  inject.istio.io/templates: "sidecar,d8-hold-istio-proxy-termination-until-application-stops"
```

Шаблон инъекции `d8-hold-istio-proxy-termination-until-application-stops` работает только в Istio 1.25. В Istio 1.27 и новее он ничего не делает, даже для подов с обычным сайдкаром. Для таких подов используйте нативный сайдкар.

<span id="telemetry-api-mesh-observability"></span>

## Telemetry API: метрики меша и журналы доступа

[Istio Telemetry API](https://istio.io/latest/docs/tasks/observability/telemetry/) (`telemetry.istio.io`) — рекомендуемый способ настройки сбора данных о работе сервисов (метрики, access log, провайдеры трассировки) в меше в связке с `meshConfig`.

Модуль поддерживает два режима, задаваемые параметром [`telemetryAPI.enabled`](configuration.html#parameters-telemetryapi-enabled):

| Режим | Поведение |
|-------|-----------|
| `false` (по умолчанию) | Прежний режим (без Telemetry API): полностью включён `telemetry.v2` в ресурсе Istio Operator / `Istio` (в том числе `telemetry.v2.prometheus` для Sail). Модуль всегда создаёт `Telemetry` `d8-main` в `d8-istio` только для access log; без `spec.metrics` / `spec.tracing` и без `defaultProviders.metrics` |
| `true` | Режим Telemetry API: в `meshConfig` выставлен `defaultProviders.metrics: [prometheus]`, фильтры `telemetry.v2` выключены; тот же `Telemetry` `d8-main` дополняется `spec.metrics` (и при настроенной трассировке — `spec.tracing` через `deckhouse-tracing` из [`tracing.collector`](configuration.html#parameters-tracing-collector)). Формат журнала — [в `dataPlane.accessLog`](configuration.html#parameters-dataplane-accesslog) |

### Включение режима Telemetry API

Пример `ModuleConfig`:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: istio
spec:
  version: 1
  enabled: true
  settings:
    telemetryAPI:
      enabled: true
```

Дождитесь применения манифеста `Istio` в неймспейсе `d8-istio` и обновления конфигурации сайдкаров; при необходимости перезапустите прикладные поды после появления трафика, если метрики ещё не видны на дашбордах.

### Проверка метрик и логов

После генерации трафика между сервисами меша используйте команду:

```shell
# Текст метрик Prometheus через admin API сайдкара (в istio-proxy есть pilot-agent, curl нет).
istio_pod="$(
  d8 k -n my-namespace get pods -l app=my-app -o jsonpath='{.items[0].metadata.name}'
)"
d8 k exec -n my-namespace "${istio_pod}" -c istio-proxy -- \
  /usr/local/bin/pilot-agent request GET stats/prometheus | head
```

Пример успешного вывода:

```text
# TYPE istio_requests_total counter
istio_requests_total{...} 12
istio_request_duration_milliseconds_bucket{...} 12
istio_request_bytes_bucket{...} 12
istio_response_bytes_bucket{...} 12
```

Если в выводе присутствуют метрики вида `istio_requests_total`, сбор настроен корректно.

### Prometheus и Grafana

При включённом модуле [`operator-prometheus`](/modules/operator-prometheus/) для метрик сайдкаров создаётся [`PodMonitor`](/modules/prometheus/). Набор неймспейсов под мониторинг вычисляется автоматически по членству в меше (инъекция Istio); чтобы исключить неймспейс из сборщика метрик, на объект Namespace можно выставить лейбл `istio.deckhouse.io/discard-metrics: "true"`.

Если в Grafana пустые панели «workload», а control plane в порядке, необходимо определить причину отсутствия workload-метрик. Для этого проверьте:

- у подов есть сайдкар и лейбл `service.istio.io/canonical-name`;
- на неймспейсе приложения нет `istio.deckhouse.io/discard-metrics: "true"`.

### Дополнительные политики `Telemetry` (по желанию)

Дополнительные `Telemetry` удобно задавать с явным workload‑селектором или `targetRef`. Два объекта `Telemetry` в одном неймспейсе без селектора провайдеру применять нельзя: Istio выдаёт [IST0160](https://istio.io/latest/docs/reference/config/analysis/ist0160/). Модуль уже создаёт в `d8-istio` единственный объект без селектора (`d8-main`); второй там же без селектора не добавляйте без осознанной замены.

Пример ограниченной политики в прикладном неймспейсе:

```yaml
apiVersion: telemetry.istio.io/v1alpha1
kind: Telemetry
metadata:
  name: team-a-prometheus-defaults
  namespace: team-a
spec:
  metrics:
  - providers:
    - name: prometheus
```

Тонкая настройка тегов и отключение отдельных метрик описана [в документации Istio](https://istio.io/latest/docs/tasks/observability/metrics/telemetry-api/).

### Трассировка через Telemetry API

[`tracing.collector`](configuration.html#parameters-tracing-collector) — единая точка настройки mesh-wide экспорта (Zipkin или OpenTelemetry).

- При `telemetryAPI.enabled: false` и [`tracing.enabled`](configuration.html#parameters-tracing-enabled) `true` — только прежний режим: `meshConfig.defaultConfig.tracing.zipkin` из [`tracing.collector.zipkin.address`](configuration.html#parameters-tracing-collector-zipkin-address) (`host:port`, порт Jaeger Zipkin `9411`). Экспорт по OTLP (OpenTelemetry Protocol) требует режима Telemetry API.
- При `telemetryAPI.enabled: true` и `tracing.enabled: true` модуль создаёт `deckhouse-tracing`, если заданы [`tracing.collector.opentelemetry`](configuration.html#parameters-tracing-collector-opentelemetry) `service` и `port`, или при [`tracing.collector.zipkin.address`](configuration.html#parameters-tracing-collector-zipkin-address) (при одновременной настройке приоритет у OpenTelemetry). `defaultConfig.tracing` не заполняется; в `Telemetry` `d8-main` добавляется `spec.tracing` ([`tracing.sampling`](configuration.html#parameters-tracing-sampling) → `randomSamplingPercentage`, по умолчанию `1.0`).

Чтобы отправлять данные трассировки части рабочих нагрузок в другой бэкенд OpenTelemetry или Zipkin, зарегистрируйте его в [`dataPlane.extensionProviders`](configuration.html#parameters-dataplane-extensionproviders) и укажите его в Telemetry с `selector` в неймспейсе приложения. Не создавайте в `d8-istio` второй Telemetry без селектора ([IST0160](https://istio.io/latest/docs/reference/config/analysis/ist0160/)). Прокси отправляет спаны только одному провайдеру трассировки, поэтому данные трассировки таких рабочих нагрузок попадают в этот бэкенд вместо `deckhouse-tracing`. Другие экспортеры, например SkyWalking, зарегистрировать нельзя. Подробнее о [настройке трассировки через Telemetry API](https://istio.io/latest/docs/tasks/observability/distributed-tracing/telemetry-api/) — в документации Istio.

#### Пример — Telemetry API + Jaeger через Zipkin

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: istio
spec:
  version: 1
  enabled: true
  settings:
    telemetryAPI:
      enabled: true
    tracing:
      enabled: true
      sampling: 25
      collector:
        zipkin:
          address: "jaeger-collector.observability.svc.cluster.local:9411"
```

Дождитесь применения CR `Istio` из `d8-istio`; при проблемах с дашбордами перегенерируйте трафик и перепроверьте сайдкары.

#### Kiali

Для UI в Kiali задайте [`tracing.kiali`](configuration.html#parameters-tracing-kiali) (Jaeger UI + корректный gRPC endpoint для запросов Kiali из кластера).

#### Пример — mesh-wide OTLP через ModuleConfig

Разверните Collector, доступный из меша, включите Telemetry API и укажите [`tracing.collector.opentelemetry`](configuration.html#parameters-tracing-collector-opentelemetry). Модуль добавит провайдер `deckhouse-tracing` и `spec.tracing` в `d8-main` — не дописывайте OTLP вручную в `meshConfig` CR `Istio`.

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: istio
spec:
  version: 1
  enabled: true
  settings:
    telemetryAPI:
      enabled: true
    tracing:
      enabled: true
      sampling: 10
      collector:
        opentelemetry:
          service: opentelemetry-collector.observability.svc.cluster.local
          port: 4317
```

Для HTTP OTLP задайте `collector.opentelemetry.http.path` (и при необходимости `timeout`) в параметре [`tracing.collector.opentelemetry.http`](configuration.html#parameters-tracing-collector-opentelemetry).

Для точечных настроек по рабочим нагрузкам создайте Telemetry с `selector` в неймспейсе приложения и укажите в нём `deckhouse-tracing` или провайдер, зарегистрированный в [`dataPlane.extensionProviders`](configuration.html#parameters-dataplane-extensionproviders).

#### Пример — трассировка только для части приложений

Используйте `selector` (или `targetRef`), чтобы Telemetry применялась только к подходящим подам — пример ниже безопасен с точки зрения IST0160. В одном неймспейсе без селектора может существовать не больше одного объекта `Telemetry`; не создавайте несколько манифестов без селектора в одном неймспейсе.

Зарегистрируйте провайдер в [`dataPlane.extensionProviders`](configuration.html#parameters-dataplane-extensionproviders):

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: istio
spec:
  version: 1
  enabled: true
  settings:
    dataPlane:
      extensionProviders:
      - name: jaeger-zipkin
        zipkin:
          service: jaeger-collector.observability.svc.cluster.local
          port: 9411
```

Укажите его в Telemetry с `selector`:

```yaml
apiVersion: telemetry.istio.io/v1alpha1
kind: Telemetry
metadata:
  name: checkout-tracing
  namespace: shop
spec:
  selector:
    matchLabels:
      app: checkout
  tracing:
  - providers:
    - name: jaeger-zipkin
    randomSamplingPercentage: 100.0
```

#### Пример — отключить отправку спанов (например, у ingress)

В Deckhouse Platform при включённом модуле `ingress-nginx` модуль Istio дополнительно создаёт `Telemetry` `ingress-nginx-disable-span-reporting` в неймспейсе `d8-ingress-nginx` и выставляет `tracing.disableSpanReporting`, чтобы контроллер с `istio-proxy` не отправлял спаны в бэкенд трассировки. Другие случаи — своим объектом:

```yaml
apiVersion: telemetry.istio.io/v1alpha1
kind: Telemetry
metadata:
  name: no-tracing-example
  namespace: my-namespace
spec:
  tracing:
  - disableSpanReporting: true
```

### Возврат к прежнему режиму метрик

```yaml
spec:
  settings:
    telemetryAPI:
      enabled: false
```

Управляемые модулем `Telemetry` для этого режима будут убраны при следующей синхронизации; снова включится прежний `telemetry.v2`.

## Диагностика Istio с помощью istioctl из debug-контейнера

В debug-контейнер Deckhouse Platform входят бинарные файлы `istioctl` для поддерживаемых версий Istio. Они позволяют проверить синхронизацию сайдкаров с control plane, изучить фактическую конфигурацию Envoy в прикладном поде, временно включить подробное логирование прокси и проанализировать конфигурацию меша.

### Запуск debug-контейнера

Запустить debug-контейнер можно одним из следующих способов:

{% tabs debug_container_run %}
{% tab "Через d8 network istio" %}

**Это — рекомендованный способ.**

Команда `d8 network istio` автоматически подготавливает минимальный набор RBAC-ресурсов (ServiceAccount `istioctl-debug`, а также Role и RoleBinding в целевом неймспейсе и в неймспейсе control plane `d8-istio`), запускает интерактивный debug-под из образа ConfigMap `d8-system/debug-container` и удаляет под после завершения сессии. Созданные RBAC-объекты сохраняются в кластере для повторного использования.

Примеры запуска:

Диагностика подов в текущем неймспейсе из kubeconfig:

```shell
d8 network istio
```

Запуск debug-пода в отдельном неймспейсе с доступом к прикладному неймспейсу:

```shell
d8 network istio -n <debug-namespace> --target-namespace <target-namespace>
```

Явное указание образа debug-контейнера (при необходимости):

```shell
d8 network istio --image registry.example/debug:latest
```

Команда выдаёт только права на чтение и `pods/portforward` без возможности изменять конфигурацию Istio:

- в `--target-namespace` — `pods` (`get`, `list`) и `pods/portforward` (`create`) для команд `istioctl proxy-config`;
- в `--istio-namespace` (по умолчанию `d8-istio`) — дополнительно `serviceaccounts` (`get`) и `serviceaccounts/token` (`create`), которые нужны `istioctl` для аутентификации RPC-запросов к `istiod` (например, `istioctl proxy-status` и `istioctl remote-clusters`).

{% endtab %}
{% tab "Вручную через d8 k" %}

Если утилита `d8 network istio` недоступна или RBAC-ресурсы необходимо применять отдельно, создайте ServiceAccount и выдайте права на нужные неймспейсы вручную. Ниже приведён минимальный манифест для работы `istioctl proxy-config` с подами в одном прикладном неймспейсе:

```yaml
apiVersion: v1
kind: ServiceAccount
metadata:
  name: istioctl-debug
  namespace: <debug-namespace>
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: istioctl-debug
  namespace: <target-namespace>
rules:
  - apiGroups: [""]
    resources:
      - pods
    verbs:
      - get
      - list
  - apiGroups: [""]
    resources:
      - pods/portforward
    verbs:
      - create
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: istioctl-debug
  namespace: <target-namespace>
subjects:
  - kind: ServiceAccount
    name: istioctl-debug
    namespace: <debug-namespace>
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: istioctl-debug
```

Замените `<debug-namespace>` на неймспейс, в котором будет создан временный debug-под, а `<target-namespace>` — на неймспейс прикладного пода, который нужно проверить. Создайте ресурсы Role и RoleBinding для каждого целевого неймспейса, где `istioctl` должен получать доступ к подам. Чтобы дополнительно использовать команды, обращающиеся к `istiod` (`istioctl proxy-status`, `istioctl remote-clusters`), выдайте аналогичные права в неймспейсе `d8-istio` и добавьте в Role доступ к `serviceaccounts` (`get`) и `serviceaccounts/token` (`create`).

Этот RBAC-манифест (как и RBAC, создаваемый `d8 network istio`) рассчитан на команды, которые обращаются к поду напрямую, например, к ресурсу вида `<pod-name>.<target-namespace>`. Если использовать имена типизированных ресурсов, например `deployment/<name>`, выдайте дополнительный доступ на чтение этих типов ресурсов, чтобы `istioctl` смог определить соответствующие поды.

{% alert level="warning" %}
Создание подов в системных неймспейсах, таких как `d8-system`, и использование системных ServiceAccount, таких как `deckhouse`, обычно требует прав уровня `cluster-admin`. Используйте отдельный ServiceAccount с минимально необходимыми правами.
{% endalert %}

Запустите временный debug-под со встроенным debug-образом:

```shell
IMG="$(d8 k -n d8-system get cm debug-container -o jsonpath='{.data.image}')"

d8 k -n <debug-namespace> run istioctl-debug \
  --rm -it \
  --restart=Never \
  --image="$IMG" \
  --overrides='{"spec":{"serviceAccountName":"istioctl-debug","automountServiceAccountToken":true}}' \
  -- bash
```

{% endtab %}
{% endtabs %}

#### Выбор версии istioctl

Внутри debug-контейнера выберите минорную версию Istio, которая соответствует нужной ревизии control plane:

```shell
export ISTIOCTL_VERSION=1.29
```

Доступные значения: `1.25`, `1.27` и `1.29` (также принимаются имена ревизий вида `v1x29`). Обёртка `istioctl` автоматически формирует временный kubeconfig из токена ServiceAccount пода и вызывает соответствующий бинарный файл. При наличии настроенного kubeconfig можно запускать бинарные файлы напрямую: `istioctl-1.25`, `istioctl-1.27` или `istioctl-1.29`.

{% alert level="info" %}
Каждый бинарный файл `istioctl` в Deckhouse Platform собран с системным неймспейсом `d8-istio` по умолчанию и жёстко привязан к своей ревизии control plane (`v1x25`, `v1x27` или `v1x29`). Указывать флаги `-i d8-istio` и `--revision` не требуется. Чтобы проверить другую ревизию в кластере, переключите `ISTIOCTL_VERSION`.
{% endalert %}

### Что можно проанализировать с помощью istioctl

Проверки, которые можно выполнить с помощью `istioctl`, описаны в таблице:

| Задача | Команда | Что позволяет выяснить | Достаточно RBAC от `d8 network istio` |
|---|---|---|---|
| Статус синхронизации сайдкаров | `istioctl ps` (`proxy-status`) | Какие поды подключены к `istiod`, синхронизирована ли xDS-конфигурация и на какой версии работает прокси | Да |
| Конфигурация Envoy в поде | `istioctl pc <subcommand>` (`proxy-config`) | Фактические слушатели, маршруты, кластеры, эндпоинты и mTLS-сертификаты конкретного сайдкара | Да |
| Отладочные логи Envoy | `istioctl pc log` | Временно поднять уровень логирования нужных подсистем Envoy (`rbac`, `router`, `http`) без перезапуска пода | Да |
| Состояние мультикластера | `istioctl remote-clusters` | Синхронизированы ли удалённые кластеры с `istiod` | Да |
| Проверка манифестов и конфликтов | `istioctl analyze` | Поиск ошибок и предупреждений в ресурсах Istio и Kubernetes | Нет (нужны права на чтение ресурсов) |

Для команд `istioctl pc` у целевого пода должен быть добавлен сайдкар `istio-proxy`. Если у целевого пода нет сайдкара, административный порт Envoy `15000` будет недоступен.

### Проверка синхронизации сайдкаров с control plane (proxy-status)

Если вы применили VirtualService, DestinationRule или AuthorizationPolicy, но поведение трафика не изменилось, начните с проверки синхронизации xDS между `istiod` и сайдкарами:

```shell
istioctl ps
```

Пример вывода:

<!-- markdownlint-disable MD031 -->
```console
NAME                                CLUSTER        CDS        LDS        EDS        RDS        ECDS         ISTIOD                           VERSION
checkout-7d9c8b4f6-x9k2m.shop       Kubernetes     SYNCED     SYNCED     SYNCED     SYNCED     NOT SENT     istiod-v1x29-5c9d8b7f6-q2w3e     1.29.6
payment-6b8f5c7d9-m4n7p.shop        Kubernetes     SYNCED     STALE      SYNCED     SYNCED     NOT SENT     istiod-v1x29-5c9d8b7f6-q2w3e     1.29.6
legacy-api-5f7c9d8b6-t4r5y.shop     Kubernetes     SYNCED     SYNCED     SYNCED     SYNCED     NOT SENT     istiod-v1x29-5c9d8b7f6-q2w3e     1.27.9
```
{: .nowrap-default }
<!-- markdownlint-enable MD031 -->

Как интерпретировать результаты:

- Столбцы `CDS` (Clusters), `LDS` (Listeners), `EDS` (Endpoints), `RDS` (Routes) и `ECDS` (Extension Configs) отражают статус доставки соответствующих типов xDS-конфигурации:
  - `SYNCED` — сайдкар подтвердил применение последней конфигурации от `istiod`.
  - `NOT SENT` — для этого пода `istiod` не отправлял конфигурации данного типа (например, для `ECDS` это нормальное состояние, если не используются WasmPlugin или дополнительные extension-конфигурации).
  - `STALE` — `istiod` отправил обновление, но Envoy его не подтвердил (или отклонил). В примере выше у пода `payment-6b8f5c7d9-m4n7p.shop` колонка `LDS` находится в состоянии `STALE`: значит, новые правила на уровне слушателей до этого пода не дошли.
- Чтобы увидеть точное расхождение между тем, что сформировал `istiod`, и тем, что сейчас загружено в Envoy, передайте имя пода:

  ```shell
  istioctl ps payment-6b8f5c7d9-m4n7p.shop
  ```

  Если в diff видны отклонённые конфигурации, проверьте логи контейнера `istio-proxy` этого пода и логи `istiod` — обычно там указана конкретная ошибка валидации Envoy (например, конфликт в `EnvoyFilter` или некорректный TLS-параметр).
- Столбцы `ISTIOD` и `VERSION` помогают во время обновлений Istio: в примере под `legacy-api-5f7c9d8b6-t4r5y.shop` подключён к `istiod-v1x29`, но его сайдкар ещё работает на версии `1.27.9`, поэтому его нужно пересоздать.

### Диагностика маршрутизации, эндпоинтов и mTLS в Envoy (proxy-config)

Внутри Envoy исходящий запрос проходит цепочку `listener -> route -> cluster -> endpoint` (плюс `secret` для mTLS). Команда `istioctl pc` позволяет последовательно проверить каждый этап на конкретном поде.

Ниже разобран типовой сценарий: сервис `checkout` в неймспейсе `shop` отправляет запросы на `payment.shop.svc.cluster.local:8080`, и часть запросов завершается ошибкой `503` или уходит не в тот `subset`.

#### 1. Проверка маршрутов и кластеров (routes, clusters)

Проверьте, какой маршрут и в какой upstream-кластер выбрал Envoy для порта `8080`:

```shell
istioctl pc routes checkout-7d9c8b4f6-x9k2m.shop --name 8080
```

Пример вывода:

<!-- markdownlint-disable MD031 -->
```console
NAME     VHOST NAME                               DOMAINS                                 MATCH     VIRTUAL SERVICE
8080     payment.shop.svc.cluster.local:8080      payment, payment.shop + 1 more...       /*        payment-routing.shop
```
{: .nowrap-default }
<!-- markdownlint-enable MD031 -->

Затем проверьте соответствующие кластеры Envoy:

```shell
istioctl pc clusters checkout-7d9c8b4f6-x9k2m.shop --fqdn payment.shop.svc.cluster.local
```

Пример вывода:

<!-- markdownlint-disable MD031 -->
```console
SERVICE FQDN                       PORT     SUBSET     DIRECTION     TYPE     DESTINATION RULE
payment.shop.svc.cluster.local     8080     -          outbound      EDS      payment-cb.shop
payment.shop.svc.cluster.local     8080     v1         outbound      EDS      payment-cb.shop
payment.shop.svc.cluster.local     8080     v2         outbound      EDS      payment-cb.shop
```
{: .nowrap-default }
<!-- markdownlint-enable MD031 -->

Как интерпретировать результаты:

- В `routes` столбец `VIRTUAL SERVICE` подтверждает, что VirtualService `payment-routing.shop` действительно попал в таблицу маршрутизации пода `checkout`. Если вместо ожидаемого имени указано пустое значение или маршрут отсутствует, проверьте `hosts` в VirtualService, поле `exportTo` и ограничения `Sidecar.egress`.
- В `clusters` столбец `DESTINATION RULE` показывает, что DestinationRule `payment-cb.shop` применён, а сабсеты `v1` и `v2` созданы. Если нужного `SUBSET` нет, запросы с маршрутизацией в этот `subset` будут завершаться ошибкой `503` (`NR` — `no_route` или `UH` — `no_healthy_upstream`).
- Если при проверке без фильтра `--fqdn` сервис не находится, а запросы уходят в `BlackHoleCluster` или `PassthroughCluster`, значит сервис неизвестен мешу (нет Service или ServiceEntry, либо его скрывает ресурс Sidecar).

#### 2. Проверка доступности бэкендов (endpoints)

Посмотрите список конкретных IP-адресов подов и их состояние с точки зрения Envoy:

```shell
istioctl pc endpoints checkout-7d9c8b4f6-x9k2m.shop \
  --cluster "outbound|8080|v1|payment.shop.svc.cluster.local"
```

Пример вывода:

<!-- markdownlint-disable MD031 -->
```console
ENDPOINT             STATUS      OUTLIER CHECK     CLUSTER
10.111.12.41:8080    HEALTHY     OK                outbound|8080|v1|payment.shop.svc.cluster.local
10.111.12.42:8080    HEALTHY     FAILED            outbound|8080|v1|payment.shop.svc.cluster.local
```
{: .nowrap-default }
<!-- markdownlint-enable MD031 -->

Как интерпретировать результаты:

- `STATUS: HEALTHY` и `OUTLIER CHECK: OK` для `10.111.12.41:8080` — Envoy считает эндпоинт рабочим и отправляет на него трафик.
- `OUTLIER CHECK: FAILED` для `10.111.12.42:8080` — несмотря на то что Kubernetes по-прежнему считает под `Ready`, механизм Circuit Breaker (`outlierDetection` в DestinationRule) временно исключил этот эндпоинт из балансировки из-за серии ошибок 5xx или таймаутов. Если все эндпоинты перейдут в `FAILED`, клиент начнёт получать `503 UH` (`no healthy upstream`).
- Если команда вернула пустой список для кластера с сабсетом (`v1`), проверьте совпадение лейблов в `DestinationRule.spec.subsets` с лейблами подов и наличие готовых адресов в EndpointSlice.

#### 3. Проверка mTLS-сертификатов (secret)

При ошибках TLS-соединений (`503 UF`, `reset reason: connection failure`) проверьте сертификаты, загруженные в сайдкар:

```shell
istioctl pc secret checkout-7d9c8b4f6-x9k2m.shop
```

Пример вывода:

<!-- markdownlint-disable MD031 -->
```console
RESOURCE NAME     TYPE           STATUS     VALID CERT     SERIAL NUMBER        NOT AFTER                NOT BEFORE
default           Cert Chain     ACTIVE     true           1000000000000001     2026-12-09T10:15:00Z     2026-12-08T10:13:00Z
ROOTCA            CA             ACTIVE     true           1000000000000000     2036-12-05T10:00:00Z     2026-12-08T10:00:00Z
```
{: .nowrap-default }
<!-- markdownlint-enable MD031 -->

Как интерпретировать результаты:

- Убедитесь, что оба ресурса (`default` — рабочий сертификат пода, `ROOTCA` — корневой сертификат меша) имеют `STATUS: ACTIVE`, `VALID CERT: true` и актуальный срок действия в `NOT AFTER`.
- Если `default` отсутствует или просрочен, сайдкар не смог получить или обновить сертификат у `istiod` — проверьте сетевую связность до `istiod` и логи `istio-proxy`.
- При использовании федерации, мультикластера или собственного CA сравните `SERIAL NUMBER` и `NOT AFTER` у `ROOTCA` на клиенте и сервере, чтобы убедиться, что оба пода доверяют одной цепочке сертификатов.

#### 4. Детальный вывод в JSON и временная отладка логов (log)

Если табличного вывода недостаточно (например, нужно посмотреть точные таймауты, политики retry, TLS-контекст или правила RBAC в фильтрах), запросите вывод в формате JSON или полный дамп конфигурации:

Детальная конфигурация конкретного кластера (таймауты, outlierDetection, TLS):

```shell
istioctl pc cluster checkout-7d9c8b4f6-x9k2m.shop \
  --fqdn payment.shop.svc.cluster.local -o json
```

Полный дамп конфигурации Envoy (listeners, routes, clusters, endpoints, bootstrap):

```shell
istioctl pc all checkout-7d9c8b4f6-x9k2m.shop
```

Для разбора ошибок авторизации (`403 RBAC: access denied`) или неожиданного выбора маршрута можно временно включить подробное логирование отдельных логгеров Envoy без перезапуска пода:

Включить debug-логирование для RBAC и маршрутизации на целевом поде:

```shell
istioctl pc log payment-6b8f5c7d9-m4n7p.shop --level rbac:debug,router:debug
```

После диагностики вернуть стандартный уровень логирования:

```shell
istioctl pc log payment-6b8f5c7d9-m4n7p.shop --level warning
```

После включения `rbac:debug` в логах контейнера `istio-proxy` (для получения логов используется команда `d8 k -n shop logs payment-6b8f5c7d9-m4n7p -c istio-proxy`) появятся точные причины отклонения запроса (какая политика `AuthorizationPolicy` сработала и какие атрибуты — `principal`, заголовки, путь — передал клиент).

### Проверка мультикластера (remote-clusters) и анализ конфигурации (analyze)

В мультикластерной конфигурации `istioctl remote-clusters` (работает с правами, которые выдаёт `d8 network istio`) показывает, подключены ли удалённые кластеры к `istiod` и синхронизированы ли их секреты доступа:

```shell
istioctl remote-clusters
```

Если для удалённого кластера статус отличается от `synced`, проверьте секрет подключения и доступность API-сервера удалённого кластера из `istiod`.

Для статической проверки манифестов Istio и выявления ошибок конфигурации (например, ссылки из VirtualService на несуществующий `subset`, конфликтующих Gateway, некорректных лейблов инъекции) используется команда `istioctl analyze`:

```shell
istioctl analyze -n <target-namespace>
```

Пример вывода:

```text
Warning [IST0101] (VirtualService shop/payment-routing) Referenced host+subset in destinationrule not found: "payment.shop.svc.cluster.local+v3"
```

Такое предупреждение сразу указывает на причину ошибок маршрутизации: в VirtualService `shop/payment-routing` указан `subset: v3`, который отсутствует в DestinationRule для `payment.shop.svc.cluster.local`.

{% alert level="warning" %}
Ни `d8 network istio`, ни приведённого выше минимального RBAC-манифеста недостаточно для выполнения `istioctl analyze` или `istioctl analyze -A`. Эти команды требуют дополнительных прав только на чтение неймспейсов, а также Kubernetes- и Istio-ресурсов, которые проверяют анализаторы. Выдавайте такие права отдельно в соответствии с вашей политикой безопасности.

В редакции Ultimate/EE для регулярной автоматической проверки конфигурации с экспортом результатов в Prometheus и Grafana также доступен встроенный анализатор — параметр [`configAnalysis.enabled`](configuration.html#parameters-configanalysis-enabled).
{% endalert %}

## Ограничения режима перенаправления прикладного трафика CNIPlugin

Описанное ниже ограничение касается только обычных сайдкаров, которые по умолчанию добавляет Istio 1.25. [Нативный сайдкар](./#нативные-сайдкары) запускается раньше прикладных init-контейнеров, поэтому их трафик проходит через меш так же, как остальной трафик пода.

В отличие от режима `InitContainer`, настройка перенаправления осуществляется в момент создании пода, а не в момент срабатывания init-контейнера `istio-init`. Это значит, что прикладные init-контейнеры не смогут взаимодействовать с остальными сервисами так как весь трафик будет перенаправлен на обработку в sidecar-контейнер `istio-proxy`, который ещё не запущен. Обходные пути:

* Запустить прикладной init-контейнер от пользователя с uid `1337`. Запросы данного пользователя не перехватываются под управление Istio.
* Исключить IP-адрес или порт сервиса из-под контроля Istio с помощью аннотаций `traffic.sidecar.istio.io/excludeOutboundIPRanges` или `traffic.sidecar.istio.io/excludeOutboundPorts`.

{% alert level="warning" %}
Каждый из обходных вариантов выводит трафик из-под контроля Istio и отключает шифрование между прикладными сервисами.

UID `1337` зарезервирован Istio для сайдкар-контейнера `istio-proxy`. Не запускайте прикладные контейнеры с этим UID — их трафик полностью обойдёт Istio (без правил маршрутизации, mTLS и телеметрии). Используйте UID `1337` только в init-контейнерах, когда сетевые запросы нужны до запуска сайдкара.
{% endalert %}

## Обновление Istio

### Обновление control plane Istio

* Deckhouse Platform позволяет установить несколько версий control plane одновременно:
  * Одна глобальная, обслуживает неймспейсы или поды без явного указания версии (лейбл у неймспейсов `istio-injection: enabled`). Настраивается параметром [`globalVersion`](configuration.html#parameters-globalversion).
  * Остальные — дополнительные, обслуживают неймспейсы или поды с явным указанием версии (лейбл у неймспейса или пода `istio.io/rev: v1x27`). Настраиваются параметром [`additionalVersions`](configuration.html#parameters-additionalversions). Лейбл `istio.io/rev` на поде учитывается, только если на его неймспейсе нет ни лейбла `istio-injection`, ни лейбла `istio.io/rev`.
* Istio заявляет обратную совместимость между data plane и control plane в диапазоне двух минорных версий:
![Istio data-plane and control-plane compatibility](images/istio-extended-support.png)
* Алгоритм обновления (для примера, с версии `1.25` на версию `1.27`):
  * Добавить желаемую версию в параметр модуля [additionalVersions](configuration.html#parameters-additionalversions) (`additionalVersions: ["1.27"]`).
* Дождаться появления соответствующего пода `istiod-v1x27-xxx-yyy` в неймспейсе `d8-istio`.
* Для каждого прикладного неймспейса, где включён Istio:
  * поменять лейбл `istio-injection: enabled` на `istio.io/rev: v1x27`;
  * по очереди пересоздать поды в неймспейсе, параллельно контролируя работоспособность приложения.
* Поменять настройку `globalVersion` на `1.27` и удалить `additionalVersions`.
* Убедиться, что старый под `istiod` удалился.
* Поменять лейблы прикладных неймспейсов на `istio-injection: enabled`.

Чтобы найти все поды под управлением старой ревизии Istio (в примере — версия 1.25), выполните команду:

```shell
d8 k get pods -A -o json | jq --arg revision "v1x25" \
  '.items[] | select(.metadata.annotations."sidecar.istio.io/status" // "{}" | fromjson |
   .revision == $revision) | .metadata.namespace + "/" + .metadata.name'
```

<span id="auto-upgrading-istio-data-plane"></span>

### Автоматическое обновление data plane Istio

{% alert level="warning" %}Доступно в редакциях Enterprise Edition, Ultimate, Certified Security Edition Pro, Certified Pro.{% endalert %}

Для автоматизации обновления istio-сайдкаров установите лейбл `istio.deckhouse.io/auto-upgrade="true"` на `Namespace` либо на отдельный ресурс — `Deployment`, `DaemonSet` или `StatefulSet`.

Автоматическое обновление срабатывает, когда у пода с istio-сайдкаром текущая версия data plane отличается от желаемой. Добавление версии в параметр [`additionalVersions`](configuration.html#parameters-additionalversions) само по себе не перезапускает прикладные поды. Обычно расхождение появляется в следующих случаях:

* изменился параметр [`globalVersion`](configuration.html#parameters-globalversion) для неймспейса, где используется глобальная версия Istio (`istio-injection=enabled` или `istio.io/rev=default`);
* изменился лейбл `istio.io/rev` на неймспейсе или на поде в неймспейсе без лейблов `istio-injection` и `istio.io/rev`;
* обновилась патч-версия установленного control plane.

Перед перезапуском рабочей нагрузки модуль проверяет, что соответствующий control plane установлен и готов к работе. Затем модуль добавляет или обновляет аннотацию `istio.deckhouse.io/full-version` в `spec.template.metadata.annotations`, а Kubernetes выполняет штатный rollout. В одном неймспейсе модуль не начинает обновлять следующую рабочую нагрузку, пока предыдущая обновляемая рабочая нагрузка не готова.

Лейбл `istio.deckhouse.io/auto-upgrade="true"` должен быть установлен на той же сущности, которая определяет использование Istio для рабочей нагрузки:

* Если инъекция включена на уровне неймспейса с помощью `istio-injection=enabled`, `istio.io/rev=<REVISION>` или `istio.io/rev=default`, лейбл `istio.deckhouse.io/auto-upgrade="true"` можно установить на этот же неймспейс.
* Если сайдкар включён на уровне рабочей нагрузки или pod template, например с помощью `sidecar.istio.io/inject="true"`, установите `istio.deckhouse.io/auto-upgrade="true"` на соответствующий Deployment, DaemonSet или StatefulSet.
* Неймспейс с одним только лейблом `istio.deckhouse.io/auto-upgrade="true"` не включает автоматическое обновление рабочей нагрузки, если инъекция настроена только на уровне рабочей нагрузки или pod template.

Автоматическое обновление поддерживается только для ресурсов Deployment, DaemonSet и StatefulSet. Ресурсы Job, CronJob, отдельные поды и кастомные контроллеры, в том числе Kruise `AdvancedDaemonSet`, не обрабатываются. Если ingress-контроллера управляется через `AdvancedDaemonSet`, лейбл `istio.deckhouse.io/auto-upgrade="true"` на таком ресурсе будет проигнорирован. Обновляйте такие ingress-контроллеры вручную по процедуре [обновления control plane Istio](#обновление-control-plane-istio) и в разделе [Ingress NGINX](#ingress-nginx).

Для обнаружения подов, у которых патч-версия data plane отличается от версии control plane (сценарий, который закрывает автоматическое обновление), используйте алерт [`D8IstioDataPlaneVersionMismatch`](/products/kubernetes-platform/documentation/v1/reference/alerts.html#istio-d8istiodataplaneversionmismatch). Алерт [`D8IstioActualDataPlaneVersionNotEqualDesired`](/products/kubernetes-platform/documentation/v1/reference/alerts.html#istio-d8istioactualdataplaneversionnotequaldesired) сигнализирует о несовпадении ревизии Istio и обычно требует изменения лейблов неймспейса или пода перед обновлением сайдкаров.

{% alert level="warning" %}
Не удаляйте старый control plane Istio вручную во время обновления. Старый `istiod` и связанные с ним ресурсы удаляются автоматически после того, как в кластере не останется сайдкаров, подключённых к старой ревизии. Ручное удаление может нарушить штатную автоматику обновления.
{% endalert %}

## Настройка ресурсов istio-proxy sidecar

Для переопределения глобальных ограничений ресурсов для сайдкара istio-proxy в отдельных рабочих нагрузках используются аннотации. Поддерживаются следующие аннотации:

### Поддерживаемые аннотации

| Аннотация                          | Описание                   | Пример значения |
|-------------------------------------|----------------------------|---------------|
| `sidecar.istio.io/proxyCPU`         | Запрос CPU для сайдкара    | `200m`        |
| `sidecar.istio.io/proxyCPULimit`    | Лимит CPU для сайдкара     | `"1"`         |
| `sidecar.istio.io/proxyMemory`      | Запрос памяти для сайдкара | `128Mi`       |
| `sidecar.istio.io/proxyMemoryLimit` | Лимит памяти для сайдкара  | `512Mi`       |

### Примеры конфигурации

Для Deployment:

```yaml
apiVersion: apps/v1
kind: Deployment
metadata:
# ...
spec:
  template:
    metadata:
      annotations:
          sidecar.istio.io/proxyCPU: 200m
          sidecar.istio.io/proxyCPULimit: "1"
          sidecar.istio.io/proxyMemory: 128Mi
          sidecar.istio.io/proxyMemoryLimit: 512Mi
# ... остальная часть манифеста
```

Для ReplicaSet:

```yaml
apiVersion: apps/v1
kind: ReplicaSet
metadata:
# ...
spec:
  template:
    metadata:
      annotations:
          sidecar.istio.io/proxyCPU: 200m
          sidecar.istio.io/proxyCPULimit: "1"
          sidecar.istio.io/proxyMemory: 128Mi
          sidecar.istio.io/proxyMemoryLimit: 512Mi
# ... остальная часть манифеста
```

Для Pod:

```yaml
apiVersion: v1
kind: Pod
metadata:
  annotations:
    sidecar.istio.io/proxyCPU: 200m
    sidecar.istio.io/proxyCPULimit: "1"
    sidecar.istio.io/proxyMemory: 128Mi
    sidecar.istio.io/proxyMemoryLimit: 512Mi
# ... остальная часть манифеста
```

{% alert level="warning" %}Все четыре параметра должны быть указаны вместе — `sidecar.istio.io/proxyCPU`, `sidecar.istio.io/proxyCPULimit`, `sidecar.istio.io/proxyMemory` и `sidecar.istio.io/proxyMemoryLimit`. Частичная конфигурация не поддерживается.{% endalert %}

## Предоставление собственного CA через ссылку на секрет

Вместо того чтобы указывать сертификат и ключ CA непосредственно в конфигурации модуля (через `ca.cert` и `ca.key`), можно сослаться на существующий секрет с помощью параметра [`ca.secretRef`](configuration.html#parameters-ca-secretref). Это позволяет выпустить CA любым удобным способом, например с помощью cert-manager (self-signed issuer, Vault issuer и т. д.).

Секрет, на который указывает ссылка, может быть в одном из следующих форматов (определяется автоматически):

- секрет cert-manager типа `kubernetes.io/tls` с ключами `tls.crt`, `tls.key` и `ca.crt`;
- нативный секрет Istio `cacerts` с ключами `ca-cert.pem`, `ca-key.pem`, `cert-chain.pem` и `root-cert.pem`.

Подписывающий сертификат должен быть CA-сертификатом (`isCA: true` / `basicConstraints = CA:TRUE`), ключ которого ему соответствует.

### Пример: самоподписанный CA, выпущенный cert-manager

```yaml
apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: istio-ca
  namespace: my-pki
spec:
  secretName: istio-ca
  commonName: istiod-ca
  isCA: true
  usages:
    - digital signature
    - key encipherment
    - cert sign
  issuerRef:
    kind: Issuer
    name: selfsigned-issuer
```

### Пример: промежуточный CA (выпущен через Vault Issuer cert-manager)

Если у вас уже развёрнут HashiCorp Vault PKI, можно поручить cert-manager выпустить CA для Istio как промежуточный, подписанный вашим корневым/промежуточным CA из Vault. Полученный секрет имеет точно такую же структуру и определяется автоматически тем же способом — единственное требование `isCA: true`.

```yaml
apiVersion: cert-manager.io/v1
kind: Issuer
metadata:
  name: vault-issuer
  namespace: my-pki
spec:
  vault:
    # Путь роли промежуточного PKI, которой разрешено выпускать CA-сертификаты.
    path: pki_int/sign/istio-ca
    server: https://vault.example.com:8200
    # Vault должен возвращать цепочку CA, чтобы ca.crt содержал корень.
    caBundle: <Vault CA bundle в base64>
    auth:
      kubernetes:
        role: istio-ca-issuer
        mountPath: /v1/auth/kubernetes
        serviceAccountRef:
          name: cert-manager
---
apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: istio-ca
  namespace: my-pki
spec:
  secretName: istio-ca
  commonName: istiod-ca
  # Обязательно: выпускаемый сертификат сам должен быть CA, чтобы istiod мог подписывать сертификаты рабочих нагрузок.
  isCA: true
  duration: 87600h    # 10 лет, скорректируйте под свою политику ротации
  usages:
    - digital signature
    - key encipherment
    - cert sign
    - crl sign
  issuerRef:
    kind: Issuer
    name: vault-issuer
```

{% alert level="warning" %}
Роль Vault PKI должна разрешать выпуск CA-сертификатов (`isCA`), а issuer должен возвращать цепочку CA, чтобы `ca.crt` содержал корень Vault. Иначе модуль не сможет определить корень, а проверка leaf-сертификата завершится ошибкой и заблокирует развёртывание.
{% endalert %}

Затем сошлитесь на полученный секрет в конфигурации модуля (одинаково для обоих примеров выше):

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: istio
spec:
  version: 3
  enabled: true
  settings:
    ca:
      secretRef:
        name: istio-ca
        namespace: my-pki
```

{% alert level="info" %}
Если `namespace` не указан, секрет ищется в неймспейсе `d8-istio`.
{% endalert %}

{% alert level="warning" %}
Если секрет, на который указывает ссылка, отсутствует или имеет некорректный формат при первом разрешении данного `secretRef`, модуль не продолжит работу до устранения проблемы. Молчаливого отката к самоподписанному CA — или к любому CA, использовавшемуся до настройки этого `secretRef`, — не произойдёт, чтобы не оказаться неожиданно на постороннем CA.

Если тот же `secretRef` ранее был успешно разрешён, а затем стал недоступен или некорректен (например, оказался временно удалён во время ротации или у его цепочки истёк срок действия), модуль продолжит использовать последний успешно разрешённый CA, а не остановит работу с ошибкой. Модуль никогда не переключается на другой CA по собственной инициативе — он лишь повторно использует ровно тот материал, с которым уже работает istiod, — поэтому уже работающий меш не деградирует, пока устраняется проблема с источником. Перенаправление `secretRef` на другой секрет считается первым разрешением: если новый секрет разрешить не удаётся, модуль останавливается с ошибкой, а не продолжает использовать предыдущий CA.
{% endalert %}

{% alert level="info" %}
Секрет, на который указывает ссылка, перечитывается каждые 5 минут, поэтому изменения в исходном секрете могут распространяться с задержкой.

При ротации промежуточного CA не изменяйте корневой сертификат. Модуль публикует `root-cert.pem` (доверенный корневой сертификат `ca.crt`) в качестве `caBundle` для вебхуков и использует его как корень доверия для рабочих нагрузок, тогда как подписывающий (промежуточный) сертификат может меняться. Ротация промежуточного сертификата при неизменном корневом сертификате проходит бесшовно. Смена корневого сертификата затрагивает доверие всего меша, поэтому во время перехода старый и новый корневые сертификаты должны одновременно присутствовать в наборе доверенных корневых сертификатов.
{% endalert %}

### Возврат к самоподписанному CA

Удаление `ca.secretRef` (или inline-поля `ca.cert`) из конфигурации модуля само по себе не переключает меш обратно на автоматически сгенерированный самоподписанный CA. Модуль намеренно сохраняет последний опубликованный CA — хранящийся в секрете d8-istio/cacerts — чтобы уже работающий меш не был неявно ротирован: ротация корневого сертификата разрывает mTLS во всём кластере, пока каждая рабочая нагрузка не начнёт доверять новому корню.

Чтобы намеренно вернуться к самоподписанному CA:

1. Удалите конфигурацию `ca.secretRef` (или `ca.cert`) из ModuleConfig `istio`.
2. Удалите принадлежащий модулю секрет `d8-istio/cacerts`:

   ```shell
   d8 k -n d8-istio delete secret cacerts
   ```

3. Перезапустите под Deckhouse, чтобы модуль сбросил последний опубликованный CA, который он держит в памяти:

   ```shell
   d8 k -n d8-system rollout restart deployment deckhouse
   ```

{% alert level="warning" %}
Это изменение доверия в масштабе всего кластера, и оно приводит к перезагрузке подов: istiod перепубликует новый корень в качестве `caBundle` для вебхуков, а рабочие нагрузки должны начать ему доверять. Выполняйте во время окна обслуживания.
{% endalert %}
