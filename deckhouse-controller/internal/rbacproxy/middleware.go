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

package rbacproxy

import (
	"net/http"
	"slices"
)

const (
	// ReadinessPath is the public endpoint used by kubelet and standby replicas.
	ReadinessPath = "/controller/readyz"
	healthPath    = "/controller/healthz"
)

var publicProbePaths = []string{ReadinessPath, healthPath}

// routeProbesToController routes public probes directly to the controller API.
// It matches the same decoded path used for the authentication exemptions.
func routeProbesToController(next, controllerAPI http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if slices.Contains(publicProbePaths, r.URL.Path) {
			controllerAPI.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
