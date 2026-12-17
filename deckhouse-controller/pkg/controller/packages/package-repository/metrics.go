// Copyright 2025 Flant JSC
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

package packagerepository

import (
	apimeta "k8s.io/apimachinery/pkg/api/meta"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/metrics"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1beta1"
)

// publishScan replaces the previous series when the inventory changes scope.
func publishScan(g metrics.PackageGauges, old, repo *v1alpha1.PackageRepository) {
	if g == nil {
		return
	}
	group := metrics.RepositoryGroup(repo.Name)
	if !repo.DeletionTimestamp.IsZero() {
		g.ExpireGroupMetrics(group)
		return
	}
	scope := inventoryScope(repo.Status.Packages)
	if old != nil && scope != inventoryScope(old.Status.Packages) {
		g.ExpireGroupMetrics(group)
	}
	reference := repo.CreationTimestamp
	if repo.Status.LastScanTime != nil {
		reference = *repo.Status.LastScanTime
	}

	labels := map[string]string{metrics.LabelRepository: repo.Name, metrics.LabelScope: scope}
	g.GaugeSet(group, metrics.PackageRepositoryScanReferenceTimestamp, float64(reference.Unix()), labels)
	g.GaugeSet(group, metrics.PackageRepositoryScanInterval, repo.EffectiveScanInterval().Seconds(), labels)
	value := 0.0
	if apimeta.IsStatusConditionFalse(repo.Status.Conditions, v1alpha1.PackageRepositoryConditionLastScanSucceeded) {
		value = 1
	}
	g.GaugeSet(group, metrics.PackageRepositoryScanFailed, value, labels)
}

// inventoryScope describes the last reported inventory, including incomplete discovery.
func inventoryScope(packages []v1alpha1.PackageRepositoryStatusPackage) string {
	scope := "Unknown"
	for _, pkg := range packages {
		if pkg.Type != v1beta1.ModuleKind && pkg.Type != v1alpha1.ApplicationKind {
			return "Unknown"
		}
		if scope != "Unknown" && scope != pkg.Type {
			return "Mixed"
		}
		scope = pkg.Type
	}
	return scope
}
