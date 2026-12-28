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

package checks

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"

	"github.com/deckhouse/deckhouse/dhctl/pkg/config"
)

func TestPreflightAndImmutable_UseProviderYAMLPaths(t *testing.T) {
	t.Run("node and additional networks use the active layout only", func(t *testing.T) {
		meta := cloudNetworkMetaConfig("10.111.0.0/16", "10.222.0.0/16", map[string]string{
			"standard": `{"customNodeCIDR":"10.111.32.0/24"}`,
			"simple":   `{"customNodeCIDR":"192.168.0.0/24"}`,
			"vpcCIDR":  `"172.16.0.0/16"`,
		})
		meta.Layout = "Standard"
		meta.InfraProvider = &v1alpha1.InfraProvider{Spec: v1alpha1.InfraProviderSpec{Cluster: &v1alpha1.ClusterSpec{
			NodeNetwork:        v1alpha1.FieldSpec{Field: "customNodeCIDR", Section: v1alpha1.SectionLayout},
			AdditionalNetworks: []v1alpha1.FieldSpec{{Field: "vpcCIDR"}},
		}}}
		check := CloudNodeNetworkCIDRIntersectionCheck{MetaConfig: meta}
		_, err := check.Run(t.Context())
		require.Error(t, err)
		require.Contains(t, err.Error(), "standard.customNodeCIDR 10.111.32.0/24")
		require.NotContains(t, err.Error(), "192.168.0.0/24")
	})

	t.Run("ssh public key field including GCP sshKey parity", func(t *testing.T) {
		_, privateKey, err := ed25519.GenerateKey(rand.Reader)
		require.NoError(t, err)
		publicKey, err := ssh.NewPublicKey(privateKey.Public())
		require.NoError(t, err)

		authorizedKey := ssh.MarshalAuthorizedKey(publicKey)
		raw, err := json.Marshal(string(authorizedKey))
		require.NoError(t, err)

		for _, withDescriptor := range []bool{false, true} {
			meta := &config.MetaConfig{
				ProviderName:          "gcp",
				ProviderClusterConfig: map[string]json.RawMessage{"sshKey": raw},
			}
			if withDescriptor {
				meta.InfraProvider = &v1alpha1.InfraProvider{Spec: v1alpha1.InfraProviderSpec{Cluster: &v1alpha1.ClusterSpec{
					SSHPublicKey: &v1alpha1.FieldSpec{Field: "sshKey"},
				}}}
			}

			declared, err := declaredSSHPublicKey(meta)
			require.NoError(t, err, "withDescriptor=%t", withDescriptor)
			require.NotNil(t, declared, "withDescriptor=%t", withDescriptor)
			require.Equal(t, ssh.MarshalAuthorizedKey(publicKey), ssh.MarshalAuthorizedKey(declared))
		}
	})
}
