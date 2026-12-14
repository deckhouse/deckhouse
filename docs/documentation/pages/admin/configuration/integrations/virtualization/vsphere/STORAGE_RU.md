---
title: Хранилище и балансировка нагрузки в VMware vSphere
permalink: ru/admin/integrations/virtualization/vsphere/storage.html
lang: ru
---

## Сети

Основной сетевой интерфейс каждого узла подключается к сети, указанной в параметре [`mainNetwork`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-masternodegroup-instanceclass-mainnetwork). Через эту сеть узлы обращаются к vCenter и к хранилищу образов контейнеров, а если дополнительные сети не подключены, то и друг к другу.

Подготовьте сеть, которая отвечает следующим требованиям:

- она доступна на всех хостах ESXi, на которых создаются виртуальные машины;
- в ней работает DHCP, если адреса узлов не заданы статически;
- из неё доступны vCenter и хранилище образов контейнеров.

### Назначение статических IP-адресов узлам

По умолчанию узлы получают адреса по DHCP. Статические адреса можно назначить master-узлам и узлам типа `CloudPermanent`. Узлы типа `CloudEphemeral`, которые заказываются по ресурсу [VsphereInstanceClass](/modules/cloud-provider-vsphere/cr.html#vsphereinstanceclass), получают адреса только по DHCP.

Чтобы назначить узлам группы статические адреса, перечислите их в параметре [`mainNetworkIPAddresses`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-masternodegroup-instanceclass-mainnetworkipaddresses) инстанс-класса группы. Адреса назначаются узлам по порядку. В непустом списке укажите не менее одного адреса для каждого узла группы. Если адресов меньше, планирование инфраструктуры завершается ошибкой. Если список пуст или не указан, узлы получают IP-адреса по DHCP.

Пример статической адресации для трёх master-узлов:

```yaml
masterNodeGroup:
  replicas: 3
  instanceClass:
    numCPUs: 4
    memory: 8192
    template: dev/golden_image
    datastore: lun_1
    mainNetwork: k8s-msk-178
    mainNetworkIPAddresses:
    - address: 10.1.14.20/24
      gateway: 10.1.14.254
      nameservers:
        addresses:
        - 8.8.8.8
        - 8.8.4.4
    - address: 10.1.14.21/24
      gateway: 10.1.14.254
      nameservers:
        addresses:
        - 8.8.8.8
        - 8.8.4.4
    - address: 10.1.14.22/24
      gateway: 10.1.14.254
      nameservers:
        addresses:
        - 8.8.8.8
        - 8.8.4.4
```

Статический адрес назначается интерфейсу `ens192`. Требование к имени интерфейса в образе ОС приведено в разделе [«Подготовка образа виртуальной машины»](authorization.html#подготовка-образа-виртуальной-машины).

### Подключение узлов к дополнительным сетям

Чтобы отделить часть трафика от основной сети, например трафик BGP, подключите к виртуальным машинам узлов дополнительные сети. Каждая дополнительная сеть подключается к отдельному сетевому интерфейсу.

Чтобы подключить узлы к дополнительным сетям, выполните следующие действия:

1. Перечислите пути к дополнительным сетям в параметре `additionalNetworks` инстанс-класса группы узлов:

   - для master-узлов в параметре [`masterNodeGroup.instanceClass.additionalNetworks`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-masternodegroup-instanceclass-additionalnetworks);
   - для узлов типа `CloudPermanent` в параметре [`nodeGroups.instanceClass.additionalNetworks`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nodegroups-instanceclass-additionalnetworks);
   - для узлов типа `CloudEphemeral` в параметре [`additionalNetworks`](/modules/cloud-provider-vsphere/cr.html#vsphereinstanceclass-v1-spec-additionalnetworks) ресурса VsphereInstanceClass.

1. Укажите, в каких сетях находятся внутренний и внешний адреса узла. Для этого перечислите имена сетей в параметрах [`internalNetworkNames`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-internalnetworknames) и [`externalNetworkNames`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-externalnetworknames). По этим именам платформа записывает адреса `InternalIP` и `ExternalIP` в объект Node. В этих параметрах указывается имя сети, а не путь к ней.

1. Если дополнительные сети подключаются к master-узлам, задайте подсеть в параметре [`internalNetworkCIDR`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-internalnetworkcidr). Каждый master-узел получает на всех дополнительных интерфейсах один и тот же статический адрес из этой подсети начиная с десятого адреса. Параметр `internalNetworkCIDR` также обязателен для создания и изменения узлов типа `CloudPermanent` из секции [`nodeGroups`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nodegroups).

1. Если дополнительные сети подключаются к другим узлам, включите в этих сетях DHCP. Статические адреса в дополнительных сетях платформа назначает только master-узлам. DHCP на дополнительных интерфейсах платформа включает в ОС с netplan, например в Ubuntu, а на узлах типа `CloudEphemeral` под управлением Cluster API (CAPI) в любой ОС. В остальных случаях настройте дополнительные интерфейсы в шаблоне виртуальной машины.

Пример конфигурации, в которой master-узлы подключены к двум сетям:

```yaml
externalNetworkNames:
- net3-k8s
internalNetworkNames:
- K8S_3
internalNetworkCIDR: 172.16.2.0/24
masterNodeGroup:
  replicas: 3
  instanceClass:
    numCPUs: 4
    memory: 8192
    template: dev/golden_image
    datastore: lun_1
    mainNetwork: net3-k8s
    additionalNetworks:
    - K8S_3
```

После установки кластера проверьте, что в колонках `INTERNAL-IP` и `EXTERNAL-IP` выводятся адреса из сетей, указанных в параметрах [`internalNetworkNames`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-internalnetworknames) и [`externalNetworkNames`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-externalnetworknames):

```shell
d8 k get nodes -o wide
```

## Хранилище

Платформа размещает корневые диски виртуальных машин на Datastore, а тома PersistentVolume заказывает через CSI на дисках CNS (Container Native Storage).

Один Datastore может обслуживать обе задачи. При планировании свободного места учитывайте и диски узлов, и тома.

Подготовьте Datastore, который отвечает следующим требованиям:

- подключён ко всем хостам ESXi зоны;
- размечен тегом зоны;
- доступен учётной записи платформы. CSI-драйвер проверяет привилегии на каждом Datastore и исключает те, где привилегий недостаточно.

Для каждого Datastore, размеченного тегом зоны, платформа автоматически создаёт StorageClass. Для DatastoreCluster StorageClass создаются только в [legacy-режиме CSI-драйвера](#включение-legacy-режима-csi-драйвера).

Чтобы платформа не создавала StorageClass для отдельных Datastore, перечислите имена их базовых StorageClass в параметре [`exclude`](/modules/cloud-provider-vsphere/configuration.html#parameters-storageclass-exclude). Он принимает список имён или регулярных выражений, каждое из которых должно целиком совпадать с именем базового StorageClass. Частичное совпадение не учитывается. Например, для Datastore `slow-lun103` создаётся базовый StorageClass `slow-lun103-c672a349`, поэтому значение `slow-lun103` его не исключает. Правила формирования имён StorageClass приведены в разделе [«Заказ томов с политикой хранения SPBM»](#заказ-томов-с-политикой-хранения-spbm).

Пример настройки через ModuleConfig:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: cloud-provider-vsphere
spec:
  version: 2
  enabled: true
  settings:
    storageClass:
      exclude:
        - ".*-lun101-.*"
        - slow-lun103-c672a349
```

Исключение убирает и базовый StorageClass, и StorageClass с политиками для этого Datastore. StorageClass с политикой по его собственному имени параметр не исключает.

Чтобы задать StorageClass по умолчанию, используйте глобальный параметр [`global.defaultClusterStorageClass`](/products/kubernetes-platform/documentation/v1/reference/api/global.html#parameters-defaultclusterstorageclass).

### Настройка корневых дисков узлов

Чтобы разместить корневые диски узлов группы на определённом Datastore, укажите путь к нему относительно Datacenter в параметре [`datastore`](/modules/cloud-provider-vsphere/cr.html#vsphereinstanceclass-v1-spec-datastore) инстанс-класса. Размер диска задайте в параметре [`rootDiskSize`](/modules/cloud-provider-vsphere/cr.html#vsphereinstanceclass-v1-spec-rootdisksize). Если размер не задан, диск master-узлов и узлов типа `CloudPermanent` составляет 50 ГиБ, а диск узлов типа `CloudEphemeral` 20 ГиБ. Если указать размер меньше размера диска в шаблоне, создание виртуальной машины завершится ошибкой.

Пример группы узлов с отдельным Datastore и увеличенным корневым диском:

```yaml
nodeGroups:
- name: worker
  replicas: 2
  zones:
  - test-zone-1
  instanceClass:
    numCPUs: 4
    memory: 8192
    template: dev/golden_image
    mainNetwork: k8s-msk-178
    datastore: lun_1
    rootDiskSize: 50
```

### Настройка Datastore

Платформа создаёт StorageClass только для тех Datastore, которым назначен тег одной из зон, перечисленных в параметре [`zones`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-zones). Заказать PersistentVolume на Datastore без такого тега нельзя. Назначьте Datastore тег зоны того Cluster, хосты которого подключены к этому Datastore.

{% alert %}
Назначить теги Datastore можно также в vSphere Client, как описано в разделе [«Настройка Datastore с использованием vSphere Client»](authorization.html#настройка-datastore-с-использованием-vsphere-client). Ниже описана настройка с помощью `govc`.
{% endalert %}

{% alert level="warning" %}
Для динамического заказа PersistentVolume необходимо, чтобы Datastore был доступен на каждом хосте ESXi в зоне (shared datastore).
{% endalert %}

Назначьте теги. В примере ниже два Datastore размечаются для разных зон одного региона:

```shell
govc tags.attach -c k8s-region test-region /<DATACENTER_NAME>/datastore/<DATASTORE_NAME_1>
govc tags.attach -c k8s-zone test-zone-1 /<DATACENTER_NAME>/datastore/<DATASTORE_NAME_1>

govc tags.attach -c k8s-region test-region /<DATACENTER_NAME>/datastore/<DATASTORE_NAME_2>
govc tags.attach -c k8s-zone test-zone-2 /<DATACENTER_NAME>/datastore/<DATASTORE_NAME_2>
```

### Заказ томов с политикой хранения SPBM

Если в vSphere настроены политики хранения SPBM (Storage Policy Based Management), платформа обнаруживает их и дополнительно создаёт StorageClass для каждого сочетания Datastore и политики. Чтобы vSphere применила к тому политику, заказывайте PersistentVolume через StorageClass, в имени которого указана эта политика.

Имя базового StorageClass платформа формирует из имени Datastore. Если Datastore расположен в папке, имена папок добавляются в начало через дефис. Если в имени есть символы, кроме латинских букв и цифр, платформа приводит его к виду, допустимому в Kubernetes, и добавляет в конец хеш. Затем имя приводится к нижнему регистру. Например, для Datastore `lun_1` создаётся StorageClass `lun-1-e0cb9e0e`, а для Datastore `vsanDatastore` создаётся StorageClass `vsandatastore`.

Имя StorageClass с политикой состоит из имени базового StorageClass и имени политики. Имя политики приводится к нижнему регистру, пробелы в нём заменяются дефисами, а остальные символы, кроме латинских букв, цифр, дефиса и точки, удаляются. Например, для Datastore `lun_1` и политики `Gold Policy` создаётся StorageClass `lun-1-e0cb9e0e-gold-policy`.

Список StorageClass, созданных платформой, выводит команда:

```shell
d8 k get storageclass
```

Чтобы платформа обнаружила политики, учётной записи vSphere нужна привилегия `StorageProfile.View`. Она входит в [список необходимых привилегий](authorization.html#список-необходимых-привилегий), а создание роли описано в разделе [«Создание и назначение роли с использованием vSphere Client»](authorization.html#создание-и-назначение-роли-с-использованием-vsphere-client).

Модуль [`cloud-provider-vsphere`](/modules/cloud-provider-vsphere/) применяет политики к томам. Исключение составляет legacy-режим CSI-драйвера, в котором StorageClass с именами политик создаются, но политика к томам не применяется. StorageClass создаются для всех политик хранения vCenter, в том числе несовместимых с Datastore, и выбрать политики в настройках модуля нельзя.

### Назначение политики хранения виртуальным машинам узлов

Чтобы назначить политику хранения SPBM (Storage Policy Based Management) виртуальным машинам master-узлов и узлов типа `CloudPermanent`, задайте идентификатор политики в параметре [`storagePolicyID`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-storagepolicyid) ресурса VsphereClusterConfiguration. Параметр применяется к каталогу виртуальной машины на Datastore (VM home). Диски виртуальной машины платформа этой политикой не настраивает. Узлы типа `CloudEphemeral` этот параметр не используют.

1. В vSphere Client откройте «Menu» → «Policies and Profiles» → «VM Storage Policies» и выберите нужную политику.

1. Скопируйте идентификатор политики из адресной строки браузера. Найдите параметр `lvSelectedItemId` и скопируйте значение между `PbmRequirementStorageProfile:` и первым символом `%`.

   ![Список политик хранения](../../../../images/cloud-provider-vsphere/storage-policy-setup/vm-storage-policies.png)

   Идентификатор политики также выводит команда `govc`:

   ```shell
   govc storage.policy.ls "<POLICY_NAME>"
   ```

   Замените `<POLICY_NAME>` на имя политики из списка «VM Storage Policies», например `vSAN Default Storage Policy`.

1. Откройте конфигурацию кластера vSphere:

   ```shell
   d8 system edit provider-cluster-configuration
   ```

1. Задайте `storagePolicyID` на верхнем уровне ресурса VsphereClusterConfiguration:

   ```yaml
   storagePolicyID: <POLICY_ID>
   ```

   Замените `<POLICY_ID>` на скопированный идентификатор политики.

1. Сохраните конфигурацию и выполните `dhctl converge` в установочном контейнере Deckhouse Platform.

### Включение legacy-режима CSI-драйвера

По умолчанию CSI-драйвер заказывает тома на дисках CNS и поддерживает увеличение размера тома без отключения от узла (online resize). В legacy-режиме работает предыдущая версия драйвера с дисками FCD. В этом режиме увеличение размера без отключения тома недоступно, но платформа создаёт StorageClass для DatastoreCluster.

Чтобы включить legacy-режим, добавьте в настройки модуля `cloud-provider-vsphere` параметр [`compatibilityFlag`](/modules/cloud-provider-vsphere/configuration.html#parameters-storageclass-compatibilityflag) со значением `Legacy`:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: cloud-provider-vsphere
spec:
  version: 2
  enabled: true
  settings:
    storageClass:
      compatibilityFlag: Legacy
```

При смене режима платформа удаляет StorageClass, созданные для другой версии драйвера, и создаёт StorageClass для выбранной версии. Тома PersistentVolume при этом сохраняются, но каждый том обслуживает только та версия драйвера, которая его создала. Чтобы в кластере одновременно работали обе версии драйвера, например на время переноса томов, используйте значение `Migration`. В этом режиме StorageClass создаются только для версии драйвера по умолчанию. Все значения параметра приведены в описании [`compatibilityFlag`](/modules/cloud-provider-vsphere/configuration.html#parameters-storageclass-compatibilityflag).

### Увеличение размера PersistentVolumeClaim

Платформа поддерживает изменение размера PersistentVolume без отключения тома от узла (online resize), начиная с версии vSphere 7.0U2.

Чтобы увеличить том, измените запрошенный размер в PersistentVolumeClaim:

```shell
d8 k -n <NAMESPACE> patch pvc <PVC_NAME> -p '{"spec":{"resources":{"requests":{"storage":"2Gi"}}}}'
```

Дополнительные действия не требуются. Платформа расширяет том в vSphere, затем `kubelet` расширяет файловую систему на узле, к которому том подключён. Перезапускать рабочую нагрузку для этого не требуется.

Во время расширения в статусе PersistentVolumeClaim могут появляться условия состояния `Resizing` и `FileSystemResizePending`. После того как `kubelet` расширит файловую систему, оба условия удаляются, а параметр `status.capacity` содержит новый размер. Команда ниже выводит текущий размер тома и список условий состояния:

```shell
d8 k -n <NAMESPACE> get pvc <PVC_NAME> \
  -o jsonpath='{.status.capacity.storage}{"\n"}{range .status.conditions[*]}{.type}={.status} {end}'
```

Пример вывода после завершения расширения, когда в статусе не осталось условий состояния:

```console
2Gi
```

В legacy-режиме CSI-драйвера том расширяется, только когда он отключён от узла. Если том подключён, в событиях PersistentVolumeClaim появляются предупреждения `VolumeResizeFailed`, например с текстом `only supports offline expansion and volume is currently in-use`. События PersistentVolumeClaim выводит команда:

```shell
d8 k -n <NAMESPACE> get events --field-selector involvedObject.kind=PersistentVolumeClaim,involvedObject.name=<PVC_NAME>
```

Чтобы расширить том в legacy-режиме, выполните следующие действия:

1. Остановите рабочую нагрузку, которая использует PersistentVolumeClaim, например уменьшите число её реплик до нуля. Когда том отключится от узла, платформа расширит его в vSphere.

1. Дождитесь, когда в статусе PersistentVolumeClaim появится условие состояния `FileSystemResizePending`. Оно означает, что том в vSphere уже расширен, а файловая система ещё нет.

1. Запустите рабочую нагрузку снова. Когда том будет подключён к узлу, `kubelet` расширит файловую систему и удалит условия состояния `Resizing` и `FileSystemResizePending` из статуса.

### Просмотр томов в vSphere Client

Тома, заказанные через CSI, отображаются в vSphere Client. Откройте «Menu» → «Inventory» → «Hosts and Clusters», выберите объект Cluster, перейдите на вкладку «Monitor» и в разделе «Cloud Native Storage» выберите «Container Volumes». Для каждого тома приводятся имя, лейблы, Datastore, соответствие политике хранения («Compliance Status»), доступность («Health Status») и размер.

![Список CNS-томов](../../../../images/cloud-provider-vsphere/cns-volumes/container-volumes.png)

Имя тома в vSphere совпадает с именем PersistentVolume в кластере.

По значку слева от имени тома открывается панель с подробностями. На вкладке «Kubernetes objects» приводятся неймспейс, имя и лейблы PersistentVolumeClaim, а также рабочая нагрузка, которая использует том.

![Подробности CNS-тома](../../../../images/cloud-provider-vsphere/cns-volumes/container-volume-details.png)

## Балансировка нагрузки

Для публикации приложений используйте один из способов балансировки:

- Подключите внешний балансировщик, чтобы направлять входящие запросы на фронтенд-узлы кластера.
- Настройте MetalLB, чтобы выделять IP-адреса сервисам с типом `LoadBalancer` из заданного диапазона и анонсировать их по L2 или BGP.
- Настройте интеграцию с NSX-T, чтобы платформа создавала балансировщики для сервисов с типом `LoadBalancer` в NSX-T. Для этого подготовьте пул IP-адресов и шлюз Tier-1.

### Подключение внешнего балансировщика

Чтобы подключить к кластеру внешний балансировщик, выполните следующие действия:

1. Получите список фронтенд-узлов и их адресов:

   ```shell
   d8 k get nodes -l node.deckhouse.io/group=<FRONTEND_NODE_GROUP> -o wide
   ```

   Замените `<FRONTEND_NODE_GROUP>` именем группы, в которую входят фронтенд-узлы.

1. Убедитесь, что балансировщик может обращаться к указанным адресам фронтенд-узлов через сеть vSphere. Сеть должна разрешать и обратный трафик от узлов к балансировщику.

1. Добавьте адреса фронтенд-узлов в пул балансировщика. Настройте слушатель, проверки доступности и внешний адрес по документации используемого балансировщика.

1. Настройте точку входа в кластер в модуле [`ingress-nginx`](/modules/ingress-nginx/). Ingress-контроллер принимает трафик, который пересылает внешний балансировщик. Настройка описана в разделе [«ALB средствами Ingress NGINX Controller»](../../../configuration/network/ingress/alb/nginx.html).

1. Отправьте запрос через балансировщик и проверьте, что соответствующий ресурс Ingress получает трафик.

### Балансировка средствами MetalLB

Если внешнего балансировщика нет, используйте MetalLB. Он назначает адреса сервисам с типом `LoadBalancer` и работает в режимах L2 и BGP. Требования к сети, доступность режимов в редакциях и настройка описаны в разделе [«Балансировка средствами MetalLB»](../../../configuration/network/ingress/nlb/metallb.html).

Для режима BGP подготовьте:

- отдельную сеть с DHCP, через которую фронтенд-узлы обмениваются трафиком с BGP-роутерами;
- второй сетевой интерфейс у фронтенд-узлов, подключённый к этой отдельной сети, как описано в разделе [«Подключение узлов к дополнительным сетям»](#подключение-узлов-к-дополнительным-сетям);
- IP-адреса BGP-роутеров, номер автономной системы (ASN) роутеров и номер ASN кластера, а также диапазон адресов, который анонсирует кластер.

### Балансировка средствами NSX-T

Deckhouse Platform настраивает балансировщики NSX-T для сервисов с типом `LoadBalancer` и выделяет им адреса из пула NSX-T. Для настройки подготовьте адрес NSX-T, учётную запись с доступом к его API, имя существующего пула IP-адресов и путь к существующему шлюзу Tier-1.

В примере сервис публикует веб-приложение на порту `80` и направляет запросы на порт `8080` приложения. Приложение должно быть запущено в кластере и иметь лейбл `app`, по которому сервис выберет его рабочую нагрузку.

1. Откройте для редактирования [VsphereClusterConfiguration](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration):

   ```shell
   d8 system edit provider-cluster-configuration
   ```

1. Добавьте секцию [`nsxt`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nsxt) на верхнем уровне VsphereClusterConfiguration:

   ```yaml
   nsxt:
     host: <NSXT_HOST>
     user: <NSXT_USERNAME>
     password: <NSXT_PASSWORD>
     defaultIpPoolName: <IP_POOL_NAME>
     tier1GatewayPath: <TIER1_GATEWAY_PATH>
     caBundle: |
       -----BEGIN CERTIFICATE-----
       <CA_CERTIFICATE_CHAIN_IN_PEM_FORMAT>
       -----END CERTIFICATE-----
   ```

   Замените плейсхолдеры значениями из инфраструктуры:

   - вместо `<NSXT_HOST>` укажите адрес сервера NSX-T в параметре [`host`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nsxt-host);
   - вместо `<NSXT_USERNAME>` и `<NSXT_PASSWORD>` укажите учётные данные NSX-T в параметрах [`user`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nsxt-user) и [`password`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nsxt-password);
   - вместо `<IP_POOL_NAME>` укажите имя пула IP-адресов в параметре [`defaultIpPoolName`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nsxt-defaultippoolname);
   - вместо `<TIER1_GATEWAY_PATH>` укажите путь к шлюзу Tier-1 в параметре [`tier1GatewayPath`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nsxt-tier1gatewaypath), например `/infra/tier-1s/k8s-tier1`;
   - вместо `<CA_CERTIFICATE_CHAIN_IN_PEM_FORMAT>` укажите цепочку сертификатов центра сертификации в формате PEM в параметре [`caBundle`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nsxt-cabundle).

   Если сертификат NSX-T подписан общедоступным центром сертификации и проходит системную проверку, не задавайте `caBundle`.
   Чтобы отключить проверку сертификата, используйте [`insecureFlag`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nsxt-insecureflag) со значением `true` вместо `caBundle`.
   Одновременное задание непустого `caBundle` и `insecureFlag: true` платформа отклоняет.

1. Сохраните изменения и дождитесь перехода модуля в состояние `Ready`:

   ```shell
   d8 k get module cloud-provider-vsphere
   ```

Пример манифеста Service:

```yaml
apiVersion: v1
kind: Service
metadata:
  name: web-loadbalancer
  namespace: <APPLICATION_NAMESPACE>
spec:
  type: LoadBalancer
  selector:
    app: <APPLICATION_LABEL>
  ports:
    - name: http
      port: 80
      targetPort: 8080
      protocol: TCP
```

Замените `<APPLICATION_NAMESPACE>` неймспейсом приложения, а `<APPLICATION_LABEL>` значением лейбла `app` его рабочей нагрузки. Убедитесь, что приложение принимает HTTP-запросы на порту `8080`, или измените `targetPort` на его порт.

1. Сохраните манифест в файл `loadbalancer-service.yaml`, создайте сервис и проверьте выделенный адрес:

   ```shell
   d8 k apply -f loadbalancer-service.yaml
   d8 k -n <APPLICATION_NAMESPACE> get service web-loadbalancer
   ```

   Дождитесь появления IP-адреса в колонке `EXTERNAL-IP`. Для сервиса из примера платформа использует пул из параметра [`defaultIpPoolName`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nsxt-defaultippoolname), поскольку в манифесте не задана аннотация `loadbalancer.vmware.io/class`.

1. Проверьте доступ к приложению из сети, в которой доступен выделенный адрес:

   ```shell
   curl http://<LOAD_BALANCER_IP>/
   ```

   Замените `<LOAD_BALANCER_IP>` адресом из колонки `EXTERNAL-IP`. В ответ должен прийти HTTP-ответ приложения.

## CSI

Подсистема хранения по умолчанию использует CNS-диски с возможностью изменения их размера на лету. Но также поддерживается работа и в legacy-режиме с использованием FCD-дисков. Поведение подсистемы устанавливается с помощью [параметра `compatibilityFlag`](/modules/cloud-provider-vsphere/configuration.html#parameters-storageclass-compatibilityflag).

## Важная информация об увеличении размера PVC

Из-за [особенностей](https://github.com/kubernetes-csi/external-resizer/issues/44) работы volume-resizer CSI и vSphere API, после увеличения размера PVC нужно сделать следующее:

1. На узле, где находится под, выполните команду `d8 k cordon <имя_узла>`.
1. Удалите под.
1. Убедитесь, что изменение размера прошло успешно. В объекте PVC *не будет* condition `Resizing`.
   > Состояние `FileSystemResizePending` не является проблемой.
1. На узле, где находится под, выполните команду `d8 k uncordon <имя_узла>`.

## Настройка Datastore

{% alert %}
Pазметку **Datastore** также можно сделать через **vSphere Client** по инструкции [«Настройка через vSphere Client»](authorization.html#настройка-datastore-с-использованием-vsphere-client). Ниже описана настройка через **`govc`**.
{% endalert %}

Для корректной работы PersistentVolume необходимо, чтобы datastore был доступен на всех ESXi.

Назначьте теги:

```shell
govc tags.attach -c k8s-region test-region /<DatacenterName>/datastore/<DatastoreName1>
govc tags.attach -c k8s-zone test-zone-1 /<DatacenterName>/datastore/<DatastoreName1>

govc tags.attach -c k8s-region test-region /<DatacenterName>/datastore/<DatastoreName2>
govc tags.attach -c k8s-zone test-zone-2 /<DatacenterName>/datastore/<DatastoreName2>
```
