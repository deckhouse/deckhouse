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

package controllers

import (
	"context"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	dto "github.com/prometheus/client_model/go"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"controller/api/v1alpha1"
	grantsv1alpha2 "controller/api/v1alpha2"
	"controller/apis/deckhouse.io/v1alpha3"
	"controller/internal/jsonpath"
	"controller/internal/naming"
)

// violationsMapper knows StorageClass (the granted resource) and PersistentVolumeClaim (the usage
// object the reference points at).
func violationsMapper() meta.RESTMapper {
	m := meta.NewDefaultRESTMapper([]schema.GroupVersion{{Group: "storage.k8s.io", Version: "v1"}, {Group: "", Version: "v1"}})
	m.Add(schema.GroupVersionKind{Group: "storage.k8s.io", Version: "v1", Kind: "StorageClass"}, meta.RESTScopeRoot)
	m.Add(schema.GroupVersionKind{Group: "", Version: "v1", Kind: "PersistentVolumeClaim"}, meta.RESTScopeNamespace)
	return m
}

func pvc(ns, name, storageClass string) *corev1.PersistentVolumeClaim {
	return &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec:       corev1.PersistentVolumeClaimSpec{StorageClassName: &storageClass},
	}
}

func storageClassGrant(name, allowed string) *grantsv1alpha2.ClusterResourceGrantPolicy {
	return &grantsv1alpha2.ClusterResourceGrantPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: grantsv1alpha2.ClusterResourceGrantPolicySpec{
			NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"env": "prod"}},
			Resources:         []v1alpha1.GrantResource{{ResourceName: "storageclasses", Allowed: []string{allowed}}},
		},
	}
}

// violationsFixture is the phantom-alert scenario of the audit: two allow-list policies on the same
// resource in the same project, a PVC that uses the class the second policy allows, and a PVC that
// uses a class no policy allows.
func violationsFixture(t *testing.T) (*ProjectReconciler, client.Client) {
	t.Helper()
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "team-a", Labels: map[string]string{naming.ProjectLabel: "team-a", "env": "prod"}}}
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
	objs := []client.Object{
		ns, def, ref,
		storageClassGrant("grant-a", "fast"),
		storageClassGrant("grant-b", "slow"),
		&storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "fast"}, Provisioner: "x"},
		&storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "slow"}, Provisioner: "x"},
		&storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "other"}, Provisioner: "x"},
		pvc("team-a", "uses-slow", "slow"),
		pvc("team-a", "uses-other", "other"),
	}
	cl := buildClient(t, objs...)
	r := &ProjectReconciler{Client: cl, Mapper: violationsMapper(), Usage: cl, Factory: jsonpath.NewWithCache()}
	return r, cl
}

func reconcileNamespace(t *testing.T, r *ProjectReconciler, ns string) {
	t.Helper()
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: ns}}); err != nil {
		t.Fatalf("reconcile %s: %v", ns, err)
	}
}

// violationSeries reads the published series without creating one: GaugeVec.With would register an
// empty series for the label set it is asked about, and the count assertions would see it.
func violationSeries(project, object string) float64 {
	ch := make(chan prometheus.Metric, 64)
	go func() {
		grantViolations.Collect(ch)
		close(ch)
	}()
	total := 0.0
	for m := range ch {
		var pb dto.Metric
		if err := m.Write(&pb); err != nil {
			continue
		}
		labels := map[string]string{}
		for _, l := range pb.GetLabel() {
			labels[l.GetName()] = l.GetValue()
		}
		if labels["project"] == project && labels["violating_object_name"] == object && labels["grant"] == "grant-a" {
			total += pb.GetGauge().GetValue()
		}
	}
	return total
}

// TestViolations_UnionOfPoliciesIsNotAViolation: the webhook admits a PVC whose class any applicable
// policy allows, so the metric must not report it; the class no policy allows is reported once per
// applicable policy, exactly as the hook used to.
func TestViolations_UnionOfPoliciesIsNotAViolation(t *testing.T) {
	grantViolations.Reset()
	r, _ := violationsFixture(t)
	reconcileNamespace(t, r, "team-a")

	if got := violationSeries("team-a", "uses-slow"); got != 0 {
		t.Fatalf("a PVC allowed by the second policy was reported as a violation (phantom alert): %v", got)
	}
	if got := violationSeries("team-a", "uses-other"); got != 1 {
		t.Fatalf("a PVC no policy allows must be reported, got %v", got)
	}
	// One series per applicable policy naming the definition: grant-a and grant-b.
	if got := testutil.CollectAndCount(grantViolations); got != 2 {
		t.Fatalf("expected 2 series (one per applicable policy), got %d", got)
	}
}

// TestViolations_SeriesExpireWithTheObject: deleting the violating object removes its series on the
// next reconcile instead of leaving a phantom firing alert behind.
func TestViolations_SeriesExpireWithTheObject(t *testing.T) {
	grantViolations.Reset()
	r, cl := violationsFixture(t)
	reconcileNamespace(t, r, "team-a")
	if got := violationSeries("team-a", "uses-other"); got != 1 {
		t.Fatalf("precondition: violation expected, got %v", got)
	}

	if err := cl.Delete(context.Background(), pvc("team-a", "uses-other", "other")); err != nil {
		t.Fatalf("delete pvc: %v", err)
	}
	reconcileNamespace(t, r, "team-a")
	if got := testutil.CollectAndCount(grantViolations); got != 0 {
		t.Fatalf("series must disappear with the object, %d left", got)
	}
}

// TestViolations_PolicyChangeClearsTheSeries: widening a policy so the class becomes allowed clears
// the violation without touching the object.
func TestViolations_PolicyChangeClearsTheSeries(t *testing.T) {
	grantViolations.Reset()
	r, cl := violationsFixture(t)
	reconcileNamespace(t, r, "team-a")

	g := &grantsv1alpha2.ClusterResourceGrantPolicy{}
	if err := cl.Get(context.Background(), types.NamespacedName{Name: "grant-a"}, g); err != nil {
		t.Fatal(err)
	}
	g.Spec.Resources[0].Allowed = append(g.Spec.Resources[0].Allowed, "other")
	if err := cl.Update(context.Background(), g); err != nil {
		t.Fatal(err)
	}
	reconcileNamespace(t, r, "team-a")
	if got := testutil.CollectAndCount(grantViolations); got != 0 {
		t.Fatalf("violation must clear once a policy allows the class, %d series left", got)
	}
}

// TestViolations_NamespaceGoneClearsTheSeries: a namespace that disappears takes its series with it.
func TestViolations_NamespaceGoneClearsTheSeries(t *testing.T) {
	grantViolations.Reset()
	r, cl := violationsFixture(t)
	reconcileNamespace(t, r, "team-a")

	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "team-a"}}
	if err := cl.Delete(context.Background(), ns); err != nil {
		t.Fatal(err)
	}
	reconcileNamespace(t, r, "team-a")
	if got := testutil.CollectAndCount(grantViolations); got != 0 {
		t.Fatalf("series of a deleted namespace must be dropped, %d left", got)
	}
}

// TestViolations_WildcardGroupIsSkipped mirrors the hook: a rule with apiGroups ["*"] cannot be
// enumerated and is skipped rather than failing the reconcile.
func TestViolations_WildcardGroupIsSkipped(t *testing.T) {
	grantViolations.Reset()
	r, cl := violationsFixture(t)
	ref := &v1alpha1.GrantableClusterResourceReference{}
	if err := cl.Get(context.Background(), types.NamespacedName{Name: "storageclasses-pvc"}, ref); err != nil {
		t.Fatal(err)
	}
	ref.Spec.Rule.APIGroups = []string{"*"}
	if err := cl.Update(context.Background(), ref); err != nil {
		t.Fatal(err)
	}
	reconcileNamespace(t, r, "team-a")
	if got := testutil.CollectAndCount(grantViolations); got != 0 {
		t.Fatalf("a wildcard group must be skipped, got %d series", got)
	}
}

// TestViolations_UnresolvableDefinitionIsSkipped: a definition that cannot be resolved for a
// configuration reason is skipped by the scan, and the definitions after it are still scanned: the
// metric of the namespace keeps being recounted instead of freezing, and the pass does not fail.
func TestViolations_UnresolvableDefinitionIsSkipped(t *testing.T) {
	for name, gk := range map[string][2]string{
		"namespaced":   {"", "PersistentVolumeClaim"},
		"unknown kind": {"example.com", "Unknown"},
	} {
		t.Run(name, func(t *testing.T) {
			grantViolations.Reset()
			r, cl := violationsFixture(t)
			// Named to sort before storageclasses, so an early return would skip its scan.
			bad := &v1alpha1.GrantableClusterResourceDefinition{
				ObjectMeta: metav1.ObjectMeta{Name: "aaa-unresolvable"},
				Spec: v1alpha1.GrantableClusterResourceDefinitionSpec{
					GrantedResource:     &v1alpha1.GrantedResource{APIGroup: gk[0], Kind: gk[1]},
					DefaultAvailability: v1alpha1.AvailabilityNone,
				},
			}
			ref := &v1alpha1.GrantableClusterResourceReference{
				ObjectMeta: metav1.ObjectMeta{Name: "aaa-unresolvable-pvc"},
				Spec: v1alpha1.GrantableClusterResourceReferenceSpec{
					GrantableClusterResourceName: "aaa-unresolvable",
					Rule:                         v1alpha1.UsageRule{APIGroups: []string{""}, APIVersions: []string{"v1"}, Resources: []string{"persistentvolumeclaims"}},
					FieldPaths:                   []v1alpha1.FieldPath{{Path: "$.spec.storageClassName"}},
				},
			}
			// A policy entry for the definition, so the scan does not skip it before resolving it.
			grant := &grantsv1alpha2.ClusterResourceGrantPolicy{
				ObjectMeta: metav1.ObjectMeta{Name: "grant-unresolvable"},
				Spec: grantsv1alpha2.ClusterResourceGrantPolicySpec{
					NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"env": "prod"}},
					Resources:         []v1alpha1.GrantResource{{ResourceName: "aaa-unresolvable", Allowed: []string{"x"}}},
				},
			}
			for _, obj := range []client.Object{bad, ref, grant} {
				if err := cl.Create(context.Background(), obj); err != nil {
					t.Fatal(err)
				}
			}
			reconcileNamespace(t, r, "team-a")
			if got := violationSeries("team-a", "uses-other"); got != 1 {
				t.Fatalf("the definitions after the unresolvable one must still be scanned, got %v", got)
			}
		})
	}
}

// countingReader counts the List calls per kind of list.
type countingReader struct {
	client.Reader
	lists map[string]int
}

func (r *countingReader) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	r.lists[list.GetObjectKind().GroupVersionKind().Kind]++
	return r.Reader.List(ctx, list, opts...)
}

// TestViolations_ListsEachResourceOncePerPass: the references of one resource, such as the class field
// and the beta annotation of a PersistentVolumeClaim, share one list of the namespace per pass, and
// each still reports its own violations.
func TestViolations_ListsEachResourceOncePerPass(t *testing.T) {
	grantViolations.Reset()
	r, cl := violationsFixture(t)
	annotation := &v1alpha1.GrantableClusterResourceReference{
		ObjectMeta: metav1.ObjectMeta{Name: "storageclasses-pvc-annotation"},
		Spec: v1alpha1.GrantableClusterResourceReferenceSpec{
			GrantableClusterResourceName: "storageclasses",
			Rule:                         v1alpha1.UsageRule{APIGroups: []string{""}, APIVersions: []string{"v1"}, Resources: []string{"persistentvolumeclaims"}},
			FieldPaths:                   []v1alpha1.FieldPath{{Path: "$.metadata.annotations['volume.beta.kubernetes.io/storage-class']"}},
		},
	}
	annotated := pvc("team-a", "annotated-other", "slow")
	annotated.Annotations = map[string]string{"volume.beta.kubernetes.io/storage-class": "other"}
	for _, obj := range []client.Object{annotation, annotated} {
		if err := cl.Create(context.Background(), obj); err != nil {
			t.Fatal(err)
		}
	}
	usage := &countingReader{Reader: cl, lists: map[string]int{}}
	r.Usage = usage

	reconcileNamespace(t, r, "team-a")
	if got := usage.lists["PersistentVolumeClaimList"]; got != 1 {
		t.Fatalf("PersistentVolumeClaims listed %d times in one pass, want 1", got)
	}
	if got := violationSeries("team-a", "uses-other"); got != 1 {
		t.Fatalf("the class field must still be reported, got %v", got)
	}
	if got := violationSeries("team-a", "annotated-other"); got != 1 {
		t.Fatalf("the annotation must still be reported, got %v", got)
	}

	reconcileNamespace(t, r, "team-a")
	if got := usage.lists["PersistentVolumeClaimList"]; got != 2 {
		t.Fatalf("a new pass must list again, got %d lists after two passes", got)
	}
}

func TestViolationsIgnoreGrantsOfReplacedProject(t *testing.T) {
	grantViolations.Reset()
	t.Cleanup(grantViolations.Reset)
	r, c := violationsFixture(t)
	project := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{
		Name: "team-a", UID: "old", Labels: map[string]string{naming.ProjectLabel: "team-a"},
	}}
	if err := c.Create(t.Context(), project); err != nil {
		t.Fatal(err)
	}
	b := new(grantsv1alpha2.ClusterResourceGrantPolicy)
	if err := c.Get(t.Context(), client.ObjectKey{Name: "grant-b"}, b); err != nil {
		t.Fatal(err)
	}
	b.Labels = map[string]string{naming.ManagedByProjectLabel: project.Name}
	b.OwnerReferences = []metav1.OwnerReference{*metav1.NewControllerRef(project, v1alpha3.SchemeGroupVersion.WithKind(v1alpha3.ProjectKind))}
	b.Spec.NamespaceSelector = nil
	b.Spec.ProjectSelector = &metav1.LabelSelector{MatchLabels: project.Labels}
	if err := c.Update(t.Context(), b); err != nil {
		t.Fatal(err)
	}
	reconcileNamespace(t, r, project.Name)
	if got := violationSeries(project.Name, "uses-slow"); got != 0 {
		t.Fatalf("the current owner grants slow, got %v violations", got)
	}
	// The informer still holds the project that granted slow.
	current := project.DeepCopy()
	current.UID = "new"
	r.projectReader = buildClient(t, current)
	reconcileNamespace(t, r, project.Name)
	if got := violationSeries(project.Name, "uses-slow"); got != 1 {
		t.Fatalf("the old grant must no longer suppress the violation, got %v", got)
	}
}
