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

// Package capitemplate checks the CAPI machine-template contract a provider module ships in
// capi/template.yaml.
//
// A provider module points a small test at its own directory:
//
//	func TestCAPITemplate(t *testing.T) {
//		capitemplate.Run(t, capitemplate.Suite{
//			Module: fixture.Module{Provider: "yandex"},
//			Data:   fixture.Data{ProviderConfig: ..., InstanceClass: ...},
//		})
//	}
//
// Nothing here names a provider and nothing here knows the legacy v1 renderers: parity with them is
// the migration package. Edge cases of one provider stay in that provider's own tests, written on
// the same Suite through Contract and Render.
package capitemplate

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/deckhouse/deckhouse/go_lib/machinetemplate"

	"github.com/deckhouse/deckhouse/go_lib/machinetemplate/providertest/crdschema"
	"github.com/deckhouse/deckhouse/go_lib/machinetemplate/providertest/fixture"
)

// Suite is one provider module's CAPI machine-template tests.
//
// The paths default to the layout every provider module already has, so a provider whose files sit
// where they always have sets Module and Data only.
type Suite struct {
	Module fixture.Module
	Data   fixture.Data

	// ContractPath overrides capi/template.yaml.
	ContractPath string
	// CRDPath overrides the InstanceClass CRD, which is looked up in crds/ and candi/openapi/.
	CRDPath string
	// RegistrationPath overrides templates/registration.yaml.
	RegistrationPath string

	// NotInMachineTemplate names the InstanceClass fields that no MachineTemplate renders, with the
	// reason as the value: master- and etcd-only settings, cluster-wide placement, fields the CRD
	// keeps for compatibility. Together with rolloutFields it has to account for every field of the
	// provider CRD — a field nobody classifies fails the suite instead of passing as an inert one.
	NotInMachineTemplate map[string]string
	// RolloutWithoutRenderChange names the rollout fields whose change recreates the machines
	// without touching the rendered MachineTemplate, with the reason as the value — vsphere
	// datastore and resourcePool, which select a DeploymentZone through a hook. Every other rollout
	// field must change the object: otherwise the recreation replaces healthy machines with
	// identical ones.
	RolloutWithoutRenderChange map[string]string
}

// Run is every check that applies to the contract this provider ships. It fails when the module has
// no capi/template.yaml, so a wrong Module is reported at once instead of passing silently.
func Run(t *testing.T, s Suite) {
	t.Helper()

	t.Run(s.Module.Provider, func(t *testing.T) {
		require.True(t, s.Module.Exists(s.contractFile()...),
			"%s ships no capi/template.yaml in %q: nothing to test", s.Module.Provider, s.Module.Dir)

		t.Run("contract-parses", s.checkContractParses)
		t.Run("gvk-matches-registration", s.checkGVKMatchesRegistration)
		t.Run("rollout-fields-resolve-in-the-config", s.checkRolloutFieldsResolveInTheConfig)
		t.Run("no-rollout-means-no-change-to-the-object", s.checkNoRolloutMeansNoChange)
		t.Run("every-field-is-classified", s.checkEveryFieldIsClassified)
		t.Run("rollout-fields-change-the-object", s.checkRolloutFieldsChangeTheObject)
	})
}

func (s Suite) contractFile() []string {
	if s.ContractPath != "" {
		return []string{s.ContractPath}
	}
	return []string{"capi", "template.yaml"}
}

func (s Suite) registrationFile() []string {
	if s.RegistrationPath != "" {
		return []string{s.RegistrationPath}
	}
	return []string{"templates", "registration.yaml"}
}

// CRDFile returns the path of the provider's InstanceClass CRD. The migration package reads the same
// file, so the lookup lives here once.
func (s Suite) CRDFile(t *testing.T) string {
	t.Helper()

	return crdschema.Locate(t, s.Module, s.CRDPath)
}

// Contract loads and validates the provider's capi/template.yaml.
func (s Suite) Contract(t *testing.T) *machinetemplate.Contract {
	t.Helper()

	contract, err := machinetemplate.ParseContract(s.Module.Read(t, s.contractFile()...))
	require.NoError(t, err, "provider contract must be valid")
	return contract
}

// Render renders the provider contract on one InstanceClass and provider config. It is the entry
// point a provider's own edge-case tests use.
func (s Suite) Render(t *testing.T, contract *machinetemplate.Contract, instanceClass, providerConfig map[string]any) (map[string]any, error) {
	t.Helper()

	return machinetemplate.Render(contract, machinetemplate.RenderContext{
		InstanceClass: instanceClass,
		Provider:      providerConfig,
		Zone:          fixture.Zone,
		NodeGroupName: fixture.NodeGroup,
		Cluster: machinetemplate.ClusterFacts{
			UUID:      fixture.ClusterUUID,
			PodSubnet: fixture.PodSubnet,
		},
	})
}

// checkContractParses is the check every provider module runs on its own contract: it has to parse
// and it has to say which InstanceClass fields recreate machines. Each provider module carries it
// through Run, so no test needs to know where provider modules live.
func (s Suite) checkContractParses(t *testing.T) {
	t.Helper()

	assert.NotEmpty(t, s.Contract(t).RolloutFields, "a provider contract must state its rolloutFields")
}

// checkGVKMatchesRegistration guards the one place the contract states the same fact twice: the
// apiVersion/kind literal at the top of the provider's template, and the same pair in the
// registration Secret.
//
// node-controller refuses to create an object when they disagree, which means a mismatch shipped in
// a release stops machines from being created at all.
func (s Suite) checkGVKMatchesRegistration(t *testing.T) {
	t.Helper()

	contract := s.Contract(t)
	rendered, err := s.Render(t, contract, s.Data.InstanceClass, s.Data.ProviderConfig)
	require.NoError(t, err)

	registration := s.Module.Read(t, s.registrationFile()...)

	assert.Equal(t, registrationValue(t, registration, "capiMachineTemplateKind"), rendered["kind"],
		"the template renders a different kind than the registration secret declares")
	assert.Equal(t, registrationValue(t, registration, "capiMachineTemplateAPIVersion"), rendered["apiVersion"],
		"the template renders a different apiVersion than the registration secret declares")
}
