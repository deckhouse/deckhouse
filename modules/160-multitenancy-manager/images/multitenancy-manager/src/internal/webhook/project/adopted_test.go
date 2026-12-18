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
	"encoding/json"
	"testing"

	jsonpatch "github.com/evanphx/json-patch/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	admissionv1 "k8s.io/api/admission/v1"
	authnv1 "k8s.io/api/authentication/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	"controller/apis/deckhouse.io/v1alpha3"
	rolebindingwebhook "controller/internal/webhook/rolebinding"
)

// mutated is the object of the request after the patch of the response.
func mutated(t *testing.T, req admission.Request, resp admission.Response) []byte {
	t.Helper()
	if len(resp.Patches) == 0 {
		return req.Object.Raw
	}
	raw, err := json.Marshal(resp.Patches)
	require.NoError(t, err)
	patch, err := jsonpatch.DecodePatch(raw)
	require.NoError(t, err)
	object, err := patch.Apply(req.Object.Raw)
	require.NoError(t, err)
	return object
}

// replaceRequest is an update that writes the whole project, a PUT.
func replaceRequest(t *testing.T, user string, old, updated *v1alpha3.Project) admission.Request {
	t.Helper()
	req := updateRequest(t, user, old, updated)
	req.Options = runtime.RawExtension{Raw: []byte(`{"kind":"UpdateOptions","apiVersion":"meta.k8s.io/v1"}`)}
	return req
}

// A manifest that replaces the whole Project without the adopted-namespace-uid annotation gets the
// annotation of the stored project back, and the project webhook then lets the write through. A
// changed value is not put back: the project webhook refuses it.
func TestAdoptedNamespaceMutator(t *testing.T) {
	ctx := context.Background()
	project := func(uid string, extra map[string]string) *v1alpha3.Project {
		p := projectWithParameters(nil)
		if uid != "" || len(extra) > 0 {
			p.Annotations = map[string]string{}
		}
		if uid != "" {
			p.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID] = uid
		}
		for k, v := range extra {
			p.Annotations[k] = v
		}
		return p
	}

	tests := []struct {
		name      string
		user      string
		old, new  *v1alpha3.Project
		patched   bool
		wantUID   string
		validated bool
	}{
		{name: "a replace without the annotation", user: "alice", old: project("uid-a", nil), new: project("", nil),
			patched: true, wantUID: "uid-a", validated: true},
		{name: "a replace without the annotation, with others", user: "alice", old: project("uid-a", nil), new: project("", map[string]string{"team": "a"}),
			patched: true, wantUID: "uid-a", validated: true},
		{name: "a changed value gets the stored one", user: "alice", old: project("uid-a", nil), new: project("uid-b", nil),
			patched: true, wantUID: "uid-a", validated: true},
		{name: "an empty value gets the stored one", user: "alice", old: project("uid-a", nil), new: project("", map[string]string{v1alpha3.ProjectAnnotationAdoptedNamespaceUID: ""}),
			patched: true, wantUID: "uid-a", validated: true},
		{name: "a value set by hand goes", user: "alice", old: project("", nil), new: project("uid-b", nil),
			patched: true, wantUID: "", validated: true},
		{name: "a project made by hand", user: "alice", old: project("", nil), new: project("", nil), validated: true},
		{name: "the controller drops it", user: rolebindingwebhook.ControllerServiceAccount, old: project("uid-a", nil), new: project("", nil),
			validated: true},
		{name: "Deckhouse drops it", user: rolebindingwebhook.DeckhouseServiceAccount, old: project("uid-a", nil), new: project("", nil),
			validated: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := replaceRequest(t, tt.user, tt.old, tt.new)
			resp := adoptedNamespaceMutator{}.Handle(ctx, req)
			require.True(t, resp.Allowed, "%v", resp.Result)
			assert.Equal(t, tt.patched, len(resp.Patches) > 0, "%v", resp.Patches)

			object := mutated(t, req, resp)
			got := new(v1alpha3.Project)
			require.NoError(t, json.Unmarshal(object, got))
			if tt.wantUID != "" || tt.patched {
				assert.Equal(t, tt.wantUID, got.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID])
			}
			for k, v := range tt.new.Annotations {
				if k != v1alpha3.ProjectAnnotationAdoptedNamespaceUID {
					assert.Equal(t, v, got.Annotations[k], "the other annotations stay")
				}
			}

			// The project webhook sees the mutated object.
			req.Object = runtime.RawExtension{Raw: object}
			validated := newValidator(t).Handle(ctx, req)
			assert.Equal(t, tt.validated, validated.Allowed, "%v", validated.Result)
		})
	}

	// A replace of a project managed through its namespace keeps the marks of the mode: a replace alone
	// does not end it.
	t.Run("the marks of the mode", func(t *testing.T) {
		old := project("uid-a", map[string]string{v1alpha3.ProjectAnnotationAdoptedGeneration: "3"})
		old.Labels = map[string]string{v1alpha3.LabelManagedThroughNamespace: "true"}
		req := replaceRequest(t, "alice", old, project("", nil))
		resp := adoptedNamespaceMutator{}.Handle(ctx, req)
		require.True(t, resp.Allowed)
		got := new(v1alpha3.Project)
		require.NoError(t, json.Unmarshal(mutated(t, req, resp), got))
		assert.Equal(t, "true", got.Labels[v1alpha3.LabelManagedThroughNamespace])
		assert.Equal(t, "3", got.Annotations[v1alpha3.ProjectAnnotationAdoptedGeneration])
		assert.Equal(t, "uid-a", got.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID])

		req.Object = runtime.RawExtension{Raw: mutated(t, req, resp)}
		assert.True(t, newValidator(t).Handle(ctx, req).Allowed, "the project webhook lets the replace through")
	})

	t.Run("a create", func(t *testing.T) {
		raw, err := json.Marshal(project("", nil))
		require.NoError(t, err)
		resp := adoptedNamespaceMutator{}.Handle(ctx, admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
			Operation: admissionv1.Create,
			UserInfo:  authnv1.UserInfo{Username: "alice"},
			Object:    runtime.RawExtension{Raw: raw},
		}})
		assert.True(t, resp.Allowed)
		assert.Empty(t, resp.Patches)
	})

	// The API server hands a patch to a mutating webhook as the whole object, with UpdateOptions: a
	// kubectl annotate that removes the annotation goes through, the annotation stays, and the user is told.
	t.Run("a patch that removes the annotation warns about it", func(t *testing.T) {
		req := updateRequest(t, "alice", project("uid-a", nil), project("", nil))
		resp := adoptedNamespaceMutator{}.Handle(ctx, req)
		require.True(t, resp.Allowed)
		assert.Equal(t, []string{v1alpha3.ProjectAnnotationAdoptedNamespaceUID + " is managed by multitenancy-manager; the change was dropped"}, resp.Warnings)
		got := new(v1alpha3.Project)
		require.NoError(t, json.Unmarshal(mutated(t, req, resp), got))
		assert.Equal(t, "uid-a", got.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID])
	})

	// A manifest that replaces the whole Project and was written before the project was marked to keep
	// its namespace out of the release (Argo CD with Replace=true) leaves the mark out: it goes through,
	// the mark stays, and the user is told, so that the project does not take its namespace into the
	// release.
	t.Run("a replace without the outside-release mark keeps it", func(t *testing.T) {
		marked := project("uid-a", map[string]string{v1alpha3.ProjectAnnotationNamespaceOutsideRelease: "true"})
		req := replaceRequest(t, "alice", marked, project("", nil))
		resp := adoptedNamespaceMutator{}.Handle(ctx, req)
		require.True(t, resp.Allowed)
		assert.Contains(t, resp.Warnings, v1alpha3.ProjectAnnotationNamespaceOutsideRelease+" is managed by multitenancy-manager; the change was dropped")
		got := new(v1alpha3.Project)
		require.NoError(t, json.Unmarshal(mutated(t, req, resp), got))
		assert.Equal(t, "true", got.Annotations[v1alpha3.ProjectAnnotationNamespaceOutsideRelease])
		assert.True(t, got.NamespaceOutsideRelease())

		withoutUID := project("", map[string]string{v1alpha3.ProjectAnnotationNamespaceOutsideRelease: "true"})
		req = replaceRequest(t, "alice", withoutUID, project("", nil))
		resp = adoptedNamespaceMutator{}.Handle(ctx, req)
		require.True(t, resp.Allowed)
		require.NoError(t, json.Unmarshal(mutated(t, req, resp), got))
		assert.True(t, got.NamespaceOutsideRelease(), "a new project made by hand keeps the mark as well")
	})

	t.Run("a field the Project type does not know stays", func(t *testing.T) {
		req := replaceRequest(t, "alice", project("uid-a", nil), project("", nil))
		var object map[string]any
		require.NoError(t, json.Unmarshal(req.Object.Raw, &object))
		object["spec"].(map[string]any)["futureField"] = "x"
		raw, err := json.Marshal(object)
		require.NoError(t, err)
		req.Object.Raw = raw

		resp := adoptedNamespaceMutator{}.Handle(ctx, req)
		require.True(t, resp.Allowed)
		var got map[string]any
		require.NoError(t, json.Unmarshal(mutated(t, req, resp), &got))
		assert.Equal(t, "x", got["spec"].(map[string]any)["futureField"])
	})
}

// A replace of an adopted project that only leaves the adopted-namespace-uid annotation out goes through
// the author webhook, which runs first, the webhook that puts the annotation back, the author webhook
// again (reinvocationPolicy: IfNeeded) and the project webhook. The write is admitted and is not recorded
// as a change of the project by its author.
func TestAdoptedNamespaceMutator_ComposesWithTheAuthorsMutator(t *testing.T) {
	ctx := context.Background()
	stored := projectWithParameters(nil)
	stored.Annotations = map[string]string{
		v1alpha3.ProjectAnnotationAdoptedNamespaceUID: "uid-proj",
		v1alpha3.ProjectAnnotationCreatedBy:           "bob",
		v1alpha3.ProjectAnnotationLastModifiedBy:      "bob",
	}
	replaced := stored.DeepCopy()
	delete(replaced.Annotations, v1alpha3.ProjectAnnotationAdoptedNamespaceUID)

	req := replaceRequest(t, "alice", stored, replaced)
	req.Object.Raw = mutated(t, req, authorsMutator{}.Handle(ctx, req))
	req.Object.Raw = mutated(t, req, adoptedNamespaceMutator{}.Handle(ctx, req))
	req.Object.Raw = mutated(t, req, authorsMutator{}.Handle(ctx, req))

	resp := newValidator(t).Handle(ctx, req)
	require.True(t, resp.Allowed, "%v", resp.Result)
	admitted := new(v1alpha3.Project)
	require.NoError(t, json.Unmarshal(req.Object.Raw, admitted))
	assert.Equal(t, "uid-proj", admitted.Annotations[v1alpha3.ProjectAnnotationAdoptedNamespaceUID])
	assert.Equal(t, "bob", admitted.Annotations[v1alpha3.ProjectAnnotationLastModifiedBy], "nothing of the project changed")
}
