/*
Copyright 2021 Flant JSC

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

package tls_certificate

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"testing"

	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/stretchr/testify/require"

	sdkpkg "github.com/deckhouse/module-sdk/pkg"
	sdkpatchablevalues "github.com/deckhouse/module-sdk/pkg/patchable-values"

	"github.com/deckhouse/deckhouse/go_lib/certificate"
	"github.com/deckhouse/deckhouse/pkg/log"
)

func testGetClusterDomainValues(t *testing.T, domain string) sdkpkg.PatchableValuesCollector {
	patchableValues, err := sdkpatchablevalues.NewPatchableValues(map[string]interface{}{
		"global": map[string]interface{}{
			"discovery": map[string]interface{}{
				"clusterDomain": domain,
			},
		},
	})
	require.NoError(t, err)
	return patchableValues
}

func TestDefaultSANs(t *testing.T) {
	orig := []string{
		"conversion-webhook-handler.d8-system.svc",
		ClusterDomainSAN("conversion-webhook-handler.d8-system.svc"),
	}
	f := DefaultSANs(orig)

	patchableValues1 := testGetClusterDomainValues(t, "example1.com")
	res1 := f(context.TODO(), &go_hook.HookInput{Values: patchableValues1})

	require.Equal(t, []string{
		"conversion-webhook-handler.d8-system.svc",
		"conversion-webhook-handler.d8-system.svc.example1.com",
	}, res1)

	patchableValues2 := testGetClusterDomainValues(t, "example2.com")
	res2 := f(context.TODO(), &go_hook.HookInput{Values: patchableValues2})

	require.Equal(t, []string{
		"conversion-webhook-handler.d8-system.svc",
		"conversion-webhook-handler.d8-system.svc.example2.com",
	}, res2)
}

func TestGenSelfSignedTLSSecret(t *testing.T) {
	const service = "multitenancy-manager.d8-multitenancy-manager.svc"
	hook := genSelfSignedTLS(GenSelfSignedTLSHookConf{
		CN:                   service,
		SANs:                 DefaultSANs([]string{service, ClusterDomainSAN(service)}),
		FullValuesPathPrefix: "multitenancyManager.internal.admissionWebhookCert",
	})
	run := func(t *testing.T, secret *certificate.Certificate) certificate.Certificate {
		t.Helper()
		snapshots := go_hook.Snapshots{}
		if secret != nil {
			snapshots[SnapshotKey] = []sdkpkg.Snapshot{&go_hook.Wrapped{Wrapped: *secret}}
		}
		values := testGetClusterDomainValues(t, "cluster.local")
		err := hook(t.Context(), &go_hook.HookInput{Snapshots: snapshots, Values: values, Logger: log.NewNop()})
		require.NoError(t, err)
		patches := values.GetPatches()
		require.Len(t, patches, 1)
		require.Equal(t, "/multitenancyManager/internal/admissionWebhookCert", patches[0].Path)
		var v certValues
		require.NoError(t, json.Unmarshal(patches[0].Value, &v))
		return certificate.Certificate{CA: v.CA, Cert: v.Crt, Key: v.Key}
	}

	// Two issuances have identical subjects and SANs but independent trust roots.
	first, second := run(t, nil), run(t, nil)
	for _, tc := range []struct {
		name   string
		secret certificate.Certificate
	}{
		{"wrong CA", certificate.Certificate{CA: second.CA, Cert: first.Cert, Key: first.Key}},
		{"leaf instead of CA", certificate.Certificate{CA: first.Cert, Cert: first.Cert, Key: first.Key}},
		{"wrong key", certificate.Certificate{CA: first.CA, Cert: first.Cert, Key: second.Key}},
		{"missing CA", certificate.Certificate{Cert: first.Cert, Key: first.Key}},
		{"missing certificate", certificate.Certificate{CA: first.CA, Key: first.Key}},
		{"missing key", certificate.Certificate{CA: first.CA, Cert: first.Cert}},
		{"truncated CA", certificate.Certificate{CA: first.CA[:len(first.CA)/2], Cert: first.Cert, Key: first.Key}},
		{"truncated certificate", certificate.Certificate{CA: first.CA, Cert: first.Cert[:len(first.Cert)/2], Key: first.Key}},
		{"truncated key", certificate.Certificate{CA: first.CA, Cert: first.Cert, Key: first.Key[:len(first.Key)/2]}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := run(t, &tc.secret)
			require.NotEqual(t, tc.secret.CA, got.CA, "must replace the whole inconsistent bundle")
			require.NotEqual(t, tc.secret.Cert, got.Cert)
			require.True(t, tc.secret.Key != got.Key, "reused the private key from an inconsistent Secret")
			ca, _, err := certificate.ParseCertificatesFromPEM(got.CA, got.Cert, got.Key)
			require.NoError(t, err)
			require.True(t, ca.IsCA)
			leaf, err := certificate.ParseCertificate(got.Cert)
			require.NoError(t, err)
			roots := x509.NewCertPool()
			roots.AddCert(ca)
			_, err = leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: service})
			require.NoError(t, err)
			require.True(t, run(t, &got) == got, "replaced a valid Secret on the next reconciliation")
		})
	}
}

func TestGenSelfSignedTLSHookConfSnapshotName(t *testing.T) {
	require.Equal(t, SnapshotKey, (GenSelfSignedTLSHookConf{}).snapshotName())
	require.Equal(t, "ironicWebhookCertificate", (GenSelfSignedTLSHookConf{
		SnapshotName: "ironicWebhookCertificate",
	}).snapshotName())
}
