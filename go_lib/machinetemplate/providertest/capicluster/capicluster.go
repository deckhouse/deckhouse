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

// Package capicluster checks the infrastructure cluster object and the credentials Secret a provider
// module ships in capi/cluster.yaml and capi/credentials.yaml.
//
// What the objects must have been before cluster rendering moved out of the node-manager Helm chart
// is the migration package's question; this one only asks whether the contract renders and states
// the same object the registration declares.
package capicluster

import (
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/deckhouse/deckhouse/go_lib/machinetemplate"
	"github.com/deckhouse/deckhouse/go_lib/machinetemplate/cluster"

	"github.com/deckhouse/deckhouse/go_lib/machinetemplate/providertest/fixture"
)

// Suite describes how a provider module renders its infrastructure cluster object.
type Suite struct {
	Module fixture.Module

	// Ref is what the provider registration declares the cluster contract renders.
	Ref cluster.Ref

	// ClusterName is the cluster object name. Defaults to the provider.
	ClusterName string

	// Prefix is the cluster prefix passed to the contract. Optional.
	Prefix string

	// ControlPlane is the control plane the contract renders from. Defaults to a single endpoint.
	ControlPlane []cluster.Endpoint

	// ProviderConfig is the provider's subtree of the cloud-provider Secret.
	ProviderConfig map[string]any
}

// Run checks the cluster contract and, when the module ships one, the credentials contract.
func Run(t *testing.T, s Suite) {
	t.Helper()

	t.Run(s.Module.Provider, func(t *testing.T) {
		t.Run("cluster-renders", s.checkClusterRenders)
		t.Run("credentials-render", s.checkCredentialsRender)
	})
}

// checkClusterRenders renders capi/cluster.yaml. The contract refuses an object whose kind,
// apiVersion, name or namespace differ from the registration, so a clean render is the check.
func (s Suite) checkClusterRenders(t *testing.T) {
	t.Helper()

	object := s.Render(t, s.ProviderConfig)

	ref := s.ClusterRef()
	require.Equal(t, ref.Kind, object.GetKind())
	require.Equal(t, ref.APIVersion, object.GetAPIVersion())
	require.Equal(t, ref.Name, object.GetName())
	require.Equal(t, cluster.Namespace, object.GetNamespace())
}

// checkCredentialsRender renders capi/credentials.yaml when the module ships one.
func (s Suite) checkCredentialsRender(t *testing.T) {
	t.Helper()

	raw, found := s.Module.TryRead(t, "capi", "credentials.yaml")
	if !found {
		t.Logf("%s ships no capi/credentials.yaml, nothing to render", s.Module.Provider)
		return
	}

	contract, err := cluster.ParseCredentials(raw)
	require.NoError(t, err)
	secret, err := contract.Render(s.RenderData(s.ProviderConfig))
	require.NoError(t, err)
	require.Equal(t, cluster.CredentialsSecretName, secret.Name)
}

// Render executes the module's cluster contract over the suite data with another provider config.
func (s Suite) Render(t *testing.T, providerConfig map[string]any) *unstructured.Unstructured {
	t.Helper()

	return s.RenderWith(t, s.RenderData(providerConfig))
}

// RenderWith executes the module's cluster contract over the data exactly as given. An edge-case
// test that needs its own cluster facts, prefix or no control plane at all uses it.
func (s Suite) RenderWith(t *testing.T, data cluster.Data) *unstructured.Unstructured {
	t.Helper()

	raw := s.Module.Read(t, "capi", "cluster.yaml")
	contract, err := cluster.ParseCluster(raw, s.ClusterRef())
	require.NoError(t, err)
	object, err := contract.Render(data)
	require.NoError(t, err)
	return object
}

// ClusterRef is the Ref with its name defaulted.
func (s Suite) ClusterRef() cluster.Ref {
	ref := s.Ref
	if ref.Name == "" {
		ref.Name = s.ClusterObjectName()
	}
	return ref
}

// ClusterObjectName is the cluster object name the suite renders under.
func (s Suite) ClusterObjectName() string {
	if s.ClusterName != "" {
		return s.ClusterName
	}
	return s.Module.Provider
}

// ControlPlaneEndpoints is the control plane the suite renders from.
func (s Suite) ControlPlaneEndpoints() []cluster.Endpoint {
	if len(s.ControlPlane) > 0 {
		return s.ControlPlane
	}
	return []cluster.Endpoint{{Host: "192.0.2.10", Port: 6443}}
}

// RenderData is the data the contracts render over, for a given provider config.
func (s Suite) RenderData(providerConfig map[string]any) cluster.Data {
	return cluster.Data{
		Provider:     providerConfig,
		Cluster:      machinetemplate.ClusterFacts{Name: s.ClusterObjectName(), Namespace: cluster.Namespace},
		Prefix:       s.Prefix,
		ControlPlane: s.ControlPlaneEndpoints(),
	}
}
