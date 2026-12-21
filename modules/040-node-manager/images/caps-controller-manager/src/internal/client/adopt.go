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

package client

import (
	"bufio"
	"context"
	"fmt"
	"strings"

	"github.com/pkg/errors"
	corev1 "k8s.io/api/core/v1"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	deckhousev1 "caps-controller-manager/api/deckhouse.io/v1alpha2"
	infrav1 "caps-controller-manager/api/infrastructure/v1alpha1"
	"caps-controller-manager/internal/providerid"
	"caps-controller-manager/internal/ssh"
	"caps-controller-manager/internal/ssh/clissh"
	"caps-controller-manager/internal/ssh/gossh"
)

func (c *Client) AdoptStaticInstance(ctx context.Context,
	staticInstance *deckhousev1.StaticInstance,
	staticMachine *infrav1.StaticMachine,
	machine *clusterv1.Machine,
) (ctrl.Result, error) {
	logger := ctrl.LoggerFrom(ctx)
	logger.Info("adopting node for StaticInstance", "annotation", deckhousev1.SkipBootstrapPhaseAnnotation)

	credentials := &deckhousev1.SSHCredentials{}
	if err := c.client.Get(ctx, client.ObjectKey{Name: staticInstance.Spec.CredentialsRef.Name}, credentials); err != nil {
		return ctrl.Result{}, fmt.Errorf("failed to load SSHCredentials: %w", err)
	}

	sshLegacyMode := true //nolint:staticcheck
	if len(credentials.Spec.PrivateSSHKey) == 0 {
		sshLegacyMode = false
	}

	if staticMachine.Spec.ProviderID == "" {
		providerID := providerid.GenerateProviderID(staticInstance.Name)
		staticMachine.Spec.ProviderID = providerID
	}

	staticInstance.Status.MachineRef = &corev1.ObjectReference{
		APIVersion: staticMachine.APIVersion,
		Kind:       staticMachine.Kind,
		Namespace:  staticMachine.Namespace,
		Name:       staticMachine.Name,
		UID:        staticMachine.UID,
	}

	type taskDataStr struct {
		address       string
		credentials   deckhousev1.SSHCredentialsSpec
		sshLegacyMode bool

		providerID  string
		machineName string
	}

	taskFunc := func(tCtx context.Context, tAny any) error {
		tLogger := ctrl.LoggerFrom(tCtx)
		t, ok := tAny.(taskDataStr)
		if !ok {
			return errors.New("invalid task data")
		}

		var sshCl ssh.SSH
		var err error
		if t.sshLegacyMode {
			tLogger.Info("using clissh")
			sshCl = clissh.CreateSSHClient(t.address, t.credentials)
		} else {
			tLogger.Info("using gossh")
			sshCl, err = gossh.CreateSSHClient(t.address, t.credentials)
		}

		if err != nil {
			tLogger.Error(err, "failed to create ssh client")
			return fmt.Errorf("failed to create ssh client: %w", err)
		}

		data, err := sshCl.ExecSSHCommandToString(tCtx,
			fmt.Sprintf("mkdir -p /var/lib/bashible && echo '%s' > /var/lib/bashible/node-spec-provider-id && echo '%s' > /var/lib/bashible/machine-name",
				t.providerID, t.machineName))
		if err != nil {
			scanner := bufio.NewScanner(strings.NewReader(data))
			for scanner.Scan() {
				str := scanner.Text()
				if strings.Contains(str, "debug1: Exit status 2") {
					return nil
				}
			}
			// If Node reboots, the ssh connection will close, and we will get an error.
			tLogger.Error(err, "failed to exec ssh command")
			return fmt.Errorf("failed to exec ssh command: %w", err)
		}
		return nil
	}

	taskData := taskDataStr{
		address:       staticInstance.Spec.Address,
		credentials:   credentials.Spec,
		sshLegacyMode: sshLegacyMode,
		providerID:    string(staticMachine.Spec.ProviderID),
		machineName:   machine.Name,
	}

	logger = logger.WithValues("taskID", string(staticMachine.UID))
	logger.Info("Running adopt task")
	err, finished := c.taskManager.Spawn(c.taskManagerCtx, string(staticMachine.UID), "adopt", taskData, taskFunc)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("failed to adopt StaticInstance: %w", err)
	}

	if !finished {
		logger.Info("Adopting is not finished yet, waiting...")
		return ctrl.Result{RequeueAfter: RequeueForStaticInstanceBootstrapping}, nil
	}

	logger.Info("Adoption script executed successfully")
	c.recorder.SendNormalEvent(staticInstance, staticMachine.Labels["node-group"], "AdoptionScriptSucceeded", "Adoption script executed successfully")

	if err := c.setAdoptedNodeProviderID(ctx, staticInstance.Spec.Address, string(staticMachine.Spec.ProviderID)); err != nil {
		return ctrl.Result{}, fmt.Errorf("failed to set adopted Node provider ID: %w", err)
	}

	// Drop the adoption annotation only after the phase is Running. The deferred patch helper
	// persists the object even when this reconcile returns an error; deleting the annotation
	// before the phase is confirmed used to persist a half-adopted StaticInstance that no
	// later reconcile would pick up again (ResolveAdoption sees no annotation and stops).
	if err := c.setStaticInstancePhaseToRunning(ctx, staticInstance, staticMachine); err != nil {
		return ctrl.Result{}, fmt.Errorf("failed to set StaticInstance phase to Running: %w", err)
	}

	delete(staticInstance.Annotations, deckhousev1.SkipBootstrapPhaseAnnotation)

	return ctrl.Result{}, nil
}

const nodeProviderIDAnnotation = "node.deckhouse.io/provider-id"

// setAdoptedNodeProviderID associates an existing static Node with the provider ID
// assigned to its StaticMachine. Static nodes initially receive the generic
// provider ID static://, while CAPI identifies a managed node by the generated
// static:///... value. Keep spec.providerID owned by node-controller and expose
// the CAPS provider ID through the annotation understood by CAPI and CAPS.
func (c *Client) setAdoptedNodeProviderID(ctx context.Context, address, providerID string) error {
	nodes := &corev1.NodeList{}
	if err := c.client.List(ctx, nodes); err != nil {
		return fmt.Errorf("failed to list Nodes: %w", err)
	}

	var matched *corev1.Node
	for i := range nodes.Items {
		node := &nodes.Items[i]
		for _, nodeAddress := range node.Status.Addresses {
			if nodeAddress.Address != address {
				continue
			}
			if matched != nil {
				return fmt.Errorf("more than one Node has address %q", address)
			}
			matched = node
			break
		}
	}

	if matched == nil {
		return fmt.Errorf("Node with address %q not found", address)
	}

	if matched.Annotations != nil && matched.Annotations[nodeProviderIDAnnotation] == providerID {
		return nil
	}

	base := matched.DeepCopy()
	if matched.Annotations == nil {
		matched.Annotations = make(map[string]string)
	}
	matched.Annotations[nodeProviderIDAnnotation] = providerID

	if err := c.client.Patch(ctx, matched, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("failed to patch Node %q: %w", matched.Name, err)
	}
	return nil
}
