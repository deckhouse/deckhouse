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

package template_tests

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"sigs.k8s.io/yaml"

	"github.com/deckhouse/deckhouse/go_lib/k8sversions"
)

func TestNodeGroupAcceptsDefaultKubernetesVersion(t *testing.T) {
	raw, err := os.ReadFile("../crds/node_group.yaml")
	require.NoError(t, err)
	var crd apiextensionsv1.CustomResourceDefinition
	require.NoError(t, yaml.Unmarshal(raw, &crd))

	// Only the legacy API restricts spec.kubernetesVersion to an enum.
	for _, version := range crd.Spec.Versions {
		if version.Name != "v1alpha1" {
			continue
		}
		spec := version.Schema.OpenAPIV3Schema.Properties["spec"]
		minor := k8sversions.Default().MajorMinor
		require.Contains(t, spec.Properties["kubernetesVersion"].Enum, apiextensionsv1.JSON{Raw: []byte(`"` + minor + `"`)})
		return
	}
	t.Fatal("missing NodeGroup v1alpha1 schema")
}
