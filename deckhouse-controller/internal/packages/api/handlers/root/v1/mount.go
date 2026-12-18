// Copyright 2026 Flant JSC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//	http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
// Package v1 composes the versioned endpoint tree out of the domain subtrees.
package v1

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/api"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/api/handlers/root/v1/converge"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/api/handlers/root/v1/packages"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/api/handlers/root/v1/queues"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/api/handlers/root/v1/requirements"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/api/handlers/root/v1/scheduler"
)

// Deps carries the state providers the endpoints read from.
type Deps struct {
	Packages     packages.Provider
	Queues       queues.Provider
	Scheduler    scheduler.Provider
	Converge     converge.Provider
	Requirements requirements.Source
}

// NewPublicHandler mounts the subtrees whose responses carry no package values:
// queues, scheduler, converge and requirements. Every subtree requires debug access.
func NewPublicHandler(deps Deps, authorizer *api.Authorizer) http.Handler {
	router := chi.NewRouter()
	router.Use(authorizer.Require(api.AccessDebug))

	router.Mount("/queues", queues.NewHandler(deps.Queues))
	router.Mount("/scheduler", scheduler.NewHandler(deps.Scheduler))
	router.Mount("/converge", converge.NewHandler(deps.Converge))
	router.Mount("/requirements", requirements.NewHandler(deps.Requirements))

	return router
}

// NewPrivateHandler mounts the public subtrees plus the packages subtree, whose
// responses carry registry credentials, rendered Secrets and hook snapshots.
func NewPrivateHandler(deps Deps) http.Handler {
	router := chi.NewRouter()

	router.Mount("/queues", queues.NewHandler(deps.Queues))
	router.Mount("/scheduler", scheduler.NewHandler(deps.Scheduler))
	router.Mount("/converge", converge.NewHandler(deps.Converge))
	router.Mount("/requirements", requirements.NewHandler(deps.Requirements))

	router.Mount("/packages", packages.NewHandler(deps.Packages))

	return router
}
