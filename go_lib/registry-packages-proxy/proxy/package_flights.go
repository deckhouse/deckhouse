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
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/deckhouse/deckhouse/go_lib/registry-packages-proxy/cache"
	"github.com/deckhouse/deckhouse/go_lib/registry-packages-proxy/log"
	"github.com/deckhouse/deckhouse/go_lib/registry-packages-proxy/registry"
)

const (
	defaultUpstreamInitTimeout  = 2 * time.Minute
	defaultUpstreamIdleTimeout  = 60 * time.Second
	defaultSpoolErrorBackoff    = 30 * time.Second
	defaultShutdownTimeout      = 25 * time.Second
	defaultMaxConcurrentFlights = 16
	// Fits inside the ~134 MiB headroom between 80% of 1Gi cache retention and emptyDir sizeLimit: 1G.
	defaultMaxSpoolBytes = 128 << 20
	maxEmptyReads        = 100
)

var (
	errProxyStopped      = errors.New("proxy is stopping")
	errSpoolUnavailable  = errors.New("flight spool unavailable")
	errCacheHitAfterJoin = errors.New("cache populated before flight started")
)

type tempDirProvider interface {
	TempDir() string
}

type fileAdopter interface {
	AdoptFile(digest string, layerDigest string, tmpPath string, size int64, sha256Hex string) (bool, error)
}

type packageHeader interface {
	HeadPackage(ctx context.Context, log log.Logger, config *registry.ClientConfig, digest string, path string) (int64, string, error)
}

type flightKey struct {
	cacheKey      string
	repository    string
	scheme        string
	caHash        [32]byte
	authHash      [32]byte
	flattenLayers bool
	path          string
}

func newFlightKey(cacheKey string, cfg *registry.ClientConfig, path string) flightKey {
	key := flightKey{
		cacheKey: cacheKey,
		path:     path,
	}
	if cfg != nil {
		key.repository = cfg.Repository
		key.scheme = strings.ToLower(cfg.Scheme)
		key.caHash = sha256.Sum256([]byte(cfg.CA))
		key.authHash = sha256.Sum256([]byte(cfg.Auth))
		key.flattenLayers = cfg.FlattenLayers
	}

	return key
}

type flightRequest struct {
	logger          log.Logger
	getter          registry.ClientConfigGetter
	registryClient  registry.Client
	pkgCache        cache.Cache
	cacheKey        string
	digest          string
	repository      string
	path            string
	signCheck       bool
	registryConfig  *registry.ClientConfig
	initTimeout     time.Duration
	idleTimeout     time.Duration
	onSpoolWrite    func(error)
	createSpoolFile func(cache.Cache) (*os.File, string, error)
	reserveSpool    func(int64) bool
	releaseSpool    func(int64)
}

type packageFlights struct {
	mu                   sync.Mutex
	closed               bool
	inFlight             map[flightKey]*packageFlight
	cancels              map[*packageFlight]context.CancelFunc
	activeFlights        int
	spoolBytes           int64
	maxConcurrentFlights int
	maxSpoolBytes        int64
	spoolBackoffUntil    time.Time
	spoolBackoff         time.Duration
	createSpoolFile      func(cache.Cache) (*os.File, string, error)
	wg                   sync.WaitGroup
}

type packageFlight struct {
	ready chan struct{}

	size        int64
	layerDigest string
	initErr     error

	mu            sync.Mutex
	cond          *sync.Cond
	file          *os.File
	filePath      string
	reservedBytes int64
	releaseSpool  func(int64)
	written       int64
	done          bool
	streamErr     error
	refs          int
}

func newPackageFlight() *packageFlight {
	f := &packageFlight{
		ready: make(chan struct{}),
		refs:  1,
	}
	f.cond = sync.NewCond(&f.mu)

	return f
}

func (g *packageFlights) maxConcurrentFlightsLimit() int {
	if g.maxConcurrentFlights > 0 {
		return g.maxConcurrentFlights
	}

	return defaultMaxConcurrentFlights
}

func (g *packageFlights) maxSpoolBytesLimit() int64 {
	if g.maxSpoolBytes > 0 {
		return g.maxSpoolBytes
	}

	return defaultMaxSpoolBytes
}

func (g *packageFlights) markSpoolDegraded() {
	g.mu.Lock()

	backoff := g.spoolBackoff
	if backoff <= 0 {
		backoff = defaultSpoolErrorBackoff
	}

	g.spoolBackoffUntil = time.Now().Add(backoff)
	g.mu.Unlock()
}

func (g *packageFlights) isSpoolDegradedLocked() bool {
	return !g.spoolBackoffUntil.IsZero() && time.Now().Before(g.spoolBackoffUntil)
}

func (g *packageFlights) isSpoolDegraded() bool {
	g.mu.Lock()
	degraded := g.isSpoolDegradedLocked()
	g.mu.Unlock()

	return degraded
}

func (g *packageFlights) reserveSpoolBytes(size int64) bool {
	if size <= 0 {
		return true
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	limit := g.maxSpoolBytesLimit()
	if size > limit || g.spoolBytes > limit-size {
		return false
	}

	g.spoolBytes += size

	return true
}

func (g *packageFlights) releaseSpoolBytes(size int64) {
	if size <= 0 {
		return
	}

	g.mu.Lock()
	g.spoolBytes = max(0, g.spoolBytes-size)
	g.mu.Unlock()
}

func (g *packageFlights) beginStop() {
	g.mu.Lock()
	g.closed = true
	cancels := make([]context.CancelFunc, 0, len(g.cancels))

	for _, cancel := range g.cancels {
		cancels = append(cancels, cancel)
	}
	g.mu.Unlock()

	for _, cancel := range cancels {
		cancel()
	}
}

func (g *packageFlights) wait() {
	g.wg.Wait()
}

func (g *packageFlights) joinOrStart(
	ctx context.Context,
	key flightKey,
	start func(fetchCtx context.Context, f *packageFlight, cancel context.CancelFunc),
) (*packageFlight, error) {
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return nil, errProxyStopped
	}

	if g.inFlight == nil {
		g.inFlight = make(map[flightKey]*packageFlight)
		g.cancels = make(map[*packageFlight]context.CancelFunc)
	}

	if existing, ok := g.inFlight[key]; ok {
		existing.mu.Lock()
		existing.refs++
		existing.mu.Unlock()
		g.mu.Unlock()

		return existing, nil
	}

	if g.isSpoolDegradedLocked() {
		g.mu.Unlock()
		return nil, errSpoolUnavailable
	}

	if g.activeFlights >= g.maxConcurrentFlightsLimit() || g.spoolBytes >= g.maxSpoolBytesLimit() {
		g.mu.Unlock()
		return nil, errSpoolUnavailable
	}

	f := newPackageFlight()
	f.refs++
	fetchCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	g.inFlight[key] = f
	g.cancels[f] = cancel
	g.activeFlights++
	g.wg.Add(1)
	g.mu.Unlock()

	go func() {
		defer func() {
			g.mu.Lock()
			g.activeFlights--
			g.mu.Unlock()
			g.wg.Done()
		}()

		start(fetchCtx, f, cancel)
	}()

	return f, nil
}

func (g *packageFlights) remove(key flightKey, f *packageFlight) {
	g.mu.Lock()
	if g.inFlight[key] == f {
		delete(g.inFlight, key)
	}

	delete(g.cancels, f)
	g.mu.Unlock()
}

func (f *packageFlight) releaseSpoolReservation() {
	f.mu.Lock()
	reserved := f.reservedBytes
	release := f.releaseSpool
	f.reservedBytes = 0
	f.releaseSpool = nil
	f.mu.Unlock()

	if reserved > 0 && release != nil {
		release(reserved)
	}
}

func (f *packageFlight) releaseRef() {
	f.mu.Lock()
	f.refs--

	var (
		file     *os.File
		filePath string
		reserved int64
		release  func(int64)
	)
	if f.refs == 0 {
		file = f.file
		filePath = f.filePath
		reserved = f.reservedBytes
		release = f.releaseSpool
		f.file = nil
		f.filePath = ""
		f.reservedBytes = 0
		f.releaseSpool = nil
	}
	f.mu.Unlock()

	if file != nil {
		_ = file.Close()
	}

	if filePath != "" {
		_ = os.Remove(filePath)
	}

	if reserved > 0 && release != nil {
		release(reserved)
	}
}

func (f *packageFlight) run(
	fetchCtx context.Context,
	cancel context.CancelFunc,
	onFinish func(),
	req flightRequest,
) {
	var finishOnce sync.Once

	finishFlight := func() {
		finishOnce.Do(onFinish)
	}

	defer cancel()
	defer f.releaseRef()
	defer finishFlight()

	if _, existingReader, err := req.pkgCache.Get(req.cacheKey); err == nil {
		_ = existingReader.Close()
		f.initErr = errCacheHitAfterJoin

		finishFlight()
		close(f.ready)

		return
	}

	createSpool := req.createSpoolFile
	if createSpool == nil {
		createSpool = createFlightTempFile
	}

	writerFile, filePath, err := createSpool(req.pkgCache)
	if err != nil {
		req.logger.Errorf("create flight temp file for digest %q: %v; falling back to direct stream", req.digest, err)

		f.initErr = errSpoolUnavailable

		finishFlight()
		close(f.ready)

		return
	}

	readerFile, err := os.Open(filePath)
	if err != nil {
		_ = writerFile.Close()
		_ = os.Remove(filePath)

		req.logger.Errorf("open flight temp file for reading %q: %v; falling back to direct stream", req.digest, err)

		f.initErr = errSpoolUnavailable

		finishFlight()
		close(f.ready)

		return
	}

	cleanupUnpublished := func() {
		_ = writerFile.Close()
		_ = readerFile.Close()
		_ = os.Remove(filePath)
	}

	size, layerDigest, registryReader, err := f.initUpstream(fetchCtx, cancel, req)
	if err != nil {
		cleanupUnpublished()

		f.initErr = err

		finishFlight()
		close(f.ready)

		return
	}
	defer func() { _ = registryReader.Close() }()

	if req.reserveSpool != nil && !req.reserveSpool(size) {
		cleanupUnpublished()

		f.initErr = errSpoolUnavailable

		finishFlight()
		close(f.ready)

		return
	}

	f.mu.Lock()
	f.reservedBytes = size
	f.releaseSpool = req.releaseSpool
	f.mu.Unlock()

	if size == 0 {
		idleReader := newIdleTimeoutReadCloser(registryReader, cancel, req.idleTimeout)
		probeErr := probeEmptyReaderEOF(idleReader)
		idleReader.timer.Stop()

		if probeErr != nil {
			cleanupUnpublished()
			f.releaseSpoolReservation()

			f.initErr = probeErr

			finishFlight()
			close(f.ready)

			return
		}

		if closeErr := writerFile.Close(); closeErr != nil {
			_ = readerFile.Close()
			_ = os.Remove(filePath)

			f.releaseSpoolReservation()

			if req.onSpoolWrite != nil {
				req.onSpoolWrite(closeErr)
			}

			f.initErr = errSpoolUnavailable

			finishFlight()
			close(f.ready)

			return
		}

		f.size = 0
		f.layerDigest = layerDigest
		f.mu.Lock()
		f.file = readerFile
		f.filePath = filePath
		f.mu.Unlock()
		close(f.ready)

		emptySum := sha256.Sum256(nil)
		f.commitCache(req, readerFile, filePath, 0, fmt.Sprintf("%x", emptySum))

		finishFlight()
		f.finish(nil)

		return
	}

	f.size = size
	f.layerDigest = layerDigest
	f.mu.Lock()
	f.file = readerFile
	f.filePath = filePath
	f.mu.Unlock()
	close(f.ready)

	written, sha256Hex, spoolWriteErr, streamErr := f.streamToSpool(registryReader, writerFile, cancel, req.idleTimeout)
	if closeErr := writerFile.Close(); closeErr != nil && streamErr == nil {
		spoolWriteErr = closeErr
		streamErr = closeErr
	}

	if spoolWriteErr != nil && req.onSpoolWrite != nil {
		req.onSpoolWrite(spoolWriteErr)
	}

	if streamErr != nil {
		finishFlight()

		if hasClients := f.finish(streamErr); !hasClients {
			req.logger.Errorf("upstream stream for digest %q failed: %v", req.digest, streamErr)
		}

		return
	}

	// Best-effort cache commit before signaling EOF so subsequent requests can hit the cache when Set/Adopt succeeds.
	f.commitCache(req, readerFile, filePath, written, sha256Hex)

	finishFlight()
	f.finish(nil)
}

type initTimeoutGuard struct {
	timeout  time.Duration
	timer    *time.Timer
	timedOut atomic.Bool
}

func startInitTimeout(cancel context.CancelFunc, timeout time.Duration) *initTimeoutGuard {
	if timeout <= 0 {
		timeout = defaultUpstreamInitTimeout
	}

	g := &initTimeoutGuard{timeout: timeout}
	g.timer = time.AfterFunc(timeout, func() {
		g.timedOut.Store(true)
		cancel()
	})

	return g
}

func (g *initTimeoutGuard) stop() {
	g.timer.Stop()
}

func (g *initTimeoutGuard) wrapErr(err error) error {
	if err != nil && g.timedOut.Load() {
		return fmt.Errorf("upstream init timeout after %s: %w", g.timeout, err)
	}

	return err
}

func (f *packageFlight) initUpstream(
	fetchCtx context.Context,
	cancel context.CancelFunc,
	req flightRequest,
) (int64, string, io.ReadCloser, error) {
	guard := startInitTimeout(cancel, req.initTimeout)
	defer guard.stop()

	size, layerDigest, reader, err := getPackageFromRegistry(
		fetchCtx,
		req.logger,
		req.getter,
		req.registryClient,
		req.digest,
		req.repository,
		req.path,
		req.signCheck,
		req.registryConfig,
	)
	if err != nil {
		return 0, "", nil, guard.wrapErr(err)
	}

	return size, layerDigest, reader, nil
}

func (f *packageFlight) streamToSpool(
	src io.Reader,
	dst *os.File,
	cancel context.CancelFunc,
	idleTimeout time.Duration,
) (int64, string, error, error) {
	var timedOut atomic.Bool

	idleTimer := time.AfterFunc(idleTimeout, func() {
		timedOut.Store(true)
		cancel()
	})
	idleTimer.Stop()

	defer idleTimer.Stop()

	buf := make([]byte, streamCopyBufferSize)
	hash := sha256.New()

	var (
		total      int64
		emptyReads int
	)

	for {
		idleTimer.Reset(idleTimeout)

		n, readErr := src.Read(buf)

		idleTimer.Stop()

		if n > 0 {
			emptyReads = 0

			if f.size > 0 && total+int64(n) > f.size {
				return total, "", nil, fmt.Errorf("upstream exceeded declared size %d", f.size)
			}

			if err := writeFull(dst, buf[:n]); err != nil {
				return total, "", err, err
			}

			_, _ = hash.Write(buf[:n])
			total += int64(n)

			f.mu.Lock()
			f.written = total
			f.cond.Broadcast()
			f.mu.Unlock()
		}

		if errors.Is(readErr, io.EOF) {
			if f.size > 0 && total != f.size {
				return total, "", nil, fmt.Errorf("upstream short read (%d of %d bytes): %w", total, f.size, io.ErrUnexpectedEOF)
			}

			return total, fmt.Sprintf("%x", hash.Sum(nil)), nil, nil
		}

		if readErr != nil {
			if timedOut.Load() {
				return total, "", nil, fmt.Errorf("upstream read idle timeout after %s: %w", idleTimeout, readErr)
			}

			return total, "", nil, readErr
		}

		if n == 0 {
			emptyReads++
			if emptyReads >= maxEmptyReads {
				return total, "", nil, io.ErrNoProgress
			}
		}
	}
}

func (f *packageFlight) commitCache(
	req flightRequest,
	file *os.File,
	filePath string,
	written int64,
	sha256Hex string,
) {
	if adopter, ok := req.pkgCache.(fileAdopter); ok {
		adopted, err := adopter.AdoptFile(req.cacheKey, f.layerDigest, filePath, written, sha256Hex)
		if err != nil {
			req.logger.Errorf("cache adopt for digest %q: %v", req.digest, err)
			return
		}

		if adopted {
			f.mu.Lock()
			f.filePath = ""
			f.mu.Unlock()
			f.releaseSpoolReservation()
		}

		return
	}

	section := io.NewSectionReader(file, 0, written)
	if setErr := req.pkgCache.Set(req.cacheKey, f.layerDigest, section); setErr != nil {
		req.logger.Errorf("cache set for digest %q: %v", req.digest, setErr)
	}
}

func (f *packageFlight) finish(streamErr error) bool {
	f.mu.Lock()
	f.streamErr = streamErr
	f.done = true
	hasClients := f.refs > 1
	f.cond.Broadcast()
	f.mu.Unlock()

	return hasClients
}

func (f *packageFlight) readableLocked() int64 {
	// Hold back the final byte until EOF succeeds so digest verification errors at EOF truncate the HTTP response.
	if f.size > 0 && (!f.done || f.streamErr != nil) && f.written >= f.size {
		return f.size - 1
	}

	return f.written
}

func probeEmptyReaderEOF(r io.Reader) error {
	var buf [1]byte

	for range maxEmptyReads {
		n, err := r.Read(buf[:])
		if n > 0 {
			return fmt.Errorf("unexpected %d byte(s) in zero-length stream", n)
		}

		if errors.Is(err, io.EOF) {
			return nil
		}

		if err != nil {
			return err
		}
	}

	return io.ErrNoProgress
}

func writeFull(w io.Writer, data []byte) error {
	for len(data) > 0 {
		n, err := w.Write(data)
		if err != nil {
			return err
		}

		data = data[n:]
	}

	return nil
}

func createFlightTempFile(pkgCache cache.Cache) (*os.File, string, error) {
	dir := ""
	if p, ok := pkgCache.(tempDirProvider); ok {
		dir = p.TempDir()
		if dir != "" {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return nil, "", err
			}
		}
	}

	file, err := os.CreateTemp(dir, "rpp-flight-*")
	if err != nil {
		return nil, "", err
	}

	return file, file.Name(), nil
}

type flightReader struct {
	flight    *packageFlight
	ctxErr    func() error
	stopWake  func() bool
	offset    int64
	closeOnce sync.Once
}

func newFlightReader(ctx context.Context, f *packageFlight) *flightReader {
	stopWake := context.AfterFunc(ctx, func() {
		f.mu.Lock()
		f.cond.Broadcast()
		f.mu.Unlock()
	})

	return &flightReader{
		flight:   f,
		ctxErr:   ctx.Err,
		stopWake: stopWake,
	}
}

func (r *flightReader) Read(p []byte) (int, error) {
	for {
		if err := r.ctxErr(); err != nil {
			return 0, err
		}

		r.flight.mu.Lock()
		for r.offset >= r.flight.readableLocked() && !r.flight.done && r.ctxErr() == nil {
			r.flight.cond.Wait()
		}

		readable := r.flight.readableLocked()
		done := r.flight.done
		streamErr := r.flight.streamErr
		file := r.flight.file
		r.flight.mu.Unlock()

		if err := r.ctxErr(); err != nil {
			return 0, err
		}

		if streamErr != nil {
			return 0, streamErr
		}

		if r.offset < readable {
			toRead := min(int64(len(p)), readable-r.offset)
			n, err := file.ReadAt(p[:toRead], r.offset)

			r.offset += int64(n)
			if err != nil && !errors.Is(err, io.EOF) {
				return n, err
			}

			return n, nil
		}

		if done {
			return 0, io.EOF
		}
	}
}

func (r *flightReader) Close() error {
	r.closeOnce.Do(func() {
		r.stopWake()
		r.flight.releaseRef()
	})

	return nil
}

type idleTimeoutReadCloser struct {
	src         io.ReadCloser
	cancel      context.CancelFunc
	idleTimeout time.Duration
	timer       *time.Timer
	timedOut    atomic.Bool
	closeOnce   sync.Once
}

func newIdleTimeoutReadCloser(src io.ReadCloser, cancel context.CancelFunc, idleTimeout time.Duration) *idleTimeoutReadCloser {
	if idleTimeout <= 0 {
		idleTimeout = defaultUpstreamIdleTimeout
	}

	r := &idleTimeoutReadCloser{
		src:         src,
		cancel:      cancel,
		idleTimeout: idleTimeout,
	}
	r.timer = time.AfterFunc(idleTimeout, func() {
		r.timedOut.Store(true)
		cancel()
	})
	r.timer.Stop()

	return r
}

func (r *idleTimeoutReadCloser) Read(p []byte) (int, error) {
	r.timer.Reset(r.idleTimeout)

	n, err := r.src.Read(p)
	r.timer.Stop()

	if err != nil && !errors.Is(err, io.EOF) && r.timedOut.Load() {
		return n, fmt.Errorf("upstream read idle timeout after %s: %w", r.idleTimeout, err)
	}

	return n, err
}

func (r *idleTimeoutReadCloser) Close() error {
	var err error

	r.closeOnce.Do(func() {
		r.timer.Stop()
		err = r.src.Close()
		r.cancel()
	})

	return err
}

// eofVerifiedReadCloser holds back the final byte of a known-size stream until the
// underlying reader returns clean io.EOF so late digest errors truncate the HTTP response.
type eofVerifiedReadCloser struct {
	src     io.ReadCloser
	size    int64
	read    int64
	held    byte
	hasHeld bool
	eof     bool
}

func newEOFVerifiedReadCloser(src io.ReadCloser, size int64) *eofVerifiedReadCloser {
	return &eofVerifiedReadCloser{
		src:  src,
		size: size,
	}
}

func newVerifiedEmptyReadCloser(src io.ReadCloser) *eofVerifiedReadCloser {
	return &eofVerifiedReadCloser{
		src:  src,
		size: 0,
		eof:  true,
	}
}

func (r *eofVerifiedReadCloser) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}

	if r.size < 0 {
		return 0, fmt.Errorf("invalid negative layer size %d", r.size)
	}

	if r.eof {
		if r.hasHeld {
			p[0] = r.held
			r.hasHeld = false

			return 1, io.EOF
		}

		return 0, io.EOF
	}

	if r.size == 0 {
		return r.src.Read(p)
	}

	emptyReads := 0

	for {
		if r.hasHeld && r.read >= r.size {
			var probe [1]byte

			n, err := r.src.Read(probe[:])
			if n > 0 {
				return 0, fmt.Errorf("upstream exceeded declared size %d", r.size)
			}

			if errors.Is(err, io.EOF) {
				r.eof = true
				p[0] = r.held
				r.hasHeld = false

				return 1, io.EOF
			}

			if err != nil {
				return 0, err
			}

			emptyReads++
			if emptyReads >= maxEmptyReads {
				return 0, io.ErrNoProgress
			}

			continue
		}

		n, err := r.src.Read(p)
		if n > 0 {
			emptyReads = 0
			r.read += int64(n)

			if r.read >= r.size {
				if r.read > r.size {
					return 0, fmt.Errorf("upstream exceeded declared size %d", r.size)
				}

				r.held = p[n-1]
				r.hasHeld = true
				n--

				if errors.Is(err, io.EOF) {
					r.eof = true
					p[n] = r.held
					r.hasHeld = false

					return n + 1, io.EOF
				}

				if err != nil {
					if n > 0 {
						return n, err
					}

					return 0, err
				}

				if n > 0 {
					return n, nil
				}

				continue
			}
		}

		if errors.Is(err, io.EOF) {
			if r.read != r.size {
				return n, fmt.Errorf("upstream short read (%d of %d bytes): %w", r.read, r.size, io.ErrUnexpectedEOF)
			}

			r.eof = true

			return n, io.EOF
		}

		if err != nil {
			return n, err
		}

		if n > 0 {
			return n, nil
		}

		emptyReads++
		if emptyReads >= maxEmptyReads {
			return 0, io.ErrNoProgress
		}
	}
}

func (r *eofVerifiedReadCloser) Close() error {
	return r.src.Close()
}

func getPackageDirect(
	ctx context.Context,
	logger log.Logger,
	getter registry.ClientConfigGetter,
	registryClient registry.Client,
	digest string,
	repository string,
	path string,
	signCheck bool,
	registryConfig *registry.ClientConfig,
	initTimeout time.Duration,
	idleTimeout time.Duration,
) (int64, io.ReadCloser, error) {
	fetchCtx, cancel := context.WithCancel(ctx)
	guard := startInitTimeout(cancel, initTimeout)

	size, _, reader, err := getPackageFromRegistry(fetchCtx, logger, getter, registryClient, digest, repository, path, signCheck, registryConfig)

	guard.stop()

	if err != nil {
		cancel()
		return 0, nil, guard.wrapErr(err)
	}

	wrapped := newIdleTimeoutReadCloser(reader, cancel, idleTimeout)
	if size == 0 {
		if err := probeEmptyReaderEOF(wrapped); err != nil {
			_ = wrapped.Close()
			return 0, nil, err
		}

		return 0, newVerifiedEmptyReadCloser(wrapped), nil
	}

	return size, newEOFVerifiedReadCloser(wrapped, size), nil
}
