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

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	k8sdynamicfake "k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"

	. "github.com/deckhouse/deckhouse/testing/hooks"
)

type readyPatchCapture struct {
	patch        []byte
	fieldManager string
	force        *bool
}

func recordReadyPatches(f *HookExecutionConfig, capture *readyPatchCapture) {
	dynamicClient := f.KubeClient().Dynamic().(*k8sdynamicfake.FakeDynamicClient)
	dynamicClient.PrependReactor("patch", "infraproviders", func(action k8stesting.Action) (bool, runtime.Object, error) {
		patchAction := action.(k8stesting.PatchAction)
		options := action.(interface {
			GetPatchOptions() metav1.PatchOptions
		}).GetPatchOptions()
		capture.patch = patchAction.GetPatch()
		capture.fieldManager = options.FieldManager
		capture.force = options.Force

		return true, &unstructured.Unstructured{}, nil
	})
}

var _ = Describe("Modules :: cloud-provider-aws :: hooks :: infra_provider_ready ::", func() {
	const (
		providerObject = `
apiVersion: deckhouse.io/v1alpha1
kind: InfraProvider
metadata:
  name: aws
  generation: 7
`
		parametersObject = `
apiVersion: v1
kind: Secret
metadata:
  name: d8-cloud-provider-aws-parameters
  namespace: d8-cloud-provider-aws
  resourceVersion: "42"
data:
  parameters.yaml: e30=
  zones.yaml: W10=
  region: dXMtZWFzdC0x
`
	)

	Context("with InfraProvider support", func() {
		var capture readyPatchCapture

		f := HookExecutionConfigInit(`
global:
  discovery:
    apiVersions:
      - deckhouse.io/v1alpha1/InfraProvider
cloudProviderAws:
  internal: {}
`, `{}`)

		BeforeEach(func() {
			capture = readyPatchCapture{}
			f.KubeExtraCRDs = []CustomCRD{{Group: "deckhouse.io", Version: "v1alpha1", Kind: "InfraProvider"}}
			f.BindingContexts.Set(f.KubeStateSet(providerObject + "\n---\n" + parametersObject))
			recordReadyPatches(f, &capture)
			f.RunHook()
		})

		It("applies Ready with the observed parameters resourceVersion", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(capture.fieldManager).To(Equal("infra-provider-aws"))
			Expect(capture.force).To(BeNil())

			var patch struct {
				Status struct {
					ObservedParametersRV string             `json:"observedParametersRV"`
					Conditions           []metav1.Condition `json:"conditions"`
				} `json:"status"`
			}
			Expect(json.Unmarshal(capture.patch, &patch)).To(Succeed())
			Expect(patch.Status.ObservedParametersRV).To(Equal("42"))
			Expect(patch.Status.Conditions).To(HaveLen(1))
			Expect(patch.Status.Conditions[0].Type).To(Equal("Ready"))
			Expect(patch.Status.Conditions[0].Status).To(Equal(metav1.ConditionTrue))
			Expect(patch.Status.Conditions[0].ObservedGeneration).To(Equal(int64(7)))
		})
	})

	Context("with InfraProvider support and missing parameters Secret", func() {
		var capture readyPatchCapture

		f := HookExecutionConfigInit(`
global:
  discovery:
    apiVersions:
      - deckhouse.io/v1alpha1/InfraProvider
cloudProviderAws:
  internal: {}
`, `{}`)

		BeforeEach(func() {
			capture = readyPatchCapture{}
			f.KubeExtraCRDs = []CustomCRD{{Group: "deckhouse.io", Version: "v1alpha1", Kind: "InfraProvider"}}
			f.BindingContexts.Set(f.KubeStateSet(providerObject))
			recordReadyPatches(f, &capture)
			f.RunHook()
		})

		It("applies Ready=False when parameters Secret is absent", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(capture.fieldManager).To(Equal("infra-provider-aws"))
			Expect(capture.force).To(BeNil())

			var patch struct {
				Status struct {
					Conditions []metav1.Condition `json:"conditions"`
				} `json:"status"`
			}
			Expect(json.Unmarshal(capture.patch, &patch)).To(Succeed())
			Expect(patch.Status.Conditions).To(HaveLen(1))
			Expect(patch.Status.Conditions[0].Type).To(Equal("Ready"))
			Expect(patch.Status.Conditions[0].Status).To(Equal(metav1.ConditionFalse))
		})
	})

	Context("without InfraProvider support", func() {
		var capture readyPatchCapture

		f := HookExecutionConfigInit(`
global:
  discovery:
    apiVersions: []
cloudProviderAws:
  internal: {}
`, `{}`)

		BeforeEach(func() {
			capture = readyPatchCapture{}
			f.BindingContexts.Set(f.KubeStateSet(parametersObject))
			recordReadyPatches(f, &capture)
			f.RunHook()
		})

		It("starts without the InfraProvider CRD and does not write status", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(capture.patch).To(BeNil())
		})
	})
})
