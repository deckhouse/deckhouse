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

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

const (
	NodeGroupOperationNodeGroupField           = "spec.nodeGroup"
	NodeGroupOperationUIDLabel                 = "node-manager.deckhouse.io/node-group-operation-uid"
	NodeGroupOperationEngineSnapshotAnnotation = "node-manager.deckhouse.io/engine-release-snapshot"
	NodeGroupOperationFinalizer                = "node-manager.deckhouse.io/node-group-operation"
)

// +kubebuilder:object:root=true
// +kubebuilder:resource:scope=Cluster,shortName=ngop
// +kubebuilder:subresource:status
type NodeGroupOperation struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   NodeGroupOperationSpec   `json:"spec"`
	Status NodeGroupOperationStatus `json:"status,omitempty"`
}

type NodeGroupOperationSpec struct {
	Type          NodeOperationType       `json:"type"`
	NodeGroup     string                  `json:"nodeGroup"`
	MaxConcurrent *int32                  `json:"maxConcurrent,omitempty"`
	Drain         *NodeOperationDrainSpec `json:"drain,omitempty"`
	Cause         string                  `json:"cause,omitempty"`
}

type NodeGroupOperationPhase string

const (
	NodeGroupOperationPhasePending    NodeGroupOperationPhase = "Pending"
	NodeGroupOperationPhaseInProgress NodeGroupOperationPhase = "InProgress"
	NodeGroupOperationPhaseCompleted  NodeGroupOperationPhase = "Completed"
	NodeGroupOperationPhaseFailed     NodeGroupOperationPhase = "Failed"
)

type NodeGroupOperationNodePhase string

const (
	NodeGroupOperationNodePhasePending    NodeGroupOperationNodePhase = "Pending"
	NodeGroupOperationNodePhaseInProgress NodeGroupOperationNodePhase = "InProgress"
	NodeGroupOperationNodePhaseCompleted  NodeGroupOperationNodePhase = "Completed"
	NodeGroupOperationNodePhaseSkipped    NodeGroupOperationNodePhase = "Skipped"
	NodeGroupOperationNodePhaseFailed     NodeGroupOperationNodePhase = "Failed"
	NodeGroupOperationNodePhaseHalted     NodeGroupOperationNodePhase = "Halted"
)

type NodeGroupOperationStatus struct {
	Phase         NodeGroupOperationPhase                `json:"phase,omitempty"`
	Reason        string                                 `json:"reason,omitempty"`
	Message       string                                 `json:"message,omitempty"`
	StartedAt     *metav1.Time                           `json:"startedAt,omitempty"`
	FinishedAt    *metav1.Time                           `json:"finishedAt,omitempty"`
	EngineUpgrade *NodeGroupOperationEngineUpgradeStatus `json:"engineUpgrade,omitempty"`
	Summary       *NodeGroupOperationSummary             `json:"summary,omitempty"`
	Nodes         []NodeGroupOperationNodeStatus         `json:"nodes,omitempty"`
}

type NodeGroupOperationEngineUpgradeStatus struct {
	Version string `json:"version"`
}

type NodeGroupOperationSummary struct {
	Total      int32 `json:"total"`
	Completed  int32 `json:"completed"`
	Skipped    int32 `json:"skipped"`
	InProgress int32 `json:"inProgress"`
	Pending    int32 `json:"pending"`
	Failed     int32 `json:"failed"`
	Halted     int32 `json:"halted"`
}

type NodeGroupOperationNodeStatus struct {
	Name      string                      `json:"name"`
	UID       types.UID                   `json:"uid"`
	Phase     NodeGroupOperationNodePhase `json:"phase"`
	Reason    string                      `json:"reason,omitempty"`
	Message   string                      `json:"message,omitempty"`
	Operation string                      `json:"operation,omitempty"`
}

// +kubebuilder:object:root=true
type NodeGroupOperationList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []NodeGroupOperation `json:"items"`
}

func init() {
	SchemeBuilder.Register(&NodeGroupOperation{}, &NodeGroupOperationList{})
}
