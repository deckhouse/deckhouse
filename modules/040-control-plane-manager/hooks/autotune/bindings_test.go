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

package autotune

import (
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"
)

func TestApplyNodesResourcesFilter(t *testing.T) {
	obj := &unstructured.Unstructured{}
	got, err := applyNodesResourcesFilter(obj)
	require.NoError(t, err)
	require.Equal(t, &Node{}, got)

	require.NoError(t, yaml.Unmarshal([]byte(`
metadata: {name: master}
status:
  capacity: {memory: 8Gi}
  allocatable: {cpu: 3500m, memory: 7Gi}
`), &obj.Object))
	got, err = applyNodesResourcesFilter(obj)
	require.NoError(t, err)
	require.Equal(t, &Node{
		Name: "master", CapacityMilliCPU: 3500, AllocatableMilliCPU: 3500,
		CapacityMemory: 8 << 30, AllocatableMemory: 7 << 30,
	}, got)
}
