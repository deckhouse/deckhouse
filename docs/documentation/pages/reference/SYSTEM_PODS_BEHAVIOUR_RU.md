---
title: Особенности планирования системных подов на недоступные узлы
permalink: ru/reference/system_pods_behaviour.html
lang: ru
search: поведение системных подов, системные поды
---

Некоторые компоненты Deckhouse Platform имеют tolerations, позволяющие назначать их поды даже на недоступные узлы, в том числе и на узлы в режиме обслуживания (cordon).

## Особенности поведения подов deckhouse

Поды `deckhouse` по умолчанию используют широкий toleration `operator: Exists`. Поэтому резервная реплика может быть назначена на недоступный узел или на узел, для которого выполнен cordon, и остаться в состоянии `Pending` (либо `Terminating` — при обновлении на новую версию Deckhouse Platform). Работу Deckhouse при этом обеспечивает реплика с лейблом `leader=true` на доступном узле. Проверить лидера можно командой:

```shell
d8 k -n d8-system get pods -l app=deckhouse,leader=true -o wide
```

Подробнее о такой ситуации — в [FAQ](../faq.html#почему-под-deckhouse-находится-на-недоступном-узле-или-на-узле-в).

## Особенности поведения подов других компонентов и модулей Deckhouse Platform

Помимо подов deckhouse нп недоступные узлы могут планироваться поды других компонентов и модулей.

Правила размещения зависят от tolerations конкретного пода и типа его контроллера. Наличие пода в неймспейсе `d8-*` или приоритета `system-cluster-critical` само по себе не разрешает назначение на недоступный узел. Toleration снимает соответствующее ограничение, но требования `nodeSelector`, affinity и доступности ресурсов продолжают действовать.

Следует различать состояния узла:

- cordon (`SchedulingDisabled`) запрещает обычное планирование новых подов, но не останавливает kubelet и уже работающие поды;
- `NotReady` означает, что узел не готов к выполнению нагрузки;
- потеря связи с узлом приводит к появлению taint `node.kubernetes.io/unreachable`. API-сервер при этом может не знать, продолжают ли работать контейнеры на узле.

Под с подходящими tolerations может быть назначен на такой узел. Если kubelet недоступен, он не сможет запустить новый под, и тот может оставаться в состоянии `Pending`. Уже существующий под может оставаться в API, даже если узел выключен.

### Узловые компоненты DaemonSet

Агенты CNI, например агент модулей `cni-cilium`, `flannel`, `cni-flannel`, а также узловые компоненты [CSI-драйверов](../glossary.html#csi-driver) развёртываются как DaemonSet. Их поды нужны на каждом подходящем узле. В частности, сетевой агент должен иметь возможность запуститься до того, как сеть узла будет готова, иначе узел не сможет перейти в состояние `Ready`.

Kubernetes автоматически добавляет DaemonSet-подам tolerations для следующих taint:

| Ключ taint | Эффект | Поведение |
|---|---|---|
| `node.kubernetes.io/unschedulable` | `NoSchedule` | Разрешает назначение на узел после cordon |
| `node.kubernetes.io/not-ready`, `node.kubernetes.io/unreachable` | `NoExecute` | Сохраняет под на неготовом или потерявшем связь узле без ограничения по времени |
| `node.kubernetes.io/memory-pressure`, `node.kubernetes.io/disk-pressure`, `node.kubernetes.io/pid-pressure` | `NoSchedule` | Разрешает назначение при нехватке памяти, дискового пространства или идентификаторов процессов |
| `node.kubernetes.io/network-unavailable` | `NoSchedule` | Разрешает назначение при недоступной сети; добавляется только подам с `hostNetwork: true` |

Перечисленные tolerations не разрешают любые пользовательские taint. Например, toleration с эффектом `NoExecute` не соответствует taint с тем же ключом и эффектом `NoSchedule`. Итоговое размещение зависит от полного списка taint узла и tolerations пода. Подробнее — [в документации Kubernetes](https://kubernetes.io/docs/concepts/workloads/controllers/daemonset/#taints-and-tolerations).

Команда `d8 k drain <NODE_NAME> --ignore-daemonsets` оставляет DaemonSet-поды на узле. Параметр `--ignore-daemonsets` разрешает продолжить drain и не удалить эти поды. После ручного удаления контроллер может создать под на том же узле снова.

Помимо tolerations, добавляемых Kubernetes, узловые компоненты могут получать tolerations от Deckhouse Platform. Например, агенты CNI и узловые компоненты CSI-драйверов допускают taint с ключом `dedicated` и ключами из `modules.placement.customTolerationKeys`. Это позволяет им обеспечивать сеть и доступ к хранилищу на узлах, выделенных для пользовательской нагрузки.

### Контроллеры и хранилище образов на master-узлах

Некоторые контроллеры, например `cloud-controller-manager` [облачных провайдеров](../glossary.html#cloud-provider) и `capcd-controller-manager` модуля `cloud-provider-vcd`, используют широкий toleration `operator: Exists` без ключа и эффекта. Он соответствует всем taint. Такие поды могут назначаться неготовые и на узлы в режиме обслуживания (cordon) и не выселяются из-за taint `NoExecute`.

Для `bashible-apiserver`, `node-controller`, `machine-controller-manager`, `capi-controller-manager`, `registry-controller`, `registry-storage` и `registry-packages-proxy` поведение зависит от количества [master-узлов](../glossary.html#master-node):

- При одном master-узле toleration для `node.kubernetes.io/unschedulable:NoSchedule` позволяет назначать поды после cordon. Taint `node.kubernetes.io/unreachable` допускается без ограничения по времени, поскольку другого master-узла для переноса нет.
- При нескольких master-узлах toleration для cordon этим подам не добавляется. Контроллеры `node-manager`, `registry-controller` и `registry-packages-proxy` допускают `node.kubernetes.io/unreachable:NoExecute` в течение `60` секунд, после чего Kubernetes может начать их выселение. Под `registry-storage` сохраняется на потерявшем связь узле без такого ограничения, поскольку хранилище привязано к узлу.

Toleration с ограничением по времени не гарантирует, что под будет удалён и запущен на другом узле ровно через указанный срок. Если kubelet недоступен, удаление может задержаться, а под остаться в состоянии `Terminating`.

Tolerations не защищают поды Deployment и StatefulSet от выселения командой `drain`. При этом новый под может снова быть назначен на узел в режиме обслуживания (cordon), если его tolerations допускают такое размещение.

### Статические поды

Компоненты control plane Kubernetes, например `kube-apiserver`, `kube-controller-manager`, `kube-scheduler` и `etcd`, запускаются kubelet как [статические поды](../glossary.html#static-pod). Они не проходят через планировщик, поэтому cordon не препятствует их запуску и tolerations для этого не нужны. Команда `drain` также не удаляет их. Для работы этих компонентов необходим работающий kubelet на самом узле.
