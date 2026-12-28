// Copyright 2026 Flant JSC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package config

import (
	"context"
	"encoding/base64"
	"encoding/gob"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"
	otattribute "go.opentelemetry.io/otel/attribute"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	validatev1 "github.com/deckhouse/deckhouse/go_lib/dhctl-provider-protocol/api/validate/v1"

	"github.com/deckhouse/deckhouse/dhctl/pkg/infrastructureprovider/providerdir"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/client"
	"github.com/deckhouse/deckhouse/dhctl/pkg/telemetry"
)

func init() {
	// MetaConfig.CloudProviderVars (mc-flow / DVP) is gob-encoded by the state
	// cache (StateCache.SaveStruct on "cluster-config"). Its JSON-decoded maps
	// carry values stored in interface{}, and gob refuses to encode a concrete
	// type inside an interface unless that type is registered. A credential
	// Secret's data is a map[string]string (secretToMap); provider resource
	// objects nest map[string]interface{} and []interface{}. Register them so
	// converge/destroy caching does not fail with
	// "gob: type not registered for interface: map[string]string".
	gob.Register(map[string]string{})
	gob.Register(map[string]interface{}{})
	gob.Register([]interface{}{})
}

type CloudProviderVars = validatev1.CloudProviderVars

const CloudProviderCredentialsSecretType = corev1.SecretType(validatev1.CredentialsSecretType)

var nodeGroupGVR = schema.GroupVersionResource{Group: "deckhouse.io", Version: "v1", Resource: "nodegroups"}

// CloudProviderVarsFromCluster fetches NodeGroups, InstanceClasses and
// credential Secrets from the cluster. Settings stays empty here and is filled
// later by applyCloudProviderModuleSettings from the provider ModuleConfig.
func CloudProviderVarsFromCluster(ctx context.Context, kubeCl *client.KubernetesClient, providerName string) (*validatev1.CloudProviderVars, error) {
	return cloudProviderVarsFromCluster(ctx, kubeCl, providerName, nil)
}

func cloudProviderVarsFromCluster(ctx context.Context, kubeCl *client.KubernetesClient, providerName string, provider *v1alpha1.InfraProvider) (*validatev1.CloudProviderVars, error) {
	ctx, span := telemetry.StartSpan(ctx, "CloudProviderVarsFromCluster")
	defer span.End()

	span.SetAttributes(otattribute.String("provider.name", providerName))

	nodeGroups, err := fetchCloudPermanentNodeGroupsFromCluster(ctx, kubeCl)
	if err != nil {
		return nil, err
	}

	instanceClasses, err := fetchInstanceClassesFromCluster(ctx, kubeCl, providerName, provider)
	if err != nil {
		return nil, err
	}

	secrets, err := fetchCredentialSecretsFromCluster(ctx, kubeCl, providerName)
	if err != nil {
		return nil, err
	}

	span.SetAttributes(
		otattribute.Int("provider.nodeGroupsCount", len(nodeGroups)),
		otattribute.Int("provider.instanceClassesCount", len(instanceClasses)),
		otattribute.Int("provider.secretsCount", len(secrets)),
	)

	return &validatev1.CloudProviderVars{
		NodeGroups:      nodeGroups,
		InstanceClasses: instanceClasses,
		Secrets:         secrets,
	}, nil
}

func fetchCloudPermanentNodeGroupsFromCluster(ctx context.Context, kubeCl *client.KubernetesClient) (map[string]map[string]interface{}, error) {
	list, err := kubeCl.Dynamic().Resource(nodeGroupGVR).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list node groups: %w", err)
	}

	result := make(map[string]map[string]interface{})
	for _, item := range list.Items {
		if !IsCloudPermanentNodeGroup(item.Object) {
			continue
		}
		name := item.GetName()
		if name != "" {
			result[name] = item.Object
		}
	}
	return result, nil
}

// instanceClassAPIVersions: legacy providers register instance classes under
// v1, newer external ones (DVP) under v1alpha1; v1 is probed first.
var instanceClassAPIVersions = []string{"v1", "v1alpha1"}

func fetchInstanceClassesFromCluster(ctx context.Context, kubeCl *client.KubernetesClient, providerName string, provider *v1alpha1.InfraProvider) (map[string]map[string]any, error) {
	if provider != nil {
		return fetchDescriptorInstanceClasses(ctx, kubeCl, provider.Spec.Machines.InstanceClass)
	}

	if providerName == "" {
		return nil, nil
	}

	resource := strings.ToLower(providerName) + "instanceclasses"
	for _, version := range instanceClassAPIVersions {
		gvr := schema.GroupVersionResource{Group: "deckhouse.io", Version: version, Resource: resource}
		list, err := kubeCl.Dynamic().Resource(gvr).List(ctx, metav1.ListOptions{})
		if err == nil {
			return instanceClassObjects(list.Items), nil
		}
		if !apierrors.IsNotFound(err) && !apierrors.IsMethodNotSupported(err) {
			return nil, fmt.Errorf("list instance classes for provider %s (version %s): %w", providerName, version, err)
		}
	}
	return nil, nil
}

func fetchDescriptorInstanceClasses(ctx context.Context, kubeCl *client.KubernetesClient, class v1alpha1.InstanceClassSpec) (map[string]map[string]any, error) {
	var lookupErr error

	for _, apiVersion := range providerdir.InstanceClassAPIVersions(class.APIVersion) {
		class.APIVersion = apiVersion

		classes, err := listExactInstanceClasses(ctx, kubeCl, class)
		if err == nil {
			return classes, nil
		}

		lookupErr = errors.Join(lookupErr, err)
		if !errors.Is(err, errInstanceClassKindNotDiscovered) && !apierrors.IsNotFound(err) {
			break
		}
	}

	return nil, lookupErr
}

func listExactInstanceClasses(ctx context.Context, kubeCl *client.KubernetesClient, class v1alpha1.InstanceClassSpec) (map[string]map[string]any, error) {
	gvr, err := exactInstanceClassGVR(kubeCl, class)
	if err != nil {
		return nil, err
	}

	list, err := kubeCl.Dynamic().Resource(gvr).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list InstanceClass %s, Kind=%s: %w", class.APIVersion, class.Kind, err)
	}

	return instanceClassObjects(list.Items), nil
}

var errInstanceClassKindNotDiscovered = errors.New("discovery has no resource with exact Kind")

func exactInstanceClassGVR(kubeCl *client.KubernetesClient, class v1alpha1.InstanceClassSpec) (schema.GroupVersionResource, error) {
	expectedGV, err := schema.ParseGroupVersion(class.APIVersion)
	if err != nil {
		return schema.GroupVersionResource{}, fmt.Errorf("parse InstanceClass apiVersion %q: %w", class.APIVersion, err)
	}

	for attempt := range 2 {
		if attempt > 0 {
			kubeCl.InvalidateDiscoveryCache()
		}

		gvr, found, err := discoverExactInstanceClassGVR(kubeCl, class, expectedGV)
		if err != nil {
			return schema.GroupVersionResource{}, err
		}

		if found {
			return gvr, nil
		}
	}

	return schema.GroupVersionResource{}, fmt.Errorf("%w %q in apiVersion %q", errInstanceClassKindNotDiscovered, class.Kind, class.APIVersion)
}

func discoverExactInstanceClassGVR(kubeCl *client.KubernetesClient, class v1alpha1.InstanceClassSpec, expectedGV schema.GroupVersion) (schema.GroupVersionResource, bool, error) {
	resourceLists, err := kubeCl.APIResourceList(class.APIVersion)
	if err != nil {
		return schema.GroupVersionResource{}, false, fmt.Errorf("discover exact Kind %q in apiVersion %q: %w", class.Kind, class.APIVersion, err)
	}

	for _, list := range resourceLists {
		listedGV, err := schema.ParseGroupVersion(list.GroupVersion)
		if err != nil {
			return schema.GroupVersionResource{}, false, fmt.Errorf("parse discovered groupVersion %q: %w", list.GroupVersion, err)
		}

		if listedGV != expectedGV {
			continue
		}

		for _, resource := range list.APIResources {
			if resource.Kind != class.Kind || strings.Contains(resource.Name, "/") {
				continue
			}

			return schema.GroupVersionResource{Group: expectedGV.Group, Version: expectedGV.Version, Resource: resource.Name}, true, nil
		}
	}

	return schema.GroupVersionResource{}, false, nil
}

func instanceClassObjects(items []unstructured.Unstructured) map[string]map[string]any {
	result := make(map[string]map[string]any, len(items))
	for _, item := range items {
		if name := item.GetName(); name != "" {
			result[name] = item.Object
		}
	}

	return result
}

// fetchCredentialSecretsFromCluster lists credential Secrets from the
// provider's namespace, narrowed by a FieldSelector on Secret.type so
// least-privilege namespace-scoped RBAC suffices.
func fetchCredentialSecretsFromCluster(ctx context.Context, kubeCl *client.KubernetesClient, providerName string) (map[string]map[string]interface{}, error) {
	if providerName == "" {
		return nil, nil
	}
	ns := CloudProviderNamespace(providerName)
	list, err := kubeCl.CoreV1().Secrets(ns).List(ctx, metav1.ListOptions{
		FieldSelector: "type=" + string(CloudProviderCredentialsSecretType),
	})
	if err != nil {
		return nil, fmt.Errorf("list credential secrets in %s: %w", ns, err)
	}

	result := make(map[string]map[string]interface{}, len(list.Items))
	for i := range list.Items {
		secret := &list.Items[i]
		key := secret.Namespace + "/" + secret.Name
		result[key] = secretToMap(secret)
	}
	return result, nil
}

func secretToMap(secret *corev1.Secret) map[string]interface{} {
	var stringData, data map[string]string
	for k, v := range secret.Data {
		if utf8.Valid(v) {
			if stringData == nil {
				stringData = make(map[string]string)
			}
			stringData[k] = string(v)
			continue
		}
		if data == nil {
			data = make(map[string]string)
		}
		data[k] = base64.StdEncoding.EncodeToString(v)
	}

	result := map[string]interface{}{
		"apiVersion": "v1",
		"kind":       "Secret",
		"metadata": map[string]interface{}{
			"name":      secret.Name,
			"namespace": secret.Namespace,
		},
		"type": string(secret.Type),
	}
	if stringData != nil {
		result["stringData"] = stringData
	}
	if data != nil {
		result["data"] = data
	}
	return result
}
