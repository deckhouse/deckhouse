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

package namespace

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"

	corev1 "k8s.io/api/core/v1"

	"controller/apis/deckhouse.io/v1alpha2"
	"controller/apis/deckhouse.io/v1alpha3"
	"controller/internal/naming"
)

const (
	// ClosingPromotion reserves the transfer against cancellation. Until
	// the namespace accepts the guarded label change, its DELETE still wins.
	ClosingPromotion   = "closing/"
	CommittedPromotion = "committed/"
)

// CheckPromotionOwnership keeps an external owner's cleanup path available.
// Project management locks both fields, including removal of finalizers.
func CheckPromotionOwnership(ns *corev1.Namespace) error {
	if len(ns.OwnerReferences) != 0 || len(ns.Finalizers) != 0 {
		return fmt.Errorf("resolve external ownership and metadata finalizers with the Namespace owner before transferring management")
	}
	return nil
}

// PromotionRecord binds the selected template and settings to the two live
// identities. The admission handler checks permissions separately on every
// request. A digest is not proof of authorization.
func PromotionRecord(p *v1alpha3.Project, ns *corev1.Namespace, tpl *v1alpha2.ProjectTemplate, target v1alpha3.ProjectSpec, auto bool) string {
	choice := "manual"
	inputs := map[string]string{}
	if auto {
		choice = "auto"
		for _, key := range naming.TemplateParameterLabels {
			if val, ok := ns.Labels[key]; ok {
				inputs[key] = val
			}
		}
		for _, key := range naming.TemplateParameterAnnotations {
			if val, ok := ns.Annotations[key]; ok {
				inputs[key] = val
			}
		}
	}
	data, err := json.Marshal([]any{p.UID, ns.UID, tpl.UID, tpl.Generation, target, inputs})
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%s/%x", choice, sha256.Sum256(data))
}
