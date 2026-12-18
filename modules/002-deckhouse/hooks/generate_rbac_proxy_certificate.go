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
	"context"
	"crypto/x509"
	"fmt"
	"time"

	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/sdk"
	"github.com/flant/shell-operator/pkg/kube_events_manager/types"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/deckhouse/deckhouse/go_lib/certificate"
)

const (
	deckhouseRBACProxySecretName = "deckhouse-rbac-proxy-tls"

	// Service DNS name in the controller's serving certificate.
	// Clients reach replicas by pod names and addresses and verify the certificate against this name.
	deckhouseRBACProxyDNSName = "deckhouse-kube-rbac-proxy.d8-system.svc"
	deckhouseRBACProxyTLSPath = "deckhouse.internal.rbacProxyTLS"
	deckhouseRBACProxyCAPath  = "global.internal.modules.kubeRBACProxyCA"

	deckhouseRBACProxyCertExpiry     = 87600 * time.Hour
	deckhouseRBACProxyCertRenewAfter = 30 * 24 * time.Hour
)

var _ = sdk.RegisterFunc(&go_hook.HookConfig{
	OnBeforeHelm: &go_hook.OrderedConfig{Order: 10},
	Queue:        "/modules/deckhouse/generate-rbac-proxy-certificate",
	// Renew expiring certificates even when the module configuration stays unchanged.
	Schedule: []go_hook.ScheduleConfig{
		{
			Name:    "renew_rbac_proxy_certificate",
			Crontab: "0 0 * * *",
		},
	},
	Kubernetes: []go_hook.KubernetesConfig{
		{
			Name:         "rbac_proxy_tls_secret",
			ApiVersion:   "v1",
			Kind:         "Secret",
			FilterFunc:   applyDeckhouseRBACProxyTLSFilter,
			NameSelector: &types.NameSelector{MatchNames: []string{deckhouseRBACProxySecretName}},
			NamespaceSelector: &types.NamespaceSelector{
				NameSelector: &types.NameSelector{MatchNames: []string{"d8-system"}},
			},
		},
	},
}, generateDeckhouseRBACProxyCertificate)

func applyDeckhouseRBACProxyTLSFilter(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	var secret v1.Secret
	if err := sdk.FromUnstructured(obj, &secret); err != nil {
		return nil, fmt.Errorf("convert Deckhouse RBAC proxy Secret: %w", err)
	}

	return certificate.Certificate{
		Cert: string(secret.Data["tls.crt"]),
		Key:  string(secret.Data["tls.key"]),
	}, nil
}

// generateDeckhouseRBACProxyCertificate prepares the proxy's serving certificate and key.
// The existing cluster kube-rbac-proxy CA signs the certificate so clients can verify it.
func generateDeckhouseRBACProxyCertificate(_ context.Context, input *go_hook.HookInput) error {
	ca := certificate.Authority{
		Cert: input.Values.Get(deckhouseRBACProxyCAPath + ".cert").String(),
		Key:  input.Values.Get(deckhouseRBACProxyCAPath + ".key").String(),
	}
	if ca.Cert == "" || ca.Key == "" {
		return fmt.Errorf("cluster-wide kube-rbac-proxy CA is not generated yet")
	}

	signer, _, err := certificate.ParseCertificatesFromPEM(ca.Cert, ca.Cert, ca.Key)
	if err != nil {
		return fmt.Errorf("parse cluster-wide kube-rbac-proxy CA: %w", err)
	}
	now := time.Now()
	if !signer.IsCA ||
		signer.KeyUsage&x509.KeyUsageCertSign == 0 ||
		now.Before(signer.NotBefore) ||
		!now.Before(signer.NotAfter) {
		return fmt.Errorf("cluster-wide kube-rbac-proxy CA is not a valid signer")
	}

	cert, ok := reusableDeckhouseRBACProxyCertificate(input, ca.Cert)
	if !ok {
		cert, err = certificate.GenerateSelfSignedCert(
			input.Logger,
			deckhouseRBACProxyDNSName,
			ca,
			certificate.WithSANs(deckhouseRBACProxyDNSName),
			certificate.WithSigningDefaultExpiry(deckhouseRBACProxyCertExpiry),
			certificate.WithSigningDefaultUsage([]string{"signing", "key encipherment", "server auth"}),
		)
		if err != nil {
			return fmt.Errorf("generate Deckhouse RBAC proxy certificate: %w", err)
		}
	}

	// Internal PEM values supply templates/rbac-proxy/serving-secret.yaml.
	// Helm creates Secret d8-system/deckhouse-rbac-proxy-tls from these values.
	// The Deployment mounts its server certificate and key into the controller container.
	input.Values.Set(deckhouseRBACProxyTLSPath+".crt", cert.Cert)
	input.Values.Set(deckhouseRBACProxyTLSPath+".key", cert.Key)
	input.Values.Set(deckhouseRBACProxyTLSPath+".ca", ca.Cert)

	return nil
}

// Keep a valid keypair to avoid restarting the Pod on every hook run.
// A changed serving Secret changes the Deployment's checksum.
func reusableDeckhouseRBACProxyCertificate(input *go_hook.HookInput, caCert string) (certificate.Certificate, bool) {
	snapshots := input.Snapshots.Get("rbac_proxy_tls_secret")
	if len(snapshots) == 0 {
		return certificate.Certificate{}, false
	}

	var saved certificate.Certificate
	if err := snapshots[0].UnmarshalTo(&saved); err != nil {
		input.Logger.Warn("cannot read Deckhouse RBAC proxy Secret", "error", err)
		return certificate.Certificate{}, false
	}

	ca, keyPair, err := certificate.ParseCertificatesFromPEM(caCert, saved.Cert, saved.Key)
	if err != nil {
		return certificate.Certificate{}, false
	}
	leaf, err := x509.ParseCertificate(keyPair.Certificate[0])
	if err != nil {
		return certificate.Certificate{}, false
	}

	// Only the current cluster-wide CA can authenticate the serving certificate.
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	_, err = leaf.Verify(x509.VerifyOptions{
		Roots:     roots,
		DNSName:   deckhouseRBACProxyDNSName,
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	})
	if err != nil {
		return certificate.Certificate{}, false
	}

	return saved, time.Until(leaf.NotAfter) > deckhouseRBACProxyCertRenewAfter
}
