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

package v1alpha1

import (
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/deckhouse/node-controller/internal/testenv"
)

func rawNGER(name string, spec map[string]any) *unstructured.Unstructured {
	u := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "deckhouse.io/v1alpha1",
			"kind":       "NodeGroupExtensionRequest",
			"metadata":   map[string]any{"name": name},
			"spec":       spec,
		},
	}
	return u
}

func rawNER(name string, spec map[string]any) *unstructured.Unstructured {
	u := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "deckhouse.io/v1alpha1",
			"kind":       "NodeExtensionRequest",
			"metadata":   map[string]any{"name": name},
			"spec":       spec,
		},
	}
	return u
}

func TestNGERAndPerNodeNERSchemasEnforceCELRules(t *testing.T) {
	if !testenv.AssetsAvailable() {
		t.Skip("envtest assets not found; run `make envtest` (or set KUBEBUILDER_ASSETS) to run this test")
	}

	scheme := runtime.NewScheme()
	require.NoError(t, AddToScheme(scheme))

	env, _, c, err := testenv.Start(scheme,
		testenv.NodeManagerCRDPaths(testenv.NodeGroupExtensionRequestCRDFile, testenv.NodeExtensionRequestCRDFile)...)
	require.NoError(t, err)
	t.Cleanup(func() { _ = env.Stop() })

	ctx := t.Context()

	t.Run("NGER accepts wildcard and full patch sections", func(t *testing.T) {
		obj := rawNGER("storage-drbd", map[string]any{
			"nodeGroups": []any{"*"},
			"extensions": []any{
				map[string]any{
					"name":   "drbd",
					"digest": testExtensionDigest,
					"kind":   "SystemExtension",
				},
			},
			"kernel": map[string]any{
				"modules": []any{map[string]any{"name": "drbd", "params": []any{"usermode_helper=disabled"}}},
				"sysctl":  map[string]any{"vm.max_map_count": "1048576"},
			},
			"storage": map[string]any{
				"mounts": []any{
					map[string]any{
						"name":      "drbd-etc",
						"directory": "/var/lib/drbd/etc",
						"bindTo":    "/etc/drbd.d",
						"mode":      "0750",
					},
				},
			},
			"network": map[string]any{
				"interfaces": []any{
					map[string]any{
						"name":  "vlan100",
						"type":  "VLAN",
						"vlan":  map[string]any{"link": "eth0", "id": int64(100)},
						"mtu":   int64(9000),
						"dhcp4": false,
					},
				},
			},
		})
		require.NoError(t, c.Create(ctx, obj))
	})

	t.Run("NGER refuses wildcard combined with named group", func(t *testing.T) {
		obj := rawNGER("bad-wildcard", map[string]any{
			"nodeGroups": []any{"*", "worker"},
			"kernel":     map[string]any{"sysctl": map[string]any{"vm.max_map_count": "1048576"}},
		})
		err := c.Create(ctx, obj)
		require.ErrorContains(t, err, "'*' cannot be combined with named NodeGroups")
	})

	t.Run("NGER refuses empty patch spec", func(t *testing.T) {
		obj := rawNGER("empty-nger", map[string]any{
			"nodeGroups": []any{"worker"},
		})
		err := c.Create(ctx, obj)
		require.ErrorContains(t, err, "at least one of extensions, kernel, storage.mounts or network.interfaces must be set")
	})

	t.Run("NGER accepts default route 0.0.0.0/0, empty networks, and metric; refuses invalid CIDR", func(t *testing.T) {
		ok := rawNGER("default-route-ok", map[string]any{
			"nodeGroups": []any{"worker"},
			"network": map[string]any{
				"interfaces": []any{
					map[string]any{
						"name": "vlan101",
						"type": "VLAN",
						"vlan": map[string]any{"link": "eth0", "id": int64(101)},
						"routes": []any{
							map[string]any{"networks": []any{"0.0.0.0/0"}, "gateway": "10.101.0.1", "metric": int64(2000)},
							map[string]any{"gateway": "10.101.0.2", "metric": int64(2100)},
						},
					},
				},
			},
		})
		require.NoError(t, c.Create(ctx, ok))

		bad := rawNGER("bad-route", map[string]any{
			"nodeGroups": []any{"worker"},
			"network": map[string]any{
				"interfaces": []any{
					map[string]any{
						"name": "vlan102",
						"type": "VLAN",
						"vlan": map[string]any{"link": "eth0", "id": int64(102)},
						"routes": []any{
							map[string]any{"networks": []any{"not-a-cidr"}, "gateway": "10.102.0.1"},
						},
					},
				},
			},
		})
		err := c.Create(ctx, bad)
		require.ErrorContains(t, err, "route networks must be valid CIDRs")
	})

	t.Run("per-node NER accepts nodeName with static IP addresses and forbids changing nodeName", func(t *testing.T) {
		obj := rawNER("worker-0-net", map[string]any{
			"nodeName": "worker-0",
			"network": map[string]any{
				"interfaces": []any{
					map[string]any{
						"name":      "vlan100",
						"type":      "VLAN",
						"vlan":      map[string]any{"link": "eth0", "id": int64(100)},
						"addresses": []any{"10.100.0.11/24"},
					},
				},
			},
		})
		require.NoError(t, c.Create(ctx, obj))

		// Attempt to mutate nodeName -> rejected by CEL immutability rule.
		got := &unstructured.Unstructured{}
		got.SetAPIVersion("deckhouse.io/v1alpha1")
		got.SetKind("NodeExtensionRequest")
		require.NoError(t, c.Get(ctx, client.ObjectKey{Name: "worker-0-net"}, got))
		require.NoError(t, unstructured.SetNestedField(got.Object, "worker-1", "spec", "nodeName"))
		err := c.Update(ctx, got)
		require.ErrorContains(t, err, "nodeName is immutable")
	})

	t.Run("NER enforces legacy XOR per-node branch rules", func(t *testing.T) {
		both := rawNER("bad-both", map[string]any{
			"extension": drbdExtension(),
			"nodeName":  "worker-0",
		})
		require.ErrorContains(t, c.Create(ctx, both), "exactly one of spec.extension (legacy) or spec.nodeName (per-node patch) must be set")

		legacyPlusKernel := rawNER("bad-legacy-kernel", map[string]any{
			"extension": drbdExtension(),
			"kernel":    map[string]any{"sysctl": map[string]any{"vm.max_map_count": "1048576"}},
		})
		require.ErrorContains(t, c.Create(ctx, legacyPlusKernel), "legacy spec.extension cannot be combined with extensions, kernel, storage or network")

		nodePlusSelector := rawNER("bad-node-sel", map[string]any{
			"nodeName":          "worker-0",
			"nodeGroupSelector": map[string]any{"matchNames": []any{"worker"}},
			"kernel":            map[string]any{"sysctl": map[string]any{"vm.max_map_count": "1048576"}},
		})
		require.ErrorContains(t, c.Create(ctx, nodePlusSelector), "per-node spec.nodeName cannot be combined with nodeGroupSelector or nodeSelector")
	})

	t.Run("typed per-node NER serializes without empty selector structs and rejects IPv6", func(t *testing.T) {
		typed := &NodeExtensionRequest{
			ObjectMeta: metav1.ObjectMeta{Name: "worker-typed-0"},
			Spec: NodeExtensionRequestSpec{
				NodeName: "worker-0",
				Kernel:   &ExtensionKernel{Sysctl: map[string]string{"vm.swappiness": "10"}},
				Network: &NodeExtensionNetwork{
					Interfaces: []NodeExtensionNetworkInterface{{
						Name:      "vlan105",
						Type:      "VLAN",
						VLAN:      ExtensionVLAN{Link: "eth0", ID: 105},
						Addresses: []string{"10.105.0.10/24"},
					}},
				},
			},
		}
		require.NoError(t, c.Create(ctx, typed))

		ipv6 := &NodeExtensionRequest{
			ObjectMeta: metav1.ObjectMeta{Name: "worker-ipv6-bad"},
			Spec: NodeExtensionRequestSpec{
				NodeName: "worker-0",
				Network: &NodeExtensionNetwork{
					Interfaces: []NodeExtensionNetworkInterface{{
						Name:      "vlan106",
						Type:      "VLAN",
						VLAN:      ExtensionVLAN{Link: "eth0", ID: 106},
						Addresses: []string{"fd00::10/64"},
					}},
				},
			},
		}
		require.ErrorContains(t, c.Create(ctx, ipv6), "IPv4 CIDRs")
	})
}
