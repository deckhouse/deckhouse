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

package quota

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"sigs.k8s.io/yaml"
)

// fakeDiscovery serves the resources it lists, keyed "<resource>.<group>"; a group it has no
// resource of is not served.
type fakeDiscovery map[string]Served

func (d fakeDiscovery) Lookup(group, resource string) (Served, error) {
	if served, ok := d[resource+"."+group]; ok {
		return served, nil
	}
	for key := range d {
		if len(key) > len(group) && key[len(key)-len(group)-1:] == "."+group {
			return ServedResourceMissing, nil
		}
	}
	return ServedGroupNotServed, nil
}

var testDiscovery = fakeDiscovery{
	"pods.":                                       ServedNamespaced,
	"projectnamespaces.deckhouse.io":              ServedNamespaced,
	"projects.deckhouse.io":                       ServedClusterScoped,
	"namespaces.":                                 ServedClusterScoped,
	"ingresses.networking.k8s.io":                 ServedNamespaced,
	"events.events.k8s.io":                        ServedNotCountable,
	"virtualmachines.virtualization.deckhouse.io": ServedNamespaced,
}

func list(keys ...string) corev1.ResourceList {
	out := corev1.ResourceList{}
	for _, key := range keys {
		out[corev1.ResourceName(key)] = resource.MustParse("1")
	}
	return out
}

func TestCheckKeys(t *testing.T) {
	tests := []struct {
		name          string
		hard          corev1.ResourceList
		old           corev1.ResourceList
		denied        int
		warnings      int
		notServed     []string
		deniedSubstr  string
		warningSubstr string
	}{
		{name: "standard keys", hard: list("cpu", "memory", "requests.cpu", "limits.memory", "pods", "services.loadbalancers", "requests.storage", "configmaps")},
		{name: "class and extended keys", hard: list("fast.storageclass.storage.k8s.io/requests.storage", "fast.storageclass.storage.k8s.io/persistentvolumeclaims",
			"gpu.deviceclass.resource.k8s.io/devices", "requests.nvidia.com/gpu", "requests.hugepages-2Mi")},
		{name: "count of a namespaced resource", hard: list("count/pods", "count/ingresses.networking.k8s.io", "count/projectnamespaces.deckhouse.io")},
		{name: "the alias", hard: list("projectNamespaces")},
		{name: "the alias next to its key", hard: list("projectNamespaces", "count/projectnamespaces.deckhouse.io"), denied: 1, deniedSubstr: "same limit"},
		{name: "resourcequotas", hard: list("resourcequotas"), denied: 1, deniedSubstr: "d8-project-quota"},
		{name: "count of resourcequotas", hard: list("count/resourcequotas"), denied: 1},
		{name: "count of a cluster-scoped resource", hard: list("count/namespaces", "count/projects.deckhouse.io"), denied: 2, deniedSubstr: "cluster-scoped"},
		{name: "a typo in a served group", hard: list("count/projectnamespace.deckhouse.io"), denied: 1, deniedSubstr: "spelling"},
		{name: "a resource the controller cannot count", hard: list("count/events.events.k8s.io"), denied: 1, deniedSubstr: "verbs"},
		{name: "a group not served yet", hard: list("count/dexclients.deckhouse.example"), warnings: 1, notServed: []string{"count/dexclients.deckhouse.example"}},
		{name: "the reserved prefix", hard: list("projectquota.deckhouse.io/anything"), denied: 1, deniedSubstr: "reserved"},
		{name: "the keys of virtual machines", hard: list("virtualmachines.virtualization.deckhouse.io/cores", "virtualmachines.virtualization.deckhouse.io/cpu",
			"virtualmachines.virtualization.deckhouse.io/memory", "virtualmachines.virtualization.deckhouse.io/gpus", "h100.gpuclass.virtualization.deckhouse.io/gpus")},
		{name: "virtual machines and pods limited at once", hard: list("virtualmachines.virtualization.deckhouse.io/cores", "requests.cpu"), warnings: 1},
		{name: "the keys of load balancers", hard: list("default.loadbalancerclass.network.deckhouse.io/services", "l2.loadbalancerclass.network.deckhouse.io/addresses",
			"bgp.loadbalancerpool.network.deckhouse.io/addresses", "loadbalancers.network.deckhouse.io/addresses")},
		{name: "a family not counted yet", hard: list("virtualmachines.virtualization.deckhouse.io/disks", "default.loadbalancerclass.network.deckhouse.io/ports"),
			denied: 2, deniedSubstr: "family"},
		{name: "count of virtual machines is a plain count key", hard: list("count/virtualmachines.virtualization.deckhouse.io")},
		{name: "an unknown key", hard: list("example.com/widgets"), denied: 1, deniedSubstr: "does not count"},
		{name: "a limit of an extended resource", hard: list("limits.nvidia.com/gpu"), denied: 1},
		{name: "a kept key passes with a warning", hard: list("example.com/widgets", "cpu"), old: list("example.com/widgets"), warnings: 1},
		{name: "a kept key does not let a new one in", hard: list("example.com/widgets", "example.com/gadgets"), old: list("example.com/widgets"), denied: 1, warnings: 1},
		{name: "the alias of load balancers passes with a warning", hard: list("requests.loadbalancers", "cpu"), warnings: 1,
			warningSubstr: "requests.loadbalancers: use services.loadbalancers"},
		{name: "the alias of load balancers next to its key", hard: list("requests.loadbalancers", "services.loadbalancers"), denied: 1, warnings: 1,
			deniedSubstr: "requests.loadbalancers and services.loadbalancers are the same limit; set one of them"},
		{name: "the alias of load balancers next to its key kept", hard: list("requests.loadbalancers", "services.loadbalancers"),
			old: list("requests.loadbalancers", "services.loadbalancers"), warnings: 2, warningSubstr: "the lower one applies"},
		{name: "a key a ResourceQuota refuses", hard: list("loadbalancers"), denied: 1,
			deniedSubstr: "loadbalancers: a ResourceQuota does not accept this key"},
		{name: "a count key whose name is too long for a ResourceQuota", hard: list("count/grantableclusterresourcereferences.multitenancy.deckhouse.io.example"),
			denied: 1, deniedSubstr: "count/grantableclusterresourcereferences.multitenancy.deckhouse.io.example: a ResourceQuota does not accept this key"},
		{name: "a negative limit", hard: corev1.ResourceList{"requests.cpu": resource.MustParse("-1")}, denied: 1,
			deniedSubstr: "requests.cpu: a ResourceQuota does not accept a negative limit"},
		{name: "a fraction of an object count", hard: corev1.ResourceList{"pods": resource.MustParse("1500m")}, denied: 1,
			deniedSubstr: "pods: a ResourceQuota accepts only a whole number"},
		// a project of an earlier release stays writable; the warning says what to use and that the key limits nothing
		{name: "a kept key a ResourceQuota refuses passes with a warning", hard: list("loadbalancers", "cpu"), old: list("loadbalancers"), warnings: 1,
			warningSubstr: "loadbalancers: a ResourceQuota does not accept this key; kept because the object already has it, but left out of the d8-project-quota ResourceQuota"},
		{name: "a kept fraction of a count passes with a warning", hard: corev1.ResourceList{"count/pods": resource.MustParse("0.5")},
			old: corev1.ResourceList{"count/pods": resource.MustParse("0.5")}, warnings: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			check, err := CheckKeys(tt.hard, tt.old, testDiscovery)
			require.NoError(t, err)
			assert.Len(t, check.Denied, tt.denied, "denied: %v", check.Denied)
			assert.Len(t, check.Warnings, tt.warnings, "warnings: %v", check.Warnings)
			assert.Equal(t, tt.notServed, check.NotServed)
			if tt.warningSubstr != "" {
				assert.True(t, slices.ContainsFunc(check.Warnings, func(w string) bool { return strings.Contains(w, tt.warningSubstr) }), "warnings: %v", check.Warnings)
			}
			if tt.deniedSubstr != "" {
				require.NotEmpty(t, check.Denied)
				assert.Contains(t, check.Denied[0], tt.deniedSubstr)
			}
		})
	}
}

func TestCheckKeysWithoutDiscovery(t *testing.T) {
	check, err := CheckKeys(list("count/anything.example.com"), nil, nil)
	require.NoError(t, err)
	assert.Empty(t, check.Denied)
	assert.Empty(t, check.Warnings)
}

// The keys of virtual machines count nothing until the virtualization module is enabled.
func TestCheckKeysOfVirtualMachinesWithoutTheModule(t *testing.T) {
	check, err := CheckKeys(list("virtualmachines.virtualization.deckhouse.io/cores"), nil, fakeDiscovery{})
	require.NoError(t, err)
	assert.Empty(t, check.Denied)
	assert.Equal(t, []string{"virtualmachines.virtualization.deckhouse.io/cores"}, check.NotServed)
}

func TestVMHard(t *testing.T) {
	got := VMHard(list("cpu", "virtualmachines.virtualization.deckhouse.io/cores", "a10.gpuclass.virtualization.deckhouse.io/gpus", "count/virtualmachines.virtualization.deckhouse.io"))
	assert.Equal(t, list("virtualmachines.virtualization.deckhouse.io/cores", "a10.gpuclass.virtualization.deckhouse.io/gpus"), got)
}

func TestCanonical(t *testing.T) {
	hard := corev1.ResourceList{"projectNamespaces": resource.MustParse("3"), "requests.loadbalancers": resource.MustParse("5"), "cpu": resource.MustParse("2")}
	got := Canonical(hard)
	assert.Equal(t, corev1.ResourceList{ProjectNamespacesKey: resource.MustParse("3"), "services.loadbalancers": resource.MustParse("5"), "cpu": resource.MustParse("2")}, got)
	assert.Contains(t, hard, ProjectNamespacesAlias, "the input is left as written")
	assert.Contains(t, hard, LoadBalancersAlias, "the input is left as written")
}

// A stored object may hold an alias and its key at once: the lower limit applies, whichever is which.
func TestCanonicalTakesTheLowerOfAnAliasAndItsKey(t *testing.T) {
	for range 20 { // the order of a map is random
		got := Canonical(corev1.ResourceList{"requests.loadbalancers": resource.MustParse("3"), "services.loadbalancers": resource.MustParse("7"),
			"projectNamespaces": resource.MustParse("9"), ProjectNamespacesKey: resource.MustParse("4")})
		assert.Equal(t, corev1.ResourceList{"services.loadbalancers": resource.MustParse("3"), ProjectNamespacesKey: resource.MustParse("4")}, got)
	}
}

func TestResourceQuotaHard(t *testing.T) {
	got := ResourceQuotaHard(list("cpu", "projectquota.deckhouse.io/x", "virtualmachines.virtualization.deckhouse.io/cores",
		"count/virtualmachines.virtualization.deckhouse.io", "example.com/kept", "requests.loadbalancers"))
	assert.Equal(t, list("cpu", "count/virtualmachines.virtualization.deckhouse.io", "example.com/kept"), got)
}

// The keys and values the API server refuses in a ResourceQuota are left out of the quota, and only
// those: a key no ResourceQuota counts never goes into one, and one the project quota alone refuses
// goes in, as the API server takes it.
func TestResourceQuotaRefusals(t *testing.T) {
	tests := []struct {
		name string
		hard corev1.ResourceList
		want []Refusal
	}{
		{name: "a key without a slash next to standard keys", hard: list("requests.cpu", "requests.memory", "requests.widgets"),
			want: []Refusal{{Key: "requests.widgets", Reason: "a ResourceQuota does not accept this key"}}},
		{name: "every refused key, sorted", hard: corev1.ResourceList{"storage": resource.MustParse("1Gi"), "pods": resource.MustParse("-1")},
			want: []Refusal{{Key: "pods", Reason: "a ResourceQuota does not accept a negative limit"},
				{Key: "storage", Reason: "a ResourceQuota does not accept this key"}}},
		{name: "a key with two slashes", hard: list("requests.nvidia.com/gpu/a100"),
			want: []Refusal{{Key: "requests.nvidia.com/gpu/a100", Reason: "a ResourceQuota does not accept this key"}}},
		{name: "the keys of the families and the reserved ones stay out of the check", hard: list("virtualmachines.virtualization.deckhouse.io/cores",
			"default.loadbalancerclass.network.deckhouse.io/services", "projectquota.deckhouse.io/x", "virtualmachines.virtualization.deckhouse.io/disks")},
		{name: "keys the project quota alone refuses", hard: list("resourcequotas", "example.com/widgets", "hugepages-2Mi", "requests.hugepages-2Mi")},
		{name: "fractions of keys that are not counts", hard: corev1.ResourceList{"requests.cpu": resource.MustParse("0.5"), "requests.nvidia.com/gpu": resource.MustParse("0.5")}},
		{name: "a whole number written in milli", hard: corev1.ResourceList{"services.loadbalancers": resource.MustParse("2000m")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ResourceQuotaRefusals(tt.hard)
			assert.Equal(t, tt.want, got)
			kept := ResourceQuotaHard(tt.hard)
			for _, refusal := range got {
				assert.NotContains(t, kept, refusal.Key, "a refused key goes into the ResourceQuota")
			}
		})
	}
}

// specQuotaKeys is testdata/spec_quota_keys.yaml, which the tests of the conversion webhook read too.
type specQuotaKeys struct {
	Accepted               []specQuotaKey `json:"accepted"`
	RefusedByResourceQuota []specQuotaKey `json:"refusedByResourceQuota"`
	RefusedByProjectQuota  []specQuotaKey `json:"refusedByProjectQuota"`
}

type specQuotaKey struct {
	Key   string `json:"key"`
	Value any    `json:"value"`
}

func (k specQuotaKey) list(t *testing.T) corev1.ResourceList {
	t.Helper()
	value := "1"
	if k.Value != nil {
		value = fmt.Sprint(k.Value)
	}
	quantity, err := resource.ParseQuantity(value)
	require.NoError(t, err)
	return corev1.ResourceList{corev1.ResourceName(k.Key): quantity}
}

// The keys and values spec.quota may hold, and what the project quota does with them. The tests of the
// conversion webhook check that each of them survives the round trip through deckhouse.io/v1alpha2.
func TestCheckKeysOfTheSharedList(t *testing.T) {
	raw, err := os.ReadFile("testdata/spec_quota_keys.yaml")
	require.NoError(t, err)
	var keys specQuotaKeys
	require.NoError(t, yaml.Unmarshal(raw, &keys))
	require.NotEmpty(t, keys.Accepted)
	require.NotEmpty(t, keys.RefusedByResourceQuota)
	require.NotEmpty(t, keys.RefusedByProjectQuota)

	for _, entry := range keys.Accepted {
		t.Run(fmt.Sprintf("accepted %s=%v", entry.Key, entry.Value), func(t *testing.T) {
			check, err := CheckKeys(entry.list(t), nil, nil)
			require.NoError(t, err)
			assert.Empty(t, check.Denied)
		})
	}
	for _, entry := range keys.RefusedByResourceQuota {
		t.Run(fmt.Sprintf("refused by a ResourceQuota %s=%v", entry.Key, entry.Value), func(t *testing.T) {
			hard := entry.list(t)
			check, err := CheckKeys(hard, nil, nil)
			require.NoError(t, err)
			assert.NotEmpty(t, check.Denied)
			kept, err := CheckKeys(hard, hard, nil)
			require.NoError(t, err)
			assert.Empty(t, kept.Denied, "a key the object has already is kept")
			assert.NotEmpty(t, kept.Warnings)
			assert.NotEmpty(t, ResourceQuotaRefusals(Canonical(hard)))
		})
	}
	for _, entry := range keys.RefusedByProjectQuota {
		t.Run(fmt.Sprintf("refused by the project quota %s=%v", entry.Key, entry.Value), func(t *testing.T) {
			hard := entry.list(t)
			check, err := CheckKeys(hard, nil, nil)
			require.NoError(t, err)
			assert.NotEmpty(t, check.Denied)
			assert.Empty(t, ResourceQuotaRefusals(Canonical(hard)))
		})
	}
}
