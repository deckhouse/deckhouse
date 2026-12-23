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

package nodeoperation

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	deckhousev1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
	v1alpha1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1alpha1"
	nodecommon "github.com/deckhouse/node-controller/internal/common"
	"github.com/deckhouse/node-controller/internal/register"
)

const (
	testEngineDigest = "sha256:6a88ea8f40e263f95eb48abdb0dbb9afbd52a0fb8ca053d59beeb36b7662ac30"
	testOldDigest    = "sha256:32803184aa2b55b57eee9ecf59e3b348f8b8e26a2b2eac5d006cedfa1575f0f2"
	testEngineRepo   = "registry.d8-system.svc:5001/system/deckhouse/modules"
)

func newEngineUpgradeTestReconciler(t *testing.T, objs ...client.Object) (*Reconciler, client.Client) {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, v1alpha1.AddToScheme(scheme))
	require.NoError(t, deckhousev1.AddToScheme(scheme))
	// Intentionally omit internalv1alpha1 from the fake scheme so unstructured NodeConfig
	// fixtures preserve future fields like status.osImage.version without pruning.
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithIndex(&v1alpha1.NodeOperation{}, v1alpha1.NodeOperationNodeNameField, func(obj client.Object) []string {
			return []string{obj.(*v1alpha1.NodeOperation).Spec.NodeName}
		}).
		WithStatusSubresource(&v1alpha1.NodeOperation{}).
		WithObjects(objs...).
		Build()

	r := &Reconciler{
		Base: register.Base{
			Client:   c,
			Recorder: record.NewFakeRecorder(16),
		},
		apiReader: c,
	}
	return r, c
}

func testEngineNode(name, systemType, bootID string, ready bool) *corev1.Node {
	status := corev1.ConditionFalse
	if ready {
		status = corev1.ConditionTrue
	}
	labels := map[string]string{
		nodecommon.NodeGroupLabel: "engine",
	}
	if systemType != "" {
		labels[nodecommon.NodeSystemTypeLabel] = systemType
	}
	return &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name, UID: "node-uid", Labels: labels},
		Status: corev1.NodeStatus{
			NodeInfo:   corev1.NodeSystemInfo{BootID: bootID},
			Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: status}},
		},
	}
}

func testEngineModule(phase, source string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "deckhouse.io/v1alpha1",
			"kind":       "Module",
			"metadata":   map[string]any{"name": engineModuleName},
			"properties": map[string]any{"source": source},
			"status":     map[string]any{"phase": phase},
		},
	}
	return u
}

func testEngineModuleSource(name, repo string) *unstructured.Unstructured {
	return &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "deckhouse.io/v1alpha1",
			"kind":       "ModuleSource",
			"metadata":   map[string]any{"name": name},
			"spec": map[string]any{
				"registry": map[string]any{"repo": repo},
			},
		},
	}
}

func testEngineReleaseCM(version, path, digest string) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      engineReleaseConfigMapName,
			Namespace: cloudInstanceManagerNS,
		},
		Data: map[string]string{
			"version":       version,
			"repository":    path,
			"osImageDigest": digest,
		},
	}
}

const testNodeletDigest = "sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"

func testUnstructuredNodeConfig(name, digest, version, trialDigest, failedDigest string) *unstructured.Unstructured {
	osImage := map[string]any{}
	if digest != "" {
		osImage["digest"] = digest
	}
	if version != "" {
		osImage["version"] = version
	}
	if trialDigest != "" {
		osImage["trialDigest"] = trialDigest
	}
	if failedDigest != "" {
		osImage["failedDigest"] = failedDigest
	}
	status := map[string]any{
		"osImage": osImage,
		"extensions": []any{
			map[string]any{"name": "nodelet", "digest": testNodeletDigest, "state": "Ready"},
		},
	}
	return &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "internal.deckhouse.io/v1alpha1",
			"kind":       "NodeConfig",
			"metadata":   map[string]any{"name": name},
			"spec": map[string]any{
				"extensions": []any{
					map[string]any{"name": "nodelet", "digest": testNodeletDigest},
				},
			},
			"status": status,
		},
	}
}

func testUpgradeEngineOp(name, nodeName string) *v1alpha1.NodeOperation {
	return &v1alpha1.NodeOperation{
		ObjectMeta: metav1.ObjectMeta{
			Name:              name,
			CreationTimestamp: metav1.Now(),
		},
		Spec: v1alpha1.NodeOperationSpec{
			Type:     v1alpha1.NodeOperationTypeUpgradeEngine,
			NodeName: nodeName,
			Drain:    &v1alpha1.NodeOperationDrainSpec{Skip: true},
		},
	}
}

func TestEngineUpgradePreFlightFailuresDoNotCordon(t *testing.T) {
	tests := []struct {
		name       string
		objects    []client.Object
		wantPhase  v1alpha1.NodeOperationPhase
		wantReason string
	}{
		{
			name: "GenericOS node is refused",
			objects: []client.Object{
				testEngineNode("worker-0", string(deckhousev1.SystemTypeGenericOS), "boot-1", true),
				testEngineModule("Ready", "deckhouse"),
				testEngineModuleSource("deckhouse", testEngineRepo),
				testEngineReleaseCM("0.1.25", "engine", testEngineDigest),
				testUpgradeEngineOp("op", "worker-0"),
			},
			wantPhase:  v1alpha1.NodeOperationPhaseFailed,
			wantReason: "UnsupportedSystemType",
		},
		{
			name: "missing engine module fails",
			objects: []client.Object{
				testEngineNode("engine-0", string(deckhousev1.SystemTypeDeckhouseEngine), "boot-1", true),
				testUpgradeEngineOp("op", "engine-0"),
			},
			wantPhase:  v1alpha1.NodeOperationPhaseFailed,
			wantReason: "EngineModuleNotReady",
		},
		{
			name: "engine module not Ready fails",
			objects: []client.Object{
				testEngineNode("engine-0", string(deckhousev1.SystemTypeDeckhouseEngine), "boot-1", true),
				testEngineModule("Reconciling", "deckhouse"),
				testUpgradeEngineOp("op", "engine-0"),
			},
			wantPhase:  v1alpha1.NodeOperationPhaseFailed,
			wantReason: "EngineModuleNotReady",
		},
		{
			name: "invalid digest in engine-release fails",
			objects: []client.Object{
				testEngineNode("engine-0", string(deckhousev1.SystemTypeDeckhouseEngine), "boot-1", true),
				testEngineModule("Ready", "deckhouse"),
				testEngineModuleSource("deckhouse", testEngineRepo),
				testEngineReleaseCM("0.1.25", "engine", "not-a-digest"),
				testUpgradeEngineOp("op", "engine-0"),
			},
			wantPhase:  v1alpha1.NodeOperationPhaseFailed,
			wantReason: "InvalidEngineRelease",
		},
		{
			name: "tagged engine module repository is rejected before drain",
			objects: []client.Object{
				testEngineNode("engine-0", string(deckhousev1.SystemTypeDeckhouseEngine), "boot-1", true),
				testEngineModule("Ready", "deckhouse"),
				testEngineModuleSource("deckhouse", "registry.example.com/modules:tag"),
				testEngineReleaseCM("0.1.25", "engine", testEngineDigest),
				testUnstructuredNodeConfig("engine-0", testOldDigest, "0.1.24", "", ""),
				testUpgradeEngineOp("op", "engine-0"),
			},
			wantPhase:  v1alpha1.NodeOperationPhaseFailed,
			wantReason: "InvalidEngineRelease",
		},
		{
			name: "matching digest completes as AlreadyUpToDate",
			objects: []client.Object{
				testEngineNode("engine-0", string(deckhousev1.SystemTypeDeckhouseEngine), "boot-1", true),
				testEngineModule("Ready", "deckhouse"),
				testEngineModuleSource("deckhouse", testEngineRepo),
				testEngineReleaseCM("0.1.25", "engine", testEngineDigest),
				testUnstructuredNodeConfig("engine-0", testEngineDigest, "0.1.24", "", ""),
				testUpgradeEngineOp("op", "engine-0"),
			},
			wantPhase:  v1alpha1.NodeOperationPhaseCompleted,
			wantReason: "AlreadyUpToDate",
		},
		{
			name: "matching SemVer completes as AlreadyUpToDate",
			objects: []client.Object{
				testEngineNode("engine-0", string(deckhousev1.SystemTypeDeckhouseEngine), "boot-1", true),
				testEngineModule("Ready", "deckhouse"),
				testEngineModuleSource("deckhouse", testEngineRepo),
				testEngineReleaseCM("0.1.25", "engine", testEngineDigest),
				testUnstructuredNodeConfig("engine-0", "", "0.1.25", "", ""),
				testUpgradeEngineOp("op", "engine-0"),
			},
			wantPhase:  v1alpha1.NodeOperationPhaseCompleted,
			wantReason: "AlreadyUpToDate",
		},
		{
			name: "missing NodeConfig fails closed as EngineVersionUnknown",
			objects: []client.Object{
				testEngineNode("engine-0", string(deckhousev1.SystemTypeDeckhouseEngine), "boot-1", true),
				testEngineModule("Ready", "deckhouse"),
				testEngineModuleSource("deckhouse", testEngineRepo),
				testEngineReleaseCM("0.1.25", "engine", testEngineDigest),
				testUpgradeEngineOp("op", "engine-0"),
			},
			wantPhase:  v1alpha1.NodeOperationPhaseFailed,
			wantReason: "EngineVersionUnknown",
		},
		{
			name: "failed target digest fails closed as OSImageQuarantined",
			objects: []client.Object{
				testEngineNode("engine-0", string(deckhousev1.SystemTypeDeckhouseEngine), "boot-1", true),
				testEngineModule("Ready", "deckhouse"),
				testEngineModuleSource("deckhouse", testEngineRepo),
				testEngineReleaseCM("0.1.25", "engine", testEngineDigest),
				testUnstructuredNodeConfig("engine-0", testOldDigest, "0.1.24", "", testEngineDigest),
				testUpgradeEngineOp("op", "engine-0"),
			},
			wantPhase:  v1alpha1.NodeOperationPhaseFailed,
			wantReason: "OSImageQuarantined",
		},
		{
			name: "SemVer downgrade is forbidden",
			objects: []client.Object{
				testEngineNode("engine-0", string(deckhousev1.SystemTypeDeckhouseEngine), "boot-1", true),
				testEngineModule("Ready", "deckhouse"),
				testEngineModuleSource("deckhouse", testEngineRepo),
				testEngineReleaseCM("0.1.25", "engine", testEngineDigest),
				testUnstructuredNodeConfig("engine-0", testOldDigest, "0.1.26", "", ""),
				testUpgradeEngineOp("op", "engine-0"),
			},
			wantPhase:  v1alpha1.NodeOperationPhaseFailed,
			wantReason: "DowngradeForbidden",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r, c := newEngineUpgradeTestReconciler(t, tc.objects...)
			_, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "op"}})
			require.NoError(t, err)

			got := &v1alpha1.NodeOperation{}
			require.NoError(t, c.Get(t.Context(), types.NamespacedName{Name: "op"}, got))
			require.Equal(t, tc.wantPhase, got.Status.Phase)
			require.Equal(t, tc.wantReason, got.Status.Reason)
			require.Nil(t, got.Status.NodeWasUnschedulable, "pre-flight outcome must not touch cordon state")
			require.Nil(t, got.Status.EngineUpgrade)
		})
	}
}

func TestEngineUpgradePinsTargetAndSurvivesConfigMapUpdate(t *testing.T) {
	cm := testEngineReleaseCM("0.2.2", "engine", testEngineDigest)
	r, c := newEngineUpgradeTestReconciler(t,
		testEngineNode("engine-0", string(deckhousev1.SystemTypeDeckhouseEngine), "boot-1", true),
		testEngineModule("Ready", "deckhouse"),
		testEngineModuleSource("deckhouse", testEngineRepo),
		cm,
		testUnstructuredNodeConfig("engine-0", testOldDigest, "0.2.1", "", ""),
		testUpgradeEngineOp("op", "engine-0"),
	)

	_, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "op"}})
	require.NoError(t, err)

	got := &v1alpha1.NodeOperation{}
	require.NoError(t, c.Get(t.Context(), types.NamespacedName{Name: "op"}, got))
	require.Equal(t, v1alpha1.NodeOperationPhaseInProgress, got.Status.Phase)
	require.Equal(t, "WaitingForNode", got.Status.Reason)
	require.Contains(t, got.Status.Message, "upgrade Deckhouse Engine to 0.2.2")
	require.NotNil(t, got.Status.EngineUpgrade)
	require.Equal(t, "0.2.2", got.Status.EngineUpgrade.Version)
	require.Equal(t, testEngineRepo, got.Status.EngineUpgrade.Repository)
	require.Equal(t, "engine", got.Status.EngineUpgrade.Path)
	require.NotNil(t, got.Status.EngineUpgrade.RootFS)
	require.Equal(t, testEngineDigest, got.Status.EngineUpgrade.RootFS.Digest)

	// Mutating engine-release mid-operation must not alter the pinned status.engineUpgrade.
	cm.Data["version"] = "0.2.3"
	cm.Data["osImageDigest"] = testOldDigest
	require.NoError(t, c.Update(t.Context(), cm))

	_, err = r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "op"}})
	require.NoError(t, err)

	require.NoError(t, c.Get(t.Context(), types.NamespacedName{Name: "op"}, got))
	require.Equal(t, "0.2.2", got.Status.EngineUpgrade.Version)
	require.Equal(t, testEngineDigest, got.Status.EngineUpgrade.RootFS.Digest)
}

func TestEngineUpgradeVerificationAfterReboot(t *testing.T) {
	makeRebootingOp := func() *v1alpha1.NodeOperation {
		now := metav1.Now()
		op := testUpgradeEngineOp("op", "engine-0")
		op.Status = v1alpha1.NodeOperationStatus{
			Phase:     v1alpha1.NodeOperationPhaseInProgress,
			Reason:    reasonRebooting,
			BootID:    "boot-1",
			StartedAt: &now,
			EngineUpgrade: &v1alpha1.NodeOperationEngineUpgradeStatus{
				Version:    "0.1.25",
				Repository: testEngineRepo,
				Path:       "engine",
				RootFS: &v1alpha1.NodeOperationEngineUpgradeRootFS{
					Digest: testEngineDigest,
				},
			},
			Conditions: []metav1.Condition{{
				Type:               conditionNodeReported,
				Status:             metav1.ConditionTrue,
				Reason:             "RebootStarted",
				Message:            "rebooting",
				LastTransitionTime: now,
			}},
		}
		return op
	}

	t.Run("waits when the current BootID is missing", func(t *testing.T) {
		r, c := newEngineUpgradeTestReconciler(t,
			testEngineNode("engine-0", string(deckhousev1.SystemTypeDeckhouseEngine), "", true),
			testUnstructuredNodeConfig("engine-0", testEngineDigest, "0.1.25", "", ""),
			makeRebootingOp(),
		)
		res, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "op"}})
		require.NoError(t, err)
		require.Positive(t, res.RequeueAfter)

		got := &v1alpha1.NodeOperation{}
		require.NoError(t, c.Get(t.Context(), types.NamespacedName{Name: "op"}, got))
		require.Equal(t, v1alpha1.NodeOperationPhaseInProgress, got.Status.Phase)
		require.Equal(t, reasonRebooting, got.Status.Reason)
	})

	t.Run("waits when both digests are missing", func(t *testing.T) {
		op := makeRebootingOp()
		op.Status.EngineUpgrade.RootFS.Digest = ""
		r, c := newEngineUpgradeTestReconciler(t,
			testEngineNode("engine-0", string(deckhousev1.SystemTypeDeckhouseEngine), "boot-2", true),
			testUnstructuredNodeConfig("engine-0", "", "0.1.25", "", ""),
			op,
		)
		res, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "op"}})
		require.NoError(t, err)
		require.Positive(t, res.RequeueAfter)

		got := &v1alpha1.NodeOperation{}
		require.NoError(t, c.Get(t.Context(), types.NamespacedName{Name: "op"}, got))
		require.Equal(t, v1alpha1.NodeOperationPhaseInProgress, got.Status.Phase)
		require.Equal(t, reasonRebooting, got.Status.Reason)
	})

	t.Run("waits when BootID changed but NodeConfig still has old digest", func(t *testing.T) {
		r, c := newEngineUpgradeTestReconciler(t,
			testEngineNode("engine-0", string(deckhousev1.SystemTypeDeckhouseEngine), "boot-2", true),
			testUnstructuredNodeConfig("engine-0", testOldDigest, "", "", ""),
			makeRebootingOp(),
		)
		res, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "op"}})
		require.NoError(t, err)
		require.Positive(t, res.RequeueAfter)

		got := &v1alpha1.NodeOperation{}
		require.NoError(t, c.Get(t.Context(), types.NamespacedName{Name: "op"}, got))
		require.Equal(t, v1alpha1.NodeOperationPhaseInProgress, got.Status.Phase)
		require.Equal(t, reasonRebooting, got.Status.Reason)
	})

	t.Run("completes when NodeConfig reports matching digest", func(t *testing.T) {
		r, c := newEngineUpgradeTestReconciler(t,
			testEngineNode("engine-0", string(deckhousev1.SystemTypeDeckhouseEngine), "boot-2", true),
			testUnstructuredNodeConfig("engine-0", strings.ToUpper(testEngineDigest), "0.1.25", "", ""),
			makeRebootingOp(),
		)
		_, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "op"}})
		require.NoError(t, err)

		got := &v1alpha1.NodeOperation{}
		require.NoError(t, c.Get(t.Context(), types.NamespacedName{Name: "op"}, got))
		require.Equal(t, v1alpha1.NodeOperationPhaseCompleted, got.Status.Phase)
		require.Equal(t, "Succeeded", got.Status.Reason)
	})

	t.Run("waits while trialDigest is still set even if digest matches", func(t *testing.T) {
		r, c := newEngineUpgradeTestReconciler(t,
			testEngineNode("engine-0", string(deckhousev1.SystemTypeDeckhouseEngine), "boot-2", true),
			testUnstructuredNodeConfig("engine-0", testEngineDigest, "0.1.25", testEngineDigest, ""),
			makeRebootingOp(),
		)
		res, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "op"}})
		require.NoError(t, err)
		require.Positive(t, res.RequeueAfter)

		got := &v1alpha1.NodeOperation{}
		require.NoError(t, c.Get(t.Context(), types.NamespacedName{Name: "op"}, got))
		require.Equal(t, v1alpha1.NodeOperationPhaseInProgress, got.Status.Phase)
		require.Equal(t, reasonRebooting, got.Status.Reason)
	})

	t.Run("ignores stale failedDigest from another release", func(t *testing.T) {
		r, c := newEngineUpgradeTestReconciler(t,
			testEngineNode("engine-0", string(deckhousev1.SystemTypeDeckhouseEngine), "boot-2", true),
			testUnstructuredNodeConfig("engine-0", testOldDigest, "", "", "sha256:0000000000000000000000000000000000000000000000000000000000000000"),
			makeRebootingOp(),
		)
		res, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "op"}})
		require.NoError(t, err)
		require.Positive(t, res.RequeueAfter)

		got := &v1alpha1.NodeOperation{}
		require.NoError(t, c.Get(t.Context(), types.NamespacedName{Name: "op"}, got))
		require.Equal(t, v1alpha1.NodeOperationPhaseInProgress, got.Status.Phase)
	})

	t.Run("ignores NodeReported Succeeded so post-reboot verification cannot be bypassed", func(t *testing.T) {
		op := makeRebootingOp()
		op.Status.Reason = "WaitingForNode"
		op.Status.Conditions[0].Reason = "Succeeded"
		r, c := newEngineUpgradeTestReconciler(t,
			testEngineNode("engine-0", string(deckhousev1.SystemTypeDeckhouseEngine), "boot-1", true),
			testUnstructuredNodeConfig("engine-0", testOldDigest, "", "", ""),
			op,
		)
		_, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "op"}})
		require.NoError(t, err)

		got := &v1alpha1.NodeOperation{}
		require.NoError(t, c.Get(t.Context(), types.NamespacedName{Name: "op"}, got))
		require.Equal(t, v1alpha1.NodeOperationPhaseInProgress, got.Status.Phase)
	})

	t.Run("fails when NodeConfig reports matching failedDigest", func(t *testing.T) {
		r, c := newEngineUpgradeTestReconciler(t,
			testEngineNode("engine-0", string(deckhousev1.SystemTypeDeckhouseEngine), "boot-2", true),
			testUnstructuredNodeConfig("engine-0", testOldDigest, "", "", strings.ToUpper(testEngineDigest)),
			makeRebootingOp(),
		)
		_, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "op"}})
		require.NoError(t, err)

		got := &v1alpha1.NodeOperation{}
		require.NoError(t, c.Get(t.Context(), types.NamespacedName{Name: "op"}, got))
		require.Equal(t, v1alpha1.NodeOperationPhaseFailed, got.Status.Phase)
		require.Equal(t, "EngineUpgradeRolledBack", got.Status.Reason)
	})
}

func TestEngineUpgradePrefersStatusEngineVersion(t *testing.T) {
	nc := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "internal.deckhouse.io/v1alpha1",
			"kind":       "NodeConfig",
			"metadata":   map[string]any{"name": "engine-0"},
			"spec": map[string]any{
				"extensions": []any{
					map[string]any{"name": "nodelet", "digest": testNodeletDigest},
				},
			},
			"status": map[string]any{
				"engine": map[string]any{
					"rootfs": map[string]any{
						"version": "0.1.26",
					},
				},
				"osImage": map[string]any{
					"digest":  testOldDigest,
					"version": "0.1.25",
				},
				"extensions": []any{
					map[string]any{"name": "nodelet", "digest": testNodeletDigest, "state": "Ready"},
				},
			},
		},
	}

	r, c := newEngineUpgradeTestReconciler(t,
		testEngineNode("engine-0", string(deckhousev1.SystemTypeDeckhouseEngine), "boot-1", true),
		testEngineModule("Ready", "deckhouse"),
		testEngineModuleSource("deckhouse", testEngineRepo),
		testEngineReleaseCM("0.1.25", "engine", testEngineDigest),
		nc,
		testUpgradeEngineOp("op", "engine-0"),
	)

	_, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "op"}})
	require.NoError(t, err)

	got := &v1alpha1.NodeOperation{}
	require.NoError(t, c.Get(t.Context(), types.NamespacedName{Name: "op"}, got))
	require.Equal(t, v1alpha1.NodeOperationPhaseFailed, got.Status.Phase)
	require.Equal(t, "DowngradeForbidden", got.Status.Reason)
}

func TestEngineUpgradeFailsClosedOnExistingTrial(t *testing.T) {
	node := testEngineNode("engine-0", string(deckhousev1.SystemTypeDeckhouseEngine), "boot-1", true)
	nc := testUnstructuredNodeConfig(node.Name, testEngineDigest, "0.1.25", testOldDigest, "")
	r, c := newEngineUpgradeTestReconciler(t, node, nc,
		testEngineModule("Ready", "deckhouse"),
		testEngineModuleSource("deckhouse", testEngineRepo),
		testEngineReleaseCM("0.1.25", "engine", testEngineDigest),
		testUpgradeEngineOp("op", node.Name),
	)
	request := ctrl.Request{NamespacedName: types.NamespacedName{Name: "op"}}

	_, err := r.Reconcile(t.Context(), request)
	require.NoError(t, err)

	got := &v1alpha1.NodeOperation{}
	require.NoError(t, c.Get(t.Context(), request.NamespacedName, got))
	require.Equal(t, v1alpha1.NodeOperationPhaseFailed, got.Status.Phase)
	require.Equal(t, "TrialInProgress", got.Status.Reason)
	require.Nil(t, got.Status.EngineUpgrade)
	require.Nil(t, got.Status.NodeWasUnschedulable)
}

func testEngineModuleV2(state, repoName string, annotations map[string]string) *unstructured.Unstructured {
	metaObj := map[string]any{"name": "engine"}
	if len(annotations) > 0 {
		ann := make(map[string]any, len(annotations))
		for k, v := range annotations {
			ann[k] = v
		}
		metaObj["annotations"] = ann
	}
	specObj := map[string]any{}
	if repoName != "" {
		specObj["packageRepositoryName"] = repoName
	}
	return &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "deckhouse.io/v1beta1",
			"kind":       "Module",
			"metadata":   metaObj,
			"spec":       specObj,
			"status": map[string]any{
				"summary": map[string]any{"state": state},
			},
		},
	}
}

func TestResolveEngineReleaseSupportsPackageRepository(t *testing.T) {
	t.Run("standalone PackageRepository without ModuleSource succeeds", func(t *testing.T) {
		pr := &unstructured.Unstructured{
			Object: map[string]any{
				"apiVersion": "deckhouse.io/v1alpha1",
				"kind":       "PackageRepository",
				"metadata":   map[string]any{"name": "custom-repo"},
				"spec": map[string]any{
					"registry": map[string]any{"repo": "registry.example.com/custom/modules"},
				},
			},
		}
		_, c := newEngineUpgradeTestReconciler(t,
			testEngineModule("Ready", "custom-repo"),
			pr,
			testEngineReleaseCM("0.2.3", "engine", testEngineDigest),
		)

		target, reason, msg, err := ResolveEngineRelease(t.Context(), c)
		require.NoError(t, err)
		require.Empty(t, reason)
		require.Empty(t, msg)
		require.NotNil(t, target)
		require.Equal(t, "registry.example.com/custom/modules", target.Repository)
		require.Equal(t, "0.2.3", target.Version)
	})
}

func TestResolveEngineReleaseModuleV2(t *testing.T) {
	pr := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "deckhouse.io/v1alpha1",
			"kind":       "PackageRepository",
			"metadata":   map[string]any{"name": "deckhouse"},
			"spec": map[string]any{
				"registry": map[string]any{"repo": "registry.deckhouse.io/deckhouse/ce/modules"},
			},
		},
	}

	t.Run("resolves v1beta1.Module with default deckhouse PackageRepository", func(t *testing.T) {
		_, c := newEngineUpgradeTestReconciler(t,
			testEngineModuleV2("Ready", "", nil),
			pr,
			testEngineReleaseCM("0.2.3", "engine", testEngineDigest),
		)

		target, reason, msg, err := ResolveEngineRelease(t.Context(), c)
		require.NoError(t, err)
		require.Empty(t, reason)
		require.Empty(t, msg)
		require.NotNil(t, target)
		require.Equal(t, "registry.deckhouse.io/deckhouse/ce/modules", target.Repository)
		require.Equal(t, "0.2.3", target.Version)
	})

	t.Run("rejects v1beta1.Module when state is not Ready", func(t *testing.T) {
		_, c := newEngineUpgradeTestReconciler(t,
			testEngineModuleV2("Updating", "deckhouse", nil),
			pr,
			testEngineReleaseCM("0.2.3", "engine", testEngineDigest),
		)

		target, reason, msg, err := ResolveEngineRelease(t.Context(), c)
		require.NoError(t, err)
		require.Nil(t, target)
		require.Equal(t, "EngineModuleNotReady", reason)
		require.Contains(t, msg, "Updating")
	})

	t.Run("allows non-SemVer tag when v1beta1.Module dev-mode annotation is true", func(t *testing.T) {
		_, c := newEngineUpgradeTestReconciler(t,
			testEngineModuleV2("Ready", "deckhouse", map[string]string{moduleV2DevModeAnnotation: "true"}),
			pr,
			testEngineReleaseCM("mr66", "engine", testEngineDigest),
		)

		target, reason, msg, err := ResolveEngineRelease(t.Context(), c)
		require.NoError(t, err)
		require.Empty(t, reason)
		require.Empty(t, msg)
		require.NotNil(t, target)
		require.Equal(t, "mr66", target.Version)
	})

	t.Run("rejects non-SemVer tag on v1beta1.Module without dev-mode annotation", func(t *testing.T) {
		_, c := newEngineUpgradeTestReconciler(t,
			testEngineModuleV2("Ready", "deckhouse", nil),
			pr,
			testEngineReleaseCM("mr66", "engine", testEngineDigest),
		)

		target, reason, msg, err := ResolveEngineRelease(t.Context(), c)
		require.NoError(t, err)
		require.Nil(t, target)
		require.Equal(t, "InvalidEngineRelease", reason)
		require.Contains(t, msg, "invalid SemVer")
	})
}

func TestResolveEngineReleaseAllowsNonSemVerWithModulePullOverride(t *testing.T) {
	t.Run("rejects non-SemVer without ModulePullOverride", func(t *testing.T) {
		_, c := newEngineUpgradeTestReconciler(t,
			testEngineModule("Ready", "deckhouse"),
			testEngineModuleSource("deckhouse", testEngineRepo),
			testEngineReleaseCM("mr66", "engine", testEngineDigest),
		)

		target, reason, msg, err := ResolveEngineRelease(t.Context(), c)
		require.NoError(t, err)
		require.Nil(t, target)
		require.Equal(t, "InvalidEngineRelease", reason)
		require.Contains(t, msg, "invalid SemVer")
	})

	t.Run("allows non-SemVer tag when ModulePullOverride/engine is active", func(t *testing.T) {
		mpo := &unstructured.Unstructured{
			Object: map[string]any{
				"apiVersion": "deckhouse.io/v1alpha2",
				"kind":       "ModulePullOverride",
				"metadata":   map[string]any{"name": "engine"},
				"spec":       map[string]any{"imageTag": "mr66"},
			},
		}
		_, c := newEngineUpgradeTestReconciler(t,
			testEngineModule("Ready", "deckhouse"),
			testEngineModuleSource("deckhouse", testEngineRepo),
			mpo,
			testEngineReleaseCM("mr66", "engine", testEngineDigest),
		)

		target, reason, msg, err := ResolveEngineRelease(t.Context(), c)
		require.NoError(t, err)
		require.Empty(t, reason)
		require.Empty(t, msg)
		require.NotNil(t, target)
		require.Equal(t, "mr66", target.Version)
		require.Equal(t, testEngineDigest, target.RootFS.Digest)
	})
}

func TestParseEngineReleaseValidation(t *testing.T) {
	longPath := strings.Repeat("a", maxEnginePathLen+1)
	cases := []struct {
		name           string
		data           map[string]string
		repo           string
		allowNonSemver bool
	}{
		{name: "non-SemVer version", data: map[string]string{"version": "latest", "repository": "engine", "osImageDigest": testEngineDigest}, repo: testEngineRepo},
		{name: "non-SemVer with whitespace under override", data: map[string]string{"version": "mr 66", "repository": "engine", "osImageDigest": testEngineDigest}, repo: testEngineRepo, allowNonSemver: true},
		{name: "non-SemVer with slash under override", data: map[string]string{"version": "mr/66", "repository": "engine", "osImageDigest": testEngineDigest}, repo: testEngineRepo, allowNonSemver: true},
		{name: "leading slash path", data: map[string]string{"version": "0.2.3", "repository": "/engine", "osImageDigest": testEngineDigest}, repo: testEngineRepo},
		{name: "path with tag", data: map[string]string{"version": "0.2.3", "repository": "engine:v0.2.3", "osImageDigest": testEngineDigest}, repo: testEngineRepo},
		{name: "path with query", data: map[string]string{"version": "0.2.3", "repository": "a?b=1", "osImageDigest": testEngineDigest}, repo: testEngineRepo},
		{name: "path with digest", data: map[string]string{"version": "0.2.3", "repository": "engine@sha256:abc", "osImageDigest": testEngineDigest}, repo: testEngineRepo},
		{name: "too long path", data: map[string]string{"version": "0.2.3", "repository": longPath, "osImageDigest": testEngineDigest}, repo: testEngineRepo},
		{name: "empty repo", data: map[string]string{"version": "0.2.3", "repository": "engine", "osImageDigest": testEngineDigest}, repo: ""},
		{name: "repo with query", data: map[string]string{"version": "0.2.3", "repository": "engine", "osImageDigest": testEngineDigest}, repo: "registry.example.com/a?b=1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			target, msg := parseEngineRelease(tc.data, tc.repo, tc.allowNonSemver)
			require.Nil(t, target)
			require.NotEmpty(t, msg)
		})
	}
}

func TestClassifyNodeEngine(t *testing.T) {
	cases := []struct {
		name          string
		state         NodeEngineState
		targetVersion string
		targetDigest  string
		want          EngineNodeClass
	}{
		{"trial overrides digest and version matches", NodeEngineState{TrialDigest: testOldDigest, Digest: testEngineDigest, Version: "1.2.3"}, "1.2.3", testEngineDigest, EngineNodeTrialInProgress},
		{"failed target digest is quarantined", NodeEngineState{FailedDigest: testEngineDigest, Digest: testOldDigest, Version: "1.2.2"}, "1.2.3", testEngineDigest, EngineNodeFailedTarget},
		{"digest match overrides newer version", NodeEngineState{Digest: strings.ToUpper(testEngineDigest), Version: "1.2.4"}, "1.2.3", testEngineDigest, EngineNodeAlreadyUpToDate},
		{"equal SemVer ignores build metadata", NodeEngineState{Version: "v1.2.3+build"}, "1.2.3", testEngineDigest, EngineNodeAlreadyUpToDate},
		{"equal SemVer with different digest is outdated", NodeEngineState{Version: "1.2.3", Digest: testOldDigest}, "1.2.3", testEngineDigest, EngineNodeOutdated},
		{"newer SemVer", NodeEngineState{Version: "1.10.0"}, "1.2.3", testEngineDigest, EngineNodeNewerVersion},
		{"older SemVer even without digest", NodeEngineState{Version: "1.2.3-rc.1"}, "1.2.3", testEngineDigest, EngineNodeOutdated},
		{"non-SemVer target from override with matching digest is up to date", NodeEngineState{Version: "mr59", Digest: testEngineDigest}, "mr59", testEngineDigest, EngineNodeAlreadyUpToDate},
		{"non-SemVer target from override with different digest is outdated", NodeEngineState{Version: "mr59", Digest: testOldDigest}, "mr60", testEngineDigest, EngineNodeOutdated},
		{"non-SemVer target from override without digest fails closed as unknown", NodeEngineState{Version: "mr59"}, "mr60", "", EngineNodeUnknown},
		{"non-SemVer current version against SemVer target fails closed as unknown", NodeEngineState{Version: "1.2"}, "1.2.3", testEngineDigest, EngineNodeUnknown},
		{"nonmatching digest without version", NodeEngineState{Digest: testOldDigest}, "1.2.3", testEngineDigest, EngineNodeUnknown},
		{"no target version or digest", NodeEngineState{Version: "1.2.3"}, "", "", EngineNodeUnknown},
		{"empty digests do not match", NodeEngineState{}, "1.2.3", "", EngineNodeUnknown},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, ClassifyNodeEngine(tc.state, tc.targetVersion, tc.targetDigest))
		})
	}
}

func TestGroupUpgradeChecksOwnerAndPinnedRelease(t *testing.T) {
	for _, tc := range []struct {
		name     string
		ownerUID types.UID
		digest   string
		matches  bool
	}{
		{name: "matching release", ownerUID: "group-uid", digest: testEngineDigest, matches: true},
		{name: "republished release at same version", ownerUID: "group-uid", digest: testOldDigest},
		{name: "different owner UID", ownerUID: "previous-uid", digest: testEngineDigest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			group := &v1alpha1.NodeGroupOperation{ObjectMeta: metav1.ObjectMeta{Name: "engine-upgrade", UID: "group-uid"}}
			snapshot, err := EncodeEngineReleaseSnapshot(&v1alpha1.NodeOperationEngineUpgradeStatus{
				Version: "0.1.25", Repository: testEngineRepo, Path: "engine",
				RootFS: &v1alpha1.NodeOperationEngineUpgradeRootFS{Digest: testEngineDigest},
			})
			require.NoError(t, err)

			group.Annotations = map[string]string{v1alpha1.NodeGroupOperationEngineSnapshotAnnotation: snapshot}

			node := testEngineNode("engine-0", string(deckhousev1.SystemTypeDeckhouseEngine), "boot-1", true)
			op := testUpgradeEngineOp("child", node.Name)
			controller := true
			op.OwnerReferences = []metav1.OwnerReference{{
				APIVersion: v1alpha1.GroupVersion.String(), Kind: "NodeGroupOperation", Name: group.Name, UID: tc.ownerUID, Controller: &controller,
			}}
			r, c := newEngineUpgradeTestReconciler(t, group, node, op,
				testUnstructuredNodeConfig(node.Name, testOldDigest, "0.1.24", "", ""),
				testEngineModule("Ready", "deckhouse"),
				testEngineModuleSource("deckhouse", testEngineRepo), testEngineReleaseCM("0.1.25", "engine", tc.digest))

			key := client.ObjectKeyFromObject(op)
			_, err = r.Reconcile(t.Context(), ctrl.Request{NamespacedName: key})
			require.NoError(t, err)
			require.NoError(t, c.Get(t.Context(), key, op))

			if tc.matches {
				require.NotNil(t, op.Status.EngineUpgrade)
				require.Equal(t, testEngineDigest, op.Status.EngineUpgrade.RootFS.Digest)

				return
			}

			require.Equal(t, v1alpha1.NodeOperationPhaseFailed, op.Status.Phase)
			require.Equal(t, "ReleaseChanged", op.Status.Reason)
			require.Nil(t, op.Status.EngineUpgrade)
			require.Nil(t, op.Status.NodeWasUnschedulable)
			require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(node), node))
			require.False(t, node.Spec.Unschedulable)
			require.NotContains(t, node.Annotations, nodecommon.DrainingAnnotation)
		})
	}
}
