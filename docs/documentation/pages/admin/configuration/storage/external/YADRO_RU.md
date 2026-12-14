---
title: "Унифицированное хранилище TATLIN.UNIFIED (Yadro)"
permalink: ru/admin/configuration/storage/external/yadro.html
lang: ru
d8Revision: ee
---

Deckhouse Platform поддерживает систему хранения данных (СХД) [TATLIN.UNIFIED (Yadro)](https://yadro.com/ru/tatlin/unified) с помощью модуля [`csi-yadro-tatlin-unified`](/modules/csi-yadro-tatlin-unified/).
Модуль устанавливает [CSI-драйвер](../../../../glossary.html#csi-driver) для TATLIN.UNIFIED и создаёт StorageClass по объектам [YadroTatlinUnifiedStorageClass](/modules/csi-yadro-tatlin-unified/cr.html#yadrotatlinunifiedstorageclass).

Требования, пошаговая настройка, описание параметров ресурсов и решение проблем приведены [в документации модуля `csi-yadro-tatlin-unified`](/modules/csi-yadro-tatlin-unified/),
которая является основным источником информации.

## Возможности

При работе с томами TATLIN.UNIFIED доступны следующие возможности:

- Протоколы передачи данных iSCSI и NVMe over TCP.
- Режим доступа ReadWriteOnce (RWO); ReadWriteMany (RWX) доступен только в виртуализации Deckhouse Platform.
- Ограничение числа операций ввода-вывода в секунду (IOPS) и пропускной способности томов класса.
- Снимки томов при включённом модуле [`storage-foundation`](/modules/storage-foundation/).

## Требования

Перед подключением СХД TATLIN.UNIFIED убедитесь, что выполнены следующие требования:

- Развёрнутая и настроенная СХД TATLIN.UNIFIED.
- Уникальный IQN в `/etc/iscsi/initiatorname.iscsi` на каждом узле кластера.
- Для NVMe over TCP: прошивка TATLIN.UNIFIED Gen2 версии 3.2.0 или новее, группа доступа типа `nvme` на СХД и модуль ядра `nvme-tcp` в ядрах узлов.
- Если с той же СХД уже работает другой кластер — собственный префикс имён хостов для этого кластера в настройках модуля, заданный до создания первого тома.

## Ресурсы модуля

Для описания подключения и классов хранения модуль использует следующие кастомные ресурсы:

- [YadroTatlinUnifiedStorageConnection](/modules/csi-yadro-tatlin-unified/cr.html#yadrotatlinunifiedstorageconnection) описывает подключение к СХД: адрес API, учётные данные и протокол передачи данных с портами.
  Пароль хранится в кодировке Base64;
  как его закодировать, описано [в FAQ модуля](/modules/csi-yadro-tatlin-unified/faq.html#как-записать-пароль-пользователя-схд).
- [YadroTatlinUnifiedStorageClass](/modules/csi-yadro-tatlin-unified/cr.html#yadrotatlinunifiedstorageclass) описывает класс хранения: подключение, пул, файловую систему и ограничения томов.
  Модуль создаёт StorageClass с тем же именем.

{% alert level="warning" %}
Создание StorageClass для CSI-драйвера `csi-tatlinunified.yadro.com` пользователем запрещено.
Используйте YadroTatlinUnifiedStorageClass.
{% endalert %}

## Порядок настройки

Выполняйте команды на машине с доступом к API Kubernetes и правами администратора.

Чтобы настроить подключение к TATLIN.UNIFIED и использовать тома, выполните следующие действия:

1. Включите модуль `csi-yadro-tatlin-unified`:

   ```shell
   d8 k apply -f - <<EOF
   apiVersion: deckhouse.io/v1alpha1
   kind: ModuleConfig
   metadata:
     name: csi-yadro-tatlin-unified
   spec:
     enabled: true
     version: 1
   EOF
   ```

   Дождитесь, пока модуль перейдёт в состояние `Ready`:

   ```shell
   d8 k get module csi-yadro-tatlin-unified -w
   ```

1. Создайте YadroTatlinUnifiedStorageConnection и дождитесь значения `True` в столбце `READY`.
1. Создайте YadroTatlinUnifiedStorageClass и дождитесь значения `True` в столбце `READY`.
1. Используйте созданный StorageClass в PersistentVolumeClaim.

Если объект не готов, причину показывают столбец `REASON` и сообщение условия `Ready`.
Причины и действия по их устранению перечислены [в FAQ модуля](/modules/csi-yadro-tatlin-unified/faq.html#что-означают-условия-и-причины-в-статусе).

Полные примеры ресурсов для iSCSI и NVMe over TCP приведены [в документации модуля](/modules/csi-yadro-tatlin-unified/#создание-storageclass).
