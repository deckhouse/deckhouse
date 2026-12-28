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
	"path/filepath"

	"github.com/flant/addon-operator/pkg/values/validation"
	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	k8sdynamicfake "k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"

	addonutils "github.com/deckhouse/deckhouse/deckhouse-controller/pkg/addonutils"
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

func useCurrentGlobalSchemas(f *HookExecutionConfig) {
	configBytes, valuesBytes, err := addonutils.ReadOpenAPIFiles(filepath.Join("..", "..", "..", "global-hooks", "openapi"))
	Expect(err).NotTo(HaveOccurred())
	storage, err := validation.NewSchemaStorage(configBytes, valuesBytes)
	Expect(err).NotTo(HaveOccurred())
	f.ValuesValidator.GlobalSchemaStorage = storage
}

var _ = Describe("Modules :: cloud-provider-azure :: hooks :: infra_provider_ready ::", func() {
	const (
		providerObject = `
apiVersion: deckhouse.io/v1alpha1
kind: InfraProvider
metadata:
  name: azure
  generation: 7
`
		parametersObject = `
apiVersion: v1
kind: Secret
metadata:
  name: d8-cloud-provider-azure-parameters
  namespace: d8-cloud-provider-azure
  resourceVersion: "42"
data:
  parameters.yaml: dGVzdC12YWx1ZQ==
`
	)

	Context("with InfraProvider support", func() {
		var capture readyPatchCapture

		f := HookExecutionConfigInit(`
global:
  discovery:
    apiVersions:
      - deckhouse.io/v1alpha1/InfraProvider
cloudProviderAzure:
  internal: {}
`, `{}`)

		BeforeEach(func() {
			useCurrentGlobalSchemas(f)
			capture = readyPatchCapture{}
			f.KubeExtraCRDs = []CustomCRD{{Group: "deckhouse.io", Version: "v1alpha1", Kind: "InfraProvider"}}
			f.BindingContexts.Set(f.KubeStateSet(providerObject + "\n---\n" + parametersObject))
			recordReadyPatches(f, &capture)
			f.RunHook()
		})

		It("applies Ready with the observed parameters resourceVersion", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(capture.fieldManager).To(Equal("infra-provider-azure"))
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
cloudProviderAzure:
  internal: {}
`, `{}`)

		BeforeEach(func() {
			useCurrentGlobalSchemas(f)
			capture = readyPatchCapture{}
			f.KubeExtraCRDs = []CustomCRD{{Group: "deckhouse.io", Version: "v1alpha1", Kind: "InfraProvider"}}
			f.BindingContexts.Set(f.KubeStateSet(providerObject))
			recordReadyPatches(f, &capture)
			f.RunHook()
		})

		It("applies Ready=False when parameters Secret is absent", func() {
			Expect(f).To(ExecuteSuccessfully())
			Expect(capture.fieldManager).To(Equal("infra-provider-azure"))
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
cloudProviderAzure:
  internal: {}
`, `{}`)

		BeforeEach(func() {
			useCurrentGlobalSchemas(f)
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
