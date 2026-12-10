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

package nodeconfig

import (
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	internalv1alpha1 "github.com/deckhouse/node-controller/api/internal.deckhouse.io/v1alpha1"
)

func TestOrphanWait(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	deleted := metav1.NewTime(now.Add(-time.Minute))

	tests := []struct {
		name        string
		nc          *internalv1alpha1.NodeConfig
		expWait     time.Duration
		expEligible bool
	}{
		{
			name: "owned by Node is left to Kubernetes GC",
			nc: &internalv1alpha1.NodeConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:              "owned",
					CreationTimestamp: metav1.NewTime(now.Add(-2 * time.Hour)),
					OwnerReferences: []metav1.OwnerReference{{
						APIVersion: "v1",
						Kind:       "Node",
						Name:       "owned",
						UID:        "node-uid",
					}},
				},
			},
			expWait:     0,
			expEligible: false,
		},
		{
			name: "already terminating is skipped",
			nc: &internalv1alpha1.NodeConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:              "terminating",
					CreationTimestamp: metav1.NewTime(now.Add(-2 * time.Hour)),
					DeletionTimestamp: &deleted,
				},
			},
			expWait:     0,
			expEligible: false,
		},
		{
			name: "uninitialized timestamps are not deleted",
			nc: &internalv1alpha1.NodeConfig{
				ObjectMeta: metav1.ObjectMeta{Name: "zero"},
			},
			expWait:     0,
			expEligible: false,
		},
		{
			name: "freshly created waits remaining grace period",
			nc: &internalv1alpha1.NodeConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:              "fresh",
					CreationTimestamp: metav1.NewTime(now.Add(-5 * time.Minute)),
				},
			},
			expWait:     orphanNodeConfigGrace - 5*time.Minute,
			expEligible: true,
		},
		{
			name: "old object with active agent waits from lastReconcileTime",
			nc: &internalv1alpha1.NodeConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:              "alive-agent",
					CreationTimestamp: metav1.NewTime(now.Add(-2 * time.Hour)),
				},
				Status: internalv1alpha1.NodeConfigStatus{
					LastReconcileTime: metav1.NewTime(now.Add(-3 * time.Minute)),
				},
			},
			expWait:     orphanNodeConfigGrace - 3*time.Minute,
			expEligible: true,
		},
		{
			name: "silent agent right at grace boundary is collected",
			nc: &internalv1alpha1.NodeConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:              "boundary",
					CreationTimestamp: metav1.NewTime(now.Add(-2 * time.Hour)),
				},
				Status: internalv1alpha1.NodeConfigStatus{
					LastReconcileTime: metav1.NewTime(now.Add(-orphanNodeConfigGrace)),
				},
			},
			expWait:     0,
			expEligible: true,
		},
		{
			name: "stale object with no status is collected",
			nc: &internalv1alpha1.NodeConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:              "never-reported",
					CreationTimestamp: metav1.NewTime(now.Add(-56 * time.Hour)),
				},
			},
			expWait:     0,
			expEligible: true,
		},
		{
			name: "unsynced node clock older than creationTimestamp does not bypass grace",
			nc: &internalv1alpha1.NodeConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:              "skewed-node-clock",
					CreationTimestamp: metav1.NewTime(now.Add(-5 * time.Minute)),
				},
				Status: internalv1alpha1.NodeConfigStatus{
					LastReconcileTime: metav1.NewTime(now.Add(-3 * time.Hour)),
				},
			},
			expWait:     orphanNodeConfigGrace - 5*time.Minute,
			expEligible: true,
		},
		{
			name: "future creationTimestamp clock skew waits safely",
			nc: &internalv1alpha1.NodeConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name:              "future-skew",
					CreationTimestamp: metav1.NewTime(now.Add(5 * time.Second)),
				},
			},
			expWait:     orphanNodeConfigGrace + 5*time.Second,
			expEligible: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			wait, eligible := orphanWait(tc.nc, now)
			require.Equal(t, tc.expEligible, eligible)
			require.Equal(t, tc.expWait, wait)
		})
	}
}

func TestSoonestRequeue(t *testing.T) {
	tests := []struct {
		name      string
		current   time.Duration
		candidate time.Duration
		exp       time.Duration
	}{
		{name: "both zero", current: 0, candidate: 0, exp: 0},
		{name: "initial candidate", current: 0, candidate: 5 * time.Minute, exp: 5 * time.Minute},
		{name: "zero candidate keeps current", current: 5 * time.Minute, candidate: 0, exp: 5 * time.Minute},
		{name: "negative candidate keeps current", current: 5 * time.Minute, candidate: -time.Second, exp: 5 * time.Minute},
		{name: "earlier candidate wins", current: 10 * time.Minute, candidate: 5 * time.Minute, exp: 5 * time.Minute},
		{name: "later candidate ignored", current: 5 * time.Minute, candidate: 10 * time.Minute, exp: 5 * time.Minute},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.exp, soonestRequeue(tc.current, tc.candidate))
		})
	}
}

func TestSweepOrphanNodeConfigs(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	orphan := func(name string, createdAgo, reportedAgo time.Duration) *internalv1alpha1.NodeConfig {
		nc := &internalv1alpha1.NodeConfig{
			ObjectMeta: metav1.ObjectMeta{
				Name:              name,
				UID:               types.UID(name + "-uid"),
				CreationTimestamp: metav1.NewTime(now.Add(-createdAgo)),
			},
			Spec: internalv1alpha1.NodeSpec{
				SystemType: internalv1alpha1.SystemTypeDeckhouseEngine,
				NodeName:   name,
				OSImage:    internalv1alpha1.OSImage{Digest: testOSImageDigest},
			},
		}
		if reportedAgo > 0 {
			nc.Status.LastReconcileTime = metav1.NewTime(now.Add(-reportedAgo))
		}

		return nc
	}

	stale := orphan("worker-stale", 56*time.Hour, 56*time.Hour)
	fresh := orphan("worker-fresh", 8*time.Minute, 0)
	active := orphan("worker-active", 2*time.Hour, 15*time.Minute)
	owned := orphan("worker-owned", 2*time.Hour, 0)
	owned.OwnerReferences = []metav1.OwnerReference{{
		APIVersion: "v1",
		Kind:       "Node",
		Name:       "worker-owned",
		UID:        "owned-node-uid",
	}}
	withNode := orphan("worker-live", 2*time.Hour, 0)
	liveNode := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker-live"}}

	cl := fake.NewClientBuilder().
		WithScheme(nsprStatusScheme(t)).
		WithObjects(stale, fresh, active, owned, withNode, liveNode).
		Build()

	r := &Reconciler{
		sources: sourceReaderOver(cl),
		now:     func() time.Time { return now },
	}
	r.Client = cl

	requeue, err := r.sweepOrphanNodeConfigs(t.Context(), []corev1.Node{*liveNode}, logr.Discard())
	require.NoError(t, err)
	require.Equal(t, orphanNodeConfigGrace-15*time.Minute, requeue)

	err = cl.Get(t.Context(), types.NamespacedName{Name: stale.Name}, &internalv1alpha1.NodeConfig{})
	require.True(t, apierrors.IsNotFound(err), "stale ownerless orphan must be deleted, got %v", err)

	for _, kept := range []string{fresh.Name, active.Name, owned.Name, withNode.Name} {
		require.NoError(t, cl.Get(t.Context(), types.NamespacedName{Name: kept}, &internalv1alpha1.NodeConfig{}),
			"NodeConfig %s must be kept", kept)
	}
}

func TestCollectOrphanedNodeConfigKeepsObjectWhenNodeExistsLive(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	stale := &internalv1alpha1.NodeConfig{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "worker-lagging-cache",
			UID:               "lagging-uid",
			CreationTimestamp: metav1.NewTime(now.Add(-2 * time.Hour)),
		},
		Spec: internalv1alpha1.NodeSpec{
			SystemType: internalv1alpha1.SystemTypeDeckhouseEngine,
			NodeName:   "worker-lagging-cache",
			OSImage:    internalv1alpha1.OSImage{Digest: testOSImageDigest},
		},
	}
	liveNode := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: stale.Name}}

	cached := fake.NewClientBuilder().WithScheme(nsprStatusScheme(t)).WithObjects(stale).Build()
	live := fake.NewClientBuilder().WithScheme(nsprStatusScheme(t)).WithObjects(stale, liveNode).Build()

	r := &Reconciler{
		sources: sourceReaderOver(live),
		now:     func() time.Time { return now },
	}
	r.Client = cached

	res, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: stale.Name}})
	require.NoError(t, err)
	require.Zero(t, res.RequeueAfter)
	require.NoError(t, cached.Get(t.Context(), types.NamespacedName{Name: stale.Name}, &internalv1alpha1.NodeConfig{}))
}

func TestReconcileNodeCollectsOwnerlessOrphanOnNodeNotFound(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	t.Run("deletes stale orphan immediately", func(t *testing.T) {
		stale := &internalv1alpha1.NodeConfig{
			ObjectMeta: metav1.ObjectMeta{
				Name:              "worker-gone",
				UID:               "gone-uid",
				CreationTimestamp: metav1.NewTime(now.Add(-orphanNodeConfigGrace - time.Minute)),
			},
			Spec: internalv1alpha1.NodeSpec{
				SystemType: internalv1alpha1.SystemTypeDeckhouseEngine,
				NodeName:   "worker-gone",
				OSImage:    internalv1alpha1.OSImage{Digest: testOSImageDigest},
			},
		}
		cl := fake.NewClientBuilder().WithScheme(nsprStatusScheme(t)).WithObjects(stale).Build()
		r := &Reconciler{
			sources: sourceReaderOver(cl),
			now:     func() time.Time { return now },
		}
		r.Client = cl

		res, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: stale.Name}})
		require.NoError(t, err)
		require.Zero(t, res.RequeueAfter)

		err = cl.Get(t.Context(), types.NamespacedName{Name: stale.Name}, &internalv1alpha1.NodeConfig{})
		require.True(t, apierrors.IsNotFound(err), "stale orphan must be deleted, got %v", err)
	})

	t.Run("requeues fresh orphan for remaining grace", func(t *testing.T) {
		fresh := &internalv1alpha1.NodeConfig{
			ObjectMeta: metav1.ObjectMeta{
				Name:              "worker-just-deleted",
				UID:               "fresh-uid",
				CreationTimestamp: metav1.NewTime(now.Add(-4 * time.Minute)),
			},
			Spec: internalv1alpha1.NodeSpec{
				SystemType: internalv1alpha1.SystemTypeDeckhouseEngine,
				NodeName:   "worker-just-deleted",
				OSImage:    internalv1alpha1.OSImage{Digest: testOSImageDigest},
			},
		}
		cl := fake.NewClientBuilder().WithScheme(nsprStatusScheme(t)).WithObjects(fresh).Build()
		r := &Reconciler{
			sources: sourceReaderOver(cl),
			now:     func() time.Time { return now },
		}
		r.Client = cl

		res, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: fresh.Name}})
		require.NoError(t, err)
		require.Equal(t, orphanNodeConfigGrace-4*time.Minute, res.RequeueAfter)
		require.NoError(t, cl.Get(t.Context(), types.NamespacedName{Name: fresh.Name}, &internalv1alpha1.NodeConfig{}))
	})
}

func TestReconcileAllNodesSweepsOrphansAndReturnsSoonestRequeue(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	stale := &internalv1alpha1.NodeConfig{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "worker-stale",
			UID:               "stale-uid",
			CreationTimestamp: metav1.NewTime(now.Add(-56 * time.Hour)),
		},
		Spec: internalv1alpha1.NodeSpec{
			SystemType: internalv1alpha1.SystemTypeDeckhouseEngine,
			NodeName:   "worker-stale",
			OSImage:    internalv1alpha1.OSImage{Digest: testOSImageDigest},
		},
	}
	fresh := &internalv1alpha1.NodeConfig{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "worker-fresh",
			UID:               "fresh-uid",
			CreationTimestamp: metav1.NewTime(now.Add(-7 * time.Minute)),
		},
		Spec: internalv1alpha1.NodeSpec{
			SystemType: internalv1alpha1.SystemTypeDeckhouseEngine,
			NodeName:   "worker-fresh",
			OSImage:    internalv1alpha1.OSImage{Digest: testOSImageDigest},
		},
	}
	agentModeSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: d8SystemNS, Name: registryBashibleConfigSecret},
		Data:       map[string][]byte{registryBashibleConfigKey: []byte("agent: {}\n")},
	}

	cl := fake.NewClientBuilder().
		WithScheme(nsprStatusScheme(t)).
		WithObjects(stale, fresh, agentModeSecret).
		Build()

	r := &Reconciler{
		sources: sourceReaderOver(cl),
		now:     func() time.Time { return now },
	}
	r.Client = cl

	res, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: allRequestName}})
	require.NoError(t, err)
	require.Equal(t, orphanNodeConfigGrace-7*time.Minute, res.RequeueAfter)

	err = cl.Get(t.Context(), types.NamespacedName{Name: stale.Name}, &internalv1alpha1.NodeConfig{})
	require.True(t, apierrors.IsNotFound(err), "stale orphan must be deleted, got %v", err)
	require.NoError(t, cl.Get(t.Context(), types.NamespacedName{Name: fresh.Name}, &internalv1alpha1.NodeConfig{}))
}
