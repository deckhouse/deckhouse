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

package common

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	nodecommon "github.com/deckhouse/node-controller/internal/common"
)

// ListMachineDeployments returns the MachineDeployments of one NodeGroup, of one engine. A kind
// the apiserver does not serve is an error like any other: node-manager ships both CRDs itself.
func ListMachineDeployments(
	ctx context.Context, reader client.Reader, gvk schema.GroupVersionKind, ngName string,
) (*unstructured.UnstructuredList, error) {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(gvk.GroupVersion().WithKind(gvk.Kind + "List"))

	err := reader.List(ctx, list,
		client.InNamespace(nodecommon.MachineNamespace),
		client.MatchingLabels{MachineDeploymentNodeGroupLabel: ngName},
	)
	if err != nil {
		return nil, fmt.Errorf("list %s of NodeGroup %s: %w", gvk.Kind, ngName, err)
	}
	return list, nil
}

// MachineDeploymentSuffix names what a NodeGroup gets per zone, without the cluster prefix:
// <ng>-<sha256(clusterUUID+zone)[:8]>. It is the whole name of the MCM MachineClass and of its
// Secret, the name a new CAPI bootstrap Secret gets, and the tail of the MachineDeployment name.
//
// The cloud-provider templates cloud-instance-manager/machine-class.yaml compute the same name on
// their own for metadata.name and secretRef.name, so it must stay what they render byte for byte:
// a different name rolls every node of the group.
func MachineDeploymentSuffix(ngName, clusterUUID, zone string) string {
	sum := sha256.Sum256([]byte(clusterUUID + zone))
	return ngName + "-" + hex.EncodeToString(sum[:])[:8]
}

// MachineDeploymentName is the name of a NodeGroup's MachineDeployment in one zone, of either
// engine: the suffix behind the cluster prefix, or the suffix alone when the cluster has none.
func MachineDeploymentName(prefix, ngName, clusterUUID, zone string) string {
	suffix := MachineDeploymentSuffix(ngName, clusterUUID, zone)
	if prefix == "" {
		return suffix
	}
	return prefix + "-" + suffix
}
