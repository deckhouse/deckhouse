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

package hooks

import (
	"encoding/json"
	"testing"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"

	. "github.com/deckhouse/deckhouse/testing/hooks"
)

func TestPublishAPIConfigUnmarshalJSON_SupportsLegacyEnable(t *testing.T) {
	t.Parallel()

	var config Config
	if err := json.Unmarshal([]byte(`{"enable":true}`), &config); err != nil {
		t.Fatalf("unmarshal config: %v", err)
	}

	if config.Enabled == nil {
		t.Fatal("expected enabled value to be populated from legacy enable")
	}
	if !*config.Enabled {
		t.Fatalf("expected enabled=true, got %v", *config.Enabled)
	}
}

func TestPublishAPIConfigUnmarshalJSON_PrefersEnabledOverLegacyEnable(t *testing.T) {
	t.Parallel()

	var config Config
	if err := json.Unmarshal([]byte(`{"enabled":true,"enable":false}`), &config); err != nil {
		t.Fatalf("unmarshal config: %v", err)
	}

	if config.Enabled == nil {
		t.Fatal("expected enabled value to be populated")
	}
	if !*config.Enabled {
		t.Fatalf("expected enabled=true to win over legacy enable, got %v", *config.Enabled)
	}
}

var _ = Describe("Control plane manager hooks :: publish api from cm ::", func() {
	const (
		ingressConfigPath = "controlPlaneManager.apiserver.publishAPI.ingress"
		migrationCM       = `
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: d8-publishapi-config-migration
  namespace: kube-system
data:
  config: '{"enabled":true,"ingressClass":"from-cm"}'
`
	)

	f := HookExecutionConfigInit(`{"controlPlaneManager":{"apiserver":{"publishAPI":{"ingress":{}}},"internal":{}}}`, `{}`)

	Context("Settings hold only the schema defaults", func() {
		BeforeEach(func() {
			f.KubeStateSet(migrationCM)
			f.BindingContexts.Set(f.GenerateBeforeHelmContext())
			f.ConfigValuesSetFromYaml(ingressConfigPath, []byte(`{"enabled":false,"addKubeconfigGeneratorEntry":true,"https":{"mode":"SelfSigned","global":{}}}`))
			f.RunHook()
		})

		It("Takes the settings from the migration ConfigMap", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet(ingressConfigPath + ".enabled").Bool()).To(BeTrue())
			Expect(f.ValuesGet(ingressConfigPath + ".ingressClass").String()).To(Equal("from-cm"))
		})
	})

	Context("Settings are switched back to the schema defaults without the migration ConfigMap", func() {
		BeforeEach(func() {
			f.KubeStateSet("")
			f.BindingContexts.Set(f.GenerateBeforeHelmContext())
			f.ConfigValuesSetFromYaml(ingressConfigPath, []byte(`{"enabled":true}`))
			f.RunHook()
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet(ingressConfigPath + ".enabled").Bool()).To(BeTrue())

			f.ConfigValuesSetFromYaml(ingressConfigPath, []byte(`{"enabled":false}`))
			f.RunHook()
		})

		It("Takes the settings from the ModuleConfig", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet(ingressConfigPath + ".enabled").Bool()).To(BeFalse())
		})
	})

	Context("Settings differ from the schema defaults", func() {
		BeforeEach(func() {
			f.KubeStateSet(migrationCM)
			f.BindingContexts.Set(f.GenerateBeforeHelmContext())
			f.ConfigValuesSetFromYaml(ingressConfigPath, []byte(`{"enabled":true,"ingressClass":"from-mc","https":{"mode":"SelfSigned","global":{}}}`))
			f.RunHook()
		})

		It("Takes the settings from the ModuleConfig", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(f.ValuesGet(ingressConfigPath + ".ingressClass").String()).To(Equal("from-mc"))
			Expect(f.ValuesGet(ingressConfigPath + ".addKubeconfigGeneratorEntry").Bool()).To(BeTrue())
		})
	})
})
