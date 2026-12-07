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

// Package images keeps an index of what this replica's store holds, image by image, and answers
// registry-controller with it — which merges the replicas into the RegistryImage resource.
//
// The index lives in memory and is rebuilt by reading the store: its manifests, and the size of each
// blob they name. The disk is the only source of truth, the index a cache of it as of the last reading,
// and a request never touches the disk. Nothing here reads a blob's content: whether a blob is broken
// is what the integrity checks record, and the index only says which images reference such a blob.
package images

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"

	registryv1alpha1 "github.com/deckhouse/deckhouse/go_lib/registry/apis/deckhouse.io/v1alpha1"
	registryimagev1alpha1 "github.com/deckhouse/deckhouse/go_lib/registry/apis/registry.deckhouse.io/v1alpha1"

	"github.com/deckhouse/registry-syncer/internal/fill"
	"github.com/deckhouse/registry-syncer/internal/integrity"
)

// Set is what the cluster declares: the digests, what declares each, and where the store is to hold
// each — see fill.Declared. Known is false when it could not be read, and then every image is reported
// outside the set and none as missing.
type Set struct {
	Known        bool
	Digests      map[string]struct{}
	Owners       map[string][]registryimagev1alpha1.ImageOwner
	Repositories map[string][]string
}

// maxCorruptedPerImage is how many broken blobs an image lists.
const maxCorruptedPerImage = 10

// Build reads the store at root into an index. bad are the blobs recorded as broken.
//
// An image is a manifest some repository links, and not one that only an index names: the manifests
// of a multi-platform image are counted in it, not beside it. Its size is everything it consists of,
// each blob once; what removing it would free is the part no other image of the store references.
//
// Whether it is whole is judged where it is pulled from, as fill.Take judges the set: an image of the
// set in every repository the set expects it under, any other in the best of the repositories that link
// it. A blob counts as missing there when its content is not on the disk or that repository does not
// link it — the registry serves a blob in a repository only through the repository's link — so an image
// a pull-through left short of a layer the node already had reads Incomplete, as the count reads it not
// held, and not Present.
func Build(root string, set Set, bad map[string]bool) ([]registryimagev1alpha1.IndexedImage, registryv1alpha1.ReplicaImages, error) {
	var counts registryv1alpha1.ReplicaImages

	held, err := fill.HeldManifests(root, "")
	if err != nil {
		return nil, counts, err
	}
	repositories := map[string][]string{}
	for _, manifest := range held {
		repositories[manifest.Digest] = append(repositories[manifest.Digest], manifest.Repository)
	}

	store := &reader{root: root, manifests: map[string]*integrity.Manifest{}, sizes: map[string]int64{}, links: map[string]bool{}}

	// Which manifests only an index names: they are part of that image.
	children := map[string]bool{}
	for digest := range repositories {
		if manifest := store.manifest(digest); manifest != nil {
			for _, child := range manifest.Children {
				children[child] = true
			}
		}
	}

	type row struct {
		image     registryimagev1alpha1.IndexedImage
		blobs     []string
		manifests map[string]bool
		judged    []string
		every     bool
	}
	var rows []*row
	references := map[string]int{}
	for digest, repos := range repositories {
		_, declared := set.Digests[digest]
		if children[digest] && !declared {
			continue
		}
		blobs, manifests, mediaType, err := store.closure(digest)
		if err != nil {
			return nil, counts, err
		}
		sort.Strings(repos)
		r := &row{blobs: blobs, manifests: manifests, judged: repos, image: registryimagev1alpha1.IndexedImage{
			Digest:       digest,
			InSet:        declared,
			Owners:       set.Owners[digest],
			Repositories: repos,
			MediaType:    mediaType,
		}}
		if expected := set.Repositories[digest]; declared && len(expected) > 0 {
			r.judged, r.every = expected, true
		}
		for _, blob := range blobs {
			references[blob]++
		}
		rows = append(rows, r)
	}

	images := make([]registryimagev1alpha1.IndexedImage, 0, len(rows)+len(set.Digests))
	for _, r := range rows {
		image := &r.image
		present := make(map[string]bool, len(r.blobs))
		for _, blob := range r.blobs {
			size, isPresent, err := store.size(blob)
			if err != nil {
				return nil, counts, err
			}
			if !isPresent {
				continue
			}
			present[blob] = true
			image.Size += size
			if references[blob] == 1 {
				image.ReclaimableSize += size
			}
			if bad[blob] && len(image.CorruptedBlobs) < maxCorruptedPerImage {
				image.CorruptedBlobs = append(image.CorruptedBlobs, blob)
			}
		}
		image.MissingBlobs = store.missing(r.blobs, r.manifests, present, r.judged, r.every)

		switch {
		case len(image.CorruptedBlobs) > 0:
			image.State = registryimagev1alpha1.ImageCorrupted
			counts.Corrupted++
		case image.MissingBlobs > 0:
			image.State = registryimagev1alpha1.ImageIncomplete
		default:
			image.State = registryimagev1alpha1.ImagePresent
		}
		switch {
		case !image.InSet:
			counts.OutOfSet++
		case image.State == registryimagev1alpha1.ImagePresent:
			counts.Present++
		case image.State == registryimagev1alpha1.ImageIncomplete:
			counts.Incomplete++
		}
		images = append(images, *image)
	}

	// What the set declares and no repository links.
	for digest := range set.Digests {
		if _, isHeld := repositories[digest]; isHeld {
			continue
		}
		counts.Missing++
		if !fill.Resolved(digest) {
			// A tag the store could not resolve: no digest to name it by. Counted, not listed.
			continue
		}
		images = append(images, registryimagev1alpha1.IndexedImage{
			Digest: digest,
			State:  registryimagev1alpha1.ImageMissing,
			InSet:  true,
			Owners: set.Owners[digest],
		})
	}

	sort.Slice(images, func(i, j int) bool { return images[i].Digest < images[j].Digest })
	return images, counts, nil
}

// missing is how many of an image's blobs the store cannot serve from the repositories it is judged in:
// its content is not on the disk, or the repository does not link it — a manifest as a revision, any
// other blob as a layer. With every, a blob short in any one of them counts; otherwise the image is
// counted by the repository it is least short in.
func (r *reader) missing(blobs []string, manifests, present map[string]bool, repositories []string, every bool) int32 {
	short := func(repository, blob string) bool {
		return !present[blob] || !r.linked(repository, blob, manifests[blob])
	}
	if every {
		var count int32
		for _, blob := range blobs {
			for _, repository := range repositories {
				if short(repository, blob) {
					count++
					break
				}
			}
		}
		return count
	}
	best := int32(-1)
	for _, repository := range repositories {
		var count int32
		for _, blob := range blobs {
			if short(repository, blob) {
				count++
			}
		}
		if best < 0 || count < best {
			best = count
		}
	}
	return max(best, 0)
}

// reader reads the store's manifests, the sizes of its blobs and the links of its repositories, each
// once.
type reader struct {
	root      string
	manifests map[string]*integrity.Manifest
	sizes     map[string]int64
	links     map[string]bool
}

// linked reports whether the repository links the blob — see fill.LinkPath. A stat of the link and
// nothing more.
func (r *reader) linked(repository, digest string, manifest bool) bool {
	path, ok := fill.LinkPath(r.root, repository, digest, manifest)
	if !ok {
		return false
	}
	if answer, known := r.links[path]; known {
		return answer
	}
	_, err := os.Stat(path)
	r.links[path] = err == nil
	return err == nil
}

// manifest is the manifest by its digest, nil when the store does not hold its blob or it cannot be
// parsed or read: such a manifest names nothing, and the image it is counts as incomplete or as a blob
// — broken, once a check of the store has read it. One unreadable manifest failing the whole index left
// the listing frozen on the last one built.
func (r *reader) manifest(digest string) *integrity.Manifest {
	if manifest, read := r.manifests[digest]; read {
		return manifest
	}
	manifest, err := integrity.ReadManifest(r.root, digest)
	if err != nil {
		manifest = nil
	}
	r.manifests[digest] = manifest
	return manifest
}

// closure is every blob of the image — its manifest, the manifests of an index, configs and layers —
// sorted, each once, the manifests among them, and the media type of its manifest.
func (r *reader) closure(digest string) ([]string, map[string]bool, string, error) {
	blobs := map[string]bool{}
	manifests := map[string]bool{}
	var walk func(digest string, depth int) error
	walk = func(digest string, depth int) error {
		if blobs[digest] {
			return nil
		}
		blobs[digest] = true
		manifests[digest] = true
		if depth > 4 {
			return nil
		}
		manifest := r.manifest(digest)
		if manifest == nil {
			return nil
		}
		for _, child := range manifest.Children {
			if err := walk(child, depth+1); err != nil {
				return err
			}
		}
		if manifest.Config != "" {
			blobs[manifest.Config] = true
		}
		for _, layer := range manifest.Layers {
			blobs[layer] = true
		}
		return nil
	}
	if err := walk(digest, 0); err != nil {
		return nil, nil, "", err
	}

	mediaType := ""
	if manifest := r.manifest(digest); manifest != nil {
		mediaType = manifest.MediaType
	}
	list := make([]string, 0, len(blobs))
	for blob := range blobs {
		list = append(list, blob)
	}
	sort.Strings(list)
	return list, manifests, mediaType, nil
}

// size is the size of a blob's content, and whether the store holds it.
func (r *reader) size(digest string) (int64, bool, error) {
	if size, known := r.sizes[digest]; known {
		return size, size >= 0, nil
	}
	path, ok := integrity.BlobPath(r.root, digest)
	if !ok {
		r.sizes[digest] = -1
		return 0, false, nil
	}
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		r.sizes[digest] = -1
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("reading the size of %s: %w", digest, err)
	}
	r.sizes[digest] = info.Size()
	return info.Size(), true, nil
}
