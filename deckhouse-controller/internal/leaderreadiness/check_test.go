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

package leaderreadiness

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckEndpoints(t *testing.T) {
	ca := newCheckCA(t)
	for _, tc := range []struct {
		name, address, path string
		viaProxy            bool
	}{
		{name: "legacy", address: "leader.example.test:4222", path: "/readyz"},
		{name: "proxy", address: "leader.example.test:4204", path: "/controller/readyz", viaProxy: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var certificate *tls.Certificate
			if tc.viaProxy {
				certificate = ca.serverCertificate(t, RBACProxyServerName, false)
			}
			for _, status := range []int{http.StatusOK, http.StatusNoContent, http.StatusServiceUnavailable} {
				t.Run(http.StatusText(status), func(t *testing.T) {
					checker := newTestChecker(t, tc.viaProxy, ca.file)
					require.Equal(t, 3*time.Second, checker.client.Timeout)
					require.NotSame(t, http.DefaultClient, checker.client)
					server := checkServer(t, certificate, func(w http.ResponseWriter, request *http.Request) {
						assert.Equal(t, http.MethodGet, request.Method)
						assert.Equal(t, tc.path, request.URL.RequestURI())
						assert.Equal(t, tc.address, request.Host)
						assert.Equal(t, tc.viaProxy, request.TLS != nil)
						if request.TLS != nil {
							assert.Equal(t, RBACProxyServerName, request.TLS.ServerName)
						}
						assert.Empty(t, request.Header.Get("Authorization"))
						assert.Empty(t, request.Header.Get("Proxy-Authorization"))
						w.WriteHeader(status)
					})
					routeCheckTo(t, checker, server, tc.address)
					err := checker.Check(context.Background(), "leader.example.test")
					if status == http.StatusOK {
						require.NoError(t, err)
					} else {
						require.Error(t, err)
					}
				})
			}
		})
	}
}

func TestCheckRejectsUntrustedCertificates(t *testing.T) {
	ca := newCheckCA(t)
	for _, tc := range []struct {
		name, serverName   string
		unknownCA, expired bool
	}{
		{name: "wrong SAN", serverName: "other.example.test"},
		{name: "unknown CA", serverName: RBACProxyServerName, unknownCA: true},
		{name: "expired", serverName: RBACProxyServerName, expired: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			signer := ca
			if tc.unknownCA {
				signer = newCheckCA(t)
			}
			var requests atomic.Int32
			server := checkServer(t, signer.serverCertificate(t, tc.serverName, tc.expired), func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				w.WriteHeader(http.StatusOK)
			})
			checker := newTestChecker(t, true, ca.file)
			routeCheckTo(t, checker, server, "leader.example.test:4204")
			var verificationError *tls.CertificateVerificationError
			require.ErrorAs(t, checker.Check(context.Background(), "leader.example.test"), &verificationError)
			require.Zero(t, requests.Load())
		})
	}
}

func TestCheckDoesNotContactLeaderWithoutUsableCA(t *testing.T) {
	for _, name := range []string{"missing", "empty", "invalid"} {
		t.Run(name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "ca.crt")
			if name != "missing" {
				var data []byte
				if name == "invalid" {
					data = []byte("not a certificate")
				}
				require.NoError(t, os.WriteFile(file, data, 0600))
			}
			checker := New(true, "4222", file)
			server := checkServer(t, nil, func(http.ResponseWriter, *http.Request) {})
			dials := routeCheckTo(t, checker, server, "leader.example.test:4204")
			require.Error(t, checker.Check(context.Background(), "leader.example.test"))
			require.Zero(t, dials.Load(), "the leader must not be contacted without a trusted CA")
		})
	}
}

func TestCheckLoadsCAThatAppearsLater(t *testing.T) {
	ca := newCheckCA(t)
	file := filepath.Join(t.TempDir(), "ca.crt")
	checker := New(true, "4222", file)
	server := checkServer(t, ca.serverCertificate(t, RBACProxyServerName, false), func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	routeCheckTo(t, checker, server, "leader.example.test:4204")
	require.Error(t, checker.Check(context.Background(), "leader.example.test"))

	caPEM, err := os.ReadFile(ca.file)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(file, caPEM, 0600))
	require.NoError(t, checker.Check(context.Background(), "leader.example.test"))
}

func TestCheckRejectsRedirect(t *testing.T) {
	ca := newCheckCA(t)
	checker := newTestChecker(t, true, ca.file)
	var requests atomic.Int32
	server := checkServer(t, ca.serverCertificate(t, RBACProxyServerName, false), func(w http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		if request.URL.Path == "/controller/readyz" {
			http.Redirect(w, request, "/success", http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	routeCheckTo(t, checker, server, "leader.example.test:4204")
	require.Error(t, checker.Check(context.Background(), "leader.example.test"))
	require.EqualValues(t, 1, requests.Load(), "redirect target must not be requested")
}

func TestCheckRequestCancellation(t *testing.T) {
	checker := newTestChecker(t, false, "")
	started := make(chan struct{})
	server := checkServer(t, nil, func(_ http.ResponseWriter, request *http.Request) {
		close(started)
		<-request.Context().Done()
	})
	routeCheckTo(t, checker, server, "leader.example.test:4222")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- checker.Check(ctx, "leader.example.test") }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("leader request did not reach the server")
	}
	cancel()
	select {
	case err := <-result:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(5 * time.Second):
		t.Fatal("leader check ignored request cancellation")
	}
}

func TestCheckTimeout(t *testing.T) {
	checker := newTestChecker(t, false, "")
	checker.client.Timeout = 20 * time.Millisecond
	server := checkServer(t, nil, func(_ http.ResponseWriter, request *http.Request) {
		<-request.Context().Done()
	})
	routeCheckTo(t, checker, server, "leader.example.test:4222")
	require.ErrorIs(t, checker.Check(context.Background(), "leader.example.test"), context.DeadlineExceeded)
}

func TestCheckProxyDoesNotFallBackToHTTP(t *testing.T) {
	checker := newTestChecker(t, true, newCheckCA(t).file)
	var requests atomic.Int32
	server := checkServer(t, nil, func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusOK)
	})
	dials := routeCheckTo(t, checker, server, "leader.example.test:4204")
	require.Error(t, checker.Check(context.Background(), "leader.example.test"))
	require.EqualValues(t, 1, dials.Load())
	require.Zero(t, requests.Load(), "a TLS failure must not trigger a plain HTTP request")
}

func TestCheckRejectsEmptyLeader(t *testing.T) {
	checker := newTestChecker(t, false, "")
	checker.client.Transport = checkRoundTripper(func(*http.Request) (*http.Response, error) {
		t.Error("empty leader must not cause a request")
		return nil, errors.New("unexpected request")
	})
	require.Error(t, checker.Check(context.Background(), ""))
}

func TestCheckClosesResponseBody(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			checker := newTestChecker(t, false, "")
			body := &checkBody{}
			checker.client.Transport = checkRoundTripper(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: status, Body: body}, nil
			})
			_ = checker.Check(context.Background(), "leader.example.test")
			require.True(t, body.closed)
		})
	}
}

func newTestChecker(t *testing.T, viaProxy bool, caFile string) *Checker {
	t.Helper()
	return New(viaProxy, "4222", caFile)
}

func checkServer(t *testing.T, certificate *tls.Certificate, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	server := httptest.NewUnstartedServer(handler)
	if certificate != nil {
		server.TLS = &tls.Config{Certificates: []tls.Certificate{*certificate}, MinVersion: tls.VersionTLS12}
		server.StartTLS()
	} else {
		server.Start()
	}
	t.Cleanup(server.Close)
	return server
}

func routeCheckTo(t *testing.T, checker *Checker, server *httptest.Server, address string) *atomic.Int32 {
	t.Helper()
	transport, ok := checker.client.Transport.(*http.Transport)
	require.True(t, ok)
	require.NotSame(t, http.DefaultTransport, transport)
	require.Nil(t, transport.Proxy, "leader requests must bypass environment proxies")
	t.Cleanup(transport.CloseIdleConnections)
	var dials atomic.Int32
	transport.DialContext = func(ctx context.Context, network, target string) (net.Conn, error) {
		dials.Add(1)
		if target != address {
			t.Errorf("unexpected leader address: %s", target)
			return nil, fmt.Errorf("unexpected leader address: %s", target)
		}
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	return &dials
}

type checkCA struct {
	certificate *x509.Certificate
	key         *ecdsa.PrivateKey
	file        string
}

func newCheckCA(t *testing.T) *checkCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	certificate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, certificate, certificate, &key.PublicKey, key)
	require.NoError(t, err)
	certificate, err = x509.ParseCertificate(der)
	require.NoError(t, err)
	file := filepath.Join(t.TempDir(), "ca.crt")
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	require.NoError(t, os.WriteFile(file, caPEM, 0600))
	return &checkCA{certificate: certificate, key: key, file: file}
}

func (ca *checkCA) serverCertificate(t *testing.T, name string, expired bool) *tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	certificate := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		DNSNames:     []string{name},
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	if expired {
		certificate.NotAfter = time.Now().Add(-time.Minute)
	}
	der, err := x509.CreateCertificate(rand.Reader, certificate, ca.certificate, &key.PublicKey, ca.key)
	require.NoError(t, err)
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

type checkRoundTripper func(*http.Request) (*http.Response, error)

func (roundTrip checkRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	return roundTrip(request)
}

type checkBody struct{ closed bool }

func (*checkBody) Read([]byte) (int, error) { return 0, io.EOF }
func (body *checkBody) Close() error {
	body.closed = true
	return nil
}
