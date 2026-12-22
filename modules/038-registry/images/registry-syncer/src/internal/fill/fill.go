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

// Package fill copies images into the local storage and accounts for what ended
// up there.
//
// The accounting is the reason this exists as its own component. Completeness
// cannot be established by asking the registry whether it serves an image,
// because a pass-through cache answers yes by fetching it from the upstream on
// the spot: the probe would report a full cache on an empty store, and the
// controller would then drop the upstream out from under the cluster. So
// completeness is derived from what was actually WRITTEN, and in an air-gapped
// cluster — where self-filling is impossible — from an honest read of the
// catalogue.
package fill

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/partial"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
)

// Registry is one end of a copy.
type Registry struct {
	// Address is "host[:port]" of the registry.
	Address string

	// Repository is the prefix images live under, without a leading slash.
	Repository string

	// Insecure allows plain HTTP.
	Insecure bool

	// Options are the transport and authentication options to talk to it.
	Options []remote.Option
}

// RegistryOptions builds the options for a registry, given its certificate
// authority and credentials.
func RegistryOptions(certificateAuthority, username, password string) ([]remote.Option, error) {
	return PacedRegistryOptions(certificateAuthority, username, password, nil)
}

// Report is the outcome of a fill, and the input to the replica status.
type Report struct {
	// Written is how many distinct digests this run put into the local storage,
	// including the ones it confirmed were already there.
	//
	// This is the number the air-gap gate is derived from, and it comes from the
	// copy itself rather than from asking the registry what it can serve.
	Written int32

	// Skipped is how many were already present with the same digest.
	Skipped int32

	// Failed lists the references that could not be copied, so a partial fill says
	// which part is missing rather than only that it is incomplete.
	Failed []string

	// Pending lists the references the SOURCE does not have yet.
	//
	// Distinct from Failed, and the distinction is what makes replication from a leader that is
	// still filling possible. A follower enumerates the same set the leader is filling towards, so
	// while the leader is part-way through, some of that set is simply not there yet — which is not
	// a failure of anything, it is the reason to come back. Counted as failure, as it was, it made
	// every early replication look broken, which is why followers were kept from starting at all
	// until the leader was complete — and that left them idle for as long as a fill takes, holding
	// nothing if the leader died meanwhile.
	Pending []string

	// Total is how many distinct references the run set out to copy — the size of the set the
	// kept releases declare, as enumerated from their installers.
	//
	// Recorded because it is the expectation. It used to be supplied by the operator as
	// `storage.source.expectedDigests` and by nothing else, so a cluster whose configuration
	// omitted it — every cache-with-an-upstream installation, since that field belongs to the
	// air-gap shape — could never be judged complete: no completeness means no
	// `safeToDropUpstream`, hence no air-gap, and it means no follower ever replicates, because
	// replication only happens from a leader that reads as full. The set is knowable without
	// being told, and here it is known.
	Total int32

	// AheadCopied and AheadMissed account for the part copied ahead of time — see
	// OptionalDiscoverer. Neither enters Complete.
	AheadCopied int32
	AheadMissed []string

	// AheadHeld are the parts of what is ahead of the set this run left whole in the destination —
	// see AheadPart. Only from a PartedDiscoverer.
	AheadHeld []string
}

// Complete reports whether the run put in place every image the cluster needs.
//
// The expectation is the size of the set this run enumerated and NOTHING ELSE, by the owner's rule
// that completeness is how full the store is of the images the cluster needs. So
// `storage.source.expectedDigests` is not consulted even as a fallback: it is what an operator counted
// in a bundle, and a bundle holds more than any cluster needs — judged against it, a store holding
// everything its cluster runs stays `Filling` for good.
//
// A run that enumerated nothing is therefore never complete, whatever an operator stated: an empty set
// is not a full cache, and calling it one would authorize dropping the upstream on no evidence.
//
// The same rule holds in applyCatalogue, and the two must not drift apart — a copying pass and a
// counting pass that disagree about "full" leave the lease travelling between replicas instead of a
// fill finishing.
func (r *Report) Complete() bool {
	if r.Total <= 0 {
		return false
	}
	return len(r.Failed) == 0 && r.Written >= r.Total
}

// Copier moves images from one registry into another.
type Copier struct {
	Source      Registry
	Destination Registry

	// Ahead is Source as the copy ahead reads it — see copyAhead. Nil reads it through Source.
	//
	// Separate because the two halves of a fill are not the same kind of work. The set is what the
	// cluster is waiting for: until the store holds it, every node pulls through the upstream, and an
	// upstream slower than a pull's patience — a proxy cache still cold — fails the pull outright.
	// What is ahead of the set is not needed yet, and on a running cluster it is a whole release
	// copied in the background beside etcd. So the caller paces this one and not Source.
	Ahead *Registry

	// SeparateAhead leaves the copy ahead out of Run, for RunAhead to do after the caller has
	// published what Run found.
	//
	// The set is what completeness is about, and what is ahead of it is not: run inside Run, the copy
	// ahead — a whole pending release, paced — held the pass, and with it the report of a store that
	// was already complete. For as long as that took the storage read Filling and the upstream could
	// not be dropped, which is the opposite of "best-effort".
	SeparateAhead bool

	// What Run left for RunAhead: the set it copied, and the clients it copied it with.
	required          []name.Reference
	sourcePuller      *remote.Puller
	destinationPuller *remote.Puller
	pusher            *remote.Pusher

	// Discover decides what the copy consists of. Required, and required to be chosen at
	// the call site: see Discoverer.
	Discover Discoverer

	// OnProgress is called after each reference, so a long fill reports progress
	// rather than going silent for however long it takes.
	OnProgress func(done, total int32)

	// Routes send the repositories read from somewhere other than Source — the registries of other
	// ModuleSources, or the upstream for a source kept apart from the platform — to where the store
	// keeps them. See Routes in origins.go. A reference in one of them is pulled with the route's own
	// options and lands in its Into.
	Routes []Route

	// routes are Routes with their clients, by repository, built by Run.
	routes map[string]route

	// AheadRoutes are Routes for what is ahead of the set: the pending updates of modules read from
	// somewhere other than Source. Consulted before Routes by the copy ahead, and by nothing else.
	//
	// Their own, for the reason Ahead is: they are paced, and the set must not be. And they cannot share
	// Routes' map — a module being updated reads its pending version from the very repository its
	// running one comes from, and one route per repository would pace the set or leave the update
	// unpaced, whichever came last.
	AheadRoutes []Route

	// AheadUnread is what is ahead of the set that the caller could not even set up a read of — a
	// pending module whose source cannot be read. Reported as missed by every copy ahead, so that a copy
	// without it is not taken for one that went through.
	AheadUnread []string

	// AheadWant picks the parts of what is ahead of the set this copy is for — see AheadPart. Nil copies
	// every part.
	AheadWant func(key string) bool

	// AheadRoom tells whether the destination still has room for what is ahead of the set. Asked as the
	// copy goes, at most every aheadRoomEvery, and the copy stops on the first no. Nil never stops it.
	//
	// Asked as it goes and not only before it starts: a release takes more than the room a start-time
	// check leaves, and what is ahead of the set may not take the room the set needs next.
	AheadRoom func() bool

	aheadRoutes map[string]route

	// StoreDir is the destination's data directory, when the destination is this replica's own
	// store — which it always is here.
	//
	// Needed because "the destination already has this digest" is answered by asking the registry
	// for the manifest, and a registry answers yes for a manifest it holds without a single layer.
	// A pull-through cache writes exactly that: the manifest at the moment it SERVES it, the layers
	// only when somebody asks. So a copy into such a store skips every image it was meant to fix,
	// reports them all as already present, and the store stays unservable forever.
	//
	// Empty disables the check, which is what a destination that is not a local directory gets.
	StoreDir string
}

// Run copies every tag of every repository of the source into the destination.
//
// A failure on one reference does not abort the run. A partially filled cache is
// useful — the nodes fall back to the upstream for the rest — while stopping at
// the first error would throw away the work already done and leave the report
// with no idea how much is actually there.
func (c *Copier) Run(ctx context.Context) (Report, error) {
	report := Report{}

	sourcePuller, destinationPuller, pusher, err := c.prepare()
	if err != nil {
		return report, err
	}

	if c.Discover == nil {
		return report, errors.New("no way to discover what to copy")
	}
	references, err := c.Discover.Discover(ctx, c.Source, sourcePuller)
	if err != nil {
		return report, fmt.Errorf("discovering what to copy: %w", err)
	}

	total := int32(len(references))
	report.Total = total
	for _, reference := range references {
		if err := ctx.Err(); err != nil {
			return report, err
		}

		written, err := c.copyOne(ctx, sourcePuller, destinationPuller, pusher, reference)
		switch {
		case err != nil && destinationFull(err):
			// The one failure that is not per reference. Every later one would be refused the
			// same way, so carrying on would only spend requests to the source on copies that
			// cannot land. What was copied so far stays, and the next pass tries again — by
			// then a collection may have made room, or the budget been raised.
			report.Failed = append(report.Failed, reference.String())
			return report, fmt.Errorf("the destination store is full, stopped at %s: %w", reference, err)
		case err != nil && absentAtSource(err):
			// Not there yet, which is what a source still filling looks like.
			report.Pending = append(report.Pending, reference.String())
		case err != nil:
			report.Failed = append(report.Failed, reference.String())
		case written:
			report.Written++
		default:
			// Already there with the same digest. It counts towards completeness: the
			// point is what the storage HOLDS, not what this particular run moved.
			report.Written++
			report.Skipped++
		}

		if c.OnProgress != nil {
			c.OnProgress(report.Written, total)
		}
	}

	if c.SeparateAhead {
		c.required, c.sourcePuller, c.destinationPuller, c.pusher = references, sourcePuller, destinationPuller, pusher
		return report, nil
	}
	c.copyAhead(ctx, sourcePuller, destinationPuller, pusher, references, &report)
	return report, nil
}

// prepare builds the clients a copy reads and writes with, and the routes with theirs.
func (c *Copier) prepare() (*remote.Puller, *remote.Puller, *remote.Pusher, error) {
	sourcePuller, err := remote.NewPuller(c.Source.Options...)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("building the source client: %w", err)
	}
	destinationPuller, err := remote.NewPuller(c.Destination.Options...)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("building the destination client: %w", err)
	}
	pusher, err := remote.NewPusher(c.Destination.Options...)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("building the destination pusher: %w", err)
	}

	sourceRegistry, err := parseRegistry(c.Source)
	if err != nil {
		return nil, nil, nil, err
	}
	build := func(routes []Route) (map[string]route, error) {
		built := make(map[string]route, len(routes))
		for _, r := range routes {
			parsed, err := parseRegistry(r.From)
			if err != nil {
				return nil, err
			}
			puller, err := remote.NewPuller(r.From.Options...)
			if err != nil {
				return nil, fmt.Errorf("building the client for %s: %w", r.From.Address, err)
			}
			from := strings.Trim(r.From.Repository, "/")
			built[parsed.RegistryStr()+"/"+from] = route{
				puller: puller,
				into:   r.Into,
				// Read from inside the source itself: the platform reads the very same repository and
				// needs it at the platform's own path as well. See targets.
				alsoAsSource: parsed.RegistryStr() == sourceRegistry.RegistryStr() && c.underSource(from),
				isCatalogue:  r.IsCatalogue,
			}
		}
		return built, nil
	}
	if c.routes, err = build(c.Routes); err != nil {
		return nil, nil, nil, err
	}
	if c.aheadRoutes, err = build(c.AheadRoutes); err != nil {
		return nil, nil, nil, err
	}
	return sourcePuller, destinationPuller, pusher, nil
}

// RunAhead copies what is ahead of the set, after a Run with SeparateAhead. Nothing when Run did not
// get as far as the set, or was not told to leave this for later.
func (c *Copier) RunAhead(ctx context.Context) Report {
	report := Report{}
	if c.sourcePuller == nil {
		return report
	}
	c.copyAhead(ctx, c.sourcePuller, c.destinationPuller, c.pusher, c.required, &report)
	return report
}

// CopyAhead copies what is ahead of the set without copying the set first: for a store already
// complete for it, where nothing but the copy ahead is left to do. What the set holds is skipped as
// already present rather than by name.
func (c *Copier) CopyAhead(ctx context.Context) Report {
	report := Report{}
	sourcePuller, destinationPuller, pusher, err := c.prepare()
	if err != nil {
		report.AheadMissed = append(report.AheadMissed, err.Error())
		return report
	}
	c.copyAhead(ctx, sourcePuller, destinationPuller, pusher, nil, &report)
	return report
}

// copyAhead copies what the Discoverer offers beyond the set, if it offers anything: after the set,
// and without a word in completeness — see OptionalDiscoverer.
func (c *Copier) copyAhead(
	ctx context.Context, sourcePuller, destinationPuller *remote.Puller, pusher *remote.Pusher,
	required []name.Reference, report *Report,
) {
	optional, ok := c.Discover.(OptionalDiscoverer)
	if !ok {
		return
	}
	report.AheadMissed = append(report.AheadMissed, c.AheadUnread...)
	source := c.Source
	if c.Ahead != nil {
		puller, err := remote.NewPuller(c.Ahead.Options...)
		if err != nil {
			report.AheadMissed = append(report.AheadMissed, "building the client: "+err.Error())
			return
		}
		source, sourcePuller = *c.Ahead, puller
	}
	if parted, ok := c.Discover.(PartedDiscoverer); ok {
		c.copyAheadParts(ctx, parted, source, sourcePuller, destinationPuller, pusher, required, report)
		return
	}
	// What could be enumerated is copied, and what could not is a miss: one module whose source does not
	// answer is no reason to leave the platform release behind.
	references, err := optional.Optional(ctx, source, sourcePuller)
	if err != nil {
		report.AheadMissed = append(report.AheadMissed, "enumerating: "+err.Error())
	}

	inSet := make(map[string]struct{}, len(required))
	for _, reference := range required {
		inSet[reference.String()] = struct{}{}
	}
	for _, reference := range references {
		if _, already := inSet[reference.String()]; already {
			continue
		}
		if ctx.Err() != nil {
			return
		}
		_, err := c.copyOneVia(ctx, c.aheadTargets, sourcePuller, destinationPuller, pusher, reference)
		switch {
		case err != nil && destinationFull(err):
			// The set comes first: what is ahead of it is not worth the room the set may need.
			report.AheadMissed = append(report.AheadMissed, reference.String()+": the store is full")
			return
		case err != nil:
			report.AheadMissed = append(report.AheadMissed, reference.String())
		default:
			report.AheadCopied++
		}
	}
}

// aheadRoomEvery is how often a copy ahead asks whether the destination still has room — see AheadRoom.
const aheadRoomEvery = 30 * time.Second

// copyAheadParts is copyAhead part by part: what each part needs, and which parts it left whole.
func (c *Copier) copyAheadParts(
	ctx context.Context, parted PartedDiscoverer, source Registry,
	sourcePuller, destinationPuller *remote.Puller, pusher *remote.Pusher,
	required []name.Reference, report *Report,
) {
	inSet := make(map[string]struct{}, len(required))
	for _, reference := range required {
		inSet[reference.String()] = struct{}{}
	}
	copied := map[string]struct{}{}

	var askedAt time.Time
	room := func() bool {
		if c.AheadRoom == nil || time.Since(askedAt) < aheadRoomEvery {
			return true
		}
		askedAt = time.Now()
		return c.AheadRoom()
	}

	for _, part := range parted.OptionalParts(ctx, source, sourcePuller, c.AheadWant) {
		if part.Err != nil {
			report.AheadMissed = append(report.AheadMissed, part.What+": "+part.Err.Error())
			continue
		}
		whole := true
		for _, reference := range part.References {
			key := reference.String()
			if _, already := inSet[key]; already {
				continue
			}
			if _, already := copied[key]; already {
				continue
			}
			if ctx.Err() != nil {
				return
			}
			if !room() {
				report.AheadMissed = append(report.AheadMissed, part.What+": the store has too little room left for it")
				return
			}
			_, err := c.copyOneVia(ctx, c.aheadTargets, sourcePuller, destinationPuller, pusher, reference)
			switch {
			case err != nil && destinationFull(err):
				// The set comes first: what is ahead of it is not worth the room the set may need.
				report.AheadMissed = append(report.AheadMissed, key+": the store is full")
				return
			case err != nil:
				report.AheadMissed = append(report.AheadMissed, key)
				whole = false
			default:
				report.AheadCopied++
				copied[key] = struct{}{}
			}
		}
		if whole {
			report.AheadHeld = append(report.AheadHeld, part.Key)
		}
	}
}

func (c *Copier) copyOne(
	ctx context.Context, sourcePuller, destinationPuller *remote.Puller, pusher *remote.Pusher,
	source name.Reference,
) (bool, error) {
	return c.copyOneVia(ctx, c.targets, sourcePuller, destinationPuller, pusher, source)
}

// copyOneVia is copyOne with the routes chosen by targets.
func (c *Copier) copyOneVia(
	ctx context.Context, targets func(*remote.Puller, name.Reference) []route,
	sourcePuller, destinationPuller *remote.Puller, pusher *remote.Pusher, source name.Reference,
) (bool, error) {
	destinationRegistry, err := c.registry(c.Destination)
	if err != nil {
		return false, err
	}

	written := false
	for _, target := range targets(sourcePuller, source) {
		wrote, err := c.copyTo(ctx, target.puller, target.into, destinationRegistry, destinationPuller, pusher, source)
		if err != nil {
			return written, err
		}
		written = written || wrote
	}
	return written, nil
}

// copyTo copies one reference, read with puller, into path in the destination.
func (c *Copier) copyTo(
	ctx context.Context, sourcePuller *remote.Puller, path string, destinationRegistry name.Registry,
	destinationPuller *remote.Puller, pusher *remote.Pusher, source name.Reference,
) (bool, error) {
	// By whatever the source names it: a release declares its images by digest, while a
	// replica's catalogue lists tags. Copying a digest under a tag would invent a tag the
	// upstream never published, and the cluster refers to those images by digest anyway.
	repository := destinationRegistry.Repo(path)
	destination, err := sameKind(repository, source)
	if err != nil {
		return false, err
	}

	sourceDescriptor, err := sourcePuller.Get(ctx, source)
	if err != nil {
		return false, fmt.Errorf("reading the source manifest of %s: %w", source, err)
	}

	present, err := manifestPresent(ctx, destinationPuller, destination, sourceDescriptor.Digest)
	if err != nil {
		return false, err
	}
	// Present is not the same as servable — see StoreDir. A manifest whose layers are missing is
	// re-copied, which is the only way a store that was filled by proxying ever becomes complete. So is
	// one whose layers are on the disk and not linked into this repository — see servable. That copy
	// uploads only the unlinked blobs, since the write endpoint is asked about each one in this
	// repository; each is read from the source again, and committing one whose content the store already
	// has only adds the link. It counts as written, not skipped: it changed what the store serves.
	if present && c.servable(repository, sourceDescriptor.Digest.String()) {
		return false, nil
	}

	// Deciding to re-copy is not enough to re-copy anything. `remote.Pusher.Push` asks the
	// destination whether it already holds the manifest and returns success the moment it does,
	// WITHOUT writing the blobs the manifest names — see `repoWriter.writeManifest` in
	// go-containerregistry: `manifestExists` short-circuits ahead of `writeDeps`. So an image whose
	// manifest arrived on its own can never be repaired by pushing it again: every pass reports it
	// written while not a byte moves. The same short-circuit is why `d8 mirror push` re-links only
	// what it pushes under a tag the store does not have yet: it tags an image referenced by digest
	// with the digest's hex, which neither a pull-through nor this copy writes, and an image the store
	// already has under the tag it pushes is skipped whole.
	//
	// So when the manifest is already there and the store cannot serve it, the blobs are uploaded
	// directly and the manifest push that follows is left to be the no-op it will be.
	if present {
		if err := c.uploadDependencies(ctx, pusher, repository, sourceDescriptor); err != nil {
			return false, fmt.Errorf("repairing %s: %w", destination, err)
		}
	}

	if err := pusher.Push(ctx, destination, sourceDescriptor); err != nil {
		return false, fmt.Errorf("writing %s: %w", destination, err)
	}
	return true, nil
}

// uploadDependencies writes every blob a manifest names into the destination repository, whether or
// not the destination already holds the manifest itself.
//
// This deliberately duplicates what `Push` would have done, because `Push` will not do it for a
// manifest that is already present — see copyOne. Indexes are walked so that a child manifest
// missing its own layers is repaired too, bounded the same way completeness is: a store is data from
// elsewhere, and a cycle in it must not become a loop here.
func (c *Copier) uploadDependencies(
	ctx context.Context, pusher *remote.Pusher, repository name.Repository, descriptor *remote.Descriptor,
) error {
	switch {
	case descriptor.MediaType.IsIndex():
		index, err := descriptor.ImageIndex()
		if err != nil {
			return fmt.Errorf("reading the index: %w", err)
		}
		return c.uploadIndexDependencies(ctx, pusher, repository, index, 0)
	case descriptor.MediaType.IsImage():
		image, err := descriptor.Image()
		if err != nil {
			return fmt.Errorf("reading the image: %w", err)
		}
		return c.uploadImageBlobs(ctx, pusher, repository, image)
	default:
		// An unknown media type names nothing this can walk. Left to Push, which at worst repeats the
		// no-op — the alternative would be to guess at the shape of something unrecognised.
		return nil
	}
}

func (c *Copier) uploadIndexDependencies(
	ctx context.Context, pusher *remote.Pusher, repository name.Repository, index v1.ImageIndex, depth int,
) error {
	if depth > 4 {
		return errors.New("index nests deeper than any image does")
	}

	manifest, err := index.IndexManifest()
	if err != nil {
		return fmt.Errorf("reading the index manifest: %w", err)
	}

	for _, child := range manifest.Manifests {
		switch {
		case child.MediaType.IsIndex():
			childIndex, err := index.ImageIndex(child.Digest)
			if err != nil {
				return fmt.Errorf("reading child index %s: %w", child.Digest, err)
			}
			if err := c.uploadIndexDependencies(ctx, pusher, repository, childIndex, depth+1); err != nil {
				return err
			}
			if err := pusher.Push(ctx, repository.Digest(child.Digest.String()), childIndex); err != nil {
				return fmt.Errorf("writing child index %s: %w", child.Digest, err)
			}
		case child.MediaType.IsImage():
			childImage, err := index.Image(child.Digest)
			if err != nil {
				return fmt.Errorf("reading child image %s: %w", child.Digest, err)
			}
			if err := c.uploadImageBlobs(ctx, pusher, repository, childImage); err != nil {
				return err
			}
			if err := pusher.Push(ctx, repository.Digest(child.Digest.String()), childImage); err != nil {
				return fmt.Errorf("writing child image %s: %w", child.Digest, err)
			}
		}
	}
	return nil
}

// uploadImageBlobs writes an image's layers and its config.
//
// The config is uploaded like any other blob and is named separately because it is not among
// `Layers()` — and an image whose config is absent is unpullable however many of its layers are
// present.
func (c *Copier) uploadImageBlobs(
	ctx context.Context, pusher *remote.Pusher, repository name.Repository, image v1.Image,
) error {
	layers, err := image.Layers()
	if err != nil {
		return fmt.Errorf("reading layers: %w", err)
	}
	for _, layer := range layers {
		if err := pusher.Upload(ctx, repository, layer); err != nil {
			digest, digestErr := layer.Digest()
			if digestErr != nil {
				return fmt.Errorf("uploading a layer: %w", err)
			}
			return fmt.Errorf("uploading layer %s: %w", digest, err)
		}
	}

	config, err := partial.ConfigLayer(image)
	if err != nil {
		return fmt.Errorf("reading the config: %w", err)
	}
	if err := pusher.Upload(ctx, repository, config); err != nil {
		return fmt.Errorf("uploading the config: %w", err)
	}
	return nil
}

// rewriteRepository maps a source repository onto the destination prefix, so the
// cluster refers to images under a fixed prefix no matter where they came from.
func (c *Copier) rewriteRepository(repository string) string {
	trimmed := repository
	if c.Source.Repository != "" {
		switch {
		case repository == c.Source.Repository:
			trimmed = ""
		case len(repository) > len(c.Source.Repository) &&
			repository[:len(c.Source.Repository)+1] == c.Source.Repository+"/":
			trimmed = repository[len(c.Source.Repository)+1:]
		}
	}

	switch {
	case c.Destination.Repository == "":
		return trimmed
	case trimmed == "":
		return c.Destination.Repository
	default:
		return c.Destination.Repository + "/" + trimmed
	}
}

// route is one of Routes, ready to pull from.
type route struct {
	puller *remote.Puller
	into   string

	// alsoAsSource marks a route out of a repository inside Source: see targets.
	alsoAsSource bool

	// isCatalogue marks a ModuleSource's catalogue repository: see Route.IsCatalogue.
	isCatalogue bool
}

// targets says which client pulls a reference and where in the destination it lands: as one of Routes
// says for the repository it is in, and as rewriteRepository says otherwise — and as both, for a route
// out of a repository inside Source.
//
// Both, because a route is keyed by the repository it reads, and a repository inside Source is one the
// platform reads too. A second ModuleSource on the upstream's own `modules` repository reads exactly
// the platform's catalogue and the platform's module repositories; routed by repository alone, every
// one of those references landed under that source's path and the platform's own path stayed empty —
// so once the upstream was gone, the platform's catalogue answered NAME_UNKNOWN. The same content in
// both places is the price, and it is the upstream's own build in each.
func (c *Copier) targets(sourcePuller *remote.Puller, reference name.Reference) []route {
	return c.targetsIn(c.routes, sourcePuller, reference)
}

// aheadTargets is targets for the copy ahead: its own routes first — see AheadRoutes — then the set's.
func (c *Copier) aheadTargets(sourcePuller *remote.Puller, reference name.Reference) []route {
	if _, found := c.aheadRoutes[reference.Context().RegistryStr()+"/"+reference.Context().RepositoryStr()]; found {
		return c.targetsIn(c.aheadRoutes, sourcePuller, reference)
	}
	return c.targets(sourcePuller, reference)
}

func (c *Copier) targetsIn(routes map[string]route, sourcePuller *remote.Puller, reference name.Reference) []route {
	registry := reference.Context().RegistryStr()
	repository := reference.Context().RepositoryStr()
	r, found := routes[registry+"/"+repository]
	if !found && strings.HasSuffix(repository, "/"+moduleReleaseSubrepo) {
		withoutRelease := strings.TrimSuffix(repository, "/"+moduleReleaseSubrepo)
		parent, modName := "", withoutRelease
		if slash := strings.LastIndex(withoutRelease, "/"); slash >= 0 {
			parent, modName = withoutRelease[:slash], withoutRelease[slash+1:]
		}
		if modName != "" {
			if cat, ok := routes[registry+"/"+parent]; ok && cat.isCatalogue {
				r = route{
					puller:       cat.puller,
					into:         cat.into + "/" + modName + "/" + moduleReleaseSubrepo,
					alsoAsSource: cat.alsoAsSource,
				}
				found = true
			}
		}
	}
	asSource := route{puller: sourcePuller, into: c.rewriteRepository(repository)}
	switch {
	case !found:
		return []route{asSource}
	case r.alsoAsSource:
		return []route{asSource, r}
	default:
		return []route{r}
	}
}

// underSource reports whether a repository is Source's own or one beneath it.
func (c *Copier) underSource(repository string) bool {
	root := strings.Trim(c.Source.Repository, "/")
	return root == "" || repository == root || strings.HasPrefix(repository, root+"/")
}

func (c *Copier) registry(registry Registry) (name.Registry, error) {
	return parseRegistry(registry)
}

// servable reports whether the destination store can actually hand this image over from repository,
// the one it is copied into.
//
// Read from the destination's own filesystem rather than asked of the registry, because the registry
// answers about the manifest and the question is about the blobs it names. Without a StoreDir there
// is nothing to read, and the answer is the old one — present means done.
//
// From that repository and no other — see blobs.link. The registry serves a blob in a repository only
// through that repository's link, and a node's pull-through links only what the node fetched. Asked
// whether the content is anywhere on the disk, an image a node had pulled into its repository a moment
// before the fill got to it read as servable while short of a base layer the node already had: skipped
// as present, it was not servable once the upstream was gone.
//
// Not cached across a run on purpose: a fill writes as it goes, so an answer from the start of the
// pass would be stale by the end of it. Within one image the layer lookups share the blobs cache.
func (c *Copier) servable(repository name.Repository, digest string) bool {
	if c.StoreDir == "" {
		return true
	}

	held, err := newBlobs(c.StoreDir).heldIn(repository.RepositoryStr(), digest, 0)
	if err != nil {
		// Unreadable is not "servable": copying again is cheap and wrong-but-quiet is not.
		return false
	}
	return held
}

// sameKind names a reference in the destination the way the source names it.
func sameKind(repository name.Repository, source name.Reference) (name.Reference, error) {
	switch reference := source.(type) {
	case name.Digest:
		return repository.Digest(reference.DigestStr()), nil
	case name.Tag:
		return repository.Tag(reference.TagStr()), nil
	default:
		return nil, fmt.Errorf("%s is neither a tag nor a digest", source)
	}
}

// manifestPresent reports whether the destination already holds this exact digest.
// absentAtSource reports whether the source simply does not have this reference.
//
// Only 404: a refusal (401/403) is a real failure, and treating it as "not yet" would turn a
// credential problem into an endless quiet wait — which is exactly the shape of failure this store
// has produced before.
// destinationFull tells a refusal by a store that has run out of room: its budget, or the reserve
// it keeps free on the node's disk. The registry answers those with 507 before it reads the body.
func destinationFull(err error) bool {
	var transportError *transport.Error
	if !errors.As(err, &transportError) {
		return false
	}
	return transportError.StatusCode == http.StatusInsufficientStorage
}

// ReleaseAbsent reports whether source answers that it does not hold the platform release tagged
// version — not that it failed to answer, which reads as false.
func ReleaseAbsent(ctx context.Context, source Registry, version string) bool {
	registry, err := parseRegistry(source)
	if err != nil {
		return false
	}
	puller, err := remote.NewPuller(source.Options...)
	if err != nil {
		return false
	}
	_, err = puller.Head(ctx, registry.Repo(source.Repository).Tag(version))
	return err != nil && absentAtSource(err)
}

func absentAtSource(err error) bool {
	var transportError *transport.Error
	if !errors.As(err, &transportError) {
		return false
	}
	return transportError.StatusCode == http.StatusNotFound
}

func manifestPresent(
	ctx context.Context, puller *remote.Puller, reference name.Reference, digest v1.Hash,
) (bool, error) {
	descriptor, err := puller.Get(ctx, reference)
	if err == nil {
		return descriptor.Digest == digest, nil
	}

	var transportError *transport.Error
	if errors.As(err, &transportError) {
		switch transportError.StatusCode {
		case http.StatusNotFound, http.StatusForbidden:
			// Many registries create a repository on first push, so a missing one
			// cannot be told apart from a missing image, and both mean "copy it".
			return false, nil
		}
	}
	return false, fmt.Errorf("reading the destination manifest of %s: %w", reference, err)
}
