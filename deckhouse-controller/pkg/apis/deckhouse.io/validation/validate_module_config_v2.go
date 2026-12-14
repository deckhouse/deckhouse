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

package validation

import (
	"context"
	"net/http"
	"strings"

	kwhmodel "github.com/slok/kubewebhook/v2/pkg/model"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/apis/deckhouse.io/v1alpha1"
)

// moduleConfigValidationHandlerV2 keeps a migrated ModuleConfig, the mirror of its Module, to system accounts.
func moduleConfigValidationHandlerV2() http.Handler {
	return newValidatingHandler("module-config-operations", &v1alpha1.ModuleConfig{}, validateModuleConfigV2)
}

// validateModuleConfigV2 rejects a change of a migrated config, or marking one migrated, by anyone but a system account.
func validateModuleConfigV2(_ context.Context, review *kwhmodel.AdmissionReview, obj metav1.Object) ([]string, error) {
	if isSystemAccount(review.UserInfo.Username) {
		return nil, nil
	}

	migrated := isMigratedConfig(obj.GetAnnotations())
	if !migrated {
		oldCfg, err := decodeOldOnUpdate[v1alpha1.ModuleConfig](review)
		if err != nil {
			return nil, err
		}
		if oldCfg != nil {
			migrated = isMigratedConfig(oldCfg.Annotations)
		}
	}

	if migrated {
		return nil, rejectf("the '%s' ModuleConfig mirrors the '%s' Module: change the Module instead", obj.GetName(), obj.GetName())
	}

	return nil, nil
}

// isMigratedConfig reports whether the config annotations mark it migrated into its Module.
func isMigratedConfig(annotations map[string]string) bool {
	_, ok := annotations[v1alpha1.ModuleConfigAnnotationMigrated]
	return ok
}

// isSystemAccount reports whether the user is a Deckhouse or Kubernetes service account, or dhctl.
func isSystemAccount(username string) bool {
	return strings.HasPrefix(username, "system:serviceaccount:d8-") ||
		strings.HasPrefix(username, "system:serviceaccount:kube-") ||
		username == "dhctl"
}
