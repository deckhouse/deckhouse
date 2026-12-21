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

package client

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/pkg/errors"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/cluster-api/util/conditions"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	deckhousev1 "caps-controller-manager/api/deckhouse.io/v1alpha2"
	infrav1 "caps-controller-manager/api/infrastructure/v1alpha1"
	"caps-controller-manager/internal/providerid"
	"caps-controller-manager/internal/ssh"
	"caps-controller-manager/internal/ssh/clissh"
	"caps-controller-manager/internal/ssh/gossh"
)

const (
	RequeueForStaticInstanceBootstrapping = 1 * time.Minute
	// RequeueForCheckInProgress is how often a still running TCP/SSH check is polled.
	RequeueForCheckInProgress = 5 * time.Second
	// TCPCheckDialTimeout bounds a single TCP connectivity probe. It must not be derived
	// from the rate limiter delay: the first attempt would then get the base backoff
	// (a fraction of a second) as its dial timeout and fail on any real network.
	TCPCheckDialTimeout = 5 * time.Second
)

var (
	// The Node lookup right after the bootstrap script is expected to miss or find an
	// unready Node: kubelet registers and becomes Ready asynchronously. These are transient
	// states to requeue on, not failures of the bootstrap.
	errNodeNotFound  = errors.New("node not found")
	errNodeNotReady  = errors.New("node is not ready")
	errMultipleNodes = errors.New("found more than one node")

	// exitStatus2Pattern matches exit code 2 as a whole number: a plain substring check would also
	// accept 22 or 255, and 255 is what ssh returns when the connection itself failed.
	exitStatus2Pattern = regexp.MustCompile(`(?:Process exited with status|debug1: Exit status) 2\b`)
)

// hasExitedWithStatus2 reports whether the bootstrap command finished with exit code 2,
// which is how the bootstrap wrapper signals that bashible took over and the node reboots.
//
// gossh reports it in the error ("Process exited with status 2"); clissh runs `ssh -qv`, which
// prints "debug1: Exit status 2" to stderr and returns a generic exit error.
func hasExitedWithStatus2(err error, output string) bool {
	return exitStatus2Pattern.MatchString(err.Error()) || exitStatus2Pattern.MatchString(output)
}

// Bootstrap runs the bootstrap script on StaticInstance.
func (c *Client) Bootstrap(ctx context.Context, staticInstance *deckhousev1.StaticInstance,
	staticMachine *infrav1.StaticMachine, machine *clusterv1.Machine) (ctrl.Result, error) {
	if phase := staticInstance.GetPhase(); phase != deckhousev1.StaticInstanceStatusCurrentStatusPhasePending &&
		phase != deckhousev1.StaticInstanceStatusCurrentStatusPhaseBootstrapping {
		return ctrl.Result{}, errors.New("StaticInstance is not pending or bootstrapping")
	}

	result, err := c.bootstrapStaticInstance(ctx, staticInstance, staticMachine, machine)
	if err != nil {
		return result, fmt.Errorf("failed to bootstrap StaticInstance from '%s' phase: %w", staticInstance.GetPhase(), err)
	}

	return result, nil
}

func (c *Client) bootstrapStaticInstance(ctx context.Context,
	staticInstance *deckhousev1.StaticInstance,
	staticMachine *infrav1.StaticMachine,
	machine *clusterv1.Machine) (ctrl.Result, error) {
	logger := ctrl.LoggerFrom(ctx)

	credentials := &deckhousev1.SSHCredentials{}
	if err := c.client.Get(ctx, client.ObjectKey{Name: staticInstance.Spec.CredentialsRef.Name}, credentials); err != nil {
		return ctrl.Result{}, fmt.Errorf("failed to load SSHCredentials: %w", err)
	}

	sshLegacyMode := true //nolint:staticcheck
	if len(credentials.Spec.PrivateSSHKey) == 0 {
		sshLegacyMode = false
	}

	if staticInstance.GetPhase() == deckhousev1.StaticInstanceStatusCurrentStatusPhasePending || staticMachine.Spec.ProviderID == "" {
		return c.setStaticInstancePhaseToBootstrapping(ctx, staticInstance, staticMachine, credentials.Spec, sshLegacyMode)
	}

	bootstrapScript, err := c.getBootstrapScript(ctx, staticMachine, machine)
	if err != nil {
		c.recorder.SendWarningEvent(staticInstance, staticMachine.Labels["node-group"], "BootstrapScriptFetchingFailed", "Bootstrap script unreachable")
		return ctrl.Result{}, fmt.Errorf("failed to get bootstrap script: %w", err)
	}

	type taskDataStr struct {
		host          string
		credentials   deckhousev1.SSHCredentialsSpec
		sshLegacyMode bool

		providerID      string
		machineName     string
		bootstrapScript []byte
	}

	taskData := taskDataStr{
		host:            staticInstance.Spec.Address,
		credentials:     credentials.Spec,
		sshLegacyMode:   sshLegacyMode,
		providerID:      string(staticMachine.Spec.ProviderID),
		machineName:     machine.Name,
		bootstrapScript: bootstrapScript,
	}

	taskFunc := func(tCtx context.Context, tAny any) error {
		tLogger := ctrl.LoggerFrom(tCtx)
		t, ok := tAny.(taskDataStr)
		if !ok {
			return errors.New("invalid task data")
		}

		var sshCl ssh.SSH
		var tErr error
		if t.sshLegacyMode {
			tLogger.Info("using clissh")
			sshCl = clissh.CreateSSHClient(t.host, t.credentials)
		} else {
			tLogger.Info("using gossh")
			sshCl, tErr = gossh.CreateSSHClient(t.host, t.credentials)
		}
		if tErr != nil {
			tLogger.Error(tErr, "failed to create ssh client")
			return fmt.Errorf("failed to create ssh client: %w", tErr)
		}
		tLogger.Info("bootstrapping node")
		var stdout, stderr bytes.Buffer
		tErr = sshCl.ExecSSHCommand(tCtx,
			fmt.Sprintf("mkdir -p /var/lib/bashible && echo '%s' > /var/lib/bashible/node-spec-provider-id && echo '%s' > /var/lib/bashible/machine-name && echo '%s' | base64 -d | bash",
				t.providerID, t.machineName, base64.StdEncoding.EncodeToString(t.bootstrapScript)),
			&stdout, &stderr)
		if tErr != nil {
			tRes := combinedOutput(stdout.String(), stderr.String())
			if hasExitedWithStatus2(tErr, tRes) {
				return nil
			}
			// If Node reboots, the ssh connection will close, and we will get an error.
			output := tailOutput(tRes)
			tLogger.Error(tErr, "failed to exec ssh command", "output", output)
			return fmt.Errorf("failed to exec ssh command: %w", &remoteCommandError{err: tErr, output: output})
		}
		return nil
	}

	logger = logger.WithValues("taskID", string(staticMachine.UID))
	logger.Info("Running bootstrap task")
	err, finished := c.taskManager.Spawn(c.taskManagerCtx, string(staticMachine.UID), "bootstrap", taskData, taskFunc)
	if err != nil {
		var cmdErr *remoteCommandError
		if errors.As(err, &cmdErr) {
			c.recorder.SendWarningEvent(staticInstance, staticMachine.Labels["node-group"], "BootstrapScriptFailed", cmdErr.EventMessage())
		}

		return ctrl.Result{}, fmt.Errorf("failed to bootstrap StaticInstance: %w", err)
	}

	if finished {
		logger.Info("Bootstrap script finished")
		c.recorder.SendNormalEvent(staticInstance, staticMachine.Labels["node-group"], "BootstrapScriptFinished", "Bootstrap script finished")
		if staticInstance.GetPhase() == deckhousev1.StaticInstanceStatusCurrentStatusPhaseBootstrapping {
			if err = c.setStaticInstancePhaseToRunning(ctx, staticInstance, staticMachine); err != nil {
				// The script may finish before kubelet has registered the Node or before the
				// Node becomes Ready, so a missing or unready Node only means "try later".
				// The bootstrap timeout in StaticMachine remains the bound for a real failure.
				if errors.Is(err, errNodeNotFound) || errors.Is(err, errNodeNotReady) {
					logger.Info("Bootstrap script finished, the Node is not ready yet, requeueing",
						"reason", err.Error(), "requeueAfter", RequeueForStaticInstanceBootstrapping)
					return ctrl.Result{RequeueAfter: RequeueForStaticInstanceBootstrapping}, nil
				}

				return ctrl.Result{}, err
			}
		}
		return ctrl.Result{}, nil
	}

	logger.Info("Bootstrapping is not finished yet, requeuing")
	return ctrl.Result{RequeueAfter: RequeueForStaticInstanceBootstrapping}, nil
}

//nolint:nonamedreturns
func (c *Client) setStaticInstancePhaseToBootstrapping(ctx context.Context,
	staticInstance *deckhousev1.StaticInstance,
	staticMachine *infrav1.StaticMachine,
	credentials deckhousev1.SSHCredentialsSpec,
	sshLegacyMode bool) (ctrl.Result, error) {
	logger := ctrl.LoggerFrom(ctx).WithValues("staticMachineUID", staticMachine.UID, "staticInstanceAddress", staticInstance.Spec.Address)

	// The reservation is deliberately kept for the whole bootstrap window: a failed check is
	// retried with the address backoff rather than released, so that a Pending write and the
	// watch event it produces cannot re-enqueue this StaticMachine.
	//
	// How the instance gets back to the pool depends on whether the host was ever touched,
	// which is exactly what an empty ProviderID tells: it is assigned at the end of this
	// function, after both checks pass, and the bootstrap script only runs for a non-empty one.
	//
	// Empty ProviderID - nothing ran on the host, so the bootstrap timeout in
	// reconcileStaticInstancePhase releases the instance itself, and the delete flow skips the
	// remote cleanup instead of rebooting a host caps never touched.
	//
	// Non-empty ProviderID - the host may be half-bootstrapped and must not be handed to
	// another StaticMachine as is. The reservation is held, the timeout only marks the
	// StaticMachine with CreateError, and the instance comes back through the
	// MachineHealthCheck the node-controller creates for static clusters
	// (nodeStartupTimeoutSeconds: 1200): remediation deletes the Machine, cleanup runs, and the
	// cleanup timeout moves the instance to Pending.
	if err := c.reserveStaticInstance(staticInstance, staticMachine); err != nil {
		return ctrl.Result{}, fmt.Errorf("failed to reserve StaticInstance: %w", err)
	}

	address := net.JoinHostPort(staticInstance.Spec.Address, strconv.Itoa(credentials.SSHPort))

	tcpCondition := conditions.Get(staticInstance, infrav1.StaticInstanceCheckTCPConnection)
	if tcpCondition == nil || tcpCondition.Status != metav1.ConditionTrue {
		type taskDataStr struct {
			address string
		}

		taskData := taskDataStr{
			address: address,
		}

		taskFunc := func(tCtx context.Context, data any) error {
			start := time.Now()
			tLogger := ctrl.LoggerFrom(tCtx)

			t, ok := data.(taskDataStr)
			if !ok {
				return errors.New("invalid task data")
			}

			tLogger.Info("Checking TCP connection", "address", t.address, "timeout", TCPCheckDialTimeout.String())
			conn, tErr := net.DialTimeout("tcp", t.address, TCPCheckDialTimeout)
			if tErr != nil {
				tLogger.Error(tErr, "Failed to connect to instance by TCP", "address", t.address)
				return fmt.Errorf("Failed to check the StaticInstance address by establishing a tcp connection: %w", tErr)
			}

			defer conn.Close()

			tLogger.Info("TCP connection check completed successfully", "elapsed", time.Since(start))
			return nil
		}

		logger.Info("Running TCP check task", "taskID", address)
		err, finished := c.taskManager.Spawn(c.taskManagerCtx, address, "tcp-check", taskData, taskFunc)
		if err != nil {
			c.recorder.SendWarningEvent(staticInstance, staticMachine.Labels["node-group"], "StaticInstanceTcpFailed", err.Error())
			logger.Error(err, "Failed to check the StaticInstance address by establishing a tcp connection")

			conditions.Set(staticInstance, metav1.Condition{
				Type:               infrav1.StaticInstanceCheckTCPConnection,
				Status:             metav1.ConditionFalse,
				Reason:             infrav1.StaticInstanceCheckFailedReason,
				Message:            err.Error(),
				LastTransitionTime: metav1.Now(),
			})

			// When counts a failure, so it belongs here and not at the top of the branch:
			// called on every poll of a still running check it would reach the ceiling after
			// a handful of reconciles regardless of how many attempts actually failed.
			return ctrl.Result{RequeueAfter: c.tcpCheckRateLimiter.When(address)}, nil
		}

		if !finished {
			logger.Info("TCP check still running, requeueing", "requeueAfter", RequeueForCheckInProgress)
			return ctrl.Result{RequeueAfter: RequeueForCheckInProgress}, nil
		}

		// Only a successful check resets the backoff. Forgetting unconditionally pins the
		// delay to the base value forever, so the rate limiter never limits anything.
		c.tcpCheckRateLimiter.Forget(address)

		logger.Info("TCP connection check passed")
		conditions.Set(staticInstance, metav1.Condition{
			Type:               infrav1.StaticInstanceCheckTCPConnection,
			Status:             metav1.ConditionTrue,
			Reason:             infrav1.StaticInstanceCheckPassedReason,
			Message:            "TCP connection check passed",
			LastTransitionTime: metav1.Now(),
		})
	}

	sshCondition := conditions.Get(staticInstance, infrav1.StaticInstanceCheckSSHCondition)
	if sshCondition == nil || sshCondition.Status != metav1.ConditionTrue {
		type taskDataStr struct {
			host          string
			address       string
			credentials   deckhousev1.SSHCredentialsSpec
			sshLegacyMode bool
		}

		taskData := taskDataStr{
			host:          staticInstance.Spec.Address,
			address:       address,
			credentials:   credentials,
			sshLegacyMode: sshLegacyMode,
		}

		taskFunc := func(tCtx context.Context, data any) error {
			start := time.Now()
			tLogger := ctrl.LoggerFrom(tCtx)

			t, ok := data.(taskDataStr)
			if !ok {
				return errors.New("invalid task data")
			}

			var sshCl ssh.SSH
			var tErr error
			if t.sshLegacyMode {
				tLogger.Info("using clissh")
				sshCl = clissh.CreateSSHClient(t.host, t.credentials)
			} else {
				tLogger.Info("using gossh")
				sshCl, tErr = gossh.CreateSSHClient(t.host, t.credentials)
			}
			if tErr != nil {
				tLogger.Error(tErr, "Failed to connect via ssh")
				return fmt.Errorf("failed to connect via ssh with address %s: %w", t.address, tErr)
			}
			tRes, tErr := sshCl.ExecSSHCommandToString(tCtx, "echo check_ssh")
			if tErr != nil {
				scanner := bufio.NewScanner(strings.NewReader(tRes))
				for scanner.Scan() {
					str := scanner.Text()
					if (strings.Contains(str, "Connection to ") && strings.Contains(str, " timed out")) ||
						strings.Contains(str, "Permission denied (publickey).") ||
						strings.Contains(str, "Could not resolve hostname") {
						return errors.New(str)
					}
				}
				return tErr
			}

			tLogger.Info("SSH connectivity check completed", "elapsed", time.Since(start))
			return nil
		}

		logger.Info("Running SSH check task", "taskID", address)
		err, finished := c.taskManager.Spawn(c.taskManagerCtx, address, "ssh-check", taskData, taskFunc)
		if err != nil {
			logger.Error(err, "Failed to connect via ssh to StaticInstance address")
			c.recorder.SendWarningEvent(staticInstance, staticMachine.Labels["node-group"], "StaticInstanceSshFailed", err.Error())

			conditions.Set(staticInstance, metav1.Condition{
				Type:               infrav1.StaticInstanceCheckSSHCondition,
				Status:             metav1.ConditionFalse,
				Reason:             infrav1.StaticInstanceCheckFailedReason,
				Message:            err.Error(),
				LastTransitionTime: metav1.Now(),
			})

			// A host that does not answer over ssh is a transient condition, not a reason to
			// give the StaticInstance back to the pool: the release would write the Pending
			// phase to etcd and the resulting watch event would re-enqueue this very
			// StaticMachine immediately, which is the throttling loop itself. Keep the
			// reservation and retry with the address backoff instead; the bootstrap timeout
			// breaks the cycle if the host never comes back.
			//
			// When counts a failure, so it belongs here and not at the top of the branch:
			// called on every poll of a still running check it would reach the ceiling after
			// a handful of reconciles regardless of how many attempts actually failed.
			return ctrl.Result{RequeueAfter: c.sshCheckRateLimiter.When(address)}, nil
		}

		if !finished {
			logger.Info("SSH check still running, requeueing", "requeueAfter", RequeueForCheckInProgress)
			return ctrl.Result{RequeueAfter: RequeueForCheckInProgress}, nil
		}

		// Only a successful check resets the backoff. Forgetting unconditionally pins the
		// delay to the base value forever, so the rate limiter never limits anything.
		c.sshCheckRateLimiter.Forget(address)

		logger.Info("SSH connectivity check passed")
		conditions.Set(staticInstance, metav1.Condition{
			Type:               infrav1.StaticInstanceCheckSSHCondition,
			Status:             metav1.ConditionTrue,
			Reason:             infrav1.StaticInstanceCheckPassedReason,
			Message:            "SSH connectivity check passed",
			LastTransitionTime: metav1.Now(),
		})
	}

	staticMachine.Spec.ProviderID = providerid.GenerateProviderID(staticInstance.Name)
	return ctrl.Result{RequeueAfter: RequeueForStaticInstanceBootstrapping}, nil
}

func (c *Client) reserveStaticInstance(staticInstance *deckhousev1.StaticInstance, staticMachine *infrav1.StaticMachine) error {
	currentRef := staticInstance.Status.MachineRef

	if currentRef != nil && currentRef.UID == staticMachine.UID {
		if staticInstance.GetPhase() != deckhousev1.StaticInstanceStatusCurrentStatusPhaseBootstrapping {
			staticInstance.SetPhase(deckhousev1.StaticInstanceStatusCurrentStatusPhaseBootstrapping)
		}

		return nil
	}

	if currentRef != nil && currentRef.UID != staticMachine.UID {
		return errors.Errorf("StaticInstance already reserved for another StaticMachine: %s", currentRef.Name)
	}

	staticInstance.Status.MachineRef = &corev1.ObjectReference{
		APIVersion: staticMachine.APIVersion,
		Kind:       staticMachine.Kind,
		Namespace:  staticMachine.Namespace,
		Name:       staticMachine.Name,
		UID:        staticMachine.UID,
	}

	staticInstance.SetPhase(deckhousev1.StaticInstanceStatusCurrentStatusPhaseBootstrapping)
	return nil
}

// setStaticInstancePhaseToRunning finishes the bootstrap process by waiting for bootstrapping Node to appear and patching StaticMachine and StaticInstance.
func (c *Client) setStaticInstancePhaseToRunning(ctx context.Context, staticInstance *deckhousev1.StaticInstance, staticMachine *infrav1.StaticMachine) error {
	logger := ctrl.LoggerFrom(ctx)

	node, err := c.getNodeByProviderID(ctx, staticMachine)
	if err != nil {
		return err
	}

	c.recorder.SendNormalEvent(staticInstance, staticMachine.Labels["node-group"], "NodeBootstrappingSucceeded", "Node successfully bootstrapped")
	logger.Info("Node successfully bootstrapped", "node", node.Name)

	staticMachine.Status.Addresses = mapAddresses(node.Status.Addresses)

	conditions.Set(staticInstance, metav1.Condition{
		Type:               infrav1.StaticMachineStaticInstanceReadyCondition,
		Status:             metav1.ConditionTrue,
		Reason:             infrav1.StaticInstanceCheckPassedReason,
		Message:            "StaticInstance is ready",
		LastTransitionTime: metav1.Now(),
	})

	staticInstance.Status.NodeRef = &corev1.ObjectReference{
		APIVersion: node.APIVersion,
		Kind:       node.Kind,
		Name:       node.Name,
		UID:        node.UID,
	}

	conditions.Set(staticInstance, metav1.Condition{
		Type:               infrav1.StaticInstanceBootstrapSucceededCondition,
		Message:            "StaticInstance is bootstrapped",
		Reason:             infrav1.StaticInstanceBootstrapSucceededCondition,
		Status:             metav1.ConditionTrue,
		LastTransitionTime: metav1.Now(),
	})

	staticInstance.SetPhase(deckhousev1.StaticInstanceStatusCurrentStatusPhaseRunning)
	return nil
}

// getNodeByProviderID returns the Node with the provider id from the StaticMachine's spec.
//
// The lookup goes through the uncached API reader, not the manager cache: right before this
// call AdoptStaticInstance patches the node.deckhouse.io/provider-id annotation, and the cache
// is not guaranteed to have seen that patch yet (watch latency), which used to fail the lookup
// and stall the adoption. The spec.providerID -> annotation substitution mirrors the Node field
// indexer in StaticMachineReconciler.SetupWithManager: a static Node reports the generic
// static:// provider id and carries the CAPS provider id in the annotation.
func (c *Client) getNodeByProviderID(ctx context.Context, staticMachine *infrav1.StaticMachine) (*corev1.Node, error) {
	nodes := &corev1.NodeList{}

	if err := c.apiReader.List(ctx, nodes); err != nil {
		return nil, fmt.Errorf("failed to list Nodes: %w", err)
	}

	var matched *corev1.Node
	for i := range nodes.Items {
		node := &nodes.Items[i]
		providerID := node.Spec.ProviderID
		if providerID == "static://" {
			providerID = node.Annotations[nodeProviderIDAnnotation]
		}
		if providerID != string(staticMachine.Spec.ProviderID) {
			continue
		}
		if matched != nil {
			return nil, fmt.Errorf("%w: provider id '%s'", errMultipleNodes, staticMachine.Spec.ProviderID)
		}
		matched = node
	}

	if matched == nil {
		return nil, fmt.Errorf("%w: provider id '%s'", errNodeNotFound, staticMachine.Spec.ProviderID)
	}

	for _, condition := range matched.Status.Conditions {
		if condition.Type == corev1.NodeReady && condition.Status == corev1.ConditionTrue {
			return matched, nil
		}
	}

	return nil, fmt.Errorf("%w: '%s'", errNodeNotReady, matched.Name)
}

// getBootstrapScript returns the bootstrap data from the secret in the Machine's bootstrap.dataSecretName.
func (c *Client) getBootstrapScript(ctx context.Context, staticMachine *infrav1.StaticMachine, machine *clusterv1.Machine) ([]byte, error) {
	if machine.Spec.Bootstrap.DataSecretName == nil {
		return nil, errors.New("error retrieving bootstrap data: linked Machine's bootstrap.dataSecretName is nil")
	}

	secret := &corev1.Secret{}
	key := types.NamespacedName{
		Namespace: staticMachine.Namespace,
		Name:      *machine.Spec.Bootstrap.DataSecretName,
	}

	if err := c.client.Get(ctx, key, secret); err != nil {
		return nil, fmt.Errorf("failed to retrieve bootstrap data secret for StaticMachine '%s/%s': %w",
			staticMachine.Namespace,
			staticMachine.Name,
			err,
		)
	}

	bootstrapScript, ok := secret.Data["bootstrap.sh"]
	if !ok {
		return nil, errors.New("error retrieving bootstrap data: secret 'bootstrap.sh' key is missing")
	}

	return bootstrapScript, nil
}

func mapAddresses(addresses []corev1.NodeAddress) clusterv1.MachineAddresses {
	machineAddresses := make(clusterv1.MachineAddresses, 0, len(addresses))

	for _, address := range addresses {
		machineAddresses = append(machineAddresses, clusterv1.MachineAddress{
			Type:    clusterv1.MachineAddressType(address.Type),
			Address: address.Address,
		})
	}

	return machineAddresses
}
