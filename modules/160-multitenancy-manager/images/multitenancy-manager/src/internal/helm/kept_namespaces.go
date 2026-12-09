/*
Copyright 2024 Flant JSC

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

package helm

import (
	"context"
	"fmt"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"

	"controller/apis/deckhouse.io/v1alpha3"
)

// ForgetKeptNamespaceObjects edits only the revision Helm would uninstall. Historical
// post-renderers also wrote metadata.namespace on cluster-scoped objects, so the
// REST mapping determines whether an object can belong to a retained namespace.
func (c *Client) ForgetKeptNamespaceObjects(_ context.Context, project string, kept map[string]struct{}) error {
	if c.conf == nil {
		return errRenderOnly
	}
	return c.editReleaseManifests(ReleaseName(project), false, func(manifest string) (string, bool, error) {
		mapper, err := c.conf.RESTClientGetter.ToRESTMapper()
		if err != nil {
			return "", false, fmt.Errorf("get REST mapper: %w", err)
		}
		return withoutReleaseDocuments(manifest, func(doc string) (bool, error) {
			var obj metav1.PartialObjectMetadata
			if err := yaml.Unmarshal([]byte(doc), &obj); err != nil {
				return false, err
			}
			gvk := obj.GroupVersionKind()
			if gvk.Group == "" && gvk.Kind == "Namespace" {
				return true, nil
			}
			if obj.Namespace == "" {
				return false, nil
			}
			_, current := kept[obj.Namespace]
			// The post-renderer stamps the project name and confines namespaced objects to
			// project namespaces. If such a target has left the project since this revision,
			// its old objects must not be deleted by name in a replacement namespace.
			if !current && obj.Labels[v1alpha3.ResourceLabelProject] != project {
				return false, nil
			}
			mapping, err := mapper.RESTMapping(gvk.GroupKind(), gvk.Version)
			if err != nil {
				return false, fmt.Errorf("get scope of %s: %w", gvk, err)
			}
			return mapping.Scope.Name() == meta.RESTScopeNameNamespace, nil
		})
	})
}
