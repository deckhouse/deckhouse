---
title: "Cloud provider — Yandex Cloud: FAQ"
---

## Настройка INTERNAL LoadBalancer

Для настройки внутреннего балансировщика нагрузки установите аннотацию для сервиса:

```yaml
yandex.cpi.flant.com/listener-subnet-id: SubnetID
```

Аннотация указывает, какой subnet будет слушать LoadBalancer.

## Использование отдельной целевой группы для NodeGroup

По умолчанию Yandex Cloud Controller Manager добавляет все подходящие узлы кластера в целевую группу по умолчанию. Чтобы назначить узлам отдельную целевую группу, используйте аннотацию `yandex.cpi.flant.com/target-group-name-prefix`. Описание аннотации приведено в разделе [«Аннотации объекта Service»](/modules/cloud-provider-yandex/examples.html#аннотации-объекта-service).

1. В NodeGroup, узлы которой должны входить в отдельную целевую группу, задайте аннотацию `yandex.cpi.flant.com/target-group-name-prefix` в параметре [`spec.nodeTemplate.annotations`](/modules/node-manager/cr.html#nodegroup-v1-spec-nodetemplate-annotations). Например:

   ```yaml
   spec:
     nodeTemplate:
       annotations:
         yandex.cpi.flant.com/target-group-name-prefix: frontend-
   ```

   Аннотация распространяется на объекты Node. Yandex Cloud Controller Manager добавляет в целевую группу все подходящие узлы с таким значением аннотации независимо от их NodeGroup.

1. В объекте [Service](/modules/cloud-provider-yandex/examples.html#аннотации-объекта-service) типа LoadBalancer задайте ту же аннотацию с тем же значением. Например:

   ```yaml
   metadata:
     annotations:
       yandex.cpi.flant.com/target-group-name-prefix: frontend-
   ```

   Аннотация на Service определяет целевую группу, которую использует LoadBalancer, но не выбирает узлы.

1. Убедитесь, что значения `yandex.cpi.flant.com/target-group-name-prefix` в NodeGroup и Service совпадают. В примере выше в обоих ресурсах используется значение `frontend-`.

1. Целевая группа будет создана с именем, сформированным по шаблону:

   ```shell
   <ANNOTATION_VALUE><YANDEX_CLOUD_CLUSTER_NAME><NETWORK_ID>
   ```

   Например, если значение аннотации — `frontend-`, имя кластера — `my-cluster-`, а идентификатор сети — `enp123456789`, имя целевой группы будет следующим:

   ```shell
   frontend-my-cluster-enp123456789
   ```

Пример конфигурации:

```yaml
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: frontend
spec:
  nodeType: CloudEphemeral
  nodeTemplate:
    annotations:
      yandex.cpi.flant.com/target-group-name-prefix: frontend-
---
apiVersion: v1
kind: Service
metadata:
  name: nginx-frontend
  annotations:
    yandex.cpi.flant.com/target-group-name-prefix: frontend-
spec:
  type: LoadBalancer
```

{% alert level="warning" %}
Yandex Cloud не позволяет одному целевому ресурсу (target), определяемому парой `(SubnetID, IP)`, одновременно находиться в нескольких целевых группах.

При изменении целевой группы Yandex Cloud Controller Manager сначала удаляет ресурс из текущей группы, а затем добавляет в новую. Во время перемещения возможен кратковременный перерыв в обработке трафика.
{% endalert %}

Узлы, для которых задан отдельный префикс целевой группы, исключаются из целевой группы по умолчанию. Поэтому балансировщики, использующие её, перестают направлять трафик на такие узлы.

Такое автоматическое перемещение выполняется только между целевыми группами, которыми управляет Yandex Cloud Controller Manager. Если ресурс уже находится в другой целевой группе, не управляемой Yandex Cloud Controller Manager, удалите ресурс из неё перед использованием аннотации.

После изменения или удаления префикса прежняя целевая группа может остаться пустой. Если она больше не используется балансировщиками, удалите её вручную.

## Резервирование публичного IP-адреса

Для использования в `externalIPAddresses` и `natInstanceExternalAddress` (также может быть использован для bastion-хоста) выполните следующую команду:

```shell
$ yc vpc address create --external-ipv4 zone=ru-central1-a
id: e9b4cfmmnc1mhgij75n7
folder_id: b1gog0h9k05lhqe5d88l
created_at: "2020-09-01T09:29:33Z"
external_ipv4_address:
  address: 178.154.226.159
  zone_id: ru-central1-a
  requirements: {}
reserved: true
```

## Проблемы `dhcpOptions` и пути их решения

Использование в настройках DHCP-серверов адресов DNS, отличающихся от предоставляемых Yandex Cloud, является временным решением. От него можно будет отказаться, когда Yandex Cloud введет услугу Managed DNS. Чтобы обойти ограничения, описанные ниже, рекомендуется использовать `stubZones` из модуля [`kube-dns`](../kube-dns/)

### Изменение параметров

Обратите внимание на следующие особенности:

1. При изменении данных параметров требуется выполнить `netplan apply` или аналог, форсирующий обновление DHCP lease.
2. Потребуется перезапуск всех подов hostNetwork (особенно `kube-dns`), чтобы перечитать новый `resolv.conf`.

### Особенности использования

При использовании опции `dhcpOptions` все DNS-запросы начнут идти через указанные DNS-серверы. Эти DNS-серверы **должны** разрешать внешние DNS-имена, а также при необходимости разрешать DNS-имена внутренних ресурсов.

**Не используйте** эту опцию, если указанные рекурсивные DNS-серверы не могут разрешать тот же список зон, что сможет разрешать рекурсивный DNS-сервер в подсети Yandex Cloud.

## Изменение `networkType` не пересоздаёт CloudEphemeral-узлы

В кластерах, использующих Machine Controller Manager (MCM), изменение параметра [`networkType`](cr.html#yandexinstanceclass-v1-spec-networktype) в ресурсе YandexInstanceClass не приводит к автоматическому пересозданию существующих CloudEphemeral-узлов. Хотя MachineClass обновляется, тип сетевого ускорения у уже созданных виртуальных машин в Yandex Cloud не изменяется.

Deckhouse Platform намеренно не учитывает параметр `networkType` при определении необходимости пересоздания CloudEphemeral-узлов в MCM. Если бы он учитывался, обновление Deckhouse Platform привело бы к пересозданию CloudEphemeral-узлов во всех кластерах, где `networkType` уже указан, даже если его значение не изменялось.

В Cluster API параметр `networkType` учитывается при определении необходимости пересоздания узлов, поэтому его изменение запускает их обновление автоматически. Новые CloudEphemeral NodeGroup в Yandex по умолчанию используют CAPI.

Если вы изменили `networkType` в кластере на MCM и хотите, чтобы новое значение применилось к уже существующим CloudEphemeral-узлам, пересоздайте их вручную — инструкция в [документации](/modules/node-manager/faq.html#как-пересоздать-эфемерные-машины-в-облаке-с-новой-конфигурацией).

## Назначение произвольного StorageClass используемого по умолчанию

Чтобы назначить произвольный StorageClass используемым по умолчанию для ваших PVC, укажите его имя в глобальном параметре [`defaultClusterStorageClass`](/products/kubernetes-platform/documentation/v1/reference/api/global.html#parameters-defaultclusterstorageclass).
После этого Deckhouse Platform снимает аннотацию `storageclass.kubernetes.io/is-default-class='true'` со StorageClass, который был указан как используемый по умолчанию раньше.

```shell
d8 k edit mc global
```

## Изменение размера PVC

Размер существующего PVC можно увеличить путем изменения значения параметра `spec.resources.requests.storage` без остановки и пересоздания использующего его пода.

После изменения значения `spec.resources.requests.storage` CSI-драйвер последовательно:

- увеличивает размер диска в Yandex Cloud;
- обновляет размер связанного PersistentVolume;
- выполняет расширение файловой системы на узле, к которому подключён том.

Во время операции под продолжает работать, а смонтированный том остаётся доступным приложению. После завершения увеличения новый размер файловой системы становится доступен внутри контейнера без перезапуска пода.

{% alert level="info" %}
Уменьшение размера PVC не поддерживается.
{% endalert %}

Чтобы увеличить PVC, выполните следующие действия:

1. Получите имя StorageClass, используемого PVC:

   ```shell
   d8 k -n <NAMESPACE> get pvc <PVC_NAME> \
     -o jsonpath='{.spec.storageClassName}{"\n"}'
   ```

   Где:

   - `<NAMESPACE>` — неймспейс, в котором находится PVC;
   - `<PVC_NAME>` — имя PVC, размер которого необходимо увеличить.

   Например:

   ```shell
   d8 k -n production get pvc application-data \
     -o jsonpath='{.spec.storageClassName}{"\n"}'
   ```

   Пример вывода команды:

   ```console
   network-ssd
   ```

   В этом примере PVC `application-data` использует StorageClass `network-ssd`.

1. Убедитесь, что StorageClass разрешает увеличение томов:

   ```shell
   d8 k get storageclass <STORAGECLASS_NAME> \
     -o jsonpath='{.allowVolumeExpansion}{"\n"}'
   ```

   Где `<STORAGECLASS_NAME>` — имя StorageClass, полученное на предыдущем шаге.

   Например:

   ```shell
   d8 k get storageclass network-ssd \
     -o jsonpath='{.allowVolumeExpansion}{"\n"}'
   ```

   Пример вывода команды:

   ```console
   true
   ```

1. Проверьте текущее состояние и размер PVC:

   ```shell
   d8 k -n <NAMESPACE> get pvc <PVC_NAME>
   ```

   Например:

   ```shell
   d8 k -n production get pvc application-data
   ```

   Пример вывода:

   <!-- markdownlint-disable MD031 -->
   ```console
   NAME               STATUS   VOLUME                                     CAPACITY   ACCESS MODES   STORAGECLASS
   application-data   Bound    pvc-65e92674-077c-4b4f-b65d-19e92f04e103   20Gi       RWO            network-ssd
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

   Убедитесь, что:

   - PVC находится в состоянии `Bound`;
   - в поле `CAPACITY` указан текущий размер PVC;
   - в поле `STORAGECLASS` указан StorageClass, проверенный на предыдущем шаге.

1. Увеличьте размер PVC:

   ```shell
   d8 k -n <NAMESPACE> edit pvc <PVC_NAME>
   ```

   Например:

   ```shell
   d8 k -n production edit pvc application-data
   ```

   В поле `spec.resources.requests.storage` укажите новый размер PVC:

   ```yaml
   spec:
     resources:
       requests:
         storage: 30Gi
   ```

   В этом примере размер PVC увеличивается до 30Gi.

   Сохраните изменения и закройте редактор.

   {% alert level="warning" %}
   Для StorageClass `network-ssd-nonreplicated` и `network-ssd-io-m3` [размер должен быть кратен 93Gi](/modules/cloud-provider-yandex/cr.html#yandexinstanceclass-v1-spec-disktype).
   {% endalert %}

1. Дождитесь увеличения PVC:

   ```shell
   d8 k -n <NAMESPACE> get pvc <PVC_NAME> --watch
   ```

   Где:

   - `<NAMESPACE>` — неймспейс, в котором находится PVC;
   - `<PVC_NAME>` — имя PVC, размер которого увеличивается.

   Например:

   ```shell
   d8 k -n production get pvc application-data --watch
   ```

   Во время увеличения в поле `CAPACITY` может отображаться прежний размер:

   <!-- markdownlint-disable MD031 -->
   ```console
   NAME               STATUS   VOLUME                                     CAPACITY   ACCESS MODES   STORAGECLASS
   application-data   Bound    pvc-65e92674-077c-4b4f-b65d-19e92f04e103   20Gi       RWO            network-ssd
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

   Операция завершена, когда в поле `CAPACITY` отображается новый размер PVC:

   <!-- markdownlint-disable MD031 -->
   ```console
   NAME               STATUS   VOLUME                                     CAPACITY   ACCESS MODES   STORAGECLASS
   application-data   Bound    pvc-65e92674-077c-4b4f-b65d-19e92f04e103   30Gi       RWO            network-ssd
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

1. Проверьте события PVC:

   ```shell
   d8 k -n <NAMESPACE> describe pvc <PVC_NAME>
   ```

   Например:

   ```shell
   d8 k -n production describe pvc application-data
   ```

   Во время увеличения могут появиться следующие события:

   ```console
   ExternalExpanding
   Resizing
   FileSystemResizeRequired
   ```

   Об успешном увеличении файловой системы свидетельствует событие:

   ```console
   FileSystemResizeSuccessful
   ```

   Например:

   ```console
   Normal  FileSystemResizeSuccessful  kubelet  MountVolume.NodeExpandVolume succeeded for volume "pvc-65e92674-077c-4b4f-b65d-19e92f04e103"
   ```

1. Проверьте размер файловой системы внутри пода:

   ```shell
   d8 k -n <NAMESPACE> exec <POD_NAME> -- \
     df -hT <MOUNT_PATH>
   ```

   Где:

   - `<NAMESPACE>` — неймспейс, в котором находится под;
   - `<POD_NAME>` — имя пода, использующего PVC;
   - `<MOUNT_PATH>` — путь внутри контейнера, в который смонтирован PVC.

   Например:

   ```shell
   d8 k -n production exec application-0 -- \
     df -hT /data
   ```

   Пример вывода:

   ```console
   Filesystem   Type   Size    Used   Avail   Use%   Mounted on
   /dev/vde     ext4   29.4G   22M    29.4G    1%    /data
   ```

   {% alert level="info" %}
   Фактический размер файловой системы может быть немного меньше размера PVC из-за служебных данных файловой системы.
   {% endalert %}

## Добавление CloudStatic-узлов в кластер

В метаданные виртуальных машин, которые вы хотите включить в кластер в качестве узлов, добавьте (Изменить ВМ -> Метадата) ключ `node-network-cidr` со значением `nodeNetworkCIDR` для кластера.

`nodeNetworkCIDR` кластера можно узнать, воспользовавшись следующей командой:

```shell
d8 k get mc cloud-provider-yandex -o jsonpath='{.spec.settings.nodes.parameters.nodeNetworkCIDR}{"\n"}'
```

## Создание кластера в новом VPC и развертывание bastion-хост для доступа к узлам

1. Выполните bootstrap базовой инфраструктуры кластера:

   ```shell
   dhctl bootstrap-phase base-infra --config config.yml
   ```

1. Создайте bastion-хост:

   ```shell
   yc compute instance create \
   --name bastion \
   --hostname bastion \
   --create-boot-disk image-family=ubuntu-2404-lts,image-folder-id=standard-images,size=20,type=network-hdd \
   --memory 2 \
   --cores 2 \
   --core-fraction 100 \
   --ssh-key ~/.ssh/<SSH_PUBLIC_KEY_FILE> \
   --zone ru-central1-a \
   --public-address 178.154.226.159
   ```

   > Замените здесь `<SSH_PUBLIC_KEY_FILE>` на имя вашего публичного ключа. Например, для ключа с RSA-шифрованием это будет `id_rsa.pub`, а для ключа с ED25519-шифрованием `id_ed25519.pub`.

1. Продолжите установку кластера, указав данные bastion-хоста. На вопрос про кеш Terraform ответьте `y`:

   ```shell
   dhctl bootstrap --ssh-bastion-host=178.154.226.159 --ssh-bastion-user=yc-user \
   --ssh-user=ubuntu --ssh-agent-private-keys=/tmp/.ssh/<SSH_PRIVATE_KEY_FILE> --config=/config.yml
   ```

   > Замените здесь `<SSH_PRIVATE_KEY_FILE>` на имя вашего приватного ключа. Например, для ключа с RSA-шифрованием это может быть `id_rsa`, а для ключа с ED25519-шифрованием — `id_ed25519`.

## Длительное переключение на заказ узлов в менее приоритетных группах

Если переключение на заказ узлов в менее приоритетных группах занимает много времени (например, когда для групп узлов с preemptible-инстансами установлен наивысший приоритет и при недоступности таких инстансов заказ узлов из других групп происходит очень долго), воспользуйтесь [инструкцией](/products/kubernetes-platform/documentation/v1/faq.html#что-делать-если-переключение-на-заказ-узлов-в-менее-приоритетных).

## Замена образа ОС на узлах

Параметр [`imageID`](cr.html#yandexinstanceclass-v1-spec-imageid) ресурса YandexInstanceClass задаёт образ узлов типа `CloudEphemeral`. При [настройке провайдера через ModuleConfig](/products/kubernetes-platform/documentation/v1/faq.html#как-мигрировать-облачный-провайдер-на-конфигурацию-через-modulec) этот параметр также задаёт образ узлов типа `CloudPermanent` и master-узлов.

При настройке через YandexClusterConfiguration образ узлов типа `CloudPermanent` и master-узлов задаётся параметром `imageID` в секциях `nodeGroups[].instanceClass` и `masterNodeGroup.instanceClass` соответственно.

Порядок замены описан в разделе [«Как заменить образ ОС в облачном кластере?»](/products/kubernetes-platform/documentation/v1/faq.html#как-заменить-образ-ос-в-облачном-кластере).
