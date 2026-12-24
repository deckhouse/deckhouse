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

package verity

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestDeletedLegacyImage accepts only deleted downloads matching the V1 mapper name.
func TestDeletedLegacyImage(t *testing.T) {
	for _, tc := range []struct {
		name, path string
		want       bool
	}{
		{"log-shipper", "/deckhouse/downloaded/log-shipper/v1.2.2.erofs (deleted)", true},
		{"other", "/deckhouse/downloaded/log-shipper/v1.2.2.erofs (deleted)", false},
		{"legacy", "/deckhouse/downloaded/legacy/v1.erofs", false},
		{"legacy", "/legacy/v1.erofs (deleted)", false},
		{"legacy", "/deckhouse/downloaded/legacy/sub/v1.erofs (deleted)", false},
		{"legacy", "/deckhouse/downloaded/legacy/v1.erofs.verity (deleted)", false},
		{"apps", "/deckhouse/downloaded/apps/v1.erofs (deleted)", false},
		{"modules", "/deckhouse/downloaded/modules/v1.erofs (deleted)", false},
		{"mod@v1", "/deckhouse/downloaded/modules/repo/mod/v1.erofs (deleted)", false},
		{"app@v1", "/deckhouse/downloaded/apps/repo/app/v1.erofs (deleted)", false},
	} {
		image := parseImagePath("  data loop: " + tc.path + "\n  hash device: /dev/loop1\n")
		require.Equal(t, tc.want, deletedLegacyImage(tc.name, image), tc.path)
	}
}
