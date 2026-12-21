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
	"crypto/rand"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"controller/apis/deckhouse.io/v1alpha3"
	"controller/internal/helm"
)

func TestReturnReceiptSurvivesStatusWritesButNotAnotherTransfer(t *testing.T) {
	p, ns, tpl := modeObjects()
	key := make([]byte, 32)
	_, err := rand.Read(key)
	require.NoError(t, err)
	plan := returnPlan{
		Request:    string(p.UID) + "/" + string(ns.UID) + "/opaque/version",
		Generation: p.Generation, TemplateUID: string(tpl.UID),
		Objects: []returnedObject{{Kind: "NetworkPolicy", Name: "isolated", UID: "policy", Version: "rev/2"}},
	}
	receipt, err := signPlan(plan, key)
	require.NoError(t, err)
	p.Annotations[v1alpha3.ProjectAnnotationReturn] = plan.Request
	p.Annotations[v1alpha3.ProjectAnnotationReturnReceipt] = receipt
	p.ResourceVersion = "after-status"
	got, err := verifyPlan(p, key)
	require.NoError(t, err)
	require.Equal(t, plan, got)

	for _, change := range []func(*v1alpha3.Project){
		func(q *v1alpha3.Project) { q.Generation++ },
		func(q *v1alpha3.Project) { q.UID = "another-project" },
		func(q *v1alpha3.Project) { q.Annotations[v1alpha3.ProjectAnnotationReturn] += "-new" },
		func(q *v1alpha3.Project) { q.Annotations[v1alpha3.ProjectAnnotationReturnReceipt] += " " },
		func(q *v1alpha3.Project) { delete(q.Annotations, v1alpha3.ProjectAnnotationReturnReceipt) },
	} {
		other := p.DeepCopy()
		change(other)
		_, err = verifyPlan(other, key)
		require.Error(t, err)
	}
}

func TestReleaseChildPreservesUserMetadataAndDoesNotGrantConsent(t *testing.T) {
	p, _, _ := modeObjects()
	item := &unstructured.Unstructured{}
	item.SetLabels(map[string]string{
		helm.ResourceLabelManagedBy:    helm.ManagedByHelm,
		v1alpha3.ResourceLabelProject:  p.Name,
		v1alpha3.ResourceLabelTemplate: p.Spec.ProjectTemplateName,
		v1alpha3.ResourceLabelHeritage: v1alpha3.ResourceHeritageMultitenancy,
		"team":                         "example",
	})
	item.SetAnnotations(map[string]string{
		helm.ResourceAnnotationReleaseName:      helm.ReleaseName(p.Name),
		helm.ResourceAnnotationReleaseNamespace: helm.ReleaseStorageNamespace,
		helm.ResourcePolicy:                     "keep",
		"example.com/note":                      "retain",
	})
	require.True(t, ownedChild(p, item))
	releaseChild(item)
	require.Equal(t, map[string]string{"team": "example"}, item.GetLabels())
	require.Equal(t, map[string]string{helm.ResourcePolicy: "keep", "example.com/note": "retain"}, item.GetAnnotations())
	require.False(t, ownedChild(p, item))
	require.False(t, freeChild(item))
}
