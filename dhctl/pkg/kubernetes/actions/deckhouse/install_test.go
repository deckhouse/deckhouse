// Copyright 2021 Flant JSC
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

package deckhouse

import (
	"fmt"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	apiv1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	fakecorev1 "k8s.io/client-go/kubernetes/typed/core/v1/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/deckhouse/deckhouse/go_lib/registry/models/bashible"

	"github.com/deckhouse/deckhouse/dhctl/pkg/config"
	registry_mocks "github.com/deckhouse/deckhouse/dhctl/pkg/config/registrymocks"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/actions/manifests"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/client"
)

func TestDeckhouseInstall(t *testing.T) {
	ctx := t.Context()
	err := os.Setenv("DHCTL_TEST", "yes")
	require.NoError(t, err)
	err = os.Setenv("DHCTL_TEST_VERSION_TAG", "1.54.1")
	require.NoError(t, err)
	defer func() {
		os.Unsetenv("DHCTL_TEST")
		os.Unsetenv("DHCTL_TEST_VERSION_TAG")
	}()

	fakeClient := client.NewFakeKubernetesClient()

	tests := []struct {
		name    string
		test    func() error
		wantErr bool
	}{
		{
			"Empty config",
			func() error {
				_, err := CreateDeckhouseManifests(ctx, fakeClient, &config.DeckhouseInstaller{
					Registry: registry_mocks.ConfigBuilder(
						registry_mocks.WithModeUnmanaged(),
						registry_mocks.WithLegacyMode(),
					),
				}, func() error {
					return nil
				})
				return err
			},
			false,
		},
		{
			"Double install",
			func() error {
				_, err := CreateDeckhouseManifests(ctx, fakeClient, &config.DeckhouseInstaller{
					Registry: registry_mocks.ConfigBuilder(
						registry_mocks.WithModeUnmanaged(),
						registry_mocks.WithLegacyMode(),
					),
				}, func() error {
					return nil
				})
				if err != nil {
					return err
				}
				_, err = CreateDeckhouseManifests(ctx, fakeClient, &config.DeckhouseInstaller{
					Registry: registry_mocks.ConfigBuilder(
						registry_mocks.WithModeUnmanaged(),
						registry_mocks.WithLegacyMode(),
					),
				}, func() error {
					return nil
				})
				return err
			},
			false,
		},
		{
			"With docker cfg",
			func() error {
				_, err := CreateDeckhouseManifests(ctx, fakeClient, &config.DeckhouseInstaller{
					Registry: registry_mocks.ConfigBuilder(
						registry_mocks.WithModeUnmanaged(),
						registry_mocks.WithLegacyMode(),
					),
				}, func() error {
					return nil
				})
				if err != nil {
					return err
				}
				s, err := fakeClient.CoreV1().Secrets("d8-system").Get(t.Context(), "deckhouse-registry", metav1.GetOptions{})
				if err != nil {
					return err
				}

				dockercfg := s.Data[".dockerconfigjson"]
				if string(dockercfg) == "" {
					return fmt.Errorf("empty dockercfg in deckhouse-registry secret")
				}
				return nil
			},
			false,
		},
		{
			"With bashible cfg",
			func() error {
				err := registry_mocks.CreatePKISecret(t.Context(), fakeClient)
				if err != nil {
					return err
				}

				_, err = CreateDeckhouseManifests(ctx, fakeClient, &config.DeckhouseInstaller{
					Registry: registry_mocks.ConfigBuilder(
						registry_mocks.WithModeUnmanaged(),
					),
				}, func() error {
					return nil
				})
				if err != nil {
					return err
				}
				s, err := fakeClient.CoreV1().Secrets("d8-system").Get(t.Context(), "registry-bashible-config", metav1.GetOptions{})
				if err != nil {
					return err
				}
				config := s.Data["config"]
				if string(config) == "" {
					return fmt.Errorf("empty config in registry-bashible-config secret")
				}
				if !bashible.WrittenByInstaller(s.Annotations, config) {
					return fmt.Errorf("registry-bashible-config is not marked as the installer's: %v", s.Annotations)
				}
				return nil
			},
			false,
		},
		{
			"Without bashible cfg",
			func() error {
				_, err := CreateDeckhouseManifests(ctx, fakeClient, &config.DeckhouseInstaller{
					Registry: registry_mocks.ConfigBuilder(
						registry_mocks.WithModeUnmanaged(),
						registry_mocks.WithLegacyMode(),
					),
				}, func() error {
					return nil
				})
				if err != nil {
					return err
				}
				_, err = fakeClient.CoreV1().Secrets("d8-system").Get(t.Context(), "registry-bashible-config", metav1.GetOptions{})
				if err != nil && !errors.IsNotFound(err) {
					return err
				}
				return nil
			},
			false,
		},
		{
			"With secrets",
			func() error {
				conf := config.DeckhouseInstaller{
					Registry: registry_mocks.ConfigBuilder(
						registry_mocks.WithModeUnmanaged(),
						registry_mocks.WithLegacyMode(),
					),
					ClusterConfig:         []byte(`test`),
					ProviderClusterConfig: []byte(`test`),
					InfrastructureState:   []byte(`test`),
				}
				_, err := CreateDeckhouseManifests(ctx, fakeClient, &conf, func() error {
					return nil
				})
				if err != nil {
					return err
				}
				return nil
			},
			false,
		},
	}

	for _, tc := range tests {
		fmt.Printf("Running test case: %s\n", tc.name)
		err := tc.test()

		if err != nil && !tc.wantErr {
			t.Errorf("%s: %v", tc.name, err)
		}

		if err == nil && tc.wantErr {
			t.Errorf("%s: expected error, didn't get one", tc.name)
		}
	}
}

func TestDeckhouseNamespaceTask(t *testing.T) {
	fakeClient := client.NewFakeKubernetesClient()
	task := getNSTask(fakeClient)

	err := task.CreateOrUpdate(t.Context())
	require.NoError(t, err)

	namespace, err := fakeClient.
		CoreV1().
		Namespaces().
		Get(t.Context(), "d8-system", metav1.GetOptions{})
	require.NoError(t, err)

	require.Equal(t, "deckhouse", namespace.Labels["heritage"])
	require.Equal(t, "", namespace.Labels["extended-monitoring.deckhouse.io/enabled"])
	require.Equal(t, "privileged", namespace.Labels["pod-security.kubernetes.io/enforce"])
	require.Equal(t, "latest", namespace.Labels["pod-security.kubernetes.io/enforce-version"])
}

func TestDeckhouseInstallWithDevBranch(t *testing.T) {
	ctx := t.Context()
	err := os.Setenv("DHCTL_TEST", "yes")
	require.NoError(t, err)
	err = os.Setenv("DHCTL_TEST_VERSION_TAG", "dev")
	require.NoError(t, err)
	defer func() {
		os.Unsetenv("DHCTL_TEST")
		os.Unsetenv("DHCTL_TEST_VERSION_TAG")
	}()

	fakeClient := client.NewFakeKubernetesClient()

	_, err = CreateDeckhouseManifests(ctx, fakeClient, &config.DeckhouseInstaller{
		Registry: registry_mocks.ConfigBuilder(
			registry_mocks.WithModeUnmanaged(),
			registry_mocks.WithLegacyMode(),
		),
		DevBranch: "pr1111",
	}, func() error {
		return nil
	})

	require.NoError(t, err)
}

func TestDeckhouseInstallWithModuleConfig(t *testing.T) {
	ctx := t.Context()
	err := os.Setenv("DHCTL_TEST", "yes")
	require.NoError(t, err)
	err = os.Setenv("DHCTL_TEST_VERSION_TAG", "dev")
	require.NoError(t, err)
	defer func() {
		os.Unsetenv("DHCTL_TEST")
		os.Unsetenv("DHCTL_TEST_VERSION_TAG")
	}()

	fakeClient := client.NewFakeKubernetesClientWithListGVR(map[schema.GroupVersionResource]string{
		config.ModuleConfigGVR: "ModuleConfigList",
	})

	mc1 := &config.ModuleConfig{}
	mc1.SetGroupVersionKind(schema.GroupVersionKind{
		Group:   config.ModuleConfigGroup,
		Version: config.ModuleConfigVersion,
		Kind:    config.ModuleConfigKind,
	})
	mc1.SetName("global")
	mc1.Spec.Enabled = new(true)
	mc1.Spec.Version = 1
	mc1.Spec.Settings = config.SettingsValues(map[string]any{
		"ha": true,
	})

	_, err = CreateDeckhouseManifests(ctx, fakeClient, &config.DeckhouseInstaller{
		Registry: registry_mocks.ConfigBuilder(
			registry_mocks.WithModeUnmanaged(),
			registry_mocks.WithLegacyMode(),
		),
		DevBranch:     "pr1111",
		ModuleConfigs: []*config.ModuleConfig{mc1},
	}, func() error {
		return nil
	})

	require.NoError(t, err)

	mc, err := fakeClient.Dynamic().Resource(config.ModuleConfigGVR).Get(t.Context(), "global", metav1.GetOptions{})
	require.NoError(t, err)

	require.NotNil(t, mc)

	// should be not found for unlock deckhouse queue
	_, err = fakeClient.CoreV1().ConfigMaps("d8-system").Get(t.Context(), "deckhouse-bootstrap-lock", metav1.GetOptions{})
	require.True(t, errors.IsNotFound(err))
}

func TestDeckhouseInstallWithModuleConfigs(t *testing.T) {
	ctx := t.Context()
	err := os.Setenv("DHCTL_TEST", "yes")
	require.NoError(t, err)
	err = os.Setenv("DHCTL_TEST_VERSION_TAG", "dev")
	require.NoError(t, err)
	defer func() {
		os.Unsetenv("DHCTL_TEST")
		os.Unsetenv("DHCTL_TEST_VERSION_TAG")
	}()

	fakeClient := client.NewFakeKubernetesClientWithListGVR(map[schema.GroupVersionResource]string{
		config.ModuleConfigGVR: "ModuleConfigList",
	})

	mc1 := &config.ModuleConfig{}
	mc1.SetGroupVersionKind(schema.GroupVersionKind{
		Group:   config.ModuleConfigGroup,
		Version: config.ModuleConfigVersion,
		Kind:    config.ModuleConfigKind,
	})
	mc1.SetName("global")
	mc1.Spec.Enabled = new(true)
	mc1.Spec.Version = 1
	mc1.Spec.Settings = config.SettingsValues(map[string]any{
		"ha": true,
	})

	mc2 := &config.ModuleConfig{}
	mc2.SetGroupVersionKind(schema.GroupVersionKind{
		Group:   config.ModuleConfigGroup,
		Version: config.ModuleConfigVersion,
		Kind:    config.ModuleConfigKind,
	})
	mc2.SetName("deckhouse")
	mc2.Spec.Enabled = new(true)
	mc2.Spec.Version = 1
	mc2.Spec.Settings = config.SettingsValues(map[string]any{
		"bundle": "Minimal",
	})

	_, err = CreateDeckhouseManifests(ctx, fakeClient, &config.DeckhouseInstaller{
		Registry: registry_mocks.ConfigBuilder(
			registry_mocks.WithModeUnmanaged(),
			registry_mocks.WithLegacyMode(),
		),
		DevBranch:     "pr1111",
		ModuleConfigs: []*config.ModuleConfig{mc1, mc2},
	}, func() error {
		return nil
	})

	require.NoError(t, err)

	mcs, err := fakeClient.Dynamic().Resource(config.ModuleConfigGVR).List(t.Context(), metav1.ListOptions{})
	require.NoError(t, err)

	require.Len(t, mcs.Items, 2)

	// should be not found for unlock deckhouse queue
	_, err = fakeClient.CoreV1().ConfigMaps("d8-system").Get(t.Context(), "deckhouse-bootstrap-lock", metav1.GetOptions{})
	require.True(t, errors.IsNotFound(err))
}

func TestDeckhouseInstallWithModuleConfigsReturnsResults(t *testing.T) {
	ctx := t.Context()
	err := os.Setenv("DHCTL_TEST", "yes")
	require.NoError(t, err)
	err = os.Setenv("DHCTL_TEST_VERSION_TAG", "dev")
	require.NoError(t, err)
	defer func() {
		os.Unsetenv("DHCTL_TEST")
		os.Unsetenv("DHCTL_TEST_VERSION_TAG")
	}()

	t.Run("Only deckhouse mc", func(t *testing.T) {
		t.Run("Should create only one post bootstrap mc task", func(t *testing.T) {
			fakeClient := client.NewFakeKubernetesClientWithListGVR(map[schema.GroupVersionResource]string{
				config.ModuleConfigGVR: "ModuleConfigList",
			})

			mc := createMC("deckhouse", map[string]any{
				"bundle":         "Minimal",
				"logLevel":       "Debug",
				"releaseChannel": "Alpha",
			})

			res, err := CreateDeckhouseManifests(ctx, fakeClient, &config.DeckhouseInstaller{
				Registry: registry_mocks.ConfigBuilder(
					registry_mocks.WithModeUnmanaged(),
					registry_mocks.WithLegacyMode(),
				),
				DevBranch:     "pr1111",
				ModuleConfigs: []*config.ModuleConfig{mc},
			}, func() error {
				return nil
			})
			require.NoError(t, err)

			require.Len(t, res.WithResourcesMCTasks, 0)
			require.Len(t, res.PostBootstrapMCTasks, 1)
			require.Equal(t, res.PostBootstrapMCTasks[0].Title, "Set release channel to deckhouse module config")

			mcs, err := fakeClient.Dynamic().Resource(config.ModuleConfigGVR).List(t.Context(), metav1.ListOptions{})
			require.NoError(t, err)

			require.Len(t, mcs.Items, 1)

			require.NotContains(t, mcs.Items[0].Object["spec"].(map[string]any)["settings"], "releaseChannel")
		})
	})

	t.Run("Only global mcs", func(t *testing.T) {
		t.Run("Should create with resources tasks only one", func(t *testing.T) {
			fakeClient := client.NewFakeKubernetesClientWithListGVR(map[schema.GroupVersionResource]string{
				config.ModuleConfigGVR: "ModuleConfigList",
			})

			mc := createMC("global", map[string]any{
				"highAvailability": true,
				"modules": map[string]any{
					"https": map[string]any{
						"customCertificate": map[string]any{
							"secretName": "secret",
						},
					},
					"publicDomainTemplate": "template",
				},
			})

			res, err := CreateDeckhouseManifests(ctx, fakeClient, &config.DeckhouseInstaller{
				Registry: registry_mocks.ConfigBuilder(
					registry_mocks.WithModeUnmanaged(),
					registry_mocks.WithLegacyMode(),
				),
				DevBranch:     "pr1111",
				ModuleConfigs: []*config.ModuleConfig{mc},
			}, func() error {
				return nil
			})
			require.NoError(t, err)

			require.Len(t, res.WithResourcesMCTasks, 1)
			require.Len(t, res.PostBootstrapMCTasks, 0)
			require.Equal(t, res.WithResourcesMCTasks[0].Title, "Set https setting to global module config")

			mcs, err := fakeClient.Dynamic().Resource(config.ModuleConfigGVR).List(t.Context(), metav1.ListOptions{})
			require.NoError(t, err)

			require.Len(t, mcs.Items, 1)

			require.NotContains(t, mcs.Items[0].Object["spec"].(map[string]any)["settings"].(map[string]any)["modules"], "https")
		})
	})

	t.Run("Without global and deckhouse mcs", func(t *testing.T) {
		t.Run("Should create with resources tasks only one", func(t *testing.T) {
			fakeClient := client.NewFakeKubernetesClientWithListGVR(map[schema.GroupVersionResource]string{
				config.ModuleConfigGVR: "ModuleConfigList",
			})

			mc := createMC("prometheus", map[string]any{
				"highAvailability": true,
			})

			res, err := CreateDeckhouseManifests(ctx, fakeClient, &config.DeckhouseInstaller{
				Registry: registry_mocks.ConfigBuilder(
					registry_mocks.WithModeUnmanaged(),
					registry_mocks.WithLegacyMode(),
				),
				DevBranch:     "pr1111",
				ModuleConfigs: []*config.ModuleConfig{mc},
			}, func() error {
				return nil
			})
			require.NoError(t, err)

			require.Len(t, res.WithResourcesMCTasks, 0)
			require.Len(t, res.PostBootstrapMCTasks, 0)

			mcs, err := fakeClient.Dynamic().Resource(config.ModuleConfigGVR).List(t.Context(), metav1.ListOptions{})
			require.NoError(t, err)

			require.Len(t, mcs.Items, 1)
		})
	})

	t.Run("Deckhouse + global mcs", func(t *testing.T) {
		t.Run("Should create post bootstrap and with resources mc task", func(t *testing.T) {
			fakeClient := client.NewFakeKubernetesClientWithListGVR(map[schema.GroupVersionResource]string{
				config.ModuleConfigGVR: "ModuleConfigList",
			})

			mcDeckhouse := createMC("deckhouse", map[string]any{
				"bundle":         "Minimal",
				"logLevel":       "Debug",
				"releaseChannel": "Alpha",
			})

			mcGlobal := createMC("global", map[string]any{
				"highAvailability": true,
				"modules": map[string]any{
					"https": map[string]any{
						"customCertificate": map[string]any{
							"secretName": "secret",
						},
					},
				},
			})

			res, err := CreateDeckhouseManifests(ctx, fakeClient, &config.DeckhouseInstaller{
				Registry: registry_mocks.ConfigBuilder(
					registry_mocks.WithModeUnmanaged(),
					registry_mocks.WithLegacyMode(),
				),
				DevBranch:     "pr1111",
				ModuleConfigs: []*config.ModuleConfig{mcDeckhouse, mcGlobal},
			}, func() error {
				return nil
			})
			require.NoError(t, err)

			require.Len(t, res.WithResourcesMCTasks, 1)
			require.Len(t, res.PostBootstrapMCTasks, 1)
			require.Equal(t, res.PostBootstrapMCTasks[0].Title, "Set release channel to deckhouse module config")
			require.Equal(t, res.WithResourcesMCTasks[0].Title, "Set https setting to global module config")

			mcs, err := fakeClient.Dynamic().Resource(config.ModuleConfigGVR).List(t.Context(), metav1.ListOptions{})
			require.NoError(t, err)

			require.Len(t, mcs.Items, 2)
		})
	})
}

// When a cluster UUID is provided, the d8-cluster-uuid ConfigMap must be
// created. It is applied serially, ahead of the parallel manifest fan-out (so it
// lands before the deckhouse Deployment): node-manager renders the node bootstrap
// script from global.discovery.clusterUUID, and an empty UUID makes CAPS-adopted
// nodes stall the whole StaticInstanceBootstrapTimeout (~20m) on a 404 from
// registry-packages-proxy. This guards against the extraction regressing that task.
func TestDeckhouseInstallCreatesClusterUUIDConfigMap(t *testing.T) {
	ctx := t.Context()
	require.NoError(t, os.Setenv("DHCTL_TEST", "yes"))
	require.NoError(t, os.Setenv("DHCTL_TEST_VERSION_TAG", "1.54.1"))
	defer func() {
		os.Unsetenv("DHCTL_TEST")
		os.Unsetenv("DHCTL_TEST_VERSION_TAG")
	}()

	fakeClient := client.NewFakeKubernetesClient()

	const clusterUUID = "3c179956-30ee-4b90-bc14-71a7bc73ab6d"

	_, err := CreateDeckhouseManifests(ctx, fakeClient, &config.DeckhouseInstaller{
		UUID: clusterUUID,
		Registry: registry_mocks.ConfigBuilder(
			registry_mocks.WithModeUnmanaged(),
			registry_mocks.WithLegacyMode(),
		),
	}, func() error {
		return nil
	})
	require.NoError(t, err)

	cm, err := fakeClient.CoreV1().ConfigMaps("kube-system").Get(ctx, "d8-cluster-uuid", metav1.GetOptions{})
	require.NoError(t, err, "d8-cluster-uuid ConfigMap must be created when UUID is set")
	require.Equal(t, clusterUUID, cm.Data["cluster-uuid"])
	require.Equal(t, "deckhouse", cm.Labels["heritage"], "the deckhouse global hook creates this ConfigMap labelled, dhctl must not create a different object")
}

func denyNamespaceRequests(t *testing.T, kubeCl *client.KubernetesClient, verb string, denial error) {
	t.Helper()

	fakeCoreV1, ok := kubeCl.CoreV1().(*fakecorev1.FakeCoreV1)
	require.True(t, ok, "the fake client must expose its reactor chain")
	fakeCoreV1.PrependReactor(verb, "namespaces", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, denial
	})
}

func namespaceActions(t *testing.T, kubeCl *client.KubernetesClient, verb string) []k8stesting.Action {
	t.Helper()

	fakeCoreV1, ok := kubeCl.CoreV1().(*fakecorev1.FakeCoreV1)
	require.True(t, ok, "the fake client must expose its recorded actions")

	matched := make([]k8stesting.Action, 0)
	for _, action := range fakeCoreV1.Actions() {
		if action.Matches(verb, "namespaces") {
			matched = append(matched, action)
		}
	}
	return matched
}

// A rerun of the installer against a cluster where Deckhouse already runs: the namespace
// is there and the admission policy answers Forbidden instead of AlreadyExists.
func TestNamespaceTaskKeepsExistingNamespace(t *testing.T) {
	ctx := t.Context()
	kubeCl := client.NewFakeKubernetesClient()

	existing := &apiv1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name:   "d8-system",
		Labels: map[string]string{"heritage": "deckhouse", "kubernetes.io/metadata.name": "d8-system"},
	}}
	_, err := kubeCl.CoreV1().Namespaces().Create(ctx, existing, metav1.CreateOptions{})
	require.NoError(t, err)

	denyNamespaceRequests(t, kubeCl, "create", errors.NewForbidden(
		apiv1.Resource("namespaces"), "d8-system",
		fmt.Errorf("ValidatingAdmissionPolicy 'system-ns.deckhouse.io' with binding "+
			"'system-ns.deckhouse.io' denied request: Creation of system namespaces is forbidden")))

	task := getNSTask(kubeCl)
	require.NoError(t, task.CreateOrUpdate(ctx))

	ns, err := kubeCl.CoreV1().Namespaces().Get(ctx, "d8-system", metav1.GetOptions{})
	require.NoError(t, err)
	require.Equal(t, existing.Labels, ns.Labels, "a rerun must leave the namespace it found alone")
	require.Empty(t, namespaceActions(t, kubeCl, "update"),
		"an update is exactly what admission can deny, so it must not be attempted")
}

// dhctl acts as the username the policy exempts, so the same rerun now gets a plain
// AlreadyExists — and the fall-through it would open leads to an unconditional Update
// that replaces d8-system with the two-label manifest below, PSS labels and all.
func TestNamespaceTaskKeepsExistingNamespaceWhenAdmissionAllowsTheCreate(t *testing.T) {
	ctx := t.Context()
	kubeCl := client.NewFakeKubernetesClient()

	existing := &apiv1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name: "d8-system",
		Labels: map[string]string{
			"heritage":                           "deckhouse",
			"kubernetes.io/metadata.name":        "d8-system",
			"security.deckhouse.io/pod-policy":   "privileged",
			"pod-security.kubernetes.io/enforce": "privileged",
		},
	}}
	_, err := kubeCl.CoreV1().Namespaces().Create(ctx, existing, metav1.CreateOptions{})
	require.NoError(t, err)

	task := getNSTask(kubeCl)
	require.NoError(t, task.CreateOrUpdate(ctx))

	ns, err := kubeCl.CoreV1().Namespaces().Get(ctx, "d8-system", metav1.GetOptions{})
	require.NoError(t, err)
	require.Equal(t, existing.Labels, ns.Labels, "a rerun must leave the namespace it found alone")
	require.Empty(t, namespaceActions(t, kubeCl, "update"),
		"the update would strip every label the chart put there")
}

func TestNamespaceTaskCreatesMissingNamespace(t *testing.T) {
	ctx := t.Context()
	kubeCl := client.NewFakeKubernetesClient()

	task := getNSTask(kubeCl)
	require.NoError(t, task.CreateOrUpdate(ctx))

	ns, err := kubeCl.CoreV1().Namespaces().Get(ctx, "d8-system", metav1.GetOptions{})
	require.NoError(t, err)
	require.Equal(t, manifests.DeckhouseNamespace("d8-system").Labels, ns.Labels)
	require.Len(t, namespaceActions(t, kubeCl, "create"), 1, "a fresh cluster gets exactly one create")
}

func TestNamespaceTaskReportsMissingCreatePermission(t *testing.T) {
	ctx := t.Context()
	kubeCl := client.NewFakeKubernetesClient()

	denyNamespaceRequests(t, kubeCl, "get", errors.NewForbidden(
		apiv1.Resource("namespaces"), "d8-system",
		fmt.Errorf(`User "operator" cannot get resource "namespaces" at the cluster scope`)))
	denyNamespaceRequests(t, kubeCl, "create", errors.NewForbidden(
		apiv1.Resource("namespaces"), "d8-system",
		fmt.Errorf(`User "operator" cannot create resource "namespaces" at the cluster scope`)))

	task := getNSTask(kubeCl)
	err := task.CreateOrUpdate(ctx)
	require.ErrorContains(t, err, `cannot create resource "namespaces"`)
}

// update-observer starts long after node-controller first reads spec.desiredVersion, hence the seed.
// Create-only matters as much: an update would wipe what the observer wrote.
func TestDeckhouseInstallCreatesClusterKubernetesConfigMap(t *testing.T) {
	ctx := t.Context()
	require.NoError(t, os.Setenv("DHCTL_TEST", "yes"))
	require.NoError(t, os.Setenv("DHCTL_TEST_VERSION_TAG", "1.54.1"))
	defer func() {
		os.Unsetenv("DHCTL_TEST")
		os.Unsetenv("DHCTL_TEST_VERSION_TAG")
	}()

	installConfig := func() *config.DeckhouseInstaller {
		return &config.DeckhouseInstaller{
			ClusterConfig:                 []byte("apiVersion: deckhouse.io/v1\nkind: ClusterConfiguration\n"),
			KubernetesVersion:             "1.35",
			TrackDefaultKubernetesVersion: true,
			Registry: registry_mocks.ConfigBuilder(
				registry_mocks.WithModeUnmanaged(),
				registry_mocks.WithLegacyMode(),
			),
		}
	}

	t.Run("creates the ConfigMap from the version being installed", func(t *testing.T) {
		fakeClient := client.NewFakeKubernetesClient()

		_, err := CreateDeckhouseManifests(ctx, fakeClient, installConfig(), func() error { return nil })
		require.NoError(t, err)

		cm, err := fakeClient.CoreV1().ConfigMaps("kube-system").Get(ctx, "d8-cluster-kubernetes", metav1.GetOptions{})
		require.NoError(t, err, "d8-cluster-kubernetes ConfigMap must be created during bootstrap")
		require.Contains(t, cm.Data["spec"], `desiredVersion: "1.35"`)
		require.Contains(t, cm.Data["spec"], "updateMode: Automatic")
		require.Contains(t, cm.Data["status"], `maxUsedKubernetesVersion: "1.35"`)
		// What the label-objects ValidatingAdmissionPolicy keys off to forbid deletion.
		require.Equal(t, "deckhouse", cm.Labels["heritage"])
	})

	t.Run("an explicit pin becomes Manual", func(t *testing.T) {
		fakeClient := client.NewFakeKubernetesClient()

		cfg := installConfig()
		cfg.TrackDefaultKubernetesVersion = false

		_, err := CreateDeckhouseManifests(ctx, fakeClient, cfg, func() error { return nil })
		require.NoError(t, err)

		cm, err := fakeClient.CoreV1().ConfigMaps("kube-system").Get(ctx, "d8-cluster-kubernetes", metav1.GetOptions{})
		require.NoError(t, err)
		require.Contains(t, cm.Data["spec"], "updateMode: Manual")
	})

	t.Run("does not overwrite what update-observer already wrote", func(t *testing.T) {
		fakeClient := client.NewFakeKubernetesClient()

		observed := &apiv1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Name: "d8-cluster-kubernetes", Namespace: "kube-system"},
			Data: map[string]string{
				"spec":   "desiredVersion: \"1.36\"\nupdateMode: Manual\n",
				"status": "currentVersion: \"1.36\"\nmaxUsedKubernetesVersion: \"1.36\"\n",
			},
		}
		_, err := fakeClient.CoreV1().ConfigMaps("kube-system").Create(ctx, observed, metav1.CreateOptions{})
		require.NoError(t, err)

		_, err = CreateDeckhouseManifests(ctx, fakeClient, installConfig(), func() error { return nil })
		require.NoError(t, err)

		cm, err := fakeClient.CoreV1().ConfigMaps("kube-system").Get(ctx, "d8-cluster-kubernetes", metav1.GetOptions{})
		require.NoError(t, err)
		require.Contains(t, cm.Data["spec"], `desiredVersion: "1.36"`)
		require.Contains(t, cm.Data["status"], `currentVersion: "1.36"`)
	})

	// A managed installation has no ClusterConfiguration and no owner for this object.
	t.Run("is skipped without a ClusterConfiguration", func(t *testing.T) {
		fakeClient := client.NewFakeKubernetesClient()

		cfg := installConfig()
		cfg.ClusterConfig = nil

		_, err := CreateDeckhouseManifests(ctx, fakeClient, cfg, func() error { return nil })
		require.NoError(t, err)

		_, err = fakeClient.CoreV1().ConfigMaps("kube-system").Get(ctx, "d8-cluster-kubernetes", metav1.GetOptions{})
		require.Error(t, err)
	})
}

// TestDeckhouseInstallResumedAfterTheRegistryModuleTookOver is a bootstrap interrupted while it
// waited for Deckhouse and run again: by then the registry module has removed `registry-init`, the
// secret both registry secrets are built from, and both of them are already in the cluster. Seen on
// a stand (v1.78.2, 2026-12-01) as "get PKI: secrets \"registry-init\" not found".
func TestDeckhouseInstallResumedAfterTheRegistryModuleTookOver(t *testing.T) {
	t.Setenv("DHCTL_TEST", "yes")
	t.Setenv("DHCTL_TEST_VERSION_TAG", "1.54.1")

	ctx := t.Context()
	fakeClient := client.NewFakeKubernetesClient()
	installer := &config.DeckhouseInstaller{
		Registry: registry_mocks.ConfigBuilder(registry_mocks.WithModeUnmanaged()),
	}

	require.NoError(t, registry_mocks.CreatePKISecret(ctx, fakeClient))
	_, err := CreateDeckhouseManifests(ctx, fakeClient, installer, func() error { return nil })
	require.NoError(t, err)

	secrets := fakeClient.CoreV1().Secrets("d8-system")
	before := map[string]map[string][]byte{}
	for _, name := range []string{"deckhouse-registry", "registry-bashible-config"} {
		s, err := secrets.Get(ctx, name, metav1.GetOptions{})
		require.NoError(t, err)
		before[name] = s.Data
	}

	// What the module's cleanup hook does once it owns the cluster.
	require.NoError(t, secrets.Delete(ctx, "registry-init", metav1.DeleteOptions{}))

	_, err = CreateDeckhouseManifests(ctx, fakeClient, installer, func() error { return nil })
	require.NoError(t, err)

	for name, data := range before {
		s, err := secrets.Get(ctx, name, metav1.GetOptions{})
		require.NoError(t, err)
		require.Equal(t, data, s.Data, "secret %s was changed on the resumed run", name)
	}
}

// TestDeckhouseInstallWithoutPKIStillFails covers the other side: on a cluster that has neither
// registry secret yet, the PKI is still required, and its absence is still an error rather than a
// cluster started without registry credentials.
func TestDeckhouseInstallWithoutPKIStillFails(t *testing.T) {
	t.Setenv("DHCTL_TEST", "yes")
	t.Setenv("DHCTL_TEST_VERSION_TAG", "1.54.1")

	_, err := CreateDeckhouseManifests(t.Context(), client.NewFakeKubernetesClient(), &config.DeckhouseInstaller{
		Registry: registry_mocks.ConfigBuilder(registry_mocks.WithModeUnmanaged()),
	}, func() error { return nil })

	require.ErrorContains(t, err, `secrets "registry-init" not found`)
}
