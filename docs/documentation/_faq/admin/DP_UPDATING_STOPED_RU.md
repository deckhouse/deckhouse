---
title: |
  Почему обновление Deckhouse Platform может остановиться, если один из подов deckhouse в Terminating?
lang: ru
---

Для Deployment `deckhouse` используется стратегия обновления `Recreate`: сначала удаляются старые реплики, затем создаются новые. Если старая реплика находится на недоступном узле (или на узле в режиме обслуживания) и зависла в состоянии `Terminating`, Kubernetes не может подтвердить её удаление из-за недоступного kubelet. В результате обновление останавливается, даже если другие master-узлы доступны и на них работают реплики.

Чтобы продолжить обновление:

1. Проверьте состояние узлов:

   ```shell
   d8 k get nodes
   ```

   Пример ответа (один из master-узлов недоступен):

   <!-- markdownlint-disable MD031 -->
   ```console
   NAME                  STATUS                      ROLES                  AGE  VERSION
   kube-stage-master-1   Ready                       control-plane,master   245d v1.31.6
   kube-stage-master-2   Ready                       control-plane,master   245d v1.31.6
   kube-stage-master-3   NotReady,SchedulingDisabled control-plane,master   245d v1.31.6
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

1. Проверьте состояние подов:

   ```shell
   d8 k -n d8-system get pods -l app=deckhouse -o wide
   ```

   Пример ответа (один из подов завис в состоянии `Terminating` на недоступном узле):

   <!-- markdownlint-disable MD031 -->
   ```console
   NAME                         READY   STATUS      RESTARTS   AGE   IP          NODE                  NOMINATED NODE   READINESS GATES
   deckhouse-6f645f95c5-mnj2g   0/2     Terminating 0          2h    10.7.1.13   kube-stage-master-3   <none>           <none>
   deckhouse-6f645f95c5-qwh4b   2/2     Running     0          2h    10.7.1.11   kube-stage-master-1   <none>           <none>
   deckhouse-6f645f95c5-zdz2s   2/2     Running     0          2h    10.7.1.12   kube-stage-master-2   <none>           <none>
   ```
   {: .nowrap-default }
   <!-- markdownlint-enable MD031 -->

1. Удалите под, зависший в состоянии `Terminating` принудительно:

   ```shell
   d8 k -n d8-system delete pod <POD_NAME> --grace-period=0 --force
   ```
