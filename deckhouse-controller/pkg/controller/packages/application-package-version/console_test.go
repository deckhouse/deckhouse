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

package applicationpackageversion

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/pkg/log"
)

type fakeModuleManager map[string]bool

func (m fakeModuleManager) IsModuleEnabled(name string) bool {
	return m[name]
}

func TestConsoleActivation(t *testing.T) {
	ctx := t.Context()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, v1alpha1.AddToScheme(scheme))
	apv := &v1alpha1.ApplicationPackageVersion{ObjectMeta: metav1.ObjectMeta{
		Name: "repo-demo-v1.0.0", UID: "demo",
		Labels: map[string]string{v1alpha1.PackageLabelTranslated: "true"},
	}}
	apv.Status.PackageSchemas = parseTestSettings(t, map[string]string{
		settingsSchemaFile: englishSettings, settingsTranslationFile: russianSettings,
	})
	plain := &v1alpha1.ApplicationPackageVersion{ObjectMeta: metav1.ObjectMeta{Name: "plain"}}
	draft := apv.DeepCopy()
	draft.Name, draft.UID = "draft", "draft"
	draft.Labels[v1alpha1.PackageLabelDraft] = "true"
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(apv, plain, draft).Build()
	modules := fakeModuleManager{}
	r := reconciler{client: c, apiReader: c, logger: log.NewNop(), modules: modules}
	var requests []ctrl.Request
	enqueue := func(req ctrl.Request) { requests = append(requests, req) }
	want := []ctrl.Request{{NamespacedName: client.ObjectKeyFromObject(apv)}}

	r.pollConsole(ctx, enqueue)
	modules["console"] = true
	r.pollConsole(ctx, enqueue)
	require.False(t, r.consoleReady.Load())
	require.Empty(t, requests)

	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: consoleNamespace}}
	require.NoError(t, c.Create(ctx, ns))
	r.client = interceptor.NewClient(c, interceptor.Funcs{
		List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
			return errors.New("list failed")
		},
	})
	r.pollConsole(ctx, enqueue)
	require.False(t, r.consoleReady.Load())
	require.Empty(t, requests)

	r.client = c
	r.pollConsole(ctx, enqueue)
	require.True(t, r.consoleReady.Load())
	require.Equal(t, want, requests)
	result, err := r.Reconcile(ctx, requests[0])
	require.NoError(t, err)
	require.True(t, result.IsZero())
	key := client.ObjectKey{Namespace: consoleNamespace, Name: publicationName(apv.Name)}
	cm := new(corev1.ConfigMap)
	require.NoError(t, c.Get(ctx, key, cm))
	require.Contains(t, cm.Data["schema.yaml"], "Сервисы")

	requests = nil
	require.NoError(t, c.Delete(ctx, cm))
	r.pollConsole(ctx, enqueue)
	require.Empty(t, requests)
	require.True(t, apierrors.IsNotFound(c.Get(ctx, key, cm)))

	modules["console"] = false
	r.pollConsole(ctx, enqueue)
	require.False(t, r.consoleReady.Load())
	result, err = r.Reconcile(ctx, want[0])
	require.NoError(t, err)
	require.True(t, result.IsZero())
	require.True(t, apierrors.IsNotFound(c.Get(ctx, key, cm)))
	modules["console"] = true
	r.pollConsole(ctx, enqueue)
	require.Equal(t, want, requests)
}
