/*
Copyright 2024 Flant JSC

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

package requirements

import (
	"errors"
	"fmt"
	"strings"

	"github.com/Masterminds/semver/v3"

	"github.com/deckhouse/deckhouse/go_lib/dependency/requirements"
	"github.com/deckhouse/deckhouse/modules/021-cni-cilium/hooks"
)

func init() {
	requirements.RegisterCheck("nodesMinimalLinuxKernelVersion", checkMinimalKernelVersionFunc)
	requirements.RegisterCheck("cniConfigurationSettled", checkCNIConfigurationSettledFunc)
	requirements.RegisterCheck("ciliumReadyForUpgradeTo", checkCiliumReadyForUpgradeToFunc)
}

var (
	// Cilium agent 1.19 and later crashes on CNP/CCNP with non-empty fromRequires/toRequires.
	ciliumRequiresFieldsRemovedVersion = semver.MustParse("1.19")
	// Cilium 1.20 and later removes Kafka and proxylib L7 policy support (rules.kafka, rules.l7proto, rules.l7).
	ciliumRemovedL7RulesVersion = semver.MustParse("1.20")
	// Older releases require 5.8 and must remain installable before node discovery.
	kernelVersionRequiringSnapshot = semver.MustParse("5.10.0")
)

const maxReportedPoliciesInRequirement = 10

func checkCiliumReadyForUpgradeToFunc(requirementValue string, getter requirements.ValueGetter) (bool, error) {
	if requirementValue == "" {
		return true, nil
	}

	targetVersion, err := semver.NewVersion(requirementValue)
	if err != nil {
		return false, fmt.Errorf("unable to parse target Cilium version (%s): %w", requirementValue, err)
	}

	if targetVersion.LessThan(ciliumRequiresFieldsRemovedVersion) {
		return true, nil
	}

	checkRemovedL7 := !targetVersion.LessThan(ciliumRemovedL7RulesVersion)

	rawState, found := getter.Get(hooks.DeprecatedPoliciesRequirementKey)
	if !found {
		if !checkRemovedL7 {
			return true, nil
		}
		// Fail closed for Cilium 1.20+ when cni-cilium is enabled (CheckRequirement skips this function
		// when the module is disabled) and the policy discovery hook has not published its snapshot yet.
		return false, errors.New("cni-cilium has not checked CiliumNetworkPolicy/CiliumClusterwideNetworkPolicy objects yet; check the module state (d8 k get module cni-cilium)")
	}

	state, ok := rawState.(hooks.DeprecatedPoliciesState)
	if !ok {
		return false, fmt.Errorf("invalid type for deprecated Cilium policies state: %T", rawState)
	}

	var problems []string

	if state.RequiresCount > 0 {
		problems = append(problems, fmt.Sprintf(
			"%d CiliumNetworkPolicy/CiliumClusterwideNetworkPolicy objects use the fromRequires or toRequires fields, which are not supported by Cilium %s; see ClusterAlerts for details",
			state.RequiresCount, requirementValue,
		))
	}

	if checkRemovedL7 && len(state.RemovedL7) > 0 {
		problems = append(problems, fmt.Sprintf(
			"%d CiliumNetworkPolicy/CiliumClusterwideNetworkPolicy objects use Kafka or proxylib L7 rules (rules.kafka, rules.l7proto, or rules.l7), which are not supported by Cilium %s: %s; see ClusterAlerts for details",
			len(state.RemovedL7), requirementValue, formatPolicyList(state.RemovedL7),
		))
	}

	if len(problems) > 0 {
		return false, errors.New(strings.Join(problems, "; "))
	}

	return true, nil
}

func formatPolicyList(policies []string) string {
	if len(policies) <= maxReportedPoliciesInRequirement {
		return strings.Join(policies, ", ")
	}
	return fmt.Sprintf("%s, and %d more", strings.Join(policies[:maxReportedPoliciesInRequirement], ", "), len(policies)-maxReportedPoliciesInRequirement)
}

func checkCNIConfigurationSettledFunc(_ string, getter requirements.ValueGetter) (bool, error) {
	rawValue, found := getter.Get("cniConfigurationSettled")
	if !found {
		return true, nil
	}

	if status, ok := rawValue.(string); ok && status == "false" {
		return false, errors.New(
			"a problem has been found in the CNI configuration; see ClusterAlerts for details",
		)
	}

	return true, nil
}

func checkMinimalKernelVersionFunc(requirementValue string, getter requirements.ValueGetter) (bool, error) {
	if requirementValue == "" {
		return true, nil
	}

	requiredSemver, err := parseKernelSemver(requirementValue)
	if err != nil {
		return false, fmt.Errorf("unable to parse required minimal Linux kernel version (%s): %w", requirementValue, err)
	}

	raw, found := getter.Get(hooks.KernelVersionsRequirementKey)
	state, ok := raw.(hooks.KernelVersionsState)
	if found && !ok {
		return false, fmt.Errorf("invalid type for Cilium kernel versions: %T", raw)
	}

	// A known incompatible node blocks every target, even during discovery.
	if state.Minimum != "" {
		current, err := hooks.ParseKernelVersion(state.Minimum)
		if err != nil {
			return false, fmt.Errorf("unable to parse current minimal Linux kernel version (%s): %w", state.Minimum, err)
		}
		if current.LessThan(requiredSemver) {
			return false, fmt.Errorf(
				"the current Linux kernel version on cluster nodes (%s) is lower than required version for the module (%s). For more information, please see the `clusteralerts` and the output of `kubectl get nodes -o wide`",
				current, requiredSemver,
			)
		}
	}

	if (!state.Complete || state.Minimum == "") && !requiredSemver.LessThan(kernelVersionRequiringSnapshot) {
		return false, fmt.Errorf("cni-cilium cannot verify that all Linux nodes run kernel %s or later. Check node versions with `d8 k get nodes -o wide`", requiredSemver)
	}

	return true, nil
}

func parseKernelSemver(version string) (*semver.Version, error) {
	base := strings.SplitN(version, "-", 2)[0]
	return semver.NewVersion(base)
}
