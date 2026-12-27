---
title: "Обновление Kubernetes и управление версиями"
permalink: ru/admin/configuration/platform-scaling/control-plane/updating-and-versioning.html
lang: ru
---

## Обновление и управление версиями

Процесс обновления control plane в Deckhouse Platform полностью автоматизирован.

- В Deckhouse Platform поддерживаются последние пять версий Kubernetes.
- Control plane можно откатывать на одну [минорную версию](../../../../glossary.html#minor-version) назад и обновлять на несколько версий вперёд — шаг за шагом, по одной версии за раз.
- Patch-версии (например, `1.35.3` → `1.35.5`) обновляются автоматически вместе с версией Deckhouse, и управлять этим процессом нельзя.
- Minor-версии задаются вручную в [параметре `kubernetesVersion`](/modules/control-plane-manager/configuration.html#parameters-kubernetesversion) ModuleConfig `control-plane-manager`.

### Изменение версии Kubernetes

Понижение версии возможно только на одну минорную назад от максимальной версии, когда-либо использовавшейся в кластере. Обновление вперёд — по одной минорной версии за раз.

1. Откройте редактирование ModuleConfig `control-plane-manager`:

   ```shell
   d8 k edit mc control-plane-manager
   ```

1. Установите желаемую версию Kubernetes в параметре `settings.kubernetesVersion`:

   ```yaml
   apiVersion: deckhouse.io/v1alpha1
   kind: ModuleConfig
   metadata:
     name: control-plane-manager
   spec:
     version: 3
     enabled: true
     settings:
       kubernetesVersion: "1.35"
   ```

   {% alert level="info" %}
   Поле `kubernetesVersion` [ресурса ClusterConfiguration](/products/kubernetes-platform/documentation/v1/reference/api/cr.html#clusterconfiguration), которое использовалось ранее для выбора версии Kubernetes, устарело. Пока параметр `settings.kubernetesVersion` модуля `control-plane-manager` не задан, версию Kubernetes определяет это поле. Если параметр задан, используется его значение. Не изменяйте версию Kubernetes через [ClusterConfiguration](../../../../glossary.html#cluster-configuration).
   {% endalert %}

1. Сохраните изменения.
1. Дождитесь окончания обновления. Отслеживать ход обновления можно с помощью команды `d8 k get no`. Обновление можно считать завершенным, когда в выводе команды у каждого узла кластера в колонке `VERSION` появится обновленная версия.

## Мониторинг процесса обновления Kubernetes

Модуль [`control-plane-manager`](/modules/control-plane-manager/) включает компонент `update-observer`, который предоставляет актуальную информацию о процессе обновления Kubernetes в кластере.

Компонент `update-observer`:

- Читает конфигурацию кластера из секрета `d8-cluster-configuration`;
- Отслеживает версии kubelet на всех узлах через `nodeInfo.kubeletVersion`;
- Собирает версии всех экземпляров control plane по аннотации `control-plane-manager.deckhouse.io/kubernetes-version`;
- Создаёт и обновляет ConfigMap **`d8-cluster-kubernetes`** в пространстве имён `kube-system` с подробным статусом обновления.

В ConfigMap `d8-cluster-kubernetes` отображаются:

- **Статус компонентов** — версии компонентов control plane (kube-apiserver, kube-scheduler, kube-controller-manager) на каждом [master-узле](../../../../glossary.html#master-node);
- **Прогресс обновления узлов** — сколько узлов уже обновлено и сколько всего узлов должно быть обновлено;
- **Целевая и текущая версии** — желаемая версия из конфигурации и фактическое состояние кластера во время обновления;
- **Расхождение версий** — информация о компонентах, работающих не на целевой версии (в том числе на версии выше целевой);
- **Списки версий**:
  - `supportedVersions` — минорные версии Kubernetes, поддерживаемые в текущем [релизе Deckhouse Platform](../../../../glossary.html#dp-release);
  - `availableVersions` — версии, доступные для выбора при обновлении или понижении в *данном* кластере. Набор ограничен максимальной когда-либо установленной минорной версией и правилом одного минорного шага при откате;
- **`maxUsedKubernetesVersion`** — максимальная минорная версия, до которой кластер когда-либо обновлялся. Значение только растёт и ограничивает глубину отката;
- **`automaticVersion`** — минорная версия Kubernetes по умолчанию для установленной версии Deckhouse Platform. Автоматический выбор задаётся значением `Default` [параметра `kubernetesVersion`](/modules/control-plane-manager/configuration.html#parameters-kubernetesversion) в ModuleConfig `control-plane-manager`. Значение поля не зависит от текущей версии Kubernetes в кластере;
- **`featureGates`** — каталог feature gates для целевой версии Kubernetes (`spec.desiredVersion`):
  - `available` — feature gates, которые можно включить с помощью [параметра `enabledFeatureGates`](/modules/control-plane-manager/configuration.html#parameters-enabledfeaturegates) модуля `control-plane-manager`. Feature gates сгруппированы по компонентам (`apiserver`, `kubeControllerManager`, `kubeScheduler`, `kubelet`);
  - `deprecated` — feature gates, устаревшие в целевой версии Kubernetes. Поле отсутствует, если список пуст;
  - `forbidden` — feature gates, запрещённые в целевой версии Kubernetes. Поле отсутствует, если список пуст;
  - `deprecatedInFutureVersions` — соответствие доступных feature gates ближайшим известным будущим минорным версиям Kubernetes, в которых каждый из них станет устаревшим. Поле отсутствует, если таких feature gates нет.

Во время обновления каталог `featureGates` отражает целевую версию Kubernetes. На промежуточных этапах применяемые feature gates могут отличаться от указанных в каталоге.

В фазе `ControlPlaneUpdating` поле `status.progress` отражает общий прогресс обновления с учётом промежуточных минорных версий. При обновлении через несколько минорных версий (например, 1.33 → 1.35) процент растёт по мере завершения каждого шага, а не только когда все компоненты control plane достигнут финальной целевой версии.

Минорные версии в ConfigMap (`spec`, `status`, а также метки `k8s-version` и `max-k8s-version`) задаются в том же формате, что и в параметре `kubernetesVersion`, — без префикса `v` (например, `"1.33"`).

Это позволяет в реальном времени видеть, какие компоненты обновляются, на каком этапе находится процесс, и не остановилось ли обновление на каком-либо узле или компоненте.

Для просмотра статуса обновления выполните команду:

```shell
d8 k get configmap d8-cluster-kubernetes -n kube-system -o yaml
```

### Примеры содержимого ConfigMap

В `data.spec` и `data.status` хранится YAML с полем `spec` (целевая версия и [режим обновления](../../../../glossary.html#update-mode)) и полем `status` (текущее состояние). Ниже приведены примеры для разных сценариев.

#### Кластер в актуальном состоянии (3 master-узла, 3 worker-узла)

```yaml
apiVersion: v1
data:
  spec: |
    desiredVersion: "1.32"
    updateMode: Manual
    automaticVersion: "1.33"
  status: |
    currentVersion: "1.32"
    supportedVersions:
    - "1.30"
    - "1.31"
    - "1.32"
    - "1.33"
    - "1.34"
    availableVersions:
    - "1.31"
    - "1.32"
    - "1.33"
    - "1.34"
    phase: UpToDate
    controlPlane:
    - name: master-1
      phase: UpToDate
      components:
        kube-apiserver: "1.32"
        kube-controller-manager: "1.32"
        kube-scheduler: "1.32"
    - name: master-2
      phase: UpToDate
      components:
        kube-apiserver: "1.32"
        kube-controller-manager: "1.32"
        kube-scheduler: "1.32"
    - name: master-0
      phase: UpToDate
      components:
        kube-apiserver: "1.32"
        kube-controller-manager: "1.32"
        kube-scheduler: "1.32"
    nodes:
      desiredCount: 6
      upToDateCount: 6
kind: ConfigMap
metadata:
  annotations:
    cause: idle
    lastReconciliationTime: "2026-02-02T01:13:05Z"
    lastUpToDateTime: "2026-01-30T16:26:36Z"
  creationTimestamp: "2026-01-16T16:48:45Z"
  labels:
    heritage: deckhouse
    k8s-version: "1.32"
    max-k8s-version: "1.33"
  name: d8-cluster-kubernetes
  namespace: kube-system
  resourceVersion: "20837731"
  uid: ba981996-f737-469c-9ce1-53aa46135994
```

#### Начало обновления (например, понижение версии Kubernetes)

Целевая версия уже задана, control plane или узлы ещё переходят на неё.

```yaml
apiVersion: v1
data:
  spec: |
    desiredVersion: "1.32"
    updateMode: Manual
    automaticVersion: "1.33"
  status: |
    currentVersion: "1.33"
    supportedVersions:
    - "1.30"
    - "1.31"
    - "1.32"
    - "1.33"
    - "1.34"
    availableVersions:
    - "1.32"
    - "1.33"
    - "1.34"
    phase: ControlPlaneUpdating
    progress: 0%
    controlPlane:
    - name: master-0
      phase: Updating
      components:
        kube-apiserver: "1.33"
        kube-controller-manager: "1.33"
        kube-scheduler: "1.33"
    - name: master-1
      phase: Updating
      components:
        kube-apiserver: "1.33"
        kube-controller-manager: "1.33"
        kube-scheduler: "1.33"
    - name: master-2
      phase: Updating
      components:
        kube-apiserver: "1.33"
        kube-controller-manager: "1.33"
        kube-scheduler: "1.33"
    nodes:
      desiredCount: 6
      upToDateCount: 0
kind: ConfigMap
metadata:
  annotations:
    cause: downgradeK8s
    lastReconciliationTime: "2026-02-02T11:34:42Z"
    lastUpToDateTime: "2026-02-02T11:09:59Z"
  creationTimestamp: "2026-01-16T16:48:45Z"
  labels:
    heritage: deckhouse
    k8s-version: "1.33"
    max-k8s-version: "1.33"
  name: d8-cluster-kubernetes
  namespace: kube-system
  resourceVersion: "21379847"
  uid: ba981996-f737-469c-9ce1-53aa46135994
```

#### Обновление control plane в процессе

Часть master-узлов уже на новой версии, часть ещё обновляется. В `status.progress` отображается прогресс в процентах.

```yaml
apiVersion: v1
data:
  spec: |
    desiredVersion: "1.32"
    updateMode: Manual
    automaticVersion: "1.33"
  status: |
    currentVersion: "1.33"
    supportedVersions:
    - "1.30"
    - "1.31"
    - "1.32"
    - "1.33"
    - "1.34"
    availableVersions:
    - "1.32"
    - "1.33"
    - "1.34"
    phase: ControlPlaneUpdating
    progress: 60%
    controlPlane:
    - name: master-0
      phase: Updating
      components:
        kube-apiserver: "1.33"
        kube-controller-manager: "1.33"
        kube-scheduler: "1.33"
    - name: master-1
      phase: Updating
      components:
        kube-apiserver: "1.33"
        kube-controller-manager: "1.33"
        kube-scheduler: "1.33"
    - name: master-2
      phase: UpToDate
      components:
        kube-apiserver: "1.32"
        kube-controller-manager: "1.32"
        kube-scheduler: "1.32"
    nodes:
      desiredCount: 6
      upToDateCount: 6
kind: ConfigMap
metadata:
  annotations:
    cause: downgradeK8s
    lastReconciliationTime: "2026-02-02T11:41:55Z"
    lastUpToDateTime: "2026-02-02T11:09:59Z"
  creationTimestamp: "2026-01-16T16:48:45Z"
  labels:
    heritage: deckhouse
    k8s-version: "1.33"
    max-k8s-version: "1.33"
  name: d8-cluster-kubernetes
  namespace: kube-system
  resourceVersion: "21388343"
  uid: ba981996-f737-469c-9ce1-53aa46135994
```

#### Промежуточный шаг обновления через несколько версий (например, 1.33 → 1.35)

В конфигурации целевая версия Kubernetes может опережать текущую версию кластера на несколько [минорных версий](../../../../glossary.html#minor-version). В этом случае обновление выполняется поэтапно, через промежуточные минорные версии.

Поле `status.currentVersion` отражает текущий шаг обновления (активную минорную версию, до которой в данный момент доводится кластер). При этом в рамках одного шага отдельные компоненты control plane могут временно работать на разных минорных версиях.

Поле `progress` учитывает весь путь обновления, включая промежуточные версии. По этой причине его значение может быть существенно больше 0 % ещё до того, как все компоненты достигнут целевой версии.

```yaml
apiVersion: v1
data:
  spec: |
    desiredVersion: "1.35"
    updateMode: Manual
    automaticVersion: "1.33"
  status: |
    currentVersion: "1.34"
    supportedVersions:
    - "1.31"
    - "1.32"
    - "1.33"
    - "1.34"
    - "1.35"
    availableVersions:
    - "1.33"
    - "1.34"
    - "1.35"
    phase: ControlPlaneUpdating
    progress: 60%
    controlPlane:
    - name: master-0
      phase: Updating
      components:
        kube-apiserver: "1.35"
        kube-controller-manager: "1.34"
        kube-scheduler: "1.34"
    - name: master-1
      phase: Updating
      components:
        kube-apiserver: "1.34"
        kube-controller-manager: "1.34"
        kube-scheduler: "1.34"
    - name: master-2
      phase: Updating
      components:
        kube-apiserver: "1.34"
        kube-controller-manager: "1.34"
        kube-scheduler: "1.34"
    nodes:
      desiredCount: 6
      upToDateCount: 0
kind: ConfigMap
metadata:
  annotations:
    cause: upgradeK8s
    lastReconciliationTime: "2026-04-17T09:43:08Z"
    lastUpToDateTime: "2026-04-15T13:43:59Z"
  creationTimestamp: "2026-01-16T16:48:45Z"
  labels:
    heritage: deckhouse
    k8s-version: "1.33"
    max-k8s-version: "1.33"
  name: d8-cluster-kubernetes
  namespace: kube-system
  resourceVersion: "1753458"
  uid: ba981996-f737-469c-9ce1-53aa46135994
```

#### Кластер в актуальном состоянии (2 master-узла, 1 arbitr-узел и 3 worker-узла)

```yaml
apiVersion: v1
data:
  spec: |
    desiredVersion: "1.33"
    updateMode: Manual
    automaticVersion: "1.33"
  status: |
    currentVersion: "1.33"
    supportedVersions:
    - "1.30"
    - "1.31"
    - "1.32"
    - "1.33"
    - "1.34"
    availableVersions:
    - "1.32"
    - "1.33"
    - "1.34"
    phase: UpToDate
    controlPlane:
    - name: master-0
      phase: UpToDate
      components:
        kube-apiserver: "1.33"
        kube-controller-manager: "1.33"
        kube-scheduler: "1.33"
    - name: master-1
      phase: UpToDate
      components:
        kube-apiserver: "1.33"
        kube-controller-manager: "1.33"
        kube-scheduler: "1.33"
    nodes:
      desiredCount: 6
      upToDateCount: 6
kind: ConfigMap
metadata:
  annotations:
    cause: upgradeK8s
    lastReconciliationTime: "2026-02-02T11:09:59Z"
    lastUpToDateTime: "2026-02-02T11:09:59Z"
  creationTimestamp: "2026-01-16T16:48:45Z"
  labels:
    heritage: deckhouse
    k8s-version: "1.33"
    max-k8s-version: "1.33"
  name: d8-cluster-kubernetes
  namespace: kube-system
  resourceVersion: "21357074"
  uid: ba981996-f737-469c-9ce1-53aa46135994
```

#### Сбой одного или нескольких компонентов control plane

У master-узла `phase: Failed`, в поле `description` — причина (например, под или контейнер не в состоянии `Running`):

```yaml
apiVersion: v1
data:
  spec: |
    desiredVersion: "1.32"
    updateMode: Manual
    automaticVersion: "1.33"
  status: |
    currentVersion: "1.32"
    supportedVersions:
    - "1.30"
    - "1.31"
    - "1.32"
    - "1.33"
    - "1.34"
    availableVersions:
    - "1.31"
    - "1.32"
    - "1.33"
    - "1.34"
    phase: ControlPlaneUpdating
    progress: 73%
    controlPlane:
    - name: master-1
      phase: UpToDate
      components:
        kube-apiserver: "1.32"
        kube-controller-manager: "1.32"
        kube-scheduler: "1.32"
    - name: master-2
      phase: Updating
      components:
        kube-apiserver: "1.33"
        kube-controller-manager: "1.33"
        kube-scheduler: "1.33"
    - name: master-0
      phase: Failed
      components:
        kube-apiserver: "1.32"
        kube-controller-manager: "1.32"
        kube-scheduler: "1.32"
    nodes:
      desiredCount: 6
      upToDateCount: 6
kind: ConfigMap
metadata:
```
