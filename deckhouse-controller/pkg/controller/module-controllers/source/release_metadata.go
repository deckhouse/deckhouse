// Copyright 2026 Flant JSC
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

package source

import (
	"context"
	"log/slog"
	"sync"

	"github.com/deckhouse/deckhouse/deckhouse-controller/pkg/controller/module-controllers/downloader"
	"github.com/deckhouse/deckhouse/pkg/log"
)

// releaseMetadataCache keeps the metadata last downloaded from the release channel of every
// module of every source, so a module processed again while its channel has not moved does
// not pull the release image again.
type releaseMetadataCache struct {
	mu      sync.Mutex
	sources map[string]map[string]downloader.ModuleDownloadResult
}

// get returns the module's metadata if it was downloaded for the checksum. The result is a
// copy: the caller wipes its checksum or replaces its definition, and that must not reach
// the cache.
func (c *releaseMetadataCache) get(source, module, checksum string) (*downloader.ModuleDownloadResult, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	meta, ok := c.sources[source][module]
	if !ok || meta.Checksum != checksum {
		return nil, false
	}

	return &meta, true
}

func (c *releaseMetadataCache) set(source, module string, meta *downloader.ModuleDownloadResult) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.sources == nil {
		c.sources = make(map[string]map[string]downloader.ModuleDownloadResult)
	}

	if c.sources[source] == nil {
		c.sources[source] = make(map[string]downloader.ModuleDownloadResult)
	}

	c.sources[source][module] = *meta
}

func (c *releaseMetadataCache) forget(source string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	delete(c.sources, source)
}

// releaseChannelMetadata returns the metadata of the module's release channel image. When
// the probe found the channel at the checksum the metadata was downloaded for, the metadata
// is reused; otherwise it is downloaded and kept for the next scan. unchangedChecksum is empty
// when the probe was not done, failed or found the channel moved.
func (r *reconciler) releaseChannelMetadata(
	ctx context.Context,
	md *downloader.ModuleDownloader,
	logger *log.Logger,
	sourceName, moduleName, releaseChannel, unchangedChecksum string,
) (*downloader.ModuleDownloadResult, error) {
	if meta, ok := r.releaseMetadata.get(sourceName, moduleName, unchangedChecksum); ok {
		logger.Debug("reuse module meta downloaded from the unchanged release channel", slog.String("checksum", unchangedChecksum))
		return meta, nil
	}

	logger.Debug("download module meta from release channel")

	meta, err := md.DownloadMetadataFromReleaseChannel(ctx, moduleName, releaseChannel)
	if err != nil {
		return nil, err
	}

	r.releaseMetadata.set(sourceName, moduleName, meta)

	return meta, nil
}
