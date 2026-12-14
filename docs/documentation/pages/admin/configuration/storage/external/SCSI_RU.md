---
title: "Хранилище данных на основе протокола SCSI"
permalink: ru/admin/configuration/storage/external/scsi.html
lang: ru
---

Deckhouse Platform поддерживает системы хранения данных (СХД), подключённые через iSCSI или Fibre Channel, с помощью модуля [`csi-scsi-generic`](/modules/csi-scsi-generic/).
Модуль устанавливает [CSI-драйвер](../../../../glossary.html#csi-driver),
который создаёт тома из заранее подготовленных на СХД LUN, и создаёт StorageClass по объектам [SCSIStorageClass](/modules/csi-scsi-generic/cr.html#scsistorageclass).

Требования, пошаговая настройка, описание параметров ресурсов и решение проблем приведены [в документации модуля `csi-scsi-generic`](/modules/csi-scsi-generic/),
которая является основным источником информации.

## Возможности

Для заранее подготовленных LUN доступны следующие возможности:

- Обнаружение LUN через iSCSI или Fibre Channel.
- Создание PersistentVolume из заранее подготовленных LUN и очистка данных на LUN при удалении его PersistentVolume.
- Подключение LUN к узлам, создание multipath-устройств и их монтирование в поды, отключение LUN от узлов.
- Использование томов в режиме доступа ReadWriteOnce (RWO);
  ReadWriteMany (RWX) доступен только в виртуализации Deckhouse Platform.

## Ограничения

Модуль не управляет СХД, поэтому не поддерживает:

- создание LUN на СХД;
- изменение размера LUN;
- создание снимков.

{% alert level="danger" %}
Все LUN таргета, объявленного в SCSITarget, принадлежат модулю, включая LUN, привязанные к таргету позже.
Модуль выдаёт любой из них как том и очищает его при удалении тома.
Не используйте LUN такого таргета ни для чего другого.
{% endalert %}

## Требования

Для подключения хранилища по iSCSI или Fibre Channel должны выполняться следующие требования:

- Развёрнутая и настроенная СХД, предоставляющая доступ к LUN через iSCSI или Fibre Channel, с заранее подготовленными на ней LUN.
- Для iSCSI: уникальный IQN в `/etc/iscsi/initiatorname.iscsi` на каждом узле кластера.
- Для Fibre Channel: FC HBA на узлах кластера, настроенные в SAN зонирование и маскирование LUN.

Полный список требований приведён [в документации модуля](/modules/csi-scsi-generic/#требования).

## Ресурсы модуля

Для описания подключения, обнаруженных LUN и классов хранения используются следующие кастомные ресурсы:

- [SCSITarget](/modules/csi-scsi-generic/cr.html#scsitarget) описывает подключение к одному SCSI-таргету через iSCSI или Fibre Channel и лейблы для обнаруженных на нём устройств.
  Несколько SCSITarget для одной СХД обеспечивают multipath.
- [SCSIDevice](/modules/csi-scsi-generic/cr.html#scsidevice) представляет обнаруженный LUN.
  Эти объекты модуль создаёт сам.
- [SCSIStorageClass](/modules/csi-scsi-generic/cr.html#scsistorageclass) описывает класс хранения: селектор лейблов устройств и способ очистки томов.
  Модуль создаёт StorageClass с тем же именем.

## Порядок настройки

Выполняйте команды на машине с доступом к API Kubernetes и правами администратора.

Для подключения хранилища по iSCSI или Fibre Channel к кластеру Kubernetes выполните следующие действия:

1. Включите модуль `csi-scsi-generic`:

   ```shell
   d8 k apply -f - <<EOF
   apiVersion: deckhouse.io/v1alpha1
   kind: ModuleConfig
   metadata:
     name: csi-scsi-generic
   spec:
     enabled: true
     version: 1
   EOF
   ```

   Дождитесь, пока модуль перейдёт в состояние `Ready`:

   ```shell
   d8 k get module csi-scsi-generic -w
   ```

1. Создайте объекты SCSITarget и дождитесь значения `True` в столбце `READY`.
   Модуль обнаружит LUN и создаст для них объекты SCSIDevice.
1. Создайте SCSIStorageClass и дождитесь значения `True` в столбце `READY`.
1. Используйте созданный StorageClass в PersistentVolumeClaim.

Если объект не готов, причину показывают столбец `REASON` и сообщение условия `Ready`.
Причины и действия по их устранению перечислены [в FAQ модуля](/modules/csi-scsi-generic/faq.html#что-означают-условия-и-причины-в-статусе).

Полные примеры ресурсов для iSCSI и Fibre Channel приведены [в документации модуля](/modules/csi-scsi-generic/#быстрый-старт).
