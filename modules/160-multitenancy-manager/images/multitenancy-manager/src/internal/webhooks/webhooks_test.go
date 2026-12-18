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
	"bytes"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-logr/logr"
	admissionv1 "k8s.io/api/admission/v1"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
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
	"controller/internal/naming"
)

func newClient(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{
		corev1.AddToScheme, storagev1.AddToScheme, v1alpha1.AddToScheme, grantsv1alpha2.AddToScheme, v1alpha3.AddToScheme,
	} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()
}

func testMapper() meta.RESTMapper {
	m := meta.NewDefaultRESTMapper([]schema.GroupVersion{
		{Group: "", Version: "v1"},
		{Group: "storage.k8s.io", Version: "v1"},
	})
	m.Add(schema.GroupVersionKind{Group: "", Version: "v1", Kind: "Service"}, meta.RESTScopeNamespace)
	m.Add(schema.GroupVersionKind{Group: "", Version: "v1", Kind: "PersistentVolumeClaim"}, meta.RESTScopeNamespace)
	m.Add(schema.GroupVersionKind{Group: "storage.k8s.io", Version: "v1", Kind: "StorageClass"}, meta.RESTScopeRoot)
	return m
}

// projectNS is the main namespace of the project of the same name, labelled the way the controller
// labels it.
func projectNS(name string, labels map[string]string) *corev1.Namespace {
	l := map[string]string{naming.ProjectLabel: name}
	maps.Copy(l, labels)
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: l}}
}

func serve(t *testing.T, h http.Handler, path string, review admissionv1.AdmissionReview) *admissionv1.AdmissionResponse {
	t.Helper()
	body, err := json.Marshal(review)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	out := &admissionv1.AdmissionReview{}
	if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.Response == nil {
		t.Fatal("nil response")
	}
	return out.Response
}

func raw(t *testing.T, obj map[string]any) []byte {
	t.Helper()
	b, err := json.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func review(op admissionv1.Operation, gvr metav1.GroupVersionResource, gvk metav1.GroupVersionKind, ns, name string, newRaw, oldRaw []byte) admissionv1.AdmissionReview {
	return admissionv1.AdmissionReview{Request: &admissionv1.AdmissionRequest{
		UID:       "1",
		Namespace: ns,
		Name:      name,
		Operation: op,
		Resource:  gvr,
		Kind:      gvk,
		Object:    runtime.RawExtension{Raw: newRaw},
		OldObject: runtime.RawExtension{Raw: oldRaw},
	}}
}

var (
	svcGVR = metav1.GroupVersionResource{Group: "", Version: "v1", Resource: "services"}
	svcGVK = metav1.GroupVersionKind{Group: "", Version: "v1", Kind: "Service"}
	pvcGVR = metav1.GroupVersionResource{Group: "", Version: "v1", Resource: "persistentvolumeclaims"}
	pvcGVK = metav1.GroupVersionKind{Group: "", Version: "v1", Kind: "PersistentVolumeClaim"}
)

// lbDef is a value-backed definition for loadBalancerClass with the given baseline availability.
func lbDef(defAvail v1alpha1.AvailabilityDefault) *v1alpha1.GrantableClusterResourceDefinition {
	return &v1alpha1.GrantableClusterResourceDefinition{
		ObjectMeta: metav1.ObjectMeta{Name: "loadbalancerclasses"},
		Spec:       v1alpha1.GrantableClusterResourceDefinitionSpec{DefaultAvailability: defAvail},
	}
}

// lbRef is the Service.spec.loadBalancerClass validation path with the given defaulting mode.
func lbRef(defaulting v1alpha1.DefaultingMode) *v1alpha1.GrantableClusterResourceReference {
	return &v1alpha1.GrantableClusterResourceReference{
		ObjectMeta: metav1.ObjectMeta{Name: "loadbalancerclasses-service"},
		Spec: v1alpha1.GrantableClusterResourceReferenceSpec{
			GrantableClusterResourceName: "loadbalancerclasses",
			Rule:                         v1alpha1.UsageRule{APIGroups: []string{""}, APIVersions: []string{"v1"}, Resources: []string{"services"}},
			FieldPaths: []v1alpha1.FieldPath{{
				Path:       "$.spec.loadBalancerClass",
				Match:      &v1alpha1.MatchPredicate{FieldPath: "$.spec.type", Equals: "LoadBalancer"},
				Defaulting: defaulting,
			}},
		},
	}
}

func lbGrant() *grantsv1alpha2.ClusterResourceGrantPolicy {
	return &grantsv1alpha2.ClusterResourceGrantPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "g"},
		Spec: grantsv1alpha2.ClusterResourceGrantPolicySpec{
			NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"env": "prod"}},
			Resources: []v1alpha1.GrantResource{{
				ResourceName: "loadbalancerclasses",
				Allowed:      []string{"external", "internal"},
				Default:      "internal",
			}},
		},
	}
}

func lbService(class, typ string) []byte {
	b, _ := json.Marshal(map[string]any{
		"apiVersion": "v1", "kind": "Service",
		"metadata": map[string]any{"name": "s", "namespace": "proj"},
		"spec":     map[string]any{"type": typ, "loadBalancerClass": class},
	})
	return b
}

func isGranted(t *testing.T, objs ...client.Object) *IsGrantedValidator {
	return NewIsGrantedValidator(logr.Discard(), newClient(t, objs...), testMapper(), jsonpath.NewWithCache())
}

func TestIsGranted_ValueBacked_AllowDeny(t *testing.T) {
	v := isGranted(t, projectNS("proj", map[string]string{"env": "prod"}), lbDef(v1alpha1.AvailabilityNone), lbRef(v1alpha1.DefaultingNone), lbGrant())

	if resp := serve(t, v, "/is-granted", review(admissionv1.Create, svcGVR, svcGVK, "proj", "s", lbService("external", "LoadBalancer"), nil)); !resp.Allowed {
		t.Fatalf("external should be allowed: %v", resp.Result)
	}
	if resp := serve(t, v, "/is-granted", review(admissionv1.Create, svcGVR, svcGVK, "proj", "s", lbService("forbidden", "LoadBalancer"), nil)); resp.Allowed {
		t.Fatal("forbidden class must be denied under None default")
	}
	// match guard false (ClusterIP) → not governed → allow.
	if resp := serve(t, v, "/is-granted", review(admissionv1.Create, svcGVR, svcGVK, "proj", "s", lbService("forbidden", "ClusterIP"), nil)); !resp.Allowed {
		t.Fatal("non-LoadBalancer service must be allowed (guard false)")
	}
}

func TestIsGranted_DefaultAll_AllowsUngranted(t *testing.T) {
	v := isGranted(t, projectNS("proj", map[string]string{"env": "prod"}), lbDef(v1alpha1.AvailabilityAll), lbRef(v1alpha1.DefaultingNone))
	if resp := serve(t, v, "/is-granted", review(admissionv1.Create, svcGVR, svcGVK, "proj", "s", lbService("anything", "LoadBalancer"), nil)); !resp.Allowed {
		t.Fatal("All default must allow ungranted value")
	}
}

func TestIsGranted_AllowListImpliesRestrict(t *testing.T) {
	v := isGranted(t, projectNS("proj", map[string]string{"env": "prod"}), lbDef(v1alpha1.AvailabilityAll), lbRef(v1alpha1.DefaultingNone), lbGrant())
	if resp := serve(t, v, "/is-granted", review(admissionv1.Create, svcGVR, svcGVK, "proj", "s", lbService("internal", "LoadBalancer"), nil)); !resp.Allowed {
		t.Fatal("allowed value must pass")
	}
	if resp := serve(t, v, "/is-granted", review(admissionv1.Create, svcGVR, svcGVK, "proj", "s", lbService("anything", "LoadBalancer"), nil)); resp.Allowed {
		t.Fatal("value outside the allow-list must be denied (allow-list implies None baseline)")
	}
}

func TestIsGranted_NoGrant_NoneStillDenies(t *testing.T) {
	v := isGranted(t, projectNS("proj", nil), lbDef(v1alpha1.AvailabilityNone), lbRef(v1alpha1.DefaultingNone), lbGrant())
	if resp := serve(t, v, "/is-granted", review(admissionv1.Create, svcGVR, svcGVK, "proj", "s", lbService("external", "LoadBalancer"), nil)); resp.Allowed {
		t.Fatal("None default must deny even with no matching grant")
	}
}

func TestIsGranted_UpdateGrandfathers(t *testing.T) {
	v := isGranted(t, projectNS("proj", map[string]string{"env": "prod"}), lbDef(v1alpha1.AvailabilityNone), lbRef(v1alpha1.DefaultingNone), lbGrant())
	old := lbService("legacy", "LoadBalancer")
	if resp := serve(t, v, "/is-granted", review(admissionv1.Update, svcGVR, svcGVK, "proj", "s", lbService("legacy", "LoadBalancer"), old)); !resp.Allowed {
		t.Fatal("unchanged legacy value must be grandfathered on update")
	}
}

func TestIsGranted_SystemNamespaceBypass(t *testing.T) {
	v := isGranted(t, lbDef(v1alpha1.AvailabilityNone), lbRef(v1alpha1.DefaultingNone), lbGrant())
	if resp := serve(t, v, "/is-granted", review(admissionv1.Create, svcGVR, svcGVK, "kube-system", "s", lbService("forbidden", "LoadBalancer"), nil)); !resp.Allowed {
		t.Fatal("system namespace must bypass")
	}
}

func TestIsGranted_SystemRequestBypass(t *testing.T) {
	// The deckhouse-controller SA (group system:serviceaccounts:d8-system) applies every module's Helm
	// release server-side; a denial here fails the install and addon-operator retries it forever,
	// deadlocking the module's queue. Such a request must ALWAYS pass, even for a value a user would be
	// denied (forbidden class under a None default).
	v := isGranted(t, projectNS("proj", map[string]string{"env": "prod"}), lbDef(v1alpha1.AvailabilityNone), lbRef(v1alpha1.DefaultingNone), lbGrant())
	r := review(admissionv1.Create, svcGVR, svcGVK, "proj", "s", lbService("forbidden", "LoadBalancer"), nil)
	r.Request.UserInfo.Groups = []string{"system:serviceaccounts:d8-system"}
	if resp := serve(t, v, "/is-granted", r); !resp.Allowed {
		t.Fatal("a system (d8-system) request must bypass the grant allow-list — never lock a module's Helm release")
	}
	// user-authz-controller writes the AuthorizationRule RoleBindings into project namespaces and
	// retries a denial forever, like a Helm release does.
	rc := review(admissionv1.Create, svcGVR, svcGVK, "proj", "s", lbService("forbidden", "LoadBalancer"), nil)
	rc.Request.UserInfo.Username = "system:serviceaccount:d8-user-authz:controller"
	rc.Request.UserInfo.Groups = []string{"system:serviceaccounts", "system:serviceaccounts:d8-user-authz"}
	if resp := serve(t, v, "/is-granted", rc); !resp.Allowed {
		t.Fatal("user-authz-controller must bypass the grant allow-list — never lock its reconcile loop")
	}
	// A plain user with the same forbidden value is still denied (fast, terminal — no retry, no lock).
	if resp := serve(t, v, "/is-granted", review(admissionv1.Create, svcGVR, svcGVK, "proj", "s", lbService("forbidden", "LoadBalancer"), nil)); resp.Allowed {
		t.Fatal("a normal user must still be denied an ungranted value")
	}
	// Handler isolation: system:masters is not in automatedSystemWriterGroups.
	// In-cluster, matchConditions skip the webhook for system:masters entirely.
	rm := review(admissionv1.Create, svcGVR, svcGVK, "proj", "s", lbService("forbidden", "LoadBalancer"), nil)
	rm.Request.UserInfo.Groups = []string{"system:masters"}
	if resp := serve(t, v, "/is-granted", rm); resp.Allowed {
		t.Fatal("system:masters must remain subject to the grant guardrail (not an automated system writer)")
	}
}

// brokenRef is a reference to the same definition as lbRef whose path (or match.fieldPath) does not
// compile: stored past the GrantableClusterResourceReference webhook (failurePolicy: Ignore). Its
// name sorts before lbRef's, so it is evaluated first.
func brokenRef(brokenMatch bool) *v1alpha1.GrantableClusterResourceReference {
	ref := lbRef(v1alpha1.DefaultingNone)
	ref.Name = "a-broken"
	if brokenMatch {
		ref.Spec.FieldPaths[0].Match.FieldPath = "$.spec.type-x"
	} else {
		ref.Spec.FieldPaths[0].Path = "$.spec.foo-bar"
	}
	return ref
}

func TestIsGranted_BrokenReferenceIsSkipped(t *testing.T) {
	for _, brokenMatch := range []bool{false, true} {
		name := "path"
		if brokenMatch {
			name = "match.fieldPath"
		}
		t.Run(name, func(t *testing.T) {
			// Alone, the broken reference checks nothing: the request passes instead of a 500 (serve
			// fails the test on any non-200 status).
			alone := isGranted(t, projectNS("proj", map[string]string{"env": "prod"}), lbDef(v1alpha1.AvailabilityNone), brokenRef(brokenMatch), lbGrant())
			if resp := serve(t, alone, "/is-granted", review(admissionv1.Create, svcGVR, svcGVK, "proj", "s", lbService("forbidden", "LoadBalancer"), nil)); !resp.Allowed {
				t.Fatalf("a broken reference must be skipped, not deny: %v", resp.Result)
			}

			// Next to a working reference, that one still denies.
			both := isGranted(t, projectNS("proj", map[string]string{"env": "prod"}), lbDef(v1alpha1.AvailabilityNone), brokenRef(brokenMatch), lbRef(v1alpha1.DefaultingNone), lbGrant())
			resp := serve(t, both, "/is-granted", review(admissionv1.Create, svcGVR, svcGVK, "proj", "s", lbService("forbidden", "LoadBalancer"), nil))
			if resp.Allowed {
				t.Fatal("the working reference must still deny the unavailable value")
			}
			if !strings.Contains(resp.Result.Message, `references "forbidden"`) {
				t.Fatalf("denial must come from the working reference: %s", resp.Result.Message)
			}

			// On UPDATE, with the value unchanged or changed, the unresolvable reference stays inert: the
			// grandfathering of old values must not bring back the 500.
			for _, oldClass := range []string{"forbidden", "legacy"} {
				upd := review(admissionv1.Update, svcGVR, svcGVK, "proj", "s", lbService("forbidden", "LoadBalancer"), lbService(oldClass, "LoadBalancer"))
				if resp := serve(t, alone, "/is-granted", upd); !resp.Allowed {
					t.Fatalf("UPDATE from %q: a reference to an unresolvable definition must be skipped, not deny: %v", oldClass, resp.Result)
				}
			}
			// Next to a working reference, an unchanged value is grandfathered and a changed one denied.
			if resp := serve(t, both, "/is-granted", review(admissionv1.Update, svcGVR, svcGVK, "proj", "s", lbService("forbidden", "LoadBalancer"), lbService("forbidden", "LoadBalancer"))); !resp.Allowed {
				t.Fatalf("an unchanged value must be grandfathered on update: %v", resp.Result)
			}
			resp = serve(t, both, "/is-granted", review(admissionv1.Update, svcGVR, svcGVK, "proj", "s", lbService("forbidden", "LoadBalancer"), lbService("legacy", "LoadBalancer")))
			if resp.Allowed || !strings.Contains(resp.Result.Message, `references "forbidden"`) {
				t.Fatalf("the working reference must still deny a changed value on update: %v", resp.Result)
			}
		})
	}
}

// unresolvableDef is an object-backed definition that cannot be resolved for a configuration reason:
// its grantedResource is the given namespaced or unserved kind.
func unresolvableDef(apiGroup, kind string) *v1alpha1.GrantableClusterResourceDefinition {
	return &v1alpha1.GrantableClusterResourceDefinition{
		ObjectMeta: metav1.ObjectMeta{Name: "a-unresolvable"},
		Spec: v1alpha1.GrantableClusterResourceDefinitionSpec{
			GrantedResource:     &v1alpha1.GrantedResource{APIGroup: apiGroup, Kind: kind},
			DefaultAvailability: v1alpha1.AvailabilityNone,
		},
	}
}

// unresolvableRef is lbRef bound to unresolvableDef. Its name sorts before lbRef's, so it is evaluated
// first, and its path and guard reach Resolve for a LoadBalancer Service with a class.
func unresolvableRef(defaulting v1alpha1.DefaultingMode) *v1alpha1.GrantableClusterResourceReference {
	ref := lbRef(defaulting)
	ref.Name = "a-unresolvable-service"
	ref.Spec.GrantableClusterResourceName = "a-unresolvable"
	return ref
}

var unresolvableKinds = map[string][2]string{
	"namespaced":   {"", "PersistentVolumeClaim"},
	"unknown kind": {"example.com", "Unknown"},
}

func TestIsGranted_UnresolvableDefinitionIsInert(t *testing.T) {
	for name, gk := range unresolvableKinds {
		t.Run(name, func(t *testing.T) {
			// Alone, the reference to the unresolvable definition checks nothing: the request passes
			// instead of a 500 (serve fails the test on any non-200 status).
			alone := isGranted(t, projectNS("proj", map[string]string{"env": "prod"}), unresolvableDef(gk[0], gk[1]), unresolvableRef(v1alpha1.DefaultingNone), lbGrant())
			if resp := serve(t, alone, "/is-granted", review(admissionv1.Create, svcGVR, svcGVK, "proj", "s", lbService("forbidden", "LoadBalancer"), nil)); !resp.Allowed {
				t.Fatalf("a reference to an unresolvable definition must be skipped, not deny: %v", resp.Result)
			}

			// Next to a working reference, that one still denies.
			both := isGranted(t, projectNS("proj", map[string]string{"env": "prod"}), unresolvableDef(gk[0], gk[1]), unresolvableRef(v1alpha1.DefaultingNone),
				lbDef(v1alpha1.AvailabilityNone), lbRef(v1alpha1.DefaultingNone), lbGrant())
			resp := serve(t, both, "/is-granted", review(admissionv1.Create, svcGVR, svcGVK, "proj", "s", lbService("forbidden", "LoadBalancer"), nil))
			if resp.Allowed {
				t.Fatal("the working reference must still deny the unavailable value")
			}
			if !strings.Contains(resp.Result.Message, `references "forbidden"`) {
				t.Fatalf("denial must come from the working reference: %s", resp.Result.Message)
			}
		})
	}
}

func TestIsGranted_AdoptedNamespaceIsPoliced(t *testing.T) {
	// A namespace that used to be an orphan is a project namespace like any other now, so the grant
	// allow-list applies to it. The marker label the retired model left behind buys no exemption.
	ns := projectNS("proj", map[string]string{"env": "prod", "multitenancy.deckhouse.io/project-managed-by-namespace": "true"})
	v := isGranted(t, ns, lbDef(v1alpha1.AvailabilityNone), lbRef(v1alpha1.DefaultingNone), lbGrant())
	if resp := serve(t, v, "/is-granted", review(admissionv1.Create, svcGVR, svcGVK, "proj", "s", lbService("forbidden", "LoadBalancer"), nil)); resp.Allowed {
		t.Fatal("an adopted namespace must be subject to the grant allow-list")
	}
}

func TestIsGranted_UnboundReferenceIgnored(t *testing.T) {
	// A reference whose definition does not exist enforces nothing.
	v := isGranted(t, projectNS("proj", map[string]string{"env": "prod"}), lbRef(v1alpha1.DefaultingNone), lbGrant())
	if resp := serve(t, v, "/is-granted", review(admissionv1.Create, svcGVR, svcGVK, "proj", "s", lbService("forbidden", "LoadBalancer"), nil)); !resp.Allowed {
		t.Fatal("unbound reference must not enforce anything")
	}
}

func TestIsGranted_ObjectBackedSelector(t *testing.T) {
	def := &v1alpha1.GrantableClusterResourceDefinition{
		ObjectMeta: metav1.ObjectMeta{Name: "storageclasses"},
		Spec: v1alpha1.GrantableClusterResourceDefinitionSpec{
			GrantedResource:     &v1alpha1.GrantedResource{APIGroup: "storage.k8s.io", Kind: "StorageClass"},
			DefaultAvailability: v1alpha1.AvailabilityNone,
		},
	}
	ref := &v1alpha1.GrantableClusterResourceReference{
		ObjectMeta: metav1.ObjectMeta{Name: "storageclasses-pvc"},
		Spec: v1alpha1.GrantableClusterResourceReferenceSpec{
			GrantableClusterResourceName: "storageclasses",
			Rule:                         v1alpha1.UsageRule{APIGroups: []string{""}, APIVersions: []string{"v1"}, Resources: []string{"persistentvolumeclaims"}},
			FieldPaths:                   []v1alpha1.FieldPath{{Path: "$.spec.storageClassName"}},
		},
	}
	grant := &grantsv1alpha2.ClusterResourceGrantPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "g"},
		Spec: grantsv1alpha2.ClusterResourceGrantPolicySpec{
			NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"env": "prod"}},
			Resources: []v1alpha1.GrantResource{{
				ResourceName:    "storageclasses",
				AllowedSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"shared": "true"}},
			}},
		},
	}
	shared := &storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "ssd", Labels: map[string]string{"shared": "true"}}, Provisioner: "x"}
	priv := &storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "secret"}, Provisioner: "x"}
	v := isGranted(t, projectNS("proj", map[string]string{"env": "prod"}), def, ref, grant, shared, priv)

	pvc := func(sc string) []byte {
		return raw(t, map[string]any{"apiVersion": "v1", "kind": "PersistentVolumeClaim", "metadata": map[string]any{"name": "p", "namespace": "proj"}, "spec": map[string]any{"storageClassName": sc}})
	}
	if resp := serve(t, v, "/is-granted", review(admissionv1.Create, pvcGVR, pvcGVK, "proj", "p", pvc("ssd"), nil)); !resp.Allowed {
		t.Fatalf("ssd (shared) must be allowed: %v", resp.Result)
	}
	if resp := serve(t, v, "/is-granted", review(admissionv1.Create, pvcGVR, pvcGVK, "proj", "p", pvc("secret"), nil)); resp.Allowed {
		t.Fatal("secret (not shared) must be denied under None")
	}
}

func defaults(t *testing.T, objs ...client.Object) *DefaultsMutator {
	return NewDefaultsMutator(logr.Discard(), newClient(t, objs...), testMapper(), jsonpath.NewWithCache())
}

func TestDefaults_FillEmpty(t *testing.T) {
	m := defaults(t, projectNS("proj", map[string]string{"env": "prod"}), lbDef(v1alpha1.AvailabilityAll), lbRef(v1alpha1.DefaultingFillEmpty), lbGrant())
	svc := raw(t, map[string]any{
		"apiVersion": "v1", "kind": "Service",
		"metadata": map[string]any{"name": "s", "namespace": "proj"},
		"spec":     map[string]any{"type": "LoadBalancer"},
	})
	resp := serve(t, m, "/defaults", review(admissionv1.Create, svcGVR, svcGVK, "proj", "s", svc, nil))
	if !resp.Allowed || len(resp.Patch) == 0 {
		t.Fatalf("expected a default patch, got allowed=%v patch=%s", resp.Allowed, resp.Patch)
	}
	var patches []map[string]any
	if err := json.Unmarshal(resp.Patch, &patches); err != nil {
		t.Fatal(err)
	}
	if len(patches) != 1 || patches[0]["path"] != "/spec/loadBalancerClass" || patches[0]["value"] != "internal" {
		t.Fatalf("unexpected patch: %v", patches)
	}
	// Filling an empty field is what the author expects; no warning.
	if len(resp.Warnings) != 0 {
		t.Fatalf("FillEmpty must not warn, got %v", resp.Warnings)
	}
}

func TestDefaults_UnresolvableDefinitionIsInert(t *testing.T) {
	svc := raw(t, map[string]any{
		"apiVersion": "v1", "kind": "Service",
		"metadata": map[string]any{"name": "s", "namespace": "proj"},
		"spec":     map[string]any{"type": "LoadBalancer"},
	})
	for name, gk := range unresolvableKinds {
		t.Run(name, func(t *testing.T) {
			// Alone, the reference defaults nothing and the request passes instead of a 500.
			alone := defaults(t, projectNS("proj", map[string]string{"env": "prod"}), unresolvableDef(gk[0], gk[1]), unresolvableRef(v1alpha1.DefaultingFillEmpty), lbGrant())
			if resp := serve(t, alone, "/defaults", review(admissionv1.Create, svcGVR, svcGVK, "proj", "s", svc, nil)); !resp.Allowed || len(resp.Patch) != 0 {
				t.Fatalf("an unresolvable definition must default nothing, got allowed=%v patch=%s", resp.Allowed, resp.Patch)
			}

			// Next to a working reference, that one still defaults.
			both := defaults(t, projectNS("proj", map[string]string{"env": "prod"}), unresolvableDef(gk[0], gk[1]), unresolvableRef(v1alpha1.DefaultingFillEmpty),
				lbDef(v1alpha1.AvailabilityAll), lbRef(v1alpha1.DefaultingFillEmpty), lbGrant())
			resp := serve(t, both, "/defaults", review(admissionv1.Create, svcGVR, svcGVK, "proj", "s", svc, nil))
			var patches []map[string]any
			if err := json.Unmarshal(resp.Patch, &patches); err != nil {
				t.Fatal(err)
			}
			if len(patches) != 1 || patches[0]["value"] != "internal" {
				t.Fatalf("the working reference must still default, got %v", patches)
			}

			// On UPDATE, with the class unchanged (absent) or changed (cleared), nothing is defaulted and
			// the request passes: defaulting stops before Resolve.
			for _, oldClass := range []string{"", "external"} {
				oldSvc := raw(t, map[string]any{
					"apiVersion": "v1", "kind": "Service",
					"metadata": map[string]any{"name": "s", "namespace": "proj"},
					"spec":     map[string]any{"type": "LoadBalancer", "loadBalancerClass": oldClass},
				})
				for _, m := range []*DefaultsMutator{alone, both} {
					if resp := serve(t, m, "/defaults", review(admissionv1.Update, svcGVR, svcGVK, "proj", "s", svc, oldSvc)); !resp.Allowed || len(resp.Patch) != 0 {
						t.Fatalf("UPDATE from %q must default nothing, got allowed=%v patch=%s", oldClass, resp.Allowed, resp.Patch)
					}
				}
			}
		})
	}
}

func TestDefaults_NoOverrideOnUpdate(t *testing.T) {
	m := defaults(t, projectNS("proj", map[string]string{"env": "prod"}), lbDef(v1alpha1.AvailabilityAll), lbRef(v1alpha1.DefaultingFillEmpty), lbGrant())
	svc := raw(t, map[string]any{"apiVersion": "v1", "kind": "Service", "metadata": map[string]any{"name": "s"}, "spec": map[string]any{"type": "LoadBalancer"}})
	if resp := serve(t, m, "/defaults", review(admissionv1.Update, svcGVR, svcGVK, "proj", "s", svc, svc)); len(resp.Patch) != 0 {
		t.Fatal("must not default on update")
	}
}

func TestDefaults_Coerce(t *testing.T) {
	// Coerce rewrites an explicit out-of-list value to the project default.
	m := defaults(t, projectNS("proj", map[string]string{"env": "prod"}), lbDef(v1alpha1.AvailabilityNone), lbRef(v1alpha1.DefaultingCoerce), lbGrant())
	bad := raw(t, map[string]any{"apiVersion": "v1", "kind": "Service", "metadata": map[string]any{"name": "s", "namespace": "proj"},
		"spec": map[string]any{"type": "LoadBalancer", "loadBalancerClass": "forbidden"}})
	resp := serve(t, m, "/defaults", review(admissionv1.Create, svcGVR, svcGVK, "proj", "s", bad, nil))
	var patches []map[string]any
	if err := json.Unmarshal(resp.Patch, &patches); err != nil {
		t.Fatal(err)
	}
	if len(patches) != 1 || patches[0]["path"] != "/spec/loadBalancerClass" || patches[0]["value"] != "internal" {
		t.Fatalf("expected coercion to internal, got: %v", patches)
	}
	// The author is told what happened: the value they wrote, the value they got, the project.
	if len(resp.Warnings) != 1 || !strings.Contains(resp.Warnings[0], `"forbidden"`) || !strings.Contains(resp.Warnings[0], `"internal"`) || !strings.Contains(resp.Warnings[0], `"proj"`) {
		t.Fatalf("a coercion must come with a warning naming both values and the project, got %v", resp.Warnings)
	}
	// An already-available value is left untouched.
	good := raw(t, map[string]any{"apiVersion": "v1", "kind": "Service", "metadata": map[string]any{"name": "s", "namespace": "proj"},
		"spec": map[string]any{"type": "LoadBalancer", "loadBalancerClass": "external"}})
	if resp := serve(t, m, "/defaults", review(admissionv1.Create, svcGVR, svcGVK, "proj", "s", good, nil)); len(resp.Patch) != 0 {
		t.Fatalf("available value must not be coerced, got patch %s", resp.Patch)
	}
}

func TestDefaults_SystemRequestBypass(t *testing.T) {
	// Same anti-deadlock guarantee as the validator: /defaults must never act on a system/module
	// writer's request (the deckhouse-controller applies every module's Helm release), so a slow or
	// failing handler can't block them. A system writer is passed through untouched (no patch); a
	// normal user with the same out-of-list value is coerced. Covers both the group- and the
	// username-based bypass (e.g. the multitenancy-manager controller SA).
	m := defaults(t, projectNS("proj", map[string]string{"env": "prod"}), lbDef(v1alpha1.AvailabilityNone), lbRef(v1alpha1.DefaultingCoerce), lbGrant())
	bad := raw(t, map[string]any{"apiVersion": "v1", "kind": "Service", "metadata": map[string]any{"name": "s", "namespace": "proj"},
		"spec": map[string]any{"type": "LoadBalancer", "loadBalancerClass": "forbidden"}})

	rSys := review(admissionv1.Create, svcGVR, svcGVK, "proj", "s", bad, nil)
	rSys.Request.UserInfo.Groups = []string{"system:serviceaccounts:d8-system"}
	if resp := serve(t, m, "/defaults", rSys); len(resp.Patch) != 0 {
		t.Fatalf("a system (d8-system) writer must not be mutated by /defaults, got patch %s", resp.Patch)
	}

	rCtrl := review(admissionv1.Create, svcGVR, svcGVK, "proj", "s", bad, nil)
	rCtrl.Request.UserInfo.Username = "system:serviceaccount:d8-multitenancy-manager:multitenancy-manager"
	if resp := serve(t, m, "/defaults", rCtrl); len(resp.Patch) != 0 {
		t.Fatalf("the multitenancy-manager controller SA must not be mutated by /defaults, got patch %s", resp.Patch)
	}

	if resp := serve(t, m, "/defaults", review(admissionv1.Create, svcGVR, svcGVK, "proj", "s", bad, nil)); len(resp.Patch) == 0 {
		t.Fatal("a normal user's out-of-list value must still be coerced")
	}
}

func TestDefaults_FillEmptyDoesNotCoerce(t *testing.T) {
	// FillEmpty fills an empty field but never rewrites an explicit out-of-list value.
	m := defaults(t, projectNS("proj", map[string]string{"env": "prod"}), lbDef(v1alpha1.AvailabilityNone), lbRef(v1alpha1.DefaultingFillEmpty), lbGrant())
	bad := raw(t, map[string]any{"apiVersion": "v1", "kind": "Service", "metadata": map[string]any{"name": "s", "namespace": "proj"},
		"spec": map[string]any{"type": "LoadBalancer", "loadBalancerClass": "forbidden"}})
	if resp := serve(t, m, "/defaults", review(admissionv1.Create, svcGVR, svcGVK, "proj", "s", bad, nil)); len(resp.Patch) != 0 {
		t.Fatalf("FillEmpty must not coerce an explicit value, got patch %s", resp.Patch)
	}
	empty := raw(t, map[string]any{"apiVersion": "v1", "kind": "Service", "metadata": map[string]any{"name": "s", "namespace": "proj"},
		"spec": map[string]any{"type": "LoadBalancer"}})
	if resp := serve(t, m, "/defaults", review(admissionv1.Create, svcGVR, svcGVK, "proj", "s", empty, nil)); len(resp.Patch) == 0 {
		t.Fatal("empty field must still be defaulted")
	}
}

func TestDefaults_NoneNotDefaulted(t *testing.T) {
	// Defaulting None never fills in (feature-toggle annotations stay absent).
	m := defaults(t, projectNS("proj", map[string]string{"env": "prod"}), lbDef(v1alpha1.AvailabilityAll), lbRef(v1alpha1.DefaultingNone), lbGrant())
	svc := raw(t, map[string]any{
		"apiVersion": "v1", "kind": "Service",
		"metadata": map[string]any{"name": "s", "namespace": "proj"},
		"spec":     map[string]any{"type": "LoadBalancer"},
	})
	if resp := serve(t, m, "/defaults", review(admissionv1.Create, svcGVR, svcGVK, "proj", "s", svc, nil)); len(resp.Patch) != 0 {
		t.Fatalf("None defaulting must not patch, got patch %s", resp.Patch)
	}
}

func TestDefaults_UnavailableDefaultNotCoerced(t *testing.T) {
	// storageclasses with defaultFrom annotation; the cluster default (replicated) is NOT allowed in
	// this project (allowed: local only). The annotation-derived default must be dropped, so a PVC
	// without a storageClassName gets no patch (and is then denied by /is-granted).
	def := &v1alpha1.GrantableClusterResourceDefinition{
		ObjectMeta: metav1.ObjectMeta{Name: "storageclasses"},
		Spec: v1alpha1.GrantableClusterResourceDefinitionSpec{
			GrantedResource:     &v1alpha1.GrantedResource{APIGroup: "storage.k8s.io", Kind: "StorageClass"},
			DefaultAvailability: v1alpha1.AvailabilityNone,
			DefaultFrom:         &v1alpha1.DefaultFrom{AnnotationKey: "storageclass.kubernetes.io/is-default-class"},
		},
	}
	ref := &v1alpha1.GrantableClusterResourceReference{
		ObjectMeta: metav1.ObjectMeta{Name: "storageclasses-pvc"},
		Spec: v1alpha1.GrantableClusterResourceReferenceSpec{
			GrantableClusterResourceName: "storageclasses",
			Rule:                         v1alpha1.UsageRule{APIGroups: []string{""}, APIVersions: []string{"v1"}, Resources: []string{"persistentvolumeclaims"}},
			FieldPaths:                   []v1alpha1.FieldPath{{Path: "$.spec.storageClassName", Defaulting: v1alpha1.DefaultingCoerce}},
		},
	}
	grant := &grantsv1alpha2.ClusterResourceGrantPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "g"},
		Spec: grantsv1alpha2.ClusterResourceGrantPolicySpec{
			NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"env": "prod"}},
			Resources:         []v1alpha1.GrantResource{{ResourceName: "storageclasses", Allowed: []string{"local"}}},
		},
	}
	repl := &storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "replicated", Annotations: map[string]string{"storageclass.kubernetes.io/is-default-class": "true"}}, Provisioner: "x"}
	local := &storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "local"}, Provisioner: "x"}
	m := defaults(t, projectNS("proj", map[string]string{"env": "prod"}), def, ref, grant, repl, local)

	pvc := raw(t, map[string]any{"apiVersion": "v1", "kind": "PersistentVolumeClaim", "metadata": map[string]any{"name": "p", "namespace": "proj"}, "spec": map[string]any{}})
	if resp := serve(t, m, "/defaults", review(admissionv1.Create, pvcGVR, pvcGVK, "proj", "p", pvc, nil)); len(resp.Patch) != 0 {
		t.Fatalf("must not coerce to an unavailable default, got patch %s", resp.Patch)
	}
}

func TestPVCFromSourceKeepsItsClass(t *testing.T) {
	const hint = "A restored or cloned volume keeps its StorageClass."
	def := &v1alpha1.GrantableClusterResourceDefinition{
		ObjectMeta: metav1.ObjectMeta{Name: "storageclasses"},
		Spec: v1alpha1.GrantableClusterResourceDefinitionSpec{
			GrantedResource:     &v1alpha1.GrantedResource{APIGroup: "storage.k8s.io", Kind: "StorageClass"},
			DefaultAvailability: v1alpha1.AvailabilityNone,
		},
	}
	ref := &v1alpha1.GrantableClusterResourceReference{
		ObjectMeta: metav1.ObjectMeta{Name: "storageclasses-pvc"},
		Spec: v1alpha1.GrantableClusterResourceReferenceSpec{
			GrantableClusterResourceName: "storageclasses",
			Rule:                         v1alpha1.UsageRule{APIGroups: []string{""}, APIVersions: []string{"v1"}, Resources: []string{"persistentvolumeclaims"}},
			FieldPaths: []v1alpha1.FieldPath{
				{Path: "$.spec.storageClassName", Defaulting: v1alpha1.DefaultingCoerce},
				{
					Path:       "$.spec.storageClassName",
					Match:      &v1alpha1.MatchPredicate{FieldPath: "$.spec['dataSource','dataSourceRef'].kind", In: []string{"PersistentVolumeClaim", "VolumeSnapshot"}},
					Defaulting: v1alpha1.DefaultingNone,
					Message:    hint,
				},
			},
		},
	}
	grant := &grantsv1alpha2.ClusterResourceGrantPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "g"},
		Spec: grantsv1alpha2.ClusterResourceGrantPolicySpec{
			NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"env": "prod"}},
			Resources:         []v1alpha1.GrantResource{{ResourceName: "storageclasses", Allowed: []string{"local"}, Default: "local"}},
		},
	}
	repl := &storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "replicated"}, Provisioner: "x"}
	local := &storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "local"}, Provisioner: "x"}
	objs := []client.Object{projectNS("proj", map[string]string{"env": "prod"}), def, ref, grant, repl, local}
	m, v := defaults(t, objs...), isGranted(t, objs...)

	withSource := func(class, source string, ref map[string]any) []byte {
		spec := map[string]any{"storageClassName": class}
		if source != "" {
			spec[source] = ref
		}
		return raw(t, map[string]any{"apiVersion": "v1", "kind": "PersistentVolumeClaim", "metadata": map[string]any{"name": "p", "namespace": "proj"}, "spec": spec})
	}
	pvc := func(class, source string) []byte {
		return withSource(class, source, map[string]any{"apiGroup": "snapshot.storage.k8s.io", "kind": "VolumeSnapshot", "name": "snap"})
	}

	for _, source := range []string{"dataSource", "dataSourceRef"} {
		t.Run("an unavailable class of a PVC with "+source+" is not coerced but denied", func(t *testing.T) {
			obj := pvc("replicated", source)
			if resp := serve(t, m, "/defaults", review(admissionv1.Create, pvcGVR, pvcGVK, "proj", "p", obj, nil)); len(resp.Patch) != 0 {
				t.Fatalf("the class of a PVC with a source must not be rewritten, got patch %s", resp.Patch)
			}
			resp := serve(t, v, "/is-granted", review(admissionv1.Create, pvcGVR, pvcGVK, "proj", "p", obj, nil))
			if resp.Allowed {
				t.Fatal("an unavailable class of a PVC with a source must be denied")
			}
			if !strings.Contains(resp.Result.Message, `"replicated"`) || !strings.HasSuffix(resp.Result.Message, " "+hint) {
				t.Fatalf("the denial must name the class and end with the message of the entry, got %q", resp.Result.Message)
			}
		})
		t.Run("an available class of a PVC with "+source+" is allowed", func(t *testing.T) {
			if resp := serve(t, v, "/is-granted", review(admissionv1.Create, pvcGVR, pvcGVK, "proj", "p", pvc("local", source), nil)); !resp.Allowed {
				t.Fatalf("an available class must be allowed: %v", resp.Result)
			}
		})
	}

	t.Run("an unavailable class of a PVC with a cloned PersistentVolumeClaim is not coerced", func(t *testing.T) {
		obj := withSource("replicated", "dataSource", map[string]any{"kind": "PersistentVolumeClaim", "name": "src"})
		if resp := serve(t, m, "/defaults", review(admissionv1.Create, pvcGVR, pvcGVK, "proj", "p", obj, nil)); len(resp.Patch) != 0 {
			t.Fatalf("the class of a cloned PVC must not be rewritten, got patch %s", resp.Patch)
		}
	})

	coerced := func(t *testing.T, obj []byte) {
		t.Helper()
		resp := serve(t, m, "/defaults", review(admissionv1.Create, pvcGVR, pvcGVK, "proj", "p", obj, nil))
		var patches []map[string]any
		if err := json.Unmarshal(resp.Patch, &patches); err != nil {
			t.Fatal(err)
		}
		if len(patches) != 1 || patches[0]["path"] != "/spec/storageClassName" || patches[0]["value"] != "local" {
			t.Fatalf("expected coercion to local, got: %v", patches)
		}
	}

	t.Run("an unavailable class of a PVC without a source is still coerced", func(t *testing.T) {
		coerced(t, pvc("replicated", ""))
	})

	t.Run("an unavailable class of a PVC populated by another kind of source is still coerced", func(t *testing.T) {
		coerced(t, withSource("replicated", "dataSourceRef", map[string]any{"apiGroup": "virtualization.deckhouse.io", "kind": "DataImport", "name": "imp"}))
	})
}

func TestDecodeReview_RejectsOversizeBody(t *testing.T) {
	p := NewProtectValidator(logr.Discard(), "system:serviceaccount:d8-multitenancy-manager:coc")
	// a body larger than the limit must be rejected before it is fully buffered into memory.
	huge := bytes.Repeat([]byte("a"), maxAdmissionRequestBytes+1024)
	body := []byte(`{"kind":"AdmissionReview","request":{"uid":"1","name":"`)
	body = append(body, huge...)
	body = append(body, []byte(`"}}`)...)

	req := httptest.NewRequest(http.MethodPost, "/protect", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, req)
	if rec.Code == http.StatusOK {
		t.Fatalf("an oversize body must be rejected, got status %d", rec.Code)
	}
}

func TestDecodeReview_RejectsWrongKind(t *testing.T) {
	p := NewProtectValidator(logr.Discard(), "system:serviceaccount:d8-multitenancy-manager:coc")
	body := []byte(`{"kind":"NotAReview","request":{"uid":"1"}}`)

	req := httptest.NewRequest(http.MethodPost, "/protect", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("a non-AdmissionReview payload must be rejected with 400, got status %d", rec.Code)
	}
}

func TestProtect(t *testing.T) {
	p := NewProtectValidator(logr.Discard(), "system:serviceaccount:d8-multitenancy-manager:coc")
	arGVK := metav1.GroupVersionKind{Group: "multitenancy.deckhouse.io", Version: "v1alpha1", Kind: "AvailableClusterResource"}

	mk := func(gvk metav1.GroupVersionKind, sub, user string) admissionv1.AdmissionReview {
		r := review(admissionv1.Update, metav1.GroupVersionResource{}, gvk, "proj", "objects", []byte("{}"), nil)
		r.Request.SubResource = sub
		r.Request.UserInfo.Username = user
		return r
	}
	// AvailableClusterResource: user denied, controller allowed.
	if resp := serve(t, p, "/protect", mk(arGVK, "", "alice")); resp.Allowed {
		t.Fatal("user must not write AvailableClusterResource")
	}
	if resp := serve(t, p, "/protect", mk(arGVK, "", "system:serviceaccount:d8-multitenancy-manager:coc")); !resp.Allowed {
		t.Fatal("controller must write AvailableClusterResource")
	}
	// System controllers bypass protection so namespace teardown / GC can delete the catalog.
	sysReview := mk(arGVK, "", "system:serviceaccount:kube-system:namespace-controller")
	sysReview.Request.Operation = admissionv1.Delete
	sysReview.Request.UserInfo.Groups = []string{"system:serviceaccounts:kube-system"}
	if resp := serve(t, p, "/protect", sysReview); !resp.Allowed {
		t.Fatal("system controller must bypass AvailableClusterResource protection")
	}
}

func storageClassDefaultsMutator(t *testing.T) *DefaultsMutator {
	t.Helper()
	def := &v1alpha1.GrantableClusterResourceDefinition{
		ObjectMeta: metav1.ObjectMeta{Name: "storageclasses"},
		Spec: v1alpha1.GrantableClusterResourceDefinitionSpec{
			GrantedResource:     &v1alpha1.GrantedResource{APIGroup: "storage.k8s.io", Kind: "StorageClass"},
			DefaultAvailability: v1alpha1.AvailabilityNone,
			DefaultFrom:         &v1alpha1.DefaultFrom{AnnotationKey: "storageclass.kubernetes.io/is-default-class"},
		},
	}
	ref := &v1alpha1.GrantableClusterResourceReference{
		ObjectMeta: metav1.ObjectMeta{Name: "storageclasses-pvc"},
		Spec: v1alpha1.GrantableClusterResourceReferenceSpec{
			GrantableClusterResourceName: "storageclasses",
			Rule:                         v1alpha1.UsageRule{APIGroups: []string{""}, APIVersions: []string{"v1"}, Resources: []string{"persistentvolumeclaims"}},
			FieldPaths:                   []v1alpha1.FieldPath{{Path: "$.spec.storageClassName", Defaulting: v1alpha1.DefaultingCoerce}},
		},
	}
	grant := &grantsv1alpha2.ClusterResourceGrantPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "g"},
		Spec: grantsv1alpha2.ClusterResourceGrantPolicySpec{
			NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"env": "prod"}},
			Resources:         []v1alpha1.GrantResource{{ResourceName: "storageclasses", Allowed: []string{"replicated", "local"}, Default: "local"}},
		},
	}
	repl := &storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "replicated", Annotations: map[string]string{"storageclass.kubernetes.io/is-default-class": "true"}}, Provisioner: "x"}
	local := &storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "local"}, Provisioner: "x"}
	return defaults(t, projectNS("proj", map[string]string{"env": "prod"}), def, ref, grant, repl, local)
}

func claimWithManagedSpec(t *testing.T, spec map[string]any, managedSpec map[string]any) []byte {
	t.Helper()
	metadata := map[string]any{"name": "p", "namespace": "proj"}
	if managedSpec != nil {
		metadata["managedFields"] = []any{map[string]any{
			"manager":    "kubectl-create",
			"operation":  "Update",
			"apiVersion": "v1",
			"fieldsType": "FieldsV1",
			"fieldsV1":   map[string]any{"f:spec": managedSpec},
		}}
	}
	return raw(t, map[string]any{"apiVersion": "v1", "kind": "PersistentVolumeClaim", "metadata": metadata, "spec": spec})
}

func TestDefaults_CoerceReplacesTheClassTheAuthorDidNotSet(t *testing.T) {
	m := storageClassDefaultsMutator(t)

	filledIn := claimWithManagedSpec(t,
		map[string]any{"accessModes": []any{"ReadWriteOnce"}, "storageClassName": "replicated"},
		map[string]any{"f:accessModes": map[string]any{}})
	resp := serve(t, m, "/defaults", review(admissionv1.Create, pvcGVR, pvcGVK, "proj", "p", filledIn, nil))
	var patches []map[string]any
	if err := json.Unmarshal(resp.Patch, &patches); err != nil {
		t.Fatalf("expected a patch, got %s: %v", resp.Patch, err)
	}
	if len(patches) != 1 || patches[0]["path"] != "/spec/storageClassName" || patches[0]["value"] != "local" {
		t.Fatalf("the cluster default the author did not set must give way to the project default, got %v", patches)
	}
	if len(resp.Warnings) != 0 {
		t.Fatalf("the author named no class, so nothing is reported, got %v", resp.Warnings)
	}

	named := claimWithManagedSpec(t,
		map[string]any{"accessModes": []any{"ReadWriteOnce"}, "storageClassName": "replicated"},
		map[string]any{"f:accessModes": map[string]any{}, "f:storageClassName": map[string]any{}})
	if resp := serve(t, m, "/defaults", review(admissionv1.Create, pvcGVR, pvcGVK, "proj", "p", named, nil)); len(resp.Patch) != 0 {
		t.Fatalf("an available class the author named must be kept, got patch %s", resp.Patch)
	}

	unknown := claimWithManagedSpec(t, map[string]any{"storageClassName": "replicated"}, nil)
	if resp := serve(t, m, "/defaults", review(admissionv1.Create, pvcGVR, pvcGVK, "proj", "p", unknown, nil)); len(resp.Patch) != 0 {
		t.Fatalf("without managedFields the value counts as the author's, got patch %s", resp.Patch)
	}
}

func TestDefaults_CoerceKeepsAnExplicitlyEmptyClass(t *testing.T) {
	m := storageClassDefaultsMutator(t)

	empty := claimWithManagedSpec(t, map[string]any{"storageClassName": ""}, map[string]any{"f:storageClassName": map[string]any{}})
	if resp := serve(t, m, "/defaults", review(admissionv1.Create, pvcGVR, pvcGVK, "proj", "p", empty, nil)); len(resp.Patch) != 0 {
		t.Fatalf(`storageClassName: "" asks for no class and must be kept, got patch %s`, resp.Patch)
	}

	absent := claimWithManagedSpec(t, map[string]any{"accessModes": []any{"ReadWriteOnce"}}, map[string]any{"f:accessModes": map[string]any{}})
	resp := serve(t, m, "/defaults", review(admissionv1.Create, pvcGVR, pvcGVK, "proj", "p", absent, nil))
	var patches []map[string]any
	if err := json.Unmarshal(resp.Patch, &patches); err != nil {
		t.Fatalf("expected a patch, got %s: %v", resp.Patch, err)
	}
	if len(patches) != 1 || patches[0]["value"] != "local" {
		t.Fatalf("a claim without the field must get the project default, got %v", patches)
	}
}

func TestIsGranted_UpdateChecksNewlyApplicableField(t *testing.T) {
	ref := lbRef(v1alpha1.DefaultingNone)
	ref.Spec.FieldPaths = append(ref.Spec.FieldPaths, v1alpha1.FieldPath{
		Path:  "$.metadata.annotations.pool",
		Match: &v1alpha1.MatchPredicate{FieldPath: "$.spec.type", Equals: "LoadBalancer"},
	})
	ref.Spec.FieldPaths[0].Match = &v1alpha1.MatchPredicate{FieldPath: "$.spec.loadBalancerClass"}
	v := isGranted(t, projectNS("proj", nil), lbDef(v1alpha1.AvailabilityNone), ref)
	old := []byte(`{"spec":{"type":"LoadBalancer","loadBalancerClass":"internal"},"metadata":{"annotations":{"pool":"public"}}}`)
	next := []byte(`{"spec":{"type":"LoadBalancer"},"metadata":{"annotations":{"pool":"public"}}}`)
	if resp := serve(t, v, "/is-granted", review(admissionv1.Update, svcGVR, svcGVK, "proj", "s", next, old)); resp.Allowed {
		t.Fatal("activating a previously ignored pool must check its grant")
	}
	if resp := serve(t, v, "/is-granted", review(admissionv1.Update, svcGVR, svcGVK, "proj", "s", next, next)); !resp.Allowed {
		t.Fatalf("the existing effective pool must remain usable: %v", resp.Result)
	}
}

func TestIsGranted_UpdateChecksNewlyApplicableMissingName(t *testing.T) {
	ref := lbRef(v1alpha1.DefaultingNone)
	fp := &ref.Spec.FieldPaths[0]
	fp.MissingPath = "$[?@ == 'Service' && !$.spec.loadBalancerClass]"
	fp.MissingName = "public"
	v := isGranted(t, projectNS("proj", nil), lbDef(v1alpha1.AvailabilityNone), ref)

	old := []byte(`{"kind":"Service","spec":{"type":"ClusterIP"}}`)
	next := []byte(`{"kind":"Service","spec":{"type":"LoadBalancer"}}`)
	resp := serve(t, v, "/is-granted", review(admissionv1.Update, svcGVR, svcGVK, "proj", "s", next, old))
	if resp.Allowed || resp.Result == nil || !strings.Contains(resp.Result.Message, `"public"`) {
		t.Fatalf("activating an unavailable implicit class must deny the update and name the class: %+v", resp)
	}
	resp = serve(t, v, "/is-granted", review(admissionv1.Update, svcGVR, svcGVK, "proj", "s", next, next))
	if !resp.Allowed {
		t.Fatalf("keeping the existing implicit class must remain allowed: %v", resp.Result)
	}
}

func TestManagedGrantsAfterProjectRecreation(t *testing.T) {
	owner := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{
		Name: "proj", UID: "first", Labels: map[string]string{naming.ProjectLabel: "proj"},
	}}
	policy := lbGrant()
	policy.Name = "project-proj-inline"
	policy.Labels = map[string]string{naming.ManagedByProjectLabel: owner.Name}
	policy.OwnerReferences = []metav1.OwnerReference{*metav1.NewControllerRef(owner, v1alpha3.SchemeGroupVersion.WithKind(v1alpha3.ProjectKind))}
	policy.Spec.NamespaceSelector = nil
	policy.Spec.ProjectSelector = &metav1.LabelSelector{MatchLabels: owner.Labels}
	create := review(admissionv1.Create, svcGVR, svcGVK, "proj", "s", lbService("external", "LoadBalancer"), nil)
	empty := review(admissionv1.Create, svcGVR, svcGVK, "proj", "s", lbService("", "LoadBalancer"), nil)
	for _, scenario := range []string{"current", "different owner", "deleting policy", "deleting project", "recreated namespace", "stale namespace", "bound namespace", "unlabelled namespace"} {
		t.Run(scenario, func(t *testing.T) {
			current := owner.DeepCopy()
			ns := projectNS(owner.Name, nil)
			ns.UID = "ns-next"
			liveNS := ns.DeepCopy()
			grant := policy.DeepCopy()
			now := metav1.Now()
			switch scenario {
			case "different owner":
				current.UID = "next"
			case "deleting policy":
				grant.Finalizers = []string{"example.org/retain"}
				grant.DeletionTimestamp = &now
			case "deleting project":
				current.Finalizers = []string{v1alpha3.ProjectFinalizer}
				current.DeletionTimestamp = &now
			case "recreated namespace":
				current.Annotations = map[string]string{v1alpha3.ProjectAnnotationAdoptedNamespaceUID: "ns-first"}
			case "stale namespace", "bound namespace":
				ns.UID = "ns-first"
				current.Annotations = map[string]string{v1alpha3.ProjectAnnotationAdoptedNamespaceUID: string(ns.UID)}
				if scenario == "bound namespace" {
					liveNS.UID = ns.UID
				}
			case "unlabelled namespace":
				ns.Labels = nil
			}
			// The informer may still hold the original Project and its policy.
			objects := []client.Object{ns, owner, grant, lbDef(v1alpha1.AvailabilityNone), lbRef(v1alpha1.DefaultingFillEmpty)}
			v, m := isGranted(t, objects...), defaults(t, objects...)
			v.ProjectReader = newClient(t, current, liveNS, grant)
			m.ProjectReader = v.ProjectReader
			want := scenario == "current" || scenario == "bound namespace"
			if res := serve(t, v, "/is-granted", create); res.Allowed != want {
				t.Errorf("project UID %s: allowed=%v, result=%v", current.UID, res.Allowed, res.Result)
			}
			if res := serve(t, m, "/defaults", empty); !res.Allowed || (len(res.Patch) > 0) != want {
				t.Errorf("project UID %s: default patch=%s, result=%v", current.UID, res.Patch, res.Result)
			}
		})
	}
}
