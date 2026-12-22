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

package fill

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// CountHeld counts the distinct manifest digests the store holds on disk.
//
// Read from the filesystem and not through the registry API, which is the whole point: a
// pull-through cache proxies the tag listing to its upstream, so asking it what it has returns what
// the UPSTREAM has. That number goes into `verifiedDigests`, and completeness is
// `held >= expectedDigests` — so a store holding nothing could report itself complete and authorize
// dropping the upstream.
//
// Digests and not tags for a second reason: almost every image of the platform is addressed as
// `<base>@sha256:…` and carries no tag at all, while one digest may carry many, so counting tags
// compares two numbers that do not measure the same thing.
//
// What is counted is a manifest revision the store has a link for, under `scope`, deduplicated across
// repositories — as `expectedDigests` counts it.
func CountHeld(root, scope string) (int32, error) {
	held, err := HeldManifests(root, scope)
	if err != nil {
		return 0, err
	}

	distinct := make(map[string]struct{}, len(held))
	for _, manifest := range held {
		distinct[manifest.Digest] = struct{}{}
	}
	return int32(len(distinct)), nil
}

// HeldManifest is one manifest a store holds, as its own filesystem records it.
type HeldManifest struct {
	// Repository the manifest is linked from. The same digest may be linked from several,
	// and each link is one thing that can be deleted.
	Repository string

	// Digest of the manifest, as `<algorithm>:<hex>`.
	Digest string
}

// HeldManifests lists the manifests the store holds on disk, under scope.
//
// The enumeration everything else here is built on, and the reason it reads files is the reason
// given on CountHeld: a registry answers "what do you have" with what it can FETCH.
//
// It is also the only way to see the manifests that matter most. The platform addresses its own
// images by digest — `<base>@sha256:…`, with no tag anywhere — so a store filled by the syncer is
// almost entirely untagged, and every question asked in terms of tags is blind to it.
func HeldManifests(root, scope string) ([]HeldManifest, error) {
	repositories := filepath.Join(root, "docker", "registry", "v2", "repositories")

	if _, err := os.Stat(repositories); errors.Is(err, os.ErrNotExist) {
		// A store that has never been written to. Empty is the honest answer, and it is not an
		// error: this is what an air-gapped replica looks like before anything reaches it.
		return nil, nil
	} else if err != nil {
		return nil, fmt.Errorf("reading the store at %s: %w", repositories, err)
	}

	var held []HeldManifest

	err := filepath.WalkDir(repositories, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || entry.Name() != linkFile {
			return nil
		}

		repository, digest, ok := revision(repositories, path)
		if !ok {
			// Links exist for layers and tags as well; only manifest revisions are manifests.
			return nil
		}
		if !inScope(scope, repository) {
			return nil
		}

		held = append(held, HeldManifest{Repository: repository, Digest: digest})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walking the store at %s: %w", repositories, err)
	}

	return held, nil
}

// HeldTag is one tag a store holds, as its own filesystem records it.
type HeldTag struct {
	// Repository the tag belongs to, as the registry names it.
	Repository string

	// Tag itself.
	Tag string
}

// HeldTags lists the tags the store holds on disk, under scope.
//
// The counterpart of CountHeld, and it exists for the same reason: asking the registry is asking
// what it can FETCH. A garbage collector that listed tags through a pull-through cache would judge
// the upstream's entire tag set — thousands of development builds — and try to delete them from a
// store that never had them, while the handful of local tags it was supposed to judge drowned among
// them. What a collector may delete has to be what this store actually holds.
func HeldTags(root, scope string) ([]HeldTag, error) {
	repositories := filepath.Join(root, "docker", "registry", "v2", "repositories")

	if _, err := os.Stat(repositories); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, fmt.Errorf("reading the store at %s: %w", repositories, err)
	}

	var held []HeldTag

	err := filepath.WalkDir(repositories, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || entry.Name() != linkFile {
			return nil
		}

		repository, tag, ok := currentTag(repositories, path)
		if !ok || !inScope(scope, repository) {
			return nil
		}

		held = append(held, HeldTag{Repository: repository, Tag: tag})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walking the store at %s: %w", repositories, err)
	}

	return held, nil
}

// Survey is everything the loop needs to know about the store, read in ONE pass.
//
// Three separate readers used to answer these three questions — CountDeclaredHeld, CountHeld and
// MissingTags — and each walked the whole tree. On a store of any size that is expensive, and the loop
// asked every 30 seconds, which is enough to keep the process at most of a CPU indefinitely. The work
// was real, the answers were the same three numbers, and nothing needed them recomputed that often.
//
// One walk, then, and the caller decides how often to ask. What is counted is unchanged: manifests the
// declared set names, manifests altogether, and whether the release can be resolved by tag.
type Survey struct {
	// Declared is how many manifests OF THE SET the store holds whole where the set expects them — the
	// number `full` is decided from.
	Declared int32

	// Total is how many distinct manifests the store holds altogether. Reported, and never decided from
	// in the direction of holding anything: it counts links, servable or not. Only the other way — a
	// total too small for a Full carried over, which counting links can only overstate — see the run
	// package's refutedByCount.
	Total int32

	// MissingTags are the asked-for tags the store cannot resolve.
	MissingTags []string
}

// Take reads the store once — see Survey. The blobs of bad are taken for absent: an image that
// references one is not held, however much of it is on the disk.
//
// where is the repositories the set expects each of its digests under — see Declared.Repositories — and
// a digest of the set is held only when every one of them serves it whole. A digest it names none for
// is held when some repository that links it does.
func Take(
	root, scope string, declared map[string]struct{}, where map[string][]string, tags []string, bad map[string]bool,
) (Survey, error) {
	trimmed := strings.Trim(scope, "/")
	wanted := make([]HeldTag, 0, len(tags))
	for _, tag := range tags {
		if tag != "" {
			wanted = append(wanted, HeldTag{Repository: trimmed, Tag: tag})
		}
	}
	return TakeWithTags(root, scope, declared, where, wanted, bad)
}

// TakeWithTags is Take checking every given (repository, tag) pair under scope rather than only
// tags on the scope's root repository.
func TakeWithTags(
	root, scope string, declared map[string]struct{}, where map[string][]string, tags []HeldTag, bad map[string]bool,
) (Survey, error) {
	var survey Survey

	manifests, err := HeldManifests(root, scope)
	if err != nil {
		return survey, err
	}

	// Held means servable, not merely referenced — see blobs.heldIn for what that distinction cost.
	//
	// Only the declared set is checked this way. Total is a report of what the store has touched and
	// nothing decides on it, so paying for a layer walk of every manifest in the store, most of which
	// are sediment from proxying, would buy nothing.
	content := newBlobsExcluding(root, bad)

	seen := make(map[string]struct{}, len(manifests))
	linking := make(map[string][]string, len(declared))
	for _, manifest := range manifests {
		seen[manifest.Digest] = struct{}{}
		if _, mine := declared[manifest.Digest]; mine {
			linking[manifest.Digest] = append(linking[manifest.Digest], manifest.Repository)
		}
	}

	// A digest of the set no repository links is not held anywhere, so only the linked ones are looked
	// at — and one linked only where the set does not expect it is looked at where it does, and found
	// short.
	var held int32
	for digest, repositories := range linking {
		whole, err := content.heldWhere(digest, where[digest], repositories)
		if err != nil {
			return survey, err
		}
		if whole {
			held++
		}
	}
	survey.Declared = held
	survey.Total = int32(len(seen))

	if len(tags) > 0 {
		missing, err := MissingRepoTags(root, scope, tags)
		if err != nil {
			return survey, err
		}
		survey.MissingTags = missing
	}

	return survey, nil
}

// MissingTags reports which of the given tags the store does NOT hold in the scope's own repository.
//
// Read off the disk rather than asked of the registry, and that distinction is the whole point: the
// serving instance is a pull-through cache whenever there is an upstream, so asking it for a tag would
// be answered from the upstream on a miss — a store with nothing in it would confirm every tag it was
// asked about. The disk cannot do that.
//
// Only the scope's own repository, not the ones beneath it: the installer lives in a repository of its
// own, and a credential scoped to the platform is refused for it on some clusters (`401` on
// `<path>/install`). Requiring a tag that cannot be fetched there would make
// completeness unreachable in exactly the way the digest count used to be.
func MissingTags(root, scope string, tags []string) ([]string, error) {
	trimmed := strings.Trim(scope, "/")
	wanted := make([]HeldTag, 0, len(tags))
	for _, tag := range tags {
		if tag != "" {
			wanted = append(wanted, HeldTag{Repository: trimmed, Tag: tag})
		}
	}
	return MissingRepoTags(root, scope, wanted)
}

// MissingRepoTags reports which of the given (repository, tag) pairs the store does NOT hold on
// disk under scope. Missing tags on the scope's own repository are named by tag alone (matching
// MissingTags); those in sub-repositories are named as `<repository>:<tag>`.
func MissingRepoTags(root, scope string, tags []HeldTag) ([]string, error) {
	wanted := make(map[HeldTag]struct{}, len(tags))
	for _, entry := range tags {
		repo := strings.Trim(entry.Repository, "/")
		if repo == "" || entry.Tag == "" {
			continue
		}
		wanted[HeldTag{Repository: repo, Tag: entry.Tag}] = struct{}{}
	}
	if len(wanted) == 0 {
		return nil, nil
	}

	held, err := HeldTags(root, scope)
	if err != nil {
		return nil, err
	}

	for _, entry := range held {
		delete(wanted, HeldTag{Repository: strings.Trim(entry.Repository, "/"), Tag: entry.Tag})
	}

	trimmedScope := strings.Trim(scope, "/")
	missing := make([]string, 0, len(wanted))
	for entry := range wanted {
		if entry.Repository == trimmedScope {
			missing = append(missing, entry.Tag)
		} else {
			missing = append(missing, entry.Repository+":"+entry.Tag)
		}
	}
	sort.Strings(missing)
	return missing, nil
}

// currentTag picks the repository and tag out of the path of a tag link, which distribution lays
// out as `<repositories>/<repository>/_manifests/tags/<tag>/current/link`.
//
// Only `current` counts. Alongside it distribution keeps `index/<algorithm>/<hex>/link` for every
// digest the tag has ever pointed at, and those are history: treating them as tags would make one
// tag look like as many tags as it has had values.
func currentTag(repositories, path string) (string, string, bool) {
	relative, err := filepath.Rel(repositories, path)
	if err != nil {
		return "", "", false
	}

	parts := strings.Split(filepath.ToSlash(relative), "/")
	// <repository...> / _manifests / tags / <tag> / current / link
	if len(parts) < 6 {
		return "", "", false
	}

	marker := len(parts) - 5
	if parts[marker] != "_manifests" || parts[marker+1] != "tags" || parts[marker+3] != "current" {
		return "", "", false
	}

	repository := strings.Join(parts[:marker], "/")
	if repository == "" || parts[marker+2] == "" {
		return "", "", false
	}

	return repository, parts[marker+2], true
}

// linkFile is what distribution writes to record that a digest belongs to a repository.
const linkFile = "link"

// revision picks the repository and the manifest digest out of the path of a revision link,
// which distribution lays out as
// `<repositories>/<repository>/_manifests/revisions/<algorithm>/<hex>/link`.
//
// The repository itself contains slashes, so it is found by locating the marker rather than by
// counting segments — the same reason the agent splits registry API paths by verb.
func revision(repositories, path string) (string, string, bool) {
	relative, err := filepath.Rel(repositories, path)
	if err != nil {
		return "", "", false
	}

	parts := strings.Split(filepath.ToSlash(relative), "/")
	// <repository...> / _manifests / revisions / <algorithm> / <hex> / link
	if len(parts) < 6 {
		return "", "", false
	}

	marker := len(parts) - 5
	if parts[marker] != "_manifests" || parts[marker+1] != "revisions" {
		return "", "", false
	}

	repository := strings.Join(parts[:marker], "/")
	if repository == "" {
		return "", "", false
	}

	return repository, parts[marker+2] + ":" + parts[marker+3], true
}

func roundTripper(certificateAuthority string) (http.RoundTripper, error) {
	transport, err := Transport(certificateAuthority)
	if err != nil {
		return nil, err
	}
	return transport, nil
}

// peerSilentAfter and peerPingTimeout bound a connection to a peer that stopped answering: an HTTP/2
// connection that has read no frame for peerSilentAfter is pinged, and closed if no answer comes within
// peerPingTimeout.
//
// A peer whose machine lost power sends nothing back, not even a reset, and the kernel gives up on a
// connection with data still unacknowledged only after its retransmissions run out — sixteen minutes
// on a DVP stand, with keepalive silent all along because the send queue was not empty. Every request
// sharing the connection waited as long, and every one after it on a dial. A ping is answered by the
// peer's framer whatever its handlers are doing, so a live peer that is slow to answer — a mirror that
// fetches a blob before it serves it — is never cut; only a silent one is. No bound on the request as a
// whole: a blob of a few gigabytes takes as long as the link needs.
const (
	peerSilentAfter = 30 * time.Second
	peerPingTimeout = 15 * time.Second
)

// responseHeaderTimeout is how long a peer that took a request may take to start answering it. Counted
// after the request body is written, so an upload of any size is not bounded by it. Minutes, because a
// proxy-cache mirror fetches what it does not hold before it answers: a cold Harbor held a pass two
// minutes, and once four and a half, chasing one reference — see Loop.considerAhead. That was several
// requests and their retries, so a single answer took less; how much less was not measured, and the
// bound leaves room for one answer to take all of it.
const responseHeaderTimeout = 5 * time.Minute

// Transport is the HTTP transport RegistryOptions talks to a registry through: the system's
// authorities plus the one given. Exported for a caller that has to speak plain HTTP to the same
// registry rather than the registry protocol — the syncer asking its own registry whether it answers
// at all — so that the two cannot come to trust different certificates.
//
// A peer that goes silent is dropped rather than waited for — see peerSilentAfter — and one that never
// starts answering after responseHeaderTimeout. The ping is HTTP/2's, so over HTTP/1.1 — plain HTTP, or
// a TLS peer that does not offer h2, such as a mirror behind a proxy without it — there is none. A peer
// silent there before it answers is cut by the response timeout; one silent in the middle of a body
// only by the kernel: keepalive while nothing this side sent is unacknowledged, its retransmissions
// otherwise.
func Transport(certificateAuthority string) (*http.Transport, error) {
	return newTransport(certificateAuthority, peerSilentAfter, peerPingTimeout)
}

// newTransport is Transport with the silence bound given, so that a test does not wait half a minute.
func newTransport(certificateAuthority string, silentAfter, pingTimeout time.Duration) (*http.Transport, error) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.HTTP2 = &http.HTTP2Config{SendPingTimeout: silentAfter, PingTimeout: pingTimeout}
	transport.ResponseHeaderTimeout = responseHeaderTimeout

	if certificateAuthority == "" {
		return transport, nil
	}

	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM([]byte(certificateAuthority)) {
		return nil, errors.New("the configured certificate authority is not valid PEM")
	}

	transport.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	return transport, nil
}
