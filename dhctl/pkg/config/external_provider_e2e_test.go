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

package config_test

import (
	"io"
	"log"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/name"
	registryserver "github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	fakediscovery "k8s.io/client-go/discovery/fake"

	"github.com/deckhouse/deckhouse/pkg/registry/fake"

	"github.com/deckhouse/deckhouse/dhctl/pkg/app/options"
	"github.com/deckhouse/deckhouse/dhctl/pkg/config"
	"github.com/deckhouse/deckhouse/dhctl/pkg/infrastructureprovider/providerdir"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/client"
	"github.com/deckhouse/deckhouse/dhctl/pkg/preflight/checks"
	"github.com/deckhouse/deckhouse/dhctl/pkg/preflight/suites"
	"github.com/deckhouse/deckhouse/dhctl/pkg/tests"
)

func TestBootstrapAndParseFromCluster_EndToEndExternalDescriptorAndPreflight(t *testing.T) {
	const (
		providerName = "dvp"
		moduleName   = "cloud-provider-dvp"
		digest       = "sha256:0000000000000000000000000000000000000000000000000000000000000bbb"
	)

	registry := httptest.NewServer(registryserver.New(registryserver.Logger(log.New(io.Discard, "", 0))))
	t.Cleanup(registry.Close)
	registryHost := strings.TrimPrefix(registry.URL, "http://")
	moduleRepo := registryHost + "/modules/" + moduleName
	moduleImage := fake.NewImageBuilder().WithFile("images_digests.json", `{"terraformManager":"`+digest+`"}`).MustBuild()
	moduleTag, err := name.NewTag(moduleRepo+":v1.0.0", name.Insecure)
	require.NoError(t, err)
	require.NoError(t, remote.Write(moduleTag, moduleImage))

	downloadDir := t.TempDir()
	bundleDir := providerdir.DigestDir(downloadDir, providerName, digest)
	require.NoError(t, os.MkdirAll(filepath.Join(bundleDir, "openapi"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(bundleDir, "provider.yaml"), []byte(`apiVersion: deckhouse.io/v1alpha1
kind: InfraProvider
metadata:
  name: dvp
spec:
  configuration:
    moduleConfig:
      name: cloud-provider-dvp
  machines:
    instanceClass:
      apiVersion: infrastructure.example.io/v1beta1
      kind: ExternalMachineFlavor
`), 0o600))
	require.NoError(t, os.WriteFile(providerdir.SchemaPath(bundleDir), []byte(`kind: DVPClusterConfiguration
apiVersions:
- apiVersion: deckhouse.io/v1
  openAPISpec:
    type: object
    properties:
      apiVersion: {type: string}
      kind: {type: string}
`), 0o600))

	customGVR := schema.GroupVersionResource{Group: "infrastructure.example.io", Version: "v1beta1", Resource: "machineflavors"}
	nodeGroupGVR := schema.GroupVersionResource{Group: "deckhouse.io", Version: "v1", Resource: "nodegroups"}
	kubeCl := client.NewFakeKubernetesClientWithListGVR(map[schema.GroupVersionResource]string{
		nodeGroupGVR:           "NodeGroupList",
		config.ModuleConfigGVR: "ModuleConfigList",
		customGVR:              "ExternalMachineFlavorList",
	})
	kubeCl.Discovery().(*fakediscovery.FakeDiscovery).Resources = []*metav1.APIResourceList{{
		GroupVersion: customGVR.GroupVersion().String(),
		APIResources: []metav1.APIResource{{
			Name: customGVR.Resource, Kind: "ExternalMachineFlavor", Verbs: metav1.Verbs{"get", "list"},
		}},
	}}

	for _, secret := range []*corev1.Secret{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "d8-cluster-configuration", Namespace: "kube-system"},
			Data: map[string][]byte{"cluster-configuration.yaml": []byte(`apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Cloud
cloud:
  provider: DVP
  prefix: test
kubernetesVersion: "1.33"
podSubnetCIDR: 10.222.0.0/16
serviceSubnetCIDR: 10.111.0.0/16
encryptionAlgorithm: RSA-2048
defaultCRI: Containerd
clusterDomain: cluster.local
podSubnetNodeCIDRPrefix: "24"
`)},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "deckhouse-registry", Namespace: "d8-system"},
			Data: map[string][]byte{
				".dockerconfigjson": []byte(`{"auths":{"registry.example.com":{"auth":"dXNlcm5hbWU6cGFzc3dvcmQ="}}}`),
				"imagesRegistry":    []byte("registry.example.com/deckhouse"),
				"scheme":            []byte("HTTPS"),
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "d8-cloud-provider-dvp-parameters", Namespace: "d8-cloud-provider-dvp"},
			Data:       map[string][]byte{"configSource": []byte("moduleConfig")},
		},
	} {
		_, err := kubeCl.CoreV1().Secrets(secret.Namespace).Create(t.Context(), secret, metav1.CreateOptions{})
		require.NoError(t, err)
	}

	for gvr, object := range map[schema.GroupVersionResource]*unstructured.Unstructured{
		config.ModuleGVR: {Object: map[string]any{
			"apiVersion": "deckhouse.io/v1alpha1",
			"kind":       "Module",
			"metadata":   map[string]any{"name": moduleName},
			"properties": map[string]any{"source": "dev", "version": "1.0.0"},
		}},
		config.ModuleSourceGVR: {Object: map[string]any{
			"apiVersion": "deckhouse.io/v1alpha1",
			"kind":       "ModuleSource",
			"metadata":   map[string]any{"name": "dev"},
			"spec": map[string]any{"registry": map[string]any{
				"repo":   registryHost + "/modules",
				"scheme": "HTTP",
			}},
		}},
		config.ModuleConfigGVR: {Object: map[string]any{
			"apiVersion": "deckhouse.io/v1alpha1",
			"kind":       "ModuleConfig",
			"metadata":   map[string]any{"name": moduleName},
			"spec":       map[string]any{"version": float64(1), "enabled": true, "settings": map[string]any{}},
		}},
		customGVR: {Object: map[string]any{
			"apiVersion": "infrastructure.example.io/v1beta1",
			"kind":       "ExternalMachineFlavor",
			"metadata":   map[string]any{"name": "worker"},
		}},
	} {
		_, err := kubeCl.Dynamic().Resource(gvr).Create(t.Context(), object, metav1.CreateOptions{})
		require.NoError(t, err)
	}

	globalOptions := &options.GlobalOptions{
		CandiDir:    tests.RequireCandiDir(t),
		ModulesDir:  t.TempDir(),
		DownloadDir: downloadDir,
	}
	metaConfig, err := config.ParseConfigFromCluster(t.Context(), kubeCl, config.DummyValidatorProvider(), globalOptions, "")
	require.NoError(t, err)
	require.NotNil(t, metaConfig.InfraProvider)
	require.Equal(t, bundleDir, metaConfig.ProviderBundleDir)
	require.Equal(t, "ExternalMachineFlavor", metaConfig.InfraProvider.Spec.Machines.InstanceClass.Kind)
	require.Contains(t, metaConfig.CloudProviderVars.InstanceClasses, "worker")

	metaConfig.ResourcesYAML = `apiVersion: infrastructure.example.io/v1beta1
kind: ExternalMachineFlavor
metadata:
  name: worker
`
	for _, check := range suites.NewCloudSuite(suites.CloudDeps{MetaConfig: metaConfig}).Checks() {
		if check.Name != checks.InstanceClassProviderCheckName {
			continue
		}
		_, err := check.Run(t.Context())
		require.NoError(t, err)

		metaConfig.ResourcesYAML = `apiVersion: other.example/v1
kind: ExternalMachineFlavor
metadata:
  name: worker
`
		_, err = check.Run(t.Context())
		require.ErrorContains(t, err, `expected kind "ExternalMachineFlavor" with apiVersion "infrastructure.example.io/v1beta1"`)
		return
	}

	t.Fatal("cloud suite has no InstanceClass provider check")
}
