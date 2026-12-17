---
title: "Интеграция с внешними провайдерами аутентификации"
permalink: ru/admin/configuration/access/authentication/external-authentication-providers.html
description: "Интеграция платформы Deckhouse Platform с внешними провайдерами аутентификации включая LDAP, OIDC, GitHub, GitLab, Atlassian Crowd и Bitbucket. Пошаговое руководство по настройке."
lang: ru
---

Подключение внешнего провайдера аутентификации позволяет использовать единые учетные данные для входа в несколько кластеров и одновременно работать с несколькими провайдерами.

Deckhouse Platform поддерживает подключение следующих внешних провайдеров и протоколов аутентификации:

- [LDAP (например, Active Directory)](#интеграция-по-ldap);
- [OIDC (например, Okta, Keycloak, Gluu, Blitz Identity Provider)](#интеграция-по-oidc-openid-connect);
- [SAML 2.0](#интеграция-по-saml-20);
- [GitHub](#интеграция-с-github);
- [GitLab](#интеграция-с-gitlab);
- [Atlassian Crowd](#интеграция-с-atlassiancrowd);
- [Bitbucket Cloud](#интеграция-с-bitbucketcloud).

{% alert level="info" %}
Чтобы настроить парольную политику внешних пользователей, используйте систему провайдера.
Для пользователей LDAP и Atlassian Crowd Deckhouse Platform дополнительно поддерживает [двухфакторную аутентификацию](local.html#настройка-двухфакторной-аутентификации-2fa) через Dex.
{% endalert %}

## Общая схема интеграции

{% alert level="info" %}
[Параметр `allowedGroups`](/modules/user-authn/cr.html#dexprovider-v1-spec-oidc-allowedgroups) в ресурсе DexProvider позволяет ограничить вход только пользователям, входящим в указанные группы.
Если список `allowedGroups` задан, пользователь обязан состоять хотя бы в одной из этих групп — иначе аутентификация будет считаться неудачной.
Если параметр не указан, фильтрация по группам не применяется.
{% endalert %}

1. Создайте OAuth-приложение у провайдера аутентификации:
    - укажите Redirect URI вида `https://dex.<publicDomainTemplate>/callback`;
    - получите `clientID` и `clientSecret`.

    > **Важно**. При указании Redirect URI подставьте значение `publicDomainTemplate` без `%s`. Например, если указано `publicDomainTemplate: '%s.sandbox1.deckhouse-docs.flant.com'`, то фактический URI будет `https://dex.sandbox1.deckhouse-docs.flant.com/callback`.
    >
    > Для того, чтобы узнать адрес Dex (URI), выполните команду:
    >
    > ```console
    > d8 k -n d8-user-authn get ingress dex -o jsonpath="{.spec.rules[*].host}"
    > ```

1. Создайте [ресурс DexProvider](/modules/user-authn/cr.html#dexprovider) с учётом специфики выбранного провайдера.
1. Включите [модуль `user-authn`](/modules/user-authn/) (если он выключен).

   Сделать это можно как через веб-интерфейс администратора, так и через CLI. Далее приведен пример работы через [Deckhouse CLI](/products/kubernetes-platform/documentation/v1/cli/d8/) (требуется настроенный на работу с кластером контекст kubectl).

   Проверьте статус модуля:

   ```shell
   d8 k get module user-authn
   ```

   Пример вывода:

   <!-- markdownlint-disable MD031 -->
   ```console
   NAME         STAGE   SOURCE     PHASE       ENABLED   READY
   user-authn           Embedded   Available   True      True
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

   Включите модуль через CLI:

   ```shell
   d8 system module enable user-authn
   ```

1. Настройте [модуль `user-authn`](/modules/user-authn/).

   - Откройте настройки модуля `user-authn` (создайте ресурс ModuleConfig `user-authn`, если его нет):

     ```shell
     d8 k edit mc user-authn
     ```

   - Укажите необходимые параметры модуля в секции `spec.settings`. Подробнее о настройках модуля `user-authn` можно узнать в разделе [справки модуля](/modules/user-authn/).

     Пример конфигурации `user-authn`:

     ```yaml
     apiVersion: deckhouse.io/v1alpha1
     kind: ModuleConfig
     metadata:
       name: user-authn
     spec:
       version: 3
       enabled: true
       settings:
         kubeconfigGenerator:
         - id: direct
           masterURI: https://159.89.5.247:6443
           description: "Direct access to kubernetes API"
     ```

   - Чтобы опубликовать Kubernetes API через [Ingress-контроллер](../../../../glossary.html#ingress-controller) или Gateway API, включите параметр [`apiserver.publishAPI.ingress.enabled`](/modules/control-plane-manager/configuration.html#parameters-apiserver-publishapi-ingress-enabled) в настройках модуля `control-plane-manager`:

     ```yaml
     apiVersion: deckhouse.io/v1alpha1
     kind: ModuleConfig
     metadata:
       name: control-plane-manager
     spec:
       version: 3
       enabled: true
       settings:
         apiserver:
           publishAPI:
             ingress:
               enabled: true
     ```

   Подробнее о способах публикации Kubernetes API — [в документации модуля `control-plane-manager`](/modules/control-plane-manager/#публикация-api-kubernetes).

После настройки интеграции в кластере с внешним провайдером аутентификации, аутентификация через него станет возможна в веб-интерфейсах платформы. О настройке аутентификации для пользовательских приложений можно узнать в разделе [Использование → IAM → Аутентификация](../../../../user/access/authentication.html).

### Ограничение идентичностей провайдера

Пользователь, вошедший через DexProvider, получает email и группы, которые сообщает провайдер идентификации. Email служит именем пользователя в Kubernetes. Поэтому провайдер даёт своим пользователям все права, уже выданные в кластере этим email и группам.

Чтобы ограничить набор идентичностей, используйте параметр [`spec.allowedIdentities`](/modules/user-authn/cr.html#dexprovider-v1-spec-allowedidentities):

- `emails` и `emailDomains` описывают email, которые провайдер может утвердить. Для любого другого email Dex отказывает во входе.
- `groups` описывает имена групп, которые провайдер может утвердить. Dex оставляет в токене только перечисленные группы и отказывает во входе, если не осталось ни одной.

Ограничения действуют для провайдера любого типа в дополнение к фильтрам групп этого типа, например `oidc.allowedGroups`, `gitlab.groups` или `crowd.groups`. Имена групп сравниваются точно. Вложенность объектов Group список не расширяет.

Dex проверяет ограничения при входе, при каждом запросе с refresh-токеном и при базовой аутентификации в API-сервере через LDAP-провайдер. Refresh-токен, который не проходит ограничения, Dex отзывает, поэтому сужение ограничений завершает текущие сессии исключённых пользователей. Для провайдеров Crowd и OIDC basic-auth-proxy проверяет учётные данные напрямую у провайдера, поэтому при базовой аутентификации ограничения не действуют.

Те же ограничения определяют, кто может создать или изменить провайдер: нужно иметь право назначать все роли, уже выданные email и группам, которые провайдер может сообщить. Создать или изменить провайдер без ограничения по email может только SuperAdmin. Провайдер Crowd или OIDC с `enableBasicAuth: true` считается провайдером без ограничения по email, поэтому создать его или включить в нём `enableBasicAuth` может только SuperAdmin.

Пример провайдера, ограниченного доменом email и группой:

```yaml
apiVersion: deckhouse.io/v1
kind: DexProvider
metadata:
  name: contractors
spec:
  type: OIDC
  displayName: Contractors
  oidc:
    issuer: https://idp.contractor.example
    clientID: dex
    clientSecret: secret
  allowedIdentities:
    emailDomains: [contractor.example]
    groups: [contractors]
```

Без проверки выполняются: смена `clientSecret` или `bindPW`, изменение `displayName`, выключение провайдера, сужение ограничений, повторное применение того же манифеста и удаление провайдера. Любое другое изменение проверяется как подключение нового провайдера, в том числе включение выключенного провайдера.

Если проверка не пройдена, в ошибке перечислены роли, которые провайдер мог бы получить, например:

```text
dexproviders.deckhouse.io "corp": the provider can assert identities that already carry roles [user-authz:super-admin]; the requester's can-assign range is basic<=ClusterAdmin and does not cover them. Narrow spec.allowedIdentities (emails, emailDomains, groups) or ask a SuperAdmin
```

### Префикс для групп провайдера

Кластер определяет группы, которые сообщает провайдер, по их именам, поэтому правило для группы `admins` действует на каждого участника любой группы `admins`. Если два провайдера, например каталог LDAP и GitLab, сообщают группу с одним именем, участники обеих получают права по этому правилу.

Поле [`spec.groupPrefix`](/modules/user-authn/cr.html#dexprovider-v1-spec-groupprefix) объекта DexProvider добавляет префикс перед каждой группой, которую утверждает провайдер, независимо от его типа. При `groupPrefix: corp-ldap:` группа `admins` каталога называется `corp-ldap:admins` в токенах, в правилах (субъекты объектов AuthorizationRule) и в `allowedGroups` объектов DexClient и DexAuthenticator.
Префикс отделяет группы провайдеров друг от друга, только когда свой префикс есть у каждого провайдера, который может сообщить такие имена. Провайдер без префикса передаёт имена групп как есть (OIDC, команда GitHub вида `org:team`, GitLab, SAML и локальные группы) и может сообщить имя, которое начинается с префикса. Если правила опираются на группы с префиксом, задайте префикс каждому провайдеру.

Следующий провайдер добавляет к группам каталога LDAP префикс `corp-ldap:`:

```yaml
apiVersion: deckhouse.io/v1
kind: DexProvider
metadata:
  name: corp-ldap
spec:
  type: LDAP
  displayName: Corp
  groupPrefix: "corp-ldap:"
  allowedIdentities:
    groups:
      - "corp-ldap:admins"
      - "corp-ldap:developers"
  ldap:
    host: ldap.example.com:636
    userSearch:
      baseDN: ou=people,dc=example,dc=com
      username: mail
      idAttr: DN
      emailAttr: mail
```

При настройке префикса учитывайте следующее:

* Префикса по умолчанию нет. Префикс переименовывает группы, а правила, написанные для старых имён, перестают действовать на пользователей провайдера и лишают их доступа. Существующий провайдер получает префикс только когда вы его зададите. Сначала перепишите правила, затем задайте префикс.
* Переписать нужно субъекты ClusterAuthorizationRule и AuthorizationRule, группы ClusterRoleBinding и RoleBinding, `auth.allowedUserGroups` в ModuleConfig модулей `openvpn`, `documentation`, `istio`, `cilium-hubble` и `deckhouse-tools` (эти модули собирают DexAuthenticator из этой настройки), `allowedIdentities.groups` DexProvider и `allowedGroups` объектов DexAuthenticator и DexClient.
* После того как префикс задан или изменён, пользователи провайдера входят заново, и новые токены содержат префикс.
* Уже выданные access- и ID-токены сохраняют старые имена только до истечения срока их действия. Правило, которое всё ещё называет группу без префикса, в том числе правило `cluster-admin`, перестаёт совпадать, как только этих токенов не останется.
* Токен, который под Dex со старой конфигурацией выдаёт позже чем через 30 минут после смены, может сохранить старые имена. Правила, переписанные под префикс, к ним не подходят.
* Списки, которые называют группы Dex, принимают имена с префиксом: `allowedIdentities.groups` провайдера и `allowedGroups` объектов DexClient и DexAuthenticator. Каждое имя в `allowedIdentities.groups` должно начинаться с `groupPrefix`, иначе API отклоняет манифест, потому что Dex добавляет префикс до сравнения.
* Настройки групп в блоке типа провайдера (например, `oidc.allowedGroups`, `gitlab.groups`, `crowd.groups` и `ldap.groupSearch`) относятся к группам провайдера идентификации и принимают его имена, без префикса.
* Группа, которая уже начинается с префикса, сохраняет своё имя.
* Префикс заканчивается двоеточием, как `corp-ldap:`, и отличается от префикса любого другого DexProvider и от префиксов групп любого TokenExchangeProvider. Ни один из двух префиксов не может начинаться с другого. Admission-вебхуки отклоняют префикс, который это нарушает, какой бы из объектов ни создавался или менялся последним.
* Префикс не может начинаться с `system:`, который зарезервирован за API-сервером Kubernetes, или с `peering:`, который зарезервирован для ServiceAccount неймспейса `d8-peering`. Его нельзя задать вместе с `enableBasicAuth` у провайдера `OIDC` или `Crowd`, потому что basic-auth-proxy проверяет учётные данные у такого провайдера напрямую и передаёт его группы как есть, поэтому префикс к ним не применился бы. Базовая аутентификация провайдера `LDAP` идёт через Dex и получает префикс.
* С префиксом провайдер может утвердить только группы, которые начинаются с него. Поэтому проверка того, кто может создать или изменить провайдер ([«Ограничение идентичностей провайдера»](#ограничение-идентичностей-провайдера)), из ролей, выданных группам, учитывает только роли групп с этим префиксом.

### Пользователи удалённого провайдера

Если DexProvider удалить и создать заново под тем же именем в течение 30 дней, второй фактор и блокировки его пользователей сохранятся.
При более позднем восстановлении провайдера пользователю, который не входил 30 дней и чьи данные уже удалены, потребуется заново зарегистрировать второй фактор.
Учётная запись с действующей блокировкой сохраняет блокировку и второй фактор до окончания блокировки.

### Проверка подключения провайдера

Контроллер `user-authn` проверяет подключение каждого включённого [DexProvider](/modules/user-authn/cr.html#dexprovider) и каждого [TokenExchangeProvider](/modules/user-authn/cr.html#tokenexchangeprovider). Для каждой проверки DexProvider и TokenExchangeProvider он создаёт ресурс [DexProviderCheck](/modules/user-authn/cr.html#dexprovidercheck) и записывает результат проверки в его `status`. Проверка повторяется каждый час и после каждого изменения провайдера. Страница провайдера в [веб-интерфейсе Deckhouse Platform](../../../../glossary.html#web-ui) показывает результат, а действие «Проверить подключение» запускает проверку заново.

Проверка DexProvider выполняется, чтобы убедиться в следующем:

- DexProvider существует и включён;
- эндпоинт Dex discovery внутри кластера доступен;
- эндпоинт внешнего провайдера доступен.

Для OIDC-провайдеров дополнительно читаются discovery-документ и JWKS. Для LDAP-провайдеров проверяется доступность TCP/TLS/StartTLS и, если включён Kerberos, наличие секрета с keytab. Также проверяется, что провайдер принимает учётные данные клиента или сервисной учётной записи (GitHub, GitLab, Bitbucket Cloud, Crowd, OIDC, bind в LDAP), и выводятся предупреждения об отключённой проверке TLS и о сертификатах, срок действия которых скоро истекает. Проверка не выполняет полный сценарий входа и не проверяет пароль тестового пользователя.

Проверка TokenExchangeProvider выполняется, чтобы убедиться в том, что провайдер готов (условие `Ready`) и Dex доступен. Если ключи читаются из discovery-документа, она также убеждается в следующем:

- discovery-документ читается по TLS с сертификатом центра сертификации (CA) из `spec.keys.discovery.caData` и системными корневыми сертификатами;
- издатель в документе совпадает с `spec.issuer`;
- набор ключей (`jwks_uri`) отдаётся по HTTPS и содержит хотя бы один ключ.

Ресурс DexProviderCheck с результатами проверки DexProvider называется так же как провайдер. Для просмотра результатов проверки используйте команду:

```shell
d8 k get dexproviderchecks github -o yaml
```

Ресурс DexProviderCheck с результатами проверки TokenExchangeProvider получает имя вида `tokenexchangeprovider.<NAME>` (где `<NAME>` — имя провайдера). Для просмотра результатов проверки используйте команду:

```shell
d8 k get dexproviderchecks tokenexchangeprovider.gitlab-ci -o yaml
```

Чтобы запустить проверку заново, удалите DexProviderCheck. Контроллер создаст его снова через 30 секунд и запустит проверку. Чтобы запустить проверку сразу, создайте DexProviderCheck сами в течение этих 30 секунд под тем же именем:

```yaml
apiVersion: deckhouse.io/v1
kind: DexProviderCheck
metadata:
  name: github
spec:
  providerName: github
  initiatorType: Admin
```

Для TokenExchangeProvider укажите также `providerKind: TokenExchangeProvider`:

```yaml
apiVersion: deckhouse.io/v1
kind: DexProviderCheck
metadata:
  name: tokenexchangeprovider.gitlab-ci
spec:
  providerName: gitlab-ci
  providerKind: TokenExchangeProvider
  initiatorType: Admin
```

Изменение существующего DexProviderCheck, например через `d8 k apply`, не запускает проверку заново. Проверку с другим именем контроллер удаляет. Выключенный DexProvider он не проверяет.

### Диагностика истёкшего запроса входа

В журнале Dex значение `reason: login_expired` означает, что запрос входа истёк, уже завершён или не найден, в том числе при повторной отправке `state`.
Такая запись содержит путь запроса в поле `path` и идентификатор провайдера `connector_id`, если он указан в пути, вместо клиента и пользователя.
На завершение входа отводится 10 минут. Попросите пользователя [начать вход заново](../../../../user/access/authentication.html#истечение-времени-входа).

### Интеграция по OIDC (OpenID Connect)

Аутентификация через OIDC-провайдера требует регистрации клиента (или создания приложения). Сделайте это по документации вашего провайдера (например, [Okta](https://help.okta.com/en-us/Content/Topics/Apps/Apps_App_Integration_Wizard_OIDC.htm), [Keycloak](https://www.keycloak.org/docs/latest/server_admin/index.html#proc-creating-oidc-client_server_administration_guide), [Gluu](https://gluu.org/docs/gluu-server/4.4/admin-guide/openid-connect/#manual-client-registration) или [Blitz](https://docs.identityblitz.ru/latest/integration-guide/oidc-app-enrollment.html)).

Полученные в ходе выполнения инструкции `clientID` и `clientSecret` укажите в [ресурсе DexProvider](/modules/user-authn/cr.html#dexprovider).

{% alert level="info" %}
При регистрации приложения в любом OIDC-провайдере необходимо указать адрес перенаправления (Redirect URI). Для интеграции с DexProvider используйте следующий формат: `https://dex.<publicDomainTemplate>/callback`, где [`publicDomainTemplate`](../../../../reference/api/global.html#parameters-modules-publicdomaintemplate) — [шаблон DNS-имен](../../../../glossary.html#public-domain-template) вашего кластера, определенный в модуле `global`.
{% endalert %}

{% alert level="info" %}
Для обеспечения корректного отзыва токена при выходе из приложения и требования повторной авторизации установите параметр `promptType` в значение `login`. Это гарантирует, что пользователю будет предложено повторно ввести учетные данные при повторной аутентификации.
{% endalert %}

Чтобы настроить детальный (гранулированный) доступ пользователей к приложениям:

- добавьте параметр `allowedUserGroups` в ModuleConfig нужного приложения;
- добавьте соответствующие группы пользователю, используя те же наименования групп как на стороне провайдера, так и на стороне Deckhouse.

#### Keycloak

В процессе настройки Keycloak выберите подходящий `realm`, добавьте пользователя в [Users](https://www.keycloak.org/docs/latest/server_admin/index.html#assembly-managing-users_server_administration_guide) и создайте клиент в разделе [Clients](https://www.keycloak.org/docs/latest/server_admin/index.html#proc-creating-oidc-client_server_administration_guide) с включённой [аутентификацией](https://www.keycloak.org/docs/latest/server_admin/index.html#capability-config), необходимой для генерации `clientSecret`. Затем выполните следующие шаги:

1. Создайте в разделе [Client scopes](https://www.keycloak.org/docs/latest/server_admin/#_client_scopes) `scope` с именем `groups`, и назначьте ему предопределенный маппинг `Group Membership` («Client scopes» → «Client scope details» → «Mappers» → «Configure a new mapper»). В поле «Name» и «Token Claim Name» впишите `groups`, в параметре «Full group path» задайте `off`.
1. В созданном ранее клиенте добавьте данный `scope` [во вкладке Client scopes](https://www.keycloak.org/docs/latest/server_admin/#_client_scopes_linking) («Clients → «Client details» → «Client Scopes» → «Add client scope»).
1. В полях «Valid redirect URIs», «Valid post logout redirect URIs» и «Web origins» [конфигурации клиента](https://www.keycloak.org/docs/latest/server_admin/#general-settings) укажите `https://dex.<publicDomainTemplate>/*`, где `publicDomainTemplate` – это [указанный](../../../../reference/api/global.html#parameters-modules-publicdomaintemplate) шаблон DNS-имен кластера в модуле `global`.

Пример настройки провайдера для интеграции с Keycloak:

```yaml
apiVersion: deckhouse.io/v1
kind: DexProvider
metadata:
  name: keycloak
spec:
  type: OIDC
  displayName: My Company Keycloak
  oidc:
    issuer: https://keycloak.my-company.com/realms/myrealm # Используйте имя вашего realm
    clientID: plainstring
    clientSecret: plainstring
    insecureSkipEmailVerified: true
    getUserInfo: true
    scopes:
      - openid
      - profile
      - email
      - groups
```

Если в Keycloak не используется подтверждение учетных записей по email, для корректной работы с ним в качестве провайдера аутентификации внесите изменения в настройку [`Client scopes`](https://www.keycloak.org/docs/latest/server_admin/#_client_scopes_linking) одним из следующих способов:

* Удалите маппинг `Email verified` («Client Scopes» → «Email» → «Mappers»).
  Это необходимо для корректной обработки значения `true` в поле [`insecureSkipEmailVerified`](/modules/user-authn/cr.html#dexprovider-v1-spec-oidc-insecureskipemailverified) и правильной выдачи прав пользователям с неподтвержденным email.

* Если отредактировать или удалить маппинг `Email verified` невозможно, создайте отдельный Client Scope с именем `email_dkp` (или любым другим) и добавьте в него два маппинга:
  * `email`: «Client Scopes» → `email_dkp` → «Add mapper» → «From predefined mappers» → `email`;
  * `email verified`: «Client Scopes» → `email_dkp` → «Add mapper» → «By configuration» → «Hardcoded claim». Укажите следующие поля:
    * «Name»: `email verified`;
    * «Token Claim Name»: `emailVerified`;
    * «Claim value»: `true`;
    * «Claim JSON Type»: `boolean`.
  
  После этого в клиенте, зарегистрированном для кластера Deckhouse Platform, в разделе «Clients» для `Client scopes` замените значение `email` на `email_dkp`.

  В [ресурсе DexProvider](/modules/user-authn/cr.html#dexprovider) укажите параметр `insecureSkipEmailVerified: true` и в поле `.spec.oidc.scopes` замените название Client Scope на `email_dkp`, следуя примеру:

  ```yaml
  scopes:
   - openid
   - profile
   - email_dkp
   - groups
  ```

{% alert level="warning" %}
При `insecureSkipEmailVerified: true` Dex принимает неподтверждённые email-адреса. Права выдаются по email, поэтому используйте этот параметр, только если провайдер не позволяет пользователям указывать произвольный email.
{% endalert %}

#### Blitz Identity Provider

Пример настройки провайдера для интеграции с Blitz Identity Provider:

```yaml
apiVersion: deckhouse.io/v1
kind: DexProvider
metadata:
  name: blitz
spec:
  displayName: Blitz Identity Provider
  oidc:
    basicAuthUnsupported: false
    claimMapping:
      email: email
      groups: your_claim # Claim для получения групп пользователя, группы пользователя настраиваются на стороне провайдера Blitz Identity Provider.
    clientID: clientID
    clientSecret: clientSecret
    getUserInfo: true
    insecureSkipVerify: false
    issuer: https://yourdomain.idblitz.ru/blitz
    promptType: consent 
    scopes:
    - profile
    - openid
    userIDKey: sub
    userNameKey: email
  type: OIDC
```

#### Okta

Пример настройки провайдера для интеграции с Okta:

```yaml
apiVersion: deckhouse.io/v1
kind: DexProvider
metadata:
  name: okta
spec:
  type: OIDC
  displayName: My Company Okta
  oidc:
    issuer: https://my-company.okta.com
    clientID: plainstring
    clientSecret: plainstring
    getUserInfo: true
```

После включения интеграции с Okta можно  использовать группы пользователей из Okta, для управления правами. Например, можно задать список групп, пользователи из которых получат доступ к [Grafana](../../../../user/web/grafana.html).

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: prometheus
spec:
  version: 2
  settings:
    auth:
      allowedUserGroups:
        - adm-grafana-access
        - grafana-access
```

### Интеграция по SAML 2.0

В примере представлены настройки провайдера для интеграции с SAML 2.0 Identity Provider (например, [AD FS](https://learn.microsoft.com/en-us/windows-server/identity/ad-fs/ad-fs-overview), [Okta](https://help.okta.com/en-us/content/topics/apps/apps_app_integration_wizard_saml.htm), [Keycloak](https://www.keycloak.org/docs/latest/server_admin/index.html#_client-saml-configuration)).

```yaml
apiVersion: deckhouse.io/v1
kind: DexProvider
metadata:
  name: saml-provider
spec:
  type: SAML
  displayName: Корпоративный SAML
  saml:
    ssoURL: https://saml-idp.example.com/saml/sso
    rootCAData: |
      -----BEGIN CERTIFICATE-----
      MIIFaDC...
      -----END CERTIFICATE-----
    entityIssuer: https://dex.example.com/callback
    ssoIssuer: https://saml-idp.example.com
    usernameAttr: name
    emailAttr: email
    groupsAttr: groups
    nameIDPolicyFormat: persistent
```

Для настройки SAML Identity Provider:

1. Зарегистрируйте Dex как Service Provider (SP) в вашем IdP со следующими параметрами:
   - **ACS URL (Assertion Consumer Service)**: `https://dex.<modules.publicDomainTemplate>/callback`;
   - **Entity ID**: `https://dex.<modules.publicDomainTemplate>/callback`;
   - **Формат NameID**: `persistent` или `emailAddress`.

1. Настройте сопоставление атрибутов в IdP для отправки атрибутов `email`, `name` (имя пользователя) и `groups` в SAML assertion.

1. Экспортируйте сертификат подписи IdP и укажите его в поле `rootCAData` ресурса [DexProvider](/modules/user-authn/cr.html#dexprovider).

{% alert level="info" %}
SAML не поддерживает refresh-токены. Dex кеширует данные пользователя из первого SAML-утверждения (assertion) и возвращает их при последующих запросах с refresh-токеном. Время жизни сессии ограничивается параметром [`refreshTokenAbsoluteLifetime`](/modules/user-authn/configuration.html#parameters-refreshtokenabsolutelifetime) модуля `user-authn`.
{% endalert %}

### Интеграция по LDAP

Для настройки аутентификации создайте в LDAP учетную запись с правами только на чтение (service account). Эта учетная запись будет использоваться для выполнения поисковых запросов в каталоге LDAP.
Для этого вида интеграции также можно настроить блокировку пользователя после неудачных попыток входа. Для этого укажите тип провайдера в параметре [`passwordPolicy.lockout.applyToConnectors`](/modules/user-authn/configuration.html#parameters-passwordpolicy-lockout-applytoconnectors) модуля `user-authn`.

В ресурсе [DexProvider](/modules/user-authn/cr.html#dexprovider) укажите следующие параметры:​

- `bindDN`: Полный DN (Distinguished Name) созданного service account. Например: `cn=readonly,dc=example,dc=org`.
- `bindPW`: Пароль для указанного `bindDN`.

{% alert level="info" %}
Если ваш LDAP-сервер позволяет анонимный доступ для выполнения поисковых запросов, параметры `bindDN` и `bindPW` можно опустить. Однако, рекомендуется использовать аутентифицированный доступ для повышения безопасности.

В параметре `bindPW` укажите пароль в открытом виде (plain text). Dex не поддерживает передачу хешированных паролей в этом параметре.
{% endalert %}

Также вы можете включить поддержку:

- Базовой аутентификации (Basic Authentication) для доступа к Kubernetes API, используя учетные данные LDAP. Для этого установите параметр [`enableBasicAuth: true`](/modules/user-authn/cr.html#dexprovider-v1-spec-ldap-enablebasicauth) в ресурсе [DexProvider](/modules/user-authn/cr.html#dexprovider). Подробнее в разделе [«Доступ с использованием Basic Authentication»](k8s-api-lb.html#доступ-с-использованием-базовой-аутентификации-ldap).
- SSO по Kerberos (SPNEGO) для LDAP. Для этого в ресурсе [DexProvider](/modules/user-authn/cr.html#dexprovider) включите блок `spec.ldap.kerberos`, укажите секрет с keytab в `keytabSecretName` и настройте в нём остальные параметры. Подробнее в разделе [«SSO по Kerberos (SPNEGO) для LDAP»](k8s-api-lb.html#sso-по-kerberos-spnego-для-ldap).

Пример настройки провайдера для интеграции с Active Directory (базовая аутентификация):

```yaml
apiVersion: deckhouse.io/v1
kind: DexProvider
metadata:
  name: active-directory
spec:
  type: LDAP
  displayName: Active Directory
  ldap:
    host: ad.example.com:636
    rootCAData: |
      -----BEGIN CERTIFICATE-----
      MIIFaDC...
      -----END CERTIFICATE-----

    bindDN: cn=dex-readonly,cn=users,dc=example,dc=com
    bindPW: <PASSWORD>

    enableBasicAuth: true

    usernamePrompt: Email Address

    userSearch:
      baseDN: cn=Users,dc=example,dc=com
      filter: "(objectClass=person)"
      username: userPrincipalName
      idAttr: DN
      emailAttr: userPrincipalName
      nameAttr: cn

    groupSearch:
      baseDN: cn=Users,dc=example,dc=com
      filter: "(objectClass=group)"
      userMatchers:
      - userAttr: DN
        groupAttr: member
      nameAttr: cn
```

#### Вложенные группы LDAP

По умолчанию Dex добавляет в токен только группы, в которые пользователь входит напрямую.
Группа, в которую входит группа пользователя, не добавляется.
Чтобы добавлять группы верхних уровней, задайте в параметре [`recursionGroupAttr`](/modules/user-authn/cr.html#dexprovider-v1-spec-ldap-groupsearch-usermatchers-recursiongroupattr) в `userMatchers` атрибут группы, в котором хранятся её участники.
Тогда Dex ищет группы, в которые входит каждая найденная группа, уровень за уровнем, и добавляет их к группам пользователя.
Цикл из групп завершает поиск.

Следующая конфигурация [`groupSearch`](/modules/user-authn/cr.html#dexprovider-v1-spec-ldap-groupsearch) добавляет группы всех уровней через атрибут `member`:

```yaml
    groupSearch:
      baseDN: cn=Users,dc=example,dc=com
      filter: "(objectClass=group)"
      userMatchers:
        - userAttr: DN
          groupAttr: member
          recursionGroupAttr: member
      nameAttr: cn
```

Dex выполняет ещё один поиск для каждой группы каждого уровня при каждом входе и каждом обновлении токенов. Ограничьте `baseDN` и `filter` в `groupSearch` и учитывайте, что вход при глубокой иерархии может занимать больше времени.

#### Вход по нескольким атрибутам LDAP

Поле `userSearch.username` задаёт один атрибут, с которым сравнивается введённое имя пользователя. Чтобы пользователи могли входить по логину или по email, перечислите атрибуты в [`userSearch.usernames`](/modules/user-authn/cr.html#dexprovider-v1-spec-ldap-usersearch-usernames) вместо `username` (задайте один из двух параметров). Dex ищет запись, в которой совпадает любой из них. Если имени соответствует больше одной записи, вход отклоняется.

Следующая конфигурация [`userSearch`](/modules/user-authn/cr.html#dexprovider-v1-spec-ldap-usersearch) позволяет входить по `sAMAccountName` или `userPrincipalName`:

```yaml
    userSearch:
      baseDN: cn=Users,dc=example,dc=com
      filter: "(objectClass=person)"
      usernames: [sAMAccountName, userPrincipalName]
      idAttr: DN
      emailAttr: userPrincipalName
      nameAttr: cn
```

### Интеграция с GitHub

В организации GitHub необходимо создать новое приложение.

Для этого выполните следующие шаги:

1. Перейдите в «Settings» → «Developer settings» → «OAuth App» → «New OAuth App», и в качестве «Authorization callback URL» укажите адрес `https://dex.<publicDomainTemplate>/callback`.
1. Полученные `Client ID` и `Client Secret` укажите в [ресурсе DexProvider](/modules/user-authn/cr.html#dexprovider).

Если в организации ограничен доступ сторонних приложений:

1. Перейдите в «Settings» → «Applications» → «Authorized OAuth Apps» → `<APPLICATION_NAME>` и нажмите «Send Request» для подтверждения.
1. Попросите владельца организации подтвердить запрос.

Пример настройки провайдера для интеграции с GitHub:

```yaml
apiVersion: deckhouse.io/v1
kind: DexProvider
metadata:
  name: github
spec:
  type: Github
  displayName: My Company GitHub
  # Опционально: временно отключить провайдер, не удаляя CR
  # enabled: false
  github:
    clientID: plainstring
    clientSecret: plainstring
```

### Интеграция с GitLab

В GitLab [проекта](../../../../glossary.html#project) необходимо создать новое приложение.

Для этого выполните следующие шаги:

1. Self-hosted-версия GitLab: перейдите в «Admin Area» → «Applications» → «New application» и в качестве «Redirect URI (Callback URL)» укажите адрес `https://dex.<publicDomainTemplate>/callback`, а также выберите «scopes»: `read_user`, `openid`.
1. GitLab Cloud (gitlab.com): под главной учетной записью проекта перейдите в «User Settings» → «Applications» → «Add new application» и в качестве «Redirect URI (Callback URL)» укажите адрес `https://dex.<publicDomainTemplate>/callback`, а также выберите «scopes»: `read_user`, `openid`.
1. Полученные `Application ID` и секрет укажите в [ресурсе DexProvider](/modules/user-authn/cr.html#dexprovider).

{% alert level="info" %}
Для GitLab версии 16 и выше включите опцию «Trusted» при создании приложения. Эта опция доступна при создании приложений в «Admin Area» → «Applications». Установка приложения как доверенного позволяет пропустить шаг авторизации для пользователей, что может быть полезно в контролируемых средах.
{% endalert %}

Пример настройки провайдера для интеграции с GitLab:

```yaml
apiVersion: deckhouse.io/v1
kind: DexProvider
metadata:
  name: gitlab
spec:
  type: Gitlab
  displayName: Dedicated Gitlab
  gitlab:
    baseURL: https://gitlab.example.com
    clientID: plainstring
    clientSecret: plainstring
    groups:
    - administrators
    - users
```

### Интеграция с Atlassian Crowd

В соответствующем проекте Atlassian Crowd необходимо создать новое Generic-приложение.

Для этого вида интеграции также можно настроить блокировку пользователя после неудачных попыток входа. Для этого укажите тип провайдера в параметре [`passwordPolicy.lockout.applyToConnectors`](/modules/user-authn/configuration.html#parameters-passwordpolicy-lockout-applytoconnectors) модуля `user-authn`.

Для этого выполните следующие шаги:

1. Перейдите в «Applications» → «Add application».
1. Полученные «Application Name» и «Password» укажите в [ресурсе DexProvider](/modules/user-authn/cr.html#dexprovider).
1. При указании групп в ресурсе DexProvider убедитесь, что их названия приведены к нижнему регистру (lowercase). Это необходимо для корректного сопоставления групп между Crowd и Deckhouse Platform.

Пример настройки провайдера для интеграции с Atlassian Crowd:

```yaml
apiVersion: deckhouse.io/v1
kind: DexProvider
metadata:
  name: crowd
spec:
  type: Crowd
  displayName: Crowd
  crowd:
    baseURL: https://crowd.example.com/crowd
    clientID: plainstring
    clientSecret: plainstring
    groups:
    - administrators
    - users
```

Базовая аутентификация в API Kubernetes через провайдер Crowd ([`enableBasicAuth`](/modules/user-authn/cr.html#dexprovider-v1-spec-crowd-enablebasicauth)) выполняется в обход [ограничений идентичностей провайдера](#ограничение-идентичностей-провайдера), поэтому включить её может только SuperAdmin.

### Интеграция с Bitbucket Cloud

Для настройки аутентификации необходимо в меню команды Bitbucket создать нового OAuth пользователя (consumer).

Для этого выполните следующие шаги:

1. Перейдите в «Personal settings» → «Access management» → «OAuth consumers» → «Add consumer» и в качестве «Callback URL» укажите адрес `https://dex.<publicDomainTemplate>/callback`.
1. Разрешите доступ: «Account: Read» → позволяет получать основную информацию о пользователе (например, email, имя пользователя), «Workspace membership → Read»: позволяет получать информацию о членстве пользователя в рабочих пространствах.
1. Полученные `Key` и секрет укажите в [ресурсе DexProvider](/modules/user-authn/cr.html#dexprovider).

Пример настройки провайдера для интеграции с Bitbucket:

```yaml
apiVersion: deckhouse.io/v1
kind: DexProvider
metadata:
  name: bitbucket
spec:
  type: BitbucketCloud
  displayName: Bitbucket
  bitbucketCloud:
    clientID: plainstring
    clientSecret: plainstring
    includeTeamGroups: true
    teams:
    - administrators
    - users
```
