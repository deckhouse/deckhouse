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

package main

import (
	"fmt"
	"path/filepath"
	"time"

	"github.com/deckhouse/deckhouse/pkg/log"

	"github.com/flant/docs-builder/internal/ondemand"
	"github.com/flant/docs-builder/internal/ondemand/cache"
)

const applicationCacheBudget = 128 << 20

func newApplicationCache(cacheDir string, render ondemand.RenderFunc, logger *log.Logger) (*cache.Store, error) {
	applications := cache.NewStore(cache.Config{
		Dir:                filepath.Join(cacheDir, ".apps"),
		MaxSize:            applicationCacheBudget,
		MaxIdle:            15 * time.Minute,
		MaxRenders:         onDemandMaxRenders,
		MaxQueue:           onDemandMaxQueue,
		RenderTimeout:      onDemandRenderTimeout,
		RetryAfter:         onDemandRetryAfter,
		NotFoundRetryAfter: onDemandRetryAfter,
		Render:             render,
		Logger:             logger.Named("apps"),
	})
	if err := applications.Load(); err != nil {
		return nil, fmt.Errorf("load application cache: %w", err)
	}
	return applications, nil
}
