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

// Package clusterautoscaler is the hooks' copy of the cluster-autoscaler contract: how the
// node-manager hooks name, in the cluster-autoscaler arguments and in the priority expander
// configuration, the MachineDeployments node-controller lists in NodeGroup status.
//
// The hooks do not import node-controller, which is a separate Go module, so the contract exists
// twice. The source is docs/internal/CLUSTER_AUTOSCALER_CONTRACT.md
// (https://fox.flant.com/deckhouse/deckhouse/-/merge_requests/494) together with
// images/node-controller/src/internal/clusterautoscaler/{contract.go,testdata/contract.golden.yaml};
// a change here is a change there.
package clusterautoscaler

import (
	"fmt"
	"regexp"
	"time"
)

const (
	// Namespace is where node-controller creates the MachineDeployments of both engines and where
	// cluster-autoscaler looks for them.
	Namespace = "d8-cloud-instance-manager"

	// mcmNodesArgFormat is --nodes=<min>:<max>:<namespace>.<MachineDeployment> of the mcm provider.
	mcmNodesArgFormat = "--nodes=%d:%d:" + Namespace + ".%s"

	// capiPriorityPatternFormat matches the node group ID of the clusterapi provider,
	// <kind>/<namespace>/<name> of the MachineDeployment.
	capiPriorityPatternFormat = "^MachineDeployment/" + Namespace + "/%s$"

	// mcmPriorityPatternFormat matches the node group ID of the mcm provider: the bare
	// MachineDeployment name, the provider cuts the namespace off the --nodes argument.
	mcmPriorityPatternFormat = "^%s$"

	// ExpendablePodsPriorityCutoff is --expendable-pods-priority-cutoff of the cluster-autoscaler
	// Deployments (templates/cluster-autoscaler/deployment.yaml): a pending pod of a lower priority
	// never makes the autoscaler add a node.
	ExpendablePodsPriorityCutoff = -10

	// StandbyPriorityClassValue is the priority of the standby placeholder pods
	// (modules/002-deckhouse/templates/priority-class/standby.yaml). It stays above the cutoff, so
	// a pending placeholder does make the autoscaler add a node.
	StandbyPriorityClassValue = -1
	// MaxNodeStartupTime is how long cluster-autoscaler waits for a registered Node to become Ready:
	// a NotReady Node younger than this is still starting, older is unready. It is the default of
	// --max-node-startup-time (a constant before 1.35); templates/cluster-autoscaler/deployment.yaml
	// sets neither it nor --max-node-provision-time, so a change that sets one has to change this
	// constant and the contract golden. The standby cap counts a NotReady Node younger than this as
	// the room its holder waits for.
	MaxNodeStartupTime = 15 * time.Minute
)

// MCMNodesArg returns the --nodes argument of the mcm cluster-autoscaler for one MachineDeployment.
// The mcm provider knows only the node groups named in these arguments.
func MCMNodesArg(minPerZone, maxPerZone int32, mdName string) string {
	return fmt.Sprintf(mcmNodesArgFormat, minPerZone, maxPerZone, mdName)
}

// CAPIPriorityPattern returns the priority expander regexp that matches the node group of one
// CAPI MachineDeployment and nothing else.
func CAPIPriorityPattern(mdName string) string {
	return fmt.Sprintf(capiPriorityPatternFormat, regexp.QuoteMeta(mdName))
}

// MCMPriorityPattern returns the priority expander regexp that matches the node group of one
// MCM MachineDeployment and nothing else.
func MCMPriorityPattern(mdName string) string {
	return fmt.Sprintf(mcmPriorityPatternFormat, regexp.QuoteMeta(mdName))
}
