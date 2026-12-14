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

package tokenexchangeprovider

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"user-authn-controller/internal/controller"
	"user-authn-controller/internal/naming"
)

// names are the name spaces a provider gives its subjects: the prefix of the user name the API
// server takes (the email, which is the user name unless identity.email is set) and the prefixes
// of the groups. A provider that issues names without a prefix has no user name prefix; its groups
// may have one or not.
type names struct {
	user      string
	isTrusted bool
	groups    []string
}

func namesOf(spec Spec) names {
	n := names{user: spec.Identity.Username.Prefix, isTrusted: spec.isTrusted()}
	if spec.Identity.Email != nil {
		n.user = spec.Identity.Email.Prefix
	}
	if n.isTrusted {
		n.user = ""
	}
	for _, g := range spec.Identity.Groups {
		n.groups = append(n.groups, g.Prefix)
	}
	return n
}

// namesOfConfig returns the names a connector config gives.
func namesOfConfig(config connectorConfig) names {
	if config.TrustedIdentity != nil {
		n := names{isTrusted: true}
		for _, g := range config.TrustedIdentity.Groups {
			n.groups = append(n.groups, g.Prefix)
		}
		return n
	}
	identity := Identity{Email: config.Identity.Email, Groups: config.Identity.Groups}
	if config.Identity.Username != nil {
		identity.Username = *config.Identity.Username
	}
	return namesOf(Spec{Identity: identity})
}

// overlap reports whether two prefixes can produce the same name: equal ones, or one that the
// other starts with. The schema requires every prefix and its colon.
func overlap(a, b string) bool {
	return strings.HasPrefix(a, b) || strings.HasPrefix(b, a)
}

// conflict describes where two providers can name a subject alike, or returns "".
//
// The user names of a provider without a prefix are not compared, and neither are groups without
// a prefix: such a name is whatever its issuer vouches for, and Dex refuses one that starts with a
// prefix of another provider (foreignPrefixes in the config of the connector). Two providers
// without a prefix may give the same name: that is the same person, as for two DexProviders.
func conflict(a, b names) string {
	if !a.isTrusted && !b.isTrusted && overlap(a.user, b.user) {
		return fmt.Sprintf("user name prefix %q", a.user)
	}
	for _, ga := range a.groups {
		for _, gb := range b.groups {
			if ga != "" && gb != "" && overlap(ga, gb) {
				return fmt.Sprintf("group prefix %q", ga)
			}
		}
	}
	return ""
}

// foreignPrefixes returns the prefixes, sorted and unique, of every provider but self: of its spec
// in any state and of the connectors Dex serves for it, which keep the names of a spec that turned
// invalid. Dex refuses a name of the connector of self that starts with one of them. A prefix that
// overlaps one of own, the group prefixes of self, is left out: the two providers conflict, and
// whichever of them is later has no connector, so the names belong to self or to nobody.
func foreignPrefixes(self string, own []string, providers, connectors []unstructured.Unstructured) []string {
	var prefixes []string
	for i := range providers {
		if providers[i].GetName() == self {
			continue
		}
		if spec, err := Decode(&providers[i]); err == nil {
			prefixes = append(prefixes, identityPrefixes(spec.Identity)...)
		}
	}
	for i := range connectors {
		if connectors[i].GetLabels()[ProviderLabel] == self {
			continue
		}
		if config, err := decodeConnectorConfig(&connectors[i]); err == nil {
			prefixes = append(prefixes, configPrefixes(config)...)
		}
	}
	prefixes = slices.DeleteFunc(prefixes, func(p string) bool {
		return slices.ContainsFunc(own, func(o string) bool { return o != "" && overlap(o, p) })
	})
	if len(prefixes) == 0 {
		return nil
	}
	slices.Sort(prefixes)
	return slices.Compact(prefixes)
}

// foreignPrefixes lists the providers and their connectors from the cache for foreignPrefixes.
func (r *Reconciler) foreignPrefixes(ctx context.Context, self string, own []string) ([]string, error) {
	providers := controller.List(controller.TokenExchangeProviderGVK)
	if err := r.client.List(ctx, providers); err != nil {
		return nil, fmt.Errorf("list TokenExchangeProviders: %w", err)
	}
	connectors := controller.List(controller.ConnectorGVK)
	if err := r.client.List(ctx, connectors, client.InNamespace(naming.DexNamespace), client.HasLabels{ProviderLabel}); err != nil {
		return nil, fmt.Errorf("list connectors: %w", err)
	}
	return foreignPrefixes(self, own, providers.Items, connectors.Items), nil
}

// trustedConfig returns the config of a connector of a provider without a prefix; ok is false for
// any other connector and for a config that does not decode.
func trustedConfig(obj *unstructured.Unstructured) (connectorConfig, bool) {
	config, err := decodeConnectorConfig(obj)
	if err != nil || config.TrustedIdentity == nil {
		return connectorConfig{}, false
	}
	return config, true
}

// trustedConnectorMissing returns the provider of a connector without a prefix that does not
// refuse yet one of the user name and email prefixes (users) or group prefixes (groups) of self, or
// "". The connectors are read past the cache: a connector of self must not issue a name before
// every connector without a prefix refuses it.
//
// A prefix is refused when it is in the foreignPrefixes of the connector. A user name or email
// prefix that overlaps a group prefix of that connector needs no refusal and is not there (see
// foreignPrefixes): its user names hold no colon, and the groups under it are its own. A group
// prefix that overlaps is a conflict, which leaves the connector to only one of the two.
func (r *Reconciler) trustedConnectorMissing(ctx context.Context, self string, users, groups []string) (string, error) {
	list := controller.List(controller.ConnectorGVK)
	if err := r.reader.List(ctx, list, client.InNamespace(naming.DexNamespace), client.HasLabels{ProviderLabel}); err != nil {
		return "", fmt.Errorf("list connectors: %w", err)
	}
	for i := range list.Items {
		owner := list.Items[i].GetLabels()[ProviderLabel]
		if owner == self {
			continue
		}
		config, ok := trustedConfig(&list.Items[i])
		if !ok {
			continue
		}
		own := groupPrefixes(config.TrustedIdentity.Groups)
		for _, p := range users {
			ownGroup := slices.ContainsFunc(own, func(o string) bool { return overlap(o, p) })
			if !ownGroup && !slices.Contains(config.ForeignPrefixes, p) {
				return owner, nil
			}
		}
		for _, p := range groups {
			if !slices.Contains(config.ForeignPrefixes, p) {
				return owner, nil
			}
		}
	}
	return "", nil
}

// earlier reports whether the provider a was there before b: the older one keeps its names.
func earlier(a, b *unstructured.Unstructured) bool {
	ta, tb := a.GetCreationTimestamp(), b.GetCreationTimestamp()
	if !ta.Equal(&tb) {
		return ta.Before(&tb)
	}
	return a.GetName() < b.GetName()
}

// conflictingProvider returns the earlier provider whose names overlap any of own and where, or
// empty strings. Two issuers that give the same names would let one act as the users of the
// other, so the later provider gets no connector.
func (r *Reconciler) conflictingProvider(ctx context.Context, obj *unstructured.Unstructured, own []names) (string, string, error) {
	list := controller.List(controller.TokenExchangeProviderGVK)
	if err := r.client.List(ctx, list); err != nil {
		return "", "", fmt.Errorf("list TokenExchangeProviders: %w", err)
	}
	for i := range list.Items {
		other := &list.Items[i]
		if other.GetName() == obj.GetName() || !earlier(other, obj) {
			continue
		}
		// The earlier provider holds the names of its spec and of the connector Dex serves for it:
		// a spec that turned invalid leaves its previous connector in place.
		theirs, err := r.connectorNames(ctx, other.GetName())
		if err != nil {
			return "", "", err
		}
		if otherSpec, err := Decode(other); err == nil {
			theirs = append(theirs, namesOf(otherSpec))
		}
		for _, n := range own {
			for _, t := range theirs {
				if where := conflict(n, t); where != "" {
					return other.GetName(), where, nil
				}
			}
		}
	}
	return "", "", nil
}

// connectorNames returns the names the connectors of the provider give now, read from their
// configs in the Dex storage. A config that does not decode gives none.
func (r *Reconciler) connectorNames(ctx context.Context, name string) ([]names, error) {
	list := controller.List(controller.ConnectorGVK)
	if err := r.client.List(ctx, list, client.InNamespace(naming.DexNamespace), client.MatchingLabels{ProviderLabel: name}); err != nil {
		return nil, fmt.Errorf("list connectors of %s: %w", name, err)
	}
	var result []names
	for i := range list.Items {
		config, err := decodeConnectorConfig(&list.Items[i])
		if err != nil {
			continue
		}
		result = append(result, namesOfConfig(config))
	}
	return result, nil
}

// mapAllProviders enqueues every provider: one that appears, changes its names or goes away may
// start or end a conflict with any other, and changes the foreignPrefixes of every provider without
// a prefix.
func (r *Reconciler) mapAllProviders(ctx context.Context, _ client.Object) []reconcile.Request {
	list := controller.List(controller.TokenExchangeProviderGVK)
	if err := r.client.List(ctx, list); err != nil {
		return nil
	}
	requests := make([]reconcile.Request, 0, len(list.Items))
	for i := range list.Items {
		requests = append(requests, reconcile.Request{NamespacedName: types.NamespacedName{Name: list.Items[i].GetName()}})
	}
	return requests
}
