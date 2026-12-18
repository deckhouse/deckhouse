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

package project

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"controller/apis/deckhouse.io/v1alpha3"
)

// A persistent policy denial must not create a workqueue loop. Other errors
// retain the controller's normal retry behavior.
func TestGenerationPolicyBackoff(t *testing.T) {
	for _, policy := range []string{"d8-multitenancy-manager-project-generation", "other-policy"} {
		t.Run(policy, func(t *testing.T) {
			p, ns, tpl := modeObjects()
			m, c, _ := adoptedProjectManager(t, "", p, ns, tpl)
			writes := 0
			m.client = interceptor.NewClient(c.(client.WithWatch), interceptor.Funcs{
				Update: func(_ context.Context, _ client.WithWatch, obj client.Object, _ ...client.UpdateOption) error {
					writes++
					return apierrors.NewForbidden(v1alpha3.SchemeGroupVersion.WithResource("projects").GroupResource(), obj.GetName(), fmt.Errorf("ValidatingAdmissionPolicy '%s' denied request", policy))
				},
			})
			result, err := m.Handle(t.Context(), storedProject(t, c))
			require.Equal(t, 1, writes)
			if policy == "other-policy" {
				require.True(t, apierrors.IsForbidden(err))
				return
			}
			require.NoError(t, err)
			require.Equal(t, time.Minute, result.RequeueAfter)
			require.Equal(t, p.Spec, storedProject(t, c).Spec)
		})
	}
}
