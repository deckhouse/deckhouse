/*
Copyright 2021 Flant JSC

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
	"encoding/base64"
	"fmt"
	"os"

	"github.com/flant/kube-client/manifest/releaseutil"
	. "github.com/onsi/gomega"
	"helm.sh/helm/v3/pkg/chart/loader"
	"sigs.k8s.io/yaml"

	"github.com/deckhouse/deckhouse/modules/040-node-manager/hooks/core"
	libhelm "github.com/deckhouse/deckhouse/testing/library/helm"
	"github.com/deckhouse/deckhouse/testing/library/object_store"
)

func getDecodedSecretValue(s *object_store.KubeObject, path string) string {
	fullPath := fmt.Sprintf("data.%s", path)
	return decodeK8sObjField(s, fullPath)
}

func decodeK8sObjField(o *object_store.KubeObject, fullPath string) string {
	encodedVal := o.Field(fullPath).String()

	decodedArray, err := base64.StdEncoding.DecodeString(encodedVal)

	decodedVal := ""
	if err == nil {
		decodedVal = string(decodedArray)
	}

	return decodedVal
}

// assertKeepPolicyCovers binds Secret names the chart renders to the shapes
// set_keep_policy_on_capi_resources selects Secrets by. helm stopped rendering the
// bootstrap Secrets themselves, so the covered names now come from the Role that
// grants a bootstrapping node access to them; either way the names are read off a
// render, so a naming formula that moved fails here instead of silently losing the
// annotation and being pruned during the handover.
func assertKeepPolicyCovers(taken, untouched []string) {
	for _, name := range taken {
		Expect(name).NotTo(BeEmpty())
		Expect(core.IsBootstrapSecretName(name)).To(BeTrue(),
			"keep policy must cover the rendered secret %s", name)
	}
	for _, name := range untouched {
		Expect(name).NotTo(BeEmpty())
		Expect(core.IsBootstrapSecretName(name)).To(BeFalse(),
			"keep policy must leave the rendered secret %s alone", name)
	}
}

// renderedNames reads metadata.name off rendered objects, so an assertion about a
// name cannot pass against a literal the test itself wrote.
func renderedNames(objs ...object_store.KubeObject) []string {
	names := make([]string, 0, len(objs))
	for _, obj := range objs {
		names = append(names, obj.Field("metadata.name").String())
	}
	return names
}

// renderPrometheusRules renders the module chart and returns the PrometheusRules from
// templates/monitoring.yaml by name. A non-empty monitoringTemplate replaces that file first, the
// way an edition build overlays it; it is the only edition file that renders PrometheusRules.
func renderPrometheusRules(modulePath, values, monitoringTemplate string) map[string]interface{} {
	const monitoringTemplateName = "templates/monitoring.yaml"

	chart, err := loader.Load(modulePath)
	Expect(err).ShouldNot(HaveOccurred())

	if monitoringTemplate != "" {
		data, err := os.ReadFile(monitoringTemplate)
		Expect(err).ShouldNot(HaveOccurred())

		replaced := false
		for _, template := range chart.Templates {
			if template.Name == monitoringTemplateName {
				template.Data = data
				replaced = true
			}
		}
		Expect(replaced).To(BeTrue(), "the chart has no %s", monitoringTemplateName)
	}

	files, err := libhelm.Renderer{}.RenderChart(chart, values)
	Expect(err).ShouldNot(HaveOccurred())

	rules := map[string]interface{}{}
	for _, manifest := range releaseutil.SplitManifests(files[chart.Name()+"/"+monitoringTemplateName]) {
		var object struct {
			Kind     string `json:"kind"`
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
			Spec interface{} `json:"spec"`
		}
		Expect(yaml.Unmarshal([]byte(manifest), &object)).To(Succeed())
		if object.Kind == "PrometheusRule" {
			rules[object.Metadata.Name] = object.Spec
		}
	}

	return rules
}
