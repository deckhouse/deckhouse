/*
Copyright 2024 Flant JSC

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
	"context"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	kubefake "helm.sh/helm/v3/pkg/kube/fake"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

type keptNamespaceRESTGetter struct {
	staticRESTClientGetter
	mapper meta.RESTMapper
}

func (g keptNamespaceRESTGetter) ToRESTMapper() (meta.RESTMapper, error) { return g.mapper, nil }

func keptNamespaceReleaseClient(t *testing.T) *Client {
	t.Helper()
	c := newReleaseClient(t)
	mapper := meta.NewDefaultRESTMapper(nil)
	for _, kind := range []string{"ConfigMap", "Secret", "ResourceQuota"} {
		mapper.Add(schema.GroupVersionKind{Version: "v1", Kind: kind}, meta.RESTScopeNamespace)
	}
	mapper.Add(schema.GroupVersionKind{Group: "networking.k8s.io", Version: "v1", Kind: "NetworkPolicy"}, meta.RESTScopeNamespace)
	mapper.Add(schema.GroupVersionKind{Group: "rbac.authorization.k8s.io", Version: "v1", Kind: "ClusterRole"}, meta.RESTScopeRoot)
	c.conf.RESTClientGetter = keptNamespaceRESTGetter{staticRESTClientGetter: c.conf.RESTClientGetter.(staticRESTClientGetter), mapper: mapper}
	return c
}

func TestForgetKeptNamespaceObjects_Uninstall(t *testing.T) {
	ctx := context.Background()
	c := keptNamespaceReleaseClient(t)
	recorder := &buildRecorder{PrintingKubeClient: &kubefake.PrintingKubeClient{Out: io.Discard}}
	c.conf.KubeClient = recorder
	const manifest = `apiVersion: v1
kind: Namespace
metadata: {name: proj}
---
apiVersion: v1
kind: ConfigMap
metadata: {name: settings, namespace: proj}
---
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: {name: isolation, namespace: proj-db}
---
apiVersion: v1
kind: ResourceQuota
metadata: {name: quotas, namespace: proj-logs}
---
apiVersion: v1
kind: Secret
metadata: {name: credentials, namespace: proj-db}
---
apiVersion: v1
kind: Secret
metadata: {name: credentials, namespace: proj-db-copy, labels: {projects.deckhouse.io/project: other}}
---
apiVersion: v1
kind: Secret
metadata: {name: credentials, namespace: recreated, labels: {projects.deckhouse.io/project: proj}}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: {name: cluster-access, namespace: proj-db, labels: {projects.deckhouse.io/project: proj}}
`
	require.NoError(t, c.conf.Releases.Create(helmTextRelease(manifest)))
	other := helmTextRelease(manifest)
	other.Name = "other"
	require.NoError(t, c.conf.Releases.Create(other))
	kept := map[string]struct{}{"proj": {}, "proj-db": {}, "proj-logs": {}}
	for range 2 {
		require.NoError(t, c.ForgetKeptNamespaceObjects(ctx, "proj", kept))
	}
	require.NoError(t, c.Delete(ctx, "proj"))
	deleted := strings.Join(recorder.built, "\n")
	for _, gone := range []string{"kind: Namespace", "name: settings", "name: isolation", "name: quotas", "namespace: recreated"} {
		require.NotContains(t, deleted, gone)
	}
	require.NotContains(t, deleted, "name: credentials, namespace: proj-db}")
	require.Contains(t, deleted, "name: credentials, namespace: proj-db-copy")
	require.Contains(t, deleted, "name: cluster-access")
	stored, err := c.conf.Releases.Get("other", other.Version)
	require.NoError(t, err)
	require.Equal(t, manifest, stored.Manifest)
}

func TestForgetKeptNamespaceObjects_UnknownScopeLeavesRevisionUntouched(t *testing.T) {
	c := keptNamespaceReleaseClient(t)
	const manifest = "apiVersion: v1\nkind: Secret\nmetadata: {name: known, namespace: proj}\n---\napiVersion: example.org/v1\nkind: Unknown\nmetadata: {name: other, namespace: proj}\n"
	r := helmTextRelease(manifest)
	require.NoError(t, c.conf.Releases.Create(r))
	require.Error(t, c.ForgetKeptNamespaceObjects(context.Background(), "proj", map[string]struct{}{"proj": {}}))
	stored, err := c.conf.Releases.Get("proj", r.Version)
	require.NoError(t, err)
	require.Equal(t, manifest, stored.Manifest)
}
