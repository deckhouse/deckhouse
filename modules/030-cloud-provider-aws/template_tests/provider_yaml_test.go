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
	"sigs.k8s.io/yaml"

	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/normalize"
)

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

	if provider.Name != "aws" {
		t.Fatalf("provider.Name = %q, want %q", provider.Name, "aws")
	}

	if provider.Spec.Cluster == nil || provider.Spec.Cluster.Terraform == nil || provider.Spec.Cluster.Terraform.Tool != "terraform" {
		t.Fatalf("expected terraform tool, got %+v", provider.Spec.Cluster)
	}

	if provider.Spec.Machines.Engines.MCM == nil {
		t.Fatal("expected MCM engine to be configured")
	}
}

func TestMCMProviderTemplateParity(t *testing.T) {
	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("resolve test filename")
	}

	mcmDir := filepath.Join(filepath.Dir(filename), "..", "cloud-instance-manager")
	awsParams := map[string]any{
		"providerAccessKeyId":     "AKIAIOSFODNN7EXAMPLE",
		"providerSecretAccessKey": "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
		"region":                  "us-east-1",
		"imdsv2":                  true,
		"keyName":                 "my-key",
		"tags": map[string]any{
			"env": "test",
		},
		"instances": map[string]any{
			"ami":                      "ami-12345678",
			"iamProfileName":           "worker-profile",
			"associatePublicIPAddress": false,
			"additionalSecurityGroups": []any{"sg-111"},
		},
		"internal": map[string]any{
			"zoneToSubnetIdMap": map[string]any{
				"us-east-1a": "subnet-111",
			},
		},
	}

	nodeGroup := map[string]any{
		"name":            "worker",
		"manualRolloutID": "rollout-1",
		"instanceClass": map[string]any{
			"instanceType":             "m5.large",
			"diskSizeGb":               float64(50),
			"diskType":                 "gp3",
			"spot":                     true,
			"additionalSecurityGroups": []any{"sg-222"},
			"additionalTags": map[string]any{
				"role": "worker",
			},
		},
	}

	legacyCtx := map[string]any{
		"zoneName":  "us-east-1a",
		"nodeGroup": nodeGroup,
		"Values": map[string]any{
			"global": map[string]any{
				"discovery": map[string]any{"clusterUUID": "11111111-2222-3333-4444-555555555555"},
			},
			"nodeManager": map[string]any{
				"internal": map[string]any{
					"cloudProvider": map[string]any{
						"aws": awsParams,
					},
				},
			},
		},
	}

	providerCtx := map[string]any{
		"zoneName":  "us-east-1a",
		"nodeGroup": nodeGroup,
		"provider":  awsParams,
		"Values": map[string]any{
			"global": map[string]any{
				"discovery": map[string]any{"clusterUUID": "11111111-2222-3333-4444-555555555555"},
			},
		},
	}

	for _, name := range []string{
		"machine-class.yaml",
		"machine-class.checksum",
		"config-for-machine-controller-manager.yaml",
	} {
		legacyRaw, err := os.ReadFile(filepath.Join(mcmDir, name))
		if err != nil {
			t.Fatalf("read legacy %s: %v", name, err)
		}

		providerRaw, err := os.ReadFile(filepath.Join(mcmDir, "provider", name))
		if err != nil {
			t.Fatalf("read provider %s: %v", name, err)
		}

		legacyOut := renderMCMTemplate(t, name+"-legacy", string(legacyRaw), legacyCtx)
		providerOut := renderMCMTemplate(t, name+"-provider", string(providerRaw), providerCtx)

		if legacyOut != providerOut {
			t.Fatalf("MCM template %s mismatch:\n--- legacy ---\n%s\n--- provider ---\n%s", name, legacyOut, providerOut)
		}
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
