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

package machineclass

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	"github.com/deckhouse/deckhouse/go_lib/machinetemplate/machineclass"
	ngcommon "github.com/deckhouse/node-controller/internal/controller/nodegroup/common"
)

// repositoryRoot is the deckhouse repository, relative to this package.
const repositoryRoot = "../../../../../../../../.."

// Every provider's machine-class.yaml names the MachineClass and its secretRef itself, and
// node-controller names the same class, prunes by that name and writes the Secret under it. The
// three must be one value, or every reconcile deletes the class it just applied and the Secret is
// not the one the class points at.
func TestMachineClassNameIsMachineDeploymentSuffix(t *testing.T) {
	// Only supply the fields the templates require to render; the provider suites
	// own the complete render fixtures. The name contract uses the same inputs for every provider.
	const fixture = `
zoneName: zone-a
nodeGroup:
  name: worker
  instanceClass: {imageName: ubuntu, mainNetwork: network}
Values:
  global:
    discovery: {clusterUUID: cluster-id}
  nodeManager:
    internal:
      cloudProvider:
        aws: {internal: {zoneToSubnetIdMap: {zone-a: subnet}}}
        gcp: {serviceAccountJSON: '{}', labels: {}}
        openstack: {instances: {}}
        yandex: {zoneToSubnetIdMap: {zone-a: subnet}}
`
	var ctx map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(fixture), &ctx))
	want := ngcommon.MachineDeploymentSuffix("worker", "cluster-id", "zone-a")
	var templates []string
	for _, glob := range []string{
		"modules/030-cloud-provider-*/cloud-instance-manager/machine-class.yaml",
		"ee/modules/030-cloud-provider-*/cloud-instance-manager/machine-class.yaml",
		"ee/*/modules/030-cloud-provider-*/cloud-instance-manager/machine-class.yaml",
	} {
		files, err := filepath.Glob(filepath.Join(repositoryRoot, glob))
		require.NoError(t, err)
		templates = append(templates, files...)
	}
	require.NotEmpty(t, templates)
	for _, file := range templates {
		t.Run(filepath.Base(filepath.Dir(filepath.Dir(file))), func(t *testing.T) {
			tmpl, err := os.ReadFile(file)
			require.NoError(t, err)
			rendered, err := machineclass.RenderMachineClass(tmpl, ctx)
			require.NoError(t, err)
			mc := map[string]any{}
			require.NoError(t, yaml.Unmarshal(rendered, &mc))
			metadataName, _, _ := unstructured.NestedString(mc, "metadata", "name")
			secretRefName, _, _ := unstructured.NestedString(mc, "spec", "secretRef", "name")
			assert.Equal(t, want, metadataName, "metadata.name")
			assert.Equal(t, want, secretRefName, "spec.secretRef.name")
		})
	}
}
