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

package gatekeeper

import (
	"context"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestExportSystemPSSViolationOwners(t *testing.T) {
	workload := func(kind, name string) *unstructured.Unstructured {
		object := &unstructured.Unstructured{}
		object.SetGroupVersionKind(schema.FromAPIVersionAndKind(workloadAPIVersions[kind], kind))
		object.SetNamespace("d8-cert-manager")
		object.SetName(name)
		return object
	}
	deployment := workload("Deployment", "cert-manager")
	deployment.SetLabels(map[string]string{"heritage": "deckhouse", "module": "cert-manager"})
	deployment.SetUID("deployment-uid")
	replicaSet := workload("ReplicaSet", "cert-manager-rs")
	replicaSet.SetUID("replica-set-uid")
	if err := unstructured.SetNestedSlice(replicaSet.Object, []interface{}{
		map[string]interface{}{
			"apiVersion": "apps/v1", "kind": "Deployment", "name": deployment.GetName(),
			"uid": string(deployment.GetUID()), "controller": true,
		},
	}, "metadata", "ownerReferences"); err != nil {
		t.Fatal(err)
	}
	pod := workload("Pod", "cert-manager-pod")
	if err := unstructured.SetNestedSlice(pod.Object, []interface{}{
		map[string]interface{}{
			"apiVersion": "apps/v1", "kind": "ReplicaSet", "name": replicaSet.GetName(),
			"uid": string(replicaSet.GetUID()), "controller": true,
		},
	}, "metadata", "ownerReferences"); err != nil {
		t.Fatal(err)
	}
	webhook := workload("Deployment", "external-dns01-webhook")
	mirror := workload("Pod", "mirror")
	mirror.SetAnnotations(map[string]string{"kubernetes.io/config.mirror": "hash"})
	reader := fake.NewClientBuilder().WithObjects(deployment, replicaSet, pod, webhook, mirror).Build()
	constraint := Constraint{
		Meta: ConstraintMeta{Name: "d8-pod-security-restricted-system", SourceType: "PSS"},
		Spec: ConstraintSpec{EnforcementAction: "warn"},
		Status: ConstraintStatus{Violations: []*Violation{
			{Kind: "Pod", Name: pod.GetName(), Namespace: pod.GetNamespace()},
			{Kind: "Deployment", Name: webhook.GetName(), Namespace: webhook.GetNamespace()},
			{Kind: "Pod", Name: mirror.GetName(), Namespace: mirror.GetNamespace()},
			{Kind: "Deployment", Name: "deleted", Namespace: webhook.GetNamespace()},
		}},
	}
	unrelated := constraint
	unrelated.Meta.Name = "d8-pod-security-restricted-warn-d8"
	unrelated.Status.Violations = []*Violation{{Kind: "Pod", Name: "unrelated", Namespace: "d8-cert-manager"}}

	metrics := (&SystemPSSOwnerExporter{}).Export(context.Background(), reader, []Constraint{constraint, unrelated, constraint})
	require.Len(t, metrics, 4)
	owners := make(map[string]string)
	for _, metric := range metrics {
		var sample dto.Metric
		require.NoError(t, metric.Write(&sample))
		labels := make(map[string]string)
		for _, label := range sample.Label {
			labels[label.GetName()] = label.GetValue()
		}
		owners[labels["violating_name"]] = labels["owner_type"] + "/" + labels["module"]
	}
	require.Equal(t, map[string]string{
		"cert-manager-pod":       "module/cert-manager",
		"external-dns01-webhook": "workload/",
		"mirror":                 "unknown/",
		"deleted":                "unknown/",
	}, owners)
}

func TestPodOwnerPersistsUntilAuditDropsDeletedPod(t *testing.T) {
	const namespace = "d8-test"
	pod := &unstructured.Unstructured{}
	pod.SetGroupVersionKind(schema.FromAPIVersionAndKind("v1", "Pod"))
	pod.SetNamespace(namespace)
	pod.SetName("app")
	reader := fake.NewClientBuilder().WithObjects(pod).Build()
	constraint := Constraint{
		Meta: ConstraintMeta{Name: "d8-pod-security-restricted-system", SourceType: "PSS"},
		Spec: ConstraintSpec{EnforcementAction: "warn"},
		Status: ConstraintStatus{Violations: []*Violation{
			{Kind: "Pod", Name: pod.GetName(), Namespace: namespace},
		}},
	}
	var exporter SystemPSSOwnerExporter
	exportOwner := func(reader client.Reader) string {
		t.Helper()
		metrics := exporter.Export(t.Context(), reader, []Constraint{constraint})
		require.Len(t, metrics, 1)
		var sample dto.Metric
		require.NoError(t, metrics[0].Write(&sample))
		for _, label := range sample.Label {
			if label.GetName() == "owner_type" {
				return label.GetValue()
			}
		}
		t.Fatal("missing owner_type")
		return ""
	}

	require.Equal(t, "workload", exportOwner(reader))
	require.NoError(t, reader.Delete(t.Context(), pod))
	broken := &workloadListReader{Reader: reader, calls: make(map[string]int), failKind: "PodList"}
	require.Equal(t, "unknown", exportOwner(broken))
	require.Equal(t, "workload", exportOwner(reader))

	replacement := pod.DeepCopy()
	replacement.SetResourceVersion("")
	replacement.SetName("app-next")
	require.NoError(t, reader.Create(t.Context(), replacement))
	constraint.Status.Violations[0].Name = replacement.GetName()
	require.Equal(t, "workload", exportOwner(reader))

	constraint.Status.Violations[0].Name = pod.GetName()
	require.Equal(t, "unknown", exportOwner(reader))
}

type stalledOwnerReader struct {
	client.Reader
}

func (stalledOwnerReader) List(ctx context.Context, _ client.ObjectList, _ ...client.ListOption) error {
	<-ctx.Done()
	return ctx.Err()
}

func TestOwnerLookupSharesDeadlineAcrossNamespaces(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		constraint := Constraint{
			Meta: ConstraintMeta{Name: "d8-pod-security-restricted-system", SourceType: "PSS"},
			Spec: ConstraintSpec{EnforcementAction: "warn"},
		}
		for i := range 40 {
			constraint.Status.Violations = append(constraint.Status.Violations, &Violation{
				Namespace: fmt.Sprintf("d8-test-%d", i), Kind: "Pod", Name: "app",
			})
		}

		start := time.Now()
		metrics := (&SystemPSSOwnerExporter{}).Export(t.Context(), stalledOwnerReader{}, []Constraint{constraint})
		require.LessOrEqual(t, time.Since(start), 10*time.Second)
		require.Len(t, metrics, 40)
		for _, metric := range metrics {
			var sample dto.Metric
			require.NoError(t, metric.Write(&sample))
			labels := make(map[string]string)
			for _, label := range sample.Label {
				labels[label.GetName()] = label.GetValue()
			}
			require.Equal(t, "unknown", labels["owner_type"])
		}
	})
}

func TestModuleOrigins(t *testing.T) {
	var modules []client.Object
	for name, source := range map[string]string{"prometheus": "Embedded", "okmeter": "deckhouse", "pending": ""} {
		module := &unstructured.Unstructured{}
		module.SetGroupVersionKind(schema.GroupVersionKind{Group: "deckhouse.io", Version: "v1alpha1", Kind: "Module"})
		module.SetName(name)
		require.NoError(t, unstructured.SetNestedField(module.Object, source, "properties", "source"))
		modules = append(modules, module)
	}
	reader := fake.NewClientBuilder().WithObjects(modules...).Build()
	require.Equal(t, map[string]string{"prometheus": "embedded", "okmeter": "external"}, moduleOrigins(context.Background(), reader))
}

func TestExportSystemPSSViolationOwnersMarksPodsWithReportedControllers(t *testing.T) {
	makeObject := func(kind, name string) *unstructured.Unstructured {
		object := &unstructured.Unstructured{}
		object.SetGroupVersionKind(schema.FromAPIVersionAndKind(workloadAPIVersions[kind], kind))
		object.SetNamespace("d8-cert-manager")
		object.SetName(name)
		return object
	}
	deployment := makeObject("Deployment", "webhook")
	deployment.SetUID("deployment-uid")
	replicaSet := makeObject("ReplicaSet", "webhook-rs")
	replicaSet.SetUID("replica-set-uid")
	controller := true
	replicaSet.SetOwnerReferences([]metav1.OwnerReference{{
		APIVersion: "apps/v1", Kind: "Deployment", Name: deployment.GetName(), UID: deployment.GetUID(), Controller: &controller,
	}})
	pod := makeObject("Pod", "webhook-pod")
	pod.SetOwnerReferences([]metav1.OwnerReference{{
		APIVersion: "apps/v1", Kind: "ReplicaSet", Name: replicaSet.GetName(), UID: replicaSet.GetUID(), Controller: &controller,
	}})
	reader := fake.NewClientBuilder().WithObjects(deployment, replicaSet, pod).Build()

	constraintWithViolation := func(name string, object *unstructured.Unstructured) Constraint {
		return Constraint{
			Meta: ConstraintMeta{Name: name, SourceType: "PSS"},
			Spec: ConstraintSpec{EnforcementAction: "warn"},
			Status: ConstraintStatus{Violations: []*Violation{
				{Kind: object.GetKind(), Name: object.GetName(), Namespace: object.GetNamespace()},
			}},
		}
	}
	podViolation := constraintWithViolation("d8-pod-security-baseline-system", pod)
	deploymentViolation := constraintWithViolation("d8-pod-security-restricted-system", deployment)

	for _, tc := range []struct {
		name        string
		constraints []Constraint
		want        map[string]string
	}{
		{
			name:        "controller reported in a separate constraint",
			constraints: []Constraint{podViolation, deploymentViolation},
			want:        map[string]string{"webhook": "false", "webhook-pod": "true"},
		},
		{
			name:        "only pod reported",
			constraints: []Constraint{podViolation},
			want:        map[string]string{"webhook-pod": "false"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			metrics := (&SystemPSSOwnerExporter{}).Export(context.Background(), reader, tc.constraints)
			coverage := make(map[string]string)
			for _, metric := range metrics {
				var sample dto.Metric
				require.NoError(t, metric.Write(&sample))
				labels := make(map[string]string)
				for _, label := range sample.GetLabel() {
					labels[label.GetName()] = label.GetValue()
				}
				require.Equal(t, "workload", labels["owner_type"])
				coverage[labels["violating_name"]] = labels["covered_by_controller"]
			}
			require.Equal(t, tc.want, coverage)
		})
	}
}

type workloadListReader struct {
	client.Reader
	calls    map[string]int
	failKind string
}

func (r *workloadListReader) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	kind := list.GetObjectKind().GroupVersionKind().Kind
	r.calls[kind]++
	if kind == r.failKind {
		return context.DeadlineExceeded
	}
	return r.Reader.List(ctx, list, opts...)
}

func TestOperatorDaemonSetAndPods(t *testing.T) {
	const ns = "d8-virtualization"
	makeDS := func(name string) *unstructured.Unstructured {
		ds := &unstructured.Unstructured{}
		ds.SetGroupVersionKind(schema.FromAPIVersionAndKind("apps/v1", "DaemonSet"))
		ds.SetNamespace(ns)
		ds.SetName(name)
		ds.SetUID("handler-uid")
		ds.SetLabels(map[string]string{
			"app.kubernetes.io/managed-by":                  "virt-operator-internal-virtualization",
			"kubevirt.internal.virtualization.deckhouse.io": "virt-handler",
		})
		return ds
	}
	handler := makeDS("virt-handler")
	clientDS := makeDS("client")
	clientDS.SetUID("client-uid")
	objects := []client.Object{handler, clientDS}
	controller := true
	for i := 0; i < 50; i++ {
		pod := &unstructured.Unstructured{}
		pod.SetGroupVersionKind(schema.FromAPIVersionAndKind("v1", "Pod"))
		pod.SetName(fmt.Sprintf("virt-handler-%d", i))
		pod.SetNamespace(ns)
		pod.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "DaemonSet", Name: handler.GetName(), UID: handler.GetUID(), Controller: &controller}})
		objects = append(objects, pod)
	}
	constraint := Constraint{
		Meta: ConstraintMeta{Name: "d8-pod-security-restricted-system", SourceType: "PSS"},
		Spec: ConstraintSpec{EnforcementAction: "warn"},
	}
	for _, obj := range objects {
		constraint.Status.Violations = append(constraint.Status.Violations, &Violation{
			Kind: obj.GetObjectKind().GroupVersionKind().Kind, Name: obj.GetName(), Namespace: ns,
		})
	}
	reader := &workloadListReader{Reader: fake.NewClientBuilder().WithObjects(objects...).Build(), calls: map[string]int{}, failKind: "PodList"}
	for _, fail := range []bool{true, false} {
		if !fail {
			reader.failKind = ""
		}
		metrics := (&SystemPSSOwnerExporter{}).Export(context.Background(), reader, []Constraint{constraint})
		require.Len(t, metrics, len(objects))
		for _, metric := range metrics {
			var sample dto.Metric
			require.NoError(t, metric.Write(&sample))
			labels := map[string]string{}
			for _, label := range sample.Label {
				labels[label.GetName()] = label.GetValue()
			}
			switch {
			case labels["violating_name"] == "client":
				require.Equal(t, "workload", labels["owner_type"])
			case fail && labels["violating_kind"] == "Pod":
				require.Equal(t, "unknown", labels["owner_type"])
			default:
				require.Equal(t, "module", labels["owner_type"])
				require.Equal(t, "virtualization", labels["module"])
			}
		}
	}
	require.Equal(t, map[string]int{"DaemonSetList": 2, "PodList": 2, "ModuleList": 2}, reader.calls)
}

func TestCodeGitalyOwner(t *testing.T) {
	controller := true
	sts := &unstructured.Unstructured{}
	sts.SetGroupVersionKind(schema.FromAPIVersionAndKind("apps/v1", "StatefulSet"))
	sts.SetNamespace("d8-code")
	sts.SetName("gitaly-default")
	sts.SetUID("sts-uid")
	sts.SetLabels(map[string]string{"app.kubernetes.io/managed-by": "code-operator", "app.kubernetes.io/name": "code", "app.kubernetes.io/instance": "code", "app.kubernetes.io/component": "gitaly", "storage": "default"})
	sts.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: "deckhouse.io/v1", Kind: "CodeInstance", Name: "code", UID: "code-uid", Controller: &controller}})
	pod := &unstructured.Unstructured{}
	pod.SetGroupVersionKind(schema.FromAPIVersionAndKind("v1", "Pod"))
	pod.SetNamespace(sts.GetNamespace())
	pod.SetName("gitaly-default-0")
	pod.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "StatefulSet", Name: sts.GetName(), UID: sts.GetUID(), Controller: &controller}})
	reader := fake.NewClientBuilder().WithObjects(sts, pod).Build()
	cache := &namespaceWorkloads{namespace: sts.GetNamespace(), kinds: map[string]map[string]*metav1.PartialObjectMetadata{}}
	stsKey := workloadKey{ObjectKey: client.ObjectKey{Namespace: sts.GetNamespace(), Name: sts.GetName()}, kind: "StatefulSet"}
	podKey := workloadKey{ObjectKey: client.ObjectKey{Namespace: pod.GetNamespace(), Name: pod.GetName()}, kind: "Pod"}
	for _, key := range []workloadKey{stsKey, podKey} {
		owner := resolveWorkloadOwner(context.Background(), reader, cache, map[workloadKey]bool{stsKey: true}, key)
		require.Equal(t, "module", owner.category)
		require.Equal(t, "code", owner.module)
		if key == podKey {
			require.True(t, owner.coveredByController)
		}
	}
	sts.SetName("another")
	reader = fake.NewClientBuilder().WithObjects(sts).Build()
	cache = &namespaceWorkloads{namespace: sts.GetNamespace(), kinds: map[string]map[string]*metav1.PartialObjectMetadata{}}
	key := workloadKey{ObjectKey: client.ObjectKey{Namespace: sts.GetNamespace(), Name: sts.GetName()}, kind: "StatefulSet"}
	require.Equal(t, "unknown", resolveWorkloadOwner(context.Background(), reader, cache, nil, key).category)
}

func TestALBInstanceOwner(t *testing.T) {
	controller := true
	deployment := &unstructured.Unstructured{}
	deployment.SetGroupVersionKind(schema.FromAPIVersionAndKind("apps/v1", "Deployment"))
	deployment.SetNamespace("d8-managed-memcached")
	deployment.SetName("d8-alb-proxy-example")
	deployment.SetUID("deployment-uid")
	deployment.SetLabels(map[string]string{"heritage": "deckhouse", "app": "d8-alb", "alb.deckhouse.io/instance": "example"})
	deployment.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: "network.deckhouse.io/v1alpha1", Kind: "ALBInstance", Name: "example", UID: "alb-uid", Controller: &controller}})
	replica := &unstructured.Unstructured{}
	replica.SetGroupVersionKind(schema.FromAPIVersionAndKind("apps/v1", "ReplicaSet"))
	replica.SetNamespace(deployment.GetNamespace())
	replica.SetName("proxy-replica")
	replica.SetUID("replica-uid")
	replica.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "Deployment", Name: deployment.GetName(), UID: deployment.GetUID(), Controller: &controller}})
	pod := &unstructured.Unstructured{}
	pod.SetGroupVersionKind(schema.FromAPIVersionAndKind("v1", "Pod"))
	pod.SetNamespace(deployment.GetNamespace())
	pod.SetName("proxy-pod")
	pod.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "ReplicaSet", Name: replica.GetName(), UID: replica.GetUID(), Controller: &controller}})
	reader := fake.NewClientBuilder().WithObjects(deployment, replica, pod).Build()
	cache := &namespaceWorkloads{namespace: deployment.GetNamespace(), kinds: map[string]map[string]*metav1.PartialObjectMetadata{}}
	deploymentKey := workloadKey{ObjectKey: client.ObjectKey{Namespace: deployment.GetNamespace(), Name: deployment.GetName()}, kind: "Deployment"}
	podKey := workloadKey{ObjectKey: client.ObjectKey{Namespace: pod.GetNamespace(), Name: pod.GetName()}, kind: "Pod"}
	for _, key := range []workloadKey{deploymentKey, podKey} {
		owner := resolveWorkloadOwner(context.Background(), reader, cache, map[workloadKey]bool{deploymentKey: true}, key)
		require.Equal(t, "module", owner.category)
		require.Equal(t, "alb", owner.module)
		if key == podKey {
			require.True(t, owner.coveredByController)
		}
	}
	deployment.SetLabels(map[string]string{"heritage": "deckhouse", "app": "d8-alb", "alb.deckhouse.io/instance": "another"})
	reader = fake.NewClientBuilder().WithObjects(deployment).Build()
	cache = &namespaceWorkloads{namespace: deployment.GetNamespace(), kinds: map[string]map[string]*metav1.PartialObjectMetadata{}}
	require.Equal(t, "unknown", resolveWorkloadOwner(context.Background(), reader, cache, nil, deploymentKey).category)
}

func TestSeaweedFSOwner(t *testing.T) {
	controller := true
	sts := &unstructured.Unstructured{}
	sts.SetGroupVersionKind(schema.FromAPIVersionAndKind("apps/v1", "StatefulSet"))
	sts.SetNamespace("d8-sds-object")
	sts.SetName("example-seaweedfs-master")
	sts.SetUID("sts-uid")
	sts.SetLabels(map[string]string{"app.kubernetes.io/managed-by": "sds-object", "app.kubernetes.io/name": "seaweedfs", "storage.deckhouse.io/object-store": "example"})
	sts.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: "storage.deckhouse.io/v1alpha1", Kind: "SeaweedFSStore", Name: "example", UID: "store-uid", Controller: &controller}})
	pod := &unstructured.Unstructured{}
	pod.SetGroupVersionKind(schema.FromAPIVersionAndKind("v1", "Pod"))
	pod.SetNamespace(sts.GetNamespace())
	pod.SetName("example-seaweedfs-master-0")
	pod.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "StatefulSet", Name: sts.GetName(), UID: sts.GetUID(), Controller: &controller}})
	reader := fake.NewClientBuilder().WithObjects(sts, pod).Build()
	cache := &namespaceWorkloads{namespace: sts.GetNamespace(), kinds: map[string]map[string]*metav1.PartialObjectMetadata{}}
	for _, key := range []workloadKey{{ObjectKey: client.ObjectKey{Namespace: sts.GetNamespace(), Name: sts.GetName()}, kind: "StatefulSet"}, {ObjectKey: client.ObjectKey{Namespace: pod.GetNamespace(), Name: pod.GetName()}, kind: "Pod"}} {
		owner := resolveWorkloadOwner(context.Background(), reader, cache, nil, key)
		require.Equal(t, "module", owner.category)
		require.Equal(t, "sds-object", owner.module)
	}
}

func TestStorageFoundationExporterOwner(t *testing.T) {
	deployment := &unstructured.Unstructured{}
	deployment.SetGroupVersionKind(schema.FromAPIVersionAndKind("apps/v1", "Deployment"))
	deployment.SetNamespace("d8-storage-foundation")
	deployment.SetName("deploy-for-pvc-example")
	deployment.SetLabels(map[string]string{"app": "data-exporter"})
	deployment.SetAnnotations(map[string]string{"storage-foundation.deckhouse.io/storage-manager-name": "example", "storage-foundation.deckhouse.io/storage-manager-namespace": "default"})
	reader := fake.NewClientBuilder().WithObjects(deployment).Build()
	cache := &namespaceWorkloads{namespace: deployment.GetNamespace(), kinds: map[string]map[string]*metav1.PartialObjectMetadata{}}
	key := workloadKey{ObjectKey: client.ObjectKey{Namespace: deployment.GetNamespace(), Name: deployment.GetName()}, kind: "Deployment"}
	owner := resolveWorkloadOwner(context.Background(), reader, cache, nil, key)
	require.Equal(t, "module", owner.category)
	require.Equal(t, "storage-foundation", owner.module)
}

func TestLegacyVolumeDataExporterOwner(t *testing.T) {
	deployment := &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "apps/v1", "kind": "Deployment",
		"metadata": map[string]interface{}{"name": "deploy-for-pvc-example", "namespace": "d8-storage-volume-data-manager", "uid": "exporter-uid", "labels": map[string]interface{}{"app": "data-exporter"}},
		"spec": map[string]interface{}{"template": map[string]interface{}{
			"metadata": map[string]interface{}{
				"annotations": map[string]interface{}{"storage.deckhouse.io/storage-manager-name": "example", "storage.deckhouse.io/storage-manager-namespace": "default"},
				"labels":      map[string]interface{}{"app": "data-exporter", "storage.deckhouse.io/storage-manager-deployment-name": "deploy-for-pvc-example"},
			},
			"spec": map[string]interface{}{"serviceAccountName": "data-exporter"},
		}},
	}}
	reader := fake.NewClientBuilder().WithObjects(deployment).Build()
	key := workloadKey{ObjectKey: client.ObjectKeyFromObject(deployment), kind: "Deployment"}
	cache := &namespaceWorkloads{namespace: key.Namespace, kinds: map[string]map[string]*metav1.PartialObjectMetadata{}}
	owner := resolveWorkloadOwner(context.Background(), reader, cache, nil, key)
	require.Equal(t, "module", owner.category)
	require.Equal(t, "storage-volume-data-manager", owner.module)

	controller := true
	replicaSet := &unstructured.Unstructured{}
	replicaSet.SetGroupVersionKind(schema.FromAPIVersionAndKind("apps/v1", "ReplicaSet"))
	replicaSet.SetNamespace(key.Namespace)
	replicaSet.SetName("exporter-replicaset")
	replicaSet.SetUID("replicaset-uid")
	replicaSet.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "Deployment", Name: key.Name, UID: deployment.GetUID(), Controller: &controller}})
	pod := &unstructured.Unstructured{}
	pod.SetGroupVersionKind(schema.FromAPIVersionAndKind("v1", "Pod"))
	pod.SetNamespace(key.Namespace)
	pod.SetName("exporter-pod")
	pod.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "ReplicaSet", Name: replicaSet.GetName(), UID: replicaSet.GetUID(), Controller: &controller}})
	podReader := fake.NewClientBuilder().WithObjects(deployment, replicaSet, pod).Build()
	podCache := &namespaceWorkloads{namespace: key.Namespace, kinds: map[string]map[string]*metav1.PartialObjectMetadata{}}
	podKey := workloadKey{ObjectKey: client.ObjectKeyFromObject(pod), kind: "Pod"}
	podOwner := resolveWorkloadOwner(context.Background(), podReader, podCache, map[workloadKey]bool{key: true}, podKey)
	require.Equal(t, "module", podOwner.category)
	require.Equal(t, "storage-volume-data-manager", podOwner.module)
	require.True(t, podOwner.coveredByController)

	// A similarly named customer Deployment without the export markers stays a workload.
	customer := deployment.DeepCopy()
	unstructured.RemoveNestedField(customer.Object, "spec", "template", "metadata", "annotations")
	customerReader := fake.NewClientBuilder().WithObjects(customer).Build()
	customerCache := &namespaceWorkloads{namespace: key.Namespace, kinds: map[string]map[string]*metav1.PartialObjectMetadata{}}
	require.Equal(t, "workload", resolveWorkloadOwner(context.Background(), customerReader, customerCache, nil, key).category)

	// A replaced Deployment must not be attributed using stale metadata.
	staleCache := &namespaceWorkloads{namespace: key.Namespace}
	require.Equal(t, "unknown", staleCache.legacyExporterCategory(context.Background(), reader, key, "other-uid"))
}

func TestPrometheusOperatorOwner(t *testing.T) {
	controller := true
	sts := &unstructured.Unstructured{}
	sts.SetGroupVersionKind(schema.FromAPIVersionAndKind("apps/v1", "StatefulSet"))
	sts.SetNamespace("d8-monitoring")
	sts.SetName("prometheus-main")
	sts.SetLabels(map[string]string{"heritage": "deckhouse", "module": "prometheus", "operator.prometheus.io/name": "main"})
	sts.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: "monitoring.coreos.com/v1", Kind: "Prometheus", Name: "main", UID: "prometheus-uid", Controller: &controller}})
	reader := fake.NewClientBuilder().WithObjects(sts).Build()
	cache := &namespaceWorkloads{namespace: sts.GetNamespace(), kinds: map[string]map[string]*metav1.PartialObjectMetadata{}}
	key := workloadKey{ObjectKey: client.ObjectKey{Namespace: sts.GetNamespace(), Name: sts.GetName()}, kind: "StatefulSet"}
	owner := resolveWorkloadOwner(context.Background(), reader, cache, nil, key)
	require.Equal(t, "module", owner.category)
	require.Equal(t, "prometheus", owner.module)
}
