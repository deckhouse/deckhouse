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

package checks

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strings"

	"golang.org/x/crypto/ssh"

	preflight "github.com/deckhouse/deckhouse/dhctl/pkg/preflight"
)

// hostKeyPaths are the public host keys sshd generates on first start, one per key type.
var hostKeyPaths = []string{
	"/etc/ssh/ssh_host_ed25519_key.pub",
	"/etc/ssh/ssh_host_ecdsa_key.pub",
	"/etc/ssh/ssh_host_rsa_key.pub",
}

// NodeHostKeysIdentity names the machine by its SSH host keys, for the checks whose pass is
// remembered per machine (preflight.Check.CacheableOnNode).
//
// The address does not name a machine: the node can be reinstalled or replaced behind it between
// two runs, and a pass remembered for the address would be about a machine that is gone. The host
// keys are generated when the system is installed and live as long as it does, so a reinstalled or
// different machine has other ones. Machines cloned from one template without regenerating the
// keys share them, and are one machine here.
//
// Read from the files rather than taken from the SSH handshake: lib-connection does not check host
// keys and does not keep them. Through a bastion the files are still the node's own.
//
// The fingerprints of every key found are hashed together, so the name is a valid cache key and
// does not depend on which key type the client negotiated. A comment changed after a hostname
// change does not change it either: only the keys are hashed.
func NodeHostKeysIdentity(nodeInterface NodeInterfaceFunc) preflight.NodeIdentityFunc {
	return func(ctx context.Context) (string, error) {
		node, err := nodeInterface(ctx)
		if err != nil {
			return "", err
		}

		var fingerprints []string
		for _, path := range hostKeyPaths {
			out := commandOutput(ctx, node, "cat", path)
			if out == "" {
				continue
			}
			key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(out))
			if err != nil {
				continue
			}
			fingerprints = append(fingerprints, ssh.FingerprintSHA256(key))
		}
		if len(fingerprints) == 0 {
			return "", errors.New("no SSH host key could be read from " + strings.Join(hostKeyPaths, ", "))
		}

		slices.Sort(fingerprints)
		sum := sha256.Sum256([]byte(strings.Join(fingerprints, "\n")))
		return hex.EncodeToString(sum[:16]), nil
	}
}
