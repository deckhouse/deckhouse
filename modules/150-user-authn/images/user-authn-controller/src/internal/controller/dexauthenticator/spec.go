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
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	"user-authn-controller/internal/controller"
	"user-authn-controller/internal/naming"
)

const (
	// defaultKeepUsersLoggedInFor is spec.keepUsersLoggedInFor of an object that does not set it.
	defaultKeepUsersLoggedInFor = "168h"

	labelHeritage = "heritage"
	heritageValue = "deckhouse"
)

// ListenerSet is the ListenerSet of the Gateway API the route of an application is attached to.
type ListenerSet struct {
	Name        string
	Namespace   string
	SectionName string
}

// Application is one application of a DexAuthenticator: a host and how requests get to it.
type Application struct {
	Domain                string
	IngressClassName      string
	IngressSecretName     string
	SignOutURL            string
	WhitelistSourceRanges []string
	ListenerSet           ListenerSet
}

// Permission is spec.requiredPermission: a permission a user must have in the namespace of the
// object, the resource attributes of a SubjectAccessReview there.
type Permission struct {
	Group       string `json:"group"`
	Resource    string `json:"resource"`
	Verb        string `json:"verb"`
	Subresource string `json:"subresource,omitempty"`
	Name        string `json:"name,omitempty"`
	// ClusterScoped tells that the resource is not namespaced, so that the instance reviews the
	// permission without the namespace of the object (patch 021 of the image). The reconciler sets
	// it from the discovery of the API server; the object has no such field.
	ClusterScoped bool `json:"clusterScoped,omitempty"`
}

// namesNamespace reports whether the API server authorizes a request with the permission in the
// namespace the object is in, so that it is reviewed there although namespaces are cluster-scoped.
// The API server takes the namespace from the path (requestinfo.go of k8s.io/apiserver): a request to
// /api/v1/namespaces/<name>, to its status or to its finalize is authorized in the namespace <name>,
// and a RoleBinding there grants it. Its verb comes from the method (create, get, update, patch,
// delete) or from the prefix /watch/ or /proxy/; a proxy request has no subresource. A list, a watch
// or a deletecollection of the collection, with a field selector on the name too, carries no
// namespace, and no request carries any other verb or subresource of a namespace in its path.
func (p Permission) namesNamespace(namespace string) bool {
	if p.Group != "" || p.Resource != "namespaces" || p.Name != namespace {
		return false
	}
	switch p.Subresource {
	case "":
		return slices.Contains(namedNamespaceVerbs, p.Verb) || p.Verb == "proxy"
	case "status", "finalize":
		return slices.Contains(namedNamespaceVerbs, p.Verb)
	default:
		return false
	}
}

// namedNamespaceVerbs are the verbs of a request to a namespace or to its subresource by the name in
// the path.
var namedNamespaceVerbs = []string{"create", "get", "update", "patch", "delete", "watch"}

// validate checks what the schema of the CRD checks, for an object the API server took before the
// schema had the field or with the validation of the schema off: a permission the instance would
// ask the API server about in another form than the user wrote it must not be checked at all.
func (p Permission) validate() error {
	switch {
	case !verbPattern.MatchString(p.Verb):
		return fmt.Errorf("requiredPermission.verb %q is not a verb in lower case", p.Verb)
	case !resourcePattern.MatchString(p.Resource):
		return fmt.Errorf("requiredPermission.resource %q is not the plural name of a resource", p.Resource)
	case p.Subresource != "" && !resourcePattern.MatchString(p.Subresource):
		return fmt.Errorf("requiredPermission.subresource %q is not the name of a subresource", p.Subresource)
	case p.Group != "" && !groupPattern.MatchString(p.Group):
		return fmt.Errorf("requiredPermission.group %q is not the name of an API group", p.Group)
	case utf8.RuneCountInString(p.Name) > maxPermissionName:
		// maxLength of the schema counts characters, not bytes.
		return fmt.Errorf("requiredPermission.name is longer than %d characters", maxPermissionName)
	}
	return nil
}

// The patterns of the fields of spec.requiredPermission, as the CRD has them.
var (
	verbPattern     = regexp.MustCompile(`^[a-z]{1,63}$`)
	resourcePattern = regexp.MustCompile(`^[a-z0-9-]{1,253}$`)
	groupPattern    = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`)
)

const maxPermissionName = 253

// Authenticator is a decoded DexAuthenticator.
type Authenticator struct {
	Name      string
	Namespace string
	UID       types.UID
	Created   time.Time
	// Generation is the generation of the object the fields were decoded from.
	Generation int64

	// Module tells an object of a Deckhouse module from one of a user; only the telemetry reads it.
	Module bool
	// AllowAccessToKubernetes puts the audience of the Kubernetes API into the ID tokens of the
	// object. The kubernetesclient reconciler puts its client into trustedPeers by the same
	// annotation.
	AllowAccessToKubernetes bool

	// Applications are the applications in the order of the object: the name of the route of every
	// application but the first carries a hash of its domain.
	Applications []Application

	SendAuthorizationHeader bool
	KeepUsersLoggedInFor    string
	AllowedEmails           []string
	AllowedGroups           []string
	AllowedProviders        []string
	HighAvailability        *bool

	// RequiredPermission is the permission a user must have in the namespace of the object; nil
	// when the object asks for none.
	RequiredPermission *Permission
	// PermissionUnlisted tells that the discovery of the API server answers for the group of
	// RequiredPermission in full and does not list its resource. The reconciler sets it from the
	// discovery; the object has no such field.
	PermissionUnlisted bool
	// RequiredAccess lets in only the users the permission-browser of user-authz finds access for
	// to the namespaces it names; nil when the object asks for none.
	RequiredAccess *RequiredAccess
	// Access is RequiredAccess resolved against the namespaces and projects of the cluster. The
	// reconciler of the tables sets it; the object has no such field.
	Access *resolvedAccess
}

// restricted reports whether the object asks for a check of the user beyond its lists: one the
// instance has to apply on every request.
func (a Authenticator) restricted() bool {
	return a.RequiredPermission != nil || a.RequiredAccess != nil
}

// The fields of a record the instance reports it applies (patch 021 of the image).
const (
	fieldRequiredPermission = "requiredPermission"
	fieldRequiredAccess     = "requiredAccess"
	// fieldRequiredAccessUnavailable is requiredAccess.unavailable of a record: a pod that does
	// not report it refuses a table with it.
	fieldRequiredAccessUnavailable = "requiredAccessUnavailable"
)

// checkFields are the fields of the record of the object its instance has to apply.
func (a Authenticator) checkFields() []string {
	var fields []string
	if a.RequiredPermission != nil {
		fields = append(fields, fieldRequiredPermission)
	}
	if a.RequiredAccess != nil {
		fields = append(fields, fieldRequiredAccess)
	}
	return fields
}

// isModuleObject reports whether the object belongs to a Deckhouse module, by the heritage label
// the modules put on their objects.
func isModuleObject(obj *unstructured.Unstructured) bool {
	return obj.GetLabels()[labelHeritage] == heritageValue
}

// permissionResource writes the resource of a permission as kubectl does: resource.group.
func permissionResource(p *Permission) string {
	if p.Group == "" {
		return p.Resource
	}
	return p.Resource + "." + p.Group
}

// unlistedPermissionWarning tells the owner that the resource of the permission is not in the
// discovery: the instance checks the permission as one on a cluster-wide resource, which is
// fail-closed, and a typo in the name gives every user without a ClusterRoleBinding a 403.
func unlistedPermissionWarning(p *Permission) string {
	return fmt.Sprintf("The discovery of the API server does not list the resource %s of requiredPermission, "+
		"so the permission is checked as one on a cluster-wide resource: only a ClusterRoleBinding grants it. "+
		"Check the resource and the group for a typo.", permissionResource(p))
}

func clonePermission(p *Permission) *Permission {
	if p == nil {
		return nil
	}
	c := *p
	return &c
}

// Key names the object in the table of its instance, in the logs and in the messages.
func (a Authenticator) Key() types.NamespacedName {
	return types.NamespacedName{Namespace: a.Namespace, Name: a.Name}
}

// Instance is the shared dex-authenticator instance that serves the object.
func (a Authenticator) Instance() string {
	return naming.AuthenticatorInstance(a.Namespace)
}

// routesByHost reports whether an application of the object on host is published through the
// Gateway API. The request of an HTTPRoute reaches the instance with the host of the application
// and nothing that names the object, so the instance can choose the object by that host only.
func (a Authenticator) routesByHost(host string) bool {
	for _, app := range a.Applications {
		if app.ListenerSet.Name != "" && strings.EqualFold(app.Domain, host) {
			return true
		}
	}
	return false
}

// ingressClasses are the Ingress classes the applications of the object on host are published
// through.
func (a Authenticator) ingressClasses(host string) []string {
	var classes []string
	for _, app := range a.Applications {
		if app.IngressClassName != "" && strings.EqualFold(app.Domain, host) && !slices.Contains(classes, app.IngressClassName) {
			classes = append(classes, app.IngressClassName)
		}
	}
	return classes
}

// ClientID is the id of the Dex client of the object.
func (a Authenticator) ClientID() string {
	return naming.DexAuthenticatorClientID(a.Name, a.Namespace)
}

// listenerSetV1 is the gatewayAPI of an additional application, and of v2alpha1.
type listenerSetV1 struct {
	Name        string `json:"httpRouteListenerSetName"`
	Namespace   string `json:"httpRouteListenerSetNamespace"`
	SectionName string `json:"httpRouteListenerSetSectionName"`
}

// specV1 is the spec of the stored version of a DexAuthenticator, v1: the first application is
// in the spec itself, the others in additionalApplications. The reconcilers read the stored
// version, so that listing the objects does not depend on the conversion webhook.
type specV1 struct {
	ApplicationDomain                       string   `json:"applicationDomain"`
	ApplicationIngressClassName             string   `json:"applicationIngressClassName"`
	ApplicationIngressCertificateSecretName string   `json:"applicationIngressCertificateSecretName"`
	SignOutURL                              string   `json:"signOutURL"`
	WhitelistSourceRanges                   []string `json:"whitelistSourceRanges"`
	GatewayAPI                              struct {
		Name        string `json:"applicationHTTPRouteListenerSetName"`
		Namespace   string `json:"applicationHTTPRouteListenerSetNamespace"`
		SectionName string `json:"applicationHTTPRouteListenerSetSectionName"`
	} `json:"gatewayAPI"`
	AdditionalApplications []struct {
		Domain                string        `json:"domain"`
		IngressClassName      string        `json:"ingressClassName"`
		IngressSecretName     string        `json:"ingressSecretName"`
		SignOutURL            string        `json:"signOutURL"`
		WhitelistSourceRanges []string      `json:"whitelistSourceRanges"`
		GatewayAPI            listenerSetV1 `json:"gatewayAPI"`
	} `json:"additionalApplications"`

	SendAuthorizationHeader bool     `json:"sendAuthorizationHeader"`
	KeepUsersLoggedInFor    string   `json:"keepUsersLoggedInFor"`
	AllowedEmails           []string `json:"allowedEmails"`
	AllowedGroups           []string `json:"allowedGroups"`
	AllowedProviders        []string `json:"allowedProviders"`
	HighAvailability        *bool    `json:"highAvailability"`

	RequiredPermission *Permission     `json:"requiredPermission"`
	RequiredAccess     *RequiredAccess `json:"requiredAccess"`
}

// Decode reads a DexAuthenticator of the stored version.
func Decode(obj *unstructured.Unstructured) (Authenticator, error) {
	var decoded struct {
		Spec specV1 `json:"spec"`
	}
	if err := controller.DecodeInto(obj, &decoded); err != nil {
		return Authenticator{}, fmt.Errorf("decode DexAuthenticator %s/%s: %w", obj.GetNamespace(), obj.GetName(), err)
	}
	spec := decoded.Spec

	a := Authenticator{
		Name:                    obj.GetName(),
		Namespace:               obj.GetNamespace(),
		UID:                     obj.GetUID(),
		Created:                 obj.GetCreationTimestamp().Time,
		Generation:              obj.GetGeneration(),
		Module:                  isModuleObject(obj),
		SendAuthorizationHeader: spec.SendAuthorizationHeader,
		KeepUsersLoggedInFor:    spec.KeepUsersLoggedInFor,
		AllowedEmails:           spec.AllowedEmails,
		AllowedGroups:           spec.AllowedGroups,
		AllowedProviders:        spec.AllowedProviders,
		HighAvailability:        spec.HighAvailability,
		RequiredPermission:      spec.RequiredPermission,
		RequiredAccess:          spec.RequiredAccess,
	}
	// A value that is not a boolean gives no access: it must not hand out tokens kube-apiserver accepts.
	a.AllowAccessToKubernetes, _ = controller.AllowsAccessToKubernetes(obj.GetAnnotations(), controller.DexAuthenticatorAllowAccessToKubernetesAnnotation)
	if a.KeepUsersLoggedInFor == "" {
		a.KeepUsersLoggedInFor = defaultKeepUsersLoggedInFor
	}

	a.Applications = append(a.Applications, Application{
		Domain:                spec.ApplicationDomain,
		IngressClassName:      spec.ApplicationIngressClassName,
		IngressSecretName:     spec.ApplicationIngressCertificateSecretName,
		SignOutURL:            spec.SignOutURL,
		WhitelistSourceRanges: spec.WhitelistSourceRanges,
		ListenerSet: ListenerSet{
			Name:        spec.GatewayAPI.Name,
			Namespace:   spec.GatewayAPI.Namespace,
			SectionName: spec.GatewayAPI.SectionName,
		},
	})
	for _, app := range spec.AdditionalApplications {
		a.Applications = append(a.Applications, Application{
			Domain:                app.Domain,
			IngressClassName:      app.IngressClassName,
			IngressSecretName:     app.IngressSecretName,
			SignOutURL:            app.SignOutURL,
			WhitelistSourceRanges: app.WhitelistSourceRanges,
			ListenerSet:           ListenerSet(app.GatewayAPI),
		})
	}

	for i, app := range a.Applications {
		if app.Domain == "" {
			return Authenticator{}, fmt.Errorf("DexAuthenticator %s/%s: application %d has no domain", a.Namespace, a.Name, i)
		}
		if strings.ContainsAny(app.Domain, "/:@ ") {
			return Authenticator{}, fmt.Errorf("DexAuthenticator %s/%s: application %d: %q is not a DNS name", a.Namespace, a.Name, i, app.Domain)
		}
	}
	if a.RequiredPermission != nil {
		// Never from the object: the schema has no such field, and the reconciler decides it.
		a.RequiredPermission.ClusterScoped = false
		if err := a.RequiredPermission.validate(); err != nil {
			return Authenticator{}, fmt.Errorf("DexAuthenticator %s/%s: %w", a.Namespace, a.Name, err)
		}
	}
	if a.RequiredAccess != nil {
		// The schema defaults the scope; an object the API server took before it did has none.
		if a.RequiredAccess.Scope == "" {
			a.RequiredAccess.Scope = AccessScopeNamespace
		}
		if err := a.RequiredAccess.validate(); err != nil {
			return Authenticator{}, fmt.Errorf("DexAuthenticator %s/%s: %w", a.Namespace, a.Name, err)
		}
	}
	if _, err := time.ParseDuration(a.KeepUsersLoggedInFor); err != nil {
		return Authenticator{}, errors.Join(fmt.Errorf("DexAuthenticator %s/%s: keepUsersLoggedInFor", a.Namespace, a.Name), err)
	}

	return a, nil
}
