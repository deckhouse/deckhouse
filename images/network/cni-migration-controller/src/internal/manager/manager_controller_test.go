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

package manager

import (
	"reflect"
	"testing"

	admissionv1 "k8s.io/api/admissionregistration/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	migrationv1 "deckhouse.io/cni-migration/api/v1alpha1"
)

func TestMigrationRejectsCurrentCNI(t *testing.T) {
	ctx := t.Context()
	scheme := runtime.NewScheme()
	for _, register := range []func(*runtime.Scheme) error{corev1.AddToScheme, migrationv1.AddToScheme} {
		if err := register(scheme); err != nil {
			t.Fatal(err)
		}
	}
	m := &migrationv1.CNIMigration{
		ObjectMeta: metav1.ObjectMeta{Name: "migration"},
		Spec:       migrationv1.CNIMigrationSpec{TargetCNI: migrationv1.CNINameFlannel},
	}
	currentCNI := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "deckhouse.io/v1alpha1",
		"kind":       "ModuleConfig",
		"metadata":   map[string]any{"name": "cni-flannel"},
		"spec":       map[string]any{"enabled": true},
	}}
	kube := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(m).WithObjects(m, currentCNI).Build()
	r := &CNIMigrationReconciler{Client: kube, APIReader: kube}
	key := client.ObjectKeyFromObject(m)
	for range 2 {
		if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatal(err)
		}
	}
	if err := kube.Get(ctx, key, m); err != nil {
		t.Fatal(err)
	}

	// The CLI displays the error and exits on a False condition with reason Error.
	condition := meta.FindStatusCondition(m.Status.Conditions, migrationv1.ConditionEnvironmentPrepared)
	if condition == nil || condition.Status != metav1.ConditionFalse || condition.Reason != "Error" ||
		condition.Message != "target CNI (flannel) is same as current CNI" {
		t.Fatalf("unexpected validation condition: %+v", condition)
	}
	if m.Status.Phase != "" || len(m.Finalizers) != 0 {
		t.Fatalf("invalid migration started: phase=%q finalizers=%v", m.Status.Phase, m.Finalizers)
	}
	config := vpaModuleConfig()
	if err := kube.Get(ctx, client.ObjectKeyFromObject(config), config); !errors.IsNotFound(err) {
		t.Fatalf("expected no VPA ModuleConfig after validation, got %v", err)
	}
}

func TestMigrationRecordsAdmissionWebhooksDisabledDuringPreparation(t *testing.T) {
	ctx := t.Context()
	scheme := runtime.NewScheme()
	for _, register := range []func(*runtime.Scheme) error{corev1.AddToScheme, migrationv1.AddToScheme} {
		if err := register(scheme); err != nil {
			t.Fatal(err)
		}
	}
	m := &migrationv1.CNIMigration{
		ObjectMeta: metav1.ObjectMeta{Name: "migration"},
		Spec:       migrationv1.CNIMigrationSpec{TargetCNI: migrationv1.CNINameFlannel},
		Status:     migrationv1.CNIMigrationStatus{Phase: migrationv1.PhasePreparing, CurrentCNI: migrationv1.CNINameCilium},
	}
	meta.SetStatusCondition(&m.Status.Conditions, metav1.Condition{
		Type: migrationv1.ConditionVPADisabled, Status: metav1.ConditionTrue, Reason: "Success",
	})
	apiServer := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: systemNamespace, Name: "apiserver", Labels: map[string]string{"component": "kube-apiserver"}},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "kube-apiserver"}}},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
		},
	}
	kube := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(m).WithObjects(m, apiServer).Build()
	r := &CNIMigrationReconciler{Client: kube, APIReader: kube}
	request := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(m)}
	for _, state := range []metav1.ConditionStatus{metav1.ConditionFalse, metav1.ConditionTrue} {
		if _, err := r.Reconcile(ctx, request); err != nil {
			t.Fatal(err)
		}
		if err := kube.Get(ctx, request.NamespacedName, m); err != nil {
			t.Fatal(err)
		}
		if condition := meta.FindStatusCondition(m.Status.Conditions, migrationv1.ConditionAdmissionWebhooksDisabled); condition == nil || condition.Status != state {
			t.Fatalf("unexpected admission condition before environment is prepared: %+v, want %s", condition, state)
		}
		if m.Status.Phase != migrationv1.PhasePreparing || meta.IsStatusConditionTrue(m.Status.Conditions, migrationv1.ConditionEnvironmentPrepared) {
			t.Fatalf("environment preparation finished too early: %+v", m.Status)
		}
		if state == metav1.ConditionFalse {
			apiServer.Spec.Containers[0].Command = []string{"kube-apiserver", "--disable-admission-plugins=MutatingAdmissionWebhook,ValidatingAdmissionWebhook"}
			if err := kube.Update(ctx, apiServer); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestCheckWebhookPodsReady(t *testing.T) {
	scheme := runtime.NewScheme()
	for _, addToScheme := range []func(*runtime.Scheme) error{corev1.AddToScheme, admissionv1.AddToScheme} {
		if err := addToScheme(scheme); err != nil {
			t.Fatal(err)
		}
	}

	webhook := func(namespace string) admissionv1.MutatingWebhook {
		return admissionv1.MutatingWebhook{
			Name: namespace + ".example.com",
			ClientConfig: admissionv1.WebhookClientConfig{
				Service: &admissionv1.ServiceReference{Namespace: namespace, Name: "backend"},
			},
		}
	}
	orphan := webhook("removed")
	active := webhook("active")
	namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "active"}}
	service := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Namespace: "active", Name: "backend"},
		Spec:       corev1.ServiceSpec{Selector: map[string]string{"app": "webhook"}},
	}
	readyPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "active", Name: "backend", Labels: service.Spec.Selector},
		Status: corev1.PodStatus{
			Phase:      corev1.PodRunning,
			Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
		},
	}
	for _, tt := range []struct {
		name     string
		webhooks []admissionv1.MutatingWebhook
		objects  []client.Object
		waiting  string
	}{
		{
			name:     "missing namespace",
			webhooks: []admissionv1.MutatingWebhook{orphan},
		},
		{
			name:     "missing service in existing namespace after orphan",
			webhooks: []admissionv1.MutatingWebhook{orphan, active},
			objects:  []client.Object{namespace},
			waiting:  "Waiting for service active/backend for mutatingwebhookconfiguration hooks",
		},
		{
			name:     "missing pods",
			webhooks: []admissionv1.MutatingWebhook{active},
			objects:  []client.Object{namespace, service},
			waiting:  "Waiting for pods for mutatingwebhookconfiguration hooks (service active/backend)",
		},
		{
			name:     "ready backend",
			webhooks: []admissionv1.MutatingWebhook{active},
			objects:  []client.Object{namespace, service, readyPod},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			config := &admissionv1.MutatingWebhookConfiguration{
				ObjectMeta: metav1.ObjectMeta{Name: "hooks"},
				Webhooks:   tt.webhooks,
			}
			kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(config).WithObjects(tt.objects...).Build()
			r := &CNIMigrationReconciler{Client: kubeClient, APIReader: kubeClient}
			ok, msg, err := r.checkWebhookPodsReady(t.Context())
			if err != nil || ok != (tt.waiting == "") || msg != tt.waiting {
				t.Fatalf("got ready=%t, message=%q, error=%v, want message=%q", ok, msg, err, tt.waiting)
			}
		})
	}
}

func TestRestoreVPAConfiguration(t *testing.T) {
	for _, tc := range []struct {
		name   string
		exists bool
		spec   map[string]any
	}{
		{name: "absent"},
		{name: "default", exists: true, spec: map[string]any{"settings": map[string]any{"logLevel": "Info"}}},
		{name: "enabled", exists: true, spec: map[string]any{"enabled": true}},
		{name: "disabled", exists: true, spec: map[string]any{"enabled": false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			migration := &migrationv1.CNIMigration{ObjectMeta: metav1.ObjectMeta{Name: "migration", UID: "migration-uid"}}
			builder := fake.NewClientBuilder()
			if tc.exists {
				config := vpaModuleConfig()
				config.Object["spec"] = tc.spec
				builder.WithObjects(config)
			}
			kube := builder.Build()
			r := &CNIMigrationReconciler{Client: kube, APIReader: kube}
			for range 2 {
				if err := r.disableVPAModule(ctx, migration); err != nil {
					t.Fatal(err)
				}
			}
			config := vpaModuleConfig()
			if err := kube.Get(ctx, client.ObjectKeyFromObject(config), config); err != nil {
				t.Fatal(err)
			}
			if got, found, err := unstructured.NestedBool(config.Object, "spec", "enabled"); err != nil || !found || got {
				t.Fatalf("disabled spec.enabled = %v, found = %v, error = %v", got, found, err)
			}
			for range 2 {
				if err := r.restoreVPAModule(ctx, migration); err != nil {
					t.Fatal(err)
				}
			}
			err := kube.Get(ctx, client.ObjectKeyFromObject(config), config)
			if !tc.exists {
				if !errors.IsNotFound(err) {
					t.Fatalf("temporary ModuleConfig still exists: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(config.Object["spec"], tc.spec) || config.GetAnnotations()[vpaConfigOwner] != "" {
				t.Fatalf("unexpected restored ModuleConfig: spec=%v annotations=%v", config.Object["spec"], config.GetAnnotations())
			}
		})
	}
}

func TestMigrationRestoringClusterPhase(t *testing.T) {
	ctx := t.Context()
	scheme := runtime.NewScheme()
	for _, register := range []func(*runtime.Scheme) error{corev1.AddToScheme, appsv1.AddToScheme, admissionv1.AddToScheme, migrationv1.AddToScheme} {
		if err := register(scheme); err != nil {
			t.Fatal(err)
		}
	}
	m := &migrationv1.CNIMigration{
		ObjectMeta: metav1.ObjectMeta{Name: "migration", UID: "migration-uid"},
		Status:     migrationv1.CNIMigrationStatus{Phase: migrationv1.PhaseRestartingPods, CurrentCNI: migrationv1.CNINameCilium},
	}
	for _, condition := range []string{
		migrationv1.ConditionVPADisabled, migrationv1.ConditionAdmissionWebhooksDisabled, migrationv1.ConditionEnvironmentPrepared, migrationv1.ConditionAgentsReady,
		migrationv1.ConditionTargetCNIEnabled, migrationv1.ConditionCurrentCNIDisabled, migrationv1.ConditionNodesCleaned,
		migrationv1.ConditionTargetCNIReady,
	} {
		meta.SetStatusCondition(&m.Status.Conditions, metav1.Condition{Type: condition, Status: metav1.ConditionTrue, Reason: "Success"})
	}
	apiServer := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: systemNamespace, Name: "apiserver", Labels: map[string]string{"component": "kube-apiserver"}},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{
			Name: "kube-apiserver", Args: []string{"--disable-admission-plugins=MutatingAdmissionWebhook"},
		}}},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
		},
	}
	controlPlane := &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{Namespace: systemNamespace, Name: "d8-control-plane-manager"},
		Status:     appsv1.DaemonSetStatus{DesiredNumberScheduled: 1},
	}
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node"}}
	nodeMigration := &migrationv1.CNINodeMigration{ObjectMeta: metav1.ObjectMeta{Name: node.Name}}
	meta.SetStatusCondition(&nodeMigration.Status.Conditions, metav1.Condition{
		Type: migrationv1.NodeConditionPodsRestarted, Status: metav1.ConditionTrue, Reason: "Success",
	})
	webhookService := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Namespace: systemNamespace, Name: "webhook"},
		Spec:       corev1.ServiceSpec{Selector: map[string]string{"app": "webhook"}},
	}
	webhook := &admissionv1.ValidatingWebhookConfiguration{
		ObjectMeta: metav1.ObjectMeta{Name: "webhook"},
		Webhooks: []admissionv1.ValidatingWebhook{{
			Name: "webhook.example.com",
			ClientConfig: admissionv1.WebhookClientConfig{
				Service: &admissionv1.ServiceReference{Namespace: systemNamespace, Name: webhookService.Name},
			},
		}},
	}
	kube := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(m).
		WithObjects(m, apiServer, controlPlane, node, nodeMigration, webhookService, webhook).Build()
	r := &CNIMigrationReconciler{Client: kube, APIReader: kube}
	if err := r.disableVPAModule(ctx, m); err != nil {
		t.Fatal(err)
	}
	key := client.ObjectKeyFromObject(m)
	reconcile := func(wantPhase string) {
		t.Helper()
		if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatal(err)
		}
		if err := kube.Get(ctx, key, m); err != nil {
			t.Fatal(err)
		}
		if m.Status.Phase != wantPhase {
			t.Fatalf("migration phase = %s, want %s", m.Status.Phase, wantPhase)
		}
	}

	reconcile(migrationv1.PhaseRestartingPods)
	if !meta.IsStatusConditionTrue(m.Status.Conditions, migrationv1.ConditionPodsRestarted) ||
		!meta.IsStatusConditionFalse(m.Status.Conditions, migrationv1.ConditionWebhookPodsReady) {
		t.Fatal("pod restarts must finish while webhook pods are still pending")
	}
	reconcile(migrationv1.PhaseRestoringCluster)
	reconcile(migrationv1.PhaseRestoringCluster)
	webhookCondition := meta.FindStatusCondition(m.Status.Conditions, migrationv1.ConditionWebhookPodsReady)
	if webhookCondition == nil || webhookCondition.Status != metav1.ConditionFalse || webhookCondition.Reason != "InProgress" {
		t.Fatalf("migration must wait for webhook pods in RestoringCluster, got %+v", webhookCondition)
	}
	if meta.FindStatusCondition(m.Status.Conditions, migrationv1.ConditionAdmissionWebhooksEnabled) != nil {
		t.Fatal("admission restoration started before webhook pods were ready")
	}
	readyPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: systemNamespace, Name: "webhook", Labels: webhookService.Spec.Selector},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
		},
	}
	if err := kube.Create(ctx, readyPod); err != nil {
		t.Fatal(err)
	}
	reconcile(migrationv1.PhaseRestoringCluster)
	if !meta.IsStatusConditionTrue(m.Status.Conditions, migrationv1.ConditionWebhookPodsReady) {
		t.Fatal("webhook readiness was not recorded")
	}
	reconcile(migrationv1.PhaseRestoringCluster)
	if !meta.IsStatusConditionFalse(m.Status.Conditions, migrationv1.ConditionAdmissionWebhooksEnabled) {
		t.Fatal("migration must wait for admission webhooks to be enabled")
	}
	config := vpaModuleConfig()
	if err := kube.Get(ctx, client.ObjectKeyFromObject(config), config); err != nil {
		t.Fatalf("VPA configuration restored before admission: %v", err)
	}

	apiServer.Spec.Containers[0].Args = nil
	if err := kube.Update(ctx, apiServer); err != nil {
		t.Fatal(err)
	}
	reconcile(migrationv1.PhaseRestoringCluster)
	if !meta.IsStatusConditionTrue(m.Status.Conditions, migrationv1.ConditionAdmissionWebhooksEnabled) {
		t.Fatal("admission restoration was not recorded")
	}
	reconcile(migrationv1.PhaseRestoringCluster)
	if !meta.IsStatusConditionTrue(m.Status.Conditions, migrationv1.ConditionVPAConfigRestored) {
		t.Fatal("VPA configuration restoration was not recorded")
	}
	if err := kube.Get(ctx, client.ObjectKeyFromObject(config), config); !errors.IsNotFound(err) {
		t.Fatalf("temporary VPA ModuleConfig still exists: %v", err)
	}

	reconcile(migrationv1.PhaseCompleted)
	if !meta.IsStatusConditionTrue(m.Status.Conditions, migrationv1.ConditionSucceeded) {
		t.Fatal("migration success was not recorded")
	}
}

func TestMigrationDeletionRestoresVPAAfterAdmission(t *testing.T) {
	ctx := t.Context()
	scheme := runtime.NewScheme()
	for _, register := range []func(*runtime.Scheme) error{corev1.AddToScheme, appsv1.AddToScheme, migrationv1.AddToScheme} {
		if err := register(scheme); err != nil {
			t.Fatal(err)
		}
	}
	m := &migrationv1.CNIMigration{ObjectMeta: metav1.ObjectMeta{
		Name: "migration", UID: "migration-uid", Finalizers: []string{admissionFinalizer},
	}}
	apiServer := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: systemNamespace, Name: "apiserver", Labels: map[string]string{"component": "kube-apiserver"}},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{
			Name: "kube-apiserver", Command: []string{"kube-apiserver", "--disable-admission-plugins=MutatingAdmissionWebhook,ValidatingAdmissionWebhook"},
		}}},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
		},
	}
	controlPlane := &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{Namespace: systemNamespace, Name: "d8-control-plane-manager"},
		Status:     appsv1.DaemonSetStatus{DesiredNumberScheduled: 1},
	}
	kube := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(m).WithObjects(m, apiServer, controlPlane).Build()
	r := &CNIMigrationReconciler{Client: kube, APIReader: kube}
	if err := r.disableVPAModule(ctx, m); err != nil {
		t.Fatal(err)
	}
	if err := kube.Delete(ctx, m); err != nil {
		t.Fatal(err)
	}
	key := client.ObjectKeyFromObject(m)
	if err := kube.Get(ctx, key, m); err != nil {
		t.Fatal(err)
	}
	if _, err := r.reconcileDeletion(ctx, m); err != nil {
		t.Fatal(err)
	}
	if err := kube.Get(ctx, key, m); err != nil || meta.IsStatusConditionTrue(m.Status.Conditions, migrationv1.ConditionAdmissionWebhooksEnabled) {
		t.Fatalf("expected the migration to wait for admission: %v", err)
	}

	apiServer.Spec.Containers[0].Command = []string{"kube-apiserver"}
	if err := kube.Update(ctx, apiServer); err != nil {
		t.Fatal(err)
	}
	if _, err := r.reconcileDeletion(ctx, m); err != nil {
		t.Fatal(err)
	}
	if err := kube.Get(ctx, key, m); !errors.IsNotFound(err) {
		t.Fatalf("cancelled migration still exists after admission was restored: %v", err)
	}
	config := vpaModuleConfig()
	if err := kube.Get(ctx, client.ObjectKeyFromObject(config), config); !errors.IsNotFound(err) {
		t.Fatalf("temporary VPA ModuleConfig still exists: %v", err)
	}
}
