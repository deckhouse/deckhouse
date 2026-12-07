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

package registrydata

import (
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"

	libcon "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg"
	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-connection/pkg/ssh/clissh"
	dhlog "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/logger"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	registry_const "github.com/deckhouse/deckhouse/go_lib/registry/const"
	"github.com/deckhouse/deckhouse/go_lib/registry/helpers"

	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/client"
	"github.com/deckhouse/deckhouse/dhctl/pkg/util/image"
)

// mirrorThroughNode makes the cluster's own registry reachable from the machine dhctl runs on, by
// forwarding a local port to the store through the SSH connection that is already open.
//
// A cluster that manages its own registry has no address meaning anything outside it, and an
// air-gapped one has no reachable upstream to fall back on either. What makes the forward possible is
// that the store runs on the masters' host network, so it is dialable from any master — and dhctl is
// already connected to one, so this needs no new access, only a second channel.
//
// Three details decide whether it works, and all three hold already:
//
//   - the far end is the STORE's own address, from the object that reports it, and not the loopback
//     port a node's containerd pulls through: that one is the node's own proxy, whose authority never
//     leaves the node, so a tunnel there fails verification while looking like the right address;
//   - the store's certificate covers 127.0.0.1 (see the module's pki package), so verification
//     against the cluster's own CA succeeds on this end. Any free local port will do;
//   - the credentials are carried over already parsed, because a docker config is keyed by registry
//     host and the entry for the Service name does not match a rewritten `127.0.0.1:<port>` —
//     re-resolving would silently produce an anonymous pull and a 401 that reads as a permissions
//     problem.
//
// The listener outlives the call that opened it, because the next consumer of the same resolved
// registry — the lazy provider-plugin download, several steps later — would otherwise find its
// connection reset on a port that had gone. dhctl is short-lived, so it lives until the process exits.
//
// Returns ok=false where there is no SSH connection to work with (in-cluster callers, tests). The
// connection is asked for only once the store is known to be there.
func mirrorThroughNode(
	ctx context.Context,
	kubeCl *client.KubernetesClient,
	conf *image.RegistryConfig,
) (*image.RegistryConfig, string, bool, error) {
	if kubeCl == nil || conf == nil {
		return nil, "", false, nil
	}

	if !kubeCl.CanReachNodes() {
		return nil, "", false, nil
	}

	// Only the in-cluster mirror is worth rewriting. Any other address the cluster reports is one
	// somebody chose because it is reachable, and replacing it with a tunnel would be a downgrade.
	if !registry_const.IsInCluster(conf.GetRegistry()) {
		return nil, "", false, nil
	}

	// And only when the cluster keeps a store of its own, because that store is what is on the far end
	// of the tunnel. Without one there is nothing to forward to, and what the caller would get instead
	// of a DNS failure is a connection refused — the same dead end reached less clearly.
	store, held, err := readStoreAccess(ctx, kubeCl)
	if err != nil || !held {
		return nil, "", false, err
	}

	// Opened only now, when the store is what the caller needs: a command that reaches the API with a
	// kubeconfig must not wait on an SSH host it was given for anything else.
	sshCl, err := kubeCl.NodeSSHClient(ctx)
	if err != nil {
		return nil, "", false, fmt.Errorf("connect over SSH to reach the cluster store: %w", err)
	}
	if sshCl == nil {
		return nil, "", false, nil
	}

	localPort, err := tunnelTo(ctx, sshCl, store.address, store.port)
	if err != nil {
		return nil, "", false, err
	}

	local := net.JoinHostPort("127.0.0.1", fmt.Sprint(localPort))

	rewritten, err := image.NewRegistryConfig(
		schemeHTTPS,
		replaceAddress(conf.GetRegistry(), local),
		store.username,
		store.password,
		store.ca,
	)
	if err != nil {
		return nil, "", false, fmt.Errorf("point the registry config at the tunnel: %w", err)
	}

	// And a docker config for the address the tunnel answers on, because a docker config is keyed by
	// registry host: the cluster's own is written for `registry.d8-system.svc:5001`, and a consumer
	// looking up `127.0.0.1:<port>` in it finds nothing. That is not a silent fallback to anonymous
	// either: the consumer refuses outright with "docker config doesn't contain
	// 127.0.0.1:<port>/system/deckhouse registry credentials".
	dockerCfg, err := helpers.DockerCfgFromCreds(store.username, store.password, local)
	if err != nil {
		return nil, "", false, fmt.Errorf("build a docker config for the tunnel: %w", err)
	}

	dhlog.FromContext(ctx).DebugContext(ctx, fmt.Sprintf(
		"Reaching the cluster store at %s through %s", conf.GetRegistry(), rewritten.GetRegistry()))

	return rewritten, base64.StdEncoding.EncodeToString(dockerCfg), true, nil
}

// StoreThroughNode is the repository the cluster names by its in-cluster address, reached from outside
// the cluster at the store through the SSH connection to a master, with the store's authority and
// account. The path stays as it is given: the store serves the paths the cluster names, all but the
// Flant module source, which the caller maps to the store's name for it first
// (registry_const.StoreRepository).
//
// It is what an out-of-cluster caller has left on an air-gapped cluster, which names no upstream: a
// ModuleSource there points at the in-cluster address, as everything else does.
//
// Reports ok=false, as mirrorThroughNode does, for a repository at any other address, without an SSH
// connection, or on a cluster that keeps no store.
func StoreThroughNode(ctx context.Context, kubeCl *client.KubernetesClient, repository string) (*image.RegistryConfig, bool, error) {
	conf, err := image.NewRegistryConfig(schemeHTTPS, repository, "", "", "")
	if err != nil {
		return nil, false, err
	}

	through, _, ok, err := mirrorThroughNode(ctx, kubeCl, conf)
	return through, ok, err
}

// tunnels remembers the forward opened to each store address and port, so that every consumer of the
// same resolved registry reaches it at the same local port.
var tunnels = struct {
	sync.Mutex
	ports map[string]int
}{ports: map[string]int{}}

// tunnelTo opens a forward to the store, or returns the port of the one already open.
//
// The forward is deliberately not tied to the caller's context: see mirrorThroughNode. What it is tied
// to is the process, which for dhctl is one operation.
func tunnelTo(ctx context.Context, sshCl libcon.SSHClient, storeAddress string, storePort int) (int, error) {
	tunnels.Lock()
	defer tunnels.Unlock()

	key := net.JoinHostPort(storeAddress, strconv.Itoa(storePort))
	if port, already := tunnels.ports[key]; already {
		return port, nil
	}

	localPort, err := freeLocalPort()
	if err != nil {
		return 0, err
	}

	address := forwardSpec(isLegacySSH(sshCl), storeAddress, storePort, localPort)

	if err := sshCl.Tunnel(address).Up(context.WithoutCancel(ctx)); err != nil {
		return 0, fmt.Errorf("open a tunnel to the cluster store at %s: %w", address, err)
	}

	tunnels.ports[key] = localPort
	return localPort, nil
}

// isLegacySSH reports whether the client is the OpenSSH binary rather than Go SSH (--ssh-legacy-mode).
func isLegacySSH(sshCl libcon.SSHClient) bool {
	_, legacy := sshCl.(*clissh.Client)
	return legacy
}

// forwardSpec is the argument of Tunnel for a local forward to the store. The two backends read it in
// opposite orders: Go SSH takes "remote_host:remote_port:local_bind:local_port", while OpenSSH gets it
// as `-L local_bind:local_port:remote_host:remote_port` unchanged.
func forwardSpec(legacy bool, storeAddress string, storePort, localPort int) string {
	if legacy {
		return fmt.Sprintf("127.0.0.1:%d:%s:%d", localPort, storeAddress, storePort)
	}
	return fmt.Sprintf("%s:%d:127.0.0.1:%d", storeAddress, storePort, localPort)
}

// storeSecret is what the store publishes for anything that needs to read from it: where it answers,
// the authority to verify it by, and an account to do it as.
//
// One secret rather than three sources, and it is the store's own: what `deckhouse-registry` carries is
// the BOOTSTRAP registry's authority (`CN = registry-ca`, generated by the installer), while the store
// serves with its own (`CN = registry-storage-ca`). Trusting the first while talking to the second is
// how a tunnel that reaches exactly the right port still fails with "certificate signed by unknown
// authority". The accounts differ too: `ro` there, `registry-ro` here.
const storeSecretName = "registry-storage-access"

// schemeHTTPS is what the store serves, always: it presents a certificate, which is the whole reason
// the authority above has to be right.
const schemeHTTPS = "HTTPS"

// storeAccess is how to reach the cluster's own store from outside it.
type storeAccess struct {
	// address is a replica's, without a port.
	address string

	// port is where that replica serves. See servingPort.
	port int

	ca                 string
	username, password string
}

// readStoreAccess reads what the store publishes about itself.
//
// Reports held=false, without an error, for a cluster that keeps no store: an older registry module
// that has no such secret, or a cluster whose registry is somebody else's. Its caller then keeps the
// behaviour it had before, unchanged.
func readStoreAccess(ctx context.Context, kubeCl *client.KubernetesClient) (storeAccess, bool, error) {
	secret, err := kubeCl.CoreV1().
		Secrets(storeSecretNamespace).
		Get(ctx, storeSecretName, metav1.GetOptions{})

	switch {
	case err == nil:
	case apierrors.IsNotFound(err), meta.IsNoMatchError(err):
		return storeAccess{}, false, nil
	default:
		return storeAccess{}, false, fmt.Errorf("ask the cluster how to reach its store: %w", err)
	}

	access := storeAccess{
		address:  firstAddress(string(secret.Data["addresses"])),
		ca:       string(secret.Data["ca.crt"]),
		username: string(secret.Data["username"]),
		password: string(secret.Data["password"]),
	}

	// An address is the one part with no sensible default. The rest may legitimately be empty — a store
	// without authentication is a configuration, not a mistake — and an empty CA simply means the
	// system's own roots, which is what the verification will then say.
	if access.address == "" {
		return storeAccess{}, false, nil
	}
	access.port = servingPort(ctx, kubeCl, access.address)

	return access, true, nil
}

// registryStorageGVR is the object each replica of the store reports itself in.
var registryStorageGVR = schema.GroupVersionResource{
	Group: "deckhouse.io", Version: "v1alpha1", Resource: "registrystorages",
}

// registryStorageName is the name of that object, a singleton.
const registryStorageName = "registry"

// servingPort is the port the replica at address reported in RegistryStorage, and
// registry_const.StoragePort when it has not reported or the report cannot be read.
//
// The same rule the registry controller follows for the agents. During the update to the store's
// current ports a replica keeps the previous pod spec, and with it registry_const.LegacyStoragePort,
// until the module's storageupdate replaces it, which on an air-gapped cluster with one replica waits
// for the operator. A dhctl of the new version meets such a cluster and has to dial the port the
// replica is on. Once no replica on the previous pod spec can exist, the constant alone will do.
func servingPort(ctx context.Context, kubeCl *client.KubernetesClient, address string) int {
	object, err := kubeCl.Dynamic().Resource(registryStorageGVR).Get(ctx, registryStorageName, metav1.GetOptions{})
	if err != nil {
		return registry_const.StoragePort
	}
	replicas, _, _ := unstructured.NestedSlice(object.Object, "status", "replicas")
	return reportedPort(replicas, address)
}

// reportedPort picks the port out of the report whose host is address's, matched as IP addresses so
// that two spellings of one IPv6 address agree.
func reportedPort(replicas []interface{}, address string) int {
	want := hostKey(strings.TrimSuffix(strings.TrimPrefix(address, "["), "]"))
	for _, item := range replicas {
		replica, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		reported, _ := replica["address"].(string)
		host, port, err := net.SplitHostPort(reported)
		if err != nil || hostKey(host) != want {
			continue
		}
		if number, err := strconv.Atoi(port); err == nil && number > 0 && number <= 65535 {
			return number
		}
	}
	return registry_const.StoragePort
}

// hostKey is the form two spellings of one host compare equal in.
func hostKey(host string) string {
	if ip := net.ParseIP(host); ip != nil {
		return ip.String()
	}
	return strings.ToLower(host)
}

// storeSecretNamespace is where the module keeps it.
const storeSecretNamespace = "d8-system"

// firstAddress takes one replica out of the list the store publishes.
//
// Any of them will do: every replica serves the same content, and this is a read. The list is
// separated by whatever the module writes, so every plausible separator is accepted rather than one
// guessed at.
func firstAddress(addresses string) string {
	for _, candidate := range strings.FieldsFunc(addresses, func(r rune) bool {
		return r == ',' || r == ';' || r == '\n' || r == '\r' || r == '\t' || r == ' '
	}) {
		if candidate != "" {
			return candidate
		}
	}
	return ""
}

// replaceAddress swaps the host:port of a repository, keeping the path it holds the images under.
func replaceAddress(repository, address string) string {
	if _, path, found := strings.Cut(repository, "/"); found {
		return address + "/" + path
	}
	return address
}

// freeLocalPort asks the kernel for a port nobody is using, the same way the telemetry relay does.
func freeLocalPort() (int, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("find a free local port for the tunnel to the cluster store: %w", err)
	}
	defer listener.Close()

	return listener.Addr().(*net.TCPAddr).Port, nil
}
