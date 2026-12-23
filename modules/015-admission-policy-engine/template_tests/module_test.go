/*
Copyright 2022 Flant JSC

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
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/google/cel-go/cel"
	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"

	"github.com/deckhouse/deckhouse/go_lib/k8sversions"
	. "github.com/deckhouse/deckhouse/testing/helm"
)

func Test(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "")
}

const nsName = "d8-admission-policy-engine"

var globalValues = `
deckhouseVersion: test
deckhouseEdition: CSE
enabledModules: ["vertical-pod-autoscaler", "prometheus", "operator-prometheus"]
clusterConfiguration:
  apiVersion: deckhouse.io/v1
  kind: ClusterConfiguration
  clusterDomain: cluster.local
  clusterType: Static
  kubernetesVersion: "Automatic"
  podSubnetCIDR: 10.111.0.0/16
  podSubnetNodeCIDRPrefix: "24"
  serviceSubnetCIDR: 10.222.0.0/16
discovery:
  clusterMasterCount: 3
  prometheusScrapeInterval: 30
  kubernetesVersion: "` + k8sversions.Default().Full + `"
  d8SpecificNodeCountByRole:
    system: 1
modules:
  placement: {}
`

// moduleDir is the module directory this test file belongs to. Paths are derived from the file's
// own location rather than from a fixed root, so the suite runs in any checkout of the repository,
// a git worktree included, and renders the chart it was compiled from.
func moduleDir() string {
	_, currentFile, _, ok := runtime.Caller(0)
	if !ok {
		return ""
	}
	return filepath.Clean(filepath.Join(filepath.Dir(currentFile), ".."))
}

func templateLibsDir() string {
	return filepath.Join(moduleDir(), "charts", "constraint-templates", "templates", "libs")
}

// ratifyTemplatesLink is where the chart expects the EE templates of ratify, and ratifyTemplatesDir
// is where they are kept. The suite links one to the other for the duration of the run.
func ratifyTemplatesLink() string {
	return filepath.Join(moduleDir(), "templates", "ratify")
}

func ratifyTemplatesDir() string {
	return filepath.Join(moduleDir(), "..", "..", "ee", "se-plus", "modules", "015-admission-policy-engine", "templates", "ratify")
}

func disableTemplateLibRegoTests() ([][2]string, error) {
	libsDir := templateLibsDir()
	entries, err := os.ReadDir(libsDir)
	if err != nil {
		return nil, err
	}
	moved := make([][2]string, 0)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(name, "_test.rego") {
			continue
		}
		src := filepath.Join(libsDir, name)
		dst := src + ".template-tests.disabled"
		if err := os.Rename(src, dst); err != nil {
			for i := len(moved) - 1; i >= 0; i-- {
				_ = os.Rename(moved[i][1], moved[i][0])
			}
			return nil, err
		}
		moved = append(moved, [2]string{src, dst})
	}
	return moved, nil
}

func restoreTemplateLibRegoTests(moved [][2]string) error {
	for i := len(moved) - 1; i >= 0; i-- {
		if err := os.Rename(moved[i][1], moved[i][0]); err != nil {
			return err
		}
	}
	return nil
}

var _ = Describe("Module :: admissionPolicyEngine :: helm template ::", func() {
	f := SetupHelmConfig(`{"admissionPolicyEngine": {"podSecurityStandards": {}, "imageSignatureVerification": {"registryCredentialsCacheTTLSeconds": 300}, "internal": {"ratify": {"imageReferences": [{"reference": "ghcr.io/*", "publicKeys": ["someKey2"]}], "webhook": {"key": "test-ratify-webhook-key", "crt": "test-ratify-webhook-crt", "ca": "test-ratify-webhook-ca"}}, "podSecurityStandards": {"enforcementActions": ["deny"]}, "operationPolicies": [
	{
		"metadata": {
			"name": "foo"
		},
		"spec": {
			"enforcementAction": "Deny",
			"match": {
				"labelSelector": {
					"matchLabels": {
						"operation-policy.deckhouse.io/enabled": "true"
					}
				},
				"namespaceSelector": {
					"excludeNames": [
						"some-ns"
					],
					"labelSelector": {
						"matchLabels": {
							"operation-policy.deckhouse.io/enabled": "true"
						}
					},
					"matchNames": [
						"default"
					]
				}
			},
			"policies": {
				"allowedRepos": [
					"foo"
				]
			}
		}
    	}
],
        "securityPolicies": [
	{
		"metadata": {
			"name": "foo"
		},
		"spec": {
			"enforcementAction": "Deny",
			"match": {
				"namespaceSelector": {
					"labelSelector": {
						"matchLabels": {
								"security-policy.deckhouse.io/enabled": "true"
						}
					}
				},
				"labelSelector": {}
			},
			"policies": {
				"allowedAppArmor": [
					"runtime/default"
				],
				"allowedFlexVolumes": [
					{
						"driver": "vmware"
					}
				],
				"allowedHostPaths": [
					{
						"pathPrefix": "/dev",
						"readOnly": true
					}
				],
				"allowedHostPorts": [
					{
						"max": 100,
						"min": 10
					}
				],
				"allowedUnsafeSysctls": [
					"*"
				],
				"allowHostIPC": true,
				"allowHostNetwork": false,
				"allowHostPID": false,
				"allowPrivileged": false,
				"allowPrivilegeEscalation": false,
				"automountServiceAccountToken": true,
				"forbiddenSysctls": [
					"user/example"
				],
				"readOnlyRootFilesystem": true,
				"requiredDropCapabilities": [
					"ALL"
				],
				"runAsUser": {
					"ranges": [
						{
							"max": 500,
							"min": 300
						}
					],
					"rule": "MustRunAs"
				},
				"seccompProfiles": {
					"allowedLocalhostFiles": [
						"*"
					],
					"allowedProfiles": [
						"RuntimeDefault",
						"Localhost"
					]
				},
				"seLinux": [
					{
						"role": "role",
						"user": "user"
					},
					{
						"level": "level",
						"type": "type"
					}
				],
				"supplementalGroups": {
					"ranges": [
						{
							"max": 1000,
							"min": 500
						}
					],
					"rule": "MustRunAs"
				},
				"verifyImageSignatures": [
					{
						"dockerCfg": "zxc=",
						"reference": "ghcr.io/*",
						"publicKeys": ["someKey2"]
					}
				]
			}
		}
	}
],
	trackedConstraintResources: [{"apiGroups":[""],"resources":["pods"]},{"apiGroups":["extensions","networking.k8s.io"],"resources":["ingresses"]},{"apiGroups": [""],"resources": ["pods/exec","pods/attach"],"operations": ["CONNECT"]}],
	trackedMutateResources: [{"apiGroups":[""],"resources":["pods"]}],
	webhook: {ca: dGVzdC12YWx1ZQ==, crt: dGVzdC12YWx1ZQ==, key: dGVzdC12YWx1ZQ==}}}}`)

	checkVWC := func(f *Config, webhooksCount int, rules ...string) {
		vw := f.KubernetesGlobalResource("ValidatingWebhookConfiguration", "d8-admission-policy-engine-config")
		Expect(vw.Exists()).To(BeTrue())
		Expect(vw.Field("webhooks").Array()).To(HaveLen(webhooksCount))
		for i := 0; i < webhooksCount; i++ {
			Expect(vw.Field(fmt.Sprintf("webhooks.%d.rules", i)).String()).To(MatchJSON(rules[i]))
		}
	}

	var movedTemplateRegoTests [][2]string

	BeforeSuite(func() {
		err := os.Symlink(ratifyTemplatesDir(), ratifyTemplatesLink())
		Expect(err).ShouldNot(HaveOccurred())

		movedTemplateRegoTests, err = disableTemplateLibRegoTests()
		Expect(err).ShouldNot(HaveOccurred())
	})

	AfterSuite(func() {
		err := restoreTemplateLibRegoTests(movedTemplateRegoTests)
		Expect(err).ShouldNot(HaveOccurred())

		err = os.Remove(ratifyTemplatesLink())
		Expect(err).ShouldNot(HaveOccurred())
	})

	BeforeEach(func() {
		f.ValuesSetFromYaml("global", globalValues)
		f.ValuesSet("global.modulesImages", GetModulesImages())
	})

	Context("Cluster with deckhouse on master node", func() {
		BeforeEach(func() {
			f.HelmRender()
		})

		It("Everything must render properly", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			sa := f.KubernetesResource("ServiceAccount", nsName, "admission-policy-engine")
			dp := f.KubernetesResource("Deployment", nsName, "gatekeeper-controller-manager")
			tp := f.KubernetesResource("StatefulSet", nsName, "trivy-provider")
			r := f.KubernetesResource("Deployment", nsName, "ratify")
			Expect(sa.Exists()).To(BeTrue())
			Expect(dp.Exists()).To(BeTrue())
			Expect(tp.Exists()).To(BeFalse())
			Expect(r.Exists()).To(BeFalse())

			tpSvc := f.KubernetesResource("Service", nsName, "trivy-provider")
			Expect(tpSvc.Exists()).To(BeFalse())
			ratifySvc := f.KubernetesResource("Service", nsName, "ratify")
			Expect(ratifySvc.Exists()).To(BeFalse())

			vw := f.KubernetesGlobalResource("ValidatingWebhookConfiguration", "d8-admission-policy-engine-config")
			Expect(vw.Exists()).To(BeFalse())
		})
	})

	Context("Cluster with deckhouse on master node with bootstrapped module", func() {
		BeforeEach(func() {
			f.ValuesSet("admissionPolicyEngine.internal.bootstrapped", true)
			f.ValuesSetFromYaml("admissionPolicyEngine.internal.trackedConstraintResources", `[]`)
			f.HelmRender()
		})

		It("Everything must render properly", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
		})

		It("Renders no ValidatingWebhookConfiguration while no resource is tracked", func() {
			// Every webhook routes the tracked resources, so with none there is nothing to render.
			vw := f.KubernetesGlobalResource("ValidatingWebhookConfiguration", "d8-admission-policy-engine-config")
			Expect(vw.Exists()).To(BeFalse())
		})
	})

	Context("Cluster with deckhouse on master node with bootstrapped module and trackedConstraintResources", func() {
		BeforeEach(func() {
			f.ValuesSet("admissionPolicyEngine.internal.bootstrapped", true)
			// The second entry is what constraint-exporter derives from a constraint on
			// `PodExecOptions`. It must not bring exec and attach back onto a webhook with an
			// objectSelector.
			f.ValuesSetFromYaml("admissionPolicyEngine.internal.trackedConstraintResources",
				`[{"apiGroups":[""],"resources":["pods"]},{"apiGroups":[""],"resources":["pods/attach","pods/exec"],"operations":["CONNECT"]}]`)
			f.HelmRender()
		})

		It("Everything must render properly", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
		})

		It("Renders ValidatingWebhookConfiguration with main, exec-attach and the two system-namespace webhooks", func() {
			mainRules := `[{"apiGroups":[""],"apiVersions":["*"],"operations":["CREATE","UPDATE","DELETE"],"resources":["pods"]},{"apiGroups":["rbac.authorization.k8s.io"],"apiVersions":["*"],"operations":["CREATE","UPDATE","DELETE"],"resources":["roles","rolebindings"]},{"apiGroups":["constraints.gatekeeper.sh"],"apiVersions":["*"],"operations":["CREATE","UPDATE","DELETE"],"resources":["*"],"scope":"*"},{"apiGroups":[""],"apiVersions":["*"],"resources":["pods/ephemeralcontainers"],"operations":["UPDATE"]}]`
			// The system-namespace webhooks leave out exec and attach: nothing routes them in system namespaces.
			systemNamespacesRules := `[{"apiGroups":[""],"apiVersions":["*"],"operations":["CREATE","UPDATE","DELETE"],"resources":["pods"]},{"apiGroups":["rbac.authorization.k8s.io"],"apiVersions":["*"],"operations":["CREATE","UPDATE","DELETE"],"resources":["roles","rolebindings"]},{"apiGroups":["constraints.gatekeeper.sh"],"apiVersions":["*"],"operations":["CREATE","UPDATE","DELETE"],"resources":["*"],"scope":"*"},{"apiGroups":[""],"apiVersions":["*"],"resources":["pods/ephemeralcontainers"],"operations":["UPDATE"]}]`
			execAttachRules := `[{"apiGroups":[""],"apiVersions":["*"],"resources":["pods/exec","pods/attach"],"operations":["CONNECT"]}]`
			checkVWC(f, 4, mainRules, execAttachRules, systemNamespacesRules, systemNamespacesRules)

			vw := f.KubernetesGlobalResource("ValidatingWebhookConfiguration", "d8-admission-policy-engine-config")
			systemNamespacesExpr := `has(request.namespace) && (request.namespace.startsWith("d8-") || request.namespace.startsWith("kube-"))`

			// The main webhook must leave the system namespaces to the two below it: those named
			// `d8-*` or `kube-*` by the match condition, and one the platform labels as its own
			// whatever it is called by the namespace selector.
			Expect(vw.Field("webhooks.0.namespaceSelector.matchExpressions").String()).To(MatchJSON(
				`[{"key":"heritage","operator":"NotIn","values":["deckhouse"]}]`))
			Expect(vw.Field("webhooks.0.matchConditions.0.expression").String()).To(Equal("!(" + systemNamespacesExpr + ")"))
			Expect(vw.Field("webhooks.0.failurePolicy").String()).To(Equal("Fail"))

			// Exec and attach in the same namespaces go through a webhook of their own, routed
			// exactly as the main one and failing closed as well.
			Expect(vw.Field("webhooks.1.name").String()).To(Equal("exec-attach.admission-policy-engine.deckhouse.io"))
			Expect(vw.Field("webhooks.1.namespaceSelector").String()).To(MatchJSON(vw.Field("webhooks.0.namespaceSelector").String()))
			Expect(vw.Field("webhooks.1.matchConditions").String()).To(MatchJSON(vw.Field("webhooks.0.matchConditions").String()))
			Expect(vw.Field("webhooks.1.failurePolicy").String()).To(Equal("Fail"))
			Expect(vw.Field("webhooks.1.timeoutSeconds").Int()).To(Equal(vw.Field("webhooks.0.timeoutSeconds").Int()))
			Expect(vw.Field("webhooks.1.objectSelector").Exists()).To(BeFalse())

			Expect(vw.Field("webhooks.2.name").String()).To(Equal("system-namespaces.admission-policy-engine.deckhouse.io"))
			Expect(vw.Field("webhooks.2.matchConditions.0.expression").String()).To(Equal(systemNamespacesExpr))
			// The enforce webhook routes by the opt-in label alone, with no name condition, so a
			// namespace a module opted in reaches Gatekeeper even if it is not named `d8-*`. It does
			// carry the namespaced-only condition: a namespaceSelector never keeps a cluster-scoped
			// object out, and the main webhook already validates those.
			Expect(vw.Field("webhooks.3.name").String()).To(Equal("system-namespaces-enforce.admission-policy-engine.deckhouse.io"))
			Expect(vw.Field("webhooks.3.matchConditions.0.expression").String()).To(Equal("has(request.namespace)"))
			Expect(vw.Field("webhooks.3.matchConditions.1.name").String()).To(Equal("exclude-virtualization"))

			// Neither system-namespace webhook may block a workload while Gatekeeper is unavailable,
			// nor hold up a pod create for long while Gatekeeper is running but hung.
			Expect(vw.Field("webhooks.2.failurePolicy").String()).To(Equal("Ignore"))
			Expect(vw.Field("webhooks.3.failurePolicy").String()).To(Equal("Ignore"))
			Expect(vw.Field("webhooks.2.timeoutSeconds").Int()).To(BeNumerically("<=", 5))
			Expect(vw.Field("webhooks.3.timeoutSeconds").Int()).To(BeNumerically("<=", 5))

			// Both select on the label VALUE, exactly as the constraints they serve do, so a
			// namespace labeled with anything but "true" cannot fall between them.
			Expect(vw.Field("webhooks.2.namespaceSelector.matchExpressions").String()).To(MatchJSON(
				`[{"key":"security.deckhouse.io/enable-security-policy-check","operator":"NotIn","values":["true"]}]`))
			Expect(vw.Field("webhooks.3.namespaceSelector.matchExpressions").String()).To(MatchJSON(
				`[{"key":"security.deckhouse.io/enable-security-policy-check","operator":"In","values":["true"]}]`))
		})

		It("Routes exec and attach only through webhooks without an objectSelector", func() {
			// The object of an exec or attach request cannot have labels, and the API server skips a
			// webhook with a non-empty objectSelector for such an object. A selector on any webhook
			// that routes exec or attach silently disables every policy against them.
			vw := f.KubernetesGlobalResource("ValidatingWebhookConfiguration", "d8-admission-policy-engine-config")
			execWebhooks := []string{}
			for _, webhook := range vw.Field("webhooks").Array() {
				for _, rule := range webhook.Get("rules").Array() {
					if !strings.Contains(rule.Get("resources").String(), "pods/exec") {
						continue
					}
					name := webhook.Get("name").String()
					execWebhooks = append(execWebhooks, name)
					Expect(webhook.Get("objectSelector.matchExpressions").Array()).To(BeEmpty(), name)
					Expect(webhook.Get("objectSelector.matchLabels").Map()).To(BeEmpty(), name)
					break
				}
			}
			Expect(execWebhooks).To(Equal([]string{
				"exec-attach.admission-policy-engine.deckhouse.io",
			}))
		})

		It("Excludes only the Job controller cleanup of the tracking finalizer in system namespaces", func() {
			config := f.KubernetesGlobalResource("ValidatingWebhookConfiguration", "d8-admission-policy-engine-config")
			env, err := cel.NewEnv(cel.OptionalTypes(),
				cel.Variable("request", cel.DynType),
				cel.Variable("object", cel.DynType),
				cel.Variable("oldObject", cel.DynType))
			Expect(err).ShouldNot(HaveOccurred())

			pod := func(finalizers ...string) map[string]interface{} {
				metadata := map[string]interface{}{}
				if len(finalizers) > 0 {
					metadata["finalizers"] = finalizers
				}
				return map[string]interface{}{
					"metadata": metadata,
					"spec": map[string]interface{}{"containers": []interface{}{
						map[string]interface{}{"name": "worker", "image": "example.invalid/worker:v1"},
					}},
				}
			}
			const jobTracking = "batch.kubernetes.io/job-tracking"
			const jobController = "system:serviceaccount:kube-system:job-controller"
			const extraFinalizer = "example.invalid/cleanup"
			type cleanupCase struct {
				scenario, namespace, user, operation, subResource string
				oldPod, newPod                                    map[string]interface{}
				validate                                          bool
			}
			cases := []cleanupCase{
				{"job controller removes the tracking finalizer", "d8-example", jobController, "UPDATE", "", pod(jobTracking), pod(), false},
				{"controller manager preserves unrelated finalizers", "kube-example", "system:kube-controller-manager", "UPDATE", "", pod(jobTracking, extraFinalizer), pod(extraFinalizer), false},
				{"other identities remain subject to admission", "d8-example", "operator", "UPDATE", "", pod(jobTracking), pod(), true},
				{"legacy namespace keeps its previous routing", "platform", jobController, "UPDATE", "", pod(jobTracking), pod(), true},
				{"ephemeral containers remain subject to admission", "d8-example", jobController, "UPDATE", "ephemeralcontainers", pod(jobTracking), pod(), true},
				{"create has no old Pod", "d8-example", jobController, "CREATE", "", nil, pod(), true},
				{"removal of another finalizer is not cleanup", "d8-example", jobController, "UPDATE", "", pod(jobTracking, extraFinalizer), pod(), true},
			}
			changedSpec := pod()
			changedSpec["spec"].(map[string]interface{})["activeDeadlineSeconds"] = int64(30)
			changedLabel := pod()
			changedLabel["metadata"].(map[string]interface{})["labels"] = map[string]interface{}{"security.deckhouse.io/security-policy-exception": "example"}
			cases = append(cases,
				cleanupCase{"Pod spec changes remain subject to admission", "d8-example", jobController, "UPDATE", "", pod(jobTracking), changedSpec, true},
				cleanupCase{"SPE label changes remain subject to admission", "d8-example", jobController, "UPDATE", "", pod(jobTracking), changedLabel, true},
			)

			for _, index := range []int{2, 3} {
				expression := config.Field(fmt.Sprintf(`webhooks.%d.matchConditions.#(name=="validate-except-job-tracking-cleanup").expression`, index)).String()
				Expect(expression).NotTo(BeEmpty())
				ast, issues := env.Compile(expression)
				Expect(issues.Err()).ShouldNot(HaveOccurred())
				program, err := env.Program(ast)
				Expect(err).ShouldNot(HaveOccurred())
				for _, c := range cases {
					request := map[string]interface{}{
						"namespace": c.namespace, "operation": c.operation,
						"resource": map[string]interface{}{"group": "", "resource": "pods"},
						"userInfo": map[string]interface{}{"username": c.user},
					}
					if c.subResource != "" {
						request["subResource"] = c.subResource
					}
					result, _, err := program.Eval(map[string]interface{}{
						"request": request, "object": c.newPod, "oldObject": c.oldPod,
					})
					Expect(err).ShouldNot(HaveOccurred(), c.scenario)
					Expect(result.Value()).To(Equal(c.validate), c.scenario)
				}
			}
		})

		It("Guards every request.namespace reference against a cluster-scoped request", func() {
			// A cluster-scoped AdmissionRequest carries no `namespace` key, and reading it raises
			// `no such key: namespace`. A matchCondition that errors rejects the request under
			// failurePolicy: Fail, so every expression touching request.namespace must test for it
			// first. The webhooks here route cluster-scoped objects: `constraints.gatekeeper.sh`
			// is matched with scope `*`.
			for _, resource := range []string{"ValidatingWebhookConfiguration", "MutatingWebhookConfiguration"} {
				wc := f.KubernetesGlobalResource(resource, "d8-admission-policy-engine-config")
				Expect(wc.Exists()).To(BeTrue(), resource)
				for i, webhook := range wc.Field("webhooks").Array() {
					for j, condition := range webhook.Get("matchConditions").Array() {
						expression := condition.Get("expression").String()
						if !strings.Contains(expression, "request.namespace") {
							continue
						}
						Expect(expression).To(ContainSubstring("has(request.namespace)"),
							fmt.Sprintf("%s webhooks.%d.matchConditions.%d", resource, i, j))
					}
				}
			}
		})

		It("Deletes the resources serving the webhooks only after the webhook configurations", func() {
			// Disabling the module uninstalls the release. A webhook with failurePolicy: Fail that
			// outlives Gatekeeper rejects the deletion of the constraints and roles it intercepts,
			// and the uninstall never finishes. Each dependency must name a configuration that is
			// rendered, otherwise nelm silently drops it.
			for _, res := range []struct{ kind, namespace, name string }{
				{"Namespace", "", nsName},
				{"Deployment", nsName, "gatekeeper-controller-manager"},
				{"Service", nsName, "gatekeeper-webhook-service"},
				{"Secret", nsName, "gatekeeper-webhook-server-cert"},
				{"RoleBinding", nsName, "gatekeeper-manager"},
				{"ClusterRoleBinding", "", "d8:admission-policy-engine:gatekeeper"},
				{"ClusterRoleBinding", "", "d8:admission-policy-engine:admissionregistration"},
			} {
				obj := f.KubernetesResource(res.kind, res.namespace, res.name)
				id := res.kind + "/" + res.name
				Expect(obj.Exists()).To(BeTrue(), id)

				dependsOn := []string{}
				for key, value := range obj.Field("metadata.annotations").Map() {
					if !strings.HasPrefix(key, "werf.io/delete-dependency-") {
						continue
					}
					properties := map[string]string{}
					for _, property := range strings.Split(value.String(), ",") {
						k, v, _ := strings.Cut(property, "=")
						properties[k] = v
					}
					Expect(properties["state"]).To(Equal("absent"), id)
					Expect(properties["external"]).To(Equal("false"), id)
					Expect(f.KubernetesGlobalResource(properties["kind"], properties["name"]).Exists()).To(BeTrue(), id)
					dependsOn = append(dependsOn, properties["kind"])
				}
				Expect(dependsOn).To(ConsistOf("ValidatingWebhookConfiguration", "MutatingWebhookConfiguration"), id)
			}
		})

		It("Renders MutatingWebhookConfiguration that skips system namespaces", func() {
			mw := f.KubernetesGlobalResource("MutatingWebhookConfiguration", "d8-admission-policy-engine-config")
			Expect(mw.Exists()).To(BeTrue())
			// By name, and by the label that marked a platform namespace before the names took over.
			Expect(mw.Field("webhooks.0.namespaceSelector.matchExpressions").String()).To(MatchJSON(
				`[{"key":"heritage","operator":"NotIn","values":["deckhouse"]}]`))
			Expect(mw.Field("webhooks.0.matchConditions.0.expression").String()).To(Equal(
				`!(has(request.namespace) && (request.namespace.startsWith("d8-") || request.namespace.startsWith("kube-")))`))
		})

		It("Renders every operation the mutation webhook handles for a rule without operations", func() {
			// A rule without operations comes from a constraint-exporter that predates applyTo operations.
			mw := f.KubernetesGlobalResource("MutatingWebhookConfiguration", "d8-admission-policy-engine-config")
			Expect(mw.Field("webhooks.0.rules").String()).To(MatchJSON(
				`[{"apiGroups":[""],"apiVersions":["*"],"operations":["CREATE","UPDATE"],"resources":["pods"]}]`))
		})
	})

	Context("Cluster with mutations limited by applyTo operations", func() {
		BeforeEach(func() {
			f.ValuesSet("admissionPolicyEngine.internal.bootstrapped", true)
			f.ValuesSetFromYaml("admissionPolicyEngine.internal.trackedConstraintResources", `[]`)
			f.ValuesSetFromYaml("admissionPolicyEngine.internal.trackedMutateResources",
				`[{"apiGroups":[""],"resources":["pods"],"operations":["CREATE"]},{"apiGroups":["apps"],"resources":["deployments"],"operations":["CREATE","UPDATE"]}]`)
			f.HelmRender()
		})

		It("Renders the operations constraint-exporter derived from the mutations", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			mw := f.KubernetesGlobalResource("MutatingWebhookConfiguration", "d8-admission-policy-engine-config")
			Expect(mw.Field("webhooks.0.rules").String()).To(MatchJSON(
				`[{"apiGroups":[""],"apiVersions":["*"],"operations":["CREATE"],"resources":["pods"]},` +
					`{"apiGroups":["apps"],"apiVersions":["*"],"operations":["CREATE","UPDATE"],"resources":["deployments"]}]`))
		})
	})

	Context("Cluster with mutation rules written by the previous constraint-exporter", func() {
		BeforeEach(func() {
			f.ValuesSet("admissionPolicyEngine.internal.bootstrapped", true)
			f.ValuesSetFromYaml("admissionPolicyEngine.internal.trackedConstraintResources", `[]`)
			// The previous exporter wrote CONNECT for a mutation matching PodExecOptions.
			f.ValuesSetFromYaml("admissionPolicyEngine.internal.trackedMutateResources",
				`[{"apiGroups":[""],"resources":["pods","pods/attach","pods/exec"],"operations":["CONNECT"]},{"apiGroups":["apps"],"resources":["deployments"],"operations":["CONNECT","UPDATE"]}]`)
			f.HelmRender()
		})

		It("Keeps only the operations the mutation webhook handles", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
			mw := f.KubernetesGlobalResource("MutatingWebhookConfiguration", "d8-admission-policy-engine-config")
			Expect(mw.Field("webhooks.0.rules").String()).To(MatchJSON(
				`[{"apiGroups":[""],"apiVersions":["*"],"operations":["CREATE","UPDATE"],"resources":["pods","pods/attach","pods/exec"]},` +
					`{"apiGroups":["apps"],"apiVersions":["*"],"operations":["UPDATE"],"resources":["deployments"]}]`))
		})
	})

	Context("Cluster running a dev build", func() {
		BeforeEach(func() {
			f.ValuesSet("global.deckhouseVersion", "dev")
			f.ValuesSet("admissionPolicyEngine.internal.bootstrapped", true)
			f.ValuesSetFromYaml("admissionPolicyEngine.internal.trackedConstraintResources", `[{"apiGroups":[""],"resources":["pods"]}]`)
			f.HelmRender()
		})

		AfterEach(func() {
			f.ValuesSet("global.deckhouseVersion", "test")
		})

		It("Renders the same webhooks as any other build", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())

			// The exec webhook for heritage pods was the one a dev build left out. It moved to the
			// deckhouse module, and nothing here depends on the version any more.
			vw := f.KubernetesGlobalResource("ValidatingWebhookConfiguration", "d8-admission-policy-engine-config")
			Expect(vw.Exists()).To(BeTrue())
			names := []string{}
			for _, webhook := range vw.Field("webhooks").Array() {
				names = append(names, webhook.Get("name").String())
			}
			Expect(names).To(Equal([]string{
				"admission-policy-engine.deckhouse.io",
				"exec-attach.admission-policy-engine.deckhouse.io",
				"system-namespaces.admission-policy-engine.deckhouse.io",
				"system-namespaces-enforce.admission-policy-engine.deckhouse.io",
			}))
		})
	})

	Context("Cluster with operator-trivy module enabled", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global.enabledModules", `["vertical-pod-autoscaler", "prometheus", "operator-prometheus", "operator-trivy"]`)
			f.ValuesSet("admissionPolicyEngine.internal.bootstrapped", true)
			f.ValuesSetFromYaml("admissionPolicyEngine.internal.trackedConstraintResources", `[{"apiGroups":[""],"resources":["pods"]}]`)
			f.HelmRender()
		})

		It("Should render without errors when operator-trivy is enabled but denyVulnerableImages is not configured", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
		})
	})

	Context("Cluster with operator-trivy module and denyVulnerableImages enabled via operatorTrivy values", func() {
		BeforeEach(func() {
			f.ValuesSetFromYaml("global.enabledModules", `["vertical-pod-autoscaler", "prometheus", "operator-prometheus", "operator-trivy"]`)
			f.ValuesSet("admissionPolicyEngine.internal.bootstrapped", true)
			f.ValuesSetFromYaml("admissionPolicyEngine.internal.trackedConstraintResources", `[{"apiGroups":[""],"resources":["pods"]}]`)
			f.ValuesSet("operatorTrivy.denyVulnerableImages.enabled", true)
			f.HelmRender()
		})

		It("Should render without errors when operatorTrivy.denyVulnerableImages.enabled is true", func() {
			Expect(f.RenderError).ShouldNot(HaveOccurred())
		})
	})

	Context("Cluster with deckhouse on master node and ratify-provider", func() {
		Context("Enables signature verification", func() {
			BeforeEach(func() {
				f.ValuesSetFromYaml("admissionPolicyEngine.internal", `{ "bootstrapped": true, "podSecurityStandards": {"enforcementActions": ["deny"]}, "securityPolicies": [{"metadata": {"name": "foo"}, "spec": {"match": {"labelSelector": {}}, "policies": {"verifyImageSignatures": [{"dockerCfg": "zxc=", "reference": "ghcr.io/*", "publicKeys": ["someKey1"]}]}}}], "ratify": {"webhook": {"ca": "ca", "crt": "crt", "key": "key"}, "imageReferences": [{"reference": "ghcr.io/*", "publicKeys": ["someKey1"]}]}, "trackedConstraintResources": [{"apiGroups": [], "resources": ["pod"]}], "webhook": {"ca": "ca", "crt": "crt", "key": "key"}, "trackedMutateResources": []}`)
				f.HelmRender()
			})

			It("Everything must render properly", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())
			})

			It("Creates ratify", func() {
				rd := f.KubernetesResource("Deployment", nsName, "ratify")
				Expect(rd.Exists()).To(BeTrue())
				rs := f.KubernetesResource("Service", nsName, "ratify")
				Expect(rs.Exists()).To(BeTrue())
			})

			It("Registry secret stores data from values", func() {
				ratifyRegSecret := f.KubernetesResource("Secret", nsName, "ratify-dockercfg-0")
				Expect(ratifyRegSecret.Exists()).To(BeTrue())
				Expect(ratifyRegSecret.Field(`data.\.dockerconfigjson`).String()).To(Equal("zxc="))
			})

			It("Passes the TTL from the module configuration to the k8Secrets auth provider", func() {
				store := f.KubernetesGlobalResource("Store", "oras")
				Expect(store.Exists()).To(BeTrue())
				Expect(store.Field("spec.parameters.authProvider.name").String()).To(Equal("k8Secrets"))
				Expect(store.Field("spec.parameters.authProvider.secretTimeout").Int()).To(Equal(int64(300)))
			})
		})

		Context("Sets the registry credentials cache TTL", func() {
			BeforeEach(func() {
				f.ValuesSetFromYaml("admissionPolicyEngine.internal", `{ "bootstrapped": true, "podSecurityStandards": {"enforcementActions": ["deny"]}, "securityPolicies": [{"metadata": {"name": "foo"}, "spec": {"match": {"labelSelector": {}}, "policies": {"verifyImageSignatures": [{"dockerCfg": "zxc=", "reference": "ghcr.io/*", "publicKeys": ["someKey1"]}]}}}], "ratify": {"webhook": {"ca": "ca", "crt": "crt", "key": "key"}, "imageReferences": [{"reference": "ghcr.io/*", "publicKeys": ["someKey1"]}]}, "trackedConstraintResources": [{"apiGroups": [], "resources": ["pod"]}], "webhook": {"ca": "ca", "crt": "crt", "key": "key"}, "trackedMutateResources": []}`)
				f.ValuesSet("admissionPolicyEngine.imageSignatureVerification.registryCredentialsCacheTTLSeconds", 3600)
				f.HelmRender()
			})

			It("Passes the TTL to the k8Secrets auth provider", func() {
				Expect(f.RenderError).ShouldNot(HaveOccurred())
				store := f.KubernetesGlobalResource("Store", "oras")
				Expect(store.Field("spec.parameters.authProvider.secretTimeout").Int()).To(Equal(int64(3600)))
			})
		})
	})
})
