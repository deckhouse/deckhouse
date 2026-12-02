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
	"slices"
	"strings"
	"testing"

	"github.com/tidwall/gjson"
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

// TestUnroutableSignOutURLs: only the address the sign-out Ingress cannot take goes from the spec;
// an address an HTTPRoute cannot take stays for the template to leave out its rule, and is
// reported only while the hook sees HTTPRoute objects rendered.
func TestUnroutableSignOutURLs(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name           string
		withHTTPRoutes bool
		reported       []string
	}{
		{
			name:           "with HTTPRoute objects",
			withHTTPRoutes: true,
			reported:       []string{"a.example.com", "c.example.com", "e.example.com"},
		},
		{
			name:     "without HTTPRoute objects",
			reported: []string{"a.example.com"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			spec := map[string]interface{}{"applications": []interface{}{
				map[string]interface{}{"domain": "a.example.com", "ingressClassName": "nginx", "signOutURL": "https://a.example.com/logout"},
				map[string]interface{}{"domain": "b.example.com", "ingressClassName": "nginx", "signOutURL": "/logout"},
				map[string]interface{}{
					"domain":     "c.example.com",
					"gatewayAPI": map[string]interface{}{"httpRouteListenerSetName": "public"},
					"signOutURL": "/out?x",
				},
				map[string]interface{}{"domain": "d.example.com", "ingressClassName": "nginx"},
				map[string]interface{}{
					"domain":           "e.example.com",
					"ingressClassName": "nginx",
					"gatewayAPI":       map[string]interface{}{"httpRouteListenerSetName": "public"},
					"signOutURL":       "/log out",
				},
			}}

			var reported []string
			for _, u := range unroutableSignOutURLs(spec, tt.withHTTPRoutes) {
				reported = append(reported, u.domain)
			}
			if !slices.Equal(reported, tt.reported) {
				t.Errorf("reported the addresses of %v, want %v", reported, tt.reported)
			}
			apps, _ := spec["applications"].([]interface{})
			for i, want := range []string{"", "/logout", "/out?x", "", "/log out"} {
				app, _ := apps[i].(map[string]interface{})
				if got, _ := app["signOutURL"].(string); got != want {
					t.Errorf("application %d has signOutURL %q, want %q", i, got, want)
				}
			}
		})
	}
}

// TestTemplatesRenderHTTPRoutes follows the condition of templates/dex-authenticator/httproute.yaml.
func TestTemplatesRenderHTTPRoutes(t *testing.T) {
	t.Parallel()

	const served = `"discovery": {"gatewayAPICRDs": [{"name": "httproutes.gateway.networking.k8s.io", "versions": [{"name": "v1", "served": true}]}]}`
	for _, tt := range []struct {
		name   string
		values string
		want   bool
	}{
		{name: "served, on by default", values: `{"global": {` + served + `}}`, want: true},
		{name: "not installed", values: `{"global": {"discovery": {"gatewayAPICRDs": [{"name": "httproutes.gateway.networking.k8s.io", "versions": []}]}}}`},
		{name: "not served", values: `{"global": {"discovery": {"gatewayAPICRDs": [{"name": "httproutes.gateway.networking.k8s.io", "versions": [{"name": "v1", "served": false}]}]}}}`},
		{name: "no discovery", values: `{}`},
		{name: "off globally", values: `{"global": {"modules": {"gatewayAPI": {"enabled": false}}, ` + served + `}}`},
		{name: "off in the module", values: `{"global": {` + served + `}, "userAuthn": {"gatewayAPI": {"enabled": false}}}`},
		{
			name:   "on in the module, off globally",
			values: `{"global": {"modules": {"gatewayAPI": {"enabled": false}}, ` + served + `}, "userAuthn": {"gatewayAPI": {"enabled": true}}}`,
			want:   true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := templatesRenderHTTPRoutes(gjsonValues(tt.values)); got != tt.want {
				t.Errorf("templatesRenderHTTPRoutes(%s) = %v, want %v", tt.values, got, tt.want)
			}
		})
	}
}

// gjsonValues are values in JSON.
type gjsonValues string

func (v gjsonValues) Get(path string) gjson.Result {
	return gjson.Get(string(v), path)
}
