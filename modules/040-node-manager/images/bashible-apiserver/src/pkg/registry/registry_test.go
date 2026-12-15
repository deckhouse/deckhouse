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
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	. "github.com/onsi/ginkgo"
	. "github.com/onsi/gomega"
	v1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func TestRegistry(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Registry Suite")
}

type testRestRegistryParams struct {
	hitCache bool
}

type testRegistryFixture struct {
	cache        *RenderCache
	restRegistry *REST
	params       *testRestRegistryParams
	resourceName string
	renderVal    runtime.Object
	cacheVal     runtime.Object
}

func setupTestRestRegistry(p *testRestRegistryParams) *testRegistryFixture {
	cachesManager := NewCachesManager()
	cache := cachesManager.GetCache()

	renderVal := &fakeObj{v: "render"}
	cacheVal := &fakeObj{v: "cache"}

	resourceName := "some"

	if p.hitCache {
		cache.addIfCurrent(resourceName, renderVal, 0)
	}

	render := &testTemplateRender{
		returnedVal: renderVal,
		errVal:      nil,
	}

	restRegistry := NewREST(render, cache)

	return &testRegistryFixture{
		resourceName: resourceName,
		cache:        cache,
		restRegistry: restRegistry,
		params:       p,
		renderVal:    renderVal,
		cacheVal:     cacheVal,
	}
}

var _ = Describe("Module :: node-manager :: bashible-apiserver :: rest registry", func() {
	Context("getting", func() {
		It("returns from cache if cache contains object", func() {
			fixtures := setupTestRestRegistry(&testRestRegistryParams{
				hitCache: true,
			})

			obj, _ := fixtures.restRegistry.Get(context.TODO(), fixtures.resourceName, &v1.GetOptions{})

			Expect(obj).To(BeEquivalentTo(fixtures.renderVal))
		})

		Context("cache missing", func() {
			It("returns from renderer if cache miss", func() {
				fixtures := setupTestRestRegistry(&testRestRegistryParams{
					hitCache: false,
				})

				obj, _ := fixtures.restRegistry.Get(context.TODO(), fixtures.resourceName, &v1.GetOptions{})
				Expect(obj).To(BeEquivalentTo(fixtures.renderVal))
			})

			It("sets obj from renderer to cache if cache miss", func() {
				fixtures := setupTestRestRegistry(&testRestRegistryParams{
					hitCache: false,
				})

				_, err := fixtures.restRegistry.Get(context.TODO(), fixtures.resourceName, &v1.GetOptions{})
				cachedObj, _, exists := fixtures.cache.get(fixtures.resourceName)

				Expect(err).To(BeNil())
				Expect(exists).To(BeTrue())
				Expect(cachedObj).To(BeEquivalentTo(fixtures.renderVal))
			})
		})
	})
})

var _ = Describe("Module :: node-manager :: bashible-apiserver :: rest registry :: context update", func() {
	It("does not cache an object rendered from the context an update replaced", func() {
		manager := NewCachesManager()
		render := &blockingRender{started: make(chan struct{}), release: make(chan struct{})}
		restRegistry := NewREST(render, manager.GetCache())

		var (
			wg       sync.WaitGroup
			firstObj runtime.Object
			firstErr error
		)

		wg.Go(func() {
			firstObj, firstErr = restRegistry.Get(context.TODO(), "worker", &v1.GetOptions{})
		})

		<-render.started
		manager.OnUpdate()
		close(render.release)
		wg.Wait()

		Expect(firstErr).To(BeNil())
		Expect(firstObj).To(BeEquivalentTo(&fakeObj{v: "render 1"}))

		obj, err := restRegistry.Get(context.TODO(), "worker", &v1.GetOptions{})
		Expect(err).To(BeNil())
		Expect(obj).To(BeEquivalentTo(&fakeObj{v: "render 2"}))
	})

	It("renders once for concurrent requests of one object", func() {
		manager := NewCachesManager()
		render := &blockingRender{started: make(chan struct{}), release: make(chan struct{})}
		restRegistry := NewREST(render, manager.GetCache())

		var (
			wg      sync.WaitGroup
			entered atomic.Int32
			objs    = make([]runtime.Object, 8)
			errs    = make([]error, 8)
		)

		for i := range objs {
			wg.Go(func() {
				entered.Add(1)

				objs[i], errs[i] = restRegistry.Get(context.TODO(), "worker", &v1.GetOptions{})
			})
		}

		<-render.started
		Eventually(entered.Load).Should(BeEquivalentTo(len(objs)))
		close(render.release)
		wg.Wait()

		Expect(render.calls.Load()).To(BeEquivalentTo(1))

		for i, obj := range objs {
			Expect(errs[i]).To(BeNil())
			Expect(obj).To(BeEquivalentTo(&fakeObj{v: "render 1"}))
		}
	})
})

var _ = Describe("Module :: node-manager :: bashible-apiserver :: rest registry :: bashibles", func() {
	It("caches the bundle-qualified and the plain NodeGroup name as one object", func() {
		render := &blockingRender{started: make(chan struct{}), release: make(chan struct{})}
		close(render.release)
		restRegistry := NewREST(render, NewCachesManager().GetCache())
		restRegistry.cacheKey = bashibleCacheKey

		first, err := restRegistry.Get(context.TODO(), "ubuntu-lts.worker", &v1.GetOptions{})
		Expect(err).To(BeNil())
		second, err := restRegistry.Get(context.TODO(), "worker", &v1.GetOptions{})
		Expect(err).To(BeNil())

		Expect(second).To(BeIdenticalTo(first))
		Expect(render.calls.Load()).To(BeEquivalentTo(1))
	})
})

type blockingRender struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
	calls   atomic.Int32
}

func (r *blockingRender) Render(_ string) (runtime.Object, error) {
	call := r.calls.Add(1)
	r.once.Do(func() { close(r.started) })
	<-r.release

	return &fakeObj{v: fmt.Sprintf("render %d", call)}, nil
}

func (r *blockingRender) New() runtime.Object {
	return nil
}

func (r *blockingRender) NewList() runtime.Object {
	return nil
}

type testTemplateRender struct {
	returnedVal runtime.Object
	errVal      error
}

func (r *testTemplateRender) Render(_ string) (runtime.Object, error) {
	return r.returnedVal, r.errVal
}

func (r *testTemplateRender) New() runtime.Object {
	return nil
}

func (r *testTemplateRender) NewList() runtime.Object {
	return nil
}

type fakeObj struct {
	v string
}
type fakeObjKind struct{}

func (f *fakeObj) GetObjectKind() schema.ObjectKind {
	return &fakeObjKind{}
}

func (f *fakeObj) DeepCopyObject() runtime.Object {
	return f
}

func (f *fakeObjKind) SetGroupVersionKind(kind schema.GroupVersionKind) {}
func (f *fakeObjKind) GroupVersionKind() schema.GroupVersionKind {
	return schema.GroupVersionKind{Group: "foo", Version: "bar", Kind: "Baz"}
}
