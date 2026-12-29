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

package nodeconfig

import (
	"context"
	"slices"
	"strings"
	"sync"

	"golang.org/x/mod/semver"
	"sigs.k8s.io/controller-runtime/pkg/log"

	internalv1alpha1 "github.com/deckhouse/node-controller/api/internal.deckhouse.io/v1alpha1"
)

// nodeletVersionLabel is the OCI image label stamped on both nodelet and
// nodelet-sysext images in images/platform/registrypackages/nodelet/werf.inc.yaml.
const nodeletVersionLabel = "nodelet"

// nodeletVersionResolver caches the OCI "nodelet" version label for the active
// nodelet and nodelet-sysext digests so render paths never talk to the registry.
// Failures leave the digest unresolved (fail-open; the agent enforces its own
// downgrade guard on the node) and are retried on the next watcher tick.
type nodeletVersionResolver struct {
	newSource func(reg *internalv1alpha1.Registry, repo string) (imageSource, error)

	mu       sync.Mutex
	versions map[string]string
}

func newNodeletVersionResolver() *nodeletVersionResolver {
	return &nodeletVersionResolver{
		newSource: dialRegistry,
		versions:  make(map[string]string),
	}
}

// known returns the cached OCI version label for digest, or "" when unknown.
func (r *nodeletVersionResolver) known(digest string) string {
	if digest == "" {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.versions[digest]
}

// needsRefresh reports whether any non-empty digest has not been resolved yet.
func (r *nodeletVersionResolver) needsRefresh(digests ...string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, digest := range digests {
		if digest == "" {
			continue
		}
		if _, ok := r.versions[digest]; !ok {
			return true
		}
	}
	return false
}

// refresh resolves the OCI "nodelet" label for every unresolved non-empty digest
// via GetImageConfig (manifest + config JSON only, no layers) and prunes obsolete
// digests from the cache.
func (r *nodeletVersionResolver) refresh(ctx context.Context, reg *internalv1alpha1.Registry, repo string, digests ...string) {
	logger := log.FromContext(ctx)

	var pending []string
	r.mu.Lock()
	for _, digest := range digests {
		if digest == "" || slices.Contains(pending, digest) {
			continue
		}
		if _, ok := r.versions[digest]; !ok {
			pending = append(pending, digest)
		}
	}
	r.mu.Unlock()

	if len(pending) == 0 {
		r.prune(digests...)
		return
	}
	if reg == nil {
		logger.Info("could not read the nodelet image version: the cluster registry is not known yet")
		return
	}

	source, err := r.newSource(reg, repo)
	if err != nil {
		logger.Info("could not dial registry while resolving nodelet image version", "error", err)
		return
	}

	for _, digest := range pending {
		cfg, err := source.GetImageConfig(ctx, digest)
		if err != nil {
			logger.Info("could not read nodelet image config; nodes will enforce downgrade protection locally",
				"digest", digest, "error", err)
			continue
		}
		var ver string
		if cfg != nil {
			ver = strings.TrimSpace(cfg.Config.Labels[nodeletVersionLabel])
		}
		r.mu.Lock()
		if r.versions == nil {
			r.versions = make(map[string]string)
		}
		// Cache empty string too: an immutable digest without the label will
		// never gain one, so polling it every 30s would be wasted traffic.
		r.versions[digest] = ver
		r.mu.Unlock()
		if ver != "" {
			logger.Info("resolved nodelet image version", "digest", digest, "version", ver)
		}
	}

	r.prune(digests...)
}

func (r *nodeletVersionResolver) prune(keep ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for digest := range r.versions {
		if !slices.Contains(keep, digest) {
			delete(r.versions, digest)
		}
	}
}

// isDevPrerelease reports whether a semver prerelease suffix marks a dev build
// (for example -dev, -dev.abc1234, or -rc.1-dev.abc1234 from swap.sh).
func isDevPrerelease(pre string) bool {
	if pre == "" {
		return false
	}
	for part := range strings.SplitSeq(strings.TrimPrefix(pre, "-"), "-") {
		if part == "dev" || strings.HasPrefix(part, "dev.") {
			return true
		}
	}
	return false
}

// releaseSemver normalizes raw into a canonical vMAJOR.MINOR.PATCH[-prerelease]
// release version. Non-semver strings (dev, commit SHAs, bare numbers without
// dots) and -dev prereleases return false so dev stands are never blocked.
func releaseSemver(raw string) (string, bool) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", false
	}
	if !strings.HasPrefix(v, "v") {
		v = "v" + v
	}
	if !semver.IsValid(v) {
		return "", false
	}
	core := strings.TrimPrefix(v, "v")
	if i := strings.IndexAny(core, "-+"); i >= 0 {
		core = core[:i]
	}
	if strings.Count(core, ".") != 2 {
		return "", false
	}
	if isDevPrerelease(semver.Prerelease(v)) {
		return "", false
	}
	return v, true
}

// isNodeletDowngrade reports whether publishing the cluster's bundled nodelet
// would downgrade the node from a newer release build.
func isNodeletDowngrade(existing *internalv1alpha1.NodeConfig, bundledVersion string) bool {
	if existing == nil || existing.Status.Agent == nil {
		return false
	}
	bundled, ok := releaseSemver(bundledVersion)
	if !ok {
		return false
	}
	running, ok := releaseSemver(existing.Status.Agent.Version)
	if !ok {
		return false
	}
	return semver.Compare(bundled, running) < 0
}

// filterNodeletDowngrade drops the platform nodelet entry when the node already
// runs a newer release build than the cluster's nodelet image carries. nodelet
// never prunes itself when omitted from spec.extensions.
func filterNodeletDowngrade(exts []internalv1alpha1.Extension, existing *internalv1alpha1.NodeConfig, bundledVersion string) []internalv1alpha1.Extension {
	if !isNodeletDowngrade(existing, bundledVersion) {
		return exts
	}
	filtered := make([]internalv1alpha1.Extension, 0, len(exts))
	for _, ext := range exts {
		if ext.Name == nodeletExtension {
			continue
		}
		filtered = append(filtered, ext)
	}
	return filtered
}
