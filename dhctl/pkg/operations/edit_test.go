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

package operations

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/deckhouse/deckhouse/dhctl/pkg/app/options"
	"github.com/deckhouse/deckhouse/dhctl/pkg/config"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/client"
)

func TestSecretEditClusterConfigurationUsesProviderBundle(t *testing.T) {
	const clusterConfiguration = `apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Cloud
cloud:
  provider: Selectel
  prefix: cmdr-test
podSubnetCIDR: 10.111.0.0/16
serviceSubnetCIDR: 10.222.0.0/16
kubernetesVersion: "Automatic"
clusterDomain: "cluster.local"
`

	const descriptor = `apiVersion: deckhouse.io/v1alpha1
kind: InfraProvider
metadata:
  name: selectel
spec:
  machines:
    instanceClass:
      kind: SelectelInstanceClass
`

	bundleDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(bundleDir, "provider.yaml"), []byte(descriptor), 0o600))
	globalOptions := &options.GlobalOptions{CandiDir: t.TempDir(), ModulesDir: t.TempDir(), DownloadDir: t.TempDir()}
	require.NoError(t, config.NewSchemaStore(globalOptions).UploadByPath("../../../candi/openapi/cluster_configuration.yaml"))

	originalPrepareProviderBundle := prepareProviderBundle
	prepareCalls := 0
	prepareProviderBundle = func(context.Context, *client.KubernetesClient, *options.GlobalOptions) (string, error) {
		prepareCalls++
		return bundleDir, nil
	}

	t.Cleanup(func() { prepareProviderBundle = originalPrepareProviderBundle })

	originalEditing := abstractEditing
	abstractEditing = Edit

	t.Cleanup(func() { abstractEditing = originalEditing })

	kubeCl := client.NewFakeKubernetesClient()
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "d8-cluster-configuration", Namespace: "kube-system"},
		Data:       map[string][]byte{"cluster-configuration.yaml": []byte(clusterConfiguration)},
	}
	_, err := kubeCl.CoreV1().Secrets(secret.Namespace).Create(t.Context(), secret, metav1.CreateOptions{})
	require.NoError(t, err)

	err = SecretEdit(
		t.Context(), kubeCl, "cluster-configuration", secret.Namespace, secret.Name, "cluster-configuration.yaml",
		nil, globalOptions, EditOptions{Editor: "true"},
	)
	require.NoError(t, err)
	require.Equal(t, 1, prepareCalls)
}

func TestSecretEditCreatesMissingClusterConfigurationWithoutProviderBundle(t *testing.T) {
	const clusterConfiguration = `apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Cloud
cloud:
  provider: Yandex
  prefix: cmdr-test
podSubnetCIDR: 10.111.0.0/16
serviceSubnetCIDR: 10.222.0.0/16
kubernetesVersion: "Automatic"
clusterDomain: "cluster.local"
defaultCRI: Containerd
`

	globalOptions := &options.GlobalOptions{CandiDir: t.TempDir(), ModulesDir: t.TempDir(), DownloadDir: t.TempDir()}
	require.NoError(t, config.NewSchemaStore(globalOptions).UploadByPath("../../../candi/openapi/cluster_configuration.yaml"))

	originalPrepareProviderBundle := prepareProviderBundle
	prepareCalls := 0
	prepareProviderBundle = func(context.Context, *client.KubernetesClient, *options.GlobalOptions) (string, error) {
		prepareCalls++
		return "", errors.New("provider bundle preparation must not run for a missing ClusterConfiguration Secret")
	}

	t.Cleanup(func() { prepareProviderBundle = originalPrepareProviderBundle })

	originalEditing := abstractEditing
	abstractEditing = Edit

	t.Cleanup(func() { abstractEditing = originalEditing })

	editorPath := filepath.Join(t.TempDir(), "editor.sh")
	editorScript := "#!/bin/sh\ncat > \"$1\" <<'EOF'\n" + clusterConfiguration + "EOF\n"
	require.NoError(t, os.WriteFile(editorPath, []byte(editorScript), 0o700))

	kubeCl := client.NewFakeKubernetesClient()
	err := SecretEdit(
		t.Context(), kubeCl, "cluster-configuration", "kube-system", config.ClusterConfigSecretName, "cluster-configuration.yaml",
		nil, globalOptions, EditOptions{Editor: editorPath, OnAbsent: OnAbsentFor(config.ClusterConfigSecretName)},
	)
	require.NoError(t, err)
	require.Zero(t, prepareCalls)

	createdSecret, err := kubeCl.CoreV1().Secrets("kube-system").Get(t.Context(), config.ClusterConfigSecretName, metav1.GetOptions{})
	require.NoError(t, err)
	require.YAMLEq(t, clusterConfiguration, string(createdSecret.Data["cluster-configuration.yaml"]))
}
