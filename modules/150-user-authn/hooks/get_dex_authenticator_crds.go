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

package hooks

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"

	"github.com/flant/addon-operator/pkg/module_manager/go_hook"
	"github.com/flant/addon-operator/pkg/module_manager/go_hook/metrics"
	"github.com/flant/addon-operator/sdk"
	"github.com/flant/shell-operator/pkg/kube_events_manager/types"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	sdkpkg "github.com/deckhouse/module-sdk/pkg"
	sdkobjectpatch "github.com/deckhouse/module-sdk/pkg/object-patch"

	"github.com/deckhouse/deckhouse/dhctl/pkg/util/stringsutil"
	"github.com/deckhouse/deckhouse/go_lib/encoding"
	"github.com/deckhouse/deckhouse/go_lib/pwgen"
	"github.com/deckhouse/deckhouse/go_lib/telemetry"
)

// dexAuthenticatorAllowAccessToKubernetesAnnotation puts the authenticator into trustedPeers
// of the kubernetes OAuth2Client, so its tokens are accepted by kube-apiserver.
const dexAuthenticatorAllowAccessToKubernetesAnnotation = "dexauthenticator.deckhouse.io/allow-access-to-kubernetes"

// DexAuthenticatorClientID is the id of the OAuth2Client of a DexAuthenticator. Name and namespace
// may both contain a dash, so they are joined by "@", which neither can contain: joined by a dash,
// distinct authenticators ("a" in "b-c" and "a-b" in "c") got one client and one secret.
func DexAuthenticatorClientID(name, namespace string) string {
	return fmt.Sprintf("dex-authenticator-%s@%s", name, namespace)
}

type DexAuthenticator struct {
	ID          string                 `json:"uuid"`
	EncodedName string                 `json:"encodedName"`
	Name        string                 `json:"name"`
	Namespace   string                 `json:"namespace"`
	Spec        map[string]interface{} `json:"spec"`

	AllowAccessToKubernetes bool        `json:"allowAccessToKubernetes"`
	Credentials             Credentials `json:"credentials"`

	// AllowAccessToKubernetesAnnotation carries the raw annotation value from the filter,
	// which has no logger, to the hook body, which does. It is nil when the annotation is
	// absent, and json:"-" keeps it out of the internal values the templates read.
	AllowAccessToKubernetesAnnotation *string `json:"-"`

	// IsCreatedByModule tells an authenticator of a Deckhouse module, labeled heritage: deckhouse
	// by helm_lib, from one of a user. Only the telemetry reads it.
	IsCreatedByModule bool `json:"-"`
}

type Credentials struct {
	CookieSecret string `json:"cookieSecret"`
	AppDexSecret string `json:"appDexSecret"`
}

type DexAuthenticatorSecret struct {
	ID          string      `json:"uuid"`
	Name        string      `json:"name"`
	Namespace   string      `json:"namespace"`
	Credentials Credentials `json:"credentials"`
}

func applyDexAuthenticatorFilter(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	spec, ok, err := unstructured.NestedMap(obj.Object, "spec")
	if err != nil {
		return nil, fmt.Errorf("cannot get spec from dex authenticator: %v", err)
	}
	if !ok {
		return nil, fmt.Errorf("dex authenticator has no spec field")
	}

	name := obj.GetName()
	namespace := obj.GetNamespace()

	id := fmt.Sprintf("%s@%s", name, namespace)
	encodedName := encoding.ToFnvLikeDex(DexAuthenticatorClientID(name, namespace))

	var allowAccessAnnotation *string
	if value, exists := obj.GetAnnotations()[dexAuthenticatorAllowAccessToKubernetesAnnotation]; exists {
		allowAccessAnnotation = &value
	}

	return DexAuthenticator{
		ID:                                id,
		EncodedName:                       encodedName,
		Name:                              name,
		Namespace:                         namespace,
		Spec:                              spec,
		AllowAccessToKubernetesAnnotation: allowAccessAnnotation,
		IsCreatedByModule:                 obj.GetLabels()["heritage"] == "deckhouse",
	}, nil
}

func applyDexAuthenticatorSecretFilter(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	secret := &v1.Secret{}
	err := sdk.FromUnstructured(obj, secret)
	if err != nil {
		return nil, fmt.Errorf("cannot convert dex authenticator secret to secret: %v", err)
	}

	name := obj.GetName()
	namespace := obj.GetNamespace()

	id := fmt.Sprintf("%s@%s", name, namespace)
	return DexAuthenticatorSecret{
		ID:        id,
		Name:      name,
		Namespace: namespace,
		Credentials: Credentials{
			AppDexSecret: string(secret.Data["client-secret"]),
			CookieSecret: string(secret.Data["cookie-secret"]),
		},
	}, nil
}

const (
	// skippedAuthenticatorMetric is set to 1 for every DexAuthenticator the release leaves out because
	// its namespace accepts no objects. It is the only durable trace of that state: the hook runs on
	// every event and cannot log once, and a namespace stuck in Terminating holds the state for good.
	skippedAuthenticatorMetric      = "d8_user_authn_dex_authenticator_skipped"
	skippedAuthenticatorMetricGroup = "d8_user_authn_dex_authenticator_skipped"
)

// applicationNamespace is a namespace an authenticator can be rendered into. Only the two fields
// that decide that are kept: the snapshot holds one entry per namespace in the cluster.
type applicationNamespace struct {
	Name          string `json:"name"`
	IsTerminating bool   `json:"isTerminating"`
}

func applyApplicationNamespaceFilter(obj *unstructured.Unstructured) (go_hook.FilterResult, error) {
	phase, _, err := unstructured.NestedString(obj.Object, "status", "phase")
	if err != nil {
		return nil, fmt.Errorf("cannot get status.phase from namespace %s: %v", obj.GetName(), err)
	}

	return applicationNamespace{
		Name:          obj.GetName(),
		IsTerminating: phase == string(v1.NamespaceTerminating),
	}, nil
}

var _ = sdk.RegisterFunc(&go_hook.HookConfig{
	Queue: "/modules/user-authn",
	Kubernetes: []go_hook.KubernetesConfig{
		{
			Name:       "authenticators",
			ApiVersion: "deckhouse.io/v2alpha1",
			Kind:       "DexAuthenticator",
			FilterFunc: applyDexAuthenticatorFilter,
		},
		{
			Name:       "namespaces",
			ApiVersion: "v1",
			Kind:       "Namespace",
			FilterFunc: applyApplicationNamespaceFilter,
		},
		{
			Name:       "credentials",
			ApiVersion: "v1",
			Kind:       "Secret",
			LabelSelector: &metav1.LabelSelector{
				MatchLabels: map[string]string{
					"app":  "dex-authenticator",
					"name": "credentials",
				},
			},
			FilterFunc: applyDexAuthenticatorSecretFilter,
		},
		{
			Name:       "kubernetesClientSecret",
			ApiVersion: "v1",
			Kind:       "Secret",
			NamespaceSelector: &types.NamespaceSelector{
				NameSelector: &types.NameSelector{
					MatchNames: []string{kubernetesDexClientAppSecretNamespace},
				},
			},
			NameSelector: &types.NameSelector{
				MatchNames: []string{kubernetesDexClientAppSecretName},
			},
			FilterFunc: applyKubernetesSecretFilter,
		},
	},
}, getDexAuthenticator)

// sharedKubernetesClientSecret returns the secret of the privileged kubernetes OAuth2Client as it
// exists in the cluster.
//
// It deliberately reads this hook's own snapshot instead of kubernetesDexClientAppSecretPath: that
// values path is written by kubernetesDexClientAppSecret, which runs in the "main" queue while this
// hook runs in "/modules/user-authn", so nothing orders the two and the value may still be absent
// here on a cold start. The cluster Secret is also the authoritative source, since it is the object
// whose content was copied into the application namespaces.
//
// An empty result means the shared secret does not exist in the cluster, so no authenticator can be
// carrying it and there is nothing to migrate.
func sharedKubernetesClientSecret(input *go_hook.HookInput) (string, error) {
	snapshots := input.Snapshots.Get("kubernetesClientSecret")
	if len(snapshots) == 0 {
		return "", nil
	}

	var secretContent []byte
	if err := snapshots[0].UnmarshalTo(&secretContent); err != nil {
		return "", fmt.Errorf("cannot convert kubernetes client secret to bytes: failed to unmarshal 'kubernetesClientSecret' snapshot: %w", err)
	}

	return string(secretContent), nil
}

// renderableNamespaces returns the namespaces an authenticator can be rendered into, and whether
// the answer is usable at all.
//
// A namespace that is gone, or that is terminating, accepts no new objects: the API server refuses
// every create in it. Keeping an authenticator of such a namespace in the values makes the whole
// module release fail on that one object, and the failing ModuleRun then sits at the head of the
// main queue and retries, which stops every other module from being applied.
//
// The second return value is false when the snapshot carries no namespace at all. In a cluster that
// does not happen: shell-operator lists every binding synchronously while enabling it, before the
// Synchronization run, and a cluster cannot lose its last namespace afterwards. The guard is
// insurance for the day that assumption breaks somewhere: an empty snapshot then means "do not
// filter" instead of "drop every authenticator and delete the objects of healthy namespaces". Tests
// that declare no Namespace objects take this branch.
func renderableNamespaces(input *go_hook.HookInput) (map[string]struct{}, bool, error) {
	snapshots := input.Snapshots.Get("namespaces")
	if len(snapshots) == 0 {
		return nil, false, nil
	}

	renderable := make(map[string]struct{}, len(snapshots))
	for namespace, err := range sdkobjectpatch.SnapshotIter[applicationNamespace](snapshots) {
		if err != nil {
			return nil, false, fmt.Errorf("cannot convert namespace: failed to iterate over 'namespaces' snapshot: %w", err)
		}

		if namespace.IsTerminating {
			continue
		}

		renderable[namespace.Name] = struct{}{}
	}

	return renderable, true, nil
}

func getDexAuthenticator(_ context.Context, input *go_hook.HookInput) error {
	authenticators := input.Snapshots.Get("authenticators")
	credentials := input.Snapshots.Get("credentials")

	credentialsByID := make(map[string]Credentials, len(credentials))

	for dexSecret, err := range sdkobjectpatch.SnapshotIter[DexAuthenticatorSecret](credentials) {
		if err != nil {
			return fmt.Errorf("cannot convert dex authenticator secret: failed to iterate over 'credentials' snapshot: %w", err)
		}

		credentialsByID[dexSecret.ID] = dexSecret.Credentials
	}

	// Authenticators created before the templates stopped copying the kubernetes OAuth2Client
	// secret into the application namespace carry that shared secret in their credentials
	// Secret, and the "credentials" snapshot above reads it straight back into appDexSecret.
	// Keep it to detect and rotate those, otherwise the shared secret would never leave the
	// application namespace.
	sharedClientSecret, err := sharedKubernetesClientSecret(input)
	if err != nil {
		return err
	}

	withHTTPRoutes := templatesRenderHTTPRoutes(input.Values)

	renderable, namespacesKnown, err := renderableNamespaces(input)
	if err != nil {
		return err
	}
	input.MetricsCollector.Expire(skippedAuthenticatorMetricGroup)

	dexAuthenticators := make([]DexAuthenticator, 0, len(authenticators))
	// Build computed names map: key "<name>@<namespace>" => {name, truncated, hash}
	namesMap := make(map[string]interface{})

	for dexAuthenticator, err := range sdkobjectpatch.SnapshotIter[DexAuthenticator](authenticators) {
		if err != nil {
			return fmt.Errorf("cannot convert dex authenticaor: failed to iterate over 'authenticators' snapshot: %w", err)
		}

		if _, alive := renderable[dexAuthenticator.Namespace]; namespacesKnown && !alive {
			// The namespace is terminating: the authenticator is still being deleted with it, or a
			// finalizer holds it and the namespace never finishes. The two snapshots are also fed by
			// independent informers, so for a moment the namespace may already be gone here while
			// the authenticator is still in its snapshot. Either way the release must not carry it.
			// The metric drives the alert; the log line repeats on every run and is a detail.
			input.MetricsCollector.Set(skippedAuthenticatorMetric, 1, map[string]string{
				"name":      dexAuthenticator.Name,
				"namespace": dexAuthenticator.Namespace,
			}, metrics.WithGroup(skippedAuthenticatorMetricGroup))
			input.Logger.Info("Skipping DexAuthenticator of a namespace that accepts no objects",
				slog.String("dexauthenticator", dexAuthenticator.Name),
				slog.String("namespace", dexAuthenticator.Namespace))

			continue
		}

		// The template names the credentials Secret after the truncated name when the full one is longer
		// than 63 characters, so look the Secret up under that name first. The full name still finds a
		// Secret written before names were truncated.
		fullSecretName := fmt.Sprintf("dex-authenticator-%s", dexAuthenticator.Name)
		safeSecretName, secretTruncated, secretHash := SafeDNS1123Name(fullSecretName)
		existedCredentials, ok := credentialsByID[safeSecretName+"@"+dexAuthenticator.Namespace]
		if !ok {
			existedCredentials, ok = credentialsByID[fullSecretName+"@"+dexAuthenticator.Namespace]
		}
		if !ok {
			existedCredentials = Credentials{
				AppDexSecret: pwgen.AlphaNum(20),
				CookieSecret: pwgen.AlphaNum(24),
			}
		}

		// Migrate all cookie secret from 20 bytes length to 24 bytes
		if len(existedCredentials.CookieSecret) < 24 {
			existedCredentials.CookieSecret = pwgen.AlphaNum(24)
		}

		// Migrate authenticators that reuse the shared kubernetes client secret to their own one.
		// The non-empty guard keeps an authenticator whose credentials Secret carries no
		// client-secret from being rotated against an absent shared secret.
		if sharedClientSecret != "" && existedCredentials.AppDexSecret == sharedClientSecret {
			existedCredentials.AppDexSecret = pwgen.AlphaNum(20)
			// Rotating logs every user of this authenticator out and rolls its pods, so make the
			// upgrade traceable in the Deckhouse log.
			input.Logger.Warn("Rotating DexAuthenticator client secret that reused the shared kubernetes client secret",
				slog.String("dexauthenticator", dexAuthenticator.Name),
				slog.String("namespace", dexAuthenticator.Namespace))
		}

		if raw := dexAuthenticator.AllowAccessToKubernetesAnnotation; raw != nil {
			allowed, err := strconv.ParseBool(*raw)
			if err != nil {
				// Fail closed: a value nobody can read as a boolean must not hand out
				// tokens the kube-apiserver accepts.
				allowed = false
				input.Logger.Warn("Ignoring invalid allow-access-to-kubernetes annotation",
					slog.String("dexauthenticator", dexAuthenticator.Name),
					slog.String("namespace", dexAuthenticator.Namespace),
					slog.String("annotation", dexAuthenticatorAllowAccessToKubernetesAnnotation),
					slog.String("value", *raw))
			}

			dexAuthenticator.AllowAccessToKubernetes = allowed
		}

		// A sign-out address a route cannot take would fail the release of the module: the
		// application is rendered without that sign-out route, and the log tells why.
		for _, unroutable := range unroutableSignOutURLs(dexAuthenticator.Spec, withHTTPRoutes) {
			input.Logger.Warn("Ignoring signOutURL of a DexAuthenticator application: the route does not take it as a path",
				slog.String("dexauthenticator", dexAuthenticator.Name),
				slog.String("namespace", dexAuthenticator.Namespace),
				slog.String("domain", unroutable.domain),
				slog.String("sign_out_url", unroutable.signOutURL),
				slog.String("reason", unroutable.problem))
		}

		dexAuthenticator.Credentials = existedCredentials
		dexAuthenticators = append(dexAuthenticators, dexAuthenticator)

		// Compute safe base resource name
		full := fmt.Sprintf("%s-dex-authenticator", dexAuthenticator.Name)
		safeName, truncated, hash5 := SafeDNS1123Name(full)

		ingressNames := make(map[string]map[string]interface{})
		signOutIngressNames := make(map[string]map[string]interface{})

		if applications, found, _ := unstructured.NestedSlice(dexAuthenticator.Spec, "applications"); found {
			for i, app := range applications {
				appMap, ok := app.(map[string]interface{})
				if !ok {
					continue
				}
				domain, ok := appMap["domain"].(string)
				if !ok {
					continue
				}

				var nameSuffix string
				if i > 0 {
					h := sha256.Sum256([]byte(domain))
					hashedDomain := hex.EncodeToString(h[:])[:8]
					nameSuffix = fmt.Sprintf("-%s", hashedDomain)
				}

				// Main ingress
				fullIngressName := fmt.Sprintf("%s%s-dex-authenticator", dexAuthenticator.Name, nameSuffix)
				safeIngressName, ingTruncated, ingHash := SafeDNS1123Name(fullIngressName)
				ingressNames[fmt.Sprintf("%d", i)] = map[string]interface{}{
					"name":      safeIngressName,
					"truncated": ingTruncated,
					"hash":      ingHash,
				}

				// SignOut ingress
				if signOutURL, found, _ := unstructured.NestedString(appMap, "signOutURL"); found && signOutURL != "" {
					fullSignOutIngressName := fmt.Sprintf("%s-sign-out", fullIngressName)
					safeSignOutIngressName, signOutTruncated, signOutHash := SafeDNS1123Name(fullSignOutIngressName)
					signOutIngressNames[fmt.Sprintf("%d", i)] = map[string]interface{}{
						"name":      safeSignOutIngressName,
						"truncated": signOutTruncated,
						"hash":      signOutHash,
					}
				}
			}
		}

		namesMap[dexAuthenticator.ID] = map[string]interface{}{
			"name":                safeName,
			"truncated":           truncated,
			"hash":                hash5,
			"secretName":          safeSecretName,
			"secretTruncated":     secretTruncated,
			"secretHash":          secretHash,
			"ingressNames":        ingressNames,
			"signOutIngressNames": signOutIngressNames,
		}
	}

	input.Values.Set("userAuthn.internal.dexAuthenticatorCRDs", dexAuthenticators)
	input.Values.Set("userAuthn.internal.dexAuthenticatorNames", namesMap)
	setDexAuthenticatorTelemetry(input.MetricsCollector, dexAuthenticators)
	return nil
}

const dexAuthenticatorsTelemetryGroup = "d8_telemetry_user_authn_dex_authenticators"

var (
	// dexAuthenticatorsTelemetryMetric counts the rendered authenticators by the labels of
	// dexAuthenticatorTelemetryKey.
	dexAuthenticatorsTelemetryMetric = telemetry.WrapName("user_authn_dex_authenticators")
	// dexAuthenticatorApplicationsTelemetryMetric counts their applications (domains) by origin.
	dexAuthenticatorApplicationsTelemetryMetric = telemetry.WrapName("user_authn_dex_authenticator_applications")
)

// dexAuthenticatorTelemetryKey is the label set of dexAuthenticatorsTelemetryMetric. All values are
// low-cardinality: the metric tells how many authenticators the fleet runs and of what kind.
type dexAuthenticatorTelemetryKey struct {
	origin           string
	highAvailability string
	signOut          string
	kubernetesAccess string
}

// setDexAuthenticatorTelemetry exports the counts of the rendered authenticators for flant-pricing,
// which collects every d8_telemetry_ metric.
func setDexAuthenticatorTelemetry(collector sdkpkg.MetricsCollector, dexAuthenticators []DexAuthenticator) {
	collector.Expire(dexAuthenticatorsTelemetryGroup)

	authenticators := make(map[dexAuthenticatorTelemetryKey]float64)
	applications := map[string]float64{"module": 0, "user": 0}
	for _, dexAuthenticator := range dexAuthenticators {
		origin := "user"
		if dexAuthenticator.IsCreatedByModule {
			origin = "module"
		}

		highAvailability := "unset"
		if value, found, _ := unstructured.NestedBool(dexAuthenticator.Spec, "highAvailability"); found {
			highAvailability = strconv.FormatBool(value)
		}

		signOut := false
		apps, _, _ := unstructured.NestedSlice(dexAuthenticator.Spec, "applications")
		for _, app := range apps {
			appMap, ok := app.(map[string]interface{})
			if !ok {
				continue
			}
			if signOutURL, _, _ := unstructured.NestedString(appMap, "signOutURL"); signOutURL != "" {
				signOut = true
			}
		}

		key := dexAuthenticatorTelemetryKey{
			origin:           origin,
			highAvailability: highAvailability,
			signOut:          strconv.FormatBool(signOut),
			kubernetesAccess: strconv.FormatBool(dexAuthenticator.AllowAccessToKubernetes),
		}
		authenticators[key]++
		applications[origin] += float64(len(apps))
	}

	for key, count := range authenticators {
		collector.Set(dexAuthenticatorsTelemetryMetric, count, map[string]string{
			"origin":            key.origin,
			"high_availability": key.highAvailability,
			"sign_out":          key.signOut,
			"kubernetes_access": key.kubernetesAccess,
		}, metrics.WithGroup(dexAuthenticatorsTelemetryGroup))
	}
	for origin, count := range applications {
		collector.Set(dexAuthenticatorApplicationsTelemetryMetric, count, map[string]string{
			"origin": origin,
		}, metrics.WithGroup(dexAuthenticatorsTelemetryGroup))
	}
}

var (
	notAllowedRegexp = regexp.MustCompile("[^a-z0-9-]+")
	multiDashRegexp  = regexp.MustCompile("-+")
)

// SafeDNS1123Name normalizes and truncates name to DNS-1123 and length <=63.
// If truncation happens, "-<hash5>" is appended, where hash5 is first 5 hex of sha256(original).
func SafeDNS1123Name(fullOriginalName string) (string, bool, string) {
	// If base name length is within limit, keep it exactly as is.
	if len(fullOriginalName) <= 63 {
		return fullOriginalName, false, ""
	}

	// Normalize only when we have to truncate.
	normalized := strings.ToLower(fullOriginalName)
	normalized = notAllowedRegexp.ReplaceAllString(normalized, "-")
	normalized = multiDashRegexp.ReplaceAllString(normalized, "-")
	normalized = strings.Trim(normalized, "-")

	// Compute hash only if needed later.
	if len(normalized) <= 63 {
		return normalized, false, ""
	}

	fullHash := stringsutil.Sha256Encode(fullOriginalName)
	hash5 := fullHash[:5]

	base := normalized[:57]
	base = strings.TrimRight(base, "-")
	safe := base + "-" + hash5
	return safe, true, hash5
}
