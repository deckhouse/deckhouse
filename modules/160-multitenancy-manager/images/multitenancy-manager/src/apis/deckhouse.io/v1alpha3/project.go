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

package v1alpha3

import (
	"bytes"
	"encoding/json"
	"slices"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	grantsv1alpha1 "controller/api/v1alpha1"
)

const (
	ManagementModeNamespace             = "Namespace"
	ManagementModeProject               = "Project"
	ProjectConditionManagementModeReady = "ManagementModeReady"

	// Reasons that block registration, migration or transfer of a project.
	ProjectReasonIdentityConflict        = "IdentityConflict"
	ProjectReasonAccessChange            = "AccessChange"
	ProjectReasonPromotionInputChanged   = "PromotionInputChanged"
	ProjectReasonReleaseOwnershipUnknown = "ReleaseOwnershipUnknown"
	ProjectReasonReleaseResourcesPresent = "ReleaseResourcesPresent"
	ProjectReasonApplyFailed             = "ApplyFailed"
	ProjectAnnotationPromotion           = "projects.deckhouse.io/promotion"
	ProjectAnnotationReturn              = "projects.deckhouse.io/return-to-namespace"
	ProjectAnnotationReturnReceipt       = "projects.deckhouse.io/return-receipt"
	ProjectAnnotationAcceptance          = "projects.deckhouse.io/accept-existing"
	ProjectAnnotationPlan                = "projects.deckhouse.io/promotion-plan"
	ProjectAnnotationPromotionReceipt    = "projects.deckhouse.io/promotion-receipt"
	ProjectAnnotationCancel              = "projects.deckhouse.io/cancel-promotion"
	ProjectAnnotationAbort               = "projects.deckhouse.io/abort-promotion"
	ProjectAnnotationRetained            = "projects.deckhouse.io/retained-resources"

	ProjectStateError    = "Error"
	ProjectStateDeployed = "Deployed"
	ProjectStateDeleting = "Deleting"

	ProjectConditionProjectTemplateFound     = "ProjectTemplateFound"
	ProjectConditionProjectValidated         = "Validated"
	ProjectConditionProjectResourcesUpgraded = "ResourcesUpgraded"
	ProjectConditionStandardFieldsApplied    = "StandardFieldsApplied"
	ProjectConditionTemplateRolesAllowed     = "TemplateRolesAllowed"
	ProjectConditionHelmOwnership            = "HelmOwnership"
	// ProjectConditionNamespaceDeleted is False on a deleting project while its namespace is still
	// terminating; the message says for how long and what the namespace reports as remaining, so
	// that "kubectl describe project" tells what the deletion is waiting for.
	ProjectConditionNamespaceDeleted = "NamespaceDeleted"
	// ProjectConditionDeletionComplete is False when cleanup fails or another finalizer holds the project.
	ProjectConditionDeletionComplete = "DeletionComplete"
	// ProjectConditionHandoverPending is True while AuthorizationRule and ResourceQuota objects that a
	// handover kept from a release rendered from a Helm text wait for the standard fields that replace
	// them; the message says what they wait for. It is the record of the handover, kept in the status
	// because a replace of the Project (kubectl replace, Argo CD Replace=true) does not touch the
	// status. ClearConditions keeps it, and the controller removes it once the kept objects are gone.
	ProjectConditionHandoverPending = "HandoverPending"
	// ProjectConditionManifestsApplied says whether the objects that spec.manifests of the template
	// renders are applied, as the user of the project (see ProjectManifestsBinding). False says what
	// they wait for, why the controller does not apply them, or which of them the API server refused
	// and with what code, a 403 among them. A project whose template has no manifests and that has
	// none to delete does not have it.
	ProjectConditionManifestsApplied = "ManifestsApplied"
	// ProjectConditionQuotaWithinLimits is True while the usage of the project is within its
	// ProjectQuotaStatus and False while it is above it; a project without a quota does not have it. It is
	// not phrased as Exceeded=False, because a False condition reads as an error to some consumers.
	ProjectConditionQuotaWithinLimits = "QuotaWithinLimits"

	ProjectAnnotationRequireSync = "projects.deckhouse.io/require-sync"

	// ProjectAnnotationNamespaceOwners lists, comma-separated, the UIDs of the ownerReferences the
	// controller copied to the Project from its main namespace. The controller manages only these
	// entries of the Project's ownerReferences and leaves the others as they are.
	ProjectAnnotationNamespaceOwners = "projects.deckhouse.io/namespace-owners"

	// ProjectAnnotationCreatedBy and ProjectAnnotationLastModifiedBy hold the username of the user who
	// created the project and of the one who last changed its spec, labels or annotations. The project
	// mutating webhook sets them and the project webhook refuses another value, so a user can neither
	// set nor remove them. The platform components that the webhooks skip, the controller among them,
	// do not set them, so a project the platform created, a virtual or an adopted one, has none, and
	// neither has a project created before the webhook.
	ProjectAnnotationCreatedBy      = "projects.deckhouse.io/created-by"
	ProjectAnnotationLastModifiedBy = "projects.deckhouse.io/last-modified-by"

	// ProjectAnnotationAdoptedNamespaceUID holds the UID of the main namespace of a project the
	// controller made for a namespace that already existed. Only the controller sets and changes the
	// annotation; it is never removed.
	ProjectAnnotationAdoptedNamespaceUID = "projects.deckhouse.io/adopted-namespace-uid"

	// ProjectAnnotationReleased protects the original pair independently of
	// the versioned spec. Even an unrecognized value prevents template writes.
	ProjectAnnotationReleased = "projects.deckhouse.io/released-from-template"

	// NamespaceLabelAdopted marks the main namespace of a project that has the
	// ProjectAnnotationAdoptedNamespaceUID annotation.
	NamespaceLabelAdopted = "projects.deckhouse.io/adopted"

	// ProjectAnnotationNamespaceOutsideRelease marks a project whose main namespace stays out of its
	// Helm release: the controller applies the labels and annotations of the project to the namespace
	// itself, and leaves the Helm ownership metadata on it to whoever created it. The controller sets it
	// only while the project has no release -- on a project it makes for an existing namespace, and on a
	// new project before its first install -- so the release of a project made before never loses the
	// namespace. Nobody else sets, changes or removes it, and it is never removed.
	ProjectAnnotationNamespaceOutsideRelease = "projects.deckhouse.io/namespace-outside-release"

	// NamespaceLabelOrphaned is on a namespace that carries the label of a project that is gone, with
	// OrphanedKept or OrphanedLost. Only the controller sets it; the admission policies let whoever may
	// update or delete such a namespace delete it or take the project label off it.
	NamespaceLabelOrphaned = "projects.deckhouse.io/orphaned"
	// OrphanedKept is the state of a namespace that the deletion of its project left in place: the
	// template keeps it, or cannot say whether it does.
	OrphanedKept = "kept"
	// OrphanedLost is the state of a namespace whose project went some other way.
	OrphanedLost = "lost"

	// NamespaceLabelOutsideRelease marks the main namespace of a project with the
	// ProjectAnnotationNamespaceOutsideRelease annotation. The admission policies of the module read it
	// on the namespace, where they cannot read the Project.
	NamespaceLabelOutsideRelease = "projects.deckhouse.io/namespace-outside-release"

	// LabelManagedThroughNamespace is on a project made for an existing namespace, and on that
	// namespace, while the project is managed through the namespace: the namespace may be deleted
	// directly, which deletes the project, and the template parameters it carries go into the project.
	// The controller sets it on adoption and takes it off, from the namespace first, once the spec of the
	// project is changed by anybody but the controller or the project gets a ProjectNamespace. Nobody
	// else sets or removes it.
	LabelManagedThroughNamespace = "projects.deckhouse.io/managed-through-namespace"

	// ProjectAnnotationAdoptedGeneration holds the metadata.generation of a project managed through its
	// namespace after the last write of its spec by the controller. A larger generation means that
	// somebody else changed the spec, and the project leaves the mode.
	ProjectAnnotationAdoptedGeneration = "projects.deckhouse.io/adopted-generation"

	ProjectFinalizer = "projects.deckhouse.io/project-exists"

	ProjectLabelVirtualProject = "projects.deckhouse.io/virtual-project"
	// VirtualProjectTemplateName is the template name of the platform's virtual projects (default,
	// deckhouse): an inventory of namespaces with no namespace of its own. The project webhook
	// keeps it out of user projects.
	VirtualProjectTemplateName = "virtual"
	// DefaultProjectName and DeckhouseProjectName are the names of the platform's virtual projects.
	DefaultProjectName   = "default"
	DeckhouseProjectName = "deckhouse"

	ResourceLabelProject  = "projects.deckhouse.io/project"
	ResourceLabelTemplate = "projects.deckhouse.io/project-template"

	ResourceLabelSkipHeritage = "projects.deckhouse.io/skip-heritage-label"
	ResourceLabelUnmanaged    = "projects.deckhouse.io/unmanaged"
	// ResourceLabelKeptFromHelmTemplate marks an object of a project release rendered from a Helm
	// text that was left in place instead of being deleted: a switch of the project to structured
	// fields dropped it, or spec.quota stopped covering a quota kept for a handover. The release no
	// longer manages it; the project lists it in status.keptObjects until it is deleted or loses the
	// label, and while it carries the label only a requester who may make the same change across the
	// cluster may change or delete it (templates/validation.yaml). A cluster-scoped one that still
	// carries the label is deleted with the project.
	ResourceLabelKeptFromHelmTemplate = "projects.deckhouse.io/kept-from-helm-template"
	// ResourceLabelSource with the value ResourceSourceManifests marks an object that the controller
	// applied from spec.manifests of the template of a project, next to the projects.deckhouse.io/project
	// label. Such an object carries no heritage label: it is the user's of the project, who applied it,
	// and the project lists it in status.manifestObjects.
	ResourceLabelSource     = "projects.deckhouse.io/source"
	ResourceSourceManifests = "manifests"

	ResourceLabelHeritage        = "heritage"
	ResourceHeritageMultitenancy = "multitenancy-manager"
	ResourceHeritageDeckhouse    = "deckhouse"
	ResourceHeritageUpmeter      = "upmeter"

	// ProjectNameMaxLength is the CEL limit on Project.metadata.name. A project and its
	// main namespace share a name; Kubernetes allows 63 characters, the project CRD caps at 61.
	ProjectNameMaxLength = 61

	// ResourceLabelManagedBy with value ManagedByController marks objects that the controller
	// creates from the Project standard fields (administrators, quota). Such objects must not be
	// edited or removed by users; only the controller reconciles them.
	ResourceLabelManagedBy = "projects.deckhouse.io/managed-by"
	ManagedByController    = "controller"

	// ProjectLabelManagedByNamespace and NamespaceFinalizerManagedProject belong to the retired
	// model, where a user namespace was wrapped into a template-less Project owned by that
	// namespace. Nothing sets them any more; they are kept for one release so the migration can
	// recognise and strip what earlier versions left behind. Remove them together with the
	// migration.
	ProjectLabelManagedByNamespace   = "multitenancy.deckhouse.io/project-managed-by-namespace"
	ManagedByNamespace               = "true"
	NamespaceFinalizerManagedProject = "multitenancy.deckhouse.io/managed-project"

	ReleaseLabelHashsum = "hashsum"

	// Names of the controller-managed standard-field objects in the project namespace.
	ProjectQuotaName              = "d8-project-quota"
	ProjectAdministratorsBinding  = "d8-administrators"
	ProjectAdministratorsRoleName = "d8:project:admin"
	// ProjectManifestsBinding grants the user that the controller applies spec.manifests of the
	// template as (naming.ProjectUser) the ProjectAdministratorsRoleName role in every namespace of
	// the project, and nothing else grants that user anything.
	ProjectManifestsBinding = "d8-manifests"
)

// Namespace kinds in the project status.
const (
	NamespaceKindMain       = "Main"
	NamespaceKindAdditional = "Additional"
)

const (
	ProjectKind     = "Project"
	ProjectResource = "projects"
	// ProjectQuotaSubresource is the subresource whose update right lets a user set spec.quota of a
	// project. The API server does not serve it; the Project webhook only asks about the right.
	ProjectQuotaSubresource = "quota"
)

var _ runtime.Object = &Project{}

type ProjectList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Project `json:"items"`
}

var _ runtime.Object = &ProjectList{}

func (p *ProjectList) DeepCopyObject() runtime.Object {
	return p.DeepCopy()
}
func (p *ProjectList) DeepCopy() *ProjectList {
	if p == nil {
		return nil
	}
	newObj := new(ProjectList)
	p.DeepCopyInto(newObj)
	return newObj
}
func (p *ProjectList) DeepCopyInto(newObj *ProjectList) {
	*newObj = *p
	newObj.TypeMeta = p.TypeMeta
	p.ListMeta.DeepCopyInto(&newObj.ListMeta)
	if p.Items != nil {
		in, out := &p.Items, &newObj.Items
		*out = make([]Project, len(*in))
		for i := range *in {
			(*in)[i].DeepCopyInto(&(*out)[i])
		}
	}
}

type Project struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ProjectSpec   `json:"spec,omitempty"`
	Status ProjectStatus `json:"status,omitempty"`
}

func (p *Project) DeepCopyObject() runtime.Object {
	return p.DeepCopy()
}
func (p *Project) DeepCopy() *Project {
	if p == nil {
		return nil
	}
	newObj := Project{}
	p.DeepCopyInto(&newObj)
	return &newObj
}
func (p *Project) DeepCopyInto(newObj *Project) {
	*newObj = *p
	p.ObjectMeta.DeepCopyInto(&newObj.ObjectMeta)
	p.Spec.DeepCopyInto(&newObj.Spec)
	p.Status.DeepCopyInto(&newObj.Status)
}

// Administrator is a user or group that gets the d8:project:admin role in the project.
type Administrator struct {
	// Kind of the subject: User or Group.
	Kind string `json:"kind"`
	// Name of the subject.
	Name string `json:"name"`
}

type ProjectSpec struct {
	// ManagementMode is the requested owner of configuration and lifecycle.
	// An omitted mode preserves the existing management of older projects.
	ManagementMode string `json:"managementMode,omitempty"`

	// Description of the Project
	Description string `json:"description,omitempty"`

	// Name of ProjectTemplate to use to create Project. Optional: when empty, the controller
	// only ensures the project namespace and the standard fields (administrators, quota).
	ProjectTemplateName string `json:"projectTemplateName,omitempty"`

	// Administrators of the project. The controller grants each of them the d8:project:admin role
	// via an auto-managed ProjectRoleBinding.
	Administrators []Administrator `json:"administrators,omitempty"`

	// Quota is the resource quota of the project, applied as a ResourceQuota in the project namespace.
	// Keys/values follow the ResourceQuota.spec.hard format (e.g. requests.cpu: "100").
	Quota corev1.ResourceList `json:"quota,omitempty"`

	// Values for resource templates from ProjectTemplate
	// in helm values format that map to the open-api specification
	// from the ValuesSchema ProjectTemplate field
	Parameters map[string]any `json:"parameters,omitempty"`

	// Grants are the cluster-wide resources the namespaces of the project may use, on top of the
	// ones its template grants. The controller turns them into managed ClusterResourceGrantPolicy
	// objects named project-<project>-*.
	Grants *ProjectGrants `json:"grants,omitempty"`
}

// ProjectGrants are the grants of one project, in the format of the grants of a ProjectTemplate.
type ProjectGrants struct {
	// Resources are the rules of access to cluster-wide resources, turned into the
	// project-<project>-inline policy.
	Resources []grantsv1alpha1.GrantResource `json:"resources,omitempty"`
	// GrantPolicies reference library ClusterResourceGrantPolicy objects (without a selector), each
	// copied into a project-<project>-<policy> policy.
	GrantPolicies []string `json:"grantPolicies,omitempty"`
}

// IsEmpty reports whether the grants grant nothing.
func (g *ProjectGrants) IsEmpty() bool {
	return g == nil || (len(g.Resources) == 0 && len(g.GrantPolicies) == 0)
}

func (g *ProjectGrants) DeepCopy() *ProjectGrants {
	if g == nil {
		return nil
	}
	out := new(ProjectGrants)
	if g.Resources != nil {
		out.Resources = make([]grantsv1alpha1.GrantResource, len(g.Resources))
		for i := range g.Resources {
			g.Resources[i].DeepCopyInto(&out.Resources[i])
		}
	}
	if g.GrantPolicies != nil {
		out.GrantPolicies = slices.Clone(g.GrantPolicies)
	}
	return out
}

func (p *ProjectSpec) DeepCopy() *ProjectSpec {
	if p == nil {
		return nil
	}
	newObj := new(ProjectSpec)
	p.DeepCopyInto(newObj)
	return newObj
}
func (p *ProjectSpec) DeepCopyInto(newObj *ProjectSpec) {
	*newObj = *p
	if p.Administrators != nil {
		newObj.Administrators = make([]Administrator, len(p.Administrators))
		copy(newObj.Administrators, p.Administrators)
	}
	if p.Quota != nil {
		newObj.Quota = p.Quota.DeepCopy()
	}
	newObj.Grants = p.Grants.DeepCopy()
	if p.Parameters != nil {
		// Parameters hold arbitrary JSON (nested maps/slices) from the template values, so a
		// shallow per-key copy would share nested references with the cached object. DeepCopyJSON
		// performs a full recursive copy.
		newObj.Parameters = runtime.DeepCopyJSON(p.Parameters)
	}
}

// NamespaceStatus describes a single namespace that belongs to the project.
type NamespaceStatus struct {
	// Name of the namespace.
	Name string `json:"name"`
	// Kind of the namespace: Main or Additional.
	Kind string `json:"kind,omitempty"`
}

// UnmarshalJSON keeps backward compatibility with projects whose status.namespaces was stored by
// older controllers as a list of plain namespace-name strings (e.g. ["foo","foo-bar"]). Without this
// the typed client fails to decode such objects on LIST/WATCH ("cannot unmarshal string into ...
// NamespaceStatus"), which prevents the cache from syncing and crashes the controller at startup.
func (n *NamespaceStatus) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) > 0 && trimmed[0] == '"' {
		var name string
		if err := json.Unmarshal(trimmed, &name); err != nil {
			return err
		}
		n.Name = name
		n.Kind = ""
		return nil
	}

	// Use an alias to avoid recursing into this method for the object form.
	type alias NamespaceStatus
	var decoded alias
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*n = NamespaceStatus(decoded)
	return nil
}

// NamespaceModeMigration pins the exact release history that may be retired.
// Never include decoded release contents in status.
type NamespaceModeMigration struct {
	ProjectUID   string                  `json:"projectUID"`
	NamespaceUID string                  `json:"namespaceUID"`
	Generation   int64                   `json:"generation"`
	Revisions    []NamespaceModeRevision `json:"revisions"`
}
type NamespaceModeRevision struct {
	Name            string `json:"name"`
	UID             string `json:"uid"`
	Version         int    `json:"version"`
	ResourceVersion string `json:"resourceVersion"`
	Digest          string `json:"digest"`
}
type ProjectStatus struct {
	// NamespaceUID is written through status before the first switch to Namespace.
	NamespaceUID           string                  `json:"namespaceUID,omitempty"`
	NamespaceModeMigration *NamespaceModeMigration `json:"namespaceModeMigration,omitempty"`
	// Used namespaces
	Namespaces []NamespaceStatus `json:"namespaces,omitempty"`

	// Usage is the current utilization of the project quota.
	Usage corev1.ResourceList `json:"usage,omitempty"`

	// Rendered resources
	Resources map[string]map[string]ResourceKind `json:"resources,omitempty"`

	// Observed generation
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Template generation
	TemplateGeneration int64 `json:"templateGeneration,omitempty"`

	// Project conditions
	Conditions []Condition `json:"conditions,omitempty"`

	// KeptObjects are the objects of a release rendered from a Helm text that were left in place, no
	// longer managed by the release (see ResourceLabelKeptFromHelmTemplate). An object leaves the list
	// once it is deleted, loses the label or is rendered by the release again.
	KeptObjects []KeptObject `json:"keptObjects,omitempty"`

	// ManifestObjects are the objects that the controller applied from spec.manifests of the template,
	// as the user of the project. One that the template does not render any more is deleted and leaves
	// the list; the list holds what was applied before an apply starts, so a reconcile that stops
	// halfway leaves no applied object off it.
	ManifestObjects []ManifestObject `json:"manifestObjects,omitempty"`

	// HandingOver lists objects of spec.manifests that an upgrade of the project release is taking
	// over, and the revision that upgrade is expected to deploy. The controller writes an entry
	// before it changes the object, drops the entry once that revision is deployed and holds the
	// object, and puts the object back under manifests when the upgrade does not.
	HandingOver []HandingOverObject `json:"handingOver,omitempty"`

	// Current state.
	State string `json:"state,omitempty"`
}

// HandingOverObject is one object in status.handingOver.
type HandingOverObject struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Namespace  string `json:"namespace,omitempty"`
	Name       string `json:"name"`
	// Revision is the release revision the upgrade is expected to deploy.
	Revision int `json:"revision"`
}

// KeptObject identifies an object in status.keptObjects.
type KeptObject struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Namespace  string `json:"namespace,omitempty"`
	Name       string `json:"name"`
}

// ManifestObject identifies an object in status.manifestObjects.
type ManifestObject struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Namespace  string `json:"namespace"`
	Name       string `json:"name"`
}

// NamespaceManaged also protects an incomplete link until the controller
// restores it. The old label remains throughout a transfer of ownership.
func (p *Project) NamespaceManaged() bool {
	return p.Spec.ManagementMode == ManagementModeNamespace || p.ManagedThroughNamespace()
}

// IsVirtual reports whether the project is a virtual one: it inventories namespaces and has no
// namespace of its own, so nothing may be rendered or bound into "its" namespace. It is told by the
// template, as the project controller routes it. The virtual-project label counts only on the
// platform's own projects (default, deckhouse), which keeps them virtual even with no template set;
// on any other project it is just a label, and the project keeps its namespace and grant policies.
func (p *Project) IsVirtual() bool {
	if p.Spec.ProjectTemplateName == VirtualProjectTemplateName {
		return true
	}
	return p.Labels[ProjectLabelVirtualProject] == "true" && IsVirtualProjectName(p.Name)
}

// NamespaceOutsideRelease reports whether the main namespace of the project stays out of its Helm
// release (ProjectAnnotationNamespaceOutsideRelease).
func (p *Project) NamespaceOutsideRelease() bool {
	return p.Annotations[ProjectAnnotationNamespaceOutsideRelease] == "true"
}

// Adopted reports whether the controller made the project for a namespace that already existed.
func (p *Project) Adopted() bool {
	_, ok := p.Annotations[ProjectAnnotationAdoptedNamespaceUID]
	return ok
}

// HasReleaseMarker also recognizes empty or unsupported markers.
func (p *Project) HasReleaseMarker() bool {
	_, marked := p.Annotations[ProjectAnnotationReleased]
	return marked
}

// ManagedThroughNamespace reports whether the project is managed through its namespace.
func (p *Project) ManagedThroughNamespace() bool {
	return p.Labels[LabelManagedThroughNamespace] == "true"
}

// IsVirtualProjectName reports whether the name is one of the platform's virtual projects. A namespace
// of that name cannot become a project of its own: the Project of the name is the virtual one.
func IsVirtualProjectName(name string) bool {
	return name == DefaultProjectName || name == DeckhouseProjectName
}

func (p *Project) SetState(state string) {
	p.Status.State = state
}

func (p *Project) SetObservedGeneration(generation int64) {
	p.Status.ObservedGeneration = generation
}

func (p *Project) SetTemplateGeneration(generation int64) {
	p.Status.TemplateGeneration = generation
}

func (p *Project) AddResource(obj *unstructured.Unstructured, installed bool) {
	if p.Status.Resources == nil {
		p.Status.Resources = make(map[string]map[string]ResourceKind)
	}

	if _, exists := p.Status.Resources[obj.GetAPIVersion()]; !exists {
		p.Status.Resources[obj.GetAPIVersion()] = make(map[string]ResourceKind)
	}

	if existing, ok := p.Status.Resources[obj.GetAPIVersion()][obj.GetKind()]; ok {
		if !slices.Contains(existing.Names, obj.GetName()) {
			existing.Names = append(existing.Names, obj.GetName())
		}
		existing.Installed = installed
		p.Status.Resources[obj.GetAPIVersion()][obj.GetKind()] = existing
		return
	}

	p.Status.Resources[obj.GetAPIVersion()][obj.GetKind()] = ResourceKind{
		Installed: installed,
		Names:     []string{obj.GetName()},
	}
}

func (p *ProjectStatus) DeepCopy() *ProjectStatus {
	if p == nil {
		return nil
	}
	newObj := new(ProjectStatus)
	p.DeepCopyInto(newObj)
	return newObj
}
func (p *ProjectStatus) DeepCopyInto(newObj *ProjectStatus) {
	*newObj = *p
	if p.NamespaceModeMigration != nil {
		migration := *p.NamespaceModeMigration
		migration.Revisions = slices.Clone(migration.Revisions)
		newObj.NamespaceModeMigration = &migration
	}
	if p.Conditions != nil {
		in, out := &p.Conditions, &newObj.Conditions
		*out = make([]Condition, len(*in))
		for i := range *in {
			(*in)[i].DeepCopyInto(&(*out)[i])
		}
	}
	if p.Namespaces != nil {
		in, out := &p.Namespaces, &newObj.Namespaces
		*out = make([]NamespaceStatus, len(*in))
		copy(*out, *in)
	}
	if p.KeptObjects != nil {
		newObj.KeptObjects = slices.Clone(p.KeptObjects)
	}
	if p.ManifestObjects != nil {
		newObj.ManifestObjects = slices.Clone(p.ManifestObjects)
	}
	if p.HandingOver != nil {
		newObj.HandingOver = slices.Clone(p.HandingOver)
	}
	if p.Usage != nil {
		newObj.Usage = p.Usage.DeepCopy()
	}
	if p.Resources != nil {
		newObj.Resources = make(map[string]map[string]ResourceKind, len(p.Resources))
		for outerKey, innerMap := range p.Resources {
			if innerMap == nil {
				newObj.Resources[outerKey] = nil
				continue
			}

			newInnerMap := make(map[string]ResourceKind, len(innerMap))
			for innerKey, resourceKind := range innerMap {
				var newResourceKind ResourceKind
				resourceKind.DeepCopyInto(&newResourceKind)
				newInnerMap[innerKey] = newResourceKind
			}
			newObj.Resources[outerKey] = newInnerMap
		}
	}
}

type ResourceKind struct {
	Installed bool     `json:"installed"`
	Names     []string `json:"names,omitempty"`
}

func (o *ResourceKind) DeepCopyInto(newObj *ResourceKind) {
	*newObj = *o
	if o.Names != nil {
		newObj.Names = make([]string, len(o.Names))
		copy(newObj.Names, o.Names)
	}
}

type Condition struct {
	// Reason is a machine-readable explanation of the current status.
	Reason string `json:"reason,omitempty"`
	// Type is the type of the condition.
	Type string `json:"type,omitempty"`
	// Human-readable message indicating details about last transition.
	Message string `json:"message,omitempty"`
	// Status is the status of the condition.
	// Can be True, False, Unknown.
	Status corev1.ConditionStatus `json:"status,omitempty"`
	// Timestamp of when the condition was last probed.
	LastProbeTime metav1.Time `json:"lastProbeTime,omitempty"`
	// Last time the condition transitioned from one status to another.
	LastTransitionTime metav1.Time `json:"lastTransitionTime,omitempty"`
}

// ClearConditions drops the conditions a reconcile sets anew. HandoverPending stays: it records a
// handover that spans reconciles, and only the step that finishes the handover removes it.
func (p *Project) ClearConditions() {
	kept := []Condition{}
	for _, cond := range p.Status.Conditions {
		if cond.Type == ProjectConditionHandoverPending {
			kept = append(kept, cond)
		}
	}
	p.Status.Conditions = kept
}

// IsConditionTrue reports whether the named condition is present and set to True.
func (p *Project) IsConditionTrue(condName string) bool {
	for _, cond := range p.Status.Conditions {
		if cond.Type == condName {
			return cond.Status == corev1.ConditionTrue
		}
	}
	return false
}

// RemoveCondition drops the named condition from the list and reports whether it was there.
func RemoveCondition(conditions *[]Condition, condType string) bool {
	before := len(*conditions)
	*conditions = slices.DeleteFunc(*conditions, func(cond Condition) bool { return cond.Type == condType })
	return len(*conditions) != before
}

// IsConditionFalse reports whether the named condition is present and set to False.
func (p *Project) IsConditionFalse(condName string) bool {
	for _, cond := range p.Status.Conditions {
		if cond.Type == condName {
			return cond.Status == corev1.ConditionFalse
		}
	}
	return false
}

func (p *Project) SetConditionTrue(condName string) {
	for idx, cond := range p.Status.Conditions {
		if cond.Type == condName {
			p.Status.Conditions[idx].LastProbeTime = metav1.Now()
			if cond.Status == corev1.ConditionFalse {
				p.Status.Conditions[idx].LastTransitionTime = metav1.Now()
				p.Status.Conditions[idx].Status = corev1.ConditionTrue
			}
			p.Status.Conditions[idx].Message = ""
			return
		}
	}

	p.Status.Conditions = append(p.Status.Conditions, Condition{
		Type:               condName,
		Status:             corev1.ConditionTrue,
		LastProbeTime:      metav1.Now(),
		LastTransitionTime: metav1.Now(),
	})
}

// IsConditionFalseWithMessage reports whether the condition is already False with exactly this
// message, so that a caller can skip a status write that would change nothing but the probe time.
func (p *Project) IsConditionFalseWithMessage(condName, message string) bool {
	for _, cond := range p.Status.Conditions {
		if cond.Type == condName {
			return cond.Status == corev1.ConditionFalse && cond.Message == message
		}
	}
	return false
}

func (p *Project) SetConditionFalse(condName, message string) {
	for idx, cond := range p.Status.Conditions {
		if cond.Type == condName {
			p.Status.Conditions[idx].LastProbeTime = metav1.Now()
			if cond.Status == corev1.ConditionTrue {
				p.Status.Conditions[idx].LastTransitionTime = metav1.Now()
				p.Status.Conditions[idx].Status = corev1.ConditionFalse
			}
			if cond.Message != message {
				p.Status.Conditions[idx].Message = message
			}
			return
		}
	}

	p.Status.Conditions = append(p.Status.Conditions, Condition{
		Type:               condName,
		Status:             corev1.ConditionFalse,
		Message:            message,
		LastProbeTime:      metav1.Now(),
		LastTransitionTime: metav1.Now(),
	})
}

// SetCondition adds or updates the named condition in the list, mirroring the transition semantics
// of the Project condition helpers above: LastTransitionTime changes only on a real Status
// transition, while LastProbeTime tracks the latest meaningful change. It reports whether the slice
// was modified, so a caller can skip a no-op status write (and the reconcile it would re-trigger).
// It is the single condition helper shared by the ProjectRoleBinding, ClusterProjectRoleBinding and
// ProjectNamespace reconcilers.
func SetCondition(conditions *[]Condition, condType string, status corev1.ConditionStatus, message string) bool {
	return SetConditionWithReason(conditions, condType, status, "", message)
}

// SetConditionWithReason also records changes of reason that leave the status unchanged.
func SetConditionWithReason(conditions *[]Condition, condType string, status corev1.ConditionStatus, reason, message string) bool {
	now := metav1.Now()
	for i := range *conditions {
		cond := &(*conditions)[i]
		if cond.Type != condType {
			continue
		}
		if cond.Status == status && cond.Reason == reason && cond.Message == message {
			return false
		}
		if cond.Status != status {
			cond.LastTransitionTime = now
		}
		cond.Status = status
		cond.Reason = reason
		cond.Message = message
		cond.LastProbeTime = now
		return true
	}
	*conditions = append(*conditions, Condition{
		Type:               condType,
		Reason:             reason,
		Status:             status,
		Message:            message,
		LastProbeTime:      now,
		LastTransitionTime: now,
	})
	return true
}

func (c *Condition) DeepCopy() *Condition {
	if c == nil {
		return nil
	}
	newObj := new(Condition)
	c.DeepCopyInto(newObj)
	return newObj
}
func (c *Condition) DeepCopyInto(newObj *Condition) {
	*newObj = *c
	c.LastTransitionTime.DeepCopyInto(&newObj.LastTransitionTime)
	c.LastProbeTime.DeepCopyInto(&newObj.LastProbeTime)
}

// ReturningToNamespace excludes an unadmitted request restored from an old manifest.
// The manager additionally authenticates the receipt before changing anything.
func (p *Project) ReturningToNamespace() bool {
	return p.Annotations[ProjectAnnotationReturnReceipt] != "" && p.Annotations[ProjectAnnotationReturn] != "" && p.HasReleaseMarker()
}

func (p *Project) ReleaseMarker(state, namespaceUID string) string {
	return "v1/" + state + "/" + string(p.UID) + "/" + namespaceUID
}

// A marker is an interlock for earlier controllers, never authority to take
// ownership. The current controller also verifies the live pair and request.
func (p *Project) RecognizesNamespaceMode() bool {
	uid := p.Annotations[ProjectAnnotationAdoptedNamespaceUID]
	if uid == "" || p.UID == "" || !p.ManagedThroughNamespace() || p.Status.NamespaceUID != uid || !p.NamespaceOutsideRelease() {
		return false
	}
	mark := p.Annotations[ProjectAnnotationReleased]
	switch p.Spec.ManagementMode {
	case ManagementModeNamespace:
		return mark == p.ReleaseMarker("namespace", uid) || mark == p.ReleaseMarker("released", uid) || mark == p.ReleaseMarker("aborted", uid)
	case ManagementModeProject:
		return mark == p.ReleaseMarker("promoting", uid) && p.Annotations[ProjectAnnotationPromotion] != ""
	}
	return false
}
