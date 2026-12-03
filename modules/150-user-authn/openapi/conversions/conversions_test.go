/*
Copyright 2024 Flant JSC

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

package conversions

import (
	"testing"

	"github.com/deckhouse/deckhouse/go_lib/configtools/conversion"
)

func TestUserAuthnConversions(t *testing.T) {
	conversions := "."
	cases := []struct {
		name            string
		settings        string
		expected        string
		currentVersion  int
		expectedVersion int
	}{
		{
			name: "should convert from 1 to 2 version",
			settings: `
publishAPI:
  enable: true
`,
			expected: `
publishAPI:
  enabled: true
`,
			currentVersion:  1,
			expectedVersion: 2,
		},
		{
			name:            "should convert idTokenTTL 168h from 2 to 3 version",
			settings:        "idTokenTTL: 168h\n",
			expected:        "idTokenTTL: 5h59m\n",
			currentVersion:  2,
			expectedVersion: 3,
		},
		{
			name:            "should convert idTokenTTL 6h from 2 to 3 version",
			settings:        "idTokenTTL: 6h\n",
			expected:        "idTokenTTL: 5h59m\n",
			currentVersion:  2,
			expectedVersion: 3,
		},
		{
			name:            "should convert idTokenTTL 24h0m0s from 2 to 3 version",
			settings:        "idTokenTTL: 24h0m0s\n",
			expected:        "idTokenTTL: 5h59m\n",
			currentVersion:  2,
			expectedVersion: 3,
		},
		{
			name:            "should convert idTokenTTL 360m from 2 to 3 version",
			settings:        "idTokenTTL: 360m\n",
			expected:        "idTokenTTL: 5h59m\n",
			currentVersion:  2,
			expectedVersion: 3,
		},
		{
			name:            "should convert idTokenTTL 21600s from 2 to 3 version",
			settings:        "idTokenTTL: 21600s\n",
			expected:        "idTokenTTL: 5h59m\n",
			currentVersion:  2,
			expectedVersion: 3,
		},
		{
			name:            "should convert idTokenTTL 5h59m from 2 to 3 version",
			settings:        "idTokenTTL: 5h59m\n",
			expected:        "idTokenTTL: 5h59m\n",
			currentVersion:  2,
			expectedVersion: 3,
		},
		{
			name:            "should convert idTokenTTL 5h59m59s from 2 to 3 version",
			settings:        "idTokenTTL: 5h59m59s\n",
			expected:        "idTokenTTL: 5h59m59s\n",
			currentVersion:  2,
			expectedVersion: 3,
		},
		// Dex took a zero idTokenTTL for 24 hours, and the templates took an empty one for the default.
		{
			name:            "should convert idTokenTTL 0s from 2 to 3 version",
			settings:        "idTokenTTL: 0s\n",
			expected:        "idTokenTTL: 5h59m\n",
			currentVersion:  2,
			expectedVersion: 3,
		},
		{
			name:            "should convert idTokenTTL 0h0m0s from 2 to 3 version",
			settings:        "idTokenTTL: 0h0m0s\n",
			expected:        "idTokenTTL: 5h59m\n",
			currentVersion:  2,
			expectedVersion: 3,
		},
		// A zero idTokenTTL must stay within refreshTokenAbsoluteLifetime, which it had to in 1.77 as well.
		{
			name:            "should convert idTokenTTL 0s to a shorter refreshTokenAbsoluteLifetime from 2 to 3 version",
			settings:        "idTokenTTL: 0s\nrefreshTokenAbsoluteLifetime: 1h\n",
			expected:        "idTokenTTL: 1h\nrefreshTokenAbsoluteLifetime: 1h\n",
			currentVersion:  2,
			expectedVersion: 3,
		},
		{
			name:            "should convert idTokenTTL 0s to 5h59m under a longer refreshTokenAbsoluteLifetime from 2 to 3 version",
			settings:        "idTokenTTL: 0s\nrefreshTokenAbsoluteLifetime: 5h59m\n",
			expected:        "idTokenTTL: 5h59m\nrefreshTokenAbsoluteLifetime: 5h59m\n",
			currentVersion:  2,
			expectedVersion: 3,
		},
		{
			// Dex took a zero absolute lifetime for no limit; the default applies instead.
			name:            "should remove a zero refreshTokenAbsoluteLifetime next to a zero idTokenTTL from 2 to 3 version",
			settings:        "idTokenTTL: 0s\nrefreshTokenAbsoluteLifetime: 0m\n",
			expected:        "idTokenTTL: 5h59m\n",
			currentVersion:  2,
			expectedVersion: 3,
		},
		{
			name:            "should keep a non-zero idTokenTTL next to a short refreshTokenAbsoluteLifetime from 2 to 3 version",
			settings:        "idTokenTTL: 30m\nrefreshTokenAbsoluteLifetime: 1h\n",
			expected:        "idTokenTTL: 30m\nrefreshTokenAbsoluteLifetime: 1h\n",
			currentVersion:  2,
			expectedVersion: 3,
		},
		{
			name:            "should keep idTokenTTL 10s from 2 to 3 version",
			settings:        "idTokenTTL: 10s\n",
			expected:        "idTokenTTL: 10s\n",
			currentVersion:  2,
			expectedVersion: 3,
		},
		{
			name:            "should convert idTokenTTL 359m from 2 to 3 version",
			settings:        "idTokenTTL: 359m\n",
			expected:        "idTokenTTL: 359m\n",
			currentVersion:  2,
			expectedVersion: 3,
		},
		{
			name:            "should convert idTokenTTL 1h from 2 to 3 version",
			settings:        "idTokenTTL: 1h\n",
			expected:        "idTokenTTL: 1h\n",
			currentVersion:  2,
			expectedVersion: 3,
		},
		{
			name:            "should convert idTokenTTL 10m from 2 to 3 version",
			settings:        "idTokenTTL: 10m\n",
			expected:        "idTokenTTL: 10m\n",
			currentVersion:  2,
			expectedVersion: 3,
		},
		{
			name:            "should keep settings without idTokenTTL from 2 to 3 version",
			settings:        "publishAPI:\n  enabled: true\n",
			expected:        "publishAPI:\n  enabled: true\n",
			currentVersion:  2,
			expectedVersion: 3,
		},
		{
			name:            "should apply both conversions from 1 to 3 version",
			settings:        "publishAPI:\n  enable: true\nidTokenTTL: 168h\n",
			expected:        "publishAPI:\n  enabled: true\nidTokenTTL: 5h59m\n",
			currentVersion:  1,
			expectedVersion: 3,
		},
		{
			name:            "should rename staticUsers2FA to twoFactor from 3 to 4 version",
			settings:        "staticUsers2FA:\n  enabled: true\n  issuerName: Corp\n",
			expected:        "twoFactor:\n  enabled: true\n  issuerName: Corp\n",
			currentVersion:  3,
			expectedVersion: 4,
		},
		{
			name:            "should keep the other settings when renaming staticUsers2FA from 3 to 4 version",
			settings:        "publishAPI:\n  enabled: true\nstaticUsers2FA:\n  enabled: false\n",
			expected:        "publishAPI:\n  enabled: true\ntwoFactor:\n  enabled: false\n",
			currentVersion:  3,
			expectedVersion: 4,
		},
		{
			name:            "should keep settings without staticUsers2FA from 3 to 4 version",
			settings:        "publishAPI:\n  enabled: true\n",
			expected:        "publishAPI:\n  enabled: true\n",
			currentVersion:  3,
			expectedVersion: 4,
		},
		{
			name:            "should apply every conversion from 1 to 4 version",
			settings:        "publishAPI:\n  enable: true\nidTokenTTL: 168h\nstaticUsers2FA:\n  enabled: true\n",
			expected:        "publishAPI:\n  enabled: true\nidTokenTTL: 5h59m\ntwoFactor:\n  enabled: true\n",
			currentVersion:  1,
			expectedVersion: 4,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := conversion.TestConvert(c.settings, c.expected, conversions, c.currentVersion, c.expectedVersion)
			if err != nil {
				t.Error(err)
			}
		})
	}
}
