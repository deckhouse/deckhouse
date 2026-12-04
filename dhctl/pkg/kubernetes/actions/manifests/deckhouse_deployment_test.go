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
	"time"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	apiv1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

func TestParameterizeDeckhouseDeployment(t *testing.T) {
	for deckhouseIndex, order := range []string{"deckhouse first", "proxy first"} {
		t.Run(order, func(t *testing.T) {
			for _, existingEnv := range []bool{false, true} {
				name := "append bootstrap env"
				if existingEnv {
					name = "preserve bootstrap env"
				}
				t.Run(name, func(t *testing.T) {
					input := deploymentWithProxy(deckhouseIndex)
					if existingEnv {
						input.Spec.Template.Spec.Containers[deckhouseIndex].Env = append(input.Spec.Template.Spec.Containers[deckhouseIndex].Env,
							apiv1.EnvVar{Name: deployTimeEnvVarName, Value: "2026-01-02T03:04:05Z"},
							apiv1.EnvVar{Name: deployServiceHostEnvVarName, Value: "192.0.2.1"},
							apiv1.EnvVar{Name: deployServicePortEnvVarName, Value: "443"},
						)
					}
					before := input.DeepCopy()
					params := DeckhouseDeploymentParams{KubeadmBootstrap: true}
					actual, err := ParameterizeDeckhouseDeployment(input, params)
					require.NoError(t, err)
					require.Equal(t, before, input)
					require.NotSame(t, input, actual)

					expected := before.DeepCopy()
					if !existingEnv {
						originalEnv := expected.Spec.Template.Spec.Containers[deckhouseIndex].Env
						actualEnv := actual.Spec.Template.Spec.Containers[deckhouseIndex].Env
						require.Len(t, actualEnv, len(originalEnv)+3)
						timestamp := actualEnv[len(originalEnv)].Value
						deployed, err := time.Parse(time.RFC3339, timestamp)
						require.NoError(t, err)
						require.WithinDuration(t, time.Now(), deployed, 5*time.Second)
						expected.Spec.Template.Spec.Containers[deckhouseIndex].Env = append(originalEnv,
							apiv1.EnvVar{Name: deployTimeEnvVarName, Value: timestamp},
							apiv1.EnvVar{
								Name: deployServiceHostEnvVarName,
								ValueFrom: &apiv1.EnvVarSource{
									FieldRef: &apiv1.ObjectFieldSelector{APIVersion: "v1", FieldPath: "status.hostIP"},
								},
							},
							apiv1.EnvVar{Name: deployServicePortEnvVarName, Value: "6443"},
						)
					}
					require.Equal(t, expected, actual)

					repeated, err := ParameterizeDeckhouseDeployment(actual, params)
					require.NoError(t, err)
					require.Equal(t, actual, repeated)

					actual.Spec.Template.Annotations["checksum/proxy-tls"] = "changed"
					actual.Spec.Template.Spec.Containers[1-deckhouseIndex].Args[0] = "changed"
					actual.Spec.Template.Spec.Containers[deckhouseIndex].Env[0].ValueFrom.FieldRef.FieldPath = "changed"
					require.Equal(t, before, input)
				})
			}
		})
	}
}

func TestParameterizeDeckhouseDeploymentExplicitTime(t *testing.T) {
	input := deploymentWithProxy(1)
	deployed := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
	actual, err := ParameterizeDeckhouseDeployment(input, DeckhouseDeploymentParams{
		DeployTime:       deployed,
		KubeadmBootstrap: true,
	})
	require.NoError(t, err)

	expected := input.DeepCopy()
	expected.Spec.Template.Spec.Containers[1].Env = append(expected.Spec.Template.Spec.Containers[1].Env,
		apiv1.EnvVar{Name: deployTimeEnvVarName, Value: deployed.Format(time.RFC3339)},
	)
	require.Equal(t, expected, actual)
}

func TestParameterizeDeckhouseDeploymentMissingContainer(t *testing.T) {
	proxyOnly := deploymentWithProxy(0)
	proxyOnly.Spec.Template.Spec.Containers = proxyOnly.Spec.Template.Spec.Containers[1:]
	for name, input := range map[string]*appsv1.Deployment{
		"proxy only": proxyOnly,
		"empty":      {},
		"nil":        nil,
	} {
		t.Run(name, func(t *testing.T) {
			before := input.DeepCopy()
			actual, err := ParameterizeDeckhouseDeployment(input, DeckhouseDeploymentParams{KubeadmBootstrap: true})
			require.ErrorContains(t, err, "deckhouse container is missing")
			require.Nil(t, actual)
			require.Equal(t, before, input)
		})
	}
}

func TestGetDeckhouseDeployTime(t *testing.T) {
	deployed := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
	for deckhouseIndex, order := range []string{"deckhouse first", "proxy first"} {
		t.Run(order, func(t *testing.T) {
			for _, tc := range []struct {
				name      string
				timestamp string
				expected  time.Time
			}{
				{name: "valid", timestamp: deployed.Format(time.RFC3339), expected: deployed},
				{name: "invalid", timestamp: "invalid"},
				{name: "missing"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					input := deploymentWithProxy(deckhouseIndex)
					if tc.timestamp != "" {
						input.Spec.Template.Spec.Containers[deckhouseIndex].Env = append(input.Spec.Template.Spec.Containers[deckhouseIndex].Env,
							apiv1.EnvVar{Name: deployTimeEnvVarName, Value: tc.timestamp},
						)
					}
					require.Equal(t, tc.expected, GetDeckhouseDeployTime(input))
				})
			}
		})
	}

	proxyOnly := deploymentWithProxy(0)
	proxyOnly.Spec.Template.Spec.Containers = proxyOnly.Spec.Template.Spec.Containers[1:]
	for name, input := range map[string]*appsv1.Deployment{
		"proxy only": proxyOnly,
		"empty":      {},
		"nil":        nil,
	} {
		t.Run(name, func(t *testing.T) {
			require.True(t, GetDeckhouseDeployTime(input).IsZero())
		})
	}
}

func deploymentWithProxy(deckhouseIndex int) *appsv1.Deployment {
	deckhouse := apiv1.Container{
		Name:    "deckhouse",
		Image:   "registry.example.com/deckhouse:main",
		Command: []string{"/usr/bin/deckhouse-controller", "start"},
		Env: []apiv1.EnvVar{
			{
				Name: "DECKHOUSE_POD_IP",
				ValueFrom: &apiv1.EnvVarSource{
					FieldRef: &apiv1.ObjectFieldSelector{APIVersion: "v1", FieldPath: "status.podIP"},
				},
			},
			{Name: "DECKHOUSE_ENABLE_PROTECTED_CONTROLLER_API", Value: "true"},
		},
		ReadinessProbe: &apiv1.Probe{
			ProbeHandler: apiv1.ProbeHandler{
				HTTPGet: &apiv1.HTTPGetAction{
					Path:   "/controller/readyz",
					Port:   intstr.FromInt(4204),
					Scheme: apiv1.URISchemeHTTPS,
				},
			},
		},
		VolumeMounts: []apiv1.VolumeMount{{Name: "proxy-ca", MountPath: "/etc/deckhouse/kube-rbac-proxy", ReadOnly: true}},
	}
	proxy := apiv1.Container{
		Name:  "kube-rbac-proxy",
		Image: "registry.example.com/kube-rbac-proxy:latest",
		Args:  []string{"--secure-listen-address=$(KUBE_RBAC_PROXY_LISTEN_ADDRESS):4204"},
		Env: []apiv1.EnvVar{
			{
				Name: "KUBE_RBAC_PROXY_LISTEN_ADDRESS",
				ValueFrom: &apiv1.EnvVarSource{
					FieldRef: &apiv1.ObjectFieldSelector{APIVersion: "v1", FieldPath: "status.podIP"},
				},
			},
			{Name: deployTimeEnvVarName, Value: "2025-12-01T00:00:00Z"},
		},
		LivenessProbe: &apiv1.Probe{
			ProbeHandler: apiv1.ProbeHandler{
				HTTPGet: &apiv1.HTTPGetAction{Path: "/livez", Port: intstr.FromInt(4204), Scheme: apiv1.URISchemeHTTPS},
			},
		},
		VolumeMounts:    []apiv1.VolumeMount{{Name: "proxy-tls", MountPath: "/etc/kube-rbac-proxy/tls", ReadOnly: true}},
		SecurityContext: &apiv1.SecurityContext{ReadOnlyRootFilesystem: new(true)},
	}
	containers := []apiv1.Container{deckhouse, proxy}
	if deckhouseIndex == 1 {
		containers = []apiv1.Container{proxy, deckhouse}
	}
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name: "deckhouse", Namespace: "d8-system", ResourceVersion: "42",
			Labels: map[string]string{"app": "deckhouse"},
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: new(int32(2)),
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "deckhouse"}},
			Template: apiv1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					Labels:      map[string]string{"app": "deckhouse"},
					Annotations: map[string]string{"checksum/proxy-tls": "original"},
				},
				Spec: apiv1.PodSpec{
					ServiceAccountName: "deckhouse",
					NodeSelector:       map[string]string{"node-role.kubernetes.io/control-plane": "", "zone": "one"},
					ImagePullSecrets:   []apiv1.LocalObjectReference{{Name: "deckhouse-registry"}},
					Tolerations:        []apiv1.Toleration{{Operator: apiv1.TolerationOpExists}},
					InitContainers:     []apiv1.Container{{Name: "init-downloaded-modules", Image: "registry.example.com/init:main"}},
					Containers:         containers,
					Volumes: []apiv1.Volume{
						{
							Name: "proxy-ca",
							VolumeSource: apiv1.VolumeSource{
								ConfigMap: &apiv1.ConfigMapVolumeSource{
									LocalObjectReference: apiv1.LocalObjectReference{Name: "kube-rbac-proxy-ca.crt"},
								},
							},
						},
						{
							Name: "proxy-tls",
							VolumeSource: apiv1.VolumeSource{
								Secret: &apiv1.SecretVolumeSource{SecretName: "deckhouse-kube-rbac-proxy-tls"},
							},
						},
					},
				},
			},
		},
	}
}
