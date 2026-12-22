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

package webhooks

import (
	"slices"
	"testing"
	"time"

	"github.com/go-logr/logr"
	admissionv1 "k8s.io/api/admission/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"controller/api/v1alpha1"
	grantsv1alpha2 "controller/api/v1alpha2"
	"controller/apis/deckhouse.io/v1alpha3"
	"controller/internal/jsonpath"
	"controller/internal/testutil"
)

var (
	ingressGVR = metav1.GroupVersionResource{Group: "networking.k8s.io", Version: "v1", Resource: "ingresses"}
	ingressGVK = metav1.GroupVersionKind{Group: "networking.k8s.io", Version: "v1", Kind: "Ingress"}
)

// shippedIngressClassObjects returns the shipped ingressclasses definition and references, two
// IngressClasses as an ingress-nginx installation has them (nginx is the cluster default) and a
// project namespace labelled env=prod.
func shippedIngressClassObjects(t *testing.T) []client.Object {
	t.Helper()
	objs := []client.Object{
		projectNS("proj", map[string]string{"env": "prod"}),
		&networkingv1.IngressClass{
			ObjectMeta: metav1.ObjectMeta{Name: "nginx", Annotations: map[string]string{"ingressclass.kubernetes.io/is-default-class": "true"}},
			Spec:       networkingv1.IngressClassSpec{Controller: "ingress-nginx.deckhouse.io/nginx"},
		},
		&networkingv1.IngressClass{
			ObjectMeta: metav1.ObjectMeta{Name: "nginx-internal"},
			Spec:       networkingv1.IngressClassSpec{Controller: "ingress-nginx.deckhouse.io/nginx-internal"},
		},
	}
	for _, def := range testutil.RenderShipped[v1alpha1.GrantableClusterResourceDefinition](t, "GrantableClusterResourceDefinition") {
		if def.Name == "ingressclasses" {
			objs = append(objs, def)
		}
	}
	for _, ref := range testutil.RenderShipped[v1alpha1.GrantableClusterResourceReference](t, "GrantableClusterResourceReference") {
		if ref.Spec.GrantableClusterResourceName == "ingressclasses" {
			objs = append(objs, ref)
		}
	}
	if len(objs) != 6 {
		t.Fatalf("want the ingressclasses definition and its two references in the rendered templates, got %d objects", len(objs))
	}
	return objs
}

func ingressClassClient(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{
		corev1.AddToScheme, networkingv1.AddToScheme, v1alpha1.AddToScheme, grantsv1alpha2.AddToScheme, v1alpha3.AddToScheme,
	} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()
}

func ingressClassMapper() meta.RESTMapper {
	m := meta.NewDefaultRESTMapper([]schema.GroupVersion{{Group: "networking.k8s.io", Version: "v1"}})
	m.Add(schema.GroupVersionKind{Group: "networking.k8s.io", Version: "v1", Kind: "Ingress"}, meta.RESTScopeNamespace)
	m.Add(schema.GroupVersionKind{Group: "networking.k8s.io", Version: "v1", Kind: "IngressClass"}, meta.RESTScopeRoot)
	m.Add(schema.GroupVersionKind{Group: "cert-manager.io", Version: "v1", Kind: "Issuer"}, meta.RESTScopeNamespace)
	return m
}

func ingress(t *testing.T, class, annotation string) []byte {
	t.Helper()
	return ingressWithLabel(t, class, annotation, "")
}

// ingressWithLabel is ingress with an app label, to make an UPDATE that changes nothing but metadata.
func ingressWithLabel(t *testing.T, class, annotation, label string) []byte {
	t.Helper()
	md := map[string]any{"name": "app", "namespace": "proj"}
	if label != "" {
		md["labels"] = map[string]any{"app": label}
	}
	if annotation != "" {
		md["annotations"] = map[string]any{"kubernetes.io/ingress.class": annotation}
	}
	spec := map[string]any{"rules": []any{map[string]any{"host": "app.example.com"}}}
	if class != "" {
		spec["ingressClassName"] = class
	}
	return raw(t, map[string]any{"apiVersion": "networking.k8s.io/v1", "kind": "Ingress", "metadata": md, "spec": spec})
}

// TestShippedIngressClasses_DefaultsNeverPatch checks that /defaults leaves the class of an Ingress
// alone with the shipped registration, also when a project default is configured. The case that
// matters is an Ingress with the legacy annotation only: the DefaultIngressClass admission plugin does
// not fill spec.ingressClassName for it, and a value filled in here would differ from the annotation,
// which the API server refuses on CREATE.
func TestShippedIngressClasses_DefaultsNeverPatch(t *testing.T) {
	withDefault := &grantsv1alpha2.ClusterResourceGrantPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "g"},
		Spec: grantsv1alpha2.ClusterResourceGrantPolicySpec{
			NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"env": "prod"}},
			Resources: []v1alpha1.GrantResource{{
				ResourceName: "ingressclasses",
				Allowed:      []string{"nginx-internal"},
				Default:      "nginx-internal",
			}},
		},
	}
	for _, c := range []struct {
		name   string
		policy bool
	}{{"without a policy", false}, {"with a project default", true}} {
		t.Run(c.name, func(t *testing.T) {
			objs := shippedIngressClassObjects(t)
			if c.policy {
				objs = append(objs, withDefault)
			}
			m := NewDefaultsMutator(logr.Discard(), ingressClassClient(t, objs...), ingressClassMapper(), jsonpath.NewWithCache())
			for _, obj := range [][]byte{ingress(t, "", "nginx-internal"), ingress(t, "", "nginx"), ingress(t, "", ""), ingress(t, "nginx", "")} {
				resp := serve(t, m, "/defaults", review(admissionv1.Create, ingressGVR, ingressGVK, "proj", "app", obj, nil))
				if !resp.Allowed || len(resp.Patch) != 0 {
					t.Fatalf("%s: want no patch, got allowed=%v patch=%s", obj, resp.Allowed, resp.Patch)
				}
			}
		})
	}
}

// TestShippedIngressClasses_MissingClass checks an Ingress that reaches the webhook without any class:
// on an UPDATE that clears both places (the DefaultIngressClass plugin acts on CREATE only), and on a
// CREATE when no IngressClass is marked is-default-class (otherwise the plugin fills the class in).
// Such an Ingress is served by the controllers of the nginx class, which run with
// --watch-ingress-without-class, whichever class is the cluster default, so it is decided by whether
// the project may use nginx. The default class does not decide it: the nginx IngressClass may lack
// is-default-class (an IngressClass the administrator brings with the
// ingress-class.deckhouse.io/external label), and another, newer class may carry it.
func TestShippedIngressClasses_MissingClass(t *testing.T) {
	policy := func(allowed ...string) *grantsv1alpha2.ClusterResourceGrantPolicy {
		return &grantsv1alpha2.ClusterResourceGrantPolicy{
			ObjectMeta: metav1.ObjectMeta{Name: "g"},
			Spec: grantsv1alpha2.ClusterResourceGrantPolicySpec{
				NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"env": "prod"}},
				Resources:         []v1alpha1.GrantResource{{ResourceName: "ingressclasses", Allowed: allowed}},
			},
		}
	}
	// objects leaves is-default-class on the named classes only. nginx-internal is the newer class, so
	// it is the one the DefaultIngressClass plugin chooses when both carry the annotation.
	objects := func(defaults []string, allowed []string) []client.Object {
		objs := shippedIngressClassObjects(t)
		for _, obj := range objs {
			ic, ok := obj.(*networkingv1.IngressClass)
			if !ok {
				continue
			}
			ic.Annotations = nil
			if slices.Contains(defaults, ic.Name) {
				ic.Annotations = map[string]string{"ingressclass.kubernetes.io/is-default-class": "true"}
			}
			ic.CreationTimestamp = metav1.NewTime(time.Unix(1000, 0))
			if ic.Name == "nginx-internal" {
				ic.CreationTimestamp = metav1.NewTime(time.Unix(2000, 0))
			}
		}
		if allowed != nil {
			objs = append(objs, policy(allowed...))
		}
		return objs
	}
	for _, c := range []struct {
		name     string
		defaults []string
		allowed  []string // nil: no policy
		want     bool
	}{
		{"without a policy", []string{"nginx"}, nil, true},
		{"nginx is the default and allowed", []string{"nginx"}, []string{"nginx"}, true},
		{"nginx is the default and not allowed", []string{"nginx"}, []string{"nginx-internal"}, false},
		{"no default class, nginx allowed", nil, []string{"nginx"}, true},
		// The nginx controllers serve the Ingress although no class is the default.
		{"no default class, nginx not allowed", nil, []string{"nginx-internal"}, false},
		// The newer default is the allowed nginx-internal, but the nginx controllers serve the Ingress.
		{"nginx and a newer default allowed, nginx not allowed", []string{"nginx", "nginx-internal"}, []string{"nginx-internal"}, false},
		{"another class is the only default, nginx not allowed", []string{"nginx-internal"}, []string{"nginx-internal"}, false},
		// The other way round: the default is not allowed, but the class that serves the Ingress is.
		{"another class is the only default, nginx allowed", []string{"nginx-internal"}, []string{"nginx"}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			v := NewIsGrantedValidator(logr.Discard(), ingressClassClient(t, objects(c.defaults, c.allowed)...), ingressClassMapper(), jsonpath.NewWithCache())
			type request struct {
				op             admissionv1.Operation
				newObj, oldObj []byte
			}
			requests := []request{{admissionv1.Update, ingress(t, "", ""), ingress(t, "nginx-internal", "nginx-internal")}}
			if len(c.defaults) == 0 {
				requests = append(requests, request{admissionv1.Create, ingress(t, "", ""), nil})
			}
			for _, r := range requests {
				resp := serve(t, v, "/is-granted", review(r.op, ingressGVR, ingressGVK, "proj", "app", r.newObj, r.oldObj))
				if resp.Allowed != c.want {
					t.Errorf("%s without a class: allowed=%v, want %v (%v)", r.op, resp.Allowed, c.want, resp.Result)
				}
			}
		})
	}
}

// TestShippedIngressClasses_IsGranted checks both registered places of the class: without a policy
// every class stays available (NFR R4), and with a policy that allows nginx-internal only, a class
// named in spec.ingressClassName or in the annotation is refused alike.
func TestShippedIngressClasses_IsGranted(t *testing.T) {
	t.Run("without a policy", func(t *testing.T) {
		v := NewIsGrantedValidator(logr.Discard(), ingressClassClient(t, shippedIngressClassObjects(t)...), ingressClassMapper(), jsonpath.NewWithCache())
		for _, obj := range [][]byte{ingress(t, "nginx", ""), ingress(t, "", "nginx"), ingress(t, "", "istio"), ingress(t, "", "")} {
			if resp := serve(t, v, "/is-granted", review(admissionv1.Create, ingressGVR, ingressGVK, "proj", "app", obj, nil)); !resp.Allowed {
				t.Fatalf("%s must be allowed without a policy: %v", obj, resp.Result)
			}
		}
	})

	t.Run("with an allow list", func(t *testing.T) {
		policy := &grantsv1alpha2.ClusterResourceGrantPolicy{
			ObjectMeta: metav1.ObjectMeta{Name: "g"},
			Spec: grantsv1alpha2.ClusterResourceGrantPolicySpec{
				NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"env": "prod"}},
				Resources:         []v1alpha1.GrantResource{{ResourceName: "ingressclasses", Allowed: []string{"nginx-internal"}}},
			},
		}
		v := NewIsGrantedValidator(logr.Discard(), ingressClassClient(t, append(shippedIngressClassObjects(t), policy)...), ingressClassMapper(), jsonpath.NewWithCache())
		for _, c := range []struct {
			class, annotation string
			allowed           bool
		}{
			{"nginx-internal", "", true},
			{"", "nginx-internal", true},
			{"nginx-internal", "nginx-internal", true},
			// The class the DefaultIngressClass plugin fills in is checked like a class the user set.
			{"nginx", "", false},
			{"", "nginx", false},
			// Both places are checked even when they differ.
			{"nginx-internal", "nginx", false},
			// A class that does not exist is not on the allow list either.
			{"missing", "", false},
			{"", "missing", false},
			// No class at all (the DefaultIngressClass plugin fills the default in before the webhooks,
			// so this reaches the webhook only when it did not): decided as the cluster default, nginx.
			{"", "", false},
		} {
			resp := serve(t, v, "/is-granted", review(admissionv1.Create, ingressGVR, ingressGVK, "proj", "app", ingress(t, c.class, c.annotation), nil))
			if resp.Allowed != c.allowed {
				t.Fatalf("class %q, annotation %q: allowed=%v, want %v (%v)", c.class, c.annotation, resp.Allowed, c.allowed, resp.Result)
			}
		}

		// On UPDATE each path is grandfathered on its own: the API server no longer requires the two
		// places to match, so changing the annotation alone to a class that is not available is refused,
		// while an annotation the Ingress already had stays.
		for _, c := range []struct {
			name           string
			oldObj, newObj []byte
			allowed        bool
		}{
			{"annotation changed to an unavailable class", ingress(t, "nginx-internal", "nginx-internal"), ingress(t, "nginx-internal", "nginx"), false},
			{"unavailable annotation kept", ingress(t, "", "nginx"), ingress(t, "", "nginx"), true},
			{"spec cleared, unavailable annotation kept", ingress(t, "nginx", "nginx"), ingress(t, "", "nginx"), true},
			{"spec changed to an unavailable class, annotation unchanged", ingress(t, "nginx-internal", "nginx-internal"), ingress(t, "nginx", "nginx-internal"), false},
			// An Ingress left without any class is served by the controller of the default class
			// (--watch-ingress-without-class), so the missingPath decides it as the cluster default, nginx.
			{"field and annotation cleared", ingress(t, "nginx-internal", "nginx-internal"), ingress(t, "", ""), false},
			// An Ingress that already had no class is not counted again.
			{"no class before and after", ingressWithLabel(t, "", "", "old"), ingressWithLabel(t, "", "", "new"), true},
		} {
			resp := serve(t, v, "/is-granted", review(admissionv1.Update, ingressGVR, ingressGVK, "proj", "app", c.newObj, c.oldObj))
			if resp.Allowed != c.allowed {
				t.Fatalf("%s: allowed=%v, want %v (%v)", c.name, resp.Allowed, c.allowed, resp.Result)
			}
		}
	})
}

func TestIsGranted_IssuerHTTP01Solvers(t *testing.T) {
	gvr := metav1.GroupVersionResource{Group: "cert-manager.io", Version: "v1", Resource: "issuers"}
	gvk := metav1.GroupVersionKind{Group: gvr.Group, Version: gvr.Version, Kind: "Issuer"}
	objs := shippedIngressClassObjects(t)
	for _, ref := range testutil.RenderCertManager[v1alpha1.GrantableClusterResourceReference](t, "GrantableClusterResourceReference") {
		if ref.Spec.GrantableClusterResourceName == "ingressclasses" {
			objs = append(objs, ref)
		}
	}
	unrestricted := NewIsGrantedValidator(logr.Discard(), ingressClassClient(t, objs...), ingressClassMapper(), jsonpath.NewWithCache())
	objs = append(objs, &grantsv1alpha2.ClusterResourceGrantPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "g"},
		Spec: grantsv1alpha2.ClusterResourceGrantPolicySpec{
			NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"env": "prod"}},
			Resources:         []v1alpha1.GrantResource{{ResourceName: "ingressclasses", Allowed: []string{"nginx-internal"}, Default: "nginx-internal"}},
		},
	})
	cl := ingressClassClient(t, objs...)
	restricted := NewIsGrantedValidator(logr.Discard(), cl, ingressClassMapper(), jsonpath.NewWithCache())
	defaults := NewDefaultsMutator(logr.Discard(), cl, ingressClassMapper(), jsonpath.NewWithCache())
	solver := func(ingress map[string]any) map[string]any {
		return map[string]any{"http01": map[string]any{"ingress": ingress}}
	}
	annotation := func(name string) map[string]any {
		return map[string]any{"ingressTemplate": map[string]any{
			"metadata": map[string]any{"annotations": map[string]any{"kubernetes.io/ingress.class": name}},
		}}
	}
	for field, withClass := range map[string]func(string) map[string]any{
		"ingressClassName": func(name string) map[string]any { return map[string]any{"ingressClassName": name} },
		"class":            func(name string) map[string]any { return map[string]any{"class": name} },
		"annotation":       annotation,
	} {
		t.Run(field, func(t *testing.T) {
			issuer := func(ingress map[string]any) []byte {
				return raw(t, map[string]any{"spec": map[string]any{"acme": map[string]any{
					"solvers": []any{solver(map[string]any{}), solver(ingress)},
				}}})
			}
			allowed := issuer(withClass("nginx-internal"))
			denied := issuer(withClass("nginx"))
			empty := issuer(map[string]any{})
			check := func(v *IsGrantedValidator, old, obj []byte, want bool) {
				t.Helper()
				op := admissionv1.Create
				if old != nil {
					op = admissionv1.Update
				}
				resp := serve(t, v, "/is-granted", review(op, gvr, gvk, "proj", "issuer", obj, old))
				if resp.Allowed != want {
					t.Fatalf("%s: allowed = %v, want %v: %v", op, resp.Allowed, want, resp.Result)
				}
			}
			check(unrestricted, nil, denied, true)
			check(restricted, nil, empty, true)
			resp := serve(t, defaults, "/defaults", review(admissionv1.Create, gvr, gvk, "proj", "issuer", empty, nil))
			if !resp.Allowed || len(resp.Patch) != 0 {
				t.Fatalf("expected no class default, got %+v", resp)
			}
			check(restricted, nil, allowed, true)
			check(restricted, nil, denied, false)
			check(restricted, allowed, denied, false)
			check(restricted, denied, allowed, true)
			if field != "annotation" {
				override := annotation("nginx")
				override[field] = "nginx-internal"
				check(restricted, nil, issuer(override), false)
				check(restricted, allowed, issuer(override), false)
			}
			// A previously accepted name in another field is a new reference.
			switch field {
			case "ingressClassName":
				check(restricted, issuer(map[string]any{"class": "nginx"}), denied, false)
			case "class":
				check(restricted, issuer(annotation("nginx")), denied, false)
			}
			check(restricted, denied, denied, true)
		})
	}
}
