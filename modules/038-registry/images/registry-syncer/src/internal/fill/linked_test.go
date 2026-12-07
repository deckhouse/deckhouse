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
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/partial"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/deckhouse/registry-syncer/internal/storetest"
)

// linkedStore is a registry over a store directory, laid out and answering the way distribution does
// for the write endpoint: a blob's content once for the whole store, and a blob known to a repository
// only through that repository's `_layers` link. A blob committed whose content is already on the disk
// only gains the link. A manifest written is its content and a revision link.
//
// What the repair under test relies on is exactly that per-repository answer, and the in-memory
// registry the other tests copy into answers for the whole registry.
type linkedStore struct {
	root string

	mu      sync.Mutex
	uploads []string
}

func (s *linkedStore) servable(repository string, h v1.Hash) (string, error) {
	link, ok := LinkPath(s.root, repository, h.String(), false)
	if !ok {
		return "", registry.ErrNotFound
	}
	if _, err := os.Stat(link); err != nil {
		return "", registry.ErrNotFound
	}
	data := storetest.BlobPath(s.root, h.String())
	if _, err := os.Stat(data); err != nil {
		return "", registry.ErrNotFound
	}
	return data, nil
}

func (s *linkedStore) Stat(_ context.Context, repository string, h v1.Hash) (int64, error) {
	data, err := s.servable(repository, h)
	if err != nil {
		return 0, err
	}
	info, err := os.Stat(data)
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}

func (s *linkedStore) Get(_ context.Context, repository string, h v1.Hash) (io.ReadCloser, error) {
	data, err := s.servable(repository, h)
	if err != nil {
		return nil, err
	}
	return os.Open(data)
}

func (s *linkedStore) Put(_ context.Context, repository string, h v1.Hash, content io.ReadCloser) error {
	defer func() { _ = content.Close() }()
	// The in-memory registry names the repository of a chunked upload's last request with the `blobs`
	// segment of its path still on.
	repository = strings.TrimSuffix(repository, "/blobs")
	// Read to the end, which is where the registry's reader checks the digest.
	body, err := io.ReadAll(content)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.uploads = append(s.uploads, repository+" "+h.String())
	s.mu.Unlock()

	data := storetest.BlobPath(s.root, h.String())
	if _, err := os.Stat(data); errors.Is(err, fs.ErrNotExist) {
		if err := writeFile(data, body); err != nil {
			return err
		}
	}
	link, _ := LinkPath(s.root, repository, h.String(), false)
	return writeFile(link, []byte(h.String()))
}

// uploaded is every blob written through the API since the last call, as "<repository> <digest>".
func (s *linkedStore) uploaded() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	uploads := s.uploads
	s.uploads = nil
	return uploads
}

func writeFile(path string, content []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, content, 0o644)
}

// statusRecorder keeps the status a handler answered with.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

// startLinkedStore serves a linkedStore over a fresh store directory, under repository.
func startLinkedStore(t *testing.T, repository string) (Registry, *linkedStore) {
	t.Helper()

	store := &linkedStore{root: t.TempDir()}
	inner := registry.New(registry.Logger(log.New(io.Discard, "", 0)), registry.WithBlobHandler(store))
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		prefix, _, isManifest := strings.Cut(request.URL.Path, "/manifests/")
		if request.Method != http.MethodPut || !isManifest {
			inner.ServeHTTP(writer, request)
			return
		}
		body, err := io.ReadAll(request.Body)
		if err != nil {
			http.Error(writer, err.Error(), http.StatusBadRequest)
			return
		}
		request.Body = io.NopCloser(bytes.NewReader(body))
		recorder := &statusRecorder{ResponseWriter: writer}
		inner.ServeHTTP(recorder, request)
		if recorder.status != http.StatusCreated {
			return
		}
		// What distribution keeps of a manifest written: its content, and the revision link.
		digest := storetest.Digest(body)
		link, _ := LinkPath(store.root, strings.TrimPrefix(prefix, "/v2/"), digest, true)
		if err := errors.Join(writeFile(storetest.BlobPath(store.root, digest), body),
			writeFile(link, []byte(digest))); err != nil {
			t.Errorf("recording the manifest %s: %v", digest, err)
		}
	}))
	t.Cleanup(server.Close)

	parsed, err := url.Parse(server.URL)
	require.NoError(t, err)
	return Registry{Address: parsed.Host, Insecure: true, Repository: repository}, store
}

// TestAnImageAPullThroughLeftShortOfALinkIsRepairedWhereItIsPulledFrom is the store that reported Full
// and answered 500 for a layer of a Flant module once its upstream was blocked.
//
// A node pulled the module's image through the store a few seconds before the fill reached it. The
// pull-through linked the manifest into the module's repository, and only the blobs the node fetched —
// and the node did not fetch a shared base layer it already had unpacked. That layer's content was on
// the disk through other images, so a check of the content found everything: the fill skipped the image
// as present, the count called it held, and the store, asked for the layer in the module's repository
// without its upstream, had no link to serve it by.
func TestAnImageAPullThroughLeftShortOfALinkIsRepairedWhereItIsPulledFrom(t *testing.T) {
	const (
		scope      = "system/deckhouse"
		repository = "system/deckhouse/module-sources/flant/m"
		elsewhere  = "system/deckhouse/modules/other"
	)

	source := startRegistry(t)
	source.Repository = "flant/modules"
	image, err := random.Image(512, 3)
	require.NoError(t, err)
	digest, err := image.Digest()
	require.NoError(t, err)
	sourceReference, err := name.NewDigest(source.Address+"/flant/modules/m@"+digest.String(), name.Insecure)
	require.NoError(t, err)
	require.NoError(t, remote.Write(sourceReference, image))

	layers, err := image.Layers()
	require.NoError(t, err)
	config, err := partial.ConfigLayer(image)
	require.NoError(t, err)
	shared, err := layers[2].Digest()
	require.NoError(t, err)

	destination, store := startLinkedStore(t, "system/deckhouse/module-sources/flant")
	target, err := name.NewRepository(destination.Address+"/"+repository, name.Insecure)
	require.NoError(t, err)
	other, err := name.NewRepository(destination.Address+"/"+elsewhere, name.Insecure)
	require.NoError(t, err)

	// What the pull-through left: the manifest, the config and two layers linked into the module's
	// repository, and the third layer's content on the disk through another repository only.
	for _, blob := range []v1.Layer{config, layers[0], layers[1]} {
		require.NoError(t, remote.WriteLayer(target, blob))
	}
	require.NoError(t, remote.WriteLayer(other, layers[2]))
	raw, err := image.RawManifest()
	require.NoError(t, err)
	mediaType, err := image.MediaType()
	require.NoError(t, err)
	require.NoError(t, remote.Put(target.Digest(digest.String()), manifestOnly{raw: raw, mediaType: mediaType}))
	store.uploaded()

	declared := map[string]struct{}{digest.String(): {}}
	where := map[string][]string{digest.String(): {repository}}

	content := newBlobs(store.root)
	for _, blob := range []v1.Layer{config, layers[0], layers[1], layers[2]} {
		blobDigest, err := blob.Digest()
		require.NoError(t, err)
		require.True(t, content.present(blobDigest.String()),
			"every blob's content is on the disk, which is all the check of the content asked")
	}
	held, err := newBlobs(store.root).heldIn(repository, digest.String(), 0)
	require.NoError(t, err)
	assert.False(t, held, "the module's repository does not link %s, so the store cannot serve it from there", shared)

	survey, err := Take(store.root, scope, declared, where, nil, nil)
	require.NoError(t, err)
	assert.Zero(t, survey.Declared, "a count that calls it held reports Full over an image no node can pull offline")
	survey, err = Take(store.root, scope, declared, nil, nil, nil)
	require.NoError(t, err)
	assert.Zero(t, survey.Declared, "nor does it count where nothing says where it is expected: no repository serves it whole")
	sample, err := Sample(store.root, scope, "", []string{digest.String()}, where)
	require.NoError(t, err)
	assert.Equal(t, SampleResult{ReleaseHeld: true, Checked: 1, Missing: 1}, sample)

	copier := &Copier{
		Source: source, Destination: destination, StoreDir: store.root,
		Discover: explicit{sourceReference.String()},
	}
	report, err := copier.Run(context.Background())
	require.NoError(t, err)
	require.Empty(t, report.Failed)
	assert.EqualValues(t, 1, report.Written)
	assert.Zero(t, report.Skipped, "a repaired image is written, not found present")
	assert.Equal(t, []string{repository + " " + shared.String()}, store.uploaded(),
		"only the blob the repository did not link is uploaded")

	held, err = newBlobs(store.root).heldIn(repository, digest.String(), 0)
	require.NoError(t, err)
	assert.True(t, held)
	survey, err = Take(store.root, scope, declared, where, nil, nil)
	require.NoError(t, err)
	assert.EqualValues(t, 1, survey.Declared)
	sample, err = Sample(store.root, scope, "", []string{digest.String()}, where)
	require.NoError(t, err)
	assert.Equal(t, SampleResult{ReleaseHeld: true, Checked: 1}, sample)

	pulled, err := remote.Image(target.Digest(digest.String()))
	require.NoError(t, err)
	_, err = pulled.LayerByDigest(shared)
	require.NoError(t, err)
	compressed, err := layers[2].Compressed()
	require.NoError(t, err)
	want, err := io.ReadAll(compressed)
	require.NoError(t, err)
	served, err := remote.Layer(target.Digest(shared.String()))
	require.NoError(t, err)
	reader, err := served.Compressed()
	require.NoError(t, err)
	got, err := io.ReadAll(reader)
	require.NoError(t, err)
	assert.Equal(t, want, got, "and the repository serves it now")

	again, err := copier.Run(context.Background())
	require.NoError(t, err)
	assert.EqualValues(t, 1, again.Skipped, "repaired, it is skipped")
	assert.Empty(t, store.uploaded())
}

// TestAnImageLinkedWholeIsSkippedWithoutUploads: what a fill copied, or a pull-through linked whole, is
// not copied again — the per-repository check costs stats on the disk, not uploads.
func TestAnImageLinkedWholeIsSkippedWithoutUploads(t *testing.T) {
	const repository = "system/deckhouse/registry-controller"

	source := startRegistry(t)
	source.Repository = "deckhouse/ee"
	image, err := random.Image(256, 2)
	require.NoError(t, err)
	digest, err := image.Digest()
	require.NoError(t, err)
	sourceReference, err := name.NewDigest(
		source.Address+"/deckhouse/ee/registry-controller@"+digest.String(), name.Insecure)
	require.NoError(t, err)
	require.NoError(t, remote.Write(sourceReference, image))

	destination, store := startLinkedStore(t, "system/deckhouse")
	copier := &Copier{
		Source: source, Destination: destination, StoreDir: store.root,
		Discover: explicit{sourceReference.String()},
	}

	first, err := copier.Run(context.Background())
	require.NoError(t, err)
	require.EqualValues(t, 1, first.Written)
	require.Zero(t, first.Skipped)
	require.Len(t, store.uploaded(), 3, "the config and both layers")

	held, err := newBlobs(store.root).heldIn(repository, digest.String(), 0)
	require.NoError(t, err)
	require.True(t, held)

	second, err := copier.Run(context.Background())
	require.NoError(t, err)
	assert.EqualValues(t, 1, second.Written)
	assert.EqualValues(t, 1, second.Skipped)
	assert.Empty(t, store.uploaded(), "nothing is uploaded for an image the repository serves whole")
}
