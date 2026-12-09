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

package helm

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestForeignRelease_SameNameInUserNamespaceIsForeign(t *testing.T) {
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name: "foo",
		Annotations: map[string]string{
			ResourceAnnotationReleaseName:      "foo",
			ResourceAnnotationReleaseNamespace: "foo",
		},
	}}
	assert.Equal(t, "foo/foo", ForeignRelease(ns, "foo"))
}

func TestForeignRelease_OurStorageNamespaceIsOurs(t *testing.T) {
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name: "foo",
		Annotations: map[string]string{
			ResourceAnnotationReleaseName:      "foo",
			ResourceAnnotationReleaseNamespace: ReleaseStorageNamespace,
		},
	}}
	assert.Empty(t, ForeignRelease(ns, "foo"))
}

func TestForeignRelease_EmptyNamespaceStampIsOurs(t *testing.T) {
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name:        "foo",
		Annotations: map[string]string{ResourceAnnotationReleaseName: "foo"},
	}}
	assert.Empty(t, ForeignRelease(ns, "foo"))
}

func TestForeignRelease_LongNameOldStampIsOurs(t *testing.T) {
	name := "t-mtm61-" + strings.Repeat("x", 53)
	require.Equal(t, 61, len(name))
	rel := ReleaseName(name)
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name:        name,
		Annotations: map[string]string{ResourceAnnotationReleaseName: name},
	}}
	assert.Empty(t, ForeignRelease(ns, rel))
}

// HasOwnReleaseStamp tells the stamp an earlier version put on the namespace of a project from Helm
// ownership metadata of somebody else, which differs in any of the three keys.
func TestHasOwnReleaseStamp(t *testing.T) {
	stamp := func(managedBy, name string, namespace *string) *corev1.Namespace {
		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "proj",
			Labels:      map[string]string{ResourceLabelManagedBy: managedBy},
			Annotations: map[string]string{ResourceAnnotationReleaseName: name}}}
		if namespace != nil {
			ns.Annotations[ResourceAnnotationReleaseNamespace] = *namespace
		}
		return ns
	}
	empty, other := "", "apps"
	tests := []struct {
		name     string
		ns       *corev1.Namespace
		expected bool
	}{
		{name: "the stamp of the release", ns: stamp(ManagedByHelm, "proj", &empty), expected: true},
		{name: "another manager", ns: stamp("pulumi", "proj", &empty)},
		{name: "another release", ns: stamp(ManagedByHelm, "app", &empty)},
		{name: "a release namespace", ns: stamp(ManagedByHelm, "proj", &other)},
		{name: "no release namespace", ns: stamp(ManagedByHelm, "proj", nil)},
		{name: "no namespace"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, HasOwnReleaseStamp(tt.ns, "proj"))
		})
	}

	ns := stamp(ManagedByHelm, "proj", &empty)
	ns.Labels["team"] = "a"
	RemoveReleaseStamp(ns)
	assert.Equal(t, map[string]string{"team": "a"}, ns.Labels)
	assert.Empty(t, ns.Annotations)
}
