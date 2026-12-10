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
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic/fake"
)

func TestRemoveGeneratorTLS(t *testing.T) {
	const name = "kubeconfig-ingress-tls"
	for _, tc := range []struct {
		name, certificate string
		active, removed   bool
	}{
		{"used-by-ingress", "kubeconfig", false, false},
		{"orphan", "kubeconfig", false, true},
		{"reissued", "kubeconfig", true, false},
		{"user-provided", "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			secret := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": "Secret", "type": "kubernetes.io/tls"}}
			secret.SetName(name)
			secret.SetNamespace(dexNamespace)
			secret.SetAnnotations(map[string]string{"cert-manager.io/certificate-name": tc.certificate})
			objects := []runtime.Object{secret}
			if tc.active {
				cert := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "cert-manager.io/v1", "kind": "Certificate", "spec": map[string]any{"secretName": name}}}
				cert.SetName("replacement")
				cert.SetNamespace(dexNamespace)
				objects = append(objects, cert)
			}
			if tc.name == "used-by-ingress" {
				ingress := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "networking.k8s.io/v1", "kind": "Ingress", "spec": map[string]any{"tls": []any{map[string]any{"secretName": name}}}}}
				ingress.SetNamespace(dexNamespace)
				ingress.SetName("consumer")
				objects = append(objects, ingress)
			}
			listKinds := map[schema.GroupVersionResource]string{}
			for i, k := range []string{"CertificateList", "IngressList", "DexAuthenticatorList", "GatewayList", "ListenerSetList"} {
				listKinds[generatorTLSConsumers[i].resource] = k
			}
			client := fake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), listKinds, objects...)
			for range 2 {
				if err := removeGeneratorTLS(context.Background(), client); err != nil {
					t.Fatal(err)
				}
				_, err := client.Resource(secretGVR).Namespace(dexNamespace).Get(context.Background(), name, metav1.GetOptions{})
				if (tc.removed && !apierrors.IsNotFound(err)) || (!tc.removed && err != nil) {
					t.Fatalf("removed=%t, get error=%v", tc.removed, err)
				}
			}
		})
	}
}
