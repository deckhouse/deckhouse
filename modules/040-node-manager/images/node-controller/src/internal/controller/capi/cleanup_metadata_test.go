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

package capi

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	deckhousev1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
	"github.com/deckhouse/node-controller/internal/cloudprovider"
	"github.com/deckhouse/node-controller/internal/common"
	ngcommon "github.com/deckhouse/node-controller/internal/controller/nodegroup/common"
)

func TestPrepareCleanupRegistrationRecoversCAPIV1Beta2Reference(t *testing.T) {
	ng := cleanupTestNodeGroup("worker")
	md := cleanupTestMachineDeployment(ng.Name, "infrastructure.cluster.x-k8s.io", "TestMachineTemplate")
	r := fakeReconciler(t, ng, md)
	r.APIReader = r.Client
	mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{{Group: "infrastructure.cluster.x-k8s.io", Version: "v1alpha1"}})
	mapper.AddSpecific(schema.GroupVersionKind{
		Group: "infrastructure.cluster.x-k8s.io", Version: "v1alpha1", Kind: "TestMachineTemplate",
	}, schema.GroupVersionResource{
		Group: "infrastructure.cluster.x-k8s.io", Version: "v1alpha1", Resource: "testmachinetemplates",
	}, schema.GroupVersionResource{
		Group: "infrastructure.cluster.x-k8s.io", Version: "v1alpha1", Resource: "testmachinetemplates",
	}, meta.RESTScopeNamespace)
	r.Mapper = mapper

	registration, err := r.prepareCleanupRegistration(t.Context(), ng, cloudprovider.Registration{
		CAPIMachineTemplateAPIVersion: "infrastructure.cluster.x-k8s.io/v1beta1",
		CAPIMachineTemplateKind:       "NewMachineTemplate",
	})
	require.NoError(t, err)
	assert.Equal(t, "infrastructure.cluster.x-k8s.io/v1alpha1", registration.CAPIMachineTemplateAPIVersion)
	assert.Equal(t, "TestMachineTemplate", registration.CAPIMachineTemplateKind)
	assert.Equal(t, "infrastructure.cluster.x-k8s.io/v1alpha1/TestMachineTemplate", ng.Annotations[cleanupTemplateGVKAnnotation])
	assert.Equal(t, cloudprovider.EngineCAPI, ng.Annotations[cleanupEngineAnnotation])
}

func TestPrepareCleanupRegistrationSupportsHistoricReferenceWithoutAPIGroup(t *testing.T) {
	ng := cleanupTestNodeGroup("worker")
	md := cleanupTestMachineDeployment(ng.Name, "", "TestMachineTemplate")
	require.NoError(t, unstructured.SetNestedField(md.Object, "v1alpha1",
		"spec", "template", "spec", "infrastructureRef", "apiVersion"))
	r := fakeReconciler(t, ng, md)
	r.APIReader = r.Client

	registration, err := r.prepareCleanupRegistration(t.Context(), ng, cloudprovider.Registration{})
	require.NoError(t, err)
	assert.Equal(t, "infrastructure.cluster.x-k8s.io/v1alpha1", registration.CAPIMachineTemplateAPIVersion)
	assert.Equal(t, "TestMachineTemplate", registration.CAPIMachineTemplateKind)
}

func TestPrepareCleanupRegistrationFailsBeforeDeleteWhenKindCannotResolve(t *testing.T) {
	ng := cleanupTestNodeGroup("worker")
	md := cleanupTestMachineDeployment(ng.Name, "infrastructure.cluster.x-k8s.io", "MissingMachineTemplate")
	r := fakeReconciler(t, ng, md)
	r.APIReader = r.Client
	r.Mapper = meta.NewDefaultRESTMapper(nil)

	_, err := r.prepareCleanupRegistration(t.Context(), ng, cloudprovider.Registration{})
	require.Error(t, err)
	assert.NotContains(t, ng.Annotations, cleanupTemplateGVKAnnotation)
}

func TestPrepareCleanupRegistrationRecoversMCMMachineClassKind(t *testing.T) {
	ng := cleanupTestNodeGroup("worker")
	md := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "machine.sapcloud.io/v1alpha1", "kind": "MachineDeployment",
		"metadata": map[string]any{
			"name": "worker-a", "namespace": common.MachineNamespace,
			"labels": map[string]any{ngcommon.MachineDeploymentNodeGroupLabel: ng.Name},
		},
		"spec": map[string]any{"template": map[string]any{"spec": map[string]any{
			"class": map[string]any{"kind": "TestMachineClass", "name": "worker-a"},
		}}},
	}}
	r := fakeReconciler(t, ng, md)
	r.APIReader = r.Client

	registration, err := r.prepareCleanupRegistration(t.Context(), ng, cloudprovider.Registration{})
	require.NoError(t, err)
	assert.Equal(t, "TestMachineClass", registration.MachineClassKind)
	assert.Equal(t, "TestMachineClass", ng.Annotations[cleanupMachineClassKindAnnotation])
	assert.Equal(t, cloudprovider.EngineMCM, ng.Annotations[cleanupEngineAnnotation])
}

func TestReconcileCleanupRejectsNonInfrastructureGVK(t *testing.T) {
	for _, target := range []string{"v1/Secret", "apps/v1/Deployment", "v1/ExampleMachineTemplate"} {
		t.Run(target, func(t *testing.T) {
			ng := cleanupTestNodeGroup("worker")
			ng.Finalizers = []string{mdCleanupFinalizer}
			ng.Annotations = map[string]string{cleanupTemplateGVKAnnotation: target}
			now := metav1.Now()
			ng.DeletionTimestamp = &now

			secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
				Name: "test", Namespace: common.MachineNamespace,
				Labels: map[string]string{ngcommon.MachineDeploymentNodeGroupLabel: ng.Name},
			}}
			r := fakeReconciler(t, ng, secret)
			r.APIReader = r.Client

			_, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ng)})
			require.ErrorContains(t, err, "cleanup template GVK")
			require.NoError(t, r.Client.Get(t.Context(), client.ObjectKeyFromObject(secret), secret))
		})
	}
}

func TestCleanupRecoversMixedVerifiedKinds(t *testing.T) {
	const apiVersion = "infrastructure.example.io/v1beta1"

	ng := cleanupTestNodeGroup("worker")
	ng.Annotations = map[string]string{
		cleanupTemplateGVKAnnotation:      apiVersion + "/FirstMachineTemplate",
		cleanupMachineClassKindAnnotation: "FirstMachineClass",
	}

	objects := []runtime.Object{ng}
	for _, target := range []struct{ zone, template, class string }{
		{"a", "FirstMachineTemplate", "FirstMachineClass"},
		{"b", "SecondMachineTemplate", "SecondMachineClass"},
		{"c", "SecondMachineTemplate", "SecondMachineClass"},
	} {
		md := cleanupTestMachineDeployment(ng.Name, "infrastructure.example.io", target.template)
		md.SetName("worker-" + target.zone)
		require.NoError(t, unstructured.SetNestedField(md.Object, apiVersion, "spec", "template", "spec", "infrastructureRef", "apiVersion"))
		mcm := md.DeepCopy()
		mcm.SetAPIVersion("machine.sapcloud.io/v1alpha1")
		require.NoError(t, unstructured.SetNestedField(mcm.Object, target.class, "spec", "template", "spec", "class", "kind"))
		objects = append(objects, md, mcm)
	}

	r := fakeReconciler(t, objects...)
	r.APIReader = r.Client

	targets, err := r.registrationForCleanup(t.Context(), ng)
	require.NoError(t, err)
	require.ElementsMatch(t, []cloudprovider.Registration{
		{CAPIMachineTemplateAPIVersion: apiVersion, CAPIMachineTemplateKind: "FirstMachineTemplate"},
		{CAPIMachineTemplateAPIVersion: apiVersion, CAPIMachineTemplateKind: "SecondMachineTemplate"},
		{MachineClassKind: "FirstMachineClass"},
		{MachineClassKind: "SecondMachineClass"},
	}, targets)
	require.Equal(t, apiVersion+"/FirstMachineTemplate,"+apiVersion+"/SecondMachineTemplate", ng.Annotations[cleanupTemplateGVKAnnotation])
	require.Equal(t, "FirstMachineClass,SecondMachineClass", ng.Annotations[cleanupMachineClassKindAnnotation])
}

func TestReconcileCleanupDoesNotRequireProviderCatalog(t *testing.T) {
	ng := cleanupTestNodeGroup("worker")
	ng.Finalizers = []string{mdCleanupFinalizer}
	now := metav1.Now()
	ng.DeletionTimestamp = &now
	ng.Annotations = map[string]string{
		cleanupTemplateGVKAnnotation:      "infrastructure.cluster.x-k8s.io/v1alpha1/TestMachineTemplate",
		cleanupMachineClassKindAnnotation: "TestMachineClass",
	}

	capiMD := cleanupTestMachineDeployment(ng.Name, "infrastructure.cluster.x-k8s.io", "TestMachineTemplate")
	require.NoError(t, unstructured.SetNestedField(capiMD.Object, "infrastructure.cluster.x-k8s.io/v1alpha1",
		"spec", "template", "spec", "infrastructureRef", "apiVersion"))

	template := newUnstructured("infrastructure.cluster.x-k8s.io", "v1alpha1", "TestMachineTemplate")
	template.SetName("worker-template")
	template.SetNamespace(common.MachineNamespace)
	template.SetLabels(map[string]string{ngcommon.MachineDeploymentNodeGroupLabel: ng.Name})

	mcmMD := newUnstructured("machine.sapcloud.io", "v1alpha1", "MachineDeployment")
	mcmMD.SetName("worker-mcm")
	mcmMD.SetNamespace(common.MachineNamespace)
	mcmMD.SetLabels(map[string]string{ngcommon.MachineDeploymentNodeGroupLabel: ng.Name})
	require.NoError(t, unstructured.SetNestedMap(mcmMD.Object, map[string]any{
		"kind": "TestMachineClass", "name": "worker-class",
	}, "spec", "template", "spec", "class"))

	machineClass := newUnstructured("machine.sapcloud.io", "v1alpha1", "TestMachineClass")
	machineClass.SetName("worker-class")
	machineClass.SetNamespace(common.MachineNamespace)
	machineClass.SetLabels(map[string]string{ngcommon.MachineDeploymentNodeGroupLabel: ng.Name})

	r := fakeReconciler(t, ng, capiMD, template, mcmMD, machineClass)
	wrapped := interceptor.NewClient(r.Client.(client.WithWatch), interceptor.Funcs{
		List: func(ctx context.Context, underlying client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if list.GetObjectKind().GroupVersionKind().Group == "deckhouse.io" &&
				list.GetObjectKind().GroupVersionKind().Kind == "InfraProviderList" {
				return apierrors.NewForbidden(schema.GroupResource{Group: "deckhouse.io", Resource: "infraproviders"}, "", nil)
			}

			return underlying.List(ctx, list, opts...)
		},
	})
	r.Client = wrapped
	r.APIReader = wrapped
	request := ctrl.Request{NamespacedName: types.NamespacedName{Name: ng.Name}}

	result, err := r.Reconcile(t.Context(), request)
	require.NoError(t, err)
	assert.Equal(t, cleanupRetryInterval, result.RequeueAfter)
	assert.True(t, apierrors.IsNotFound(r.Client.Get(t.Context(), client.ObjectKeyFromObject(capiMD), capiMD)))
	assert.True(t, apierrors.IsNotFound(r.Client.Get(t.Context(), client.ObjectKeyFromObject(template), template)))
	assert.True(t, apierrors.IsNotFound(r.Client.Get(t.Context(), client.ObjectKeyFromObject(mcmMD), mcmMD)))

	_, err = r.Reconcile(t.Context(), request)
	require.NoError(t, err)
	assert.True(t, apierrors.IsNotFound(r.Client.Get(t.Context(), request.NamespacedName, &deckhousev1.NodeGroup{})))
	assert.True(t, apierrors.IsNotFound(r.Client.Get(t.Context(), client.ObjectKeyFromObject(machineClass), machineClass)))
}

func TestReconcileCleanupFailureKeepsFinalizerWithoutProviderCatalog(t *testing.T) {
	ng := cleanupTestNodeGroup("worker")
	ng.Finalizers = []string{mdCleanupFinalizer}
	now := metav1.Now()
	ng.DeletionTimestamp = &now
	ng.Annotations = map[string]string{
		cleanupTemplateGVKAnnotation: "infrastructure.cluster.x-k8s.io/v1alpha1/TestMachineTemplate",
	}
	capiMD := cleanupTestMachineDeployment(ng.Name, "infrastructure.cluster.x-k8s.io", "TestMachineTemplate")
	require.NoError(t, unstructured.SetNestedField(capiMD.Object, "infrastructure.cluster.x-k8s.io/v1alpha1",
		"spec", "template", "spec", "infrastructureRef", "apiVersion"))

	r := fakeReconciler(t, ng, capiMD)
	wrapped := interceptor.NewClient(r.Client.(client.WithWatch), interceptor.Funcs{
		List: func(ctx context.Context, underlying client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if list.GetObjectKind().GroupVersionKind().Group == "deckhouse.io" &&
				list.GetObjectKind().GroupVersionKind().Kind == "InfraProviderList" {
				return apierrors.NewForbidden(schema.GroupResource{Group: "deckhouse.io", Resource: "infraproviders"}, "", nil)
			}

			return underlying.List(ctx, list, opts...)
		},
		Delete: func(ctx context.Context, underlying client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			if obj.GetObjectKind().GroupVersionKind().Group == "cluster.x-k8s.io" {
				return errors.New("cleanup failed")
			}

			return underlying.Delete(ctx, obj, opts...)
		},
	})
	r.Client = wrapped
	r.APIReader = wrapped

	_, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: ng.Name}})
	require.ErrorContains(t, err, "cleanup failed")
	require.NotContains(t, err.Error(), "forbidden")

	got := &deckhousev1.NodeGroup{}
	require.NoError(t, r.Client.Get(t.Context(), types.NamespacedName{Name: ng.Name}, got))
	assert.Contains(t, got.Finalizers, mdCleanupFinalizer)
}

func TestReconcileDoesNotFinalizeCloudEphemeralBeforeFirstCatalogRead(t *testing.T) {
	ng := cleanupTestNodeGroup("worker")
	r := fakeReconciler(t, ng)
	wrapped := interceptor.NewClient(r.Client.(client.WithWatch), interceptor.Funcs{
		List: func(ctx context.Context, underlying client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if list.GetObjectKind().GroupVersionKind().Group == "deckhouse.io" &&
				list.GetObjectKind().GroupVersionKind().Kind == "InfraProviderList" {
				return apierrors.NewForbidden(schema.GroupResource{Group: "deckhouse.io", Resource: "infraproviders"}, "", nil)
			}

			return underlying.List(ctx, list, opts...)
		},
	})
	r.Client = wrapped
	r.APIReader = wrapped

	_, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: ng.Name}})

	require.Error(t, err)

	got := &deckhousev1.NodeGroup{}
	require.NoError(t, r.Client.Get(t.Context(), types.NamespacedName{Name: ng.Name}, got))
	assert.NotContains(t, got.Finalizers, mdCleanupFinalizer)
}

func TestReconcileCleanupEnrichesOnlyMissingTargets(t *testing.T) {
	ng := cleanupTestNodeGroup("worker")
	ng.Finalizers = []string{mdCleanupFinalizer}
	now := metav1.Now()
	ng.DeletionTimestamp = &now

	capiMD := cleanupTestMachineDeployment(ng.Name, "infrastructure.cluster.x-k8s.io", "RecoveredMachineTemplate")
	require.NoError(t, unstructured.SetNestedField(capiMD.Object, "infrastructure.cluster.x-k8s.io/v1alpha1",
		"spec", "template", "spec", "infrastructureRef", "apiVersion"))

	template := newUnstructured("infrastructure.cluster.x-k8s.io", "v1alpha1", "RecoveredMachineTemplate")
	template.SetName("worker-template")
	template.SetNamespace(common.MachineNamespace)
	template.SetLabels(map[string]string{ngcommon.MachineDeploymentNodeGroupLabel: ng.Name})

	machineClass := newUnstructured("machine.sapcloud.io", "v1alpha1", "CatalogMachineClass")
	machineClass.SetName("worker-class")
	machineClass.SetNamespace(common.MachineNamespace)
	machineClass.SetLabels(map[string]string{ngcommon.MachineDeploymentNodeGroupLabel: ng.Name})

	legacy := cleanupTestLegacyRegistration()

	r := fakeReconciler(t, ng, capiMD, template, machineClass, legacy)
	r.APIReader = r.Client

	_, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: ng.Name}})

	require.NoError(t, err)
	assert.True(t, apierrors.IsNotFound(r.Client.Get(t.Context(), client.ObjectKeyFromObject(capiMD), capiMD)))
	assert.True(t, apierrors.IsNotFound(r.Client.Get(t.Context(), client.ObjectKeyFromObject(template), template)))
	assert.True(t, apierrors.IsNotFound(r.Client.Get(t.Context(), client.ObjectKeyFromObject(machineClass), machineClass)))
	assert.True(t, apierrors.IsNotFound(r.Client.Get(t.Context(), types.NamespacedName{Name: ng.Name}, &deckhousev1.NodeGroup{})))
}

func TestReconcileCleanupCatalogFailureWithNoRecoveredTargetsKeepsFinalizer(t *testing.T) {
	ng := cleanupTestNodeGroup("worker")
	ng.Finalizers = []string{mdCleanupFinalizer}
	now := metav1.Now()
	ng.DeletionTimestamp = &now

	r := fakeReconciler(t, ng)
	wrapped := cleanupCatalogForbiddenClient(r.Client.(client.WithWatch))
	r.Client = wrapped
	r.APIReader = wrapped

	_, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: ng.Name}})

	require.Error(t, err)

	got := &deckhousev1.NodeGroup{}
	require.NoError(t, r.Client.Get(t.Context(), types.NamespacedName{Name: ng.Name}, got))
	assert.Contains(t, got.Finalizers, mdCleanupFinalizer)
}

func TestReconcileCleanupCatalogFailureUsesRecoveredTargets(t *testing.T) {
	ng := cleanupTestNodeGroup("worker")
	ng.Finalizers = []string{mdCleanupFinalizer}
	ng.Annotations = map[string]string{
		cleanupTemplateGVKAnnotation: "infrastructure.cluster.x-k8s.io/v1alpha1/RecoveredMachineTemplate",
	}
	now := metav1.Now()
	ng.DeletionTimestamp = &now
	capiMD := cleanupTestMachineDeployment(ng.Name, "infrastructure.cluster.x-k8s.io", "RecoveredMachineTemplate")
	require.NoError(t, unstructured.SetNestedField(capiMD.Object, "infrastructure.cluster.x-k8s.io/v1alpha1",
		"spec", "template", "spec", "infrastructureRef", "apiVersion"))

	r := fakeReconciler(t, ng, capiMD)
	wrapped := cleanupCatalogForbiddenClient(r.Client.(client.WithWatch))
	r.Client = wrapped
	r.APIReader = wrapped

	_, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: ng.Name}})

	require.NoError(t, err)
	assert.True(t, apierrors.IsNotFound(r.Client.Get(t.Context(), client.ObjectKeyFromObject(capiMD), capiMD)))
	assert.True(t, apierrors.IsNotFound(r.Client.Get(t.Context(), types.NamespacedName{Name: ng.Name}, &deckhousev1.NodeGroup{})))
}

func TestReconcileCleanupPersistsCatalogTargetsBeforeDeleting(t *testing.T) {
	ng := cleanupTestNodeGroup("worker")
	ng.Finalizers = []string{mdCleanupFinalizer}
	ng.Annotations = map[string]string{
		cleanupTemplateGVKAnnotation: "infrastructure.cluster.x-k8s.io/v1alpha1/RecoveredMachineTemplate",
	}
	now := metav1.Now()
	ng.DeletionTimestamp = &now

	machineClass := newUnstructured("machine.sapcloud.io", "v1alpha1", "CatalogMachineClass")
	machineClass.SetName("worker-class")
	machineClass.SetNamespace(common.MachineNamespace)
	machineClass.SetLabels(map[string]string{ngcommon.MachineDeploymentNodeGroupLabel: ng.Name})

	r := fakeReconciler(t, ng, machineClass, cleanupTestLegacyRegistration())
	failDelete := true
	forbidCatalog := false
	wrapped := interceptor.NewClient(r.Client.(client.WithWatch), interceptor.Funcs{
		List: func(ctx context.Context, underlying client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if forbidCatalog && list.GetObjectKind().GroupVersionKind().Group == "deckhouse.io" &&
				list.GetObjectKind().GroupVersionKind().Kind == "InfraProviderList" {
				return apierrors.NewForbidden(schema.GroupResource{Group: "deckhouse.io", Resource: "infraproviders"}, "", nil)
			}

			return underlying.List(ctx, list, opts...)
		},
		Delete: func(ctx context.Context, underlying client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			if failDelete && obj.GetObjectKind().GroupVersionKind().Group == "machine.sapcloud.io" &&
				obj.GetObjectKind().GroupVersionKind().Kind != "MachineDeployment" {
				return errors.New("transient MachineClass delete failure")
			}

			return underlying.Delete(ctx, obj, opts...)
		},
	})
	r.Client = wrapped
	r.APIReader = wrapped
	request := ctrl.Request{NamespacedName: types.NamespacedName{Name: ng.Name}}

	_, err := r.Reconcile(t.Context(), request)
	require.ErrorContains(t, err, "transient MachineClass delete failure")

	got := &deckhousev1.NodeGroup{}
	require.NoError(t, r.Client.Get(t.Context(), request.NamespacedName, got))
	assert.Contains(t, got.Finalizers, mdCleanupFinalizer)
	assert.Equal(t, "CatalogMachineClass", got.Annotations[cleanupMachineClassKindAnnotation])
	require.NoError(t, r.Client.Get(t.Context(), client.ObjectKeyFromObject(machineClass), machineClass))

	failDelete = false
	forbidCatalog = true

	_, err = r.Reconcile(t.Context(), request)
	require.NoError(t, err)
	assert.True(t, apierrors.IsNotFound(r.Client.Get(t.Context(), client.ObjectKeyFromObject(machineClass), machineClass)))
	assert.True(t, apierrors.IsNotFound(r.Client.Get(t.Context(), request.NamespacedName, &deckhousev1.NodeGroup{})))
}

func TestReconcileCleanupRetainsTargetsAcrossInterruptedKindTransition(t *testing.T) {
	const (
		templateA = "infrastructure.cluster.x-k8s.io/v1alpha1/AppliedMachineTemplate"
		templateB = "infrastructure.cluster.x-k8s.io/v1beta1/PendingMachineTemplate"
	)

	ng := cleanupTestNodeGroup("worker")
	ng.Finalizers = []string{mdCleanupFinalizer}
	ng.Annotations = map[string]string{cleanupTemplateGVKAnnotation: templateA}
	capiMD := cleanupTestMachineDeployment(ng.Name, "infrastructure.cluster.x-k8s.io", "AppliedMachineTemplate")
	require.NoError(t, unstructured.SetNestedField(capiMD.Object, "infrastructure.cluster.x-k8s.io/v1alpha1",
		"spec", "template", "spec", "infrastructureRef", "apiVersion"))

	appliedTemplate := newUnstructured("infrastructure.cluster.x-k8s.io", "v1alpha1", "AppliedMachineTemplate")
	appliedTemplate.SetName("worker-applied")
	appliedTemplate.SetNamespace(common.MachineNamespace)
	appliedTemplate.SetLabels(map[string]string{ngcommon.MachineDeploymentNodeGroupLabel: ng.Name})

	pendingTemplate := newUnstructured("infrastructure.cluster.x-k8s.io", "v1beta1", "PendingMachineTemplate")
	pendingTemplate.SetName("worker-pending")
	pendingTemplate.SetNamespace(common.MachineNamespace)
	pendingTemplate.SetLabels(map[string]string{ngcommon.MachineDeploymentNodeGroupLabel: ng.Name})

	r := fakeReconciler(t, ng, capiMD, appliedTemplate, pendingTemplate)
	r.APIReader = r.Client
	require.NoError(t, r.persistCleanupMetadata(t.Context(), ng, cloudprovider.EngineCAPI, cloudprovider.Registration{
		CAPIMachineTemplateAPIVersion: "infrastructure.cluster.x-k8s.io/v1beta1",
		CAPIMachineTemplateKind:       "PendingMachineTemplate",
		FromInfraProvider:             true,
	}))

	require.NoError(t, r.Client.Delete(t.Context(), ng))
	_, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: ng.Name}})
	require.NoError(t, err)

	assert.True(t, apierrors.IsNotFound(r.Client.Get(t.Context(), client.ObjectKeyFromObject(appliedTemplate), appliedTemplate)))
	assert.True(t, apierrors.IsNotFound(r.Client.Get(t.Context(), client.ObjectKeyFromObject(pendingTemplate), pendingTemplate)))
	assert.True(t, apierrors.IsNotFound(r.Client.Get(t.Context(), types.NamespacedName{Name: ng.Name}, &deckhousev1.NodeGroup{})))
}

func TestReconcileCleanupFailsClosedWithNoRecoveredTargetAndEmptyCatalog(t *testing.T) {
	ng := cleanupTestNodeGroup("worker")
	ng.Finalizers = []string{mdCleanupFinalizer}
	now := metav1.Now()
	ng.DeletionTimestamp = &now

	machineClass := newUnstructured("machine.sapcloud.io", "v1alpha1", "LegacyMachineClass")
	machineClass.SetName("worker-class")
	machineClass.SetNamespace(common.MachineNamespace)
	machineClass.SetLabels(map[string]string{ngcommon.MachineDeploymentNodeGroupLabel: ng.Name})

	r := fakeReconciler(t, ng, machineClass)
	r.APIReader = r.Client
	request := ctrl.Request{NamespacedName: types.NamespacedName{Name: ng.Name}}

	_, err := r.Reconcile(t.Context(), request)
	require.ErrorContains(t, err, "no cleanup targets")

	got := &deckhousev1.NodeGroup{}
	require.NoError(t, r.Client.Get(t.Context(), request.NamespacedName, got))
	assert.Contains(t, got.Finalizers, mdCleanupFinalizer)
	require.NoError(t, r.Client.Get(t.Context(), client.ObjectKeyFromObject(machineClass), machineClass))
}

func cleanupCatalogForbiddenClient(underlying client.WithWatch) client.Client {
	return interceptor.NewClient(underlying, interceptor.Funcs{
		List: func(ctx context.Context, underlying client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if list.GetObjectKind().GroupVersionKind().Group == "deckhouse.io" &&
				list.GetObjectKind().GroupVersionKind().Kind == "InfraProviderList" {
				return apierrors.NewForbidden(schema.GroupResource{Group: "deckhouse.io", Resource: "infraproviders"}, "", nil)
			}

			return underlying.List(ctx, list, opts...)
		},
	})
}

func cleanupTestLegacyRegistration() *corev1.Secret {
	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
		Namespace: cloudprovider.RegistrationSecretNamespace,
		Name:      cloudprovider.RegistrationSecretBaseName,
	}, Data: map[string][]byte{
		"type":                          []byte("test"),
		"test":                          []byte("{}"),
		"capiMachineTemplateAPIVersion": []byte("infrastructure.cluster.x-k8s.io/v1alpha1"),
		"capiMachineTemplateKind":       []byte("CatalogMachineTemplate"),
		"machineClassKind":              []byte("CatalogMachineClass"),
	}}
}

func cleanupTestNodeGroup(name string) *deckhousev1.NodeGroup {
	ng := &deckhousev1.NodeGroup{}
	ng.Name = name
	ng.Spec.NodeType = deckhousev1.NodeTypeCloudEphemeral

	return ng
}

func cleanupTestMachineDeployment(ngName, apiGroup, kind string) *unstructured.Unstructured {
	reference := map[string]any{"kind": kind, "name": ngName + "-a"}
	if apiGroup != "" {
		reference["apiGroup"] = apiGroup
	}

	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "cluster.x-k8s.io/v1beta2", "kind": "MachineDeployment",
		"metadata": map[string]any{
			"name": ngName + "-a", "namespace": common.MachineNamespace,
			"labels": map[string]any{ngcommon.MachineDeploymentNodeGroupLabel: ngName},
		},
		"spec": map[string]any{"template": map[string]any{"spec": map[string]any{
			"infrastructureRef": reference,
		}}},
	}}
}

func TestParseCleanupGVKAllowsExternalNonstandardKindAndRejectsBuiltinGroups(t *testing.T) {
	t.Parallel()

	gvk, err := parseCleanupGVK("infrastructure.example.io/v1/ExampleVMTemplate")
	if err != nil {
		t.Fatalf("expected external template kind to be allowed, got error: %v", err)
	}
	if gvk.Group != "infrastructure.example.io" || gvk.Version != "v1" || gvk.Kind != "ExampleVMTemplate" {
		t.Fatalf("unexpected gvk: %+v", gvk)
	}

	for _, invalid := range []string{
		"v1/Secret",
		"apps/v1/Deployment",
		"rbac.authorization.k8s.io/v1/Role",
		"machine.sapcloud.io/v1alpha1/YandexMachineClass",
		"machine.sapcloud.io/v1alpha1/YandexMachineTemplate",
		"deckhouse.io/v1/NodeGroupTemplate",
		"cluster.x-k8s.io/v1beta2/MachineDeployment",
	} {
		if _, err := parseCleanupGVK(invalid); err == nil {
			t.Fatalf("expected %q to be rejected", invalid)
		}
	}
}
