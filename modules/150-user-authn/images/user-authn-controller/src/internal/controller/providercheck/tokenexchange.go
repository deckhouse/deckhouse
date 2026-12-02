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

package providercheck

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"user-authn-controller/internal/controller"
)

// Steps of the check of a TokenExchangeProvider. They follow what Dex does with the provider
// (patch 420-token-exchange): it reads the discovery document at the first exchange, refuses an
// issuer other than spec.issuer, and reads the keys from jwks_uri over https only.
const (
	stepTokenExchangeReady       = "tokenExchangeProviderReady"
	stepTokenExchangeCABundle    = "tokenExchangeCABundle"
	stepTokenExchangeCertificate = "tokenExchangeCertificate"
	stepTokenExchangeDiscovery   = "tokenExchangeDiscovery"
	stepTokenExchangeIssuerMatch = "tokenExchangeIssuerMatch"
	stepTokenExchangeJWKS        = "tokenExchangeJWKS"

	// reasonDiscoveryFailed is the reason of the Ready condition of a TokenExchangeProvider whose
	// issuer cannot be read; the discovery steps of the check show the cause themselves.
	reasonDiscoveryFailed = "DiscoveryFailed"
	conditionReady        = "Ready"
)

// TokenExchangeProviderForCheck is the TokenExchangeProvider snapshot used by the check.
type TokenExchangeProviderForCheck struct {
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              TokenExchangeProviderSpecForCheck `json:"spec"`
	// Conditions are the status conditions written by the TokenExchangeProvider controller.
	Conditions []metav1.Condition `json:"-"`
}

// TokenExchangeProviderSpecForCheck is the subset of the TokenExchangeProvider spec the check reads.
type TokenExchangeProviderSpecForCheck struct {
	Issuer string                    `json:"issuer"`
	Keys   TokenExchangeKeysForCheck `json:"keys"`
}

// TokenExchangeKeysForCheck is the source of the keys of the issuer.
type TokenExchangeKeysForCheck struct {
	Discovery *TokenExchangeDiscoveryForCheck `json:"discovery,omitempty"`
	JWKS      *TokenExchangeJWKSForCheck      `json:"jwks,omitempty"`
}

// TokenExchangeDiscoveryForCheck locates the discovery document of the issuer.
type TokenExchangeDiscoveryForCheck struct {
	URL    string `json:"url,omitempty"`
	CAData string `json:"caData,omitempty"`
}

// TokenExchangeJWKSForCheck holds the keys pinned in the provider.
type TokenExchangeJWKSForCheck struct {
	Keys []json.RawMessage `json:"keys"`
}

func decodeTokenExchangeProvider(obj *unstructured.Unstructured) (TokenExchangeProviderForCheck, error) {
	var provider TokenExchangeProviderForCheck
	if err := controller.DecodeInto(obj, &provider); err != nil {
		return TokenExchangeProviderForCheck{}, fmt.Errorf("decode tokenexchangeprovider: %w", err)
	}
	provider.Conditions = controller.ReadConditions(obj)
	return provider, nil
}

// tokenExchangeCheckName is the name of the check of a TokenExchangeProvider.
func tokenExchangeCheckName(providerName string) string {
	return tokenExchangeCheckPrefix + providerName
}

// readyStep turns the Ready condition of the provider into a step. The condition tells whether Dex
// has the connector of the provider: with PrefixConflict, InvalidSpec or ApplyError the exchange
// fails however well the issuer answers. A condition of an older generation or a missing one is not
// a failure: the TokenExchangeProvider controller has not caught up yet.
func readyStep(provider TokenExchangeProviderForCheck) DexProviderCheckStepStatus {
	step := DexProviderCheckStepStatus{Name: stepTokenExchangeReady}
	cond := meta.FindStatusCondition(provider.Conditions, conditionReady)
	switch {
	case cond == nil:
		step.Status = stepSkipped
		step.Message = "the TokenExchangeProvider controller has not reported the Ready condition yet"
	case cond.ObservedGeneration != provider.Generation:
		step.Status = stepSkipped
		step.Message = fmt.Sprintf(
			"the Ready condition is for generation %d, the provider is at generation %d; the TokenExchangeProvider controller has not processed the change yet",
			cond.ObservedGeneration, provider.Generation)
	case cond.Status == metav1.ConditionTrue:
		step.Status = stepSucceeded
		step.Message = "the provider is ready, Dex has its connector"
	case cond.Reason == reasonDiscoveryFailed:
		step.Status = stepSkipped
		step.Message = "the provider is not ready (" + reasonDiscoveryFailed + "); the discovery steps show the cause"
	default:
		step.Status = stepFailed
		step.Message = fmt.Sprintf("the provider is not ready (%s): %s", cond.Reason, cond.Message)
	}
	return step
}

// readyStepChanged reports whether the Ready step of the last check differs from the one the
// provider would give now. The condition changes without a new generation of the provider, for
// example when an earlier provider takes its names, so the check is run again without waiting for
// the hourly recheck.
func readyStepChanged(check *DexProviderCheck, provider TokenExchangeProviderForCheck) bool {
	return findStep(check.Status.Checks, stepTokenExchangeReady).Status != readyStep(provider).Status
}

// findStep returns the step named name, or a zero step.
func findStep(steps []DexProviderCheckStepStatus, name string) DexProviderCheckStepStatus {
	for _, step := range steps {
		if step.Name == name {
			return step
		}
	}
	return DexProviderCheckStepStatus{}
}

func (r *Reconciler) executeTokenExchange(ctx context.Context, provider TokenExchangeProviderForCheck) DexProviderCheckStatus {
	result := &dexProviderCheckResult{
		checks: make([]DexProviderCheckStepStatus, 0, 8),
		now:    r.now(),
	}
	result.succeed("providerExists", "TokenExchangeProvider %q found", provider.Name)
	result.acknowledgeAllWarnings, result.acknowledgedWarnings = parseAcknowledgedWarnings(provider.Annotations)

	result.checks = append(result.checks, readyStep(provider))

	r.checkDexReachability(ctx, result)
	r.checkTokenExchangeKeys(ctx, result, provider.Spec)

	return result.status(provider.Generation)
}

func (r *Reconciler) checkTokenExchangeKeys(ctx context.Context, result *dexProviderCheckResult, spec TokenExchangeProviderSpecForCheck) {
	discovery := spec.Keys.Discovery
	if discovery == nil {
		if spec.Keys.JWKS == nil {
			result.fail(stepTokenExchangeDiscovery, "spec.keys sets neither discovery nor jwks")
			return
		}
		// The TokenExchangeProvider controller validates pinned keys; a bad one shows in Ready.
		result.skip(stepTokenExchangeDiscovery, fmt.Sprintf(
			"%d keys are pinned in spec.keys.jwks; Dex reads no discovery document", len(spec.Keys.JWKS.Keys)))
		return
	}

	discoveryURL := discovery.URL
	if discoveryURL == "" {
		discoveryURL = strings.TrimSuffix(spec.Issuer, "/") + "/.well-known/openid-configuration"
	}
	checkCABundle(result, stepTokenExchangeCABundle, discovery.CAData)
	checkTLSCertificate(ctx, result, stepTokenExchangeCertificate, discoveryURL, discovery.CAData, false)

	client, err := r.http.New(TLSOptions{RootCAData: discovery.CAData, HTTPSRedirectsOnly: true})
	if err != nil {
		result.fail(stepTokenExchangeDiscovery, "cannot build HTTP client: %v", err)
		return
	}
	doc, ok := readTokenExchangeDiscovery(ctx, client, result, discoveryURL)
	if !ok {
		return
	}

	// Dex compares the issuer as it is, without trimming a slash: a token carries it in iss.
	if doc.Issuer != spec.Issuer {
		result.fail(stepTokenExchangeIssuerMatch,
			"discovery document %s names the issuer %q, not %q; Dex refuses every exchange", discoveryURL, doc.Issuer, spec.Issuer)
	} else {
		result.succeed(stepTokenExchangeIssuerMatch, "discovery document names the issuer %q", spec.Issuer)
	}

	checkTokenExchangeJWKS(ctx, client, result, doc.JWKSURI)
}

type tokenExchangeDiscoveryDocument struct {
	Issuer  string `json:"issuer"`
	JWKSURI string `json:"jwks_uri"`
}

func readTokenExchangeDiscovery(
	ctx context.Context,
	client HTTPDoer,
	result *dexProviderCheckResult,
	discoveryURL string,
) (tokenExchangeDiscoveryDocument, bool) {
	statusCode, body, err := httpGet(ctx, client, discoveryURL, "", "")
	if err != nil {
		result.failUnreachable(stepTokenExchangeDiscovery, err, "discovery document %s is not reachable: %v", discoveryURL, err)
		return tokenExchangeDiscoveryDocument{}, false
	}
	if statusCode != http.StatusOK {
		result.fail(stepTokenExchangeDiscovery, "discovery document %s returned HTTP %d", discoveryURL, statusCode)
		return tokenExchangeDiscoveryDocument{}, false
	}
	var doc tokenExchangeDiscoveryDocument
	if err := unmarshalJSON(body, &doc); err != nil {
		result.fail(stepTokenExchangeDiscovery, "discovery document %s is not valid JSON: %v", discoveryURL, err)
		return tokenExchangeDiscoveryDocument{}, false
	}
	if doc.JWKSURI == "" {
		result.fail(stepTokenExchangeDiscovery, "discovery document %s has no jwks_uri", discoveryURL)
		return tokenExchangeDiscoveryDocument{}, false
	}
	result.succeed(stepTokenExchangeDiscovery, "discovery document %s is reachable", discoveryURL)
	return doc, true
}

func checkTokenExchangeJWKS(ctx context.Context, client HTTPDoer, result *dexProviderCheckResult, jwksURI string) {
	// Dex refuses keys read over plain http: they could be swapped on the way.
	if parsed, err := url.Parse(jwksURI); err != nil || parsed.Scheme != "https" || parsed.Host == "" {
		result.fail(stepTokenExchangeJWKS, "jwks_uri %q is not an https URL; Dex refuses it", jwksURI)
		return
	}
	statusCode, body, err := httpGet(ctx, client, jwksURI, "", "")
	if err != nil {
		result.failUnreachable(stepTokenExchangeJWKS, err, "key set %s is not reachable: %v", jwksURI, err)
		return
	}
	if statusCode != http.StatusOK {
		result.fail(stepTokenExchangeJWKS, "key set %s returned HTTP %d", jwksURI, statusCode)
		return
	}
	var keys struct {
		Keys []json.RawMessage `json:"keys"`
	}
	if err := unmarshalJSON(body, &keys); err != nil {
		result.fail(stepTokenExchangeJWKS, "key set %s is not valid JSON: %v", jwksURI, err)
		return
	}
	if len(keys.Keys) == 0 {
		result.fail(stepTokenExchangeJWKS, "key set %s has no keys", jwksURI)
		return
	}
	result.succeed(stepTokenExchangeJWKS, "key set %s holds %d keys", jwksURI, len(keys.Keys))
}
