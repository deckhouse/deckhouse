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

package v2

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/sdk"
	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// Before the handover from the v1 implementation, the configured upstream is asked for the image the
// deckhouse Deployment runs, at the path the nodes will ask for it: `<host>/<path>:<tag>`. The probe
// hook (upstream_probe.go) asks, in its own queue; the gate only reads the verdict.
const (
	// deckhouseImageSnapName is the deckhouse Deployment, read for the tag of its image.
	deckhouseImageSnapName = "deckhouse-image"

	// upstreamCheckTimeout bounds one request to the registry.
	upstreamCheckTimeout = 20 * time.Second

	// upstreamVerdictTTL is how long a verdict stands before the probe hook asks again.
	upstreamVerdictTTL = time.Minute

	// upstreamVerdictRetention is how long the verdict of a configuration nobody asks about is kept.
	upstreamVerdictRetention = 30 * time.Minute
)

// filterDeckhouseImage keeps the image of the deckhouse container.
func filterDeckhouseImage(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	var deployment appsv1.Deployment
	if err := sdk.FromUnstructured(obj, &deployment); err != nil {
		return nil, fmt.Errorf("converting the deckhouse Deployment: %w", err)
	}

	containers := deployment.Spec.Template.Spec.Containers
	for i := range containers {
		if containers[i].Name == "deckhouse" {
			return containers[i].Image, nil
		}
	}
	if len(containers) > 0 {
		return containers[0].Image, nil
	}
	return "", nil
}

// upstreamFailure is why the upstream did not pass, in the ways an operator fixes it.
type upstreamFailure int

const (
	upstreamFailureUnknown upstreamFailure = iota
	upstreamFailureNotFound
	upstreamFailureDenied
	upstreamFailureUnreachable
)

// classifyUpstreamError maps an error of a registry request onto what an operator has to fix. Anything
// that is not an answer of the registry API is "unreachable": a timeout, a refused connection, a
// certificate the configured authority does not verify, a proxy in the way.
func classifyUpstreamError(err error) upstreamFailure {
	var answer *transport.Error
	if !errors.As(err, &answer) {
		return upstreamFailureUnreachable
	}

	for _, diagnostic := range answer.Errors {
		switch diagnostic.Code {
		case transport.ManifestUnknownErrorCode, transport.NameUnknownErrorCode:
			return upstreamFailureNotFound
		case transport.UnauthorizedErrorCode, transport.DeniedErrorCode:
			return upstreamFailureDenied
		}
	}

	switch answer.StatusCode {
	case http.StatusNotFound:
		return upstreamFailureNotFound
	case http.StatusUnauthorized, http.StatusForbidden:
		return upstreamFailureDenied
	default:
		return upstreamFailureUnreachable
	}
}

// Every reason of the check starts with the check of primary.upstream, which is what the alert and the
// FAQ tell it apart from the reasons about the v1 state by, and says that the handover waits.
const (
	upstreamCheckFailed = "the check of primary.upstream in the registry ModuleConfig failed: "
	upstreamCheckNotRun = "the check of primary.upstream in the registry ModuleConfig has not finished yet: "
	handoverWaits       = "the handover waits and nothing in the cluster changes"

	// pathPrefix is where the right path is for a cluster coming from `Direct`.
	pathPrefix = "the repository prefix the Deckhouse images are in, the path part of `imagesRepo` in " +
		"the deckhouse ModuleConfig, for example /deckhouse/ee"
	pathHint = "set primary.upstream.path to " + pathPrefix
)

// upstreamRefusal is the reason the gate gives for a failure. It is the `reason` label of
// d8_registry_migration_pending, so it carries none of the request's error, which changes from one
// request to the next and would restart the alert's five minutes; the error goes to the log.
func upstreamRefusal(failure upstreamFailure, reference string) string {
	switch failure {
	case upstreamFailureNotFound:
		return fmt.Sprintf(upstreamCheckFailed+"the registry has no image %s, the one Deckhouse runs, "+
			"so after the handover no node could pull it; "+handoverWaits+"; "+pathHint,
			reference)
	case upstreamFailureDenied:
		// Path first: registry.deckhouse.io, like many registries, answers a path that does not
		// exist with 401 rather than 404.
		return fmt.Sprintf(upstreamCheckFailed+"the registry refused access to the image %s, the one "+
			"Deckhouse runs, which is also how many registries answer for a path that does not exist; "+
			handoverWaits+"; check that primary.upstream.path is "+pathPrefix+", and that "+
			"primary.upstream.auth gives access to it",
			reference)
	default:
		return fmt.Sprintf(upstreamCheckFailed+"asked from the master node for the image %s, the one "+
			"Deckhouse runs, the registry did not answer, or answered with an error; "+handoverWaits+
			", and the check is repeated every minute; check primary.upstream.host, "+
			"primary.upstream.scheme and primary.upstream.ca, and that the master nodes can reach the "+
			"registry",
			reference)
	}
}

// upstreamTarget is the image a check asks the upstream for.
type upstreamTarget struct {
	Upstream *ConfigUpstream
	Path     string
	Tag      string

	// Reference is `<host>/<path>:<tag>`, for the reason and the log.
	Reference string
}

// newUpstreamTarget is the image to ask for, or the refusal that needs no request.
func newUpstreamTarget(upstream *ConfigUpstream, image string) (upstreamTarget, string) {
	if upstream == nil {
		// Air-gap: the cache the nodes would be pointed at is rendered by the handover itself, empty.
		return upstreamTarget{}, upstreamCheckFailed + "primary.upstream is not set, so the module would " +
			"serve images from its cache alone, and the cache is created by the handover itself and is " +
			"empty: after the handover no node could pull the image Deckhouse runs; " + handoverWaits +
			"; set primary.upstream to the registry the cluster pulls from now, together with " +
			"storage.cache, and remove primary.upstream after the handover, once the cache is full: " +
			"until then the module keeps pulling from the upstream (D8RegistryAirGapTransitionHeld)"
	}

	tag, ok := imageTag(image)
	if !ok {
		return upstreamTarget{}, upstreamCheckFailed + "the tag of the image the d8-system/deckhouse " +
			"Deployment runs cannot be read, so there is no image to ask the registry for; " + handoverWaits
	}

	path := strings.Trim(upstream.Path, "/")
	if path == "" {
		// The path is the repository itself: no registry has a repository with an empty name.
		return upstreamTarget{}, fmt.Sprintf(upstreamCheckFailed+"primary.upstream.path is empty, but it "+
			"names the repository the Deckhouse image and the images of its modules are in "+
			"(<host>/<path>:<tag>, <host>/<path>@<digest>), and a registry has no repository with an "+
			"empty name, so after the handover no node could pull the Deckhouse image %s from %s; "+
			handoverWaits+"; "+pathHint,
			tag, upstream.Host)
	}

	return upstreamTarget{
		Upstream:  upstream,
		Path:      path,
		Tag:       tag,
		Reference: upstream.Host + "/" + path + ":" + tag,
	}, ""
}

// key identifies everything the verdict depends on, without holding a credential.
func (t upstreamTarget) key() string {
	encoded, _ := json.Marshal(struct {
		Upstream  *ConfigUpstream `json:"upstream"`
		Reference string          `json:"reference"`
	}{t.Upstream, t.Reference})
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

// reference names the image on the upstream. Built from the registry rather than parsed from a string:
// a parser takes `harbor/deckhouse/ee` for a repository on Docker Hub.
func (t upstreamTarget) reference() (name.Tag, error) {
	var options []name.Option
	if strings.EqualFold(t.Upstream.Scheme, "HTTP") {
		options = append(options, name.Insecure)
	}
	registry, err := name.NewRegistry(t.Upstream.Host, options...)
	if err != nil {
		return name.Tag{}, err
	}
	return registry.Repo(t.Path).Tag(t.Tag), nil
}

func (t upstreamTarget) authenticator() authn.Authenticator {
	// Only the pair: a license is resolved into one by buildRegistryConfig.
	if auth := t.Upstream.Auth; auth != nil && auth.Username != "" {
		return &authn.Basic{Username: auth.Username, Password: auth.Password}
	}
	return authn.Anonymous
}

// probeUpstream asks the upstream for the image and returns the reason the handover has to wait,
// empty when the upstream serves it.
func probeUpstream(ctx context.Context, logger go_hook.Logger, target upstreamTarget) string {
	reference, err := target.reference()
	if err != nil {
		logger.Warn("cannot name the image on the configured upstream",
			"image", target.Reference, "error", err.Error())
		return upstreamRefusal(upstreamFailureUnreachable, target.Reference)
	}

	ctx, cancel := context.WithTimeout(ctx, upstreamCheckTimeout)
	defer cancel()

	options := []remote.Option{
		remote.WithContext(ctx),
		remote.WithTransport(transportFor(target.Upstream.CA)),
		remote.WithAuth(target.authenticator()),
	}
	// HEAD first, since it transfers no manifest; a registry that does not answer HEAD on a manifest
	// is asked with GET.
	if _, err = remote.Head(reference, options...); err != nil {
		_, err = remote.Get(reference, options...)
	}
	if err != nil {
		logger.Warn("the configured upstream does not serve the image Deckhouse runs; the handover waits",
			"image", target.Reference, "error", err.Error())
		return upstreamRefusal(classifyUpstreamError(err), target.Reference)
	}

	logger.Info("the configured upstream serves the image Deckhouse runs", "image", target.Reference)
	return ""
}

// transports keeps one transport per certificate authority, so that a check every minute reuses its
// connection pool instead of opening a new one.
var transports sync.Map

func transportFor(ca string) http.RoundTripper {
	if ca == "" {
		return remote.DefaultTransport
	}

	sum := sha256.Sum256([]byte(ca))
	key := hex.EncodeToString(sum[:])
	if cached, ok := transports.Load(key); ok {
		return cached.(http.RoundTripper)
	}

	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	// A bundle that does not parse adds nothing, and the request then fails to verify the registry,
	// which the reason reports as a problem with primary.upstream.ca.
	pool.AppendCertsFromPEM([]byte(ca))

	base, ok := remote.DefaultTransport.(*http.Transport)
	if !ok {
		base = http.DefaultTransport.(*http.Transport)
	}
	configured := base.Clone()
	configured.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}

	actual, _ := transports.LoadOrStore(key, configured)
	return actual.(http.RoundTripper)
}

// imageTag is the tag of an image reference. The release controller always sets the deckhouse image
// by tag.
func imageTag(image string) (string, bool) {
	if image == "" {
		return "", false
	}
	reference, err := name.ParseReference(image)
	if err != nil {
		return "", false
	}
	tag, ok := reference.(name.Tag)
	if !ok {
		return "", false
	}
	return tag.TagStr(), true
}

// upstreamVerdict is what a request found.
type upstreamVerdict struct {
	At      time.Time
	Refusal string
}

// upstreamVerdicts keeps a verdict per configuration and image. Written by the probe hook, read by the
// gate; hooks run in the deckhouse process for its lifetime, so a restart asks again.
type upstreamVerdicts struct {
	mu    sync.Mutex
	byKey map[string]upstreamVerdict
}

var verdicts = &upstreamVerdicts{byKey: map[string]upstreamVerdict{}}

func (v *upstreamVerdicts) get(key string) (upstreamVerdict, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()

	verdict, ok := v.byKey[key]
	return verdict, ok
}

// put records a verdict and drops the ones nobody has asked about for upstreamVerdictRetention.
func (v *upstreamVerdicts) put(key string, verdict upstreamVerdict) {
	v.mu.Lock()
	defer v.mu.Unlock()

	v.byKey[key] = verdict
	for other, kept := range v.byKey {
		if verdict.At.Sub(kept.At) > upstreamVerdictRetention {
			delete(v.byKey, other)
		}
	}
}

func (v upstreamVerdict) fresh(now time.Time) bool {
	return !now.Before(v.At) && now.Sub(v.At) < upstreamVerdictTTL
}

// gateVerdict is the reason the handover waits on the upstream, from the last verdict the probe hook
// recorded. The gate never asks the registry itself: it runs in the main queue.
func gateVerdict(upstream *ConfigUpstream, image string) string {
	target, refusal := newUpstreamTarget(upstream, image)
	if refusal != "" {
		return refusal
	}
	if verdict, ok := verdicts.get(target.key()); ok {
		return verdict.Refusal
	}
	return upstreamCheckNotRun + "the registry is asked for the image " + target.Reference +
		", the one Deckhouse runs, within a minute; " + handoverWaits
}
