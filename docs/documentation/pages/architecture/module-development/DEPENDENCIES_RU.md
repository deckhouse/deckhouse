---
title: "Зависимости модуля Deckhouse Platform"
permalink: ru/architecture/module-development/dependencies/
lang: ru
description: Виды зависимостей модуля в Deckhouse Platform — от версии Deckhouse Platform, версии Kubernetes и других модулей с обязательными и необязательными режимами.
---

В этом разделе описаны зависимости, которые могут быть установлены для модуля.

Зависимости — это набор условий (требований), которые должны выполняться, чтобы Deckhouse Platform мог запустить модуль.

Deckhouse Platform поддерживает следующие зависимости для модуля:

- [зависимость от версии Deckhouse Platform](#зависимость-от-версии-deckhouse-kubernetes-platform);
- [зависимость от версии Kubernetes](#зависимость-от-версии-kubernetes);
- [зависимость от версии других модулей](#зависимость-от-версии-других-модулей).

## Зависимость от версии Deckhouse Platform

Эта зависимость определяет минимальную или максимальную версию Deckhouse Platform, с которой совместим модуль.

Пример настройки [зависимости модуля](../../../glossary.html#module-dependencies) от версии Deckhouse Platform 1.61 и выше в файле `module.yaml`:

```yaml
name: test
weight: 901
requirements:
    deckhouse: ">= 1.61"
```

{% alert level="info" %}
Для тестирования можно задать переменную окружения `TEST_EXTENDER_DECKHOUSE_VERSION`, чтобы симулировать желаемую версию Deckhouse Platform.
{% endalert %}

Зависимость проверяется в следующих случаях:

1. **При установке или обновлении модуля.**
   Если версия Deckhouse Platform не соответствует требованиям, указанным в зависимостях модуля релиза, его установка или обновление не будут выполнены.

   Пример ресурса ModuleRelease, когда версия Deckhouse Platform не соответствует требованиям модуля:

   ```console
   root@dev-master-0:~# d8 k get mr
   ```

   Выводимая информация:

   ```text
   NAME                     PHASE        UPDATE POLICY   TRANSITIONTIME   MESSAGE
   test-v0.8.3              Pending      test-alpha      2m30s            requirements are not satisfied: current deckhouse version is not suitable: 1.0.0 is less than or equal to v1.64.0 
   ```

1. **При обновлении Deckhouse Platform.**
   Проверяется, соответствует ли новая версия Deckhouse Platform зависимостям установленных и активных модулей. Если хотя бы один модуль несовместим с новой версией, обновление Deckhouse Platform не выполнится.

   Пример ресурса DeckhouseRelease, когда версия Deckhouse Platform не соответствует требованиям модуля:

   ```console
   root@dev-master-0:~# d8 k get deckhousereleases.deckhouse.io
   ```

   Выводимая информация:

   ```text
   NAME                     PHASE         TRANSITIONTIME   MESSAGE
   v1.73.3                  Skipped       74m
   v1.73.4                  Pending       2m13s            requirements of test are not satisfied: v1.73.4 deckhouse version is not suitable: v1.73.4 is greater than or equal to v1.73.4
   ```

1. **При первичном анализе модулей.**
   Проверяются текущая версия Deckhouse Platform и зависимости уже установленных модулей. Если обнаружено несоответствие, модуль будет отключён.

## Зависимость от версии Kubernetes

Эта зависимость определяет минимальную или максимальную версию Kubernetes, с которой совместим модуль.

Пример настройки зависимости от Kubernetes 1.28 и выше в файле `module.yaml`:

```yaml
name: test
weight: 901
requirements:
    kubernetes: ">= 1.28"
```

{% alert level="info" %}
Для тестирования можно задать переменную окружения `TEST_EXTENDER_KUBERNETES_VERSION`, чтобы симулировать желаемую версию Kubernetes.
{% endalert %}

Зависимость проверяется в следующих случаях:

1. **При установке или обновлении модуля.**
   Если версия Kubernetes не соответствует требованиям, указанным в [зависимостях модуля](../../../glossary.html#module-dependencies) релиза, установка или обновление не будут выполнены.

   Пример ресурса ModuleRelease, когда версия Kubernetes не соответствует требованиям модуля:

   ```console
   root@dev-master-0:~# d8 k get modulereleases.deckhouse.io
   ```

   Выводимая информация:

   ```text
   NAME                          PHASE        UPDATE POLICY   TRANSITIONTIME   MESSAGE
   test-v0.8.2                   Pending      test-alpha      24m              requirements are not satisfied: current kubernetes version is not suitable: 1.29.6 is less than or equal to 1.29
   virtualization-v.0.0.0-dev4   Deployed      deckhouse      142d
   ```

1. **При обновлении версии Kubernetes.**
   Проверяются зависимости активных модулей, и если хотя бы один модуль несовместим с новой версией Kubernetes, изменение версии не будет принято.

   Пример вывода при несовместимости модуля с новой версией Kubernetes:

   ```console
   root@dev-master-0:~# d8 system edit cluster-configuration
   ```

   Выводимая информация:

   ```text
   Save cluster-configuration back to the Kubernetes cluster
   Update cluster-configuration secret
   Attempt 1 of 5 |
           Update cluster-configuration secret failed, next attempt will be in 5s"
           Error: admission webhook "kubernetes-version.deckhouse-webhook.deckhouse.io" denied the request: requirements of test are not satisfied: 1.27 kubernetes version is not suitable: 1.27.0 is less than or equal to 1.28
   ```

1. **При первичном анализе модулей.**
   Если версия Kubernetes не соответствует зависимостям уже установленных модулей, Deckhouse Platform отключит такие модули.

1. **При обновлении Deckhouse Platform.**
   Проверяется значение версии Kubernetes, установленной по умолчанию для Deckhouse Platform, если оно несовместимо с активными модулями, обновление Deckhouse Platform не будет выполнено.

   Пример ресурса DeckhouseRelease, когда версия Kubernetes не соответствует требованиям модуля:

   ```console
   root@dev-master-0:~# d8 k get deckhousereleases.deckhouse.io
   ```

   Выводимая информация:

   ```text
   NAME                     PHASE         TRANSITIONTIME   MESSAGE
   v1.73.3                  Pending       7s              requirements of test are not satisfied: 1.27 kubernetes version is not suitable: 1.27.0 is less than or equal to 1.28            
   ```

## Зависимость от версии других модулей

Зависимости от версии других модулей описывают условия включения, обновления и выключения модуля.
Модуль в Deckhouse Platform может иметь обязательные и [условные зависимости](../../../glossary.html#module-conditional-dependency) от версий других модулей.

### Обязательные зависимости

Обязательная зависимость определяет список **включенных** модулей и их версии, которые необходимы для работы модуля.

{% alert level="info" %}
Версия [встроенного модуля](../../../glossary.html#built-in-module) Deckhouse Platform считается равной версии Deckhouse Platform.
{% endalert %}

Если необходимо указать, чтобы какой-то модуль был просто включен, не важно какой версии, то можно использовать следующий синтаксис (на примере модуля `user-authn`):

```yaml
requirements:
  modules:
    user-authn: ">= 0.0.0"
```

Пример настройки зависимости от трех модулей:

```yaml
name: hello-world
requirements:
  modules:
    ingress-nginx: '> 1.67.0'
    node-local-dns: '>= 0.0.0'
    operator-trivy: '> v1.64.0'
```

### Условные зависимости

{% alert level="danger" %}
Условные зависимости для модулей доступны для Deckhouse Platform, начиная с версии 1.73.
Если вы планируете использовать их для какого-то модуля, [задайте для него зависимость от версии Deckhouse Platform](#зависимость-от-версии-deckhouse-kubernetes-platform) 1.73 и выше.
{% endalert %}

Условная зависимость используется, когда модуль работает самостоятельно, но может использоваться совместно с другим модулем, **если он включён**.

{% alert level="info" %}
Условные зависимости могут влиять на возможность включения, выключения и обновления обоих модулей: зависимого и того, от которого он зависит.
{% endalert %}

Чтобы указать, что зависимость является условной, добавьте `!optional` к строке ограничения версии модуля, от которого может зависеть целевой модуль:

```yaml
name: prometheus
requirements:
  modules:
    test: ">v0.22.1 !optional"
```

> Ниже рассмотрены ограничения при использовании условных [зависимостей модуля](../../../glossary.html#module-dependencies) и примеры настроек, где:
>
> - `prometheus` — целевой модуль, для которого задается условная зависимость;
> - `test` — модуль, совместно с которым может использоваться целевой.

#### Ограничения по включению и выключению prometheus при наличии условной зависимости от test

При наличии условной зависимости от версии другого модуля целевой имеет следующие ограничения по включению и выключению:

1. Если в кластере не включен `test`, `prometheus` может быть включен.

   **Пример:** `test` выключен + для `prometheus` задана условная зависимость `test: ">v0.22.1 !optional"` → `prometheus` будет включен, требование пропускается.

1. Если в кластере уже включен `test`, включение `prometheus` с `requirements` возможно только, если в `requirements` указаны требования, которым соответствует текущая версия `test`.

   **Пример:** в кластере включен `test` версии `v0.21.1` + для `prometheus` задана условная зависимость `test: ">v0.22.1 !optional"` → установка/включение `prometheus` завершится ошибкой о несоответствии зависимости (текущая версия `test` не соответствует `requirements`).

1. Если `test` будет выключен в кластере, `prometheus` останется включенным.

   **Пример:** в кластере включен `test` + для `prometheus` задана условная зависимость `test: ">v0.22.1 !optional"` → выключение `test` пройдет успешно, `prometheus` выключен не будет.

#### Ограничения по обновлению prometheus при наличии условной зависимости от test

При наличии условной зависимости от версии другого модуля целевой модуль имеет следующие ограничения по обновлению:

1. `prometheus` может быть обновлен, даже если в кластере нет модуля `test`.

   **Пример:** `test` выключен + для `prometheus` задана условная зависимость `test: ">v0.22.1 !optional"` → `prometheus` будет обновлен.

1. Обновление для `prometheus` будет заблокировано, пока в кластере не обновится `test` указанной в `requirements` версии.

   **Пример:** `test` включен + для `prometheus` задана условная зависимость `test: ">v0.22.1 !optional"` → `prometheus` не будет обновлен, пока не обновится `test`.

#### Ограничения по включению test, версия которого указана в зависимостях prometheus

Если модуль `prometheus` включен, невозможно включить `test`, версия которого не соответствует выражению, указанному в `requirements` для `prometheus`.

**Пример:** `prometheus` включен + для `prometheus` задана условная зависимость `test: ">v0.22.1 !optional"` → попытка включения `test v0.21.1` завершится ошибкой о несоответствии зависимости (версия `test v0.21.1` не соответствует условию в `requirements` для `prometheus`).

#### Ограничения по обновлению test, версия которого указана в зависимостях prometheus

Если `prometheus` и `test` включены в кластере, обновление `test` возможно только на версию которая соответствует требованиям, указанным в `requirements` для `prometheus`.

**Пример:** Модули `prometheus` и `test` включены в кластере + для `prometheus` задана условная зависимость `test: "=v0.22.1 !optional"` + попытка обновления `test` до версии `0.23.1` → `test` не будет обновлен, т.к. требуемая версия не соответствует `requirements` для `prometheus`.

{% alert level="warning" %}

- Включение и отключение модулей может занимать больше времени из‑за дополнительных проверок экстендера.
- Известное ограничение: во время обработки модулей список включённых модулей может кратковременно быть пустым. В редких случаях это позволяет ошибочно пройти проверку условной зависимости. Если столкнулись, повторите операцию.
{% endalert %}
