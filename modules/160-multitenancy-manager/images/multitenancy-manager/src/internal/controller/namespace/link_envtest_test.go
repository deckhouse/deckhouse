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

package namespace

import (
	"os"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
	admission "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"controller/apis/deckhouse.io/v1alpha3"
	nsmanager "controller/internal/manager/namespace"
	"controller/internal/manager/project"
	fixtures "controller/internal/testutil"
)

// Exercise registration, a real API rejection, the reporter and recovery.
// No status or metric is injected by the test.
func TestRejectedNamespaceLinkIsReportedUntilRecovery(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("local envtest binaries are required")
	}
	env := &envtest.Environment{UseExistingCluster: ptr.To(false), ErrorIfCRDPathMissing: true,
		CRDDirectoryPaths: []string{fixtures.ModuleFile(t, "crds/projects.yaml")}}
	cfg, err := env.Start()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, env.Stop()) })
	t.Cleanup(notAdopted.Reset)
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, admission.AddToScheme, v1alpha3.AddToScheme} {
		require.NoError(t, add(scheme))
	}
	c, err := client.New(cfg, client.Options{Scheme: scheme})
	require.NoError(t, err)
	ctx := t.Context()
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "link-test"}}
	require.NoError(t, c.Create(ctx, ns))
	_, err = nsmanager.New(c, logr.Discard()).WithAPIReader(c).Adopt(ctx, ns)
	require.NoError(t, err)
	key := client.ObjectKey{Name: ns.Name}
	read := func() *v1alpha3.Project {
		p := new(v1alpha3.Project)
		require.NoError(t, c.Get(ctx, key, p))
		return p
	}
	reporter := newNotAdoptedReporter(c, logr.Discard(), 0)
	report := func(want int) {
		require.NoError(t, reporter.report(ctx))
		require.Equal(t, want, testutil.CollectAndCount(notAdopted))
	}
	registered := read()
	require.Equal(t, string(ns.UID), registered.Status.NamespaceUID)
	report(0)

	policy := &admission.ValidatingAdmissionPolicy{ObjectMeta: metav1.ObjectMeta{Name: ns.Name}, Spec: admission.ValidatingAdmissionPolicySpec{
		MatchConstraints: &admission.MatchResources{ResourceRules: []admission.NamedRuleWithOperations{{RuleWithOperations: admission.RuleWithOperations{
			Operations: []admission.OperationType{admission.Update}, Rule: admission.Rule{APIGroups: []string{""}, APIVersions: []string{"v1"}, Resources: []string{"namespaces"}},
		}}}},
		Validations: []admission.Validation{{Reason: ptr.To(metav1.StatusReasonInvalid), Expression: "object.metadata.name != 'link-test' || !('projects.deckhouse.io/project' in object.metadata.labels)", Message: "link rejected"}},
	}}
	binding := &admission.ValidatingAdmissionPolicyBinding{ObjectMeta: metav1.ObjectMeta{Name: ns.Name},
		Spec: admission.ValidatingAdmissionPolicyBindingSpec{PolicyName: policy.Name, ValidationActions: []admission.ValidationAction{admission.Deny}}}
	require.NoError(t, c.Create(ctx, policy))
	require.NoError(t, c.Create(ctx, binding))
	probe := func() error {
		candidate := new(corev1.Namespace)
		if err := c.Get(ctx, key, candidate); err != nil {
			return err
		}
		candidate.Labels[v1alpha3.ResourceLabelProject] = ns.Name
		return c.Update(ctx, candidate, client.DryRunAll)
	}
	require.Eventually(t, func() bool { return apierrors.IsInvalid(probe()) }, 15*time.Second, 100*time.Millisecond)
	manager := project.New(c, nil, logr.Discard(), project.WithAPIReader(c))
	var failedRV string
	for range 3 {
		result, err := manager.Handle(ctx, read())
		require.True(t, apierrors.IsInvalid(err), "%v", err)
		require.ErrorContains(t, err, "link rejected")
		require.Zero(t, result)
		failed := read()
		require.Equal(t, v1alpha3.ProjectStateError, failed.Status.State)
		if failedRV != "" {
			require.Equal(t, failedRV, failed.ResourceVersion)
		}
		failedRV = failed.ResourceVersion
		report(1)
		require.Equal(t, float64(ns.CreationTimestamp.Unix()), testutil.ToFloat64(notAdopted.WithLabelValues(ns.Name)))
	}
	require.NoError(t, c.Delete(ctx, binding))
	require.Eventually(t, func() bool { return probe() == nil }, 15*time.Second, 100*time.Millisecond)
	_, err = manager.Handle(ctx, read())
	require.NoError(t, err)
	ready := read()
	require.Equal(t, registered.UID, ready.UID)
	require.Equal(t, v1alpha3.ProjectStateDeployed, ready.Status.State)
	require.True(t, ready.IsConditionTrue(v1alpha3.ProjectConditionManagementModeReady))
	live := new(corev1.Namespace)
	require.NoError(t, c.Get(ctx, key, live))
	require.Equal(t, ns.UID, live.UID)
	require.Equal(t, ns.Name, live.Labels[v1alpha3.ResourceLabelProject])
	report(0)
}
