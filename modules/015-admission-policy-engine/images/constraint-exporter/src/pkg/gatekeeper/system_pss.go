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

package gatekeeper

import (
	"context"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

var SystemPSSViolationOwner = prometheus.NewDesc(
	prometheus.BuildFQName(prefix, "", "system_pss_violation_owner"),
	"Ownership of a workload with a reported system namespace PSS violation.",
	[]string{"violating_kind", "violating_name", "violating_namespace", "owner_type", "module", "covered_by_controller", "module_origin"}, nil,
)

var workloadAPIVersions = map[string]string{
	"Pod": "v1", "ReplicationController": "v1",
	"DaemonSet": "apps/v1", "Deployment": "apps/v1", "ReplicaSet": "apps/v1", "StatefulSet": "apps/v1",
	"CronJob": "batch/v1", "Job": "batch/v1",
}

type workloadKey struct {
	kind string
	client.ObjectKey
}

type workloadOwner struct {
	category            string
	module              string
	coveredByController bool
}

// SystemPSSOwnerExporter keeps verified Pod owners between polls while the audit reports them.
type SystemPSSOwnerExporter struct {
	mu     sync.Mutex
	owners map[workloadKey]workloadOwner
}

func (e *SystemPSSOwnerExporter) Export(ctx context.Context, reader client.Reader, constraints []Constraint) []prometheus.Metric {
	e.mu.Lock()
	defer e.mu.Unlock()
	reported := make(map[workloadKey]bool)
	byNamespace := make(map[string][]workloadKey)

	for _, constraint := range constraints {
		if constraint.Meta.SourceType != "PSS" ||
			(constraint.Spec.EnforcementAction != "warn" && constraint.Spec.EnforcementAction != "deny") {
			continue
		}
		switch constraint.Meta.Name {
		case "d8-pod-security-baseline-system", "d8-pod-security-restricted-system":
		default:
			continue
		}
		for _, violation := range constraint.Status.Violations {
			key := workloadKey{
				kind:      violation.Kind,
				ObjectKey: client.ObjectKey{Namespace: violation.Namespace, Name: violation.Name},
			}
			if key.Namespace == "" || key.Name == "" || reported[key] {
				continue
			}
			reported[key] = true
			byNamespace[key.Namespace] = append(byNamespace[key.Namespace], key)
		}
	}

	if len(reported) == 0 {
		e.owners = nil
		return nil
	}

	// Bound the whole lookup across namespaces, including module discovery.
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	origins := moduleOrigins(ctx, reader)
	metrics := make([]prometheus.Metric, 0, len(reported))
	owners := make(map[workloadKey]workloadOwner, len(reported))
	var mu sync.Mutex
	var workers sync.WaitGroup
	slots := make(chan struct{}, 4)
	for namespace, keys := range byNamespace {
		slots <- struct{}{}
		workers.Go(func() {
			defer func() { <-slots }()
			cache := namespaceWorkloads{namespace: namespace, kinds: make(map[string]map[string]*metav1.PartialObjectMetadata)}
			group := make([]prometheus.Metric, 0, len(keys))
			podOwners := make(map[workloadKey]workloadOwner)
			for _, key := range keys {
				owner := resolveWorkloadOwner(ctx, reader, &cache, reported, key)
				if key.kind == "Pod" {
					// A deleted Pod can remain in the audit until Gatekeeper refreshes it.
					// Reuse its last owner only when the metadata list confirms its absence.
					objects := cache.kinds[key.kind]
					previous, known := e.owners[key]
					if owner.category != "unknown" {
						podOwners[key] = owner
					} else if known && objects[key.Name] == nil {
						podOwners[key] = previous
						if objects != nil && ctx.Err() == nil {
							owner = previous
							owner.coveredByController = false
						}
					}
				}
				group = append(group, prometheus.MustNewConstMetric(SystemPSSViolationOwner, prometheus.GaugeValue,
					1, key.kind, key.Name, key.Namespace, owner.category, owner.module, strconv.FormatBool(owner.coveredByController), origins[owner.module]))
			}
			mu.Lock()
			metrics = append(metrics, group...)
			for key, owner := range podOwners {
				owners[key] = owner
			}
			mu.Unlock()
		})
	}
	workers.Wait()
	e.owners = owners
	return metrics
}

// Module properties describe the active source, including modules that can be
// installed from a registry or shipped with Deckhouse.
func moduleOrigins(ctx context.Context, reader client.Reader) map[string]string {
	modules := &unstructured.UnstructuredList{}
	modules.SetGroupVersionKind(schema.GroupVersionKind{Group: "deckhouse.io", Version: "v1alpha1", Kind: "ModuleList"})
	request, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := reader.List(request, modules); err != nil {
		slog.Warn("list Deckhouse modules failed", "error", err)
		return nil
	}
	origins := make(map[string]string, len(modules.Items))
	for _, module := range modules.Items {
		source, _, _ := unstructured.NestedString(module.Object, "properties", "source")
		switch source {
		case "":
		case "Embedded":
			origins[module.GetName()] = "embedded"
		default:
			origins[module.GetName()] = "external"
		}
	}
	return origins
}

// Each audit reads metadata once per namespace and kind, including controllers
// reached from reported Pods. An unavailable list affects only that scope.
type namespaceWorkloads struct {
	namespace       string
	kinds           map[string]map[string]*metav1.PartialObjectMetadata
	legacyExporters map[string]string
}

func (c *namespaceWorkloads) get(ctx context.Context, reader client.Reader, key workloadKey) *metav1.PartialObjectMetadata {
	if objects, loaded := c.kinds[key.kind]; loaded {
		return objects[key.Name]
	}
	list := &metav1.PartialObjectMetadataList{}
	list.SetGroupVersionKind(schema.FromAPIVersionAndKind(workloadAPIVersions[key.kind], key.kind+"List"))
	request, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := reader.List(request, list, client.InNamespace(c.namespace)); err != nil {
		slog.Warn("list workload metadata failed", "kind", key.kind, "namespace", c.namespace, "error", err)
		c.kinds[key.kind] = nil
		return nil
	}
	objects := make(map[string]*metav1.PartialObjectMetadata, len(list.Items))
	for i := range list.Items {
		obj := &list.Items[i]
		objects[obj.Name] = obj
	}
	c.kinds[key.kind] = objects
	return objects[key.Name]
}

func resolveWorkloadOwner(ctx context.Context, reader client.Reader, cache *namespaceWorkloads, reported map[workloadKey]bool, key workloadKey) workloadOwner {
	unknown := workloadOwner{category: "unknown"}
	var expectedUID types.UID
	var coveredByController bool

	// The usual paths are Pod -> ReplicaSet -> Deployment and Pod -> Job -> CronJob.
	for depth := 0; depth < 8; depth++ {
		if _, supported := workloadAPIVersions[key.kind]; !supported || ctx.Err() != nil {
			return unknown
		}
		object := cache.get(ctx, reader, key)
		if object == nil || ctx.Err() != nil || (expectedUID != "" && object.GetUID() != expectedUID) {
			return unknown
		}
		// Only use controllers reached through a verified owner reference. A Pod
		// can be the only object reported by the audit even if it has a controller.
		if depth > 0 && reported[key] {
			coveredByController = true
		}
		if owner := metav1.GetControllerOfNoCopy(object); owner != nil {
			labels := object.GetLabels()
			if key.Namespace == "d8-code" && key.kind == "StatefulSet" &&
				owner.APIVersion == "deckhouse.io/v1" && owner.Kind == "CodeInstance" && owner.Name == "code" && owner.UID != "" &&
				labels["app.kubernetes.io/managed-by"] == "code-operator" && labels["app.kubernetes.io/name"] == "code" &&
				labels["app.kubernetes.io/instance"] == owner.Name && labels["app.kubernetes.io/component"] == "gitaly" &&
				labels["storage"] != "" && key.Name == "gitaly-"+labels["storage"] {
				return workloadOwner{category: "module", module: "code", coveredByController: coveredByController}
			}
			if key.kind == "Deployment" && owner.APIVersion == "network.deckhouse.io/v1alpha1" &&
				owner.Kind == "ALBInstance" && owner.UID != "" && key.Name == "d8-alb-proxy-"+owner.Name &&
				labels["heritage"] == "deckhouse" && labels["app"] == "d8-alb" && labels["alb.deckhouse.io/instance"] == owner.Name {
				return workloadOwner{category: "module", module: "alb", coveredByController: coveredByController}
			}
			if key.Namespace == "d8-monitoring" && key.kind == "StatefulSet" &&
				owner.APIVersion == "monitoring.coreos.com/v1" && owner.Kind == "Prometheus" && owner.UID != "" &&
				(key.Name == "prometheus-"+owner.Name || strings.HasPrefix(key.Name, "prometheus-"+owner.Name+"-shard-")) && labels["heritage"] == "deckhouse" &&
				labels["module"] == "prometheus" && labels["operator.prometheus.io/name"] == owner.Name {
				return workloadOwner{category: "module", module: "prometheus"}
			}
			if key.Namespace == "d8-sds-object" && key.kind == "StatefulSet" &&
				owner.APIVersion == "storage.deckhouse.io/v1alpha1" && owner.Kind == "SeaweedFSStore" && owner.UID != "" &&
				labels["app.kubernetes.io/managed-by"] == "sds-object" &&
				labels["app.kubernetes.io/name"] == "seaweedfs" && labels["storage.deckhouse.io/object-store"] == owner.Name {
				return workloadOwner{category: "module", module: "sds-object"}
			}
			if workloadAPIVersions[owner.Kind] != owner.APIVersion || owner.UID == "" {
				return unknown
			}
			key.kind, key.Name, expectedUID = owner.Kind, owner.Name, owner.UID
			continue
		}
		labels := object.GetLabels()
		annotations := object.GetAnnotations()
		if key.Namespace == "d8-storage-volume-data-manager" && key.kind == "Deployment" &&
			strings.HasPrefix(key.Name, "deploy-for-pvc-") && labels["app"] == "data-exporter" {
			category := cache.legacyExporterCategory(ctx, reader, key, object.GetUID())
			if category == "module" {
				return workloadOwner{category: category, module: "storage-volume-data-manager", coveredByController: coveredByController}
			}
			if category == "unknown" {
				return unknown
			}
		}
		if key.Namespace == "d8-storage-foundation" && key.kind == "Deployment" &&
			strings.HasPrefix(key.Name, "deploy-for-pvc-") && labels["app"] == "data-exporter" &&
			annotations["storage-foundation.deckhouse.io/storage-manager-name"] != "" &&
			annotations["storage-foundation.deckhouse.io/storage-manager-namespace"] != "" {
			return workloadOwner{category: "module", module: "storage-foundation"}
		}
		if labels["heritage"] == "deckhouse" && labels["module"] != "" {
			return workloadOwner{category: "module", module: labels["module"]}
		}
		// virt-operator creates this DaemonSet without an owner reference.
		if key.Namespace == "d8-virtualization" && key.kind == "DaemonSet" && key.Name == "virt-handler" &&
			labels["app.kubernetes.io/managed-by"] == "virt-operator-internal-virtualization" &&
			labels["kubevirt.internal.virtualization.deckhouse.io"] == "virt-handler" {
			return workloadOwner{category: "module", module: "virtualization"}
		}
		_, mirror := object.GetAnnotations()["kubernetes.io/config.mirror"]
		if mirror || len(object.GetOwnerReferences()) != 0 || labels["heritage"] == "deckhouse" {
			return unknown
		}
		return workloadOwner{category: "workload", coveredByController: coveredByController}
	}
	return unknown
}

// Older data exporters have their ownership markers on the Pod template, not
// on Deployment metadata. Fetch only matching candidates and cache the result.
func (c *namespaceWorkloads) legacyExporterCategory(ctx context.Context, reader client.Reader, key workloadKey, uid types.UID) string {
	if c.legacyExporters == nil {
		c.legacyExporters = make(map[string]string)
	}
	if category, ok := c.legacyExporters[key.Name]; ok {
		return category
	}
	deployment := &unstructured.Unstructured{}
	deployment.SetGroupVersionKind(schema.FromAPIVersionAndKind("apps/v1", "Deployment"))
	request, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := reader.Get(request, key.ObjectKey, deployment); err != nil || uid == "" || deployment.GetUID() != uid {
		c.legacyExporters[key.Name] = "unknown"
		return "unknown"
	}
	annotations, _, _ := unstructured.NestedStringMap(deployment.Object, "spec", "template", "metadata", "annotations")
	labels, _, _ := unstructured.NestedStringMap(deployment.Object, "spec", "template", "metadata", "labels")
	account, _, _ := unstructured.NestedString(deployment.Object, "spec", "template", "spec", "serviceAccountName")
	category := "workload"
	if annotations["storage.deckhouse.io/storage-manager-name"] != "" &&
		annotations["storage.deckhouse.io/storage-manager-namespace"] != "" &&
		labels["app"] == "data-exporter" && labels["storage.deckhouse.io/storage-manager-deployment-name"] == key.Name &&
		account == "data-exporter" {
		category = "module"
	}
	c.legacyExporters[key.Name] = category
	return category
}
