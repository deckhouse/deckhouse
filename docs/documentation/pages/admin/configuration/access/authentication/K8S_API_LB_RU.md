---
title: "Доступ к Kubernetes API через балансировщик трафика"
permalink: ru/admin/configuration/access/authentication/k8s-api-lb.html
description: "Настройка аутентифицированного доступа к Kubernetes API через балансировщик трафика в Deckhouse Platform. Безопасный доступ kubectl через Ingress-контроллер с аутентификацией."
lang: ru
---

С Deckhouse Platform можно использовать аутентификацию при доступе к Kubernetes API. В этом случае пользователь в [веб-интерфейсе Deckhouse](../../../../glossary.html#web-ui) может сгенерировать конфигурацию для `kubectl` для безопасного доступа к Kubernetes API через балансировщик трафика ([Ingress-контроллер](../../../../glossary.html#ingress-controller)).

Перед настройкой включите модули [`user-authn`](/modules/user-authn/) и [`ingress-nginx`](/modules/ingress-nginx/), настройте Ingress-контроллер и задайте [шаблон служебных доменов](../../../../reference/api/global.html#parameters-modules-publicdomaintemplate).

Чтобы настроить доступ, выполните следующие шаги:

1. Включите публикацию API Kubernetes. Для этого установите параметр [`apiserver.publishAPI.ingress.enabled`](/modules/control-plane-manager/configuration.html#parameters-apiserver-publishapi-ingress-enabled) модуля `control-plane-manager` в `true`.

   Пример конфигурации модуля:

   ```yaml
   apiVersion: deckhouse.io/v1alpha1
   kind: ModuleConfig
   metadata:
     name: control-plane-manager
   spec:
     enabled: true
     version: 3
     settings:
       apiserver:
         publishAPI:
           ingress:
             enabled: true
   ```

1. Откройте [веб-интерфейс Deckhouse](../../../../user/web/ui.html). Модуль `user-authn` добавляет опубликованный адрес API в список подключений для генерации kubeconfig, если параметр [`apiserver.publishAPI.ingress.addKubeconfigGeneratorEntry`](/modules/control-plane-manager/configuration.html#parameters-apiserver-publishapi-ingress-addkubeconfiggeneratorentry) модуля `control-plane-manager` установлен в `true`. По умолчанию этот параметр включён.

1. Сгенерируйте конфигурацию `kubectl`. В веб-интерфейсе пользователь получит набор команд для настройки `kubectl`. Эти команды можно скопировать и вставить в консоль. Аутентификация будет производиться по OIDC-токену, выданному Dex. При поддержке провайдером функции продления сессии конфигурация будет включать `refresh token`, что позволит продлевать доступ без повторной аутентификации.

1. Добавьте дополнительные способы доступа к API-серверу. В [конфигурации модуля `user-authn`](/modules/user-authn/configuration.html#parameters-kubeconfiggenerator) можно задать несколько точек доступа (kube-apiserver) с описанием и CA-сертификатами для каждой. Это может понадобиться, если кластер доступен через разные сети — например, VPN или публичный IP:

   ```yaml
   settings:
     kubeconfigGenerator:
     - id: direct
       masterURI: https://159.89.5.247:6443
       description: "Direct access to kubernetes API"
     - id: second
       masterURI: https://5.6.7.8:6443
       description: "Second access to kubernetes API"
   ```

## Как работает защита доступа к Kubernetes API

В Deckhouse Platform вы можете безопасно опубликовать Kubernetes API наружу с помощью Ingress-контроллера или Gateway API, сохранив контроль над доступом (подробнее о способах публикации Kubernetes API — [в документации модуля `control-plane-manager`](/modules/control-plane-manager/#публикация-api-kubernetes)). Публикация API настраивается через [модуль `control-plane-manager`](/modules/control-plane-manager/), а аутентификация — через [модуль `user-authn`](/modules/user-authn/). Вы можете настроить:

- список доверенных сетевых адресов и подсетей, которым разрешён доступ;
- Ingress-контроллер, через который будет осуществляться доступ.

Для настройки:

1. Включите публикацию API, как в примере выше.
1. Настройте ограничения доступа. В [конфигурации модуля `control-plane-manager`](/modules/control-plane-manager/configuration.html#parameters-apiserver-publishapi-ingress) можно указать:
   - список сетевых адресов, которым разрешён доступ ([`apiserver.publishAPI.ingress.whitelistSourceRanges`](/modules/control-plane-manager/configuration.html#parameters-apiserver-publishapi-ingress-whitelistsourceranges));
   - выбор Ingress-контроллера, через который будет работать публикация ([`apiserver.publishAPI.ingress.ingressClass`](/modules/control-plane-manager/configuration.html#parameters-apiserver-publishapi-ingress-ingressclass)).
1. Используйте [веб-интерфейс Deckhouse](../../../../user/web/ui.html). Пользователи смогут получить безопасный доступ к API через сгенерированный в нём kubeconfig. Этот kubeconfig будет содержать OIDC-токен и настройки подключения через Ingress.

Сертификаты для опубликованного API настраиваются параметром [`apiserver.publishAPI.ingress.https`](/modules/control-plane-manager/configuration.html#parameters-apiserver-publishapi-ingress-https) модуля `control-plane-manager`. По умолчанию используется режим `SelfSigned`.

JWT-аутентификатор для Dex не зависит от публикации API. Он включается вместе с модулем [`user-authn`](/modules/user-authn/): Deckhouse Platform с помощью модуля [`control-plane-manager`](/modules/control-plane-manager/) передаёт kube-apiserver конфигурацию AuthenticationConfiguration с JWT-аутентификатором для Dex.

## Доступ с использованием базовой аутентификации (LDAP)

Помимо OIDC можно настроить прямой доступ к Kubernetes API с использованием базовой аутентификации (Basic Authentication, по логину и паролю). В этом случае проверка учетных данных осуществляется через LDAP-совместимую службу каталогов.

Для настройки:

1. Включите публикацию API (параметр [`apiserver.publishAPI.ingress.enabled`](/modules/control-plane-manager/configuration.html#parameters-apiserver-publishapi-ingress-enabled) модуля `control-plane-manager`).
1. Настройте провайдер LDAP в модуле `user-authn` и включите в нём опцию [`enableBasicAuth: true`](/modules/user-authn/cr.html#dexprovider-v1-spec-ldap-enablebasicauth).

{% alert level="warning" %}
В кластере может быть только один провайдер с включенным параметром [`enableBasicAuth`](/modules/user-authn/cr.html#dexprovider-v1-spec-ldap-enablebasicauth).
{% endalert %}

Базовая аутентификация доступна также для провайдеров Crowd и OIDC. Для её включения используйте параметр [`crowd.enableBasicAuth`](/modules/user-authn/cr.html#dexprovider-v1-spec-crowd-enablebasicauth) или [`oidc.enableBasicAuth`](/modules/user-authn/cr.html#dexprovider-v1-spec-oidc-enablebasicauth). Через LDAP-провайдер базовая аутентификация выполняется через Dex и сохраняет [ограничения идентичностей провайдера](external-authentication-providers.html#ограничение-идентичностей-провайдера). Через провайдер Crowd или OIDC она выполняется в обход этих ограничений, поэтому включить её может только SuperAdmin.

После этого пользователи могут настроить свой `kubeconfig`, указав логин и пароль LDAP:

```yaml
apiVersion: v1
kind: Config
clusters:
- name: my-cluster
  cluster:
    server: https://api.example.com
    # Путь к CA сертификату или insecure-skip-tls-verify: true
    certificate-authority: /path/to/ca.crt
users:
- name: ldap-user
  user:
    username: janedoe@example.com
    password: userpassword
contexts:
- name: default
  context:
    cluster: my-cluster
    user: ldap-user
current-context: default
```

## SSO по Kerberos (SPNEGO) для LDAP

Dex поддерживает аутентификацию без отображения формы ввода логина/пароля, которая реализуется с помощью механизма Kerberos (SPNEGO) для LDAP-коннектора. Механизм работает по следующему принципу:

1. Браузер, доверяющий хосту Dex, отправляет `Authorization: Negotiate …`.
1. Dex валидирует Kerberos‑билет по keytab и пропускает форму ввода логина/пароля.
1. Dex сопоставляет principal с LDAP-именем, получает группы и завершает OIDC‑поток.

{% alert level="info" %}
Для настройки SSO по Kerberos (SPNEGO) в LDAP должна быть учетная запись с правами только на чтение (service account). Подробнее о настройке — в разделе [«Интеграция по LDAP»](external-authentication-providers.html#интеграция-по-ldap).
{% endalert %}

Включение SSO по Kerberos (SPNEGO) для LDAP:

1. В инфраструктуре клиента должен быть задан SPN `HTTP/<DEX_FQDN>` для сервисного аккаунта и сгенерирован keytab.
1. В кластере создайте секрет в неймспейсе `d8-user-authn` с ключом `krb5.keytab`.
1. В ресурсе DexProvider (тип LDAP) включите блок `spec.ldap.kerberos` и настройте в нём параметры:
   - `enabled: true`;
   - `keytabSecretName: <имя секрета>`;
   - опционально: `expectedRealm`, `usernameFromPrincipal`, `fallbackToPassword`.

Dex автоматически смонтирует keytab и начнёт принимать SPNEGO. `krb5.conf` на сервере не обязателен — билеты проверяются по keytab.

Principal после сопоставления с именем пользователя сравнивается со всеми атрибутами из `userSearch.usernames` либо с `userSearch.username`, если задан он.
При `usernameFromPrincipal: UserPrincipalName` сравнивается значение `user@REALM`, при `Localpart` или `SAMAccountName` — часть до `@`.
Перечисляйте только атрибуты с уникальными в каталоге значениями, согласованные с `usernameFromPrincipal`.
Если значению соответствует несколько записей, SSO завершается ошибкой `multiple results`.
Если значение совпадает только с чужой записью, вход выполняется от имени этого пользователя: пароль при Kerberos-аутентификации не проверяется.
Сценарий настройки нескольких атрибутов описан в разделе [«Вход по нескольким атрибутам LDAP»](external-authentication-providers.html#вход-по-нескольким-атрибутам-ldap).

Пример настройки SSO по Kerberos (SPNEGO) для LDAP (расширение спецификации LDAP-провайдера):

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
    bindDN: cn=dex-readonly,cn=users,dc=example,dc=com
    bindPW: <PASSWORD>
    userSearch:
      baseDN: cn=Users,dc=example,dc=com
      username: sAMAccountName
      idAttr: uid
      emailAttr: mail
      nameAttr: cn
    groupSearch:
      baseDN: cn=Users,dc=example,dc=com
      nameAttr: cn
      userMatchers:
      - userAttr: uid
        groupAttr: memberUid
    kerberos:
      enabled: true
      keytabSecretName: dex-kerberos-keytab   # Секрет в неймспейсе `d8-user-authn` с ключом 'krb5.keytab'.
      expectedRealm: EXAMPLE.COM              # Опционально, проверка realm (без учёта регистра).
      usernameFromPrincipal: SAMAccountName   # Localpart|SAMAccountName|UserPrincipalName.
      fallbackToPassword: false               # По умолчанию false; если true — при отсутствии/ошибке заголовка `Authorization: Negotiate` будет показана форма ввода логина/пароля.
```

Примечания:

- Секрет `dex-kerberos-keytab` должен находиться в неймспейсе `d8-user-authn` и содержать ключ `krb5.keytab`.
- Один под Dex может обслуживать несколько LDAP+Kerberos провайдеров. У каждого — свой keytab; `krb5.conf` не требуется (Dex проверяет билеты офлайн по keytab).
- В DexProvider с `enabled: true` в `spec.ldap.kerberos` должен быть указан `keytabSecretName`, иначе объект не сохранится. Чтобы выключить Kerberos и оставить его настройки, укажите `enabled: false`.
