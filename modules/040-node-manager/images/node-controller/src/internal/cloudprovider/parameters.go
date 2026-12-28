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

package cloudprovider

import (
	"fmt"
	"strings"
	"time"

	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/yaml"
)

type mcmParameters struct {
	MachineSafetyOrphanVMsPeriod    string            `json:"machineSafetyOrphanVMsPeriod"`
	MachineCreationTimeoutOverrides map[string]string `json:"machineCreationTimeoutOverrides"`
}

func validateProviderParameters(parameters *corev1.Secret, hasMCM bool) (mcmParameters, error, error) {
	var params mcmParameters
	if parameters == nil {
		return params, nil, nil
	}

	mountsErr := validateCloudConfigMounts(parameters)
	if !hasMCM {
		return params, mountsErr, nil
	}

	raw, ok := parameters.Data[v1alpha1.SecretKeyMCMParams]
	if !ok {
		return params, mountsErr, nil
	}

	if err := yaml.Unmarshal(raw, &params); err != nil {
		return params, mountsErr, WithReason(v1alpha1.ReasonInvalidConfiguration, fmt.Errorf("decode mcmParams: %w", err))
	}

	if err := validateDuration("machineSafetyOrphanVMsPeriod", params.MachineSafetyOrphanVMsPeriod); err != nil {
		return params, mountsErr, err
	}

	for name, rawDuration := range params.MachineCreationTimeoutOverrides {
		if err := validateDuration("machineCreationTimeoutOverrides."+name, rawDuration); err != nil {
			return params, mountsErr, err
		}
	}

	return params, mountsErr, nil
}

func validateCloudConfigMounts(parameters *corev1.Secret) error {
	raw, ok := parameters.Data[v1alpha1.SecretKeyCloudConfigMounts]
	if !ok {
		return nil
	}

	var mounts []string
	if err := yaml.Unmarshal(raw, &mounts); err != nil || mounts == nil {
		return WithReason(v1alpha1.ReasonInvalidConfiguration, fmt.Errorf("cloudConfigMounts must be a YAML list"))
	}

	for _, mount := range mounts {
		if strings.TrimSpace(mount) == "" {
			return WithReason(v1alpha1.ReasonInvalidConfiguration, fmt.Errorf("cloudConfigMounts contains an empty mount"))
		}
	}

	return nil
}

func validateDuration(name, raw string) error {
	if raw == "" {
		return nil
	}

	duration, err := time.ParseDuration(raw)
	if err != nil || duration <= 0 {
		return WithReason(v1alpha1.ReasonInvalidConfiguration, fmt.Errorf("mcmParams %s must be a positive duration", name))
	}

	return nil
}
