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

// Package testutil holds helpers shared by the tests of several packages. Production code must not
// import it.
package testutil

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chartutil"
	helmengine "helm.sh/helm/v3/pkg/engine"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"
)

// ModuleFile returns the path of a file of the module given relative to the module directory, such as
// templates/cluster-objects-controller/grantable-resources.yaml, found by walking up from the test's
// working directory (its package directory), so the result does not depend on where the calling test
// lives, nor on build flags such as -trimpath.
func ModuleFile(t *testing.T, name string) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if _, err := os.Stat(path); err == nil {
			return path
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("%s not found above the working directory", name)
		}
		dir = parent
	}
}

// shippedTemplates are the module's templates/cluster-objects-controller/grantable-*.yaml, in lexical
// order: grantable-resources.yaml and one file per resource registered apart from it.
func shippedTemplates(t *testing.T) []string {
	t.Helper()
	dir := filepath.Dir(ModuleFile(t, "templates/cluster-objects-controller/grantable-resources.yaml"))
	paths, err := filepath.Glob(filepath.Join(dir, "grantable-*.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) == 0 {
		t.Fatalf("no grantable-*.yaml templates in %s", dir)
	}
	return paths
}

// RenderShipped renders the grant objects the module ships with the real Helm engine -- a stub for the
// lib-helm labels helper and an empty list of enabled modules -- and
// returns the documents of the given kind, decoded strictly, so a misspelt field fails instead of
// decoding to its zero value. The module's own chart is the source of truth instead of a transcript
// of it.
func RenderShipped[T any](t *testing.T, kind string) []*T {
	t.Helper()
	return RenderTemplates[T](t, kind, shippedTemplates(t), map[string]any{"storageFoundationShipsStorageClassGrant": false})
}

// RenderTemplates decodes the requested kind from the module templates using the supplied internal values.
func RenderTemplates[T any](t *testing.T, kind string, paths []string, internal map[string]any) []*T {
	t.Helper()
	values := chartutil.Values{"Values": map[string]any{
		"global":              map[string]any{"enabledModules": []any{}},
		"multitenancyManager": map[string]any{"internal": internal},
	}}
	return renderTemplates[T](t, kind, paths, "multitenancy-manager", values)
}

// RenderCertManager renders the grant registrations with both multitenancy CRDs served.
func RenderCertManager[T any](t *testing.T, kind string) []*T {
	t.Helper()
	path := ModuleFile(t, "101-cert-manager/templates/cluster-resource-grants.yaml")
	values := chartutil.Values{
		"Values": map[string]any{"global": map[string]any{"enabledModules": []any{"multitenancy-manager"}}},
		"Capabilities": &chartutil.Capabilities{APIVersions: chartutil.VersionSet{
			"multitenancy.deckhouse.io/v1alpha1/GrantableClusterResourceDefinition",
			"multitenancy.deckhouse.io/v1alpha1/GrantableClusterResourceReference",
		}},
	}
	return renderTemplates[T](t, kind, []string{path}, "cert-manager", values)
}

func renderTemplates[T any](t *testing.T, kind string, paths []string, module string, values chartutil.Values) []*T {
	t.Helper()
	templates := make([]*chart.File, 0, len(paths)+1)
	templates = append(templates, &chart.File{
		Name: "templates/_helm_lib_stub.tpl",
		Data: []byte(`{{- define "helm_lib_module_labels" }}labels: {module: {{ (index . 0).Chart.Name }}}{{- end }}`),
	})
	names := make([]string, 0, len(paths))
	for _, path := range paths {
		tpl, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		name := "templates/" + filepath.Base(path)
		templates = append(templates, &chart.File{Name: name, Data: tpl})
		names = append(names, name)
	}
	ch := &chart.Chart{
		Metadata:  &chart.Metadata{Name: module, Version: "0.0.0", APIVersion: chart.APIVersionV2},
		Templates: templates,
	}
	rendered, err := helmengine.Render(ch, values)
	if err != nil {
		t.Fatal(err)
	}
	docs := make([]string, 0, len(names))
	for _, name := range names {
		out, ok := rendered[module+"/"+name]
		if !ok {
			t.Fatalf("%s is not rendered, rendered files: %v", name, rendered)
		}
		docs = append(docs, strings.Split(out, "\n---")...)
	}
	var objs []*T
	for _, doc := range docs {
		var meta metav1.TypeMeta
		if err := yaml.Unmarshal([]byte(doc), &meta); err != nil {
			t.Fatalf("document %s: %v", doc, err)
		}
		if meta.Kind != kind {
			continue
		}
		obj := new(T)
		if err := yaml.UnmarshalStrict([]byte(doc), obj); err != nil {
			t.Fatalf("document %s: %v", doc, err)
		}
		objs = append(objs, obj)
	}
	return objs
}
