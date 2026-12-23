/*
Copyright 2025 Flant JSC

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
	"github.com/Masterminds/semver/v3"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha2"
)

const (
	ApplicationResource = "applications"
	ApplicationKind     = "Application"

	ApplicationFinalizerStatisticRegistered = "application.deckhouse.io/statistic-registered"
)

var (
	ApplicationGVR = schema.GroupVersionResource{
		Group:    SchemeGroupVersion.Group,
		Version:  SchemeGroupVersion.Version,
		Resource: ApplicationResource,
	}
	ApplicationGVK = schema.GroupVersionKind{
		Group:   SchemeGroupVersion.Group,
		Version: SchemeGroupVersion.Version,
		Kind:    ApplicationKind,
	}
)

var _ runtime.Object = (*Application)(nil)

// +genclient
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced
// +kubebuilder:printcolumn:name=Package,type=string,JSONPath=.spec.packageName
// +kubebuilder:printcolumn:name=Version,type=string,JSONPath=.status.currentVersion.version
// +kubebuilder:printcolumn:name=Repository,type=string,JSONPath=.spec.packageRepositoryName,priority=1
// +kubebuilder:printcolumn:name=State,type=string,JSONPath=.status.summary.state
// +kubebuilder:printcolumn:name=Installed,type=string,JSONPath=.status.conditions[?(@.type=='Installed')].status,priority=1
// +kubebuilder:printcolumn:name=Ready,type=string,JSONPath=.status.conditions[?(@.type=='Ready')].status,priority=1
// +kubebuilder:printcolumn:name="Message",type="string",JSONPath=".status.summary.message"
// +kubebuilder:printcolumn:name=Age,type=date,JSONPath=.metadata.creationTimestamp
// +crd-enricher:raw:properties.apiVersion.description="APIVersion defines the versioned schema of this representation of an object.\nServers should convert recognized schemas to the latest internal value, and\nmay reject unrecognized values.\n\nMore info [in the Kubernetes documentation](https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#resources)."
// +crd-enricher:raw:properties.kind.description="Kind is a string value representing the REST resource this object represents.\nServers may infer this from the endpoint the client submits requests to.\nCannot be updated.\nIn CamelCase.\n\nMore info [in the Kubernetes documentation](https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#types-kinds)."
// +crd-enricher:raw:properties.apiVersion.x-doc-skip=true
// +crd-enricher:raw:properties.kind.x-doc-skip=true
// +crd-enricher:raw:properties.metadata.x-doc-skip=true

// +crd-enricher:deckhouse:documentation:examples={apiVersion: deckhouse.io/v1alpha1, kind: Application, metadata: {name: example}, spec: {maintenance: NoResourceReconciliation, packageName: console, packageRepositoryName: deckhouse, packageVersion: v1.0.0, releaseChannel: stable}}
// Application defines an installed application instance in a namespace.
type Application struct {
	metav1.TypeMeta `json:",inline"`
	// Standard object's metadata.
	// More info: https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md#metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// Application configuration.
	Spec ApplicationSpec `json:"spec"`

	// Current state of the application.
	Status ApplicationStatus `json:"status,omitempty"`
}

type ApplicationSpec struct {
	// Name of the application package to install.
	// +crd-enricher:deckhouse:documentation:examples=console
	PackageName string `json:"packageName"`

	// Name of the PackageRepository object where the application package is located.
	// +optional
	// +crd-enricher:deckhouse:documentation:examples=deckhouse
	PackageRepositoryName string `json:"packageRepositoryName,omitempty"`

	// Version of the application package to install.
	// +crd-enricher:deckhouse:documentation:examples=v1.0.0
	PackageVersion string `json:"packageVersion"`

	// Application update settings: update mode and update windows.
	//
	// If this parameter is not specified, the `Manual` [update mode](#application-v1alpha1-spec-update-mode) is used.
	//
	// Update notifications cannot be configured for an application: the [`update.notification`](/modules/deckhouse/configuration.html#parameters-update-notification) settings of the `deckhouse` module are used.
	// +optional
	// +crd-enricher:deckhouse:documentation:examples={mode: Auto, windows: [{from: "8:00", to: "15:00", days: [Tue, Sat]}]}
	Update *ApplicationUpdate `json:"update,omitempty"`

	// Version of the settings schema the settings are written for. Distinct from packageVersion, which selects the application package.
	//
	// Settings of an older version are converted to the latest one the package provides. If not specified, version 1 is used.
	// +kubebuilder:validation:Type=number
	// +optional
	SettingsVersion int `json:"settingsVersion,omitempty"`

	// Configuration application settings.
	// +kubebuilder:pruning:PreserveUnknownFields
	// +optional
	Settings *MappedFields `json:"settings,omitempty"`

	// Application maintenance mode.
	//
	// Supported modes:
	//
	// - `NoResourceReconciliation`: A mode for developing or debugging the application.
	//
	//   In this mode:
	//
	//   - Configuration or hook changes are not reconciled, which prevents resources from being updated automatically.
	//   - Resource monitoring is disabled, which prevents deleted resources from being restored.
	//   - All the application's resources are labeled with `maintenance.deckhouse.io/no-resource-reconciliation`.
	//   - The [`ApplicationIsInMaintenanceMode`](/products/kubernetes-platform/documentation/v1/reference/alerts.html#deckhouse-applicationisinmaintenancemode) alert is triggered.
	// +kubebuilder:validation:Enum=NoResourceReconciliation
	// +optional
	// +crd-enricher:deckhouse:documentation:examples=NoResourceReconciliation
	Maintenance string `json:"maintenance,omitempty"`

	// Resource settings for workloads and managed services deployed by the application.
	//
	// Specified values override the settings provided by the application package. Workloads, containers, and disks not listed in this parameter retain their settings from the package.
	//
	// Each workload or service is identified by a combination of kind (`kind`) and name (`name`). Only one entry is allowed for each combination.
	// +listType=map
	// +listMapKey=kind
	// +listMapKey=name
	// +optional
	ResourceRequests []ApplicationResourceRequest `json:"resourceRequests,omitempty"`
}

// ApplicationUpdate is the update policy of a single application: the mode and the windows. The
// notification and the blocking on alerts are the update settings of the deckhouse module.
type ApplicationUpdate struct {
	// Update mode of the application on its [release channel](#application-v1alpha1-spec-releasechannel).
	//
	// - `AutoPatch`: Automatic update mode for patch versions.
	//
	//   To change a minor version (for example, from `v1.2.*` to `v1.3.*`), confirmation is required.
	//
	//   A patch version update (for example, from `v1.3.1` to `v1.3.2`) is applied taking into account the [update windows](#application-v1alpha1-spec-update-windows), if they are set.
	//
	// - `Auto`: Automatic update mode for all versions.
	//
	//   Minor version updates (for example, from `v1.2.*` to `v1.3.*`) and patch version updates (for example, from `v1.3.1` to `v1.3.2`) are applied taking into account the [update windows](#application-v1alpha1-spec-update-windows), if they are set.
	//
	// - `Manual`: Manual update mode for all versions.
	//
	//   Confirmation is required for updating both minor and patch versions.
	// +kubebuilder:validation:Enum=AutoPatch;Auto;Manual
	// +optional
	// +crd-enricher:deckhouse:documentation:examples=[AutoPatch, Auto, Manual]
	Mode string `json:"mode,omitempty"`

	// List of application update windows.
	// +optional
	Windows []ApplicationUpdateWindow `json:"windows,omitempty"`
}

// Time interval during the day when application updates are allowed.
type ApplicationUpdateWindow struct {
	// Start time of the update window (UTC timezone).
	//
	// Should be earlier than the end time of the update window.
	// +kubebuilder:validation:Pattern=`^(?:\d|[01]\d|2[0-3]):[0-5]\d$`
	// +crd-enricher:deckhouse:documentation:examples="13:00"
	From string `json:"from"`

	// End time of the update window (UTC timezone).
	//
	// Should be later than the start time of the update window.
	// +kubebuilder:validation:Pattern=`^(?:\d|[01]\d|2[0-3]):[0-5]\d$`
	// +crd-enricher:deckhouse:documentation:examples="18:30"
	To string `json:"to"`

	// Days of the week on which the update window is applied.
	//
	// If the parameter is omitted, the update window is applied every day.
	// +kubebuilder:validation:items:Enum=Mon;Tue;Wed;Thu;Fri;Sat;Sun
	// +optional
	Days []string `json:"days,omitempty"`
}

// Resource settings for one workload or managed service.
// For managed services, specify per-instance resources either directly or under `spec.instance`.
// The release must contain exactly one matching service in the managed-services.deckhouse.io group in the application namespace.
// Container, replica and volume claim template settings apply only to workloads.
// +kubebuilder:validation:XValidation:rule="has(self.replicas) ? self.kind in ['Deployment','StatefulSet','ReplicaSet'] : true",message="replicas can only be set for Deployment, StatefulSet and ReplicaSet"
// +kubebuilder:validation:XValidation:rule="has(self.volumeClaimTemplates) ? self.kind == 'StatefulSet' : true",message="volumeClaimTemplates can only be set for StatefulSet"
type ApplicationResourceRequest struct {
	// Workload or managed service kind.
	// +kubebuilder:validation:Enum=Deployment;StatefulSet;DaemonSet;ReplicaSet;Pod;Job;CronJob;Cassandra;Clickhouse;HiveMetastore;Kafka;Memcached;Opensearch;Postgres;Rabbit;Starrocks;Trino;Valkey
	// +crd-enricher:deckhouse:documentation:examples=Deployment
	Kind string `json:"kind"`

	// Exact object name in the rendered application package.
	// +kubebuilder:validation:MinLength=1
	// +crd-enricher:deckhouse:documentation:examples=controller
	Name string `json:"name"`

	// Number of workload replicas.
	//
	// Applies only to workloads that support replica management: Deployment, StatefulSet, and ReplicaSet. Cannot be set together with `minReplicas` or `maxReplicas`.
	//
	// If the application deploys a HorizontalPodAutoscaler for the workload, its `minReplicas` and `maxReplicas` are set to this value, so the number of replicas does not change, and the [`ApplicationHorizontalPodAutoscalerPinned`](/products/kubernetes-platform/documentation/v1/reference/alerts.html#deckhouse-applicationhorizontalpodautoscalerpinned) alert is triggered. To let HorizontalPodAutoscaler scale the workload, set `minReplicas` and `maxReplicas` instead. The value `0` applies only to the workload: HorizontalPodAutoscaler does not scale a workload with no replicas.
	// +kubebuilder:validation:Minimum=0
	// +optional
	// +crd-enricher:deckhouse:documentation:examples=3
	Replicas *int32 `json:"replicas,omitempty"`

	// Minimum number of workload replicas for the HorizontalPodAutoscaler that the application deploys for the workload.
	//
	// Applies only to Deployment, StatefulSet, and ReplicaSet. Set together with `maxReplicas`. Cannot be set together with `replicas`: within the range, the number of replicas is chosen by the HorizontalPodAutoscaler. Cannot be greater than `maxReplicas`.
	//
	// If the application does not deploy a HorizontalPodAutoscaler for the workload, the workload runs `minReplicas` replicas, and the [`ApplicationHorizontalPodAutoscalerMissing`](/products/kubernetes-platform/documentation/v1/reference/alerts.html#deckhouse-applicationhorizontalpodautoscalermissing) alert is triggered.
	// +kubebuilder:validation:Minimum=1
	// +optional
	// +crd-enricher:deckhouse:documentation:examples=2
	MinReplicas *int32 `json:"minReplicas,omitempty"`

	// Maximum number of workload replicas for the HorizontalPodAutoscaler that the application deploys for the workload.
	//
	// Applies only to Deployment, StatefulSet, and ReplicaSet. Set together with `minReplicas`. Cannot be set together with `replicas`: within the range, the number of replicas is chosen by the HorizontalPodAutoscaler.
	//
	// If the application does not deploy a HorizontalPodAutoscaler for the workload, the workload runs `minReplicas` replicas, and the [`ApplicationHorizontalPodAutoscalerMissing`](/products/kubernetes-platform/documentation/v1/reference/alerts.html#deckhouse-applicationhorizontalpodautoscalermissing) alert is triggered.
	// +kubebuilder:validation:Minimum=1
	// +optional
	// +crd-enricher:deckhouse:documentation:examples=10
	MaxReplicas *int32 `json:"maxReplicas,omitempty"`

	// Compute resources of the workload's containers.
	//
	// If the specified container does not exist in the workload, the entry is ignored.
	// +listType=map
	// +listMapKey=name
	// +optional
	Containers []ApplicationContainerResourceRequest `json:"containers,omitempty"`

	// Disk sizes for the StatefulSet's volume claim templates.
	//
	// Applies only to StatefulSet. Each template is identified by its name, the `metadata.name` of an entry in `spec.volumeClaimTemplates`. If the specified template does not exist in the StatefulSet, the entry is ignored.
	//
	// The size cannot be less than the size of the existing disks: a disk can only be expanded. Expanding requires the StorageClass of the disks to allow volume expansion (`allowVolumeExpansion: true`).
	// +listType=map
	// +listMapKey=name
	// +optional
	VolumeClaimTemplates []ApplicationVolumeClaimTemplateResourceRequest `json:"volumeClaimTemplates,omitempty"`

	ApplicationServiceResources `json:",inline"`

	// Alternative to specifying CPU, memory and disk settings directly in this entry.
	// +optional
	Spec *ApplicationServiceSpec `json:"spec,omitempty"`
}

type ApplicationServiceSpec struct {
	// Resources for each instance of the managed service.
	Instance *ApplicationServiceResources `json:"instance"`
}

type ApplicationServiceResources struct {
	// CPU settings per instance. Specify cores, coreFraction or both.
	// +optional
	CPU *ApplicationServiceCPU `json:"cpu,omitempty"`

	// Memory per instance. Changing CPU or memory can restart service pods.
	// +optional
	Memory *ApplicationServiceSize `json:"memory,omitempty"`

	// Disk per instance. The package must define the disk. Removing the override does not shrink it.
	// +optional
	PersistentVolumeClaim *ApplicationServiceSize `json:"persistentVolumeClaim,omitempty"`
}

type ApplicationServiceCPU struct {
	// Number of CPU cores per instance.
	// +kubebuilder:validation:Minimum=1
	// +optional
	Cores *int32 `json:"cores,omitempty"`

	// CPU fraction as an integer percentage, for example "50%".
	// +kubebuilder:validation:Pattern="^(0|[1-9][0-9]?|100)%$"
	// +optional
	CoreFraction *string `json:"coreFraction,omitempty"`
}

type ApplicationServiceSize struct {
	// Positive Kubernetes quantity, for example 8Gi.
	Size resource.Quantity `json:"size"`
}

// Disk size for a single volume claim template of a StatefulSet.
type ApplicationVolumeClaimTemplateResourceRequest struct {
	// Name of the volume claim template in the StatefulSet.
	// +kubebuilder:validation:MinLength=1
	// +crd-enricher:deckhouse:documentation:examples=data
	Name string `json:"name"`

	// Disk size requested from the template for each StatefulSet replica.
	// +crd-enricher:deckhouse:documentation:examples=10Gi
	Storage resource.Quantity `json:"storage"`
}

// Resource settings for a single workload container.
type ApplicationContainerResourceRequest struct {
	// Name of the container inside the workload.
	// +kubebuilder:validation:MinLength=1
	// +crd-enricher:deckhouse:documentation:examples=controller
	Name string `json:"name"`

	// Container resource requests and limits, or the range within which VerticalPodAutoscaler sets the container's requests.
	//
	// Requests and limits use the same format as the `resources` field of a Pod container. Supports `cpu`, `memory`, and `ephemeral-storage`.
	//
	// Specified values are merged with the settings from the application package separately for each resource. For example, if only `memory` is specified, the `cpu` value from the package is retained.
	//
	// Resource requests or limits defined in the package cannot be removed. Their values can only be overridden.
	//
	// If VerticalPodAutoscaler controls the container's `cpu` or `memory`, a request set for that resource remains fixed. If a `cpu` or `memory` limit is set, VPA does not change the container's limits. The [`ApplicationVerticalPodAutoscalerPinned`](/products/kubernetes-platform/documentation/v1/reference/alerts.html#deckhouse-applicationverticalpodautoscalerpinned) alert is triggered if a request or limit is set for a resource controlled by VPA.
	//
	// To let VPA choose requests within a range, set `min` and `max` instead of `cpu` and `memory` requests and limits.
	// +optional
	// +crd-enricher:raw:properties.claims.description="List of resource claims used by the container.\n\nEach entry references a resource claim defined in `pod.spec.resourceClaims`. Requires the `DynamicResourceAllocation` feature gate to be enabled.\n\nThis field is immutable. It can only be set for containers."
	// +crd-enricher:raw:properties.claims.items.description="Resource claim used by the container."
	// +crd-enricher:raw:properties.claims.items.properties.name.description="Name of a ResourceClaim defined in `pod.spec.resourceClaims`.\n\nThe referenced claim makes its resources available to the container."
	// +crd-enricher:raw:properties.claims.items.properties.request.description="Name of a request defined in the referenced resource claim.\n\nIf specified, only the resources allocated for this request are made available to the container. If omitted, all resources allocated for the claim are made available."
	// +crd-enricher:raw:properties.limits.description="Maximum amount of compute resources available to the container."
	// +crd-enricher:raw:properties.requests.description="Minimum amount of compute resources required by the container.\n\nIf this parameter is not specified, the `limits` value is used if explicitly set. Otherwise, the value is implementation-defined.\n\nThe `requests` value cannot exceed `limits`."
	Resources ApplicationContainerResources `json:"resources,omitempty"`
}

// Compute resources of a single workload container.
type ApplicationContainerResources struct {
	corev1.ResourceRequirements `json:",inline"`

	// Lower bound of the container's `cpu` and `memory` requests that VerticalPodAutoscaler sets (`minAllowed` in its policy for the container).
	//
	// Set together with `max` for the same resources. Within the range, the requests are chosen by VPA, so a container with `min` and `max` cannot have `cpu` or `memory` requests or limits. To fix a resource at one value, specify the same value in `min` and `max`.
	//
	// If no VerticalPodAutoscaler of the application sets a resource of the container, for example, because the `vertical-pod-autoscaler` module is disabled, the container gets `min` as the request and `max` as the limit of the resource, and the [`ApplicationVerticalPodAutoscalerMissing`](/products/kubernetes-platform/documentation/v1/reference/alerts.html#deckhouse-applicationverticalpodautoscalermissing) alert is triggered.
	// +optional
	Min *ApplicationContainerResourceBounds `json:"min,omitempty"`

	// Upper bound of the container's `cpu` and `memory` requests that VerticalPodAutoscaler sets (`maxAllowed` in its policy for the container).
	//
	// Set together with `min` for the same resources. Within the range, the requests are chosen by VPA, so a container with `min` and `max` cannot have `cpu` or `memory` requests or limits. A resource bound cannot be less than in `min`.
	//
	// If no VerticalPodAutoscaler of the application sets a resource of the container, for example, because the `vertical-pod-autoscaler` module is disabled, the container gets `min` as the request and `max` as the limit of the resource, and the [`ApplicationVerticalPodAutoscalerMissing`](/products/kubernetes-platform/documentation/v1/reference/alerts.html#deckhouse-applicationverticalpodautoscalermissing) alert is triggered.
	// +optional
	Max *ApplicationContainerResourceBounds `json:"max,omitempty"`
}

// Bounds of the container's requests for VerticalPodAutoscaler.
type ApplicationContainerResourceBounds struct {
	// Bound of the `cpu` request.
	// +optional
	// +crd-enricher:deckhouse:documentation:examples=250m
	CPU *resource.Quantity `json:"cpu,omitempty"`

	// Bound of the `memory` request.
	// +optional
	// +crd-enricher:deckhouse:documentation:examples=256Mi
	Memory *resource.Quantity `json:"memory,omitempty"`
}

type ApplicationStatus struct {
	// Summary of the application state, including messages and recommendations for the user.
	//
	// The controller updates this information during each reconciliation. Each application has exactly one lifecycle state.
	//
	// Use this information to display the application state in the web interface. Do not recalculate the state from conditions.
	// +optional
	Summary *ApplicationStatusSummary `json:"summary,omitempty"`

	// Information about the currently installed application version.
	// +optional
	CurrentVersion *ApplicationStatusVersion `json:"currentVersion,omitempty"`

	// Update of the application: the update plan, the version the automatic update moves to next and the notification sent about the pending update.
	//
	// Empty before the first version is installed.
	// +optional
	Update *ApplicationStatusUpdate `json:"update,omitempty"`

	// Application endpoint URLs obtained from Ingress, HTTPRoute, and ServiceAccount resources in the application chart with the `packages.deckhouse.io/application-endpoint-description` annotation. A ServiceAccount gives the in-cluster address of the Kubernetes API, `https://kubernetes.default.svc/`.
	// +optional
	URLs []ApplicationStatusURL `json:"urls,omitempty"`

	// Nelm report on application status.
	// +kubebuilder:pruning:PreserveUnknownFields
	// +optional
	Tracking runtime.RawExtension `json:"tracking"`

	// Application configuration used during the last successful apply.
	//
	// Includes user-defined settings and default values defined in the configuration schema.
	// +kubebuilder:pruning:PreserveUnknownFields
	// +optional
	LastAppliedConfiguration runtime.RawExtension `json:"lastAppliedConfiguration"`

	// Settings schema version of the values stored in lastAppliedConfiguration.
	// Older checkpoints may omit this field.
	// +kubebuilder:validation:Minimum=1
	// +optional
	LastAppliedConfigurationVersion int `json:"lastAppliedConfigurationVersion,omitempty"`

	// Conditions reflecting the current state of the application.
	// +optional
	// +patchMergeKey=type
	// +patchStrategy=merge
	// +listType=map
	// +listMapKey=type
	// +crd-enricher:raw:items.description="Condition reflecting an aspect of the current state of the application."
	// +crd-enricher:raw:items.properties.lastTransitionTime.description="Time when the condition status last changed."
	// +crd-enricher:raw:items.properties.message.description="Message with additional information about the condition."
	// +crd-enricher:raw:items.properties.observedGeneration.description="Value of `.metadata.generation` for which the condition was set.\n\nIndicates whether the condition corresponds to the current generation of the instance."
	// +crd-enricher:raw:items.properties.reason.description="Programmatic identifier indicating the reason for the last condition status change."
	// +crd-enricher:raw:items.properties.status.description="Condition status."
	// +crd-enricher:raw:items.properties.type.description="Condition type in CamelCase or in the format `foo.example.com/CamelCase`."
	Conditions []metav1.Condition `json:"conditions,omitempty" patchStrategy:"merge" patchMergeKey:"type"`
}

// ApplicationStatusUpdate is the automatic update state of the application: the plan and the automatic version are
// recomputed on every reconcile, the notified mark is written by the package engine.
type ApplicationStatusUpdate struct {
	// Update path after the automatic version in every update mode. The path follows the compatibility rules to the newest version in the cluster, or to the newest version the rules reach; each step is the newest version from which the end of the path is still reached.
	// +optional
	Plan []string `json:"plan,omitempty"`

	// Version the automatic update installs next. It changes only after the previous one is installed and ready. Empty in the `Manual` update mode.
	// +optional
	AutomaticVersion string `json:"automaticVersion,omitempty"`

	// Notification sent about the pending update: the version it announced and when it was sent.
	//
	// It is sent to the webhook of the [`update.notification`](/modules/deckhouse/configuration.html#parameters-update-notification) settings of the `deckhouse` module. The update is installed no earlier than `minimalNotificationTime` after the notification. Cleared once a new version is installed or the update is cancelled.
	// +optional
	Notified *ApplicationStatusUpdateNotified `json:"notified,omitempty"`
}

// ApplicationStatusUpdateNotified is the update notification sent for the pending update.
type ApplicationStatusUpdateNotified struct {
	// Version the notification announced.
	Version string `json:"version"`

	// Time the notification was sent.
	Time metav1.Time `json:"time"`
}

// ApplicationStatusSummary aggregates the high-level lifecycle state, message
// and resolution hint for the application. It is consumed by the UI as a single
// source of truth so that the frontend does not have to re-implement the state
// machine on top of conditions.
type ApplicationStatusSummary struct {
	// Current application lifecycle state.
	// +optional
	// +crd-enricher:deckhouse:documentation:examples=[Pending, Failed, Updating, Configuring, Ready, Degraded, Suspended, Deleting]
	State string `json:"state,omitempty"`

	// Description of the current application state.
	// +optional
	Message string `json:"message,omitempty"`

	// Recommended action for the current application state.
	//
	// May be empty if no additional action is required.
	// +optional
	Tip string `json:"tip,omitempty"`
}

// Application endpoint defined by an Ingress, HTTPRoute, or ServiceAccount resource in the application chart.
type ApplicationStatusURL struct {
	// Application endpoint URL.
	URL string `json:"url"`

	// Endpoint description from the `packages.deckhouse.io/application-endpoint-description` annotation.
	//
	// The description is empty if the annotation value is `"true"`.
	// +optional
	Description string `json:"description,omitempty"`
}

// ApplicationStatusVersion is the installed version; an object, so status stored by earlier releases still decodes.
type ApplicationStatusVersion struct {
	// Installed application version in SemVer format.
	// +optional
	Version string `json:"version,omitempty"`
}

// +kubebuilder:object:root=true

// ApplicationList is a list of Application resources
type ApplicationList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata"`

	Items []Application `json:"items"`
}

// ParseApplicationUpdateMode parses an application update mode; unlike v1alpha2.ParseUpdateMode, an empty one is Manual.
func ParseApplicationUpdateMode(mode string) v1alpha2.UpdateMode {
	if mode == "" {
		return v1alpha2.UpdateModeManual
	}

	return v1alpha2.ParseUpdateMode(mode)
}

// UpdateMode returns the mode of spec.update; without it the default Manual applies.
func (a *Application) UpdateMode() v1alpha2.UpdateMode {
	if a.Spec.Update == nil {
		return v1alpha2.UpdateModeManual
	}

	return ParseApplicationUpdateMode(a.Spec.Update.Mode)
}

// ApplyNow reports whether the application asks to skip the update windows for the version the engine runs
// (v1alpha1.PackageAnnotationApplyNow).
func (a *Application) ApplyNow() bool {
	version := a.Annotations[PackageAnnotationApplyNow]

	return version != "" && version == a.TargetVersion()
}

// InstalledVersion returns status.currentVersion, the version activated last; empty before the first activation.
func (a *Application) InstalledVersion() string {
	if a.Status.CurrentVersion == nil {
		return ""
	}

	return a.Status.CurrentVersion.Version
}

// TargetVersion returns the version the engine runs: in Auto and AutoPatch modes the newer of spec.packageVersion
// and status.update.automaticVersion, otherwise spec.packageVersion.
func (a *Application) TargetVersion() string {
	if a.UpdateMode() == v1alpha2.UpdateModeManual || a.Status.Update == nil {
		return a.Spec.PackageVersion
	}

	if newerVersion(a.Status.Update.AutomaticVersion, a.Spec.PackageVersion) {
		return a.Status.Update.AutomaticVersion
	}

	return a.Spec.PackageVersion
}

// newerVersion reports whether version is greater than current; unparsable versions are not.
func newerVersion(version, current string) bool {
	v, err := semver.NewVersion(version)
	if err != nil {
		return false
	}

	c, err := semver.NewVersion(current)
	if err != nil {
		return false
	}

	return v.GreaterThan(c)
}
