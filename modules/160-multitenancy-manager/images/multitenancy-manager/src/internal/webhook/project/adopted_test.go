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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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

func TestReleaseMarkerAdmission(t *testing.T) {
	plain := projectWithParameters(nil)
	marked := plain.DeepCopy()
	marked.Annotations = map[string]string{v1alpha3.ProjectAnnotationReleasedFromTemplate: ""}
	v := newValidator(t)
	create := updateRequest(t, "editor", plain, marked)
	create.Operation = admissionv1.Create
	create.OldObject = runtime.RawExtension{}
	for _, req := range []admission.Request{create, updateRequest(t, "editor", plain, marked), updateRequest(t, "editor", marked, plain), updateRequest(t, "editor", marked, marked)} {
		response := v.Handle(t.Context(), req)
		require.False(t, response.Allowed)
		require.Contains(t, response.Result.Message, "released-from-template")
	}
	req := replaceRequest(t, "editor", marked, plain)
	response := adoptedNamespaceMutator{}.Handle(t.Context(), req)
	var restored v1alpha3.Project
	require.NoError(t, json.Unmarshal(mutated(t, req, response), &restored))
	require.True(t, restored.HasReleaseMarker())
	del := deleteRequest(t, authnv1.UserInfo{Username: "editor"}, plain.Name)
	del.OldObject = req.OldObject
	denied := newDeleteValidator(t, &namespaceReviewer{}).Handle(t.Context(), del)
	require.False(t, denied.Allowed)
	require.Contains(t, denied.Result.Message, "released-from-template")
}

func TestReleasedProjectStatusEvidence(t *testing.T) {
	plain := projectWithParameters(nil)
	marked := plain.DeepCopy()
	marked.Annotations = map[string]string{v1alpha3.ProjectAnnotationReleasedFromTemplate: "v1/namespace/p/n"}
	ready := marked.DeepCopy()
	ready.SetConditionTrue("ManagementModeReady")
	status := statusValidator{validator: newValidator(t)}
	for _, tc := range []struct {
		name, user   string
		old, updated *v1alpha3.Project
		allowed      bool
	}{
		{"status writer", "external-writer", marked, ready, false},
		{"marker omitted", "external-writer", marked, plain, false},
		{"unmarked", "external-writer", plain, plain, true},
		{"controller", rolebindingwebhook.ControllerServiceAccount, marked, ready, true},
		{"deckhouse", rolebindingwebhook.DeckhouseServiceAccount, marked, ready, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := updateRequest(t, tc.user, tc.old, tc.updated)
			req.SubResource = "status"
			resp := status.Handle(t.Context(), req)
			require.Equal(t, tc.allowed, resp.Allowed)
		})
	}
}

func TestMarkedProjectExternalFinalizer(t *testing.T) {
	const external = "example.com/owner"
	now := metav1.Now()
	const user = "system:serviceaccount:example:owner"
	for _, tc := range []struct {
		name    string
		change  func(old, updated *v1alpha3.Project)
		allowed bool
	}{
		{"external first", nil, true},
		{"external last", func(old, updated *v1alpha3.Project) {
			old.Finalizers = []string{external}
			updated.Finalizers = nil
		}, true},
		{"still active", func(old, updated *v1alpha3.Project) {
			old.DeletionTimestamp, updated.DeletionTimestamp = nil, nil
		}, false},
		{"removes MTM", func(_, updated *v1alpha3.Project) { updated.Finalizers = nil }, false},
		{"replaces external", func(_, updated *v1alpha3.Project) { updated.Finalizers = append(updated.Finalizers, "example.com/new") }, false},
		{"changes spec", func(_, updated *v1alpha3.Project) { updated.Spec.ProjectTemplateName = "other" }, false},
		{"drops marker", func(_, updated *v1alpha3.Project) { updated.Annotations = nil }, false},
		{"rewrites marker", func(_, updated *v1alpha3.Project) {
			updated.Annotations[v1alpha3.ProjectAnnotationReleasedFromTemplate] = ""
		}, false},
		{"changes labels", func(_, updated *v1alpha3.Project) { updated.Labels = map[string]string{"env": "other"} }, false},
		{"changes owner", func(_, updated *v1alpha3.Project) { updated.OwnerReferences = []metav1.OwnerReference{{Name: "new"}} }, false},
		{"changes status", func(_, updated *v1alpha3.Project) { updated.Status.State = "Error" }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old := projectWithParameters(nil)
			old.DeletionTimestamp = &now
			old.Finalizers = []string{v1alpha3.ProjectFinalizer, external}
			old.Annotations = map[string]string{v1alpha3.ProjectAnnotationReleasedFromTemplate: "v1/namespace/p/n"}
			updated := old.DeepCopy()
			updated.Finalizers = []string{v1alpha3.ProjectFinalizer}
			if tc.change != nil {
				tc.change(old, updated)
			}
			req := updateRequest(t, user, old, updated)
			v := newValidator(t)
			require.Equal(t, tc.allowed, v.Handle(t.Context(), req).Allowed, "validation alone")
			mutation := adoptedNamespaceMutator{}.Handle(t.Context(), req)
			if !mutation.Allowed {
				require.False(t, tc.allowed)
				return
			}
			req.Object.Raw = mutated(t, req, mutation)
			require.Equal(t, tc.allowed, v.Handle(t.Context(), req).Allowed, "validation after mutation")
		})
	}
}

func TestMarkedProjectFinalizerPreservesFields(t *testing.T) {
	now := metav1.Now()
	stored := projectWithParameters(nil)
	stored.DeletionTimestamp = &now
	stored.Finalizers = []string{v1alpha3.ProjectFinalizer, "example.com/owner"}
	stored.Annotations = map[string]string{v1alpha3.ProjectAnnotationReleasedFromTemplate: "v1/namespace/p/n"}
	stored.ResourceVersion = "5"
	stored.Spec.Grants = &v1alpha3.ProjectGrants{GrantPolicies: []string{"web"}}
	v := newValidator(t, stored)

	// Conversion through v1alpha2 loses grants from both admission objects.
	old := stored.DeepCopy()
	old.Spec.Grants = nil
	updated := old.DeepCopy()
	updated.Finalizers = []string{v1alpha3.ProjectFinalizer}
	req := updateRequest(t, "editor", old, updated)
	req.RequestKind = &metav1.GroupVersionKind{Group: "deckhouse.io", Version: "v1alpha2", Kind: "Project"}
	resp := v.Handle(t.Context(), req)
	require.False(t, resp.Allowed)
	require.Contains(t, resp.Result.Message, "spec.grants")

	// A field outside this version's typed schema is still a change.
	req = updateRequest(t, "editor", old, updated)
	var obj map[string]any
	require.NoError(t, json.Unmarshal(req.Object.Raw, &obj))
	obj["spec"] = map[string]any{"future": "changed"}
	raw, err := json.Marshal(obj)
	require.NoError(t, err)
	req.Object.Raw = raw
	require.False(t, v.Handle(t.Context(), req).Allowed)
}
