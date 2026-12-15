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

package registry

import (
	"fmt"
	"sync"

	"golang.org/x/sync/singleflight"
	"k8s.io/apimachinery/pkg/runtime"

	"bashible-apiserver/pkg/template"
)

type CachesManager interface {
	template.UpdateHandler
	GetCache() *RenderCache
}

func NewCachesManager() CachesManager {
	return &threadSafeCachesManager{
		caches: make([]*RenderCache, 0),
	}
}

type threadSafeCachesManager struct {
	// lock need because we pass manager in none thread safe place (Template Context)
	// and OnUpdate may calling in one moment with getCache
	lock   sync.Mutex
	caches []*RenderCache
}

// getCache return storage for cache and save it in itself for handle OnUpdate
func (m *threadSafeCachesManager) GetCache() *RenderCache {
	m.lock.Lock()
	defer m.lock.Unlock()

	cacheStore := &RenderCache{objects: make(map[string]runtime.Object)}
	m.caches = append(m.caches, cacheStore)

	return cacheStore
}

func (m *threadSafeCachesManager) clearCaches() {
	m.lock.Lock()
	defer m.lock.Unlock()

	for _, c := range m.caches {
		c.clear()
	}
}

// OnUpdate handle update event and clear all caches
func (m *threadSafeCachesManager) OnUpdate() {
	m.clearCaches()
}

// RenderCache keeps an object only when no context update happened while it was rendered:
// BashibleContext calls OnUpdate after it has replaced the context, so an object whose
// render started in an earlier generation may come from the replaced context.
type RenderCache struct {
	mu         sync.Mutex
	generation uint64
	objects    map[string]runtime.Object

	renders singleflight.Group
}

func (c *RenderCache) get(key string) (runtime.Object, uint64, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	obj, ok := c.objects[key]

	return obj, c.generation, ok
}

func (c *RenderCache) addIfCurrent(key string, obj runtime.Object, generation uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.generation == generation {
		c.objects[key] = obj
	}
}

func (c *RenderCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.generation++
	c.objects = make(map[string]runtime.Object)
}

func (c *RenderCache) getOrRender(key string, render func() (runtime.Object, error)) (runtime.Object, bool, error) {
	obj, generation, ok := c.get(key)
	if ok {
		return obj, true, nil
	}

	rendered, err, _ := c.renders.Do(fmt.Sprintf("%d/%s", generation, key), func() (any, error) {
		if obj, current, ok := c.get(key); ok && current == generation {
			return obj, nil
		}

		obj, err := render()
		if err != nil {
			return nil, err
		}

		c.addIfCurrent(key, obj, generation)

		return obj, nil
	})
	if err != nil {
		return nil, false, err
	}

	return rendered.(runtime.Object), false, nil
}
