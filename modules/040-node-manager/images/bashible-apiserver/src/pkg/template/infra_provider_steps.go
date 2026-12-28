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

package template

import (
	"bytes"
	"context"
	"fmt"
	"regexp"

	"github.com/flant/kube-client/client"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic/dynamicinformer"
	"k8s.io/client-go/tools/cache"
	"k8s.io/klog/v2"
)

var bashibleStepScriptPattern = regexp.MustCompile(`^[0-9]{3}_.+\.sh\.tpl$`)

var infraProviderGVR = schema.GroupVersionResource{
	Group:    "deckhouse.io",
	Version:  "v1alpha1",
	Resource: "infraproviders",
}

type infraProviderStepsSecret struct {
	seq       uint64
	namespace string
	name      string
	data      map[string][]byte
	err       error
	retryable bool
}

func (s *StepsStorage) subscribeOnInfraProviderSteps(
	ctx context.Context,
	factory dynamicinformer.DynamicSharedInformerFactory,
	kubeClient client.Client,
) {
	s.m.Lock()
	s.infraProviderClient = kubeClient
	s.infraProviderCtx = ctx
	s.m.Unlock()

	if factory == nil {
		return
	}

	informer := factory.ForResource(infraProviderGVR).Informer()
	_ = informer.SetWatchErrorHandler(cache.DefaultWatchErrorHandler)

	_, err := informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj any) {
			provider, ok := obj.(*unstructured.Unstructured)
			if !ok {
				return
			}

			s.upsertInfraProviderStepsSecret(ctx, provider, kubeClient)
		},
		UpdateFunc: func(_, newObj any) {
			newProvider, ok := newObj.(*unstructured.Unstructured)
			if !ok {
				return
			}

			s.upsertInfraProviderStepsSecret(ctx, newProvider, kubeClient)
		},
		DeleteFunc: func(obj any) {
			provider, ok := deletedInfraProvider(obj)
			if !ok {
				return
			}

			s.deleteInfraProviderStepsSecret(provider.GetName())
		},
	})
	if err != nil {
		klog.Errorf("unable to register InfraProvider steps event handler: %v", err)
		return
	}

	factory.Start(ctx.Done())
}

func (s *StepsStorage) upsertInfraProviderStepsSecret(
	ctx context.Context,
	provider *unstructured.Unstructured,
	kubeClient client.Client,
) {
	providerName := provider.GetName()

	if isInfraProviderModuleDowngraded(provider) {
		s.deleteInfraProviderStepsSecret(providerName)
		return
	}

	bashible, found, err := unstructured.NestedMap(provider.Object, "spec", "machines", "bashible")
	if err != nil {
		s.setInfraProviderStepsError(providerName, fmt.Errorf("read spec.machines.bashible: %w", err))
		return
	}

	if !found {
		s.deleteInfraProviderStepsSecret(providerName)
		return
	}

	namespace, name, err := infraProviderSecretReference(providerName, bashible)
	if err != nil {
		s.setInfraProviderStepsError(providerName, err)
		return
	}

	if namespace != "d8-cloud-provider-"+providerName && namespace != "d8-infra-provider-"+providerName {
		s.setInfraProviderStepsError(providerName, fmt.Errorf(
			"InfraProvider %q refers to untrusted namespace %q",
			providerName,
			namespace,
		))

		return
	}

	secret, err := kubeClient.CoreV1().Secrets(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		s.setInfraProviderStepsRetryableError(providerName, namespace, name, fmt.Errorf(
			"get bashible steps Secret %s/%s for InfraProvider %q: %w",
			namespace,
			name,
			providerName,
			err,
		))

		return
	}

	scripts := extractBashibleStepScripts(secret.Data)

	s.setInfraProviderStepsData(providerName, namespace, name, scripts)
}

func isInfraProviderModuleDowngraded(provider *unstructured.Unstructured) bool {
	conditions, found, err := unstructured.NestedSlice(provider.Object, "status", "conditions")
	if err != nil || !found {
		return false
	}

	for _, raw := range conditions {
		cond, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if cond["type"] == "Accepted" && cond["status"] == "False" && cond["reason"] == "ModuleDowngraded" {
			return true
		}
	}

	return false
}

func extractBashibleStepScripts(data map[string][]byte) map[string][]byte {
	scripts := make(map[string][]byte)

	for scriptName, content := range data {
		if !bashibleStepScriptPattern.MatchString(scriptName) {
			continue
		}

		scripts[scriptName] = append([]byte(nil), content...)
	}

	return scripts
}

func infraProviderStepsEqual(a, b map[string][]byte) bool {
	if len(a) != len(b) {
		return false
	}

	for k, v := range a {
		bv, ok := b[k]
		if !ok || !bytes.Equal(v, bv) {
			return false
		}
	}

	return true
}

func (s *StepsStorage) setInfraProviderStepsData(provider, namespace, name string, scripts map[string][]byte) {
	s.m.Lock()
	s.infraProviderSeq++
	prev, existed := s.infraProviderStepSecrets[provider]
	changed := !existed || prev.err != nil || prev.namespace != namespace || prev.name != name || !infraProviderStepsEqual(prev.data, scripts)
	s.infraProviderStepSecrets[provider] = infraProviderStepsSecret{
		seq:       s.infraProviderSeq,
		namespace: namespace,
		name:      name,
		data:      scripts,
	}
	s.m.Unlock()

	if changed {
		s.notifyCloudProviderStepsChanged()
	}
}

func (s *StepsStorage) retryInfraProviderStepsSecret(provider, namespace, name string, expectedSeq uint64) (map[string][]byte, bool, error) {
	s.m.RLock()
	kubeClient := s.infraProviderClient
	ctx := s.infraProviderCtx
	s.m.RUnlock()

	if kubeClient == nil {
		return nil, true, nil
	}

	if ctx == nil {
		ctx = context.Background()
	}

	secret, err := kubeClient.CoreV1().Secrets(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, true, fmt.Errorf("get bashible steps Secret %s/%s for InfraProvider %q: %w", namespace, name, provider, err)
	}

	scripts := extractBashibleStepScripts(secret.Data)

	s.m.Lock()
	cur, exists := s.infraProviderStepSecrets[provider]
	if !exists {
		s.m.Unlock()
		return nil, false, nil
	}
	if cur.seq != expectedSeq || !cur.retryable || cur.namespace != namespace || cur.name != name {
		var copied map[string][]byte
		if cur.err == nil {
			copied = make(map[string][]byte, len(cur.data))
			for k, v := range cur.data {
				copied[k] = append([]byte(nil), v...)
			}
		}
		curErr := cur.err
		s.m.Unlock()
		return copied, true, curErr
	}

	s.infraProviderSeq++
	s.infraProviderStepSecrets[provider] = infraProviderStepsSecret{
		seq:       s.infraProviderSeq,
		namespace: namespace,
		name:      name,
		data:      scripts,
	}
	s.m.Unlock()
	s.notifyCloudProviderStepsChanged()

	copied := make(map[string][]byte, len(scripts))
	for k, v := range scripts {
		copied[k] = append([]byte(nil), v...)
	}

	return copied, true, nil
}

func infraProviderSecretReference(provider string, bashible map[string]any) (string, string, error) {
	namespace, _, err := unstructured.NestedString(bashible, "secretRef", "namespace")
	if err != nil {
		return "", "", fmt.Errorf("read spec.machines.bashible.secretRef.namespace: %w", err)
	}

	if namespace == "" {
		namespace = "d8-cloud-provider-" + provider
	}

	name, _, err := unstructured.NestedString(bashible, "secretRef", "name")
	if err != nil {
		return "", "", fmt.Errorf("read spec.machines.bashible.secretRef.name: %w", err)
	}

	if name == "" {
		name = "d8-cloud-provider-" + provider + "-bashible"
	}

	return namespace, name, nil
}

func (s *StepsStorage) setInfraProviderStepsError(provider string, err error) {
	klog.Errorf("Unable to load InfraProvider Bashible steps: %v", err)

	s.m.Lock()
	s.infraProviderSeq++
	prev, existed := s.infraProviderStepSecrets[provider]
	changed := !existed || prev.err == nil || prev.err.Error() != err.Error() || prev.retryable
	s.infraProviderStepSecrets[provider] = infraProviderStepsSecret{
		seq: s.infraProviderSeq,
		err: err,
	}
	s.m.Unlock()

	if changed {
		s.notifyCloudProviderStepsChanged()
	}
}

func (s *StepsStorage) setInfraProviderStepsRetryableError(provider, namespace, name string, err error) {
	klog.Errorf("Unable to load InfraProvider Bashible steps: %v", err)

	s.m.Lock()
	s.infraProviderSeq++
	prev, existed := s.infraProviderStepSecrets[provider]
	changed := !existed || prev.err == nil || prev.err.Error() != err.Error() || prev.namespace != namespace || prev.name != name || !prev.retryable
	s.infraProviderStepSecrets[provider] = infraProviderStepsSecret{
		seq:       s.infraProviderSeq,
		namespace: namespace,
		name:      name,
		err:       err,
		retryable: true,
	}
	s.m.Unlock()

	if changed {
		s.notifyCloudProviderStepsChanged()
	}
}

func (s *StepsStorage) deleteInfraProviderStepsSecret(provider string) {
	s.m.Lock()

	_, exists := s.infraProviderStepSecrets[provider]
	if exists {
		delete(s.infraProviderStepSecrets, provider)
	}
	s.m.Unlock()

	if exists {
		s.notifyCloudProviderStepsChanged()
	}
}

func deletedInfraProvider(obj any) (*unstructured.Unstructured, bool) {
	if provider, ok := obj.(*unstructured.Unstructured); ok {
		return provider, true
	}

	tombstone, ok := obj.(cache.DeletedFinalStateUnknown)
	if !ok {
		return nil, false
	}

	provider, ok := tombstone.Obj.(*unstructured.Unstructured)

	return provider, ok
}
