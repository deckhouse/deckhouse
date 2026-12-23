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

// Package guard is the negative fixture of TestNoAutoscalerLiteralsOutsidePackage: every line
// marked "guard: caught" must be reported, and nothing else in this folder may be.
package guard

import (
	"fmt"

	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"

	capiv1beta2 "github.com/deckhouse/node-controller/api/cluster.x-k8s.io/v1beta2"
	"github.com/deckhouse/node-controller/internal/clusterautoscaler"
	autoscalercapi "github.com/deckhouse/node-controller/internal/clusterautoscaler/capi"
)

// A comment may name cluster-autoscaler.kubernetes.io/scale-down-disabled: it is not a value.

// The idiomatic way around a package constant: upstream exports the same key.
func upstream() map[string]string {
	return map[string]string{clusterv1.AutoscalerMinSizeAnnotation: "0"} // guard: caught
}

// The copy of the Cluster API types in this module is left out of the guard; its constants are not:
// a use is reported like the upstream one, and so is the value they hold, spelled anywhere else.
func copiedUpstream() []string {
	return []string{
		capiv1beta2.AutoscalerMaxSizeAnnotation,                       // guard: caught
		"cluster.x-k8s.io/cluster-api-autoscaler-node-group-max-size", // guard: caught
	}
}

// No half of it matches on its own; the constant it folds to does.
func concatenated() string {
	return "capacity.cluster-" + "autoscaler.kubernetes.io/cpu" // guard: caught
}

// A copy of a package constant under a local name is a second spelling all the same.
const localTaint = clusterautoscaler.ToBeDeletedTaint

func aliased(key string) bool {
	return key == localTaint // guard: caught
}

func sprintf(resource string) string {
	return fmt.Sprintf("capacity.cluster-autoscaler.kubernetes.io/%s", resource) // guard: caught
}

func plain() string {
	return "DeletionCandidateOfClusterAutoscaler" // guard: caught
}

// The package constants themselves, and expressions built on them at run time, are what
// node-controller is meant to write.
func allowed(resource string) []string {
	return []string{
		clusterautoscaler.ScaleDownDisabledAnnotation,
		autoscalercapi.MinSizeAnnotation,
		autoscalercapi.CPUAnnotation + resource[:0],
	}
}

var _ = []any{upstream, copiedUpstream, concatenated, aliased, sprintf, plain, allowed}
