// Copyright 2026 Flant JSC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package api

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// NodeType identifies the NodeGroup provisioning model.
type NodeType string

const (
	// NodeTypeCloudPermanent marks a permanently provisioned cloud NodeGroup.
	NodeTypeCloudPermanent NodeType = "CloudPermanent"
	// NodeTypeCloudEphemeral marks an autoscaled cloud NodeGroup.
	NodeTypeCloudEphemeral NodeType = "CloudEphemeral"
	// NodeTypeStatic marks a NodeGroup of manually provisioned nodes.
	NodeTypeStatic NodeType = "Static"
)

// NodeGroup is a typed view of the deckhouse.io NodeGroup resource.
//
// Design note: we use a lightweight typed wrapper here instead of importing
// the canonical NodeGroup from modules/040-node-manager/images/node-controller/src/api/deckhouse.io/v1
// because that type is a 598-line kubebuilder type with CRI/chaos/conversion/
// deepcopy fields and lives in a deeply nested image go.mod. This wrapper
// exposes only the fields relevant to cloud-provider validation
// (NodeType, CloudInstances.ClassReference) plus NodeTemplate, which the PCC-to-ModuleConfig
// migrations project from the legacy provider cluster configuration.
type NodeGroup struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec NodeGroupSpec `json:"spec,omitempty"`
}

// NodeGroupSpec holds NodeGroup parameters relevant to cloud-provider validation.
type NodeGroupSpec struct {
	NodeType       NodeType        `json:"nodeType,omitempty"`
	CloudInstances *CloudInstances `json:"cloudInstances,omitempty"`
	NodeTemplate   *NodeTemplate   `json:"nodeTemplate,omitempty"`
}

// NodeTemplate holds the Node object parameters a NodeGroup applies once a node registers.
type NodeTemplate struct {
	Labels      map[string]string `json:"labels,omitempty"`
	Annotations map[string]string `json:"annotations,omitempty"`
	Taints      []Taint           `json:"taints,omitempty"`
}

// Taint is a typed view of the Node taint, carrying the three fields a provider cluster
// configuration is allowed to declare. Like the rest of this package it deliberately avoids the
// canonical corev1 type, whose remaining fields (TimeAdded) have no meaning here.
type Taint struct {
	Effect string `json:"effect,omitempty"`
	Key    string `json:"key,omitempty"`
	Value  string `json:"value,omitempty"`
}

// CloudInstances describes cloud instance provisioning settings for a NodeGroup.
type CloudInstances struct {
	ClassReference *ClassReference `json:"classReference,omitempty"`
	MaxPerZone     int             `json:"maxPerZone,omitempty"`
	MinPerZone     int             `json:"minPerZone,omitempty"`
	Zones          []string        `json:"zones,omitempty"`
}

// ClassReference points a NodeGroup to an InstanceClass resource.
type ClassReference struct {
	Kind string `json:"kind,omitempty"`
	Name string `json:"name,omitempty"`
}
