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

package mcm

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/resource"
	sigsyaml "sigs.k8s.io/yaml"

	"github.com/deckhouse/node-controller/internal/clusterautoscaler/capacity"
)

var updateGoldens = flag.Bool("update-goldens", false, "rewrite the annotation goldens under testdata/annotations")

func instanceType(cpu, memory string) *capacity.InstanceType {
	// The disk must not reach the mcm annotations: the template takes it from the autoscaler patch.
	return &capacity.InstanceType{CPU: resource.MustParse(cpu), Memory: resource.MustParse(memory), BootDisk: resource.MustParse("30Gi")}
}

// Invariant 3 of the contract: the keys cluster-autoscaler reads, pinned by a golden.
func TestInvariant3_AnnotationKeys(t *testing.T) {
	raw, err := sigsyaml.Marshal(Annotations("ru-central1-a", "ru-central1", instanceType("4", "8Gi")))
	require.NoError(t, err)

	path := filepath.Join("testdata", "annotations", "scale-from-zero.yaml")
	if *updateGoldens {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, raw, 0o644))
	}
	golden, err := os.ReadFile(path)
	require.NoError(t, err, "missing golden %s: regenerate with go test ./internal/clusterautoscaler/mcm/ -update-goldens", path)
	assert.Equal(t, string(golden), string(raw))

	for _, key := range []string{ScaleFromZeroAnnotation, NodeRegionAnnotation, NodeZoneAnnotation, NodeCPUAnnotation, NodeMemoryAnnotation} {
		assert.True(t, strings.HasPrefix(key, "cluster-autoscaler.kubernetes.io/"), key)
	}

	assert.Nil(t, Annotations("ru-central1-a", "ru-central1", nil), "no capacity, no template node")
}

// Invariant 4 of the contract: cpu and memory parse as a resource.Quantity.
func TestInvariant4_ValueFormats(t *testing.T) {
	got := Annotations("eu-west-1a", "eu-west-1", instanceType("1500m", "7.5Gi"))
	for _, key := range []string{NodeCPUAnnotation, NodeMemoryAnnotation} {
		_, err := resource.ParseQuantity(got[key])
		assert.NoError(t, err, "%s = %q", key, got[key])
	}
	assert.Equal(t, "true", got[ScaleFromZeroAnnotation])
	assert.Equal(t, "eu-west-1a", got[NodeZoneAnnotation])
	assert.Equal(t, "eu-west-1", got[NodeRegionAnnotation])
}
