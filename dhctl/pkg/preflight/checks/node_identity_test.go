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
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

	preflight "github.com/deckhouse/deckhouse/dhctl/pkg/preflight"
)

// hostKeyLine is a public host key file as sshd writes it. Generated at test time: the key is
// parsed, and only its fingerprint is used.
func hostKeyLine(t *testing.T, comment string) string {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	key, err := ssh.NewPublicKey(pub)
	require.NoError(t, err)
	line := string(ssh.MarshalAuthorizedKey(key))
	return line[:len(line)-1] + " " + comment + "\n"
}

func identityOf(t *testing.T, node *fakeNode) (string, error) {
	t.Helper()
	return NodeHostKeysIdentity(FixedNodeInterface(node))(context.Background())
}

func TestNodeHostKeysIdentity(t *testing.T) {
	const readEd25519 = "cat /etc/ssh/ssh_host_ed25519_key.pub"
	key := hostKeyLine(t, "root@master-0")

	id, err := identityOf(t, newFakeNode().on(readEd25519).prints(key))
	require.NoError(t, err)
	require.Regexp(t, regexp.MustCompile(`^[0-9a-f]{32}$`), id, "the identity goes into a cache key")

	t.Run("the same keys under another comment are the same machine", func(t *testing.T) {
		renamed := key[:len(key)-len("root@master-0\n")] + "root@renamed\n"
		got, err := identityOf(t, newFakeNode().on(readEd25519).prints(renamed))
		require.NoError(t, err)
		require.Equal(t, id, got)
	})

	t.Run("another key is another machine", func(t *testing.T) {
		got, err := identityOf(t, newFakeNode().on(readEd25519).prints(hostKeyLine(t, "root@master-0")))
		require.NoError(t, err)
		require.NotEqual(t, id, got)
	})

	t.Run("a key added to the machine changes it", func(t *testing.T) {
		got, err := identityOf(t, newFakeNode().
			on(readEd25519).prints(key).
			on("cat /etc/ssh/ssh_host_rsa_key.pub").prints(hostKeyLine(t, "root@master-0")))
		require.NoError(t, err)
		require.NotEqual(t, id, got)
	})

	t.Run("no readable key, no identity", func(t *testing.T) {
		_, err := identityOf(t, newFakeNode().on(readEd25519).prints("not a key"))
		require.ErrorContains(t, err, "no SSH host key could be read")
	})

	t.Run("no connection, no identity", func(t *testing.T) {
		gone := errors.New("the SSH connection to the node is no longer usable")
		_, err := NodeHostKeysIdentity(func(context.Context) (nodeCommandRunner, error) { return nil, gone })(context.Background())
		require.ErrorIs(t, err, gone)
	})
}

// TestTheChecksABootstrapBreaksAreRememberedPerMachine pins the four checks the first run of a
// bootstrap makes fail on its own node. A check added here is one whose pass on a machine stays
// true for as long as nobody but dhctl touches it.
func TestTheChecksABootstrapBreaksAreRememberedPerMachine(t *testing.T) {
	node := FixedNodeInterface(newFakeNode())
	for _, check := range []preflight.Check{
		Ports(nil, nil),
		NodeLeftovers(node),
		StaticFreeDiskSpace(node),
		HostNetworkCIDRIntersection(nil, node),
	} {
		require.True(t, check.CacheableOnNode, "%s must be remembered per machine", check.Name)
		require.False(t, check.Cacheable, "%s looks at a node, it is not a function of the configuration", check.Name)
	}
}
