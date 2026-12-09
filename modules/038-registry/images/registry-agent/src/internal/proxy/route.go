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

// Package proxy serves the container runtime's registry requests.
//
// The runtime sends every pull here, whatever registry it was for, and names the
// original registry in the `ns` query parameter. Deciding what to do with it is this
// package's job: use the in-cluster cache, fall back to the upstream, send it to an
// additional upstream with its credentials, or pass it through untouched.
//
// Being on the path of every pull on the node has a consequence worth stating: a
// registry nobody configured must still work. Images of workloads that have nothing
// to do with Deckhouse are pulled through here too, and refusing them would break the
// node rather than the feature.
package proxy

import (
	"fmt"
	"strings"

	registryv1alpha1 "github.com/deckhouse/deckhouse/go_lib/registry/apis/deckhouse.io/v1alpha1"
	constant "github.com/deckhouse/deckhouse/go_lib/registry/const"
)

// Kind says which rule produced a decision, for logging and for metrics.
type Kind string

const (
	// KindPrimary is the image set of Deckhouse itself: the cache, with the upstream
	// behind it while the cache is still filling.
	KindPrimary Kind = "Primary"

	// KindRoute is an additional upstream declared by a module, an administrator or a
	// user.
	KindRoute Kind = "Route"

	// KindPassThrough is a registry nobody configured. Forwarded as it is, because the
	// agent sits on the path of every pull and blocking the unconfigured ones would
	// break workloads that never asked to be involved.
	KindPassThrough Kind = "PassThrough"

	// KindUpstreamSibling is a repository beside the image set on the upstream's own
	// registry, asked for through the in-cluster address, and not one the store keeps.
	//
	// The Flant module source, `flant/modules` next to `deckhouse/ee` on
	// registry.deckhouse.io, is the one sibling the platform renders, and it is not this
	// kind: the store keeps it, and it is served as the image set is — see
	// flantSourceDecision. What is left is a name nobody renders, which an upstream may
	// still serve.
	KindUpstreamSibling Kind = "UpstreamSibling"

	// KindKnown is a registry the cluster holds credentials for, asked for by its own
	// address rather than through the in-cluster one.
	//
	// Its own kind because it is neither of the other two: the repository is already the
	// one that registry serves, so nothing is rewritten, but the credentials are ours to
	// supply and nobody else can.
	KindKnown Kind = "Known"
)

// Target is one attempt at satisfying a request.
type Target struct {
	// Name identifies the target in logs: a backend name, a route match, or the
	// registry itself when passing through.
	Name string

	// Scheme and Host are where to send the request.
	Scheme registryv1alpha1.Scheme
	Host   string

	// Path is the request path to use, already rewritten for this target.
	Path string

	// CA verifies the target, empty meaning the system trust store.
	CA string

	// Auth are the credentials for the target, if any.
	Auth *registryv1alpha1.Auth

	// Mirror is the RegistryMirror this target comes from, and empty for every other target.
	//
	// A mirror answers only for what it happens to hold. Whatever it answers short of the
	// content — a miss, a refusal, a failure — sends the request on to the next target and is
	// never relayed: the targets behind it answer for the whole image set, and their answer is
	// the one that counts.
	Mirror string

	// Digest is the digest the request names, set on a mirror's targets only: the content of a
	// mirror's answer is checked against it. See verifiedBody.
	Digest string

	// Tentative marks a target asked first only because it may hold the content, while another
	// target answers for it: the store for the Flant module source, which the upstream behind it
	// keeps — see flantSourceDecision.
	//
	// Whatever such a target answers short of the content — a miss, a refusal of the request, a
	// server error — sends the request on to the next target and is not the answer, and it is not
	// held against the target either: no demotion, no failing mark. The store does not answer for
	// this content the way it does for the image set. A replica not yet on the revision that maps
	// the source to the upstream on a miss answers 404 or 500 for anything it was not filled with,
	// or passes on the upstream's refusal of a path that does not exist there, and a refusal may be
	// of this source's scope alone; none of that says the store is broken for the image set, whose
	// own requests decide that. A refusal still costs the token it came with, and is counted as a
	// failover: a token the store no longer accepts would otherwise be offered again on every
	// request until it expires, and the source served from the upstream, or not at all while that
	// is down. Nor is the store's miss kept back to be relayed in the end, the way a promoted
	// target's is: with the upstream failing as well, the client gets the 502 it got before the
	// store was asked at all, not a 404 for content that may well exist.
	//
	// What is held against it is what is held against any target: not answering at all, and its
	// token service failing or refusing the agent's credentials. A store that cannot be reached
	// cannot be reached for the image set either, and the image set's tokens come from the same
	// service, with the same credentials: it refuses an account, not a scope.
	//
	// The only target there is answers as any other does: in an air-gapped cluster there is
	// nothing behind the store, and its 404 is the answer.
	Tentative bool
}

// URL is the absolute request URL for this target.
func (t *Target) URL() string {
	scheme := t.Scheme
	if scheme == "" {
		scheme = registryv1alpha1.SchemeHTTPS
	}
	return fmt.Sprintf("%s://%s%s", scheme.Lower(), t.Host, t.Path)
}

// Decision is the ordered list of attempts for one request.
type Decision struct {
	Kind    Kind
	Targets []Target
}

// Resolve works out where a request should go.
//
// A pure function of the request and the layout, with no client and no network: the
// agent is on the path of every image pull on the node, so getting this wrong breaks
// the node, and it has to be exhaustively checkable without one.
//
// `self` is the agent's own endpoint. A request naming it would be the agent asking
// itself, and that has to be refused rather than looped.
func Resolve(
	namespace, requestPath string, spec *registryv1alpha1.RegistryNodeSpec, self string,
) (Decision, error) {
	if equalHost(namespace, self) {
		return Decision{}, fmt.Errorf("the request names the agent itself as its registry, which would loop")
	}
	if spec == nil {
		return Decision{}, fmt.Errorf("no node layout")
	}

	repository, remainder, err := splitAPIPath(requestPath)
	if err != nil {
		return Decision{}, err
	}

	// No namespace at all is a process on this node fetching through the agent, rather than
	// the container runtime pulling.
	//
	// The runtime always names the original registry, because the agent is never the registry
	// that was asked for — it is put in the runtime's path by a drop-in, so the registry it
	// meant to reach has to travel alongside the request. A process has nothing to be
	// redirected from: it dialled the agent deliberately, and what it means by that is the one
	// image set the agent exists to serve.
	//
	// The Deckhouse controller does exactly this. It fetches the release channel and its
	// module sources through the agent, which is what makes a change of registry reach it the
	// same way it reaches the runtime — the alternative being a second copy of the registry
	// address kept somewhere for it, and the reason that is not an alternative is that nothing
	// would keep the copy current.
	if namespace == "" || equalHost(namespace, constant.Host) {
		return primaryDecision(spec, repository, remainder)
	}

	for i := range spec.AdditionalRoutes {
		route := &spec.AdditionalRoutes[i]
		if equalHost(route.Match, namespace) {
			return routeDecision(route, repository, remainder), nil
		}
	}

	// The primary image set, asked for by the upstream's own address rather than the
	// in-cluster one, and routed through the cache all the same.
	//
	// This is the requirement that an image pulled past the cache must still end up in it,
	// met by not pulling past it: the store is a pass-through cache while an upstream is
	// configured, so what it does not hold it fetches and keeps. Sent straight to the
	// upstream, as the branch below does, the image reaches the node and the cache never
	// sees it — a delayed failure in an air-gapped cluster, where the upstream is dropped
	// once the cache is judged complete.
	//
	// Restricted to the primary backends, their mirrors and the repositories under the
	// prefix they serve: an additional upstream is transit by design, and a registry that
	// merely happens to be reachable is not ours to cache.
	if trimmed, ok := primaryByUpstreamAddress(spec, namespace, repository); ok {
		return primaryTargets(spec, trimmed, remainder)
	}

	// A registry the cluster was given credentials for, named by its own address.
	//
	// This is what a control-plane image reference looked like before the image address was
	// published, and what it still is on a node that has not re-rendered since: etcd and
	// kube-apiserver naming the upstream directly. Once `registry-image-address` exists the
	// control-plane manager renders them from the in-cluster address like everything else; the
	// primary image set under the upstream's own name is caught by the branch above and goes
	// through the cache, so what reaches this branch is the rest of what the cluster holds
	// credentials for.
	//
	// Only the agent can authenticate those pulls. It owns the runtime's whole registry
	// configuration — everything arrives through one `_default` drop-in — so the
	// per-registry credentials the runtime used to hold are gone, and a static pod has no
	// imagePullSecrets to fall back on. Treated as unconfigured, such a pull is forwarded
	// anonymously and refused, which is a master that cannot pull etcd.
	//
	// The credentials go to the very registry they belong to, so nothing is disclosed: this
	// adds no address, it only stops dropping the credentials for one already in the layout.
	//
	// The in-cluster cache is not among them. Its replicas are reached by the addresses of the
	// control-plane nodes, and those are nobody's own address for an image: everything this
	// module puts in the store lives under the image set's prefix and is caught by the branch
	// above. Matching them here would serve any other repository on `<master IP>:4281` with this
	// node's read credentials — whatever someone pushed beside the image set, to anything on the
	// node that asks. Left to the pass-through below, such a request goes out with nothing but
	// the client's own credentials.
	if endpoint := knownEndpoint(spec, namespace); endpoint != nil {
		return Decision{
			Kind: KindKnown,
			Targets: []Target{{
				Name:   namespace,
				Scheme: endpoint.Scheme,
				Host:   namespace,
				// Untouched: the client named this registry's own repository, so there is
				// no prefix to swap. Rewriting here would ask it for a path nested under
				// its own.
				Path: requestPath,
				CA:   endpoint.CA,
				Auth: endpoint.Auth,
			}},
		}, nil
	}

	// Unconfigured, and therefore forwarded untouched. No credentials are added: the
	// agent has none for it, and inventing any would send this node's secrets to a
	// registry the cluster never vetted.
	//
	// A replica of the in-cluster cache keeps the authority it is verified with, and only
	// that. Its certificate is issued by the cluster's own authority, which the node does
	// not trust: without it the handshake fails, and the client gets a 502 whatever
	// credentials it brought, instead of the store's own answer to them.
	return Decision{
		Kind: KindPassThrough,
		Targets: []Target{{
			Name:   namespace,
			Scheme: registryv1alpha1.SchemeHTTPS,
			Host:   passThroughHost(namespace),
			Path:   requestPath,
			CA:     storageAuthority(spec, namespace),
		}},
	}, nil
}

// Mirrors containerd's remotes/docker/config/hosts.go ConfigureHosts: docker.io is the
// image reference domain, while the OCI registry API is served on registry-1.docker.io.
func passThroughHost(namespace string) string {
	if equalHost(namespace, "docker.io") {
		return "registry-1.docker.io"
	}

	return namespace
}

// storageAuthority is the authority that verifies the in-cluster cache, when the host is one
// of its replicas — the endpoint or a mirror of the Storage backend — and nothing otherwise.
func storageAuthority(spec *registryv1alpha1.RegistryNodeSpec, namespace string) string {
	storage := spec.Backend(registryv1alpha1.BackendStorage)
	if storage == nil {
		return ""
	}
	if equalHost(storage.Endpoint.Host, namespace) {
		return storage.Endpoint.CA
	}
	for i := range storage.Mirrors {
		if equalHost(storage.Mirrors[i].Host, namespace) {
			return storage.Mirrors[i].CA
		}
	}
	return ""
}

// knownEndpoint finds a configured endpoint answering for this host.
//
// Every endpoint in the layout is considered — the backends, their mirrors, and the
// additional routes with theirs — because the question is only "were we given credentials
// for this registry", and it does not matter which entry they arrived in. The one exception
// is the in-cluster cache, endpoint and mirrors alike: its credentials are for the image set
// alone — see Resolve.
func knownEndpoint(
	spec *registryv1alpha1.RegistryNodeSpec, namespace string,
) *registryv1alpha1.Endpoint {
	match := func(endpoint *registryv1alpha1.Endpoint) *registryv1alpha1.Endpoint {
		if endpoint.Auth.IsEmpty() || !equalHost(endpoint.Host, namespace) {
			return nil
		}
		return endpoint
	}

	for i := range spec.Backends {
		if spec.Backends[i].Name == registryv1alpha1.BackendStorage {
			continue
		}
		if found := match(&spec.Backends[i].Endpoint); found != nil {
			return found
		}
		for j := range spec.Backends[i].Mirrors {
			if found := match(&spec.Backends[i].Mirrors[j]); found != nil {
				return found
			}
		}
	}
	for i := range spec.AdditionalRoutes {
		if found := match(&spec.AdditionalRoutes[i].Endpoint); found != nil {
			return found
		}
		for j := range spec.AdditionalRoutes[i].Mirrors {
			if found := match(&spec.AdditionalRoutes[i].Mirrors[j]); found != nil {
				return found
			}
		}
	}
	return nil
}

// primaryByUpstreamAddress recognises a primary-set request that named a backend's own
// address, and returns the repository relative to that backend's prefix.
//
// The comparison is against the backends and their mirrors — the primary set and nothing
// else. Additional routes are deliberately not consulted: they are transit by design, and
// the cache holds only what belongs to Deckhouse.
//
// The prefix has to match as well as the host. A backend serves the image set under a path
// of its own, and a repository outside that path is some other content that happens to live
// on the same registry — routing it through the cache would ask the cache for an image it
// has no business holding, under a name that means something else there.
func primaryByUpstreamAddress(
	spec *registryv1alpha1.RegistryNodeSpec, namespace, repository string,
) (string, bool) {
	consider := func(endpoint *registryv1alpha1.Endpoint) (string, bool) {
		if !equalHost(endpoint.Host, namespace) {
			return "", false
		}

		prefix := strings.Trim(endpoint.Path, "/")
		if prefix == "" {
			// A backend serving at the root says nothing about which of its repositories are
			// ours, so nothing can be claimed as the primary set on the strength of the host
			// alone.
			return "", false
		}

		if repository == prefix {
			return "", true
		}
		if under, found := strings.CutPrefix(repository, prefix+"/"); found {
			return under, true
		}
		return "", false
	}

	for i := range spec.Backends {
		if trimmed, ok := consider(&spec.Backends[i].Endpoint); ok {
			return trimmed, true
		}
		for j := range spec.Backends[i].Mirrors {
			if trimmed, ok := consider(&spec.Backends[i].Mirrors[j]); ok {
				return trimmed, true
			}
		}
	}
	return "", false
}

// primaryDecision maps a request for the in-cluster address onto the backends, in
// the order the controller put them in: the cache first, the upstream only behind it.
func primaryDecision(
	spec *registryv1alpha1.RegistryNodeSpec, repository, remainder string,
) (Decision, error) {
	if len(spec.Backends) == 0 {
		return Decision{}, fmt.Errorf("no backend for the primary image set")
	}

	// The cluster refers to Deckhouse images under a fixed prefix. Each backend
	// serves them under its own, so the prefix is swapped per target — which is the
	// whole reason the upstream address can change without every image reference
	// changing with it.
	//
	// The prefix is the whole repository as often as it is a parent of one, and both
	// have to be swapped. Every image of an embedded module is `<base>@<digest>`, where
	// the base ends at this prefix — so the repository is exactly `system/deckhouse`,
	// with nothing under it. Trimming only `system/deckhouse/` left those untouched and
	// then put the backend's prefix in front of them, and the request went out naming
	// `system/deckhouse/system/deckhouse`, which no registry has ever heard of. It
	// affected every image the platform runs, and nothing noticed for as long as no pod
	// image named the in-cluster address at all.
	prefix := strings.Trim(constant.Path, "/")
	if repository != prefix && !strings.HasPrefix(repository, prefix+"/") {
		if repository == constant.FlantSourcePath || strings.HasPrefix(repository, constant.FlantSourcePath+"/") {
			return flantSourceDecision(spec, trimPrefixPath(repository, constant.FlantSourcePath), remainder)
		}
		return upstreamSiblingDecision(spec, repository, remainder)
	}
	trimmed := trimPrefixPath(repository, prefix)

	return primaryTargets(spec, trimmed, remainder)
}

// flantSourceDecision serves the Flant module source by the name the cluster records for it,
// `flant/modules` on the in-cluster address: from the store first, where it is kept under the image
// set, and from the upstream behind it, where it is beside the image set. `under` is the repository
// below the source: the module, its release channels, or nothing for the catalogue.
//
// The name stays the one FE renders, and only where it is read from changes. Every Flant module's
// images are recorded under the source's repository, so renaming the source to its path in the store
// would restart every one of those pods, and a node agent or a store replica not yet updated could not
// serve the new name. Under the old one, an agent that predates this sends the source to the upstream
// as it always did, and a replica that predates the store's mapping of it answers short of the content
// and the upstream is asked — see Target.Tentative.
//
// The store keeps the source where the registry syncer fills every ModuleSource, at
// FlantSourceStorePath under the image set, with the source's catalogue as the tags of that path, and
// fills what it lacks from the upstream at FlantSourcePath on a miss: the source is cached like the
// image set, and an air-gapped cluster or an upstream outage still has what the store holds.
//
// The store and then the upstream, and no other backend, whatever the layout lists: an upstream
// declared as its own resource keeps nothing under this name, and its miss would be final. Not the
// nearby copy of the image set either (PrimaryMirror): neither way the documentation fills one, a
// proxy cache of the upstream's image set or `d8 mirror push`, puts this source under its prefix,
// since the upstream keeps it beside the image set. Asked, it would answer a miss for every layer of
// every Flant module on a remote node: one more round trip each, and each counted against a mirror
// that holds everything it is meant to.
//
// Without the cache it is the upstream alone, as before; in an air-gapped cluster, the store alone.
func flantSourceDecision(
	spec *registryv1alpha1.RegistryNodeSpec, under, remainder string,
) (Decision, error) {
	decision := Decision{Kind: KindPrimary}

	if store := spec.Backend(registryv1alpha1.BackendStorage); store != nil {
		decision.Targets = append(decision.Targets, Target{
			Name:      string(store.Name),
			Scheme:    store.Scheme,
			Host:      store.Host,
			Path:      apiPath(joinRepository(joinRepository(store.Path, constant.FlantSourceStorePath), under), remainder),
			CA:        store.CA,
			Auth:      store.Auth,
			Tentative: true,
		})
	}
	if upstream := spec.Backend(registryv1alpha1.BackendUpstream); upstream != nil {
		decision.Targets = append(decision.Targets, Target{
			Name:   string(upstream.Name),
			Scheme: upstream.Scheme,
			Host:   upstream.Host,
			Path:   apiPath(joinRepository(constant.FlantSourcePath, under), remainder),
			CA:     upstream.CA,
			Auth:   upstream.Auth,
		})
	}

	if len(decision.Targets) == 0 {
		return Decision{}, fmt.Errorf(
			"the Flant module source is served by the store or the upstream: this layout has neither")
	}
	return decision, nil
}

// upstreamSiblingDecision sends a repository outside the image set to the upstream's own
// registry, at the same path.
//
// The in-cluster address is the only registry a cluster pulling through the agent names, so
// content the platform used to address by the upstream's host alone arrives here too. Put under a
// backend's prefix the way the image set is, `<upstream host>/<repository>` became
// `deckhouse/ee/<repository>`, which does not exist. The Flant module source was that content until
// the store kept it, and is served by flantSourceDecision now; this is for any other name beside the
// image set.
//
// The upstream only, never the cache: the cache holds the image set, and nothing beside it but the
// module sources the registry syncer fills under it. And with the upstream's account, which is the
// one the cluster always used for that host. An air-gapped cluster has no upstream, and then there is
// nowhere this can be fetched from.
func upstreamSiblingDecision(
	spec *registryv1alpha1.RegistryNodeSpec, repository, remainder string,
) (Decision, error) {
	upstream := spec.Backend(registryv1alpha1.BackendUpstream)
	if upstream == nil {
		return Decision{}, fmt.Errorf(
			"%q is outside the image set, and only an upstream serves that: this layout has none", repository)
	}

	return Decision{
		Kind: KindUpstreamSibling,
		Targets: []Target{{
			Name:   string(upstream.Name),
			Scheme: upstream.Scheme,
			Host:   upstream.Host,
			Path:   apiPath(repository, remainder),
			CA:     upstream.CA,
			Auth:   upstream.Auth,
		}},
	}, nil
}

// primaryTargets builds the ordered attempts for a primary-set repository, given it already
// relative to the image set's prefix.
//
// Shared by the two ways a request can arrive for that set — by the in-cluster address and by
// a backend's own address — because the whole point of routing the second through here is
// that it is then treated identically: the cache first, the upstream behind it. Two copies of
// this loop would be two chances for them to stop agreeing, and the symptom would be an image
// that reaches the node while the cache stays empty, which is the very thing being fixed.
func primaryTargets(
	spec *registryv1alpha1.RegistryNodeSpec, trimmed, remainder string,
) (Decision, error) {
	if len(spec.Backends) == 0 {
		return Decision{}, fmt.Errorf("no backend for the primary image set")
	}

	decision := Decision{Kind: KindPrimary}

	// A nearby copy of the image set, for content named by its digest and nothing else. See
	// RegistryNodeSpec.PrimaryMirror for why it comes first and why its answer never ends a
	// request.
	if mirror := spec.PrimaryMirror; mirror != nil {
		if digest := digestReference(remainder); digest != "" {
			for _, source := range mirror.Endpoints() {
				decision.Targets = append(decision.Targets, Target{
					Name:   TargetMirror,
					Scheme: source.Scheme,
					Host:   source.Host,
					Path:   apiPath(joinRepository(source.Path, trimmed), remainder),
					CA:     source.CA,
					Auth:   source.Auth,
					Mirror: mirror.Name,
					Digest: digest,
				})
			}
		}
	}

	for i := range spec.Backends {
		backend := &spec.Backends[i]

		decision.Targets = append(decision.Targets, Target{
			Name:   string(backend.Name),
			Scheme: backend.Scheme,
			Host:   backend.Host,
			Path:   apiPath(joinRepository(backend.Path, trimmed), remainder),
			CA:     backend.CA,
			Auth:   backend.Auth,
		})
	}
	return decision, nil
}

// TargetMirror names every target of a RegistryMirror in logs and metrics. Neither a backend name
// nor a host, so it can be told from both.
const TargetMirror = "Mirror"

// digestReference returns the digest a manifest or blob request names, and nothing for a request
// that names a tag or does anything else.
//
// A tag never contains ':' and a digest always does, which is the whole test the reference grammar
// needs: `<algorithm>:<encoded>`. An upload (`/blobs/uploads/...`) has none either, and is not a
// read in the first place.
func digestReference(remainder string) string {
	for _, verb := range []string{"/manifests/", "/blobs/"} {
		reference, found := strings.CutPrefix(remainder, verb)
		if !found {
			continue
		}
		algorithm, encoded, digest := strings.Cut(reference, ":")
		if !digest || algorithm == "" || encoded == "" || strings.Contains(reference, "/") {
			return ""
		}
		return reference
	}
	return ""
}

// routeDecision maps a request for an intercepted host onto its upstream and mirrors.
func routeDecision(route *registryv1alpha1.Route, repository, remainder string) Decision {
	decision := Decision{Kind: KindRoute}

	for _, source := range append([]registryv1alpha1.Endpoint{route.Endpoint}, route.Mirrors...) {
		decision.Targets = append(decision.Targets, Target{
			Name:   route.Match,
			Scheme: source.Scheme,
			Host:   source.Host,
			// The image is named after the intercepted host, so the repository has to be
			// prefixed with where it actually lives in the upstream.
			Path: apiPath(joinRepository(source.Path, repository), remainder),
			CA:   source.CA,
			Auth: source.Auth,
		})
	}
	return decision
}

// splitAPIPath separates the repository from the rest of a registry API path.
//
// The shape is "/v2/<repository>/<verb>/<reference>", where the repository itself may
// contain slashes, so it is found by locating the verb rather than by counting
// segments.
func splitAPIPath(requestPath string) (string, string, error) {
	rest, found := strings.CutPrefix(requestPath, "/v2/")
	if !found {
		return "", "", fmt.Errorf("%q is not a registry API path", requestPath)
	}

	for _, verb := range []string{"/manifests/", "/blobs/", "/tags/", "/referrers/"} {
		if index := strings.LastIndex(rest, verb); index > 0 {
			return rest[:index], rest[index:], nil
		}
	}

	return "", "", fmt.Errorf("%q names no repository operation", requestPath)
}

// trimPrefixPath removes a repository prefix, whether it is the whole repository or a
// parent of it.
//
// Written out rather than being a `TrimPrefix`, because the two cases it has to tell apart
// look alike: `system/deckhouse` is the prefix itself and becomes empty, while
// `system/deckhouse-extra` merely starts with the same letters and must be left alone.
func trimPrefixPath(repository, prefix string) string {
	if repository == prefix {
		return ""
	}
	if under, found := strings.CutPrefix(repository, prefix+"/"); found {
		return under
	}
	return repository
}

// apiPath rebuilds a registry API path.
func apiPath(repository, remainder string) string {
	return "/v2/" + repository + remainder
}

// joinRepository puts a repository under a prefix, tolerating either being empty or
// carrying stray separators, since both come from user-written configuration.
func joinRepository(prefix, repository string) string {
	prefix = strings.Trim(prefix, "/")
	repository = strings.Trim(repository, "/")

	switch {
	case prefix == "":
		return repository
	case repository == "":
		return prefix
	default:
		return prefix + "/" + repository
	}
}

// equalHost compares registry hosts the way DNS does, since a name that differs only
// in case is the same registry and must not miss its route.
func equalHost(left, right string) bool {
	return strings.EqualFold(strings.TrimSpace(left), strings.TrimSpace(right))
}
