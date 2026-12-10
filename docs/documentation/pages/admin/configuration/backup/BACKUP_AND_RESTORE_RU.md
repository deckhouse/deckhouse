---
title: Резервное копирование и восстановление
permalink: ru/admin/configuration/backup/backup-and-restore.html
description: Настройка резервного копирования и восстановления в Deckhouse Platform. Ручное восстановление кластера, восстановление после катастроф. Стратегии защиты данных.
lang: ru
---

## Ручное восстановление кластера

### Восстановление кластера с одним control-plane узлом

Для корректного восстановления кластера выполните следующие шаги на [master-узле](../../../glossary.html#master-node):

1. Подготовьте утилиту `etcdutl`. Найдите и скопируйте исполняемый файл на узле:

   ```shell
   ETCD_PID=$(crictl inspect $(crictl ps --name etcd -q | head -1) | jq .info.pid)
   cp /proc/${ETCD_PID}/root/usr/bin/etcdutl /usr/local/bin/etcdutl
   chmod +x /usr/local/bin/etcdutl
   ```

   Проверьте версию `etcdutl`:

   ```shell
   etcdutl version
   ```

   Убедитесь, что результат команды `etcdutl version` отображается без ошибок.

   При отсутствии `etcdutl` скачайте исполняемый файл из [официального репозитория etcd](https://github.com/etcd-io/etcd/releases), выбрав версию, которая соответствует версии etcd в кластере:

   ```shell
   wget "https://github.com/etcd-io/etcd/releases/download/v3.6.1/etcd-v3.6.1-linux-amd64.tar.gz"
   tar -xzvf etcd-v3.6.1-linux-amd64.tar.gz && mv etcd-v3.6.1-linux-amd64/etcdutl /usr/local/bin/etcdutl
   ```

1. Проверьте версию etcd в кластере (при доступном Kubernetes API) выполнив команду:

   ```shell
   d8 k -n kube-system exec -ti etcd-$(hostname) -- etcdutl version
   ```

   Если команда выполнится успешно, вы увидите актуальную версию etcd.

1. Остановите etcd. Переместите манифест etcd, чтобы kubelet прекратил запуск соответствующего пода с помощью команды:

   ```shell
   mv /etc/kubernetes/manifests/etcd.yaml ~/etcd.yaml
   ```

1. Убедитесь, что под etcd остановлен:

   ```shell
   crictl ps | grep etcd
   ```

   Если команда не возвращает данных о запущенном поде etcd, значит он успешно остановлен.

1. Сохраните текущие данные etcd. Создайте резервную копию текущего состояния каталога `member`:

   ```shell
   cp -r /var/lib/etcd/member/ /var/lib/deckhouse-etcd-backup
   ```

   В случае непредвиденных обстоятельств вы сможете вернуться к этим файлам.

1. Переместите файл резервной копии etcd. Скопируйте или перенесите файл резервной копии etcd [`etcd-backup.snapshot`](#создание-резервных-копий-с-помощью-deckhousecli) в домашнюю директорию текущего пользователя (root):

   ```shell
   cp /путь/до/резервной/копии/etcd-backup.snapshot ~/etcd-backup.snapshot
   ```

   Убедитесь, что файл доступен для чтения:

   ```shell
   ls -la ~/etcd-backup.snapshot
   ```

1. Очистите директорию etcd. Удалите старые данные, чтобы подготовить etcd к восстановлению из резервной копии:

   ```shell
   rm -rf /var/lib/etcd
   ```

   Проверьте, что каталог `/var/lib/etcd` теперь пуст или отсутствует:

   ```shell
   ls -la /var/lib/etcd
   ```

1. Восстановите базу данных etcd из резервной копии. Воспользуйтесь `etcdutl` для восстановления:

   ```shell
   ETCDCTL_API=3 etcdutl snapshot restore ~/etcd-backup.snapshot --data-dir=/var/lib/etcd
   ```

   После завершения команды проверьте, что в каталоге `/var/lib/etcd/` появились файлы, соответствующие восстановленному состоянию.

1. Запустите etcd. Верните манифест etcd в рабочую директорию, чтобы kubelet вновь запустил под etcd:

   ```shell
   mv ~/etcd.yaml /etc/kubernetes/manifests/etcd.yaml
   ```

1. Дождитесь, пока под будет создан и перейдёт в состояние `Running`. Убедитесь, что он действительно запущен:

   ```shell
   crictl ps --label io.kubernetes.pod.name=etcd-$HOSTNAME
   ```

   Процесс запуска может занять некоторое время. После успешного старта etcd кластер будет восстановлен из резервной копии.

   Пример вывода:

   <!-- markdownlint-disable MD031 -->
   ```console
   CONTAINER        IMAGE            CREATED              STATE     NAME      ATTEMPT     POD ID          POD
   4b11d6ea0338f    16d0a07aa1e26    About a minute ago   Running   etcd      0           ee3c8c7d7bba6   etcd-gs-test
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

1. Перезапустите master-узел.

### Восстановление мультимастерного кластера

Для корректного восстановления [мультимастерного кластера](../../../glossary.html#multi-master) выполните следующие шаги:

1. Активируйте режим High Availability (HA). Это необходимо, чтобы сохранить хотя бы одну реплику Prometheus и его PVC, поскольку в [кластере с одним master-узлом](../../../glossary.html#single-master) HA по умолчанию отключён.

1. Включите режим обслуживания на оставшемся master-узле, чтобы `control-plane-manager` не создавал новых операций на нём во время процедуры восстановления (CPM при этом продолжит штатно убирать компоненты с отсоединяемых узлов):

   ```shell
   d8 k label cpn <ИМЯ_ОСТАВШЕГОСЯ_MASTER> control-plane-manager.deckhouse.io/maintenance=""
   ```

1. Переведите кластер в режим с одним master-узлом:

   - В [облачном кластере](../../../glossary.html#cloud-cluster) воспользуйтесь [инструкцией](../platform-scaling/control-plane/scaling-and-changing-master-nodes.html#типовые-сценарии-масштабирования).
   - В [статическом кластере](../../../glossary.html#static-cluster) выведите лишние master-узлы из роли `control-plane` по [инструкции](../platform-scaling/control-plane/scaling-and-changing-master-nodes.html#удаление-роли-master-с-узла-без-удаления-самого-узла), после чего удалите их из кластера.
   - В статическом кластере с настроенным [режимом HA](../../../glossary.html#ha-mode) на базе двух master-узлов и [arbiter-узла](../../../glossary.html#arbiter-node) удалите arbiter-узел и лишние master-узлы.
   - В облачном кластере с настроенным режимом HA на базе двух master-узлов и arbiter-узла воспользуйтесь [инструкцией](../platform-scaling/control-plane/scaling-and-changing-master-nodes.html#уменьшение-числа-master-узлов-в-облачном-кластере) для удаления лишних мастер-узлов и arbiter-узла.

1. Восстановите etcd из резервной копии на единственном оставшемся master-узле. Следуйте [инструкции](#восстановление-кластера-с-одним-control-plane-узлом) для кластера с одним control-plane узлом.

1. Убедитесь, что метка режима обслуживания снята с оставшегося master-узла (после восстановления из резервной копии она, как правило, уже отсутствует, но лучше проверить явно):

   ```shell
   d8 k label cpn <ИМЯ_ОСТАВШЕГОСЯ_MASTER> control-plane-manager.deckhouse.io/maintenance-
   ```

1. Когда работа etcd будет восстановлена, удалите из кластера информацию об уже удаленных в первом пункте master-узлах, воспользовавшись следующей командой (укажите название узла):

   ```shell
   d8 k delete node <ИМЯ_MASTER_УЗЛА>
   ```

   > **Внимание.** При недоступности команд `d8 k` или `kubectl` на узле проверьте файл конфигурации `/etc/kubernetes/kubernetes-api-proxy/upstreams.json`. В нем должен быть указан только ваш текущий API-сервер. Если в конфигурации содержатся строки с IP-адресами старых master-узлов, удалите их. Аналогичным образом исправьте конфигурацию на всех остальных узлах.

1. Перезапустите master-узел. Убедитесь, что остальные узлы перешли в состояние `Ready`.

1. Дождитесь выполнения заданий из очереди Deckhouse:

   ```shell
   d8 system queue main
   ```

1. Переведите кластер обратно в мультимастерный режим. Для облачных кластеров используйте [инструкцию](../platform-scaling/control-plane/scaling-and-changing-master-nodes.html#типовые-сценарии-масштабирования).

После этих шагов кластер будет успешно восстановлен в мультимастерной конфигурации.

## Восстановление отдельных объектов

### Восстановление объектов Kubernetes из резервной копии etcd

Чтобы восстановить отдельные объекты кластера (например, конкретные Deployment, Secret или ConfigMap) из резервной копии etcd, выполните следующие шаги:

1. Запустите временный экземпляр etcd. Создайте отдельную копию etcd, которая будет работать независимо от основного кластера.
1. Загрузите во временный экземпляр etcd данные из [резервной копии](#резервное-копирование-etcd). Используйте существующий файл резервной копии etcd, чтобы заполнить временный экземпляр нужными данными.
1. Выгрузите манифесты необходимых объектов в формате YAML.
1. Восстановите объекты кластера из выгруженных YAML-файлов.

### Пример шагов по восстановлению объектов из резервной копии etcd

В следующем примере `etcd-backup.snapshot` — [файл резервной копии etcd](#резервное-копирование-etcd), `infra-production` — неймспейс, в котором нужно восстановить объекты.

- Для выгрузки бинарных данных из etcd потребуется утилита [auger](https://github.com/etcd-io/auger/tree/main). Соберите ее из исходного кода на любой машине с Docker (на узлах кластера это сделать невозможно) с помощью следующих команд:

  ```shell
  git clone -b v1.0.1 --depth 1 https://github.com/etcd-io/auger
  cd auger
  make release
  build/auger -h
  ```
  
- Получившийся исполняемый файл `build/auger`, а также файл резервной копии etcd загрузите на [master-узел](../../../glossary.html#master-node), с которого будут выполняться дальнейшие действия.

- Если кластер работал в [редакции](../../../glossary.html#edition) Deckhouse Platform Core или Ultimate, часть значений объектов в etcd может быть сжата алгоритмом zstd (такое значение начинается с `k8s:cmp:zstd:v1:`). Для их восстановления на master-узле дополнительно потребуется утилита `zstd`.

- Этот способ не подходит для зашифрованных значений следующих объектов:
  - Secret — при включённом [параметре `apiserver.encryptionEnabled`](/modules/control-plane-manager/configuration.html#parameters-apiserver-encryptionenabled) модуля `control-plane-manager`;
  - всех объектов в редакциях Deckhouse Platform Certified Core или Certified Pro, где kube-apiserver подписывает значения в etcd (параметр `apiserver.signature`). Утилита `auger` такие значения не декодирует.

Действия ниже выполняются на master-узле в кластере, на который предварительно был загружен файл резервной копии etcd и утилита `auger`:

1. Установите корректные права доступа для файла резервной копии etcd:

   ```shell
   chmod 644 etcd-backup.snapshot
   ```

1. Установите полный путь до файла резервной копии etcd и до утилиты в переменных окружения:

   ```shell
   SNAPSHOT=/root/etcd-restore/etcd-backup.snapshot
   AUGER_BIN=/root/auger 
   chmod +x $AUGER_BIN
   ```

1. Запустите под с временным экземпляром etcd:

   - Создайте манифест пода. Он будет запускаться именно на текущем master-узле, выбрав его по переменной `$HOSTNAME`, и смонтирует файл резервной копии etcd по пути `$SNAPSHOT` для загрузки во временный экземпляр etcd:

     ```shell
     cat <<EOF >etcd.pod.yaml 
     apiVersion: v1
     kind: Pod
     metadata:
       name: etcdrestore
       namespace: default
     spec:
       nodeName: $HOSTNAME
       tolerations:
       - operator: Exists
       initContainers:
       - command:
         - etcdutl
         - snapshot
         - restore
         - "/tmp/etcd-snapshot"
         - --data-dir=/default.etcd
         image: $(kubectl -n kube-system get pod -l component=etcd -o jsonpath="{.items[*].spec.containers[*].image}" | cut -f 1 -d ' ')
         imagePullPolicy: IfNotPresent
         name: etcd-snapshot-restore
         # Раскоментируйте фрагмент ниже, чтобы задать лимиты для контейнера, если ресурсов узла недостаточно для его запуска.
         # resources:
         #   requests:
         #     ephemeral-storage: "200Mi"
         #   limits:
         #     ephemeral-storage: "500Mi"
         volumeMounts:
         - name: etcddir
           mountPath: /default.etcd
         - name: etcd-snapshot
           mountPath: /tmp/etcd-snapshot
           readOnly: true
       containers:
       - command:
         - etcd
         image: $(kubectl -n kube-system get pod -l component=etcd -o jsonpath="{.items[*].spec.containers[*].image}" | cut -f 1 -d ' ')
         imagePullPolicy: IfNotPresent
         name: etcd-temp
         volumeMounts:
         - name: etcddir
           mountPath: /default.etcd
       volumes:
       - name: etcddir
         emptyDir: {}
         # Используйте фрагмент ниже вместо emptyDir: {}, чтобы задать лимиты для контейнера, если ресурсов узла недостаточно для его запуска.
         # emptyDir:
         #  sizeLimit: 500Mi
       - name: etcd-snapshot
         hostPath:
           path: $SNAPSHOT
           type: File
     EOF
     ```

   - Запустите под:

     ```shell
     d8 k create -f etcd.pod.yaml
     ```

1. Установите нужные переменные. В текущем примере:

   - `infra-production` — неймспейс, в пределах которого выполняется поиск ресурсов.

   - `/root/etcd-restore/output` — каталог для восстановленных манифестов.

   - `/root/auger` — путь до исполняемого файла утилиты `auger`:

     ```shell
     FILTER=infra-production
     BACKUP_OUTPUT_DIR=/root/etcd-restore/output
     mkdir -p $BACKUP_OUTPUT_DIR && cd $BACKUP_OUTPUT_DIR
     ```

1. Выполните команды, которые отфильтруют список нужных ресурсов по переменной `$FILTER` и выгрузят их в каталог `$BACKUP_OUTPUT_DIR`:

   ```shell
   RAW_VALUE=$(mktemp)
   files=($(kubectl -n default exec etcdrestore -c etcd-temp -- etcdctl --endpoints=localhost:2379 get / --prefix --keys-only | grep "$FILTER"))
   for file in "${files[@]}"
   do
     FILENAME=$(echo "$file" | sed -e "s#/registry/##g;s#/#_#g")
     kubectl -n default exec etcdrestore -c etcd-temp -- etcdctl --endpoints=localhost:2379 get "$file" --print-value-only > "$RAW_VALUE"
     if [ "$(head -c 16 "$RAW_VALUE" | tr -d '\0')" = "k8s:cmp:zstd:v1:" ]; then
       tail -c +17 "$RAW_VALUE" | head -c -1 | zstd -d | $AUGER_BIN decode > "$BACKUP_OUTPUT_DIR/$FILENAME.yaml"
     else
       $AUGER_BIN decode < "$RAW_VALUE" > "$BACKUP_OUTPUT_DIR/$FILENAME.yaml"
     fi
     echo "$BACKUP_OUTPUT_DIR/$FILENAME.yaml"
   done
   rm -f "$RAW_VALUE"
   ```

1. [Восстановите объекты](#восстановление-объектов-кластера-из-выгруженных-yaml-файлов) кластера из выгруженных YAML-файлов.

1. Удалите под с временным экземпляром etcd:

   ```bash
   d8 k -n default delete pod etcdrestore
   ```

### Восстановление объектов кластера из выгруженных YAML-файлов

Для восстановления объектов выполните следующие шаги:

1. Подготовьте YAML-файлы к восстановлению. Перед тем как загружать объекты обратно в кластер, удалите из их описаний технические поля, которые могли устареть или нарушить процесс восстановления:

   - `creationTimestamp`;
   - `UID`;
   - `status`.

   Редактирование можно выполнить вручную или с помощью утилит для обработки YAML/JSON (например, `yq` или `jq`).

1. Создайте объекты в кластере. Для восстановления ресурсов выполните команду:

   ```shell
   d8 k create -f <ПУТЬ_К_ФАЙЛУ>.yaml
   ```

   При необходимости можно указать путь к конкретному файлу или каталогу.

1. Если нужно массово восстановить сразу несколько объектов, воспользуйтесь утилитой `find`:

   ```shell
   find $BACKUP_OUTPUT_DIR -type f -name "*.yaml" -exec d8 k create -f {} \;
   ```

   Эта команда найдёт все .yaml-файлы в заданном каталоге `$BACKUP_OUTPUT_DIR` и поочерёдно применит к ним `d8 k create`.

После выполнения этих шагов выбранные объекты будут воссозданы в кластере согласно описаниям из YAML-файлов.

### Восстановление ключа кластера для лицензирования

Лицензирование Deckhouse Platform хранит ключ кластера и счётчик регистраций в двух объектах:

- Secret `d8-system/cluster-key` содержит ключ кластера.
- ConfigMap `d8-system/license-registration` содержит счётчик файлов данных кластера. Личный кабинет принимает файл данных кластера, только если его номер больше номеров загруженных ранее файлов.

[Лицензионный ключ](../../../glossary.html#license-key) выпускается для UUID кластера из ConfigMap `kube-system/d8-cluster-uuid` и может быть дополнительно привязан к ключу кластера.

Если в кластере есть эти объекты, включайте оба в его резервные копии. [Резервная копия etcd](#резервное-копирование-etcd) их содержит. Чтобы сохранить их отдельно, выполните:

```shell
d8 k -n d8-system get configmap license-registration -o yaml > license-registration.yaml
d8 k -n d8-system get secret cluster-key -o yaml > cluster-key.yaml
```

Храните `cluster-key.yaml` так же надёжно, как другие секреты кластера.

Если ключ кластера повреждён или Deckhouse Platform создал новый, потому что Secret был утерян или кластер развёрнут заново из резервной копии, лицензионные ключи, привязанные к старому ключу кластера, перестают действовать. Если у кластера остался UUID, для которого выпущены лицензионные ключи, восстановите ключ кластера из резервной копии. Кластеру с другим UUID нужны собственные лицензионные ключи, каким бы ни был его ключ кластера: получите их в личном кабинете.

Изменять эти два объекта могут только Deckhouse Platform и `system:sudouser`, поэтому инструмент резервного копирования не может восстановить их от имени своей учётной записи. Восстановите их вручную:

1. Возьмите манифесты обоих объектов из одной и той же, самой свежей резервной копии и подготовьте их, как описано в разделе [«Восстановление объектов кластера из выгруженных YAML-файлов»](#восстановление-объектов-кластера-из-выгруженных-yaml-файлов). Дополнительно удалите поля `resourceVersion` и `managedFields`.
1. Примените манифесты от имени `system:sudouser`. Команда заменит объекты, которые Deckhouse Platform создал вместо них:

   ```shell
   d8 k --as=system:sudouser apply --server-side --force-conflicts -f license-registration.yaml -f cluster-key.yaml
   ```

Deckhouse Platform подхватывает восстановленный ключ в течение часа. После этого лицензионные ключи, выпущенные для кластера, снова действуют: и восстановленные из резервной копии, и заново загруженные в разделе «Лицензирование» [веб-интерфейса Deckhouse](../../../glossary.html#web-ui). Чтобы вывести записи, которые всё ещё отклонены как выпущенные под другой ключ кластера, выполните:

```shell
d8 k get clusterlicenses -o jsonpath='{range .items[*]}{range .status.records[?(@.reason=="ClusterKeyMismatch")]}{.id}: {.message}{"\n"}{end}{range .status.records[?(@.reason=="ClusterKeyMissing")]}{.id}: {.message}{"\n"}{end}{end}'
```

Когда ключ подхвачен, вывод пуст. Запись с причиной `ClusterMismatch` выпущена для другого UUID кластера, восстановление ключа её не меняет.

### Восстановление манифестов компонентов control plane из резервной копии control-plane-manager

Перед применением любого изменения к компонентам control plane (`etcd`, `kube-apiserver`, `kube-controller-manager` или `kube-scheduler`) модуль `control-plane-manager` автоматически создаёт резервную копию файлов, которые он собирается перезаписать на узле. Резервные копии сохраняются отдельно для каждого компонента и каждой операции по следующему пути:

```text
/etc/kubernetes/deckhouse/backup/<Компонент>/<имя-операции>/
```

Модуль `control-plane-manager` сохраняет 7 последних операций для каждого компонента. Более старые резервные копии удаляются автоматически. Содержимое директории с резервной копией зависит от компонента. Например, для `kube-apiserver` сохраняется манифест [статического пода](../../../glossary.html#static-pod), TLS-сертификаты и файл `admin.conf`:

```text
/etc/kubernetes/deckhouse/backup/KubeAPIServer/kubeapiserver-ef53e5-n2snk/
├── manifests/kube-apiserver.yaml
├── pki/apiserver.crt
├── pki/apiserver.key
└── admin.conf
```

Рядом с резервной копией в директории `/etc/kubernetes/deckhouse/diffs/<компонент>/<имя-операции>/` модуль сохраняет файл с различиями (unified diff) внесённых изменений. Например:

```text
/etc/kubernetes/deckhouse/diffs/KubeAPIServer/kubeapiserver-ef53e5-n2snk/
├── manifests/kube-apiserver.yaml.diff
└── extra-files/...
```

Эти резервные копии можно использовать, чтобы вернуть компонент control plane к предыдущему состоянию — например, если изменение, применённое `control-plane-manager` (в том числе после изменения ModuleConfig), привело к его неработоспособности.

Чтобы восстановить файлы компонента control plane из резервной копии `control-plane-manager`, выполните следующее:

1. На нужном master-узле просмотрите список доступных резервных копий для компонента и выберите операцию, из которой нужно восстановить файлы:

   ```shell
   ls -lt /etc/kubernetes/deckhouse/backup/<КОМПОНЕНТ>/
   ```

   При необходимости изучите соответствующий diff-файл, чтобы понять, что именно изменилось в этой операции:

   ```shell
   cat /etc/kubernetes/deckhouse/diffs/<КОМПОНЕНТ>/<ИМЯ_ОПЕРАЦИИ>/manifests/*.diff
   ```

1. Включите maintenance-режим [для ресурса ControlPlaneNode](/modules/control-plane-manager/cr.html#controlplanenode) этого узла. Это предотвратит создание модулем `control-plane-manager` новых операций на узле, пока вы вручную восстанавливаете файлы. Уже выполняющаяся операция при этом не прерывается.

   ```shell
   d8 k label cpn <ИМЯ_УЗЛА> control-plane-manager.deckhouse.io/maintenance=""
   ```

1. Скопируйте нужные файлы из директории с резервной копией обратно в исходное расположение, сохранив их относительный путь внутри `/etc/kubernetes`. Например, чтобы восстановить манифест `kube-apiserver`:

   ```shell
   cp /etc/kubernetes/deckhouse/backup/KubeAPIServer/<ИМЯ_ОПЕРАЦИИ>/manifests/kube-apiserver.yaml /etc/kubernetes/manifests/kube-apiserver.yaml
   ```

   Если восстановлен манифест статического пода, kubelet автоматически перезапустит соответствующий под, и дополнительные действия не требуются.

1. Если вы восстановили сертификаты, ключи, файл `admin.conf` или другие файлы из `pki/`, но не изменяли сам манифест, перезапустите под соответствующего компонента вручную. Kubelet отслеживает изменения только в файле манифеста и не перезапускает контейнер при изменении смонтированных файлов.

   Достаточно удалить под, после чего kubelet пересоздаст его из не изменившегося статического манифеста:

   ```shell
   d8 k -n kube-system delete po <ИМЯ_ПОДА_КОМПОНЕНТА>
   ```

   Здесь `<ИМЯ_ПОДА_КОМПОНЕНТА>` — имя статического пода, например `kube-apiserver-<ИМЯ_УЗЛА>`.

   Если сам API-сервер недоступен (например, если вы восстанавливаете сертификат единственного control-plane узла и именно из-за него API недоступен), перезапустите контейнер напрямую на узле:

   ```shell
   crictl stopp $(crictl pods --name=<ИМЯ_КОМПОНЕНТА> -q)
   ```

1. Убедитесь, что компонент был запущен и работает корректно:

   ```shell
   d8 k -n kube-system wait pod \
     --timeout=10m \
     --for=condition=ContainersReady \
     -l app=d8-control-plane-manager \
     --field-selector spec.nodeName=<ИМЯ_УЗЛА>
   ```

1. Выключите maintenance-режим:

   ```shell
   d8 k label cpn <ИМЯ_УЗЛА> control-plane-manager.deckhouse.io/maintenance-
   ```

{% alert level="warning" %}
Восстановление файлов из резервной копии откатывает только их состояние на диске. Если изменение, которое вы откатываете, по-прежнему требуется согласно текущей конфигурации кластера (например, заданной через ModuleConfig), модуль `control-plane-manager` обнаружит расхождение и создаст новую операцию, которая повторно применит это изменение сразу после отключения maintenance-режима. Если вы хотите сохранить восстановленное состояние, сначала измените исходную конфигурацию кластера.
{% endalert %}

## Восстановление объектов при смене IP-адреса master-узла

{% alert level="warning" %}
Этот раздел описывает ситуацию, когда меняется только IP-адрес [master-узла](../../../glossary.html#master-node), а все остальные объекты в резервной копии etcd (например, CA-сертификаты) остаются валидными. Предполагается, что восстановление выполняется в [кластере с одним master-узлом](../../../glossary.html#single-master).
{% endalert %}

Для восстановления объектов из резервной копии etcd при смене IP-адреса выполните шаги:

1. Восстановите etcd из резервной копии. Следуйте стандартной процедуре восстановления etcd с использованием файла резервной копии etcd. Убедитесь, что на этапе восстановления вы не изменяете никаких других параметров, кроме данных etcd.
1. Обновите IP-адрес в статичных конфигурационных файлах:

   - Проверьте файлы манифестов компонентов Kubernetes, расположенные в `/etc/kubernetes/manifests/`.
   - Проверьте системные настройки kubelet (файлы в `/etc/systemd/system/kubelet.service.d/` или аналогичные директории).
   - При необходимости измените IP-адрес и в других конфигурациях, если они ссылаются на старый адрес.

1. Создайте резервную копию текущих сертификатов:

   ```shell
   cp -r /etc/kubernetes/pki ./pki-backup
   ```

1. Перевыпустите сертификаты control-plane с новым IP-адресом в SANs:

   ```shell
   d8 tools pki certs renew all --san <NEW_IP>
   ```

1. Перезапустите сервисы, чтобы компоненты загрузили обновлённые сертификаты и конфигурации.
1. Дождитесь, пока kubelet обновит собственный сертификат.

Данные действия можно произвести как [автоматизировано](#автоматизированная-выгрузка-объектов-при-смене-ip-адреса) — с помощью скрипта, так и [вручную](#ручное-восстановление-объектов-при-смене-ip-адреса) — путем выполнения одиночных команд.

### Автоматизированная выгрузка объектов при смене IP-адреса

Чтобы упростить процесс восстановления кластера при смене IP-адреса master-узла, воспользуйтесь готовым скриптом, представленным ниже. Перед запуском скрипта:  

1. Укажите корректные пути и IP-адреса:
   - `ETCD_SNAPSHOT_PATH` — путь до файла резервной копии etcd.
   - `OLD_IP` — старый IP-адрес master-узла, под которым создавалась резервная копия.
   - `NEW_IP` — новый IP-адрес master-узла.

1. [Скачайте](#восстановление-кластера-с-одним-control-plane-узлом) утилиту `etcdutl`, если она не установлена.

1. После выполнения скрипта дождитесь, пока kubelet обновит свой сертификат с новым IP-адресом. Проверить это можно в директории `/var/lib/kubelet/pki/`, где должен появиться новый сертификат.

{% offtopic title="Скрипт для выгрузки объектов" %}

```shell
ETCD_SNAPSHOT_PATH="./etcd-backup.snapshot" # Путь до файла резервной копии etcd.
OLD_IP=10.242.32.34                         # IP-адрес старого master-узла.
NEW_IP=10.242.32.21                         # IP-адрес нового master-узла.
NODE_NAME=master-0                          # Должно совпадать с --name в статическом манифесте etcd.

mv /etc/kubernetes/manifests/etcd.yaml ~/etcd.yaml
mkdir ./etcd_old
mv /var/lib/etcd ./etcd_old
ETCD_PID=$(crictl inspect $(crictl ps --name etcd -q | head -1) | jq .info.pid)
ETCDUTL_PATH=/proc/${ETCD_PID}/root/usr/bin/etcdutl

$ETCDUTL_PATH snapshot restore "$ETCD_SNAPSHOT_PATH" \
  --data-dir=/var/lib/etcd \
  --name="$NODE_NAME" \
  --initial-advertise-peer-urls="https://$NEW_IP:2380" \
  --initial-cluster="$NODE_NAME=https://$NEW_IP:2380"

find /etc/kubernetes/ -type f -exec sed -i "s/$OLD_IP/$NEW_IP/g" {} ';'
find /etc/systemd/system/kubelet.service.d -type f -exec sed -i "s/$OLD_IP/$NEW_IP/g" {} ';'
find /var/lib/bashible/ -type f -exec sed -i "s/$OLD_IP/$NEW_IP/g" {} ';'
sed -i "s/$OLD_IP/$NEW_IP/g" ~/etcd.yaml

cp -r /etc/kubernetes/pki ./pki-backup

d8 tools pki certs renew all --san $NEW_IP

mv ~/etcd.yaml /etc/kubernetes/manifests/etcd.yaml

crictl ps --name 'kube-apiserver' -o json | jq -r '.containers[0].id' | xargs crictl stop
crictl ps --name 'kubernetes-api-proxy' -o json | jq -r '.containers[0].id' | xargs crictl stop
crictl ps --name 'etcd' -o json | jq -r '.containers[].id' | xargs crictl stop

systemctl daemon-reload
systemctl restart kubelet.service
```

{% endofftopic %}

### Ручное восстановление объектов при смене IP-адреса

Если вы хотите вручную внести изменения при восстановлении кластера с обновлённым IP-адресом master-узла, выполните следующие действия:

1. Восстановите etcd из резервной копии:

   - Переместите манифест etcd так, чтобы kubelet остановил соответствующий под:

     ```shell
     mv /etc/kubernetes/manifests/etcd.yaml ~/etcd.yaml
     ```

   - Создайте директорию для резервного хранения прежних данных:

     ```shell
     mkdir ./etcd_old
     mv /var/lib/etcd ./etcd_old
     ```

   - Найдите или скачайте утилиту `etcdutl`, если она не установлена, и выполните восстановление из снапшота:

     ```shell
     ETCD_SNAPSHOT_PATH="./etcd-backup.snapshot" # Путь до файла резервной копии etcd.
     NEW_IP=10.242.32.21                         # Новый IP-адрес master-узла.
     NODE_NAME=master-0                          # Должно совпадать с --name в статическом манифесте etcd.
     ETCD_PID=$(crictl inspect $(crictl ps --name etcd -q | head -1) | jq .info.pid)
     ETCDUTL_PATH=/proc/${ETCD_PID}/root/usr/bin/etcdutl

     $ETCDUTL_PATH snapshot restore "$ETCD_SNAPSHOT_PATH" \
       --data-dir=/var/lib/etcd \
       --name="$NODE_NAME" \
       --initial-advertise-peer-urls="https://$NEW_IP:2380" \
       --initial-cluster="$NODE_NAME=https://$NEW_IP:2380"
     ```

1. Обновите IP-адреса в статичных конфигурационных файлах. Если в манифестах или системных сервисах kubelet прописан старый IP-адрес, замените его на новый:

    ```shell
    OLD_IP=10.242.32.34                         # Старый IP-адрес master-узла.
    NEW_IP=10.242.32.21                         # Новый IP-адрес master-узла.

    find /etc/kubernetes/ -type f -exec sed -i "s/$OLD_IP/$NEW_IP/g" {} ';'
    find /etc/systemd/system/kubelet.service.d -type f -exec sed -i "s/$OLD_IP/$NEW_IP/g" {} ';'
    find /var/lib/bashible/ -type f -exec sed -i "s/$OLD_IP/$NEW_IP/g" {} ';'
    sed -i "s/$OLD_IP/$NEW_IP/g" ~/etcd.yaml
    ```

1. Создайте резервную копию текущих сертификатов:

   ```shell
   cp -r /etc/kubernetes/pki ./pki-backup
   ```

1. Перевыпустите сертификаты control-plane с новым IP-адресом в SANs:

   ```shell
   d8 tools pki certs renew all --san <NEW_IP>
   ```

1. Верните манифест etcd на место (чтобы kubelet снова запустил под) и перезапустите сервисы, чтобы компоненты загрузили обновлённые сертификаты и конфигурации:

    ```shell
    mv ~/etcd.yaml /etc/kubernetes/manifests/etcd.yaml

    crictl ps --name 'kube-apiserver' -o json | jq -r '.containers[0].id' | xargs crictl stop
    crictl ps --name 'kubernetes-api-proxy' -o json | jq -r '.containers[0].id' | xargs crictl stop
    crictl ps --name 'etcd' -o json | jq -r '.containers[].id' | xargs crictl stop

    systemctl daemon-reload
    systemctl restart kubelet.service
    ```

    Убедитесь, что etcd успешно запустился, проверив список подов с помощью `crictl ps | grep etcd` или просмотрев логи kubelet.

1. Дождитесь, пока kubelet обновит собственный сертификат. Kubelet автоматически генерирует и обновляет свой сертификат, в котором будет прописан новый IP-адрес:
  
   - Проверьте директорию `/var/lib/kubelet/pki/`.
   - Убедитесь, что новый сертификат присутствует и валиден.

После выполнения всех вышеперечисленных шагов кластер будет успешно восстановлен и продолжит работу с новым IP-адресом master-узла.

## Создание резервных копий с помощью Deckhouse CLI

[Deckhouse CLI](../../../glossary.html#deckhouse-cli) (`d8`) предоставляет команду `backup` для создания резервных копий различных компонентов кластера:

- `etcd` — снимок ключевого хранилища данных Deckhouse;
- `cluster-config` — архив с ключевыми конфигурационными объектами кластера;
- `loki` — выгрузка логов из встроенного API Loki.

### Резервное копирование etcd

Снимок etcd позволяет сохранить текущее состояние кластера на уровне key-value хранилища. Это полный дамп, который можно использовать для восстановления.

Для создания резервной копии выполните команду:

```shell
d8 backup etcd <путь-до-файла-резервной-копии-etcd> [флаги]
```

Флаги:

- `-p`, `--etcd-pod string` — имя пода etcd, из которого необходимо создать файл резервной копии etcd;
- `-h`, `--help` — показать справку по команде etcd;
- `--verbose` — подробный (расширенный) вывод логов.

Пример:

```shell
d8 backup etcd etcd-backup.snapshot
```

Пример вывода команды:

```console
2025/04/22 08:38:58 Trying to snapshot etcd-sandbox-master-0
2025/04/22 08:39:01 Snapshot successfully taken from etcd-sandbox-master-0
```

#### Автоматическое резервное копирование etcd

Deckhouse автоматически выполняет ежедневное резервное копирование etcd с помощью CronJob, запускаемого в поде `d8-etcd-backup` в неймспейсе `kube-system`. В рамках задания создаётся снимок базы данных, архивируется и сохраняется локально на узле в директории `/var/lib/etcd/`:

```shell
etcdctl snapshot save etcd-backup.snapshot
tar -czvf etcd-backup.tar.gz etcd-backup.snapshot
mv etcd-backup.tar.gz /var/lib/etcd/etcd-backup.tar.gz
```

Для настройки автоматического резервного копирования используется [модуль `control-plane-manager`](/modules/control-plane-manager/). Необходимые параметры задаются в его конфигурации:

| Параметр                 | Описание                                                                 |
|--------------------------|--------------------------------------------------------------------------|
| `etcd.backup.enabled`    | Включает ежедневное резервное копирование etcd.                         |
| `etcd.backup.cronSchedule` | Расписание выполнения резервного копирования в формате cron. Используется локальное время `kube-controller-manager`. |
| `etcd.backup.hostPath`   | Путь на мастер-узлах, где будут сохраняться архивы резервных копий etcd. |

Пример фрагмента конфигурации:

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: control-plane-manager
spec:
  version: 3
  enabled: true
  settings:
    etcd:
      backup:
        cronSchedule: 0 14 * * *
        enabled: true
```

Резервное копирование на разных [master-узлах](../../../glossary.html#master-node) выполняется со сдвигом в 15 минут, поэтому архивы на разных узлах могут содержать снимки, сделанные в разное время. Если задание на каком-то узле завершилось с ошибкой, его архив может оказаться ещё старше. Для восстановления используйте снимок с наибольшей ревизией. Чтобы узнать ревизию, распакуйте архив и выполните:

```shell
tar -xzf etcd-backup.tar.gz
etcdutl snapshot status etcd-backup.snapshot -w table
```

### Резервное копирование конфигурации кластера

Команда `d8 backup cluster-config` создаёт архив с набором ключевых ресурсов, относящихся к конфигурации кластера. Это не полная резервная копия всех объектов, а определённый whitelist.

Для создания резервной копии выполните команду:

```shell
d8 backup cluster-config <путь-до-резервной-копии>
```

Пример:

```shell
d8 backup cluster-config /backup/cluster-config-2025-04-21.tar
```

В архив включаются только те объекты, которые соответствуют следующим критериям:

- Объекты CustomResource, чьи CRD помечены аннотацией:

  ```console
  backup.deckhouse.io/cluster-config=true
  ```

- StorageClass'ы, имеющие лейбл:

  ```console
  heritage=deckhouse
  ```

- Секреты и ConfigMap'ы, из неймспейсов, начинающихся на `d8-` или `kube-`, если они явно перечислены в файле whitelist.

- Роли и биндинги уровня кластера (ClusterRole и ClusterRoleBinding), если они не помечены лейблом:

  ```console
  heritage=deckhouse
  ```

> Резервная копия включает только объекты CR, но не сами определения CRD. Для полного восстановления кластера CRD должны быть заранее установлены (например, из манифестов модулей Deckhouse).

Пример содержимого whitelist:

| Неймспейс   | Объект     | Название                                           |
|---------------------|------------|----------------------------------------------------|
| `d8-system`         | Secret     | `d8-cluster-terraform-state`                      |
|                     |            | <span title="Строка интерпретируется как регулярное выражение и охватывает все секреты с именем, начинающимся на d8-node-terraform-state-."><code style="color:#d63384">$regexp:^d8-node-terraform-state-(.*)$</code></span> |
|                     |            | `deckhouse-registry`                              |
|                     | ConfigMap  | `d8-deckhouse-version-info`                       |
| `kube-system`       | ConfigMap  | `d8-cluster-is-bootstraped`                       |
|                     |            | `d8-cluster-uuid`                                 |
|                     |            | `extension-apiserver-authentication`              |
|                     | Secret     | `d8-cloud-provider-discovery-data`                |
|                     |            | `d8-cluster-configuration`                        |
|                     |            | `d8-cni-configuration`                            |
|                     |            | `d8-control-plane-manager-config`                 |
|                     |            | `d8-node-manager-cloud-provider`                  |
|                     |            | `d8-pki`                                          |
|                     |            | `d8-provider-cluster-configuration`               |
|                     |            | `d8-static-cluster-configuration`                 |
|                     |            | `d8-secret-encryption-key`                        |
| `d8-cert-manager`   | Secret     | `cert-manager-letsencrypt-private-key`            |
|                     |            | `selfsigned-ca-key-pair`                          |

### Выгрузка логов из Loki

Команда `d8 backup loki` предназначена для выгрузки логов из встроенного Loki. Это не полноценная резервная копия, а лишь диагностическая выгрузка: полученные данные нельзя восстановить обратно в Loki.

Для успешной выгрузки `d8` обращается к Loki API от имени ServiceAccount `loki` в неймспейсе `d8-monitoring`, используя секрет с токеном.

ServiceAccount `loki` создаётся автоматически с версии Deckhouse v1.69.0. Однако для работы команды `d8 backup loki` необходимо вручную создать секрет и назначить Role и RoleBinding, если они ещё не заданы.

Примените манифесты перед запуском `d8 backup loki`, чтобы команда корректно получала токен и могла обращаться к Loki API.

Пример манифестов:

```yaml
---
apiVersion: v1
kind: Secret
metadata:
  name: loki-api-token
  namespace: d8-monitoring
  annotations:
    kubernetes.io/service-account.name: loki
type: kubernetes.io/service-account-token
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: access-to-loki-from-d8
  namespace: d8-monitoring
rules:
  - apiGroups: ["apps"]
    resources:
      - "statefulsets/http"
    resourceNames: ["loki"]
    verbs: ["create", "get"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: access-to-loki-from-d8
  namespace: d8-monitoring
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: access-to-loki-from-d8
subjects:
  - kind: ServiceAccount
    name: loki
    namespace: d8-monitoring
```

Для создания резервной копии выполните команду:

```shell
d8 backup loki [флаги]
```

Пример:

```shell
d8 backup loki --days 1 > ./loki.log
```

Флаги:

- `--start`, `--end` — временные лейблы в формате "YYYY-MM-DD HH:MM:SS";
- `--days` — ширина временного окна выгрузки (по умолчанию 5 дней);
- `--limit` — максимум строк в одном запросе (по умолчанию 5000).

Список доступных флагов можно получить через следующую команду:

```shell
d8 backup loki --help
```
