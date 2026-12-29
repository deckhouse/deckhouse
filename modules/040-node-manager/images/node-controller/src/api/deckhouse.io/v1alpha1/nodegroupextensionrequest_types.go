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
)

// NodeGroupExtensionRequest declares a NodeConfig patch applied to every node
// of the selected NodeGroups (or all NodeGroups when nodeGroups is ["*"]).
// +kubebuilder:object:root=true
// +kubebuilder:resource:scope=Cluster,shortName=nger
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name=Phase,jsonPath=.status.phase,type=string
// +kubebuilder:printcolumn:name=Matched,jsonPath=.status.matchedNodes,type=integer
// +kubebuilder:printcolumn:name=Applied,jsonPath=.status.appliedNodes,type=integer
// +kubebuilder:printcolumn:name=Failed,jsonPath=.status.failedNodes,type=integer
// +kubebuilder:printcolumn:name=Age,jsonPath=.metadata.creationTimestamp,type=date
type NodeGroupExtensionRequest struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   NodeGroupExtensionRequestSpec   `json:"spec"`
	Status NodeGroupExtensionRequestStatus `json:"status,omitempty"`
}

// NodeGroupExtensionRequestSpec describes the NodeConfig patch for selected NodeGroups.
type NodeGroupExtensionRequestSpec struct {
	// NodeGroups lists the NodeGroup names this request targets, or ["*"] for all groups.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=64
	// +listType=set
	NodeGroups []string `json:"nodeGroups"`

	// Extensions are system extensions (Engine) or registry packages (GenericOS) to install.
	// +optional
	// +kubebuilder:validation:MaxItems=32
	// +listType=map
	// +listMapKey=name
	Extensions []NodeExtension `json:"extensions,omitempty"`

	// Kernel configures kernel modules and sysctl keys on matching Deckhouse Engine nodes.
	// +optional
	Kernel *ExtensionKernel `json:"kernel,omitempty"`

	// Storage configures directory bind-mounts on matching Deckhouse Engine nodes.
	// +optional
	Storage *ExtensionStorage `json:"storage,omitempty"`

	// Network configures VLAN overlays (without static L3 addresses) on matching Deckhouse Engine nodes.
	// +optional
	Network *GroupExtensionNetwork `json:"network,omitempty"`
}

// NodeGroupExtensionRequestStatus is written by node-controller.
type NodeGroupExtensionRequestStatus struct {
	// ObservedGeneration is the generation of the spec this status reflects.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Phase is Ready, Pending or Degraded.
	// +optional
	Phase string `json:"phase,omitempty"`

	// Conditions are Accepted and Ready.
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// MatchedNodeGroups are the existing NodeGroups matched by spec.nodeGroups.
	// +optional
	MatchedNodeGroups []string `json:"matchedNodeGroups,omitempty"`

	// Counters mirror NodeExtensionRequestStatus for uniform observability.
	MatchedNodes int32 `json:"matchedNodes"`
	AppliedNodes int32 `json:"appliedNodes"`
	PendingNodes int32 `json:"pendingNodes"`
	FailedNodes  int32 `json:"failedNodes"`

	// Nodes lists matched nodes that are not yet applied (Failed/Conflict first, then CleanupPending/Pending), at most MaxStatusNodes.
	// +optional
	Nodes []RequestNodeStatus `json:"nodes,omitempty"`
}

// ExtensionKernel holds kernel modules and sysctl overrides requested by a patch.
type ExtensionKernel struct {
	// Modules are kernel modules to load in the specified order.
	// +optional
	// +listType=map
	// +listMapKey=name
	Modules []KernelModule `json:"modules,omitempty"`

	// Sysctl maps dotted sysctl keys to string values.
	// +optional
	Sysctl map[string]string `json:"sysctl,omitempty"`
}

// ExtensionStorage holds directory bind-mounts requested by a patch.
type ExtensionStorage struct {
	// Mounts are directory bind-mounts from /var onto host target paths.
	// +optional
	// +listType=map
	// +listMapKey=name
	Mounts []ExtensionMountSpec `json:"mounts,omitempty"`
}

// ExtensionMountSpec defines one directory bind-mount entry (block devices are forbidden).
type ExtensionMountSpec struct {
	// Name is the unique DNS label of the mount (at most 16 chars).
	Name string `json:"name"`
	// Directory is the writable source path under /var on the data partition.
	Directory string `json:"directory"`
	// BindTo is the target host path where Directory is bind-mounted.
	BindTo string `json:"bindTo"`
	// Mode is the optional octal directory permission mode (e.g. "0750").
	// +optional
	Mode string `json:"mode,omitempty"`
}

// GroupExtensionNetwork defines VLAN interfaces shared across a NodeGroup (no static IP addresses).
type GroupExtensionNetwork struct {
	// Interfaces are VLAN interfaces overlaid onto machine networking.
	// +optional
	// +listType=map
	// +listMapKey=name
	Interfaces []GroupExtensionNetworkInterface `json:"interfaces,omitempty"`
}

// GroupExtensionNetworkInterface is a group-level VLAN interface without static addresses.
type GroupExtensionNetworkInterface struct {
	// Name is the virtual link name (at most 15 bytes).
	Name string `json:"name"`
	// Type is always VLAN.
	Type string `json:"type"`
	// VLAN specifies the parent machine link and 802.1Q VLAN ID.
	VLAN ExtensionVLAN `json:"vlan"`
	// MTU is the optional MTU in bytes.
	// +optional
	MTU *int32 `json:"mtu,omitempty"`
	// DHCP4 enables DHCPv4 on this VLAN with UseRoutes=no and UseDNS=no.
	// +optional
	DHCP4 bool `json:"dhcp4,omitempty"`
	// Routes are optional non-default static routes on this VLAN.
	// +optional
	Routes []ExtensionRoute `json:"routes,omitempty"`
}

// NodeExtensionNetwork defines VLAN interfaces for a single node (static addresses allowed).
type NodeExtensionNetwork struct {
	// Interfaces are VLAN interfaces overlaid onto this node's networking.
	// +optional
	// +listType=map
	// +listMapKey=name
	Interfaces []NodeExtensionNetworkInterface `json:"interfaces,omitempty"`
}

// NodeExtensionNetworkInterface is a per-node VLAN interface that may specify static CIDR addresses.
type NodeExtensionNetworkInterface struct {
	// Name is the virtual link name (at most 15 bytes).
	Name string `json:"name"`
	// Type is always VLAN.
	Type string `json:"type"`
	// VLAN specifies the parent machine link and 802.1Q VLAN ID.
	VLAN ExtensionVLAN `json:"vlan"`
	// MTU is the optional MTU in bytes.
	// +optional
	MTU *int32 `json:"mtu,omitempty"`
	// DHCP4 enables DHCPv4 on this VLAN with UseRoutes=no and UseDNS=no.
	// +optional
	DHCP4 bool `json:"dhcp4,omitempty"`
	// Addresses are static IPv4 CIDR addresses assigned exclusively to this node.
	// +optional
	Addresses []string `json:"addresses,omitempty"`
	// Routes are optional non-default static routes on this VLAN.
	// +optional
	Routes []ExtensionRoute `json:"routes,omitempty"`
}

// ExtensionVLAN identifies an 802.1Q VLAN interface parent link and tag ID.
type ExtensionVLAN struct {
	// Link is the parent machine interface or bond name.
	Link string `json:"link"`
	// ID is the 802.1Q VLAN tag (1..4094).
	ID int32 `json:"id"`
}

// ExtensionRoute is a static route for an extension VLAN interface.
type ExtensionRoute struct {
	// Name is an optional label for the route.
	// +optional
	Name string `json:"name,omitempty"`
	// Networks are destination CIDRs. An empty list selects the default route
	// for the gateway's address family.
	// +optional
	Networks []string `json:"networks,omitempty"`
	// Gateway is the next-hop IP address.
	Gateway string `json:"gateway"`
	// Metric is the route priority in the routing table (lower values take precedence).
	// +optional
	Metric *uint32 `json:"metric,omitempty"`
}

// NodeGroupExtensionRequestList is a list of NodeGroupExtensionRequest objects.
// +kubebuilder:object:root=true
type NodeGroupExtensionRequestList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []NodeGroupExtensionRequest `json:"items"`
}

func init() {
	SchemeBuilder.Register(&NodeGroupExtensionRequest{}, &NodeGroupExtensionRequestList{})
}
