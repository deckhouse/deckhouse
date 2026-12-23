// Copyright 2024 Flant JSC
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

package config

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/deckhouse/deckhouse/dhctl/pkg/app/options"
	"github.com/deckhouse/deckhouse/dhctl/pkg/operations/phases"
	dhctltests "github.com/deckhouse/deckhouse/dhctl/pkg/tests"
)

func TestValidateClusterSettingsChanges(t *testing.T) {
	tests := map[string]struct {
		phase       phases.OperationPhase
		oldConfig   string
		newConfig   string
		schema      *SchemaStore
		errContains string
	}{
		"ok, no changes": {
			phase: phases.FinalizationPhase,
			oldConfig: `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Static
masterNodeGroup:
  replicas: 1
  instanceClass:
    imageID: foo`,
			newConfig: `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Static
masterNodeGroup:
  replicas: 1
  instanceClass:
    imageID: foo`,
			schema: testSchemaStore(t),
		},
		"ok, no unsafe changes": {
			phase: phases.FinalizationPhase,
			oldConfig: `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Cloud
masterNodeGroup:
  replicas: 1`,
			newConfig: `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Cloud
masterNodeGroup:
  replicas: 2`,
			schema: testSchemaStore(t),
		},
		"ok, unsafe change in BaseInfra phase": {
			phase: phases.BaseInfraPhase,
			oldConfig: `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Static
masterNodeGroup:
  replicas: 1`,
			newConfig: `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Cloud
masterNodeGroup:
  replicas: 1`,
			schema: testSchemaStore(t),
		},
		// The three cases below spell the phase as the wire does. The case above passes a Go
		// constant and would keep passing if the value behind it were renamed, while Commander
		// sends back the raw string dhctl printed - so the short circuit is pinned by literal.
		"ok, unsafe change on the BaseInfra phase, by wire name": {
			phase: "BaseInfra",
			oldConfig: `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Static
masterNodeGroup:
  replicas: 1`,
			newConfig: `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Cloud
masterNodeGroup:
  replicas: 1`,
			schema: testSchemaStore(t),
		},
		"ok, unsafe change on the FirstMaster phase, by wire name": {
			phase: "FirstMaster",
			oldConfig: `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Static
masterNodeGroup:
  replicas: 1`,
			newConfig: `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Cloud
masterNodeGroup:
  replicas: 1`,
			schema: testSchemaStore(t),
		},
		"unsafe change on the InstallKubernetes phase is refused": {
			phase: "InstallKubernetes",
			oldConfig: `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Static
masterNodeGroup:
  replicas: 1`,
			newConfig: `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Cloud
masterNodeGroup:
  replicas: 1`,
			schema:      testSchemaStore(t),
			errContains: `ChangesValidationFailed: unsafe field has been changed: .clusterType`,
		},
		"ok, schema not found": {
			phase: phases.FinalizationPhase,
			oldConfig: `
apiVersion: deckhouse.io/v1alpha1
kind: SomeKind
metadata:
  name: foo
spec:
  enabled: true`,
			newConfig: `
apiVersion: deckhouse.io/v1alpha1
kind: SomeKind
metadata:
  name: bar
spec:
  enabled: true`,
			schema: testSchemaStore(t),
		},
		"unsafe field changed": {
			phase: phases.FinalizationPhase,
			oldConfig: `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Static
masterNodeGroup:
  replicas: 1`,
			newConfig: `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Cloud
masterNodeGroup:
  replicas: 1`,
			schema:      testSchemaStore(t),
			errContains: `ChangesValidationFailed: unsafe field has been changed: .clusterType`,
		},
		"unsafe object changed": {
			phase: phases.FinalizationPhase,
			oldConfig: `
apiVersion: deckhouse.io/v1
kind: UnsafeKind
someField: abcd
unsafeObject:
  fieldA: ab
  fieldB: cd
`,
			newConfig: `
apiVersion: deckhouse.io/v1
kind: UnsafeKind
someField: efgh
unsafeObject:
  fieldA: ab
  fieldB: dd
`,
			schema:      testSchemaStore(t),
			errContains: `ChangesValidationFailed: unsafe field has been changed: .unsafeObject`,
		},
		"unsafe rule, ok: updateReplicas scales up": {
			phase: phases.FinalizationPhase,
			oldConfig: `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Static
masterNodeGroup:
  replicas: 1`,
			newConfig: `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Static
masterNodeGroup:
  replicas: 3`,
			schema: testSchemaStore(t),
		},
		"unsafe rule, ok: updateReplicas scales down to one": {
			phase: phases.FinalizationPhase,
			oldConfig: `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Static
masterNodeGroup:
  replicas: 3`,
			newConfig: `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Static
masterNodeGroup:
  replicas: 1`,
			schema: testSchemaStore(t),
		},
		"unsafe rule, failed: updateReplicas scales down to zero": {
			phase: phases.FinalizationPhase,
			oldConfig: `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Static
masterNodeGroup:
  replicas: 3`,
			newConfig: `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Static
masterNodeGroup:
  replicas: 0`,
			schema:      testSchemaStore(t),
			errContains: `ChangesValidationFailed: validation rule failed: the .masterNodeGroup.replicas zero value is not acceptable`,
		},
		"unsafe rule, ok: deleteZones": {
			phase: phases.FinalizationPhase,
			oldConfig: `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Cloud
zones: [ru-central1, ru-central2]
masterNodeGroup:
  replicas: 3`,
			newConfig: `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Cloud
zones: [ru-central1]
masterNodeGroup:
  replicas: 3`,
			schema: testSchemaStore(t),
		},
		"unsafe rule, failed: deleteZones": {
			phase: phases.FinalizationPhase,
			oldConfig: `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Cloud
zones: [ru-central1, ru-central2]
masterNodeGroup:
  replicas: 1`,
			newConfig: `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Cloud
zones: [ru-central1]
masterNodeGroup:
  replicas: 1`,
			schema:      testSchemaStore(t),
			errContains: `ChangesValidationFailed: validation rule failed: can't delete zone if .masterNodeGroup.replicas < 3 (1)`,
		},
		"unsafe rule, ok: updateMasterImage multi-master": {
			phase: phases.FinalizationPhase,
			oldConfig: `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Cloud
masterNodeGroup:
  replicas: 3
  instanceClass:
    imageID: foo`,
			newConfig: `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Cloud
masterNodeGroup:
  replicas: 3
  instanceClass:
    imageID: bar`,
			schema: testSchemaStore(t),
		},
		"unsafe rule, ok: updateMasterImage single-master": {
			phase: phases.FinalizationPhase,
			oldConfig: `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Cloud
masterNodeGroup:
  replicas: 1
  instanceClass:
    urn: foo`,
			newConfig: `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Cloud
masterNodeGroup:
  replicas: 1
  instanceClass:
    urn: bar`,
			schema: testSchemaStore(t),
		},
		"change number of docs": {
			phase: phases.FinalizationPhase,
			oldConfig: `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Static
masterNodeGroup:
  replicas: 1
  instanceClass:
    imageID: foo
---
apiVersion: deckhouse.io/v1
kind: NodeGroup
metadata:
  name: system
---
`,
			newConfig: `
apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Static
masterNodeGroup:
  replicas: 1
  instanceClass:
    imageID: foo
---
apiVersion: deckhouse.io/v1
kind: ModuleConfig
metadata:
  name: system
spec:
    enabled: true
---
apiVersion: deckhouse.io/v1
kind: YandexInstanceClass
metadata:
  name: system
`,
			schema: testSchemaStore(t),
		},
		"empty old config": {
			phase:     phases.FinalizationPhase,
			oldConfig: ``,
			newConfig: `apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Cloud
zones: [ru-central1, ru-central2]
masterNodeGroup:
  replicas: 3`,
			schema: testSchemaStore(t),
		},
		"empty new config": {
			phase: phases.FinalizationPhase,
			oldConfig: `apiVersion: deckhouse.io/v1
kind: ClusterConfiguration
clusterType: Cloud
zones: [ru-central1, ru-central2]
masterNodeGroup:
  replicas: 3`,
			newConfig: "",
			schema:    testSchemaStore(t),
		},
		"empty configs": {
			phase:     phases.FinalizationPhase,
			oldConfig: ``,
			newConfig: ``,
			schema:    testSchemaStore(t),
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			err := ValidateClusterSettingsChanges(tt.phase, tt.oldConfig, tt.newConfig, tt.schema, validateOpts...)
			if tt.errContains == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tt.errContains)
			}
		})
	}
}

func TestValidateClusterSettingsMigration(t *testing.T) {
	t.Parallel()

	const (
		header = "apiVersion: deckhouse.io/v1\nkind: ClusterConfiguration\nclusterType: Cloud\n"
		cloud  = "cloud:\n  provider: DVP\n"
		prefix = "  prefix: demo\n"
		pod    = "podSubnetCIDR: 10.112.0.0/16\n"
		svc    = "serviceSubnetCIDR: 10.223.0.0/16\n"
	)

	tests := map[string]struct {
		old, next string
		unsafe    string
	}{
		"remove both subnets and prefix":    {cloud + prefix + pod + svc, cloud, ""},
		"remove only pod subnet":            {cloud + pod + svc, cloud + svc, ""},
		"remove only prefix":                {cloud + prefix, cloud, ""},
		"unchanged after migration":         {cloud, cloud, ""},
		"change pod subnet":                 {cloud + pod, cloud + "podSubnetCIDR: 10.113.0.0/16", ".podSubnetCIDR"},
		"null service subnet":               {cloud + svc, cloud + "serviceSubnetCIDR: null", ".serviceSubnetCIDR"},
		"restore service subnet":            {cloud, cloud + svc, ".serviceSubnetCIDR"},
		"change prefix":                     {cloud + prefix, cloud + "  prefix: other", ".prefix"},
		"null prefix":                       {cloud + prefix, cloud + "  prefix: null", ".prefix"},
		"restore prefix":                    {cloud, cloud + prefix, ".prefix"},
		"remove prefix and change provider": {cloud + prefix, "cloud:\n  provider: Yandex", ".provider"},
		"remove cloud":                      {cloud + prefix, "", ".provider"},
	}

	candi := dhctltests.RequireCandiDir(t)
	for edition, dir := range map[string]string{
		"default": candi,
		"cse":     filepath.Join(filepath.Dir(candi), "ee/cse/candi"),
	} {
		t.Run(edition, func(t *testing.T) {
			t.Parallel()
			dhctltests.RequireDir(t, dir, "edition schemas")
			store := newSchemaStore(&options.New().Global, []string{filepath.Join(dir, "openapi")})
			for name, tt := range tests {
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					err := ValidateClusterSettingsChanges("ExecuteBashibleBundle", header+tt.old, header+tt.next, store, validateOpts...)
					if tt.unsafe == "" {
						require.NoError(t, err)
						return
					}
					require.ErrorContains(t, err, "unsafe field has been changed: "+tt.unsafe)
				})
			}
		})
	}
}

func testSchemaStore(t *testing.T) *SchemaStore {
	schemaStore := newSchemaStore(&options.New().Global, []string{"/tmp"})

	clusterConfigSchema := []byte(`
kind: ClusterConfiguration
apiVersions:
- apiVersion: deckhouse.io/v1
  openAPISpec:
    type: object
    additionalProperties: false
    required: [clusterType]
    x-unsafe-rules: [deleteZones]
    properties:
      apiVersion:
        type: string
        enum: [deckhouse.io/v1, deckhouse.io/v1alpha1]
      kind:
        type: string
        enum: [ClusterConfiguration]
      clusterType:
        type: string
        x-unsafe: true
        enum: [Cloud, Static]
      zones:
        type: array
        items:
          type: string
        minItems: 1
        uniqueItems: true
      masterNodeGroup:
        type: object
        additionalProperties: false
        x-unsafe-rules: [updateMasterImage]
        properties:
          replicas:
            type: integer
            x-unsafe-rules: [updateReplicas]
          instanceClass:
            type: object
            properties:
              imageID:
                type: string
`)

	moduleConfigSchema := []byte(`
kind: ModuleConfig
apiVersions:
- apiVersion: deckhouse.io/v1
  openAPISpec:
    type: object
    additionalProperties: true
    properties:
      apiVersion:
        type: string
        enum: [deckhouse.io/v1, deckhouse.io/v1alpha1]
      kind:
        type: string
        enum: [ModuleConfig]
`)

	nodeGroupConfigSchema := []byte(`
kind: NodeGroup
apiVersions:
- apiVersion: deckhouse.io/v1
  openAPISpec:
    type: object
    additionalProperties: true
    properties:
      apiVersion:
        type: string
        enum: [deckhouse.io/v1, deckhouse.io/v1alpha1]
      kind:
        type: string
        enum: [NodeGroup]
`)

	instanceClassConfigSchema := []byte(`
kind: YandexInstanceClass
apiVersions:
- apiVersion: deckhouse.io/v1
  openAPISpec:
    type: object
    additionalProperties: true
    properties:
      apiVersion:
        type: string
        enum: [deckhouse.io/v1, deckhouse.io/v1alpha1]
      kind:
        type: string
        enum: [YandexInstanceClass]
`)

	unsafeObjectSchema := []byte(`
kind: UnsafeKind
apiVersions:
- apiVersion: deckhouse.io/v1
  openAPISpec:
    type: object
    additionalProperties: false
    properties:
      apiVersion:
        type: string
        enum: [deckhouse.io/v1, deckhouse.io/v1alpha1]
      kind:
        type: string
        enum: [YandexInstanceClass]
      someField:
        type: string
      unsafeObject:
        type: object
        x-unsafe: true
        properties:
           fieldA:
             type: string
           fieldB:
             type: string
`)

	require.NoError(t, schemaStore.upload(clusterConfigSchema))
	require.NoError(t, schemaStore.upload(moduleConfigSchema))
	require.NoError(t, schemaStore.upload(nodeGroupConfigSchema))
	require.NoError(t, schemaStore.upload(instanceClassConfigSchema))
	require.NoError(t, schemaStore.upload(unsafeObjectSchema))
	return schemaStore
}
