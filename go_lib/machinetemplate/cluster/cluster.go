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

// Package cluster renders the infrastructure cluster object and the credentials Secret a cloud
// provider module ships in its capi/ directory. Like the machine template contract next to it,
// these files are provider-owned templates that node-controller executes over a fixed context.
package cluster

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"text/template"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	k8syaml "k8s.io/apimachinery/pkg/util/yaml"
	sigsyaml "sigs.k8s.io/yaml"

	"github.com/deckhouse/deckhouse/go_lib/machinetemplate"
)

const (
	// Namespace is where the rendered cluster objects live.
	Namespace = "d8-cloud-instance-manager"
	// CredentialsSecretName is the Secret every infrastructure cluster object refers to.
	CredentialsSecretName = "capi-user-credentials"

	contractVersion = "v1"
)

// Ref is what the provider registration declares its cluster contract must render.
type Ref struct {
	Name       string
	Kind       string
	APIVersion string
}

// Endpoint is one control plane endpoint of the cluster being rendered.
type Endpoint struct {
	Host string
	Port int
}

// Data is the root context the cluster and credentials contracts render from.
type Data struct {
	Provider map[string]any
	Cluster  machinetemplate.ClusterFacts

	Prefix       string
	ControlPlane []Endpoint
}

// Cluster is a parsed cluster.yaml contract.
type Cluster struct {
	parsed *template.Template
	ref    Ref
}

// ParseCluster parses a cluster.yaml contract that must render the object ref describes.
func ParseCluster(data []byte, ref Ref) (*Cluster, error) {
	parsed, err := parseEnvelope("cluster.yaml", data)
	if err != nil {
		return nil, err
	}
	return &Cluster{parsed: parsed, ref: ref}, nil
}

func (c *Cluster) context(data Data) map[string]any {
	context := map[string]any{
		"provider": data.Provider,
		"cluster":  data.Cluster.ToMap(),
		"prefix":   data.Prefix,
	}
	if len(data.ControlPlane) > 0 {
		endpoints := make([]map[string]any, 0, len(data.ControlPlane))
		for _, endpoint := range data.ControlPlane {
			endpoints = append(endpoints, map[string]any{"host": endpoint.Host, "port": endpoint.Port})
		}
		context["controlPlane"] = map[string]any{"endpoints": endpoints}
	}
	return context
}

// Render executes the contract and checks the result against the registration.
func (c *Cluster) Render(data Data) (*unstructured.Unstructured, error) {
	rendered, err := machinetemplate.ExecuteSandboxed(c.parsed, c.context(data))
	if err != nil {
		return nil, err
	}
	object, err := DecodeExactlyOne("cluster.yaml", rendered)
	if err != nil {
		return nil, err
	}
	if object.GetAPIVersion() != c.ref.APIVersion || object.GetKind() != c.ref.Kind {
		return nil, fmt.Errorf(
			"cluster.yaml renders %s/%s, registration declares %s/%s",
			object.GetAPIVersion(), object.GetKind(), c.ref.APIVersion, c.ref.Kind,
		)
	}
	if object.GetName() != c.ref.Name {
		return nil, fmt.Errorf("cluster.yaml renders %s named %q, registration declares %q", c.ref.Kind, object.GetName(), c.ref.Name)
	}
	return object, nil
}

// Credentials is a parsed credentials.yaml contract.
type Credentials struct {
	parsed *template.Template
}

// ParseCredentials parses a credentials.yaml contract. The contract sees the provider values and
// the cluster facts only, so credentials never depend on the node group being rendered.
func ParseCredentials(data []byte) (*Credentials, error) {
	parsed, err := parseEnvelope("credentials.yaml", data)
	if err != nil {
		return nil, err
	}
	return &Credentials{parsed: parsed}, nil
}

// Render executes the contract and checks the result is the credentials Secret.
func (c *Credentials) Render(data Data) (*corev1.Secret, error) {
	context := map[string]any{
		"provider": data.Provider,
		"cluster":  data.Cluster.ToMap(),
	}
	rendered, err := machinetemplate.ExecuteSandboxed(c.parsed, context)
	if err != nil {
		return nil, err
	}
	object, err := DecodeExactlyOne("credentials.yaml", rendered)
	if err != nil {
		return nil, err
	}
	if object.GetAPIVersion() != "v1" || object.GetKind() != "Secret" {
		return nil, fmt.Errorf("credentials.yaml renders %s/%s, want v1/Secret", object.GetAPIVersion(), object.GetKind())
	}
	if object.GetName() != CredentialsSecretName {
		return nil, fmt.Errorf(
			"credentials.yaml renders Secret %q, contract requires %q",
			object.GetName(), CredentialsSecretName,
		)
	}

	secret := &corev1.Secret{}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(object.Object, secret); err != nil {
		return nil, fmt.Errorf("decode credentials Secret: %w", err)
	}
	return secret, nil
}

type envelope struct {
	Version  string `json:"version"`
	Template string `json:"template"`
}

func parseEnvelope(name string, data []byte) (*template.Template, error) {
	parsed := envelope{}
	if err := sigsyaml.UnmarshalStrict(data, &parsed); err != nil {
		return nil, fmt.Errorf("parse %s contract: %w", name, err)
	}
	if parsed.Version != contractVersion {
		return nil, fmt.Errorf("unsupported %s contract version %q, want %q", name, parsed.Version, contractVersion)
	}
	if strings.TrimSpace(parsed.Template) == "" {
		return nil, fmt.Errorf("%s contract has an empty template", name)
	}
	return machinetemplate.ParseSandboxed(name, parsed.Template)
}

// DecodeExactlyOne decodes the single object a contract rendered and puts it into the namespace the
// cluster objects live in.
func DecodeExactlyOne(name string, data []byte) (*unstructured.Unstructured, error) {
	decoder := k8syaml.NewYAMLOrJSONDecoder(bytes.NewReader(data), 4096)
	var result *unstructured.Unstructured

	for {
		raw := map[string]any{}
		err := decoder.Decode(&raw)
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("decode %s output: %w", name, err)
		}
		if len(raw) == 0 {
			continue
		}
		if result != nil {
			return nil, fmt.Errorf("%s rendered more than one object", name)
		}
		result = &unstructured.Unstructured{Object: raw}
	}

	if result == nil {
		return nil, fmt.Errorf("%s rendered no object", name)
	}
	if result.GetAPIVersion() == "" || result.GetKind() == "" || result.GetName() == "" {
		return nil, fmt.Errorf("%s output has no apiVersion, kind or metadata.name", name)
	}
	switch result.GetNamespace() {
	case "":
		result.SetNamespace(Namespace)
	case Namespace:
	default:
		return nil, fmt.Errorf("%s output must be in namespace %s, got %s", name, Namespace, result.GetNamespace())
	}

	return result, nil
}
