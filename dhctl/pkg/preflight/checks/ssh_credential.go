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

package checks

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	libcon "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg"
	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg/ssh"
	sshutils "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg/ssh/utils"
	dhlog "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/logger"
	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/retry"

	preflight "github.com/deckhouse/deckhouse/dhctl/pkg/preflight"
	"github.com/deckhouse/deckhouse/dhctl/pkg/system/providerinitializer"
)

type SSHCredentialCheck struct {
	// NodeInterface resolves the connection at the moment the check runs, the way every other
	// node check does — see NodeInterfaceFunc.
	NodeInterface NodeInterfaceFunc
	// FreshlyCreated is set when the machine was created moments ago, which changes both how long
	// the check waits and what a rejected credential means. See SSHCredentialAfterInfra.
	FreshlyCreated bool
	// Endpoint names the machine when the connection could not be opened and there is no session
	// to read the user and the address back from. Optional; without it such a failure can only
	// say "the master node".
	Endpoint EndpointFunc
	// ProviderName names the document that declares sshPublicKey, for the failure that asks the
	// operator to compare their key against it. Empty on a static cluster, which has no such
	// document and never reaches that branch.
	ProviderName string
}

var ErrAuthSSHFailed = fmt.Errorf("authentication failed")

const (
	// SSHConnectivityCheckName is the half that asks whether the machine answers on the port at
	// all. Split out because a machine that is not there and a machine that turns the key down
	// are different problems: one is a network or an address, the other a credential.
	SSHConnectivityCheckName preflight.CheckName = "ssh-connectivity"
	SSHCredentialCheckName   preflight.CheckName = "ssh-credential"
)

// SSHConnectivityCheck dials the SSH port and goes no further.
type SSHConnectivityCheck struct {
	SSHProviderInitializer *providerinitializer.SSHProviderInitializer
	AdditionalHosts        []string
}

func (*SSHConnectivityCheck) Description() string {
	return "the node answers on its SSH port"
}

func (*SSHConnectivityCheck) Phase() preflight.Phase {
	return preflight.PhasePostInfra
}

func (*SSHConnectivityCheck) RetryPolicy() preflight.RetryPolicy {
	return preflight.NetworkRetry
}

func (c *SSHConnectivityCheck) Run(ctx context.Context) (string, error) {
	sess := c.SSHProviderInitializer.GetConfig()
	if sess == nil || sess.Config == nil {
		return "", preflight.NotApplicable("dhctl was given no SSH host")
	}

	hosts := CollectUniqueHosts(sess.Hosts, c.AdditionalHosts)
	if len(hosts) == 0 {
		return "", preflight.NotApplicable("dhctl was given no SSH host")
	}

	port := "22"
	if sess.Config.Port != nil {
		port = sess.Config.PortString()
	}

	// Through the bastion when there is one: that is the path every later connection takes, and
	// dialling the node directly would answer a question nobody asked.
	if sess.Config.BastionHost != "" {
		return "", preflight.NotApplicable("the connection goes through a bastion, which bastion-availability checks")
	}

	if len(hosts) == 1 {
		address := net.JoinHostPort(hosts[0], port)

		conn, err := (&net.Dialer{Timeout: sshDialTimeout}).DialContext(ctx, "tcp", address)
		if err != nil {
			return "", &preflight.Failure{
				Checked:  fmt.Sprintf("TCP connection to %s", address),
				Observed: classifyNetworkError(err),
				Expected: "sshd listening on the node",
				Fix:      "check --ssh-host and --ssh-port, and that the machine is up and reachable from this host",
				Err:      err,
			}
		}

		_ = conn.Close()

		return fmt.Sprintf("%s accepts TCP connections", address), nil
	}

	type dialOutcome struct {
		msg string
		err error
	}

	outcomes := make([]dialOutcome, len(hosts))

	var wg sync.WaitGroup
	for i, host := range hosts {
		wg.Add(1)

		go func(idx int, h string) {
			defer wg.Done()

			address := net.JoinHostPort(h, port)

			conn, err := (&net.Dialer{Timeout: sshDialTimeout}).DialContext(ctx, "tcp", address)
			if err != nil {
				outcomes[idx] = dialOutcome{
					msg: fmt.Sprintf("%s: %s", address, classifyNetworkError(err)),
					err: err,
				}

				return
			}

			_ = conn.Close()
		}(i, host)
	}

	wg.Wait()

	var (
		unreachable []string
		causes      []error
	)

	for _, outcome := range outcomes {
		if outcome.err != nil {
			unreachable = append(unreachable, outcome.msg)
			causes = append(causes, outcome.err)
		}
	}

	if len(unreachable) > 0 {
		return "", &preflight.Failure{
			Checked:  fmt.Sprintf("TCP connection to %d SSH hosts on port %s", len(hosts), port),
			Observed: "- " + strings.Join(unreachable, "\n- "),
			Expected: "sshd listening on every master node",
			Fix:      "check --ssh-host and --ssh-port, and that every machine is up and reachable from this host",
			Err:      errors.Join(causes...),
		}
	}

	return fmt.Sprintf("all %d SSH hosts accept TCP connections on port %s", len(hosts), port), nil
}

const sshDialTimeout = 10 * time.Second

func SSHConnectivity(sshProvider *providerinitializer.SSHProviderInitializer, additionalHosts ...string) preflight.Check {
	check := SSHConnectivityCheck{
		SSHProviderInitializer: sshProvider,
		AdditionalHosts:        additionalHosts,
	}
	return preflight.Check{
		Name:        SSHConnectivityCheckName,
		Description: check.Description(),
		Phase:       check.Phase(),
		Retry:       check.RetryPolicy(),
		Timeout:     preflight.DefaultPreflightCheckTimeout,
		// The critical path: everything else in this phase is asked over this connection, so a
		// port that does not answer ends the phase here rather than above a page of records
		// saying nothing could be asked.
		StopsPhaseOnFailure: true,
		Run:                 check.Run,
	}
}

func (*SSHCredentialCheck) Description() string {
	return "the SSH credentials are valid"
}

func (*SSHCredentialCheck) Phase() preflight.Phase {
	return preflight.PhasePostInfra
}

func (*SSHCredentialCheck) RetryPolicy() preflight.RetryPolicy {
	return preflight.NetworkRetry
}

func (c *SSHCredentialCheck) Run(ctx context.Context) (string, error) {
	nodeInterface, err := c.NodeInterface(ctx)
	if err != nil {
		// The resolver already described both hops; the library does not identify
		// which one rejected authentication.
		var routeFailure *sshViaBastionFailure
		if errors.As(err, &routeFailure) || !sshNeverConnected(err) {
			return "", err
		}

		var wrapped *preflight.Failure
		if !errors.As(err, &wrapped) || wrapped.Err == nil {
			return "", c.loginFailure(nil, err)
		}
		// noConnection's text is its own verdict, so the wording reads the lib-connection error
		// under it (MaxAuthTries, the offered candidates). lib-connection has already retried, so
		// the verdict stays final, and a fresh machine's boot wait never ran to be quoted.
		failure := sshLoginFailure(c.endpointLabel(nil), wrapped.Err)

		var described *preflight.Failure
		if c.FreshlyCreated && !errors.Is(wrapped.Err, sshutils.ErrSSHCredentials) && errors.As(failure, &described) {
			described.Fix = freshMachineLoginFix(c.providerDocument())
			if isMaxAuthTries(wrapped.Err) {
				described.Fix += " " + maxAuthTriesNote
			}
		}

		return "", preflight.Permanent(failure)
	}
	wrapper, ok := nodeInterface.(*ssh.NodeInterfaceWrapper)
	if !ok {
		return "", preflight.NotApplicable("dhctl was given no SSH host, so it runs against the local machine")
	}

	client := wrapper.Client()

	if c.FreshlyCreated {
		return awaitFreshMachineLogin(ctx, client, c.providerDocument())
	}

	if err := client.Check().CheckAvailability(ctx); err != nil {
		return "", sshLoginFailure(hostLabelOfClient(client), err)
	}
	return fmt.Sprintf("SSH login works for %s", hostLabelOfClient(client)), nil
}

// loginFailure words the failure for the machine this check is about. A machine created moments
// ago and one that has been running for months are refusing for different reasons, and only the
// second one is refusing for good.
func (c *SSHCredentialCheck) loginFailure(client libcon.SSHClient, err error) error {
	label := c.endpointLabel(client)
	if c.FreshlyCreated {
		return freshMachineLoginFailure(label, c.providerDocument(), err)
	}

	return sshLoginFailure(label, err)
}

// endpointLabel names the machine: from the session when there is one, otherwise from the
// configuration, since a connection that never opened has nothing to read it back from.
func (c *SSHCredentialCheck) endpointLabel(client libcon.SSHClient) string {
	label := hostLabelOfClient(client)
	if client == nil && c.Endpoint != nil {
		if fromConfig := c.Endpoint(); fromConfig != "" {
			label = fromConfig
		}
	}

	return label
}

// freshMachineBudget is how long a machine the cloud has just created is given to accept a login.
// It matches the wait dhctl does on its own right after this phase (steps_ssh.sshWaitAttempts), so
// the check never gives up on a machine that the bootstrap would still have waited for.
var freshMachineBudget = struct {
	attempts int
	wait     time.Duration
}{attempts: 250, wait: 1 * time.Second}

// awaitFreshMachineLogin waits out the boot of a machine that was created seconds ago, and then
// says which of the two readings the last failure supports.
//
// The wait is the point. A new cloud instance refuses a login for a sequence of unrelated reasons
// — no route to it yet, then nothing listening on 22, then sshd up but cloud-init has not created
// the login user yet — and every one of them is temporary. The last of those is the hard part:
// "this user does not exist" is exactly what a mistyped --ssh-user produces too, and no single
// attempt can tell them apart.
//
// What separates them is time. Once the budget is spent, cloud-init has long finished, so a node
// that answers and still refuses the credential is refusing it for good — and one that has not
// answered at all was never a credential problem.
func awaitFreshMachineLogin(ctx context.Context, client libcon.SSHClient, providerDocument string) (string, error) {
	err := client.Check().WithDelaySeconds(1).AwaitAvailability(ctx, retry.NewEmptyParams(
		retry.WithWait(freshMachineBudget.wait),
		retry.WithAttempts(freshMachineBudget.attempts),
		retry.WithLogger(dhlog.FromContext(ctx)),
	))
	if err == nil {
		return fmt.Sprintf("SSH login works for %s", hostLabelOfClient(client)), nil
	}

	return "", freshMachineLoginFailure(hostLabelOfClient(client), providerDocument, err)
}

// freshMachineLoginFailure says which of the two readings the failure supports, for a machine the
// cloud created moments ago. client may be nil: the connection can fail before there is one.
func freshMachineLoginFailure(label, providerDocument string, err error) error {
	if errors.Is(err, sshutils.ErrSSHCredentials) {
		return localCredentialFailure(label, err)
	}

	waited := roundedBudget(freshMachineBudget.attempts, freshMachineBudget.wait)

	if sshNeverConnected(err) {
		failure := &preflight.Failure{
			Checked:  fmt.Sprintf("SSH login to %s", label),
			Observed: fmt.Sprintf("the node answers and kept refusing the credential for %s", waited),
			Expected: "a login user on the node that accepts the key",
			// Deliberately not preflight.Permanent: the runner retrying the whole check would
			// start the wait again, which is the one thing that must not happen here.
			Fix: freshMachineLoginFix(providerDocument),
			Err: err,
		}

		if isMaxAuthTries(err) {
			failure.Observed = maxAuthTriesObserved
			failure.Fix += " " + maxAuthTriesNote
		}

		return failure
	}

	return &preflight.Failure{
		Checked:  fmt.Sprintf("SSH connection to %s", label),
		Observed: fmt.Sprintf("%s for %s", classifyNetworkError(err), waited),
		Expected: "an SSH connection to the newly created machine",
		Fix: "check in the cloud console that the instance started, and that its security groups " +
			"allow 22/TCP from this host",
		Err: err,
	}
}

func freshMachineLoginFix(providerDocument string) string {
	return fmt.Sprintf("check --ssh-user against the login user of the node's image "+
		"(ubuntu, ec2-user, debian, altlinux, opensuse). Check that the key passed to dhctl "+
		"matches %s.sshPublicKey.", providerDocument)
}

// roundedBudget states the wait in a unit a reader thinks in.
func roundedBudget(attempts int, wait time.Duration) string {
	return (time.Duration(attempts) * wait).Round(time.Minute).String()
}

// sshLoginFailure separates the two things that go wrong here, because they have nothing to do
// with each other: the credentials were rejected, or the machine was never reached. Both used to
// arrive as one sentence with the raw x/crypto text appended.
func sshLoginFailure(label string, err error) error {
	if errors.Is(err, sshutils.ErrSSHCredentials) {
		return localCredentialFailure(label, err)
	}

	failure := &preflight.Failure{
		Checked: fmt.Sprintf("SSH login to %s", label),
		Err:     err,
	}

	if isSSHAuthError(err) {
		// No key, password or agent identity is going to become the right one on a second try.
		failure.Observed = "the server rejected every authentication method offered"
		failure.Expected = "an SSH user authorized on the node"
		failure.Fix = "check --ssh-user, and that one of --ssh-agent-private-keys is authorized for it on the node. " +
			"If the node trusts a CA, put the signed certificate next to the key as <key>-cert.pub. " +
			"Pass --ask-become-pass if the user authenticates by password."
		if isMaxAuthTries(err) {
			failure.Observed = maxAuthTriesObserved
			failure.Fix += " " + maxAuthTriesNote
		}

		return preflight.Permanent(failure)
	}

	// The legacy backend only. dhctl runs the Go client by default, and that one says what went
	// wrong — the branch above reads it. clissh shells out to the ssh binary instead, which exits
	// 255 for everything that stopped it opening a session and puts the reason on a stderr the
	// caller does not always keep, so here the causes can only be named together. The credential
	// goes first: cloud images disagree about the login user (ubuntu, ec2-user, debian, altlinux,
	// opensuse) and picking the wrong one is the common mistake.
	if status, ok := exitStatus(err); ok && status == sshCouldNotOpenSession {
		failure.Observed = "the ssh client could not open a session (exit status 255)"
		failure.Expected = "an SSH session the node accepts"
		failure.Fix = "check --ssh-user against the login user of the node's image " +
			"(ubuntu, ec2-user, debian, altlinux, opensuse — it differs per image), that one of " +
			"--ssh-agent-private-keys (or its certificate, <key>-cert.pub) is authorized for that user, " +
			"and that 22/TCP is open from this host"

		return failure
	}

	failure.Observed = classifyNetworkError(err)
	failure.Expected = "an SSH connection the node accepts"
	failure.Fix = "check --ssh-host and --ssh-port, and that 22/TCP is open from this host to the node"
	return failure
}

// sshCouldNotOpenSession is what the ssh binary exits with when it never got as far as a session.
// It covers authentication, the connection and the host key alike — OpenSSH does not separate
// them by status. Only the legacy clissh backend can produce it.
const sshCouldNotOpenSession = 255

// sshNeverConnected reports whether ssh gave up before there was a session at all. Everything that
// runs over ssh fails in its own terms when this happens — a port-forward reports a forwarding
// problem, a command reports a command problem — and none of those are what went wrong.
//
// The default backend answers through isSSHAuthError, or ErrSSHCredentials when its own credentials
// failed and the server was never asked; the exit status is the legacy backend's only signal.
func sshNeverConnected(err error) bool {
	if isSSHAuthError(err) || errors.Is(err, sshutils.ErrSSHCredentials) {
		return true
	}
	status, ok := exitStatus(err)
	return ok && status == sshCouldNotOpenSession
}

// localCredentialFailure is for an error marked with ErrSSHCredentials: dhctl could not use its own
// credentials, so the server was never asked. lib-connection and the bastion check mark it for an
// ssh-agent that is the only source of keys and cannot list them. Nothing changes on a second try.
func localCredentialFailure(label string, err error) error {
	return preflight.Permanent(localCredentialProblem(label, err))
}

// localCredentialProblem is localCredentialFailure that is retried, for an agent that may be slow.
func localCredentialProblem(label string, err error) *preflight.Failure {
	return &preflight.Failure{
		Checked:  fmt.Sprintf("the SSH credentials for %s", label),
		Observed: localCredentialObserved,
		Expected: "a private key from --ssh-agent-private-keys or an ssh-agent that lists its keys",
		Fix:      localCredentialFix,
		Err:      err,
	}
}

const (
	localCredentialObserved = "dhctl could not use its SSH credentials, the server was not asked"
	localCredentialFix      = "check that the ssh-agent at SSH_AUTH_SOCK runs and `ssh-add -l` lists the key, " +
		"or pass --ssh-agent-private-keys"
)

// The server's MaxAuthTries ran out. Either nothing offered was authorized, or the authorized
// identity came after too many others, so the usual checks stay and this note goes after them.
const (
	maxAuthTriesObserved = "the server stopped authentication at its MaxAuthTries"
	maxAuthTriesNote     = "Every key and certificate offered counts as one try: pass fewer keys with " +
		"--ssh-agent-private-keys, or remove the other keys from the ssh-agent."
)

func isMaxAuthTries(err error) bool {
	return strings.Contains(strings.ToLower(err.Error()), "too many authentication failures")
}

// isSSHAuthError reports whether the server answered and turned the credentials down.
//
// The default backend of lib-connection marks a rejection with ErrSSHAuthentication. The bastion
// check calls x/crypto directly and only says it in words, so the text is matched too.
//
// "handshake failed" is deliberately not one of the markers. x/crypto uses it as the prefix for
// every handshake failure, and an agreement failure — an sshd too old to share a key exchange or
// cipher — is not a credential problem and must not be answered with "check --ssh-user". The auth
// case always says so itself. (Host keys cannot be the cause: the backend sets
// InsecureIgnoreHostKey.)
func isSSHAuthError(err error) bool {
	if errors.Is(err, sshutils.ErrSSHAuthentication) {
		return true
	}

	text := strings.ToLower(err.Error())
	for _, marker := range []string{
		"unable to authenticate",
		"no supported methods remain",
		"permission denied",
		// The server's MaxAuthTries, reached when it is offered more keys than it allows.
		"too many authentication failures",
	} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

// SSHCredentialAfterInfra is the same question asked of a machine the cloud created moments ago.
//
// It waits instead of answering at once, and it does not call a rejected credential permanent:
// until cloud-init has run, the login user does not exist yet, and a refusal means nothing.
// Everything else in this phase is asked over this connection, so the wait belongs here — the
// phase runs before dhctl's own wait for SSH on the master.
func SSHCredentialAfterInfra(nodeInterface NodeInterfaceFunc, endpoint EndpointFunc, providerName string) preflight.Check {
	check := SSHCredentialCheck{NodeInterface: nodeInterface, Endpoint: endpoint, FreshlyCreated: true, ProviderName: providerName}
	built := SSHCredential(nodeInterface, endpoint)
	// The waiting is inside. Letting the runner retry the check on top of that would multiply a
	// four-minute wait by the retry count.
	built.Retry = preflight.NoRetry
	built.Timeout = preflight.LongCheckTimeout
	built.Run = check.Run
	return built
}

func SSHCredential(nodeInterface NodeInterfaceFunc, endpoint EndpointFunc) preflight.Check {
	check := SSHCredentialCheck{NodeInterface: nodeInterface, Endpoint: endpoint}
	return preflight.Check{
		Name:        SSHCredentialCheckName,
		Description: check.Description(),
		Phase:       check.Phase(),
		Retry:       check.RetryPolicy(),
		// The critical path: credentials the node turns down mean no node check can be asked at
		// all, and the bootstrap would not get past this either.
		StopsPhaseOnFailure: true,
		Run:                 check.Run,
	}
}

// providerDocument names the document that declares sshPublicKey.
func (c SSHCredentialCheck) providerDocument() string {
	return providerDocumentKind(c.ProviderName)
}
