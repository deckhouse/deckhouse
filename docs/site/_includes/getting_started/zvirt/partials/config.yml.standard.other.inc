# [<en>] General cluster parameters.
# [<en>] https://deckhouse.io/products/kubernetes-platform/documentation/v1/reference/api/cr.html#clusterconfiguration
# [<ru>] Общие параметры кластера.
# [<ru>] https://deckhouse.ru/products/kubernetes-platform/documentation/v1/reference/api/cr.html#clusterconfiguration
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Cloud
cloud:
  provider: Zvirt
  # [<en>] Prefix of the objects that are created in zVirt during the installation.
  # [<en>] You might consider changing this.
  # [<ru>] Префикс объектов, которые создаются в zVirt при установке.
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
      # [<en>] Address space of the cluster pods.
      # [<ru>] Адресное пространство подов кластера.
      # [<en>] You might consider changing this. Make sure that it does not overlap with serviceSubnetCIDR.
      # [<ru>] Возможно, захотите изменить. Убедитесь, что оно не пересекается с serviceSubnetCIDR.
      podSubnetCIDR: 10.111.0.0/16
      # [<en>] Address space of the cluster services.
      # [<ru>] Адресное пространство сервисов кластера.
      # [<en>] You might consider changing this. Make sure that it does not overlap with podSubnetCIDR.
      # [<ru>] Возможно, захотите изменить. Убедитесь, что оно не пересекается с podSubnetCIDR.
      serviceSubnetCIDR: 10.222.0.0/16
      clusterDomain: "cluster.local"
    apiserver:
      # [<en>] Enabling access to the Kubernetes API server through Ingress.
      # [<en>] https://deckhouse.io/modules/control-plane-manager/configuration.html#parameters-apiserver-publishapi
      # [<ru>] Включение доступа к API-серверу Kubernetes через Ingress.
      # [<ru>] https://deckhouse.ru/modules/control-plane-manager/configuration.html#parameters-apiserver-publishapi
      publishAPI:
        ingress:
          enabled: true
          https:
            mode: Global
            global:
              kubeconfigGeneratorMasterCA: ""
---
# [<en>] Settings of the deckhouse module.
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
    # [<ru>] Настройки доступа к хранилищу образов контейнеров с образами Deckhouse Platform.
    registry:
      mode: Unmanaged
      unmanaged:
        imagesRepo: registry.deckhouse.io/deckhouse/<REVISION>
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
      # [<en>] Template for the domain names of the system applications in the cluster.
      # [<en>] For example, with %s.example.com, Grafana is available at grafana.example.com.
      # [<en>] The domain must not match the domain specified in the network.clusterDomain parameter of the control-plane-manager module.
      # [<en>] You can specify your own domain now or change it after the installation by following the steps of this guide.
      # [<ru>] Шаблон доменных имён системных приложений в кластере.
      # [<ru>] Например, при шаблоне %s.example.com Grafana доступна по адресу grafana.example.com.
      # [<ru>] Домен не должен совпадать с доменом, указанным в параметре network.clusterDomain модуля control-plane-manager.
      # [<ru>] Укажите свой домен сразу или измените его после установки по шагам этого руководства.
      publicDomainTemplate: "%s.example.com"
---
# [<en>] Settings of the user-authn module.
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
# [<en>] Settings of the cni-cilium module.
# [<en>] https://deckhouse.io/modules/cni-cilium/configuration.html
# [<ru>] Настройки модуля cni-cilium.
# [<ru>] https://deckhouse.ru/modules/cni-cilium/configuration.html
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: cni-cilium
spec:
  version: 1
  # [<en>] Enabling the cni-cilium module.
  # [<ru>] Включение модуля cni-cilium.
  enabled: true
  settings:
    tunnelMode: VXLAN
---
# [<en>] Settings of the cloud-provider-zvirt module.
# [<en>] https://deckhouse.io/modules/cloud-provider-zvirt/configuration.html
# [<ru>] Настройки модуля cloud-provider-zvirt.
# [<ru>] https://deckhouse.ru/modules/cloud-provider-zvirt/configuration.html
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: cloud-provider-zvirt
spec:
  version: 2
  enabled: true
  settings:
    provider:
      parameters:
        # [<en>] URL of the zVirt API endpoint, for example, https://zvirt.example.com/ovirt-engine/api.
        # [<en>] If the zVirt API uses a self-signed certificate, add the caBundle parameter with the Base64-encoded CA certificate.
        # [<ru>] URL-адрес эндпоинта API zVirt, например https://zvirt.example.com/ovirt-engine/api.
        # [<ru>] Если API zVirt использует самоподписанный сертификат, добавьте параметр caBundle с сертификатом CA в кодировке Base64.
        server: *!CHANGE_API_URL*
        # [<en>] ID of the zVirt cluster to create virtual machines in.
        # [<ru>] Идентификатор кластера zVirt, в котором создаются виртуальные машины.
        clusterID: *!CHANGE_CLUSTER_ID*
    nodes:
      parameters:
        layout: Standard
        # [<en>] Public SSH key for accessing the cluster nodes.
        # [<en>] The key is added to the user on the created nodes. The user name depends on the image used.
        # [<ru>] Публичный SSH-ключ для доступа к узлам кластера.
        # [<ru>] Ключ добавляется пользователю на создаваемых узлах. Имя пользователя зависит от используемого образа.
        sshPublicKey: *!CHANGE_SSH_KEY*
---
# [<en>] Secret with the zVirt user credentials.
# [<en>] https://deckhouse.io/modules/cloud-provider-zvirt/environment.html#credentials-secret
# [<ru>] Секрет с учётными данными пользователя zVirt.
# [<ru>] https://deckhouse.ru/modules/cloud-provider-zvirt/environment.html#%D1%81%D0%B5%D0%BA%D1%80%D0%B5%D1%82-%D1%81-%D1%83%D1%87%D1%91%D1%82%D0%BD%D1%8B%D0%BC%D0%B8-%D0%B4%D0%B0%D0%BD%D0%BD%D1%8B%D0%BC%D0%B8
apiVersion: v1
kind: Secret
metadata:
  name: d8-credentials
  namespace: d8-cloud-provider-zvirt
type: cloud-provider.deckhouse.io/credentials
stringData:
  authScheme: userPassword
  # [<en>] zVirt user login.
  # [<ru>] Логин пользователя zVirt.
  identity: *!CHANGE_USERNAME*
  # [<en>] zVirt user password.
  # [<ru>] Пароль пользователя zVirt.
  secret: *!CHANGE_PASSWORD*
---
# [<en>] Parameters of the instance class for master nodes.
# [<en>] https://deckhouse.io/modules/cloud-provider-zvirt/cr.html#zvirtinstanceclass
# [<ru>] Параметры инстанс-класса для master-узлов.
# [<ru>] https://deckhouse.ru/modules/cloud-provider-zvirt/cr.html#zvirtinstanceclass
apiVersion: deckhouse.io/v1
kind: ZvirtInstanceClass
metadata:
  name: master
spec:
  # [<en>] Number of vCPUs of the virtual machine.
  # [<ru>] Количество vCPU виртуальной машины.
  numCPUs: 4
  # [<en>] Amount of the virtual machine memory, in MiB.
  # [<ru>] Объём памяти виртуальной машины в МиБ.
  memory: 8192
  # [<en>] Size of the root disk, in GiB.
  # [<ru>] Размер корневого диска в ГиБ.
  rootDiskSizeGb: 50
  # [<en>] Size of the separate etcd disk, in GiB. The parameter is required for master nodes.
  # [<ru>] Размер отдельного диска для etcd в ГиБ. Параметр обязателен для master-узлов.
  etcdDiskSizeGb: 10
  # [<en>] Name of the virtual machine template.
  # [<ru>] Имя шаблона виртуальной машины.
  template: *!CHANGE_TEMPLATE*
  # [<en>] ID of the vNIC profile.
  # [<ru>] Идентификатор профиля vNIC.
  vnicProfileID: *!CHANGE_VNIC_PROFILE_ID*
  # [<en>] ID of the storage domain to create the etcd disk in.
  # [<ru>] Идентификатор домена хранения, в котором создаётся диск для etcd.
  storageDomainID: *!CHANGE_STORAGE_DOMAIN_ID*
---
# [<en>] Parameters of the master node group.
# [<en>] https://deckhouse.io/modules/node-manager/cr.html#nodegroup
# [<ru>] Параметры группы master-узлов.
# [<ru>] https://deckhouse.ru/modules/node-manager/cr.html#nodegroup
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: master
spec:
  nodeType: CloudPermanent
  cloudInstances:
    classReference:
      kind: ZvirtInstanceClass
      name: master
    # [<en>] Number of master nodes.
    # [<ru>] Количество master-узлов.
    minPerZone: 1
    maxPerZone: 1
---
# [<en>] Parameters of the instance class for worker nodes.
# [<en>] https://deckhouse.io/modules/cloud-provider-zvirt/cr.html#zvirtinstanceclass
# [<ru>] Параметры инстанс-класса для worker-узлов.
# [<ru>] https://deckhouse.ru/modules/cloud-provider-zvirt/cr.html#zvirtinstanceclass
apiVersion: deckhouse.io/v1
kind: ZvirtInstanceClass
metadata:
  name: worker
spec:
  # [<en>] Number of vCPUs of the virtual machine.
  # [<ru>] Количество vCPU виртуальной машины.
  numCPUs: 4
  # [<en>] Amount of the virtual machine memory, in MiB.
  # [<ru>] Объём памяти виртуальной машины в МиБ.
  memory: 8192
  # [<en>] Size of the root disk, in GiB.
  # [<ru>] Размер корневого диска в ГиБ.
  rootDiskSizeGb: 40
  # [<en>] Name of the virtual machine template.
  # [<ru>] Имя шаблона виртуальной машины.
  template: *!CHANGE_TEMPLATE*
  # [<en>] ID of the vNIC profile.
  # [<ru>] Идентификатор профиля vNIC.
  vnicProfileID: *!CHANGE_VNIC_PROFILE_ID*
---
# [<en>] Parameters of the worker node group.
# [<en>] https://deckhouse.io/modules/node-manager/cr.html#nodegroup
# [<ru>] Параметры группы worker-узлов.
# [<ru>] https://deckhouse.ru/modules/node-manager/cr.html#nodegroup
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: worker
spec:
  cloudInstances:
    classReference:
      kind: ZvirtInstanceClass
      name: worker
    # [<en>] Maximum number of the group nodes in each zone.
    # [<en>] You might consider changing this.
    # [<ru>] Максимальное количество узлов группы в каждой зоне.
    # [<ru>] Возможно, захотите изменить.
    maxPerZone: 1
    # [<en>] Minimum number of the group nodes in each zone. To run more nodes, increase minPerZone and maxPerZone.
    # [<ru>] Минимальное количество узлов группы в каждой зоне. Чтобы запустить больше узлов, увеличьте minPerZone и maxPerZone.
    minPerZone: 1
  disruptions:
    approvalMode: Automatic
  nodeType: CloudEphemeral
---
# [<en>] Parameters of the Ingress NGINX Controller.
# [<en>] https://deckhouse.io/modules/ingress-nginx/cr.html
# [<ru>] Параметры Ingress-контроллера.
# [<ru>] https://deckhouse.ru/modules/ingress-nginx/cr.html
apiVersion: deckhouse.io/v1
kind: IngressNginxController
metadata:
  name: nginx
spec:
  ingressClass: nginx
  # [<en>] The way the traffic from the external network reaches the cluster.
  # [<ru>] Способ поступления трафика из внешней сети в кластер.
  inlet: HostPort
  hostPort:
    httpPort: 80
    httpsPort: 443
    realIPHeader: X-Forwarded-For
  nodeSelector:
    node-role.kubernetes.io/control-plane: ""
  tolerations:
  - operator: Exists
---
# [<en>] Parameters of the static user.
# [<en>] https://deckhouse.io/modules/user-authn/cr.html#user
# [<ru>] Параметры статического пользователя.
# [<ru>] https://deckhouse.ru/modules/user-authn/cr.html#user
apiVersion: deckhouse.io/v1
kind: User
metadata:
  name: admin
spec:
  # [<en>] User email.
  # [<ru>] Email пользователя.
  email: admin@deckhouse.io
  # [<en>] This is a hash of the password <GENERATED_PASSWORD> generated when the Getting Started page was loaded.
  # [<en>] Generate your own password or use this one only for testing.
  # [<en>] echo -n '<GENERATED_PASSWORD>' | htpasswd -BinC 10 "" | cut -d: -f2 | tr -d '\n' | base64 -w0; echo
  # [<ru>] Это хеш пароля <GENERATED_PASSWORD>, сгенерированного при загрузке страницы «Быстрый старт».
  # [<ru>] Сгенерируйте свой пароль или используйте этот только для тестирования.
  # [<ru>] echo -n '<GENERATED_PASSWORD>' | htpasswd -BinC 10 "" | cut -d: -f2 | tr -d '\n' | base64 -w0; echo
  # [<en>] You might consider changing this.
  # [<ru>] Возможно, захотите изменить.
  password: <GENERATED_PASSWORD_HASH>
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
