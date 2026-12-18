/*
Copyright 2021 Flant JSC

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

package cr

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	crv1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	crmutate "github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/partial"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	ocitools "github.com/sylabs/oci-tools/pkg/mutate"
	"github.com/tidwall/gjson"
	"go.opentelemetry.io/otel"
)

//go:generate minimock -i Client -o cr_mock.go

const (
	defaultTimeout = 120 * time.Second

	tracerName = "container-registry-client"
)

// ErrImageDownload marks a failed download of the image layers by Extract
var ErrImageDownload = errors.New("download image layers")

type Client interface {
	Image(ctx context.Context, tag string) (crv1.Image, error)
	Digest(ctx context.Context, tag string) (string, error)
	ListTags(ctx context.Context) ([]string, error)
}

type client struct {
	registryURL string
	authConfig  authn.AuthConfig
	options     *registryOptions
}

// NewClient creates container registry client using `repo` as prefix for tags passed to methods. If insecure flag is set to true, then no cert validation is performed.
// Repo example: "cr.example.com/ns/app"
func NewClient(repo string, options ...Option) (Client, error) {
	timeout := defaultTimeout
	// make possible to rewrite timeout in runtime
	if t := os.Getenv("REGISTRY_TIMEOUT"); t != "" {
		var err error

		timeout, err = time.ParseDuration(t)
		if err != nil {
			return nil, fmt.Errorf("parse duration: %w", err)
		}
	}

	opts := &registryOptions{
		timeout: timeout,
	}

	for _, opt := range options {
		opt(opts)
	}

	var nameOpts []name.Option
	if opts.useHTTP {
		nameOpts = append(nameOpts, name.Insecure)
	}

	if _, err := name.NewRepository(repo, nameOpts...); err != nil {
		return nil, fmt.Errorf("parse repo %q: %w", repo, err)
	}

	r := &client{
		registryURL: repo,
		options:     opts,
	}

	opts.withoutAuth = opts.dockerCfg == "" && opts.login == ""

	if !opts.withoutAuth {
		authConfig, err := readAuthConfig(repo, opts.dockerCfg, opts.login, opts.password)
		if err != nil {
			return nil, fmt.Errorf("read auth config: %w", err)
		}

		r.authConfig = authConfig
	}

	return r, nil
}

func (r *client) Image(ctx context.Context, tag string) (crv1.Image, error) {
	imageURL := r.registryURL + ":" + tag

	var nameOpts []name.Option
	if r.options.useHTTP {
		nameOpts = append(nameOpts, name.Insecure)
	}

	ref, err := name.ParseReference(imageURL, nameOpts...) // parse options available: weak validation, etc.
	if err != nil {
		return nil, fmt.Errorf("parse reference: %w", err)
	}

	imageOptions := make([]remote.Option, 0)
	imageOptions = append(imageOptions, remote.WithUserAgent(r.options.userAgent))
	if !r.options.withoutAuth {
		imageOptions = append(imageOptions, remote.WithAuth(authn.FromConfig(r.authConfig)))
	}

	if r.options.ca != "" {
		imageOptions = append(imageOptions, remote.WithTransport(GetHTTPTransport(r.options.ca)))
	}

	if r.options.timeout > 0 {
		// add default timeout to prevent endless request on a huge image
		// Warning!: don't use cancel() in the defer func here. Otherwise *v1.Image outside this function would be inaccessible due to cancelled context, while reading layers, for example.
		ctxWTO, cancel := context.WithTimeout(ctx, r.options.timeout)
		_ = cancel

		imageOptions = append(imageOptions, remote.WithContext(ctxWTO))
	} else {
		imageOptions = append(imageOptions, remote.WithContext(ctx))
	}

	image, err := remote.Image(ref, imageOptions...)
	if err != nil {
		return nil, fmt.Errorf("image: %w", err)
	}

	return image, nil
}

func (r *client) ListTags(ctx context.Context) ([]string, error) {
	ctx, span := otel.Tracer(tracerName).Start(ctx, "ListTags")
	defer span.End()

	var nameOpts []name.Option
	if r.options.useHTTP {
		nameOpts = append(nameOpts, name.Insecure)
	}

	listOptions := make([]remote.Option, 0)
	if !r.options.withoutAuth {
		listOptions = append(listOptions, remote.WithAuth(authn.FromConfig(r.authConfig)))
	}
	if r.options.ca != "" {
		listOptions = append(listOptions, remote.WithTransport(GetHTTPTransport(r.options.ca)))
	}

	repo, err := name.NewRepository(r.registryURL, nameOpts...)
	if err != nil {
		return nil, fmt.Errorf("parsing repo %q: %w", r.registryURL, err)
	}

	if r.options.timeout > 0 {
		// add default timeout to prevent endless request on a huge amount of tags
		ctxWTO, cancel := context.WithTimeout(ctx, r.options.timeout)
		// here we can use cancel because we return the []strings, not []*v1.Image
		defer cancel()

		listOptions = append(listOptions, remote.WithContext(ctxWTO))
	} else {
		listOptions = append(listOptions, remote.WithContext(ctx))
	}

	list, err := remote.List(repo, listOptions...)
	if err != nil {
		return nil, fmt.Errorf("list: %w", err)
	}

	return list, nil
}

func (r *client) Digest(ctx context.Context, tag string) (string, error) {
	// Try a cheap HEAD request first: it returns the manifest digest via the
	// Docker-Content-Digest header without transferring the manifest body or any layers.
	// Not every registry answers HEAD on a manifest, so on any error fall back to the
	// previous behaviour of pulling the manifest with a GET - this keeps the error
	// semantics (e.g. a transport 404 for a missing image) identical for callers.
	if digest, err := r.head(ctx, tag); err == nil {
		return digest, nil
	}

	image, err := r.Image(ctx, tag)
	if err != nil {
		return "", fmt.Errorf("image: %w", err)
	}

	d, err := image.Digest()
	if err != nil {
		return "", fmt.Errorf("extract digest: %w", err)
	}

	return d.String(), nil
}

// head issues a HEAD request against the tag's manifest and returns its digest string.
// It transfers only the manifest descriptor (no manifest body, no layers), so it is the
// cheapest way to learn whether a tag has moved. Returns an error if the registry does
// not support HEAD on the manifest, letting the caller fall back to a GET.
func (r *client) head(ctx context.Context, tag string) (string, error) {
	imageURL := r.registryURL + ":" + tag

	var nameOpts []name.Option
	if r.options.useHTTP {
		nameOpts = append(nameOpts, name.Insecure)
	}

	ref, err := name.ParseReference(imageURL, nameOpts...)
	if err != nil {
		return "", fmt.Errorf("parse reference: %w", err)
	}

	headOptions := make([]remote.Option, 0)
	headOptions = append(headOptions, remote.WithUserAgent(r.options.userAgent))
	if !r.options.withoutAuth {
		headOptions = append(headOptions, remote.WithAuth(authn.FromConfig(r.authConfig)))
	}

	if r.options.ca != "" {
		headOptions = append(headOptions, remote.WithTransport(GetHTTPTransport(r.options.ca)))
	}

	if r.options.timeout > 0 {
		// add default timeout to prevent an endless request; here we can defer cancel
		// because we return a string, not a lazy *v1.Image that reads on demand.
		ctxWTO, cancel := context.WithTimeout(ctx, r.options.timeout)
		defer cancel()

		headOptions = append(headOptions, remote.WithContext(ctxWTO))
	} else {
		headOptions = append(headOptions, remote.WithContext(ctx))
	}

	desc, err := remote.Head(ref, headOptions...)
	if err != nil {
		return "", fmt.Errorf("head: %w", err)
	}

	// A tag that points at a multi-arch index resolves under GET (remote.Image) to a
	// platform-specific child manifest whose digest differs from the index digest that
	// HEAD reports. To keep Digest's result identical to the GET path for every caller
	// (e.g. the deckhouse-release restart check compares it against the running image
	// hash), only trust HEAD for a single manifest and fall back to GET for an index.
	if desc.MediaType.IsIndex() {
		return "", fmt.Errorf("head: %s is an index, falling back to GET", desc.MediaType)
	}

	return desc.Digest.String(), nil
}

func readAuthConfig(repo, dockerCfg, login, password string) (authn.AuthConfig, error) {
	if login != "" {
		return authn.AuthConfig{
			Username: login,
			Password: password,
		}, nil
	}

	return readAuthFromDockerCfg(repo, dockerCfg)
}

func readAuthFromDockerCfg(repo, dockerCfgBase64 string) (authn.AuthConfig, error) {
	r, err := parse(repo)
	if err != nil {
		return authn.AuthConfig{}, fmt.Errorf("parse repo: %w", err)
	}

	dockerCfg, err := base64.StdEncoding.DecodeString(dockerCfgBase64)
	if err != nil {
		// if base64 decoding failed, try to use input as it is
		dockerCfg = []byte(dockerCfgBase64)
	}
	auths := gjson.Get(string(dockerCfg), "auths").Map()
	authConfig := authn.AuthConfig{}

	// The config should have at least one .auths.* entry
	for repoName, repoAuth := range auths {
		repoNameURL, err := parse(repoName)
		if err != nil {
			return authn.AuthConfig{}, fmt.Errorf("parse repo name: %w", err)
		}

		if repoNameURL.Host == r.Host {
			err := json.Unmarshal([]byte(repoAuth.Raw), &authConfig)
			if err != nil {
				return authn.AuthConfig{}, fmt.Errorf("unmarshal json: %w", err)
			}
			return authConfig, nil
		}
	}

	return authn.AuthConfig{}, fmt.Errorf("%q credentials not found in the dockerCfg", repo)
}

func GetHTTPTransport(ca string) http.RoundTripper {
	if ca == "" {
		return http.DefaultTransport
	}
	caPool, err := x509.SystemCertPool()
	if err != nil {
		panic(fmt.Errorf("cannot get system cert pool: %v", err))
	}

	caPool.AppendCertsFromPEM([]byte(ca))

	return &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   defaultTimeout,
			KeepAlive: defaultTimeout,
		}).DialContext,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		TLSClientConfig:       &tls.Config{RootCAs: caPool},
		TLSNextProto:          make(map[string]func(authority string, c *tls.Conn) http.RoundTripper),
	}
}

type registryOptions struct {
	ca          string
	useHTTP     bool
	withoutAuth bool
	dockerCfg   string
	login       string
	password    string
	userAgent   string
	timeout     time.Duration
}

type Option func(options *registryOptions)

// WithCA use custom CA certificate
func WithCA(ca string) Option {
	return func(options *registryOptions) {
		options.ca = ca
	}
}

// WithInsecureSchema use http schema instead of https
func WithInsecureSchema(insecure bool) Option {
	return func(options *registryOptions) {
		options.useHTTP = insecure
	}
}

// WithDockerCfgAuth sets authentication using a base64-encoded docker config JSON.
// If empty, this option is a no-op.
func WithDockerCfgAuth(dockerCfg string) Option {
	return func(options *registryOptions) {
		options.dockerCfg = dockerCfg
	}
}

// WithUserPasswordAuth sets authentication using a plain-text username and password.
// Takes priority over WithDockerCfgAuth and WithCredentialsBase64.
func WithUserPasswordAuth(login, password string) Option {
	return func(options *registryOptions) {
		options.login = login
		options.password = password
	}
}

// WithUserAgent adds ua string to the User-Agent header
func WithUserAgent(ua string) Option {
	return func(options *registryOptions) {
		options.userAgent = ua
	}
}

// WithTimeout limit and request to a registry with a timeout
// default timeout is 30 seconds
func WithTimeout(timeout time.Duration) Option {
	return func(options *registryOptions) {
		options.timeout = timeout
	}
}

// parse parses url without scheme://
// if we pass url without scheme ve've got url back with two leading slashes
func parse(rawURL string) (*url.URL, error) {
	if strings.HasPrefix(rawURL, "http://") || strings.HasPrefix(rawURL, "https://") {
		result, err := url.ParseRequestURI(rawURL)
		if err != nil {
			return nil, fmt.Errorf("parse request uri: %w", err)
		}
		return result, nil
	}
	result, err := url.Parse("//" + rawURL)
	if err != nil {
		return nil, fmt.Errorf("parse: %w", err)
	}
	return result, nil
}

// Extract flattens the image to a single layer and returns ReadCloser for fetching the content.
// Close the reader to release the temporary file holding the compressed layers.
func Extract(image crv1.Image) (io.ReadCloser, error) {
	// Squash reads every layer three times: twice to compute the digest and the diff ID of the
	// flattened layer, and once more for its content. Over a remote image each read is a download,
	// all of them bound by the single deadline of the registry client, so the content got only what
	// the first two downloads left of it. The copy makes the registry serve each layer once, and the
	// content is read from the disk at the pace of its reader.
	// The controller mounts a disk-backed emptyDir here because its /tmp is tmpfs.
	// Unlink before writing so even a killed controller leaves no blobs behind.
	file, err := os.CreateTemp(os.Getenv("DECKHOUSE_IMAGE_TMPDIR"), "extract-image-*")
	if err != nil {
		return nil, fmt.Errorf("create image copy: %w", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = file.Close()
		}
	}()
	if err := os.Remove(file.Name()); err != nil {
		return nil, fmt.Errorf("unlink image copy: %w", err)
	}

	local, err := copyImage(image, file)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrImageDownload, err)
	}

	flattenedImage, err := ocitools.Squash(local)
	if err != nil {
		return nil, fmt.Errorf("flattening image to a single layer: %w", err)
	}

	imageLayers, err := flattenedImage.Layers()
	if err != nil {
		return nil, fmt.Errorf("getting the image's layers: %w", err)
	}

	if len(imageLayers) != 1 {
		return nil, fmt.Errorf("unexpected number of layers: %d", len(imageLayers))
	}

	rc, err := imageLayers[0].Uncompressed()
	if err != nil {
		return nil, fmt.Errorf("uncompress the layer: %w", err)
	}

	cleanup = false

	return &completeReader{rc: rc, file: file}, nil
}

// Keep independent cursors for each pass Squash makes over the same file.
type storedLayer struct {
	crv1.Layer
	file         *os.File
	offset, size int64
}

func (l storedLayer) Compressed() (io.ReadCloser, error) {
	return io.NopCloser(io.NewSectionReader(l.file, l.offset, l.size)), nil
}

// Download one layer at a time per image and bound concurrent transfers across
// controllers. Never hold a slot while the caller consumes the flattened image.
var layerDownloads = make(chan struct{}, 4)

func storeLayer(file *os.File, layer crv1.Layer) (int64, error) {
	layerDownloads <- struct{}{}
	defer func() { <-layerDownloads }()

	size, err := layer.Size()
	if err != nil {
		return 0, err
	}
	rc, err := layer.Compressed()
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(file, rc)
	if err := errors.Join(err, rc.Close()); err != nil {
		return 0, err
	}
	if n != size {
		return 0, fmt.Errorf("expected layer size %d, got %d", size, n)
	}
	return n, nil
}

func copyImage(image crv1.Image, file *os.File) (crv1.Image, error) {
	layers, err := image.Layers()
	if err != nil {
		return nil, fmt.Errorf("get layers: %w", err)
	}

	local := make([]crv1.Layer, len(layers))
	var offset int64
	for i, layer := range layers {
		n, err := storeLayer(file, layer)
		if err != nil {
			return nil, fmt.Errorf("store layer %d: %w", i, err)
		}
		// Use the registry library's compression detection for the stored bytes.
		local[i], err = partial.CompressedToLayer(storedLayer{Layer: layer, file: file, offset: offset, size: n})
		if err != nil {
			return nil, fmt.Errorf("open layer %d: %w", i, err)
		}
		offset += n
	}
	return crmutate.AppendLayers(empty.Image, local...)
}

// completeReader withholds the final byte of a flattened image stream until the
// underlying reader reports a clean end of stream.
//
// Flattening runs in a goroutine that writes into a pipe and reports its outcome
// by closing the write end. Its tar.Writer is closed by a deferred call, so a
// flatten that fails halfway through the layers still emits the tar trailer
// before the error reaches the pipe. The truncated stream then looks like a
// complete archive: every tar reader stops at the trailer and reports io.EOF,
// the error behind it is never read, and the caller treats a partial image as
// fully extracted. Withholding one byte keeps the trailer incomplete until the
// flatten is known to have succeeded, which forces one more read and surfaces
// the error instead of io.EOF.
type completeReader struct {
	rc io.ReadCloser

	tail    byte  // last byte read from rc, released only on a clean end of stream
	hasTail bool  // whether tail holds a byte
	err     error // terminal state of rc, once reached

	file *os.File // backing store for all layers
}

func (r *completeReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}

	for {
		if r.err != nil {
			// Only the io.EOF sentinel itself proves a clean end of stream: the
			// flatten goroutine closes the pipe with exactly io.EOF on success. A
			// wrapped io.EOF is a failure — e.g. net/http returns url.Error{Err:
			// io.EOF} when the registry closes the connection before responding —
			// so errors.Is would mistake the most common transient network failure
			// for success and release the byte.
			if r.err != io.EOF { //nolint:err113,errorlint // identity check is the point, see above
				return 0, r.err
			}
			if !r.hasTail {
				return 0, io.EOF
			}

			// rc ended cleanly, so the withheld byte does complete the stream.
			p[0] = r.tail
			r.hasTail = false

			return 1, nil
		}

		n, err := r.rc.Read(p)
		r.err = err
		if n == 0 {
			continue
		}

		tail := p[n-1]
		if r.hasTail {
			// Emit the byte withheld earlier first to keep the stream order.
			copy(p[1:n], p[:n-1])
			p[0] = r.tail
		} else {
			n--
		}
		r.tail, r.hasTail = tail, true

		if n > 0 {
			return n, nil
		}
	}
}

func (r *completeReader) Close() error {
	return errors.Join(r.rc.Close(), r.file.Close())
}
