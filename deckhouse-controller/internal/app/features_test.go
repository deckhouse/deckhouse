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

package app

import (
	"os"
	"testing"
)

func TestProtectedControllerAPIEnabled(t *testing.T) {
	for _, tt := range []struct {
		name  string
		value string
		unset bool
		want  bool
	}{
		{name: "pod template without the variable", unset: true},
		{name: "explicitly disabled", value: "false"},
		{name: "empty value", value: ""},
		{name: "enabled", value: "true", want: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(EnvEnableProtectedControllerAPI, tt.value)
			if tt.unset {
				if err := os.Unsetenv(EnvEnableProtectedControllerAPI); err != nil {
					t.Fatal(err)
				}
			}

			if got := ProtectedControllerAPIEnabled(); got != tt.want {
				t.Fatalf("ProtectedControllerAPIEnabled: got %v, want %v", got, tt.want)
			}
		})
	}
}
