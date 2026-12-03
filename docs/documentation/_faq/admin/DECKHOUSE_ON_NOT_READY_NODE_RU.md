---
title: Почему под deckhouse находится на недоступном узле или на узле в режиме обслуживания (cordon)?
subsystems:
  - deckhouse
lang: ru
---

Под deckhouse может быть назначен на узел с `NotReady` или `SchedulingDisabled` и остаться в состоянии `Pending`. Это нормальное поведение.

Примеры вывода при такой ситуации:

1. Получить список master-узлов:

   ```shell
   d8 k get no | grep master
   ```

   Пример ответа (один из узлов в статусе `NotReady`, планирование на него запрещено):

   <!-- markdownlint-disable MD031 -->
   ```console
   kube-stage-master-1    Ready                         control-plane,master   245d   v1.31.6
   kube-stage-master-2    Ready                         control-plane,master   245d   v1.31.6
   kube-stage-master-3    NotReady,SchedulingDisabled   control-plane,master   245d   v1.31.6
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

1. Получить список системных подов:

   ```shell
   d8 k get po -n d8-system -owide
   ```

   Пример ответа (один из подов запланирован на недоступный узел и находится в статусе `Pending`):

   <!-- markdownlint-disable MD031 -->
   ```console
   NAME                                                 READY   STATUS    RESTARTS      AGE     IP             NODE                  NOMINATED NODE   READINESS GATES
   deckhouse-6f645f95c5-mnj2g                           0/2     Pending   0             9m22s   <none>         kube-stage-master-3   <none>           <none>
   deckhouse-6f645f95c5-qwh4b                           2/2     Running   0             10m     10.7.1.11      kube-stage-master-1   <none>           <none>
   deckhouse-6f645f95c5-zdz2s                           2/2     Running   0             9m22s   10.7.1.12      kube-stage-master-2   <none>           <none>
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

При возникновении подобной ситуации каких-либо дополнительных действий не требуется.

В кластере с несколькими master-узлами среди подов deckhouse есть лидер и реплики. Рабочим является лидер на доступном узле. Реплики могут планироваться на недоступные узлы. Возможность размещения системных подов на недоступные узлы необходима, в частности, на ранних этапах bootstrap Deckhouse Platform, когда узел ещё не полностью готов. Это обеспечивается toleration `operator: Exists` у подов deckhouse.

Чтобы определить лидера, используйте команду:

```shell
d8 k -n d8-system get pods -l app=deckhouse,leader=true -o wide
```

Пример ответа:

<!-- markdownlint-disable MD031 -->
```console
NAME                         READY   STATUS    RESTARTS   AGE   IP          NODE                  NOMINATED NODE   READINESS GATES
deckhouse-6f645f95c5-qwh4b   2/2     Running   0          55m   10.7.1.11   kube-stage-master-1   <none>           <none>
```
{: .nowrap-default }
<!-- markdownlint-enable MD031 -->

Об описанной выше ситуации могут говорить следующие алерты:

- [`D8DeckhouseSelfTargetDown`](/products/kubernetes-platform/documentation/v1/reference/alerts.html#deckhouse-d8deckhouseselftargetdown) — срабатывает, когда Prometheus не может получить метрики с эндпоинта Deckhouse. `D8DeckhouseSelfTargetDown` не указывает точную причину проблемы. Она может быть связана с отсутствием работающих подов, недоступностью endpoint, сетевой ошибкой или ошибкой scrape. При диагностике проверяйте состояние подов, узлов и события Kubernetes.
- [`D8DeckhouseSelfTargetAbsent`](/products/kubernetes-platform/documentation/v1/reference/alerts.html#deckhouse-d8deckhouseselftargetabsent) — срабатывает, когда target Deckhouse отсутствует в Prometheus.

Во время штатного обновления Deckhouse Platform эти алерты не появляются, чтобы временная недоступность подов не создавала ложных срабатываний.
