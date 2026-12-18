# [<en>] General cluster parameters.
# [<en>] https://deckhouse.io/products/kubernetes-platform/documentation/v1/reference/api/cr.html#clusterconfiguration
# [<ru>] Общие параметры кластера.
# [<ru>] https://deckhouse.ru/products/kubernetes-platform/documentation/v1/reference/api/cr.html#clusterconfiguration
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Cloud
cloud:
  provider: DVP
  # [<en>] A prefix of objects that are created in the cloud during the installation.
  # [<en>] You might consider changing this.
  # [<ru>] Префикс объектов, создаваемых в облаке при установке.
  # [<ru>] Возможно, захотите изменить.
  prefix: cloud-demo
defaultCRI: "ContainerdV2"
---
# [<en>] control-plane-manager module settings.
# [<en>] https://deckhouse.io/modules/control-plane-manager/configuration.html
# [<ru>] Настройки модуля control-plane-manager.
# [<ru>] https://deckhouse.ru/modules/control-plane-manager/configuration.html
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: control-plane-manager
spec:
  version: 3
  enabled: true
  settings:
    kubernetesVersion: "Default"
    network:
      # [<en>] Address space of the cluster's Pods.
      # [<en>] You might consider changing this. Must not overlap with the address space of DVP Pods and serviceSubnetCIDR.
      # [<ru>] Адресное пространство подов кластера.
      # [<ru>] Возможно, захотите изменить. Не должно пересекаться с адресным пространством подов DVP и serviceSubnetCIDR.
      podSubnetCIDR: 10.112.0.0/16
      # [<en>] Address space of the cluster's services.
      # [<en>] You might consider changing this. Must not overlap with the address space of DVP services and podSubnetCIDR.
      # [<ru>] Адресное пространство для сервисов кластера.
      # [<ru>] Возможно, захотите изменить. Не должно пересекаться с адресным пространством сервисов DVP и podSubnetCIDR.
      serviceSubnetCIDR: 10.223.0.0/16
      clusterDomain: "cluster.local"
    apiserver:
      # [<ru>] Включение доступа к API-серверу Kubernetes через Ingress.
      # [<ru>] https://deckhouse.ru/modules/control-plane-manager/configuration.html#parameters-apiserver-publishapi
      # [<en>] Enabling access to the API server through Ingress.
      # [<en>] https://deckhouse.io/modules/control-plane-manager/configuration.html#parameters-apiserver-publishapi
      publishAPI:
        ingress:
          enabled: true
          https:
            mode: Global
            global:
              kubeconfigGeneratorMasterCA: ""
---
# [<en>] deckhouse module settings.
# [<en>] https://deckhouse.io/modules/deckhouse/configuration.html
# [<ru>] Настройки модуля deckhouse.
# [<ru>] https://deckhouse.ru/modules/deckhouse/configuration.html
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: deckhouse
spec:
  version: 1
  enabled: true
  settings:
    bundle: Default
    releaseChannel: Stable
    logLevel: Info
    # [<en>] Settings for accessing the container registry with Deckhouse Platform images.
    # [<ru>] Настройки для доступа к хранилищу образов контейнеров с образами Deckhouse Platform.
    registry:
      mode: Unmanaged
      unmanaged:
        imagesRepo: registry.deckhouse.ru/deckhouse/<REVISION>
        license: <YOUR_ACCESS_STRING_IS_HERE>
---
# [<en>] Global Deckhouse Platform settings.
# [<en>] https://deckhouse.io/products/kubernetes-platform/documentation/v1/reference/api/global.html#parameters
# [<ru>] Глобальные настройки Deckhouse Platform.
# [<ru>] https://deckhouse.ru/products/kubernetes-platform/documentation/v1/reference/api/global.html#%D0%BF%D0%B0%D1%80%D0%B0%D0%BC%D0%B5%D1%82%D1%80%D1%8B
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: global
spec:
  version: 2
  settings:
    modules:
      # [<en>] Template that will be used for system app domains within the cluster.
      # [<en>] For example, Grafana for %s.example.com will be available as 'grafana.example.com'.
      # [<en>] The domain MUST NOT match the one specified in the network.clusterDomain parameter of the control-plane-manager module.
      # [<en>] You can change it to your own or follow the steps in the guide and change it after installation.
      # [<ru>] Шаблон, который будет использоваться для составления адресов системных приложений в кластере.
      # [<ru>] Например, Grafana для %s.example.com будет доступна на домене 'grafana.example.com'.
      # [<ru>] Домен НЕ ДОЛЖЕН совпадать с указанным в параметре network.clusterDomain модуля control-plane-manager.
      # [<ru>] Можете изменить на свой сразу, либо следовать шагам руководства и сменить его после установки.
      publicDomainTemplate: "%s.example.com"
---
# [<en>] user-authn module settings.
# [<en>] https://deckhouse.io/modules/user-authn/configuration.html
# [<ru>] Настройки модуля user-authn.
# [<ru>] https://deckhouse.ru/modules/user-authn/configuration.html
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: user-authn
spec:
  version: 2
  enabled: true
  settings:
    controlPlaneConfigurator:
      dexCAMode: DoNotNeed
---
# [<en>] Cloud provider DVP module settings.
# [<en>] https://deckhouse.io/modules/cloud-provider-dvp/configuration.html
# [<ru>] Настройки модуля облачного провайдера DVP.
# [<ru>] https://deckhouse.ru/modules/cloud-provider-dvp/configuration.html
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: cloud-provider-dvp
spec:
  version: 2
  enabled: true
  settings:
    nodes:
      parameters:
        # [<en>] Layout name.
        # [<ru>] Название схемы размещения.
        layout: Standard
        # [<en>] Public SSH key for accessing cloud nodes.
        # [<en>] This key will be added to the user on created nodes (the user name depends on the image used).
        # [<ru>] Публичная часть SSH-ключа для доступа к узлам облака.
        # [<ru>] Этот ключ будет добавлен пользователю на созданных узлах (имя пользователя зависит от используемого образа).
        sshPublicKey: *!CHANGE_SSH_KEY*
        # [<en>] Static IP addresses (or Auto for automatic IP address assignment) for NodeGroup replicas.
        # [<ru>] Статические IP-адреса (или Auto для автоматического назначения) для реплик NodeGroup.
        ipAddresses:
          master:
            - Auto
    provider:
      parameters:
        # [<en>] Namespace in which Deckhouse Platform cluster resources will be created.
        # [<en>] Specify the namespace where you created the ServiceAccount at the "Preparing environment" step.
        # [<en>] https://deckhouse.io/products/kubernetes-platform/gs/dvp-provider/step3.html
        # [<ru>] Неймспейс, в котором будут созданы ресурсы кластера Deckhouse Platform.
        # [<ru>] Укажите неймспейс, в котором вы создали ServiceAccount на шаге «Подготовка окружения».
        # [<ru>] https://deckhouse.ru/products/kubernetes-platform/gs/dvp-provider/step3.html
        namespace: *!CHANGE_NAMESPACE*
---
# [<en>] Credentials for connecting to the parent DVP cluster API.
# [<ru>] Учётные данные для подключения к API родительского кластера DVP.
apiVersion: v1
kind: Secret
metadata:
  name: d8-credentials
  namespace: d8-cloud-provider-dvp
type: cloud-provider.deckhouse.io/credentials
stringData:
  authScheme: kubeconfig
  # [<en>] Kubeconfig to connect to the DVP API, Base64-encoded.
  # [<ru>] Kubeconfig для подключения к API DVP в кодировке Base64.
  secret: *!CHANGE_KUBERNETES_CONFIG_BASE64*
---
# [<en>] Instance class for master nodes.
# [<en>] https://deckhouse.io/modules/cloud-provider-dvp/cr.html
# [<ru>] Инстанс-класс для master-узлов.
# [<ru>] https://deckhouse.ru/modules/cloud-provider-dvp/cr.html
apiVersion: deckhouse.io/v1alpha1
kind: DVPInstanceClass
metadata:
  name: master
spec:
  # [<en>] Virtual machine settings for the created master node.
  # [<ru>] Настройки виртуальной машины для созданного master-узла.
  virtualMachine:
    # [<en>] CPU settings for the virtual machine.
    # [<ru>] Настройки процессора для виртуальной машины.
    cpu:
      # [<en>] Number of CPU cores for the virtual machine.
      # [<ru>] Количество ядер процессора для виртуальной машины.
      cores: 4
      # [<en>] Guaranteed share of CPU that will be allocated to the virtual machine.
      # [<ru>] Процент гарантированной доли CPU, которая будет выделена для виртуальной машины.
      coreFraction: 100%
    # [<en>] Specifies the memory settings for the virtual machine.
    # [<ru>] Определяет параметры памяти для виртуальной машины.
    memory:
      # [<en>] Amount of memory resources allowed for the virtual machine.
      # [<ru>] Количество ресурсов памяти, разрешенных для виртуальной машины.
      size: 8Gi
    # [<en>] The name of the VirtualMachineClass.
    # [<ru>] Имя VirtualMachineClass.
    virtualMachineClassName: *!CHANGE_VIRTUAL_MACHINE_CLASS_NAME*
  # [<en>] Specifies settings for the root disk of the virtual machine.
  # [<ru>] Указывает настройки для корневого диска виртуальной машины.
  rootDisk:
    # [<en>] Root disk size.
    # [<ru>] Размер корневого диска.
    size: 50Gi
    # [<en>] Name of the existing StorageClass will be used to create the virtual machine's root disk.
    # [<ru>] Имя существующего StorageClass будет использоваться для создания корневого диска виртуальной машины.
    storageClass: *!CHANGE_STORAGE_CLASS*
    # [<en>] Image parameters that will be used to create the virtual machine's root disk.
    # [<ru>] Параметры образа, который будет использоваться для создания корневого диска виртуальной машины.
    image:
      # [<en>] Kind of the image source.
      # [<en>] You might consider changing this.
      # [<ru>] Тип источника образа.
      # [<ru>] Возможно, захотите изменить.
      kind: ClusterVirtualImage
      # [<en>] Name of the image that will be used to create the root disk.
      # [<en>] The installation requires Linux OS images with cloud-init pre-installed.
      # [<ru>] Имя образа, который будет использоваться для создания корневого диска.
      # [<ru>] Для установки требуются образы ОС Linux с предустановленным cloud-init.
      name: *!CHANGE_NAME*
  # [<en>] Settings for the etcd data disk.
  # [<ru>] Настройки для диска данных etcd.
  etcdDisk:
    # [<en>] Etcd disk size.
    # [<ru>] Размер диска etcd.
    size: 15Gi
    # [<en>] Name of the existing StorageClass will be used to create the etcd data disk.
    # [<ru>] Имя существующего StorageClass будет использоваться для создания диска данных etcd.
    storageClass: *!CHANGE_STORAGE_CLASS*
---
# [<en>] Master node group.
# [<en>] https://deckhouse.io/modules/node-manager/cr.html#nodegroup
# [<ru>] Группа master-узлов.
# [<ru>] https://deckhouse.ru/modules/node-manager/cr.html#nodegroup
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: master
spec:
  nodeType: CloudPermanent
  cloudInstances:
    classReference:
      kind: DVPInstanceClass
      name: master
    # [<en>] The maximum number of instances for the group in each zone.
    # [<ru>] Максимальное количество инстансов в каждой зоне.
    maxPerZone: 1
    # [<en>] The minimum number of instances for the group in each zone.
    # [<ru>] Минимальное количество инстансов в каждой зоне.
    minPerZone: 1
  nodeTemplate:
    labels:
      node-role.kubernetes.io/control-plane: ""
      node-role.kubernetes.io/master: ""
---
# [<en>] Section containing parameters of instance class for worker nodes.
# [<en>] https://deckhouse.io/modules/cloud-provider-dvp/cr.html
# [<ru>] Секция, описывающая параметры инстанс-класса для узлов c компонентами, обеспечивающими рабочую нагрузку.
# [<ru>] https://deckhouse.ru/modules/cloud-provider-dvp/cr.html
apiVersion: deckhouse.io/v1alpha1
kind: DVPInstanceClass
metadata:
  name: worker
spec:
  # [<en>] Virtual machine settings for the created worker nodes.
  # [<ru>] Настройки виртуальных машин для создаваемых worker-узлов.
  virtualMachine:
    # [<en>] CPU settings for the virtual machine.
    # [<ru>] Настройки процессора для виртуальной машины.
    cpu:
      # [<en>] Number of CPU cores for the virtual machine.
      # [<ru>] Количество ядер процессора для виртуальной машины.
      cores: 4
      # [<en>] Guaranteed share of CPU that will be allocated to the virtual machine.
      # [<ru>] Процент гарантированной доли CPU, которая будет выделена для виртуальной машины.
      coreFraction: 100%
    # [<en>] Specifies the memory settings for the virtual machine.
    # [<ru>] Определяет параметры памяти для виртуальной машины.
    memory:
      # [<en>] Amount of memory resources allowed for the virtual machine.
      # [<ru>] Количество ресурсов памяти, разрешенных для виртуальной машины.
      size: 8Gi
    # [<en>] The name of the VirtualMachineClass.
    # [<ru>] Имя VirtualMachineClass.
    virtualMachineClassName: *!CHANGE_VIRTUAL_MACHINE_CLASS_NAME*
    # [<en>] Defines a bootloader for the virtual machine.
    # [<en>] You might consider changing this.
    # [<ru>] Определяет загрузчик для виртуальной машины.
    # [<ru>] Возможно, захотите изменить.
    bootloader: EFI
  # [<en>] Specifies settings for the root disk of the virtual machine.
  # [<ru>] Указывает настройки для корневого диска виртуальной машины.
  rootDisk:
    # [<en>] Root disk size.
    # [<ru>] Размер корневого диска.
    size: 50Gi
    # [<en>] Name of the existing StorageClass will be used to create the virtual machine's root disk.
    # [<ru>] Имя существующего StorageClass будет использоваться для создания корневого диска виртуальной машины.
    storageClass: *!CHANGE_STORAGE_CLASS*
    # [<en>] Image parameters that will be used to create the virtual machine's root disk.
    # [<ru>] Параметры образа, который будет использоваться для создания корневого диска виртуальной машины.
    image:
      # [<en>] Kind of the image source.
      # [<en>] You might consider changing this.
      # [<ru>] Тип источника образа.
      # [<ru>] Возможно, захотите изменить.
      kind: ClusterVirtualImage
      # [<en>] Name of the image that will be used to create the root disk.
      # [<en>] The installation requires Linux OS images with cloud-init pre-installed.
      # [<ru>] Имя образа, который будет использоваться для создания корневого диска.
      # [<ru>] Для установки требуются образы ОС Linux с предустановленным cloud-init.
      name: *!CHANGE_NAME*
---
# [<en>] Section containing parameters of the worker node group.
# [<en>] https://deckhouse.io/modules/node-manager/cr.html#nodegroup
# [<ru>] Секция, описывающая параметры группы узлов c компонентами, обеспечивающими рабочую нагрузку.
# [<ru>] https://deckhouse.ru/modules/node-manager/cr.html#nodegroup
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: worker
spec:
  cloudInstances:
    classReference:
      kind: DVPInstanceClass
      name: worker
    # [<en>] The maximum number of instances for the group in each zone (used by the autoscaler).
    # [<en>] You might consider changing this.
    # [<ru>] Максимальное количество инстансов в каждой зоне (используется при масштабировании).
    # [<ru>] Возможно, захотите изменить.
    maxPerZone: 1
    # [<en>] The minimum number of instances for the group in each zone. To launch more nodes, increase maxPerZone or add more zones.
    # [<ru>] Минимальное количество инстансов в каждой зоне. Чтобы запустить больше узлов, увеличьте maxPerZone или добавьте зоны.
    minPerZone: 1
  nodeType: CloudEphemeral
---
# [<en>] Section containing parameters of the Ingress NGINX Controller.
# [<en>] https://deckhouse.io/modules/ingress-nginx/cr.html
# [<ru>] Секция, описывающая параметры Ingress NGINX Controller.
# [<ru>] https://deckhouse.ru/modules/ingress-nginx/cr.html
apiVersion: deckhouse.io/v1
kind: IngressNginxController
metadata:
  name: nginx
spec:
  ingressClass: nginx
  inlet: LoadBalancer
  # [<en>] Describes on which nodes the Ingress Controller will be located. The label "node.deckhouse.io/group: <NODE_GROUP_NAME>" is set automatically.
  # [<ru>] Описывает, на каких узлах будет находиться Ingress-контроллер. Лейбл "node.deckhouse.io/group: <NODE_GROUP_NAME>" устанавливается автоматически.
  nodeSelector:
    node.deckhouse.io/group: worker
---
# [<en>] RBAC and authorization settings.
# [<en>] https://deckhouse.io/modules/user-authz/cr.html#clusterauthorizationrule
# [<ru>] Настройки RBAC и авторизации.
# [<ru>] https://deckhouse.ru/modules/user-authz/cr.html#clusterauthorizationrule
apiVersion: deckhouse.io/v1
kind: ClusterAuthorizationRule
metadata:
  name: admin
spec:
  subjects:
  - kind: User
    name: admin@deckhouse.io
  accessLevel: SuperAdmin
  portForwarding: true
---
# [<en>] Parameters of the static user.
# [<en>] https://deckhouse.io/modules/user-authn/cr.html#user
# [<ru>] Данные статического пользователя.
# [<ru>] https://deckhouse.ru/modules/user-authn/cr.html#user
apiVersion: deckhouse.io/v1
kind: User
metadata:
  name: admin
spec:
  # [<en>] User e-mail.
  # [<ru>] E-mail пользователя.
  email: admin@deckhouse.io
  # [<en>] This is a hash of the password <GENERATED_PASSWORD>, generated when loading the page of the Getting Started.
  # [<en>] Generate your own or use it at your own risk (for testing purposes)
  # [<en>] echo -n '<GENERATED_PASSWORD>' | htpasswd -BinC 10 "" | cut -d: -f2 | tr -d '\n' | base64 -w0; echo
  # [<ru>] Это хеш пароля <GENERATED_PASSWORD>, сгенерированного при загрузке страницы "Быстрого Старта".
  # [<ru>] Сгенерируйте свой или используйте этот, но только для тестирования
  # [<ru>] echo -n '<GENERATED_PASSWORD>' | htpasswd -BinC 10 "" | cut -d: -f2 | tr -d '\n' | base64 -w0; echo
  # [<en>] You might consider changing this.
  # [<ru>] Возможно, захотите изменить.
  password: <GENERATED_PASSWORD_HASH>
