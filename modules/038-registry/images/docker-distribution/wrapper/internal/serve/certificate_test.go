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

package serve

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"io/fs"
	"log/slog"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// authority signs serving certificates the way the module's storage PKI does.
type authority struct {
	cert *x509.Certificate
	key  crypto.Signer
}

func newAuthority(t *testing.T, name string) authority {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(time.Now().UnixNano()),
		Subject:               pkix.Name{CommonName: name},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return authority{cert: cert, key: key}
}

// issue is a serving certificate for the addresses, with its key, both PEM-encoded.
func (a authority) issue(t *testing.T, addresses ...string) ([]byte, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: "registry-storage"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	for _, address := range addresses {
		template.IPAddresses = append(template.IPAddresses, net.ParseIP(address))
	}
	der, err := x509.CreateCertificate(rand.Reader, template, a.cert, &key.PublicKey, a.key)
	require.NoError(t, err)
	keyDER, err := x509.MarshalECPrivateKey(key)
	require.NoError(t, err)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
}

func quietLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// watching writes the pair and takes it as served, the way Run does before any listener loads it. What
// the watch serves is then exactly what the test wrote, and each check is one call to changed, with no
// goroutine to wait for and no window in which nothing happening counts as a pass.
func watching(t *testing.T, self string, cert, key []byte) (string, string, *certificateWatch) {
	t.Helper()
	dir := t.TempDir()
	certPath, keyPath := filepath.Join(dir, "registry.crt"), filepath.Join(dir, "registry.key")
	writePair(t, certPath, keyPath, cert, key)

	watch, err := newCertificateWatch(certPath, keyPath, self, quietLog())
	require.NoError(t, err)
	return certPath, keyPath, watch
}

// writePair writes a whole pair, the certificate first.
func writePair(t *testing.T, certPath, keyPath string, cert, key []byte) {
	t.Helper()
	require.NoError(t, os.WriteFile(certPath, cert, 0o600))
	require.NoError(t, os.WriteFile(keyPath, key, 0o600))
}

// TestTheReplicaTheCertificateMissedRestarts: the replica on the master that joined last started before
// the certificate naming that master did, and went on serving one valid for the others only. Once the
// lease went to it nobody could replicate from it. A reissued pair is noticed — and a half-written one
// is not, because restarting onto it would leave the listener serving nothing.
func TestTheReplicaTheCertificateMissedRestarts(t *testing.T) {
	ca := newAuthority(t, "registry-storage-ca")
	cert, key := ca.issue(t, "127.0.0.1", "10.12.0.148", "10.12.3.12")
	certPath, keyPath, watch := watching(t, "10.12.2.36", cert, key)

	reissued, reissuedKey := ca.issue(t, "127.0.0.1", "10.12.0.148", "10.12.2.36", "10.12.3.12")
	require.NoError(t, os.WriteFile(certPath, reissued, 0o600))
	assert.False(t, watch.changed(), "the certificate alone, before its key, is not a pair")

	require.NoError(t, os.WriteFile(keyPath, reissuedKey, 0o600))
	assert.True(t, watch.changed(), "a reissued certificate was not noticed")
}

// TestAReplicaTheCertificateCoversKeepsServing: every replica restarting for a master that joined took
// the leader down for a few seconds — every pull in an air-gapped cluster failing for those seconds.
// The others are covered by what they serve, under the same authority, and do not need the new one.
func TestAReplicaTheCertificateCoversKeepsServing(t *testing.T) {
	ca := newAuthority(t, "registry-storage-ca")
	cert, key := ca.issue(t, "127.0.0.1", "10.12.0.148", "10.12.3.12")
	certPath, keyPath, watch := watching(t, "10.12.0.148", cert, key)

	reissued, reissuedKey := ca.issue(t, "127.0.0.1", "10.12.0.148", "10.12.2.36", "10.12.3.12")
	writePair(t, certPath, keyPath, reissued, reissuedKey)
	assert.False(t, watch.changed())

	// Keeping serving does not end the watch: a pair from another authority after it still restarts.
	other, otherKey := newAuthority(t, "registry-storage-ca").issue(t, "127.0.0.1", "10.12.0.148")
	writePair(t, certPath, keyPath, other, otherKey)
	assert.True(t, watch.changed(), "a later reissue was not noticed")
}

// TestACoveredReplicaDecidesByTheCertificateItServes: what a replica has to restart for depends on what
// it serves, not on the pair it looked at last. Here the pair in between does not name this replica —
// it never served that one, so it went on serving — and the next names it again. Compared with the pair
// seen last, that would look like the reissue this replica was missing, and the leader would go down
// for a few seconds for nothing.
func TestACoveredReplicaDecidesByTheCertificateItServes(t *testing.T) {
	ca := newAuthority(t, "registry-storage-ca")
	cert, key := ca.issue(t, "127.0.0.1", "10.12.0.148", "10.12.3.12")
	certPath, keyPath, watch := watching(t, "10.12.0.148", cert, key)

	without, withoutKey := ca.issue(t, "127.0.0.1", "10.12.3.12")
	writePair(t, certPath, keyPath, without, withoutKey)
	assert.False(t, watch.changed(), "what is served still covers this replica")

	named, namedKey := ca.issue(t, "127.0.0.1", "10.12.0.148", "10.12.2.36", "10.12.3.12")
	writePair(t, certPath, keyPath, named, namedKey)
	assert.False(t, watch.changed(), "decided against the pair seen last, not the one served")
}

// TestAnotherAuthorityAlwaysRestarts: clients verify against the authority, so a certificate from a new
// one is what every replica has to serve.
func TestAnotherAuthorityAlwaysRestarts(t *testing.T) {
	cert, key := newAuthority(t, "registry-storage-ca").issue(t, "127.0.0.1", "10.12.0.148")
	certPath, keyPath, watch := watching(t, "10.12.0.148", cert, key)

	reissued, reissuedKey := newAuthority(t, "registry-storage-ca").issue(t, "127.0.0.1", "10.12.0.148")
	writePair(t, certPath, keyPath, reissued, reissuedKey)
	assert.True(t, watch.changed())
}

// TestTheWatchRestartsOnTheTicker: the loop Run starts restarts the registry once a check says so, once,
// and stops. The bound is for a starved scheduler, not for noticing the change: the pair served was read
// before the loop started, so the first tick decides.
func TestTheWatchRestartsOnTheTicker(t *testing.T) {
	cert, key := newAuthority(t, "registry-storage-ca").issue(t, "127.0.0.1")
	certPath, keyPath, watch := watching(t, "127.0.0.1", cert, key)

	reissued, reissuedKey := newAuthority(t, "registry-storage-ca").issue(t, "127.0.0.1")
	writePair(t, certPath, keyPath, reissued, reissuedKey)

	restarts, stopped := make(chan struct{}, 2), make(chan struct{})
	go func() {
		defer close(stopped)
		watch.run(t.Context(), time.Millisecond, func() { restarts <- struct{}{} })
	}()
	select {
	case <-stopped:
	case <-time.After(time.Minute):
		t.Fatal("the watch did not restart the registry")
	}
	assert.Len(t, restarts, 1)
}

// TestTheWatchStopsWithItsContext: the loop ends with Run's context and asks for no restart on the way
// out. Nothing on disk changes, so no check can say to restart whenever the ticks fall.
func TestTheWatchStopsWithItsContext(t *testing.T) {
	cert, key := newAuthority(t, "registry-storage-ca").issue(t, "127.0.0.1")
	_, _, watch := watching(t, "127.0.0.1", cert, key)

	ctx, cancel := context.WithCancel(t.Context())
	restarts, stopped := make(chan struct{}, 1), make(chan struct{})
	go func() {
		defer close(stopped)
		watch.run(ctx, time.Millisecond, func() { restarts <- struct{}{} })
	}()
	cancel()
	select {
	case <-stopped:
	case <-time.After(time.Minute):
		t.Fatal("the watch went on after its context ended")
	}
	assert.Empty(t, restarts)
}

// TestAnUnreadablePairIsNotWatched: a pair that cannot be read is not taken as served, so Run serves on
// without a watch, as it did before there was one. A certificate without its key is no pair either.
func TestAnUnreadablePairIsNotWatched(t *testing.T) {
	dir := t.TempDir()
	certPath, keyPath := filepath.Join(dir, "registry.crt"), filepath.Join(dir, "registry.key")

	_, err := newCertificateWatch(certPath, keyPath, "127.0.0.1", quietLog())
	assert.ErrorIs(t, err, fs.ErrNotExist, "neither file exists")

	cert, _ := newAuthority(t, "registry-storage-ca").issue(t, "127.0.0.1")
	require.NoError(t, os.WriteFile(certPath, cert, 0o600))
	_, err = newCertificateWatch(certPath, keyPath, "127.0.0.1", quietLog())
	assert.ErrorIs(t, err, fs.ErrNotExist, "the certificate is there and its key is not")
}

// TestAnUnreadablePairIsNoChange: a check that cannot read the pair decides nothing and remembers
// nothing, so the pair that comes after it is still noticed.
func TestAnUnreadablePairIsNoChange(t *testing.T) {
	cert, key := newAuthority(t, "registry-storage-ca").issue(t, "127.0.0.1")
	certPath, keyPath, watch := watching(t, "127.0.0.1", cert, key)

	require.NoError(t, os.Remove(keyPath))
	assert.False(t, watch.changed(), "a pair without its key")

	reissued, reissuedKey := newAuthority(t, "registry-storage-ca").issue(t, "127.0.0.1")
	writePair(t, certPath, keyPath, reissued, reissuedKey)
	assert.True(t, watch.changed(), "the pair after it was not noticed")
}

// TestWhatCannotBeToldRestarts: an address that is not a replica's own says nothing about what it
// serves, and restarting is never wrong, only sometimes unnecessary.
func TestWhatCannotBeToldRestarts(t *testing.T) {
	ca := newAuthority(t, "registry-storage-ca")
	served, _ := ca.issue(t, "127.0.0.1", "10.12.0.148")
	reissued, _ := ca.issue(t, "127.0.0.1", "10.12.0.148", "10.12.2.36")

	assert.True(t, needsReissued(served, reissued, ""))
	assert.True(t, needsReissued(served, reissued, "0.0.0.0"))
	assert.True(t, needsReissued(served, reissued, "registry.d8-system.svc"))
	assert.True(t, needsReissued([]byte("not a certificate"), reissued, "10.12.0.148"))
	assert.False(t, needsReissued(served, reissued, "10.12.0.148"))
}

// TestAnUnchangedCertificateIsLeftAlone: nothing restarts while the files stay as they were.
func TestAnUnchangedCertificateIsLeftAlone(t *testing.T) {
	cert, key := newAuthority(t, "registry-storage-ca").issue(t, "127.0.0.1")
	_, _, watch := watching(t, "127.0.0.1", cert, key)
	assert.False(t, watch.changed())
}
