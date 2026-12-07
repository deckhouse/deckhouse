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
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	libcon "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg"
	sshconfig "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg/ssh/config"
	"github.com/cenkalti/backoff/v4"

	preflight "github.com/deckhouse/deckhouse/dhctl/pkg/preflight"
	"github.com/deckhouse/deckhouse/dhctl/pkg/preflight/checks"
	"github.com/deckhouse/deckhouse/dhctl/pkg/system/providerinitializer"
)

const (
	staticPreflightStandaloneKeyPrefix = "preflight-static-master/"
	maxMultiHostCheckTimeout           = 10 * time.Minute
)

type staticHostTarget struct {
	host          string
	standaloneKey string
	nodeInterface checks.NodeInterfaceFunc
	endpoint      checks.EndpointFunc
}

func StaticPreflightStandaloneKeys(initializer *providerinitializer.SSHProviderInitializer, additional []string) []string {
	targets := staticHostTargets(initializer, additional)
	keys := make([]string, 0, len(targets))

	for _, target := range targets {
		if target.standaloneKey != "" {
			keys = append(keys, target.standaloneKey)
		}
	}

	return keys
}

func staticMasterHosts(initializer *providerinitializer.SSHProviderInitializer, additional []string) []string {
	if initializer == nil || initializer.GetConfig() == nil {
		return checks.CollectUniqueHosts(nil, additional)
	}

	return checks.CollectUniqueHosts(initializer.GetConfig().Hosts, additional)
}

func staticHostTargets(initializer *providerinitializer.SSHProviderInitializer, additional []string) []staticHostTarget {
	hosts := staticMasterHosts(initializer, additional)
	if len(hosts) <= 1 {
		return nil
	}

	var cfg *sshconfig.ConnectionConfig
	if initializer != nil {
		cfg = initializer.GetConfig()
	}

	pinnedToFirst := cfg != nil && len(cfg.Hosts) == 1 && strings.TrimSpace(cfg.Hosts[0].Host) == hosts[0]
	targets := make([]staticHostTarget, 0, len(hosts))

	for i, host := range hosts {
		var (
			resolve       checks.NodeInterfaceFunc
			standaloneKey string
		)

		if i == 0 && pinnedToFirst {
			resolve = nodeInterfaceResolver(initializer)
		} else {
			h := host
			standaloneKey = staticPreflightStandaloneKeyPrefix + h
			key := standaloneKey
			resolve = func(ctx context.Context) (libcon.Interface, error) {
				return checks.ResolveStandaloneNodeInterface(ctx, initializer, key, h)
			}
		}

		targets = append(targets, staticHostTarget{
			host:          host,
			standaloneKey: standaloneKey,
			nodeInterface: resolve,
			endpoint:      checks.EndpointOfHost(cfg, host),
		})
	}

	return targets
}

type hostCheckFailure struct {
	host string
	err  error
}

type hostCheckWarning struct {
	host   string
	reason string
}

func forAllStaticHosts(
	base preflight.Check,
	targets []staticHostTarget,
	buildCheck func(targetIdx int, target staticHostTarget) preflight.Check,
) preflight.Check {
	perHostTimeout := base.Timeout
	if perHostTimeout <= 0 {
		perHostTimeout = preflight.DefaultPreflightCheckTimeout
	}

	totalTimeout := min(perHostTimeout*time.Duration(len(targets)), maxMultiHostCheckTimeout)
	base.Timeout = totalTimeout

	// Remember targets that already succeeded so transient retries on one host do not rerun healthy hosts.
	passedTargets := make(map[string]bool, len(targets))

	base.Run = func(ctx context.Context) (string, error) {
		var (
			passedCount int
			naReasons   []string
			warnings    []hostCheckWarning
			failures    []hostCheckFailure
		)

		for i, target := range targets {
			if passedTargets[target.host] {
				passedCount++
				continue
			}

			targetCtx, cancel := context.WithTimeout(ctx, perHostTimeout)
			check := buildCheck(i, target)
			_, err := check.Run(targetCtx)
			cancel()

			switch {
			case err == nil:
				passedTargets[target.host] = true
				passedCount++
			case errors.Is(err, preflight.ErrNotApplicable):
				naReasons = append(naReasons, strings.TrimPrefix(err.Error(), "not applicable: "))
			case errors.Is(err, preflight.ErrWarning):
				warnings = append(warnings, hostCheckWarning{host: target.host, reason: err.Error()})
			default:
				failures = append(failures, hostCheckFailure{host: target.host, err: err})
			}
		}

		if len(failures) > 0 {
			return "", aggregateHostFailures(base.Name, len(targets), failures)
		}

		if len(warnings) > 0 {
			return "", aggregateHostWarnings(warnings)
		}

		if len(naReasons) == len(targets) {
			return "", preflight.NotApplicable("%s", naReasons[0])
		}

		if len(naReasons) > 0 {
			return fmt.Sprintf("passed on %d/%d hosts (%d not applicable)", passedCount, len(targets), len(naReasons)), nil
		}

		return fmt.Sprintf("passed on all %d hosts", len(targets)), nil
	}

	return base
}

func unwrapPermanent(err error) error {
	for {
		var perm *backoff.PermanentError
		if !errors.As(err, &perm) || perm.Err == nil {
			return err
		}

		err = perm.Err
	}
}

func aggregateHostFailures(name preflight.CheckName, totalHosts int, failures []hostCheckFailure) error {
	if len(failures) == 1 {
		return failures[0].err
	}

	observed := make([]string, 0, len(failures))
	fixes := make([]string, 0, len(failures))
	seenFixes := make(map[string]struct{}, len(failures))
	causes := make([]error, 0, len(failures))
	allPermanent := true
	anyStopsPhase := false

	for _, item := range failures {
		var perm *backoff.PermanentError
		if !errors.As(item.err, &perm) {
			allPermanent = false
		}

		// Strip inner PermanentError wrappers so Failure.Unwrap + errors.As in preflight's retry loop
		// does not treat a mixed permanent+transient failure as permanently non-retryable.
		causes = append(causes, unwrapPermanent(item.err))

		var pf *preflight.Failure
		if errors.As(item.err, &pf) {
			if pf.StopsPhase {
				anyStopsPhase = true
			}

			msg := strings.TrimSpace(pf.Observed)
			if msg == "" {
				msg = pf.Error()
			}

			observed = append(observed, fmt.Sprintf("%s: %s", item.host, msg))

			if fix := strings.TrimSpace(pf.Fix); fix != "" {
				if _, ok := seenFixes[fix]; !ok {
					seenFixes[fix] = struct{}{}
					fixes = append(fixes, fix)
				}
			}
		} else {
			observed = append(observed, fmt.Sprintf("%s: %s", item.host, item.err.Error()))
		}
	}

	combined := &preflight.Failure{
		Checked:    fmt.Sprintf("%s on %d static master hosts", name, totalHosts),
		Observed:   "- " + strings.Join(observed, "\n- "),
		Expected:   "every static master host passes the check",
		Fix:        strings.Join(fixes, "\n"),
		Err:        errors.Join(causes...),
		StopsPhase: anyStopsPhase,
	}

	if allPermanent {
		return preflight.Permanent(combined)
	}

	return combined
}

func aggregateHostWarnings(warnings []hostCheckWarning) error {
	parts := make([]string, 0, len(warnings))
	for _, w := range warnings {
		if strings.Contains(w.reason, w.host) {
			parts = append(parts, w.reason)
			continue
		}

		parts = append(parts, fmt.Sprintf("%s: %s", w.host, w.reason))
	}

	return preflight.Warning("%s", strings.Join(parts, "; "))
}

func multiHostNodeHostnameCheck(base preflight.Check, targets []staticHostTarget) preflight.Check {
	perHostTimeout := base.Timeout
	if perHostTimeout <= 0 {
		perHostTimeout = preflight.DefaultPreflightCheckTimeout
	}

	base.Timeout = min(perHostTimeout*time.Duration(len(targets)), maxMultiHostCheckTimeout)

	base.Run = func(ctx context.Context) (string, error) {
		var failures []hostCheckFailure

		hostsByHostname := make(map[string][]string, len(targets))

		for _, target := range targets {
			targetCtx, cancel := context.WithTimeout(ctx, perHostTimeout)
			hostLabel, hostname, err := checks.ReadValidNodeHostname(targetCtx, target.nodeInterface)
			cancel()

			if err != nil {
				failures = append(failures, hostCheckFailure{host: target.host, err: err})
				continue
			}

			hostsByHostname[hostname] = append(hostsByHostname[hostname], hostLabel)
		}

		if len(failures) > 0 {
			return "", aggregateHostFailures(base.Name, len(targets), failures)
		}

		var collisions []string

		for _, hostname := range slices.Sorted(maps.Keys(hostsByHostname)) {
			hosts := hostsByHostname[hostname]
			if len(hosts) > 1 {
				collisions = append(collisions, fmt.Sprintf("%q reported by %s", hostname, strings.Join(hosts, ", ")))
			}
		}

		if len(collisions) > 0 {
			return "", preflight.Permanent(&preflight.Failure{
				Checked:  fmt.Sprintf("unique hostnames across %d static master hosts", len(targets)),
				Observed: "duplicate hostnames found: " + strings.Join(collisions, "; "),
				Expected: "every master node reports a unique hostname",
				Fix:      "set a distinct hostname on each master node before bootstrapping (hostnamectl set-hostname <name>)",
			})
		}

		return fmt.Sprintf("all %d static master hosts have valid unique hostnames", len(targets)), nil
	}

	return base
}
