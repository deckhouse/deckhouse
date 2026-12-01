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

package template_tests

import (
	"github.com/deckhouse/deckhouse/go_lib/machinetemplate/providertest/fixture"
)

// yandexSuite is the input the machine-template harness runs on. The fixture carries every field
// the yandex template reads, so a render here is a render of a real InstanceClass.
func yandexData() fixture.Data {
	return fixture.Data{
		ProviderConfig: map[string]any{
			"instanceClassDefaults":       map[string]any{"imageID": "fd8default"},
			"zoneToSubnetIdMap":           map[string]any{fixture.Zone: "e9bsubnet"},
			"sshKey":                      "ssh-ed25519 AAAA",
			"nodeNetworkCIDR":             "10.222.0.0/16",
			"shouldAssignPublicIPAddress": false,
			"labels":                      map[string]any{"env": "test"},
		},
		InstanceClass: map[string]any{
			"platformID":            "standard-v3",
			"cores":                 float64(4),
			"coreFraction":          float64(20),
			"memory":                float64(8192),
			"gpus":                  float64(0),
			"diskType":              "network-ssd",
			"diskSizeGB":            float64(80),
			"imageID":               "fd8image",
			"mainSubnet":            "e9bmain",
			"assignPublicIPAddress": true,
			"additionalSubnets":     []any{"e9badd1"},
			"preemptible":           false,
			"additionalLabels":      map[string]any{"class": "test"},
			"networkType":           "SoftwareAccelerated",
		},
	}
}
