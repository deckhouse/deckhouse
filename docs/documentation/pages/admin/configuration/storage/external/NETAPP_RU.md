---
title: "Хранилище данных NetApp"
permalink: ru/admin/configuration/storage/external/netapp.html
lang: ru
---

Deckhouse Platform поддерживает системы хранения данных (СХД) NetApp с помощью модуля [`csi-netapp`](/modules/csi-netapp/).
Модуль устанавливает [CSI-драйвер](../../../../glossary.html#csi-driver) на основе NetApp Trident и создаёт StorageClass по объектам [NetappStorageClass](/modules/csi-netapp/cr.html#netappstorageclass).

Требования, пошаговая настройка, описание параметров ресурсов и решение проблем приведены [в документации модуля `csi-netapp`](/modules/csi-netapp/),
которая является основным источником информации.

## Возможности

При подключении СХД NetApp доступны следующие возможности:

- СХД, совместимые с [NetApp Trident CSI](https://github.com/NetApp/trident).
  Для использования других СХД NetApp свяжитесь [с технической поддержкой Deckhouse](/tech-support/).
- Протокол передачи данных выбирается в подключении: iSCSI (по умолчанию), Fibre Channel или Network File System (NFS).
  Подробнее — [в описании кастомных ресурсов](/modules/csi-netapp/cr.html#netappstorageconnection).
- Режим доступа ReadWriteOnce (RWO); ReadWriteMany (RWX) доступен только в виртуализации Deckhouse Platform.
- Снимки томов при включённом модуле [`storage-foundation`](/modules/storage-foundation/).

## Требования

Для подключения требуется развёрнутая и настроенная СХД NetApp, а также уникальный IQN в `/etc/iscsi/initiatorname.iscsi` на каждом узле кластера.

## Ресурсы модуля

Для описания подключения и классов хранения модуль использует следующие кастомные ресурсы:

- [NetappStorageConnection](/modules/csi-netapp/cr.html#netappstorageconnection) описывает подключение к СХД: адрес управления, учётные данные, SVM и протокол передачи данных.
- [NetappStorageClass](/modules/csi-netapp/cr.html#netappstorageclass) описывает класс хранения: подключение, файловую систему и тип выделения места.
  Модуль создаёт StorageClass с тем же именем.

{% alert level="warning" %}
Создание StorageClass для CSI-драйвера `csi.netapp.com` пользователем запрещено. Используйте NetappStorageClass.
{% endalert %}

## Порядок настройки

Выполняйте команды на машине с доступом к API Kubernetes и правами администратора.

Чтобы настроить подключение к NetApp и использовать тома, выполните следующие действия:

1. Включите модуль `csi-netapp`:

   ```shell
   d8 k apply -f - <<EOF
   apiVersion: deckhouse.io/v1alpha1
   kind: ModuleConfig
   metadata:
     name: csi-netapp
   spec:
     enabled: true
     version: 1
   EOF
   ```

   Дождитесь, пока модуль перейдёт в состояние `Ready`:

   ```shell
   d8 k get module csi-netapp -w
   ```

1. Создайте NetappStorageConnection и дождитесь значения `True` в столбцах `READY` и `BACKEND`.
   Столбец `BACKEND` показывает состояние бэкенда подключения, о котором сообщает Trident.
1. Создайте NetappStorageClass и дождитесь значения `True` в столбце `READY`.
1. Используйте созданный StorageClass в PersistentVolumeClaim.

Если объект не готов, причину показывают столбец `REASON` и сообщение условия `Ready`.
Причины и действия по их устранению перечислены [в FAQ модуля](/modules/csi-netapp/faq.html#что-означают-условия-и-причины-в-статусе).

Полные примеры ресурсов приведены [в документации модуля](/modules/csi-netapp/#настройка-интеграции-кластера-с-системой-хранения-netapp).
