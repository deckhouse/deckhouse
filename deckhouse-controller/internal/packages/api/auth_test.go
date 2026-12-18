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

package api

import (
	"testing"

	"github.com/stretchr/testify/assert"

	auth "github.com/deckhouse/deckhouse/pkg/kube-rbac-auth"
)

// The accesses name the Deployment subresources that rbac-to-us.yaml binds for the controller API.
func TestAccessAttributes(t *testing.T) {
	deployment := func(subresource, name string) auth.ResourceAttributes {
		return auth.ResourceAttributes{
			Namespace:   "d8-system",
			APIGroup:    "apps",
			APIVersion:  "v1",
			Resource:    "deployments",
			Subresource: subresource,
			Name:        name,
		}
	}

	assert.Equal(t, deployment("http", "debugSrv"), AccessDebug.Attributes())
	assert.Equal(t, deployment("prometheus-metrics", "deckhouse"), AccessMetrics.Attributes())
}
