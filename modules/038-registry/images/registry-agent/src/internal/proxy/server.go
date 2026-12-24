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

package proxy

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	registryv1alpha1 "github.com/deckhouse/deckhouse/go_lib/registry/apis/deckhouse.io/v1alpha1"
	constant "github.com/deckhouse/deckhouse/go_lib/registry/const"

	"github.com/deckhouse/registry-agent/internal/metrics"
)

const (
	// DefaultResponseTimeout is how long a target has to produce response headers.
	//
	// Short, because everything it covers is small: a connection, a challenge, a token,
	// and a set of headers. A registry that cannot manage those in a minute is one the
	// next target should be tried instead of.
	DefaultResponseTimeout = time.Minute

	// DefaultIdleTimeout is how long a transfer may produce nothing before it is
	// abandoned.
	//
	// Below containerd's `image_pull_progress_timeout`, which Deckhouse sets to five
	// minutes, so that a stalled transfer is the agent's to fail over rather than
	// containerd's to give up on. Generous all the same: it is not measuring how long
	// an image takes, only how long nothing at all has happened.
	DefaultIdleTimeout = 2 * time.Minute

	// DefaultDialTimeout is how long opening a connection to a target may take.
	//
	// A third of what the standard library allows, because the address that does not answer is
	// usually the leader's, on a node that has gone silent, and every pull on this node waits it
	// out before the next target is asked. The targets are a replica in the cluster's own network
	// and a registry that serves images to the whole world; neither needs ten seconds to accept a
	// connection unless something is wrong with it.
	DefaultDialTimeout = 10 * time.Second

	// h2PingAfter and h2PingTimeout probe an HTTP/2 connection that has gone quiet.
	//
	// The agent talks to the store over HTTP/2, so every request to a replica shares one
	// connection. When the node behind it disappears without a reset, nothing on that
	// connection fails by itself: each request multiplexed into it sits there until its own
	// response timeout, and new ones keep being sent into it, because the pool still holds it as
	// open. A ping after a quiet spell, and closing the connection when it goes unanswered,
	// turns that into one failure about half a minute in, after which requests dial afresh and
	// meet DefaultDialTimeout instead.
	//
	// Answered by the peer's protocol stack rather than by the registry, so a transfer that is
	// merely slow, or a pull-through leader still fetching from its own upstream, keeps its
	// connection.
	h2PingAfter   = 15 * time.Second
	h2PingTimeout = 10 * time.Second

	// transferKeepAliveInterval and transferKeepAliveProbes make a blob connection whose peer
	// disappeared fail on the same schedule an HTTP/2 connection does: the kernel probes it once it
	// has been quiet for h2PingAfter and gives up after the probes go unanswered — 25 s in all,
	// against the two minutes of IdleTimeout. Answered by the peer's kernel, so a slow registry
	// keeps its connection just as it keeps an HTTP/2 one.
	transferKeepAliveInterval = 5 * time.Second
	transferKeepAliveProbes   = 2

	// transferIdleConnsPerHost is how many finished blob connections to one registry are kept for
	// the next layer. containerd fetches up to eight layers of an image at once (the
	// max_concurrent_downloads bashible sets), and the standard library's default of two would close
	// six of them as each image finishes and handshake again for the next one.
	transferIdleConnsPerHost = 8
)

// Layout provides the current node layout. An interface so the server does not care
// whether it came from the API server or from the copy on disk.
type Layout interface {
	Current() *registryv1alpha1.RegistryNodeSpec
}

// LayoutFunc adapts a function to Layout.
type LayoutFunc func() *registryv1alpha1.RegistryNodeSpec

func (f LayoutFunc) Current() *registryv1alpha1.RegistryNodeSpec { return f() }

// Server answers the container runtime's registry requests.
type Server struct {
	Log *slog.Logger

	// Layout is where the routing rules come from.
	Layout Layout

	// Self is the agent's own endpoint, used to refuse a request that names it.
	Self string

	// Metrics is what the agent reports about the pulls passing through it. Optional:
	// nothing about serving a pull may depend on whether anyone is watching.
	Metrics *metrics.Metrics

	// ResponseTimeout bounds getting an answer out of a target: the connection, the
	// authentication it demands, and the response headers. Without it a hung registry
	// would hold the pull for as long as it likes, and a fallback that never gets
	// tried is not a fallback.
	//
	// It deliberately does NOT bound the transfer that follows. A single deadline over
	// the whole attempt cannot tell a hung registry from a large image on a slow link:
	// a container disk of a virtual machine is tens of gigabytes, and any deadline
	// generous enough to carry it is far too generous to detect a registry that stopped
	// answering. What separates the two is not how long the transfer takes but whether
	// bytes are still arriving, which is what IdleTimeout measures.
	ResponseTimeout time.Duration

	// IdleTimeout is how long a transfer already under way may produce nothing before
	// it is abandoned.
	//
	// Reset by every byte that arrives, so a transfer that is merely slow runs for as
	// long as it needs, while one that has stalled is cut promptly. This is the same
	// shape as containerd's own `image_pull_progress_timeout`, and it has to stay below
	// it: whichever side gives up first decides what happens next, and the agent giving
	// up means the next target is tried, while containerd giving up means the pull
	// fails.
	IdleTimeout time.Duration

	// DialTimeout bounds opening a connection to a target. Zero means DefaultDialTimeout.
	DialTimeout time.Duration

	// TrustDir is where Deckhouse stages the certificate authorities this cluster
	// accepts, one file per registry — see DefaultTrustDir. Empty leaves the agent with
	// its image's own bundle, which knows nothing the cluster was told.
	TrustDir string

	// StorageFailed is told when the Storage endpoint of the layout failed a request: it could
	// not be reached, the connection or the handshake broke, or it answered with a server error.
	// Not when it answered 404 or refused the credentials: it is up then, and moving would not
	// help. Nor when, as a tentative target (Target.Tentative, the Flant module source), it answered
	// with an error status, 4xx or 5xx, while the decision has any other target, before it or after
	// it: that answer is passed over, not held against the store.
	//
	// The agent re-reads its layout on it (agent.Loop.RereadNow). This endpoint is the one the
	// image set is asked for, with no other replica to fail over to, so a node that stays on an
	// endpoint that has stopped cannot pull until it reads where the controller moved it.
	//
	// Optional. Called on the request's own goroutine, so it must not block.
	StorageFailed func()

	// trust is the staged authorities as last read, refreshed by RefreshTrust.
	trust atomic.Pointer[trustBundle]

	// clients are HTTP clients per certificate authority. Cached because building one
	// parses a certificate bundle, and that would otherwise happen on every layer of
	// every image. Replaced as a whole when the staged authorities change, so a cached
	// client can never outlive the trust it was built from.
	clients atomic.Pointer[clientCache]

	auth authenticator

	// serving reports whether the listener is up, for the status the agent publishes.
	serving atomic.Bool

	// demoted holds the addresses that failed recently, so that requests stop beginning with
	// them — see demotions.
	demoted demotions

	// mirrorRefused holds the digests a mirror served wrong content for, so that they are not asked
	// of it again for a while. See verifiedBody.
	mirrorRefused refusedDigests

	// failing records targets whose last attempt did not work, keyed by name.
	//
	// Kept as "known to be failing" rather than "known to work" on purpose: a node
	// that has pulled nothing yet has tried nothing, and reporting an empty set of
	// usable backends there would read as a broken agent rather than an idle one.
	failing sync.Map
}

// Serving reports whether the proxy is answering.
func (s *Server) Serving() bool { return s.serving.Load() }

// Usable narrows a list of backend names to those not known to be failing.
//
// Answers "which of these would I currently use", which is weaker than a live probe
// and deliberately so: probing every backend on every pass would put load on the
// registry proportional to the size of the cluster, for information that the next
// real pull produces for free.
func (s *Server) Usable(names []string) []string {
	usable := make([]string, 0, len(names))
	for _, name := range names {
		if _, broken := s.failing.Load(name); !broken {
			usable = append(usable, name)
		}
	}
	return usable
}

func (s *Server) markFailing(name string) { s.failing.Store(name, struct{}{}) }
func (s *Server) markWorking(name string) { s.failing.Delete(name) }

// Handler is the HTTP handler of the proxy.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// The runtime checks the endpoint before using it. Answered locally: it says
	// something about the agent, not about any registry, and making it depend on a
	// registry being reachable would take the node down with the registry.
	mux.HandleFunc("/v2/", func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/v2/" {
			writer.Header().Set("Docker-Distribution-Api-Version", "registry/2.0")
			writer.WriteHeader(http.StatusOK)
			return
		}
		s.forward(writer, request)
	})

	mux.HandleFunc("/healthz", func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusOK)
	})

	return mux
}

// Listen starts serving over TLS until the context is cancelled.
//
// The certificate comes from the configuration rather than from files named here, so it
// can be reloaded as it rotates: restarting the agent to pick up a new one would mean a
// window in which nothing on the node can pull.
func (s *Server) Listen(ctx context.Context, address string, tlsConfig *tls.Config) error {
	server := &http.Server{
		Addr:              address,
		Handler:           s.Handler(),
		TLSConfig:         tlsConfig,
		ReadHeaderTimeout: 30 * time.Second,
	}

	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdown)
	}()

	s.serving.Store(true)
	defer s.serving.Store(false)

	// Empty paths: the certificate is served from TLSConfig.
	if err := server.ListenAndServeTLS("", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serving on %s: %w", address, err)
	}
	return nil
}

// forward sends the request to the first target that answers.
func (s *Server) forward(writer http.ResponseWriter, request *http.Request) {
	namespace := request.URL.Query().Get("ns")

	decision, err := Resolve(namespace, request.URL.Path, s.Layout.Current(), s.Self)
	if err != nil {
		s.Log.Warn("cannot route the request",
			"namespace", namespace, "path", request.URL.Path, "error", err.Error())
		s.count("none", metrics.ResultUnroutable)
		http.Error(writer, err.Error(), http.StatusBadGateway)
		return
	}

	decision.Targets = s.mirrorTargetsFor(request, decision.Targets)

	// Whatever failed a moment ago is asked last rather than first. Only reordered, never
	// removed: when nothing else answers it is still worth asking.
	promoted := s.demoted.order(decision.Targets)

	// A failure only demotes a target when there is another one to prefer. With a single
	// target there is no order to change, and recording it would keep a set of every
	// unreachable registry any pod on the node ever named.
	alternatives := len(decision.Targets) > 1

	var lastStatus int
	var lastError error

	// held is a missing image reported by a target that demotion moved ahead of another, kept
	// back until the targets passed over have been asked too — see below.
	var held *http.Response
	var heldTarget *Target

	for i := range decision.Targets {
		target := &decision.Targets[i]

		// When the attempt began, not when it failed, is what tells a repeat from the same
		// outage seen late — see demotions.fail.
		started := s.demoted.clock()
		response, err := s.attempt(request.Context(), request, target, decision.Kind)
		if err != nil {
			lastError = err
			// The client gave up: containerd abandons a pull for reasons of its own, and an
			// attempt it cut short says nothing about whether the registry would have answered.
			// Nothing is held against the target or counted as its failure, and the targets
			// after it are not asked: every one would fail the same way, on the same context.
			if request.Context().Err() != nil {
				break
			}

			// Not demoted either when its token service turned the credentials down. That is the
			// refusal of our credentials further below (refusedOurs), arriving one step earlier, and
			// a registry that answers is not one to route around for reachability. It is marked
			// failing just as that refusal is, the store asked tentatively for the Flant source
			// included: its token service refuses an account, never a scope — a repository the
			// account may not read gets a token that grants nothing, and the store's own refusal of
			// that token is what the tentative branch below passes over — so the refusal here is the
			// image set's next refusal too.
			//
			// A mirror is the exception: its refusal is held against it, because nothing else
			// does — the backends behind it answer, so the pull succeeds, and without a demotion
			// every request by digest would pay for another token exchange it is refused.
			refused := isCredentialRefusal(err)
			if alternatives && (!refused || target.Mirror != "") {
				s.demoted.fail(target, started)
			}
			if unreachable(request.Context(), err) {
				s.storageFailed(decision.Kind, target)
			}
			s.markFailing(target.Name)
			switch {
			case refused && target.Mirror != "":
				s.failover(target.Name, metrics.ReasonRefused)
				s.mirrorResult(target, metrics.MirrorRefused)
			case refused:
				s.failover(target.Name, metrics.ReasonUnauthorized)
			default:
				s.failover(target.Name, metrics.ReasonUnreachable)
				s.mirrorResult(target, metrics.MirrorUnavailable)
			}
			s.Log.Warn("a target did not answer, trying the next one",
				"target", target.Name, "host", target.Host, "error", err.Error())
			continue
		}

		// A mirror's answer short of the content is never the answer: see Target.Mirror.
		if target.Mirror != "" && response.StatusCode >= http.StatusBadRequest {
			s.passOverMirror(target, response, started)
			continue
		}

		// Nor a tentative target's, while there is another target to answer: see Target.Tentative.
		//
		// Ahead of the refusal of our credentials below, and that is the point of it. A store replica
		// that predates its mapping of the Flant source asks the upstream for a path the upstream does
		// not have, and may pass on the upstream's refusal; and a refusal may be of the source's scope
		// alone. Taken for the store refusing the agent, it would mark the store failing — dropping it
		// from the node's active backends, which the image set's own requests decide. Its token service
		// refusing the agent is the store refusing it, for the image set as much, and is held against it
		// where the attempt fails, above.
		//
		// The token a refusal came with is forgotten all the same, and the refusal counted as a
		// failover. Whether the store refused the token or passed on a refusal cannot be told from the
		// answer, and the two mistakes cost differently: a token forgotten for nothing is one more
		// exchange at the store's own token service, while a token kept that the store no longer
		// accepts — its token key replaced — is offered again on every Flant request until it expires,
		// with the source served from the upstream meanwhile, or not at all while that is down.
		//
		// Not recorded as lastStatus either. Should the other targets fail, the client is told what they
		// did, as it was before the store was asked at all.
		//
		// Decided by the number of targets and not by the position: demotion can move the store behind
		// the upstream, and its miss is no more the answer there. The upstream's own miss is then the one
		// kept back for the end, as it is for any target demotion moved ahead of another.
		if target.Tentative && alternatives && response.StatusCode >= http.StatusBadRequest {
			_ = response.Body.Close()
			if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
				// The request as it reached the target, as in the refusal below.
				s.auth.forget(target, response.Request.Header.Get("Authorization"))
				s.failover(target.Name, metrics.ReasonUnauthorized)
				s.Log.Warn("a target asked only in case it holds the content refused the request, trying the next one",
					"target", target.Name, "host", target.Host, "path", target.Path, "status", response.Status,
					"challenge", response.Header.Get("WWW-Authenticate"))
				continue
			}
			// A miss is ordinary, as it is for a mirror: the upstream lacks the content too, or the
			// replica predates the store's mapping of the source.
			log := s.Log.Info
			if response.StatusCode == http.StatusNotFound {
				log = s.Log.Debug
			}
			log("a target asked only in case it holds the content does not serve it, trying the next one",
				"target", target.Name, "host", target.Host, "path", target.Path, "status", response.Status)
			continue
		}

		// A target that refused credentials the agent supplied is a target that failed, and
		// its refusal must not be handed to the client.
		//
		// Which of the two it is turns on whose credentials were at stake, not on the status
		// code. Where the agent holds none it adds none and the client's own may still work,
		// so that challenge has to reach the client for a private pull to be possible at
		// all. Where the agent does hold them, they are the only ones that can work.
		//
		// Relaying that second kind is worse than useless: the challenge names the backend's
		// own token endpoint, so the client leaves the agent and dials a host it has no
		// reason to trust — reporting an unknown certificate authority for an address it
		// should never have contacted, while the next backend is never asked.
		//
		// Not a reason to demote it. It answered, and what it refused is a question of
		// credentials, which the next request carries just the same wherever it is sent.
		refusedOurs := !target.Auth.IsEmpty() &&
			(response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden)
		if refusedOurs {
			lastStatus = response.StatusCode
			// The request as it reached the target, so the token forgotten is the one it
			// refused and not one obtained since by a request running alongside.
			s.auth.forget(target, response.Request.Header.Get("Authorization"))
			s.markFailing(target.Name)
			s.failover(target.Name, metrics.ReasonUnauthorized)
			_ = response.Body.Close()
			s.Log.Warn("a target refused the agent's credentials, trying the next one",
				"target", target.Name, "host", target.Host, "status", response.Status,
				"challenge", response.Header.Get("WWW-Authenticate"))
			continue
		}

		if response.StatusCode >= http.StatusInternalServerError {
			// Whether or not another target follows: in an air-gapped cluster this
			// endpoint is the only one, and its 5xx is relayed below as it is.
			s.storageFailed(decision.Kind, target)
		}

		// Only a server-side failure is worth another target. A 404 means the image is
		// genuinely not there, and asking the upstream for it is exactly what the cache
		// is supposed to do — but that is the cache's job, not the agent's: retrying a
		// 404 here would turn every missing tag into a request to every backend.
		//
		// A missing image already held back counts as a target after it: a server error from
		// the last one is no better an answer than that.
		if response.StatusCode >= http.StatusInternalServerError && (i+1 < len(decision.Targets) || held != nil) {
			lastStatus = response.StatusCode
			s.demoted.fail(target, started)
			s.markFailing(target.Name)
			s.failover(target.Name, metrics.ReasonServerError)
			_ = response.Body.Close()
			s.Log.Warn("a target failed, trying the next one",
				"target", target.Name, "host", target.Host, "status", response.Status)
			continue
		}

		// It answered, so whatever was wrong with it before is no longer true. A server error
		// from the last target is relayed because there is nothing left to try, which says
		// nothing good about it, so that one leaves its demotion where it was.
		if response.StatusCode < http.StatusInternalServerError {
			s.demoted.succeed(target)
		}
		s.markWorking(target.Name)

		// Not relayed yet, though, when it is a 404 from a target that is only being asked first
		// because the one the layout put ahead of it failed a moment ago. The rule above holds
		// because the cache comes first and fetches what it lacks from the upstream, so its 404
		// speaks for both. Turned round, it does not: the upstream knows nothing of what the
		// cache holds, and an image gone from the upstream or never in it may well be there.
		// Relayed as it is, demotion would change the answer rather than only the wait — "not
		// first" turned into "not at all" for the length of the window.
		//
		// So the targets passed over are asked as well, as they would have been without
		// demotion, and the 404 is the answer only when none of them gives a better one. Only a
		// missing image pays for that, and it pays what every request paid before demotion.
		if response.StatusCode == http.StatusNotFound && promoted[i] {
			if held == nil {
				held, heldTarget = response, target
			} else {
				_ = response.Body.Close()
			}
			s.Log.Info("a target does not have the image, asking the ones demoted behind it",
				"target", target.Name, "host", target.Host)
			continue
		}

		if held != nil {
			_ = held.Body.Close()
		}
		if target.Mirror != "" {
			// Counted as a hit by verifiedBody, once the content is known to be right.
			response.Body = s.verifiedBody(request, response, target)
		}
		s.count(string(decision.Kind), result(response.StatusCode))
		s.relay(writer, response, request.URL.Path, target.Path, namespace)
		return
	}

	if held != nil {
		s.count(string(decision.Kind), result(held.StatusCode))
		s.relay(writer, held, request.URL.Path, heldTarget.Path, namespace)
		return
	}

	s.count(string(decision.Kind), metrics.ResultAllFailed)

	switch {
	case lastStatus != 0:
		http.Error(writer, fmt.Sprintf("every registry failed, the last with %d", lastStatus), http.StatusBadGateway)
	case lastError != nil:
		http.Error(writer, fmt.Sprintf("no registry could be reached: %v", lastError), http.StatusBadGateway)
	default:
		http.Error(writer, "no registry to try", http.StatusBadGateway)
	}
}

// storageFailed passes on that the Storage endpoint failed a request, when that is the target
// that failed.
//
// The kind is checked as well as the name: a route is named after the host it matches, and
// nothing stops a host being called `Storage`.
func (s *Server) storageFailed(kind Kind, target *Target) {
	if s.StorageFailed == nil || kind != KindPrimary || target.Name != string(registryv1alpha1.BackendStorage) {
		return
	}
	s.StorageFailed()
}

// unreachable tells a target that could not be talked to from a request that failed for any
// other reason.
//
// The transport wraps everything that happens on the wire in a *url.Error: a refused or reset
// connection, a failed TLS handshake, a target that did not answer in time. That is true of the
// token exchange too, which goes to the same replica. What is left out is the agent's own
// trouble — a certificate authority that does not parse, a request it could not build, a token
// service that refused the credentials — and the client giving up, which cancels the request and
// says nothing about the target.
func unreachable(ctx context.Context, err error) bool {
	if ctx.Err() != nil {
		return false
	}
	var transport *url.Error
	return errors.As(err, &transport) && transport.Op != "parse"
}

// result names what a registry's answer amounts to.
//
// A 404 is deliberately its own outcome and not a failure: a missing tag is the ordinary
// answer to a question about an image that does not exist, and counting it as an error
// would make every probe for an optional image look like a broken registry.
func result(status int) string {
	switch {
	case status == http.StatusNotFound:
		return metrics.ResultNotFound
	case status >= http.StatusInternalServerError:
		return metrics.ResultUnavailable
	default:
		return metrics.ResultServed
	}
}

func (s *Server) count(kind, outcome string) {
	if s.Metrics == nil {
		return
	}
	s.Metrics.Requests.WithLabelValues(kind, outcome).Inc()
}

func (s *Server) failover(target, reason string) {
	if s.Metrics == nil {
		return
	}
	s.Metrics.Failovers.WithLabelValues(target, reason).Inc()
}

// attempt sends the request to one target, for a decision of the kind given.
func (s *Server) attempt(
	ctx context.Context, original *http.Request, target *Target, kind Kind,
) (*http.Response, error) {
	// The challenge and the token are asked over the client every other request uses; only the
	// transfer itself goes over its own connection — see transfer.
	client, err := s.client(target.CA, false)
	if err != nil {
		return nil, err
	}
	sender := client
	if transfer(original.Method, target.Path) {
		if sender, err = s.client(target.CA, true); err != nil {
			return nil, err
		}
	}

	// Cancellable but without a deadline of its own. The phase that has to be bounded
	// in wall-clock time is answered by the transport's ResponseHeaderTimeout, and the
	// one that must not be is the body, so the only thing this context carries is the
	// ability to abandon the transfer — on a stalled read, or when the body is closed.
	ctx, cancel := context.WithCancel(ctx)

	request, err := http.NewRequestWithContext(ctx, original.Method, target.URL(), nil)
	if err != nil {
		cancel()
		return nil, err
	}

	// The query carries pagination (`tags/list?last=...&n=...`); without it every page is the first.
	// `ns` is containerd's routing hint for this agent, and a mirror upstream would misread it.
	query := original.URL.Query()
	query.Del("ns")
	request.URL.RawQuery = query.Encode()

	// Only what the registry protocol needs. Copying the whole set would forward
	// cookies and anything else the client happens to carry to a third party.
	for _, header := range []string{"Accept", "Accept-Encoding", "Range", "User-Agent"} {
		// Not the client's to a mirror: its content is checked against the digest as it passes, and
		// the digest is of the content itself. With no Accept-Encoding of ours the transport asks for
		// gzip itself and decodes it on the way in, so what is checked is the content; passed on, the
		// client's header made the transport hand over the encoded bytes, which failed the check and
		// had a correct digest refused for an hour. See verifiedBody.
		if header == "Accept-Encoding" && target.Mirror != "" {
			continue
		}
		for _, value := range original.Header.Values(header) {
			request.Header.Add(header, value)
		}
	}

	// The image set's own upstream is asked for anonymously too, where the cluster holds no
	// credentials for it and the client brought none — whoever the client is. A challenge relayed
	// instead was answered by nobody:
	//
	//   - a process on the node was told on `/v2/` that the agent wants no authentication, so it never
	//     tries: the Deckhouse controller listing a module source on a public upstream got that
	//     upstream's 401 and stopped there;
	//   - the container runtime does try, but at the token service the challenge names, over its
	//     connection to the agent, which trusts the system's authorities and the agent's own and not
	//     the upstream's `ca`. Behind a private authority — a corporate Harbor, Nexus or Artifactory
	//     with no account given to the cluster — every token was refused on the certificate, and the
	//     node pulled nothing.
	//
	// The agent holds that authority, so it asks. A client that brought credentials keeps them, and
	// a challenge the agent cannot answer reaches the client as before — see retryAnonymously. A
	// registry the image set does not live on is the client's to answer, as it always was: its pull
	// may need a pod's pull secret, which only the runtime has.
	anonymous := target.Auth.IsEmpty() && (target.Mirror != "" ||
		(ownUpstream(kind) && original.Header.Get("Authorization") == ""))

	switch {
	case anonymous:
		// A mirror the cluster holds no credentials for is asked anonymously. The client's own are
		// never its to see: they were offered to whatever challenged the client, which was a backend
		// or the registry the client named, and a mirror is trusted with no more than its
		// availability. A process that brought none is asked the same way. Anonymously still means
		// with a token where the target wants one, as a public Harbor project or the CE registry
		// does — see retryAnonymously.
		s.auth.authorizeAnonymously(request, target)
	case target.Auth.IsEmpty():
		// A target we hold no credentials for, reached with the client's own instead.
		//
		// Almost always a registry nobody configured. The credentials arrive here because
		// the runtime offers them to whatever host it contacts, and relaying them is the
		// only way a private third-party image can be pulled at all — the alternative is an
		// unconfigured registry that stops working the moment the agent is on the node.
		//
		// Keyed on whether WE have credentials rather than on the kind of decision: a
		// registry the cluster was given credentials for gets ours whichever rule routed
		// the request, one it was not gets the client's. The challenge travels back the same
		// way, since response headers are relayed as they are.
		for _, value := range original.Header.Values("Authorization") {
			request.Header.Add("Authorization", value)
		}
	default:
		// A target the cluster holds credentials for is reached with those. The client's
		// own are deliberately NOT passed on here: they belong to whoever wrote the
		// imagePullSecret, and sending them to the Deckhouse upstream would hand them to a
		// party they were never meant for.
		//
		// Bounded on its own, and by wall-clock time rather than by progress: a challenge
		// and a token are small exchanges that belong to answering, not to transferring,
		// so they are held to the same deadline as the response headers they precede.
		authCtx, authCancel := context.WithTimeout(ctx, s.responseTimeout())
		err := s.auth.authorize(authCtx, client, request, target)
		authCancel()
		if err != nil {
			cancel()
			return nil, err
		}
	}

	response, err := sender.Do(request)
	if err == nil && anonymous && response.StatusCode == http.StatusUnauthorized {
		response, err = s.retryAnonymously(ctx, client, sender, request, target, response)
	}
	if err != nil {
		cancel()
		return nil, err
	}

	// The body is streamed to the client, so the request outlives this function and
	// the cancel has to travel with the body rather than fire here. Until it is closed,
	// what keeps a stalled transfer from lasting forever is the idle timeout, since the
	// context deliberately carries no deadline of its own.
	response.Body = newIdleBody(response.Body, s.idleTimeout(), cancel)
	return response, nil
}

// retryAnonymously answers a mirror's bearer challenge with an anonymous token and asks again.
//
// The challenge cannot go to the runtime, as a backend's does: see Target.Mirror. Without this a
// public project on a registry with token authentication — the usual Harbor proxy cache — refused
// every request, and the mirror was never used. Any other challenge is left as it is, a refusal.
//
// The same for the image set's own upstream, asked by a client that brought no credentials — see
// attempt.
//
// The token is asked for over client, as every authentication exchange is; the request is asked
// again over sender, the client it was sent with the first time — see transfer.
func (s *Server) retryAnonymously(
	ctx context.Context, client, sender *http.Client, request *http.Request, target *Target, response *http.Response,
) (*http.Response, error) {
	// A token it was sent and refused is not offered again. See authenticator.forget.
	s.auth.forget(target, request.Header.Get("Authorization"))

	authCtx, authCancel := context.WithTimeout(ctx, s.responseTimeout())
	token, bearer, err := s.auth.anonymousToken(authCtx, client, target, response.Header.Get("WWW-Authenticate"))
	authCancel()
	if !bearer {
		return response, nil
	}
	if err != nil && target.Mirror == "" {
		// Not a mirror, so not a target that failed: the challenge goes back as it came, as it did
		// before the agent tried to answer it, and the order targets are tried in stays as it was.
		if ctx.Err() == nil {
			s.Log.Warn("an anonymous token was not issued, relaying the challenge",
				"target", target.Name, "host", target.Host, "error", err.Error())
		}
		return response, nil
	}
	_ = response.Body.Close()
	if err != nil {
		return nil, err
	}

	retry := request.Clone(ctx)
	retry.Header.Set("Authorization", "Bearer "+token)
	return sender.Do(retry)
}

// ownUpstream reports whether a decision of this kind is answered by the image set's own backends —
// the store, and the upstream it is filled from, by the image set's paths or beside them — rather
// than by a registry the image set does not live on: an additional route, a registry the cluster
// holds credentials for by its own name, or one nobody configured.
func ownUpstream(kind Kind) bool {
	return kind == KindPrimary || kind == KindUpstreamSibling
}

// transfer reports whether a request fetches a blob — the bytes of an image rather than a
// question about it — and so goes over a connection of its own, in HTTP/1.1.
//
// Over HTTP/2 every blob the node pulls from one registry shares one connection, and a Go
// registry (distribution, which DVCR and the in-cluster cache both are) hands its connection one
// 32 KiB write at a time from a single goroutine. That connection is then the ceiling for
// every layer in flight on the node: through the agent a blob arrived at a third of the speed
// the runtime gets from the same registry directly, and three layers at once arrived no faster
// than one. One connection per blob is what the runtime itself does, and it scales with the
// number of layers.
//
// Manifests, tags and the authentication exchange stay on the shared HTTP/2 connection: they
// are small, and they come first in every pull, so its pings still notice a registry that went
// away before the transfers do.
func transfer(method, path string) bool {
	if method != http.MethodGet {
		return false
	}
	_, remainder, err := splitAPIPath(path)
	return err == nil && strings.HasPrefix(remainder, "/blobs/")
}

// responseTimeout is how long a target has to answer, defaulted.
func (s *Server) responseTimeout() time.Duration {
	if s.ResponseTimeout > 0 {
		return s.ResponseTimeout
	}
	return DefaultResponseTimeout
}

// dialTimeout is how long opening a connection may take, defaulted.
func (s *Server) dialTimeout() time.Duration {
	if s.DialTimeout > 0 {
		return s.DialTimeout
	}
	return DefaultDialTimeout
}

// idleTimeout is how long a transfer may produce nothing, defaulted.
func (s *Server) idleTimeout() time.Duration {
	if s.IdleTimeout > 0 {
		return s.IdleTimeout
	}
	return DefaultIdleTimeout
}

// relay streams the response through, without buffering.
//
// Nothing is written to disk and nothing is held in memory: a layer can be gigabytes,
// and the agent runs on every node.
func (s *Server) relay(
	writer http.ResponseWriter, response *http.Response, requested, sent, namespace string,
) {
	defer func() { _ = response.Body.Close() }()

	for key, values := range response.Header {
		for _, value := range values {
			if http.CanonicalHeaderKey(key) == "Link" {
				value = restorePath(value, requested, sent, namespace)
			}
			writer.Header().Add(key, value)
		}
	}
	writer.WriteHeader(response.StatusCode)

	if _, err := io.Copy(writer, response.Body); err != nil {
		// The status line is already sent, so there is nothing to report to the client
		// except the shape of the answer itself: the runtime has to see a body that ends
		// where it should not, and retry from the offset it reached.
		s.Log.Warn("the transfer was interrupted", "error", err.Error())

		// Aborting the connection rather than returning, because returning would finish
		// the response cleanly. Where the upstream declared a Content-Length that is
		// merely untidy — the client counts the bytes and sees they are short — but a
		// chunked response has no count, so a truncated body would be terminated with a
		// correct final chunk and read as complete. The client would then verify a digest
		// over half an image and start again from nothing, with no indication of why.
		//
		// ErrAbortHandler is the standard library's way to say this: the server closes
		// the connection without logging a panic of its own.
		panic(http.ErrAbortHandler)
	}
}

// Upstream registries may return absolute pagination URLs under their own path;
// strip the origin and restore the request path and namespace to keep the client on this proxy.
func restorePath(header, requested, sent, namespace string) string {
	if requested == "" || sent == "" {
		return header
	}

	var rewritten strings.Builder
	start, quoted := 0, false

	for i := 0; i < len(header); i++ {
		switch {
		case quoted && header[i] == '\\':
			i++
			continue
		case header[i] == '"':
			quoted = !quoted
			continue
		case quoted || header[i] != '<':
			continue
		}

		end := strings.IndexByte(header[i+1:], '>')
		if end == -1 {
			break
		}

		end += i + 1
		rewritten.WriteString(header[start : i+1])
		rewritten.WriteString(rewriteLinkTarget(header[i+1:end], requested, sent, namespace))
		start, i = end, end
	}

	rewritten.WriteString(header[start:])

	return rewritten.String()
}

func rewriteLinkTarget(raw, requested, sent, namespace string) string {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Path != sent {
		return raw
	}

	addNS := namespace != "" && !equalHost(namespace, constant.Host) && !parsed.Query().Has("ns")
	if parsed.Scheme == "" && parsed.Host == "" && requested == sent && !addNS {
		return raw
	}

	parsed.Scheme = ""
	parsed.Opaque = ""
	parsed.User = nil
	parsed.Host = ""
	parsed.Path = requested
	parsed.RawPath = ""

	if addNS {
		// Append without re-encoding the upstream's opaque pagination cursor.
		if parsed.RawQuery != "" {
			parsed.RawQuery += "&"
		}

		parsed.RawQuery += "ns=" + url.QueryEscape(namespace)
	}

	return parsed.String()
}

// clientCache holds the built clients. Its own type so the whole set can be swapped when
// the trust it was built from changes.
type clientCache struct {
	byAuthority sync.Map
}

// CloseIdle releases the pooled connections of every client in the cache, which is what
// makes replacing the cache free rather than a leak of open sockets.
func (c *clientCache) CloseIdle() {
	c.byAuthority.Range(func(_, value any) bool {
		value.(*http.Client).CloseIdleConnections()
		return true
	})
}

// client returns an HTTP client trusting the given certificate authority, together with
// the authorities Deckhouse staged on this node.
//
// The staged ones are added to every client, including the one for a target that named no
// authority of its own: that target is a registry the agent forwards to untouched, and
// under the agent it is the only party left that can verify it — every registry reaches
// the runtime through one drop-in, so the per-registry configuration the runtime used to
// hold is gone. Without them a ModuleSource with its own authority cannot be pulled from
// at all, while its certificate sits on the node's filesystem.
//
// `bulk` asks for the client that carries blobs: HTTP/1.1 only — see transfer.
func (s *Server) client(certificateAuthority string, bulk bool) (*http.Client, error) {
	staged := s.trust.Load()

	key := certificateAuthority
	if staged != nil {
		key = staged.digest + "\x00" + certificateAuthority
	}
	if bulk {
		key += "\x00bulk"
	}

	cache := s.clients.Load()
	if cache == nil {
		cache = new(clientCache)
		if !s.clients.CompareAndSwap(nil, cache) {
			cache = s.clients.Load()
		}
	}

	if cached, ok := cache.byAuthority.Load(key); ok {
		return cached.(*http.Client), nil
	}

	transport := http.DefaultTransport.(*http.Transport).Clone()
	// The one deadline that belongs on the transport rather than on a context: it stops
	// at the response headers and leaves the body alone, which is exactly the split this
	// proxy needs. A context deadline cannot express that — it would carry on into the
	// transfer and cut a large image that is arriving perfectly well.
	transport.ResponseHeaderTimeout = s.responseTimeout()
	// The standard library's dialer, with the standard keep-alive, and a shorter limit on
	// connecting — see DefaultDialTimeout.
	transport.DialContext = (&net.Dialer{Timeout: s.dialTimeout(), KeepAlive: 30 * time.Second}).DialContext
	// Health pings for HTTP/2 — see h2PingAfter. The clone keeps ForceAttemptHTTP2, so a
	// target that offers HTTP/2 gets it even with the trust configured below.
	transport.HTTP2 = &http.HTTP2Config{SendPingTimeout: h2PingAfter, PingTimeout: h2PingTimeout}
	if bulk {
		protocols := new(http.Protocols)
		protocols.SetHTTP1(true)
		transport.Protocols = protocols
		transport.HTTP2 = nil
		transport.MaxIdleConnsPerHost = transferIdleConnsPerHost
		// What the pings do for HTTP/2, done by the kernel — see transferKeepAliveInterval.
		transport.DialContext = (&net.Dialer{
			Timeout: s.dialTimeout(),
			KeepAliveConfig: net.KeepAliveConfig{
				Enable:   true,
				Idle:     h2PingAfter,
				Interval: transferKeepAliveInterval,
				Count:    transferKeepAliveProbes,
			},
		}).DialContext
	}
	// The TLS settings are always this client's own, never the clone's. Cloning the default
	// transport sets the original up for HTTP/2 first, which writes `h2` into its TLS settings,
	// so a clone offers HTTP/2 to every target whatever its Protocols say. For the client that
	// carries blobs that is fatal rather than slow: a target that takes the offer answers in
	// HTTP/2 frames the HTTP/1.1 transport cannot read ("malformed HTTP response"), and no blob
	// came from a public registry at all — only targets with an authority of their own, which
	// got settings of their own, worked.
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12}
	if bulk {
		tlsConfig.NextProtos = []string{"http/1.1"}
	}
	if certificateAuthority != "" || (staged != nil && len(staged.pem) > 0) {
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if staged != nil && len(staged.pem) > 0 {
			// Not an error when none of it parses: the directory is the node's, and one
			// unreadable file there must not take down the pull path. What a target
			// declared for itself, below, is a configuration this cluster wrote and is
			// held to a stricter standard.
			if !pool.AppendCertsFromPEM(staged.pem) {
				s.Log.Warn("none of the certificate authorities staged on the node could be parsed",
					"directory", s.TrustDir)
			}
		}
		if certificateAuthority != "" {
			if !pool.AppendCertsFromPEM([]byte(certificateAuthority)) {
				return nil, errors.New("the configured certificate authority is not valid PEM")
			}
		}
		tlsConfig.RootCAs = pool
	}
	transport.TLSClientConfig = tlsConfig

	client := &http.Client{
		Transport: transport,
		// Redirects are followed by hand nowhere: a registry redirecting a blob to
		// object storage is normal, and the default policy handles it. What must not
		// happen is carrying the Authorization header across hosts, which the standard
		// library already prevents.
	}

	actual, _ := cache.byAuthority.LoadOrStore(key, client)
	return actual.(*http.Client), nil
}

// idleBody ties a request's cancellation to the lifetime of its body, so a streamed
// response is not cut off by the function that started it returning, and abandons the
// transfer when it stops producing anything.
//
// Idleness rather than duration is what makes this safe to put on the path of an image
// of any size. A deadline would have to be set for the largest image on the slowest link
// the cluster will ever have, and at that length it no longer detects anything; a timer
// that every arriving byte pushes back stays short whatever the image weighs, because
// what it measures is silence.
type idleBody struct {
	io.ReadCloser

	idle   time.Duration
	cancel context.CancelFunc

	// mu guards the pair below. Without it the timer could fire between a read
	// returning bytes and that read rearming it, and the transfer would be abandoned
	// at the moment it demonstrated it was alive.
	mu      sync.Mutex
	timer   *time.Timer
	expired bool
}

func newIdleBody(body io.ReadCloser, idle time.Duration, cancel context.CancelFunc) io.ReadCloser {
	wrapped := &idleBody{ReadCloser: body, idle: idle, cancel: cancel}
	wrapped.timer = time.AfterFunc(idle, wrapped.expire)
	return wrapped
}

// expire abandons the request, which surfaces as a read error on the body.
func (b *idleBody) expire() {
	b.mu.Lock()
	b.expired = true
	b.mu.Unlock()
	b.cancel()
}

func (b *idleBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		b.mu.Lock()
		if !b.expired {
			b.timer.Reset(b.idle)
		}
		b.mu.Unlock()
	}
	return n, err
}

func (b *idleBody) Close() error {
	b.mu.Lock()
	b.expired = true
	b.timer.Stop()
	b.mu.Unlock()

	err := b.ReadCloser.Close()
	b.cancel()
	return err
}
