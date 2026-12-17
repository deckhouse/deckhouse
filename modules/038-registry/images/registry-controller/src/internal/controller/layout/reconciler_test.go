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

package layout

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/klog/v2/ktesting"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/event"

	registryv1alpha1 "github.com/deckhouse/deckhouse/go_lib/registry/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/go_lib/registry/apis/upstreams"
	constant "github.com/deckhouse/deckhouse/go_lib/registry/const"

	"github.com/deckhouse/registry-controller/internal/probe"
)

func upstream(host string) *registryv1alpha1.Upstream {
	return &registryv1alpha1.Upstream{
		Endpoint: registryv1alpha1.Endpoint{
			Scheme: registryv1alpha1.SchemeHTTPS,
			Host:   host,
			Path:   "/deckhouse/ee",
		},
	}
}

func source() *registryv1alpha1.StorageSource {
	return &registryv1alpha1.StorageSource{BundleRef: "d8-mirror-bundle", ExpectedDigests: 459}
}

// registryConfigUID is the uid of the RegistryConfig in these tests. Given explicitly because the fake
// client assigns none, and a stamp of "" is what a controller predating the stamp leaves behind: every
// test runs with the stamp a real API server would give the controller.
const registryConfigUID = types.UID("registry-config-current")

func registryConfig(spec registryv1alpha1.RegistryConfigSpec) *registryv1alpha1.RegistryConfig {
	return &registryv1alpha1.RegistryConfig{
		ObjectMeta: metav1.ObjectMeta{
			Name: registryv1alpha1.SingletonName, Generation: 1, UID: registryConfigUID,
		},
		Spec: spec,
	}
}

func node(name string) *corev1.Node {
	return &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID("uid-" + name)}}
}

// storageLease is the election lease the storage replicas take, and the only thing that says
// which of them leads.
//
// Present in any test that expects a leader, because the reports alone no longer decide: a
// replica cannot update its entry once its pod is gone, so a Role written there outlives the
// replica that wrote it. Which means a test that sets up a Leader-role report and no lease is
// describing a cluster where nobody leads — and that is exactly what it now gets.
func storageLease(holder string) *coordinationv1.Lease {
	return &coordinationv1.Lease{
		ObjectMeta: metav1.ObjectMeta{Namespace: Namespace, Name: StorageLeaseName},
		Spec:       coordinationv1.LeaseSpec{HolderIdentity: &holder},
	}
}

// syncerStart is when the syncer in the leader's pod started, in these tests.
var syncerStart = metav1.NewTime(time.Date(2026, 10, 30, 9, 0, 0, 0, time.UTC))

// stamp is a report's SyncerStartedAt: the start of the process that wrote it, after reading its store.
func stamp(at metav1.Time) *metav1.Time { return &at }

// storagePod is the storage replica on a node: Ready, its syncer running since started. The controller
// reads it for when the syncer on the lease holder's node started — see leaderSyncerStarted.
func storagePod(name, nodeName string, started metav1.Time) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: Namespace, Name: name, Labels: map[string]string{"app": storeAppLabel},
		},
		Spec: corev1.PodSpec{
			NodeName:   nodeName,
			Containers: []corev1.Container{{Name: "distribution"}, {Name: syncerContainer}},
		},
		Status: corev1.PodStatus{
			Phase:      corev1.PodRunning,
			Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
			ContainerStatuses: []corev1.ContainerStatus{
				{Name: "distribution", State: corev1.ContainerState{
					Running: &corev1.ContainerStateRunning{StartedAt: started},
				}},
				{Name: syncerContainer, State: corev1.ContainerState{
					Running: &corev1.ContainerStateRunning{StartedAt: started},
				}},
			},
		},
	}
}

func accessSecret() *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: Namespace, Name: StorageAccessSecretName},
		Data: map[string][]byte{
			storageAccessCAKey:       []byte("-----BEGIN CERTIFICATE-----storage"),
			storageAccessUsernameKey: []byte("ro"),
			storageAccessPasswordKey: []byte("secret"),
			// Node addresses, which is what a node agent can actually dial. Given
			// without a port, as the hook discovers them.
			storageAccessAddressesKey: []byte("10.0.0.1,10.0.0.2"),
		},
	}
}

// stubProber lets a test decide the probe outcome, and records what was probed so
// that "probed only on change" can be asserted.
type stubProber struct {
	err    error
	probed []string
}

func (s *stubProber) Probe(_ context.Context, upstream *registryv1alpha1.Upstream) error {
	if upstream == nil {
		return nil
	}
	s.probed = append(s.probed, upstream.Host)
	return s.err
}

func newReconciler(t *testing.T, objects ...client.Object) (*Reconciler, client.Client) {
	t.Helper()

	r, c, _ := newReconcilerWithProber(t, &stubProber{}, objects...)
	return r, c
}

func newReconcilerWithProber(
	t *testing.T, prober *stubProber, objects ...client.Object,
) (*Reconciler, client.Client, *stubProber) {
	t.Helper()

	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	require.NoError(t, registryv1alpha1.AddToScheme(scheme))

	fakeClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(objects...).
		WithStatusSubresource(
			&registryv1alpha1.RegistryConfig{},
			&registryv1alpha1.RegistryStorage{},
			&registryv1alpha1.RegistryNode{},
			&registryv1alpha1.RegistryUpstream{},
			&registryv1alpha1.RegistryMirror{},
		).
		Build()

	r := &Reconciler{Prober: prober}
	r.InjectClient(fakeClient)
	r.InjectAPIReader(fakeClient)
	return r, fakeClient, prober
}

func getConfig(t *testing.T, c client.Client) *registryv1alpha1.RegistryConfig {
	t.Helper()

	cfg := &registryv1alpha1.RegistryConfig{}
	require.NoError(t, c.Get(context.Background(),
		types.NamespacedName{Name: registryv1alpha1.SingletonName}, cfg))
	return cfg
}

func getUpstream(t *testing.T, c client.Client, name string) *registryv1alpha1.RegistryUpstream {
	t.Helper()

	upstreamObj := &registryv1alpha1.RegistryUpstream{}
	require.NoError(t, c.Get(context.Background(), types.NamespacedName{Name: name}, upstreamObj))
	return upstreamObj
}

// additionalUpstream is an object whose upstream host passed the check for its generation, as
// node-manager's registry-upstream-verifier controller records it.
func additionalUpstream(name, match, host string) *registryv1alpha1.RegistryUpstream {
	return &registryv1alpha1.RegistryUpstream{
		ObjectMeta: metav1.ObjectMeta{Name: name, Generation: 1},
		Status: registryv1alpha1.RegistryUpstreamStatus{Conditions: []metav1.Condition{{
			Type:               registryv1alpha1.ConditionVerified,
			Status:             metav1.ConditionTrue,
			ObservedGeneration: 1,
			Reason:             registryv1alpha1.ReasonVerified,
			LastTransitionTime: metav1.Now(),
		}}},
		Spec: registryv1alpha1.RegistryUpstreamSpec{
			Match: match,
			Upstream: registryv1alpha1.Upstream{
				Endpoint: registryv1alpha1.Endpoint{
					Scheme: registryv1alpha1.SchemeHTTPS, Host: host, Path: "/images",
				},
			},
		},
	}
}

func runReconcile(t *testing.T, r *Reconciler) {
	t.Helper()

	_, err := r.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Name: registryv1alpha1.SingletonName},
	})
	require.NoError(t, err)
}

func getStorage(t *testing.T, c client.Client) *registryv1alpha1.RegistryStorage {
	t.Helper()

	storage := &registryv1alpha1.RegistryStorage{}
	require.NoError(t, c.Get(context.Background(),
		types.NamespacedName{Name: registryv1alpha1.SingletonName}, storage))
	return storage
}

func listNodes(t *testing.T, c client.Client) map[string]registryv1alpha1.RegistryNode {
	t.Helper()

	list := &registryv1alpha1.RegistryNodeList{}
	require.NoError(t, c.List(context.Background(), list))

	out := make(map[string]registryv1alpha1.RegistryNode, len(list.Items))
	for i := range list.Items {
		out[list.Items[i].Name] = list.Items[i]
	}
	return out
}

func TestReconcileCreatesTheLayout(t *testing.T) {
	cfg := registryConfig(registryv1alpha1.RegistryConfigSpec{
		Mode:    registryv1alpha1.ModeManaged,
		Primary: registryv1alpha1.PrimarySource{Upstream: upstream("registry.deckhouse.io")},
		Storage: registryv1alpha1.StorageConfig{Cache: true, Size: "50Gi", Source: source()},
	})

	r, c := newReconciler(t, cfg, accessSecret(), node("master-0"), node("worker-1"))
	runReconcile(t, r)

	storage := getStorage(t, c)
	require.NotNil(t, storage.Spec.Upstream)
	assert.Equal(t, "registry.deckhouse.io", storage.Spec.Upstream.Host)
	assert.Equal(t, constant.StorePath, storage.Spec.Store.Path)
	// No replica has reported yet, so nothing may look complete.
	assert.Equal(t, registryv1alpha1.StoragePhaseIdle, storage.Status.Phase)
	assert.False(t, storage.Status.SafeToDropUpstream)

	nodes := listNodes(t, c)
	require.Len(t, nodes, 2)
	for name, layoutObj := range nodes {
		assert.Truef(t, layoutObj.Spec.Cache, "node %s", name)
		require.Lenf(t, layoutObj.Spec.Backends, 2, "node %s", name)
		// An address, not `constant.Host`. That name identifies the image set and is
		// what a request is matched against, but a node agent cannot resolve it: it
		// runs in the host network, where cluster DNS does not exist.
		assert.Equal(t, "10.0.0.1:4281", layoutObj.Spec.Backends[0].Host)
		assert.Equal(t, "-----BEGIN CERTIFICATE-----storage", layoutObj.Spec.Backends[0].CA)

		// Owned by its Node, so a removed node takes its layout with it without the
		// controller having to notice.
		require.Len(t, layoutObj.OwnerReferences, 1)
		assert.Equal(t, "Node", layoutObj.OwnerReferences[0].Kind)
		assert.Equal(t, name, layoutObj.OwnerReferences[0].Name)
	}
}

func TestReconcileRemovesTheLayoutOfAGoneNode(t *testing.T) {
	cfg := registryConfig(registryv1alpha1.RegistryConfigSpec{
		Mode:    registryv1alpha1.ModeManaged,
		Primary: registryv1alpha1.PrimarySource{Upstream: upstream("registry.deckhouse.io")},
		Storage: registryv1alpha1.StorageConfig{Cache: true, Source: source()},
	})
	stale := &registryv1alpha1.RegistryNode{ObjectMeta: metav1.ObjectMeta{Name: "worker-gone"}}

	r, c := newReconciler(t, cfg, accessSecret(), node("master-0"), stale)
	runReconcile(t, r)

	nodes := listNodes(t, c)
	assert.Contains(t, nodes, "master-0")
	assert.NotContains(t, nodes, "worker-gone")
}

func TestReconcileTurningTheCacheOffRemovesTheStorage(t *testing.T) {
	cfg := registryConfig(registryv1alpha1.RegistryConfigSpec{
		Mode:    registryv1alpha1.ModeManaged,
		Primary: registryv1alpha1.PrimarySource{Upstream: upstream("registry.deckhouse.io")},
		Storage: registryv1alpha1.StorageConfig{Cache: false},
	})
	existing := &registryv1alpha1.RegistryStorage{
		ObjectMeta: metav1.ObjectMeta{Name: registryv1alpha1.SingletonName},
		Spec:       registryv1alpha1.RegistryStorageSpec{Upstream: upstream("registry.deckhouse.io")},
	}

	// No access secret on purpose: with the cache off the storage is not consulted
	// at all, so its credentials must not be required.
	r, c := newReconciler(t, cfg, existing, node("master-0"))
	runReconcile(t, r)

	err := c.Get(context.Background(),
		types.NamespacedName{Name: registryv1alpha1.SingletonName}, &registryv1alpha1.RegistryStorage{})
	assert.True(t, apierrors.IsNotFound(err), "no storage object may survive with the cache off")

	layoutObj := listNodes(t, c)["master-0"]
	assert.False(t, layoutObj.Spec.Cache)
	require.Len(t, layoutObj.Spec.Backends, 1)
	assert.Equal(t, registryv1alpha1.BackendUpstream, layoutObj.Spec.Backends[0].Name)
}

// TestReconcileAirGapTransition walks the transition end to end through the
// objects, which is the one sequence where a mistake cuts every node off from
// images.
func TestReconcileAirGapTransition(t *testing.T) {
	// The cluster runs a pass-through cache.
	cfg := registryConfig(registryv1alpha1.RegistryConfigSpec{
		Mode:    registryv1alpha1.ModeManaged,
		Primary: registryv1alpha1.PrimarySource{Upstream: upstream("registry.deckhouse.io")},
		Storage: registryv1alpha1.StorageConfig{Cache: true, Size: "50Gi", Source: source()},
	})

	// The lease is part of the cluster this walks through: a replica reporting itself as
	// leader is not what makes it one.
	r, c := newReconciler(t, cfg, accessSecret(), node("master-0"), storageLease("master-0"),
		storagePod("registry-storage-0", "master-0", syncerStart))
	ctx := context.Background()
	runReconcile(t, r)

	// The user removes the upstream, asking for air-gap.
	live := &registryv1alpha1.RegistryConfig{}
	require.NoError(t, c.Get(ctx, types.NamespacedName{Name: registryv1alpha1.SingletonName}, live))
	live.Spec.Primary.Upstream = nil
	live.Generation = 2
	require.NoError(t, c.Update(ctx, live))

	runReconcile(t, r)

	// Nothing has reported, so the upstream is held and the nodes keep their
	// fallback: the request alone must not cut anyone off.
	storage := getStorage(t, c)
	require.NotNil(t, storage.Spec.Upstream, "the last applied upstream must be held until the cache is complete")
	assert.True(t, storage.Spec.Publish, "an air-gapped cache is filled through the write endpoint")
	assert.Len(t, listNodes(t, c)["master-0"].Spec.Backends, 2)

	// The leader reports it is filling.
	storage = getStorage(t, c)
	storage.Status.Replicas = []registryv1alpha1.StorageReplicaStatus{
		{Node: "master-0", Role: registryv1alpha1.ReplicaRoleLeader, Full: false, VerifiedDigests: 312},
	}
	require.NoError(t, c.Status().Update(ctx, storage))

	runReconcile(t, r)

	storage = getStorage(t, c)
	require.NotNil(t, storage.Spec.Upstream, "a partially filled cache is not a reason to drop the upstream")
	assert.Equal(t, registryv1alpha1.StoragePhaseFilling, storage.Status.Phase)
	require.NotNil(t, storage.Status.Fill)
	assert.EqualValues(t, 312, storage.Status.Fill.Filled)
	assert.EqualValues(t, 459, storage.Status.Fill.Total)

	// The leader reports it is complete, as the syncer running on its node found it.
	storage.Status.Replicas = []registryv1alpha1.StorageReplicaStatus{
		{Node: "master-0", Role: registryv1alpha1.ReplicaRoleLeader, Full: true, VerifiedDigests: 459,
			SyncerStartedAt: stamp(syncerStart)},
	}
	require.NoError(t, c.Status().Update(ctx, storage))

	runReconcile(t, r)

	storage = getStorage(t, c)
	assert.Nil(t, storage.Spec.Upstream, "the cache is complete, so the upstream is dropped")
	assert.True(t, storage.Status.Authoritative)
	assert.True(t, storage.Status.SafeToDropUpstream)
	assert.Equal(t, registryv1alpha1.StoragePhaseReady, storage.Status.Phase)

	converged := apimeta.FindStatusCondition(
		storage.Status.Conditions, registryv1alpha1.ConditionStorageConverged)
	require.NotNil(t, converged)
	assert.Equal(t, metav1.ConditionTrue, converged.Status)

	// The upstream leaves the node layouts in the same reconciliation, so no node
	// is ever left pointing at an upstream the storage has forgotten.
	layoutObj := listNodes(t, c)["master-0"]
	require.Len(t, layoutObj.Spec.Backends, 1)
	assert.Equal(t, registryv1alpha1.BackendStorage, layoutObj.Spec.Backends[0].Name)
}

// TestReconcileLogsTheAirGapDropOnce pins the transition as an edge. On a stand the line was logged
// every 15-45 s for as long as the cluster stayed air-gapped: the flag behind it was computed from
// the leader being full, which it stays, and from the upstream references being clear, which they
// trivially are once no upstream is in effect. The pass that drops the upstream logs it, naming the
// upstream it cuts; the passes after the drop is recorded log nothing, and neither does a restarted
// controller, which reads the same status.
func TestReconcileLogsTheAirGapDropOnce(t *testing.T) {
	cfg := registryConfig(registryv1alpha1.RegistryConfigSpec{
		Mode:    registryv1alpha1.ModeManaged,
		Storage: registryv1alpha1.StorageConfig{Cache: true, Size: "50Gi", Source: source()},
	})
	// Air-gap requested over a cache that still holds the upstream, with the leader full as the
	// syncer running on its node now reports it.
	storage := &registryv1alpha1.RegistryStorage{
		ObjectMeta: metav1.ObjectMeta{Name: registryv1alpha1.SingletonName},
		Spec:       registryv1alpha1.RegistryStorageSpec{Upstream: upstream("registry.deckhouse.io")},
		Status: registryv1alpha1.RegistryStorageStatus{
			Replicas: []registryv1alpha1.StorageReplicaStatus{{
				Node: "master-0", Role: registryv1alpha1.ReplicaRoleLeader, Full: true, VerifiedDigests: 459,
				SyncerStartedAt: stamp(syncerStart),
			}},
		},
	}
	r, c := newReconciler(t, cfg, accessSecret(), storage, node("master-0"), storageLease("master-0"),
		storagePod("registry-storage-0", "master-0", syncerStart))

	logger := ktesting.NewLogger(t, ktesting.NewConfig(ktesting.BufferLogs(true)))
	ctx := ctrl.LoggerInto(context.Background(), logger)
	reconcile := func() {
		t.Helper()
		_, err := r.Reconcile(ctx, ctrl.Request{
			NamespacedName: types.NamespacedName{Name: registryv1alpha1.SingletonName},
		})
		require.NoError(t, err)
	}
	drops := func() []string {
		var lines []string
		for _, line := range strings.Split(logger.GetSink().(ktesting.Underlier).GetBuffer().String(), "\n") {
			if strings.Contains(line, "dropping the upstream and going air-gap") {
				lines = append(lines, line)
			}
		}
		return lines
	}

	reconcile()
	require.Nil(t, getStorage(t, c).Spec.Upstream, "the leader is full, so this pass drops the upstream")
	lines := drops()
	require.Len(t, lines, 1, "the transition is logged on the pass that makes it")
	assert.Contains(t, lines[0], "registry.deckhouse.io", "and names the upstream it cuts")

	// The leader stays full and current; the drop is now recorded in the status.
	reconcile()
	reconcile()
	assert.Len(t, drops(), 1, "an air-gapped cluster is not dropping its upstream again on every pass")

	// A restarted controller: nothing in memory, the same objects.
	r = &Reconciler{Prober: &stubProber{}}
	r.InjectClient(c)
	r.InjectAPIReader(c)
	reconcile()
	assert.Len(t, drops(), 1, "nor does a controller that starts on an air-gapped cluster")
	assert.Nil(t, getStorage(t, c).Spec.Upstream)
	assert.Len(t, listNodes(t, c)["master-0"].Spec.Backends, 1, "and the layout stays air-gapped")
}

// TestReconcileKeepsTheUpstreamWhenTheLeaderFails is the failure counterpart: a
// broken fill must never look like a complete cache.
func TestReconcileKeepsTheUpstreamWhenTheLeaderFails(t *testing.T) {
	cfg := registryConfig(registryv1alpha1.RegistryConfigSpec{
		Mode:    registryv1alpha1.ModeManaged,
		Storage: registryv1alpha1.StorageConfig{Cache: true, Source: source()},
	})
	storage := &registryv1alpha1.RegistryStorage{
		ObjectMeta: metav1.ObjectMeta{Name: registryv1alpha1.SingletonName},
		Spec:       registryv1alpha1.RegistryStorageSpec{Upstream: upstream("registry.deckhouse.io")},
		Status: registryv1alpha1.RegistryStorageStatus{
			Replicas: []registryv1alpha1.StorageReplicaStatus{{
				Node: "master-0", Role: registryv1alpha1.ReplicaRoleLeader,
				Full: true, Error: "verification failed: 12 digests missing",
			}},
		},
	}

	r, c := newReconciler(t, cfg, accessSecret(), storage, node("master-0"), storageLease("master-0"))
	runReconcile(t, r)

	got := getStorage(t, c)
	require.NotNil(t, got.Spec.Upstream, "a leader reporting a failure must not authorize going air-gap")
	assert.Equal(t, registryv1alpha1.StoragePhaseFailed, got.Status.Phase)
	assert.False(t, got.Status.SafeToDropUpstream)
	assert.Len(t, listNodes(t, c)["master-0"].Spec.Backends, 2)
}

// TestReconcileIgnoresTheClaimOfAReplicaThatNoLongerLeads is the whole air-gap gate against the
// one thing that can lie to it.
//
// A replica owns its entry in the status and cannot touch it again once its pod is gone, so the
// entry keeps whatever it last said: once the lease moves, the departed replica's entry goes on
// saying Leader for as long as its pod stays away, so two entries claim leadership indefinitely.
// Resolved by array order, as it was, the stale entry could answer "full" and take the upstream
// away while
// the replica that actually leads held a fraction of the images. There is no going back from
// that: the upstream it dropped is, in an air-gapped cluster, an address that answers nothing.
func TestReconcileIgnoresTheClaimOfAReplicaThatNoLongerLeads(t *testing.T) {
	// Air-gap requested: no upstream in the config, so the only thing holding the upstream in
	// place is the gate under test.
	cfg := registryConfig(registryv1alpha1.RegistryConfigSpec{
		Mode:    registryv1alpha1.ModeManaged,
		Storage: registryv1alpha1.StorageConfig{Cache: true, Source: source()},
	})
	storage := &registryv1alpha1.RegistryStorage{
		ObjectMeta: metav1.ObjectMeta{Name: registryv1alpha1.SingletonName},
		Spec:       registryv1alpha1.RegistryStorageSpec{Upstream: upstream("registry.deckhouse.io")},
		Status: registryv1alpha1.RegistryStorageStatus{
			Replicas: []registryv1alpha1.StorageReplicaStatus{
				// Gone, and complete as of when it left. First in the list, which is what
				// made the difference.
				{Node: "master-0", Role: registryv1alpha1.ReplicaRoleLeader, Full: true, VerifiedDigests: 459},
				// Holds the lease now, and is nowhere near done.
				{Node: "master-1", Role: registryv1alpha1.ReplicaRoleLeader, Full: false, VerifiedDigests: 120},
			},
		},
	}

	r, c := newReconciler(t, cfg, accessSecret(), storage,
		node("master-0"), node("master-1"), storageLease("master-1"))
	runReconcile(t, r)

	got := getStorage(t, c)
	require.NotNil(t, got.Spec.Upstream,
		"the upstream must be held: the only replica that could authorize dropping it holds 120 of 459")
	assert.Equal(t, "master-1", got.Status.Leader, "the leader is whoever holds the lease")
	assert.Equal(t, registryv1alpha1.StoragePhaseFilling, got.Status.Phase)
	assert.False(t, got.Status.SafeToDropUpstream)

	// And the nodes keep the upstream as a fallback, which is the half a node feels.
	assert.Len(t, listNodes(t, c)["master-1"].Spec.Backends, 2)
}

// restartedLeader is defect 52 as the controller meets it: air-gap is asked for, nothing names the
// upstream, master-0 holds the lease and its entry says full — stamped by a syncer that started at
// syncerStart. Its pod on master-0, created by the test, runs a syncer started five minutes later — the
// time returned: the pod was recreated, and the new process has not read its store yet, which may have
// been wiped with the pod.
func restartedLeader(t *testing.T) (*Reconciler, client.Client, metav1.Time) {
	t.Helper()

	cfg := registryConfig(registryv1alpha1.RegistryConfigSpec{
		Mode:    registryv1alpha1.ModeManaged,
		Storage: registryv1alpha1.StorageConfig{Cache: true, Source: source()},
	})
	storage := &registryv1alpha1.RegistryStorage{
		ObjectMeta: metav1.ObjectMeta{Name: registryv1alpha1.SingletonName},
		Spec:       registryv1alpha1.RegistryStorageSpec{Upstream: upstream("registry.deckhouse.io")},
		Status: registryv1alpha1.RegistryStorageStatus{
			Replicas: []registryv1alpha1.StorageReplicaStatus{
				{Node: "master-0", Role: registryv1alpha1.ReplicaRoleLeader, Full: true, VerifiedDigests: 459,
					SyncerStartedAt: stamp(syncerStart)},
				{Node: "master-1", Role: registryv1alpha1.ReplicaRoleFollower, Full: true, VerifiedDigests: 459,
					Source: "master-0", SyncerStartedAt: stamp(syncerStart)},
			},
		},
	}
	restarted := metav1.NewTime(syncerStart.Add(5 * time.Minute))

	r, c := newReconciler(t, cfg, accessSecret(), storage, node("master-0"), node("master-1"), storageLease("master-0"))
	return r, c, restarted
}

func reconcileResult(t *testing.T, r *Reconciler) ctrl.Result {
	t.Helper()

	result, err := r.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Name: registryv1alpha1.SingletonName},
	})
	require.NoError(t, err)
	return result
}

// TestReconcileHoldsTheUpstreamOnAReportThePreviousSyncerMade: the restarted leader's entry is the
// previous process's until the new one reads its store, and the upstream is held on it — through the pod
// being away, not Ready or replaced — without asking for a fill. Once the running syncer stamps its
// report, the transition goes ahead.
func TestReconcileHoldsTheUpstreamOnAReportThePreviousSyncerMade(t *testing.T) {
	r, c, restarted := restartedLeader(t)
	ctx := context.Background()
	pod := storagePod("registry-storage-0", "master-0", restarted)
	require.NoError(t, c.Create(ctx, pod))

	held := func(t *testing.T, why string) {
		t.Helper()
		result := reconcileResult(t, r)

		storage := getStorage(t, c)
		require.NotNilf(t, storage.Spec.Upstream, "%s: the upstream is held", why)
		assert.Falsef(t, storage.Status.SafeToDropUpstream, "%s: and the status does not call it safe", why)
		assert.Falsef(t, storage.Spec.NeedSync, "%s: a report not yet checked is no reason to fill", why)
		assert.Lenf(t, listNodes(t, c)["master-0"].Spec.Backends, 2, "%s: the nodes keep their fallback", why)
		assert.Equalf(t, referenceScanInterval, result.RequeueAfter,
			"%s: asked again, since nothing watched here says when the pod is Ready", why)
	}

	held(t, "the running syncer has not read its store")

	// The pod goes away; the lease still names master-0.
	require.NoError(t, c.Delete(ctx, pod))
	held(t, "no pod on the holder's node")

	// The rest is about the pod alone: its syncer is the one that stamped the report, which would count
	// were the pod there to vouch for it.
	notReady := storagePod("registry-storage-0", "master-0", syncerStart)
	notReady.Status.Conditions[0].Status = corev1.ConditionFalse
	require.NoError(t, c.Create(ctx, notReady))
	held(t, "the pod is not Ready")
	require.NoError(t, c.Delete(ctx, notReady))

	leaving := storagePod("registry-storage-0", "master-0", syncerStart)
	leaving.Finalizers = []string{"test.deckhouse.io/hold"}
	require.NoError(t, c.Create(ctx, leaving))
	require.NoError(t, c.Delete(ctx, leaving))
	held(t, "the pod is terminating")

	pending := storagePod("registry-storage-0-next", "master-0", restarted)
	pending.Status.Phase = corev1.PodPending
	pending.Status.Conditions = nil
	pending.Status.ContainerStatuses = nil
	require.NoError(t, c.Create(ctx, pending))
	held(t, "a terminating pod beside its Pending replacement")

	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(leaving), leaving))
	require.NotNil(t, leaving.DeletionTimestamp, "the old pod is terminating")
	leaving.Finalizers = nil
	require.NoError(t, c.Update(ctx, leaving))
	require.NoError(t, c.Delete(ctx, pending))

	// The pod is Ready again, its syncer the restarted one, and that syncer reads its store.
	require.NoError(t, c.Create(ctx, storagePod("registry-storage-0", "master-0", restarted)))
	held(t, "Ready, and the report still the previous process's")

	storage := getStorage(t, c)
	storage.Status.Replicas[0].SyncerStartedAt = stamp(restarted)
	require.NoError(t, c.Status().Update(ctx, storage))
	runReconcile(t, r)

	storage = getStorage(t, c)
	assert.Nil(t, storage.Spec.Upstream, "the running syncer found the store full, so the upstream goes")
	assert.True(t, storage.Status.SafeToDropUpstream)
	assert.Len(t, listNodes(t, c)["master-0"].Spec.Backends, 1)
}

// TestReconcileHoldsTheUpstreamWhenThePodsCannotBeRead: no evidence is no permission, and no failure
// either — the layout is still applied.
func TestReconcileHoldsTheUpstreamWhenThePodsCannotBeRead(t *testing.T) {
	r, c, restarted := restartedLeader(t)
	ctx := context.Background()

	// The report is the running syncer's: the pod list is the only thing missing.
	require.NoError(t, c.Create(ctx, storagePod("registry-storage-0", "master-0", restarted)))
	storage := getStorage(t, c)
	storage.Status.Replicas[0].SyncerStartedAt = stamp(restarted)
	require.NoError(t, c.Status().Update(ctx, storage))

	r.InjectClient(interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
		List: func(ctx context.Context, cl client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if _, pods := list.(*corev1.PodList); pods {
				return errors.New("the cache is not synced")
			}
			return cl.List(ctx, list, opts...)
		},
	}))
	runReconcile(t, r)

	storage = getStorage(t, c)
	require.NotNil(t, storage.Spec.Upstream)
	assert.False(t, storage.Status.SafeToDropUpstream)
	assert.Len(t, listNodes(t, c)["master-0"].Spec.Backends, 2)
}

// TestARestartedSyncerWakesTheReconciler: safeToDropUpstream is computed on reconcile, and a stand
// read it true for about 15 s after the leader's syncer restarted, on the previous process's report.
// The pods' other status updates (probes, other containers) say nothing leaderSyncerStarted reads.
func TestARestartedSyncerWakesTheReconciler(t *testing.T) {
	filter := storagePodSyncerChanged()
	update := func(change func(pod *corev1.Pod)) bool {
		previous := storagePod("registry-storage-0", "master-0", syncerStart)
		current := previous.DeepCopy()
		change(current)
		return filter.Update(event.UpdateEvent{ObjectOld: previous, ObjectNew: current})
	}

	assert.True(t, update(func(pod *corev1.Pod) {
		pod.Status.ContainerStatuses[1].State.Running.StartedAt = metav1.NewTime(syncerStart.Add(time.Minute))
	}), "the syncer restarted")
	assert.True(t, update(func(pod *corev1.Pod) {
		pod.Status.ContainerStatuses[1].State = corev1.ContainerState{
			Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"},
		}
	}), "the syncer stopped")
	assert.True(t, update(func(pod *corev1.Pod) {
		pod.Status.Conditions[0].Status = corev1.ConditionFalse
	}), "the pod is no longer Ready")
	assert.True(t, update(func(pod *corev1.Pod) {
		pod.DeletionTimestamp = &syncerStart
	}), "the pod is on its way out")
	assert.False(t, update(func(pod *corev1.Pod) {
		pod.Status.ContainerStatuses[0].State.Running.StartedAt = metav1.NewTime(syncerStart.Add(time.Minute))
	}), "another container restarted")
	assert.False(t, update(func(pod *corev1.Pod) {
		pod.Status.PodIP = "10.0.0.1"
	}), "nothing the controller reads")

	other := storagePod("registry-controller-0", "master-0", syncerStart)
	other.Labels = map[string]string{"app": "registry-controller"}
	assert.False(t, filter.Create(event.CreateEvent{Object: other}), "somebody else's pod")
	assert.True(t, filter.Create(event.CreateEvent{Object: storagePod("registry-storage-0", "master-0", syncerStart)}))
	assert.True(t, filter.Delete(event.DeleteEvent{Object: storagePod("registry-storage-0", "master-0", syncerStart)}))
}

func TestReconcileSkipsAnInvalidConfig(t *testing.T) {
	// Managed with neither an upstream nor a cache. Compiling this into the node
	// layouts would push the mistake all the way to containerd.
	cfg := registryConfig(registryv1alpha1.RegistryConfigSpec{Mode: registryv1alpha1.ModeManaged})

	r, c := newReconciler(t, cfg, node("master-0"))
	runReconcile(t, r)

	assert.Empty(t, listNodes(t, c))
}

func TestReconcileUnmanagedTouchesNothing(t *testing.T) {
	cfg := registryConfig(registryv1alpha1.RegistryConfigSpec{Mode: registryv1alpha1.ModeUnmanaged})

	r, c := newReconciler(t, cfg, node("master-0"))
	runReconcile(t, r)

	assert.Empty(t, listNodes(t, c))
	err := c.Get(context.Background(),
		types.NamespacedName{Name: registryv1alpha1.SingletonName}, &registryv1alpha1.RegistryStorage{})
	assert.True(t, apierrors.IsNotFound(err))
}

func TestReconcileWithoutAConfigLeavesEverythingAlone(t *testing.T) {
	// The data plane keeps serving from what it already has, which is the point of
	// the design, so a missing configuration must not tear the layout down.
	existing := &registryv1alpha1.RegistryNode{
		ObjectMeta: metav1.ObjectMeta{Name: "master-0"},
		Spec:       registryv1alpha1.RegistryNodeSpec{Cache: true},
	}

	r, c := newReconciler(t, existing, node("master-0"))
	runReconcile(t, r)

	assert.Contains(t, listNodes(t, c), "master-0")
}

func TestReconcileFailsLoudlyWithoutStorageAccess(t *testing.T) {
	// Writing a layout without the storage certificate authority would leave every
	// agent unable to pull from the cache. Better to retry than to publish it.
	cfg := registryConfig(registryv1alpha1.RegistryConfigSpec{
		Mode:    registryv1alpha1.ModeManaged,
		Primary: registryv1alpha1.PrimarySource{Upstream: upstream("registry.deckhouse.io")},
		Storage: registryv1alpha1.StorageConfig{Cache: true, Source: source()},
	})

	r, c := newReconciler(t, cfg, node("master-0"))

	_, err := r.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Name: registryv1alpha1.SingletonName},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), StorageAccessSecretName)
	assert.Empty(t, listNodes(t, c))
}

// TestReconcileReadsTheClientSecretOnly pins which secret the controller reads.
//
// The storage pod's own secret, registry-storage-access, carries the same authority, read
// account and addresses beside the sync account, which can write into and delete from the
// store. The controller's Role grants the client secret alone, so a fallback to the access
// secret would be refused on a cluster anyway — and granting it again to make one work is
// exactly what handing the controller a write account looks like.
func TestReconcileReadsTheClientSecretOnly(t *testing.T) {
	assert.Equal(t, "registry-storage-client", StorageAccessSecretName)

	cfg := registryConfig(registryv1alpha1.RegistryConfigSpec{
		Mode:    registryv1alpha1.ModeManaged,
		Primary: registryv1alpha1.PrimarySource{Upstream: upstream("registry.deckhouse.io")},
		Storage: registryv1alpha1.StorageConfig{Cache: true, Source: source()},
	})

	storagePodSecret := accessSecret()
	storagePodSecret.Name = "registry-storage-access"

	r, c := newReconciler(t, cfg, storagePodSecret, node("master-0"))

	_, err := r.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Name: registryv1alpha1.SingletonName},
	})
	require.Error(t, err, "the layout was built from the storage pod's secret")
	assert.Contains(t, err.Error(), "registry-storage-client")
	assert.Empty(t, listNodes(t, c))
}

func TestReconcileIsIdempotent(t *testing.T) {
	cfg := registryConfig(registryv1alpha1.RegistryConfigSpec{
		Mode:    registryv1alpha1.ModeManaged,
		Primary: registryv1alpha1.PrimarySource{Upstream: upstream("registry.deckhouse.io")},
		Storage: registryv1alpha1.StorageConfig{Cache: true, Size: "50Gi", Source: source()},
	})

	r, c := newReconciler(t, cfg, accessSecret(), node("master-0"))

	runReconcile(t, r)
	storageVersion := getStorage(t, c).ResourceVersion
	nodeVersion := listNodes(t, c)["master-0"].ResourceVersion

	runReconcile(t, r)

	assert.Equal(t, storageVersion, getStorage(t, c).ResourceVersion,
		"an unchanged storage must not be rewritten")
	assert.Equal(t, nodeVersion, listNodes(t, c)["master-0"].ResourceVersion,
		"an unchanged node layout must not be rewritten: every rewrite wakes an agent")
}

// TestReconcileCorrectsAHandEditedLayout covers the drift case: the agent applies
// whatever is in its object, so a hand edit has to be undone.
func TestReconcileCorrectsAHandEditedLayout(t *testing.T) {
	cfg := registryConfig(registryv1alpha1.RegistryConfigSpec{
		Mode:    registryv1alpha1.ModeManaged,
		Primary: registryv1alpha1.PrimarySource{Upstream: upstream("registry.deckhouse.io")},
		Storage: registryv1alpha1.StorageConfig{Cache: true, Source: source()},
	})

	r, c := newReconciler(t, cfg, accessSecret(), node("master-0"))
	ctx := context.Background()
	runReconcile(t, r)

	tampered := listNodes(t, c)["master-0"]
	tampered.Spec.Cache = false
	tampered.Spec.Backends = nil
	require.NoError(t, c.Update(ctx, &tampered))

	runReconcile(t, r)

	restored := listNodes(t, c)["master-0"]
	assert.True(t, restored.Spec.Cache)
	assert.Len(t, restored.Spec.Backends, 2)
}

// TestReconcileStampsTheLayoutsLeftFromAnEarlierPeriod is the return to Managed after a spell in
// Unmanaged.
//
// The RegistryNodes outlive that spell, and so does the status the last agents wrote into them:
// reconciled, at the generation they were given. The configuration on return is usually the same, so
// the layout compiled from it is too, and unless something in the spec changes the generation stays
// where it was and that status keeps matching it. The hook publishing the in-cluster address reads
// exactly that as "every agent applied its layout" — before bashible has put an agent back on any
// node. The uid of the new RegistryConfig is the change. The fake client does not move generations,
// so what is checked is the spec the API server would move it for.
func TestReconcileStampsTheLayoutsLeftFromAnEarlierPeriod(t *testing.T) {
	spec := registryv1alpha1.RegistryConfigSpec{
		Mode:    registryv1alpha1.ModeManaged,
		Primary: registryv1alpha1.PrimarySource{Upstream: upstream("registry.deckhouse.io")},
		Storage: registryv1alpha1.StorageConfig{Cache: true, Size: "50Gi", Source: source()},
	}
	earlier := registryConfig(spec)
	earlier.UID = "registry-config-earlier"

	r, c := newReconciler(t, earlier, accessSecret(), node("master-0"), node("worker-1"))
	ctx := context.Background()
	runReconcile(t, r)

	left := listNodes(t, c)
	require.Len(t, left, 2)
	assert.Equal(t, "registry-config-earlier", left["master-0"].Spec.ConfigUID)

	// worker-1 is written the way a controller predating the stamp wrote it.
	unstamped := left["worker-1"]
	unstamped.Spec.ConfigUID = ""
	require.NoError(t, c.Update(ctx, &unstamped))

	// The last agents of the earlier period reported, and then bashible stopped them.
	for name := range left {
		reported := listNodes(t, c)[name]
		reported.Status = registryv1alpha1.RegistryNodeStatus{
			ObservedGeneration: reported.Generation,
			Reconciled:         true,
			ProxyListening:     true,
		}
		require.NoError(t, c.Status().Update(ctx, &reported))
	}

	// Unmanaged removed the RegistryConfig and Managed rendered it again: same spec, new object.
	require.NoError(t, c.Delete(ctx, getConfig(t, c)))
	require.NoError(t, c.Create(ctx, registryConfig(spec)))

	before := listNodes(t, c)
	runReconcile(t, r)

	stamped := listNodes(t, c)
	require.Len(t, stamped, 2)
	for name, layoutObj := range stamped {
		assert.Equalf(t, string(registryConfigUID), layoutObj.Spec.ConfigUID,
			"node %s keeps a layout of the earlier period", name)
		assert.NotEqualf(t, before[name].ResourceVersion, layoutObj.ResourceVersion,
			"node %s: the spec was not written, so its generation would not move", name)
		assert.Truef(t, layoutObj.Spec.Cache, "node %s: the stamp is all that changes", name)
		assert.Lenf(t, layoutObj.Spec.Backends, 2, "node %s: the stamp is all that changes", name)
	}

	// And only once: within a period the uid does not change, and nothing is rewritten.
	runReconcile(t, r)
	for name, layoutObj := range listNodes(t, c) {
		assert.Equalf(t, stamped[name].ResourceVersion, layoutObj.ResourceVersion,
			"node %s was rewritten within one period: every rewrite wakes an agent", name)
	}
}

// TestReconcileHoldsLastKnownGoodOnAFailedProbe is the "changed the license to a
// broken one, kept the cluster running" path, end to end through the objects.
func TestReconcileHoldsLastKnownGoodOnAFailedProbe(t *testing.T) {
	working := upstream("registry.deckhouse.io")

	cfg := registryConfig(registryv1alpha1.RegistryConfigSpec{
		Mode:    registryv1alpha1.ModeManaged,
		Primary: registryv1alpha1.PrimarySource{Upstream: working},
		Storage: registryv1alpha1.StorageConfig{Cache: true, Source: source()},
	})

	prober := &stubProber{}
	r, c, _ := newReconcilerWithProber(t, prober, cfg, accessSecret(), node("master-0"))
	ctx := context.Background()

	// The first pass probes the new upstream and records it as effective.
	runReconcile(t, r)
	assert.Equal(t, []string{"registry.deckhouse.io"}, prober.probed)

	live := getConfig(t, c)
	require.NotNil(t, live.Status.EffectiveUpstream)
	assert.Equal(t, "registry.deckhouse.io", live.Status.EffectiveUpstream.Host)

	valid := apimeta.FindStatusCondition(live.Status.Conditions, registryv1alpha1.ConditionUpstreamValid)
	require.NotNil(t, valid)
	assert.Equal(t, metav1.ConditionTrue, valid.Status)

	// An unchanged upstream is not probed again: a transient outage of the registry
	// must not roll the configuration back.
	prober.probed = nil
	runReconcile(t, r)
	assert.Empty(t, prober.probed)

	// The operator switches to a license without access.
	prober.err = &probe.Failure{Kind: probe.FailureAuth, Message: "the credentials were rejected"}
	live = getConfig(t, c)
	live.Spec.Primary.Upstream = upstream("registry.wrong.example.com")
	live.Generation = 2
	require.NoError(t, c.Update(ctx, live))

	result, err := r.Reconcile(ctx, ctrl.Request{
		NamespacedName: types.NamespacedName{Name: registryv1alpha1.SingletonName},
	})
	require.NoError(t, err, "a bad upstream must not fail the reconciliation; the rest of the layout still applies")
	assert.NotZero(t, result.RequeueAfter, "a registry that was merely down has to be picked up on its own")

	// The cluster stays on the upstream that works, in the storage and on the node.
	storage := getStorage(t, c)
	require.NotNil(t, storage.Spec.Upstream)
	assert.Equal(t, "registry.deckhouse.io", storage.Spec.Upstream.Host)

	layoutObj := listNodes(t, c)["master-0"]
	require.Len(t, layoutObj.Spec.Backends, 2)
	assert.Equal(t, "registry.deckhouse.io/deckhouse/ee", layoutObj.Spec.Backends[1].Address())

	live = getConfig(t, c)
	assert.Equal(t, "registry.deckhouse.io", live.Status.EffectiveUpstream.Host)

	valid = apimeta.FindStatusCondition(live.Status.Conditions, registryv1alpha1.ConditionUpstreamValid)
	require.NotNil(t, valid)
	assert.Equal(t, metav1.ConditionFalse, valid.Status)
	assert.Equal(t, registryv1alpha1.ReasonAuthFailed, valid.Reason,
		"the reason has to name what the operator must fix")
	assert.Contains(t, valid.Message, "rejected")
}

// TestReconcileSwitchesAfterAGoodProbe is the counterpart: a correct new upstream
// does take effect.
func TestReconcileSwitchesAfterAGoodProbe(t *testing.T) {
	cfg := registryConfig(registryv1alpha1.RegistryConfigSpec{
		Mode:    registryv1alpha1.ModeManaged,
		Primary: registryv1alpha1.PrimarySource{Upstream: upstream("registry.deckhouse.io")},
		Storage: registryv1alpha1.StorageConfig{Cache: true, Source: source()},
	})

	r, c := newReconciler(t, cfg, accessSecret(), node("master-0"))
	ctx := context.Background()
	runReconcile(t, r)

	live := getConfig(t, c)
	live.Spec.Primary.Upstream = upstream("registry.internal.example.com")
	live.Generation = 2
	require.NoError(t, c.Update(ctx, live))

	runReconcile(t, r)

	assert.Equal(t, "registry.internal.example.com", getStorage(t, c).Spec.Upstream.Host)
	assert.Equal(t, "registry.internal.example.com", getConfig(t, c).Status.EffectiveUpstream.Host)
}

// TestReconcileFirstProbeFailureIsNotRecorded is a fresh cluster whose first probe fails. It runs
// on the configured upstream regardless (layout.Inputs.NothingApplied), but the record of what is
// in effect is written by a passing probe only: written now, the next pass would find the upstream
// unchanged, skip the probe and report it Probed.
func TestReconcileFirstProbeFailureIsNotRecorded(t *testing.T) {
	cfg := registryConfig(registryv1alpha1.RegistryConfigSpec{
		Mode:    registryv1alpha1.ModeManaged,
		Primary: registryv1alpha1.PrimarySource{Upstream: upstream("registry.deckhouse.io")},
		Storage: registryv1alpha1.StorageConfig{Cache: true, Source: source()},
	})
	prober := &stubProber{err: &probe.Failure{Kind: probe.FailureAuth, Message: "denied"}}
	r, c, _ := newReconcilerWithProber(t, prober, cfg, accessSecret(), node("master-0"))

	for range 2 {
		runReconcile(t, r)

		require.NotNil(t, getStorage(t, c).Spec.Upstream, "the store keeps the upstream the cluster was installed from")
		assert.Equal(t, "registry.deckhouse.io", getStorage(t, c).Spec.Upstream.Host)
		assert.Nil(t, getConfig(t, c).Status.EffectiveUpstream, "an upstream that failed its probe is not recorded")

		valid := apimeta.FindStatusCondition(getConfig(t, c).Status.Conditions, registryv1alpha1.ConditionUpstreamValid)
		require.NotNil(t, valid)
		assert.Equal(t, metav1.ConditionFalse, valid.Status)
	}
	assert.Len(t, prober.probed, 2, "with nothing recorded the probe is asked again")

	prober.err = nil
	runReconcile(t, r)

	require.NotNil(t, getConfig(t, c).Status.EffectiveUpstream)
	assert.Equal(t, "registry.deckhouse.io", getConfig(t, c).Status.EffectiveUpstream.Host)
	valid := apimeta.FindStatusCondition(getConfig(t, c).Status.Conditions, registryv1alpha1.ConditionUpstreamValid)
	require.NotNil(t, valid)
	assert.Equal(t, metav1.ConditionTrue, valid.Status)
	assert.Equal(t, registryv1alpha1.ReasonProbed, valid.Reason)
}

// TestReconcileAirGapStaysOnAFailingUpstream configures an upstream with a typo on an air-gapped
// cluster. Nothing is recorded as in effect there either, and that must not read as a cluster on
// its first configuration: the store and the nodes stay without an upstream.
func TestReconcileAirGapStaysOnAFailingUpstream(t *testing.T) {
	cfg := registryConfig(registryv1alpha1.RegistryConfigSpec{
		Mode:    registryv1alpha1.ModeManaged,
		Storage: registryv1alpha1.StorageConfig{Cache: true, Source: source()},
	})
	prober := &stubProber{err: &probe.Failure{Kind: probe.FailureUnreachable, Message: "no such host"}}
	r, c, _ := newReconcilerWithProber(t, prober, cfg, accessSecret(), node("master-0"))
	runReconcile(t, r)
	require.Nil(t, getStorage(t, c).Spec.Upstream, "air-gapped to begin with")

	ctx := context.Background()
	live := getConfig(t, c)
	live.Spec.Primary.Upstream = upstream("registry.typo.example.com")
	live.Generation = 2
	require.NoError(t, c.Update(ctx, live))
	runReconcile(t, r)

	assert.Equal(t, []string{"registry.typo.example.com"}, prober.probed)
	assert.Nil(t, getStorage(t, c).Spec.Upstream, "the store must not start filling from an upstream that failed")
	assert.Nil(t, getConfig(t, c).Status.EffectiveUpstream)
	backends := listNodes(t, c)["master-0"].Spec.Backends
	require.Len(t, backends, 1)
	assert.Equal(t, registryv1alpha1.BackendStorage, backends[0].Name)
}

// TestReconcileAirGapIsNotProbed keeps the two gates apart: going air-gap is gated
// on cache completeness, not on probing an upstream that is being removed.
func TestReconcileAirGapIsNotProbed(t *testing.T) {
	cfg := registryConfig(registryv1alpha1.RegistryConfigSpec{
		Mode:    registryv1alpha1.ModeManaged,
		Storage: registryv1alpha1.StorageConfig{Cache: true, Source: source()},
	})

	prober := &stubProber{err: &probe.Failure{Kind: probe.FailureUnreachable, Message: "boom"}}
	r, c, _ := newReconcilerWithProber(t, prober, cfg, accessSecret(), node("master-0"))
	runReconcile(t, r)

	assert.Empty(t, prober.probed)

	valid := apimeta.FindStatusCondition(
		getConfig(t, c).Status.Conditions, registryv1alpha1.ConditionUpstreamValid)
	require.NotNil(t, valid)
	assert.Equal(t, metav1.ConditionTrue, valid.Status)
	assert.Equal(t, registryv1alpha1.ReasonAirGap, valid.Reason)
}

func TestReconcileCompilesAcceptedUpstreams(t *testing.T) {
	cfg := registryConfig(registryv1alpha1.RegistryConfigSpec{
		Mode:    registryv1alpha1.ModeManaged,
		Primary: registryv1alpha1.PrimarySource{Upstream: upstream("registry.deckhouse.io")},
		Storage: registryv1alpha1.StorageConfig{Cache: true, Source: source()},
	})
	vendor := additionalUpstream("virtualization", "images.virtualization.example.com", "vendor.example.com")

	r, c := newReconciler(t, cfg, accessSecret(), node("master-0"), vendor)
	runReconcile(t, r)

	layoutObj := listNodes(t, c)["master-0"]
	require.Len(t, layoutObj.Spec.AdditionalRoutes, 1)
	assert.Equal(t, "images.virtualization.example.com", layoutObj.Spec.AdditionalRoutes[0].Match)
	assert.Equal(t, "vendor.example.com/images", layoutObj.Spec.AdditionalRoutes[0].Address())

	accepted := getUpstream(t, c, "virtualization")
	assert.True(t, accepted.Status.Accepted)
	assert.Empty(t, accepted.Status.Conflict)

	condition := apimeta.FindStatusCondition(accepted.Status.Conditions, registryv1alpha1.ConditionAccepted)
	require.NotNil(t, condition)
	assert.Equal(t, metav1.ConditionTrue, condition.Status)
}

// TestReconcileRejectsAnUpstreamShadowingThePrimary checks the rejection reaches
// both the writer and the nodes: the status explains it, and no node routes it.
func TestReconcileRejectsAnUpstreamShadowingThePrimary(t *testing.T) {
	cfg := registryConfig(registryv1alpha1.RegistryConfigSpec{
		Mode:    registryv1alpha1.ModeManaged,
		Primary: registryv1alpha1.PrimarySource{Upstream: upstream("registry.deckhouse.io")},
		Storage: registryv1alpha1.StorageConfig{Cache: true, Source: source()},
	})
	hijack := additionalUpstream("hijack", "registry.deckhouse.io", "attacker.example.com")

	r, c := newReconciler(t, cfg, accessSecret(), node("master-0"), hijack)
	runReconcile(t, r)

	assert.Empty(t, listNodes(t, c)["master-0"].Spec.AdditionalRoutes,
		"a rejected upstream must never reach a node")

	rejected := getUpstream(t, c, "hijack")
	assert.False(t, rejected.Status.Accepted)
	assert.Contains(t, rejected.Status.Conflict, "the primary upstream of Deckhouse components")

	condition := apimeta.FindStatusCondition(rejected.Status.Conditions, registryv1alpha1.ConditionAccepted)
	require.NotNil(t, condition)
	assert.Equal(t, metav1.ConditionFalse, condition.Status)
	assert.Equal(t, registryv1alpha1.ReasonShadowsPrimary, condition.Reason)
}

func TestReconcileReportsAMatchCollisionToTheLoser(t *testing.T) {
	cfg := registryConfig(registryv1alpha1.RegistryConfigSpec{
		Mode:    registryv1alpha1.ModeManaged,
		Primary: registryv1alpha1.PrimarySource{Upstream: upstream("registry.deckhouse.io")},
		Storage: registryv1alpha1.StorageConfig{Cache: true, Source: source()},
	})

	incumbent := additionalUpstream("incumbent", "ghcr.io", "first.example.com")
	incumbent.CreationTimestamp = metav1.NewTime(time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC))
	newcomer := additionalUpstream("newcomer", "ghcr.io", "second.example.com")
	newcomer.CreationTimestamp = metav1.NewTime(time.Date(2026, 7, 2, 0, 0, 0, 0, time.UTC))

	r, c := newReconciler(t, cfg, accessSecret(), node("master-0"), incumbent, newcomer)
	runReconcile(t, r)

	routes := listNodes(t, c)["master-0"].Spec.AdditionalRoutes
	require.Len(t, routes, 1)
	assert.Equal(t, "first.example.com/images", routes[0].Address())

	assert.True(t, getUpstream(t, c, "incumbent").Status.Accepted)

	loser := getUpstream(t, c, "newcomer")
	assert.False(t, loser.Status.Accepted)
	assert.Contains(t, loser.Status.Conflict, "RegistryUpstream/incumbent")
}

// In Managed mode the agent gets what node-controller hands the nodes without it: one
// arbitration decides both, so an object refused there is refused here, with the same
// words on its status. A CA that does not parse would otherwise reach every agent.
func TestReconcileRefusesWhatEveryArbitratorRefuses(t *testing.T) {
	cfg := registryConfig(registryv1alpha1.RegistryConfigSpec{
		Mode:    registryv1alpha1.ModeManaged,
		Primary: registryv1alpha1.PrimarySource{Upstream: upstream("registry.deckhouse.io")},
		Storage: registryv1alpha1.StorageConfig{Cache: true, Source: source()},
	})
	broken := additionalUpstream("broken-ca", "ghcr.io", "proxy.example.com")
	broken.Spec.Upstream.CA = "VENDOR-CA"
	fine := additionalUpstream("fine", "quay.io", "proxy.example.com")

	r, c := newReconciler(t, cfg, accessSecret(), node("master-0"), broken, fine)
	runReconcile(t, r)

	routes := listNodes(t, c)["master-0"].Spec.AdditionalRoutes
	require.Len(t, routes, 1)
	assert.Equal(t, "quay.io", routes[0].Match)

	refused := getUpstream(t, c, "broken-ca")
	assert.False(t, refused.Status.Accepted)
	assert.Contains(t, refused.Status.Conflict, "spec.upstream: ca: not a PEM bundle of certificates")
	condition := apimeta.FindStatusCondition(refused.Status.Conditions, registryv1alpha1.ConditionAccepted)
	require.NotNil(t, condition)
	assert.Equal(t, registryv1alpha1.ReasonInvalidSpec, condition.Reason)
}

// TestReconcileAddressesTheStorageByNodeAddress is the fix for a layout that looked
// right and could not work: a node agent runs in the host network and resolves through
// the host's resolver, where `registry.d8-system.svc` does not exist. The Service name
// stays what image references are built from; what gets dialled has to be an address.
func TestReconcileAddressesTheStorageByNodeAddress(t *testing.T) {
	cfg := registryConfig(registryv1alpha1.RegistryConfigSpec{
		Mode:    registryv1alpha1.ModeManaged,
		Primary: registryv1alpha1.PrimarySource{Upstream: upstream("registry.deckhouse.io")},
		Storage: registryv1alpha1.StorageConfig{Cache: true, Source: source()},
	})

	r, c := newReconciler(t, cfg, accessSecret(), node("master-0"))
	runReconcile(t, r)

	applied := listNodes(t, c)["master-0"]
	storage := applied.Spec.Backend(registryv1alpha1.BackendStorage)
	require.NotNil(t, storage)

	assert.Equal(t, "10.0.0.1:4281", storage.Host,
		"the layout names something no node can resolve")
	// The second replica is a mirror of the same backend, not a second backend: it
	// holds the same content, so it is one source reachable in two places.
	require.Len(t, storage.Mirrors, 1)
	assert.Equal(t, "10.0.0.2:4281", storage.Mirrors[0].Host)

	// Every replica takes the same credentials, since any may answer — so they share one
	// key rather than each getting a copy of the same secret.
	require.NotNil(t, storage.Auth)
	require.NotNil(t, storage.Auth.SecretRef)
	assert.Equal(t, constant.AuthKeyStorage, storage.Auth.SecretRef.Key)
	assert.Equal(t, storage.Auth.SecretRef.Key, storage.Mirrors[0].Auth.SecretRef.Key)
	assert.Equal(t, storage.CA, storage.Mirrors[0].CA)
	// The layout names the key; the credentials themselves are in the Secret the
	// reconciler wrote before applying it.
	assert.Empty(t, storage.Auth.Username, "a cluster-scoped layout must carry no credential")

	secret := &corev1.Secret{}
	require.NoError(t, c.Get(context.Background(), types.NamespacedName{
		Namespace: Namespace, Name: constant.AuthSecretName,
	}, secret))
	assert.Equal(t,
		(&registryv1alpha1.Auth{Username: "ro", Password: "secret"}).Encoded(),
		string(secret.Data[constant.AuthKeyStorage]))
}

// TestReconcileRefusesAStorageWithNoAddress: without an address the cache cannot be
// reached at all, and writing the layout anyway would produce a cluster where every
// node fails to pull with an error that says nothing about a missing secret key.
func TestReconcileRefusesAStorageWithNoAddress(t *testing.T) {
	cfg := registryConfig(registryv1alpha1.RegistryConfigSpec{
		Mode:    registryv1alpha1.ModeManaged,
		Primary: registryv1alpha1.PrimarySource{Upstream: upstream("registry.deckhouse.io")},
		Storage: registryv1alpha1.StorageConfig{Cache: true, Source: source()},
	})

	secret := accessSecret()
	delete(secret.Data, storageAccessAddressesKey)

	r, c := newReconciler(t, cfg, secret, node("master-0"))

	_, err := r.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Name: registryv1alpha1.SingletonName},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), storageAccessAddressesKey)
	assert.Empty(t, listNodes(t, c), "a layout was written from an unusable input")
}

// TestReconcileAddressesTolerateAnExplicitPort keeps the discovered form and the
// configured form interchangeable, since one of them comes from a Node object and the
// other from whoever edits the secret.
func TestReconcileAddressesTolerateAnExplicitPort(t *testing.T) {
	cfg := registryConfig(registryv1alpha1.RegistryConfigSpec{
		Mode:    registryv1alpha1.ModeManaged,
		Primary: registryv1alpha1.PrimarySource{Upstream: upstream("registry.deckhouse.io")},
		Storage: registryv1alpha1.StorageConfig{Cache: true, Source: source()},
	})

	secret := accessSecret()
	secret.Data[storageAccessAddressesKey] = []byte(" 10.0.0.1:4281 , 10.0.0.2 ")

	r, c := newReconciler(t, cfg, secret, node("master-0"))
	runReconcile(t, r)

	applied := listNodes(t, c)["master-0"]
	storage := applied.Spec.Backend(registryv1alpha1.BackendStorage)
	require.NotNil(t, storage)
	assert.Equal(t, "10.0.0.1:4281", storage.Host)
	require.Len(t, storage.Mirrors, 1)
	assert.Equal(t, "10.0.0.2:4281", storage.Mirrors[0].Host)
}

// TestUnchangedUpstreamComparesCredentialsThroughTheDigest covers the comparison that
// decides whether an upstream gets probed at all.
//
// It has two ways to be wrong and both are silent. Too eager, and every reconciliation
// probes an unchanged upstream, so a registry that is briefly down becomes a configuration
// rollback. Too lax, and a rotated license reaches every node without anyone checking it
// works — which is the one thing the probe exists to prevent. The credentials are no longer
// recorded, so the digest is the only thing left that can tell them apart.
func TestUnchangedUpstreamComparesCredentialsThroughTheDigest(t *testing.T) {
	withAuth := func(auth *registryv1alpha1.Auth) *registryv1alpha1.Upstream {
		return &registryv1alpha1.Upstream{
			Endpoint: registryv1alpha1.Endpoint{
				Scheme: registryv1alpha1.SchemeHTTPS,
				Host:   "registry.deckhouse.io",
				Path:   "/deckhouse/ee",
				Auth:   auth,
			},
		}
	}

	current := &registryv1alpha1.Auth{Username: "license-token", Password: "key"}
	rotated := &registryv1alpha1.Auth{Username: "license-token", Password: "new-key"}

	// What the controller records: the addresses, and a digest instead of the credentials.
	recorded := withAuth(nil)

	assert.True(t,
		unchangedUpstream(withAuth(current), recorded, current.AuthDigest()),
		"an unchanged upstream must not be probed again")

	assert.False(t,
		unchangedUpstream(withAuth(rotated), recorded, current.AuthDigest()),
		"a rotated credential under an unchanged address must be probed")

	moved := withAuth(current)
	moved.Endpoint.Host = "registry.example.com"
	assert.False(t,
		unchangedUpstream(moved, recorded, current.AuthDigest()),
		"a changed address must be probed")

	assert.False(t,
		unchangedUpstream(withAuth(current), nil, ""),
		"with nothing recorded there is no known-good upstream to compare against")

	// And the digest must not be the credential in another coat.
	assert.NotContains(t, current.AuthDigest(), "key")
	assert.NotEqual(t, current.AuthDigest(), rotated.AuthDigest())

	// The upstream a drain pins: the recorded one with the credentials read back from the auth
	// Secret, which stores them encoded. It has to read as unchanged, or leaving Managed would have
	// the working upstream probed again, and held against itself if the probe failed.
	pinned := withAuth(&registryv1alpha1.Auth{Auth: current.Encoded()})
	assert.True(t,
		unchangedUpstream(pinned, recorded, current.AuthDigest()),
		"the upstream in effect, pinned with its stored credentials, must not be probed again")
}

// forbidsSecretDeletes answers a Secret delete the way the API server does under the Role this
// module ships: 403, not 404.
//
// The Role grants get, update and patch on the resolved-auth Secret by name, and nothing grants
// delete. Authorization happens before the object is looked up, so the answer is Forbidden whether
// or not the Secret is there — which is why an IsNotFound check does not save the caller.
type forbidsSecretDeletes struct {
	client.Client
}

func (c forbidsSecretDeletes) Delete(
	ctx context.Context, obj client.Object, opts ...client.DeleteOption,
) error {
	if _, isSecret := obj.(*corev1.Secret); isSecret {
		return apierrors.NewForbidden(
			schema.GroupResource{Resource: "secrets"}, obj.GetName(),
			errors.New(`User "system:serviceaccount:d8-system:registry-controller" cannot delete `+
				`resource "secrets" in API group "" in the namespace "d8-system"`))
	}
	return c.Client.Delete(ctx, obj, opts...)
}

// A cluster with nothing to authenticate to: an anonymous upstream and no cache, which is how a
// community-edition cluster is configured. There are no credentials to resolve, and the layout must
// still be written.
//
// The Secret was DELETED in that case, and the delete is refused by the module's own RBAC. The call
// stands ahead of applying the storage and the node layouts, so its error aborted every reconcile
// before a single RegistryNode existed — permanently, since each retry took the same path.
func TestReconcileWritesTheLayoutWhenThereAreNoCredentials(t *testing.T) {
	cfg := registryConfig(registryv1alpha1.RegistryConfigSpec{
		Mode:    registryv1alpha1.ModeManaged,
		Primary: registryv1alpha1.PrimarySource{Upstream: upstream("registry.deckhouse.io")},
		Storage: registryv1alpha1.StorageConfig{Cache: false},
	})

	r, c := newReconciler(t, cfg, node("master-0"), node("worker-1"))
	r.InjectClient(forbidsSecretDeletes{Client: c})

	runReconcile(t, r)

	nodes := listNodes(t, c)
	require.Len(t, nodes, 2, "the layout must exist on a cluster that has no credentials to resolve")
	for name, layoutObj := range nodes {
		require.NotEmptyf(t, layoutObj.Spec.Backends, "node %s has no backend to pull from", name)
	}
}

// TestTheControllerDoesNotConcludeFromASupersededReport is the third writer of one status.
//
// `status.replicas` is written by every syncer — its own entry each — and read back by the
// controller, which recomputes the summary and writes the WHOLE status, replica entries included.
// A merge patch of a list replaces the list, and the controller's read comes from a cache, so a
// report that landed after that read is silently reverted: the leader says it holds the set, the
// controller writes back the older picture where it did not, and the air-gap transition waits on a
// store that has been complete for minutes. The same race in the other direction restores a stale
// `full: true` under a `safeToDropUpstream` derived from it, which is how a cluster loses an
// upstream it still needs.
//
// With the patch under an optimistic lock, the stale write is refused instead of applied. The
// reconciler surfaces the conflict, which is what a requeue is for, and the next pass reads the
// report and agrees with it.
func TestTheControllerDoesNotConcludeFromASupersededReport(t *testing.T) {
	cfg := registryConfig(registryv1alpha1.RegistryConfigSpec{
		Mode:    registryv1alpha1.ModeManaged,
		Primary: registryv1alpha1.PrimarySource{Upstream: upstream("registry.deckhouse.io")},
		Storage: registryv1alpha1.StorageConfig{Cache: true, Size: "50Gi", Source: source()},
	})

	ctx := context.Background()
	r, c := newReconciler(t, cfg, accessSecret(), node("master-0"), storageLease("master-0"))
	runReconcile(t, r)

	// What the controller's cache holds: the leader's completion report, not yet summarised.
	stale := getStorage(t, c)
	stale.Status.Replicas = []registryv1alpha1.StorageReplicaStatus{{
		Node: "master-0", Role: registryv1alpha1.ReplicaRoleLeader, Full: true, VerifiedDigests: 459,
	}}

	// What the cluster holds by now: the leader read its store again, found it incomplete, and
	// said so — the interlock in the syncer's report, which exists because this very conclusion
	// was once found standing on a fact that had stopped being one.
	live := getStorage(t, c)
	live.Status.Replicas = []registryv1alpha1.StorageReplicaStatus{{
		Node: "master-0", Role: registryv1alpha1.ReplicaRoleLeader, Full: false, VerifiedDigests: 120,
	}}
	require.NoError(t, c.Status().Update(ctx, live))

	// And now the controller summarises, from the read it already had. The summary is asked for
	// directly: a whole reconciliation from a stale cache stops earlier, on the spec, and would
	// prove nothing about the write under test.
	nothing := int32(0)
	err := r.patchStorageStatus(ctx, stale, &nothing)

	storage := getStorage(t, c)
	assert.False(t, storage.Status.SafeToDropUpstream,
		"the permission to go air-gapped may not be granted from a report the cluster has replaced")
	require.Len(t, storage.Status.Replicas, 1)
	assert.False(t, storage.Status.Replicas[0].Full,
		"and the report itself must not be reverted to the older picture")
	assert.EqualValues(t, 120, storage.Status.Replicas[0].VerifiedDigests)

	require.Error(t, err, "the refused write is reported, which is what a requeue is for")
	assert.True(t, apierrors.IsConflict(err), "and reported as the conflict it is: %v", err)
}

// A verdict goes onto the object it was reached for only. Written onto one created again under
// the same name after the arbitration listed the first, an Accepted verdict would pass the new
// object as accepted before the host check, with no probe.
func TestAVerdictIsWrittenOntoItsOwnObjectOnly(t *testing.T) {
	recreated := additionalUpstream("vendor", "images.example.com", "vendor.example.com")
	recreated.UID = "second"
	recreated.Status = registryv1alpha1.RegistryUpstreamStatus{}
	r, c := newReconciler(t, recreated)

	accepted := upstreams.Verdict{Accepted: true, Reason: registryv1alpha1.ReasonAccepted, UID: "first", Generation: 1}
	require.NoError(t, r.patchUpstreamVerdicts(context.Background(), map[string]upstreams.Verdict{"vendor": accepted}))
	assert.False(t, getUpstream(t, c, "vendor").Status.Accepted, "the verdict of the first object")

	accepted.UID = "second"
	require.NoError(t, r.patchUpstreamVerdicts(context.Background(), map[string]upstreams.Verdict{"vendor": accepted}))
	assert.True(t, getUpstream(t, c, "vendor").Status.Accepted)
}
