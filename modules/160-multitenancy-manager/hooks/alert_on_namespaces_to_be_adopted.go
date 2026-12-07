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

package hooks

import (
	"context"
	"log/slog"
	"slices"
	"strings"

	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/pkg/module_manager/go_hook/metrics"
	"github.com/flant/addon-operator/sdk"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	sdkobjectpatch "github.com/deckhouse/module-sdk/pkg/object-patch"

	"github.com/deckhouse/deckhouse/go_lib/dependency/requirements"
	mtmrequirements "github.com/deckhouse/deckhouse/modules/160-multitenancy-manager/requirements"
)

// The next release of the module turns every namespace that belongs to no project into a project of
// its own. In 1.78.0 to 1.78.4 such a namespace is then changed and deleted only through its Project,
// and a process that creates and deletes namespaces by itself, such as Argo CD, Pulumi or CI, breaks on
// that; from 1.78.5 on the project stays managed through the namespace until it is changed through its
// Project. The alert in monitoring/prometheus-rules/namespaces-to-be-adopted.yaml names the namespaces
// the next release adopts and says what changes for such tools. This hook exports the metric the alert
// is built on and records the namespaces for the update check in requirements/check.go; it changes
// nothing in the cluster.
const (
	namespacesToBeAdoptedSnapshot = "namespaces_to_be_adopted"

	// A single group is expired once per run and then fully repopulated, so a namespace that is
	// deleted or gets a project drops out of the alert.
	namespacesToBeAdoptedMetricGroup = "d8_multitenancy_manager_namespaces_to_be_adopted"
	// namespaceToBeAdoptedMetric is 1 for a namespace that the next release adopts into a project.
	namespaceToBeAdoptedMetric = "d8_multitenancy_manager_namespace_to_be_adopted"

	// namespaceLabelProject marks a namespace of a project. The next release leaves a namespace with
	// the label alone, even with an empty value.
	namespaceLabelProject  = "projects.deckhouse.io/project"
	namespaceLabelHeritage = "heritage"
	heritageDeckhouse      = "deckhouse"
	heritageUpmeter        = "upmeter"
	// projectNameMaxLength is the limit on the name of a Project, which a project shares with its
	// namespace. The next release does not adopt a namespace with a longer name.
	projectNameMaxLength = 61
)

// notAdoptedNamespacePrefixes and virtualProjectNames are the namespaces that the next release never
// adopts.
var (
	notAdoptedNamespacePrefixes = []string{"d8-", "kube-", "upmeter-"}
	virtualProjectNames         = []string{"default", "deckhouse"}
)

var _ = sdk.RegisterFunc(&go_hook.HookConfig{
	Queue: "/modules/multitenancy-manager/namespaces-to-be-adopted",
	Kubernetes: []go_hook.KubernetesConfig{
		{
			Name:       namespacesToBeAdoptedSnapshot,
			ApiVersion: "v1",
			Kind:       "Namespace",
			// The namespaces of the projects and of Deckhouse do not reach the hook at all. The filter
			// checks the same labels again, so the result does not depend on the selector.
			LabelSelector: &metav1.LabelSelector{
				MatchExpressions: []metav1.LabelSelectorRequirement{
					{Key: namespaceLabelProject, Operator: metav1.LabelSelectorOpDoesNotExist},
					{Key: namespaceLabelHeritage, Operator: metav1.LabelSelectorOpNotIn, Values: []string{heritageDeckhouse, heritageUpmeter}},
				},
			},
			FilterFunc: filterNamespaceToBeAdopted,
		},
	},
}, alertOnNamespacesToBeAdopted)

// filterNamespaceToBeAdopted keeps the name of a namespace that the next release adopts and an empty
// string for any other one, so a change of the namespace that does not change that leaves the result
// as it is and does not run the hook.
func filterNamespaceToBeAdopted(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	if !isNamespaceToBeAdopted(obj) {
		return "", nil
	}
	return obj.GetName(), nil
}

// isNamespaceToBeAdopted repeats the choice of the namespace controller of the next release
// (isAdoptionCandidate in internal/controller/namespace/controller.go there): a namespace is adopted
// unless it is a system one, is named like a virtual project, has a name too long for a project,
// carries the heritage label of Deckhouse or upmeter, or has the project label at all. The controller
// leaves a namespace that is being deleted alone.
//
// The adopt annotation of this release does not count: the project it makes puts the project label on
// the namespace, and until then, or when making the project fails, the namespace is still to be adopted.
func isNamespaceToBeAdopted(obj metav1.Object) bool {
	if obj.GetDeletionTimestamp() != nil {
		return false
	}

	name := obj.GetName()
	if slices.Contains(virtualProjectNames, name) || len(name) > projectNameMaxLength {
		return false
	}
	for _, prefix := range notAdoptedNamespacePrefixes {
		if strings.HasPrefix(name, prefix) {
			return false
		}
	}

	labels := obj.GetLabels()
	switch labels[namespaceLabelHeritage] {
	case heritageDeckhouse, heritageUpmeter:
		return false
	}
	_, labeled := labels[namespaceLabelProject]
	return !labeled
}

// alertOnNamespacesToBeAdopted never fails: the metric only feeds an alert, and a failed hook would
// hold the queue of the module. It also records the namespaces for the release requirement in
// requirements/check.go, which keeps the next release from installing while any of them is left.
func alertOnNamespacesToBeAdopted(_ context.Context, input *go_hook.HookInput) error {
	input.MetricsCollector.Expire(namespacesToBeAdoptedMetricGroup)

	names := make([]string, 0)

	metricOpts := metrics.WithGroup(namespacesToBeAdoptedMetricGroup)
	for name, err := range sdkobjectpatch.SnapshotIter[string](input.Snapshots.Get(namespacesToBeAdoptedSnapshot)) {
		if err != nil {
			input.Logger.Warn("skip a namespace of the snapshot", slog.String("snapshot", namespacesToBeAdoptedSnapshot), slog.String("error", err.Error()))
			continue
		}
		if name == "" {
			continue
		}
		input.MetricsCollector.Set(namespaceToBeAdoptedMetric, 1, map[string]string{"target_namespace": name}, metricOpts)
		names = append(names, name)
	}

	slices.Sort(names)
	requirements.SaveValue(mtmrequirements.NamespacesToBeAdoptedKey, names)

	return nil
}
