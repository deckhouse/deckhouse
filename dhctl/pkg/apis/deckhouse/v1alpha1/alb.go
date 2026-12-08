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

package v1alpha1

import (
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/deckhouse/deckhouse/dhctl/pkg/apis"
)

// Owned by deckhouse/network/alb (crds/*-instance.yaml).
var (
	ClusterALBInstanceGVR             = albGVR("clusteralbinstances")
	ALBInstanceGVR                    = albGVR("albinstances")
	ClusterRadiusGatewayInstanceGVR   = albGVR("clusterradiusgatewayinstances")
	ClusterDiameterGatewayInstanceGVR = albGVR("clusterdiametergatewayinstances")

	d8ALBListKindToGVR = apis.ListKindToGVR{
		"ClusterALBInstanceList":             ClusterALBInstanceGVR,
		"ALBInstanceList":                    ALBInstanceGVR,
		"ClusterRadiusGatewayInstanceList":   ClusterRadiusGatewayInstanceGVR,
		"ClusterDiameterGatewayInstanceList": ClusterDiameterGatewayInstanceGVR,
	}
)

func albGVR(resource string) schema.GroupVersionResource {
	return schema.GroupVersionResource{
		Group:    "network.deckhouse.io",
		Version:  "v1alpha1",
		Resource: resource,
	}
}

func D8ALBGVRs() []schema.GroupVersionResource {
	return apis.GVRList(d8ALBListKindToGVR)
}

func D8ALBListsGVRs() apis.ListKindToGVR {
	return apis.CopyListKindToGVR(d8ALBListKindToGVR)
}
