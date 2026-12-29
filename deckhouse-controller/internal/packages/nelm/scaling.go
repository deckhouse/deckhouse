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

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/yaml"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/app"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/resourcesize"
)

// Check the final render even when the last override was removed. The render
// patches enforce the chart limits, but cannot see the live replica count.
func (s *Service) checkScaling(ctx context.Context, namespace string, pkg Package, rendered string) error {
	if _, ok := pkg.(application); !ok || !app.ResourceRequestsEnabled() {
		return nil
	}
	if !strings.Contains(rendered, resourcesize.AnnotationScaleDownDisabled) && !strings.Contains(rendered, resourcesize.AnnotationScaleDisabled) {
		return nil
	}
	decoder := yaml.NewYAMLOrJSONDecoder(strings.NewReader(rendered), 4096)
	for {
		var obj unstructured.Unstructured
		err := decoder.Decode(&obj)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return newReasonError(reasonRenderFailed, fmt.Errorf("read rendered replica limits: %w", err))
		}
		if obj.GetNamespace() != "" && obj.GetNamespace() != namespace {
			continue
		}
		annotations := obj.GetAnnotations()
		fixed := annotations[resourcesize.AnnotationScaleDisabled] == "true"
		if !fixed && annotations[resourcesize.AnnotationScaleDownDisabled] != "true" {
			continue
		}

		gvk := obj.GroupVersionKind()
		var fields []string
		switch {
		case gvk.Group == "apps" && (gvk.Kind == "Deployment" || gvk.Kind == statefulSetKind || gvk.Kind == "ReplicaSet"):
			fields = []string{"replicas"}
		case gvk.Group == "autoscaling" && gvk.Kind == "HorizontalPodAutoscaler":
			fields = []string{"minReplicas"}
			if fixed {
				fields = append(fields, "maxReplicas")
			}
		default:
			continue
		}

		live, err := s.liveScaleObject(ctx, namespace, obj.GetAPIVersion(), gvk.Kind, obj.GetName())
		if err != nil {
			return newReasonError(reasonCheckReleaseFailed, err)
		}
		if live != nil {
			for _, field := range fields {
				if err := checkReplicaField(&obj, live, field, fixed); err != nil {
					return err
				}
			}
		}
		if gvk.Kind == "HorizontalPodAutoscaler" {
			if err := s.checkHPATarget(ctx, namespace, &obj, fixed); err != nil {
				return err
			}
		}
	}
}

func checkReplicaField(obj, live *unstructured.Unstructured, field string, fixed bool) error {
	desired, err := replicaCount(obj, field)
	if err != nil {
		return newReasonError(reasonRenderFailed, err)
	}
	current, err := replicaCount(live, field)
	if err != nil {
		return newReasonError(reasonCheckReleaseFailed, err)
	}
	if fixed && desired != current {
		return newReasonError(reasonScalingForbidden, fmt.Errorf("%s '%s' does not allow its %s to change from %d to %d", obj.GetKind(), obj.GetName(), field, current, desired))
	}
	if desired < current {
		return newReasonError(reasonScalingForbidden, fmt.Errorf("%s '%s' does not allow its %s to go below %d", obj.GetKind(), obj.GetName(), field, current))
	}
	return nil
}

func replicaCount(obj *unstructured.Unstructured, field string) (int64, error) {
	count, found, err := unstructured.NestedInt64(obj.Object, "spec", field)
	if err != nil {
		return 0, fmt.Errorf("%s '%s': %w", obj.GetKind(), obj.GetName(), err)
	}
	if !found {
		return 1, nil
	}
	return count, nil
}

// Even a newly added HPA can force a live workload outside its current replica count.
func (s *Service) checkHPATarget(ctx context.Context, namespace string, hpa *unstructured.Unstructured, fixed bool) error {
	target, _, err := unstructured.NestedStringMap(hpa.Object, "spec", "scaleTargetRef")
	if err != nil {
		return newReasonError(reasonRenderFailed, err)
	}
	if target["apiVersion"] != "apps/v1" {
		return nil
	}
	switch target["kind"] {
	case "Deployment", statefulSetKind, "ReplicaSet":
	default:
		return nil
	}
	maximum, err := replicaCount(hpa, "maxReplicas")
	if err != nil {
		return newReasonError(reasonRenderFailed, err)
	}
	live, err := s.liveScaleObject(ctx, namespace, "apps/v1", target["kind"], target["name"])
	if err != nil {
		return newReasonError(reasonCheckReleaseFailed, err)
	}
	if live == nil {
		return nil
	}
	current, err := replicaCount(live, "replicas")
	if err != nil {
		return newReasonError(reasonCheckReleaseFailed, err)
	}
	if fixed {
		minimum, err := replicaCount(hpa, "minReplicas")
		if err != nil {
			return newReasonError(reasonRenderFailed, err)
		}
		if minimum > current {
			return newReasonError(reasonScalingForbidden, fmt.Errorf("HorizontalPodAutoscaler '%s' does not allow the replicas of %s '%s' to go above %d", hpa.GetName(), target["kind"], target["name"], current))
		}
	}
	if maximum < current {
		return newReasonError(reasonScalingForbidden, fmt.Errorf("HorizontalPodAutoscaler '%s' does not allow the replicas of %s '%s' to go below %d", hpa.GetName(), target["kind"], target["name"], current))
	}
	return nil
}

func (s *Service) liveScaleObject(ctx context.Context, namespace, version, kind, name string) (*unstructured.Unstructured, error) {
	gvr, err := s.kube.GroupVersionResource(version, kind)
	if err != nil {
		return nil, err
	}
	live, err := s.kube.Dynamic().Resource(gvr).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get current %s '%s': %w", kind, name, err)
	}
	return live, nil
}
