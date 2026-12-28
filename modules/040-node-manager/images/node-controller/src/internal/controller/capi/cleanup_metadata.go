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
	"slices"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"

	deckhousev1 "github.com/deckhouse/node-controller/api/deckhouse.io/v1"
	"github.com/deckhouse/node-controller/internal/cloudprovider"
	"github.com/deckhouse/node-controller/internal/common"
	ngcommon "github.com/deckhouse/node-controller/internal/controller/nodegroup/common"
)

const (
	cleanupEngineAnnotation           = "node-manager.deckhouse.io/cleanup-engine"
	cleanupTemplateGVKAnnotation      = "node-manager.deckhouse.io/cleanup-template-gvk"
	cleanupMachineClassKindAnnotation = "node-manager.deckhouse.io/cleanup-machine-class-kind"
)

func (r *MachineDeploymentReconciler) persistCleanupMetadata(
	ctx context.Context,
	ng *deckhousev1.NodeGroup,
	engine string,
	registration cloudprovider.Registration,
) error {
	annotations := map[string]string{cleanupEngineAnnotation: strings.ToLower(engine)}
	if registration.CAPIMachineTemplateAPIVersion != "" && registration.CAPIMachineTemplateKind != "" {
		target := registration.CAPIMachineTemplateAPIVersion + "/" + registration.CAPIMachineTemplateKind
		annotations[cleanupTemplateGVKAnnotation] = mergeCleanupTarget(ng.Annotations[cleanupTemplateGVKAnnotation], target)
	}

	if registration.MachineClassKind != "" {
		annotations[cleanupMachineClassKindAnnotation] = mergeCleanupTarget(
			ng.Annotations[cleanupMachineClassKindAnnotation], registration.MachineClassKind,
		)
	}

	return patchCleanupAnnotations(ctx, r.Client, ng, annotations)
}

func patchCleanupAnnotations(
	ctx context.Context,
	writer client.Writer,
	ng *deckhousev1.NodeGroup,
	desired map[string]string,
) error {
	updated := ng.DeepCopy()
	if updated.Annotations == nil {
		updated.Annotations = make(map[string]string)
	}

	changed := false

	for key, value := range desired {
		if value == "" || updated.Annotations[key] == value {
			continue
		}

		updated.Annotations[key] = value
		changed = true
	}

	if !changed {
		return nil
	}

	if err := writer.Patch(ctx, updated, client.MergeFrom(ng)); err != nil {
		return fmt.Errorf("save cleanup metadata for NodeGroup %s: %w", ng.Name, err)
	}

	*ng = *updated

	return nil
}

func mergeCleanupTarget(existing, target string) string {
	if existing == "" {
		return target
	}

	for value := range strings.SplitSeq(existing, ",") {
		if strings.TrimSpace(value) == target {
			return existing
		}
	}

	return existing + "," + target
}

func (r *MachineDeploymentReconciler) registrationForCleanup(
	ctx context.Context,
	ng *deckhousev1.NodeGroup,
) ([]cloudprovider.Registration, error) {
	registration, err := r.prepareCleanupRegistration(ctx, ng, cloudprovider.Registration{})
	if err != nil {
		return nil, err
	}

	if ng.Spec.NodeType != deckhousev1.NodeTypeCloudEphemeral {
		return []cloudprovider.Registration{registration}, nil
	}

	targets, err := cleanupTargetsFromAnnotations(ng.Annotations)
	if err != nil {
		return nil, err
	}

	if hasCleanupTarget(targets, true) && hasCleanupTarget(targets, false) {
		return targets, nil
	}

	catalog, err := cloudprovider.GetCatalogWithSecrets(ctx, r.Client, cloudprovider.SecretReader{Reader: r.APIReader})
	if err != nil {
		if len(targets) > 0 {
			return targets, nil
		}

		return nil, err
	}

	enriched := cloudprovider.Registration{}

	catalogRegistration := catalog.ByNodeGroup(ng)
	if !hasCleanupTarget(targets, true) && catalogRegistration.CAPIMachineTemplateAPIVersion != "" &&
		catalogRegistration.CAPIMachineTemplateKind != "" {
		enriched.CAPIMachineTemplateAPIVersion = catalogRegistration.CAPIMachineTemplateAPIVersion
		enriched.CAPIMachineTemplateKind = catalogRegistration.CAPIMachineTemplateKind
	}

	if !hasCleanupTarget(targets, false) {
		enriched.MachineClassKind = catalogRegistration.MachineClassKind
	}

	if enriched.CAPIMachineTemplateKind != "" || enriched.MachineClassKind != "" {
		if err := r.persistCleanupMetadata(ctx, ng, ng.Annotations[cleanupEngineAnnotation], enriched); err != nil {
			return nil, err
		}

		targets, err = cleanupTargetsFromAnnotations(ng.Annotations)
		if err != nil {
			return nil, err
		}
	}

	if len(targets) == 0 {
		return nil, fmt.Errorf("no cleanup targets recovered for NodeGroup %s and provider catalog is empty", ng.Name)
	}

	return targets, nil
}

func hasCleanupTarget(targets []cloudprovider.Registration, capi bool) bool {
	for _, target := range targets {
		if capi && target.CAPIMachineTemplateKind != "" || !capi && target.MachineClassKind != "" {
			return true
		}
	}

	return false
}

func cleanupTargetsFromAnnotations(annotations map[string]string) ([]cloudprovider.Registration, error) {
	var targets []cloudprovider.Registration

	if raw := annotations[cleanupTemplateGVKAnnotation]; raw != "" {
		for value := range strings.SplitSeq(raw, ",") {
			gvk, err := parseCleanupGVK(strings.TrimSpace(value))
			if err != nil {
				return nil, err
			}

			targets = append(targets, cloudprovider.Registration{
				CAPIMachineTemplateAPIVersion: gvk.GroupVersion().String(),
				CAPIMachineTemplateKind:       gvk.Kind,
			})
		}
	}

	if raw := annotations[cleanupMachineClassKindAnnotation]; raw != "" {
		for value := range strings.SplitSeq(raw, ",") {
			kind, err := parseCleanupMachineClassKind(strings.TrimSpace(value))
			if err != nil {
				return nil, err
			}

			targets = append(targets, cloudprovider.Registration{MachineClassKind: kind})
		}
	}

	return targets, nil
}

func (r *MachineDeploymentReconciler) prepareCleanupRegistration(
	ctx context.Context,
	ng *deckhousev1.NodeGroup,
	registration cloudprovider.Registration,
) (cloudprovider.Registration, error) {
	if err := applyCleanupAnnotations(&registration, ng.Annotations); err != nil {
		return registration, err
	}

	if ng.Spec.NodeType != deckhousev1.NodeTypeCloudEphemeral {
		return registration, nil
	}

	desired := make(map[string]string)

	templates, err := r.recoverTemplateGVKs(ctx, ng.Name)
	if err != nil {
		return registration, err
	}

	if len(templates) > 0 {
		annotation := ng.Annotations[cleanupTemplateGVKAnnotation]
		if annotation == "" {
			registration.CAPIMachineTemplateAPIVersion = templates[0].GroupVersion().String()
			registration.CAPIMachineTemplateKind = templates[0].Kind
		}

		for _, gvk := range templates {
			annotation = mergeCleanupTarget(annotation, gvk.GroupVersion().String()+"/"+gvk.Kind)
		}

		desired[cleanupTemplateGVKAnnotation] = annotation
		if ng.Annotations[cleanupEngineAnnotation] == "" {
			desired[cleanupEngineAnnotation] = cloudprovider.EngineCAPI
		}
	}

	kinds, err := r.recoverMachineClassKinds(ctx, ng.Name)
	if err != nil {
		return registration, err
	}

	if len(kinds) > 0 {
		annotation := ng.Annotations[cleanupMachineClassKindAnnotation]
		if annotation == "" {
			registration.MachineClassKind = kinds[0]
		}

		for _, kind := range kinds {
			annotation = mergeCleanupTarget(annotation, kind)
		}

		desired[cleanupMachineClassKindAnnotation] = annotation
		if ng.Annotations[cleanupEngineAnnotation] == "" && desired[cleanupEngineAnnotation] == "" {
			desired[cleanupEngineAnnotation] = cloudprovider.EngineMCM
		}
	}

	if err := patchCleanupAnnotations(ctx, r.Client, ng, desired); err != nil {
		return registration, err
	}

	return registration, nil
}

func applyCleanupAnnotations(registration *cloudprovider.Registration, annotations map[string]string) error {
	if raw := annotations[cleanupTemplateGVKAnnotation]; raw != "" {
		gvk, err := parseCleanupGVK(strings.TrimSpace(strings.Split(raw, ",")[0]))
		if err != nil {
			return err
		}

		registration.CAPIMachineTemplateAPIVersion = gvk.GroupVersion().String()
		registration.CAPIMachineTemplateKind = gvk.Kind
	}

	if kinds := annotations[cleanupMachineClassKindAnnotation]; kinds != "" {
		first, _, _ := strings.Cut(kinds, ",")
		kind, err := parseCleanupMachineClassKind(strings.TrimSpace(first))
		if err != nil {
			return err
		}

		registration.MachineClassKind = kind
	}

	return nil
}

func parseCleanupGVK(raw string) (schema.GroupVersionKind, error) {
	separator := strings.LastIndex(raw, "/")
	if separator < 1 || separator == len(raw)-1 {
		return schema.GroupVersionKind{}, fmt.Errorf("parse cleanup template GVK %q", raw)
	}

	gv, err := schema.ParseGroupVersion(raw[:separator])
	if err != nil {
		return schema.GroupVersionKind{}, fmt.Errorf("parse cleanup template GVK %q: %w", raw, err)
	}

	kind := raw[separator+1:]
	if !isAllowedCleanupTemplateGroup(gv.Group) || len(validation.IsDNS1035Label(gv.Version)) != 0 ||
		!strings.HasSuffix(kind, "Template") || kind == "Template" ||
		kind[0] < 'A' || kind[0] > 'Z' || len(validation.IsDNS1035Label(strings.ToLower(kind))) != 0 {
		return schema.GroupVersionKind{}, fmt.Errorf("invalid cleanup template GVK %q", raw)
	}

	return gv.WithKind(kind), nil
}

func isAllowedCleanupTemplateGroup(group string) bool {
	if group == "" || !strings.Contains(group, ".") || len(validation.IsDNS1123Subdomain(group)) != 0 {
		return false
	}
	switch group {
	case "machine.sapcloud.io", "deckhouse.io", "cluster.x-k8s.io":
		return false
	}
	if group == "k8s.io" || strings.HasSuffix(group, ".k8s.io") {
		return strings.HasSuffix(group, ".cluster.x-k8s.io")
	}
	return true
}

func parseCleanupMachineClassKind(kind string) (string, error) {
	if !strings.HasSuffix(kind, "MachineClass") || len(validation.IsDNS1035Label(strings.ToLower(kind))) != 0 {
		return "", fmt.Errorf("invalid cleanup MachineClass kind %q", kind)
	}

	return kind, nil
}

func (r *MachineDeploymentReconciler) recoverTemplateGVKs(
	ctx context.Context,
	ngName string,
) ([]schema.GroupVersionKind, error) {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(schema.GroupVersionKind{Group: "cluster.x-k8s.io", Version: "v1beta2", Kind: "MachineDeploymentList"})

	if err := r.APIReader.List(ctx, list, client.InNamespace(common.MachineNamespace),
		client.MatchingLabels{ngcommon.MachineDeploymentNodeGroupLabel: ngName}); err != nil {
		if meta.IsNoMatchError(err) || apierrors.IsNotFound(err) {
			return nil, nil
		}

		return nil, fmt.Errorf("list live CAPI MachineDeployments for NodeGroup %s: %w", ngName, err)
	}

	var resolved []schema.GroupVersionKind

	for i := range list.Items {
		gvk, err := r.templateGVKFromMachineDeployment(&list.Items[i])
		if err != nil {
			return nil, err
		}

		if _, err := parseCleanupGVK(gvk.GroupVersion().String() + "/" + gvk.Kind); err != nil {
			return nil, err
		}

		if !slices.Contains(resolved, gvk) {
			resolved = append(resolved, gvk)
		}
	}

	return resolved, nil
}

func (r *MachineDeploymentReconciler) templateGVKFromMachineDeployment(
	md *unstructured.Unstructured,
) (schema.GroupVersionKind, error) {
	path := []string{"spec", "template", "spec", "infrastructureRef"}

	kind, _, err := unstructured.NestedString(md.Object, append(path, "kind")...)
	if err != nil {
		return schema.GroupVersionKind{}, fmt.Errorf("resolve infrastructureRef kind of MachineDeployment %s: %w", md.GetName(), err)
	}

	if kind == "" {
		return schema.GroupVersionKind{}, fmt.Errorf("resolve infrastructureRef kind of MachineDeployment %s: kind is empty", md.GetName())
	}

	apiVersion, _, err := unstructured.NestedString(md.Object, append(path, "apiVersion")...)
	if err != nil {
		return schema.GroupVersionKind{}, fmt.Errorf("resolve infrastructureRef apiVersion of MachineDeployment %s: %w", md.GetName(), err)
	}

	apiGroup, _, err := unstructured.NestedString(md.Object, append(path, "apiGroup")...)
	if err != nil {
		return schema.GroupVersionKind{}, fmt.Errorf("resolve infrastructureRef apiGroup of MachineDeployment %s: %w", md.GetName(), err)
	}

	if apiGroup == "" {
		apiGroup = "infrastructure.cluster.x-k8s.io"
	}

	if apiVersion != "" {
		gv, err := schema.ParseGroupVersion(apiVersion)
		if err != nil {
			return schema.GroupVersionKind{}, fmt.Errorf("resolve infrastructureRef of MachineDeployment %s: %w", md.GetName(), err)
		}

		if gv.Group == "" {
			gv.Group = apiGroup
		}

		return gv.WithKind(kind), nil
	}

	if r.Mapper == nil {
		return schema.GroupVersionKind{}, fmt.Errorf("resolve served kind %s/%s of MachineDeployment %s: RESTMapper is unavailable", apiGroup, kind, md.GetName())
	}

	mapping, err := r.Mapper.RESTMapping(schema.GroupKind{Group: apiGroup, Kind: kind})
	if err != nil {
		return schema.GroupVersionKind{}, fmt.Errorf("resolve served kind %s/%s of MachineDeployment %s: %w", apiGroup, kind, md.GetName(), err)
	}

	return mapping.GroupVersionKind, nil
}

func (r *MachineDeploymentReconciler) recoverMachineClassKinds(ctx context.Context, ngName string) ([]string, error) {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(schema.GroupVersionKind{Group: "machine.sapcloud.io", Version: "v1alpha1", Kind: "MachineDeploymentList"})

	if err := r.APIReader.List(ctx, list, client.InNamespace(common.MachineNamespace),
		client.MatchingLabels{ngcommon.MachineDeploymentNodeGroupLabel: ngName}); err != nil {
		if meta.IsNoMatchError(err) || apierrors.IsNotFound(err) {
			return nil, nil
		}

		return nil, fmt.Errorf("list live MCM MachineDeployments for NodeGroup %s: %w", ngName, err)
	}

	var kinds []string

	for i := range list.Items {
		value, _, err := unstructured.NestedString(list.Items[i].Object, "spec", "template", "spec", "class", "kind")
		if err != nil {
			return nil, fmt.Errorf("resolve MachineClass kind of MachineDeployment %s: %w", list.Items[i].GetName(), err)
		}

		kind, err := parseCleanupMachineClassKind(value)
		if err != nil {
			return nil, fmt.Errorf("resolve MachineClass kind of MachineDeployment %s: %w", list.Items[i].GetName(), err)
		}

		if !slices.Contains(kinds, kind) {
			kinds = append(kinds, kind)
		}
	}

	return kinds, nil
}
