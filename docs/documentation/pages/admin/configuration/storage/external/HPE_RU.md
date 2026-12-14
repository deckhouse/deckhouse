---
title: "Хранилище данных HPE"
permalink: ru/admin/configuration/storage/external/hpe.html
lang: ru
---

Deckhouse Platform поддерживает системы хранения данных (СХД) HPE с помощью модуля [`csi-hpe`](/modules/csi-hpe/).
Модуль устанавливает [CSI-драйвер](../../../../glossary.html#csi-driver) для HPE SAN и создаёт StorageClass по объектам [HPEStorageClass](/modules/csi-hpe/cr.html#hpestorageclass).

Требования, пошаговая настройка, описание параметров ресурсов и решение проблем приведены [в документации модуля `csi-hpe`](/modules/csi-hpe/),
которая является основным источником информации.

## Возможности

Модуль поддерживает следующие семейства СХД HPE, протоколы доступа и операции с томами:

- Поддерживаемые семейства СХД (выбираются в подключении):

  - HPE 3PAR, Primera, Alletra 9000 и Alletra MP B10000;
  - HPE Nimble и HPE Alletra 5000/6000.

  Для использования других СХД HPE свяжитесь [с технической поддержкой Deckhouse](/tech-support/).
- Протоколы доступа iSCSI и Fibre Channel.
- Режим доступа ReadWriteOnce (RWO); ReadWriteMany (RWX) доступен только в виртуализации Deckhouse Platform.
- Снимки томов при включённом модуле [`storage-foundation`](/modules/storage-foundation/).

## Требования

Для подключения требуется развёрнутая и настроенная СХД HPE, а также уникальный IQN в `/etc/iscsi/initiatorname.iscsi` на каждом узле кластера.

## Ресурсы модуля

Для описания подключения и классов хранения модуль использует следующие кастомные ресурсы:

- [HPEStorageConnection](/modules/csi-hpe/cr.html#hpestorageconnection) описывает подключение к СХД: семейство СХД, адрес API и учётные данные.
- [HPEStorageClass](/modules/csi-hpe/cr.html#hpestorageclass) описывает класс хранения: подключение, пул, протокол доступа и файловую систему.
  Модуль создаёт StorageClass с тем же именем.

{% alert level="warning" %}
Создание StorageClass для CSI-драйвера `csi.hpe.com` пользователем запрещено. Используйте HPEStorageClass.
{% endalert %}

## Порядок настройки

Выполняйте команды на машине с доступом к API Kubernetes и правами администратора.

Чтобы настроить подключение к HPE и использовать тома, выполните следующие действия:

1. Включите модуль `csi-hpe`:

   ```shell
   d8 k apply -f - <<EOF
   apiVersion: deckhouse.io/v1alpha1
   kind: ModuleConfig
   metadata:
     name: csi-hpe
   spec:
     enabled: true
     version: 1
   EOF
   ```

   Дождитесь, пока модуль перейдёт в состояние `Ready`:

   ```shell
   d8 k get module csi-hpe -w
   ```

1. Создайте HPEStorageConnection и дождитесь значения `True` в столбце `READY`.
1. Создайте HPEStorageClass и дождитесь значения `True` в столбце `READY`.
1. Используйте созданный StorageClass в PersistentVolumeClaim.

Если объект не готов, причину показывают столбец `REASON` и сообщение условия `Ready`.
Причины и действия по их устранению перечислены [в FAQ модуля](/modules/csi-hpe/faq.html#что-означают-условия-и-причины-в-статусе).

Полные примеры ресурсов приведены [в документации модуля](/modules/csi-hpe/#создание-storageclass).
