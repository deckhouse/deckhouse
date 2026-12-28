// Copyright 2026 Flant JSC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package cloudprovider

import (
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"

	"github.com/deckhouse/deckhouse/go_lib/machinetemplate/machineclass"
)

func TestRegistrationFromSnapshotReadsCloudConfigMounts(t *testing.T) {
	provider := &v1alpha1.InfraProvider{
		ObjectMeta: metav1.ObjectMeta{Name: "azure"},
		Spec: v1alpha1.InfraProviderSpec{Machines: v1alpha1.MachinesSpec{
			Engines: v1alpha1.EnginesSpec{MCM: &v1alpha1.MCMEngineSpec{
				MachineClass: v1alpha1.MachineClassSpec{APIVersion: "machine.sapcloud.io/v1alpha1", Kind: "AzureMachineClass"},
			}},
		}},
	}
	snapshot := &ValidatedSnapshot{
		Provider:     provider,
		Registration: Registration{Type: "azure", CloudVariables: map[string]any{}},
		Parameters: &corev1.Secret{Data: map[string][]byte{
			v1alpha1.SecretKeyCloudConfigMounts: []byte("- '[ ephemeral0, /mnt/resource ]'\n- '/dev/sdb /var/lib/kubelet ext4 defaults 0 2'\n"),
			v1alpha1.SecretKeyMCMParams:         []byte("machineSafetyOrphanVMsPeriod: 5m\n"),
			v1alpha1.SecretKeyZonesYAML:         []byte("[]\n"),
		}},
	}

	registration, err := registrationFromSnapshot(snapshot)
	require.NoError(t, err)
	require.Equal(t, []string{"[ ephemeral0, /mnt/resource ]", "/dev/sdb /var/lib/kubelet ext4 defaults 0 2"}, registration.CloudConfigMounts)
}

func TestResolveMCMInstanceClassPreservesVSphereMainNetworkDefault(t *testing.T) {
	provider := Provider{
		Registration: Registration{
			Type:           "vsphere",
			CloudVariables: map[string]any{"instances": map[string]any{"mainNetwork": "cluster/default"}},
		},
		Snapshot: &ValidatedSnapshot{},
	}
	spec := map[string]any{"numCPUs": 4, "memory": 8192}

	got := provider.ResolveMCMInstanceClass(spec)
	require.Equal(t, "cluster/default", got["mainNetwork"])
	require.NotContains(t, spec, "mainNetwork", "the cached InstanceClass map must not be mutated")

	checksumTemplate := []byte(`{{ .nodeGroup.instanceClass.mainNetwork }}`)
	withDefault, err := machineclass.RenderChecksumWithProvider(checksumTemplate, map[string]any{"instanceClass": got}, nil, nil)
	require.NoError(t, err)

	explicit := map[string]any{"mainNetwork": "cluster/default"}
	withExplicit, err := machineclass.RenderChecksumWithProvider(checksumTemplate, map[string]any{"instanceClass": explicit}, nil, nil)
	require.NoError(t, err)
	require.Equal(t, withExplicit, withDefault)

	spec["mainNetwork"] = ""
	got = provider.ResolveMCMInstanceClass(spec)
	require.Empty(t, got["mainNetwork"], "an explicit empty value has legacy checksum semantics")

	legacy := Provider{Registration: provider.Registration}
	require.NotContains(t, legacy.ResolveMCMInstanceClass(map[string]any{}), "mainNetwork")
}
