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

package manifests

import (
	"testing"

	"github.com/stretchr/testify/require"
	apiv1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

func TestDeckhouseBootstrapReadiness(t *testing.T) {
	t.Setenv("DHCTL_TEST", "yes")
	deployment, err := DeckhouseDeployment(DeckhouseDeploymentParams{
		Registry: "registry.example.com/deckhouse:main",
	})
	require.NoError(t, err)

	pod := deployment.Spec.Template.Spec
	require.True(t, pod.HostNetwork)
	require.Len(t, pod.Containers, 1)
	deckhouse := pod.Containers[0]
	require.Equal(t, "deckhouse", deckhouse.Name)

	env := make(map[string]apiv1.EnvVar, len(deckhouse.Env))
	for _, entry := range deckhouse.Env {
		env[entry.Name] = entry
	}
	require.Equal(t, "127.0.0.1", env["ADDON_OPERATOR_LISTEN_ADDRESS"].Value)
	require.Nil(t, env["ADDON_OPERATOR_LISTEN_ADDRESS"].ValueFrom)
	require.Equal(t, "4222", env["ADDON_OPERATOR_LISTEN_PORT"].Value)
	require.NotContains(t, env, "DECKHOUSE_ENABLE_PROTECTED_CONTROLLER_API")

	podIP := env["DECKHOUSE_POD_IP"]
	require.Empty(t, podIP.Value)
	require.NotNil(t, podIP.ValueFrom)
	require.NotNil(t, podIP.ValueFrom.FieldRef)
	require.Equal(t, "status.podIP", podIP.ValueFrom.FieldRef.FieldPath)

	require.NotNil(t, deckhouse.ReadinessProbe)
	probe := deckhouse.ReadinessProbe.HTTPGet
	require.NotNil(t, probe)
	require.Equal(t, "127.0.0.1", probe.Host)
	require.Equal(t, "/readyz", probe.Path)
	require.Equal(t, intstr.FromInt(4222), probe.Port)
	require.Equal(t, apiv1.URISchemeHTTP, probe.Scheme)

	for _, volume := range pod.Volumes {
		if volume.ConfigMap != nil {
			require.NotEqual(t, "kube-rbac-proxy-ca.crt", volume.ConfigMap.Name)
		}
		if volume.Secret != nil {
			require.NotEqual(t, "deckhouse-rbac-proxy-tls", volume.Secret.SecretName)
		}
	}
}
