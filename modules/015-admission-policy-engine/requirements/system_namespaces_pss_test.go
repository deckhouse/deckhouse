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

package requirements

import "testing"

type installedVersion string

func (v installedVersion) Get(key string) (any, bool) {
	if key != "global.deckhouseVersion" {
		panic("unexpected requirement lookup: " + key)
	}
	return string(v), v != ""
}

func TestMigrationOnlyOnUpgrade(t *testing.T) {
	for version, want := range map[string]bool{"v1.78.5": false, "unknown": false, "": false, "v1.79.0": false, "1.79.3": false, "v1.80.0": true, "v1.80.1": true, "v1.81.0": true} {
		t.Run(version, func(t *testing.T) {
			passed, err := checkSystemNamespacesPSS("true", installedVersion(version))
			if passed != want || (err == nil) != want {
				t.Fatalf("installed %q: passed=%t, err=%v", version, passed, err)
			}
		})
	}
}
