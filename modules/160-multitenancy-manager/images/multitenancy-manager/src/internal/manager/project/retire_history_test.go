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
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"controller/internal/helm"
)

func TestRevisionInventorySharesOnlyFutureReads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c, _ := adoptedProjectManager(t, "unused")
		var calls atomic.Int32
		release := make(chan struct{})
		started := make(chan struct{})
		m.apiReader = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
			List: func(ctx context.Context, c client.WithWatch, l client.ObjectList, opts ...client.ListOption) error {
				err := c.List(ctx, l, opts...)
				switch calls.Add(1) {
				case 1:
					<-release
				case 2:
					// The shared LIST has captured its snapshot. A new
					// caller must never join while its response is in flight.
					close(started)
					<-release
				}
				return err
			},
		})
		read := func(ctx context.Context, name string) <-chan error {
			done := make(chan error, 1)
			go func() {
				p, ns, _ := modeObjects()
				p.Name = name
				err := m.retireHistory(ctx, p, ns)
				done <- err
			}()
			return done
		}
		first := read(t.Context(), "first")
		synctest.Wait()
		for _, obj := range []metav1.ObjectMeta{
			{Name: "sh.helm.release.v1.byname.v1", Labels: map[string]string{"name": "bylabel"}},
			{Name: "sh.helm.release.v1.unlabeled.v2"},
		} {
			obj.Namespace = helm.ReleaseStorageNamespace
			require.NoError(t, c.Create(t.Context(), &corev1.Secret{ObjectMeta: obj}))
		}
		byName := read(t.Context(), "byname")
		byLabel := read(t.Context(), "bylabel")
		missing := read(t.Context(), "unlabeled")
		clean := read(t.Context(), "other")
		<-started
		require.NoError(t, c.Create(t.Context(), &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
			Namespace: helm.ReleaseStorageNamespace, Name: "sh.helm.release.v1.late.v1",
		}}))
		late := read(t.Context(), "late")
		synctest.Wait()
		close(release)
		require.NoError(t, <-first)
		require.ErrorContains(t, <-byName, "unverified release metadata")
		require.ErrorContains(t, <-byLabel, "unverified release metadata")
		require.ErrorContains(t, <-missing, "unverified release metadata")
		require.NoError(t, <-clean)
		require.ErrorContains(t, <-late, "unverified release metadata")
		require.Equal(t, int32(3), calls.Load(), "only the four checks queued before the shared LIST may use it")
		// Completed results must never be served to a later call.
		require.NoError(t, <-read(t.Context(), "other"))
		require.Equal(t, int32(4), calls.Load())
	})
}

func TestRevisionInventoryCancellationAndRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, c, _ := adoptedProjectManager(t, "unused")
		var calls atomic.Int32
		release := make(chan struct{})
		m.apiReader = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
			List: func(ctx context.Context, c client.WithWatch, l client.ObjectList, opts ...client.ListOption) error {
				switch calls.Add(1) {
				case 1:
					<-release
				case 2:
					return context.DeadlineExceeded
				}
				return c.List(ctx, l, opts...)
			},
		})
		read := func(ctx context.Context) <-chan error {
			done := make(chan error, 1)
			go func() {
				p, ns, _ := modeObjects()
				err := m.retireHistory(ctx, p, ns)
				done <- err
			}()
			return done
		}
		first := read(t.Context())
		synctest.Wait()
		second := read(t.Context())
		synctest.Wait()
		ctx, cancel := context.WithCancel(t.Context())
		canceled := read(ctx)
		third := read(t.Context())
		synctest.Wait()
		cancel()
		require.ErrorIs(t, <-canceled, context.Canceled)
		close(release)
		require.NoError(t, <-first)
		require.ErrorIs(t, <-second, context.DeadlineExceeded)
		require.ErrorIs(t, <-third, context.DeadlineExceeded)
		require.NoError(t, <-read(t.Context()))
		require.Equal(t, int32(3), calls.Load())
	})
}

func TestRevisionInventoryPostDeleteWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		p, ns, _ := modeObjects()
		p.CreationTimestamp = metav1.NewTime(time.Now().Add(-time.Hour))
		ns.CreationTimestamp = p.CreationTimestamp
		m, c, _ := adoptedProjectManager(t, "unused", p, ns, retainedRevisions(t, "empty")[2])
		m.revisions.retiring.Add(1) // Another retirement is active.
		defer m.revisions.retiring.Add(-1)

		other := p.DeepCopy()
		other.Name = "other"
		done := make(chan error, 1)
		start := time.Now()
		var beforeDelete time.Duration
		m.client = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
			Delete: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
				beforeDelete = time.Since(start)
				if err := cl.Delete(ctx, obj, opts...); err != nil {
					return err
				}
				// A fresh discovery is already gathering when the post-delete check starts.
				go func() {
					_, err := m.inspectHistory(ctx, other, ns)
					done <- err
				}()
				synctest.Wait()
				return nil
			},
		})
		require.NoError(t, m.retireHistory(ctx, storedProject(t, c), ns))
		afterDelete := time.Since(start) - beforeDelete
		require.NoError(t, <-done)
		require.Equal(t, 4*time.Millisecond, beforeDelete, "discovery and journal verification")
		require.Equal(t, 2*time.Millisecond, time.Since(start)-beforeDelete, "ordinary concurrent discovery")
		require.Equal(t, 200*time.Microsecond, afterDelete, "only the verification after DELETE uses the shorter window")
	})
}
