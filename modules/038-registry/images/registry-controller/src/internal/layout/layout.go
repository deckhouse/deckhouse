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

// Package layout turns the resolved configuration into the two things the data
// plane actually reads: how the storage operates, and what each node's agent
// should do.
//
// The computation is a pure function of its inputs, with no client and no
// cluster access, because this is where the only conditional transition in the
// whole design lives — dropping the upstream to go air-gap. That transition is
// the one place a mistake cuts every node off from images, so it has to be
// exhaustively testable without a cluster.
package layout

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation"

	registryv1alpha1 "github.com/deckhouse/deckhouse/go_lib/registry/apis/deckhouse.io/v1alpha1"
	constant "github.com/deckhouse/deckhouse/go_lib/registry/const"
)

// Access is how a client reaches the in-cluster storage: where it is, the
// certificate authority that signs its serving certificate, and the read
// credentials.
//
// Sourced by the caller from the storage PKI. Kept as an explicit input so this
// package stays free of any opinion about where PKI comes from.
type Access struct {
	// Addresses are the node addresses the replicas are reachable at, as
	// "host:port".
	//
	// Node addresses rather than the Service name, and this is the one thing about
	// the storage that is easy to get wrong. A node agent runs in the host network
	// and resolves through the host's resolver, where `registry.d8-system.svc` does
	// not exist. That name is a key that identifies the image set — it is what every
	// image reference in the cluster is built from and what the agent matches a
	// request against — but nothing ever dials it. The serving certificate covers
	// these addresses for exactly this reason.
	//
	// Each with the port its replica serves on. See StorageAddresses.
	Addresses []string

	// Leader is the address of the replica that holds the election lease, when it has reported.
	//
	// It becomes the Storage endpoint, which is the only replica an agent asks for the image set
	// before it goes to the upstream. See LeaderAddress for what pointing agents at a follower cost.
	Leader string

	// Previous is the Storage endpoint the node layouts carry now, set by the caller only while
	// there is no Leader. See StorageEndpointInUse.
	//
	// It keeps the endpoint where it is until a new holder of the lease reports. The lease goes
	// empty on every planned handover, because the leader releases it on its way out, and falling
	// back to the first address there rewrote the layout of every node twice for one change of
	// leader — and in between pointed the agents at whichever replica sorts first, which in an
	// air-gapped cluster can be a follower one release behind, answering 404 for an image the
	// cluster holds. The endpoint it keeps is the replica that led a moment ago: the one that
	// holds the set, and, when it is only restarting, the one most likely to take the lease back.
	Previous string

	CA   string
	Auth *registryv1alpha1.Auth
}

// Inputs is everything the layout depends on.
type Inputs struct {
	// Config is the resolved configuration, already validated.
	Config registryv1alpha1.RegistryConfigSpec

	// StorePath is where the store keeps its blobs on a node, as the module mounts it.
	// Reported in the storage spec so that an operator reclaiming the disk is told the
	// directory that actually holds it; empty falls back to the bashible node's path,
	// which is where every cluster predating the second one keeps them.
	StorePath string

	// AppliedUpstream is the upstream currently in effect, as recorded in
	// RegistryConfig.status.effectiveUpstream.
	//
	// This is the last-known-good holder, and it does double duty. When the user
	// removes the upstream to go air-gap, the configuration says "none" while this
	// still says "the old one", which keeps nodes served until the cache is
	// complete. When a changed upstream fails its preflight probe, this is what the
	// cluster stays on.
	AppliedUpstream *registryv1alpha1.Upstream

	// PersistedCredentials are the credentials this module wrote last time, read back
	// from its auth Secret and keyed exactly as they were written.
	//
	// They exist for one case: a held upstream. AppliedUpstream comes from a status, and
	// a status deliberately records addresses without credentials — so the moment the
	// configuration stops supplying them, the only surviving copy is the Secret. Read
	// back here, they are reattached to the upstream that is being held.
	//
	// Without this the hold keeps the address and loses the ability to use it, which is
	// worse than not holding it at all: every node keeps a fallback it cannot
	// authenticate to, so a cache miss stops being slower and becomes a failure, and any
	// image reference naming the upstream by its own name is answered with a 401 the
	// agent has no credentials to avoid — in exactly the state the hold exists for, an
	// air-gap asked for over an incomplete cache.
	PersistedCredentials map[string]registryv1alpha1.Auth

	// UpstreamProbeFailed reports that the configured upstream did not pass its
	// preflight probe, so the cluster must stay on AppliedUpstream — unless NothingApplied.
	//
	// Separated from the probe itself so that this package stays a pure function:
	// the decision is testable without a network, and the probe is testable without
	// a layout.
	UpstreamProbeFailed bool

	// NothingApplied reports that this module has never laid anything out here: RegistryConfig
	// records no effective upstream and no RegistryStorage exists. That is a cluster on its
	// first configuration, and nothing else is: an air-gapped cluster has a nil AppliedUpstream
	// too, but it got there through a storage it still has.
	//
	// It is what a failed probe is judged against. A probe holds the cluster on what it has; a
	// cluster that has nothing has the configured upstream — the one it was installed from, which
	// every node is already pulling through — and holding "the previous one" there handed the
	// nodes an empty store as their only backend.
	NothingApplied bool

	// LeaderFull reports whether the storage leader holds the whole expected set.
	// It gates the air-gap transition.
	LeaderFull bool

	// LeaderCurrent reports that the leader's report was written by the syncer running on its node
	// now, after it read its own store. It gates the air-gap transition beside LeaderFull, and only
	// that: a report left by the previous process says nothing the running one has checked, but it is
	// no reason to fill either, so needSync is still LeaderFull's. See LeaderReportCurrent.
	LeaderCurrent bool

	// UpstreamReferences is how many platform workloads still name the upstream in effect, or
	// nil when they were not counted. The other half of the air-gap gate, and nil withholds it:
	// see SafeToDropUpstream.
	UpstreamReferences *int32

	// FollowersBehind reports that a replica other than the leader does not hold what the leader
	// holds yet. See FollowersBehind in status.go.
	FollowersBehind bool

	// Nodes are the names of the cluster nodes that need an agent layout.
	Nodes []string

	// Routes are the accepted RegistryUpstream objects, already compiled and
	// arbitrated. Always transit, never cached.
	Routes []registryv1alpha1.Route

	// Mirrors are the accepted RegistryMirror objects, already arbitrated, keyed by the node
	// each is laid out for. A node absent here has no mirror.
	//
	// Laid out whatever the backends are: a mirror is asked ahead of them for content named by
	// digest, so it shortens the way to the cache, to the upstream when there is no cache, and to
	// the cache alone in air-gap all the same.
	Mirrors map[string]registryv1alpha1.PrimaryMirror

	// StorageAccess is how agents reach the storage. Required when the cache is
	// enabled, including at least one address.
	StorageAccess Access

	// MaintenanceWindows are the windows of the master node group, used to place the
	// garbage collection when nothing else says where it goes. An operator has already
	// declared those hours safe for disruption, and collecting is a small disruption of
	// exactly that kind.
	MaintenanceWindows []MaintenanceWindow
}

// storePathOf is where this cluster's store keeps its blobs, with the bashible node's
// path as the fallback.
//
// A fallback rather than a requirement, because this is reported rather than acted on: a
// controller that refused to compile a layout over a missing informational field would
// take the cluster's pull path down over a directory name.
func storePathOf(in Inputs) string {
	if in.StorePath == "" {
		return constant.StorePath
	}
	return in.StorePath
}

// Desired is the layout to converge on.
type Desired struct {
	// Storage is the spec of RegistryStorage, or nil when no storage is needed
	// and the object should not exist.
	Storage *registryv1alpha1.RegistryStorageSpec

	// Nodes maps a node name to the layout its agent must apply.
	Nodes map[string]registryv1alpha1.RegistryNodeSpec

	// DropUpstream reports that this reconciliation is the moment the cluster
	// becomes air-gapped: the cache is complete, so the upstream still in effect is
	// removed from both the storage and the node layouts at once.
	//
	// An edge, not a level: it is set only while an upstream is still in effect, so it
	// is false on every pass after the drop has been recorded, after a controller
	// restart in air-gap, and on a cluster that was never anything but air-gapped. A
	// drop pass that fails before the status is written leaves the upstream recorded,
	// so the next pass reports the transition again, which it still is.
	DropUpstream bool

	// HeldUpstream is the upstream still in effect, which is not necessarily the
	// configured one. Reported so the caller can explain to an operator why an
	// upstream they removed is still being used.
	//
	// Carries no credentials: the caller records this and the recorded copy must not be
	// one more place a credential can be read from. Credentials for it are in
	// Credentials under AuthKeyUpstream.
	HeldUpstream *registryv1alpha1.Upstream

	// Credentials are what the references in the layouts above point at, keyed the same
	// way. The caller persists them into the module's auth Secret before applying
	// anything that references them.
	//
	// Returned rather than written here so this stays a pure function, and returned by
	// the same code that writes the references so the two cannot disagree about a key —
	// a mismatch would leave an agent authenticating with nothing and a 401 that says
	// nothing about why.
	Credentials map[string]registryv1alpha1.Auth
}

// Compute derives the desired layout.
//
// The two configuration axes are `Config.Storage.Cache` and whether
// `Config.Primary.Upstream` is set. Three of their four combinations are valid
// and are handled here; the fourth (no cache, no upstream) leaves nodes with no
// source of images and is rejected before it reaches this point.
func Compute(in Inputs) Desired {
	return withReferencedAuth(compute(in))
}

func compute(in Inputs) Desired {
	if in.Config.Mode == registryv1alpha1.ModeUnmanaged {
		// The module owns nothing, so there is nothing to lay out. Note this is not
		// the same as "delete everything": the caller decides what to do with
		// objects that already exist.
		return Desired{}
	}

	desiredUpstream := in.Config.Primary.Upstream

	// The upstream that is actually in effect, which is not necessarily the
	// configured one. Two things can hold the cluster back on the previous
	// upstream, and both matter more than honouring the request promptly:
	//
	//   - the new one failed its preflight probe, so switching would break pulls;
	//   - the configuration asks for air-gap, but the cache cannot stand alone yet.
	//
	// A failed probe holds everywhere except on a cluster this module has not configured yet
	// (Inputs.NothingApplied). There the configured upstream is the one the cluster was
	// installed from — every node is already pulling through it. Holding "the previous one"
	// meant holding nothing: the nodes were handed the store alone, an empty one with no
	// upstream to fill it, which is air-gap with an empty cache. Nor does the probe recover
	// from that by itself: early in a bootstrap it fails on the cluster's DNS not being up yet,
	// and with every pull going to an empty store the DNS image is never pulled.
	//
	// Not judged by a nil AppliedUpstream: an air-gapped cluster has that too, and an upstream
	// that fails its probe must not take it out of air-gap.
	effectiveUpstream := desiredUpstream
	probeHolds := in.UpstreamProbeFailed && !in.NothingApplied
	if probeHolds || effectiveUpstream == nil {
		// Held, so it arrives without credentials: see Inputs.PersistedCredentials.
		effectiveUpstream = withPersistedAuth(in.AppliedUpstream, in.PersistedCredentials)
	}

	if !in.Config.Storage.Cache {
		// The agent forwards straight to the upstream. There is no storage and thus
		// no air-gap to reach, but a failed probe still has to leave the nodes on the
		// upstream that was working: a broken license must not stop them pulling.
		return Desired{
			Nodes:        nodeLayouts(in.Nodes, false, upstreamBackends(effectiveUpstream), in.Routes, in.Mirrors),
			HeldUpstream: effectiveUpstream,
		}
	}

	if len(in.StorageAccess.Addresses) == 0 {
		// The cache is configured but there is nowhere to send anyone. Rather than lay
		// out a cache nobody can reach, the nodes are pointed at the upstream — which is
		// what they would fall back to anyway, only without a round of failures first.
		//
		// Not reachable in practice: the caller refuses to build a layout from an
		// incomplete storage access secret, precisely because this is the input that is
		// expensive to get wrong. Kept because the alternative to a guard here is a
		// controller that panics, and a panicking controller stops reconciling
		// everything else too.
		return Desired{
			Nodes:        nodeLayouts(in.Nodes, false, upstreamBackends(effectiveUpstream), in.Routes, in.Mirrors),
			HeldUpstream: effectiveUpstream,
		}
	}

	// The single conditional transition in the design. Everything else is an
	// idempotent reconfiguration; this one is gated on the LEADER being complete,
	// deliberately not on every replica: followers are filled ahead of time and in
	// parallel, so waiting for all of them would delay the transition without
	// making it safer — and on nothing on the platform still naming the upstream,
	// which a full cache cannot stand in for. SafeToDropUpstream reports the same
	// two halves in status.safeToDropUpstream, so the field cannot claim what is
	// refused here. The leader's completeness counts only as reported by the syncer
	// running on its node now (LeaderCurrent): a restarted leader takes its lease
	// back at once, with the previous process's report still standing.
	//
	// And only while there is an upstream to drop (effectiveUpstream != nil). Once the
	// drop is recorded, AppliedUpstream is nil, nothing is held and the layouts below are
	// the same either way; without this the flag stayed true on every pass for as long as
	// the leader stayed full, and the transition was logged again on each of them.
	wantAirGap := desiredUpstream == nil
	dropUpstream := wantAirGap && effectiveUpstream != nil && in.LeaderFull && in.LeaderCurrent &&
		referencesClear(effectiveUpstream, in.UpstreamReferences)

	heldUpstream := effectiveUpstream
	if dropUpstream {
		heldUpstream = nil
	}

	storage := &registryv1alpha1.RegistryStorageSpec{
		Upstream: heldUpstream,
		Source:   in.Config.Storage.Source,
		Store: registryv1alpha1.StorageStore{
			Path: storePathOf(in),
			Size: in.Config.Storage.Size,
		},
		// The authenticated write endpoint is published on every managed cluster.
		//
		// It used to exist exactly in air-gap, which made the documented order unwalkable: `d8 mirror
		// push` needs the endpoint, the endpoint needed air-gap, and asking for air-gap drops the
		// upstream — so a bundle could never be in the store BEFORE the transition it is meant to make
		// safe. Publishing always also lets an operator put their own modules into any cluster's store.
		//
		// It is a SEPARATE distribution instance over the same data directory, not this one, and that
		// is what makes it possible at all: one instance cannot both proxy an upstream and accept a
		// push — a proxying instance refuses `POST /v2/.../blobs/uploads/` — so publishing through the serving
		// instance would turn a cache into a plain registry.
		Publish: true,

		// And the transition window, which publication used to stand for and no longer can.
		// StoreIsAuthority in the syncer is derived from this, so that how completeness is measured
		// does not change on clusters that merely cache.
		AirGapRequested: wantAirGap,
		// The one switch for copying, for every replica. The leader fills while it is short of the
		// set and there is something to fill it from; the followers replicate while any of them is
		// short of what the leader holds. A change of the set — a release, a module — takes the
		// leader's full report away and so raises it again; once every replica holds the set, it
		// drops and nobody copies anything.
		//
		// The followers used to replicate on every pass regardless, with nothing to tell them they
		// were done: measured on three masters, a full follower ran a pass every half a minute that
		// skipped every reference of the set, at most of a core per follower for as long as the
		// cluster ran.
		NeedSync: (heldUpstream != nil && !in.LeaderFull) || in.FollowersBehind,
		// Resolved here rather than left to each replica, so that every replica agrees on
		// when its turn comes round: three replicas reading the same instruction queue
		// behind one lease, and three replicas each picking their own hour, are different
		// arrangements.
		GarbageCollection: garbageCollection(in),
	}

	upstreams := upstreamBackends(heldUpstream)
	backends := make([]registryv1alpha1.Backend, 0, 1+len(upstreams))
	backends = append(backends, storageBackend(in.StorageAccess))
	backends = append(backends, upstreams...)

	return Desired{
		Storage:      storage,
		Nodes:        nodeLayouts(in.Nodes, true, backends, in.Routes, in.Mirrors),
		DropUpstream: dropUpstream,
		HeldUpstream: heldUpstream,
	}
}

// withReferencedAuth moves every credential out of the derived resources and leaves a
// reference in its place, returning the credentials for the caller to persist.
//
// Keyed by what a credential belongs to rather than by who reads it: every node is handed
// the same credentials, so a per-node key would multiply one secret into as many copies as
// there are nodes and give an agent a reason to read another node's.
func withReferencedAuth(d Desired) Desired {
	credentials := map[string]registryv1alpha1.Auth{}

	backendKey := func(name registryv1alpha1.BackendName) string {
		switch name {
		case registryv1alpha1.BackendStorage:
			return constant.AuthKeyStorage
		case registryv1alpha1.BackendUpstream:
			return constant.AuthKeyUpstream
		default:
			// An upstream declared as its own resource. Its name is unique among them,
			// which is what makes it usable as a key.
			return string(name)
		}
	}

	referenceBackends := func(backends []registryv1alpha1.Backend) {
		for i := range backends {
			key := backendKey(backends[i].Name)
			// Kept before the endpoint is rewritten: the comparison below is against the
			// credentials it had, and by then it has none.
			original := backends[i].Endpoint
			collectAuth(credentials, original, key)
			backends[i].Endpoint = authRef(original, key)
			for j := range backends[i].Mirrors {
				mirrorKey := sharedOrOwnKey(original, backends[i].Mirrors[j], key, j)
				collectAuth(credentials, backends[i].Mirrors[j], mirrorKey)
				backends[i].Mirrors[j] = authRef(backends[i].Mirrors[j], mirrorKey)
			}
		}
	}

	referenceRoutes := func(routes []registryv1alpha1.Route) {
		for i := range routes {
			// Keyed by what the route intercepts, which is the only thing that
			// distinguishes one route from another.
			key := routeAuthKey(routes[i].Match)
			original := routes[i].Endpoint
			collectAuth(credentials, original, key)
			routes[i].Endpoint = authRef(original, key)
			for j := range routes[i].Mirrors {
				mirrorKey := sharedOrOwnKey(original, routes[i].Mirrors[j], key, j)
				collectAuth(credentials, routes[i].Mirrors[j], mirrorKey)
				routes[i].Mirrors[j] = authRef(routes[i].Mirrors[j], mirrorKey)
			}
		}
	}

	referenceMirror := func(mirror *registryv1alpha1.PrimaryMirror) {
		if mirror == nil {
			return
		}
		// Keyed by the object it comes from: every node it is laid out for reads the same key.
		key := mirrorObjectAuthKey(mirror.Name)
		original := mirror.Endpoint
		collectAuth(credentials, original, key)
		mirror.Endpoint = authRef(original, key)
		for j := range mirror.Mirrors {
			mirrorKey := key
			if mirror.Mirrors[j].Auth.Encoded() != original.Auth.Encoded() {
				mirrorKey = mirrorObjectSpareAuthKey(key, j)
			}
			collectAuth(credentials, mirror.Mirrors[j], mirrorKey)
			mirror.Mirrors[j] = authRef(mirror.Mirrors[j], mirrorKey)
		}
	}

	for node, spec := range d.Nodes {
		referenceBackends(spec.Backends)
		referenceRoutes(spec.AdditionalRoutes)
		referenceMirror(spec.PrimaryMirror)
		d.Nodes[node] = spec
	}

	if d.Storage != nil && d.Storage.Upstream != nil {
		// Copied before it is touched: this is the same object the caller passed in as
		// the configured upstream, so replacing its credentials in place would rewrite
		// the input — and the caller would then compare a configuration against itself
		// and conclude nothing had changed.
		d.Storage.Upstream = d.Storage.Upstream.DeepCopy()
		upstream := d.Storage.Upstream
		originalUpstream := upstream.Endpoint
		collectAuth(credentials, originalUpstream, constant.AuthKeyUpstream)
		upstream.Endpoint = authRef(originalUpstream, constant.AuthKeyUpstream)
		for j := range upstream.Mirrors {
			key := sharedOrOwnKey(originalUpstream, upstream.Mirrors[j], constant.AuthKeyUpstream, j)
			collectAuth(credentials, upstream.Mirrors[j], key)
			upstream.Mirrors[j] = authRef(upstream.Mirrors[j], key)
		}
	}

	if d.HeldUpstream != nil {
		// Recorded for an operator to read, so it keeps the addresses and loses the
		// credentials outright — a reference here would only invite something to
		// resolve it, and nothing needs to.
		held := d.HeldUpstream.DeepCopy()
		collectAuth(credentials, held.Endpoint, constant.AuthKeyUpstream)
		held.Endpoint.Auth = nil
		for j := range held.Mirrors {
			collectAuth(credentials, held.Mirrors[j], mirrorAuthKey(constant.AuthKeyUpstream, j))
			held.Mirrors[j].Auth = nil
		}
		d.HeldUpstream = held
	}

	if len(credentials) > 0 {
		d.Credentials = credentials
	}
	return d
}

// authRef replaces credentials with a reference to where they are kept.
//
// Applied to every endpoint of every resource this module derives. Those resources are
// cluster-scoped, and the agent's role is bound to the `system:nodes` group, so a
// credential written into one of them is readable through the API by every kubelet in the
// cluster — including the credentials of registries that node never pulls from.
func authRef(endpoint registryv1alpha1.Endpoint, key string) registryv1alpha1.Endpoint {
	out := *endpoint.DeepCopy()
	if out.Auth.IsEmpty() {
		out.Auth = nil
		return out
	}
	out.Auth = &registryv1alpha1.Auth{
		SecretRef: &registryv1alpha1.AuthSecretRef{
			Name: constant.AuthSecretName,
			Key:  key,
		},
	}
	return out
}

// sharedOrOwnKey decides whether a mirror needs a key of its own.
//
// Mirrors of one backend can each need different credentials, so they cannot simply share
// the backend's key. But the in-cluster cache is the opposite case: every replica is a
// mirror of the same store and every one of them takes the same read credentials, and
// giving each its own key would write one credential into the Secret as many times as
// there are masters.
func sharedOrOwnKey(
	endpoint, mirror registryv1alpha1.Endpoint, baseKey string, index int,
) string {
	if mirror.Auth.Encoded() == endpoint.Auth.Encoded() {
		return baseKey
	}
	return mirrorAuthKey(baseKey, index)
}

// routeAuthKey keys a route's credentials by its match, written the way a Secret key can
// carry it: a port's ':' becomes '_', which no match contains. A match too long to fit a
// key with a mirror's suffix is keyed by its digest, under a prefix no match key has.
func routeAuthKey(match string) string {
	key := "route-" + strings.ReplaceAll(match, ":", "_")
	if len(key)+len(mirrorAuthKey("", 99)) <= validation.DNS1123SubdomainMaxLength {
		return key
	}
	sum := sha256.Sum256([]byte(match))
	return "route_" + hex.EncodeToString(sum[:16])
}

// mirrorObjectAuthKey keys a RegistryMirror's credentials by the object's name. A name too long to
// fit a key with a mirror's suffix is keyed by its digest, under a prefix no name key has: object
// names contain no '_'.
func mirrorObjectAuthKey(name string) string {
	key := "registrymirror-" + name
	if len(key)+len(mirrorObjectSpareAuthKey("", 99)) <= validation.DNS1123SubdomainMaxLength {
		return key
	}
	sum := sha256.Sum256([]byte(name))
	return "registrymirror_" + hex.EncodeToString(sum[:16])
}

// mirrorObjectSpareAuthKey keys the own credentials of a RegistryMirror's spare address.
//
// Not mirrorAuthKey: its `-mirror-<N>` suffix is something an object name can end with, so the
// spare address of `eu` and the mirror `eu-mirror-0` would share `registrymirror-eu-mirror-0`, and
// whichever node the layout loop met last would decide whose credentials both groups of nodes send.
// An object name never contains '_', so a suffix after one cannot be part of a name.
func mirrorObjectSpareAuthKey(base string, index int) string {
	return fmt.Sprintf("%s_spare-%d", base, index)
}

// mirrorAuthKey keys a mirror's own credentials. Mirrors serve the same content but can
// each need different credentials, so they cannot share one key.
//
// The format is go_lib's, constant.MirrorAuthKey: the keys of the upstream held in
// RegistryConfig.status are read back by the module's drain and the global registry discovery,
// which have no reference to follow to them.
func mirrorAuthKey(base string, index int) string {
	return constant.MirrorAuthKey(base, index)
}

// collectAuth records an endpoint's credentials under the key its reference will use.
func collectAuth(into map[string]registryv1alpha1.Auth, endpoint registryv1alpha1.Endpoint, key string) {
	if endpoint.Auth.IsEmpty() {
		return
	}
	into[key] = *endpoint.Auth.DeepCopy()
}

// garbageCollection compiles the collection instruction the replicas act on.
func garbageCollection(in Inputs) *registryv1alpha1.GarbageCollection {
	configured := in.Config.Storage.GarbageCollection

	// Enabled unless it was explicitly turned off. A store nothing ever reclaims fills and
	// then stops being able to pull, which is not a state to arrive at by omission.
	enabled := true
	schedule := ""
	if configured != nil {
		enabled = configured.Enabled
		schedule = configured.Schedule
	}

	return &registryv1alpha1.GarbageCollection{
		Enabled:  enabled,
		Schedule: GarbageCollectionSchedule(schedule, in.MaintenanceWindows),
	}
}

// storageBackend describes the in-cluster cache as one backend: the leader as its
// endpoint, every other replica as a mirror.
//
// The endpoint is the only replica an agent asks. For the image set it goes to the Storage
// endpoint and then to the upstream, and never to a mirror of the Storage backend: a follower
// can be behind the leader, and asking it after the leader would only add a request that answers
// 404 or a stale tag. So which replica is the endpoint decides what a node can pull, and in an
// air-gapped cluster, where there is no upstream behind it, a node is exactly as available as
// that one replica.
//
// The mirrors are there for the agent to recognise a replica's own address, not to pull from: a
// request that names a replica by its host is still the image set, and is rewritten onto the
// endpoint and the upstream like any other. That is also why the replicas are mirrors of a single
// backend rather than several backends: a backend is a distinct source of images, and these are
// one source reachable in several places.
func storageBackend(access Access) registryv1alpha1.Backend {
	endpoint := func(address string) registryv1alpha1.Endpoint {
		return registryv1alpha1.Endpoint{
			Scheme: registryv1alpha1.SchemeHTTPS,
			Host:   address,
			Path:   constant.Path,
			CA:     access.CA,
			Auth:   access.Auth,
		}
	}

	primary := StorageEndpoint(access)

	backend := registryv1alpha1.Backend{
		Name:     registryv1alpha1.BackendStorage,
		Endpoint: endpoint(primary),
	}
	for _, address := range access.Addresses {
		if address != primary {
			backend.Mirrors = append(backend.Mirrors, endpoint(address))
		}
	}
	return backend
}

// StorageEndpoint is the replica the nodes read the image set from, the endpoint of the Storage
// backend, as one of access.Addresses; "" without addresses. The Service named after the in-cluster
// key leads pods to the same replica, from this same answer, so that a pod never reads from another
// replica than the nodes do: not from a follower, and not from nowhere while the nodes have one.
//
// The leader. The leader is the replica whose completeness authorized dropping the upstream, so it
// is the one that holds the set; a follower one image behind answers 404 for an image the cluster
// holds, and a 404 from the Storage endpoint is final.
//
// Without a leader, the endpoint the nodes already have, for as long as that replica is still one
// of the addresses: the lease is empty for the whole of a planned handover, and moving the endpoint
// there only to move it again once the new leader reports rewrote every node's layout twice and, in
// between, could hand them a follower. See Access.Previous.
//
// Only with neither, the given order: some endpoint is needed, and serving no storage backend at
// all is worse than an imperfect first choice. That is a cache turned on a moment ago, or a replica
// that has left the cluster along with its master.
//
// Matched by host: the leader's address is what it reported, and the nodes' endpoint is what an
// earlier layout wrote, and either may be spelled or have its port chosen differently from the
// addresses here — the port above all, while the replicas move to the one they serve on now. See
// StorageAddresses.
func StorageEndpoint(access Access) string {
	if len(access.Addresses) == 0 {
		return ""
	}
	// among is the address here of the replica a candidate names, or "" when it names none of them.
	among := func(candidate string) string {
		for _, address := range access.Addresses {
			if sameHost(address, candidate) {
				return address
			}
		}
		return ""
	}

	if address := among(access.Leader); address != "" {
		return address
	}
	if address := among(access.Previous); address != "" {
		return address
	}
	return access.Addresses[0]
}

// withPersistedAuth gives a held upstream back the credentials it was working with.
//
// A held upstream comes from RegistryConfig.status, which records addresses and not
// credentials — deliberately, so a status is not one more place to read a license from. The
// surviving copy is the Secret this module wrote, and this is where it goes back on, under the
// same keys withReferencedAuth used to write it: the endpoint under AuthKeyUpstream, mirror j
// under its own key.
//
// Only ever fills what is empty. A configured upstream arrives with its own credentials and
// must keep them; this exists for the one that does not have any left.
func withPersistedAuth(
	upstream *registryv1alpha1.Upstream, persisted map[string]registryv1alpha1.Auth,
) *registryv1alpha1.Upstream {
	if upstream == nil || len(persisted) == 0 {
		return upstream
	}

	fill := func(endpoint *registryv1alpha1.Endpoint, key string) {
		if !endpoint.Auth.IsEmpty() {
			return
		}
		if auth, ok := persisted[key]; ok && !auth.IsEmpty() {
			endpoint.Auth = auth.DeepCopy()
		}
	}

	// Copied, because the caller passed in an object it also compares against: filling
	// this in place would rewrite the recorded upstream and the comparison would then be
	// against itself.
	out := upstream.DeepCopy()
	fill(&out.Endpoint, constant.AuthKeyUpstream)
	for j := range out.Mirrors {
		fill(&out.Mirrors[j], mirrorAuthKey(constant.AuthKeyUpstream, j))
	}
	return out
}

func upstreamBackends(upstream *registryv1alpha1.Upstream) []registryv1alpha1.Backend {
	if upstream == nil {
		return nil
	}
	return []registryv1alpha1.Backend{{
		Name:     registryv1alpha1.BackendUpstream,
		Endpoint: *upstream.Endpoint.DeepCopy(),
		Mirrors:  deepCopyEndpoints(upstream.Mirrors),
	}}
}

func nodeLayouts(
	nodes []string, cache bool, backends []registryv1alpha1.Backend, routes []registryv1alpha1.Route,
	mirrors map[string]registryv1alpha1.PrimaryMirror,
) map[string]registryv1alpha1.RegistryNodeSpec {
	if len(nodes) == 0 {
		return nil
	}

	out := make(map[string]registryv1alpha1.RegistryNodeSpec, len(nodes))
	for _, node := range nodes {
		// Every node gets its own copy. They are identical today, but they are
		// separate objects and must not share backing arrays: a future per-node
		// difference would otherwise mutate every other node's layout.
		spec := registryv1alpha1.RegistryNodeSpec{
			Cache:            cache,
			Backends:         deepCopyBackends(backends),
			AdditionalRoutes: deepCopyRoutes(routes),
		}
		if mirror, ok := mirrors[node]; ok {
			spec.PrimaryMirror = mirror.DeepCopy()
		}
		out[node] = spec
	}
	return out
}

func deepCopyBackends(in []registryv1alpha1.Backend) []registryv1alpha1.Backend {
	if in == nil {
		return nil
	}
	out := make([]registryv1alpha1.Backend, len(in))
	for i := range in {
		in[i].DeepCopyInto(&out[i])
	}
	return out
}

func deepCopyRoutes(in []registryv1alpha1.Route) []registryv1alpha1.Route {
	if in == nil {
		return nil
	}
	out := make([]registryv1alpha1.Route, len(in))
	for i := range in {
		in[i].DeepCopyInto(&out[i])
	}
	return out
}

func deepCopyEndpoints(in []registryv1alpha1.Endpoint) []registryv1alpha1.Endpoint {
	if in == nil {
		return nil
	}
	out := make([]registryv1alpha1.Endpoint, len(in))
	for i := range in {
		in[i].DeepCopyInto(&out[i])
	}
	return out
}
