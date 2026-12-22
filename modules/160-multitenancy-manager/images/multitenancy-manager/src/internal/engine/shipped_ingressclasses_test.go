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

package engine

import (
	"slices"
	"testing"

	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"

	"controller/api/v1alpha1"
	"controller/internal/testutil"
)

const legacyIngressClassAnnotation = "kubernetes.io/ingress.class"

// TestShippedIngressClassReferences checks that the shipped ingressclasses references read the class
// of an Ingress from both places the ingress-nginx controller takes it from: spec.ingressClassName and
// the kubernetes.io/ingress.class annotation. Each place has its own reference, because a reference
// selects one field path per resource: an Ingress that names a class in either place, or in both, must
// have every name read.
func TestShippedIngressClassReferences(t *testing.T) {
	var refs []*v1alpha1.GrantableClusterResourceReference
	for _, ref := range testutil.RenderShipped[v1alpha1.GrantableClusterResourceReference](t, "GrantableClusterResourceReference") {
		if ref.Spec.GrantableClusterResourceName == "ingressclasses" {
			refs = append(refs, ref)
		}
	}
	if len(refs) != 2 {
		t.Fatalf("want the spec and the annotation references, got %d", len(refs))
	}

	cases := []struct {
		name       string
		spec, anno string
		want       []string
	}{
		{"spec only", "nginx-internal", "", []string{"nginx-internal"}},
		{"annotation only", "", "nginx-internal", []string{"nginx-internal"}},
		// Possible after an UPDATE: the API server requires the two to be equal on CREATE only.
		{"spec and annotation", "nginx", "nginx-internal", []string{"nginx", "nginx-internal"}},
		{"neither", "", "", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ing := &networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: "app"}}
			if c.spec != "" {
				ing.Spec.IngressClassName = ptr.To(c.spec)
			}
			if c.anno != "" {
				ing.Annotations = map[string]string{legacyIngressClassAnnotation: c.anno}
			}
			obj, err := runtime.DefaultUnstructuredConverter.ToUnstructured(ing)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, ref := range refs {
				if !RuleMatches(ref.Spec.Rule, "networking.k8s.io", "v1", "ingresses") {
					t.Fatalf("%s does not match networking.k8s.io/v1 ingresses", ref.Name)
				}
				fp, ok := SelectFieldPath(ref.Spec.FieldPaths, "networking.k8s.io", "v1", "ingresses")
				if !ok {
					t.Fatalf("%s matches ingresses but has no field path for them", ref.Name)
				}
				if fp.Defaulting != v1alpha1.DefaultingNone {
					t.Fatalf("%s defaults %s with %q; the class of an Ingress is never defaulted here", ref.Name, fp.Path, fp.Defaulting)
				}
				names, err := StringValuesAt(factory(), obj, fp.Path)
				if err != nil {
					t.Fatal(err)
				}
				got = append(got, names...)
			}
			slices.Sort(got)
			if !slices.Equal(got, c.want) {
				t.Fatalf("read %v, want %v", got, c.want)
			}
		})
	}
}

func TestShippedIssuerIngressClassReferences(t *testing.T) {
	solver := func(ingress map[string]any) map[string]any {
		return map[string]any{"http01": map[string]any{"ingress": ingress}}
	}
	obj := map[string]any{"spec": map[string]any{"acme": map[string]any{"solvers": []any{
		solver(map[string]any{"ingressClassName": "public"}),
		solver(map[string]any{"class": "private"}),
		solver(map[string]any{"ingressTemplate": map[string]any{
			"metadata": map[string]any{"annotations": map[string]any{legacyIngressClassAnnotation: "custom"}},
		}}),
	}}}}
	var got []string
	for _, ref := range testutil.RenderCertManager[v1alpha1.GrantableClusterResourceReference](t, "GrantableClusterResourceReference") {
		if ref.Spec.GrantableClusterResourceName != "ingressclasses" {
			continue
		}
		if !RuleMatches(ref.Spec.Rule, "cert-manager.io", "v1", "issuers") {
			t.Fatalf("%s does not match cert-manager.io/v1 issuers", ref.Name)
		}
		fp, ok := SelectFieldPath(ref.Spec.FieldPaths, "cert-manager.io", "v1", "issuers")
		if !ok || fp.Defaulting != v1alpha1.DefaultingNone {
			t.Fatalf("%s must select an Issuer field without defaulting", ref.Name)
		}
		names, err := StringValuesAt(factory(), obj, fp.Path)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, names...)
	}
	slices.Sort(got)
	if want := []string{"custom", "private", "public"}; !slices.Equal(got, want) {
		t.Fatalf("read %v, want %v", got, want)
	}
}

// TestShippedIngressClassCatalogFields projects the shipped ingressclasses catalogFields onto an
// IngressClass with parameters and onto the class Deckhouse creates for an IngressNginxController.
func TestShippedIngressClassCatalogFields(t *testing.T) {
	def := shippedDefinition(t, "ingressclasses")
	ic := &networkingv1.IngressClass{
		TypeMeta:   metav1.TypeMeta{APIVersion: "networking.k8s.io/v1", Kind: "IngressClass"},
		ObjectMeta: metav1.ObjectMeta{Name: "external-lb"},
		Spec: networkingv1.IngressClassSpec{
			Controller: "example.com/ingress-controller",
			Parameters: &networkingv1.IngressClassParametersReference{
				APIGroup: ptr.To("k8s.example.com"),
				Kind:     "IngressParameters",
				Name:     "external-lb",
				Scope:    ptr.To(networkingv1.IngressClassParametersReferenceScopeCluster),
			},
		},
	}
	obj, err := runtime.DefaultUnstructuredConverter.ToUnstructured(ic)
	if err != nil {
		t.Fatal(err)
	}
	assertProjected(t, projected(def.Spec.CatalogFields, obj), map[string]string{
		"controller":     `"example.com/ingress-controller"`,
		"parametersKind": `"IngressParameters"`,
		"parametersName": `"external-lb"`,
	})
	// The class of an IngressNginxController has no parameters, so only the controller is shown.
	nginx := map[string]any{
		"apiVersion": "networking.k8s.io/v1", "kind": "IngressClass",
		"metadata": map[string]any{"name": "nginx", "annotations": map[string]any{"ingressclass.kubernetes.io/is-default-class": "true"}},
		"spec":     map[string]any{"controller": "ingress-nginx.deckhouse.io/nginx"},
	}
	assertProjected(t, projected(def.Spec.CatalogFields, nginx), map[string]string{"controller": `"ingress-nginx.deckhouse.io/nginx"`})
}
