---
title: "Настройка аутентификации для приложений"
description: "Настройка аутентификации для пользовательских приложений в Deckhouse Platform. Интеграция с внешними провайдерами аутентификации LDAP, GitLab, GitHub..."
permalink: ru/user/access/authentication.html
lang: ru
search: user authentication, authentication methods, user access control, user management, login methods, аутентификация пользователей, методы аутентификации пользователей, контроль доступа, управление пользователями, методы входа
---

## Обзор

Аутентификация — это процесс проверки подлинности пользователя. Deckhouse Platform поддерживает [сквозную аутентификацию](../../glossary.html#end-to-end-authentication) пользователей при доступе к интерфейсам платформы и ресурсам кластера. Этот механизм также может использоваться для включения аутентификации в собственных приложениях, развёрнутых в кластере.

Deckhouse Platform позволяет настраивать аутентификацию как на основе внутренней базы данных, так и с использованием внешних провайдеров — например, LDAP, GitLab или GitHub. Это даёт возможность использовать единую аутентификацию сразу в нескольких кластерах Deckhouse Platform.

С точки зрения пользователя кластера или разработчика приложения, не имеет значения то, как администратор настроил аутентификацию в Deckhouse Platform — интерфейс аутентификации для пользователя и способы включения аутентификации для приложения будут одинаковые.

{% alert level="info" %}

Чтобы использовать аутентификацию в Deckhouse Platform, необходима [настройка](../../admin/configuration/access/authentication/).

{% endalert %}

## Интерфейс

Интерфейс аутентификации открывается при первом обращении к ресурсу, для которого включена аутентификация — Deckhouse Platform перенаправляет пользователя на страницу аутентификации. Если пользователь уже прошёл аутентификацию (например во внешнем провайдере аутентификации), то Deckhouse Platform перенаправит запрос обратно к ресурсу, к которому первоначально обращался пользователь, обогатив запрос данными аутентификации. Если аутентификация не пройдена, пользователь увидит интерфейс аутентификации.

Пример интерфейса аутентификации в Deckhouse Platform:

![Пример интерфейса аутентификации](../../images/user/access/authentication/web-auth-example.png)

Интерфейс аутентификации предлагает выбрать метод аутентификации, если их настроено несколько. Если настроен только один внешний провайдер аутентификации, то пользователь сразу попадет на страницу аутентификации этого провайдера. Если в Deckhouse Platform созданы [локальные пользователи](../../admin/configuration/access/authentication/local.html), то Deckhouse Platform предложит ввести логин и пароль.

Пример интерфейса аутентификации в Deckhouse Platform с вводом логина и пароля:

![Пример интерфейса аутентификации с вводом логина и пароля](../../images/user/access/authentication/web-auth-example2.png)

### Истечение времени входа

Система хранит временное состояние входа (одноразовый запрос аутентификации) 10 минут. Если пользователь не уложится в это время (например, из-за медленного ввода логина/пароля на странице внешнего провайдера, долгого ожидания кода при MFA, продолжительного восстановления забытого пароля и т. д.), вход нужно начать заново.

### Подтверждение входа вторым фактором

Если администратор включил двухфакторную аутентификацию (2FA), после проверки пароля Dex запрашивает код из приложения-аутентификатора (TOTP), ключ безопасности (WebAuthn) или оба метода.
Это относится к локальным пользователям и пользователям LDAP и Atlassian Crowd. Для других провайдеров второй фактор настраивается в системе провайдера.

При первом входе зарегистрируйте предложенный метод. Для WebAuthn используйте ключ безопасности или поддерживаемые браузером Touch ID либо Windows Hello.
Если разрешён выбор метода, выберите код или ключ. При следующих входах Dex сначала предлагает последний использованный метод.
Если зарегистрированы оба метода, можно выбрать другой. Если требуется пройти оба, сначала введите код, затем подтвердите вход ключом.

Чтобы добавить запасной ключ, подтвердите вход уже зарегистрированным ключом и нажмите «Добавить ключ» на странице подтверждения входа.
Количество ключей ограничивает администратор; по умолчанию можно зарегистрировать до трёх ключей.
Если ключ потерян, обратитесь к администратору для сброса метода WebAuthn: сброс удаляет все ключи учётной записи.
При следующем входе зарегистрируйте ключ заново. Для смены метода, если зарегистрирован только один из предложенных, также обратитесь к администратору.

## Смена и сброс пароля локального пользователя

Если в кластере настроена [локальная аутентификация](../../admin/configuration/access/authentication/local.html), пользователь может изменить пароль самостоятельно.

### Смена пароля по требованию политики или администратора

При входе Deckhouse Platform может перенаправить локального пользователя на форму смены пароля, если:

- сложность пароля не соответствует [настроенной политике](../../admin/configuration/access/authentication/local.html#настройка-парольной-политики);
- истёк срок действия пароля согласно [настроенной политике](../../admin/configuration/access/authentication/local.html#настройка-парольной-политики);
- администратор инициировал принудительную смену пароля.

Форма запрашивает новый пароль и подтверждение и сообщает, почему пароль нужно сменить. Новый пароль должен соответствовать парольной политике кластера.

### Смена пароля в веб-интерфейсе

Локальный пользователь может сменить пароль в [веб-интерфейсе Deckhouse Platform](../../glossary.html#web-ui). При следующем входе укажите текущий пароль в форме входа. Затем откроется форма смены пароля. Укажите новый пароль и подтверждение. Новый пароль должен соответствовать парольной политике кластера. Смена пароля не завершает ваши сессии.

Смена пароля доступна только для локальных учётных записей. Если вы входите через LDAP, GitHub или другой внешний провайдер, смените пароль в этой системе.

### Выход на всех устройствах

В веб-интерфейсе Deckhouse Platform можно выйти на всех устройствах. Это завершает все сессии вашей учётной записи, включая сессии в других приложениях и выданные вам файлы kubeconfig. Чтобы продолжить работу, войдите заново.

## Включение аутентификации в веб-приложении

> Для работы аутентификации в приложении, аутентификация должна быть настроена на уровне Deckhouse Platform.

В зависимости от того, умеет приложение обрабатывать запросы на аутентификацию (выступать OIDC-клиентом) или нет, в Deckhouse Platform можно включить аутентификацию для приложения двумя способами. Оба способа рассматриваются далее.

### Аутентификация через прокси (без поддержки OIDC)

Аутентификация в приложении, которое не умеет самостоятельно обрабатывать запросы на аутентификацию, реализуется с помощью специального прокси-сервера. Он обрабатывает запросы на аутентификацию, а также выполняет функции авторизации, скрывая от приложения детали этих процессов.

Чтобы включить аутентификацию для приложения, развернутого в Deckhouse Platform, выполните следующие шаги:

1. Создайте объект [DexAuthenticator](/modules/user-authn/cr.html#dexauthenticator) в неймспейсе приложения.

   После появления объекта DexAuthenticator в неймспейсе будет создан набор компонентов, необходимых для работы аутентификации:
   * Deployment, содержащий контейнеры с прокси-сервером аутентификации/авторизации и хранилищем данных Redis;
   * Сервис (Service), ведущий на прокси-сервер аутентификации/авторизации;
   * если задан `applicationIngressClassName`, Ingress-ресурс (Ingress), который принимает запросы по адресу `https://<applicationDomain>/dex-authenticator` и отправляет их в сторону сервиса;
   * если задан `gatewayAPI`, HTTPRoute;
   * Секреты (Secret), необходимые для доступа к системе аутентификации Deckhouse Platform.

   Имя DexAuthenticator должно быть меткой DNS-1035 длиной не более 63 символов: начинаться со строчной латинской буквы и содержать только строчные латинские буквы, цифры и дефисы. Имя входит в имя его Service, поэтому DexAuthenticator с другим именем создать нельзя.

   Пример DexAuthenticator:

   ```yaml
   apiVersion: deckhouse.io/v1
   kind: DexAuthenticator
   metadata:
     # Префикс имени подов Dex authenticator.
     # Например, если префикс имени `app-name`, то поды Dex authenticator будут вида `app-name-dex-authenticator-7f698684c8-c5cjg`.
     name: app-name
     # Namespace, в котором будет развернут Dex authenticator.
     namespace: app-ns
   spec:
     # Домен вашего приложения. Запросы на него будут перенаправляться для прохождения аутентификации в Dex.
     applicationDomain: "app-name.kube.my-domain.com"
     # Отправлять ли `Authorization: Bearer` header приложению. Полезно в связке с auth_request в NGINX.
     # При значении sendAuthorizationHeader: true добавьте Authorization в аннотацию nginx.ingress.kubernetes.io/auth-response-headers Ingress приложения или в аннотацию alb.network.deckhouse.io/auth-response-headers его HTTPRoute.
     sendAuthorizationHeader: false
     # Имя Secret'а с SSL-сертификатом.
     applicationIngressCertificateSecretName: "ingress-tls"
     # Название Ingress-класса, которое будет использоваться в создаваемом для Dex authenticator Ingress-ресурсе.
     applicationIngressClassName: "nginx"
     # Время, на протяжении которого пользовательская сессия будет считаться активной.
     keepUsersLoggedInFor: "720h"
     # Список групп, пользователям которых разрешено проходить аутентификацию.
     allowedGroups:
     - everyone
     - admins
     # Список адресов и сетей, с которых разрешено проходить аутентификацию.
     whitelistSourceRanges:
     - 1.1.1.1/32
     - 192.168.0.0/24
   ```

   Обратите внимание на следующие возможности при настройке аутентификации:
   * В параметре `applicationDomain` DexAuthenticator указывается основной домен приложения. Дополнительные домены можно указать в параметре `additionalApplications.domain`;
   * Параметры `whitelistSourceRanges` и `additionalApplications.whitelistSourceRanges` позволяют открыть возможность аутентификации в приложении только для указанного списка IP-адресов. Ограничение действует на эндпоинты `/dex-authenticator`. Чтобы ограничить доступ к самому приложению или пропускать часть сетей без аутентификации, используйте аннотации `nginx.ingress.kubernetes.io/whitelist-source-range` и `nginx.ingress.kubernetes.io/satisfy` Ingress приложения;

     О настройке авторизации читайте в разделе [Авторизация](../../admin/configuration/access/authorization/) документации.

1. Добавьте в Ingress-ресурс приложения следующие аннотации:

   - `nginx.ingress.kubernetes.io/auth-signin: https://$host/dex-authenticator/sign_in`
   - `nginx.ingress.kubernetes.io/auth-response-headers: X-Auth-Request-User,X-Auth-Request-Email`
   - `nginx.ingress.kubernetes.io/auth-url: https://<NAME>-dex-authenticator.<NS>.svc.<CLUSTER_DOMAIN>/dex-authenticator/auth`, где:
      - `<NAME>` — значение параметра `metadata.name` DexAuthenticator;
      - `<NS>` — значение параметра `metadata.namespace` DexAuthenticator;
      - `<C_DOMAIN>` — домен кластера (параметр [`network.clusterDomain`](/modules/control-plane-manager/configuration.html#parameters-network-clusterdomain) модуля `control-plane-manager`, по умолчанию — `cluster.local`).

   Пример (для DexAuthenticator с именем `app-name`, в неймспейсе `app-ns`):

   ```yaml
   annotations:
     nginx.ingress.kubernetes.io/auth-signin: https://$host/dex-authenticator/sign_in
     nginx.ingress.kubernetes.io/auth-url: https://app-name-dex-authenticator.app-ns.svc.cluster.local/dex-authenticator/auth
     nginx.ingress.kubernetes.io/auth-response-headers: X-Auth-Request-User,X-Auth-Request-Email
   ```

{% alert level="warning" %}
При включении `sendAuthorizationHeader: true` в Ingress укажите все необходимые заголовки в аннотации `nginx.ingress.kubernetes.io/auth-response-headers`, поскольку заголовок `Authorization` по умолчанию не передаётся:

```yaml
nginx.ingress.kubernetes.io/auth-response-headers: X-Auth-Request-User,X-Auth-Request-Email,Authorization
```

{% endalert %}

### Аутентификация для приложений с поддержкой OIDC

Приложения, которые умеют самостоятельно обрабатывать запросы на аутентификацию и выступать OIDC-клиентом, могут напрямую взаимодействовать с системой аутентификации Deckhouse Platform. В этом случае приложение самостоятельно перенаправляет пользователя на страницу входа и обрабатывает полученные OIDC-токены.

Чтобы включить аутентификацию для такого приложения, выполните следующие шаги:

1. Создайте объект [DexClient](/modules/user-authn/cr.html#dexclient) в неймспейсе приложения.

   После создания объекта DexClient, Deckhouse выполнит следующие действия:

   * В системе аутентификации Deckhouse Platform будет зарегистрирован OIDC-клиент с идентификатором (`clientID`) вида:  
     `dex-client-<NAME>@<NAMESPACE>`  
     где `<NAME>` и `<NAMESPACE>` — это `metadata.name` и `metadata.namespace` объекта DexClient;
   * Будет автоматически сгенерирован `clientSecret` и сохранён в виде секрета `dex-client-<NAME>` в том же неймспейсе;
   * Пользователь сможет использовать этот `clientID` и `clientSecret` в своём приложении для настройки OIDC.

1. Укажите допустимые redirect-URI.
   Эти URI определяют, куда провайдер (Dex) может перенаправить пользователя после успешной аутентификации.

1. Ограничьте доступ по группам или email, если необходимо.  
   Используйте параметры `allowedGroups` и `allowedEmails`, чтобы указать, какие группы пользователей и какие пользователи имеют право входа в приложение через этот клиент.

1. (Опционально). Укажите список доверенных клиентов (`trustedPeers`), если вы хотите разрешить делегирование аутентификации между приложениями.

   Пример объекта DexClient:

   ```yaml
   apiVersion: deckhouse.io/v1
   kind: DexClient
   metadata:
     name: myname
     namespace: mynamespace
   spec:
     redirectURIs:
     - https://app.example.com/callback
     - https://app.example.com/callback-reserve
     allowedGroups:
     - Everyone
     - admins
     trustedPeers:
     - opendistro-sibling
     ```

1. Получите `clientSecret`.
   Секрет будет создан автоматически:

   ```yaml
   apiVersion: v1
   kind: Secret
   metadata:
     name: dex-client-myname
     namespace: mynamespace
   type: Opaque
   data:
     clientSecret: c2VjcmV0
   ```

1. Настройте своё приложение как OIDC-клиент.
   Используйте `clientID`, `clientSecret`, `redirectURIs`, а также адрес Dex как провайдера. Адрес Dex (`https://dex.<publicDomainTemplate>`) можно получить с помощью команды:

   ```console
   d8 k -n d8-user-authn get ingress dex -o jsonpath="{.spec.rules[*].host}"
   ```

В потоке авторизации с кодом (authorization code flow) Dex принимает только метод `S256` для Proof Key for Code Exchange (PKCE).
Если приложение передаёт `code_challenge`, укажите `code_challenge_method=S256`.
При `plain` или отсутствии `code_challenge_method` Dex перенаправляет приложение на его redirect URI с ошибкой `invalid_request` и сообщением `Unsupported PKCE challenge method`.
PKCE необязателен: приложение без `code_challenge` проходит аутентификацию без него.
Это ограничение не распространяется на device flow (`/device/code`).

### Ограничение провайдеров приложения

По умолчанию на странице входа приложения показываются все DexProvider кластера и встроенные пользователи ([User](/modules/user-authn/cr.html#user)). Чтобы оставить только часть из них, перечислите их имена в `spec.allowedProviders` объекта [DexClient](/modules/user-authn/cr.html#dexclient-v1-spec-allowedproviders) или [DexAuthenticator](/modules/user-authn/cr.html#dexauthenticator-v1-spec-allowedproviders). Имя DexProvider — это его `metadata.name`. Встроенные пользователи называются `local`.

В следующем DexAuthenticator вход в приложение разрешён только через провайдера `corp-ldap` и встроенным пользователям:

```yaml
apiVersion: deckhouse.io/v1
kind: DexAuthenticator
metadata:
  name: admin-panel
  namespace: team
spec:
  applicationDomain: panel.example.com
  applicationIngressClassName: nginx
  allowedProviders:
    - corp-ldap
    - local
```

Dex скрывает остальных провайдеров на странице входа и отказывает во входе через них, даже если пользователь откроет адрес провайдера напрямую. Если в списке один провайдер, пользователь сразу направляется к нему, без страницы выбора. Dex проверяет провайдера и при каждом обновлении refresh-токена и обмене токенов приложения, поэтому токен, выданный через провайдера, которого больше нет в списке, перестаёт обновляться, и пользователю нужно войти заново.

Список работает вместе с остальными ограничениями: `allowedEmails` и `allowedGroups` приложения и `allowedIdentities` провайдера. Пользователь должен пройти все. Пустой или отсутствующий список разрешает всех провайдеров.
Исключение — `trustedPeers`. Доверенный клиент может запросить токен с аудиторией этого клиента через провайдера, который разрешён самому доверенному клиенту, и `allowedProviders` этого клиента для такого токена не проверяется. То же исключение действует для `allowedEmails` и `allowedGroups`.

Пользователям, которые вошли в приложение через убранный из списка провайдер, нужно войти заново, даже если провайдер будет возвращён в список. При включённом параметре [`sessions.enabled`](/modules/user-authn/configuration.html#parameters-sessions-enabled) Dex сохраняет браузерную сессию такого пользователя. Когда провайдер вернётся в список, пользователь может войти по этой сессии без ввода учётных данных, пока сессия действует.

Имя, которому не соответствует ни один DexProvider, принимается с предупреждением. Войти через него никто не сможет, пока провайдер не создан. Поэтому DexAuthenticator или DexClient, которые GitOps-инструмент применил раньше своего провайдера, не приводят к ошибке.
