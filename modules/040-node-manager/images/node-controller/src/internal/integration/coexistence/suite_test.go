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

package coexistence_test

import (
	"os"
	"path/filepath"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	providercrd "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/crd"
	deckhousev1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
	v1alpha1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1alpha1"
	v1alpha2 "github.com/deckhouse/node-controller/api/deckhouse.io/v1alpha2"
	internalv1alpha1 "github.com/deckhouse/node-controller/api/internal.deckhouse.io/v1alpha1"
	"github.com/deckhouse/node-controller/internal/cloudprovider"
	_ "github.com/deckhouse/node-controller/internal/controller/draining"
	_ "github.com/deckhouse/node-controller/internal/controller/nodeconfig"
	_ "github.com/deckhouse/node-controller/internal/controller/nodeoperation"
	_ "github.com/deckhouse/node-controller/internal/controller/updateapproval"
	ua "github.com/deckhouse/node-controller/internal/controller/updateapproval/common"
	"github.com/deckhouse/node-controller/internal/testenv"
)

var (
	suite     *testenv.Suite
	k8sClient client.Client
)

func TestCoexistenceControllerEnvtest(t *testing.T) {
	if !testenv.AssetsAvailable() {
		t.Skip("envtest assets not found; run `make envtest` (or set KUBEBUILDER_ASSETS) to run the integration suite")
	}

	RegisterFailHandler(Fail)
	RunSpecs(t, "Drain Coexistence Controller Envtest Suite")
}

var _ = BeforeSuite(func() {
	By("bootstrapping envtest with draining, nodeoperation, updateapproval and nodeconfig controllers")

	infraProviderCRD := filepath.Join(GinkgoT().TempDir(), "infraprovider.yaml")
	Expect(os.WriteFile(infraProviderCRD, providercrd.YAML(), 0o600)).To(Succeed())

	var stop func()

	suite, stop = testenv.StartSuite(GinkgoWriter,
		[]func(*k8sruntime.Scheme) error{
			deckhousev1.AddToScheme,
			v1alpha1.AddToScheme,
			v1alpha2.AddToScheme,
			internalv1alpha1.AddToScheme,
			func(scheme *k8sruntime.Scheme) error {
				cloudprovider.AddInfraProviderToScheme(scheme)
				return nil
			},
		},
		append(testenv.CRDPaths(
			testenv.WithNodeGroupCRDFile(),
			testenv.WithInstanceCRDFile(),
			testenv.WithNodeManager(testenv.NodeOperationCRDFile),
			testenv.WithNodeManager(testenv.NodeConfigCRDFile),
			testenv.WithNodeManager(testenv.NodeExtensionRequestCRDFile),
			testenv.WithNodeManager(testenv.NodeGroupExtensionRequestCRDFile),
			testenv.WithNodeManager(testenv.NodeStaticPodRequestCRDFile),
		), infraProviderCRD)...,
	)
	DeferCleanup(stop)

	k8sClient = suite.Client

	ns := &corev1.Namespace{}
	ns.Name = ua.MachineNamespace
	Expect(client.IgnoreAlreadyExists(k8sClient.Create(suite.Ctx, ns))).To(Succeed())

	secret := &corev1.Secret{}
	secret.Name = ua.ConfigurationChecksumsSecretName
	secret.Namespace = ua.MachineNamespace
	// Production cache scopes machine-namespace Secret informers by app=bashible-apiserver.
	secret.Labels = map[string]string{"app": "bashible-apiserver"}
	secret.Data = map[string][]byte{}
	Expect(client.IgnoreAlreadyExists(k8sClient.Create(suite.Ctx, secret))).To(Succeed())
})

var _ = JustAfterEach(func() {
	if testenv.DebugEnabled() {
		testenv.KubectlDumpNodeObjects(GinkgoWriter, suite.Env, suite.Config, CurrentSpecReport().LeafNodeText)
	}
})
