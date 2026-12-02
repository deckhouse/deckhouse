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
	"fmt"
	"regexp"
	"strings"

	"github.com/tidwall/gjson"
)

// maxHTTPRoutePathLength is the longest path an HTTPRoute takes.
const maxHTTPRoutePathLength = 1024

// httpRoutePathCharacters are the characters a path prefix of an HTTPRoute may have: the rule
// of the HTTPRoute CRD of the Gateway API.
var httpRoutePathCharacters = regexp.MustCompile(`^(?:[-A-Za-z0-9/._~!$&'()*+,;=:@]|%[0-9a-fA-F]{2})+$`)

// unroutableSignOut is a sign-out address a route of an application cannot take, and why.
type unroutableSignOut struct {
	domain     string
	signOutURL string
	problem    string
}

// signOutProblem tells why a route cannot lead the sign-out address path of an application, and
// is empty when it can.
//
// The path of the sign-out Ingress is ImplementationSpecific: the API server only wants it to
// start with "/". An HTTPRoute takes a path prefix by the rules of the Gateway API, which refuse
// a query and a fragment as well.
func signOutProblem(path string, httpRoute bool) string {
	if !strings.HasPrefix(path, "/") {
		return "it does not start with /"
	}
	if !httpRoute {
		return ""
	}
	switch {
	case len(path) > maxHTTPRoutePathLength:
		return fmt.Sprintf("an HTTPRoute takes a path of at most %d characters", maxHTTPRoutePathLength)
	case !httpRoutePathCharacters.MatchString(path):
		return "an HTTPRoute takes a path of the characters A-Z, a-z, 0-9, -._~!$&'()*+,;=:@/ and %XX escapes only"
	case strings.Contains(path, "//"), strings.Contains(path, "/./"), strings.Contains(path, "/../"),
		strings.Contains(strings.ToLower(path), "%2f"), strings.HasSuffix(path, "/."), strings.HasSuffix(path, "/.."):
		return "an HTTPRoute does not take //, /./, /../ or %2F in a path, nor a path that ends with /. or /.."
	}
	return ""
}

// unroutableSignOutURLs tells about the sign-out addresses of the applications of a
// DexAuthenticator spec that one of their routes cannot take. The templates render all the
// DexAuthenticator objects in the release of the module, and the API server refuses a route with
// such a path: one object stored before the CRD checked the address would fail the release of the
// whole module.
//
// An address the sign-out Ingress cannot take is removed from the spec, so the templates render
// no such Ingress. An address an HTTPRoute cannot take stays: templates/dex-authenticator/httproute.yaml
// leaves out the sign-out rule itself, by the condition it renders the HTTPRoute on, which the
// hook does not see as it is at the render. withHTTPRoutes is the hook's view of that condition,
// for the log only.
func unroutableSignOutURLs(spec map[string]interface{}, withHTTPRoutes bool) []unroutableSignOut {
	applications, _ := spec["applications"].([]interface{})
	var found []unroutableSignOut
	for _, item := range applications {
		app, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		signOutURL, _ := app["signOutURL"].(string)
		if signOutURL == "" {
			continue
		}
		domain, _ := app["domain"].(string)

		if class, _ := app["ingressClassName"].(string); class != "" {
			if problem := signOutProblem(signOutURL, false); problem != "" {
				found = append(found, unroutableSignOut{domain: domain, signOutURL: signOutURL, problem: problem})
				delete(app, "signOutURL")
				continue
			}
		}
		gatewayAPI, _ := app["gatewayAPI"].(map[string]interface{})
		if listenerSet, _ := gatewayAPI["httpRouteListenerSetName"].(string); withHTTPRoutes && listenerSet != "" {
			if problem := signOutProblem(signOutURL, true); problem != "" {
				found = append(found, unroutableSignOut{domain: domain, signOutURL: signOutURL, problem: problem})
			}
		}
	}
	return found
}

// httpRouteCRD is the CRD of the HTTPRoute objects in global.discovery.gatewayAPICRDs.
const httpRouteCRD = "httproutes.gateway.networking.k8s.io"

// valuesReader reads the values of the module and the global ones.
type valuesReader interface {
	Get(path string) gjson.Result
}

// templatesRenderHTTPRoutes tells whether the templates render the HTTPRoute objects of the
// DexAuthenticator applications, by the condition of templates/dex-authenticator/httproute.yaml:
// the Gateway API is on (userAuthn.gatewayAPI.enabled, else global.modules.gatewayAPI.enabled,
// else on), and the cluster serves HTTPRoute.
func templatesRenderHTTPRoutes(values valuesReader) bool {
	enabled := true
	if global := values.Get("global.modules.gatewayAPI.enabled"); global.Exists() {
		enabled = global.Bool()
	}
	if module := values.Get("userAuthn.gatewayAPI.enabled"); module.Exists() {
		enabled = module.Bool()
	}
	if !enabled {
		return false
	}

	for _, crd := range values.Get("global.discovery.gatewayAPICRDs").Array() {
		if crd.Get("name").String() != httpRouteCRD {
			continue
		}
		for _, version := range crd.Get("versions").Array() {
			if version.Get("served").Bool() {
				return true
			}
		}
	}
	return false
}
