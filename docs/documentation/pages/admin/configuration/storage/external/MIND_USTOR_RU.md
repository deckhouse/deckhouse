---
title: "Хранилище данных uStor"
permalink: ru/admin/configuration/storage/external/mind-ustor.html
lang: ru
description: "Подключение хранилища uStor к Deckhouse Platform с помощью модуля csi-mind-ustor и настройка классов хранения для томов NBD."
---

Deckhouse Platform поддерживает систему хранения данных (СХД) uStor с помощью модуля [`csi-mind-ustor`](/modules/csi-mind-ustor/).
Модуль устанавливает [CSI-драйвер](../../../../glossary.html#csi-driver),
который создаёт тома в uStor и подключает их к узлам по протоколу Network Block Device (NBD), и создаёт StorageClass по объектам [MindUstorStorageClass](/modules/csi-mind-ustor/cr.html#mindustorstorageclass).

Требования, пошаговая настройка, описание параметров ресурсов и решение проблем приведены [в документации модуля `csi-mind-ustor`](/modules/csi-mind-ustor/),
которая является основным источником информации.

## Возможности

При работе с томами uStor доступны следующие возможности:

- Тома с файловой системой ext4 или xfs, а также блочные тома (raw block).
- Расширение томов без перезапуска пода.
- Снимки томов и восстановление томов из них при включённом модуле [`storage-foundation`](/modules/storage-foundation/).
- Блочные тома с режимом доступа ReadWriteMany (RWX) [для живой миграции](../../../../glossary.html#live-migration) виртуальных машин модуля `virtualization`.
- Автоматическая установка и настройка клиента uStor на узлах.

## Требования

Для подключения хранилища uStor должны выполняться следующие требования:

- Кластер uStor 1.6, API управления которого доступен из кластера Kubernetes.
- Доступ узлов, на которых монтируются тома uStor, к etcd и OSD uStor по сети данных uStor.
- Возможность загрузить модуль ядра `nbd` на этих узлах.
- Поддерживаемые ОС узлов: Astra Linux 1.8, РЕД ОС 8, Ubuntu 22.04 или 24.04, Debian 12.
- Отдельный пользователь uStor для CSI-контроллера, подготовленный, как описано [в документации модуля](/modules/csi-mind-ustor/usage.html#подготовка-пользователя-ustor).

{% alert level="warning" %}
На узлах, выбранных подключением, модуль заменяет конфигурацию клиента uStor в `/etc/ustor`.
Если на узле есть собственная конфигурация uStor (например, на сервере uStor), исключите его с помощью селектора узлов подключения.
{% endalert %}

## Ограничения

При использовании томов uStor учитывайте следующие ограничения:

- Модуль обслуживает один кластер uStor: используется только самый старый MindUstorStorageConnection.
- Тома с файловой системой поддерживают только режимы доступа ReadWriteOnce и ReadWriteOncePod.
- Клонирование тома напрямую из другого PersistentVolumeClaim не поддерживается: создайте снимок и восстановите том из него.
- Параметры MindUstorStorageClass нельзя изменить после создания.

Полный список ограничений приведён [в документации модуля](/modules/csi-mind-ustor/#ограничения).

## Ресурсы модуля

Для описания подключения и классов хранения модуль использует следующие кастомные ресурсы:

- [MindUstorStorageConnection](/modules/csi-mind-ustor/cr.html#mindustorstorageconnection) описывает подключение к кластеру uStor: адрес API управления, etcd и сеть OSD uStor, секреты с учётными данными пользователя и клиентскими сертификатами, а также узлы, использующие uStor.
- [MindUstorStorageClass](/modules/csi-mind-ustor/cr.html#mindustorstorageclass) описывает класс хранения: подключение, пул uStor и файловую систему.
  Модуль создаёт StorageClass с тем же именем.

{% alert level="warning" %}
StorageClass для CSI-драйвера `ustor-nbd.csi.mindsw.io` создаются, изменяются и удаляются только через ресурс MindUstorStorageClass.
Напрямую можно менять только их аннотации.
{% endalert %}

## Порядок настройки

Выполняйте команды на машине с доступом к API Kubernetes и правами администратора.

Чтобы настроить подключение к uStor и использовать тома, выполните следующие действия:

1. Модуль находится [на стадии жизненного цикла](../../../../glossary.html#module-lifecycle-stage) `Experimental`.
   Разрешите использование экспериментальных модулей с помощью параметра [`allowExperimentalModules`](/modules/deckhouse/configuration.html#parameters-allowexperimentalmodules), затем включите модуль `csi-mind-ustor`:

   ```shell
   d8 k apply -f - <<EOF
   apiVersion: deckhouse.io/v1alpha1
   kind: ModuleConfig
   metadata:
     name: csi-mind-ustor
   spec:
     enabled: true
     version: 1
   EOF
   ```

   Дождитесь, пока модуль перейдёт в состояние `Ready`:

   ```shell
   d8 k get module csi-mind-ustor -w
   ```

1. Создайте секреты с учётными данными пользователя uStor и с клиентскими сертификатами uStor.
1. Создайте MindUstorStorageConnection и дождитесь значения `True` в столбце `READY`.
1. Создайте MindUstorStorageClass и дождитесь значения `True` в столбце `READY`.
1. Используйте созданный StorageClass в PersistentVolumeClaim.

Если объект не готов, причину показывают столбец `REASON` и сообщение условия `Ready`.
Причины и действия по их устранению перечислены [в FAQ модуля](/modules/csi-mind-ustor/faq.html#что-означают-условия-и-причины-в-статусе).

Полные команды и примеры ресурсов приведены на странице [«Использование»](/modules/csi-mind-ustor/usage.html) модуля.
