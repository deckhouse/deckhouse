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
	"strings"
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

func TestTranslationPublication(t *testing.T) {
	ctx := t.Context()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, v1alpha1.AddToScheme(scheme))
	apv := &v1alpha1.ApplicationPackageVersion{ObjectMeta: metav1.ObjectMeta{Name: "repo-demo-v1.0.0", UID: "demo"}}
	apv.Labels = map[string]string{v1alpha1.PackageLabelTranslated: "true"}
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(apv).WithObjects(apv).Build()
	r := reconciler{client: c, apiReader: c, logger: log.NewNop()}
	key := client.ObjectKey{Namespace: "d8-console", Name: "console-schema-" + apv.Name}
	reconcile := func() {
		t.Helper()
		result, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(apv)})
		require.NoError(t, err)
		require.True(t, result.IsZero())
	}
	setTranslation := func(translation string) {
		t.Helper()
		apv.Status.PackageSchemas = parseTestSettings(t, map[string]string{
			settingsSchemaFile: englishSettings, settingsTranslationFile: translation,
		})
		require.NoError(t, c.Status().Update(ctx, apv))
		reconcile()
	}
	cm := &corev1.ConfigMap{}
	reconcile()
	require.True(t, apierrors.IsNotFound(c.Get(ctx, key, cm)))
	missingConsole := interceptor.NewClient(c, interceptor.Funcs{
		Create: func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error {
			return apierrors.NewNotFound(corev1.Resource("namespaces"), consoleNamespace)
		},
	})
	setTranslation(russianSettings)
	require.True(t, apierrors.IsNotFound(c.Get(ctx, key, cm)))

	r.consoleReady.Store(true)
	r.client = missingConsole
	reconcile()
	require.False(t, r.consoleReady.Load())
	r.client = c
	r.consoleReady.Store(true)
	reconcile()
	require.NoError(t, c.Get(ctx, key, cm))
	require.Nil(t, metav1.GetControllerOf(cm))
	require.Len(t, cm.OwnerReferences, 1)
	require.Equal(t, apv.UID, cm.OwnerReferences[0].UID)
	require.Equal(t, "additional-schema", cm.Labels["console.deckhouse.io/config-type"])
	require.Equal(t, apv.Name, cm.Annotations["console.deckhouse.io/application-package-version"])
	require.NotContains(t, cm.Annotations, "console.deckhouse.io/gvk")
	require.Len(t, cm.Data, 1)
	require.YAMLEq(t, `
properties:
  services:
    x-ui:
      label: {en: Services, ru: Сервисы}
    items:
      properties:
        profile:
          x-ui:
            description: {en: Deployment profile, ru: Профиль развёртывания}
            hint: {en: Choose a profile, ru: Выберите профиль}
            options:
              - value: false
                label: {en: Disabled, ru: Отключено}
              - value: 1
                label: {en: Number, ru: Число}
              - value: "1"
                label: {en: String, ru: Строка}
`, cm.Data["schema.yaml"])
	version := cm.ResourceVersion
	reconcile()
	require.NoError(t, c.Get(ctx, key, cm))
	require.Equal(t, version, cm.ResourceVersion)

	original := cm.Data["schema.yaml"]
	cm.Data["schema.yaml"] = "edited"
	cm.Labels = nil
	cm.Annotations["console.deckhouse.io/gvk"] = "v1/Pod"
	require.NoError(t, c.Update(ctx, cm))
	require.NoError(t, c.Get(ctx, key, cm))
	require.Equal(t, "edited", cm.Data["schema.yaml"])

	reconcile()
	cm = new(corev1.ConfigMap)
	require.NoError(t, c.Get(ctx, key, cm))
	require.Equal(t, original, cm.Data["schema.yaml"])
	require.Equal(t, "additional-schema", cm.Labels["console.deckhouse.io/config-type"])
	require.NotContains(t, cm.Annotations, "console.deckhouse.io/gvk")

	require.NoError(t, c.Delete(ctx, cm))
	require.True(t, apierrors.IsNotFound(c.Get(ctx, key, cm)))
	reconcile()
	cm = new(corev1.ConfigMap)
	require.NoError(t, c.Get(ctx, key, cm))
	require.Equal(t, original, cm.Data["schema.yaml"])

	setTranslation(strings.ReplaceAll(russianSettings, "Сервисы", "Службы"))
	require.NoError(t, c.Get(ctx, key, cm))
	require.Contains(t, cm.Data["schema.yaml"], "Службы")
	setTranslation("")
	require.True(t, apierrors.IsNotFound(c.Get(ctx, key, cm)))

	manual := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace}}
	require.NoError(t, c.Create(ctx, manual))
	setTranslation(russianSettings)
	require.NoError(t, c.Get(ctx, key, manual))
	require.Empty(t, manual.Data)
	setTranslation("")
	require.NoError(t, c.Get(ctx, key, manual))
}

func TestRejectInvalidTranslationPublication(t *testing.T) {
	schemas := parseTestSettings(t, map[string]string{
		settingsSchemaFile:      strings.Replace(englishSettings, `enum: ["1", 1, false]`, `enum: ["1", 1]`, 1),
		settingsTranslationFile: russianSettings,
	})
	tree, err := settingsTranslations(schemas)
	require.ErrorContains(t, err, "properties.services: items: properties.profile")
	require.Nil(t, tree)
}
