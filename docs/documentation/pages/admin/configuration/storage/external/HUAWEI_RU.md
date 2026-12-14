---
title: "Хранилище данных Huawei"
permalink: ru/admin/configuration/storage/external/huawei.html
lang: ru
---

Deckhouse Platform поддерживает системы хранения данных (СХД) Huawei с помощью модуля [`csi-huawei`](/modules/csi-huawei/).
Модуль устанавливает [CSI-драйвер](../../../../glossary.html#csi-driver) для СХД Huawei и создаёт StorageClass по объектам [HuaweiStorageClass](/modules/csi-huawei/cr.html#huaweistorageclass).

Требования, пошаговая настройка, описание параметров ресурсов и решение проблем приведены [в документации модуля `csi-huawei`](/modules/csi-huawei/),
которая является основным источником информации.

## Возможности

При подключении СХД Huawei доступны следующие типы хранилищ, режимы доступа и операции:

- Типы СХД и протоколы:

  - `OceanStorSAN` — iSCSI и Fibre Channel;
  - `FusionStorageSAN` — iSCSI;
  - `OceanStorNAS` и `OceanStorDtree` — Network File System (NFS);
  - `FusionStorageNAS` — NFS и DPC.

  Поддерживаемые семейства и версии СХД перечислены [в FAQ модуля](/modules/csi-huawei/faq.html#какие-схд-поддерживаются).
  NVMe over RoCE, NVMe over Fibre Channel и SCSI не поддерживаются.
- Режим доступа ReadWriteOnce (RWO).
  ReadWriteMany (RWX) доступен для томов NFS,
  а для томов SAN — только в виртуализации Deckhouse Platform.
- Снимки томов при включённом модуле [`storage-foundation`](/modules/storage-foundation/).

{% alert level="warning" %}
Поддержка NFS не проверялась командой модуля на оборудовании.
Проверьте её на своей СХД, прежде чем использовать в production-окружении.
{% endalert %}

## Требования

Перед подключением СХД Huawei убедитесь, что выполнены следующие требования:

- Развёрнутая и настроенная СХД Huawei.
- Для iSCSI: уникальный IQN в `/etc/iscsi/initiatorname.iscsi` на каждом узле кластера.
- Для Fibre Channel: заранее настроенные зонирование в сети и хост (или группа хостов) на СХД с WWPN HBA узлов.

## Ресурсы модуля

Для описания подключения и классов хранения модуль использует следующие кастомные ресурсы:

- [HuaweiStorageConnection](/modules/csi-huawei/cr.html#huaweistorageconnection) описывает подключение к СХД: тип СХД, адреса управления, учётные данные, протокол и пулы.
- [HuaweiStorageClass](/modules/csi-huawei/cr.html#huaweistorageclass) описывает класс хранения: подключение, пул и файловую систему.
  Модуль создаёт StorageClass с тем же именем.

{% alert level="warning" %}
Создание StorageClass для CSI-драйвера `csi.huawei.com` пользователем запрещено. Используйте HuaweiStorageClass.
{% endalert %}

## Порядок настройки

Выполняйте команды на машине с доступом к API Kubernetes и правами администратора.

Чтобы настроить подключение к Huawei и использовать тома, выполните следующие действия:

1. Включите модуль `csi-huawei`:

   ```shell
   d8 k apply -f - <<EOF
   apiVersion: deckhouse.io/v1alpha1
   kind: ModuleConfig
   metadata:
     name: csi-huawei
   spec:
     enabled: true
     version: 1
   EOF
   ```

   Дождитесь, пока модуль перейдёт в состояние `Ready`:

   ```shell
   d8 k get module csi-huawei -w
   ```

1. Создайте HuaweiStorageConnection и дождитесь значения `True` в столбце `READY`.
1. Создайте HuaweiStorageClass и дождитесь значения `True` в столбце `READY`.
1. Используйте созданный StorageClass в PersistentVolumeClaim.

Если объект не готов, причину показывают столбец `REASON` и сообщение условия `Ready`.
Причины и действия по их устранению перечислены [в FAQ модуля](/modules/csi-huawei/faq.html#что-означают-условия-и-причины-в-статусе).

Полные примеры ресурсов для iSCSI, Fibre Channel и NFS приведены [в документации модуля](/modules/csi-huawei/#создание-storageclass).
