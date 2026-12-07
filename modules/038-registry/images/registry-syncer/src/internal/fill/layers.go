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
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// A manifest present without its layers is what a pull-through cache leaves behind.
//
// The registry writes a revision link the moment it has served a manifest, and fetches the layers
// only when somebody asks for them — so a store that has answered one metadata request holds a
// manifest it cannot serve. Counting revisions therefore counts intentions rather than images, and
// that count is what authorizes dropping the upstream.
//
// A store in that state reports every replica full and the upstream safe to drop while holding a
// fraction of the data, and the shortfall is invisible for as long as the upstream is reachable:
// remove it and nothing can be pulled at all — not by tag, not by digest, and not by another replica
// trying to replicate, since neither of them has the blobs.
//
// So an image counts as held when the store has its manifest AND every blob that manifest names,
// down through image indexes to the layers themselves — and has them in the repository the image is
// pulled from, which is what heldIn asks.
type blobs struct {
	root string

	// known caches the answer per digest. Layers are shared heavily between images of one release —
	// without this, a survey of four hundred manifests stats the same base layers hundreds of times.
	known map[string]bool

	// linked caches the answer per link: a repository, the kind of link and the digest — see link.
	// The images of one repository share their base layers just as heavily.
	linked map[string]bool

	// bad are the blobs found broken: on the disk, and not held. A broken blob serves content that
	// does not match its digest, and every client refuses it.
	bad map[string]bool
}

func newBlobs(root string) *blobs {
	return &blobs{root: root, known: make(map[string]bool), linked: make(map[string]bool)}
}

// newBlobsExcluding is newBlobs that counts the given blobs as absent.
func newBlobsExcluding(root string, bad map[string]bool) *blobs {
	content := newBlobs(root)
	content.bad = bad
	return content
}

// SplitDigest is a digest's algorithm and encoded part, when both are something the registry could
// have written as a directory name: the OCI grammar, which distribution checks every digest it is given
// against — see digestAlgorithm — with at least two characters of the encoded part, which the layout
// splits off.
//
// A digest comes out of a manifest, which is data from elsewhere, and not always checked: the serving
// listener is a pull-through cache, and distribution's proxy stores the upstream's manifest without
// validating what it names. A config, a layer or a child it names can be any string, and one that names
// a path — a separator, an algorithm of `.` or `..` — must not become a path read on this disk.
func SplitDigest(digest string) (string, string, bool) {
	algorithm, encoded, found := strings.Cut(digest, ":")
	if !found || !digestAlgorithm(algorithm) || len(encoded) < 2 {
		return "", "", false
	}
	for _, r := range encoded {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && !strings.ContainsRune("=_-", r) {
			return "", "", false
		}
	}
	return algorithm, encoded, true
}

// digestAlgorithm reports an algorithm by the OCI grammar: components of [a-z0-9]+ joined by one of
// `+._-`. So never `.` or `..`, nor a separator at either end or two in a row: anything a registry
// writes passes, and nothing that passes is a dot segment of a path.
func digestAlgorithm(algorithm string) bool {
	separated := true // nothing before the first component
	for _, r := range algorithm {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			separated = false
		case strings.ContainsRune("+._-", r) && !separated:
			separated = true
		default:
			return false
		}
	}
	return !separated
}

// path is where the registry keeps a blob's content: blobs/<algorithm>/<first two>/<hex>/data.
func (b *blobs) path(digest string) (string, bool) {
	algorithm, hex, ok := SplitDigest(digest)
	if !ok {
		return "", false
	}
	return filepath.Join(b.root, "docker", "registry", "v2", "blobs", algorithm, hex[:2], hex, "data"), true
}

// present reports whether the blob's content is on disk.
func (b *blobs) present(digest string) bool {
	if answer, cached := b.known[digest]; cached {
		return answer
	}
	if b.bad[digest] {
		b.known[digest] = false
		return false
	}

	path, ok := b.path(digest)
	if !ok {
		b.known[digest] = false
		return false
	}

	_, err := os.Stat(path)
	answer := err == nil
	b.known[digest] = answer
	return answer
}

// The two kinds of link a repository holds, as distribution lays them out under
// `repositories/<repository>/`: a manifest's revision, and every other blob — a config, a layer.
const (
	revisionLinks = "_manifests/revisions"
	layerLinks    = "_layers"
)

// LinkPath is where the store records that repository has the digest: the revision link of a manifest,
// or the `_layers` link of any other blob. False for a digest that cannot be a directory name, or a
// repository with a `.` or `..` segment.
func LinkPath(root, repository, digest string, manifest bool) (string, bool) {
	algorithm, hex, ok := SplitDigest(digest)
	repository = strings.Trim(repository, "/")
	if !ok || repository == "" {
		return "", false
	}
	// A repository is a name from elsewhere as well — a directory of the store, a source's path — and Join
	// resolves a dot segment in it: to another repository's links, or out of the repositories tree. No
	// registry names a repository so. An empty segment is let through: Join drops it and stays in the
	// repository.
	for _, segment := range strings.Split(repository, "/") {
		if segment == "." || segment == ".." {
			return "", false
		}
	}
	kind := layerLinks
	if manifest {
		kind = revisionLinks
	}
	return filepath.Join(root, "docker", "registry", "v2", "repositories", filepath.FromSlash(repository),
		filepath.FromSlash(kind), algorithm, hex, linkFile), true
}

// link reports whether the repository has the digest — see LinkPath.
//
// What the registry serves a blob by. It keeps a blob's content once for the whole store, and answers
// for it in a repository only through that repository's link: a blob without one is fetched from the
// upstream, the content on the disk notwithstanding, and with the upstream gone the pull fails. A
// pull-through links what a node fetched and nothing else, and a node does not fetch a layer it already
// has unpacked — so a repository that a node pulled an image into can be short of a shared base layer
// whose content is on the disk through every other image. Asked of the content alone, such an image read
// as held, a fill skipped it and the store reported itself full; cut off from its upstream, it answered
// 500 for that layer.
//
// A stat and nothing more: what the link says is not read. The registry files a link under the digest
// it names, and writes it whole or not at all — distribution 3.1, which the store runs, writes it to a
// temporary file and renames that into place — so a link that exists names its digest, and its path
// already says what reading it would.
func (b *blobs) link(repository, digest string, manifest bool) bool {
	key := repository + "\n" + digest
	if manifest {
		key = "manifest\n" + key
	}
	if answer, cached := b.linked[key]; cached {
		return answer
	}
	path, ok := LinkPath(b.root, repository, digest, manifest)
	answer := false
	if ok {
		_, err := os.Stat(path)
		answer = err == nil
	}
	b.linked[key] = answer
	return answer
}

// descriptor is the part of a manifest this needs: what it points at.
type descriptor struct {
	Digest string `json:"digest"`
}

// manifestBody covers every shape a manifest comes in, because only the references matter here.
//
// An image index and a manifest list differ in media type and agree in structure; an image manifest
// names a config and its layers. Decoding all of them into one struct means an unknown media type
// degrades to "no references", which reads as held — the safe direction is the opposite, so the
// caller treats a manifest it cannot parse as incomplete rather than complete.
type manifestBody struct {
	MediaType string       `json:"mediaType"`
	Manifests []descriptor `json:"manifests"`
	Config    descriptor   `json:"config"`
	Layers    []descriptor `json:"layers"`
}

// heldIn reports whether the store can serve this manifest from the repository, with everything it
// names, recursively: the manifest and the manifests of an index linked there as revisions, the config
// and every layer linked there as blobs, and the content of each on the disk.
//
// The manifest itself is read from the blob store rather than from the revision link: the link only
// says the digest was seen. A manifest whose own content is missing is not held at all.
func (b *blobs) heldIn(repository, digest string, depth int) (bool, error) {
	// Indexes point at manifests which may point at manifests. Bounded because a store is data from
	// elsewhere: a cycle in it must not become a loop here.
	if depth > 4 {
		return false, fmt.Errorf("manifest %s nests deeper than any image does", digest)
	}

	path, ok := b.path(digest)
	if !ok || b.bad[digest] {
		return false, nil
	}
	// The repository's own link first: a manifest some other repository holds is pulled from there,
	// not from this one, and the content is not read for nothing.
	if !b.link(repository, digest, true) {
		return false, nil
	}

	content, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, fmt.Errorf("reading manifest %s: %w", digest, err)
	}

	var body manifestBody
	if err := json.Unmarshal(content, &body); err != nil {
		// Unreadable is not the same as absent, and neither is "held". Reported so that a store full
		// of something unexpected is not silently judged complete.
		return false, fmt.Errorf("parsing manifest %s: %w", digest, err)
	}

	for _, child := range body.Manifests {
		held, err := b.heldIn(repository, child.Digest, depth+1)
		if err != nil || !held {
			return false, err
		}
	}

	// The config is a blob like any other, and an image without it cannot be run.
	if body.Config.Digest != "" && !b.blobIn(repository, body.Config.Digest) {
		return false, nil
	}

	for _, layer := range body.Layers {
		if !b.blobIn(repository, layer.Digest) {
			return false, nil
		}
	}

	// A manifest naming nothing at all — neither children, nor a config, nor layers — is not an image
	// this store can serve. It is what an unrecognised media type decodes to, so it is refused here
	// rather than counted.
	if len(body.Manifests) == 0 && body.Config.Digest == "" && len(body.Layers) == 0 {
		return false, nil
	}

	return true, nil
}

// blobIn reports whether the store serves a config or a layer from the repository: linked there, and its
// content on the disk.
func (b *blobs) blobIn(repository, digest string) bool {
	return b.link(repository, digest, false) && b.present(digest)
}

// heldWhere reports whether the store holds the manifest where it is pulled from.
//
// In every one of expected, when the set names where it expects the image: a node pulls it from each,
// and a fill writes it to each, so one of them short is an image a node cannot pull there. Without
// them — a caller that does not know — in any one of linking, the repositories that link it: the image
// can be handed over from somewhere, which is as much as can be told.
func (b *blobs) heldWhere(digest string, expected, linking []string) (bool, error) {
	if len(expected) > 0 {
		for _, repository := range expected {
			held, err := b.heldIn(repository, digest, 0)
			if err != nil || !held {
				return false, err
			}
		}
		return true, nil
	}
	for _, repository := range linking {
		held, err := b.heldIn(repository, digest, 0)
		if err != nil {
			return false, err
		}
		if held {
			return true, nil
		}
	}
	return false, nil
}

// SampleResult is what Sample found on the disk.
type SampleResult struct {
	// ReleaseHeld says the store resolves the release by its tag, to a manifest whose content it holds.
	ReleaseHeld bool

	// Checked is how many of the digests asked about were looked at, and Missing how many of those the
	// store does not hold whole where the set expects them — as Take judges it.
	Checked, Missing int
}

// Resolved reports whether a key of the declared set is a digest, rather than a member the store could
// not resolve when the set was read — see missingPrefix. Such a key says nothing about what the store
// lost: it was never there.
func Resolved(key string) bool { return !strings.HasPrefix(key, missingPrefix) }

// Sample reads a few things off the store's disk: whether the release resolves by its tag in the scope's
// own repository, and how many of the given digests of the set it holds whole, in the repositories
// `where` names for each — see Declared.Repositories.
//
// A sample, not a survey. Take walks the whole repositories tree, which is what a count of the set
// needs and too much to do every minute; this reads one tag link and the manifests it is given, with
// the layers they name, most of them out of the page cache. It answers one question — has this store
// lost the set it was found full with — and a store that lost it loses the release's tag and most of
// any sample at once. Read off the disk for the reason MissingTags is: the serving listener is a
// pull-through cache whenever there is an upstream, and asked for a tag or a manifest it fetches it.
//
// A release of "" is held: there is nothing to look for. A digest `where` names no repository for is not
// looked at: without the walk Take makes there is no telling where else to look, and the set names one
// for every member it resolved. A manifest that cannot be parsed counts as missing, as heldIn counts it
// as not held. A store that cannot be read — a failing disk, a refused directory — is an error: it is no
// evidence that the content is gone.
func Sample(root, scope, release string, digests []string, where map[string][]string) (SampleResult, error) {
	content := newBlobs(root)
	result := SampleResult{ReleaseHeld: true}

	if release != "" {
		held, err := releaseHeld(content, scope, release)
		if err != nil {
			return SampleResult{}, err
		}
		result.ReleaseHeld = held
	}

	for _, digest := range digests {
		if !Resolved(digest) || len(where[digest]) == 0 {
			continue
		}
		result.Checked++
		held, err := content.heldWhere(digest, where[digest], nil)
		var unreadable *fs.PathError
		if errors.As(err, &unreadable) {
			return SampleResult{}, err
		}
		if !held {
			result.Missing++
		}
	}
	return result, nil
}

// releaseHeld reports whether the release's tag in the scope's own repository names a manifest whose
// content is on the disk — what MissingTags asks, for one tag and without walking the tree.
func releaseHeld(content *blobs, scope, release string) (bool, error) {
	link := filepath.Join(content.root, "docker", "registry", "v2", "repositories",
		filepath.FromSlash(strings.Trim(scope, "/")), "_manifests", "tags", release, "current", linkFile)
	named, err := os.ReadFile(link)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, fmt.Errorf("reading the tag of %s: %w", release, err)
	}

	path, ok := content.path(strings.TrimSpace(string(named)))
	if !ok {
		return false, nil
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, fmt.Errorf("reading the manifest of %s: %w", release, err)
	}
	return true, nil
}

// CorruptedOfSet is how many images of the set reference a broken blob, down through image indexes —
// a store whose set is otherwise whole is not complete while one of them does. Zero without broken
// blobs, and then nothing is read.
//
// Reads the manifests of the whole set, which the survey does too; it is asked only while a replica
// knows of broken blobs, which is rare.
func CorruptedOfSet(root string, declared map[string]struct{}, bad map[string]bool) (int, error) {
	if len(bad) == 0 {
		return 0, nil
	}
	content := newBlobs(root)
	affected := 0
	for digest := range declared {
		if !Resolved(digest) {
			continue
		}
		hit, err := content.references(digest, bad, 0)
		if err != nil {
			var unreadable *fs.PathError
			if errors.As(err, &unreadable) {
				return 0, err
			}
			continue
		}
		if hit {
			affected++
		}
	}
	return affected, nil
}

// references reports whether the manifest, or anything it names down through an index, is one of
// bad. A manifest the store does not hold names nothing.
func (b *blobs) references(digest string, bad map[string]bool, depth int) (bool, error) {
	if bad[digest] {
		return true, nil
	}
	if depth > 4 {
		return false, fmt.Errorf("manifest %s nests deeper than any image does", digest)
	}
	path, ok := b.path(digest)
	if !ok {
		return false, nil
	}
	content, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, fmt.Errorf("reading manifest %s: %w", digest, err)
	}
	var body manifestBody
	if err := json.Unmarshal(content, &body); err != nil {
		return false, fmt.Errorf("parsing manifest %s: %w", digest, err)
	}
	if bad[body.Config.Digest] {
		return true, nil
	}
	for _, layer := range body.Layers {
		if bad[layer.Digest] {
			return true, nil
		}
	}
	for _, child := range body.Manifests {
		hit, err := b.references(child.Digest, bad, depth+1)
		if err != nil || hit {
			return hit, err
		}
	}
	return false, nil
}
