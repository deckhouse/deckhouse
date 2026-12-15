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

package template

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/yaml"

	"github.com/deckhouse/deckhouse/dhctl/pkg/tests"
)

func TestControlplaneRendering(t *testing.T) {
	tests := map[string]func(t *testing.T){
		"Version Selection":             testVersionSelection,
		"Feature Gates":                 testFeatureGates,
		"API Server Configuration":      testAPIServerConfiguration,
		"Cluster Types":                 testClusterTypes,
		"Run Types":                     testRunTypes,
		"Service Account Configuration": testServiceAccountConfiguration,
		"ETCD Configuration":            testETCDConfiguration,
		"Optional Arguments":            testOptionalArguments,
		"Patches Rendering":             testPatchesRendering,
		"Edge Cases":                    testEdgeCases,
		"Missing Coverage":              testMissingCoverage,
		"Full Manifests Rendering":      testManifestsRendering,
		"Encryption API Server args":    testSignatureArgsAPIServerRender,
		"Resources Requests":            testResourcesRequests,
		"Graceful Shutdown":             testGracefulShutdown,
		"Components Via API Proxy":      testComponentsViaAPIProxy,
	}

	for name, doTest := range tests {
		t.Run(name, doTest)
	}
}

func testVersionSelection(t *testing.T) {
	tests := []struct {
		name         string
		k8sVersion   string
		expectedAPI  string
		expectedKind string
	}{
		{
			name:         "Kubernetes 1.33 should generate pod manifests",
			k8sVersion:   "1.33",
			expectedAPI:  "apiVersion: v1",
			expectedKind: "kind: Pod",
		},
		{
			name:         "Kubernetes 1.34 should generate pod manifests",
			k8sVersion:   "1.34",
			expectedAPI:  "apiVersion: v1",
			expectedKind: "kind: Pod",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := getBaseTemplateData(tt.k8sVersion)
			manifests, err := renderFullManifests(data)
			if err != nil {
				t.Fatalf("Failed to render pod manifests: %v", err)
			}

			for name, manifest := range manifests {
				if !strings.Contains(manifest, tt.expectedAPI) {
					t.Errorf("Expected API version %s not found in manifest %s", tt.expectedAPI, name)
				}

				if !strings.Contains(manifest, tt.expectedKind) {
					t.Errorf("Expected kind %s not found in manifest %s", tt.expectedKind, name)
				}
			}
		})
	}
}

func getDataForFullManifestRendering(version string) map[string]any {
	data := getBaseTemplateData(version)
	data["apiserver"] = map[string]interface{}{
		"webhookURL":        "https://webhook.example.com",
		"oidcIssuerURL":     "https://oidc.example.com",
		"oidcIssuerAddress": "192.168.1.100",
	}
	data["images"] = map[string]interface{}{
		"controlPlaneManager": map[string]interface{}{
			"etcd":                     "sha256:62c84f",
			"kubeApiserver131":         "sha256:5db2b9",
			"kubeApiserver132":         "sha256:b4b2b5",
			"kubeControllerManager131": "sha256:acb28d",
			"kubeControllerManager132": "sha256:177438",
			"kubeScheduler131":         "sha256:2e366b",
			"kubeScheduler132":         "sha256:268cf6",
		},
	}
	data["registry"] = map[string]interface{}{
		"address": "registry.example.com",
		"path":    "/deckhouse",
	}
	data["settings"] = map[string]interface{}{
		"resourcesRequests": map[string]interface{}{
			"milliCPU":    int64(1000),
			"memoryBytes": int64(1073741824),
		},
	}

	return data
}

func testManifestsRendering(t *testing.T) {
	t.Run("All Control Plane Pod Manifests Render Successfully", func(t *testing.T) {
		versions := []string{"1.33", "1.34"}

		for _, version := range versions {
			t.Run("Version "+version, func(t *testing.T) {
				data := getDataForFullManifestRendering(version)
				manifests, err := renderFullManifests(data)
				if err != nil {
					t.Fatalf("Failed to render control plane pod manifests: %v", err)
				}

				expectedManifests := []string{
					"etcd.yaml",
					"kube-apiserver.yaml",
					"kube-controller-manager.yaml",
					"kube-scheduler.yaml",
				}

				for _, manifestName := range expectedManifests {
					if _, exists := manifests[manifestName]; !exists {
						t.Errorf("Expected pod manifest %s not found in rendered manifests", manifestName)
					}
				}
			})
		}
	})
}

func testFeatureGates(t *testing.T) {
	tests := []struct {
		name             string
		k8sVersion       string
		expectedFeatures []string
	}{
		{
			name:       "Kubernetes 1.33 should not include legacy feature gates",
			k8sVersion: "1.33",
			expectedFeatures: []string{
				"TopologyAwareHints=true",
				"RotateKubeletServerCertificate=true",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := getBaseTemplateData(tt.k8sVersion)
			result, err := renderFullManifests(data, "kube-apiserver", "kube-scheduler", "kube-controller-manager")
			if err != nil {
				t.Fatalf("Failed to render control plane pod manifests: %v", err)
			}

			featureGatesRegex := regexp.MustCompile(`--feature-gates=([^\n]+)\n`)

			for name, manifest := range result {
				matches := featureGatesRegex.FindStringSubmatch(manifest)
				if len(matches) < 2 {
					t.Fatalf("Could not find feature-gates in manifest %s", name)
				}

				featureGates := matches[1]
				for _, expected := range tt.expectedFeatures {
					if !strings.Contains(featureGates, expected) {
						t.Errorf("Expected feature gate %s not found in: %s of manifest %s", expected, featureGates, name)
					}
				}

				for _, gate := range []string{"CRDSensitiveData=true", "CBORServingAndStorage=true"} {
					if name == "kube-apiserver.yaml" {
						if !strings.Contains(featureGates, gate) {
							t.Errorf("Expected %s in kube-apiserver, got: %s", gate, featureGates)
						}
					} else if strings.Contains(featureGates, gate) {
						t.Errorf("%s must be kube-apiserver-only, found in %s: %s", gate, name, featureGates)
					}
				}

				if tt.k8sVersion >= "1.30" {
					unexpectedFeatures := []string{
						"ValidatingAdmissionPolicy=true",
						"AdmissionWebhookMatchConditions=true",
						"StructuredAuthenticationConfiguration=true",
					}
					for _, unexpected := range unexpectedFeatures {
						if strings.Contains(featureGates, unexpected) {
							t.Errorf("Unexpected feature gate %s found in: %s of manifest %s", unexpected, featureGates, name)
						}
					}
				}
			}
		})
	}
}

func testAPIServerConfiguration(t *testing.T) {
	tests := []struct {
		name       string
		k8sVersion string
	}{
		{
			name:       "authentication configuration",
			k8sVersion: "1.33",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Run("Webhook Configuration", func(t *testing.T) {
				data := getBaseTemplateData(tt.k8sVersion)
				data["apiserver"] = map[string]any{
					"webhookURL": "https://webhook.example.com",
				}

				result, err := renderFullManifests(data, "kube-apiserver")
				if err != nil {
					t.Fatalf("Failed to render control-plane configs: %v", err)
				}
				for name, manifest := range result {
					// When webhookURL is configured, we always use structured authorization config (authorization-config).
					if !strings.Contains(manifest, "--authorization-config") {
						t.Errorf("Expected authorization-config not found in %s", name)
					}
					if strings.Contains(manifest, "--authorization-mode") {
						t.Errorf("Unexpected authorization-mode found in %s", name)
					}
					for _, expected := range []string{
						"seccompProfile:",
						"failureThreshold: 8",
						"initialDelaySeconds: 10",
						"timeoutSeconds: 15",
						"failureThreshold: 24",
					} {
						if !strings.Contains(manifest, expected) {
							t.Errorf("Expected static pod default %s not found in %s", expected, name)
						}
					}
				}
			})

			t.Run("Authentication Webhook", func(t *testing.T) {
				data := getBaseTemplateData(tt.k8sVersion)
				data["apiserver"] = map[string]any{
					"authnWebhookURL":      "https://authn.example.com",
					"authnWebhookCacheTTL": "10m",
				}

				result, err := renderFullManifests(data, "kube-apiserver")
				if err != nil {
					t.Fatalf("Failed to render control-plane config: %v", err)
				}
				for name, manifest := range result {
					if !strings.Contains(manifest, "--authentication-token-webhook-config-file") {
						t.Errorf("Expected authentication webhook config file not found in %s", name)
					}
					if !strings.Contains(manifest, "--authentication-token-webhook-cache-ttl") {
						t.Errorf("Expected authentication webhook cache TTL not found in %s", name)
					}
					if !strings.Contains(manifest, "=10m") {
						t.Errorf("Expected cache TTL value not found in %s", name)
					}
				}
			})

			t.Run("Audit Configuration - File Output", func(t *testing.T) {
				data := getBaseTemplateData(tt.k8sVersion)
				data["apiserver"] = map[string]any{
					"auditPolicy": "some-policy",
					"auditLog": map[string]any{
						"output": "File",
						"path":   "/var/log/audit",
					},
				}

				result, err := renderFullManifests(data, "kube-apiserver")
				if err != nil {
					t.Fatalf("Failed to render control-plane config: %v", err)
				}
				for name, manifest := range result {
					if !strings.Contains(manifest, "--audit-policy-file") {
						t.Errorf("Expected audit policy file not found in %s", name)
					}
					if !strings.Contains(manifest, "--audit-log-path") {
						t.Errorf("Expected audit log path not found in %s", name)
					}
					if !strings.Contains(manifest, "=/var/log/kube-audit/audit.log") {
						t.Errorf("Expected audit log file path not found in %s", name)
					}
					if !strings.Contains(manifest, "audit-log-truncate-enabled") {
						t.Errorf("Expected audit log truncate not found in %s", name)
					}
				}
			})

			t.Run("Audit Configuration - Stdout Output", func(t *testing.T) {
				data := getBaseTemplateData(tt.k8sVersion)
				data["apiserver"] = map[string]any{
					"auditPolicy": "some-policy",
					"auditLog": map[string]any{
						"output": "Stdout",
					},
				}

				result, err := renderFullManifests(data, "kube-apiserver")
				if err != nil {
					t.Fatalf("Failed to render control-plane config: %v", err)
				}
				for name, manifest := range result {
					foundStdout := strings.Contains(manifest, "--audit-log-path=-")
					if !foundStdout {
						t.Errorf("Expected stdout audit log path not found in %s", name)
					}
				}
			})

			t.Run("Audit Webhook", func(t *testing.T) {
				data := getBaseTemplateData(tt.k8sVersion)
				data["apiserver"] = map[string]any{
					"auditWebhookURL": "https://audit.example.com",
				}

				result, err := renderFullManifests(data, "kube-apiserver")
				if err != nil {
					t.Fatalf("Failed to render control-plane config: %v", err)
				}
				for name, manifest := range result {
					if !strings.Contains(manifest, "audit-webhook-config-file") {
						t.Errorf("Expected audit webhook config file not found in %s", name)
					}
				}
			})

			t.Run("OIDC Configuration", func(t *testing.T) {
				data := getBaseTemplateData(tt.k8sVersion)
				data["apiserver"] = map[string]any{
					"oidcIssuerURL": "https://oidc.example.com",
				}

				result, err := renderFullManifests(data, "kube-apiserver")
				if err != nil {
					t.Fatalf("Failed to render control-plane config: %v", err)
				}
				for name, manifest := range result {
					if !strings.Contains(manifest, "authentication-config") {
						t.Errorf("Expected authentication config not found in %s", name)
					}
				}
			})

			t.Run("Bind Address Configuration", func(t *testing.T) {
				bindTests := []struct {
					name         string
					apiserver    map[string]any
					nodeIP       string
					expectedAddr string
				}{
					{
						name: "Bind to wildcard",
						apiserver: map[string]any{
							"bindToWildcard": true,
						},
						expectedAddr: "0.0.0.0",
					},
					{
						name:         "Bind to nodeIP",
						apiserver:    map[string]any{},
						nodeIP:       "192.168.1.100",
						expectedAddr: "192.168.1.100",
					},
					{
						name:         "Default bind address",
						apiserver:    map[string]any{},
						expectedAddr: "127.0.0.1",
					},
				}

				for _, bindTest := range bindTests {
					t.Run(bindTest.name, func(t *testing.T) {
						data := getBaseTemplateData(tt.k8sVersion)
						data["apiserver"] = bindTest.apiserver
						if bindTest.nodeIP != "" {
							data["nodeIP"] = bindTest.nodeIP
						}

						result, err := renderFullManifests(data, "kube-apiserver")
						if err != nil {
							t.Fatalf("Failed to render control-plane config: %v", err)
						}
						for name, manifest := range result {
							bindAddrRegex := regexp.MustCompile(`- --bind-address=([^\n]+)\n`)
							matches := bindAddrRegex.FindStringSubmatch(manifest)
							if len(matches) < 2 {
								t.Fatalf("Could not find bind-address in result %s", name)
							}

							if matches[1] != bindTest.expectedAddr {
								t.Errorf("Expected bind address %s, got %s in %s", bindTest.expectedAddr, matches[1], name)
							}
						}
					})
				}
			})

			t.Run("ETCD Servers Configuration", func(t *testing.T) {
				data := getBaseTemplateData(tt.k8sVersion)
				data["apiserver"] = map[string]any{
					"etcdServers": []string{
						"https://etcd1.example.com:2379",
						"https://etcd2.example.com:2379",
					},
				}

				result, err := renderFullManifests(data, "kube-apiserver")
				if err != nil {
					t.Fatalf("Failed to render control-plane config: %v", err)
				}
				for name, manifest := range result {
					if !strings.Contains(manifest, "etcd-servers") {
						t.Errorf("Expected etcd-servers not found in %s", name)
					}
					if !strings.Contains(manifest, "https://127.0.0.1:2379") {
						t.Errorf("Expected default etcd server not found in %s", name)
					}
					if !strings.Contains(manifest, "https://etcd1.example.com:2379") {
						t.Errorf("Expected additional etcd server 1 not found in %s", name)
					}
					if !strings.Contains(manifest, "https://etcd2.example.com:2379") {
						t.Errorf("Expected additional etcd server 2 not found in %s", name)
					}
				}
			})

			t.Run("Secret Encryption", func(t *testing.T) {
				data := getBaseTemplateData(tt.k8sVersion)
				data["runType"] = "Runtime" // encryption is only added in runtime mode
				data["apiserver"] = map[string]any{
					"secretEncryptionKey": "some-key",
				}

				result, err := renderFullManifests(data, "kube-apiserver")
				if err != nil {
					t.Fatalf("Failed to render control-plane config: %v", err)
				}
				for name, manifest := range result {
					// kubeadm configuration should include encryption-provider-config
					if !strings.Contains(manifest, "encryption-provider-config") {
						t.Errorf("Expected encryption provider config not found in %s", name)
					}
				}
			})
		})
	}
}

func testClusterTypes(t *testing.T) {
	tests := []struct {
		name        string
		clusterType string
		expectCloud bool
	}{
		{
			name:        "Cloud cluster type",
			clusterType: "Cloud",
			expectCloud: true,
		},
		{
			name:        "Static cluster type",
			clusterType: "Static",
			expectCloud: false,
		},
	}

	versions := []string{"1.33", "1.34"}

	for _, version := range versions {
		for _, tt := range tests {
			t.Run(fmt.Sprintf("%s (v%s)", tt.name, version), func(t *testing.T) {
				data := getBaseTemplateData(version)
				data["clusterConfiguration"].(map[string]any)["clusterType"] = tt.clusterType

				result, err := renderFullManifests(data, "kube-controller-manager")
				if err != nil {
					t.Fatalf("Failed to render control-plane config: %v", err)
				}
				for name, manifest := range result {
					cloudProviderFound := strings.Contains(manifest, "--cloud-provider=external")
					if tt.expectCloud && !cloudProviderFound {
						t.Errorf("Expected cloud-provider configuration not found in %s", name)
					}
					if !tt.expectCloud && cloudProviderFound {
						t.Errorf("Unexpected cloud-provider configuration found in %s", name)
					}
				}
			})
		}
	}
}

func testRunTypes(t *testing.T) {
	tests := []struct {
		name                   string
		runType                string
		expectAdmissionPlugins bool
		expectKubeletCA        bool
		expectSchedulerConfig  bool
	}{
		{
			name:                   "ClusterBootstrap run type",
			runType:                "ClusterBootstrap",
			expectAdmissionPlugins: false,
			expectKubeletCA:        false,
			expectSchedulerConfig:  false,
		},
		{
			name:                   "Runtime run type",
			runType:                "Runtime",
			expectAdmissionPlugins: true,
			expectKubeletCA:        true,
			expectSchedulerConfig:  true,
		},
	}

	versions := []string{"1.33", "1.34"}

	for _, version := range versions {
		for _, tt := range tests {
			t.Run(fmt.Sprintf("%s (v%s)", tt.name, version), func(t *testing.T) {
				data := getBaseTemplateData(version)
				data["runType"] = tt.runType

				result, err := renderFullManifests(data, "kube-apiserver", "kube-scheduler")
				if err != nil {
					t.Fatalf("Failed to render control-plane config: %v", err)
				}
				for name, manifest := range result {
					switch name {
					case "kube-apiserver.yaml":
						admissionPluginsFound := strings.Contains(manifest, "--enable-admission-plugins")
						kubeletCAFound := strings.Contains(manifest, "--kubelet-certificate-authority")
						if tt.expectAdmissionPlugins && !admissionPluginsFound {
							t.Errorf("Expected admission plugins configuration not in %s", name)
						}
						if !tt.expectAdmissionPlugins && admissionPluginsFound {
							t.Errorf("Unexpected admission plugins configuration in %s", name)
						}

						if tt.expectKubeletCA && !kubeletCAFound {
							t.Errorf("Expected kubelet CA configuration not in %s", name)
						}
						if !tt.expectKubeletCA && kubeletCAFound {
							t.Errorf("Unexpected kubelet CA configuration in %s", name)
						}
					case "kube-scheduler.yaml":
						schedulerConfigFound := strings.Contains(manifest, "scheduler-config.yaml")
						if tt.expectSchedulerConfig && !schedulerConfigFound {
							t.Errorf("Expected scheduler config not in %s", name)
						}
						if !tt.expectSchedulerConfig && schedulerConfigFound {
							t.Errorf("Unexpected scheduler config in %s", name)
						}
					}
				}
			})
		}
	}
}

func testServiceAccountConfiguration(t *testing.T) {
	versions := []string{"1.33", "1.34"}

	for _, version := range versions {
		t.Run(fmt.Sprintf("Default Service Account (v%s)", version), func(t *testing.T) {
			data := getBaseTemplateData(version)

			result, err := renderFullManifests(data, "kube-apiserver")
			if err != nil {
				t.Fatalf("Failed to render control-plane config: %v", err)
			}
			for name, manifest := range result {
				expectedIssuer := "https://kubernetes.default.svc.cluster.local"
				if !strings.Contains(manifest, expectedIssuer) {
					t.Errorf("Expected default issuer %s not found in %s", expectedIssuer, name)
				}
			}
		})
	}

	for _, version := range versions {
		t.Run(fmt.Sprintf("Custom Service Account Issuer (v%s)", version), func(t *testing.T) {
			data := getBaseTemplateData(version)
			data["apiserver"] = map[string]any{
				"serviceAccount": map[string]any{
					"issuer": "https://custom.issuer.com",
				},
			}

			result, err := renderFullManifests(data, "kube-apiserver")
			if err != nil {
				t.Fatalf("Failed to render control-plane config: %v", err)
			}
			for _, manifest := range result {
				if !strings.Contains(manifest, "https://custom.issuer.com") {
					t.Error("Expected custom issuer not found")
				}
				if !strings.Contains(manifest, "https://custom.issuer.com/openid/v1/jwks") {
					t.Error("Expected custom JWKS URI not found")
				}
			}
		})
	}

	for _, version := range versions {
		t.Run(fmt.Sprintf("Additional API Issuers (v%s)", version), func(t *testing.T) {
			data := getBaseTemplateData(version)
			data["apiserver"] = map[string]any{
				"serviceAccount": map[string]any{
					"issuer": "https://primary.issuer.com",
					"additionalAPIIssuers": []string{
						"https://additional1.issuer.com",
						"https://additional2.issuer.com",
					},
				},
			}

			result, err := renderFullManifests(data, "kube-apiserver")
			if err != nil {
				t.Fatalf("Failed to render control-plane config: %v", err)
			}
			for _, manifest := range result {
				apiAudiencesRegex := regexp.MustCompile(`--api-audiences=([^\s]+)\s`)
				matches := apiAudiencesRegex.FindStringSubmatch(manifest)
				if len(matches) < 2 {
					t.Fatalf("Could not find api-audiences in result")
				}

				audiences := matches[1]
				if !strings.Contains(audiences, "https://primary.issuer.com") {
					t.Error("Expected primary issuer in audiences not found")
				}
				if !strings.Contains(audiences, "https://additional1.issuer.com") {
					t.Error("Expected additional issuer 1 in audiences not found")
				}
				if !strings.Contains(audiences, "https://additional2.issuer.com") {
					t.Error("Expected additional issuer 2 in audiences not found")
				}
			}
		})
	}

	for _, version := range versions {
		t.Run(fmt.Sprintf("Additional API Audiences (v%s)", version), func(t *testing.T) {
			data := getBaseTemplateData(version)
			data["apiserver"] = map[string]any{
				"serviceAccount": map[string]any{
					"issuer": "https://primary.issuer.com",
					"additionalAPIAudiences": []string{
						"https://audience1.com",
						"https://audience2.com",
					},
				},
			}

			result, err := renderFullManifests(data, "kube-apiserver")
			if err != nil {
				t.Fatalf("Failed to render control-plane config: %v", err)
			}
			for _, manifest := range result {
				apiAudiencesRegex := regexp.MustCompile(`--api-audiences=([^\s]+)\s`)
				matches := apiAudiencesRegex.FindStringSubmatch(manifest)
				if len(matches) < 2 {
					t.Fatalf("Could not find api-audiences in result")
				}

				audiences := matches[1]
				if !strings.Contains(audiences, "https://audience1.com") {
					t.Error("Expected additional audience 1 not found")
				}
				if !strings.Contains(audiences, "https://audience2.com") {
					t.Error("Expected additional audience 2 not found")
				}
			}
		})
	}
}

func testETCDConfiguration(t *testing.T) {
	versions := []string{"1.33", "1.34"}

	for _, version := range versions {
		t.Run(fmt.Sprintf("No ETCD Configuration (v%s)", version), func(t *testing.T) {
			data := getBaseTemplateData(version)

			result, err := renderFullManifests(data, "etcd")
			if err != nil {
				t.Fatalf("Failed to render control-plane config: %v", err)
			}
			for _, manifest := range result {
				if strings.Contains(manifest, "initial-cluster-state=existing") {
					t.Error("Unexpected existing etcd cluster configuration found")
				}
			}
		})
	}

	for _, version := range versions {
		t.Run(fmt.Sprintf("Existing Cluster ETCD (v%s)", version), func(t *testing.T) {
			data := getBaseTemplateData(version)
			data["etcd"] = map[string]any{
				"existingCluster": true,
			}

			result, err := renderFullManifests(data, "etcd")
			if err != nil {
				t.Fatalf("Failed to render control-plane config: %v", err)
			}
			for _, manifest := range result {
				if !strings.Contains(manifest, "initial-cluster-state=existing") {
					t.Error("Expected initial-cluster-state not found")
				}
				// etcd.yaml.tpl emits the gate only below 1.34; on 1.34+ the check is on by default.
				if hasCorruptCheck := strings.Contains(manifest, "InitialCorruptCheck=true"); hasCorruptCheck != (version < "1.34") {
					t.Errorf("InitialCorruptCheck=true present=%v for %s, want %v", hasCorruptCheck, version, version < "1.34")
				}
				if !strings.Contains(manifest, "--metrics=extensive") {
					t.Error("Expected metrics configuration not found")
				}
			}
		})
	}

	for _, version := range versions {
		t.Run(fmt.Sprintf("ETCD with Quota (v%s)", version), func(t *testing.T) {
			data := getBaseTemplateData(version)
			data["etcd"] = map[string]any{
				"existingCluster":   true,
				"quotaBackendBytes": "8589934592",
			}

			result, err := renderFullManifests(data, "etcd")
			if err != nil {
				t.Fatalf("Failed to render control-plane config: %v", err)
			}
			for _, manifest := range result {
				if !strings.Contains(manifest, "--quota-backend-bytes=8589934592") {
					t.Error("Expected quota-backend-bytes not found")
				}
			}
		})
	}
}

func testOptionalArguments(t *testing.T) {
	versions := []string{"1.33", "1.34"}

	for _, version := range versions {
		t.Run(fmt.Sprintf("Node Monitor Arguments (v%s)", version), func(t *testing.T) {
			data := getBaseTemplateData(version)
			data["arguments"] = map[string]any{
				"nodeMonitorPeriod":      30,
				"nodeMonitorGracePeriod": 60,
			}

			result, err := renderFullManifests(data, "kube-controller-manager")
			if err != nil {
				t.Fatalf("Failed to render control-plane config: %v", err)
			}
			for _, manifest := range result {
				if !strings.Contains(manifest, "--node-monitor-period=30s") {
					t.Error("Expected node-monitor-period not found")
				}
				if !strings.Contains(manifest, "--node-monitor-grace-period=60s") {
					t.Error("Expected node-monitor-grace-period not found")
				}
			}
		})
	}

	for _, version := range versions {
		t.Run(fmt.Sprintf("Pod Eviction Timeout (v%s)", version), func(t *testing.T) {
			data := getBaseTemplateData(version)
			data["arguments"] = map[string]any{
				"podEvictionTimeout":                  120,
				"defaultUnreachableTolerationSeconds": 300,
			}

			result, err := renderFullManifests(data, "kube-apiserver")
			if err != nil {
				t.Fatalf("Failed to render control-plane config: %v", err)
			}
			for _, manifest := range result {
				if !strings.Contains(manifest, "--default-not-ready-toleration-seconds=120") {
					t.Error("Expected default-not-ready-toleration-seconds not found")
				}
				if !strings.Contains(manifest, "--default-unreachable-toleration-seconds=300") {
					t.Error("Expected default-unreachable-toleration-seconds not found")
				}
			}
		})
	}
}

func testPatchesRendering(t *testing.T) {
	t.Run("All Patches Render Successfully", func(t *testing.T) {
		versions := []string{"1.33", "1.34"}

		for _, version := range versions {
			t.Run("Version "+version, func(t *testing.T) {
				data := getBaseTemplateData(version)
				data["apiserver"] = map[string]any{
					"webhookURL":        "https://webhook.example.com",
					"oidcIssuerURL":     "https://oidc.example.com",
					"oidcIssuerAddress": "192.168.1.100",
				}
				data["images"] = map[string]any{
					"controlPlaneManager": map[string]any{
						"kubeApiserverHealthcheck": "sha256:abcd1234",
						"kubeApiserver131":         "sha256:efgh5678",
						"kubeApiserver130":         "sha256:ijkl9012",
						"kubeApiserver129":         "sha256:mnop3456",
					},
				}
				data["registry"] = map[string]any{
					"address": "registry.example.com",
					"path":    "/deckhouse",
				}
				data["settings"] = map[string]any{
					"resourcesRequests": map[string]any{
						"milliCPU":    int64(1000),
						"memoryBytes": int64(1073741824),
					},
				}

				manifests, err := renderFullManifests(data)
				if err != nil {
					t.Fatalf("Failed to render pod manifests: %v", err)
				}

				expectedManifests := []string{
					"etcd.yaml",
					"kube-apiserver.yaml",
					"kube-controller-manager.yaml",
					"kube-scheduler.yaml",
				}

				for _, manifestName := range expectedManifests {
					if _, exists := manifests[manifestName]; !exists {
						t.Errorf("Expected manifest %s not found in rendered manifests", manifestName)
					}
				}
			})
		}
	})
}

func testEdgeCases(t *testing.T) {
	versions := []string{"1.33", "1.34"}

	for _, version := range versions {
		t.Run(fmt.Sprintf("Complex Configuration Combination (v%s)", version), func(t *testing.T) {
			data := getBaseTemplateData(version)
			data["runType"] = "Runtime"
			data["nodeIP"] = "192.168.1.100"
			data["apiserver"] = map[string]any{
				"webhookURL":          "https://webhook.example.com",
				"authnWebhookURL":     "https://authn.example.com",
				"auditWebhookURL":     "https://audit.example.com",
				"oidcIssuerURL":       "https://oidc.example.com",
				"secretEncryptionKey": "test-key",
				"bindToWildcard":      false,
				"etcdServers": []string{
					"https://etcd1.example.com:2379",
				},
				"admissionPlugins": []string{
					"CustomAdmissionPlugin",
				},
				"serviceAccount": map[string]any{
					"issuer": "https://custom.issuer.com",
					"additionalAPIIssuers": []string{
						"https://additional.issuer.com",
					},
				},
				"auditPolicy": "complex-policy",
				"auditLog": map[string]any{
					"output": "File",
					"path":   "/var/log/audit",
				},
			}
			data["etcd"] = map[string]any{
				"existingCluster":   true,
				"quotaBackendBytes": "8589934592",
			}
			data["arguments"] = map[string]any{
				"nodeMonitorPeriod":                   45,
				"nodeMonitorGracePeriod":              90,
				"podEvictionTimeout":                  180,
				"defaultUnreachableTolerationSeconds": 360,
			}

			result, err := renderFullManifests(data, "kube-apiserver", "kube-controller-manager", "etcd")
			if err != nil {
				t.Fatalf("Failed to render complex kubeadm config: %v", err)
			}

			expectedStringsApiserver := []string{
				"authorization-config", // structured authorization config (instead of Node,Webhook,RBAC flags)
				"authentication-token-webhook-config-file",
				"audit-webhook-config-file",
				"authentication-config",
				"CustomAdmissionPlugin",
				"https://custom.issuer.com",
				"https://additional.issuer.com",
				"180",
			}
			expectedStringsControllerManager := []string{
				"45s",
			}
			expectedStringsEtcd := []string{
				"8589934592",
			}
			for name, manifest := range result {
				switch name {
				case "kube-apiserver.yaml":
					for _, expected := range expectedStringsApiserver {
						if !strings.Contains(manifest, expected) {
							t.Errorf("Expected string %s not found in result %s", expected, name)
						}
					}
				case "kube-controller-manager.yaml":
					for _, expected := range expectedStringsControllerManager {
						if !strings.Contains(manifest, expected) {
							t.Errorf("Expected string %s not found in result %s", expected, name)
						}
					}
				case "etcd.yaml":
					for _, expected := range expectedStringsEtcd {
						if !strings.Contains(manifest, expected) {
							t.Errorf("Expected string %s not found in result %s", expected, name)
						}
					}
				}
			}
		})
	}

	for _, version := range versions {
		t.Run(fmt.Sprintf("Minimal Configuration (v%s)", version), func(t *testing.T) {
			data := getBaseTemplateData(version)

			manifests, err := renderFullManifests(data)
			if err != nil {
				t.Fatalf("Failed to render minimal kubeadm config: %v", err)
			}

			if len(manifests) == 0 {
				t.Error("Empty result for minimal configuration")
			}

			for name, manifest := range manifests {
				if len(manifest) == 0 {
					t.Errorf("Empty manifest for %s", name)
				}

				requiredStrings := []string{
					"apiVersion: v1",
					"kind: Pod",
				}

				for _, required := range requiredStrings {
					if !strings.Contains(manifest, required) {
						t.Errorf("Required string %s not found in minimal manifest %s", required, name)
					}
				}
			}
		})
	}
}

func getBaseTemplateData(k8sVersion string) map[string]any {
	return map[string]any{
		"nodeIP":  "127.0.0.1",
		"runType": "ClusterBootstrap",
		"clusterConfiguration": map[string]any{
			"kubernetesVersion":       k8sVersion,
			"clusterType":             "Static",
			"serviceSubnetCIDR":       "10.222.0.0/16",
			"podSubnetCIDR":           "10.111.0.0/16",
			"podSubnetNodeCIDRPrefix": "24",
			"clusterDomain":           "cluster.local",
			"encryptionAlgorithm":     "ECDSA-P256",
		},
		"k8s": map[string]any{
			k8sVersion: map[string]any{
				"patch": 1,
			},
		},
		"registry": map[string]any{
			"address": "registry.deckhouse.io",
			"path":    "/deckhouse/ce",
		},
		"images": map[string]any{},
	}
}

// controlPlaneTemplatesPath is where the control-plane templates live in the CI image.
var controlPlaneTemplatesPath = "/deckhouse/candi/control-plane"

// Don't pass requestedManifests to get all manifests
func renderFullManifests(data map[string]any, requestedManifests ...string) (map[string]string, error) {
	templatesPath := controlPlaneTemplatesPath
	if opts, ok := tests.RepoGlobalOptions(); ok {
		templatesPath = filepath.Join(opts.CandiDir, "control-plane")
	}
	manifests := make(map[string]string)

	templateMap := map[string]string{
		"etcd":                    "etcd.yaml.tpl",
		"kube-apiserver":          "kube-apiserver.yaml.tpl",
		"kube-controller-manager": "kube-controller-manager.yaml.tpl",
		"kube-scheduler":          "kube-scheduler.yaml.tpl",
	}

	// If no specific manifests requested, use all from the map
	manifestsToRender := requestedManifests
	if len(requestedManifests) == 0 {
		for manifestName := range templateMap {
			manifestsToRender = append(manifestsToRender, manifestName)
		}
	}

	requestedSet := make(map[string]bool)
	for _, manifest := range manifestsToRender {
		requestedSet[manifest] = true
	}

	for manifestName, templateFile := range templateMap {
		if !requestedSet[manifestName] {
			continue
		}

		templatePath := filepath.Join(templatesPath, templateFile)
		tplContent, err := os.ReadFile(templatePath)
		if err != nil {
			return nil, err
		}
		templateResult, err := RenderTemplate(templateFile, tplContent, data)
		if err != nil {
			return nil, err
		}
		manifests[strings.TrimSuffix(templateFile, ".tpl")] = templateResult.Content.String()
	}

	return manifests, nil
}

// testResourcesRequests locks the bootstrap contract: dhctl has no ConfigMap and
// no autotune hook, so it passes the ModuleConfig budget as
// settings.resourcesRequests.{milliCPU,memoryBytes} for the templates to split.
// Asserting only that rendering succeeds let that contract break silently once.
func testResourcesRequests(t *testing.T) {
	// Same percentages as componentFallbackPercent in the control-plane-manager hooks.
	components := map[string]struct {
		manifest  string
		container string
		percent   int64
	}{
		"kube-apiserver":          {"kube-apiserver.yaml", "kube-apiserver", 45},
		"etcd":                    {"etcd.yaml", "etcd", 35},
		"kube-controller-manager": {"kube-controller-manager.yaml", "kube-controller-manager", 10},
		"kube-scheduler":          {"kube-scheduler.yaml", "kube-scheduler", 10},
	}

	requestsOf := func(t *testing.T, data map[string]any, name string) corev1.ResourceList {
		t.Helper()
		c := components[name]
		manifests, err := renderFullManifests(data, name)
		require.NoError(t, err, "manifests should render")
		require.Contains(t, manifests, c.manifest)

		pod := corev1.Pod{}
		require.NoError(t, yaml.Unmarshal([]byte(manifests[c.manifest]), &pod), "pod should unmarshal")
		for _, container := range pod.Spec.Containers {
			if container.Name == c.container {
				return container.Resources.Requests
			}
		}
		t.Fatalf("container %s not found in %s", c.container, c.manifest)
		return nil
	}

	const (
		milliCPU    = int64(1000)
		memoryBytes = int64(1073741824)
	)

	t.Run("ModuleConfig budget is split across components", func(t *testing.T) {
		for name, c := range components {
			t.Run(name, func(t *testing.T) {
				data := getDataForFullManifestRendering("1.33")
				data["settings"] = map[string]any{
					"resourcesRequests": map[string]any{
						"milliCPU":    milliCPU,
						"memoryBytes": memoryBytes,
					},
				}
				requests := requestsOf(t, data, name)
				require.Equal(t, milliCPU*c.percent/100, requests.Cpu().MilliValue())
				require.Equal(t, memoryBytes*c.percent/100, requests.Memory().Value())
			})
		}
	})

	t.Run("without a ModuleConfig budget the built-in default is split", func(t *testing.T) {
		const (
			defaultMilliCPU    = int64(512)
			defaultMemoryBytes = int64(536870912)
		)
		for name, c := range components {
			t.Run(name, func(t *testing.T) {
				data := getDataForFullManifestRendering("1.33")
				delete(data, "settings")
				requests := requestsOf(t, data, name)
				require.Equal(t, defaultMilliCPU*c.percent/100, requests.Cpu().MilliValue())
				require.Equal(t, defaultMemoryBytes*c.percent/100, requests.Memory().Value())
			})
		}
	})

	t.Run("per-component map wins over the combined budget", func(t *testing.T) {
		data := getDataForFullManifestRendering("1.33")
		data["settings"] = map[string]any{
			"resourcesRequests": map[string]any{
				"milliCPU":    milliCPU,
				"memoryBytes": memoryBytes,
				"components": map[string]any{
					"etcd": map[string]any{
						"milliCPU":    int64(777),
						"memoryBytes": "888888888",
					},
				},
			},
		}
		requests := requestsOf(t, data, "etcd")
		require.Equal(t, int64(777), requests.Cpu().MilliValue())
		require.Equal(t, int64(888888888), requests.Memory().Value())

		// A component absent from the map still falls back to the combined budget.
		apiserver := requestsOf(t, data, "kube-apiserver")
		require.Equal(t, milliCPU*45/100, apiserver.Cpu().MilliValue())
	})
}

func testSignatureArgsAPIServerRender(t *testing.T) {
	renderAPIServerManifest := func(t *testing.T, data map[string]any) *corev1.Pod {
		manifests, err := renderFullManifests(data, "kube-apiserver")
		require.NoError(t, err, "Manifests should rendered")
		require.Contains(t, manifests, "kube-apiserver.yaml", "should contains kube api server manifest")

		podManifest := manifests["kube-apiserver.yaml"]
		pod := corev1.Pod{}
		err = yaml.Unmarshal([]byte(podManifest), &pod)
		require.NoError(t, err, "kube apiserver pod should be unmarshal")
		return &pod
	}

	assertEncryptionArgs := func(t *testing.T, pod *corev1.Pod, shouldPresent bool) {
		var container *corev1.Container
		for _, c := range pod.Spec.Containers {
			if c.Name == "kube-apiserver" {
				container = &c
				break
			}
		}
		require.NotNil(t, container, "api server container not found")

		presentsArgs := map[string]bool{
			"--encryption-provider-config=/etc/kubernetes/deckhouse/extra-files/secret-encryption-config.yaml": false,
			"--encryption-provider-config-automatic-reload=true":                                               false,
		}

		for argToCheck := range presentsArgs {
			for _, arg := range container.Command {
				if argToCheck == arg {
					presentsArgs[argToCheck] = true
				}
			}
		}

		assert := require.False
		msg := "not present"
		if shouldPresent {
			assert = require.True
			msg = "present"
		}

		for arg, isPresent := range presentsArgs {
			assert(t, isPresent, "argument %s %s", arg, msg)
		}
	}

	tests := []struct {
		name          string
		shouldPresent bool
		changeData    func(map[string]any)
	}{
		{
			name:          "not provided",
			shouldPresent: false,
		},
		{
			name:          "provided",
			shouldPresent: true,
			changeData: func(data map[string]any) {
				apiserver := data["apiserver"].(map[string]any)
				apiserver["signature"] = "enforce"
			},
		},
	}

	for _, tst := range tests {
		t.Run(fmt.Sprintf("Signature mode %s", tst.name), func(t *testing.T) {
			data := getDataForFullManifestRendering("1.33")
			if tst.changeData != nil {
				tst.changeData(data)
			}
			pod := renderAPIServerManifest(t, data)
			assertEncryptionArgs(t, pod, tst.shouldPresent)
		})
	}
}

func testMissingCoverage(t *testing.T) {
	versions := []string{"1.33", "1.34"}

	for _, version := range versions {
		t.Run(fmt.Sprintf("Runtime Config Version Condition (v%s)", version), func(t *testing.T) {
			data := getBaseTemplateData(version)
			result, err := renderFullManifests(data, "kube-apiserver")
			if err != nil {
				t.Fatalf("Failed to render control-plane config: %v", err)
			}
			for _, manifest := range result {
				if !strings.Contains(manifest, "runtime-config") {
					t.Error("Expected runtime-config for Kubernetes >= 1.28 not found")
				}
				if !strings.Contains(manifest, "admissionregistration.k8s.io/v1beta1=true") {
					t.Error("Expected runtime-config value not found")
				}
			}
		})
	}

	for _, version := range versions {
		t.Run(fmt.Sprintf("No NodeIP Configuration (v%s)", version), func(t *testing.T) {
			data := getBaseTemplateData(version)
			delete(data, "nodeIP")
			data["registry"] = map[string]any{
				"address": "registry.example.com",
				"path":    "/deckhouse",
			}

			result, err := renderFullManifests(data, "kube-apiserver")
			if err != nil {
				t.Fatalf("Failed to render control-plane config: %v", err)
			}
			for _, manifest := range result {
				if !strings.Contains(manifest, "--bind-address=0.0.0.0") {
					t.Error("Expected bind address any not found when nodeIP is not set")
				}

				if strings.Contains(manifest, "--advertise-address") {
					t.Error("Unexpected advertiseAddress found when nodeIP is not set")
				}
				if strings.Contains(manifest, "host: ") {
					t.Error("Unexpected host configuration found when nodeIP is not set")
				}
			}
		})
	}

	for _, version := range versions {
		t.Run(fmt.Sprintf("Manifests Without NodeIP (v%s)", version), func(t *testing.T) {
			data := getBaseTemplateData(version)
			delete(data, "nodeIP")
			data["images"] = map[string]any{
				"controlPlaneManager": map[string]any{
					"kubeApiserverHealthcheck": "sha256:abcd1234",
				},
			}
			data["registry"] = map[string]any{
				"address": "registry.example.com",
				"path":    "/deckhouse",
			}

			manifests, err := renderFullManifests(data, "kube-apiserver")
			if err != nil {
				t.Fatalf("Failed to render pod manifests: %v", err)
			}

			apiserverManifest, exists := manifests["kube-apiserver.yaml"]
			if !exists {
				t.Error("Expected kube-apiserver manifest not found")
			}

			if strings.Contains(apiserverManifest, "host: ") {
				t.Error("Unexpected host configuration found when nodeIP is not set")
			}
		})
	}

	for _, version := range versions {
		t.Run(fmt.Sprintf("Service Account Edge Cases (v%s)", version), func(t *testing.T) {
			data := getBaseTemplateData(version)
			data["apiserver"] = map[string]any{
				"serviceAccount": map[string]any{
					"additionalAPIIssuers": []string{
						"https://external.issuer.com",
					},
				},
			}

			result, err := renderFullManifests(data, "kube-apiserver")
			if err != nil {
				t.Fatalf("Failed to render control-plane config: %v", err)
			}
			for _, manifest := range result {
				if !strings.Contains(manifest, "https://kubernetes.default.svc.cluster.local") {
					t.Error("Expected default service account issuer not found")
				}
			}
		})
	}

	for _, version := range versions {
		t.Run(fmt.Sprintf("ETCD Without Existing Cluster (v%s)", version), func(t *testing.T) {
			data := getBaseTemplateData(version)
			data["etcd"] = map[string]any{
				"existingCluster": false,
			}

			result, err := renderFullManifests(data, "etcd")
			if err != nil {
				t.Fatalf("Failed to render control-plane config: %v", err)
			}
			for _, manifest := range result {
				if strings.Contains(manifest, "initial-cluster-state=existing") {
					t.Error("Unexpected etcd existing cluster configuration found")
				}
			}
		})
	}

	for _, version := range versions {
		t.Run(fmt.Sprintf("Audit Volume Mount Edge Cases (v%s)", version), func(t *testing.T) {
			data := getBaseTemplateData(version)
			data["apiserver"] = map[string]any{
				"auditPolicy": "some-policy",
			}

			result, err := renderFullManifests(data, "kube-apiserver")
			if err != nil {
				t.Fatalf("Failed to render control-plane config: %v", err)
			}
			for _, manifest := range result {
				if strings.Contains(manifest, "kube-audit-log") {
					t.Error("Unexpected audit log volume mount found")
				}
			}
		})
	}

	t.Run("Feature Gates Version Boundaries", func(t *testing.T) {
		// Test exactly version 1.33 boundary
		data := getBaseTemplateData("1.33")
		result, err := renderFullManifests(data, "kube-apiserver", "kube-controller-manager", "kube-scheduler")
		if err != nil {
			t.Fatalf("Failed to render control-plane config: %v", err)
		}

		featureGatesRegex := regexp.MustCompile(`--feature-gates=([^\n]+)\n`)
		for name, manifest := range result {
			matches := featureGatesRegex.FindStringSubmatch(manifest)
			if len(matches) >= 2 {
				featureGates := matches[1]
				if strings.Contains(featureGates, "ValidatingAdmissionPolicy=true") {
					t.Errorf("Unexpected legacy feature gate found for Kubernetes 1.33 in %s", name)
				}
				if !strings.Contains(featureGates, "DynamicResourceAllocation=true") {
					t.Errorf("Expected feature gate not found for Kubernetes 1.33 in %s", name)
				}
				if name == "kube-apiserver.yaml" && !strings.Contains(featureGates, "CRDSensitiveData=true") {
					t.Errorf("Expected CRDSensitiveData=true for Kubernetes 1.33 in %s", name)
				}
			}
		}
	})

	for _, version := range versions {
		t.Run(fmt.Sprintf("Bind Address Configuration (v%s)", version), func(t *testing.T) {
			data := getBaseTemplateData(version)
			data["runType"] = "Runtime"
			data["apiserver"] = map[string]any{
				"bindToWildcard": true,
			}

			result, err := renderFullManifests(data, "kube-apiserver")
			if err != nil {
				t.Fatalf("Failed to render control-plane config: %v", err)
			}
			for name, manifest := range result {
				if !strings.Contains(manifest, "apiVersion: v1") {
					t.Errorf("Expected v1 API version not found in %s", name)
				}
				if !strings.Contains(manifest, "kind: Pod") {
					t.Errorf("Expected Pod kind not found in %s", name)
				}
				if !strings.Contains(manifest, "--bind-address=0.0.0.0") {
					t.Errorf("Expected bind-address=0.0.0.0 not found in %s", name)
				}
				if !strings.Contains(manifest, "--feature-gates=") {
					t.Errorf("Expected feature-gates flag not found in %s", name)
				}
				if !strings.Contains(manifest, "--runtime-config=") {
					t.Errorf("Expected runtime-config flag not found in %s", name)
				}
				if !strings.Contains(manifest, "admissionregistration.k8s.io/v1beta1=true") {
					t.Errorf("Expected runtime-config value not found in %s", name)
				}
			}
		})
	}
}

// testGracefulShutdown locks when kube-apiserver drains traffic before it stops:
// only at runtime on a multi-master control plane, never during the bootstrap.
func testGracefulShutdown(t *testing.T) {
	tests := []struct {
		name        string
		runType     string
		multiMaster bool
		expectDrain bool
		expectGrace string
	}{
		{"multi-master runtime", "Normal", true, true, "terminationGracePeriodSeconds: 80"},
		{"single master runtime", "Normal", false, false, ""},
		{"multi-master bootstrap", "ClusterBootstrap", true, false, "terminationGracePeriodSeconds: 1"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := getBaseTemplateData("1.34")
			data["runType"] = tt.runType
			data["apiserver"] = map[string]any{"gracefulShutdown": tt.multiMaster}

			result, err := renderFullManifests(data, "kube-apiserver")
			require.NoError(t, err)
			manifest := result["kube-apiserver.yaml"]

			require.Equal(t, tt.expectDrain, strings.Contains(manifest, "--shutdown-delay-duration=15s"))
			require.Equal(t, tt.expectDrain, strings.Contains(manifest, "--shutdown-send-retry-after=true"))
			require.Equal(t, tt.expectDrain, strings.Contains(manifest, "--goaway-chance=0.001"))
			if tt.expectGrace == "" {
				require.NotContains(t, manifest, "terminationGracePeriodSeconds")
			} else {
				require.Contains(t, manifest, tt.expectGrace)
			}
		})
	}
}

// testComponentsViaAPIProxy locks when kube-controller-manager and kube-scheduler
// talk to the API through kubernetes-api-proxy: only at runtime on a
// multi-master control plane.
func testComponentsViaAPIProxy(t *testing.T) {
	tests := []struct {
		name        string
		runType     string
		multiMaster bool
		expectProxy bool
	}{
		{"multi-master runtime", "Normal", true, true},
		{"single master runtime", "Normal", false, false},
		{"multi-master bootstrap", "ClusterBootstrap", true, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := getBaseTemplateData("1.34")
			data["runType"] = tt.runType
			data["componentsViaAPIProxy"] = tt.multiMaster

			result, err := renderFullManifests(data, "kube-controller-manager", "kube-scheduler")
			require.NoError(t, err)

			for _, manifest := range []string{"kube-controller-manager.yaml", "kube-scheduler.yaml"} {
				require.Equal(t, tt.expectProxy, strings.Contains(result[manifest], "--master=https://127.0.0.1:6445"), manifest)
				require.Equal(t, tt.expectProxy, strings.Contains(result[manifest], "--leader-elect-renew-deadline=20s"), manifest)
				require.Equal(t, tt.expectProxy, strings.Contains(result[manifest], "--leader-elect-lease-duration=30s"), manifest)
			}
		})
	}
}
