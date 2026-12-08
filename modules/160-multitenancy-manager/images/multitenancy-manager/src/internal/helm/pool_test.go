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

package helm

import (
	"context"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chartutil"
	kubefake "helm.sh/helm/v3/pkg/kube/fake"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/storage"
	"helm.sh/helm/v3/pkg/storage/driver"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"controller/apis/deckhouse.io/v1alpha1"
	"controller/apis/deckhouse.io/v1alpha3"
)

// newPooledReleaseClient is a client that releases into memory with a configuration per worker, as New
// makes it: every configuration has a storage and a kube client of its own over the same releases.
func newPooledReleaseClient(t *testing.T, workers int) *Client {
	t.Helper()
	c := newReleaseClient(t)
	releases := driver.NewMemory()
	newConf := func() *action.Configuration {
		return &action.Configuration{
			RESTClientGetter: c.conf.RESTClientGetter,
			Releases:         storage.Init(releases),
			KubeClient:       &kubefake.PrintingKubeClient{Out: io.Discard},
			Capabilities:     chartutil.DefaultCapabilities,
			Log:              func(string, ...any) {},
		}
	}
	c.conf = newConf()
	confs := make([]*action.Configuration, 0, workers)
	for range workers {
		confs = append(confs, newConf())
	}
	c.actions = newConfigPool(confs)
	return c
}

func configMapTemplate(name string) *v1alpha1.ProjectTemplate {
	return &v1alpha1.ProjectTemplate{Spec: v1alpha1.ProjectTemplateSpec{
		ResourcesTemplate: "---\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: " + name + "\n",
	}}
}

func releaseProject(name string) *v1alpha3.Project {
	project := &v1alpha3.Project{ObjectMeta: metav1.ObjectMeta{
		Name:        name,
		Annotations: map[string]string{v1alpha3.ProjectAnnotationNamespaceOutsideRelease: "true"},
	}}
	project.Spec.ProjectTemplateName = "custom"
	return project
}

// The workers of the project controller release different projects at once, each with a configuration
// of its own.
func TestClient_ReleasesDifferentProjectsAtOnce(t *testing.T) {
	t.Parallel()

	c := newPooledReleaseClient(t, 4)
	ctx := context.Background()
	var wg sync.WaitGroup
	errs := make(chan error, 8*3)
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			project := releaseProject(fmt.Sprintf("proj-%d", i))
			for revision := range 3 {
				if _, err := c.Upgrade(ctx, project, configMapTemplate(fmt.Sprintf("cm-%d", revision)), nil, false, nil); err != nil {
					errs <- fmt.Errorf("%s: %w", project.Name, err)
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		assert.NoError(t, err)
	}

	for i := range 8 {
		current, err := c.CurrentRelease(ctx, fmt.Sprintf("proj-%d", i))
		require.NoError(t, err)
		require.NotNil(t, current)
		assert.Equal(t, 3, current.Revision)
	}
	assert.Len(t, c.actions, 4, "every configuration is back in the pool")
}

// Two releases of one project never run at once, whoever calls them: without the lock the second finds
// the revision of the first pending and fails, or rolls it back.
func TestClient_ReleasesOneProjectOneAtATime(t *testing.T) {
	t.Parallel()

	c := newPooledReleaseClient(t, 4)
	ctx := context.Background()
	project := releaseProject("proj")
	_, err := c.Upgrade(ctx, project, configMapTemplate("cm-0"), nil, false, nil)
	require.NoError(t, err)

	var wg sync.WaitGroup
	errs := make(chan error, 4*10)
	for worker := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 10 {
				if _, err := c.Upgrade(ctx, project, configMapTemplate(fmt.Sprintf("cm-%d-%d", worker, i)), nil, false, nil); err != nil {
					errs <- err
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		assert.NoError(t, err)
	}

	releases, err := c.history(ReleaseName(project.Name))
	require.NoError(t, err)
	assert.Equal(t, 41, releases[0].Version, "one revision per release, none lost")
	assert.Equal(t, release.StatusDeployed, releases[0].Info.Status)
	for _, revision := range releases[1:] {
		assert.False(t, revision.Info.Status.IsPending(), "revision %d is left %s", revision.Version, revision.Info.Status)
	}
}

func TestReleaseLocks_OneHolderAtATime(t *testing.T) {
	t.Parallel()

	var locks releaseLocks
	var inside, most atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				unlock := locks.lock("proj")
				if n := inside.Add(1); n > most.Load() {
					most.Store(n)
				}
				inside.Add(-1)
				unlock()
			}
		}()
	}
	wg.Wait()

	assert.EqualValues(t, 1, most.Load())
	assert.Empty(t, locks.held, "the lock of a release goes with its last holder")
}

func TestReleaseLocks_DifferentReleasesDoNotWait(t *testing.T) {
	t.Parallel()

	var locks releaseLocks
	unlock := locks.lock("a")
	defer unlock()

	done := make(chan struct{})
	go func() {
		locks.lock("b")()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the lock of one release held the other")
	}
}

func TestConfigPool_TakeStopsWithTheContext(t *testing.T) {
	t.Parallel()

	pool := newConfigPool([]*action.Configuration{{}})
	conf, err := pool.take(context.Background())
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = pool.take(ctx)
	require.ErrorIs(t, err, context.Canceled)

	pool.put(conf)
	_, err = pool.take(context.Background())
	require.NoError(t, err)
}

// A release that a post-renderer of an older revision applied is upgraded once, though the Helm text and
// the values stay as they are: that upgrade is what puts back what the post-renderer writes now, the
// unmanaged main namespace of 1.78.5 among it. It is up to date after that.
func TestClient_UpgradesAReleaseOfAnOlderPostRenderer(t *testing.T) {
	t.Parallel()

	c := newReleaseClient(t)
	ctx := context.Background()
	project := releaseProject("proj")
	template := configMapTemplate("cm")
	_, err := c.Upgrade(ctx, project, template, nil, false, nil)
	require.NoError(t, err)

	// the release as 1.78.4 stored it
	releases, err := c.history(ReleaseName(project.Name))
	require.NoError(t, err)
	values := buildValues(project, template, templateParameters(project, template))
	releases[0].Labels[v1alpha3.ReleaseLabelHashsum] = helmTextHashAt(c.templates, values, "template-labels")
	require.NoError(t, c.conf.Releases.Update(releases[0]))

	outcome, err := c.Upgrade(ctx, project, template, nil, false, nil)
	require.NoError(t, err)
	assert.True(t, outcome.Applied, "the release of the older post-renderer is upgraded")

	outcome, err = c.Upgrade(ctx, project, template, nil, false, nil)
	require.NoError(t, err)
	assert.False(t, outcome.Applied, "and is up to date after that")
}
