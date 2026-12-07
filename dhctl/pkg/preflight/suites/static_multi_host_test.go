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

package suites

import (
	"context"
	"errors"
	"testing"
	"time"

	libcon "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg"
	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg/settings"
	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg/ssh"
	sshconfig "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg/ssh/config"
	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg/ssh/session"
	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg/ssh/testssh"
	dhlog "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/logger"
	"github.com/cenkalti/backoff/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	preflight "github.com/deckhouse/deckhouse/dhctl/pkg/preflight"
	"github.com/deckhouse/deckhouse/dhctl/pkg/preflight/checks"
	"github.com/deckhouse/deckhouse/dhctl/pkg/system/providerinitializer"
)

func testStaticTarget(host string, nodeInterface checks.NodeInterfaceFunc) staticHostTarget {
	return staticHostTarget{
		host:          host,
		nodeInterface: nodeInterface,
		endpoint:      func() string { return "ubuntu@" + host },
	}
}

func sshTargetWithHostname(t *testing.T, host, hostname string) staticHostTarget {
	t.Helper()

	sess := session.NewSession(session.Input{
		User:           "ubuntu",
		Port:           "22",
		AvailableHosts: []session.Host{{Host: host, Name: host}},
	})
	provider := testssh.NewSSHProvider(sess, true)
	provider.AddCommandProvider(host, func(_ testssh.Bastion, name string, _ ...string) *testssh.Command {
		if name == "hostname" {
			return testssh.NewCommand([]byte(hostname + "\n"))
		}

		return nil
	})

	client, err := provider.Client(t.Context())
	require.NoError(t, err)

	sett := settings.NewBaseProviders(settings.ProviderParams{Logger: dhlog.Discard()})

	return testStaticTarget(host, checks.FixedNodeInterface(ssh.NewNodeInterfaceWrapper(client, sett)))
}

func TestForAllStaticHosts(t *testing.T) {
	t.Parallel()

	targets := []staticHostTarget{
		testStaticTarget("10.0.0.1", nil),
		testStaticTarget("10.0.0.2", nil),
		testStaticTarget("10.0.0.3", nil),
	}

	base := preflight.Check{
		Name:        "sudo-allowed",
		Description: "sudo works",
		Phase:       preflight.PhasePostInfra,
		Retry:       preflight.NoRetry,
		Timeout:     30 * time.Second,
	}

	t.Run("all hosts pass and timeout scales per host", func(t *testing.T) {
		t.Parallel()

		wrapped := forAllStaticHosts(base, targets, func(int, staticHostTarget) preflight.Check {
			return preflight.Check{
				Run: func(context.Context) (string, error) { return "ok", nil },
			}
		})

		assert.Equal(t, 90*time.Second, wrapped.Timeout)

		detail, err := wrapped.Run(t.Context())
		require.NoError(t, err)
		assert.Equal(t, "passed on all 3 hosts", detail)
	})

	t.Run("retry caches already-passed hosts", func(t *testing.T) {
		t.Parallel()

		runs := make(map[string]int)
		wrapped := forAllStaticHosts(base, targets, func(_ int, target staticHostTarget) preflight.Check {
			return preflight.Check{
				Run: func(context.Context) (string, error) {
					runs[target.host]++
					if target.host == "10.0.0.3" && runs[target.host] == 1 {
						return "", &preflight.Failure{Observed: "transient glitch"}
					}

					return "ok", nil
				},
			}
		})

		_, err := wrapped.Run(t.Context())
		require.Error(t, err)

		detail, err := wrapped.Run(t.Context())
		require.NoError(t, err)
		assert.Equal(t, "passed on all 3 hosts", detail)
		assert.Equal(t, map[string]int{"10.0.0.1": 1, "10.0.0.2": 1, "10.0.0.3": 2}, runs)
	})

	t.Run("single host failure preserves failure and permanent wrapper", func(t *testing.T) {
		t.Parallel()

		orig := preflight.Permanent(&preflight.Failure{
			Checked:  "sudo on 10.0.0.2",
			Observed: "denied on 10.0.0.2",
			Fix:      "configure sudo",
		})

		wrapped := forAllStaticHosts(base, targets, func(_ int, target staticHostTarget) preflight.Check {
			return preflight.Check{
				Run: func(context.Context) (string, error) {
					if target.host == "10.0.0.2" {
						return "", orig
					}

					return "ok", nil
				},
			}
		})

		_, err := wrapped.Run(t.Context())
		require.Error(t, err)

		var perm *backoff.PermanentError
		require.ErrorAs(t, err, &perm)

		var pf *preflight.Failure
		require.ErrorAs(t, err, &pf)
		assert.Equal(t, "denied on 10.0.0.2", pf.Observed)
	})

	t.Run("mixed double-wrapped permanent and transient failure stays retryable through preflight runner", func(t *testing.T) {
		t.Parallel()

		attempts := 0
		baseRetry := base
		baseRetry.Retry = preflight.RetryPolicy{
			Attempts: 2,
			Options:  []backoff.ExponentialBackOffOpts{backoff.WithInitialInterval(time.Millisecond)},
		}

		wrapped := forAllStaticHosts(baseRetry, targets, func(_ int, target staticHostTarget) preflight.Check {
			return preflight.Check{
				Run: func(context.Context) (string, error) {
					switch target.host {
					case "10.0.0.1":
						// Double-wrapped PermanentError mirrors SSHCredentialCheck.Run -> sshLoginFailure.
						return "", preflight.Permanent(preflight.Permanent(&preflight.Failure{Observed: "bad key"}))
					case "10.0.0.3":
						attempts++
						if attempts == 1 {
							return "", &preflight.Failure{Observed: "temporary timeout"}
						}

						return "ok", nil
					default:
						return "ok", nil
					}
				},
			}
		})

		runner := preflight.New(preflight.NewSuite(wrapped))
		err := runner.Run(t.Context(), preflight.PhasePostInfra)
		require.Error(t, err)
		assert.Equal(t, 2, attempts, "runner must retry transient host failure instead of short-circuiting on nested PermanentError")
		assert.Contains(t, err.Error(), "bad key")
	})

	t.Run("multiple host failures aggregate all hosts and StopsPhase", func(t *testing.T) {
		t.Parallel()

		wrapped := forAllStaticHosts(base, targets, func(_ int, target staticHostTarget) preflight.Check {
			return preflight.Check{
				Run: func(context.Context) (string, error) {
					switch target.host {
					case "10.0.0.1":
						return "", preflight.Permanent(&preflight.Failure{
							Observed:   "auth refused",
							Fix:        "check key",
							StopsPhase: true,
						})
					case "10.0.0.3":
						return "", preflight.Permanent(&preflight.Failure{
							Observed: "connection refused",
							Fix:      "check sshd",
						})
					default:
						return "ok", nil
					}
				},
			}
		})

		_, err := wrapped.Run(t.Context())
		require.Error(t, err)

		var perm *backoff.PermanentError
		require.ErrorAs(t, err, &perm)

		var pf *preflight.Failure
		require.ErrorAs(t, err, &pf)
		assert.True(t, pf.StopsPhase)
		assert.Contains(t, pf.Observed, "10.0.0.1: auth refused")
		assert.Contains(t, pf.Observed, "10.0.0.3: connection refused")
		assert.Contains(t, pf.Fix, "check key")
		assert.Contains(t, pf.Fix, "check sshd")
	})

	t.Run("warnings are combined across hosts", func(t *testing.T) {
		t.Parallel()

		wrapped := forAllStaticHosts(base, targets, func(_ int, target staticHostTarget) preflight.Check {
			return preflight.Check{
				Run: func(context.Context) (string, error) {
					if target.host == "10.0.0.2" {
						return "", preflight.Warning("low disk space")
					}

					return "ok", nil
				},
			}
		})

		_, err := wrapped.Run(t.Context())
		require.ErrorIs(t, err, preflight.ErrWarning)
		assert.Contains(t, err.Error(), "10.0.0.2: low disk space")
	})

	t.Run("all not applicable returns not applicable", func(t *testing.T) {
		t.Parallel()

		wrapped := forAllStaticHosts(base, targets, func(int, staticHostTarget) preflight.Check {
			return preflight.Check{
				Run: func(context.Context) (string, error) {
					return "", preflight.NotApplicable("no XFS mounts")
				},
			}
		})

		_, err := wrapped.Run(t.Context())
		require.ErrorIs(t, err, preflight.ErrNotApplicable)
		assert.Contains(t, err.Error(), "no XFS mounts")
	})

	t.Run("mixed pass and not applicable succeeds with summary", func(t *testing.T) {
		t.Parallel()

		wrapped := forAllStaticHosts(base, targets, func(_ int, target staticHostTarget) preflight.Check {
			return preflight.Check{
				Run: func(context.Context) (string, error) {
					if target.host == "10.0.0.3" {
						return "", preflight.NotApplicable("no XFS")
					}

					return "ok", nil
				},
			}
		})

		detail, err := wrapped.Run(t.Context())
		require.NoError(t, err)
		assert.Equal(t, "passed on 2/3 hosts (1 not applicable)", detail)
	})
}

func TestMultiHostNodeHostnameCheck(t *testing.T) {
	t.Parallel()

	base := checks.NodeHostname(nil)

	t.Run("distinct valid hostnames pass", func(t *testing.T) {
		t.Parallel()

		targets := []staticHostTarget{
			sshTargetWithHostname(t, "10.0.0.1", "master-0"),
			sshTargetWithHostname(t, "10.0.0.2", "master-1"),
			sshTargetWithHostname(t, "10.0.0.3", "master-2"),
		}

		check := multiHostNodeHostnameCheck(base, targets)
		detail, err := check.Run(t.Context())
		require.NoError(t, err)
		assert.Contains(t, detail, "all 3 static master hosts have valid unique hostnames")
	})

	t.Run("duplicate hostnames fail permanently", func(t *testing.T) {
		t.Parallel()

		targets := []staticHostTarget{
			sshTargetWithHostname(t, "10.0.0.1", "ubuntu"),
			sshTargetWithHostname(t, "10.0.0.2", "master-1"),
			sshTargetWithHostname(t, "10.0.0.3", "ubuntu"),
		}

		check := multiHostNodeHostnameCheck(base, targets)
		_, err := check.Run(t.Context())
		require.Error(t, err)

		var perm *backoff.PermanentError
		require.ErrorAs(t, err, &perm)

		var pf *preflight.Failure
		require.ErrorAs(t, err, &pf)
		assert.Contains(t, pf.Observed, `"ubuntu"`)
		assert.Contains(t, pf.Observed, "10.0.0.1")
		assert.Contains(t, pf.Observed, "10.0.0.3")
	})

	t.Run("invalid hostname fails before uniqueness check", func(t *testing.T) {
		t.Parallel()

		targets := []staticHostTarget{
			sshTargetWithHostname(t, "10.0.0.1", "master-0"),
			sshTargetWithHostname(t, "10.0.0.2", "INVALID_HOST"),
		}

		check := multiHostNodeHostnameCheck(base, targets)
		_, err := check.Run(t.Context())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "INVALID_HOST")
	})

	t.Run("command error propagates cleanly", func(t *testing.T) {
		t.Parallel()

		failTarget := testStaticTarget("10.0.0.2", func(context.Context) (libcon.Interface, error) {
			return nil, errors.New("connection lost")
		})
		targets := []staticHostTarget{
			sshTargetWithHostname(t, "10.0.0.1", "master-0"),
			failTarget,
		}

		check := multiHostNodeHostnameCheck(base, targets)
		_, err := check.Run(t.Context())
		require.ErrorContains(t, err, "connection lost")
	})
}

func TestNewStaticSuiteMultiHostPreservesCheckNamesAndTracksStandaloneKeys(t *testing.T) {
	t.Parallel()

	singleInit := providerinitializer.NewSSHProviderInitializer(nil, &sshconfig.ConnectionConfig{
		Config: &sshconfig.Config{User: "ubuntu"},
		Hosts:  []sshconfig.Host{{Host: "10.0.0.1"}},
	})

	singleChecks := NewStaticSuite(StaticDeps{SSHProviderInitializer: singleInit}).Checks()
	multiChecks := NewStaticSuite(StaticDeps{
		SSHProviderInitializer: singleInit,
		AdditionalMasterHosts:  []string{"10.0.0.2", "10.0.0.3"},
	}).Checks()

	singleNames := make([]preflight.CheckName, 0, len(singleChecks))
	for _, c := range singleChecks {
		singleNames = append(singleNames, c.Name)
	}

	multiNames := make([]preflight.CheckName, 0, len(multiChecks))
	for _, c := range multiChecks {
		multiNames = append(multiNames, c.Name)
	}

	require.Equal(t, singleNames, multiNames)

	keys := StaticPreflightStandaloneKeys(singleInit, []string{"10.0.0.2", "10.0.0.3"})
	assert.Equal(t, []string{
		"preflight-static-master/10.0.0.2",
		"preflight-static-master/10.0.0.3",
	}, keys)

	assert.Equal(t, []string{
		"preflight-static-master/10.0.0.2",
		"preflight-static-master/10.0.0.3",
	}, StaticPreflightStandaloneKeys(nil, []string{"10.0.0.2", "10.0.0.3"}))
}

func TestNewStaticSuiteMultiHostRoutesPerTargetChecks(t *testing.T) {
	t.Parallel()

	sett := settings.NewBaseProviders(settings.ProviderParams{Logger: dhlog.Discard()})
	init := providerinitializer.NewSSHProviderInitializer(sett, &sshconfig.ConnectionConfig{
		Config: &sshconfig.Config{User: "ubuntu"},
		Hosts:  []sshconfig.Host{{Host: "10.0.0.1"}},
	})

	suite := NewStaticSuite(StaticDeps{
		SSHProviderInitializer: init,
		AdditionalMasterHosts:  []string{"10.0.0.2", "10.0.0.3"},
	})

	var portsCheck *preflight.Check

	for _, c := range suite.Checks() {
		if c.Name == checks.PortsCheckName {
			cp := c
			portsCheck = &cp

			break
		}
	}

	require.NotNil(t, portsCheck)
	assert.Equal(t, preflight.NodeCheckTimeout*3, portsCheck.Timeout, "multi-host NewStaticSuite must wrap Ports with scaled per-host timeout")

	// Running the real check from NewStaticSuite with uninitialized settings fails across all 3 hosts
	// rather than collapsing onto 10.0.0.1 alone.
	_, err := portsCheck.Run(t.Context())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "10.0.0.1")
	assert.Contains(t, err.Error(), "10.0.0.2")
	assert.Contains(t, err.Error(), "10.0.0.3")
}
