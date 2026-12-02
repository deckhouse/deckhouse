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

package providercheck

import (
	"sync"
	"time"
)

// deletedChecks records when checks were deleted, so that the controller waits recreateDelay
// before it creates a deleted check again. It lives in memory: after a restart of the controller
// a missing check is created at once, which only a deletion within the last seconds would mind.
// It is safe for the concurrent workers of the controller.
type deletedChecks struct {
	mu sync.Mutex
	at map[string]time.Time
}

func newDeletedChecks() *deletedChecks {
	return &deletedChecks{at: map[string]time.Time{}}
}

func (d *deletedChecks) record(name string, at time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.at[name] = at
}

// remaining returns how long the check named name must still not be created, zero if it may be.
func (d *deletedChecks) remaining(name string, now time.Time) time.Duration {
	d.mu.Lock()
	defer d.mu.Unlock()
	at, ok := d.at[name]
	if !ok {
		return 0
	}
	wait := recreateDelay - now.Sub(at)
	if wait <= 0 {
		delete(d.at, name)
		return 0
	}
	return wait
}

func (d *deletedChecks) forget(name string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.at, name)
}
