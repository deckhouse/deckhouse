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

package hooks

import (
	"encoding/base64"
	"fmt"
	"testing"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"

	"github.com/deckhouse/deckhouse/dhctl/pkg/config"
	"github.com/deckhouse/deckhouse/modules/040-control-plane-manager/hooks"
)

func Test(t *testing.T) {
	RegisterFailHandler(Fail)
	Expect(config.NewSchemaStore(nil).UploadByPath("../../candi/openapi/cluster_configuration.yaml")).To(Succeed())
	RunSpecs(t, "")
}

// Set the build-time default per spec, not while Ginkgo registers both suites.
func withDefaultKubernetesVersion(version string) {
	var original string
	BeforeEach(func() {
		original = hooks.DefaultKubernetesVersion
		hooks.DefaultKubernetesVersion = version
	})
	AfterEach(func() { hooks.DefaultKubernetesVersion = original })
}

func ccStateAClusterConfiguration(version string) string {
	return `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Static
cloud:
  provider: OpenStack
  prefix: kube
podSubnetCIDR: 10.111.0.0/16
podSubnetNodeCIDRPrefix: "24"
serviceSubnetCIDR: 10.222.0.0/16
kubernetesVersion: "` + version + `"
clusterDomain: "test.local"
`
}

func ccStateBClusterConfiguration(version string) string {
	return `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Cloud
cloud:
  provider: AWS
  prefix: lube
podSubnetCIDR: 10.122.0.0/16
podSubnetNodeCIDRPrefix: "26"
serviceSubnetCIDR: 10.213.0.0/16
kubernetesVersion: "` + version + `"
clusterDomain: "test.local"
`
}

const (
	ccStateCClusterConfiguration = `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Cloud
cloud:
  provider: AWS
  prefix: lube
podSubnetCIDR: 10.122.0.0/16
podSubnetNodeCIDRPrefix: "26"
serviceSubnetCIDR: 10.213.0.0/16
kubernetesVersion: "Automatic"
clusterDomain: "test.local"
`

	// The three network fields are no longer required by the schema, nor does the prefix carry a
	// default any more. This is what a cluster bootstrapped after the migration looks like, and what
	// an existing one looks like once the operator has cleaned the deprecated fields up.
	ccStateNoNetworkClusterConfiguration = `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Cloud
cloud:
  provider: AWS
  prefix: lube
kubernetesVersion: "Automatic"
clusterDomain: "test.local"
`
)

// clusterConfigurationSecret wraps a ClusterConfiguration document into the Secret the hooks watch.
func clusterConfigurationSecret(doc string) string {
	return `
apiVersion: v1
kind: Secret
metadata:
  name: d8-cluster-configuration
  namespace: kube-system
data:
  "cluster-configuration.yaml": ` + base64.StdEncoding.EncodeToString([]byte(doc))
}

// moduleConfigYAML renders ModuleConfig/control-plane-manager; an empty version leaves settings out
// entirely, which is the "operator has not migrated yet" state.
func moduleConfigYAML(version string) string {
	settings := ""
	if version != "" {
		settings = fmt.Sprintf("\n  settings:\n    kubernetesVersion: %q", version)
	}
	return fmt.Sprintf(`
---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: control-plane-manager
spec:
  enabled: true
  version: 1%s
`, settings)
}

// networkModuleConfigYAML renders ModuleConfig/control-plane-manager carrying a settings.network
// group. An empty value leaves that key out, so "unset" is distinguishable from "set to empty" —
// exactly the distinction the resolver depends on.
func networkModuleConfigYAML(podSubnetCIDR, serviceSubnetCIDR, podSubnetNodeCIDRPrefix string) string {
	network := ""
	for _, kv := range []struct{ key, value string }{
		{"podSubnetCIDR", podSubnetCIDR},
		{"serviceSubnetCIDR", serviceSubnetCIDR},
		{"podSubnetNodeCIDRPrefix", podSubnetNodeCIDRPrefix},
	} {
		if kv.value != "" {
			network += fmt.Sprintf("\n      %s: %q", kv.key, kv.value)
		}
	}

	settings := ""
	if network != "" {
		settings = "\n  settings:\n    network:" + network
	}

	return fmt.Sprintf(`
---
apiVersion: deckhouse.io/v1alpha1
kind: ModuleConfig
metadata:
  name: control-plane-manager
spec:
  enabled: true
  version: 3%s
`, settings)
}
