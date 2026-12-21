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

package startup

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	admissionv1 "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"controller/apis/deckhouse.io/v1alpha2"
)

// ManagementGate is stricter than PreviousPods. Its timeout never admits new
// management operations, and an old revision must stop serving first. Do not
// block the readiness probe: the chart installs webhook rules after rollout.
type ManagementGate struct {
	Reader          client.Reader
	Namespace, Pod  string
	mu              sync.Mutex
	checked, stable time.Time
	snapshot        string
	lastErr         error
}

const (
	managerService = "multitenancy-manager"
	webhookName    = "d8-multitenancy-manager-webhook"
)

func (g *ManagementGate) Check(ctx context.Context) error {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if time.Since(g.checked) < 2*time.Second {
		return g.lastErr
	}
	snapshot, err := g.configuration(ctx)
	now := time.Now()
	if err != nil || snapshot != g.snapshot {
		g.snapshot = snapshot
		g.stable = now
	}
	// Wait past the maximum admission timeout for in-flight requests to finish.
	if err == nil && now.Sub(g.stable) < 30*time.Second {
		err = fmt.Errorf("waiting for the management webhooks to finish switching revisions")
	}
	g.checked = now
	g.lastErr = err
	return err
}

func (g *ManagementGate) configuration(ctx context.Context) (string, error) {
	crd := new(apiextensionsv1.CustomResourceDefinition)
	if err := g.Reader.Get(ctx, client.ObjectKey{Name: "projects.deckhouse.io"}, crd); err != nil {
		return "", err
	}
	conversion := crd.Spec.Conversion
	if conversion == nil || conversion.Strategy != apiextensionsv1.WebhookConverter || conversion.Webhook == nil || conversion.Webhook.ClientConfig == nil || len(conversion.Webhook.ClientConfig.CABundle) == 0 {
		return "", fmt.Errorf("project conversion is not configured")
	}
	versions := 0
	for _, v := range crd.Spec.Versions {
		if v.Name != "v1alpha2" && v.Name != "v1alpha3" {
			continue
		}
		if !v.Served || v.Schema == nil || v.Schema.OpenAPIV3Schema == nil {
			continue
		}
		schema := v.Schema.OpenAPIV3Schema.Properties
		fields := schema["spec"].Properties
		if managementRules(v.Schema.OpenAPIV3Schema) && fields["managementMode"].Type == "string" && fields["projectTemplateName"].Default == nil && schema["status"].Properties["namespaceUID"].Type == "string" && schema["status"].Properties["namespaceModeMigration"].Type == "object" {
			versions++
		}
	}
	if versions != 2 {
		return "", fmt.Errorf("both Project schemas must support namespace management")
	}
	// An empty LIST never calls conversion. Project initialization creates the
	// virtual projects independently of this gate, even on a fresh install.
	sample := new(v1alpha2.ProjectList)
	if err := g.Reader.List(ctx, sample, client.Limit(1)); err != nil {
		return "", fmt.Errorf("read the converted Project API: %w", err)
	}
	if len(sample.Items) == 0 {
		return "", fmt.Errorf("waiting for a converted Project")
	}
	var mutating admissionv1.MutatingWebhookConfiguration
	var validating admissionv1.ValidatingWebhookConfiguration
	if err := g.Reader.Get(ctx, client.ObjectKey{Name: webhookName}, &mutating); err != nil {
		return "", err
	}
	if err := g.Reader.Get(ctx, client.ObjectKey{Name: webhookName}, &validating); err != nil {
		return "", err
	}
	paths := map[string]bool{}
	check := func(c admissionv1.WebhookClientConfig, policy *admissionv1.FailurePolicyType) {
		svc := c.Service
		if svc != nil && svc.Name == managerService && svc.Namespace == g.Namespace && svc.Path != nil && len(c.CABundle) > 0 && (policy == nil || *policy == admissionv1.Fail) {
			paths[*svc.Path] = true
		}
	}
	for _, hook := range mutating.Webhooks {
		check(hook.ClientConfig, hook.FailurePolicy)
	}
	for _, hook := range validating.Webhooks {
		check(hook.ClientConfig, hook.FailurePolicy)
	}
	for _, path := range []string{"/mutate/v1alpha3/projects/management", "/validate/v1alpha3/projects", "/validate/v1alpha3/projects/status", "/validate/v1alpha3/projects/delete", "/validate/v1alpha3/projectnamespaces"} {
		if !paths[path] {
			return "", fmt.Errorf("required project webhook %s is not ready", path)
		}
	}
	pods := new(corev1.PodList)
	if err := g.Reader.List(ctx, pods, client.InNamespace(g.Namespace), client.MatchingLabels{"app": managerService}); err != nil {
		return "", err
	}
	endpoints := new(discoveryv1.EndpointSliceList)
	if err := g.Reader.List(ctx, endpoints, client.InNamespace(g.Namespace), client.MatchingLabels{discoveryv1.LabelServiceName: managerService}); err != nil {
		return "", err
	}
	revision, err := servingPods(g.Pod, pods.Items, endpoints.Items)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s/%s/%s/%s", crd.ResourceVersion, mutating.ResourceVersion, validating.ResourceVersion, revision), nil
}

// A partially installed schema must not be mistaken for a complete rollout.
func managementRules(schema *apiextensionsv1.JSONSchemaProps) bool {
	hasRule := func(field string) bool {
		return slices.ContainsFunc(schema.XValidations, func(rule apiextensionsv1.ValidationRule) bool {
			return strings.Contains(rule.Rule, "self.spec.managementMode") && strings.Contains(rule.Rule, field)
		})
	}
	spec := schema.Properties["spec"]
	return hasRule("oldSelf.spec.managementMode") && hasRule("self.status.namespaceUID") && hasRule(`self.spec.projectTemplateName != ""`) &&
		slices.ContainsFunc(spec.AnyOf, func(option apiextensionsv1.JSONSchemaProps) bool {
			limit := option.Properties["parameters"].MaxProperties
			return limit != nil && *limit == 0
		}) && slices.ContainsFunc(spec.AnyOf, func(option apiextensionsv1.JSONSchemaProps) bool {
		min := option.Properties["projectTemplateName"].MinLength
		return slices.Contains(option.Required, "projectTemplateName") && min != nil && *min > 0
	})
}

func servingPods(self string, pods []corev1.Pod, endpoints []discoveryv1.EndpointSlice) (string, error) {
	revision := ""
	current := false
	ready := map[types.UID]bool{}

	for i := range pods {
		p := &pods[i]
		if p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
			continue
		}
		hash := p.Labels["pod-template-hash"]
		if hash == "" || revision != "" && hash != revision || p.UID == "" {
			return "", fmt.Errorf("controller pods have not converged on a ready revision")
		}
		revision = hash
		ready[p.UID] = p.DeletionTimestamp.IsZero() && slices.ContainsFunc(p.Status.Conditions, func(c corev1.PodCondition) bool { return c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue })
		current = current || (p.Name == self && ready[p.UID])
	}
	if !current {
		return "", fmt.Errorf("current controller pod is not ready")
	}
	served := map[types.UID]bool{}
	for _, slice := range endpoints {
		for _, ep := range slice.Endpoints {
			if ep.TargetRef == nil || ep.Conditions.Ready == nil {
				return "", fmt.Errorf("a webhook endpoint has no pod identity or readiness")
			}
			live, known := ready[ep.TargetRef.UID]
			if known && !live && !*ep.Conditions.Ready {
				continue
			}
			if !live || !*ep.Conditions.Ready || ep.Conditions.Terminating != nil && *ep.Conditions.Terminating {
				return "", fmt.Errorf("a webhook endpoint is not ready or belongs to another revision")
			}
			served[ep.TargetRef.UID] = true
		}
	}
	for uid, live := range ready {
		if live && !served[uid] {
			return "", fmt.Errorf("waiting for all ready controller webhook endpoints")
		}
	}
	// A replacement of a non-serving peer from this same revision does
	// not require another admission drain interval.
	return revision, nil
}

// Start warms the admission gate on every replica. A follower may serve the
// first request after upgrade, even though it has not reconciled any project.
func (g *ManagementGate) Start(ctx context.Context) error {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for g.Check(ctx) != nil {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
	return nil
}

func (*ManagementGate) NeedLeaderElection() bool { return false }
