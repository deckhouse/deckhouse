---
title: "Переключение между редакциями Deckhouse Platform"
permalink: ru/admin/configuration/update/switching-editions.html
description: "Переключение между редакциями Deckhouse Platform."
lang: ru
---

{% capture wait_queue %}

```bash
d8 system queue list
```

{% offtopic title="Пример вывода (очереди пусты)..." %}

```console
Summary:
- 'main' queue: empty.
- 88 other queues (0 active, 88 empty): 0 tasks.
- no tasks to handle.
```

{% endofftopic %}
{% endcapture %}

{% capture take_care_of_the_internal_modules %}
1. Определите список внутренних модулей, которые используются в кластере и не поддерживаются в Deckhouse Platform новой [редакции](../../../glossary.html#edition). Для этого выполните следующие шаги:

   <!REMOVE_FOR_CE>

   1. Подготовьте переменную окружения, указав [лицензионный ключ](../../../glossary.html#license-key) для редакции, на которую вы планируете переключиться:

      ```shell
      LICENSE_TOKEN=<ЛИЦЕНЗИОННЫЙ_КЛЮЧ>
      ```

   <!/REMOVE_FOR_CE>

   1. Получите список внутренних модулей, которые не поддерживаются в Deckhouse Platform $NEW_EDITION:

      ```shell
      (set -e
      trap 'echo "Ошибка выполнения"' ERR

      echo
      echo "Запуск пода deckhouse новой редакции с командой 'sleep -- infinity'"

      DECKHOUSE_VERSION=$(d8 k -n d8-system get deploy deckhouse -ojson | jq -r '.spec.template.spec.containers[] | select(.name == "deckhouse") | .image' | awk -F: '{print $NF}')
      <!REMOVE_FOR_CE>
      d8 k create secret docker-registry $NEW_EDITION-image-pull-secret --docker-server=registry.deckhouse.ru --docker-username=license-token --docker-password=${LICENSE_TOKEN}
      <!/REMOVE_FOR_CE>
      d8 k run $NEW_EDITION-image --image=registry.deckhouse.ru/deckhouse/$NEW_EDITION/install:$DECKHOUSE_VERSION \
      <!REMOVE_FOR_CE>
      --overrides="{\"spec\": {\"imagePullSecrets\":[{\"name\": \"$NEW_EDITION-image-pull-secret\"}]}}" \
      <!/REMOVE_FOR_CE>
      --command sleep -- infinity
      d8 k wait --for=condition=ready pod/$NEW_EDITION-image --timeout=300s

      echo
      echo "Получение информации по внутренним модулям из текущей и новой редакции"
      echo "Сравнение внутренних модулей текущей и новой редакции"
      NEW_MODULES=$(d8 k exec $NEW_EDITION-image -- ls -l deckhouse/modules/ |   grep -oE "\d.*-\w*" | awk {'print $9'} | cut -c5-)
      USED_MODULES=$(d8 k get modules -o custom-columns=NAME:.metadata.name,SOURCE:.properties.source,STATE:.properties.state,ENABLED:.status.phase | grep Embedded | grep -E 'Enabled|Ready' | awk {'print $1'})
      MODULES_TO_DISABLE=$(echo "$USED_MODULES" | tr ' ' '\n' | grep -Fxv -f <(echo "$NEW_MODULES" | tr ' ' '\n') 2>&1) || { status=$?; [ $status -eq 1 ] && MODULES_TO_DISABLE="" || exit $status; }

      echo
      echo "Модули, которые не поддерживаются в желаемой редакции (код редакции - $NEW_EDITION, версия - $DECKHOUSE_VERSION):"
      echo MODULES_TO_DISABLE=\"$MODULES_TO_DISABLE\"
      )

      echo
      echo "Удаление пода deckhouse новой редакции"
      d8 k delete pod/$NEW_EDITION-image secret/$NEW_EDITION-image-pull-secret --wait=true --ignore-not-found=true
      ```

   1. Отключите модули из полученного списка, если это допустимо (функциональность модулей не используется, или вы готовы от нее отказаться). Иначе, **прервите процесс переключения.**

      Отключить модули из полученного списка можно в [веб-интерфейсе Deckhouse](../../../glossary.html#web-ui) в разделе «Система» → «Управление системой» → «Deckhouse» → «Модули», либо выполнив следующую команду:

      ```shell
      echo $MODULES_TO_DISABLE | tr ' ' '\n' | awk {'print "d8 platform module disable",$1'} | bash
      ```

{% endcapture %}

{% capture take_care_of_the_external_modules %}
1. Определите список внешних модулей, запущенных из `moduleSource/deckhouse`, которые не поддерживаются в Deckhouse Platform новой редакции. Для этого выполните следующие шаги:

   <!REMOVE_FOR_CE>

   1. Подготовьте переменную окружения, указав лицензионный ключ для редакции, на которую вы планируете переключиться:

      ```shell
      LICENSE_TOKEN=<ЛИЦЕНЗИОННЫЙ_КЛЮЧ>
      ```

   <!/REMOVE_FOR_CE>

   1. Получите список внешних модулей запущенных из `moduleSource/deckhouse` с результатом проверки их наличия в Deckhouse Platform новой редакции:

      ```shell
      (set -e
      trap 'echo "Ошибка выполнения"' ERR
      d8-crane() {
         if command -v d8 &>/dev/null && d8 cr &>/dev/null 2>&1; then
            d8 cr "$@"
         else
            crane "$@"
         fi
      }

      <!REMOVE_FOR_CE>
      d8-crane-login() {
         if command -v d8 &>/dev/null && d8 cr &>/dev/null 2>&1; then
            d8 cr login "$1" -u "license-token" -p "$2"
         else
            crane auth login "$1" -u "license-token" -p "$2"
         fi
      }
      <!/REMOVE_FOR_CE>

      check_external_modules() {
         local repo="$1"

         local modules=$(d8 k get modulerelease -o json | jq -r '.items[] | select(.metadata.ownerReferences[] | select(.kind=="ModuleSource" and .name=="deckhouse")) | "\(.spec.moduleName) \(.spec.version)"')
         [[ -z "$modules" ]] && return 0
         local registry_modules=$(d8-crane ls "$repo" 2>/dev/null)

         echo "Модуль | Наличие модуля"
         echo "-------|---------------"

         echo "$modules" | while read module version; do
            grep -qx "$module" <<< "$registry_modules" && list="✅" || list="❌"
            echo "$module | $list"
         done
      }

      d8-crane --help > /dev/null 2>&1 || { echo "ERROR: crane not found"; exit 1; }
      <!REMOVE_FOR_CE>
      d8-crane-login "registry.deckhouse.ru" "$LICENSE_TOKEN"
      <!/REMOVE_FOR_CE>
      check_external_modules "registry.deckhouse.ru/deckhouse/$NEW_EDITION/modules"
      )
      ```

   1. Отключите модули которые не были найдены в новой редакции, если это допустимо. Иначе, **прервите процесс переключения.**

{% endcapture %}

{% capture take_care_deckhuse_imagepullbackoff %}
1. Убедитесь, что поды `deckhouse` запустились после смены хранилища образов:

   1. Для этого, воспользуйтесь командой:

      ```bash
      d8 k -n d8-system get pods -l "app=deckhouse"
      ```

   1. Если под находится в ImagePullBackoff с ошибкой скачивания сайдкар-контейнеров, укажите актуальные образы:

      Получить актуальные дайджесты образов сайдкаров:

      ```bash
      DECKHOUSE_IMAGE=$(d8 k -n d8-system get deploy deckhouse -ojson | jq -r '.spec.template.spec.containers[] | select(.name == "deckhouse") | .image')
      DECKHOUSE_VERSION="${DECKHOUSE_IMAGE%:*}"
      DKP_TAG="${DECKHOUSE_IMAGE##*:}"

      d8 k run dkp-image --image="$DECKHOUSE_VERSION/install:$DKP_TAG" --command sleep -- infinity
      d8 k wait --for=condition=ready pod/dkp-image --timeout=300s

      DECKHOUSE_KUBE_RBAC_PROXY=$(d8 k exec dkp-image -- cat /deckhouse/candi/images_digests.json | jq -r ".common.kubeRbacProxy")
      DECKHOUSE_INIT=$(d8 k exec dkp-image -- cat /deckhouse/candi/images_digests.json | jq -r ".deckhouse.init")

      d8 k delete pod dkp-image
      ```

      Применение образов:

      ```bash
      d8 k --as=system:sudouser -n d8-system set image deployment/deckhouse \
      kube-rbac-proxy="$DECKHOUSE_VERSION@$DECKHOUSE_KUBE_RBAC_PROXY" \
      init-downloaded-modules="$DECKHOUSE_VERSION@$DECKHOUSE_INIT"
      ```

   1. Убедитесь, в отсутствии ошибки скачивания образа:

      ```bash
      d8 k -n d8-system get pods -l "app=deckhouse"
      ```

{% endcapture %}

{% capture take_care_of_the_queue %}
1. Убедитесь в выполнении всех задач в очередях Deckhouse Platform, прежде чем продолжить процесс переключения:

   {{ wait_queue | regex_replace: "^", "   " }}
{% endcapture %}

{% capture bashible_sync_wait %}
Дождитесь синхронизации сервиса [bashible](../../../glossary.html#bashible) (значение в колонке `UPTODATE` у NodeGroup должно совпадать с `NODES`):

```shell
d8 k get ng -o custom-columns=NAME:.metadata.name,NODES:.status.nodes,READY:.status.ready,UPTODATE:.status.upToDate
```

В логе bashible должно быть `Configuration is in sync, nothing to do`:

```shell
journalctl -u bashible -n 5
```

{% endcapture %}

{% capture check_old_pods %}

```shell
d8 k get pods -A -o json | jq -r '.items[] | select(.spec.containers[] | select(.image | contains("deckhouse.ru/deckhouse/<КОД_ПРЕДЫДУЩЕЙ_РЕДАКЦИИ>"))) | .metadata.namespace + "\t" + .metadata.name' | sort | uniq
```

{% endcapture %}

{% capture cse_containerd_migration %}
Каждый узел один раз перезагрузится с очисткой кеша образов containerd. После перезагрузки узел заново скачает все образы из хранилища образов контейнеров.

Подтверждайте узлы по одному, дожидаясь возвращения каждого в состояние `Ready`.

В ручном режиме подтверждения простоя Deckhouse Platform не вытесняет поды с узла — аннотация подтверждения сразу разрешает очистку состояния containerd. Вытесните нагрузку самостоятельно:

```shell
d8 k drain <ИМЯ_УЗЛА> --ignore-daemonsets --delete-emptydir-data
```

Не подтверждайте узел, пока манифесты control plane на [master-узлах](../../../glossary.html#master-node) не начнут ссылаться на образы Deckhouse Platform CSE: команда `grep image: /etc/kubernetes/manifests/*` не должна возвращать строк с `deckhouse/ee`. Если такие строки ещё есть, дождитесь, пока control-plane-manager перепишет манифесты. До подтверждения узел работает штатно, но не переходит в состояние `UPTODATE`.

Подтвердите обновление узла:

```shell
d8 k annotate node <ИМЯ_УЗЛА> update.node.deckhouse.io/disruption-approved=
```

После возвращения узла в состояние `Ready` верните его в планирование:

```shell
d8 k uncordon <ИМЯ_УЗЛА>
```

{% endcapture %}

{% capture cse_1_73_containerd_integrity_ngc %}
{% raw %}

```shell
d8 k apply -f - <<'EOF'
apiVersion: deckhouse.io/v1alpha1
kind: NodeGroupConfiguration
metadata:
  name: zz-cse-containerd-integrity-migration.sh
spec:
  nodeGroups: ['*']
  bundles: ['*']
  weight: 32
  content: |
    {{- if eq .cri "ContainerdV2" }}
    command -v containerd &>/dev/null || exit 0
    marker="/var/lib/containerd/.cntrd-integrity-migrated"
    [ -f "$marker" ] && exit 0

    help_rc=0
    help_output="$(containerd --help)" || help_rc=$?
    if [ "$help_rc" -ne 0 ] || [ -z "$help_output" ]; then
      bb-log-error "'containerd --help' produced no usable output (exit code $help_rc), refusing to continue"
      exit 1
    fi
    [[ "$help_output" == *'--integrity-check-interval'* ]] || exit 0

    snapshots="/var/lib/containerd/io.containerd.snapshotter.v1.erofs/snapshots"
    stale=""
    for layer in "$snapshots"/*/layer.erofs; do
      [ -e "$layer" ] || continue
      [ -e "${layer}.verity" ] || { stale=yes; break; }
    done
    if [ -z "$stale" ]; then
      [ -d /var/lib/containerd ] && touch "$marker"
      exit 0
    fi

    bb-log-info "Stale erofs layers without verity found, containerd state wipe is required"
    bb-deckhouse-get-disruptive-update-approval

    bb-package-install "pause:{{ $.images.registrypackages.pause }}"
    bb-package-install "kubernetes-api-proxy:{{ $.images.registrypackages.kubernetesApiProxy }}"

    systemctl stop kubelet.service
    crictl ps -q | xargs -r crictl stop -t 0 && crictl ps -a -q | xargs -r crictl rm -f
    systemctl stop containerd-deckhouse.service
    for i in $(mount | grep -E '/var/lib/containerd/[^[:space:]]+' | cut -d " " -f3); do umount $i; done
    if [ -d /var/lib/containerd/io.containerd.snapshotter.v1.erofs ]; then
      chattr -i /var/lib/containerd/io.containerd.snapshotter.v1.erofs/snapshots/*/layer.erofs
    fi
    rm -rf /var/lib/containerd/*

    bb-flag-set need-local-images-import
    bb-flag-set kubelet-need-restart
    bb-flag-set reboot
    touch "$marker"

    if systemctl start containerd-deckhouse.service; then
      bb-flag-unset containerd-need-restart
      systemctl start kubelet.service
    fi
    {{- end }}
EOF
```

{% endraw %}
{% endcapture %}

{% capture change_registry_mc_registry_managed %}

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: registry
spec:
  version: 1
  enabled: true
  settings:
    mode: Managed
    primary:
      upstream:
        host: <REGISTRY_HOST>
        path: /deckhouse/<КОД_РЕДАКЦИИ>
        scheme: HTTPS
<!REMOVE_FOR_CE>
        auth:
          license: <ЛИЦЕНЗИОННЫЙ_КЛЮЧ>
<!/REMOVE_FOR_CE>
```

{% endcapture %}

{% capture change_registry_mc_deckhouse_unmanaged %}

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: deckhouse
spec:
  version: 1
  enabled: true
  settings:
    registry:
      mode: Unmanaged
      unmanaged:
<!REMOVE_FOR_CE>
        license: <ЛИЦЕНЗИОННЫЙ_КЛЮЧ>
<!/REMOVE_FOR_CE>
        checkMode: <РЕЖИМ_ПРОВЕРКИ>
        imagesRepo: <REGISTRY_HOST>/deckhouse/<КОД_РЕДАКЦИИ>
        scheme: HTTPS
```

{% endcapture %}

{% capture registry_status_cmd %}

```shell
d8 k -n d8-system -o yaml get secret registry-state | yq -C -P '.data | del .state | map_values(@base64d) | .conditions = (.conditions | from_yaml) | {"conditions": [.conditions[] | select(.type == "Ready" or .type == "RegistryContainsRequiredImages")]}'
```

{% endcapture %}

{% capture registry_status_example %}

```yaml
conditions:
  - lastTransitionTime: "2026-05-05T13:53:23Z"
    message: |-
      Mode: Default
      <REGISTRY_HOST>: all 182 items are checked
    reason: Ready
    status: "True"
    type: RegistryContainsRequiredImages
  - lastTransitionTime: "2026-05-05T13:54:49Z"
    message: ""
    reason: ""
    status: "True"
    type: Ready
```

{% endcapture %}

{% capture registry_status_example_relax %}

```yaml
conditions:
  - lastTransitionTime: "2026-05-05T13:53:23Z"
    message: |-
      Mode: Default
      <REGISTRY_HOST>: all 1 items are checked
    reason: Ready
    status: "True"
    type: RegistryContainsRequiredImages
  - lastTransitionTime: "2026-05-05T13:54:49Z"
    message: ""
    reason: ""
    status: "True"
    type: Ready
```

{% endcapture %}

{% capture alert_additional_registry %}
{% alert level="info" %}
Если необходимо добавить конфигурации для дополнительного registry в containerd, воспользуйтесь инструкцией из раздела [«Как добавить конфигурацию для дополнительного registry в containerd»](/modules/node-manager/faq.html#как-добавить-конфигурацию-для-дополнительного-registry).
{% endalert %}
{% endcapture %}

{% capture change_registry_helper_ce %}

```shell
DECKHOUSE_VERSION=$(d8 k -n d8-system get deploy deckhouse -ojson | jq -r '.spec.template.spec.containers[] | select(.name == "deckhouse") | .image' | awk -F: '{print $NF}')

d8 k -n d8-system exec -ti svc/deckhouse-leader -c deckhouse -- deckhouse-controller helper change-registry \
--new-deckhouse-tag=$DECKHOUSE_VERSION \
registry.deckhouse.ru/deckhouse/ce
```

{% endcapture %}

{% capture change_registry_helper %}

```shell
DECKHOUSE_VERSION=$(d8 k -n d8-system get deploy deckhouse -ojson | jq -r '.spec.template.spec.containers[] | select(.name == "deckhouse") | .image' | awk -F: '{print $NF}')

AUTH_STRING="$(echo -n license-token:${LICENSE_TOKEN} | base64 )"
DOCKER_CONFIG_JSON=$(echo -n "{\"auths\": {\"registry.deckhouse.ru\": {\"username\": \"license-token\", \"password\": \"${LICENSE_TOKEN}\", \"auth\": \"${AUTH_STRING}\"}}}" | base64 -w 0)

d8 k --as system:sudouser -n d8-cloud-instance-manager patch secret deckhouse-registry \
--type merge \
--patch="{\"data\":{\".dockerconfigjson\":\"$DOCKER_CONFIG_JSON\"}}"

d8 k -n d8-system exec -ti svc/deckhouse-leader -c deckhouse -- deckhouse-controller helper change-registry \
--user=license-token \
--password=$LICENSE_TOKEN \
--new-deckhouse-tag=$DECKHOUSE_VERSION \
registry.deckhouse.ru/deckhouse/$NEW_EDITION
```

{% endcapture %}

{% capture change_registry_helper_cse %}

```shell
AUTH_STRING="$(echo -n license-token:${LICENSE_TOKEN} | base64 )"
d8 k -n d8-system create secret generic deckhouse-registry \
   --from-literal=".dockerconfigjson"="{\"auths\": { \"registry-cse.deckhouse.ru\": { \"username\": \"license-token\", \"password\": \"$LICENSE_TOKEN\", \"auth\": \"$AUTH_STRING\" }}}" \
   --from-literal="address"=registry-cse.deckhouse.ru \
   --from-literal="path"=/deckhouse/cse \
   --from-literal="scheme"=https \
   --type=kubernetes.io/dockerconfigjson \
   --dry-run=client -o yaml | d8 k -n d8-system exec -i svc/deckhouse-leader -c deckhouse -- kubectl replace -f -
```

{% endcapture %}

{% capture ngc_auth_registry %}
{{ alert_additional_registry }}

Для ContainerdV1:

```shell
AUTH_STRING="$(echo -n license-token:${LICENSE_TOKEN} | base64 )"
d8 k --as=system:sudouser apply -f - <<EOF
apiVersion: deckhouse.io/v1alpha1
kind: NodeGroupConfiguration
metadata:
  name: containerdv1-$NEW_EDITION-config.sh
spec:
  nodeGroups:
  - '*'
  bundles:
  - '*'
  weight: 1
  content: |
    mkdir -p /etc/containerd/conf.d
    bb-sync-file /etc/containerd/conf.d/$NEW_EDITION-registry.toml - << "EOF"
    [plugins]
      [plugins."io.containerd.grpc.v1.cri"]
        [plugins."io.containerd.grpc.v1.cri".registry.configs]
          [plugins."io.containerd.grpc.v1.cri".registry.mirrors]
            [plugins."io.containerd.grpc.v1.cri".registry.mirrors."registry.deckhouse.ru"]
              endpoint = ["https://registry.deckhouse.ru"]
          [plugins."io.containerd.grpc.v1.cri".registry.configs."registry.deckhouse.ru".auth]
            auth = "$AUTH_STRING"
    EOF
EOF
```

Для ContainerdV2:

```shell
d8 k --as=system:sudouser apply -f - <<EOF
apiVersion: deckhouse.io/v1alpha1
kind: NodeGroupConfiguration
metadata:
  name: containerdv2-$NEW_EDITION-config.sh
spec:
  nodeGroups:
  - '*'
  bundles:
  - '*'
  weight: 31
  content: |
    mkdir -p /etc/containerd/registry.d/registry.deckhouse.ru
    bb-sync-file "/etc/containerd/registry.d/registry.deckhouse.ru/hosts.toml" - << "EOF"
    [host]

      [host."https://registry.deckhouse.ru"]
         capabilities = ["pull", "resolve"]
         [host."https://registry.deckhouse.ru".auth]
            username = "license-token"
            password = "${LICENSE_TOKEN}"
    EOF
EOF
```

{% endcapture %}

{% capture ngc_cleanup_registry %}

Для ContainerdV1

```shell
d8 k --as=system:sudouser delete ngc containerdv1-$NEW_EDITION-config.sh
d8 k --as=system:sudouser apply -f - <<EOF
apiVersion: deckhouse.io/v1alpha1
kind: NodeGroupConfiguration
metadata:
  name: del-temp-config.sh
spec:
  nodeGroups:
  - '*'
  bundles:
  - '*'
  weight: 1
  content: |
    if [ -f /etc/containerd/conf.d/$NEW_EDITION-registry.toml ]; then
      rm -f /etc/containerd/conf.d/$NEW_EDITION-registry.toml
    fi
EOF
```

```shell
d8 k --as=system:sudouser delete ngc del-temp-config.sh
```

Для ContainerdV2

```shell
d8 k --as=system:sudouser delete ngc containerdv2-$NEW_EDITION-config.sh
```

{% endcapture %}

{% capture enable_chrony_cse %}

```shell
d8 system module enable chrony
```

{% endcapture %}

{% capture enable_release_channel_cse %}

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: deckhouse
spec:
  version: 1
  enabled: true
  settings:
    releaseChannel: LTS
    ...
```

{% endcapture %}

{% capture disable_release_channel_cse %}

```yaml
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: deckhouse
spec:
  version: 1
  enabled: true
  settings:
    #  releaseChannel
    ...
```

{% endcapture %}

{% capture cse_images %}

```shell
d8 k run cse-image --image=registry-cse.deckhouse.ru/deckhouse/cse/install:$DECKHOUSE_VERSION --command sleep -- infinity
d8 k wait --for=condition=ready pod/cse-image --timeout=300s
CSE_SANDBOX_IMAGE=$(d8 k exec cse-image -- cat deckhouse/candi/images_digests.json | grep pause | grep -oE 'sha256:\w*')
CSE_K8S_API_PROXY=$(d8 k exec cse-image -- cat deckhouse/candi/images_digests.json | grep kubernetesApiProxy | grep -oE 'sha256:\w*')
CSE_DECKHOUSE_KUBE_RBAC_PROXY=$(d8 k exec cse-image -- cat deckhouse/candi/images_digests.json | jq -r ".common.kubeRbacProxy")
<!REMOVE_FOR_CSE_1_58>
CSE_DECKHOUSE_INIT_CONTAINER=$(d8 k exec cse-image -- cat deckhouse/candi/images_digests.json | jq -r ".common.init")
<!/REMOVE_FOR_CSE_1_58>

d8 k delete pod cse-image
```

{% endcapture %}

{% capture cse_set_deckhouse_images %}

```shell
d8 k --as=system:sudouser -n d8-system set image deployment/deckhouse \
<!REMOVE_FOR_CSE_1_58>
init-downloaded-modules=registry-cse.deckhouse.ru/deckhouse/cse@$CSE_DECKHOUSE_INIT_CONTAINER \
<!/REMOVE_FOR_CSE_1_58>
kube-rbac-proxy=registry-cse.deckhouse.ru/deckhouse/cse@$CSE_DECKHOUSE_KUBE_RBAC_PROXY \
deckhouse=registry-cse.deckhouse.ru/deckhouse/cse:$DECKHOUSE_VERSION
```

{% endcapture %}

Эта инструкция описывает шаги, необходимые для смены редакции Deckhouse Platform в работающем кластере. Выполняйте их последовательно по разделам.

В зависимости от способа работы с хранилищем образов процесс переключения отличается. Выбираете подходящий для вашего кластера способ и следуйте инструкциям.

При переключении на Deckhouse Platform BE/SE/SE+/EE/CSE необходим действующий лицензионный ключ. При переключении на Deckhouse Platform CE он не требуется.

{% alert level="warning" %}
Инструкция не подходит для переключения **с** Deckhouse Platform CSE на другие редакции, но подходит для переключения **на** Deckhouse Platform CSE с Deckhouse Platform EE.

Инструкция подразумевает использование публичного хранилища образов контейнеров (`registry-cse.deckhouse.ru` для Deckhouse Platform CSE, и `registry.deckhouse.ru` в остальных случаях). При использовании другого адреса хранилища образов измените команды или воспользуйтесь [инструкцией по переключению Deckhouse на использование стороннего хранилища образов контейнеров](../registry/third-party.html).

Выполняйте все команды на master-узле существующего кластера под пользователем `root`.
{% endalert %}

## Подготовка к переключению

Перед переключением между редакциями выполните следующие действия:

1. Убедитесь, что [очереди Deckhouse Platform пусты](#проверка-очереди).
1. Определите [текущую редакцию и версию Deckhouse Platform](#определение-текущей-редакции-и-версии).
1. Убедитесь в возможности переключения [с текущей редакции на желаемую](#определение-возможности-переключения-на-желаемую-редакцию).

### Проверка очереди

Убедитесь, что очереди Deckhouse Platform пусты, и в них нет выполняющихся задач, которые могут помешать переключению:

{{ wait_queue }}

### Определение текущей редакции и версии

Чтобы быть уверенным в корректности дальнейших действий, определите текущую [редакцию](../../../glossary.html#edition) Deckhouse Platform, используемую в кластере. Это поможет избежать ошибок при переключении и убедиться в поддержке необходимых модулей и функциональных возможностей в новой редакции.

Узнать используемые в кластере редакцию и версию Deckhouse Platform можно на главной странице [веб-интерфейса Deckhouse](../../../glossary.html#web-ui), либо с помощью CLI-команд:

- получение текущей редакции Deckhouse Platform:

  ```bash
  d8 k -n d8-system exec -it svc/deckhouse-leader -c deckhouse -- deckhouse-controller global values -o yaml | yq '.deckhouseEdition'
  ```

- получение текущей версии Deckhouse Platform:

  ```bash
  d8 k -n d8-system get deploy deckhouse -ojson | jq -r '.spec.template.spec.containers[] | select(.name == "deckhouse") | .image' | awk -F: '{print $NF}'
  ```

### Определение возможности переключения на желаемую редакцию

Редакции Deckhouse Platform различаются [набором модулей](../../../glossary.html#module-bundle), поддерживаемых версий Kubernetes и функциональными возможностями. Важно понимать, какие изменения в функциональности произойдут при переключении, какие возможности станут недоступными. Это поможет вам подготовиться к процессу переключения.

Сравнение редакций Deckhouse Platform по составу модулей представлено странице [«Сравнение редакций»](../../../reference/revision-comparison.html).

Что необходимо учесть перед переключением:

{% tabs step1 %}
{% tab "На Deckhouse Platform CE" %}

{{
   take_care_of_the_internal_modules
   | regex_replace: "(?m)^[ \t]*<!REMOVE_FOR_CE>.+?<!/REMOVE_FOR_CE>\n?", ""
   | regex_replace: "\$NEW_EDITION", "ce"
}}

{{
   take_care_of_the_external_modules
   | regex_replace: "(?m)^[ \t]*<!REMOVE_FOR_CE>.+?<!/REMOVE_FOR_CE>\n?", ""
   | regex_replace: "\$NEW_EDITION", "ce"
}}

{{ take_care_of_the_queue }}
{% endtab %}

{% tab "На Deckhouse Platform BE" %}
{{
   take_care_of_the_internal_modules
   | regex_replace: "(?m)^[ \t]*<!/?REMOVE_FOR_CE>\n?", ""
   | regex_replace: "\$NEW_EDITION", "be"
}}

{{
   take_care_of_the_external_modules
   | regex_replace: "(?m)^[ \t]*<!/?REMOVE_FOR_CE>\n?", ""
   | regex_replace: "\$NEW_EDITION", "be"
}}

{{ take_care_of_the_queue }}
{% endtab %}

{% tab "На Deckhouse Platform SE" %}
{{
   take_care_of_the_internal_modules
   | regex_replace: "(?m)^[ \t]*<!/?REMOVE_FOR_CE>\n?", ""
   | regex_replace: "\$NEW_EDITION", "se"
}}

{{
   take_care_of_the_external_modules
   | regex_replace: "(?m)^[ \t]*<!/?REMOVE_FOR_CE>\n?", ""
   | regex_replace: "\$NEW_EDITION", "se"
}}

{{ take_care_of_the_queue }}
{% endtab %}

{% tab "На Deckhouse Platform SE+" %}
{{
   take_care_of_the_internal_modules
   | regex_replace: "(?m)^[ \t]*<!/?REMOVE_FOR_CE>\n?", ""
   | regex_replace: "\$NEW_EDITION", "se-plus"
}}

{{
   take_care_of_the_external_modules
   | regex_replace: "(?m)^[ \t]*<!/?REMOVE_FOR_CE>\n?", ""
   | regex_replace: "\$NEW_EDITION", "se-plus"
}}

{{ take_care_of_the_queue }}
{% endtab %}

{% tab "На Deckhouse Platform EE" %}
{{
   take_care_of_the_internal_modules
   | regex_replace: "(?m)^[ \t]*<!/?REMOVE_FOR_CE>\n?", ""
   | regex_replace: "\$NEW_EDITION", "ee"
}}

{{
   take_care_of_the_external_modules
   | regex_replace: "(?m)^[ \t]*<!/?REMOVE_FOR_CE>\n?", ""
   | regex_replace: "\$NEW_EDITION", "ee"
}}

{{ take_care_of_the_queue }}
{% endtab %}

{% tab "На Deckhouse Platform CSE" %}
1. При переключении на Deckhouse Platform CSE возможна временная недоступность компонентов кластера.
1. Каждый узел кластера будет поочерёдно перезагружен с очисткой кеша образов containerd. Чтобы управлять моментом перезагрузки, заранее переведите все NodeGroup, включая `master`, в ручной режим подтверждения простоя:

   1. Сохраните текущий режим подтверждения простоя всех NodeGroup, чтобы вернуть исходные значения после переключения:

      ```shell
      d8 k get ng -o custom-columns=NAME:.metadata.name,MODE:.spec.disruptions.approvalMode
      ```

      Значение `<none>` означает, что режим не задан явно и используется значение по умолчанию (`Automatic`).

   1. Переведите все NodeGroup в ручной режим:

      ```shell
      d8 k patch ng <ИМЯ_NODEGROUP> --type=merge -p '{"spec":{"disruptions":{"approvalMode":"Manual"}}}'
      ```

   После завершения переключения верните исходные значения: группам, где режим был задан явно, установите прежнее значение; группам со значением `<none>` удалите параметр:

   ```shell
   d8 k patch ng <ИМЯ_NODEGROUP> --type=json -p='[{"op":"remove","path":"/spec/disruptions/approvalMode"}]'
   ```

1. Переключение на Deckhouse Platform CSE возможно только с Deckhouse Platform EE (Enterprise Edition). Переключение поддерживается только **между одинаковыми [минорными версиями](../../../glossary.html#minor-version)** Deckhouse Platform. Например, с Deckhouse Platform EE 1.67.x на Deckhouse Platform CSE 1.67.x.

   При необходимости, выполните обновление Deckhouse Platform EE до соответствующей минорной версии и последней [патч-версии](../../../glossary.html#patch-version).

   Актуальные патч-версии Deckhouse Platform CSE: `v1.58.2`, `v1.64.1`, `v1.67.4`, `v1.73.0`. Также, информацию о доступных версиях Deckhouse Platform CSE можно получить в разделе [Обновления Deckhouse Platform Certified Security Edition](https://deckhouse.ru/products/kubernetes-platform/certified-security-edition/updates/) на официальном сайте.

1. Убедитесь, что версия Kubernetes, используемая в кластере, поддерживается в желаемой версии Deckhouse Platform CSE:
   - Deckhouse Platform CSE 1.58 и 1.64 поддерживает Kubernetes версии 1.27;
   - Deckhouse Platform CSE 1.67 поддерживает Kubernetes версий 1.27 и 1.29.

   При необходимости, обновите версию Kubernetes в кластере до поддерживаемой:
   - Выполните команду:

     ```shell
     d8 platform edit cluster-configuration
     ```

   - Измените параметр `kubernetesVersion` на необходимое значение, например, `"1.29"` (в кавычках) для Kubernetes 1.29.
   - Сохраните изменения. Узлы кластера начнут последовательно обновляться.
   - Дождитесь окончания обновления. Отслеживать ход обновления можно с помощью команды `d8 k get no`. Обновление считается завершенным, когда в выводе команды у каждого узла кластера в колонке `VERSION` появится обновленная версия.

1. Начиная с Deckhouse Platform CSE 1.77, поддерживается только containerd v2 — containerd v1 в редакции отсутствует. Убедитесь, что в кластере не используется containerd v1: параметр `defaultCRI` в [ClusterConfiguration](../../../glossary.html#cluster-configuration) не равен `Containerd` и ни в одной [группе узлов](../../../glossary.html#node-group) не задан `spec.cri.type: Containerd`. Иначе переключение будет заблокировано.

   При необходимости [мигрируйте узлы на containerd v2](../platform-scaling/node/migrating.html) до переключения редакции.

{{
   take_care_of_the_internal_modules
   | regex_replace: "(?m)^[ \t]*<!/?REMOVE_FOR_CE>\n?", ""
   | regex_replace: "registry.deckhouse.ru", "registry-cse.deckhouse.ru"
   | regex_replace: "\$NEW_EDITION", "cse"
}}

{{
   take_care_of_the_external_modules
   | regex_replace: "(?m)^[ \t]*<!/?REMOVE_FOR_CE>\n?", ""
   | regex_replace: "registry.deckhouse.ru", "registry-cse.deckhouse.ru"
   | regex_replace: "\$NEW_EDITION", "cse"
}}

{{ take_care_of_the_queue }}
{% endtab %}
{% endtabs %}

## Переключение редакции

### Выбор способа переключения

При выборе способа переключения [редакции](../../../glossary.html#edition) учитывайте, как в кластере настроена работа с хранилищем образов контейнеров Deckhouse Platform.

Существует два способа работы с хранилищем образов контейнеров Deckhouse Platform:

- С использованием модуля [`registry`](/modules/registry/) — начиная с Deckhouse Platform 1.78, хранилище образов настраивается в ModuleConfig `registry` (параметры [`mode: Managed`](/modules/registry/configuration.html#parameters-mode) и [`primary.upstream`](/modules/registry/configuration.html#parameters-primary-upstream)). В версиях до 1.77 включительно использовалась реализация v1 с секцией [`registry`](/modules/deckhouse/configuration.html#parameters-registry) в ModuleConfig `deckhouse`. Чтобы переключить редакцию этим способом, перейдите к разделу [«Переключение с помощью модуля registry»](#переключение-с-помощью-модуля-registry).

- Без использования модуля `registry` — модуль `registry` не управляет путём загрузки образов: конфигурация хранилища задаётся при установке кластера в [`InitConfiguration`](../../../reference/api/cr.html#initconfiguration-deckhouse-imagesrepo) и хранится в секрете `d8-system/deckhouse-registry`. Начиная с Deckhouse Platform 1.78, этому состоянию соответствует режим по умолчанию `mode: Unmanaged` (в кластере отсутствуют ресурс RegistryConfig `registry` и ConfigMap `d8-system/registry-image-address`). В версиях до 1.77 включительно параметр `registry.mode` в ModuleConfig `deckhouse` установлен в `Unmanaged`, а секция `registry.unmanaged` не задана.

  Этот способ — единственный доступный для managed Kubernetes-кластеров, где control plane управляется провайдером облачных услуг, а не Deckhouse Platform (например, Amazon EKS, Azure AKS, Google GKE и других).

  Если в кластере используется этот способ, перейдите к разделу [«Переключение без использования модуля registry»](#переключение-без-использования-модуля-registry).

### Переключение с помощью модуля registry

В этом разделе приведена инструкция отдельно для Deckhouse Platform 1.78 и выше (текущая реализация, настройка через ModuleConfig `registry`) и для Deckhouse Platform 1.77 и ниже (реализация v1, настройка через ModuleConfig `deckhouse`).

#### Deckhouse Platform 1.78 и выше (ModuleConfig registry)

Начиная с Deckhouse Platform 1.78, путь загрузки образов настраивается в ModuleConfig `registry`. Реализация v1, использовавшая секцию `spec.settings.registry` в ModuleConfig `deckhouse`, из Deckhouse Platform 1.78 удалена.

{% alert level="warning" %}
- Перед выполнением дальнейших шагов завершите подготовительные действия из раздела [«Подготовка к переключению»](#подготовка-к-переключению).
- Этот способ не подходит для managed Kubernetes (EKS, AKS, GKE).
- Переключение на Deckhouse Platform CSE выполняется только с редакции Deckhouse Platform EE.
- Если в ModuleConfig `deckhouse` осталась секция `spec.settings.registry`, удалите её — в Deckhouse Platform 1.78 и выше она не обрабатывается.
- Если кластер работает в режиме `Unmanaged` и на узлах используется containerd v1 (`cri.type: Containerd`), перед включением `mode: Managed` проверьте каталог `/etc/containerd/conf.d/` и перенесите сторонние настройки хранилищ образов в `/etc/containerd/registry.d/`, как описано в разделе [«Как мигрировать из режима Unmanaged?»](/modules/registry/faq.html#как-мигрировать-из-режима-unmanaged). Включение `mode: Managed` на узлах с containerd v1 поочерёдно перезапускает containerd и kubelet.
{% endalert %}

Чтобы переключиться на другую редакцию, выполните следующие шаги:

1. **Только для Deckhouse Platform CSE** — удалите поле `releaseChannel` в ModuleConfig `deckhouse`:

   {{ disable_release_channel_cse | regex_replace: "^", "   " }}

1. Отредактируйте или создайте ModuleConfig `registry`, указав `mode: Managed` и параметры хранилища целевой редакции в [`primary.upstream`](/modules/registry/configuration.html#parameters-primary-upstream).

   Откройте ModuleConfig `registry` для редактирования:

   ```shell
   d8 k edit moduleconfig registry
   ```

   Если ModuleConfig `registry` ещё не создан, примените манифест с помощью `d8 k apply -f -`. Выберите пример для целевой редакции:

   {% tabs switch-registry-v2-edition %}
   {% tab "Deckhouse Platform CE" %}
      {{
         change_registry_mc_registry_managed
         | regex_replace: "<КОД_РЕДАКЦИИ>", "ce"
         | regex_replace: "<REGISTRY_HOST>", "registry.deckhouse.ru"
         | regex_replace: "(?m)<!REMOVE_FOR_CE>.+?<!/REMOVE_FOR_CE>\n?", ""
      }}
   {% endtab %}

   {% tab "Deckhouse Platform BE" %}
      {{
         change_registry_mc_registry_managed
         | regex_replace: "<КОД_РЕДАКЦИИ>", "be"
         | regex_replace: "<REGISTRY_HOST>", "registry.deckhouse.ru"
         | regex_replace: "<!/?REMOVE_FOR_CE>\n?", ""
      }}
   {% endtab %}

   {% tab "Deckhouse Platform SE" %}
      {{
         change_registry_mc_registry_managed
         | regex_replace: "<КОД_РЕДАКЦИИ>", "se"
         | regex_replace: "<REGISTRY_HOST>", "registry.deckhouse.ru"
         | regex_replace: "<!/?REMOVE_FOR_CE>\n?", ""
      }}
   {% endtab %}

   {% tab "Deckhouse Platform SE+" %}
      {{
         change_registry_mc_registry_managed
         | regex_replace: "<КОД_РЕДАКЦИИ>", "se-plus"
         | regex_replace: "<REGISTRY_HOST>", "registry.deckhouse.ru"
         | regex_replace: "<!/?REMOVE_FOR_CE>\n?", ""
      }}
   {% endtab %}

   {% tab "Deckhouse Platform EE" %}
      {{
         change_registry_mc_registry_managed
         | regex_replace: "<КОД_РЕДАКЦИИ>", "ee"
         | regex_replace: "<REGISTRY_HOST>", "registry.deckhouse.ru"
         | regex_replace: "<!/?REMOVE_FOR_CE>\n?", ""
      }}
   {% endtab %}

   {% tab "Deckhouse Platform CSE" %}
      {{
         change_registry_mc_registry_managed
         | regex_replace: "<КОД_РЕДАКЦИИ>", "cse"
         | regex_replace: "<REGISTRY_HOST>", "registry-cse.deckhouse.ru"
         | regex_replace: "<!/?REMOVE_FOR_CE>\n?", ""
      }}
   {% endtab %}
   {% endtabs %}

   {% alert level="info" %}
   В изолированном кластере (air-gap), где `primary.upstream` не задан, загрузите образы целевой редакции во внутрикластерный кеш командой `d8 mirror push` и обновите параметр [`storage.source`](/modules/registry/configuration.html#parameters-storage-source). Подробнее — в разделе [«Переход в air-gap»](/modules/registry/examples.html#переход-в-air-gap).
   {% endalert %}

1. Дождитесь, пока контроллер примет новое хранилище образов, агенты на всех узлах применят конфигурацию и в кластере появится внутрикластерный адрес хранилища.

   Проверьте условие `UpstreamValid` у ресурса RegistryConfig `registry` (поле `status` должно быть `"True"`, а `observedGeneration` — совпадать с `metadata.generation`):

   ```shell
   d8 k get registryconfig registry -o jsonpath='{.status.conditions[?(@.type=="UpstreamValid")]}' | jq
   ```

   Проверьте, что агент применил актуальную конфигурацию на каждом узле (значение `APPLIED` совпадает с `GEN`, а `OK` равно `true`):

   ```shell
   d8 k get registrynodes -o custom-columns=NODE:.metadata.name,GEN:.metadata.generation,APPLIED:.status.observedGeneration,OK:.status.reconciled,BACKENDS:.status.activeBackends
   ```

   Убедитесь, что ConfigMap `registry-image-address` создан в неймспейсе `d8-system`:

   ```shell
   d8 k -n d8-system get configmap registry-image-address
   ```

1. Перезапустите Deployment `deckhouse`, чтобы под загрузил образ новой редакции:

   ```shell
   d8 k -n d8-system rollout restart deployment/deckhouse
   ```

   При первом переходе из `Unmanaged` в `Managed` Deckhouse меняет адрес образа на `registry.d8-system.svc:5001/system/deckhouse:<ВЕРСИЯ>` самостоятельно. Если модуль уже работал в режиме `Managed`, строка образа не меняется, поэтому требуется явный перезапуск.

{{ take_care_deckhuse_imagepullbackoff }}

1. Убедитесь, что редакция изменилась, и дождитесь завершения задач в очередях Deckhouse Platform.

   Проверьте аннотацию редакции у Deployment `deckhouse`:

   ```shell
   d8 k -n d8-system get deployment deckhouse -o jsonpath='{.metadata.annotations.core\.deckhouse\.io/edition}{"\n"}'
   ```

   Проверьте очереди Deckhouse Platform:

   {{ wait_queue | regex_replace: "^", "   " }}

1. Проверьте наличие подов с ошибками загрузки образов:

   ```shell
   d8 k get pods -A | awk 'NR==1 || /^d8-/' | grep -E 'ImagePullBackOff|ErrImagePull'
   ```

   Для каждого проблемного внешнего модуля выполните следующие действия, указав имя модуля:

   1. Удалите ресурсы ModuleRelease модуля, чтобы после перезапуска Deckhouse загрузил версию из новой редакции, а не пытался восстановить версию из предыдущей:

      ```shell
      d8 k delete modulerelease -l module=<ИМЯ_МОДУЛЯ>
      ```

   1. **На всех [master-узлах](../../../glossary.html#master-node)** удалите загруженные файлы модуля:

      ```shell
      rm -rf /var/lib/deckhouse/downloaded/<ИМЯ_МОДУЛЯ>/
      ```

   1. Перезапустите Deckhouse:

      ```shell
      d8 k -n d8-system rollout restart deployment/deckhouse
      ```

1. Проверьте, не осталось ли подов с образами из хранилища предыдущей редакции:

   {{ check_old_pods | regex_replace: "^", "   " }}

1. **Только для Deckhouse Platform CSE** — установите `releaseChannel` в ModuleConfig `deckhouse`:

   {{ enable_release_channel_cse | regex_replace: "^", "   " }}

1. **Только для Deckhouse Platform CSE** — включите модуль `chrony`:

   {{ enable_chrony_cse | regex_replace: "^", "   " }}

#### Deckhouse Platform 1.77 и ниже (реализация v1)

Эта процедура предназначена только для кластеров на Deckhouse Platform 1.77 и ниже, в которых используется реализация v1 модуля `registry`.

{% alert level="warning" %}
- Перед выполнением дальнейших шагов выполните подготовительные действия, описанные в разделе [«Подготовка к переключению»](#подготовка-к-переключению).
- Данное переключение необходимо выполнять только в режиме `Unmanaged`. Убедитесь, что в кластере используется реализация v1 модуля `registry`. В ModuleConfig `deckhouse` должны быть указаны параметры хранилища образов предыдущей редакции Deckhouse Platform в режиме `Unmanaged`. Если это не так, воспользуйтесь разделом [«Переключение без использования модуля registry»](#переключение-без-использования-модуля-registry).
- Данный способ не подходит для managed Kubernetes (EKS, AKS, GKE) и для Deckhouse Platform CSE **ниже** 1.73.
- Переключение на Deckhouse Platform CSE выполняется только с редакции Deckhouse Platform EE.
{% endalert %}

1. **Только для Deckhouse Platform CSE** — удалите поле `releaseChannel` в moduleConfig `deckhouse`:

   {{ disable_release_channel_cse | regex_replace: "^", "   " }}

1. **Только для Deckhouse Platform CSE** — примените конфигурацию миграции состояния containerd:

   {% tabs switch-registry-cse-containerd-ngc %}
   {% tab "Deckhouse Platform CSE 1.73" %}

   **Только для узлов на ContainerdV2.**

   {{ cse_1_73_containerd_integrity_ngc | regex_replace: "^", "   " }}

   Сборка containerd в Deckhouse Platform CSE проверяет целостность образов и распаковывает каждый слой вместе с файлом `.verity`. Слои, оставшиеся от предыдущей редакции, такого файла не имеют и переиспользуются по совпадающему дайджесту, из-за чего поды не запускаются с ошибкой `checking hash image: no such file or directory`. Конфигурация обнаруживает такие слои и очищает состояние containerd на узле.

   Применяйте её **до** переключения редакции: узел не должен получить сборку с проверками целостности раньше, чем будет готов к очистке.

   {% endtab %}
   {% tab "Deckhouse Platform CSE 1.77 и выше" %}

   Для Deckhouse Platform CSE 1.77 и выше данный шаг не требуется.

   {% endtab %}
   {% endtabs %}

1. В ModuleConfig [`deckhouse`](/modules/deckhouse/configuration.html#parameters-registry) укажите `imagesRepo` целевой редакции и `checkMode: Relax`:

   Выполните команду для редактирования ModuleConfig `deckhouse`:

   ```shell
   d8 k edit moduleconfig deckhouse
   ```

   Выберите пример для вашей целевой редакции:

   {% tabs switch-registry-edition-2 %}
   {% tab "Deckhouse Platform CE" %}
      {{
         change_registry_mc_deckhouse_unmanaged
         | regex_replace: "<КОД_РЕДАКЦИИ>", "ce"
         | regex_replace: "<РЕЖИМ_ПРОВЕРКИ>", "Relax"
         | regex_replace: "<REGISTRY_HOST>", "registry.deckhouse.ru"
         | regex_replace: "(?m)<!REMOVE_FOR_CE>.+?<!/REMOVE_FOR_CE>\n?", ""
      }}
   {% endtab %}

   {% tab "Deckhouse Platform BE" %}
      {{
         change_registry_mc_deckhouse_unmanaged
         | regex_replace: "<КОД_РЕДАКЦИИ>", "be"
         | regex_replace: "<РЕЖИМ_ПРОВЕРКИ>", "Relax"
         | regex_replace: "<REGISTRY_HOST>", "registry.deckhouse.ru"
         | regex_replace: "<!/?REMOVE_FOR_CE>\n?", ""
      }}
   {% endtab %}

   {% tab "Deckhouse Platform SE" %}
      {{
         change_registry_mc_deckhouse_unmanaged
         | regex_replace: "<КОД_РЕДАКЦИИ>", "se"
         | regex_replace: "<РЕЖИМ_ПРОВЕРКИ>", "Relax"
         | regex_replace: "<REGISTRY_HOST>", "registry.deckhouse.ru"
         | regex_replace: "<!/?REMOVE_FOR_CE>\n?", ""
      }}
   {% endtab %}

   {% tab "Deckhouse Platform SE+" %}
      {{
         change_registry_mc_deckhouse_unmanaged
         | regex_replace: "<КОД_РЕДАКЦИИ>", "se-plus"
         | regex_replace: "<РЕЖИМ_ПРОВЕРКИ>", "Relax"
         | regex_replace: "<REGISTRY_HOST>", "registry.deckhouse.ru"
         | regex_replace: "<!/?REMOVE_FOR_CE>\n?", ""
      }}
   {% endtab %}

   {% tab "Deckhouse Platform EE" %}
      {{
         change_registry_mc_deckhouse_unmanaged
         | regex_replace: "<КОД_РЕДАКЦИИ>", "ee"
         | regex_replace: "<РЕЖИМ_ПРОВЕРКИ>", "Relax"
         | regex_replace: "<REGISTRY_HOST>", "registry.deckhouse.ru"
         | regex_replace: "<!/?REMOVE_FOR_CE>\n?", ""
      }}
   {% endtab %}

   {% tab "Deckhouse Platform CSE" %}
      {{
         change_registry_mc_deckhouse_unmanaged
         | regex_replace: "<КОД_РЕДАКЦИИ>", "cse"
         | regex_replace: "<РЕЖИМ_ПРОВЕРКИ>", "Relax"
         | regex_replace: "<REGISTRY_HOST>", "registry-cse.deckhouse.ru"
         | regex_replace: "<!/?REMOVE_FOR_CE>\n?", ""
      }}
   {% endtab %}
   {% endtabs %}

{{ take_care_deckhuse_imagepullbackoff }}

1. **Только для Deckhouse Platform CSE** — подтвердите перезагрузку узлов:

   Пока узлы ожидают подтверждения обновления, bashible не завершает настройку, а статус `registry-state` остаётся в состоянии `Ready: "False"`.

   {{ cse_containerd_migration | regex_replace: "^", "   " }}

1. Дождитесь переключения.

   Проверка статуса переключения:

   {{ registry_status_cmd | regex_replace: "^", "   " }}

   Пример успешного вывода:

   {% tabs switch-registry-status-example-2 %}
   {% tab "CE/BE/SE/SE+/EE" %}
      {{
         registry_status_example_relax
         | regex_replace: "<REGISTRY_HOST>", "registry.deckhouse.ru"
         | regex_replace: "^", "   "
      }}
   {% endtab %}
   {% tab "CSE" %}
      {{
         registry_status_example_relax
         | regex_replace: "<REGISTRY_HOST>", "registry-cse.deckhouse.ru"
         | regex_replace: "^", "   "
      }}
   {% endtab %}
   {% endtabs %}

1. Верните `checkMode` в `Default`:

   ```shell
   d8 k patch moduleconfig deckhouse --type=json -p='[{"op": "replace", "path": "/spec/settings/registry/unmanaged/checkMode", "value": "Default"}]'
   ```

1. Снова проверьте статус переключения.

   Проверка статуса:

   {{ registry_status_cmd | regex_replace: "^", "   " }}

   Пример успешного вывода:

   {% tabs switch-registry-status-example-3 %}
   {% tab "CE/BE/SE/SE+/EE" %}
      {{
         registry_status_example
         | regex_replace: "<REGISTRY_HOST>", "registry.deckhouse.ru"
         | regex_replace: "^", "   "
      }}
   {% endtab %}

   {% tab "CSE" %}
      {{
         registry_status_example
         | regex_replace: "<REGISTRY_HOST>", "registry-cse.deckhouse.ru"
         | regex_replace: "^", "   "
      }}
   {% endtab %}
   {% endtabs %}

1. Проверьте наличие подов с ошибками загрузки образов:

   ```shell
   d8 k get pods -A | awk 'NR==1 || /^d8-/' | grep -E 'ImagePullBackOff|ErrImagePull'
   ```

   Для каждого проблемного внешнего модуля выполните следующие действия, указав имя модуля:

   1. Удалите ресурсы ModuleRelease модуля, чтобы после перезапуска Deckhouse загрузил доступную в новой редакции версию, а не пытался восстановить версию из предыдущей редакции:

      ```shell
      d8 k delete modulerelease -l module=<ИМЯ_МОДУЛЯ>
      ```

   1. **На всех [master-узлах](../../../glossary.html#master-node)** удалите загруженные файлы модуля:

      ```shell
      rm -rf /var/lib/deckhouse/downloaded/<ИМЯ_МОДУЛЯ>/
      ```

   1. Перезапустите Deckhouse:

      ```shell
      d8 k -n d8-system rollout restart deployment/deckhouse
      ```

1. Проверьте поды с образами из хранилища образов контейнеров для старой редакции:

   {{ check_old_pods | regex_replace: "^", "   " }}

1. **Только для Deckhouse Platform CSE** — удалите ресурс NodeGroupConfiguration, который использовался для миграции состояния containerd:

   {% tabs switch-registry-cse-containerd-ngc-cleanup %}
   {% tab "Deckhouse Platform CSE 1.73" %}

   **Только для узлов на ContainerdV2.**

   ```shell
   d8 k delete ngc zz-cse-containerd-integrity-migration.sh
   ```

   Удаляйте его сразу после завершения миграции всех узлов. Оставленный в кластере ресурс продолжает проверять состояние containerd при каждом запуске [bashible](../../../glossary.html#bashible) и может повторно запросить [disruptive-обновление](../../../glossary.html#disruptive-update) узла (аннотация `update.node.deckhouse.io/disruption-required`), то есть очистку состояния containerd с перезагрузкой.

   {% endtab %}
   {% tab "Deckhouse Platform CSE 1.77 и выше" %}

   Для Deckhouse Platform CSE 1.77 и выше данный шаг не требуется.

   {% endtab %}
   {% endtabs %}

1. **Только для Deckhouse Platform CSE** — установите `releaseChannel` в moduleConfig `deckhouse`:

   {{ enable_release_channel_cse | regex_replace: "^", "   " }}

1. **Только для Deckhouse Platform CSE** — включите модуль `chrony`:

   {{ enable_chrony_cse | regex_replace: "^", "   " }}

### Переключение без использования модуля registry

{% alert level="warning" %}
- Перед выполнением дальнейших шагов выполните подготовительные действия, описанные в разделе [«Подготовка к переключению»](#подготовка-к-переключению).
- Перед переключением убедитесь, что модуль `registry` не управляет путём загрузки образов:
  - **в Deckhouse Platform 1.78 и выше** ModuleConfig `registry` должен находиться в режиме `Unmanaged` (или быть выключен), а в кластере должны отсутствовать ресурс RegistryConfig `registry`, ConfigMap `d8-system/registry-image-address` и секрет `d8-system/registry-bashible-config`. Если модуль `registry` работает в режиме `Managed`, используйте раздел [«Переключение с помощью модуля registry»](#переключение-с-помощью-модуля-registry) либо предварительно переведите модуль в `Unmanaged` и дождитесь удаления RegistryConfig `registry`;
  - **в Deckhouse Platform 1.77 и ниже** в ModuleConfig `deckhouse` должны отсутствовать параметры `registry`, модуль `registry` должен быть выключен, а секрет `registry-bashible-config` в неймспейсе `d8-system` должен отсутствовать. Проверить наличие секрета можно командой:

    ```shell
    d8 k -n d8-system get secret registry-bashible-config
    ```

    Если модуль `registry` включён или секрет `registry-bashible-config` существует (например, после неполного отключения модуля), выполните [миграцию на устаревший формат управления настройками хранилища образов компонентов Deckhouse Platform](../registry/managing-interaction.html#миграция-на-устаревший-формат-управления-настройками-хранилища-образов-компонентов-dp-без-модуля-registry). Пока секрет существует, bashible считает модуль `registry` активным и отклоняет конфигурацию containerd v1 в `/etc/containerd/conf.d/`.
- Переключение на Deckhouse Platform CSE выполняется только с редакции Deckhouse Platform EE.
{% endalert %}

Выберите целевую редакцию:

{% tabs switch-without-registry %}
{% tab "Deckhouse Platform CE/BE/SE/SE+/EE" %}
1. Выполните команду для указания данных аутентификации в хранилище образов:

   {% tabs without-registry-auth %}
   {% tab "Deckhouse Platform CE" %}
      Для Deckhouse Platform CE данный шаг не требуется.
   {% endtab %}

   {% tab "Deckhouse Platform BE" %}
      {{
         ngc_auth_registry
         | regex_replace: "\$NEW_EDITION", "be"
         | regex_replace: "^", "   "
      }}

      {{
         bashible_sync_wait
         | regex_replace: "^", "   "
      }}
   {% endtab %}

   {% tab "Deckhouse Platform SE" %}
      {{
         ngc_auth_registry
         | regex_replace: "\$NEW_EDITION", "se"
         | regex_replace: "^", "   "
      }}

      {{
         bashible_sync_wait
         | regex_replace: "^", "   "
      }}
   {% endtab %}

   {% tab "Deckhouse Platform SE+" %}
      {{
         ngc_auth_registry
         | regex_replace: "\$NEW_EDITION", "se-plus"
         | regex_replace: "^", "   "
      }}

      {{
         bashible_sync_wait
         | regex_replace: "^", "   "
      }}
   {% endtab %}

   {% tab "Deckhouse Platform EE" %}
      {{
         ngc_auth_registry
         | regex_replace: "\$NEW_EDITION", "ee"
         | regex_replace: "^", "   "
      }}

      {{
         bashible_sync_wait
         | regex_replace: "^", "   "
      }}
   {% endtab %}
   {% endtabs %}

1. Переключите хранилище образов контейнеров:

   {% tabs without-registry-switch %}
   {% tab "Deckhouse Platform CE" %}
      {{
         change_registry_helper_ce
         | regex_replace: "^", "   "
      }}
   {% endtab %}

   {% tab "Deckhouse Platform BE" %}
      {{
         change_registry_helper
         | regex_replace: "\$NEW_EDITION", "be"
         | regex_replace: "^", "   "
      }}
   {% endtab %}

   {% tab "Deckhouse Platform SE" %}
      {{
         change_registry_helper
         | regex_replace: "\$NEW_EDITION", "se"
         | regex_replace: "^", "   "
      }}
   {% endtab %}

   {% tab "Deckhouse Platform SE+" %}
      {{
         change_registry_helper
         | regex_replace: "\$NEW_EDITION", "se-plus"
         | regex_replace: "^", "   "
      }}
   {% endtab %}

   {% tab "Deckhouse Platform EE" %}
      {{
         change_registry_helper
         | regex_replace: "\$NEW_EDITION", "ee"
         | regex_replace: "^", "   "
      }}
   {% endtab %}
   {% endtabs %}

{{ take_care_deckhuse_imagepullbackoff }}

1. Дождитесь готовности Deckhouse Platform:

   {{ wait_queue | regex_replace: "^", "   " }}

1. Проверьте наличие подов с ошибками загрузки образов:

   ```shell
   d8 k get pods -A | awk 'NR==1 || /^d8-/' | grep -E 'ImagePullBackOff|ErrImagePull'
   ```

   Для каждого проблемного внешнего модуля выполните следующие действия, указав имя модуля:

   1. Удалите ресурсы ModuleRelease модуля, чтобы после перезапуска Deckhouse загрузил доступную в новой редакции версию, а не пытался восстановить версию из предыдущей редакции:

      ```shell
      d8 k delete modulerelease -l module=<ИМЯ_МОДУЛЯ>
      ```

   1. **На всех master-узлах** удалите загруженные файлы модуля:

      ```shell
      rm -rf /var/lib/deckhouse/downloaded/<ИМЯ_МОДУЛЯ>/
      ```

   1. Перезапустите Deckhouse:

      ```shell
      d8 k -n d8-system rollout restart deployment/deckhouse
      ```

1. Проверьте поды с образами из хранилища образов контейнеров для старой редакции:

   {{ check_old_pods | regex_replace: "^", "   " }}

1. Выполните очистку:

   {% tabs without-registry-cleanup %}
   {% tab "Deckhouse Platform CE" %}
      Для Deckhouse Platform CE данный шаг не требуется.
   {% endtab %}

   {% tab "Deckhouse Platform BE" %}
      {{
         ngc_cleanup_registry
         | regex_replace: "\$NEW_EDITION", "be"
         | regex_replace: "^", "   "
      }}

      {{
         bashible_sync_wait
         | regex_replace: "^", "   "
      }}
   {% endtab %}

   {% tab "Deckhouse Platform SE" %}
      {{
         ngc_cleanup_registry
         | regex_replace: "\$NEW_EDITION", "se"
         | regex_replace: "^", "   "
      }}

      {{
         bashible_sync_wait
         | regex_replace: "^", "   "
      }}
   {% endtab %}

   {% tab "Deckhouse Platform SE+" %}
      {{
         ngc_cleanup_registry
         | regex_replace: "\$NEW_EDITION", "se-plus"
         | regex_replace: "^", "   "
      }}

      {{
         bashible_sync_wait
         | regex_replace: "^", "   "
      }}
   {% endtab %}

   {% tab "Deckhouse Platform EE" %}
      {{
         ngc_cleanup_registry
         | regex_replace: "\$NEW_EDITION", "ee"
         | regex_replace: "^", "   "
      }}

      {{
         bashible_sync_wait
         | regex_replace: "^", "   "
      }}
   {% endtab %}
   {% endtabs %}
{% endtab %}

{% tab "Deckhouse Platform CSE v1.73" %}
1. Укажите версию Deckhouse Platform CSE, которую вы хотите использовать:

   ```shell
   DECKHOUSE_VERSION=v1.73.3
   ```

1. Удалите поле `releaseChannel` в moduleConfig `deckhouse`:

   {{ disable_release_channel_cse | regex_replace: "^", "   " }}

1. Выполните команду для указания данных аутентификации в хранилище образов:

   {{
      ngc_auth_registry
      | regex_replace: "\$NEW_EDITION", "cse"
      | regex_replace: "registry.deckhouse.ru", "registry-cse.deckhouse.ru"
      | regex_replace: "^", "   "
   }}

   {{
      bashible_sync_wait
      | regex_replace: "^", "   "
   }}

1. Получите дайджесты образов (переменные будут использоваться в следующих шагах):

   {{
      cse_images
      | regex_replace: "<!/?REMOVE_FOR_CSE_1_58>\n?", ""
      | regex_replace: "^", "   "
   }}

1. **Только для узлов на ContainerdV2** — примените конфигурацию миграции состояния containerd:

   {{ cse_1_73_containerd_integrity_ngc | regex_replace: "^", "   " }}

   Сборка containerd в Deckhouse Platform CSE проверяет целостность образов и распаковывает каждый слой вместе с файлом `.verity`. Слои, оставшиеся от предыдущей редакции, такого файла не имеют и переиспользуются по совпадающему дайджесту, из-за чего поды не запускаются с ошибкой `checking hash image: no such file or directory`. Конфигурация обнаруживает такие слои и очищает состояние containerd на узле.

   Применяйте её **до** смены образа Deckhouse: узел не должен получить сборку с проверками целостности раньше, чем будет готов к очистке.

1. Обновите данные аутентификации для доступа к хранилищу образов:

   {{ change_registry_helper_cse | regex_replace: "^", "   " }}

1. Смените образ Deckhouse Platform CSE:

   {{
      cse_set_deckhouse_images
      | regex_replace: "<!/?REMOVE_FOR_CSE_1_58>\n?", ""
      | regex_replace: "^", "   "
   }}

1. **Только для узлов на ContainerdV2** — подтвердите перезагрузку узлов:

   {{ cse_containerd_migration | regex_replace: "^", "   " }}

1. Дождитесь готовности Deckhouse Platform:

   {{ wait_queue | regex_replace: "^", "   " }}

1. Проверьте наличие подов с ошибками загрузки образов:

   ```shell
   d8 k get pods -A | awk 'NR==1 || /^d8-/' | grep -E 'ImagePullBackOff|ErrImagePull'
   ```

   Для каждого проблемного внешнего модуля выполните следующие действия, указав имя модуля:

   1. Удалите ресурсы ModuleRelease модуля, чтобы после перезапуска Deckhouse загрузил доступную в новой редакции версию, а не пытался восстановить версию из предыдущей редакции:

      ```shell
      d8 k delete modulerelease -l module=<ИМЯ_МОДУЛЯ>
      ```

   1. **На всех master-узлах** удалите загруженные файлы модуля:

      ```shell
      rm -rf /var/lib/deckhouse/downloaded/<ИМЯ_МОДУЛЯ>/
      ```

   1. Перезапустите Deckhouse:

      ```shell
      d8 k -n d8-system rollout restart deployment/deckhouse
      ```

1. Проверьте поды с образами из хранилища образов контейнеров для старой редакции:

   {{ check_old_pods | regex_replace: "^", "   " }}

1. Выполните очистку:

   {{
      ngc_cleanup_registry
      | regex_replace: "\$NEW_EDITION", "cse"
      | regex_replace: "registry.deckhouse.ru", "registry-cse.deckhouse.ru"
      | regex_replace: "^", "   "
   }}

   {{
      bashible_sync_wait
      | regex_replace: "^", "   "
   }}

1. **Только для узлов на ContainerdV2** — удалите ресурс NodeGroupConfiguration, который использовался для миграции состояния containerd:

   ```shell
   d8 k delete ngc zz-cse-containerd-integrity-migration.sh
   ```

   Удаляйте его сразу после завершения миграции всех узлов. Оставленный в кластере ресурс продолжает проверять состояние containerd при каждом запуске bashible и может повторно запросить disruptive-обновление узла (аннотация `update.node.deckhouse.io/disruption-required`), то есть очистку состояния containerd с перезагрузкой.

1. Установите `releaseChannel` в moduleConfig `deckhouse`:

   {{ enable_release_channel_cse | regex_replace: "^", "   " }}

1. Включите модуль `chrony`:

   {{ enable_chrony_cse | regex_replace: "^", "   " }}

{% endtab %}

{% tab "Deckhouse Platform CSE v1.58/v1.64/v1.67" %}
1. Укажите версию Deckhouse Platform CSE, которую вы хотите использовать:

   {% tabs cse-switch-deckhouse-version %}
   {% tab "CSE 1.58" %}

   ```shell
   DECKHOUSE_VERSION=v1.58.2
   ```

   {% endtab %}
   {% tab "CSE 1.64" %}

   ```shell
   DECKHOUSE_VERSION=v1.64.1
   ```

   {% endtab %}
   {% tab "CSE 1.67" %}

   ```shell
   DECKHOUSE_VERSION=v1.67.4
   ```

   {% endtab %}
   {% endtabs %}

1. Удалите поле `releaseChannel` в moduleConfig `deckhouse`:

   {{ disable_release_channel_cse | regex_replace: "^", "   " }}

1. Выполните команду для указания данных аутентификации в хранилище образов:

   {{ alert_additional_registry | regex_replace: "^", "   " }}

   ```shell
   AUTH_STRING="$(echo -n license-token:${LICENSE_TOKEN} | base64 )"
   d8 k apply -f - <<EOF
   ---
   apiVersion: deckhouse.io/v1alpha1
   kind: NodeGroupConfiguration
   metadata:
     name: containerd-cse-config.sh
   spec:
     nodeGroups:
     - '*'
     bundles:
     - '*'
     weight: 30
     content: |
       _on_containerd_config_changed() {
         bb-flag-set containerd-need-restart
       }
       bb-event-on 'containerd-config-file-changed' '_on_containerd_config_changed'
       mkdir -p /etc/containerd/conf.d
       bb-sync-file /etc/containerd/conf.d/cse-registry.toml - containerd-config-file-changed << "EOF_TOML"
       [plugins]
         [plugins."io.containerd.grpc.v1.cri"]
           [plugins."io.containerd.grpc.v1.cri".registry]
             [plugins."io.containerd.grpc.v1.cri".registry.mirrors]
               [plugins."io.containerd.grpc.v1.cri".registry.mirrors."registry-cse.deckhouse.ru"]
                 endpoint = ["https://registry-cse.deckhouse.ru"]
             [plugins."io.containerd.grpc.v1.cri".registry.configs]
               [plugins."io.containerd.grpc.v1.cri".registry.configs."registry-cse.deckhouse.ru".auth]
                 auth = "$AUTH_STRING"
       EOF_TOML
   EOF
   ```

   {{ bashible_sync_wait | regex_replace: "^", "   " }}

1. Получите дайджесты образов (переменные будут использоваться в следующих шагах):

   {% tabs cse-get-deckhouse-image %}
   {% tab "CSE 1.58" %}

   {{
      cse_images
      | regex_replace: "(?m)<!REMOVE_FOR_CSE_1_58>.+?<!/REMOVE_FOR_CSE_1_58>\n?", ""
      | regex_replace: "^", "   "
   }}

   {% endtab %}

   {% tab "CSE 1.64 / 1.67" %}

   {{
      cse_images
      | regex_replace: "<!/?REMOVE_FOR_CSE_1_58>\n?", ""
      | regex_replace: "^", "   "
   }}

   {% endtab %}
   {% endtabs %}

1. Настройте образы на узлах:

   ```shell
   d8 k apply -f - <<EOF
   apiVersion: deckhouse.io/v1alpha1
   kind: NodeGroupConfiguration
   metadata:
     name: cse-set-sha-images.sh
   spec:
     nodeGroups: ['*']
     bundles: ['*']
     weight: 50
     content: |
       _on_containerd_config_changed() { bb-flag-set containerd-need-restart }
       bb-event-on 'containerd-config-file-changed' '_on_containerd_config_changed'
       bb-sync-file /etc/containerd/conf.d/cse-sandbox.toml - containerd-config-file-changed << "EOF_TOML"
       [plugins]
         [plugins."io.containerd.grpc.v1.cri"]
           sandbox_image = "registry-cse.deckhouse.ru/deckhouse/cse@$CSE_SANDBOX_IMAGE"
       EOF_TOML
       sed -i 's|image: .*|image: registry-cse.deckhouse.ru/deckhouse/cse@$CSE_K8S_API_PROXY|' /var/lib/bashible/bundle_steps/051_pull_and_configure_kubernetes_api_proxy.sh
       sed -i 's|crictl pull .*|crictl pull registry-cse.deckhouse.ru/deckhouse/cse@$CSE_K8S_API_PROXY|' /var/lib/bashible/bundle_steps/051_pull_and_configure_kubernetes_api_proxy.sh
   EOF
   ```

   {{ bashible_sync_wait | regex_replace: "^", "   " }}

1. Обновите данные аутентификации для доступа к хранилищу образов:

   {{ change_registry_helper_cse | regex_replace: "^", "   " }}

1. Смените образ Deckhouse Platform CSE:

   {% tabs cse-set-deckhouse-image %}
   {% tab "CSE 1.58" %}

   {{
      cse_set_deckhouse_images
      | regex_replace: "(?m)<!REMOVE_FOR_CSE_1_58>.+?<!/REMOVE_FOR_CSE_1_58>\n?", ""
      | regex_replace: "^", "   "
   }}

   {% endtab %}

   {% tab "CSE 1.64 / 1.67" %}

   {{
      cse_set_deckhouse_images
      | regex_replace: "<!/?REMOVE_FOR_CSE_1_58>\n?", ""
      | regex_replace: "^", "   "
   }}

   {% endtab %}
   {% endtabs %}

1. Дождитесь готовности Deckhouse Platform:

   {{ wait_queue | regex_replace: "^", "   " }}

1. Проверьте поды с образами из хранилища образов контейнеров для старой редакции:

   {{ check_old_pods | regex_replace: "^", "   " }}

1. Установите `releaseChannel` в moduleConfig `deckhouse`:

   {{ enable_release_channel_cse | regex_replace: "^", "   " }}

1. Включите модуль `chrony`:

   {{ enable_chrony_cse | regex_replace: "^", "   " }}

1. Выполните очистку:

   ```shell
   d8 k delete ngc containerd-cse-config.sh cse-set-sha-images.sh
   d8 k delete pod cse-image --ignore-not-found
   d8 k apply -f - <<EOF
   apiVersion: deckhouse.io/v1alpha1
   kind: NodeGroupConfiguration
   metadata:
     name: del-temp-config.sh
   spec:
     nodeGroups:
     - '*'
     bundles:
     - '*'
     weight: 90
     content: |
       rm -f /etc/containerd/conf.d/cse-registry.toml /etc/containerd/conf.d/cse-sandbox.toml
   EOF
   d8 k delete ngc del-temp-config.sh
   ```

   {{
      bashible_sync_wait
      | regex_replace: "^", "   "
   }}

{% endtab %}
{% endtabs %}
