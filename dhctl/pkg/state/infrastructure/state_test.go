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

package infrastructure

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	fakecorev1 "k8s.io/client-go/kubernetes/typed/core/v1/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/deckhouse/deckhouse/dhctl/pkg/global"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/actions/manifests"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/client"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/kubeerrors"
)

func TestSaveMasterNodeInfrastructureStateRetriesWhenAdmissionIsNotReady(t *testing.T) {
	const node = "master-2"
	ctx := kubeerrors.WithAuthMode(t.Context(), kubeerrors.AuthModeOwnCredentials)
	kubeCl := client.NewFakeKubernetesClient()
	core := kubeCl.CoreV1().(*fakecorev1.FakeCoreV1)
	attempts := make(map[string]int)
	core.PrependReactor("create", "secrets", func(action k8stesting.Action) (bool, runtime.Object, error) {
		name := action.(k8stesting.CreateAction).GetObject().(*corev1.Secret).Name
		attempts[name]++
		if attempts[name] == 1 {
			return true, nil, apierrors.NewForbidden(action.GetResource().GroupResource(), name, errors.New("not yet ready to handle request"))
		}
		return false, nil, nil
	})

	state := []byte(`{"version":4}`)
	devicePath := []byte("/dev/vdb")
	require.NoError(t, SaveMasterNodeInfrastructureState(ctx, kubeCl, node, state, devicePath))

	secrets := core.Secrets(global.D8SystemNamespace)
	stateSecret, err := secrets.Get(ctx, manifests.SecretNameForNodeInfrastructureState(node), metav1.GetOptions{})
	require.NoError(t, err)
	require.Equal(t, state, stateSecret.Data["node-tf-state.json"])
	pathSecret, err := secrets.Get(ctx, "d8-masters-kubernetes-data-device-path", metav1.GetOptions{})
	require.NoError(t, err)
	require.Equal(t, devicePath, pathSecret.Data[node])
}
