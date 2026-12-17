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
	"context"
	"errors"
	"fmt"

	. "github.com/onsi/ginkgo"
	"github.com/onsi/ginkgo/extensions/table"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	typedv1 "k8s.io/client-go/kubernetes/typed/core/v1"
	clienttesting "k8s.io/client-go/testing"

	"github.com/deckhouse/deckhouse/go_lib/dependency"
	. "github.com/deckhouse/deckhouse/testing/hooks"
)

var _ = Describe("Modules :: multitenancy-manager :: hooks :: release_namespace_heritage ::", func() {
	f := HookExecutionConfigInit(`{"multitenancyManager":{"internal":{"admissionWebhookCert":{}}}}`, `{}`)
	originalClient := newCleanupClient
	var kube *fake.Clientset

	BeforeEach(func() {
		kube = fake.NewClientset()
		newCleanupClient = func(dependency.Container) (typedv1.CoreV1Interface, error) { return kube.CoreV1(), nil }
		f.BindingContexts.Set(f.KubeStateSet(""), f.GenerateAfterDeleteHelmContext())
	})
	AfterEach(func() { newCleanupClient = originalClient })

	It("removes only the module's heritage label and preserves the project identity for the next enable", func() {
		Expect(f.GoHook.GetConfig().OnAfterDeleteHelm).NotTo(BeNil())
		namespaces := kube.CoreV1().Namespaces()
		ctx := context.Background()
		for name, labels := range map[string]map[string]string{
			"team":       {"heritage": "multitenancy-manager", "projects.deckhouse.io/project": "team", "projects.deckhouse.io/adopted": "true", "env": "prod"},
			"team-dev":   {"heritage": "multitenancy-manager", "projects.deckhouse.io/project": "team", "projects.deckhouse.io/project-namespace": "dev"},
			"legacy":     {"heritage": "multitenancy-manager"},
			"system":     {"heritage": "deckhouse"},
			"monitoring": {"heritage": "upmeter"},
			"plain":      {"env": "test"},
		} {
			_, err := namespaces.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
				Name: name, UID: types.UID(name + "-uid"), Labels: labels, Annotations: map[string]string{"example.org/key": "keep"},
			}}, metav1.CreateOptions{})
			Expect(err).NotTo(HaveOccurred())
		}
		before, err := namespaces.List(ctx, metav1.ListOptions{})
		Expect(err).NotTo(HaveOccurred())
		f.RunHook()
		Expect(f).To(ExecuteSuccessfully())

		for i := range before.Items {
			want := &before.Items[i]
			if want.Labels["heritage"] == "multitenancy-manager" {
				delete(want.Labels, "heritage")
			}
			got, err := namespaces.Get(ctx, want.Name, metav1.GetOptions{})
			Expect(err).NotTo(HaveOccurred())
			Expect(got.Labels).To(Equal(want.Labels), want.Name)
			Expect(got.UID).To(Equal(want.UID))
			Expect(got.Annotations).To(Equal(want.Annotations))
		}

		events, err := kube.CoreV1().Events(metav1.NamespaceDefault).List(ctx, metav1.ListOptions{})
		Expect(err).NotTo(HaveOccurred())
		Expect(events.Items).To(BeEmpty())

		kube.ClearActions()
		f.RunHook()
		Expect(f).To(ExecuteSuccessfully())
		for _, action := range kube.Actions() {
			Expect(action.GetVerb()).To(Equal("list"))
		}
	})

	It("finishes afterDeleteHelm when the namespace list is unavailable", func() {
		kube.PrependReactor("list", "namespaces", func(clienttesting.Action) (bool, runtime.Object, error) {
			return true, nil, errors.New("cannot list namespaces")
		})
		f.RunHook()
		Expect(f).To(ExecuteSuccessfully())
	})

	It("finishes afterDeleteHelm even when the cleanup warning cannot be recorded", func() {
		kube.PrependReactor("list", "namespaces", func(clienttesting.Action) (bool, runtime.Object, error) {
			return true, nil, errors.New("cannot list namespaces")
		})
		events := 0
		kube.PrependReactor("create", "events", func(clienttesting.Action) (bool, runtime.Object, error) {
			events++
			return true, nil, errors.New("cannot create event")
		})
		f.RunHook()
		Expect(f).To(ExecuteSuccessfully())
		Expect(events).To(Equal(1))
	})

	table.DescribeTable("finishes afterDeleteHelm and visits the next page despite permanent denials", func(denied int) {
		first := &corev1.NamespaceList{ListMeta: metav1.ListMeta{Continue: "next"}}
		last := &corev1.NamespaceList{}
		for i := 0; i < 251; i++ {
			name := fmt.Sprintf("team-%03d", i)
			ns := corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
				Name: name, UID: types.UID(name), Labels: map[string]string{"heritage": "multitenancy-manager"},
			}}
			Expect(kube.Tracker().Add(&ns)).To(Succeed())
			if i < 250 {
				first.Items = append(first.Items, ns)
			} else {
				last.Items = append(last.Items, ns)
			}
		}
		kube.PrependReactor("list", "namespaces", func(action clienttesting.Action) (bool, runtime.Object, error) {
			if action.(clienttesting.ListActionImpl).GetListOptions().Continue == "next" {
				return true, last, nil
			}
			return true, first, nil
		})
		// The fake client serializes calls to the reactors.
		attempts := make(map[string]int)
		kube.PrependReactor("patch", "namespaces", func(action clienttesting.Action) (bool, runtime.Object, error) {
			name := action.(clienttesting.PatchAction).GetName()
			attempts[name]++
			if name < fmt.Sprintf("team-%03d", denied) {
				return true, nil, apierrors.NewForbidden(corev1.Resource("namespaces"), name, errors.New("denied"))
			}
			return false, nil, nil
		})

		f.RunHook()
		Expect(f).To(ExecuteSuccessfully())
		Expect(attempts).To(HaveLen(251))
		events, err := kube.CoreV1().Events(metav1.NamespaceDefault).List(context.Background(), metav1.ListOptions{})
		Expect(err).NotTo(HaveOccurred())
		Expect(events.Items).To(HaveLen(1))
		event := events.Items[0]
		Expect(event.Type).To(Equal(corev1.EventTypeWarning))
		Expect(event.InvolvedObject.Kind).To(Equal("Module"))
		Expect(event.InvolvedObject.Name).To(Equal("multitenancy-manager"))
		Expect(event.Reason).To(Equal("NamespaceCleanupIncomplete"))
		Expect(event.Message).To(ContainSubstring("d8 k get ns -l heritage=multitenancy-manager"))

		lastNS, err := kube.CoreV1().Namespaces().Get(context.Background(), "team-250", metav1.GetOptions{})
		Expect(err).NotTo(HaveOccurred())
		Expect(lastNS.Labels).NotTo(HaveKey("heritage"))
		firstNS, err := kube.CoreV1().Namespaces().Get(context.Background(), "team-000", metav1.GetOptions{})
		Expect(err).NotTo(HaveOccurred())
		Expect(firstNS.Labels).To(HaveKeyWithValue("heritage", "multitenancy-manager"))
		for _, n := range attempts {
			Expect(n).To(Equal(1))
		}
	},
		table.Entry("one namespace", 1),
		table.Entry("the entire first page", 250),
	)
})
