/*
Copyright 2023 Flant JSC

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

package nodegroupbundle

import (
	"errors"
	"fmt"
	"maps"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	"bashible-apiserver/pkg/apis/bashible"
	"bashible-apiserver/pkg/template"
	"bashible-apiserver/pkg/util"
)

// NewStorage returns a RESTStorage object that will work against API services.
func NewStorage(bashibleContext template.Context) (*StorageWithK8sBundles, error) {
	return &StorageWithK8sBundles{
		bashibleContext: bashibleContext,
	}, nil
}

type StorageWithK8sBundles struct {
	bashibleContext template.Context
}

// Render renders single script content by ng name.
func (s StorageWithK8sBundles) Render(ng string) (runtime.Object, error) {
	ngBundleData, checksum, err := s.bashibleContext.GetNodeGroupBundle(ng)
	if err != nil {
		var cnf *template.ContextNotFoundError
		if errors.As(err, &cnf) {
			return nil, fmt.Errorf("cannot get nodegroup bundle for nodeGroup %q: nodegroup not found", ng)
		}
		return nil, fmt.Errorf("cannot render nodegroup bundle for nodegroup '%s': %w", ng, err)
	}

	obj := bashible.NodeGroupBundle{}
	obj.ObjectMeta.Name = ng
	obj.ObjectMeta.CreationTimestamp = metav1.NewTime(time.Now())
	obj.Data = maps.Clone(ngBundleData)

	if checksum != "" {
		obj.ObjectMeta.Annotations = map[string]string{util.ConfigurationChecksumAnnotation: checksum}
	}

	return &obj, nil
}

func (s StorageWithK8sBundles) New() runtime.Object {
	return &bashible.NodeGroupBundle{}
}

func (s StorageWithK8sBundles) NewList() runtime.Object {
	return &bashible.NodeGroupBundleList{}
}
