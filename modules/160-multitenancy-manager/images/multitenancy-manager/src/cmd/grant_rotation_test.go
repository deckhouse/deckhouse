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

package main

import (
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	admission "k8s.io/api/admissionregistration/v1"
	core "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/cert"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"controller/internal/testutil"
)

// Two TLS backends run the real grant handlers. Round-robin TCP connections
// model a Service. Force new handshakes so an existing keepalive cannot hide a bad CA.
func grantReplica(t *testing.T, handler http.Handler) (*httptest.Server, []byte) {
	t.Helper()
	ca, key, err := cert.GenerateSelfSignedCertKey("127.0.0.1", nil, nil)
	require.NoError(t, err)
	pair, err := tls.X509KeyPair(ca, key)
	require.NoError(t, err)
	s := httptest.NewUnstartedServer(handler)
	s.TLS = &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}
	s.Config.SetKeepAlivesEnabled(false)
	s.StartTLS()
	return s, ca
}

func forwardGrant(conn net.Conn, addr string) {
	defer conn.Close()
	backend, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		return
	}
	defer backend.Close()
	go func() { _, _ = io.Copy(backend, conn) }()
	_, _ = io.Copy(conn, backend)
}

func testGrantRotation(t *testing.T, admin, user client.Client, handler http.Handler, ns string) {
	t.Helper()
	old, oldCA := grantReplica(t, handler)
	defer old.Close()
	next, newCA := grantReplica(t, handler)
	defer next.Close()
	proxy, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer proxy.Close()
	var mode atomic.Int32
	var hits [2]atomic.Int32
	addresses := [2]string{old.Listener.Addr().String(), next.Listener.Addr().String()}
	go func() {
		for i := 0; ; i++ {
			conn, err := proxy.Accept()
			if err != nil {
				return
			}
			index := 0
			switch mode.Load() {
			case 1:
				index = i % 2
			case 2:
				index = 1
			}
			hits[index].Add(1)
			go forwardGrant(conn, addresses[index])
		}
	}()
	ctx := t.Context()
	manifest, err := os.ReadFile(testutil.ModuleFile(t, "templates/cluster-objects-controller/grant-webhooks.yaml"))
	require.NoError(t, err)
	_, tail, found := strings.Cut(string(manifest), "name: skip-non-load-balancer-services")
	require.True(t, found)
	_, tail, found = strings.Cut(tail, "expression: '")
	require.True(t, found)
	expr, _, _ := strings.Cut(tail, "'")
	conditions := []admission.MatchCondition{{Name: "skip-clusterip", Expression: expr}}
	configure := func(bundle []byte) {
		mut := &admission.MutatingWebhookConfiguration{}
		val := &admission.ValidatingWebhookConfiguration{}
		require.NoError(t, admin.Get(ctx, client.ObjectKey{Name: "defaults"}, mut))
		require.NoError(t, admin.Get(ctx, client.ObjectKey{Name: "validate"}, val))
		base := "https://" + proxy.Addr().String()
		mut.Webhooks[0].ClientConfig = admission.WebhookClientConfig{URL: ptr.To(base + "/defaults"), CABundle: bundle}
		mut.Webhooks[0].MatchConditions = conditions
		val.Webhooks[0].ClientConfig = admission.WebhookClientConfig{URL: ptr.To(base + "/is-granted"), CABundle: bundle}
		val.Webhooks[0].MatchConditions = conditions
		require.NoError(t, admin.Update(ctx, mut))
		require.NoError(t, admin.Update(ctx, val))
	}
	service := func(typ core.ServiceType) *core.Service {
		return &core.Service{ObjectMeta: meta.ObjectMeta{Name: "rotate", Namespace: ns}, Spec: core.ServiceSpec{Type: typ, Ports: []core.ServicePort{{Port: 80}}}}
	}
	probe := func() error { return user.Create(ctx, service(core.ServiceTypeLoadBalancer), client.DryRunAll) }
	configure(oldCA)
	require.Eventually(t, func() bool { return probe() == nil && hits[0].Load() >= 2 }, 10*time.Second, 100*time.Millisecond)
	before := hits[0].Load()
	configure(append(append([]byte{}, oldCA...), newCA...))
	// Keep sending reviews while the API server observes the bundle, while
	// both replicas serve, and across the removal of the old endpoint.
	continuous := func(duration time.Duration) {
		deadline := time.Now().Add(duration)
		for time.Now().Before(deadline) {
			require.NoError(t, probe())
			time.Sleep(30 * time.Millisecond)
		}
	}
	continuous(2 * time.Second)
	mode.Store(1)
	continuous(time.Second)
	require.Greater(t, hits[0].Load(), before)
	require.Positive(t, hits[1].Load())
	mode.Store(2)
	continuous(300 * time.Millisecond)
	old.Close()
	configure(newCA)
	continuous(time.Second)
	t.Logf("rotation completed, TLS connections old=%d new=%d", hits[0].Load(), hits[1].Load())
	svc := service(core.ServiceTypeClusterIP)
	require.NoError(t, user.Create(ctx, svc))
	require.NoError(t, proxy.Close())
	require.ErrorContains(t, probe(), "failed calling webhook")
	for _, typ := range []core.ServiceType{"", core.ServiceTypeClusterIP, core.ServiceTypeNodePort, core.ServiceTypeExternalName} {
		offline := service(typ)
		offline.Name = "offline"
		if typ == core.ServiceTypeExternalName {
			offline.Spec.ExternalName = "example.org"
		}
		require.NoError(t, user.Create(ctx, offline, client.DryRunAll), string(typ))
	}
	svc.Labels = map[string]string{"updated": "true"}
	require.NoError(t, user.Update(ctx, svc, client.DryRunAll))
	svc.Spec.Type = core.ServiceTypeLoadBalancer
	require.ErrorContains(t, user.Update(ctx, svc, client.DryRunAll), "failed calling webhook")
}
