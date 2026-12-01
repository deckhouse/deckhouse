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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/deckhouse/deckhouse/go_lib/machinetemplate/machineclass"
	"github.com/deckhouse/deckhouse/go_lib/machinetemplate/providertest/fixture"
	"github.com/deckhouse/deckhouse/go_lib/machinetemplate/providertest/mcm"
)

// awsMCMSuite is the mcm suite of the module.
func awsMCMSuite() mcm.Suite {
	return mcm.Suite{
		Module:         fixture.Module{Provider: "aws"},
		ChecksumValues: awsChecksumValues(false),
	}
}

func TestMachineClass(t *testing.T) {
	mcm.Run(t, awsMCMSuite())
}

func TestRenderMachineClass_AWSByteParity(t *testing.T) {
	mc := awsMCMSuite().RenderTemplate(t, awsRenderContext())

	assert.Equal(t, "machine.sapcloud.io/v1alpha1", mc["apiVersion"])
	assert.Equal(t, "AWSMachineClass", mc["kind"])

	meta := mc["metadata"].(map[string]any)
	// name = {ng.name}-{sha256(clusterUUID+zone)[:8]}
	assert.Equal(t, "worker-", meta["name"].(string)[:7])
	assert.Len(t, meta["name"], len("worker-")+8)
	assert.Equal(t, "d8-cloud-instance-manager", meta["namespace"])
	labels := meta["labels"].(map[string]any)
	assert.Equal(t, "deckhouse", labels["heritage"])
	assert.Equal(t, "node-manager", labels["module"])

	spec := mc["spec"].(map[string]any)
	assert.Equal(t, "ami-default", spec["ami"], "ami falls back to cloudProvider default")
	assert.NotContains(t, spec, "metadataOptions", "IMDSv1-compatible behavior is preserved by default")
	assert.Equal(t, "eu-central-1", spec["region"])
	assert.Equal(t, "m5.large", spec["machineType"])
	assert.Equal(t, "kube-key", spec["keyName"])
	assert.Equal(t, "node-profile", spec["iam"].(map[string]any)["name"])

	nifs := spec["networkInterfaces"].([]any)
	nif := nifs[0].(map[string]any)
	assert.Equal(t, "subnet-aaa", nif["subnetID"], "subnetID resolved from zoneToSubnetIdMap")
	assert.Equal(t, true, nif["associatePublicIPAddress"])
	// securityGroupIDs = uniq(base ∪ instanceClass)
	assert.ElementsMatch(t, []any{"sg-base", "sg-extra"}, nif["securityGroupIDs"])

	// secretRef name == metadata.name (same hash idiom)
	secretRef := spec["secretRef"].(map[string]any)
	assert.Equal(t, meta["name"], secretRef["name"])
	assert.Equal(t, "d8-cloud-instance-manager", secretRef["namespace"])
}
func TestRenderMachineClass_AWSIMDSv2(t *testing.T) {
	ctx := awsRenderContext()
	cloudProvider, found, err := fixture.NestedMap(ctx, "Values", "nodeManager", "internal", "cloudProvider")
	require.NoError(t, err)
	require.True(t, found)
	awsConfig := cloudProvider["aws"].(map[string]any)
	awsConfig["imdsv2"] = true

	mc := awsMCMSuite().RenderTemplate(t, ctx)

	spec := mc["spec"].(map[string]any)
	assert.Equal(t, map[string]any{
		"httpEndpoint":            "enabled",
		"httpTokens":              "required",
		"httpPutResponseHopLimit": float64(1),
	}, spec["metadataOptions"])
}
func TestRenderMachineClass_AWSFullObject(t *testing.T) {
	awsMCMSuite().AssertRenderedMachineClass(t, awsRenderContext(), `{
		"apiVersion": "machine.sapcloud.io/v1alpha1",
		"kind": "AWSMachineClass",
		"metadata": {
			"labels": { "heritage": "deckhouse", "module": "node-manager" },
			"name": "worker-5d62b9b2",
			"namespace": "d8-cloud-instance-manager"
		},
		"spec": {
			"ami": "ami-default",
			"blockDevices": [ { "ebs": { "volumeSize": 20, "volumeType": "gp2" } } ],
			"iam": { "name": "node-profile" },
			"keyName": "kube-key",
			"machineType": "m5.large",
			"networkInterfaces": [ {
				"associatePublicIPAddress": true,
				"deleteOnTermination": true,
				"securityGroupIDs": [ "sg-base", "sg-extra" ],
				"subnetID": "subnet-aaa"
			} ],
			"region": "eu-central-1",
			"secretRef": { "name": "worker-5d62b9b2", "namespace": "d8-cloud-instance-manager" },
			"sourceDestCheck": false,
			"tags": {
				"env": "prod",
				"kubernetes.io/cluster/aaaa-bbbb": "1",
				"kubernetes.io/role/aaaa-bbbb": "1"
			},
			"useMachineNameAsNodeName": true
		}
	}`)
}
func TestRenderChecksum_AWSParity(t *testing.T) {
	templateContent := awsMCMSuite().ChecksumTemplate(t)

	blobElement := mcm.BuildChecksumElement(map[string]any{
		"ami":          "ami-0abc123",
		"instanceType": "m5.large",
		"spot":         true,
		"diskSizeGb":   float64(50),
		"diskType":     "gp3",
	}, "rollout-42")

	got, err := machineclass.RenderChecksum(templateContent, blobElement, awsChecksumValues(false))
	require.NoError(t, err)

	want := mcm.ExpectedChecksum(t, map[string]any{
		"ami":             "ami-0abc123",
		"instanceType":    "m5.large",
		"spot":            true,
		"diskSizeGb":      float64(50),
		"diskType":        "gp3",
		"manualRolloutID": "rollout-42",
	})

	assert.Len(t, got, 64, "sha256sum output is 64 hex chars, no trailing whitespace")
	assert.Equal(t, want, got)
}

// TestRenderChecksum_AWSDefaultDiskSizeExcluded pins the truthiness gate the MCM checksum has always
// had: an explicit default diskSizeGb=20 hashes exactly like a missing one.
func TestRenderChecksum_AWSDefaultDiskSizeExcluded(t *testing.T) {
	templateContent := awsMCMSuite().ChecksumTemplate(t)

	withDefault, err := machineclass.RenderChecksum(templateContent, mcm.BuildChecksumElement(map[string]any{
		"instanceType": "m5.large",
		"diskSizeGb":   float64(20),
	}, ""), awsChecksumValues(false))
	require.NoError(t, err)

	withoutDisk, err := machineclass.RenderChecksum(templateContent, mcm.BuildChecksumElement(map[string]any{
		"instanceType": "m5.large",
	}, ""), awsChecksumValues(false))
	require.NoError(t, err)

	assert.Equal(t, withoutDisk, withDefault, "default diskSizeGb=20 is excluded, so checksum must not change")
}
func TestRenderChecksum_AWSIMDSv2Included(t *testing.T) {
	templateContent := awsMCMSuite().ChecksumTemplate(t)

	instanceClass := map[string]any{"instanceType": "m5.large"}

	before, err := machineclass.RenderChecksum(templateContent,
		mcm.BuildChecksumElement(instanceClass, ""), awsChecksumValues(false))
	require.NoError(t, err)
	after, err := machineclass.RenderChecksum(templateContent,
		mcm.BuildChecksumElement(instanceClass, ""), awsChecksumValues(true))
	require.NoError(t, err)

	assert.NotEqual(t, before, after, "enabling IMDSv2 must roll ephemeral nodes")
	assert.Equal(t, mcm.ExpectedChecksum(t, map[string]any{
		"instanceType": "m5.large",
		"imdsv2":       true,
	}), after)
}

// TestRenderChecksum_AWSHelmEraGoldens pins the exact checksums the helm implementation produced.
// They are literals on purpose: a change in how the blob is marshalled would move both sides of a
// recomputed assertion together and stay green, while these constants cannot move with the code.
//
// Important! The checksum names the MCM MachineClass, which is immutable: a changed checksum
// renames it, which rolls the MachineDeployment and recreates every VM in it.
func TestRenderChecksum_AWSHelmEraGoldens(t *testing.T) {
	instanceClass := map[string]any{
		"ami":          "myami",
		"diskSizeGb":   float64(50),
		"diskType":     "gp2",
		"iops":         float64(42),
		"instanceType": "t2.medium",
	}

	cases := []struct {
		name            string
		manualRolloutID string
		want            string
	}{
		{name: "aws", want: "21b7f37222f1cbad6c644c0aa4eef85aa309b874ec725dc0cdc087ca06fc6c19"},
		{
			name:            "aws with manual rollout ID",
			manualRolloutID: "test",
			want:            "7b787b33650a0f9166b6eacfdaff5d7c1e0cc508d2831d392ca938e47b7460f6",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := machineclass.RenderChecksum(awsMCMSuite().ChecksumTemplate(t),
				mcm.BuildChecksumElement(instanceClass, tc.manualRolloutID), awsChecksumValues(false))
			require.NoError(t, err)
			assert.Equal(t, tc.want, got,
				"checksum drifted from the helm implementation — this renames the machine template and rolls every node")
		})
	}
}
func TestRenderChecksum_ManualRolloutIDChangesChecksum(t *testing.T) {
	templateContent := awsMCMSuite().ChecksumTemplate(t)

	instanceClass := map[string]any{"instanceType": "m5.large"}

	base, err := machineclass.RenderChecksum(templateContent,
		mcm.BuildChecksumElement(instanceClass, ""), awsChecksumValues(false))
	require.NoError(t, err)
	bumped, err := machineclass.RenderChecksum(templateContent,
		mcm.BuildChecksumElement(instanceClass, "roll-2"), awsChecksumValues(false))
	require.NoError(t, err)

	assert.NotEqual(t, base, bumped, "a non-empty manualRolloutID must change the checksum")
}
func TestChecksumDependsOnlyOnInstanceClassAndRollout(t *testing.T) {
	templateContent := awsMCMSuite().ChecksumTemplate(t)

	instanceClass := map[string]any{
		"ami":          "ami-0abc123",
		"instanceType": "m5.large",
		"diskSizeGb":   float64(50),
	}

	minimal := mcm.BuildChecksumElement(instanceClass, "rollout-9")
	full := map[string]any{
		"instanceClass":     instanceClass,
		"manualRolloutID":   "rollout-9",
		"name":              "worker",
		"nodeType":          "CloudEphemeral",
		"cri":               map[string]any{"type": "Containerd"},
		"zones":             []any{"a", "b"},
		"kubernetesVersion": "1.29",
	}

	gotMinimal, err := machineclass.RenderChecksum(templateContent, minimal, awsChecksumValues(false))
	require.NoError(t, err)
	gotFull, err := machineclass.RenderChecksum(templateContent, full, awsChecksumValues(false))
	require.NoError(t, err)

	assert.Equal(t, gotFull, gotMinimal,
		"only instanceClass + manualRolloutID may affect the checksum")
}
