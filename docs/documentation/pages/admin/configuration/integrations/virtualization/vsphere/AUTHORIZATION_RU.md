---
title: Подключение и авторизация в VMware vSphere
permalink: ru/admin/integrations/virtualization/vsphere/authorization.html
lang: ru
---

## Требования к окружению

Для корректной работы Deckhouse Platform с VMware vSphere необходимы:

- Доступ к vCenter;
- Пользователь с необходимым набором привилегий;
- Созданные теги и категории тегов в vSphere;
- Сети с доступом к vCenter и хранилищу образов контейнеров;
- Datastore, доступные всем используемым хостам ESXi;
- Версия vSphere `7.x` или `8.x` с поддержкой механизма [`Online volume expansion`](https://github.com/kubernetes-sigs/vsphere-csi-driver/blob/v2.3.0/docs/book/features/volume_expansion.md#vsphere-csi-driver---volume-expansion);
- vCenter, доступный изнутри кластера с [master-узлов](../../../../glossary.html#master-node);
- Созданный Datacenter, в котором должны быть настроены следующие объекты:
  1. VirtualMachine template:
     - [Образ виртуальной машины](../../../../glossary.html#vm-image) должен использовать `Virtual machines with hardware version 15 or later`. Эта версия необходима для изменения размера томов без отключения от узла (online resize).
     - В образе должны быть установлены пакеты `open-vm-tools` и `cloud-init`. Для версии `cloud-init` ниже 21.3 дополнительно установите [`cloud-init-vmware-guestinfo`](https://github.com/vmware-archive/cloud-init-vmware-guestinfo#installation).
  1. Network:
     - Сеть должна быть доступна на всех ESXi, на которых планируется создание виртуальных машин.
  1. Datastore (один или несколько):
     - Datastore должен быть подключён ко всем ESXi, на которых планируется создание виртуальных машин.
     - На Datastore должен быть назначен тег из категории, указанной в параметре [`zoneTagCategory`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-zonetagcategory) (по умолчанию `k8s-zone`). Этот тег определяет зону.
     - Все Cluster в пределах одной зоны должны иметь доступ ко всем Datastore с той же зоной.
  1. Cluster:
     - В Cluster должны быть добавлены все используемые ESXi.
     - На Cluster должен быть назначен тег из категории, указанной в параметре [`zoneTagCategory`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-zonetagcategory) (по умолчанию `k8s-zone`). Этот тег определяет зону.
     - В Cluster должен быть включён планировщик Distributed Resource Scheduler (DRS). Как проверить и включить DRS, описано в разделе [«Включение DRS с использованием vSphere Client»](#включение-drs-с-использованием-vsphere-client).
  1. Folder для создаваемых виртуальных машин:
     - Создавать директорию заранее не нужно, установщик создаёт её по пути из параметра [`vmFolderPath`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-vmfolderpath). Родительские директории из этого пути должны существовать, установщик их не создаёт.
     - Если директория уже существует, задайте [`vmFolderExists: true`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-vmfolderexists), иначе установка завершится ошибкой `The name '<FOLDER>' already exists`.
     - В одной директории нельзя разместить более одного кластера Deckhouse Platform.
  1. Role:
     - Роль должна содержать необходимый [набор привилегий](/modules/cloud-provider-vsphere/environment.html#список-необходимых-привилегий).
  1. User:
     - Пользователю должна быть назначена роль, указанная в предыдущем пункте.
- На созданный Datacenter должен быть назначен тег из категории, указанной в параметре [`regionTagCategory`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-regiontagcategory) (по умолчанию `k8s-region`). Этот тег определяет регион.

## Шаблон виртуальной машины

Deckhouse Platform создаёт виртуальные машины узлов клонированием подготовленного шаблона.

### Требования к образу виртуальной машины

Чтобы создать шаблон виртуальной машины (Template), используйте готовый облачный образ или OVA-файл от поставщика операционной системы (ОС):

- [Ubuntu](https://cloud-images.ubuntu.com/)
- [Debian](https://cloud.debian.org/images/cloud/)
- [CentOS](https://cloud.centos.org/)
- [Rocky Linux](https://rockylinux.org/alternative-images/) (раздел «Generic Cloud / OpenStack»)

{% alert %}
Если готового облачного образа нет, запросите образ или OVA-файл у поставщика ОС.
{% endalert %}

{% alert level="warning" %}
Провайдер поддерживает работу только с одним диском в шаблоне виртуальной машины. Убедитесь, что шаблон содержит только один диск.
{% endalert %}

### Подготовка образа виртуальной машины

DP использует `cloud-init` для настройки виртуальной машины после запуска.

{% alert level="warning" %}
Отключите VMware Guest OS Customization (а также любые механизмы vApp/OS customization, если они применимы в вашей схеме) для шаблона и виртуальных машин кластера в vSphere. Deckhouse Platform выполняет первичную настройку узлов через `cloud-init` (источник данных VMware GuestInfo). Включённая настройка гостевой ОС может конфликтовать с `cloud-init` и приводить к некорректной инициализации узла.
{% endalert %}

Чтобы подготовить `cloud-init` и образ виртуальной машины, выполните следующие действия:

1. Установите необходимые пакеты:

   Для Ubuntu или Debian установите пакеты из репозитория дистрибутива:

   ```shell
   sudo apt-get update
   sudo apt-get install -y open-vm-tools cloud-init
   ```

   Для версии `cloud-init` ниже 21.3 дополнительно установите источник данных [VMware GuestInfo](https://github.com/vmware-archive/cloud-init-vmware-guestinfo#installation).
   В версии 21.3 и выше он входит в состав `cloud-init`.

1. Убедитесь, что настройка `datasource_list` в `/etc/cloud/cloud.cfg` или `/etc/cloud/cloud.cfg.d/` не исключает источник данных VMware. Для `cloud-init` версии 21.3 и выше он называется `VMware`, для более ранних версий с отдельно установленным источником данных используется `VMwareGuestInfo`.

1. Убедитесь, что в файле `/etc/cloud/cloud.cfg` указан параметр `system_info.default_user`. Он необходим для добавления SSH-ключа при запуске виртуальной машины.

1. Перед созданием шаблона виртуальной машины сбросьте идентификаторы и состояние `cloud-init`, используя следующие команды:

   ```shell
   sudo truncate -s 0 /etc/machine-id
   sudo ln -sf /etc/machine-id /var/lib/dbus/machine-id
   ```

1. Очистите логи событий `cloud-init`:

   ```shell
   sudo cloud-init clean --logs --seed
   ```

На тестовой виртуальной машине, созданной из подготовленного образа, проверьте завершение первичной настройки:

```shell
cloud-init status --wait
```

При успешном завершении команда выводит `status: done`.

{% alert %}
Отдельный диск `kubernetes-data`, который платформа создаёт для каждого master-узла, имеет тип `eagerZeroedThick`. Тип дисков виртуальных машин может изменить политика хранения VM Storage Policy, настроенная в vSphere.
Типы виртуальных дисков описаны в разделе [«About Virtual Disk Provisioning Policies»](https://techdocs.broadcom.com/us/en/vmware-cis/vsphere/vsphere/8-0/vsphere-single-host-management-vmware-host-client-8-0/virtual-machine-management-with-the-vsphere-host-client-vSphereSingleHostManagementVMwareHostClient/configuring-virtual-machines-in-the-vsphere-host-client-vSphereSingleHostManagementVMwareHostClient/virtual-disk-configuration-vSphereSingleHostManagementVMwareHostClient/about-virtual-disk-provisioning-policies-vSphereSingleHostManagementVMwareHostClient.html) документации VMware.
{% endalert %}

{% alert %}
Сетевую конфигурацию master-узлов, а также узлов типа `CloudPermanent` со статическими адресами платформа задаёт для интерфейса с именем `ens192`. Дополнительные интерфейсы master-узлов настраиваются под именами `ens224`, `ens256` и так далее. Убедитесь, что в образе ОС сетевые интерфейсы получают такие имена.
{% endalert %}

### Подготовка шаблона в vSphere Client

После подготовки образа выполните в vSphere Client следующие действия:

1. Импортируйте образ операционной системы. Выберите Datacenter или Cluster, откройте «ACTIONS» → «Deploy OVF Template...» и укажите OVA-файл вендора.

   ![Подготовка шаблона, шаг 1](../../../../images/cloud-provider-vsphere/vm-template-setup/deploy-ovf-template.png)

1. Проверьте параметры полученной виртуальной машины. Строка «Compatibility» в панели «VM Hardware» на вкладке «Summary» содержит версию оборудования. Там же перечислены подключённые устройства. Требуются версия 15 или выше и один диск.

   ![Подготовка шаблона, шаг 2](../../../../images/cloud-provider-vsphere/vm-template-setup/vm-hardware-compatibility.png)

1. Если версия оборудования ниже 15, повысьте её. Выключите виртуальную машину и откройте «ACTIONS» → «Compatibility» → «Upgrade VM Compatibility...». Для включённой машины этот пункт недоступен. Запланировать повышение версии на следующее выключение можно пунктом «Schedule VM Compatibility Upgrade...».

   ![Подготовка шаблона, шаг 3](../../../../images/cloud-provider-vsphere/vm-template-setup/upgrade-vm-compatibility.png)

1. Преобразуйте виртуальную машину в шаблон. Откройте «ACTIONS» → «Template» → «Convert to Template». В параметре `template` можно указать как шаблон, так и выключенную виртуальную машину.

   ![Подготовка шаблона, шаг 4](../../../../images/cloud-provider-vsphere/vm-template-setup/convert-to-template.png)

### Замена образа ОС

Deckhouse Platform создаёт узлы клонированием шаблона виртуальной машины. Шаблон содержит образ ОС и подготовленное окружение, поэтому для перехода на другую ОС требуется новый шаблон.

Чтобы заменить образ ОС узлов, выполните следующие действия:

1. Подготовьте новый шаблон по инструкции [«Подготовка шаблона в vSphere Client»](#подготовка-шаблона-в-vsphere-client). Задайте ему имя, которое отличается от имени прежнего шаблона, например `ubuntu-24-04-new`.

1. Укажите путь к новому шаблону относительно Datacenter в конфигурации нужной группы узлов:

   | Тип узлов | Ресурс | Параметр |
   | --- | --- | --- |
   | `CloudEphemeral` | VsphereInstanceClass, на который ссылается NodeGroup | [`spec.template`](/modules/cloud-provider-vsphere/cr.html#vsphereinstanceclass-v1-spec-template) |
   | Master-узлы | VsphereClusterConfiguration | [`masterNodeGroup.instanceClass.template`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-masternodegroup-instanceclass-template) |
   | `CloudPermanent` | VsphereClusterConfiguration | [`nodeGroups[].instanceClass.template`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nodegroups-instanceclass-template) |

1. Примените изменения и проверьте завершение замены по инструкции [«Как заменить образ ОС в облачном кластере?»](../../../../faq.html#как-заменить-образ-ос-в-облачном-кластере). После изменения `template` в VsphereInstanceClass платформа автоматически пересоздаёт узлы типа `CloudEphemeral`. Для пересоздания master-узлов и узлов типа `CloudPermanent` запустите `dhctl converge`, выполнив предварительные действия из этой инструкции.

## Подключение к vCenter

Для создания узлов и управления ресурсами vSphere платформа использует учётную запись vCenter. Настройте подключение в ресурсе [VsphereClusterConfiguration](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration):

1. Подготовьте учётную запись vCenter и [назначьте ей роль](#создание-и-назначение-роли-с-использованием-vsphere-client) с необходимыми привилегиями.

1. Откройте настройки подключения. Для нового облачного кластера добавьте секцию `provider` в VsphereClusterConfiguration в файле конфигурации установки. Для существующего облачного кластера откройте VsphereClusterConfiguration командой:

   ```shell
   d8 system edit provider-cluster-configuration
   ```

1. Задайте адрес vCenter и учётные данные в параметрах [`provider.server`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-provider-server), [`provider.username`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-provider-username) и [`provider.password`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-provider-password) в VsphereClusterConfiguration:

   ```yaml
   provider:
     server: "<VCENTER_FQDN>"
     username: "<USERNAME>@<DOMAIN>"
     password: "<PASSWORD>"
   ```

   Вместо `<VCENTER_FQDN>` укажите доменное имя vCenter, а вместо `<USERNAME>`, `<DOMAIN>` и `<PASSWORD>` укажите имя пользователя, домен учётной записи vCenter и её пароль.

   {% alert level="warning" %}
   Обязательно указывайте имя пользователя вместе с доменом, например `username@vsphere.local`.
   {% endalert %}

1. Настройте проверку сертификата до сохранения изменений. Если сертификат vCenter подписан собственным или корпоративным центром сертификации, добавьте его цепочку по инструкции [«Проверка TLS-сертификата vCenter»](#проверка-tls-сертификата-vcenter). Сохраните конфигурацию. При подготовке нового облачного кластера используйте этот файл при установке, а в существующем кластере модуль обработает сохранённые настройки подключения.

1. Проверьте готовность модуля после изменения настроек в существующем кластере:

   ```shell
   d8 k get module cloud-provider-vsphere -o wide
   ```

   Дождитесь перехода модуля в состояние `Ready`.

## Проверка TLS-сертификата vCenter

Deckhouse Platform подключается к vCenter по TLS и проверяет его сертификат. Если сертификат vCenter выпущен собственным или корпоративным центром сертификации, передайте цепочку сертификатов этого центра в параметре [`provider.caBundle`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-provider-cabundle). Проверка сертификата при этом остаётся включённой.

Цепочку укажите в формате PEM. Этот параметр используют и установщик при создании master-узлов и узлов типа `CloudPermanent`, и компоненты платформы в кластере.

Фрагмент VsphereClusterConfiguration:

```yaml
apiVersion: deckhouse.io/v1
kind: VsphereClusterConfiguration
layout: Standard
provider:
  server: '<SERVER>'
  username: '<USERNAME>@<DOMAIN>'
  password: '<PASSWORD>'
  caBundle: |
    -----BEGIN CERTIFICATE-----
    <CA_CERTIFICATE_CHAIN_IN_PEM_FORMAT>
    -----END CERTIFICATE-----
```

Параметр [`provider.insecure: true`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-provider-insecure) отключает проверку сертификата vCenter. Не задавайте `caBundle` и `insecure: true` одновременно, такую конфигурацию Deckhouse Platform отклонит.

Для подключения к NSX-T цепочку сертификатов задайте в параметре [`nsxt.caBundle`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nsxt-cabundle) ресурса VsphereClusterConfiguration. Проверку сертификата NSX-T отключает параметр [`nsxt.insecureFlag: true`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nsxt-insecureflag). Не задавайте `nsxt.caBundle` и `nsxt.insecureFlag: true` одновременно, такую конфигурацию Deckhouse Platform отклонит.

{% alert level="warning" %}
Модуль [`csi-vsphere`](/modules/csi-vsphere/) не поддерживает параметр `caBundle` и подключается к vCenter только с проверкой сертификата по системным центрам сертификации либо с параметром [`insecure`](/modules/csi-vsphere/configuration.html#parameters-insecure).
{% endalert %}

## Конфигурация vSphere

Для создания узлов платформе нужны теги региона и зон, доступные в этих зонах Datastore, включённый планировщик DRS и учётная запись с необходимыми привилегиями. Настройте окружение с помощью vSphere Client или CLI-утилиты `govc`, используя соответствующие инструкции ниже.

### Создание тегов и категорий тегов с использованием vSphere Client

В VMware vSphere нет понятий «регион» и «зона». Платформа считает регионом объект Datacenter, а зоной объект Cluster и находит их по назначенным тегам.

1. Откройте vSphere Client и перейдите в «Menu» → «Tags & Custom Attributes» → «Tags».

   ![Создание тегов и категорий тегов, шаг 1](../../../../images/cloud-provider-vsphere/tags-categories-setup/menu-tags-and-custom-attributes.png)

1. Откройте вкладку «Categories» и нажмите «NEW». Создайте категорию для регионов, например `k8s-region`. Установите значение «One tag» для параметра «Tags Per Object» и задайте связываемые типы, включая Datacenter.

   ![Создание тегов и категорий тегов, шаг 2](../../../../images/cloud-provider-vsphere/tags-categories-setup/create-category-region.png)

1. Создайте вторую категорию для зон, например `k8s-zone`, с типами объектов Host, Cluster и Datastore. Если Datastore используется в нескольких зонах, выберите «Many tags» для параметра «Tags Per Object», чтобы назначить ему теги всех этих зон.

   ![Создание тегов и категорий тегов, шаг 3](../../../../images/cloud-provider-vsphere/tags-categories-setup/create-category-zone.png)

1. Перейдите на вкладку «Tags» и создайте минимум по одному тегу в категории региона и в категории зон (например, `test-region`, `test-zone-1`).

   ![Создание тегов и категорий тегов, шаг 4](../../../../images/cloud-provider-vsphere/tags-categories-setup/tags-list.png)

1. Во вкладке «Inventory» выберите целевой Datacenter, перейдите в панель «Summary», откройте «Actions» → «Tags & Custom Attributes» → «Assign Tag» и назначьте тег региона.
   Таким же образом назначьте тег зоны каждому Cluster, в котором будут создаваться узлы.

   ![Создание тегов и категорий тегов, шаг 5.1](../../../../images/cloud-provider-vsphere/tags-categories-setup/datacenter-actions-assign-tag.png)
   ![Создание тегов и категорий тегов, шаг 5.2](../../../../images/cloud-provider-vsphere/tags-categories-setup/assign-tag-to-datacenter.png)

### Включение DRS с использованием vSphere Client

Работа платформы в Cluster без DRS (Distributed Resource Scheduler) не поддерживается. При создании master-узлов, узлов типа `CloudPermanent` и узлов типа `CloudEphemeral` под управлением Cluster API (CAPI) платформа не указывает хост ESXi, и хост внутри Cluster выбирает vSphere.

Чтобы проверить и включить DRS, выполните следующие действия для каждого Cluster, которому назначен тег зоны:

1. Откройте «Menu» → «Inventory» → «Hosts and Clusters» и выберите объект Cluster.

1. Перейдите на вкладку «Configure» и в разделе «Services» выберите «vSphere DRS». В правой части окна указано, включён ли DRS.

1. Если DRS выключен, нажмите «EDIT...», включите переключатель «vSphere DRS» и нажмите «OK».

### Настройка Datastore с использованием vSphere Client

{% alert level="warning" %}
Для динамического заказа PersistentVolume необходимо, чтобы Datastore был доступен на каждом хосте ESXi в зоне (shared datastore).
{% endalert %}

Во вкладке «Inventory» выберите Datastore, перейдите в панель «Summary», затем откройте меню «Actions» → «Tags & Custom Attributes» → «Assign Tag». Назначьте Datastore тег региона того Datacenter, в котором он расположен, и тег зоны того Cluster, хосты которого подключены к этому Datastore. Если Datastore подключён к хостам нескольких Cluster, назначьте ему теги всех этих зон.

![Создание тегов и категорий тегов, шаг 6](../../../../images/cloud-provider-vsphere/tags-categories-setup/assign-tags-to-datastore.png)

Чтобы убедиться, что Datastore подключён ко всем хостам ESXi зоны, откройте «Menu» → «Inventory» → «Storage», выберите Datastore и перейдите на вкладку «Hosts». В списке приводятся хосты, которым Datastore доступен.

![Проверка доступности Datastore](../../../../images/cloud-provider-vsphere/datastore-setup/datastore-hosts.png)

### Создание директории для виртуальных машин с использованием vSphere Client

Установщик создаёт директорию для виртуальных машин по пути из параметра [`vmFolderPath`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-vmfolderpath). Если директория уже существует, задайте [`vmFolderExists: true`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-vmfolderexists). Установщик создаёт только последнюю директорию пути, поэтому родительские директории, например `dev` для пути `dev/test`, создайте заранее.

Чтобы создать директорию заранее, откройте «Menu» → «Inventory» → «Hosts and Clusters», выберите в списке объект Datacenter, затем откройте «ACTIONS» → «New Folder» → «New VM and Template Folder...» и задайте имя.

![Создание директории для виртуальных машин](../../../../images/cloud-provider-vsphere/vm-folder-setup/new-vm-and-template-folder.png)

### Создание пула ресурсов с использованием vSphere Client

В каждой зоне установщик создаёт пул ресурсов с именем из параметра [`cloud.prefix`](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#clusterconfiguration-cloud-prefix) ресурса ClusterConfiguration. Если задан параметр [`baseResourcePool`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-baseresourcepool), пул создаётся внутри указанного в нём пула. Родительский пул должен существовать, установщик его не создаёт. То же относится к пулу из параметра [`resourcePool`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-nodegroups-instanceclass-resourcepool) в описании группы узлов.

Чтобы создать пул, откройте «Menu» → «Inventory» → «Hosts and Clusters», выберите в списке объект Cluster, затем откройте «ACTIONS» → «New Resource Pool...» и задайте имя.

![Создание пула ресурсов](../../../../images/cloud-provider-vsphere/resource-pool-setup/new-resource-pool.png)

Со значением [`useNestedResourcePool: false`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-usenestedresourcepool) установщик не создаёт вложенный пул. Виртуальные машины размещаются в пуле из параметра `resourcePool`. Если этот параметр не задан, машины размещаются в корневом пуле Cluster.

### Создание и назначение роли с использованием vSphere Client

Создайте роль для учётной записи Deckhouse Platform и назначьте её на корневом объекте vCenter.

1. Откройте «Menu» → «Administration». Откроется отдельная страница управления vCenter, на которой в левой панели в разделе «Access Control» находится пункт «Roles».

   ![Создание и назначение роли, шаг 1](../../../../images/cloud-provider-vsphere/role-setup/access-control-roles.png)

1. Нажмите «NEW», введите имя роли (например, `deckhouse`) и добавьте привилегии из [списка](/modules/cloud-provider-vsphere/environment.html#список-необходимых-привилегий).

   ![Создание и назначение роли, шаг 2](../../../../images/cloud-provider-vsphere/role-setup/new-role-privileges.png)

1. Назначьте роль для учётной записи Deckhouse Platform. На вкладке «Menu» → «Administration» → «Access Control» → «Global Permissions» нажмите «ADD», выберите пользователя и роль `deckhouse`, затем включите «Propagate to children».

   ![Создание и назначение роли, шаг 3](../../../../images/cloud-provider-vsphere/role-setup/add-global-permission.png)

### Установка govc

Для дальнейшей настройки vSphere потребуется CLI-утилита [govc](https://github.com/vmware/govmomi/tree/master/govc#installation).

После установки задайте переменные окружения для работы с vCenter.

{% alert level="warning" %}
Обязательно указывайте имя пользователя вместе с доменом, например `username@vsphere.local`.
{% endalert %}

```shell
export GOVC_URL="https://<VCENTER_FQDN>"
export GOVC_USERNAME="<USERNAME>@<DOMAIN>"
export GOVC_PASSWORD="<PASSWORD>"
export GOVC_INSECURE=1
```

### Создание тегов и категорий тегов с использованием govc

В VMware vSphere нет понятий «регион» и «зона». Платформа считает регионом объект Datacenter, а зоной объект Cluster и находит их по назначенным тегам.

Создайте категории тегов с помощью команд:

```shell
govc tags.category.create -d "Kubernetes Region" k8s-region
govc tags.category.create -m -d "Kubernetes Zone" k8s-zone
```

Создайте теги в каждой категории. Если вы планируете использовать несколько «зон» (Cluster), создайте тег для каждой из них:

```shell
govc tags.create -d "Kubernetes Region" -c k8s-region test-region
govc tags.create -d "Kubernetes Zone Test 1" -c k8s-zone test-zone-1
govc tags.create -d "Kubernetes Zone Test 2" -c k8s-zone test-zone-2
```

Назначьте тег «региона» на Datacenter:

```shell
govc tags.attach -c k8s-region test-region "/<DATACENTER_NAME>"
```

Назначьте теги «зон» на объекты Cluster:

```shell
govc tags.attach -c k8s-zone test-zone-1 "/<DATACENTER_NAME>/host/<CLUSTER_NAME_1>"
govc tags.attach -c k8s-zone test-zone-2 "/<DATACENTER_NAME>/host/<CLUSTER_NAME_2>"
```

### Включение DRS с использованием govc

Включите DRS в каждом Cluster, которому назначен тег зоны:

```shell
govc cluster.change -drs-enabled=true "/<DATACENTER_NAME>/host/<CLUSTER_NAME>"
```

### Настройка Datastore с использованием govc

{% alert level="warning" %}
Для динамического заказа PersistentVolume необходимо, чтобы Datastore был доступен на каждом хосте ESXi в зоне (shared datastore).
{% endalert %}

Для автоматического создания StorageClass в кластере Kubernetes назначьте созданные ранее теги «региона» и «зоны» на объекты Datastore:

```shell
govc tags.attach -c k8s-region test-region "/<DATACENTER_NAME>/datastore/<DATASTORE_NAME_1>"
govc tags.attach -c k8s-zone test-zone-1 "/<DATACENTER_NAME>/datastore/<DATASTORE_NAME_1>"

govc tags.attach -c k8s-region test-region "/<DATACENTER_NAME>/datastore/<DATASTORE_NAME_2>"
govc tags.attach -c k8s-zone test-zone-2 "/<DATACENTER_NAME>/datastore/<DATASTORE_NAME_2>"
```

### Создание и назначение роли с использованием govc

{% alert %}
Ввиду разнообразия подключаемых к vSphere SSO-провайдеров шаги по созданию пользователя в данной статье не рассматриваются.

Роль, которую предлагается создать далее, включает в себя привилегии из раздела [«Список необходимых привилегий»](#список-необходимых-привилегий). При необходимости более точного разграничения прав обратитесь в техподдержку Deckhouse Platform.
{% endalert %}

Создайте роль с необходимыми привилегиями:

{% offtopic title="Команда govc для создания роли" %}

```shell
govc role.create deckhouse \
   Cns.Searchable \
   Datastore.AllocateSpace Datastore.Browse Datastore.FileManagement \
   Folder.Create Folder.Delete Folder.Move Folder.Rename \
   Global.GlobalTag Global.SystemTag \
   InventoryService.Tagging.AttachTag InventoryService.Tagging.CreateCategory \
   InventoryService.Tagging.CreateTag InventoryService.Tagging.DeleteCategory \
   InventoryService.Tagging.DeleteTag InventoryService.Tagging.EditCategory \
   InventoryService.Tagging.EditTag InventoryService.Tagging.ModifyUsedByForCategory \
   InventoryService.Tagging.ModifyUsedByForTag InventoryService.Tagging.ObjectAttachable \
   Network.Assign \
   Resource.AssignVMToPool Resource.CreatePool Resource.DeletePool Resource.EditPool Resource.RenamePool \
   StorageProfile.View \
   System.Anonymous System.Read System.View \
   VApp.ApplicationConfig VApp.AssignResourcePool VApp.AssignVM VApp.Create VApp.Delete \
   VApp.ExtractOvfEnvironment VApp.Import VApp.InstanceConfig VApp.PowerOff VApp.PowerOn VApp.ResourceConfig \
   VirtualMachine.Config.AddExistingDisk VirtualMachine.Config.AddNewDisk VirtualMachine.Config.AddRemoveDevice \
   VirtualMachine.Config.AdvancedConfig VirtualMachine.Config.Annotation VirtualMachine.Config.CPUCount \
   VirtualMachine.Config.ChangeTracking VirtualMachine.Config.DiskExtend VirtualMachine.Config.DiskLease \
   VirtualMachine.Config.EditDevice VirtualMachine.Config.ManagedBy VirtualMachine.Config.Memory \
   VirtualMachine.Config.QueryUnownedFiles VirtualMachine.Config.RawDevice VirtualMachine.Config.ReloadFromPath \
   VirtualMachine.Config.RemoveDisk VirtualMachine.Config.Rename VirtualMachine.Config.ResetGuestInfo \
   VirtualMachine.Config.Resource VirtualMachine.Config.Settings VirtualMachine.Config.SwapPlacement \
   VirtualMachine.Config.UpgradeVirtualHardware \
   VirtualMachine.GuestOperations.Query \
   VirtualMachine.Interact.AnswerQuestion VirtualMachine.Interact.DeviceConnection \
   VirtualMachine.Interact.GuestControl VirtualMachine.Interact.PowerOff VirtualMachine.Interact.PowerOn \
   VirtualMachine.Interact.Reset VirtualMachine.Interact.SetCDMedia VirtualMachine.Interact.ToolsInstall \
   VirtualMachine.Inventory.Create VirtualMachine.Inventory.CreateFromExisting VirtualMachine.Inventory.Delete \
   VirtualMachine.Inventory.Move \
   VirtualMachine.Provisioning.Clone VirtualMachine.Provisioning.Customize VirtualMachine.Provisioning.DeployTemplate \
   VirtualMachine.Provisioning.GetVmFiles VirtualMachine.Provisioning.PutVmFiles VirtualMachine.Provisioning.ReadCustSpecs \
   VirtualMachine.State.CreateSnapshot VirtualMachine.State.RemoveSnapshot VirtualMachine.State.RenameSnapshot
```

{% endofftopic %}

{% alert level="warning" %}
Обязательно указывайте имя пользователя вместе с доменом, например `username@vsphere.local`.
{% endalert %}

Назначьте учётной записи платформы роль `deckhouse` на корневом объекте vCenter (`/`):

```shell
govc permissions.set -principal <USERNAME>@vsphere.local -role deckhouse /
```

Замените `<USERNAME>` именем пользователя учётной записи платформы. Если учётная запись принадлежит другому домену, замените `vsphere.local` именем этого домена.

{% alert level="info" %}
Подробный перечень необходимых привилегий, их названия в интерфейсе и API и назначение приведены в разделе [«Список необходимых привилегий»](#список-необходимых-привилегий).
{% endalert %}

### Выбор объекта для назначения роли

Назначьте роль на корневом объекте vCenter, а не на директории с виртуальными машинами кластера. Компоненты платформы обращаются к объектам за пределами этой директории:

- CSI-драйвер определяет топологию томов по хостам ESXi, к которым подключён Datastore, и для этого читает объекты Cluster и Host;
- CSI-драйвер и компонент обнаружения ресурсов запрашивают тома у службы CNS (Container Native Storage), для этого нужна привилегия `Cns.Searchable`;
- установщик создаёт пул ресурсов в объекте Cluster и директорию в объекте Datacenter, для этого нужны привилегии `Resource.CreatePool` и `Folder.Create`.

Привилегии `Cns.Searchable`, `Resource.CreatePool` и `Folder.Create` входят в [список необходимых привилегий](#список-необходимых-привилегий).

Если назначить роль только на директорию с виртуальными машинами, учётная запись не получит привилегий на объектах Datacenter, Cluster и Host. Тогда CSI-драйвер не сможет определить топологию томов, а установщик не сможет создать пул ресурсов и директорию для виртуальных машин.

## Список необходимых привилегий

Роль для учётной записи платформы включает перечисленные ниже привилегии.

Как создать роль и назначить её пользователю, описано в разделах [«Создание и назначение роли с использованием vSphere Client»](#создание-и-назначение-роли-с-использованием-vsphere-client) и [«Создание и назначение роли с использованием govc»](#создание-и-назначение-роли-с-использованием-govc).

Детальный список привилегий, необходимых для работы Deckhouse Platform в vSphere:

<table>
  <thead>
    <tr>
      <th>Категория привилегий в UI</th>
      <th>Список привилегий в UI</th>
      <th>Список привилегий в API</th>
      <th>Назначение привилегий в Deckhouse Platform</th>
    </tr>
  </thead>
  <tbody>
    <tr>
      <td>—</td>
      <td>— (назначаются по умолчанию при создании роли)</td>
      <td>
        <code>System.Anonymous</code><br/>
        <code>System.Read</code><br/>
        <code>System.View</code>
      </td>
      <td>Базовый доступ к объектам vSphere Inventory, необходимый для работы всех компонентов интеграции Deckhouse Platform с vSphere</td>
    </tr>
    <tr>
      <td>Cns</td>
      <td>Searchable</td>
      <td><code>Cns.Searchable</code></td>
      <td>Поиск и сопоставление объектов Container Native Storage при работе CSI-драйвера с томами Kubernetes</td>
    </tr>
    <tr>
      <td>Datastore</td>
      <td>
        Allocate space,<br/>
        Browse datastore,<br/>
        Low level file operations
      </td>
      <td>
        <code>Datastore.AllocateSpace</code><br/>
        <code>Datastore.Browse</code><br/>
        <code>Datastore.FileManagement</code>
      </td>
      <td>Выделение дисков при создании виртуальных машин и заказе PersistentVolume в кластере</td>
    </tr>
    <tr>
      <td>Folder</td>
      <td>
        Create folder,<br/>
        Delete folder,<br/>
        Move folder,<br/>
        Rename folder
      </td>
      <td>
        <code>Folder.Create</code><br/>
        <code>Folder.Delete</code><br/>
        <code>Folder.Move</code><br/>
        <code>Folder.Rename</code>
      </td>
      <td>Группировка кластера Deckhouse Platform в одном <code>Folder</code> в vSphere Inventory</td>
    </tr>
    <tr>
      <td>Global</td>
      <td>
        Global tag,<br/>
        System tag
      </td>
      <td>
        <code>Global.GlobalTag</code><br/>
        <code>Global.SystemTag</code>
      </td>
      <td>Доступ к глобальным и системным тегам, используемым Deckhouse Platform при работе с объектами vSphere</td>
    </tr>
    <tr>
      <td>vSphere Tagging</td>
      <td>
        Assign or Unassign vSphere Tag,<br/>
        Assign or Unassign vSphere Tag on Object,<br/>
        Create vSphere Tag,<br/>
        Create vSphere Tag Category,<br/>
        Delete vSphere Tag,<br/>
        Delete vSphere Tag Category,<br/>
        Edit vSphere Tag,<br/>
        Edit vSphere Tag Category,<br/>
        Modify UsedBy Field for Category,<br/>
        Modify UsedBy Field for Tag
      </td>
      <td>
        <code>InventoryService.Tagging.AttachTag</code><br/>
        <code>InventoryService.Tagging.ObjectAttachable</code><br/>
        <code>InventoryService.Tagging.CreateTag</code><br/>
        <code>InventoryService.Tagging.CreateCategory</code><br/>
        <code>InventoryService.Tagging.DeleteTag</code><br/>
        <code>InventoryService.Tagging.DeleteCategory</code><br/>
        <code>InventoryService.Tagging.EditTag</code><br/>
        <code>InventoryService.Tagging.EditCategory</code><br/>
        <code>InventoryService.Tagging.ModifyUsedByForCategory</code><br/>
        <code>InventoryService.Tagging.ModifyUsedByForTag</code>
      </td>
      <td>Deckhouse Platform использует теги для определения доступных ему объектов <code>Datacenter</code>, <code>Cluster</code> и <code>Datastore</code>, а также для определения виртуальных машин, находящихся под его управлением</td>
    </tr>
    <tr>
      <td>Network</td>
      <td>Assign network</td>
      <td><code>Network.Assign</code></td>
      <td>Подключение сетей и port group к виртуальным машинам кластера Deckhouse Platform</td>
    </tr>
    <tr>
      <td>Resource</td>
      <td>
        Assign virtual machine to resource pool,<br/>
        Create resource pool,<br/>
        Modify resource pool,<br/>
        Remove resource pool,<br/>
        Rename resource pool
      </td>
      <td>
        <code>Resource.AssignVMToPool</code><br/>
        <code>Resource.CreatePool</code><br/>
        <code>Resource.DeletePool</code><br/>
        <code>Resource.EditPool</code><br/>
        <code>Resource.RenamePool</code>
      </td>
      <td>Размещение виртуальных машин кластера Deckhouse Platform в целевом пуле ресурсов и управление этим пулом</td>
    </tr>
    <tr>
      <td>VM Storage Policies (Profile-driven Storage Privileges в vSphere 7)</td>
      <td>View VM storage policies (Profile-driven storage view в vSphere 7)</td>
      <td><code>StorageProfile.View</code></td>
      <td>Просмотр политик хранения, используемых при создании виртуальных машин и динамическом заказе томов в кластере</td>
    </tr>
    <tr>
      <td>vApp</td>
      <td>
        Add virtual machine,<br/>
        Assign resource pool,<br/>
        Create,<br/>
        Delete,<br/>
        Import,<br/>
        Power Off,<br/>
        Power On,<br/>
        View OVF Environment,<br/>
        vApp application configuration,<br/>
        vApp instance configuration,<br/>
        vApp resource configuration
      </td>
      <td>
        <code>VApp.ApplicationConfig</code><br/>
        <code>VApp.AssignResourcePool</code><br/>
        <code>VApp.AssignVM</code><br/>
        <code>VApp.Create</code><br/>
        <code>VApp.Delete</code><br/>
        <code>VApp.ExtractOvfEnvironment</code><br/>
        <code>VApp.Import</code><br/>
        <code>VApp.InstanceConfig</code><br/>
        <code>VApp.PowerOff</code><br/>
        <code>VApp.PowerOn</code><br/>
        <code>VApp.ResourceConfig</code>
      </td>
      <td>Управление операциями, связанными с развёртыванием и конфигурацией vApp и OVF-шаблонов, используемых при создании виртуальных машин</td>
    </tr>
    <tr>
      <td>Virtual Machine > Change Configuration</td>
      <td>
        Add existing disk,<br/>
        Add new disk,<br/>
        Add or remove device,<br/>
        Advanced configuration,<br/>
        Set annotation,<br/>
        Change CPU count,<br/>
        Toggle disk change tracking,<br/>
        Extend virtual disk,<br/>
        Acquire disk lease,<br/>
        Modify device settings,<br/>
        Configure managedBy,<br/>
        Change Memory,<br/>
        Query unowned files,<br/>
        Configure Raw device,<br/>
        Reload from path,<br/>
        Remove disk,<br/>
        Rename,<br/>
        Reset guest information,<br/>
        Change resource,<br/>
        Change Settings,<br/>
        Change Swapfile placement,<br/>
        Upgrade virtual machine compatibility
      </td>
      <td>
        <code>VirtualMachine.Config.AddExistingDisk</code><br/>
        <code>VirtualMachine.Config.AddNewDisk</code><br/>
        <code>VirtualMachine.Config.AddRemoveDevice</code><br/>
        <code>VirtualMachine.Config.AdvancedConfig</code><br/>
        <code>VirtualMachine.Config.Annotation</code><br/>
        <code>VirtualMachine.Config.CPUCount</code><br/>
        <code>VirtualMachine.Config.ChangeTracking</code><br/>
        <code>VirtualMachine.Config.DiskExtend</code><br/>
        <code>VirtualMachine.Config.DiskLease</code><br/>
        <code>VirtualMachine.Config.EditDevice</code><br/>
        <code>VirtualMachine.Config.ManagedBy</code><br/>
        <code>VirtualMachine.Config.Memory</code><br/>
        <code>VirtualMachine.Config.QueryUnownedFiles</code><br/>
        <code>VirtualMachine.Config.RawDevice</code><br/>
        <code>VirtualMachine.Config.ReloadFromPath</code><br/>
        <code>VirtualMachine.Config.RemoveDisk</code><br/>
        <code>VirtualMachine.Config.Rename</code><br/>
        <code>VirtualMachine.Config.ResetGuestInfo</code><br/>
        <code>VirtualMachine.Config.Resource</code><br/>
        <code>VirtualMachine.Config.Settings</code><br/>
        <code>VirtualMachine.Config.SwapPlacement</code><br/>
        <code>VirtualMachine.Config.UpgradeVirtualHardware</code>
      </td>
      <td>Управление жизненным циклом виртуальных машин кластера Deckhouse Platform</td>
    </tr>
    <tr>
      <td>Virtual Machine > Edit Inventory</td>
      <td>
        Create new,<br/>
        Create from existing,<br/>
        Remove,<br/>
        Move
      </td>
      <td>
        <code>VirtualMachine.Inventory.Create</code><br/>
        <code>VirtualMachine.Inventory.CreateFromExisting</code><br/>
        <code>VirtualMachine.Inventory.Delete</code><br/>
        <code>VirtualMachine.Inventory.Move</code>
      </td>
      <td>Создание, удаление и перемещение виртуальных машин кластера Deckhouse Platform в инвентаре vSphere</td>
    </tr>
    <tr>
      <td>Virtual Machine > Guest Operations</td>
      <td>Guest Operation Queries</td>
      <td><code>VirtualMachine.GuestOperations.Query</code></td>
      <td>Получение информации из гостевой операционной системы виртуальных машин</td>
    </tr>
    <tr>
      <td>Virtual Machine > Interaction</td>
      <td>
        Answer question,<br/>
        Device connection,<br/>
        Guest operating system management by VIX API,<br/>
        Power Off,<br/>
        Power On,<br/>
        Reset,<br/>
        Configure CD media,<br/>
        Install VMware Tools
      </td>
      <td>
        <code>VirtualMachine.Interact.AnswerQuestion</code><br/>
        <code>VirtualMachine.Interact.DeviceConnection</code><br/>
        <code>VirtualMachine.Interact.GuestControl</code><br/>
        <code>VirtualMachine.Interact.PowerOff</code><br/>
        <code>VirtualMachine.Interact.PowerOn</code><br/>
        <code>VirtualMachine.Interact.Reset</code><br/>
        <code>VirtualMachine.Interact.SetCDMedia</code><br/>
        <code>VirtualMachine.Interact.ToolsInstall</code>
      </td>
      <td>Управление состоянием виртуальных машин, подключением устройств и взаимодействием с гостевой операционной системой</td>
    </tr>
    <tr>
      <td>Virtual Machine > Provisioning</td>
      <td>
        Clone virtual machine,<br/>
        Customize guest,<br/>
        Deploy template,<br/>
        Allow virtual machine download,<br/>
        Allow virtual machine files upload,<br/>
        Read customization specifications
      </td>
      <td>
        <code>VirtualMachine.Provisioning.Clone</code><br/>
        <code>VirtualMachine.Provisioning.Customize</code><br/>
        <code>VirtualMachine.Provisioning.DeployTemplate</code><br/>
        <code>VirtualMachine.Provisioning.GetVmFiles</code><br/>
        <code>VirtualMachine.Provisioning.PutVmFiles</code><br/>
        <code>VirtualMachine.Provisioning.ReadCustSpecs</code>
      </td>
      <td>Клонирование шаблонов виртуальных машин, их настройка и развёртывание при создании узлов кластера Deckhouse Platform</td>
    </tr>
    <tr>
      <td>Virtual Machine > Snapshot Management</td>
      <td>
        Create snapshot,<br/>
        Remove Snapshot,<br/>
        Rename Snapshot
      </td>
      <td>
        <code>VirtualMachine.State.CreateSnapshot</code><br/>
        <code>VirtualMachine.State.RemoveSnapshot</code><br/>
        <code>VirtualMachine.State.RenameSnapshot</code>
      </td>
      <td>Управление снимками виртуальных машин и томов в сценариях, где эта функциональность используется компонентами платформы</td>
    </tr>
  </tbody>
</table>

## Проверка привилегий

При заказе тома CSI-драйвер проверяет, есть ли у учётной записи привилегии `Datastore.FileManagement` и `System.Read` на Datastore. Datastore без этих привилегий драйвер не использует. Платформа всё равно создаёт для него StorageClass, но заказ PersistentVolume через этот StorageClass завершается ошибкой.

{% alert level="warning" %}
Если кластер работает, но заказ PersistentVolume завершается ошибкой при наличии необходимых привилегий, проверьте параметр [`provider.username`](/modules/cloud-provider-vsphere/cluster_configuration.html#vsphereclusterconfiguration-provider-username). Укажите имя пользователя вместе с доменом, например `username@vsphere.local`. CSI-драйверу требуется полное имя учётной записи для проверки её привилегий на Datastore.
{% endalert %}

Если заказ PersistentVolume через StorageClass размеченного тегами Datastore завершается ошибкой, проверьте, какая роль назначена учётной записи на этом Datastore:

```shell
govc permissions.ls "/<DATACENTER_NAME>/datastore/<DATASTORE_NAME>"
```

Затем проверьте, что эта роль содержит привилегию `Datastore.FileManagement`:

```shell
govc role.ls "<ROLE_NAME>"
```

Замените `<ROLE_NAME>` на имя роли из вывода предыдущей команды, например `deckhouse`.

Роли, назначенные учётной записи на объекте, можно посмотреть и в vSphere Client. Выберите объект, откройте вкладку «Permissions» и найдите учётную запись в списке. Колонка «Defined In» показывает объект, на котором задано разрешение. Значение «Global Permission» означает, что разрешение назначено глобально.

![Просмотр разрешений на объекте](../../../../images/cloud-provider-vsphere/permissions-check/datastore-permissions.png)
