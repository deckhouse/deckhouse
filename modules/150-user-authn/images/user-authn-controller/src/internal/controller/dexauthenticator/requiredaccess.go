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

package dexauthenticator

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// The scopes of spec.requiredAccess.
const (
	// AccessScopeNamespace lets in the users with access to the namespace of the object.
	AccessScopeNamespace = "Namespace"
	// AccessScopeProject lets in the users with access to every namespace of the project of the
	// namespace of the object.
	AccessScopeProject = "Project"
	// AccessScopeNamespaces lets in the users with access to at least one of the listed namespaces.
	AccessScopeNamespaces = "Namespaces"
	// AccessScopeProjects lets in the users with access to every namespace of at least one of the
	// listed projects.
	AccessScopeProjects = "Projects"
)

// maxAccessItems is the maxItems of spec.requiredAccess.namespaces and .projects in the CRD: the
// admission policy checks the right of the author for every added item, and the cost of a policy
// takes about 28 such checks.
const maxAccessItems = 20

// maxRecordNamespaces is the limit of the instance on the namespaces of requiredAccess in a record,
// all the groups together (maxAccessNamespaces of patch 021 of the image). The instance refuses a
// record over it and keeps serving the client as it was, maybe without any check: the object gets
// a record that lets nobody in instead.
const maxRecordNamespaces = 1000

// dnsLabel is the form of the name of a namespace and of a project.
var dnsLabel = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

// RequiredAccess is spec.requiredAccess: whose access to which namespaces lets a user in.
type RequiredAccess struct {
	Scope      string   `json:"scope"`
	Namespaces []string `json:"namespaces"`
	Projects   []string `json:"projects"`
}

// validate checks what the schema of the CRD checks, for an object the API server took with the
// validation of the schema off: an access the instance would check in another form than the user
// wrote it must not be checked at all.
func (r *RequiredAccess) validate() error {
	switch r.Scope {
	case AccessScopeNamespace, AccessScopeProject:
		if len(r.Namespaces) > 0 || len(r.Projects) > 0 {
			return fmt.Errorf("requiredAccess with the scope %s takes neither namespaces nor projects", r.Scope)
		}
	case AccessScopeNamespaces:
		if len(r.Projects) > 0 {
			return fmt.Errorf("requiredAccess with the scope %s takes no projects", r.Scope)
		}
		return validateNames("requiredAccess.namespaces", r.Namespaces)
	case AccessScopeProjects:
		if len(r.Namespaces) > 0 {
			return fmt.Errorf("requiredAccess with the scope %s takes no namespaces", r.Scope)
		}
		return validateNames("requiredAccess.projects", r.Projects)
	default:
		return fmt.Errorf("requiredAccess.scope %q is none of Namespace, Project, Namespaces, Projects", r.Scope)
	}
	return nil
}

func validateNames(field string, names []string) error {
	switch {
	case len(names) == 0:
		return fmt.Errorf("%s is empty", field)
	case len(names) > maxAccessItems:
		return fmt.Errorf("%s has more than %d items", field, maxAccessItems)
	}
	for _, name := range names {
		if len(name) > 63 || !dnsLabel.MatchString(name) {
			return fmt.Errorf("%s has %q, which is not the name of a namespace", field, name)
		}
	}
	return nil
}

// recordAccess is requiredAccess in a record of the table (patch 021 of the image): the instance
// lets a user in when, for at least one group, the user has access to every namespace of the group.
// An empty anyOf lets nobody in.
type recordAccess struct {
	AnyOf [][]string `json:"anyOf"`
	// Unavailable tells that the access cannot be checked now, as the cluster has no
	// NamespaceAccessReview API: the instance answers every request with an error, whatever the
	// groups. The groups are the ones the access resolved to, never more.
	Unavailable bool `json:"unavailable,omitempty"`
}

func cloneRecordAccess(r *recordAccess) *recordAccess {
	if r == nil {
		return nil
	}
	clone := &recordAccess{AnyOf: make([][]string, 0, len(r.AnyOf)), Unavailable: r.Unavailable}
	for _, group := range r.AnyOf {
		clone.AnyOf = append(clone.AnyOf, slices.Clone(group))
	}
	return clone
}

func equalRecordAccess(a, b *recordAccess) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Unavailable == b.Unavailable && slices.EqualFunc(a.AnyOf, b.AnyOf, slices.Equal[[]string])
}

// resolvedAccess is requiredAccess of an object as the reconciler resolved it against the cluster.
type resolvedAccess struct {
	// groups are the anyOf of the record; empty lets nobody in.
	groups [][]string
	// status is what the status of the object shows.
	status AccessStatus
	// reason and message tell why the access lets nobody in; empty when it resolved.
	reason, message string
}

// record is requiredAccess of the record.
func (r *resolvedAccess) record() *recordAccess {
	if r == nil {
		return nil
	}
	access := &recordAccess{AnyOf: make([][]string, 0, len(r.groups))}
	for _, group := range r.groups {
		access.AnyOf = append(access.AnyOf, slices.Clone(group))
	}
	return access
}

// AccessStatus is status.requiredAccess of an object: the namespaces the access is checked in and
// the items of the object that give no access.
type AccessStatus struct {
	Namespaces []string `json:"namespaces"`
	Unresolved []string `json:"unresolved,omitempty"`
}

// The label multitenancy-manager puts on the namespaces of a project, the label of the service
// RoleBindings it fans the grants of a project out by, and the Project itself. A namespace without
// the label is in no project; only the module sets it, and its policy keeps users from setting it.
const (
	projectLabel            = "projects.deckhouse.io/project"
	projectHeritageLabel    = "heritage"
	projectHeritageValue    = "multitenancy-manager"
	projectOwnedByPRB       = "projects.deckhouse.io/owned-by-prb"
	projectOwnedByCPRB      = "projects.deckhouse.io/owned-by-cprb"
	virtualTemplateName     = "virtual"
	virtualProjectLabel     = "projects.deckhouse.io/virtual-project"
	defaultVirtualProject   = "default"
	deckhouseVirtualProject = "deckhouse"
)

// ProjectGVK is the Project of multitenancy-manager.
var ProjectGVK = schema.GroupVersionKind{Group: "deckhouse.io", Version: "v1alpha3", Kind: "Project"}

// The reasons of the Served condition of an object whose requiredAccess resolves to nothing.
const (
	// ReasonProjectNotFound: requiredAccess has the scope Project, and the namespace of the object
	// is in no project the module can read. Nobody is let in.
	ReasonProjectNotFound = "ProjectNotFound"
	// ReasonRequiredAccessNotResolved: requiredAccess lists namespaces or projects, and none of them
	// gives access. Nobody is let in.
	ReasonRequiredAccessNotResolved = "RequiredAccessNotResolved"
	// ReasonRequiredAccessTooLarge: requiredAccess comes to more namespaces than the instance checks
	// for one object (maxRecordNamespaces). Nobody is let in.
	ReasonRequiredAccessTooLarge = "RequiredAccessTooLarge"
)

// ProjectReader reads what requiredAccess is resolved against: the namespaces, the projects of
// multitenancy-manager and the service RoleBindings of their grants.
type ProjectReader interface {
	// Namespace returns the namespace; nil when it does not exist.
	Namespace(ctx context.Context, name string) (*metav1.PartialObjectMetadata, error)
	// Project returns the Project; nil when it does not exist or the projects are not read.
	Project(ctx context.Context, name string) (*unstructured.Unstructured, error)
	// GrantBindings returns the service RoleBindings multitenancy-manager fanned the grants of the
	// project out to in the namespace.
	GrantBindings(ctx context.Context, namespace, project string) ([]metav1.PartialObjectMetadata, error)
	// Enabled reports whether projects are read at all: multitenancy-manager is enabled.
	Enabled() bool
}

// accessResolver resolves requiredAccess of the objects of one build of the tables. It keeps what it
// read for the build, so that objects with the same project read it once.
type accessResolver struct {
	reader   ProjectReader
	projects map[string]projectNamespaces
	// refs are the namespaces and projects the objects refer to: an event on one of them builds the
	// tables again.
	refs accessRefs
}

// projectNamespaces is a project as requiredAccess sees it.
type projectNamespaces struct {
	found bool
	// why tells why the project gives no access, for the message; empty when found.
	why        string
	namespaces []string
}

// accessRefs are the namespaces and projects referred to by requiredAccess.
type accessRefs struct {
	namespaces map[string]struct{}
	projects   map[string]struct{}
}

func newAccessRefs() accessRefs {
	return accessRefs{namespaces: map[string]struct{}{}, projects: map[string]struct{}{}}
}

func newAccessResolver(reader ProjectReader) *accessResolver {
	return &accessResolver{reader: reader, projects: map[string]projectNamespaces{}, refs: newAccessRefs()}
}

// resolve returns requiredAccess of a, nil when a has none.
func (r *accessResolver) resolve(ctx context.Context, a Authenticator) (*resolvedAccess, error) {
	access := a.RequiredAccess
	if access == nil {
		return nil, nil
	}
	resolved := &resolvedAccess{status: AccessStatus{Namespaces: []string{}}}
	switch access.Scope {
	case AccessScopeNamespace:
		resolved.groups = [][]string{{a.Namespace}}
	case AccessScopeProject:
		r.refs.namespaces[a.Namespace] = struct{}{}
		project, why, err := r.projectOf(ctx, a.Namespace)
		if err != nil {
			return nil, err
		}
		if project == "" {
			resolved.reason, resolved.message = ReasonProjectNotFound, "requiredAccess has the scope Project, and "+why+". Nobody is let in."
			break
		}
		namespaces, err := r.project(ctx, project)
		if err != nil {
			return nil, err
		}
		if !namespaces.found {
			resolved.reason, resolved.message = ReasonProjectNotFound,
				fmt.Sprintf("requiredAccess has the scope Project, and the project %s of the namespace %s %s. Nobody is let in.", project, a.Namespace, namespaces.why)
			break
		}
		resolved.groups = [][]string{namespaces.namespaces}
	case AccessScopeNamespaces:
		for _, name := range access.Namespaces {
			r.refs.namespaces[name] = struct{}{}
			usable, err := r.usableNamespace(ctx, name)
			if err != nil {
				return nil, err
			}
			if !usable {
				resolved.status.Unresolved = append(resolved.status.Unresolved, name)
				continue
			}
			resolved.groups = append(resolved.groups, []string{name})
		}
		if len(resolved.groups) == 0 {
			resolved.reason, resolved.message = ReasonRequiredAccessNotResolved,
				"None of the namespaces of requiredAccess gives access: "+strings.Join(access.Namespaces, ", ")+". Nobody is let in."
		}
	case AccessScopeProjects:
		for _, name := range access.Projects {
			namespaces, err := r.project(ctx, name)
			if err != nil {
				return nil, err
			}
			if !namespaces.found {
				resolved.status.Unresolved = append(resolved.status.Unresolved, name)
				continue
			}
			resolved.groups = append(resolved.groups, namespaces.namespaces)
		}
		if len(resolved.groups) == 0 {
			resolved.reason, resolved.message = ReasonRequiredAccessNotResolved,
				"None of the projects of requiredAccess gives access: "+strings.Join(access.Projects, ", ")+". Nobody is let in."
		}
	}
	total := 0
	for _, group := range resolved.groups {
		total += len(group)
	}
	if total > maxRecordNamespaces {
		resolved.groups = nil
		resolved.reason, resolved.message = ReasonRequiredAccessTooLarge,
			fmt.Sprintf("requiredAccess comes to %d namespaces, and dex-authenticator checks at most %d. Nobody is let in.", total, maxRecordNamespaces)
		return resolved, nil
	}
	for _, group := range resolved.groups {
		resolved.status.Namespaces = append(resolved.status.Namespaces, group...)
	}
	slices.Sort(resolved.status.Namespaces)
	resolved.status.Namespaces = slices.Compact(resolved.status.Namespaces)
	return resolved, nil
}

// projectOf returns the project of the namespace, or "" and why the namespace is in no real project.
func (r *accessResolver) projectOf(ctx context.Context, namespace string) (string, string, error) {
	ns, err := r.reader.Namespace(ctx, namespace)
	if err != nil {
		return "", "", err
	}
	if ns == nil {
		return "", "the namespace " + namespace + " is not found", nil
	}
	project := ns.Labels[projectLabel]
	switch project {
	case "":
		return "", "the namespace " + namespace + " is in no project", nil
	case defaultVirtualProject, deckhouseVirtualProject:
		return "", "the namespace " + namespace + " is in the virtual project " + project, nil
	}
	return project, "", nil
}

// project returns the namespaces of the project that requiredAccess checks: the namespaces of its
// status that exist and are not being deleted, and that multitenancy-manager has fanned the grants
// of the project out to (grantsReady).
func (r *accessResolver) project(ctx context.Context, name string) (projectNamespaces, error) {
	r.refs.projects[name] = struct{}{}
	if cached, ok := r.projects[name]; ok {
		return cached, nil
	}
	result, err := r.readProject(ctx, name)
	if err != nil {
		return projectNamespaces{}, err
	}
	r.projects[name] = result
	return result, nil
}

func (r *accessResolver) readProject(ctx context.Context, name string) (projectNamespaces, error) {
	if !r.reader.Enabled() {
		return projectNamespaces{why: "is not read: the multitenancy-manager module is disabled"}, nil
	}
	if name == defaultVirtualProject || name == deckhouseVirtualProject {
		return projectNamespaces{why: "is a virtual project"}, nil
	}
	project, err := r.reader.Project(ctx, name)
	if err != nil {
		return projectNamespaces{}, err
	}
	switch {
	case project == nil:
		return projectNamespaces{why: "is not found"}, nil
	case project.GetDeletionTimestamp() != nil:
		return projectNamespaces{why: "is being deleted"}, nil
	case isVirtualProject(project):
		return projectNamespaces{why: "is a virtual project"}, nil
	}

	main, err := r.grantBindings(ctx, name, name)
	if err != nil {
		return projectNamespaces{}, err
	}
	var namespaces []string
	for _, candidate := range statusNamespaces(project) {
		ns, err := r.reader.Namespace(ctx, candidate)
		if err != nil {
			return projectNamespaces{}, err
		}
		// A namespace that is gone, being deleted or taken by another project is not one of it.
		if ns == nil || ns.DeletionTimestamp != nil || ns.Labels[projectLabel] != name {
			continue
		}
		if candidate != name {
			ready, err := r.grantsReady(ctx, name, ns, main)
			if err != nil {
				return projectNamespaces{}, err
			}
			if !ready {
				continue
			}
		}
		namespaces = append(namespaces, candidate)
	}
	if len(namespaces) == 0 {
		return projectNamespaces{why: "has no namespace"}, nil
	}
	slices.Sort(namespaces)
	return projectNamespaces{found: true, namespaces: slices.Compact(namespaces)}, nil
}

// grantsReady reports whether multitenancy-manager has fanned the grants of the project out to the
// namespace: it has every service RoleBinding of a ProjectRoleBinding or a ClusterProjectRoleBinding
// that the main namespace of the project had when the namespace was created. A grant made later
// does not take an older namespace out of the list while it is fanned out.
func (r *accessResolver) grantsReady(ctx context.Context, project string, ns *metav1.PartialObjectMetadata, main []metav1.PartialObjectMetadata) (bool, error) {
	have, err := r.grantBindings(ctx, ns.Name, project)
	if err != nil {
		return false, err
	}
	names := make(map[string]struct{}, len(have))
	for _, binding := range have {
		names[binding.Name] = struct{}{}
	}
	for _, binding := range main {
		if !binding.CreationTimestamp.Before(&ns.CreationTimestamp) {
			continue
		}
		if _, ok := names[binding.Name]; !ok {
			return false, nil
		}
	}
	return true, nil
}

// grantBindings returns the service RoleBindings of the grants of the project in the namespace.
func (r *accessResolver) grantBindings(ctx context.Context, namespace, project string) ([]metav1.PartialObjectMetadata, error) {
	bindings, err := r.reader.GrantBindings(ctx, namespace, project)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(bindings, func(binding metav1.PartialObjectMetadata) bool {
		return binding.Labels[projectOwnedByPRB] == "" && binding.Labels[projectOwnedByCPRB] == ""
	}), nil
}

// isVirtualProject is Project.IsVirtual of multitenancy-manager: a project of the virtual template,
// or a platform project (default, deckhouse) with the virtual-project label.
func isVirtualProject(project *unstructured.Unstructured) bool {
	template, _, _ := unstructured.NestedString(project.Object, "spec", "projectTemplateName")
	if template == virtualTemplateName {
		return true
	}
	name := project.GetName()
	return project.GetLabels()[virtualProjectLabel] == "true" && (name == defaultVirtualProject || name == deckhouseVirtualProject)
}

// statusNamespaces returns the names in status.namespaces of the project. Older controllers stored
// the list as plain names, newer ones as objects with a name and a kind (Main or Additional).
func statusNamespaces(project *unstructured.Unstructured) []string {
	items, _, _ := unstructured.NestedSlice(project.Object, "status", "namespaces")
	names := make([]string, 0, len(items))
	for _, item := range items {
		switch value := item.(type) {
		case string:
			names = append(names, value)
		case map[string]any:
			if name, ok := value["name"].(string); ok {
				names = append(names, name)
			}
		}
	}
	return names
}

// usableNamespace reports whether a namespace exists and is not being deleted.
func (r *accessResolver) usableNamespace(ctx context.Context, name string) (bool, error) {
	ns, err := r.reader.Namespace(ctx, name)
	if err != nil {
		return false, err
	}
	return ns != nil && ns.DeletionTimestamp == nil, nil
}

// cachedProjectReader reads from the cache of the manager: the namespaces and the service
// RoleBindings of multitenancy-manager by their metadata, the Projects in full.
type cachedProjectReader struct {
	client  client.Reader
	enabled bool
}

// NewProjectReader returns the reader of the cache; enabled tells that multitenancy-manager is
// enabled, so that its Projects and RoleBindings are watched.
func NewProjectReader(c client.Reader, enabled bool) ProjectReader {
	return &cachedProjectReader{client: c, enabled: enabled}
}

func (c *cachedProjectReader) Enabled() bool { return c.enabled }

func (c *cachedProjectReader) Namespace(ctx context.Context, name string) (*metav1.PartialObjectMetadata, error) {
	ns := &metav1.PartialObjectMetadata{}
	ns.SetGroupVersionKind(corev1.SchemeGroupVersion.WithKind("Namespace"))
	switch err := c.client.Get(ctx, types.NamespacedName{Name: name}, ns); {
	case apierrors.IsNotFound(err):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("get the namespace %s: %w", name, err)
	}
	return ns, nil
}

func (c *cachedProjectReader) Project(ctx context.Context, name string) (*unstructured.Unstructured, error) {
	if !c.enabled {
		return nil, nil
	}
	project := &unstructured.Unstructured{}
	project.SetGroupVersionKind(ProjectGVK)
	switch err := c.client.Get(ctx, types.NamespacedName{Name: name}, project); {
	case apierrors.IsNotFound(err), meta.IsNoMatchError(err):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("get the project %s: %w", name, err)
	}
	return project, nil
}

func (c *cachedProjectReader) GrantBindings(ctx context.Context, namespace, project string) ([]metav1.PartialObjectMetadata, error) {
	if !c.enabled {
		return nil, nil
	}
	list := &metav1.PartialObjectMetadataList{}
	list.SetGroupVersionKind(rbacRoleBindingListGVK)
	if err := c.client.List(ctx, list, client.InNamespace(namespace), client.MatchingLabels{
		projectHeritageLabel: projectHeritageValue,
		projectLabel:         project,
	}); err != nil {
		return nil, fmt.Errorf("list the RoleBindings of the project %s in the namespace %s: %w", project, namespace, err)
	}
	return list.Items, nil
}

var (
	rbacRoleBindingGVK     = schema.GroupVersionKind{Group: "rbac.authorization.k8s.io", Version: "v1", Kind: "RoleBinding"}
	rbacRoleBindingListGVK = schema.GroupVersionKind{Group: "rbac.authorization.k8s.io", Version: "v1", Kind: "RoleBindingList"}
)
