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

package validation

import (
	"strings"
	"testing"

	cpapi "github.com/deckhouse/deckhouse/go_lib/cloud-provider/api"
	"github.com/deckhouse/deckhouse/go_lib/cloud-provider/validation/internal/testprovider"
)

func TestDecodeCredentialSecretsNilVars(t *testing.T) {
	t.Parallel()

	secrets, err := DecodeCredentialSecrets(nil)
	if err != nil {
		t.Fatalf("DecodeCredentialSecrets(nil) error = %v", err)
	}
	if len(secrets) != 0 {
		t.Fatalf("DecodeCredentialSecrets(nil) = %#v, want empty slice", secrets)
	}
}

func TestDecodeNodeGroupsNilVars(t *testing.T) {
	t.Parallel()

	nodeGroups, err := DecodeNodeGroups(nil)
	if err != nil || len(nodeGroups) != 0 {
		t.Fatalf("DecodeNodeGroups(nil) = %#v, err = %v", nodeGroups, err)
	}
}

func TestDecodeInstanceClassesNilVars(t *testing.T) {
	t.Parallel()

	classes, err := DecodeInstanceClasses[*testprovider.InstanceClass](nil)
	if err != nil || len(classes) != 0 {
		t.Fatalf("DecodeInstanceClasses(nil) = %#v, err = %v", classes, err)
	}
}

func TestDecodeModuleEmptyRaw(t *testing.T) {
	t.Parallel()

	for _, useModuleV2 := range []bool{false, true} {
		module, err := DecodeModule[*testprovider.Settings]("", nil, useModuleV2)
		if err != nil || module != nil {
			t.Fatalf("DecodeModule(nil, useModuleV2=%t) = %#v, err = %v", useModuleV2, module, err)
		}
	}
}

func TestDecodeModuleModuleConfigObject(t *testing.T) {
	t.Parallel()

	module, err := DecodeModule[*testprovider.Settings]("cloud-provider-test", map[string]any{
		"kind":     "ModuleConfig",
		"metadata": map[string]any{"name": "cloud-provider-dvp"},
		"spec": map[string]any{
			"enabled": true,
			"version": 2,
		},
	}, false)
	if err != nil {
		t.Fatalf("DecodeModule() error = %v", err)
	}
	if _, ok := module.(*cpapi.ModuleConfig[*testprovider.Settings]); !ok {
		t.Fatalf("DecodeModule() = %T, want ModuleConfig", module)
	}
	if module.GetName() != "cloud-provider-dvp" || !module.Enabled() || module.GetSettingsVersion() != 2 {
		t.Fatalf("DecodeModule() = %#v, want enabled cloud-provider-dvp of version 2", module)
	}
}

func TestDecodeModuleModuleObject(t *testing.T) {
	t.Parallel()

	module, err := DecodeModule[*testprovider.Settings]("cloud-provider-test", map[string]any{
		"kind": "Module",
		"spec": map[string]any{
			"enabled":         true,
			"settingsVersion": 2,
			"settings": map[string]any{
				"provider": map[string]any{"parameters": map[string]any{"namespace": "d8-cloud-provider-test"}},
			},
		},
	}, true)
	if err != nil {
		t.Fatalf("DecodeModule() error = %v", err)
	}
	if _, ok := module.(*cpapi.Module[*testprovider.Settings]); !ok {
		t.Fatalf("DecodeModule() = %T, want Module", module)
	}
	if module.GetName() != "cloud-provider-test" || !module.Enabled() || module.GetSettingsVersion() != 2 {
		t.Fatalf("DecodeModule() = %#v, want enabled cloud-provider-test of settings version 2", module)
	}
	if !module.GetSettings().HasProviderSection() {
		t.Fatalf("DecodeModule() settings = %#v, want HasProviderSection()=true", module.GetSettings())
	}
}

func TestDecodeModuleSettingsMap(t *testing.T) {
	t.Parallel()

	for _, useModuleV2 := range []bool{false, true} {
		module, err := DecodeModule[*testprovider.Settings]("cloud-provider-test", map[string]any{
			"provider": map[string]any{
				"parameters": map[string]any{"namespace": "d8-cloud-provider-test"},
			},
		}, useModuleV2)
		if err != nil {
			t.Fatalf("DecodeModule(useModuleV2=%t) error = %v", useModuleV2, err)
		}
		if module.GetName() != "cloud-provider-test" || !module.Enabled() || module.GetSettingsVersion() != 2 {
			t.Fatalf("DecodeModule(useModuleV2=%t) = %#v, want enabled cloud-provider-test of version 2", useModuleV2, module)
		}
		if !module.GetSettings().HasProviderSection() {
			t.Fatalf("DecodeModule(useModuleV2=%t) settings = %#v, want HasProviderSection()=true", useModuleV2, module.GetSettings())
		}

		_, isModule := module.(*cpapi.Module[*testprovider.Settings])
		if isModule != useModuleV2 {
			t.Fatalf("DecodeModule(useModuleV2=%t) = %T", useModuleV2, module)
		}
	}
}

func TestIsModuleObject(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		raw  map[string]any
		want bool
	}{
		"module kind":               {raw: map[string]any{"kind": "Module", "spec": map[string]any{}}, want: true},
		"module config kind":        {raw: map[string]any{"kind": "ModuleConfig", "spec": map[string]any{"settingsVersion": 2}}, want: false},
		"no kind, settings version": {raw: map[string]any{"spec": map[string]any{"settingsVersion": 2}}, want: true},
		"no kind, version":          {raw: map[string]any{"spec": map[string]any{"version": 2}}, want: false},
		"bare settings map":         {raw: map[string]any{"provider": map[string]any{}}, want: false},
		"empty":                     {raw: nil, want: false},
	}

	for name, tc := range cases {
		if got := IsModuleObject(tc.raw); got != tc.want {
			t.Errorf("%s: IsModuleObject() = %t, want %t", name, got, tc.want)
		}
	}
}

func TestDecodeCredentialSecretsInvalidPayload(t *testing.T) {
	t.Parallel()

	_, err := DecodeCredentialSecrets(map[string]map[string]any{
		"broken": {"metadata": "not-an-object"},
	})
	if err == nil || !strings.Contains(err.Error(), "decode secret") {
		t.Fatalf("DecodeCredentialSecrets() error = %v, want decode secret failure", err)
	}
}

func TestDecodeCredentialSecretMapsFields(t *testing.T) {
	t.Parallel()

	secret, err := DecodeCredentialSecret(map[string]any{
		"metadata": map[string]any{"name": "d8-credentials", "namespace": "d8-cloud-provider-dvp"},
		"type":     cpapi.CredentialsSecretType,
		"stringData": map[string]any{
			"authScheme": "kubeconfig",
			"secret":     "token",
		},
	})
	if err != nil {
		t.Fatalf("DecodeCredentialSecret() error = %v", err)
	}
	if secret.Name != "d8-credentials" || secret.Namespace != "d8-cloud-provider-dvp" {
		t.Fatalf("DecodeCredentialSecret() metadata = %#v", secret.ObjectMeta)
	}
	if secret.StringData.AuthScheme != cpapi.AuthSchemeKubeconfig || secret.StringData.Secret != "token" {
		t.Fatalf("DecodeCredentialSecret() stringData = %#v", secret.StringData)
	}
}

func TestDecodeNodeGroup(t *testing.T) {
	t.Parallel()

	nodeGroup, err := DecodeNodeGroup(map[string]any{
		"metadata": map[string]any{"name": "master"},
		"spec":     map[string]any{"nodeType": "CloudPermanent"},
	})
	if err != nil {
		t.Fatalf("DecodeNodeGroup() error = %v", err)
	}
	if nodeGroup.Name != "master" || nodeGroup.Spec.NodeType != cpapi.NodeTypeCloudPermanent {
		t.Fatalf("DecodeNodeGroup() = %#v", nodeGroup)
	}
}

func TestDecodeNodeGroups(t *testing.T) {
	t.Parallel()

	nodeGroups, err := DecodeNodeGroups(map[string]map[string]any{
		"master": {
			"metadata": map[string]any{"name": "master"},
			"spec":     map[string]any{"nodeType": "CloudPermanent"},
		},
	})
	if err != nil {
		t.Fatalf("DecodeNodeGroups() error = %v", err)
	}
	if len(nodeGroups) != 1 || nodeGroups[0].Name != "master" {
		t.Fatalf("DecodeNodeGroups() = %#v", nodeGroups)
	}

	_, err = DecodeNodeGroups(map[string]map[string]any{
		"broken": {"spec": "invalid"},
	})
	if err == nil || !strings.Contains(err.Error(), "decode node group") {
		t.Fatalf("DecodeNodeGroups() error = %v, want decode failure", err)
	}
}

func TestDecodeInstanceClass(t *testing.T) {
	t.Parallel()

	instanceClass, err := DecodeInstanceClass[*testprovider.InstanceClass](map[string]any{
		"metadata": map[string]any{"name": "master-test"},
		"kind":     "TestInstanceClass",
		"spec": map[string]any{
			"etcdDisk": map[string]any{"size": "10Gi"},
		},
	})
	if err != nil {
		t.Fatalf("DecodeInstanceClass() error = %v", err)
	}
	if instanceClass.GetName() != "master-test" || instanceClass.GetEtcdDisk() == nil {
		t.Fatalf("DecodeInstanceClass() = %#v", instanceClass)
	}
}

func TestDecodeInstanceClasses(t *testing.T) {
	t.Parallel()

	classes, err := DecodeInstanceClasses[*testprovider.InstanceClass](map[string]map[string]any{
		"master-test": {
			"metadata": map[string]any{"name": "master-test"},
			"kind":     "TestInstanceClass",
		},
	})
	if err != nil {
		t.Fatalf("DecodeInstanceClasses() error = %v", err)
	}
	if len(classes) != 1 || classes[0].GetName() != "master-test" {
		t.Fatalf("DecodeInstanceClasses() = %#v", classes)
	}

	_, err = DecodeInstanceClasses[*testprovider.InstanceClass](map[string]map[string]any{
		"broken": {"spec": "invalid"},
	})
	if err == nil || !strings.Contains(err.Error(), "decode instance class") {
		t.Fatalf("DecodeInstanceClasses() error = %v, want decode failure", err)
	}
}

func TestDecodeJSONValueRoundTrip(t *testing.T) {
	t.Parallel()

	value, err := decodeJSONValue[cpapi.NodeGroup](map[string]any{
		"metadata": map[string]any{"name": "master"},
		"spec":     map[string]any{"nodeType": "CloudPermanent"},
	})
	if err != nil {
		t.Fatalf("DecodeJSONValue() error = %v", err)
	}
	if value.Name != "master" || value.Spec.NodeType != cpapi.NodeTypeCloudPermanent {
		t.Fatalf("DecodeJSONValue() = %#v", value)
	}
}

func TestDecodeJSONValueInvalidTarget(t *testing.T) {
	t.Parallel()

	_, err := decodeJSONValue[int]("not-a-number")
	if err == nil || !strings.Contains(err.Error(), "unmarshal value") {
		t.Fatalf("DecodeJSONValue() error = %v, want unmarshal failure", err)
	}
}

func TestDecodeProviderClusterConfigEmpty(t *testing.T) {
	t.Parallel()
	pcc, err := DecodeProviderClusterConfig[*testprovider.ProviderClusterConfig](nil)
	if err != nil {
		t.Fatalf("DecodeProviderClusterConfig(nil) error = %v", err)
	}
	if pcc != nil {
		t.Fatalf("DecodeProviderClusterConfig(nil) = %#v, want nil", pcc)
	}
}

func TestDecodeProviderClusterConfig(t *testing.T) {
	t.Parallel()
	pcc, err := DecodeProviderClusterConfig[*testprovider.ProviderClusterConfig](map[string]any{
		"apiVersion": "deckhouse.io/v1",
		"kind":       "TestClusterConfiguration",
		"masterNodeGroup": map[string]any{
			"replicas": 3,
		},
		"nodeGroups": []any{
			map[string]any{"name": "worker", "replicas": 1},
		},
	})
	if err != nil {
		t.Fatalf("DecodeProviderClusterConfig() error = %v", err)
	}
	if !pcc.HasMasterNodeGroup() {
		t.Fatal("HasMasterNodeGroup() = false, want true")
	}
	names := pcc.NodeGroupNames()
	if len(names) != 1 || names[0] != "worker" {
		t.Fatalf("NodeGroupNames() = %v, want [worker]", names)
	}
}

func TestDecodeProviderClusterConfigInvalidPayload(t *testing.T) {
	t.Parallel()
	_, err := DecodeProviderClusterConfig[*testprovider.ProviderClusterConfig](map[string]any{
		"masterNodeGroup": "not-an-object",
	})
	if err == nil {
		t.Fatal("DecodeProviderClusterConfig() error = nil, want decode error")
	}
}
