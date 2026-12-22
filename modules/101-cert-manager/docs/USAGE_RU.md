---
title: "Модуль cert-manager: примеры конфигурации"
---


## Пример заказа сертификата

```yaml
apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: example-com                          # Имя сертификата, через него потом можно смотреть статус.
  namespace: default
spec:
  secretName: example-com-tls                # Название Secret'а, в который положить приватный ключ и сертификат.
  issuerRef:
    kind: ClusterIssuer                      # Ссылка на "выдаватель" сертификатов, см. подробнее ниже.
    name: letsencrypt
  commonName: example.com                    # Основной домен сертификата.
  dnsNames:                                  # Дополнительные домены сертификата (как минимум одно DNS-имя или IP-адрес должны быть указаны).
  - www.example.com
  - admin.example.com
```

При этом:
* создается отдельный Ingress-ресурс на время прохождения challenge'а (соответственно, аутентификация и whitelist основного Ingress не будут мешать);
* можно заказать один сертификат на несколько Ingress-ресурсов (и он не отвалится при удалении того, в котором была аннотация `tls-acme`);
* можно заказать сертификат с дополнительными именами (как в примере);
* можно валидировать разные домены, входящие в один сертификат, через разные Ingress-контроллеры.

Подробнее можно прочитать [в документации cert-manager](https://cert-manager.io/docs/tutorials/acme/http-validation/).

## Выбор IngressClass для HTTP-01

Если [ClusterResourceGrantPolicy](/modules/multitenancy-manager/cr.html#clusterresourcegrantpolicy) ограничивает выбор IngressClass, укажите класс, доступный проекту.

В ресурсе Issuer в неймспейсе проекта Deckhouse Platform проверяет каждую настройку HTTP-01 в `spec.acme.solvers[*].http01.ingress`.
Поля `ingressClassName` и устаревшее `class`, а также аннотация `kubernetes.io/ingress.class` в `ingressTemplate.metadata.annotations` проверяются независимо друг от друга.
На ClusterIssuer эта проверка не распространяется.

При создании Issuer ссылка на недоступный класс приводит к отклонению запроса.
При обновлении можно оставить такую ссылку без изменений. При переносе имени класса в другое поле или аннотацию Deckhouse Platform проверяет его заново.

Deckhouse Platform не заполняет пропущенные поля Issuer. Если оставить `http01.ingress` пустым, Issuer пройдёт проверку.
Когда cert-manager создаёт Ingress для проверки HTTP-01 (Challenge), API-сервер Kubernetes назначает IngressClass по умолчанию, если он настроен. Если класс в Ingress не задан, при проверке доступа используется `nginx`.
Если политика проекта запрещает этот класс, создать Ingress и выпустить сертификат не удастся.

## Заказ wildcard-сертификата с DNS в Cloudflare

1. Получим `Global API Key` и `Email Address`:
   * Заходим на страницу: <https://dash.cloudflare.com/profile>.
   * В самом верху страницы написана ваша почта под `Email Address`.
   * В самом низу страницы жмем на кнопку `View` напротив `Global API Key`.

   В результате этого мы получаем ключ для взаимодействия с API Cloudflare и почту, на которую зарегистрирован аккаунт.

2. Редактируем [настройки модуля cert-manager](configuration.html) и добавляем такую секцию:

   ```yaml
   settings:
     cloudflareGlobalAPIKey: APIkey
     cloudflareEmail: some@mail.somedomain
   ```

   или

   ```yaml
   settings:
     cloudflareAPIToken: some-token
     cloudflareEmail: some@mail.somedomain
   ```

   После этого Deckhouse автоматически создаст ClusterIssuer и Secret для Cloudflare в namespace `d8-cert-manager`.

   * Конфигурация с помощью [APIToken](https://cert-manager.io/docs/configuration/acme/dns01/cloudflare/#api-tokens) является рекомендуемой и более безопасной.

3. Создаем Certificate с проверкой с помощью провайдера Cloudflare. Данная возможность появится только при указании настройки `cloudflareGlobalAPIKey` и `cloudflareEmail` в Deckhouse:

   ```yaml
   apiVersion: cert-manager.io/v1
   kind: Certificate
   metadata:
     name: domain-wildcard
     namespace: app-namespace
   spec:
     secretName: tls-wildcard
     issuerRef:
       name: cloudflare
       kind: ClusterIssuer
     commonName: "*.domain.com"
     dnsNames:
     - "*.domain.com"
   ```

4. Создаем Ingress:

   ```yaml
   apiVersion: networking.k8s.io/v1
   kind: Ingress
   metadata:
     name: domain-wildcard
     namespace: app-namespace
   spec:
     ingressClassName: nginx
     rules:
     - host: "*.domain.com"
       http:
         paths:
         - backend:
             service:
               name: svc-web
               port:
                 number: 80
           path: /
     tls:
     - hosts:
       - "*.domain.com"
       secretName: tls-wildcard
   ```

## Заказ wildcard-сертификата с DNS в Route53

1. Создаем пользователя с необходимыми правами.

   * Заходим на [страницу управления политиками](https://console.aws.amazon.com/iam/home?region=us-east-2#/policies). Создаем политику с такими правами:

     ```json
     {
         "Version": "2012-10-17",
         "Statement": [
             {
                 "Effect": "Allow",
                 "Action": "route53:GetChange",
                 "Resource": "arn:aws:route53:::change/*"
             },
             {
                 "Effect": "Allow",
                 "Action": "route53:ChangeResourceRecordSets",
                 "Resource": "arn:aws:route53:::hostedzone/*"
             },
             {
                 "Effect": "Allow",
                 "Action": "route53:ListHostedZonesByName",
                 "Resource": "*"
             }
         ]
     }
     ```

   * Заходим на [страницу управления пользователями](https://console.aws.amazon.com/iam/home?region=us-east-2#/users). Создаем пользователя с созданной ранее политикой.

2. Редактируем [настройки модуля cert-manager](configuration.html) и добавляем такую секцию:

   ```yaml
   settings:
     route53AccessKeyID: <ACCESS_KEY_ID>
     route53SecretAccessKey: <SECRET_ACCESS_KEY>
   ```

   После этого Deckhouse автоматически создаст ClusterIssuer и Secret для route53 в namespace `d8-cert-manager`.

3. Создаем Certificate с проверкой с помощью провайдера route53. Данная возможность появится только при указании настроек `route53AccessKeyID` и `route53SecretAccessKey` в Deckhouse:

   ```yaml
   apiVersion: cert-manager.io/v1
   kind: Certificate
   metadata:
     name: domain-wildcard
     namespace: app-namespace
   spec:
     secretName: tls-wildcard
     issuerRef:
       name: route53
       kind: ClusterIssuer
     commonName: "*.domain.com"
     dnsNames:
     - "*.domain.com"
   ```

## Заказ wildcard-сертификата с DNS в Google

1. Создаем ServiceAccount с необходимой ролью:

   * Заходим на [страницу управления политиками](https://console.cloud.google.com/iam-admin/serviceaccounts).
   * Выбираем нужный проект.
   * Создаем ServiceAccount с желаемым названием, например `dns01-solver`.
   * Заходим в созданный ServiceAccount.
   * Создаем ключ по кнопке «Добавить ключ».
   * Будет скачан `.json`-файл с данными ключа имени.
   * Закодируем полученный файл в строку **base64**:

     ```shell
     base64 project-209317-556c656b81c4.json
     ```

2. Сохраняем полученную **base64**-строку в параметр модуля `cloudDNSServiceAccount`.

   После этого Deckhouse автоматически создаст ClusterIssuer и Secret для cloudDNS в namespace `d8-cert-manager`.

3. Создаем Certificate с валидацией через cloudDNS:

   ```yaml
   apiVersion: cert-manager.io/v1
   kind: Certificate
   metadata:
     name: domain-wildcard
     namespace: app-namespace
   spec:
     secretName: tls-wildcard
     issuerRef:
       name: clouddns
       kind: ClusterIssuer
     dnsNames:
     - "*.domain.com"
   ```

## Заказ wildcard-сертификата с DNS в Yandex Cloud DNS

Чтобы выпустить wildcard-сертификат с проверкой DNS-01 в Yandex Cloud DNS,
задайте параметры модуля и создайте Certificate со ссылкой на ClusterIssuer `yandex`.

{% alert level="warning" %}
Если ранее вы устанавливали upstream Helm-чарт `cert-manager-webhook-yandex` вручную,
удалите этот чарт и cluster-scoped APIService `v1alpha1.acme.cloud.yandex.com`
до включения параметров модуля ниже. Встроенный вебхук регистрирует то же имя APIService;
оставленная ручная установка может сломать весь релиз `cert-manager` или тихо остановить
продление сертификатов у существующего пользовательского ClusterIssuer.
{% endalert %}

{% alert level="info" %}
Встроенный ClusterIssuer `yandex` использует production-каталог Let's Encrypt (как issuers
Cloudflare, Route53 и CloudDNS в этом модуле). Перед созданием Certificate убедитесь, что верны
folder ID, роль сервисного аккаунта (`dns.editor`) и публичная DNS-зона — иначе неудачные
попытки расходуют production rate limit. Чтобы сначала проверить настройку на staging, создайте
временный ClusterIssuer с сервером `https://acme-staging-v02.api.letsencrypt.org/directory`
и тем же webhook-solver.
{% endalert %}

1. Создайте [сервисный аккаунт](https://yandex.cloud/ru/docs/iam/operations/sa/create) в Yandex Cloud и назначьте ему роль `dns.editor` (или эквивалентную) на каталог, в котором находится публичная DNS-зона.

1. Создайте [авторизованный ключ](https://yandex.cloud/ru/docs/iam/operations/authorized-key/create) для сервисного аккаунта и закодируйте полученный JSON-файл в **Base64**:

   ```shell
   base64 authorized_key.json
   ```

1. Укажите параметры модуля:

   ```yaml
   apiVersion: deckhouse.io/v1alpha1
   kind: ModuleConfig
   metadata:
     name: cert-manager
   spec:
     version: 1
     enabled: true
     settings:
       yandexFolderID: <FOLDER_ID>
       yandexServiceAccountJSON: <AUTHORIZED_KEY_JSON_BASE64>
   ```

   После этого Deckhouse Kubernetes Platform автоматически развернёт ACME-вебхук для Yandex Cloud DNS
   и создаст ClusterIssuer и Secret для Yandex в неймспейсе `d8-cert-manager`.

   Где:

   - `<FOLDER_ID>` — идентификатор каталога Yandex Cloud с публичной DNS-зоной;
   - `<AUTHORIZED_KEY_JSON_BASE64>` — содержимое файла `authorized_key.json`, закодированное в Base64.

1. Создайте Certificate с валидацией через Yandex Cloud DNS:

   ```yaml
   apiVersion: cert-manager.io/v1
   kind: Certificate
   metadata:
     name: domain-wildcard
     namespace: app-namespace
   spec:
     secretName: tls-wildcard
     issuerRef:
       name: yandex
       kind: ClusterIssuer
     dnsNames:
     - "*.domain.com"
   ```

## Заказ self-signed-сертификата

Все еще проще, чем с LetsEncrypt. Просто меняем `letsencrypt` на `selfsigned`:

```yaml
apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: example-com                          # Имя сертификата, через него потом можно смотреть статус.
  namespace: default
spec:
  secretName: example-com-tls                # Название Secret'а, в который положить приватный ключ и сертификат.
  issuerRef:
    kind: ClusterIssuer                      # Ссылка на ClusterIssuer.
    name: selfsigned
  commonName: example.com                    # Основной домен сертификата.
  dnsNames:                                  # Дополнительные домены сертификата. Требуется, как минимум, дублирование записи из commonName.
  - example.com
  - www.example.com
  - admin.example.com
```

{% alert level="info" %}
Пример создания самоподписанного сертификата вручную, без использования утилиты `cert-manager`, доступен в разделе [FAQ](/products/kubernetes-platform/documentation/v1/user/security/tls.html).
{% endalert %}
