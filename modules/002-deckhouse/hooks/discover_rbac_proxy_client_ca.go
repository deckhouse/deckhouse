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

package hooks

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"strings"

	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/sdk"
	"github.com/flant/shell-operator/pkg/kube_events_manager/types"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	sdkobjectpatch "github.com/deckhouse/module-sdk/pkg/object-patch"
)

const (
	kubeAPIServerClientCABinding   = "kube_apiserver_client_ca"
	deckhouseRBACProxyClientCAPath = "deckhouse.internal.rbacProxyClientCA"
)

// Prometheus is a client of the RBAC proxy when it scrapes controller metrics over HTTPS.
//
//	Prometheus --HTTPS + bearer token--> [Deckhouse Pod: RBAC proxy -> controller /metrics]
//
// For clients that present a certificate, this hook supplies the CA the proxy uses to verify it.
// The hook watches client-ca-file in the kube-system/extension-apiserver-authentication ConfigMap.
//   - A valid bundle is passed to the proxy through Helm values.
//   - A missing or invalid bundle disables certificate login. Bearer tokens and probes still work.
var _ = sdk.RegisterFunc(&go_hook.HookConfig{
	OnBeforeHelm: &go_hook.OrderedConfig{Order: 10},
	Queue:        "/modules/deckhouse/discover-rbac-proxy-client-ca",
	Kubernetes: []go_hook.KubernetesConfig{
		{
			Name:       kubeAPIServerClientCABinding,
			ApiVersion: "v1",
			Kind:       "ConfigMap",
			NameSelector: &types.NameSelector{
				MatchNames: []string{"extension-apiserver-authentication"},
			},
			NamespaceSelector: &types.NamespaceSelector{
				NameSelector: &types.NameSelector{MatchNames: []string{"kube-system"}},
			},
			FilterFunc: filterKubernetesClientCA,
		},
	},
}, discoverDeckhouseRBACProxyClientCA)

func filterKubernetesClientCA(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	// Some API servers do not publish a client CA. An absent key means token-only access.
	clientCA, _, err := unstructured.NestedString(obj.Object, "data", "client-ca-file")
	if err != nil {
		return nil, fmt.Errorf("read Kubernetes client CA: %w", err)
	}
	return clientCA, nil
}

// discoverDeckhouseRBACProxyClientCA supplies the CA for Kubernetes user certificates.
// This trust is separate from the CA used to verify the proxy's serving certificate.
func discoverDeckhouseRBACProxyClientCA(_ context.Context, input *go_hook.HookInput) error {
	snapshots, err := sdkobjectpatch.UnmarshalToStruct[string](input.Snapshots, kubeAPIServerClientCABinding)
	if err != nil {
		return fmt.Errorf("unmarshal Kubernetes client CA snapshot: %w", err)
	}

	var clientCA string
	if len(snapshots) > 0 {
		clientCA = strings.TrimSpace(snapshots[0])
	}

	if err := validateKubernetesClientCABundle(clientCA); err != nil {
		// Disable certificate login without blocking bearer authentication or probes.
		input.Logger.Warn("RBAC proxy client certificate authentication is disabled", "error", err)
		input.Values.Set(deckhouseRBACProxyClientCAPath, "")
		return nil
	}

	input.Values.Set(deckhouseRBACProxyClientCAPath, clientCA+"\n")
	return nil
}

func validateKubernetesClientCABundle(bundle string) error {
	remaining := bytes.TrimSpace([]byte(bundle))
	if len(remaining) == 0 {
		return fmt.Errorf("Kubernetes client CA is not published")
	}

	for len(remaining) > 0 {
		// Reject partial bundles and non-certificate data rather than copying them to the proxy.
		if !bytes.HasPrefix(remaining, []byte("-----BEGIN CERTIFICATE-----")) {
			return fmt.Errorf("Kubernetes client CA bundle contains non-certificate data")
		}
		block, rest := pem.Decode(remaining)
		if block == nil || block.Type != "CERTIFICATE" || len(block.Headers) != 0 {
			return fmt.Errorf("Kubernetes client CA bundle contains an invalid PEM block")
		}
		decoded := remaining[:len(remaining)-len(rest)]
		if bytes.Count(decoded, []byte("-----BEGIN ")) != 1 {
			return fmt.Errorf("Kubernetes client CA bundle contains a malformed PEM block")
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return fmt.Errorf("parse Kubernetes client CA certificate: %w", err)
		}
		if !cert.IsCA || (cert.KeyUsage != 0 && cert.KeyUsage&x509.KeyUsageCertSign == 0) {
			return fmt.Errorf("Kubernetes client CA bundle contains a certificate that cannot sign certificates")
		}

		// Keep overlapping rotation CAs. The proxy checks validity when authenticating clients.
		remaining = bytes.TrimSpace(rest)
	}
	return nil
}
