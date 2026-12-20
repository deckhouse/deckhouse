---
title: "Модуль deckhouse: FAQ"
---

## Как запустить kube-bench в кластере?

1. Зайдите внутрь пода Deckhouse:

   ```shell
   d8 k -n d8-system exec -ti svc/deckhouse-leader -c deckhouse -- bash
   ```

1. Выберите, на каком узле запустить kube-bench.

   * Запуск на случайном узле:

     ```shell
     curl -s https://raw.githubusercontent.com/aquasecurity/kube-bench/main/job.yaml | d8 k create -f -
     ```

   * Запуск на конкретном узле, например на control-plane:

     ```shell
     curl -s https://raw.githubusercontent.com/aquasecurity/kube-bench/main/job.yaml | d8 k apply -f - --dry-run=client -o json | jq '.spec.template.spec.tolerations=[{"operator": "Exists"}] | .spec.template.spec.nodeSelector={"node-role.kubernetes.io/control-plane": ""}' | d8 k create -f -
     ```

1. Проверьте результат выполнения:

   ```shell
   d8 k logs job.batch/kube-bench
   ```

{% alert level="warning" %}
В Deckhouse установлен срок хранения логов — 7 дней. Однако, в соответствии с требованиями безопасности, указанными в kube-bench, логи должны храниться не менее 30 дней. Используйте отдельное хранилище для логов, если вам необходимо хранить логи более 7 дней.
{% endalert %}

## Как собрать информацию для отладки?

Запустите команду в терминале с kubeconfig нужного кластера:

```shell
d8 system collect-debug-info
```

Команда сохраняет архив `deckhouse-debug-YYYY_MM_DD-HH-MM.tar.gz` в текущем рабочем каталоге на машине, где запущен `d8`, и выводит путь к файлу. В имени используется местное время.

Архив можно перенаправить из stdout в файл. При ошибке сбора или отмене команды такой файл может остаться пустым или неполным:

```shell
d8 system collect-debug-info > deckhouse-debug-$(date +"%Y_%m_%d").tar.gz
d8 system collect-debug-info > /home/admin/deckhouse-debug-$(date +"%Y_%m_%d").tar.gz
```

Чтобы посмотреть допустимые ключи исключения, выполните:

```shell
d8 system collect-debug-info --list-exclude
```

Передайте нужные ключи в `--exclude` через запятую. Ключи `ccm-logs`, `csi-controller-logs` и `capo-controller-logs` исключают соответствующие логи сразу для всех облачных модулей:

```shell
d8 system collect-debug-info --exclude ccm-logs,csi-controller-logs
```

{% alert level="warning" %}
Архив может содержать незамаскированные логи контейнеров и полный Secret с политикой аудита. В глобальных значениях Deckhouse маскируются поля `kubeRBACProxyCA` и `registry.dockercfg`. Проверьте содержимое архива перед передачей команде Deckhouse через согласованный канал поддержки.
{% endalert %}

### Что входит в архив

Команда собирает данные через под-лидер Deckhouse. Состав зависит от доступных ресурсов кластера, модулей в состоянии `Ready` и выбранных исключений. Если список модулей получить не удалось, сборщики с фиксированными именами файлов продолжают работу, а сборщики облачных логов с шаблоном `{module-name}` пропускаются.

Если отдельные сборщики завершились с ошибкой или выдали диагностические сообщения, команда сохраняет уже полученные данные. Подробности записываются в `archive-diagnostics.txt`. Имена в таблице соответствуют файлам верхнего уровня внутри архива.

<table>
<thead>
<tr>
<th>Категория</th>
<th>Собираемые данные</th>
<th>Файлы в архиве</th>
</tr>
</thead>
<tbody>
<tr>
<td rowspan="5"><strong>Deckhouse</strong></td>
<td>Состояние очереди</td>
<td><code>deckhouse-queue.txt</code></td>
</tr>
<tr>
<td>Глобальные значения</td>
<td><code>cluster-global-values.json</code></td>
</tr>
<tr>
<td>Редакция, версия и образ контейнера из Deployment <code>deckhouse</code></td>
<td><code>deckhouse-version.json</code></td>
</tr>
<tr>
<td>Релизы и логи подов Deckhouse</td>
<td><code>deckhouse-releases.json</code><br><code>deckhouse-logs.json</code></td>
</tr>
<tr>
<td>Метаданные Secret <code>d8-system/cluster-key</code> без аннотации <code>kubectl.kubernetes.io/last-applied-configuration</code> и объекты <code>EffectiveLicense</code></td>
<td><code>deckhouse-licensing.txt</code></td>
</tr>

<tr>
<td rowspan="2"><strong>Модули</strong></td>
<td>Объекты Module, ModuleConfig, ModuleSource, ModulePullOverride и ModuleUpdatePolicy</td>
<td><code>deckhouse-enabled-modules.json</code><br><code>deckhouse-module-configs.json</code><br><code>deckhouse-module-sources.json</code><br><code>deckhouse-module-pull-overrides.json</code><br><code>deckhouse-module-update-policies.json</code></td>
</tr>
<tr>
<td>Модули в режиме обслуживания <code>NoResourceReconciliation</code></td>
<td><code>deckhouse-maintenance-modules.txt</code></td>
</tr>

<tr>
<td rowspan="4"><strong>Ресурсы кластера</strong></td>
<td>Объекты, возвращаемые <code>kubectl get all</code> в неймспейсах с меткой <code>heritage=deckhouse</code> и в <code>kube-system</code></td>
<td><code>d8-all.json</code></td>
</tr>
<tr>
<td>Узлы, группы узлов и их конфигурации</td>
<td><code>cluster-nodes.json</code><br><code>cluster-node-groups.json</code><br><code>cluster-node-group-configuration.json</code></td>
</tr>
<tr>
<td>Неймспейсы, события во всех неймспейсах и CRD без схем версий</td>
<td><code>cluster-namespace.json</code><br><code>cluster-events.json</code><br><code>cluster-crd.json</code></td>
</tr>
<tr>
<td>Поды с неготовыми контейнерами в неймспейсах <code>d8-*</code> и <code>kube-system</code>, кроме завершённых и вытесненных подов</td>
<td><code>cluster-bad-pods.txt</code></td>
</tr>

<tr>
<td rowspan="6"><strong>Машины и контроллеры</strong></td>
<td>Объекты Machine из Cluster API и Machine Controller Manager</td>
<td><code>instance-manager-capi-machines.json</code><br><code>instance-manager-mcm-cloud-machines.json</code></td>
</tr>
<tr>
<td>Объекты Instance и StaticInstance</td>
<td><code>instance-manager-instances.json</code><br><code>instance-manager-staticinstances.json</code></td>
</tr>
<tr>
<td>Объекты MachineDeployment для статических узлов и, при наличии облачного модуля, для облачных узлов</td>
<td><code>instance-manager-static-machine-deployment.txt</code><br><code>instance-manager-cloud-machine-deployment.txt</code></td>
</tr>
<tr>
<td>Логи контроллеров CAPI и CAPS</td>
<td><code>instance-manager-capi-controller-manager-logs.txt</code><br><code>instance-manager-caps-controller-manager-logs.txt</code></td>
</tr>
<tr>
<td>Поды и логи Machine Controller Manager, логи Cluster Autoscaler</td>
<td><code>instance-manager-machine-controller-manager.json</code><br><code>instance-manager-mcm-logs.txt</code><br><code>instance-manager-autoscaler-logs.txt</code></td>
</tr>
<tr>
<td>Логи CCM, CSI и CAPO для каждого облачного модуля</td>
<td><code>d8-{module-name}-ccm-logs.txt</code><br><code>d8-{module-name}-csi-controller-logs.txt</code><br><code>d8-{module-name}-capo-controller-logs.txt</code></td>
</tr>

<tr>
<td rowspan="2"><strong>Управляющий слой</strong></td>
<td>Логи Control Plane Manager и etcd</td>
<td><code>kube-system-control-plane-manager-logs.txt</code><br><code>kube-system-etcd-logs.txt</code></td>
</tr>
<tr>
<td>Логи Kubernetes API server, controller manager, scheduler и DNS</td>
<td><code>kube-system-kube-apiserver-logs.txt</code><br><code>kube-system-kube-controller-manager-logs.txt</code><br><code>kube-system-kube-scheduler-logs.txt</code><br><code>kube-system-kube-dns-logs.txt</code></td>
</tr>

<tr>
<td rowspan="2"><strong>Мониторинг и автомасштабирование</strong></td>
<td>Объекты ClusterAlert и PrometheusRemoteWrite, логи Prometheus</td>
<td><code>cluster-alerts.json</code><br><code>monitoring-prometheusremotewrites.json</code><br><code>monitoring-prometheus-logs.txt</code></td>
</tr>
<tr>
<td>Логи компонентов Vertical Pod Autoscaler</td>
<td><code>kube-system-vpa-admission-controller-logs.txt</code><br><code>kube-system-vpa-recommender-logs.txt</code><br><code>kube-system-vpa-updater-logs.txt</code></td>
</tr>

<tr>
<td rowspan="4"><strong>Безопасность и сертификаты</strong></td>
<td>Объекты <code>ClusterAuthorizationRule</code> и <code>AuthorizationRule</code></td>
<td><code>security-cluster-authorization-rules.json</code><br><code>security-authorization-rules.json</code></td>
</tr>
<tr>
<td>Конфигурации mutating и validating admission webhooks</td>
<td><code>other-mutatingwebhookconfigurations.json</code><br><code>other-validatingwebhookconfigurations.json</code></td>
</tr>
<tr>
<td>Secret <code>kube-system/audit-policy</code></td>
<td><code>kube-system-audit-policy.json</code></td>
</tr>
<tr>
<td>Логи cert-manager и объекты Certificate при наличии модуля <code>cert-manager</code></td>
<td><code>d8-cert-manager-logs.txt</code><br><code>d8-cert-manager-all-certificate.json</code></td>
</tr>

<tr>
<td rowspan="4"><strong>Сеть</strong></td>
<td>При наличии модуля <code>istio</code>: ресурсы из <code>kubectl get all</code> в <code>d8-istio</code>, объекты Istio и Gateway API, конфигурация Envoy</td>
<td><code>d8-istio-resources.json</code><br><code>d8-istio-custom-resources.json</code><br><code>d8-istio-envoy-config.json</code></td>
</tr>
<tr>
<td>При наличии модуля <code>istio</code>: логи istiod, ingress gateway и одного выбранного пода с <code>istio-proxy</code></td>
<td><code>d8-istio-system-logs.txt</code><br><code>d8-istio-ingress-logs.txt</code><br><code>d8-istio-users-logs.txt</code></td>
</tr>
<tr>
<td>Состояние Cilium при наличии модуля <code>cni-cilium</code></td>
<td><code>network-cni-cilium-health-status.txt</code></td>
</tr>
<tr>
<td>Объекты IngressNginxController</td>
<td><code>network-ingressnginxcontrollers.json</code></td>
</tr>

<tr>
<td rowspan="1"><strong>Хранилище</strong></td>
<td>Ресурсы <code>storage.deckhouse.io/v1alpha1</code> в процессе удаления</td>
<td><code>other-storage-deckhouse-io-terminating.txt</code></td>
</tr>

<tr>
<td rowspan="1"><strong>Виртуализация</strong></td>
<td>Логи DVCR, virt-controller и virtualization-controller при наличии модуля <code>virtualization</code></td>
<td><code>d8-virtualization-dvcr-logs.txt</code><br><code>d8-virtualization-virt-controller-logs.txt</code><br><code>d8-virtualization-controller-logs.txt</code></td>
</tr>

<tr>
<td rowspan="1"><strong>Отчёт о сборе</strong></td>
<td>Ошибки, тайм-ауты и другие диагностические сообщения, если они возникли при сборе</td>
<td><code>archive-diagnostics.txt</code></td>
</tr>
</tbody>
</table>

Чтобы собрать отдельный архив со списком подов и их логами из неймспейса `d8-virtualization`, выполните `d8 system collect-debug-info virtualization`.

## Как отлаживать проблемы в подах с помощью ephemeral containers?

Выполните следующую команду:

```shell
d8 k -n <namespace_name> debug -it <pod_name> --image=ubuntu <container_name>
```

Подробнее — в [официальной документации](https://kubernetes.io/docs/tasks/debug/debug-application/debug-running-pod/#ephemeral-container).

В под с лейблом `heritage: deckhouse` ephemeral container добавить нельзя, подробнее — в следующем разделе.

## Кто может выполнять exec в поды Deckhouse Platform и масштабировать объекты Deckhouse Platform?

Только системные пользователи Deckhouse Platform.
Всем остальным, включая пользователей с ролями `ClusterAdmin` и `SuperAdmin`, модуль `deckhouse` запрещает следующие операции в любом неймспейсе:

* `kubectl exec`, `kubectl attach`, `kubectl cp`, `kubectl port-forward` и `kubectl debug` в под с лейблом `heritage: deckhouse`. Запрет также распространяется на `kubectl port-forward` к сервисам, если запрос направляется в защищённый под;
* `kubectl scale` для ресурсов Deployment, StatefulSet, ReplicaSet и ReplicationController с лейблом `heritage: deckhouse`, если объект не находится в режиме обслуживания, то есть не помечен лейблом `maintenance.deckhouse.io/no-resource-reconciliation`.

Наличие лейбла `heritage: deckhouse` проверяется на самом объекте. Например, если лейбл указан у Deployment, но отсутствует у созданного им пода, ограничения доступа к этому поду не применяются.

Перечисленные ограничения не распространяются на следующих пользователей и компоненты:

* `system:sudouser`;
* `dhctl` и `observability`;
* сервисные аккаунты из неймспейсов `d8-*` и `kube-*` (`system:serviceaccount:d8-*`, `system:serviceaccount:kube-*`), в том числе контроллеры Deckhouse Platform и Horizontal Pod Autoscaler из `kube-controller-manager`;
* компоненты control plane Kubernetes (`system:apiserver`, `system:kube-controller-manager`, `system:kube-scheduler`, `system:volume-scheduler`) и узлы, входящие в группу `system:nodes`;
* пользователи группы `system:masters`, то есть при использовании `super-admin.conf` на master-узле. При использовании `admin.conf` (группа `kubeadm:cluster-admins`) ограничения продолжают действовать.

За исключением `system:masters`, это те же пользователи, которым разрешено изменять объекты с лейблом `heritage: deckhouse`. Запреты не зависят от включения модуля `admission-policy-engine` в кластере.

Проверку запросов выполняют поды `webhook-handler` в неймспейсе `d8-system`, и при их недоступности запрос отклоняется. В этом случае для всех пользователей, кроме перечисленных выше исключений, во всех неймспейсах блокируются следующие операции независимо от наличия лейбла `heritage: deckhouse`:

* `kubectl exec`, `kubectl attach`, `kubectl cp` и `kubectl port-forward` для любых подов;
* `kubectl scale` для любых ресурсов Deployment, StatefulSet, ReplicaSet и ReplicationController.

Для доступа к поду с целью диагностики можно использовать `system:sudouser` или `super-admin.conf` на master-узле.

Пример выполнения команды в поде от имени `system:sudouser`:

```shell
d8 k --as=system:sudouser -n d8-system exec -it <POD_NAME> -- sh
```

{% alert level="warning" %}
Для выполнения команды необходимы права на impersonate пользователя `system:sudouser`.
{% endalert %}

## Как отлаживать проблемы на узлах с помощью ephemeral containers?

Выполните следующую команду:

```shell
d8 k debug node/mynode -it --image=ubuntu
```

Подробнее можно почитать в [официальной документации](https://kubernetes.io/docs/tasks/debug/debug-application/debug-running-pod/#node-shell-session).
