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

package cloudprovider

import (
	"context"
	"errors"
	"testing"

	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type countingSecretReader struct {
	client.Reader
	gets int
}

func (r *countingSecretReader) Get(
	ctx context.Context,
	key client.ObjectKey,
	object client.Object,
	opts ...client.GetOption,
) error {
	r.gets++

	return r.Reader.Get(ctx, key, object, opts...)
}

func TestSecretReader_RejectsUntrustedNamespaceBeforeGet(t *testing.T) {
	reader := &countingSecretReader{Reader: providerSourceTestClient(t, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "any"},
	})}

	secret, err := (SecretReader{Reader: reader}).GetProviderSecret(t.Context(), "openstack", "kube-system", "any")

	require.ErrorContains(t, err, "InvalidReference")
	assert.Nil(t, secret)
	assert.Zero(t, reader.gets)
}

func TestSecretReaderRejectsEmptyNameBeforeGet(t *testing.T) {
	reader := &countingSecretReader{Reader: providerSourceTestClient(t)}

	secret, err := (SecretReader{Reader: reader}).GetProviderSecret(t.Context(), "openstack", "d8-cloud-provider-openstack", "")

	require.Error(t, err)
	assert.Nil(t, secret)
	assert.Zero(t, reader.gets)

	var reasonErr *ReasonError
	require.ErrorAs(t, err, &reasonErr)
	assert.Equal(t, v1alpha1.ReasonInvalidReference, reasonErr.Reason())
}

func TestSecretReaderRejectsInvalidNameBeforeGet(t *testing.T) {
	reader := &countingSecretReader{Reader: providerSourceTestClient(t)}

	secret, err := (SecretReader{Reader: reader}).GetProviderSecret(t.Context(), "openstack", "d8-cloud-provider-openstack", "bad/name")

	require.Error(t, err)
	assert.Nil(t, secret)
	assert.Zero(t, reader.gets)

	var reasonErr *ReasonError
	require.ErrorAs(t, err, &reasonErr)
	assert.Equal(t, v1alpha1.ReasonInvalidReference, reasonErr.Reason())
}

func TestSecretReaderClassifiesAPIErrors(t *testing.T) {
	for _, testCase := range []struct {
		name       string
		err        error
		wantReason string
	}{
		{name: "NotFound", err: apierrors.NewNotFound(corev1.Resource("secrets"), "parameters"), wantReason: v1alpha1.ReasonInvalidReference},
		{name: "Forbidden", err: apierrors.NewForbidden(corev1.Resource("secrets"), "parameters", nil), wantReason: v1alpha1.ReasonAccessDenied},
		{name: "InternalError", err: apierrors.NewInternalError(errors.New("server failed"))},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			reader := failingSecretReader{err: testCase.err}

			secret, err := (SecretReader{Reader: reader}).GetProviderSecret(t.Context(), "openstack", "d8-cloud-provider-openstack", "parameters")

			require.Error(t, err)
			assert.Nil(t, secret)
			require.ErrorIs(t, err, testCase.err)

			var reasonErr *ReasonError
			if testCase.wantReason == "" {
				require.NotErrorAs(t, err, &reasonErr)
				return
			}

			require.ErrorAs(t, err, &reasonErr)
			assert.Equal(t, testCase.wantReason, reasonErr.Reason())
		})
	}
}

type failingSecretReader struct {
	err error
}

func (r failingSecretReader) Get(context.Context, client.ObjectKey, client.Object, ...client.GetOption) error {
	return r.err
}

func (r failingSecretReader) List(context.Context, client.ObjectList, ...client.ListOption) error {
	return nil
}

func TestSecretReaderReadsOnlyTrustedProviderNamespaces(t *testing.T) {
	for _, namespace := range []string{"d8-cloud-provider-openstack", "d8-infra-provider-openstack"} {
		t.Run(namespace, func(t *testing.T) {
			reader := &countingSecretReader{Reader: providerSourceTestClient(t, &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "parameters"},
				Data:       map[string][]byte{"key": []byte("value")},
			})}

			secret, err := (SecretReader{Reader: reader}).GetProviderSecret(t.Context(), "openstack", namespace, "parameters")

			require.NoError(t, err)
			require.NotNil(t, secret)
			assert.Equal(t, "parameters", secret.Name)
			assert.Equal(t, 1, reader.gets)
		})
	}
}
