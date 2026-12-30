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

package controller

import (
	gocontext "context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/retry"
	klient "github.com/flant/kube-client/client"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/deckhouse/deckhouse/dhctl/pkg/app/options"
	"github.com/deckhouse/deckhouse/dhctl/pkg/config"
	"github.com/deckhouse/deckhouse/dhctl/pkg/immutable/immutabletest"
	"github.com/deckhouse/deckhouse/dhctl/pkg/infrastructure"
	infraexec "github.com/deckhouse/deckhouse/dhctl/pkg/infrastructure/exec"
	"github.com/deckhouse/deckhouse/dhctl/pkg/infrastructure/plan"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/client"
	"github.com/deckhouse/deckhouse/dhctl/pkg/operations/commander"
	"github.com/deckhouse/deckhouse/dhctl/pkg/operations/converge/context"
	"github.com/deckhouse/deckhouse/dhctl/pkg/state"
	"github.com/deckhouse/deckhouse/dhctl/pkg/util/cache"
)

type stubCloudProvider struct {
	*infrastructure.DummyCloudProvider
	executor infrastructure.Executor
}

func (p *stubCloudProvider) Executor(_ gocontext.Context, _ infrastructure.Step) (infrastructure.Executor, error) {
	return p.executor, nil
}

type stubPermanentNodeExecutor struct {
	*infrastructure.DummyExecutor
	statesDir      string
	planExitCode   int
	planJSON       []byte
	vmResourceType string
	onApply        func(gocontext.Context) error
	applyCalls     int
}

func (e *stubPermanentNodeExecutor) GetStatesDir() string           { return e.statesDir }
func (e *stubPermanentNodeExecutor) Step() infrastructure.Step      { return infrastructure.StaticNodeStep }
func (e *stubPermanentNodeExecutor) Init(_ gocontext.Context) error { return nil }

func (e *stubPermanentNodeExecutor) IsVMChange(rc plan.ResourceChange) bool {
	return e.vmResourceType != "" && rc.Type == e.vmResourceType
}

func (e *stubPermanentNodeExecutor) Plan(_ gocontext.Context, opts infrastructure.PlanOpts) (int, error) {
	if err := os.WriteFile(opts.OutPath, []byte("plan"), 0o600); err != nil {
		return 1, err
	}

	return e.planExitCode, nil
}

func (e *stubPermanentNodeExecutor) Show(_ gocontext.Context, _ infrastructure.ShowOpts) ([]byte, error) {
	return e.planJSON, nil
}

func (e *stubPermanentNodeExecutor) Apply(ctx gocontext.Context, _ infrastructure.ApplyOpts) error {
	e.applyCalls++
	if e.onApply != nil {
		return e.onApply(ctx)
	}

	return nil
}

func newReadyNode(name, providerID string) *corev1.Node {
	return &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec:       corev1.NodeSpec{ProviderID: providerID},
		Status: corev1.NodeStatus{
			Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
		},
	}
}

func mustMarshalPlan(t *testing.T, resourceType string, actions ...plan.Action) []byte {
	t.Helper()

	rawActions := make([]string, 0, len(actions))
	for _, a := range actions {
		rawActions = append(rawActions, string(a))
	}

	data, err := json.Marshal(plan.InfrastructurePlan{
		ResourceChanges: []plan.ResourceChange{{
			Type: resourceType,
			Change: plan.ChangeOp{
				Actions: rawActions,
				Before:  map[string]any{"name": "cluster-system-0"},
				After:   map[string]any{"name": "cluster-system-0"},
			},
		}},
	})
	require.NoError(t, err)

	return data
}

func setRetryInTestEnv(t *testing.T) {
	t.Helper()

	was := retry.InTestEnvironment
	retry.InTestEnvironment = true

	t.Cleanup(func() { retry.InTestEnvironment = was })
}

func newCloudPermanentTestEnv(t *testing.T, nodeName string, executor infrastructure.Executor) (*CloudPermanentNodeGroupController, *context.Context, *client.KubernetesClient, *k8sfake.Clientset) {
	t.Helper()

	candiDir := immutabletest.CandiDir(t)
	workDir := t.TempDir()
	t.Chdir(workDir)
	require.NoError(t, os.WriteFile(filepath.Join(workDir, nodeName+".tfstate"), []byte(`{"version":4}`), 0o600))

	stateCache := cache.NewTestCache()
	require.NoError(t, stateCache.Save(t.Context(), "uuid", []byte("f1e9c0de-0000-4000-8000-000000000000")))

	kubeCl := client.NewFakeKubernetesClient()
	fakeClient, ok := kubeCl.KubeClient.(*klient.Client)
	require.True(t, ok, "fake kube client is not backed by kube-client")

	fakeCS, ok := fakeClient.Interface.(*k8sfake.Clientset)
	require.True(t, ok, "fake kube client is not backed by fake Clientset")

	provider := &stubCloudProvider{
		DummyCloudProvider: infrastructure.NewDummyCloudProvider(),
		executor:           executor,
	}

	convergeCtx := context.NewCommanderContext(t.Context(), context.Params{
		KubeProvider: staticKubeProvider{client: execCapableClient{kubeCl.KubeClient}},
		Cache:        stateCache,
		ChangeParams: infrastructure.ChangeActionSettings{
			AutomaticSettings: infrastructure.AutomaticSettings{
				AutoApproveSettings: infrastructure.AutoApproveSettings{AutoApprove: true},
			},
		},
		ProviderGetter: func(_ gocontext.Context, _ *config.MetaConfig) (infrastructure.CloudProvider, error) {
			return provider, nil
		},
		Opts: &options.GlobalOptions{CandiDir: candiDir, DownloadDir: t.TempDir()},
	}, &commander.CommanderModeParams{
		ClusterConfigurationData: []byte(staticClusterConfiguration),
	})

	ngController := NewNodeGroupController("system", state.NodeGroupInfrastructureState{
		State: map[string][]byte{nodeName: []byte(`{"version":4}`)},
	}, nil, &options.GlobalOptions{})

	return NewCloudPermanentNodeGroupController(ngController), convergeCtx, kubeCl, fakeCS
}

func TestCloudPermanentUpdateNode(t *testing.T) {
	const (
		nodeName      = "cluster-system-0"
		oldProviderID = "vsphere://422d494d-5c94-f6fd-2b8d-7c0e652b5735"
		newProviderID = "vsphere://422df58f-5f79-c84e-e680-308cf2745d7e"
	)

	tests := []struct {
		name                string
		planExitCode        int
		planJSON            []byte
		expectNodeRecreated bool
	}{
		{
			name:                "VM recreation deletes Node before apply",
			planExitCode:        infraexec.HasChangesExitCode,
			planJSON:            mustMarshalPlan(t, "vsphere_virtual_machine", plan.ActionDelete, plan.ActionCreate),
			expectNodeRecreated: true,
		},
		{
			name:                "destructive change without VM destruction keeps Node",
			planExitCode:        infraexec.HasChangesExitCode,
			planJSON:            mustMarshalPlan(t, "vsphere_tag", plan.ActionDelete, plan.ActionCreate),
			expectNodeRecreated: false,
		},
		{
			name:                "in-place update keeps Node",
			planExitCode:        infraexec.HasChangesExitCode,
			planJSON:            mustMarshalPlan(t, "vsphere_virtual_machine", plan.Action("update")),
			expectNodeRecreated: false,
		},
		{
			name:                "no changes in plan keeps Node",
			planExitCode:        0,
			planJSON:            mustMarshalPlan(t, "vsphere_virtual_machine"),
			expectNodeRecreated: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			executor := &stubPermanentNodeExecutor{
				DummyExecutor:  infrastructure.NewDummyExecutor(),
				statesDir:      t.TempDir(),
				planExitCode:   tc.planExitCode,
				planJSON:       tc.planJSON,
				vmResourceType: "vsphere_virtual_machine",
			}

			ctrl, convergeCtx, kubeCl, _ := newCloudPermanentTestEnv(t, nodeName, executor)

			var nodeMissingBeforeApply bool

			executor.onApply = func(ctx gocontext.Context) error {
				_, err := kubeCl.CoreV1().Nodes().Get(ctx, nodeName, metav1.GetOptions{})

				nodeMissingBeforeApply = apierrors.IsNotFound(err)
				if nodeMissingBeforeApply {
					_, createErr := kubeCl.CoreV1().Nodes().Create(ctx, newReadyNode(nodeName, newProviderID), metav1.CreateOptions{})
					return createErr
				}

				return nil
			}

			_, err := kubeCl.CoreV1().Nodes().Create(t.Context(), newReadyNode(nodeName, oldProviderID), metav1.CreateOptions{})
			require.NoError(t, err)

			require.NoError(t, ctrl.updateNode(convergeCtx, nodeName, 0))
			require.Equal(t, 1, executor.applyCalls)

			gotNode, err := kubeCl.CoreV1().Nodes().Get(t.Context(), nodeName, metav1.GetOptions{})
			require.NoError(t, err)

			if tc.expectNodeRecreated {
				require.True(t, nodeMissingBeforeApply, "old Node must be deleted before infrastructure apply recreates the VM")
				require.Equal(t, newProviderID, gotNode.Spec.ProviderID)
			} else {
				require.False(t, nodeMissingBeforeApply, "Node must not be deleted when VM is not destroyed")
				require.Equal(t, oldProviderID, gotNode.Spec.ProviderID)
			}
		})
	}
}

func TestCloudPermanentUpdateNodeBeforeActionErrorsAndIdempotency(t *testing.T) {
	const (
		nodeName      = "cluster-system-0"
		oldProviderID = "vsphere://422d494d-5c94-f6fd-2b8d-7c0e652b5735"
		newProviderID = "vsphere://422df58f-5f79-c84e-e680-308cf2745d7e"
	)

	recreatePlan := mustMarshalPlan(t, "vsphere_virtual_machine", plan.ActionDelete, plan.ActionCreate)

	newRecreateExecutor := func(t *testing.T) *stubPermanentNodeExecutor {
		t.Helper()

		return &stubPermanentNodeExecutor{
			DummyExecutor:  infrastructure.NewDummyExecutor(),
			statesDir:      t.TempDir(),
			planExitCode:   infraexec.HasChangesExitCode,
			planJSON:       recreatePlan,
			vmResourceType: "vsphere_virtual_machine",
		}
	}

	t.Run("aborts apply when Node deletion fails", func(t *testing.T) {
		setRetryInTestEnv(t)

		executor := newRecreateExecutor(t)
		ctrl, convergeCtx, kubeCl, fakeCS := newCloudPermanentTestEnv(t, nodeName, executor)

		_, err := kubeCl.CoreV1().Nodes().Create(t.Context(), newReadyNode(nodeName, oldProviderID), metav1.CreateOptions{})
		require.NoError(t, err)

		deleteErr := errors.New("apiserver denied node deletion")

		fakeCS.PrependReactor("delete", "nodes", func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, deleteErr
		})

		err = ctrl.updateNode(convergeCtx, nodeName, 0)
		require.ErrorIs(t, err, deleteErr)
		require.Equal(t, 0, executor.applyCalls, "infrastructure apply must not run when Node deletion failed")
	})

	t.Run("aborts before deleting Node when state checker rejects", func(t *testing.T) {
		executor := newRecreateExecutor(t)
		ctrl, convergeCtx, kubeCl, _ := newCloudPermanentTestEnv(t, nodeName, executor)

		stateErr := errors.New("terraform state conversion rejected")

		convergeCtx.WithStateChecker(func([]byte) error { return stateErr })

		_, err := kubeCl.CoreV1().Nodes().Create(t.Context(), newReadyNode(nodeName, oldProviderID), metav1.CreateOptions{})
		require.NoError(t, err)

		err = ctrl.updateNode(convergeCtx, nodeName, 0)
		require.ErrorIs(t, err, stateErr)
		require.Equal(t, 0, executor.applyCalls, "infrastructure apply must not run when state checker rejects")

		_, getErr := kubeCl.CoreV1().Nodes().Get(t.Context(), nodeName, metav1.GetOptions{})
		require.NoError(t, getErr, "Node must remain in cluster when state checker rejects")
	})

	t.Run("does not accept terminating Ready Node after apply", func(t *testing.T) {
		setRetryInTestEnv(t)

		executor := newRecreateExecutor(t)
		ctrl, convergeCtx, kubeCl, fakeCS := newCloudPermanentTestEnv(t, nodeName, executor)

		_, err := kubeCl.CoreV1().Nodes().Create(t.Context(), newReadyNode(nodeName, oldProviderID), metav1.CreateOptions{})
		require.NoError(t, err)

		fakeCS.PrependReactor("delete", "nodes", func(action k8stesting.Action) (bool, runtime.Object, error) {
			if action.(k8stesting.DeleteAction).GetName() != nodeName {
				return false, nil, nil
			}

			obj, getErr := fakeCS.Tracker().Get(corev1.SchemeGroupVersion.WithResource("nodes"), "", nodeName)
			if getErr != nil {
				return true, nil, getErr
			}

			node := obj.(*corev1.Node).DeepCopy()
			now := metav1.Now()
			node.DeletionTimestamp = &now
			node.Finalizers = []string{"example.com/hold"}

			return true, nil, fakeCS.Tracker().Update(corev1.SchemeGroupVersion.WithResource("nodes"), node, "")
		})

		err = ctrl.updateNode(convergeCtx, nodeName, 0)
		require.ErrorContains(t, err, "is terminating")
		require.Equal(t, 1, executor.applyCalls)
	})

	t.Run("succeeds when Node was already deleted before retry", func(t *testing.T) {
		executor := newRecreateExecutor(t)
		ctrl, convergeCtx, kubeCl, _ := newCloudPermanentTestEnv(t, nodeName, executor)

		executor.onApply = func(ctx gocontext.Context) error {
			_, err := kubeCl.CoreV1().Nodes().Create(ctx, newReadyNode(nodeName, newProviderID), metav1.CreateOptions{})
			return err
		}

		require.NoError(t, ctrl.updateNode(convergeCtx, nodeName, 0))
		require.Equal(t, 1, executor.applyCalls)

		gotNode, err := kubeCl.CoreV1().Nodes().Get(t.Context(), nodeName, metav1.GetOptions{})
		require.NoError(t, err)
		require.Equal(t, newProviderID, gotNode.Spec.ProviderID)
	})
}
