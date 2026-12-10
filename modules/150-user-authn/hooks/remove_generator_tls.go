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
	"encoding/json"
	"fmt"

	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/sdk"
	"github.com/tidwall/gjson"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"

	"github.com/deckhouse/deckhouse/go_lib/dependency"
)

// Helm prunes the generator configuration and clients. cert-manager's TLS
// Secrets had no Certificate owner reference and survive that upgrade.
var _ = sdk.RegisterFunc(&go_hook.HookConfig{
	OnAfterHelm: &go_hook.OrderedConfig{Order: 10},
}, dependency.WithExternalDependencies(func(ctx context.Context, _ *go_hook.HookInput, dc dependency.Container) error {
	client, err := dc.GetK8sClient()
	if err != nil {
		return err
	}
	return removeGeneratorTLS(ctx, client.Dynamic())
}))

var generatorCertificateGVR = schema.GroupVersionResource{Group: "cert-manager.io", Version: "v1", Resource: "certificates"}

func removeGeneratorTLS(ctx context.Context, client dynamic.Interface) error {
	secrets := client.Resource(secretGVR).Namespace(dexNamespace)
	for name, certificateName := range map[string]string{"kubeconfig-ingress-tls": "kubeconfig", "kubeconfig-httproute-tls": "kubeconfig-httproute"} {
		secret, err := secrets.Get(ctx, name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return fmt.Errorf("get Secret %s: %w", name, err)
		}
		typ, _, err := unstructured.NestedString(secret.Object, "type")
		if err != nil {
			return err
		}
		if typ != "kubernetes.io/tls" || secret.GetAnnotations()["cert-manager.io/certificate-name"] != certificateName {
			continue
		}

		used, err := generatorTLSInUse(ctx, client, name)
		if err != nil {
			return err
		}
		if used {
			continue
		}
		uid, rv := secret.GetUID(), secret.GetResourceVersion()
		err = secrets.Delete(ctx, name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid, ResourceVersion: &rv}})
		if err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("delete Secret %s: %w", name, err)
		}
	}
	return nil
}

var generatorTLSConsumers = []struct {
	resource  schema.GroupVersionResource
	namespace string
	path      string
}{
	{generatorCertificateGVR, dexNamespace, "spec.secretName"},
	{schema.GroupVersionResource{Group: "networking.k8s.io", Version: "v1", Resource: "ingresses"}, dexNamespace, "spec.tls.#.secretName"},
	{schema.GroupVersionResource{Group: "deckhouse.io", Version: "v2alpha1", Resource: "dexauthenticators"}, dexNamespace, "spec.applications.#.ingressSecretName"},
	{schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "gateways"}, "", "spec.listeners.#.tls.certificateRefs"},
	{schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "listenersets"}, "", "spec.listeners.#.tls.certificateRefs"},
}

func generatorTLSInUse(ctx context.Context, client dynamic.Interface, secretName string) (bool, error) {
	for _, consumer := range generatorTLSConsumers {
		list, err := client.Resource(consumer.resource).Namespace(consumer.namespace).List(ctx, metav1.ListOptions{})
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return false, fmt.Errorf("list %s: %w", consumer.resource.Resource, err)
		}
		for _, obj := range list.Items {
			data, err := json.Marshal(obj.Object)
			if err != nil {
				return false, err
			}
			refs := gjson.GetBytes(data, consumer.path)
			for _, value := range refs.Array() {
				if consumer.namespace != "" {
					if value.String() == secretName {
						return true, nil
					}
					continue
				}
				for _, ref := range value.Array() {
					ns := ref.Get("namespace").String()
					if ns == "" {
						ns = obj.GetNamespace()
					}
					kind := ref.Get("kind").String()
					if ns == dexNamespace && ref.Get("group").String() == "" && (kind == "" || kind == "Secret") && ref.Get("name").String() == secretName {
						return true, nil
					}
				}
			}
		}
	}
	return false, nil
}
