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

package resolution

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/engine/lifecycle/model"
	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/registry"
)

// registryResult completes a lookup without a registry server.
type registryResult struct {
	digest string
	err    error
}

// GetImageDigest returns the configured reply.
func (f registryResult) GetImageDigest(context.Context, registry.Remote, string, string) (string, error) {
	return f.digest, f.err
}

// TestResolutionRefresh keeps the previous verdict while refreshing and consumes Done once.
func TestResolutionRefresh(t *testing.T) {
	var r Resolver
	defer r.Stop()
	var source model.Source
	finish := func() {
		t.Helper()
		select {
		case result := <-r.Done():
			r.Finish(result)
		case <-time.After(time.Second * 5):
			t.Fatal("lookup did not complete")
		}
		require.Nil(t, r.Done())
	}
	failure := errors.New("unavailable")
	r.Resolve(t.Context(), registryResult{err: failure}, source, "pr-123")
	require.Zero(t, r.Result())
	finish()
	require.Empty(t, r.Result().Version)
	require.ErrorIs(t, r.Result().Err, failure)

	digest := "sha256:" + strings.Repeat("a", 64)
	r.Resolve(t.Context(), registryResult{digest: digest}, source, "pr-123")
	r.Resolve(t.Context(), registryResult{err: failure}, source, "pr-123")
	require.ErrorIs(t, r.Result().Err, failure)
	finish()
	require.Equal(t, Result{Version: registry.DevVersion(digest)}, r.Result())
	r.Stop()
	require.Zero(t, r.Result())
}
