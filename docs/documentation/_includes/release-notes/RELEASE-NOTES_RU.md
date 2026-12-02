## Версия 1.77

### Обратите внимание

- Добавлена поддержка Kubernetes 1.36 и прекращена поддержка Kubernetes 1.31.
  Используемая по умолчанию версия Kubernetes изменена на 1.34 ([параметр `kubernetesVersion`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.77/reference/api/cr.html#clusterconfiguration-kubernetesversion) установлен в `Automatic`).

- Во время обновления будут перезапущены компоненты control plane.

- Будут перезапущены все поды Ingress NGINX Controller.

- При включённой настройке [`enableMultiTenancy`](https://deckhouse.ru/modules/user-authz/v1.77/configuration.html#parameters-enablemultitenancy) модуля `user-authz`
  после обновления начинают действовать существующие RoleBinding и ClusterRoleBinding,
  которые ранее не учитывались из-за ограничений ClusterAuthorizationRule.
  Перед обновлением проверьте назначенные пользователям привязки RoleBinding и ClusterRoleBinding
  и скорректируйте или удалите те из них, которые не должны предоставлять доступ.

- Если в кластере DP используются кастомные роли устаревшей схемы RBACv2,
  после обновления сработает [алерт `D8UserAuthzLegacyRBACv2CustomRoleFound`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.77/reference/alerts.html#user-authz-d8userauthzlegacyrbacv2customrolefound).
  Такие роли необходимо перевести на новую схему до обновления на DP 1.78, иначе оно будет заблокировано.
  Порядок миграции описан [в FAQ модуля `user-authz`](https://deckhouse.ru/modules/user-authz/v1.77/faq.html#как-перевести-кастомные-роли-на-новую-схему-в-dp-178).

- Если конфигурация [модуля `metallb`](https://deckhouse.ru/modules/metallb/v1.77/) управляется через GitOps,
  перед обновлением временно отключите синхронизацию из вашего репозитория,
  а после обновления замените в репозитории конфигурацию BGP из ModuleConfig на кастомные ресурсы [MetalLoadBalancerConfiguration](https://deckhouse.ru/modules/metallb/v1.77/cr.html#metalloadbalancerconfiguration), [MetalLoadBalancerBGPPeer](https://deckhouse.ru/modules/metallb/v1.77/cr.html#metalloadbalancerbgppeer) и [MetalLoadBalancerPool](https://deckhouse.ru/modules/metallb/v1.77/cr.html#metalloadbalancerpool)
  и снова включите синхронизацию.

- Если в кластере используются политики NetworkPolicy с правилом `ipBlock: 0.0.0.0/0`, после обновления они начнут распространяться и на внутрикластерный трафик. Перед обновлением рекомендуется проверить и при необходимости скорректировать такие политики.

- В провайдерах AWS, Azure и GCP CNI по умолчанию изменён на Cilium.
  Перед созданием или обновлением кластера убедитесь, что используется ядро Linux версии не ниже 5.8,
  а сетевые политики и межсетевые экраны не блокируют UDP-порты, необходимые для работы Cilium в режиме VXLAN.
  Несоблюдение этих требований может привести к ошибкам при создании или обновлении кластера
  или к нарушению сетевой связности между узлами.
  Подробные требования приведены [в разделе «Сетевое взаимодействие»](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.77/reference/network_interaction.html).

- Провайдеры vSphere, Huawei Cloud, OpenStack и VCD переведены с Terraform на OpenTofu.
  Миграция выполняется автоматически и не требует ручных действий.

- Провайдеры Yandex Cloud и OpenStack переведены с Machine Controller Manager (MCM) на Cluster API (CAPI).
  Механизм управления определяется для каждой группы узлов CloudEphemeral отдельно. Существующие группы продолжают работать на MCM,
  а новые по умолчанию создаются на CAPI, поэтому в одном кластере могут быть группы обоих видов.
  Порядок перевода существующей группы приведён [в разделе «Как мигрировать группы узлов на Cluster API (CAPI)»](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.77/faq.html#как-мигрировать-группы-узлов-на-cluster-api-capi).

- Следующие модули теперь загружаются из внешних источников и развиваются в рамках отдельного релизного цикла
  (никаких ручных действий для миграции не требуется):

  - модули системы мониторинга:

    - `extended-monitoring`;
    - `log-shipper`;
    - `loki`;
    - `monitoring-custom`;
    - `monitoring-deckhouse`;
    - `monitoring-kubernetes`;
    - `monitoring-ping`;
    - `okmeter`;
    - `operator-prometheus`;
    - `prometheus`;
    - `prometheus-metrics-adapter`;
    - `prometheus-pushgateway`;
    - `upmeter`;

  - модуль `ingress-nginx`.

- Модуль `monitoring-kubernetes-control-plane` был объединён с модулем `control-plane-manager`.
  Мониторинг компонентов control plane теперь осуществляется модулем `control-plane-manager`.

- Обновлены данные [на странице «Сетевое взаимодействие компонентов платформы»](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.77/reference/network_interaction.html).
  Перечень изменений приведён [в разделе «Подсистема Network»](#подсистема-network).

### Подсистема Deckhouse

- [В модуль `deckhouse`](https://deckhouse.ru/modules/deckhouse/v1.77/) добавлена политика,
  запрещающая несистемным пользователям устанавливать и изменять лейбл `heritage`.
  Это предотвращает случайное создание ресурсов, которые DP может принять за собственные.

- Повышена надёжность обновления кластеров, использующих внешние модули (ModuleSource).
  Обновление начинается только после предварительной загрузки модулей,
  что исключает их временную недоступность в процессе обновления.

- В модуль `registry` добавлена поддержка установки кластера с хранилищем образов [в режиме `Local`](https://deckhouse.ru/modules/deckhouse/v1.77/configuration.html#parameters-registry-mode).
  Это позволяет разворачивать статические кластеры без доступа к внешнему хранилищу, в том числе в изолированных окружениях.

### Подсистема Kubernetes & Scheduling

- Изменения [в модуле `descheduler`](https://deckhouse.ru/modules/descheduler/v1.77/):

  - Добавлена метрика `descheduler_pod_evictions_total` с информацией о нагрузке, к которой относится вытесняемый под.

  - Добавлен дашборд Grafana «Workload Happiness», отражающий показатель happiness score у нагрузок,
    а также баланс нагрузки по узлам и историю активности модуля (вытеснения, применение стратегий, таймлайн).

- Изменения [в модуле `vertical-pod-autoscaler`](https://deckhouse.ru/modules/vertical-pod-autoscaler/v1.77/):

  - Добавлены [алерт `VerticalPodAutoscalerDeprecatedUpdateModeAuto`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.77/reference/alerts.html#vertical-pod-autoscaler-verticalpodautoscalerdeprecatedupdatemodeauto)
    и дашборд Grafana «VPA Deprecated Update Mode», позволяющие обнаружить объекты VerticalPodAutoscaler,
    использующие устаревший режим `updateMode: Auto`.

  - Повышена надёжность развёртывания вебхука `vertical-pod-autoscaler`.
    Исправлена проблема с порядком запуска компонентов, которая могла приводить к ошибкам во время обновления.

- Изменения [в модуле `control-plane-manager`](https://deckhouse.ru/modules/control-plane-manager/v1.77/):

  - Модуль переведён на новую внутреннюю реализацию управления компонентами control plane.
    Добавлены новые кастомные ресурсы [ControlPlaneNode](https://deckhouse.ru/modules/control-plane-manager/v1.77/cr.html#controlplanenode) и [ControlPlaneOperation](https://deckhouse.ru/modules/control-plane-manager/v1.77/cr.html#controlplaneoperation)
    для отслеживания состояния узлов и операций обновления компонентов control plane.

  - Добавлена автоматическая дефрагментация etcd,
    которая по умолчанию включена для мультимастерных кластеров и запускается при фрагментации выше 40%.
    [В настройках модуля](https://deckhouse.ru/modules/control-plane-manager/v1.77/configuration.html#parameters-etcd-defrag) можно задать расписание дефрагментации.

  - В ModuleConfig модуля перенесён ряд настроек и добавлена автоматическая миграция и алерты,
    уведомляющие о необходимости обновить конфигурацию:

    - настройки публикации Kubernetes API ([`publishAPI`](https://deckhouse.ru/modules/control-plane-manager/v1.77/configuration.html#parameters-apiserver-publishapi)) из модуля `user-authn`;

    - [параметр `encryptionAlgorithm`](https://deckhouse.ru/modules/control-plane-manager/v1.77/configuration.html#parameters-encryptionalgorithm) из ClusterConfiguration;

    - [параметр `resourcesRequests`](https://deckhouse.ru/modules/control-plane-manager/v1.77/configuration.html#parameters-resourcesrequests) для компонентов control plane из ModuleConfig `global`.

- В `kube-scheduler` добавлен патч, предотвращающий назначение новых подов на узлы,
  находящиеся в процессе плавного завершения работы (graceful shutdown).

- Ускорено обновление etcd в одномастерных кластерах.
  Устранены простои компонентов control plane, возникавшие во время обновления.

- Снижен риск троттлинга `kube-controller-manager` при интенсивной работе контроллеров.

- Ускорена подготовка подов к запуску за счёт параллельной загрузки нескольких образов контейнеров.

- В конфигурации kubelet включён по умолчанию feature gate `KubeletEnsureSecretPulledImages`
  для соответствия требованиям CIS Benchmark.

### Подсистема IAM

- Изменения [в модуле `user-authn`](https://deckhouse.ru/modules/user-authn/v1.77/):

  - Усилена защита аутентификации в Dex: добавлено [ограничение частоты запросов](https://deckhouse.ru/modules/user-authn/v1.77/configuration.html#parameters-ratelimit) для эндпоинтов аутентификации,
    [автоматическая блокировка](https://deckhouse.ru/modules/user-authn/v1.77/configuration.html#parameters-passwordpolicy-lockout) учётных записей LDAP/Crowd после серии неудачных попыток входа
    и [возможность вручную блокировать или разблокировать](https://deckhouse.ru/modules/user-authn/v1.77/cr.html#useroperation-v1-spec-target) внешние учётные записи.

  - Ресурс UserOperation теперь поддерживает постоянную блокировку пользователей ([`spec.lock.for: permanent`](https://deckhouse.ru/modules/user-authn/v1.77/cr.html#useroperation-v1-spec-lock-for)).
    Также расширены аудит-логи операций над учётными записями: теперь они содержат информацию об инициаторе операции,
    её типе и целевом пользователе.

  - Добавлен [ресурс DexProviderCheck](https://deckhouse.ru/modules/user-authn/v1.77/cr.html#dexprovidercheck) для проверки работоспособности провайдеров аутентификации (LDAP, OIDC и других).
    Он позволяет диагностировать проблемы с подключением и учётными данными до того, как они повлияют на вход пользователей.

  - В настройки парольной политики добавлен [уровень сложности `Custom`](https://deckhouse.ru/modules/user-authn/v1.77/configuration.html#parameters-passwordpolicy-custom),
    позволяющий гибко настраивать требования к паролям в соответствии с корпоративными стандартами.

  - [В новом поле `spec.podMetadata`](https://deckhouse.ru/modules/user-authn/v1.77/cr.html#dexauthenticator-v1-spec-podmetadata) кастомного ресурса DexAuthenticator добавлена возможность
    задавать пользовательские лейблы и аннотации, например, аннотации для управления сайдкар-контейнером Istio.

  - DexAuthenticator теперь корректно работает в неймспейсах с ResourceQuota и политиками,
    требующими лимиты ресурсов для всех контейнеров.
    Исправлена проблема, из-за которой под аутентификатора мог не запускаться.

- Изменения [в модуле `user-authz`](https://deckhouse.ru/modules/user-authz/v1.77/):

  - В DP 1.78 меняется схема лейблов агрегации ролевой модели RBACv2.
    Добавлен [алерт `D8UserAuthzLegacyRBACv2CustomRoleFound`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.77/reference/alerts.html#user-authz-d8userauthzlegacyrbacv2customrolefound), который обнаруживает кастомные роли устаревшей схемы.
    Такие роли необходимо перевести на новую схему до обновления на DP 1.78, иначе они перестанут работать,
    а обновление будет заблокировано. Порядок миграции описан [в FAQ модуля](https://deckhouse.ru/modules/user-authz/v1.77/faq.html#как-перевести-кастомные-роли-на-новую-схему-в-dp-178).

  - При включённой [настройке `enableMultiTenancy`](https://deckhouse.ru/modules/user-authz/v1.77/configuration.html#parameters-enablemultitenancy) права доступа пользователя
    теперь определяются объединением ClusterAuthorizationRule, AuthorizationRule и стандартных RBAC-правил (RoleBinding/ClusterRoleBinding).
    После обновления могут начать действовать существующие RBAC-привязки,
    которые раньше не учитывались из-за ограничений ClusterAuthorizationRule.
    Рекомендуется проверить такие привязки перед обновлением.
    Подробнее — [в подразделе «Совместное использование ClusterAuthorizationRule, AuthorizationRule и RBAC»](https://deckhouse.ru/modules/user-authz/v1.77/#совместное-использование-clusterauthorizationrule-authorizationrule-и-rbac).

  - Добавлен [алерт `D8UserAuthzPermissionBrowserUnavailable`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.77/reference/alerts.html#user-authz-d8userauthzpermissionbrowserunavailable),
    который уведомляет о недоступности сервиса просмотра прав пользователей (`permission-browser-apiserver`).

### Подсистема Security

- Изменения [в модуле `admission-policy-engine`](https://deckhouse.ru/modules/admission-policy-engine/v1.77/):

  - Исключения из SecurityPolicy (SecurityPolicyException) теперь можно задавать на уровне отдельного контейнера,
    а не только целиком на под.
    Это позволяет ослаблять требования безопасности для отдельного сайдкар- или init-контейнера,
    не снимая ограничения со всего пода.
    Подробнее — [в документации модуля](https://deckhouse.ru/modules/admission-policy-engine/v1.77/#исключения-из-политик-безопасности).

  - Добавлена встроенная политика ValidatingAdmissionPolicy [`deny-deckhouse-finalizers.deckhouse.io`](https://deckhouse.ru/modules/admission-policy-engine/v1.77/faq.html#встроенная-политика-для-финалайзеров),
    запрещающая вручную удалять финалайзеры `deckhouse.io` с ресурсов.
    Это предотвращает некорректное удаление объектов и появление orphan-ресурсов.

- В модуле `multitenancy-manager` добавлен [механизм предоставления cluster-wide-ресурсов проектам](https://deckhouse.ru/modules/multitenancy-manager/v1.77/usage.html#выдача-кластерных-ресурсов-проектам).
  Администратор DP теперь может определять, какие кластерные ресурсы доступны каждому проекту,
  а также задавать для них значения по умолчанию.
  Механизм может использоваться любыми модулями DP для публикации собственных кластерных ресурсов.

- Добавлена возможность получать список ресурсов сразу из всех доступных неймспейсов без cluster-wide прав.
  Команда `d8 k get <resource> -A --scope=<accessible|projects|system|project:NAME>` возвращает только те объекты,
  к которым у пользователя есть доступ, вместо ошибки `403 Forbidden`.
  Подробнее — [в разделе «Листинг ресурсов с фильтрацией по правам доступа»](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.77/admin/configuration/access/authorization/filtered-listing.html).

- ACL-фильтрация списка неймспейсов теперь поддерживает запросы с режимом `watch`.
  Команда `d8 k get ns -w` отображает изменения в реальном времени без необходимости повторного выполнения запроса.

- Компонент cainjector модуля `cert-manager` теперь [включается автоматически](https://deckhouse.ru/modules/cert-manager/v1.77/configuration.html#parameters-enablecainjector) при обнаружении ресурсов,
  использующих CA-инъекцию `cert-manager`.
  Больше не требуется включать его вручную или постоянно держать запущенным.

### Подсистема Cluster & Infrastructure

- Изменения в `dhctl` (CLI-установщик):

  - Добавлена предварительная проверка длины имени диска для облачных провайдеров.
    Если имя превышает допустимый лимит, установка прерывается ещё до создания инфраструктуры.

  - Улучшен интерактивный режим `dhctl`: добавлена область с логами текущих операций, а вывод стал компактнее,
    благодаря отображению прогресса вместо потока служебных сообщений.
    Полные логи по-прежнему доступны в режиме отладки и при неинтерактивном запуске.

  - Доработана предварительная проверка пользователя `deckhouse`.
    Повторный бутстрап корректно обрабатывает уже существующего пользователя,
    а дополнительные проверки помогают избежать проблем с правами доступа.

  - Исправлены проблемы с очисткой временных процессов и SSH-соединений после выполнения команд `converge` и `destroy`.

  - Исправлена работа команды `dhctl lock release` в интерактивном режиме.

  - Исправлены ошибки команды `dhctl converge-migration`, которые в отдельных сценариях могли приводить к сбою миграции.

  - Повышена надёжность операций `converge` для control plane.
    Проверки выполняются в более корректном порядке, а сообщения о состоянии etcd стали информативнее.

- Изменения [в модуле `node-manager`](https://deckhouse.ru/modules/node-manager/v1.77/):

  - Добавлен [Instance API версии v1alpha2](https://deckhouse.ru/modules/node-manager/v1.77/cr.html#instance).
    Информация о состоянии и ошибках инстансов теперь собрана в одном ресурсе, что упрощает диагностику.

  - Для AWS Spot-инстансов сокращено время ожидания создания MachineDeployment.
    Если AWS не может выделить Spot-инстансы из-за нехватки доступной ёмкости, повторные попытки создания начинаются быстрее.

  - В ресурс NodeGroup добавлен [параметр `spec.kubelet.seccompDefault`](https://deckhouse.ru/modules/node-manager/v1.77/cr.html#nodegroup-v1-spec-kubelet-seccompdefault),
    позволяющий включить seccomp-профиль RuntimeDefault по умолчанию для всех нагрузок без явных seccomp-настроек.

- Для CSI Controller в модулях всех облачных провайдеров уменьшена вероятность ложных перезапусков
  при кратковременных задержках за счёт увеличения таймаута liveness probe.

- Изменения [в модуле `cloud-provider-dvp`](https://deckhouse.ru/modules/cloud-provider-dvp/v1.77/):

  - Реализована поддержка live-миграции дисков между StorageClass без остановки виртуальной машины.
    Миграция выполняется автоматически при изменении StorageClass.

  - Конфигурация модуля перешла на единый контракт ModuleConfig.
    Permanent- и Ephemeral-узлы настраиваются одинаково через InstanceClass и NodeGroup, без отдельного ProviderClusterConfiguration.
    Это упрощает настройку кластера, позволяет версионировать и конвертировать схемы без нарушения совместимости
    и готовит облачные провайдеры к независимому релизному циклу вне ядра DP.
    Подробнее — [в подразделе «Кластер и инфраструктура»](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.77/faq.html#subsystem-cluster-infrastructure) FAQ DP.

  - Исправлена проблема, из-за которой сервисы типа LoadBalancer могли оставаться в состоянии `Pending`,
    а родительский балансировщик не создавался.
    Улучшена обработка конфликтов при обновлении ServiceWithHealthchecks и синхронизация статуса балансировщика.

  - Для StorageClass, созданных через Cluster API кластеров, теперь всегда используется режим `WaitForFirstConsumer`
    независимо от конфигурации родительского кластера.
    Также при обновлении автоматически пересоздаются управляемые StorageClass с несовместимым `volumeBindingMode`.
    Это устраняет проблему, которая могла блокировать обновление и синхронизацию кластеров
    из-за неизменяемого поля `volumeBindingMode`.

- В модулях `cloud-provider-openstack`, `cloud-provider-huaweicloud`, `cloud-provider-vsphere` и `cloud-provider-vcd`
  вместо Terraform теперь используется OpenTofu.
  Это позволяет использовать открытую инфраструктурную платформу, совместимую с Terraform,
  снижает зависимость от изменений лицензирования Terraform
  и унифицирует работу провайдера с остальными cloud-provider-модулями, использующими OpenTofu.

- Провайдеры OpenStack и Yandex Cloud теперь работают на базе Cluster API,
  отраслевого стандарта управления машинными ресурсами в Kubernetes.
  Для плавного перехода сохранена поддержка legacy-режима на базе Machine Controller Manager (MCM).
  Существующие группы узлов продолжают работать на MCM, а новые создаются на Cluster API.

- [В модуле `cloud-provider-huaweicloud`](https://deckhouse.ru/modules/cloud-provider-huaweicloud/v1.77/) исправлена обработка удаления виртуальных машин,
  что повышает надёжность очистки ресурсов и предотвращает ложные ошибки при удалении.
  Виртуальные машины, находящиеся в состоянии удаления более 24 часов, теперь помечаются соответствующим статусом,
  что упрощает диагностику проблем.

- [В модуле `cloud-provider-vsphere`](https://deckhouse.ru/modules/cloud-provider-vsphere/v1.77/) обновлены версии CSI plugin и CSI Syncer,
  а также устранены известные уязвимости в Cloud Controller Manager, CSI plugin и Terraform Manager.
  Это повышает безопасность интеграции и обеспечивает использование актуальных версий компонентов.

- [В модуле `cloud-provider-vcd`](https://deckhouse.ru/modules/cloud-provider-vcd/v1.77/) реализована поддержка аннотации `vcd.cpi.flant.com/load-balancer-ip`
  для сервисов типа LoadBalancer.
  Она позволяет назначить заранее определённый внешний IP-адрес балансировщику.
  Если одновременно указаны аннотация и поле `spec.loadBalancerIP`, приоритет имеет аннотация.

### Подсистема Network

- Обновлён состав [сетевых портов, используемых платформой](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.77/reference/network_interaction.html).

  - Добавлены записи:

    - `4217/TCP` — метрики агента модуля `storage-status`;
    - `4264/TCP` — проверка работоспособности компонента `safe-updater` модуля `node-local-dns`;
    - `4265/TCP` — профилирование работы компонента `safe-updater` модуля `node-local-dns` с помощью pprof;
    - `4266/TCP` — метрики CSI-контроллера модуля `csi-scsi-generic`;
    - `4267/TCP` — метрики CSI-агентов модуля `csi-scsi-generic`;
    - `4268/TCP` — метрики CSI-агентов модуля `sds-replicated-volume`;
    - `4273/TCP` — метрики DRBD агента модуля `sds-replicated-volume`;
    - `4274/TCP` — метрики DRBD агента модуля `sds-replicated-volume` (порт, на который прокси перенаправляет запросы);
    - `4275/TCP` — проверка работоспособности компонента `agent` модуля `sdn`;
    - `4276/TCP` — метрики API-сервера Permission Browser модуля `user-authz`;
    - `4277/TCP` — порт агента узла автодиагностики алертов модуля `observability` (`alert-diagnostics-node-agent`) для запросов контроллера диагностики и проверок связности между агентами узлов.
      На этом же порту агент отвечает на пробы работоспособности и отдаёт метрики на `127.0.0.1`;
    - `4278/TCP` — проверка работоспособности CSI-агентов модуля `csi-mind-ustor`;
    - `4279/TCP` — проверка работоспособности CSI-контроллера модуля `csi-hitachi`;
    - `4282/TCP` — скачивание утилиты `rpp-get` из `registry-packages-proxy`;
    - `4284/TCP` — метрики хранилища модуля `registry` (локальный порт на `127.0.0.1`, к которому обращается `kube-rbac-proxy`).
      Порт занят на каждом master-узле, но трафик между узлами через него не идёт и правило файрвола для него не требуется;
    - `4285/TCP` — метрики хранилища модуля `registry`;
    - `4290/TCP` — вебхук-обработчик компонента `node-controller` модуля `node-manager`;
    - `4291/TCP` — метрики компонента `node-controller` модуля `node-manager`;
    - `4292/TCP` — проверка работоспособности компонента `node-controller` модуля `node-manager`;
    - `4296/TCP` — метрики компонента `control-plane-manager`.

  - Удалены записи:

    - `4250/TCP` — проверка работоспособности CSI-контроллера модуля `sds-local-volume`;
    - `4271/TCP` — проверка работоспособности CSI-контроллера модуля `sds-replicated-volume`;
    - `4272/TCP` — метрики CSI-контроллера модуля `sds-replicated-volume`;
    - `4294/TCP` — метрики `ipv4-options-guard` агентов модулей `cni-flannel` и `cni-simple-bridge`.

- Изменения [в модуле `istio`](https://deckhouse.ru/modules/istio/v1.77/):

  - Добавлена поддержка Istio 1.27.
    Пользователи получают доступ к новым возможностям последней версии Istio в безоператорном режиме.

  - Расширена поддержка ambient mesh.
    [Новые настройки](https://deckhouse.ru/modules/istio/v1.77/configuration.html#parameters-ambient) позволяют управлять ambient mesh более явно, использовать waypoint-прокси для L7-обработки трафика,
    а также применять протокол HBONE для шифрования трафика между подами
    без необходимости запускать сайдкар-контейнер в каждом поде.

- Изменения [в модуле `cni-cilium`](https://deckhouse.ru/modules/cni-cilium/v1.77/):

  - В новой версии модуля изменено поведение NetworkPolicy с правилом `ipBlock: 0.0.0.0/0`.
    Теперь оно распространяется в том числе на внутрикластерный трафик.

  - Снижено потребление CPU агентами Cilium.
    Высвобождённые ресурсы становятся доступны пользовательским нагрузкам.

- Изменения [в модуле `ingress-nginx`](https://deckhouse.ru/modules/ingress-nginx/):

  - Добавлена поддержка IngressNginxController v1.15.

  - Обновлена формула расчёта нагрузки подов Ingress NGINX Controller
    для горизонтального масштабирования инлетов LoadBalancer, LoadBalancerWithProxyProtocol и LoadBalancerWithSSLPassthrough.
    Контроллер теперь своевременно добавляет и удаляет реплики — поведение под нагрузкой стало стабильнее.

  - API IngressNginxController обновлён до v2.
    Настройки контроля потребления ресурсов `spec.resourcesRequests` заменены
    на [расширенные настройки `spec.resourcesManagement`](https://deckhouse.ru/modules/ingress-nginx/cr.html#ingressnginxcontroller-v2-spec-resourcesmanagement), добавлена поддержка resource limits.
    Совместимость с API v1 сохраняется автоматически.

  - Реализована изолированная валидация конфигурации,
    что позволило восстановить полноценную проверку конфигурации NGINX без снижения уровня безопасности.

- [В модуле `cilium-hubble`](https://deckhouse.ru/modules/cilium-hubble/v1.77/) добавлена авторизация для веб-интерфейса Hubble.
  Доступ к сетевой телеметрии кластера теперь можно ограничить по группам пользователей для повышения безопасности.

- [В модуле `metallb`](https://deckhouse.ru/modules/metallb/v1.77/) конфигурация режима BGP перенесена из ModuleConfig
  в отдельные кастомные ресурсы [MetalLoadBalancerPool](https://deckhouse.ru/modules/metallb/v1.77/cr.html#metalloadbalancerpool), [MetalLoadBalancerBGPPeer](https://deckhouse.ru/modules/metallb/v1.77/cr.html#metalloadbalancerbgppeer), и [MetalLoadBalancerConfiguration](https://deckhouse.ru/modules/metallb/v1.77/cr.html#metalloadbalancerconfiguration).
  Существующая конфигурация будет мигрирована автоматически — ручных изменений в кластере не потребуется.
  Все новые настройки BGP необходимо вносить через соответствующие ресурсы.

Полный список изменений, включая перечень обновлённых компонентов,
доступен в [журнале изменений (changelog)](https://github.com/deckhouse/deckhouse/blob/main/CHANGELOG/CHANGELOG-v1.77.md) на GitHub.

## Версия 1.76

### Обратите внимание

- [Компонент fencing-agent](https://deckhouse.ru/modules/node-manager/v1.76/cr.html#nodegroup-v1-spec-fencing-mode) модуля `node-manager` переведён на gossip-протокол ([библиотека memberlist](https://github.com/hashicorp/memberlist))
  для распределённого мониторинга состояния узлов.
  Это снижает риск ложных перезагрузок worker-узлов при недоступности control plane или высокой нагрузке на API-сервер.

- Исправлена проблема, при которой `cluster-autoscaler` впадал в тупиковое состояние
  после неудачного создания машины в облаке при ошибках создания машин, отличных от `ResourceExhausted`.
  Теперь кластер автоматически восстанавливает способность к масштабированию при временных сбоях облачного провайдера.

### Подсистема Deckhouse

- Добавлена возможность развертывания кластера DP с использованием [режима `Proxy`](https://deckhouse.ru/modules/deckhouse/v1.76/configuration.html#parameters-registry-proxy) для доступа к хранилищу образов.

- `Kubectl` на узлах кластера заменен на алиас `d8 k` ([утилита Deckhouse CLI](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.76/cli/d8/)).

- Изменения в `dhctl` (CLI-установщик):

  - Добавлена возможность запускать `dhctl` как отдельный бинарный файл
    без предварительной загрузки полного образа со всеми зависимостями.
    Необходимые компоненты загружаются из хранилища образов по ходу выполнения операции,
    сокращая время загрузки и инициализации.

  - Добавлена валидация публичных SSH-ключей.
    Некорректные ключи теперь выявляются до этапа, на котором они могут привести к ошибкам подключения к созданным узлам.

  - Исправлена обработка TLS-сертификатов для хранилищ образов.
    Теперь вместе с пользовательским центром сертификации (CA) используется системный пул сертификатов.

  - Добавлена проверка InstanceClass перед установкой на соответствие выбранному облачному провайдеру.
    Это позволяет заранее обнаруживать некорректную конфигурацию
    и останавливать установку до создания объектов в облачной инфраструктуре.

  - Исправлена настройка неймспейсов во время бутстрапа.
    Теперь `dhctl` обновляет настройки даже если неймспейс уже существует.

- Повышена отказоустойчивость мультимастерного режима.
  Версии Kubernetes теперь корректно определяются при частичной недоступности master-узлов,
  а kube-apiserver больше не направляет запросы на etcd-узлы в статусе `learner`.

### Подсистема Kubernetes & Scheduling

- [В ConfigMap `d8-cluster-kubernetes`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.76/admin/configuration/platform-scaling/control-plane/updating-and-versioning.html#мониторинг-процесса-обновления-kubernetes) добавлена информация о поддерживаемых версиях Kubernetes (`supportedVersions`),
  доступных для обновления и понижения версиях (`availableVersions`),
  а также о текущей автоматически обновляемой версии (`automaticVersion`).

- Изменения [в модуле `descheduler`](https://deckhouse.ru/modules/descheduler/v1.76/):

  - Модуль обновлён до версии 0.35.1.
    Добавлена поддержка фильтрации неймспейсов с помощью [механизма label selector](https://deckhouse.ru/modules/descheduler/v1.76/cr.html#descheduler-v1alpha2-spec-namespacelabelselector) и дополнительные улучшения.
    Полный список доработок доступен [в истории изменений модуля](https://github.com/kubernetes-sigs/descheduler/releases/tag/v0.35.1).

  - В настройки модуля добавлен [параметр `deschedulingInterval`](https://deckhouse.ru/modules/descheduler/v1.76/configuration.html#parameters-deschedulinginterval).
    Он позволяет задать частоту запуска цикла перераспределения подов: `Frequent`, `Moderate` или `Rare`.

  - Добавлена [стратегия `RemovePodsHavingTooManyRestarts`](https://deckhouse.ru/modules/descheduler/v1.76/cr.html#descheduler-v1alpha2-spec-strategies-removepodshavingtoomanyrestarts).
    Она вытесняет поды, у которых суммарное число перезапусков контейнеров превышает заданный порог,
    освобождая ресурсы узлов от подов в состоянии `CrashLoopBackOff`.

  - Модуль теперь [автоматически использует Kubernetes Metrics API](https://deckhouse.ru/modules/descheduler/v1.76/#поставщик-метрик), если в кластере доступна API-группа `metrics.k8s.io`.
    Это позволяет стратегиям учитывать реальные данные потребления ресурсов.

- [Модуль `vertical-pod-autoscaler`](https://deckhouse.ru/modules/vertical-pod-autoscaler/v1.76/) обновлён до версии 1.6.0. Ключевые изменения:

  - [Режим `InPlaceOrRecreate`](https://deckhouse.ru/modules/vertical-pod-autoscaler/v1.76/cr.html#verticalpodautoscaler-v1-spec-updatepolicy-updatemode) теперь используется по умолчанию. В этом режиме VPA пытается изменить `requests` и `limits` пода без его перезагрузки (in-place-обновления).

  - Уменьшена вероятность перезапуска пода при невозможности in-place-обновления (флаг `--in-place-skip-disruption-budget` контроллера), а также, при in-place-обновлениях не учитывается [значение `minReplicas`](https://deckhouse.ru/modules/vertical-pod-autoscaler/v1.76/cr.html#verticalpodautoscaler-v1-spec-updatepolicy-minreplicas).

- Рекомендации VPA по памяти теперь округляются до 64 MiB. Это делает значения более читаемыми и снижает число перезапусков подов, вызванных небольшими колебаниями рекомендаций.

- Для Kubernetes 1.34 и выше по умолчанию включён [feature gate `DRAExtendedResource`](https://kubernetes.io/docs/reference/command-line-tools-reference/feature-gates/#DRAExtendedResource), необходимый для работы модулей.

- Добавлен [алерт `D8EtcdHighRequestsLatency`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.76/reference/alerts.html#control-plane-manager-d8etcdhighrequestslatency), который сообщает о задержке запросов к etcd. Подобные задержки могут приводить к таймаутам API-сервера. Также добавлена соответствующая метрика для дашборда «Control Plane Status».

### Подсистема IAM

- Изменения [в модуле `user-authn`](https://deckhouse.ru/modules/user-authn/v1.76/):

  - Отключён небезопасный [OAuth 2.0 Implicit Flow](https://datatracker.ietf.org/doc/html/draft-ietf-oauth-security-topics#name-implicit-grant).
    В этом потоке access-токен передаётся в URL-фрагменте, что повышает риск его утечки
    (например, через заголовок `Referer`, историю браузера или логи).
    Интеграции, использующие Authorization Code Flow, не затрагиваются.

  - Добавлена поддержка стандарта аутентификации SAML 2.0 [через ресурс DexProvider](https://deckhouse.ru/modules/user-authn/v1.76/cr.html#dexprovider-v1-spec-saml).
    Кластер DP теперь можно подключать к таким провайдерам, как AD FS, Okta, Keycloak, OneLogin и Shibboleth.

  - Для SAML-провайдера реализована поддержка refresh-токенов на стороне Dex.
    Это позволяет DexAuthenticator и kubeconfig-generator обновлять токены без повторного входа пользователя вручную.

  - Добавлена поддержка механизма Single Logout (SLO) для SAML.
    Провайдер может завершить сессию пользователя через `/saml/slo/{connector}`.

  - Исправлена проблема с устаревшим кешем на странице входа.
    В URL-адрес CSS-файла добавлен параметр `cache` с идентификатором сборки Dex.

- При [включенном режиме мультитенантности](https://deckhouse.ru/modules/user-authz/v1.76/configuration.html#parameters-enablemultitenancy) пользователи без прав доступа, настроенных через ClusterAuthorizationRule,
  больше не видят все неймспейсы кластера в веб-интерфейсе Deckhouse.
  Теперь применяется поведение deny-by-default: без явно заданных правил пользователь получает пустой список неймспейсов.
  Ограничение не касается привилегированных групп (`system:masters`, `kubeadm:cluster-admins`).
  В документацию модуля `user-authz` добавлен [подраздел с примером конфигурации](https://deckhouse.ru/modules/user-authz/v1.76/usage.html#пример-выдачи-прав-на-все-неймспейсы) для выдачи прав на все неймспейсы.

- В изолированных проектах добавлена поддержка [модуля `service-with-health-checks`](https://deckhouse.ru/modules/service-with-healthchecks/v1.76/).
  В шаблон проекта добавлено исключение NetworkPolicy для неймспейса `d8-service-with-healthchecks`,
  что позволяет агентам модуля выполнять проверки доступности сервисов и корректно работать в условиях сетевой изоляции.

### Подсистема Security

- Gatekeeper обновлён до версии 3.22.0, Ratify — до версии 1.4.0.
  Унифицировано поведение CEL- и Rego-политик, добавлен доступ к неймспейс-контексту в политиках,
  а также CLI-инструмент для бенчмаркинга политик.

- [Настройка `denyVulnerableImages`](https://deckhouse.ru/modules/operator-trivy/configuration.html#parameters-denyvulnerableimages) перенесена из модуля `admission-policy-engine` в `operator-trivy`.
  Теперь `operator-trivy` является единым владельцем логики запрета запуска уязвимых образов.

- [Модуль `cert-manager`](https://deckhouse.ru/modules/cert-manager/v1.76/) обновлён до версии 1.20.0.
  В новой версии добавлена поддержка Azure DNS Private Zones в DNS01 challenge
  и новая аннотация `acme.cert-manager.io/http01-ingress-ingressclassname` для переопределения IngressClass в HTTP-01 solvers,
  а также учтены исправления безопасности.

- [В модуле `multitenancy-manager`](https://deckhouse.ru/modules/multitenancy-manager/v1.76/) обновлены уязвимые Go-зависимости `go-jose`, `golang.org/x/crypto`, `golang.org/x/net`, `grpc`, `protobuf` и ряд других.

### Подсистема Cluster & Infrastructure

- Изменения [в модуле `node-manager`](https://deckhouse.ru/modules/node-manager/v1.76/):

  - Исправлена генерация событий draining hook. Исправление улучшает наблюдаемость процесса удаления узлов.

  - Исправлено состояние StaticInstance, из-за которого CAPI мог бесконечно ожидать удаления инфраструктуры.
    Исправление предотвращает бесконечные циклы очистки и повторной постановки в очередь
    и позволяет продолжить восстановление или пересоздание машины в обычном режиме.

  - Apiserver-proxy переведён с NGINX на нативную Go-реализацию.
    Это повышает стабильность распределения трафика и ускоряет переподключение при обрыве соединения.

- Изменения [в модуле `cloud-provider-dvp`](https://deckhouse.ru/modules/cloud-provider-dvp/v1.76/):

  - Добавлена поддержка гибридных кластеров.
    Статические master-узлы и облачные worker-узлы теперь можно использовать в одном кластере.

  - Повышена надёжность установки и выполнения `converge`.
    Переработан механизм ожидания готовности ресурсов и добавлен механизм fail-fast для части ошибок при создании инфраструктуры.

  - Для дочерних кластеров, создаваемых через Cluster API,
    добавлено автоматическое наследование StorageClass по умолчанию из родительского кластера.

  - Исправлена логика обработки жизненного цикла виртуальных машин.
    Это снижает вероятность возникновения проблем при удалении виртуальных машин и связанных объектов.

  - Добавлена поддержка [параметра `masterNodeGroup.instanceClass.additionalDisks`](https://deckhouse.ru/modules/cloud-provider-dvp/v1.76/cluster_configuration.html#dvpclusterconfiguration-masternodegroup-instanceclass-additionaldisks),
    позволяющего настраивать дополнительные диски для master-узлов.

- Изменения [в модуле `cloud-provider-aws`](https://deckhouse.ru/modules/cloud-provider-aws/v1.76/):

  - Логика освобождения узла от нагрузок при завершении Spot Instance перенесена в DP.
    Это делает обработку spot-узлов более единообразной.
  - Исправлена обработка регионов, где ещё не поддерживается API DescribeInstanceTopology.
    Это снижает число ложных ошибок IAM.

- Изменения [в модуле `cloud-provider-openstack`](https://deckhouse.ru/modules/cloud-provider-openstack/v1.76/):

  - Добавлена поддержка режима `ipMode: Proxy` для `LoadBalancer` в Kubernetes версии 1.32 и старше.

  - Добавлен [параметр `csiDriver.fsGroupPolicy`](https://deckhouse.ru/modules/cloud-provider-openstack/v1.76/configuration.html#parameters-csidriver-fsgrouppolicy) для CSI-драйвера, определяющий,
    поддерживает ли том изменение владельца и прав доступа перед монтированием.

- Изменения [в модуле `cloud-provider-vsphere`](https://deckhouse.ru/modules/cloud-provider-vsphere/v1.76/):

  - В модуле включён CSI snapshotter, который добавляет возможность создания снимков томов.

  - Исправлено обнаружение зон и datastore. Теперь учитываются только зоны, указанные в конфигурации провайдера.

- [В модуле `cloud-provider-azure`](https://deckhouse.ru/modules/cloud-provider-azure/v1.76/) добавлена поддержка NVMe-дисков для виртуальных машин Gen2.

- В ресурс GCPInstanceClass модуля `cloud-provider-gcp` добавлены параметры [`enableNestedVirtualization`](https://deckhouse.ru/modules/cloud-provider-gcp/v1.76/cr.html#gcpinstanceclass-v1-spec-enablenestedvirtualization) и [`additionalDisks`](https://deckhouse.ru/modules/cloud-provider-gcp/v1.76/cr.html#gcpinstanceclass-v1-spec-additionaldisks),
  позволяющие настраивать узлы для нагрузок, использующих виртуализацию, и сценарии хранения данных.

- [В модуле `cloud-provider-yandex`](https://deckhouse.ru/modules/cloud-provider-yandex/v1.76/) исправлена проблема,
  из-за которой удаление `externalIPAddresses` могло приводить к ошибке выполнения `converge`.

- Провайдеры DVP, Huawei Cloud и zVirt переведены на контракт Cluster API `v1beta2`.

- Для облачных провайдеров Huawei Cloud и VCD включены проверки политик безопасности
  и добавлены необходимые ресурсы SecurityPolicyException для инфраструктурных компонентов.

### Подсистема Network

- Добавлена поддержка обработки входящего трафика через Gateway API с помощью [модуля `alb`](https://deckhouse.ru/modules/alb/).

- Изменения в модуле [`cni-cilium`](https://deckhouse.ru/modules/cni-cilium/v1.76/):

  - Добавлена поддержка синхронизации conntrack-таблиц между узлами для обеспечения бесшовной живой миграции виртуальных машин.

  - Добавлена поддержка ответов на ICMP-запросы (`ping`) по ExternalIP для сервисов с `type: LoadBalancer` при использовании MetalLB.

- Реализован [механизм переключения между поддерживаемыми CNI-плагинами](guides/cni-migration.html) в кластере DP.

- В модуле `node-local-dns` добавлена возможность отключения резолвинга DNS-запросов по IPv6 с помощью [параметра `disableIPv6`](https://deckhouse.ru/modules/node-local-dns/v1.76/configuration.html#parameters-disableipv6).

Полный список изменений, включая перечень обновлённых компонентов,
доступен в [журнале изменений (changelog)](https://github.com/deckhouse/deckhouse/blob/main/CHANGELOG/CHANGELOG-v1.76.md) на GitHub.

## Версия 1.75

### Обратите внимание

- Добавлена поддержка Kubernetes 1.35 и прекращена поддержка Kubernetes 1.30.
  В будущих релизах DKP будет прекращена поддержка Kubernetes 1.31.
  Версия Kubernetes используемая по умолчанию изменена на 1.33 (параметр [`kubernetesVersion`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.75/reference/api/cr.html#clusterconfiguration-kubernetesversion) установлен в `Automatic`).

- Обновление до версии DKP 1.75 будет заблокировано,
  если в кластере используется одна из следующих устаревших версий компонентов (их поддержка прекращена):
  - IngressNginxController v1.9;
  - Istio v1.19.

- В DKP 1.75.0–1.75.3 сразу после установки кластера может срабатывать алерт `PodSecurityStandardsViolation`.
  Это происходит, если у неймспейса `d8-system` отсутствует лейбл `heritage=deckhouse`,
  из-за чего политики Pod Security Standards могут ошибочно применяться к системным подам DKP.
  Проблема исправлена в DKP 1.75.4.

  В кластерах, установленных на версиях DKP 1.75.0–1.75.3, добавьте необходимый лейбл вручную с помощью следующей команды:

  ```shell
  d8 k --as=system:sudouser label namespace d8-system heritage=deckhouse
  ```

- Изменения в поддержке версий Istio:
  - прекращена поддержка Istio 1.19;
  - версия Istio 1.21 признана устаревшей, и её поддержка будет прекращена в будущих версиях DKP.
    Чтобы обновить Istio, воспользуйтесь [инструкцией](https://deckhouse.ru/modules/istio/v1.75/examples.html#обновление-istio).

- Начиная с Kubernetes 1.35, на узлах кластера DKP должен использоваться механизм cgroup v2.
  Предыдущая версия (cgroup v1) [объявлена устаревшей](https://github.com/kubernetes/kubernetes/blob/master/CHANGELOG/CHANGELOG-1.35.md#no-really-you-must-read-this-before-you-upgrade-1).
  В случае, если на узле не поддерживается cgroup v2, появится алерт [D8NodeCgroupV2NotSupported](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.75/reference/alerts.html#node-manager-d8nodecgroupv2notsupported).
  Подробнее о переходе на cgroup v2 можно почитать в [документации Kubernetes](https://kubernetes.io/docs/concepts/architecture/cgroups/#migrating-cgroupv2).

- Начиная с Kubernetes 1.36, на узлах кластера DKP должен использоваться container runtime containerd v2.
  Поддержка containerd v1 [будет прекращена](https://kubernetes.io/blog/2025/08/27/kubernetes-v1-34-release/#kubernetes-to-end-containerd-1-x-support-in-v1-36).
  В случае, если на узле не поддерживается containerd v2, появится алерт [D8NodeContainerdV2NotSupported](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.75/reference/alerts.html#node-manager-d8nodecontainerdv2notsupported).

- Модуль [`vertical-pod-autoscaler`](https://deckhouse.ru/modules/vertical-pod-autoscaler/v1.75/) обновлен с версии 1.4.1 до [1.5.1](https://github.com/kubernetes/autoscaler/releases/tag/vertical-pod-autoscaler-1.5.1).
  Начиная с версии 1.5.0, режим обновления `updateMode: Auto` [объявлен устаревшим](https://github.com/kubernetes/autoscaler/pull/8426).
  Для пользовательских VPA рекомендуется заменить `updateMode: Auto` на [`updateMode: InPlaceOrRecreate`](https://deckhouse.ru/modules/vertical-pod-autoscaler/v1.75/cr.html#verticalpodautoscaler-v1-spec-updatepolicy-updatemode).
  Подробнее об этом режиме обновления можно почитать в [разделе документации про вертикальное масштабирование](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.75/architecture/kubernetes-and-scheduling/vpa.html#режимы-работы-vpa).

- При выпуске новых сертификатов с использованием модуля [`cert-manager`](https://deckhouse.ru/modules/cert-manager/v1.75/) также происходит перевыпуск приватного ключа сертификата. Это необходимо для предотвращения потенциальных рисков безопасности.

- Для подов, обрабатывающих HTTP-01 challenge через ресурсы Issuer и ClusterIssuer, заданы resource requests по умолчанию.
  Теперь при создании такие поды потребляют часть общей квоты ресурсов кластера и проекта.

- Модуль [`operator-trivy`](https://deckhouse.ru/modules/operator-trivy/) теперь загружается из внешнего источника и развивается в рамках отдельного релизного цикла.
  Никаких ручных действий для миграции не требуется.

### Подсистема Deckhouse

- В ресурс ModuleSource добавлен [параметр `scanInterval`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.75/reference/api/cr.html#modulesource-v1alpha1-spec-scaninterval), позволяющий управлять частотой проверки хранилища образов контейнеров на наличие новых модулей и их версий.

- Добавлен режим выделенного узла с лейблом `node.deckhouse.io/etcd-arbiter`, на котором запускается только etcd, без компонентов control plane.
  Это позволяет развернуть отказоустойчивый кластер по схеме 2 master-узла + выделенный etcd-узел
  со сниженными требованиями к ресурсам по сравнению с классической схемой из трёх полноценных master-узлов.
  Подробнее о настройке режима можно почитать в [разделе документации про управление режимом высокой доступности](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.75/admin/configuration/high-reliability-and-availability/enable.html#настройка-режима-ha-c-двумя-master-узлами-и-arbiter-узлом).

- Добавлены новые [режимы работы](https://deckhouse.ru/modules/registry/v1.75/#описание) модуля `registry`:
  **Proxy** (с кешированием образов) и **Local** (для изолированных сред).
  Новые режимы поддерживаются только для уже развёрнутых статичных кластеров и пока не доступны при развертывании кластера DKP.

- Параметры доступа к хранилищу образов теперь можно задавать через [настройки модуля `deckhouse`](https://deckhouse.ru/modules/deckhouse/v1.75/configuration.html#parameters-registry) при установке кластера DKP.
  Добавлена возможность развертывания кластера DKP с использованием режимов [Direct](https://deckhouse.ru/modules/deckhouse/v1.75/configuration.html#parameters-registry-direct) и [Unmanaged](https://deckhouse.ru/modules/deckhouse/v1.75/configuration.html#parameters-registry-unmanaged).
  Сохранён режим совместимости Legacy Unmanaged (через [InitConfiguration](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.75/reference/api/cr.html#initconfiguration-deckhouse-imagesrepo)).
  При отсутствии явной конфигурации режим выбирается автоматически.

- Добавлена проверка используемой оболочки пользователя:
  если используется не bash, утилита `dhctl` теперь выводит понятное сообщение об ошибке.

- Добавлена проверка StaticInstance перед установкой DKP по соответствующим SSHCredentials,
  чтобы утилита `dhctl` не сообщала о готовности до фактического завершения развертывания кластера.

- Расширено тестовое покрытие проверок перед установкой (preflight checks) для повышения предсказуемости развертывания кластера.

- В bashible частично сокращено использование netcat, что снижает количество срабатываний со стороны систем безопасности.

- Исправлена проблема, из-за которой невозможно было продолжить установку кластера после прерывания процесса установки.

- Исправлена логика удаления объекта Node при выполнении `converge`.
  Теперь узел корректно удаляется из кластера после уничтожения соответствующей виртуальной машины.

- Исправлена работа флага `--skip-resources` при выполнении `dhctl destroy`.Теперь указанные ресурсы корректно пропускаются.

### Подсистема Kubernetes & Scheduling

- Новый компонент `update-observer` модуля [`control-plane-manager`](https://deckhouse.ru/modules/control-plane-manager/v1.75/) позволяет отслеживать в реальном времени
  статус обновления компонентов control plane (kube-apiserver, kube-scheduler, kube-controller-manager) и kubelet на узлах.
  Это позволяет оперативно выявлять расхождения и устраняет «слепые зоны» при обновлении Kubernetes.

- Для всех ресурсов VPA, управляемых DKP, режим обновления `updateMode: Auto` автоматически заменён на [`updateMode: InPlaceOrRecreate`](https://deckhouse.ru/modules/vertical-pod-autoscaler/v1.75/cr.html#verticalpodautoscaler-v1-spec-updatepolicy-updatemode).
  Для кластеров с Kubernetes версии 1.32 и ниже автоматически включается [экспериментальная функция (feature gate)](https://deckhouse.ru/modules/control-plane-manager/v1.75/#feature-gates) `InPlacePodVerticalScaling`
  в компонентах control plane (kube-apiserver, kube-scheduler, kube-controller-manager) и kubelet.
  Это позволяет изменять ресурсы подов без их пересоздания.

- Модуль [`descheduler`](https://deckhouse.ru/modules/descheduler/v1.75/) обновлен до версии 0.34. Основные изменения:
  - приоритетное выселение подов — теперь модуль в первую очередь выселяет поды с большим количеством перезапусков,
    что повышает стабильность кластера при перераспределении нагрузки;
  - поддержка DRA — модуль теперь корректно учитывает и работает с ресурсами,
    управляемыми через механизм динамического распределения (Dynamic Resource Allocation);
  - из стратегий [`lowNodeUtilization`](https://deckhouse.ru/modules/descheduler/v1.75/cr.html#descheduler-v1alpha2-spec-strategies-lownodeutilization) и [`highNodeUtilization`](https://deckhouse.ru/modules/descheduler/v1.75/cr.html#descheduler-v1alpha2-spec-strategies-highnodeutilization) удалены пороговые значения по умолчанию для `cpu`, `memory` и `pods`.
    Поведение модуля приведено в соответствие с upstream-реализацией.

### Подсистема IAM

- Изменено поведение при получении списка неймспейсов: при запросе всех неймспейсов кластера пользователь увидит только те,
  к которым у него есть доступ, даже если у него нет прав на просмотр полного списка.
  Изменение направлено на корректную работу мультитенантности и пользовательских интерфейсов кластера.

- В ресурс ProjectTemplate модуля `multitenancy-manager` добавлены опции `unmanaged` и `skip-heritage` (задаются аннотациями на ресурсах),
  позволяющие администраторам управлять степенью контроля DKP над ресурсами:
  - при включении [`unmanaged`](https://deckhouse.ru/modules/multitenancy-manager/v1.75/usage.html#исключение-ресурсов-из-управления-multitenancy-manager) модуль `multitenancy-manager` не управляет жизненным циклом объектов;
  - при включении [`skip-heritage`](https://deckhouse.ru/modules/multitenancy-manager/v1.75/usage.html#пропуск-создания-лейбла-heritage-multitenancy-manager) управление сохраняется, но допускается изменение ресурсов сторонними контроллерами.

- Добавлена возможность выполнять запросы к Kubernetes API, аутентифицируясь через LDAP
  с использованием Basic-аутентификации вместо OIDC-токенов (параметр [`ldap.enableBasicAuth`](https://deckhouse.ru/modules/user-authn/v1.75/cr.html#dexprovider-v1-spec-ldap-enablebasicauth) в ресурсе DexProvider).

- Авторизационный вебхук модуля [`user-authz`](https://deckhouse.ru/modules/user-authz/v1.75/) теперь работает по принципу fail-closed: при его недоступности авторизация запрещена.
  Для повышения надежности взаимодействие вебхука с apiserver осуществляется через сеть узлов кластера.

- В модуле `user-authn` добавлено глобальное ограничение времени жизни пользовательской сессии (параметр [`refreshTokenAbsoluteLifetime`](https://deckhouse.ru/modules/user-authn/v1.75/configuration.html#parameters-refreshtokenabsolutelifetime)).
  По истечении указанного срока требуется повторная аутентификация.

- В модуле `user-authn` добавлена поддержка аутентификации в DKP с использованием [Kerberos (SPNEGO)](https://deckhouse.ru/modules/user-authn/v1.75/cr.html#dexprovider-v1-spec-ldap-kerberos).

- Обновлён список TLS-шифров kube-apiserver. Из флага `--tls-cipher-suites` удалены небезопасные шифры TLS_RSA_WITH_AES_256_GCM_SHA384 и TLS_RSA_WITH_AES_128_GCM_SHA256 (считаются небезопасными из-за обмена ключами на основе RSA).
  Добавлены шифры TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256 и TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256.

- Изменён механизм ограничения анонимного доступа к API-серверу.
  Вместо использования флага `--anonymous-auth=false` и сайдкар-прокси, теперь применяется ресурс AuthenticationConfiguration,
  разрешающий анонимные запросы только к `/livez`, `/readyz` и `/healthz`. Это позволяет эффективнее использовать ресурсы кластера.
  При использовании публичного доступа к API-серверу через параметр [`publishAPI.enabled`](https://deckhouse.ru/modules/user-authn/v1.75/configuration.html#parameters-publishapi-enabled) анонимный доступ к probe-запросам по-прежнему ограничен.

### Подсистема Security

- Исправлена сериализация пустых массивов и объектов в ресурсах [SecurityPolicy](https://deckhouse.ru/modules/admission-policy-engine/v1.75/cr.html#securitypolicy) и [OperationPolicy](https://deckhouse.ru/modules/admission-policy-engine/v1.75/cr.html#operationpolicy) модуля `admission-policy-engine`.
  Ранее часть настроек в этих ресурсах могла применяться некорректно.

- Пересмотрена реализация поддержки расширения ModSecurity, в результате чего функциональность [OWASP Core Rule Set (CRS) для ModSecurity](https://owasp.org/www-project-modsecurity-core-rule-set/) теперь доступна во всех поддерживаемых версиях IngressNginxController.

### Подсистема Cluster & Infrastructure

- Изменена [стадия жизненного цикла](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.75/architecture/module-development/versioning/#жизненный-цикл-модуля) следующих модулей интеграции с облачными провайдерами:
  - модули [`cloud-provider-dvp`](https://deckhouse.ru/modules/cloud-provider-dvp/) (DVP), [`cloud-provider-vcd`](https://deckhouse.ru/modules/cloud-provider-vcd/) (VMware Cloud Director), [`cloud-provider-huaweicloud`](https://deckhouse.ru/modules/cloud-provider-huaweicloud/) (HuaweiCloud) и [`cloud-provider-zvirt`](https://deckhouse.ru/modules/cloud-provider-zvirt/) (zVirt) теперь в статусе General Availability (был — Experimental);
  - модуль [`cloud-provider-dynamix`](https://deckhouse.ru/modules/cloud-provider-dynamix/) (провайдер Basis Dynamix) теперь в статусе Preview (был — Experimental).

- Добавлена поддержка использования swap-памяти для подов.
  Вместо немедленного OOM-kill под может временно использовать swap (при наличии выделенных swap-ресурсов на узле)
  и продолжить работу после пикового потребления ресурсов. Требуется поддержка cgroup v2 и достаточные ресурсы на узлах.
  Подробнее про настройку использования swap-памяти можно почитать в описании параметра [`kubelet.memorySwap`](https://deckhouse.ru/modules/node-manager/v1.75/cr.html#nodegroup-v1-spec-kubelet-memoryswap) ресурса NodeGroup.

- Для облачного провайдера DVP:
  - Добавлен параметр [`networkPolicy`](https://deckhouse.ru/modules/cloud-provider-dvp/v1.75/cluster_configuration.html#dvpclusterconfiguration-provider-networkpolicy), позволяющий задать правила управления сетевым трафиком к нагрузкам и от нагрузок, запущенных в рамках ресурса Project.
  - Добавлены метки `managed-by`, `cluster-uuid` и `vm_name` для всех инфраструктурных объектов.
  - Улучшена диагностика ошибок в CSI-драйвере. CSI-контроллер теперь отображает диагностические сообщения непосредственно в статусе PersistentVolumeClaim.
  - Реализован механизм автоматической очистки объектов VMBDA при удалении виртуальной машины.
  - Исправлена проблема, при которой объекты DeckhouseMachine могли оставаться в состоянии удаления
    после физического удаления соответствующих виртуальных машин.
  - Устранена проблема, из-за которой Cloud Controller Manager (CCM) мог инициировать повторное создание
    внешних балансировщиков нагрузки после удаления связанного сервиса Kubernetes.

- В облачном провайдере Yandex Cloud исправлена ошибка отображения,
  при которой во время установки выводились ложные сообщения о проблемах с NAT в конфигурациях, где NAT фактически не используется.

- В модуле [`node-manager`](https://deckhouse.ru/modules/node-manager/v1.75/):
  - Cluster API (CAPI) обновлен с версии 1.10.6 до 1.11.3. Улучшена стабильность работы и совместимость с новыми провайдерами.
  - Реализован отдельный контроллер для NodeGroup-хуков, вынесенный из DKP.
    Это снижает нагрузку на master-узлы и повышает отзывчивость и информативность интерфейса.
  - Добавлена поддержка покарточной настройки MIG: теперь для каждой физической GPU-карты на узле можно [задавать свой набор MIG-партиций](https://deckhouse.ru/modules/node-manager/v1.75/cr.html#nodegroup-v1-spec-gpu-mig-partedconfig).
    Ранее MIG-конфигурация применялась на уровне всего узла и была одинаковой для всех GPU.
    Это обеспечивает более гибкое распределение ресурсов под разные типы нагрузок на одном узле.

### Подсистема Network

- В IngressNginxController для инлетов [HostPort](https://deckhouse.ru/modules/ingress-nginx/v1.75/cr.html#ingressnginxcontroller-v1-spec-hostport-acceptclientipheadersfrom), [HostPortWithProxyProtocol](https://deckhouse.ru/modules/ingress-nginx/v1.75/cr.html#ingressnginxcontroller-v1-spec-hostportwithproxyprotocol-acceptclientipheadersfrom), [LoadBalancer](https://deckhouse.ru/modules/ingress-nginx/v1.75/cr.html#ingressnginxcontroller-v1-spec-loadbalancer-acceptclientipheadersfrom) и [LoadBalancerWithProxyProtocol](https://deckhouse.ru/modules/ingress-nginx/v1.75/cr.html#ingressnginxcontroller-v1-spec-loadbalancerwithproxyprotocol-acceptclientipheadersfrom) добавлен параметр `acceptClientIPHeadersFrom`.
  Параметр определяет список подсетей (CIDR), для которых HTTP-заголовки `X-Forwarded-*` считаются доверенными и не перезаписываются при проксировании.

- В модуле `cni-cilium` расширены возможности наблюдаемости сетевого трафика и событий в кластере:
  - добавлены расширенные метрики для мониторинга взаимодействия между заданными объектами (Pods, Services, Namespaces).
    Метрики настраиваются через параметр [`extendedMetrics`](https://deckhouse.ru/modules/cni-cilium/v1.75/cr.html#hubblemonitoringconfig-v1alpha1-spec-extendedmetrics) ресурса HubbleMonitoringConfig;
  - реализован экспорт flow-логов трафика для анализа сетевых взаимодействий между заданными объектами.
    Экспорт настраивается через параметр [`flowLogs`](https://deckhouse.ru/modules/cni-cilium/v1.75/cr.html#hubblemonitoringconfig-v1alpha1-spec-flowlogs) ресурса HubbleMonitoringConfig.

- Исправлена проблема, при которой после миграции виртуальной машины Deckhouse Virtualization Platform (DVP)
  IP-адрес LoadBalancer мог переставать анонсироваться при использовании MetalLB в режиме BGP.

- Изменения в поддержке версий [IngressNginxController](https://deckhouse.ru/modules/ingress-nginx/v1.75/):
  - прекращена поддержка IngressNginxController v1.9;
  - добавлена поддержка IngressNginxController v1.14.

Полный список изменений, включая перечень обновлённых компонентов,
доступен в [журнале изменений (changelog)](https://github.com/deckhouse/deckhouse/blob/main/CHANGELOG/CHANGELOG-v1.75.md) на GitHub.

## Версия 1.74

### Обратите внимание

- Добавлена поддержка Kubernetes 1.34 и прекращена поддержка Kubernetes 1.29.
  В будущих релизах DKP будет прекращена поддержка Kubernetes 1.30.
  Версия Kubernetes, используемая по умолчанию ([параметр `kubernetesVersion`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.74/reference/api/cr.html#clusterconfiguration-kubernetesversion) установлен в `Automatic`), изменена на [1.32](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.74/reference/supported_versions.html#kubernetes).

### Основные изменения

- Добавлена поддержка управления отдельными экспериментальными и предварительными возможностями Kubernetes ([feature gates](https://kubernetes.io/docs/reference/command-line-tools-reference/feature-gates/))
  с помощью [параметра `enabledFeatureGates`](https://deckhouse.ru/modules/control-plane-manager/v1.74/configuration.html#parameters-enabledfeaturegates) модуля `control-plane-manager`.
  Подробнее об управлении этими возможностями в DKP можно почитать в [документации модуля](https://deckhouse.ru/modules/control-plane-manager/v1.74/#feature-gates).

- Параметр `--terminated-pod-gc-threshold` (порог удаления выселенных подов)
  теперь рассчитывается автоматически в зависимости от количества узлов в кластере.
  Это обеспечивает баланс между стабильностью кластера и возможностями для диагностики.
  Пороговые значения приведены в [документации модуля `control-plane-manager`](https://deckhouse.ru/modules/control-plane-manager/v1.74/#динамическое-пороговое-значение-удаления-выселенных-подов).

- Максимальное число подов ([`maxPods`](https://deckhouse.ru/modules/node-manager/v1.74/cr.html#nodegroup-v1-spec-kubelet-maxpods))
  для группы узлов теперь устанавливается автоматически на основе [параметра `podSubnetNodeCIDRPrefix`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.74/reference/api/cr.html#clusterconfiguration-podsubnetnodecidrprefix)
  ресурса ClusterConfiguration (если параметр не задан явно).
  Это позволяет поддерживать стабильную работу кластера.

- В ресурс HuaweiCloudInstanceClass облачного провайдера Huawei Cloud добавлен [параметр `vipAddress`](https://deckhouse.ru/modules/cloud-provider-huaweicloud/v1.74/cr.html#huaweicloudinstanceclass-v1-spec-vipaddress),
  позволяющий задавать виртуальный IP-адрес для всех узлов инстанс-класса.

- В настройках провайдера Huawei Cloud добавлена возможность переопределять главную сеть для основного сетевого интерфейса ([параметр `mainNetwork`](https://deckhouse.ru/modules/cloud-provider-huaweicloud/v1.74/cluster_configuration.html#huaweicloudclusterconfiguration-nodegroups-instanceclass-mainnetwork)) и указывать подсети для дополнительных сетевых интерфейсов ([параметр `additionalNetworks`](https://deckhouse.ru/modules/cloud-provider-huaweicloud/v1.74/cluster_configuration.html#huaweicloudclusterconfiguration-nodegroups-instanceclass-additionalnetworks)) в CloudPermanent- и CloudEphemeral-узлах.

  **Важно.** При обновлении до DKP 1.74 на Huawei Cloud возможно массовое пересоздание CloudEphemeral-узлов. Из-за временной нехватки узлов часть подов может не запуститься.

- Сборка архива с данными для отладки теперь выполняется с помощью [утилиты `d8`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.74/cli/d8/).
  При необходимости собрать данные воспользуйтесь [инструкцией](https://deckhouse.ru/modules/deckhouse/v1.74/faq.html#как-собрать-информацию-для-отладки).

- Теперь при ошибках выполнения хуков сохраняются все собранные ими метрики.
  Это позволяет не терять отладочную информацию и упрощает последующий анализ причин возникновения ошибки.

- Исправлено зависание очереди Deckhouse в гибридных кластерах, возникавшее при неполном наборе параметров в конфигурации модуля.

### Безопасность

- Внедрён контроль целостности модулей на базе файловой системы EROFS
  для обеспечения безопасности и предотвращения несанкционированных изменений.
  Для работы новой системы необходима поддержка dm-verity и EROFS в ядре.

### Сеть

- Добавлена поддержка протокола SCTP (Stream Control Transmission Protocol).
  Теперь в кластере Deckhouse можно запускать приложения, использующие этот тип соединения.

- В [модуль `ingress-nginx`](https://deckhouse.ru/modules/ingress-nginx/) добавлен вспомогательный компонент `geoproxy`.
  Он нацелен на повышение стабильности Ingress-контроллера при работе с GeoIP-базами и предоставляет следующие возможности:
  - экономия лицензий MaxMind (загрузка баз происходит из одной точки, раз в день);
  - постоянное хранение данных (перезагрузка компонентов не приводит к обращениям на серверы MaxMind);
  - возможность указать своё зеркало для загрузки баз.

- Добавлена метрика Prometheus `bpf_progs_complexity_max_verified_insts` для оценки количества инструкций eBPF-подпрограмм,
  загружаемых в ядро системы на узлах кластера.
  Новая метрика позволяет оценить совместимость сетевой подсистемы с имеющимися ядрами.
  Для работы метрики необходимо наличие ядра Linux версии 5.16 и выше.

- Добавлена новая метрика `geoip_version` и дашборды для оценки работоспособности GeoIP в кластере.

- Исправлены проблемы с одновременным обновлением [модуля `node-local-dns`](https://deckhouse.ru/modules/node-local-dns/)
  совместно с сетевой подсистемой.

Полный список изменений, включая перечень обновлённых компонентов,
доступен в [журнале изменений (changelog)](https://github.com/deckhouse/deckhouse/blob/main/CHANGELOG/CHANGELOG-v1.74.md) на GitHub.

## Версия 1.73

### Обратите внимание

- Релиз содержит ряд важных изменений, повышающих безопасность. Устранен ряд известных уязвимостей. В частности, устранена уязвимость в модуле `user-authn` (CVE-2025-22868), потенциально позволявшая обходить проверку аутентификации. Рекомендуется запланировать обновление. Подробнее в разделе [Безопасность](#безопасность).

- Модуль `dashboard` будет удален в будущих версиях DKP. Используйте [веб-интерфейс Deckhouse](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.73/user/web/ui.html) (необходим включенный модуль [`console`](https://deckhouse.ru/modules/console/)).

- Модуль `runtime-audit-engine` теперь загружается из  внешнего источника (ModuleSource `deckhouse`).

- В процессе обновления будут перезапущены все компоненты DKP.

### Основные изменения

- Добавлена возможность смены настроек registry (параметр [`mode`](https://deckhouse.ru/modules/deckhouse/v1.73/configuration.html#parameters-registry-mode)) в режиме `Unmanaged` аналогично режиму `Direct`. Также, добавлена настройка режима проверки registry при смене настроек (параметр [`checkMode`](https://deckhouse.ru/modules/deckhouse/v1.73/configuration.html#parameters-registry-direct-checkmode)):
  - `Default` — проверяется наличие всех образов для системных модулей и образы deckhouse-controller.
  - `Relax` — проверяется наличие только образов deckhouse-controller.

- Изменение требований к полю `email` объекта [User](https://deckhouse.ru/modules/user-authn/v1.73/cr.html#user). Адрес `email` должен быть в нижнем регистре. Для уже существующих пользователей сохранена совместимость.

- Обновление Dex до **v2.44.0** теперь позволяет выполнять аутентификацию через подключенные провайдеры, если один из них не работает. Также, аутентификация через провайдера аутентификации теперь может работать через прокси.

- В статусе объекта [User](https://deckhouse.ru/modules/user-authn/v1.73/cr.html#user) теперь выводится информация о причине блокировки пользователя (управляется параметром [`lockout`](https://deckhouse.ru/modules/user-authn/v1.73/configuration.html#parameters-passwordpolicy-lockout)).

- В провайдере для интеграции с Deckhouse Virtualization Platform добавлен параметр [`additionalDisks`](https://deckhouse.ru/modules/cloud-provider-dvp/v1.73/cluster_configuration.html#dvpclusterconfiguration-masternodegroup-instanceclass-additionaldisks) — позволяет создавать и подключать к VM дополнительные диски в NodeGroup (задаются `size`, StorageClass). Упрощает разнесение данных по нескольким дискам.

- В провайдере для интеграции с VMware Cloud Director добавлена поддержка [`additionalMetadata`](https://deckhouse.ru/modules/cloud-provider-vcd/v1.73/cr.html#vcdinstanceclass-v1-spec-additionalmetadata) для объектов (сети, ВМ, диски). Метаданные объединяются с существующими, значения из `additionalMetadata` имеют приоритет.  Изменение `additionalMetadata` приводит к пересозданию групп узлов с типом CloudEphemeral, использующих соответствующий VCDInstanceClass.

- В провайдере для интеграции с VMware vSphere добавлена возможность указания ID политики хранения SPBM (параметр [`storagePolicyID`](https://deckhouse.ru/modules/cloud-provider-vsphere/v1.73/cluster_configuration.html#vsphereclusterconfiguration-storagepolicyid)) и автоматическое создание StorageClass для каждой доступной политики хранения SPBM. Теперь можно явно выбирать политику для master- и worker-узлов, и получать соответствующие классы хранения.

- Добавлены алерты, помогающие запланировать отключение модуля или миграцию:
  - [`ModuleIsDeprecated`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.73//reference/alerts.html#monitoring-deckhouse-moduleisdeprecated) — сообщает о наличии устаревшего модуля, поддержка которого скоро прекратится.
  - [`D8ModuleOutdatedByMajorVersion`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.73//reference/alerts.html#monitoring-deckhouse-d8moduleoutdatedbymajorversion) — сообщает о том, что модуль отстаёт по мажорным версиям.

- Добавлен алерт [`GeoIPDownloadErrorDetected`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.73/reference/alerts.html#ingress-nginx-geoipdownloaderrordetected), сообщающий об ошибках загрузки GeoIP-баз MaxMind.

- Механика [оповещений об обновлениях](https://deckhouse.ru/modules/deckhouse/v1.73/usage.html#оповещение-об-обновлении-deckhouse) изменена — релиз применяется только при успешной доставке уведомления на настроенный вебхук. При ошибке доставки применение обновления приостанавливается до восстановления вебхука.

- Изменена структура внутрикластерной документации. Документация всех модулей (включая подключенные) теперь находится [в разделе «Модули»](https://deckhouse.ru/modules/). Обновлен поиск.

- Для Ingress-контроллера версии 1.10 появилась возможность включать профилировщик (параметр [`nginxProfilingEnabled`](https://deckhouse.ru/modules/ingress-nginx/v1.73/cr.html#ingressnginxcontroller-v1-spec-nginxprofilingenabled)). Включение профилировщика увеличивает потребление ресурсов, но может потребоваться при поиске причин ошибок в работе контроллера.

- При отправке метрик мониторинга SLA по протоколу Prometheus Remote Write теперь можно установить HTTP-заголовки аутентификации (параметр [`headers`](https://deckhouse.ru/modules/upmeter/v1.73/cr.html#upmeterremotewrite-v1-spec-config-headers) ресурса UpmeterRemoteWrite).

- Оптимизирована загрузка модулей ядром DKP, снижено время запуска при большом числе модулей.

- В аудит-логах теперь видно, какой OIDC-провайдер выдал токен аутентификации.

- Обновлена версия Deckhouse CLI (`d8`) до v0.23.0:
  - Добавлена команда [`d8 status`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.73/cli/d8/reference/#d8-status). Быстрый сводный отчёт о состоянии кластера (узлы, релизы, поды Deckhouse, алерты, registry, настройки Deckhouse, CNI, состояние очереди).
  - Добавлена команда [`d8 k debug`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.73/cli/d8/reference/#d8-k-debug). Запускает встроенный в DKP debug-контейнер — образ можно переопределить через `--image`. Упрощает интерактивную отладку подов.
  - Для команды [`d8 system queue list`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.73/cli/d8/reference/#d8-system-queue-list) добавлен режим наблюдения за состоянием очереди (ключ `--watch`).

### Безопасность

- Повышена базовая безопасность контейнеров. У следующих модулей обновлены профили безопасности для использования только необходимых привилегий и прав доступа: `cni-cilium`, `cni-flannel`, `cni-simple-bridge`, `ingress-nginx`, `istio`, `keepalived`, `kube-dns`, `kube-proxy`, `node-local-dns`, `network-gateway`, `network-policy-engine`, `open-vpn`.

- Добавлен флаг [`allowRbacWildcards`](https://deckhouse.ru/modules/admission-policy-engine/v1.73/cr.html#securitypolicy-v1alpha1-spec-policies-allowrbacwildcards) политики безопасности (SecurityPolicy) позволяющий управлять возможностью использования wildcard при описании объектов Role и RoleBinding (по умолчанию `true`). Также, политиками безопасности теперь можно ограничивать интерактивные подключения к подам (`CONNECT` для `pods/exec` и `pods/attach`) в пространствах имён.

- Добавлена возможность управления запретом создания подов с tolerations из указанного списка (параметр [`policies.disallowedTolerations`](https://deckhouse.ru/modules/admission-policy-engine/v1.73/cr.html#operationpolicy-v1alpha1-spec-policies-disallowedtolerations) операционной политики). Это помогает предотвратить попадание пользовательской нагрузки на узлы, отведенные под выделенные задачи.

- Ingress-контроллер обновлен до версии 1.12 — добавлены изменения, повышающие безопасность (distroless-образ, устранение уязвимостей и др.).

- Исправлены известные уязвимости в модулях: `operator-trivy`, `registry`, `user-authn`, `cloud-provider-dvp`, `multitenancy-manager`, `admission-policy-engine`, `ingress-nginx`, `alertmanager`, `metallb`, `istio`, `node-local-dns`, `kube-apiserver`.

### Сеть

- В провайдере для интеграции с VMware Cloud Director добавлена поддержка [LoadBalancer](https://deckhouse.ru/modules/cloud-provider-vcd/v1.73/environment.html#использование-балансировщика-нагрузки) на базе VMware NSX Advanced Load Balancer (ALB/Avi) при использовании `NSX-T`. Для работы нужна активированная функция Load Balancer на Edge Gateway. Если LoadBalancer включен после создания кластера, DKP автоматически учтет изменения в течение часа. Для открытых портов создаются пары `Pool + Virtual Service`; при наличии межсетевого экрана необходимо добавить разрешающие правила для внешнего IP-адреса балансировщика и соответствующих портов.

Полный список изменений, включая перечень обновлённых компонентов,
доступен в [журнале изменений (changelog)](https://github.com/deckhouse/deckhouse/blob/main/CHANGELOG/CHANGELOG-v1.73.md) на GitHub.

## Версия 1.72

### Обратите внимание

- В процессе обновления будут перезапущены все компоненты DKP.
- Теперь, чтобы использовать [экспериментальные модули](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.72/architecture/module-development/versioning/#жизненный-цикл-модуля) в кластере, необходимо явно дать разрешение (параметр [allowExperimentalModules](https://deckhouse.ru/modules/deckhouse/configuration.html#parameters-allowexperimentalmodules)). По умолчанию использование экспериментальных модулей отключено. Уже включенные перед обновлением DKP экспериментальные модули отключены не будут. В случае ручного отключения включенного при обновлении DKP экспериментального модуля, для возможности его повторного включения необходимо дать разрешение на использование экспериментальных модулей.
- Если на узлах кластера присутствуют WireGuard-интерфейсы, необходимо обновить ядро Linux до версии не ниже 6.8.

### Основные изменения

- Добавлен новый [модуль registry](https://deckhouse.ru/modules/registry/) и возможность менять параметры работы с container registry без перезапуска всех компонентов DKP. Теперь доступно [два режима работы](https://deckhouse.ru/modules/deckhouse/configuration.html#parameters-registry-mode) с container registry в DKP: `Unmanaged` (способ, доступный в предыдущих версиях) и `Direct` (новый способ). В режиме `Direct` DKP создает в кластере виртуальный адрес container registry, через который осуществляется работа всех компонентов DKP. Изменение адреса container registry (например, переключение на другой container registry или изменение редакции DKP в кластере) в этом случае не приводит к безусловному перезапуску всех компонентов DKP.

- Добавлена возможность использования рекурсивных DNS-серверов (управляется секцией параметров [recursiveSettings](https://deckhouse.ru/modules/cert-manager/configuration.html#parameters-recursivesettings) модуля `cert-manager`), которые применяются для проверки существования записи в DNS перед запуском процесса подтверждения владения доменом методом ACME DNS-01. Это актуально, если один и тот же домен используется как публично, так и внутри кластера, а также, если для домена существуют выделенные авторитетные DNS-серверы.

- Введено разделение модулей на критические и функциональные с помощью флага `critical` в `module.yaml`. Критические модули запускаются первыми, а функциональные — после завершения bootstrap-процесса, при этом их задачи выполняются параллельно и не блокируют очередь в случае сбоя. Это ускоряет установку кластера и повышает отказоустойчивость при запуске модулей.

- Добавлена возможность включения логирования всех DNS-запросов (параметр [enableLogs](https://deckhouse.ru/modules/node-local-dns/configuration.html#parameters-enablelogs) модуля `node-local-dns`).

- В модуле `cloud-provider-vcd` добавлена новая [схема размещения WithNAT](https://deckhouse.ru/modules/cloud-provider-vcd/layouts.html#withnat) для развертывания кластера. Она автоматически настраивает NAT и, при необходимости, правила брандмауэра для доступа к узлам через узел-бастион, а также поддерживает работу как с `NSX-T`, так и с `NSX-V`. Это позволяет развёртывать кластер в VMware Cloud Director без предварительной настройки окружения (в отличие от схемы размещения `Standard`).

### Безопасность

- К [событиям аудита](https://deckhouse.ru/modules/control-plane-manager/#аудит) (Kubernetes audit log) добавлены поля `user-authn.deckhouse.io/name` и `user-authn.deckhouse.io/preferred_username` для вывода информации о claim пользователя от OIDC-провайдера. Это улучшает контроль и отладку процессов аутентификации.

- Версии Kubernetes 1.30–1.33 обновлены до последних патч-версий.

- Для провайдера AWS добавлена возможность отключить создание групп безопасности по умолчанию (параметр [disableDefaultSecurityGroup](https://deckhouse.ru/modules/cloud-provider-aws/cluster_configuration.html#awsclusterconfiguration-disabledefaultsecuritygroup)). В этом случае группы безопасности необходимо создать вручную и указать явно в AWSClusterConfiguration, AWSInstanceClass и NodeGroup. Новая возможность расширяет контроль над настройками безопасности.

- Реализована поддержка политики паролей для локальных пользователей (управляется в секции параметров [passwordPolicy](https://deckhouse.ru/modules/user-authn/configuration.html#parameters-passwordpolicy)). Теперь можно настраивать минимальный уровень сложности пароля, срок его действия и обязательную ротацию, предотвращать повторное использование старых паролей, а также блокировать аккаунт после заданного числа неудачных попыток входа. Эти изменения позволяют администраторам кластера централизованно применять требования к паролям и повышают уровень безопасности.

Полный список изменений, включая перечень обновлённых компонентов,
доступен в [журнале изменений (changelog)](https://github.com/deckhouse/deckhouse/blob/main/CHANGELOG/CHANGELOG-v1.72.md) на GitHub.

## Версия 1.71

### Обратите внимание

- Prometheus заменён на Deckhouse Prom++. Если вы хотите продолжать использовать Prometheus, **до обновления платформы** явно выключите модуль `prompp` командой `d8 system module disable prompp`.

- Добавлена поддержка Kubernetes 1.33 и прекращена поддержка Kubernetes 1.28. В будущих релизах DKP поддержка Kubernetes 1.29 будет прекращена. Версия Kubernetes используемая по умолчанию (параметр [`kubernetesVersion`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.71/installing/configuration.html#clusterconfiguration-kubernetesversion) установлен в `Automatic`) изменена на [1.31](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.71/supported_versions.html#kubernetes).

- Обновление кластера до версии Kubernetes 1.31 требует последовательного обновления всех узлов с остановкой нагрузки (drain узла). Управлять настройками применения обновлений узла, требующих остановки нагрузки, можно с помощью секции параметров [`disruptions`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.71/modules/node-manager/cr.html#nodegroup-v1-spec-disruptions).

- Вместо встроенных модулей `snapshot-controller` и `static-routing-manager` автоматически будут использоваться модули `snapshot-controller` и `static-routing-manager`, загружаемые из внешнего источника (ModuleSource `deckhouse`).

- Новая версия Cilium требует, чтобы ядро Linux на узлах было версии 5.8 или новее. Если на каком-либо из узлов кластера установлено ядро версии ниже 5.8, обновление Deckhouse Kubernetes Platform будет заблокировано. При обновлении поды `cilium` будут перезапущены .

- Все компоненты DKP будут перезапущены в процессе обновления.

### Основные изменения

- Добавлена возможность включения обязательного использования двухфакторной аутентификации для статических пользователей. Управляется секцией параметров [`staticUsers2FA`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.71/modules/user-authn/configuration.html#parameters-staticusers2fa) модуля `user-authn`.

- Добавлена поддержка GPU на узлах. Доступно управление тремя режимами разделения ресурсов GPU: `Exclusive` (без разделения), `TimeSlicing` (разделение по времени), `MIG` (разделение одного GPU на несколько экземпляров). Для управления режимом разделения ресурсов GPU используется секция параметров [spec.gpu](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.71/modules/node-manager/cr.html#nodegroup-v1-spec-gpu) в NodeGroup. Использование GPU на узле возможно после установки NVIDIA Container Toolkit и драйвера GPU.

- При включении модуля (`d8 system module enable`) или при редактировании ресурса ModuleConfig, теперь выводится предупреждение, если для модуля найдено несколько источников модуля. В этом случае требуется явно указать источник модуля в параметре [`source`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.71/cr.html#moduleconfig-v1alpha1-spec-source) конфигурации модуля.

- Улучшена обработка ошибок конфигурации модулей. Теперь ошибки при работе модуля не блокируют работу DKP, а отображаются в статусах объектов Module и ModuleRelease.

- Улучшена поддержка виртуализации:
  - Добавлен [провайдер интеграции с платформой виртуализации](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.71/modules/cloud-provider-dvp/) (Deckhouse Virtualization Platform). Новый провайдер позволяет разворачивать кластеры DKP поверх DVP.
  - В модуле `cni-cilium` добавлена поддержка вложенной виртуализации на узлах.

- В модуле `node-manager` добавлены новые возможности для повышения надёжности и управляемости узлов:
  - Добавлена возможность запретить перезапуск узла, если на нем все еще расположены критичные поды (отмеченные лейблом `pod.deckhouse.io/inhibit-node-shutdown`). Это может быть необходимо для обеспечения корректной работы со stateful-нагрузками (например, выполняющих долгую миграцию данных).
  - Добавлена новая версия API `v1alpha2` ресурса [SSHCredential](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.71/modules/node-manager/cr.html#sshcredentials), в которой параметр [`sudoPasswordEncoded`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.71/modules/node-manager/cr.html#sshcredentials) позволяет задавать пароль `sudo` в формате Base64.
  - Параметр [`capiEmergencyBrake`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.71/modules/node-manager/configuration.html#parameters-capiemergencybrake) позволяет отключить CAPI в экстренной ситуации, предотвращая потенциально разрушительные изменения. Поведение аналогично существующей настройке [`mcmEmergencyBrake`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.71/modules/node-manager/configuration.html#parameters-mcmemergencybrake).

- Добавлена проверка подключения к хранилищу образов контейнеров DKP перед установкой.

- Улучшен механизм ротации файлов при использовании кратковременного хранилища логов (модуль `loki`). Добавлен алерт [`LokiInsufficientDiskForRetention`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.71/alerts.html#loki-lokiinsufficientdiskforretention), предупреждающий о нехватке размера хранилища.

- В документацию добавлена [справка](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.71/deckhouse-cli/reference/) по командам и параметрам Deckhouse CLI (утилита `d8`).

- При использовании кодирования CEF при сборе логов из [Apache Kafka](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.71/modules/log-shipper/cr.html#clusterlogdestination-v1alpha1-spec-kafka-encoding-cef) или [из сокета](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.71/modules/log-shipper/cr.html#clusterlogdestination-v1alpha1-spec-socket-encoding-cef), появилась возможность настраивать служебные поля формата, такие как Device Product, Device Vendor и Device ID.

- Поле [`passwordHash`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.71/modules/node-manager/cr.html#nodeuser-v1-spec-passwordhash) в ресурсе NodeUser больше не является обязательным. Это позволяет создавать пользователей без пароля, например, в кластерах с внешними системами аутентификации (например, PAM, LDAP).

- Добавлена поддержка CRI Containerd версии 2, использующей CgroupsV2. В новой версии применяется другой формат конфигурации, а также реализован механизм миграции между Containerd V1 и V2. Изменить тип используемого на узлах CRI можно с помощью параметра [`cri.type`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.71/modules/node-manager/cr.html#nodegroup-v1-spec-cri-type), а управлять настройками - с помощью параметра [`cri.containerdV2`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.71/modules/node-manager/cr.html#nodegroup-v1-spec-cri-containerdv2).

### Безопасность

- Возможность [проверки подписей контейнерных образов](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.71/modules/admission-policy-engine/cr.html#securitypolicy-v1alpha1-spec-policies-verifyimagesignatures) стала доступна в редакции DKP SE+. Теперь эта возможность доступна в DKP SE+, EE и CSE.

- Модули `log-shipper`, `deckhouse-controller` и `Istio` (версия 1.21) переведены на distroless-сборку. Это повышает безопасность и обеспечивает более прозрачный и контролируемый процесс сборки.

- Добавлены правила аудита для регистрации взаимодействия с containerd. Отслеживается доступ к сокету `/run/containerd/containerd.sock`, изменение директорий `/etc/containerd`, `/var/lib/containerd` и файла `/opt/deckhouse/bin/containerd`.

- Закрыты известные уязвимости в модулях `loki`, `extended-monitoring`, `operator-prometheus`, `prometheus`, `prometheus-metrics-adapter`, `user-authn`, `cloud-provider-zvirt`, `cloud-provider-dynamix`.

### Сеть

- Добавлена поддержка Istio версии 1.25.2. Для этой версии используется оператор Sail вместо Istio Operator, поддержка которого прекращена. Также добавлена поддержка Kiali версии 2.7, без поддержки Ambient Mesh. Версия Istio 1.19 считается устаревшей.

- Добавлена возможность шифрования трафика между узлами и подами с использованием протокола WireGuard (параметр [`encryption.mode`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.71/modules/cni-cilium/configuration.html#parameters-encryption-mode)).

- Исправлена логика определения готовности сервиса (ресурс [ServiceWithHealthcheck](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.71/modules/service-with-healthchecks/cr.html#servicewithhealthchecks)). Ранее поды без IP-адреса (например, находящихся в состоянии `Pending`) могли ошибочно попадать в список балансировки.

- Добавлена поддержка алгоритма балансировки нагрузки least-conn для сервисов. Алгоритм least-conn направляет трафик на бэкенд сервиса с наименьшим числом активных подключений, что повышает производительность приложений с большим количеством соединений (например, WebSocket). Чтобы управлять алгоритмом балансировки, необходимо включить параметр [`extraLoadBalancerAlgorithmsEnabled`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.71/modules/cni-cilium/configuration.html#parameters-extraloadbalanceralgorithmsenabled) в настройках модуля `cni-cilium`, и использовать на уровне сервиса аннотацию `service.cilium.io/lb-algorithm`, выбрав поддерживаемый алгоритм (random, maglev или least-conn).

- В Cilium 1.17 исправлена ошибка в `cilium-operator`, из-за которой IP-адреса могли не переиспользоваться после удаления `CiliumEndpoint`. Это происходило из-за некорректной очистки фильтра приоритетов, что могло привести к исчерпанию IP-пула в больших кластерах.

- Детализирован [список портов, используемых при сетевом взаимодействии](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.71/network_security_setup.html):
  - Добавлено и обновлено:
    - `4287/UDP` — порт WireGuard для шифрования трафика в CNI Cilium.
    - `4295-4297/UDP` — порт используется модулем `cni-cilium` для VXLAN-инкапсуляции трафика между подами при множественной вложенной виртуализации — когда DKP с включенным модулем `virtualization` развернут внутри виртуальных машин, также созданных в DKP с включенным модулем `virtualization`.
    - `4298/UDP` — порт используется модулем `cni-cilium` для VXLAN-инкапсуляции трафика между подами, если кластер был развернут на DKP, начиная с версии **1.71** (для кластеров, развернутых на DKP до версии **1.71**, см. примечание для портов `4299/UDP`, `8469/UDP` и `8472/UDP`).
    - `4299/UDP` — порт **для кластеров, развернутых на DKP версий 1.64–1.70.** Используется модулем `cni-cilium` для VXLAN-инкапсуляции трафика между подами. Обновление DKP до более новых версий не изменит занимаемый порт, если не включается модуль `virtualization`. **Обратите внимание,** что в таких кластерах включение модуля `virtualization` на DKP до версии 1.70 меняет порт на `4298/UDP`.
    - `8469/UDP` — порт **для кластеров, развернутых на DKP версии 1.63 и ниже с модулем `virtualization`, включенным до DKP версии 1.63.** Используется модулем `cni-cilium` для VXLAN-инкапсуляции трафика между подами. Обновление DKP до более новых версий не изменит занимаемый порт.
    - `8472/UDP` — порт **для кластеров, развернутых на DKP версии 1.63 и ниже.** Используется модулем `cni-cilium` для VXLAN-инкапсуляции трафика между подами. Обновление DKP до более новых версий не изменит занимаемый порт, если не включается модуль `virtualization`. **Обратите внимание,** что в таких кластерах включение модуля `virtualization` на DKP до версии 1.70 меняет порт:
      - включение модуля `virtualization` на DKP версии 1.63 и ниже изменит его на `8469/UDP` и не изменит при последующих обновлениях DKP.
      - включение модуля `virtualization` на DKP, начиная с версии 1.64, изменит его на `4298/UDP` и не изменит при последующих обновлениях DKP.
  - Удалено:
    - `49152`, `49153/TCP` — порты использовались для live-миграции виртуальных машин (модуль `virtualization`). Теперь миграция работает через сеть подов.  

Полный список изменений, включая перечень обновлённых компонентов,
доступен в [журнале изменений (changelog)](https://github.com/deckhouse/deckhouse/blob/main/CHANGELOG/CHANGELOG-v1.71.md) на GitHub.

## Версия 1.70

### Обратите внимание

- Модуль `ceph-csi` удален. Вместо него используйте `csi-ceph`. Deckhouse не будет обновляться, если в кластере включен `ceph-csi`. Шаги по миграции с модуля ceph-csi приведены [в документации модуля csi-ceph](https://deckhouse.ru/products/kubernetes-platform/modules/csi-ceph/stable/).

- Добавлена версия 1.12 `контроллера Ingress NGINX`. Версия контроллера используемая по умолчанию изменена на 1.10. Все Ingress-контроллеры, версия которых не задана явно (параметр [`controllerVersion`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.70/modules/ingress-nginx/cr.html#ingressnginxcontroller-v1-spec-controllerversion) ресурса IngressNginxController или параметр [`defaultControllerVersion`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.70/modules/ingress-nginx/configuration.html#parameters-defaultcontrollerversion) модуля `ingress-nginx`), будут перезапущены.

- Удалена метрика `falco_events` (модуль `runtime-audit-engine`). Начиная с DKP 1.68, метрика `falco_events` считалась устаревшей. Используйте метрику [falcosecurity_falcosidekick_falco_events_total](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.70/modules/runtime-audit-engine/faq.html#%D0%BA%D0%B0%D0%BA-%D0%BE%D0%BF%D0%BE%D0%B2%D0%B5%D1%89%D0%B0%D1%82%D1%8C-%D0%BE-%D0%BA%D1%80%D0%B8%D1%82%D0%B8%D1%87%D0%B5%D1%81%D0%BA%D0%B8%D1%85-%D1%81%D0%BE%D0%B1%D1%8B%D1%82%D0%B8%D1%8F%D1%85). Дашборды и оповещения, основанные на метрике `falco_events`, могут не работать.

- Все компоненты DKP будут перезапущены в процессе обновления.

### Основные изменения

- Теперь, в [режиме обновления](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.70/modules/deckhouse/configuration.html#parameters-update-mode) `Auto`, обновление патч-версий (например, с `v1.70.1` на `v1.70.2`) применяется с учетом окон обновлений, если они заданы. Ранее, в этом режиме с учетом окон обновлений применялись только обновления минорных версий (например с `1.69.х` на `1.70.х`), а обновления патч-версий применялись по мере их появления на канале обновлений.

- Добавлена возможность перезагрузки узла, если на соответствующем объекте Node установлена аннотация `update.node.deckhouse.io/reboot`.

- При очистке статического узла теперь удаляются и созданные Deckhouse Kubernetes Platform локальные пользователи.

- Добавлен мониторинг состояния синхронизации Istio в мультикластерной конфигурации. Добавлен алерт мониторинга [`D8IstioRemoteClusterNotSynced`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.70/alerts.html#istio-d8istioremoteclusternotsynced), который появляется в следующих случаях:
  - удаленный кластер находится в автономном режиме;
  - удаленная конечная точка API недоступна;
  - токен удаленного `ServiceAccount` недействителен или истек;
  - между кластерами существует проблема с TLS или сертификатом.

- Команда `deckhouse-controller collect-debug-info` теперь собирает и [отладочную информацию](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.70/modules/deckhouse/faq.html#%D0%BA%D0%B0%D0%BA-%D1%81%D0%BE%D0%B1%D1%80%D0%B0%D1%82%D1%8C-%D0%B8%D0%BD%D1%84%D0%BE%D1%80%D0%BC%D0%B0%D1%86%D0%B8%D1%8E-%D0%B4%D0%BB%D1%8F-%D0%BE%D1%82%D0%BB%D0%B0%D0%B4%D0%BA%D0%B8) про `Istio:`
  - ресурсы в пространстве имен `d8-istio`;
  - CRD групп `istio.io` и `gateway.networking.k8s.io`;
  - журналы `Istio`;
  - журналы `Sidecar` одного случайно выбранного пользовательского приложения.

- Добавлен дашборд мониторинга с информацией о состоянии сертификатов OpenVPN. По истечении срока действия теперь сертификаты сервера будут перевыпущены, а сертификаты клиентов удалены. Добавлены алерты:
  - [`OpenVPNClientCertificateExpired`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.70/alerts.html#openvpn-openvpnclientcertificateexpired) — о наличии просроченных клиентских сертификатов,
  - [`OpenVPNServerCACertificateExpired`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.70/alerts.html#openvpn-openvpnservercacertificateexpired) — об истечении сертификата OpenVPN CA,
  - [`OpenVPNServerCACertificateExpiringSoon`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.70/alerts.html#openvpn-openvpnservercacertificateexpiringsoon) и [`OpenVPNServerCACertificateExpiringInAWeek`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.70/alerts.html#openvpn-openvpnservercacertificateexpiringinaweek) — о скором окончании срока действия сертификата OpenVPN CA (менее 30 дней или 7 дней до окончания срока действия сертификата соответственно),
  - [`OpenVPNServerCertificateExpired`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.70/alerts.html#openvpn-openvpnservercertificateexpired) — появляется, если срок действия сертификата сервера OpenVPN истек.
  - [`OpenVPNServerCertificateExpiringSoon`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.70/alerts.html#openvpn-openvpnservercertificateexpiringsoon) и [`OpenVPNServerCertificateExpiringInAWeek`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.70/alerts.html#openvpn-openvpnservercertificateexpiringinaweek) — о скором окончании срока действия сертификата сервера OpenVPN (менее 30 дней или 7 дней до окончания срока действия сертификата соответственно).

- Переименованы и изменены дашборды мониторинга:
  - «L2LoadBalancer» переименован в «MetalLB L2». Добавлена фильтрация пулов и колонок;
  - «Metallb» переименован в «MetalLB BGP». Добавлена фильтрация пулов и колонок. Удалена панель, отвечавшая за отображение ARP-запросов;
  - «L2LoadBalancer / Pools» переименован в «MetalLB / Pools».

- Для модуля `upmeter` увеличен размер PVC, чтобы вместить данные за период хранения (13 месяцев). В некоторых случаях предыдущего размера PVC было недостаточно.

- В статусе ресурса [ModuleSource](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.70/cr.html#modulesource) добавлен вывод информации о версии модулей в источнике.

- В статусе ресурса [Module](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.70/cr.html#module) добавлен вывод информации о стадии жизненного цикла модуля. Модуль в процессе своего жизненного цикла может проходить следующие стадии: `Experimental` (экспериментальная версия), `Preview` (предварительная версия), `General Availability` (общедоступная версия) и `Deprecated` (модуль устарел). Подробнее о жизненном цикле модуля и о том, как понять насколько модуль стабилен, можно узнать [в документации](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.70/module-development/versioning/#%D0%B6%D0%B8%D0%B7%D0%BD%D0%B5%D0%BD%D0%BD%D1%8B%D0%B9-%D1%86%D0%B8%D0%BA%D0%BB-%D0%BC%D0%BE%D0%B4%D1%83%D0%BB%D1%8F).

- Теперь можно выбирать более сильные или современные алгоритмы шифрования (такие как `RSA-3072`, `RSA-4096` или `ECDSA-P256`)  для сертификатов control plane кластера вместо стандартного `RSA-2048`. Для выбора алгоритма используется параметр [`encryptionAlgorithm`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.70/installing/configuration.html#clusterconfiguration-encryptionalgorithm) ресурса ClusterConfiguration.

- Для модуля `descheduler` теперь можно настроить вытеснение подов, использующих локальное хранилище. Для этого используется параметр [`evictLocalStoragePods`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.70/modules/descheduler/cr.html#descheduler-v1alpha2-spec-evictlocalstoragepods) конфигурации модуля.

- Добавлена возможность управлять уровнем логирования Ingress-контроллера (параметр [`controllerLogLevel`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.70/modules/ingress-nginx/cr.html#ingressnginxcontroller-v1-spec-controllerloglevel) ресурса  IngressNginxController). По умолчанию установлен уровень логирования `Info`. Управление уровнем логирования позволяет, например, предотвратить переполнение сборщика логов при перезапуске Ingress-контроллера.

### Безопасность

- Уровень критичности (severity) алертов, сигнализирующих о нарушении политик безопасности, повышен с 7 до 3.

- В провайдерах для `Yandex Cloud`, `Zvirt` и `Basis Dynamix` вместо Terraform теперь используется `OpenTofu`. Это позволит приносить изменения в провайдер, например, чтобы устранять известные уязвимости (CVE).

- Исправлены CVE-уязвимости в модулях: `chrony`, `descheduler`, `dhctl`, `node-manager`, `registry-packages-proxy`, `falco`, `cni-cilium`, `vertical-pod-autoscaler`.

Полный список изменений, включая перечень обновлённых компонентов,
доступен в [журнале изменений (changelog)](https://github.com/deckhouse/deckhouse/blob/main/CHANGELOG/CHANGELOG-v1.70.md) на GitHub.

## Версия 1.69

### Обратите внимание

- Добавлена поддержка Kubernetes 1.32 и прекращена поддержка Kubernetes 1.27.
  Версия Kubernetes используемая по умолчанию изменена на [1.30](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.69/supported_versions.html#kubernetes).
  В будущих релизах DKP поддержка Kubernetes 1.28 будет прекращена.

- Все компоненты DKP будут перезапущены в процессе обновления.

### Основные изменения

- Модуль `ceph-csi` считается устаревшим.
  Запланируйте переход на модуль [`csi-ceph`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.69/reference/mc/csi-ceph/).
  Подробнее о работе с Ceph читайте [в документации](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.69/storage/admin/external/ceph.html).

- Теперь можно выдавать доступ к веб-интерфейсам Deckhouse по именам пользователей с помощью поля `auth.allowedUserEmails`.
  Разграничение доступа настраивается одновременно с параметром `auth.allowedUserGroups`
  в конфигурации модулей с веб-интерфейсами: `cilium-hubble`, `dashboard`, `deckhouse-tools`, `documentation`,
  `istio`, `openvpn`, `prometheus` и `upmeter` ([пример для модуля `prometheus`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.69/modules/prometheus/configuration.html#parameters-auth-alloweduseremails)).

- Для модуля `cni-cilium` добавлен дашборд **Cilium Nodes Connectivity Status & Latency** в Grafana,
  который позволяет отслеживать проблемы с сетевой связностью между узлами.
  Дашборд отображает матрицу доступности, аналогичную выводу команды `cilium-health status`.
  Данные собираются из метрик, которые уже доступны в Prometheus.

- Для модуля `control-plane-manager` добавлен [алерт `D8KubernetesStaleTokensDetected`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.69/alerts.html#control-plane-manager-d8kubernetesstaletokensdetected),
  который срабатывает при обнаружении в кластере устаревших токенов сервисных аккаунтов.

- Появилась возможность создавать проект на основе существующего пространства имен,
  а также включать существующие объекты в проект.
  Для этого на пространство имен и расположенные в нем объекты необходимо установить аннотацию `projects.deckhouse.io/adopt`.
  Это позволяет перейти на использование проектов без пересоздания ресурсов в кластере.

- Добавлен статус `Terminating` для ресурсов ModuleSource и ModuleRelease,
  который будет отображаться в случае неудачной попытки удаления этих ресурсов.

- В контейнере установщика теперь автоматически настраивается доступ к управлению кластером
  после успешного развёртывания (генерируется `kubeconfig` в `~/.kube/config`,
  а также настраивается локальный TCP-прокси через SSH-туннель).
  Это позволяет сразу использовать `kubectl` локально,
  без необходимости вручную подключаться к узлу с control plane по SSH.

- Теперь изменения в ресурсах Kubernetes при мультикластерных и федеративных конфигурациях
  отслеживаются напрямую через API Kubernetes.
  Это ускоряет синхронизацию данных между кластерами и исключает использование устаревших сертификатов.
  Также теперь полностью исключено монтирование ConfigMap и Secret в подах,
  что устраняет риски, связанные с компрометацией файловой системы внутри контейнеров.

- В CoreDNS добавлен новый плагин [dynamicforward](https://github.com/coredns/coredns/pull/7105),
  который улучшает процесс обработки DNS-запросов в кластере.
  Плагин интегрируется с модулем `node-local-dns` и постоянно отслеживает изменения на эндпоинтах `kube-dns`,
  автоматически обновляя список DNS-переадресаторов.
  Если узел с control plane становится недоступен,
  DNS-запросы продолжают перенаправляться к доступным эндпоинтам, что повышает стабильность работы кластера.

- В модуле `loki` реализована новая стратегия ротации логов.
  Теперь старые записи удаляются автоматически при достижении порога использования диска.
  Порог рассчитывается как минимум из двух значений: 95% размера PVC или размер PVC за вычетом объёма,
  необходимого для хранения двух минут логов при заданной скорости приёма ([`ingestionRateMB`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.69/modules/loki/configuration.html#parameters-lokiconfig-ingestionratemb)).
  Параметр [`retentionPeriodHours`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.69/modules/loki/configuration.html#parameters-retentionperiodhours) больше не управляет сроком хранения данных и используется только для алертов мониторинга.
  Если `loki` начнёт удалять записи до истечения заданного периода,
  пользователю будет отправлен алерт [`LokiRetentionPerionViolation`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.69/alerts.html#loki-lokiretentionperionviolation)
  и будет необходимо уменьшить значение `retentionPeriodHours`, либо увеличить размер PVC.

- Добавлен параметр [`nodeDrainTimeoutSecond`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.69/modules/node-manager/cr.html#nodegroup-v1-spec-nodedraintimeoutsecond), который позволяет задать максимальную продолжительность попыток выполнения
  операции drain на узле (в секундах) для каждого ресурса NodeGroup.
  Ранее можно было использовать либо вариант по умолчанию (10 минут),
  либо уменьшить время до 5 минут (параметр `quickShutdown`, который теперь следует считать устаревшим).

- В настройках модуля `openvpn` теперь можно указать значение нового параметра [`defaultClientCertExpirationDays`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.69/modules/openvpn/configuration.html#parameters-clientcertexpirationdays),
  который задаёт срок действия клиентских сертификатов.

### Безопасность

- Закрыты известные уязвимости в модулях `ingress-nginx`, `istio`, `prometheus` и `local-path-provisioner`.

Полный список изменений, включая перечень обновлённых компонентов,
доступен в [журнале изменений (changelog)](https://github.com/deckhouse/deckhouse/blob/main/CHANGELOG/CHANGELOG-v1.69.md) на GitHub.

## Версия 1.68

### Обратите внимание

- После обновления у всех источников данных (DataSource) Grafana,
  созданных с помощью ресурса GrafanaAdditionalDatasource, изменится UID.
  Если на источник данных ссылались по UID, то такая связь нарушится.

### Основные изменения

- Новый параметр [`iamNodeRole`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.68/modules/cloud-provider-aws/cluster_configuration.html#awsclusterconfiguration-iamnoderole) для провайдера AWS.
  Параметр позволяет задать имя IAM-роли, которая будет привязана ко всем AWS-инстансам узлов кластера.
  Это может потребоваться, если в IAM-роль узла нужно добавить больше прав (например, доступ к ECR и т.п.)

- Ускорено создание узлов [с типом CloudPermanent](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.68/modules/node-manager/cr.html#nodegroup-v1-spec-nodetype).
  Теперь все такие узлы создаются параллельно.
  Ранее параллельно создавались CloudPermanent-узлы только в рамках одной группы.

- Изменения в мониторинге:
  - добавлена возможность мониторинга сертификатов в секретах типа `Opaque`;
  - добавлена возможность мониторинга образов в Amazon ECR;
  - исправлена ошибка, из-за которой при перезапуске экземпляров Prometheus могла потеряться часть метрик.

- При использовании мультикластерной конфигурации Istio или федерации,
  теперь можно явно указать список адресов ingressgateway,
  которые нужно использовать для организации межкластерных запросов.
  Ранее эти адреса вычислялись только автоматически, но в некоторых конфигурациях их определить невозможно.

- У аутентификатора (ресурс DexAuthenticator) появился [параметр `highAvailability`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.68/modules/user-authn/cr.html#dexauthenticator-v1-spec-highavailability),
  который управляет режимом высокой доступности.
  В режиме высокой доступности запускается несколько реплик аутентификатора.
  Ранее режим высокой доступности всех аутентификаторов определялся [настройками глобального параметра](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.68/deckhouse-configure-global.html#parameters-highavailability)
  или настройками модуля `user-authn`.
  Все аутентификаторы, развёрнутые самим DKP, теперь наследуют режим высокой доступности соответствующего модуля.

- Лейблы узлов теперь можно добавлять, удалять и изменять,
  используя файлы, хранящиеся на узле в директории `/var/lib/node_labels` и её поддиректориях.
  Полный набор применённых лейблов хранится в аннотации `node.deckhouse.io/last-applied-local-labels`.

- Добавлена поддержка [облачного провайдера Huawei Cloud](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.68/modules/cloud-provider-huaweicloud/).

- Новый параметр [`keepDeletedFilesOpenedFor`](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.68/modules/log-shipper/cr.html#clusterloggingconfig-v1alpha1-spec-kubernetespods-keepdeletedfilesopenedfor) в модуле `log-shipper` позволяет настроить период,
  в течение которого будут храниться открытыми удалённые файлы логов.
  Опция позволит какое-то время читать логи удалённых подов в случае недоступности хранилища логов.

- TLS-шифрование для сборщиков логов (Elasticsearch, Vector, Loki, Splunk, Logstash, Socket, Kafka)
  теперь можно настроить, используя секреты, вместо хранения сертификатов в ресурсах ClusterLogDestination.
  Секрет должен находиться в пространстве имён `d8-log-shipper` и иметь лейбл `log-shipper.deckhouse.io/watch-secret: true`.

- В статусе [проекта](https://deckhouse.ru/products/kubernetes-platform/documentation/v1.68/modules/multitenancy-manager/cr.html#project) в разделе `resources` теперь можно увидеть, какие ресурсы проекта были установлены.
  Такие ресурсы будут отмечены флагом `installed: true`.

- В инсталлятор добавлен параметр `--tf-resource-management-timeout`,
  позволяющий управлять таймаутом создания ресурсов в облаках.
  По умолчанию таймаут составляет 10 минут.
  Параметр имеет влияние только для следующих облаков: AWS, Azure, GCP, Yandex Cloud, OpenStack, Basis Dynamix.

### Безопасность

Закрыты известные уязвимости в следующих модулях:

- `admission-policy-engine`
- `chrony`
- `cloud-provider-azure`
- `cloud-provider-gcp`
- `cloud-provider-openstack`
- `cloud-provider-yandex`
- `cloud-provider-zvirt`
- `cni-cilium`
- `control-plane-manager`
- `extended-monitoring`
- `descheduler`
- `documentation`
- `ingress-nginx`
- `istio`
- `loki`
- `metallb`
- `monitoring-kubernetes`
- `monitoring-ping`
- `node-manager`
- `operator-trivy`
- `pod-reloader`
- `prometheus`
- `prometheus-metrics-adapter`
- `registrypackages`
- `runtime-audit-engine`
- `terraform-manager`
- `user-authn`
- `vertical-pod-autoscaler`
- `static-routing-manager`

### Перезапуск компонентов

После обновления DKP до версии 1.68 будут перезапущены следующие компоненты:

- Kubernetes Control Plane
- Ingress controller
- Prometheus, Grafana
- `admission-policy-engine`
- `chrony`
- `cloud-provider-azure`
- `cloud-provider-gcp`
- `cloud-provider-openstack`
- `cloud-provider-yandex`
- `cloud-provider-zvirt`
- `cni-cilium`
- `control-plane-manager`
- `descheduler`
- `documentation`
- `extended-monitoring`
- `ingress-nginx`
- `istio`
- `kube-state-metrics`
- `log-shipper`
- `loki`
- `metallb`
- `monitoring-kubernetes`
- `monitoring-ping`
- `node-manager`
- `openvpn`
- `operator-trivy`
- `prometheus`
- `prometheus-metrics-adapter`
- `pod-reloader`
- `registrypackages`
- `runtime-audit-engine`
- `service-with-healthchecks`
- `static-routing-manager`
- `terraform-manager`
- `user-authn`
- `vertical-pod-autoscaler`

Полный список изменений, включая перечень обновлённых компонентов,
доступен в [журнале изменений (changelog)](https://github.com/deckhouse/deckhouse/blob/main/CHANGELOG/CHANGELOG-v1.68.md) на GitHub.
