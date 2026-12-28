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

import (
	"fmt"
	"strings"

	"github.com/Masterminds/semver/v3"

	"github.com/deckhouse/deckhouse/go_lib/dependency/requirements"
)

// SystemNamespacesPSSConstraints lists the constraints rendered by pss_constraints.
// Restricted adds to Baseline, so a complete audit covers both standards.
var SystemNamespacesPSSConstraints = map[string][]string{
	"baseline": {
		"D8AllowedCapabilities", "D8AllowedHostPaths", "D8AllowedProcMount",
		"D8AllowedSeccompProfiles", "D8AllowedSysctls", "D8AppArmor",
		"D8HostNetwork", "D8HostProcesses", "D8PrivilegedContainer", "D8SeLinux",
	},
	"restricted": {
		"D8AllowPrivilegeEscalation", "D8AllowedCapabilities", "D8AllowedSeccompProfiles",
		"D8AllowedUsers", "D8AllowedVolumeTypes",
	},
}

const SystemNamespacesPSSKey = "systemNamespacesPSSRestrictedReady"

func init() {
	requirements.RegisterCheck(SystemNamespacesPSSKey, checkSystemNamespacesPSS)
}

func checkSystemNamespacesPSS(required string, getter requirements.ValueGetter) (bool, error) {
	if required != "true" {
		return false, fmt.Errorf("invalid %s requirement value %q", SystemNamespacesPSSKey, required)
	}
	// The installed 1.79 release checks the audit before switching to 1.80.
	// This build no longer produces migration evidence. Fail closed if we
	// cannot confirm that the transition has already happened.
	rawVersion, _ := getter.Get("global.deckhouseVersion")
	installed, _ := rawVersion.(string)
	v, err := semver.StrictNewVersion(strings.TrimPrefix(installed, "v"))
	if err != nil || v.Major() < 1 || (v.Major() == 1 && v.Minor() < 80) {
		return false, fmt.Errorf("cannot confirm the system namespace PSS migration for installed version %q", installed)
	}
	return true, nil
}
