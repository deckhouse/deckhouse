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
	"crypto/sha256"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"strings"

	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/sdk"
	"github.com/flant/shell-operator/pkg/kube_events_manager/types"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

const (
	grantApp      = "multitenancy-manager-grant-admission"
	grantCABundle = "multitenancyManager.internal.grantAdmissionCABundle"
)

func grantTrust(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	hooks, _, err := unstructured.NestedSlice(obj.Object, "webhooks")
	if err != nil || len(hooks) == 0 {
		return "", err
	}
	first, ok := hooks[0].(map[string]any)
	if !ok {
		return "", nil
	}
	svc, _, _ := unstructured.NestedString(first, "clientConfig", "service", "name")
	ns, _, _ := unstructured.NestedString(first, "clientConfig", "service", "namespace")
	// The controller Service has a different identity. Never carry its CA over on migration.
	if svc != grantApp || ns != "d8-multitenancy-manager" {
		return "", nil
	}
	bundle, _, err := unstructured.NestedString(first, "clientConfig", "caBundle")
	return bundle, err
}

func grantPodCA(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	phase, _, _ := unstructured.NestedString(obj.Object, "status", "phase")
	if phase == "Succeeded" || phase == "Failed" {
		return "finished", nil
	}
	return obj.GetAnnotations()["checksum/ca"], nil
}

func grantObjectUID(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	return string(obj.GetUID()), nil
}

var _ = sdk.RegisterFunc(&go_hook.HookConfig{
	Queue:        "/modules/160-multitenancy-manager",
	OnBeforeHelm: &go_hook.OrderedConfig{Order: 10},
	Kubernetes: []go_hook.KubernetesConfig{
		{
			Name: "grantRoleUID", ApiVersion: "rbac.authorization.k8s.io/v1", Kind: "ClusterRole",
			NameSelector: &types.NameSelector{MatchNames: []string{"d8:multitenancy-manager:grant-admission"}},
			FilterFunc:   grantObjectUID,
		},
		{
			Name: "grantNamespaceUID", ApiVersion: "v1", Kind: "Namespace",
			NameSelector: &types.NameSelector{MatchNames: []string{"d8-multitenancy-manager"}},
			FilterFunc:   grantObjectUID,
		},
		{
			Name: "grantValidator", ApiVersion: "admissionregistration.k8s.io/v1", Kind: "ValidatingWebhookConfiguration",
			NameSelector: &types.NameSelector{MatchNames: []string{"cluster-objects-grants-validator"}},
			FilterFunc:   grantTrust,
		},
		{
			Name: "grantDefaults", ApiVersion: "admissionregistration.k8s.io/v1", Kind: "MutatingWebhookConfiguration",
			NameSelector: &types.NameSelector{MatchNames: []string{"cluster-objects-grants-defaulting"}},
			FilterFunc:   grantTrust,
		},
		{
			Name: "grantPods", ApiVersion: "v1", Kind: "Pod",
			NamespaceSelector: &types.NamespaceSelector{NameSelector: &types.NameSelector{MatchNames: []string{"d8-multitenancy-manager"}}},
			LabelSelector:     &metav1.LabelSelector{MatchLabels: map[string]string{"app": grantApp}},
			FilterFunc:        grantPodCA,
		},
	},
}, grantAdmissionTrust)

// Keep both roots during rotation, including while a terminating replica still serves requests.
// A second rotation during the rollout must retain all still trusted roots.
func grantAdmissionTrust(_ context.Context, input *go_hook.HookInput) error {
	// Render the controller route until the owner actually exists. A subsequent
	// Helm run can then attach the entire serving chain to the same UID.
	for _, key := range []string{"grantRoleUID", "grantNamespaceUID"} {
		var uid string
		for _, snap := range input.Snapshots.Get(key) {
			if err := snap.UnmarshalTo(&uid); err != nil {
				return err
			}
		}
		input.Values.Set("multitenancyManager.internal."+key, uid)
	}
	ca := input.Values.Get("multitenancyManager.internal.grantAdmissionCert.ca").String()
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(ca)))
	var old bool
	for _, snap := range input.Snapshots.Get("grantPods") {
		var hash string
		if err := snap.UnmarshalTo(&hash); err != nil {
			return err
		}
		if hash != "finished" && hash != digest {
			old = true
			break
		}
	}
	if ca == "" || !old {
		input.Values.Remove(grantCABundle)
		return nil
	}
	bundle := strings.TrimSpace(ca)
	for _, key := range []string{"grantValidator", "grantDefaults"} {
		for _, snap := range input.Snapshots.Get(key) {
			var encoded string
			if err := snap.UnmarshalTo(&encoded); err != nil {
				return err
			}
			data, err := base64.StdEncoding.DecodeString(encoded)
			if err != nil {
				return err
			}
			for len(data) > 0 {
				block, rest := pem.Decode(data)
				if block == nil {
					break
				}
				data = rest
				if block.Type != "CERTIFICATE" {
					continue
				}
				cert := strings.TrimSpace(string(pem.EncodeToMemory(block)))
				if !strings.Contains(bundle, cert) {
					bundle += "\n" + cert
				}
			}
		}
	}
	if bundle == strings.TrimSpace(ca) {
		input.Values.Remove(grantCABundle)
	} else {
		input.Values.Set(grantCABundle, bundle+"\n")
	}
	return nil
}
