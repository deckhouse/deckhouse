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

package main

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	admission "k8s.io/api/admissionregistration/v1"
	apps "k8s.io/api/apps/v1"
	batch "k8s.io/api/batch/v1"
	core "k8s.io/api/core/v1"
	rbac "k8s.io/api/rbac/v1"
	scheduling "k8s.io/api/scheduling/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/rest"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/controller-runtime/pkg/webhook"

	grants "controller/api/v1alpha1"
	policies "controller/api/v1alpha2"
	"controller/internal/jsonpath"
	"controller/internal/testutil"
	grantwebhooks "controller/internal/webhooks"
)

// Exercise both real admission handlers without the MTM controller or its leader lease.
func TestIndependentGrantAdmission(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("requires envtest binaries")
	}
	env := &envtest.Environment{UseExistingCluster: ptr.To(false)}
	for _, name := range []string{
		"projects",
		"multitenancy.deckhouse.io_clusterresourcegrantpolicies",
		"multitenancy.deckhouse.io_grantableclusterresourcedefinitions",
		"multitenancy.deckhouse.io_grantableclusterresourcereferences",
	} {
		env.CRDDirectoryPaths = append(env.CRDDirectoryPaths, testutil.ModuleFile(t, "crds/"+name+".yaml"))
	}
	cfg, err := env.Start()
	require.NoError(t, err)
	defer func() { require.NoError(t, env.Stop()) }()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	scheme, err := newScheme()
	require.NoError(t, err)
	require.NoError(t, scheduling.AddToScheme(scheme))
	require.NoError(t, batch.AddToScheme(scheme))
	admin, err := client.New(cfg, client.Options{Scheme: scheme})
	require.NoError(t, err)
	create := func(obj client.Object) {
		t.Helper()
		require.NoError(t, admin.Create(ctx, obj))
	}
	const ns = "tenant"
	create(&core.Namespace{ObjectMeta: meta.ObjectMeta{Name: ns, Labels: map[string]string{
		"projects.deckhouse.io/project": ns, "env": "test", "heritage": "multitenancy-manager",
		"projects.deckhouse.io/managed-through-namespace": "true",
	}}})
	create(&rbac.Role{
		ObjectMeta: meta.ObjectMeta{Name: "writer", Namespace: ns},
		Rules: []rbac.PolicyRule{
			{APIGroups: []string{"batch"}, Resources: []string{"jobs"}, Verbs: []string{"create"}},
			{APIGroups: []string{"apps"}, Resources: []string{"deployments"}, Verbs: []string{"create", "update"}},
			{APIGroups: []string{""}, Resources: []string{"pods", "services"}, Verbs: []string{"create", "update"}},
		},
	})
	create(&core.ServiceAccount{ObjectMeta: meta.ObjectMeta{Name: "default", Namespace: ns}})
	create(&rbac.RoleBinding{
		ObjectMeta: meta.ObjectMeta{Name: "writer", Namespace: ns},
		RoleRef:    rbac.RoleRef{APIGroup: rbac.GroupName, Kind: "Role", Name: "writer"},
		Subjects:   []rbac.Subject{{Kind: "ServiceAccount", Name: "writer", Namespace: ns}},
	})
	create(&scheduling.PriorityClass{ObjectMeta: meta.ObjectMeta{Name: "ordinary"}, Value: 100})
	for _, def := range testutil.RenderShipped[grants.GrantableClusterResourceDefinition](t, "GrantableClusterResourceDefinition") {
		if def.Name == "priorityclasses" || def.Name == "loadbalancerclasses" || def.Name == "runtimeclasses" {
			create(def)
		}
	}
	for _, ref := range testutil.RenderShipped[grants.GrantableClusterResourceReference](t, "GrantableClusterResourceReference") {
		switch ref.Name {
		case "priorityclasses-apps", "priorityclasses-pod", "priorityclasses-batch", "loadbalancerclasses-service", "runtimeclasses-core":
			create(ref)
		}
	}
	create(&policies.ClusterResourceGrantPolicy{
		ObjectMeta: meta.ObjectMeta{Name: "test"},
		Spec: policies.ClusterResourceGrantPolicySpec{
			NamespaceSelector: &meta.LabelSelector{MatchLabels: map[string]string{"env": "test"}},
			Resources:         []grants.GrantResource{{ResourceName: "priorityclasses", Allowed: []string{"ordinary"}, Default: "ordinary"}},
		},
	})
	// Run the backend with the chart's actual role, including discovered resource plurals.
	paths := []string{testutil.ModuleFile(t, "templates/multitenancy-manager-grant-admission/rbac-for-us.yaml")}
	values := map[string]any{
		"grantRoleUID": "role-uid", "grantNamespaceUID": "namespace-uid",
		"grantAdmissionCert": map[string]any{"ca": "test", "crt": "test", "key": "test"},
		"grantAdmissionResources": []any{
			map[string]any{"apiGroup": scheduling.GroupName, "resource": "priorityclasses"},
			map[string]any{"apiGroup": "node.k8s.io", "resource": "runtimeclasses"},
		},
	}
	roles := testutil.RenderTemplates[rbac.ClusterRole](t, "ClusterRole", paths, values)
	require.Len(t, roles, 1)
	create(roles[0])
	for _, binding := range testutil.RenderTemplates[rbac.ClusterRoleBinding](t, "ClusterRoleBinding", paths, values) {
		if binding.RoleRef.Name == roles[0].Name {
			create(binding)
		}
	}
	backend := rest.CopyConfig(cfg)
	backend.Impersonate = rest.ImpersonationConfig{
		UserName: "system:serviceaccount:d8-multitenancy-manager:multitenancy-manager-grant-admission",
		Groups:   []string{"system:authenticated", "system:serviceaccounts", "system:serviceaccounts:d8-multitenancy-manager"},
	}
	reader, err := client.New(backend, client.Options{Scheme: scheme})
	require.NoError(t, err)
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		require.NoError(c, reader.List(ctx, &scheduling.PriorityClassList{}))
	}, 10*time.Second, 100*time.Millisecond)
	require.True(t, apierrors.IsForbidden(reader.List(ctx, &core.SecretList{})))
	require.True(t, apierrors.IsForbidden(reader.Create(ctx, &core.Namespace{ObjectMeta: meta.ObjectMeta{Name: "forbidden"}}, client.DryRunAll)))
	otherRole := &rbac.ClusterRole{ObjectMeta: meta.ObjectMeta{Name: "unrelated"}}
	create(otherRole)
	require.True(t, apierrors.IsForbidden(reader.Delete(ctx, otherRole, client.DryRunAll)))
	require.NoError(t, reader.Delete(ctx, roles[0], client.DryRunAll))
	require.True(t, apierrors.IsForbidden(reader.Delete(ctx, &admission.ValidatingWebhookConfiguration{ObjectMeta: meta.ObjectMeta{Name: "cluster-objects-grants-validator"}}, client.DryRunAll)))
	model := grantwebhooks.NewModelWatch()
	opts := newManagerOptions(scheme, model.WatchError, true)
	require.False(t, opts.LeaderElection)
	opts.Metrics.BindAddress = "0"
	opts.HealthProbeBindAddress = "0"
	w := env.WebhookInstallOptions
	opts.WebhookServer = webhook.NewServer(webhook.Options{Host: w.LocalServingHost, Port: w.LocalServingPort, CertDir: w.LocalServingCertDir})
	mgr, err := ctrl.NewManager(backend, opts)
	require.NoError(t, err)
	dc, err := discovery.NewDiscoveryClientForConfig(backend)
	require.NoError(t, err)
	mapper, objects, err := registerGrantAdmission(logr.Discard(), mgr, model, dc, jsonpath.NewWithCache(), true)
	require.NoError(t, err)
	objects.OnNotServed(mapper.Reset)
	done := make(chan error, 1)
	go func() { done <- mgr.Start(ctx) }()
	defer func() {
		cancel()
		select {
		case err := <-done:
			require.NoError(t, err)
		case <-time.After(15 * time.Second):
			t.Error("grant admission did not stop")
		}
	}()
	conf := func(path string) admission.WebhookClientConfig {
		return admission.WebhookClientConfig{
			URL:      ptr.To(fmt.Sprintf("https://%s:%d/%s", w.LocalServingHost, w.LocalServingPort, path)),
			CABundle: w.LocalServingCAData,
		}
	}
	var rules []admission.RuleWithOperations
	for group, resources := range map[string][]string{"apps": {"deployments"}, "batch": {"jobs"}, "": {"pods", "services"}} {
		rules = append(rules, admission.RuleWithOperations{
			Operations: []admission.OperationType{admission.Create, admission.Update},
			Rule:       admission.Rule{APIGroups: []string{group}, APIVersions: []string{"v1"}, Resources: resources},
		})
	}
	create(&admission.MutatingWebhookConfiguration{
		ObjectMeta: meta.ObjectMeta{Name: "defaults"},
		Webhooks: []admission.MutatingWebhook{{
			Name: "defaults.example.org", ClientConfig: conf("defaults"), Rules: rules,
			SideEffects: ptr.To(admission.SideEffectClassNone), AdmissionReviewVersions: []string{"v1"},
		}},
	})
	create(&admission.ValidatingWebhookConfiguration{
		ObjectMeta: meta.ObjectMeta{Name: "validate"},
		Webhooks: []admission.ValidatingWebhook{{
			Name: "validate.example.org", ClientConfig: conf("is-granted"), Rules: rules,
			SideEffects: ptr.To(admission.SideEffectClassNone), AdmissionReviewVersions: []string{"v1"},
		}},
	})
	userConfig := rest.CopyConfig(cfg)
	userConfig.Impersonate = rest.ImpersonationConfig{
		UserName: "system:serviceaccount:tenant:writer",
		Groups:   []string{"system:authenticated", "system:serviceaccounts", "system:serviceaccounts:tenant"},
	}
	user, err := client.New(userConfig, client.Options{Scheme: scheme})
	require.NoError(t, err)
	deployment := func(class string) *apps.Deployment {
		labels := map[string]string{"app": "demo"}
		return &apps.Deployment{
			ObjectMeta: meta.ObjectMeta{Name: "demo", Namespace: ns},
			Spec: apps.DeploymentSpec{
				Selector: &meta.LabelSelector{MatchLabels: labels},
				Template: core.PodTemplateSpec{
					ObjectMeta: meta.ObjectMeta{Labels: labels},
					Spec: core.PodSpec{
						PriorityClassName: class,
						Containers:        []core.Container{{Name: "web", Image: "example.org/demo:1"}},
					},
				},
			},
		}
	}
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		d := deployment("")
		require.NoError(c, user.Create(ctx, d, client.DryRunAll))
		require.Equal(c, "ordinary", d.Spec.Template.Spec.PriorityClassName)
		err := user.Create(ctx, deployment("system-cluster-critical"), client.DryRunAll)
		require.ErrorContains(c, err, "not available")
	}, 20*time.Second, 300*time.Millisecond)
	job := &batch.Job{ObjectMeta: meta.ObjectMeta{Name: "regular", Namespace: ns}, Spec: batch.JobSpec{Template: deployment("").Spec.Template}}
	job.Spec.Template.Spec.RestartPolicy = core.RestartPolicyNever
	require.NoError(t, user.Create(ctx, job, client.DryRunAll))
	require.Equal(t, "ordinary", job.Spec.Template.Spec.PriorityClassName)
	require.NoError(t, user.Create(ctx, &core.Pod{
		ObjectMeta: meta.ObjectMeta{Name: "plain", Namespace: ns},
		Spec:       deployment("").Spec.Template.Spec,
	}, client.DryRunAll))
	require.NoError(t, user.Create(ctx, &core.Service{
		ObjectMeta: meta.ObjectMeta{Name: "web", Namespace: ns},
		Spec:       core.ServiceSpec{Type: core.ServiceTypeClusterIP, Ports: []core.ServicePort{{Port: 80}}},
	}, client.DryRunAll))
	d := deployment("")
	require.NoError(t, user.Create(ctx, d))
	d.Spec.Template.Spec.Containers[0].Image = "example.org/demo:2"
	require.NoError(t, user.Update(ctx, d))
	d.Spec.Template.Spec.PriorityClassName = "system-cluster-critical"
	require.ErrorContains(t, user.Update(ctx, d), "not available")
	testGrantRotation(t, admin, user, opts.WebhookServer.WebhookMux(), ns)
}
