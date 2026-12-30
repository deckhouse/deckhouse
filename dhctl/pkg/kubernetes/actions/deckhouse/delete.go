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

package deckhouse

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	dhlog "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/logger"
	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/retry"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"

	"github.com/deckhouse/deckhouse/dhctl/pkg/apis/capi"
	"github.com/deckhouse/deckhouse/dhctl/pkg/apis/deckhouse/v1alpha1"
	sapcloud "github.com/deckhouse/deckhouse/dhctl/pkg/apis/sapcloudio/v1alpha1"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/client"
	"github.com/deckhouse/deckhouse/dhctl/pkg/util/input"
)

const (
	deckhouseDeploymentNamespace = "d8-system"
	deckhouseDeploymentName      = "deckhouse"
	deckhouseClusterNamespace    = "d8-cloud-instance-manager"

	nodeControllerDeploymentNamespace = "d8-cloud-instance-manager"
	nodeControllerDeploymentName      = "node-controller"
)

var crdGVR = schema.GroupVersionResource{
	Group:    "apiextensions.k8s.io",
	Version:  "v1",
	Resource: "customresourcedefinitions",
}

func isCAPIClusterUnsupportedErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.IsNotFound(err) {
		return true
	}

	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "the server could not find the requested resource") ||
		strings.Contains(msg, "no matches for kind")
}

// staticClusterInfrastructureKind is the infrastructure kind of the Cluster that node-manager creates for StaticInstances.
const staticClusterInfrastructureKind = "StaticCluster"

// clustersToDelete leaves out the static Cluster. Deleting a Cluster makes CAPI delete all its Machines,
// and the static Cluster also holds the Machines of masters added from StaticInstances. CAPS wipes such
// a master as soon as its Machine is gone, so etcd loses quorum before the static destroyer cleans
// the masters over SSH. Only provider Clusters need the deletion: their finalizers remove cloud resources.
func clustersToDelete(ctx context.Context, clusters []unstructured.Unstructured) []unstructured.Unstructured {
	result := make([]unstructured.Unstructured, 0, len(clusters))
	for _, cluster := range clusters {
		kind, _, _ := unstructured.NestedString(cluster.Object, "spec", "infrastructureRef", "kind")
		if kind == staticClusterInfrastructureKind {
			dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Cluster %s/%s was skipped because its infrastructure is %s: deleting it would delete the master Machines.", cluster.GetNamespace(), cluster.GetName(), kind))
			continue
		}

		result = append(result, cluster)
	}

	return result
}

func DeleteValidatingWebhookConfigurations(ctx context.Context, kubeCl *client.KubernetesClient) error {
	return retry.NewLoop("Delete validating webhook configurations", 45, 5*time.Second).WithShowError(false).RunContext(ctx, func() error {
		vwcs, err := kubeCl.AdmissionregistrationV1().ValidatingWebhookConfigurations().List(ctx, metav1.ListOptions{
			LabelSelector: "heritage=deckhouse",
		})
		if err != nil {
			return err
		}

		for _, vwc := range vwcs.Items {
			err := kubeCl.AdmissionregistrationV1().ValidatingWebhookConfigurations().Delete(ctx, vwc.Name, metav1.DeleteOptions{})
			if err != nil && !errors.IsNotFound(err) {
				return err
			}
			dhlog.FromContext(ctx).InfoContext(ctx, fmt.Sprintf("ValidatingWebhookConfiguration/%s", vwc.Name))
		}

		return nil
	})
}

func DeleteDeckhouseDeployment(ctx context.Context, kubeCl *client.KubernetesClient) error {
	return retry.NewLoop("Delete Deckhouse", 225, 1*time.Second).WithShowError(false).RunContext(ctx, func() error {
		err := kubeCl.AppsV1().Deployments(deckhouseDeploymentNamespace).Delete(ctx, deckhouseDeploymentName, metav1.DeleteOptions{PropagationPolicy: new(metav1.DeletePropagationForeground)})
		if err != nil && !errors.IsNotFound(err) {
			return err
		}
		return nil
	})
}

func DeleteNodeControllerDeployment(ctx context.Context, kubeCl *client.KubernetesClient) error {
	return retry.NewLoop("Delete node-controller", 225, 1*time.Second).WithShowError(false).RunContext(ctx, func() error {
		err := kubeCl.AppsV1().Deployments(nodeControllerDeploymentNamespace).Delete(ctx, nodeControllerDeploymentName, metav1.DeleteOptions{PropagationPolicy: new(metav1.DeletePropagationForeground)})
		if err != nil && !errors.IsNotFound(err) {
			return err
		}
		return nil
	})
}

func WaitForNodeControllerDeploymentDeletion(ctx context.Context, kubeCl *client.KubernetesClient) error {
	return retry.NewLoop("Wait for node-controller Deployment deletion", 30, 5*time.Second).WithShowError(false).RunContext(ctx, func() error {
		_, err := kubeCl.AppsV1().Deployments(nodeControllerDeploymentNamespace).Get(ctx, nodeControllerDeploymentName, metav1.GetOptions{})
		if errors.IsNotFound(err) {
			dhlog.FromContext(ctx).InfoContext(ctx, fmt.Sprintf("%s\n", "node-controller Deployment and its dependents are removed"))
			return nil
		}

		errStr := "node-controller Deployment and its dependents are not removed from the cluster yet"
		if err != nil {
			errStr = fmt.Sprintf("Error during waiting, err: %v", err)
		}
		//goland:noinspection GoErrorStringFormat
		return fmt.Errorf("%s", errStr)
	})
}

func DeleteClusters(ctx context.Context, kubeCl *client.KubernetesClient) error {
	return retry.NewLoop("Delete Clusters", 45, 5*time.Second).WithShowError(false).RunContext(ctx, func() error {
		capiGVRs, err := capi.Resolve(kubeCl.Discovery())
		if err != nil {
			if isCAPIClusterUnsupportedErr(err) {
				return nil
			}
			return err
		}

		clusters, err := kubeCl.Dynamic().Resource(capiGVRs.ClusterGVR).Namespace(deckhouseClusterNamespace).List(ctx, metav1.ListOptions{})
		if err != nil {
			if isCAPIClusterUnsupportedErr(err) {
				return nil
			}
			return err
		}

		for _, cluster := range clustersToDelete(ctx, clusters.Items) {
			err := kubeCl.Dynamic().Resource(capiGVRs.ClusterGVR).Namespace(cluster.GetNamespace()).Delete(ctx, cluster.GetName(), metav1.DeleteOptions{})
			if err != nil && !errors.IsNotFound(err) {
				return err
			}
			dhlog.FromContext(ctx).InfoContext(ctx, fmt.Sprintf("%s/%s\n", cluster.GetNamespace(), cluster.GetName()))
		}

		return nil
	})
}

func DeletePDBs(ctx context.Context, kubeCl *client.KubernetesClient) error {
	return retry.NewLoop("Delete pdbs", 45, 5*time.Second).WithShowError(false).RunContext(ctx, func() error {
		foregroundPolicy := metav1.DeletePropagationForeground
		namespaces, err := kubeCl.CoreV1().Namespaces().List(ctx, metav1.ListOptions{})
		if err != nil {
			return err
		}

		for _, ns := range namespaces.Items {
			pdbs, err := kubeCl.PolicyV1().PodDisruptionBudgets(ns.Name).List(ctx, metav1.ListOptions{})
			if err != nil {
				continue
			}

			for _, pdb := range pdbs.Items {
				err := kubeCl.PolicyV1().PodDisruptionBudgets(ns.Name).Delete(ctx, pdb.Name, metav1.DeleteOptions{PropagationPolicy: &foregroundPolicy})
				if err != nil {
					return err
				}
			}
		}

		return nil
	})
}

func servedVersionGVRs(ctx context.Context, kubeCl *client.KubernetesClient, gvr schema.GroupVersionResource) ([]schema.GroupVersionResource, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	crd, err := kubeCl.Dynamic().Resource(crdGVR).Get(ctx, gvr.GroupResource().String(), metav1.GetOptions{})
	if errors.IsNotFound(err) {
		return []schema.GroupVersionResource{gvr}, nil
	}

	if err != nil {
		return nil, fmt.Errorf("get CRD %s: %w", gvr.GroupResource(), err)
	}

	return servedGVRsFromCRD(crd, gvr)
}

func servedGVRsFromCRD(crd *unstructured.Unstructured, gvr schema.GroupVersionResource) ([]schema.GroupVersionResource, error) {
	versions, _, err := unstructured.NestedSlice(crd.Object, "spec", "versions")
	if err != nil {
		return nil, fmt.Errorf("read versions of CRD %s: %w", gvr.GroupResource(), err)
	}

	var stored, other []schema.GroupVersionResource

	for _, v := range versions {
		version, _ := v.(map[string]any)

		name, _ := version["name"].(string)
		if name == "" || version["served"] != true {
			continue
		}

		if version["storage"] == true {
			stored = append(stored, gvr.GroupResource().WithVersion(name))
		} else {
			other = append(other, gvr.GroupResource().WithVersion(name))
		}
	}

	if len(stored)+len(other) == 0 {
		return nil, fmt.Errorf("CRD %s has no served versions", gvr.GroupResource())
	}

	return append(stored, other...), nil
}

// Without the module's conversion webhook during destroy, objects are readable only
// in the version they were written in: the storage version, or the previous one
// if the module has not rewritten them yet.
func listInReadableVersion(ctx context.Context, kubeCl *client.KubernetesClient, gvr schema.GroupVersionResource) (*unstructured.UnstructuredList, schema.GroupVersionResource, error) {
	served, err := servedVersionGVRs(ctx, kubeCl, gvr)
	if err != nil {
		return nil, gvr, err
	}

	var firstErr error

	for _, version := range served {
		list, err := ListD8StorageResources(ctx, kubeCl, version)
		if err == nil {
			return list, version, nil
		}

		if firstErr == nil {
			firstErr, gvr = err, version
		}
	}

	return nil, gvr, firstErr
}

func ListD8StorageResources(ctx context.Context, kubeCl *client.KubernetesClient, cr schema.GroupVersionResource) (*unstructured.UnstructuredList, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	storageCR, err := kubeCl.Dynamic().Resource(cr).Namespace(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	return storageCR, err
}

func DeleteD8StorageResources(ctx context.Context, kubeCl *client.KubernetesClient, obj unstructured.Unstructured, cr schema.GroupVersionResource) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	err := kubeCl.Dynamic().Resource(cr).Namespace(obj.GetNamespace()).Delete(ctx, obj.GetName(), metav1.DeleteOptions{})
	if err != nil {
		return fmt.Errorf("delete %s %s: %v", cr, obj.GetName(), err)
	}
	dhlog.FromContext(ctx).InfoContext(ctx, fmt.Sprintf("%s/%s", obj.GetKind(), obj.GetName()))
	return nil
}

func DeleteAllD8ALBResources(ctx context.Context, kubeCl *client.KubernetesClient) error {
	return retry.NewLoop("Delete Deckhouse ALB CRs", 45, 5*time.Second).WithShowError(false).RunContext(ctx, func() error {
		for _, gvr := range v1alpha1.D8ALBGVRs() {
			if err := deleteD8ALBResourcesByGVR(ctx, kubeCl, gvr); err != nil {
				return err
			}
		}

		return nil
	})
}

func deleteD8ALBResourcesByGVR(ctx context.Context, kubeCl *client.KubernetesClient, gvr schema.GroupVersionResource) error {
	listCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	list, err := kubeCl.Dynamic().Resource(gvr).Namespace(metav1.NamespaceAll).List(listCtx, metav1.ListOptions{})
	if err != nil {
		if errors.IsNotFound(err) || meta.IsNoMatchError(err) {
			dhlog.FromContext(ctx).InfoContext(ctx, fmt.Sprintf("Resources kind of %s not found, skipping...", gvr))
			return nil
		}

		return fmt.Errorf("get %s: %w", gvr, err)
	}

	for _, obj := range list.Items {
		if err := deleteD8ALBResource(ctx, kubeCl, gvr, obj); err != nil {
			return err
		}
	}

	return nil
}

func deleteD8ALBResource(ctx context.Context, kubeCl *client.KubernetesClient, gvr schema.GroupVersionResource, obj unstructured.Unstructured) error {
	delCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	err := kubeCl.Dynamic().Resource(gvr).Namespace(obj.GetNamespace()).Delete(delCtx, obj.GetName(), metav1.DeleteOptions{})
	if err != nil {
		if errors.IsNotFound(err) {
			return nil
		}

		return fmt.Errorf("delete %s %s: %w", gvr, obj.GetName(), err)
	}

	if obj.GetNamespace() != "" {
		dhlog.FromContext(ctx).InfoContext(ctx, fmt.Sprintf("%s/%s/%s", obj.GetKind(), obj.GetNamespace(), obj.GetName()))
	} else {
		dhlog.FromContext(ctx).InfoContext(ctx, fmt.Sprintf("%s/%s", obj.GetKind(), obj.GetName()))
	}

	return nil
}

func DeleteAllD8StorageResources(ctx context.Context, kubeCl *client.KubernetesClient) error {
	return retry.NewLoop("Delete Deckhouse Storage CRs", 45, 5*time.Second).WithShowError(false).RunContext(ctx, func() error {
		for _, cr := range v1alpha1.D8StoragesGVRs() {
			storageCRs, cr, err := listInReadableVersion(ctx, kubeCl, cr)
			if err != nil {
				if errors.IsNotFound(err) {
					dhlog.FromContext(ctx).InfoContext(ctx, fmt.Sprintf("Resources kind of %s not found, skipping...", cr))
					continue
				}
				return fmt.Errorf("get %s: %v", cr, err)
			}
			for _, obj := range storageCRs.Items {
				err = DeleteD8StorageResources(ctx, kubeCl, obj, cr)
				if err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func DeleteStorageClasses(ctx context.Context, kubeCl *client.KubernetesClient) error {
	return retry.NewLoop("Delete StorageClasses", 45, 5*time.Second).WithShowError(false).RunContext(ctx, func() error {
		list, err := kubeCl.StorageV1().StorageClasses().List(ctx, metav1.ListOptions{})
		if err != nil {
			return err
		}

		if len(list.Items) == 0 {
			return nil
		}

		var lastError error

		for _, obj := range list.Items {
			err = kubeCl.StorageV1().StorageClasses().Delete(ctx, obj.GetName(), metav1.DeleteOptions{})
			if err != nil && !errors.IsNotFound(err) {
				lastError = err
			}
		}
		return lastError
	})
}

func DeletePods(ctx context.Context, kubeCl *client.KubernetesClient) error {
	return retry.NewLoop("Delete Pods", 45, 5*time.Second).WithShowError(false).RunContext(ctx, func() error {
		pods, err := kubeCl.CoreV1().Pods(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
		if err != nil {
			return err
		}

		for _, pod := range pods.Items {
			// We have to delete only pods with pvc to trigger pv/pvc deletion
			if len(pod.Spec.Volumes) == 0 {
				continue
			}

			podWithPersistentVolumeClaim := false
			for _, volume := range pod.Spec.Volumes {
				if volume.PersistentVolumeClaim != nil {
					podWithPersistentVolumeClaim = true
					break
				}
			}

			if !podWithPersistentVolumeClaim {
				continue
			}

			err := kubeCl.CoreV1().Pods(pod.Namespace).Delete(ctx, pod.Name, metav1.DeleteOptions{})
			if err != nil {
				dhlog.FromContext(ctx).ErrorContext(ctx, err.Error())
			} else {
				dhlog.FromContext(ctx).InfoContext(ctx, fmt.Sprintf("%s/%s", pod.Namespace, pod.Name))
			}
		}

		return nil
	})
}

func DeleteServices(ctx context.Context, kubeCl *client.KubernetesClient) error {
	return retry.NewLoop("Delete Services", 45, 5*time.Second).WithShowError(false).RunContext(ctx, func() error {
		allServices, err := kubeCl.CoreV1().Services(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
		if err != nil {
			return err
		}

		for _, service := range allServices.Items {
			if service.Spec.Type != v1.ServiceTypeLoadBalancer {
				continue
			}

			err := kubeCl.CoreV1().Services(service.Namespace).Delete(ctx, service.Name, metav1.DeleteOptions{})
			if err != nil {
				return err
			}
			dhlog.FromContext(ctx).InfoContext(ctx, fmt.Sprintf("%s/%s", service.Namespace, service.Name))
		}
		return nil
	})
}

func DeletePVC(ctx context.Context, kubeCl *client.KubernetesClient) error {
	return retry.NewLoop("Delete PersistentVolumeClaims", 45, 5*time.Second).WithShowError(false).RunContext(ctx, func() error {
		volumeClaims, err := kubeCl.CoreV1().PersistentVolumeClaims(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
		if err != nil {
			return err
		}

		for _, claim := range volumeClaims.Items {
			err := kubeCl.CoreV1().PersistentVolumeClaims(claim.Namespace).Delete(ctx, claim.Name, metav1.DeleteOptions{})
			if err != nil {
				return err
			}
			dhlog.FromContext(ctx).InfoContext(ctx, fmt.Sprintf("%s/%s", claim.Namespace, claim.Name))
		}
		return nil
	})
}

func WaitForDeckhouseDeploymentDeletion(ctx context.Context, kubeCl *client.KubernetesClient) error {
	return retry.NewLoop("Wait for Deckhouse Deployment deletion", 30, 5*time.Second).WithShowError(false).RunContext(ctx, func() error {
		_, err := kubeCl.AppsV1().Deployments(deckhouseDeploymentNamespace).Get(ctx, deckhouseDeploymentName, metav1.GetOptions{})
		if errors.IsNotFound(err) {
			dhlog.FromContext(ctx).InfoContext(ctx, "Deckhouse Deployment and its dependents are removed")
			return nil
		}

		errStr := "Deckhouse Deployment and its dependents are not removed from the cluster yet"
		if err != nil {
			errStr = fmt.Sprintf("Error during waiting, err: %v", err)
		}
		//goland:noinspection GoErrorStringFormat
		return fmt.Errorf("%s", errStr)
	})
}

func WaitForClustersDeletion(ctx context.Context, kubeCl *client.KubernetesClient) error {
	return retry.NewLoop("Wait for Clusters deletion", 45, 15*time.Second).WithShowError(false).RunContext(ctx, func() error {
		capiGVRs, err := capi.Resolve(kubeCl.Discovery())
		if err != nil {
			if isCAPIClusterUnsupportedErr(err) {
				dhlog.FromContext(ctx).InfoContext(ctx, "All Clusters are deleted from the cluster")
				return nil
			}
			return err
		}

		resources, err := kubeCl.Dynamic().Resource(capiGVRs.ClusterGVR).Namespace(deckhouseClusterNamespace).List(ctx, metav1.ListOptions{})
		if err != nil {
			if isCAPIClusterUnsupportedErr(err) {
				dhlog.FromContext(ctx).InfoContext(ctx, "All Clusters are deleted from the cluster")
				return nil
			}
			return err
		}

		clusters := clustersToDelete(ctx, resources.Items)
		count := len(clusters)
		if count != 0 {
			builder := strings.Builder{}
			for _, item := range clusters {
				fmt.Fprintf(&builder, "\t\t%s/%s\n", item.GetNamespace(), item.GetName())
			}
			return fmt.Errorf("%d Clusters left in the cluster\n%s", count, strings.TrimSuffix(builder.String(), "\n"))
		}

		dhlog.FromContext(ctx).InfoContext(ctx, "All Clusters are deleted from the cluster")
		return nil
	})
}

func WaitForServicesDeletion(ctx context.Context, kubeCl *client.KubernetesClient) error {
	return retry.NewLoop("Wait for Services deletion", 45, 15*time.Second).WithShowError(false).RunContext(ctx, func() error {
		resources, err := kubeCl.CoreV1().Services(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
		if err != nil {
			return err
		}

		var filteredResources []v1.Service
		for _, resource := range resources.Items {
			if resource.Spec.Type == v1.ServiceTypeLoadBalancer {
				filteredResources = append(filteredResources, resource)
			}
		}

		count := len(filteredResources)
		if count != 0 {
			builder := strings.Builder{}
			for _, item := range filteredResources {
				fmt.Fprintf(&builder, "\t\t%s/%s\n", item.Namespace, item.Name)
			}
			return fmt.Errorf("%d Services left in the cluster\n%s", count, strings.TrimSuffix(builder.String(), "\n"))
		}
		dhlog.FromContext(ctx).InfoContext(ctx, "All Services with type LoadBalancer are deleted from the cluster")
		return nil
	})
}

func WaitForPVDeletion(ctx context.Context, kubeCl *client.KubernetesClient) error {
	return retry.NewLoop("Wait for PersistentVolumes deletion", 45, 15*time.Second).WithShowError(false).RunContext(ctx, func() error {
		resources, err := kubeCl.CoreV1().PersistentVolumes().List(ctx, metav1.ListOptions{})
		if err != nil {
			return err
		}

		// Skip PV's provided manually or with reclaimPolicy other than Delete
		annotationKey := "pv.kubernetes.io/provisioned-by"
		var filteredResources []v1.PersistentVolume
		var skipPVs []v1.PersistentVolume
		for _, resource := range resources.Items {
			if _, exists := resource.Annotations[annotationKey]; !exists || resource.Spec.PersistentVolumeReclaimPolicy != v1.PersistentVolumeReclaimDelete {
				skipPVs = append(skipPVs, resource)
			} else {
				filteredResources = append(filteredResources, resource)
			}
		}

		skipPVsCount := len(skipPVs)
		if skipPVsCount != 0 {
			skipPVsInfo := strings.Builder{}
			for _, item := range skipPVs {
				fmt.Fprintf(&skipPVsInfo, "\t\t%s | %s\n", item.Name, item.Status.Phase)
			}
			dhlog.FromContext(ctx).InfoContext(ctx, fmt.Sprintf("%d PersistentVolumes provided manually or with a reclaimPolicy other than Delete were skipped.\n%s", skipPVsCount, strings.TrimSuffix(skipPVsInfo.String(), "\n")))
		}

		count := len(filteredResources)
		if count != 0 {
			remainingPVs := strings.Builder{}
			for _, item := range filteredResources {
				fmt.Fprintf(&remainingPVs, "\t\t%s | %s\n", item.Name, item.Status.Phase)
			}
			return fmt.Errorf("%d PersistentVolumes left in the cluster\n%s", count, strings.TrimSuffix(remainingPVs.String(), "\n"))
		}
		dhlog.FromContext(ctx).InfoContext(ctx, "All PersistentVolumes are deleted from the cluster")
		return nil
	})
}

func WaitForPVCDeletion(ctx context.Context, kubeCl *client.KubernetesClient) error {
	return retry.NewLoop("Wait for PersistentVolumeClaims deletion", 45, 15*time.Second).WithShowError(false).RunContext(ctx, func() error {
		resources, err := kubeCl.CoreV1().PersistentVolumeClaims(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
		if err != nil {
			return err
		}

		// Pending PVCs have no attached PVs, we have to skip them
		var filteredResources []v1.PersistentVolumeClaim
		for _, resource := range resources.Items {
			if resource.Status.Phase != v1.ClaimPending {
				filteredResources = append(filteredResources, resource)
			}
		}

		count := len(filteredResources)
		if count != 0 {
			builder := strings.Builder{}
			for _, item := range resources.Items {
				fmt.Fprintf(&builder, "\t\t%s | %s\n", item.Name, item.Status.Phase)
			}
			return fmt.Errorf("%d PersistentVolumeClaims left in the cluster\n%s", count, strings.TrimSuffix(builder.String(), "\n"))
		}
		dhlog.FromContext(ctx).InfoContext(ctx, "All PersistentVolumeClaims are deleted from the cluster")
		return nil
	})
}

func checkMachinesAPI(kubeCl *client.KubernetesClient, gv schema.GroupVersion) error {
	resourcesList, err := kubeCl.Discovery().ServerResourcesForGroupVersion(gv.String())
	if err != nil {
		return err
	}

	var desiredResources int
	for _, resource := range resourcesList.APIResources {
		if resource.Kind == "Machine" || resource.Kind == "MachineDeployment" {
			desiredResources++
			continue
		}
	}

	if desiredResources < 2 {
		return fmt.Errorf("%d of 2 resources found in the cluster", desiredResources)
	}

	return nil
}

func DeleteMCMMachineDeployments(ctx context.Context, kubeCl *client.KubernetesClient) error {
	return retry.NewLoop("Delete MCM MachineDeployments", 45, 5*time.Second).RunContext(ctx, func() error {
		allMachines, err := kubeCl.Dynamic().Resource(sapcloud.MachineGVR).Namespace(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
		if err != nil {
			return fmt.Errorf("get machines: %v", err)
		}

		for _, machine := range allMachines.Items {
			labels := machine.GetLabels()
			// it needs for force delete machine (without drain)
			labels["force-deletion"] = "True"
			machine.SetLabels(labels)

			content, err := machine.MarshalJSON()
			if err != nil {
				return err
			}

			_, err = kubeCl.Dynamic().Resource(sapcloud.MachineGVR).Namespace(machine.GetNamespace()).Patch(ctx, machine.GetName(), types.MergePatchType, content, metav1.PatchOptions{})
			if err != nil {
				return fmt.Errorf("patch machine %s: %v", machine.GetName(), err)
			}
		}

		allMachineDeployments, err := kubeCl.Dynamic().Resource(sapcloud.MachineDeploymentGVR).Namespace(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
		if err != nil {
			return fmt.Errorf("get machinedeployments: %v", err)
		}

		for _, machineDeployment := range allMachineDeployments.Items {
			namespace := machineDeployment.GetNamespace()
			name := machineDeployment.GetName()
			err := kubeCl.Dynamic().Resource(sapcloud.MachineDeploymentGVR).Namespace(namespace).Delete(ctx, name, metav1.DeleteOptions{})
			if err != nil {
				return fmt.Errorf("delete machinedeployments %s: %v", name, err)
			}
			dhlog.FromContext(ctx).InfoContext(ctx, fmt.Sprintf("%s/%s", namespace, name))
		}
		return nil
	})
}

func WaitForMCMMachinesDeletion(ctx context.Context, kubeCl *client.KubernetesClient) error {
	return retry.NewLoop("Wait for MCM Machines deletion", 45, 15*time.Second).WithShowError(false).RunContext(ctx, func() error {
		resources, err := kubeCl.Dynamic().Resource(sapcloud.MachineGVR).List(ctx, metav1.ListOptions{})
		if err != nil {
			return err
		}

		count := len(resources.Items)
		if count != 0 {
			builder := strings.Builder{}
			for _, item := range resources.Items {
				fmt.Fprintf(&builder, "\t\t%s/%s\n", item.GetNamespace(), item.GetName())
			}
			return fmt.Errorf("%d Machines left in the cluster\n%s", count, strings.TrimSuffix(builder.String(), "\n"))
		}
		dhlog.FromContext(ctx).InfoContext(ctx, "All Machines are deleted from the cluster")
		return nil
	})
}

func checkMCMMachinesAPI(kubeCl *client.KubernetesClient) error {
	return checkMachinesAPI(kubeCl, sapcloud.GV)
}

func DeleteMachinesIfResourcesExist(ctx context.Context, kubeCl *client.KubernetesClient) error {
	err := retry.NewLoop("Get Kubernetes cluster resources for MCM group/version", 5, 5*time.Second).WithShowError(false).
		RunContext(ctx, func() error {
			return checkMCMMachinesAPI(kubeCl)
		})
	if err != nil {
		dhlog.FromContext(ctx).WarnContext(ctx, fmt.Sprintf("Can't get resources in group=machine.sapcloud.io, version=v1alpha1: %v", err))
		if input.NewConfirmation().
			WithMessage("Machines weren't deleted from the cluster. Do you want to continue?").
			WithYesByDefault().
			Ask() {
			return nil
		}
		return fmt.Errorf("Machines deletion aborted.\n")
	}

	err = DeleteMCMMachineDeployments(ctx, kubeCl)
	if err != nil {
		return err
	}

	if err := WaitForMCMMachinesDeletion(ctx, kubeCl); err != nil {
		return err
	}

	// try to remove CAPI machines it needs for static clusters and cluster with cluster api support
	err = retry.NewLoop("Get Kubernetes cluster resources for CAPI group/version", 5, 5*time.Second).WithShowError(false).
		RunContext(ctx, func() error {
			return checkCAPIMachinesAPI(kubeCl)
		})
	if err != nil {
		dhlog.FromContext(ctx).WarnContext(ctx, fmt.Sprintf("Can't get resources in group=cluster.x-k8s.io, version=v1beta2: %v", err))
		if input.NewConfirmation().
			WithMessage("Machines weren't deleted from the cluster. Do you want to continue?").
			WithYesByDefault().
			Ask() {
			return nil
		}
		return fmt.Errorf("Machines deletion aborted.\n")
	}

	err = DeleteCAPIMachineDeployments(ctx, kubeCl)
	if err != nil {
		return err
	}

	return WaitForCAPIMachinesDeletion(ctx, kubeCl)
}

func checkCAPIMachinesAPI(kubeCl *client.KubernetesClient) error {
	_, err := capi.Resolve(kubeCl.Discovery())
	return err
}

func DeleteCAPIMachineDeployments(ctx context.Context, kubeCl *client.KubernetesClient) error {
	return retry.NewLoop("Delete CAPI MachineDeployments", 45, 5*time.Second).RunContext(ctx, func() error {
		capiGVRs, err := capi.Resolve(kubeCl.Discovery())
		if err != nil {
			return fmt.Errorf("resolve CAPI version: %v", err)
		}

		allMachines, err := kubeCl.Dynamic().Resource(capiGVRs.MachineGVR).Namespace(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
		if err != nil {
			return fmt.Errorf("get machines: %v", err)
		}

		if err := patchCAPIMachinesForForceDelete(ctx, kubeCl, capiGVRs, allMachines.Items); err != nil {
			return err
		}

		allMachineDeployments, err := kubeCl.Dynamic().Resource(capiGVRs.MachineDeploymentGVR).Namespace(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
		if err != nil {
			return fmt.Errorf("get machinedeployments: %v", err)
		}

		for _, machineDeployment := range allMachineDeployments.Items {
			namespace := machineDeployment.GetNamespace()
			name := machineDeployment.GetName()
			if name == "master" {
				dhlog.FromContext(ctx).InfoContext(ctx, "Machine deployment 'master' was skipped. It will be deleted later.")
				continue
			}
			err := kubeCl.Dynamic().Resource(capiGVRs.MachineDeploymentGVR).Namespace(namespace).Delete(ctx, name, metav1.DeleteOptions{})
			if err != nil {
				return fmt.Errorf("Delete CAPI machinedeployments %s: %v", name, err)
			}
			dhlog.FromContext(ctx).InfoContext(ctx, fmt.Sprintf("%s/%s", namespace, name))
		}
		return nil
	})
}

func WaitForCAPIMachinesDeletion(ctx context.Context, kubeCl *client.KubernetesClient) error {
	return retry.NewLoop("Wait for CAPI Machines deletion", 45, 15*time.Second).WithShowError(false).RunContext(ctx, func() error {
		capiGVRs, err := capi.Resolve(kubeCl.Discovery())
		if err != nil {
			return err
		}

		resources, err := kubeCl.Dynamic().Resource(capiGVRs.MachineGVR).Namespace(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
		if err != nil {
			return err
		}

		machines := nonMasterCAPIMachines(ctx, resources.Items)
		if err := patchCAPIMachinesForForceDelete(ctx, kubeCl, capiGVRs, machines); err != nil {
			return err
		}

		count := len(machines)
		if count != 0 {
			builder := strings.Builder{}
			for _, item := range machines {
				fmt.Fprintf(&builder, "\t\t%s/%s\n", item.GetNamespace(), item.GetName())
			}
			return fmt.Errorf("%d CAPI Machines left in the cluster\n%s", count, strings.TrimSuffix(builder.String(), "\n"))
		}
		dhlog.FromContext(ctx).InfoContext(ctx, "All CAPI Machines are deleted from the cluster")
		return nil
	})
}

func nonMasterCAPIMachines(ctx context.Context, machines []unstructured.Unstructured) []unstructured.Unstructured {
	result := make([]unstructured.Unstructured, 0, len(machines))
	for _, machine := range machines {
		labels := machine.GetLabels()
		if labels != nil {
			ng, ok := labels["node-group"]
			if ok && ng == "master" {
				dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Machine %s was skipped from delete check because it is in master ng. Continue.", machine.GetName()))
				continue
			}
		}

		result = append(result, machine)
	}

	return result
}

func patchCAPIMachinesForForceDelete(ctx context.Context, kubeCl *client.KubernetesClient, capiGVRs capi.GVRs, machines []unstructured.Unstructured) error {
	patch := make(map[string]interface{})
	if err := capiGVRs.SetForceDeleteDrainTimeout(patch); err != nil {
		return err
	}

	// destroy removes node-controller before the Machines, so nothing else clears its pre-drain hook.
	// MachineSet re-adds the hook to Machines that are not deleting yet, so the wait loop must patch again.
	if err := unstructured.SetNestedField(patch, nil, "metadata", "annotations", capi.NodeManagerPreDrainHookAnnotation); err != nil {
		return err
	}

	content, err := json.Marshal(patch)
	if err != nil {
		return err
	}

	for _, machine := range machines {
		dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Patch machine %s for force delete", machine.GetName()))

		_, err = kubeCl.Dynamic().Resource(capiGVRs.MachineGVR).Namespace(machine.GetNamespace()).Patch(ctx, machine.GetName(), types.MergePatchType, content, metav1.PatchOptions{})
		if err != nil {
			if errors.IsNotFound(err) {
				continue
			}
			return fmt.Errorf("patch machine %s: %v", machine.GetName(), err)
		}

		dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Machine %s patched", machine.GetName()))
	}

	return nil
}
