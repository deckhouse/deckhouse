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

package machinetemplate

import (
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	sigsyaml "sigs.k8s.io/yaml"

	"github.com/deckhouse/node-controller/internal/controller/nodegroup/machineclass"
)

// The parity harness. A provider migrating to the v2 contract must prove two things, on the real
// files it ships:
//
//  1. Render parity — the v2 template renders byte-identical spec to the v1 one on the same
//     inputs. The migration is a change of contract, not of provider logic.
//  2. Rollout parity — the declarative rolloutFields answer "does this change recreate machines?"
//     exactly as the v1 instance-class.checksum did. Every deviation must be listed, with a
//     reason, in rolloutExceptions — an unlisted one fails the test.
//
// Together they are what lets us claim the migration rolls nobody's machines: the object the
// cluster gets is the same, and the rule that names it reacts to the same changes.
//
// The v1 side is read from testdata/v1/<provider>, a snapshot of the provider files taken at
// migration time. It is intentionally a copy: the real v1 files are deleted from the provider
// modules by the migration, and the guarantee "v2 behaves like the v1 that was in production"
// must outlive them.

const (
	parityClusterUUID = "aa11bb22-cc33-dd44-ee55-ff6677889900"
	parityPodSubnet   = "10.111.0.0/16"
	parityNodeGroup   = "worker"
	parityZone        = "zone-a"
)

// The three namespaces of a postV1Fields key — the axis the excluded path belongs to.
const (
	instanceClassNamespace = "instanceClass"
	providerNamespace      = "provider"
	renderedNamespace      = "rendered"
)

type providerFixture struct {
	// name is the provider's cloud type, and also the testdata/v1 subdirectory.
	name string
	// contractPath points at the file the provider module really ships today.
	contractPath string
	// crdPath points at the provider's InstanceClass CRD — the authority on which fields exist.
	crdPath string
	// registrationPath points at the helm template publishing the provider's registration secret,
	// where the GVK of the machine template is declared a second time.
	registrationPath string
	// providerConfig is this provider's subtree of the d8-node-manager-cloud-provider secret.
	providerConfig map[string]any
	instanceClass  map[string]any
	// rolloutExceptions lists "<field>/<mutation>" cases where v1 and v2 deliberately disagree,
	// with the reason as the value. Keep it empty unless the difference is understood and cannot
	// roll an existing cluster.
	rolloutExceptions map[string]string
	// postV1Fields names the parts of the contract that did not exist when this provider's v1
	// snapshot was taken, with the reason as the value. v1 has no answer about such a field — its
	// template cannot render it and its checksum cannot hash it — so a comparison against v1 would
	// report the feature itself as a difference. Keys are namespaced dot-paths:
	//
	//	instanceClass.<path> — an InstanceClass field: excluded from the rollout-parity loops
	//	provider.<path>      — a cloud-provider config field: the same, on the provider axis
	//	rendered.<path>      — a path in the rendered object: dropped from the v2 object before it
	//	                       is compared with the v1 one
	//
	// Only the named path is excluded, so everything else about the provider is still compared, and
	// TestPostV1FieldsAreReal fails on an entry that no longer names anything.
	postV1Fields map[string]string
	// manualRolloutIDIgnoredByV1 records that this provider's v1 checksum template never read
	// manualRolloutID, so the operator's `manual-rollout-id` annotation did not roll its CAPI
	// machines at all. v2 honours the lever for every provider, in node-controller rather than in
	// each provider file; adoption stores the current id, so no migrating cluster rolls from it.
	manualRolloutIDIgnoredByV1 bool
}

// dynamixStoragePolicyIsPostV1 is the reason behind the only postV1Fields entries so far. Dynamix
// 4.6 made the storage policy the primary placement object and refuses to create a VM without one,
// which is a change of the module's own contract rather than of the migration: the v1 template
// rendered no such field and the v1 checksum hashed no such field, so there is nothing on the v1
// side to compare with.
const dynamixStoragePolicyIsPostV1 = "storagePolicy is new in Dynamix 4.6 — the v1 template and checksum predate it"

// dynamixPlacementIsPostV1 extends the same reasoning to SEP and pool selection: the v1 template
// rendered neither field and the v1 checksum hashed neither, so there is no v1 answer to compare
// the rollout of storageEndpoint and storagePool against.
const dynamixPlacementIsPostV1 = "SEP and pool selection were not supported by the v1 template or checksum"

func providerFixtures() []providerFixture {
	return []providerFixture{
		{
			name:    "yandex",
			crdPath: "../../../../../../030-cloud-provider-yandex/crds/instance_class.yaml",

			registrationPath: "../../../../../../030-cloud-provider-yandex/templates/registration.yaml",
			contractPath:     "../../../../../../030-cloud-provider-yandex/capi/template.yaml",
			providerConfig: map[string]any{
				"instanceClassDefaults":       map[string]any{"imageID": "fd8default"},
				"zoneToSubnetIdMap":           map[string]any{parityZone: "e9bsubnet"},
				"sshKey":                      "ssh-ed25519 AAAA",
				"nodeNetworkCIDR":             "10.222.0.0/16",
				"shouldAssignPublicIPAddress": false,
				"labels":                      map[string]any{"env": "test"},
			},
			instanceClass: map[string]any{
				"platformID":            "standard-v3",
				"cores":                 float64(4),
				"coreFraction":          float64(20),
				"memory":                float64(8192),
				"gpus":                  float64(0),
				"diskType":              "network-ssd",
				"diskSizeGB":            float64(80),
				"imageID":               "fd8image",
				"mainSubnet":            "e9bmain",
				"assignPublicIPAddress": true,
				"additionalSubnets":     []any{"e9badd1"},
				"preemptible":           false,
				"additionalLabels":      map[string]any{"class": "test"},
				"networkType":           "SoftwareAccelerated",
			},
			// The one yandex divergence is value-specific, not field-specific, so it cannot be
			// expressed here — see TestYandexDefaultDiskSizeDivergence.
		},
		{
			name:    "openstack",
			crdPath: "../../../../../../../ee/modules/030-cloud-provider-openstack/candi/openapi/instance_class.yaml",

			registrationPath: "../../../../../../../ee/modules/030-cloud-provider-openstack/templates/registration.yaml",
			contractPath:     "../../../../../../../ee/modules/030-cloud-provider-openstack/capi/template.yaml",
			providerConfig: map[string]any{
				"instances": map[string]any{
					"imageName":          "ubuntu-24-04",
					"sshKeyPairName":     "deckhouse",
					"securityGroups":     []any{"default"},
					"mainNetwork":        "public",
					"additionalNetworks": []any{"internal"},
				},
				"podNetworkMode":       "DirectRoutingWithPortSecurityEnabled",
				"internalNetworkNames": []any{"internal"},
				"tags":                 map[string]any{"env": "test"},
				// The openstack fixture is a Selectel-hosted cluster on purpose: `spec.preemptible`
				// only reaches Nova on Selectel (see the authURL gate in capi/template.yaml). Non-
				// Selectel behaviour has its own test — TestOpenstackPreemptibleNotEmittedOffSelectel.
				"connection": map[string]any{"authURL": "https://cloud.api.selcloud.ru/identity/v3"},
				// volumeAvailabilityZones mirrors Cinder's AZ list; parityZone must be in it so
				// the v2 template emits rootVolume.availabilityZone (v1 emits it unconditionally).
				// TestOpenstackRootVolumeAZOmittedWhenCinderZoneMissing covers the mismatch case.
				"volumeAvailabilityZones": []any{"zone-a"},
			},
			instanceClass: map[string]any{
				"flavorName":               "m1.large",
				"imageName":                "ubuntu-24-04-ic",
				"mainNetwork":              "ic-main",
				"additionalNetworks":       []any{"ic-additional"},
				"rootDiskSize":             float64(50),
				"additionalSecurityGroups": []any{"ic-sg"},
				"additionalTags":           map[string]any{"team": "platform"},
				"capacity":                 map[string]any{"cores": float64(4), "memory": "8Gi"},
			},
			rolloutExceptions: map[string]string{
				// `preemptible` (PR #21866) is absent from the fixture on purpose: it never shipped
				// under v1, so the field's history starts with "missing". The v1 checksum gates it
				// on truthiness, hashing `preemptible: false` exactly like a missing field, while
				// v2 compares by value and sees the transition to false as a change. The rendered
				// OpenStackMachineTemplate is identical either way (the CAPI template only emits
				// the tag when preemptible is truthy). Same trade-off as `additionalTags`: an
				// unnecessary rollout in exchange for never losing an edit — see TestEmptyValueDivergence.
				"preemptible/empty": "v1 gates on truthiness — preemptible:false hashes like missing",
				// `volumeTypeMap` is new in v2 — CloudEphemeral never had this field under v1 (only
				// CloudPermanent did, through OpenStackClusterConfiguration). The v1 checksum
				// template cannot see it, so setting it or emptying it hashes identically to the
				// pre-existing "missing" state. v2 lists the field in rolloutFields because the
				// chosen volume type is baked into the root volume at Cinder-create time — changing
				// it requires recreating the Machine, which is why CloudPermanent's terraform
				// treats volumeTypeMap as ForceNew. Both differences are "v2 rolls where v1 would
				// not", a strict superset — no cluster running v1 can regress on upgrade.
				"volumeTypeMap":       "new field in v2 — v1 checksum never saw it; v2 must roll because the volume type is fixed at creation",
				"volumeTypeMap/set":   "new field in v2 — v1 checksum never saw it; v2 must roll because the volume type is fixed at creation",
				"volumeTypeMap/empty": "new field in v2 — v1 checksum never saw it; v2 must roll because the volume type is fixed at creation",
			},
		},
		{
			name:    "huaweicloud",
			crdPath: "../../../../../../../ee/modules/030-cloud-provider-huaweicloud/candi/openapi/instance_class.yaml",

			registrationPath: "../../../../../../../ee/modules/030-cloud-provider-huaweicloud/templates/registration.yaml",
			contractPath:     "../../../../../../../ee/modules/030-cloud-provider-huaweicloud/capi/template.yaml",
			providerConfig: map[string]any{
				"subnetId":        "subnet-default",
				"securityGroupId": "sg-default",
			},
			instanceClass: map[string]any{
				"imageName":          "ubuntu-24-04",
				"flavorName":         "s6.large.2",
				"rootDiskSize":       float64(40),
				"rootDiskType":       "SSD",
				"subnets":            []any{"subnet-extra"},
				"mainNetwork":        "subnet-main",
				"additionalNetworks": []any{"subnet-additional"},
				"securityGroups":     []any{"sg-extra"},
				"serverGroupID":      "sg-id",
				"vipAddress":         "10.0.0.7",
			},
			manualRolloutIDIgnoredByV1: true,
		},
		{
			name:    "dynamix",
			crdPath: "../../../../../../../ee/modules/030-cloud-provider-dynamix/candi/openapi/instance_class.yaml",

			registrationPath: "../../../../../../../ee/modules/030-cloud-provider-dynamix/templates/registration.yaml",
			contractPath:     "../../../../../../../ee/modules/030-cloud-provider-dynamix/capi/template.yaml",
			providerConfig: map[string]any{
				"storagePolicy":   "storage_policy01",
				"storageEndpoint": "SEP_A",
				"storagePool":     "pool_a",
			},
			instanceClass: map[string]any{
				"imageName":       "ubuntu-24-04",
				"numCPUs":         float64(4),
				"memory":          float64(8192),
				"rootDiskSizeGb":  float64(40),
				"externalNetwork": "extnet",
				"storagePolicy":   "storage_policy02",
				"storageEndpoint": "SEP_B",
				"storagePool":     "pool_b",
			},
			postV1Fields: map[string]string{
				"instanceClass.storagePolicy":                 dynamixStoragePolicyIsPostV1,
				"provider.storagePolicy":                      dynamixStoragePolicyIsPostV1,
				"rendered.spec.template.spec.storagePolicy":   dynamixStoragePolicyIsPostV1,
				"instanceClass.storageEndpoint":               dynamixPlacementIsPostV1,
				"provider.storageEndpoint":                    dynamixPlacementIsPostV1,
				"rendered.spec.template.spec.storageEndpoint": dynamixPlacementIsPostV1,
				"instanceClass.storagePool":                   dynamixPlacementIsPostV1,
				"provider.storagePool":                        dynamixPlacementIsPostV1,
				"rendered.spec.template.spec.storagePool":     dynamixPlacementIsPostV1,
			},
			manualRolloutIDIgnoredByV1: true,
		},
		{
			name:    "vcd",
			crdPath: "../../../../../../../ee/modules/030-cloud-provider-vcd/candi/openapi/instance_class.yaml",

			registrationPath: "../../../../../../../ee/modules/030-cloud-provider-vcd/templates/registration.yaml",
			contractPath:     "../../../../../../../ee/modules/030-cloud-provider-vcd/capi/template.yaml",
			providerConfig: map[string]any{
				"metadata": map[string]any{"owner": "platform"},
			},
			instanceClass: map[string]any{
				"storageProfile":     "vSAN Default",
				"template":           "org/catalog/ubuntu-24-04",
				"rootDiskSizeGb":     float64(40),
				"sizingPolicy":       "4cpu-8ram",
				"placementPolicy":    "rack-1",
				"additionalMetadata": map[string]any{"team": "platform"},
			},
		},
		{
			name:    "zvirt",
			crdPath: "../../../../../../../ee/se-plus/modules/030-cloud-provider-zvirt/crds/instance_class.yaml",

			registrationPath: "../../../../../../../ee/se-plus/modules/030-cloud-provider-zvirt/templates/registration.yaml",
			contractPath:     "../../../../../../../ee/se-plus/modules/030-cloud-provider-zvirt/capi/template.yaml",
			providerConfig:   map[string]any{},
			instanceClass: map[string]any{
				"template":       "ubuntu-24-04",
				"vnicProfileID":  "vnic-1",
				"numCPUs":        float64(4),
				"memory":         float64(8192),
				"rootDiskSizeGb": float64(40),
			},
			manualRolloutIDIgnoredByV1: true,
		},
		{
			// vsphere renders the machine template through the v2 contract; the fixture keeps only
			// the provider fields v1 already read (server / vmFolderPath / instanceClassDefaults),
			// so mutation of any of them must render identically. v2-only inputs (datacenter,
			// zoneComputeClusterPaths, instances.mainNetwork fallback) are exercised by the
			// module's own template_tests — mixing them into the parity fixture would make v1 and
			// v2 disagree on the baseline and hide real regressions.
			name:    "vsphere",
			crdPath: "../../../../../../../ee/se-plus/modules/030-cloud-provider-vsphere/candi/openapi/instance_class.yaml",

			registrationPath: "../../../../../../../ee/se-plus/modules/030-cloud-provider-vsphere/templates/registration.yaml",
			contractPath:     "../../../../../../../ee/se-plus/modules/030-cloud-provider-vsphere/capi/template.yaml",
			providerConfig: map[string]any{
				"server":       "vcenter.example",
				"vmFolderPath": "dev/test",
				"instanceClassDefaults": map[string]any{
					"template":         "vm-templates/redos-8",
					"datastore":        "vsanDatastore",
					"resourcePoolPath": "e2e-rp",
					"disableTimesync":  true,
				},
			},
			instanceClass: map[string]any{
				"numCPUs":      float64(4),
				"memory":       float64(8192),
				"rootDiskSize": float64(40),
				"mainNetwork":  "VM Network",
			},
			rolloutExceptions: map[string]string{
				// Both resourcePool and datastore live in rolloutFields now: the
				// ensure_failure_domains hook creates a per-NG VSphereDeploymentZone whenever
				// either is set on the InstanceClass, and CAPV's overrideFunc reads both from
				// PlacementConstraint (the datastore branch requires the images/capv-
				// controller-manager/patches/003-datastore-on-deployment-zone.patch downstream
				// patch — upstream only reads datastore from FD topology).
				//
				// Optional string/list fields: v1 checksum wrapped them in `if $ic.<field>`
				// (truthy guards), so an empty-string / empty-list mutation left the checksum
				// unchanged. v2 declares them in rolloutFields and treats any mutation as a
				// change, which is stricter and safer — but the strictness is a deliberate
				// contract shift, not a regression, so the individual empty-mutations are
				// pinned as exceptions here.
				"template/empty":           "v1 checksum skipped empty template via `if $ic.template`; v2 rolls on any mutation",
				"additionalNetworks/empty": "v1 checksum skipped empty list via `if $ic.additionalNetworks`; v2 rolls on any mutation",
				"resourcePool/empty":       "v1 checksum skipped empty via `or $ic.resourcePool $defaults.resourcePoolPath`; v2 rolls on any mutation because the hook uses the key presence to select DZ",
				"datastore/empty":          "v1 checksum skipped empty via `or $ic.datastore $defaults.datastore`; v2 rolls on any mutation because the hook uses the key presence to select DZ",
			},
		},
	}
}

func (f providerFixture) legacyPath(file string) string {
	return filepath.Join("testdata", "v1", f.name, file)
}

// postV1Reason reports whether one path of one axis is a field the v1 snapshot predates.
func (f providerFixture) postV1Reason(namespace, path string) (string, bool) {
	reason, excluded := f.postV1Fields[namespace+"."+path]
	return reason, excluded
}

// withoutPostV1Fields drops the paths v1 never rendered from a v2 object, so that everything else
// about it is still compared with the v1 render.
func (f providerFixture) withoutPostV1Fields(t *testing.T, object map[string]any) map[string]any {
	t.Helper()

	out := deepCopySpec(t, object)
	for key := range f.postV1Fields {
		if path, isRendered := strings.CutPrefix(key, renderedNamespace+"."); isRendered {
			deletePath(out, path)
		}
	}
	return out
}

// TestProviderRenderParity renders every migrated provider through both engines and requires the
// resulting objects to be identical.
func TestProviderRenderParity(t *testing.T) {
	for _, fixture := range providerFixtures() {
		t.Run(fixture.name, func(t *testing.T) {
			contract := loadContract(t, fixture.contractPath)

			v2Object, err := Render(contract, RenderContext{
				InstanceClass: fixture.instanceClass,
				Provider:      fixture.providerConfig,
				Zone:          parityZone,
				NodeGroupName: parityNodeGroup,
				Cluster: ClusterFacts{
					UUID:      parityClusterUUID,
					PodSubnet: parityPodSubnet,
				},
			})
			require.NoError(t, err, "v2 template must render")

			v1Object := renderLegacyTemplate(t, fixture)

			assert.Equal(t, v1Object, fixture.withoutPostV1Fields(t, v2Object),
				"v2 must render exactly what v1 rendered: a different object here means the migration "+
					"changes machines, not just the contract")
		})
	}
}

// TestProviderRolloutParity mutates every field of the fixture InstanceClass and requires the v2
// rolloutFields decision to match the v1 checksum decision.
func TestProviderRolloutParity(t *testing.T) {
	for _, fixture := range providerFixtures() {
		t.Run(fixture.name, func(t *testing.T) {
			contract := loadContract(t, fixture.contractPath)
			checksumTemplate, err := os.ReadFile(fixture.legacyPath("instance-class.checksum"))
			require.NoError(t, err)

			baseChecksum := renderLegacyChecksum(t, fixture, checksumTemplate, fixture.instanceClass, "")

			for _, path := range mutationPaths(fixture, contract) {
				t.Run(path, func(t *testing.T) {
					// An InstanceClass field added after the v1 checksum was frozen has no v1
					// counterpart to agree with: v1 cannot hash a field it never knew. Such a
					// field states its reason in rolloutExceptions, the same way provider-config
					// fields introduced with the v2 contract do.
					if reason, documented := fixture.rolloutExceptions[path]; documented {
						t.Skip(reason)
					}

					if reason, excluded := fixture.postV1Reason(instanceClassNamespace, path); excluded {
						t.Skip(reason)
					}

					mutated := mutateSpec(t, fixture.instanceClass, path)

					v1Rolls := renderLegacyChecksum(t, fixture, checksumTemplate, mutated, "") != baseChecksum

					changes, err := Changes(fixture.instanceClass, mutated, contract.RolloutFields)
					require.NoError(t, err)
					v2Rolls := len(changes) > 0

					assert.Equal(t, v1Rolls, v2Rolls,
						"changing %s: v1 checksum rolls=%v, v2 rolloutFields rolls=%v — either fix "+
							"rolloutFields or document the difference in rolloutExceptions",
						path, v1Rolls, v2Rolls)
				})
			}
		})
	}
}

// TestProviderConfigRolloutParity is the second axis of the v1 checksum context: the cloud-provider
// config. TestProviderRolloutParity mutates the InstanceClass only, and rolloutFields can name
// nothing else, so nothing in the v2 contract hints that a provider config change ever recreated
// machines — yet the v1 vcd checksum merged the provider-wide `metadata` into the hash, and the
// VCDClusterConfiguration schema promises that recreation to the user in so many words.
func TestProviderConfigRolloutParity(t *testing.T) {
	for _, fixture := range providerFixtures() {
		t.Run(fixture.name, func(t *testing.T) {
			contract := loadContract(t, fixture.contractPath)
			checksumTemplate, err := os.ReadFile(fixture.legacyPath("instance-class.checksum"))
			require.NoError(t, err)

			baseChecksum := renderLegacyChecksum(t, fixture, checksumTemplate, fixture.instanceClass, "")

			for _, path := range providerMutationPaths(fixture, contract) {
				t.Run(path, func(t *testing.T) {
					if reason, documented := fixture.rolloutExceptions[path]; documented {
						t.Skip(reason)
					}

					if reason, excluded := fixture.postV1Reason(providerNamespace, path); excluded {
						t.Skip(reason)
					}

					mutated := mutateSpec(t, fixture.providerConfig, path)

					mutatedChecksum := renderLegacyChecksumWithProvider(t, fixture, checksumTemplate, fixture.instanceClass, mutated, "")
					v1Rolls := mutatedChecksum != baseChecksum

					changes, err := Changes(fixture.providerConfig, mutated, contract.ProviderRolloutFields)
					require.NoError(t, err)
					v2Rolls := len(changes) > 0

					assert.Equal(t, v1Rolls, v2Rolls,
						"changing provider config %s: v1 checksum rolls=%v, v2 providerRolloutFields rolls=%v — "+
							"either fix providerRolloutFields or document the difference in rolloutExceptions",
						path, v1Rolls, v2Rolls)
				})
			}
		})
	}
}

// TestProviderConfigRenderParity is the other half of the same question: the rollout decision lost
// the provider config, but did the template itself? TestProviderRenderParity compares one render on
// one fixture, so a v2 template that stopped reading an input renders identically to v1 as long as
// nobody changes that input. Mutating it is what tells the two apart.
func TestProviderConfigRenderParity(t *testing.T) {
	for _, fixture := range providerFixtures() {
		t.Run(fixture.name, func(t *testing.T) {
			contract := loadContract(t, fixture.contractPath)

			for _, path := range providerMutationPaths(fixture, contract) {
				t.Run(path, func(t *testing.T) {
					mutated := fixture
					mutated.providerConfig = mutateSpec(t, fixture.providerConfig, path)

					v1Object, err := renderLegacySpec(t, mutated, fixture.instanceClass)
					require.NoError(t, err, "v1 template must still render")
					v2Object, err := renderV2Spec(mutated, contract, fixture.instanceClass)
					require.NoError(t, err, "v2 template must still render")

					assert.Equal(t, v1Object, fixture.withoutPostV1Fields(t, v2Object),
						"changing provider config %s renders differently under v2: the migrated template "+
							"reads a different set of provider inputs than the v1 one", path)
				})
			}
		})
	}
}

// TestProviderConfigFixtureCoversTheAxis keeps TestProviderConfigRolloutParity from passing by
// having nothing to mutate. A provider whose v1 checksum read the helm values, or whose v2 template
// reads .provider, depends on the cloud-provider config — and an empty fixture would silently drop
// exactly the axis that hid the vcd regression.
func TestProviderConfigFixtureCoversTheAxis(t *testing.T) {
	for _, fixture := range providerFixtures() {
		t.Run(fixture.name, func(t *testing.T) {
			contract := loadContract(t, fixture.contractPath)
			checksumTemplate, err := os.ReadFile(fixture.legacyPath("instance-class.checksum"))
			require.NoError(t, err)

			v1ReadsConfig := strings.Contains(string(checksumTemplate), ".Values")
			v2ReadsConfig := strings.Contains(contract.Template, ".provider")
			if !v1ReadsConfig && !v2ReadsConfig {
				return
			}

			assert.NotEmpty(t, fixture.providerConfig,
				"the v1 checksum reads .Values=%v and the v2 template reads .provider=%v, so this provider "+
					"depends on the cloud-provider config: the fixture must carry one for the parity harness to mutate",
				v1ReadsConfig, v2ReadsConfig)
		})
	}
}

// TestProviderRolloutFieldsResolveInTheConfig pins providerRolloutFields to the shape of the
// provider subtree of d8-node-manager-cloud-provider — which is the contract, not the
// ProviderClusterConfiguration or the ModuleConfig behind it. registration.yaml is free to move to
// an mc-driven source as long as it keeps publishing the same keys.
//
// Renaming a key is what breaks: the declared path stops resolving, so the current value compares
// as absent against a snapshot that still holds it, and every machine of the provider rolls. A
// provider reshaping its subtree must update this fixture, and then this test says whether
// providerRolloutFields moved with it.
func TestProviderRolloutFieldsResolveInTheConfig(t *testing.T) {
	for _, fixture := range providerFixtures() {
		t.Run(fixture.name, func(t *testing.T) {
			contract := loadContract(t, fixture.contractPath)

			for _, field := range contract.ProviderRolloutFields {
				_, found, err := unstructured.NestedFieldNoCopy(fixture.providerConfig, strings.Split(field, ".")...)
				require.NoError(t, err, "providerRolloutFields %s runs through a non-map in the provider config", field)
				assert.True(t, found,
					"providerRolloutFields names %s, but the provider config publishes no such key — "+
						"either the subtree was reshaped and the list was not, or the fixture is stale", field)
			}
		})
	}
}

// TestPostV1FieldsAreReal is what keeps the postV1Fields escape hatch honest. Every entry both
// narrows a comparison and makes a claim — "v1 has no answer about this path" — and the claim is
// what is checked here, on the archived v1 files themselves: the checksum must ignore the field and
// the v1 template must not render it. An entry about a field v1 does know would silently switch off
// a real comparison, which is the one failure this hatch could cause.
//
// The path must also still name something on its own axis, so an entry cannot outlive the field it
// excuses — a rename or a moved rendered path fails here rather than passing quietly.
func TestPostV1FieldsAreReal(t *testing.T) {
	for _, fixture := range providerFixtures() {
		if len(fixture.postV1Fields) == 0 {
			continue
		}

		t.Run(fixture.name, func(t *testing.T) {
			contract := loadContract(t, fixture.contractPath)
			checksumTemplate, err := os.ReadFile(fixture.legacyPath("instance-class.checksum"))
			require.NoError(t, err)
			baseChecksum := renderLegacyChecksum(t, fixture, checksumTemplate, fixture.instanceClass, "")

			v1Object, err := renderLegacySpec(t, fixture, fixture.instanceClass)
			require.NoError(t, err)
			v2Object, err := renderV2Spec(fixture, contract, fixture.instanceClass)
			require.NoError(t, err)
			crdFields := crdSpecFields(t, fixture.crdPath)

			for key, reason := range fixture.postV1Fields {
				t.Run(key, func(t *testing.T) {
					assert.NotEmpty(t, reason, "an exclusion must say why v1 has no answer about the field")

					namespace, path, split := strings.Cut(key, ".")
					require.True(t, split, "a postV1Fields key is <namespace>.<path>")
					segments := strings.Split(path, ".")

					switch namespace {
					case instanceClassNamespace:
						assert.True(t,
							slices.ContainsFunc(crdFields, func(field crdField) bool { return field.path == path }),
							"the provider InstanceClass CRD declares no %s", path)

						mutated := mutateSpec(t, fixture.instanceClass, path)
						assert.Equal(t, baseChecksum,
							renderLegacyChecksum(t, fixture, checksumTemplate, mutated, ""),
							"the v1 checksum does react to %s, so v1 does have an answer about it and the "+
								"rollout comparison must not be excluded", path)
					case providerNamespace:
						_, found, err := unstructured.NestedFieldNoCopy(fixture.providerConfig, segments...)
						require.NoError(t, err)
						assert.True(t, found, "the provider config fixture publishes no %s", path)

						mutated := mutateSpec(t, fixture.providerConfig, path)
						assert.Equal(t, baseChecksum,
							renderLegacyChecksumWithProvider(t, fixture, checksumTemplate, fixture.instanceClass, mutated, ""),
							"the v1 checksum does react to provider config %s, so the rollout comparison "+
								"must not be excluded", path)
					case renderedNamespace:
						_, found, err := unstructured.NestedFieldNoCopy(v2Object, segments...)
						require.NoError(t, err)
						assert.True(t, found, "the template renders no %s", path)

						_, found, err = unstructured.NestedFieldNoCopy(v1Object, segments...)
						require.NoError(t, err)
						assert.False(t, found,
							"the v1 template does render %s, so dropping it from the v2 object hides a real "+
								"difference between the two engines", path)
					default:
						t.Fatalf("unknown postV1Fields namespace %q", namespace)
					}
				})
			}
		})
	}
}

// TestProviderManualRolloutIDParity checks the operator's explicit lever separately: it does not
// live in the InstanceClass, so the field-mutation loop cannot reach it.
func TestProviderManualRolloutIDParity(t *testing.T) {
	for _, fixture := range providerFixtures() {
		t.Run(fixture.name, func(t *testing.T) {
			checksumTemplate, err := os.ReadFile(fixture.legacyPath("instance-class.checksum"))
			require.NoError(t, err)

			base := renderLegacyChecksum(t, fixture, checksumTemplate, fixture.instanceClass, "")
			rolled := renderLegacyChecksum(t, fixture, checksumTemplate, fixture.instanceClass, "2026-07-31")
			v1Rolls := base != rolled

			// v2 compares the stored manual-rollout-id for every provider, in node-controller
			// rather than in the provider file — see ensureMachineTemplateGeneration. So the only
			// possible difference is a provider whose v1 checksum ignored the annotation, and each
			// such provider has to say so in its fixture.
			assert.Equal(t, !fixture.manualRolloutIDIgnoredByV1, v1Rolls,
				"the v1 behaviour of manual-rollout-id changed: update the fixture or the migration notes")
		})
	}
}

// TestYandexDefaultDiskSizeDivergence pins the single known v1/v2 disagreement, which is about a
// value rather than a field: the v1 yandex checksum dropped diskSizeGB when it equalled the
// default 50, so writing an explicit `diskSizeGB: 50` into an InstanceClass that had none did not
// roll. v2 compares values as they are, so it does.
//
// It cannot roll an existing cluster: on the first v2 reconcile node-controller adopts the live
// template and stores the spec as it is, so nothing differs until the user really edits the field.
func TestYandexDefaultDiskSizeDivergence(t *testing.T) {
	fixture := fixtureByName(t, "yandex")

	contract := loadContract(t, fixture.contractPath)
	checksumTemplate, err := os.ReadFile(fixture.legacyPath("instance-class.checksum"))
	require.NoError(t, err)

	withoutDiskSize := deepCopySpec(t, fixture.instanceClass)
	delete(withoutDiskSize, "diskSizeGB")
	withDefaultDiskSize := deepCopySpec(t, withoutDiskSize)
	withDefaultDiskSize["diskSizeGB"] = float64(50)

	v1Base := renderLegacyChecksum(t, fixture, checksumTemplate, withoutDiskSize, "")
	v1Default := renderLegacyChecksum(t, fixture, checksumTemplate, withDefaultDiskSize, "")
	assert.Equal(t, v1Base, v1Default, "v1 ignored an explicit default disk size")

	changes, err := Changes(withoutDiskSize, withDefaultDiskSize, contract.RolloutFields)
	require.NoError(t, err)
	assert.Len(t, changes, 1, "v2 sees an added field as a change")
	assert.Equal(t, "diskSizeGB", changes[0].Path)
}

// TestYandexPreemptibleGatedEmission pins the gated emission of preemptible: the v1 reference
// template never rendered it into the YandexMachineTemplate (it only fed the rollout checksum),
// so v2 renders spec.template.spec.preemptible only when truthy and omits the key otherwise -- an
// unconditional emit would add a key v1 never had and break TestProviderRenderParity for the
// yandex fixture, whose instanceClass carries "preemptible": false.
func TestYandexPreemptibleGatedEmission(t *testing.T) {
	fixture := fixtureByName(t, "yandex")
	contract := loadContract(t, fixture.contractPath)

	withPreemptible := deepCopySpec(t, fixture.instanceClass)
	withPreemptible["preemptible"] = true

	obj, err := renderV2Spec(fixture, contract, withPreemptible)
	require.NoError(t, err)
	spec := obj["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)
	assert.Equal(t, true, spec["preemptible"], "preemptible: true must render into the YandexMachineTemplate")

	withoutPreemptible := deepCopySpec(t, fixture.instanceClass)
	delete(withoutPreemptible, "preemptible")

	obj, err = renderV2Spec(fixture, contract, withoutPreemptible)
	require.NoError(t, err)
	spec = obj["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)
	assert.NotContains(t, spec, "preemptible", "an absent preemptible must not appear in the rendered object")
}

// TestDynamixStoragePolicyFallback pins the one thing about the dynamix template the parity harness
// cannot ask v1 about, because v1 had no such field: where the storage policy comes from. Dynamix
// 4.6 creates no VM without one and the DynamixMachineTemplate CRD requires the field, so the
// template must prefer the InstanceClass override, fall back to the cluster-wide value the module
// publishes into the provider config, and refuse to render at all with neither — rendering an
// object the API server rejects, or one silently placed in the wrong policy, are both worse.
func TestDynamixStoragePolicyFallback(t *testing.T) {
	fixture := fixtureByName(t, "dynamix")
	contract := loadContract(t, fixture.contractPath)

	// The smallest InstanceClass a user can create: the three fields DynamixInstanceClass requires.
	baseInstanceClass := map[string]any{
		"imageName": "ubuntu-24-04",
		"numCPUs":   float64(4),
		"memory":    float64(8192),
	}
	renderedPolicy := func(t *testing.T, override, clusterWide map[string]any) (string, error) {
		t.Helper()

		instanceClass := deepCopySpec(t, baseInstanceClass)
		for key, value := range override {
			instanceClass[key] = value
		}

		object, err := Render(contract, RenderContext{
			InstanceClass: instanceClass,
			Provider:      clusterWide,
			Zone:          parityZone,
			NodeGroupName: parityNodeGroup,
			Cluster: ClusterFacts{
				UUID:      parityClusterUUID,
				PodSubnet: parityPodSubnet,
			},
		})
		if err != nil {
			return "", err
		}
		policy, found, err := unstructured.NestedString(object, "spec", "template", "spec", "storagePolicy")
		require.NoError(t, err)
		require.True(t, found, "the CRD requires storagePolicy, so the template must always render it")
		return policy, nil
	}

	clusterWide := map[string]any{"storagePolicy": "cluster-wide"}

	t.Run("the InstanceClass override wins", func(t *testing.T) {
		policy, err := renderedPolicy(t, map[string]any{"storagePolicy": "per-instance-class"}, clusterWide)
		require.NoError(t, err)
		assert.Equal(t, "per-instance-class", policy)
	})

	t.Run("without an override the cluster-wide policy is used", func(t *testing.T) {
		policy, err := renderedPolicy(t, nil, clusterWide)
		require.NoError(t, err)
		assert.Equal(t, "cluster-wide", policy)
	})

	t.Run("an empty override is not a policy", func(t *testing.T) {
		policy, err := renderedPolicy(t, map[string]any{"storagePolicy": ""}, clusterWide)
		require.NoError(t, err)
		assert.Equal(t, "cluster-wide", policy)
	})

	t.Run("neither is an error naming the field", func(t *testing.T) {
		_, err := renderedPolicy(t, nil, map[string]any{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "storagePolicy")
	})
}

// TestDynamixStoragePolicyRolls is the other half of what postV1Fields excludes. The parity loops
// can only ask "did v1 roll for this too?", and v1 has no answer here — but the answer v2 must give
// is the whole point of the field: Dynamix places the boot disk when the VM is created and cannot
// move it, so a policy change that did not recreate the node would leave a node running in a policy
// its configuration no longer names, silently. So this asks v2 alone, on both axes the effective
// policy can come from.
func TestDynamixStoragePolicyRolls(t *testing.T) {
	fixture := fixtureByName(t, "dynamix")
	contract := loadContract(t, fixture.contractPath)

	for _, axis := range []struct {
		name   string
		spec   map[string]any
		fields []string
	}{
		{name: "InstanceClass override", spec: fixture.instanceClass, fields: contract.RolloutFields},
		{name: "cluster-wide value", spec: fixture.providerConfig, fields: contract.ProviderRolloutFields},
	} {
		t.Run(axis.name, func(t *testing.T) {
			require.Contains(t, axis.fields, "storagePolicy")

			before := deepCopySpec(t, axis.spec)
			require.Contains(t, before, "storagePolicy", "the fixture must set the policy on this axis")

			after := deepCopySpec(t, before)
			after["storagePolicy"] = "another-policy"

			changes, err := Changes(before, after, axis.fields)
			require.NoError(t, err)
			require.Len(t, changes, 1)
			assert.Equal(t, "storagePolicy", changes[0].Path,
				"changing the storage policy must create a new generation, which is what recreates the machines")
		})
	}

	// Dropping the override is the third way the effective policy changes, and the only one where
	// the InstanceClass field ends up absent rather than different: the machine moves to the
	// cluster-wide policy, so it has to be recreated for exactly the same reason.
	t.Run("dropping the override rolls too", func(t *testing.T) {
		contract := loadContract(t, fixture.contractPath)

		withOverride := deepCopySpec(t, fixture.instanceClass)
		require.Contains(t, withOverride, "storagePolicy")
		withoutOverride := deepCopySpec(t, withOverride)
		delete(withoutOverride, "storagePolicy")

		changes, err := Changes(withOverride, withoutOverride, contract.RolloutFields)
		require.NoError(t, err)
		require.Len(t, changes, 1)
		assert.Equal(t, "storagePolicy", changes[0].Path)

		before, err := renderV2Spec(fixture, contract, withOverride)
		require.NoError(t, err)
		after, err := renderV2Spec(fixture, contract, withoutOverride)
		require.NoError(t, err)
		assert.NotEqual(t, before, after,
			"the machine template must follow the effective policy: same object here would mean the "+
				"cluster-wide value never reached the machine")
	})
}

// TestDynamixPlacementInheritance pins how the three placement fields combine. The parity harness
// cannot ask v1 about SEP and pool: v1 had neither. A NodeGroup whose InstanceClass sets nothing
// inherits the whole cluster tuple; any placement field in the InstanceClass switches the whole
// placement to the InstanceClass, so a policy-only override must not silently borrow the cluster
// SEP or pool — that is a combination neither the user nor the platform was told about.
func TestDynamixPlacementInheritance(t *testing.T) {
	fixture := fixtureByName(t, "dynamix")
	contract := loadContract(t, fixture.contractPath)
	cluster := map[string]any{"storagePolicy": "cluster-policy", "storageEndpoint": "SEP_A", "storagePool": "pool_a"}
	for _, tc := range []struct {
		name            string
		placement, want map[string]any
	}{
		{name: "inherit the entire cluster tuple", want: cluster},
		{name: "policy override does not inherit SEP or pool", placement: map[string]any{"storagePolicy": "cluster-policy"}, want: map[string]any{"storagePolicy": "cluster-policy"}},
		{name: "SEP override does not inherit pool", placement: map[string]any{"storagePolicy": "cluster-policy", "storageEndpoint": "SEP_B"}, want: map[string]any{"storagePolicy": "cluster-policy", "storageEndpoint": "SEP_B"}},
		{name: "override the entire tuple", placement: map[string]any{"storagePolicy": "other", "storageEndpoint": "SEP_B", "storagePool": "pool_b"}, want: map[string]any{"storagePolicy": "other", "storageEndpoint": "SEP_B", "storagePool": "pool_b"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			class := deepCopySpec(t, fixture.instanceClass)
			for _, key := range []string{"storagePolicy", "storageEndpoint", "storagePool"} {
				delete(class, key)
			}
			for k, v := range tc.placement {
				class[k] = v
			}
			obj, err := Render(contract, RenderContext{
				InstanceClass: class,
				Provider:      cluster,
				Zone:          parityZone,
				NodeGroupName: parityNodeGroup,
				Cluster: ClusterFacts{
					UUID:      parityClusterUUID,
					PodSubnet: parityPodSubnet,
				},
			})
			require.NoError(t, err)
			spec, found, err := unstructured.NestedMap(obj, "spec", "template", "spec")
			require.NoError(t, err)
			require.True(t, found)
			placement := make(map[string]any)
			for _, k := range []string{"storagePolicy", "storageEndpoint", "storagePool"} {
				if v, ok := spec[k]; ok {
					placement[k] = v
				}
			}
			assert.Equal(t, tc.want, placement)
		})
	}
}

// TestDynamixPlacementRolloutFields covers what postV1Fields excludes for SEP and pool: the parity
// loops cannot compare their rollout with v1, so the contract is checked directly — on both axes,
// and with the "existing snapshot has no such field" case, because a policy-only cluster must not
// roll on upgrade.
func TestDynamixPlacementRolloutFields(t *testing.T) {
	fixture := fixtureByName(t, "dynamix")
	contract := loadContract(t, fixture.contractPath)
	for _, axis := range []struct {
		name   string
		spec   map[string]any
		fields []string
	}{
		{"instance class", fixture.instanceClass, contract.RolloutFields},
		{"cluster defaults", fixture.providerConfig, contract.ProviderRolloutFields},
	} {
		for _, field := range []string{"storageEndpoint", "storagePool"} {
			t.Run(axis.name+"/"+field, func(t *testing.T) {
				after := deepCopySpec(t, axis.spec)
				after[field] = "new-value"
				changes, err := Changes(axis.spec, after, axis.fields)
				require.NoError(t, err)
				require.Len(t, changes, 1)
				assert.Equal(t, field, changes[0].Path)
			})
		}
	}
	// Existing snapshots have no SEP or pool. The extra contract fields don't roll a policy-only cluster.
	before := map[string]any{"storagePolicy": "policy"}
	changes, err := Changes(before, deepCopySpec(t, before), contract.ProviderRolloutFields)
	require.NoError(t, err)
	assert.Empty(t, changes)
}

func fixtureByName(t *testing.T, name string) providerFixture {
	t.Helper()
	for _, fixture := range providerFixtures() {
		if fixture.name == name {
			return fixture
		}
	}
	t.Fatalf("no provider fixture named %q", name)
	return providerFixture{}
}

func loadContract(t *testing.T, path string) *Contract {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err, "provider must ship the v2 contract file")
	contract, err := ParseContract(data)
	require.NoError(t, err, "provider contract must be valid")
	return contract
}

// renderLegacyTemplate renders the v1 machine-template.yaml in the v1 context (the synthetic helm
// values tree) and strips the metadata block v1 templates carried themselves — under v2
// node-controller stamps it.
func renderLegacyTemplate(t *testing.T, fixture providerFixture) map[string]any {
	t.Helper()
	obj, err := renderLegacySpec(t, fixture, fixture.instanceClass)
	require.NoError(t, err, "v1 template must still render (it is the reference)")
	return obj
}

// renderLegacySpec renders the archived v1 template for an arbitrary InstanceClass spec, returning
// the render error instead of failing: the edge-case specs below assert that both engines accept
// or refuse the same input.
func renderLegacySpec(t *testing.T, fixture providerFixture, instanceClass map[string]any) (map[string]any, error) {
	t.Helper()

	templateContent, err := os.ReadFile(fixture.legacyPath("machine-template.yaml"))
	require.NoError(t, err)

	nodeGroupValues := legacyNodeGroupValues(instanceClass, "")
	renderCtx := map[string]any{
		"Values": map[string]any{
			"global": map[string]any{
				"discovery": map[string]any{
					"clusterUUID": parityClusterUUID,
					"podSubnet":   parityPodSubnet,
				},
			},
			"nodeManager": map[string]any{
				"internal": map[string]any{
					"cloudProvider": map[string]any{fixture.name: fixture.providerConfig},
				},
			},
		},
		"nodeGroup":             nodeGroupValues,
		"zoneName":              parityZone,
		"templateName":          parityNodeGroup + "-8ad9c341",
		"instanceClassChecksum": "3f7a02c1",
	}

	rendered, err := machineclass.RenderMachineClass(templateContent, renderCtx)
	if err != nil {
		return nil, err
	}

	obj := map[string]any{}
	if err := sigsyaml.Unmarshal(rendered, &obj); err != nil {
		return nil, err
	}
	delete(obj, "metadata")
	return obj, nil
}

// renderV2Spec is the v2 side of the same comparison.
func renderV2Spec(fixture providerFixture, contract *Contract, instanceClass map[string]any) (map[string]any, error) {
	return Render(contract, RenderContext{
		InstanceClass: instanceClass,
		Provider:      fixture.providerConfig,
		Zone:          parityZone,
		NodeGroupName: parityNodeGroup,
		Cluster: ClusterFacts{
			UUID:      parityClusterUUID,
			PodSubnet: parityPodSubnet,
		},
	})
}

func renderLegacyChecksum(t *testing.T, fixture providerFixture, template []byte, instanceClass map[string]any, rolloutID string) string {
	t.Helper()
	return renderLegacyChecksumWithProvider(t, fixture, template, instanceClass, fixture.providerConfig, rolloutID)
}

func renderLegacyChecksumWithProvider(t *testing.T, fixture providerFixture, template []byte, instanceClass, providerConfig map[string]any, rolloutID string) string {
	t.Helper()
	cloudProvider := map[string]any{fixture.name: providerConfig}
	checksum, err := machineclass.RenderChecksum(template, legacyNodeGroupValues(instanceClass, rolloutID), cloudProvider)
	require.NoError(t, err)
	return checksum
}

func legacyNodeGroupValues(instanceClass map[string]any, rolloutID string) map[string]any {
	return map[string]any{
		"name":            parityNodeGroup,
		"instanceClass":   instanceClass,
		"manualRolloutID": rolloutID,
		"cloudInstances": map[string]any{
			"classReference": map[string]any{"name": parityNodeGroup + "-class"},
		},
	}
}

// mutationPaths is every leaf of the fixture InstanceClass plus every rolloutField the fixture
// does not set — so the harness covers both "value changed" and "field appeared".
func mutationPaths(fixture providerFixture, contract *Contract) []string {
	paths := map[string]struct{}{}
	collectLeafPaths(fixture.instanceClass, "", paths)
	for _, field := range contract.RolloutFields {
		paths[field] = struct{}{}
	}

	out := make([]string, 0, len(paths))
	for path := range paths {
		out = append(out, path)
	}
	sort.Strings(out)
	return out
}

// providerMutationPaths is the same idea as mutationPaths, over the cloud-provider config.
func providerMutationPaths(fixture providerFixture, contract *Contract) []string {
	paths := map[string]struct{}{}
	collectLeafPaths(fixture.providerConfig, "", paths)
	for _, field := range contract.ProviderRolloutFields {
		paths[field] = struct{}{}
	}

	out := make([]string, 0, len(paths))
	for path := range paths {
		out = append(out, path)
	}
	sort.Strings(out)
	return out
}

func collectLeafPaths(value map[string]any, prefix string, out map[string]struct{}) {
	for key, val := range value {
		path := key
		if prefix != "" {
			path = prefix + "." + key
		}
		if nested, ok := val.(map[string]any); ok && len(nested) > 0 {
			collectLeafPaths(nested, path, out)
			continue
		}
		out[path] = struct{}{}
	}
}

// mutateSpec returns a deep copy of the spec with one path changed to a value that is different
// but still type-plausible, so provider templates keep rendering.
func mutateSpec(t *testing.T, spec map[string]any, path string) map[string]any {
	t.Helper()

	mutated := deepCopySpec(t, spec)
	segments := strings.Split(path, ".")
	current := mutated
	for _, segment := range segments[:len(segments)-1] {
		next, ok := current[segment].(map[string]any)
		if !ok {
			next = map[string]any{}
			current[segment] = next
		}
		current = next
	}
	last := segments[len(segments)-1]
	current[last] = mutatedValue(current[last])
	return mutated
}

func mutatedValue(value any) any {
	switch typed := value.(type) {
	case string:
		return typed + "-changed"
	case float64:
		return typed + 1
	case bool:
		return !typed
	case []any:
		return append(append([]any{}, typed...), "extra")
	case map[string]any:
		out := map[string]any{"extra": "value"}
		for k, v := range typed {
			out[k] = v
		}
		return out
	default:
		// absent field: give it a value, which is the "field appeared" case
		return "value"
	}
}

func deepCopySpec(t *testing.T, spec map[string]any) map[string]any {
	t.Helper()
	return runtime.DeepCopyJSON(spec)
}
