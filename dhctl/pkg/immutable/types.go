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

// Package immutable builds the cloud-init payloads that boot control-plane
// nodes on the immutable Deckhouse Engine OS (no sshd, no bashible). No cluster key travels
// in a payload: the node generates the PKI; dhctl gets kubeconfig via handoff.go.
package immutable

// objectMeta is the metadata dhctl emits for the payload documents. Only the
// fields the agent reads are rendered: a full metav1.objectMeta would add a
// "creationTimestamp: null" line for nothing.
type objectMeta struct {
	Name   string            `json:"name"`
	Labels map[string]string `json:"labels,omitempty"`
}

// nodeConfig is the document written to /config/nodeconfig.yaml.
type nodeConfig struct {
	APIVersion string     `json:"apiVersion"`
	Kind       string     `json:"kind"`
	Metadata   objectMeta `json:"metadata"`
	Spec       nodeSpec   `json:"spec"`
}

// osImage names the image the node must run. Mirrors the agent contract —
// internal/config/types.go in the nodelet repository — and the initramfs one,
// images/init/src/0.1/nodeconfig.go: both parse this document, and a shape they
// disagree with fails the parse and drops the node into an emergency shell.
type osImage struct {
	Digest string `json:"digest"`
}

// nodeSpec carries only the fields dhctl emits. The contract lives in the
// agent's own type, which has more; anything absent here keeps its default on
// the node.
type nodeSpec struct {
	// SystemType is required by the schema, which has no default for it.
	SystemType         string           `json:"systemType"`
	NodeName           string           `json:"nodeName"`
	OSImage            *osImage         `json:"osImage,omitempty"`
	Storage            storage          `json:"storage,omitempty"`
	Extensions         []extension      `json:"extensions,omitempty"`
	Kernel             kernel           `json:"kernel,omitempty"`
	Network            network          `json:"network,omitempty"`
	Kubelet            kubelet          `json:"kubelet,omitempty"`
	ContainerRuntime   containerRuntime `json:"containerRuntime,omitzero"`
	APIServerEndpoints []string         `json:"apiServerEndpoints,omitempty"`
	// InternalNetworkCIDRs are the networks the cluster reaches its nodes on.
	// The node resolves its own cluster address against them when no interface
	// carries the cluster mark.
	InternalNetworkCIDRs []string      `json:"internalNetworkCIDRs,omitempty"`
	UpdatePolicy         updatePolicy  `json:"updatePolicy,omitempty"`
	Registry             *registrySpec `json:"registry,omitempty"`
	StaticPods           []staticPod   `json:"staticPods,omitempty"`
	// StatusToken is the bearer the node's maintenance server asks for on
	// /status. Minted per document: it authorises reading progress, nothing else.
	StatusToken string `json:"statusToken,omitempty"`
}

// storage is what the node is told about its disks. Neither disk is named by
// path — the document is rendered before the machine exists — so each is
// described by attributes matched against what the machine actually has.
type storage struct {
	// DiskSelector names the disk the OS is installed onto. Read by the
	// initramfs; the agent parses the same document and would reject an
	// unknown field, so this has to match the NodeConfig CRD exactly.
	DiskSelector *diskSelector `json:"diskSelector,omitempty"`
	Mounts       []mount       `json:"mounts,omitempty"`
	// Device names the disk by path, for a machine the operator knows better
	// than any selector describes.
	Device string `json:"device,omitempty"`
}

// diskSelector picks a whole disk by its attributes. The fields mirror the
// NodeConfig CRD: the initramfs matches them, and a field it does not know
// fails the parse and drops the node into an emergency shell.
type diskSelector struct {
	Size       string `json:"size,omitempty"`
	Type       string `json:"type,omitempty"`
	Rotational *bool  `json:"rotational,omitempty"`
	Model      string `json:"model,omitempty"`
	Serial     string `json:"serial,omitempty"`
	WWID       string `json:"wwid,omitempty"`
	Name       string `json:"name,omitempty"`
	BusPath    string `json:"busPath,omitempty"`
}

// mount is one filesystem the node puts in place before kubelet starts.
type mount struct {
	Name              string             `json:"name"`
	PartitionSelector *partitionSelector `json:"partitionSelector,omitempty"`
	// BindTo is the path the filesystem is mounted at, when it is not the node's
	// to choose: /var/lib/etcd is what the etcd static pod carries as a hostPath.
	BindTo string `json:"bindTo,omitempty"`
	// Mode is the mode of the filesystem root, octal. A freshly made ext4 has its
	// root at 0755, which is a mode etcd refuses to start on.
	Mode string `json:"mode,omitempty"`
	// Device names the partition by path, the alternative to PartitionSelector
	// for an operator who knows the machine. Filesystem is what to create on it
	// when it is empty.
	Device     string `json:"device,omitempty"`
	Directory  string `json:"directory,omitempty"`
	Filesystem string `json:"filesystem,omitempty"`
}

// partitionSelector names a device by what it looks like rather than by path.
// The whole set of the NodeConfig CRD: an operator writes these, and a field
// missing here refuses their document instead of reaching the node.
type partitionSelector struct {
	Name      string `json:"name,omitempty"`
	UUID      string `json:"uuid,omitempty"`
	Label     string `json:"label,omitempty"`
	FSType    string `json:"fsType,omitempty"`
	PartUUID  string `json:"partUUID,omitempty"`
	PartLabel string `json:"partLabel,omitempty"`
	Size      string `json:"size,omitempty"`
	// Blank makes whole disks selectable, and only the ones carrying nothing.
	Blank bool `json:"blank,omitempty"`
}

// registrySpec is the node's own path to the registry: it pulls the control-plane
// images and the system extensions directly, without the in-cluster
// registry-packages-proxy that does not exist yet during bootstrap.
type registrySpec struct {
	Address  string `json:"address"`
	Path     string `json:"path"`
	Scheme   string `json:"scheme,omitempty"`
	CABundle string `json:"caBundle,omitempty"`
	// Auth holds the raw user:password; JSON carries it base64-encoded.
	Auth []byte `json:"auth,omitempty"`
}

// extension is a signed verity sysext merged onto the read-only root. A platform
// extension names no repository and no requestedBy.
type extension struct {
	Name   string `json:"name"`
	Digest string `json:"digest"`
}

// kernel holds sysctl settings applied before kubelet starts.
type kernel struct {
	Sysctl map[string]string `json:"sysctl,omitempty"`
}

// network holds the interfaces the node brings up. No ntp:
// node-controller fills it on master nodes from the chrony module settings once
// the cluster is up, so the first boot of a master steps no clock.
type network struct {
	Interfaces []networkInterface `json:"interfaces,omitempty"`
	// DNS is never rendered, only carried from an operator's document:
	// a static address is unusable without resolvers.
	DNS *dns `json:"dns,omitempty"`
}

type dns struct {
	Servers []string `json:"servers,omitempty"`
	Search  []string `json:"search,omitempty"`
}

type route struct {
	Name     string   `json:"name,omitempty"`
	Networks []string `json:"networks,omitempty"`
	Gateway  string   `json:"gateway,omitempty"`
	Metric   *uint32  `json:"metric,omitempty"`
}

type networkInterface struct {
	Name      string        `json:"name"`
	Match     *networkMatch `json:"match,omitempty"`
	Bond      *networkBond  `json:"bond,omitempty"`
	VLAN      *networkVLAN  `json:"vlan,omitempty"`
	MTU       *int32        `json:"mtu,omitempty"`
	DHCP      bool          `json:"dhcp"`
	DHCP4     bool          `json:"dhcp4,omitempty"`
	DHCP6     bool          `json:"dhcp6,omitempty"`
	AcceptRA  *bool         `json:"acceptRA,omitempty"`
	Addresses []string      `json:"addresses,omitempty"`
	Gateway   string        `json:"gateway,omitempty"`
	// Cluster marks the interface the cluster reaches this node on: kubelet
	// registers under its address and the node's PKI is issued for it. At most
	// one interface carries it.
	Cluster bool    `json:"cluster,omitempty"`
	Routes  []route `json:"routes,omitempty"`
}

type networkMatch struct {
	PermanentMACAddress string `json:"permanentMACAddress"`
}

type networkBond struct {
	Mode               string   `json:"mode"`
	Members            []string `json:"members"`
	LACPRate           string   `json:"lacpRate,omitempty"`
	TransmitHashPolicy string   `json:"transmitHashPolicy,omitempty"`
	MIIMonitorInterval string   `json:"miiMonitorInterval,omitempty"`
	MinLinks           int32    `json:"minLinks,omitempty"`
	Primary            string   `json:"primary,omitempty"`
}

type networkVLAN struct {
	ID   int32  `json:"id"`
	Link string `json:"link"`
}

type kubelet struct {
	ClusterDomain string   `json:"clusterDomain,omitempty"`
	ClusterDNS    []string `json:"clusterDNS,omitempty"`
	MaxPods       int      `json:"maxPods,omitempty"`
	// KubernetesVersion decides kubelet's feature gates on the node.
	KubernetesVersion     string            `json:"kubernetesVersion,omitempty"`
	ExternalCloudProvider bool              `json:"externalCloudProvider,omitempty"`
	NodeLabels            map[string]string `json:"nodeLabels,omitempty"`
	// ServerTLSBootstrap is a pointer so that the explicit "false" the first
	// master needs survives marshalling: nobody can approve its serving CSR
	// until Deckhouse is installed.
	ServerTLSBootstrap  *bool                `json:"serverTLSBootstrap,omitempty"`
	ResourceReservation *resourceReservation `json:"resourceReservation,omitempty"`
	// ClusterCABundle (cluster CA, PEM) and BootstrapToken are empty for the first
	// master and required for joining nodes. A non-empty ClusterCABundle also marks
	// a join payload: the node refuses to bootstrap a new cluster with one.
	ClusterCABundle string `json:"clusterCABundle,omitempty"`
	BootstrapToken  string `json:"bootstrapToken,omitempty"`
}

// resourceReservation controls how much of the node is kept for the system.
type resourceReservation struct {
	Mode string `json:"mode"`
}

// containerRuntime configures containerd.
type containerRuntime struct {
	SandboxImage string `json:"sandboxImage,omitempty"`
	// RegistryConfigOwner says who writes containerd's registry.d: nodelet when
	// unset (from spec.registry), or RegistryAgent, a static pod in spec.staticPods.
	RegistryConfigOwner string `json:"registryConfigOwner,omitempty"`
}

// staticPod is a manifest the node writes for kubelet to run outside the
// scheduler. Name is the manifest file name and the list key.
type staticPod struct {
	Name     string `json:"name"`
	Manifest string `json:"manifest"`
}

type updatePolicy struct {
	Mode string `json:"mode,omitempty"`
}

// controlPlaneConfig is the document written to /config/controlplane.yaml. The
// node generates the cluster PKI, writes the manifests carried here and brings
// its own apiserver up.
type controlPlaneConfig struct {
	APIVersion string           `json:"apiVersion"`
	Kind       string           `json:"kind"`
	Metadata   objectMeta       `json:"metadata"`
	Spec       controlPlaneSpec `json:"spec"`
}

type controlPlaneSpec struct {
	// Bootstrap marks the very first control-plane node: the one that has to
	// create the initial cluster objects nobody else can create yet.
	Bootstrap bool `json:"bootstrap"`
	// Cluster are the cluster-wide inputs behind the certificate SANs. Only what
	// the node still decides for itself is here: everything the components are
	// started with has already been rendered into Manifests.
	Cluster clusterParamsSpec `json:"cluster"`
	// Manifests are the static pods, rendered, in the order they must be
	// written. The node writes them as they are, with its own address in place
	// of nodeAddressPlaceholder.
	Manifests []renderedFile `json:"manifests"`
	// ExtraFiles are the files the manifests reference by path — the ones that
	// live in /etc/kubernetes/deckhouse/extra-files.
	ExtraFiles []renderedFile `json:"extraFiles,omitempty"`
	// handoff is the one-shot channel dhctl collects the admin kubeconfig
	// through once the node has a control plane.
	Handoff handoff `json:"handoff"`
}

// renderedFile is one file the node writes without reading it.
type renderedFile struct {
	// Name is the file name, not a path: the directory is the node's to choose.
	Name    string `json:"name"`
	Content string `json:"content"`
}

// clusterParamsSpec are the cluster-wide settings the node needs to issue its
// own certificates.
type clusterParamsSpec struct {
	ClusterDomain     string `json:"clusterDomain"`
	ServiceSubnetCIDR string `json:"serviceSubnetCIDR"`
	// EncryptionAlgorithm is empty when the cluster does not pin one; the node
	// then falls back to the PKI library default.
	EncryptionAlgorithm string `json:"encryptionAlgorithm"`
	// CertSANs are the extra names and addresses the apiserver certificate has
	// to cover, the same list control-plane-manager keeps under the "cert-sans"
	// key of its config secret.
	CertSANs []string `json:"certSANs,omitempty"`
}

// handoff is the TLS material and the bearer token of the one-shot endpoint the
// node serves the admin kubeconfig on. The key protects one read of one file
// and is worthless after bootstrap; no cluster key travels in this document.
type handoff struct {
	Token      string `json:"token"`
	ServerCert string `json:"serverCert"`
	ServerKey  string `json:"serverKey"`
	// ClientCSR is the installer's request for a cluster client certificate.
	// The node signs it with the cluster CA; only the public certificate comes
	// back, while the private key never leaves the installer.
	ClientCSR string `json:"clientCSR"`
}
