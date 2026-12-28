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
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"text/template"

	"github.com/Masterminds/sprig/v3"
	"github.com/flant/addon-operator/pkg/values/validation"
	. "github.com/onsi/gomega"
	"sigs.k8s.io/yaml"

	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/normalize"

	addonutils "github.com/deckhouse/deckhouse/deckhouse-controller/pkg/addonutils"
	. "github.com/deckhouse/deckhouse/testing/helm"
)

func useCurrentGlobalHelmSchemas(f *Config) {
	configBytes, valuesBytes, err := addonutils.ReadOpenAPIFiles(filepath.Join("..", "..", "..", "global-hooks", "openapi"))
	Expect(err).NotTo(HaveOccurred())
	storage, err := validation.NewSchemaStorage(configBytes, valuesBytes)
	Expect(err).NotTo(HaveOccurred())
	f.ValuesValidator.GlobalSchemaStorage = storage
}

func TestProviderYAMLValidates(t *testing.T) {
	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("resolve test filename")
	}

	providerYAMLPath := filepath.Join(filepath.Dir(filename), "..", "candi", "provider.yaml")
	raw, err := os.ReadFile(providerYAMLPath)
	if err != nil {
		t.Fatalf("read %s: %v", providerYAMLPath, err)
	}

	provider, err := normalize.ParseAndNormalize(raw)
	if err != nil {
		t.Fatalf("ParseAndNormalize(%s): %v", providerYAMLPath, err)
	}

	if provider.Name != "gcp" {
		t.Fatalf("provider.Name = %q, want gcp", provider.Name)
	}
	cluster := provider.Spec.Cluster
	if cluster == nil || cluster.Terraform == nil || cluster.Terraform.Tool != "terraform" {
		t.Fatalf("expected terraform tool, got %+v", cluster)
	}
	if cluster.Terraform.Namespace != "hashicorp" || cluster.Terraform.Type != "google" || cluster.Terraform.Versions[0].Version != "4.85.0" {
		t.Fatalf("unexpected terraform provider: %+v", cluster.Terraform)
	}
	if cluster.NodeNetwork.Field != "subnetworkCIDR" || len(cluster.AdditionalNetworks) != 0 {
		t.Fatalf("unexpected network fields: %+v", cluster)
	}
	if cluster.SSHPublicKey == nil || cluster.SSHPublicKey.Field != "sshKey" {
		t.Fatalf("unexpected SSH public key field: %+v", cluster.SSHPublicKey)
	}
	if provider.Spec.Machines.Engines.MCM == nil || provider.Spec.Machines.Engines.MCM.MachineClass.Kind != "GCPMachineClass" {
		t.Fatalf("expected GCP MCM engine, got %+v", provider.Spec.Machines.Engines)
	}
}

func TestMCMProviderTemplateParity(t *testing.T) {
	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("resolve test filename")
	}

	mcmDir := filepath.Join(filepath.Dir(filename), "..", "cloud-instance-manager")
	gcpParams := map[string]any{
		"serviceAccountJSON": `{"client_email":"test@example.com"}`,
		"region":             "europe-west4",
		"sshKey":             "ssh-rsa AAAA",
		"networkName":        "cluster-network",
		"subnetworkName":     "cluster-subnetwork",
		"disableExternalIP":  true,
		"image":              "projects/ubuntu-os-cloud/global/images/ubuntu-2404-noble-amd64-v20260128",
		"diskSizeGb":         float64(50),
		"diskType":           "pd-standard",
		"networkTags":        []any{"cluster-tag"},
		"labels":             map[string]any{"environment": "test"},
	}
	nodeGroup := map[string]any{
		"name":            "worker",
		"manualRolloutID": "rollout-1",
		"instanceClass": map[string]any{
			"machineType":                "n2-standard-4",
			"image":                      "projects/ubuntu-os-cloud/global/images/ubuntu-2404-noble-amd64-v20260128",
			"diskSizeGb":                 float64(100),
			"diskType":                   "pd-ssd",
			"preemptible":                true,
			"enableNestedVirtualization": true,
			"additionalNetworkTags":      []any{"worker-tag"},
			"additionalLabels":           map[string]any{"role": "worker"},
			"additionalDisks": []any{map[string]any{
				"size": float64(20), "type": "pd-balanced", "autoDelete": false,
			}},
		},
	}
	legacyCtx := map[string]any{
		"zoneName":  "europe-west4-a",
		"nodeGroup": nodeGroup,
		"Values": map[string]any{
			"global": map[string]any{"discovery": map[string]any{"clusterUUID": "11111111-2222-3333-4444-555555555555"}},
			"nodeManager": map[string]any{"internal": map[string]any{"cloudProvider": map[string]any{
				"gcp": gcpParams,
			}}},
		},
	}
	providerCtx := map[string]any{
		"zoneName":  "europe-west4-a",
		"nodeGroup": nodeGroup,
		"provider":  gcpParams,
		"Values": map[string]any{
			"global": map[string]any{"discovery": map[string]any{"clusterUUID": "11111111-2222-3333-4444-555555555555"}},
		},
	}

	for _, name := range []string{"machine-class.yaml", "machine-class.checksum", "config-for-machine-controller-manager.yaml"} {
		t.Run(name, func(t *testing.T) {
			legacyRaw, err := os.ReadFile(filepath.Join(mcmDir, name))
			if err != nil {
				t.Fatalf("read legacy template: %v", err)
			}
			providerRaw, err := os.ReadFile(filepath.Join(mcmDir, "provider", name))
			if err != nil {
				t.Fatalf("read provider template: %v", err)
			}
			legacyOut := renderMCMTemplate(t, name+"-legacy", string(legacyRaw), legacyCtx)
			providerOut := renderMCMTemplate(t, name+"-provider", string(providerRaw), providerCtx)
			if legacyOut != providerOut {
				t.Fatalf("MCM template mismatch:\n--- legacy ---\n%s\n--- provider ---\n%s", legacyOut, providerOut)
			}
		})
	}
}

func renderMCMTemplate(t *testing.T, name, src string, ctx map[string]any) string {
	t.Helper()

	funcMap := sprig.TxtFuncMap()
	funcMap["toYaml"] = func(v any) string {
		b, err := yaml.Marshal(v)
		if err != nil {
			t.Fatalf("toYaml: %v", err)
		}
		return strings.TrimSuffix(string(b), "\n")
	}
	funcMap["include"] = func(tmplName string, _ any) string {
		if tmplName == "helm_lib_module_labels" {
			return "labels:\n  heritage: deckhouse"
		}
		t.Fatalf("unexpected include %q", tmplName)
		return ""
	}
	tmpl, err := template.New(name).Funcs(funcMap).Parse(src)
	if err != nil {
		t.Fatalf("parse %s: %v", name, err)
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, ctx); err != nil {
		t.Fatalf("execute %s: %v", name, err)
	}
	return buf.String()
}
