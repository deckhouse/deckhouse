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

// Package primary answers which primary upstream the nodes actually pull from, as opposed to the one
// RegistryConfig asks for.
//
// The two differ whenever the registry controller holds one: a configured upstream that failed its
// preflight probe leaves every node on the last one that passed, with the credentials it was working
// with. One reader outside the controller needs the difference: the global registry discovery, which
// describes the registry every module renders its images from while the module neither publishes the
// in-cluster address nor leaves the pull path. Described by the configured upstream while another is
// held, every image reference names a host the agents pass through without credentials, and a static
// pod re-pulling its image takes the control plane down with it. The module's drain does not ask: it
// leaves only for the configured upstream, once the controller has accepted it and the nodes pull from
// it, and writes it into `deckhouse-registry`, which the discovery then reads.
//
// Pure, and in the API module beside the types it reads, as are the credential references in the
// v1alpha1 package. Reading the objects is the caller's business. NodeUpstream is here for the same
// reason: the drain reads node layouts with it.
package primary

import (
	"fmt"

	"k8s.io/apimachinery/pkg/api/equality"

	registryv1alpha1 "github.com/deckhouse/deckhouse/go_lib/registry/apis/deckhouse.io/v1alpha1"
)

// Credentials are what the registry controller keeps for the upstream in effect, read back from its
// auth Secret: in go_lib/registry/const terms, the endpoint's under AuthKeyUpstream and mirror j's
// under MirrorAuthKey(AuthKeyUpstream, j), which constant.UpstreamAuth picks out. Each in the stored
// form, the pre-encoded `base64("username:password")`; empty for none.
//
// The status records the held upstream without them on purpose, so this Secret is the only copy.
type Credentials struct {
	Endpoint string         `json:"endpoint,omitempty"`
	Mirrors  map[int]string `json:"mirrors,omitempty"`
}

// InEffect is the upstream to describe the cluster by, and why.
type InEffect struct {
	// Upstream is the upstream, with its credentials inline. Nil when there is none: no upstream is
	// configured, which is what air-gap is asked for with.
	Upstream *registryv1alpha1.Upstream

	// Held reports that Upstream is not the configured one but the one the controller holds, with
	// the credentials it keeps for it. When false, Upstream is the configured one exactly as it was
	// given, credentials and their form included, so nothing changes for a cluster with no hold.
	Held bool

	// Reason says, for a log line, why Upstream is what it is.
	Reason string
}

// Resolve tells the upstream in effect from the configuration, what the controller recorded in its
// status, and the credentials it keeps.
//
//   - No upstream configured: none. The status may still hold one while the cache fills for air-gap,
//     and that is the upstream the user is removing, usually because it is going away.
//   - Nothing recorded in effect: the configured upstream. A cluster the module has never laid
//     anything out for runs on the configured one whatever its probe says, so the nodes are on it
//     already.
//   - The configured upstream is the one in effect, same addresses and the same credentials for the
//     endpoint: the configured one, as it was given. The ordinary case.
//   - The credentials kept for the upstream in effect cannot be read: the configured one, for lack of
//     anything to describe the held one with. The caller asks again on its next run.
//   - The auth Secret no longer holds the credentials the status recorded for the upstream in effect:
//     the configured one, likewise. The controller writes the Secret first, then the RegistryNodes,
//     then the status, so this may be a new layout half written, which its next step settles. It may
//     as well be a Secret deleted by hand and rebuilt without the held upstream's credentials, or
//     rewritten, while the nodes stay on the held one. Pairing the held host with the new credentials
//     would describe a registry nothing authenticates to.
//   - Otherwise the controller holds another one, and that one, with the credentials it keeps.
//
// `held` is nil when the auth Secret could not be read.
//
// Not followed: the controller's own fallback to RegistryStorage.spec.upstream when the status
// records nothing. An upgrade from a release without the status field leaves that state, and so does
// a return to `Managed` with the cache: RegistryStorage outlives `Unmanaged` while the RegistryConfig,
// and its status, do not, so until a new upstream passes its probe the controller holds the previous
// period's. The configured upstream is answered then.
func Resolve(config *registryv1alpha1.RegistryConfig, held *Credentials) InEffect {
	configured := config.Spec.Primary.Upstream
	if configured == nil || configured.Host == "" {
		return InEffect{Reason: "no upstream is configured, which asks for air-gap: there is nowhere to go back to"}
	}

	inEffect := config.Status.EffectiveUpstream
	if inEffect == nil || inEffect.Host == "" {
		return InEffect{
			Upstream: configured.DeepCopy(),
			Reason:   "no upstream is in effect yet, so the nodes are given the configured one",
		}
	}

	recordedDigest := config.Status.EffectiveUpstreamAuthDigest
	heldDigest := recordedDigest
	if held != nil {
		heldDigest = (&registryv1alpha1.Auth{Auth: held.Endpoint}).AuthDigest()
	}

	// Only the endpoint's credentials are compared, as in the controller's unchangedUpstream: only the
	// endpoint is probed, so a change to a mirror's credentials is never held, and the configured ones
	// are what the nodes get. Comparing the mirrors' here would report a hold the controller never makes.
	if sameAddresses(configured, inEffect) && configured.Endpoint.Auth.AuthDigest() == heldDigest {
		return InEffect{Upstream: configured.DeepCopy(), Reason: "the configured upstream is in effect"}
	}

	if held == nil {
		return InEffect{
			Upstream: configured.DeepCopy(),
			Reason: fmt.Sprintf("%s is in effect, but its credentials cannot be read, so the configured "+
				"upstream is answered until they can", inEffect.Address()),
		}
	}

	if heldDigest != recordedDigest {
		return InEffect{
			Upstream: configured.DeepCopy(),
			Reason: fmt.Sprintf("%s is in effect, but the credentials kept are no longer the ones recorded "+
				"for it: either the controller is laying out the configured upstream, or "+
				"d8-system/registry-resolved-auth was rebuilt without the held upstream's credentials or "+
				"rewritten", inEffect.Address()),
		}
	}

	destination := inEffect.DeepCopy()
	destination.Endpoint.Auth = encoded(held.Endpoint)
	for j := range destination.Mirrors {
		destination.Mirrors[j].Auth = encoded(held.Mirrors[j])
	}

	return InEffect{
		Upstream: destination,
		Held:     true,
		Reason: fmt.Sprintf("the controller holds %s rather than the configured %s",
			inEffect.Address(), configured.Address()),
	}
}

// NodeUpstream is the upstream backend of a node's layout, as the addresses of an Upstream without
// any credentials or references to them; nil when the node has none, as in an air-gapped cluster.
func NodeUpstream(spec *registryv1alpha1.RegistryNodeSpec) *registryv1alpha1.Upstream {
	backend := spec.Backend(registryv1alpha1.BackendUpstream)
	if backend == nil {
		return nil
	}

	upstream := &registryv1alpha1.Upstream{Endpoint: *backend.Endpoint.DeepCopy()}
	upstream.Endpoint.Auth = nil
	for i := range backend.Mirrors {
		mirror := *backend.Mirrors[i].DeepCopy()
		mirror.Auth = nil
		upstream.Mirrors = append(upstream.Mirrors, mirror)
	}

	return upstream
}

// sameAddresses compares two upstreams the way the controller decides whether one needs probing:
// everything but the credentials, which the status and the layouts do not carry.
func sameAddresses(left, right *registryv1alpha1.Upstream) bool {
	if left == nil || right == nil {
		return left == right
	}

	return equality.Semantic.DeepEqual(withoutAuth(left), withoutAuth(right))
}

func withoutAuth(upstream *registryv1alpha1.Upstream) *registryv1alpha1.Upstream {
	stripped := upstream.DeepCopy()
	stripped.Endpoint.Auth = nil
	for i := range stripped.Mirrors {
		stripped.Mirrors[i].Auth = nil
	}

	return stripped
}

// encoded is a stored credential as an Auth, nil for none: an anonymous upstream.
func encoded(value string) *registryv1alpha1.Auth {
	if value == "" {
		return nil
	}

	return &registryv1alpha1.Auth{Auth: value}
}
