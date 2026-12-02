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

package dexauthenticator

import (
	"strings"
	"testing"

	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"user-authn-controller/internal/controller"
)

func TestSignOutProblem(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name string
		path string
		// ingress and httpRoute are parts of the expected problem for each kind of route, empty
		// when the route takes the path.
		ingress   string
		httpRoute string
	}{
		{name: "a path", path: "/logout"},
		{name: "the root", path: "/"},
		{name: "allowed characters", path: "/a-b_c.d~e!$&'()*+,;=:@/%D0%B2"},
		{name: "a URL", path: "https://app.example.com/logout", ingress: "does not start with /", httpRoute: "does not start with /"},
		{name: "no leading slash", path: "logout", ingress: "does not start with /", httpRoute: "does not start with /"},
		{name: "a query", path: "/logout?next=%2Fhome", httpRoute: "characters"},
		{name: "a fragment", path: "/logout#top", httpRoute: "characters"},
		{name: "a space", path: "/log out", httpRoute: "characters"},
		{name: "not ASCII", path: "/café", httpRoute: "characters"},
		{name: "a bad escape", path: "/logout%zz", httpRoute: "characters"},
		{name: "a double slash", path: "/a//b", httpRoute: "//"},
		{name: "a dot segment", path: "/a/./b", httpRoute: "/./"},
		{name: "a dot-dot segment", path: "/a/../b", httpRoute: "/../"},
		{name: "an escaped slash", path: "/a%2fb", httpRoute: "%2F"},
		{name: "an escaped slash in capitals", path: "/a%2Fb", httpRoute: "%2F"},
		{name: "a trailing dot", path: "/a/.", httpRoute: "ends with"},
		{name: "a trailing dot-dot", path: "/a/..", httpRoute: "ends with"},
		{name: "the longest HTTPRoute path", path: "/" + strings.Repeat("a", maxHTTPRoutePathLength-1)},
		{name: "too long for an HTTPRoute", path: "/" + strings.Repeat("a", maxHTTPRoutePathLength), httpRoute: "at most 1024"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			for _, kind := range []struct {
				httpRoute bool
				want      string
			}{{false, tt.ingress}, {true, tt.httpRoute}} {
				got := signOutProblem(tt.path, kind.httpRoute)
				if (got == "") != (kind.want == "") || !strings.Contains(got, kind.want) {
					t.Errorf("signOutProblem(%q, httpRoute %v) = %q, want %q", tt.path, kind.httpRoute, got, kind.want)
				}
			}
		})
	}
}

// TestReconcile_SignOutAddressNoRouteTakes: an object stored with a sign-out address the API
// server would refuse in a route gets all its other objects, so that users still sign in, and a
// condition that names the address. Before the check the refused route stopped the reconcile,
// and the rule of an HTTPRoute took the sign-in route of the application down with it.
func TestReconcile_SignOutAddressNoRouteTakes(t *testing.T) {
	t.Parallel()

	withGatewayAPI := testSettings
	withGatewayAPI.GatewayAPI = true
	signOut := signOutRouteName("app", 0, "app.example.com").name

	ingressObject := func(signOutURL string) *unstructured.Unstructured {
		obj := authenticatorObject("shop", "app", 0, "app.example.com")
		spec, _ := obj.Object["spec"].(map[string]any)
		spec["signOutURL"] = signOutURL
		return obj
	}
	httpRouteObject := func(signOutURL string) *unstructured.Unstructured {
		obj := ingressObject(signOutURL)
		spec, _ := obj.Object["spec"].(map[string]any)
		delete(spec, "applicationIngressClassName")
		spec["gatewayAPI"] = map[string]any{"applicationHTTPRouteListenerSetName": "public"}
		return obj
	}
	httpRouteRules := func(t *testing.T, env *testEnv) []any {
		t.Helper()
		route := controller.Object(HTTPRouteGVK)
		if !env.exists(route, "shop", shopService) {
			t.Fatal("no HTTPRoute: the application cannot sign in")
		}
		rules, _, _ := unstructured.NestedSlice(route.Object, "spec", "rules")
		return rules
	}

	t.Run("an Ingress and a URL", func(t *testing.T) {
		t.Parallel()

		env := newTestEnv(t, testSettings, false, ingressObject("https://app.example.com/logout"))
		env.buildTables()
		env.load()
		if _, err := env.reconcile(shopApp); err != nil {
			t.Fatalf("the reconcile returned %v: it would be retried for nothing", err)
		}

		if !env.exists(&networkingv1.Ingress{}, "shop", shopService) {
			t.Error("no Ingress of the sign-in")
		}
		if env.exists(&networkingv1.Ingress{}, "shop", signOut) {
			t.Error("an Ingress of the sign-out address the API server refuses")
		}
		got := env.condition(shopApp)
		if got.Status != metav1.ConditionFalse || got.Reason != ReasonInvalidRecord ||
			!strings.Contains(got.Message, `"https://app.example.com/logout"`) ||
			!strings.Contains(got.Message, "app.example.com is not used: it does not start with /") {
			t.Errorf("condition = %+v, want %s naming the address", got, ReasonInvalidRecord)
		}
		if len(env.legacyLeft("shop")) > 0 {
			t.Errorf("the dex-authenticator of the object is left: %v", env.legacyLeft("shop"))
		}

		// The address is fixed: the route is made and the object is served.
		live := controller.Object(controller.DexAuthenticatorGVK)
		env.exists(live, "shop", "app")
		spec, _ := live.Object["spec"].(map[string]any)
		spec["signOutURL"] = "/logout"
		live.SetGeneration(live.GetGeneration() + 1)
		if err := env.client.Update(t.Context(), live); err != nil {
			t.Fatal(err)
		}
		env.serve(shopApp)
		if !env.exists(&networkingv1.Ingress{}, "shop", signOut) {
			t.Error("no Ingress of the fixed sign-out address")
		}
	})

	// The path type of the sign-out Ingress takes a query: such an Ingress never matches a request,
	// but the API server takes it, and the controller does not change what it made before.
	t.Run("an Ingress and a query", func(t *testing.T) {
		t.Parallel()

		env := newTestEnv(t, testSettings, false, ingressObject("/logout?next=x"))
		env.serve(shopApp)
		if !env.exists(&networkingv1.Ingress{}, "shop", signOut) {
			t.Error("no Ingress of the sign-out address")
		}
	})

	t.Run("an HTTPRoute and a query", func(t *testing.T) {
		t.Parallel()

		env := newTestEnv(t, withGatewayAPI, true, httpRouteObject("/logout?next=x"))
		env.buildTables()
		env.load()
		if _, err := env.reconcile(shopApp); err != nil {
			t.Fatalf("the reconcile returned %v", err)
		}

		if rules := httpRouteRules(t, env); len(rules) != 1 {
			t.Errorf("the HTTPRoute has %d rules, want the one of the sign-in", len(rules))
		}
		got := env.condition(shopApp)
		if got.Reason != ReasonInvalidRecord || !strings.Contains(got.Message, `"/logout?next=x"`) ||
			!strings.Contains(got.Message, "an HTTPRoute takes a path of the characters") {
			t.Errorf("condition = %+v, want %s naming the address", got, ReasonInvalidRecord)
		}
	})

	t.Run("an HTTPRoute and a path", func(t *testing.T) {
		t.Parallel()

		env := newTestEnv(t, withGatewayAPI, true, httpRouteObject("/logout"))
		env.serve(shopApp)
		rules := httpRouteRules(t, env)
		if len(rules) != 2 {
			t.Fatalf("the HTTPRoute has %d rules, want the sign-in and the sign-out", len(rules))
		}
		matches, _, _ := unstructured.NestedSlice(asMap(rules[1]), "matches")
		if path, _, _ := unstructured.NestedString(asMap(matches[0]), "path", "value"); path != "/logout" {
			t.Errorf("the sign-out rule matches %q", path)
		}
	})
}
