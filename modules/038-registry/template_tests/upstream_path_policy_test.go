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
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/google/cel-go/cel"
	"github.com/google/cel-go/common/types"
	"github.com/google/cel-go/common/types/ref"
	"gopkg.in/yaml.v3"
	"k8s.io/apimachinery/pkg/util/version"
	"k8s.io/apiserver/pkg/cel/environment"
)

// pathPolicy is the ValidatingAdmissionPolicy of templates/moduleconfig-validation.yaml, compiled with
// the CEL libraries of the API server.
type pathPolicy struct {
	conditions  []cel.Program
	variables   map[string]cel.Program
	order       []string
	validations []cel.Program
}

func loadPathPolicy(t *testing.T) pathPolicy {
	t.Helper()

	content, err := os.ReadFile("../templates/moduleconfig-validation.yaml")
	if err != nil {
		t.Fatalf("reading the policy: %v", err)
	}

	type expression struct {
		Name       string `yaml:"name"`
		Expression string `yaml:"expression"`
	}
	var document struct {
		Kind string `yaml:"kind"`
		Spec struct {
			FailurePolicy   string       `yaml:"failurePolicy"`
			MatchConditions []expression `yaml:"matchConditions"`
			Variables       []expression `yaml:"variables"`
			Validations     []expression `yaml:"validations"`
		} `yaml:"spec"`
	}
	helmAction := regexp.MustCompile(`{{.*?}}`)
	helmComment := regexp.MustCompile(`(?s){{-?\s*/\*.*?\*/\s*-?}}`)
	for _, chunk := range strings.Split(helmComment.ReplaceAllString(string(content), ""), "\n---") {
		var kept []string
		for _, line := range strings.Split(chunk, "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "{{") && strings.HasSuffix(trimmed, "}}") {
				continue
			}
			kept = append(kept, helmAction.ReplaceAllString(line, "helm-value"))
		}
		var candidate = document
		if err := yaml.Unmarshal([]byte(strings.Join(kept, "\n")), &candidate); err != nil {
			t.Fatalf("parsing the policy: %v", err)
		}
		if candidate.Kind == "ValidatingAdmissionPolicy" {
			document = candidate
		}
	}
	if document.Kind == "" {
		t.Fatal("no ValidatingAdmissionPolicy in the template")
	}
	if document.Spec.FailurePolicy != "Fail" {
		t.Fatalf("failurePolicy is %q: a policy that fails open lets the configuration through", document.Spec.FailurePolicy)
	}

	envSet, err := environment.MustBaseEnvSet(version.MajorMinor(1, 32)).Extend(environment.VersionedOptions{
		IntroducedVersion: version.MajorMinor(1, 0),
		EnvOptions: []cel.EnvOption{
			cel.Variable("object", cel.DynType),
			cel.Variable("oldObject", cel.DynType),
			cel.Variable("request", cel.DynType),
			cel.Variable("variables", cel.MapType(cel.StringType, cel.DynType)),
		},
	})
	if err != nil {
		t.Fatalf("extending the CEL environment: %v", err)
	}
	env, err := envSet.Env(environment.NewExpressions)
	if err != nil {
		t.Fatalf("building the CEL environment: %v", err)
	}
	compile := func(name, source string) cel.Program {
		ast, issues := env.Compile(source)
		if issues != nil && issues.Err() != nil {
			t.Fatalf("compiling %s: %v", name, issues.Err())
		}
		program, err := env.Program(ast)
		if err != nil {
			t.Fatalf("instantiating %s: %v", name, err)
		}
		return program
	}

	policy := pathPolicy{variables: map[string]cel.Program{}}
	for _, condition := range document.Spec.MatchConditions {
		policy.conditions = append(policy.conditions, compile(condition.Name, condition.Expression))
	}
	for _, variable := range document.Spec.Variables {
		policy.variables[variable.Name] = compile(variable.Name, variable.Expression)
		policy.order = append(policy.order, variable.Name)
	}
	for i, validation := range document.Spec.Validations {
		policy.validations = append(policy.validations, compile("validation "+string(rune('0'+i)), validation.Expression))
	}
	return policy
}

// admits answers whether the policy lets the write through.
func (p pathPolicy) admits(t *testing.T, operation string, oldObject, object map[string]any) bool {
	t.Helper()

	value := func(o map[string]any) ref.Val {
		if o == nil {
			return types.NullValue
		}
		return types.DefaultTypeAdapter.NativeToValue(o)
	}
	variables := map[string]any{}
	activation := map[string]any{
		"request":   map[string]any{"operation": operation},
		"object":    value(object),
		"oldObject": value(oldObject),
		"variables": variables,
	}

	for _, condition := range p.conditions {
		out, _, err := condition.Eval(activation)
		if err != nil {
			t.Fatalf("a match condition errored: %v", err)
		}
		if out != types.True {
			return true
		}
	}
	for _, name := range p.order {
		out, _, err := p.variables[name].Eval(activation)
		if err != nil {
			t.Fatalf("the %s variable errored: %v", name, err)
		}
		variables[name] = out
	}
	for _, validation := range p.validations {
		out, _, err := validation.Eval(activation)
		if err != nil {
			t.Fatalf("a validation errored: %v", err)
		}
		if out != types.True {
			return false
		}
	}
	return true
}

func registryModuleConfig(name string, settings map[string]any) map[string]any {
	return map[string]any{
		"metadata": map[string]any{"name": name},
		"spec":     map[string]any{"version": 1, "settings": settings},
	}
}

func managedWithUpstream(path string) map[string]any {
	upstream := map[string]any{"host": "registry.example.com"}
	if path != "-" {
		upstream["path"] = path
	}
	return map[string]any{"mode": "Managed", "primary": map[string]any{"upstream": upstream}}
}

// TestTheUpstreamPathPolicy: `mode: Managed` with an upstream and no path is refused when written,
// and a ModuleConfig already stored that way stays editable.
func TestTheUpstreamPathPolicy(t *testing.T) {
	policy := loadPathPolicy(t)

	airGap := map[string]any{"mode": "Managed", "storage": map[string]any{"cache": true}}
	unmanaged := map[string]any{"mode": "Unmanaged"}

	cases := []struct {
		name      string
		operation string
		old, new  map[string]any
		admitted  bool
	}{
		{"created with a path", "CREATE", nil, registryModuleConfig("registry", managedWithUpstream("/deckhouse/ee")), true},
		{"created without a path", "CREATE", nil, registryModuleConfig("registry", managedWithUpstream("-")), false},
		{"created with an empty path", "CREATE", nil, registryModuleConfig("registry", managedWithUpstream("")), false},
		{"created with a path of slashes", "CREATE", nil, registryModuleConfig("registry", managedWithUpstream("/")), false},
		{"created air-gapped, with no upstream", "CREATE", nil, registryModuleConfig("registry", airGap), true},
		{"created Unmanaged", "CREATE", nil, registryModuleConfig("registry", unmanaged), true},
		{
			// The v2 Unmanaged -> Managed case of the review: the path forgotten on the switch.
			"switched from Unmanaged to Managed without a path", "UPDATE",
			registryModuleConfig("registry", unmanaged), registryModuleConfig("registry", managedWithUpstream("-")), false,
		},
		{
			// GitOps putting back a ModuleConfig without the path the module filled in.
			"the path removed again", "UPDATE",
			registryModuleConfig("registry", managedWithUpstream("/deckhouse/ee")),
			registryModuleConfig("registry", managedWithUpstream("-")), false,
		},
		{
			// Stored without a path before this release: editable, and the module's fill passes.
			"a stored ModuleConfig without a path, edited", "UPDATE",
			registryModuleConfig("registry", managedWithUpstream("-")),
			registryModuleConfig("registry", managedWithUpstream("-")), true,
		},
		{
			"a stored ModuleConfig without a path, given one", "UPDATE",
			registryModuleConfig("registry", managedWithUpstream("-")),
			registryModuleConfig("registry", managedWithUpstream("/deckhouse/ee")), true,
		},
		{"another module's ModuleConfig", "CREATE", nil, registryModuleConfig("deckhouse", managedWithUpstream("-")), true},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if got := policy.admits(t, test.operation, test.old, test.new); got != test.admitted {
				t.Fatalf("admitted = %v, want %v", got, test.admitted)
			}
		})
	}
}
