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

package main

import (
	"github.com/stretchr/testify/require"
	admission "k8s.io/api/admissionregistration/v1"
	rbac "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"testing"
)

func TestRetireOnlyAfterBothRoutesMove(t *testing.T) {
	scheme, err := newScheme()
	require.NoError(t, err)
	ctx := t.Context()
	role := &rbac.ClusterRole{ObjectMeta: meta.ObjectMeta{Name: grantRole, UID: "active", Annotations: map[string]string{"helm.sh/resource-policy": "keep"}}}
	proxy := &rbac.ClusterRoleBinding{ObjectMeta: meta.ObjectMeta{Name: grantRole + "-proxy"}}
	route := func(name string) admission.WebhookClientConfig {
		return admission.WebhookClientConfig{Service: &admission.ServiceReference{Name: name, Namespace: "d8-multitenancy-manager"}, CABundle: []byte("ca")}
	}
	const dedicated = "multitenancy-manager-grant-admission"
	mut := &admission.MutatingWebhookConfiguration{ObjectMeta: meta.ObjectMeta{Name: "cluster-objects-grants-defaulting"}, Webhooks: []admission.MutatingWebhook{{ClientConfig: route(controllerName)}}}
	val := &admission.ValidatingWebhookConfiguration{ObjectMeta: meta.ObjectMeta{Name: "cluster-objects-grants-validator"}, Webhooks: []admission.ValidatingWebhook{{ClientConfig: route(controllerName)}}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(role, proxy, mut, val).Build()
	check := func(expected bool) {
		t.Helper()
		ready, err := canRetireGrants(ctx, c)
		require.NoError(t, err)
		require.Equal(t, expected, ready)
	}
	check(false)
	require.NoError(t, c.Delete(ctx, proxy))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(val), val))
	val.Webhooks[0].ClientConfig = route(dedicated)
	require.NoError(t, c.Update(ctx, val))
	check(false)
	require.NoError(t, retireGrantRole(ctx, c, "active"))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(role), role))
	val.Webhooks[0].ClientConfig = route(controllerName)
	require.NoError(t, c.Update(ctx, val))
	check(true)
	require.NoError(t, retireGrantRole(ctx, c, "stale"))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(role), role))
	require.NoError(t, retireGrantRole(ctx, c, "active"))
	require.True(t, apierrors.IsNotFound(c.Get(ctx, client.ObjectKeyFromObject(role), role)))
}
