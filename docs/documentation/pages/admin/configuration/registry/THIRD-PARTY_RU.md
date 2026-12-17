---
title: Переключение Managed Kubernetes-кластера на использование стороннего хранилища образов контейнеров
permalink: ru/admin/configuration/registry/third-party.html
description: "Переключение Deckhouse Platform на использование стороннего хранилища образов контейнеров. Настройка внешних хранилищ образов и миграция с официального хранилища образов."
lang: ru
---

{% alert level="warning" %}
Информация на этой странице относится только к Managed Kubernetes-кластерам. В таких кластерах управление хранилищем образов через модуль `registry` недоступно.

Для [кластеров, полностью управляемых Deckhouse Platform](../../../glossary.html#dp-managed-cluster) (Deckhouse Platform), настройка хранилища образов выполняется с помощью модуля [`registry`](/modules/registry/) (или, для кластеров, ещё работающих на его предыдущей реализации, — в секции [`registry`](/modules/deckhouse/configuration.html#parameters-registry) конфигурации модуля `deckhouse`). Примеры настроек и описания реализаций приведены в разделе [«Управление хранилищем образов в кластерах, полностью управляемых Deckhouse Platform»](managing-interaction.html).

Эта страница актуальна для кластеров, в которых в качестве основного container runtime используется containerd v1 или containerd v2. При этом для Deckhouse Platform актуальной версией является containerd v2. Если вам нужно мигрировать на containerd v2, воспользуйтесь разделом [«Миграция container runtime на containerd v2»](../platform-scaling/node/migrating.html) для проверки возможности и выполнения миграции.
{% endalert %}

{% alert level="warning" %}
Использование хранилищ образов контейнеров, отличных от `registry.deckhouse.io` и `registry.deckhouse.ru`, доступно только в коммерческих [редакциях](../../../glossary.html#edition) Deckhouse Platform.
{% endalert %}

{% alert level="info" %}
Способы добавления конфигурации для хранилища образов описаны в разделе [«Добавление конфигурации для дополнительного registry»](../platform-scaling/node/node-customization.html#добавление-конфигурации-для-дополнительного-registry).
{% endalert %}

Для переключения кластера на использование стороннего хранилища образов контейнеров выполните следующие действия:

1. Выполните команду `deckhouse-controller helper change-registry` из пода Deckhouse Platform с параметрами нового хранилища образов.
   Пример запуска:

   ```shell
   d8 k -n d8-system exec -ti svc/deckhouse-leader -c deckhouse -- deckhouse-controller helper change-registry --user MY-USER --password MY-PASSWORD registry.example.com/deckhouse/ee
   ```

1. Если хранилище образов контейнеров использует самоподписанные сертификаты, положите корневой сертификат соответствующего CA (центра сертификатов) в файл `/tmp/ca.crt` в поде Deckhouse Platform и добавьте к вызову опцию `--ca-file /tmp/ca.crt` или вставьте содержимое сертификата CA в переменную, как в примере ниже:

   ```shell
   CA_CONTENT=$(cat <<EOF
   -----BEGIN CERTIFICATE-----
   CERTIFICATE
   -----END CERTIFICATE-----
   -----BEGIN CERTIFICATE-----
   CERTIFICATE
   -----END CERTIFICATE-----
   EOF
   )
   d8 k -n d8-system exec svc/deckhouse-leader -c deckhouse -- bash -c "echo '$CA_CONTENT' > /tmp/ca.crt && deckhouse-controller helper change-registry --ca-file /tmp/ca.crt --user MY-USER --password MY-PASSWORD registry.example.com/deckhouse/ee"
   ```

   Просмотреть список доступных ключей команды `deckhouse-controller helper change-registry` можно, выполнив следующую команду:

   ```shell
   d8 k -n d8-system exec -ti svc/deckhouse-leader -c deckhouse -- deckhouse-controller helper change-registry --help
   ```

   Пример вывода:

   ```console
   usage: deckhouse-controller helper change-registry [<flags>] <new-registry>

   Change registry for deckhouse images.

   Flags:
     --help               Show context-sensitive help (also try --help-long and --help-man).
     --user=USER          User with pull access to registry.
     --password=PASSWORD  Password/token for registry user.
     --ca-file=CA-FILE    Path to registry CA.
     --scheme=SCHEME      Used scheme while connecting to registry, http or https.
     --dry-run            Don't change deckhouse resources, only print them.
     --new-deckhouse-tag=NEW-DECKHOUSE-TAG
                         New tag that will be used for deckhouse deployment image (by default
                         current tag from deckhouse deployment will be used).

   Args:
     <new-registry>  Registry that will be used for deckhouse images (example:
                     registry.deckhouse.io/deckhouse/ce). By default, https will be used, if you need
                     http - provide '--scheme' flag with http value
   ```

1. Дождитесь перехода пода `registry` в статус `Ready`. Если под находится в статусе `ImagePullBackoff`, перезапустите его.
1. Дождитесь применения новых настроек на [master-узле](../../../glossary.html#master-node).

   Проверьте журнал системного сервиса [bashible](../../../glossary.html#bashible) на master-узле, например, с помощью следующей команды:

   ```shell
   journalctl -u bashible -n 20
   ```

   В журнале должно появится сообщение `Configuration is in sync, nothing to do`.

   Пример вывода при просмотре журнала сервиса bashible:

   ```console
   Aug 13 05:03:08 kube-master-0 systemd[1]: Started Bashible service.
   Aug 13 05:03:10 kube-master-0 bash[1847265]: Configuration is in sync, nothing to do.   <--
   Aug 13 05:03:10 kube-master-0 systemd[1]: bashible.service: Deactivated successfully.
   Aug 13 05:03:10 kube-master-0 systemd[1]: bashible.service: Consumed 1.075s CPU time.
   ```

1. Если необходимо отключить автоматическое обновление Deckhouse Platform до новых версий через стороннее хранилище образов, удалите параметр `releaseChannel` из конфигурации модуля `deckhouse`.
   После этого автоматическое обновление платформы будет отключено, и управлять версией Deckhouse Platform потребуется вручную.

1. Проверьте, не осталось ли в кластере подов с оригинальным адресом хранилища образов контейнеров:

   ```shell
   d8 k get pods -A -o json | jq -r '.items[] | select(.spec.containers[]
     | select(.image | startswith("registry.deckhouse"))) | .metadata.namespace + "\t" + .metadata.name' | sort | uniq
   ```

{% alert level="warning" %}
Если в процессе переключения образ какого-либо модуля не загрузился заново и модуль не переустановился, для устранения проблемы воспользуйтесь [инструкцией](../../../faq.html#что-делать-если-образ-модуля-не-скачался-и-модуль-не-переустанов).
{% endalert %}
