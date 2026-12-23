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

// Package mcm formats what the mcm provider of cluster-autoscaler reads from a
// machine.sapcloud.io MachineDeployment. The provider finds its node groups through --nodes, not
// through annotations; these describe the template node of a group that scales from zero.
package mcm

import (
	"github.com/deckhouse/node-controller/internal/clusterautoscaler/capacity"
)

// The keys the mcm provider reads (gardener autoscaler, cloudprovider/mcm).
const (
	ScaleFromZeroAnnotation = "cluster-autoscaler.kubernetes.io/scale-from-zero"
	NodeRegionAnnotation    = "cluster-autoscaler.kubernetes.io/node-region"
	NodeZoneAnnotation      = "cluster-autoscaler.kubernetes.io/node-zone"
	NodeCPUAnnotation       = "cluster-autoscaler.kubernetes.io/node-cpu"
	NodeMemoryAnnotation    = "cluster-autoscaler.kubernetes.io/node-memory"
)

// Annotations returns the template-node annotations of one zone's MCM MachineDeployment, nil
// without a capacity. Whether a group gets them at all — today only the groups that scale from
// zero — is the caller's decision.
func Annotations(zone, region string, nodeCapacity *capacity.InstanceType) map[string]string {
	if nodeCapacity == nil {
		return nil
	}
	return map[string]string{
		ScaleFromZeroAnnotation: "true",
		NodeRegionAnnotation:    region,
		NodeCPUAnnotation:       nodeCapacity.CPU.String(),
		NodeMemoryAnnotation:    nodeCapacity.Memory.String(),
		NodeZoneAnnotation:      zone,
	}
}
