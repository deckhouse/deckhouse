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

package capi

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	sigsyaml "sigs.k8s.io/yaml"

	"github.com/deckhouse/deckhouse/go_lib/machinetemplate/machineclass"

	capiv1beta2 "github.com/deckhouse/node-controller/api/cluster.x-k8s.io/v1beta2"
	deckhousev1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
	"github.com/deckhouse/node-controller/internal/cloudprovider"
	autoscalercapi "github.com/deckhouse/node-controller/internal/clusterautoscaler/capi"
	"github.com/deckhouse/node-controller/internal/common"
	ngcommon "github.com/deckhouse/node-controller/internal/controller/nodegroup/common"
	"github.com/deckhouse/node-controller/internal/controller/nodegroup/derived_status"
)

type capiMDInput struct {
	ng                  *deckhousev1.NodeGroup
	resolved            derived_status.ResolvedNodeGroup
	mdName              string
	templateName        string
	bootstrapSecretName string
	clusterName         string
	infraAPIGroup       string
	infraKind           string
	desired             int32
	minReplicas         int32
	maxReplicas         int32
	maxSurge            int32
	maxUnavailable      int32
	drainTimeout        int
}

// buildCAPIMachineDeployment renders one zone's MachineDeployment. The second result is what
// clusterautoscaler/capi.Annotations made of the group, returned so the caller sees CapacityMissing.
func buildCAPIMachineDeployment(in capiMDInput) (*unstructured.Unstructured, autoscalercapi.Result) {
	autoscaler := autoscalercapi.Annotations(capiAutoscalerInput(in))
	annotations := make(map[string]interface{}, len(autoscaler.Annotations))
	for key, value := range autoscaler.Annotations {
		annotations[key] = value
	}

	// Separate instances on purpose: the provider spec patch is deep-merged into spec below,
	// so a patch touching template.metadata.labels would otherwise write through the shared map
	// into the MachineDeployment's own metadata.labels — the node-group label every List
	// selector, prune and cleanup depends on.
	commonLabels := func() map[string]interface{} {
		return map[string]interface{}{
			"heritage":                               "deckhouse",
			"module":                                 "node-manager",
			ngcommon.MachineDeploymentNodeGroupLabel: in.ng.Name,
		}
	}

	// An immutable node boots from a per-machine NodeBootstrapConfig cloned
	// from the group's template; a bashible node keeps the group-wide bootstrap
	// Secret. configRef has no apiVersion: CAPI resolves it from the contract label.
	bootstrap := map[string]interface{}{"dataSecretName": in.bootstrapSecretName}
	if deckhousev1.IsDeckhouseEngine(in.ng.Spec.SystemType) {
		bootstrap = map[string]interface{}{
			"configRef": map[string]interface{}{
				"apiGroup": "bootstrap.deckhouse.io",
				"kind":     "NodeBootstrapConfigTemplate",
				"name":     in.ng.Name,
			},
		}
	}

	return &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "cluster.x-k8s.io/v1beta2",
		"kind":       "MachineDeployment",
		"metadata": map[string]interface{}{
			"name":        in.mdName,
			"namespace":   common.MachineNamespace,
			"labels":      commonLabels(),
			"annotations": annotations,
		},
		"spec": map[string]interface{}{
			"clusterName": in.clusterName,
			"replicas":    int64(in.desired),
			"template": map[string]interface{}{
				"metadata": map[string]interface{}{
					"labels":      commonLabels(),
					"annotations": machineDeletionAnnotations(),
				},
				"spec": map[string]interface{}{
					"clusterName": in.clusterName,
					"bootstrap":   bootstrap,
					"infrastructureRef": map[string]interface{}{
						"apiGroup": in.infraAPIGroup,
						"kind":     in.infraKind,
						"name":     in.templateName,
					},
					"deletion": map[string]interface{}{
						"nodeDrainTimeoutSeconds":        int64(in.drainTimeout),
						"nodeDeletionTimeoutSeconds":     int64(600),
						"nodeVolumeDetachTimeoutSeconds": int64(600),
					},
				},
			},
			"rollout": map[string]interface{}{
				"strategy": map[string]interface{}{
					"type": "RollingUpdate",
					"rollingUpdate": map[string]interface{}{
						"maxSurge":       int64(in.maxSurge),
						"maxUnavailable": int64(in.maxUnavailable),
					},
				},
			},
		},
	}}, autoscaler
}

// capiAutoscalerInput is the group as cluster-autoscaler sees it through the MachineDeployment.
//
// TemplateCapacity, not NodeCapacity: the autoscaler's clusterapi provider builds its template
// NodeInfo from the capacity annotations and needs one for every group it discovers, including the
// groups that never scale from zero. A discovered group with neither a registered Node nor a
// template makes ResourcesLeft fail with "No node info for: <group>": up to cluster-autoscaler 1.34
// that aborts the whole scale-up, every other group in the cluster included; from 1.35 only this
// group is skipped.
func capiAutoscalerInput(in capiMDInput) autoscalercapi.NodeGroupInput {
	nodeLabels, nodeTaints := derived_status.NodeLabelsAndTaints(in.ng)
	out := autoscalercapi.NodeGroupInput{
		MinReplicas: in.minReplicas,
		MaxReplicas: in.maxReplicas,
		Labels:      nodeLabels,
		Taints:      nodeTaints,
		Capacity:    in.resolved.TemplateCapacity,
	}
	if out.Capacity != nil {
		if storage, ok := templateEphemeralStorage(out.Capacity.BootDisk, in.ng.Spec.Kubelet); ok {
			out.TemplateEphemeralStorage = &storage
		}
	}
	return out
}

// machineDeletionAnnotations hand the eviction of a deleted Machine to node-manager: CAPI waits
// on the hook until internal/controller/machinedrain removes it after its Drain operation, and
// skips its own drain. A function and not a shared map, see commonLabels in buildCAPIMachineDeployment.
func machineDeletionAnnotations() map[string]interface{} {
	return map[string]interface{}{
		common.MachineDrainHookAnnotation:         common.MachineDrainHookOwner,
		capiv1beta2.ExcludeNodeDrainingAnnotation: "",
	}
}

// The kubelet ephemeral-storage deductions candi/bashible/common-steps/all/064_configure_kubelet.sh.tpl
// configures on a node.
const (
	evictionHardNodefsPercent   = 5
	evictionHardNodefsMaxG      = 20                 // maxAvailableReservedSpace
	autoSystemReservedEphemeral = 1 << 30            // 1Gi
	gigabyte                    = 1000 * 1000 * 1000 // the script's "G"
	kibibytesPerScriptGigabyte  = 1000 * 1000        // df reports KiB, the script divides by 1e6
	mebibyte                    = 1 << 20
)

// templateEphemeralStorage is the ephemeral-storage the autoscaler's template node offers for a
// boot disk of the given size, and false when the size is unknown.
//
// The clusterapi provider puts the annotation into both capacity and allocatable and subtracts
// nothing, so the kubelet's own deductions are taken off here: evictionHard nodefs.available (5%
// of the filesystem, or 20G once 5% is above that) and systemReserved ephemeral-storage. Two
// approximations remain: the filesystem is a little smaller than the disk, so the template
// overestimates the node slightly, and a kubelet.rootDir on a separate volume is not the boot
// disk at all, which node-controller cannot see.
func templateEphemeralStorage(bootDisk resource.Quantity, kubelet *deckhousev1.KubeletSpec) (resource.Quantity, bool) {
	disk := bootDisk.Value()
	if disk <= 0 {
		return resource.Quantity{}, false
	}
	// The script's integer arithmetic, so the cap starts at the same disk size it does.
	evictionHard := disk * evictionHardNodefsPercent / 100
	if disk/1024/kibibytesPerScriptGigabyte*evictionHardNodefsPercent/100 > evictionHardNodefsMaxG {
		evictionHard = evictionHardNodefsMaxG * gigabyte
	}
	// Rounded down to MiB, so the annotation reads as a size (28160Mi) rather than a byte count.
	allocatable := (disk - evictionHard - systemReservedEphemeralStorage(kubelet)) / mebibyte * mebibyte
	if allocatable <= 0 {
		return resource.Quantity{}, false
	}
	return *resource.NewQuantity(allocatable, resource.BinarySI), true
}

// systemReservedEphemeralStorage is kubelet's systemReserved ephemeral-storage for the group's
// resourceReservation: 1Gi in Auto mode, the configured value in Static mode, none in Off.
func systemReservedEphemeralStorage(kubelet *deckhousev1.KubeletSpec) int64 {
	var reservation *deckhousev1.ResourceReservationSpec
	if kubelet != nil {
		reservation = kubelet.ResourceReservation
	}
	// Auto is the NodeGroup CRD default, so an object read from the API server always names a
	// mode; nil only reaches here from a NodeGroup built in code.
	if reservation == nil || reservation.Mode == "" || reservation.Mode == "Auto" {
		return autoSystemReservedEphemeral
	}
	if reservation.Mode != "Static" || reservation.Static == nil || reservation.Static.EphemeralStorage == nil {
		return 0
	}
	reserved, err := resource.ParseQuantity(reservation.Static.EphemeralStorage.String())
	if err != nil {
		return 0
	}
	return reserved.Value()
}

// existingCAPIMachineDeployment carries the parts of an already-created MachineDeployment that
// node-controller must take into account instead of overwriting blindly.
type existingCAPIMachineDeployment struct {
	// replicas is spec.replicas; hasReplicas is false when the field is absent, which is
	// legitimate (it was the autoscaler's field to own, and pre-migration objects may lack it).
	replicas    int32
	hasReplicas bool
	// bootstrapSecretName is spec.template.spec.bootstrap.dataSecretName as stored today.
	bootstrapSecretName string
	// infraTemplateName is spec.template.spec.infrastructureRef.name: under the v2 contract this
	// reference — not a recomputed hash — is what identifies the current generation, so an
	// existing cluster keeps whatever name it already carries until something really changes.
	infraTemplateName string
}

// readExistingCAPIMachineDeployment returns the MachineDeployment as it currently exists, or nil
// when there is none yet.
//
// The read is LIVE (APIReader), never the informer cache, because both values it feeds are
// read-modify-write of fields a foreign controller changes:
//   - spec.replicas is owned by the cluster autoscaler. A cached read can lag its write by the
//     informer propagation delay (seconds under load), and re-applying that stale value would
//     stomp a fresh scale-up/down until the autoscaler retries.
//   - dataSecretName decides whether nodes roll (see resolveBootstrapSecretName), so it must
//     reflect the object as it really is.
//
// One read serves both: the previous code fetched the same object twice per zone.
func (r *MachineDeploymentReconciler) readExistingCAPIMachineDeployment(ctx context.Context, mdName string) (*existingCAPIMachineDeployment, error) {
	obj := newUnstructured("cluster.x-k8s.io", "v1beta2", "MachineDeployment")
	if err := r.APIReader.Get(ctx, types.NamespacedName{Name: mdName, Namespace: common.MachineNamespace}, obj); err != nil {
		if errors.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("get CAPI MachineDeployment %s: %w", mdName, err)
	}

	out := &existingCAPIMachineDeployment{}
	replicas, found, err := unstructured.NestedInt64(obj.Object, "spec", "replicas")
	if err != nil {
		return nil, fmt.Errorf("read spec.replicas of CAPI MachineDeployment %s: %w", mdName, err)
	}
	if found {
		out.replicas, out.hasReplicas = int32(replicas), true
	}
	out.bootstrapSecretName, _, _ = unstructured.NestedString(obj.Object,
		"spec", "template", "spec", "bootstrap", "dataSecretName")
	out.infraTemplateName, _, _ = unstructured.NestedString(obj.Object,
		"spec", "template", "spec", "infrastructureRef", "name")
	return out, nil
}

// desiredReplicas clamps the replica count that is already in the cluster into [min,max]. A
// MachineDeployment that does not exist yet starts at min; one that exists without spec.replicas
// counts as zero (scale-from-zero) rather than an error, otherwise adopting such an object would
// deadlock the NodeGroup — mcmDesiredReplicas treats it the same way.
func desiredReplicas(existing *existingCAPIMachineDeployment, minReplicas, maxReplicas int32) int32 {
	if existing == nil {
		return minReplicas
	}
	current := int32(0)
	if existing.hasReplicas {
		current = existing.replicas
	}
	return calculateReplicas(current, minReplicas, maxReplicas)
}

// resolveBootstrapSecretName decides which bootstrap Secret the MachineDeployment must point at.
//
// Background: the Secret used to be named after the infrastructure MachineTemplate, i.e. with the
// instance-class checksum in it. That coupling was incidental — the template needs a
// checksum-derived name because CAPI infrastructure templates are immutable and a new name is
// what drives a rollout, while the Secret's content (cloud-init) does not depend on the instance
// class at all. It is now named per zone, so an instance-class change no longer churns it.
//
// The catch is existing clusters: dataSecretName lives in spec.template, so changing it makes
// CAPI create a new MachineSet and replace every node of the group. Rolling nodes on an upgrade
// that changes nothing the user asked for is not acceptable, so an existing MachineDeployment
// keeps the name it already carries, forever. Only MachineDeployments created from now on (new
// clusters, new zones) get the zone-based name; a migrated cluster therefore ends up with mixed
// names, which is the deliberate price of not rolling. The bootstrap-secrets controller writes
// the Secret under every name the group's MachineDeployments reference, the legacy one included
// (bootstrapsecrets/sources.go capiSecretNames), so the name picked here always has a Secret.
func resolveBootstrapSecretName(existing *existingCAPIMachineDeployment, rendered string) string {
	if existing == nil || existing.bootstrapSecretName == "" {
		return rendered
	}
	return existing.bootstrapSecretName
}

func (r *MachineDeploymentReconciler) reconcileCloudMDsRendered(
	ctx context.Context,
	ng *deckhousev1.NodeGroup,
	provider cloudprovider.Provider,
	resolved derived_status.ResolvedNodeGroup,
	validationErr string,
) error {
	logger := log.FromContext(ctx)

	if ng.Spec.CloudInstances == nil {
		logger.V(1).Info("skipping CAPI: no cloudInstances")
		return nil
	}

	registration := provider.Registration
	// The mirror of the MCM branch: a group pinned to CAPI on a provider that registers no
	// CAPI cluster has nothing to render, and retrying cannot change that.
	if !registration.HasCAPI() {
		logger.Info("skipping CAPI: provider registers no CAPI contract", "nodeGroup", ng.Name)
		return nil
	}
	// The selected engine must have a complete provider contract even when this particular
	// NodeGroup is invalid or currently has no zones.
	inputs, err := (cloudprovider.Source{Reader: r.Client}).LoadCAPIMachineInputs(ctx, provider)
	if err != nil {
		return err
	}
	if validationErr != "" {
		logger.Info("skipping CAPI: NodeGroup failed validation", "nodeGroup", ng.Name, "error", validationErr)
		return nil
	}
	zones := resolved.Zones
	if len(zones) == 0 {
		logger.V(1).Info("skipping CAPI: no zones")
		return nil
	}

	// A provider that ships capi/template.yaml is on the v2 contract; one that does not still
	// ships the v1 trio and is served by the legacy engine below. Both live here until the last
	// provider has migrated.
	template := inputs.Template

	var (
		// v2 inputs.
		instanceClassSpec map[string]interface{}
		// v1 inputs.
		machineTemplateTpl []byte
		nodeGroupValues    map[string]interface{}
		checksum           string
	)
	if template != nil {
		instanceClassSpec = resolved.InstanceClass
		if instanceClassSpec == nil {
			logger.Info("skipping CAPI: InstanceClass is not resolved yet", "nodeGroup", ng.Name)
			return nil
		}
		// A provider that needs no configuration of its own (dvp) can publish an empty subtree, so
		// an empty map is a legitimate context: a template reaching into it fails on the specific
		// key it wanted, which is the same error it would get for a typo.
	} else {
		// LEGACY (v1): node-controller renders the infrastructure MachineTemplate and its
		// instance-class checksum from the cloud-provider CAPI template secret (published at the
		// 030 step), so it no longer waits for helm. The checksum must stay byte-identical to
		// helm's former output, otherwise the template name changes and existing nodes roll.
		//
		// The templates read .nodeGroup.<field>: text/template resolves a lowercase name on a map
		// only, so the resolved NodeGroup is serialized here and nowhere else.
		nodeGroupValues = resolved.ToMap()
		machineTemplateTpl = inputs.LegacyMachineTemplate
		checksum, err = machineclass.RenderChecksum(inputs.LegacyChecksum, nodeGroupValues, provider.LegacyValues)
		if err != nil {
			return fmt.Errorf("render CAPI instance-class checksum for NodeGroup %s: %w", ng.Name, err)
		}
	}

	clusterUUID := provider.Cluster.UUID
	podSubnet := provider.Cluster.PodSubnet
	instancePrefix := provider.Prefix

	minReplicas := ng.Spec.CloudInstances.MinPerZone
	maxReplicas := ng.Spec.CloudInstances.MaxPerZone
	maxSurge := intOrDefault(ng.Spec.CloudInstances.MaxSurgePerZone, 1)
	maxUnavailable := intOrDefault(ng.Spec.CloudInstances.MaxUnavailablePerZone, 0)

	// Same falsy-zero rule as intOrDefault above: helm branched on
	// `{{- if $ng.nodeDrainTimeoutSecond }}`, so an explicit 0 kept the default.
	drainTimeout := 600
	if ng.Spec.NodeDrainTimeoutSecond != nil && *ng.Spec.NodeDrainTimeoutSecond > 0 {
		drainTimeout = *ng.Spec.NodeDrainTimeoutSecond
	}

	infraGV, err := schema.ParseGroupVersion(registration.CAPIMachineTemplateAPIVersion)
	if err != nil {
		return fmt.Errorf("parse capiMachineTemplateAPIVersion %q: %w", registration.CAPIMachineTemplateAPIVersion, err)
	}
	infraAPIGroup := infraGV.Group
	infraGVK := infraGV.WithKind(registration.CAPIMachineTemplateKind)

	// An immutable group's MachineDeployments reference a NodeBootstrapConfig
	// template through bootstrap.configRef, so it has to exist before them or
	// CAPI cannot resolve the reference. One template per group, all zones.
	if deckhousev1.IsDeckhouseEngine(ng.Spec.SystemType) {
		tmpl := buildNodeBootstrapConfigTemplate(ng)
		if err := r.Client.Patch(ctx, tmpl, client.Apply, client.FieldOwner("node-controller"), client.ForceOwnership); err != nil {
			return fmt.Errorf("apply NodeBootstrapConfigTemplate %s: %w", ng.Name, err)
		}
	}

	desiredMDNames := make(map[string]struct{}, len(zones))
	desiredTemplateNames := make(map[string]struct{}, len(zones))

	for _, zone := range zones {
		mdSuffix := ngcommon.MachineDeploymentSuffix(ng.Name, clusterUUID, zone)
		mdName := ngcommon.MachineDeploymentName(instancePrefix, ng.Name, clusterUUID, zone)
		desiredMDNames[mdName] = struct{}{}

		// The bootstrap Secret gets a stable per-zone name, the suffix ($ng-$zone_hash).
		// resolveBootstrapSecretName may override it to keep an already-created
		// MachineDeployment on its legacy name.
		existingMD, err := r.readExistingCAPIMachineDeployment(ctx, mdName)
		if err != nil {
			return err
		}
		bootstrapSecretName := resolveBootstrapSecretName(existingMD, mdSuffix)

		renderData := provider.RenderData()
		renderData.InstanceClass = instanceClassSpec
		renderData.Zone = zone
		renderData.NodeGroupName = ng.Name

		var templateName string
		if template != nil {
			currentTemplateName := ""
			if existingMD != nil {
				currentTemplateName = existingMD.infraTemplateName
			}
			templateName, err = r.ensureMachineTemplateGeneration(ctx, machineTemplateGeneration{
				ng:          ng,
				template:    template,
				data:        renderData,
				rolloutID:   resolved.ManualRolloutID,
				currentName: currentTemplateName,
				// The zone suffix is the one the MachineDeployment already carries, so the two
				// line up by eye in kubectl output.
				baseName: mdSuffix,
				gvk:      infraGVK,
			})
			if err != nil {
				return err
			}
		} else {
			templateName = fmt.Sprintf("%s-%s", ng.Name, sha256Hash(clusterUUID+zone+checksum))
			if err := r.applyCAPIMachineTemplate(ctx, machineTemplateTpl, provider.LegacyValues, nodeGroupValues, clusterUUID, podSubnet, zone, templateName, checksum); err != nil {
				return err
			}
		}
		desiredTemplateNames[templateName] = struct{}{}

		desired := desiredReplicas(existingMD, minReplicas, maxReplicas)

		md, autoscaler := buildCAPIMachineDeployment(capiMDInput{
			ng:                  ng,
			resolved:            resolved,
			mdName:              mdName,
			templateName:        templateName,
			bootstrapSecretName: bootstrapSecretName,
			clusterName:         registration.CAPIClusterName,
			infraAPIGroup:       infraAPIGroup,
			infraKind:           registration.CAPIMachineTemplateKind,
			desired:             desired,
			minReplicas:         minReplicas,
			maxReplicas:         maxReplicas,
			maxSurge:            int32(maxSurge),
			maxUnavailable:      int32(maxUnavailable),
			drainTimeout:        drainTimeout,
		})
		if autoscaler.CapacityMissing {
			// Check #3 keeps a group that scales from zero from getting this far; a group with nodes
			// is applied without a template node, and its NodeGroup carries a warning about it.
			logger.V(1).Info("CAPI MachineDeployment carries no capacity annotations: node capacity is not resolved",
				"name", mdName, "zone", zone)
		}

		mdSpec := md.Object["spec"].(map[string]interface{})
		if template != nil {
			if err := template.ApplyMachineDeploymentFields(mdSpec, renderData); err != nil {
				return fmt.Errorf("apply provider MachineDeployment fields for %s: %w", mdName, err)
			}
		}
		// The v1 spec patch is applied whatever the contract version: a provider that has migrated
		// stops publishing capiMachineDeploymentSpecPatch, which makes this a no-op, and one that
		// has not still needs it. Keeping the two independent is what lets a provider migrate the
		// template without touching its registration secret in the same release.
		if err := applyMachineDeploymentSpecPatch(
			mdSpec,
			registration.CAPIMachineDeploymentSpecPatch,
			map[string]string{
				"bootstrapSecretName": bootstrapSecretName,
				"clusterName":         registration.CAPIClusterName,
				"mdName":              mdName,
				"nodeGroupName":       ng.Name,
				"templateName":        templateName,
				"zone":                zone,
			},
		); err != nil {
			return fmt.Errorf("apply provider MachineDeployment spec patch for %s: %w", mdName, err)
		}

		if err := r.Client.Patch(ctx, md, client.Apply, client.FieldOwner("node-controller"), client.ForceOwnership); err != nil {
			return fmt.Errorf("apply CAPI MachineDeployment %s: %w", mdName, err)
		}
		logger.Info("applied CAPI MachineTemplate + MachineDeployment", "name", mdName, "zone", zone)
	}

	if err := r.pruneStaleCAPI(ctx, ng.Name, infraGVK, desiredMDNames, desiredTemplateNames); err != nil {
		return err
	}

	return nil
}

// buildNodeBootstrapConfigTemplate renders the per-group bootstrap template a
// MachineDeployment points at. Deliberately thin: the bootstrap controller
// renders userdata from live state; the node-group label is copied onto clones.
func buildNodeBootstrapConfigTemplate(ng *deckhousev1.NodeGroup) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "bootstrap.deckhouse.io/v1alpha1",
		"kind":       "NodeBootstrapConfigTemplate",
		"metadata": map[string]interface{}{
			"name":      ng.Name,
			"namespace": common.MachineNamespace,
			"labels": map[string]interface{}{
				"heritage":   "deckhouse",
				"module":     "node-manager",
				"node-group": ng.Name,
			},
		},
		"spec": map[string]interface{}{
			"template": map[string]interface{}{
				"metadata": map[string]interface{}{
					"labels": map[string]interface{}{"node-group": ng.Name},
				},
				"spec": map[string]interface{}{},
			},
		},
	}}
}

func buildStaticMachineTemplate(ng *deckhousev1.NodeGroup) (*unstructured.Unstructured, error) {
	// One map instance per placement — see buildCAPIMachineDeployment: a shared map lets any
	// later merge into spec write through into the object's own metadata.labels.
	labels := func() map[string]interface{} {
		return map[string]interface{}{
			"heritage":                               "deckhouse",
			"module":                                 "node-manager",
			ngcommon.MachineDeploymentNodeGroupLabel: ng.Name,
		}
	}

	templateSpec := map[string]interface{}{}
	if ls := ng.Spec.StaticInstances.LabelSelector; ls != nil {
		m, err := runtime.DefaultUnstructuredConverter.ToUnstructured(ls)
		if err != nil {
			return nil, fmt.Errorf("convert staticInstances.labelSelector for NodeGroup %s: %w", ng.Name, err)
		}
		templateSpec["labelSelector"] = m
	}

	return &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "infrastructure.cluster.x-k8s.io/v1alpha1",
		"kind":       "StaticMachineTemplate",
		"metadata": map[string]interface{}{
			"name":      ng.Name,
			"namespace": common.MachineNamespace,
			"labels":    labels(),
		},
		"spec": map[string]interface{}{
			"template": map[string]interface{}{
				"metadata": map[string]interface{}{
					"labels": labels(),
				},
				"spec": templateSpec,
			},
		},
	}}, nil
}

func (r *MachineDeploymentReconciler) reconcileStaticMDRendered(ctx context.Context, ng *deckhousev1.NodeGroup) error {
	logger := log.FromContext(ctx)

	smt, err := buildStaticMachineTemplate(ng)
	if err != nil {
		return err
	}
	if err := r.Client.Patch(ctx, smt, client.Apply, client.FieldOwner("node-controller"), client.ForceOwnership); err != nil {
		return fmt.Errorf("apply StaticMachineTemplate %s: %w", ng.Name, err)
	}

	md := buildStaticMD(ng)
	if err := r.Client.Patch(ctx, md, client.Apply, client.FieldOwner("node-controller"), client.ForceOwnership); err != nil {
		return fmt.Errorf("apply static MachineDeployment %s: %w", ng.Name, err)
	}
	logger.Info("applied static MachineTemplate + MachineDeployment", "name", ng.Name)
	return nil
}

func applyMachineDeploymentSpecPatch(spec map[string]interface{}, rawPatch string, vars map[string]string) error {
	if strings.TrimSpace(rawPatch) == "" {
		return nil
	}

	patch := map[string]interface{}{}
	if err := sigsyaml.Unmarshal([]byte(substitutePatchVariables(rawPatch, vars)), &patch); err != nil {
		return fmt.Errorf("unmarshal spec patch: %w", err)
	}

	deepMergeMaps(spec, patch)
	return nil
}

func substitutePatchVariables(raw string, vars map[string]string) string {
	if len(vars) == 0 {
		return raw
	}

	keys := make([]string, 0, len(vars))
	for k := range vars {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	replacements := make([]string, 0, len(keys)*2)
	for _, k := range keys {
		replacements = append(replacements, "${"+k+"}", vars[k])
	}

	return strings.NewReplacer(replacements...).Replace(raw)
}

func deepMergeMaps(dst, src map[string]interface{}) {
	for k, v := range src {
		srcMap, srcIsMap := v.(map[string]interface{})
		if !srcIsMap {
			dst[k] = v
			continue
		}

		dstMap, dstIsMap := dst[k].(map[string]interface{})
		if !dstIsMap {
			dst[k] = srcMap
			continue
		}

		deepMergeMaps(dstMap, srcMap)
	}
}
