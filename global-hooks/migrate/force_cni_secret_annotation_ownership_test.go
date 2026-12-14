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
	"fmt"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	k8sdynamicfake "k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"

	. "github.com/deckhouse/deckhouse/testing/hooks"
)

// cniSecretMergePatches returns the payloads of merge patches sent to the
// CNI configuration Secret through the fake dynamic client. The fake client
// applies merge patches to the stored object (so the annotation really
// disappears and reappears) but does not recompute managedFields — that is
// apiserver behavior — so the patch payloads are asserted from the recorded
// actions.
func cniSecretMergePatches(f *HookExecutionConfig) []string {
	fakeDynamic := f.KubeClient().Dynamic().(*k8sdynamicfake.FakeDynamicClient)
	patches := make([]string, 0)
	for _, action := range fakeDynamic.Actions() {
		patch, ok := action.(k8stesting.PatchAction)
		if !ok {
			continue
		}
		if patch.GetResource().Resource != "secrets" ||
			patch.GetNamespace() != "kube-system" ||
			patch.GetName() != "d8-cni-configuration" {
			continue
		}
		patches = append(patches, string(patch.GetPatch()))
	}
	return patches
}

var _ = Describe("Global hooks :: migrate :: force_cni_secret_annotation_ownership", func() {
	f := HookExecutionConfigInit(`{}`, `{}`)

	// The annotation exists and is owned by the legacy manager: nelm's
	// adopt-deckhouse-controller-fields gate would prune it.
	const stateLegacyOwned = `
apiVersion: v1
kind: Secret
metadata:
  name: d8-cni-configuration
  namespace: kube-system
  annotations:
    network.deckhouse.io/cni-configuration-source-priority: ModuleConfig
  managedFields:
  - manager: deckhouse-controller
    operation: Update
    apiVersion: v1
    fieldsType: FieldsV1
    fieldsV1:
      f:metadata:
        f:annotations:
          f:network.deckhouse.io/cni-configuration-source-priority: {}
data:
  cni: Y2lsaXVt
`

	// The annotation exists and is owned by the manual-fix manager: nelm eats
	// it even without the gate.
	const stateKubectlEditOwned = `
apiVersion: v1
kind: Secret
metadata:
  name: d8-cni-configuration
  namespace: kube-system
  annotations:
    network.deckhouse.io/cni-configuration-source-priority: ModuleConfig
  managedFields:
  - manager: kubectl-edit
    operation: Update
    apiVersion: v1
    fieldsType: FieldsV1
    fieldsV1:
      f:metadata:
        f:annotations:
          f:network.deckhouse.io/cni-configuration-source-priority: {}
data:
  cni: Y2lsaXVt
`

	// The annotation exists and is already owned by the hook manager: the
	// steady state after a successful migration, nothing to do.
	const stateHookOwned = `
apiVersion: v1
kind: Secret
metadata:
  name: d8-cni-configuration
  namespace: kube-system
  annotations:
    network.deckhouse.io/cni-configuration-source-priority: ModuleConfig
  managedFields:
  - manager: deckhouse-hook
    operation: Update
    apiVersion: v1
    fieldsType: FieldsV1
    fieldsV1:
      f:metadata:
        f:annotations:
          f:network.deckhouse.io/cni-configuration-source-priority: {}
data:
  cni: Y2lsaXVt
`

	// The annotation is absent: check_cni_configuration owns the decision
	// to add it, this hook must not create it.
	const stateNoAnnotation = `
apiVersion: v1
kind: Secret
metadata:
  name: d8-cni-configuration
  namespace: kube-system
  managedFields:
  - manager: deckhouse-controller
    operation: Update
    apiVersion: v1
    fieldsType: FieldsV1
    fieldsV1:
      f:data:
        f:cni: {}
data:
  cni: Y2lsaXVt
`

	assertAnnotationIntact := func() {
		secret := f.KubernetesResource("Secret", "kube-system", "d8-cni-configuration")
		annotations := secret.Field("metadata.annotations").Map()
		Expect(annotations["network.deckhouse.io/cni-configuration-source-priority"].String()).
			To(Equal("ModuleConfig"))
		// The Secret data must stay untouched.
		Expect(secret.Field("data").String()).To(ContainSubstring("Y2lsaXVt"))
	}

	assertNoPatches := func() {
		Expect(cniSecretMergePatches(f)).To(BeEmpty())
	}

	Context("The annotation is owned by a foreign manager", func() {
		Context("legacy deckhouse-controller manager", func() {
			BeforeEach(func() {
				f.KubeStateSet(stateLegacyOwned)
				f.BindingContexts.Set(f.GenerateOnStartupContext())
				f.RunHook()
			})

			It("Must drop and re-add the annotation, keeping the value and the data", func() {
				Expect(f).To(ExecuteSuccessfully())

				// Two merge patches: null, then re-add with the same value.
				patches := cniSecretMergePatches(f)
				Expect(patches).To(HaveLen(2))
				Expect(patches[0]).To(MatchJSON(fmt.Sprintf(
					`{"metadata":{"annotations":{"%s":null}}}`,
					"network.deckhouse.io/cni-configuration-source-priority",
				)))
				Expect(patches[1]).To(MatchJSON(fmt.Sprintf(
					`{"metadata":{"annotations":{"%s":"ModuleConfig"}}}`,
					"network.deckhouse.io/cni-configuration-source-priority",
				)))

				assertAnnotationIntact()
			})
		})

		Context("kubectl-edit manager", func() {
			BeforeEach(func() {
				f.KubeStateSet(stateKubectlEditOwned)
				f.BindingContexts.Set(f.GenerateOnStartupContext())
				f.RunHook()
			})

			It("Must drop and re-add the annotation", func() {
				Expect(f).To(ExecuteSuccessfully())
				patches := cniSecretMergePatches(f)
				Expect(patches).To(HaveLen(2))
				assertAnnotationIntact()
			})
		})
	})

	Context("The annotation is already owned by deckhouse-hook", func() {
		BeforeEach(func() {
			f.KubeStateSet(stateHookOwned)
			f.BindingContexts.Set(f.GenerateOnStartupContext())
			f.RunHook()
		})

		It("Must not patch the secret", func() {
			Expect(f).To(ExecuteSuccessfully())
			assertNoPatches()
			assertAnnotationIntact()
		})
	})

	Context("The annotation is absent", func() {
		BeforeEach(func() {
			f.KubeStateSet(stateNoAnnotation)
			f.BindingContexts.Set(f.GenerateOnStartupContext())
			f.RunHook()
		})

		It("Must not create it and must not patch the secret", func() {
			Expect(f).To(ExecuteSuccessfully())
			assertNoPatches()

			secret := f.KubernetesResource("Secret", "kube-system", "d8-cni-configuration")
			Expect(secret.Field("metadata.annotations").Exists()).To(BeFalse())
		})
	})
})
