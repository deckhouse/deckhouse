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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/event"

	"controller/apis/deckhouse.io/v1alpha2"
	"controller/apis/deckhouse.io/v1alpha3"
)

// A template that appears or changes wakes only the projects of the template that have not reconciled
// to its generation, from the cache, without a write.
func TestStaleTemplateProjects(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, v1alpha3.AddToScheme(scheme))
	project := func(name, template string, generation int64) *v1alpha3.Project {
		p := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{v1alpha3.ResourceLabelTemplate: template}}}
		p.Status.TemplateGeneration = generation
		return p
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		project("current", "default", 3),
		project("behind", "default", 2),
		project("never", "default", 0),
		project("other", "secure", 1),
	).Build()
	template := &v1alpha2.ProjectTemplate{ObjectMeta: metav1.ObjectMeta{Name: "default", Generation: 3}}

	assert.ElementsMatch(t, []string{"behind", "never"}, requestNames(staleTemplateProjects(context.Background(), c, template)))
}

// A start or a change of leader sees every template as created, and the projects reconcile from their
// own listing; only a change of the spec of a template, not of its status or metadata, wakes them again.
func TestTemplateChangePredicate(t *testing.T) {
	template := func(generation int64) client.Object {
		return &v1alpha2.ProjectTemplate{ObjectMeta: metav1.ObjectMeta{Name: "default", Generation: generation}}
	}
	p := templateChangePredicate{}
	assert.True(t, p.Create(event.CreateEvent{Object: template(1)}))
	assert.True(t, p.Update(event.UpdateEvent{ObjectOld: template(1), ObjectNew: template(2)}))
	assert.False(t, p.Update(event.UpdateEvent{ObjectOld: template(2), ObjectNew: template(2)}), "a status update")
	assert.False(t, p.Delete(event.DeleteEvent{Object: template(2)}))
}
