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

package project

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"controller/internal/helm"
)

func newInventoryAPI(t *testing.T) (client.WithWatch, *corev1.Pod) {
	t.Helper()
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("local envtest binaries are required")
	}
	ctx := t.Context()
	env := &envtest.Environment{UseExistingCluster: ptr.To(false)}
	cfg, err := env.Start()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, env.Stop()) })
	cfg.QPS = -1
	c, err := client.NewWithWatch(cfg, client.Options{})
	require.NoError(t, err)
	const store = helm.ReleaseStorageNamespace
	require.NoError(t, c.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: store}}))
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "worker", Namespace: store}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "mtm", Image: "example.invalid/worker"}}}}
	require.NoError(t, c.Create(ctx, pod))
	return c, pod
}

// One worker must not scan every other release for each project. A record
// appearing after an empty read must still be checked, even without labels.
func TestRevisionIndexAPI(t *testing.T) {
	ctx := t.Context()
	const store = helm.ReleaseStorageNamespace
	c, pod := newInventoryAPI(t)
	var lists, writes atomic.Int32
	counted := interceptor.NewClient(c, interceptor.Funcs{
		Create: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			writes.Add(1)
			return cl.Create(ctx, obj, opts...)
		},
		Update: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			writes.Add(1)
			return cl.Update(ctx, obj, opts...)
		},
		Delete: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			writes.Add(1)
			return cl.Delete(ctx, obj, opts...)
		},
		List: func(ctx context.Context, cl client.WithWatch, l client.ObjectList, opts ...client.ListOption) error {
			if _, ok := l.(*metav1.PartialObjectMetadataList); ok {
				lists.Add(1)
			}
			return cl.List(ctx, l, opts...)
		}})
	index := NewRevisionIndex(counted, pod.Name, logr.Discard())
	index.idle = 500 * time.Millisecond
	leader, stop := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- index.Start(leader) }()
	defer stop()
	m := New(counted, nil, logr.Discard(), WithRevisionIndex(index))
	check := func(name string) error {
		p, ns, _ := modeObjects()
		p.Name = name
		return m.retireHistory(ctx, p, ns)
	}
	for i := range 12 {
		require.NoError(t, check(fmt.Sprintf("proj-%d", i)))
	}
	late := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "sh.helm.release.v1.proj-1.v99", Namespace: store}}
	require.NoError(t, c.Create(ctx, late))
	require.ErrorContains(t, check("proj-1"), "unverified release metadata")
	late.Labels = map[string]string{"name": "proj-2"}
	require.NoError(t, c.Update(ctx, late))
	for _, name := range []string{"proj-1", "proj-2"} {
		require.ErrorContains(t, check(name), "unverified release metadata")
	}
	late.Labels["name"] = "proj-3"
	require.NoError(t, c.Update(ctx, late))
	require.NoError(t, check("proj-2"))
	require.ErrorContains(t, check("proj-3"), "unverified release metadata")
	require.NoError(t, c.Delete(ctx, late))
	require.NoError(t, check("proj-1"))
	require.NoError(t, check("proj-3"))
	require.Equal(t, int32(1), lists.Load())
	var markers corev1.SecretList
	readMarkers := func() int {
		if err := c.List(ctx, &markers, client.InNamespace(store)); err != nil {
			return -1
		}
		return len(markers.Items)
	}
	require.Equal(t, 1, readMarkers())
	first := markers.Items[0]
	require.Empty(t, first.Data)
	require.Empty(t, first.Labels["name"])
	require.Equal(t, corev1.SecretTypeOpaque, first.Type)
	require.True(t, ptr.Deref(first.Immutable, false))
	require.Len(t, first.OwnerReferences, 1)
	require.Equal(t, pod.UID, first.OwnerReferences[0].UID)
	require.Eventually(t, func() bool { return readMarkers() == 0 }, 5*time.Second, 20*time.Millisecond)
	afterCleanup := writes.Load()
	require.Positive(t, afterCleanup)
	require.Never(t, func() bool { return writes.Load() != afterCleanup }, 2*index.idle, 50*time.Millisecond)
	t.Logf("after idle cleanup, additional writes over %s: %d", 2*index.idle, writes.Load()-afterCleanup)
	require.NoError(t, check("again"))
	require.NoError(t, check("after-idle"))
	require.Equal(t, int32(2), lists.Load())
	require.Equal(t, 1, readMarkers())
	require.NotEqual(t, first.UID, markers.Items[0].UID)
	stop()
	require.NoError(t, <-done)
	require.Zero(t, readMarkers())
}

// Exercise an interrupted stream deterministically. The stale view is empty,
// but every subsequent direct read contains an unlabeled late revision.
func TestRevisionIndexInterrupted(t *testing.T) {
	for _, fault := range []string{"create", "update", "closed", "expired", "timeout", "foreign UID", "wrong RV", "failed relist"} {
		t.Run(fault, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "worker", UID: "original", Namespace: helm.ReleaseStorageNamespace}}
				_, c, _ := adoptedProjectManager(t, "", pod)
				stream := watch.NewRaceFreeFake()
				lists := 0
				const late = "sh.helm.release.v1.sample.v99"
				cl := interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
					List: func(_ context.Context, _ client.WithWatch, l client.ObjectList, _ ...client.ListOption) error {
						lists++
						l.SetResourceVersion("snapshot")
						if lists > 1 {
							if fault == "failed relist" {
								return apierrors.NewServiceUnavailable("retry")
							}
							l.(*metav1.PartialObjectMetadataList).Items = []metav1.PartialObjectMetadata{{ObjectMeta: metav1.ObjectMeta{Name: late}}}
						}
						return nil
					},
					Watch: func(_ context.Context, _ client.WithWatch, _ client.ObjectList, opts ...client.ListOption) (watch.Interface, error) {
						if (&client.ListOptions{}).ApplyOptions(opts).Raw.ResourceVersion != "snapshot" {
							return nil, errors.New("missing snapshot RV")
						}
						return stream, nil
					},
					Create: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
						if fault == "create" {
							return apierrors.NewForbidden(corev1.Resource("secrets"), "marker", errors.New("full quota"))
						}
						obj.SetUID("marker")
						if err := cl.Create(ctx, obj, opts...); err != nil {
							return err
						}
						event := &metav1.PartialObjectMetadata{ObjectMeta: obj.(*corev1.Secret).ObjectMeta}
						switch fault {
						case "timeout": // No progress on this stream.
						case "expired":
							stream.Error(&metav1.Status{Code: 410, Reason: metav1.StatusReasonExpired})
						case "closed", "failed relist":
							stream.Stop()
						case "foreign UID":
							event.UID = "other"
							stream.Add(event)
						case "wrong RV":
							event.ResourceVersion = "other"
							stream.Add(event)
						case "update":
							stream.Add(event)
						}
						return nil
					},
					Update: func(context.Context, client.WithWatch, client.Object, ...client.UpdateOption) error {
						return apierrors.NewServiceUnavailable("no update")
					},
				})
				index := NewRevisionIndex(cl, pod.Name, logr.Discard())
				ctx, stop := context.WithCancel(t.Context())
				defer stop()
				go func() { _ = index.Start(ctx) }()
				lookup := func() (map[string]struct{}, error) {
					r := revisionNames{"sample": nil}
					err := index.lookup(ctx, r)
					return r["sample"], err
				}
				first, err := lookup()
				require.NoError(t, err)
				require.Empty(t, first)
				if fault == "update" {
					_, err = lookup()
					require.NoError(t, err)
				}
				next, err := lookup()
				if fault == "failed relist" {
					require.True(t, apierrors.IsServiceUnavailable(err))
				} else {
					require.NoError(t, err)
					require.Contains(t, next, late)
				}
				stop()
				<-index.stopped
				require.True(t, stream.IsStopped())
				require.Equal(t, 2, lists)
				var left corev1.SecretList
				require.NoError(t, c.List(t.Context(), &left))
				require.Empty(t, left.Items)
			})
		})
	}
}

// Quota accounting can lag behind a confirmed retirement. Only lookups may
// trigger probes, and later retirements must not reset the retry budget.
func TestRevisionIndexQuotaRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "worker", UID: "owner", Namespace: helm.ReleaseStorageNamespace}}
		_, c, _ := adoptedProjectManager(t, "", pod)
		var attempts []time.Duration
		start := time.Now()
		cl := interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
			List: func(_ context.Context, _ client.WithWatch, l client.ObjectList, _ ...client.ListOption) error {
				l.SetResourceVersion("snapshot")
				return nil
			},
			Watch: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) (watch.Interface, error) {
				return watch.NewRaceFreeFake(), nil
			},
			Create: func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error {
				attempts = append(attempts, time.Since(start))
				return apierrors.NewForbidden(corev1.Resource("secrets"), "marker", errors.New("full quota"))
			},
		})
		index := NewRevisionIndex(cl, pod.Name, logr.Discard())
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		go func() { _ = index.Start(ctx) }()
		// The first read establishes a fresh LIST, the second needs a barrier.
		read := func() {
			t.Helper()
			for range 2 {
				require.NoError(t, index.lookup(ctx, revisionNames{"sample": nil}))
			}
		}
		read()
		time.Sleep(2 * time.Second)
		read()
		require.Len(t, attempts, 1, "time alone should not trigger an early probe")
		index.retired.Add(1)
		read()
		require.Len(t, attempts, 2)
		for range 340 {
			index.retired.Add(1)
			time.Sleep(100 * time.Millisecond)
			read()
		}
		require.Equal(t, []time.Duration{0, 2 * time.Second, 7 * time.Second}, attempts)
		time.Sleep(time.Minute)
		synctest.Wait()
		require.Len(t, attempts, 3, "idle time must not trigger probes")
		read()
		stop()
		<-index.stopped
		require.Len(t, attempts, 4)
		t.Logf("foreground CREATE attempts after quota denial: %v", attempts)
	})
}

// The API receives each request, but the caller never learns the assigned UID
// or RV from Create. No garbage collector runs and the owning Pod stays alive.
func TestRevisionIndexCreateResponseLost(t *testing.T) {
	c, pod := newInventoryAPI(t)
	ctx := t.Context()
	const store = helm.ReleaseStorageNamespace
	var accepted, inventories atomic.Int32
	var lose atomic.Bool
	lose.Store(true)
	cl := interceptor.NewClient(c, interceptor.Funcs{
		List: func(ctx context.Context, cl client.WithWatch, l client.ObjectList, opts ...client.ListOption) error {
			inventories.Add(1)
			return cl.List(ctx, l, opts...)
		},
		Create: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if !lose.Load() {
				return cl.Create(ctx, obj, opts...)
			}
			if err := cl.Create(ctx, obj.(*corev1.Secret).DeepCopy(), opts...); err != nil {
				return err
			}
			accepted.Add(1)
			return io.ErrUnexpectedEOF
		},
	})
	index := NewRevisionIndex(cl, pod.Name, logr.Discard())
	index.backoff = 0 // Exercise successive foreground probes without sleeping.
	lifetime, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { _ = index.Start(lifetime) }()
	read := func() {
		t.Helper()
		for range 2 {
			req := revisionNames{"example": nil}
			require.NoError(t, index.lookup(ctx, req))
			require.Empty(t, req["example"])
		}
	}
	count := func() int {
		t.Helper()
		var secrets corev1.SecretList
		require.NoError(t, c.List(ctx, &secrets, client.InNamespace(store)))
		return len(secrets.Items)
	}
	var left []int
	for range 4 {
		read()
		left = append(left, count())
	}
	t.Logf("lost CREATE responses=%d, remaining markers per retry=%v", accepted.Load(), left)
	require.Equal(t, int32(4), accepted.Load())
	require.Equal(t, []int{0, 0, 0, 0}, left)
	require.Equal(t, int32(8), inventories.Load(), "each ambiguous write requires a fresh LIST")
	lose.Store(false)
	read()
	require.Equal(t, 1, count())
	cancel()
	<-index.stopped
	require.Zero(t, count())
	var live corev1.Pod
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(pod), &live))
	require.Equal(t, pod.UID, live.UID)
}

// Even a copy of the original metadata does not authorize deleting a newer
// object. Recreate the index each time to cover a restart in the same Pod.
func TestRevisionIndexLostCreateOwnership(t *testing.T) {
	c, pod := newInventoryAPI(t)
	for _, fault := range []string{"watch closed", "other owner", "other attempt", "new UID", "new RV", "replace before delete", "edit before delete"} {
		t.Run(fault, func(t *testing.T) {
			ctx := t.Context()
			var stored *corev1.Secret
			var conflicts, created, retries int
			cl := interceptor.NewClient(c, interceptor.Funcs{
				Watch: func(ctx context.Context, cl client.WithWatch, l client.ObjectList, opts ...client.ListOption) (watch.Interface, error) {
					w, err := cl.Watch(ctx, l, opts...)
					if err == nil && fault == "watch closed" {
						w.Stop()
					}
					return w, err
				},
				Create: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
					s := obj.(*corev1.Secret).DeepCopy()
					switch fault {
					case "other owner":
						s.OwnerReferences = nil
					case "other attempt":
						s.Annotations = nil
					}
					if err := cl.Create(ctx, s, opts...); err != nil {
						if apierrors.IsAlreadyExists(err) {
							retries++
						}
						return err
					}
					created++
					switch fault {
					case "new UID":
						require.NoError(t, cl.Delete(ctx, s))
						replacement := obj.(*corev1.Secret).DeepCopy()
						require.NoError(t, cl.Create(ctx, replacement))
						require.NotEqual(t, s.UID, replacement.UID)
						s = replacement
					case "new RV":
						s.Labels = map[string]string{"example.com/edited": "true"}
						require.NoError(t, cl.Update(ctx, s))
					}
					stored = s
					return io.ErrUnexpectedEOF
				},
				Delete: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
					switch fault {
					case "replace before delete":
						require.NoError(t, cl.Delete(ctx, stored))
						stored.ResourceVersion, stored.UID = "", ""
						require.NoError(t, cl.Create(ctx, stored))
					case "edit before delete":
						stored.Labels = map[string]string{"example.com/edited": "true"}
						require.NoError(t, cl.Update(ctx, stored))
					}
					err := cl.Delete(ctx, obj, opts...)
					if apierrors.IsConflict(err) {
						conflicts++
					}
					return err
				},
			})
			for range 4 {
				index := NewRevisionIndex(cl, pod.Name, logr.Discard())
				for range 2 {
					req := revisionLookup{ctx: ctx, releases: revisionNames{"example": nil}}
					require.NoError(t, index.read(ctx, req))
					require.Empty(t, req.releases["example"])
				}
				index.reset(ctx)
			}
			require.Equal(t, 1, created)
			require.Equal(t, 3, retries)
			if fault == "replace before delete" || fault == "edit before delete" {
				require.Equal(t, 1, conflicts)
			} else {
				require.Zero(t, conflicts, "changed metadata already rules out cleanup")
			}
			var secrets corev1.SecretList
			require.NoError(t, c.List(ctx, &secrets, client.InNamespace(pod.Namespace)))
			require.Len(t, secrets.Items, 1)
			require.Equal(t, stored.UID, secrets.Items[0].UID)
			require.Equal(t, stored.ResourceVersion, secrets.Items[0].ResourceVersion)
			t.Logf("accepted=%d occupied=%d cleanup conflicts=%d, original UID/RV of retained object unchanged", created, retries, conflicts)
			require.NoError(t, c.Delete(ctx, stored, client.Preconditions{UID: &stored.UID, ResourceVersion: &stored.ResourceVersion}))
		})
	}
}

// An accepted write can return an error, or admission can give the marker
// to a different owner. Neither outcome authorizes the cached inventory.
func TestRevisionIndexUncertainMarker(t *testing.T) {
	c, pod := newInventoryAPI(t)
	for _, fault := range []string{"lost update", "changed owner on create", "changed owner on update", "changed after lost update"} {
		t.Run(fault, func(t *testing.T) {
			ctx := t.Context()
			var written *corev1.Secret
			defer func() {
				if written != nil && written.UID != "" {
					err := c.Delete(ctx, written, client.Preconditions{UID: &written.UID, ResourceVersion: &written.ResourceVersion})
					require.NoError(t, client.IgnoreNotFound(err))
				}
			}()
			lists := 0
			cl := interceptor.NewClient(c, interceptor.Funcs{
				List: func(ctx context.Context, cl client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
					lists++
					return cl.List(ctx, list, opts...)
				},
				Create: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
					if fault == "changed owner on create" {
						obj.SetOwnerReferences(nil)
					}
					err := cl.Create(ctx, obj, opts...)
					written = obj.(*corev1.Secret).DeepCopy()
					return err
				},
				Update: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
					if fault == "changed owner on update" {
						obj.SetOwnerReferences(nil)
						err := cl.Update(ctx, obj, opts...)
						written = obj.(*corev1.Secret).DeepCopy()
						return err
					}
					written = obj.(*corev1.Secret).DeepCopy()
					require.NoError(t, cl.Update(ctx, written, opts...))
					if fault == "changed after lost update" {
						written.Labels = map[string]string{"example.com/changed": "true"}
						require.NoError(t, cl.Update(ctx, written))
					}
					return io.ErrUnexpectedEOF
				},
			})
			idx := NewRevisionIndex(cl, pod.Name, logr.Discard())
			defer idx.reset(ctx)
			read := func() {
				t.Helper()
				require.NoError(t, idx.read(ctx, revisionLookup{ctx: ctx, releases: revisionNames{"sample": nil}}))
			}
			read()
			if fault != "changed owner on create" {
				read()
			}
			read()
			require.Equal(t, 2, lists, "read a fresh inventory on uncertain provenance")
			idx.reset(ctx)
			live := new(corev1.Secret)
			err := c.Get(ctx, client.ObjectKeyFromObject(written), live)
			if fault == "lost update" {
				require.True(t, apierrors.IsNotFound(err), "the exact observed marker must be cleaned up")
				return
			}
			require.NoError(t, err)
			require.Equal(t, written.UID, live.UID)
			require.Equal(t, written.ResourceVersion, live.ResourceVersion)
		})
	}
}

// Direct checks (including admission) must neither start a watch nor
// wait for a leader. A canceled barrier must discard its pending snapshot.
func TestRevisionIndexCancellationAndDirectRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "worker", UID: "original", Namespace: helm.ReleaseStorageNamespace}}
		_, c, _ := adoptedProjectManager(t, "", pod)
		stream := watch.NewRaceFreeFake()
		lists, writes := 0, 0
		cl := interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
			List: func(_ context.Context, _ client.WithWatch, list client.ObjectList, _ ...client.ListOption) error {
				lists++
				list.SetResourceVersion("snapshot")
				if lists > 2 {
					list.(*metav1.PartialObjectMetadataList).Items = []metav1.PartialObjectMetadata{{ObjectMeta: metav1.ObjectMeta{Name: "sh.helm.release.v1.test.v99"}}}
				}
				return nil
			},
			Watch: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) (watch.Interface, error) {
				return stream, nil
			},
			Create: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				writes++
				obj.SetUID("ours")
				return cl.Create(ctx, obj, opts...)
			},
		})
		index := NewRevisionIndex(cl, pod.Name, logr.Discard())
		r := revisionInventory{index: index}
		ctx := t.Context()
		_, err := r.list(ctx, cl, "test", 0)
		require.NoError(t, err)
		require.Equal(t, 1, lists)
		require.Zero(t, writes)

		leader, stop := context.WithCancel(ctx)
		defer stop()
		go func() { _ = index.Start(leader) }()
		_, err = r.list(ctx, cl, "test", revisionWindow)
		require.NoError(t, err)
		pending, cancel := context.WithCancel(ctx)
		result := make(chan error, 1)
		go func() {
			_, err := r.list(pending, cl, "test", postDeleteWindow)
			result <- err
		}()
		synctest.Wait()
		require.Equal(t, 1, writes)
		cancel()
		require.ErrorIs(t, <-result, context.Canceled)
		require.True(t, stream.IsStopped())
		names, err := r.list(ctx, cl, "test", revisionWindow)
		require.NoError(t, err)
		require.Contains(t, names, "sh.helm.release.v1.test.v99")
		require.Equal(t, 3, lists)
		stop()
		<-index.stopped
	})
}
