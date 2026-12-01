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

// Package mcm checks the legacy Machine Controller Manager files a provider module still ships in
// cloud-instance-manager/: machine-class.yaml and machine-class.checksum.
//
// A provider that never shipped them, or has dropped them, does not use this package.
package mcm

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sigsyaml "sigs.k8s.io/yaml"

	"github.com/deckhouse/deckhouse/go_lib/machinetemplate/machineclass"

	"github.com/deckhouse/deckhouse/go_lib/machinetemplate/providertest/fixture"
)

// Suite is one provider module's MCM tests.
type Suite struct {
	Module fixture.Module

	// TemplatePath is relative to the module directory. Defaults to
	// cloud-instance-manager/machine-class.yaml.
	TemplatePath string
	// ChecksumPath is relative to the module directory. Defaults to
	// cloud-instance-manager/machine-class.checksum.
	ChecksumPath string
	// ChecksumValues is the cloud-provider tree the checksum template reads as
	// `.Values.nodeManager.internal.cloudProvider`, keyed by provider. Only the templates that read
	// that tree need it: aws (imdsv2) is today's example.
	ChecksumValues map[string]any
}

func (s Suite) templateFile() string {
	if s.TemplatePath != "" {
		return s.TemplatePath
	}
	return "cloud-instance-manager/machine-class.yaml"
}

func (s Suite) checksumFile() string {
	if s.ChecksumPath != "" {
		return s.ChecksumPath
	}
	return "cloud-instance-manager/machine-class.checksum"
}

// Template reads the provider's machine-class.yaml.
func (s Suite) Template(t *testing.T) []byte {
	t.Helper()

	return s.Module.Read(t, s.templateFile())
}

// ChecksumTemplate reads the provider's machine-class.checksum.
func (s Suite) ChecksumTemplate(t *testing.T) []byte {
	t.Helper()

	return s.Module.Read(t, s.checksumFile())
}

// Run checks what every MCM provider's checksum template has to satisfy, on the files this provider
// ships. It fails when the module ships none, so a wrong Module is reported at once.
//
// The checksum is what names the MCM MachineClass, and that object is immutable: a checksum that
// moves renames it and rolls every node in the group. So each template must render, must be
// deterministic, must depend on nothing outside instanceClass, manualRolloutID and the provider
// settings it explicitly reads, and must react to a manual rollout.
func Run(t *testing.T, s Suite) {
	t.Helper()

	t.Run(s.Module.Provider, func(t *testing.T) {
		require.True(t, s.Module.Exists(s.checksumFile()),
			"%s ships no %s in %q: nothing to test", s.Module.Provider, s.checksumFile(), s.Module.Dir)

		t.Run("checksum is a pure function of its inputs", s.checkChecksumIsPure)
	})
}

func (s Suite) checkChecksumIsPure(t *testing.T) {
	t.Helper()

	templateContent := s.ChecksumTemplate(t)

	first, err := machineclass.RenderChecksum(templateContent, BuildChecksumElement(everyProviderField(), "rollout-1"), s.ChecksumValues)
	require.NoError(t, err, "template must render from a blob-shaped instanceClass")
	assert.Len(t, first, 64, "sha256sum output, no trailing whitespace")

	second, err := machineclass.RenderChecksum(templateContent, BuildChecksumElement(everyProviderField(), "rollout-1"), s.ChecksumValues)
	require.NoError(t, err)
	assert.Equal(t, first, second, "checksum must be a pure function of its inputs")

	noisy := BuildChecksumElement(everyProviderField(), "rollout-1")
	noisy["name"] = fixture.NodeGroup
	noisy["nodeType"] = "CloudEphemeral"
	noisy["kubernetesVersion"] = "1.34"
	noisy["cri"] = map[string]any{"type": "Containerd"}
	noisy["zones"] = []any{"a", "b"}
	noisy["updateEpoch"] = "1746532947"
	withNoise, err := machineclass.RenderChecksum(templateContent, noisy, s.ChecksumValues)
	require.NoError(t, err)
	assert.Equal(t, first, withNoise, "unrelated NodeGroup fields must not affect the checksum")

	changed := everyProviderField()
	changed["manualRolloutID"] = "ignored-here"
	rolled, err := machineclass.RenderChecksum(templateContent, BuildChecksumElement(changed, "rollout-2"), s.ChecksumValues)
	require.NoError(t, err)
	assert.NotEqual(t, first, rolled, "manualRolloutID must still force a rollout")
}

// RenderTemplate renders the provider's machine-class.yaml with the given helm-shaped context.
func (s Suite) RenderTemplate(t *testing.T, ctx map[string]any) map[string]any {
	t.Helper()

	out, err := machineclass.RenderMachineClass(s.Template(t), ctx)
	require.NoError(t, err)

	mc := map[string]any{}
	require.NoError(t, sigsyaml.Unmarshal(out, &mc), "rendered MachineClass must be valid YAML")
	return mc
}

// AssertRenderedMachineClass pins the entire rendered MachineClass against an expected JSON object,
// so any field drift is caught, not only the fields a test spot-checks.
func (s Suite) AssertRenderedMachineClass(t *testing.T, ctx map[string]any, expectedJSON string) {
	t.Helper()

	mc := s.RenderTemplate(t, ctx)

	gotJSON, err := json.Marshal(mc)
	require.NoError(t, err)

	var got, want any
	require.NoError(t, json.Unmarshal(gotJSON, &got))
	require.NoError(t, json.Unmarshal([]byte(expectedJSON), &want))

	assert.Equal(t, want, got)
}

// BuildChecksumElement is the nodeGroup element the production checksum call builds.
func BuildChecksumElement(instanceClass map[string]any, manualRolloutID string) map[string]any {
	return map[string]any{
		"instanceClass":   instanceClass,
		"manualRolloutID": manualRolloutID,
	}
}

// ExpectedChecksum computes the reference value a checksum template must produce for a set of
// options: the template serializes them as YAML and hashes the result.
func ExpectedChecksum(t *testing.T, options map[string]any) string {
	t.Helper()

	raw, err := sigsyaml.Marshal(options)
	require.NoError(t, err)
	input := strings.TrimSuffix(string(raw), "\n") + "\n"
	sum := sha256.Sum256([]byte(input))
	return hex.EncodeToString(sum[:])
}

// everyProviderField is the union of the instanceClass fields the MCM checksum templates read.
// Numbers are float64 because that is what the blob carries — several templates compare them
// against float literals, and Go templates refuse to compare int64 with float64.
func everyProviderField() map[string]any {
	return map[string]any{
		"ami": "ami-1", "instanceType": "t3.large", "spot": true, "iops": float64(3000),
		"diskSizeGb": float64(42), "diskSizeGB": float64(42), "diskType": "gp3",
		"machineType": "n1-standard-4", "image": "img", "imageName": "ubuntu", "imageID": "img-1",
		"flavorName": "m1.large", "preemptible": true, "platformID": "standard-v3",
		"cores": float64(4), "coreFraction": float64(50), "memory": float64(8), "gpus": float64(1),
		"numCPUs": float64(3), "rootDiskSize": float64(50), "rootDiskSizeGb": float64(50),
		"rootDiskType": "ssd", "template": "tmpl", "datastore": "lun-1",
		"mainNetwork": "net", "mainSubnet": "subnet", "externalNetwork": "ext",
		"additionalNetworks": []any{"a", "b"}, "additionalSubnets": []any{"c"},
		"subnets": []any{"d"}, "securityGroups": []any{"sg"},
		"additionalSecurityGroups": []any{"sg2"},
		"additionalTags":           map[string]any{"k": "v"},
		"additionalLabels":         map[string]any{"k": "v"},
		"assignPublicIPAddress":    true, "networkType": "standard",
		"serverGroupID": "sg-1", "vipAddress": "10.0.0.1", "vnicProfileID": "vnic-1",
		"sizingPolicy": "policy", "storageProfile": "profile", "placementPolicy": "pp",
		"runtimeOptions": map[string]any{"nestedHardwareVirtualization": true},
		"rootDisk": map[string]any{
			"image":        map[string]any{"kind": "ClusterVirtualImage", "name": "ubuntu"},
			"size":         "50Gi",
			"storageClass": "sc",
		},
		"virtualMachine": map[string]any{
			"virtualMachineClassName": "class",
			"bootloader":              "EFI",
			"cpu":                     map[string]any{"coreFraction": "50%", "cores": float64(4)},
			"memory":                  map[string]any{"size": "8Gi"},
		},
	}
}
