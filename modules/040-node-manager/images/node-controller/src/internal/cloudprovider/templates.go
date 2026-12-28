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

package cloudprovider

import (
	"strings"

	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/deckhouse/deckhouse/go_lib/machinetemplate"
	"github.com/deckhouse/deckhouse/go_lib/machinetemplate/cluster"

	"github.com/deckhouse/node-controller/internal/common"
)

const capiNamespace = common.MachineNamespace

// RenderData contains the common data loaded from the provider and cluster. Controllers add
// only the fields needed by their template before rendering it.
type RenderData struct {
	Provider map[string]any
	Cluster  machinetemplate.ClusterFacts

	Prefix       string
	ControlPlane []ControlPlaneEndpoint

	InstanceClass map[string]any
	Zone          string
	NodeGroupName string
}

type ControlPlaneEndpoint struct {
	Host string
	Port int
}

func (data RenderData) clusterData() cluster.Data {
	endpoints := make([]cluster.Endpoint, 0, len(data.ControlPlane))
	for _, endpoint := range data.ControlPlane {
		endpoints = append(endpoints, cluster.Endpoint{Host: endpoint.Host, Port: endpoint.Port})
	}
	return cluster.Data{
		Provider:     data.Provider,
		Cluster:      data.Cluster,
		Prefix:       data.Prefix,
		ControlPlane: endpoints,
	}
}

// MachineTemplate is the parsed CAPI machine-template contract.
type MachineTemplate struct {
	Contract *machinetemplate.Contract
}

func (t *MachineTemplate) renderContext(data RenderData) machinetemplate.RenderContext {
	return machinetemplate.RenderContext{
		InstanceClass: data.InstanceClass,
		Provider:      data.Provider,
		Zone:          data.Zone,
		NodeGroupName: data.NodeGroupName,
		Cluster:       data.Cluster,
	}
}

func (t *MachineTemplate) Render(data RenderData) (map[string]any, error) {
	return machinetemplate.Render(t.Contract, t.renderContext(data))
}

func (t *MachineTemplate) ApplyMachineDeploymentFields(spec map[string]any, data RenderData) error {
	return machinetemplate.ApplyMachineDeploymentFields(spec, t.Contract, t.renderContext(data))
}

// ClusterTemplate is the provider's parsed cluster.yaml contract bound to the registration.
type ClusterTemplate struct {
	contract *cluster.Cluster
}

func newClusterTemplate(data []byte, registration Registration) (*ClusterTemplate, error) {
	contract, err := cluster.ParseCluster(data, cluster.Ref{
		Name:       registration.CAPIClusterName,
		Kind:       registration.CAPIClusterKind,
		APIVersion: registration.CAPIClusterAPIVersion,
	})
	if err != nil {
		return nil, wrapClusterTemplateError(err)
	}
	return &ClusterTemplate{contract: contract}, nil
}

func (t *ClusterTemplate) Render(data RenderData) (*unstructured.Unstructured, error) {
	return t.contract.Render(data.clusterData())
}

// CredentialsTemplate is the provider's parsed credentials.yaml contract.
type CredentialsTemplate struct {
	contract *cluster.Credentials
}

func newCredentialsTemplate(data []byte) (*CredentialsTemplate, error) {
	contract, err := cluster.ParseCredentials(data)
	if err != nil {
		return nil, wrapClusterTemplateError(err)
	}
	return &CredentialsTemplate{contract: contract}, nil
}

func (t *CredentialsTemplate) Render(data RenderData) (*corev1.Secret, error) {
	return t.contract.Render(data.clusterData())
}

func wrapClusterTemplateError(err error) error {
	if strings.Contains(err.Error(), "unsupported ") {
		return WithReason(v1alpha1.ReasonUnsupportedContractVersion, err)
	}

	return WithReason(v1alpha1.ReasonInvalidTemplate, err)
}
