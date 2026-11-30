/*
Copyright 2021 Flant JSC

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
	"fmt"

	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/sdk"
	"github.com/flant/shell-operator/pkg/kube_events_manager/types"
	v1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/intstr"
)

type KubernetesServicePort intstr.IntOrString

// kubernetesService is the part of the kubernetes Service the hook keeps: its port, the port of its
// endpoints and its addresses.
type kubernetesService struct {
	Port       int32    `json:"port"`
	TargetPort int32    `json:"targetPort"`
	ClusterIPs []string `json:"clusterIPs"`
}

func applyKubernetesServicePortFilter(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	service := &v1.Service{}
	err := sdk.FromUnstructured(obj, service)
	if err != nil {
		return nil, fmt.Errorf("cannot convert kubernetes service to service: %v", err)
	}

	ports := service.Spec.Ports
	if len(ports) != 1 {
		return nil, fmt.Errorf("expected only one port for kubernetes service, got: %v", ports)
	}

	return kubernetesService{
		Port:       ports[0].Port,
		TargetPort: ports[0].TargetPort.IntVal,
		ClusterIPs: service.Spec.ClusterIPs,
	}, nil
}

type kubernetesEndpoints []string

func applyKubernetesEndpointsFilter(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	endpointSlice := &discoveryv1.EndpointSlice{}
	err := sdk.FromUnstructured(obj, endpointSlice)
	if err != nil {
		return nil, fmt.Errorf("cannot convert kubernetes service endpointslice to endpointslice: %v", err)
	}

	// Only include ready endpoints (same as Endpoints.Addresses vs NotReadyAddresses)
	parsedEndpoints := make(kubernetesEndpoints, 0)
	for _, endpoint := range endpointSlice.Endpoints {
		if endpoint.Conditions.Ready != nil && !*endpoint.Conditions.Ready {
			continue
		}
		parsedEndpoints = append(parsedEndpoints, endpoint.Addresses...)
	}

	return parsedEndpoints, nil
}

var _ = sdk.RegisterFunc(&go_hook.HookConfig{
	Queue:        "/modules/user-authn",
	OnBeforeHelm: &go_hook.OrderedConfig{Order: 10},
	Kubernetes: []go_hook.KubernetesConfig{
		{
			Name:       "port",
			ApiVersion: "v1",
			Kind:       "Service",
			NamespaceSelector: &types.NamespaceSelector{
				NameSelector: &types.NameSelector{
					MatchNames: []string{"default"},
				},
			},
			NameSelector: &types.NameSelector{
				MatchNames: []string{"kubernetes"},
			},
			FilterFunc: applyKubernetesServicePortFilter,
		},
		{
			Name:       "endpoints",
			ApiVersion: "discovery.k8s.io/v1",
			Kind:       "EndpointSlice",
			NamespaceSelector: &types.NamespaceSelector{
				NameSelector: &types.NameSelector{
					MatchNames: []string{"default"},
				},
			},
			LabelSelector: &metav1.LabelSelector{
				MatchLabels: map[string]string{"kubernetes.io/service-name": "kubernetes"},
			},
			FilterFunc: applyKubernetesEndpointsFilter,
		},
	},
}, discoverApiserverEndpoints)

// discoverApiserverEndpoints keeps the addresses and the ports of the API server: the NetworkPolicy of
// the shared dex-authenticator lets its pods reach only them, and the module always has the shared
// dex-authenticator.
func discoverApiserverEndpoints(_ context.Context, input *go_hook.HookInput) error {
	const (
		addressesPath   = "userAuthn.internal.kubernetesApiserverAddresses"
		targetPortPath  = "userAuthn.internal.kubernetesApiserverTargetPort"
		serviceIPsPath  = "userAuthn.internal.kubernetesServiceIPs"
		servicePortPath = "userAuthn.internal.kubernetesServicePort"
	)

	ports := input.Snapshots.Get("port")
	if len(ports) == 0 {
		return fmt.Errorf("kubernetes service pod was not discovered")
	}

	endpointsSnapshots := input.Snapshots.Get("endpoints")
	if len(endpointsSnapshots) == 0 {
		return fmt.Errorf("kubernetes service endpoints was not discovered")
	}

	var service kubernetesService
	err := ports[0].UnmarshalTo(&service)
	if err != nil {
		return fmt.Errorf("failed to unmarshal 'port' snapshot: %w", err)
	}

	// Merge addresses from all EndpointSlices (one service can have multiple slices)
	mergedAddresses := make(kubernetesEndpoints, 0)
	seen := make(map[string]bool)
	for _, snapshot := range endpointsSnapshots {
		var sliceAddresses kubernetesEndpoints
		err = snapshot.UnmarshalTo(&sliceAddresses)
		if err != nil {
			return fmt.Errorf("failed to unmarshal 'endpoints' snapshot: %w", err)
		}
		for _, addr := range sliceAddresses {
			if !seen[addr] {
				seen[addr] = true
				mergedAddresses = append(mergedAddresses, addr)
			}
		}
	}

	input.Values.Set(targetPortPath, service.TargetPort)
	input.Values.Set(addressesPath, mergedAddresses)
	input.Values.Set(servicePortPath, service.Port)
	input.Values.Set(serviceIPsPath, service.ClusterIPs)
	return nil
}
