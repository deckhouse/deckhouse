// Copyright 2026 Flant JSC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package core

const infraProviderYandex = `
apiVersion: deckhouse.io/v1alpha1
kind: InfraProvider
metadata:
  name: yandex
  generation: 1
  annotations:
    infra-provider.deckhouse.io/release-revision: "1"
spec:
  configuration:
    clusterConfiguration:
      kind: YandexClusterConfiguration
  machines:
    parametersRef:
      name: d8-cloud-provider-yandex-parameters
      namespace: d8-cloud-provider-yandex
    instanceClass:
      apiVersion: deckhouse.io/v1
      kind: YandexInstanceClass
    engines:
      mcm:
        machineClass:
          apiVersion: machine.sapcloud.io/v1alpha1
          kind: YandexMachineClass
status:
  observedParametersRV: "12"
  conditions:
  - type: Accepted
    status: "True"
    reason: Valid
    observedGeneration: 1
  - type: MCMAccepted
    status: "True"
    reason: Valid
    observedGeneration: 1
`

const infraProviderParameters = `
apiVersion: v1
kind: Secret
metadata:
  name: d8-cloud-provider-yandex-parameters
  namespace: d8-cloud-provider-yandex
  resourceVersion: "12"
  annotations:
    infra-provider.deckhouse.io/release-revision: "1" # parameters
  labels:
    infra-provider.deckhouse.io/parameters: "true"
data:
  parameters.yaml: cGFzc3dvcmQ6IHNlY3JldA==
  capiClusterName: dGVzdC12YWx1ZQ==
  mcmParams.yaml: bWFjaGluZVNhZmV0eU9ycGhhblZtc1BlcmlvZDogMTdt
`

const infraProviderCAPI = `
apiVersion: deckhouse.io/v1alpha1
kind: InfraProvider
metadata:
  name: yandex
  generation: 1
spec:
  machines:
    instanceClass:
      apiVersion: deckhouse.io/v1
      kind: YandexInstanceClass
    engines:
      capi:
        infrastructureCluster:
          apiVersion: infrastructure.cluster.x-k8s.io/v1alpha1
          kind: YandexCluster
        machineTemplate:
          apiVersion: infrastructure.cluster.x-k8s.io/v1alpha1
          kind: YandexMachineTemplate
status:
  conditions:
  - type: Accepted
    status: "True"
    reason: Valid
    observedGeneration: 1
`

const legacyYandexWithoutMCMParams = `
apiVersion: v1
kind: Secret
metadata:
  name: d8-node-manager-cloud-provider
  namespace: kube-system
data:
  type: eWFuZGV4
  region: cnUtY2VudHJhbDE=
  instanceClassKind: WWFuZGV4SW5zdGFuY2VDbGFzcw==
  instanceClassAPIVersion: djE=
  machineClassKind: WWFuZGV4TWFjaGluZUNsYXNz
`

const liveMCMDeployment = `
apiVersion: apps/v1
kind: Deployment
metadata:
  name: machine-controller-manager
  namespace: d8-cloud-instance-manager
spec:
  template:
    spec:
      containers:
      - name: controller
        args:
        - --cloud-provider="yandex"
        - --machine-safety-orphan-vms-period="17m"
---
apiVersion: machine.sapcloud.io/v1alpha1
kind: Machine
metadata:
  name: worker-0
  namespace: d8-cloud-instance-manager
`
