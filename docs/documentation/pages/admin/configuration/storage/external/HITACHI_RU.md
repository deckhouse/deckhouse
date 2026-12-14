---
title: "Хранилище данных Hitachi"
permalink: ru/admin/configuration/storage/external/hitachi.html
lang: ru
description: "Подключение СХД Hitachi VSP к Deckhouse Platform с помощью модуля csi-hitachi и настройка классов хранения для iSCSI и Fibre Channel."
---

Deckhouse Platform поддерживает системы хранения данных (СХД) Hitachi Virtual Storage Platform (VSP) с помощью модуля [`csi-hitachi`](/modules/csi-hitachi/).
Модуль устанавливает [CSI-драйвер](../../../../glossary.html#csi-driver) для Hitachi VSP и создаёт StorageClass по объектам [HitachiStorageClass](/modules/csi-hitachi/cr.html#hitachistorageclass).

Требования, пошаговая настройка, описание параметров ресурсов и решение проблем приведены [в документации модуля `csi-hitachi`](/modules/csi-hitachi/),
которая является основным источником информации.

## Возможности

При подключении Hitachi VSP доступны следующие возможности:

- Поддерживаемые СХД: Hitachi Virtual Storage Platform One Block, Virtual Storage Platform 5000 series и Virtual Storage Platform E series.
  Для использования других СХД Hitachi свяжитесь [с технической поддержкой Deckhouse](/tech-support/).
- Протоколы доступа iSCSI и Fibre Channel, выбираемые в классе хранения.
- Режим доступа ReadWriteOnce (RWO); ReadWriteMany (RWX) доступен только для блочных томов (raw block).
- Снимки томов при включённом модуле [`storage-foundation`](/modules/storage-foundation/).
- Установка на узлы пакетов iSCSI и multipath, а также настроек multipath, которые Hitachi публикует для LUN VSP.

## Требования

Перед подключением СХД Hitachi VSP убедитесь, что выполнены следующие требования:

- Развёрнутая и настроенная СХД Hitachi VSP, REST API которой доступен из кластера.
- Учётная запись на СХД с ролью администратора хранилища.
  Назначенная ей ресурсная группа (resource group) ограничивает пулы и порты, доступные модулю.
- Для iSCSI: уникальный IQN в `/etc/iscsi/initiatorname.iscsi` на каждом узле кластера и сетевая связность каждого узла с портами СХД, перечисленными в классе.
- Для Fibre Channel: зонирование в сети между HBA узлов и портами СХД, перечисленными в классе.
  Драйвер сам создаёт хост-группы, но не создаёт зоны.

## Ресурсы модуля

Для описания подключения и классов хранения модуль использует следующие кастомные ресурсы:

- [HitachiStorageConnection](/modules/csi-hitachi/cr.html#hitachistorageconnection) описывает подключение к одной СХД: адрес REST API, учётные данные и серийный номер СХД.
- [HitachiStorageClass](/modules/csi-hitachi/cr.html#hitachistorageclass) описывает класс хранения: подключение, протокол доступа, пул, порты СХД и файловую систему.
  Модуль создаёт StorageClass с тем же именем.

{% alert level="warning" %}
Создание StorageClass для CSI-драйвера `hspc.csi.hitachi.com` пользователем запрещено. Используйте HitachiStorageClass.
{% endalert %}

## Порядок настройки

Выполняйте команды на машине с доступом к API Kubernetes и правами администратора.

Чтобы настроить подключение к Hitachi VSP и использовать тома, выполните следующие действия:

1. Модуль находится [на стадии жизненного цикла](../../../../glossary.html#module-lifecycle-stage) `Experimental`.
   Разрешите использование экспериментальных модулей с помощью параметра [`allowExperimentalModules`](/modules/deckhouse/configuration.html#parameters-allowexperimentalmodules), затем включите модуль `csi-hitachi`:

   ```shell
   d8 k apply -f - <<EOF
   apiVersion: deckhouse.io/v1alpha1
   kind: ModuleConfig
   metadata:
     name: csi-hitachi
   spec:
     enabled: true
     version: 1
   EOF
   ```

   Дождитесь, пока модуль перейдёт в состояние `Ready`:

   ```shell
   d8 k get module csi-hitachi -w
   ```

1. Создайте HitachiStorageConnection и дождитесь значения `True` в столбце `READY`.
1. Создайте HitachiStorageClass и дождитесь значения `True` в столбце `READY`.
1. Используйте созданный StorageClass в PersistentVolumeClaim.

Если объект не готов, причину показывают столбец `REASON` и сообщение условия `Ready`.
Причины и действия по их устранению перечислены [в FAQ модуля](/modules/csi-hitachi/faq.html).

Полные примеры ресурсов для iSCSI и Fibre Channel приведены [в документации модуля](/modules/csi-hitachi/).
