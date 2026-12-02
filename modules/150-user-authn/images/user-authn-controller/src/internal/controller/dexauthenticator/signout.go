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
	"fmt"
	"regexp"
	"strings"
)

// maxHTTPRoutePathLength is the longest path an HTTPRoute takes.
const maxHTTPRoutePathLength = 1024

// httpRoutePathCharacters are the characters a path prefix of an HTTPRoute may have: the rule
// of the HTTPRoute CRD of the Gateway API.
var httpRoutePathCharacters = regexp.MustCompile(`^(?:[-A-Za-z0-9/._~!$&'()*+,;=:@]|%[0-9a-fA-F]{2})+$`)

// signOutProblem tells why a route cannot lead the sign-out address path of an application, and
// is empty when it can. The API server refuses a route with such a path, and the sign-out rule of
// an HTTPRoute is in the object that leads the sign-in too: without the check one bad address
// would cost the application its sign-in.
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

// routedByIngress reports whether the application app of an object gets Ingress objects.
func routedByIngress(app Application, record *Record, settings Settings) bool {
	return settings.IngressEnabled && app.IngressClassName != "" && served(record, app.Domain)
}

// routedByHTTPRoute reports whether the application app of an object gets an HTTPRoute.
func routedByHTTPRoute(app Application, record *Record, settings Settings) bool {
	return settings.GatewayAPI && app.ListenerSet.Name != "" && served(record, app.Domain)
}

// unusedSignOuts are the messages about the sign-out addresses of the applications of an object
// that no route leads to, because a route cannot take them. withHTTPRoutes tells that the cluster
// has HTTPRoute objects.
func unusedSignOuts(a Authenticator, record *Record, settings Settings, withHTTPRoutes bool) []string {
	var messages []string
	for _, app := range a.Applications {
		if app.SignOutURL == "" {
			continue
		}
		problem := ""
		if routedByIngress(app, record, settings) {
			problem = signOutProblem(app.SignOutURL, false)
		}
		if problem == "" && withHTTPRoutes && routedByHTTPRoute(app, record, settings) {
			problem = signOutProblem(app.SignOutURL, true)
		}
		if problem != "" {
			messages = append(messages, fmt.Sprintf("the sign-out address %q of the application %s is not used: %s", app.SignOutURL, app.Domain, problem))
		}
	}
	return messages
}
