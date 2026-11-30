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
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	registryv1alpha1 "github.com/deckhouse/deckhouse/go_lib/registry/apis/deckhouse.io/v1alpha1"
)

// cyclic serves an endless stream from a fixed random buffer, so that producing the blob
// costs nothing next to moving it.
type cyclic struct {
	data []byte
	at   int
}

func (c *cyclic) Read(p []byte) (int, error) {
	n := copy(p, c.data[c.at:])
	c.at = (c.at + n) % len(c.data)
	return n, nil
}

func randomBuffer(b *testing.B) []byte {
	buf := make([]byte, 1<<20)
	if _, err := rand.Read(buf); err != nil {
		b.Fatal(err)
	}
	return buf
}

// blobRegistry stands in for DVCR: TLS, HTTP/2 when asked for, answering any blob request
// with `size` bytes of incompressible data.
func blobRegistry(b *testing.B, h2 bool, size int64) *httptest.Server {
	buf := randomBuffer(b)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/" {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
		w.Header().Set("Content-Type", "application/octet-stream")
		w.WriteHeader(http.StatusOK)
		// io.CopyN, as distribution's http.ServeContent does for a file.
		_, _ = io.CopyN(w, &cyclic{data: buf}, size)
	}))
	server.EnableHTTP2 = h2
	server.StartTLS()
	b.Cleanup(server.Close)
	return server
}

func certPEM(server *httptest.Server) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
}

// runtimeClient is what containerd builds for a host with a `ca`: HTTP/1.1 only, because a
// custom TLS configuration without ForceAttemptHTTP2 never negotiates h2.
func runtimeClient(server *httptest.Server) *http.Client {
	pool := x509.NewCertPool()
	pool.AddCert(server.Certificate())
	return &http.Client{Transport: &http.Transport{
		TLSClientConfig:     &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
		MaxIdleConns:        10,
		IdleConnTimeout:     30 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second,
	}}
}

func fetchBlob(b *testing.B, client *http.Client, url string, want int64) {
	response, err := client.Get(url)
	if err != nil {
		b.Error(err)
		return
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		b.Errorf("status %s", response.Status)
		return
	}
	got, err := io.Copy(io.Discard, response.Body)
	if err != nil || got != want {
		b.Errorf("read %d of %d: %v", got, want, err)
	}
}

const benchDigest = "sha256:0000000000000000000000000000000000000000000000000000000000000000"

// BenchmarkRelayThroughput measures one blob pulled the way containerd pulls it, straight
// from the registry and through the agent, with `streams` layers in flight at once.
func BenchmarkRelayThroughput(b *testing.B) {
	const total = 512 << 20

	for _, streams := range []int{1, 3} {
		for _, path := range []string{"direct", "agent-upstream-h1", "agent-upstream-h2"} {
			b.Run(fmt.Sprintf("%s/streams=%d", path, streams), func(b *testing.B) {
				each := int64(total / streams)
				upstream := blobRegistry(b, path == "agent-upstream-h2", each)

				var url string
				var client *http.Client
				switch path {
				case "direct":
					client = runtimeClient(upstream)
					url = upstream.URL + "/v2/dvcr/blobs/" + benchDigest
				default:
					agent := newServer(&registryv1alpha1.RegistryNodeSpec{
						AdditionalRoutes: []registryv1alpha1.Route{{
							Match: "dvcr.test",
							Endpoint: registryv1alpha1.Endpoint{
								Host: upstream.Listener.Addr().String(),
								CA:   certPEM(upstream),
							},
						}},
					})
					agent.IdleTimeout = time.Minute
					front := httptest.NewUnstartedServer(agent.Handler())
					front.StartTLS()
					b.Cleanup(front.Close)
					client = runtimeClient(front)
					url = front.URL + "/v2/dvcr/blobs/" + benchDigest + "?ns=dvcr.test"
				}

				b.SetBytes(each * int64(streams))
				b.ResetTimer()
				for range b.N {
					var wg sync.WaitGroup
					for range streams {
						wg.Go(func() { fetchBlob(b, client, url, each) })
					}
					wg.Wait()
				}
			})
		}
	}
}
