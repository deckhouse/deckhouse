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

package conditions

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	v1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
)

type NodeType = v1.NodeType

const (
	NodeTypeCloudEphemeral = v1.NodeTypeCloudEphemeral
	NodeTypeCloudPermanent = v1.NodeTypeCloudPermanent
	NodeTypeCloudStatic    = v1.NodeTypeCloudStatic
	NodeTypeStatic         = v1.NodeTypeStatic
)

type ConditionStatus string

const (
	ConditionTrue  ConditionStatus = "True"
	ConditionFalse ConditionStatus = "False"
)

type NodeGroupConditionType string

const (
	NodeGroupConditionTypeReady                        NodeGroupConditionType = "Ready"
	NodeGroupConditionTypeUpdating                     NodeGroupConditionType = "Updating"
	NodeGroupConditionTypeWaitingForDisruptiveApproval NodeGroupConditionType = "WaitingForDisruptiveApproval"
	NodeGroupConditionTypeError                        NodeGroupConditionType = "Error"
	NodeGroupConditionTypeScaling                      NodeGroupConditionType = "Scaling"
	NodeGroupConditionTypeFrozen                       NodeGroupConditionType = "Frozen"
)

// Warning is a finding that leaves the NodeGroup working: what it reports degrades the group, but
// nothing is withheld because of it. It is published in the message of the Error condition, which
// stays False unless there is an error too.
//
// The NodeGroup CRD keeps no reason on its conditions, so the reason leads the message instead.
type Warning struct {
	Reason  string
	Message string
}

func (w Warning) String() string {
	return w.Reason + ": " + w.Message
}

// ReasonCapacityMissing is a Cluster API NodeGroup whose node capacity did not resolve and that does
// not scale from zero: its MachineDeployments are created without the capacity annotations, so
// cluster-autoscaler has no template node for it. One that scales from zero is an error instead
// (check #3 in derived_status) and gets no MachineDeployment at all.
const ReasonCapacityMissing = "CapacityMissing"

type NodeGroupCondition struct {
	Type               NodeGroupConditionType
	Status             ConditionStatus
	Message            string
	LastTransitionTime metav1.Time
}

func (in *NodeGroupCondition) DeepCopy() *NodeGroupCondition {
	if in == nil {
		return nil
	}
	out := new(NodeGroupCondition)
	*out = *in
	return out
}
