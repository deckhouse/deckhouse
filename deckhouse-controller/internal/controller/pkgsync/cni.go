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

package pkgsync

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1beta1"
	"github.com/deckhouse/deckhouse/pkg/log"
)

const (
	// cniSecretNamespace is the namespace of the secret the installer writes the CNI choice to.
	cniSecretNamespace = "kube-system"
	// cniSecretName is the secret the installer writes the CNI choice to.
	cniSecretName = "d8-cni-configuration"
	// cniSourcePriorityAnnotation is set by the CNI hooks once they hand the priority over to the config.
	cniSourcePriorityAnnotation = "network.deckhouse.io/cni-configuration-source-priority"
	// cniSourcePriorityModuleConfig is the annotation value that gives the config the priority.
	cniSourcePriorityModuleConfig = "ModuleConfig"

	// cniCilium is the cilium CNI as the secret names it.
	cniCilium = "cilium"
	// cniFlannel is the flannel CNI as the secret names it.
	cniFlannel = "flannel"
	// cniSimpleBridge is the simple-bridge CNI as the secret names it.
	cniSimpleBridge = "simple-bridge"
)

// ciliumSecretConfig is the cilium key of the CNI secret.
type ciliumSecretConfig struct {
	Mode           string `json:"mode,omitempty"`
	MasqueradeMode string `json:"masqueradeMode,omitempty"`
}

// flannelSecretConfig is the flannel key of the CNI secret.
type flannelSecretConfig struct {
	PodNetworkMode string `json:"podNetworkMode,omitempty"`
}

// getCNISecret reads the CNI secret; none when the cluster carries none.
func (s *syncer) getCNISecret(ctx context.Context) (*corev1.Secret, error) {
	secret := new(corev1.Secret)
	if err := s.reader.Get(ctx, client.ObjectKey{Namespace: cniSecretNamespace, Name: cniSecretName}, secret); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}

		return nil, fmt.Errorf("get the CNI secret: %w", err)
	}

	return secret, nil
}

// isCNIModule reports whether enable_cni considers this module when choosing the cluster CNI.
func isCNIModule(name string) bool {
	return name == "cni-"+cniCilium || name == "cni-"+cniFlannel || name == "cni-"+cniSimpleBridge
}

// hasExplicitCNI checks the source of each CNI's enabled flag before migration changes any modules.
func hasExplicitCNI(modules []v1beta1.Module, configs map[string]*v1alpha1.ModuleConfig) bool {
	for i := range modules {
		module := &modules[i]
		if !isCNIModule(module.Name) || !module.DeletionTimestamp.IsZero() {
			continue
		}

		enabled := module.Spec.Enabled
		if config := configs[module.Name]; config != nil && !isMigrated(config) {
			enabled = config.Spec.Enabled
		}

		if ptr.Deref(enabled, false) {
			return true
		}
	}

	return false
}

// cniConfigHasPriority follows check_cni_configuration on an already bootstrapped cluster.
func cniConfigHasPriority(config *v1alpha1.ModuleConfig, secret *corev1.Secret) bool {
	if priority, ok := secret.Annotations[cniSourcePriorityAnnotation]; ok {
		return priority == cniSourcePriorityModuleConfig
	}

	return secret.CreationTimestamp.After(config.CreationTimestamp.Add(10 * time.Minute))
}

// applyCNISecret imports the selected CNI's settings and only enables it if no CNI was explicitly selected.
func (s *syncer) applyCNISecret(module *v1beta1.Module, config *v1alpha1.ModuleConfig, secret *corev1.Secret, cniEnabled bool) {
	if secret == nil {
		return
	}

	cni := string(secret.Data["cni"])
	if module.Name != "cni-"+cni || !isCNIModule(module.Name) {
		return
	}

	configPriority := cniConfigHasPriority(config, secret)
	settings := module.Spec.Settings.GetMap()
	if err := s.mergeCNISettings(cni, secret, settings, configPriority); err != nil {
		s.logger.Warn("the CNI secret is unreadable, skip it", log.Err(err))
		return
	}

	module.Spec.Settings = v1alpha1.MakeMappedFields(settings)
	if module.Spec.Enabled == nil && !cniEnabled {
		module.Spec.Enabled = ptr.To(true)
	}

	s.logger.Info("CNI secret carried into its module", slog.String("name", module.Name), slog.Bool("config_priority", configPriority))
}

// mergeCNISettings resolves the CNI hook settings before the module is mirrored back to its config.
func (s *syncer) mergeCNISettings(cni string, secret *corev1.Secret, settings map[string]any, configPriority bool) error {
	switch cni {
	case cniCilium:
		config := new(ciliumSecretConfig)
		if err := unmarshalSecretKey(secret, cniCilium, config); err != nil {
			return err
		}

		if *config == (ciliumSecretConfig{}) {
			return nil
		}

		mode := config.Mode
		if configPriority {
			mode = resolveCiliumMode(settings, mode)
		}

		switch mode {
		case "VXLAN":
			settings["tunnelMode"] = "VXLAN"
		case "Direct":
			settings["tunnelMode"] = "Disabled"
			settings["createNodeRoutes"] = false
		case "DirectWithNodeRoutes":
			settings["tunnelMode"] = "Disabled"
			settings["createNodeRoutes"] = true
		default:
			s.logger.Warn("unknown cilium mode in the CNI secret, skip it", slog.String("mode", config.Mode))
		}

		if configPriority && settings["masqueradeMode"] != nil {
			return nil
		}

		switch config.MasqueradeMode {
		case "Netfilter", "BPF":
			settings["masqueradeMode"] = config.MasqueradeMode
		case "":
			settings["masqueradeMode"] = "BPF"
		default:
			s.logger.Warn("unknown cilium masqueradeMode in the CNI secret, skip it", slog.String("masquerade_mode", config.MasqueradeMode))
		}

	case cniFlannel:
		config := new(flannelSecretConfig)
		if err := unmarshalSecretKey(secret, cniFlannel, config); err != nil {
			return err
		}

		if configPriority && settings["podNetworkMode"] != nil {
			return nil
		}

		switch config.PodNetworkMode {
		case "":
		case "host-gw":
			settings["podNetworkMode"] = "HostGW"
		case "vxlan":
			settings["podNetworkMode"] = "VXLAN"
		default:
			s.logger.Warn("unknown flannel podNetworkMode in the CNI secret, skip it", slog.String("pod_network_mode", config.PodNetworkMode))
		}
	}

	return nil
}

// resolveCiliumMode preserves the legacy hook behavior: false alone cannot clear routes inherited from the secret.
func resolveCiliumMode(settings map[string]any, secretMode string) string {
	if settings["tunnelMode"] == "VXLAN" {
		return "VXLAN"
	}

	routes := settings["createNodeRoutes"]
	if routes == true || (routes == nil && secretMode == "DirectWithNodeRoutes") {
		return "DirectWithNodeRoutes"
	}

	if settings["tunnelMode"] == "Disabled" {
		return "Direct"
	}

	return secretMode
}

// unmarshalSecretKey decodes the JSON under the key of the secret into out; an absent key leaves out as is.
func unmarshalSecretKey(secret *corev1.Secret, key string, out any) error {
	raw, ok := secret.Data[key]
	if !ok {
		return nil
	}

	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("unmarshal the '%s' key: %w", key, err)
	}

	return nil
}
