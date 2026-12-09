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
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// NOTE: json tags are required. Any new fields you add must have json tags for the fields to be serialized.

// AvailableObject is one granted name available in a project, optionally the project default.
type AvailableObject struct {
	// Name is the granted object name available in the project.
	// +required
	Name string `json:"name"`

	// Default is true for the per-project default name. No entry carries it when the project has no
	// usable default, which is a normal state -- see the Default field of the status.
	// +optional
	Default bool `json:"default,omitempty"`

	// Fields holds the values of the catalogFields the GrantableClusterResourceDefinition declares, read
	// from the granted object, keyed by field name. A field whose value is absent is left out, and no
	// entry has any when the JSON of the whole available list with them would exceed 512 KiB.
	// +optional
	// +mapType=atomic
	Fields map[string]apiextensionsv1.JSON `json:"fields,omitempty"`
}

// AvailableClusterResourceStatus is the per-project catalog for one GrantableClusterResourceDefinition: the
// allowed names and the default.
type AvailableClusterResourceStatus struct {
	// GrantedResource is the API group and kind of the granted resource, copied from
	// spec.grantedResource of the GrantableClusterResourceDefinition. Absent for a value-backed
	// definition. The same group and kind are on the object as the labels GrantedGroupLabel and
	// GrantedKindLabel (see the naming package), so the catalogs can be selected by them.
	// +optional
	GrantedResource *GrantedResource `json:"grantedResource,omitempty"`

	// GrantedResourceKind is the kind of the granted resource. Kept for compatibility and for the
	// Kind column of kubectl; GrantedResource carries the kind together with its API group.
	// +optional
	GrantedResourceKind string `json:"grantedResourceKind,omitempty"`

	// Available lists the granted names available in this project, with the default flagged.
	//
	// The list is atomic: the controller writes it whole, and its managed fields then hold one entry
	// for the list instead of one per name, which would store every name a second time and shrink the
	// number of names the object fits in the etcd request limit by half or more.
	// +listType=atomic
	// +optional
	Available []AvailableObject `json:"available"`

	// Default is the per-project default name used when the referencing field is left empty (or
	// carries a value not available to the project).
	//
	// Empty when the project has no usable default. That is a normal state, not a failure: the grant
	// policy sets no default and the registration has no defaultFrom; or the resource is value-backed,
	// which defaultFrom does not apply to; or defaultFrom is set but no object carries its
	// annotation set to "true"; or a default is set that this project may not use, and it is
	// dropped so defaulting never fills in a value validation would reject.
	// +optional
	Default string `json:"default,omitempty"`

	// AvailableCount is the number of available names. It is the column value, because the full list
	// can be long (e.g. dozens of cluster roles) and would break the table; get the names from
	// Available (status.available[*].name).
	// +optional
	AvailableCount int `json:"availableCount"`

	// ObservedGeneration is the controller generation that produced this status.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,shortName=available
// +kubebuilder:printcolumn:name="Kind",type=string,JSONPath=`.status.grantedResourceKind`
// +kubebuilder:printcolumn:name="Group",type=string,JSONPath=`.status.grantedResource.apiGroup`,priority=1
// +kubebuilder:printcolumn:name="Default",type=string,JSONPath=`.status.default`
// +kubebuilder:printcolumn:name="Available",type=integer,JSONPath=`.status.availableCount`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// AvailableClusterResource is the per-project, controller-owned catalog (discovery only) for one
// GrantableClusterResourceDefinition. metadata.name equals the grantable resource name.
type AvailableClusterResource struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata.
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// status defines the observed catalog for this project.
	// +optional
	Status AvailableClusterResourceStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// AvailableClusterResourceList contains a list of AvailableClusterResource.
type AvailableClusterResourceList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []AvailableClusterResource `json:"items"`
}

func init() {
	SchemeBuilder.Register(&AvailableClusterResource{}, &AvailableClusterResourceList{})
}
