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

	promtestutil "github.com/prometheus/client_golang/prometheus/testutil"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"

	"controller/api/v1alpha1"
	"controller/internal/jsonpath"
)

// TestReferenceUnboundMetric: an unbound reference has a series with the definition name and the
// module that shipped it; the series goes when the definition appears and when the reference is deleted.
func TestReferenceUnboundMetric(t *testing.T) {
	resetUnbound := func() {
		referenceUnbound.Reset()
		publishedUnbound.Lock()
		clear(publishedUnbound.labels)
		publishedUnbound.Unlock()
	}
	resetUnbound()
	t.Cleanup(resetUnbound)

	ref := &v1alpha1.GrantableClusterResourceReference{
		ObjectMeta: metav1.ObjectMeta{Name: "clusternetworks-pod", Labels: map[string]string{"module": "cni-cilium"}},
		Spec: v1alpha1.GrantableClusterResourceReferenceSpec{
			GrantableClusterResourceName: "clusternetworks",
			Rule:                         v1alpha1.UsageRule{APIGroups: []string{""}, APIVersions: []string{"v1"}, Resources: []string{"pods"}},
			FieldPaths:                   []v1alpha1.FieldPath{{Path: "$.metadata.annotations.network"}},
		},
	}
	byRelease := &v1alpha1.GrantableClusterResourceReference{
		ObjectMeta: metav1.ObjectMeta{Name: "by-release", Annotations: map[string]string{"meta.helm.sh/release-name": "some-module"}},
		Spec:       ref.Spec,
	}
	unknown := &v1alpha1.GrantableClusterResourceReference{ObjectMeta: metav1.ObjectMeta{Name: "unknown"}, Spec: ref.Spec}
	cl := buildClient(t, ref, byRelease, unknown)
	rec := &ReferenceReconciler{Client: cl, Factory: jsonpath.NewWithCache()}
	ctx := context.Background()
	reconcile := func(name string) {
		t.Helper()
		if _, err := rec.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: name}}); err != nil {
			t.Fatalf("reconcile %s: %v", name, err)
		}
	}

	for _, n := range []string{"clusternetworks-pod", "by-release", "unknown"} {
		reconcile(n)
	}
	for _, c := range []struct{ ref, module string }{
		{"clusternetworks-pod", "cni-cilium"},
		{"by-release", "some-module"},
		{"unknown", ""},
	} {
		if v := promtestutil.ToFloat64(referenceUnbound.WithLabelValues(c.ref, "clusternetworks", c.module)); v != 1 {
			t.Fatalf("%s: unbound = %v, want 1", c.ref, v)
		}
	}
	if n := promtestutil.CollectAndCount(referenceUnbound); n != 3 {
		t.Fatalf("series = %d, want 3", n)
	}

	// A repeated reconcile with the same labels keeps the series itself, not a re-created one: a
	// re-created series could be missed by a scrape and reset the pending time of the alert.
	before := referenceUnbound.WithLabelValues("clusternetworks-pod", "clusternetworks", "cni-cilium")
	reconcile("clusternetworks-pod")
	if n := promtestutil.CollectAndCount(referenceUnbound); n != 3 {
		t.Fatalf("series after a repeated reconcile = %d, want 3", n)
	}
	if after := referenceUnbound.WithLabelValues("clusternetworks-pod", "clusternetworks", "cni-cilium"); after != before {
		t.Fatal("a repeated reconcile with the same labels re-created the series")
	}
	// A changed module label replaces the series.
	if err := cl.Get(ctx, types.NamespacedName{Name: ref.Name}, ref); err != nil {
		t.Fatal(err)
	}
	ref.Labels["module"] = "sdn"
	if err := cl.Update(ctx, ref); err != nil {
		t.Fatal(err)
	}
	reconcile("clusternetworks-pod")
	if n := promtestutil.CollectAndCount(referenceUnbound); n != 3 {
		t.Fatalf("series after a module change = %d, want 3", n)
	}
	if v := promtestutil.ToFloat64(referenceUnbound.WithLabelValues("clusternetworks-pod", "clusternetworks", "sdn")); v != 1 {
		t.Fatalf("series with the new module = %v, want 1", v)
	}

	// The definition appears: the reference is bound and its series goes.
	def := &v1alpha1.GrantableClusterResourceDefinition{ObjectMeta: metav1.ObjectMeta{Name: "clusternetworks"}}
	if err := cl.Create(ctx, def); err != nil {
		t.Fatal(err)
	}
	reconcile("clusternetworks-pod")
	if n := promtestutil.CollectAndCount(referenceUnbound); n != 2 {
		t.Fatalf("series after binding = %d, want 2", n)
	}

	// A deleted reference loses its series, keyed by the name of the request alone.
	if err := cl.Delete(ctx, unknown); err != nil {
		t.Fatal(err)
	}
	reconcile("unknown")
	if n := promtestutil.CollectAndCount(referenceUnbound); n != 1 {
		t.Fatalf("series after deletion = %d, want 1", n)
	}
	if v := promtestutil.ToFloat64(referenceUnbound.WithLabelValues("by-release", "clusternetworks", "some-module")); v != 1 {
		t.Fatalf("the series of another reference must stay, got %v", v)
	}
}
