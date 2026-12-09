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
	"errors"
	"testing"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

// The namespace create succeeded but Helm never recorded a new revision. A fresh
// manager must restore even if the cached release is deployed with the current hash.
func TestNamespaceRestoreRetriesAfterHelmFailsBeforeRecording(t *testing.T) {
	ctx := context.Background()
	project := outsideReleaseProject()
	m, c, _ := adoptedProjectManager(t, "original", project)
	namespaces := k8sfake.NewClientset().CoreV1().Namespaces()
	m.client = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{Create: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
		if ns, ok := obj.(*corev1.Namespace); ok {
			options := (&client.CreateOptions{}).ApplyOptions(opts)
			created, err := namespaces.Create(ctx, ns.DeepCopy(), metav1.CreateOptions{FieldManager: options.FieldManager})
			if err != nil {
				return err
			}
			ns.ManagedFields = created.ManagedFields
		}
		return cl.Create(ctx, obj, opts...)
	}})
	fh := &fakeHelmClient{upgradeErr: errors.New("release write interrupted")}
	m.helmClient = fh
	_, err := m.upgradeResources(ctx, project, structuredTemplate())
	require.ErrorIs(t, err, fh.upgradeErr)
	restarted := New(c, fh, logr.Discard())
	fh.upgradeErr = nil
	_, err = restarted.upgradeResources(ctx, project, structuredTemplate())
	require.NoError(t, err)
	require.Equal(t, []bool{true, true}, fh.reapplies)
}
