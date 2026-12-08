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

package v2

import (
	"context"
	"encoding/pem"
	"io"
	stdlog "log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/sdk"
	"github.com/flant/shell-operator/pkg/kube/object_patch"
	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	v1core "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/deckhouse/deckhouse/go_lib/dependency"
	"github.com/deckhouse/deckhouse/go_lib/dependency/requirements"
	registry_requirements "github.com/deckhouse/deckhouse/modules/038-registry/requirements"
	"github.com/deckhouse/deckhouse/pkg/log"
)

const (
	testDeckhouseTag   = "v1.78.1"
	testDeckhouseImage = "registry.d8-system.svc:5001/system/deckhouse:" + testDeckhouseTag
	testImagePath      = "deckhouse/ee"
	testUser           = "license-token"
)

// The answers VerifyUpstream gives in the gate's own tests.
func upstreamServes() string { return "" }

func upstreamLacksImage() string {
	return upstreamRefusal(upstreamFailureNotFound, "registry.example.com/deckhouse/ee:"+testDeckhouseTag)
}

func upstreamNotAsked() string { panic("the gate asked the upstream when it had no reason to") }

func resetUpstreamVerdicts(t *testing.T) {
	t.Helper()
	reset := func() {
		verdicts.mu.Lock()
		defer verdicts.mu.Unlock()
		verdicts.byKey = map[string]upstreamVerdict{}
	}
	reset()
	t.Cleanup(reset)
}

// testRegistry is a registry the probe asks for real, so that what it sends (scheme, authority,
// credentials) is checked by a server rather than by a mock that accepts anything.
type testRegistry struct {
	server   *httptest.Server
	host     string
	ca       string
	requests atomic.Int64
	user     string
	password string
}

func newTestRegistry(t *testing.T, withTLS bool, user, password string) *testRegistry {
	t.Helper()

	r := &testRegistry{user: user, password: password}
	backend := registry.New(registry.Logger(stdlog.New(io.Discard, "", 0)))
	handler := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.requests.Add(1)
		if r.user != "" {
			if u, p, ok := req.BasicAuth(); !ok || u != r.user || p != r.password {
				w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
		}
		backend.ServeHTTP(w, req)
	})

	if withTLS {
		r.server = httptest.NewTLSServer(handler)
		r.ca = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: r.server.Certificate().Raw}))
	} else {
		r.server = httptest.NewServer(handler)
	}
	t.Cleanup(r.server.Close)
	r.host = strings.TrimPrefix(strings.TrimPrefix(r.server.URL, "https://"), "http://")
	return r
}

func (r *testRegistry) push(t *testing.T, path, tag string) {
	t.Helper()

	image, err := random.Image(64, 1)
	require.NoError(t, err)
	reference, err := name.NewTag(r.host + "/" + path + ":" + tag)
	require.NoError(t, err)

	options := []remote.Option{remote.WithTransport(r.server.Client().Transport)}
	if r.user != "" {
		options = append(options, remote.WithAuth(&authn.Basic{Username: r.user, Password: r.password}))
	}
	require.NoError(t, remote.Write(reference, image, options...))
	r.requests.Store(0)
}

func (r *testRegistry) upstream(path string) *ConfigUpstream {
	upstream := &ConfigUpstream{Scheme: "HTTPS", Host: r.host, Path: path, CA: r.ca}
	if r.server.TLS == nil {
		upstream.Scheme = "HTTP"
	}
	if r.user != "" {
		upstream.Auth = &ConfigAuth{Username: r.user, Password: r.password}
	}
	return upstream
}

func probeAgainst(t *testing.T, upstream *ConfigUpstream) string {
	t.Helper()
	target, refusal := newUpstreamTarget(upstream, testDeckhouseImage)
	require.Empty(t, refusal)
	return probeUpstream(context.Background(), log.NewNop(), target)
}

// TestProbeUpstream asks real registries over TLS with the configured authority, over plain HTTP, and
// with basic credentials, and checks what the gate is told for each answer.
func TestProbeUpstream(t *testing.T) {
	t.Run("TLS with the configured authority, the image there", func(t *testing.T) {
		r := newTestRegistry(t, true, "", "")
		r.push(t, testImagePath, testDeckhouseTag)
		assert.Empty(t, probeAgainst(t, r.upstream("/"+testImagePath)))
	})

	t.Run("the tag is not there", func(t *testing.T) {
		r := newTestRegistry(t, true, "", "")
		r.push(t, testImagePath, "v1.77.0")
		refusal := probeAgainst(t, r.upstream(testImagePath))
		assert.Contains(t, refusal, "has no image "+r.host+"/"+testImagePath+":"+testDeckhouseTag)
		assert.Contains(t, refusal, "set primary.upstream.path")
	})

	t.Run("there is no repository at this path", func(t *testing.T) {
		r := newTestRegistry(t, true, "", "")
		r.push(t, testImagePath, testDeckhouseTag)
		assert.Contains(t, probeAgainst(t, r.upstream("deckhouse/ce")), "has no image")
	})

	t.Run("TLS without the authority", func(t *testing.T) {
		r := newTestRegistry(t, true, "", "")
		r.push(t, testImagePath, testDeckhouseTag)
		upstream := r.upstream(testImagePath)
		upstream.CA = ""
		refusal := probeAgainst(t, upstream)
		assert.Contains(t, refusal, "the registry did not answer, or answered with an error")
		assert.Contains(t, refusal, "primary.upstream.ca")
	})

	t.Run("plain HTTP", func(t *testing.T) {
		r := newTestRegistry(t, false, "", "")
		r.push(t, testImagePath, testDeckhouseTag)
		assert.Empty(t, probeAgainst(t, r.upstream(testImagePath)))
	})

	t.Run("basic credentials accepted", func(t *testing.T) {
		r := newTestRegistry(t, true, testUser, testPassword)
		r.push(t, testImagePath, testDeckhouseTag)
		assert.Empty(t, probeAgainst(t, r.upstream(testImagePath)))
	})

	t.Run("basic credentials rejected", func(t *testing.T) {
		r := newTestRegistry(t, true, testUser, testPassword)
		r.push(t, testImagePath, testDeckhouseTag)
		upstream := r.upstream(testImagePath)
		upstream.Auth = &ConfigAuth{Username: testUser, Password: "dh-test-secret-0123456789abcdef0"}
		refusal := probeAgainst(t, upstream)
		assert.Contains(t, refusal, "refused access to the image")
		// The reason is an alert label: no credential and none of the request's error in it.
		assert.NotContains(t, refusal, testPassword)
		assert.NotContains(t, refusal, "UNAUTHORIZED")
	})

	t.Run("credentials required, none configured", func(t *testing.T) {
		r := newTestRegistry(t, true, testUser, testPassword)
		r.push(t, testImagePath, testDeckhouseTag)
		upstream := r.upstream(testImagePath)
		upstream.Auth = nil
		assert.Contains(t, probeAgainst(t, upstream), "refused access to the image")
	})
}

// TestNewUpstreamTarget: the refusals that need no request, and the image the request names.
func TestNewUpstreamTarget(t *testing.T) {
	upstream := &ConfigUpstream{Host: "registry.example.com", Path: "/deckhouse/ee/"}

	target, refusal := newUpstreamTarget(upstream, testDeckhouseImage)
	require.Empty(t, refusal)
	assert.Equal(t, "registry.example.com/deckhouse/ee:"+testDeckhouseTag, target.Reference)

	cases := []struct {
		name     string
		upstream *ConfigUpstream
		image    string
		refused  string
	}{
		{"no upstream: air-gap", nil, testDeckhouseImage, "primary.upstream is not set"},
		{"no path", &ConfigUpstream{Host: "registry.example.com"}, testDeckhouseImage, "primary.upstream.path is empty"},
		{"a path of slashes", &ConfigUpstream{Host: "registry.example.com", Path: "/"}, testDeckhouseImage, "primary.upstream.path is empty"},
		{"the image is not known", upstream, "", "Deployment runs cannot be read"},
		{"the image is by digest", upstream,
			"registry.d8-system.svc:5001/system/deckhouse@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			"Deployment runs cannot be read"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			_, refusal := newUpstreamTarget(test.upstream, test.image)
			assert.Contains(t, refusal, test.refused)
			assert.True(t, strings.HasPrefix(refusal, upstreamCheckFailed), refusal)
			assert.Contains(t, refusal, handoverWaits)
		})
	}
}

// TestAHostWithoutADotIsAskedForItself: a parser takes `harbor/deckhouse/ee` for a repository on
// Docker Hub; the reference is built from the registry instead.
func TestAHostWithoutADotIsAskedForItself(t *testing.T) {
	for _, host := range []string{"harbor", "localhost", "harbor:5000", "registry.example.com"} {
		target, refusal := newUpstreamTarget(&ConfigUpstream{Host: host, Path: testImagePath}, testDeckhouseImage)
		require.Empty(t, refusal)
		reference, err := target.reference()
		require.NoError(t, err)
		assert.Equal(t, host, reference.Context().RegistryStr())
		assert.Equal(t, testImagePath, reference.Context().RepositoryStr())
	}
}

// TestTransportsAreReusedPerAuthority: a check every minute must not open a new connection pool each
// time.
func TestTransportsAreReusedPerAuthority(t *testing.T) {
	// Every httptest TLS server presents the same certificate, so another authority is another string.
	r := newTestRegistry(t, true, "", "")
	other := r.ca + "\n"

	assert.Same(t, transportFor(r.ca), transportFor(r.ca))
	assert.NotSame(t, transportFor(r.ca), transportFor(other))
	assert.Equal(t, remote.DefaultTransport, transportFor(""))
}

func TestUpstreamVerdicts(t *testing.T) {
	resetUpstreamVerdicts(t)
	start := time.Date(2026, time.December, 7, 12, 0, 0, 0, time.UTC)

	verdicts.put("a", upstreamVerdict{At: start, Refusal: "refused"})
	got, ok := verdicts.get("a")
	require.True(t, ok)
	assert.Equal(t, "refused", got.Refusal)
	assert.True(t, got.fresh(start.Add(upstreamVerdictTTL-time.Second)))
	assert.False(t, got.fresh(start.Add(upstreamVerdictTTL)))

	// Per configuration: another key does not replace it.
	verdicts.put("b", upstreamVerdict{At: start.Add(time.Second)})
	_, ok = verdicts.get("a")
	assert.True(t, ok)

	// A configuration nobody has asked about for long is dropped.
	verdicts.put("c", upstreamVerdict{At: start.Add(upstreamVerdictRetention + time.Minute)})
	_, ok = verdicts.get("a")
	assert.False(t, ok)
}

type hookInputWithDC struct {
	input *go_hook.HookInput
	dc    *dependency.MockedContainer
}

// probeInput is what the probe hook is handed.
func probeInput(t *testing.T, switched bool, registryValues map[string]any) *hookInputWithDC {
	t.Helper()
	snapshots := map[string]any{probeImageSnapName: testDeckhouseImage}
	if switched {
		snapshots[probeSwitchSnapName] = SwitchSecretName
	}
	input, _ := newHookInput(t, snapshots, registryValues)
	return &hookInputWithDC{input: input, dc: &dependency.MockedContainer{}}
}

func managedValues(upstream *ConfigUpstream) map[string]any {
	values := map[string]any{"mode": "Managed", "internal": map[string]any{}}
	if upstream != nil {
		entry := map[string]any{"scheme": upstream.Scheme, "host": upstream.Host, "path": upstream.Path}
		if upstream.CA != "" {
			entry["ca"] = upstream.CA
		}
		if upstream.Auth != nil {
			entry["auth"] = map[string]any{"username": upstream.Auth.Username, "password": upstream.Auth.Password}
		}
		values["primary"] = map[string]any{"upstream": entry}
	}
	return values
}

// TestTheProbeHook: it asks once per minute per configuration, and not at all once the handover is
// recorded, the module is not Managed or the configuration fails without a request.
func TestTheProbeHook(t *testing.T) {
	resetUpstreamVerdicts(t)
	r := newTestRegistry(t, true, "", "")
	r.push(t, testImagePath, testDeckhouseTag)
	upstream := r.upstream(testImagePath)

	probe := probeInput(t, false, managedValues(upstream))
	require.NoError(t, handleUpstreamProbe(context.Background(), probe.input, probe.dc))
	asked := r.requests.Load()
	require.NotZero(t, asked)

	target, _ := newUpstreamTarget(upstream, testDeckhouseImage)
	verdict, ok := verdicts.get(target.key())
	require.True(t, ok)
	assert.Empty(t, verdict.Refusal)

	// Within the minute: not asked again.
	require.NoError(t, handleUpstreamProbe(context.Background(), probe.input, probe.dc))
	assert.Equal(t, asked, r.requests.Load())

	// A minute on: asked again.
	probe.dc.GetFakeClock().Advance(upstreamVerdictTTL)
	require.NoError(t, handleUpstreamProbe(context.Background(), probe.input, probe.dc))
	assert.Greater(t, r.requests.Load(), asked)

	for name, other := range map[string]*hookInputWithDC{
		"handed over":    probeInput(t, true, managedValues(upstream)),
		"not Managed":    probeInput(t, false, map[string]any{"mode": "Unmanaged", "internal": map[string]any{}}),
		"no path to ask": probeInput(t, false, managedValues(&ConfigUpstream{Scheme: "HTTPS", Host: r.host})),
		"air-gap":        probeInput(t, false, managedValues(nil)),
	} {
		t.Run(name, func(t *testing.T) {
			resetUpstreamVerdicts(t)
			r.requests.Store(0)
			require.NoError(t, handleUpstreamProbe(context.Background(), other.input, other.dc))
			assert.Zero(t, r.requests.Load())
		})
	}
}

// TestTheDirectHandoverWaitsForAnUpstreamThatServesDeckhouse plays the reported case through both
// hooks: a v1 `Direct` cluster whose registry ModuleConfig names the upstream without its path, then
// with a wrong one, then with the right one.
func TestTheDirectHandoverWaitsForAnUpstreamThatServesDeckhouse(t *testing.T) {
	r := newTestRegistry(t, true, testUser, testPassword)
	r.push(t, testImagePath, testDeckhouseTag)

	snapshots := map[string]any{
		legacyStateSnapName:    legacyStateSnapshot{State: legacyState{Mode: modeDirect}},
		moduleConfigSnapName:   moduleConfigFacts{HasPrimary: true, Managed: true, UpstreamHost: r.host},
		deckhouseImageSnapName: testDeckhouseImage,
	}
	pass := func(t *testing.T, upstream *ConfigUpstream) Values {
		t.Helper()
		probe := probeInput(t, false, managedValues(upstream))
		require.NoError(t, handleUpstreamProbe(context.Background(), probe.input, probe.dc))

		input, collector := newHookInput(t, snapshots, managedValues(upstream))
		require.NoError(t, handleSwitch(context.Background(), input))
		current := valuesAfter(t, input)
		if !current.Enabled {
			ops := collector.CollectedMetrics()
			require.Len(t, ops, 2)
			assert.Equal(t, current.SwitchBlockedReason, ops[1].Labels["reason"])
		}
		return current
	}

	t.Run("no path", func(t *testing.T) {
		resetUpstreamVerdicts(t)
		requirements.RemoveValue(registry_requirements.ImplementationKey)
		current := pass(t, r.upstream(""))
		assert.False(t, current.Enabled)
		assert.Contains(t, current.SwitchBlockedReason, "primary.upstream.path is empty")
		assert.Zero(t, r.requests.Load(), "a path that cannot work was asked about")
		recorded, _ := requirements.GetValue(registry_requirements.ImplementationKey)
		assert.Equal(t, ImplementationLegacy, recorded)
	})

	t.Run("a path the image is not at", func(t *testing.T) {
		resetUpstreamVerdicts(t)
		current := pass(t, r.upstream("deckhouse/ce"))
		assert.False(t, current.Enabled)
		assert.Contains(t, current.SwitchBlockedReason, "has no image "+r.host+"/deckhouse/ce:"+testDeckhouseTag)
	})

	t.Run("the path the images are at", func(t *testing.T) {
		resetUpstreamVerdicts(t)
		requirements.RemoveValue(registry_requirements.ImplementationKey)
		current := pass(t, r.upstream("/"+testImagePath))
		assert.True(t, current.Enabled)
		assert.Empty(t, current.SwitchBlockedReason)
		recorded, _ := requirements.GetValue(registry_requirements.ImplementationKey)
		assert.Equal(t, ImplementationV2, recorded)
	})

	// The gate never asks the registry: until the probe hook has, it waits.
	t.Run("the probe hook has not asked yet", func(t *testing.T) {
		resetUpstreamVerdicts(t)
		r.requests.Store(0)
		input, _ := newHookInput(t, snapshots, managedValues(r.upstream(testImagePath)))
		require.NoError(t, handleSwitch(context.Background(), input))
		current := valuesAfter(t, input)
		assert.False(t, current.Enabled)
		assert.True(t, strings.HasPrefix(current.SwitchBlockedReason, upstreamCheckNotRun), current.SwitchBlockedReason)
		assert.Zero(t, r.requests.Load(), "the gate asked the registry")
	})

	// A pass on the ModuleConfig event can run before the change reaches the values.
	t.Run("values the ModuleConfig has not reached yet", func(t *testing.T) {
		resetUpstreamVerdicts(t)
		input, _ := newHookInput(t, snapshots, map[string]any{"mode": "Unmanaged", "internal": map[string]any{}})
		require.NoError(t, handleSwitch(context.Background(), input))
		current := valuesAfter(t, input)
		assert.False(t, current.Enabled)
		assert.Contains(t, current.SwitchBlockedReason, "is not applied to the module yet")
	})
}

// TestARefusedHandoverStaysRefusedOnceTheV1StateIsGone plays the review's case through the hook, pass
// by pass: a v1 `Unmanaged` cluster with no node configuration and an air-gapped configuration written
// before the update.
func TestARefusedHandoverStaysRefusedOnceTheV1StateIsGone(t *testing.T) {
	resetUpstreamVerdicts(t)

	storage := map[string]any{
		"cache":  true,
		"source": map[string]any{"bundleRef": "d8-system/bundle", "expectedDigests": 100},
	}
	airGap := map[string]any{"mode": "Managed", "storage": storage, "internal": map[string]any{}}
	facts := moduleConfigFacts{Managed: true}

	pass1, _ := newHookInput(t, map[string]any{
		legacyStateSnapName:    legacyStateSnapshot{State: legacyState{Mode: "Unmanaged"}},
		moduleConfigSnapName:   facts,
		deckhouseImageSnapName: testDeckhouseImage,
	}, airGap)
	require.NoError(t, handleSwitch(context.Background(), pass1))

	first := valuesAfter(t, pass1)
	assert.False(t, first.Enabled)
	assert.Contains(t, first.SwitchBlockedReason, "primary.upstream is not set")
	ops := pass1.PatchCollector.(*object_patch.PatchCollector).Operations()
	require.Len(t, ops, 1, "the refusal was not recorded")
	assert.Contains(t, ops[0].Description(), HandoverPendingSecretName)

	// The release deleted registry-state, and the record arrived.
	afterRefusal := map[string]any{"mode": "Managed", "storage": storage, "internal": map[string]any{"v2": first}}
	pass2, _ := newHookInput(t, map[string]any{
		handoverPendingSnapName: HandoverPendingSecretName,
		moduleConfigSnapName:    facts,
		deckhouseImageSnapName:  testDeckhouseImage,
	}, afterRefusal)
	require.NoError(t, handleSwitch(context.Background(), pass2))
	second := valuesAfter(t, pass2)
	assert.False(t, second.Enabled, "the pass after the v1 state was deleted opened the gate")
	assert.Equal(t, first.SwitchBlockedReason, second.SwitchBlockedReason,
		"the alert's label changed, which restarts its five minutes")

	// The review's race: the deletion of registry-state is seen before the record arrives by its own
	// watch. The refusal this process gave is the trace then.
	raced, _ := newHookInput(t, map[string]any{
		moduleConfigSnapName:   facts,
		deckhouseImageSnapName: testDeckhouseImage,
	}, afterRefusal)
	require.NoError(t, handleSwitch(context.Background(), raced))
	assert.False(t, valuesAfter(t, raced).Enabled, "the deletion seen before the record opened the gate")

	// The same pass in a process that has refused nothing and sees no trace: a cluster installed with
	// this implementation, which opens.
	fresh, _ := newHookInput(t, map[string]any{
		moduleConfigSnapName:   facts,
		deckhouseImageSnapName: testDeckhouseImage,
	}, airGap)
	require.NoError(t, handleSwitch(context.Background(), fresh))
	assert.True(t, valuesAfter(t, fresh).Enabled)
}

// TestAnAirGappedConfigurationIsRefusedFromDirect: a v1 `Direct` cluster with `primary: {}`, which the
// gate counts as configured, and a cache with no upstream.
func TestAnAirGappedConfigurationIsRefusedFromDirect(t *testing.T) {
	resetUpstreamVerdicts(t)

	input, _ := newHookInput(t, map[string]any{
		legacyNodeConfigSnapName: legacyNodeConfig{Mode: modeDirect},
		moduleConfigSnapName:     moduleConfigFacts{HasPrimary: true, Managed: true},
		deckhouseImageSnapName:   testDeckhouseImage,
	}, map[string]any{
		"mode":    "Managed",
		"primary": map[string]any{},
		"storage": map[string]any{
			"cache":  true,
			"source": map[string]any{"bundleRef": "d8-system/bundle", "expectedDigests": 100},
		},
		"internal": map[string]any{},
	})
	require.NoError(t, handleSwitch(context.Background(), input))

	current := valuesAfter(t, input)
	assert.False(t, current.Enabled)
	assert.Contains(t, current.SwitchBlockedReason, "primary.upstream is not set")
	assert.Contains(t, current.SwitchBlockedReason, "D8RegistryAirGapTransitionHeld")
}

// TestAnOpenGateStaysOpenWithoutAVerdict: once the gate has opened in this process, a pass before the
// marker appears, after a Helm run that failed, does not depend on the registry and cannot close it.
func TestAnOpenGateStaysOpenWithoutAVerdict(t *testing.T) {
	resetUpstreamVerdicts(t)

	input, _ := newHookInput(t, map[string]any{
		legacyNodeConfigSnapName: legacyNodeConfig{Mode: modeDirect},
		moduleConfigSnapName:     moduleConfigFacts{HasPrimary: true, Managed: true},
		deckhouseImageSnapName:   testDeckhouseImage,
	}, map[string]any{
		"mode": "Managed",
		"primary": map[string]any{"upstream": map[string]any{
			"scheme": "HTTPS", "host": "registry.example.com", "path": "/deckhouse/ee",
		}},
		"internal": map[string]any{"v2": map[string]any{"enabled": true}},
	})
	require.NoError(t, handleSwitch(context.Background(), input))
	assert.True(t, valuesAfter(t, input).Enabled, "an open gate closed for want of a verdict")
}

func TestFilterDeckhouseImage(t *testing.T) {
	deployment := &appsv1.Deployment{
		TypeMeta:   metav1.TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"},
		ObjectMeta: metav1.ObjectMeta{Name: "deckhouse", Namespace: "d8-system"},
		Spec: appsv1.DeploymentSpec{Template: v1core.PodTemplateSpec{Spec: v1core.PodSpec{
			Containers: []v1core.Container{
				{Name: "kube-rbac-proxy", Image: "registry.d8-system.svc/system/deckhouse@sha256:0123"},
				{Name: "deckhouse", Image: testDeckhouseImage},
			},
		}}},
	}
	object, err := runtime.DefaultUnstructuredConverter.ToUnstructured(deployment)
	require.NoError(t, err)

	result, err := filterDeckhouseImage(&unstructured.Unstructured{Object: object})
	require.NoError(t, err)
	assert.Equal(t, testDeckhouseImage, result)
}

// TestTheHandoverHooksRunTheirSchedulesDuringTheFirstConverge: addon-operator drops schedule events
// until its first converge is done, and after an update that lasts as long as every module takes to
// roll out. The probe and the gate's re-read of its verdict are scheduled, and the handover waits on
// them, so they opt out of that.
func TestTheHandoverHooksRunTheirSchedulesDuringTheFirstConverge(t *testing.T) {
	found := map[string]bool{}
	for _, hook := range sdk.Registry().Hooks() {
		path := hook.GetPath()
		for _, name := range []string{"/038-registry/hooks/v2/switch.go", "/038-registry/hooks/v2/upstream_probe.go"} {
			if !strings.HasSuffix(path, name) {
				continue
			}
			found[name] = true
			config := hook.GetConfig()
			assert.NotEmpty(t, config.Schedule, "%s has no schedule", name)
			require.NotNil(t, config.Settings, "%s has no settings", name)
			assert.True(t, config.Settings.EnableSchedulesOnStartup, "%s waits for the first converge", name)
		}
	}
	assert.Len(t, found, 2, "a handover hook is not registered: %v", found)
}
