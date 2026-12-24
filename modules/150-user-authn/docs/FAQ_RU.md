---
title: "Модуль user-authn: FAQ"
---

## Как защитить мое приложение?

Чтобы включить аутентификацию через Dex для приложения, выполните следующие шаги:

1. Создайте [DexAuthenticator](cr.html#dexauthenticator).

   В неймспейсе DexAuthenticator модуль создаёт Service `<NAME>-dex-authenticator`, Ingress, если задан `applicationIngressClassName`, и HTTPRoute, если задан `gatewayAPI`. Как проверить, что объект обслуживается, описано [в разделе «Проверка, что DexAuthenticator обслуживается»](#проверка-что-dexauthenticator-обслуживается).

   Пример ресурса [DexAuthenticator](/modules/user-authn/cr.html#dexauthenticator):

   ```yaml
   apiVersion: deckhouse.io/v1
   kind: DexAuthenticator
   metadata:
     # Имя DexAuthenticator. Имя его Service — `app-name-dex-authenticator`.
     name: app-name
     # Неймспейс приложения.
     namespace: app-ns
   spec:
     # Домен вашего приложения. Запросы на него будут перенаправляться для прохождения аутентификации в Dex.
     applicationDomain: "app-name.kube.my-domain.com"
     # Отправлять ли заголовок `Authorization: Bearer` приложению. Полезно в связке с auth_request в NGINX.
     # При значении sendAuthorizationHeader: true добавьте заголовок Authorization в аннотацию nginx.ingress.kubernetes.io/auth-response-headers Ingress приложения или в аннотацию alb.network.deckhouse.io/auth-response-headers ресурса HTTPRoute.
     sendAuthorizationHeader: false
     # Имя секрета с SSL-сертификатом.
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

1. Подключите приложение к Dex.

   Для этого добавьте аннотации в объект, через который публикуется приложение. Набор аннотаций зависит от способа публикации приложения. Выберите подходящий вариант:

{% tabs connect-app %}
{% tab "Через Ingress-ресурс" %}

{% raw %}

Добавьте в Ingress-ресурс приложения следующие аннотации:

- `nginx.ingress.kubernetes.io/auth-signin: https://$host/dex-authenticator/sign_in`
- `nginx.ingress.kubernetes.io/auth-response-headers: X-Auth-Request-User,X-Auth-Request-Email`
- `nginx.ingress.kubernetes.io/auth-url: https://<SERVICE_NAME>.<NS>.svc.{{ C_DOMAIN }}/dex-authenticator/auth`, где:
  - `SERVICE_NAME` — имя сервиса (Service) аутентификатора. Как правило, оно соответствует формату `<NAME>-dex-authenticator` (`<NAME>` — это `metadata.name` ресурса [DexAuthenticator](/modules/user-authn/cr.html#dexauthenticator));
  - `NS` — значение параметра `metadata.namespace` ресурса [DexAuthenticator](/modules/user-authn/cr.html#dexauthenticator);
  - `C_DOMAIN` — домен кластера (параметр [`clusterDomain`](/modules/control-plane-manager/configuration.html#parameters-network-clusterdomain) модуля `control-plane-manager`).

{% endraw %}

{% alert level="info" %}

Если имя DexAuthenticator (`<NAME>`) слишком длинное, имя сервиса (Service) может быть сокращено. Чтобы найти корректное имя сервиса, воспользуйтесь следующей командой (укажите имя неймспейса и аутентификатора):

```shell
d8 k get service -n <NS> -l "deckhouse.io/dex-authenticator-for=<NAME>" -o jsonpath='{.items[0].metadata.name}'
```

{% endalert %}

Пример аннотаций Ingress-ресурса приложения для подключения к Dex:

```yaml
annotations:
  nginx.ingress.kubernetes.io/auth-signin: https://$host/dex-authenticator/sign_in
  nginx.ingress.kubernetes.io/auth-url: https://app-name-dex-authenticator.app-ns.svc.cluster.local/dex-authenticator/auth
  nginx.ingress.kubernetes.io/auth-response-headers: X-Auth-Request-User,X-Auth-Request-Email
```

Для приложения, в котором указан только `applicationIngressClassName`, HTTPRoute не создаётся. Если публикация через Ingress отключена параметром [`global.modules.ingress.enabled`](/products/kubernetes-platform/documentation/v1/reference/api/global.html#parameters-modules-ingress-enabled), не создаётся и Ingress. Само приложение остаётся доступным через тот маршрут, которым вы его публикуете, а вот его эндпоинты `/dex-authenticator` — нет: редирект на вход попадает в само приложение, и войти невозможно. На остальные приложения это не влияет.

{% endtab %}
{% tab "Через ALBInstance или ClusterALBInstance" %}

Если приложение публикуется через ресурс ALBInstance или ClusterALBInstance (подробнее — в документации модуля [`alb`](/modules/alb/)), добавьте в HTTPRoute-ресурс приложения следующие аннотации:

- `alb.network.deckhouse.io/auth-signin: https://<домен-приложения>/dex-authenticator/sign_in` — в отличие от nginx, контроллер `alb` не поддерживает переменную `$host`, поэтому домен приложения нужно указать явно;
- `alb.network.deckhouse.io/auth-response-headers: X-Auth-Request-User,X-Auth-Request-Email`;
- `alb.network.deckhouse.io/auth-url: https://<SERVICE_NAME>.<NS>.svc.<C_DOMAIN>/dex-authenticator/auth`, где `SERVICE_NAME`, `NS` и `C_DOMAIN` определяются так же, как для Ingress-ресурса.

Пример аннотаций ресурса HTTPRoute для подключения приложения к Dex:

```yaml
annotations:
  alb.network.deckhouse.io/auth-signin: https://app-name.kube.my-domain.com/dex-authenticator/sign_in
  alb.network.deckhouse.io/auth-url: https://app-name-dex-authenticator.app-ns.svc.cluster.local/dex-authenticator/auth
  alb.network.deckhouse.io/auth-response-headers: X-Auth-Request-User,X-Auth-Request-Email
```

Также укажите в ресурсе DexAuthenticator тот же ListenerSet, через который опубликован домен приложения:

```yaml
spec:
  gatewayAPI:
    applicationHTTPRouteListenerSetName: my-listenerset
```

Создаваемый для DexAuthenticator HTTPRoute подключается к этому же ListenerSet, поэтому ListenerSet должен принимать маршруты из неймспейса, в котором находится DexAuthenticator.

Для приложения, в котором указан только `gatewayAPI`, Ingress не создаётся. Если Gateway API отключён параметром [`global.modules.gatewayAPI.enabled`](/products/kubernetes-platform/documentation/v1/reference/api/global.html#parameters-modules-gatewayapi-enabled) либо в кластере нет API HTTPRoute, не создаётся и HTTPRoute — с тем же результатом: приложение остаётся доступным, его эндпоинты `/dex-authenticator` — нет, войти невозможно. На остальные приложения это не влияет.

{% endtab %}
{% endtabs %}

{% alert level="warning" %}
При включении `sendAuthorizationHeader: true` в Ingress (или в HTTPRoute, если используется модуль [`alb`](/modules/alb/)) укажите все необходимые заголовки в соответствующей аннотации, поскольку заголовок `Authorization` по умолчанию не передаётся.

Подробнее о том, что передаётся в заголовке `Authorization` и как указать его в аннотации, читайте в разделе [«Как передать приложению логин и группы пользователя»](#как-передать-приложению-логин-и-группы-пользователя).
{% endalert %}

{% alert level="warning" %}
Ingress приложения должен иметь настроенный TLS. DexAuthenticator не поддерживает Ingress-ресурсы, работающие только по HTTP.
{% endalert %}

### Настройка ограничений на основе CIDR

Чтобы разрешить аутентификацию только из определённых сетей, перечислите их в [`whitelistSourceRanges`](cr.html#dexauthenticator-v1-spec-whitelistsourceranges). Ограничение действует на эндпоинты `/dex-authenticator`. Чтобы ограничить доступ к самому приложению или пропускать часть сетей без аутентификации, используйте аннотации Ingress приложения:

* Если нужно ограничить доступ по IP и оставить прохождение аутентификации в Dex, добавьте аннотацию с указанием разрешенных CIDR через запятую:

  ```yaml
  nginx.ingress.kubernetes.io/whitelist-source-range: 192.168.0.0/32,1.1.1.1
  ```

* Чтобы разрешить доступ без аутентификации в Dex для пользователей из указанных сетей, а для остальных оставить обязательную аутентификацию, добавьте аннотацию:

  ```yaml
  nginx.ingress.kubernetes.io/satisfy: "any"
  ```

### Проверка, что DexAuthenticator обслуживается

Чтобы узнать, обслуживает ли модуль DexAuthenticator на всех его доменах, посмотрите столбец `Served` в выводе команды:

```shell
d8 k -n <NAMESPACE> get dexauthenticators
```

Если в столбце указано `False`, причина указана в полях `reason` и `message` условия `Served`. Причины перечислены в описании поля [`status.conditions`](cr.html#dexauthenticator-v1-status-conditions). Чтобы вывести условие, выполните команду:

```shell
d8 k -n <NAMESPACE> get dexauthenticator <NAME> -o jsonpath='{.status.conditions[?(@.type=="Served")]}'
```

Здесь `<NAMESPACE>` — неймспейс DexAuthenticator, `<NAME>` — его имя.

Число DexAuthenticator, которые может обслуживать модуль, зависит от количества и длины доменных имён, а также от настроек доступа.
Модуль сжимает записи таблицы клиентов отдельно для каждого неймспейса и проверяет их суммарный размер до и после сжатия.

| Область действия лимита | До сжатия | После сжатия |
| --- | --- | --- |
| Один неймспейс | 1080 КиБ | 270 КиБ |
| Все пользовательские неймспейсы вместе | 3600 КиБ | 900 КиБ |

Модуль включает сжатие после обновления всех подов `dexclient-controller` и соответствующего экземпляра `dex-authenticator`.
До этого для несжатых данных действуют лимиты 270 КиБ на неймспейс и 900 КиБ на всю таблицу.

{% alert level="warning" %}
После перехода на gzip для отката выберите версию Deckhouse Platform, которая умеет читать сжатые таблицы клиентов.
Иначе контроллер может пересоздать таблицу, и пользователям придётся войти заново.
{% endalert %}

Если новая или изменённая запись не помещается в таблицу, условие `Served` получает статус `False`, а поле `reason` — значение `TableFull`.
Проверьте поле `message`, чтобы узнать, какой лимит превышен и продолжает ли модуль обслуживать DexAuthenticator с прежними настройками.

- Если в общей таблице не хватает места для записи, через 5 минут срабатывает алерт `D8SharedDexAuthenticatorClientTableFull`.
- Если запись пользовательского DexAuthenticator превышает оставшийся лимит неймспейса, через 10 минут срабатывает алерт `D8DexAuthenticatorNotServed` с меткой `reason="NamespaceShareFull"`.

Чтобы ограничить число DexAuthenticator в неймспейсе, задайте квоту ResourceQuota. Квота в примере позволяет создать до 20 объектов.

```yaml
apiVersion: v1
kind: ResourceQuota
metadata:
  name: dexauthenticators
  namespace: <NAMESPACE>
spec:
  hard:
    count/dexauthenticators.deckhouse.io: "20"
```

### Когда начинает действовать изменение права?

Результат проверки [`requiredPermission`](cr.html#dexauthenticator-v1-spec-requiredpermission) и [`requiredAccess`](cr.html#dexauthenticator-v1-spec-requiredaccess) dex-authenticator хранит недолго:

- снятый доступ перестаёт допускать пользователя в течение 60 секунд;
- после выдачи права пользователь получает доступ в течение 10 секунд, без повторного входа;
- пользователь, исключённый из группы провайдера, сохраняет доступ через эту группу до следующего чтения групп из провайдера. Срок составляет [`sessions.identityRefresh.maxAge`](configuration.html#parameters-sessions-identityrefresh-maxage) плюс [`idTokenTTL`](configuration.html#parameters-idtokenttl) и 60 секунд. Если провайдер не отвечает, к этому сроку добавляется [`gracePeriod`](configuration.html#parameters-sessions-identityrefresh-graceperiod). Группы локального пользователя Dex читает при каждом обновлении сессии: для него срок — `idTokenTTL` плюс 60 секунд.

Заблокированный пользователь, пользователь, выведенный из системы операцией `Logout` или удалённый пользователь теряет доступ в течение нескольких секунд, независимо от результата проверки.

### Страницы при отказе в доступе и ошибке проверки

Пользователь без доступа, который требует приложение, видит страницу с кодом ответа `403`. На ней можно проверить доступ снова или войти под другим пользователем.

Если API Kubernetes или permission-browser не отвечает, пользователь видит страницу с кодом ответа `503` и заголовком `Retry-After: 10`. Через 10 секунд страница автоматически повторяет попытку открыть приложение. Без проверки не допускается никто.

Обе страницы приходят через страницу входа `/dex-authenticator/sign_in` при использовании Ingress-контроллера NGINX и Application Load Balancer (ALB). Для запросов через `fetch` и `XMLHttpRequest` возвращается код ответа `403` или `503` и тело `{}`.

### Право, выданное всем аутентифицированным пользователям

Право, выданное группе `system:authenticated`, например через ClusterRoleBinding, допускает через `requiredPermission` всех вошедших пользователей. Для `requiredAccess` такие права не учитываются.

### Право на cluster-wide-ресурс

Для cluster-wide-ресурса, например `nodes`, право проверяется для всего кластера, как это делает API Kubernetes. Роль в неймспейсе DexAuthenticator его не даёт. Исключение — `namespaces` с `name`, равным неймспейсу DexAuthenticator: запрос к этому неймспейсу, к его `status` и `finalize` API Kubernetes проверяет в самом неймспейсе, и роль в нём даёт это право. Так проверяются глаголы `get`, `create`, `update`, `patch`, `delete` и `watch`, а также `proxy` без подресурса. Другие глаголы, например `list`, проверяются для всего кластера. Ресурс, который API Kubernetes не обслуживает, например ресурс выключенного модуля, проверяется как cluster-wide-ресурс.

### Обновление с версии, где у каждого DexAuthenticator свой dex-authenticator

После обновления пользователи всех DexAuthenticator входят ещё раз. DexAuthenticator, который модуль обслужить не может, остаётся на прежнем dex-authenticator, и изменения `allowedGroups` и `allowedEmails` к нему не применяются. Причину показывает поле `reason` условия `Served`.

## Как передать приложению логин и группы пользователя?

По умолчанию DexAuthenticator передаёт приложению только два заголовка: `X-Auth-Request-User` (значение основано на непрозрачном claim'е `sub`) и `X-Auth-Request-Email`. Заголовок с группами пользователя не передаётся. Он неограниченно растёт при большом количестве групп, поэтому в Deckhouse Platform отключён, и включить его нельзя.

Чтобы приложение получило полную информацию о пользователе, включая группы, включите параметр [`sendAuthorizationHeader`](cr.html#dexauthenticator-v1-spec-sendauthorizationheader):

```yaml
apiVersion: deckhouse.io/v1
kind: DexAuthenticator
metadata:
  name: app-name
  namespace: app-ns
spec:
  applicationDomain: "app-name.kube.my-domain.com"
  applicationIngressClassName: "nginx"
  applicationIngressCertificateSecretName: "ingress-tls"
  sendAuthorizationHeader: true
```

В этом случае приложению передаётся заголовок `Authorization: Bearer <id_token>`, где `<id_token>` — подписанный Dex JWT (подробнее о содержимом токена и его обработке в приложении — в разделе [«Содержимое токена JWT и особенности его обработки»](#содержимое-токена-jwt-и-особенности-его-обработки)).

Независимо от того, каким способом публикуется приложение, этот заголовок не передается в приложение автоматически. Его нужно явно указать в списке передаваемых с помощью аннотации ресурса, через который публикуется приложение. Выберите подходящий вариант, в зависимости от того, каким способом публикуется приложение:

{% tabs publications %}
{% tab "Через Ingress-ресурс" %}

Если приложение публикуется через Ingress-ресурс (подробнее — в документации модуля [`ingress-nginx`](/modules/ingress-nginx/)), при включении [`sendAuthorizationHeader: true`](cr.html#dexauthenticator-v1-spec-sendauthorizationheader) необходимо:

- указать заголовки, которые нужно передавать в приложение, в аннотации `nginx.ingress.kubernetes.io/auth-response-headers`;
- увеличить размер буфера с помощью аннотации `nginx.ingress.kubernetes.io/proxy-buffer-size`, поскольку JWT с большим числом групп не помещается в буфер по умолчанию.

Пример указания заголовков и размера буфера с помощью соответствующих аннотаций:

{% raw %}

```yaml
annotations:
  nginx.ingress.kubernetes.io/auth-signin: https://$host/dex-authenticator/sign_in
  nginx.ingress.kubernetes.io/auth-url: https://app-name-dex-authenticator.app-ns.svc.cluster.local/dex-authenticator/auth
  nginx.ingress.kubernetes.io/auth-response-headers: X-Auth-Request-User,X-Auth-Request-Email,Authorization
  nginx.ingress.kubernetes.io/proxy-buffer-size: 32k
```

{% endraw %}

Если заголовок `Authorization` не указан в `auth-response-headers`, приложение его не получит. Если не увеличить `proxy-buffer-size`, запросы будут завершаться ошибкой 500, а в логах контроллера Ingress появится сообщение `upstream sent too big header while reading response header from upstream`.

{% endtab %}
{% tab "Через ALBInstance или ClusterALBInstance" %}

Если приложение публикуется через ресурс ALBInstance или ClusterALBInstance (подробнее — в документации модуля [`alb`](/modules/alb/)), при включении [`sendAuthorizationHeader: true`](cr.html#dexauthenticator-v1-spec-sendauthorizationheader) укажите заголовки, которые нужно передавать в приложение, в аннотации `alb.network.deckhouse.io/auth-response-headers` ресурса HTTPRoute:

```yaml
annotations:
  alb.network.deckhouse.io/auth-signin: https://app-name.kube.my-domain.com/dex-authenticator/sign_in
  alb.network.deckhouse.io/auth-url: https://app-name-dex-authenticator.app-ns.svc.cluster.local/dex-authenticator/auth
  alb.network.deckhouse.io/auth-response-headers: Authorization
```

В аннотации `alb.network.deckhouse.io/auth-response-headers` достаточно указать только `Authorization`, так как базовый набор заголовков передаётся по умолчанию.

Также в ресурсе DexAuthenticator укажите тот же ListenerSet, через который опубликован домен приложения:

```yaml
spec:
  gatewayAPI:
    applicationHTTPRouteListenerSetName: my-listenerset
```

{% endtab %}
{% endtabs %}

### Содержимое токена JWT и особенности его обработки

Пример полезной нагрузки JWT для статического пользователя (ресурсы [User](cr.html#user) и [Group](cr.html#group)):

```json
{
  "iss": "https://dex.kube.my-domain.com/",
  "sub": "Cg1qb2huLmRvZUBleGFtcGxlEgVsb2NhbA",
  "aud": "dex-authenticator-app-name@app-ns",
  "exp": 1757000600,
  "iat": 1757000000,
  "email": "john.doe@example.com",
  "email_verified": true,
  "name": "john-doe",
  "preferred_username": "",
  "groups": ["everyone", "developers"]
}
```

При использовании данных из токена в приложении обращайте внимание на следующее:

- Для идентификации пользователя используйте поле `email`. Поле `sub` непрозрачно (не является предсказуемым и не может быть использовано как осмысленный идентификатор пользователя вне контекста конкретной системы), а `preferred_username` для статических пользователей пуст (внешние провайдеры аутентификации могут его заполнять).
- Поле `name` содержит имя объекта (из поля `metadata.name` объекта [User](cr.html#user)), а не отображаемое имя пользователя.
- Поле `aud` содержит идентификатор клиента аутентификатора (`dex-authenticator-<name>@<namespace>`), а не идентификатор OIDC-клиента вашего приложения. Приложение, проверяющее `aud` по собственному `client_id`, отклонит такой токен.
- Подпись проверяйте по JWKS-эндпоинту `https://<DEX_DOMAIN>/keys`, где `<DEX_DOMAIN>` — значение [`publicDomainTemplate`](/products/kubernetes-platform/documentation/v1/reference/api/global.html#parameters-modules-publicdomaintemplate), в котором `%s` заменено на `dex`.
- Время жизни токена определяется параметром [`idTokenTTL`](configuration.html#parameters-idtokenttl) (по умолчанию 10 минут). DexAuthenticator обновляет токен самостоятельно, поэтому приложение всегда получает актуальный токен.

Если приложение поддерживает OIDC самостоятельно, вместо DexAuthenticator используйте ресурс [DexClient](cr.html#dexclient): приложение само запросит необходимый объём полномочий и получит `refresh_token` в дополнение к `id_token`.

## Как работает аутентификация с помощью DexAuthenticator?

![Как работает аутентификация с помощью DexAuthenticator](images/dex_login.svg)

DexAuthenticator устанавливает cookie с атрибутом `Secure`, поэтому они передаются только по HTTPS.

1. Dex в большинстве случаев перенаправляет пользователя на страницу входа провайдера и ожидает, что пользователь будет перенаправлен на его `/callback` URL. Однако такие провайдеры, как LDAP или Atlassian Crowd, не поддерживают этот вариант. Вместо этого пользователь должен ввести логин и пароль в форму входа в Dex, и Dex сам проверит учётные данные, выполнив запрос к API провайдера.

1. DexAuthenticator начинает вход с Proof Key for Code Exchange (PKCE) по методу `S256` и получает токены и ключи подписи у Service `dex` в неймспейсе `d8-user-authn`. Сертификат Dex он проверяет по центру сертификации (CA) внутреннего сертификата Dex.

1. DexAuthenticator устанавливает cookie с полным токеном обновления (вместо выдачи тикета, как для ID-токена), потому что Redis не сохраняет данные на диск.
   Если по тикету в Redis не найден ID-токен, пользователь сможет запросить новый ID-токен, предоставив токен обновления из cookie.

1. DexAuthenticator выставляет HTTP-заголовок `Authorization`, равный значению ID-токена из Redis. Это необязательно для сервисов вроде [`upmeter`](/modules/upmeter/), так как права доступа к `upmeter` менее детальные.
   Для [Kubernetes Dashboard](/modules/dashboard/) это критичная функциональность: Dashboard передаёт ID-токен дальше для доступа к API Kubernetes.

### Ошибка 500 при недоступном Dex

Пока Dex не отвечает, DexAuthenticator не может обновить сессию, у которой истёк срок действия ID-токена. Он сохраняет сессию на один период [`idTokenTTL`](configuration.html#parameters-idtokenttl) и отвечает на запросы этой сессии кодом `503`. Если приложение опубликовано через Ingress, пользователь видит страницу ошибки Ingress-контроллера с кодом `500`. Когда Dex снова начнёт отвечать, перезагрузите страницу: сессия продолжит работать. Если Dex не отвечает дольше этого периода, сессия завершается, и пользователь входит заново.

### Обработка истёкшей сессии в одностраничном приложении

Без сессии запрос к приложению перенаправляется на страницу входа из аннотации `auth-signin` (`/dex-authenticator/sign_in`). DexAuthenticator отправляет пользователя в Dex, только когда браузер переходит на эту страницу. Переходом считается запрос с заголовком `Sec-Fetch-Mode: navigate`. Если браузер не передаёт `Sec-Fetch-Mode`, переходом считается запрос без заголовков `Accept: application/json` и `X-Requested-With: XMLHttpRequest`. Запрос скрипта (`fetch`, XHR) получает код ответа `401` с телом `{}` вместо перенаправления в Dex, которое браузер заблокировал бы как запрос к другому домену.

Чтобы отправить пользователя на вход, перезагрузите страницу, когда запрос скрипта получает `401`:

```javascript
const response = await fetch("/api/items");
if (response.status === 401) {
  window.location.reload();
}
```

### Вход, который занял больше 10 минут

Система хранит временное состояние входа (одноразовый запрос аутентификации) 10 минут. Если пользователь не уложится в это время (например, из-за медленного ввода логина/пароля на странице внешнего провайдера, долгого ожидания кода при MFA, продолжительного восстановления забытого пароля и т. д.), вход нужно начать заново.

### Завершение сессии DexAuthenticator

DexAuthenticator завершает сессии пользователя в течение нескольких секунд после операции `Lock`, `ResetPassword`, `Reset2FA` или `Logout` и после удаления пользователя. Запрос с завершённой сессией получает тот же ответ, что и запрос без сессии.

Когда пользователь выходит из приложения, DexAuthenticator отзывает refresh-токен сессии в Dex. Копия cookie сессии тоже перестаёт работать.

При включённых [браузерных сессиях Dex](usage.html#браузерные-сессии-dex) DexAuthenticator затем отправляет браузер в Dex, чтобы завершить сессию Dex, и браузер выходит из остальных приложений, в которые вошёл через эту сессию. Выполняйте выход переходом браузера, а не запросом из скрипта, который не следует перенаправлению в Dex:

```javascript
window.location.assign("/dex-authenticator/sign_out");
```

## Как сгенерировать kubeconfig для доступа к Kubernetes API?

Для генерации kubeconfig воспользуйтесь разделом [«Как сгенерировать kubeconfig для доступа к Kubernetes API?»](/modules/control-plane-manager/faq.html#как-сгенерировать-kubeconfig-для-доступа-к-kubernetes-api) документации модуля `control-plane-manager`.

### Настройка kube-apiserver

С помощью модуля [`control-plane-manager`](/modules/control-plane-manager/) Deckhouse Platform передаёт `kube-apiserver` конфигурацию AuthenticationConfiguration с JWT-аутентификатором для Dex: издатель `https://<DEX_DOMAIN>/` (где `<DEX_DOMAIN>` — значение `publicDomainTemplate`, в котором `%s` заменено на `dex`), аудитория `kubernetes`, имя пользователя из claim `email`, группы из claim `groups`. Если CA задан через [`controlPlaneConfigurator.dexCAMode`](configuration.html#parameters-controlplaneconfigurator-dexcamode), он встраивается в конфигурацию. Имена пользователей и групп с префиксом `system:` отклоняются.

### Как работает подключение к Kubernetes API с помощью сгенерированного kubeconfig

![Схема взаимодействия при подключении к Kubernetes API с помощью сгенерированного kubeconfig](images/kubeconfig_dex.svg)

1. `kube-apiserver` получает конфигурацию Dex (издатель и JWKS-эндпоинт). В Kubernetes 1.30 и новее он получает её через сервис Dex внутри кластера.

1. Файл kubeconfig, сгенерированный в веб-интерфейсе Deckhouse, содержит ID-токен и refresh-токен.

1. После получения запроса с ID-токеном `kube-apiserver` проверяет, что токен подписан провайдером, настроенным на первом шаге, с помощью ключей, полученных с JWKS-эндпоинта. Затем сравнивает значения claim `iss` и `aud` из токена со значениями из конфигурации.

## Как сменить секрет OAuth2-клиента kubernetes?

Секрет привилегированного OAuth2-клиента `kubernetes` хранится в Secret `kubernetes-dex-client-app-secret` в неймспейсе `d8-user-authn`. То же значение используют OAuth2-клиенты `kubeconfig-publish-api`, `kubeconfig-<slug>`, `console-kubeconfig-generator` и `console-kubeconfig-generator-<число>`, а также basic-auth-proxy, если для LDAP-провайдера включена базовая аутентификация.

Удаление Secret не приводит к смене секрета: пока значение сохраняется во внутренних параметрах модуля, хук восстановит Secret с прежним значением.

Чтобы сменить секрет, выполните следующие действия:

1. Если неймспейс `d8-user-authn` управляется с помощью GitOps-инструмента, исключите Secret `kubernetes-dex-client-app-secret` из синхронизации. Иначе GitOps-инструмент восстановит прежнее значение.

1. Очистите поле `secret`:

   ```shell
   d8 k -n d8-user-authn patch secret kubernetes-dex-client-app-secret --type merge -p '{"data":{"secret":""}}'
   ```

1. Перезапустите Deckhouse Platform, чтобы хук зарегистрировал пустое поле и сгенерировал новый секрет:

   ```shell
   d8 k -n d8-system rollout restart deployment/deckhouse
   ```

1. Убедитесь, что значение секрета изменилось:

   ```shell
   d8 k -n d8-user-authn get secret kubernetes-dex-client-app-secret -o jsonpath='{.data.secret}'
   ```

   Если значение не изменилось, повторите шаги 2 и 3. Модуль мог восстановить прежнее значение до перезапуска Deckhouse Platform.

После смены секрета конфигурация использующих его компонентов в кластере обновится автоматически, а их поды будут перезапущены.

Файлы kubeconfig, сгенерированные в веб-интерфейсе Deckhouse до смены секрета, содержат прежний клиентский секрет и больше не обновляют токены. Сгенерируйте их заново. Уже выданные ID-токены продолжат действовать до истечения их срока действия, определяемого [параметром `settings.idTokenTTL`](configuration.html#parameters-idtokenttl) (по умолчанию — 10 минут).

## Как включить SSO по Kerberos (SPNEGO) для LDAP?

Если на стороне клиента настроено доменное SSO (браузер доверяет домену Dex), Dex может принимать Kerberos‑билеты по заголовку `Authorization: Negotiate` и выполнять аутентификацию без отображения формы ввода логина/пароля.

Включение SSO по Kerberos (SPNEGO) для LDAP:

1. Создайте в AD/KDC SPN `HTTP/<DEX_FQDN>` для сервисной учётной записи и сгенерируйте `keytab`.
1. В кластере создайте секрет в неймспейсе `d8-user-authn` с ключом `krb5.keytab`.
1. В ресурсе DexProvider (тип LDAP) включите блок [`spec.ldap.kerberos`](/modules/user-authn/cr.html#dexprovider-v1-spec-ldap-kerberos) и настройте в нём параметры:
   - `enabled: true`;
   - `keytabSecretName: <имя секрета>`;
   - опционально: `expectedRealm`, `usernameFromPrincipal`, `fallbackToPassword`.

Dex автоматически смонтирует `keytab` и начнёт принимать SPNEGO. `krb5.conf` на сервере не обязателен — билеты проверяются по keytab.

## Как настроить базовую аутентификацию для доступа к Kubernetes API через LDAP?

Используйте настройки модуля `control-plane-manager`:

1. Включите параметр [`apiserver.publishAPI.ingress.enabled`](/modules/control-plane-manager/configuration.html#parameters-apiserver-publishapi-ingress-enabled) в конфигурации модуля `control-plane-manager`.
1. Создайте [DexProvider](cr.html#dexprovider) типа `LDAP` и установите параметр [`enableBasicAuth: true`](cr.html#dexprovider-v1-spec-ldap-enablebasicauth).
1. Выдайте группам из LDAP права с помощью RoleBinding или ClusterRoleBinding [гранулярной ролевой модели](/modules/user-authz/#гранулярная-ролевая-модель).
1. Передайте пользователям kubeconfig с настроенными параметрами базовой аутентификации (логин и пароль LDAP).

{% alert level="warning" %}
В кластере может быть только один провайдер аутентификации со включённым параметром [`enableBasicAuth`](cr.html#dexprovider-v1-spec-ldap-enablebasicauth).
{% endalert %}

Подробный пример описан в разделе [Примеры конфигурации](/modules/user-authn/usage.html#настройка-базовой-аутентификации).

## Как Dex защищен от подбора логина и пароля?

Dex ограничивает частоту неудачных попыток входа с одного IP-адреса на форме входа, эндпоинте токенов, странице смены пароля и шагах 2FA. Ограничение настраивается параметром [`rateLimit`](configuration.html#parameters-ratelimit) и по умолчанию выключено.

Кроме того, Dex блокирует учётную запись после неудачных попыток входа. Блокировка настраивается параметром [`passwordPolicy.lockout`](configuration.html#parameters-passwordpolicy-lockout). Она действует для локальных пользователей, а для пользователей LDAP и Crowd — если их типы указаны в [`applyToConnectors`](configuration.html#parameters-passwordpolicy-lockout-applytoconnectors).

## Какой адрес клиента видит Dex?

Dex использует адрес клиента в трёх местах:

* в ограничении частоты неудачных попыток с одного адреса ([`rateLimit`](configuration.html#parameters-ratelimit));
* в журнале входов (ключ `client_remote_addr`);
* в списке устройств пользователя ([`ipAddress`](cr.html#useraccount-v1alpha1-status-sessions-ipaddress) в объекте UserAccount).

Dex берёт адрес, который ему передаёт Ingress-контроллер платформы (каким заголовкам он доверяет, описано в параметре [`rateLimit`](configuration.html#parameters-ratelimit)). Поэтому адрес верный, только если Ingress-контроллер сам видит адрес клиента. Балансировщик перед Ingress-контроллером, который подменяет адрес клиента своим, скрывает его. Тогда Dex видит адрес балансировщика для всех пользователей:

* ограничение считает неудачные попытки всех пользователей вместе, поэтому ошибки одного пользователя могут привести к отказам во входе другим;
* журнал входов и список устройств пользователя показывают адрес балансировщика.

Чтобы Ingress-контроллер получал адрес клиента, настройте объект [IngressNginxController](/modules/ingress-nginx/cr.html#ingressnginxcontroller):

* если балансировщик поддерживает протокол PROXY, используйте inlet с ним, например `LoadBalancerWithProxyProtocol` или `HostPortWithProxyProtocol`;
* если запросы приходят через HTTP-прокси, который добавляет заголовок `X-Forwarded-For`, включите для inlet параметр `behindL7Proxy` и укажите адреса прокси в `acceptClientIPHeadersFrom`. Параметр `realIPHeader` задаёт другой заголовок и работает только вместе с `behindL7Proxy`.

Чтобы проверить, какой адрес видит Dex, выполните вход и сравните ключ `client_remote_addr` в строке `login successful` журнала Dex с адресом своего компьютера.

## Как узнать, почему пользователю отказано во входе?

Dex записывает каждый вход в журнал в формате JSON. Отказ во входе записывается с уровнем `WARN` и полем `reason`:

* `invalid_credentials` — неверный логин или пароль либо страница смены пароля открыта вне входа, который на неё привёл;
* `invalid_totp` — неверный или уже использованный код 2FA;
* `not_in_allowed_groups` — пользователь не входит в группы, которых требуют настройки провайдера;
* `not_allowed` — пользователя нет в списке разрешённых (поле `rule` указывает список);
* `account_locked` — пользователь заблокирован;
* `rate_limited` — с IP-адреса клиента пришло слишком много неудачных попыток (вместо провайдера, клиента и пользователя запись содержит запрошенный путь в поле `path`);
* `upstream_refused` — провайдер отказал в продлении сессии, потому что пользователя в нём больше нет или он потерял доступ.
* `revoked` — refresh-токен, код авторизации или сессия браузера выданы до операции `Lock`, `ResetPassword`, `Reset2FA` или `Logout` либо до удаления пользователя.
* `login_expired` — запрос входа истёк или не найден (вход уже завершён либо такого не было, в том числе подделанный или повторно отправленный `state`). Вместо клиента и пользователя запись содержит запрошенный путь в поле `path` и, если путь запроса содержит идентификатор провайдера, `connector_id`.

В записи также есть `connector_id`, `client_id` и известные атрибуты пользователя, например `username` и `email`. При отказе по группам в записи также есть `user_groups` и `allowed_groups`. Сбой Dex или провайдера записывается с уровнем `ERROR`.

Чтобы найти отказы в журнале Dex, выполните:

```shell
d8 k -n d8-user-authn logs -l app=dex -c dex --tail=-1 | grep '"reason"'
```

## UserOperation в статусе Failed — что делать?

Проверьте поле `status.message` объекта UserOperation, чтобы узнать описание ошибки:

```shell
d8 k get useroperation <имя> -o jsonpath='{.status.message}'
```

Устраните причину (например, неверный хеш пароля или несуществующий пользователь), затем создайте новый UserOperation. UserOperation выполняется один раз, и изменения его спецификации после создания игнорируются.

## Как разблокировать пользователя?

Используйте команду:

```shell
d8 iam user unlock <USERNAME>
```

Команда разблокирует локального пользователя. Чтобы разблокировать пользователя внешнего провайдера, создайте UserOperation с `type: Unlock` и [`spec.target`](cr.html#useroperation-v1-spec-target), как описано [в разделе «Операции над внешними пользователями»](usage.html#операции-над-внешними-пользователями). UserOperation со `spec.user` также разблокирует локального пользователя. Операция `Lock` уже завершила сессии пользователя, и `Unlock` их не восстанавливает, поэтому пользователь входит заново. Секрет 2FA пользователя удаляет только `Reset2FA`.

## Пользователь заблокирован автоматически — почему?

Количество неудачных попыток входа превысило [`passwordPolicy.lockout.maxAttempts`](configuration.html#parameters-passwordpolicy-lockout-maxattempts). Пользователь блокируется на время, указанное в [`passwordPolicy.lockout.lockDuration`](configuration.html#parameters-passwordpolicy-lockout-lockduration), после чего разблокируется автоматически. Локальные пользователи блокируются всегда. Пользователи LDAP и Crowd блокируются, только если их тип указан в [`passwordPolicy.lockout.applyToConnectors`](configuration.html#parameters-passwordpolicy-lockout-applytoconnectors). Dex хранит блокировку сам и не создаёт UserOperation. Администратор может также разблокировать пользователя вручную командой `d8 iam user unlock <USERNAME>` (локальные пользователи) или создав UserOperation с `type: Unlock` (со `spec.user` для локальных пользователей, со `spec.target` для пользователей LDAP и Crowd).

Заблокирован ли пользователь и до какого времени, показывают столбцы `Locked` и `LockedUntil` в выводе `d8 k get useraccounts`. Модуль ведёт объект [UserAccount](cr.html#useraccount) для каждого локального пользователя и для каждого пользователя, который входил через внешний провайдер.

## Можно ли удалить объект UserIdentity?

Нет. Dex хранит секрет 2FA, блокировку и время последнего входа учётной записи в объекте UserIdentity в неймспейсе `d8-user-authn`. В аннотации `user-authn.deckhouse.io/generation` объект также хранит поколение учётной записи, по которому модуль отзывает её токены. Модуль отклоняет запрос на удаление UserIdentity. Чтобы удалить локального пользователя, удалите User. Чтобы сбросить 2FA или блокировку, используйте UserOperation с типом `Reset2FA` или `Unlock`.

## Можно ли отменить операцию UserOperation?

Нет. UserOperation выполняется один раз. Чтобы отменить эффект операции, создайте обратную операцию, например UserOperation с `type: Unlock` после операции `Lock`.
