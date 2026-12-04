// Copyright 2026 Flant JSC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//	http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
package root_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/api/handlers/root"
	v1 "github.com/deckhouse/deckhouse/deckhouse-controller/internal/packages/api/handlers/root/v1"
)

func TestProfilerRedirectsPreserveExternalPrefix(t *testing.T) {
	router := root.NewHandler(v1.NewPublicHandler(newDeps(fakeProvider{})), rootDeps())
	for _, prefix := range []string{"", "/controller"} {
		for _, path := range []string{"/debug", "/debug/", "/debug/pprof"} {
			for _, query := range []string{"", "?x=a%2Fb&name=a%20b"} {
				t.Run(prefix+path+query, func(t *testing.T) {
					// The backend receives the path with the proxy prefix removed.
					response := get(t, router, path+query)
					require.Equal(t, http.StatusMovedPermanently, response.Code)
					location, err := url.Parse(response.Header().Get("Location"))
					require.NoError(t, err)
					require.NotEmpty(t, location.Path)
					require.False(t, location.IsAbs())
					require.Empty(t, location.Host)
					require.False(t, strings.HasPrefix(location.Path, "/"))

					externalURL, err := url.Parse("https://operator.example.test" + prefix + path + query)
					require.NoError(t, err)
					destination := externalURL.ResolveReference(location)
					require.Equal(t, prefix+"/debug/pprof/", destination.Path)
					require.Equal(t, externalURL.RawQuery, destination.RawQuery)
					require.Equal(t, externalURL.Host, destination.Host)
					require.Equal(t, externalURL.Scheme, destination.Scheme)
					require.Equal(t, http.StatusOK, get(t, router, "/debug/pprof/"+query).Code)
				})
			}
		}
	}
}

func TestProfilerHeadRedirectPreservesExternalPrefix(t *testing.T) {
	router := root.NewHandler(v1.NewPublicHandler(newDeps(fakeProvider{})), rootDeps())
	req := httptest.NewRequest(http.MethodHead, "/debug/pprof?debug=1", nil)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, req)

	require.Equal(t, http.StatusMovedPermanently, response.Code)
	require.Equal(t, "pprof/?debug=1", response.Header().Get("Location"))
}

func TestProfilerIndexLinksPreserveExternalPrefix(t *testing.T) {
	router := root.NewHandler(v1.NewPublicHandler(newDeps(fakeProvider{})), rootDeps())
	response := get(t, router, "/debug/pprof/")
	require.Equal(t, http.StatusOK, response.Code)
	links := regexp.MustCompile(`href=["']([^"']+)["']`).FindAllStringSubmatch(response.Body.String(), -1)
	require.NotEmpty(t, links)

	for _, prefix := range []string{"", "/controller"} {
		base, err := url.Parse("https://operator.example.test" + prefix + "/debug/pprof/")
		require.NoError(t, err)
		for _, link := range links {
			target, err := url.Parse(link[1])
			require.NoError(t, err)
			resolved := base.ResolveReference(target)
			require.Equal(t, base.Host, resolved.Host)
			require.True(t, strings.HasPrefix(resolved.Path, prefix+"/debug/pprof/"), link[1])
		}
	}

	profile := get(t, router, "/debug/pprof/goroutine?debug=1")
	require.Equal(t, http.StatusOK, profile.Code)
	require.Contains(t, profile.Body.String(), "goroutine profile:")
}

func TestEndpointsKeepControllerPaths(t *testing.T) {
	router := root.NewHandler(v1.NewPublicHandler(newDeps(fakeProvider{})), rootDeps())
	response := get(t, router, "/endpoints")
	require.Equal(t, http.StatusOK, response.Code)
	require.Contains(t, response.Body.String(), "GET /metrics\n")
	require.Contains(t, response.Body.String(), "GET /debug/pprof/*\n")
	require.NotContains(t, response.Body.String(), "GET /debug\n")
	require.NotContains(t, response.Body.String(), "/controller/")
	require.NotContains(t, response.Body.String(), "/api/v1/packages")
}
