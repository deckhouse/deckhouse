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
	"bytes"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/metadata"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/rest/fake"
)

func nodeListConfig(response func(*http.Request) []byte) *rest.Config {
	client := fake.CreateHTTPClient(func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(bytes.NewReader(response(req))),
		}, nil
	})
	return &rest.Config{Host: "https://example.com", Transport: client.Transport}
}

const metadataListPrefix = `{"apiVersion":"meta.k8s.io/v1","kind":"PartialObjectMetadataList",`

func TestCountNodes(t *testing.T) {
	for _, tc := range []struct {
		name  string
		pages []string
		want  int
	}{
		{"empty", []string{metadataListPrefix + `"items":[]}`}, 0},
		{"remaining count", []string{metadataListPrefix + `"items":[{}],"metadata":{"continue":"next","remainingItemCount":999}}`}, 1000},
		{"no remaining count", []string{
			metadataListPrefix + `"items":[{}],"metadata":{"continue":"next"}}`,
			metadataListPrefix + `"items":[{},{}]}`,
		}, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			cfg := nodeListConfig(func(req *http.Request) []byte {
				require.Equal(t, "/api/v1/nodes", req.URL.Path)
				require.Contains(t, req.Header.Get("Accept"), "as=PartialObjectMetadataList")
				require.Less(t, calls, len(tc.pages))
				if calls == 0 {
					require.Equal(t, "1", req.URL.Query().Get("limit"))
				} else {
					require.Equal(t, "next", req.URL.Query().Get("continue"))
				}
				page := tc.pages[calls]
				calls++
				return []byte(page)
			})
			client := metadata.NewForConfigOrDie(cfg)
			got, err := countNodes(t.Context(), client.Resource(corev1.SchemeGroupVersion.WithResource("nodes")))
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
			require.Equal(t, len(tc.pages), calls)
		})
	}
}
