// Copyright 2021 Flant JSC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package deckhouse

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	fakediscovery "k8s.io/client-go/discovery/fake"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/deckhouse/deckhouse/dhctl/pkg/apis/capi"
	"github.com/deckhouse/deckhouse/dhctl/pkg/apis/deckhouse/v1alpha1"
	sapcloud "github.com/deckhouse/deckhouse/dhctl/pkg/apis/sapcloudio/v1alpha1"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/client"
)

func TestDeleteMachinesIfResourcesExist(t *testing.T) {

	t.Run("Without sap API registration", func(t *testing.T) {
		fakeClient := client.NewFakeKubernetesClient()

		err := checkMCMMachinesAPI(fakeClient)
		require.EqualError(t, err, "the server could not find the requested resource, GroupVersion \"machine.sapcloud.io/v1alpha1\" not found")
	})

	t.Run("With sap API registration", func(t *testing.T) {
		fakeClient := client.NewFakeKubernetesClient()

		discovery := fakeClient.Discovery().(*fakediscovery.FakeDiscovery)
		discovery.Resources = append(discovery.Resources, &metav1.APIResourceList{
			GroupVersion: sapcloud.GV.String(),
			APIResources: []metav1.APIResource{},
		})

		err := checkMCMMachinesAPI(fakeClient)
		require.EqualError(t, err, "0 of 2 resources found in the cluster")
	})

	t.Run("With only machines registration", func(t *testing.T) {
		fakeClient := client.NewFakeKubernetesClient()

		discovery := fakeClient.Discovery().(*fakediscovery.FakeDiscovery)
		discovery.Resources = append(discovery.Resources, &metav1.APIResourceList{
			GroupVersion: sapcloud.GV.String(),
			APIResources: []metav1.APIResource{
				sapcloud.MachineAPIResource,
			},
		})

		err := checkMCMMachinesAPI(fakeClient)
		require.EqualError(t, err, "1 of 2 resources found in the cluster")
	})

	t.Run("With machines and machinedeployments registration", func(t *testing.T) {
		fakeClient := client.NewFakeKubernetesClient()

		discovery := fakeClient.Discovery().(*fakediscovery.FakeDiscovery)
		discovery.Resources = append(discovery.Resources, sapcloud.APIResourcesList())

		err := checkMCMMachinesAPI(fakeClient)
		require.NoError(t, err)
	})
}

func TestDeletePods(t *testing.T) {
	ctx := t.Context()

	t.Run("Without pods", func(t *testing.T) {
		fakeClient := client.NewFakeKubernetesClient()

		err := DeletePods(ctx, fakeClient)
		require.NoError(t, err)
	})

	t.Run("With different pods", func(t *testing.T) {
		fakeClient := client.NewFakeKubernetesClient()

		pod := &v1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "withPv",
				Namespace: "default",
			},
			Spec: v1.PodSpec{
				Volumes: []v1.Volume{{
					Name: "test",
					VolumeSource: v1.VolumeSource{
						PersistentVolumeClaim: &v1.PersistentVolumeClaimVolumeSource{
							ClaimName: "test",
						},
					},
				}},
			},
		}
		_, err := fakeClient.CoreV1().Pods("default").Create(t.Context(), pod, metav1.CreateOptions{})
		require.NoError(t, err)

		pod2 := &v1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "withDifferentPv",
				Namespace: "default",
			},
			Spec: v1.PodSpec{
				Volumes: []v1.Volume{{
					Name: "test",
					VolumeSource: v1.VolumeSource{
						EmptyDir: &v1.EmptyDirVolumeSource{},
					},
				}},
			},
		}
		_, err = fakeClient.CoreV1().Pods("default").Create(t.Context(), pod2, metav1.CreateOptions{})
		require.NoError(t, err)

		pod3 := &v1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "withTwoPv",
				Namespace: "default",
			},
			Spec: v1.PodSpec{
				Volumes: []v1.Volume{
					{
						Name: "test",
						VolumeSource: v1.VolumeSource{
							PersistentVolumeClaim: &v1.PersistentVolumeClaimVolumeSource{
								ClaimName: "test",
							},
						},
					},
					{
						Name: "test2",
						VolumeSource: v1.VolumeSource{
							EmptyDir: &v1.EmptyDirVolumeSource{},
						},
					},
				},
			},
		}
		_, err = fakeClient.CoreV1().Pods("default").Create(t.Context(), pod3, metav1.CreateOptions{})
		require.NoError(t, err)

		pod4 := &v1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "withoutPv",
				Namespace: "test-ns",
			},
			Spec: v1.PodSpec{},
		}
		_, err = fakeClient.CoreV1().Pods("test-ns").Create(t.Context(), pod4, metav1.CreateOptions{})
		require.NoError(t, err)

		err = DeletePods(ctx, fakeClient)
		require.NoError(t, err)

		pods, err := fakeClient.CoreV1().Pods(metav1.NamespaceAll).List(t.Context(), metav1.ListOptions{})
		require.NoError(t, err)

		require.Len(t, pods.Items, 2)
		require.Equal(t, "withDifferentPv", pods.Items[0].Name)
		require.Equal(t, "withoutPv", pods.Items[1].Name)
	})
}

func TestPatchCAPIMachinesForForceDelete(t *testing.T) {
	ctx := t.Context()
	fakeClient := client.NewFakeKubernetesClientWithListGVR(map[schema.GroupVersionResource]string{
		capi.V1beta2.MachineGVR: "MachineList",
	})

	discovery := fakeClient.Discovery().(*fakediscovery.FakeDiscovery)
	discovery.Resources = append(discovery.Resources, capi.APIResourcesList())

	worker := newCAPIMachine("worker-machine", "worker", int64(600))
	master := newCAPIMachine("master-machine", "master", int64(600))

	annotations := map[string]string{
		capi.NodeManagerPreDrainHookAnnotation:           "node-controller",
		"machine.cluster.x-k8s.io/exclude-node-draining": "",
	}
	worker.SetAnnotations(annotations)
	master.SetAnnotations(annotations)

	_, err := fakeClient.Dynamic().Resource(capi.V1beta2.MachineGVR).Namespace(worker.GetNamespace()).Create(ctx, worker, metav1.CreateOptions{})
	require.NoError(t, err)
	_, err = fakeClient.Dynamic().Resource(capi.V1beta2.MachineGVR).Namespace(master.GetNamespace()).Create(ctx, master, metav1.CreateOptions{})
	require.NoError(t, err)

	resources, err := fakeClient.Dynamic().Resource(capi.V1beta2.MachineGVR).Namespace(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
	require.NoError(t, err)

	machines := nonMasterCAPIMachines(ctx, resources.Items)
	require.Len(t, machines, 1)

	err = patchCAPIMachinesForForceDelete(ctx, fakeClient, capi.V1beta2, machines)
	require.NoError(t, err)

	worker, err = fakeClient.Dynamic().Resource(capi.V1beta2.MachineGVR).Namespace(worker.GetNamespace()).Get(ctx, worker.GetName(), metav1.GetOptions{})
	require.NoError(t, err)
	got, found, err := unstructured.NestedInt64(worker.Object, "spec", "deletion", "nodeDrainTimeoutSeconds")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, int64(10), got)
	require.Equal(t, map[string]string{"machine.cluster.x-k8s.io/exclude-node-draining": ""}, worker.GetAnnotations())

	master, err = fakeClient.Dynamic().Resource(capi.V1beta2.MachineGVR).Namespace(master.GetNamespace()).Get(ctx, master.GetName(), metav1.GetOptions{})
	require.NoError(t, err)
	got, found, err = unstructured.NestedInt64(master.Object, "spec", "deletion", "nodeDrainTimeoutSeconds")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, int64(600), got)
	require.Equal(t, annotations, master.GetAnnotations())
}

func newCAPIMachine(name, nodeGroup string, drainTimeout int64) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": capi.V1beta2.GV.String(),
		"kind":       "Machine",
		"metadata": map[string]interface{}{
			"name":      name,
			"namespace": "d8-cloud-instance-manager",
			"labels": map[string]interface{}{
				"node-group": nodeGroup,
			},
		},
		"spec": map[string]interface{}{
			"deletion": map[string]interface{}{
				"nodeDrainTimeoutSeconds": drainTimeout,
			},
		},
	}}
}

func TestDeleteClustersKeepsStaticCluster(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	fakeClient := client.NewFakeKubernetesClientWithListGVR(map[schema.GroupVersionResource]string{
		capi.V1beta2.ClusterGVR: "ClusterList",
	})

	discovery := fakeClient.Discovery().(*fakediscovery.FakeDiscovery)
	discovery.Resources = append(discovery.Resources, capi.APIResourcesList())

	clusters := fakeClient.Dynamic().Resource(capi.V1beta2.ClusterGVR).Namespace(deckhouseClusterNamespace)
	for _, cluster := range []*unstructured.Unstructured{
		newCAPICluster("static", "StaticCluster"),
		newCAPICluster("dvp", "DeckhouseCluster"),
	} {
		_, err := clusters.Create(ctx, cluster, metav1.CreateOptions{})
		require.NoError(t, err)
	}

	require.NoError(t, DeleteClusters(ctx, fakeClient))

	left, err := clusters.List(ctx, metav1.ListOptions{})
	require.NoError(t, err)
	require.Len(t, left.Items, 1)
	require.Equal(t, "static", left.Items[0].GetName())

	require.NoError(t, WaitForClustersDeletion(ctx, fakeClient))
}

func newCAPICluster(name, infrastructureKind string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": capi.V1beta2.GV.String(),
		"kind":       "Cluster",
		"metadata": map[string]interface{}{
			"name":      name,
			"namespace": deckhouseClusterNamespace,
		},
		"spec": map[string]interface{}{
			"infrastructureRef": map[string]interface{}{
				"apiGroup": "infrastructure.cluster.x-k8s.io",
				"kind":     infrastructureKind,
				"name":     name,
			},
		},
	}}
}

func TestDeleteAllD8ALBResources(t *testing.T) {
	newALBClient := func(t *testing.T) *client.KubernetesClient {
		t.Helper()

		kinds := make(map[schema.GroupVersionResource]string)
		for listKind, gvr := range v1alpha1.D8ALBListsGVRs() {
			kinds[gvr] = listKind
		}

		return client.NewFakeKubernetesClientWithListGVR(kinds)
	}

	newALBObject := func(kind, namespace, name string) *unstructured.Unstructured {
		metadata := map[string]any{
			"name": name,
		}
		if namespace != "" {
			metadata["namespace"] = namespace
		}

		return &unstructured.Unstructured{
			Object: map[string]any{
				"apiVersion": "network.deckhouse.io/v1alpha1",
				"kind":       kind,
				"metadata":   metadata,
			},
		}
	}

	t.Run("Deletes all ALB CR kinds", func(t *testing.T) {
		ctx := t.Context()
		fakeClient := newALBClient(t)

		fixtures := []struct {
			gvr schema.GroupVersionResource
			obj *unstructured.Unstructured
		}{
			{v1alpha1.ClusterALBInstanceGVR, newALBObject("ClusterALBInstance", "", "main")},
			{v1alpha1.ALBInstanceGVR, newALBObject("ALBInstance", "app-ns", "team-gw")},
			{v1alpha1.ClusterRadiusGatewayInstanceGVR, newALBObject("ClusterRadiusGatewayInstance", "", "radius")},
			{v1alpha1.ClusterDiameterGatewayInstanceGVR, newALBObject("ClusterDiameterGatewayInstance", "", "diameter")},
		}

		for _, f := range fixtures {
			_, err := fakeClient.Dynamic().Resource(f.gvr).Namespace(f.obj.GetNamespace()).Create(ctx, f.obj, metav1.CreateOptions{})
			require.NoError(t, err)
		}

		require.NoError(t, DeleteAllD8ALBResources(ctx, fakeClient))

		for _, f := range fixtures {
			left, err := fakeClient.Dynamic().Resource(f.gvr).Namespace(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
			require.NoError(t, err)
			require.Empty(t, left.Items, "expected %s to be deleted", f.gvr.Resource)
		}
	})

	t.Run("Skips missing CRDs and deletes existing ones", func(t *testing.T) {
		ctx := t.Context()
		fakeClient := newALBClient(t)

		clusterALB := newALBObject("ClusterALBInstance", "", "main")
		_, err := fakeClient.Dynamic().Resource(v1alpha1.ClusterALBInstanceGVR).Create(ctx, clusterALB, metav1.CreateOptions{})
		require.NoError(t, err)

		dyn, ok := fakeClient.Dynamic().(*dynamicfake.FakeDynamicClient)
		require.True(t, ok)
		dyn.PrependReactor("list", "clusterradiusgatewayinstances", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, apierrors.NewNotFound(v1alpha1.ClusterRadiusGatewayInstanceGVR.GroupResource(), "")
		})
		dyn.PrependReactor("list", "clusterdiametergatewayinstances", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, &meta.NoKindMatchError{
				GroupKind:        schema.GroupKind{Group: "network.deckhouse.io", Kind: "ClusterDiameterGatewayInstance"},
				SearchedVersions: []string{"v1alpha1"},
			}
		})

		require.NoError(t, DeleteAllD8ALBResources(ctx, fakeClient))

		left, err := fakeClient.Dynamic().Resource(v1alpha1.ClusterALBInstanceGVR).List(ctx, metav1.ListOptions{})
		require.NoError(t, err)
		require.Empty(t, left.Items)
	})

	t.Run("Ignores NotFound during delete race", func(t *testing.T) {
		ctx := t.Context()
		fakeClient := newALBClient(t)

		clusterALB := newALBObject("ClusterALBInstance", "", "main")
		_, err := fakeClient.Dynamic().Resource(v1alpha1.ClusterALBInstanceGVR).Create(ctx, clusterALB, metav1.CreateOptions{})
		require.NoError(t, err)

		dyn, ok := fakeClient.Dynamic().(*dynamicfake.FakeDynamicClient)
		require.True(t, ok)
		dyn.PrependReactor("delete", "clusteralbinstances", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, apierrors.NewNotFound(v1alpha1.ClusterALBInstanceGVR.GroupResource(), "main")
		})

		require.NoError(t, deleteD8ALBResourcesByGVR(ctx, fakeClient, v1alpha1.ClusterALBInstanceGVR))
	})

	t.Run("Returns non-NotFound errors", func(t *testing.T) {
		ctx := t.Context()
		fakeClient := newALBClient(t)

		dyn, ok := fakeClient.Dynamic().(*dynamicfake.FakeDynamicClient)
		require.True(t, ok)
		dyn.PrependReactor("list", "clusteralbinstances", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, apierrors.NewForbidden(v1alpha1.ClusterALBInstanceGVR.GroupResource(), "", nil)
		})

		err := deleteD8ALBResourcesByGVR(ctx, fakeClient, v1alpha1.ClusterALBInstanceGVR)
		require.Error(t, err)
		require.True(t, apierrors.IsForbidden(err))
	})
}

func TestDeleteAllD8StorageResourcesUsesStorageVersion(t *testing.T) {
	const (
		stored  = "v1alpha2"
		group   = "storage.deckhouse.io"
		objName = "class"
	)

	version := func(name string, served, storage bool) any {
		return map[string]any{"name": name, "served": served, "storage": storage}
	}

	tests := []struct {
		name          string
		versions      []any
		objectVersion string
	}{
		{"only v1alpha2 is left", []any{version(stored, true, true)}, stored},
		{"stored in v1alpha2", []any{version("v1alpha1", true, false), version(stored, true, true)}, stored},
		{"stored in v1alpha1", []any{version("v1alpha1", true, true), version(stored, true, false)}, "v1alpha1"},
		{"no CRD", nil, "v1alpha1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			gvr := v1alpha1.HitachiStorageClassGVR
			gvr.Version = tt.objectVersion

			lists := map[schema.GroupVersionResource]string{gvr: "HitachiStorageClassList"}
			for kind, listGVR := range v1alpha1.D8StoragesListsGVRs() {
				lists[listGVR] = kind
			}

			kubeCl := client.NewFakeKubernetesClientWithListGVR(lists)

			if tt.versions != nil {
				_, err := kubeCl.Dynamic().Resource(crdGVR).Create(ctx, &unstructured.Unstructured{Object: map[string]any{
					"apiVersion": "apiextensions.k8s.io/v1",
					"kind":       "CustomResourceDefinition",
					"metadata":   map[string]any{"name": gvr.Resource + "." + group},
					"spec":       map[string]any{"versions": tt.versions},
				}}, metav1.CreateOptions{})
				require.NoError(t, err)
			}

			_, err := kubeCl.Dynamic().Resource(gvr).Create(ctx, &unstructured.Unstructured{Object: map[string]any{
				"apiVersion": group + "/" + tt.objectVersion,
				"kind":       "HitachiStorageClass",
				"metadata":   map[string]any{"name": objName},
			}}, metav1.CreateOptions{})
			require.NoError(t, err)

			require.NoError(t, DeleteAllD8StorageResources(ctx, kubeCl))

			_, err = kubeCl.Dynamic().Resource(gvr).Get(ctx, objName, metav1.GetOptions{})
			require.True(t, apierrors.IsNotFound(err), "the class is still there: %v", err)
		})
	}
}

func TestDeleteAllD8StorageResourcesWithoutConversionWebhook(t *testing.T) {
	ctx := t.Context()
	old := v1alpha1.CephStorageClassGVR
	current := old.GroupResource().WithVersion("v1alpha2")

	lists := map[schema.GroupVersionResource]string{current: "CephStorageClassList"}
	for kind, listGVR := range v1alpha1.D8StoragesListsGVRs() {
		lists[listGVR] = kind
	}

	kubeCl := client.NewFakeKubernetesClientWithListGVR(lists)

	// The CRD already stores v1alpha2, but the object was written in v1alpha1.
	_, err := kubeCl.Dynamic().Resource(crdGVR).Create(ctx, &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apiextensions.k8s.io/v1",
		"kind":       "CustomResourceDefinition",
		"metadata":   map[string]any{"name": old.GroupResource().String()},
		"spec": map[string]any{"versions": []any{
			map[string]any{"name": "v1alpha1", "served": true, "storage": false},
			map[string]any{"name": "v1alpha2", "served": true, "storage": true},
		}},
	}}, metav1.CreateOptions{})
	require.NoError(t, err)
	_, err = kubeCl.Dynamic().Resource(old).Create(ctx, &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "storage.deckhouse.io/v1alpha1",
		"kind":       "CephStorageClass",
		"metadata":   map[string]any{"name": "class"},
	}}, metav1.CreateOptions{})
	require.NoError(t, err)

	unreadable := 0

	kubeCl.Dynamic().(*dynamicfake.FakeDynamicClient).PrependReactor("list", old.Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
		if action.GetResource().Version != current.Version {
			return false, nil, nil
		}

		unreadable++

		return true, nil, apierrors.NewInternalError(errors.New("conversion webhook failed"))
	})

	require.NoError(t, DeleteAllD8StorageResources(ctx, kubeCl))
	require.Equal(t, 1, unreadable)

	_, err = kubeCl.Dynamic().Resource(old).Get(ctx, "class", metav1.GetOptions{})
	require.True(t, apierrors.IsNotFound(err), "the class is still there: %v", err)
}

func TestListInReadableVersionReportsStorageVersionError(t *testing.T) {
	gvr := v1alpha1.CephStorageClassGVR
	kubeCl := client.NewFakeKubernetesClientWithListGVR(map[schema.GroupVersionResource]string{
		gvr: "CephStorageClassList",
		gvr.GroupResource().WithVersion("v1alpha2"): "CephStorageClassList",
	})

	var tried []string

	kubeCl.Dynamic().(*dynamicfake.FakeDynamicClient).PrependReactor("list", gvr.Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
		version := action.GetResource().Version
		tried = append(tried, version)

		return true, nil, apierrors.NewInternalError(errors.New("conversion to " + version))
	})
	_, err := kubeCl.Dynamic().Resource(crdGVR).Create(t.Context(), &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apiextensions.k8s.io/v1",
		"kind":       "CustomResourceDefinition",
		"metadata":   map[string]any{"name": gvr.GroupResource().String()},
		"spec": map[string]any{"versions": []any{
			map[string]any{"name": "v1alpha1", "served": true, "storage": false},
			map[string]any{"name": "v1alpha2", "served": true, "storage": true},
		}},
	}}, metav1.CreateOptions{})
	require.NoError(t, err)

	_, version, err := listInReadableVersion(t.Context(), kubeCl, gvr)
	require.ErrorContains(t, err, "conversion to v1alpha2")
	require.Equal(t, "v1alpha2", version.Version)
	require.Equal(t, []string{"v1alpha2", "v1alpha1"}, tried)
}
