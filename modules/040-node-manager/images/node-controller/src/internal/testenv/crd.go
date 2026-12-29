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

package testenv

import (
	"maps"
	"os"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
	sigsyaml "sigs.k8s.io/yaml"
)

type (
	ControllerCRDFile  string
	NodeManagerCRDFile string
)

const (
	MachineCRDFile            ControllerCRDFile = "machine.yaml"
	MachineDeploymentCRDFile  ControllerCRDFile = "machine-deployment.yaml"
	MachineSetCRDFile         ControllerCRDFile = "machine-sets.yaml"
	ClusterCRDFile            ControllerCRDFile = "cluster.yaml"
	MachineHealthCheckCRDFile ControllerCRDFile = "machine-health-check.yaml"

	NodeGroupCRDFile      NodeManagerCRDFile = "node_group.yaml"
	MCMCRDFile            NodeManagerCRDFile = "mcm.yaml"
	InstanceCRDFile       NodeManagerCRDFile = "instance.yaml"
	NodeUserCRDFile       NodeManagerCRDFile = "nodeuser.yaml"
	StaticInstanceCRDFile NodeManagerCRDFile = "staticinstance.yaml"

	NodeConfigCRDFile                NodeManagerCRDFile = "nodeconfig.yaml"
	NodeOperationCRDFile             NodeManagerCRDFile = "nodeoperation.yaml"
	NodeExtensionRequestCRDFile      NodeManagerCRDFile = "nodeextensionrequest.yaml"
	NodeGroupExtensionRequestCRDFile NodeManagerCRDFile = "nodegroupextensionrequest.yaml"
	NodeStaticPodRequestCRDFile      NodeManagerCRDFile = "nodestaticpodrequest.yaml"
	// Under crds/internal: nobody creates the Cluster API bootstrap objects by
	// hand, so they are kept out of the documentation and installed by a hook.
	NodeBootstrapConfigCRDFile         NodeManagerCRDFile = "internal/nodebootstrapconfig.yaml"
	NodeBootstrapConfigTemplateCRDFile NodeManagerCRDFile = "internal/nodebootstrapconfigtemplate.yaml"
)

// RealCacheCRDPaths returns the CRDs every envtest manager needs regardless of what the
// suite itself exercises: the production cache (common.CacheOptions) scopes these kinds, so
// building the manager fails without their RESTMappings. Start appends them automatically.
func RealCacheCRDPaths() []string {
	return slices.Concat(
		ControllerCRDPaths(MachineCRDFile, MachineDeploymentCRDFile, ClusterCRDFile, MachineHealthCheckCRDFile),
		NodeManagerCRDPaths(MCMCRDFile, NodeBootstrapConfigCRDFile),
		[]string{
			testdataPath("deckhousecontrolplane-crd.yaml"),
			testdataPath("moduleconfig-crd.yaml"),
			testdataPath("registryupstream-crd.yaml"),
			testdataPath("modulesource-crd.yaml"),
			testdataPath("module-crd.yaml"),
		},
	)
}

func ControllerCRDPaths(crds ...ControllerCRDFile) []string {
	return resolveUpPaths("node-controller/crds", crds)
}

func NodeManagerCRDPaths(crds ...NodeManagerCRDFile) []string {
	return resolveUpPaths("040-node-manager/crds", crds)
}

// ShippedCRDSchema reads the openAPIV3Schema of the one version a CRD of the module serves. The
// Russian description of a CRD, "doc-ru-" before the file name, has the same layout.
func ShippedCRDSchema(t *testing.T, file NodeManagerCRDFile) map[string]any {
	t.Helper()

	paths := NodeManagerCRDPaths(file)
	require.Len(t, paths, 1)
	raw, err := os.ReadFile(paths[0])
	require.NoError(t, err, "%s must be readable at %s", file, paths[0])

	var crd struct {
		Spec struct {
			Versions []struct {
				Schema struct {
					OpenAPIV3Schema map[string]any `json:"openAPIV3Schema"`
				} `json:"schema"`
			} `json:"versions"`
		} `json:"spec"`
	}
	require.NoError(t, sigsyaml.Unmarshal(raw, &crd))
	require.Len(t, crd.Spec.Versions, 1)
	return crd.Spec.Versions[0].Schema.OpenAPIV3Schema
}

// ModuleCRDPaths resolves CRD files under the repo's modules directory (e.g.
// "nodemanager/crds/node_config.yaml") for suites that read another module's
// file rather than the apiserver.
func ModuleCRDPaths(paths ...string) []string {
	return resolveUpPaths("modules", paths)
}

// ExampleInstanceClass is the InstanceClass kind the envtest suites install instead of a cloud
// provider's own: node-controller handles any InstanceClass the same way, so the image neither
// ships nor names a provider's CRD. InstanceClassCRDPath serves this kind, cluster-scoped and
// schema-free, with no status subresource, so a spec can set status inline the way the shell
// hooks did.
const (
	ExampleInstanceClassKind    = "ExampleInstanceClass"
	ExampleInstanceClassVersion = "v1"
)

func InstanceClassCRDPath() string {
	return testdataPath("exampleinstanceclass-crd.yaml")
}

type crdSet struct {
	controller  map[ControllerCRDFile]struct{}
	nodeManager map[NodeManagerCRDFile]struct{}
}

func (s *crdSet) controllerCRDFiles() []ControllerCRDFile {
	if len(s.controller) == 0 {
		return nil
	}
	return slices.Collect(maps.Keys(s.controller))
}

func (s *crdSet) nodeManagerCRDFiles() []NodeManagerCRDFile {
	if len(s.nodeManager) == 0 {
		return nil
	}
	return slices.Collect(maps.Keys(s.nodeManager))
}

type crdOpt func(*crdSet)

func WithController(crds ...ControllerCRDFile) crdOpt {
	return func(s *crdSet) {
		for _, crd := range crds {
			s.controller[crd] = struct{}{}
		}
	}
}

func WithNodeManager(crds ...NodeManagerCRDFile) crdOpt {
	return func(s *crdSet) {
		for _, crd := range crds {
			s.nodeManager[crd] = struct{}{}
		}
	}
}

func WithMachineCRDFile() crdOpt {
	return WithController(MachineCRDFile)
}

func WithMachineDeploymentCRDFile() crdOpt {
	return WithController(MachineDeploymentCRDFile)
}

// WithMachineSetCRDFile installs the MachineSet CRD. A suite exercising the CAPI pruner needs it:
// the pruner asks which templates the NodeGroup's MachineSets still reference, and without the
// CRD that list fails, so the whole prune is skipped and the test would silently prove nothing.
func WithMachineSetCRDFile() crdOpt {
	return WithController(MachineSetCRDFile)
}

func WithNodeGroupCRDFile() crdOpt {
	return WithNodeManager(NodeGroupCRDFile)
}

func WithMCMCRDFile() crdOpt {
	return WithNodeManager(MCMCRDFile)
}

func WithInstanceCRDFile() crdOpt {
	return WithNodeManager(InstanceCRDFile)
}

// WithNodeUserCRDFile installs the NodeUser CRD, including its status subresource — the only part
// of it node-controller writes.
func WithNodeUserCRDFile() crdOpt {
	return WithNodeManager(NodeUserCRDFile)
}

func CRDPaths(opts ...crdOpt) []string {
	s := &crdSet{
		controller:  make(map[ControllerCRDFile]struct{}),
		nodeManager: make(map[NodeManagerCRDFile]struct{}),
	}

	for _, opt := range opts {
		opt(s)
	}

	return slices.Concat(
		ControllerCRDPaths(s.controllerCRDFiles()...),
		NodeManagerCRDPaths(s.nodeManagerCRDFiles()...),
	)
}
