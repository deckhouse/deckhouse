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

package infraprovider_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"
	providercrd "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/crd"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"github.com/deckhouse/node-controller/internal/cloudprovider"
	_ "github.com/deckhouse/node-controller/internal/controller/infraprovider"
	"github.com/deckhouse/node-controller/internal/testenv"
)

var (
	testEnv   *envtest.Environment
	cfg       *rest.Config
	k8sClient client.Client
	suiteCtx  context.Context
	cancel    context.CancelFunc
)

// User story: As a cluster operator, I want node-controller to validate each provider engine independently, so that a partial provider release cannot mutate machines or make me lose a working engine.
func TestInfraProviderControllerEnvtest(t *testing.T) {
	if !testenv.AssetsAvailable() {
		t.Skip("envtest assets not found; run `make envtest` or set KUBEBUILDER_ASSETS")
	}

	RegisterFailHandler(Fail)
	RunSpecs(t, "InfraProvider Controller Envtest Suite")
}

var _ = BeforeSuite(func() {
	testenv.SetupLogger(GinkgoWriter)

	suiteCtx, cancel = context.WithCancel(context.Background())

	scheme := runtime.NewScheme()
	Expect(clientgoscheme.AddToScheme(scheme)).To(Succeed())
	cloudprovider.AddInfraProviderToScheme(scheme)

	crdPath := filepath.Join(GinkgoT().TempDir(), "infraprovider.yaml")
	Expect(os.WriteFile(crdPath, providercrd.YAML(), 0o600)).To(Succeed())

	var err error

	testEnv, cfg, k8sClient, err = testenv.Start(scheme, crdPath, filepath.Join("testdata", "engine-crds.yaml"))
	Expect(err).NotTo(HaveOccurred())

	mgr, err := testenv.NewManager(suiteCtx, cfg, scheme)
	Expect(err).NotTo(HaveOccurred())

	go func() {
		defer GinkgoRecover()

		Expect(mgr.Start(suiteCtx)).To(Succeed())
	}()

	Expect(mgr.GetCache().WaitForCacheSync(suiteCtx)).To(BeTrue())
})

var _ = AfterSuite(func() {
	if cancel != nil {
		cancel()
	}

	if testEnv != nil {
		Expect(testEnv.Stop()).To(Succeed())
	}
})

var _ = Describe("InfraProvider validation", func() {
	It("isolates per-engine digests when CAPI is NotFound", func() {
		name := testenv.UniqueName("isolated")
		provider := newProvider(name, true, true)
		parameters, capiSecret, mcmSecret := providerSecrets(name, "release-a")
		parameters.ResourceVersion = ""
		Expect(k8sClient.Create(suiteCtx, parameters)).To(Succeed())
		Expect(k8sClient.Create(suiteCtx, mcmSecret)).To(Succeed())
		Expect(k8sClient.Create(suiteCtx, provider)).To(Succeed())

		Eventually(func(g Gomega) {
			got := getProvider(g, name)
			g.Expect(condition(got, v1alpha1.ConditionMCMAccepted).Status).To(Equal(metav1.ConditionTrue))
			g.Expect(condition(got, v1alpha1.ConditionCAPIAccepted).Status).To(Equal(metav1.ConditionFalse))
			g.Expect(condition(got, v1alpha1.ConditionAccepted).Status).To(Equal(metav1.ConditionTrue))
			g.Expect(got.Status.ObservedEngineDigests.MCM).NotTo(BeEmpty())
			g.Expect(got.Status.ObservedEngineDigests.CAPI).To(ContainSubstring("NotFound"))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		got := getProvider(NewGomegaWithT(GinkgoT()), name)
		snapshot, err := cloudprovider.LoadValidatedSnapshot(suiteCtx, got, cloudprovider.SecretReader{Reader: k8sClient}, k8sClient)
		Expect(err).NotTo(HaveOccurred())
		Expect(cloudprovider.NewOperationGate(snapshot, "mcm").AllowCreateUpdate()).To(BeFalse(), "Ready and observedParametersRV are not published yet")
		Expect(cloudprovider.NewOperationGate(snapshot, "capi").AllowCredentialsRepair()).To(BeFalse())
		Expect(k8sClient.Create(suiteCtx, capiSecret)).To(Succeed())
	})

	It("distinguishes module downgrade from lost Secrets on a dual-publishing module", func() {
		name := testenv.UniqueName("downgrade")
		provider := newProvider(name, false, true)
		Expect(k8sClient.Create(suiteCtx, provider)).To(Succeed())

		legacy := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
			Namespace: cloudprovider.RegistrationSecretNamespace,
			Name:      cloudprovider.RegistrationSecretBaseName,
		}}
		Expect(k8sClient.Create(suiteCtx, legacy)).To(Succeed())

		got := getProvider(NewGomegaWithT(GinkgoT()), name)
		snapshot, err := cloudprovider.LoadValidatedSnapshot(suiteCtx, got, cloudprovider.SecretReader{Reader: k8sClient}, k8sClient)
		Expect(err).NotTo(HaveOccurred())
		Expect(cloudprovider.NewOperationGate(snapshot, "mcm").IsModuleDowngraded()).To(BeTrue(),
			"common error: %v; parameters: %#v; parameters error: %v; engines: %#v; spec: %#v; legacy annotations: %v",
			snapshot.CommonError, snapshot.Parameters, snapshot.ParametersError, snapshot.Engines, snapshot.Provider.Spec, legacy.Annotations)
		Expect(cloudprovider.NewOperationGate(snapshot, "mcm").AllowCreateUpdate()).To(BeTrue())

		legacy.Annotations = map[string]string{v1alpha1.AnnotationDualPublish: "true"}
		Expect(k8sClient.Update(suiteCtx, legacy)).To(Succeed())
		snapshot, err = cloudprovider.LoadValidatedSnapshot(suiteCtx, got, cloudprovider.SecretReader{Reader: k8sClient}, k8sClient)
		Expect(err).NotTo(HaveOccurred())
		Expect(cloudprovider.NewOperationGate(snapshot, "mcm").IsModuleDowngraded()).To(BeFalse())
		Expect(cloudprovider.NewOperationGate(snapshot, "mcm").AllowCreateUpdate()).To(BeFalse())
		Eventually(func(g Gomega) {
			g.Expect(condition(getProvider(g, name), v1alpha1.ConditionAccepted).Status).To(Equal(metav1.ConditionFalse))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	It("rejects a second provider while keeping the incumbent", func() {
		first := newProvider(testenv.UniqueName("incumbent"), false, true)
		firstParameters, _, firstMCM := providerSecrets(first.Name, "release-a")
		Expect(k8sClient.Create(suiteCtx, firstParameters)).To(Succeed())
		Expect(k8sClient.Create(suiteCtx, firstMCM)).To(Succeed())
		Expect(k8sClient.Create(suiteCtx, first)).To(Succeed())
		Eventually(func(g Gomega) {
			accepted := condition(getProvider(g, first.Name), v1alpha1.ConditionAccepted)
			g.Expect(accepted.Status).To(Equal(metav1.ConditionTrue), accepted.Message)
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		second := newProvider(testenv.UniqueName("second"), false, true)
		Expect(k8sClient.Create(suiteCtx, second)).To(Succeed())
		Eventually(func(g Gomega) {
			accepted := condition(getProvider(g, second.Name), v1alpha1.ConditionAccepted)
			g.Expect(accepted.Status).To(Equal(metav1.ConditionFalse))
			g.Expect(accepted.Reason).To(Equal(v1alpha1.ReasonMultipleProvidersNotSupported))
			g.Expect(condition(getProvider(g, first.Name), v1alpha1.ConditionAccepted).Status).To(Equal(metav1.ConditionTrue))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	It("updates Ready and Accepted concurrently through SSA without stealing fields", func() {
		name := testenv.UniqueName("ssa")
		provider := newProvider(name, false, true)
		parameters, _, mcmSecret := providerSecrets(name, "release-a")
		parameters.ResourceVersion = ""
		Expect(k8sClient.Create(suiteCtx, parameters)).To(Succeed())
		Expect(k8sClient.Create(suiteCtx, mcmSecret)).To(Succeed())
		Expect(k8sClient.Create(suiteCtx, provider)).To(Succeed())

		ready := &v1alpha1.InfraProvider{
			TypeMeta:   metav1.TypeMeta{APIVersion: "deckhouse.io/v1alpha1", Kind: "InfraProvider"},
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Status: v1alpha1.InfraProviderStatus{
				ObservedParametersRV: parameters.ResourceVersion,
				Conditions: []metav1.Condition{{
					Type: v1alpha1.ConditionReady, Status: metav1.ConditionTrue,
					ObservedGeneration: 1, LastTransitionTime: metav1.Now(), Reason: "ProviderHealthy", Message: "healthy",
				}},
			},
		}
		Expect(k8sClient.Status().Patch(suiteCtx, ready, client.Apply, client.FieldOwner("infra-provider-"+name))).To(Succeed())

		Eventually(func(g Gomega) {
			got := getProvider(g, name)
			accepted := condition(got, v1alpha1.ConditionAccepted)
			g.Expect(accepted.Status).To(Equal(metav1.ConditionTrue), accepted.Message)
			g.Expect(condition(got, v1alpha1.ConditionReady).Status).To(Equal(metav1.ConditionTrue))
			g.Expect(got.Status.ObservedParametersRV).To(Equal(parameters.ResourceVersion))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())

		got := getProvider(NewGomegaWithT(GinkgoT()), name)
		snapshot, err := cloudprovider.LoadValidatedSnapshot(suiteCtx, got, cloudprovider.SecretReader{Reader: k8sClient}, k8sClient)
		Expect(err).NotTo(HaveOccurred())
		Expect(cloudprovider.NewOperationGate(snapshot, "mcm").AllowCreateUpdate()).To(BeTrue())
	})

	It("keeps MCM accepted when only the CAPI apiVersion is malformed", func() {
		name := testenv.UniqueName("capi-version")
		provider := newProvider(name, true, true)
		provider.Spec.Machines.Engines.CAPI.InfrastructureCluster.APIVersion = "infrastructure.cluster.x-k8s.io/v1alpha1/invalid"
		parameters, capiSecret, mcmSecret := providerSecrets(name, "release-a")

		Expect(k8sClient.Create(suiteCtx, parameters)).To(Succeed())
		Expect(k8sClient.Create(suiteCtx, capiSecret)).To(Succeed())
		Expect(k8sClient.Create(suiteCtx, mcmSecret)).To(Succeed())
		Expect(k8sClient.Create(suiteCtx, provider)).To(Succeed())

		Eventually(func(g Gomega) {
			got := getProvider(g, name)
			accepted := condition(got, v1alpha1.ConditionAccepted)
			g.Expect(accepted.Status).To(Equal(metav1.ConditionTrue), accepted.Message)
			g.Expect(condition(got, v1alpha1.ConditionMCMAccepted).Status).To(Equal(metav1.ConditionTrue))
			g.Expect(condition(got, v1alpha1.ConditionCAPIAccepted).Status).To(Equal(metav1.ConditionFalse))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	It("rejects an unserved InstanceClass kind", func() {
		name := testenv.UniqueName("class-kind")
		provider := newProvider(name, false, true)
		provider.Spec.Machines.InstanceClass.Kind = "MissingInstanceClass"
		parameters, _, mcmSecret := providerSecrets(name, "release-a")
		Expect(k8sClient.Create(suiteCtx, parameters)).To(Succeed())
		Expect(k8sClient.Create(suiteCtx, mcmSecret)).To(Succeed())
		Expect(k8sClient.Create(suiteCtx, provider)).To(Succeed())

		Eventually(func(g Gomega) {
			got := getProvider(g, name)
			accepted := condition(got, v1alpha1.ConditionAccepted)
			g.Expect(accepted.Status).To(Equal(metav1.ConditionFalse))
			g.Expect(accepted.Reason).To(Equal(v1alpha1.ReasonKindNotServed), accepted.Message)
			g.Expect(condition(got, v1alpha1.ConditionMCMAccepted).Reason).To(Equal(v1alpha1.ReasonKindNotServed))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	It("rejects malformed MCM template syntax", func() {
		name := testenv.UniqueName("mcm-template")
		provider := newProvider(name, false, true)
		parameters, _, mcmSecret := providerSecrets(name, "release-a")
		mcmSecret.Data["machine-class.yaml"] = []byte("metadata:\n  name: {{ .nodeGroup.name")

		Expect(k8sClient.Create(suiteCtx, parameters)).To(Succeed())
		Expect(k8sClient.Create(suiteCtx, mcmSecret)).To(Succeed())
		Expect(k8sClient.Create(suiteCtx, provider)).To(Succeed())

		Eventually(func(g Gomega) {
			accepted := condition(getProvider(g, name), v1alpha1.ConditionMCMAccepted)
			g.Expect(accepted.Status).To(Equal(metav1.ConditionFalse))
			g.Expect(accepted.Reason).To(Equal(v1alpha1.ReasonInvalidTemplate), accepted.Message)
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	It("rejects an invalid mcmParams duration", func() {
		name := testenv.UniqueName("mcm-params")
		provider := newProvider(name, false, true)
		parameters, _, mcmSecret := providerSecrets(name, "release-a")
		parameters.Data[v1alpha1.SecretKeyMCMParams] = []byte("machineSafetyOrphanVMsPeriod: forever\n")
		Expect(k8sClient.Create(suiteCtx, parameters)).To(Succeed())
		Expect(k8sClient.Create(suiteCtx, mcmSecret)).To(Succeed())
		Expect(k8sClient.Create(suiteCtx, provider)).To(Succeed())

		Eventually(func(g Gomega) {
			accepted := condition(getProvider(g, name), v1alpha1.ConditionMCMAccepted)
			g.Expect(accepted.Status).To(Equal(metav1.ConditionFalse))
			g.Expect(accepted.Reason).To(Equal(v1alpha1.ReasonInvalidConfiguration), accepted.Message)
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})

	It("rejects cloudConfigMounts that is not a YAML list", func() {
		name := testenv.UniqueName("mounts")
		provider := newProvider(name, false, true)
		parameters, _, mcmSecret := providerSecrets(name, "release-a")
		parameters.Data[v1alpha1.SecretKeyCloudConfigMounts] = []byte("not-a-list\n")
		Expect(k8sClient.Create(suiteCtx, parameters)).To(Succeed())
		Expect(k8sClient.Create(suiteCtx, mcmSecret)).To(Succeed())
		Expect(k8sClient.Create(suiteCtx, provider)).To(Succeed())

		Eventually(func(g Gomega) {
			accepted := condition(getProvider(g, name), v1alpha1.ConditionAccepted)
			g.Expect(accepted.Status).To(Equal(metav1.ConditionFalse))
			g.Expect(accepted.Reason).To(Equal(v1alpha1.ReasonInvalidConfiguration), accepted.Message)
			g.Expect(condition(getProvider(g, name), v1alpha1.ConditionMCMAccepted).Status).To(Equal(metav1.ConditionFalse))
		}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(Succeed())
	})
})

func newProvider(name string, withCAPI, withMCM bool) *v1alpha1.InfraProvider {
	provider := &v1alpha1.InfraProvider{
		TypeMeta: metav1.TypeMeta{APIVersion: "deckhouse.io/v1alpha1", Kind: "InfraProvider"},
		ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Annotations: map[string]string{v1alpha1.AnnotationReleaseRevision: "release-a"},
		},
		Spec: v1alpha1.InfraProviderSpec{Machines: v1alpha1.MachinesSpec{
			InstanceClass: v1alpha1.InstanceClassSpec{Kind: "TestInstanceClass"},
		}},
	}
	if withCAPI {
		provider.Spec.Machines.Engines.CAPI = &v1alpha1.CAPIEngineSpec{
			InfrastructureCluster: v1alpha1.InfrastructureClusterSpec{
				APIVersion: "infrastructure.cluster.x-k8s.io/v1alpha1", Kind: "TestCluster",
			},
			MachineTemplate: v1alpha1.MachineTemplateSpec{
				APIVersion: "infrastructure.cluster.x-k8s.io/v1alpha1", Kind: "TestMachineTemplate",
			},
		}
	}

	if withMCM {
		provider.Spec.Machines.Engines.MCM = &v1alpha1.MCMEngineSpec{
			MachineClass: v1alpha1.MachineClassSpec{Kind: "TestMachineClass"},
		}
	}

	return provider
}

func providerSecrets(name, revision string) (parameters, capiSecret, mcmSecret *corev1.Secret) {
	annotations := map[string]string{v1alpha1.AnnotationReleaseRevision: revision}
	namespace := "d8-cloud-provider-" + name
	Expect(k8sClient.Create(suiteCtx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespace}})).To(Succeed())
	parameters = &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
		Namespace: namespace, Name: "d8-cloud-provider-" + name + "-parameters", Annotations: annotations,
	}, Data: map[string][]byte{
		v1alpha1.SecretKeyParametersYAML: []byte("image: test\n"),
		v1alpha1.SecretKeyZonesYAML:      []byte("- zone-a\n"),
		v1alpha1.SecretKeyRegion:         []byte("region-a"),
	}}
	capiSecret = &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
		Namespace: namespace, Name: "d8-cloud-provider-" + name + "-capi", Annotations: annotations,
	}, Data: map[string][]byte{
		"cluster.yaml":  []byte("version: v1\ntemplate: |\n  apiVersion: infrastructure.cluster.x-k8s.io/v1alpha1\n  kind: TestCluster\n  metadata:\n    name: " + name + "\n"),
		"template.yaml": []byte("version: v2\nrolloutFields: [image]\ntemplate: |\n  apiVersion: infrastructure.cluster.x-k8s.io/v1alpha1\n  kind: TestMachineTemplate\n  spec: {}\n"),
	}}
	mcmSecret = &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
		Namespace: namespace, Name: "d8-cloud-provider-" + name + "-mcm", Annotations: annotations,
	}, Data: map[string][]byte{
		"machine-class.yaml":                         []byte("apiVersion: machine.sapcloud.io/v1alpha1\nkind: TestMachineClass\nmetadata:\n  name: test\n"),
		"machine-class.checksum":                     []byte("{{ .nodeGroup.name }}"),
		"config-for-machine-controller-manager.yaml": []byte("credential: dGVzdC12YWx1ZQ==\n"),
	}}

	return parameters, capiSecret, mcmSecret
}

func getProvider(g Gomega, name string) *v1alpha1.InfraProvider {
	provider := &v1alpha1.InfraProvider{}
	g.Expect(k8sClient.Get(suiteCtx, types.NamespacedName{Name: name}, provider)).To(Succeed())

	return provider
}

func condition(provider *v1alpha1.InfraProvider, conditionType string) metav1.Condition {
	found := apimeta.FindStatusCondition(provider.Status.Conditions, conditionType)
	if found == nil {
		return metav1.Condition{}
	}

	return *found
}

var _ = AfterEach(func() {
	providers := &cloudprovider.InfraProviderList{}
	if err := k8sClient.List(suiteCtx, providers); err != nil {
		return
	}

	for i := range providers.Items {
		provider := &providers.Items[i]
		if err := k8sClient.Delete(suiteCtx, provider); err != nil && !apierrors.IsNotFound(err) {
			continue
		}
	}

	secrets := &corev1.SecretList{}
	if err := k8sClient.List(suiteCtx, secrets); err == nil {
		for i := range secrets.Items {
			secret := &secrets.Items[i]
			if secret.Namespace == "kube-system" && secret.Name != cloudprovider.RegistrationSecretBaseName {
				continue
			}

			_ = k8sClient.Delete(suiteCtx, secret)
		}
	}

	Eventually(func() int {
		remaining := &cloudprovider.InfraProviderList{}
		if err := k8sClient.List(suiteCtx, remaining); err != nil {
			return -1
		}

		return len(remaining.Items)
	}, testenv.EventuallyTimeout, testenv.EventuallyPoll).Should(BeZero())
})

var _ = Describe("operation gate freshness", func() {
	It("blocks a stale Accepted status even when it says True", func() {
		name := testenv.UniqueName("stale")
		provider := newProvider(name, false, true)
		parameters, _, mcmSecret := providerSecrets(name, "release-a")
		parameters.ResourceVersion = "10"
		mcmSecret.UID = "mcm-uid"
		mcmSecret.ResourceVersion = "11"
		provider.Status = v1alpha1.InfraProviderStatus{
			ObservedParametersRV:  "10",
			ObservedEngineDigests: v1alpha1.EngineDigests{MCM: "stale"},
			Conditions: []metav1.Condition{
				{Type: v1alpha1.ConditionAccepted, Status: metav1.ConditionTrue},
				{Type: v1alpha1.ConditionMCMAccepted, Status: metav1.ConditionTrue},
				{Type: v1alpha1.ConditionReady, Status: metav1.ConditionTrue},
			},
		}
		reader := fakeProviderReader{objects: []client.Object{parameters, mcmSecret}}
		snapshot, err := cloudprovider.LoadValidatedSnapshot(suiteCtx, provider, cloudprovider.SecretReader{Reader: reader}, reader)
		Expect(err).NotTo(HaveOccurred())
		Expect(cloudprovider.NewOperationGate(snapshot, "mcm").AllowCreateUpdate()).To(BeFalse())
	})
})

type fakeProviderReader struct {
	objects []client.Object
}

func (r fakeProviderReader) Get(_ context.Context, key client.ObjectKey, obj client.Object, _ ...client.GetOption) error {
	for _, object := range r.objects {
		if object.GetNamespace() == key.Namespace && object.GetName() == key.Name {
			return ctrlclientCopy(object, obj)
		}
	}

	return apierrors.NewNotFound(corev1.Resource("secrets"), key.Name)
}

func (r fakeProviderReader) List(_ context.Context, _ client.ObjectList, _ ...client.ListOption) error {
	return nil
}

func ctrlclientCopy(from, to client.Object) error {
	switch target := to.(type) {
	case *corev1.Secret:
		source, ok := from.(*corev1.Secret)
		if !ok {
			return apierrors.NewNotFound(corev1.Resource("secrets"), from.GetName())
		}

		*target = *source.DeepCopy()

		return nil
	default:
		return apierrors.NewNotFound(corev1.Resource("objects"), from.GetName())
	}
}
