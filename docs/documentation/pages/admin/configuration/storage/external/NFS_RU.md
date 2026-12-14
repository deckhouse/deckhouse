---
title: "Сетевое файловое хранилище NFS"
permalink: ru/admin/configuration/storage/external/nfs.html
lang: ru
---

Deckhouse Platform поддерживает Network File System (NFS) с помощью модуля [`csi-nfs`](/modules/csi-nfs/).
Модуль устанавливает [CSI-драйвер](../../../../glossary.html#csi-driver),
который создаёт PersistentVolume на NFS-сервере, и создаёт StorageClass по объектам [NFSStorageClass](/modules/csi-nfs/cr.html#nfsstorageclass).

Требования, пошаговая настройка, описание параметров ресурсов и решение проблем приведены [в документации модуля `csi-nfs`](/modules/csi-nfs/),
которая является основным источником информации.

## Возможности

При работе с томами NFS доступны следующие возможности:

- Режимы доступа ReadWriteOnce (RWO) и ReadWriteMany (RWX), в том числе RWX в виртуализации Deckhouse Platform.
- Ограничение узлов, на которых монтируются тома класса.
- RPC-with-TLS (режимы `tls` и `mtls`) для подключения к NFS-серверу ([в коммерческих редакциях](../../../../glossary.html#edition) Deckhouse Platform).
- Очистка данных тома перед удалением PersistentVolume (в коммерческих редакциях Deckhouse Platform).
- Снимки томов при включённом модуле [`storage-foundation`](/modules/storage-foundation/).

## Требования

Для подключения NFS-сервера должны выполняться следующие требования:

- Узлы со стандартными ядрами [поддерживаемых дистрибутивов](/products/kubernetes-platform/documentation/v1/reference/supported_versions.html#linux).
- Настроенный и доступный NFS-сервер.
  Некоторым модулям Deckhouse Platform может потребоваться доступ клиентов с правами root (в Linux — опция `no_root_squash`); для виртуальных дисков в виртуализации Deckhouse Platform она обязательна.
- Для RPC-with-TLS: ядра узлов, собранные с опциями `CONFIG_TLS` и `CONFIG_NET_HANDSHAKE`.
  Проверенные операционные системы и ядра перечислены [в FAQ модуля](/modules/csi-nfs/faq.html#на-каких-операционных-системах-и-ядрах-работает-rpc-with-tls).

## Ограничения

Ниже описаны ограничения NFS и приведена ссылка на их полный перечень:

- NFS-сервер и общий каталог NFSStorageClass нельзя изменить для уже созданных PersistentVolume: параметры подключения хранятся в каждом PersistentVolume.
- Один NFS-сервер не может одновременно работать в разных режимах безопасности (`tls`, `mtls` и без TLS).
- Полный список ограничений, включая ограничения inline-томов и снимков, приведён [в документации модуля](/modules/csi-nfs/#ограничения).

## Ресурсы модуля

Класс хранения NFS и параметры RPC-with-TLS задаются отдельно:

- [NFSStorageClass](/modules/csi-nfs/cr.html#nfsstorageclass) описывает класс хранения: NFS-сервер, общий каталог, версию NFS и узлы для томов.
  Модуль создаёт StorageClass с тем же именем.
  Отдельного ресурса подключения у модуля нет: каждый NFSStorageClass содержит собственные сервер и общий каталог.
- Параметры RPC-with-TLS задаются [в настройках модуля](/modules/csi-nfs/configuration.html#parameters-tlsparameters).

{% alert level="warning" %}
Создание StorageClass для CSI-драйвера `nfs.csi.k8s.io` пользователем запрещено. Используйте NFSStorageClass.
{% endalert %}

## Порядок настройки

Выполняйте команды на машине с доступом к API Kubernetes и правами администратора.

Чтобы настроить подключение к NFS и использовать тома, выполните следующие действия:

1. Включите модуль `csi-nfs`:

   ```shell
   d8 k apply -f - <<EOF
   apiVersion: deckhouse.io/v1alpha1
   kind: ModuleConfig
   metadata:
     name: csi-nfs
   spec:
     enabled: true
     version: 1
   EOF
   ```

   Дождитесь, пока модуль перейдёт в состояние `Ready`:

   ```shell
   d8 k get module csi-nfs -w
   ```

1. Создайте NFSStorageClass и дождитесь значения `True` в столбце `READY`.
1. Используйте созданный StorageClass в PersistentVolumeClaim.

Если объект не готов, причину показывают столбец `REASON` и сообщение условия `Ready`.
Причины и действия по их устранению перечислены [в FAQ модуля](/modules/csi-nfs/faq.html#что-означают-условия-и-причины-в-статусе).

Полные примеры ресурсов, в том числе с RPC-with-TLS, приведены [в документации модуля](/modules/csi-nfs/#создание-storageclass) и на странице [«Примеры»](/modules/csi-nfs/examples.html#создание-storageclass-с-поддержкой-rpc-with-tls).
