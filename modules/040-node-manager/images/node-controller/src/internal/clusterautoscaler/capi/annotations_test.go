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

package capi

import (
	"flag"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	sigsyaml "sigs.k8s.io/yaml"

	"github.com/deckhouse/node-controller/internal/clusterautoscaler/capacity"
)

var updateGoldens = flag.Bool("update-goldens", false, "rewrite the annotation goldens under testdata/annotations")

func instanceType(cpu, memory string) *capacity.InstanceType {
	return &capacity.InstanceType{CPU: resource.MustParse(cpu), Memory: resource.MustParse(memory)}
}

func quantity(s string) *resource.Quantity {
	q := resource.MustParse(s)
	return &q
}

// goldenInputs are the groups the annotation goldens are pinned for. The names are the files under
// testdata/annotations.
var goldenInputs = []struct {
	name string
	in   NodeGroupInput
}{
	{
		name: "scale-from-zero",
		in: NodeGroupInput{
			MinReplicas:              0,
			MaxReplicas:              3,
			Labels:                   map[string]string{"node.deckhouse.io/group": "worker", "node.deckhouse.io/type": "CloudEphemeral", "node-role.kubernetes.io/worker": ""},
			Capacity:                 instanceType("4", "8Gi"),
			TemplateEphemeralStorage: quantity("28160Mi"),
		},
	},
	{
		name: "fixed-size",
		in: NodeGroupInput{
			MinReplicas:              2,
			MaxReplicas:              2,
			Labels:                   map[string]string{"node.deckhouse.io/group": "fixed", "node.deckhouse.io/type": "CloudEphemeral", "node-role.kubernetes.io/fixed": ""},
			Capacity:                 instanceType("2", "4Gi"),
			TemplateEphemeralStorage: quantity("18432Mi"),
		},
	},
	{
		name: "labels-and-taints",
		in: NodeGroupInput{
			MinReplicas: 1,
			MaxReplicas: 5,
			Labels:      map[string]string{"team": "ml", "node.deckhouse.io/gpu": "", "node.deckhouse.io/group": "gpu"},
			Taints: []corev1.Taint{
				{Key: "dedicated", Value: "gpu", Effect: corev1.TaintEffectNoSchedule},
				{Key: "accelerator", Effect: corev1.TaintEffectNoExecute},
			},
			Capacity: instanceType("8", "32Gi"),
		},
	},
	{
		name: "capacity-missing",
		in: NodeGroupInput{
			MinReplicas: 1,
			MaxReplicas: 3,
			Labels:      map[string]string{"node.deckhouse.io/group": "unknown"},
		},
	},
}

// Invariant 3 of the contract: the keys cluster-autoscaler reads. A key renamed, dropped or added
// shows up as a golden diff.
func TestInvariant3_AnnotationKeys(t *testing.T) {
	for _, tc := range goldenInputs {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := sigsyaml.Marshal(Annotations(tc.in).Annotations)
			require.NoError(t, err)

			path := filepath.Join("testdata", "annotations", tc.name+".yaml")
			if *updateGoldens {
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
				require.NoError(t, os.WriteFile(path, raw, 0o644))
			}
			golden, err := os.ReadFile(path)
			require.NoError(t, err, "missing golden %s: regenerate with go test ./internal/clusterautoscaler/capi/ -update-goldens", path)
			assert.Equal(t, string(golden), string(raw))
		})
	}

	// The keys are the clusterapi provider's, not ours to choose.
	assert.Equal(t, "cluster.x-k8s.io/cluster-api-autoscaler-node-group-min-size", MinSizeAnnotation)
	assert.Equal(t, "cluster.x-k8s.io/cluster-api-autoscaler-node-group-max-size", MaxSizeAnnotation)
	for _, key := range []string{CPUAnnotation, MemoryAnnotation, EphemeralDiskAnnotation, LabelsAnnotation, TaintsAnnotation} {
		assert.True(t, strings.HasPrefix(key, "capacity.cluster-autoscaler.kubernetes.io/"), key)
	}
}

var (
	labelPair = regexp.MustCompile(`^[^=,]+=[^=,]*$`)
	taintItem = regexp.MustCompile(`^[^=,:]+(=[^=,:]*)?:(NoSchedule|PreferNoSchedule|NoExecute)$`)
)

// Invariant 4 of the contract: the value formats. cpu, memory and ephemeral-disk parse as a
// resource.Quantity, the bounds as integers, labels are k=v and taints k=v:Effect, both sorted.
func TestInvariant4_ValueFormats(t *testing.T) {
	for _, tc := range goldenInputs {
		t.Run(tc.name, func(t *testing.T) {
			got := Annotations(tc.in).Annotations

			for _, key := range []string{MinSizeAnnotation, MaxSizeAnnotation} {
				_, err := strconv.Atoi(got[key])
				assert.NoError(t, err, "%s = %q", key, got[key])
			}
			for _, key := range []string{CPUAnnotation, MemoryAnnotation, EphemeralDiskAnnotation} {
				if value, ok := got[key]; ok {
					_, err := resource.ParseQuantity(value)
					assert.NoError(t, err, "%s = %q", key, value)
				}
			}
			if value, ok := got[LabelsAnnotation]; ok {
				items := strings.Split(value, ",")
				assert.IsNonDecreasing(t, items, "labels must be sorted")
				for _, item := range items {
					assert.Regexp(t, labelPair, item)
				}
			}
			if value, ok := got[TaintsAnnotation]; ok {
				items := strings.Split(value, ",")
				assert.IsNonDecreasing(t, items, "taints must be sorted")
				for _, item := range items {
					assert.Regexp(t, taintItem, item)
				}
			}
		})
	}

	assert.Equal(t, "a=1,b=", TemplateLabels(map[string]string{"b": "", "a": "1"}))
	assert.Equal(t, "", TemplateLabels(nil))
	assert.Equal(t, "a:NoExecute,b=2:NoSchedule", TemplateTaints([]corev1.Taint{
		{Key: "b", Value: "2", Effect: corev1.TaintEffectNoSchedule},
		{Key: "a", Effect: corev1.TaintEffectNoExecute},
	}))
	assert.Equal(t, "", TemplateTaints(nil))
}

// Invariant 5 of the contract: every group that can hold a node gets a template node, whether it
// scales from zero or not, and a group that cannot get one is reported instead of silently written.
func TestInvariant5_CapacityForFixedGroups(t *testing.T) {
	cases := []struct {
		name            string
		min, max        int32
		capacity        *capacity.InstanceType
		wantCapacity    bool
		capacityMissing bool
	}{
		{name: "scale from zero", min: 0, max: 2, capacity: instanceType("2", "4Gi"), wantCapacity: true},
		{name: "fixed size", min: 3, max: 3, capacity: instanceType("2", "4Gi"), wantCapacity: true},
		{name: "min above zero", min: 1, max: 3, capacity: instanceType("2", "4Gi"), wantCapacity: true},
		{name: "scale from zero without capacity", min: 0, max: 2, capacityMissing: true},
		{name: "min above zero without capacity", min: 1, max: 3, capacityMissing: true},
		{name: "a group that holds no node needs none", min: 0, max: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Annotations(NodeGroupInput{MinReplicas: tc.min, MaxReplicas: tc.max, Capacity: tc.capacity})

			assert.Equal(t, tc.capacityMissing, got.CapacityMissing)
			for _, key := range []string{CPUAnnotation, MemoryAnnotation} {
				_, ok := got.Annotations[key]
				assert.Equal(t, tc.wantCapacity, ok, key)
			}
			assert.Equal(t, strconv.Itoa(int(tc.min)), got.Annotations[MinSizeAnnotation])
			assert.Equal(t, strconv.Itoa(int(tc.max)), got.Annotations[MaxSizeAnnotation])
		})
	}

	t.Run("ephemeral-disk only with a known boot disk", func(t *testing.T) {
		got := Annotations(NodeGroupInput{MinReplicas: 1, MaxReplicas: 2, Capacity: instanceType("2", "4Gi")})
		assert.NotContains(t, got.Annotations, EphemeralDiskAnnotation)
		assert.False(t, got.CapacityMissing, "an unknown boot disk is not a missing capacity")
	})
}
