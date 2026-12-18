/*
Copyright 2026 Flant JSC

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package hooks

import (
	"testing"

	"github.com/Masterminds/semver/v3"
	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"
)

const filterNodeYAML = `
metadata:
  name: master
  labels:
    node-role.kubernetes.io/control-plane: ""
spec:
  taints:
  - key: node-role.kubernetes.io/control-plane
    effect: NoSchedule
status:
  capacity: {memory: 8Gi}
  nodeInfo: {kubeletVersion: v1.37.2}
  addresses:
  - {type: InternalIP, address: 10.0.0.1}
  - {type: ExternalIP, address: 192.0.2.1}
  - {type: Hostname, address: master}
`

const filterPodYAML = `
metadata:
  name: test-pod
  labels: {component: kube-apiserver}
  annotations:
    control-plane-manager.deckhouse.io/kubernetes-version: "1.37.2"
spec:
  nodeName: master
status:
  conditions:
  - {type: Initialized, status: "True"}
  - {type: Ready, status: "True"}
`

func filterObject(t *testing.T, manifest string) *unstructured.Unstructured {
	t.Helper()
	obj := &unstructured.Unstructured{}
	require.NoError(t, yaml.Unmarshal([]byte(manifest), &obj.Object))
	return obj
}

func TestNodePodFilters(t *testing.T) {
	for _, tc := range []struct {
		name     string
		filter   go_hook.FilterFunc
		manifest string
		want     any
	}{
		{"kubelet", ekvFilterNode, filterNodeYAML, semver.MustParse("1.37.2")},
		{
			"component", ekvFilterControlPlaneAnnotations,
			filterPodYAML,
			controlPlanePod{Name: "test-pod", Component: "kube-apiserver", K8sVersion: "1.37.2"},
		},
		{"no annotation", ekvFilterControlPlaneAnnotations, "{}", nil},
		{
			"missing component", ekvFilterControlPlaneAnnotations,
			`metadata: {annotations: {control-plane-manager.deckhouse.io/kubernetes-version: ""}}`,
			controlPlanePod{},
		},
		{"master name", reconcicleMastersFilterNode, filterNodeYAML, recicleMastersNode{Name: "master"}},
		{"no name", reconcicleMastersFilterNode, "{}", recicleMastersNode{}},
		{
			"prefer internal", reconcicleEtcdFilterNode,
			filterNodeYAML,
			recicleEtcdNode{Name: "master", IP: "10.0.0.1", Addresses: []string{"10.0.0.1", "192.0.2.1", "master"}},
		},
		{
			"external only", reconcicleEtcdFilterNode,
			"status: {addresses: [{type: ExternalIP, address: 192.0.2.1}]}",
			recicleEtcdNode{IP: "192.0.2.1", Addresses: []string{"192.0.2.1"}},
		},
		{"no addresses", reconcicleEtcdFilterNode, "{}", recicleEtcdNode{Addresses: []string{}}},
		{"dedicated", etcdQuotaFilterNode, filterNodeYAML, &etcdNode{Memory: 8 << 30, IsDedicated: true}},
		{
			"different effect", etcdQuotaFilterNode,
			"spec: {taints: [{key: node-role.kubernetes.io/control-plane, effect: NoExecute}]}",
			&etcdNode{},
		},
		{"no memory or taints", etcdQuotaFilterNode, "{}", &etcdNode{}},
		{"ready", filterDefragEtcdPod, filterPodYAML, "master"},
		{
			"not ready", filterDefragEtcdPod,
			`{spec: {nodeName: master}, status: {conditions: [{type: Ready, status: "False"}]}}`,
			"",
		},
		{"no conditions", filterDefragEtcdPod, "spec: {nodeName: master}", ""},
		{"no node", filterDefragEtcdPod, `status: {conditions: [{type: Ready, status: "True"}]}`, ""},
		{
			"command before args", maintenanceEtcdFilter,
			`spec:
  nodeName: master
  containers:
  - command: [etcd, "--quota-backend-bytes=1024"]
    args: ["--quota-backend-bytes=2048"]`,
			&etcdInstance{MaxDbSize: 1024, Node: "master"},
		},
		{
			"args only", maintenanceEtcdFilter,
			`spec: {containers: [{args: ["--quota-backend-bytes=2048"]}]}`,
			&etcdInstance{MaxDbSize: 2048},
		},
		{"no containers", maintenanceEtcdFilter, "{}", &etcdInstance{MaxDbSize: defaultEtcdMaxSize}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.filter(filterObject(t, tc.manifest))
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestMissingKubeletVersion(t *testing.T) {
	_, err := ekvFilterNode(filterObject(t, "{}"))
	require.Error(t, err)
}
