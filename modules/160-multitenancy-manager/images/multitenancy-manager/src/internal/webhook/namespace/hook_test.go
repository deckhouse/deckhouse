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

package namespace

import (
	"context"
	"encoding/json"
	"testing"

	jsonpatch "github.com/evanphx/json-patch/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	admissionv1 "k8s.io/api/admission/v1"
	authnv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	"controller/internal/rolebinding"
	"controller/internal/validate"
)

func namespaceObject(labels, annotations map[string]string) *corev1.Namespace {
	return &corev1.Namespace{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Namespace"},
		ObjectMeta: metav1.ObjectMeta{Name: "team", Labels: labels, Annotations: annotations},
	}
}

func update(t *testing.T, user string, old, updated *corev1.Namespace) admission.Request {
	t.Helper()
	oldRaw, err := json.Marshal(old)
	require.NoError(t, err)
	raw, err := json.Marshal(updated)
	require.NoError(t, err)
	return admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
		Operation: admissionv1.Update,
		UserInfo:  authnv1.UserInfo{Username: user},
		Object:    runtime.RawExtension{Raw: raw},
		OldObject: runtime.RawExtension{Raw: oldRaw},
		Options:   runtime.RawExtension{Raw: []byte(`{"kind":"UpdateOptions","apiVersion":"meta.k8s.io/v1"}`)},
	}}
}

// mutated is the namespace of the request after the patch of the response.
func mutated(t *testing.T, req admission.Request, resp admission.Response) *corev1.Namespace {
	t.Helper()
	object := req.Object.Raw
	if len(resp.Patches) > 0 {
		raw, err := json.Marshal(resp.Patches)
		require.NoError(t, err)
		patch, err := jsonpatch.DecodePatch(raw)
		require.NoError(t, err)
		object, err = patch.Apply(object)
		require.NoError(t, err)
	}
	got := new(corev1.Namespace)
	require.NoError(t, json.Unmarshal(object, got))
	return got
}

// A Namespace manifest written as a whole leaves out the keys of the module; the webhook puts the stored
// values back, the keep annotation among them, and leaves the rest of the request as it is.
func TestMutator(t *testing.T) {
	projectLabels := map[string]string{
		"heritage":                               "multitenancy-manager",
		"projects.deckhouse.io/project":          "team",
		"projects.deckhouse.io/project-template": "default",
		"security.deckhouse.io/pod-policy":       "baseline",
		"app.kubernetes.io/managed-by":           "Helm",
		"kubernetes.io/metadata.name":            "team",
		"team":                                   "a",
	}
	projectAnnotations := map[string]string{
		"helm.sh/resource-policy":                     "keep",
		"scheduler.alpha.kubernetes.io/node-selector": "role=app",
		"meta.helm.sh/release-name":                   "team",
		"note":                                        "x",
	}
	with := func(base map[string]string, extra map[string]string) map[string]string {
		out := map[string]string{}
		for k, v := range base {
			out[k] = v
		}
		for k, v := range extra {
			out[k] = v
		}
		return out
	}
	// The namespace of a project whose release holds it: the Helm ownership metadata is a key of the
	// module, keep is not.
	moduleLabels := func(base map[string]string) map[string]string {
		out := with(base, nil)
		delete(out, "team")
		return out
	}
	moduleAnnotations := func(base map[string]string) map[string]string {
		out := with(base, nil)
		delete(out, "note")
		delete(out, "helm.sh/resource-policy")
		return out
	}
	// The main namespace of a project outside its release: the Helm ownership metadata is its creator's,
	// keep is a key of the module.
	outsideLabels := with(projectLabels, map[string]string{"projects.deckhouse.io/namespace-outside-release": "true"})
	outsideModuleLabels := func(base map[string]string) map[string]string {
		out := moduleLabels(base)
		delete(out, "app.kubernetes.io/managed-by")
		return out
	}
	outsideModuleAnnotations := func(base map[string]string) map[string]string {
		out := with(base, nil)
		delete(out, "note")
		delete(out, "meta.helm.sh/release-name")
		return out
	}
	adoptedLabels := with(outsideLabels, map[string]string{"projects.deckhouse.io/adopted": "true", "app.kubernetes.io/managed-by": "pulumi"})

	tests := []struct {
		name            string
		user            string
		old, new        *corev1.Namespace
		wantLabels      map[string]string
		wantAnnotations map[string]string
	}{
		{
			name:            "a replace without the module keys",
			user:            "alice",
			old:             namespaceObject(projectLabels, projectAnnotations),
			new:             namespaceObject(map[string]string{"team": "b"}, map[string]string{"note": "y"}),
			wantLabels:      with(moduleLabels(projectLabels), map[string]string{"team": "b"}),
			wantAnnotations: with(moduleAnnotations(projectAnnotations), map[string]string{"note": "y"}),
		},
		{
			name:            "a replace without labels and annotations at all",
			user:            "alice",
			old:             namespaceObject(projectLabels, projectAnnotations),
			new:             namespaceObject(nil, nil),
			wantLabels:      moduleLabels(projectLabels),
			wantAnnotations: moduleAnnotations(projectAnnotations),
		},
		{
			name:            "a replace of a namespace outside the release",
			user:            "alice",
			old:             namespaceObject(outsideLabels, projectAnnotations),
			new:             namespaceObject(nil, nil),
			wantLabels:      outsideModuleLabels(outsideLabels),
			wantAnnotations: outsideModuleAnnotations(projectAnnotations),
		},
		{
			name:            "a changed value gets the stored one",
			user:            "alice",
			old:             namespaceObject(outsideLabels, projectAnnotations),
			new:             namespaceObject(with(outsideLabels, map[string]string{"security.deckhouse.io/pod-policy": "privileged"}), with(projectAnnotations, map[string]string{"helm.sh/resource-policy": "delete"})),
			wantLabels:      outsideLabels,
			wantAnnotations: projectAnnotations,
		},
		{
			name:            "a key of the module set by hand goes",
			user:            "alice",
			old:             namespaceObject(projectLabels, projectAnnotations),
			new:             namespaceObject(with(projectLabels, map[string]string{"extended-monitoring.deckhouse.io/enabled": ""}), projectAnnotations),
			wantLabels:      projectLabels,
			wantAnnotations: projectAnnotations,
		},
		{
			name:            "the Helm ownership metadata of an adopted namespace is its creator's",
			user:            "alice",
			old:             namespaceObject(adoptedLabels, projectAnnotations),
			new:             namespaceObject(nil, nil),
			wantLabels:      outsideModuleLabels(adoptedLabels),
			wantAnnotations: outsideModuleAnnotations(projectAnnotations),
		},
		{
			name:            "a chart takes its keep off a namespace in the release",
			user:            "alice",
			old:             namespaceObject(projectLabels, projectAnnotations),
			new:             namespaceObject(projectLabels, moduleAnnotations(with(projectAnnotations, nil))),
			wantLabels:      projectLabels,
			wantAnnotations: moduleAnnotations(projectAnnotations),
		},
		{
			name:            "a namespace of no project",
			user:            "alice",
			old:             namespaceObject(map[string]string{"security.deckhouse.io/pod-policy": "baseline"}, map[string]string{"helm.sh/resource-policy": "keep"}),
			new:             namespaceObject(nil, nil),
			wantLabels:      nil,
			wantAnnotations: nil,
		},
		{
			name:            "the controller takes its keys off",
			user:            rolebinding.ControllerServiceAccount,
			old:             namespaceObject(projectLabels, projectAnnotations),
			new:             namespaceObject(nil, nil),
			wantLabels:      nil,
			wantAnnotations: nil,
		},
		{
			name:       "the foreign heritage label stays editable",
			user:       "alice",
			old:        namespaceObject(map[string]string{"heritage": "custom", "projects.deckhouse.io/project": "team", "projects.deckhouse.io/managed-through-namespace": "true"}, nil),
			new:        namespaceObject(map[string]string{"heritage": "other"}, nil),
			wantLabels: map[string]string{"heritage": "other", "projects.deckhouse.io/project": "team", "projects.deckhouse.io/managed-through-namespace": "true"},
		},
		{
			name: "the main namespace outside the release without heritage keeps its marks and keep alone",
			user: "alice",
			old: namespaceObject(map[string]string{"projects.deckhouse.io/project": "team", "projects.deckhouse.io/namespace-outside-release": "true", "security.deckhouse.io/pod-policy": "baseline"},
				map[string]string{"helm.sh/resource-policy": "keep", "scheduler.alpha.kubernetes.io/node-selector": "role=app"}),
			new:             namespaceObject(nil, nil),
			wantLabels:      map[string]string{"projects.deckhouse.io/namespace-outside-release": "true"},
			wantAnnotations: map[string]string{"helm.sh/resource-policy": "keep"},
		},
		{
			name:            "an additional namespace without heritage is left alone",
			user:            "alice",
			old:             namespaceObject(map[string]string{"projects.deckhouse.io/project": "team"}, map[string]string{"helm.sh/resource-policy": "keep"}),
			new:             namespaceObject(nil, nil),
			wantLabels:      nil,
			wantAnnotations: nil,
		},
		{
			name:            "a namespace of a project that is gone is its own",
			user:            "alice",
			old:             namespaceObject(with(outsideLabels, map[string]string{"projects.deckhouse.io/orphaned": "lost"}), projectAnnotations),
			new:             namespaceObject(map[string]string{"team": "a"}, nil),
			wantLabels:      map[string]string{"team": "a"},
			wantAnnotations: nil,
		},
		{
			name:            "keep other than keep is not put back",
			user:            "alice",
			old:             namespaceObject(outsideLabels, map[string]string{"helm.sh/resource-policy": "delete"}),
			new:             namespaceObject(outsideLabels, nil),
			wantLabels:      outsideLabels,
			wantAnnotations: nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := update(t, tt.user, tt.old, tt.new)
			resp := mutator{}.Handle(context.Background(), req)
			require.True(t, resp.Allowed, "%v", resp.Result)
			got := mutated(t, req, resp)
			assert.Equal(t, tt.wantLabels, got.Labels)
			assert.Equal(t, tt.wantAnnotations, got.Annotations)
		})
	}

	t.Run("protect the mode without module heritage", func(t *testing.T) {
		const key = "projects.deckhouse.io/managed-through-namespace"
		labels := map[string]string{"projects.deckhouse.io/project": "team", "projects.deckhouse.io/namespace-outside-release": "true", key: "true", "heritage": "external"}
		req := update(t, "alice", namespaceObject(labels, nil), namespaceObject(map[string]string{"heritage": "changed"}, nil))
		response := mutator{}.Handle(t.Context(), req)
		require.True(t, response.Allowed)
		require.Contains(t, response.Warnings, key+" is managed by multitenancy-manager; the change was dropped")
		got := mutated(t, req, response)
		require.Equal(t, "true", got.Labels[key])
		require.Equal(t, "changed", got.Labels["heritage"])
	})
	// The API server hands a patch to a mutating webhook as the whole object, with UpdateOptions: a
	// kubectl label that removes a key of the module goes through, the key stays, and the user is told.
	t.Run("a patch that removes a key warns about it", func(t *testing.T) {
		old := namespaceObject(projectLabels, projectAnnotations)
		removed := with(projectLabels, nil)
		delete(removed, "projects.deckhouse.io/project")
		req := update(t, "alice", old, namespaceObject(removed, projectAnnotations))
		resp := mutator{}.Handle(context.Background(), req)
		require.True(t, resp.Allowed)
		assert.Equal(t, "team", mutated(t, req, resp).Labels["projects.deckhouse.io/project"])
		assert.Equal(t, []string{"projects.deckhouse.io/project is managed by multitenancy-manager; the change was dropped"}, resp.Warnings)
	})

	t.Run("a replace warns about every key it left out", func(t *testing.T) {
		req := update(t, "alice", namespaceObject(outsideLabels, projectAnnotations), namespaceObject(nil, nil))
		resp := mutator{}.Handle(context.Background(), req)
		require.True(t, resp.Allowed)
		assert.Contains(t, resp.Warnings, "heritage is managed by multitenancy-manager; the change was dropped")
		assert.Contains(t, resp.Warnings, "helm.sh/resource-policy is managed by multitenancy-manager; the change was dropped")
		assert.NotContains(t, resp.Warnings, "app.kubernetes.io/managed-by is managed by multitenancy-manager; the change was dropped")
	})

	// A replace of an adopted namespace without any label (kubectl replace, Argo CD with Replace=true) gets
	// every key of the module back, and the response warns about each of them, the project label and the
	// template label among them: none comes back silently.
	t.Run("a replace of an adopted namespace warns about each key it puts back", func(t *testing.T) {
		adopted := with(outsideLabels, map[string]string{"projects.deckhouse.io/adopted": "true", "app.kubernetes.io/managed-by": "pulumi"})
		annotations := with(projectAnnotations, map[string]string{"projects.deckhouse.io/template-labels": "{}"})
		req := update(t, "alice", namespaceObject(adopted, annotations), namespaceObject(nil, nil))
		resp := mutator{}.Handle(context.Background(), req)
		require.True(t, resp.Allowed)
		got := mutated(t, req, resp)
		var want []string
		for key := range got.Labels {
			want = append(want, validate.RevertedKeyWarning(key))
		}
		for key := range got.Annotations {
			want = append(want, validate.RevertedKeyWarning(key))
		}
		assert.ElementsMatch(t, want, resp.Warnings, "one warning for each key put back, and for nothing else")
		for _, key := range []string{"heritage", "projects.deckhouse.io/project", "projects.deckhouse.io/project-template", "projects.deckhouse.io/adopted"} {
			assert.Contains(t, got.Labels, key)
		}
	})

	t.Run("an edit of a key of nobody warns about nothing", func(t *testing.T) {
		req := update(t, "alice", namespaceObject(projectLabels, projectAnnotations), namespaceObject(with(projectLabels, map[string]string{"team": "b"}), projectAnnotations))
		resp := mutator{}.Handle(context.Background(), req)
		require.True(t, resp.Allowed)
		assert.Empty(t, resp.Patches)
		assert.Empty(t, resp.Warnings)
	})

	// On the namespace of a project managed through it the template parameters are the namespace's own: a
	// replace that leaves one out removes it. The other keys of the module, the mode label among them,
	// come back.
	t.Run("a namespace managed through itself", func(t *testing.T) {
		old := namespaceObject(with(outsideLabels, map[string]string{"projects.deckhouse.io/managed-through-namespace": "true"}), projectAnnotations)
		req := update(t, "alice", old, namespaceObject(nil, nil))
		resp := mutator{}.Handle(context.Background(), req)
		require.True(t, resp.Allowed)
		got := mutated(t, req, resp)
		assert.Equal(t, "true", got.Labels["projects.deckhouse.io/managed-through-namespace"])
		assert.Equal(t, "team", got.Labels["projects.deckhouse.io/project"])
		assert.NotContains(t, got.Labels, "security.deckhouse.io/pod-policy", "the pod policy left out of the replace is removed")
		assert.NotContains(t, got.Annotations, "scheduler.alpha.kubernetes.io/node-selector")
		assert.NotContains(t, got.Annotations, "helm.sh/resource-policy", "the owner can remove its own keep in Namespace mode")
	})

	t.Run("a create", func(t *testing.T) {
		raw, err := json.Marshal(namespaceObject(nil, nil))
		require.NoError(t, err)
		resp := mutator{}.Handle(context.Background(), admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
			Operation: admissionv1.Create,
			UserInfo:  authnv1.UserInfo{Username: "alice"},
			Object:    runtime.RawExtension{Raw: raw},
		}})
		assert.True(t, resp.Allowed)
		assert.Empty(t, resp.Patches)
	})

	t.Run("a field the Namespace type does not know stays", func(t *testing.T) {
		req := update(t, "alice", namespaceObject(projectLabels, projectAnnotations), namespaceObject(nil, nil))
		var object map[string]any
		require.NoError(t, json.Unmarshal(req.Object.Raw, &object))
		object["futureField"] = "x"
		raw, err := json.Marshal(object)
		require.NoError(t, err)
		req.Object.Raw = raw

		resp := mutator{}.Handle(context.Background(), req)
		require.True(t, resp.Allowed)
		patch, err := json.Marshal(resp.Patches)
		require.NoError(t, err)
		decoded, err := jsonpatch.DecodePatch(patch)
		require.NoError(t, err)
		out, err := decoded.Apply(req.Object.Raw)
		require.NoError(t, err)
		var got map[string]any
		require.NoError(t, json.Unmarshal(out, &got))
		assert.Equal(t, "x", got["futureField"])
	})
}
