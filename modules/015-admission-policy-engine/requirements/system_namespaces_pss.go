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
	"time"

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

// Audit results expire even when the hook stops running. Allow for several
// one-minute audit intervals because a full audit can outlast its interval.
const systemNamespacesPSSMaxAuditAge = 10 * time.Minute

type SystemNamespacesPSSAudit struct {
	AuditedAt time.Time
	Problem   string
}

func init() {
	requirements.RegisterCheck(SystemNamespacesPSSKey, checkSystemNamespacesPSS)
}

func checkSystemNamespacesPSS(required string, getter requirements.ValueGetter) (bool, error) {
	if required != "true" {
		return false, fmt.Errorf("invalid %s requirement value %q", SystemNamespacesPSSKey, required)
	}
	// Only installations crossing into 1.79 need the migration check. A new
	// violation after that transition must not block a repair release.
	rawVersion, _ := getter.Get("global.deckhouseVersion")
	if installed, ok := rawVersion.(string); ok {
		v, err := semver.StrictNewVersion(strings.TrimPrefix(installed, "v"))
		if err == nil && (v.Major() > 1 || v.Major() == 1 && v.Minor() >= 79) {
			return true, nil
		}
	}
	raw, _ := getter.Get(SystemNamespacesPSSKey)
	audit, ok := raw.(SystemNamespacesPSSAudit)
	if !ok {
		return false, fmt.Errorf("waiting for the first Pod Security Standards Restricted audit of system namespaces")
	}
	if audit.Problem != "" {
		return false, fmt.Errorf("system namespace PSS Restricted audit: %s", audit.Problem)
	}
	age := time.Since(audit.AuditedAt)
	if audit.AuditedAt.IsZero() || age < 0 || age > systemNamespacesPSSMaxAuditAge {
		return false, fmt.Errorf("waiting for a fresh Pod Security Standards Restricted audit of system namespaces")
	}
	return true, nil
}
