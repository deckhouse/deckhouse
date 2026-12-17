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

package namespacecleanup

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

func projectNamespace(name string) *corev1.Namespace {
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name: name, UID: "original", Labels: map[string]string{"heritage": owner},
	}}
}

func unexpectedFailure(t *testing.T) func(string, error) {
	return func(name string, err error) { t.Errorf("unexpected failure for %s: %v", name, err) }
}

func TestRunWaitsForTheController(t *testing.T) {
	for _, tc := range []struct {
		name      string
		stopAfter time.Duration
	}{
		{"stops during grace period", 45 * time.Second},
		{"still running at deadline", 2 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				kube := fake.NewClientset(projectNamespace("team"))
				kube.PrependReactor("list", "pods", func(clienttesting.Action) (bool, runtime.Object, error) {
					pods := &corev1.PodList{}
					if time.Since(start) < tc.stopAfter {
						pods.Items = []corev1.Pod{{
							ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": owner}},
							Status:     corev1.PodStatus{Phase: corev1.PodRunning},
						}}
					}
					return true, pods, nil
				})
				result, err := Run(t.Context(), kube.CoreV1(), unexpectedFailure(t))
				if tc.stopAfter > time.Minute {
					require.ErrorIs(t, err, context.DeadlineExceeded)
					require.Equal(t, time.Minute, time.Since(start))
					require.Zero(t, result)
					for _, a := range kube.Actions() {
						require.Equal(t, "pods", a.GetResource().Resource)
					}
					return
				}
				require.NoError(t, err)
				require.Equal(t, tc.stopAfter, time.Since(start))
				require.Equal(t, Result{Processed: 1}, result)
				updated, err := kube.CoreV1().Namespaces().Get(t.Context(), "team", metav1.GetOptions{})
				require.NoError(t, err)
				require.NotContains(t, updated.Labels, "heritage")
			})
		})
	}
}

func TestReleaseChecksTheLiveNamespace(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*corev1.Namespace)
	}{
		{"recreated", func(ns *corev1.Namespace) { ns.UID = "replacement" }},
		{"different owner", func(ns *corev1.Namespace) { ns.Labels["heritage"] = "deckhouse" }},
		{"already released", func(ns *corev1.Namespace) { delete(ns.Labels, "heritage") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			listed := projectNamespace("team")
			live := listed.DeepCopy()
			tc.change(live)
			client := fake.NewClientset(live).CoreV1().Namespaces()
			require.Error(t, release(t.Context(), client, listed))
			got, err := client.Get(t.Context(), live.Name, metav1.GetOptions{})
			require.NoError(t, err)
			require.Equal(t, live.UID, got.UID)
			require.Equal(t, live.Labels, got.Labels)
		})
	}
	require.NoError(t, release(t.Context(), fake.NewClientset().CoreV1().Namespaces(), projectNamespace("gone")))
}

func TestRunRetriesOnlyTransientFailures(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		kube := fake.NewClientset(projectNamespace("retained"), projectNamespace("temporary"), projectNamespace("denied"), projectNamespace("busy"))
		attempts := make(map[string]int)
		kube.PrependReactor("patch", "namespaces", func(action clienttesting.Action) (bool, runtime.Object, error) {
			name := action.(clienttesting.PatchAction).GetName()
			attempts[name]++
			switch name {
			case "denied":
				return true, nil, apierrors.NewForbidden(corev1.Resource("namespaces"), name, errors.New("denied"))
			case "busy":
				return true, nil, apierrors.NewServiceUnavailable("busy")
			case "temporary":
				if attempts[name] == 1 {
					return true, nil, apierrors.NewTooManyRequests("busy", 0)
				}
			case "retained":
				if attempts[name] == 1 {
					return true, projectNamespace(name), nil
				}
			}
			return false, nil, nil
		})
		failed := make(map[string]error)
		result, err := Run(t.Context(), kube.CoreV1(), func(name string, err error) { failed[name] = err })
		require.NoError(t, err)
		require.Equal(t, Result{Processed: 4, Failed: 2}, result)
		require.True(t, apierrors.IsForbidden(failed["denied"]))
		require.True(t, apierrors.IsServiceUnavailable(failed["busy"]))
		require.Equal(t, map[string]int{"denied": 1, "busy": 3, "temporary": 2, "retained": 2}, attempts)
	})
}

func TestRunReportsListErrors(t *testing.T) {
	for _, resource := range []string{"pods", "namespaces"} {
		t.Run(resource, func(t *testing.T) {
			kube := fake.NewClientset(projectNamespace("one"))
			failure := errors.New("request failed")
			kube.PrependReactor("list", resource, func(clienttesting.Action) (bool, runtime.Object, error) {
				return true, nil, failure
			})
			result, err := Run(t.Context(), kube.CoreV1(), unexpectedFailure(t))
			require.ErrorIs(t, err, failure)
			require.Zero(t, result)
		})
	}
}

func TestRunHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := Run(ctx, fake.NewClientset(projectNamespace("one")).CoreV1(), unexpectedFailure(t))
	require.ErrorIs(t, err, context.Canceled)
}

func TestRunContinuesWhileReleasingNamespaces(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		first, second := projectNamespace("first"), projectNamespace("second")
		kube := fake.NewClientset(first, second)
		start := time.Now()
		kube.PrependReactor("list", "namespaces", func(action clienttesting.Action) (bool, runtime.Object, error) {
			opts := action.(clienttesting.ListActionImpl).GetListOptions()
			time.Sleep(20 * time.Second)
			if opts.Continue == "" {
				return true, &corev1.NamespaceList{
					ListMeta: metav1.ListMeta{Continue: "next"},
					Items:    []corev1.Namespace{*first},
				}, nil
			}
			require.Equal(t, "next", opts.Continue)
			return true, &corev1.NamespaceList{Items: []corev1.Namespace{*second}}, nil
		})
		result, err := Run(t.Context(), kube.CoreV1(), unexpectedFailure(t))
		require.NoError(t, err)
		require.Equal(t, Result{Processed: 2}, result)
		require.Equal(t, 40*time.Second, time.Since(start))
	})
}

func TestRunKeepsDeadlineAcrossEmptyPages(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		kube := fake.NewClientset()
		start := time.Now()
		kube.PrependReactor("list", "namespaces", func(clienttesting.Action) (bool, runtime.Object, error) {
			require.Less(t, time.Since(start), 30*time.Second, "requested another page after the deadline")
			time.Sleep(15 * time.Second)
			// The second page and the context timer wake at the same instant.
			// Let the timer deliver cancellation before returning the page.
			synctest.Wait()
			return true, &corev1.NamespaceList{ListMeta: metav1.ListMeta{Continue: "next"}}, nil
		})
		result, err := Run(t.Context(), kube.CoreV1(), unexpectedFailure(t))
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.Zero(t, result)
		require.Equal(t, 30*time.Second, time.Since(start))
	})
}

func TestRunFollowsTheSelectorAcrossPages(t *testing.T) {
	first, second := projectNamespace("first"), projectNamespace("second")
	kube := fake.NewClientset(first, second)
	var cursors []string
	kube.PrependReactor("list", "namespaces", func(action clienttesting.Action) (bool, runtime.Object, error) {
		opts := action.(clienttesting.ListActionImpl).GetListOptions()
		require.Equal(t, "heritage=multitenancy-manager", opts.LabelSelector)
		require.Positive(t, opts.Limit)
		cursors = append(cursors, opts.Continue)
		require.LessOrEqual(t, len(cursors), 2)
		if opts.Continue == "" {
			return true, &corev1.NamespaceList{
				ListMeta: metav1.ListMeta{Continue: "next"},
				Items:    []corev1.Namespace{*first},
			}, nil
		}
		return true, &corev1.NamespaceList{Items: []corev1.Namespace{*second}}, nil
	})
	result, err := Run(t.Context(), kube.CoreV1(), unexpectedFailure(t))
	require.NoError(t, err)
	require.Equal(t, Result{Processed: 2}, result)
	require.Equal(t, []string{"", "next"}, cursors)
	for _, name := range []string{"first", "second"} {
		ns, err := kube.CoreV1().Namespaces().Get(t.Context(), name, metav1.GetOptions{})
		require.NoError(t, err)
		require.NotContains(t, ns.Labels, "heritage")
	}
}

func TestRunDoesNotExtendDeadlineForDeniedPatches(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		kube := fake.NewClientset()
		start := time.Now()
		calls := 0
		kube.PrependReactor("list", "namespaces", func(clienttesting.Action) (bool, runtime.Object, error) {
			calls++
			require.LessOrEqual(t, calls, 2)
			if calls == 1 {
				time.Sleep(10 * time.Second)
				return true, &corev1.NamespaceList{
					ListMeta: metav1.ListMeta{Continue: "next"},
					Items:    []corev1.Namespace{*projectNamespace("denied")},
				}, nil
			}
			time.Sleep(20 * time.Second)
			synctest.Wait()
			return true, &corev1.NamespaceList{ListMeta: metav1.ListMeta{Continue: "more"}}, nil
		})
		kube.PrependReactor("patch", "namespaces", func(clienttesting.Action) (bool, runtime.Object, error) {
			return true, nil, apierrors.NewForbidden(corev1.Resource("namespaces"), "denied", errors.New("denied"))
		})
		result, err := Run(t.Context(), kube.CoreV1(), func(name string, err error) {
			require.Equal(t, "denied", name)
			require.True(t, apierrors.IsForbidden(err))
		})
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.Equal(t, Result{Processed: 1, Failed: 1}, result)
		require.Equal(t, 30*time.Second, time.Since(start))
	})
}

func TestRunStopsIfTheNamespaceCursorDoesNotAdvance(t *testing.T) {
	kube := fake.NewClientset()
	calls := 0
	kube.PrependReactor("list", "namespaces", func(clienttesting.Action) (bool, runtime.Object, error) {
		calls++
		require.LessOrEqual(t, calls, 2)
		return true, &corev1.NamespaceList{ListMeta: metav1.ListMeta{Continue: "same"}}, nil
	})
	result, err := Run(t.Context(), kube.CoreV1(), unexpectedFailure(t))
	require.ErrorContains(t, err, "same continuation token")
	require.Zero(t, result)
	require.Equal(t, 2, calls)
}
