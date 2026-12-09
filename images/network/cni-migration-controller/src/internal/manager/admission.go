/*
Copyright 2025 Flant JSC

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

package manager

import (
	"context"
	"fmt"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	cnimigrationv1alpha1 "deckhouse.io/cni-migration/api/v1alpha1"
)

const (
	admissionFinalizer = "network.deckhouse.io/cni-migration-admission"
	vpaConfigOwner     = "network.deckhouse.io/cni-migration-vpa"
	vpaModule          = "vertical-pod-autoscaler"
	systemNamespace    = "kube-system"
)

func (r *CNIMigrationReconciler) prepareVPADisable(ctx context.Context, m *cnimigrationv1alpha1.CNIMigration) (ctrl.Result, error) {
	if err := validateTargetCNI(m); err != nil {
		return ctrl.Result{}, r.setCondition(ctx, m, cnimigrationv1alpha1.ConditionEnvironmentPrepared, metav1.ConditionFalse, "Error", err.Error())
	}

	retry := ctrl.Result{RequeueAfter: 5 * time.Second}
	const condition = cnimigrationv1alpha1.ConditionVPADisabled
	if m.Status.Phase == "" {
		return retry, r.setPhaseCondition(ctx, m, cnimigrationv1alpha1.PhasePreparing, condition,
			metav1.ConditionFalse, "InProgress", "Waiting for the vertical-pod-autoscaler module to stop")
	}

	if !controllerutil.ContainsFinalizer(m, admissionFinalizer) {
		original := m.DeepCopy()
		controllerutil.AddFinalizer(m, admissionFinalizer)
		return retry, r.Patch(ctx, m, client.MergeFromWithOptions(original, client.MergeFromWithOptimisticLock{}))
	}

	if err := r.disableVPAModule(ctx, m); err != nil {
		return ctrl.Result{}, err
	}

	// The module is removed asynchronously after updating its configuration.
	var updater appsv1.Deployment
	err := r.APIReader.Get(ctx, client.ObjectKey{Namespace: systemNamespace, Name: "vpa-updater"}, &updater)
	if err == nil {
		return retry, nil
	}
	if !errors.IsNotFound(err) {
		return ctrl.Result{}, err
	}
	var pods corev1.PodList
	if err := r.APIReader.List(ctx, &pods, client.InNamespace(systemNamespace), client.MatchingLabels{"tier": "vpa-controller"}); err != nil {
		return ctrl.Result{}, err
	}
	if len(pods.Items) > 0 {
		return retry, nil
	}

	return retry, r.setCondition(ctx, m, condition, metav1.ConditionTrue, "Success", "Vertical Pod Autoscaler disabled")
}

func vpaModuleConfig() *unstructured.Unstructured {
	config := &unstructured.Unstructured{}
	config.SetGroupVersionKind(schema.GroupVersionKind{Group: "deckhouse.io", Version: "v1alpha1", Kind: "ModuleConfig"})
	config.SetName(vpaModule)
	return config
}

func (r *CNIMigrationReconciler) disableVPAModule(ctx context.Context, m *cnimigrationv1alpha1.CNIMigration) error {
	config := vpaModuleConfig()
	err := r.APIReader.Get(ctx, client.ObjectKeyFromObject(config), config)
	missing := errors.IsNotFound(err)
	if err != nil && !missing {
		return err
	}

	// Store the previous setting alongside the temporary override so recovery survives a restart.
	previous := "default"
	if missing {
		previous = "missing"
	} else {
		enabled, explicit, err := unstructured.NestedBool(config.Object, "spec", "enabled")
		if err != nil {
			return err
		}
		if owner := config.GetAnnotations()[vpaConfigOwner]; owner != "" {
			if !strings.HasPrefix(owner, string(m.UID)+":") || enabled || !explicit {
				return fmt.Errorf("temporary VPA ModuleConfig setting changed during migration %s", m.Name)
			}
			return nil
		}
		if explicit {
			if !enabled {
				return nil
			}
			previous = "enabled"
		}
	}

	original := config.DeepCopy()
	annotations := config.GetAnnotations()
	if annotations == nil {
		annotations = make(map[string]string)
	}
	annotations[vpaConfigOwner] = string(m.UID) + ":" + previous
	config.SetAnnotations(annotations)
	if err := unstructured.SetNestedField(config.Object, false, "spec", "enabled"); err != nil {
		return err
	}
	if missing {
		return r.Create(ctx, config)
	}
	return r.Patch(ctx, config, client.MergeFromWithOptions(original, client.MergeFromWithOptimisticLock{}))
}

func (r *CNIMigrationReconciler) restoreVPAModule(ctx context.Context, m *cnimigrationv1alpha1.CNIMigration) error {
	config := vpaModuleConfig()
	if err := r.APIReader.Get(ctx, client.ObjectKeyFromObject(config), config); err != nil {
		return client.IgnoreNotFound(err)
	}
	annotations := config.GetAnnotations()
	previous, owned := strings.CutPrefix(annotations[vpaConfigOwner], string(m.UID)+":")
	if !owned {
		return nil
	}

	enabled, explicit, err := unstructured.NestedBool(config.Object, "spec", "enabled")
	if err != nil {
		return err
	}
	original := config.DeepCopy()
	if explicit && !enabled {
		switch previous {
		case "enabled":
			if err := unstructured.SetNestedField(config.Object, true, "spec", "enabled"); err != nil {
				return err
			}
		case "missing", "default":
			unstructured.RemoveNestedField(config.Object, "spec", "enabled")
		default:
			return fmt.Errorf("invalid saved VPA setting %q", previous)
		}
	}
	delete(annotations, vpaConfigOwner)
	config.SetAnnotations(annotations)
	spec, _, err := unstructured.NestedMap(config.Object, "spec")
	if err != nil {
		return err
	}
	if previous == "missing" && len(spec) == 0 && len(annotations) == 0 &&
		len(config.GetLabels()) == 0 && len(config.GetOwnerReferences()) == 0 && len(config.GetFinalizers()) == 0 {
		uid, version := config.GetUID(), config.GetResourceVersion()
		return client.IgnoreNotFound(r.Delete(ctx, config, client.Preconditions{UID: &uid, ResourceVersion: &version}))
	}
	return r.Patch(ctx, config, client.MergeFromWithOptions(original, client.MergeFromWithOptimisticLock{}))
}

func (r *CNIMigrationReconciler) ensureAdmissionWebhooksEnabled(ctx context.Context, _ *cnimigrationv1alpha1.CNIMigration) (bool, string, error) {
	var configurator corev1.ConfigMap
	err := r.APIReader.Get(ctx, client.ObjectKey{Namespace: "d8-system", Name: "control-plane-configurator"}, &configurator)
	if err != nil && !errors.IsNotFound(err) {
		return false, "", err
	}
	if configurator.Data["disableAdmissionPlugins"] != "" {
		return false, "Waiting for admission disable configuration to be removed", nil
	}

	var pods corev1.PodList
	if err := r.APIReader.List(ctx, &pods, client.InNamespace(systemNamespace), client.MatchingLabels{"component": "kube-apiserver"}); err != nil {
		return false, "", err
	}
	var controlPlane appsv1.DaemonSet
	if err := r.APIReader.Get(ctx, client.ObjectKey{Namespace: systemNamespace, Name: "d8-control-plane-manager"}, &controlPlane); err != nil {
		return false, "", err
	}
	if controlPlane.Status.DesiredNumberScheduled == 0 || len(pods.Items) < int(controlPlane.Status.DesiredNumberScheduled) {
		return false, "Waiting for kube-apiserver on every control-plane node", nil
	}
	for i := range pods.Items {
		pod := &pods.Items[i]
		if !isPodReady(pod) || admissionWebhooksDisabled(pod) {
			return false, fmt.Sprintf("Waiting for admission webhooks on %s", pod.Name), nil
		}
	}
	return true, "Admission webhooks enabled on kube-apiserver", nil
}

func admissionWebhooksDisabled(pod *corev1.Pod) bool {
	for _, container := range pod.Spec.Containers {
		if container.Name == "kube-apiserver" {
			for _, arg := range append(append([]string{}, container.Command...), container.Args...) {
				if plugins, ok := strings.CutPrefix(arg, "--disable-admission-plugins="); ok {
					for plugin := range strings.SplitSeq(plugins, ",") {
						if plugin == "MutatingAdmissionWebhook" || plugin == "ValidatingAdmissionWebhook" {
							return true
						}
					}
				}
			}
		}
	}
	return false
}

func (r *CNIMigrationReconciler) reconcileDeletion(ctx context.Context, m *cnimigrationv1alpha1.CNIMigration) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(m, admissionFinalizer) {
		return ctrl.Result{}, nil
	}

	if !r.hasCondition(m, cnimigrationv1alpha1.ConditionAdmissionWebhooksEnabled) {
		restored, msg, err := r.ensureAdmissionWebhooksEnabled(ctx, m)
		if err != nil {
			return ctrl.Result{}, err
		}
		if !restored {
			return ctrl.Result{RequeueAfter: 5 * time.Second}, r.setCondition(ctx, m, cnimigrationv1alpha1.ConditionAdmissionWebhooksEnabled,
				metav1.ConditionFalse, "InProgress", msg)
		}
	}
	if err := r.restoreVPAModule(ctx, m); err != nil {
		return ctrl.Result{}, err
	}

	original := m.DeepCopy()
	controllerutil.RemoveFinalizer(m, admissionFinalizer)
	return ctrl.Result{}, r.Patch(ctx, m, client.MergeFromWithOptions(original, client.MergeFromWithOptimisticLock{}))
}
