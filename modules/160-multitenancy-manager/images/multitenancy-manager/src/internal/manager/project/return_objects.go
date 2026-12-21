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

package project

import (
	"fmt"

	corev1 "k8s.io/api/core/v1"
	netv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	"controller/apis/deckhouse.io/v1alpha1"
	"controller/apis/deckhouse.io/v1alpha2"
	"controller/apis/deckhouse.io/v1alpha3"
	"controller/internal/helm"
	"controller/internal/render"
)

type returnedObject struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	UID     string `json:"uid"`
	Version string `json:"version"`
}

type returnRender struct {
	raw      string
	legacy   *v1alpha1.ProjectTemplate
	children map[string]*unstructured.Unstructured
}

func renderTransfer(h helmClient, p *v1alpha3.Project, ns *corev1.Namespace, tpl *v1alpha2.ProjectTemplate) (returnRender, error) {
	r := returnRender{children: make(map[string]*unstructured.Unstructured)}
	var err error
	if isStructured(tpl) {
		r.raw, err = render.ManifestsOnto(tpl, p, ns.Labels)
	} else {
		r.legacy = LegacyTemplate(tpl)
		if h == nil {
			return r, fmt.Errorf("the project template renderer is unavailable")
		}
		r.raw, err = h.RenderTemplate(p, r.legacy)
	}
	if err != nil {
		return r, fmt.Errorf("cannot render ProjectTemplate %q for the transfer", tpl.Name)
	}
	err = eachManifestObject(r.raw, func(o *unstructured.Unstructured) error {
		if o.GetAPIVersion() == "v1" && o.GetKind() == "Namespace" && o.GetName() == p.Name && o.GetNamespace() == "" {
			return nil
		}
		if o.GetNamespace() == "" {
			o.SetNamespace(p.Name)
		}
		if o.GetNamespace() != p.Name || o.GetName() == "" || o.GetAnnotations()["helm.sh/hook"] != "" || o.GetGenerateName() != "" {
			return fmt.Errorf("cannot transfer %s %q outside the main namespace or with hooks", o.GetKind(), o.GetName())
		}
		key := transferObjectKey(o)
		if _, ok := r.children[key]; ok {
			return fmt.Errorf("duplicate object %s", key)
		}
		r.children[key] = o
		return nil
	})
	return r, err
}

func transferObjectKey(o *unstructured.Unstructured) string {
	return o.GetAPIVersion() + "/" + o.GetKind() + "/" + o.GetName()
}

func transferSpec(o *unstructured.Unstructured) (any, error) {
	switch o.GetAPIVersion() + "/" + o.GetKind() {
	case "networking.k8s.io/v1/NetworkPolicy":
		var policy netv1.NetworkPolicy
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(o.Object, &policy); err != nil {
			return nil, fmt.Errorf("read NetworkPolicy: %w", err)
		}
		s := &policy.Spec
		if len(s.PolicyTypes) == 0 {
			s.PolicyTypes = []netv1.PolicyType{netv1.PolicyTypeIngress}
			if len(s.Egress) > 0 {
				s.PolicyTypes = append(s.PolicyTypes, netv1.PolicyTypeEgress)
			}
		}
		protocols := func(ports []netv1.NetworkPolicyPort) {
			for i := range ports {
				if ports[i].Protocol == nil {
					tcp := corev1.ProtocolTCP
					ports[i].Protocol = &tcp
				}
			}
		}
		for _, rule := range s.Ingress {
			protocols(rule.Ports)
		}
		for _, rule := range s.Egress {
			protocols(rule.Ports)
		}
		return s, nil
	case "v1/LimitRange":
		var limit corev1.LimitRange
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(o.Object, &limit); err != nil {
			return nil, fmt.Errorf("read LimitRange: %w", err)
		}
		for i := range limit.Spec.Limits {
			x := &limit.Spec.Limits[i]
			if x.Type != corev1.LimitTypeContainer {
				continue
			}
			if x.Default == nil {
				x.Default = corev1.ResourceList{}
			}
			if x.DefaultRequest == nil {
				x.DefaultRequest = corev1.ResourceList{}
			}
			for k, v := range x.Max {
				if _, ok := x.Default[k]; !ok {
					x.Default[k] = v
				}
			}
			for k, v := range x.Default {
				if _, ok := x.DefaultRequest[k]; !ok {
					x.DefaultRequest[k] = v
				}
			}
			for k, v := range x.Min {
				if _, ok := x.DefaultRequest[k]; !ok {
					x.DefaultRequest[k] = v
				}
			}
		}
		return &limit.Spec, nil
	default:
		return nil, fmt.Errorf("no safe handover for %s", transferObjectKey(o))
	}
}

func matchTransferObject(want, got *unstructured.Unstructured) error {
	a, err := transferSpec(want)
	if err != nil {
		return err
	}
	b, err := transferSpec(got)
	if err != nil {
		return err
	}
	if !equality.Semantic.DeepEqual(a, b) || !mapsContained(want.GetLabels(), got.GetLabels()) || !mapsContained(want.GetAnnotations(), got.GetAnnotations()) {
		return fmt.Errorf("%s differs from the rendered template", transferObjectKey(want))
	}
	if len(got.GetOwnerReferences()) != 0 || len(got.GetFinalizers()) != 0 || got.GetDeletionTimestamp() != nil {
		return fmt.Errorf("%s is terminating or has an external owner or finalizer", transferObjectKey(want))
	}
	return nil
}

func mapsContained(want, got map[string]string) bool {
	for k, v := range want {
		if actual, ok := got[k]; !ok || actual != v {
			return false
		}
	}
	return true
}

func ownedChild(p *v1alpha3.Project, o *unstructured.Unstructured) bool {
	labels, a := o.GetLabels(), o.GetAnnotations()
	ns, ok := a[helm.ResourceAnnotationReleaseNamespace]
	return labels[helm.ResourceLabelManagedBy] == helm.ManagedByHelm && ok && (ns == "" || ns == helm.ReleaseStorageNamespace) && a[helm.ResourceAnnotationReleaseName] == helm.ReleaseName(p.Name) &&
		labels[v1alpha3.ResourceLabelProject] == p.Name && labels[v1alpha3.ResourceLabelTemplate] == p.Spec.ProjectTemplateName && labels[v1alpha3.ResourceLabelHeritage] == v1alpha3.ResourceHeritageMultitenancy
}

func freeChild(o *unstructured.Unstructured) bool {
	for _, k := range []string{helm.ResourceLabelManagedBy, v1alpha3.ResourceLabelProject, v1alpha3.ResourceLabelTemplate, v1alpha3.ResourceLabelHeritage} {
		if _, ok := o.GetLabels()[k]; ok {
			return false
		}
	}
	for _, k := range []string{helm.ResourceAnnotationReleaseName, helm.ResourceAnnotationReleaseNamespace, helm.ResourcePolicy} {
		if _, ok := o.GetAnnotations()[k]; ok {
			return false
		}
	}
	return true
}

func releaseChild(o *unstructured.Unstructured) {
	labels, a := o.GetLabels(), o.GetAnnotations()
	for _, k := range []string{helm.ResourceLabelManagedBy, v1alpha3.ResourceLabelProject, v1alpha3.ResourceLabelTemplate, v1alpha3.ResourceLabelHeritage} {
		delete(labels, k)
	}
	delete(a, helm.ResourceAnnotationReleaseName)
	delete(a, helm.ResourceAnnotationReleaseNamespace)
	o.SetLabels(labels)
	o.SetAnnotations(a)
}

// Only the explicitly verified project history is eligible. In particular
// spec.manifests is a different writer, with a separate binding and inventory.
func (r returnRender) checkManifest(p *v1alpha3.Project, raw string) error {
	seen := map[string]bool{}
	err := eachManifestObject(raw, func(o *unstructured.Unstructured) error {
		key := transferObjectKey(o)
		want := r.children[key]
		if want == nil || o.GetNamespace() != p.Name || seen[key] || o.GetAnnotations()["helm.sh/hook"] != "" ||
			o.GetLabels()[v1alpha3.ResourceLabelProject] != p.Name || o.GetLabels()[v1alpha3.ResourceLabelTemplate] != p.Spec.ProjectTemplateName ||
			o.GetLabels()[v1alpha3.ResourceLabelHeritage] != v1alpha3.ResourceHeritageMultitenancy {
			return fmt.Errorf("unverified project release object %s", key)
		}
		seen[key] = true
		return matchTransferObject(want, o)
	})
	if err != nil {
		return err
	}
	if len(seen) != len(r.children) {
		return fmt.Errorf("the release inventory differs from the rendered template")
	}
	return nil
}
