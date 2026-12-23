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

package nelm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/werf/nelm/v2/pkg/resource/spec"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/yaml"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/app"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/resourcesize"
)

// Check every rendered service, even after its last override has been removed.
// Only the service operator manages the underlying claims.
func (s *Service) serviceDiskPatches(ctx context.Context, namespace string, pkg Package, rendered string) ([]spec.Patch, error) {
	if _, ok := pkg.(application); !ok || !app.ResourceRequestsEnabled() {
		return nil, nil
	}
	requests := resourceRequests(pkg)
	if len(requests) == 0 && !strings.Contains(rendered, resourcesize.ServiceGroup) {
		return nil, nil
	}

	services, err := renderedServices(namespace, rendered, requests)
	if err != nil {
		return nil, err
	}

	var corrections []resourcesize.Request
	for _, obj := range services {
		size, err := s.serviceDiskFloor(ctx, namespace, obj)
		if err != nil {
			return nil, fmt.Errorf("%s '%s': %w", obj.GetKind(), obj.GetName(), err)
		}
		if size != "" {
			corrections = append(corrections, resourcesize.Request{
				Kind:    obj.GetKind(),
				Name:    obj.GetName(),
				Service: &resourcesize.ServiceResources{Storage: size},
			})
		}
	}

	return resourcesize.Patches(namespace, corrections)
}

func renderedServices(namespace, rendered string, requests []resourcesize.Request) ([]*unstructured.Unstructured, error) {
	var services []*unstructured.Unstructured
	counts := make(map[targetRef]int)
	decoder := yaml.NewYAMLOrJSONDecoder(strings.NewReader(rendered), 4096)
	for {
		obj := new(unstructured.Unstructured)
		err := decoder.Decode(&obj.Object)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read rendered services: %w", err)
		}
		if obj.GroupVersionKind().Group != resourcesize.ServiceGroup || !resourcesize.IsService(obj.GetKind()) ||
			(obj.GetNamespace() != "" && obj.GetNamespace() != namespace) {
			continue
		}
		counts[targetRef{Kind: obj.GetKind(), Name: obj.GetName()}]++
		services = append(services, obj)
	}

	for _, r := range requests {
		if !resourcesize.IsService(r.Kind) {
			continue
		}
		if n := counts[targetRef{Kind: r.Kind, Name: r.Name}]; n != 1 {
			return nil, fmt.Errorf("%s '%s': expected exactly one managed service in release namespace %q, found %d", r.Kind, r.Name, namespace, n)
		}
	}
	return services, nil
}

func (s *Service) serviceDiskFloor(ctx context.Context, namespace string, obj *unstructured.Unstructured) (string, error) {
	desired, err := serviceDiskSize(obj)
	if err != nil {
		return "", fmt.Errorf("rendered disk: %w", err)
	}
	if desired == nil {
		return "", nil
	}

	gvr, err := s.kube.GroupVersionResource(obj.GetAPIVersion(), obj.GetKind())
	if err != nil {
		return "", fmt.Errorf("resolve service resource: %w", err)
	}
	live, err := s.kube.Dynamic().Resource(gvr).Namespace(namespace).Get(ctx, obj.GetName(), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("get current service: %w", err)
	}

	current, err := serviceDiskSize(live)
	if err != nil {
		return "", fmt.Errorf("current disk: %w", err)
	}
	if current != nil && current.Cmp(*desired) > 0 {
		return current.String(), nil
	}
	return "", nil
}

func serviceDiskSize(obj *unstructured.Unstructured) (*resource.Quantity, error) {
	claim, found, err := unstructured.NestedMap(obj.Object, "spec", "instance", "persistentVolumeClaim")
	if err != nil || !found {
		return nil, err
	}
	size, err := resource.ParseQuantity(fmt.Sprint(claim["size"]))
	if err != nil || size.Sign() <= 0 {
		return nil, fmt.Errorf("invalid spec.instance.persistentVolumeClaim.size %v", claim["size"])
	}
	return &size, nil
}
