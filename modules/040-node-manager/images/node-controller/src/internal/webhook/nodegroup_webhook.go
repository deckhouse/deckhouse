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

// Package webhook contains the NodeGroup webhook implementation.
// This is a reimplementation of the bash validation hook:
// - modules/040-node-manager/hooks/node_group
//
// NOTE: This webhook only validates things that CRD OpenAPI schema cannot validate:
// - Cross-field logic (minPerZone vs maxPerZone)
// - Cluster state dependent checks (zones, endpoints, nodes)
// - Immutability on UPDATE
// - Cross-resource validation (ModuleConfig)
//
// The following validations are handled by CRD and NOT duplicated here:
// - Name format (pattern), name length (maxLength)
// - nodeType enum values
// - CloudEphemeral requires cloudInstances (oneOf)
// - Static must not have cloudInstances (oneOf)
// - cloudInstances requires classReference (required)
// - CRI type enum values
package webhook

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"regexp"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/webhook"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	v1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
	"github.com/deckhouse/node-controller/internal/cloudprovider"
	"github.com/deckhouse/node-controller/internal/clusterprefix"
	nodecommon "github.com/deckhouse/node-controller/internal/common"
	"github.com/deckhouse/node-controller/internal/controller/nodegroup/derived_status"
	"github.com/deckhouse/node-controller/internal/network"
)

var webhookLog = logf.Log.WithName("nodegroup-webhook")

// NodeGroupValidator handles validation for NodeGroup resources.
// It has access to cluster state via Client.
type NodeGroupValidator struct {
	Client  client.Client
	decoder admission.Decoder
}

// SetupWithManager registers the webhooks with the manager.
func SetupWithManager(mgr ctrl.Manager) error {
	hookServer := mgr.GetWebhookServer()
	decoder := admission.NewDecoder(mgr.GetScheme())

	// Validating webhook
	hookServer.Register("/validate-deckhouse-io-v1-nodegroup", &webhook.Admission{
		Handler: &NodeGroupValidator{
			Client:  mgr.GetClient(),
			decoder: decoder,
		},
	})

	// Migrated shell webhooks (modules/040-node-manager/webhooks/validating). The uniqueness
	// checks list live via the APIReader: an informer-backed read could miss a just-created
	// object and let a conflicting one through, and these writes are rare enough that live
	// LISTs cost nothing.
	hookServer.Register("/validate-deckhouse-io-v1-nodeuser", &webhook.Admission{
		Handler: &NodeUserValidator{Reader: mgr.GetAPIReader()},
	})
	hookServer.Register("/validate-deckhouse-io-v1alpha1-staticinstance", &webhook.Admission{
		Handler: &StaticInstanceValidator{Reader: mgr.GetAPIReader()},
	})
	hookServer.Register("/validate-instanceclass-delete", &webhook.Admission{
		Handler: &InstanceClassDeleteValidator{},
	})
	// Validating webhook refusing a static pod no node could run.
	hookServer.Register("/validate-deckhouse-io-v1alpha1-nodestaticpodrequest", &webhook.Admission{
		Handler: &NodeStaticPodRequestValidator{decoder: decoder},
	})

	hookServer.Register("/validate-deckhouse-io-v1alpha1-nodegroupoperation", &webhook.Admission{
		Handler: &nodeGroupOperationValidator{apiReader: mgr.GetAPIReader(), decoder: decoder},
	})

	// Unified conversion webhook (NodeGroup + Instance) with cluster state access.
	hookServer.Register("/convert", &ConversionHandler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
	})

	return nil
}

// Handle implements admission.Handler for validation.
func (w *NodeGroupValidator) Handle(ctx context.Context, req admission.Request) admission.Response {
	webhookLog.Info("validating nodegroup", "name", req.Name, "operation", req.Operation)

	ng := &v1.NodeGroup{}
	if err := w.decoder.Decode(req, ng); err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}

	var oldNG *v1.NodeGroup
	if req.Operation == "UPDATE" {
		oldNG = &v1.NodeGroup{}
		if err := w.decoder.DecodeRaw(req.OldObject, oldNG); err != nil {
			return admission.Errored(http.StatusBadRequest, err)
		}
	}

	// Load cluster config - required for validation
	clusterConfig, err := w.loadClusterConfig(ctx)
	if err != nil {
		webhookLog.Error(err, "failed to load cluster config")
		return admission.Errored(http.StatusInternalServerError, fmt.Errorf("failed to load cluster config: %w", err))
	}

	var warnings []string

	if req.Operation == "CREATE" && clusterConfig.ClusterType == "Cloud" {
		// Dynamic node name is <clusterPrefix>-<nodeGroupName>-<hashes>
		// Label value must be <= 63 characters, hashes = 21 chars
		maxAllowed := 63 - clusterConfig.ClusterPrefixLen - 1 - 21
		if len(ng.Name) > maxAllowed {
			return admission.Denied(fmt.Sprintf(
				"it is forbidden for this cluster to set (cluster prefix + node group name) longer than 42 symbols; "+
					"max nodegroup name length for this cluster is %d", maxAllowed))
		}
	}

	if req.Operation == "UPDATE" && oldNG != nil {
		if oldNG.Spec.NodeType != ng.Spec.NodeType {
			return admission.Denied(".spec.nodeType field is immutable")
		}
		// Unset and GenericOS are the same and may still become DeckhouseEngine; leaving
		// DeckhouseEngine re-creates every machine. Mirrors the systemType rule in
		// modules/040-node-manager/crds/node_group.yaml.
		if v1.IsDeckhouseEngine(oldNG.Spec.SystemType) && !v1.IsDeckhouseEngine(ng.Spec.SystemType) {
			return admission.Denied(".spec.systemType DeckhouseEngine cannot be changed or removed")
		}
	}

	// Checked on CREATE as well as UPDATE: recreating a deleted group under
	// the same name with systemType: DeckhouseEngine arrives as a CREATE and would
	// otherwise adopt the old, still-labelled bashible nodes unchecked.
	if becomingImmutable(req, ng, oldNG) {
		fromOtherVersion := req.RequestKind != nil && req.RequestKind.Version != v1.GroupVersion.Version
		if fromOtherVersion && ng.Spec.NodeType == v1.NodeTypeCloudStatic {
			return admission.Denied("systemType DeckhouseEngine is not supported for nodeType CloudStatic")
		}

		engineMessage, err := w.validateImmutableEngine(ctx, ng)
		if err != nil {
			webhookLog.Error(err, "failed to resolve the engine of a DeckhouseEngine NodeGroup")
			return admission.Errored(http.StatusInternalServerError, err)
		}
		if engineMessage != "" {
			return admission.Denied(engineMessage)
		}

		bashibleNodes, err := w.getBashibleNodes(ctx, ng.Name)
		if err != nil {
			webhookLog.Error(err, "failed to list the group's bashible nodes")
			return admission.Errored(http.StatusInternalServerError, fmt.Errorf("list bashible nodes of %s: %w", ng.Name, err))
		}
		if len(bashibleNodes) > 0 {
			return admission.Denied(fmt.Sprintf(
				"it is forbidden to set .spec.systemType to %q on a NodeGroup whose nodes are already configured by bashible: %s. "+
					"To change it, create a NodeGroup under a different name",
				v1.SystemTypeDeckhouseEngine, strings.Join(bashibleNodes, " ")))
		}
	}

	if providerTypeMessage, err := w.validateProviderType(ctx, ng, oldNG); err != nil {
		webhookLog.Error(err, "failed to validate providerType")
		return admission.Errored(http.StatusInternalServerError, err)
	} else if providerTypeMessage != "" {
		return admission.Denied(providerTypeMessage)
	}

	if ng.Spec.CloudInstances != nil {
		if ng.Spec.CloudInstances.MaxPerZone < ng.Spec.CloudInstances.MinPerZone {
			return admission.Denied("it is forbidden to set maxPerZone lower than minPerZone for NodeGroup")
		}
	}

	validationMessage, err := w.validateInstanceClassKind(ctx, ng, oldNG)
	if err != nil {
		webhookLog.Error(err, "failed to validate InstanceClass kind")
		return admission.Errored(http.StatusInternalServerError, err)
	}
	if validationMessage != "" {
		return admission.Denied(validationMessage)
	}

	if ng.Spec.Kubelet != nil && ng.Spec.Kubelet.MaxPods != nil {
		maxPods := *ng.Spec.Kubelet.MaxPods
		prefix := clusterConfig.PodSubnetNodeCIDRPrefix
		if prefix == 0 {
			prefix = 24
		}
		availableIPs := (1 << (32 - prefix)) - 3
		// Every pod can use two IPs (one in terminating + one in starting phase)
		if 2*int(maxPods) > availableIPs {
			warnings = append(warnings, fmt.Sprintf(
				".spec.kubelet.maxPods (%d) is too high: may lead to IP exhaustion", maxPods))
		}
	}

	// Zones validation - check zones against provider discovery data if available
	// providerConfig can exist in both Cloud and Static clusters
	if ng.Spec.CloudInstances != nil && len(ng.Spec.CloudInstances.Zones) > 0 {
		providerConfig, err := w.loadProviderClusterConfig(ctx)
		if err != nil {
			webhookLog.Error(err, "failed to load provider cluster config")
			return admission.Errored(http.StatusInternalServerError, fmt.Errorf("failed to load provider cluster config: %w", err))
		}
		if len(providerConfig.Zones) > 0 {
			allowedZones := make(map[string]bool)
			for _, z := range providerConfig.Zones {
				allowedZones[z] = true
			}
			for _, zone := range ng.Spec.CloudInstances.Zones {
				if !allowedZones[zone] {
					return admission.Denied(fmt.Sprintf("unknown zone %q", zone))
				}
			}
		}
	}

	if ng.Spec.CRI != nil && ng.Spec.CRI.Type == v1.CRITypeDocker {
		return admission.Denied("it is forbidden to set cri type to Docker")
	}

	if nodecommon.IsCSEEdition() && ng.Spec.CRI != nil && ng.Spec.CRI.Type == v1.CRITypeContainerd {
		return admission.Denied("CRI Containerd (containerd v1) is not supported in the CSE edition, use ContainerdV2")
	}

	if ng.Spec.CRI != nil {
		if ng.Spec.CRI.Containerd != nil && ng.Spec.CRI.Type != "" && ng.Spec.CRI.Type != v1.CRITypeContainerd {
			return admission.Denied("it is forbidden to set .spec.cri.containerd without .spec.cri.type=\"Containerd\"")
		}
		if ng.Spec.CRI.ContainerdV2 != nil && ng.Spec.CRI.Type != "" && ng.Spec.CRI.Type != v1.CRITypeContainerdV2 {
			return admission.Denied("it is forbidden to set .spec.cri.containerdV2 without .spec.cri.type=\"ContainerdV2\"")
		}
		if ng.Spec.CRI.Docker != nil && ng.Spec.CRI.Type != "" && ng.Spec.CRI.Type != v1.CRITypeDocker {
			return admission.Denied("it is forbidden to set .spec.cri.docker without .spec.cri.type=\"Docker\"")
		}
	}

	if req.Operation == "UPDATE" && ng.Name == "master" && oldNG != nil {
		oldCRIType := getCRIType(oldNG, clusterConfig.DefaultCRI)
		newCRIType := getCRIType(ng, clusterConfig.DefaultCRI)
		if oldCRIType != newCRIType {
			endpointsCount, err := w.getKubernetesEndpointsCount(ctx)
			if err != nil {
				webhookLog.Error(err, "failed to get kubernetes endpoints count")
				return admission.Errored(http.StatusInternalServerError, fmt.Errorf("failed to get kubernetes endpoints: %w", err))
			}
			if endpointsCount < 3 {
				warnings = append(warnings,
					"it is disruptive to change cri.type in master node group for cluster with apiserver endpoints < 3")
			}
		}
	}

	if ng.Spec.NodeTemplate != nil && len(ng.Spec.NodeTemplate.Taints) > 0 {
		customKeys, err := w.loadCustomTolerationKeys(ctx)
		if err != nil {
			webhookLog.Error(err, "failed to load custom toleration keys")
			return admission.Errored(http.StatusInternalServerError, fmt.Errorf("failed to load custom toleration keys: %w", err))
		}
		standardTaints := map[string]bool{
			"dedicated":                             true,
			"dedicated.deckhouse.io":                true,
			"node-role.kubernetes.io/control-plane": true,
			"node-role.kubernetes.io/master":        true,
			"node.deckhouse.io/etcd-arbiter":        true,
		}
		customKeysSet := make(map[string]bool)
		for _, k := range customKeys {
			customKeysSet[k] = true
		}

		var missingTaints []string
		for _, taint := range ng.Spec.NodeTemplate.Taints {
			if standardTaints[taint.Key] {
				continue
			}
			if !customKeysSet[taint.Key] {
				missingTaints = append(missingTaints, taint.Key)
			}
		}
		if len(missingTaints) > 0 {
			return admission.Denied(fmt.Sprintf(
				"it is forbidden to create a NodeGroup resource with taints not specified in ModuleConfig \"global\" "+
					"in the array .spec.settings.modules.placement.customTolerationKeys, add: %s to customTolerationKeys",
				strings.Join(missingTaints, ", ")))
		}
	}

	if ng.Spec.Disruptions != nil && ng.Spec.Disruptions.ApprovalMode == v1.DisruptionApprovalModeRollingUpdate {
		if ng.Spec.NodeType != v1.NodeTypeCloudEphemeral {
			return admission.Denied(
				"it is forbidden to set .spec.disruptions.approvalMode to \"RollingUpdate\" when spec.nodeType is not \"CloudEphemeral\"")
		}
	}

	if req.Operation == "UPDATE" && oldNG != nil {
		if ng.Spec.NodeType == v1.NodeTypeStatic || ng.Spec.NodeType == v1.NodeTypeCloudStatic {
			if err := validateLabelSelectorImmutability(oldNG, ng); err != nil {
				return admission.Denied(err.Error())
			}
		}
	}

	if ng.Spec.NodeTemplate != nil && len(ng.Spec.NodeTemplate.Taints) > 0 {
		seen := make(map[string]bool)
		for _, taint := range ng.Spec.NodeTemplate.Taints {
			key := fmt.Sprintf("%s:%s", taint.Key, taint.Effect)
			if seen[key] {
				return admission.Denied(".spec.nodeTemplate.taints must contain only one taint with the same key and effect")
			}
			seen[key] = true
		}
	}

	if err := validateTopologyManager(ng.Spec.Kubelet); err != nil {
		return admission.Denied(err.Error())
	}
	var oldKubelet *v1.KubeletSpec
	if oldNG != nil {
		oldKubelet = oldNG.Spec.Kubelet
	}
	warnings = append(warnings, topologyManagerWarnings(oldKubelet, ng.Spec.Kubelet, req.Operation == "UPDATE")...)
	warnings = append(warnings, topologyManagerDeprecationWarnings(ng.Name, ng.Spec.Kubelet)...)

	if ng.Spec.Fencing != nil && ng.Spec.Fencing.Mode == v1.FencingModeWatchdog {
		warnings = append(warnings, ".spec.fencing.mode Watchdog is deprecated and works as Slow, choose Normal, Slow or Critical (Critical is available only in the commercial editions)")
	}

	if req.Operation == "UPDATE" && oldNG != nil {
		oldCRIType := getCRIType(oldNG, clusterConfig.DefaultCRI)
		newCRIType := getCRIType(ng, clusterConfig.DefaultCRI)
		if oldCRIType != newCRIType {
			customNodes, err := w.getNodesWithCustomContainerd(ctx, ng.Name)
			if err != nil {
				webhookLog.Error(err, "failed to get nodes with custom containerd")
				return admission.Errored(http.StatusInternalServerError, fmt.Errorf("failed to get nodes with custom containerd: %w", err))
			}
			if len(customNodes) > 0 {
				return admission.Denied(fmt.Sprintf(
					"CRI cannot be changed because some nodes are using custom configuration: %s",
					strings.Join(customNodes, " ")))
			}
		}
	}

	if req.Operation == "UPDATE" {
		if getCRIType(ng, clusterConfig.DefaultCRI) == string(v1.CRITypeContainerdV2) {
			unsupportedNodes, err := w.getNodesWithoutContainerdV2Support(ctx, ng.Name)
			if err != nil {
				webhookLog.Error(err, "failed to get nodes without containerd v2 support")
				return admission.Errored(http.StatusInternalServerError, fmt.Errorf("failed to get nodes without containerd v2 support: %w", err))
			}
			if len(unsupportedNodes) > 0 {
				return admission.Denied(fmt.Sprintf(
					"It is forbidden for NodeGroup %q to use CRI ContainerdV2 because it contains nodes that do not support ContainerdV2. "+
						"You can list them with: kubectl get node -l node.deckhouse.io/containerd-v2-unsupported,node.deckhouse.io/group=%s",
					ng.Name, ng.Name))
			}
		}
	}

	if req.Operation == "UPDATE" {
		if ng.Spec.Kubelet != nil && ng.Spec.Kubelet.MemorySwap != nil {
			if ng.Spec.Kubelet.MemorySwap.SwapBehavior == "LimitedSwap" {
				unsupportedNodes, err := w.getNodesWithoutContainerdV2Support(ctx, ng.Name)
				if err != nil {
					webhookLog.Error(err, "failed to get nodes without cgroup v2 support")
					return admission.Errored(http.StatusInternalServerError, fmt.Errorf("failed to get nodes without cgroup v2 support: %w", err))
				}
				if len(unsupportedNodes) > 0 {
					return admission.Denied(fmt.Sprintf(
						"memorySwap requires cgroup v2, but NodeGroup %q contains nodes where cgroup v2 is not supported",
						ng.Name))
				}
			}
		}
	}

	if ng.Spec.Disruptions != nil {
		if err := validateDisruptionWindows(ng.Spec.Disruptions); err != nil {
			return admission.Denied(err.Error())
		}
	}

	// Return with warnings if any
	if len(warnings) > 0 {
		return admission.Allowed("").WithWarnings(warnings...)
	}
	return admission.Allowed("")
}

type topologyManagerSettings struct {
	policy string
	scope  string
}

// computeTopologyManagerSettings returns what reaches the kubelet: CRD defaults filled, ignored fields dropped.
func computeTopologyManagerSettings(k *v1.KubeletSpec) topologyManagerSettings {
	res := topologyManagerSettings{policy: "None"}
	if k == nil || k.TopologyManager == nil {
		return res
	}
	tm := k.TopologyManager
	if tm.Policy != "" {
		res.policy = tm.Policy
	}
	if res.policy == "None" {
		return res
	}
	res.scope = "Pod"
	if tm.Scope != "" {
		res.scope = tm.Scope
	}
	return res
}

// cpuPinning: static CPU manager is on, kubelet needs a CPU reserve.
func (s topologyManagerSettings) cpuPinning() bool {
	return s.policy != "None"
}

// memoryPinning: static memory manager is on, changing it may need a drain.
func (s topologyManagerSettings) memoryPinning() bool {
	return s.policy != "None"
}

func validateTopologyManager(k *v1.KubeletSpec) error {
	if !computeTopologyManagerSettings(k).cpuPinning() {
		return nil
	}
	reservation := k.ResourceReservation
	if reservation == nil {
		return fmt.Errorf(".spec.kubelet.resourceReservation must be enabled when .spec.kubelet.topologyManager.policy is not None")
	}
	switch reservation.Mode {
	case "Auto":
		return nil
	case "Static":
		if reservation.Static == nil || reservation.Static.CPU == nil {
			return fmt.Errorf(".spec.kubelet.resourceReservation.static.cpu must be specified when .spec.kubelet.topologyManager.policy is not None and the resource reservation is Static")
		}
		q, err := resource.ParseQuantity(reservation.Static.CPU.String())
		if err != nil || q.Sign() <= 0 {
			return fmt.Errorf(".spec.kubelet.resourceReservation.static.cpu must be a positive CPU quantity when .spec.kubelet.topologyManager.policy is not None")
		}
		return nil
	default:
		return fmt.Errorf(".spec.kubelet.resourceReservation.mode must be Auto or Static when .spec.kubelet.topologyManager.policy is not None")
	}
}

func topologyManagerWarnings(oldK, newK *v1.KubeletSpec, isUpdate bool) []string {
	oldSettings := computeTopologyManagerSettings(oldK)
	newSettings := computeTopologyManagerSettings(newK)
	if !isUpdate || oldSettings == newSettings {
		return nil
	}
	warnings := []string{"changing .spec.kubelet.topologyManager requires a kubelet restart when the setting is applied to nodes"}
	if newSettings.memoryPinning() {
		warnings = append(warnings, "applying .spec.kubelet.topologyManager may require a disruption on nodes with Guaranteed pods according to the NodeGroup disruption settings")
	}
	return warnings
}

// enabled: false with policy None is the stored CRD default of old objects, not worth a warning.
func topologyManagerDeprecationWarnings(name string, k *v1.KubeletSpec) []string {
	if k == nil || k.TopologyManager == nil || k.TopologyManager.Enabled == nil {
		return nil
	}
	tm := k.TopologyManager
	remove := fmt.Sprintf(`d8 k patch nodegroup %s --type json -p '[{"op":"remove","path":"/spec/kubelet/topologyManager/enabled"}]'`, name)
	if !*tm.Enabled && tm.Policy != "" && tm.Policy != "None" {
		return []string{fmt.Sprintf(".spec.kubelet.topologyManager.enabled is deprecated and has no effect: enabled: false does not turn off the policy %s, set policy None to turn it off; remove enabled: %s", tm.Policy, remove)}
	}
	if *tm.Enabled {
		return []string{".spec.kubelet.topologyManager.enabled is deprecated and has no effect, the resource managers are controlled by .spec.kubelet.topologyManager.policy alone; remove it: " + remove}
	}
	return nil
}

// validateLabelSelectorImmutability checks that staticInstances.labelSelector
// cannot be modified or removed once set (but can be added).
func validateLabelSelectorImmutability(oldNG, newNG *v1.NodeGroup) error {
	// Check if old staticInstances exists
	if oldNG.Spec.StaticInstances == nil {
		return nil // Can add new staticInstances
	}

	// Check if old labelSelector exists
	if oldNG.Spec.StaticInstances.LabelSelector == nil {
		return nil // Can add new labelSelector
	}

	oldLS := oldNG.Spec.StaticInstances.LabelSelector

	// Check if old labelSelector is empty
	oldIsEmpty := (len(oldLS.MatchLabels) == 0) && (len(oldLS.MatchExpressions) == 0)
	if oldIsEmpty {
		return nil // Empty labelSelector can be changed
	}

	// Old labelSelector is not empty - check if it was changed

	// Check if new staticInstances or labelSelector was removed
	if newNG.Spec.StaticInstances == nil || newNG.Spec.StaticInstances.LabelSelector == nil {
		return fmt.Errorf(".spec.staticInstances.labelSelector can be added but cannot be modified or removed once set. To change it, create a new NodeGroup")
	}

	newLS := newNG.Spec.StaticInstances.LabelSelector

	// Check if new labelSelector is empty
	newIsEmpty := (len(newLS.MatchLabels) == 0) && (len(newLS.MatchExpressions) == 0)
	if newIsEmpty {
		return fmt.Errorf(".spec.staticInstances.labelSelector can be added but cannot be modified or removed once set. To change it, create a new NodeGroup")
	}

	// Compare old and new labelSelector
	if !reflect.DeepEqual(oldLS, newLS) {
		return fmt.Errorf(".spec.staticInstances.labelSelector can be added but cannot be modified once set. To change it, create a new NodeGroup")
	}

	return nil
}

// validateDisruptionWindows validates the format of disruption windows.
func validateDisruptionWindows(d *v1.DisruptionsSpec) error {
	timeRegex := regexp.MustCompile(`^(?:\d|[01]\d|2[0-3]):[0-5]\d$`)
	validDays := map[string]bool{
		"Mon": true, "Tue": true, "Wed": true, "Thu": true,
		"Fri": true, "Sat": true, "Sun": true,
	}

	validateWindows := func(windows []v1.DisruptionWindow, path string) error {
		for i, w := range windows {
			if !timeRegex.MatchString(w.From) {
				return fmt.Errorf("%s[%d].from: invalid time format %q, expected HH:MM", path, i, w.From)
			}
			if !timeRegex.MatchString(w.To) {
				return fmt.Errorf("%s[%d].to: invalid time format %q, expected HH:MM", path, i, w.To)
			}
			for _, day := range w.Days {
				if !validDays[day] {
					return fmt.Errorf("%s[%d].days: invalid day %q, expected one of Mon,Tue,Wed,Thu,Fri,Sat,Sun", path, i, day)
				}
			}
		}
		return nil
	}

	if d.Automatic != nil && d.Automatic.Windows != nil {
		if err := validateWindows(d.Automatic.Windows, ".spec.disruptions.automatic.windows"); err != nil {
			return err
		}
	}

	if d.RollingUpdate != nil && d.RollingUpdate.Windows != nil {
		if err := validateWindows(d.RollingUpdate.Windows, ".spec.disruptions.rollingUpdate.windows"); err != nil {
			return err
		}
	}

	return nil
}

func getCRIType(ng *v1.NodeGroup, defaultCRI string) string {
	if ng.Spec.CRI != nil && ng.Spec.CRI.Type != "" {
		return string(ng.Spec.CRI.Type)
	}
	if defaultCRI != "" {
		return defaultCRI
	}
	// CSE builds with no containerd v1 package, so its implicit default cannot be v1.
	if nodecommon.IsCSEEdition() {
		return string(v1.CRITypeContainerdV2)
	}
	return string(v1.CRITypeContainerd)
}

// ClusterConfig holds relevant fields from d8-cluster-configuration Secret
type ClusterConfig struct {
	DefaultCRI              string
	ClusterPrefixLen        int
	ClusterType             string
	PodSubnetNodeCIDRPrefix int
}

// ProviderClusterConfig holds relevant fields from d8-provider-cluster-configuration Secret
type ProviderClusterConfig struct {
	Zones []string
}

// loadClusterConfig reads cluster configuration from d8-cluster-configuration Secret.
// Returns error for transient failures (timeout, permission denied, etc.)
func (w *NodeGroupValidator) loadClusterConfig(ctx context.Context) (*ClusterConfig, error) {
	config := &ClusterConfig{PodSubnetNodeCIDRPrefix: 24}

	secret := &corev1.Secret{}
	webhookLog.Info("reading Secret", "namespace", "kube-system", "name", "d8-cluster-configuration")
	err := w.Client.Get(ctx, types.NamespacedName{
		Namespace: "kube-system",
		Name:      "d8-cluster-configuration",
	}, secret)
	if err != nil {
		if errors.IsNotFound(err) {
			// Secret not found - return defaults
			webhookLog.V(1).Info("d8-cluster-configuration secret not found, using defaults")
			return config, nil
		}
		// Timeout, permission denied, API unavailable - this is an error
		return nil, fmt.Errorf("failed to get secret kube-system/d8-cluster-configuration: %w", err)
	}

	configYAML, ok := secret.Data["cluster-configuration.yaml"]
	if !ok {
		return config, nil
	}

	if match := regexp.MustCompile(`defaultCRI:\s+(\S+)`).FindSubmatch(configYAML); match != nil {
		config.DefaultCRI = string(match[1])
	}

	if match := regexp.MustCompile(`clusterType:\s+(\S+)`).FindSubmatch(configYAML); match != nil {
		config.ClusterType = string(match[1])
	}

	// The cluster prefix is being migrated to the global ModuleConfig, so resolve
	// it via the shared resolver (global MC first, then cloud.prefix) instead of
	// only the secret — otherwise the NodeGroup name-length check would use a
	// stale/empty length when the prefix lives in the global ModuleConfig.
	prefix, err := clusterprefix.Resolve(ctx, w.Client)
	if err != nil {
		return nil, fmt.Errorf("resolve cluster prefix: %w", err)
	}
	config.ClusterPrefixLen = len(prefix)

	if match := regexp.MustCompile(`podSubnetNodeCIDRPrefix:\s*"?(\d+)"?`).FindSubmatch(configYAML); match != nil {
		if _, err := fmt.Sscanf(string(match[1]), "%d", &config.PodSubnetNodeCIDRPrefix); err != nil {
			return nil, fmt.Errorf("failed to parse podSubnetNodeCIDRPrefix: %w", err)
		}
	}

	// TODO: Remove when cluster-configuration is removed and use only ModuleConfig
	// ModuleConfig wins over the regex-parsed value above when set (see package network), the same
	// way the cluster prefix does.
	mcNetwork, err := network.FromModuleConfig(ctx, w.Client)
	if err != nil {
		return nil, fmt.Errorf("resolve network settings: %w", err)
	}
	if mcNetwork.PodSubnetNodeCIDRPrefix != "" {
		if _, err := fmt.Sscanf(mcNetwork.PodSubnetNodeCIDRPrefix, "%d", &config.PodSubnetNodeCIDRPrefix); err != nil {
			return nil, fmt.Errorf("failed to parse ModuleConfig podSubnetNodeCIDRPrefix: %w", err)
		}
	}

	return config, nil
}

// loadProviderClusterConfig reads provider cluster configuration from d8-provider-cluster-configuration Secret.
// Returns empty config if secret is not found (expected for Static clusters).
// Returns error for transient failures (timeout, permission denied, etc.)
func (w *NodeGroupValidator) loadProviderClusterConfig(ctx context.Context) (*ProviderClusterConfig, error) {
	config := &ProviderClusterConfig{}

	secret := &corev1.Secret{}
	webhookLog.Info("reading Secret", "namespace", "kube-system", "name", "d8-provider-cluster-configuration")
	err := w.Client.Get(ctx, types.NamespacedName{
		Namespace: "kube-system",
		Name:      "d8-provider-cluster-configuration",
	}, secret)
	if err != nil {
		if errors.IsNotFound(err) {
			// Static cluster - secret doesn't exist, this is OK
			webhookLog.V(1).Info("d8-provider-cluster-configuration secret not found (expected for Static clusters)")
			return config, nil
		}
		// Timeout, permission denied, API unavailable - this is an error
		return nil, fmt.Errorf("failed to get secret kube-system/d8-provider-cluster-configuration: %w", err)
	}

	discoveryData, ok := secret.Data["cloud-provider-discovery-data.json"]
	if !ok {
		return config, nil
	}

	var data struct {
		Zones []string `json:"zones"`
	}
	if err := json.Unmarshal(discoveryData, &data); err != nil {
		return nil, fmt.Errorf("failed to parse cloud-provider-discovery-data.json: %w", err)
	}

	config.Zones = data.Zones
	return config, nil
}

// loadCustomTolerationKeys reads customTolerationKeys from ModuleConfig "global".
// Returns empty slice if ModuleConfig is not found.
// Returns error for transient failures (timeout, permission denied, etc.)
func (w *NodeGroupValidator) loadCustomTolerationKeys(ctx context.Context) ([]string, error) {
	// ModuleConfig is deckhouse.io/v1alpha1
	mc := &unstructured.Unstructured{}
	mc.SetGroupVersionKind(schema.GroupVersionKind{
		Group:   "deckhouse.io",
		Version: "v1alpha1",
		Kind:    "ModuleConfig",
	})

	webhookLog.Info("reading ModuleConfig", "name", "global")
	err := w.Client.Get(ctx, types.NamespacedName{Name: "global"}, mc)
	if err != nil {
		if errors.IsNotFound(err) {
			// ModuleConfig not found - return empty slice
			webhookLog.V(1).Info("ModuleConfig 'global' not found")
			return nil, nil
		}
		// Timeout, permission denied, API unavailable - this is an error
		return nil, fmt.Errorf("failed to get ModuleConfig 'global': %w", err)
	}

	// Path: .spec.settings.modules.placement.customTolerationKeys
	settings, found, _ := unstructured.NestedMap(mc.Object, "spec", "settings")
	if !found {
		return nil, nil
	}

	modules, found, _ := unstructured.NestedMap(settings, "modules")
	if !found {
		return nil, nil
	}

	placement, found, _ := unstructured.NestedMap(modules, "placement")
	if !found {
		return nil, nil
	}

	keys, found, _ := unstructured.NestedStringSlice(placement, "customTolerationKeys")
	if !found {
		return nil, nil
	}

	return keys, nil
}

// getKubernetesEndpointsCount returns the number of kubernetes API server endpoints.
// Returns error for transient failures (timeout, permission denied, etc.)
func (w *NodeGroupValidator) getKubernetesEndpointsCount(ctx context.Context) (int, error) {
	//nolint:staticcheck // default kubernetes Endpoints is used for compatibility with current validation logic
	endpoints := &corev1.Endpoints{}
	webhookLog.Info("reading Endpoints", "namespace", "default", "name", "kubernetes")
	err := w.Client.Get(ctx, types.NamespacedName{
		Namespace: "default",
		Name:      "kubernetes",
	}, endpoints)
	if err != nil {
		if errors.IsNotFound(err) {
			// Endpoints not found - return 0
			return 0, nil
		}
		// Timeout, permission denied, API unavailable - this is an error
		return 0, fmt.Errorf("failed to get endpoints default/kubernetes: %w", err)
	}

	count := 0
	for _, subset := range endpoints.Subsets {
		count += len(subset.Addresses)
	}
	return count, nil
}

// getNodesWithCustomContainerd returns nodes with custom containerd configuration.
// Returns error for transient failures (timeout, permission denied, etc.)
func (w *NodeGroupValidator) getNodesWithCustomContainerd(ctx context.Context, nodeGroupName string) ([]string, error) {
	nodeList := &corev1.NodeList{}
	webhookLog.Info("listing Nodes", "filter", "containerd-config=custom", "nodeGroup", nodeGroupName)
	err := w.Client.List(ctx, nodeList, client.MatchingLabels{
		"node.deckhouse.io/containerd-config": "custom",
		"node.deckhouse.io/group":             nodeGroupName,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list nodes with custom containerd: %w", err)
	}

	var names []string
	for _, node := range nodeList.Items {
		names = append(names, node.Name)
	}
	return names, nil
}

// becomingImmutable reports whether this admission puts the group under
// systemType: DeckhouseEngine — created under that type, or unset or GenericOS until now.
func becomingImmutable(req admission.Request, ng, oldNG *v1.NodeGroup) bool {
	if !v1.IsDeckhouseEngine(ng.Spec.SystemType) {
		return false
	}
	if req.Operation == "CREATE" {
		return true
	}
	return oldNG != nil && !v1.IsDeckhouseEngine(oldNG.Spec.SystemType)
}

// validateImmutableEngine refuses a DeckhouseEngine CloudEphemeral group whose machines
// would not be created through CAPI: only a CAPI machine boots the Deckhouse Engine image.
func (w *NodeGroupValidator) validateImmutableEngine(ctx context.Context, ng *v1.NodeGroup) (string, error) {
	if ng.Spec.NodeType != v1.NodeTypeCloudEphemeral {
		return "", nil
	}

	registration, err := cloudprovider.RegistrationForNodeGroup(ctx, w.Client, ng)
	if err != nil {
		return "", fmt.Errorf("load the cloud provider of NodeGroup %s: %w", ng.Name, err)
	}
	if registration.IsStatic() {
		return "systemType DeckhouseEngine on a CloudEphemeral NodeGroup needs machines created through CAPI, " +
			"but no cloud provider is registered", nil
	}

	engine, err := derived_status.ResolveEngine(ctx, w.Client, ng, registration)
	if err != nil {
		return "", err
	}
	if engine == derived_status.EngineCAPI {
		return "", nil
	}
	return fmt.Sprintf("systemType DeckhouseEngine on a CloudEphemeral NodeGroup needs machines created through CAPI, "+
		"but cloud provider %q creates them through %s", registration.Type, engine), nil
}

// getBashibleNodes returns the group's nodes that bashible has configured: the
// label bashible sets once and never removes. The checksum annotation is blind
// here (approval-waiting nodes delete it); Deckhouse Engine nodes never get the label.
func (w *NodeGroupValidator) getBashibleNodes(ctx context.Context, nodeGroupName string) ([]string, error) {
	webhookLog.Info("listing Nodes", "filter", "bashible-first-run-finished", "nodeGroup", nodeGroupName)
	// Unwrapped: the caller says which group it was listing for.
	return w.nodeNames(ctx, client.MatchingLabels{
		"node.deckhouse.io/group":                       nodeGroupName,
		"node.deckhouse.io/bashible-first-run-finished": "true",
	})
}

// getNodesWithoutContainerdV2Support returns nodes that don't support containerd v2.
// Returns error for transient failures (timeout, permission denied, etc.)
func (w *NodeGroupValidator) getNodesWithoutContainerdV2Support(ctx context.Context, nodeGroupName string) ([]string, error) {
	webhookLog.Info("listing Nodes", "filter", "containerd-v2-unsupported", "nodeGroup", nodeGroupName)
	names, err := w.nodeNames(ctx, client.MatchingLabels{
		"node.deckhouse.io/containerd-v2-unsupported": "",
		"node.deckhouse.io/group":                     nodeGroupName,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list nodes without containerd v2 support: %w", err)
	}
	return names, nil
}

// nodeNames returns the names of the nodes carrying the labels.
func (w *NodeGroupValidator) nodeNames(ctx context.Context, selector client.MatchingLabels) ([]string, error) {
	nodeList := &corev1.NodeList{}
	if err := w.Client.List(ctx, nodeList, selector); err != nil {
		return nil, err
	}
	var names []string
	for _, node := range nodeList.Items {
		names = append(names, node.Name)
	}
	return names, nil
}

// validateProviderType checks spec.providerType against the provider the NodeGroup resolves to.
// Denying here only catches the typo early — the verdict belongs to the reconcile, which sees a
// provider that changed after this write.
func (w *NodeGroupValidator) validateProviderType(
	ctx context.Context,
	ng, oldNG *v1.NodeGroup,
) (string, error) {
	if ng.Spec.ProviderType == "" {
		return "", nil
	}

	if oldNG != nil && oldNG.Spec.ProviderType == ng.Spec.ProviderType {
		return "", nil
	}

	pCatalog, err := cloudprovider.GetCatalog(ctx, w.Client)
	if err != nil {
		return "", fmt.Errorf("load cloud provider registrations: %w", err)
	}

	if err := cloudprovider.ValidateNodeGroupPType(ng, pCatalog.ByNodeGroup(ng)); err != nil {
		return err.Error(), nil
	}
	return "", nil
}

func (w *NodeGroupValidator) validateInstanceClassKind(
	ctx context.Context,
	ng, oldNG *v1.NodeGroup,
) (string, error) {
	if ng.Spec.CloudInstances == nil {
		return "", nil
	}

	kind := ng.Spec.CloudInstances.ClassReference.Kind

	if oldNG != nil &&
		oldNG.Spec.CloudInstances != nil &&
		oldNG.Spec.CloudInstances.ClassReference.Kind == kind {
		return "", nil
	}

	gvks, err := cloudprovider.RegisteredInstanceClassGVKs(ctx, w.Client)
	if err != nil {
		return "", fmt.Errorf("get registered InstanceClass kinds: %w", err)
	}

	supportedSet := make(map[string]struct{}, len(gvks))
	for _, gvk := range gvks {
		supportedSet[gvk.Kind] = struct{}{}
	}

	if _, ok := supportedSet[kind]; ok {
		return "", nil
	}

	supportedKinds := make([]string, 0, len(supportedSet))
	for supportedKind := range supportedSet {
		supportedKinds = append(supportedKinds, supportedKind)
	}
	sort.Strings(supportedKinds)

	if len(supportedKinds) == 0 {
		return fmt.Sprintf(
			"spec.cloudInstances.classReference.kind %q is not supported: no InstanceClass kinds are registered in the cluster",
			kind,
		), nil
	}

	return fmt.Sprintf(
		"spec.cloudInstances.classReference.kind %q is not supported; registered kinds: %s",
		kind,
		strings.Join(supportedKinds, ", "),
	), nil
}
