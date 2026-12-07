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
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"log/slog"
	"net"
	"os"
	"time"
)

// ErrCertificateChanged ends Run when the serving certificate on disk is not the one being served.
//
// The process exits on it and the kubelet starts it again, which is how the new certificate gets
// served: distribution reads its certificate once, at start, and has no way to take another.
//
// What reissues it is a master joining. The certificate names every master's address, because a
// follower replicates from the leader by that address — and the replica on the master that joined
// last starts before the certificate naming it does. It kept serving one valid for the other masters
// only, and when the lease went to it, nobody could replicate from it:
// `x509: certificate is valid for 127.0.0.1, 10.12.0.148, 10.12.3.12, not 10.12.2.36`. Only that
// replica restarts; see needsReissued.
var ErrCertificateChanged = errors.New("the serving certificate changed on disk")

// certificateEvery is how often the certificate files are compared with what is served. A Secret
// mount is updated within the kubelet's sync period, so checking much more often buys nothing.
const certificateEvery = 30 * time.Second

// certificateWatch tells when the certificate and key on disk differ from what is served, form a pair
// that loads — never a half-written one, which would trade a certificate missing one address for a
// listener that serves nothing — and are a pair this replica needs: see needsReissued.
//
// Split into a snapshot, one check and the loop around it, because the snapshot is the part whose
// moment matters. It used to be read inside the watching goroutine, so it landed whenever that
// goroutine got to run: after the listeners had loaded the pair, and possibly after the kubelet had
// swapped the Secret under them. The watch then took the new pair for the served one and never asked
// for the restart it exists for, and a replica on the master that had just joined — the moment of the
// reissue, see ErrCertificateChanged — went on serving a certificate without its own address. The
// tests of this file failed at random under load for the same reason: they wrote the new pair right
// after starting the goroutine, and nothing ordered its first read before their writes. They now
// check through changed, with nothing to wait for.
type certificateWatch struct {
	certPath, keyPath string

	// self is the address this replica is reached at, the host of its listener.
	self string

	// servedCert is the certificate as it was before the listeners loaded it, taken for the one they
	// serve: every decision is taken against it. The served key is not kept, because no decision reads
	// it: which addresses a replica covers, and under which authority, is the certificate's alone.
	servedCert []byte

	// seenCert and seenKey are the last pair that loaded, which is what a check compares the disk with
	// to tell whether there is anything new to decide about. Not what a decision compares with: see
	// changed.
	seenCert, seenKey []byte

	log *slog.Logger
}

// newCertificateWatch takes the pair on disk as the one being served.
//
// It has to be called before the FIRST load of the pair in the process: the write endpoint's
// listener (writeTLS) and distribution's own (ListenAndServe, the only place it reads the files;
// NewRegistry does not). That ordering is what makes the snapshot safe either way the kubelet's swap
// falls. A pair reissued after the snapshot and before a load shows up on the first check: when the
// replica needs it, that is the restart it needs, and otherwise it is at most one restart more than
// strictly necessary — never a loop, because the restarted process takes a fresh snapshot. A snapshot
// taken after a load could instead be of the new pair while the listener serves the old one, and then
// nothing would ever restart it.
//
// A pair it cannot read is returned as an error, and Run serves on without a watch, which is what it
// did before there was one.
func newCertificateWatch(certPath, keyPath, self string, log *slog.Logger) (*certificateWatch, error) {
	cert, key, err := readPair(certPath, keyPath)
	if err != nil {
		return nil, err
	}
	return &certificateWatch{
		certPath:   certPath,
		keyPath:    keyPath,
		self:       self,
		servedCert: cert,
		seenCert:   cert,
		seenKey:    key,
		log:        log,
	}, nil
}

// readPair reads the certificate and the key, each as it is at the moment it is read.
//
// Two reads, so a pair caught in the middle of a swap can be half old and half new. That is never
// acted on: a check acts only on a pair that loads, and the snapshot's key decides nothing.
func readPair(certPath, keyPath string) ([]byte, []byte, error) {
	cert, err := os.ReadFile(certPath)
	if err != nil {
		return nil, nil, err
	}
	key, err := os.ReadFile(keyPath)
	return cert, key, err
}

// changed checks the pair on disk once and reports whether the registry has to restart to serve it.
//
// A pair it cannot read, the pair it saw last, or one that does not load — the certificate written
// before its key — is not a change: it says no and remembers nothing, so the next check looks again.
// A pair that loads is remembered as seen, so a replica that keeps serving says so once per reissue
// and not on every check after it.
//
// The decision itself is taken against the served certificate, not the one seen last: what this
// replica has to serve depends on what it serves, and a pair it looked at and did not restart for is
// not what its clients get.
func (w *certificateWatch) changed() bool {
	cert, key, err := readPair(w.certPath, w.keyPath)
	if err != nil || (bytes.Equal(cert, w.seenCert) && bytes.Equal(key, w.seenKey)) {
		return false
	}
	if _, err := tls.X509KeyPair(cert, key); err != nil {
		return false
	}
	w.seenCert, w.seenKey = cert, key

	if !needsReissued(w.servedCert, cert, w.self) {
		w.log.Info("the serving certificate was reissued for another replica's address; "+
			"the one served here still covers this replica, so it keeps serving", "address", w.self)
		return false
	}

	w.log.Info("the serving certificate was reissued, so the registry restarts to serve it", "address", w.self)
	return true
}

// run checks the pair every interval until a check says to restart, then calls restart once and
// returns. It also returns when ctx is done, without calling it.
func (w *certificateWatch) run(ctx context.Context, every time.Duration, restart func()) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		if w.changed() {
			restart()
			return
		}
	}
}

// needsReissued reports whether a replica serving served has to restart to serve reissued.
//
// The certificate names every master's address, so it is reissued whenever a master joins — and every
// replica then restarting for it took the leader down for a few seconds each time, which in an
// air-gapped cluster is every pull on every node failing for those seconds. Only the replica the old
// certificate does not cover needs the new one: the master that just joined. A replica the old one
// covers, under the same authority, goes on serving exactly what its clients already verify.
//
// Anything it cannot tell — an address that is not this replica's own, a certificate it cannot read, a
// different authority — restarts, which is never wrong, only sometimes unnecessary.
func needsReissued(served, reissued []byte, self string) bool {
	if self == "" || net.ParseIP(self) == nil || net.ParseIP(self).IsUnspecified() {
		return true
	}
	old, errOld := leafOf(served)
	fresh, errFresh := leafOf(reissued)
	if errOld != nil || errFresh != nil {
		return true
	}
	if !bytes.Equal(old.RawIssuer, fresh.RawIssuer) || !bytes.Equal(old.AuthorityKeyId, fresh.AuthorityKeyId) {
		return true
	}
	return old.VerifyHostname(self) != nil
}

// leafOf is the first certificate of a PEM bundle.
func leafOf(bundle []byte) (*x509.Certificate, error) {
	block, _ := pem.Decode(bundle)
	if block == nil {
		return nil, errors.New("no PEM block")
	}
	return x509.ParseCertificate(block.Bytes)
}
