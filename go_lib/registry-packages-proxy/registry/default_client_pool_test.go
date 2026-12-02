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

package registry

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-containerregistry/pkg/name"
	crregistry "github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/random"
	v1remote "github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/stretchr/testify/require"
)

func generateSelfSignedCert(t *testing.T, commonName string) (tls.Certificate, string) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)

	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: commonName},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(key)
	require.NoError(t, err)

	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	tlsCert, err := tls.X509KeyPair(certPEM, keyPEM)
	require.NoError(t, err)

	return tlsCert, string(certPEM)
}

func startTLSRegistryWithImage(t *testing.T, commonName string, onNewConn func()) (host, caPEM, digest string) {
	t.Helper()

	tlsCert, caPEM := generateSelfSignedCert(t, commonName)

	srv := httptest.NewUnstartedServer(crregistry.New())

	srv.TLS = &tls.Config{Certificates: []tls.Certificate{tlsCert}}
	if onNewConn != nil {
		srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
			if state == http.StateNew {
				onNewConn()
			}
		}
	}

	srv.StartTLS()
	t.Cleanup(srv.Close)

	host = strings.TrimPrefix(srv.URL, "https://")
	img, err := random.Image(1024, 1)
	require.NoError(t, err)

	ref, err := name.ParseReference(host + "/deckhouse/pkg:v1")
	require.NoError(t, err)
	require.NoError(t, v1remote.Write(ref, img, v1remote.WithTransport(&http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	})))

	h, err := img.Digest()
	require.NoError(t, err)

	return host, caPEM, h.String()
}

func TestDefaultClient_ReusesUpstreamTCPConnections(t *testing.T) {
	var newConns atomic.Int32

	host, caPEM, digest := startTLSRegistryWithImage(t, "registry-pool", func() { newConns.Add(1) })

	c := &DefaultClient{}
	cfg := &ClientConfig{
		Repository: host + "/deckhouse",
		Scheme:     "https",
		CA:         caPEM,
	}

	newConns.Store(0)

	const calls = 5
	for range calls {
		_, _, reader, err := c.GetPackage(t.Context(), testLogger{}, cfg, digest, "pkg")
		require.NoError(t, err)

		_, err = io.Copy(io.Discard, reader)
		require.NoError(t, err)
		require.NoError(t, reader.Close())
	}

	require.LessOrEqual(t, newConns.Load(), int32(2), "DefaultClient must pool and reuse TCP connections across requests")
}

func TestDefaultClient_SeparatesTransportsBySchemeAndCA(t *testing.T) {
	hostA, caA, digestA := startTLSRegistryWithImage(t, "registry-ca-a", nil)
	hostB, caB, digestB := startTLSRegistryWithImage(t, "registry-ca-b", nil)

	c := &DefaultClient{}

	cfgA := &ClientConfig{Repository: hostA + "/deckhouse", Scheme: "https", CA: caA}
	cfgB := &ClientConfig{Repository: hostB + "/deckhouse", Scheme: "https", CA: caB}

	_, _, readerA, err := c.GetPackage(t.Context(), testLogger{}, cfgA, digestA, "pkg")
	require.NoError(t, err)
	require.NoError(t, readerA.Close())

	_, _, readerB, err := c.GetPackage(t.Context(), testLogger{}, cfgB, digestB, "pkg")
	require.NoError(t, err)
	require.NoError(t, readerB.Close())

	trA, err := c.transportFor(cfgA)
	require.NoError(t, err)

	trB, err := c.transportFor(cfgB)
	require.NoError(t, err)
	require.NotSame(t, trA, trB)

	_, _, wrongReader, err := c.GetPackage(t.Context(), testLogger{}, &ClientConfig{
		Repository: hostB + "/deckhouse",
		Scheme:     "https",
		CA:         caA,
	}, digestB, "pkg")
	if wrongReader != nil {
		_ = wrongReader.Close()
	}

	require.Error(t, err)

	trHTTP, err := c.transportFor(&ClientConfig{Scheme: "http"})
	require.NoError(t, err)
	require.NotNil(t, trHTTP.TLSClientConfig)
	require.True(t, trHTTP.TLSClientConfig.InsecureSkipVerify)

	trHTTPS, err := c.transportFor(&ClientConfig{Scheme: "https"})
	require.NoError(t, err)
	require.NotSame(t, trHTTP, trHTTPS)

	if trHTTPS.TLSClientConfig != nil {
		require.False(t, trHTTPS.TLSClientConfig.InsecureSkipVerify)
	}

	trHTTPSAgain, err := c.transportFor(&ClientConfig{Scheme: "HTTPS"})
	require.NoError(t, err)
	require.Same(t, trHTTPS, trHTTPSAgain)
}

func TestDefaultClient_EvictsLeastRecentlyUsedTransportAtCap(t *testing.T) {
	const expectedCap = 16

	require.Equal(t, expectedCap, maxCachedTransports)

	c := &DefaultClient{}
	transports := make([]*http.Transport, expectedCap)
	cfgs := make([]*ClientConfig, expectedCap)

	for i := range expectedCap {
		_, caPEM := generateSelfSignedCert(t, "ca-"+strings.Repeat("x", i+1))
		cfgs[i] = &ClientConfig{Scheme: "https", CA: caPEM}

		tr, err := c.transportFor(cfgs[i])
		require.NoError(t, err)
		require.Equal(t, 32, tr.MaxIdleConnsPerHost)
		require.Equal(t, 90*time.Second, tr.ResponseHeaderTimeout)

		transports[i] = tr
	}

	hot, err := c.transportFor(cfgs[0])
	require.NoError(t, err)
	require.Same(t, transports[0], hot)

	_, extraCA := generateSelfSignedCert(t, "ca-extra")
	extraCfg := &ClientConfig{Scheme: "https", CA: extraCA}

	extraTr, err := c.transportFor(extraCfg)
	require.NoError(t, err)
	require.NotNil(t, extraTr)

	stillHot, err := c.transportFor(cfgs[0])
	require.NoError(t, err)
	require.Same(t, transports[0], stillHot)

	stillExtra, err := c.transportFor(extraCfg)
	require.NoError(t, err)
	require.Same(t, extraTr, stillExtra)

	recreated, err := c.transportFor(cfgs[1])
	require.NoError(t, err)
	require.NotSame(t, transports[1], recreated)
}

func TestDefaultClient_HeadPackageDoesNotFetchBlob(t *testing.T) {
	var blobRequests atomic.Int32

	regHandler := crregistry.New()
	wrapped := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/blobs/") {
			blobRequests.Add(1)
		}

		regHandler.ServeHTTP(w, r)
	})

	tlsCert, caPEM := generateSelfSignedCert(t, "registry-head")
	srv := httptest.NewUnstartedServer(wrapped)
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{tlsCert}}
	srv.StartTLS()
	t.Cleanup(srv.Close)

	host := strings.TrimPrefix(srv.URL, "https://")
	img, err := random.Image(2048, 1)
	require.NoError(t, err)

	ref, err := name.ParseReference(host + "/deckhouse/pkg:v1")
	require.NoError(t, err)
	require.NoError(t, v1remote.Write(ref, img, v1remote.WithTransport(&http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	})))

	h, err := img.Digest()
	require.NoError(t, err)

	layers, err := img.Layers()
	require.NoError(t, err)
	require.Len(t, layers, 1)

	wantSize, err := layers[0].Size()
	require.NoError(t, err)

	wantLayerDigest, err := layers[0].Digest()
	require.NoError(t, err)

	blobRequests.Store(0)

	c := &DefaultClient{}
	cfg := &ClientConfig{
		Repository: host + "/deckhouse",
		Scheme:     "https",
		CA:         caPEM,
	}

	gotSize, gotLayerDigest, err := c.HeadPackage(t.Context(), testLogger{}, cfg, h.String(), "pkg")
	require.NoError(t, err)
	require.Equal(t, wantSize, gotSize)
	require.Equal(t, wantLayerDigest.Hex, gotLayerDigest)
	require.Zero(t, blobRequests.Load(), "HeadPackage must not issue any HTTP requests to /blobs/")

	_, _, reader, err := c.GetPackage(t.Context(), testLogger{}, cfg, h.String(), "pkg")
	require.NoError(t, err)
	_, err = io.Copy(io.Discard, reader)
	require.NoError(t, err)
	require.NoError(t, reader.Close())
	require.Positive(t, blobRequests.Load())
}

func TestDefaultClient_RejectsNegativeLayerSize(t *testing.T) {
	const manifest = `{
		"schemaVersion": 2,
		"mediaType": "application/vnd.docker.distribution.manifest.v2+json",
		"config": {
			"mediaType": "application/vnd.docker.container.image.v1+json",
			"size": 2,
			"digest": "sha256:44136fa355b3678a1146ad16f7e8649e94fb4fc21fe77e8310c060f61caaff8a"
		},
		"layers": [
			{
				"mediaType": "application/vnd.docker.image.rootfs.diff.tar.gzip",
				"size": -1,
				"digest": "sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
			}
		]
	}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v2/":
			w.Header().Set("Docker-Distribution-Api-Version", "registry/2.0")
			w.WriteHeader(http.StatusOK)
		case strings.Contains(r.URL.Path, "/manifests/"):
			w.Header().Set("Content-Type", "application/vnd.docker.distribution.manifest.v2+json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(manifest))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	host := strings.TrimPrefix(srv.URL, "http://")
	c := &DefaultClient{}
	cfg := &ClientConfig{Repository: host + "/deckhouse", Scheme: "http"}

	digest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(manifest)))

	_, _, err := c.HeadPackage(t.Context(), testLogger{}, cfg, digest, "pkg")
	require.Error(t, err)
	require.Contains(t, err.Error(), "negative layer size")

	_, _, reader, err := c.GetPackage(t.Context(), testLogger{}, cfg, digest, "pkg")
	if reader != nil {
		_ = reader.Close()
	}

	require.Error(t, err)
	require.Contains(t, err.Error(), "negative layer size")
}
