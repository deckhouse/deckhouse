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

// Package clusterautoscaler holds what cluster-autoscaler reads from the objects node-controller
// writes: annotation and taint keys, their value formats, the namespace and the capacity of a
// template node. node-controller decides when to write them; how they are spelled lives here and
// nowhere else in the module, and contract_test.go fails on a copy anywhere outside this folder.
//
// capi/ and mcm/ format the MachineDeployment annotations of each engine, capacity/ resolves the
// size of a template node from an InstanceClass. See README.md for the contract, the invariants and
// the tests that hold them.
package clusterautoscaler

const (
	// Namespace is where cluster-autoscaler looks for the MachineDeployments it scales, on both
	// engines. node-controller keeps its own common.MachineNamespace; contract_test.go holds the two
	// equal.
	Namespace = "d8-cloud-instance-manager"

	// ToBeDeletedTaint is the taint cluster-autoscaler puts on a node it has decided to remove,
	// before it drains it.
	ToBeDeletedTaint = "ToBeDeletedByClusterAutoscaler"

	// ScaleDownDisabledAnnotation on a Node keeps cluster-autoscaler from ever choosing it for
	// scale-down.
	ScaleDownDisabledAnnotation = "cluster-autoscaler.kubernetes.io/scale-down-disabled"

	// ExpendablePodsPriorityCutoff is --expendable-pods-priority-cutoff of the cluster-autoscaler
	// Deployments (templates/cluster-autoscaler/deployment.yaml): a pending pod of a lower priority
	// never makes the autoscaler add a node.
	ExpendablePodsPriorityCutoff = -10

	// StandbyPriorityClassValue is the priority of the standby placeholder pods
	// (modules/002-deckhouse/templates/priority-class/standby.yaml). It must stay above the cutoff:
	// an expendable placeholder reserves no node.
	StandbyPriorityClassValue = -1
)
