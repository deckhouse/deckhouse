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

package registry

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

var applicationPackageVersionGVR = schema.GroupVersionResource{Group: "deckhouse.io", Version: "v1alpha1", Resource: "applicationpackageversions"}

// ErrAmbiguousApplication means the URL cannot identify one repository.
var ErrAmbiguousApplication = errors.New("application version matches multiple repositories")

// ForApplication resolves a published package version independently of installations.
func (s *Sources) ForApplication(ctx context.Context, name, version string) (Source, error) {
	versions, err := s.client.Resource(applicationPackageVersionGVR).List(ctx, metav1.ListOptions{
		LabelSelector: "packages.deckhouse.io/package=" + name,
	})
	if apierrors.IsNotFound(err) {
		return Source{}, ErrNoSource
	}
	if err != nil {
		return Source{}, fmt.Errorf("list application package versions: %w", err)
	}
	var repo string
	for i := range versions.Items {
		v := &versions.Items[i]
		// Match ApplicationPackageVersion.IsDraft, including absent labels.
		draft, _ := strconv.ParseBool(v.GetLabels()["packages.deckhouse.io/draft"])
		if draft || v.GetDeletionTimestamp() != nil {
			continue
		}
		spec, _, _ := unstructured.NestedMap(v.Object, "spec")
		candidate, _ := spec["packageRepositoryName"].(string)
		if spec["packageName"] != name || spec["packageVersion"] != version || candidate == "" {
			continue
		}
		if repo != "" && repo != candidate {
			return Source{}, ErrAmbiguousApplication
		}
		repo = candidate
	}
	if repo == "" {
		return Source{}, ErrNoSource
	}
	src, err := s.packageSource(ctx, repo)
	if apierrors.IsNotFound(err) {
		return Source{}, ErrNoSource
	}
	return src, err
}
