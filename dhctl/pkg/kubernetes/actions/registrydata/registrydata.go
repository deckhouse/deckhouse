// Copyright 2026 Flant JSC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//	http://www.apache.org/licenses/LICENSE-2.0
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
	"errors"
	"fmt"
	"io"
	"strings"
	"syscall"
	"time"

	dhlog "fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/logger"
	"fox.flant.com/deckhouse/cluster-and-infrastructure/libs/lib-dhctl/pkg/retry"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	registry_const "github.com/deckhouse/deckhouse/go_lib/registry/const"
	"github.com/deckhouse/deckhouse/go_lib/registry/helpers"

	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/client"
	"github.com/deckhouse/deckhouse/dhctl/pkg/kubernetes/kubeerrors"
	"github.com/deckhouse/deckhouse/dhctl/pkg/util/image"
)

// GetRegistryDataPreferUpstream resolves the registry to pull images from. Out
// of the cluster (inCluster=false: manual dhctl over SSH, commander) it prefers
// the upstream registry from registry-config, which is reachable from anywhere,
// because the deckhouse-registry mirror (registry.d8-system.svc) only resolves
// inside the cluster. In the cluster (auto-converger, exporter) the mirror is
// the fast local path, so it is used directly. Falls back to the mirror when no
// upstream is configured (older clusters that expose the reachable registry in
// deckhouse-registry directly).
//
// Except on a cluster whose pull path the registry module manages: there `deckhouse-registry` names the
// in-cluster registry with no account and no authority, because on a node that address is the agent
// and the agent needs neither. This process is not on a node — the auto-converger runs in the pod
// network — so the upstream from the module's own configuration comes first here too, and the mirror
// is what is left when there is none.
func GetRegistryDataPreferUpstream(ctx context.Context, kubeCl *client.KubernetesClient, inCluster bool) (*image.RegistryConfig, string, error) {
	data, err := ResolveRegistryData(ctx, kubeCl, inCluster)
	if err != nil {
		return nil, "", err
	}
	return data.Config, data.DockerCfg, nil
}

// RegistryData is the registry GetRegistryDataPreferUpstream resolves, together with how it was
// reached.
type RegistryData struct {
	Config    *image.RegistryConfig
	DockerCfg string

	// ThroughStoreTunnel is set when Config is the cluster's own store reached through the SSH
	// connection (see mirrorThroughNode). It means more than an address: the cluster names no upstream,
	// so whatever the store does not hold, nothing this process can reach holds either. A pull that
	// fails there for a missing image is a question about the store, not about access, and the caller
	// says so in what it reports — the address alone, `127.0.0.1:<port>`, does not tell an operator
	// which registry that was.
	ThroughStoreTunnel bool
}

// ResolveRegistryData is GetRegistryDataPreferUpstream that also reports how the registry was
// reached.
func ResolveRegistryData(ctx context.Context, kubeCl *client.KubernetesClient, inCluster bool) (RegistryData, error) {
	if inCluster {
		if conf, dockerCfg, found, err := registryDataFromConfigResource(ctx, kubeCl); err != nil {
			return RegistryData{}, err
		} else if found {
			return RegistryData{Config: conf, DockerCfg: dockerCfg}, nil
		}
		if conf, dockerCfg, found, err := registryDataFromStore(ctx, kubeCl); err != nil {
			return RegistryData{}, err
		} else if found {
			return RegistryData{Config: conf, DockerCfg: dockerCfg}, nil
		}
		conf, dockerCfg, err := GetRegistryData(ctx, kubeCl)
		if err != nil {
			return RegistryData{}, err
		}
		return RegistryData{Config: conf, DockerCfg: dockerCfg}, nil
	}

	conf, dockerCfg, found, err := getUpstreamRegistryData(ctx, kubeCl)
	if err != nil {
		return RegistryData{}, err
	}
	if found {
		return RegistryData{Config: conf, DockerCfg: dockerCfg}, nil
	}

	// No upstream, which for an air-gapped cluster is not a gap in its configuration but the point of
	// it. What is left is the cluster's own store, reachable over the SSH connection that is already
	// open to the master — see mirrorThroughNode, which returns its own docker config as well as its own
	// address, because both the host a docker config is keyed by and the account it names are different
	// there.
	conf, dockerCfg, err = GetRegistryData(ctx, kubeCl)
	if err != nil {
		return RegistryData{}, err
	}

	if throughNode, throughNodeCfg, ok, err := mirrorThroughNode(ctx, kubeCl, conf); err != nil {
		return RegistryData{}, err
	} else if ok {
		return RegistryData{Config: throughNode, DockerCfg: throughNodeCfg, ThroughStoreTunnel: true}, nil
	}

	return RegistryData{Config: conf, DockerCfg: dockerCfg}, nil
}

var (
	d8RppSecretName      = "deckhouse-registry"
	d8RppSecretNamespace = "d8-system"
	registryConfigSecret = "registry-config"

	// registryConfigResourceName is the singleton the controller-based implementation resolves its
	// configuration into.
	registryConfigResourceName = "registry"
)

// sensitiveDataOmitted is returned for fields hidden because the caller cannot
// read the resource's sensitive subresource.
const sensitiveDataOmitted = "<omitted>"

// ErrRegistryDataTransient marks a retryable failure reading registry data from Kubernetes.
var ErrRegistryDataTransient = fmt.Errorf("registry data: transient error, may succeed on retry")

func isRegistryConfigConnectionError(err error) bool {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET) {
		return true
	}

	// kubectl proxy sends upstream transport errors as plain-text HTTP 500 responses.
	// client-go preserves that text in the status cause, but the original Go error is lost.
	cause, ok := apierrors.StatusCause(err, metav1.CauseTypeUnexpectedServerResponse)
	return ok && apierrors.IsInternalError(err) && (cause.Message == "EOF" ||
		cause.Message == "unexpected EOF" || strings.HasSuffix(cause.Message, "connection reset by peer"))
}

// registryDataFromConfigResource reads the upstream from the cluster's `RegistryConfig`, which is what
// the controller-based implementation resolves its configuration into and keeps current.
//
// `found` is false, without an error, in every case where this object cannot answer the question: no
// such resource (a cluster on the previous implementation, or one too old to have it), or a resource
// with no upstream at all — which is not a gap but the definition of an air-gapped cluster, and the
// caller then falls back to the store reached through the SSH connection.
func registryDataFromConfigResource(
	ctx context.Context,
	kubeCl *client.KubernetesClient,
) (*image.RegistryConfig, string, bool, error) {
	gvr := schema.GroupVersionResource{
		Group:    "deckhouse.io",
		Version:  "v1alpha1",
		Resource: "registryconfigs",
	}

	var object *unstructured.Unstructured
	// Five attempts and not the forty-five the secret gets, because this is a PREFERENCE and not a
	// requirement: what cannot be read quickly is not worth waiting for when two working fallbacks sit
	// below it. With the long loop, the absent-resource path adds its full wait to every call on a
	// cluster that simply has no such kind.
	err := retry.NewLoop("Get registry configuration from cluster", 5, 1*time.Second).
		BreakIf(apierrors.IsNotFound).
		BreakIf(meta.IsNoMatchError).
		BreakIf(apierrors.IsForbidden).
		RunContext(ctx, func() error {
			got, err := kubeCl.Dynamic().Resource(gvr).Get(ctx, registryConfigResourceName, metav1.GetOptions{})
			if err != nil {
				return err
			}
			object = got
			return nil
		})
	switch {
	case apierrors.IsNotFound(err), meta.IsNoMatchError(err), apierrors.IsForbidden(err):
		// No resource, or no such kind in this cluster at all: both mean "ask something else". So does a
		// caller not allowed to read it — an in-cluster one whose role predates this read gets the answer
		// it got before rather than none.
		return nil, "", false, nil
	case isRegistryConfigConnectionError(err):
		return nil, "", false, fmt.Errorf("%w: reading RegistryConfig %q: %w", ErrRegistryDataTransient, registryConfigResourceName, err)
	case err != nil:
		return nil, "", false, err
	}

	upstream, ok, err := unstructured.NestedMap(object.Object, "spec", "primary", "upstream")
	if err != nil {
		return nil, "", false, fmt.Errorf("read the upstream from RegistryConfig: %w", err)
	}
	if !ok {
		return nil, "", false, nil
	}

	host, _ := upstream["host"].(string)
	if host == "" {
		return nil, "", false, nil
	}
	path, _ := upstream["path"].(string)
	ca, _ := upstream["ca"].(string)

	scheme := "HTTPS"
	if declared, _ := upstream["scheme"].(string); declared != "" {
		scheme = strings.ToUpper(declared)
	}

	// The credentials as the resource carries them: a username and password pair, or the pre-encoded
	// form a user typed directly. Split rather than passed through, because what is built below encodes
	// the pair itself. When both are set, the pre-encoded form wins, as it does on the nodes and in
	// every other reader of the resource (v1alpha1.Auth.Encoded): dhctl reaches the registry the nodes
	// reach, with the account they use.
	var username, password string
	if auth, found := upstream["auth"].(map[string]interface{}); found {
		username, _ = auth["username"].(string)
		password, _ = auth["password"].(string)
		encoded, _ := auth["auth"].(string)
		if password == sensitiveDataOmitted || encoded == sensitiveDataOmitted {
			return nil, "", false, fmt.Errorf("RegistryConfig %q registry credentials are masked: grant the caller permission to read the registryconfigs/sensitive subresource", registryConfigResourceName)
		}

		if encoded != "" {
			decoded, err := base64.StdEncoding.DecodeString(encoded)
			if err != nil {
				return nil, "", false, fmt.Errorf("decode the upstream credentials: %w", err)
			}
			// Without the separator it is no credential at all, as for Auth.BasicCredentials.
			username, password = "", ""
			if user, pass, cut := strings.Cut(string(decoded), ":"); cut {
				username, password = user, pass
			}
		}
	}

	conf, err := image.NewRegistryConfig(scheme, joinHostPath(host, path), username, password, ca)
	if err != nil {
		return nil, "", false, fmt.Errorf("build registry config from RegistryConfig: %w", err)
	}

	dockerCfg, err := helpers.DockerCfgFromCreds(username, password, host)
	if err != nil {
		return nil, "", false, fmt.Errorf("build registry dockercfg from RegistryConfig: %w", err)
	}

	return conf, base64.StdEncoding.EncodeToString(dockerCfg), true, nil
}

// joinHostPath names a repository by its host and path the way the module itself does
// (Endpoint.Address in go_lib/registry/apis, a module dhctl does not depend on): `path` is what an
// operator typed, and `/`, `deckhouse/ee/` or no leading slash are all accepted there, while a bare
// concatenation turns them into `host/`, `hostdeckhouse/ee/` and the like.
func joinHostPath(host, path string) string {
	if path = strings.Trim(path, "/"); path == "" {
		return host
	}
	return host + "/" + path
}

// InClusterRegistry is what a process in the pod network reads the platform's registry through, when
// the registry module says: the upstream from its RegistryConfig, or, in an air-gapped cluster, the
// in-cluster store with the store's own authority and read-only account. `found` is false, without an
// error and without waiting, where neither applies — a cluster on the previous implementation — and
// the caller keeps what it had.
func InClusterRegistry(ctx context.Context, kubeCl *client.KubernetesClient) (*image.RegistryConfig, bool, error) {
	if conf, _, found, err := registryDataFromConfigResource(ctx, kubeCl); err != nil || found {
		return conf, found, err
	}
	conf, _, found, err := registryDataFromStore(ctx, kubeCl)
	return conf, found, err
}

// storeAccessSecret is where the registry module publishes how to read its in-cluster store: the
// store's certificate authority and a read-only account.
const storeAccessSecret = "registry-storage-access"

// registryDataFromStore is the in-cluster store, read the way the store expects: with its own
// authority and its read-only account.
//
// The case it exists for is an air-gapped cluster, where the module's configuration names no upstream.
// `deckhouse-registry` then names the store's address too, but with neither of the two things this
// process needs to read it: on a node that address is the agent, which needs no account, and the
// authority the secret carries is the one the installer generated, not the store's. Measured on such a
// cluster: the infrastructure converger failing on `x509: certificate signed by unknown authority`
// against `registry.d8-system.svc:5001`, every run.
//
// It dials the store under the Service's name at the port the replicas serve on
// (registry_const.StorageHost), not at the in-cluster address everything records
// (registry_const.Host). Both lead to the store now, but this one is also where the store was while
// the Service was headless and resolved to the masters' node addresses, where `:5001` is the node
// agent's, bound to each node's loopback, and refused this process in the pod network. The docker
// config is keyed by the same host, because a lazy pull looks the account up by the repository's.
//
// `found` is false, without an error, wherever the store cannot be read this way — no cache, a cluster
// on the previous implementation, or a role that predates this read — and the caller falls back to
// `deckhouse-registry` as before.
func registryDataFromStore(ctx context.Context, kubeCl *client.KubernetesClient) (*image.RegistryConfig, string, bool, error) {
	secret, err := kubeCl.CoreV1().Secrets(d8RppSecretNamespace).Get(ctx, storeAccessSecret, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		return nil, "", false, nil
	case apierrors.IsForbidden(err):
		// Said, because what follows is `deckhouse-registry`, and in an air-gapped cluster that ends in
		// an unknown-authority error against the store's address with nothing pointing back here.
		dhlog.FromContext(ctx).WarnContext(ctx, "the in-cluster registry's read-only access cannot be read; "+
			"falling back to deckhouse-registry, which cannot verify the store's certificate", "secret", storeAccessSecret, "error", err)
		return nil, "", false, nil
	case err != nil:
		return nil, "", false, fmt.Errorf("%w: reading %s: %w", ErrRegistryDataTransient, storeAccessSecret, err)
	}

	username, password := string(secret.Data["username"]), string(secret.Data["password"])
	ca := string(secret.Data["ca.crt"])
	if username == "" || password == "" || ca == "" {
		dhlog.FromContext(ctx).WarnContext(ctx, "the in-cluster registry's read-only access is incomplete; "+
			"falling back to deckhouse-registry, which cannot verify the store's certificate", "secret", storeAccessSecret)
		return nil, "", false, nil
	}

	conf, err := image.NewRegistryConfig(strings.ToUpper(registry_const.Scheme), registry_const.StorageHostWithPath,
		username, password, ca)
	if err != nil {
		return nil, "", false, fmt.Errorf("build registry config from %s: %w", storeAccessSecret, err)
	}
	dockerCfg, err := helpers.DockerCfgFromCreds(username, password, registry_const.StorageHost)
	if err != nil {
		return nil, "", false, fmt.Errorf("build registry dockercfg from %s: %w", storeAccessSecret, err)
	}
	return conf, base64.StdEncoding.EncodeToString(dockerCfg), true, nil
}

func GetRegistryData(ctx context.Context, kubeCl *client.KubernetesClient) (*image.RegistryConfig, string, error) {
	conf := &image.RegistryConfig{}
	var b64dc string

	loopParams := retry.NewEmptyParams(
		retry.WithName("Get registry data from cluster"),
		retry.WithAttempts(225),
		retry.WithWait(1*time.Second),
		retry.WithWhitelist(ErrRegistryDataTransient),
	)

	err := retry.NewLoopWithParams(loopParams).RunContext(ctx, func() error {
		secret, err := kubeCl.CoreV1().
			Secrets(d8RppSecretNamespace).
			Get(ctx, d8RppSecretName, metav1.GetOptions{})
		if err != nil {
			if kubeerrors.IsPermanentAuthError(ctx, err) {
				return err
			}
			return fmt.Errorf("%w: %w", ErrRegistryDataTransient, err)
		}

		if secret.Data[".dockerconfigjson"] != nil {
			b64dc = base64.StdEncoding.EncodeToString(secret.Data[".dockerconfigjson"])
			dc, err := image.ParseDockerConfig(secret.Data[".dockerconfigjson"])
			if err != nil {
				return err
			}
			registry := string(secret.Data["imagesRegistry"])
			scheme := strings.ToUpper(string(secret.Data["scheme"]))

			conf, err = image.RegistryConfigFromDockerConfig(dc, scheme, registry)
			if err != nil {
				return err
			}
		}
		if secret.Data["ca"] != nil {
			conf.SetCA(string(secret.Data["ca"]))
		}

		return nil
	})

	return conf, b64dc, err
}

// GetUpstreamRegistryData reads the upstream (externally reachable) registry from
// the RegistryConfig resource, or else the d8-system/registry-config secret. On clusters running an in-cluster
// registry (Direct/Proxy modes) the deckhouse-registry secret points at the
// in-cluster mirror (registry.d8-system.svc), which an out-of-cluster caller
// (the commander dhctl-server) cannot resolve; the upstream imagesRepo is the
// registry it must pull from. found is false when the secret is absent (older
// clusters without the registry module) or carries no imagesRepo (Local mode),
// so the caller can fall back to GetRegistryData.
func GetUpstreamRegistryData(ctx context.Context, kubeCl *client.KubernetesClient) (*image.RegistryConfig, bool, error) {
	conf, _, found, err := getUpstreamRegistryData(ctx, kubeCl)
	return conf, found, err
}

// getUpstreamRegistryData additionally builds the registryDockerCfg (base64
// docker config json) from the upstream credentials, so a caller that also
// needs the dockercfg for lazy image pulls does not fall back to the
// in-cluster mirror's credentials.
//
// The cluster's own configuration object is asked first, because on a cluster running the
// controller-based implementation it is the only source that is kept current — and the only one there
// is at all: `registry-config` is not rendered on such a cluster.
//
// `registry-config` is rendered from the PREVIOUS implementation's settings in `mc/deckhouse`, and on a
// migrated cluster nobody writes those any more — so it keeps describing whatever registry the cluster
// was migrated from. Stale registry data, preferred by the tooling, is worse than no data at all:
// absence falls back and works, staleness dials the wrong registry with the wrong account.
func getUpstreamRegistryData(ctx context.Context, kubeCl *client.KubernetesClient) (*image.RegistryConfig, string, bool, error) {
	if conf, dockerCfg, found, err := registryDataFromConfigResource(ctx, kubeCl); err != nil || found {
		return conf, dockerCfg, found, err
	}

	var secret *corev1.Secret
	err := retry.NewLoop("Get upstream registry data from cluster", 225, 1*time.Second).
		BreakIf(apierrors.IsNotFound).
		RunContext(ctx, func() error {
			got, err := kubeCl.CoreV1().
				Secrets(d8RppSecretNamespace).
				Get(ctx, registryConfigSecret, metav1.GetOptions{})
			if err != nil {
				return err
			}
			secret = got
			return nil
		})
	if apierrors.IsNotFound(err) {
		return nil, "", false, nil
	}
	if err != nil {
		return nil, "", false, err
	}

	imagesRepo := string(secret.Data["imagesRepo"])
	if imagesRepo == "" {
		return nil, "", false, nil
	}

	scheme := strings.ToUpper(string(secret.Data["scheme"]))
	if scheme == "" {
		scheme = "HTTPS"
	}
	username := string(secret.Data["username"])
	password := string(secret.Data["password"])
	conf, err := image.NewRegistryConfig(scheme, imagesRepo, username, password, string(secret.Data["ca"]))
	if err != nil {
		return nil, "", false, fmt.Errorf("build upstream registry config: %w", err)
	}

	address, _ := helpers.SplitAddressAndPath(imagesRepo)
	dockerCfg, err := helpers.DockerCfgFromCreds(username, password, address)
	if err != nil {
		return nil, "", false, fmt.Errorf("build upstream registry dockercfg: %w", err)
	}

	return conf, base64.StdEncoding.EncodeToString(dockerCfg), true, nil
}
