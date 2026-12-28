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
	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-infra-provider/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

type InfraProviderList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata"`
	Items           []v1alpha1.InfraProvider `json:"items"`
}

func (l *InfraProviderList) DeepCopyObject() runtime.Object {
	if l == nil {
		return nil
	}

	result := &InfraProviderList{TypeMeta: l.TypeMeta, ListMeta: l.ListMeta}

	result.Items = make([]v1alpha1.InfraProvider, len(l.Items))
	for i := range l.Items {
		result.Items[i] = *l.Items[i].DeepCopy()
	}

	return result
}

func AddInfraProviderToScheme(scheme *runtime.Scheme) {
	gv := schema.GroupVersion{Group: "deckhouse.io", Version: "v1alpha1"}
	scheme.AddKnownTypes(gv, &v1alpha1.InfraProvider{}, &InfraProviderList{})
	metav1.AddToGroupVersion(scheme, gv)
}
