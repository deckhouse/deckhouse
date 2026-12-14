// Copyright 2026 Flant JSC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package immutable

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	libdhctlyaml "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/yaml"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	"github.com/deckhouse/deckhouse/dhctl/pkg/config"
)

// IsImmutableMaster reports whether the master NodeGroup asks for an immutable
// system. A cloud bootstrap has the group parsed into CloudProviderVars; a
// static one has no cloud filler at all, so the documents are read here.
func IsImmutableMaster(_ context.Context, metaConfig *config.MetaConfig) (bool, error) {
	master, err := metaConfig.MasterNodeGroup()
	if err != nil {
		return false, err
	}
	systemType, _, _ := unstructured.NestedString(master, "spec", "systemType")
	return SystemTypeIsImmutable(systemType), nil
}

// SystemTypeIsImmutable reports whether a NodeGroup's spec.systemType names a Deckhouse
// Engine node. Mirrors IsDeckhouseEngine of
// modules/040-node-manager/images/node-controller/src/api/deckhouse.io/v1/nodegroup_types.go.
func SystemTypeIsImmutable(systemType string) bool {
	return systemType == systemTypeDeckhouseEngine || systemType == legacySystemTypeImmutable
}

// NodeGroupIsImmutable reports whether a NodeGroup read from the cluster asks for an
// immutable system. The cluster object is the source of truth: a bashible bootstrap
// Secret exists for an immutable group too, so its presence proves nothing.
func NodeGroupIsImmutable(ng *unstructured.Unstructured) bool {
	if ng == nil {
		return false
	}

	systemType, _, _ := unstructured.NestedString(ng.Object, "spec", "systemType")

	return SystemTypeIsImmutable(systemType)
}

var newSystemTypeSpelling = map[string]string{
	legacySystemTypeImmutable: systemTypeDeckhouseEngine,
	legacySystemTypeMutable:   systemTypeGenericOS,
}

func RefuseLegacySystemType(metaConfig *config.MetaConfig) error {
	if metaConfig == nil {
		return nil
	}

	systemTypes := make(map[string]string)
	if metaConfig.CloudProviderVars != nil {
		for name, group := range metaConfig.CloudProviderVars.NodeGroups {
			systemTypes[name], _, _ = unstructured.NestedString(group, "spec", "systemType")
		}
	}
	for _, document := range libdhctlyaml.SplitYAML(metaConfig.ResourcesYAML) {
		var obj map[string]any
		if err := yaml.Unmarshal([]byte(document), &obj); err != nil || !config.IsNodeGroup(obj) {
			continue
		}
		name, _, _ := unstructured.NestedString(obj, "metadata", "name")
		systemTypes[name], _, _ = unstructured.NestedString(obj, "spec", "systemType")
	}

	for _, name := range slices.Sorted(maps.Keys(systemTypes)) {
		if replacement, legacy := newSystemTypeSpelling[systemTypes[name]]; legacy {
			return fmt.Errorf("NodeGroup %s: systemType %q is no longer accepted, set %q instead",
				name, systemTypes[name], replacement)
		}
	}
	return nil
}

// ValidateInputs refuses the combinations that leave the bootstrap with a node
// it cannot talk to: the address comes from the BaseInfra phase, which reports
// nothing outside a cloud, and naming the machines closes exactly that hole.
//
// It also refuses an installation from a bundle, which an immutable master
// cannot take part in (see refuseBundleRegistry). That is a fact about the
// registry rather than about the machines, and it is asked here because this
// runs before the infrastructure is created: the document that would otherwise
// refuse it is built only once the first master exists.
func ValidateInputs(_ context.Context, metaConfig *config.MetaConfig, hosts map[string]string) error {
	if err := refuseBundleRegistry(metaConfig); err != nil {
		return err
	}

	if metaConfig.ClusterType == config.CloudClusterType {
		if len(hosts) > 0 {
			return errors.New(
				"--master-host names the machines of a static cluster, and here the cloud infrastructure reports the addresses itself: " +
					"drop the flag, or set clusterType to Static")
		}
		return nil
	}

	if len(hosts) == 0 {
		return fmt.Errorf(
			"the master NodeGroup asks for systemType %q and this is a %q cluster, so nothing reports where the machines are: "+
				"name each of them with --master-host <node-name>=<address>",
			systemTypeDeckhouseEngine, metaConfig.ClusterType)
	}

	return nil
}

// ParseHosts turns the repeated --master-host values into node name to address.
// Both halves are required: the name is what the node registers as, and a
// static cluster has no prefix to derive it from.
func ParseHosts(raw []string) (map[string]string, error) {
	hosts := make(map[string]string, len(raw))

	for _, pair := range raw {
		name, address := ParseHost(pair)
		if name == "" || address == "" {
			return nil, fmt.Errorf("--master-host %q is not <node-name>=<address>", pair)
		}
		if previous, taken := hosts[name]; taken {
			return nil, fmt.Errorf("--master-host names %s twice: %s and %s", name, previous, address)
		}
		hosts[name] = address
	}

	return hosts, nil
}

// ParseHost splits one --master-host value into node name and address. The only
// place the flag is normalised: a name read anywhere else has to be the key
// ParseHosts stored the address under. Empty halves mean the value is not a pair.
func ParseHost(pair string) (string, string) {
	// Both halves are trimmed: dhctl splits an envar on newlines and trims only
	// the trailing one, and the spaces an operator puts around the "=" belong to
	// neither the node name nor the address.
	name, address, _ := strings.Cut(pair, "=")
	return strings.TrimSpace(name), strings.TrimSpace(address)
}
