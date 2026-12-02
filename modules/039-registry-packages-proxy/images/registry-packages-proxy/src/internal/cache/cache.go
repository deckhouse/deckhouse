// Copyright 2024 Flant JSC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package cache

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/pkg/errors"

	"github.com/deckhouse/deckhouse/go_lib/registry-packages-proxy/cache"
	"github.com/deckhouse/deckhouse/pkg/log"
)

const HighUsagePercent = 80

type CacheEntry struct {
	lastAccessTime time.Time
	layerDigest    string
	isCorrupted    bool
}

type Cache struct {
	storage  map[string]*CacheEntry
	inflight map[string]struct{}
	sync.RWMutex
	logger        *log.Logger
	root          string
	retentionSize uint64

	metrics *Metrics
}

func NewCache(logger *log.Logger, root string, retentionSize uint64, metrics *Metrics) *Cache {
	storage := make(map[string]*CacheEntry)
	c := &Cache{
		storage:       storage,
		inflight:      make(map[string]struct{}),
		logger:        logger,
		root:          root,
		retentionSize: retentionSize,
		metrics:       metrics,
	}

	if err := os.RemoveAll(c.tmpDir()); err != nil {
		logger.Warn("failed to remove leftover temporary files", slog.String("path", c.tmpDir()), log.Err(err))
	}

	return c
}

func (c *Cache) TempDir() string {
	return c.tmpDir()
}

func (c *Cache) Get(digest string) (int64, io.ReadCloser, error) {
	// check if cache entry exists
	entry, ok := c.storageGetOK(digest)
	if !ok {
		return 0, nil, cache.ErrEntryNotFound
	}

	path := c.layerDigestToPath(entry.layerDigest)

	// check if file hash is correct
	if !c.checkHashIsOK(entry.layerDigest) {
		c.logger.Warn("entry with digest is corrupted, marking it", slog.String("digest", digest))
		c.markCorrupted(digest, entry.layerDigest)
		return 0, nil, cache.ErrEntryNotFound
	}

	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil, cache.ErrEntryNotFound
		}

		return 0, nil, err
	}

	stat, err := file.Stat()
	if err != nil {
		file.Close()
		return 0, nil, err
	}

	c.logger.Info("found file with size in the cache", slog.String("digest", digest), slog.String("name", stat.Name()), slog.Int64("size", stat.Size()))

	c.touch(digest)

	return stat.Size(), file, nil
}

func (c *Cache) markCorrupted(digest string, layerDigest string) {
	c.Lock()
	defer c.Unlock()

	if entry, ok := c.storage[digest]; ok && entry.layerDigest == layerDigest {
		entry.isCorrupted = true
	}
}

func (c *Cache) AdoptFile(digest string, layerDigest string, tmpPath string, size int64, sha256Hex string) (bool, error) {
	if digest == "" || layerDigest == "" {
		return false, nil
	}

	if _, ok := c.storageGetOK(digest); ok {
		return false, nil
	}

	if sha256Hex != layerDigest {
		return false, errors.Errorf("content of layer %s has sha256 %s", layerDigest, sha256Hex)
	}

	if !c.startFill(layerDigest) {
		return false, nil
	}
	defer c.finishFill(layerDigest)

	path := c.layerDigestToPath(layerDigest)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil && !os.IsExist(err) {
		return false, err
	}

	c.Lock()
	defer c.Unlock()

	existing, hasEntry := c.storage[digest]
	if hasEntry && !existing.isCorrupted {
		return false, nil
	}

	layerAccounted := false
	layerCorrupted := hasEntry && existing.isCorrupted

	for _, entry := range c.storage {
		if entry.layerDigest != layerDigest {
			continue
		}

		layerAccounted = true

		if entry.isCorrupted {
			layerCorrupted = true
		}
	}

	if layerAccounted && !layerCorrupted {
		if _, err := os.Stat(path); err == nil {
			c.storage[digest] = &CacheEntry{
				lastAccessTime: time.Now(),
				layerDigest:    layerDigest,
				isCorrupted:    false,
			}

			return false, nil
		}
	}

	if err := os.Rename(tmpPath, path); err != nil {
		return false, err
	}

	c.logger.Info("wrote file with digest to the cache dir", slog.String("digest", digest), slog.String("path", path), slog.Int64("size", size))

	for _, entry := range c.storage {
		if entry.layerDigest == layerDigest && entry.isCorrupted {
			entry.isCorrupted = false
		}
	}

	c.storage[digest] = &CacheEntry{
		lastAccessTime: time.Now(),
		layerDigest:    layerDigest,
		isCorrupted:    false,
	}

	if !layerAccounted {
		c.metrics.CacheSize.Add(float64(size))
	}

	return true, nil
}

func (c *Cache) touch(digest string) {
	c.Lock()
	defer c.Unlock()

	if entry, ok := c.storage[digest]; ok {
		entry.lastAccessTime = time.Now()
	}
}

func (c *Cache) Set(digest string, layerDigest string, reader io.Reader) error {
	if digest == "" {
		c.logger.Warn("digest is empty, skipping", slog.String("digest", digest))
		return nil
	}

	if layerDigest == "" {
		c.logger.Warn("layer digest is empty, skipping", slog.String("layer_digest", layerDigest))
		return nil
	}

	// check if cache entry exists
	if _, ok := c.storageGetOK(digest); ok {
		c.logger.Info("entry with digest already exists, skipping", slog.String("digest", digest))
		return nil
	}

	if !c.startFill(layerDigest) {
		c.logger.Info("layer is already being written to the cache, skipping", slog.String("digest", digest), slog.String("layer_digest", layerDigest))
		return nil
	}
	defer c.finishFill(layerDigest)

	path := c.layerDigestToPath(layerDigest)

	err := os.MkdirAll(filepath.Dir(path), 0755)
	if err != nil && !os.IsExist(err) {
		return err
	}

	tmpPath, size, err := c.writeTemp(layerDigest, reader)
	if err != nil {
		return err
	}

	c.Lock()
	defer c.Unlock()

	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}

	c.logger.Info("wrote file with digest to the cache dir", slog.String("digest", digest), slog.String("path", path), slog.Int64("size", size))

	c.storage[digest] = &CacheEntry{
		lastAccessTime: time.Now(),
		layerDigest:    layerDigest,
		isCorrupted:    false,
	}

	c.metrics.CacheSize.Add(float64(size))
	return nil
}

func (c *Cache) startFill(layerDigest string) bool {
	c.Lock()
	defer c.Unlock()

	if _, ok := c.inflight[layerDigest]; ok {
		return false
	}

	c.inflight[layerDigest] = struct{}{}

	return true
}

func (c *Cache) finishFill(layerDigest string) {
	c.Lock()
	defer c.Unlock()

	delete(c.inflight, layerDigest)
}

func (c *Cache) writeTemp(layerDigest string, reader io.Reader) (string, int64, error) {
	if err := os.MkdirAll(c.tmpDir(), 0755); err != nil {
		return "", 0, err
	}

	file, err := os.CreateTemp(c.tmpDir(), layerDigest+"-*")
	if err != nil {
		return "", 0, err
	}

	hash := sha256.New()

	size, err := io.Copy(io.MultiWriter(file, hash), reader)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}

	if hsum := fmt.Sprintf("%x", hash.Sum(nil)); err == nil && hsum != layerDigest {
		err = errors.Errorf("content of layer %s has sha256 %s", layerDigest, hsum)
	}

	if err != nil {
		_ = os.Remove(file.Name())
		return "", 0, err
	}

	return file.Name(), size, nil
}

func (c *Cache) Reconcile(ctx context.Context) {
	c.logger.Info("starting cache reconcile loop")

	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if c.storageLen() == 0 {
				c.logger.Info("storage map is empty")
				continue
			}

			c.applyRetentionPolicy()
			c.checkFilesHash()
			c.deleteOrphanedOrCorruptedEntries()
			c.deleteFiles()
		}
	}
}

func (c *Cache) deleteOrphanedOrCorruptedEntries() {
	c.logger.Info("starting cache delete orphaned or corrupted entries")
	c.Lock()
	defer c.Unlock()
	// delete corrupted entries
	for k, v := range c.storage {
		if v.isCorrupted || v.layerDigest == "" {
			c.logger.Info("delete corrupted entry", slog.String("digest", k), slog.String("layer_digest", v.layerDigest))
			delete(c.storage, k)
		}
	}
}

func (c *Cache) deleteFiles() {
	c.logger.Info("starting cache delete files")
	c.RLock()
	defer c.RUnlock()

	layerDigests := c.layerDigestsLocked()

	files := c.getFileList()
	for _, file := range files {
		if _, ok := layerDigests[filepath.Base(file)]; ok {
			continue
		}
		stat, err := os.Stat(file)
		if err != nil {
			c.logger.Warn("failed to stat file", slog.String("path", file), log.Err(err))
			continue
		}
		err = os.Remove(file)
		if err != nil {
			c.logger.Warn("failed to delete orphaned file", slog.String("path", file), log.Err(err))
			continue
		}
		c.metrics.CacheSize.Sub(float64(stat.Size()))
		c.logger.Info("delete orphaned file", slog.String("path", file))
	}
}

func (c *Cache) checkFilesHash() {
	c.logger.Info("starting cache files hash check")
	c.RLock()
	layerDigests := c.layerDigestsLocked()
	c.RUnlock()

	corrupted := make(map[string]struct{})

	for layerDigest := range layerDigests {
		if !c.checkHashIsOK(layerDigest) {
			corrupted[layerDigest] = struct{}{}
		}
	}

	c.Lock()
	defer c.Unlock()

	for k, v := range c.storage {
		if _, ok := corrupted[v.layerDigest]; ok {
			c.logger.Warn("entry with digest is corrupted, marking it", slog.String("digest", k))

			v.isCorrupted = true
		}
	}
}

func (c *Cache) applyRetentionPolicy() {
	c.logger.Info("starting cache retention policy")
	c.Lock()
	defer c.Unlock()

	layerSizes := c.layerSizesLocked()

	var size int64
	for _, layerSize := range layerSizes {
		size += layerSize
	}

	usagePercent := int(float64(size) / float64(c.retentionSize) * 100)
	if usagePercent < HighUsagePercent {
		c.logger.Info("current cache usage low, compaction is not needed", slog.Int("usage_percent", usagePercent), slog.Int("high_usage_percent", HighUsagePercent))
		return
	}

	c.logger.Info("need to compact cache, current usage is high", slog.Int("usage_percent", usagePercent), slog.Int("high_usage_percent", HighUsagePercent))

	highUsageSize := int64(c.retentionSize) * HighUsagePercent / 100

	layerRefs := make(map[string]int, len(layerSizes))
	for _, v := range c.storage {
		layerRefs[v.layerDigest]++
	}

	digests := slices.SortedFunc(maps.Keys(c.storage), func(a, b string) int {
		return c.storage[a].lastAccessTime.Compare(c.storage[b].lastAccessTime)
	})

	for _, digest := range digests {
		if size < highUsageSize {
			return
		}

		layerDigest := c.storage[digest].layerDigest
		delete(c.storage, digest)

		layerRefs[layerDigest]--
		if layerRefs[layerDigest] == 0 {
			size -= layerSizes[layerDigest]
		}
	}
}

func (c *Cache) layerSizesLocked() map[string]int64 {
	layerSizes := make(map[string]int64)

	for layerDigest := range c.layerDigestsLocked() {
		stat, err := os.Stat(c.layerDigestToPath(layerDigest))
		if err != nil {
			c.logger.Warn("failed to stat file", slog.String("layer_digest", layerDigest), log.Err(err))
			continue
		}

		layerSizes[layerDigest] = stat.Size()
	}

	return layerSizes
}

func (c *Cache) storageLen() int {
	c.RLock()
	defer c.RUnlock()

	return len(c.storage)
}

func (c *Cache) layerDigestsLocked() map[string]struct{} {
	layerDigests := make(map[string]struct{}, len(c.storage))
	for _, v := range c.storage {
		layerDigests[v.layerDigest] = struct{}{}
	}

	return layerDigests
}

func (c *Cache) layerDigestToPath(digest string) string {
	return filepath.Join(c.packagesDir(), digest[:2], digest)
}

func (c *Cache) packagesDir() string {
	return filepath.Join(c.root, "packages")
}

func (c *Cache) tmpDir() string {
	return filepath.Join(c.root, "tmp")
}

func (c *Cache) storageGetOK(digest string) (*CacheEntry, bool) {
	if digest == "" {
		c.logger.Info("digest is empty, skipping", slog.String("digest", digest))
		return nil, false
	}
	c.RLock()
	defer c.RUnlock()
	entry, ok := c.storage[digest]

	if !ok {
		c.logger.Info("entry with digest is not found in the cache", slog.String("digest", digest))
		return nil, false
	}

	if entry.isCorrupted {
		c.logger.Warn("entry with digest is corrupted, skipping", slog.String("digest", digest))
		return nil, false
	}

	if entry.layerDigest == "" {
		c.logger.Warn("entry with digest doesn't have layer digest, skipping", slog.String("digest", digest))
		return nil, false
	}

	// deepcopy
	ret := &CacheEntry{
		lastAccessTime: entry.lastAccessTime,
		layerDigest:    entry.layerDigest,
		isCorrupted:    entry.isCorrupted,
	}
	return ret, true
}

func (c *Cache) checkHashIsOK(layerDigest string) bool {
	path := c.layerDigestToPath(layerDigest)
	c.logger.Info("checking hash sum of file in the cache", slog.String("layer_digest", layerDigest), slog.String("path", path))
	file, err := os.Open(path)
	if err != nil {
		c.logger.Warn("failed to open file", slog.String("path", path), log.Err(err))
		return false
	}
	defer file.Close()

	h := sha256.New()
	if _, err := io.Copy(h, file); err != nil {
		c.logger.Warn("failed to calculate hash sum", slog.String("path", path), log.Err(err))
		return false
	}
	hsum := fmt.Sprintf("%x", h.Sum(nil))
	if hsum != layerDigest {
		c.logger.Warn("entry with layer digest corrupted in the cache", slog.String("path", path), slog.String("hash", hsum), slog.String("layer_hash", layerDigest))
		return false
	}

	return true
}

func (c *Cache) getFileList() []string {
	var files []string

	err := filepath.Walk(c.packagesDir(), func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}

		if info.IsDir() {
			return nil
		}

		files = append(files, path)
		return nil
	})

	if err != nil {
		c.logger.Warn("failed to walk cache dir", log.Err(err))
	}
	return files
}
