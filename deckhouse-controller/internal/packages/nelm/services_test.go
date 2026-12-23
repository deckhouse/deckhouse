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

package nelm

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	klient "github.com/flant/kube-client/client"
	"github.com/stretchr/testify/require"
	"github.com/werf/nelm/v2/pkg/resource/spec"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	discoveryfake "k8s.io/client-go/discovery/fake"
	"k8s.io/client-go/dynamic/fake"
	ktesting "k8s.io/client-go/testing"
	"sigs.k8s.io/yaml"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/app"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/resourcesize"
)

const serviceManifest = `apiVersion: managed-services.deckhouse.io/v1alpha2
kind: Postgres
metadata: {name: db, namespace: shop}
spec:
  instance:
    persistentVolumeClaim: {size: %s}
`

func TestRenderedServices(t *testing.T) {
	requests := []resourcesize.Request{{Kind: "Postgres", Name: "db"}}
	db := fmt.Sprintf(serviceManifest, "1Gi")
	others := strings.Replace(db, "shop", "other", 1) + "---\n" + strings.Replace(db, "managed-services", "other", 1)
	_, err := renderedServices("shop", others, requests)
	require.ErrorContains(t, err, "Postgres 'db'")
	services, err := renderedServices("shop", others+"---\n"+db, requests)
	require.NoError(t, err)
	require.Len(t, services, 1)
	_, err = renderedServices("shop", db+"---\n"+db, requests)
	require.ErrorContains(t, err, "found 2")
}

func TestServiceDiskFloor(t *testing.T) {
	t.Setenv(app.EnvEnableResourceRequests, "true")
	gvr := schema.GroupVersionResource{Group: resourcesize.ServiceGroup, Version: "v1alpha2", Resource: "postgreses"}
	client := klient.NewFake(nil)
	client.Discovery().(*discoveryfake.FakeDiscovery).Resources = []*metav1.APIResourceList{{
		GroupVersion: gvr.GroupVersion().String(), APIResources: []metav1.APIResource{{Kind: "Postgres", Name: gvr.Resource, Verbs: metav1.Verbs{"get"}}},
	}}
	s := Service{kube: client}
	pkg := fakeApplication{namespace: "shop"}
	patches := func(size string) ([]spec.Patch, error) {
		return s.serviceDiskPatches(t.Context(), "shop", pkg, fmt.Sprintf(serviceManifest, size))
	}
	initial, err := patches("20Gi")
	require.NoError(t, err)
	require.Empty(t, initial)
	services, err := renderedServices("shop", fmt.Sprintf(serviceManifest, "1Gi"), nil)
	require.NoError(t, err)
	_, err = client.Dynamic().Resource(gvr).Namespace("shop").Create(t.Context(), services[0], metav1.CreateOptions{})
	require.NoError(t, err)
	for _, size := range []string{"1024Mi", "2Gi"} {
		result, err := patches(size)
		require.NoError(t, err)
		require.Empty(t, result)
	}
	// No requests remain, but the live size still wins over the package default.
	result, err := patches("512Mi")
	require.NoError(t, err)
	require.Len(t, result, 1)
	require.Contains(t, result[0].Patch, "1Gi")
	require.NoError(t, unstructured.SetNestedField(services[0].Object, "invalid", "spec", "instance", "persistentVolumeClaim", "size"))
	_, err = client.Dynamic().Resource(gvr).Namespace("shop").Update(t.Context(), services[0], metav1.UpdateOptions{})
	require.NoError(t, err)
	_, err = patches("512Mi")
	require.ErrorContains(t, err, "current disk")
	_, err = patches("bad")
	require.ErrorContains(t, err, "rendered disk")
	client.Dynamic().(*fake.FakeDynamicClient).PrependReactor("get", "*", func(ktesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("access denied")
	})
	_, err = patches("512Mi")
	require.ErrorContains(t, err, "access denied")
	t.Setenv(app.EnvEnableResourceRequests, "false")
	result, err = patches("512Mi")
	require.NoError(t, err)
	require.Empty(t, result)
}

type sizedApplication struct {
	fakeApplication
	requests []resourcesize.Request
}

func (a sizedApplication) GetResourceRequests() []resourcesize.Request { return a.requests }

func TestServiceRenderPatches(t *testing.T) {
	t.Setenv(app.EnvEnableResourceRequests, "true")
	pkg := sizedApplication{fakeApplication: fakeApplication{namespace: "shop"}, requests: []resourcesize.Request{
		{Kind: "Postgres", Name: "db", Service: &resourcesize.ServiceResources{Storage: "50Gi", CoreFraction: "0%"}},
	}}
	patches, err := renderPatches("shop", pkg)
	require.NoError(t, err)
	render := func(patches []spec.Patch) string {
		compiled, err := spec.CompilePatches(patches)
		require.NoError(t, err)
		obj, err := spec.NewResourceSpecFromManifest(t.Context(), fmt.Sprintf(serviceManifest, "20Gi"), "shop", spec.ResourceSpecOptions{})
		require.NoError(t, err)
		objects, err := spec.BuildRenderPatchedResourceSpecs(t.Context(), "shop", []*spec.ResourceSpec{obj}, compiled)
		require.NoError(t, err)
		raw, err := yaml.Marshal(objects[0].Unstruct)
		require.NoError(t, err)
		return string(raw)
	}
	rendered := render(patches)
	require.Contains(t, rendered, "50Gi")
	report, fallbacks, err := meetAutoscalers(pkg.requests, rendered)
	require.NoError(t, err)
	require.Empty(t, report)
	require.Empty(t, fallbacks)
	corrections, err := resourcesize.Patches("shop", []resourcesize.Request{
		{Kind: "Postgres", Name: "db", Service: &resourcesize.ServiceResources{Storage: "100Gi"}},
	})
	require.NoError(t, err)
	final := render(append(patches, corrections...))
	require.Contains(t, final, "100Gi")
	require.Contains(t, final, "0%")
	t.Setenv(app.EnvEnableResourceRequests, "false")
	patches, err = renderPatches("shop", pkg)
	require.NoError(t, err)
	require.Contains(t, render(patches), "20Gi")
}
