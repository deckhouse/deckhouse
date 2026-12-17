---
title: "Масштабирование и изменение master-узлов"
permalink: ru/admin/configuration/platform-scaling/control-plane/scaling-and-changing-master-nodes.html
lang: ru
---

## Масштабирование и переход single-master/multi-master

### Режимы работы control plane

Deckhouse Platform поддерживает два режима работы control plane:

1. **Single-master**:
   - `kube-apiserver` использует только локальный экземпляр etcd;
   - на узле запускается прокси-сервер, который принимает запросы на `localhost`;
   - `kube-apiserver` "слушает" только на IP-адресе [master-узла](../../../../glossary.html#master-node).

1. **Multi-master**:
   - `kube-apiserver` работает со всеми экземплярами etcd в кластере;
   - на всех узлах настраивается дополнительный прокси:
     - если локальный `kube-apiserver` недоступен, запросы автоматически перенаправляются на другие узлы;
   - это обеспечивает отказоустойчивость и возможность масштабирования.

### Автоматическое масштабирование master-узлов

Deckhouse Platform позволяет автоматически добавлять и удалять master-узлы, используя лейбл `node-role.kubernetes.io/control-plane=""`.

Автоматическое управление master-узлами:

- Добавление лейбла `node-role.kubernetes.io/control-plane=""` на узел:
  - разворачиваются все компоненты control plane;
  - узел подключается к etcd-кластеру;
  - автоматически регенерируются сертификаты и конфигурационные файлы.

- Удаление лейбла `node-role.kubernetes.io/control-plane=""` с узла:
  - компоненты control plane удаляются;
  - узел корректно исключается из etcd-кластера;
  - обновляются связанные конфигурационные файлы.

{% alert level="info" %}
Переход с 2 master-узлов до 1 требует ручной корректировки etcd. В остальных случаях изменение количества master-узлов выполняется автоматически.
{% endalert %}

### Типовые сценарии масштабирования

{% alert level="warning" %}
Для стабильности кластера необходимо поддерживать нечётное число узлов с etcd для обеспечения [кворума](../../../../glossary.html#quorum).
{% endalert %}

{% alert level="danger" %}
Если на master-узлах хранятся данные томов `sds-local-volume`, `sds-replicated-volume` или `local-path-provisioner`, перенесите данные с master-узла до его удаления, как описано в разделе [«Как вывести из кластера узел с данными томов?»](/modules/node-manager/faq.html#как-вывести-из-кластера-узел-с-данными-томов).
{% endalert %}

Deckhouse Platform поддерживает автоматическое и ручное масштабирование master-узлов как в облачных, так и в bare-metal кластерах:

1. **Миграция single-master → multi-master**:

   - добавьте один или несколько новых master-узлов;
   - установите им лейбл `node-role.kubernetes.io/control-plane=""`;
   - Deckhouse Platform автоматически:
     - развернёт все компоненты control plane;
     - настроит узлы для работы с etcd-кластером;
     - синхронизирует сертификаты и конфигурационные файлы.

1. **Миграция multi-master → single-master**:

   - снимите лейблы `node-role.kubernetes.io/control-plane=""` и `node-role.kubernetes.io/master=""` со всех лишних master-узлов;
   - для **bare-metal кластеров**:
     - чтобы корректно исключить узлы из etcd:
       - выполните команду `d8 k delete node <имя-узла>`;
       - выключите соответствующие виртуальные машины или серверы.

   > **Важно**. В [облачных кластерах](../../../../glossary.html#cloud-cluster) все необходимые действия автоматически выполняются с помощью команды `dhctl converge`.
1. **Изменение числа master-узлов в облачном кластере**:

   - Аналогично добавлению/удалению узлов, но чаще всего выполняется с помощью команды `dhctl converge` или вручную через облачные инструменты.

1. **Миграция multi-master (3 master-узла) → 2 master-узла и 1 [arbiter-узел](../../../../glossary.html#arbiter-node) в облачном кластере**:

   - В настройках [облачного провайдера](../../../../glossary.html#cloud-provider) для параметра `masterNodeGroup.replicas` укажите `2` и создайте NodeGroup для arbiter-узла. Аналогично добавлению/удалению узлов, но чаще всего выполняется с помощью команды `dhctl converge` или вручную через облачные инструменты.

     Подробнее о настройке [режима HA](../../../../glossary.html#ha-mode) c двумя master-узлами и arbiter-узлом в облачном кластере можно почитать в разделе [Управление режимом HA](../../high-reliability-and-availability/enable.html#настройка-в-облачном-кластере).

1. **Миграция multi-master (3 master-узла) → 2 master-узла и 1 arbiter-узел в [статическом кластере](../../../../glossary.html#static-cluster)**:

   - создайте NodeGroup для arbiter-узла и добавьте узел в кластер;
   - снимите лейблы `node-role.kubernetes.io/control-plane=""`, `node-role.kubernetes.io/master=""` и `node.deckhouse.io/group-""` с лишнего master-узла;
   - чтобы корректно исключить узел из etcd в **bare-metal кластере**:
     - выполните команду `d8 k delete node <имя-узла>`;
     - выключите соответствующую виртуальную машину или сервер.

     Подробнее о настройке режима HA c двумя master-узлами и arbiter-узлом в статическом кластере можно почитать в разделе [Управление режимом HA](../../high-reliability-and-availability/enable.html#настройка-в-статическом-кластере).

### Удаление роли master с узла без удаления самого узла

{% alert level="warning" %}
Если в кластере используется модуль [`stronghold`](/modules/stronghold/), перед изменением master-узлов убедитесь, что модуль находится в полностью работоспособном состоянии. Перед началом изменений настоятельно рекомендуется создать [резервную копию данных модуля](/products/stronghold/documentation/admin/backups/overview/).
{% endalert %}

Если необходимо вывести узел из состава master-узлов, но сохранить его в кластере для других задач, выполните следующие шаги:

1. Снимите лейблы, чтобы узел больше не рассматривался как master:

   ```bash
   d8 k label node <имя-узла> node-role.kubernetes.io/control-plane-
   d8 k label node <имя-узла> node-role.kubernetes.io/master-
   d8 k label node <имя-узла> node.deckhouse.io/group-
   ```

1. Убедитесь, что удаляемый master-узел пропал из списка членов кластера etcd:

   Пример:

   ```bash
   for pod in $(d8 k -n kube-system get pod -l component=etcd,tier=control-plane -o name); do
     d8 k -n kube-system exec "$pod" -- etcdctl --cacert /etc/kubernetes/pki/etcd/ca.crt \
     --cert /etc/kubernetes/pki/etcd/ca.crt --key /etc/kubernetes/pki/etcd/ca.key \
     --endpoints https://127.0.0.1:2379/ member list -w table
     if [ $? -eq 0 ]; then
       break
     fi
   done
   ```

1. Удалите статические манифесты компонентов control plane, чтобы они больше не запускались на узле и лишние файлы PKI. Для этого зайдите на узел и выполните следующие команды:

   ```bash
   rm -f /etc/kubernetes/manifests/{etcd,kube-apiserver,kube-scheduler,kube-controller-manager}.yaml
   rm -f /etc/kubernetes/{scheduler,controller-manager}.conf
   rm -f /etc/kubernetes/authorization-webhook-config.yaml
   rm -f /etc/kubernetes/admin.conf /root/.kube/config
   rm -rf /etc/kubernetes/deckhouse
   rm -rf /etc/kubernetes/pki/{ca.key,apiserver*,etcd/,front-proxy*,sa.*}
   rm -rf /var/lib/etcd/member/
   ```

После выполнения этих шагов узел больше не будет считаться master-узлом, но останется в кластере и может использоваться для других задач.

### Изменение образа ОС master-узлов в мультимастерном кластере

Способ изменения ОС зависит от типа кластера: в облачном кластере узлы заменяются через `dhctl converge`, в статическом — вручную, по одному узлу.

Как перевести на новый образ узлы остальных типов, описано в разделе [«Как заменить образ ОС в облачном кластере?»](../../../../faq.html#как-заменить-образ-ос-в-облачном-кластере).

#### В облачном кластере

Чтобы изменить образ ОС master-узлов в облачном [мультимастерном кластере](../../../../glossary.html#multi-master), выполните следующие шаги:

{% alert level="warning" %}
Если в кластере используется модуль [`stronghold`](/modules/stronghold/), перед изменением master-узлов убедитесь, что модуль находится в полностью работоспособном состоянии. Перед началом изменений настоятельно рекомендуется создать [резервную копию данных модуля](/products/stronghold/documentation/admin/backups/overview/).
{% endalert %}

1. Сделайте [резервную копию etcd](../../backup/backup-and-restore.html#резервное-копирование-etcd) и директории `/etc/kubernetes`.
1. Скопируйте полученный архив за пределы кластера (например, на локальную машину).
1. Убедитесь, что в кластере нет алертов, которые могут помешать обновлению master-узлов.
1. Если на master-узлах хранятся данные томов `sds-local-volume`, `sds-replicated-volume` или `local-path-provisioner`, перенесите с них данные: master-узлы заменяются новыми. Порядок описан в разделе [«Как вывести из кластера узел с данными томов?»](/modules/node-manager/faq.html#как-вывести-из-кластера-узел-с-данными-томов).
1. Убедитесь, что очередь Deckhouse пуста.

   ```shell
   d8 system queue list
   ```

1. **На локальной машине** авторизуйтесь в хранилище образов контейнеров (измените адрес хранилища образов при необходимости):

   ```shell
   docker login registry.deckhouse.ru
   ```

   В процессе авторизации необходимо будет ввести `Username` и `Password`.

   > При авторизации в хранилище `registry.deckhouse.ru` поле `Username` должно иметь значение `license-token`, а `Password` — содержать ключ лицензии Deckhouse Platform.

1. **На локальной машине** запустите контейнер [установщика](../../../../glossary.html#installer) Deckhouse Platform соответствующей [редакции](../../../../glossary.html#edition) и версии (измените адрес хранилища образов при необходимости):

   ```bash
   DH_VERSION=$(d8 k -n d8-system get deployment deckhouse -o jsonpath='{.metadata.annotations.core\.deckhouse\.io\/version}') 
   DH_EDITION=$(d8 k -n d8-system get deployment deckhouse -o jsonpath='{.metadata.annotations.core\.deckhouse\.io\/edition}' | tr '[:upper:]' '[:lower:]' ) 
   docker run --pull=always -it -v "$HOME/.ssh/:/tmp/.ssh/" \
     registry.deckhouse.ru/deckhouse/${DH_EDITION}/install:${DH_VERSION} bash
   ```

1. **В контейнере с инсталлятором** выполните следующую команду, чтобы проверить состояние перед началом работы:

   ```bash
   dhctl terraform check --ssh-agent-private-keys=/tmp/.ssh/<SSH_KEY_FILENAME> --ssh-user=<USERNAME> \
     --ssh-host <MASTER-NODE-0-HOST> --ssh-host <MASTER-NODE-1-HOST> --ssh-host <MASTER-NODE-2-HOST>
   ```

   Ответ должен сообщить, что Terraform не нашёл расхождений и изменений не требуется.

1. **В контейнере с инсталлятором** выполните следующую команду и укажите необходимый образ ОС в параметре `masterNodeGroup.instanceClass` (укажите адреса всех master-узлов в параметре `--ssh-host`):

   ```bash
   dhctl config edit provider-cluster-configuration --ssh-agent-private-keys=/tmp/.ssh/<SSH_KEY_FILENAME> --ssh-user=<USERNAME> \
     --ssh-host <MASTER-NODE-0-HOST> --ssh-host <MASTER-NODE-1-HOST> --ssh-host <MASTER-NODE-2-HOST>
   ```

1. **В контейнере с инсталлятором** выполните следующую команду, чтобы провести обновление узлов:

   Внимательно изучите действия, которые планирует выполнить `converge`, когда запрашивает подтверждение.

   При выполнении команды узлы будут заменены на новые с подтверждением на каждом узле. Замена будет выполняться по очереди в обратном порядке (2,1,0).

   ```bash
   dhctl converge --ssh-agent-private-keys=/tmp/.ssh/<SSH_KEY_FILENAME> --ssh-user=<USERNAME> \
     --ssh-host <MASTER-NODE-0-HOST> --ssh-host <MASTER-NODE-1-HOST> --ssh-host <MASTER-NODE-2-HOST>
   ```

   Следующие действия **выполняйте поочерёдно на каждом** master-узле, начиная с узла с наивысшим номером (с суффиксом 2) и заканчивая узлом с наименьшим номером (с суффиксом 0).

1. **На созданном узле** откройте журнал systemd-юнита `bashible.service`. Дождитесь окончания настройки узла — в журнале должно появиться сообщение `nothing to do`:

   ```bash
   journalctl -fu bashible.service
   ```

1. Проверьте, что узел etcd отобразился в списке узлов кластера:

   ```bash
   for pod in $(d8 k -n kube-system get pod -l component=etcd,tier=control-plane -o name); do
     d8 k -n kube-system exec "$pod" -- etcdctl --cacert /etc/kubernetes/pki/etcd/ca.crt \
     --cert /etc/kubernetes/pki/etcd/ca.crt --key /etc/kubernetes/pki/etcd/ca.key \
     --endpoints https://127.0.0.1:2379/ member list -w table
     if [ $? -eq 0 ]; then
       break
     fi
   done
   ```

1. Убедитесь, что [`control-plane-manager`](/modules/control-plane-manager/) функционирует на узле.

   ```bash
   d8 k -n kube-system wait pod --timeout=10m --for=condition=ContainersReady \
     -l app=d8-control-plane-manager --field-selector spec.nodeName=<MASTER-NODE-N-NAME>
   ```

1. Выполните проверку очереди Deckhouse и убедитесь, что отсутствуют ошибки, с помощью команды:

   ```shell
   d8 system queue list
   ```

1. Перейдите к обновлению следующего узла.

#### В статическом кластере

Инструкция ниже описывает замену ОС на master-узлах, которые добавлены в кластер **вручную** с помощью скрипта `bootstrap.sh`. Выполняйте шаги поочерёдно для каждого master-узла и переходите к следующему только после того, как текущий узел вернулся в кластер и стал работоспособен.

{% alert level="warning" %}
Если master-узлы управляются [Cluster API Provider Static](../../../../glossary.html#caps) (CAPS) через ресурсы StaticInstance, не используйте эту инструкцию. Сначала [удалите StaticInstance](../node/bare-metal-node.html#удаление-staticinstance), установите требуемую ОС и снова [добавьте узел](#добавление-master-узлов-в-статический-или-гибридный-кластер) в NodeGroup `master`.
{% endalert %}

{% alert level="warning" %}
Если в кластере используется модуль [`stronghold`](/modules/stronghold/), перед добавлением или удалением master-узла убедитесь, что модуль находится в полностью работоспособном состоянии. Перед началом любых изменений настоятельно рекомендуется создать [резервную копию данных модуля](/products/stronghold/documentation/admin/backups/overview/).
{% endalert %}

Чтобы изменить ОС вручную добавленного master-узла, выполните следующие шаги:

1. Сделайте [резервную копию etcd](../../backup/backup-and-restore.html#резервное-копирование-etcd) и директории `/etc/kubernetes`. Если используется модуль `stronghold`, убедитесь, что создана резервная копия его данных.
1. Проверьте состояние кластера, отсутствие алертов и незавершённых задач в очереди Deckhouse:

   ```shell
   d8 status
   ```

1. Если на master-узле хранятся данные томов `sds-local-volume`, `sds-replicated-volume` или `local-path-provisioner`, перенесите с него данные, как описано в разделе [«Как вывести из кластера узел с данными томов?»](/modules/node-manager/faq.html#как-вывести-из-кластера-узел-с-данными-томов).

1. Снимите с узла лейблы master-узла:

   ```shell
   d8 k label node <MASTER_NODE_NAME> node-role.kubernetes.io/control-plane- \
     node-role.kubernetes.io/master- node.deckhouse.io/group-
   ```

   где `<MASTER_NODE_NAME>` — имя изменяемого master-узла.

1. Убедитесь, что узел удалён из списка членов кластера etcd:

   ```shell
   for pod in $(d8 k -n kube-system get pod -l component=etcd,tier=control-plane -o name); do
     d8 k -n kube-system exec "$pod" -- etcdctl --cacert /etc/kubernetes/pki/etcd/ca.crt \
       --cert /etc/kubernetes/pki/etcd/ca.crt --key /etc/kubernetes/pki/etcd/ca.key \
       --endpoints https://127.0.0.1:2379/ member list -w table
     if [ $? -eq 0 ]; then
       break
     fi
   done
   ```

1. Вытесните нагрузку с узла командой `d8 k drain`:

   ```shell
   d8 k drain <MASTER_NODE_NAME> --ignore-daemonsets --delete-emptydir-data
   ```

   Параметр `--ignore-daemonsets` позволяет продолжить drain, оставив на узле поды DaemonSet. Например, на узле остаются агент CNI и узловые компоненты [CSI-драйверов](../../../../glossary.html#csi-driver). [Статические поды](../../../../glossary.html#static-pod) control plane, включая kube-apiserver и etcd, также не удаляются командой drain.

   Успешное выполнение команды означает завершение выселения подов, подлежащих обработке drain. Оно не означает остановку всех компонентов узла. Для завершения вывода master-узла выполните последующие шаги этой инструкции.

   Подробнее — [в разделе об особенностях поведения системных подов](../../../../reference/system_pods_behaviour.html).

1. Принудительно удалите оставшиеся на узле поды:

   ```shell
   d8 k delete pods --all-namespaces --field-selector spec.nodeName=<MASTER_NODE_NAME> --force
   ```

1. Удалите объект Node:

   ```shell
   d8 k delete node <MASTER_NODE_NAME>
   ```

1. На удаляемом master-узле очистите данные Deckhouse Platform. Команда необратимо удаляет данные Kubernetes и Deckhouse Platform с узла. Перед выполнением убедитесь, что выбран правильный узел и созданы необходимые резервные копии:

   ```shell
   bash /var/lib/bashible/cleanup_static_node.sh --yes-i-am-sane-and-i-understand-what-i-am-doing
   ```

1. Установите на узле требуемую ОС.
1. На одном из оставшихся в кластере master-узлов получите и раскодируйте скрипт для добавления master-узла:

   ```shell
   d8 k -n d8-cloud-instance-manager get secret manual-bootstrap-for-master \
     -o jsonpath='{.data.bootstrap\.sh}' | base64 -d > bootstrap.sh
   ```

1. Безопасно скопируйте полученный на предыдущем шаге файл `bootstrap.sh` на добавляемый узел и выполните его на этом узле от пользователя `root`:

   ```shell
   bash bootstrap.sh
   ```

1. **На добавляемом узле** откройте журнал systemd-юнита `bashible.service`. Дождитесь окончания настройки узла — в журнале должно появиться сообщение `nothing to do`:

   ```shell
   journalctl -fu bashible.service
   ```

1. Дождитесь перехода узла в статус `Ready`:

   ```shell
   d8 k wait node <MASTER_NODE_NAME> --for=condition=Ready --timeout=10m
   ```

1. Проверьте, что узел отобразился в списке членов кластера etcd:

   ```shell
   for pod in $(d8 k -n kube-system get pod -l component=etcd,tier=control-plane -o name); do
     d8 k -n kube-system exec "$pod" -- etcdctl --cacert /etc/kubernetes/pki/etcd/ca.crt \
       --cert /etc/kubernetes/pki/etcd/ca.crt --key /etc/kubernetes/pki/etcd/ca.key \
       --endpoints https://127.0.0.1:2379/ member list -w table
     if [ $? -eq 0 ]; then
       break
     fi
   done
   ```

1. Убедитесь, что [`control-plane-manager`](/modules/control-plane-manager/) функционирует на узле:

   ```shell
   d8 k -n kube-system wait pod --timeout=10m --for=condition=ContainersReady \
     -l app=d8-control-plane-manager --field-selector spec.nodeName=<MASTER_NODE_NAME>
   ```

1. Убедитесь, что в кластере нет алертов и незавершённых задач:

   ```shell
   d8 status
   ```

1. Повторите процедуру для следующего master-узла.

### Изменение образа ОС в кластере с одним master-узлом

Способ зависит от типа кластера: сначала добавьте дополнительные master-узлы, замените ОС в мультимастерном режиме, затем верните исходное число master-узлов.

{% alert level="warning" %}
Если в кластере используется модуль [`stronghold`](/modules/stronghold/), перед изменением master-узлов убедитесь, что модуль находится в полностью работоспособном состоянии. Перед началом изменений настоятельно рекомендуется создать [резервную копию данных модуля](/products/stronghold/documentation/admin/backups/overview/).
{% endalert %}

#### В облачном кластере

1. Преобразуйте [кластер с одним master-узлом](../../../../glossary.html#single-master) в мультимастерный в соответствии с [инструкцией](#добавление-master-узлов-в-облачном-кластере).
1. Измените ОС на master-узлах в соответствии с [инструкцией](#в-облачном-кластере).
1. Преобразуйте мультимастерный кластер в кластер с одним master-узлом в соответствии с [инструкцией](#уменьшение-числа-master-узлов-в-облачном-кластере).

#### В статическом кластере

1. Добавьте дополнительные master-узлы в соответствии с [инструкцией](#добавление-master-узлов-в-статический-или-гибридный-кластер).
1. Измените ОС на master-узлах в соответствии с [инструкцией](#в-статическом-кластере).
1. Выведите лишние master-узлы из роли control plane в соответствии с [инструкцией](#удаление-роли-master-с-узла-без-удаления-самого-узла). Затем удалите их из кластера командой `d8 k delete node <MASTER_NODE_NAME>` и выключите соответствующие серверы.

## Добавление master-узлов в статический или гибридный кластер

> Важно иметь нечетное количество [master-узлов](../../../../glossary.html#master-node) для обеспечения [кворума](../../../../glossary.html#quorum).

{% alert level="warning" %}
Если в кластере используется модуль [`stronghold`](/modules/stronghold/), перед изменением master-узлов убедитесь, что модуль находится в полностью работоспособном состоянии. Перед началом изменений настоятельно рекомендуется создать [резервную копию данных модуля](/products/stronghold/documentation/admin/backups/overview/).
{% endalert %}

В процессе установки Deckhouse Platform с настройками по умолчанию в NodeGroup `master` отсутствует секция [`spec.staticInstances.labelSelector`](/modules/node-manager/cr.html#nodegroup-v1-spec-staticinstances-labelselector) с настройками фильтра лейблов по ресурсам `staticInstances`. Из-за этого после изменения количества узлов `staticInstances` в NodeGroup `master` (параметр [`spec.staticInstances.count`](/modules/node-manager/cr.html#nodegroup-v1-spec-staticinstances-count)) при добавлении обычного узла с помощью [Cluster API Provider Static](../../../../glossary.html#caps) (CAPS) он может быть «перехвачен» и добавлен в NodeGroup `master`, даже если в соответствующем ему `StaticInstance` (в `metadata`) указан лейбл с `role`, отличающейся от `master`.
Чтобы избежать этого «перехвата», после установки Deckhouse Platform измените NodeGroup `master` — добавьте в нее секцию [`spec.staticInstances.labelSelector`](/modules/node-manager/cr.html#nodegroup-v1-spec-staticinstances-labelselector) с настройками фильтра лейблов по ресурсам `staticInstances`. Пример NodeGroup `master` с `spec.staticInstances.labelSelector`:

```yaml
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: master
spec:
  nodeType: Static
  staticInstances:
    count: 2
    labelSelector:
      matchLabels:
        role: master
```

Далее при добавлении в кластер master-узлов с помощью CAPS указывайте в соответствующих им `StaticInstance` лейбл, заданный в `spec.staticInstances.labelSelector` NodeGroup `master`. Пример:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: StaticInstance
metadata:
  name: static-master-1
  labels:
    # Лейбл, указанный в spec.staticInstances.labelSelector NodeGroup master.
    role: master
spec:
  # Укажите IP-адрес сервера статического узла.
  address: "<SERVER-IP>"
  credentialsRef:
    kind: SSHCredentials
    name: credentials
```

{% alert level="info" %}
При добавлении новых master-узлов с помощью CAPS и изменении в NodeGroup `master` количества master-узлов (параметр [`spec.staticInstances.count`](/modules/node-manager/cr.html#nodegroup-v1-spec-staticinstances-count)) учитывайте следующее:

При первоначальной установке кластера в конфигурации указывается первый master-узел, на который происходит установка.
Если после установки нужно сделать мультимастер и добавить master-узлы с помощью CAPS, в параметре `spec.staticInstances.count` NodeGroup `master` необходимо указать количество узлов на один меньше желаемого.

Например, если нужно сделать мультимастер с тремя master-узлами в `spec.staticInstances.count` NodeGroup `master` укажите значение `2` и создайте два `staticInstances` для добавляемых узлов. После их добавления в кластер количество master-узлов будет равно трём: master-узел, на который происходила установка и два master-узла, добавленные с помощью CAPS.
{% endalert %}

В остальном добавление master-узла в статический или [гибридный кластер](../../../../glossary.html#hybrid-cluster) аналогично добавлению обычного узла.
Воспользуйтесь для этого соответствующими [примерами](../node/bare-metal-node.html#добавление-узлов-в-bare-metal-кластере). Все необходимые действия по настройке компонентов control plane кластера на новом узле будут выполнены автоматически, дождитесь их завершения — появления master-узлов в статусе `Ready`.

## Добавление master-узлов в облачном кластере

Далее описана конвертация [кластера с одним master-узлом](../../../../glossary.html#single-master) в [мультимастерный кластер](../../../../glossary.html#multi-master).

{% alert level="warning" %}
Перед добавлением узлов убедитесь в наличии необходимых квот.
Важно иметь нечетное количество master-узлов для обеспечения кворума.
{% endalert %}

{% alert level="warning" %}
Если в кластере используется модуль [`stronghold`](/modules/stronghold/), перед добавлением или удалением [master-узла](../../../../glossary.html#master-node) убедитесь, что модуль находится в полностью работоспособном состоянии. Перед началом любых изменений настоятельно рекомендуется создать [резервную копию данных модуля](/products/stronghold/documentation/admin/backups/overview/).  
{% endalert %}

1. Сделайте [резервную копию etcd](../../backup/backup-and-restore.html#резервное-копирование-etcd) и директории `/etc/kubernetes`.
1. Скопируйте полученный архив за пределы кластера (например, на локальную машину).
1. Убедитесь, что в кластере нет алертов, которые могут помешать созданию новых master-узлов.
1. Убедитесь, что очередь Deckhouse пуста:

   ```shell
   d8 system queue list
   ```

1. **На локальной машине** авторизуйтесь в хранилище образов контейнеров (измените адрес хранилища образов при необходимости):

   ```shell
   docker login registry.deckhouse.ru
   ```

   В процессе авторизации необходимо будет ввести `Username` и `Password`.

   > При авторизации в хранилище `registry.deckhouse.ru` поле `Username` должно иметь значение `license-token`, а `Password` — содержать ключ лицензии Deckhouse Platform.

1. **На локальной машине** запустите контейнер [установщика](../../../../glossary.html#installer) Deckhouse Platform соответствующей [редакции](../../../../glossary.html#edition) и версии (измените адрес хранилища образов при необходимости):

   ```bash
   DH_VERSION=$(d8 k -n d8-system get deployment deckhouse -o jsonpath='{.metadata.annotations.core\.deckhouse\.io\/version}') 
   DH_EDITION=$(d8 k -n d8-system get deployment deckhouse -o jsonpath='{.metadata.annotations.core\.deckhouse\.io\/edition}' | tr '[:upper:]' '[:lower:]' ) 
   docker run --pull=always -it -v "$HOME/.ssh/:/tmp/.ssh/" \
     registry.deckhouse.ru/deckhouse/${DH_EDITION}/install:${DH_VERSION} bash
   ```

1. **В контейнере с инсталлятором** выполните следующую команду, чтобы проверить состояние перед началом работы:

   ```bash
   dhctl terraform check --ssh-agent-private-keys=/tmp/.ssh/<SSH_KEY_FILENAME> --ssh-user=<USERNAME> --ssh-host <MASTER-NODE-0-HOST>
   ```

   Ответ должен сообщить, что Terraform не нашёл расхождений и изменений не требуется.

1. **В контейнере с инсталлятором** выполните следующую команду и укажите требуемое количество master-узлов в параметре `masterNodeGroup.replicas`:

   ```bash
   dhctl config edit provider-cluster-configuration --ssh-agent-private-keys=/tmp/.ssh/<SSH_KEY_FILENAME> --ssh-user=<USERNAME> \
     --ssh-host <MASTER-NODE-0-HOST>
   ```

   > Для **Yandex Cloud**, при использовании внешних адресов на master-узлах, количество элементов массива в параметре `masterNodeGroup.instanceClass.externalIPAddresses` должно равняться количеству master-узлов. При использовании значения `Auto` (автоматический заказ публичных IP-адресов), количество элементов в массиве все равно должно соответствовать количеству master-узлов.
   >
   > Например, при трех master-узлах (`masterNodeGroup.replicas: 3`) и автоматическом заказе адресов, параметр `masterNodeGroup.instanceClass.externalIPAddresses` будет выглядеть следующим образом:
   >
   > ```yaml
   > externalIPAddresses:
   > - "Auto"
   > - "Auto"
   > - "Auto"
   > ```

1. **В контейнере с инсталлятором** выполните следующую команду для запуска масштабирования:

   ```bash
   dhctl converge --ssh-agent-private-keys=/tmp/.ssh/<SSH_KEY_FILENAME> --ssh-user=<USERNAME> --ssh-host <MASTER-NODE-0-HOST>
   ```

1. Дождитесь появления необходимого количества master-узлов в статусе `Ready` и готовности всех экземпляров [`control-plane-manager`](/modules/control-plane-manager/):

   ```bash
   d8 k -n kube-system wait pod --timeout=10m --for=condition=ContainersReady -l app=d8-control-plane-manager
   ```

## Уменьшение числа master-узлов в облачном кластере

Далее описана конвертация [мультимастерного кластера](../../../../glossary.html#multi-master) в [кластер с одним master-узлом](../../../../glossary.html#single-master).

{% alert level="warning" %}
Описанные ниже шаги необходимо выполнять с первого по порядку [master-узла](../../../../glossary.html#master-node) кластера (`master-0`). Это связано с тем, что кластер всегда масштабируется по порядку: например, невозможно удалить узлы `master-0` и `master-1`, оставив `master-2`.
{% endalert %}

{% alert level="warning" %}
Если в кластере используется модуль [`stronghold`](/modules/stronghold/), перед добавлением или удалением master-узла убедитесь, что модуль находится в полностью работоспособном состоянии. Перед началом любых изменений настоятельно рекомендуется создать [резервную копию данных модуля](/products/stronghold/documentation/admin/backups/overview/).  
{% endalert %}

1. Сделайте [резервную копию etcd](../../backup/backup-and-restore.html#резервное-копирование-etcd) и директории `/etc/kubernetes`.
1. Скопируйте полученный архив за пределы кластера (например, на локальную машину).
1. Убедитесь, что в кластере нет алертов, которые могут помешать обновлению master-узлов.
1. Если на master-узлах хранятся данные томов `sds-local-volume`, `sds-replicated-volume` или `local-path-provisioner`, перенесите данные с удаляемых master-узлов, как описано в разделе [«Как вывести из кластера узел с данными томов?»](/modules/node-manager/faq.html#как-вывести-из-кластера-узел-с-данными-томов).
1. Убедитесь, что очередь Deckhouse Platform пуста:

   ```shell
   d8 system queue list
   ```

1. **На локальной машине** авторизуйтесь в хранилище образов контейнеров (измените адрес хранилища образов при необходимости):

   ```shell
   docker login registry.deckhouse.ru
   ```

   В процессе авторизации необходимо будет ввести `Username` и `Password`.

   > При авторизации в хранилище `registry.deckhouse.ru` поле `Username` должно иметь значение `license-token`, а `Password` — содержать ключ лицензии Deckhouse Platform.

1. **На локальной машине** запустите контейнер [установщика](../../../../glossary.html#installer) Deckhouse Platform соответствующей [редакции](../../../../glossary.html#edition) и версии (измените адрес хранилища образов при необходимости):

   ```bash
   DH_VERSION=$(d8 k -n d8-system get deployment deckhouse -o jsonpath='{.metadata.annotations.core\.deckhouse\.io\/version}') 
   DH_EDITION=$(d8 k -n d8-system get deployment deckhouse -o jsonpath='{.metadata.annotations.core\.deckhouse\.io\/edition}' | tr '[:upper:]' '[:lower:]' ) 
   docker run --pull=always -it -v "$HOME/.ssh/:/tmp/.ssh/" \
     registry.deckhouse.ru/deckhouse/${DH_EDITION}/install:${DH_VERSION} bash
   ```

1. **В контейнере с инсталлятором** выполните следующую команду и укажите `1` в параметре `masterNodeGroup.replicas`:

   ```bash
   dhctl config edit provider-cluster-configuration --ssh-agent-private-keys=/tmp/.ssh/<SSH_KEY_FILENAME> \
     --ssh-user=<USERNAME> --ssh-host <MASTER-NODE-0-HOST>
   ```

   > Для **Yandex Cloud** при использовании внешних адресов на master-узлах количество элементов массива в параметре `masterNodeGroup.instanceClass.externalIPAddresses` должно равняться количеству master-узлов. При использовании значения `Auto` (автоматический заказ публичных IP-адресов) количество элементов в массиве все равно должно соответствовать количеству master-узлов.
   >
   > Например, при одном master-узле (`masterNodeGroup.replicas: 1`) и автоматическом заказе адресов параметр `masterNodeGroup.instanceClass.externalIPAddresses` будет выглядеть следующим образом:
   >
   > ```yaml
   > externalIPAddresses:
   > - "Auto"
   > ```

1. **В контейнере с инсталлятором** выполните следующую команду для запуска масштабирования:

   ```bash
   dhctl converge --ssh-agent-private-keys=/tmp/.ssh/<SSH_KEY_FILENAME> --ssh-user=<USERNAME> --ssh-host <MASTER-NODE-0-HOST>
   ```

   > Для **OpenStack** и **VK Cloud (OpenStack)** после [подтверждения удаления](../../../../glossary.html#deletion-confirmation) узла обязательно проверьте удаление диска `<prefix>kubernetes-data-N` в самом Openstack.
   >
   > Например, при удалении узла `cloud-demo-master-2` в веб-интерфейсе Openstack или в OpenStack CLI необходимо проверить отсутствие диска `cloud-demo-kubernetes-data-2`.
   >
   > В случае, если диск `kubernetes-data` останется, при увеличении количества master-узлов могут возникнуть проблемы в работе ETCD.

1. Выполните проверку очереди Deckhouse и убедитесь, что отсутствуют ошибки, с помощью команды:

   ```shell
   d8 system queue list
   ```

### Доступ к контроллеру Deckhouse Platform в мультимастерном кластере

В кластерах с несколькими master-узлами Deckhouse Platform запускается в [режиме высокой доступности](../../../../glossary.html#ha-mode) (в нескольких экземплярах). Для доступа к активному контроллеру Deckhouse Platform можно использовать следующую команду (на примере команды `deckhouse-controller queue list`):

```shell
d8 system queue list
```
