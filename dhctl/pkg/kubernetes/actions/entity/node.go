// Copyright 2021 Flant JSC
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
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	dhlog "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/logger"
	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/retry"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"

	v1 "github.com/deckhouse/deckhouse/dhctl/pkg/apis/deckhouse/v1"
	"github.com/deckhouse/deckhouse/dhctl/pkg/global"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/actions/deckhouse"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/client"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/kubeerrors"
	"github.com/deckhouse/deckhouse/dhctl/pkg/operations/converge/infrastructure/hook"
)

var nodeGroupResource = schema.GroupVersionResource{Group: "deckhouse.io", Version: "v1", Resource: "nodegroups"}

type NodeIP struct {
	InternalIP string
	ExternalIP string
	NodeName   string
}

func (i *NodeIP) Name() string {
	if i.NodeName != "" {
		return i.NodeName
	}

	return i.InternalIP
}

func runWithDeckhouseLogPrinter(
	ctx context.Context,
	kubeProvider kubernetes.KubeClientProviderWithCtx,
	showDeckhouseLogs bool,
	fn func(ctx context.Context) error,
) error {
	if !showDeckhouseLogs {
		return fn(ctx)
	}

	logCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	done := make(chan struct{})

	go func() {
		defer close(done)

		for {
			select {
			case <-logCtx.Done():
				return
			default:
				kubeCl, err := kubeProvider.KubeClientCtx(logCtx)
				if err != nil {
					dhlog.FromContext(logCtx).DebugContext(
						logCtx,
						fmt.Sprintf("Could not get Kubernetes client for Deckhouse log printer: %v", err),
					)

					select {
					case <-logCtx.Done():
						return
					case <-time.After(time.Second):
					}

					continue
				}

				_, _ = deckhouse.NewLogPrinter(kubeCl).
					WithLeaderElectionAwarenessMode(
						types.NamespacedName{
							Namespace: "d8-system",
							Name:      "deckhouse-leader-election",
						},
					).
					Print(logCtx)

				select {
				case <-logCtx.Done():
					return
				case <-time.After(time.Second):
				}
			}
		}
	}()

	err := fn(ctx)

	cancel()
	<-done

	return err
}

func GetCloudConfig(ctx context.Context, kubeProvider kubernetes.KubeClientProviderWithCtx, nodeGroupName string, showDeckhouseLogs bool, apiserverHosts ...string) (string, error) {
	var cloudData string

	name := fmt.Sprintf("Waiting for %s cloud config️", nodeGroupName)

	err := dhlog.RunProcess(ctx, dhlog.FromContext(ctx), name, func(ctx context.Context) error {
		return runWithDeckhouseLogPrinter(ctx, kubeProvider, showDeckhouseLogs, func(ctx context.Context) error {
			if nodeGroupName == global.MasterNodeGroupName && len(apiserverHosts) > 0 {
				dhlog.FromContext(ctx).InfoContext(
					ctx,
					fmt.Sprintf(
						"Waiting for API server hosts %v to appear in the bootstrap Secret",
						apiserverHosts,
					),
				)
			}

			var err error

			cloudData, err = waitForCloudConfigSecret(ctx, kubeProvider, nodeGroupName, apiserverHosts, 225, time.Second)
			if err != nil {
				return err
			}

			dhlog.FromContext(ctx).InfoContext(ctx, "Cloud configuration found!")

			return nil
		})
	})

	return cloudData, err
}

func GetBootstrapScript(ctx context.Context, kubeProvider kubernetes.KubeClientProviderWithCtx, nodeGroupName string, showDeckhouseLogs bool, apiserverHosts ...string) ([]byte, error) {
	var script []byte

	name := fmt.Sprintf("Waiting for %s bootstrap script", nodeGroupName)

	err := dhlog.RunProcess(ctx, dhlog.FromContext(ctx), name, func(ctx context.Context) error {
		return runWithDeckhouseLogPrinter(ctx, kubeProvider, showDeckhouseLogs, func(ctx context.Context) error {
			if nodeGroupName == global.MasterNodeGroupName && len(apiserverHosts) > 0 {
				dhlog.FromContext(ctx).InfoContext(
					ctx,
					fmt.Sprintf(
						"Waiting for API server hosts %v to appear in the bootstrap Secret",
						apiserverHosts,
					),
				)
			}

			var err error

			script, err = waitForBootstrapScriptSecret(ctx, kubeProvider, nodeGroupName, apiserverHosts, 225, time.Second)
			if err != nil {
				return err
			}

			dhlog.FromContext(ctx).InfoContext(ctx, "Bootstrap script found!")

			return nil
		})
	})

	return script, err
}

// errCreateNodeGroupTransient marks a Create/Patch failure that may succeed on retry (e.g. a
// resource-version conflict or a transient API error), as opposed to a permanent
// authorization or admission-webhook rejection of the NodeGroup spec.
var errCreateNodeGroupTransient = fmt.Errorf("create NodeGroup: transient error, may succeed on retry")

func CreateNodeGroup(ctx context.Context, kubeCl *client.KubernetesClient, nodeGroupName string, data map[string]any) error {
	doc := unstructured.Unstructured{}
	doc.SetUnstructuredContent(data)

	loopParams := retry.NewEmptyParams(
		retry.WithName("Create NodeGroup %q", nodeGroupName),
		retry.WithAttempts(600),
		retry.WithWait(1*time.Second),
		retry.WithWhitelist(errCreateNodeGroupTransient),
	)

	return retry.NewLoopWithParams(loopParams).
		RunContext(ctx, func() error {
			res, err := kubeCl.Dynamic().
				Resource(nodeGroupResource).
				Create(ctx, &doc, metav1.CreateOptions{})
			if err == nil {
				dhlog.FromContext(ctx).InfoContext(ctx, fmt.Sprintf("NodeGroup %q created", res.GetName()))
				return nil
			}

			if errors.IsAlreadyExists(err) {
				dhlog.FromContext(ctx).InfoContext(ctx, strings.TrimRight(fmt.Sprintf("Object %v, updating ... ", err), "\n"))
				content, err := doc.MarshalJSON()
				if err != nil {
					return err
				}
				_, err = kubeCl.Dynamic().
					Resource(nodeGroupResource).
					Patch(ctx, doc.GetName(), types.MergePatchType, content, metav1.PatchOptions{})
				if err != nil {
					if kubeerrors.IsPermanentAuthError(ctx, err) {
						return err
					}
					return fmt.Errorf("%w: %w", errCreateNodeGroupTransient, err)
				}
				dhlog.FromContext(ctx).InfoContext(ctx, fmt.Sprintf("NodeGroup %s updated", doc.GetName()))
				return nil
			}

			if kubeerrors.IsPermanentAuthError(ctx, err) {
				return err
			}
			return fmt.Errorf("%w: %w", errCreateNodeGroupTransient, err)
		})
}

func GetNodeGroupDirect(ctx context.Context, kubeCl *client.KubernetesClient, nodeGroupName string) (*unstructured.Unstructured, error) {
	var err error
	ng, err := kubeCl.Dynamic().
		Resource(nodeGroupResource).
		Get(ctx, nodeGroupName, metav1.GetOptions{})

	return ng, err
}

func GetNodeGroup(ctx context.Context, kubeCl *client.KubernetesClient, nodeGroupName string) (*unstructured.Unstructured, error) {
	var ng *unstructured.Unstructured
	err := retry.NewSilentLoop(fmt.Sprintf("Get NodeGroup %q", nodeGroupName), 600, 1*time.Second).
		RunContext(ctx, func() error {
			var err error
			ng, err = GetNodeGroupDirect(ctx, kubeCl, nodeGroupName)

			return err
		})
	if err != nil {
		return nil, err
	}

	return ng, nil
}

func GetNodeGroups(ctx context.Context, kubeCl *client.KubernetesClient) ([]unstructured.Unstructured, error) {
	ngs, err := kubeCl.Dynamic().
		Resource(nodeGroupResource).
		List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}

	return ngs.Items, err
}

func UpdateNodeGroup(ctx context.Context, kubeCl *client.KubernetesClient, nodeGroupName string, ng *unstructured.Unstructured) error {
	err := retry.NewLoop(fmt.Sprintf("Update node template in NodeGroup %q", nodeGroupName), 600, 1*time.Second).
		BreakIf(errors.IsConflict).
		RunContext(ctx, func() error {
			_, err := kubeCl.Dynamic().
				Resource(nodeGroupResource).
				Update(ctx, ng, metav1.UpdateOptions{})

			return err
		})

	if errors.IsConflict(err) {
		return global.ErrNodeGroupChanged
	}

	return err
}

func WaitForSingleNodeBecomeReady(ctx context.Context, kubeCl *client.KubernetesClient, nodeName string) error {
	// Poll every 1s: kubelet flips Node.Status.Ready in one tick once CNI signals
	// itself initialised, so coarse 20s polling adds a full polling-cycle of dead
	// time after the transition. Total budget unchanged (2000 × 1s = ~33 min).
	return retry.NewLoop(fmt.Sprintf("Waiting for Node %s to become Ready", nodeName), 2000, 1*time.Second).
		RunContext(ctx, func() error {
			node, err := kubeCl.CoreV1().Nodes().Get(ctx, nodeName, metav1.GetOptions{})
			if err != nil {
				return err
			}

			if node.DeletionTimestamp != nil {
				return fmt.Errorf("node %q is terminating", nodeName)
			}

			for _, cond := range node.Status.Conditions {
				if cond.Type != corev1.NodeReady {
					continue
				}
				if cond.Message != "" {
					dhlog.FromContext(ctx).InfoContext(ctx, fmt.Sprintf("Node %q Ready: %s (%s)", nodeName, cond.Status, cond.Message))
				} else {
					dhlog.FromContext(ctx).InfoContext(ctx, fmt.Sprintf("Node %q Ready: %s", nodeName, cond.Status))
				}
				if cond.Status == corev1.ConditionTrue {
					return nil
				}
			}

			return fmt.Errorf("node %q is not Ready yet", nodeName)
		})
}

func WaitForNodesBecomeReady(ctx context.Context, kubeCl *client.KubernetesClient, nodeGroupsMap map[string]int) error {
	ngsName := slices.Collect(maps.Keys(nodeGroupsMap))
	return retry.NewLoop(fmt.Sprintf("Waiting for NodeGroups %v to become Ready", ngsName), 2000, 1*time.Second).
		RunContext(ctx, func() error {
			desiredReadyNodes := 0
			for _, countNodes := range nodeGroupsMap {
				desiredReadyNodes += countNodes
			}
			labelSel := fmt.Sprintf("node.deckhouse.io/group in (%s)", strings.Join(ngsName, ", "))

			nodes, err := kubeCl.CoreV1().Nodes().List(ctx, metav1.ListOptions{LabelSelector: labelSel})
			if err != nil {
				return err
			}

			readyNodes := make(map[string]struct{})

			for _, node := range nodes.Items {
				for _, c := range node.Status.Conditions {
					if c.Type == corev1.NodeReady {
						if c.Status == corev1.ConditionTrue {
							readyNodes[node.Name] = struct{}{}
						}
					}
				}
			}

			var message strings.Builder
			fmt.Fprintf(&message, "Nodes Ready %d of %d\n", len(readyNodes), desiredReadyNodes)
			for _, node := range nodes.Items {
				condition := "NotReady"
				if _, ok := readyNodes[node.Name]; ok {
					condition = "Ready"
				} else if reason := nodeNotReadyReason(node); reason != "" {
					// kubelet writes why it is holding the node back — most often
					// "container runtime network not ready" — and repeating a bare
					// "NotReady" for half an hour throws it away.
					condition += ": " + reason
				}
				fmt.Fprintf(&message, "* %s | %s\n", node.Name, condition)
			}

			if len(readyNodes) >= desiredReadyNodes {
				dhlog.FromContext(ctx).InfoContext(ctx, message.String())
				return nil
			}

			// Nodes that never appear at all leave nothing above to explain them: the list
			// simply has fewer entries than expected. The NodeGroup knows why it could not
			// create the machine, and the Instance knows why the machine it did create is
			// not finishing.
			for _, section := range []string{
				describeTroubles("NodeGroups report:", nodeGroupTroubles(ctx, kubeCl, ngsName)),
				describeTroubles("Instances report:", instanceTroubles(ctx, kubeCl, ngsName)),
			} {
				if section != "" {
					message.WriteString(section)
					message.WriteString("\n")
				}
			}

			return fmt.Errorf("%s", strings.TrimSuffix(message.String(), "\n"))
		})
}

func WaitForNodesListBecomeReady(ctx context.Context, kubeCl *client.KubernetesClient, nodes []string, checker hook.NodeChecker) error {
	return retry.NewLoop("Waiting for nodes to become Ready", 2000, 1*time.Second).
		RunContext(ctx, func() error {
			desiredReadyNodes := len(nodes)
			var nodesList corev1.NodeList

			for _, nodeName := range nodes {
				node, err := kubeCl.CoreV1().Nodes().Get(ctx, nodeName, metav1.GetOptions{})
				if err != nil {
					return err
				}
				nodesList.Items = append(nodesList.Items, *node)
			}

			readyNodes := make(map[string]struct{})

			for _, node := range nodesList.Items {
				for _, c := range node.Status.Conditions {
					if c.Type == corev1.NodeReady {
						if c.Status == corev1.ConditionTrue {
							ready := true
							if checker != nil {
								var err error
								ready, err = checker.IsReady(ctx, node.Name)
								if err != nil {
									dhlog.FromContext(ctx).InfoContext(ctx, fmt.Sprintf("While performing check '%s', node %s returned an error: %v", checker.Name(), node.Name, err))
								} else if !ready {
									dhlog.FromContext(ctx).InfoContext(ctx, fmt.Sprintf("Node %s is ready but %s is not ready", node.Name, checker.Name()))
								}
							}

							if ready {
								readyNodes[node.Name] = struct{}{}
							}
						}
					}
				}
			}

			var message strings.Builder
			fmt.Fprintf(&message, "Nodes Ready %d of %v\n", len(readyNodes), desiredReadyNodes)
			for _, node := range nodesList.Items {
				condition := "NotReady"
				if _, ok := readyNodes[node.Name]; ok {
					condition = "Ready"
				} else if reason := nodeNotReadyReason(node); reason != "" {
					condition += ": " + reason
				}
				fmt.Fprintf(&message, "* %s | %s\n", node.Name, condition)
			}

			if len(readyNodes) >= desiredReadyNodes {
				dhlog.FromContext(ctx).InfoContext(ctx, message.String())
				return nil
			}

			return fmt.Errorf("%s", strings.TrimSuffix(message.String(), "\n"))
		})
}

func GetNodeGroupTemplates(ctx context.Context, kubeCl *client.KubernetesClient) (map[string]map[string]any, error) {
	nodeTemplates := make(map[string]map[string]any)

	err := retry.NewLoop("Get NodeGroups node template settings", 50, 1*time.Second).
		RunContext(ctx, func() error {
			nodeGroups, err := kubeCl.Dynamic().Resource(nodeGroupResource).List(ctx, metav1.ListOptions{})
			if err != nil {
				return err
			}

			for _, group := range nodeGroups.Items {
				var nodeTemplate map[string]any
				if spec, ok := group.Object["spec"].(map[string]any); ok {
					nodeTemplate, _ = spec["nodeTemplate"].(map[string]any)
					// if we do not set node template in cluster provider configuration
					// we get nil node template from config,
					// but k8s always returns empty map (not nil)
					// and we have D8TerraformStateExporterNodeTemplateChanged alert
					// therefore, we convert empty map to nil
					if len(nodeTemplate) == 0 {
						nodeTemplate = nil
					}
				}

				nodeTemplates[group.GetName()] = nodeTemplate
			}
			return nil
		})

	return nodeTemplates, err
}

// DeleteNode removes the Node object of an already destroyed machine.
//
// The client is resolved per attempt rather than captured: deleting a master node switches the
// converge over to a surviving one, which stops the kube client that was tunneled through the
// node being removed. A captured client answers every later attempt with "use stopped kube
// client", so the loop would burn all 450 of them; asking the provider each time hands back the
// client for the master we are connected to now.
func DeleteNode(ctx context.Context, kubeProvider kubernetes.KubeClientProviderWithCtx, nodeName string) error {
	return retry.NewLoop(fmt.Sprintf("Delete Node %s", nodeName), 450, 1*time.Second).
		RunContext(ctx, func() error {
			kubeCl, err := kubeProvider.KubeClientCtx(ctx)
			if err != nil {
				return err
			}

			err = kubeCl.CoreV1().Nodes().Delete(ctx, nodeName, metav1.DeleteOptions{})
			if errors.IsNotFound(err) {
				// Node has already been deleted
				return nil
			}
			return err
		})
}

// DeleteNodeGroup removes a NodeGroup, resolving the client per attempt for the same reason as
// DeleteNode.
func DeleteNodeGroup(ctx context.Context, kubeProvider kubernetes.KubeClientProviderWithCtx, nodeGroupName string) error {
	return retry.NewLoop(fmt.Sprintf("Delete NodeGroup %s", nodeGroupName), 450, 1*time.Second).
		RunContext(ctx, func() error {
			kubeCl, err := kubeProvider.KubeClientCtx(ctx)
			if err != nil {
				return err
			}

			err = kubeCl.Dynamic().Resource(nodeGroupResource).Delete(ctx, nodeGroupName, metav1.DeleteOptions{})
			if errors.IsNotFound(err) {
				// NodeGroup has already been deleted
				return nil
			}
			return err
		})
}

func requestNodeExists(ctx context.Context, kubeCl *client.KubernetesClient, nodeName string) (bool, error) {
	_, err := kubeCl.
		CoreV1().
		Nodes().
		Get(ctx, nodeName, metav1.GetOptions{})

	if err == nil {
		return true, nil
	}

	if errors.IsNotFound(err) {
		return false, nil
	}

	return true, err
}

func IsNodeExistsInCluster(ctx context.Context, kubeCl *client.KubernetesClient, nodeName string) (bool, error) {
	exists := false
	err := retry.NewLoop(fmt.Sprintf("Checking node exists %s", nodeName), 10, 1*time.Second).
		RunContext(ctx, func() error {
			var err error
			exists, err = requestNodeExists(ctx, kubeCl, nodeName)
			return err
		})

	return exists, err
}

var getMasterNodesIPsDefaultOpts = retry.AttemptsWithWaitOpts(25, 1*time.Second)

func GetMasterNodesIPs(ctx context.Context, kubeProvider kubernetes.KubeClientProviderWithCtx, loopParams retry.Params) ([]NodeIP, error) {
	selector, err := kubernetes.GetMasterNodeGroupLabelSelector()
	if err != nil {
		return nil, err
	}

	listOpts := metav1.ListOptions{LabelSelector: selector}

	var nodes *corev1.NodeList

	loopParams = retry.SafeCloneOrNewParams(loopParams, getMasterNodesIPsDefaultOpts...).
		Clone(retry.WithName("Get control plane nodes IPs from Kubernetes cluster"))

	err = retry.NewLoopWithParams(loopParams).RunContext(ctx, func() error {
		var err error
		kubeCl, err := kubeProvider.KubeClientCtx(ctx)
		if err != nil {
			return err
		}

		nodes, err = kubeCl.CoreV1().Nodes().List(ctx, listOpts)
		if err != nil {
			dhlog.FromContext(ctx).DebugContext(ctx, strings.TrimRight(fmt.Sprintf("Cannot get nodes. Got error: %v", err), "\n"))
			return err
		}
		return nil
	})

	if err != nil {
		dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf("Cannot get nodes after %d attempts", loopParams.Attempts()))
		return nil, err
	}

	var nodeIPs []NodeIP

	for _, node := range nodes.Items {
		ip := NodeIP{
			NodeName: node.GetName(),
		}

		for _, addr := range node.Status.Addresses {
			if addr.Type == "InternalIP" {
				ip.InternalIP = addr.Address
			}
			if addr.Type == "ExternalIP" {
				ip.ExternalIP = addr.Address
			}
		}
		nodeIPs = append(nodeIPs, ip)
	}

	return nodeIPs, nil
}

func UnstructuredToNodeGroup(o *unstructured.Unstructured) (*v1.NodeGroup, error) {
	content, err := o.MarshalJSON()
	if err != nil {
		return nil, fmt.Errorf("Cannot marshal nodegroup %s: %v", o.GetName(), err)
	}

	var ng v1.NodeGroup

	err = json.Unmarshal(content, &ng)
	if err != nil {
		return nil, fmt.Errorf("Cannot unmarshal nodegroup %s: %v", o.GetName(), err)
	}

	return &ng, nil
}
