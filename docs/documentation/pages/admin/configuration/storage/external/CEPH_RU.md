---
title: "Распределённое хранилище Ceph"
permalink: ru/admin/configuration/storage/external/ceph.html
description: "Настройка интеграции с распределённым хранилищем Ceph в Deckhouse Platform. Настройка RBD и CephFS, конфигурация аутентификации и управление высокодоступным хранилищем."
lang: ru
---

Ceph — это масштабируемая распределённая система хранения с высокой доступностью и отказоустойчивостью.
Deckhouse Platform подключается к существующему кластеру Ceph с помощью модуля [`csi-ceph`](/modules/csi-ceph/).
Модуль устанавливает [CSI-драйвер](../../../../glossary.html#csi-driver) и создаёт StorageClass на основе RADOS Block Device (RBD) или CephFS.

Требования, пошаговая настройка, описание параметров ресурсов и решение проблем приведены [в документации модуля `csi-ceph`](/modules/csi-ceph/),
которая является основным источником информации.

## Возможности

Модуль поддерживает следующие типы томов, режимы доступа и операции:

- Тома RBD с режимом доступа ReadWriteOnce (RWO).
- Тома CephFS с режимами доступа ReadWriteOnce (RWO) и ReadWriteMany (RWX).
- Снимки томов при включённом модуле [`storage-foundation`](/modules/storage-foundation/).
- Автоматическая миграция с модуля `ceph-csi`.
  Миграция требует подготовки: выполните её по инструкции [из документации модуля](/modules/csi-ceph/#миграция-с-модуля-ceph-csi).

## Требования

Для подключения кластера Ceph должны выполняться следующие требования:

- Кластер Ceph поддерживаемой версии. Поддерживаемые версии перечислены [в FAQ модуля](/modules/csi-ceph/faq.html#какие-версии-ceph-кластеров-поддерживаются).
- Сетевой доступ с узлов кластера ко **всем** компонентам кластера Ceph (мониторам, OSD, менеджерам,
  а для CephFS — к серверам метаданных),
  а не только к мониторам.
  Необходимые порты перечислены [в документации модуля](/modules/csi-ceph/).
- Пользователь Ceph с правами (`caps`), необходимыми для RBD, CephFS или обоих типов.
  Примеры приведены [в FAQ модуля](/modules/csi-ceph/faq.html#разрешения-caps-для-пользователей-в-ceph).

## Ресурсы модуля

Для описания подключения и классов хранения модуль использует следующие кастомные ресурсы:

- [CephClusterConnection](/modules/csi-ceph/cr.html#cephclusterconnection) описывает подключение к кластеру Ceph: идентификатор кластера, мониторы и пользователя.
- [CephStorageClass](/modules/csi-ceph/cr.html#cephstorageclass) описывает класс хранения: подключение, тип (`RBD` или `CephFS`) и пул или файловую систему.
  Модуль создаёт StorageClass с тем же именем.

{% alert level="warning" %}
Создавайте StorageClass для модуля только через ресурс CephStorageClass.
StorageClass, созданный вручную, может привести к ошибкам.
{% endalert %}

## Порядок настройки

Выполняйте команды на машине с доступом к API Kubernetes и правами администратора.

Чтобы настроить подключение к Ceph и использовать тома, выполните следующие действия:

1. Включите модуль `csi-ceph`:

   ```shell
   d8 k apply -f - <<EOF
   apiVersion: deckhouse.io/v1alpha1
   kind: ModuleConfig
   metadata:
     name: csi-ceph
   spec:
     enabled: true
     version: 1
   EOF
   ```

   Дождитесь, пока модуль перейдёт в состояние `Ready`:

   ```shell
   d8 k get module csi-ceph -w
   ```

1. Создайте CephClusterConnection и дождитесь значения `True` в столбце `READY`.
1. Создайте CephStorageClass и дождитесь значения `True` в столбце `READY`.
1. Используйте созданный StorageClass в PersistentVolumeClaim.

Если объект не готов, причину показывают столбец `REASON` и сообщение условия `Ready`.
Причины и действия по их устранению перечислены [в FAQ модуля](/modules/csi-ceph/faq.html#что-означают-условия-и-причины-в-статусе).

Полные примеры ресурсов приведены [в документации модуля](/modules/csi-ceph/#подключение-к-ceph-кластеру) и на странице [«Примеры»](/modules/csi-ceph/examples.html).
