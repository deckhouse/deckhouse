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

package proxy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/stretchr/testify/require"

	pkgCache "github.com/deckhouse/deckhouse/go_lib/registry-packages-proxy/cache"
	"github.com/deckhouse/deckhouse/go_lib/registry-packages-proxy/log"
	"github.com/deckhouse/deckhouse/go_lib/registry-packages-proxy/registry"
)

type streamingFakeRegistryClient struct {
	getPackageFn func(ctx context.Context, cfg *registry.ClientConfig, digest string, path string) (int64, string, io.ReadCloser, error)
	calls        atomic.Int32
}

func (f *streamingFakeRegistryClient) GetPackage(ctx context.Context, _ log.Logger, cfg *registry.ClientConfig, digest string, path string) (int64, string, io.ReadCloser, error) {
	f.calls.Add(1)

	return f.getPackageFn(ctx, cfg, digest, path)
}

func (f *streamingFakeRegistryClient) ListTags(context.Context, log.Logger, *registry.ClientConfig, string) ([]string, error) {
	return nil, errors.New("unexpected ListTags call")
}

func (f *streamingFakeRegistryClient) ResolveTag(context.Context, log.Logger, *registry.ClientConfig, string, string, *v1.Platform) (string, error) {
	return "", errors.New("unexpected ResolveTag call")
}

func (f *streamingFakeRegistryClient) GetRawManifest(context.Context, log.Logger, *registry.ClientConfig, string, string) ([]byte, string, error) {
	return nil, "", errors.New("unexpected GetRawManifest call")
}

type recordingLogger struct {
	mu     sync.Mutex
	infos  []string
	errors []string
}

func (l *recordingLogger) Errorf(format string, args ...any) {
	l.mu.Lock()
	l.errors = append(l.errors, fmt.Sprintf(format, args...))
	l.mu.Unlock()
}

func (l *recordingLogger) Infof(format string, args ...any) {
	l.mu.Lock()
	l.infos = append(l.infos, fmt.Sprintf(format, args...))
	l.mu.Unlock()
}

func (l *recordingLogger) Warnf(string, ...any)  {}
func (l *recordingLogger) Debugf(string, ...any) {}

func (l *recordingLogger) Error(msg string, args ...any) {
	l.mu.Lock()
	l.errors = append(l.errors, msg+fmt.Sprint(args...))
	l.mu.Unlock()
}

func (l *recordingLogger) snapshot() (infos []string, errs []string) {
	l.mu.Lock()
	defer l.mu.Unlock()

	return append([]string(nil), l.infos...), append([]string(nil), l.errors...)
}

type ctxGatedReader struct {
	done          <-chan struct{}
	ctxErr        func() error
	chunks        [][]byte
	idx           int
	onFirstChunk  func()
	releaseSecond <-chan struct{}
	firstSent     bool
}

func (r *ctxGatedReader) Read(p []byte) (int, error) {
	if err := r.ctxErr(); err != nil {
		return 0, err
	}

	if r.idx >= len(r.chunks) {
		return 0, io.EOF
	}

	if r.idx == 1 {
		select {
		case <-r.releaseSecond:
		case <-r.done:
			return 0, r.ctxErr()
		}
	}

	n := copy(p, r.chunks[r.idx])

	r.chunks[r.idx] = r.chunks[r.idx][n:]
	if len(r.chunks[r.idx]) == 0 {
		r.idx++
		if !r.firstSent {
			r.firstSent = true
			if r.onFirstChunk != nil {
				r.onFirstChunk()
			}
		}
	}

	return n, nil
}

func (r *ctxGatedReader) Close() error {
	return nil
}

type failingMidStreamReader struct {
	prefix []byte
	err    error
	sent   bool
}

func (r *failingMidStreamReader) Read(p []byte) (int, error) {
	if !r.sent {
		n := copy(p, r.prefix)

		r.prefix = r.prefix[n:]
		if len(r.prefix) == 0 {
			r.sent = true
		}

		return n, nil
	}

	return 0, r.err
}

func (r *failingMidStreamReader) Close() error {
	return nil
}

type slowChunkReader struct {
	done     <-chan struct{}
	ctxErr   func() error
	chunks   int
	chunk    []byte
	interval time.Duration
	sent     int
}

func (r *slowChunkReader) Read(p []byte) (int, error) {
	if r.sent >= r.chunks {
		return 0, io.EOF
	}

	if r.sent > 0 {
		timer := time.NewTimer(r.interval)
		defer timer.Stop()

		select {
		case <-timer.C:
		case <-r.done:
			return 0, r.ctxErr()
		}
	}

	n := copy(p, r.chunk)
	r.sent++

	return n, nil
}

func (r *slowChunkReader) Close() error {
	return nil
}

func TestServePackage_CoalescesConcurrentCacheMisses(t *testing.T) {
	const (
		clients = 20
		digest  = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	)

	payload := bytes.Repeat([]byte("pkg-data-"), 4096)
	releaseUpstream := make(chan struct{})
	firstUpstreamStarted := make(chan struct{})

	var startOnce sync.Once

	client := &streamingFakeRegistryClient{
		getPackageFn: func(ctx context.Context, _ *registry.ClientConfig, _ string, _ string) (int64, string, io.ReadCloser, error) {
			startOnce.Do(func() { close(firstUpstreamStarted) })

			select {
			case <-releaseUpstream:
			case <-ctx.Done():
				return 0, "", nil, ctx.Err()
			}

			return int64(len(payload)), "layer-coalesce", io.NopCloser(bytes.NewReader(payload)), nil
		},
	}

	memCache := newCLIMemCache()
	getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.test/deckhouse", Scheme: "https"}}
	p := NewProxy(nil, nil, getter, nopCLILogger{}, client, WithCache(memCache))

	var entered atomic.Int32

	allEntered := make(chan struct{})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if entered.Add(1) == clients {
			close(allEntered)
		}

		p.servePackage(w, r)
	}))
	t.Cleanup(srv.Close)

	httpClient := srv.Client()
	httpClient.Transport = &http.Transport{MaxIdleConnsPerHost: clients}

	var wg sync.WaitGroup

	errs := make(chan error, clients)

	for range clients {
		wg.Go(func() {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/package?digest="+digest, nil)
			if err != nil {
				errs <- err
				return
			}

			resp, err := httpClient.Do(req)
			if err != nil {
				errs <- err
				return
			}
			defer func() { _ = resp.Body.Close() }()

			body, err := io.ReadAll(resp.Body)
			if err != nil {
				errs <- err
				return
			}

			if resp.StatusCode != http.StatusOK {
				errs <- fmt.Errorf("unexpected status %d", resp.StatusCode)
				return
			}

			if !bytes.Equal(body, payload) {
				errs <- fmt.Errorf("body mismatch: got %d bytes, want %d", len(body), len(payload))
			}
		})
	}

	select {
	case <-firstUpstreamStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for first upstream call")
	}

	select {
	case <-allEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for all concurrent clients to reach handler")
	}

	close(releaseUpstream)
	wg.Wait()
	close(errs)

	for err := range errs {
		require.NoError(t, err)
	}

	require.Equal(t, int32(1), client.calls.Load(), "concurrent cache misses must coalesce into a single upstream request")

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/package?digest="+digest, nil)
	require.NoError(t, err)

	resp, err := httpClient.Do(req)
	require.NoError(t, err)

	defer func() { _ = resp.Body.Close() }()

	got, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, payload, got)
	require.Equal(t, int32(1), client.calls.Load(), "subsequent request must be served from cache")
}

func TestServePackage_CacheFillSurvivesFirstClientCancel(t *testing.T) {
	const digest = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

	chunk1 := bytes.Repeat([]byte("A"), 4096)
	chunk2 := bytes.Repeat([]byte("B"), 4096)
	fullPayload := append(append([]byte(nil), chunk1...), chunk2...)

	chunk1Sent := make(chan struct{})
	releaseChunk2 := make(chan struct{})

	var firstSentOnce sync.Once

	client := &streamingFakeRegistryClient{
		getPackageFn: func(ctx context.Context, _ *registry.ClientConfig, _ string, _ string) (int64, string, io.ReadCloser, error) {
			reader := &ctxGatedReader{
				done:          ctx.Done(),
				ctxErr:        ctx.Err,
				chunks:        [][]byte{append([]byte(nil), chunk1...), append([]byte(nil), chunk2...)},
				onFirstChunk:  func() { firstSentOnce.Do(func() { close(chunk1Sent) }) },
				releaseSecond: releaseChunk2,
			}

			return int64(len(fullPayload)), "layer-cancel", reader, nil
		},
	}

	memCache := newCLIMemCache()
	getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.test/deckhouse", Scheme: "https"}}
	p := NewProxy(nil, nil, getter, nopCLILogger{}, client, WithCache(memCache))

	srv := httptest.NewServer(http.HandlerFunc(p.servePackage))
	t.Cleanup(srv.Close)

	ctx1, cancel1 := context.WithCancel(t.Context())
	defer cancel1()

	req1, err := http.NewRequestWithContext(ctx1, http.MethodGet, srv.URL+"/package?digest="+digest, nil)
	require.NoError(t, err)

	client1Done := make(chan error, 1)

	go func() {
		resp, doErr := srv.Client().Do(req1)
		if doErr != nil {
			client1Done <- doErr
			return
		}
		defer func() { _ = resp.Body.Close() }()

		_, readErr := io.ReadAll(resp.Body)
		client1Done <- readErr
	}()

	select {
	case <-chunk1Sent:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for first chunk from upstream")
	}

	cancel1()

	select {
	case err := <-client1Done:
		require.Error(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for canceled client 1 to exit")
	}

	close(releaseChunk2)

	req2, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/package?digest="+digest, nil)
	require.NoError(t, err)

	resp2, err := srv.Client().Do(req2)
	require.NoError(t, err)

	defer func() { _ = resp2.Body.Close() }()

	got, err := io.ReadAll(resp2.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp2.StatusCode)
	require.Equal(t, fullPayload, got)
	require.Equal(t, int32(1), client.calls.Load(), "cache fill must finish despite first client disconnect")
}

func TestGetPackageCached_PropagatesMidStreamUpstreamError(t *testing.T) {
	const digest = "sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"

	upstreamErr := errors.New("stream error: stream ID 7; INTERNAL_ERROR; received from peer")
	client := &streamingFakeRegistryClient{
		getPackageFn: func(context.Context, *registry.ClientConfig, string, string) (int64, string, io.ReadCloser, error) {
			return 1024, "layer-broken", &failingMidStreamReader{
				prefix: bytes.Repeat([]byte("x"), 100),
				err:    upstreamErr,
			}, nil
		},
	}

	getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.test/deckhouse", Scheme: "https"}}

	size, reader, err := GetPackageCached(t.Context(), nopCLILogger{}, getter, client, newCLIMemCache(), digest, registry.DefaultRepository, "", false, nil)
	require.NoError(t, err)
	require.Equal(t, int64(1024), size)

	defer func() { _ = reader.Close() }()

	_, err = io.ReadAll(reader)
	require.ErrorIs(t, err, upstreamErr)
}

func TestServePackage_MidStreamUpstreamErrorNotLoggedAsSuccess(t *testing.T) {
	const digest = "sha256:dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"

	upstreamErr := errors.New("stream error: stream ID 7; INTERNAL_ERROR; received from peer")
	releaseErr := make(chan struct{})

	client := &streamingFakeRegistryClient{
		getPackageFn: func(context.Context, *registry.ClientConfig, string, string) (int64, string, io.ReadCloser, error) {
			step := 0

			return 1024, "layer-broken-http", io.NopCloser(readerFunc(func(p []byte) (int, error) {
				step++
				if step == 1 {
					return copy(p, bytes.Repeat([]byte("y"), 100)), nil
				}

				<-releaseErr

				return 0, upstreamErr
			})), nil
		},
	}

	logger := &recordingLogger{}
	getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.test/deckhouse", Scheme: "https"}}
	p := NewProxy(nil, nil, getter, logger, client, WithCache(newCLIMemCache()))

	srv := httptest.NewServer(http.HandlerFunc(p.servePackage))
	t.Cleanup(srv.Close)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/package?digest="+digest, nil)
	require.NoError(t, err)

	resp, err := srv.Client().Do(req)
	require.NoError(t, err)

	defer func() { _ = resp.Body.Close() }()

	require.Equal(t, http.StatusOK, resp.StatusCode)

	first := make([]byte, 100)
	_, err = io.ReadFull(resp.Body, first)
	require.NoError(t, err)

	close(releaseErr)

	_, readErr := io.ReadAll(resp.Body)
	require.Error(t, readErr)
	p.flights.wait()

	require.Eventually(t, func() bool {
		_, errs := logger.snapshot()
		for _, msg := range errs {
			if strings.Contains(msg, "send package:") {
				return true
			}
		}

		return false
	}, 2*time.Second, 10*time.Millisecond, "servePackage must log send package error on upstream mid-stream failure")

	infos, errs := logger.snapshot()
	for _, msg := range infos {
		require.NotContains(t, msg, "sent successfully")
	}

	upstreamErrLogs := 0

	for _, msg := range errs {
		if strings.Contains(msg, upstreamErr.Error()) {
			upstreamErrLogs++
		}
	}

	require.Equal(t, 1, upstreamErrLogs, "streamErr must be logged once when a client is attached")
}

func TestServePackage_SlowActiveStreamSurvivesWriteTimeout(t *testing.T) {
	const (
		digest    = "sha256:eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
		chunkCnt  = 6
		chunkSize = 1024
	)

	chunk := bytes.Repeat([]byte("z"), chunkSize)
	expected := bytes.Repeat(chunk, chunkCnt)

	client := &streamingFakeRegistryClient{
		getPackageFn: func(ctx context.Context, _ *registry.ClientConfig, _ string, _ string) (int64, string, io.ReadCloser, error) {
			return int64(len(expected)), "layer-slow", &slowChunkReader{
				done:     ctx.Done(),
				ctxErr:   ctx.Err,
				chunks:   chunkCnt,
				chunk:    chunk,
				interval: 50 * time.Millisecond,
			}, nil
		},
	}

	getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.test/deckhouse", Scheme: "https"}}
	p := NewProxy(nil, nil, getter, nopCLILogger{}, client, WithCache(newCLIMemCache()))
	p.writeIdleTimeout = 100 * time.Millisecond
	p.upstreamIdleTimeout = 100 * time.Millisecond

	var lc net.ListenConfig

	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)

	srv := &http.Server{
		Handler:      http.HandlerFunc(p.servePackage),
		WriteTimeout: 150 * time.Millisecond,
	}
	serveErr := make(chan error, 1)

	go func() {
		serveErr <- srv.Serve(ln)
	}()

	t.Cleanup(func() {
		_ = srv.Close()
		err := <-serveErr
		require.ErrorIs(t, err, http.ErrServerClosed)
	})

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+ln.Addr().String()+"/package?digest="+digest, nil)
	require.NoError(t, err)

	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)

	defer func() { _ = resp.Body.Close() }()

	got, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, expected, got)
}

func TestNewRPPClientBinaryServerFromRegistry_HasNoHardWallClockWriteTimeout(t *testing.T) {
	server := NewRPPClientBinaryServerFromRegistry(RPPClientBinaryServerOptions{
		Logger:             nopCLILogger{},
		ClientConfigGetter: &fakeCLIGetter{},
		RegistryClient:     &fakeCLIRegistryClient{},
		ClusterUUID:        "cluster-uuid",
	})

	require.Zero(t, server.server.WriteTimeout, "hard wall-clock WriteTimeout aborts slow active streams")
	require.Equal(t, 5*time.Second, server.server.ReadHeaderTimeout)
	require.Equal(t, 10*time.Second, server.server.ReadTimeout)
	require.Equal(t, 30*time.Second, server.server.IdleTimeout)
}

func TestServePackage_StalledClientAbortedByWriteIdleTimeout(t *testing.T) {
	const digest = "sha256:ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"

	payload := bytes.Repeat([]byte("S"), 8<<20)
	client := &streamingFakeRegistryClient{
		getPackageFn: func(context.Context, *registry.ClientConfig, string, string) (int64, string, io.ReadCloser, error) {
			return int64(len(payload)), "layer-stalled-client", io.NopCloser(bytes.NewReader(payload)), nil
		},
	}

	logger := &recordingLogger{}
	getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.test/deckhouse", Scheme: "https"}}
	p := NewProxy(nil, nil, getter, logger, client, WithCache(newCLIMemCache()))
	p.writeIdleTimeout = 100 * time.Millisecond

	srv := httptest.NewServer(http.HandlerFunc(p.servePackage))
	t.Cleanup(srv.Close)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/package?digest="+digest, nil)
	require.NoError(t, err)

	resp, err := srv.Client().Do(req)
	require.NoError(t, err)

	defer func() { _ = resp.Body.Close() }()

	require.Equal(t, http.StatusOK, resp.StatusCode)

	require.Eventually(t, func() bool {
		_, errs := logger.snapshot()
		for _, msg := range errs {
			if strings.Contains(msg, "send package:") && strings.Contains(msg, "i/o timeout") {
				return true
			}
		}

		return false
	}, 3*time.Second, 20*time.Millisecond, "stalled client must hit write idle timeout")
}

func TestServePackage_StalledUpstreamAbortedByUpstreamIdleTimeout(t *testing.T) {
	const digest = "sha256:1111111111111111111111111111111111111111111111111111111111111111"

	recoveryPayload := []byte("recovered-after-idle-timeout")
	neverRelease := make(chan struct{})

	var attempt atomic.Int32

	client := &streamingFakeRegistryClient{
		getPackageFn: func(ctx context.Context, _ *registry.ClientConfig, _ string, _ string) (int64, string, io.ReadCloser, error) {
			if attempt.Add(1) == 1 {
				reader := &ctxGatedReader{
					done:          ctx.Done(),
					ctxErr:        ctx.Err,
					chunks:        [][]byte{[]byte("partial"), []byte("never-arrives")},
					releaseSecond: neverRelease,
				}

				return 1024, "layer-stalled-upstream", reader, nil
			}

			return int64(len(recoveryPayload)), "layer-recovered", io.NopCloser(bytes.NewReader(recoveryPayload)), nil
		},
	}

	logger := &recordingLogger{}
	getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.test/deckhouse", Scheme: "https"}}
	p := NewProxy(nil, nil, getter, logger, client, WithCache(newCLIMemCache()))
	p.upstreamIdleTimeout = 100 * time.Millisecond

	srv := httptest.NewServer(http.HandlerFunc(p.servePackage))
	t.Cleanup(srv.Close)

	req1, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/package?digest="+digest, nil)
	require.NoError(t, err)

	resp1, err := srv.Client().Do(req1)
	require.NoError(t, err)

	defer func() { _ = resp1.Body.Close() }()

	_, readErr := io.ReadAll(resp1.Body)
	require.Error(t, readErr)

	require.Eventually(t, func() bool {
		_, errs := logger.snapshot()
		for _, msg := range errs {
			if strings.Contains(msg, "upstream read idle timeout") {
				return true
			}
		}

		return false
	}, 2*time.Second, 10*time.Millisecond)

	req2, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/package?digest="+digest, nil)
	require.NoError(t, err)

	resp2, err := srv.Client().Do(req2)
	require.NoError(t, err)

	defer func() { _ = resp2.Body.Close() }()

	got, err := io.ReadAll(resp2.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp2.StatusCode)
	require.Equal(t, recoveryPayload, got)
}

type tempDirMemCache struct {
	*cliMemCache
	tmpDir string
}

func (c *tempDirMemCache) TempDir() string {
	return c.tmpDir
}

func TestServePackage_UsesCacheTempDirAndCleansUpFlightFile(t *testing.T) {
	const digest = "sha256:2222222222222222222222222222222222222222222222222222222222222222"

	customTmpDir := t.TempDir()
	payload := bytes.Repeat([]byte("T"), 4096)

	chunk1Sent := make(chan struct{})
	releaseChunk2 := make(chan struct{})

	var once sync.Once

	client := &streamingFakeRegistryClient{
		getPackageFn: func(ctx context.Context, _ *registry.ClientConfig, _ string, _ string) (int64, string, io.ReadCloser, error) {
			reader := &ctxGatedReader{
				done:          ctx.Done(),
				ctxErr:        ctx.Err,
				chunks:        [][]byte{append([]byte(nil), payload[:2048]...), append([]byte(nil), payload[2048:]...)},
				onFirstChunk:  func() { once.Do(func() { close(chunk1Sent) }) },
				releaseSecond: releaseChunk2,
			}

			return int64(len(payload)), "layer-tmpdir", reader, nil
		},
	}

	c := &tempDirMemCache{cliMemCache: newCLIMemCache(), tmpDir: customTmpDir}
	getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.test/deckhouse", Scheme: "https"}}
	p := NewProxy(nil, nil, getter, nopCLILogger{}, client, WithCache(c))

	srv := httptest.NewServer(http.HandlerFunc(p.servePackage))
	t.Cleanup(srv.Close)

	done := make(chan []byte, 1)
	errCh := make(chan error, 1)

	go func() {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/package?digest="+digest, nil)
		if err != nil {
			errCh <- err
			return
		}

		resp, err := srv.Client().Do(req)
		if err != nil {
			errCh <- err
			return
		}
		defer func() { _ = resp.Body.Close() }()

		body, err := io.ReadAll(resp.Body)
		if err != nil {
			errCh <- err
			return
		}

		done <- body
	}()

	select {
	case <-chunk1Sent:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for first chunk")
	}

	entries, err := os.ReadDir(customTmpDir)
	require.NoError(t, err)
	require.Len(t, entries, 1, "in-flight temp file must live in cache TempDir")

	close(releaseChunk2)

	select {
	case err := <-errCh:
		require.NoError(t, err)
	case body := <-done:
		require.Equal(t, payload, body)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for response")
	}

	require.Eventually(t, func() bool {
		entries, readErr := os.ReadDir(customTmpDir)
		return readErr == nil && len(entries) == 0
	}, 2*time.Second, 10*time.Millisecond, "flight temp file must be removed after all readers close")
}

func TestServePackage_DigestErrorAtExactSizeTruncatesHTTPResponse(t *testing.T) {
	const digest = "sha256:3333333333333333333333333333333333333333333333333333333333333333"

	payload := bytes.Repeat([]byte("D"), 4096)
	digestErr := errors.New("error verifying sha256: digest mismatch")
	releaseEOFError := make(chan struct{})

	client := &streamingFakeRegistryClient{
		getPackageFn: func(context.Context, *registry.ClientConfig, string, string) (int64, string, io.ReadCloser, error) {
			step := 0

			return int64(len(payload)), "layer-bad-digest", io.NopCloser(readerFunc(func(p []byte) (int, error) {
				step++
				if step == 1 {
					return copy(p, payload), nil
				}

				<-releaseEOFError

				return 0, digestErr
			})), nil
		},
	}

	logger := &recordingLogger{}
	memCache := newCLIMemCache()
	getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.test/deckhouse", Scheme: "https"}}
	p := NewProxy(nil, nil, getter, logger, client, WithCache(memCache))

	srv := httptest.NewServer(http.HandlerFunc(p.servePackage))
	t.Cleanup(srv.Close)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/package?digest="+digest, nil)
	require.NoError(t, err)

	resp, err := srv.Client().Do(req)
	require.NoError(t, err)

	defer func() { _ = resp.Body.Close() }()

	require.Equal(t, http.StatusOK, resp.StatusCode)

	prefix := make([]byte, len(payload)-1)
	_, err = io.ReadFull(resp.Body, prefix)
	require.NoError(t, err)

	close(releaseEOFError)

	rest, readErr := io.ReadAll(resp.Body)
	require.Error(t, readErr, "HTTP client must not accept body when upstream fails digest verification at EOF")
	require.Empty(t, rest)

	_, _, cacheErr := memCache.Get(digest)
	require.ErrorIs(t, cacheErr, pkgCache.ErrEntryNotFound)

	infos, _ := logger.snapshot()
	for _, msg := range infos {
		require.NotContains(t, msg, "sent successfully")
	}
}

func TestServePackage_DelaysHeadersUntilFirstBodyChunk(t *testing.T) {
	const digest = "sha256:4444444444444444444444444444444444444444444444444444444444444444"

	neverRelease := make(chan struct{})

	client := &streamingFakeRegistryClient{
		getPackageFn: func(ctx context.Context, _ *registry.ClientConfig, _ string, _ string) (int64, string, io.ReadCloser, error) {
			reader := &ctxGatedReader{
				done:          ctx.Done(),
				ctxErr:        ctx.Err,
				chunks:        [][]byte{nil, []byte("never-arrives")},
				releaseSecond: neverRelease,
			}
			reader.idx = 1

			return 13, "layer-stalled-before-first-byte", reader, nil
		},
	}

	getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.test/deckhouse", Scheme: "https"}}
	p := NewProxy(nil, nil, getter, nopCLILogger{}, client, WithCache(newCLIMemCache()))
	p.upstreamIdleTimeout = 80 * time.Millisecond

	srv := httptest.NewServer(http.HandlerFunc(p.servePackage))
	t.Cleanup(srv.Close)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/package?digest="+digest, nil)
	require.NoError(t, err)

	resp, err := srv.Client().Do(req)
	require.NoError(t, err)

	defer func() { _ = resp.Body.Close() }()

	require.Equal(t, http.StatusInternalServerError, resp.StatusCode, "upstream stall before byte 1 must not send 200 OK")
}

func TestServePackage_FlushesHeadersWithFirstBodyChunk(t *testing.T) {
	const digest = "sha256:4444444444444444444444444444444444444444444444444444444444444445"

	chunk1 := []byte("small-head")
	chunk2 := []byte("-delayed-tail")
	expected := append(append([]byte(nil), chunk1...), chunk2...)
	releaseSecond := make(chan struct{})

	client := &streamingFakeRegistryClient{
		getPackageFn: func(ctx context.Context, _ *registry.ClientConfig, _ string, _ string) (int64, string, io.ReadCloser, error) {
			reader := &ctxGatedReader{
				done:          ctx.Done(),
				ctxErr:        ctx.Err,
				chunks:        [][]byte{chunk1, chunk2},
				releaseSecond: releaseSecond,
			}

			return int64(len(expected)), "layer-flush-first-chunk", reader, nil
		},
	}

	getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.test/deckhouse", Scheme: "https"}}
	p := NewProxy(nil, nil, getter, nopCLILogger{}, client, WithCache(newCLIMemCache()))

	srv := httptest.NewServer(http.HandlerFunc(p.servePackage))
	t.Cleanup(srv.Close)

	httpClient := &http.Client{
		Transport: &http.Transport{
			ResponseHeaderTimeout: 500 * time.Millisecond,
		},
	}

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/package?digest="+digest, nil)
	require.NoError(t, err)

	resp, err := httpClient.Do(req)
	require.NoError(t, err, "headers must flush once the first body chunk arrives")

	defer func() { _ = resp.Body.Close() }()

	require.Equal(t, http.StatusOK, resp.StatusCode)

	gotFirst := make([]byte, len(chunk1))
	_, err = io.ReadFull(resp.Body, gotFirst)
	require.NoError(t, err)
	require.Equal(t, chunk1, gotFirst)

	close(releaseSecond)

	gotRest, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, chunk2, gotRest)
}

func TestServePackage_FallsBackToDirectStreamWhenSpoolUnavailable(t *testing.T) {
	const digest = "sha256:5555555555555555555555555555555555555555555555555555555555555555"

	blockingFile := filepath.Join(t.TempDir(), "not-a-dir")
	require.NoError(t, os.WriteFile(blockingFile, []byte("x"), 0o600))

	payload := []byte("direct-fallback-payload")
	client := &streamingFakeRegistryClient{
		getPackageFn: func(context.Context, *registry.ClientConfig, string, string) (int64, string, io.ReadCloser, error) {
			return int64(len(payload)), "layer-fallback", io.NopCloser(bytes.NewReader(payload)), nil
		},
	}

	c := &tempDirMemCache{cliMemCache: newCLIMemCache(), tmpDir: filepath.Join(blockingFile, "sub")}
	getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.test/deckhouse", Scheme: "https"}}
	p := NewProxy(nil, nil, getter, nopCLILogger{}, client, WithCache(c))

	srv := httptest.NewServer(http.HandlerFunc(p.servePackage))
	t.Cleanup(srv.Close)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/package?digest="+digest, nil)
	require.NoError(t, err)

	resp, err := srv.Client().Do(req)
	require.NoError(t, err)

	defer func() { _ = resp.Body.Close() }()

	got, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, payload, got)
	require.Equal(t, int32(1), client.calls.Load())
}

func TestServePackage_HeadDoesNotWarmCacheOrStartFlight(t *testing.T) {
	const digest = "sha256:6666666666666666666666666666666666666666666666666666666666666666"

	payload := []byte("head-should-not-download-this")

	var bodyReads atomic.Int32

	client := &streamingFakeRegistryClient{
		getPackageFn: func(context.Context, *registry.ClientConfig, string, string) (int64, string, io.ReadCloser, error) {
			return int64(len(payload)), "layer-head", &countingReader{
				r:     bytes.NewReader(payload),
				reads: &bodyReads,
			}, nil
		},
	}

	memCache := newCLIMemCache()
	getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.test/deckhouse", Scheme: "https"}}
	p := NewProxy(nil, nil, getter, nopCLILogger{}, client, WithCache(memCache))

	srv := httptest.NewServer(http.HandlerFunc(p.servePackage))
	t.Cleanup(srv.Close)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodHead, srv.URL+"/package?digest="+digest, nil)
	require.NoError(t, err)

	resp, err := srv.Client().Do(req)
	require.NoError(t, err)

	defer func() { _ = resp.Body.Close() }()

	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, int64(len(payload)), resp.ContentLength)
	require.Zero(t, bodyReads.Load(), "HEAD must not read layer body or warm cache")

	_, _, cacheErr := memCache.Get(digest)
	require.ErrorIs(t, cacheErr, pkgCache.ErrEntryNotFound)
}

type countingReader struct {
	r     io.Reader
	reads *atomic.Int32
}

func (c *countingReader) Read(p []byte) (int, error) {
	c.reads.Add(1)

	return c.r.Read(p)
}

func (c *countingReader) Close() error {
	return nil
}

type pausingFirstMissCache struct {
	*cliMemCache
	pausedFirstMiss chan struct{}
	releaseFirst    chan struct{}
	firstOnce       sync.Once
}

func (c *pausingFirstMissCache) Get(digest string) (int64, io.ReadCloser, error) {
	size, r, err := c.cliMemCache.Get(digest)
	if errors.Is(err, pkgCache.ErrEntryNotFound) {
		blocked := false

		c.firstOnce.Do(func() {
			blocked = true

			close(c.pausedFirstMiss)
		})

		if blocked {
			<-c.releaseFirst
		}
	}

	return size, r, err
}

func TestServePackage_DoubleChecksCacheAfterMissBeforeCallingUpstream(t *testing.T) {
	const digest = "sha256:7777777777777777777777777777777777777777777777777777777777777777"

	payload := []byte("single-upstream-fetch-after-miss-race")
	client := &streamingFakeRegistryClient{
		getPackageFn: func(context.Context, *registry.ClientConfig, string, string) (int64, string, io.ReadCloser, error) {
			return int64(len(payload)), "layer-double-check", io.NopCloser(bytes.NewReader(payload)), nil
		},
	}

	c := &pausingFirstMissCache{
		cliMemCache:     newCLIMemCache(),
		pausedFirstMiss: make(chan struct{}),
		releaseFirst:    make(chan struct{}),
	}
	getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.test/deckhouse", Scheme: "https"}}
	p := NewProxy(nil, nil, getter, nopCLILogger{}, client, WithCache(c))

	srv := httptest.NewServer(http.HandlerFunc(p.servePackage))
	t.Cleanup(srv.Close)

	reqADone := make(chan error, 1)

	go func() {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/package?digest="+digest, nil)
		if err != nil {
			reqADone <- err
			return
		}

		resp, err := srv.Client().Do(req)
		if err != nil {
			reqADone <- err
			return
		}
		defer func() { _ = resp.Body.Close() }()

		body, err := io.ReadAll(resp.Body)
		if err != nil {
			reqADone <- err
			return
		}

		if !bytes.Equal(body, payload) {
			reqADone <- fmt.Errorf("unexpected body len %d", len(body))
			return
		}

		reqADone <- nil
	}()

	<-c.pausedFirstMiss

	reqB, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/package?digest="+digest, nil)
	require.NoError(t, err)

	respB, err := srv.Client().Do(reqB)
	require.NoError(t, err)

	defer func() { _ = respB.Body.Close() }()

	gotB, err := io.ReadAll(respB.Body)
	require.NoError(t, err)
	require.Equal(t, payload, gotB)

	close(c.releaseFirst)

	require.NoError(t, <-reqADone)
	require.Equal(t, int32(1), client.calls.Load(), "flight must re-check cache before hitting upstream again")
}

func TestServePackage_CanceledWaitingReaderExitsPromptlyAndCleansUp(t *testing.T) {
	const digest = "sha256:8888888888888888888888888888888888888888888888888888888888888888"

	customTmpDir := t.TempDir()
	chunk1Sent := make(chan struct{})
	releaseChunk2 := make(chan struct{})

	var once sync.Once

	client := &streamingFakeRegistryClient{
		getPackageFn: func(ctx context.Context, _ *registry.ClientConfig, _ string, _ string) (int64, string, io.ReadCloser, error) {
			reader := &ctxGatedReader{
				done:          ctx.Done(),
				ctxErr:        ctx.Err,
				chunks:        [][]byte{[]byte("first"), []byte("second")},
				onFirstChunk:  func() { once.Do(func() { close(chunk1Sent) }) },
				releaseSecond: releaseChunk2,
			}

			return int64(len("firstsecond")), "layer-wake", reader, nil
		},
	}

	c := &tempDirMemCache{cliMemCache: newCLIMemCache(), tmpDir: customTmpDir}
	getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.test/deckhouse", Scheme: "https"}}
	p := NewProxy(nil, nil, getter, nopCLILogger{}, client, WithCache(c))

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	_, reader, err := p.getPackage(ctx, digest, registry.DefaultRepository, "")
	require.NoError(t, err)

	<-chunk1Sent

	buf := make([]byte, 32)
	n, err := reader.Read(buf)
	require.NoError(t, err)
	require.Equal(t, "first", string(buf[:n]))

	readDone := make(chan error, 1)

	go func() {
		_, readErr := reader.Read(buf)
		readDone <- readErr
	}()

	cancel()

	select {
	case readErr := <-readDone:
		require.ErrorIs(t, readErr, context.Canceled)
	case <-time.After(500 * time.Millisecond):
		t.Fatal("blocked flightReader.Read did not wake up on context cancellation")
	}

	require.NoError(t, reader.Close())
	close(releaseChunk2)

	require.Eventually(t, func() bool {
		entries, readErr := os.ReadDir(customTmpDir)
		return readErr == nil && len(entries) == 0
	}, 2*time.Second, 10*time.Millisecond)
}

func TestProxy_StopProxyCancelsAndWaitsForDetachedFlights(t *testing.T) {
	const digest = "sha256:9999999999999999999999999999999999999999999999999999999999999999"

	customTmpDir := t.TempDir()
	chunk1Sent := make(chan struct{})
	neverRelease := make(chan struct{})

	var (
		once             sync.Once
		upstreamCanceled atomic.Bool
	)

	client := &streamingFakeRegistryClient{
		getPackageFn: func(ctx context.Context, _ *registry.ClientConfig, _ string, _ string) (int64, string, io.ReadCloser, error) {
			reader := &ctxGatedReader{
				done: ctx.Done(),
				ctxErr: func() error {
					if err := ctx.Err(); err != nil {
						upstreamCanceled.Store(true)
						return err
					}

					return nil
				},
				chunks:        [][]byte{[]byte("first"), []byte("never")},
				onFirstChunk:  func() { once.Do(func() { close(chunk1Sent) }) },
				releaseSecond: neverRelease,
			}

			return 1024, "layer-stop", reader, nil
		},
	}

	var lc net.ListenConfig

	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)

	c := &tempDirMemCache{cliMemCache: newCLIMemCache(), tmpDir: customTmpDir}
	getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.test/deckhouse", Scheme: "https"}}
	srv := &http.Server{ReadHeaderTimeout: time.Second}
	p := NewProxy(srv, ln, getter, nopCLILogger{}, client, WithCache(c))

	_, reader, err := p.getPackage(t.Context(), digest, registry.DefaultRepository, "")
	require.NoError(t, err)

	<-chunk1Sent
	require.NoError(t, reader.Close())

	p.StopProxy()

	require.True(t, upstreamCanceled.Load(), "StopProxy must cancel detached flights")

	entries, err := os.ReadDir(customTmpDir)
	require.NoError(t, err)
	require.Empty(t, entries, "StopProxy must wait for detached flight cleanup before returning")
}

func TestServePackage_DirectStreamDigestErrorAtExactSizeTruncatesHTTPResponse(t *testing.T) {
	t.Run("positive_size", func(t *testing.T) {
		const digest = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa01"

		payload := bytes.Repeat([]byte("D"), 4096)
		digestErr := errors.New("error verifying sha256: digest mismatch")

		client := &streamingFakeRegistryClient{
			getPackageFn: func(context.Context, *registry.ClientConfig, string, string) (int64, string, io.ReadCloser, error) {
				return int64(len(payload)), "layer-direct-bad", &failingMidStreamReader{
					prefix: append([]byte(nil), payload...),
					err:    digestErr,
				}, nil
			},
		}

		logger := &recordingLogger{}
		getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.test/deckhouse", Scheme: "https"}}
		p := NewProxy(nil, nil, getter, logger, client)

		srv := httptest.NewServer(http.HandlerFunc(p.servePackage))
		t.Cleanup(srv.Close)

		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/package?digest="+digest, nil)
		require.NoError(t, err)

		resp, err := srv.Client().Do(req)
		require.NoError(t, err)

		defer func() { _ = resp.Body.Close() }()

		got, readErr := io.ReadAll(resp.Body)
		require.Error(t, readErr, "direct stream must truncate HTTP body on late EOF digest error")
		require.Less(t, len(got), len(payload))

		infos, _ := logger.snapshot()
		for _, msg := range infos {
			require.NotContains(t, msg, "sent successfully")
		}
	})

	t.Run("zero_size_eof_error", func(t *testing.T) {
		const digest = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa02"

		digestErr := errors.New("error verifying sha256: empty digest mismatch")
		client := &streamingFakeRegistryClient{
			getPackageFn: func(context.Context, *registry.ClientConfig, string, string) (int64, string, io.ReadCloser, error) {
				return 0, "layer-zero-bad", &failingMidStreamReader{err: digestErr, sent: true}, nil
			},
		}

		getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.test/deckhouse", Scheme: "https"}}
		p := NewProxy(nil, nil, getter, nopCLILogger{}, client)

		srv := httptest.NewServer(http.HandlerFunc(p.servePackage))
		t.Cleanup(srv.Close)

		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/package?digest="+digest, nil)
		require.NoError(t, err)

		resp, err := srv.Client().Do(req)
		require.NoError(t, err)

		defer func() { _ = resp.Body.Close() }()

		require.Equal(t, http.StatusInternalServerError, resp.StatusCode)
	})
}

func TestGetPackageCached_ServesCacheHitWhenGetterOffline(t *testing.T) {
	const digest = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb01"

	memCache := newCLIMemCache()
	payload := []byte("cached-while-getter-offline")
	require.NoError(t, memCache.Set(digest, "layer-offline", bytes.NewReader(payload)))

	getter := &fakeCLIGetter{err: errors.New("getter offline")}
	client := &streamingFakeRegistryClient{
		getPackageFn: func(context.Context, *registry.ClientConfig, string, string) (int64, string, io.ReadCloser, error) {
			return 0, "", nil, errors.New("unexpected upstream call")
		},
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	size, reader, err := GetPackageCached(ctx, nopCLILogger{}, getter, client, memCache, digest, registry.DefaultRepository, "", false, nil)
	require.NoError(t, err)

	defer func() { _ = reader.Close() }()

	got, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.Equal(t, int64(len(payload)), size)
	require.Equal(t, payload, got)
	require.Zero(t, client.calls.Load())
}

type adoptingTestCache struct {
	mu      sync.Mutex
	tmpDir  string
	entries map[string]string
	adopted atomic.Int32
}

func (c *adoptingTestCache) TempDir() string {
	return c.tmpDir
}

func (c *adoptingTestCache) Get(digest string) (int64, io.ReadCloser, error) {
	c.mu.Lock()
	p, ok := c.entries[digest]
	c.mu.Unlock()

	if !ok {
		return 0, nil, pkgCache.ErrEntryNotFound
	}

	f, err := os.Open(p)
	if err != nil {
		return 0, nil, err
	}

	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return 0, nil, err
	}

	return st.Size(), f, nil
}

func (c *adoptingTestCache) Set(string, string, io.Reader) error {
	return errors.New("Set must not be called when AdoptFile is implemented")
}

func (c *adoptingTestCache) AdoptFile(digest string, layerDigest string, tmpPath string, _ int64, sha256Hex string) (bool, error) {
	if sha256Hex != layerDigest {
		return false, fmt.Errorf("sha256 mismatch: got %s want %s", sha256Hex, layerDigest)
	}

	dst := filepath.Join(filepath.Dir(c.tmpDir), layerDigest)
	if err := os.Rename(tmpPath, dst); err != nil {
		return false, err
	}

	c.mu.Lock()
	c.entries[digest] = dst
	c.mu.Unlock()
	c.adopted.Add(1)

	return true, nil
}

func TestServePackage_FlightAdoptsSpoolFileIntoCache(t *testing.T) {
	const digest = "sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc01"

	payload := bytes.Repeat([]byte("adopt-me-"), 2048)
	layerHex := fmt.Sprintf("%x", sha256.Sum256(payload))
	rootDir := t.TempDir()
	tmpDir := filepath.Join(rootDir, "tmp")

	c := &adoptingTestCache{
		tmpDir:  tmpDir,
		entries: make(map[string]string),
	}

	client := &streamingFakeRegistryClient{
		getPackageFn: func(context.Context, *registry.ClientConfig, string, string) (int64, string, io.ReadCloser, error) {
			return int64(len(payload)), layerHex, io.NopCloser(bytes.NewReader(payload)), nil
		},
	}

	getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.test/deckhouse", Scheme: "https"}}
	p := NewProxy(nil, nil, getter, nopCLILogger{}, client, WithCache(c))

	srv := httptest.NewServer(http.HandlerFunc(p.servePackage))
	t.Cleanup(srv.Close)

	for range 2 {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/package?digest="+digest, nil)
		require.NoError(t, err)

		resp, err := srv.Client().Do(req)
		require.NoError(t, err)

		got, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()

		require.NoError(t, readErr)
		require.Equal(t, http.StatusOK, resp.StatusCode)
		require.Equal(t, payload, got)
	}

	require.Equal(t, int32(1), c.adopted.Load())
	require.Equal(t, int32(1), client.calls.Load())

	entries, err := os.ReadDir(tmpDir)
	require.NoError(t, err)
	require.Empty(t, entries)
}

type deadlineTrackingResponseWriter struct {
	header        http.Header
	buf           bytes.Buffer
	deadlineCalls int
	readFromCalls int
	lastDeadline  time.Time
	status        int
}

func (w *deadlineTrackingResponseWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}

	return w.header
}

func (w *deadlineTrackingResponseWriter) WriteHeader(code int) {
	w.status = code
}

func (w *deadlineTrackingResponseWriter) SetWriteDeadline(d time.Time) error {
	w.deadlineCalls++
	w.lastDeadline = d

	return nil
}

func (w *deadlineTrackingResponseWriter) Write(p []byte) (int, error) {
	return w.buf.Write(p)
}

func (w *deadlineTrackingResponseWriter) ReadFrom(r io.Reader) (int64, error) {
	w.readFromCalls++

	return io.Copy(&w.buf, r)
}

func TestCopyWithWriteIdleTimeout_RenewsDeadlinePerChunkForFileAndStream(t *testing.T) {
	t.Run("os_file_uses_readfrom_and_renews_per_chunk", func(t *testing.T) {
		payload := bytes.Repeat([]byte("F"), 3*sendfileChunkSize+123)
		filePath := filepath.Join(t.TempDir(), "cached.tar.gz")
		require.NoError(t, os.WriteFile(filePath, payload, 0o600))

		f, err := os.Open(filePath)
		require.NoError(t, err)

		defer func() { _ = f.Close() }()

		rw := &deadlineTrackingResponseWriter{}
		require.NoError(t, copyWithWriteIdleTimeout(rw, f, 5*time.Second))
		require.Equal(t, payload, rw.buf.Bytes())
		require.GreaterOrEqual(t, rw.readFromCalls, 4, "*os.File branch must keep ResponseWriter.ReadFrom (sendfile)")
		require.GreaterOrEqual(t, rw.deadlineCalls, 5, "each file chunk must renew the write deadline")
	})

	t.Run("os_file_slow_client_completes_beyond_single_idle_window", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			const (
				totalBytes  = 256 << 10
				stepBytes   = 32 << 10
				stepDelay   = time.Second
				idleTimeout = 5 * time.Second
			)

			payload := bytes.Repeat([]byte("Z"), totalBytes)
			filePath := filepath.Join(t.TempDir(), "slow-cached.tar.gz")
			require.NoError(t, os.WriteFile(filePath, payload, 0o600))

			f, err := os.Open(filePath)
			require.NoError(t, err)

			defer func() { _ = f.Close() }()

			rw := &pacedFileResponseWriter{
				stepBytes: stepBytes,
				stepDelay: stepDelay,
			}

			require.NoError(t, copyWithWriteIdleTimeout(rw, f, idleTimeout))
			require.Equal(t, payload, rw.buf.Bytes())
		})
	})

	t.Run("stream_renews_deadline_per_write", func(t *testing.T) {
		payload := bytes.Repeat([]byte("S"), 4*streamCopyBufferSize+17)
		rw := &deadlineTrackingResponseWriter{}
		require.NoError(t, copyWithWriteIdleTimeout(rw, bytes.NewReader(payload), 5*time.Second))
		require.Equal(t, payload, rw.buf.Bytes())
		require.Zero(t, rw.readFromCalls)
		require.GreaterOrEqual(t, rw.deadlineCalls, 5, "each streamed chunk must renew the write deadline")
	})
}

func TestFlightReader_CancelWhileBlockedInWait_Synctest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newPackageFlight()
		f.size = 100
		f.refs = 2

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		reader := newFlightReader(ctx, f)
		errCh := make(chan error, 1)

		go func() {
			buf := make([]byte, 16)

			_, err := reader.Read(buf)
			errCh <- err
		}()

		synctest.Wait()

		cancel()
		synctest.Wait()

		select {
		case err := <-errCh:
			require.ErrorIs(t, err, context.Canceled)
		default:
			t.Fatal("flightReader.Read blocked in cond.Wait did not wake on context cancel")
		}

		require.NoError(t, reader.Close())
		f.releaseRef()
		require.Zero(t, f.refs)
	})
}

func TestIdleTimeoutReadCloser_StopsTimerBetweenReads_Synctest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		var (
			chunks = [][]byte{[]byte("chunk1"), []byte("chunk2")}
			idx    int
		)

		src := io.NopCloser(readerFunc(func(p []byte) (int, error) {
			if err := ctx.Err(); err != nil {
				return 0, err
			}

			if idx >= len(chunks) {
				return 0, io.EOF
			}

			n := copy(p, chunks[idx])
			idx++

			return n, nil
		}))

		r := newIdleTimeoutReadCloser(src, cancel, 100*time.Millisecond)
		defer func() { _ = r.Close() }()

		buf := make([]byte, 16)
		n, err := r.Read(buf)
		require.NoError(t, err)
		require.Equal(t, "chunk1", string(buf[:n]))

		time.Sleep(250 * time.Millisecond)

		n, err = r.Read(buf)
		require.NoError(t, err)
		require.Equal(t, "chunk2", string(buf[:n]))
	})
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) {
	return f(p)
}

func TestServePackage_CancelBeforeReadyAndInitErrorCleanUpRefs(t *testing.T) {
	const digest = "sha256:dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd01"

	customTmpDir := t.TempDir()
	initStarted := make(chan struct{})
	releaseInit := make(chan struct{})
	initErr := errors.New("upstream init failed")

	var startOnce sync.Once

	client := &streamingFakeRegistryClient{
		getPackageFn: func(ctx context.Context, _ *registry.ClientConfig, _ string, _ string) (int64, string, io.ReadCloser, error) {
			startOnce.Do(func() { close(initStarted) })

			select {
			case <-releaseInit:
			case <-ctx.Done():
				return 0, "", nil, ctx.Err()
			}

			return 0, "", nil, initErr
		},
	}

	c := &tempDirMemCache{cliMemCache: newCLIMemCache(), tmpDir: customTmpDir}
	getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.test/deckhouse", Scheme: "https"}}
	p := NewProxy(nil, nil, getter, nopCLILogger{}, client, WithCache(c))

	ctxA, cancelA := context.WithCancel(t.Context())
	defer cancelA()

	errA := make(chan error, 1)

	go func() {
		_, _, err := p.getPackage(ctxA, digest, registry.DefaultRepository, "")
		errA <- err
	}()

	<-initStarted

	errB := make(chan error, 1)

	go func() {
		_, _, err := p.getPackage(t.Context(), digest, registry.DefaultRepository, "")
		errB <- err
	}()

	var flight *packageFlight

	require.Eventually(t, func() bool {
		p.flights.mu.Lock()
		defer p.flights.mu.Unlock()

		for _, f := range p.flights.inFlight {
			f.mu.Lock()
			refs := f.refs
			f.mu.Unlock()

			if refs == 3 {
				flight = f
				return true
			}
		}

		return false
	}, 2*time.Second, 5*time.Millisecond)

	cancelA()
	require.ErrorIs(t, <-errA, context.Canceled)

	close(releaseInit)
	require.ErrorIs(t, <-errB, initErr)
	require.Equal(t, int32(1), client.calls.Load())

	require.Eventually(t, func() bool {
		flight.mu.Lock()
		refs := flight.refs
		flight.mu.Unlock()

		return refs == 0
	}, 2*time.Second, 5*time.Millisecond, "both ctx.Done and initErr paths must release their flight refs")

	require.Eventually(t, func() bool {
		entries, err := os.ReadDir(customTmpDir)
		return err == nil && len(entries) == 0
	}, 2*time.Second, 10*time.Millisecond)
}

func TestServePackage_CancelBeforeReadyOnSuccessReleasesRef(t *testing.T) {
	const digest = "sha256:dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd02"

	payload := []byte("flight-succeeds-after-a-cancels-before-ready")
	customTmpDir := t.TempDir()
	initStarted := make(chan struct{})
	releaseInit := make(chan struct{})

	var startOnce sync.Once

	client := &streamingFakeRegistryClient{
		getPackageFn: func(ctx context.Context, _ *registry.ClientConfig, _ string, _ string) (int64, string, io.ReadCloser, error) {
			startOnce.Do(func() { close(initStarted) })

			select {
			case <-releaseInit:
			case <-ctx.Done():
				return 0, "", nil, ctx.Err()
			}

			return int64(len(payload)), "layer-ok", io.NopCloser(bytes.NewReader(payload)), nil
		},
	}

	c := &tempDirMemCache{cliMemCache: newCLIMemCache(), tmpDir: customTmpDir}
	getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.test/deckhouse", Scheme: "https"}}
	p := NewProxy(nil, nil, getter, nopCLILogger{}, client, WithCache(c))

	ctxA, cancelA := context.WithCancel(t.Context())
	defer cancelA()

	errA := make(chan error, 1)

	go func() {
		_, _, err := p.getPackage(ctxA, digest, registry.DefaultRepository, "")
		errA <- err
	}()

	<-initStarted

	type result struct {
		reader io.ReadCloser
		err    error
	}

	resB := make(chan result, 1)

	go func() {
		_, r, err := p.getPackage(t.Context(), digest, registry.DefaultRepository, "")
		resB <- result{reader: r, err: err}
	}()

	var flight *packageFlight

	require.Eventually(t, func() bool {
		p.flights.mu.Lock()
		defer p.flights.mu.Unlock()

		for _, f := range p.flights.inFlight {
			f.mu.Lock()
			refs := f.refs
			f.mu.Unlock()

			if refs == 3 {
				flight = f
				return true
			}
		}

		return false
	}, 2*time.Second, 5*time.Millisecond)

	cancelA()
	require.ErrorIs(t, <-errA, context.Canceled)

	close(releaseInit)

	gotB := <-resB
	require.NoError(t, gotB.err)

	body, err := io.ReadAll(gotB.reader)
	require.NoError(t, err)
	require.Equal(t, payload, body)
	require.NoError(t, gotB.reader.Close())

	require.Eventually(t, func() bool {
		flight.mu.Lock()
		refs := flight.refs
		flight.mu.Unlock()

		entries, readErr := os.ReadDir(customTmpDir)

		return refs == 0 && readErr == nil && len(entries) == 0
	}, 2*time.Second, 10*time.Millisecond, "canceling A before ready must not leak a flight ref or spool file")
}

func TestServePackage_DifferentAuthConfigsDoNotShareFlight(t *testing.T) {
	const digest = "sha256:eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee01"

	payloadA := []byte("payload-for-auth-a")
	payloadB := []byte("payload-for-auth-b")
	bothStarted := make(chan struct{})
	release := make(chan struct{})

	var started atomic.Int32

	client := &streamingFakeRegistryClient{
		getPackageFn: func(_ context.Context, cfg *registry.ClientConfig, _ string, _ string) (int64, string, io.ReadCloser, error) {
			if started.Add(1) == 2 {
				close(bothStarted)
			}

			<-release

			if cfg.Auth == "dXNlcm5hbWU6cGFzc3dvcmQ=" {
				return int64(len(payloadA)), "layer-a", io.NopCloser(bytes.NewReader(payloadA)), nil
			}

			return int64(len(payloadB)), "layer-b", io.NopCloser(bytes.NewReader(payloadB)), nil
		},
	}

	p := NewProxy(nil, nil, &fakeCLIGetter{}, nopCLILogger{}, client, WithCache(newCLIMemCache()))
	cfgA := &registry.ClientConfig{Repository: "registry.test/deckhouse", Scheme: "https", Auth: "dXNlcm5hbWU6cGFzc3dvcmQ="}
	cfgB := &registry.ClientConfig{Repository: "registry.test/deckhouse", Scheme: "https", Auth: "ZGgtdGVzdC1zZWNyZXQtMDEyMzQ1Njc4"}

	var wg sync.WaitGroup

	errCh := make(chan error, 2)

	fetch := func(cfg *registry.ClientConfig, want []byte) {
		defer wg.Done()

		_, r, err := p.getPackageCached(t.Context(), nopCLILogger{}, digest, registry.DefaultRepository, "", false, cfg)
		if err != nil {
			errCh <- err
			return
		}
		defer func() { _ = r.Close() }()

		got, err := io.ReadAll(r)
		if err != nil {
			errCh <- err
			return
		}

		if !bytes.Equal(got, want) {
			errCh <- fmt.Errorf("got %q, want %q", string(got), string(want))
		}
	}

	wg.Add(2)

	go fetch(cfgA, payloadA)
	go fetch(cfgB, payloadB)

	select {
	case <-bothStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("requests with distinct Auth configs unexpectedly coalesced into one flight")
	}

	close(release)
	wg.Wait()
	close(errCh)

	for err := range errCh {
		require.NoError(t, err)
	}

	require.Equal(t, int32(2), client.calls.Load())
}

func TestCLIHandler_HeadDoesNotWarmCache(t *testing.T) {
	const manifestDigest = "sha256:ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff01"

	payload := []byte("cli-head-body")

	var bodyReads atomic.Int32

	fake := &fakeCLIRegistryClient{
		tagToManifestDigest: map[string]string{"deckhouse-cli:v1.0.0": manifestDigest},
		packageBody:         payload,
		layerDigest:         "layer-cli-head",
	}
	client := &cliHeadTestClient{
		fakeCLIRegistryClient: fake,
		bodyReads:             &bodyReads,
	}

	memCache := newCLIMemCache()
	getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.test/deckhouse", Scheme: "https"}}
	p := NewProxy(nil, nil, getter, nopCLILogger{}, client, WithCache(memCache))

	srv := httptest.NewServer(p.CLIHandler())
	t.Cleanup(srv.Close)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodHead, srv.URL+"/v1/images/deckhouse-cli/images/v1.0.0", nil)
	require.NoError(t, err)

	resp, err := srv.Client().Do(req)
	require.NoError(t, err)

	defer func() { _ = resp.Body.Close() }()

	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, int64(len(payload)), resp.ContentLength)
	require.Zero(t, bodyReads.Load())

	_, _, cacheErr := memCache.Get(manifestDigest)
	require.ErrorIs(t, cacheErr, pkgCache.ErrEntryNotFound)
}

type cliHeadTestClient struct {
	*fakeCLIRegistryClient
	bodyReads *atomic.Int32
}

func (c *cliHeadTestClient) GetPackage(_ context.Context, _ log.Logger, _ *registry.ClientConfig, _ string, _ string) (int64, string, io.ReadCloser, error) {
	return int64(len(c.packageBody)), c.layerDigest, &countingReader{
		r:     bytes.NewReader(c.packageBody),
		reads: c.bodyReads,
	}, nil
}

func TestServePackage_SpoolDegradedBackoffBypassesSpool(t *testing.T) {
	const (
		digest        = "sha256:1111111111111111111111111111111111111111111111111111111111111102"
		healthyDigest = "sha256:1111111111111111111111111111111111111111111111111111111111111103"
	)

	payload := bytes.Repeat([]byte("spool-backoff-payload-"), 2048)
	payloadHash := fmt.Sprintf("%x", sha256.Sum256(payload))
	healthyPayload := []byte("healthy-inflight-payload")
	healthyHash := fmt.Sprintf("%x", sha256.Sum256(healthyPayload))
	healthyStarted := make(chan struct{})
	releaseHealthy := make(chan struct{})

	var healthyCalls atomic.Int32

	client := &streamingFakeRegistryClient{
		getPackageFn: func(ctx context.Context, _ *registry.ClientConfig, reqDigest string, _ string) (int64, string, io.ReadCloser, error) {
			if reqDigest == healthyDigest {
				if healthyCalls.Add(1) == 1 {
					close(healthyStarted)

					return int64(len(healthyPayload)), healthyHash, &ctxGatedReader{
						done:          ctx.Done(),
						ctxErr:        ctx.Err,
						chunks:        [][]byte{healthyPayload[:8], healthyPayload[8:]},
						releaseSecond: releaseHealthy,
					}, nil
				}

				return int64(len(healthyPayload)), healthyHash, io.NopCloser(bytes.NewReader(healthyPayload)), nil
			}

			return int64(len(payload)), payloadHash, io.NopCloser(bytes.NewReader(payload)), nil
		},
	}

	c := &adoptingTestCache{
		tmpDir:  t.TempDir(),
		entries: make(map[string]string),
	}
	getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.test/deckhouse", Scheme: "https"}}
	p := NewProxy(nil, nil, getter, nopCLILogger{}, client, WithCache(c))
	p.flights.spoolBackoff = 120 * time.Millisecond

	var (
		spoolCreates atomic.Int32
		failNext     atomic.Bool
	)

	p.flights.createSpoolFile = func(pkgCache pkgCache.Cache) (*os.File, string, error) {
		spoolCreates.Add(1)

		f, path, err := createFlightTempFile(pkgCache)
		if err != nil {
			return nil, "", err
		}

		if !failNext.Swap(false) {
			return f, path, nil
		}

		_ = f.Close()

		ro, err := os.Open(path)
		if err != nil {
			_ = os.Remove(path)
			return nil, "", err
		}

		return ro, path, nil
	}

	srv := httptest.NewServer(http.HandlerFunc(p.servePackage))
	t.Cleanup(srv.Close)

	healthyDone1 := make(chan error, 1)

	go func() {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/package?digest="+healthyDigest, nil)
		if err != nil {
			healthyDone1 <- err
			return
		}

		resp, err := srv.Client().Do(req)
		if err != nil {
			healthyDone1 <- err
			return
		}
		defer func() { _ = resp.Body.Close() }()

		got, err := io.ReadAll(resp.Body)
		if err != nil {
			healthyDone1 <- err
			return
		}

		if !bytes.Equal(healthyPayload, got) {
			healthyDone1 <- errors.New("healthy payload mismatch")
			return
		}

		healthyDone1 <- nil
	}()

	<-healthyStarted

	failNext.Store(true)

	req1, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/package?digest="+digest, nil)
	require.NoError(t, err)

	resp1, err := srv.Client().Do(req1)
	require.NoError(t, err)

	_, _ = io.ReadAll(resp1.Body)
	require.NoError(t, resp1.Body.Close())

	require.Equal(t, http.StatusInternalServerError, resp1.StatusCode)
	require.True(t, p.flights.isSpoolDegraded(), "mid-stream spool write failure must activate spool backoff")
	require.Equal(t, int32(2), spoolCreates.Load())

	healthyDone2 := make(chan error, 1)

	go func() {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/package?digest="+healthyDigest, nil)
		if err != nil {
			healthyDone2 <- err
			return
		}

		resp, err := srv.Client().Do(req)
		if err != nil {
			healthyDone2 <- err
			return
		}
		defer func() { _ = resp.Body.Close() }()

		got, err := io.ReadAll(resp.Body)
		if err != nil {
			healthyDone2 <- err
			return
		}

		if !bytes.Equal(healthyPayload, got) {
			healthyDone2 <- errors.New("healthy joined payload mismatch")
			return
		}

		healthyDone2 <- nil
	}()

	req2, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/package?digest="+digest, nil)
	require.NoError(t, err)

	resp2, err := srv.Client().Do(req2)
	require.NoError(t, err)

	defer func() { _ = resp2.Body.Close() }()

	got, err := io.ReadAll(resp2.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp2.StatusCode)
	require.Equal(t, payload, got)
	require.Equal(t, int32(2), spoolCreates.Load(), "degraded backoff must not create a new spool file")

	close(releaseHealthy)
	require.NoError(t, <-healthyDone1)
	require.NoError(t, <-healthyDone2)
	require.Equal(t, int32(1), healthyCalls.Load(), "degraded backoff must still join an already-running healthy flight")

	require.Eventually(t, func() bool {
		return !p.flights.isSpoolDegraded()
	}, time.Second, 10*time.Millisecond, "spool degraded backoff must expire")

	req3, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/package?digest="+digest, nil)
	require.NoError(t, err)

	resp3, err := srv.Client().Do(req3)
	require.NoError(t, err)

	defer func() { _ = resp3.Body.Close() }()

	got3, err := io.ReadAll(resp3.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp3.StatusCode)
	require.Equal(t, payload, got3)
	p.flights.wait()

	require.Equal(t, int32(3), spoolCreates.Load(), "after backoff expires spooling must resume")
	require.Equal(t, int32(2), c.adopted.Load())
}

type pacedFileResponseWriter struct {
	header    http.Header
	buf       bytes.Buffer
	deadline  time.Time
	stepBytes int
	stepDelay time.Duration
}

func (w *pacedFileResponseWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}

	return w.header
}

func (w *pacedFileResponseWriter) WriteHeader(int) {}

func (w *pacedFileResponseWriter) SetWriteDeadline(deadline time.Time) error {
	w.deadline = deadline
	return nil
}

func (w *pacedFileResponseWriter) Write(p []byte) (int, error) {
	return w.buf.Write(p)
}

func (w *pacedFileResponseWriter) ReadFrom(r io.Reader) (int64, error) {
	buf := make([]byte, w.stepBytes)

	var total int64

	for {
		n, err := r.Read(buf)
		if n > 0 {
			time.Sleep(w.stepDelay)

			if !w.deadline.IsZero() && time.Now().After(w.deadline) {
				return total, os.ErrDeadlineExceeded
			}

			_, _ = w.buf.Write(buf[:n])
			total += int64(n)
		}

		if errors.Is(err, io.EOF) {
			return total, nil
		}

		if err != nil {
			return total, err
		}
	}
}

func TestServePackage_ZeroSizeFlightTimesOutAndRejectsDigestError(t *testing.T) {
	t.Run("stalled_zero_size_probe_hits_idle_timeout", func(t *testing.T) {
		const digest = "sha256:2222222222222222222222222222222222222222222222222222222222222201"

		var canceled atomic.Bool

		client := &streamingFakeRegistryClient{
			getPackageFn: func(ctx context.Context, _ *registry.ClientConfig, _ string, _ string) (int64, string, io.ReadCloser, error) {
				return 0, "layer-empty-hang", io.NopCloser(readerFunc(func([]byte) (int, error) {
					<-ctx.Done()
					canceled.Store(true)

					return 0, ctx.Err()
				})), nil
			},
		}

		c := &tempDirMemCache{cliMemCache: newCLIMemCache(), tmpDir: t.TempDir()}
		getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.test/deckhouse", Scheme: "https"}}
		p := NewProxy(nil, nil, getter, nopCLILogger{}, client, WithCache(c))
		p.upstreamInitTimeout = 5 * time.Second
		p.upstreamIdleTimeout = 50 * time.Millisecond

		_, _, err := p.getPackage(t.Context(), digest, registry.DefaultRepository, "")
		require.Error(t, err)
		require.Contains(t, err.Error(), "upstream read idle timeout")
		require.True(t, canceled.Load(), "idle timeout must cancel stalled zero-size probe")

		p.flights.mu.Lock()
		remaining := len(p.flights.inFlight)
		p.flights.mu.Unlock()
		require.Zero(t, remaining, "timed-out zero-size flight must be removed from inFlight")
	})

	t.Run("zero_size_flight_digest_error_returns_500", func(t *testing.T) {
		const digest = "sha256:2222222222222222222222222222222222222222222222222222222222222202"

		client := &streamingFakeRegistryClient{
			getPackageFn: func(context.Context, *registry.ClientConfig, string, string) (int64, string, io.ReadCloser, error) {
				return 0, "layer-empty-bad", io.NopCloser(readerFunc(func([]byte) (int, error) {
					return 0, errors.New("digest mismatch on empty layer")
				})), nil
			},
		}

		c := &tempDirMemCache{cliMemCache: newCLIMemCache(), tmpDir: t.TempDir()}
		getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.test/deckhouse", Scheme: "https"}}
		p := NewProxy(nil, nil, getter, nopCLILogger{}, client, WithCache(c))

		srv := httptest.NewServer(http.HandlerFunc(p.servePackage))
		t.Cleanup(srv.Close)

		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/package?digest="+digest, nil)
		require.NoError(t, err)

		resp, err := srv.Client().Do(req)
		require.NoError(t, err)

		defer func() { _ = resp.Body.Close() }()

		require.Equal(t, http.StatusInternalServerError, resp.StatusCode)
	})
}

func TestGetPackageDirect_IdleTimeoutFiresOnStalledStream(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const digest = "sha256:3333333333333333333333333333333333333333333333333333333333333301"

		var canceled atomic.Bool

		client := &streamingFakeRegistryClient{
			getPackageFn: func(ctx context.Context, _ *registry.ClientConfig, _ string, _ string) (int64, string, io.ReadCloser, error) {
				step := 0

				return 12, "layer-direct-stall", io.NopCloser(readerFunc(func(p []byte) (int, error) {
					step++
					if step == 1 {
						return copy(p, "chunk1"), nil
					}

					<-ctx.Done()
					canceled.Store(true)

					return 0, ctx.Err()
				})), nil
			},
		}

		getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.test/deckhouse", Scheme: "https"}}
		size, reader, err := getPackageDirect(
			t.Context(),
			nopCLILogger{},
			getter,
			client,
			digest,
			registry.DefaultRepository,
			"",
			false,
			nil,
			defaultUpstreamInitTimeout,
			50*time.Millisecond,
		)
		require.NoError(t, err)
		require.Equal(t, int64(12), size)

		defer func() { _ = reader.Close() }()

		buf := make([]byte, 16)
		n, err := reader.Read(buf)
		require.NoError(t, err)
		require.Equal(t, "chunk1", string(buf[:n]))

		_, err = reader.Read(buf)
		require.Error(t, err)
		require.Contains(t, err.Error(), "upstream read idle timeout")
		require.True(t, canceled.Load())
	})
}

func TestEOFVerifiedReadCloser_ExtraByteWithEOFAndTransientZeroReads(t *testing.T) {
	t.Run("extra_byte_alongside_eof_returns_size_error", func(t *testing.T) {
		step := 0
		src := io.NopCloser(readerFunc(func(p []byte) (int, error) {
			step++
			if step == 1 {
				p[0] = 'a'
				return 1, nil
			}

			p[0] = 'b'

			return 1, io.EOF
		}))

		r := newEOFVerifiedReadCloser(src, 1)

		got, err := io.ReadAll(r)
		require.Error(t, err)
		require.Contains(t, err.Error(), "exceeded declared size")
		require.Empty(t, got)
	})

	t.Run("transient_zero_nil_during_eof_probe_succeeds", func(t *testing.T) {
		step := 0
		src := io.NopCloser(readerFunc(func(p []byte) (int, error) {
			step++

			switch step {
			case 1:
				p[0] = 'x'
				return 1, nil
			case 2:
				return 0, nil
			default:
				return 0, io.EOF
			}
		}))

		r := newEOFVerifiedReadCloser(src, 1)

		got, err := io.ReadAll(r)
		require.NoError(t, err)
		require.Equal(t, []byte("x"), got)
	})

	t.Run("probe_empty_reader_handles_zero_nil_and_extra_byte_with_eof", func(t *testing.T) {
		step := 0
		transient := readerFunc(func([]byte) (int, error) {
			step++
			if step == 1 {
				return 0, nil
			}

			return 0, io.EOF
		})
		require.NoError(t, probeEmptyReaderEOF(transient))

		extraWithEOF := readerFunc(func(p []byte) (int, error) {
			p[0] = '!'
			return 1, io.EOF
		})
		err := probeEmptyReaderEOF(extraWithEOF)
		require.Error(t, err)
		require.Contains(t, err.Error(), "unexpected 1 byte(s)")
	})
}

func TestStreamToSpool_RejectsExcessiveEmptyReads(t *testing.T) {
	const digest = "sha256:4444444444444444444444444444444444444444444444444444444444444401"

	var reads atomic.Int32

	client := &streamingFakeRegistryClient{
		getPackageFn: func(context.Context, *registry.ClientConfig, string, string) (int64, string, io.ReadCloser, error) {
			return 1, "layer-no-progress", io.NopCloser(readerFunc(func(p []byte) (int, error) {
				if reads.Add(1) <= maxEmptyReads+10 {
					return 0, nil
				}

				p[0] = 'x'

				return 1, io.EOF
			})), nil
		},
	}

	c := &tempDirMemCache{cliMemCache: newCLIMemCache(), tmpDir: t.TempDir()}
	getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.test/deckhouse", Scheme: "https"}}
	p := NewProxy(nil, nil, getter, nopCLILogger{}, client, WithCache(c))

	_, reader, err := p.getPackage(t.Context(), digest, registry.DefaultRepository, "")
	require.NoError(t, err)

	defer func() { _ = reader.Close() }()

	_, readErr := io.ReadAll(reader)
	require.ErrorIs(t, readErr, io.ErrNoProgress)
	require.Equal(t, int32(maxEmptyReads), reads.Load())
}

func TestServePackage_ConcurrentFlightLimitFallsBackToDirectWithClientContext(t *testing.T) {
	const (
		digestA = "sha256:aaaa000000000000000000000000000000000000000000000000000000000001"
		digestB = "sha256:bbbb000000000000000000000000000000000000000000000000000000000002"
	)

	flightAStarted := make(chan struct{})
	releaseA := make(chan struct{})
	directBStarted := make(chan struct{})
	directBCanceled := make(chan struct{})

	client := &streamingFakeRegistryClient{
		getPackageFn: func(ctx context.Context, _ *registry.ClientConfig, digest string, _ string) (int64, string, io.ReadCloser, error) {
			if digest == digestA {
				close(flightAStarted)

				return 10, "layer-a", &ctxGatedReader{
					done:          ctx.Done(),
					ctxErr:        ctx.Err,
					chunks:        [][]byte{[]byte("12345"), []byte("67890")},
					releaseSecond: releaseA,
				}, nil
			}

			close(directBStarted)
			<-ctx.Done()
			close(directBCanceled)

			return 0, "", nil, ctx.Err()
		},
	}

	c := &tempDirMemCache{cliMemCache: newCLIMemCache(), tmpDir: t.TempDir()}
	getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.test/deckhouse", Scheme: "https"}}
	p := NewProxy(nil, nil, getter, nopCLILogger{}, client, WithCache(c))
	p.flights.maxConcurrentFlights = 1

	_, readerA, err := p.getPackage(t.Context(), digestA, registry.DefaultRepository, "")
	require.NoError(t, err)

	defer func() { _ = readerA.Close() }()

	<-flightAStarted

	ctxB, cancelB := context.WithCancel(t.Context())
	defer cancelB()

	errB := make(chan error, 1)

	go func() {
		_, _, err := p.getPackage(ctxB, digestB, registry.DefaultRepository, "")
		errB <- err
	}()

	<-directBStarted
	cancelB()
	<-directBCanceled
	require.ErrorIs(t, <-errB, context.Canceled)

	_, readerA2, err := p.getPackage(t.Context(), digestA, registry.DefaultRepository, "")
	require.NoError(t, err)

	defer func() { _ = readerA2.Close() }()

	close(releaseA)

	gotA, err := io.ReadAll(readerA)
	require.NoError(t, err)
	require.Equal(t, []byte("1234567890"), gotA)

	gotA2, err := io.ReadAll(readerA2)
	require.NoError(t, err)
	require.Equal(t, []byte("1234567890"), gotA2)

	p.flights.wait()
	require.Equal(t, int32(2), client.calls.Load())
}

func TestServePackage_SpoolByteBudgetFallsBackToDirectAndReleasesOnAdopt(t *testing.T) {
	const (
		digestBig   = "sha256:cccc000000000000000000000000000000000000000000000000000000000001"
		digestSmall = "sha256:cccc000000000000000000000000000000000000000000000000000000000002"
	)

	bigPayload := bytes.Repeat([]byte("B"), 200)
	smallPayload := bytes.Repeat([]byte("S"), 64)
	smallHash := fmt.Sprintf("%x", sha256.Sum256(smallPayload))

	client := &streamingFakeRegistryClient{
		getPackageFn: func(_ context.Context, _ *registry.ClientConfig, digest string, _ string) (int64, string, io.ReadCloser, error) {
			if digest == digestBig {
				return int64(len(bigPayload)), "layer-big", io.NopCloser(bytes.NewReader(bigPayload)), nil
			}

			return int64(len(smallPayload)), smallHash, io.NopCloser(bytes.NewReader(smallPayload)), nil
		},
	}

	c := &adoptingTestCache{
		tmpDir:  t.TempDir(),
		entries: make(map[string]string),
	}
	getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.test/deckhouse", Scheme: "https"}}
	p := NewProxy(nil, nil, getter, nopCLILogger{}, client, WithCache(c))
	p.flights.maxSpoolBytes = 100

	_, readerBig, err := p.getPackage(t.Context(), digestBig, registry.DefaultRepository, "")
	require.NoError(t, err)

	gotBig, err := io.ReadAll(readerBig)
	require.NoError(t, err)
	require.NoError(t, readerBig.Close())
	require.Equal(t, bigPayload, gotBig)
	require.False(t, p.flights.isSpoolDegraded(), "budget fallback must not trigger degraded backoff")
	require.Zero(t, c.adopted.Load())

	_, readerSmall, err := p.getPackage(t.Context(), digestSmall, registry.DefaultRepository, "")
	require.NoError(t, err)

	gotSmall, err := io.ReadAll(readerSmall)
	require.NoError(t, err)
	require.NoError(t, readerSmall.Close())
	require.Equal(t, smallPayload, gotSmall)

	p.flights.wait()

	p.flights.mu.Lock()
	remainingSpoolBytes := p.flights.spoolBytes
	p.flights.mu.Unlock()

	require.Zero(t, remainingSpoolBytes)
	require.Equal(t, int32(1), c.adopted.Load())
}

type headTrackingRegistryClient struct {
	*streamingFakeRegistryClient
	headCalls atomic.Int32
	headFn    func(ctx context.Context, cfg *registry.ClientConfig, digest string, path string) (int64, string, error)
}

func (c *headTrackingRegistryClient) HeadPackage(
	ctx context.Context,
	_ log.Logger,
	cfg *registry.ClientConfig,
	digest string,
	path string,
) (int64, string, error) {
	c.headCalls.Add(1)
	return c.headFn(ctx, cfg, digest, path)
}

func TestServePackage_HeadUsesHeadPackageWithoutCallingGetPackage(t *testing.T) {
	const digest = "sha256:dddd000000000000000000000000000000000000000000000000000000000001"

	client := &headTrackingRegistryClient{
		streamingFakeRegistryClient: &streamingFakeRegistryClient{
			getPackageFn: func(context.Context, *registry.ClientConfig, string, string) (int64, string, io.ReadCloser, error) {
				t.Fatal("GetPackage must not be called for cold HEAD when HeadPackage is supported")
				return 0, "", nil, nil
			},
		},
		headFn: func(context.Context, *registry.ClientConfig, string, string) (int64, string, error) {
			return 4096, "layer-head-only", nil
		},
	}

	getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.test/deckhouse", Scheme: "https"}}
	p := NewProxy(nil, nil, getter, nopCLILogger{}, client, WithCache(newCLIMemCache()))

	srv := httptest.NewServer(http.HandlerFunc(p.servePackage))
	t.Cleanup(srv.Close)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodHead, srv.URL+"/package?digest="+digest, nil)
	require.NoError(t, err)

	resp, err := srv.Client().Do(req)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())

	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, int64(4096), resp.ContentLength)
	require.Equal(t, int32(1), client.headCalls.Load())
	require.Zero(t, client.calls.Load())
}

func TestUpstreamInitTimeout_EnforcedAcrossFlightDirectHeadAndBootstrap(t *testing.T) {
	const digest = "sha256:eeee000000000000000000000000000000000000000000000000000000000001"

	synctest.Test(t, func(t *testing.T) {
		hangingClient := &headTrackingRegistryClient{
			streamingFakeRegistryClient: &streamingFakeRegistryClient{
				getPackageFn: func(ctx context.Context, _ *registry.ClientConfig, _ string, _ string) (int64, string, io.ReadCloser, error) {
					<-ctx.Done()
					return 0, "", nil, ctx.Err()
				},
			},
			headFn: func(ctx context.Context, _ *registry.ClientConfig, _ string, _ string) (int64, string, error) {
				<-ctx.Done()
				return 0, "", ctx.Err()
			},
		}

		getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.test/deckhouse", Scheme: "https"}}

		pCached := NewProxy(nil, nil, getter, nopCLILogger{}, hangingClient, WithCache(&tempDirMemCache{cliMemCache: newCLIMemCache(), tmpDir: t.TempDir()}))
		pCached.upstreamInitTimeout = 50 * time.Millisecond

		_, _, err := pCached.getPackage(t.Context(), digest, registry.DefaultRepository, "")
		require.Error(t, err)
		require.Contains(t, err.Error(), "upstream init timeout")

		pDirect := NewProxy(nil, nil, getter, nopCLILogger{}, hangingClient)
		pDirect.upstreamInitTimeout = 50 * time.Millisecond

		_, _, err = pDirect.getPackage(t.Context(), digest, registry.DefaultRepository, "")
		require.Error(t, err)
		require.Contains(t, err.Error(), "upstream init timeout")

		_, err = pCached.headPackage(t.Context(), digest, registry.DefaultRepository, "")
		require.Error(t, err)
		require.Contains(t, err.Error(), "upstream init timeout")

		h := &rppBinaryHandler{
			logger:              nopCLILogger{},
			configGetter:        getter,
			registryClient:      hangingClient,
			binaryName:          rppBinaryName,
			upstreamInitTimeout: 50 * time.Millisecond,
		}
		req := httptest.NewRequest(http.MethodGet, "/rpp-get/layer?digest="+digest, nil)

		_, err = h.readLayer(req)
		require.Error(t, err)
		require.Contains(t, err.Error(), "upstream init timeout")
	})
}

func TestRPPBinaryHandler_ReadLayerRejectsNegativeOversizedAndStalledStream(t *testing.T) {
	const digest = "sha256:ffff000000000000000000000000000000000000000000000000000000000001"

	getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.test/deckhouse", Scheme: "https"}}

	t.Run("negative size", func(t *testing.T) {
		client := &streamingFakeRegistryClient{
			getPackageFn: func(context.Context, *registry.ClientConfig, string, string) (int64, string, io.ReadCloser, error) {
				return -1, "layer-neg", io.NopCloser(bytes.NewReader([]byte("abc"))), nil
			},
		}
		h := &rppBinaryHandler{logger: nopCLILogger{}, configGetter: getter, registryClient: client, binaryName: rppBinaryName}

		_, err := h.readLayer(httptest.NewRequest(http.MethodGet, "/rpp-get/layer?digest="+digest, nil))
		require.Error(t, err)
		require.Contains(t, err.Error(), "negative")
	})

	t.Run("oversized body despite small declared size", func(t *testing.T) {
		client := &streamingFakeRegistryClient{
			getPackageFn: func(context.Context, *registry.ClientConfig, string, string) (int64, string, io.ReadCloser, error) {
				return 0, "layer-big", io.NopCloser(bytes.NewReader(make([]byte, maxRPPGetLayerBytes+10))), nil
			},
		}
		h := &rppBinaryHandler{logger: nopCLILogger{}, configGetter: getter, registryClient: client, binaryName: rppBinaryName}

		_, err := h.readLayer(httptest.NewRequest(http.MethodGet, "/rpp-get/layer?digest="+digest, nil))
		require.Error(t, err)
		require.Contains(t, err.Error(), "exceeds limit")
	})

	t.Run("stalled body hits idle timeout", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			client := &streamingFakeRegistryClient{
				getPackageFn: func(ctx context.Context, _ *registry.ClientConfig, _ string, _ string) (int64, string, io.ReadCloser, error) {
					return 10, "layer-stall", io.NopCloser(readerFunc(func([]byte) (int, error) {
						<-ctx.Done()
						return 0, ctx.Err()
					})), nil
				},
			}
			h := &rppBinaryHandler{
				logger:              nopCLILogger{},
				configGetter:        getter,
				registryClient:      client,
				binaryName:          rppBinaryName,
				upstreamIdleTimeout: 50 * time.Millisecond,
			}

			_, err := h.readLayer(httptest.NewRequest(http.MethodGet, "/rpp-get/layer?digest="+digest, nil))
			require.Error(t, err)
			require.Contains(t, err.Error(), "upstream read idle timeout")
		})
	})
}

func TestServePackage_RejectsNegativeSize(t *testing.T) {
	const digest = "sha256:9999000000000000000000000000000000000000000000000000000000000001"

	client := &streamingFakeRegistryClient{
		getPackageFn: func(context.Context, *registry.ClientConfig, string, string) (int64, string, io.ReadCloser, error) {
			return -5, "layer-neg", io.NopCloser(bytes.NewReader([]byte("hello"))), nil
		},
	}

	getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.test/deckhouse", Scheme: "https"}}
	p := NewProxy(nil, nil, getter, nopCLILogger{}, client, WithCache(newCLIMemCache()))

	_, _, err := p.getPackage(t.Context(), digest, registry.DefaultRepository, "")
	require.Error(t, err)
	require.Contains(t, err.Error(), "negative layer size")

	r := newEOFVerifiedReadCloser(io.NopCloser(bytes.NewReader([]byte("x"))), -1)
	buf := make([]byte, 8)
	_, err = r.Read(buf)
	require.Error(t, err)
	require.Contains(t, err.Error(), "negative layer size")
}

type failingDeadlineResponseWriter struct {
	header      http.Header
	body        bytes.Buffer
	statusCode  int
	deadlineSet bool
	deadlineErr error
	flushErr    error
}

func (w *failingDeadlineResponseWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}

	return w.header
}

func (w *failingDeadlineResponseWriter) WriteHeader(code int) {
	w.statusCode = code
}

func (w *failingDeadlineResponseWriter) Write(p []byte) (int, error) {
	return w.body.Write(p)
}

func (w *failingDeadlineResponseWriter) SetWriteDeadline(time.Time) error {
	w.deadlineSet = true
	return w.deadlineErr
}

func (w *failingDeadlineResponseWriter) FlushError() error {
	return w.flushErr
}

func TestWriteDeadline_PropagatesErrorsAndSetsHeadAndErrorDeadlines(t *testing.T) {
	deadlineErr := errors.New("deadline failed")
	wErr := &failingDeadlineResponseWriter{deadlineErr: deadlineErr}

	err := copyWithWriteIdleTimeout(wErr, bytes.NewReader([]byte("data")), time.Second)
	require.ErrorIs(t, err, deadlineErr)

	flushErr := errors.New("flush failed")
	wFlushErr := &failingDeadlineResponseWriter{flushErr: flushErr}

	err = writeStreamWithIdleTimeout(wFlushErr, []byte("first"), true, bytes.NewReader(nil), time.Second)
	require.ErrorIs(t, err, flushErr)

	getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.test/deckhouse", Scheme: "https"}}
	p := NewProxy(nil, nil, getter, nopCLILogger{}, &streamingFakeRegistryClient{
		getPackageFn: func(context.Context, *registry.ClientConfig, string, string) (int64, string, io.ReadCloser, error) {
			return 10, "layer-h", io.NopCloser(bytes.NewReader(make([]byte, 10))), nil
		},
	})

	wBadReq := &failingDeadlineResponseWriter{}
	p.servePackage(wBadReq, httptest.NewRequest(http.MethodGet, "/package", nil))
	require.True(t, wBadReq.deadlineSet)
	require.Equal(t, http.StatusBadRequest, wBadReq.statusCode)

	wHead := &failingDeadlineResponseWriter{}
	p.servePackage(wHead, httptest.NewRequest(http.MethodHead, "/package?digest=sha256:1234", nil))
	require.True(t, wHead.deadlineSet)
	require.Equal(t, http.StatusOK, wHead.statusCode)
}

func TestProxy_StopProxyBoundedShutdown(t *testing.T) {
	var lc net.ListenConfig

	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)

	handlerEntered := make(chan struct{})
	releaseHandler := make(chan struct{})

	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			close(handlerEntered)
			<-releaseHandler
			w.WriteHeader(http.StatusOK)
		}),
	}

	p := NewProxy(srv, ln, &fakeCLIGetter{}, nopCLILogger{}, &streamingFakeRegistryClient{})
	p.shutdownTimeout = 80 * time.Millisecond

	serveDone := make(chan struct{})

	go func() {
		defer close(serveDone)

		_ = srv.Serve(ln)
	}()

	reqDone := make(chan struct{})

	go func() {
		defer close(reqDone)

		req, reqErr := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+ln.Addr().String()+"/", nil)
		if reqErr != nil {
			return
		}

		resp, doErr := http.DefaultClient.Do(req)
		if doErr == nil {
			_ = resp.Body.Close()
		}
	}()

	<-handlerEntered

	stopDone := make(chan struct{})

	go func() {
		defer close(stopDone)

		p.StopProxy()
	}()

	select {
	case <-stopDone:
	case <-time.After(2 * time.Second):
		close(releaseHandler)
		t.Fatal("StopProxy hung waiting on stalled HTTP handler")
	}

	close(releaseHandler)
	<-serveDone
	<-reqDone
}

type writerCloseCheckCache struct {
	*adoptingTestCache
	onAdopt func()
}

func (c *writerCloseCheckCache) AdoptFile(digest, layerDigest, tmpPath string, size int64, sha256Hex string) (bool, error) {
	if c.onAdopt != nil {
		c.onAdopt()
	}

	return c.adoptingTestCache.AdoptFile(digest, layerDigest, tmpPath, size, sha256Hex)
}

func TestServePackage_WriterClosedBeforeAdoptFile(t *testing.T) {
	const digest = "sha256:8888000000000000000000000000000000000000000000000000000000000001"

	payload := []byte("verify-writer-closed-before-adopt")
	layerHash := fmt.Sprintf("%x", sha256.Sum256(payload))

	client := &streamingFakeRegistryClient{
		getPackageFn: func(context.Context, *registry.ClientConfig, string, string) (int64, string, io.ReadCloser, error) {
			return int64(len(payload)), layerHash, io.NopCloser(bytes.NewReader(payload)), nil
		},
	}

	var (
		writerMu   sync.Mutex
		writerFile *os.File
		writeErr   error
	)

	c := &writerCloseCheckCache{
		adoptingTestCache: &adoptingTestCache{
			tmpDir:  t.TempDir(),
			entries: make(map[string]string),
		},
		onAdopt: func() {
			writerMu.Lock()
			wf := writerFile
			writerMu.Unlock()

			_, writeErr = wf.Write([]byte("x"))
		},
	}

	getter := &fakeCLIGetter{cfg: &registry.ClientConfig{Repository: "registry.test/deckhouse", Scheme: "https"}}
	p := NewProxy(nil, nil, getter, nopCLILogger{}, client, WithCache(c))
	p.flights.createSpoolFile = func(pkgCache pkgCache.Cache) (*os.File, string, error) {
		f, path, err := createFlightTempFile(pkgCache)
		if err != nil {
			return nil, "", err
		}

		writerMu.Lock()
		writerFile = f
		writerMu.Unlock()

		return f, path, nil
	}

	_, reader, err := p.getPackage(t.Context(), digest, registry.DefaultRepository, "")
	require.NoError(t, err)

	got, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.NoError(t, reader.Close())
	require.Equal(t, payload, got)

	p.flights.wait()

	require.Equal(t, int32(1), c.adopted.Load())
	require.ErrorIs(t, writeErr, os.ErrClosed, "writer descriptor must be closed before AdoptFile runs")
}


