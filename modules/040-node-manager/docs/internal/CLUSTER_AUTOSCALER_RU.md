---
title: "Cluster Autoscaler — тайминги, флаги и сборка образов"
description: Как node-manager настраивает Cluster Autoscaler и когда может начаться удаление узла.
---

## Тайминги scale-down

Чтобы CA мог удалить Ready-узел, узел должен оставаться ненужным **дольше 5 минут**.
При этом с последнего успешного scale-up любой группы того же процесса CA должно пройти
**не менее 15 минут**. Оба таймера идут одновременно. У Deployment для CAPI и MCM таймеры
независимы. См. [контракт Cluster Autoscaler](CLUSTER_AUTOSCALER_CONTRACT_RU.md).

В `core/static_autoscaler.go` CA сбрасывает отметки о ненужных узлах, если кластер не прошёл
проверку состояния. В штатном цикле CA пробует увеличить число узлов и при успехе записывает
`lastScaleUpTime`. До проверки cooldown планировщик обновляет список ненужных узлов. Пока узел
остаётся ненужным, за ним сохраняется исходная отметка `unneededSince`.

- Cooldown блокирует удаление, пока `now < lastScaleUpTime + 15m` или
  `now < lastScaleDownFailTime + 1m`. После удаления дополнительной задержки нет.
  CA может запретить удаление на один цикл, например если все неразмещённые поды только что созданы.
- Вне cooldown в `core/scaledown/unneeded/nodes.go` действует условие `now > unneededSince + 5m`
  для Ready или `now > unneededSince + 4m` для неготового узла. При равенстве удалять ещё рано.
  Удалению могут помешать минимум группы, `scale-down-disabled: "true"`, PodDisruptionBudget
  или невозможность переселить поды.

| Время | Событие | Когда возможно удаление |
|---|---|---|
| 12:00 | В группе A прошёл scale-up | Cooldown до 12:15 |
| 12:02 | Ready-узел группы B стал ненужным | Его таймер уже идёт во время cooldown |
| 12:07 | Прошло ровно пять минут | Оба условия пока блокируют удаление |
| 12:15 | Cooldown закончился | CA может начать удаление в этом или последующем цикле |
| 12:20 | Ещё один Ready-узел стал ненужным | Без новых scale-up удалить его можно только после 12:25 |

```mermaid
flowchart TD
    A{Кластер здоров?} -->|Нет| B[Сбросить отметки и завершить цикл]
    A -->|Да| C[Проверить необходимость scale-up и записать время успеха]
    C --> D[Обновить список ненужных узлов и сохранить отметки времени]
    D --> E{Действует cooldown или запрет удаления в этом цикле?}
    E -->|Да| F[Оставить узлы, таймеры продолжают идти]
    E -->|Нет| G{Узел не нужен дольше порога для его состояния готовности?}
    G -->|Нет| F
    G -->|Да| H[Проверить минимум группы и ограничения на выселение перед удалением]
```

## Флаги масштабирования, отличающиеся от значений Gardener по умолчанию

В таблице сопоставлены `templates/cluster-autoscaler/deployment.yaml` и значения из
`config/flags/flags.go` и `config/const.go` в gardener/autoscaler v1.33.1, v1.34.4, v1.35.2 и v1.36.1.
Номера версий в таблице относятся к Gardener. Сравнение с порогом утилизации находится в
`core/scaledown/eligibility/eligibility.go`.

| Флаг | Deckhouse | Upstream | Что делает |
|---|---|---|---|
| `--scale-down-unneeded-time` | `5m` | `10m` | Сколько Ready-узел должен оставаться ненужным, прежде чем его удалят. |
| `--scale-down-unready-time` | `4m` | `20m` | То же для NotReady-узла. |
| `--scale-down-delay-after-add` | `15m` | `10m` | Пауза перед удалением узлов после успешного scale-up в любой группе этого CA. |
| `--scale-down-delay-after-failure` | `1m` | `3m` | Пауза перед следующей попыткой удаления после неудачного scale-down. |
| `--scale-down-utilization-threshold` | `0.6` | `0.5` | Большая из долей requests CPU и памяти в allocatable должна быть меньше 0.6 на 1.33–1.34 и не больше 0.6 на 1.35–1.36. Для GPU действует отдельный порог. |
| `--unremovable-node-recheck-timeout` | `30s` | `5m` | Через сколько CA снова проверяет узел, который счёл неудаляемым. |
| `--skip-nodes-with-system-pods` | `false` | `true` | Само по себе размещение пода в `kube-system` не блокирует удаление. |
| `--skip-nodes-with-local-storage` | `false` | `true` | Само по себе локальное хранилище не блокирует удаление. |
| `--min-replica-count` | `1` | `0` | Для выселения пода его ReplicaSet или ReplicationController должен иметь хотя бы одну реплику. |
| `--balance-similar-node-groups` | `true` | `false` | Scale-up распределяется между похожими группами, например между зонами одной NodeGroup. |
| `--expander` | `priority,least-waste` | `least-waste` | См. priority expander в контракте. |
| `--max-failing-time` | `120m` | `15m` | Если столько времени нет ни одного успешного цикла, `/health-check` начинает падать, и liveness-проба перезапускает контейнер. |
| `--write-status-configmap` | `false` | `true` | ConfigMap `cluster-autoscaler-status` не пишется. |

Deckhouse также явно задаёт `--expendable-pods-priority-cutoff=-10`. По умолчанию действуют
`--scan-interval=10s`, `--scale-down-delay-type-local=false` и `--scale-down-delay-after-delete=0`.
Они задают интервал проверок, общую для групп область действия cooldown и отсутствие паузы после
удаления. Таймаут `--max-node-provision-time=15m` относится к созданию узла при scale-up.

## Сборка образа

Запись `cluster-autoscaler` в `modules/040-node-manager/oss.yaml` сопоставляет каждой минорной версии Kubernetes тег gardener autoscaler. Образ `cluster-autoscaler-<минор k8s>` собирается из этого тега с патчами из `images/cluster-autoscaler/patches/<минор тега>/`, поэтому один набор патчей может обслуживать несколько минорных версий Kubernetes (gardener `v1.36.1` используется и для 1.36, и для 1.37).

Deckhouse запускает один бинарник с двумя cloud provider: `--cloud-provider=clusterapi` для групп узлов на CAPI и `--cloud-provider=mcm` для групп на MCM (отдельный Deployment `cluster-autoscaler-mcm`, если в кластере есть оба вида). В бинарнике должны быть оба провайдера.

### Тег сборки `mcm`

Начиная с gardener `v1.36.0` cloud provider регистрируются через `cloudprovider/router`. Провайдер mcm попадает в сборку только с тегом сборки `mcm` (`router_mcm.go` помечен `//go:build mcm`); `router_all.go`, который собирается без тегов, подключает clusterapi и остальные провайдеры, но не mcm. Сам gardener тоже собирает с `-tags mcm` (`.ci/build`).

Поэтому `werf.inc.yaml` передаёт `go build` флаг `-tags mcm` для тегов gardener `>= 1.36`. Без него образ собирается и юнит-тесты проходят, но cluster-autoscaler с `--cloud-provider=mcm` завершается с ошибкой `Unknown cloud provider: mcm`. В тегах до `v1.35.x` mcm подключён в `cloudprovider/builder/builder_all.go`, и файлов под этим тегом там нет, поэтому для них тег не передаётся и их образы не меняются.

При переходе на новый тег проверьте, что в сборке остались оба провайдера (из каталога `cluster-autoscaler` пропатченного исходного кода):

```shell
go list -tags mcm -deps . | grep -E 'cloudprovider/(mcm|clusterapi)$'
```

Также сравните флаги сборки с `.ci/build` в gardener и проверьте, что `cluster-autoscaler --help` перечисляет `mcm` среди значений `--cloud-provider`.

### Флаги

`templates/cluster-autoscaler/deployment.yaml` передаёт одни и те же флаги всем собираемым версиям. Флаг, который знает только более новая версия, заставит более старые завершиться с ошибкой о неизвестном флаге, поэтому такой флаг нужно включать в зависимости от версии. Например, в 1.36 появился `--max-startup-time` (по умолчанию 20m); при нашем `--max-failing-time=120m` cluster-autoscaler сам поднимает его до 2h и пишет предупреждение, поэтому флаг не передаётся.
