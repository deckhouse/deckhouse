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
	"sync"

	"helm.sh/helm/v3/pkg/action"
)

// configPool hands out the action configurations the Helm actions of the client run with, one to an
// action at a time. An action.Configuration is not safe for concurrent use: an upgrade and a rollback
// write cfg.Releases.MaxHistory, and the kube client of a configuration makes its clientset on first use
// without a lock. The client keeps as many configurations as the project controller has workers, so a
// worker does not wait for one.
//
// A configuration is taken only around the run of an action, never across a callback of the project
// manager (beforeApply, beforeUpgrade), so a holder never asks for a second one. The reads and the
// revision edits of the client go through the storage of the configuration of the client itself, which
// is safe for concurrent use, and so does discovery.
type configPool chan *action.Configuration

func newConfigPool(confs []*action.Configuration) configPool {
	pool := make(configPool, len(confs))
	for _, conf := range confs {
		pool <- conf
	}
	return pool
}

// take waits for a free configuration, or for the end of ctx.
func (p configPool) take(ctx context.Context) (*action.Configuration, error) {
	select {
	case conf := <-p:
		return conf, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("wait for a free Helm configuration: %w", ctx.Err())
	}
}

// put returns a configuration taken from the pool.
func (p configPool) put(conf *action.Configuration) {
	p <- conf
}

// withAction runs fn with a configuration of the pool, or with the configuration of the client when it
// has no pool (a client made for a test).
func (c *Client) withAction(ctx context.Context, fn func(conf *action.Configuration) error) error {
	if c.actions == nil {
		return fn(c.conf)
	}
	conf, err := c.actions.take(ctx)
	if err != nil {
		return err
	}
	defer c.actions.put(conf)
	return fn(conf)
}

// releaseLocks keeps the releases that a release or a delete of the client works on, so that two of
// them never run on one release at once. The project controller does not give a project to two workers
// at a time; the lock keeps that true for the release whatever calls the client. It is taken by the
// public entries that write a release (Upgrade, UpgradeManifests, Delete) and never from a callback of
// the project manager, which runs under it.
type releaseLocks struct {
	mu   sync.Mutex
	held map[string]*releaseLock
}

type releaseLock struct {
	sync.Mutex
	// waiters counts the holder and the callers waiting for the lock; the lock goes with the last one.
	waiters int
}

// lock waits for the lock of the release and returns its unlock.
func (l *releaseLocks) lock(rel string) func() {
	l.mu.Lock()
	if l.held == nil {
		l.held = make(map[string]*releaseLock)
	}
	entry, ok := l.held[rel]
	if !ok {
		entry = new(releaseLock)
		l.held[rel] = entry
	}
	entry.waiters++
	l.mu.Unlock()

	entry.Lock()
	return func() {
		entry.Unlock()
		l.mu.Lock()
		entry.waiters--
		if entry.waiters == 0 {
			delete(l.held, rel)
		}
		l.mu.Unlock()
	}
}
