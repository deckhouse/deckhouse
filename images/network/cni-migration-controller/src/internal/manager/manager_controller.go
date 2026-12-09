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
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	cnimigrationv1alpha1 "deckhouse.io/cni-migration/api/v1alpha1"
)

const (
	cniMigrationPhasePause = "cni-migration.network.deckhouse.io/pause-before-phase"

	// KubeProxy component details
	kubeProxyDaemonSetName = "d8-kube-proxy"
	kubeProxyNamespace     = "kube-system"

	// Deckhouse CNI naming conventions
	cniNamespacePrefix = "d8-cni-"
	cniModulePrefix    = "cni-"
)

// CNIDaemonSetMap maps short CNI names to their DaemonSet names.
var CNIDaemonSetMap = map[string]string{
	cnimigrationv1alpha1.CNINameCilium:       "agent",
	cnimigrationv1alpha1.CNINameFlannel:      "flannel",
	cnimigrationv1alpha1.CNINameSimpleBridge: "simple-bridge",
}

// CNIMigrationReconciler reconciles a CNIMigration object
type CNIMigrationReconciler struct {
	client.Client
	APIReader     client.Reader
	Scheme        *runtime.Scheme
	MigrationName string
}

// Reconcile is the main manager loop
func (r *CNIMigrationReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	// If MigrationName is set, ignore other migrations
	if r.MigrationName != "" && req.Name != r.MigrationName {
		return ctrl.Result{}, nil
	}

	// Fetch the CNIMigration object
	cniMigration := &cnimigrationv1alpha1.CNIMigration{}
	if err := r.Get(ctx, req.NamespacedName, cniMigration); err != nil {
		if errors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}

	if !cniMigration.DeletionTimestamp.IsZero() {
		return r.reconcileDeletion(ctx, cniMigration)
	}

	// Create a patch helper
	originalCNIMigration := cniMigration.DeepCopy()

	// Detect Current CNI if not set
	if cniMigration.Status.CurrentCNI == "" {
		currentCNI, err := r.detectCurrentCNI(ctx)
		if err != nil {
			return ctrl.Result{RequeueAfter: 10 * time.Second}, r.setCondition(
				ctx,
				cniMigration,
				cnimigrationv1alpha1.ConditionCurrentCNIDetectionFailed,
				metav1.ConditionTrue,
				"CNIDetectionError",
				err.Error(),
			)
		}
		cniMigration.Status.CurrentCNI = currentCNI
		if err := r.Status().Patch(ctx, cniMigration, client.MergeFrom(originalCNIMigration)); err != nil {
			return ctrl.Result{}, err
		}
		// Requeue to process with updated status
		return ctrl.Result{Requeue: true}, nil //nolint:staticcheck // Requeue keeps the rate limiter backoff; RequeueAfter would change the retry timing
	}

	// Always update node statistics (Failed, Succeeded count)
	oldStatus := cniMigration.Status.DeepCopy()
	if err := r.updateNodeStatistics(ctx, cniMigration); err != nil {
		return ctrl.Result{}, err
	}

	// If statistics changed, update status immediately to reflect progress/errors
	if r.isNodeStatisticsChanged(oldStatus, &cniMigration.Status) {
		if err := r.Status().Patch(ctx, cniMigration, client.MergeFrom(originalCNIMigration)); err != nil {
			return ctrl.Result{}, err
		}
	}

	// Check for pause annotation
	if val, ok := cniMigration.Annotations[cniMigrationPhasePause]; ok {
		if val == cniMigration.Status.Phase {
			ctrl.Log.Info("Migration paused by annotation", "phase", cniMigration.Status.Phase)
			return ctrl.Result{RequeueAfter: 10 * time.Second}, nil
		}
	}

	if r.hasCondition(cniMigration, cnimigrationv1alpha1.ConditionSucceeded) {
		return ctrl.Result{}, nil
	}
	if !r.hasCondition(cniMigration, cnimigrationv1alpha1.ConditionVPADisabled) {
		return r.prepareVPADisable(ctx, cniMigration)
	}

	// State machine steps
	steps := []struct {
		condition string
		phase     string
		handler   func(context.Context, *cnimigrationv1alpha1.CNIMigration) (bool, string, error)
	}{
		{
			condition: cnimigrationv1alpha1.ConditionAdmissionWebhooksDisabled,
			phase:     cnimigrationv1alpha1.PhasePreparing,
			handler:   r.ensureAdmissionWebhooksDisabled,
		},
		{
			condition: cnimigrationv1alpha1.ConditionEnvironmentPrepared,
			phase:     cnimigrationv1alpha1.PhasePreparing,
			handler:   r.ensureEnvironmentPrepared,
		},
		{
			condition: cnimigrationv1alpha1.ConditionAgentsReady,
			phase:     cnimigrationv1alpha1.PhaseWaitingForAgents,
			handler:   r.ensureAgentsReady,
		},
		{
			condition: cnimigrationv1alpha1.ConditionTargetCNIEnabled,
			phase:     cnimigrationv1alpha1.PhaseEnablingTargetCNI,
			handler:   r.ensureTargetCNIEnabled,
		},
		{
			condition: cnimigrationv1alpha1.ConditionCurrentCNIDisabled,
			phase:     cnimigrationv1alpha1.PhaseDisablingCurrentCNI,
			handler:   r.ensureCurrentCNIDisabled,
		},
		{
			condition: cnimigrationv1alpha1.ConditionNodesCleaned,
			phase:     cnimigrationv1alpha1.PhaseCleaningNodes,
			handler:   r.ensureNodesCleaned,
		},
		{
			condition: cnimigrationv1alpha1.ConditionTargetCNIReady,
			phase:     cnimigrationv1alpha1.PhaseWaitingTargetCNI,
			handler:   r.ensureTargetCNIReady,
		},
		{
			condition: cnimigrationv1alpha1.ConditionPodsRestarted,
			phase:     cnimigrationv1alpha1.PhaseRestartingPods,
			handler:   r.ensurePodsRestarted,
		},
		{
			condition: cnimigrationv1alpha1.ConditionWebhookPodsReady,
			phase:     cnimigrationv1alpha1.PhaseRestoringCluster,
			handler:   r.ensureWebhookPodsReady,
		},
		{
			condition: cnimigrationv1alpha1.ConditionAdmissionWebhooksEnabled,
			phase:     cnimigrationv1alpha1.PhaseRestoringCluster,
			handler:   r.ensureAdmissionWebhooksEnabled,
		},
		{
			condition: cnimigrationv1alpha1.ConditionVPAConfigRestored,
			phase:     cnimigrationv1alpha1.PhaseRestoringCluster,
			handler:   r.ensureVPAConfigRestored,
		},
		{
			condition: cnimigrationv1alpha1.ConditionSucceeded,
			phase:     cnimigrationv1alpha1.PhaseCompleted,
			handler:   r.ensureSucceeded,
		},
	}

	for _, step := range steps {
		if r.hasCondition(cniMigration, step.condition) {
			continue
		}
		// Older managers already confirmed the disable flags as part of EnvironmentPrepared.
		if step.condition == cnimigrationv1alpha1.ConditionAdmissionWebhooksDisabled &&
			r.hasCondition(cniMigration, cnimigrationv1alpha1.ConditionEnvironmentPrepared) {
			continue
		}

		// Update Phase to current step
		if step.phase != cnimigrationv1alpha1.PhaseCompleted && cniMigration.Status.Phase != step.phase {
			cniMigration.Status.Phase = step.phase
			if err := r.Status().Patch(ctx, cniMigration, client.MergeFrom(originalCNIMigration)); err != nil {
				return ctrl.Result{}, err
			}
			// Requeue to process with new Phase
			return ctrl.Result{Requeue: true}, nil //nolint:staticcheck // Requeue keeps the rate limiter backoff; RequeueAfter would change the retry timing
		}

		completed, msg, err := step.handler(ctx, cniMigration)
		if err != nil {
			// Set Condition to False with Error reason
			_ = r.setCondition(
				ctx,
				cniMigration,
				step.condition,
				metav1.ConditionFalse,
				"Error",
				err.Error(),
			)
			return ctrl.Result{}, err
		}

		if !completed {
			if msg == "" {
				msg = "Step in progress"
			}
			// Step started but not finished. Set Condition to False with InProgress reason.
			if err := r.setCondition(
				ctx,
				cniMigration,
				step.condition,
				metav1.ConditionFalse,
				"InProgress",
				msg,
			); err != nil {
				return ctrl.Result{}, err
			}
			return ctrl.Result{RequeueAfter: 5 * time.Second}, nil
		}

		// Success
		if msg == "" {
			msg = "Step completed successfully"
		}
		if err := r.setPhaseCondition(
			ctx,
			cniMigration,
			step.phase,
			step.condition,
			metav1.ConditionTrue,
			"Success",
			msg,
		); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{Requeue: true}, nil //nolint:staticcheck // Requeue keeps the rate limiter backoff; RequeueAfter would change the retry timing
	}

	return ctrl.Result{}, nil
}

func (r *CNIMigrationReconciler) updateNodeStatistics(ctx context.Context, m *cnimigrationv1alpha1.CNIMigration) error {
	// 1. Get Node list to know Total expected
	nodes := &corev1.NodeList{}
	if err := r.List(ctx, nodes); err != nil {
		return err
	}
	m.Status.NodesTotal = len(nodes.Items)

	// 2. Get CNINodeMigrations
	nodeMigrations := &cnimigrationv1alpha1.CNINodeMigrationList{}
	listOpts := []client.ListOption{}
	if m.Namespace != "" {
		listOpts = append(listOpts, client.InNamespace(m.Namespace))
	}
	if err := r.List(ctx, nodeMigrations, listOpts...); err != nil {
		return err
	}

	failed := 0
	var failedSummary []cnimigrationv1alpha1.FailedNodeSummary

	for _, nm := range nodeMigrations.Items {
		for _, c := range nm.Status.Conditions {
			// Check for any condition that is explicitly False with reason Error
			if c.Status == metav1.ConditionFalse && c.Reason == "Error" {
				failed++
				failedSummary = append(failedSummary, cnimigrationv1alpha1.FailedNodeSummary{
					Node:   nm.Name,
					Reason: fmt.Sprintf("[%s] %s", nm.Status.Phase, c.Message),
				})
				break
			}
		}
	}

	m.Status.NodesFailed = failed
	m.Status.FailedSummary = failedSummary

	return nil
}

func (r *CNIMigrationReconciler) isNodeStatisticsChanged(old, new *cnimigrationv1alpha1.CNIMigrationStatus) bool {
	if old.NodesTotal != new.NodesTotal {
		return true
	}
	if old.NodesFailed != new.NodesFailed {
		return true
	}
	if old.NodesSucceeded != new.NodesSucceeded {
		return true
	}
	if len(old.FailedSummary) != len(new.FailedSummary) {
		return true
	}
	return false
}

func (r *CNIMigrationReconciler) hasCondition(m *cnimigrationv1alpha1.CNIMigration, condType string) bool {
	for _, c := range m.Status.Conditions {
		if c.Type == condType && c.Status == metav1.ConditionTrue {
			return true
		}
	}
	return false
}

func (r *CNIMigrationReconciler) setCondition(
	ctx context.Context,
	m *cnimigrationv1alpha1.CNIMigration,
	condType string,
	status metav1.ConditionStatus,
	reason, message string,
) error {
	return r.setPhaseCondition(ctx, m, "", condType, status, reason, message)
}

func (r *CNIMigrationReconciler) setPhaseCondition(
	ctx context.Context,
	m *cnimigrationv1alpha1.CNIMigration,
	phase, condition string,
	status metav1.ConditionStatus,
	reason, message string,
) error {
	original := m.DeepCopy()
	changed := meta.SetStatusCondition(&m.Status.Conditions, metav1.Condition{
		Type: condition, Status: status, Reason: reason, Message: message,
	})
	if phase != "" && m.Status.Phase != phase {
		m.Status.Phase = phase
		changed = true
	}
	if !changed {
		return nil
	}
	return r.Status().Patch(ctx, m, client.MergeFrom(original))
}

func (r *CNIMigrationReconciler) detectCurrentCNI(ctx context.Context) (string, error) {
	var enabledCNIs []string
	for cni := range CNIDaemonSetMap {
		moduleName := cniModulePrefix + cni
		enabled, err := r.isModuleEnabled(ctx, moduleName)
		if err != nil {
			continue // Skip errors, maybe module doesn't exist
		}
		if enabled {
			enabledCNIs = append(enabledCNIs, cni)
		}
	}

	if len(enabledCNIs) == 0 {
		return "", fmt.Errorf("could not detect any enabled CNI module")
	}

	if len(enabledCNIs) > 1 {
		return "", fmt.Errorf("multiple CNI modules are enabled: %v", enabledCNIs)
	}

	return enabledCNIs[0], nil
}

func (r *CNIMigrationReconciler) isModuleEnabled(ctx context.Context, moduleName string) (bool, error) {
	mc := &unstructured.Unstructured{}
	mc.SetGroupVersionKind(schema.GroupVersionKind{
		Group:   "deckhouse.io",
		Version: "v1alpha1",
		Kind:    "ModuleConfig",
	})
	if err := r.Get(ctx, types.NamespacedName{Name: moduleName}, mc); err != nil {
		return false, err
	}

	spec, found, err := unstructured.NestedMap(mc.Object, "spec")
	if err != nil || !found {
		return false, err
	}
	if enabled, ok := spec["enabled"].(bool); ok {
		return enabled, nil
	}
	return false, nil
}

func validateTargetCNI(m *cnimigrationv1alpha1.CNIMigration) error {
	if m.Spec.TargetCNI == "" {
		return fmt.Errorf("targetCNI is not set")
	}

	targetCNI := strings.ToLower(m.Spec.TargetCNI)
	if _, ok := CNIDaemonSetMap[targetCNI]; !ok {
		return fmt.Errorf("unsupported target CNI: %s", m.Spec.TargetCNI)
	}

	if strings.EqualFold(m.Spec.TargetCNI, m.Status.CurrentCNI) {
		return fmt.Errorf("target CNI (%s) is same as current CNI", m.Spec.TargetCNI)
	}

	return nil
}

func (r *CNIMigrationReconciler) ensureEnvironmentPrepared(
	ctx context.Context,
	m *cnimigrationv1alpha1.CNIMigration,
) (bool, string, error) {
	if err := validateTargetCNI(m); err != nil {
		return false, "", err
	}

	// Wait for control-plane-manager DaemonSet to be fully rolled out and ready
	// to ensure Deckhouse queue is not locked when we proceed.
	if ready, msg, err := r.checkControlPlaneManagerReady(ctx); err != nil {
		return false, "", err
	} else if !ready {
		return false, msg, nil
	}

	return true, "Control plane ready for CNI switch", nil
}

func (r *CNIMigrationReconciler) checkControlPlaneManagerReady(ctx context.Context) (bool, string, error) {
	dsList := &appsv1.DaemonSetList{}
	if err := r.List(
		ctx,
		dsList,
		client.InNamespace("kube-system"),
		client.MatchingLabels{"app": "d8-control-plane-manager"},
	); err != nil {
		return false, "", fmt.Errorf("failed to list control-plane-manager DaemonSets: %w", err)
	}

	if len(dsList.Items) == 0 {
		return false, "Waiting for d8-control-plane-manager DaemonSets to be found", nil
	}

	for _, ds := range dsList.Items {
		if ds.Status.DesiredNumberScheduled == 0 {
			return false, fmt.Sprintf("Waiting for %s pods to be scheduled", ds.Name), nil
		}
		if ds.Status.UpdatedNumberScheduled != ds.Status.DesiredNumberScheduled {
			return false, fmt.Sprintf(
				"Waiting for %s DaemonSet to be updated (%d/%d)",
				ds.Name,
				ds.Status.UpdatedNumberScheduled,
				ds.Status.DesiredNumberScheduled,
			), nil
		}
		if ds.Status.NumberReady != ds.Status.DesiredNumberScheduled {
			return false, fmt.Sprintf(
				"Waiting for %s DaemonSet to be fully ready (%d/%d)",
				ds.Name,
				ds.Status.NumberReady,
				ds.Status.DesiredNumberScheduled,
			), nil
		}
	}

	return true, "", nil
}

func (r *CNIMigrationReconciler) ensureAgentsReady(
	ctx context.Context,
	m *cnimigrationv1alpha1.CNIMigration,
) (bool, string, error) {
	nodeMigrations := &cnimigrationv1alpha1.CNINodeMigrationList{}
	if err := r.List(ctx, nodeMigrations); err != nil {
		return false, "", err
	}

	nodes := &corev1.NodeList{}
	if err := r.List(ctx, nodes); err != nil {
		return false, "", err
	}

	if len(nodeMigrations.Items) < len(nodes.Items) {
		return false, fmt.Sprintf(
			"Waiting for node registrations | %d/%d",
			len(nodeMigrations.Items),
			len(nodes.Items),
		), nil
	}

	readyAgents := 0
	for _, nm := range nodeMigrations.Items {
		isReady := false
		for _, cond := range nm.Status.Conditions {
			if cond.Type == cnimigrationv1alpha1.NodeConditionPodsAnnotated && cond.Status == metav1.ConditionTrue {
				readyAgents++
				isReady = true
				break
			}
		}
		if !isReady {
			ctrl.Log.Info("Agent not ready (pods not annotated)", "node", nm.Name, "conditions", nm.Status.Conditions)
		}
	}

	if readyAgents < len(nodes.Items) {
		return false, fmt.Sprintf(
			"Preparing agents (annotating pods) | %d/%d",
			readyAgents,
			len(nodes.Items),
		), nil
	}

	return true, "", nil
}

func (r *CNIMigrationReconciler) ensureTargetCNIEnabled(
	ctx context.Context,
	m *cnimigrationv1alpha1.CNIMigration,
) (bool, string, error) {
	targetCNI := strings.ToLower(m.Spec.TargetCNI)
	moduleName := cniModulePrefix + targetCNI

	// 1. Enable module
	done, err := r.toggleModule(ctx, moduleName, true)
	if err != nil {
		return false, "", err
	}
	if !done {
		return false, fmt.Sprintf("Enabling module %s", moduleName), nil
	}

	// 2. Wait for target CNI pods to be initialized
	dsName, ok := CNIDaemonSetMap[targetCNI]
	if !ok {
		return false, "", fmt.Errorf("unknown CNI: %s", targetCNI)
	}
	dsNamespace := cniNamespacePrefix + targetCNI

	if ok, msg, err := r.checkDaemonSetInitialized(ctx, dsName, dsNamespace); err != nil {
		return false, "", err
	} else if !ok {
		return false, msg, nil
	}

	// 3. If target is NOT Cilium, wait for kube-proxy pods to be initialized
	if targetCNI != cnimigrationv1alpha1.CNINameCilium {
		if ok, msg, err := r.checkDaemonSetInitialized(ctx, kubeProxyDaemonSetName, kubeProxyNamespace); err != nil {
			return false, "", err
		} else if !ok {
			return false, "kube-proxy: " + msg, nil
		}
	}

	return true, "", nil
}

func (r *CNIMigrationReconciler) checkDaemonSetInitialized(
	ctx context.Context,
	name, namespace string,
) (bool, string, error) {
	ds := &appsv1.DaemonSet{}
	if err := r.Get(ctx, types.NamespacedName{Name: name, Namespace: namespace}, ds); err != nil {
		if errors.IsNotFound(err) {
			return false, fmt.Sprintf("Waiting for %s DaemonSet creation", name), nil
		}
		return false, "", err
	}

	if ds.Status.DesiredNumberScheduled == 0 {
		return false, fmt.Sprintf("Waiting for %s pods to be scheduled", name), nil
	}

	pods := &corev1.PodList{}
	if err := r.List(
		ctx,
		pods,
		client.InNamespace(namespace),
		client.MatchingLabels(ds.Spec.Selector.MatchLabels),
	); err != nil {
		return false, "", err
	}

	if len(pods.Items) < int(ds.Status.DesiredNumberScheduled) {
		return false, fmt.Sprintf(
			"Waiting for %s pods creation | %d/%d",
			name,
			len(pods.Items),
			ds.Status.DesiredNumberScheduled,
		), nil
	}

	for _, pod := range pods.Items {
		if pod.Spec.NodeName == "" {
			return false, fmt.Sprintf("Waiting for %s pod %s to be scheduled on a node", name, pod.Name), nil
		}

		for _, status := range pod.Status.InitContainerStatuses {
			if status.State.Waiting != nil {
				reason := status.State.Waiting.Reason
				if isCriticalWaitingReason(reason) {
					return false, "", fmt.Errorf(
						"%s pod %s init container %s failed: %s",
						name,
						pod.Name,
						status.Name,
						reason,
					)
				}
			}
			if status.State.Terminated != nil && status.State.Terminated.ExitCode != 0 {
				return false, "", fmt.Errorf(
					"%s pod %s init container %s terminated with error (exit code %d)",
					name,
					pod.Name,
					status.Name,
					status.State.Terminated.ExitCode,
				)
			}
		}
	}

	return true, "", nil
}

func isCriticalWaitingReason(reason string) bool {
	switch reason {
	case "ErrImagePull", "ImagePullBackOff", "CrashLoopBackOff", "CreateContainerConfigError", "InvalidImageName":
		return true
	}
	return false
}

func (r *CNIMigrationReconciler) ensureCurrentCNIDisabled(
	ctx context.Context,
	m *cnimigrationv1alpha1.CNIMigration,
) (bool, string, error) {
	currentCNI := strings.ToLower(m.Status.CurrentCNI)
	moduleName := cniModulePrefix + currentCNI

	// 1. Disable module
	done, err := r.toggleModule(ctx, moduleName, false)
	if err != nil {
		return false, "", err
	}
	if !done {
		return false, fmt.Sprintf("Disabling module %s", moduleName), nil
	}

	// 2. Wait for only the current CNI agent pods to be deleted.
	dsNamespace := cniNamespacePrefix + currentCNI
	dsName, ok := CNIDaemonSetMap[currentCNI]
	if !ok {
		return false, "", fmt.Errorf("unknown CNI: %s", currentCNI)
	}

	podList := &corev1.PodList{}
	if err := r.List(
		ctx,
		podList,
		client.InNamespace(dsNamespace),
		client.MatchingLabels{"app": dsName},
	); err != nil {
		if errors.IsNotFound(err) {
			return true, "", nil
		}
		return false, "", err
	}

	if len(podList.Items) > 0 {
		return false, fmt.Sprintf(
			"Removing current CNI agent pods | %d/%d",
			m.Status.NodesTotal-len(podList.Items),
			m.Status.NodesTotal,
		), nil
	}

	// 3. If target is Cilium, wait for kube-proxy pods to be removed (if module is disabled)
	targetCNI := strings.ToLower(m.Spec.TargetCNI)
	if targetCNI == cnimigrationv1alpha1.CNINameCilium {
		kpEnabled, err := r.isModuleEnabled(ctx, "kube-proxy")
		if err != nil && !errors.IsNotFound(err) {
			return false, "", err
		}
		// If module is disabled (or not found), wait for pod removal
		if !kpEnabled {
			kpPodList := &corev1.PodList{}
			if err := r.List(
				ctx,
				kpPodList,
				client.InNamespace(kubeProxyNamespace),
				client.MatchingLabels{"app": kubeProxyDaemonSetName},
			); err != nil {
				if !errors.IsNotFound(err) {
					return false, "", err
				}
			} else if len(kpPodList.Items) > 0 {
				return false, fmt.Sprintf(
					"Removing %s pods | %d/%d",
					kubeProxyDaemonSetName,
					m.Status.NodesTotal-len(kpPodList.Items),
					m.Status.NodesTotal,
				), nil
			}
		}
	}

	return true, "", nil
}

func (r *CNIMigrationReconciler) toggleModule(ctx context.Context, moduleName string, enabled bool) (bool, error) {
	mc := &unstructured.Unstructured{}
	mc.SetGroupVersionKind(schema.GroupVersionKind{
		Group:   "deckhouse.io",
		Version: "v1alpha1",
		Kind:    "ModuleConfig",
	})

	err := r.Get(ctx, types.NamespacedName{Name: moduleName}, mc)
	if err != nil {
		if errors.IsNotFound(err) {
			return false, fmt.Errorf("ModuleConfig %s not found", moduleName)
		}
		return false, err
	}

	spec, found, err := unstructured.NestedMap(mc.Object, "spec")
	if err != nil {
		return false, err
	}
	if !found {
		spec = make(map[string]any)
	}

	if currentEnabled, ok := spec["enabled"].(bool); ok && currentEnabled == enabled {
		return true, nil
	}

	spec["enabled"] = enabled
	if err := unstructured.SetNestedMap(mc.Object, spec, "spec"); err != nil {
		return false, err
	}

	if err := r.Update(ctx, mc); err != nil {
		return false, err
	}

	return true, nil
}

func (r *CNIMigrationReconciler) ensureNodesCleaned(
	ctx context.Context,
	m *cnimigrationv1alpha1.CNIMigration,
) (bool, string, error) {
	nodeMigrations := &cnimigrationv1alpha1.CNINodeMigrationList{}
	if err := r.List(ctx, nodeMigrations); err != nil {
		return false, "", err
	}

	// Get total nodes in cluster
	nodes := &corev1.NodeList{}
	if err := r.List(ctx, nodes); err != nil {
		return false, "", err
	}

	cleanedNodes := 0
	for _, nm := range nodeMigrations.Items {
		isCleaned := false
		for _, cond := range nm.Status.Conditions {
			if cond.Type == cnimigrationv1alpha1.NodeConditionCleanupDone && cond.Status == metav1.ConditionTrue {
				cleanedNodes++
				isCleaned = true
				break
			}
		}
		if !isCleaned {
			ctrl.Log.Info("Node not cleaned yet", "node", nm.Name, "conditions", nm.Status.Conditions)
		}
	}

	// Update stats in status
	m.Status.NodesTotal = len(nodes.Items)
	m.Status.NodesSucceeded = cleanedNodes

	if len(nodeMigrations.Items) < len(nodes.Items) {
		return false, fmt.Sprintf(
			"Waiting for node registrations | %d/%d",
			len(nodeMigrations.Items),
			len(nodes.Items),
		), nil
	}

	if cleanedNodes < len(nodes.Items) {
		return false, fmt.Sprintf("Cleaning nodes | %d/%d", cleanedNodes, len(nodes.Items)), nil
	}

	return true, "", nil
}

func (r *CNIMigrationReconciler) ensureTargetCNIReady(
	ctx context.Context,
	m *cnimigrationv1alpha1.CNIMigration,
) (bool, string, error) {
	targetCNI := strings.ToLower(m.Spec.TargetCNI)
	moduleName := cniModulePrefix + targetCNI
	dsName, ok := CNIDaemonSetMap[targetCNI]
	if !ok {
		return false, "", fmt.Errorf("unknown module name: %s", moduleName)
	}

	// 1. Wait for target CNI DaemonSet to be ready
	ds := &appsv1.DaemonSet{}
	err := r.Get(ctx, types.NamespacedName{Name: dsName, Namespace: cniNamespacePrefix + targetCNI}, ds)
	if err != nil {
		if errors.IsNotFound(err) {
			return false, fmt.Sprintf("Waiting for target CNI DaemonSet to be created (%s)", moduleName), nil
		}
		return false, "", err
	}

	if ds.Status.DesiredNumberScheduled == 0 {
		return false, fmt.Sprintf("Waiting for target CNI DaemonSet to schedule pods (%s)", moduleName), nil
	}

	if ds.Status.NumberReady < ds.Status.DesiredNumberScheduled {
		return false, fmt.Sprintf(
			"Waiting for target CNI pods (%s) | %d/%d",
			moduleName,
			ds.Status.NumberReady,
			ds.Status.DesiredNumberScheduled,
		), nil
	}

	// 2. If target is NOT Cilium, ensure kube-proxy is Ready
	if targetCNI != cnimigrationv1alpha1.CNINameCilium {
		kpDS := &appsv1.DaemonSet{}
		if err := r.Get(
			ctx,
			types.NamespacedName{Name: kubeProxyDaemonSetName, Namespace: kubeProxyNamespace},
			kpDS,
		); err != nil {
			if !errors.IsNotFound(err) {
				return false, "", err
			}
			return false, fmt.Sprintf("Waiting for %s DaemonSet to be created", kubeProxyDaemonSetName), nil
		}
		if kpDS.Status.NumberReady < kpDS.Status.DesiredNumberScheduled || kpDS.Status.DesiredNumberScheduled == 0 {
			return false, fmt.Sprintf(
				"Waiting for %s pods | %d/%d",
				kubeProxyDaemonSetName,
				kpDS.Status.NumberReady,
				kpDS.Status.DesiredNumberScheduled,
			), nil
		}
	}

	return true, "", nil
}

func (r *CNIMigrationReconciler) ensurePodsRestarted(
	ctx context.Context,
	m *cnimigrationv1alpha1.CNIMigration,
) (bool, string, error) {
	nodeMigrations := &cnimigrationv1alpha1.CNINodeMigrationList{}
	if err := r.List(ctx, nodeMigrations); err != nil {
		return false, "", err
	}

	nodes := &corev1.NodeList{}
	if err := r.List(ctx, nodes); err != nil {
		return false, "", err
	}

	restartedNodes := 0
	for _, nm := range nodeMigrations.Items {
		isRestarted := false
		for _, cond := range nm.Status.Conditions {
			if cond.Type == cnimigrationv1alpha1.NodeConditionPodsRestarted && cond.Status == metav1.ConditionTrue {
				restartedNodes++
				isRestarted = true
				break
			}
		}
		if !isRestarted {
			ctrl.Log.Info("Node pods restart pending", "node", nm.Name, "conditions", nm.Status.Conditions)
		}
	}

	if restartedNodes < len(nodes.Items) {
		return false, fmt.Sprintf(
			"Restarting pods on nodes | %d/%d",
			restartedNodes,
			len(nodes.Items),
		), nil
	}

	// Publish the separate readiness condition before PodsRestarted becomes true.
	// Without it the hook interprets PodsRestarted as also confirming webhook readiness.
	const condition = cnimigrationv1alpha1.ConditionWebhookPodsReady
	if meta.FindStatusCondition(m.Status.Conditions, condition) == nil {
		if err := r.setCondition(ctx, m, condition, metav1.ConditionFalse, "Pending", "Webhook readiness has not been checked"); err != nil {
			return false, "", err
		}
	}
	return true, "Agents finished deleting pods using the previous CNI", nil
}

func (r *CNIMigrationReconciler) ensureWebhookPodsReady(
	ctx context.Context,
	m *cnimigrationv1alpha1.CNIMigration,
) (bool, string, error) {
	if meta.FindStatusCondition(m.Status.Conditions, cnimigrationv1alpha1.ConditionWebhookPodsReady) == nil {
		// In-flight migrations from older managers already checked readiness in PodsRestarted.
		return true, "Webhook pods are ready", nil
	}
	if ready, msg, err := r.checkWebhookPodsReady(ctx); !ready || err != nil {
		return false, msg, err
	}
	return true, "Webhook pods are ready", nil
}

func (r *CNIMigrationReconciler) checkWebhookPodsReady(ctx context.Context) (bool, string, error) {
	kinds := []string{"ValidatingWebhookConfiguration", "MutatingWebhookConfiguration"}
	for _, kind := range kinds {
		listObj := &unstructured.UnstructuredList{}
		listObj.SetGroupVersionKind(schema.GroupVersionKind{
			Group:   "admissionregistration.k8s.io",
			Version: "v1",
			Kind:    kind + "List",
		})

		err := r.List(ctx, listObj)
		if err != nil {
			return false, "", fmt.Errorf("failed to list %s: %w", kind, err)
		}

		for _, obj := range listObj.Items {
			name := obj.GetName()

			webhooks, found, err := unstructured.NestedSlice(obj.Object, "webhooks")
			if err != nil || !found {
				continue
			}

			for _, w := range webhooks {
				webhook, ok := w.(map[string]any)
				if !ok {
					continue
				}

				clientConfig, found, _ := unstructured.NestedMap(webhook, "clientConfig")
				if !found {
					continue
				}

				svcRef, found, _ := unstructured.NestedMap(clientConfig, "service")
				if !found {
					continue
				}

				ns, _, _ := unstructured.NestedString(svcRef, "namespace")
				svcName, _, _ := unstructured.NestedString(svcRef, "name")

				if ns == "" || svcName == "" {
					continue
				}

				svc := &corev1.Service{}
				if err := r.Get(ctx, types.NamespacedName{Name: svcName, Namespace: ns}, svc); err != nil {
					if errors.IsNotFound(err) {
						// A cluster-scoped webhook configuration can outlive its backend namespace.
						namespace := &corev1.Namespace{}
						namespaceErr := r.APIReader.Get(ctx, types.NamespacedName{Name: ns}, namespace)
						if errors.IsNotFound(namespaceErr) {
							ctrl.Log.Info("Skipping webhook with missing backend namespace",
								"kind", kind, "configuration", name, "namespace", ns, "service", svcName)
							continue
						}
						if namespaceErr != nil {
							return false, "", fmt.Errorf("checking webhook backend namespace %s: %w", ns, namespaceErr)
						}
						return false, fmt.Sprintf(
							"Waiting for service %s/%s for %s %s",
							ns,
							svcName,
							strings.ToLower(kind),
							name,
						), nil
					}
					return false, "", err
				}

				if len(svc.Spec.Selector) == 0 {
					continue
				}

				pods := &corev1.PodList{}
				if err := r.List(
					ctx,
					pods,
					client.InNamespace(ns),
					client.MatchingLabels(svc.Spec.Selector),
				); err != nil {
					return false, "", err
				}

				if len(pods.Items) == 0 {
					return false, fmt.Sprintf(
						"Waiting for pods for %s %s (service %s/%s)",
						strings.ToLower(kind),
						name,
						ns,
						svcName,
					), nil
				}

				anyReady := false
				for _, pod := range pods.Items {
					if isPodReady(&pod) {
						anyReady = true
						break
					}
				}

				if !anyReady {
					return false, fmt.Sprintf(
						"Waiting for ready pods for %s %s (service %s/%s)",
						strings.ToLower(kind),
						name,
						ns,
						svcName,
					), nil
				}
			}
		}
	}

	return true, "", nil
}

func (r *CNIMigrationReconciler) ensureVPAConfigRestored(
	ctx context.Context,
	m *cnimigrationv1alpha1.CNIMigration,
) (bool, string, error) {
	if err := r.restoreVPAModule(ctx, m); err != nil {
		return false, "", err
	}
	return true, "Original VPA configuration restored", nil
}

func (r *CNIMigrationReconciler) ensureSucceeded(
	_ context.Context,
	m *cnimigrationv1alpha1.CNIMigration,
) (bool, string, error) {
	ctrl.Log.Info("Migration successfully completed", "migration", m.Name)
	return true, "", nil
}

// SetupWithManager sets up the controller with the Manager.
func (r *CNIMigrationReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&cnimigrationv1alpha1.CNIMigration{}).
		Owns(&cnimigrationv1alpha1.CNINodeMigration{}).
		Complete(r)
}

func (r *CNIMigrationReconciler) ensureAdmissionWebhooksDisabled(
	ctx context.Context,
	_ *cnimigrationv1alpha1.CNIMigration,
) (bool, string, error) {
	podList := &corev1.PodList{}
	if err := r.List(
		ctx,
		podList,
		client.InNamespace("kube-system"),
		client.MatchingLabels{"component": "kube-apiserver"},
	); err != nil {
		return false, "", fmt.Errorf("failed to list kube-apiserver pods: %w", err)
	}

	if len(podList.Items) == 0 {
		return false, "Waiting for kube-apiserver pods to be found", nil
	}

	for _, pod := range podList.Items {
		if !isPodReady(&pod) {
			return false, fmt.Sprintf("Waiting for kube-apiserver pod %s to be ready", pod.Name), nil
		}

		hasFlag := false
		for _, container := range pod.Spec.Containers {
			if container.Name == "kube-apiserver" {
				for _, arg := range container.Command {
					if strings.Contains(arg, "disable-admission-plugins") &&
						strings.Contains(arg, "MutatingAdmissionWebhook") &&
						strings.Contains(arg, "ValidatingAdmissionWebhook") {
						hasFlag = true
						break
					}
				}
			}
		}

		if !hasFlag {
			return false, fmt.Sprintf("Waiting for kube-apiserver pod %s to apply disable flags", pod.Name), nil
		}
	}

	return true, "Admission webhooks disabled on kube-apiserver", nil
}

func isPodReady(pod *corev1.Pod) bool {
	if pod.DeletionTimestamp != nil {
		return false
	}
	if pod.Status.Phase != corev1.PodRunning {
		return false
	}
	for _, c := range pod.Status.Conditions {
		if c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue {
			return true
		}
	}
	return false
}
