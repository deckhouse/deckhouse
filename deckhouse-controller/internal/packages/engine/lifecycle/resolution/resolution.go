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

// Package resolution follows a module image tag on explicit refreshes by the package loop.
package resolution

import (
	"context"
	"fmt"
	"time"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/lifecycle/model"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/lifecycle/operation"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/registry"
)

// Registry looks up immutable digests without pulling image contents.
type Registry interface {
	GetImageDigest(ctx context.Context, remote registry.Remote, name, tag string) (string, error)
}

// Result keeps the last completed lookup while refreshing. Its zero value means
// the first lookup has not finished yet.
type Result struct {
	Version string
	Err     error
}

// Resolver belongs to the package loop. Only the worker writes version until Done delivers.
type Resolver struct {
	op      *operation.Operation
	version string
	result  Result
}

// Resolve starts one lookup, coalescing refreshes until Finish or Stop.
func (r *Resolver) Resolve(ctx context.Context, reg Registry, source model.Source, tag string) {
	if r.op != nil {
		return
	}

	r.op = operation.Start(ctx, source.Package, operation.Resolve, tag, []operation.Step{{
		Name: "resolve",
		Run: func(ctx context.Context) error {
			ctx, cancel := context.WithTimeout(ctx, time.Minute)
			defer cancel()

			digest, err := reg.GetImageDigest(ctx, source.Repository, source.Package, tag)
			if err != nil {
				return fmt.Errorf("resolve image tag %q: %w", tag, err)
			}

			r.version = registry.DevVersion(digest)
			if !registry.IsDevVersion(r.version) {
				return fmt.Errorf("invalid digest for image tag %q", tag)
			}

			return nil
		},
	}})
}

// Done signals completion to the package loop and is nil when idle.
func (r *Resolver) Done() <-chan operation.Result {
	return r.op.Done()
}

// Finish consumes the one result already received by the loop.
func (r *Resolver) Finish(res operation.Result) {
	r.op = nil
	if res.Canceled {
		return
	}
	if res.Err != nil {
		r.result = Result{Err: res.Err}
		return
	}

	r.result = Result{Version: r.version}
}

// Result returns the last outcome for this source.
func (r *Resolver) Result() Result {
	return r.result
}

// Stop cancels any in-flight attempt and forgets the previous target.
func (r *Resolver) Stop() {
	if r.op != nil {
		r.op.Cancel()
		<-r.op.Done()
	}

	*r = Resolver{}
}
