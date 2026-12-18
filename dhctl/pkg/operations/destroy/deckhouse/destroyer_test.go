// Copyright 2026 Flant JSC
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
	"testing"
	"time"

	dhlog "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/logger"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	fakediscovery "k8s.io/client-go/discovery/fake"
	fakecorev1 "k8s.io/client-go/kubernetes/typed/core/v1/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/deckhouse/deckhouse/dhctl/pkg/apis"
	"github.com/deckhouse/deckhouse/dhctl/pkg/apis/capi"
	"github.com/deckhouse/deckhouse/dhctl/pkg/apis/deckhouse/v1alpha1"
	sapcloud "github.com/deckhouse/deckhouse/dhctl/pkg/apis/sapcloudio/v1alpha1"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/client"
	"github.com/deckhouse/deckhouse/dhctl/pkg/operations/phases"
	"github.com/deckhouse/deckhouse/dhctl/pkg/util/cache"
)

func TestDeleteEntitiesDeletesALBResourcesBeforeServices(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()

	kinds := make(map[schema.GroupVersionResource]string)

	for _, apiGVRs := range []apis.ListKindToGVR{
		v1alpha1.D8StoragesListsGVRs(),
		v1alpha1.D8ALBListsGVRs(),
		capi.ListsGVRs(),
		sapcloud.ListsGVRs(),
	} {
		for listKind, gvr := range apiGVRs {
			kinds[gvr] = listKind
		}
	}

	kubeCl := client.NewFakeKubernetesClientWithListGVR(kinds)

	discovery, ok := kubeCl.Discovery().(*fakediscovery.FakeDiscovery)
	require.True(t, ok)

	discovery.Resources = append(discovery.Resources, sapcloud.APIResourcesList(), capi.APIResourcesList())

	albInstance := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "network.deckhouse.io/v1alpha1",
			"kind":       "ClusterALBInstance",
			"metadata": map[string]any{
				"name": "main",
			},
		},
	}
	_, err := kubeCl.Dynamic().Resource(v1alpha1.ClusterALBInstanceGVR).Create(ctx, albInstance, metav1.CreateOptions{})
	require.NoError(t, err)

	lbSvc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "main-loadbalancer",
			Namespace: "d8-alb",
		},
		Spec: corev1.ServiceSpec{
			Type: corev1.ServiceTypeLoadBalancer,
		},
	}
	_, err = kubeCl.CoreV1().Services(lbSvc.Namespace).Create(ctx, lbSvc, metav1.CreateOptions{})
	require.NoError(t, err)

	keepServiceAliveWhileALBExists(t, kubeCl, lbSvc.Namespace, lbSvc.Name, albInstance.GetName())

	stateCache := cache.NewTestCache()
	pec := phases.NewDefaultPhasedExecutionContext(phases.OperationDestroy, nil, nil)
	d := NewDestroyer(DestroyerParams{
		State:                NewState(stateCache),
		Logger:               dhlog.Discard(),
		KubeProvider:         kubernetes.NewSimpleKubeClientGetter(kubeCl),
		PhasedActionProvider: phases.NewDefaultPhaseActionProviderWithStateCache(pec, stateCache),
	})

	err = d.CheckAndDeleteResources(ctx)
	require.NoError(t, err)

	_, err = kubeCl.Dynamic().Resource(v1alpha1.ClusterALBInstanceGVR).Get(ctx, albInstance.GetName(), metav1.GetOptions{})
	require.True(t, apierrors.IsNotFound(err), "ClusterALBInstance must be deleted")

	_, err = kubeCl.CoreV1().Services(lbSvc.Namespace).Get(ctx, lbSvc.Name, metav1.GetOptions{})
	require.True(t, apierrors.IsNotFound(err), "ALB LoadBalancer Service must be deleted")
}

func keepServiceAliveWhileALBExists(t *testing.T, kubeCl *client.KubernetesClient, svcNamespace, svcName, albName string) {
	t.Helper()

	fakeCoreV1, ok := kubeCl.CoreV1().(*fakecorev1.FakeCoreV1)
	require.True(t, ok)

	fakeCoreV1.PrependReactor("delete", "services", func(action k8stesting.Action) (bool, runtime.Object, error) {
		deleteAction, ok := action.(k8stesting.DeleteAction)
		if !ok || deleteAction.GetNamespace() != svcNamespace || deleteAction.GetName() != svcName {
			return false, nil, nil
		}

		_, getErr := kubeCl.Dynamic().Resource(v1alpha1.ClusterALBInstanceGVR).Get(t.Context(), albName, metav1.GetOptions{})
		if getErr == nil {
			return true, nil, nil
		}

		return false, nil, nil
	})
}
