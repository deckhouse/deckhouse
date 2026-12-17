// Copyright 2025 Flant JSC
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

package entity

import (
	"encoding/json"
	"maps"
	"testing"
	"time"

	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/retry"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	k8errors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"

	sdk "github.com/deckhouse/module-sdk/pkg/utils"

	v1 "github.com/deckhouse/deckhouse/dhctl/pkg/apis/deckhouse/v1"
	"github.com/deckhouse/deckhouse/dhctl/pkg/global"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/client"
)

func TestWaitNodeUserPresentOnNode(t *testing.T) {
	convergerNodeUserProvider := testConvergerNodeUserProvider(t)
	nodeUserOnAllNodesProvider := testNodeUserOnNodeGroups(t, nil)
	nodeUserOnNodeGroupsListProvider := testNodeUserOnNodeGroups(t, []string{
		"master",
		"worker",
	})

	tests := []testNodeUserWaiterParams{
		// tests converger user
		{
			name:     "without nodes",
			nodes:    make([]testNode, 0),
			nodeUser: convergerNodeUserProvider(),
			hasErr:   true,
		},
		{
			name: "one control plane node without user",
			nodes: []testNode{
				testCreateTestControlPlaneNode("master-0", nil),
			},
			nodeUser: convergerNodeUserProvider(),
			hasErr:   true,
		},
		{
			name: "many control plane nodes without user",
			nodes: []testNode{
				testCreateTestControlPlaneNode("master-0", nil),
				testCreateTestControlPlaneNode("master-1", map[string]string{}),
				testCreateTestControlPlaneNode("master-2", map[string]string{
					"foo": "bar",
				}),
			},
			nodeUser: convergerNodeUserProvider(),
			hasErr:   true,
		},
		{
			name: "one of control plane node with user another not",
			nodes: []testNode{
				testCreateTestControlPlaneNode("master-0", testCreateAnnotationsWithConvergerUser()),
				testCreateTestControlPlaneNode("master-1", map[string]string{}),
				testCreateTestControlPlaneNode("master-2", map[string]string{
					"foo": "bar",
				}),
			},
			nodeUser: convergerNodeUserProvider(),
			hasErr:   true,
		},
		{
			name: "two of control plane node with user one not",
			nodes: []testNode{
				testCreateTestControlPlaneNode("master-0", testCreateAnnotationsWithConvergerUser()),
				testCreateTestControlPlaneNode("master-1", map[string]string{
					"foo": "bar",
				}),
				testCreateTestControlPlaneNode("master-2", testCreateAnnotationsWithConvergerUser()),
			},
			nodeUser: convergerNodeUserProvider(),
			hasErr:   true,
		},
		{
			name: "two of control plane node with user one not and with user on workers",
			nodes: []testNode{
				testCreateTestControlPlaneNode("master-0", testCreateAnnotationsWithConvergerUser()),
				testCreateTestControlPlaneNode("master-1", map[string]string{
					"foo": "bar",
				}),
				testCreateTestControlPlaneNode("master-2", testCreateAnnotationsWithConvergerUser()),
				testCreateTestWorkerNode("worker-0", testCreateAnnotationsWithConvergerUser()),
				testCreateTestWorkerNode("worker-1", testCreateAnnotationsWithConvergerUser()),
			},
			nodeUser: convergerNodeUserProvider(),
			hasErr:   true,
		},
		{
			name: "all of control plane node with user",
			nodes: []testNode{
				testCreateTestControlPlaneNode("master-0", testCreateAnnotationsWithConvergerUser()),
				testCreateTestControlPlaneNode("master-1", testCreateAnnotationsWithConvergerUser()),
				testCreateTestControlPlaneNode("master-2", testCreateAnnotationsWithConvergerUser()),
			},
			nodeUser: convergerNodeUserProvider(),
			hasErr:   false,
		},
		{
			name: "all of control plane node with user but not on workers",
			nodes: []testNode{
				testCreateTestControlPlaneNode("master-0", testCreateAnnotationsWithConvergerUser()),
				testCreateTestControlPlaneNode("master-1", testCreateAnnotationsWithConvergerUser()),
				testCreateTestControlPlaneNode("master-2", testCreateAnnotationsWithConvergerUser()),
				testCreateTestWorkerNode("worker-0", nil),
				testCreateTestWorkerNode("worker-1", make(map[string]string)),
				testCreateTestWorkerNode("worker-2", map[string]string{
					"foo": "bar",
				}),
			},
			nodeUser: convergerNodeUserProvider(),
			hasErr:   false,
		},
		{
			name: "one of control plane node with user",
			nodes: []testNode{
				testCreateTestControlPlaneNode("master-0", testCreateAnnotationsWithConvergerUser()),
			},
			nodeUser: convergerNodeUserProvider(),
			hasErr:   false,
		},

		{
			name: "one of control plane node with user and worker",
			nodes: []testNode{
				testCreateTestControlPlaneNode("master-0", testCreateAnnotationsWithConvergerUser()),
				testCreateTestWorkerNode("worker-0", testCreateAnnotationsWithConvergerUser()),
			},
			nodeUser: convergerNodeUserProvider(),
			hasErr:   false,
		},
		{
			name: "one of control plane node with user but not on workers",
			nodes: []testNode{
				testCreateTestControlPlaneNode("master-0", testCreateAnnotationsWithConvergerUser()),
				testCreateTestWorkerNode("worker-0", nil),
				testCreateTestWorkerNode("worker-1", make(map[string]string)),
				testCreateTestWorkerNode("worker-2", map[string]string{
					"foo": "bar",
				}),
			},
			nodeUser: convergerNodeUserProvider(),
			hasErr:   false,
		},
		// another users tests
		{
			name:     "all nodes: without nodes",
			nodes:    make([]testNode, 0),
			nodeUser: nodeUserOnAllNodesProvider(),
			hasErr:   true,
		},
		{
			name: "all nodes: no one node with user",
			nodes: []testNode{
				testCreateTestControlPlaneNodeWithAdditionalLabels("master-0", nil),
				testCreateTestWorkerNodeWithAdditionalLabels("worker-0", map[string]string{
					"foo": "bar",
				}),
			},
			nodeUser: nodeUserOnAllNodesProvider(),
			hasErr:   true,
		},
		{
			name: "all nodes: one node with user",
			nodes: []testNode{
				testCreateTestControlPlaneNodeWithAdditionalLabels("master-0", map[string]string{}),
				testCreateTestWorkerNodeWithAdditionalLabels("worker-0", testCreateLabelsWithAdditionalUser()),
			},
			nodeUser: nodeUserOnAllNodesProvider(),
			hasErr:   true,
		},
		{
			name: "all nodes: one another node with user",
			nodes: []testNode{
				testCreateTestControlPlaneNodeWithAdditionalLabels("master-0", testCreateLabelsWithAdditionalUser()),
				testCreateTestWorkerNodeWithAdditionalLabels("worker-0", map[string]string{
					"foo": "bar",
				}),
			},
			nodeUser: nodeUserOnAllNodesProvider(),
			hasErr:   true,
		},
		{
			name: "all nodes: all nodes with user",
			nodes: []testNode{
				testCreateTestControlPlaneNodeWithAdditionalLabels("master-0", testCreateLabelsWithAdditionalUser()),
				testCreateTestWorkerNodeWithAdditionalLabels("worker-0", testCreateLabelsWithAdditionalUser()),
			},
			nodeUser: nodeUserOnAllNodesProvider(),
			hasErr:   false,
		},
		{
			name:     "node groups list: no nodes",
			nodes:    make([]testNode, 0),
			nodeUser: nodeUserOnNodeGroupsListProvider(),
			hasErr:   true,
		},
		{
			name: "node groups list: no one node with user",
			nodes: []testNode{
				testCreateTestControlPlaneNodeWithAdditionalLabels("master-0", nil),
				testCreateTestWorkerNodeWithAdditionalLabels("worker-0", map[string]string{
					"foo": "bar",
				}),
			},
			nodeUser: nodeUserOnNodeGroupsListProvider(),
			hasErr:   true,
		},
		{
			name: "node groups list: one node with user",
			nodes: []testNode{
				testCreateTestControlPlaneNodeWithAdditionalLabels("master-0", map[string]string{}),
				testCreateTestWorkerNodeWithAdditionalLabels("worker-0", testCreateLabelsWithAdditionalUser()),
			},
			nodeUser: nodeUserOnNodeGroupsListProvider(),
			hasErr:   true,
		},
		{
			name: "node groups list: one another node with user",
			nodes: []testNode{
				testCreateTestControlPlaneNodeWithAdditionalLabels("master-0", testCreateLabelsWithAdditionalUser()),
				testCreateTestWorkerNodeWithAdditionalLabels("worker-0", map[string]string{
					"foo": "bar",
				}),
			},
			nodeUser: nodeUserOnNodeGroupsListProvider(),
			hasErr:   true,
		},
		{
			name: "node groups list: all nodes with user",
			nodes: []testNode{
				testCreateTestControlPlaneNodeWithAdditionalLabels("master-0", testCreateLabelsWithAdditionalUser()),
				testCreateTestWorkerNodeWithAdditionalLabels("worker-0", testCreateLabelsWithAdditionalUser()),
			},
			nodeUser: nodeUserOnNodeGroupsListProvider(),
			hasErr:   false,
		},
	}

	for _, tstParams := range tests {
		t.Run(tstParams.name, func(t *testing.T) {
			tst := testCreateWaiterTest(t, tstParams)

			err := tst.waiter.WaitPresentOnNodes(t.Context(), tst.params.nodeUser.nodeUser)

			if tstParams.hasErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestWaitNodeUserPresentOnNodeWithParams(t *testing.T) {
	getWaiter := func() *NodeUserPresentsWaiter {
		return NewNodeUserExistsWaiter(testNodeUserExistsOnLabel, kubernetes.NewSimpleKubeClientGetter(nil))
	}

	assertParams := func(t *testing.T, w *NodeUserPresentsWaiter, attempts int, wait time.Duration) {
		require.NotNil(t, w)
		require.NotNil(t, w.params)

		params := w.loopParams("user")
		require.NotNil(t, params)

		require.Equal(t, params.Name(), "Waiting for NodeUser 'user' present on hosts")
		require.Equal(t, params.Attempts(), attempts)
		require.Equal(t, params.Wait(), wait)
	}

	assertDefaultParams := func(t *testing.T, w *NodeUserPresentsWaiter) {
		assertParams(t, w, 250, 1*time.Second)
	}

	t.Run("nil params", func(t *testing.T) {
		assertDefaultParams(t, getWaiter().WithParams(nil))

		nilInterface := func() retry.Params {
			return nil
		}

		var params retry.Params
		params = nilInterface()

		assertDefaultParams(t, getWaiter().WithParams(params))
	})

	t.Run("empty params", func(t *testing.T) {
		waiter := getWaiter().WithParams(retry.NewEmptyParams())

		assertParams(t, waiter, 1, 1*time.Second)
	})

	t.Run("rewrite attempts and wait and not set name", func(t *testing.T) {
		const (
			expectedAttempts = 3
			expectedWait     = 15 * time.Second
		)

		waiter := getWaiter().WithParams(retry.NewEmptyParams(
			retry.WithAttempts(expectedAttempts),
			retry.WithName("My name"),
			retry.WithWait(expectedWait),
		))

		assertParams(t, waiter, expectedAttempts, expectedWait)
	})
}

type testNode struct {
	name        string
	annotations map[string]string
	labels      map[string]string
}

type testNodeUserWithChecker struct {
	checker  NodeUserPresentsChecker
	nodeUser *v1.NodeUserCredentials
}

type testNodeUserWaiterParams struct {
	name string

	nodes    []testNode
	nodeUser testNodeUserWithChecker

	hasErr bool
}

type testNodeUserWaiterTest struct {
	params testNodeUserWaiterParams

	waiter *NodeUserPresentsWaiter
}

func testCreateWaiterTest(t *testing.T, test testNodeUserWaiterParams) testNodeUserWaiterTest {
	require.NotEmpty(t, test.name)
	require.NotNil(t, test.nodeUser.nodeUser)
	require.NotNil(t, test.nodeUser.checker)

	kubeCl := client.NewFakeKubernetesClient()
	ctx := t.Context()

	for _, node := range test.nodes {
		obj := corev1.Node{
			ObjectMeta: metav1.ObjectMeta{
				Name:        node.name,
				Labels:      node.labels,
				Annotations: node.annotations,
			},
		}

		_, err := kubeCl.CoreV1().Nodes().Create(ctx, &obj, metav1.CreateOptions{})
		require.NoError(t, err, test.name, node.name)
	}

	nodes, err := kubeCl.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	require.NoError(t, err)
	require.Len(t, nodes.Items, len(test.nodes))

	kubeProvider := kubernetes.NewSimpleKubeClientGetter(kubeCl)

	waiter := NewNodeUserExistsWaiter(test.nodeUser.checker, kubeProvider).
		WithParams(retry.NewEmptyParams(
			retry.WithAttempts(1),
			retry.WithWait(1*time.Second),
		))

	return testNodeUserWaiterTest{
		params: test,
		waiter: waiter,
	}
}

func testConvergerNodeUserProvider(t *testing.T) func() testNodeUserWithChecker {
	_, convergerCreds, err := v1.GenerateNodeUser(v1.ConvergerNodeUser())
	require.NoError(t, err)
	require.NotNil(t, convergerCreds)

	return func() testNodeUserWithChecker {
		return testNodeUserWithChecker{
			nodeUser: convergerCreds,
			checker:  v1.ConvergerNodeUserExistsChecker,
		}
	}
}

func testCreateTestControlPlaneNode(name string, annotations map[string]string) testNode {
	return testNode{
		name:        name,
		annotations: annotations,
		labels: map[string]string{
			global.NodeGroupLabel: global.MasterNodeGroupName,
		},
	}
}

func testCreateAnnotationsWithConvergerUser() map[string]string {
	return map[string]string{
		"another":                          "true",
		global.ConvergerNodeUserAnnotation: "true",
		"foo":                              "bar",
	}
}

func testCreateTestWorkerNode(name string, annotations map[string]string) testNode {
	return testNode{
		name:        name,
		annotations: annotations,
		labels: map[string]string{
			global.NodeGroupLabel: "worker",
		},
	}
}

func testNodeUserExistsOnLabel(node corev1.Node) bool {
	labels := node.GetLabels()
	if len(labels) == 0 {
		return false
	}

	val, ok := labels["user-exists"]
	if !ok || val != "true" {
		return false
	}

	_, ok = labels["some-label"]
	return ok
}

func testNodeUserOnNodeGroups(t *testing.T, nodeGroups []string) func() testNodeUserWithChecker {
	_, convergerCreds, err := v1.GenerateNodeUser(v1.NodeUserParams{
		Name:       "some-user",
		UUID:       11111,
		NodeGroups: nodeGroups,
	})
	require.NoError(t, err)
	require.NotNil(t, convergerCreds)

	return func() testNodeUserWithChecker {
		return testNodeUserWithChecker{
			nodeUser: convergerCreds,
			checker:  testNodeUserExistsOnLabel,
		}
	}
}

func testCreateTestControlPlaneNodeWithAdditionalLabels(name string, labels map[string]string) testNode {
	n := testCreateTestControlPlaneNode(name, map[string]string{
		"some-annotation": "test",
	})

	maps.Copy(n.labels, labels)

	return n
}

func testCreateTestWorkerNodeWithAdditionalLabels(name string, labels map[string]string) testNode {
	n := testCreateTestWorkerNode(name, map[string]string{
		"some-annotation-worker": "test",
	})

	maps.Copy(n.labels, labels)

	return n
}

func testCreateLabelsWithAdditionalUser() map[string]string {
	return map[string]string{
		"user-exists": "true",
		"some-label":  "label",
		"another":     "true",
	}
}

func TestCreateOrUpdateNodeUser(t *testing.T) {
	t.Run("patches existing NodeUser without requiring resourceVersion and preserves metadata", func(t *testing.T) {
		kubeCl := client.NewFakeKubernetesClientWithListGVR(map[schema.GroupVersionResource]string{
			v1.NodeUserGVR: v1.NodeUserList,
		})

		existingUser, _, err := v1.GenerateNodeUser(v1.ConvergerNodeUser())
		require.NoError(t, err)

		existingUser.ResourceVersion = "42"
		existingUser.Labels = map[string]string{"existing-label": "keep"}
		existingUser.Annotations = map[string]string{"existing-annotation": "keep"}

		existingUnstructured, err := sdk.ToUnstructured(existingUser)
		require.NoError(t, err)

		_, err = kubeCl.Dynamic().Resource(v1.NodeUserGVR).Create(t.Context(), existingUnstructured, metav1.CreateOptions{})
		require.NoError(t, err)

		fakeDynamic := kubeCl.Dynamic().(*dynamicfake.FakeDynamicClient)

		fakeDynamic.PrependReactor("update", "nodeusers", func(action k8stesting.Action) (bool, runtime.Object, error) {
			obj := action.(k8stesting.UpdateAction).GetObject().(*unstructured.Unstructured)

			if obj.GetResourceVersion() == "" {
				return true, nil, k8errors.NewInvalid(
					schema.GroupKind{Group: v1.NodeUserGVR.Group, Kind: "NodeUser"},
					obj.GetName(),
					nil,
				)
			}

			return false, nil, nil
		})

		var patchType types.PatchType

		fakeDynamic.PrependReactor("patch", "nodeusers", func(action k8stesting.Action) (bool, runtime.Object, error) {
			patchType = action.(k8stesting.PatchAction).GetPatchType()

			return false, nil, nil
		})

		updatedUser, _, err := v1.GenerateNodeUser(v1.ConvergerNodeUser())
		require.NoError(t, err)

		loopParams := retry.NewEmptyParams(
			retry.WithAttempts(1),
			retry.WithWait(1*time.Millisecond),
		)

		err = CreateOrUpdateNodeUser(t.Context(), kubernetes.NewSimpleKubeClientGetter(kubeCl), updatedUser, loopParams)
		require.NoError(t, err)
		require.Equal(t, types.MergePatchType, patchType)
		require.Empty(t, updatedUser.ResourceVersion, "caller's NodeUser must not be mutated")

		stored, err := kubeCl.Dynamic().Resource(v1.NodeUserGVR).Get(t.Context(), updatedUser.GetName(), metav1.GetOptions{})
		require.NoError(t, err)
		require.Equal(t, "42", stored.GetResourceVersion())
		require.Equal(t, map[string]string{"existing-label": "keep"}, stored.GetLabels())
		require.Equal(t, map[string]string{"existing-annotation": "keep"}, stored.GetAnnotations())

		gotSpec, found, err := unstructured.NestedMap(stored.Object, "spec")
		require.NoError(t, err)
		require.True(t, found)
		require.Equal(t, updatedUser.Spec.PasswordHash, gotSpec["passwordHash"])
		require.Equal(t, []any{updatedUser.Spec.SSHPublicKeys[0]}, gotSpec["sshPublicKeys"])
	})

	t.Run("removes legacy sshPublicKey when rotating an existing NodeUser", func(t *testing.T) {
		kubeCl := client.NewFakeKubernetesClientWithListGVR(map[schema.GroupVersionResource]string{
			v1.NodeUserGVR: v1.NodeUserList,
		})

		existingUser, _, err := v1.GenerateNodeUser(v1.ConvergerNodeUser())
		require.NoError(t, err)

		existingUnstructured, err := sdk.ToUnstructured(existingUser)
		require.NoError(t, err)

		existingSpec, found, err := unstructured.NestedMap(existingUnstructured.Object, "spec")
		require.NoError(t, err)
		require.True(t, found)
		delete(existingSpec, "sshPublicKeys")
		existingSpec["sshPublicKey"] = "legacy-key"
		require.NoError(t, unstructured.SetNestedMap(existingUnstructured.Object, existingSpec, "spec"))

		_, err = kubeCl.Dynamic().Resource(v1.NodeUserGVR).Create(t.Context(), existingUnstructured, metav1.CreateOptions{})
		require.NoError(t, err)

		fakeDynamic := kubeCl.Dynamic().(*dynamicfake.FakeDynamicClient)

		var patchPayload struct {
			Spec map[string]any `json:"spec"`
		}

		fakeDynamic.PrependReactor("patch", "nodeusers", func(action k8stesting.Action) (bool, runtime.Object, error) {
			patch := action.(k8stesting.PatchAction).GetPatch()
			require.NoError(t, json.Unmarshal(patch, &patchPayload))

			return false, nil, nil
		})

		updatedUser, updatedCredentials, err := v1.GenerateNodeUser(v1.ConvergerNodeUser())
		require.NoError(t, err)

		loopParams := retry.NewEmptyParams(
			retry.WithAttempts(1),
			retry.WithWait(1*time.Millisecond),
		)

		err = CreateOrUpdateNodeUser(t.Context(), kubernetes.NewSimpleKubeClientGetter(kubeCl), updatedUser, loopParams)
		require.NoError(t, err)
		require.Contains(t, patchPayload.Spec, "sshPublicKey")
		require.Nil(t, patchPayload.Spec["sshPublicKey"])

		stored, err := kubeCl.Dynamic().Resource(v1.NodeUserGVR).Get(t.Context(), updatedUser.GetName(), metav1.GetOptions{})
		require.NoError(t, err)
		_, found, err = unstructured.NestedString(stored.Object, "spec", "sshPublicKey")
		require.NoError(t, err)
		require.False(t, found)

		storedKeys, found, err := unstructured.NestedStringSlice(stored.Object, "spec", "sshPublicKeys")
		require.NoError(t, err)
		require.True(t, found)
		require.Equal(t, []string{updatedCredentials.PublicKey}, storedKeys)
	})
}
